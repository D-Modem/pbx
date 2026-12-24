package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/billing"
	"github.com/D-Modem/pbx/service/lcr"
)

// TestBilling shows the invoices of a month, one invoice and the CSV.
func TestBilling(t *testing.T) {
	b, err := billing.New(billing.Config{Rates: []lcr.Rate{{Prefix: "1", Rate: 0.1}}, Tax: 10})
	if err != nil {
		t.Fatal(err)
	}
	srv, st, tenant, _ := testGUIWith(t, func(d *Deps) { d.History, d.Billing = true, b })
	start := time.Date(2026, 11, 5, 9, 0, 0, 0, time.Local)
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "peer", "disposition", "cause", "mode", "bytes_in", "bytes_out"}
	for _, c := range []struct {
		id, src, peer string
		at            time.Time
	}{
		{"a", "201", "sip:+15551234567@pstn", start},
		{"b", "201", "sip:202", start},                                // local: not billed
		{"c", "201", "sip:+15551234567@pstn", start.AddDate(0, 1, 0)}, // next month
	} {
		if _, err := st.Insert(context.Background(), "pbx_cdr", cols, tenant, c.id, c.at, c.at, c.at.Add(2*time.Minute), c.src, "9"+c.peer, c.peer, "answered", 16, "voice", int64(0), int64(0)); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t)
	logIn(t, c, srv.URL)
	get := func(path string) string {
		t.Helper()
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		return body(t, res)
	}
	// 2 minutes at 0.10 is 0.20, and 10 % tax is 0.02.
	page := get("/billing?month=2026-11")
	for _, want := range []string{`value="2026-11"`, `<td class="mono">201</td>`, "<td>1</td>", "0.22", `href="/billing"`, "account=201"} {
		if !strings.Contains(page, want) {
			t.Errorf("the billing page has no %q", want)
		}
	}
	inv := get("/billing/invoice?month=2026-11&account=201")
	for _, want := range []string{"Invoice for 201", "&#43;15551234567", "0.1", "0.20", "0.02", "0.22", "1 November 2026", "30 November 2026"} {
		if !strings.Contains(inv, want) {
			t.Errorf("the invoice has no %q", want)
		}
	}
	if csv := get("/billing/calls.csv?month=2026-11"); strings.Count(csv, "\n") != 2 || !strings.Contains(csv, ",+15551234567,pstn,120,0.1,0.20,USD") {
		t.Errorf("CSV:\n%s", csv)
	}
	res, err := c.Get(srv.URL + "/billing/invoice?month=2026-11&account=999")
	if err != nil {
		t.Fatal(err)
	}
	if body(t, res); res.StatusCode != 404 {
		t.Errorf("an invoice with no calls: %d, want 404", res.StatusCode)
	}
}
