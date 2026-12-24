package dial

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// maxValet is the longest recording of a valet page.
const maxValet = 60 * time.Second

// valetPage is app.page with "valet": the caller records the page and
// hangs up or presses "#". Then D-PBX pages the recording. The phones
// hear no hold noise and no feedback, and the caller does not wait for
// the phones.
//
//   - intro: the sound before the recording on the phones; nil for
//     none.
func (a *App) valetPage(ctx context.Context, call module.Call, targets []string, ring time.Duration, intro tone.Source) error {
	if err := call.Answer(ctx); err != nil {
		return err
	}
	ep := call.Media()
	if c := ep.Format().Codec; c != media.CodecPCMU && c != media.CodecPCMA {
		return call.Hangup(ctx, 65) // bearer capability not implemented
	}
	p := tone.NewPlayer(ep)
	if err := p.Play(ctx, tone.Beep.Source(), 0); err != nil {
		return nil
	}
	rec := recordPage(ctx, ep, maxValet)
	if len(rec) < int(ep.Format().Samples()) {
		return call.Hangup(ctx, 16) // nothing to send
	}
	caller := call.Caller()
	a.log.Info("app.page: valet page", "user", caller.User, "seconds", len(rec)/8000)
	src := tone.Samples(rec)
	if intro != nil {
		src = tone.Concat(intro, src)
	}
	a.running.Go(func() { a.broadcast(a.pageCtx, targets, ring, caller, src) })
	if ctx.Err() == nil {
		p.Play(ctx, tone.Concat(tone.Beep.Source(), tone.Silence(100*time.Millisecond), tone.Beep.Source()), 0)
		return call.Hangup(ctx, 16)
	}
	return nil
}

// recordPage records the audio of the caller until the caller presses
// "#" or hangs up, or until max.
func recordPage(ctx context.Context, ep media.Endpoint, max time.Duration) []int16 {
	rctx, cancel := context.WithTimeout(ctx, max)
	defer cancel()
	law := ep.Format().Codec
	var rec []int16
	for {
		f, err := ep.ReadFrame(rctx)
		if err != nil {
			return rec
		}
		switch {
		case f.Event:
			e, err := media.ParseEvent(f.Payload)
			if err == nil && e.Digit() == '#' {
				f.Release()
				return rec
			}
		case !f.CN:
			rec = g711.DecodeTo(rec, f.Payload, law)
		}
		f.Release()
	}
}

// ScheduledPage is a page that D-PBX sends at a time of day, for
// example a bell at the start of a shift.
type ScheduledPage struct {
	// Name is the name in the log.
	Name string `json:"name"`
	// At is the time of day, "HH:MM", in the time zone of D-PBX.
	At string `json:"at"`
	// Days are the days of the week, for example ["mon", "fri"]; empty
	// for each day.
	Days []string `json:"days"`
	// Targets are the phones, joined with "&", for example
	// "sip:201&sip:202".
	Targets string `json:"targets"`
	// Sound is a WAV file to play.
	Sound string `json:"sound"`
	// Say is a text to say after Sound.
	Say string `json:"say"`

	hour, min int
	days      []time.Weekday // empty for each day
}

// The short names of the days.
var dayNames = map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday,
	"wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday}

// check reads the time and the days of a scheduled page.
func (sp *ScheduledPage) check() error {
	if _, err := fmt.Sscanf(sp.At, "%d:%d", &sp.hour, &sp.min); err != nil || sp.hour > 23 || sp.min > 59 || sp.hour < 0 || sp.min < 0 {
		return fmt.Errorf("page %q: at %q is not HH:MM", sp.Name, sp.At)
	}
	for _, d := range sp.Days {
		wd, ok := dayNames[strings.ToLower(d)]
		if !ok {
			return fmt.Errorf("page %q: %q is not a day (sun, mon, ...)", sp.Name, d)
		}
		sp.days = append(sp.days, wd)
	}
	if !strings.Contains(sp.Targets, ":") {
		return fmt.Errorf("page %q: no targets", sp.Name)
	}
	if sp.Sound == "" && sp.Say == "" {
		return fmt.Errorf("page %q: needs sound or say", sp.Name)
	}
	return nil
}

// next returns the first time of the page after t.
func (sp *ScheduledPage) next(t time.Time) time.Time {
	for i := range 8 {
		d := time.Date(t.Year(), t.Month(), t.Day()+i, sp.hour, sp.min, 0, 0, t.Location())
		if d.After(t) && (len(sp.days) == 0 || slices.Contains(sp.days, d.Weekday())) {
			return d
		}
	}
	return time.Time{} // not reached: check needs a valid day
}

// pageCaller is the caller of the scheduled pages, for the policy and
// the call records.
var pageCaller = guard.Caller{Authenticated: true, User: "page"}

// provisionPages checks the scheduled pages and starts their
// scheduler. The context of the scheduler also runs the valet pages.
func (a *App) provisionPages() error {
	for i := range a.cfg.Pages {
		if err := a.cfg.Pages[i].check(); err != nil {
			return fmt.Errorf("app.page: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.pageCtx, a.stopPages = ctx, cancel
	if len(a.cfg.Pages) > 0 {
		a.running.Go(func() { a.schedulePages(ctx, time.Now) })
	}
	return nil
}

// schedulePages sends each scheduled page at its time, until ctx ends.
//
//   - now: the clock.
func (a *App) schedulePages(ctx context.Context, now func() time.Time) {
	for {
		t := now()
		var at time.Time
		for i := range a.cfg.Pages {
			if n := a.cfg.Pages[i].next(t); at.IsZero() || n.Before(at) {
				at = n
			}
		}
		timer := time.NewTimer(at.Sub(t))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		for i := range a.cfg.Pages {
			if sp := &a.cfg.Pages[i]; sp.next(at.Add(-time.Second)).Equal(at) {
				a.running.Go(func() { a.sendScheduled(ctx, sp) })
			}
		}
	}
}

// sendScheduled sends one scheduled page.
func (a *App) sendScheduled(ctx context.Context, sp *ScheduledPage) {
	src, err := a.intro(ctx, sp.Sound, sp.Say)
	if err != nil {
		a.log.Warn("app.page: scheduled page", "page", sp.Name, "err", err)
		return
	}
	if !a.broadcast(ctx, strings.Split(sp.Targets, "&"), pageRing, pageCaller, src) && !errors.Is(ctx.Err(), context.Canceled) {
		a.log.Warn("app.page: no phone answered the scheduled page", "page", sp.Name)
		return
	}
	a.log.Info("app.page: scheduled page sent", "page", sp.Name)
}
