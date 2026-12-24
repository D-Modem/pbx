package hotel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a cloud PMS in a test: it answers each path with a
// function, and keeps the requests.
type fakeAPI struct {
	mu       sync.Mutex
	handlers map[string]func(r *http.Request, body map[string]any) (int, any)
	got      map[string][]map[string]any // the JSON bodies by path
	queries  map[string][]string         // the queries by path
}

// newFakeAPI starts the server.
func newFakeAPI(t *testing.T) (*fakeAPI, string) {
	f := &fakeAPI{handlers: map[string]func(*http.Request, map[string]any) (int, any){}, got: map[string][]map[string]any{}, queries: map[string][]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		if body == nil && len(b) > 0 {
			body = map[string]any{"form": string(b)} // a form, not JSON
		}
		f.mu.Lock()
		h := f.handlers[r.URL.Path]
		f.got[r.URL.Path] = append(f.got[r.URL.Path], body)
		f.queries[r.URL.Path] = append(f.queries[r.URL.Path], r.URL.RawQuery)
		f.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		code, out := h(r, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if out != nil {
			json.NewEncoder(w).Encode(out)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// on sets the answer of a path.
func (f *fakeAPI) on(path string, h func(r *http.Request, body map[string]any) (int, any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

// last returns the last body of a path; nil for none.
func (f *fakeAPI) last(path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := f.got[path]
	if len(g) == 0 {
		return nil
	}
	return g[len(g)-1]
}

// events runs one poll of a driver and returns its events.
func events(t *testing.T, c *cloudLink, poll func(context.Context, time.Time, func(string, stay)) error) []Event {
	t.Helper()
	var out []Event
	if err := poll(context.Background(), time.Now().Add(-time.Hour), func(k string, s stay) { out = append(out, c.track(k, s)...) }); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestTrack checks the events of the stays from the polls.
func TestTrack(t *testing.T) {
	c := newCloudLink("test", 0, slog.New(slog.DiscardHandler))
	g := Guest{Name: "Lee", Reservation: "R1"}
	steps := []struct {
		s    stay
		want []Event
	}{
		{stay{room: "", guest: g, in: true}, nil}, // no room yet
		{stay{room: "101", guest: g, in: true}, []Event{{Kind: EventCheckIn, Room: "101", Guest: g}}},
		{stay{room: "101", guest: g, in: true}, nil}, // no change
		{stay{room: "102", guest: g, in: true}, []Event{{Kind: EventChange, Room: "102", From: "101", Guest: g}}},
		{stay{room: "102", guest: Guest{Reservation: "R1"}}, []Event{{Kind: EventCheckOut, Room: "102", Guest: Guest{Reservation: "R1"}}}},
		{stay{room: "102", guest: Guest{Reservation: "R1"}}, []Event{{Kind: EventCheckOut, Room: "102", Guest: Guest{Reservation: "R1"}}}},
	}
	for i, st := range steps {
		got := c.track("R1", st.s)
		if len(got) != len(st.want) {
			t.Fatalf("step %d: %+v, want %+v", i, got, st.want)
		}
		for j := range got {
			if got[j].Kind != st.want[j].Kind || got[j].Room != st.want[j].Room || got[j].From != st.want[j].From || got[j].Guest != st.want[j].Guest {
				t.Errorf("step %d: %+v, want %+v", i, got[j], st.want[j])
			}
		}
	}
	if !refused(&httpError{code: 400}) || refused(&httpError{code: 429}) || refused(&httpError{code: 503}) {
		t.Error("refused")
	}
}

// TestMews polls fake reservations, posts a charge and sets a room
// state, and checks the requests of the Connector API.
func TestMews(t *testing.T) {
	f, url := newFakeAPI(t)
	f.on("/api/connector/v1/configuration/get", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"Enterprise": map[string]string{"Pricing": "Gross"}}
	})
	f.on("/api/connector/v1/reservations/getAll/2023-06-06", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"Reservations": []map[string]any{
			{"Id": "res1", "AccountId": "acc1", "State": "Started", "AssignedResourceId": "r101"},
			{"Id": "res2", "AccountId": "acc2", "State": "Confirmed", "AssignedResourceId": "r102"},
			{"Id": "res3", "AccountId": "acc3", "State": "Processed", "AssignedResourceId": "r102"},
		}, "Cursor": nil}
	})
	f.on("/api/connector/v1/resources/getAll", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"Resources": []map[string]string{{"Id": "r101", "Name": "101"}, {"Id": "r102", "Name": "102"}}}
	})
	f.on("/api/connector/v1/customers/getAll", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"Customers": []map[string]string{{"Id": "acc1", "FirstName": "Ann", "LastName": "Lee", "LanguageCode": "en-GB"}}}
	})
	f.on("/api/connector/v1/orders/add", func(*http.Request, map[string]any) (int, any) { return 200, map[string]string{"OrderId": "o1"} })
	f.on("/api/connector/v1/resources/update", func(*http.Request, map[string]any) (int, any) { return 200, map[string]any{} })

	d, err := newMewsDriver(Mews{URL: url, ClientToken: "ct", AccessToken: "at", ServiceID: "svc", TaxCode: "UK-S"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	got := events(t, d.cloudLink, d.poll)
	want := []Event{
		{Kind: EventCheckIn, Room: "101", Guest: Guest{Name: "Ann Lee", Language: "EN", Reservation: "res1"}},
		{Kind: EventCheckOut, Room: "102", Guest: Guest{Reservation: "res3"}},
	}
	if len(got) != len(want) || got[0].Guest != want[0].Guest || got[0].Room != "101" || got[1].Kind != EventCheckOut || got[1].Room != "102" {
		t.Fatalf("events %+v, want %+v", got, want)
	}
	if b := f.last("/api/connector/v1/reservations/getAll/2023-06-06"); b["ClientToken"] != "ct" || b["AccessToken"] != "at" || b["Client"] != mewsClient || b["UpdatedUtc"] == nil {
		t.Errorf("request %v", b)
	}

	p := Posting{Seq: 3, Room: "101", Reservation: "res1", Time: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), Kind: ChargeCall, Number: "15551234567", Talk: 225 * time.Second, Amount: 1250, Currency: "GBP"}
	if err := d.Post(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	b := f.last("/api/connector/v1/orders/add")
	item := b["Items"].([]any)[0].(map[string]any)
	amount := item["UnitAmount"].(map[string]any)
	if b["ServiceId"] != "svc" || b["AccountId"] != "acc1" || b["LinkedReservationId"] != "res1" || b["ConsumptionUtc"] != "2026-12-24T09:00:00Z" ||
		item["Name"] != "Telephone 15551234567 (3:45)" || amount["GrossValue"] != 1.25 || amount["Currency"] != "GBP" {
		t.Errorf("order %v", b)
	}
	p.Amount = 0
	if err := d.Post(context.Background(), p); !errors.Is(err, ErrRefused) {
		t.Errorf("a posting with no price: %v", err)
	}

	if err := d.Maid(context.Background(), "101", 5, ""); err != nil {
		t.Fatal(err)
	}
	u := f.last("/api/connector/v1/resources/update")["ResourceUpdates"].([]any)[0].(map[string]any)
	if u["ResourceId"] != "r101" || u["State"].(map[string]any)["Value"] != "Inspected" {
		t.Errorf("update %v", u)
	}
}

// TestCloudbeds polls fake reservations with two rooms, posts a charge
// and sets a room condition, and checks the requests.
func TestCloudbeds(t *testing.T) {
	f, base := newFakeAPI(t)
	f.on("/getReservations", func(r *http.Request, _ map[string]any) (int, any) {
		if r.Header.Get("x-api-key") != "cbat_k" {
			return 401, nil
		}
		return 200, map[string]any{"success": true, "total": 1, "data": []map[string]any{{
			"reservationID": "CB1", "guestName": "Ann Lee", "rooms": []map[string]any{
				{"subReservationID": "CB1-1", "roomID": "id101", "roomName": "101", "roomStatus": "in_house"},
				{"subReservationID": "CB1-2", "roomID": "id102", "roomName": "102", "roomStatus": "not_checked_in"},
			}}}}
	})
	f.on("/postCustomItem", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"success": true, "data": map[string]string{"soldProductID": "s1"}}
	})
	f.on("/postHousekeepingStatus", func(*http.Request, map[string]any) (int, any) { return 200, map[string]any{"success": true} })

	d, err := newCloudbedsDriver(Cloudbeds{URL: base, APIKey: "cbat_k", PropertyID: "77"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	got := events(t, d.cloudLink, d.poll)
	if len(got) != 1 || got[0].Kind != EventCheckIn || got[0].Room != "101" || got[0].Guest != (Guest{Name: "Ann Lee", Reservation: "CB1/CB1-1"}) {
		t.Fatalf("events %+v", got)
	}
	q, _ := url.ParseQuery(f.queries["/getReservations"][0])
	if q.Get("propertyID") != "77" || q.Get("includeAllRooms") != "true" || q.Get("modifiedFrom") == "" {
		t.Errorf("query %v", q)
	}

	p := Posting{Seq: 4, Room: "101", Reservation: "CB1/CB1-1", Time: time.Unix(1798000000, 0), Kind: ChargeMinibar, Text: "Water", Article: "1450", Count: 2, Amount: 5000, Currency: "USD"}
	if err := d.Post(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	form, _ := url.ParseQuery(f.last("/postCustomItem")["form"].(string))
	if form.Get("reservationID") != "CB1" || form.Get("subReservationID") != "CB1-1" || form.Get("items[0][itemQuantity]") != "2" ||
		form.Get("items[0][itemPrice]") != "2.5" || form.Get("items[0][itemName]") != "Minibar Water" || form.Get("referenceID") != "dpbx-101-4-1798000000" {
		t.Errorf("form %v", form)
	}
	if err := d.Maid(context.Background(), "101", 2, ""); err != nil {
		t.Fatal(err)
	}
	form, _ = url.ParseQuery(f.last("/postHousekeepingStatus")["form"].(string))
	if form.Get("roomID") != "id101" || form.Get("roomCondition") != "dirty" {
		t.Errorf("housekeeping %v", form)
	}
	f.on("/postCustomItem", func(*http.Request, map[string]any) (int, any) {
		return 200, map[string]any{"success": false, "message": "reservation is checked out"}
	})
	if err := d.Post(context.Background(), p); !errors.Is(err, ErrRefused) {
		t.Errorf("a refused posting: %v", err)
	}
}

// TestApaleo gets a token, polls fake reservations, posts a charge to
// the guest folio and sets a unit condition.
func TestApaleo(t *testing.T) {
	f, base := newFakeAPI(t)
	tokens := 0
	f.on("/connect/token", func(r *http.Request, _ map[string]any) (int, any) {
		if id, secret, ok := r.BasicAuth(); !ok || id != "cid" || secret != "sec" {
			return 401, nil
		}
		tokens++
		return 200, map[string]any{"access_token": "tok", "expires_in": 3600}
	})
	auth := func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer tok" }
	f.on("/booking/v1/reservations", func(r *http.Request, _ map[string]any) (int, any) {
		if !auth(r) {
			return 401, nil
		}
		return 200, map[string]any{"count": 2, "reservations": []map[string]any{
			{"id": "MUC-1", "status": "InHouse", "unit": map[string]string{"id": "U101", "name": "101"},
				"primaryGuest": map[string]string{"firstName": "Ann", "lastName": "Lee", "preferredLanguage": "de"}},
			{"id": "MUC-2", "status": "Confirmed"},
		}}
	})
	f.on("/finance/v1/folios", func(r *http.Request, _ map[string]any) (int, any) {
		return 200, map[string]any{"folios": []map[string]any{
			{"id": "F-closed", "allowedActions": []string{"Reopen"}},
			{"id": "F-1", "allowedActions": []string{"AddPayment", "AddCharge"}},
		}}
	})
	var idem string
	f.on("/finance/v1/folio-actions/F-1/charges", func(r *http.Request, _ map[string]any) (int, any) {
		idem = r.Header.Get("Idempotency-Key")
		return 201, map[string]string{"id": "C1"}
	})
	f.on("/inventory/v1/units/U101", func(r *http.Request, _ map[string]any) (int, any) { return 204, nil })

	d, err := newApaleoDriver(Apaleo{URL: base, TokenURL: base + "/connect/token", ClientID: "cid", ClientSecret: "sec", PropertyID: "MUC"}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	got := events(t, d.cloudLink, d.poll)
	if len(got) != 1 || got[0].Room != "101" || got[0].Guest != (Guest{Name: "Ann Lee", Language: "DE", Reservation: "MUC-1"}) {
		t.Fatalf("events %+v", got)
	}
	q, _ := url.ParseQuery(f.queries["/booking/v1/reservations"][0])
	if q.Get("propertyIds") != "MUC" || q.Get("dateFilter") != "Modification" || q.Get("from") == "" || q.Get("to") == "" {
		t.Errorf("query %v", q)
	}
	p := Posting{Seq: 9, Room: "101", Reservation: "MUC-1", Time: time.Unix(1798000000, 0), Kind: ChargeCall, Number: "4989123", Talk: time.Minute, Amount: 450, Currency: "EUR"}
	if err := d.Post(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	b := f.last("/finance/v1/folio-actions/F-1/charges")
	if b["serviceType"] != "Other" || b["vatType"] != "Normal" || b["name"] != "Telephone 4989123 (1:00)" ||
		b["amount"].(map[string]any)["amount"] != 0.45 || idem != "dpbx-MUC-1-9-1798000000" {
		t.Errorf("charge %v, key %q", b, idem)
	}
	if err := d.Maid(context.Background(), "101", 3, ""); err != nil {
		t.Fatal(err)
	}
	patch := f.got["/inventory/v1/units/U101"]
	if len(patch) != 1 || patch[0]["form"] != `[{"op":"replace","path":"/condition","value":"CleanToBeInspected"}]` {
		t.Fatalf("patch %v", patch)
	}
	if tokens != 1 {
		t.Errorf("%d tokens, want 1", tokens)
	}
}

// TestCloudRun checks the poll loop: a failed poll leaves the link
// down, a good poll gives its events and then the link event, and the
// next poll asks again from a short time before the last one.
func TestCloudRun(t *testing.T) {
	c := newCloudLink("test", 0, slog.New(slog.DiscardHandler))
	c.every = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var sinces []time.Time
	var got []string
	polls := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.run(ctx, func(e Event) { mu.Lock(); got = append(got, e.Kind); mu.Unlock() },
			func(_ context.Context, since time.Time, track func(string, stay)) error {
				mu.Lock()
				defer mu.Unlock()
				polls++
				sinces = append(sinces, since)
				if polls == 1 {
					return io.ErrUnexpectedEOF
				}
				track("R1", stay{room: "101", guest: Guest{Reservation: "R1"}, in: true})
				if polls == 3 {
					cancel()
				}
				return nil
			})
	}()
	<-done
	if c.Alive() != true || len(got) != 2 || got[0] != EventCheckIn || got[1] != EventLink {
		t.Errorf("alive %v, events %v", c.Alive(), got)
	}
	if back := time.Since(sinces[2]); back < pollOverlap || back > pollOverlap+time.Second {
		t.Errorf("the third poll looks back %v, want the overlap after the good poll", back)
	}
	if d := time.Since(sinces[0]); d < firstLookBack-time.Minute {
		t.Errorf("the first poll looks back %v", d)
	}
}
