package handlers

import (
	"net/http"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/CarlSinclair/csuit-libs/appui"
)

func (a *App) appAdmin(r *appui.RuleSet) {
	r.Prepare = append(r.Prepare, func(doc *html.Node, _ *appui.Page) {
		if box := appui.First(doc, ".pg-same-as"); box != nil {
			whenField(box, "pg-same-on", "1")
		}
	})
	on := func(attr, path string, make func(n *html.Node, act *appui.Action)) appui.ButtonRule {
		return appui.ButtonRule{Sel: "[" + attr + "]", Do: func(n *html.Node) *appui.Action {
			act := jsonCall(path, nil)
			if make != nil {
				make(n, act)
			}
			return act
		}}
	}
	// The number of a report or an account is part of the address.
	of := func(attr, base, verb string, body map[string]any, confirm string) appui.ButtonRule {
		return appui.ButtonRule{Sel: "[" + attr + "]", Do: func(n *html.Node) *appui.Action {
			act := jsonCall(base+appui.Attr(n, attr)+verb, body)
			if confirm != "" {
				act.Confirm, act.Label = say(n, confirm), appui.TextOf(n)
			}
			return act
		}}
	}
	r.Buttons = append(r.Buttons,
		on("data-restart", "/api/admin/restart", func(n *html.Node, act *appui.Action) {
			act.Confirm, act.Then, act.Done = appui.Attr(n, "data-confirm"), "stay", say(n, "restarting")
		}),
		on("data-logo-remove", "/api/admin/logo/remove", nil),
		on("data-avatar-remove", "/api/admin/avatar/remove", nil),
		on("data-server-block", "/api/admin/servers/block", func(n *html.Node, act *appui.Action) {
			act.Body["host"], act.Body["blocked"] = appui.Attr(n, "data-server-block"), appui.Attr(n, "data-blocked") == "1"
		}),
		on("data-server-approve", "/api/admin/servers/share", func(n *html.Node, act *appui.Action) {
			act.Body["host"], act.Body["share"] = appui.Attr(n, "data-server-approve"), true
		}),
		on("data-pages-action", "/api/admin/pages", func(n *html.Node, act *appui.Action) {
			act.Body["action"], act.Confirm, act.Done = appui.Attr(n, "data-pages-action"), appui.Attr(n, "data-confirm"), say(n, "saved")
			if appui.HasAttr(n, "data-page-id") {
				act.Body["page_id"] = appui.Attr(n, "data-page-id")
			}
		}),
		of("data-admin-resolve", "/api/admin/comments/", "/resolve", nil, ""),
		of("data-admin-delete", "/api/admin/comments/", "/delete", nil, "delete_confirm"),
		of("data-admin-ban", "/api/admin/users/", "/ban", map[string]any{"banned": true}, "ban_confirm"),
		of("data-admin-dismiss-user", "/api/admin/users/", "/dismiss-reports", nil, ""),
		appui.ButtonRule{Sel: "[data-user-reset]", Do: func(n *html.Node) *appui.Action {
			act := jsonCall("/api/admin/users/"+appui.Attr(n, "data-user-reset")+"/reset-password", nil)
			act.Then, act.Done = "stay", say(n, "admin_reset_sent")
			return act
		}},
		appui.ButtonRule{Sel: "[data-config-test]", Do: func(*html.Node) *appui.Action {
			return &appui.Action{Do: appui.Submit, URL: "/api/admin/config/test", Loose: true}
		}},
	)
	r.Nodes = append(r.Nodes,
		appui.NodeRule{Sel: "#signups-switch", Do: func(n *html.Node, c *appui.Compiler) []*appui.Node {
			return switchForm(c.Field(n), "/api/admin/signups", "closed:not", say(n, "saved"))
		}},
		appui.NodeRule{Sel: "#federation-switch", Do: func(n *html.Node, c *appui.Compiler) []*appui.Node {
			return switchForm(c.Field(n), "/api/admin/config", "federation:bool", say(n, "saved"), appui.Hid("group", "federation"))
		}},
		appui.NodeRule{Sel: "[data-user-edit]", Do: appUserEdit},
		appui.NodeRule{Sel: "[data-server-remove]", Do: appServerRemove},
	)
	r.Answers = append(r.Answers, appui.AnswerRule{Path: "/api/admin/config/test", Do: func(req *http.Request, got map[string]any) *appui.Page {
		return &appui.Page{Title: a.appT(req)("js.config_test_ok"), Nodes: []*appui.Node{appui.Txt(appui.Str(got, "detail"))}}
	}})
}

// switchForm is one switch that is sent as soon as it is turned.
func switchForm(k *appui.Node, to, name, said string, more ...*appui.Node) []*appui.Node {
	k.Name, k.Value, k.Else = name, "1", "0"
	f := appui.Post(to, "json", append(more, k)...)
	f.Auto, f.Done = true, said
	return []*appui.Node{f}
}

func setValue(box *html.Node, name, value string) {
	for _, in := range appui.All(box, "input") {
		if appui.Attr(in, "name") == name {
			appui.Set(in, "value", value)
		}
	}
}

