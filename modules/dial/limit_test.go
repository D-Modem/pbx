package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// TestCallLimit checks the option "limit=": two calls to one number
// ring, the third gets cause 21, another number still rings, and an
// unknown limit refuses the call.
func TestCallLimit(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: map[string]behaviour{"sip:5550100@pstn": fails(17), "sip:5550101@pstn": fails(17)}}
	sw.AddChannel(ch)
	cfg := `{"call_limits": {"twice": {"calls": 2, "minutes": 60}}}`
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(cfg), v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	for i, tc := range []struct {
		target, limit string
		cause         int
	}{
		{"sip:5550100@pstn", "limit=twice", causeBusy},
		{"sip:5550100@pstn", "limit=twice", causeBusy},
		{"sip:5550100@pstn", "limit=twice", causeRejected},
		{"sip:5550101@pstn", "limit=twice", causeBusy},
		{"sip:5550100@pstn", "nomoh", causeBusy},
		{"sip:5550101@pstn", "limit=none", causeRejected},
	} {
		call := newCall()
		a.Run(context.Background(), call, []string{tc.target, tc.limit})
		if call.Cause != tc.cause {
			t.Errorf("call %d (%s %s): cause %d, want %d", i, tc.target, tc.limit, call.Cause, tc.cause)
		}
	}
	bad := `{"call_limits": {"x": {"calls": 0, "minutes": 60}}}`
	if _, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(bad), v) })); err == nil {
		t.Fatal("no error for a limit with 0 calls")
	}
}
