package syncer

import (
	"time"

	"tvt/youtube"
)

const (
	youtubeIdleMin     = 5 * time.Minute
	youtubeIdleMax     = 15 * time.Minute // YouTube caches a feed for 15 minutes
	youtubePollSlack   = 30 * time.Second
	youtubeFullRefresh = 6 * time.Hour
)

type ytDoneFeed struct {
	feed *youtube.Feed
	at   time.Time
}

type ytIdleState struct {
	next  time.Time
	delay time.Duration
}

func (s *Syncer) ytMarkDone(source string, feed *youtube.Feed) {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	if s.ytDone == nil || len(s.ytDone) >= youtubeFeedCache {
		s.ytDone = map[string]ytDoneFeed{}
	}
	s.ytDone[source] = ytDoneFeed{feed: feed, at: s.now()}
}

// ytUnchanged reports whether every video of feed was already handled. It
// compares ids because YouTube sends no ETag or Last-Modified with a feed, so
// each poll parses a new Feed even when nothing changed.
func (s *Syncer) ytUnchanged(source string, feed *youtube.Feed) bool {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	d, ok := s.ytDone[source]
	if !ok || s.now().Sub(d.at) >= youtubeFullRefresh {
		return false
	}
	done := make(map[string]bool, len(d.feed.Videos))
	for _, v := range d.feed.Videos {
		done[v.ID] = true
	}
	for _, v := range feed.Videos {
		if !done[v.ID] {
			return false
		}
	}
	return true
}

// ytPollDue allows youtubePollSlack so a wait that ends moments after a poll
// starts does not cost the show a whole extra poll interval.
func (s *Syncer) ytPollDue(showID int64) bool {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	now := s.now().Add(youtubePollSlack)
	if r, ok := s.ytRetry[showID]; ok && now.Before(r.until) {
		return false
	}
	st, ok := s.ytIdle[showID]
	return !ok || !now.Before(st.next)
}

func (s *Syncer) ytPollResult(showID int64, changed bool) {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	delete(s.ytRetry, showID)
	if changed {
		delete(s.ytIdle, showID)
		return
	}
	if s.ytIdle == nil {
		s.ytIdle = map[int64]*ytIdleState{}
	}
	st := s.ytIdle[showID]
	if st == nil {
		st = &ytIdleState{}
		s.ytIdle[showID] = st
	}
	switch {
	case st.delay == 0:
		st.delay = youtubeIdleMin
	case st.delay < youtubeIdleMax:
		st.delay *= 2
		if st.delay > youtubeIdleMax {
			st.delay = youtubeIdleMax
		}
	}
	st.next = s.now().Add(st.delay)
}
