package core

import (
	"slices"
	"strings"
)

// A route key is a literal number, or a pattern if it starts with "_",
// as in Asterisk. The pattern characters are:
//
//	X     one digit 0-9
//	Z     one digit 1-9
//	N     one digit 2-9
//	[...] one character from the set, for example [15-7]
//	.     one or more characters (only at the end)
//	!     zero or more characters (only at the end)
//
// Other characters match themselves.

// isPattern tells if a route key is a pattern.
func isPattern(key string) bool { return strings.HasPrefix(key, "_") }

// match tells if a pattern (without the "_") matches a number.
func match(pattern, number string) bool {
	for pattern != "" {
		c := pattern[0]
		switch c {
		case '.':
			return number != ""
		case '!':
			return true
		}
		if number == "" {
			return false
		}
		d := number[0]
		switch c {
		case 'X', 'x':
			if d < '0' || d > '9' {
				return false
			}
		case 'Z', 'z':
			if d < '1' || d > '9' {
				return false
			}
		case 'N', 'n':
			if d < '2' || d > '9' {
				return false
			}
		case '[':
			end := strings.IndexByte(pattern, ']')
			if end < 0 || !inSet(pattern[1:end], d) {
				return false
			}
			pattern = pattern[end:]
		default:
			if c != d {
				return false
			}
		}
		pattern, number = pattern[1:], number[1:]
	}
	return number == ""
}

// inSet tells if c is in a set such as "15-7".
func inSet(set string, c byte) bool {
	for i := 0; i < len(set); i++ {
		if i+2 < len(set) && set[i+1] == '-' {
			if set[i] <= c && c <= set[i+2] {
				return true
			}
			i += 2
			continue
		}
		if set[i] == c {
			return true
		}
	}
	return false
}

// specificity gives a sort key: a pattern with more literal characters
// and fewer wildcards comes first. Thus "_2XX" comes before "_NXX", and
// "_NXX" before "_.".
func specificity(pattern string) (literals, open int) {
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case 'X', 'x', 'Z', 'z', 'N', 'n':
		case '[':
			if end := strings.IndexByte(pattern[i:], ']'); end > 0 {
				i += end
			}
		case '.', '!':
			open++
		default:
			literals++
		}
	}
	return literals, open
}

// sortPatterns puts the patterns in the order that Route tries them.
func sortPatterns(p []string) {
	slices.SortFunc(p, func(a, b string) int {
		la, oa := specificity(a)
		lb, ob := specificity(b)
		switch {
		case oa != ob:
			return oa - ob // closed patterns first
		case la != lb:
			return lb - la // more literals first
		case len(a) != len(b):
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
}
