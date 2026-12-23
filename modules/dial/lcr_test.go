package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// lcrConfig has three trunks for the numbers that start with 1: cheap,
// mid and dear, in the wrong order.
const lcrConfig = `{"trunks": [
	{"name": "dear", "rates": [{"prefix": "1", "rate": 0.02}]},
	{"name": "cheap", "rates": [{"prefix": "1", "rate": 0.004}], "minimum": 6, "increment": 6},
	{"name": "mid", "rates": [{"prefix": "1", "rate": 0.01}, {"prefix": "44", "rate": 0.01}]}
]}`

// setupLCR loads app.lcr with lcrConfig and the fake channel.
func setupLCR(t *testing.T, targets map[string]behaviour) (*App, *fakeChannel) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: targets}
	sw.AddChannel(ch)
	m, err := module.Load("app.lcr", sw.Host("app.lcr", func(v any) error { return json.Unmarshal([]byte(lcrConfig), v) }))
	if err != nil {
		t.Fatal(err)
	}
	return m.(*App), ch
}

// runLCR runs app.lcr for a number and returns the error, the call and
// the targets that it dialled.
func runLCR(t *testing.T, targets map[string]behaviour, number string) (error, *testCall, *fakeChannel) {
	t.Helper()
	a, ch := setupLCR(t, targets)
	call := newCall()
	err := a.Run(context.Background(), call, []string{number, "ring=1", "nocn"})
	return err, call, ch
}

// TestLCR checks the order of the trunks, the failover on a trunk
// failure, the stop on a busy number, and the tariff of each call.
func TestLCR(t *testing.T) {
	// cheap is down (cause 34), mid answers.
	leg := newLeg("mid")
	a, ch := setupLCR(t, map[string]behaviour{
		"sip:15551234567@cheap": fails(34),
		"sip:15551234567@mid":   answerAfter(0, leg),
	})
	call := newCall()
	done := run(a, call, "15551234567", "nocn")
	waitAnswer(t, call)
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	ch.mu.Lock()
	if want := []string{"sip:15551234567@cheap", "sip:15551234567@mid"}; !slices.Equal(ch.dialled, want) {
		t.Errorf("dialled %v, want %v", ch.dialled, want)
	}
	if tf := ch.tariffs[0]; tf == nil || *tf != (module.Tariff{Rate: 4000, Minimum: 6, Increment: 6}) {
		t.Errorf("tariff of cheap %+v", tf)
	}
	if tf := ch.tariffs[1]; tf == nil || tf.Rate != 10000 {
		t.Errorf("tariff of mid %+v", tf)
	}
	ch.mu.Unlock()

	// Busy on the first trunk: the number is busy, no failover.
	err, call, ch := runLCR(t, map[string]behaviour{"sip:15551234567@cheap": fails(17)}, "15551234567")
	if err != nil || call.Cause != 17 || len(ch.dialled) != 1 {
		t.Errorf("busy: %v cause %d dialled %v", err, call.Cause, ch.dialled)
	}

	// All trunks fail: congestion after three tries.
	err, call, ch = runLCR(t, map[string]behaviour{
		"sip:15551234567@cheap": fails(34), "sip:15551234567@mid": fails(38), "sip:15551234567@dear": fails(21),
	}, "15551234567")
	if err != nil || call.Cause != 21 || len(ch.dialled) != 3 {
		t.Errorf("all fail: %v cause %d dialled %v", err, call.Cause, ch.dialled)
	}

	// No trunk has a rate: cause 3, nothing dialled.
	err, call, ch = runLCR(t, nil, "33123456789")
	if err != nil || call.Cause != causeNoRoute || len(ch.dialled) != 0 {
		t.Errorf("no route: %v cause %d dialled %v", err, call.Cause, ch.dialled)
	}
	// Only mid has 44.
	_, _, ch = runLCR(t, nil, "442079460000")
	if !slices.Equal(ch.dialled, []string{"sip:442079460000@mid"}) {
		t.Errorf("44: dialled %v", ch.dialled)
	}
}

// TestLCRConfig checks that app.lcr needs trunks.
func TestLCRConfig(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	if _, err := module.Load("app.lcr", sw.Host("app.lcr", func(any) error { return nil })); err == nil {
		t.Error("no trunks: no error")
	}
}
