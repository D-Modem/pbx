package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/modules/hotel/hoteltest"
)

// TestRooms checks the room endpoints, and 501 with no hotel.
func TestRooms(t *testing.T) {
	h := hoteltest.New()
	s, err := New(Config{Tokens: []string{HashToken(token)}}, Deps{Hotel: h})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	for _, c := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"GET", "/api/v1/rooms", "", 200, `"currency":"EUR"`},
		{"POST", "/api/v1/rooms/101/checkin", `{"name":"Bob","language":"DE"}`, 204, ""},
		{"POST", "/api/v1/rooms/999/checkin", `{"name":"Bob"}`, 404, "no such room"},
		{"POST", "/api/v1/rooms/101/checkin", `{`, 400, "bad JSON"},
		{"PUT", "/api/v1/rooms/101", `{"cos":"1","maid":3}`, 204, ""},
		{"POST", "/api/v1/rooms/102/checkout", "", 200, `"text":"Water"`},
		{"POST", "/api/v1/rooms/101/checkout", "", 200, `{"charges":[]}`},
	} {
		code, body := do(t, ts, c.method, c.path, c.body)
		if code != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if r := h.Room("101"); r.Guest != "" || r.COS != "0" {
		t.Errorf("room 101 after check-out: %+v", r)
	}
	none, _ := New(Config{Tokens: []string{HashToken(token)}}, Deps{})
	ts2 := httptest.NewServer(none)
	defer ts2.Close()
	if code, _ := do(t, ts2, "GET", "/api/v1/rooms", ""); code != 501 {
		t.Errorf("no hotel: %d, want 501", code)
	}
}