// appUserEdit makes the sheet to edit one account from the one all of them share.
func appUserEdit(n *html.Node, c *appui.Compiler) []*appui.Node {
	tmpl := c.ByID("m-user-edit")
	if tmpl == nil {
		return nil
	}
	id := appui.Attr(n, "data-user-edit")
	base := "/api/admin/users/" + id
	m := appui.Clone(tmpl)
	form, zone := appui.First(m, "#user-edit-form"), appui.First(m, "#user-edit-status")
	if form == nil || zone == nil {
		return nil
	}
	title := appui.TextOf(appui.First(form, "h2")) + " @" + appui.Attr(n, "data-username")
	appui.Remove(appui.First(form, "h2"))
	appui.Set(form, "data-api", base+"/update")
	setValue(form, "username", appui.Attr(n, "data-username"))
	setValue(form, "display", appui.Attr(n, "data-display"))
	setValue(form, "email", appui.Attr(n, "data-email"))
	if appui.Attr(n, "data-verified") == "1" {
		appui.Set(appui.First(form, "#user-edit-verified"), "checked", "")
	}
	if b := appui.First(form, "[data-user-reset]"); b != nil {
		appui.Set(b, "data-user-reset", id)
		if appui.Attr(n, "data-email") == "" {
			appui.Set(b, "disabled", "")
		}
	}
	appui.Remove(zone)
	form.Parent.AppendChild(zone)
	guarded := appui.Attr(n, "data-protected") == "1"
	if note := appui.First(zone, "#user-edit-protected"); note != nil {
		if guarded {
			appui.Unset(note, "hidden")
		} else {
			appui.Remove(note)
		}
	}
	for _, row := range appui.All(zone, ".danger-row") {
		if guarded {
			appui.Remove(row)
			continue
		}
		b := appui.First(row, "button")
		if b == nil {
			continue
		}
		rename(row, atom.Form)
		appui.Set(row, "data-success", appui.Attr(form, "data-success"))
		appui.Set(row, "data-confirm", appui.Attr(b, "data-confirm"))
		toggle := func(state, path, name string) {
			was := appui.Attr(n, state) == "1"
			appui.Set(row, "data-api", base+path)
			label, value := appui.Attr(b, "data-on"), "1"
			if was {
				// Nothing is to be hidden or deleted when an account is let back in.
				label, value = appui.Attr(b, "data-off"), "0"
				appui.Unset(row, "data-confirm")
				appui.Remove(appui.First(row, ".comment-toggles"))
			}
			row.AppendChild(hidden(name+":bool", value))
			// The templates write a value whose name begins with "on" as a script would.
			b.AppendChild(textNode(strings.Trim(label, `"`)))
		}
		switch {
		case appui.HasAttr(b, "data-user-ban"):
			toggle("data-banned", "/ban", "banned")
		case appui.HasAttr(b, "data-user-deactivate"):
			toggle("data-deactivated", "/deactivate", "deactivated")
		default:
			appui.Set(row, "data-api", base+"/delete")
		}
		appui.Set(b, "type", "submit")
	}
	// The texts of the scripts are found from the page's root.
	tmpl.Parent.AppendChild(m)
	c.AddSheet("user-"+id, appui.Sheet{Title: title, Nodes: c.Children(m)})
	appui.Remove(m)
	return []*appui.Node{{T: appui.Button, Label: appui.Attr(n, "aria-label"), Icon: "edit", Tone: "soft", Action: &appui.Action{Do: appui.OpenKind, Target: "user-" + id}}}
}

// appServerRemove is the sheet that asks what goes with a server that is blocked or forgotten.
func appServerRemove(n *html.Node, c *appui.Compiler) []*appui.Node {
	host, mode := appui.Attr(n, "data-server-remove"), appui.Attr(n, "data-mode")
	b := appui.Btn(appui.TextOf(n), "soft", &appui.Action{Do: appui.OpenKind, Target: mode + "-" + host})
	f := appui.Post("/api/admin/servers/"+mode, "json", appui.Txt(appui.Attr(n, "data-confirm")), appui.Hid("host", host))
	if mode == "block" {
		b.Tone = "bad"
		f.Children = append(f.Children, appui.Hid("blocked:bool", "1"))
	}
	tmpl := c.ByID("m-server-remove")
	title := host
	if tmpl != nil {
		title = appui.TextOf(appui.First(tmpl, "h2")) + " " + host
		for _, in := range appui.All(tmpl, "input") {
			k := c.Field(in)
			if k.Name = appui.Attr(in, "name") + ":bool"; k.Value == "on" {
				k.Value = "1"
			}
			f.Children = append(f.Children, k)
		}
	}
	send := appui.Sent(appui.Attr(n, "data-label"))
	send.Tone = "bad"
	f.Children = append(f.Children, send)
	c.AddSheet(mode+"-"+host, appui.Sheet{Title: title, Nodes: []*appui.Node{f}})
	return []*appui.Node{b}
}
