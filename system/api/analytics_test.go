package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/analytics"
)

// TestAnalytics checks the period and the answer of GET
// /api/v1/analytics.
func TestAnalytics(t *testing.T) {
	var gotFrom, gotTo time.Time
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{
		Analytics: func(_ context.Context, from, to time.Time) (analytics.Summary, error) {
			gotFrom, gotTo = from, to
			return analytics.Summary{Calls: 4, Keywords: []analytics.KeywordCount{{Name: "cancel", Calls: 2}}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	code, body := do(t, ts, "GET", "/api/v1/analytics?from=2027-01-05T00:00:00Z&to=2027-01-06T00:00:00Z", "")
	if code != 200 || !strings.Contains(body, `"calls":4`) || !strings.Contains(body, `{"name":"cancel","calls":2}`) {
		t.Fatalf("GET /analytics: %d %s", code, body)
	}
	if gotFrom != time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC) || gotTo != time.Date(2027, 1, 6, 0, 0, 0, 0, time.UTC) {
		t.Errorf("period %v to %v", gotFrom, gotTo)
	}
	if code, _ := do(t, ts, "GET", "/api/v1/analytics", ""); code != 200 || gotTo.Sub(gotFrom) != 7*24*time.Hour {
		t.Errorf("default period: %d, %v", code, gotTo.Sub(gotFrom))
	}
	if code, _ := do(t, ts, "GET", "/api/v1/analytics?from=yesterday", ""); code != 400 {
		t.Errorf("bad from: %d", code)
	}
	ts2, _, _ := newTest(t)
	if code, _ := do(t, ts2, "GET", "/api/v1/analytics", ""); code != 501 {
		t.Errorf("no analytics: %d", code)
	}
}
