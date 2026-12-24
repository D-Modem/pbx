package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/modules/hotel/hoteltest"
)

// TestHotel shows the rooms, checks a guest in and out, and changes a
// room.
func TestHotel(t *testing.T) {
	h := hoteltest.New()
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.Hotel = h })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	res, err := c.Get(srv.URL + "/hotel")
	if err != nil {
		t.Fatal(err)
	}
	page := body(t, res)
	for _, want := range []string{"Ann Smith", "Vacant", `action="/hotel/checkout"`, `action="/hotel/checkin"`, "Dirty, occupied", `class="yes">active`, `href="/hotel"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the hotel page has no %q", want)
		}
	}
	post := func(path string, v url.Values) (string, string) {
		t.Helper()
		v.Set("csrf", csrf)
		res, err := c.PostForm(srv.URL+path, v)
		if err != nil {
			t.Fatal(err)
		}
		return res.Header.Get("Location"), body(t, res)
	}
	if loc, _ := post("/hotel/checkin", url.Values{"room": {"101"}, "name": {"Bob"}, "language": {"DE"}}); loc != "/hotel?done=in" || h.Room("101").Guest != "Bob" {
		t.Errorf("check-in: %q %+v", loc, h.Room("101"))
	}
	if loc, _ := post("/hotel/checkin", url.Values{"room": {"999"}, "name": {"Bob"}}); !strings.HasPrefix(loc, "/hotel?error=") {
		t.Errorf("check-in to no room: %q", loc)
	}
	if loc, _ := post("/hotel/room", url.Values{"room": {"101"}, "cos": {"2"}, "maid": {"5"}}); loc != "/hotel?done=room" || h.Room("101").COS != "2" || h.Room("101").Maid != 5 {
		t.Errorf("room: %q %+v", loc, h.Room("101"))
	}
	_, folio := post("/hotel/checkout", url.Values{"room": {"102"}})
	for _, want := range []string{"Charges of room 102", "Minibar: Water", "5.00", "EUR", "checked out"} {
		if !strings.Contains(folio, want) {
			t.Errorf("the folio has no %q", want)
		}
	}
	if h.Room("102").Guest != "" {
		t.Error("the guest is still in 102")
	}
}
