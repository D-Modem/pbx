// Package billing rates the answered calls of a month and makes an
// invoice for each user, account code or tenant. The prices come from a
// rate table by number prefix, as in least-cost routing, but they are
// the prices to the users and not the prices of the trunks.
package billing

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/lcr"
	"github.com/D-Modem/pbx/system/store"
)

// The groups of the invoices (Config.By).
const (
	ByUser    = "user"    // one invoice for each caller
	ByAccount = "account" // one invoice for each account code (app.pinset)
	ByTenant  = "tenant"  // one invoice for all calls
)

// Config is the configuration of billing.
type Config struct {
	// Currency is the name of the currency on the invoices; default
	// "USD".
	Currency string `json:"currency"`
	// Rates are the prices of one minute by number prefix. The longest
	// prefix that matches the number is its rate.
	Rates []lcr.Rate `json:"rates"`
	// File is a CSV file of more rates: "prefix,rate[,name]".
	File string `json:"file"`
	// Minimum is the seconds that each call costs at least, and
	// Increment the billing step after it; for example 60 and 60, or
	// 6 and 6. Default 0 and 1 (each second).
	Minimum   int `json:"minimum"`
	Increment int `json:"increment"`
	// Connect is a fee for each answered call that has a rate.
	Connect float64 `json:"connect"`
	// Tax is the tax in percent of the total of the calls.
	Tax float64 `json:"tax"`
	// By is the group of each invoice: "user" (default), "account" or
	// "tenant". With "account", a call with no account code goes on the
	// invoice of its user.
	By string `json:"by"`
	// Trunks are the trunks of the calls to bill. Empty: each call that
	// went out on a trunk. A call to a local user is never billed.
	Trunks []string `json:"trunks"`
}

// Line is one call on an invoice. The money values are in 1/1000 of
// the currency.
type Line struct {
	Started time.Time
	Src     string        // the caller
	Number  string        // the number that the call went to, with no scheme or trunk
	Trunk   string        // the trunk that carried the call
	Talk    time.Duration // the time from the answer to the end
	Rate    int64         // the price of one minute, in 1/1000000 of the currency
	Cost    int64         // the price of the call, with the connect fee
	Rated   bool          // false: no rate matches the number, and the cost is 0
}

// Invoice is the calls of one group in one period. The money values are
// in 1/1000 of the currency.
type Invoice struct {
	Account  string // the user, the account code, or "" for the tenant
	Currency string
	From, To time.Time
	Lines    []Line
	Talk     time.Duration // the time of all calls
	Subtotal int64
	Tax      int64
	Total    int64
	Unrated  int // the calls with no rate
}

// Biller rates calls. It does not change after New, and is safe for
// more than one goroutine.
type Biller struct {
	cfg     Config
	rates   *lcr.Table
	tariff  module.Tariff // Minimum and Increment; Rate comes from each call
	connect int64         // 1/1000 of the currency
	trunks  map[string]bool
}

// New reads the rates and makes a biller.
func New(cfg Config) (*Biller, error) {
	if cfg.Currency == "" {
		cfg.Currency = "USD"
	}
	switch cfg.By {
	case "":
		cfg.By = ByUser
	case ByUser, ByAccount, ByTenant:
	default:
		return nil, fmt.Errorf("billing: by %q is not user, account or tenant", cfg.By)
	}
	if cfg.Minimum < 0 || cfg.Increment < 0 || cfg.Connect < 0 || cfg.Tax < 0 {
		return nil, fmt.Errorf("billing: minimum, increment, connect and tax cannot be less than 0")
	}
	rates, err := lcr.NewTable(cfg.Rates, cfg.File)
	if err != nil {
		return nil, fmt.Errorf("billing: %w", err)
	}
	b := &Biller{cfg: cfg, rates: rates, tariff: module.Tariff{Minimum: cfg.Minimum, Increment: cfg.Increment},
		connect: milli(cfg.Connect), trunks: map[string]bool{}}
	for _, t := range cfg.Trunks {
		b.trunks[t] = true
	}
	return b, nil
}

// milli returns a price in 1/1000 of the currency.
func milli(x float64) int64 { return int64(x*1000 + 0.5) }

