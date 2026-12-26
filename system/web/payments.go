package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/billing"
	"github.com/D-Modem/pbx/service/payments"
	"github.com/D-Modem/pbx/service/prepaid"
)

// paymentsRoutes registers the pages of online payments: the payments
// page of the administrator, the top-up of the user portal, the
// invoices of the client portal, and the pages that the provider uses.
func (s *Server) paymentsRoutes() {
	m := s.deps.Payments
	if m == nil {
		return
	}
	s.mux.HandleFunc("GET /payments", s.auth(s.paymentsPage))
	s.mux.HandleFunc("POST /payments", s.auth(s.addInvoice))
	s.mux.HandleFunc("POST /payments/cancel", s.auth(s.cancelPayment))
	if s.billing() {
		s.mux.HandleFunc("POST /payments/bill", s.auth(s.billAccount))
	}
	s.mux.HandleFunc("POST /phone/topup", s.phoneAuth(s.phoneTopUp))
	if s.cfg.Portal && s.deps.Clients != nil {
		s.mux.HandleFunc("POST /me/pay", s.portalAuth(s.portalPay))
	}
	s.mux.HandleFunc("GET /pay/done", s.payDone)
	if m.Provider() == "Stripe" {
		s.mux.HandleFunc("POST /pay/stripe", s.stripeWebhook)
	}
}

// paymentsView is the data of the payments page.
type paymentsView struct {
	Provider string
	Currency string
	List     []payments.Payment
}

// paymentsPage lists the payments, newest first, and has the form of a
// new invoice.
func (s *Server) paymentsPage(w http.ResponseWriter, r *http.Request) {
	m := s.deps.Payments
	q := r.URL.Query()
	notice := map[string]string{"add": "The invoice is added.", "cancel": "The payment is canceled."}[q.Get("done")]
	s.render(w, r, "payments", page{Title: "Payments", Notice: notice, Error: q.Get("error"),
		Item: paymentsView{Provider: m.Provider(), Currency: m.Currency(), List: m.List(q.Get("account"))}})
}

