package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// Event is one call event of the stream.
type Event struct {
	Type string    `json:"type"` // "call.start", "call.end" or the type of an app event, for example "reminder.result"
	Time time.Time `json:"time"`
	// Call is set on "call.start".
	Call *Call `json:"call,omitempty"`
	// Record is set on "call.end": the call record.
	Record *Record `json:"record,omitempty"`
	// Data is set on an app event (module.EventSink).
	Data any `json:"data,omitempty"`
}

// Record is a call record in the JSON of the API.
type Record struct {
	ID          string     `json:"id"`
	Src         string     `json:"src"`
	Dst         string     `json:"dst"`
	Trunk       string     `json:"trunk,omitempty"`
	Context     string     `json:"context"`
	App         string     `json:"app"`
	Peer        string     `json:"peer,omitempty"`
	Mode        string     `json:"mode"`
	Disposition string     `json:"disposition"`
	Cause       int        `json:"cause"`
	Recording   string     `json:"recording,omitempty"`
	Started     time.Time  `json:"started"`
	Answered    *time.Time `json:"answered,omitempty"`
	Ended       time.Time  `json:"ended"`
	Quality     *Quality   `json:"quality,omitempty"`      // from the caller
	PeerQuality *Quality   `json:"peer_quality,omitempty"` // from the peer that answered
}

// Quality is the media quality of one leg in the JSON of the API.
type Quality struct {
	Received uint64  `json:"received"`
	Lost     int64   `json:"lost"`
	JitterMS int64   `json:"jitter_ms"`
	MOS      float64 `json:"mos,omitempty"` // absent for a data call
}

// qualityOf returns the JSON of a quality; nil if not known.
func qualityOf(q module.MediaQuality) *Quality {
	if !q.Known() {
		return nil
	}
	return &Quality{Received: q.Received, Lost: q.Lost, JitterMS: q.Jitter.Milliseconds(), MOS: math.Round(q.MOS*100) / 100}
}

// Hub sends the call events to the clients of the stream. It is a
// core.Observer for the start of a call and a module.CallRecorder for
// its end. A slow client loses events; it never stops a call.
type Hub struct {
	mu      sync.Mutex
	subs    map[chan Event]*atomic.Int64 // each client and its count of lost events
	recent  map[string][]Event           // the last events of each type, oldest first
	dropped atomic.Int64
}

// recentSize is the number of events of each type that the hub keeps
// for Recent.
const recentSize = 10

// NewHub makes a hub with no clients.
func NewHub() *Hub {
	return &Hub{subs: map[chan Event]*atomic.Int64{}, recent: map[string][]Event{}}
}

// Recent returns the last events of a type, newest first: the samples
// of Zapier, Make and n8n, and the triggers that poll.
//
//   - typ: the event type; empty for all types.
//   - n: the most events to return.
func (h *Hub) Recent(typ string, n int) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Event
	for t, list := range h.recent {
		if typ == "" || t == typ {
			out = append(out, list...)
		}
	}
	slices.SortStableFunc(out, func(a, b Event) int { return b.Time.Compare(a.Time) })
	return out[:min(n, len(out))]
}

// CallStarted sends a "call.start" event.
func (h *Hub) CallStarted(c core.CallInfo) {
	h.send(Event{Type: "call.start", Time: c.Start, Call: &Call{ID: c.ID, From: c.From, Trunk: c.Trunk, Context: c.Context, Dest: c.Dest, App: c.App, Start: c.Start}})
}

// RecordCall sends a "call.end" event with the record.
func (h *Hub) RecordCall(r module.CallRecord) {
	rec := &Record{ID: r.ID, Src: r.Src, Dst: r.Dst, Trunk: r.Trunk, Context: r.Context, App: r.App, Peer: r.Peer,
		Mode: r.Mode, Disposition: r.Disposition, Cause: r.Cause, Recording: r.Recording, Started: r.Started, Ended: r.Ended,
		Quality: qualityOf(r.Quality), PeerQuality: qualityOf(r.PeerQuality)}
	if !r.Answered.IsZero() {
		a := r.Answered
		rec.Answered = &a
	}
	h.send(Event{Type: "call.end", Time: r.Ended, Record: rec})
}

// Event sends an event of an app (module.EventSink).
func (h *Hub) Event(kind string, data any) {
	h.send(Event{Type: kind, Time: time.Now(), Data: data})
}

// send gives an event to each client that has room for it.
func (h *Hub) send(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := append(h.recent[e.Type], e)
	h.recent[e.Type] = r[max(0, len(r)-recentSize):]
	for ch, lost := range h.subs {
		select {
		case ch <- e:
		default:
			h.dropped.Add(1)
			if lost != nil {
				lost.Add(1)
			}
		}
	}
}

// subscribe adds a client of the stream with room for 64 events.
func (h *Hub) subscribe() (<-chan Event, func()) { return h.Subscribe(64, nil) }

// Subscribe adds a client and returns its channel and the function
// that removes it. A full channel loses the next events.
//
//   - size: the number of events that wait for the client.
//   - lost: counts the events that this client lost; nil: no count.
func (h *Hub) Subscribe(size int, lost *atomic.Int64) (<-chan Event, func()) {
	ch := make(chan Event, size)
	h.mu.Lock()
	h.subs[ch] = lost
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

// Dropped returns the number of events that slow clients lost.
func (h *Hub) Dropped() int64 { return h.dropped.Load() }

// events answers GET /api/v1/events: a Server-Sent Events stream of the
// call events. A comment line every 30 s keeps the connection open.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if s.deps.Events == nil || !ok {
		notImplemented(w)
		return
	}
	ch, done := s.deps.Events.subscribe()
	defer done()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": dpbx events\n\n")
	fl.Flush()
	keep := time.NewTicker(30 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keep.C:
			fmt.Fprint(w, ": keep-alive\n\n")
		case e := <-ch:
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b)
		}
		fl.Flush()
	}
}
