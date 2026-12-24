package voicemail

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/guard"
)

// Notify is the "notify" object of a box: D-PBX calls a phone, for
// example a mobile phone, when the box gets a new message.
type Notify struct {
	// Target is what D-PBX dials, for example "sip:+15551234567@pstn".
	Target string `json:"target"`
	// Context is the dialplan context of the answered call. Its route
	// for the box number must open the box, for example app.vmmain
	// with "notify". Default "vmnotify".
	Context string `json:"context,omitempty"`
	// Delay is the seconds from the message to the first call, so that
	// some messages give one call. Default 0.
	Delay int `json:"delay,omitempty"`
	// Tries is how many times D-PBX calls when the phone does not
	// answer. Default 3.
	Tries int `json:"tries,omitempty"`
	// Retry is the minutes between two tries. Default 10.
	Retry int `json:"retry,omitempty"`
	// Ring is the seconds that the phone rings for one try. Default 45.
	Ring int `json:"ring,omitempty"`
}

// NotifyCaller is the user of the notify calls, for the call records
// and the toll fraud policy.
const NotifyCaller = "vmnotify"

// Originator dials a target and, when it answers, routes the leg to a
// number of the dialplan (core.Switch.Originate). The channel gets the
// result of the route.
type Originator func(target, dest string, caller guard.Caller, ring time.Duration) (string, <-chan error, error)

// defaults sets the default values and checks a notify setting.
//
//   - box: the box, for the error text.
func (n *Notify) defaults(box string) error {
	if !strings.Contains(n.Target, ":") {
		return fmt.Errorf("voicemail: box %q: notify needs a target, for example \"sip:+15551234567@pstn\"", box)
	}
	if n.Delay < 0 || n.Tries < 0 || n.Retry < 0 || n.Ring < 0 {
		return fmt.Errorf("voicemail: box %q: notify has a negative number", box)
	}
	n.Context = cmp.Or(n.Context, "vmnotify")
	n.Tries = cmp.Or(n.Tries, 3)
	n.Retry = cmp.Or(n.Retry, 10)
	n.Ring = cmp.Or(n.Ring, 45)
	return nil
}

// notifier makes the notify calls of the boxes. One box has at most
// one series of calls at a time: a message that comes during a series
// gives no new series.
type notifier struct {
	dial  Originator
	retry time.Duration // the unit of Notify.Retry; tests make it short
	delay time.Duration // the unit of Notify.Delay; tests make it short

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	pending map[string]bool // the boxes that have a series now
}

// SetOriginator turns on the notify calls of the boxes that have
// "notify". Call it once, before the first Save. Close stops the calls.
//
//   - dial: places the calls; nil for no notify calls.
func (s *Spool) SetOriginator(dial Originator) {
	if dial == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.notify = &notifier{dial: dial, retry: time.Minute, delay: time.Second,
		ctx: ctx, cancel: cancel, pending: map[string]bool{}}
}

// Close stops the notify calls and waits for the calls that ring now.
func (s *Spool) Close() error {
	if n := s.notify; n != nil {
		n.cancel()
		n.wg.Wait()
	}
	return nil
}

// startNotify starts the notify calls of a box after a new message,
// unless a series runs for the box now.
func (s *Spool) startNotify(box string) {
	n, cfg := s.notify, s.cfg.Boxes[box].Notify
	if n == nil || cfg == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pending[box] || n.ctx.Err() != nil {
		return
	}
	n.pending[box] = true
	n.wg.Go(func() {
		defer func() {
			n.mu.Lock()
			delete(n.pending, box)
			n.mu.Unlock()
		}()
		s.notifyCalls(box, *cfg)
	})
}

// notifyCalls makes one series of notify calls. It stops when the
// phone answers, when the box has no new messages (the user heard
// them from another phone), after the last try, or at Close.
func (s *Spool) notifyCalls(box string, cfg Notify) {
	n := s.notify
	caller := guard.Caller{User: NotifyCaller, Authenticated: true, Context: cfg.Context}
	wait := time.Duration(cfg.Delay) * n.delay
	for try := 1; try <= cfg.Tries; try++ {
		if !sleep(n.ctx, wait) {
			return
		}
		wait = time.Duration(cfg.Retry) * n.retry
		if newMsgs, _ := s.Counts(box); newMsgs == 0 {
			s.log.Info("voicemail: notify: no new messages", "box", box)
			return
		}
		_, done, err := n.dial(cfg.Target, box, caller, time.Duration(cfg.Ring)*time.Second)
		if err != nil {
			s.log.Info("voicemail: notify: no answer", "box", box, "target", cfg.Target, "try", try, "err", err)
			continue
		}
		s.log.Info("voicemail: notify: answered", "box", box, "target", cfg.Target)
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				s.log.Warn("voicemail: notify: route", "box", box, "err", err)
			}
		case <-n.ctx.Done():
		}
		return
	}
	s.log.Warn("voicemail: notify: the phone did not answer", "box", box, "target", cfg.Target)
}

// sleep waits for d, and tells false if ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
