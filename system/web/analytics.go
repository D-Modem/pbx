package web

import (
	"net/http"
	"net/url"

	"github.com/D-Modem/pbx/service/analytics"
)

// analyticsView is the data of the call analytics page.
type analyticsView struct {
	analytics.Summary
	Filter url.Values // the form fields
	Rules  []analytics.Rule
}

// analytics tells if the GUI has the call analytics page.
func (s *Server) analytics() bool {
	return s.deps.Analytics != nil && s.deps.Transcripts
}

// analyticsRoutes registers the call analytics page, if the server
// analyzes the transcripts.
func (s *Server) analyticsRoutes() {
	if s.analytics() {
		s.mux.HandleFunc("GET /analytics", s.auth(s.analyticsPage))
	}
}

// analyticsPage shows the analytics of the calls of a period: the
// means, the keyword rules, the agents and the flagged calls. The query
// has "from" and "to" (dates, local time, "to" included; the default
// is the last 7 days).
func (s *Server) analyticsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := page{Title: "Call analytics"}
	cfg := s.deps.Analytics
	v := analyticsView{Filter: q, Rules: cfg.Rules}
	from, to := period(q, 7)
	calls, err := s.deps.Store.AnalyzedCalls(r.Context(), s.deps.Tenant, from, to)
	if err != nil {
		s.deps.Log.Error("web: call analytics", "err", err)
		p.Error = "The call analytics are not available: " + err.Error()
	}
	v.Summary = analytics.Summarize(calls, cfg.AlertRules(), cfg.AlertBelow)
	p.Items = v
	s.render(w, r, "analytics", p)
}
