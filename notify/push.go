package notify

import (
	"database/sql"
	"fmt"
	"strings"

	"tvt/secretbox"
	"tvt/store"

	"github.com/CarlSinclair/csuit-libs/webpush"
)

const (
	kvVAPIDPublic  = "vapid_public_key"
	kvVAPIDPrivate = "vapid_private_key_sealed"
	vapidLabel     = "vapid-private"
)

var ErrNoPushDevices = webpush.ErrNoSubscription

type Pusher struct {
	Store  *store.Store
	Secret string
}

func NewPusher(st *store.Store, secret, subject string) *Pusher {
	p := &Pusher{Store: st, Secret: secret}
	webpush.Configure(webpush.Config{
		DB:              func() *sql.DB { return st.DB },
		GetSetting:      p.getSetting,
		SetSetting:      p.setSetting,
		InstanceURL:     func() string { return subject },
		FallbackSubject: subject,
	})
	return p
}

func (p *Pusher) getSetting(key string) (string, error) {
	switch key {
	case "vapid_public_key":
		return p.Store.KVGet(kvVAPIDPublic), nil
	case "vapid_private_key":
		sealed := p.Store.KVGet(kvVAPIDPrivate)
		if sealed == "" {
			return "", nil
		}
		plain, err := secretbox.Open(p.Secret, vapidLabel, sealed)
		if err != nil {
			return "", fmt.Errorf("open vapid private key: %w", err)
		}
		return plain, nil
	}
	return "", fmt.Errorf("push setting %q is not stored", key)
}

func (p *Pusher) setSetting(key, value string) error {
	switch key {
	case "vapid_public_key":
		return p.Store.KVSet(kvVAPIDPublic, value)
	case "vapid_private_key":
		sealed, err := secretbox.Seal(p.Secret, vapidLabel, value)
		if err != nil {
			return fmt.Errorf("seal vapid private key: %w", err)
		}
		return p.Store.KVSet(kvVAPIDPrivate, sealed)
	}
	return fmt.Errorf("push setting %q is not stored", key)
}

func (p *Pusher) PublicKey() (string, error) { return webpush.GetVAPIDPublicKey() }

func (p *Pusher) SendToUser(userID int64, title, body, link string, unread int) (int, error) {
	return p.send(userID, title, body, link, unread, false)
}

func (p *Pusher) SendTestToUser(userID int64, title, body, link string, unread int) (int, error) {
	return p.send(userID, title, body, link, unread, true)
}

func (p *Pusher) send(userID int64, title, body, link string, unread int, force bool) (int, error) {
	n := int64(unread)
	return webpush.Send(userID, webpush.Message{Title: title, Body: body, Link: link, UnreadCount: &n, Force: force})
}

func ValidBrowserEndpoint(raw string) bool {
	return webpush.ValidatePushEndpoint(strings.TrimSpace(raw)) == nil
}

func ValidDeviceEndpoint(raw string) bool {
	return webpush.ValidateDeviceEndpoint(strings.TrimSpace(raw)) == nil
}
