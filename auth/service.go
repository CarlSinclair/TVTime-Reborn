package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tvt/logger"
	"tvt/store"

	"github.com/CarlSinclair/csuit-libs/authkit"
	"github.com/CarlSinclair/csuit-libs/passkeys"
	"github.com/CarlSinclair/csuit-libs/session"
	"github.com/CarlSinclair/csuit-libs/validate"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	AccessTokenDuration  = 15 * time.Minute
	RefreshTokenDuration = 30 * 24 * time.Hour
	RotationGrace        = 60 * time.Second
	EmailTokenDuration   = 5 * time.Minute

	PurposeLogin  = "login"
	PurposeReset  = "reset"
	PurposeVerify = "verify"
	PurposeEmail  = "emailchange"
)

var (
	ErrBadCredentials = errors.New("invalid credentials")
	ErrDeactivated    = errors.New("account deactivated")
	ErrBadToken       = errors.New("invalid or expired token")
	ErrPasswordRules  = errors.New("password does not meet requirements")
)

type Service struct {
	Store      *store.Store
	Secret     []byte
	Secure     bool
	Cookies    *authkit.CookieSessions
	Sessions   *session.Manager
	Kit        *authkit.Service
	Passkeys   *passkeys.Service
	passkeysOn bool

	OnNewDevice func(userID int64)
}

func New(st *store.Store, secret string, secure bool) *Service {
	dbf := func() *sql.DB { return st.DB }
	s := &Service{Store: st, Secret: []byte(secret), Secure: secure}
	cs := &authkit.CookieSessions{
		Secret: secret,
		DB:     dbf,
		Name:   fieldSession,
		TTL:    func() time.Duration { return RefreshTokenDuration },
		Tag:    "tvt",
		Stay:   true,
		OnNewDevice: func(uid int64) {
			if s.OnNewDevice != nil {
				s.OnNewDevice(uid)
			}
		},
		Read:  s.field,
		Write: func(w http.ResponseWriter, _ *http.Request, name, value string) { s.setField(w, name, value) },
	}
	if err := cs.Init(); err != nil {
		panic(fmt.Sprintf("tvt auth: %v", err))
	}
	s.Cookies = cs
	s.Sessions = cs.Mgr
	s.Kit = cs.Kit
	s.Passkeys = newPasskeys(dbf, cs.Mgr)
	return s
}

func hashToken(t string) string { return authkit.HashToken(t) }

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func ValidPassword(p string) error {
	if len(p) > 72 || len(validate.PasswordStrengthErrors(p)) > 0 {
		return ErrPasswordRules
	}
	return nil
}

func HashPassword(p string) (string, error) {
	if err := ValidPassword(p); err != nil {
		return "", err
	}
	h, err := validate.HashPassword(p)
	if err != nil {
		return "", fmt.Errorf("bcrypt: %w", err)
	}
	return h, nil
}

func (s *Service) Login(email, password string) (*store.User, error) {
	u, err := s.Store.UserByEmail(strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		validate.BurnPasswordCheck(password)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrBadCredentials
		}
		return nil, fmt.Errorf("login lookup: %w", err)
	}
	if u.PasswordHash == "" {
		validate.BurnPasswordCheck(password)
		return nil, ErrBadCredentials
	}
	if !validate.CheckPasswordHash(password, u.PasswordHash) {
		return nil, ErrBadCredentials
	}
	if u.IsDeactivated && !u.SelfDeactivated {
		return nil, ErrDeactivated
	}
	return u, nil
}

// CheckPassword verifies a password against an already loaded account.
func (s *Service) CheckPassword(u *store.User, password string) bool {
	if u.PasswordHash == "" {
		return false
	}
	return validate.CheckPasswordHash(password, u.PasswordHash)
}

func (s *Service) signToken(userID int64, scope string, ttl time.Duration) (string, error) {
	now := time.Now()
	return authkit.SignHS256(string(s.Secret), jwt.MapClaims{
		"user_id": userID,
		"jti":     uuid.NewString(),
		"scope":   scope,
		"iat":     now.Unix(),
		"exp":     now.Add(ttl).Unix(),
	})
}

func (s *Service) parseToken(raw, scope string) (int64, error) {
	claims, err := authkit.ParseHS256(string(s.Secret), raw)
	if err != nil {
		return 0, ErrBadToken
	}
	if sc, _ := claims["scope"].(string); sc != scope {
		return 0, ErrBadToken
	}
	uid, err := authkit.ClaimInt64(claims["user_id"])
	if err != nil {
		return 0, ErrBadToken
	}
	return uid, nil
}

func (s *Service) parseSessionToken(raw, scope string) (int64, string, error) {
	uid, err := s.parseToken(raw, scope)
	if err != nil {
		return 0, "", err
	}
	claims, err := authkit.UnverifiedClaims(raw)
	if err != nil {
		return 0, "", ErrBadToken
	}
	sid, _ := claims["sid"].(string)
	return uid, sid, nil
}

