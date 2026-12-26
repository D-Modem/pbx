package dial

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// RingConfig is the distinctive ring of app.dial and app.hunt: a ring
// pattern for each route or each caller. The phone or ATA gets the
// pattern in the Alert-Info header of the INVITE, and rings with its
// cadence. A fax machine or a modem on a shared line can then answer
// only its own pattern.
type RingConfig struct {
	// Patterns are the Alert-Info values, by pattern name. They add to
	// the built-in patterns dr1 to dr5, or replace them.
	Patterns map[string]string `json:"patterns"`
	// Callers give a pattern name to the calls from a caller number. A
	// number that ends with "*" is a prefix. The longest match wins.
	Callers map[string]string `json:"callers"`
}

// defaultPatterns are the five distinctive ring patterns of Telcordia
// GR-506 (Bellcore dr1 to dr5). Most phones and ATAs know these names,
// in the info parameter or at the end of the URI.
var defaultPatterns = func() map[string]string {
	m := map[string]string{}
	for i := 1; i <= 5; i++ {
		m[fmt.Sprintf("dr%d", i)] = fmt.Sprintf("<http://127.0.0.1/Bellcore-dr%d>;info=Bellcore-dr%d", i, i)
	}
	return m
}()

// rings finds the Alert-Info value of a call.
type rings struct {
	patterns map[string]string // the Alert-Info value, by pattern name
	exact    map[string]string // the pattern name, by caller number
	prefixes []prefixRing      // longest prefix first
}

// prefixRing is the pattern of the numbers that start with a prefix.
type prefixRing struct {
	prefix, name string
}

// newRings checks a RingConfig and returns its lookup.
//
//   - c: the configuration.
func newRings(c RingConfig) (*rings, error) {
	r := &rings{patterns: map[string]string{}, exact: map[string]string{}}
	for k, v := range defaultPatterns {
		r.patterns[k] = v
	}
	for k, v := range c.Patterns {
		// A line break would start a new SIP header.
		if strings.ContainsAny(v, "\r\n") || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("rings: pattern %q has no value or a line break", k)
		}
		r.patterns[k] = v
	}
	for num, name := range c.Callers {
		if _, ok := r.patterns[name]; !ok {
			return nil, fmt.Errorf("rings: caller %q has the unknown pattern %q", num, name)
		}
		if p, ok := strings.CutSuffix(num, "*"); ok {
			r.prefixes = append(r.prefixes, prefixRing{p, name})
		} else {
			r.exact[num] = name
		}
	}
	// Longest prefix first; equal lengths in the order of the text, so
	// that the result does not change between starts.
	slices.SortFunc(r.prefixes, func(a, b prefixRing) int {
		return cmp.Or(cmp.Compare(len(b.prefix), len(a.prefix)), strings.Compare(a.prefix, b.prefix))
	})
	return r, nil
}

// alertInfo returns the Alert-Info value of a call, or "" for the usual
// ring.
//
//   - option: the pattern name of the route (option "alert=name"); it
//     wins over the caller.
//   - caller: the caller number.
func (r *rings) alertInfo(option, caller string) string {
	if r == nil {
		return ""
	}
	if option != "" {
		return r.patterns[option]
	}
	if name, ok := r.exact[caller]; ok {
		return r.patterns[name]
	}
	for _, p := range r.prefixes {
		if strings.HasPrefix(caller, p.prefix) {
			return r.patterns[p.name]
		}
	}
	return ""
}
