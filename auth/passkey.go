package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"tvt/logger"
	"tvt/store"

	"github.com/CarlSinclair/csuit-libs/passkeys"
	"github.com/CarlSinclair/csuit-libs/session"
)

var (
	ErrPasskeyUnavailable = errors.New("passkeys are not configured")
	ErrPasskeyFailed      = errors.New("passkey verification failed")
	ErrChallengeExpired   = errors.New("passkey challenge expired")
)

// appCert is the fingerprint of the certificate the published Android app is signed with.
const appCert = "5C:E9:DF:52:72:60:DA:0B:4E:27:0D:20:15:1D:15:C9:A3:B9:44:23:BA:06:B9:1C:E3:D6:B2:B8:2E:12:89:89"

func newPasskeys(db func() *sql.DB, sessions *session.Manager) *passkeys.Service {
	return &passkeys.Service{
		Challenges: &passkeys.MemoryChallenges{},
		DB:         db,
		Dialect:    passkeys.SQLite,
		Apps:       []passkeys.App{{Package: "com.tvtreborn.app", Cert: appCert}},
		Revoke:     func(ctx context.Context, userID int64, sid string) error { return sessions.Revoke(ctx, userID, sid) },
	}
}

func (s *Service) EnablePasskeys(displayName string) {
	s.Passkeys.DisplayName = displayName
	s.passkeysOn = true
}

func (s *Service) PasskeysEnabled() bool { return s.passkeysOn }

func passkeyErr(err error) error {
	switch {
	case errors.Is(err, passkeys.ErrChallengeMissing):
		return ErrChallengeExpired
	case errors.Is(err, passkeys.ErrRejected):
		return ErrPasskeyFailed
	}
	return err
}

func passkeyName(u *store.User) string {
	if u.Email != "" {
		return u.Email
	}
	return u.Username
}

func (s *Service) BeginPasskeyLogin(r *http.Request) (any, string, error) {
	if !s.passkeysOn {
		return nil, "", ErrPasskeyUnavailable
	}
	assertion, token, err := s.Passkeys.BeginLogin(r)
	if err != nil {
		return nil, "", fmt.Errorf("begin passkey login: %w", err)
	}
	return assertion, token, nil
}

func (s *Service) FinishPasskeyLogin(r *http.Request) (*store.User, error) {
	if !s.passkeysOn {
		return nil, ErrPasskeyUnavailable
	}
	uid, err := s.Passkeys.FinishLogin(r, r.URL.Query().Get("t"))
	if err != nil {
		return nil, passkeyErr(err)
	}
	return s.loadUser(uid)
}

func (s *Service) BeginPasskeyRegistration(r *http.Request, u *store.User) (any, error) {
	if !s.passkeysOn {
		return nil, ErrPasskeyUnavailable
	}
	creation, err := s.Passkeys.BeginRegistration(r, u.ID, passkeyName(u))
	if err != nil {
		return nil, fmt.Errorf("begin passkey registration uid=%d: %w", u.ID, err)
	}
	return creation, nil
}

func (s *Service) FinishPasskeyRegistration(r *http.Request, u *store.User, name string) error {
	if !s.passkeysOn {
		return ErrPasskeyUnavailable
	}
	err := s.Passkeys.FinishRegistration(r, u.ID, passkeyName(u), name)
	if err == nil {
		return nil
	}
	if errors.Is(err, passkeys.ErrChallengeMissing) {
		return ErrChallengeExpired
	}
	logger.Warn("PASSKEY registration failed uid=%d err=%v", u.ID, err)
	return ErrPasskeyFailed
}
