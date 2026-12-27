package handlers

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/CarlSinclair/csuit-libs/appui"
)

func (a *App) appAccount(r *appui.RuleSet) {
	call := func(sel, attr, url, member string, more func(n *html.Node, act *appui.Action)) appui.ButtonRule {
		return appui.ButtonRule{Sel: sel, Do: func(n *html.Node) *appui.Action {
			body := map[string]any{}
			if member != "" {
				body[member] = appui.Attr(n, attr)
			}
			act := jsonCall(url, body)
			if more != nil {
				more(n, act)
			}
			return act
		}}
	}
	done := func(key string) func(*html.Node, *appui.Action) {
		return func(n *html.Node, act *appui.Action) { act.Done = say(n, key) }
	}
	quiet := func(key string) func(*html.Node, *appui.Action) {
		return func(n *html.Node, act *appui.Action) { act.Done, act.Then = say(n, key), "stay" }
	}
	r.Buttons = append(r.Buttons,
		call("[data-logout]", "", "/api/auth/logout", "", nil),
		call("[data-logout-everywhere]", "", "/api/account/logout-everywhere", "", nil),
		call("[data-resend-verify]", "", "/api/auth/resend-verify", "", quiet("verify_sent")),
		call("[data-friend-add]", "data-friend-add", "/api/friends/request", "username", done("friend_sent")),
		call("[data-friend-accept]", "data-friend-accept", "/api/friends/respond", "username", func(n *html.Node, act *appui.Action) {
			act.Body["accept"], act.Done = true, say(n, "friend_now")
		}),
		call("[data-friend-decline]", "data-friend-decline", "/api/friends/respond", "username", func(_ *html.Node, act *appui.Action) { act.Body["accept"] = false }),
		call("[data-friend-remove]", "data-friend-remove", "/api/friends/remove", "username", func(n *html.Node, act *appui.Action) { act.Confirm = say(n, "friend_remove_confirm") }),
		call("[data-block-user]", "data-block-user", "/api/users/block", "username", func(n *html.Node, act *appui.Action) {
			act.Confirm, act.Label, act.Then, act.Done = say(n, "block_confirm"), say(n, "block"), "/", say(n, "user_blocked")
		}),
		call("[data-unblock]", "data-unblock", "/api/blocks/unblock", "username", nil),
		call("[data-telegram-unlink-chat]", "", "/api/account/telegram/unlink-chat", "", nil),
		call("#telegram-connect", "", "/api/account/telegram/link-token", "", nil),
		call("[data-test-channel]", "data-test-channel", "/api/notifications/test", "channel", quiet("test_sent")),
		call("#twofa-start", "", "/api/account/2fa/setup", "", nil),
		appui.ButtonRule{Sel: "select#settings-lang", Do: func(*html.Node) *appui.Action {
			return jsonCall("/api/account/locale", map[string]any{"locale": "$value"})
		}},
		appui.ButtonRule{Sel: "select#settings-tz", Do: func(*html.Node) *appui.Action {
			return jsonCall("/api/account/timezone", map[string]any{"timezone": "$value"})
		}},
		appui.ButtonRule{Sel: "#tz-detect", Do: func(*html.Node) *appui.Action { return &appui.Action{Do: appui.Native, Target: "timezone"} }},
		appui.ButtonRule{Sel: "[data-passkey-delete]", Do: func(n *html.Node) *appui.Action {
			act := jsonCall("/api/account/passkey/"+appui.Attr(n, "data-passkey-delete")+"/delete", nil)
			act.Confirm = say(n, "passkey_remove_confirm")
			return act
		}},
		appui.ButtonRule{Sel: "[data-remove-media]", Do: func(n *html.Node) *appui.Action {
			kind := strings.TrimSuffix(appui.Attr(n, "data-remove-media"), "s")
			return jsonCall("/api/profile/"+kind+"/remove", nil)
		}},
		appui.ButtonRule{Sel: "#passkey-step", Do: func(n *html.Node) *appui.Action {
			return &appui.Action{Do: appui.Native, Target: "passkey", Fill: map[string]string{"begin": "/api/auth/passkey/begin", "finish": "/api/auth/2fa/passkey/finish",
				"cancelled": say(n, "passkey_cancelled"), "error": say(n, "passkey_unsupported")}}
		}},
		appui.ButtonRule{Sel: "#passkey-add", Do: func(n *html.Node) *appui.Action {
			fill := map[string]string{"begin": "/api/account/passkey/begin", "finish": "/api/account/passkey/finish", "cancelled": say(n, "passkey_cancelled"), "error": say(n, "passkey_unsupported")}
			fill["name"] = appui.Attr(n, "data-name")
			return &appui.Action{Do: appui.Native, Target: "passkey-add", Fill: fill}
		}},
		appui.ButtonRule{Sel: "[data-telegram-btn]", Do: func(n *html.Node) *appui.Action {
			failed := say(n, "telegram_failed")
			return &appui.Action{Do: appui.Native, Target: "telegram", Fill: map[string]string{"method": "POST", "start": "/auth/telegram/start", "poll": "/auth/telegram/poll",
				"waiting": say(n, "telegram_waiting"), "error": failed, "denied": failed, "rejected": failed, "expired": failed}}
		}},
		appui.ButtonRule{Sel: "[data-magic-trigger]", Do: func(n *html.Node) *appui.Action {
			act := &appui.Action{Do: appui.Submit, URL: "/api/auth/magic", Loose: true, Then: "stay"}
			if f := appui.Closest(n, "form"); f != nil {
				act.Done = appui.Attr(f, "data-success")
				if d := appui.First(f, "[data-magic-confirm]"); d != nil {
					act.Title, act.Confirm, act.Label = appui.TextOf(appui.First(d, "h3")), appui.TextOf(appui.First(d, "p")), appui.TextOf(appui.First(d, "[data-magic-send]"))
				}
			}
			return act
		}},
		// The keys are on the page below the sheet.
		appui.ButtonRule{Sel: "a[href=#passkey-box]", Do: func(*html.Node) *appui.Action { return &appui.Action{Do: appui.Close} }},
	)
	r.Nodes = append(r.Nodes,
		appui.NodeRule{Sel: "[data-report-user]", Do: appReportUser},
		appui.NodeRule{Sel: ".upload-dropzone,#import-picker,#import-picker-youtube", Do: appUpload},
		appui.NodeRule{Sel: "#import-status", Do: func(*html.Node, *appui.Compiler) []*appui.Node {
			return []*appui.Node{{T: appui.Frame, URL: "/api/import/status"}}
		}},
		appui.NodeRule{Sel: "#passkey-name", Do: func(*html.Node, *appui.Compiler) []*appui.Node { return nil }},
		appui.NodeRule{Sel: "#timing-box", Do: appTiming},
		appui.NodeRule{Sel: "[data-integrations]", Do: appIntegrations},
		appui.NodeRule{Sel: "[data-api-keys]", Do: appKeys},
		appui.NodeRule{Sel: ".captcha-ext", Do: func(n *html.Node, _ *appui.Compiler) []*appui.Node {
			return []*appui.Node{appui.Warned("warn", appui.Attr(n, "data-unavailable"))}
		}},
	)
	r.Answers = append(r.Answers,
		appui.AnswerRule{Path: "/api/auth/register", Do: func(req *http.Request, got map[string]any) *appui.Page {
			if v, there := got["mail_sent"].(bool); !there || v {
				return nil
			}
			return &appui.Page{Go: appui.Str(got, "redirect"), Flash: &appui.Flash{Kind: "error", Text: a.appT(req)("js.mail_failed")}}
		}},
		appui.AnswerRule{Path: "/api/account/2fa/setup", Do: a.appSetup},
		appui.AnswerRule{Path: "/api/account/2fa/enable", Do: a.appRecovery},
		appui.AnswerRule{Path: "/api/account/2fa/recovery", Do: a.appRecovery},
		appui.AnswerRule{Path: "/api/account/telegram/link-token", Do: func(req *http.Request, got map[string]any) *appui.Page {
			return a.appTelegram(req, appui.Str(got, "url"))
		}},
		appui.AnswerRule{Path: "/api/account/telegram/status", Do: func(req *http.Request, got map[string]any) *appui.Page {
			if appui.Is(got, "chat_linked") {
				return &appui.Page{Go: "/settings?tab=notifications"}
			}
			return a.appTelegram(req, req.URL.Query().Get("link"))
		}},
		appui.AnswerRule{Path: "/api/friends", Do: a.appFriends},
		appui.AnswerRule{Path: "/api/import/status", Do: a.appImport},
		appui.AnswerRule{Path: "/api/account/api-keys", Do: a.appKeyList},
	)
}

