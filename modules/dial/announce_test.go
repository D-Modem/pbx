package dial

import (
	"context"
	"sync"
	"testing"
	"time"
)

// textSpeaker records the texts that app.queue says.
type textSpeaker struct {
	mu    sync.Mutex
	texts []string
}

// Speak records the text and returns a short silence.
func (s *textSpeaker) Speak(_ context.Context, text string) ([]int16, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, text)
	return make([]int16, 160), nil
}

// said returns a copy of the recorded texts.
func (s *textSpeaker) said() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

// TestAnnounceConfig checks the defaults and the errors.
func TestAnnounceConfig(t *testing.T) {
	c := AnnounceConfig{Every: 30}
	if err := c.validate(); err != nil || c.First != 30 || len(c.Say) != 2 {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, bad := range []AnnounceConfig{{}, {Every: 10, First: -1}, {Every: 10, Say: []string{"time"}}} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

// TestAnnouncement checks the texts for each place, with and without
// an average talk time.
func TestAnnouncement(t *testing.T) {
	q := &queue{cfg: QueueConfig{Announce: &AnnounceConfig{Every: 30, Say: []string{"position", "wait"}}}, changed: make(chan struct{}), now: time.Now}
	q.add("sip:201", false)
	q.add("sip:202", false)
	w1, w2, w3 := &waiter{}, &waiter{}, &waiter{}
	q.waiting = []*waiter{w1, w2, w3}
	if got := q.announcement(w1); got != announceNext {
		t.Errorf("first, no talk time: %q", got)
	}
	q.recordTalk(2 * time.Minute)
	q.recordTalk(2 * time.Minute)
	for _, tc := range []struct {
		w    *waiter
		want string
	}{
		{w1, "You are the next caller. The expected wait is one minute or less."},
		{w3, "You are caller number 3 in the queue. The expected wait is about 3 minutes."},
		{&waiter{}, ""},
	} {
		if got := q.announcement(tc.w); got != tc.want {
			t.Errorf("announcement = %q, want %q", got, tc.want)
		}
	}
	q.cfg.Announce.Say = []string{"wait"}
	if got := q.announcement(w2); got != "The expected wait is about 2 minutes." {
		t.Errorf("wait only: %q", got)
	}
}

// TestRecordTalk checks the moving average of the talk time.
func TestRecordTalk(t *testing.T) {
	q := &queue{}
	q.recordTalk(100 * time.Second)
	q.recordTalk(20 * time.Second)
	if q.avgTalk != 80*time.Second {
		t.Errorf("average %v, want 80s", q.avgTalk)
	}
}

// TestQueueAnnounce checks that a waiting caller hears the place in the
// queue after the first interval, and again after each interval.
func TestQueueAnnounce(t *testing.T) {
	a, q, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"}, Announce: &AnnounceConfig{Every: 1}}, map[string]behaviour{
		"sip:201": answerAfter(time.Hour, newLeg("201")),
	})
	sp := &textSpeaker{}
	a.speaker = sp
	q.ringTime = time.Hour // the member rings for the whole test
	call := newCall()
	ctx, hangup := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"q", "nocn"}) }()
	waitAnswer(t, call)
	drainCall(call)
	time.Sleep(2500 * time.Millisecond)
	texts := sp.said()
	if len(texts) != 2 || texts[0] != announceNext {
		t.Errorf("said %q, want two announcements", texts)
	}
	hangup()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
}
