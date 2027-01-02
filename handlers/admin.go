package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"tvt/i18n"

	"tvt/auth"
	"tvt/federation"
	"tvt/logger"
	"tvt/store"

	"github.com/CarlSinclair/csuit-libs/twofa"
)

func (a *App) apiAdminDelete(w http.ResponseWriter, r *http.Request) {
	u, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	id, ok := a.commentID(w, r)
	if !ok {
		return
	}
	author, aerr := a.Store.CommentByID(id)
	image, imgErr := a.Store.CommentImage(id)
	if imgErr != nil && !errors.Is(imgErr, store.ErrNotFound) {
		logger.Error("ADMIN image of comment=%d before delete: %v", id, imgErr)
	}
	if err := a.Store.DeleteComment(u.ID, true, id); err != nil {
		if errors.Is(err, store.ErrForbidden) {
			a.fail(w, r, errNotFound)
		} else {
			a.fail(w, r, err)
		}
		return
	}
	a.dropPic(image)
	if err := a.Store.ResolveReports(id); err != nil {
		a.fail(w, r, err)
		return
	}
	if a.Fed != nil && aerr == nil {
		if au, err := a.Store.UserByID(author.UserID); err == nil {
			a.Fed.WithdrawComment(au, "c:"+itoa(id))
		}
	}
	a.audit(r, "ADMIN comment_deleted uid=%d comment=%d", u.ID, id)
	a.okJSON(w, nil)
}

func (a *App) apiAdminResolve(w http.ResponseWriter, r *http.Request) {
	u, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	id, ok := a.commentID(w, r)
	if !ok {
		return
	}
	if err := a.Store.ResolveReports(id); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "ADMIN reports_resolved uid=%d comment=%d", u.ID, id)
	a.okJSON(w, nil)
}

// apiAdminBan makes an account read-only (or lifts that): it can still sign in
// and read but cannot comment or post.
func (a *App) apiAdminBan(w http.ResponseWriter, r *http.Request) {
	admin, target, ok := a.adminTarget(w, r)
	if !ok {
		return
	}
	var in struct {
		Banned bool
		commentToggles
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	mode, err := in.mode()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if target.ID == admin.ID {
		a.fail(w, r, errAdminSelf)
		return
	}
	if target.IsAdmin {
		a.fail(w, r, errAdminTarget)
		return
	}
	set := a.Store.SetBanned
	if target.IsRemote() {
		// a person on another server has no account here to make read-only, so
		// the only way to stop their content is to hide them.
		set = a.Store.SetDeactivated
	}
	if err := set(target.ID, in.Banned); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Banned {
		if err := a.Store.ResolveUserReports(target.ID); err != nil {
			logger.Error("ADMIN resolve user reports after ban target=%d: %v", target.ID, err)
		}
		if mode != "keep" {
			a.withdrawAll(target)
		}
		if err := a.applyCommentMode(target.ID, mode); err != nil {
			a.fail(w, r, err)
			return
		}
		if in.RemoveRatings {
			if err := a.removeRatings(target); err != nil {
				a.fail(w, r, err)
				return
			}
		}
	}
	a.audit(r, "ADMIN user_ban uid=%d banned=%v comments=%s ratings_removed=%v target=%d", admin.ID, in.Banned, mode, in.Banned && in.RemoveRatings, target.ID)
	a.okJSON(w, nil)
}

// apiAdminDeactivate suspends an account (it cannot sign in and disappears
// from everyone else's view) or reactivates it.
func (a *App) apiAdminDeactivate(w http.ResponseWriter, r *http.Request) {
	admin, target, ok := a.adminLocal(w, r)
	if !ok {
		return
	}
	var in struct {
		Deactivated bool
		commentToggles
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	mode, err := in.mode()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if target.ID == admin.ID {
		a.fail(w, r, errAdminSelf)
		return
	}
	if target.IsAdmin {
		a.fail(w, r, errAdminTarget)
		return
	}
	if err := a.Store.SetDeactivated(target.ID, in.Deactivated); err != nil {
		a.fail(w, r, err)
		return
	}
	if in.Deactivated {
		a.withdrawAll(target)
		if err := a.applyCommentMode(target.ID, mode); err != nil {
			a.fail(w, r, err)
			return
		}
		if in.RemoveRatings {
			if err := a.removeRatings(target); err != nil {
				a.fail(w, r, err)
				return
			}
		}
	}
	a.audit(r, "ADMIN user_deactivate uid=%d deactivated=%v comments=%s ratings_removed=%v target=%d", admin.ID, in.Deactivated, mode, in.Deactivated && in.RemoveRatings, target.ID)
	a.okJSON(w, nil)
}

// apiAdminResetLink emails the person a password reset link. Someone with an
// authenticator, Telegram or a passkey gets the address of the reset request page instead,
// which asks for that second factor before it sends the real link.
func (a *App) apiAdminResetLink(w http.ResponseWriter, r *http.Request) {
	admin, target, ok := a.adminLocal(w, r)
	if !ok {
		return
	}
	if target.Email == "" {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.no_email"})
		return
	}
	if err := a.allow(a.mailLimit, "admin-reset:"+itoa(target.ID)); err != nil {
		a.fail(w, r, err)
		return
	}
	_, enabled, err := a.twoFAProofMethods(target)
	if err != nil {
		logger.Error("ADMIN reset link: 2fa methods uid=%d: %v", target.ID, err)
		a.fail(w, r, err)
		return
	}
	send := func() error { return a.sendLink(target, auth.PurposeReset) }
	if len(twofa.ResetMethods(enabled)) > 0 {
		send = func() error {
			return a.mailLink(target, "mail.reset", "mail.reset_start.body", a.Cfg.BaseURL+"/forgot")
		}
	}
	if err := send(); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "ADMIN user_reset_link uid=%d target=%d", admin.ID, target.ID)
	a.okJSON(w, nil)
}

func (a *App) logSyncFail(tmdbID int64, err error) {
	logger.Error("SYNC on-demand show tmdb=%d: %v", tmdbID, err)
}

func (a *App) apiAdminDismissUser(w http.ResponseWriter, r *http.Request) {
	admin, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	uid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.fail(w, r, errNotFound)
		return
	}
	if err := a.Store.ResolveUserReports(uid); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "ADMIN user_reports_dismissed uid=%d target=%d", admin.ID, uid)
	a.okJSON(w, nil)
}