func appReportUser(n *html.Node, c *appui.Compiler) []*appui.Node {
	reason := appui.Asks("", "reason", say(n, "report_user_reason"), "", 500, false)
	f := appui.Post("/api/users/report", "json", appui.Hid("username", appui.Attr(n, "data-report-user")), reason, appui.Sent(say(n, "report_abuse")))
	f.Done = say(n, "reported")
	c.AddSheet("report-user", appui.Sheet{Title: say(n, "report_abuse"), Nodes: []*appui.Node{f}})
	return []*appui.Node{{T: appui.Button, Kind: "icon", Icon: "flag", Label: say(n, "report_abuse"), Tone: "soft", Action: &appui.Action{Do: appui.OpenKind, Target: "report-user"}}}
}

// uploads are the addresses for what a field to pick a file is for.
var uploads = map[string]string{"logo": "/api/admin/logo", "avatar": "/api/admin/avatar", "avatars": "/api/profile/avatar", "banners": "/api/profile/banner"}

// appUpload sends a file as soon as it is picked.
func appUpload(n *html.Node, _ *appui.Compiler) []*appui.Node {
	in := appui.First(n, "input")
	if in == nil {
		return nil
	}
	to, said := uploads[appui.Attr(in, "data-upload")], say(n, "saved")
	if kind := appui.Attr(in, "data-import"); kind != "" {
		to, said = "/api/import/"+kind, say(n, "import_started")
	}
	f := appui.Post(to, "multipart", &appui.Node{T: appui.File, Name: "file", Label: appui.TextOf(n), Accept: appui.Attr(in, "accept")})
	f.Auto, f.Done = true, said
	return []*appui.Node{f}
}

