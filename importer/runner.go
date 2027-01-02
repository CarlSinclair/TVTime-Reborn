package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tvt/logger"
	"tvt/notify"
	"tvt/store"
	"tvt/syncer"
	"tvt/tmdb"
	"tvt/tvdb"
)

const (
	SourceTVTime = "tvtime"
	jobTimeout   = 3 * time.Hour
)

type Runner struct {
	Store  *store.Store
	Sync   *syncer.Syncer
	TMDB   *tmdb.Client
	Notify *notify.Service

	slot  sync.Mutex
	match sync.Mutex
	live  *liveImport
}

// Start queues a job. Imports run one at a time on the whole server so a big
// import cannot starve TMDB's rate budget for everyone else.
func (r *Runner) Start(jobID int64) {
	go func() {
		r.slot.Lock()
		defer r.slot.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
		defer cancel()
		r.run(ctx, jobID)
	}()
}

func (r *Runner) fail(job *store.ImportJob, err error) {
	logger.Error("IMPORT job=%d uid=%d failed: %v", job.ID, job.UserID, err)
	if e := r.Store.FinishImport(job.ID, "failed", trunc(err.Error(), 300), ""); e != nil {
		logger.Error("IMPORT job=%d could not record failure: %v", job.ID, e)
	}
}

// ErrNoLeftover means the user has no such unmatched show.
var ErrNoLeftover = errors.New("no import keeps such a show")

// liveImport is the job being run. Shows can be chosen while it runs, so it is
// only touched with the runner's match lock held.
type liveImport struct {
	job  *store.ImportJob
	left Data
}

func keyOf(s Show) string { return store.UnmatchedShow{TVDBID: s.TVDBID, Name: s.Name}.Key() }

func (d *Data) find(key string) (Show, bool) {
	for _, s := range d.Shows {
		if keyOf(s) == key {
			return s, true
		}
	}
	return Show{}, false
}

func (d *Data) watchesOf(tvdbID int64) (out []Watch) {
	if tvdbID <= 0 {
		return nil
	}
	for _, w := range d.Watches {
		if w.TVDBID == tvdbID {
			out = append(out, w)
		}
	}
	return out
}

func (d *Data) drop(key string) {
	s, ok := d.find(key)
	if !ok {
		return
	}
	d.Shows = slices.DeleteFunc(d.Shows, func(x Show) bool { return keyOf(x) == key })
	if s.TVDBID > 0 {
		d.Watches = slices.DeleteFunc(d.Watches, func(w Watch) bool { return w.TVDBID == s.TVDBID })
	}
}

func dropUnmatched(job *store.ImportJob, key string) {
	job.Unmatched = slices.DeleteFunc(job.Unmatched, func(u store.UnmatchedShow) bool { return u.Key() == key })
}

// leftovers is what a closed job keeps of its unmatched shows.
func leftovers(job *store.ImportJob, payload string) (Data, error) {
	var all, left Data
	if payload != "" {
		if err := json.Unmarshal([]byte(payload), &all); err != nil {
			return left, fmt.Errorf("import job %d leftovers: %w", job.ID, err)
		}
	}
	for _, u := range job.Unmatched {
		s, ok := all.find(u.Key())
		if !ok {
			logger.Error("IMPORT job=%d keeps no data of its unmatched show %q", job.ID, u.Name)
			continue
		}
		left.Shows = append(left.Shows, s)
		left.Watches = append(left.Watches, all.watchesOf(s.TVDBID)...)
	}
	return left, nil
}

func encodeLeftovers(job *store.ImportJob, left Data) (string, error) {
	if len(left.Shows) == 0 {
		return "", nil
	}
	b, err := json.Marshal(left)
	if err != nil {
		return "", fmt.Errorf("encode the leftovers of import %d: %w", job.ID, err)
	}
	return string(b), nil
}

// count adds what a show brought to the totals of its job.
func count(job, got *store.ImportJob) {
	job.Matched += got.Matched
	job.EpisodesAdded += got.EpisodesAdded
	job.EpisodesSkipped += got.EpisodesSkipped
	job.FollowsAdded += got.FollowsAdded
}

