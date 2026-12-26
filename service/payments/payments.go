// Package payments takes online payments with Stripe or WHMCS: the
// top-ups of prepaid accounts, and the invoices of users and dial-up
// clients. The payments are in a JSON file, which each change writes
// again.
package payments

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/internal/jsonfile"
)

// The kinds of payments.
const (
	KindTopUp   = "topup"   // money for a prepaid account
	KindInvoice = "invoice" // an invoice that the sysop or the billing page made
)

// The states of a payment.
const (
	StatusOpen     = "open"     // not paid; the payer did not start
	StatusPending  = "pending"  // the provider has it; the payer did not pay yet
	StatusPaid     = "paid"     // paid; OnPaid ran
	StatusCanceled = "canceled" // the sysop canceled it
)

// The errors of the package.
var (
	ErrNotFound = errors.New("payments: no such payment")
	ErrState    = errors.New("payments: the payment is paid or canceled")
	ErrAmount   = errors.New("payments: the amount is out of the limits")
)

// Config is the "payments" object of the configuration file.
type Config struct {
	// Provider is "stripe" or "whmcs".
	Provider string `json:"provider"`
	// Currency is the ISO 4217 code of the payments; default "USD".
	Currency string `json:"currency"`
	// File is the JSON file of the payments; default
	// /var/lib/dpbx/payments.json.
	File string `json:"file"`
	// URL is the public address of the web GUI, for example
	// "https://pbx.example.com". The provider sends the payer back to
	// it.
	URL string `json:"url"`
	// MinTopUp and MaxTopUp are the limits of one top-up; default 5
	// and 200.
	MinTopUp float64 `json:"min_topup"`
	MaxTopUp float64 `json:"max_topup"`

	Stripe *StripeConfig `json:"stripe"`
	WHMCS  *WHMCSConfig  `json:"whmcs"`
}

// Payment is one payment. Money values are in 1/1000 of the currency,
// as in service/prepaid and service/billing.
type Payment struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Account     string    `json:"account"` // the prepaid account, the user or the client name
	Description string    `json:"description"`
	Amount      int64     `json:"amount"`
	Currency    string    `json:"currency"`
	Status      string    `json:"status"`
	Ref         string    `json:"ref,omitempty"`     // the ID at the provider: a Checkout Session or a WHMCS invoice
	PayURL      string    `json:"pay_url,omitempty"` // where the payer pays
	Created     time.Time `json:"created"`
	Due         time.Time `json:"due,omitzero"`
	Paid        time.Time `json:"paid,omitzero"`
}

// Open tells if the payer can still pay.
func (p Payment) Open() bool { return p.Status == StatusOpen || p.Status == StatusPending }

// Provider starts payments at a payment service.
type Provider interface {
	// Name returns the name for the logs and the GUI, for example
	// "Stripe".
	Name() string
	// Checkout starts the payment and returns its ID at the provider
	// and the address where the payer pays.
	Checkout(ctx context.Context, p Payment, returnURL string) (ref, payURL string, err error)
}

// Poller is a provider that D-PBX asks for the state of a payment, as
// it does not send events.
type Poller interface {
	// Paid tells if the payment of a reference is paid.
	Paid(ctx context.Context, ref string) (bool, error)
}

// Manager keeps the payments and starts them at the provider. It is
// safe for more than one goroutine.
type Manager struct {
	cfg      Config
	provider Provider
	log      *slog.Logger
	// OnPaid applies a paid payment, for example a top-up to the
	// prepaid account. The manager calls it once for each payment.
	OnPaid func(Payment) error

	mu   sync.Mutex
	list []*Payment
}

