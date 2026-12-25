package keylabels

import (
	"errors"
	"fmt"
	"slices"
)

// Template is the content of a template file: one phone or key module
// and the paper strips that go under the clear covers of its keys.
type Template struct {
	Name    string `json:"name"`    // the file name with no ".json"; set by the loader
	Extends string `json:"extends"` // the parent template; empty for none
	// Abstract is true for a family template that only other templates
	// extend. It is not in the list.
	Abstract bool     `json:"abstract"`
	Vendor   string   `json:"vendor"`
	Models   []string `json:"models"`
	// Profiles are the provisioning profiles of the phone. The device
	// page uses them to select the template of a device.
	Profiles []string `json:"profiles"`
	// Status tells where the sizes come from: "tested" (checked on a
	// real phone), "published" (measured from a label template of the
	// vendor, or a template made to fit the phone; Source tells which)
	// or "untested" (an estimate).
	Status string `json:"status"`
	Source string `json:"source"` // the document that the sizes come from
	Note   string `json:"note"`   // a note for the sysop, for example how to put in the strip
	// Defaults are the strip values that each strip gets if it does not
	// set them.
	Defaults Strip   `json:"defaults"`
	Strips   []Strip `json:"strips"`
}

// Strip is one paper strip. The keys are a grid of cells: Columns
// cells across and Rows cells down, inside the margins.
type Strip struct {
	Name    string  `json:"name"`    // for example "Left keys"
	Width   float64 `json:"width"`   // mm
	Height  float64 `json:"height"`  // mm
	Columns int     `json:"columns"` // default 1
	Rows    int     `json:"rows"`
	// First is the number of the key in the first cell; default 1.
	// Key numbers count from 1 over all strips of the phone.
	First int `json:"first"`
	// Order is "down" (the default: down each column, then the next
	// column) or "across" (across each row, then the next row).
	Order string `json:"order"`
	// Margins of the cell grid in mm: [top, right, bottom, left].
	Margin []float64 `json:"margin"`
	// Gap is the space in mm between two rows of cells, for a strip
	// whose labels have space between them; default 0.
	Gap float64 `json:"gap"`
	// Header is the height in mm of a band at the top of the strip,
	// above the keys, for the company brand; 0 for none. Set it only if
	// the cover of the phone has a clear area there.
	Header float64 `json:"header"`
	Align  string  `json:"align"` // "left" (the default), "center" or "right"
	// Lines is the most lines of text in a cell; default 2.
	Lines int `json:"lines"`
	// Font is the largest font size in points; default 8. Text that is
	// too long gets a smaller size, down to 4 points.
	Font float64 `json:"font"`
	// Dividers is "lines" (the default) for a line between the cells,
	// or "none".
	Dividers string `json:"dividers"`
	// BoldFirst writes the first line of each cell in bold.
	BoldFirst *bool `json:"bold_first"`
}

// The known values of the strip fields.
var (
	knownStatus   = []string{"tested", "published", "untested"}
	knownOrder    = []string{"down", "across"}
	knownAlign    = []string{"left", "center", "right"}
	knownDividers = []string{"lines", "none"}
)

// merge returns a child template on top of its parent. Each value
// that the child does not set comes from the parent. The defaults merge
// field by field; strips replace the strips of the parent.
func merge(parent, child Template) Template {
	out := child
	fill(&out.Vendor, parent.Vendor)
	fill(&out.Status, parent.Status)
	fill(&out.Source, parent.Source)
	fill(&out.Note, parent.Note)
	fillSlice(&out.Models, parent.Models)
	fillSlice(&out.Profiles, parent.Profiles)
	fillSlice(&out.Strips, parent.Strips)
	out.Defaults = child.Defaults.over(parent.Defaults)
	return out
}

