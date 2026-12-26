// Package webhook sends the call events of D-PBX to other programs by
// HTTP POST. Each webhook has its own queue and sender, so a slow or
// broken receiver never delays the calls or the other webhooks.
//
// The body is the JSON of one api.Event. With a secret, the header
// X-DPBX-Signature has "sha256=" and the hex HMAC-SHA256 of the body.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/system/api"
)

// Config is one item of the "webhooks" list of the configuration file.
type Config struct {
	// URL gets the events (http or https).
	URL string `json:"url"`
	// Events are the event types to send; empty: all.
	Events []string `json:"events"`
	// Secret signs the body (X-DPBX-Signature). Empty: no signature.
	Secret string `json:"secret"`
	// Timeout is the time of one POST in seconds; default 5.
	Timeout int `json:"timeout"`
	// Queue is the number of events that wait to be sent; default 256.
	// When the queue is full, new events are lost.
	Queue int `json:"queue"`
}

// EventTypes are the event types that a webhook can get.
var EventTypes = []string{"call.start", "call.end", "reminder.result", "call.transcript", "call.analytics", "call.analytics_alert", "hotel.room", "voicemail.message", "emergency.call", "alert.sent", "queue.survey", "queue.survey_low", "espa.call", "alarm.raise", "alarm.change", "alarm.clear", "alarm.ack"}

// retries are the waits before the second and the third try of a POST.
var retries = []time.Duration{time.Second, 5 * time.Second}

// Validate checks the configuration of a webhook.
func (c Config) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !urlShape.MatchString(c.URL) {
		return fmt.Errorf("webhook %q: the url must be http or https, with no user name or password", c.URL)
	}
	for _, e := range c.Events {
		if !slices.Contains(EventTypes, e) {
			return fmt.Errorf("webhook %q: unknown event %q", c.URL, e)
		}
	}
	if c.Timeout < 0 || c.Queue < 0 {
		return fmt.Errorf("webhook %q: timeout and queue must not be negative", c.URL)
	}
	return nil
}

// Hook is the sender of one webhook.
type Hook struct {
	cfg    Config
	client *http.Client
	log    *slog.Logger
	// Sent, Failed and Lost count the events: sent with a 2xx answer,
	// not sent after all tries, and lost because the queue was full.
	Sent, Failed, Lost atomic.Int64
}

// Start sends the events of hub to each webhook until ctx ends. It
// returns the senders, for their counters, and a function that waits
// for their end.
//
//   - ctx: the life of the senders.
//   - hub: the call events.
//   - cfgs: the webhooks; each must be valid.
//   - log: the log.
func Start(ctx context.Context, hub *api.Hub, cfgs []Config, log *slog.Logger) ([]*Hook, func()) {
	var wg sync.WaitGroup
	hooks := make([]*Hook, 0, len(cfgs))
	for _, c := range cfgs {
		if c.Timeout == 0 {
			c.Timeout = 5
		}
		if c.Queue == 0 {
			c.Queue = 256
		}
		h := &Hook{cfg: c, log: log, client: &http.Client{Timeout: time.Duration(c.Timeout) * time.Second}}
		hooks = append(hooks, h)
		ch, done := hub.Subscribe(c.Queue, &h.Lost)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer done()
			h.run(ctx, ch)
		}()
	}
	return hooks, wg.Wait
}

// run sends each event of ch that the webhook wants, one at a time.
//
//   - ctx: the life of the sender.
//   - ch: the events.
func (h *Hook) run(ctx context.Context, ch <-chan Event) {
	var lost int64
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-ch:
			if n := h.Lost.Load(); n != lost {
				h.log.Warn("webhook: the queue was full; events are lost", "url", h.cfg.URL, "lost", n-lost)
				lost = n
			}
			if len(h.cfg.Events) > 0 && !slices.Contains(h.cfg.Events, e.Type) {
				continue
			}
			if err := h.deliver(ctx, e); err != nil {
				h.Failed.Add(1)
				h.log.Warn("webhook: the event was not sent", "url", h.cfg.URL, "event", e.Type, "err", err)
			} else {
				h.Sent.Add(1)
			}
		}
	}
}

// Event is an event of the hub.
type Event = api.Event

// deliver posts one event, with up to three tries.
//
//   - ctx: stops the waits between the tries.
//   - e: the event.
func (h *Hook) deliver(ctx context.Context, e Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	header := http.Header{"X-Dpbx-Event": {e.Type}, "X-Dpbx-Delivery": {deliveryID()}}
	if h.cfg.Secret != "" {
		header.Set("X-DPBX-Signature", Sign(h.cfg.Secret, body))
	}
	return Post(ctx, h.client, h.cfg.URL, header, body)
}

// Post sends a JSON body by HTTP POST, with up to three tries. A 4xx
// answer other than 408 and 429 stops the tries: the receiver refuses
// the body. Chat alerts use it too.
//
//   - ctx: the life of the requests and of the waits between them.
//   - client: the HTTP client, with its timeout.
//   - url: the receiver.
//   - header: more header fields, the same for each try; nil for none.
//   - body: the JSON.
func Post(ctx context.Context, client *http.Client, url string, header http.Header, body []byte) error {
	for try := 0; ; try++ {
		retry, err := post(ctx, client, url, header, body)
		if err == nil || !retry || try == len(retries) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(retries[try]):
		}
	}
}

// post sends the body once. It tells if a new try can help. It refuses
// a URL that is not http or https, or that has a user name or password.
func post(ctx context.Context, client *http.Client, url string, header http.Header, body []byte) (bool, error) {
	if !urlShape.MatchString(url) {
		return false, fmt.Errorf("the url %q is not http or https, or has a user name", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "D-PBX webhook")
	resp, err := client.Do(req)
	if err != nil {
		return true, err
	}
	resp.Body.Close()
	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		return false, nil
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		return true, fmt.Errorf("HTTP %d", c)
	default:
		return false, fmt.Errorf("HTTP %d", c)
	}
}

// Sign returns the value of X-DPBX-Signature for a body: "sha256="
// and the hex HMAC-SHA256 of the body with the secret. A receiver
// computes the same value and compares the two with a constant-time
// compare.
//
//   - secret: the secret of the webhook.
//   - body: the body of the request.
func Sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// deliveryID returns a random ID for X-DPBX-Delivery.
func deliveryID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}
