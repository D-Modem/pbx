package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestModemReport checks the modem line report: the totals, the
// callers, the modulations and the filter of one caller.
func TestModemReport(t *testing.T) {
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.History = true })
	ctx := context.Background()
	t0 := time.Now().Add(-time.Hour)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "disposition", "cause", "mode",
		"bytes_in", "bytes_out", "modem_modulation", "modem_rx_rate", "modem_tx_rate", "modem_protocol", "modem_compression", "modem_handshake_ms", "modem_reason"}
	for i, c := range []struct {
		src, mod string
		rate     int
		reason   string
	}{{"5551", "V.32bis", 14400, "hangup"}, {"5551", "V.32bis", 9600, "NO CARRIER"}, {"5552", "", 0, "no connect"}} {
		if _, err := st.Insert(ctx, "pbx_cdr", cols, tenant, "m"+itoa(int64(i)), t0.UTC(), t0.UTC(), t0.Add(5*time.Minute).UTC(),
			c.src, "8000", "answered", 16, "data", 100, 4000, c.mod, c.rate, c.rate, "LAPM", "V42bis", 6000, c.reason); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	logIn(t, c, srv.URL)
	page := getOK(t, c, srv.URL+"/history/modems")
	for _, want := range []string{`<span class="value">3</span><span class="label">modem calls`, "67%", "5551", "5552", "V.32bis 14400 LAPM V.42bis", "no connect", "<td>12000<div", "Modulations"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in the report", want)
		}
	}
	if page := getOK(t, c, srv.URL+"/history/modems?number=5552"); strings.Contains(page, "V.32bis") || !strings.Contains(page, "no connect") {
		t.Errorf("one caller:\n%s", page)
	}
}
