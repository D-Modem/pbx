package api

import (
	"net/http"
	"time"
)

// analytics answers GET /api/v1/analytics: the analytics of the calls
// of a period. The query has "from" and "to" (RFC 3339 times; the
// default is the last 7 days up to now).
func (s *Server) analytics(w http.ResponseWriter, r *http.Request) {
	if s.deps.Analytics == nil {
		notImplemented(w)
		return
	}
	to := time.Now()
	from := to.AddDate(0, 0, -7)
	for name, p := range map[string]*time.Time{"from": &from, "to": &to} {
		v := r.URL.Query().Get(name)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, name+" is not an RFC 3339 time")
			return
		}
		*p = t
	}
	sum, err := s.deps.Analytics(r.Context(), from, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sum)
}
