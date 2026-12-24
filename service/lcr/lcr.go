// Package lcr is least-cost routing: rate tables by number prefix for
// each trunk, and the order of the trunks for a number, the lowest
// price first.
package lcr

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/D-Modem/pbx/module"
)

// Config is the configuration of least-cost routing.
type Config struct {
	// Trunks are the trunks that can carry the calls, with their
	// rates. For the same rate, the trunk that comes first is first.
	Trunks []Trunk `json:"trunks"`
	// MaxRate is the highest price of one minute; a number that costs
	// more on all trunks is refused. 0 for no limit.
	MaxRate float64 `json:"max_rate"`
}

// Trunk is one trunk of least-cost routing.
type Trunk struct {
	Name string `json:"name"` // the trunk, for the logs and the default target
	// Target is the dial target, with {number} for the number; default
	// "sip:{number}@NAME".
	Target string `json:"target"`
	// Rates are the prices of the trunk by number prefix.
	Rates []Rate `json:"rates"`
	// File is a CSV file of more rates: "prefix,rate" on each line,
	// with an optional third field (a name) and an optional header.
	File string `json:"file"`
	// Minimum is the seconds that each answered call costs at least,
	// and Increment the billing step after it; for example 60 and 60,
	// or 6 and 6. Default 0 and 1 (each second).
	Minimum   int `json:"minimum"`
	Increment int `json:"increment"`
}

// Rate is the price of one minute to the numbers that start with
// Prefix. The longest prefix that matches a number is its rate.
type Rate struct {
	Prefix string  `json:"prefix"` // digits, for example "1" or "44"; "" matches all numbers
	Rate   float64 `json:"rate"`   // the price of one minute, in the currency
}

// Choice is one trunk for a number, with its price.
type Choice struct {
	Trunk  string
	Target string // the dial target of the number
	Tariff module.Tariff
}

// Plan is the rate tables of all trunks. It does not change after New.
type Plan struct {
	trunks  []table
	maxRate int64 // micro-units per minute; 0 for no limit
}

// table is the rates of one trunk.
type table struct {
	Trunk
	*Table
}

// Table is a rate table by number prefix. Least-cost routing has one
// for each trunk, and billing has one for the prices to the users. It
// does not change after NewTable.
type Table struct {
	rates  map[string]int64 // prefix to micro-units per minute
	maxLen int              // the longest prefix
}

// NewTable makes a rate table.
//
//   - rates: the rates of the configuration.
//   - file: a CSV file of more rates ("prefix,rate[,name]"); empty for
//     none. A rate in the file replaces a rate with the same prefix.
func NewTable(rates []Rate, file string) (*Table, error) {
	t := &Table{rates: map[string]int64{}}
	for _, r := range rates {
		if err := t.add(r.Prefix, micro(r.Rate)); err != nil {
			return nil, err
		}
	}
	if file != "" {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if err := t.readCSV(f); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
	return t, nil
}

// micro returns a price in 1/1000000 of the currency.
func micro(x float64) int64 { return int64(math.Round(x * 1e6)) }

// New reads the rates of each trunk and makes the plan.
func New(cfg Config) (*Plan, error) {
	p := &Plan{maxRate: micro(cfg.MaxRate)}
	seen := map[string]bool{}
	for _, t := range cfg.Trunks {
		if t.Name == "" || seen[t.Name] {
			return nil, fmt.Errorf("lcr: trunk name %q is empty or not unique", t.Name)
		}
		seen[t.Name] = true
		if t.Target == "" {
			t.Target = "sip:{number}@" + t.Name
		}
		if !strings.Contains(t.Target, "{number}") {
			return nil, fmt.Errorf("lcr: trunk %s: the target has no {number}", t.Name)
		}
		if t.Minimum < 0 || t.Increment < 0 {
			return nil, fmt.Errorf("lcr: trunk %s: minimum and increment cannot be less than 0", t.Name)
		}
		rates, err := NewTable(t.Rates, t.File)
		if err != nil {
			return nil, fmt.Errorf("lcr: trunk %s: %w", t.Name, err)
		}
		p.trunks = append(p.trunks, table{Trunk: t, Table: rates})
	}
	return p, nil
}

// add adds a rate. A prefix has only digits.
func (t *Table) add(prefix string, rate int64) error {
	if strings.Trim(prefix, "0123456789") != "" {
		return fmt.Errorf("prefix %q has a character that is not a digit", prefix)
	}
	if rate < 0 {
		return fmt.Errorf("prefix %q: the rate is less than 0", prefix)
	}
	t.rates[prefix] = rate
	t.maxLen = max(t.maxLen, len(prefix))
	return nil
}

// readCSV adds the rates of a CSV file: "prefix,rate[,name]". A first
// line whose rate is not a number is a header.
func (t *Table) readCSV(r io.Reader) error {
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, ",")
		if len(f) < 2 {
			return fmt.Errorf("line %d: need prefix,rate", n)
		}
		prefix := strings.TrimPrefix(strings.Trim(f[0], ` "`), "+")
		rate, err := strconv.ParseFloat(strings.Trim(f[1], ` "`), 64)
		if err != nil {
			if n == 1 {
				continue // a header
			}
			return fmt.Errorf("line %d: rate %q: %w", n, f[1], err)
		}
		if err := t.add(prefix, micro(rate)); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
	}
	return sc.Err()
}

// Lookup returns the rate of the longest prefix that matches a number,
// in 1/1000000 of the currency per minute.
//
//   - number: the digits of the number, with no "+".
func (t *Table) Lookup(number string) (int64, bool) {
	for l := min(len(number), t.maxLen); l >= 0; l-- {
		if r, ok := t.rates[number[:l]]; ok {
			return r, true
		}
	}
	return 0, false
}

// ErrNoRoute is the error of Choose when no trunk has a rate for the
// number, or all rates are over MaxRate.
var ErrNoRoute = errors.New("lcr: no trunk has a rate for the number")

// Choose returns the trunks that have a rate for a number, the lowest
// rate first. For the same rate, the order of the configuration stays.
//
//   - number: the number, with or without "+"; it must have only
//     digits after that.
func (p *Plan) Choose(number string) ([]Choice, error) {
	digits := strings.TrimPrefix(number, "+")
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return nil, fmt.Errorf("lcr: %q is not a number", number)
	}
	var out []Choice
	for _, t := range p.trunks {
		r, ok := t.Lookup(digits)
		if !ok || (p.maxRate > 0 && r > p.maxRate) {
			continue
		}
		out = append(out, Choice{
			Trunk:  t.Name,
			Target: strings.ReplaceAll(t.Target, "{number}", number),
			Tariff: module.Tariff{Rate: r, Minimum: t.Minimum, Increment: t.Increment},
		})
	}
	if len(out) == 0 {
		return nil, ErrNoRoute
	}
	slices.SortStableFunc(out, func(a, b Choice) int { return cmp.Compare(a.Tariff.Rate, b.Tariff.Rate) })
	return out, nil
}
