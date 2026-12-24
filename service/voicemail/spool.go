// Package voicemail keeps the voicemail boxes of D-PBX
// (module.Voicemail). Each message is a WAV file with a JSON file
// beside it, in a folder of the box:
//
//	<dir>/<box>/<id>.wav     the audio: 16-bit mono at 8000 Hz
//	<dir>/<box>/<id>.json    the caller, the time and the state
//	<dir>/<box>/greeting.wav the recorded greeting, if any
//
// A Spool can send each new message by email, and tells a function
// when the counts of a box change, for the message waiting lamp.
package voicemail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
)

// rate is the sample rate of the audio.
const rate = 8000

// Box is the configuration of one voicemail box.
type Box struct {
	// Email gets each new message; empty for none.
	Email string `json:"email,omitempty"`
	// NoAttach sends the email with no audio file.
	NoAttach bool `json:"noAttach,omitempty"`
	// DeleteAfterEmail removes the message after the email is sent:
	// the box keeps no copy.
	DeleteAfterEmail bool `json:"deleteAfterEmail,omitempty"`
	// Notify calls a phone at each new message; nil for none.
	Notify *Notify `json:"notify,omitempty"`
}

// Config is the "voicemail" object of the configuration file.
type Config struct {
	// Dir is the folder of the boxes. The default is
	// /var/spool/dpbx/voicemail.
	Dir string `json:"dir,omitempty"`
	// MaxSeconds is the longest message (default 180).
	MaxSeconds int `json:"maxSeconds,omitempty"`
	// MaxMessages is the most messages in a box (default 100). A full
	// box takes no more messages.
	MaxMessages int `json:"maxMessages,omitempty"`
	// Boxes are the boxes, by number. Only these boxes exist.
	Boxes map[string]Box `json:"boxes"`
	// SMTP is the mail server for voicemail to email; nil for none.
	SMTP *SMTP `json:"smtp,omitempty"`
	// NoTranscript stops the transcripts: with a speech recognition
	// engine ("asr"), each new message gets the text of its speech.
	NoTranscript bool `json:"noTranscript,omitempty"`
}

// ErrFull tells that a box holds MaxMessages messages.
var ErrFull = errors.New("voicemail: the box is full")

// meta is the JSON file of a message.
type meta struct {
	From     string    `json:"from,omitempty"`
	FromName string    `json:"fromName,omitempty"`
	Time     time.Time `json:"time"`
	Millis   int64     `json:"durationMs"`
	New      bool      `json:"new"`
	Text     string    `json:"transcript,omitempty"`
}

// Spool keeps the boxes in a folder. It is safe for concurrent use.
type Spool struct {
	mu       sync.Mutex        // serializes changes to the files
	cache    map[string][2]int // the counts of each box, while no change is made
	cfg      Config
	log      *slog.Logger
	changed  func(box string, newMsgs, oldMsgs int)
	sendMail func(ctx context.Context, to string, m module.VoicemailMessage, box string, audio []byte, attach bool) error
	asr      module.Recognizer // makes the transcripts; nil for none
	notify   *notifier         // makes the notify calls; nil for none
}

// SetRecognizer sets the speech recognition engine that makes the
// transcripts. Call it before the first Save.
//
//   - r: the engine; nil for none. Config.NoTranscript ignores it.
func (s *Spool) SetRecognizer(r module.Recognizer) {
	if !s.cfg.NoTranscript {
		s.asr = r
	}
}