func (a *App) apiAdminServer(forget bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		admin, err := a.needAdmin(r)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		var in struct {
			Host         string
			Blocked      bool
			DropRatings  bool `json:"drop_ratings"`
			DropComments bool `json:"drop_comments"`
		}
		if err := decode(r, &in); err != nil {
			a.fail(w, r, err)
			return
		}
		host := strings.ToLower(strings.TrimSpace(in.Host))
		if host == "" {
			a.fail(w, r, errBadRequest)
			return
		}
		if forget {
			oldAvatar, _ := a.Store.PeerAvatar(host)
			err = a.Store.ForgetPeer(host)
			if err == nil && oldAvatar != "" {
				if derr := a.deletePeerAvatar(r.Context(), oldAvatar); derr != nil {
					logger.Warn("MEDIA remove avatar %s of forgotten server %s: %v", oldAvatar, host, derr)
				}
			}
		} else {
			err = a.Store.SetPeerBlocked(host, in.Blocked)
		}
		invalidateCSP()
		switch {
		case errors.Is(err, store.ErrNotFound):
			a.fail(w, r, errNotFound)
		case err != nil:
			a.fail(w, r, err)
		default:
			if in.DropRatings {
				n, err := a.Store.DropRemoteRatingsFrom(host)
				if err != nil {
					a.fail(w, r, err)
					return
				}
				a.audit(r, "ADMIN server_ratings_removed uid=%d count=%d host=%s", admin.ID, n, host)
			}
			if in.DropComments {
				n, err := a.Store.DropRemoteCommentsFrom(host)
				if err != nil {
					a.fail(w, r, err)
					return
				}
				a.audit(r, "ADMIN server_comments_removed uid=%d count=%d host=%s", admin.ID, n, host)
			}
			a.audit(r, "ADMIN server_update uid=%d host=%s forget=%v blocked=%v", admin.ID, host, forget, in.Blocked)
			a.okJSON(w, nil)
		}
	}
}

const (
	adminPer       = 25
	signupsFlagKey = "signups_closed"
)

// commentToggles are the two comment switches offered whenever an account is
// banned, deactivated or deleted, by an admin or by the person. They exclude each
// other; with neither on, the comments are kept. Admins also get a ratings switch.
type commentToggles struct {
	HideComments   bool `json:"hide_comments"`
	DeleteComments bool `json:"delete_comments"`
	// RemoveRatings is a separate admin-only switch; it is not part of mode.
	RemoveRatings bool `json:"remove_ratings"`
}

// mode is "hide", "delete" or "keep".
func (c commentToggles) mode() (string, error) {
	switch {
	case c.HideComments && c.DeleteComments:
		return "", errBadRequest
	case c.HideComments:
		return "hide", nil
	case c.DeleteComments:
		return "delete", nil
	}
	return "keep", nil
}