// Match imports an unmatched show, of any import of the user, as the show they
// chose. An import that is still running can be answered too.
func (r *Runner) Match(ctx context.Context, userID int64, key string, tmdbID int64) error {
	r.match.Lock()
	defer r.match.Unlock()
	jobs, err := r.Store.UnmatchedImports(userID)
	if err != nil {
		return err
	}
	var sh *store.Show
	for _, j := range jobs {
		if !slices.ContainsFunc(j.Unmatched, func(u store.UnmatchedShow) bool { return u.Key() == key }) {
			continue
		}
		if sh == nil {
			if sh, err = r.Sync.EnsureShow(ctx, tmdbID); err != nil {
				return fmt.Errorf("import job %d chosen show tmdb=%d: %w", j.ID, tmdbID, err)
			}
		}
		if err := r.matchIn(ctx, j.ID, key, sh); err != nil {
			return err
		}
	}
	if sh == nil {
		return ErrNoLeftover
	}
	if _, err := r.Store.CompleteFinished(userID, 0); err != nil {
		logger.Error("IMPORT uid=%d complete finished shows: %v", userID, err)
	}
	return nil
}

func (r *Runner) matchIn(ctx context.Context, jobID int64, key string, sh *store.Show) error {
	var job *store.ImportJob
	var left *Data
	running := r.live != nil && r.live.job.ID == jobID
	if running {
		job, left = r.live.job, &r.live.left
	} else {
		j, payload, err := r.Store.ImportJobWithPayload(jobID)
		if err != nil {
			return err
		}
		d, err := leftovers(j, payload)
		if err != nil {
			return err
		}
		job, left = j, &d
	}
	show, ok := left.find(key)
	if !ok {
		return ErrNoLeftover
	}
	watches := left.watchesOf(show.TVDBID)
	got := &jobState{ImportJob: &store.ImportJob{ID: job.ID, UserID: job.UserID}, chosen: true}
	if err := r.importShow(ctx, got, show, sh, watches); err != nil {
		return fmt.Errorf("import job %d show=%q as show %d: %w", jobID, show.Name, sh.ID, err)
	}
	job.EpisodesSkipped = max(0, job.EpisodesSkipped-len(watches))
	count(job, got.ImportJob)
	left.drop(key)
	dropUnmatched(job, key)
	if err := r.Store.SaveImportProgress(job); err != nil {
		return err
	}
	if !running {
		kept, err := encodeLeftovers(job, *left)
		if err != nil {
			return err
		}
		if err := r.Store.KeepLeftovers(job.ID, kept); err != nil {
			return err
		}
	}
	logger.Info("IMPORT job=%d uid=%d matched %q to show=%d by hand", job.ID, job.UserID, show.Name, sh.ID)
	return nil
}

