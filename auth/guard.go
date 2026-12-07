package auth

import (
	"context"
	"net/http"
	"time"

	"github.com/CarlSinclair/csuit-libs/geo"
	"github.com/CarlSinclair/csuit-libs/limiter"

	"tvt/logger"
	"tvt/store"
)

type ctxKey int

const userKey ctxKey = 1

func WithUser(ctx context.Context, u *store.User) context.Context {
	return context.WithValue(ctx, userKey, u)
}

func UserFrom(ctx context.Context) *store.User {
	u, _ := ctx.Value(userKey).(*store.User)
	return u
}

// ClientIP is the caller's address, for rate limiting only. It is never logged.
func ClientIP(r *http.Request) string { return geo.ClientIP(r) }

// ClientCountry is the Cloudflare geolocation logs record instead of an address.
func ClientCountry(r *http.Request) string { return logger.LocationFromRequest(r) }

type Limiter struct {
	limiter.Window
	window time.Duration
	max    int
}

func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{window: window, max: max}
}

func (l *Limiter) Allow(key string) bool { return l.Window.Allow(key, l.max, l.window) }

func (s *Service) CSRFBase(r *http.Request) string { return s.field(r, fieldCSRF) }

func (s *Service) SetCSRFBase(w http.ResponseWriter, r *http.Request, v string) {
	s.setField(w, fieldCSRF, v)
}