// applyCommentMode hides or erases a person's comments in place, for an account
// that stays (banned or deactivated).
func (a *App) applyCommentMode(uid int64, mode string) error {
	switch mode {
	case "hide":
		return a.Store.HideUserComments(uid)
	case "delete":
		images, err := a.Store.UserCommentImages(uid)
		if err != nil {
			logger.Error("ADMIN images of uid=%d before erasing their comments: %v", uid, err)
		}
		if err := a.Store.EraseUserComments(uid); err != nil {
			return err
		}
		for _, img := range images {
			a.dropPic(img)
		}
	}
	return nil
}

var errAdminSelf = apiErr{http.StatusBadRequest, "err.admin_self"}
var errAdminTarget = apiErr{http.StatusBadRequest, "err.admin_target"}

func (a *App) signupsClosed() bool { return a.Store.KVGet(signupsFlagKey) == "1" }

// adminBadges counts what is waiting for an admin: open reports and servers
// that connected since the Servers tab was last opened.
func (a *App) adminBadges() (reports, servers int, err error) {
	if reports, err = a.Store.OpenReportCount(); err != nil {
		return 0, 0, err
	}
	if servers, err = a.Store.UnseenPeerCount(); err != nil {
		return 0, 0, err
	}
	return reports, servers, nil
}

func (a *App) adminRedirect(tab string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin?tab="+tab, http.StatusMovedPermanently)
	}
}

type adminError struct {
	At, Level, Msg string
}

func (a *App) pageAdmin(w http.ResponseWriter, r *http.Request) {
	if _, err := a.needAdmin(r); err != nil {
		a.errorPage(w, r, http.StatusForbidden, "err.forbidden")
		return
	}
	tab := r.URL.Query().Get("tab")
	fail := func(what string, err error) {
		logger.Error("PAGE admin %s: %v", what, err)
		a.errorPage(w, r, http.StatusInternalServerError, "err.internal")
	}
	data := map[string]any{}
	switch tab {
	case "users":
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		users, total, err := a.Store.AdminUsers(q, adminPer, (page-1)*adminPer)
		if err != nil {
			fail("users", err)
			return
		}
		pages := (total + adminPer - 1) / adminPer
		if pages < 1 {
			pages = 1
		}
		data["Users"], data["Query"], data["Page"], data["Pages"], data["Total"] = users, q, page, pages, total
		data["SignupsClosed"] = a.signupsClosed()
		if page > 1 {
			data["PrevURL"] = "/admin?tab=users&page=" + strconv.Itoa(page-1) + "&q=" + url.QueryEscape(q)
		}
		if page < pages {
			data["NextURL"] = "/admin?tab=users&page=" + strconv.Itoa(page+1) + "&q=" + url.QueryEscape(q)
		}
	case "servers":
		total, err := a.Store.CountPeers()
		if err != nil {
			fail("servers", err)
			return
		}
		offset, pg := paginate(r, "page", adminPer, total, "")
		peers, err := a.Store.Peers(adminPer, offset)
		if err != nil {
			fail("servers", err)
			return
		}
		hosts := make([]string, 0, len(peers))
		for _, p := range peers {
			hosts = append(hosts, p.Host)
		}
		if err := a.Store.AckPeerHosts(hosts); err != nil {
			logger.Error("PAGE admin servers: could not clear the new-server badge: %v", err)
		}
		data["Peers"], data["FederationOn"], data["Pager"] = peers, a.Fed != nil, pg
		if a.Settings != nil {
			want, err := a.Settings.Overlay(nil)
			if err != nil {
				fail("servers settings", err)
				return
			}
			data["FedWant"], data["HasSettings"] = want.Federation, true
			if err := a.pendingData(data); err != nil {
				fail("servers settings", err)
				return
			}
		}
	case "config":
		if a.Settings == nil {
			a.errorPage(w, r, http.StatusNotFound, "err.not_found")
			return
		}
		if err := a.configPageData(data); err != nil {
			fail("config", err)
			return
		}
	case "pages":
		if err := a.pagesAdminData(r, data); err != nil {
			fail("pages", err)
			return
		}
	case "faq":
		list, err := a.Store.FAQ().All()
		if err != nil {
			fail("faq", err)
			return
		}
		data["FAQ"], data["PageLangs"] = list, a.I18n.Langs()
	case "reports":
		rTotal, err := a.Store.CountAbuseReports()
		if err != nil {
			fail("reports", err)
			return
		}
		rOff, rPager := paginate(r, "page", adminPer, rTotal, "")
		reports, err := a.Store.OpenAbuseReports(adminPer, rOff)
		if err != nil {
			fail("reports", err)
			return
		}
		pTotal, err := a.Store.CountUserReports()
		if err != nil {
			fail("user reports", err)
			return
		}
		pOff, pPager := paginate(r, "ppage", adminPer, pTotal, "people")
		people, err := a.Store.OpenUserReports(adminPer, pOff)
		if err != nil {
			fail("user reports", err)
			return
		}
		data["Reports"], data["PeopleReports"], data["Pager"], data["PeoplePager"] = reports, people, rPager, pPager
	default:
		tab = "overview"
		st, err := a.Store.AdminStats()
		if err != nil {
			fail("overview", err)
			return
		}
		var errs []adminError
		for _, e := range logger.Recent() {
			if len(errs) == 20 {
				break
			}
			errs = append(errs, adminError{At: e.At.UTC().Format(time.RFC3339), Level: e.Level, Msg: e.Msg})
		}
		mails, err := a.Store.RecentMail(10)
		if err != nil {
			fail("mail log", err)
			return
		}
		data["Stats"], data["Errors"], data["Mails"] = st, errs, mails
		data["Version"] = logger.CurrentVersion()
		data["MailOn"], data["TMDBOn"], data["FederationOn"] = a.Mail != nil && a.Mail.Configured(), a.TMDB != nil && a.TMDB.Configured(), a.Fed != nil
	}
	data["Tab"] = tab
	reports, servers, err := a.adminBadges()
	if err != nil {
		fail("badges", err)
		return
	}
	data["ReportsBadge"], data["ServersBadge"] = reports, servers
	a.page(w, r, "admin", "nav.admin", data)
}

