// Package ini reads and changes the settings files of dmodem-login and
// the D-Modem BBS. A change keeps the comments, the blank lines and the
// order of the file, so that the sysop can still edit it by hand.
//
// The format: "[section]" lines, "key = value" lines, and comment lines
// that start with ";" or "#". A value can be "quoted" to keep spaces at
// its ends. A commented-out setting (";key = value") is a hint: Set uses
// its line when the key has no line of its own.
package ini

import (
	"strings"
)

// Doc is a settings file, line by line.
type Doc struct {
	lines []string
	// inline: a value can end with a comment after a space (" ; text"),
	// as in dmodem-login. In the BBS, comments are on lines of their own.
	inline bool
}

// Parse reads a settings file.
//
//   - text: the contents of the file.
//   - inline: true when a value can end with " ; comment".
func Parse(text string, inline bool) *Doc {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	// A last line end gives an empty last element: String adds it back.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return &Doc{lines: lines, inline: inline}
}

// String returns the file, with a line end after each line.
func (d *Doc) String() string {
	if len(d.lines) == 0 {
		return ""
	}
	return strings.Join(d.lines, "\n") + "\n"
}

// line is one parsed line.
type line struct {
	section string // a "[section]" line: its name
	key     string // a setting, or a commented-out setting
	value   string // the value as written, with quotes, without an inline comment
	tail    string // the inline comment with the spaces before it
	hint    bool   // a commented-out setting
}

// parseLine splits one line. A comment that is not a setting returns
// an empty line.
func (d *Doc) parseLine(s string) line {
	t := strings.TrimSpace(s)
	if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
		return line{section: strings.TrimSpace(t[1 : len(t)-1])}
	}
	hint := false
	if strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#") {
		// ";key = value" is a hint; ";; text" and "; text with = in it"
		// are only comments when the key is not one word.
		t = strings.TrimSpace(t[1:])
		hint = true
	}
	k, v, ok := strings.Cut(t, "=")
	k = strings.TrimSpace(k)
	if !ok || k == "" || strings.ContainsAny(k, " \t;#[") {
		return line{}
	}
	v = strings.TrimSpace(v)
	l := line{key: k, value: v, hint: hint}
	if d.inline {
		l.value, l.tail = splitComment(v)
	}
	return l
}

// splitComment takes an inline comment (a ";" or "#" after a space,
// outside quotes) off a value.
func splitComment(v string) (value, tail string) {
	quoted := false
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '\\' && quoted:
			i++
		case c == '"':
			quoted = !quoted
		case (c == ';' || c == '#') && !quoted && i > 0 && (v[i-1] == ' ' || v[i-1] == '\t'):
			value = strings.TrimRight(v[:i], " \t")
			return value, v[len(value):]
		}
	}
	return v, ""
}

// Unquote returns a value without its quotes. Escapes (\r, \n) stay as
// they are written: the program reads them.
func Unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

// Get returns the value of a key in a section, without quotes, and
// whether the file sets it. A commented-out setting is not set.
func (d *Doc) Get(section, key string) (string, bool) {
	cur := ""
	for _, s := range d.lines {
		l := d.parseLine(s)
		switch {
		case l.section != "":
			cur = l.section
		case cur == section && l.key == key && !l.hint:
			return Unquote(l.value), true
		}
	}
	return "", false
}

// Sections returns the names of the sections, in file order.
func (d *Doc) Sections() []string {
	var out []string
	for _, s := range d.lines {
		if l := d.parseLine(s); l.section != "" {
			out = append(out, l.section)
		}
	}
	return out
}

// Set sets a key in a section. It changes the line of the key, or else
// the first commented-out line of the key in the section, or else adds
// a line at the end of the section. A section that is only a comment
// gets its line back; a section that is not there is added at the end
// of the file. The value is quoted when it needs
// quotes, or when the old value had them.
func (d *Doc) Set(section, key, value string) {
	// A section that is there only as a comment (";[security]") gets
	// its line back, so that its commented-out settings are used.
	if !d.has(section) {
		for i, s := range d.lines {
			t := strings.TrimSpace(s)
			if (strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#")) &&
				strings.TrimSpace(t[1:]) == "["+section+"]" {
				d.lines[i] = "[" + section + "]"
				break
			}
		}
	}
	cur, end, hint := "", -1, -1
	for i, s := range d.lines {
		l := d.parseLine(s)
		switch {
		case l.section != "":
			cur = l.section
		case cur == section && l.key == key && !l.hint:
			d.lines[i] = d.format(s, key, value, l)
			return
		case cur == section && l.key == key && hint < 0:
			hint = i
		}
		// The section ends at its last setting or hint; the comments of
		// the next section stay above that section.
		if cur == section && l.key != "" {
			end = i
		}
	}
	if hint >= 0 {
		d.lines[hint] = d.format("", key, value, d.parseLine(d.lines[hint]))
		return
	}
	newLine := key + " = " + quote(value, false)
	if end < 0 && !d.has(section) {
		if len(d.lines) > 0 && strings.TrimSpace(d.lines[len(d.lines)-1]) != "" {
			d.lines = append(d.lines, "")
		}
		d.lines = append(d.lines, "["+section+"]", newLine)
		return
	}
	if end < 0 {
		end = d.index(section)
	}
	d.lines = append(d.lines[:end+1], append([]string{newLine}, d.lines[end+1:]...)...)
}

// format writes a setting line for a new value. It keeps the indent and
// the inline comment of the old line.
func (d *Doc) format(old, key, value string, l line) string {
	indent := old[:len(old)-len(strings.TrimLeft(old, " \t"))]
	if l.hint {
		indent = ""
	}
	wasQuoted := strings.HasPrefix(l.value, `"`)
	tail := l.tail
	if l.hint {
		tail = ""
	}
	return indent + key + " = " + quote(value, wasQuoted) + tail
}

// quote puts quotes around a value that needs them: spaces at its ends,
// or a comment character. force: quote it always.
func quote(v string, force bool) string {
	if force || v != strings.TrimSpace(v) || strings.ContainsAny(v, ";#") {
		return `"` + strings.ReplaceAll(v, `"`, `\x22`) + `"` // both programs read \xHH
	}
	return v
}

// has tells whether the file has a section.
func (d *Doc) has(section string) bool { return d.index(section) >= 0 }

// index returns the line of a section, or -1.
func (d *Doc) index(section string) int {
	for i, s := range d.lines {
		if d.parseLine(s).section == section {
			return i
		}
	}
	return -1
}
