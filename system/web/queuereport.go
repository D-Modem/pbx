package web

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/D-Modem/pbx/service/cdr"
)

// queueReportView is the data of the queue reports page.
type queueReportView struct {
	Stats    []cdr.QueueStats
	Filter   url.Values // the form fields
	Level    int        // the service level in seconds
	Disabled bool       // the call records are not in the database
}

// period returns the period of the "from" and "to" fields of a report
// (dates in local time; "to" is included).
//
//   - q: the query.
//   - days: the days up to the end of today when a field is empty.
func period(q url.Values, days int) (from, to time.Time) {
	today := time.Now().In(time.Local)
	to = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, 1)
	from = to.AddDate(0, 0, -days)
	if t, err := time.ParseInLocation(dateForm, q.Get("from"), time.Local); err == nil {
		from = t
	}
	if t, err := time.ParseInLocation(dateForm, q.Get("to"), time.Local); err == nil {
		to = t.AddDate(0, 0, 1)
	}
	return from, to
}

// queueReport shows the statistics of each queue in a period: the
// counts, the service level, the waits and the members. The query has
// "from" and "to" (dates, local time, "to" included; the default is
// today) and "level" (the service level in seconds; default 20).
func (s *Server) queueReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := page{Title: "Queue reports"}
	v := queueReportView{Filter: q, Level: int(cdr.DefaultServiceLevel / time.Second), Disabled: !s.deps.History}
	if n, err := strconv.Atoi(q.Get("level")); err == nil && n > 0 {
		v.Level = n
	}
	from, to := period(q, 1)
	if !v.Disabled {
		calls, err := s.deps.Store.QueueCalls(r.Context(), s.deps.Tenant, from, to)
		if err != nil {
			s.deps.Log.Error("web: queue report", "err", err)
			p.Error = "The queue reports are not available: " + err.Error()
		}
		v.Stats = cdr.QueueReport(calls, time.Duration(v.Level)*time.Second)
	}
	p.Items = v
	s.render(w, r, "queue-report", p)
}