// appTiming is when to be told about an episode: one of the usual times, or a
// number of minutes, hours or days.
func appTiming(n *html.Node, c *appui.Compiler) []*appui.Node {
	const preset, custom = "preset", "custom"
	pick := c.Field(c.ByID("timing-preset"))
	pick.ID, pick.Name = preset, preset
	f := appui.Post("/api/notifications/timing", "json", pick)
	for _, o := range pick.Options {
		if o.Value == custom {
			continue
		}
		h := appui.Hid("offset_min:int", o.Value)
		h.When = &appui.When{Field: preset, Values: []string{o.Value}}
		f.Children = append(f.Children, h)
	}
	offset, err := strconv.Atoi(appui.Attr(n, "data-offset"))
	if err != nil {
		offset = 0
	}
	unit := 1
	for _, u := range []int{1440, 60} {
		if offset != 0 && offset%u == 0 {
			unit = u
			break
		}
	}
	num, by := c.Field(c.ByID("timing-value")), c.Field(c.ByID("timing-unit"))
	num.Name, num.Value, num.Required = "offset_min:int", strconv.Itoa(offset/unit), true
	by.Name = "unit_min:int"
	for i := range by.Options {
		by.Options[i].On = by.Options[i].Value == strconv.Itoa(unit)
	}
	f.Children = append(f.Children, &appui.Node{T: appui.Group, When: &appui.When{Field: preset, Values: []string{custom}}, Children: []*appui.Node{num, by}}, appui.Sent(appui.TextOf(c.ByID("timing-save"))))
	f.Done = say(n, "saved")
	return []*appui.Node{appui.Box(appui.Head(2, appui.TextOf(appui.First(n, "h2"))), appui.Muted(appui.TextOf(appui.First(n, ".muted"))), f)}
}

// appNotifications gives the boxes of the notification settings, which a script
// sends all together, a form.
func appNotifications(doc *html.Node, _ *appui.Page) {
	main := appui.First(doc, "main")
	if main == nil || appui.First(main, "#channels-box") == nil {
		return
	}
	const id = "notify-form"
	f := newEl(atom.Form, "")
	appui.Set(f, "id", id)
	appui.Set(f, "data-autosubmit", "")
	appui.Set(f, "data-api", "/api/notifications/settings")
	appui.Set(f, "data-stay", "")
	appui.Set(f, "data-success", say(main, "saved"))
	field := func(in *html.Node, name string) {
		appui.Set(in, "value", "1")
		if appui.HasAttr(in, "disabled") {
			// The server takes a box it does not hear of for one that is off.
			on := "0"
			if appui.HasAttr(in, "checked") {
				on = "1"
			}
			f.AppendChild(hidden(name, on))
			return
		}
		appui.Set(in, "name", name)
		appui.Set(in, "form", id)
	}
	for _, in := range appui.All(main, "[data-master]") {
		field(in, "master."+appui.Attr(in, "data-master")+":bool")
	}
	for _, in := range appui.All(main, "[data-cat]") {
		field(in, "prefs."+appui.Attr(in, "data-cat")+"."+appui.Attr(in, "data-ch")+":bool")
		// The column says what the box is for.
		appui.Unset(in, "aria-label")
	}
	for _, x := range appui.All(main, "#channels-box") {
		for _, t := range appui.All(x, ".notify-text") {
			if b := appui.First(t, "strong"); b != nil {
				appui.Remove(b)
			}
		}
	}
	// The heading of the page stays its first part.
	before := main.FirstChild
	if h := appui.First(main, "h1"); h != nil && h.Parent == main {
		before = h.NextSibling
	}
	main.InsertBefore(f, before)
}

