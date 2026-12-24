package syncer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tvt/db"
	"tvt/store"
	"tvt/youtube"
)

func TestPollFallsBackToAPIAndRecovers(t *testing.T) {
	const source, tmdbID = "UCaaaaaaaaaaaaaaaaaaaaaa", int64(-99)
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st := store.New(d)
	showID, err := st.SaveYouTubeShow(&store.Show{TMDBID: tmdbID, Name: "Chan", Networks: "YouTube"}, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO users (id, username, email) VALUES (1, 'u', 'u@example.com')`); err != nil {
		t.Fatal(err)
	}
	if err := st.Follow(1, showID, "watching"); err != nil {
		t.Fatal(err)
	}
	if err := st.KVSet(backfillKey(showID), "1"); err != nil {
		t.Fatal(err)
	}
	apiUp, feedCalls := false, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/feed":
			feedCalls++
			w.WriteHeader(http.StatusServiceUnavailable)
		case strings.HasPrefix(r.URL.Path, "/shorts/"):
			w.WriteHeader(http.StatusSeeOther)
		case r.URL.Path == "/playlistItems" && apiUp:
			w.Write([]byte(`{"items":[{"snippet":{"title":"New"},"contentDetails":{"videoId":"AAAAAAAAAAA","videoPublishedAt":"2026-12-24T01:00:00Z"}}]}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	now := time.Now()
	s := New(st, nil)
	s.Now = func() time.Time { return now }
	s.YouTube = youtube.New()
	s.YouTube.FeedBase, s.YouTube.WatchBase, s.YouTube.FeedRetry = srv.URL+"/feed", srv.URL, nil
	s.YouTubeAPI = youtube.NewAPI("k")
	s.YouTubeAPI.Base = srv.URL
	syncErr := func() string {
		sh, err := st.ShowByTMDB(tmdbID)
		if err != nil {
			t.Fatal(err)
		}
		return sh.SyncError
	}

	s.pollYouTube(context.Background())
	if s.ytFails[showID] != 1 || !strings.Contains(syncErr(), "status 503") {
		t.Fatalf("both sources down is a recorded failure: fails=%d error=%q", s.ytFails[showID], syncErr())
	}
	apiUp = true
	s.pollYouTube(context.Background())
	if feedCalls != 1 {
		t.Fatalf("a failed show waits for its backoff, got %d feed calls", feedCalls)
	}
	now = now.Add(youtubeBackoffMin)
	s.pollYouTube(context.Background())
	known, err := st.KnownYouTubeVideos(showID)
	if err != nil || !known["AAAAAAAAAAA"] {
		t.Fatalf("the API upload must be filed: %v err=%v", known, err)
	}
	if s.ytFails[showID] != 0 || syncErr() != "" {
		t.Fatalf("recovery clears the failure: fails=%d error=%q", s.ytFails[showID], syncErr())
	}
	now = now.Add(youtubePollEvery)
	s.pollYouTube(context.Background())
	if s.ytIdle[showID] == nil || s.ytIdle[showID].delay != youtubeIdleMin {
		t.Fatal("an unchanged feed must start the idle wait")
	}
}
