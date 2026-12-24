package hotel

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// Apaleo is the configuration of the link to Apaleo, through its API
// with an OAuth client (client credentials). D-PBX polls the
// reservations, posts the charges to the guest folio, and sets the
// condition of the units (rooms).
//
// The client needs the scopes reservations.read, folios.read,
// charges.create and units.manage.
type Apaleo struct {
	// URL is the API address; default "https://api.apaleo.com".
	URL string `json:"url"`
	// TokenURL is the token address; default
	// "https://identity.apaleo.com/connect/token".
	TokenURL string `json:"token_url"`
	// ClientID and ClientSecret are the OAuth client.
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// PropertyID is the property, for example "MUC".
	PropertyID string `json:"property_id"`
	// ServiceType and VATType are the accounting of the charges;
	// default "Other" and "Normal".
	ServiceType string `json:"service_type"`
	VATType     string `json:"vat_type"`
	// SubAccountID is the revenue sub-account of the charges; empty
	// for the default of the service type.
	SubAccountID string `json:"sub_account_id"`
	// Poll is the seconds between two polls; default 30.
	Poll int `json:"poll"`
}

// apaleoDriver is the Apaleo link as a Driver.
type apaleoDriver struct {
	noWake
	*cloudLink
	cfg Apaleo

	mu      sync.Mutex
	token   string
	expires time.Time
	unitIDs map[string]string // room name to unit ID
}

func init() {
	RegisterDriver("apaleo", func(raw json.RawMessage, log *slog.Logger) (Driver, error) {
		var cfg Apaleo
		if err := typed.Decode(raw, &cfg); err != nil {
			return nil, err
		}
		return newApaleoDriver(cfg, log)
	})
}

// newApaleoDriver checks the configuration and makes the driver.
func newApaleoDriver(cfg Apaleo, log *slog.Logger) (*apaleoDriver, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.PropertyID == "" {
		return nil, errors.New(`"client_id", "client_secret" and "property_id" are necessary`)
	}
	cfg.URL = strings.TrimRight(cmp.Or(cfg.URL, "https://api.apaleo.com"), "/")
	cfg.TokenURL = cmp.Or(cfg.TokenURL, "https://identity.apaleo.com/connect/token")
	cfg.ServiceType = cmp.Or(cfg.ServiceType, "Other")
	cfg.VATType = cmp.Or(cfg.VATType, "Normal")
	return &apaleoDriver{cloudLink: newCloudLink("apaleo", cfg.Poll, log), cfg: cfg, unitIDs: map[string]string{}}, nil
}

