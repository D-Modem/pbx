package mailer

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// TestCleanBody checks that each line break becomes CR LF and that no
// lone CR or LF stays in the text.
func TestCleanBody(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb":                "a\r\nb",
		"a\r\nb":              "a\r\nb",
		"a\rb":                "a\r\nb",
		"a\n.\rMAIL FROM:<x>": "a\r\n.\r\nMAIL FROM:<x>",
		"tab\tok\x00\x1b[31m": "tab\tok[31m",
	} {
		if got := cleanBody(in); got != want {
			t.Errorf("cleanBody(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestMediaType checks that a bad attachment type cannot add a header.
func TestMediaType(t *testing.T) {
	for in, want := range map[string]string{
		"application/pdf":                     "application/pdf",
		"text/plain; charset=utf-8":           "text/plain; charset=utf-8",
		"text/csv\r\nBcc: victim@example.com": "application/octet-stream",
		"":                                    "application/octet-stream",
	} {
		if got := mediaType(in); got != want {
			t.Errorf("mediaType(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestBuildInjection builds a message with hostile values from a user
// and checks that the message keeps one set of headers, two parts and
// no lone CR or LF.
func TestBuildInjection(t *testing.T) {
	from, _ := mail.ParseAddress("D-PBX <pbx@example.com>")
	to, _ := mail.ParseAddress("Ann <ann@example.com>")
	m := Message{
		Subject: "Fax\r\nBcc: victim@example.com",
		Date:    time.Unix(0, 0),
		Text:    "Name: x\rBcc: victim@example.com\n.\nDATA",
		Attachments: []Attachment{{
			Name: "a\".csv\r\nX-Evil: 1", Type: "text/csv\r\nX-Evil: 1", Data: []byte("1,2"),
		}},
	}
	b, err := Build(from, to, m)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.ReplaceAll(b, []byte("\r\n"), nil), []byte("\r")) ||
		bytes.Contains(bytes.ReplaceAll(b, []byte("\r\n"), nil), []byte("\n")) {
		t.Fatal("the message has a lone CR or LF")
	}
	msg, err := mail.ReadMessage(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" || msg.Header.Get("X-Evil") != "" {
		t.Fatalf("an injected header: %v", msg.Header)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var parts int
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if p.Header.Get("X-Evil") != "" || p.Header.Get("Bcc") != "" {
			t.Fatalf("part %d has an injected header: %v", parts, p.Header)
		}
		parts++
	}
	if parts != 2 {
		t.Fatalf("%d parts, want 2", parts)
	}
	if !strings.Contains(string(b), "Name: x\r\nBcc: victim@example.com\r\n.\r\nDATA") {
		t.Error("the text must stay in the body, with CR LF line breaks")
	}
}
