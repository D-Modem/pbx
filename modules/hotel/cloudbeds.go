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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/typed"
)

// Cloudbeds is the configuration of the link to Cloudbeds, through its
// API (version 1.3). D-PBX polls the reservations, posts the charges as
// custom items, and sets the housekeeping condition of the rooms.
type Cloudbeds struct {
	// URL is the API address; default
	// "https://api.cloudbeds.com/api/v1.3".
	URL string `json:"url"`
	// APIKey is the API key of the property ("cbat_...").
	APIKey string `json:"api_key"`
	// PropertyID is the property; empty for the property of the key.
	PropertyID string `json:"property_id"`
	// Poll is the seconds between two polls; default 30.
	Poll int `json:"poll"`
}

// cloudbedsTime is the form of the times in the queries of Cloudbeds.
const cloudbedsTime = "2006-01-02 15:04:05"

// cloudbedsDriver is the Cloudbeds link as a Driver.
type cloudbedsDriver struct {
	noWake
	*cloudLink
	cfg Cloudbeds

	mu      sync.Mutex
	roomIDs map[string]string // room name to room ID
}

func init() {
	RegisterDriver("cloudbeds", func(raw json.RawMessage, log *slog.Logger) (Driver, error) {
		var cfg Cloudbeds
		if err := typed.Decode(raw, &cfg); err != nil {
			return nil, err
		}
		return newCloudbedsDriver(cfg, log)
	})
}

// newCloudbedsDriver checks the configuration and makes the driver.
func newCloudbedsDriver(cfg Cloudbeds, log *slog.Logger) (*cloudbedsDriver, error) {
	if cfg.APIKey == "" {
		return nil, errors.New(`"api_key" is necessary`)
	}
	if cfg.URL == "" {
		cfg.URL = "https://api.cloudbeds.com/api/v1.3"
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return &cloudbedsDriver{cloudLink: newCloudLink("cloudbeds", cfg.Poll, log), cfg: cfg, roomIDs: map[string]string{}}, nil
}

// request sends one API request with the key. A GET sends the values in
// the query; a POST sends them as a form.
//
//   - out: the answer; its "success" field must be true.
func (d *cloudbedsDriver) request(ctx context.Context, method, op string, v url.Values, out any) error {
	if d.cfg.PropertyID != "" {
		v.Set("propertyID", d.cfg.PropertyID)
	}
	u, body := d.cfg.URL+"/"+op, ""
	if method == http.MethodGet {
		u += "?" + v.Encode()
	} else {
		body = v.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", d.cfg.APIKey)
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	var head struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	var raw json.RawMessage
	if err := d.do(req, &raw); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return err
	}
	if !head.Success {
		return fmt.Errorf("%w: Cloudbeds %s: %s", ErrRefused, op, head.Message)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// cloudbedsReservation is the part of a reservation that D-PBX reads.
type cloudbedsReservation struct {
	ReservationID string `json:"reservationID"`
	GuestName     string `json:"guestName"`
	Rooms         []struct {
		SubReservationID string `json:"subReservationID"`
		GuestName        string `json:"guestName"`
		RoomID           string `json:"roomID"`
		RoomName         string `json:"roomName"`
		RoomStatus       string `json:"roomStatus"`
	} `json:"rooms"`
}

// Run polls the reservations until ctx ends (Driver).
func (d *cloudbedsDriver) Run(ctx context.Context, handle func(Event)) {
	d.run(ctx, handle, d.poll)
}

// poll reads the reservations that changed since a time. Each room of
// a reservation is one stay: a reservation can have several rooms.
func (d *cloudbedsDriver) poll(ctx context.Context, since time.Time, track func(string, stay)) error {
	for page := 1; ; page++ {
		var out struct {
			Data  []cloudbedsReservation `json:"data"`
			Total int                    `json:"total"`
		}
		v := url.Values{"modifiedFrom": {since.UTC().Format(cloudbedsTime)}, "modifiedTo": {d.now().UTC().Format(cloudbedsTime)},
			"includeAllRooms": {"true"}, "pageNumber": {strconv.Itoa(page)}, "pageSize": {"100"}}
		if err := d.request(ctx, http.MethodGet, "getReservations", v, &out); err != nil {
			return err
		}
		for _, r := range out.Data {
			for _, rm := range r.Rooms {
				if rm.RoomID != "" && rm.RoomName != "" {
					d.mu.Lock()
					d.roomIDs[rm.RoomName] = rm.RoomID
					d.mu.Unlock()
				}
				// The reservation and the room: the posting needs both.
				key := r.ReservationID + "/" + rm.SubReservationID
				g := Guest{Name: cmp.Or(rm.GuestName, r.GuestName), Reservation: key}
				switch rm.RoomStatus {
				case "in_house":
					track(key, stay{room: rm.RoomName, guest: g, in: true})
				case "checked_out", "cancelled":
					track(key, stay{room: rm.RoomName, guest: Guest{Reservation: key}})
				}
			}
		}
		if len(out.Data) < 100 || page*100 >= out.Total {
			return nil
		}
	}
}

// Post adds the charge as a custom item of the reservation (Driver). The
// reference of the posting stops a second post of the same charge.
func (d *cloudbedsDriver) Post(ctx context.Context, p Posting) error {
	if p.Amount <= 0 {
		return fmt.Errorf(`%w: Cloudbeds needs a price: set "calls" to "pbx", and minibar prices`, ErrRefused)
	}
	reservation, sub, _ := strings.Cut(p.Reservation, "/")
	if reservation == "" {
		return fmt.Errorf("%w: the room has no Cloudbeds reservation", ErrRefused)
	}
	count := max(p.Count, 1)
	item := "dpbx-call"
	if p.Kind == ChargeMinibar {
		item = "dpbx-minibar-" + p.Article
	}
	v := url.Values{
		"reservationID":              {reservation},
		"referenceID":                {fmt.Sprintf("dpbx-%s-%d-%d", p.Room, p.Seq, p.Time.Unix())},
		"saleDate":                   {p.Time.UTC().Format(cloudbedsTime)},
		"items[0][appItemID]":        {item},
		"items[0][itemName]":         {postingName(p)},
		"items[0][itemQuantity]":     {strconv.Itoa(count)},
		"items[0][itemPrice]":        {strconv.FormatFloat(float64(p.Amount)/1000/float64(count), 'f', -1, 64)},
		"items[0][itemCategoryName]": {"Telephone"},
	}
	if sub != "" {
		v.Set("subReservationID", sub)
	}
	if p.Kind == ChargeMinibar {
		v.Set("items[0][itemCategoryName]", "Minibar")
	}
	return postError(d.request(ctx, http.MethodPost, "postCustomItem", v, nil))
}

// Maid sets the housekeeping condition of the room (Driver). Cloudbeds
// takes "inspected" only when the property has inspections.
func (d *cloudbedsDriver) Maid(ctx context.Context, room string, status int, _ string) error {
	d.mu.Lock()
	id := d.roomIDs[room]
	d.mu.Unlock()
	if id == "" {
		return fmt.Errorf("hotel: the Cloudbeds ID of room %s is not known yet", room)
	}
	return d.request(ctx, http.MethodPost, "postHousekeepingStatus", url.Values{"roomID": {id}, "roomCondition": {condition(status)}}, nil)
}