// over returns s with each field that it does not set taken from base.
// The geometry fields (Width, Height, Rows and the others) can also
// come from the defaults, for a family of phones with the same strip.
func (s Strip) over(base Strip) Strip {
	fill(&s.Name, base.Name)
	fill(&s.Order, base.Order)
	fill(&s.Align, base.Align)
	fill(&s.Dividers, base.Dividers)
	fill(&s.Width, base.Width)
	fill(&s.Height, base.Height)
	fill(&s.Columns, base.Columns)
	fill(&s.Rows, base.Rows)
	fill(&s.First, base.First)
	fill(&s.Lines, base.Lines)
	fill(&s.Font, base.Font)
	fill(&s.Header, base.Header)
	fill(&s.Gap, base.Gap)
	fillSlice(&s.Margin, base.Margin)
	fill(&s.BoldFirst, base.BoldFirst)
	return s
}

// withBuiltIn returns the strip with the built-in defaults on the
// fields that are still not set.
func (s Strip) withBuiltIn() Strip {
	no := false
	return s.over(Strip{Columns: 1, First: 1, Order: "down", Align: "left", Lines: 2, Font: 8,
		Dividers: "lines", Margin: []float64{0, 0, 0, 0}, BoldFirst: &no})
}

// fill sets *dst to v if *dst is the zero value.
func fill[T comparable](dst *T, v T) {
	var zero T
	if *dst == zero {
		*dst = v
	}
}

// fillSlice sets *dst to v if *dst is empty.
func fillSlice[T any](dst *[]T, v []T) {
	if len(*dst) == 0 {
		*dst = v
	}
}

// resolved returns the strips of the template with the template
// defaults and the built-in defaults applied.
func (t *Template) resolved() []Strip {
	out := make([]Strip, len(t.Strips))
	for i, s := range t.Strips {
		out[i] = s.over(t.Defaults).withBuiltIn()
	}
	return out
}

// Keys returns the number of keys of the template: the highest key
// number of its strips.
func (t *Template) Keys() int {
	n := 0
	for _, s := range t.resolved() {
		n = max(n, s.First+s.Columns*s.Rows-1)
	}
	return n
}

// Title returns the vendor and the models, for example
// "Snom 320, 360, 370".
func (t *Template) Title() string {
	title := t.Vendor
	for i, m := range t.Models {
		if i == 0 {
			title += " " + m
		} else {
			title += ", " + m
		}
	}
	return title
}

// validate checks a resolved template.
func (t *Template) validate() error {
	if t.Abstract {
		return nil
	}
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if len(t.Models) == 0 {
		bad("no models")
	}
	if len(t.Strips) == 0 {
		bad("no strips")
	}
	if !slices.Contains(knownStatus, t.Status) {
		bad("status %q is not tested, published or untested", t.Status)
	}
	for i, s := range t.resolved() {
		where := fmt.Sprintf("strip %d (%s)", i+1, s.Name)
		if s.Width <= 0 || s.Height <= 0 || s.Width > maxPaper || s.Height > maxPaper {
			bad("%s: width and height must be 0 to %d mm", where, maxPaper)
		}
		if s.Rows < 1 || s.Columns < 1 || s.First < 1 || s.Lines < 1 || s.Font < minFont {
			bad("%s: rows, columns, first and lines must be 1 or more, and font %g or more", where, minFont)
		}
		if len(s.Margin) != 4 {
			bad("%s: margin must have 4 values", where)
		} else if s.Gap < 0 || s.Gap*float64(s.Rows-1) >= s.Height-s.Margin[0]-s.Header-s.Margin[2] || s.Header < 0 || s.Margin[0]+s.Header+s.Margin[2] >= s.Height || s.Margin[1]+s.Margin[3] >= s.Width {
			bad("%s: the margins are larger than the strip", where)
		}
		if !slices.Contains(knownOrder, s.Order) {
			bad("%s: order %q is not down or across", where, s.Order)
		}
		if !slices.Contains(knownAlign, s.Align) {
			bad("%s: align %q is not left, center or right", where, s.Align)
		}
		if !slices.Contains(knownDividers, s.Dividers) {
			bad("%s: dividers %q is not lines or none", where, s.Dividers)
		}
	}
	return errors.Join(errs...)
}
