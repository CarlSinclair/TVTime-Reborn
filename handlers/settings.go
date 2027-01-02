package handlers

import (
	"net/http"
	"strings"

	"github.com/CarlSinclair/csuit-libs/csrfkit"

	"tvt/auth"
	"tvt/logger"
)

var timezones = []string{
	"UTC", "America/Los_Angeles", "America/Denver", "America/Chicago", "America/New_York", "America/Halifax", "America/Mexico_City",
	"America/Bogota", "America/Lima", "America/Sao_Paulo", "America/Argentina/Buenos_Aires", "America/Santiago", "Atlantic/Reykjavik",
	"Europe/London", "Europe/Lisbon", "Europe/Madrid", "Europe/Paris", "Europe/Berlin", "Europe/Rome", "Europe/Athens", "Europe/Istanbul",
	"Europe/Moscow", "Africa/Cairo", "Africa/Lagos", "Africa/Johannesburg", "Asia/Dubai", "Asia/Riyadh", "Asia/Tehran", "Asia/Karachi",
	"Asia/Kolkata", "Asia/Dhaka", "Asia/Bangkok", "Asia/Jakarta", "Asia/Shanghai", "Asia/Hong_Kong", "Asia/Singapore", "Asia/Seoul",
	"Asia/Tokyo", "Australia/Perth", "Australia/Sydney", "Pacific/Auckland",
}

func (a *App) pageSettings(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	tab := r.URL.Query().Get("tab")
	if tab != "profile" && tab != "notifications" && tab != "import" && tab != "integrations" {
		tab = "account"
	}
	data := map[string]any{"Tab": tab, "Timezones": timezones, "Flash": r.URL.Query().Get("linked")}
	if code := r.URL.Query().Get("error"); code == "telegram_taken" || code == "internal" {
		data["FlashError"] = code
	}
	switch tab {
	case "account":
		blockedTotal, err := a.Store.CountBlocked(u.ID)
		if err != nil {
			logger.Error("PAGE settings blocks count uid=%d: %v", u.ID, err)
			a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
			return
		}
		blockedOffset, blockedPager := paginate(r, "blocked", 10, blockedTotal, "blocked")
		data["BlockedPager"] = blockedPager
		blocked, err := a.Store.Blocked(u.ID, 10, blockedOffset)
		if err != nil {
			logger.Error("PAGE settings blocks uid=%d: %v", u.ID, err)
			a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
			return
		}
		view, err := a.securityView(w, r, u)
		if err != nil {
			logger.Error("PAGE settings account uid=%d: %v", u.ID, err)
			a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
			return
		}
		data["Blocked"], data["Account"], data["Danger"] = blocked, view, a.dangerZone(a.lang(w, r, u))
	case "profile":
		data["ProfileMedia"] = a.profileMedia(a.lang(w, r, u), u)
	case "notifications":
		tab, err := a.notificationSettings(a.lang(w, r, u), csrfkit.Token(r), u)
		if err != nil {
			logger.Error("PAGE settings notifications uid=%d: %v", u.ID, err)
			a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
			return
		}
		data["Notifications"] = tab
	}
	a.page(w, r, "settings", "nav.settings", data)
}

func (a *App) apiUpdateProfile(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct {
		DisplayName string `json:"display_name"`
		Bio         string
		Public      bool
		Share       bool `json:"share_activity"`
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	in.Bio = strings.TrimSpace(strings.ReplaceAll(in.Bio, "\r\n", "\n"))
	if len([]rune(in.DisplayName)) > 40 || len([]rune(in.Bio)) > 500 {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.profile_too_long"})
		return
	}
	for _, c := range in.DisplayName {
		if c < 32 {
			a.fail(w, r, errBadRequest)
			return
		}
	}
	if err := a.Store.UpdateProfile(u.ID, in.DisplayName, in.Bio, in.Public, in.Share); err != nil {
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, nil)
}