// New makes a spool and creates its folder.
//
//   - cfg: the configuration.
//   - changed: called after the counts of a box change; nil for none.
func New(cfg Config, log *slog.Logger, changed func(box string, newMsgs, oldMsgs int)) (*Spool, error) {
	if cfg.Dir == "" {
		cfg.Dir = "/var/spool/dpbx/voicemail"
	}
	if cfg.MaxSeconds <= 0 {
		cfg.MaxSeconds = 180
	}
	if cfg.MaxMessages <= 0 {
		cfg.MaxMessages = 100
	}
	cfg.Boxes = maps.Clone(cfg.Boxes) // the defaults below change the boxes
	for b, box := range cfg.Boxes {
		if !validName(b) {
			return nil, fmt.Errorf("voicemail: box %q: use only letters, digits, '-', '_' and '@'", b)
		}
		if box.Notify != nil {
			n := *box.Notify
			if err := n.defaults(b); err != nil {
				return nil, err
			}
			box.Notify = &n
			cfg.Boxes[b] = box
		}
	}
	if err := os.MkdirAll(cfg.Dir, 0o750); err != nil {
		return nil, err
	}
	if changed == nil {
		changed = func(string, int, int) {}
	}
	s := &Spool{cfg: cfg, log: log, changed: changed}
	if cfg.SMTP != nil {
		s.sendMail = func(ctx context.Context, to string, m module.VoicemailMessage, box string, audio []byte, attach bool) error {
			return cfg.SMTP.Send(ctx, mailMessage(to, m, box, audio, attach))
		}
	}
	return s, nil
}

// MaxDuration returns the longest message.
func (s *Spool) MaxDuration() time.Duration { return time.Duration(s.cfg.MaxSeconds) * time.Second }

// validName tells if a box number or message ID is safe as a file
// name: it cannot hold a path.
func validName(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, r := range n {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_' || r == '@') {
			return false
		}
	}
	return true
}

// HasMailbox tells if a box is in the configuration.
func (s *Spool) HasMailbox(box string) bool {
	_, ok := s.cfg.Boxes[box]
	return ok && validName(box)
}

// Boxes returns the names of the boxes of the configuration, sorted.
// It leaves out a name that HasMailbox refuses.
func (s *Spool) Boxes() []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(s.cfg.Boxes)), func(b string) bool { return !validName(b) })
}

// Email returns the address of a box, or "" for none
// (module.MailboxEmail).
func (s *Spool) Email(box string) string { return s.cfg.Boxes[box].Email }

// BoxOfEmail returns the box that has an address, ignoring case. Two
// boxes with one address give the lowest box number.
func (s *Spool) BoxOfEmail(addr string) (string, bool) {
	found := ""
	for box, b := range s.cfg.Boxes {
		if b.Email != "" && strings.EqualFold(b.Email, addr) && (found == "" || box < found) {
			found = box
		}
	}
	return found, found != ""
}

var _ module.MailboxEmail = (*Spool)(nil)

// path returns the path of a file of a box.
func (s *Spool) path(box, name string) string { return filepath.Join(s.cfg.Dir, box, name) }

// check returns ErrNoVoicemail for a box that does not exist, or a
// message ID that is not valid.
func (s *Spool) check(box, id string) error {
	if !s.HasMailbox(box) || (id != "" && !validName(id)) {
		return module.ErrNoVoicemail
	}
	return nil
}

