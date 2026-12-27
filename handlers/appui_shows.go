package handlers

import (
	"net/http"
	"net/url"
	"strconv"

	"golang.org/x/net/html"

	"github.com/CarlSinclair/csuit-libs/appui"
	"tvt/logger"
)

func (a *App) appShows(r *appui.RuleSet) {
	r.Drop = append(r.Drop, "#home-upcoming", "#home-feed", ".legend")
	r.Nodes = append(r.Nodes,
		appui.NodeRule{Sel: ".tabs", Do: appTabs},
		appui.NodeRule{Sel: ".season-links", Do: appSeasons},
		appui.NodeRule{Sel: ".grid", Do: func(n *html.Node, _ *appui.Compiler) []*appui.Node { return posters(appui.All(n, "a.card")) }},
		appui.NodeRule{Sel: ".cal-list", Do: appDay},
		appui.NodeRule{Sel: ".upnext-item", Do: appUpNext},
		appui.NodeRule{Sel: ".ep-card", Do: appEpisode},
		appui.NodeRule{Sel: ".stars", Do: func(n *html.Node, _ *appui.Compiler) []*appui.Node { return []*appui.Node{stars(n)} }},
		appui.NodeRule{Sel: ".star-dist", Do: appVotes},
		appui.NodeRule{Sel: "svg.chart", Do: appChart},
		appui.NodeRule{Sel: ".stats", Do: appStats},
		appui.NodeRule{Sel: "#comments", Do: appComments},
	)
	r.Buttons = append(r.Buttons,
		appui.ButtonRule{Sel: "[data-watch]", Do: watchAction},
		appui.ButtonRule{Sel: "[data-season-watch]", Do: func(n *html.Node) *appui.Action {
			box := appui.Closest(n, "[data-season]")
			if box == nil {
				return nil
			}
			return jsonCall("/api/show/"+appui.Attr(box, "data-tmdb")+"/season/"+appui.Attr(box, "data-season")+"/watch", map[string]any{"watched": appui.Attr(n, "data-season-watch") == "1"})
		}},
		appui.ButtonRule{Sel: "[data-follow]", Do: showAction("follow", func(*html.Node) map[string]any { return map[string]any{"status": "watching"} })},
		appui.ButtonRule{Sel: "[data-unfollow]", Do: showAction("unfollow", nil)},
		appui.ButtonRule{Sel: "select[data-follow-status]", Do: showAction("follow", func(*html.Node) map[string]any { return map[string]any{"status": "$value"} })},
		appui.ButtonRule{Sel: "[data-favorite]", Do: showAction("favorite", func(n *html.Node) map[string]any {
			return map[string]any{"favorite": appui.Attr(n, "data-favorite") != "1"}
		})},
	)
	r.Answers = append(r.Answers,
		appui.AnswerRule{Path: "/api/episode/*/watch", Do: a.appEarlier},
		appui.AnswerRule{Path: "/api/feed", Do: func(req *http.Request, got map[string]any) *appui.Page { return a.appFeed(req, got, r) }},
	)
}

func showAction(verb string, body func(*html.Node) map[string]any) func(*html.Node) *appui.Action {
	return func(n *html.Node) *appui.Action {
		box := appui.Closest(n, "[data-tmdb]")
		if box == nil {
			return nil
		}
		var b map[string]any
		if body != nil {
			b = body(n)
		}
		return jsonCall("/api/show/"+appui.Attr(box, "data-tmdb")+"/"+verb, b)
	}
}

func watchAction(n *html.Node) *appui.Action {
	on := appui.Attr(n, "data-state") == "1"
	act := jsonCall("/api/episode/"+appui.Attr(n, "data-watch")+"/watch", map[string]any{"watched": !on})
	if !on {
		act.Done = say(n, "marked_tip")
	}
	return act
}

func watchButton(n *html.Node) *appui.Node {
	on := appui.Attr(n, "data-state") == "1"
	b := appui.Btn(appui.TextOf(n), "soft", watchAction(n))
	if label := appui.Attr(n, "aria-label"); label != "" {
		b.Label = label
	}
	if on {
		b.Tone, b.Icon = "good", "check"
		if l := appui.Attr(n, "data-label-on"); l != "" {
			b.Label = l
		}
	}
	return b
}

