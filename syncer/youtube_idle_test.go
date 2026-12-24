package syncer

import (
	"testing"
	"time"

	"tvt/youtube"
)

func TestIdleBackoffGrowsAndResets(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Syncer{Now: func() time.Time { return now }}
	if !s.ytPollDue(1) {
		t.Fatal("a never polled show is due")
	}
	s.ytPollResult(1, false)
	if s.ytPollDue(1) {
		t.Fatal("an unchanged show must wait")
	}
	now = now.Add(youtubeIdleMin)
	if !s.ytPollDue(1) {
		t.Fatal("due again after the first idle step")
	}
	for i := 0; i < 6; i++ {
		s.ytPollResult(1, false)
		now = now.Add(youtubeIdleMax)
	}
	if got := s.ytIdle[1].delay; got != youtubeIdleMax {
		t.Fatalf("idle delay must cap at %s, got %s", youtubeIdleMax, got)
	}
	s.ytPollResult(1, true)
	if !s.ytPollDue(1) {
		t.Fatal("a changed feed resets the wait")
	}
}

func TestUnchangedSkipsOnlySameFeedWithinRefresh(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Syncer{Now: func() time.Time { return now }}
	f := &youtube.Feed{Videos: []youtube.Video{{ID: "a"}, {ID: "b"}}}
	if s.ytUnchanged("UC1", f) {
		t.Fatal("nothing processed yet")
	}
	s.ytMarkDone("UC1", f)
	if !s.ytUnchanged("UC1", f) {
		t.Fatal("same feed must be skipped")
	}
	if !s.ytUnchanged("UC1", &youtube.Feed{Videos: []youtube.Video{{ID: "a"}, {ID: "b"}}}) {
		t.Fatal("a freshly parsed feed with the same videos must be skipped")
	}
	if s.ytUnchanged("UC1", &youtube.Feed{Videos: []youtube.Video{{ID: "c"}, {ID: "a"}}}) {
		t.Fatal("a new video must be processed")
	}
	now = now.Add(youtubeFullRefresh + time.Minute)
	if s.ytUnchanged("UC1", f) {
		t.Fatal("a full pass is forced after the refresh interval")
	}
}