// Save adds a message to a box, then sends it by email if the box has
// an address.
func (s *Spool) Save(ctx context.Context, box string, m module.VoicemailMessage, audio []int16) error {
	if err := s.check(box, ""); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := wav.Encode(&buf, audio, rate); err != nil {
		return err
	}
	m.ID = newID(m.Time)
	m.New = true
	m.Duration = time.Duration(len(audio)) * time.Second / rate

	s.mu.Lock()
	n, o, err := s.counts(box)
	if err == nil && n+o >= s.cfg.MaxMessages {
		err = ErrFull
	}
	if err == nil {
		err = s.write(box, m, buf.Bytes())
	}
	if err == nil {
		n++
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.log.Info("voicemail: new message", "box", box, "from", m.From, "duration", m.Duration.Round(time.Second))
	s.changed(box, n, o)
	s.startNotify(box)

	cfg := s.cfg.Boxes[box]
	email := cfg.Email != "" && s.sendMail != nil
	if s.asr != nil || email {
		// The caller does not wait for the engine or the mail server.
		go func() {
			ctx := context.WithoutCancel(ctx)
			m = s.transcribe(ctx, box, m, audio)
			if email {
				s.mail(ctx, box, cfg, m, buf.Bytes())
			}
		}()
	}
	return nil
}

// transcribe gets the transcript of a new message, keeps it in the
// JSON file, and returns the message with it. With no engine, or on an
// error, it returns m with no change.
func (s *Spool) transcribe(ctx context.Context, box string, m module.VoicemailMessage, audio []int16) module.VoicemailMessage {
	if s.asr == nil {
		return m
	}
	text, err := s.asr.Recognize(ctx, audio, "")
	if err != nil {
		s.log.Warn("voicemail: no transcript", "box", box, "err", err)
		return m
	}
	if text == "" {
		return m
	}
	m.Transcript = text
	err = s.change(box, m.ID, func(c *module.VoicemailMessage) bool {
		c.Transcript = text
		return true
	})
	if err != nil && !errors.Is(err, module.ErrNoVoicemail) {
		s.log.Warn("voicemail: transcript not saved", "box", box, "err", err)
	}
	return m
}

// write writes the two files of a message. The JSON file is written
// last, so that a message with no JSON file is not listed.
func (s *Spool) write(box string, m module.VoicemailMessage, wavBytes []byte) error {
	delete(s.cache, box)
	if err := os.MkdirAll(filepath.Join(s.cfg.Dir, box), 0o750); err != nil {
		return err
	}
	if err := writeFile(s.path(box, m.ID+".wav"), wavBytes); err != nil {
		return err
	}
	return s.writeMeta(box, m)
}

// writeMeta writes the JSON file of a message.
func (s *Spool) writeMeta(box string, m module.VoicemailMessage) error {
	b, err := json.Marshal(meta{From: m.From, FromName: m.FromName, Time: m.Time, Millis: m.Duration.Milliseconds(), New: m.New, Text: m.Transcript})
	if err != nil {
		return err
	}
	return writeFile(s.path(box, m.ID+".json"), b)
}

// writeFile writes a file through a temporary file and a rename, so
// that a reader never sees half a file.
func writeFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// mail sends a message by email. With DeleteAfterEmail, a sent message
// leaves the box.
func (s *Spool) mail(ctx context.Context, box string, cfg Box, m module.VoicemailMessage, wavBytes []byte) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := s.sendMail(ctx, cfg.Email, m, box, wavBytes, !cfg.NoAttach); err != nil {
		s.log.Warn("voicemail: email not sent", "box", box, "err", err)
		return
	}
	s.log.Info("voicemail: email sent", "box", box)
	if cfg.DeleteAfterEmail {
		if err := s.Delete(box, m.ID); err != nil {
			s.log.Warn("voicemail: delete after email", "box", box, "err", err)
		}
	}
}

// newID makes a message ID that sorts by time.
func newID(t time.Time) string {
	var r [4]byte
	rand.Read(r[:])
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(r[:])
}

// Messages returns the messages of a box: new first, then old, each
// from the oldest.
func (s *Spool) Messages(box string) ([]module.VoicemailMessage, error) {
	if err := s.check(box, ""); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list(box)
}

// list reads the JSON files of a box. Call it with s.mu held.
func (s *Spool) list(box string) ([]module.VoicemailMessage, error) {
	entries, err := os.ReadDir(filepath.Join(s.cfg.Dir, box))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []module.VoicemailMessage
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !validName(id) {
			continue
		}
		b, err := os.ReadFile(s.path(box, e.Name()))
		if err != nil {
			return nil, err
		}
		var md meta
		if err := json.Unmarshal(b, &md); err != nil {
			s.log.Warn("voicemail: bad message file", "box", box, "id", id, "err", err)
			continue
		}
		out = append(out, module.VoicemailMessage{ID: id, From: md.From, FromName: md.FromName, Time: md.Time,
			Duration: time.Duration(md.Millis) * time.Millisecond, New: md.New, Transcript: md.Text})
	}
	slices.SortStableFunc(out, func(a, b module.VoicemailMessage) int {
		if a.New != b.New {
			if a.New {
				return -1
			}
			return 1
		}
		return a.Time.Compare(b.Time)
	})
	return out, nil
}

