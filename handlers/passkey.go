package handlers

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"tvt/auth"
	"tvt/logger"
	"tvt/store"

	"github.com/CarlSinclair/csuit-libs/twofa"
)

const maxPasskeys = 10

func (a *App) passkeyFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrChallengeExpired):
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.passkey_expired"})
	case errors.Is(err, auth.ErrPasskeyFailed):
		a.fail(w, r, apiErr{http.StatusUnauthorized, "err.passkey_failed"})
	case errors.Is(err, auth.ErrPasskeyUnavailable):
		a.fail(w, r, apiErr{http.StatusServiceUnavailable, "err.passkey_failed"})
	case errors.Is(err, auth.ErrDeactivated):
		a.fail(w, r, apiErr{http.StatusForbidden, "err.deactivated"})
	default:
		a.fail(w, r, err)
	}
}

func (a *App) apiPasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	if err := a.allow(a.authLimit, "pk:"+auth.ClientIP(r)); err != nil {
		a.fail(w, r, err)
		return
	}
	options, token, err := a.Auth.BeginPasskeyLogin(r)
	if err != nil {
		a.passkeyFail(w, r, err)
		return
	}
	a.okJSON(w, map[string]any{"options": options, "token": token})
}

func (a *App) apiPasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	if err := a.allow(a.authLimit, "pkf:"+auth.ClientIP(r)); err != nil {
		a.fail(w, r, err)
		return
	}
	u, err := a.Auth.FinishPasskeyLogin(r)
	if err != nil {
		a.passkeyFail(w, r, err)
		return
	}
	a.audit(r, "AUTH passkey_first_factor uid=%d", u.ID)
	a.finishLogin(w, r, u, twofa.ViaPasskey)
}

func (a *App) apiPasskeyStepFinish(w http.ResponseWriter, r *http.Request) {
	if err := a.allow(a.authLimit, "pkf:"+auth.ClientIP(r)); err != nil {
		a.fail(w, r, err)
		return
	}
	s, err := a.loadTwoFAStep(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if !s.Has(twofa.MethodPasskey) {
		a.fail(w, r, errBadRequest)
		return
	}
	u, err := a.Auth.FinishPasskeyLogin(r)
	if err != nil {
		a.passkeyFail(w, r, err)
		return
	}
	if u.ID != s.UserID {
		logger.Warn("AUTH passkey step wrong account uid=%d got=%d from=%s", s.UserID, u.ID, auth.ClientCountry(r))
		a.fail(w, r, apiErr{http.StatusUnauthorized, "err.mfa_bad_code"})
		return
	}
	complete, err := a.finishTwoFAMethod(w, s, twofa.MethodPasskey)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if !complete {
		a.okJSON(w, map[string]any{"redirect": "/login/2fa"})
		return
	}
	if err := a.Auth.StartSessionFor(w, r, s.UserID); err != nil {
		a.fail(w, r, err)
		return
	}
	a.audit(r, "AUTH 2fa_ok uid=%d method=passkey from=%s", s.UserID, auth.ClientCountry(r))
	a.okJSON(w, map[string]any{"redirect": "/"})
}

func (a *App) apiPasskeyAddBegin(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	have, err := a.Auth.Passkeys.List(u.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if len(have) >= maxPasskeys {
		a.fail(w, r, errBadRequest)
		return
	}
	options, err := a.Auth.BeginPasskeyRegistration(r, u)
	if err != nil {
		a.passkeyFail(w, r, err)
		return
	}
	a.okJSON(w, map[string]any{"options": options})
}

func (a *App) apiPasskeyAddFinish(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	if err := a.Auth.FinishPasskeyRegistration(r, u, name); err != nil {
		a.passkeyFail(w, r, err)
		return
	}
	a.audit(r, "AUTH passkey_added uid=%d", u.ID)
	a.Notif.Send(u.ID, "passkey_added", "/settings?tab=account", nil)
	a.okJSON(w, nil)
}

// apiPasskeyDelete removes a passkey unless it is the account's last way to
// sign in.
func (a *App) apiPasskeyDelete(w http.ResponseWriter, r *http.Request) {
	u, err := a.needUser(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		a.fail(w, r, errNotFound)
		return
	}
	have, err := a.Auth.Passkeys.List(u.ID)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	n := len(have)
	otherMethod := u.HasPassword() || (u.Email != "" && u.EmailVerified) || u.TelegramID != 0
	if n <= 1 && !otherMethod {
		a.fail(w, r, apiErr{http.StatusBadRequest, "err.passkey_last_method"})
		return
	}
	if err := a.Auth.Passkeys.Delete(u.ID, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			a.fail(w, r, errNotFound)
			return
		}
		a.fail(w, r, err)
		return
	}
	a.okJSON(w, nil)
}

func (a *App) passkeyHost() string {
	u, err := url.Parse(a.Cfg.BaseURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

type PasskeyRow struct {
	ID        int64
	Name      string
	CreatedAt string
	LastUsed  string
	Host      string
	Stale     bool
}

func (a *App) passkeyRows(u *store.User) ([]PasskeyRow, error) {
	infos, err := a.Auth.Passkeys.ListFor(u.ID, a.passkeyHost())
	if err != nil {
		return nil, err
	}
	out := make([]PasskeyRow, 0, len(infos))
	for _, i := range infos {
		row := PasskeyRow{ID: i.ID, Name: i.Name, CreatedAt: i.CreatedAt.Format("2006-01-02 15:04:05"), Host: i.Host, Stale: i.Stale}
		if i.LastUsedAt.Valid {
			row.LastUsed = i.LastUsedAt.Time.Format("2006-01-02 15:04:05")
		}
		out = append(out, row)
	}
	return out, nil
}
