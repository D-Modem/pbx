package api

import (
	"errors"
	"net/http"

	"github.com/D-Modem/pbx/modules/intercept"
)

// changesOf returns the changed numbers, or answers 501 if no route
// uses app.intercept.
func (s *Server) changesOf(w http.ResponseWriter) (*intercept.Changes, bool) {
	var c *intercept.Changes
	if s.deps.Changes != nil {
		c = s.deps.Changes()
	}
	if c == nil {
		notImplemented(w)
	}
	return c, c != nil
}

// changedNumbers answers GET /api/v1/changed-numbers: the table of
// changed numbers.
func (s *Server) changedNumbers(w http.ResponseWriter, r *http.Request) {
	c, ok := s.changesOf(w)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": c.List()})
}

// putChange answers PUT /api/v1/changed-numbers/{old}: it adds or
// replaces the change of a number.
func (s *Server) putChange(w http.ResponseWriter, r *http.Request) {
	c, ok := s.changesOf(w)
	var ch intercept.Change
	if !ok || !decodeBody(w, r, &ch) {
		return
	}
	ch.Old = r.PathValue("old")
	if err := c.Put(ch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

// deleteChange answers DELETE /api/v1/changed-numbers/{old}.
func (s *Server) deleteChange(w http.ResponseWriter, r *http.Request) {
	c, ok := s.changesOf(w)
	if !ok {
		return
	}
	if err := c.Delete(r.PathValue("old")); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, intercept.ErrNoChange) {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
