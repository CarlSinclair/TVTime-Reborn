package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"tvt/logger"
)

const EventLease = 14 * 24 * time.Hour

func (u *User) IsRemote() bool { return u.RemoteHost != "" }

// RemoteHandle is the name@host form of a person on another server.
func RemoteHandle(name, host string) string {
	return strings.ToLower(name) + "@" + strings.ToLower(host)
}

// LocalPart is the username on its own server.
func (u *User) LocalPart() string {
	if u.IsRemote() {
		if i := strings.LastIndex(u.Username, "@"); i > 0 {
			return u.Username[:i]
		}
	}
	return u.Username
}

// EnsureRemoteUser creates or refreshes the local stand-in for a person on
// another server. It has no password or email and can never sign in; it exists
// so friendships, blocks, reports and the feed work with one kind of user.
func (s *Store) EnsureRemoteUser(host, name, display string) (*User, error) {
	handle := RemoteHandle(name, host)
	u, err := s.UserByUsername(handle)
	if err == nil {
		if u.RemoteHost == "" {
			return nil, ErrForbidden
		}
		if display != "" && display != u.DisplayName {
			if _, err := s.DB.Exec(`UPDATE users SET display_name = ? WHERE id = ?`, display, u.ID); err != nil {
				return nil, fmt.Errorf("refresh remote user %s: %w", handle, err)
			}
			u.DisplayName = display
		}
		return u, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if _, err := s.DB.Exec(`INSERT INTO users (username, display_name, remote_host, locale, notify_in_app, notify_push, notify_email, notify_telegram, created_at) VALUES (?,?,?,'en',0,0,0,0,?)`,
		handle, display, strings.ToLower(host), Now()); err != nil {
		return nil, fmt.Errorf("create remote user %s: %w", handle, err)
	}
	return s.UserByUsername(handle)
}

type RemoteFriend struct {
	UserID   int64
	Username string
	Host     string
}

// RemoteFriends are the accepted friends of a local user who live elsewhere.
func (s *Store) RemoteFriends(userID int64) ([]RemoteFriend, error) {
	rows, err := s.DB.Query(`SELECT u.id, u.username, u.remote_host FROM friend_requests f
	  JOIN users u ON u.id = CASE WHEN f.requester_id = ? THEN f.addressee_id ELSE f.requester_id END
	  WHERE f.status = 'accepted' AND (f.requester_id = ? OR f.addressee_id = ?) AND u.remote_host <> '' AND u.is_deactivated = 0`, userID, userID, userID)
	if err != nil {
		return nil, fmt.Errorf("remote friends uid=%d: %w", userID, err)
	}
	defer rows.Close()
	var out []RemoteFriend
	for rows.Next() {
		var f RemoteFriend
		if err := rows.Scan(&f.UserID, &f.Username, &f.Host); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// HasLocalFriendOf says whether anyone on this server is friends with the
// given remote person, which is what entitles that person's activity to be kept.
func (s *Store) HasLocalFriendOf(remoteID int64) (bool, error) {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM friend_requests f JOIN users u ON u.id = CASE WHEN f.requester_id = ? THEN f.addressee_id ELSE f.requester_id END
	  WHERE f.status = 'accepted' AND (f.requester_id = ? OR f.addressee_id = ?) AND u.remote_host = ''`, remoteID, remoteID, remoteID).Scan(&n); err != nil {
		return false, fmt.Errorf("local friends of %d: %w", remoteID, err)
	}
	return n > 0, nil
}

type Peer struct {
	Host      string
	PublicKey string
	Blocked   bool
}

func (s *Store) PeerByHost(host string) (*Peer, error) {
	var p Peer
	var b int
	err := s.DB.QueryRow(`SELECT host, public_key, blocked FROM federation_peers WHERE host = ?`, strings.ToLower(host)).Scan(&p.Host, &p.PublicKey, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("peer %s: %w", host, err)
	}
	p.Blocked = b == 1
	return &p, nil
}

func (s *Store) PinPeer(host, key string) error {
	if _, err := s.DB.Exec(`INSERT INTO federation_peers (host, public_key, first_seen, last_seen) VALUES (?,?,?,?)
	  ON CONFLICT(host) DO UPDATE SET last_seen = excluded.last_seen`, strings.ToLower(host), key, Now(), Now()); err != nil {
		return fmt.Errorf("pin peer %s: %w", host, err)
	}
	return nil
}

type PeerInfo struct {
	Host      string
	FirstSeen string
	LastSeen  string
	Blocked   bool
	New       bool
	Share     bool
	// Media is the origin the server's pictures are loaded from, if known.
	Media  string
	Name   string
	Avatar string
}

func (s *Store) CountPeers() (int, error) {
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM federation_peers`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count peers: %w", err)
	}
	return n, nil
}

func (s *Store) Peers(limit, offset int) ([]PeerInfo, error) {
	rows, err := s.DB.Query(`SELECT p.host, p.first_seen, p.last_seen, p.blocked, p.acked, p.share, COALESCE(m.origin, '')
	  FROM federation_peers p LEFT JOIN federation_media m ON m.host = p.host ORDER BY p.acked, p.host LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list peers: %w", err)
	}
	defer rows.Close()
	var out []PeerInfo
	for rows.Next() {
		var p PeerInfo
		var b, ack, sh int
		if err := rows.Scan(&p.Host, &p.FirstSeen, &p.LastSeen, &b, &ack, &sh, &p.Media); err != nil {
			return nil, err
		}
		p.Blocked, p.New, p.Share = b == 1, ack == 0, sh == 1
		p.Name = s.PeerName(p.Host)
		p.Avatar, _ = s.PeerAvatar(p.Host)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPeerShare allow-lists a server: activity and episode comments are shared
// with it and accepted from it.
func (s *Store) SetPeerShare(host string, share bool) error {
	v := 0
	if share {
		v = 1
	}
	res, err := s.DB.Exec(`UPDATE federation_peers SET share = ? WHERE host = ?`, v, strings.ToLower(host))
	if err != nil {
		return fmt.Errorf("share peer %s: %w", host, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PeerShares says whether a server is allow-listed for sharing.
func (s *Store) PeerShares(host string) (bool, error) {
	var v int
	err := s.DB.QueryRow(`SELECT share FROM federation_peers WHERE host = ? AND blocked = 0`, strings.ToLower(host)).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("peer share %s: %w", host, err)
	}
	return v == 1, nil
}

// SharePeers lists the allow-listed servers.
func (s *Store) SharePeers() ([]string, error) {
	rows, err := s.DB.Query(`SELECT host FROM federation_peers WHERE share = 1 AND blocked = 0 ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("list share peers: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) SetPeerBlocked(host string, blocked bool) error {
	v := 0
	if blocked {
		v = 1
	}
	res, err := s.DB.Exec(`UPDATE federation_peers SET blocked = ? WHERE host = ?`, v, strings.ToLower(host))
	if err != nil {
		return fmt.Errorf("block peer %s: %w", host, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ForgetPeer removes the pinned key, so the next contact learns it afresh.
// DropRemoteCommentsFrom deletes every comment copied from a server.
func (s *Store) DropRemoteCommentsFrom(host string) (int64, error) {
	res, err := s.DB.Exec(`DELETE FROM remote_comments WHERE host = ?`, strings.ToLower(host))
	if err != nil {
		return 0, fmt.Errorf("drop remote comments from %s: %w", host, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) ForgetPeer(host string) error {
	if _, err := s.DB.Exec(`DELETE FROM federation_peers WHERE host = ?`, strings.ToLower(host)); err != nil {
		return fmt.Errorf("forget peer %s: %w", host, err)
	}
	for _, k := range []string{peerNameKey, peerAvatarKey, catchUpKey} {
		if err := s.KVDelete(k + strings.ToLower(host)); err != nil {
			logger.Error("STORE forget peer %s: leftover profile not removed: %v", host, err)
		}
	}
	return nil
}

// RememberSignature records a signature that was just accepted and reports
// whether it was new; a signature seen before is a replay. The record survives
// restarts.
func (s *Store) RememberSignature(sig string) (bool, error) {
	res, err := s.DB.Exec(`INSERT OR IGNORE INTO fed_seen (sig, seen_at) VALUES (?,?)`, sig, Now())
	if err != nil {
		return false, fmt.Errorf("remember signature: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) PurgeSignatures(olderThan time.Duration) error {
	_, err := s.DB.Exec(`DELETE FROM fed_seen WHERE seen_at < ?`, Ts(time.Now().Add(-olderThan)))
	if err != nil {
		return fmt.Errorf("purge signatures: %w", err)
	}
	return nil
}

type OutboxItem struct {
	ID       int64
	Host     string
	Path     string
	Body     string
	Attempts int
}

func (s *Store) Enqueue(host, path, body string) error {
	if _, err := s.DB.Exec(`INSERT INTO fed_outbox (host, path, body, next_at, created_at) VALUES (?,?,?,?,?)`, strings.ToLower(host), path, body, Now(), Now()); err != nil {
		return fmt.Errorf("enqueue %s: %w", host, err)
	}
	return nil
}

// DueOutbox lists up to limit messages per server, oldest first, for servers
// whose oldest message is due. Later messages wait for the oldest one.
func (s *Store) DueOutbox(limit int) ([]OutboxItem, error) {
	rows, err := s.DB.Query(`WITH q AS (
	    SELECT id, host, path, body, attempts, ROW_NUMBER() OVER (PARTITION BY host ORDER BY id) AS pos,
	      FIRST_VALUE(next_at) OVER (PARTITION BY host ORDER BY id) AS due FROM fed_outbox)
	  SELECT id, host, path, body, attempts FROM q WHERE due <= ? AND pos <= ? ORDER BY id`, Now(), limit)
	if err != nil {
		return nil, fmt.Errorf("due outbox: %w", err)
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		var it OutboxItem
		if err := rows.Scan(&it.ID, &it.Host, &it.Path, &it.Body, &it.Attempts); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) OutboxDone(id int64) error {
	_, err := s.DB.Exec(`DELETE FROM fed_outbox WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("outbox done %d: %w", id, err)
	}
	return nil
}

// HoldOutbox makes a server's whole queue wait by postponing its oldest message.
func (s *Store) HoldOutbox(host string, attempts int, after time.Duration) error {
	if _, err := s.DB.Exec(`UPDATE fed_outbox SET attempts = ?, next_at = ? WHERE id = (SELECT MIN(id) FROM fed_outbox WHERE host = ?)`,
		attempts, Ts(time.Now().Add(after)), strings.ToLower(host)); err != nil {
		return fmt.Errorf("hold outbox %s: %w", host, err)
	}
	return nil
}

// ReleaseOutbox makes everything queued for a server due now, for when it has
// just shown that it is back, and reports whether anything is queued.
func (s *Store) ReleaseOutbox(host string) (bool, error) {
	res, err := s.DB.Exec(`UPDATE fed_outbox SET next_at = ? WHERE host = ?`, Now(), strings.ToLower(host))
	if err != nil {
		return false, fmt.Errorf("release outbox %s: %w", host, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("release outbox %s: %w", host, err)
	}
	return n > 0, nil
}

// ExpireOutbox deletes messages to a server that were queued longer ago than age.
func (s *Store) ExpireOutbox(host string, age time.Duration) (int64, error) {
	res, err := s.DB.Exec(`DELETE FROM fed_outbox WHERE host = ? AND created_at < ?`, strings.ToLower(host), Ts(time.Now().Add(-age)))
	if err != nil {
		return 0, fmt.Errorf("expire outbox %s: %w", host, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("expire outbox %s: %w", host, err)
	}
	return n, nil
}

const catchUpKey = "fed_catchup:"

// CatchUpCursor is the last comment id fetched from a server that is marked for
// catch-up, or "" when it is not marked.
func (s *Store) CatchUpCursor(host string) string { return s.KVGet(catchUpKey + strings.ToLower(host)) }

// SetCatchUp marks a server for catch-up, continuing after the given comment id.
func (s *Store) SetCatchUp(host string, after int64) error {
	if err := s.KVSet(catchUpKey+strings.ToLower(host), strconv.FormatInt(after, 10)); err != nil {
		return fmt.Errorf("mark %s for catch-up: %w", host, err)
	}
	return nil
}

func (s *Store) ClearCatchUp(host string) error {
	return s.KVDelete(catchUpKey + strings.ToLower(host))
}

// LapsedCommentHosts lists the servers with copies whose lease has run out.
func (s *Store) LapsedCommentHosts() ([]string, error) {
	rows, err := s.DB.Query(`SELECT DISTINCT host FROM remote_comments WHERE expires_at < ?`, Now())
	if err != nil {
		return nil, fmt.Errorf("lapsed comment hosts: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("lapsed comment hosts: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SharedCommentIDs pages through the episode comments other servers may hold:
// still shown, by local people who share their activity.
func (s *Store) SharedCommentIDs(after int64, limit int) ([]int64, error) {
	rows, err := s.DB.Query(`SELECT c.id FROM comments c JOIN users u ON u.id = c.user_id
	  WHERE c.id > ? AND c.episode_id IS NOT NULL AND c.deleted_at IS NULL AND c.hidden_at IS NULL
	    AND u.is_deactivated = 0 AND u.remote_host = '' AND u.share_activity = 1 ORDER BY c.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("shared comments after %d: %w", after, err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("shared comments after %d: %w", after, err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type RemoteEvent struct {
	Ref, Kind, Show, Poster, Excerpt, At string
	ShowTMDB                             int64
	Season, Episode, Count, Stars        int
}

func (s *Store) SaveRemoteEvent(userID int64, e RemoteEvent) error {
	if e.Count < 1 {
		e.Count = 1
	}
	if _, err := s.DB.Exec(`INSERT INTO remote_events (user_id, ref, kind, show_tmdb, show_name, poster, season, episode, count, stars, excerpt, at, expires_at)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
	  ON CONFLICT(user_id, ref) DO UPDATE SET kind = excluded.kind, show_name = excluded.show_name, count = excluded.count, stars = excluded.stars, excerpt = excluded.excerpt, at = excluded.at, expires_at = excluded.expires_at`,
		userID, e.Ref, e.Kind, e.ShowTMDB, e.Show, e.Poster, e.Season, e.Episode, e.Count, e.Stars, e.Excerpt, e.At, Ts(time.Now().Add(EventLease))); err != nil {
		return fmt.Errorf("save remote event uid=%d ref=%s: %w", userID, e.Ref, err)
	}
	return nil
}

func (s *Store) RetractRemoteEvent(userID int64, ref string) error {
	_, err := s.DB.Exec(`DELETE FROM remote_events WHERE user_id = ? AND ref = ?`, userID, ref)
	if err != nil {
		return fmt.Errorf("retract remote event uid=%d: %w", userID, err)
	}
	return nil
}

func (s *Store) PurgeExpiredRemote() error {
	if _, err := s.DB.Exec(`DELETE FROM remote_events WHERE expires_at < ?`, Now()); err != nil {
		return fmt.Errorf("purge remote events: %w", err)
	}
	if _, err := s.DB.Exec(`DELETE FROM remote_comments WHERE expires_at < ?`, Now()); err != nil {
		return fmt.Errorf("purge remote comments: %w", err)
	}
	return nil
}

func (s *Store) DropRemoteEvents(userID int64) error {
	_, err := s.DB.Exec(`DELETE FROM remote_events WHERE user_id = ?`, userID)
	if err != nil {
		return fmt.Errorf("drop remote events uid=%d: %w", userID, err)
	}
	return nil
}

// CommentLease is how long a copy of another server's comment is kept unless
// that server confirms it still exists.
const CommentLease = 24 * time.Hour

// RemoteComment is a copy of a comment written on another server.
type RemoteComment struct {
	ID           int64
	UserID       int64
	Handle, Name string
	Host, Ref    string
	ParentRef    string
	// ParentHost is the server the parent comment lives on; empty means the
	// same server as this comment.
	ParentHost        string
	ShowTMDB          int64
	Season, Episode   int
	Body              string
	Spoiler           bool
	CreatedAt, Edited string
	ExpiresAt         string
	// Image is the address of the picture on the sender's picture host.
	Image string
}

func (s *Store) SaveRemoteComment(c RemoteComment) error {
	sp := 0
	if c.Spoiler {
		sp = 1
	}
	if _, err := s.DB.Exec(`INSERT INTO remote_comments (user_id, host, ref, parent_ref, parent_host, show_tmdb, season, episode, body, spoiler, created_at, edited_at, expires_at, image_url)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	  ON CONFLICT(host, ref) DO UPDATE SET body = excluded.body, spoiler = excluded.spoiler, edited_at = excluded.edited_at, expires_at = excluded.expires_at, image_url = excluded.image_url`,
		c.UserID, strings.ToLower(c.Host), c.Ref, c.ParentRef, strings.ToLower(c.ParentHost), c.ShowTMDB, c.Season, c.Episode, c.Body, sp, c.CreatedAt, c.Edited, Ts(time.Now().Add(CommentLease)), c.Image); err != nil {
		return fmt.Errorf("save remote comment %s/%s: %w", c.Host, c.Ref, err)
	}
	return nil
}

// RenewRemoteComment extends a lease and refreshes what the home server says
// the comment now reads.
func (s *Store) RenewRemoteComment(host, ref, body string, spoiler bool, edited, image string) error {
	sp := 0
	if spoiler {
		sp = 1
	}
	if _, err := s.DB.Exec(`UPDATE remote_comments SET body = ?, spoiler = ?, edited_at = ?, expires_at = ?, image_url = ? WHERE host = ? AND ref = ?`,
		body, sp, edited, Ts(time.Now().Add(CommentLease)), image, strings.ToLower(host), ref); err != nil {
		return fmt.Errorf("renew remote comment %s/%s: %w", host, ref, err)
	}
	return nil
}

// DeleteRemoteComment removes a copy (and any replies to it from the same
// server) once its home server says it is gone.
func (s *Store) DeleteRemoteComment(host, ref string) error {
	if _, err := s.DB.Exec(`DELETE FROM remote_comments WHERE host = ? AND (ref = ? OR parent_ref = ?)`, strings.ToLower(host), ref, ref); err != nil {
		return fmt.Errorf("delete remote comment %s/%s: %w", host, ref, err)
	}
	return nil
}

// DeleteRemoteCommentsOf removes every copy of one person's comments.
func (s *Store) DeleteRemoteCommentsOf(userID int64) error {
	if _, err := s.DB.Exec(`DELETE FROM remote_comments WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete remote comments uid=%d: %w", userID, err)
	}
	return nil
}

func (s *Store) RemoteCommentAuthor(host, ref string) (int64, error) {
	var id int64
	err := s.DB.QueryRow(`SELECT user_id FROM remote_comments WHERE host = ? AND ref = ?`, strings.ToLower(host), ref).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("remote comment author %s/%s: %w", host, ref, err)
	}
	return id, nil
}

// RemoteCommentsFor lists the copies of other servers' comments on one episode
// that the viewer may see: their authors are neither blocked nor suspended.
func (s *Store) RemoteCommentsFor(showTMDB int64, season, episode int, viewerID int64) ([]RemoteComment, error) {
	rows, err := s.DB.Query(`SELECT c.id, c.user_id, u.username, u.display_name, c.host, c.ref, c.parent_ref, c.parent_host, c.show_tmdb, c.season, c.episode, c.body, c.spoiler, c.created_at, c.edited_at, c.expires_at, c.image_url
	  FROM remote_comments c JOIN users u ON u.id = c.user_id
	  WHERE c.show_tmdb = ? AND c.season = ? AND c.episode = ? AND c.expires_at > ? AND u.is_deactivated = 0
	    AND NOT EXISTS (SELECT 1 FROM blocks b WHERE (b.blocker_id = ? AND b.blocked_id = c.user_id) OR (b.blocker_id = c.user_id AND b.blocked_id = ?))
	  ORDER BY c.created_at ASC, c.id ASC LIMIT 200`, showTMDB, season, episode, Now(), viewerID, viewerID)
	if err != nil {
		return nil, fmt.Errorf("remote comments show=%d s%de%d: %w", showTMDB, season, episode, err)
	}
	defer rows.Close()
	var out []RemoteComment
	for rows.Next() {
		var c RemoteComment
		var sp int
		if err := rows.Scan(&c.ID, &c.UserID, &c.Handle, &c.Name, &c.Host, &c.Ref, &c.ParentRef, &c.ParentHost, &c.ShowTMDB, &c.Season, &c.Episode, &c.Body, &sp, &c.CreatedAt, &c.Edited, &c.ExpiresAt, &c.Image); err != nil {
			return nil, err
		}
		c.Spoiler = sp == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) RemoteCommentByID(id int64) (*RemoteComment, error) {
	var c RemoteComment
	var sp int
	err := s.DB.QueryRow(`SELECT c.id, c.user_id, u.username, u.display_name, c.host, c.ref, c.parent_ref, c.parent_host, c.show_tmdb, c.season, c.episode, c.body, c.spoiler, c.created_at, c.edited_at, c.expires_at, c.image_url
	  FROM remote_comments c JOIN users u ON u.id = c.user_id WHERE c.id = ?`, id).Scan(&c.ID, &c.UserID, &c.Handle, &c.Name, &c.Host, &c.Ref, &c.ParentRef, &c.ParentHost, &c.ShowTMDB, &c.Season, &c.Episode, &c.Body, &sp, &c.CreatedAt, &c.Edited, &c.ExpiresAt, &c.Image)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("remote comment %d: %w", id, err)
	}
	c.Spoiler = sp == 1
	return &c, nil
}

// DueRenewals lists copies whose lease ends within the window, newest first,
// so each can be re-confirmed with its home server.
func (s *Store) DueRenewals(within time.Duration, limit int) ([]RemoteComment, error) {
	rows, err := s.DB.Query(`SELECT id, user_id, '', '', host, ref, parent_ref, parent_host, show_tmdb, season, episode, body, spoiler, created_at, edited_at, expires_at, image_url
	  FROM remote_comments WHERE expires_at < ? ORDER BY host, expires_at LIMIT ?`, Ts(time.Now().Add(within)), limit)
	if err != nil {
		return nil, fmt.Errorf("due renewals: %w", err)
	}
	defer rows.Close()
	var out []RemoteComment
	for rows.Next() {
		var c RemoteComment
		var sp int
		if err := rows.Scan(&c.ID, &c.UserID, &c.Handle, &c.Name, &c.Host, &c.Ref, &c.ParentRef, &c.ParentHost, &c.ShowTMDB, &c.Season, &c.Episode, &c.Body, &sp, &c.CreatedAt, &c.Edited, &c.ExpiresAt, &c.Image); err != nil {
			return nil, err
		}
		c.Spoiler = sp == 1
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetPeerMedia remembers the origin a server says its comment pictures load from.
func (s *Store) SetPeerMedia(host, origin string) error {
	if _, err := s.DB.Exec(`INSERT INTO federation_media (host, origin, checked_at) VALUES (?, ?, ?)
	  ON CONFLICT(host) DO UPDATE SET origin = excluded.origin, checked_at = excluded.checked_at`, strings.ToLower(host), origin, Now()); err != nil {
		return fmt.Errorf("set picture host of %s: %w", host, err)
	}
	return nil
}

// PeerMedia is the picture origin recorded for a server and when it was
// checked; both are empty when nothing is known.
func (s *Store) PeerMedia(host string) (origin, checkedAt string, err error) {
	err = s.DB.QueryRow(`SELECT origin, checked_at FROM federation_media WHERE host = ?`, strings.ToLower(host)).Scan(&origin, &checkedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("picture host of %s: %w", host, err)
	}
	return origin, checkedAt, nil
}

// ApprovedMediaOrigins lists the picture origins of the allow-listed servers.
func (s *Store) ApprovedMediaOrigins() ([]string, error) {
	rows, err := s.DB.Query(`SELECT DISTINCT m.origin FROM federation_media m JOIN federation_peers p ON p.host = m.host
	  WHERE p.share = 1 AND p.blocked = 0 ORDER BY m.origin`)
	if err != nil {
		return nil, fmt.Errorf("approved picture hosts: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

const peerNameKey = "peer_name:"

func (s *Store) SetPeerName(host, name string) error {
	if err := s.KVSet(peerNameKey+strings.ToLower(host), name); err != nil {
		return fmt.Errorf("set name of %s: %w", host, err)
	}
	return nil
}

func (s *Store) PeerName(host string) string { return s.KVGet(peerNameKey + strings.ToLower(host)) }

func (s *Store) PeerHosts() ([]string, error) {
	rows, err := s.DB.Query(`SELECT host FROM federation_peers WHERE blocked = 0 ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("list peer hosts: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

const peerAvatarKey = "peer_avatar:"

func (s *Store) SetPeerAvatar(host, file, source string) error {
	if err := s.KVSet(peerAvatarKey+strings.ToLower(host), file+"|"+source); err != nil {
		return fmt.Errorf("set avatar of %s: %w", host, err)
	}
	return nil
}

func (s *Store) PeerAvatar(host string) (file, source string) {
	file, source, _ = strings.Cut(s.KVGet(peerAvatarKey+strings.ToLower(host)), "|")
	return file, source
}

func (s *Store) ClearPeerAvatar(host string) error {
	if err := s.KVDelete(peerAvatarKey + strings.ToLower(host)); err != nil {
		return fmt.Errorf("clear avatar of %s: %w", host, err)
	}
	return nil
}

func (s *Store) PeerAvatarInUse(file string) (bool, error) {
	var n int
	err := s.DB.QueryRow(`SELECT COUNT(*) FROM sync_state WHERE key LIKE ? AND value LIKE ?`, peerAvatarKey+"%", file+"|%").Scan(&n)
	if err != nil {
		return true, fmt.Errorf("check avatar %s in use: %w", file, err)
	}
	return n > 0, nil
}
