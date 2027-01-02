package handlers_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CarlSinclair/csuit-libs/appui"
)

// page asks for a page the way the app does.
func (c *client) page(path string) *appui.Page {
	c.t.Helper()
	req, _ := http.NewRequest("GET", c.base+path, nil)
	req.Header.Set("Accept", appui.ContentType)
	req.Header.Set("X-App-Session", "1")
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, appui.ContentType) {
		c.t.Fatalf("GET %s: %d %s: %.300s", path, resp.StatusCode, ct, raw)
	}
	var p appui.Page
	if err := json.Unmarshal(raw, &p); err != nil {
		c.t.Fatalf("GET %s: %v", path, err)
	}
	// APPUI_DUMP is a directory to read the pages in.
	if dir := os.Getenv("APPUI_DUMP"); dir != "" {
		o, err := os.Create(filepath.Join(dir, c.name()+strings.NewReplacer("/", "_", "?", "_", "&", "_", "=", "_").Replace(path)+".txt"))
		if err != nil {
			c.t.Fatal(err)
		}
		defer o.Close()
		appui.Dump(o, &p)
	}
	return &p
}

func (c *client) name() string {
	return strings.ReplaceAll(c.t.Name(), "/", "_") + "-"
}

func kinds(p *appui.Page) map[string]int {
	out := map[string]int{}
	p.Walk(func(n *appui.Node) bool {
		out[n.T]++
		return true
	})
	return out
}

func action(p *appui.Page, url string) *appui.Action {
	var out *appui.Action
	p.Walk(func(n *appui.Node) bool {
		if n.Action != nil && n.Action.URL == url {
			out = n.Action
		}
		return true
	})
	return out
}

func form(p *appui.Page, url string) *appui.Node {
	var out *appui.Node
	p.Walk(func(n *appui.Node) bool {
		if n.T == appui.Form && n.URL == url {
			out = n
		}
		return true
	})
	return out
}

