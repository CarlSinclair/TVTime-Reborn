package handlers_test

import (
	"context"
	"net/http"
	"testing"
)

// down makes a server answer like a proxy whose backend is gone, until the
// returned function is called.
func (e *env) down() (up func()) {
	h := e.srv.Config.Handler
	e.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	})
	return func() { e.srv.Config.Handler = h }
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.store.DB.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *env) count(t *testing.T, q string) int {
	t.Helper()
	var n int
	if err := e.store.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// retryNow ends the current wait and tries again.
func (e *env) retryNow(t *testing.T) {
	t.Helper()
	e.exec(t, `UPDATE fed_outbox SET next_at = '2000-01-01 00:00:00'`)
	e.flush(t)
}

type sharing struct {
	a, b       *env
	alice, bob *client
	list       string
	epB        int64
}

func newSharing(t *testing.T) sharing {
	t.Helper()
	ctx := context.Background()
	a, b := newEnv(t), newEnv(t)
	s := sharing{a: a, b: b, alice: a.signup(t, "alice", true), bob: b.signup(t, "bobby", true)}
	for _, c := range []*client{s.alice, s.bob} {
		c.post("/api/show/555/follow", map[string]string{"status": "watching"})
	}
	if _, err := a.fed.Connect(ctx, hostOf(b)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.fed.Connect(ctx, hostOf(a)); err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetPeerShare(hostOf(b), true); err != nil {
		t.Fatal(err)
	}
	if err := b.store.SetPeerShare(hostOf(a), true); err != nil {
		t.Fatal(err)
	}
	shA, _ := a.store.ShowByTMDB(555)
	shB, _ := b.store.ShowByTMDB(555)
	epA, _ := a.store.EpisodeByNumber(shA.ID, 1, 1)
	epB, _ := b.store.EpisodeByNumber(shB.ID, 1, 1)
	s.list, s.epB = "/api/episode/"+itoa64(epA.ID)+"/comments", epB.ID
	return s
}

func (s sharing) say(t *testing.T, body string) int64 {
	t.Helper()
	if code, out := s.alice.post(s.list, map[string]any{"body": body}); code != 200 {
		t.Fatalf("comment: %d %v", code, out)
	}
	var id int64
	if err := s.a.store.DB.QueryRow(`SELECT id FROM comments WHERE body = ?`, body).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (s sharing) remove(t *testing.T, id int64) {
	t.Helper()
	if code, out := s.alice.post("/api/comments/"+itoa64(id)+"/delete", nil); code != 200 {
		t.Fatalf("delete: %d %v", code, out)
	}
}

func (s sharing) expect(t *testing.T, why string, bodies ...string) {
	t.Helper()
	got := remoteOf(t, s.bob, s.epB).Remote
	if len(got) != len(bodies) {
		t.Fatalf("%s: got %+v, want %v", why, got, bodies)
	}
	for i := range got {
		if got[i].Body != bodies[i] {
			t.Fatalf("%s: got %+v, want %v", why, got, bodies)
		}
	}
}

func TestMessagesOutliveALongOutageAndKeepTheirOrder(t *testing.T) {
	s := newSharing(t)
	up := s.b.down()
	gone := s.say(t, "regretted")
	s.a.flush(t)
	s.remove(t, gone)
	s.say(t, "kept")
	s.a.flush(t)
	queued := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox`)
	for i := 0; i < 20; i++ {
		s.a.retryNow(t)
	}
	if n := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox`); n != queued || n < 3 {
		t.Fatalf("nothing may be lost while the server is away: %d of %d left", n, queued)
	}
	if n := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox WHERE next_at > datetime('now', '+61 minutes')`); n != 0 {
		t.Fatalf("a returning server must not wait longer than an hour")
	}
	up()
	s.a.flush(t)
	s.expect(t, "the held queue must wait for its turn")
	s.a.retryNow(t)
	s.expect(t, "the withdrawn comment must not come back", "kept")
	if n := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox`); n != 0 {
		t.Fatalf("the queue must drain: %d left", n)
	}
}

func TestMessagesExpireAfterTheWindow(t *testing.T) {
	s := newSharing(t)
	defer s.b.down()()
	s.say(t, "too old")
	s.a.exec(t, `UPDATE fed_outbox SET created_at = datetime('now', '-8 days')`)
	s.say(t, "recent")
	s.a.retryNow(t)
	if n := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox WHERE body LIKE '%too old%'`); n != 0 {
		t.Fatalf("messages older than the window are dropped: %d", n)
	}
	if n := s.a.count(t, `SELECT COUNT(*) FROM fed_outbox WHERE body LIKE '%recent%'`); n == 0 {
		t.Fatalf("newer messages stay queued")
	}
}

func TestQueuedCommentsAreNotSentToAServerNoLongerShared(t *testing.T) {
	s := newSharing(t)
	up := s.b.down()
	s.say(t, "while trusted")
	s.a.flush(t)
	if err := s.a.store.SetPeerShare(hostOf(s.b), false); err != nil {
		t.Fatal(err)
	}
	up()
	s.a.retryNow(t)
	s.expect(t, "a comment queued before un-sharing must not leave")
}

func TestLapsedCommentsAreRestoredButDeletedOnesAreNot(t *testing.T) {
	s := newSharing(t)
	ctx := context.Background()
	gone := s.say(t, "regretted")
	s.say(t, "kept")
	s.a.flush(t)
	s.expect(t, "shared, newest first", "kept", "regretted")

	s.remove(t, gone)
	up := s.a.down()
	s.b.exec(t, `UPDATE remote_comments SET expires_at = '2000-01-01 00:00:00'`)
	s.b.fed.PurgeExpired()
	if n := s.b.count(t, `SELECT COUNT(*) FROM remote_comments`); n != 0 {
		t.Fatalf("lapsed copies are always deleted: %d left", n)
	}
	s.b.fed.CatchUpPeers(ctx)
	if s.b.store.CatchUpCursor(hostOf(s.a)) == "" {
		t.Fatal("an unreachable server stays marked for catch-up")
	}
	up()
	s.b.fed.CatchUpPeers(ctx)
	s.expect(t, "queued messages go first")
	s.a.flush(t)
	s.b.fed.CatchUpPeers(ctx)
	s.expect(t, "only what is still public comes back", "kept")
	if s.b.store.CatchUpCursor(hostOf(s.a)) != "" {
		t.Fatal("a finished catch-up is not repeated")
	}
}

func TestCatchUpRespectsSharingAndPages(t *testing.T) {
	s := newSharing(t)
	ctx := context.Background()
	s.a.exec(t, `DELETE FROM fed_outbox`)
	uid := s.a.mustUser(t, "alice").ID
	first := s.say(t, "original")
	for i := 0; i < 60; i++ {
		s.a.exec(t, `INSERT INTO comments (user_id, episode_id, body, created_at) SELECT user_id, episode_id, 'copy', created_at FROM comments WHERE id = ?`, first)
	}
	s.a.exec(t, `DELETE FROM fed_outbox`)
	s.a.exec(t, `UPDATE users SET share_activity = 0 WHERE id = ?`, uid)
	mark := func() {
		if err := s.b.store.SetCatchUp(hostOf(s.a), 0); err != nil {
			t.Fatal(err)
		}
		s.b.fed.CatchUpPeers(ctx)
	}
	mark()
	if n := s.b.count(t, `SELECT COUNT(*) FROM remote_comments`); n != 0 {
		t.Fatalf("people who do not share are left out: %d", n)
	}
	s.a.exec(t, `UPDATE users SET share_activity = 1 WHERE id = ?`, uid)
	mark()
	if n := s.b.count(t, `SELECT COUNT(*) FROM remote_comments`); n != 61 {
		t.Fatalf("every page is fetched: %d of 61", n)
	}
	if err := s.a.store.SetPeerShare(hostOf(s.b), false); err != nil {
		t.Fatal(err)
	}
	s.b.exec(t, `DELETE FROM remote_comments`)
	mark()
	if n := s.b.count(t, `SELECT COUNT(*) FROM remote_comments`); n != 0 {
		t.Fatalf("a server that is not allow-listed gets nothing: %d", n)
	}
}
