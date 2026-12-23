package ini

import (
	"strings"
	"testing"
)

const sample = `; header comment
[general]
; the name
name = D-Modem BBS
banner = "\r\nHello\r\n" ; shown first
;location = Somewhere

; the next section
[listen modem]
type = raw
address = 127.0.0.1:2323
`

// TestGetSet checks the changes of Set and that the rest of the file
// stays the same.
func TestGetSet(t *testing.T) {
	d := Parse(sample, true)
	if v, ok := d.Get("general", "banner"); !ok || v != `\r\nHello\r\n` {
		t.Fatalf("banner = %q %v", v, ok)
	}
	if _, ok := d.Get("general", "location"); ok {
		t.Fatal("a commented-out setting is not set")
	}
	d.Set("general", "name", "My BBS")            // a plain line
	d.Set("general", "banner", `\r\nWelcome\r\n`) // quoted, with an inline comment
	d.Set("general", "location", "Paris; France") // the hint line, quoted for ";"
	d.Set("listen modem", "header", "yes")        // a new line at the end of the section
	d.Set("guest", "enabled", "yes")              // a new section
	want := `; header comment
[general]
; the name
name = My BBS
banner = "\r\nWelcome\r\n" ; shown first
location = "Paris; France"

; the next section
[listen modem]
type = raw
address = 127.0.0.1:2323
header = yes

[guest]
enabled = yes
`
	if got := d.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if v, _ := d.Get("general", "location"); v != "Paris; France" {
		t.Errorf("location = %q", v)
	}
}

// TestNoInline checks a file with no inline comments: the BBS reads
// " ; x" as a part of the value.
func TestNoInline(t *testing.T) {
	d := Parse("[general]\ngoodbye = Bye ; see you\n", false)
	if v, _ := d.Get("general", "goodbye"); v != "Bye ; see you" {
		t.Errorf("goodbye = %q", v)
	}
	d.Set("general", "goodbye", `Say "bye"`)
	if !strings.Contains(d.String(), `goodbye = Say "bye"`) {
		t.Errorf("got %q", d.String())
	}
	d.Set("general", "goodbye", " x")
	if !strings.Contains(d.String(), `goodbye = " x"`) {
		t.Errorf("got %q", d.String())
	}
}

// TestSectionsOnlyHints adds a key to a section with only comments.
func TestSectionsOnlyHints(t *testing.T) {
	d := Parse("[a]\n; text only\n[b]\nk = v\n", false)
	d.Set("a", "x", "1")
	if got := d.String(); got != "[a]\nx = 1\n; text only\n[b]\nk = v\n" {
		t.Errorf("got %q", got)
	}
	if s := d.Sections(); len(s) != 2 || s[0] != "a" || s[1] != "b" {
		t.Errorf("sections %v", s)
	}
}

// TestCommentedSection uses a section that is only a comment, and its
// commented-out settings.
func TestCommentedSection(t *testing.T) {
	d := Parse("[database]\nx = 1\n\n; keeping callers out\n;[security]\n;deny_file = /etc/bbs/deny.txt\n;ban = 60\n", false)
	d.Set("security", "deny_file", "/etc/bbs/text/deny.txt")
	want := "[database]\nx = 1\n\n; keeping callers out\n[security]\ndeny_file = /etc/bbs/text/deny.txt\n;ban = 60\n"
	if got := d.String(); got != want {
		t.Errorf("got %q", got)
	}
}
