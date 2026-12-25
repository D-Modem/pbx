package console

import (
	"fmt"
	"slices"
	"strings"
)

// Home changes the look of the status screen. The zero value is the
// standard screen.
type Home struct {
	// Title is the first line. Empty: "D-PBX" and the version.
	Title string
	// Lines are more lines of text under the uptime, for example the
	// owner or a support number. The top half shows as many as fit.
	Lines []string
	// Color is the background of the top half. Empty: magenta, the
	// purple of D-PBX. Refer to ParseColor.
	Color string
	// Hide are the items that the screen does not show: the names of
	// HomeItems.
	Hide []string
}

// HomeItems are the items of the status screen that Home.Hide can hide.
var HomeItems = []string{"asset_tag", "hostname", "hardware", "uptime", "status", "alarms", "web"}

// colorNames are the names of the colors, in the order of Color.
var colorNames = []string{"black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"}

// ParseColor returns the color of a name: black, red, green, yellow,
// blue, magenta, cyan or white. The empty name is magenta.
//
//   - name: the name, in any case.
func ParseColor(name string) (Color, error) {
	if name == "" {
		return Magenta, nil
	}
	if i := slices.Index(colorNames, strings.ToLower(name)); i >= 0 {
		return Color(i), nil
	}
	return 0, fmt.Errorf("color %q: use one of %s", name, strings.Join(colorNames, ", "))
}

// Validate checks the color and the hidden items.
func (h Home) Validate() error {
	if _, err := ParseColor(h.Color); err != nil {
		return err
	}
	for _, item := range h.Hide {
		if !slices.Contains(HomeItems, item) {
			return fmt.Errorf("hide %q: use one of %s", item, strings.Join(HomeItems, ", "))
		}
	}
	return nil
}

// shows tells whether the status screen shows an item.
//
//   - item: a name of HomeItems.
func (h Home) shows(item string) bool { return !slices.Contains(h.Hide, item) }

// topStyles returns the styles of the top half: plain and bold. A
// critical, major or minor alarm sets the background to red, orange or
// yellow; else it is Color. The text is black on a light background, so
// that it can be read. Black text is never bold, because bold black is
// gray on the Linux console.
//
//   - al: the active alarms of each severity, or nil.
func (h Home) topStyles(al map[string]int) (Style, Style) {
	var st Style
	if l, ok := worstAlarm(al); ok && l.top != (Style{}) {
		st = l.top
	} else {
		bg, err := ParseColor(h.Color)
		if err != nil {
			bg = Magenta
		}
		st = Style{FG: White, BG: bg}
		if bg == White || bg == Yellow || bg == Cyan {
			st.FG = Black
		}
	}
	stB := st
	stB.Bold = st.FG != Black
	return st, stB
}