func appSetup(t *testing.T) (e *env, boss, bob *client, ep int64) {
	e = newEnv(t)
	e.cfg.SourceURL = "https://example.org/source"
	boss, bob = e.signup(t, "boss", true), e.signup(t, "bob", true)
	if _, err := e.store.DB.Exec(`UPDATE users SET is_admin = 1 WHERE username = 'boss'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*client{boss, bob} {
		if code, out := c.post("/api/show/555/follow", map[string]string{"status": "watching"}); code != 200 {
			t.Fatalf("follow: %d %v", code, out)
		}
	}
	sh, err := e.store.ShowByTMDB(555)
	if err != nil {
		t.Fatal(err)
	}
	eps, err := e.store.Episodes(sh.ID, 1, 0)
	if err != nil || len(eps) == 0 {
		t.Fatalf("episodes: %v", err)
	}
	ep = eps[0].ID
	bob.post(fmt.Sprintf("/api/episode/%d/comments", ep), map[string]any{"body": "Great pilot"})
	boss.post(fmt.Sprintf("/api/episode/%d/rate", ep), map[string]any{"rating": 8})
	return
}

// No page may have a control the app does not know what to do with.
func TestAppKnowsEveryControl(t *testing.T) {
	e, boss, bob, ep := appSetup(t)
	boss.post("/api/users/report", map[string]string{"username": "bob", "reason": "rude"})
	if _, err := e.store.DB.Exec(`INSERT INTO comment_reports (comment_id, user_id, kind, created_at) SELECT id, 1, 'abuse', created_at FROM comments`); err != nil {
		t.Logf("report by hand: %v", err)
	}
	episode := fmt.Sprintf("/episode/%d", ep)
	public := []string{"/login", "/register", "/forgot", "/about", "/privacy", "/show/555", "/show/555/season/1", episode}
	own := []string{"/", "/search", "/search?q=test", "/show/555", "/show/555/season/1", episode, "/shows", "/calendar", "/u/bob", "/u/boss", "/about",
		"/settings", "/settings?tab=profile", "/settings?tab=account", "/settings?tab=notifications", "/settings?tab=integrations", "/settings?tab=import", "/settings?tab=privacy", "/settings?tab=blocks"}
	admin := []string{"/admin", "/admin?tab=users", "/admin?tab=servers", "/admin?tab=reports", "/admin?tab=config", "/admin?tab=pages", "/admin?tab=faq", "/admin/audit"}
	check := func(c *client, paths []string) {
		for _, path := range paths {
			req, _ := http.NewRequest("GET", c.base+path, nil)
			resp, err := c.http.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			src, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Logf("%s: %d %s", path, resp.StatusCode, resp.Header.Get("Location"))
				continue
			}
			p, err := appui.Compile(src, path, e.app.AppRules())
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			for _, u := range p.Unhandled {
				t.Errorf("%s: %s", path, u)
			}
			if got := c.page(path); len(got.Nodes) == 0 {
				t.Errorf("%s is empty", path)
			}
		}
	}
	t.Run("visitor", func(t *testing.T) { c := newClient(t, e.srv.URL); check(c, public) })
	t.Run("member", func(t *testing.T) { bob.t = t; check(bob, own) })
	t.Run("admin", func(t *testing.T) { boss.t = t; check(boss, append(own, admin...)) })
}

// What a script does on the web with an answer, the app gets as a page.
func TestAppAnswers(t *testing.T) {
	e, boss, bob, ep := appSetup(t)
	settings := func(tab string) *appui.Page { return bob.page("/settings?tab=" + tab) }

	p := bob.page(fmt.Sprintf("/episode/%d", ep))
	watch := fmt.Sprintf("/api/episode/%d/watch", ep)
	if act := action(p, watch); act == nil || act.Body["watched"] != true {
		t.Errorf("no way to mark an episode as watched: %+v", act)
	}
	if n := kinds(p); n["comments"] != 1 || n["stars"] != 1 {
		t.Errorf("parts of the episode's page: %v", n)
	}
	p = bob.send(fmt.Sprintf("/api/episode/%d/watch", ep+1), map[string]any{"watched": true})
	if act := action(p, fmt.Sprintf("/api/episode/%d/watch", ep+1)); act == nil || !p.Over {
		t.Errorf("no question about the earlier episodes: %+v", p)
	}
	if bob.send(watch, map[string]any{"watched": true, "single": true}) != nil {
		t.Errorf("an episode that is marked is nothing to show")
	}

	if n := kinds(bob.page("/")); n[appui.Tabs] != 0 || n[appui.Text]+n[appui.Card]+n[appui.Button] == 0 {
		t.Errorf("home without friends: %v", n)
	}
	p = bob.page("/api/friends")
	if f := form(p, "/api/friends/request"); f == nil || f.Then != "/api/friends" {
		t.Fatalf("no form to add a friend: %+v", f)
	}
	bob.send("/api/friends/request", map[string]any{"username": "boss"})
	if act := action(boss.page("/api/friends"), "/api/friends/respond"); act == nil || act.Body["username"] != "bob" {
		t.Errorf("no answer to a request: %+v", act)
	}
	boss.send("/api/friends/respond", map[string]any{"username": "bob", "accept": true})
	if act := action(bob.page("/api/friends"), "/api/friends/remove"); act == nil || act.Confirm == "" {
		t.Errorf("a friend cannot be removed: %+v", act)
	}
	if n := kinds(bob.page("/")); n[appui.Tabs] != 1 {
		t.Errorf("home with a friend: %v", n)
	}
	if p := bob.page("/api/feed"); len(p.Nodes) == 0 {
		t.Errorf("the feed says nothing")
	}

	f := form(settings("notifications"), "/api/notifications/settings")
	if f == nil || !f.Auto || f.Enc == "json" || f.Then != "stay" || f.Done == "" {
		t.Fatalf("notification settings: %+v", f)
	}
	if code, out := bob.post("/api/notifications/timing", map[string]any{"offset_min": -2, "unit_min": 60}); code != 200 {
		t.Fatalf("timing: %d %v", code, out)
	}
	if u := e.mustUser(t, "bob"); u.NotifyOffsetMin != -120 {
		t.Errorf("two hours before are %d minutes", u.NotifyOffsetMin)
	}
	f = form(settings("notifications"), "/api/notifications/timing")
	shown := map[string]string{}
	appui.WalkNodes(f.Children, func(n *appui.Node) bool {
		if n.When == nil || n.When.Values[0] == "custom" {
			shown[n.Name] = n.Value
			for _, o := range n.Options {
				if o.On {
					shown[n.Name] = o.Value
				}
			}
		}
		return true
	})
	if shown["preset"] != "custom" || shown["offset_min:int"] != "-2" || shown["unit_min:int"] != "60" {
		t.Errorf("the timing is shown as %v", shown)
	}

	p = bob.send("/api/account/2fa/setup", nil)
	if n := kinds(p); n[appui.Image] != 1 || n[appui.Input] != 1 || form(p, "/api/account/2fa/enable") == nil {
		t.Errorf("setting up an authenticator: %v", n)
	}
	p = bob.send("/api/account/api-keys", map[string]any{"label": "script", "scopes": []string{"library:read"}})
	copied := false
	p.Walk(func(n *appui.Node) bool {
		copied = copied || n.Action != nil && n.Action.Do == appui.Copy && n.Action.Text != ""
		return true
	})
	if !copied {
		t.Errorf("a new key cannot be copied")
	}
	keys := 0
	bob.page("/api/account/api-keys").Walk(func(n *appui.Node) bool {
		if n.Action != nil && strings.HasSuffix(n.Action.URL, "/revoke") {
			keys++
		}
		return true
	})
	if keys != 1 {
		t.Errorf("%d keys to revoke", keys)
	}
	p = bob.send("/api/account/telegram/link-token", nil)
	if p.Refresh == 0 || !strings.HasPrefix(p.URL, "/api/account/telegram/status?link=") {
		t.Fatalf("connecting Telegram: %+v", p)
	}
	if p = bob.page(p.URL); p.Refresh == 0 || p.Go != "" {
		t.Errorf("waiting for Telegram: %+v", p)
	}
	if n := bob.page("/api/import/status"); len(n.Nodes) != 0 || n.Refresh != 0 {
		t.Errorf("an import that never was: %+v", n)
	}

	users := boss.page("/admin?tab=users")
	ban := form(users, fmt.Sprintf("/api/admin/users/%d/ban", e.mustUser(t, "bob").ID))
	if ban == nil || ban.Confirm == "" {
		t.Fatalf("no way to ban: %+v", ban)
	}
	if form(users, fmt.Sprintf("/api/admin/users/%d/delete", e.mustUser(t, "boss").ID)) != nil {
		t.Errorf("an admin is offered to delete themselves")
	}
}

func TestAppSignedOut(t *testing.T) {
	e := newEnv(t)
	c := newClient(t, e.srv.URL)
	if p := c.page("/shows"); !strings.HasPrefix(p.Go, "/login") {
		t.Errorf("a page of an account leads to %q", p.Go)
	}
	req, _ := http.NewRequest("GET", c.base+"/api/friends", nil)
	req.Header.Set("Accept", appui.ContentType)
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("X-Session-Ended") != "1" {
		t.Errorf("signed out: %d %q", resp.StatusCode, resp.Header.Get("X-Session-Ended"))
	}
}

// send posts like the app; the page is nil when the answer has nothing to show.
func (c *client) send(path string, body any) *appui.Page {
	c.t.Helper()
	buf, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", c.base+path, bytes.NewReader(buf))
	req.Header.Set("Accept", appui.ContentType)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-App-Session", "1")
	req.Header.Set("X-CSRF-Token", c.csrf())
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		c.t.Fatalf("POST %s: %d %.300s", path, resp.StatusCode, raw)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), appui.ContentType) {
		return nil
	}
	var p appui.Page
	if err := json.Unmarshal(raw, &p); err != nil {
		c.t.Fatalf("POST %s: %v", path, err)
	}
	return &p
}

// The app opens on the login form, which leads to signing up while that is open.
func TestAppOpensOnLogin(t *testing.T) {
	e, _, bob, _ := appSetup(t)
	c := newClient(t, e.srv.URL)
	for _, path := range []string{"/", "/welcome"} {
		if p := c.page(path); p.Go != "/login" {
			t.Errorf("%s leads to %q", path, p.Go)
		}
	}
	signUp := func(p *appui.Page) (found bool) {
		p.Walk(func(n *appui.Node) bool {
			found = found || n.Action != nil && n.Action.Href == "/register"
			return true
		})
		return found
	}
	if !signUp(c.page("/login")) {
		t.Error("the login form has no way to sign up")
	}
	if err := e.store.KVSet("signups_closed", "1"); err != nil {
		t.Fatal(err)
	}
	if signUp(c.page("/login")) {
		t.Error("the login form offers to sign up while that is closed")
	}
	bob.t = t
	if p := bob.page("/"); p.Go != "" || len(p.Nodes) == 0 {
		t.Errorf("someone signed in must see their home: %+v", p.Go)
	}
}
