package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/D-Modem/pbx/service/prepaid"
)

// prepaidAccount is an account in the replies and in the body of
// PUT /api/v1/prepaid/{id}. The money is in the currency, and the API
// never sends the PIN back.
type prepaidAccount struct {
	ID       string    `json:"id"`
	PIN      string    `json:"pin,omitempty"`     // only in a request
	HasPIN   bool      `json:"has_pin,omitempty"` // only in a reply
	Users    []string  `json:"users,omitempty"`
	Balance  *float64  `json:"balance,omitempty"` // a request with no balance keeps it
	Expires  time.Time `json:"expires,omitzero"`
	Disabled bool      `json:"disabled,omitempty"`
	Note     string    `json:"note,omitempty"`
}

// topUpReq is the body of POST /api/v1/prepaid/{id}/topup.
type topUpReq struct {
	Amount float64 `json:"amount"` // in the currency; negative takes money off
}

// toMoney and fromMoney convert 1/1000 of the currency to and from the
// currency.
func toMoney(v int64) float64 { return float64(v) / 1000 }

// fromMoney rounds an amount in the currency to 1/1000.
//
//   - v: the amount in the currency.
func fromMoney(v float64) int64 {
	if v < 0 {
		return -int64(-v*1000 + 0.5)
	}
	return int64(v*1000 + 0.5)
}

// replyAccount returns an account for a reply, with no PIN.
//
//   - a: the account in the store.
func replyAccount(a prepaid.Account) prepaidAccount {
	b := toMoney(a.Balance)
	return prepaidAccount{ID: a.ID, HasPIN: a.PIN != "", Users: a.Users, Balance: &b,
		Expires: a.Expires, Disabled: a.Disabled, Note: a.Note}
}

// prepaidOf returns the accounts, or answers 501 if no route uses
// app.prepaid.
func (s *Server) prepaidOf(w http.ResponseWriter) (*prepaid.Store, bool) {
	var st *prepaid.Store
	if s.deps.Prepaid != nil {
		st = s.deps.Prepaid()
	}
	if st == nil {
		notImplemented(w)
	}
	return st, st != nil
}

// prepaidError answers an error of the store: 404 for an account that
// does not exist, else 400.
func prepaidError(w http.ResponseWriter, err error) {
	if errors.Is(err, prepaid.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such account")
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

// prepaidAccounts answers GET /api/v1/prepaid: the accounts.
func (s *Server) prepaidAccounts(w http.ResponseWriter, r *http.Request) {
	st, ok := s.prepaidOf(w)
	if !ok {
		return
	}
	out := []prepaidAccount{}
	for _, a := range st.List() {
		out = append(out, replyAccount(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": out})
}

// putPrepaid answers PUT /api/v1/prepaid/{id}: it adds or replaces an
// account. A request with no balance keeps the balance of an account
// that exists, and gives a new account a balance of 0. A request with
// no PIN keeps the PIN.
func (s *Server) putPrepaid(w http.ResponseWriter, r *http.Request) {
	st, ok := s.prepaidOf(w)
	var req prepaidAccount
	if !ok || !decodeBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	a := prepaid.Account{ID: id, PIN: req.PIN, Users: req.Users, Expires: req.Expires, Disabled: req.Disabled, Note: req.Note}
	if req.Balance != nil {
		a.Balance = fromMoney(*req.Balance)
	}
	if old, had := st.Get(id); had && a.PIN == "" {
		a.PIN = old.PIN
	}
	if err := st.Put(a, req.Balance == nil); err != nil {
		prepaidError(w, err)
		return
	}
	a, _ = st.Get(id)
	writeJSON(w, http.StatusOK, replyAccount(a))
}

// topUp answers POST /api/v1/prepaid/{id}/topup: it adds money to an
// account and returns the account.
func (s *Server) topUp(w http.ResponseWriter, r *http.Request) {
	st, ok := s.prepaidOf(w)
	var req topUpReq
	if !ok || !decodeBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if _, err := st.Add(id, fromMoney(req.Amount)); err != nil {
		prepaidError(w, err)
		return
	}
	a, _ := st.Get(id)
	writeJSON(w, http.StatusOK, replyAccount(a))
}

// deletePrepaid answers DELETE /api/v1/prepaid/{id}.
func (s *Server) deletePrepaid(w http.ResponseWriter, r *http.Request) {
	st, ok := s.prepaidOf(w)
	if !ok {
		return
	}
	if err := st.Delete(r.PathValue("id")); err != nil {
		prepaidError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
