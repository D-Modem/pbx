package dial

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
)

// AnnounceConfig makes a queue tell each waiting caller the place in
// the queue and the expected wait, at an interval.
type AnnounceConfig struct {
	// Every is the seconds of music between two announcements. It is
	// necessary.
	Every int `json:"every"`
	// First is the seconds of music before the first announcement;
	// default Every.
	First int `json:"first"`
	// Say selects the parts of the announcement: "position", "wait".
	// The default is both.
	Say []string `json:"say"`
}

// The texts of the queue announcements.
const (
	announceNext     = "You are the next caller."
	announcePosition = "You are caller number %d in the queue."
	announceShort    = "The expected wait is one minute or less."
	announceMinutes  = "The expected wait is about %d minutes."
)

// talkWeight is the weight of the newest call in the average talk
// time: avg = avg + (new - avg) / talkWeight.
const talkWeight = 4

// validate checks the announcement configuration and sets the
// defaults.
func (c *AnnounceConfig) validate() error {
	if c.Every <= 0 {
		return errors.New("announce: \"every\" must be more than 0")
	}
	if c.First < 0 {
		return errors.New("announce: a negative number")
	}
	if c.First == 0 {
		c.First = c.Every
	}
	if len(c.Say) == 0 {
		c.Say = []string{"position", "wait"}
	}
	for _, s := range c.Say {
		if s != "position" && s != "wait" {
			return fmt.Errorf("announce: unknown part %q", s)
		}
	}
	return nil
}

// holdQueue plays music to a waiting caller until ctx ends. With
// announcements, the music stops at each interval, and the caller
// hears the place in the queue and the expected wait.
func (a *App) holdQueue(ctx context.Context, call module.Call, q *queue, w *waiter, opts options) {
	an := q.cfg.Announce
	if an == nil {
		a.hold(ctx, call, opts)
		return
	}
	gap := time.Duration(an.First) * time.Second
	for {
		mctx, cancel := context.WithTimeout(ctx, gap)
		a.hold(mctx, call, opts)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if text := q.announcement(w); text != "" {
			a.say(ctx, call, text)
		}
		gap = time.Duration(an.Every) * time.Second
	}
}

// announcement returns the text that tells a caller its place and the
// expected wait. It returns "" if the caller is not in the queue.
//
// The expected wait is the average talk time of the queue, multiplied
// by the place, and divided by the number of members. A queue with no
// finished call yet has no expected wait.
func (q *queue) announcement(w *waiter) string {
	q.mu.Lock()
	pos := slices.Index(q.waiting, w) + 1
	members, talk := len(q.members), q.avgTalk
	q.mu.Unlock()
	if pos == 0 {
		return ""
	}
	var text string
	say := q.cfg.Announce.Say
	if slices.Contains(say, "position") {
		if pos == 1 {
			text = announceNext
		} else {
			text = fmt.Sprintf(announcePosition, pos)
		}
	}
	if slices.Contains(say, "wait") && talk > 0 && members > 0 {
		est := talk * time.Duration(pos) / time.Duration(members)
		wait := announceShort
		if m := int(math.Ceil(est.Minutes())); m > 1 {
			wait = fmt.Sprintf(announceMinutes, m)
		}
		text = strings.TrimSpace(text + " " + wait)
	}
	return text
}

// recordTalk adds the talk time of a finished queue call to the
// average. The caller holds q.mu.
func (q *queue) recordTalk(d time.Duration) {
	if q.avgTalk == 0 {
		q.avgTalk = d
		return
	}
	q.avgTalk += (d - q.avgTalk) / talkWeight
}
