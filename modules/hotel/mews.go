package hotel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// Mews is the configuration of the link to Mews, through its Connector
// API. D-PBX polls the reservations, posts the charges as orders, and
// sets the housekeeping state of the rooms.
type Mews struct {
	// URL is the platform address; default "https://api.mews.com".
	// The demo is "https://api.mews-demo.com".
	URL string `json:"url"`
	// ClientToken is the token of the integration, from Mews.
	ClientToken string `json:"client_token"`
	// AccessToken is the token of the property.
	AccessToken string `json:"access_token"`
	// ServiceID is the service that gets the charges, for example a
	// "Telephone" additional service (services/getAll).
	ServiceID string `json:"service_id"`
	// TaxCode is the tax rate code of the charges, for example "US-DC-G".
	TaxCode string `json:"tax_code"`
	// Poll is the seconds between two polls; default 30.
	Poll int `json:"poll"`
}

// mewsClient is the name of D-PBX for Mews (the Client field).
const mewsClient = "D-PBX 1.0"

// mewsDriver is the Mews link as a Driver.
type mewsDriver struct {
	noWake
	*cloudLink
	cfg Mews

	mu       sync.Mutex
	net      bool              // the property has net prices (Enterprise.Pricing)
	priced   bool              // configuration/get told the pricing
	rooms    map[string]string // resource ID to room name
	roomIDs  map[string]string // room name to resource ID
	accounts map[string]string // reservation ID to the account of the guest
}

func init() {
	RegisterDriver("mews", func(raw json.RawMessage, log *slog.Logger) (Driver, error) {
		var cfg Mews
		if err := typed.Decode(raw, &cfg); err != nil {
			return nil, err
		}
		return newMewsDriver(cfg, log)
	})
}

