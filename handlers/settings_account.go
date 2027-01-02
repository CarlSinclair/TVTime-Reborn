package handlers

import (
	"html/template"
	"net/http"

	"github.com/CarlSinclair/csuit-libs/authkit/account"
	"github.com/CarlSinclair/csuit-libs/csrfkit"
	"github.com/CarlSinclair/csuit-libs/notifykit"
	"github.com/CarlSinclair/csuit-libs/twofa"
	"github.com/CarlSinclair/csuit-libs/uikit"

	"tvt/logger"
	"tvt/notify"
	"tvt/store"
)

// securityView fills the account page the products share.
func (a *App) securityView(w http.ResponseWriter, r *http.Request, u *store.User) (account.SecurityView, error) {
	lang := a.lang(w, r, u)
	v := account.SecurityView{Lang: lang, CSRF: csrfkit.Token(r)}
	keys, err := a.Auth.Passkeys.ListFor(u.ID, a.passkeyHost())
	if err != nil {
		return v, err
	}
	sessions, err := a.Auth.Passkeys.ListSessions(u.ID, a.Auth.SessionToken(r))
	if err != nil {
		return v, err
	}
	left, err := a.Store.RecoveryCodesLeft(u.ID)
	if err != nil {
		return v, err
	}
	prefs, err := a.Store.TwoFAPrefs(u.ID)
	if err != nil {
		return v, err
	}
	linked := twoFAChat(u) != 0 && a.Bot.Configured()
	v.Sec = account.Security{Passkeys: keys, Sessions: sessions, HasPasskey: len(keys) > 0,
		Require: prefs.Require != nil && *prefs.Require, All: prefs.All, Email: u.Email, HasPassword: u.HasPassword(),
		TOTPOn: u.TOTPEnabled, RecoveryLeft: left, TGAvail: a.Bot.Configured(), TGLinked: linked, TGUsername: u.TelegramUsername,
		Count: twofa.Summarize(u.TOTPEnabled, linked, len(keys) > 0).Count}
	if linked {
		v.Sec.TGPhoto = "/account/telegram/photo"
	}
	secret, err := a.Auth.PendingTOTP(u)
	if err != nil {
		// Starting over replaces a secret that cannot be read.
		logger.Error("PAGE settings pending authenticator uid=%d: %v", u.ID, err)
	} else if secret != "" {
		name := u.Email
		if name == "" {
			name = u.Username
		}
		qr, err := twofa.QRDataURL(a.Cfg.AppName, secret, name)
		if err != nil {
			return v, err
		}
		v.Sec.TOTPSetup, v.Sec.Secret, v.Sec.QR = true, secret, template.URL(qr)
	}
	v.Forms = a.accountForms(lang, u, v.Sec.HasFactor())
	return v, nil
}

// accountForms says where the forms of the shared page go here.
// guarded is whether connecting another sign-in method asks for a proof.
func (a *App) accountForms(lang string, u *store.User, guarded bool) map[string]template.HTMLAttr {
	form := func(path, done, more string) template.HTMLAttr {
		out := `data-api="/api/account/` + path + `" data-reload="1"`
		if done != "" {
			out += ` data-success="` + template.HTMLEscapeString(a.I18n.T(lang, done)) + `"`
		}
		return template.HTMLAttr(out + more)
	}
	asks := func(key string) string {
		return ` data-confirm="` + template.HTMLEscapeString(a.I18n.T(lang, key)) + `"`
	}
	const proof = ` data-tfa-confirm="/api/account/2fa/confirm"`
	connect := ""
	if guarded {
		connect = proof
	}
	forms := map[string]template.HTMLAttr{
		"passkey-add":     template.HTMLAttr(`data-begin="/api/account/passkey/begin" data-finish="/api/account/passkey/finish"`),
		"passkey-delete":  form("passkey/delete", "", asks("js.passkey_remove_confirm")+proof),
		"password":        form("password", "settings.password_changed", proof),
		"email":           form("email/change", "settings.email_change_sent", proof),
		"recovery":        form("2fa/recovery", "", proof),
		"prefs":           form("2fa/prefs", "", proof),
		"telegram-link":   form("telegram/link-token", "", " data-telegram-link"+connect),
		"telegram-unlink": form("telegram/unlink-chat", "", proof),
		"totp-begin":      form("2fa/setup", "", ` data-then="#modal-totp-setup"`),
		"totp-enable":     form("2fa/enable", "", connect),
		"totp-disable":    form("2fa/disable", "", proof),
		"session-revoke":  form("session/revoke", "", ""),
		"sessions-others": form("logout-everywhere", "", ""),
	}
	if u.Email == "" {
		forms["email"] = form("email", "settings.email_added", "")
	}
	return forms
}

func (a *App) dangerZone(lang string) template.HTML {
	t := func(key string) string { return a.I18n.T(lang, key) }
	e := template.HTMLEscapeString
	const icon = "/static/ui/ui-icons.svg#"
	export := `<a href="/api/account/export" download class="btn btn-sm btn-icon-only btn-secondary" title="` + e(t("settings.export")) + `" aria-label="` + e(t("settings.export")) +
		`"><svg class="icon" aria-hidden="true"><use href="` + icon + `fa-download"></use></svg></a>`
	return uikit.RenderDanger(uikit.DangerCard{Title: t("settings.danger"), Rows: []uikit.DangerRow{
		{Title: t("settings.data"), Action: template.HTML(export)},
		{Title: t("settings.deactivate"), Hint: t("settings.deactivate_warning"), Href: "#modal-deactivate", Icon: icon + "fa-x", Danger: true},
		{Title: t("settings.delete"), Hint: t("settings.delete_warning"), Href: "#modal-delete", Icon: icon + "fa-trash", Danger: true},
	}})
}

