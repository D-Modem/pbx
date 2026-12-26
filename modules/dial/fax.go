package dial

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// FaxConfig hands a caller that is a fax machine to a fax context,
// when a person answered the call.
type FaxConfig struct {
	// Context is the dialplan context of a fax caller. The call goes to
	// it with the dialled number. Empty: no fax detection.
	Context string `json:"context"`
	// Listen is the seconds after the answer in which a calling tone
	// (CNG) of the caller is a fax; default 30.
	Listen int `json:"listen"`
	// Mode is when the call goes to the fax context: "hangup" (the
	// default) when the person hangs up, or "now" at the tone, after a
	// short beep for the person.
	Mode string `json:"mode"`
}

// The modes of FaxConfig.
const (
	FaxOnHangup = "hangup"
	FaxNow      = "now"
)

// defaultFaxListen is the default of FaxConfig.Listen.
const defaultFaxListen = 30

// check sets the defaults and checks the mode.
func (c *FaxConfig) check() error {
	if c.Context == "" {
		return nil
	}
	if c.Listen <= 0 {
		c.Listen = defaultFaxListen
	}
	switch c.Mode {
	case "":
		c.Mode = FaxOnHangup
	case FaxOnHangup, FaxNow:
	default:
		return fmt.Errorf(`fax: mode %q is not "hangup" or "now"`, c.Mode)
	}
	return nil
}

// faxWatch finds a fax caller in a bridge. The incoming call is side 0.
type faxWatch struct {
	mu    sync.Mutex
	w     *tone.FaxWatcher // only the reader of side 0 uses it
	heard atomic.Bool      // the caller is a fax machine
	now   chan struct{}    // closed at the tone in mode "now"; nil in mode "hangup"
}

// newFaxWatch returns the watch of a bridge, or nil when the
// configuration has no fax context.
func newFaxWatch(cfg FaxConfig) *faxWatch {
	if cfg.Context == "" {
		return nil
	}
	f := &faxWatch{w: tone.NewFaxWatcher(time.Duration(cfg.Listen) * time.Second)}
	if cfg.Mode == FaxNow {
		f.now = make(chan struct{})
	}
	return f
}

// found records a fax caller once.
func (f *faxWatch) found() {
	if f.heard.CompareAndSwap(false, true) && f.now != nil {
		close(f.now)
	}
}

// nowChan returns the channel that closes at the tone in mode "now";
// nil, which never closes, for no watch or mode "hangup".
func (f *faxWatch) nowChan() <-chan struct{} {
	if f == nil {
		return nil
	}
	return f.now
}

// isFax tells if the caller is a fax machine.
func (f *faxWatch) isFax() bool { return f != nil && f.heard.Load() }

// tap returns ep with each frame that it reads going to the watcher
// first. It returns ep for no watch.
func (f *faxWatch) tap(ep media.Endpoint) media.Endpoint {
	if f == nil {
		return ep
	}
	return &faxTap{Endpoint: ep, f: f}
}

// faxTap is an endpoint whose frames go to a fax watch.
type faxTap struct {
	media.Endpoint
	f *faxWatch
}

// ReadFrame reads a frame and gives it to the watcher.
func (t *faxTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	fr, err := t.Endpoint.ReadFrame(ctx)
	if err == nil && !fr.CN && !fr.Event {
		t.f.mu.Lock()
		hit := t.f.w.Feed(fr.Format.Codec, fr.Payload)
		t.f.mu.Unlock()
		if hit {
			t.f.found()
		}
	}
	return fr, err
}

// toFax returns the Goto of a fax caller: the fax context, with the
// dialled number.
//
//   - ctx: the context of the incoming call.
func (a *App) toFax(ctx context.Context) error {
	dest := module.Dialled(ctx)
	a.log.Info("dial: the caller is a fax machine", "number", dest, "context", a.cfg.Fax.Context)
	return &module.Goto{Context: a.cfg.Fax.Context, Exten: dest}
}

// sideUp tells if the far end of a side has not hung up, as far as the
// side knows.
func sideUp(sd *side) bool {
	if sd == nil || sd.ended == nil {
		return sd != nil
	}
	select {
	case <-sd.ended:
		return false
	default:
		return true
	}
}

// beepPerson plays a short beep to the person (side 1) before the call
// goes to the fax context, so that the person knows why it ended.
//
//   - ctx: the context of the media.
func (s *session) beepPerson(ctx context.Context) { s.beep(ctx, 1) }

// beepCaller plays a beep of one second to the incoming call, for the
// warning of the talk limit.
func (s *session) beepCaller(ctx context.Context) { s.beep(ctx, 0) }

// beep plays a beep of one second to one side.
//
//   - i: the side: 0 for the incoming call, 1 for the other side.
func (s *session) beep(ctx context.Context, i int) {
	bctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tone.NewPlayer(s.sides[i].leg.Media()).Play(bctx, tone.Beep.Source(), 0)
}
