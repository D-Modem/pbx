package crm

import (
	"context"
	"fmt"
	"html"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// NotesConfig is the "notes" object of the "crm" object.
type NotesConfig struct {
	// Link is the address of the web GUI, for example
	// "https://pbx.example.com". A note then has the link to the
	// recording. Empty: no link.
	Link string `json:"link"`
	// NoTranscript leaves the transcript out of the notes: only the
	// summary, the analytics and the link.
	NoTranscript bool `json:"no_transcript"`
}

// check checks the link and removes the slash at the end.
func (n *NotesConfig) check() error {
	if n.Link == "" {
		return nil
	}
	var err error
	n.Link, err = checkURL("notes link", n.Link)
	return err
}

// Note is the notes of one call, for the contact of the number outside.
type Note struct {
	Call       Call
	RecordID   int64  // the id of the call record, for the link to the recording
	Summary    string // the summary of the transcript; empty if none
	Transcript string // the transcript; empty if none
	// Sentiment, Topics and Keywords are from the call analytics; nil
	// if not known.
	Sentiment *float64
	Topics    []string
	Keywords  map[string]int
	link      string // the address of the recording; set by AddNote
}

// NoteWriter is a Connector that can attach notes to a contact.
type NoteWriter interface {
	// AddNote attaches the notes of a call to a contact.
	AddNote(ctx context.Context, n Note, contact *Contact) error
}

// maxTranscript is the longest transcript in a note, in bytes. The
// longest text of a Salesforce task is 32000 characters.
const maxTranscript = 28000

// AddNote puts the notes of a call in the queue. When the number
// outside has a contact, each connector that can write notes attaches
// them to it. It does nothing without the "notes" object.
func (c *CRM) AddNote(n Note) {
	if c.notes == nil {
		return
	}
	if c.notes.Link != "" && n.Call.Recording && n.RecordID > 0 {
		n.link = c.notes.Link + "/history/" + strconv.FormatInt(n.RecordID, 10) + "/recording"
	}
	if c.notes.NoTranscript {
		n.Transcript = ""
	}
	c.enqueue(func(ctx context.Context) {
		ct := c.Contact(ctx, n.Call.Number)
		if ct == nil {
			c.log.Debug("crm: no contact for the notes", "call", n.Call.ID)
			return
		}
		for _, conn := range c.conns {
			if w, ok := conn.(NoteWriter); ok {
				if err := w.AddNote(ctx, n, ct); err != nil {
					c.log.Warn("crm: write the notes", "crm", conn.Name(), "call", n.Call.ID, "err", err)
				}
			}
		}
	})
}

// Title returns the title of a note, for example "Call notes: Inbound
// call from +15551234567".
func (n Note) Title() string { return "Call notes: " + subject(n.Call) }

// sections returns the parts of the text of a note, each with its
// heading on the first line.
func (n Note) sections() []string {
	var out []string
	if n.Summary != "" {
		out = append(out, "Summary:\n"+n.Summary)
	}
	if n.link != "" {
		out = append(out, "Recording:\n"+n.link)
	}
	var a []string
	if n.Sentiment != nil {
		a = append(a, fmt.Sprintf("Sentiment: %+.2f", *n.Sentiment))
	}
	if len(n.Topics) > 0 {
		a = append(a, "Topics: "+strings.Join(n.Topics, ", "))
	}
	if len(n.Keywords) > 0 {
		var kw []string
		for _, k := range slices.Sorted(maps.Keys(n.Keywords)) {
			kw = append(kw, fmt.Sprintf("%s (%d)", k, n.Keywords[k]))
		}
		a = append(a, "Keywords: "+strings.Join(kw, ", "))
	}
	if len(a) > 0 {
		out = append(out, "Analytics:\n"+strings.Join(a, "\n"))
	}
	if t := n.Transcript; t != "" {
		if len(t) > maxTranscript {
			cut := strings.LastIndexByte(t[:maxTranscript], '\n')
			t = t[:max(cut, 0)] + "\n[...]"
		}
		out = append(out, "Transcript:\n"+t)
	}
	out = append(out, description(n.Call))
	return out
}

// Text returns the text of a note: the summary, the link to the
// recording, the analytics, the transcript and the call.
func (n Note) Text() string { return strings.Join(n.sections(), "\n\n") }

// HTML returns the text of a note as HTML paragraphs, for a CRM that
// shows the note as HTML.
func (n Note) HTML() string {
	var b strings.Builder
	for _, s := range n.sections() {
		b.WriteString("<p>")
		b.WriteString(strings.ReplaceAll(html.EscapeString(s), "\n", "<br>"))
		b.WriteString("</p>")
	}
	return b.String()
}
