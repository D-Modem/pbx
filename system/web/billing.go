package web

import (
	"net/http"
	"time"

	"github.com/D-Modem/pbx/service/billing"
)

// monthForm is the layout of the month of the billing pages, as the
// value of an input of type "month".
const monthForm = "2006-01"

// billing tells if the GUI has the billing pages.
func (s *Server) billing() bool { return s.deps.History && s.deps.Billing != nil }

// billingRoutes registers the billing pages, if the GUI has a biller
// and the call history.
func (s *Server) billingRoutes() {
	if !s.billing() {
		return
	}
	s.mux.HandleFunc("GET /billing", s.auth(s.billingPage))
	s.mux.HandleFunc("GET /billing/invoice", s.auth(s.invoicePage))
	s.mux.HandleFunc("GET /billing/calls.csv", s.auth(s.billingCSV))
}

// billView is the data of the billing pages.
type billView struct {
	Month    string // the month of the invoices, for example "2026-12"
	Invoices []billing.Invoice
	Total    int64 // the total of all invoices, in 1/1000 of the currency
	Currency string
}

// invoices rates the calls of the month in the "month" query value; the
// default is this month. It returns the view, or an error for the page.
func (s *Server) invoices(r *http.Request) (billView, error) {
	month, err := time.ParseInLocation(monthForm, r.URL.Query().Get("month"), time.Local)
	if err != nil {
		month = time.Now()
	}
	from, to := billing.Month(month)
	v := billView{Month: from.Format(monthForm), Currency: s.deps.Billing.Currency()}
	v.Invoices, err = s.deps.Billing.Invoices(r.Context(), s.deps.Store, s.deps.Tenant, from, to)
	for _, inv := range v.Invoices {
		v.Total += inv.Total
	}
	return v, err
}

// billingPage shows the invoices of a month: the calls, the time and
// the total of each user, account code or the tenant.
func (s *Server) billingPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.invoices(r)
	p := page{Title: "Billing", Status: v}
	if err != nil {
		p.Error = err.Error()
	}
	s.render(w, r, "billing", p)
}

// invoicePage shows the invoice of one group in a month, with each
// call, as a page to print.
func (s *Server) invoicePage(w http.ResponseWriter, r *http.Request) {
	v, err := s.invoices(r)
	p := page{Title: "Billing"}
	if err != nil {
		p.Error = err.Error()
	}
	account := r.URL.Query().Get("account")
	for _, inv := range v.Invoices {
		if inv.Account == account {
			p.Status = inv
		}
	}
	if p.Status == nil && p.Error == "" {
		http.NotFound(w, r)
		return
	}
	s.render(w, r, "invoice", p)
}

// billingCSV sends each call of the invoices of a month as CSV.
func (s *Server) billingCSV(w http.ResponseWriter, r *http.Request) {
	v, err := s.invoices(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="calls-`+v.Month+`.csv"`)
	if err := billing.WriteCSV(w, v.Invoices); err != nil {
		s.deps.Log.Error("web: billing CSV", "err", err)
	}
}
