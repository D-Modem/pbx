package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"
)

// HookSpec is a webhook that a client made with the API (a REST hook),
// for example a trigger of Zapier, Make or n8n.
type HookSpec struct {
	ID      string    `json:"id"`
	URL     string    `json:"url"`              // gets the events by POST
	Events  []string  `json:"events,omitempty"` // the event types; empty: all
	Secret  string    `json:"secret,omitempty"` // signs the body; the list does not show it
	Created time.Time `json:"created"`
}

// Hooks keeps the webhooks that the API makes (system/webhook).
type Hooks interface {
	// AddHook starts a webhook and returns it with its ID.
	AddHook(h HookSpec) (HookSpec, error)
	// RemoveHook stops a webhook, and tells if it was there.
	RemoveHook(id string) bool
	// ListHooks returns the webhooks, without their secrets.
	ListHooks() []HookSpec
}

// ErrBadHook is the error of AddHook for a webhook that is not valid;
// the API answers 400.
var ErrBadHook = errors.New("bad webhook")

// hooks returns the webhooks of the API, or answers 501.
func (s *Server) hooks(w http.ResponseWriter) (Hooks, bool) {
	if s.deps.Hooks == nil {
		notImplemented(w)
	}
	return s.deps.Hooks, s.deps.Hooks != nil
}

// listHooks answers GET /api/v1/hooks.
func (s *Server) listHooks(w http.ResponseWriter, _ *http.Request) {
	if h, ok := s.hooks(w); ok {
		writeJSON(w, http.StatusOK, h.ListHooks())
	}
}

// addHook answers POST /api/v1/hooks: {"url": ..., "events": [...],
// "secret": ...}. It answers 201 with the webhook and its ID.
func (s *Server) addHook(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hooks(w)
	if !ok {
		return
	}
	var in HookSpec
	if !decodeBody(w, r, &in) {
		return
	}
	out, err := h.AddHook(HookSpec{URL: in.URL, Events: in.Events, Secret: in.Secret})
	switch {
	case errors.Is(err, ErrBadHook):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		out.Secret = ""
		writeJSON(w, http.StatusCreated, out)
	}
}

// deleteHook answers DELETE /api/v1/hooks/{id}.
func (s *Server) deleteHook(w http.ResponseWriter, r *http.Request) {
	h, ok := s.hooks(w)
	if !ok {
		return
	}
	if !h.RemoveHook(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "no such webhook")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// recentEvents answers GET /api/v1/events/recent?type=...&limit=...:
// the last events, newest first. limit is 1 to 10; default 3.
func (s *Server) recentEvents(w http.ResponseWriter, r *http.Request) {
	if s.deps.Events == nil {
		notImplemented(w)
		return
	}
	n := 3
	if v := r.URL.Query().Get("limit"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 || n > recentSize {
			writeError(w, http.StatusBadRequest, "limit must be 1 to 10")
			return
		}
	}
	list := s.deps.Events.Recent(r.URL.Query().Get("type"), n)
	if list == nil {
		list = []Event{}
	}
	writeJSON(w, http.StatusOK, list)
}