// appIntegrations is what the app does with the phone itself: its texts, the rest is
// the app's.
func appIntegrations(n *html.Node, _ *appui.Compiler) []*appui.Node {
	out := &appui.Node{T: "integrations", Labels: says(n, "int_")}
	rows := []map[string]any{}
	for _, row := range appui.All(n, ".row") {
		r := map[string]any{"title": appui.TextOf(appui.First(row, "strong")), "text": appui.TextOf(appui.First(row, ".muted"))}
		does := []map[string]any{}
		for _, b := range appui.All(row, "[data-int]") {
			does = append(does, map[string]any{"do": appui.Attr(b, "data-int"), "label": appui.TextOf(b)})
		}
		if s := appui.First(row, "[data-int-status]"); s != nil {
			r["status"] = appui.Attr(s, "data-int-status")
		}
		r["buttons"] = does
		rows = append(rows, r)
	}
	out.Data = map[string]any{"rows": rows}
	return []*appui.Node{appui.Box(appui.Head(2, appui.TextOf(appui.First(n, "h2"))), appui.Muted(appui.TextOf(appui.First(n, ".muted"))), out)}
}

func appKeys(n *html.Node, c *appui.Compiler) []*appui.Node {
	box := appui.Box(appui.Head(2, appui.TextOf(appui.First(n, "h2"))))
	for _, x := range appui.All(n, "p.muted") {
		if l := appui.First(x, "a"); l != nil {
			box.Children = append(box.Children, appui.Btn(appui.TextOf(l), "soft", &appui.Action{Do: appui.Download, Href: appui.Attr(l, "href")}),
				&appui.Node{T: appui.Text, Spans: []appui.Span{{Text: appui.TextOf(appui.First(x, "code")), Code: true}}})
			continue
		}
		box.Children = append(box.Children, appui.Muted(appui.TextOf(x)))
	}
	if form := c.ByID("api-key-form"); form != nil {
		f := appui.Post("/api/account/api-keys", "json")
		for _, in := range appui.All(form, "input") {
			k := c.Field(in)
			if k == nil {
				// Another answer of a question the form has already.
				continue
			}
			if k.Name == "scope" {
				k.Name = "scopes[]"
			}
			f.Children = append(f.Children, k)
		}
		f.Children = append(f.Children, appui.Sent(appui.TextOf(appui.First(form, "button"))))
		box.Children = append(box.Children, f)
	}
	box.Children = append(box.Children, &appui.Node{T: appui.Frame, URL: "/api/account/api-keys"})
	return []*appui.Node{box}
}

