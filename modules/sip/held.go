package sip

import (
	"context"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/jsonfile"
)

// Held messages: a MESSAGE to a local user whose phone is not
// registered waits in a JSON file (Config.MessageStore). D-PBX sends it
// when a phone of the user registers again. Without the file, the
// sender gets 480, as before.

// Limits of the held messages.
const (
	defaultMessageDays = 90  // days that a held message waits, when Config.MessageDays is 0
	maxHeldPerUser     = 100 // the oldest message of a user goes when a new one comes
)

// heldText is one message that waits for a phone.
type heldText struct {
	From string    `json:"from"`           // the user or number of the sender
	Name string    `json:"name,omitempty"` // the display name of the sender
	To   string    `json:"to"`             // the local user
	Type string    `json:"type,omitempty"` // the Content-Type; empty for text/plain
	Body string    `json:"body"`
	Time time.Time `json:"time"`
}

// heldTexts is the file of the held messages. Its zero value holds
// nothing.
type heldTexts struct {
	mu   sync.Mutex
	path string // "" for no file
	keep time.Duration
	list []heldText
}

// open reads the file of the held messages.
//
//   - path: the file; "" for none.
//   - days: the days that a message waits.
func (h *heldTexts) open(path string, days int) error {
	h.path, h.keep = path, time.Duration(days)*24*time.Hour
	if path == "" {
		return nil
	}
	return jsonfile.Read(path, &h.list)
}

// hold keeps a message for a phone that is not registered. It tells
// false if there is no file.
func (h *heldTexts) hold(t heldText) (bool, error) {
	if h.path == "" {
		return false, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked(time.Now())
	n := 0
	for _, m := range h.list {
		if m.To == t.To {
			n++
		}
	}
	if n >= maxHeldPerUser {
		for i, m := range h.list {
			if m.To == t.To {
				h.list = append(h.list[:i], h.list[i+1:]...) // the oldest of the user
				break
			}
		}
	}
	h.list = append(h.list, t)
	return true, jsonfile.Write(h.path, h.list)
}

// take removes and returns the messages of a user, the oldest first.
func (h *heldTexts) take(user string) ([]heldText, error) {
	if h.path == "" {
		return nil, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked(time.Now())
	var out, rest []heldText
	for _, m := range h.list {
		if m.To == user {
			out = append(out, m)
		} else {
			rest = append(rest, m)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	h.list = rest
	return out, jsonfile.Write(h.path, h.list)
}

// pruneLocked removes the messages that waited too long. The caller
// holds h.mu.
func (h *heldTexts) pruneLocked(now time.Time) {
	keep := h.list[:0]
	for _, m := range h.list {
		if now.Sub(m.Time) < h.keep {
			keep = append(keep, m)
		}
	}
	clear(h.list[len(keep):])
	h.list = keep
}

// holdText keeps a message for a local user whose phone is not
// registered. It tells if the message waits now.
func (c *Channel) holdText(t heldText) bool {
	t.Time = time.Now()
	ok, err := c.held.hold(t)
	if err != nil {
		c.log.Warn("sip: keep a message", "to", t.To, "err", err)
	}
	return ok
}

// deliverHeld sends the held messages of a user to the phone that just
// registered. A message that the phone does not take waits again.
func (c *Channel) deliverHeld(user string) {
	list, err := c.held.take(user)
	if err != nil {
		c.log.Warn("sip: read the held messages", "user", user, "err", err)
	}
	for i, m := range list {
		ctx, cancel := context.WithTimeout(context.Background(), textTimeout)
		code, _ := c.relay(ctx, m.From, m.Name, m.To, m.Type, []byte(m.Body))
		cancel()
		if code/100 != 2 {
			for _, r := range list[i:] {
				if _, err := c.held.hold(r); err != nil {
					c.log.Warn("sip: keep a message", "to", r.To, "err", err)
				}
			}
			c.log.Info("sip: held messages wait again", "user", user, "count", len(list)-i, "status", code)
			return
		}
	}
	if len(list) > 0 {
		c.log.Info("sip: held messages sent", "user", user, "count", len(list))
	}
}
