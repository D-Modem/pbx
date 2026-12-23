package installer

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/D-Modem/pbx/system/console"
)

// The parts of the wizard screen. The colors are those of the D-PBX
// console: magenta is the purple of D-PBX.
var (
	stTitle  = console.Style{FG: console.White, BG: console.Magenta, Bold: true}
	stBody   = console.Style{FG: console.White, BG: console.Black}
	stBodyB  = console.Style{FG: console.White, BG: console.Black, Bold: true}
	stDim    = console.Style{FG: console.Cyan, BG: console.Black}
	stKey    = console.Style{FG: console.Yellow, BG: console.Black, Bold: true}
	stSel    = console.Style{FG: console.White, BG: console.Magenta, Bold: true}
	stField  = console.Style{FG: console.White, BG: console.Blue, Bold: true}
	stBox    = console.Style{FG: console.Black, BG: console.White}
	stBoxB   = console.Style{FG: console.Black, BG: console.White, Bold: true}
	stErr    = console.Style{FG: console.Red, BG: console.Black, Bold: true}
	stBoxErr = console.Style{FG: console.Red, BG: console.White, Bold: true}
	stOK     = console.Style{FG: console.Green, BG: console.Black, Bold: true}
)

// labelW is the width of the labels of the fields.
const labelW = 28

// widget is one part of a page: a field, a list or a text.
type widget interface {
	// height returns the rows of the widget; 0 hides it.
	height(w *Wizard) int
	// draw draws the widget at a row.
	//
	//   - x, y: the first cell; width: the columns.
	//   - focus: the widget has the keyboard.
	draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool)
	// key handles a key and reports whether it used it.
	key(w *Wizard, e console.Event) bool
	// focusable reports whether Tab stops at the widget.
	focusable() bool
}

// textField is a line of text, or a secret that shows as stars.
type textField struct {
	label  string
	text   string
	secret bool
	max    int           // the maximum length in runes; 0 is 256
	hide   func() bool   // the field is not on the page
	note   func() string // a text after the field, for example the time of a zone
}

func (f *textField) height(w *Wizard) int {
	if f.hide != nil && f.hide() {
		return 0
	}
	return 1
}

func (f *textField) focusable() bool { return true }

func (f *textField) draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool) {
	ls, vs := stBody, stBody
	if focus {
		ls, vs = stBodyB, stField
	}
	c.Text(x, y, f.label, ls)
	val := f.text
	if f.secret {
		val = strings.Repeat("*", utf8.RuneCountInString(f.text))
	}
	fw := min(40, width-labelW-2)
	if f.note != nil {
		c.Text(x+labelW+fw+2, y, f.note(), stDim)
	}
	if r := []rune(val); len(r) > fw-1 { // show the end, where the cursor is
		val = string(r[len(r)-fw+1:])
	}
	c.Fill(x+labelW, y, fw, 1, console.Style{FG: console.White, BG: console.Blue})
	c.Text(x+labelW, y, val, vs)
	if focus {
		c.Text(x+labelW+utf8.RuneCountInString(val), y, "_", vs)
	}
}

func (f *textField) key(w *Wizard, e console.Event) bool {
	switch e.Key {
	case console.KeyRune:
		limit := f.max
		if limit == 0 {
			limit = 256
		}
		if utf8.RuneCountInString(f.text) < limit {
			f.text += string(e.Rune)
		}
		return true
	case console.KeyBackspace:
		if r := []rune(f.text); len(r) > 0 {
			f.text = string(r[:len(r)-1])
		}
		return true
	}
	return false
}

// choice is a field with a fixed set of values. Space, Left and Right
// change the value. A choice of two values "off" and "on" is a toggle.
type choice struct {
	label   string
	options []string
	sel     int
	hide    func() bool
	check   bool // a check box of "off" and "on"
}

// toggle returns a choice of off and on.
//
//   - label: the label.
//   - on: the value.
func toggle(label string, on bool) *choice {
	return &choice{label: label, options: []string{"off", "on"}, sel: boolInt(on), check: true}
}

// on reports whether a toggle is on.
func (f *choice) on() bool { return f.sel == 1 }

func (f *choice) height(w *Wizard) int {
	if f.hide != nil && f.hide() {
		return 0
	}
	return 1
}

func (f *choice) focusable() bool { return true }