func (a *App) apiAdminServerAdd(w http.ResponseWriter, r *http.Request) {
	admin, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct{ Host string }
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	if a.Fed == nil {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.federation_off"})
		return
	}
	ctx, cancel := withTimeout(r, 20*time.Second)
	defer cancel()
	host, err := a.Fed.Connect(ctx, in.Host)
	switch {
	case errors.Is(err, federation.ErrBadHost):
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.server_invalid"})
		return
	case errors.Is(err, federation.ErrUnreachable):
		logger.Warn("ADMIN uid=%d add server %q: %v", admin.ID, host, err)
		a.fail(w, r, apiErr{http.StatusBadGateway, "err.server_unreachable"})
		return
	case err != nil:
		a.fail(w, r, err)
		return
	}
	if err := a.Store.SetPeerShare(host, true); err != nil {
		logger.Error("ADMIN uid=%d add server %s: could not allow-list it: %v", admin.ID, host, err)
		a.fail(w, r, err)
		return
	}
	invalidateCSP()
	if a.Fed != nil {
		go a.Fed.BackfillRatings(host)
	}
	if err := a.Store.AckPeer(host); err != nil {
		logger.Error("ADMIN uid=%d add server %s: could not mark it seen: %v", admin.ID, host, err)
	}
	a.audit(r, "ADMIN server_added uid=%d host=%s", admin.ID, host)
	a.okJSON(w, nil)
}

func (a *App) adminTarget(w http.ResponseWriter, r *http.Request) (admin, target *store.User, ok bool) {
	admin, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return nil, nil, false
	}
	uid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.fail(w, r, errNotFound)
		return nil, nil, false
	}
	target, err = a.Store.UserByID(uid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.fail(w, r, errNotFound)
		} else {
			a.fail(w, r, err)
		}
		return nil, nil, false
	}
	return admin, target, true
}

// adminLocal is adminTarget for the account screens, which only cover people
// who have an account on this server.
func (a *App) adminLocal(w http.ResponseWriter, r *http.Request) (admin, target *store.User, ok bool) {
	admin, target, ok = a.adminTarget(w, r)
	if ok && target.IsRemote() {
		a.fail(w, r, errNotFound)
		return nil, nil, false
	}
	return admin, target, ok
}

func cleanDisplayName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	return s, len([]rune(s)) <= 40
}

