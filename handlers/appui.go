package handlers

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/CarlSinclair/csuit-libs/appui"
	"tvt/assets"
	"tvt/auth"
	"tvt/logger"
)

// appRules says what the scripts of the pages do, for the app that draws the
// pages itself.
func (a *App) appRules() *appui.RuleSet {
	r := &appui.RuleSet{
		Style:  appui.StyleOf(assets.FS, "static/app.css"),
		Signed: func(r *http.Request) bool { return auth.UserFrom(r.Context()) != nil },
		// Every refusal comes with its text already.
		Problem: func(_ *http.Request, got map[string]any) string { return appui.Str(got, "error") },
		Drop: []string{"[data-modal-close]", ".fallback", ".hp", ".topbar", ".bottomnav", "[data-app-missing]", ".slug-status", "[data-lang-resolved]",
			"#m-friends", "#m-recovery", "#m-user-edit", "#m-server-remove"},
		Prepare: []func(*html.Node, *appui.Page){appTexts, appLayout, appMarkup, appForms},
		Finish:  []func(*html.Node, *appui.Page){appUnticked},
		Forms:   []appui.FormRule{{Sel: "form[data-api]", Do: appForm}, {Sel: "form[data-swap]", Do: appSwap}},
	}
	a.appShows(r)
	a.appAccount(r)
	a.appAdmin(r)
	return r
}

// appMove sends the app on where a browser would be redirected.
func appMove(w http.ResponseWriter, r *http.Request, target string) {
	appui.Send(w, r, http.StatusOK, &appui.Page{Go: target})
}

func (a *App) appT(r *http.Request) func(string, ...any) string {
	lang := a.I18n.Request(r, "")
	if u := auth.UserFrom(r.Context()); u != nil {
		lang = a.I18n.Request(r, u.Locale)
	}
	return func(key string, args ...any) string { return a.I18n.T(lang, key, args...) }
}

const sayPrefix = "say-"

// appTexts puts the texts of the page's scripts where the rules find them, before
// the scripts are left out.
func appTexts(doc *html.Node, p *appui.Page) {
	root, src := appui.First(doc, "html"), appui.First(doc, "#i18n")
	if root == nil || src == nil || src.FirstChild == nil {
		return
	}
	texts := map[string]string{}
	if err := json.Unmarshal([]byte(src.FirstChild.Data), &texts); err != nil {
		logger.Error("appui: read the texts of %s: %v", p.URL, err)
		return
	}
	for k, v := range texts {
		root.Attr = append(root.Attr, html.Attribute{Key: sayPrefix + k, Val: v})
	}
}

// say is the text the page's scripts have under key.
func say(n *html.Node, key string) string {
	for n.Parent != nil && n.Data != "html" {
		n = n.Parent
	}
	if n.Type == html.DocumentNode {
		if n = appui.First(n, "html"); n == nil {
			return ""
		}
	}
	return appui.Attr(n, sayPrefix+key)
}

// says are the texts starting with one of the prefixes.
func says(n *html.Node, prefixes ...string) map[string]string {
	for n.Parent != nil && n.Data != "html" {
		n = n.Parent
	}
	out := map[string]string{}
	for _, x := range n.Attr {
		k, ok := strings.CutPrefix(x.Key, sayPrefix)
		for _, p := range prefixes {
			if ok && strings.HasPrefix(k, p) {
				out[k] = x.Val
			}
		}
	}
	return out
}

func newEl(tag atom.Atom, class string, kids ...*html.Node) *html.Node {
	n := &html.Node{Type: html.ElementNode, DataAtom: tag, Data: tag.String()}
	if class != "" {
		appui.Set(n, "class", class)
	}
	for _, k := range kids {
		appui.Remove(k)
		n.AppendChild(k)
	}
	return n
}

func textNode(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: s} }

func rename(n *html.Node, tag atom.Atom) { n.DataAtom, n.Data = tag, tag.String() }