// bearer returns an access token, and gets a new one a minute before
// the old one expires.
func (d *apaleoDriver) bearer(ctx context.Context) (string, error) {
	d.mu.Lock()
	tok, exp := d.token, d.expires
	d.mu.Unlock()
	if tok != "" && d.now().Before(exp) {
		return tok, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.cfg.TokenURL, strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(url.QueryEscape(d.cfg.ClientID), url.QueryEscape(d.cfg.ClientSecret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := d.do(req, &out); err != nil {
		return "", fmt.Errorf("apaleo token: %w", err)
	}
	if out.AccessToken == "" {
		return "", errors.New("apaleo token: no access_token")
	}
	d.mu.Lock()
	d.token, d.expires = out.AccessToken, d.now().Add(time.Duration(out.ExpiresIn)*time.Second-time.Minute)
	d.mu.Unlock()
	return out.AccessToken, nil
}

// request sends one API request with the token.
//
//   - in: the JSON body; nil for none.
//   - header: more header fields; nil for none.
func (d *apaleoDriver) request(ctx context.Context, method, path string, in any, header http.Header, out any) error {
	tok, err := d.bearer(ctx)
	if err != nil {
		return err
	}
	h := http.Header{"Authorization": {"Bearer " + tok}}
	for k, v := range header {
		h[k] = v
	}
	if method == http.MethodGet {
		req, err := http.NewRequestWithContext(ctx, method, d.cfg.URL+path, nil)
		if err != nil {
			return err
		}
		req.Header = h
		return d.do(req, out)
	}
	return d.sendJSON(ctx, method, d.cfg.URL+path, h, in, out)
}

// apaleoReservation is the part of a reservation that D-PBX reads.
type apaleoReservation struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Unit   *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"unit"`
	PrimaryGuest *struct {
		FirstName         string `json:"firstName"`
		LastName          string `json:"lastName"`
		PreferredLanguage string `json:"preferredLanguage"`
	} `json:"primaryGuest"`
}

// Run polls the reservations until ctx ends (Driver).
func (d *apaleoDriver) Run(ctx context.Context, handle func(Event)) {
	d.run(ctx, handle, d.poll)
}

// poll reads the reservations of the property that changed since a
// time. A page with no items is the end (HTTP 204).
func (d *apaleoDriver) poll(ctx context.Context, since time.Time, track func(string, stay)) error {
	for page := 1; ; page++ {
		q := url.Values{"propertyIds": {d.cfg.PropertyID}, "dateFilter": {"Modification"},
			"from": {since.UTC().Format(time.RFC3339)}, "to": {d.now().UTC().Format(time.RFC3339)},
			"pageNumber": {strconv.Itoa(page)}, "pageSize": {"500"}}
		var out struct {
			Reservations []apaleoReservation `json:"reservations"`
		}
		if err := d.request(ctx, http.MethodGet, "/booking/v1/reservations?"+q.Encode(), nil, nil, &out); err != nil {
			return err
		}
		for _, r := range out.Reservations {
			room := ""
			if r.Unit != nil {
				room = r.Unit.Name
				d.mu.Lock()
				d.unitIDs[r.Unit.Name] = r.Unit.ID
				d.mu.Unlock()
			}
			g := Guest{Reservation: r.ID}
			if pg := r.PrimaryGuest; pg != nil {
				g.Name, g.Language = strings.TrimSpace(pg.FirstName+" "+pg.LastName), strings.ToUpper(pg.PreferredLanguage)
			}
			switch r.Status {
			case "InHouse":
				track(r.ID, stay{room: room, guest: g, in: true})
			case "CheckedOut", "Canceled", "NoShow":
				track(r.ID, stay{room: room, guest: Guest{Reservation: r.ID}})
			}
		}
		if len(out.Reservations) < 500 {
			return nil
		}
	}
}

// Post adds the charge to the guest folio of the reservation (Driver).
// The idempotency key stops a second post of the same charge.
func (d *apaleoDriver) Post(ctx context.Context, p Posting) error {
	if p.Amount <= 0 {
		return fmt.Errorf(`%w: Apaleo needs a price: set "calls" to "pbx", and minibar prices`, ErrRefused)
	}
	if p.Reservation == "" {
		return fmt.Errorf("%w: the room has no Apaleo reservation", ErrRefused)
	}
	folio, err := d.folio(ctx, p.Reservation)
	if err != nil {
		return postError(err)
	}
	in := map[string]any{
		"serviceType": d.cfg.ServiceType, "vatType": d.cfg.VATType, "name": postingName(p),
		"amount":   map[string]any{"amount": float64(p.Amount) / 1000, "currency": p.Currency},
		"receipt":  "D-PBX " + strconv.Itoa(p.Seq),
		"quantity": 1,
	}
	if d.cfg.SubAccountID != "" {
		in["subAccountId"] = d.cfg.SubAccountID
	}
	key := http.Header{"Idempotency-Key": {fmt.Sprintf("dpbx-%s-%d-%d", p.Reservation, p.Seq, p.Time.Unix())}}
	return postError(d.request(ctx, http.MethodPost, "/finance/v1/folio-actions/"+url.PathEscape(folio)+"/charges", in, key, nil))
}

// folio returns the guest folio of a reservation that takes charges.
func (d *apaleoDriver) folio(ctx context.Context, reservation string) (string, error) {
	q := url.Values{"reservationIds": {reservation}, "type": {"Guest"}, "expand": {"allowedActions"}}
	var out struct {
		Folios []struct {
			ID             string   `json:"id"`
			AllowedActions []string `json:"allowedActions"`
		} `json:"folios"`
	}
	if err := d.request(ctx, http.MethodGet, "/finance/v1/folios?"+q.Encode(), nil, nil, &out); err != nil {
		return "", err
	}
	for _, f := range out.Folios {
		if slices.Contains(f.AllowedActions, "AddCharge") {
			return f.ID, nil
		}
	}
	return "", fmt.Errorf("%w: reservation %s has no open guest folio", ErrRefused, reservation)
}

// Maid sets the condition of the unit (Driver): Dirty, CleanToBeInspected
// for clean, or Clean for inspected.
func (d *apaleoDriver) Maid(ctx context.Context, room string, status int, _ string) error {
	d.mu.Lock()
	id := d.unitIDs[room]
	d.mu.Unlock()
	if id == "" {
		return fmt.Errorf("hotel: the Apaleo unit of room %s is not known yet", room)
	}
	cond := map[string]string{condDirty: "Dirty", condClean: "CleanToBeInspected", condInspected: "Clean"}[condition(status)]
	patch := []map[string]string{{"op": "replace", "path": "/condition", "value": cond}}
	return d.request(ctx, http.MethodPatch, "/inventory/v1/units/"+url.PathEscape(id), patch, nil, nil)
}
