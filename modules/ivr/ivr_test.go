package ivr

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// speaker is a host with a fake speech engine: 40 ms of a constant for
// each text. It records the texts.
type speaker struct {
	mu    sync.Mutex
	texts []string
	none  bool // no engine: Speak returns module.ErrNoSpeech
}

func (*speaker) Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (*speaker) Decode(any) error     { return nil }
func (s *speaker) Speak(_ context.Context, text string) ([]int16, error) {
	if s.none {
		return nil, module.ErrNoSpeech
	}
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	out := make([]int16, 320)
	for i := range out {
		out[i] = 1000
	}
	return out, nil
}

// said returns the texts so far.
func (s *speaker) said() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

// load makes an app with a host.
func load(t *testing.T, id string, h module.Host) module.App {
	t.Helper()
	m, err := module.Load(id, h)
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App)
}

// press sends keys as RFC 4733 end packets.
func press(c *moduletest.MediaCall, keys string) {
	for i := range len(keys) {
		code, _ := media.EventCode(keys[i])
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp = true, uint32(time.Now().UnixNano()/1000)+uint32(i)
		f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
		c.M.In.WriteFrame(context.Background(), f)
	}
}

// firstFrame waits for the first sound of the app.
func firstFrame(t *testing.T, c *moduletest.MediaCall) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f, err := c.M.Out.ReadFrame(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
}

func TestSay(t *testing.T) {
	h := new(speaker)
	c := moduletest.NewMediaCall()
	if err := load(t, "app.say", h).Run(context.Background(), c, []string{"Your number is", "digits:2*1", "repeat=2"}); err != nil {
		t.Fatal(err)
	}
	if got := h.said(); len(got) != 2 || got[0] != "Your number is 2, star, 1" || !c.Answered {
		t.Errorf("said %q, answered %v", got, c.Answered)
	}
	// "next" goes to a route after the text.
	err := load(t, "app.say", h).Run(context.Background(), moduletest.NewMediaCall(), []string{"Hello", "next=flow-main,n2"})
	if g, ok := errors.AsType[*module.Goto](err); !ok || g.Context != "flow-main" || g.Exten != "n2" {
		t.Errorf("next: %v", err)
	}
	if load(t, "app.say", h).Run(context.Background(), c, []string{"x", "repeat=99"}) == nil {
		t.Error("no error for repeat=99")
	}
	if _, err := module.Load("app.say", moduletest.Host{}); err == nil {
		t.Error("no error for a host with no speech engine")
	}
}

func TestMenu(t *testing.T) {
	h := new(speaker)
	app := load(t, "app.menu", h)
	ctx := context.Background()

	// A key during the prompt stops it and selects the route.
	c := moduletest.NewMediaCall()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, c, []string{"Press 1.", "context=main"}) }()
	firstFrame(t, c)
	press(c, "1")
	g, ok := errors.AsType[*module.Goto](<-done)
	if !ok || g.Context != "main" || g.Exten != "1" || g.Fallback != "i" {
		t.Errorf("goto %+v", g)
	}

	// More digits end with "#".
	c = moduletest.NewMediaCall()
	go func() { done <- app.Run(ctx, c, []string{"Key the extension.", "context=dir", "digits=4"}) }()
	firstFrame(t, c)
	press(c, "201#")
	if g, ok := errors.AsType[*module.Goto](<-done); !ok || g.Exten != "201" {
		t.Errorf("goto %+v", g)
	}

	// No key: the timeout route "t".
	c = moduletest.NewMediaCall()
	if g, ok := errors.AsType[*module.Goto](app.Run(ctx, c, []string{"Hello.", "context=main", "wait=1", "tries=1"})); !ok || g.Exten != "t" {
		t.Errorf("timeout: goto %+v", g)
	}
	if app.Run(ctx, c, []string{"No context."}) == nil {
		t.Error("no error without context=")
	}

	// With no speech engine, the menu beeps and still works.
	none := &speaker{none: true}
	c = moduletest.NewMediaCall()
	go func() { done <- load(t, "app.menu", none).Run(ctx, c, []string{"Press 2.", "context=main"}) }()
	firstFrame(t, c)
	press(c, "2")
	if g, ok := errors.AsType[*module.Goto](<-done); !ok || g.Exten != "2" {
		t.Errorf("no engine: goto %+v", g)
	}
}

func TestReadback(t *testing.T) {
	h := new(speaker)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := moduletest.NewMediaCall()
	done := make(chan error, 1)
	go func() { done <- load(t, "app.readback", h).Run(ctx, c, nil) }()
	firstFrame(t, c)
	press(c, "42#")
	deadline := time.Now().Add(5 * time.Second)
	for len(h.said()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.said(); len(got) != 1 || got[0] != "4, 2" {
		t.Errorf("said %q", got)
	}
	cancel()
	<-done
}

// prompter is a speaker host that also has recorded prompts: all names
// that start with "vm-" or "digits/". It records the names that it
// gave, and the language.
type prompter struct {
	speaker
	got  [][]string
	lang string
}

func (p *prompter) Prompt(_ context.Context, lang string, names ...string) ([]int16, error) {
	for _, n := range names {
		if !strings.HasPrefix(n, "vm-") && !strings.HasPrefix(n, "digits/") {
			return nil, module.ErrNoPrompt
		}
	}
	p.mu.Lock()
	p.got, p.lang = append(p.got, names), lang
	p.mu.Unlock()
	return make([]int16, 160*len(names)), nil
}

// TestSayPrompt checks that "prompt=" plays the recorded prompts, and
// that the words are said if a prompt is missing.
func TestSayPrompt(t *testing.T) {
	h := new(prompter)
	app := load(t, "app.say", h)
	err := app.Run(context.Background(), moduletest.NewMediaCall(), []string{"You have 2 messages", "prompt=vm-youhave+number:2+vm-messages", "lang=en_GB"})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.got) != 1 || strings.Join(h.got[0], " ") != "vm-youhave digits/2 vm-messages" || h.lang != "en_GB" {
		t.Errorf("prompts %q, lang %q", h.got, h.lang)
	}
	if len(h.said()) != 0 {
		t.Errorf("said %q, want no speech", h.said())
	}

	if err := app.Run(context.Background(), moduletest.NewMediaCall(), []string{"Goodbye", "prompt=goodbye"}); err != nil {
		t.Fatal(err)
	}
	if got := h.said(); len(got) != 1 || got[0] != "Goodbye" {
		t.Errorf("missing prompt: said %q, want the words", got)
	}
	if app.Run(context.Background(), moduletest.NewMediaCall(), []string{"x", "prompt=../etc/passwd"}) == nil {
		t.Error("no error for a bad prompt name")
	}
}
