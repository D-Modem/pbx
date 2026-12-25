package keylabels

import (
	"fmt"
	"strconv"
	"strings"
)

// Paper is a sheet size in millimetres, portrait (W <= H) unless the
// caller turned it.
type Paper struct {
	Name string  `json:"name"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// Papers are the named paper sizes, in the order of the GUI list.
var Papers = []Paper{
	{"letter", 215.9, 279.4},
	{"a4", 210, 297},
	{"legal", 215.9, 355.6},
	{"tabloid", 279.4, 431.8},
	{"executive", 184.15, 266.7},
	{"half-letter", 139.7, 215.9},
	{"a3", 297, 420},
	{"a5", 148, 210},
	{"a6", 105, 148},
	{"b4", 250, 353},
	{"b5", 176, 250},
}

// The limits of a custom paper size, in millimetres.
const (
	minPaper = 50
	maxPaper = 1200
)

// ParsePaper returns a paper size.
//
//   - name: a name of Papers ("ledger" is tabloid in landscape), or a
//     custom size "WxH" in millimetres, or "WxHin" in inches, for
//     example "100x150" or "4x6in".
//   - landscape: true turns the sheet so that the long side is
//     horizontal.
func ParsePaper(name string, landscape bool) (Paper, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "ledger" {
		name, landscape = "tabloid", true
	}
	p, err := lookupPaper(name)
	if err != nil {
		return Paper{}, err
	}
	if landscape != (p.W > p.H) {
		p.W, p.H = p.H, p.W
	}
	return p, nil
}

// lookupPaper finds a named size or parses a custom size.
func lookupPaper(name string) (Paper, error) {
	for _, p := range Papers {
		if p.Name == name {
			return p, nil
		}
	}
	scale := 1.0
	dims := name
	if d, ok := strings.CutSuffix(name, "in"); ok {
		dims, scale = d, 25.4
	} else {
		dims = strings.TrimSuffix(dims, "mm")
	}
	ws, hs, ok := strings.Cut(dims, "x")
	w, errW := strconv.ParseFloat(strings.TrimSpace(ws), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(hs), 64)
	if !ok || errW != nil || errH != nil {
		return Paper{}, fmt.Errorf("keylabels: paper %q is not a known size or WxH", name)
	}
	w, h = w*scale, h*scale
	if w < minPaper || h < minPaper || w > maxPaper || h > maxPaper {
		return Paper{}, fmt.Errorf("keylabels: paper %q must be %d to %d mm on each side", name, minPaper, maxPaper)
	}
	return Paper{Name: name, W: w, H: h}, nil
}
