package handlers

import (
	"strings"

	"net/http"

	"tvt/logger"
	"tvt/store"
)

const feedPage = 25

// feedHTML renders one page of the friends' feed. mode is "friends", or "none" when
// there is nothing at all, which is also what someone without friends gets.
func (a *App) feedHTML(w http.ResponseWriter, r *http.Request, u *store.User, before string) (html, next, mode string, err error) {
	events, err := a.Store.FriendFeed(u.ID, before, feedPage)
	if err != nil {
		return "", "", "", err
	}
	mode = "friends"
	if len(events) == 0 && before == "" {
		mode = "none"
	}
	lang := a.lang(w, r, u)
	if lang != "en" && len(events) > 0 {
		shows := make([]*store.Show, len(events))
		for i, ev := range events {
			shows[i] = &store.Show{ID: ev.ShowID, Name: ev.ShowName}
		}
		if err := a.Store.LocalizeShows(lang, shows...); err != nil {
			logger.Error("LOCALIZE feed shows lang=%s: %v", lang, err)
		} else {
			for i := range events {
				events[i].ShowName = shows[i].Name
			}
		}
	}
	v := &View{App: a, Lang: lang, User: u}
	var buf strings.Builder
	for _, ev := range events {
		if err := a.tmpl["home"].ExecuteTemplate(&buf, "feed_item", map[string]any{"E": ev, "V": v}); err != nil {
			logger.Error("API feed render: %v", err)
			return "", "", "", err
		}
	}
	if len(events) == feedPage {
		next = events[len(events)-1].At
	}
	return buf.String(), next, mode, nil
}