// counts returns the counts of a box. Only the spool changes the
// files, so the counts stay in a cache until a change. Call it with
// s.mu held.
func (s *Spool) counts(box string) (newMsgs, oldMsgs int, err error) {
	if c, ok := s.cache[box]; ok {
		return c[0], c[1], nil
	}
	ms, err := s.list(box)
	if err != nil {
		return 0, 0, err
	}
	for _, m := range ms {
		if m.New {
			newMsgs++
		} else {
			oldMsgs++
		}
	}
	if s.cache == nil {
		s.cache = make(map[string][2]int)
	}
	s.cache[box] = [2]int{newMsgs, oldMsgs}
	return newMsgs, oldMsgs, nil
}

// Counts returns the number of new and old messages of a box; 0 and 0
// for a box that does not exist.
func (s *Spool) Counts(box string) (newMsgs, oldMsgs int) {
	if s.check(box, "") != nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, o, err := s.counts(box)
	if err != nil {
		s.log.Warn("voicemail: count", "box", box, "err", err)
	}
	return n, o
}

// Audio returns the samples of a message.
func (s *Spool) Audio(box, id string) ([]int16, error) {
	if err := s.check(box, id); err != nil {
		return nil, err
	}
	return readWAV(s.path(box, id+".wav"))
}

// readWAV reads a WAV file as samples at 8000 Hz.
func readWAV(path string) ([]int16, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	samples, r, err := wav.Decode(f)
	if err != nil {
		return nil, err
	}
	if r != rate {
		samples = wav.Resample(samples, r, rate)
	}
	return samples, nil
}

// MarkOld marks a message as heard.
func (s *Spool) MarkOld(box, id string) error {
	return s.change(box, id, func(m *module.VoicemailMessage) bool {
		was := m.New
		m.New = false
		return was
	})
}

// Delete removes a message.
func (s *Spool) Delete(box, id string) error { return s.change(box, id, nil) }

// change changes one message: set edits it and tells if it changed;
// a nil set deletes it. It tells the new counts after a change.
func (s *Spool) change(box, id string, set func(m *module.VoicemailMessage) bool) error {
	if err := s.check(box, id); err != nil {
		return err
	}
	s.mu.Lock()
	ms, err := s.list(box)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	i := slices.IndexFunc(ms, func(m module.VoicemailMessage) bool { return m.ID == id })
	if i < 0 {
		s.mu.Unlock()
		return module.ErrNoVoicemail
	}
	changed := true
	delete(s.cache, box)
	if set == nil {
		// The JSON file goes first: without it, the message is not listed.
		err = errors.Join(os.Remove(s.path(box, id+".json")), os.Remove(s.path(box, id+".wav")))
	} else if changed = set(&ms[i]); changed {
		err = s.writeMeta(box, ms[i])
	}
	var n, o int
	if changed && err == nil {
		n, o, err = s.counts(box)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if changed {
		s.changed(box, n, o)
	}
	return nil
}

// Greeting returns the recorded greeting of a box; nil if none.
func (s *Spool) Greeting(box string) []int16 {
	if s.check(box, "") != nil {
		return nil
	}
	g, err := readWAV(s.path(box, "greeting.wav"))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("voicemail: greeting", "box", box, "err", err)
		}
		return nil
	}
	return g
}

// SetGreeting records the greeting of a box; nil removes it.
func (s *Spool) SetGreeting(box string, audio []int16) error {
	if err := s.check(box, ""); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.path(box, "greeting.wav")
	if audio == nil {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	var buf bytes.Buffer
	if err := wav.Encode(&buf, audio, rate); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(s.cfg.Dir, box), 0o750); err != nil {
		return err
	}
	return writeFile(p, buf.Bytes())
}

var _ module.Voicemail = (*Spool)(nil)