func (f *choice) draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool) {
	ls, vs := stBody, stBodyB
	if focus {
		ls, vs = stBodyB, stSel
	}
	if f.check {
		// A check box: the box, then the label, as in the Ubuntu
		// installer.
		box := map[bool]string{true: "[X]", false: "[ ]"}[f.on()]
		c.Text(x, y, box, vs)
		c.Text(x+4, y, f.label, ls)
		return
	}
	c.Text(x, y, f.label, ls)
	c.Text(x+labelW, y, "< "+f.options[f.sel]+" >", vs)
}

func (f *choice) key(w *Wizard, e console.Event) bool {
	switch {
	case e.Key == console.KeyLeft:
		f.sel = (f.sel + len(f.options) - 1) % len(f.options)
	case e.Key == console.KeyRight || (e.Key == console.KeyRune && e.Rune == ' '):
		f.sel = (f.sel + 1) % len(f.options)
	default:
		return false
	}
	return true
}

// list is a list of items with one selected item. With search, the
// letters that the user types find the items.
type list struct {
	label  string
	items  []string
	sel    int // the index in the shown items
	top    int
	rows   int // the rows of items; 0 is the space that the page has
	search bool
	filter string
	marks  []bool // with marks, Space marks items (a check list)
	hide   func() bool
	moved  func(i int) // called when the selection changes
}

// shown returns the items that the filter lets through, and their
// indexes in items.
func (l *list) shown() ([]string, []int) {
	if l.filter == "" {
		idx := make([]int, len(l.items))
		for i := range idx {
			idx[i] = i
		}
		return l.items, idx
	}
	var out []string
	var idx []int
	for i, it := range l.items {
		if len(filterList([]string{it}, l.filter)) == 1 {
			out = append(out, it)
			idx = append(idx, i)
		}
	}
	return out, idx
}

// selected returns the index in items of the selected item, or -1.
func (l *list) selected() int {
	_, idx := l.shown()
	if l.sel < 0 || l.sel >= len(idx) {
		return -1
	}
	return idx[l.sel]
}

// selectItem selects an item by its index in items.
//
//   - i: the index.
func (l *list) selectItem(i int) {
	_, idx := l.shown()
	for n, v := range idx {
		if v == i {
			l.sel = n
			return
		}
	}
}

func (l *list) height(w *Wizard) int {
	if l.hide != nil && l.hide() {
		return 0
	}
	h := max(l.rows, 3)
	if l.label != "" {
		h++
	}
	if l.search {
		h++
	}
	return h
}

func (l *list) focusable() bool { return true }

func (l *list) draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool) {
	if l.label != "" {
		c.Text(x, y, l.label, stBodyB)
		y++
	}
	if l.search {
		c.Text(x, y, "Search:", stBody)
		c.Fill(x+labelW, y, min(40, width-labelW-2), 1, console.Style{FG: console.White, BG: console.Blue})
		c.Text(x+labelW, y, l.filter+"_", stField)
		y++
	}
	items, _ := l.shown()
	rows := max(l.rows, 3)
	l.sel = min(max(l.sel, 0), max(len(items)-1, 0))
	if l.sel < l.top {
		l.top = l.sel
	}
	if l.sel >= l.top+rows {
		l.top = l.sel - rows + 1
	}
	_, idx := l.shown()
	for i := 0; i < rows && l.top+i < len(items); i++ {
		n := l.top + i
		st := stBody
		if n == l.sel {
			st = stBodyB
			if focus {
				st = stSel
			}
			c.Fill(x, y+i, width, 1, st)
		}
		text := items[n]
		if l.marks != nil {
			text = map[bool]string{true: "[X] ", false: "[ ] "}[l.marks[idx[n]]] + text
		}
		if n == l.sel {
			text = "> " + text
		} else {
			text = "  " + text
		}
		c.Text(x, y+i, text[:min(len(text), width)], st)
	}
	if len(items) == 0 {
		c.Text(x+2, y, "(nothing found)", stDim)
	}
	if len(items) > rows {
		c.Text(x+width-12, y+rows-1, "("+strconv.Itoa(l.sel+1)+"/"+strconv.Itoa(len(items))+")", stDim)
	}
}

