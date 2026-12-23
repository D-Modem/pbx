package features

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/features"
	"github.com/D-Modem/pbx/service/guard"
)

// sink is an endpoint that drops the frames that an app plays.
type sink struct{}

func (sink) Format() media.Format                                { return media.G711u20 }
func (sink) ReadFrame(ctx context.Context) (*media.Frame, error) { <-ctx.Done(); return nil, ctx.Err() }
func (sink) WriteFrame(_ context.Context, f *media.Frame) error  { f.Release(); return nil }

// testCall is a call that plays into a sink.
type testCall struct{ moduletest.Call }

func (*testCall) Media() media.Endpoint { return sink{} }

// load loads an app with a core switch and memory user settings.
func load(t *testing.T, id string) (module.App, *core.Switch, *features.Memory) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	f := new(features.Memory)
	sw.SetFeatures(f)
	m, err := module.Load(id, sw.Host(id, nil))
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App), sw, f
}

// TestFeatures checks the actions of app.features and that a caller
// must log in. The confirmations play at once.
func TestFeatures(t *testing.T) {
	played := 0
	orig := play
	play = func(_ context.Context, _ media.Endpoint, src tone.Source) error {
		played++
		buf := make([]int16, 160)
		for src.Read(buf) > 0 {
		}
		return nil
	}
	defer func() { play = orig }()
	app, _, f := load(t, "app.features")
	ctx := context.Background()
	user := &guard.Caller{Authenticated: true, User: "201"}
	steps := []struct {
		args []string
		want module.UserFeatures
	}{
		{[]string{"dnd"}, module.UserFeatures{DND: true}},
		{[]string{"dnd"}, module.UserFeatures{}},
		{[]string{"dnd-on"}, module.UserFeatures{DND: true}},
		{[]string{"forward", "15551230000"}, module.UserFeatures{DND: true, ForwardAll: "15551230000"}},
		{[]string{"forward-busy", "202"}, module.UserFeatures{DND: true, ForwardAll: "15551230000", ForwardBusy: "202"}},
		{[]string{"forward", ""}, module.UserFeatures{DND: true, ForwardBusy: "202"}},
		{[]string{"forward-noanswer", "203"}, module.UserFeatures{DND: true, ForwardBusy: "202", ForwardNoAnswer: "203"}},
		{[]string{"forward-off"}, module.UserFeatures{DND: true}},
		{[]string{"dnd-off"}, module.UserFeatures{}},
	}
	for _, s := range steps {
		call := &testCall{moduletest.Call{From: user}}
		if err := app.Run(ctx, call, s.args); err != nil {
			t.Fatalf("%v: %v", s.args, err)
		}
		if !call.Answered {
			t.Fatalf("%v: no confirmation", s.args)
		}
		if got, _ := f.UserFeatures(ctx, "201"); got != s.want {
			t.Fatalf("%v: %+v; want %+v", s.args, got, s.want)
		}
	}
	if played != len(steps) {
		t.Fatalf("%d confirmations for %d changes", played, len(steps))
	}
	anon := &testCall{moduletest.Call{From: &guard.Caller{User: "201"}}}
	if err := app.Run(ctx, anon, []string{"dnd-on"}); err != nil || anon.Cause != causeNotAllowed {
		t.Fatalf("a caller that did not log in: cause %d, %v", anon.Cause, err)
	}
	if got, _ := f.UserFeatures(ctx, "201"); got.DND {
		t.Fatal("a caller that did not log in changed a setting")
	}
	if err := app.Run(ctx, &testCall{moduletest.Call{From: user}}, []string{"bad"}); err == nil {
		t.Fatal("no error for an unknown action")
	}
}

// TestPickupApp checks app.pickup with no ringing call, a pick that the
// ringing call uses, and a pick that comes too late.
func TestPickupApp(t *testing.T) {
	app, sw, _ := load(t, "app.pickup")
	ctx := context.Background()
	call := new(testCall)
	if err := app.Run(ctx, call, nil); err != nil || call.Cause != causeNothing {
		t.Fatalf("nothing rings: cause %d, %v", call.Cause, err)
	}

	for _, release := range []error{nil, module.ErrNotPicked} {
		picks, done := sw.Ringing("201")
		call := new(testCall)
		result := make(chan error, 1)
		go func() { result <- app.Run(ctx, call, []string{"201"}) }()
		var h module.Handoff
		select {
		case h = <-picks:
		case <-time.After(2 * time.Second):
			t.Fatal("no pick")
		}
		if h.Call != module.Call(call) {
			t.Fatal("the pick is not the call")
		}
		h.Release(release)
		done()
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if want := map[error]int{nil: 0, module.ErrNotPicked: causeNothing}[release]; call.Cause != want {
			t.Fatalf("release %v: cause %d; want %d", release, call.Cause, want)
		}
	}
}