// supersede takes the shows of a newer export off the user's older imports,
// which would ask about them twice.
func (r *Runner) supersede(job *store.ImportJob, shows []Show) {
	jobs, err := r.Store.UnmatchedImports(job.UserID)
	if err != nil {
		logger.Error("IMPORT job=%d: %v", job.ID, err)
		return
	}
	ids, names := map[int64]bool{}, map[string]bool{}
	for _, s := range shows {
		ids[s.TVDBID] = s.TVDBID > 0
		names[s.Name] = true
	}
	for _, j := range jobs {
		if j.ID >= job.ID {
			continue
		}
		n := len(j.Unmatched)
		j.Unmatched = slices.DeleteFunc(j.Unmatched, func(u store.UnmatchedShow) bool { return ids[u.TVDBID] || u.TVDBID == 0 && names[u.Name] })
		if len(j.Unmatched) == n {
			continue
		}
		if err := r.Store.SaveImportProgress(j); err != nil {
			logger.Error("IMPORT job=%d supersedes %d: %v", job.ID, j.ID, err)
		}
	}
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func normName(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c > 127 {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func (r *Runner) resolve(ctx context.Context, s Show) (int64, string) {
	if s.TVDBID > 0 {
		item, err := r.TMDB.FindByExternal(ctx, strconv.FormatInt(s.TVDBID, 10), "tvdb_id")
		if err == nil {
			want := normName(s.Name)
			if want != "" && normName(item.Name) != want && normName(item.OriginalName) != want {
				if id, why := r.byName(ctx, s.Name); why == "" && id != 0 && id != item.ID {
					logger.Info("IMPORT %q: TMDB maps tvdb=%d to %q (tmdb=%d), using exact-name match tmdb=%d instead", s.Name, s.TVDBID, item.Name, item.ID, id)
					return id, ""
				}
			}
			return item.ID, ""
		}
		if !errors.Is(err, tmdb.ErrNotFound) {
			logger.Warn("IMPORT lookup tvdb=%d name=%q: %v", s.TVDBID, s.Name, err)
			return 0, "error"
		}
		if r.Sync != nil && r.Sync.TVDBConfigured() {
			return -s.TVDBID, ""
		}
	}
	return r.byName(ctx, s.Name)
}

func (r *Runner) byName(ctx context.Context, name string) (int64, string) {
	if strings.TrimSpace(name) == "" {
		return 0, "not_found"
	}
	s := Show{Name: name}
	res, err := r.TMDB.SearchTV(ctx, s.Name, 1, "en-US")
	if err != nil {
		logger.Warn("IMPORT search name=%q: %v", s.Name, err)
		return 0, "error"
	}
	want := normName(s.Name)
	var hit int64
	for _, it := range res.Results {
		if normName(it.Name) == want || normName(it.OriginalName) == want {
			if hit != 0 {
				return 0, "not_found"
			}
			hit = it.ID
		}
	}
	if hit == 0 {
		return 0, "not_found"
	}
	return hit, ""
}

const minWatchesToSwitch = 10

func coverage(index map[[2]int]int64, watches []Watch) float64 {
	if len(watches) == 0 {
		return 1
	}
	hit := 0
	for _, w := range watches {
		if _, ok := index[[2]int{w.Season, w.Episode}]; ok {
			hit++
		}
	}
	return float64(hit) / float64(len(watches))
}

const (
	maxEpisodeLookupsPerShow = 150
	maxEpisodeLookupsPerJob  = 3000
)

type jobState struct {
	*store.ImportJob
	lookups int
	// chosen says the user picked the show, so no other one may replace it.
	chosen bool
}

// byEpisodeID is the fallback for episodes whose season and number differ
// between TVDB and TMDB: the TVDB episode id is resolved to the TMDB episode.
func (r *Runner) byEpisodeID(ctx context.Context, tvdbEp int64, sh *store.Show, index map[[2]int]int64) (int64, bool) {
	f, err := r.TMDB.FindEpisodeByExternal(ctx, strconv.FormatInt(tvdbEp, 10), "tvdb_id")
	if err != nil {
		if !errors.Is(err, tmdb.ErrNotFound) {
			logger.Warn("IMPORT episode lookup tvdb=%d show=%d: %v", tvdbEp, sh.TMDBID, err)
		}
		return 0, false
	}
	if f.ShowID != sh.TMDBID {
		return 0, false
	}
	id, ok := index[[2]int{f.SeasonNumber, f.EpisodeNumber}]
	return id, ok
}

func statusFor(s Show, hasWatches bool) (status string, completedIfDone bool) {
	switch {
	case s.ForLater && !s.Followed:
		return "plan", false
	case s.Followed && s.Archived:
		return "paused", true
	case s.Followed:
		return "watching", false
	case s.Favorite:
		return "paused", true
	case hasWatches:
		return "dropped", true
	}
	return "", false
}

// begin loads a queued job and makes it the live one. A retry only has the shows
// that are still unmatched.
func (r *Runner) begin(jobID int64) (job *store.ImportJob, data Data, retry bool) {
	r.match.Lock()
	defer r.match.Unlock()
	job, payload, err := r.Store.ImportJobWithPayload(jobID)
	if err != nil {
		logger.Error("IMPORT job=%d load: %v", jobID, err)
		return nil, data, false
	}
	if job.Status != "pending" {
		return nil, data, false
	}
	if job.Source == SourceYouTube {
		return job, data, false
	}
	retry = job.FinishedAt != ""
	if retry {
		data, err = leftovers(job, payload)
	} else {
		err = json.Unmarshal([]byte(payload), &data)
	}
	if err == nil && !r.TMDB.Configured() {
		err = errors.New("TMDB is not configured on this server")
	}
	if err == nil {
		err = r.Store.StartImport(jobID)
	}
	if err != nil {
		if retry {
			r.giveBack(job, payload, err)
		} else {
			r.fail(job, err)
		}
		return nil, data, retry
	}
	r.live = &liveImport{job: job}
	if retry {
		r.live.left = Data{Shows: slices.Clone(data.Shows), Watches: slices.Clone(data.Watches)}
		job.ShowsDone = max(0, job.Total-len(data.Shows))
	}
	return job, data, retry
}

// giveBack closes a retry that could not run, with its shows still unmatched.
func (r *Runner) giveBack(job *store.ImportJob, payload string, err error) {
	logger.Error("IMPORT job=%d uid=%d retry failed: %v", job.ID, job.UserID, err)
	if e := r.Store.FinishImport(job.ID, "done", trunc(err.Error(), 300), payload); e != nil {
		logger.Error("IMPORT job=%d could not close the retry: %v", job.ID, e)
	}
}

// end closes the live job, which keeps only the shows that are still unmatched.
func (r *Runner) end(retry bool, stopped error) (*store.ImportJob, bool) {
	r.match.Lock()
	defer r.match.Unlock()
	job, left := r.live.job, r.live.left
	r.live = nil
	if err := r.Store.SaveImportProgress(job); err != nil {
		logger.Error("IMPORT job=%d: %v", job.ID, err)
	}
	status, msg := "done", ""
	if stopped != nil {
		logger.Error("IMPORT job=%d uid=%d stopped: %v", job.ID, job.UserID, stopped)
		msg = trunc(stopped.Error(), 300)
		if !retry {
			status = "failed"
		}
	}
	kept, err := encodeLeftovers(job, left)
	if err != nil {
		logger.Error("IMPORT job=%d: %v", job.ID, err)
	}
	if err := r.Store.FinishImport(job.ID, status, msg, kept); err != nil {
		logger.Error("IMPORT job=%d: %v", job.ID, err)
		return job, false
	}
	return job, stopped == nil
}

// settle records how one show of the live job went.
func (r *Runner) settle(s Show, watches []Watch, reason string, got *store.ImportJob, retry, save bool) {
	r.match.Lock()
	defer r.match.Unlock()
	job, left, key := r.live.job, &r.live.left, keyOf(s)
	_, waiting := left.find(key)
	switch {
	case reason == "":
		if waiting {
			job.EpisodesSkipped = max(0, job.EpisodesSkipped-len(watches))
			left.drop(key)
			dropUnmatched(job, key)
		}
		count(job, got)
	case waiting:
		for i := range job.Unmatched {
			if job.Unmatched[i].Key() == key {
				job.Unmatched[i].Reason = reason
			}
		}
	case !retry:
		job.Unmatched = append(job.Unmatched, store.UnmatchedShow{TVDBID: s.TVDBID, Name: s.Name, Reason: reason})
		job.EpisodesSkipped += len(watches)
		left.Shows = append(left.Shows, s)
		left.Watches = append(left.Watches, watches...)
	}
	job.ShowsDone++
	if save || reason != "" {
		if err := r.Store.SaveImportProgress(job); err != nil {
			logger.Error("IMPORT job=%d: %v", job.ID, err)
		}
	}
}

func (r *Runner) stillWaiting(key string) bool {
	r.match.Lock()
	defer r.match.Unlock()
	_, ok := r.live.left.find(key)
	return ok
}

func (r *Runner) run(ctx context.Context, jobID int64) {
	job, data, retry := r.begin(jobID)
	if job == nil {
		return
	}
	if job.Source == SourceYouTube {
		_, payload, err := r.Store.ImportJobWithPayload(jobID)
		if err != nil {
			r.fail(job, err)
			return
		}
		r.runYouTube(job, payload)
		return
	}
	logger.Info("IMPORT job=%d uid=%d source=%s shows=%d watches=%d", job.ID, job.UserID, job.Source, len(data.Shows), len(data.Watches))

	byShow := map[int64][]Watch{}
	for _, w := range data.Watches {
		byShow[w.TVDBID] = append(byShow[w.TVDBID], w)
	}
	shows := append([]Show(nil), data.Shows...)
	sort.SliceStable(shows, func(i, j int) bool {
		a, b := shows[i], shows[j]
		if (a.Followed || a.ForLater) != (b.Followed || b.ForLater) {
			return a.Followed || a.ForLater
		}
		return len(byShow[a.TVDBID]) > len(byShow[b.TVDBID])
	})

	js := &jobState{}
	for i, s := range shows {
		if ctx.Err() != nil {
			r.end(retry, fmt.Errorf("stopped: %w", ctx.Err()))
			return
		}
		if retry && !r.stillWaiting(keyOf(s)) {
			continue
		}
		watches := byShow[s.TVDBID]
		tmdbID, reason := r.resolve(ctx, s)
		var sh *store.Show
		var err error
		if reason == "" {
			sh, err = r.Sync.EnsureShow(ctx, tmdbID)
			if err != nil && tmdbID < 0 && errors.Is(err, tvdb.ErrNotFound) {
				logger.Info("IMPORT %q is not on TheTVDB under id %d, trying TMDB by name", s.Name, -tmdbID)
				if id, why := r.byName(ctx, s.Name); id != 0 {
					tmdbID, reason = id, ""
					sh, err = r.Sync.EnsureShow(ctx, tmdbID)
				} else {
					reason = why
				}
			}
			if reason == "" && err != nil {
				logger.Warn("IMPORT sync show tmdb=%d name=%q: %v", tmdbID, s.Name, err)
				reason = "error"
			}
		}
		js.ImportJob = &store.ImportJob{ID: job.ID, UserID: job.UserID}
		if reason == "" {
			if err := r.importShow(ctx, js, s, sh, watches); err != nil {
				logger.Error("IMPORT job=%d show=%q: %v", job.ID, s.Name, err)
				reason = "error"
			}
		}
		r.settle(s, watches, reason, js.ImportJob, retry, i%3 == 2)
	}
	job, ok := r.end(retry, nil)
	if !ok {
		return
	}
	if !retry {
		r.match.Lock()
		r.supersede(job, data.Shows)
		r.match.Unlock()
	}
	if n, err := r.Store.CompleteFinished(job.UserID, 0); err != nil {
		logger.Error("IMPORT job=%d complete finished shows uid=%d: %v", job.ID, job.UserID, err)
	} else if n > 0 {
		logger.Info("IMPORT job=%d marked %d finished shows completed", job.ID, n)
	}
	logger.Info("IMPORT job=%d done shows=%d/%d episodes=%d skipped=%d follows=%d", job.ID, job.Matched, len(shows), job.EpisodesAdded, job.EpisodesSkipped, job.FollowsAdded)
	if r.Notify != nil {
		r.Notify.Send(job.UserID, "import_done", "/settings?tab=import", map[string]any{"shows": strconv.Itoa(job.Matched), "episodes": strconv.Itoa(job.EpisodesAdded)})
	}
	if r.Sync != nil {
		r.Sync.PrefetchLanguages()
	}
}

func (r *Runner) importShow(ctx context.Context, job *jobState, s Show, sh *store.Show, watches []Watch) error {
	index, err := r.Store.EpisodeIndex(sh.ID)
	if err != nil {
		return err
	}
	if !job.chosen && sh.TMDBID > 0 && s.TVDBID > 0 && len(watches) >= minWatchesToSwitch && r.Sync != nil && r.Sync.TVDBConfigured() && coverage(index, watches) < 0.5 {
		if alt, err := r.Sync.EnsureShow(ctx, -s.TVDBID); err != nil {
			logger.Warn("IMPORT tvdb alternative for %q tvdb=%d: %v", s.Name, s.TVDBID, err)
		} else if altIndex, err := r.Store.EpisodeIndex(alt.ID); err != nil {
			logger.Warn("IMPORT tvdb alternative index for %q: %v", s.Name, err)
		} else if coverage(altIndex, watches) > coverage(index, watches) {
			logger.Info("IMPORT %q numbers better on TheTVDB (%.0f%% vs %.0f%%), using it", s.Name, coverage(altIndex, watches)*100, coverage(index, watches)*100)
			sh, index = alt, altIndex
		}
	}
	var eps []store.ImportedEpisode
	skipped := 0
	lookups := 0
	for _, w := range watches {
		id, ok := index[[2]int{w.Season, w.Episode}]
		if !ok && w.EpTVDB > 0 && sh.TMDBID > 0 && lookups < maxEpisodeLookupsPerShow && job.lookups < maxEpisodeLookupsPerJob {
			lookups++
			job.lookups++
			id, ok = r.byEpisodeID(ctx, w.EpTVDB, sh, index)
		}
		if !ok {
			skipped++
			continue
		}
		eps = append(eps, store.ImportedEpisode{EpisodeID: id, At: w.At})
	}
	status, done := statusFor(s, len(watches) > 0)
	res, err := r.Store.ImportShow(store.ImportShowInput{
		UserID: job.UserID, ShowID: sh.ID, Status: status, CompletedIfDone: done,
		Favorite: s.Favorite, FollowedAt: s.FollowedAt, Episodes: eps,
	})
	if err != nil {
		return err
	}
	job.Matched++
	job.EpisodesAdded += res.EpisodesAdded
	job.EpisodesSkipped += skipped
	if res.FollowAdded {
		job.FollowsAdded++
	}
	return nil
}
