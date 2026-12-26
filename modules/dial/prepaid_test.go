package dial

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/prepaid"
)

// setupPrepaid loads app.prepaid with one account of the user "test"
// and a rate of 0.06 a minute (1/1000 of the currency each second) for
// the numbers that start with 1.
//
//   - balance: the balance of the account, in 1/1000 of the currency.
func setupPrepaid(t *testing.T, balance int64, targets map[string]behaviour) (*App, *textSpeaker) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "prepaid.json")
	st, err := prepaid.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(prepaid.Account{ID: "1001", Users: []string{"test"}, Balance: balance}, false); err != nil {
		t.Fatal(err)
	}
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sw.AddChannel(&fakeChannel{targets: targets})
	cfg := fmt.Sprintf(`{"prepaid": {"file": %q, "target": "sip:{number}@pstn", "rates": [{"prefix": "1", "rate": 0.06}]}}`, file)
	m, err := module.Load("app.prepaid", sw.Host("app.prepaid", func(v any) error { return json.Unmarshal([]byte(cfg), v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	sp := new(textSpeaker)
	a.speaker = sp
	return a, sp
}

// balance returns the balance of the test account.
func balance(t *testing.T, a *App) int64 {
	t.Helper()
	acct, ok := a.Prepaid().Get("1001")
	if !ok {
		t.Fatal("no account 1001")
	}
	return acct.Balance
}

// TestPrepaidCall checks a call of the account of the caller: the texts,
// the talk limit of the dial and the cost.
func TestPrepaidCall(t *testing.T) {
	leg := newLeg("pstn")
	a, sp := setupPrepaid(t, 1000, map[string]behaviour{"sip:15551234567@pstn": answerAfter(0, leg)})
	call := newCall()
	done := run(a, call, "+15551234567", "ring=1", "nocn")
	waitAnswer(t, call)
	time.Sleep(100 * time.Millisecond)
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	want := []string{"Your balance is 1 dollars and 0 cents.", "You can talk for 16 minutes."}
	if got := sp.said(); !slices.Equal(got, want) {
		t.Errorf("said %q, want %q", got, want)
	}
	// One started second costs 1/1000.
	if got := balance(t, a); got != 999 {
		t.Errorf("balance %d, want 999", got)
	}
}

// TestPrepaidLimit checks that the call ends when the balance is used.
func TestPrepaidLimit(t *testing.T) {
	leg := newLeg("pstn")
	a, _ := setupPrepaid(t, 1, map[string]behaviour{"sip:15551234567@pstn": answerAfter(0, leg)})
	call := newCall()
	start := time.Now()
	done := run(a, call, "15551234567", "ring=1", "nocn")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not end at the limit")
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("the call ended after %v, before the limit", d)
	}
	if got := balance(t, a); got != 0 {
		t.Errorf("balance %d, want 0", got)
	}
}

// TestPrepaidRefused checks a number with no rate and a balance that is
// too low: no dial, and the call ends with the correct cause.
func TestPrepaidRefused(t *testing.T) {
	for _, tc := range []struct {
		balance int64
		number  string
		cause   int
		say     string
	}{
		{1000, "445551234", causeNoRoute, "This number cannot be called."},
		{0, "15551234567", causeRejected, "Your account has no balance."},
	} {
		a, sp := setupPrepaid(t, tc.balance, nil)
		call := newCall()
		a.Run(context.Background(), call, []string{tc.number})
		if call.Cause != tc.cause {
			t.Errorf("%s: cause %d, want %d", tc.number, call.Cause, tc.cause)
		}
		if got := sp.said(); !slices.Contains(got, tc.say) {
			t.Errorf("%s: said %q, want %q", tc.number, got, tc.say)
		}
	}
}

// TestTalkTime checks the talk time of a balance with billing steps, a
// connect fee and the longest call.
func TestTalkTime(t *testing.T) {
	c := &PrepaidConfig{MaxTalk: 240}
	for _, tc := range []struct {
		min, inc               int
		balance, connect, rate int64
		want                   time.Duration
	}{
		{0, 1, 1000, 0, 60000, 1000 * time.Second},
		{0, 1, 1000, 500, 60000, 500 * time.Second},
		{0, 60, 1000, 0, 60000, 960 * time.Second},
		{30, 6, 20, 0, 60000, 0},
		{30, 6, 40, 0, 60000, 36 * time.Second},
		{0, 1, 1000, 0, 0, 240 * time.Minute},
		{0, 1, 100, 200, 60000, 0},
	} {
		c.Minimum, c.Increment = tc.min, tc.inc
		if got := c.talkTime(tc.balance, tc.connect, tc.rate); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}

// TestMoney checks the spoken amounts.
func TestMoney(t *testing.T) {
	c := &PrepaidConfig{Currency: "euros", Cents: "cents"}
	if got := c.money(4205); got != "4 euros and 20 cents" {
		t.Error(got)
	}
	if got := c.money(-5); got != "0 euros and 0 cents" {
		t.Error(got)
	}
}
