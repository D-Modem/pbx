package web

import (
	"net/http"
	"net/url"

	"github.com/D-Modem/pbx/service/cdr"
	"github.com/D-Modem/pbx/system/store"
)

// modemReportView is the data of the modem line report.
type modemReportView struct {
	All         cdr.ModemStats
	Callers     []cdr.ModemStats
	Modulations []cdr.ModemStats
	Calls       []store.ModemCall // the last 100 calls
	Filter      url.Values
	Disabled    bool // the call records are not in the database
}

// modemReport shows the modem line report of a period: the connect
// rate, the speeds, the drops and the handshake time, for all calls,
// for each caller and for each modulation, and the last calls. The
// query has "from" and "to" (dates, local time, "to" included; the
// default is the last 30 days) and "number" (one caller).
func (s *Server) modemReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := page{Title: "Modem lines"}
	v := modemReportView{Filter: q, Disabled: !s.deps.History}
	if !v.Disabled {
		from, to := period(q, 30)
		calls, err := s.deps.Store.ModemCalls(r.Context(), s.deps.Tenant, from, to)
		if err != nil {
			s.deps.Log.Error("web: modem report", "err", err)
			p.Error = "The modem report is not available: " + err.Error()
		}
		if n := q.Get("number"); n != "" {
			var keep []store.ModemCall
			for _, c := range calls {
				if c.Src == n {
					keep = append(keep, c)
				}
			}
			calls = keep
		}
		v.All, v.Callers, v.Modulations = cdr.ModemReport(calls)
		v.Calls = calls[:min(len(calls), 100)]
	}
	p.Items = v
	s.render(w, r, "modem-report", p)
}