func (a *App) appKeyList(r *http.Request, got map[string]any) *appui.Page {
	t := a.appT(r)
	if key := appui.Str(got, "key"); key != "" {
		return &appui.Page{Title: t("integrations.api_title"), Nodes: []*appui.Node{appui.Warned("warn", t("integrations.api_created")),
			{T: appui.Text, Spans: []appui.Span{{Text: key, Code: true}}}, appui.Btn(t("settings.copy"), "", &appui.Action{Do: appui.Copy, Text: key}),
			appui.Btn(t("settings.done"), "soft", &appui.Action{Do: appui.Go, Href: "/settings?tab=integrations"})}}
	}
	if r.Method != http.MethodGet {
		return nil
	}
	p := &appui.Page{}
	for _, k := range appui.Items(got, "keys") {
		used := t("js.int_api_never")
		if s := appui.Str(k, "last_used_at"); s != "" {
			used = s
		}
		last := appui.Fact(t("js.int_api_last_used"), used)
		if at, ok := readTime(used); ok {
			last = appui.Fact(t("js.int_api_last_used"), "")
			last.Spans = append(last.Spans, appui.Span{Time: at.UTC().Format("2006-01-02T15:04:05Z"), Form: "datetime"})
		}
		revoke := jsonCall("/api/account/api-keys/"+appui.Str(k, "id")+"/revoke", nil)
		revoke.Confirm, revoke.Label, revoke.Done = t("js.int_api_revoke_confirm"), t("js.int_api_revoke"), t("js.int_key_revoked")
		p.Nodes = append(p.Nodes, appui.Box(&appui.Node{T: appui.Text, Spans: []appui.Span{{Text: appui.Str(k, "label") + " ", Bold: true}, {Text: appui.Str(k, "prefix"), Code: true}}},
			appui.Muted(strings.Join(appui.Texts(k, "scopes"), ", ")), last, appui.Btn(t("js.int_api_revoke"), "bad", revoke)))
	}
	if len(p.Nodes) == 0 {
		p.Nodes = append(p.Nodes, appui.Muted(t("js.int_api_none")))
	}
	return p
}

func (a *App) appSetup(r *http.Request, got map[string]any) *appui.Page {
	t := a.appT(r)
	secret := appui.Str(got, "secret")
	f := appui.Post("/api/account/2fa/enable", "json", &appui.Node{T: appui.Input, Kind: "code", Name: "code", Label: t("tfa_code"), Required: true}, appui.Sent(t("settings.twofa_confirm")))
	return &appui.Page{Title: t("settings.twofa"), Nodes: []*appui.Node{appui.Muted(t("settings.twofa_hint")), {T: appui.Image, Src: appui.Str(got, "qr")},
		appui.Muted(t("settings.twofa_secret")), {T: appui.Text, Spans: []appui.Span{{Text: secret, Code: true}}},
		appui.Btn(t("settings.copy"), "soft", &appui.Action{Do: appui.Copy, Text: secret}), f}}
}

// appRecovery shows the codes that are only given once.
func (a *App) appRecovery(r *http.Request, got map[string]any) *appui.Page {
	codes := appui.Texts(got, "recovery_codes")
	if len(codes) == 0 {
		return nil
	}
	t := a.appT(r)
	all := strings.Join(codes, "\n")
	return &appui.Page{Title: t("settings.recovery_title"), Nodes: []*appui.Node{appui.Warned("warn", t("settings.recovery_save")),
		{T: appui.Text, Spans: []appui.Span{{Text: all, Code: true}}}, appui.Btn(t("settings.copy"), "", &appui.Action{Do: appui.Copy, Text: all}),
		appui.Btn(t("settings.done"), "soft", &appui.Action{Do: appui.Go, Href: "/settings?tab=account"})}}
}

// appTelegram waits until the person has opened the bot at link.
func (a *App) appTelegram(r *http.Request, link string) *appui.Page {
	if !strings.HasPrefix(link, "tg://resolve?") {
		return nil
	}
	t := a.appT(r)
	return &appui.Page{Title: t("notif.telegram_connect"), Refresh: 3, URL: "/api/account/telegram/status?link=" + url.QueryEscape(link), Nodes: []*appui.Node{
		appui.Txt(t("notif.telegram_waiting")), appui.Btn(t("notif.telegram_connect"), "", &appui.Action{Do: appui.Outside, Href: link})}}
}