// New reads the payments of the file and makes the provider of the
// configuration.
func New(cfg Config, log *slog.Logger) (*Manager, error) {
	if cfg.Currency == "" {
		cfg.Currency = "USD"
	}
	cfg.Currency = strings.ToUpper(cfg.Currency)
	if cfg.File == "" {
		cfg.File = "/var/lib/dpbx/payments.json"
	}
	if cfg.MinTopUp == 0 {
		cfg.MinTopUp = 5
	}
	if cfg.MaxTopUp == 0 {
		cfg.MaxTopUp = 200
	}
	if cfg.MinTopUp < 0 || cfg.MaxTopUp < cfg.MinTopUp {
		return nil, errors.New("payments: min_topup and max_topup are not a range")
	}
	if log == nil {
		log = slog.Default()
	}
	m := &Manager{cfg: cfg, log: log}
	var err error
	switch cfg.Provider {
	case "stripe":
		m.provider, err = newStripe(cfg.Stripe, cfg.Currency)
	case "whmcs":
		m.provider, err = newWHMCS(cfg.WHMCS)
	default:
		err = fmt.Errorf("payments: provider %q is not stripe or whmcs", cfg.Provider)
	}
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(cfg.URL, "https://") && !strings.HasPrefix(cfg.URL, "http://") {
		return nil, errors.New("payments: url must be the http or https address of the web GUI")
	}
	var list []Payment
	if err := jsonfile.Read(cfg.File, &list); err != nil {
		return nil, err
	}
	for i := range list {
		m.list = append(m.list, &list[i])
	}
	return m, nil
}

// Provider returns the name of the provider.
func (m *Manager) Provider() string { return m.provider.Name() }

// Currency returns the currency of the payments.
func (m *Manager) Currency() string { return m.cfg.Currency }

// TopUpLimits returns the limits of one top-up, in 1/1000 of the
// currency.
func (m *Manager) TopUpLimits() (lo, hi int64) {
	return int64(m.cfg.MinTopUp*1000 + 0.5), int64(m.cfg.MaxTopUp*1000 + 0.5)
}

// save writes the payments to the file. m.mu is held.
func (m *Manager) save() error {
	list := make([]Payment, len(m.list))
	for i, p := range m.list {
		list[i] = *p
	}
	return jsonfile.Write(m.cfg.File, list)
}

// newID returns a random payment ID.
func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// List returns a copy of the payments, newest first. An account that
// is not "" gives only its payments.
func (m *Manager) List(account string) []Payment {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Payment
	for i := len(m.list) - 1; i >= 0; i-- {
		if p := m.list[i]; account == "" || p.Account == account {
			out = append(out, *p)
		}
	}
	return out
}

// Get returns a payment by its ID.
func (m *Manager) Get(id string) (Payment, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.find(id); p != nil {
		return *p, true
	}
	return Payment{}, false
}

// find returns a payment by its ID or its reference, or nil. m.mu is
// held.
func (m *Manager) find(key string) *Payment {
	for _, p := range m.list {
		if p.ID == key || (p.Ref != "" && p.Ref == key) {
			return p
		}
	}
	return nil
}

// Invoice adds an open invoice for an account.
//
//   - account: the user or the client that pays.
//   - description: the text on the invoice and at the provider.
//   - amount: in 1/1000 of the currency, more than 0.
//   - due: the last day to pay; zero for none.
func (m *Manager) Invoice(account, description string, amount int64, due time.Time) (Payment, error) {
	if account == "" || description == "" || amount <= 0 {
		return Payment{}, errors.New("payments: an invoice needs an account, a description and an amount")
	}
	return m.add(Payment{Kind: KindInvoice, Account: account, Description: description, Amount: amount, Due: due})
}

// add stores a new open payment.
func (m *Manager) add(p Payment) (Payment, error) {
	p.ID, p.Currency, p.Status, p.Created = newID(), m.cfg.Currency, StatusOpen, time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = append(m.list, &p)
	if err := m.save(); err != nil {
		m.list = m.list[:len(m.list)-1]
		return Payment{}, err
	}
	m.log.Info("payments: added", "id", p.ID, "kind", p.Kind, "account", p.Account, "amount", p.Amount)
	return p, nil
}

// TopUp adds a top-up of a prepaid account and starts it at the
// provider. It returns the payment with the address where the payer
// pays.
//
//   - account: the ID of the prepaid account.
//   - amount: in 1/1000 of the currency, in the top-up limits.
func (m *Manager) TopUp(ctx context.Context, account string, amount int64) (Payment, error) {
	if lo, hi := m.TopUpLimits(); amount < lo || amount > hi {
		return Payment{}, ErrAmount
	}
	p, err := m.add(Payment{Kind: KindTopUp, Account: account, Description: "Top-up of " + account, Amount: amount})
	if err != nil {
		return p, err
	}
	return m.Pay(ctx, p.ID)
}