func deviceTag(r *http.Request) string {
	if r == nil {
		return ""
	}
	return authkit.DeviceTag(r.Header.Get("User-Agent"))
}

func (s *Service) tokenDevice(raw string) string {
	claims, err := authkit.ParseHS256(string(s.Secret), raw)
	if err != nil {
		return ""
	}
	ua, _ := claims["ua"].(string)
	return ua
}

func (s *Service) ClearCookies(w http.ResponseWriter) {
	s.setField(w, fieldSession, "")
}

func (s *Service) StartSession(w http.ResponseWriter, userID int64) error {
	return s.StartSessionFor(w, nil, userID)
}

// StartSessionFor starts a session and ties its refresh token to the browser
// that asked for it.
func (s *Service) StartSessionFor(w http.ResponseWriter, r *http.Request, userID int64) error {
	if u, err := s.Store.UserByID(userID); err != nil {
		return fmt.Errorf("session user uid=%d: %w", userID, err)
	} else if u.IsDeactivated {
		if !u.SelfDeactivated {
			return ErrDeactivated
		}
		if err := s.Store.Reactivate(userID); err != nil {
			return fmt.Errorf("reactivate uid=%d: %w", userID, err)
		}
		logger.Info("AUTH account reactivated by signing in uid=%d", userID)
	}
	if r == nil {
		r = &http.Request{Header: http.Header{}, URL: &url.URL{}}
	}
	_, err := s.Cookies.Start(w, r, userID, "")
	return err
}

// Authenticate resolves the signed-in user for a request. An expired access
// token is renewed from the refresh cookie. Rotation is claimed with a single
// conditional UPDATE so that when several concurrent requests present the same
// refresh token, exactly one rotates it; the others are inside the grace window
// and only receive a fresh access token (the winner's Set-Cookie carries the
// new refresh token). A superseded token outside the window is rejected.

func (s *Service) Authenticate(w http.ResponseWriter, r *http.Request) (*store.User, error) {
	uid, _, ok, err := s.Cookies.Resolve(w, r)
	if err != nil {
		return nil, fmt.Errorf("resolve session: %w", err)
	}
	if !ok {
		return nil, ErrBadToken
	}
	u, err := s.loadUser(uid)
	if err != nil {
		if errors.Is(err, ErrBadToken) {
			s.ClearCookies(w)
		}
		return nil, err
	}
	return u, nil
}

func (s *Service) loadUser(uid int64) (*store.User, error) {
	u, err := s.Store.UserByID(uid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrBadToken
		}
		return nil, fmt.Errorf("load user uid=%d: %w", uid, err)
	}
	if u.IsDeactivated {
		return nil, ErrDeactivated
	}
	return u, nil
}

func (s *Service) EndSession(w http.ResponseWriter, r *http.Request) error {
	s.Cookies.End(w, r)
	return nil
}

// RevokeOthers signs every device out but the one the request comes from.
func (s *Service) RevokeOthers(r *http.Request, userID int64) error {
	uid, sid := s.Cookies.SIDFrom(r)
	if uid != userID || sid == "" {
		return fmt.Errorf("revoke others uid=%d: the request has no session to keep", userID)
	}
	if err := s.Sessions.RevokeAll(r.Context(), userID, sid); err != nil {
		return fmt.Errorf("revoke others uid=%d: %w", userID, err)
	}
	return nil
}

func (s *Service) RevokeAll(userID int64) error {
	if err := s.Sessions.RevokeAll(context.Background(), userID, ""); err != nil {
		return fmt.Errorf("revoke all uid=%d: %w", userID, err)
	}
	return nil
}

func (s *Service) IssueEmailToken(userID int64, purpose string) (string, error) {
	raw, err := randomToken()
	if err != nil {
		return "", err
	}
	if _, err := s.Store.DB.Exec(`INSERT INTO email_tokens (token_hash, user_id, purpose, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		hashToken(raw), userID, purpose, store.Ts(time.Now().Add(EmailTokenDuration)), store.Now()); err != nil {
		return "", fmt.Errorf("store email token uid=%d purpose=%s: %w", userID, purpose, err)
	}
	return raw, nil
}

// ConsumeEmailToken atomically marks a token used; two concurrent submissions
// of the same link cannot both succeed.
func (s *Service) ConsumeEmailToken(raw, purpose string) (int64, error) {
	h := hashToken(raw)
	res, err := s.Store.DB.Exec(`UPDATE email_tokens SET used_at = ? WHERE token_hash = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?`,
		store.Now(), h, purpose, store.Now())
	if err != nil {
		return 0, fmt.Errorf("consume email token purpose=%s: %w", purpose, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("consume email token rows: %w", err)
	}
	if n != 1 {
		return 0, ErrBadToken
	}
	var uid int64
	if err := s.Store.DB.QueryRow(`SELECT user_id FROM email_tokens WHERE token_hash = ?`, h).Scan(&uid); err != nil {
		return 0, fmt.Errorf("read email token owner: %w", err)
	}
	return uid, nil
}
