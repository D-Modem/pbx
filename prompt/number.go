package prompt

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Number returns the prompt names that say a whole number in English,
// with the file names of the Asterisk sets, as the "say number"
// function of Asterisk does. For example, 1234 gives "digits/1",
// "digits/thousand", "digits/2", "digits/hundred", "digits/30",
// "digits/4".
//
//   - n: the number; a negative number starts with "digits/minus".
func Number(n int) []string {
	if n == 0 {
		return []string{"digits/0"}
	}
	var out []string
	if n < 0 {
		out = append(out, "digits/minus")
		if n == math.MinInt {
			// -n overflows; say the last digit apart.
			return append(append(out, Number(-(n/10))...), Number(-(n % 10))...)
		}
		n = -n
	}
	return appendNumber(out, n)
}

// scales are the words of the large units, from the largest.
var scales = []struct {
	size int
	name string
}{
	{1_000_000_000, "digits/billion"},
	{1_000_000, "digits/million"},
	{1_000, "digits/thousand"},
}

// appendNumber appends the names of a positive number.
func appendNumber(out []string, n int) []string {
	for _, sc := range scales {
		if n >= sc.size {
			out = append(appendNumber(out, n/sc.size), sc.name)
			n %= sc.size
		}
	}
	if n >= 100 {
		out = append(out, digit(n/100), "digits/hundred")
		n %= 100
	}
	switch {
	case n >= 20:
		out = append(out, digit(n/10*10))
		if n%10 != 0 {
			out = append(out, digit(n%10))
		}
	case n > 0:
		out = append(out, digit(n))
	}
	return out
}

// digit returns the name of a number that has its own file: 0 to 19,
// and the tens.
func digit(n int) string { return "digits/" + strconv.Itoa(n) }

// DigitNames returns the prompt names that say each character of s,
// one by one, as Digits does for speech: "201" gives "digits/2",
// "digits/0", "digits/1". Letters use the "letters" folder. Other
// characters are skipped.
//
//   - s: the digits, for example a caller ID.
func DigitNames(s string) []string {
	var out []string
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			out = append(out, digit(int(r-'0')))
		case r == '*':
			out = append(out, "digits/star")
		case r == '#':
			out = append(out, "digits/pound")
		case r < unicode.MaxASCII && unicode.IsLetter(r):
			out = append(out, "letters/"+string(unicode.ToLower(r)))
		}
	}
	return out
}

// Names returns the prompt names of a list in the dialplan, for the
// "prompt=" option of the voice apps. The items are separated by "+".
// An item "number:N" says the number N (Number), and "digits:N" says
// each character of N (DigitNames). Each other item is a prompt name.
// For example, "vm-youhave+number:3+vm-messages".
//
//   - spec: the list.
func Names(spec string) ([]string, error) {
	var out []string
	for item := range strings.SplitSeq(spec, "+") {
		switch {
		case strings.HasPrefix(item, "number:"):
			n, err := strconv.Atoi(strings.TrimPrefix(item, "number:"))
			if err != nil {
				return nil, fmt.Errorf("prompt: %q is not a whole number", item)
			}
			out = append(out, Number(n)...)
		case strings.HasPrefix(item, "digits:"):
			out = append(out, DigitNames(strings.TrimPrefix(item, "digits:"))...)
		case ValidName(item):
			out = append(out, item)
		default:
			return nil, fmt.Errorf("prompt: %q is not a prompt name", item)
		}
	}
	return out, nil
}