func (l *list) key(w *Wizard, e console.Event) bool {
	items, idx := l.shown()
	// The search changes the item under the selection too.
	old := l.selected()
	defer func() {
		if now := l.selected(); l.moved != nil && now >= 0 && now != old {
			l.moved(now)
		}
	}()
	switch e.Key {
	case console.KeyUp:
		if l.sel == 0 {
			return false // the focus goes to the widget above
		}
		l.sel--
	case console.KeyDown:
		if l.sel >= len(items)-1 {
			return false
		}
		l.sel++
	case console.KeyPgUp:
		l.sel = max(l.sel-max(l.rows, 3), 0)
	case console.KeyPgDn:
		l.sel = min(l.sel+max(l.rows, 3), max(len(items)-1, 0))
	case console.KeyRune:
		switch {
		case l.marks != nil && e.Rune == ' ' && l.sel < len(idx):
			l.marks[idx[l.sel]] = !l.marks[idx[l.sel]]
		case l.search:
			l.filter += string(e.Rune)
			l.sel = 0
		default:
			return false
		}
	case console.KeyBackspace:
		if !l.search || l.filter == "" {
			return false
		}
		r := []rune(l.filter)
		l.filter, l.sel = string(r[:len(r)-1]), 0
	default:
		return false
	}
	return true
}

// note is text on a page: one or more lines, cut at the width.
type note struct {
	lines func(w *Wizard) []string
	style console.Style
}

// staticNote returns a note with fixed lines.
//
//   - st: the style.
//   - lines: the text.
func staticNote(st console.Style, lines ...string) *note {
	return &note{lines: func(*Wizard) []string { return lines }, style: st}
}

func (n *note) height(w *Wizard) int { return len(n.lines(w)) }
func (n *note) focusable() bool      { return false }
func (n *note) key(w *Wizard, e console.Event) bool {
	return false
}
func (n *note) draw(w *Wizard, c *console.Canvas, x, y, width int, focus bool) {
	for i, l := range n.lines(w) {
		c.Text(x, y+i, l[:min(len(l), width)], n.style)
	}
}

// page is one step of the wizard: a title, an intro, the widgets and
// the Done and Back buttons.
type page struct {
	name    string // the name of the step in "interactive-sections"
	title   string
	intro   []string
	widgets []widget
	focus   int // the index in the focus order: the widgets, then Done, then Back
	err     string
	// done reads the widgets into the plan. An error stays on the page.
	done func(w *Wizard) error
	// keys are more keys of the page, with their help text.
	keys      map[console.Key]func(w *Wizard)
	help      []string // pairs of a key and its meaning for keys
	noBack    bool     // the page has no Back button
	doneLabel string
}

// order returns the focusable widgets that are on the page now.
func (p *page) order(w *Wizard) []widget {
	var out []widget
	for _, wd := range p.widgets {
		if wd.focusable() && wd.height(w) > 0 {
			out = append(out, wd)
		}
	}
	return out
}

// buttons returns the labels of the buttons.
func (p *page) buttons() []string {
	b := []string{"[ " + p.doneLabel + " ]"}
	if p.doneLabel == "" {
		b[0] = "[ Done ]"
	}
	if !p.noBack {
		b = append(b, "[ Back ]")
	}
	return b
}

func (p *page) draw(w *Wizard, c *console.Canvas) {
	frame(w, c, p.title)
	y := 2
	for _, l := range p.intro {
		for _, wl := range wrap(l, c.W-4) {
			c.Text(2, y, wl, stBody)
			y++
		}
	}
	if len(p.intro) > 0 {
		y++
	}
	order := p.order(w)
	nb := len(p.buttons())
	p.focus = min(max(p.focus, 0), len(order)+nb-1)
	// A list with no row count takes the free rows of the page.
	fixed := 0
	for _, wd := range p.widgets {
		if l, ok := wd.(*list); !ok || l.rows > 0 {
			fixed += wd.height(w)
		} else {
			fixed += 2 // the label and the search line
		}
	}
	for _, wd := range p.widgets {
		if l, ok := wd.(*list); ok && l.rows == 0 {
			l.rows = max(c.H-y-fixed-6, 3)
			defer func() { l.rows = 0 }()
		}
	}
	for _, wd := range p.widgets {
		h := wd.height(w)
		if h == 0 {
			continue
		}
		focus := p.focus < len(order) && order[p.focus] == wd
		wd.draw(w, c, 2, y, c.W-4, focus)
		y += h
		if _, ok := wd.(*note); !ok {
			y++ // a blank row between fields keeps the page clear
		}
	}
	if p.err != "" {
		for i, l := range wrap(p.err, c.W-4) {
			c.Text(2, c.H-5+i-len(wrap(p.err, c.W-4))+1, l, stErr)
		}
	}
	// The buttons, in the middle of the row above the key help.
	bs := p.buttons()
	total := 0
	for _, b := range bs {
		total += len(b) + 2
	}
	x := (c.W - total) / 2
	for i, b := range bs {
		st := stBodyB
		if p.focus == len(order)+i {
			st = stSel
		}
		c.Text(x, c.H-3, b, st)
		x += len(b) + 2
	}
	help := append([]string{"Tab", "Next field", "Enter", "Done"}, p.help...)
	if !p.noBack {
		help = append(help, "Esc", "Back")
	}
	keyHelp(c, append(help, "F1", "Help")...)
}