// appEarlier asks what to do with the episodes before the one marked.
func (a *App) appEarlier(r *http.Request, got map[string]any) *appui.Page {
	if !appui.Is(got, "needs_confirm") {
		return nil
	}
	t := a.appT(r)
	yes := jsonCall(r.URL.Path, map[string]any{"watched": true, "upTo": true})
	no := jsonCall(r.URL.Path, map[string]any{"watched": true, "single": true})
	no.Done = t("js.marked_watched")
	yes.Done = no.Done
	return &appui.Page{Title: t("js.upto_title"), Nodes: []*appui.Node{
		appui.Txt(t("js.upto_text", appui.Int(got, "missing"))), appui.Row(appui.Btn(t("js.upto_yes"), "", yes), appui.Btn(t("js.upto_no"), "soft", no))}}
}

func (a *App) appFeed(r *http.Request, got map[string]any, rules *appui.RuleSet) *appui.Page {
	t := a.appT(r)
	p, err := appui.Compile([]byte("<main>"+appui.Str(got, "html")+"</main>"), r.URL.RequestURI(), rules)
	if err != nil {
		logger.Error("appui: read the feed: %v", err)
		return nil
	}
	p.Title = ""
	first := r.URL.Query().Get("before") == ""
	if first && appui.Str(got, "mode") == "suggested" {
		p.Nodes = append([]*appui.Node{appui.Muted(t("js.feed_no_friends"))}, p.Nodes...)
	} else if first && len(p.Nodes) == 0 {
		p.Nodes = append(p.Nodes, appui.Muted(t("js.feed_none")))
	}
	if next := appui.Str(got, "next"); next != "" {
		p.Nodes = append(p.Nodes, &appui.Node{T: appui.Frame, Kind: "more", Label: t("js.feed_more"), URL: "/api/feed?before=" + url.QueryEscape(next)})
	}
	return p
}

// appTabs reads a strip of links, or the two views of the home page.
func appTabs(n *html.Node, c *appui.Compiler) []*appui.Node {
	out := &appui.Node{T: appui.Tabs, ID: "tabs"}
	for _, b := range appui.All(n, "[data-home-tab]") {
		key := appui.Attr(b, "data-home-tab")
		t := appui.TabItem{Key: key, Label: appui.TextOf(b), Active: appui.HasClass(b, "active")}
		if key == "feed" {
			t.Nodes = []*appui.Node{{T: appui.Frame, URL: "/api/feed"}}
		} else if up := c.ByID("home-upcoming"); up != nil {
			t.Nodes = c.Children(up)
		}
		out.Tabs = append(out.Tabs, t)
	}
	for _, l := range appui.All(n, "a.tab") {
		out.Tabs = append(out.Tabs, appui.TabItem{Label: withBadge(l), Href: appui.Attr(l, "href"), Active: appui.HasClass(l, "active")})
	}
	return []*appui.Node{out}
}

func appSeasons(n *html.Node, _ *appui.Compiler) []*appui.Node {
	if cards := appui.All(n, "a.season-card"); len(cards) > 0 {
		return posters(cards)
	}
	out := &appui.Node{T: appui.Tabs}
	for _, l := range appui.All(n, "a.chip") {
		out.Tabs = append(out.Tabs, appui.TabItem{Label: withBadge(l), Href: appui.Attr(l, "href"), Active: appui.HasAttr(l, "aria-current")})
	}
	return []*appui.Node{out}
}

// posters are pictures side by side, each leading to a show, a season or an episode.
func posters(links []*html.Node) []*appui.Node {
	items := []map[string]any{}
	for _, l := range links {
		it := map[string]any{"href": appui.Attr(l, "href"), "title": appui.TextOf(appui.First(l, ".card-title,.season-name")), "sub": appui.TextOf(appui.First(l, ".card-sub"))}
		if img := appui.First(l, "img"); img != nil {
			it["src"] = appui.Attr(img, "src")
		}
		if bar := appui.First(l, "progress"); bar != nil {
			it["value"], it["max"], it["done"] = number(bar, "value"), number(bar, "max"), appui.HasClass(bar, "done")
		}
		items = append(items, it)
	}
	return []*appui.Node{{T: "posters", Data: map[string]any{"items": items}}}
}