func addClass(n *html.Node, class string) {
	appui.Set(n, "class", strings.TrimSpace(appui.Attr(n, "class")+" "+class))
}

// around puts a new element in the place of n, with n in it.
func around(n *html.Node, class string) *html.Node {
	box := newEl(atom.Div, class)
	n.Parent.InsertBefore(box, n)
	appui.Remove(n)
	box.AppendChild(n)
	return box
}

func after(n, next *html.Node) { n.Parent.InsertBefore(next, n.NextSibling) }

func hidden(name, value string) *html.Node {
	n := newEl(atom.Input, "")
	appui.Set(n, "type", "hidden")
	appui.Set(n, "name", name)
	appui.Set(n, "value", value)
	return n
}

func iconName(n *html.Node) string {
	if u := appui.First(n, "use"); u != nil {
		_, id, _ := strings.Cut(appui.Attr(u, "href"), "#")
		return strings.TrimPrefix(id, "fa-")
	}
	return ""
}

func jsonCall(url string, body map[string]any) *appui.Action {
	if body == nil {
		body = map[string]any{}
	}
	return &appui.Action{Do: appui.Call, Method: http.MethodPost, URL: url, Body: body}
}

// appLayout reads what stands around every page.
func appLayout(doc *html.Node, p *appui.Page) {
	for _, m := range appui.All(doc, "meta[name=csrf]") {
		appui.Set(m, "name", "csrf-token")
	}
	main := appui.First(doc, "main")
	if img := appui.First(doc, ".brand-logo"); img != nil {
		p.Logo, p.Brand = appui.Attr(img, "src"), appui.Attr(img, "alt")
	}
	var foot appui.NavGroup
	links := appui.First(doc, ".footer-links")
	if links != nil {
		for _, l := range appui.All(links, "a") {
			foot.Items = append(foot.Items, appui.NavItem{Label: appui.TextOf(l), Href: appui.Attr(l, "href"), Icon: "file"})
		}
	}
	nav := appui.First(doc, "nav.nav")
	if nav == nil {
		if links != nil && main != nil {
			main.AppendChild(newEl(atom.Hr, ""))
			appui.Remove(links)
			rename(links, atom.Div)
			main.AppendChild(links)
		}
		return
	}
	icons := map[string]string{}
	if b := appui.First(doc, "nav.bottomnav"); b != nil {
		for _, l := range appui.All(b, "a") {
			icons[appui.Attr(l, "href")] = iconName(l)
		}
	}
	var group appui.NavGroup
	for _, l := range appui.All(nav, "a") {
		href := appui.Attr(l, "href")
		group.Items = append(group.Items, appui.NavItem{Label: appui.TextOf(l), Href: href, Icon: icons[href], Active: appui.HasAttr(l, "aria-current")})
	}
	at, _, _ := strings.Cut(p.URL, "?")
	hint := ""
	if s := appui.First(doc, "form.search"); s != nil {
		label := ""
		if in := appui.First(s, "input"); in != nil {
			label, hint = appui.Attr(in, "aria-label"), appui.Attr(in, "placeholder")
		}
		group.Items = append(group.Items, appui.NavItem{Label: label, Href: "/search", Icon: "search", Active: at == "/search"})
		if at == "/search" && main != nil {
			if x := appui.First(s, "#suggest"); x != nil {
				appui.Remove(x)
			}
			if u, err := url.Parse(p.URL); err != nil {
				logger.Warn("appui: read the address of a search: %v", err)
			} else if kind := u.Query().Get("kind"); kind != "" {
				s.AppendChild(hidden("kind", kind))
			}
			appui.Remove(s)
			main.InsertBefore(s, main.FirstChild)
		}
	}
	p.Nav, p.NoDrawer = []appui.NavGroup{group}, true
	if at == "/" {
		p.Top = &appui.Top{Search: "/search", Label: hint}
	}
	p.Push = &appui.Push{Prefix: "/api/account/push"}
	if b := appui.First(doc, ".banner"); b != nil && main != nil {
		appui.Remove(b)
		addClass(b, "alert alert-warning")
		main.InsertBefore(b, main.FirstChild)
	}
	if acct := appui.First(doc, "#account-menu"); acct != nil {
		p.Person = appui.TextOf(appui.First(acct, ".user-name"))
		if menu := appui.First(acct, ".menu"); menu != nil {
			for _, m := range appui.All(menu, "a,button") {
				b := &appui.Node{T: appui.Button, Label: withBadge(m), Icon: iconName(m)}
				switch {
				case appui.HasAttr(m, "data-friends-open"):
					b.Action = &appui.Action{Do: appui.Go, Href: "/api/friends"}
				case appui.HasAttr(m, "data-logout"):
					b.Action = jsonCall("/api/auth/logout", nil)
				default:
					b.Action = &appui.Action{Do: appui.Go, Href: appui.Attr(m, "href")}
				}
				p.Menu = append(p.Menu, b)
			}
		}
		for _, l := range foot.Items {
			if l.Href != "/welcome" {
				p.Menu = append(p.Menu, &appui.Node{T: appui.Button, Label: l.Label, Icon: l.Icon, Action: &appui.Action{Do: appui.Go, Href: l.Href}})
			}
		}
		appui.Remove(acct)
	}
}

