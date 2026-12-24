package billing

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/lcr"
	"github.com/D-Modem/pbx/system/store"
)

// fakeCalls is a Source with a fixed list of calls.
type fakeCalls []store.BillCall

// BillCalls gives each call to fn.
func (f fakeCalls) BillCalls(_ context.Context, _ int64, _, _ time.Time, fn func(store.BillCall) error) error {
	for _, c := range f {
		if err := fn(c); err != nil {
			return err
		}
	}
	return nil
}

// call returns an answered call of talk seconds.
func call(src, peer, account string, talk int) store.BillCall {
	start := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	return store.BillCall{Started: start, Answered: start, Ended: start.Add(time.Duration(talk) * time.Second), Src: src, Peer: peer, Account: account}
}

// testCalls are the calls of the tests: two of 201, one of 202, a local
// call, a call with no rate and a call on a different trunk.
var testCalls = fakeCalls{
	call("201", "sip:+15551234567@pstn", "", 90),      // 1: 0.01/min
	call("201", "sip:+447700900123@pstn", "4711", 61), // 44: 0.05/min
	call("202", "sip:+15559990000@pstn;user=phone", "4711", 30),
	call("202", "sip:203", "", 600),                // local: not billed
	call("203", "sip:+999123@pstn", "", 60),        // no rate
	call("203", "sip:+15551112222@backup", "", 60), // other trunk
}

// TestInvoices checks the rates, the minimum and the step, the connect
// fee, the tax, and the groups.
func TestInvoices(t *testing.T) {
	b, err := New(Config{
		Rates:   []lcr.Rate{{Prefix: "1", Rate: 0.01}, {Prefix: "44", Rate: 0.05}},
		Minimum: 60, Increment: 60, Connect: 0.02, Tax: 10, Trunks: []string{"pstn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := b.Invoices(context.Background(), testCalls, 1, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	// 201: 90 s is 2 min at 0.01 = 0.02 + 0.02; 61 s is 2 min at 0.05
	// = 0.10 + 0.02. 202: 30 s is 1 min = 0.01 + 0.02. 203: no rate.
	want := []struct {
		account              string
		lines, unrated       int
		subtotal, tax, total int64
	}{{"201", 2, 0, 160, 16, 176}, {"202", 1, 0, 30, 3, 33}, {"203", 1, 1, 0, 0, 0}}
	if len(inv) != len(want) {
		t.Fatalf("%d invoices: %+v", len(inv), inv)
	}
	for i, w := range want {
		g := inv[i]
		if g.Account != w.account || len(g.Lines) != w.lines || g.Unrated != w.unrated || g.Subtotal != w.subtotal || g.Tax != w.tax || g.Total != w.total || g.Currency != "USD" {
			t.Errorf("invoice %d: %+v, want %+v", i, g, w)
		}
	}
	if l := inv[1].Lines[0]; l.Number != "+15559990000" || l.Trunk != "pstn" {
		t.Errorf("line with parameters: %+v", l)
	}

	// By account: the calls with code 4711 make one invoice.
	b, _ = New(Config{Rates: []lcr.Rate{{Prefix: "", Rate: 0.06}}, By: ByAccount})
	inv, _ = b.Invoices(context.Background(), testCalls, 1, time.Time{}, time.Time{})
	var names []string
	for _, g := range inv {
		names = append(names, g.Account)
	}
	if strings.Join(names, ",") != "201,203,4711" {
		t.Errorf("by account: %v", names)
	}
	b, _ = New(Config{Rates: []lcr.Rate{{Prefix: "", Rate: 0.06}}, By: ByTenant})
	if inv, _ = b.Invoices(context.Background(), testCalls, 1, time.Time{}, time.Time{}); len(inv) != 1 || len(inv[0].Lines) != 5 {
		t.Errorf("by tenant: %+v", inv)
	}
}

// TestConfig refuses a bad configuration.
func TestConfig(t *testing.T) {
	for _, c := range []Config{{By: "room"}, {Tax: -1}, {Rates: []lcr.Rate{{Prefix: "1x", Rate: 1}}}, {File: "/no/such/file.csv"}} {
		if _, err := New(c); err == nil {
			t.Errorf("New(%+v): no error", c)
		}
	}
}

// TestMoney formats values in 1/1000 of the currency.
func TestMoney(t *testing.T) {
	for v, want := range map[int64]string{0: "0.00", 1235: "1.24", 1234: "1.23", 5: "0.01", 4: "0.00", -1235: "-1.24", 100000: "100.00"} {
		if got := Money(v); got != want {
			t.Errorf("Money(%d) = %q, want %q", v, got, want)
		}
	}
}

// TestMonth returns the bounds of a month.
func TestMonth(t *testing.T) {
	from, to := Month(time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC))
	if !from.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || !to.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Month: %v %v", from, to)
	}
}

// TestCSV writes the lines of the invoices.
func TestCSV(t *testing.T) {
	b, _ := New(Config{Rates: []lcr.Rate{{Prefix: "1", Rate: 0.012}}})
	inv, _ := b.Invoices(context.Background(), testCalls[:1], 1, time.Time{}, time.Time{})
	var sb strings.Builder
	if err := WriteCSV(&sb, inv); err != nil {
		t.Fatal(err)
	}
	want := "account,started,caller,number,trunk,seconds,rate,cost,currency\n201,2026-12-03T10:00:00Z,201,+15551234567,pstn,90,0.012,0.02,USD\n"
	if sb.String() != want {
		t.Errorf("CSV:\n%s\nwant:\n%s", sb.String(), want)
	}
}

// BenchmarkInvoices rates a month of 100000 calls of 50 users with a
// table of 5000 prefixes.
func BenchmarkInvoices(b *testing.B) {
	rates := make([]lcr.Rate, 5000)
	for i := range rates {
		rates[i] = lcr.Rate{Prefix: "1" + strings.Repeat("5", i%6) + string(rune('0'+i%10)), Rate: 0.01}
	}
	bl, err := New(Config{Rates: rates, Minimum: 6, Increment: 6})
	if err != nil {
		b.Fatal(err)
	}
	calls := make(fakeCalls, 100000)
	for i := range calls {
		calls[i] = call("2"+string(rune('0'+i%50/10))+string(rune('0'+i%10)), "sip:+1555123"+string(rune('0'+i%10))+"@pstn", "", 30+i%300)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := bl.Invoices(context.Background(), calls, 1, time.Time{}, time.Time{}); err != nil {
			b.Fatal(err)
		}
	}
}