// Pay starts an open payment at the provider, or returns a pending
// payment as it is. The payment then has its PayURL.
func (m *Manager) Pay(ctx context.Context, id string) (Payment, error) {
	m.mu.Lock()
	p := m.find(id)
	if p == nil {
		m.mu.Unlock()
		return Payment{}, ErrNotFound
	}
	cp := *p
	m.mu.Unlock()
	switch cp.Status {
	case StatusPending:
		return cp, nil
	case StatusOpen:
	default:
		return cp, ErrState
	}
	ref, url, err := m.provider.Checkout(ctx, cp, strings.TrimSuffix(m.cfg.URL, "/")+"/pay/done")
	if err != nil {
		return cp, fmt.Errorf("payments: %s: %w", m.provider.Name(), err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.Status != StatusOpen {
		return *p, ErrState // canceled or started while the provider answered
	}
	p.Status, p.Ref, p.PayURL = StatusPending, ref, url
	return *p, m.save()
}

// Cancel cancels a payment that is not paid. A payer can still pay at
// the provider; Settle then logs it and changes nothing.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.find(id)
	switch {
	case p == nil:
		return ErrNotFound
	case !p.Open():
		return ErrState
	}
	p.Status = StatusCanceled
	return m.save()
}

// Settle marks a payment as paid and runs OnPaid, once. It returns
// nil for a payment that is already paid.
//
//   - key: the ID or the reference of the payment.
//   - amount: the amount that the provider took, in 1/1000 of the
//     currency; it must be the amount of the payment.
func (m *Manager) Settle(key string, amount int64) error {
	m.mu.Lock()
	p := m.find(key)
	switch {
	case p == nil:
		m.mu.Unlock()
		return ErrNotFound
	case p.Status == StatusPaid:
		m.mu.Unlock()
		return nil
	case p.Status == StatusCanceled:
		m.mu.Unlock()
		m.log.Warn("payments: a canceled payment was paid; refund it at the provider", "id", p.ID, "ref", key)
		return ErrState
	case amount != p.Amount:
		m.mu.Unlock()
		return fmt.Errorf("%w: %s: paid %d, want %d", ErrAmount, p.ID, amount, p.Amount)
	}
	// Paid before OnPaid, so that a second event does not apply it
	// again; back to the old state if OnPaid fails, so that the
	// provider can send the event again.
	old := p.Status
	p.Status, p.Paid = StatusPaid, time.Now().UTC()
	cp := *p
	m.mu.Unlock()
	if m.OnPaid != nil {
		if err := m.OnPaid(cp); err != nil {
			m.mu.Lock()
			p.Status, p.Paid = old, time.Time{}
			m.mu.Unlock()
			return fmt.Errorf("payments: %s: %w", cp.ID, err)
		}
	}
	m.log.Info("payments: paid", "id", cp.ID, "kind", cp.Kind, "account", cp.Account, "amount", cp.Amount)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save()
}

// Poll asks a provider that sends no events for the state of each
// pending payment, every interval, until ctx ends. It does nothing for
// a provider that sends events.
func (m *Manager) Poll(ctx context.Context, every time.Duration) {
	pl, ok := m.provider.(Poller)
	if !ok {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.pollOnce(ctx, pl)
		}
	}
}

// pollOnce checks each pending payment once.
func (m *Manager) pollOnce(ctx context.Context, pl Poller) {
	m.mu.Lock()
	var pending []Payment
	for _, p := range m.list {
		if p.Status == StatusPending {
			pending = append(pending, *p)
		}
	}
	m.mu.Unlock()
	for _, p := range pending {
		paid, err := pl.Paid(ctx, p.Ref)
		if err != nil {
			m.log.Warn("payments: poll", "id", p.ID, "ref", p.Ref, "err", err)
			continue
		}
		if paid {
			if err := m.Settle(p.Ref, p.Amount); err != nil {
				m.log.Error("payments: settle", "id", p.ID, "err", err)
			}
		}
	}
}
