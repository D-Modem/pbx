package crm

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// noteConn is a connector in memory that keeps the notes.
type noteConn struct {
	fakeConn
	nmu   sync.Mutex
	notes []Note
}

func (f *noteConn) AddNote(_ context.Context, n Note, ct *Contact) error {
	f.nmu.Lock()
	defer f.nmu.Unlock()
	f.notes = append(f.notes, n)
	return nil
}

// sample is the notes of the answered inbound call of the tests.
func sample() Note {
	s := -0.4
	c := call
	c.Recording = true
	return Note{Call: c, RecordID: 42, Summary: "Ada wants to cancel.", Transcript: "[00:00] +15551234567: Cancel <now>.",
		Sentiment: &s, Topics: []string{"billing"}, Keywords: map[string]int{"cancel": 2, "angry": 1}}
}

// TestNoteText checks the text, the HTML and the cut of a long
// transcript.
func TestNoteText(t *testing.T) {
	n := sample()
	n.link = "https://pbx.example.com/history/42/recording"
	want := "Summary:\nAda wants to cancel.\n\nRecording:\nhttps://pbx.example.com/history/42/recording\n\n" +
		"Analytics:\nSentiment: -0.40\nTopics: billing\nKeywords: angry (1), cancel (2)\n\n" +
		"Transcript:\n[00:00] +15551234567: Cancel <now>.\n\n" +
		"Result: answered. User: 201. Talk time: 1m5s. The call has a recording in D-PBX. Call ID: c1."
	if got := n.Text(); got != want {
		t.Errorf("text\n%s\nwant\n%s", got, want)
	}
	if n.Title() != "Call notes: Inbound call from +15551234567" {
		t.Errorf("title %q", n.Title())
	}
	if h := n.HTML(); !strings.HasPrefix(h, "<p>Summary:<br>Ada wants to cancel.</p>") || !strings.Contains(h, "Cancel &lt;now&gt;.") {
		t.Errorf("html %s", h)
	}
	n.Transcript = strings.Repeat("[00:00] 201: Hello.\n", 2000)
	if text := n.Text(); len(text) > maxTranscript+1000 || !strings.Contains(text, "Hello.\n[...]") {
		t.Errorf("long transcript: %d bytes", len(text))
	}
}

// TestAddNote checks the link, the option no_transcript, and a number
// with no contact.
func TestAddNote(t *testing.T) {
	f := &noteConn{}
	c, err := New(Config{HubSpot: &HubSpotConfig{Token: "x"}, Notes: &NotesConfig{Link: "ftp://pbx"}}, quiet)
	if err == nil {
		c.Close()
		t.Fatal("no error for an ftp link")
	}
	c = newCRM(Config{Notes: &NotesConfig{Link: "https://pbx.example.com", NoTranscript: true}}, []Connector{f}, quiet)
	c.AddNote(sample())
	other := sample()
	other.Call.Number = "+15550000000" // no contact
	c.AddNote(other)
	c.Close()
	if len(f.notes) != 1 {
		t.Fatalf("notes %+v", f.notes)
	}
	if n := f.notes[0]; n.link != "https://pbx.example.com/history/42/recording" || n.Transcript != "" || n.Summary == "" {
		t.Errorf("note %+v", n)
	}
	// With no "notes" object, AddNote does nothing.
	f2 := &noteConn{}
	c = newCRM(Config{}, []Connector{f2}, quiet)
	c.AddNote(sample())
	c.Close()
	if len(f2.notes) != 0 {
		t.Errorf("notes with no config: %+v", f2.notes)
	}
}
