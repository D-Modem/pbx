package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// records keeps the call records of a test.
type records struct {
	mu   sync.Mutex
	list []module.CallRecord
}

// RecordCall keeps a record.
func (r *records) RecordCall(c module.CallRecord) {
	r.mu.Lock()
	r.list = append(r.list, c)
	r.mu.Unlock()
}

// cdrApp answers or hangs up, as its first argument says, and adds a
// peer to the notes.
type cdrApp struct{}

func (cdrApp) ModuleInfo() module.Info     { return module.Info{ID: "app.cdrtest"} }
func (cdrApp) Provision(module.Host) error { return nil }
func (cdrApp) Run(ctx context.Context, c module.Call, args []string) error {
	module.NotesFrom(ctx).SetPeer("sip:202")
	switch args[0] {
	case "answer":
		c.SetMode(media.ModeData)
		c.Answer(ctx)
		time.Sleep(10 * time.Millisecond)
		return c.Hangup(ctx, CauseNormal)
	case "busy":
		return c.Hangup(ctx, 17)
	case "goto":
		return &module.Goto{Exten: "busy"}
	}
	return nil // the caller hangs up
}

// registerCDRApp registers app.cdrtest once for all tests.
var registerCDRApp = sync.OnceFunc(func() {
	module.Register(module.Info{ID: "app.cdrtest", New: func() module.Module { return cdrApp{} }})
})

// TestCallRecords checks the record of an answered, a busy and an
// abandoned call, and of a call that jumps to a different route.
func TestCallRecords(t *testing.T) {
	registerCDRApp()
	d, err := NewDialplan(map[string]Target{
		"answer":  {App: "app.cdrtest", Args: []string{"answer"}},
		"busy":    {App: "app.cdrtest", Args: []string{"busy"}},
		"abandon": {App: "app.cdrtest", Args: []string{"abandon"}},
		"jump":    {App: "app.cdrtest", Args: []string{"goto"}},
	}, func(string) module.Host { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	r := &records{}
	d.SetRecorder(r)
	for _, dest := range []string{"answer", "busy", "abandon", "jump"} {
		c := &moduletest.Call{From: &guard.Caller{User: "201", Authenticated: true}}
		d.Route(context.Background(), c, dest)
	}
	want := []struct {
		disp  string
		cause int
		mode  string
	}{
		{module.DispAnswered, 16, "data"},
		{module.DispBusy, 17, "voice"},
		{module.DispNoAnswer, 16, "voice"},
		{module.DispBusy, 17, "voice"},
	}
	if len(r.list) != len(want) {
		t.Fatalf("%d records", len(r.list))
	}
	for i, w := range want {
		g := r.list[i]
		if g.Disposition != w.disp || g.Cause != w.cause || g.Mode != w.mode || g.Src != "201" || g.Peer != "sip:202" {
			t.Errorf("record %d: %+v", i, g)
		}
	}
	if a := r.list[0]; a.Answered.IsZero() || a.Billable() <= 0 || a.Duration() < a.Billable() {
		t.Errorf("answered times: %+v", a)
	}
	if j := r.list[3]; j.Dst != "jump" || j.App != "app.cdrtest" {
		t.Errorf("jump record: %+v", j)
	}
	d.SetRecorder(nil)
	d.Route(context.Background(), &moduletest.Call{}, "busy")
	if len(r.list) != len(want) {
		t.Error("a record after SetRecorder(nil)")
	}
}