func number(n *html.Node, key string) float64 {
	s := appui.Attr(n, key)
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		logger.Warn("appui: %s of a %s is not a number: %q", key, n.Data, s)
	}
	return v
}

// appDay is a list of episodes with a small picture each.
func appDay(n *html.Node, _ *appui.Compiler) []*appui.Node {
	items := []map[string]any{}
	for _, li := range appui.All(n, "li") {
		it := map[string]any{}
		if img := appui.First(li, "img"); img != nil {
			it["src"] = appui.Attr(img, "src")
		}
		if l := appui.First(li, "a"); l != nil {
			it["href"] = appui.Attr(l, "href")
			if b := appui.First(l, "strong"); b != nil {
				it["title"] = appui.TextOf(b)
				appui.Remove(b)
			}
			it["sub"] = appui.TextOf(l)
		}
		items = append(items, it)
	}
	return []*appui.Node{{T: "posters", Kind: "list", Data: map[string]any{"items": items}}}
}

func picture(n *html.Node, href string) *appui.Node {
	img := appui.First(n, "img")
	if img == nil || appui.Attr(img, "src") == "" {
		return nil
	}
	return &appui.Node{T: appui.Image, Src: appui.Attr(img, "src"), Label: appui.Attr(img, "alt"), Action: &appui.Action{Do: appui.Go, Href: href}}
}

func some(list ...*appui.Node) []*appui.Node {
	var out []*appui.Node
	for _, n := range list {
		if n != nil {
			out = append(out, n)
		}
	}
	return out
}

func linkText(n *html.Node, bold bool) *appui.Node {
	if n == nil {
		return nil
	}
	return &appui.Node{T: appui.Text, Spans: []appui.Span{{Text: appui.TextOf(n), Href: appui.Attr(n, "href"), Bold: bold}}}
}

func starsAndWatch(n *html.Node) *appui.Node {
	row := &appui.Node{T: appui.Line}
	if s := appui.First(n, ".stars"); s != nil {
		row.Children = append(row.Children, stars(s))
	}
	if b := appui.First(n, "[data-watch]"); b != nil {
		row.Children = append(row.Children, watchButton(b))
	}
	if len(row.Children) == 0 {
		return nil
	}
	return row
}

func appUpNext(n *html.Node, _ *appui.Compiler) []*appui.Node {
	body := appui.First(n, ".upnext-body")
	show := appui.First(n, ".upnext-show")
	var ep *html.Node
	for _, l := range appui.All(body, "a") {
		if l != show {
			ep = l
		}
	}
	href := ""
	if ep != nil {
		href = appui.Attr(ep, "href")
	}
	return []*appui.Node{appui.Box(some(picture(n, href), linkText(show, true), linkText(ep, false), appui.Muted(appui.TextOf(appui.First(body, "small"))), starsAndWatch(n))...)}
}

func appEpisode(n *html.Node, _ *appui.Compiler) []*appui.Node {
	title := appui.First(n, ".ep-title")
	href := ""
	if title != nil {
		href = appui.Attr(title, "href")
	}
	kids := some(picture(n, href), linkText(title, true), appui.Muted(appui.TextOf(appui.First(n, "small"))))
	if s := appui.TextOf(appui.First(n, ".ep-overview")); s != "" {
		kids = append(kids, appui.Txt(s))
	}
	kids = append(kids, some(linkText(appui.First(n, ".ep-comments"), false), starsAndWatch(n))...)
	return []*appui.Node{appui.Box(kids...)}
}

// stars is where the viewer rates something. The app sends the rating by itself.
func stars(n *html.Node) *appui.Node {
	to := appui.Attr(n, "data-rate-url")
	if to == "" {
		to = "/api/episode/" + appui.Attr(n, "data-ep") + "/rate"
	}
	return &appui.Node{T: "stars", URL: to, Value: appui.Attr(n, "data-stars"), Label: appui.Attr(n, "aria-label"), Labels: map[string]string{"rated": say(n, "rated"), "saved": say(n, "saved")}}
}

