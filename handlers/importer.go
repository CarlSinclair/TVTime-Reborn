package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"tvt/auth"
	"tvt/importer"
	"tvt/logger"
	"tvt/store"
)

const maxImportUpload = 64 << 20

var (
	errImportInvalid        = apiErr{http.StatusBadRequest, "err.import_invalid"}
	errImportInvalidYouTube = apiErr{http.StatusBadRequest, "err.import_invalid_youtube"}
	errImportEmpty          = apiErr{http.StatusBadRequest, "err.import_empty"}
	errImportBusy           = apiErr{http.StatusConflict, "err.import_busy"}
	errImportTooBig         = apiErr{http.StatusRequestEntityTooLarge, "err.import_too_big"}
)

func (a *App) apiImportTVTime(w http.ResponseWriter, r *http.Request) {
	a.importUpload(w, r, importer.SourceTVTime)
}

func (a *App) apiImportYouTube(w http.ResponseWriter, r *http.Request) {
	a.importUpload(w, r, importer.SourceYouTube)
}

func (a *App) importUpload(w http.ResponseWriter, r *http.Request, source string) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if source == importer.SourceTVTime && !a.TMDB.Configured() {
		a.fail(w, r, errTMDBMissing)
		return
	}
	if err := a.allow(a.mailLimit, "imp:"+itoa(u.ID)); err != nil {
		a.fail(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImportUpload+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			a.fail(w, r, errImportTooBig)
			return
		}
		logger.Warn("IMPORT upload uid=%d unreadable: %v", u.ID, err)
		a.fail(w, r, errImportInvalid)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		a.fail(w, r, errImportInvalid)
		return
	}
	defer file.Close()
	if header.Size > maxImportUpload {
		a.fail(w, r, errImportTooBig)
		return
	}
	var payload []byte
	var shows int
	if source == importer.SourceYouTube {
		data, err := importer.ParseYouTubeTakeout(file, header.Size)
		if err != nil {
			a.importParseFailed(w, r, u.ID, source, err)
			return
		}
		if payload, err = json.Marshal(data); err != nil {
			a.fail(w, r, err)
			return
		}
		shows = len(data.Videos)
	} else {
		data, err := importer.ParseTVTime(file, header.Size)
		if err != nil {
			a.importParseFailed(w, r, u.ID, source, err)
			return
		}
		if payload, err = json.Marshal(data); err != nil {
			a.fail(w, r, err)
			return
		}
		shows = len(data.Shows)
	}
	id, err := a.Store.CreateImportJob(u.ID, source, string(payload), shows)
	if errors.Is(err, store.ErrImportBusy) {
		a.fail(w, r, errImportBusy)
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	logger.Info("IMPORT queued job=%d uid=%d source=%s items=%d", id, u.ID, source, shows)
	a.Importer.Start(id)
	a.okJSON(w, map[string]any{"id": id})
}

func (a *App) importParseFailed(w http.ResponseWriter, r *http.Request, userID int64, source string, err error) {
	switch {
	case errors.Is(err, importer.ErrEmpty):
		a.fail(w, r, errImportEmpty)
	case errors.Is(err, importer.ErrNotExport):
		logger.Warn("IMPORT upload uid=%d rejected: %v", userID, err)
		a.fail(w, r, errImportInvalid)
	case errors.Is(err, importer.ErrNotYouTube):
		logger.Warn("IMPORT upload uid=%d source=%s rejected: %v", userID, source, err)
		a.fail(w, r, errImportInvalidYouTube)
	default:
		a.fail(w, r, err)
	}
}

type importStatus struct {
	ID              int64          `json:"id"`
	Status          string         `json:"status"`
	Total           int            `json:"total"`
	ShowsDone       int            `json:"shows_done"`
	Matched         int            `json:"matched"`
	EpisodesAdded   int            `json:"episodes_added"`
	EpisodesSkipped int            `json:"episodes_skipped"`
	FollowsAdded    int            `json:"follows_added"`
	Unmatched       []unmatchedRow `json:"unmatched"`
	Active          bool           `json:"active"`
	Retry           bool           `json:"retry"`
}

