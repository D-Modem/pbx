// Package screen checks incoming calls from trunks before the dialplan
// runs them: a block list and an allow list of numbers, callers with no
// caller ID, the STIR/SHAKEN result of the carrier, and the caller name
// from a CNAM service. It implements core.Screener.
package screen

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "screen" object of the configuration file.
type Config struct {
	// Trunks are the trunks to screen. Empty: all trunks.
	Trunks []string `json:"trunks,omitempty"`
	// Block and Allow are numbers. A number that ends with "*" is a
	// prefix, for example "+1900*". Allow wins over all other rules.
	Block []string `json:"block,omitempty"`
	Allow []string `json:"allow,omitempty"`
	// Anonymous is the action for a call with no caller ID: "allow"
	// (the default), "screen" or "block".
	Anonymous string `json:"anonymous,omitempty"`
	// Failed is the action for a caller ID that failed the STIR/SHAKEN
	// check of the carrier: "allow", "screen" (the default) or "block".
	Failed string `json:"failed,omitempty"`
	// MinAttest is the lowest STIR/SHAKEN level that goes through with
	// no screen: "A", "B" or "C". Empty: the level is not checked. A
	// call that the carrier did not sign is below all levels.
	MinAttest string `json:"min_attest,omitempty"`
	// Context is the dialplan context of the calls to screen, for
	// example a menu that asks the caller to press 1. Empty: a call to
	// screen goes through.
	Context string `json:"context,omitempty"`
	// Country is the country code for numbers with no "+"; default "1".
	Country string `json:"country,omitempty"`
	// CNAM looks up the caller name when the trunk gives none.
	CNAM *CNAMConfig `json:"cnam,omitempty"`
}

// The actions of a rule.
const (
	actAllow  = "allow"
	actScreen = "screen"
	actBlock  = "block"
)

// rules is one checked configuration.
type rules struct {
	trunks       map[string]bool // nil: all
	block, allow list
	anonymous    string
	failed       string
	minAttest    int // 0: not checked; 1 for C, 2 for B, 3 for A
	context      string
	country      string
	cnam         *cnam
}

// Screen is the screen of incoming calls. SetConfig changes it while
// calls run.
type Screen struct {
	log   *slog.Logger
	rules atomic.Pointer[rules]
}

// New checks the configuration and makes the screen.
func New(cfg Config, log *slog.Logger) (*Screen, error) {
	if log == nil {
		log = slog.Default()
	}
	s := &Screen{log: log}
	return s, s.SetConfig(cfg)
}

// SetConfig checks a new configuration and uses it for the next calls.
// The CNAM cache stays when the CNAM settings do not change.
func (s *Screen) SetConfig(cfg Config) error {
	r := &rules{anonymous: cfg.Anonymous, failed: cfg.Failed, context: cfg.Context, country: cfg.Country}
	if r.anonymous == "" {
		r.anonymous = actAllow
	}
	if r.failed == "" {
		r.failed = actScreen
	}
	if r.country == "" {
		r.country = "1"
	}
	for _, a := range []string{r.anonymous, r.failed} {
		if a != actAllow && a != actScreen && a != actBlock {
			return fmt.Errorf("screen: action %q is not allow, screen or block", a)
		}
	}
	if strings.Trim(r.country, "0123456789") != "" {
		return fmt.Errorf("screen: country %q is not a country code", r.country)
	}
	switch strings.ToUpper(cfg.MinAttest) {
	case "":
	case "C":
		r.minAttest = 1
	case "B":
		r.minAttest = 2
	case "A":
		r.minAttest = 3
	default:
		return fmt.Errorf("screen: min_attest %q is not A, B or C", cfg.MinAttest)
	}
	if len(cfg.Trunks) > 0 {
		r.trunks = map[string]bool{}
		for _, t := range cfg.Trunks {
			r.trunks[t] = true
		}
	}
	var err error
	if r.block, err = newList(cfg.Block, r.country); err != nil {
		return fmt.Errorf("screen: block: %w", err)
	}
	if r.allow, err = newList(cfg.Allow, r.country); err != nil {
		return fmt.Errorf("screen: allow: %w", err)
	}
	if cfg.CNAM != nil {
		old := s.rules.Load()
		if old != nil && old.cnam != nil && old.cnam.cfg == *cfg.CNAM {
			r.cnam = old.cnam
		} else if r.cnam, err = newCNAM(*cfg.CNAM); err != nil {
			return err
		}
	}
	s.rules.Store(r)
	return nil
}

