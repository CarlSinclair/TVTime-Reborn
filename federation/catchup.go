package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"tvt/logger"
	"tvt/store"
)

const (
	catchUpPath  = "/federation/catchup"
	catchUpBatch = 25
	// catchUpPages bounds the work done for one server in one round; the rest
	// continues from the saved position in the next round.
	catchUpPages = 40
)

type catchUpRequest struct {
	After int64 `json:"after"`
	// Nonce keeps two otherwise identical requests from looking like a replay.
	Nonce string `json:"nonce"`
}

type catchUpItem struct {
	From    Person      `json:"from"`
	Comment *CommentMsg `json:"comment"`
}

type catchUpResponse struct {
	Items []catchUpItem `json:"items"`
	Next  int64         `json:"next"`
	More  bool          `json:"more"`
}

// CatchUp lists the comments shown here right now, page by page, for an
// allow-listed server that may have lost its copies. Deleted, hidden and
// withdrawn comments are never listed. While messages for that server are still
// queued it is asked to come back later, so that those arrive first, in order,
// and with their notifications.
func (s *Service) CatchUp(w http.ResponseWriter, r *http.Request) {
	host, body, ok := s.verify(w, r)
	if !ok {
		return
	}
	shared, err := s.Store.PeerShares(host)
	if err != nil {
		logger.Error("FEDERATION catch-up from %s: %v", host, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !shared {
		http.Error(w, "not allow-listed", http.StatusForbidden)
		return
	}
	var req catchUpRequest
	if err := json.Unmarshal(body, &req); err != nil || req.After < 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	waiting, err := s.Store.ReleaseOutbox(host)
	if err != nil {
		logger.Error("FEDERATION catch-up from %s: %v", host, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if waiting {
		http.Error(w, "messages are still queued, try again later", http.StatusServiceUnavailable)
		return
	}
	ids, err := s.Store.SharedCommentIDs(req.After, catchUpBatch)
	if err != nil {
		logger.Error("FEDERATION catch-up from %s: %v", host, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	out := catchUpResponse{Items: []catchUpItem{}, Next: req.After, More: len(ids) == catchUpBatch}
	for _, id := range ids {
		out.Next = id
		c, err := s.Store.OpenEpisodeComment(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			logger.Error("FEDERATION catch-up from %s: %v", host, err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		u, err := s.Store.UserByID(c.UserID)
		if err != nil {
			logger.Error("FEDERATION catch-up from %s: author of comment=%d: %v", host, id, err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		m := CommentMessage(c, s.ImageURL)
		out.Items = append(out.Items, catchUpItem{From: person(u), Comment: &m})
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(out); err != nil {
		logger.Warn("FEDERATION catch-up reply to %s: %v", host, err)
	}
}

// markAllForCatchUp is called on start: this server may have been away for
// longer than others keep messages for it.
func (s *Service) markAllForCatchUp() {
	hosts, err := s.Store.SharePeers()
	if err != nil {
		logger.Error("FEDERATION catch-up on start: %v", err)
		return
	}
	for _, h := range hosts {
		if s.Store.CatchUpCursor(h) != "" {
			continue
		}
		if err := s.Store.SetCatchUp(h, 0); err != nil {
			logger.Error("FEDERATION catch-up on start: %v", err)
		}
	}
}

// PurgeExpired deletes every copy whose lease ran out, always, and notes which
// servers they came from so that what is still public there can be fetched again.
func (s *Service) PurgeExpired() {
	hosts, err := s.Store.LapsedCommentHosts()
	if err != nil {
		logger.Error("FEDERATION %v", err)
	}
	for _, h := range hosts {
		if err := s.Store.SetCatchUp(h, 0); err != nil {
			logger.Error("FEDERATION %v", err)
		}
	}
	if err := s.Store.PurgeExpiredRemote(); err != nil {
		logger.Error("FEDERATION %v", err)
	}
}

// CatchUpPeers fetches the still open comments of every server marked for it.
// A server that cannot be reached stays marked and is asked again next round.
func (s *Service) CatchUpPeers(ctx context.Context) {
	hosts, err := s.Store.SharePeers()
	if err != nil {
		logger.Error("FEDERATION catch-up: %v", err)
		return
	}
	for _, h := range hosts {
		if ctx.Err() != nil {
			return
		}
		v := s.Store.CatchUpCursor(h)
		if v == "" {
			continue
		}
		after, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			logger.Error("FEDERATION catch-up with %s: bad saved position %q, starting over", h, v)
			after = 0
		}
		if err := s.catchUpWith(ctx, h, after); err != nil {
			logger.Warn("FEDERATION catch-up with %s postponed: %v", h, err)
		}
	}
}

func (s *Service) catchUpWith(ctx context.Context, host string, after int64) error {
	kept := 0
	for page := 0; page < catchUpPages; page++ {
		resp, supported, err := s.catchUpPage(ctx, host, after)
		if err != nil {
			return err
		}
		if !supported {
			logger.Info("FEDERATION %s offers no catch-up", host)
			return s.Store.ClearCatchUp(host)
		}
		for _, it := range resp.Items {
			if it.Comment == nil || !nameRe.MatchString(it.From.Username) {
				logger.Warn("FEDERATION catch-up with %s: skipped an invalid comment", host)
				continue
			}
			err := s.keepComment(ctx, host, message{From: it.From, Comment: it.Comment}, false)
			if errors.Is(err, errBadMessage) {
				logger.Warn("FEDERATION catch-up with %s: skipped invalid comment %q", host, clip(it.Comment.Ref, 64))
				continue
			}
			if err != nil {
				return err
			}
			kept++
		}
		if !resp.More {
			logger.Info("FEDERATION caught up with %s: %d comments confirmed", host, kept)
			return s.Store.ClearCatchUp(host)
		}
		if resp.Next <= after {
			if err := s.Store.ClearCatchUp(host); err != nil {
				return err
			}
			return errors.New("the reply does not advance, giving up")
		}
		after = resp.Next
		if err := s.Store.SetCatchUp(host, after); err != nil {
			return err
		}
	}
	return nil
}

// catchUpPage asks for one page. supported is false when the other server runs
// a version without catch-up or does not share with this one.
func (s *Service) catchUpPage(ctx context.Context, host string, after int64) (resp catchUpResponse, supported bool, err error) {
	payload, err := json.Marshal(catchUpRequest{After: after, Nonce: newID()})
	if err != nil {
		return resp, false, fmt.Errorf("encode catch-up: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	code, reply, err := s.call(cctx, host, catchUpPath, payload)
	if err != nil {
		return resp, false, err
	}
	switch code {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusForbidden:
		return resp, false, nil
	default:
		return resp, false, fmt.Errorf("status %d", code)
	}
	if err := json.Unmarshal(reply, &resp); err != nil {
		return resp, false, fmt.Errorf("bad reply: %w", err)
	}
	return resp, true, nil
}