func (a *App) apiAdminUserCreate(w http.ResponseWriter, r *http.Request) {
	admin, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct {
		Email, Username, Password, Display string
		Verified                           bool
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		var ok bool
		if email, ok = normEmail(in.Email); !ok {
			a.fail(w, r, apiErr{http.StatusBadRequest, "err.invalid_email"})
			return
		}
	}
	in.Username = strings.TrimSpace(in.Username)
	if !store.ValidUsername(in.Username) {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.invalid_username"})
		return
	}
	if store.ReservedUsername(in.Username) {
		a.fail(w, r, apiErr{http.StatusConflict, "err.username_taken"})
		return
	}
	display, ok := cleanDisplayName(in.Display)
	if !ok {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.profile_too_long"})
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		if errors.Is(err, auth.ErrPasswordRules) {
			a.fail(w, r, apiErr{http.StatusBadRequest, "err.weak_password"})
			return
		}
		a.fail(w, r, err)
		return
	}
	u, err := a.Store.CreateUser(email, in.Username, hash, i18n.Fallback, false)
	switch {
	case errors.Is(err, store.ErrEmailTaken):
		a.fail(w, r, apiErr{http.StatusConflict, "err.email_taken"})
		return
	case errors.Is(err, store.ErrUsernameTaken):
		a.fail(w, r, apiErr{http.StatusConflict, "err.username_taken"})
		return
	case err != nil:
		a.fail(w, r, err)
		return
	}
	if display != "" || (email != "" && in.Verified) {
		if err := a.Store.AdminUpdateUser(u.ID, display, email, email != "" && in.Verified); err != nil {
			logger.Error("ADMIN uid=%d created user %d but could not apply display name or verification: %v", admin.ID, u.ID, err)
			a.fail(w, r, err)
			return
		}
	}
	a.audit(r, "ADMIN user_created uid=%d target=%d username=%s", admin.ID, u.ID, u.Username)
	a.okJSON(w, nil)
}

func (a *App) apiAdminUserUpdate(w http.ResponseWriter, r *http.Request) {
	admin, target, ok := a.adminLocal(w, r)
	if !ok {
		return
	}
	var in struct {
		Email, Display, Password, Username string
		Verified                           bool
	}
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	var newHash string
	if in.Password != "" {
		h, err := auth.HashPassword(in.Password)
		if err != nil {
			if errors.Is(err, auth.ErrPasswordRules) {
				a.fail(w, r, apiErr{http.StatusBadRequest, "err.weak_password"})
			} else {
				a.fail(w, r, err)
			}
			return
		}
		newHash = h
	}
	email := ""
	if strings.TrimSpace(in.Email) != "" {
		var valid bool
		if email, valid = normEmail(in.Email); !valid {
			a.fail(w, r, apiErr{http.StatusBadRequest, "err.invalid_email"})
			return
		}
	}
	display, valid := cleanDisplayName(in.Display)
	if !valid {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.profile_too_long"})
		return
	}
	verified := in.Verified && email != ""
	if in.Username != "" && in.Username != target.Username {
		if err := a.changeUsername(target, in.Username, false); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	if err := a.Store.AdminUpdateUser(target.ID, display, email, verified); err != nil {
		if errors.Is(err, store.ErrEmailTaken) {
			a.fail(w, r, apiErr{http.StatusConflict, "err.email_taken"})
		} else {
			a.fail(w, r, err)
		}
		return
	}
	if newHash != "" {
		if err := a.Store.SetPassword(target.ID, newHash); err != nil {
			a.fail(w, r, err)
			return
		}
		if err := a.Auth.RevokeAll(target.ID); err != nil {
			logger.Error("ADMIN uid=%d set a password for uid=%d but could not end its sessions: %v", admin.ID, target.ID, err)
			a.fail(w, r, err)
			return
		}
		a.audit(r, "ADMIN user_password_replaced uid=%d target=%d", admin.ID, target.ID)
	}
	a.audit(r, "ADMIN user_updated uid=%d target=%d email_changed=%v verified=%v", admin.ID, target.ID, !strings.EqualFold(target.Email, email), verified)
	a.okJSON(w, nil)
}

func (a *App) apiAdminUserDelete(w http.ResponseWriter, r *http.Request) {
	admin, target, ok := a.adminLocal(w, r)
	if !ok {
		return
	}
	if target.ID == admin.ID {
		a.fail(w, r, errAdminSelf)
		return
	}
	if target.IsAdmin {
		a.fail(w, r, errAdminTarget)
		return
	}
	var in commentToggles
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	mode, err := in.mode()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err := a.deleteAccount(r.Context(), target, mode, in.RemoveRatings); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "ADMIN user_deleted uid=%d target=%d username=%s comments=%s ratings_withdrawn=%v", admin.ID, target.ID, target.Username, mode, in.RemoveRatings)
	a.okJSON(w, nil)
}

func (a *App) apiAdminSignups(w http.ResponseWriter, r *http.Request) {
	admin, err := a.needAdmin(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	var in struct{ Closed bool }
	if err := decode(r, &in); err != nil {
		a.fail(w, r, err)
		return
	}
	v := "0"
	if in.Closed {
		v = "1"
	}
	if err := a.Store.KVSet(signupsFlagKey, v); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "ADMIN signups uid=%d closed=%v", admin.ID, in.Closed)
	a.okJSON(w, nil)
}