func appVotes(n *html.Node, _ *appui.Compiler) []*appui.Node {
	rows := []map[string]any{}
	for _, li := range appui.All(n, "li") {
		row := map[string]any{"label": appui.TextOf(appui.First(li, ".star-label")), "count": appui.TextOf(appui.First(li, ".star-count"))}
		if bar := appui.First(li, "progress"); bar != nil {
			row["value"], row["max"] = number(bar, "value"), number(bar, "max")
		}
		rows = append(rows, row)
	}
	return []*appui.Node{{T: "bars", Label: appui.Attr(n, "aria-label"), Data: map[string]any{"rows": rows}}}
}

// appChart hands the drawing of the ratings over as its lines, dots and texts.
func appChart(n *html.Node, c *appui.Compiler) []*appui.Node {
	parts := []map[string]any{}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type != html.ElementNode {
			continue
		}
		p := map[string]any{"t": ch.Data, "class": appui.Attr(ch, "class")}
		switch ch.Data {
		case "line":
			p["x1"], p["y1"], p["x2"], p["y2"] = number(ch, "x1"), number(ch, "y1"), number(ch, "x2"), number(ch, "y2")
		case "text":
			p["x"], p["y"], p["align"], p["text"] = number(ch, "x"), number(ch, "y"), appui.Attr(ch, "text-anchor"), appui.TextOf(ch)
		case "path":
			p["d"] = appui.Attr(ch, "d")
		case "circle":
			p["x"], p["y"], p["r"] = number(ch, "cx"), number(ch, "cy"), number(ch, "r")
		default:
			logger.Warn("appui: a chart has a part the app cannot draw: %s", ch.Data)
			continue
		}
		parts = append(parts, p)
	}
	legend := []map[string]any{}
	if l := appui.First(c.Doc(), ".legend"); l != nil {
		for _, li := range appui.All(l, "li") {
			class := "tmdb"
			if appui.First(li, ".swatch.members") != nil {
				class = "members"
			}
			legend = append(legend, map[string]any{"class": class, "text": appui.TextOf(li)})
		}
	}
	return []*appui.Node{{T: "chart", Data: map[string]any{"box": appui.Attr(n, "viewBox"), "parts": parts, "legend": legend}}}
}

func appStats(n *html.Node, _ *appui.Compiler) []*appui.Node {
	box := appui.Box()
	for _, d := range appui.All(n, "div") {
		box.Children = append(box.Children, appui.Fact(appui.TextOf(appui.First(d, "span")), appui.TextOf(appui.First(d, "strong"))))
	}
	return []*appui.Node{box}
}

// appComments is the discussion below a page, which the app loads and draws itself.
func appComments(n *html.Node, _ *appui.Compiler) []*appui.Node {
	out := &appui.Node{T: "comments", ID: "comments", Labels: says(n, "report", "block", "delete", "ban_confirm", "admin_delete", "comments_empty", "hidden_comment", "anonymous", "edited", "spoiler", "show", "reply", "post_reply", "edit", "save",
		"mark_spoiler", "user_blocked", "cancel", "confirm_ok", "pic_", "ed_")}
	flag := func(key string) bool { return appui.Attr(n, "data-"+key) == "1" }
	form := appui.First(n, "form")
	out.Data = map[string]any{"kind": appui.Attr(n, "data-kind"), "target": appui.Attr(n, "data-target"), "logged": flag("logged"), "verified": flag("verified"), "admin": flag("admin"),
		"write": form != nil, "quiet": appui.HasAttr(n, "hidden")}
	if h := appui.First(n, "h2"); h != nil {
		out.Label = appui.TextOf(h)
	}
	out.Labels["more"] = appui.TextOf(appui.First(n, "#comments-more"))
	if form != nil {
		if in := appui.First(form, "textarea"); in != nil {
			out.Placeholder, out.MaxLen = appui.Attr(in, "placeholder"), int(number(in, "maxlength"))
		}
		out.Labels["spoiler_box"] = appui.TextOf(appui.First(form, "label.notify-text"))
		out.Labels["post"] = appui.TextOf(appui.First(form, "button"))
	} else if note := appui.First(n, ".notice"); note != nil {
		out.Labels["note"] = appui.TextOf(note)
	} else if l := appui.First(n, "a[href=/login]"); l != nil {
		out.Labels["login"] = appui.TextOf(l)
	}
	return []*appui.Node{out}
}
