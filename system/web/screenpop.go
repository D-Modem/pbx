package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/D-Modem/pbx/module"
)

// popTimeout is the longest wait for the caller name and the page of
// the CRM. The page shows the call without them after this time.
const popTimeout = 3 * time.Second

// popPing is the time between two comments that keep the event stream
// open through proxies.
const popPing = 25 * time.Second

// popEvent is one change of a call on the phone of the user, as the
// screen pop page gets it.
type popEvent struct {
	ID     string `json:"id"`     // the ID of the call on the phone
	State  string `json:"state"`  // "ringing", "connected" or "ended"
	Number string `json:"number"` // the other party
	In     bool   `json:"in"`     // the user gets the call
	Name   string `json:"name,omitempty"`
	Link   string `json:"link,omitempty"` // the page to open: http or https only
}

// screenPopRoutes registers the screen pop page of the user portal.
// It needs the line events of the phones.
func (s *Server) screenPopRoutes() {
	if s.deps.Lines == nil {
		return
	}
	s.mux.HandleFunc("GET /phone/screenpop", s.phoneAuth(s.screenPopPage))
	s.mux.HandleFunc("GET /phone/screenpop/events", s.phoneAuth(s.screenPopEvents))
}

// screenPopPage shows the screen pop page. Its script
// (static/screenpop.js) reads the event stream.
func (s *Server) screenPopPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "screenpop", page{Title: "Screen pop", Phone: true, Item: s.deps.ScreenPop != nil})
}

// screenPopEvents sends the calls of the phone of the user as a stream
// of server-sent events, until the browser closes the page. Each
// incoming call that rings gets the caller name and the page of the
// CRM.
func (s *Server) screenPopEvents(w http.ResponseWriter, r *http.Request) {
	user := phoneUser(r).SIPUser
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // the stream stays open
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	events := make(chan module.LineEvent, 32)
	stop := s.deps.Lines(func(e module.LineEvent) {
		if e.User != user {
			return
		}
		select {
		case events <- e:
		default: // a slow browser loses events; the next state corrects the page
		}
	})
	defer stop()
	if _, err := fmt.Fprint(w, ": open\n\n"); err != nil || rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(popPing)
	defer ping.Stop()
	for {
		var msg string
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			msg = ": ping\n\n"
		case e := <-events:
			b, _ := json.Marshal(s.popEvent(r.Context(), e))
			msg = "event: call\ndata: " + string(b) + "\n\n"
		}
		if _, err := fmt.Fprint(w, msg); err != nil || rc.Flush() != nil {
			return
		}
	}
}

// popEvent makes the event of a line event: for an incoming call that
// rings, it adds the caller name and the page of the CRM.
func (s *Server) popEvent(ctx context.Context, e module.LineEvent) popEvent {
	p := popEvent{ID: e.ID, State: e.State, Number: e.Peer, In: e.Incoming}
	if e.State != module.LineRinging || !e.Incoming || s.deps.ScreenPop == nil || e.Peer == "" {
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, popTimeout)
	defer cancel()
	p.Name, p.Link = s.deps.ScreenPop(ctx, e.Peer)
	if u, err := url.Parse(p.Link); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		p.Link = "" // no javascript: or other schemes
	}
	return p
}
