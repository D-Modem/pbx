package hotel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// A cloud PMS has an HTTP API and no link that pushes changes. Its
// driver polls the reservations that changed, and cloudLink turns them
// into events. The drivers (mews.go, cloudbeds.go, apaleo.go) only
// know the requests and the fields of their API.

// The defaults of a cloud driver.
const (
	defaultPoll   = 30 * time.Second
	pollOverlap   = 2 * time.Minute // each poll asks again for this time before the last poll: a change can show late
	firstLookBack = 24 * time.Hour  // the first poll after a start: the changes of the last day
	httpTimeout   = 30 * time.Second
	maxBody       = 16 << 20 // the largest answer that a driver reads
)

// Maid statuses of a cloud PMS: most have dirty, clean and inspected.
const (
	condDirty     = "dirty"
	condClean     = "clean"
	condInspected = "inspected"
)

// condition returns the housekeeping condition of a maid status (1 to
// 6, see MaidText).
func condition(status int) string {
	switch status {
	case 1, 2:
		return condDirty
	case 5, 6:
		return condInspected
	}
	return condClean
}

// stay is one guest in one room, as the last poll saw it.
type stay struct {
	room  string
	guest Guest
	in    bool
}

// cloudLink polls a cloud PMS and keeps what it saw.
type cloudLink struct {
	name   string // the driver, for the log
	every  time.Duration
	client *http.Client
	log    *slog.Logger
	now    func() time.Time // time.Now; tests change it

	alive atomic.Bool
	last  time.Time // the start of the last poll that worked; only run uses it

	mu    sync.Mutex
	stays map[string]stay // by the key of the driver, for example the reservation
}

// newCloudLink makes the polling part of a driver.
//
//   - poll: the seconds between two polls; 0 for the default.
func newCloudLink(name string, poll int, log *slog.Logger) *cloudLink {
	every := defaultPoll
	if poll > 0 {
		every = time.Duration(poll) * time.Second
	}
	return &cloudLink{name: name, every: every, client: &http.Client{Timeout: httpTimeout}, log: log,
		now: time.Now, stays: map[string]stay{}}
}

// Alive tells if the last poll worked (Driver).
func (c *cloudLink) Alive() bool { return c.alive.Load() }

// run calls poll at each interval until ctx ends. poll gets the start
// of the time to ask for, and gives its stays to track.
func (c *cloudLink) run(ctx context.Context, handle func(Event), poll func(ctx context.Context, since time.Time, track func(key string, s stay)) error) {
	for {
		start := c.now()
		since := start.Add(-firstLookBack)
		if !c.last.IsZero() {
			since = c.last.Add(-pollOverlap)
		}
		var events []Event
		err := poll(ctx, since, func(key string, s stay) { events = append(events, c.track(key, s)...) })
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if c.alive.Swap(false) {
				c.log.Warn("hotel: the PMS does not answer", "pms", c.name, "err", err)
			}
		} else {
			c.last = start
			for _, e := range events {
				handle(e)
			}
			if !c.alive.Swap(true) {
				c.log.Info("hotel: the link to the PMS is active", "pms", c.name)
				handle(Event{Kind: EventLink})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.every):
		}
	}
}

// track compares a stay with the last poll, and returns the events of
// the change: a check-in, a room move, or a check-out. A stay that did
// not change gives no event.
//
//   - key: the stay, for example the reservation.
//   - s: the stay now. A stay that is not in and was not seen gives a
//     check-out with its reservation, so that a check-out while D-PBX
//     was down is not lost: the app checks out only the room of that
//     reservation.
func (c *cloudLink) track(key string, s stay) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	old, seen := c.stays[key]
	if seen && old == s {
		return nil
	}
	switch {
	case !s.in:
		delete(c.stays, key)
		room := s.room
		if seen && old.in {
			room = old.room
		} else if seen {
			return nil
		}
		if room == "" {
			return nil
		}
		return []Event{{Kind: EventCheckOut, Room: room, Guest: Guest{Reservation: s.guest.Reservation}}}
	case s.room == "":
		return nil // in, with no room yet
	}
	c.stays[key] = s
	if seen && old.in && old.room != s.room {
		return []Event{{Kind: EventChange, Room: s.room, From: old.room, Guest: s.guest}}
	}
	return []Event{{Kind: EventCheckIn, Room: s.room, Guest: s.guest}}
}

// httpError is an HTTP answer that is not a success.
type httpError struct {
	code int
	body string
}

func (e *httpError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.code, e.body) }

// refused tells if an error is an answer that a new try does not
// change: an HTTP 4xx other than 408 and 429.
func refused(err error) bool {
	var h *httpError
	return errors.As(err, &h) && h.code >= 400 && h.code < 500 && h.code != 408 && h.code != 429
}

// postError returns the error of Post: ErrRefused for an answer that a
// new try does not change, else err.
func postError(err error) error {
	if refused(err) {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return err
}

// do sends a request and reads its JSON answer into out (nil: no
// answer is read). An answer with no body (204) leaves out unchanged.
func (c *cloudLink) do(req *http.Request, out any) error {
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &httpError{code: res.StatusCode, body: string(bytes.TrimSpace(body[:min(len(body), 300)]))}
	}
	if out == nil || len(body) == 0 {
		return nil
	}
	return json.Unmarshal(body, out)
}

// postJSON sends a JSON body with POST and reads the JSON answer.
//
//   - header: more header fields; nil for none.
func (c *cloudLink) postJSON(ctx context.Context, url string, header http.Header, in, out any) error {
	return c.sendJSON(ctx, http.MethodPost, url, header, in, out)
}

// sendJSON sends a JSON body and reads the JSON answer.
//
//   - header: more header fields; nil for none.
func (c *cloudLink) sendJSON(ctx context.Context, method, url string, header http.Header, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, out)
}
