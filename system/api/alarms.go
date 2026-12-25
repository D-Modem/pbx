package api

import (
	"net/http"
	"strconv"

	"github.com/D-Modem/pbx/system/alarm"
)

// alarmList is the answer of GET /api/v1/alarms.
type alarmList struct {
	Counts  map[string]int `json:"counts"`  // the active alarms of each severity
	Active  []alarm.Alarm  `json:"active"`  // the most severe first
	Cleared []alarm.Alarm  `json:"cleared"` // the last cleared alarms, the newest first
}

// alarms answers GET /api/v1/alarms: the active alarms and the last
// 100 cleared alarms.
func (s *Server) alarms(w http.ResponseWriter, _ *http.Request) {
	b := s.deps.Alarms
	if b == nil {
		notImplemented(w)
		return
	}
	out := alarmList{Counts: map[string]int{}, Active: b.Active(), Cleared: b.History(100)}
	c := b.Counts()
	for _, sev := range alarm.Severities {
		out.Counts[sev.String()] = c[sev]
	}
	writeJSON(w, http.StatusOK, out)
}

// ackAlarm answers POST /api/v1/alarms/{id}/ack: 204, or 404 for an
// alarm that is not active.
func (s *Server) ackAlarm(w http.ResponseWriter, r *http.Request) {
	if s.deps.Alarms == nil {
		notImplemented(w)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !s.deps.Alarms.Ack(id, "api") {
		writeError(w, http.StatusNotFound, "no such active alarm")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// health answers GET /api/v1/health: the last run of each health
// check.
func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	if s.deps.Health == nil {
		notImplemented(w)
		return
	}
	writeJSON(w, http.StatusOK, s.deps.Health())
}