// Screen decides for one caller (core.Screener).
func (s *Screen) Screen(ctx context.Context, c guard.Caller) core.Verdict {
	r := s.rules.Load()
	if r.trunks != nil && !r.trunks[c.Trunk] {
		return core.Verdict{}
	}
	num := normalize(c.User, r.country)
	v := r.decide(num, c.Attest)
	if v.Block {
		s.log.Info("screen: call blocked", "from", num, "trunk", c.Trunk, "reason", v.Reason)
		return v
	}
	if c.Name == "" && r.cnam != nil && num != "" {
		v.Name = r.cnam.lookup(ctx, num, s.log)
	}
	if v.Context != "" {
		s.log.Info("screen: call screened", "from", num, "trunk", c.Trunk, "reason", v.Reason)
	}
	return v
}

// decide applies the rules to a number in E.164 form ("" for no caller
// ID) and its STIR/SHAKEN result.
func (r *rules) decide(num, attest string) core.Verdict {
	if num != "" && r.allow.match(num) {
		return core.Verdict{Reason: "allow list"}
	}
	if num != "" && r.block.match(num) {
		return core.Verdict{Block: true, Reason: "block list"}
	}
	act, reason := actAllow, ""
	switch {
	case num == "":
		act, reason = r.anonymous, "no caller ID"
	case attest == "failed":
		act, reason = r.failed, "STIR/SHAKEN check failed"
	case r.minAttest > 0 && level(attest) < r.minAttest:
		act, reason = actScreen, "STIR/SHAKEN level "+orNone(attest)
	}
	switch {
	case act == actBlock:
		return core.Verdict{Block: true, Reason: reason}
	case act == actScreen && r.context != "":
		return core.Verdict{Context: r.context, Reason: reason}
	}
	return core.Verdict{Reason: reason}
}

// level returns the order of an attestation: 3 for A, 2 for B, 1 for
// C, and 0 for none or unknown.
func level(attest string) int {
	switch attest {
	case "A":
		return 3
	case "B":
		return 2
	case "C":
		return 1
	}
	return 0
}

// orNone returns s, or "none" for "".
func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// list is a set of numbers and prefixes in E.164 form.
type list struct {
	exact    map[string]bool
	prefixes []string
}

// newList reads numbers and prefixes ("+1900*").
func newList(entries []string, country string) (list, error) {
	l := list{exact: map[string]bool{}}
	for _, e := range entries {
		p, isPrefix := strings.CutSuffix(strings.TrimSpace(e), "*")
		n := normalize(p, country)
		if isPrefix && strings.HasPrefix(p, "+") {
			n = "+" + digits(p)
		}
		if n == "" || (!isPrefix && len(n) < 3) {
			return l, fmt.Errorf("%q is not a number or a prefix", e)
		}
		if isPrefix {
			l.prefixes = append(l.prefixes, n)
		} else {
			l.exact[n] = true
		}
	}
	return l, nil
}

// match tells if a number is in the list.
func (l list) match(num string) bool {
	return l.exact[num] || slices.ContainsFunc(l.prefixes, func(p string) bool { return strings.HasPrefix(num, p) })
}

// digits returns the digits of s.
func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// normalize returns a caller ID in E.164 form: "+" and digits. A
// national number gets the country code; in North America (country
// "1"), a 10-digit number and an 11-digit number that starts with 1
// are national. A caller ID with no digits, or "anonymous", gives "".
func normalize(s, country string) string {
	s = strings.TrimSpace(s)
	d := digits(s)
	switch {
	case d == "":
		return ""
	case strings.HasPrefix(s, "+"):
		return "+" + d
	case country == "1" && len(d) == 11 && d[0] == '1':
		return "+" + d
	case country == "1" && len(d) == 10:
		return "+1" + d
	case country != "1" && strings.HasPrefix(d, "0") && !strings.HasPrefix(d, "00"):
		return "+" + country + d[1:] // a national number with a trunk prefix
	case strings.HasPrefix(d, "00"):
		return "+" + d[2:]
	}
	return d // a short number, for example a local extension
}