// unmatchedRow is an unmatched show. Key is what to pick its show with, and is
// empty when it is not one that can be picked.
type unmatchedRow struct {
	Key    string `json:"key,omitempty"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// importView is the latest import, with the unmatched shows of every import.
func (a *App) importView(userID int64) (*importStatus, error) {
	j, err := a.Store.LatestImport(userID)
	if err != nil || j == nil {
		return nil, err
	}
	out := &importStatus{ID: j.ID, Status: j.Status, Total: j.Total, ShowsDone: j.ShowsDone, Matched: j.Matched, EpisodesAdded: j.EpisodesAdded,
		EpisodesSkipped: j.EpisodesSkipped, FollowsAdded: j.FollowsAdded, Active: j.Active()}
	jobs, err := a.Store.UnmatchedImports(userID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, job := range jobs {
		out.Retry = out.Retry || job.Status == "done"
		for _, u := range job.Unmatched {
			if key := u.Key(); !seen[key] {
				seen[key] = true
				out.Unmatched = append(out.Unmatched, unmatchedRow{Key: key, Name: u.Name, Reason: u.Reason})
			}
		}
	}
	out.Retry = out.Retry && !out.Active
	// One that kept no data of them can only name them.
	if !slices.ContainsFunc(jobs, func(k *store.ImportJob) bool { return k.ID == j.ID }) {
		for _, u := range j.Unmatched {
			out.Unmatched = append(out.Unmatched, unmatchedRow{Name: u.Name, Reason: u.Reason})
		}
	}
	return out, nil
}

// apiImportRetry looks up the unmatched shows of the finished imports again.
func (a *App) apiImportRetry(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err := a.allow(a.mailLimit, "imp:"+itoa(u.ID)); err != nil {
		a.fail(w, r, err)
		return
	}
	jobs, err := a.Store.UnmatchedImports(u.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	started := 0
	for _, j := range jobs {
		if j.Status != "done" {
			continue
		}
		if err := a.Store.RetryImport(j.ID, u.ID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			a.fail(w, r, err)
			return
		}
		logger.Info("IMPORT retry job=%d uid=%d shows=%d", j.ID, u.ID, len(j.Unmatched))
		a.Importer.Start(j.ID)
		started++
	}
	if started == 0 {
		if len(jobs) > 0 {
			err = errImportBusy
		} else {
			err = errNotFound
		}
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, nil)
}

// pageImportMatch lets the reader say which show an unmatched one is.
func (a *App) pageImportMatch(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	key := r.URL.Query().Get("show")
	jobs, err := a.Store.UnmatchedImports(u.ID)
	if err != nil {
		logger.Error("PAGE import match uid=%d: %v", u.ID, err)
		a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
		return
	}
	name, found := "", false
	for _, j := range jobs {
		for _, s := range j.Unmatched {
			if s.Key() == key {
				name, found = s.Name, true
			}
		}
	}
	if !found {
		http.Redirect(w, r, "/settings?tab=import", http.StatusSeeOther)
		return
	}
	q := name
	if r.URL.Query().Has("q") {
		q = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	data := map[string]any{"Show": key, "Name": name, "Query": q}
	if q != "" {
		if err := a.allow(a.searchLimit, "s:"+auth.ClientIP(r)); err != nil {
			a.errorPage(w, r, http.StatusTooManyRequests, "err.rate_limited")
			return
		}
		ctx, cancel := withTimeout(r, 15*time.Second)
		defer cancel()
		got, err := a.searchTV(ctx, q, a.langOf(w, r))
		if err != nil {
			logger.Error("PAGE import match search uid=%d q=%q: %v", u.ID, q, err)
			data["SearchFailed"] = true
		} else {
			data["Results"] = got.Results
		}
	}
	a.page(w, r, "importmatch", "import.fix_title", data)
}

func (a *App) apiImportMatch(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct {
		Show string `json:"show"`
		TMDB string `json:"tmdb"`
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	tmdbID, err := strconv.ParseInt(in.TMDB, 10, 64)
	if err != nil || in.Show == "" || tmdbID == 0 {
		a.fail(w, r, errNotFound)
		return
	}
	ctx, cancel := withTimeout(r, 60*time.Second)
	defer cancel()
	if err := a.Importer.Match(ctx, u.ID, in.Show, tmdbID); err != nil {
		if errors.Is(err, importer.ErrNoLeftover) {
			err = errNotFound
		}
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, map[string]any{"redirect": "/settings?tab=import"})
}

func (a *App) apiImportStatus(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		a.fail(w, r, errUnauth)
		return
	}
	job, err := a.importView(u.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, map[string]any{"job": job})
}