// paymentsDone shows the payments page again, with a notice or an
// error.
func (s *Server) paymentsDone(w http.ResponseWriter, r *http.Request, done string, err error) {
	q := "?done=" + done
	if err != nil {
		q = "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, "/payments"+q, http.StatusSeeOther)
}

// parseMoney reads an amount such as "12.50" as 1/1000 of the currency.
func parseMoney(v string) (int64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f <= 0 || f > 1e9 {
		return 0, errors.New("the amount is not a positive number")
	}
	return int64(f*1000 + 0.5), nil
}

// addInvoice adds the invoice of the form. The due date is a day in
// local time.
func (s *Server) addInvoice(w http.ResponseWriter, r *http.Request) {
	amount, err := parseMoney(r.PostFormValue("amount"))
	if err != nil {
		s.paymentsDone(w, r, "", err)
		return
	}
	var due time.Time
	if d := r.PostFormValue("due"); d != "" {
		if due, err = time.ParseInLocation(time.DateOnly, d, time.Local); err != nil {
			s.paymentsDone(w, r, "", err)
			return
		}
	}
	_, err = s.deps.Payments.Invoice(strings.TrimSpace(r.PostFormValue("account")), strings.TrimSpace(r.PostFormValue("description")), amount, due)
	s.paymentsDone(w, r, "add", err)
}

// cancelPayment cancels the payment of the form.
func (s *Server) cancelPayment(w http.ResponseWriter, r *http.Request) {
	s.paymentsDone(w, r, "cancel", s.deps.Payments.Cancel(r.PostFormValue("id")))
}

// billAccount adds an invoice with the total of the calls of one
// account in one month, from the billing page.
func (s *Server) billAccount(w http.ResponseWriter, r *http.Request) {
	month, err := time.ParseInLocation(monthForm, r.PostFormValue("month"), time.Local)
	if err != nil {
		s.paymentsDone(w, r, "", err)
		return
	}
	account := r.PostFormValue("account")
	from, to := billing.Month(month)
	invs, err := s.deps.Billing.Invoices(r.Context(), s.deps.Store, s.deps.Tenant, from, to)
	if err != nil {
		s.paymentsDone(w, r, "", err)
		return
	}
	for _, inv := range invs {
		if inv.Account == account && account != "" {
			_, err = s.deps.Payments.Invoice(account, "Calls, "+from.Format("January 2006"), inv.Total, time.Now().AddDate(0, 0, 14))
			s.paymentsDone(w, r, "add", err)
			return
		}
	}
	s.paymentsDone(w, r, "", errors.New("no invoice for "+account+" in "+from.Format(monthForm)))
}

// payView is the data of the page that sends the payer to the
// provider.
type payView struct {
	Payment  payments.Payment
	Provider string
	Back     string // the page of the payer
}

// renderPay shows the link to the page of the provider. A link and not
// a redirect, because the form-action rule of the pages allows only
// this site.
func (s *Server) renderPay(w http.ResponseWriter, r *http.Request, p page, pay payments.Payment, back string) {
	p.Title = "Pay"
	p.Item = payView{Payment: pay, Provider: s.deps.Payments.Provider(), Back: back}
	s.render(w, r, "pay", p)
}

// phoneTopUp starts a top-up of the prepaid account of the user.
func (s *Server) phoneTopUp(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	acct, ok := s.prepaidOf(e.Number)
	if !ok {
		http.NotFound(w, r)
		return
	}
	amount, err := parseMoney(r.PostFormValue("amount"))
	if err == nil {
		var pay payments.Payment
		if pay, err = s.deps.Payments.TopUp(r.Context(), acct.ID, amount); err == nil {
			s.renderPay(w, r, page{Phone: true}, pay, "/phone")
			return
		}
	}
	s.deps.Log.Warn("web: top-up", "user", e.Number, "err", err)
	http.Redirect(w, r, "/phone?error="+url.QueryEscape("The top-up did not start: "+err.Error()), http.StatusSeeOther)
}

// prepaidOf returns the prepaid account of a user, if app.prepaid is
// loaded and the user has one.
func (s *Server) prepaidOf(user string) (prepaid.Account, bool) {
	if s.deps.Prepaid == nil {
		return prepaid.Account{}, false
	}
	st := s.deps.Prepaid()
	if st == nil {
		return prepaid.Account{}, false
	}
	return st.OfUser(user)
}

// topUpView is the top-up form of the user portal.
type topUpView struct {
	Account  prepaid.Account
	Currency string
	Min, Max int64 // the limits, in 1/1000 of the currency
}

// topUpOf returns the top-up form of a user, or nil.
func (s *Server) topUpOf(user string) *topUpView {
	if s.deps.Payments == nil {
		return nil
	}
	a, ok := s.prepaidOf(user)
	if !ok {
		return nil
	}
	lo, hi := s.deps.Payments.TopUpLimits()
	return &topUpView{Account: a, Currency: s.deps.Payments.Currency(), Min: lo, Max: hi}
}

// openInvoices returns the invoices that an account can pay.
func (s *Server) openInvoices(account string) []payments.Payment {
	if s.deps.Payments == nil {
		return nil
	}
	var out []payments.Payment
	for _, p := range s.deps.Payments.List(account) {
		if p.Kind == payments.KindInvoice && p.Open() {
			out = append(out, p)
		}
	}
	return out
}

// portalPay starts the payment of an invoice of the client.
func (s *Server) portalPay(w http.ResponseWriter, r *http.Request) {
	c := portalClient(r)
	p, ok := s.deps.Payments.Get(r.PostFormValue("id"))
	if !ok || p.Account != c.Name {
		http.NotFound(w, r)
		return
	}
	p, err := s.deps.Payments.Pay(r.Context(), p.ID)
	if err != nil {
		s.deps.Log.Warn("web: portal payment", "client", c.Name, "id", p.ID, "err", err)
		http.Redirect(w, r, "/me?error="+url.QueryEscape("The payment did not start: "+err.Error()), http.StatusSeeOther)
		return
	}
	s.renderPay(w, r, page{Portal: true}, p, "/me")
}

// payDone is the page that the provider sends the payer back to. The
// payment is paid only when the provider tells D-PBX.
func (s *Server) payDone(w http.ResponseWriter, r *http.Request) {
	p, _ := s.deps.Payments.Get(r.URL.Query().Get("id"))
	s.render(w, r, "pay-done", page{Title: "Payment", Item: struct {
		Payment  payments.Payment
		Canceled bool
	}{p, r.URL.Query().Get("canceled") != ""}})
}

// stripeWebhook takes the events of Stripe. The signature is the
// authentication.
func (s *Server) stripeWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	switch err := s.deps.Payments.StripeEvent(body, r.Header.Get("Stripe-Signature")); {
	case errors.Is(err, payments.ErrSignature):
		http.Error(w, "bad signature", http.StatusBadRequest)
	case errors.Is(err, payments.ErrNotFound), errors.Is(err, payments.ErrState), errors.Is(err, payments.ErrAmount):
		// Not a payment of D-PBX, or one that a retry cannot apply.
		s.deps.Log.Warn("web: Stripe event ignored", "err", err)
		w.WriteHeader(http.StatusNoContent)
	case err != nil:
		// Stripe sends the event again later.
		s.deps.Log.Error("web: Stripe event", "err", err)
		http.Error(w, "not applied", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
