package voicemail

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// counts records the calls of the change function.
type counts struct {
	mu   sync.Mutex
	last map[string][2]int
}

func (c *counts) changed(box string, n, o int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last = map[string][2]int{}
	}
	c.last[box] = [2]int{n, o}
}

func (c *counts) get(box string) [2]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last[box]
}

// newSpool makes a spool in a temporary folder with boxes 201 and 202.
func newSpool(t *testing.T, cfg Config) (*Spool, *counts) {
	t.Helper()
	cfg.Dir = t.TempDir()
	if cfg.Boxes == nil {
		cfg.Boxes = map[string]Box{"201": {}, "202": {}}
	}
	c := new(counts)
	s, err := New(cfg, slog.New(slog.DiscardHandler), c.changed)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

// tone returns n samples of a square wave.
func tone(n int) []int16 {
	s := make([]int16, n)
	for i := range s {
		if i%20 < 10 {
			s[i] = 4000
		} else {
			s[i] = -4000
		}
	}
	return s
}

// TestSpool checks the life of a message: save, list, audio, heard,
// delete, and the counts that each change reports.
func TestSpool(t *testing.T) {
	s, c := newSpool(t, Config{})
	ctx := context.Background()
	t0 := time.Date(2026, 12, 22, 15, 4, 0, 0, time.UTC)
	for i, from := range []string{"202", "5551234"} {
		m := module.VoicemailMessage{From: from, FromName: "Ann", Time: t0.Add(time.Duration(i) * time.Minute)}
		if err := s.Save(ctx, "201", m, tone(8000)); err != nil {
			t.Fatal(err)
		}
	}
	if got := c.get("201"); got != [2]int{2, 0} {
		t.Fatalf("counts after save: %v", got)
	}
	ms, err := s.Messages("201")
	if err != nil || len(ms) != 2 || ms[0].From != "202" || !ms[0].New || ms[0].Duration != time.Second {
		t.Fatalf("messages: %+v %v", ms, err)
	}
	audio, err := s.Audio("201", ms[0].ID)
	if err != nil || len(audio) != 8000 || audio[0] != 4000 {
		t.Fatalf("audio: %d samples, %v", len(audio), err)
	}
	if err := s.MarkOld("201", ms[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := c.get("201"); got != [2]int{1, 1} {
		t.Fatalf("counts after heard: %v", got)
	}
	// New messages come first.
	if ms, _ = s.Messages("201"); ms[0].From != "5551234" || ms[1].New {
		t.Fatalf("order: %+v", ms)
	}
	if err := s.Delete("201", ms[1].ID); err != nil {
		t.Fatal(err)
	}
	if n, o := s.Counts("201"); n != 1 || o != 0 || c.get("201") != [2]int{1, 0} {
		t.Fatalf("counts after delete: %d %d %v", n, o, c.get("201"))
	}
	if err := s.Delete("201", ms[1].ID); err != module.ErrNoVoicemail {
		t.Fatalf("second delete: %v", err)
	}
}

// TestSpoolNames checks that a box or an ID cannot name a path, and
// that only configured boxes exist.
func TestSpoolNames(t *testing.T) {
	s, _ := newSpool(t, Config{})
	ctx := context.Background()
	for _, box := range []string{"203", "../201", "", "201/x"} {
		if s.HasMailbox(box) || s.Save(ctx, box, module.VoicemailMessage{}, tone(10)) != module.ErrNoVoicemail {
			t.Errorf("box %q exists", box)
		}
	}
	for _, id := range []string{"../../etc/passwd", "a.b", ""} {
		if _, err := s.Audio("201", id); err == nil {
			t.Errorf("id %q read", id)
		}
	}
	if _, err := New(Config{Dir: t.TempDir(), Boxes: map[string]Box{"../x": {}}}, slog.New(slog.DiscardHandler), nil); err == nil {
		t.Error("a box with a path was accepted")
	}
}

// TestSpoolFull checks MaxMessages.
func TestSpoolFull(t *testing.T) {
	s, _ := newSpool(t, Config{MaxMessages: 2})
	ctx := context.Background()
	for i := range 3 {
		err := s.Save(ctx, "202", module.VoicemailMessage{Time: time.Now()}, tone(80))
		if (i < 2) != (err == nil) {
			t.Fatalf("message %d: %v", i, err)
		}
	}
}

// TestGreeting checks that a greeting is kept and removed.
func TestGreeting(t *testing.T) {
	s, _ := newSpool(t, Config{})
	if s.Greeting("201") != nil {
		t.Fatal("a greeting before any was recorded")
	}
	if err := s.SetGreeting("201", tone(1600)); err != nil {
		t.Fatal(err)
	}
	if g := s.Greeting("201"); len(g) != 1600 {
		t.Fatalf("greeting: %d samples", len(g))
	}
	if err := s.SetGreeting("201", nil); err != nil || s.Greeting("201") != nil {
		t.Fatalf("greeting not removed: %v", err)
	}
	// The greeting is not a message.
	if n, o := s.Counts("201"); n+o != 0 {
		t.Fatal("the greeting counts as a message")
	}
}

// TestMail checks the email of a message: a caller ID with line breaks
// cannot add a header, and the audio is attached.
func TestMail(t *testing.T) {
	from, _ := mail.ParseAddress("D-PBX <pbx@example.com>")
	to, _ := mail.ParseAddress("ann@example.com")
	m := module.VoicemailMessage{ID: "x", From: "202", FromName: "Eve\r\nBcc: victim@example.com", Time: time.Now(), Duration: time.Second}
	b, err := buildMail(from, to, m, "201", []byte("RIFFdata"), true)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" || strings.Contains(string(b), "\r\nBcc:") {
		t.Fatal("the caller name added a header")
	}
	if !strings.Contains(string(b), "audio/wav") || !strings.Contains(string(b), "UklGRmRhdGE=") {
		t.Fatal("no attachment")
	}
}

// fakeSMTP is a mail server that accepts one message and sends its
// data on got.
func fakeSMTP(t *testing.T) (addr string, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := func(s string) { conn.Write([]byte(s + "\r\n")) }
		w("220 test")
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				w("250-test")
				w("250 AUTH PLAIN")
			case strings.HasPrefix(cmd, "AUTH"):
				w("235 ok")
			case strings.HasPrefix(cmd, "DATA"):
				w("354 go")
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				w("250 queued")
				out <- data.String()
			case strings.HasPrefix(cmd, "QUIT"):
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return ln.Addr().String(), out
}

// TestSaveSendsMail checks voicemail to email, and that
// DeleteAfterEmail removes the message after the mail.
func TestSaveSendsMail(t *testing.T) {
	addr, got := fakeSMTP(t)
	s, c := newSpool(t, Config{
		Boxes: map[string]Box{"201": {Email: "ann@example.com", DeleteAfterEmail: true}},
		SMTP:  &SMTP{Addr: addr, User: "pbx", Password: "pw", From: "pbx@example.com"},
	})
	if err := s.Save(context.Background(), "201", module.VoicemailMessage{From: "202", Time: time.Now()}, tone(800)); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-got:
		if !strings.Contains(d, "New voicemail from 202") {
			t.Fatalf("mail: %s", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no mail")
	}
	deadline := time.Now().Add(2 * time.Second)
	for c.get("201") != [2]int{0, 0} && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n, _ := s.Counts("201"); n != 0 {
		t.Fatal("the message stayed after the mail")
	}
}

// recognizer is a speech recognition engine that gives one text.
type recognizer string

// Recognize returns the text.
func (r recognizer) Recognize(context.Context, []int16, string) (string, error) {
	return string(r), nil
}

// TestTranscript checks that a new message gets its transcript in the
// box and in the email.
func TestTranscript(t *testing.T) {
	addr, got := fakeSMTP(t)
	s, _ := newSpool(t, Config{
		Boxes: map[string]Box{"201": {Email: "ann@example.com"}},
		SMTP:  &SMTP{Addr: addr, User: "pbx", Password: "pw", From: "pbx@example.com"},
	})
	s.SetRecognizer(recognizer("call me back"))
	if err := s.Save(context.Background(), "201", module.VoicemailMessage{From: "202", Time: time.Now()}, tone(800)); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-got:
		if !strings.Contains(d, "Transcript (made by a machine, can have errors):\r\ncall me back") {
			t.Fatalf("mail: %s", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no mail")
	}
	ms, err := s.Messages("201")
	if err != nil || len(ms) != 1 || ms[0].Transcript != "call me back" {
		t.Fatalf("messages %+v, %v", ms, err)
	}

	// NoTranscript turns it off.
	s, _ = newSpool(t, Config{Boxes: map[string]Box{"201": {}}, NoTranscript: true})
	s.SetRecognizer(recognizer("x"))
	if s.asr != nil {
		t.Error("noTranscript ignored")
	}
}

// BenchmarkCounts measures the count of a box with 100 messages, as
// each REGISTER and SUBSCRIBE does.
func BenchmarkCounts(b *testing.B) {
	s, err := New(Config{Dir: b.TempDir(), Boxes: map[string]Box{"201": {}}}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		b.Fatal(err)
	}
	for range 100 {
		s.Save(context.Background(), "201", module.VoicemailMessage{Time: time.Now()}, tone(80))
	}
	b.ReportAllocs()
	for b.Loop() {
		s.Counts("201")
	}
}
