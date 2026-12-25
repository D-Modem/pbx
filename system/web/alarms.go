package web

import (
	"net/http"
	"strconv"

	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/health"
)

// alarmsView is the data of the alarms page.
type alarmsView struct {
	Counts  alarm.Counts
	Active  []alarm.Alarm
	History []alarm.Alarm
	Checks  []health.State
	Levels  []alarm.Severity // the severities, the most severe first
}

// alarmsRoutes registers the alarms page.
func (s *Server) alarmsRoutes() {
	if s.deps.Alarms == nil {
		return
	}
	s.mux.HandleFunc("GET /alarms", s.auth(s.alarmsPage))
	s.mux.HandleFunc("POST /alarms/{id}/ack", s.auth(s.ackAlarm))
	s.mux.HandleFunc("POST /alarms/ack", s.auth(s.ackAlarms))
	s.mux.HandleFunc("GET /alarms/log", s.auth(s.statusLog))
}

// logView is the data of the status log page.
type logView struct {
	Level  alarm.Severity // the worst active alarm
	Counts alarm.Counts
	Levels []alarm.Severity
	Events []logRow
}

// logRow is one event of the status log.
type logRow struct {
	alarm.Event
	Verb  string         // "Raised", "Changed", "Cleared" or "Acknowledged"
	Level alarm.Severity // the severity of the row: the old one for a clear
}

// verbs are the words of the kinds of events.
var verbs = map[string]string{alarm.Raise: "Raised", alarm.Change: "Changed", alarm.Clear: "Cleared", alarm.Ack: "Acknowledged"}

// statusLog shows the status of the system and the last 1000 events of
// the alarms, the newest first. The status light of the header opens
// it.
func (s *Server) statusLog(w http.ResponseWriter, r *http.Request) {
	b := s.deps.Alarms
	c := b.Counts()
	v := logView{Level: c.Highest(), Counts: c, Levels: alarm.Severities}
	for _, e := range b.Log(0) {
		row := logRow{Event: e, Verb: verbs[e.Kind], Level: e.Alarm.Severity}
		if e.Kind == alarm.Clear {
			row.Level = e.From
		}
		v.Events = append(v.Events, row)
	}
	s.render(w, r, "status-log", page{Title: "Status log", Item: v, Refresh: 15})
}

// alarmsPage shows the active alarms, the health checks and the last
// cleared alarms. It loads again every 15 seconds.
func (s *Server) alarmsPage(w http.ResponseWriter, r *http.Request) {
	b := s.deps.Alarms
	v := alarmsView{Counts: b.Counts(), Active: b.Active(), History: b.History(50), Levels: alarm.Severities}
	if s.deps.Health != nil {
		v.Checks = s.deps.Health()
	}
	s.render(w, r, "alarms", page{Title: "Alarms", Item: v, Refresh: 15, Notice: notices[r.URL.Query().Get("done")]})
}

// ackAlarm acknowledges one alarm in the name of the logged-in user.
func (s *Server) ackAlarm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	user, _, _ := s.sess.user(r)
	if err != nil || !s.deps.Alarms.Ack(id, user) {
		http.Error(w, "no such alarm: it cleared", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/alarms?done=acked", http.StatusSeeOther)
}

// ackAlarms acknowledges all the active alarms.
func (s *Server) ackAlarms(w http.ResponseWriter, r *http.Request) {
	user, _, _ := s.sess.user(r)
	for _, a := range s.deps.Alarms.Active() {
		s.deps.Alarms.Ack(a.ID, user)
	}
	http.Redirect(w, r, "/alarms?done=acked", http.StatusSeeOther)
}
