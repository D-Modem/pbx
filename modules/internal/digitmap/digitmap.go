// Package digitmap tells when a caller on a phone has dialled a full
// number. The channels of phones that send one key at a time use it:
// analog phones (channel.fxs) and SCCP phones (channel.sccp).
package digitmap

import (
	"fmt"
	"strings"
)

// Map tells when a caller has dialled a full number, so that the call
// starts with no wait. It holds dialplan
// patterns: "_" then X (0-9), Z (1-9), N (2-9), [sets], "." (one or
// more digits) and "!" (zero or more digits), or literal numbers.
type Map []string

// New checks the patterns.
//
//   - patterns: for example ["911", "_NXXNXXXXXX", "_1NXXNXXXXXX"].
func New(patterns []string) (Map, error) {
	for _, p := range patterns {
		body, isPattern := strings.CutPrefix(p, "_")
		if p == "" || (isPattern && body == "") {
			return nil, fmt.Errorf("digit map: empty pattern")
		}
		if isPattern && strings.Count(body, "[") != strings.Count(body, "]") {
			return nil, fmt.Errorf("digit map: %q has a [ with no ]", p)
		}
	}
	return Map(patterns), nil
}

// Check tells if the digits match a pattern (complete), and if more
// digits can match a pattern (more). With no patterns, nothing is
// complete and more digits can always come.
//
//   - digits: the digits dialled until now.
func (m Map) Check(digits string) (complete, more bool) {
	if len(m) == 0 {
		return false, true
	}
	for _, p := range m {
		c, x := matchDigits(p, digits)
		complete, more = complete || c, more || x
	}
	return complete, more
}

// matchDigits compares digits with one pattern. full tells that the
// digits match it; longer tells that the digits followed by more
// digits can match it.
//
//   - p: a pattern ("_" first) or a literal number.
//   - digits: the digits.
func matchDigits(p, digits string) (full, longer bool) {
	body, isPattern := strings.CutPrefix(p, "_")
	if !isPattern {
		return p == digits, len(p) > len(digits) && strings.HasPrefix(p, digits)
	}
	return walk(body, digits)
}

// walk matches the rest of a pattern body with the rest of the digits.
func walk(body, digits string) (full, longer bool) {
	if body == "" {
		return digits == "", false
	}
	switch body[0] {
	case '.', '!':
		// "." takes one or more digits, "!" zero or more: all the
		// rest matches, and more can always come.
		return digits != "" || body[0] == '!', true
	}
	set, rest := body[:1], body[1:]
	if body[0] == '[' {
		end := strings.IndexByte(body, ']')
		set, rest = body[1:end], body[end+1:]
	}
	if digits == "" {
		// The digits end before the pattern: more digits can match.
		return false, true
	}
	if !inSet(set, digits[0]) {
		return false, false
	}
	return walk(rest, digits[1:])
}

// inSet tells if a digit fits one place of a pattern: X, Z, N, a
// literal, or the content of [ ] with ranges such as "1-5".
func inSet(set string, d byte) bool {
	switch set {
	case "X", "x":
		return d >= '0' && d <= '9'
	case "Z", "z":
		return d >= '1' && d <= '9'
	case "N", "n":
		return d >= '2' && d <= '9'
	}
	for i := 0; i < len(set); i++ {
		if i+2 < len(set) && set[i+1] == '-' {
			if d >= set[i] && d <= set[i+2] {
				return true
			}
			i += 2
			continue
		}
		if set[i] == d {
			return true
		}
	}
	return false
}
