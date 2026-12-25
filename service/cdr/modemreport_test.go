package cdr

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// TestModemReport checks the statistics of all calls, of each caller
// and of each modulation.
func TestModemReport(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	call := func(src, mod string, rate int, reason string) store.ModemCall {
		c := store.ModemCall{Src: src, Modulation: mod, RxRate: rate, TxRate: rate, Reason: reason, Started: t0, Ended: t0.Add(10 * time.Minute),
			Handshake: 5 * time.Second, Protocol: "LAPM", BytesIn: 100, BytesOut: 900}
		if mod == "" {
			c.Ended, c.Handshake, c.Protocol = t0.Add(time.Minute), 0, ""
		}
		return c
	}
	// The newest first: 5551 got slow in the last 5 calls.
	var calls []store.ModemCall
	for range 5 {
		calls = append(calls, call("5551", "V.32bis", 9600, "hangup"))
	}
	for range 5 {
		calls = append(calls, call("5551", "V.32bis", 14400, "hangup"))
	}
	calls = append(calls, call("5552", "V.22bis", 2400, "NO CARRIER"), call("5552", "", 0, "no connect"))
	all, callers, mods := ModemReport(calls)
	if all.Calls != 12 || all.Connected != 11 || all.Drops != 1 || all.Bytes != 12000 || all.Modulation != "V.32bis" || all.MinRate != 2400 || all.MaxRate != 14400 {
		t.Errorf("all = %+v", all)
	}
	if len(callers) != 2 || callers[0].Key != "5551" || callers[0].AvgRate != 12000 || callers[0].RecentRate != 9600 || callers[0].Trend() != "down" {
		t.Fatalf("callers = %+v", callers)
	}
	if c := callers[1]; c.ConnectPct != 50 || c.DropPct != 100 || c.AvgHandshake != 5*time.Second || c.AvgTime != 10*time.Minute || c.Trend() != "" {
		t.Errorf("5552 = %+v", c)
	}
	if len(mods) != 2 || mods[0].Key != "V.22bis" || mods[1].Calls != 10 || mods[1].LAPMPct != 100 {
		t.Errorf("modulations = %+v", mods)
	}
}

// TestModemCalls writes modem records to SQLite and reads them back.
func TestModemCalls(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := st.Tenant(ctx, "default", true)
	w := New(slog.New(slog.DiscardHandler), 0, NewStoreSink(st, tenant, nil))
	m := sample("m1")
	m.Mode = "data"
	m.Modem = module.ModemNote{Modulation: "V.32bis", RxRate: 14400, TxRate: 14400, Protocol: "LAPM", Compression: "V42bis",
		Handshake: 7500 * time.Millisecond, Reason: "NO CARRIER", BytesIn: 10, BytesOut: 2000}
	failed := sample("m2")
	failed.Modem = module.ModemNote{Reason: "no connect"}
	for _, rec := range []module.CallRecord{m, failed, sample("voice")} {
		w.RecordCall(rec)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	from := m.Started.Add(-time.Hour)
	calls, err := st.ModemCalls(ctx, tenant, from, from.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 {
		t.Fatalf("%d modem calls, want 2: %+v", len(calls), calls)
	}
	for _, c := range calls {
		switch c.Reason {
		case "NO CARRIER":
			if c.Modulation != "V.32bis" || c.RxRate != 14400 || c.Handshake != 7500*time.Millisecond || c.Compression != "V42bis" || c.BytesOut != 2000 {
				t.Errorf("connected call %+v", c)
			}
		case "no connect":
			if c.Modulation != "" || c.RxRate != 0 {
				t.Errorf("failed call %+v", c)
			}
		default:
			t.Errorf("call %+v", c)
		}
	}
}