// newMewsDriver checks the configuration and makes the driver.
func newMewsDriver(cfg Mews, log *slog.Logger) (*mewsDriver, error) {
	if cfg.ClientToken == "" || cfg.AccessToken == "" {
		return nil, errors.New(`"client_token" and "access_token" are necessary`)
	}
	if cfg.URL == "" {
		cfg.URL = "https://api.mews.com"
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &mewsDriver{cloudLink: newCloudLink("mews", cfg.Poll, log), cfg: cfg,
		rooms: map[string]string{}, roomIDs: map[string]string{}, accounts: map[string]string{}}, nil
}

// call sends one Connector API request. The tokens go in the body.
//
//   - op: the operation, for example "reservations/getAll/2023-06-06".
//   - in: the other fields of the request.
func (d *mewsDriver) call(ctx context.Context, op string, in map[string]any, out any) error {
	in["ClientToken"], in["AccessToken"], in["Client"] = d.cfg.ClientToken, d.cfg.AccessToken, mewsClient
	return d.postJSON(ctx, d.cfg.URL+"/api/connector/v1/"+op, nil, in, out)
}

// mewsReservation is the part of a reservation that D-PBX reads.
type mewsReservation struct {
	ID                 string
	AccountID          string `json:"AccountId"`
	State              string
	AssignedResourceID string `json:"AssignedResourceId"`
}

// Run polls the reservations until ctx ends (Driver).
func (d *mewsDriver) Run(ctx context.Context, handle func(Event)) {
	d.run(ctx, handle, d.poll)
}

// poll reads the reservations that changed since a time.
func (d *mewsDriver) poll(ctx context.Context, since time.Time, track func(string, stay)) error {
	if err := d.pricing(ctx); err != nil {
		return err
	}
	var all []mewsReservation
	var cursor *string
	for {
		var out struct {
			Reservations []mewsReservation
			Cursor       *string
		}
		err := d.call(ctx, "reservations/getAll/2023-06-06", map[string]any{
			"UpdatedUtc": map[string]string{"StartUtc": utc(since), "EndUtc": utc(d.now())},
			"Limitation": map[string]any{"Count": 1000, "Cursor": cursor},
		}, &out)
		if err != nil {
			return err
		}
		all = append(all, out.Reservations...)
		if out.Cursor == nil || len(out.Reservations) < 1000 {
			break
		}
		cursor = out.Cursor
	}
	guests, err := d.lookup(ctx, all)
	if err != nil {
		return err
	}
	for _, r := range all {
		d.mu.Lock()
		room := d.rooms[r.AssignedResourceID]
		d.accounts[r.ID] = r.AccountID
		d.mu.Unlock()
		g := guests[r.AccountID]
		g.Reservation = r.ID
		switch r.State {
		case "Started":
			track(r.ID, stay{room: room, guest: g, in: true})
		case "Processed", "Canceled":
			track(r.ID, stay{room: room, guest: Guest{Reservation: r.ID}})
		}
	}
	return nil
}

// pricing asks once if the property has gross or net prices.
func (d *mewsDriver) pricing(ctx context.Context) error {
	d.mu.Lock()
	done := d.priced
	d.mu.Unlock()
	if done {
		return nil
	}
	var out struct{ Enterprise struct{ Pricing string } }
	if err := d.call(ctx, "configuration/get", map[string]any{}, &out); err != nil {
		return err
	}
	d.mu.Lock()
	d.net, d.priced = out.Enterprise.Pricing == "Net", true
	d.mu.Unlock()
	return nil
}

// lookup reads the room names and the guests of reservations that are
// not known yet. It returns the guests by account.
func (d *mewsDriver) lookup(ctx context.Context, rs []mewsReservation) (map[string]Guest, error) {
	var resources, accounts []string
	d.mu.Lock()
	for _, r := range rs {
		if _, ok := d.rooms[r.AssignedResourceID]; !ok && r.AssignedResourceID != "" {
			resources = append(resources, r.AssignedResourceID)
		}
		if r.AccountID != "" && r.State == "Started" {
			accounts = append(accounts, r.AccountID)
		}
	}
	d.mu.Unlock()
	if err := d.resources(ctx, map[string]any{"ResourceIds": unique(resources)}, len(resources)); err != nil {
		return nil, err
	}
	guests := map[string]Guest{}
	for chunk := range chunks(unique(accounts), 1000) {
		var out struct {
			Customers []struct {
				ID                    string `json:"Id"`
				FirstName, LastName   string
				LanguageCode          string
				PreferredLanguageCode string
			}
		}
		err := d.call(ctx, "customers/getAll", map[string]any{"CustomerIds": chunk,
			"Extent": map[string]bool{"Customers": true}, "Limitation": map[string]int{"Count": len(chunk)}}, &out)
		if err != nil {
			return nil, err
		}
		for _, c := range out.Customers {
			lang := c.PreferredLanguageCode
			if lang == "" {
				lang = c.LanguageCode
			}
			lang, _, _ = strings.Cut(lang, "-") // "en-GB" is "EN", as FIAS has it
			guests[c.ID] = Guest{Name: strings.TrimSpace(c.FirstName + " " + c.LastName), Language: strings.ToUpper(lang)}
		}
	}
	return guests, nil
}

// resources reads resources by a filter into the room maps.
//
//   - n: the number of resources that the filter asks for; 0 sends no
//     request.
func (d *mewsDriver) resources(ctx context.Context, filter map[string]any, n int) error {
	if n == 0 {
		return nil
	}
	filter["Extent"] = map[string]bool{"Resources": true}
	filter["Limitation"] = map[string]int{"Count": min(n, 1000)}
	var out struct {
		Resources []struct {
			ID   string `json:"Id"`
			Name string
		}
	}
	if err := d.call(ctx, "resources/getAll", filter, &out); err != nil {
		return err
	}
	d.mu.Lock()
	for _, r := range out.Resources {
		d.rooms[r.ID], d.roomIDs[r.Name] = r.Name, r.ID
	}
	d.mu.Unlock()
	return nil
}

// Post adds the charge as an order of the guest (Driver). Mews has no
// price of its own for a call, so a posting with no amount is refused.
func (d *mewsDriver) Post(ctx context.Context, p Posting) error {
	if p.Amount <= 0 {
		return fmt.Errorf(`%w: Mews needs a price: set "calls" to "pbx", and minibar prices`, ErrRefused)
	}
	if d.cfg.ServiceID == "" || d.cfg.TaxCode == "" {
		return fmt.Errorf(`%w: "service_id" and "tax_code" are necessary to post charges to Mews`, ErrRefused)
	}
	account, err := d.account(ctx, p.Reservation)
	if err != nil {
		return err
	}
	count := max(p.Count, 1)
	amount := map[string]any{"Currency": p.Currency, "TaxCodes": []string{d.cfg.TaxCode}}
	d.mu.Lock()
	value := "GrossValue"
	if d.net {
		value = "NetValue"
	}
	d.mu.Unlock()
	amount[value] = float64(p.Amount) / 1000 / float64(count)
	in := map[string]any{
		"ServiceId": d.cfg.ServiceID, "AccountId": account, "LinkedReservationId": p.Reservation,
		"Items":          []map[string]any{{"Name": postingName(p), "UnitCount": count, "UnitAmount": amount}},
		"ConsumptionUtc": utc(p.Time),
		"Notes":          fmt.Sprintf("D-PBX posting %d, room %s", p.Seq, p.Room),
	}
	return postError(d.call(ctx, "orders/add", in, nil))
}

// account returns the account of the guest of a reservation.
func (d *mewsDriver) account(ctx context.Context, reservation string) (string, error) {
	if reservation == "" {
		return "", fmt.Errorf("%w: the room has no Mews reservation", ErrRefused)
	}
	d.mu.Lock()
	a := d.accounts[reservation]
	d.mu.Unlock()
	if a != "" {
		return a, nil
	}
	var out struct{ Reservations []mewsReservation }
	err := d.call(ctx, "reservations/getAll/2023-06-06", map[string]any{"ReservationIds": []string{reservation},
		"Limitation": map[string]int{"Count": 1}}, &out)
	if err != nil {
		return "", err
	}
	if len(out.Reservations) == 0 || out.Reservations[0].AccountID == "" {
		return "", fmt.Errorf("%w: no Mews reservation %s", ErrRefused, reservation)
	}
	d.mu.Lock()
	d.accounts[reservation] = out.Reservations[0].AccountID
	d.mu.Unlock()
	return out.Reservations[0].AccountID, nil
}

// Maid sets the state of the room: Dirty, Clean or Inspected (Driver).
func (d *mewsDriver) Maid(ctx context.Context, room string, status int, _ string) error {
	d.mu.Lock()
	id := d.roomIDs[room]
	d.mu.Unlock()
	if id == "" {
		if err := d.resources(ctx, map[string]any{"Names": []string{room}}, 1); err != nil {
			return err
		}
		d.mu.Lock()
		id = d.roomIDs[room]
		d.mu.Unlock()
		if id == "" {
			return fmt.Errorf("hotel: Mews has no room %s", room)
		}
	}
	state := map[string]string{condDirty: "Dirty", condClean: "Clean", condInspected: "Inspected"}[condition(status)]
	return d.call(ctx, "resources/update", map[string]any{"ResourceUpdates": []map[string]any{
		{"ResourceId": id, "State": map[string]string{"Value": state}}}}, nil)
}

// postingName returns the text of a charge on the bill, for example
// "Telephone 15551234567 (3:45)" or "Minibar Water".
func postingName(p Posting) string {
	if p.Kind == ChargeMinibar {
		return "Minibar " + p.Text
	}
	secs := int(p.Talk.Round(time.Second) / time.Second)
	return fmt.Sprintf("Telephone %s (%d:%02d)", p.Number, secs/60, secs%60)
}

// utc returns a time in the ISO 8601 form of the APIs, in UTC.
func utc(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// unique returns the strings with no repeats, in their first order.
func unique(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// chunks gives the parts of xs with at most n items each.
func chunks(xs []string, n int) func(func([]string) bool) {
	return func(yield func([]string) bool) {
		for len(xs) > 0 {
			k := min(n, len(xs))
			if !yield(xs[:k]) {
				return
			}
			xs = xs[k:]
		}
	}
}
