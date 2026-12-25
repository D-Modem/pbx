package api

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/health"
)

// TestAlarms checks the alarms, the acknowledgement and the health
// checks of the API.
func TestAlarms(t *testing.T) {
	b := alarm.New(0)
	b.Set("span", "span 1", alarm.Critical, "red alarm")
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{Alarms: b,
		Health: func() []health.State { return []health.State{{Name: "disk", Title: "Disk space"}} }})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	if code, body := do(t, ts, "GET", "/api/v1/alarms", ""); code != 200 || !strings.Contains(body, `"severity":"critical"`) || !strings.Contains(body, `"critical":1`) {
		t.Errorf("GET /alarms: %d %s", code, body)
	}
	id := strconv.FormatInt(b.Active()[0].ID, 10)
	if code, _ := do(t, ts, "POST", "/api/v1/alarms/"+id+"/ack", ""); code != 204 || !b.Active()[0].Acked {
		t.Errorf("ack: %d", code)
	}
	if code, body := do(t, ts, "GET", "/api/v1/alarms/log", ""); code != 200 || !strings.Contains(body, `"kind":"ack"`) {
		t.Errorf("GET /alarms/log: %d %s", code, body)
	}
	if code, _ := do(t, ts, "POST", "/api/v1/alarms/99/ack", ""); code != 404 {
		t.Errorf("ack 99: %d", code)
	}
	if code, body := do(t, ts, "GET", "/api/v1/health", ""); code != 200 || !strings.Contains(body, `"name":"disk"`) {
		t.Errorf("GET /health: %d %s", code, body)
	}
	ts2, _, _ := newTest(t)
	if code, _ := do(t, ts2, "GET", "/api/v1/alarms", ""); code != 501 {
		t.Errorf("no alarms: %d", code)
	}
}
