// Package mtp3 routes the messages of SS7 user parts by point code, as
// MTP3 does (ITU-T Q.704), over M3UA associations. Each user part (for
// example ISUP) gets the messages to the local point code with its
// service indicator.
package mtp3

import (
	"fmt"
	"strconv"
	"strings"
)

// Format is the format of a point code.
type Format int

// The formats.
const (
	ITU  Format = iota // 14 bits, written 3-8-3, for example 2-100-3
	ANSI               // 24 bits, written 8-8-8, for example 1-2-3
)

// ParseFormat returns the format of a name: "itu" (the default for "")
// or "ansi".
func ParseFormat(s string) (Format, error) {
	switch strings.ToLower(s) {
	case "", "itu":
		return ITU, nil
	case "ansi":
		return ANSI, nil
	}
	return 0, fmt.Errorf("mtp3: point code format %q is not itu or ansi", s)
}

// widths returns the bit widths of the parts of a point code.
func (f Format) widths() []uint {
	if f == ANSI {
		return []uint{8, 8, 8}
	}
	return []uint{3, 8, 3}
}

// Max returns the highest point code of the format.
func (f Format) Max() uint32 {
	if f == ANSI {
		return 1<<24 - 1
	}
	return 1<<14 - 1
}

// ParsePC parses a point code: a decimal number, or the parts of the
// format separated by '-' or '.', for example "2-100-3".
func (f Format) ParsePC(s string) (uint32, error) {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '.' })
	if len(parts) == 1 {
		n, err := strconv.ParseUint(parts[0], 10, 32)
		if err != nil || uint32(n) > f.Max() {
			return 0, fmt.Errorf("mtp3: bad point code %q", s)
		}
		return uint32(n), nil
	}
	w := f.widths()
	if len(parts) != len(w) {
		return 0, fmt.Errorf("mtp3: point code %q does not have %d parts", s, len(w))
	}
	var pc uint32
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil || n >= 1<<w[i] {
			return 0, fmt.Errorf("mtp3: bad part %q of point code %q", p, s)
		}
		pc = pc<<w[i] | uint32(n)
	}
	return pc, nil
}

// FormatPC writes a point code in the parts of the format.
func (f Format) FormatPC(pc uint32) string {
	w := f.widths()
	parts := make([]string, len(w))
	for i := len(w) - 1; i >= 0; i-- {
		parts[i] = strconv.Itoa(int(pc & (1<<w[i] - 1)))
		pc >>= w[i]
	}
	return strings.Join(parts, "-")
}
