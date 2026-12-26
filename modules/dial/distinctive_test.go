package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestRings checks the choice of the distinctive ring pattern: the
// route option first, then the exact caller number, then the longest
// prefix.
func TestRings(t *testing.T) {
	r, err := newRings(RingConfig{
		Patterns: map[string]string{"fax": "<urn:alert:service:fax>", "dr5": "<x>;info=custom"},
		Callers:  map[string]string{"+1555*": "dr2", "+15551*": "dr3", "+15551234567": "fax", "+44*": "dr5"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ option, caller, want string }{
		{"", "+15551234567", "<urn:alert:service:fax>"},
		{"", "+15551000000", defaultPatterns["dr3"]},
		{"", "+15559000000", defaultPatterns["dr2"]},
		{"", "+442071234567", "<x>;info=custom"},
		{"", "+16135550000", ""},
		{"dr1", "+15551234567", defaultPatterns["dr1"]},
		{"none-such", "+15551234567", ""},
	} {
		if got := r.alertInfo(c.option, c.caller); got != c.want {
			t.Errorf("alertInfo(%q, %q) = %q, want %q", c.option, c.caller, got, c.want)
		}
	}
	if !strings.Contains(defaultPatterns["dr4"], "info=Bellcore-dr4") {
		t.Errorf("dr4: %q", defaultPatterns["dr4"])
	}
	var none *rings
	if none.alertInfo("dr1", "x") != "" {
		t.Error("a nil rings gave a pattern")
	}
}

// TestRingsRefused checks that a caller with an unknown pattern and a
// pattern with a line break are refused.
func TestRingsRefused(t *testing.T) {
	if _, err := newRings(RingConfig{Callers: map[string]string{"+1*": "dr9"}}); err == nil {
		t.Error("unknown pattern accepted")
	}
	if _, err := newRings(RingConfig{Patterns: map[string]string{"x": "<a>\r\nX-Evil: 1"}}); err == nil {
		t.Error("line break accepted")
	}
}

// TestAlertOption checks the option "alert=name" of app.dial.
func TestAlertOption(t *testing.T) {
	o, rest := parseOptions([]string{"alert=dr2", "vm"}, 0)
	if o.alert != "dr2" || len(rest) != 0 {
		t.Errorf("alert %q, rest %v", o.alert, rest)
	}
}

// TestDialAlert checks that app.dial gives the phone the pattern of the
// route option, or else the pattern of the caller.
func TestDialAlert(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: map[string]behaviour{"sip:202": fails(17)}}
	sw.AddChannel(ch)
	cfg := `{"rings": {"callers": {"+1555*": "dr3"}}}`
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(cfg), v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	for _, tc := range []struct {
		caller string
		args   []string
		want   string
	}{
		{"+15550001111", []string{"sip:202"}, defaultPatterns["dr3"]},
		{"+15550001111", []string{"sip:202", "alert=dr1"}, defaultPatterns["dr1"]},
		{"201", []string{"sip:202"}, ""},
	} {
		ch.alerts = nil
		call := newCall()
		call.From = &guard.Caller{User: tc.caller, Trunk: "pstn"}
		a.Run(context.Background(), call, tc.args)
		if len(ch.alerts) != 1 || ch.alerts[0] != tc.want {
			t.Errorf("%s %v: Alert %q, want %q", tc.caller, tc.args, ch.alerts, tc.want)
		}
	}
	bad := `{"rings": {"callers": {"+1*": "dr9"}}}`
	if _, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(bad), v) })); err == nil {
		t.Fatal("no error for an unknown pattern")
	}
}