func (a *App) profileMedia(lang string, u *store.User) template.HTML {
	m := account.ProfileMedia{T: func(key string) string { return a.I18n.T(lang, key) }, Initial: initial(u.Name()),
		Banner: account.ProfileImage{Input: `data-upload="banners"`, Remove: `data-remove-media="banners"`},
		Photo:  account.ProfileImage{Input: `data-upload="avatars"`, Remove: `data-remove-media="avatars"`}}
	if u.BannerPath != "" {
		m.Banner.URL = a.mediaURL("banners", u.BannerPath)
	}
	if u.AvatarPath != "" {
		m.Photo.URL = a.mediaURL("avatars", u.AvatarPath)
	}
	return m.HTML()
}

// The names the shared settings give the channels. What appears in the app and
// what the phone or the browser shows is one of them.
var (
	settingsChannels = []string{notifykit.ChanInApp, notifykit.ChanEmail, notifykit.ChanTelegram}
	storedChannel    = map[string]string{notifykit.ChanInApp: notify.ChanInApp, notifykit.ChanEmail: notify.ChanEmail, notifykit.ChanTelegram: notify.ChanTelegram}
)

func channelOn(p store.ChannelPref, ch string) bool {
	switch storedChannel[ch] {
	case notify.ChanInApp:
		return p.InApp
	case notify.ChanEmail:
		return p.Email
	case notify.ChanTelegram:
		return p.Telegram
	}
	return false
}

func (a *App) userChannels() []string {
	if a.Bot.Configured() {
		return settingsChannels
	}
	return settingsChannels[:2]
}

func notifyEvents(u *store.User) []notifykit.EventDef {
	var out []notifykit.EventDef
	for _, c := range notify.Categories {
		if c.AdminOnly && !u.IsAdmin {
			continue
		}
		ev := notifykit.EventDef{Category: c.ID}
		for _, ch := range settingsChannels {
			if channelOn(c.Default, ch) {
				ev.Defaults = append(ev.Defaults, ch)
			}
		}
		if c.Security {
			ev.Locked = []string{notifykit.ChanInApp, notifykit.ChanEmail}
		}
		out = append(out, ev)
	}
	return out
}

func emailReady(u *store.User) bool { return u.Email != "" && u.EmailVerified }

func (a *App) notificationSettings(lang, csrf string, u *store.User) (template.HTML, error) {
	stored, err := a.Store.NotificationPrefs(u.ID)
	if err != nil {
		return "", err
	}
	t := func(key string) string { return a.I18n.T(lang, key) }
	values := map[string]bool{}
	for cat, p := range stored {
		for _, ch := range settingsChannels {
			values[cat+"/"+ch] = channelOn(p, ch)
		}
	}
	hints := map[string]string{}
	if !emailReady(u) {
		hints[notifykit.ChanEmail] = t("notif.verify_first")
	}
	if u.TelegramChatID == "" {
		hints[notifykit.ChanTelegram] = t("notif.telegram_off_hint")
	}
	return notifykit.SettingsTab(notifykit.SettingsOptions{
		Prefs: notifykit.PrefsOptions{T: t, Action: "/api/notifications/settings", Channels: a.userChannels(), Events: notifyEvents(u), Values: values,
			CSRFName: "csrf_token", CSRFValue: csrf, LabelPrefix: "notif.cat."},
		Switches: a.userChannels(),
		SwitchValues: map[string]bool{notifykit.ChanInApp: u.NotifyInApp, notifykit.ChanEmail: u.NotifyEmail && emailReady(u),
			notifykit.ChanTelegram: u.NotifyTelegram && u.TelegramChatID != ""},
		SwitchHints: hints,
		TestAction:  "/api/notifications/test",
	}), nil
}

func (a *App) apiNotificationSettings(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	on := notifykit.ParseSwitches(r, a.userChannels())
	if on[notifykit.ChanTelegram] && u.TelegramChatID == "" {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.telegram_not_linked"})
		return
	}
	// Without an address there is nothing to turn on, which is no reason to
	// refuse the other choices of the form.
	email := on[notifykit.ChanEmail]
	if email && !emailReady(u) {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.email_not_verified"})
		return
	}
	if !emailReady(u) {
		email = u.NotifyEmail
	}
	telegram := on[notifykit.ChanTelegram]
	if !a.Bot.Configured() {
		telegram = u.NotifyTelegram
	}
	if telegram && !u.NotifyTelegram {
		if err := a.confirmTelegramOn(r.Context(), u); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	inApp := on[notifykit.ChanInApp]
	if err := a.Store.SetNotifyFlags(u.ID, inApp, inApp, email, telegram); err != nil {
		a.fail(w, r, err)
		return
	}
	stored, err := a.Store.NotificationPrefs(u.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	events := notifyEvents(u)
	picked := notifykit.ParsePrefs(r, events, a.userChannels())
	prefs := map[string]store.ChannelPref{}
	for _, ev := range events {
		cat, _ := notify.CategoryByID(ev.Category)
		have, ok := stored[ev.Category]
		if !ok {
			have = cat.Default
		}
		p := store.ChannelPref{InApp: picked[ev.Category+"/"+notifykit.ChanInApp], Email: picked[ev.Category+"/"+notifykit.ChanEmail],
			Telegram: picked[ev.Category+"/"+notifykit.ChanTelegram]}
		if !a.Bot.Configured() {
			p.Telegram = have.Telegram
		}
		if cat.Security {
			p.InApp, p.Email = true, true
		}
		p.Push = p.InApp
		prefs[ev.Category] = p
	}
	if err := a.Store.SaveNotificationPrefs(u.ID, prefs); err != nil {
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, nil)
}