func (p *page) key(w *Wizard, e console.Event) {
	order := p.order(w)
	count := len(order) + len(p.buttons())
	if f, ok := p.keys[e.Key]; ok {
		f(w)
		return
	}
	if p.focus < len(order) && order[p.focus].key(w, e) {
		return
	}
	switch e.Key {
	case console.KeyTab, console.KeyDown:
		p.focus = (p.focus + 1) % count
	case console.KeyUp:
		p.focus = (p.focus + count - 1) % count
	case console.KeyRight, console.KeyLeft:
		if p.focus >= len(order) && len(p.buttons()) == 2 {
			p.focus = len(order) + (p.focus-len(order)+1)%2
		}
	case console.KeyEsc:
		if !p.noBack {
			w.back()
		}
	case console.KeyEnter:
		if p.focus == len(order)+1 { // Back
			w.back()
			return
		}
		p.err = ""
		if err := p.done(w); err != nil {
			p.err = err.Error()
			return
		}
		w.next()
	}
}

// frame draws the title bar and the body of a screen.
//
//   - c: the canvas.
//   - title: the title of the screen.
func frame(w *Wizard, c *console.Canvas, title string) {
	c.Fill(0, 0, c.W, 1, stTitle)
	c.Text(1, 0, title, stTitle)
	right := "D-PBX Setup " + w.Live.Version
	if n := w.terminals; n > 1 {
		right = strconv.Itoa(n) + " terminals  " + right
	}
	c.Text(c.W-len(right)-1, 0, right, stTitle)
	c.Fill(0, 1, c.W, c.H-1, stBody)
}

// keyHelp writes the key help on the last row.
//
//   - c: the canvas.
//   - items: pairs of a key and its meaning.
func keyHelp(c *console.Canvas, items ...string) {
	y := c.H - 1
	c.Fill(0, y, c.W, 1, stBody)
	x := 1
	for i := 0; i+1 < len(items) && x < c.W; i += 2 {
		x = c.Text(x, y, "<"+items[i]+">", stKey)
		x = c.Text(x+1, y, items[i+1], stBody) + 2
	}
}

// box draws a box with a title and lines in the middle of the screen,
// and returns its rectangle.
//
//   - title: the title.
//   - lines: the text.
//   - st: the style of the text.
func box(c *console.Canvas, title string, lines []string, st console.Style) (x, y, bw, bh int) {
	bw = len(title) + 6
	for _, l := range lines {
		bw = max(bw, utf8.RuneCountInString(l)+6)
	}
	bw = min(bw, c.W-2)
	bh = min(len(lines)+4, c.H-2)
	x, y = (c.W-bw)/2, (c.H-bh)/2
	c.Box(x, y, bw, bh, stBox)
	c.Text(x+2, y+1, title, stBoxB)
	for i, l := range lines {
		if i+3 >= bh-1 {
			break
		}
		r := []rune(l)
		c.Text(x+3, y+3+i, string(r[:min(len(r), bw-6)]), st)
	}
	return
}

// wrap breaks a text into lines of a width at the spaces.
//
//   - s: the text.
//   - width: the columns.
func wrap(s string, width int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			out = append(out, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" || len(out) == 0 {
		out = append(out, line)
	}
	return out
}

// boolInt returns 1 for true and 0 for false.
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