// appFriends is the list of friends and requests, or more of one part of it.
func (a *App) appFriends(r *http.Request, got map[string]any) *appui.Page {
	t := a.appT(r)
	const back = "/api/friends"
	person := func(p map[string]any, buttons ...*appui.Node) *appui.Node {
		name := appui.Str(p, "username")
		row := appui.Row()
		if src := appui.Str(p, "avatar"); src != "" {
			row.Children = append(row.Children, &appui.Node{T: appui.Image, Kind: "small", Src: src})
		}
		row.Children = append(row.Children, &appui.Node{T: appui.Text, Spans: []appui.Span{{Text: appui.Str(p, "name") + " ", Bold: true, Href: "/u/" + url.PathEscape(name)}, {Text: "@" + name, Muted: true}}})
		row.Children = append(row.Children, buttons...)
		return row
	}
	act := func(label, tone, to string, body map[string]any, confirm, said string) *appui.Node {
		c := jsonCall(to, body)
		c.Then, c.Confirm, c.Done = back, confirm, said
		return appui.Btn(label, tone, c)
	}
	part := func(key string) []*appui.Node {
		var out []*appui.Node
		for _, p := range appui.Items(got, key) {
			who := func(more ...any) map[string]any {
				b := map[string]any{"username": appui.Str(p, "username")}
				for i := 0; i+1 < len(more); i += 2 {
					b[more[i].(string)] = more[i+1]
				}
				return b
			}
			switch key {
			case "incoming":
				out = append(out, person(p, act(t("js.friend_accept"), "", "/api/friends/respond", who("accept", true), "", t("js.friend_now")),
					act(t("js.friend_decline"), "soft", "/api/friends/respond", who("accept", false), "", "")))
			case "outgoing":
				out = append(out, person(p, act(t("js.friend_cancel"), "soft", "/api/friends/remove", who(), "", "")))
			default:
				out = append(out, person(p, act(t("js.friend_remove"), "soft", "/api/friends/remove", who(), t("js.friend_remove_confirm"), "")))
			}
		}
		if appui.Is(got, key+"_more") {
			offset, err := strconv.Atoi(r.URL.Query().Get(key + "_offset"))
			if err != nil {
				offset = 0
			}
			out = append(out, &appui.Node{T: appui.Frame, Kind: "more", Label: t("js.feed_more"), URL: fmt.Sprintf("%s?part=%s&%s_offset=%d", back, key, key, offset+len(appui.Items(got, key)))})
		}
		return out
	}
	if key := r.URL.Query().Get("part"); key == "friends" || key == "incoming" || key == "outgoing" {
		return &appui.Page{Nodes: part(key)}
	}
	add := appui.Post("/api/friends/request", "json", appui.Asks("", "username", t("js.friends_username"), "", 64, true), appui.Sent(t("js.friend_add")))
	add.Then, add.Done = back, t("js.friend_sent")
	p := &appui.Page{Title: t("js.friends_title"), URL: back, Nodes: []*appui.Node{add}}
	if in := part("incoming"); len(in) > 0 {
		p.Nodes = append(append(p.Nodes, appui.Head(3, t("js.friends_requests"))), in...)
	}
	friends := part("friends")
	if len(friends) == 0 {
		friends = []*appui.Node{appui.Muted(t("js.friends_none"))}
	}
	p.Nodes = append(append(p.Nodes, appui.Head(3, t("js.friend_friends"))), friends...)
	if out := part("outgoing"); len(out) > 0 {
		p.Nodes = append(append(p.Nodes, appui.Head(3, t("js.friends_sent"))), out...)
	}
	return p
}

func (a *App) appImport(r *http.Request, got map[string]any) *appui.Page {
	p := &appui.Page{Nodes: []*appui.Node{}}
	job := appui.Obj(got, "job")
	status := appui.Str(job, "status")
	if status == "" {
		return p
	}
	t := a.appT(r)
	done, total := appui.Int(job, "shows_done"), appui.Int(job, "total")
	line := t("js.import_failed")
	switch status {
	case "pending":
		line = t("js.import_pending")
	case "running":
		line = t("js.import_running", done, total)
	case "done":
		line = t("js.import_done")
	}
	box := appui.Box(appui.Head(2, t("import.progress")), appui.Txt(line))
	if total > 0 {
		box.Children = append(box.Children, &appui.Node{T: appui.Progress, Value: strconv.FormatInt(done, 10), Max: strconv.FormatInt(total, 10)})
	}
	if status == "done" || status == "running" {
		box.Children = append(box.Children, appui.Txt(t("js.import_shows", appui.Int(job, "matched"), total)), appui.Txt(t("js.import_follows", appui.Int(job, "follows_added"))),
			appui.Txt(t("js.import_episodes", appui.Int(job, "episodes_added"))))
		if n := appui.Int(job, "episodes_skipped"); n > 0 {
			box.Children = append(box.Children, appui.Txt(t("js.import_skipped", n)))
		}
	}
	if un := appui.Items(job, "unmatched"); len(un) > 0 {
		box.Children = append(box.Children, appui.Head(3, t("import.unmatched")))
		for _, u := range un {
			box.Children = append(box.Children, appui.Txt(appui.Str(u, "name")+" ("+t("js.import_reason_"+appui.Str(u, "reason"))+")"))
		}
	}
	p.Nodes = append(p.Nodes, box)
	if appui.Is(job, "active") {
		p.Refresh = 3
	}
	return p
}
