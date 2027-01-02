package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// UnmatchedShow is a show of an import that could not be placed. TVDBID is 0 when
// the job keeps nothing but its name.
type UnmatchedShow struct {
	TVDBID int64  `json:"id,omitempty"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Key names an unmatched show among those of its user.
func (u UnmatchedShow) Key() string {
	if u.TVDBID > 0 {
		return strconv.FormatInt(u.TVDBID, 10)
	}
	return "n:" + u.Name
}

type ImportJob struct {
	ID              int64
	UserID          int64
	Source          string
	Status          string
	Total           int
	Matched         int
	ShowsDone       int
	EpisodesAdded   int
	EpisodesSkipped int
	FollowsAdded    int
	Unmatched       []UnmatchedShow
	Error           string
	CreatedAt       string
	FinishedAt      string
}

func (j *ImportJob) Active() bool { return j.Status == "pending" || j.Status == "running" }

const importCols = `id, user_id, source, status, total, matched, shows_done, episodes_added, episodes_skipped, follows_added, unmatched, error, created_at, COALESCE(finished_at,'')`

func scanImport(sc interface{ Scan(...any) error }, more ...any) (*ImportJob, error) {
	var j ImportJob
	var un string
	if err := sc.Scan(append([]any{&j.ID, &j.UserID, &j.Source, &j.Status, &j.Total, &j.Matched, &j.ShowsDone, &j.EpisodesAdded, &j.EpisodesSkipped, &j.FollowsAdded, &un, &j.Error, &j.CreatedAt, &j.FinishedAt}, more...)...); err != nil {
		return nil, err
	}
	if un != "" {
		if err := json.Unmarshal([]byte(un), &j.Unmatched); err != nil {
			return nil, fmt.Errorf("import job %d unmatched list: %w", j.ID, err)
		}
	}
	return &j, nil
}

func (s *Store) CreateImportJob(userID int64, source, payload string, total int) (int64, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin import job uid=%d: %w", userID, err)
	}
	defer tx.Rollback()
	var busy int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM import_jobs WHERE user_id = ? AND status IN ('pending','running')`, userID).Scan(&busy); err != nil {
		return 0, fmt.Errorf("check active import uid=%d: %w", userID, err)
	}
	if busy > 0 {
		return 0, ErrImportBusy
	}
	res, err := tx.Exec(`INSERT INTO import_jobs (user_id, source, status, total, payload, created_at) VALUES (?,?,?,?,?,?)`, userID, source, "pending", total, payload, Now())
	if err != nil {
		return 0, fmt.Errorf("create import job uid=%d: %w", userID, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

var ErrImportBusy = errors.New("an import is already running")

func (s *Store) LatestImport(userID int64) (*ImportJob, error) {
	j, err := scanImport(s.DB.QueryRow(`SELECT `+importCols+` FROM import_jobs WHERE user_id = ? ORDER BY id DESC LIMIT 1`, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("latest import uid=%d: %w", userID, err)
	}
	return j, nil
}

func (s *Store) ImportJobWithPayload(id int64) (*ImportJob, string, error) {
	var payload string
	j, err := scanImport(s.DB.QueryRow(`SELECT `+importCols+`, payload FROM import_jobs WHERE id = ?`, id), &payload)
	if err != nil {
		return nil, "", fmt.Errorf("import job %d: %w", id, err)
	}
	return j, payload, nil
}

// UnmatchedImports are the user's imports that still hold the data of shows
// nobody placed, newest first.
func (s *Store) UnmatchedImports(userID int64) ([]*ImportJob, error) {
	rows, err := s.DB.Query(`SELECT `+importCols+` FROM import_jobs WHERE user_id = ? AND source = 'tvtime' AND unmatched <> '' AND payload <> '' ORDER BY id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("unmatched imports uid=%d: %w", userID, err)
	}
	defer rows.Close()
	var out []*ImportJob
	for rows.Next() {
		j, err := scanImport(rows)
		if err != nil {
			return nil, fmt.Errorf("unmatched imports uid=%d: %w", userID, err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// KeepLeftovers stores what a job still has of its unmatched shows.
func (s *Store) KeepLeftovers(id int64, leftovers string) error {
	if _, err := s.DB.Exec(`UPDATE import_jobs SET payload = ? WHERE id = ?`, leftovers, id); err != nil {
		return fmt.Errorf("keep leftovers of import %d: %w", id, err)
	}
	return nil
}

func (s *Store) StartImport(id int64) error {
	_, err := s.DB.Exec(`UPDATE import_jobs SET status = 'running' WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("start import %d: %w", id, err)
	}
	return nil
}

func (s *Store) SaveImportProgress(j *ImportJob) error {
	un, err := json.Marshal(j.Unmatched)
	if err != nil {
		return fmt.Errorf("encode unmatched import %d: %w", j.ID, err)
	}
	if len(j.Unmatched) == 0 {
		un = nil
	}
	if _, err := s.DB.Exec(`UPDATE import_jobs SET total = ?, matched = ?, shows_done = ?, episodes_added = ?, episodes_skipped = ?, follows_added = ?, unmatched = ? WHERE id = ?`,
		j.Total, j.Matched, j.ShowsDone, j.EpisodesAdded, j.EpisodesSkipped, j.FollowsAdded, string(un), j.ID); err != nil {
		return fmt.Errorf("save import progress %d: %w", j.ID, err)
	}
	return nil
}

// FinishImport closes a job. Of the uploaded export only leftovers is kept: the
// shows that could not be matched, or nothing.
func (s *Store) FinishImport(id int64, status, errMsg, leftovers string) error {
	if _, err := s.DB.Exec(`UPDATE import_jobs SET status = ?, error = ?, payload = ?, finished_at = ? WHERE id = ?`, status, errMsg, leftovers, Now(), id); err != nil {
		return fmt.Errorf("finish import %d: %w", id, err)
	}
	return nil
}

// RetryImport queues a finished job again for the shows it left unmatched. Its
// finish time stays, which is what tells a retry from a first run.
func (s *Store) RetryImport(id, userID int64) error {
	res, err := s.DB.Exec(`UPDATE import_jobs SET status = 'pending' WHERE id = ? AND user_id = ? AND source = 'tvtime' AND status = 'done' AND unmatched <> ''`, id, userID)
	if err != nil {
		return fmt.Errorf("retry import %d: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("retry import %d: %w", id, err)
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// FailInterruptedImports closes the jobs a restart cut short. A retry goes back
// to done, and the unmatched shows found so far can still be placed by hand.
func (s *Store) FailInterruptedImports() (int64, error) {
	res, err := s.DB.Exec(`UPDATE import_jobs SET status = CASE WHEN finished_at IS NULL THEN 'failed' ELSE 'done' END, error = 'interrupted by a server restart',
	  payload = CASE WHEN source = 'tvtime' AND unmatched <> '' THEN payload ELSE '' END, finished_at = ? WHERE status IN ('pending','running')`, Now())
	if err != nil {
		return 0, fmt.Errorf("fail interrupted imports: %w", err)
	}
	return res.RowsAffected()
}

// PruneImports drops old jobs, but not those with shows left to place.
func (s *Store) PruneImports(olderThan time.Duration) error {
	_, err := s.DB.Exec(`DELETE FROM import_jobs WHERE status IN ('done','failed') AND created_at < ? AND (source <> 'tvtime' OR unmatched = '')`, Ts(time.Now().Add(-olderThan)))
	if err != nil {
		return fmt.Errorf("prune imports: %w", err)
	}
	return nil
}

func (s *Store) EpisodeIndex(showID int64) (map[[2]int]int64, error) {
	rows, err := s.DB.Query(`SELECT season_number, episode_number, id FROM episodes WHERE show_id = ?`, showID)
	if err != nil {
		return nil, fmt.Errorf("episode index show=%d: %w", showID, err)
	}
	defer rows.Close()
	out := map[[2]int]int64{}
	for rows.Next() {
		var se, ep int
		var id int64
		if err := rows.Scan(&se, &ep, &id); err != nil {
			return nil, err
		}
		out[[2]int{se, ep}] = id
	}
	return out, rows.Err()
}

type ImportedEpisode struct {
	EpisodeID int64
	At        string
}

type ImportShowInput struct {
	UserID, ShowID  int64
	Status          string
	CompletedIfDone bool
	Favorite        bool
	FollowedAt      string
	Episodes        []ImportedEpisode
}

type ImportShowResult struct {
	EpisodesAdded int
	FollowAdded   bool
}

// ImportShow adds history and a library entry without ever overwriting what the
// user already tracks: existing watches, status and follow date are kept, a
// favourite flag is only ever turned on.
func (s *Store) ImportShow(in ImportShowInput) (ImportShowResult, error) {
	var res ImportShowResult
	tx, err := s.DB.Begin()
	if err != nil {
		return res, fmt.Errorf("begin import show uid=%d show=%d: %w", in.UserID, in.ShowID, err)
	}
	defer tx.Rollback()
	for _, e := range in.Episodes {
		at := e.At
		if at == "" {
			at = Now()
		}
		r, err := tx.Exec(`INSERT OR IGNORE INTO watched (user_id, episode_id, show_id, watched_at) VALUES (?,?,?,?)`, in.UserID, e.EpisodeID, in.ShowID, at)
		if err != nil {
			return res, fmt.Errorf("import watch uid=%d episode=%d: %w", in.UserID, e.EpisodeID, err)
		}
		if n, _ := r.RowsAffected(); n > 0 {
			res.EpisodesAdded++
		}
	}
	if in.Status != "" {
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM follows WHERE user_id = ? AND show_id = ?`, in.UserID, in.ShowID).Scan(&exists); err != nil {
			return res, fmt.Errorf("check follow uid=%d show=%d: %w", in.UserID, in.ShowID, err)
		}
		status := in.Status
		if exists == 0 && in.CompletedIfDone {
			var watched, aired int
			if err := tx.QueryRow(`SELECT
			  (SELECT COUNT(*) FROM watched w JOIN episodes e ON e.id = w.episode_id WHERE w.user_id = ? AND w.show_id = ? AND e.season_number > 0),
			  (SELECT COUNT(*) FROM episodes WHERE show_id = ? AND season_number > 0 AND air_date IS NOT NULL AND air_date <= ?)`,
				in.UserID, in.ShowID, in.ShowID, today()).Scan(&watched, &aired); err != nil {
				return res, fmt.Errorf("progress for import uid=%d show=%d: %w", in.UserID, in.ShowID, err)
			}
			if aired > 0 && watched >= aired {
				status = "completed"
			}
		}
		fav := 0
		if in.Favorite {
			fav = 1
		}
		when := in.FollowedAt
		if when == "" {
			when = Now()
		}
		if _, err := tx.Exec(`INSERT INTO follows (user_id, show_id, status, favorite, created_at) VALUES (?,?,?,?,?)
		  ON CONFLICT(user_id, show_id) DO UPDATE SET favorite = MAX(favorite, excluded.favorite)`, in.UserID, in.ShowID, status, fav, when); err != nil {
			return res, fmt.Errorf("import follow uid=%d show=%d: %w", in.UserID, in.ShowID, err)
		}
		res.FollowAdded = exists == 0
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	s.refreshUpNext(in.UserID, in.ShowID)
	return res, nil
}
