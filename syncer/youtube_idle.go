package syncer

import (
	"time"

	"tvt/youtube"
)

const (
	youtubeIdleMin     = 5 * time.Minute
	youtubeIdleMax     = 30 * time.Minute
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

func (s *Syncer) ytUnchanged(source string, feed *youtube.Feed) bool {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	d, ok := s.ytDone[source]
	return ok && d.feed == feed && s.now().Sub(d.at) < youtubeFullRefresh
}

func (s *Syncer) ytPollDue(showID int64) bool {
	s.ytMu.Lock()
	defer s.ytMu.Unlock()
	if r, ok := s.ytRetry[showID]; ok && s.now().Before(r.until) {
		return false
	}
	st, ok := s.ytIdle[showID]
	return !ok || !s.now().Before(st.next)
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