// withBadge is a label with the number it carries set apart.
func withBadge(n *html.Node) string {
	label := appui.TextOf(n)
	b := appui.First(n, ".badge,.count")
	if b == nil || appui.TextOf(b) == "" {
		return label
	}
	return strings.TrimSpace(strings.TrimSuffix(label, appui.TextOf(b))) + " (" + appui.TextOf(b) + ")"
}

var storedTimes = []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"}

func readTime(s string) (time.Time, bool) {
	for _, f := range storedTimes {
		if at, err := time.Parse(f, s); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// appMarkup turns what only a style sheet explains into what the app understands.
func appMarkup(doc *html.Node, p *appui.Page) {
	main := appui.First(doc, "main")
	if main == nil {
		return
	}
	for _, d := range appui.All(doc, "dialog.modal") {
		rename(d, atom.Div)
	}
	if h := appui.First(main, "h1"); h != nil && appui.Closest(h, ".modal") == nil {
		appui.Remove(h)
		main.InsertBefore(h, main.FirstChild)
	}
	for _, n := range appui.All(main, ".panel") {
		switch n.Data {
		case "form":
			around(n, "card")
		case "details":
		default:
			rename(n, atom.Div)
			addClass(n, "card")
		}
	}
	for _, n := range appui.All(main, "article.feed-item") {
		addClass(n, "card")
	}
	for _, n := range appui.All(main, ".notice") {
		rename(n, atom.Div)
		if appui.HasClass(n, "err") || appui.HasClass(n, "error") {
			addClass(n, "alert alert-error")
		} else {
			addClass(n, "alert")
		}
	}
	for _, n := range appui.All(main, ".actions,.pager,.pager-nav,.row,.toolbar,.card-actions,.modal-actions,.notify-actions,.hero-actions,.contact-options,.upload-row,.profile-actions,.page-head,.footer-links,.faq-foot") {
		rename(n, atom.Div)
		addClass(n, "actions")
	}
	for _, list := range appui.All(main, "ul.blocked") {
		rename(list, atom.Div)
		for _, li := range appui.All(list, "li") {
			rename(li, atom.Div)
			addClass(li, "actions")
		}
	}
	for _, n := range appui.All(main, ".pager") {
		for _, l := range appui.All(n, "a.chip") {
			appui.Set(l, "class", "btn outline")
		}
	}
	for _, n := range appui.All(main, ".arr-l") {
		n.AppendChild(textNode("‹"))
	}
	for _, n := range appui.All(main, ".arr-r") {
		n.AppendChild(textNode("›"))
	}
	for _, m := range appui.All(main, ".meta") {
		for i, s := range appui.All(m, "span") {
			if i > 0 && s.Parent == m {
				m.InsertBefore(textNode(" · "), s)
			}
		}
	}
	for _, m := range appui.All(main, ".row-main,.notify-text,.person-main") {
		for _, s := range appui.All(m, "span") {
			if s.Parent == m && s.PrevSibling != nil {
				m.InsertBefore(newEl(atom.Br, ""), s)
			}
		}
	}
	for _, s := range appui.All(main, ".star") {
		if x := appui.Closest(s, ".feed-stars"); x != nil && !appui.HasClass(s, "on") {
			appui.Remove(s)
		}
	}
	for _, t := range appui.All(main, "time") {
		s := appui.Attr(t, "datetime")
		if s == "" {
			s = appui.Attr(t, "data-ts")
		}
		if at, ok := readTime(s); ok {
			appui.Set(t, "datetime", at.UTC().Format(time.RFC3339))
			appui.Set(t, "data-local", "datetime")
		}
	}
	// The text of a label is the name of its field, so what else stands in it moves out.
	for _, l := range appui.All(main, "label") {
		if appui.First(l, "input,select,textarea") == nil {
			continue
		}
		for _, x := range appui.All(l, "small,button") {
			appui.Remove(x)
			after(l, x)
		}
	}
	for _, c := range appui.All(main, ".captcha-game-container") {
		appui.Set(c, "data-label-busy", appui.Attr(c, "data-wait-label"))
		if f := appui.Closest(c, "form"); f != nil {
			for _, b := range appui.All(f, "button") {
				appui.Unset(b, "disabled")
			}
		}
	}
}

// appForms gives the fields of the forms sent as JSON their types.
func appForms(doc *html.Node, _ *appui.Page) {
	for _, f := range appui.All(doc, "form[data-api]") {
		for _, in := range appui.All(f, "input") {
			if appui.Attr(in, "type") == "checkbox" && appui.Attr(in, "name") != "" {
				appui.Set(in, "name", appui.Attr(in, "name")+":bool")
				appui.Set(in, "value", "1")
			}
		}
	}
	// Hiding the comments and deleting them exclude each other.
	for _, box := range appui.All(doc, ".comment-toggles") {
		var hide, del *html.Node
		for _, in := range appui.All(box, "input") {
			switch appui.Attr(in, "name") {
			case "hide_comments:bool":
				hide = in
			case "delete_comments:bool":
				del = in
			}
		}
		if hide != nil && del != nil {
			whenField(appui.Closest(hide, ".flex"), appui.Attr(del, "id"), "", "0")
		}
	}
}

// whenField shows n while the field has one of the values.
func whenField(n *html.Node, field string, values ...string) {
	if n == nil {
		return
	}
	box := around(n, "")
	appui.Set(box, "data-when-name", field)
	appui.Set(box, "data-when-value", strings.Join(values, "|"))
}

// appForm sends a form as the pages' script does.
func appForm(n *html.Node, f *appui.Node) {
	f.Method, f.URL, f.Enc = http.MethodPost, appui.Attr(n, "data-api"), "json"
	if appui.HasAttr(n, "data-stay") {
		f.Then = "stay"
	}
	if appui.First(n, "[data-magic-trigger]") == nil {
		f.Done = appui.Attr(n, "data-success")
	}
}

// appSwap sends a form of the shared pages, which stays as it is.
func appSwap(n *html.Node, f *appui.Node) {
	f.Then, f.Done = "stay", appui.Attr(n, "data-swap-ok")
}

// appUnticked makes a box that is not ticked say so.
func appUnticked(_ *html.Node, p *appui.Page) {
	p.Walk(func(n *appui.Node) bool {
		if (n.T == appui.Switch || n.T == appui.Check) && (strings.HasSuffix(n.Name, ":bool") || strings.HasSuffix(n.Name, ":not")) {
			n.Else = "0"
		}
		return true
	})
}