// Currency returns the currency of the invoices.
func (b *Biller) Currency() string { return b.cfg.Currency }

// Rate returns the line of a call, and false if the call is not billed:
// it went to a local user, or to a trunk that Config.Trunks leaves out.
func (b *Biller) Rate(c store.BillCall) (Line, bool) {
	number, trunk, ok := outside(c.Peer)
	if !ok || len(b.trunks) > 0 && !b.trunks[trunk] {
		return Line{}, false
	}
	l := Line{Started: c.Started, Src: c.Src, Number: number, Trunk: trunk}
	if !c.Ended.IsZero() {
		l.Talk = c.Ended.Sub(c.Answered)
	}
	digits := strings.TrimPrefix(number, "+")
	if strings.Trim(digits, "0123456789") != "" {
		return l, true // not a number: no rate
	}
	if l.Rate, l.Rated = b.rates.Lookup(digits); l.Rated {
		t := b.tariff
		t.Rate = l.Rate
		l.Cost = t.Cost(l.Talk) + b.connect
	}
	return l, true
}

// outside splits a target that went out on a trunk, for example
// "sip:+15551234567@pstn", into its number and its trunk. A target
// with no "@" is a local user.
func outside(peer string) (number, trunk string, ok bool) {
	_, rest, found := strings.Cut(peer, ":")
	if !found {
		return "", "", false
	}
	number, trunk, ok = strings.Cut(rest, "@")
	if i := strings.IndexAny(trunk, ";:"); i >= 0 {
		trunk = trunk[:i] // parameters or a port
	}
	return number, trunk, ok && number != "" && trunk != ""
}

// group returns the invoice of a call.
func (b *Biller) group(c store.BillCall) string {
	switch {
	case b.cfg.By == ByTenant:
		return ""
	case b.cfg.By == ByAccount && c.Account != "":
		return c.Account
	}
	return c.Src
}

// Source gives the calls of a period to a function: store.Store does
// it with BillCalls.
type Source interface {
	BillCalls(ctx context.Context, tenant int64, from, to time.Time, fn func(store.BillCall) error) error
}

// Invoices rates the calls of a tenant in a period and returns one
// invoice for each group that has a billed call, in the order of the
// group name.
//
//   - from, to: the calls that started at or after from, and before to.
func (b *Biller) Invoices(ctx context.Context, src Source, tenant int64, from, to time.Time) ([]Invoice, error) {
	by := map[string]*Invoice{}
	err := src.BillCalls(ctx, tenant, from, to, func(c store.BillCall) error {
		l, ok := b.Rate(c)
		if !ok {
			return nil
		}
		key := b.group(c)
		inv := by[key]
		if inv == nil {
			inv = &Invoice{Account: key, Currency: b.cfg.Currency, From: from, To: to}
			by[key] = inv
		}
		inv.Lines = append(inv.Lines, l)
		inv.Talk += l.Talk
		inv.Subtotal += l.Cost
		if !l.Rated {
			inv.Unrated++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]Invoice, 0, len(by))
	for _, inv := range by {
		inv.Tax = int64(float64(inv.Subtotal)*b.cfg.Tax/100 + 0.5)
		inv.Total = inv.Subtotal + inv.Tax
		out = append(out, *inv)
	}
	slices.SortFunc(out, func(x, y Invoice) int { return cmp.Compare(x.Account, y.Account) })
	return out, nil
}

// Month returns the start of the month of t and the start of the next
// month, in the location of t.
func Month(t time.Time) (from, to time.Time) {
	from = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return from, from.AddDate(0, 1, 0)
}

// PerMinute formats a rate in 1/1000000 of the currency per minute
// with no extra zeros, for example 12000 as "0.012".
func PerMinute(micro int64) string { return strconv.FormatFloat(float64(micro)/1e6, 'f', -1, 64) }

// Money formats a value in 1/1000 of the currency with two decimals,
// rounded half up, for example 1235 as "1.24".
func Money(v int64) string {
	cents := (v + 5) / 10
	if v < 0 {
		cents = (v - 5) / 10
	}
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
