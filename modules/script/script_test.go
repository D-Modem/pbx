package script

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/pin"
)

// host is a host with a script directory, a fake speech engine that
// records the texts, and one user (201, PIN 1234).
type host struct {
	dir string

	mu    sync.Mutex
	texts []string
}

func (*host) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }
func (h *host) Decode(v any) error {
	b, _ := json.Marshal(Config{Dir: h.dir, MaxTime: 60})
	return json.Unmarshal(b, v)
}
func (h *host) Speak(_ context.Context, text string) ([]int16, error) {
	h.mu.Lock()
	h.texts = append(h.texts, text)
	h.mu.Unlock()
	return make([]int16, 160), nil
}
func (*host) Credentials(user string) (module.Credentials, bool) {
	return module.Credentials{PIN: "1234"}, user == "201"
}
func (*host) ClientOf(_ context.Context, number string) (string, bool) {
	if number == "+15551234567" {
		return "Sydney", true
	}
	return "", false
}

// said returns the texts so far.
func (h *host) said() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.texts...)
}

// languages are the two apps, with the file extension of a script.
var languages = []struct{ app, ext string }{{"app.starlark", ".star"}, {"app.lua", ".lua"}}

// setup writes the scripts and loads the app of a language.
//
//   - scripts: the scripts by name, without the extension.
func setup(t *testing.T, app, ext string, scripts map[string]string) (module.App, *host) {
	t.Helper()
	h := &host{dir: t.TempDir()}
	for name, src := range scripts {
		if err := os.WriteFile(filepath.Join(h.dir, name+ext), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := module.Load(app, h)
	if err != nil {
		t.Fatal(err)
	}
	return m.(module.App), h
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

// menu is the same script in both languages: it greets the caller,
// asks for a key and jumps to a route, or hangs up with cause 17.
var menu = map[string]string{
	".star": `
answer()
say("Hello " + caller["id"] + " " + caller["dialled"])
k = ask("Press a key", max=1, wait=1)
if k == "1":
    jump(context="main", exten="1" + args[0])
log("no key")
hangup(17)
`,
	".lua": `
answer()
say("Hello " .. caller.id .. " " .. caller.dialled)
local k = ask("Press a key", 1, 1)
if k == "1" then
  jump("main", "1" .. args[1])
end
log("no key")
hangup(17)
`,
}

func TestMenu(t *testing.T) {
	for _, l := range languages {
		t.Run(l.app, func(t *testing.T) {
			app, h := setup(t, l.app, l.ext, map[string]string{"menu": menu[l.ext]})
			ctx := module.WithDialled(context.Background(), "500")
			file := "menu" + l.ext

			// A key: the jump.
			c := moduletest.NewMediaCall()
			c.From = &guard.Caller{Authenticated: true, User: "201"}
			done := make(chan error, 1)
			go func() { done <- app.Run(ctx, c, []string{file, "7"}) }()
			for len(h.said()) < 2 {
				time.Sleep(time.Millisecond)
			}
			press(c, "1")
			g, ok := errors.AsType[*module.Goto](<-done)
			if !ok || g.Context != "main" || g.Exten != "17" {
				t.Fatalf("goto %+v", g)
			}
			if s := h.said(); s[0] != "Hello 201 500" || s[1] != "Press a key" || !c.Answered {
				t.Errorf("said %q, answered %v", s, c.Answered)
			}

			// No key: the hangup, and no error.
			c = moduletest.NewMediaCall()
			if err := app.Run(ctx, c, []string{file, "7"}); err != nil || c.Cause != 17 {
				t.Errorf("no key: %v, cause %d", err, c.Cause)
			}
		})
	}
}

func TestBuiltins(t *testing.T) {
	scripts := map[string]map[string]string{
		".star": {
			"pin":    `jump(exten="ok" if check_pin("201", "1234") and not check_pin("201", "9") else "bad")`,
			"words":  `jump(exten=digits("2#"))`,
			"kinds":  `tone("busy", seconds="5")`,
			"extra":  `say("a", "b")`,
			"twice":  `say("a", text="b")`,
			"loadit": `load("x.star", "y")`,
			"escape": `play("../x.wav")`,
			"spin":   "while True:\n    pass",
		},
		".lua": {
			"pin":    `if check_pin("201", "1234") and not check_pin("201", "9") then jump("", "ok") else jump("", "bad") end`,
			"words":  `jump("", digits("2#"))`,
			"kinds":  `tone("busy", "5")`,
			"extra":  `say("a", "b")`,
			"twice":  `pcall(jump, "", "x"); say("after")`, // a caught jump still stops the script
			"loadit": `dofile("x.lua")`,
			"escape": `play("../x.wav")`,
			"spin":   "while true do end",
		},
	}
	for _, l := range languages {
		t.Run(l.app, func(t *testing.T) {
			pin.Default = pin.Checker{} // no lockout from other tests
			app, h := setup(t, l.app, l.ext, scripts[l.ext])
			run := func(name string, timeout time.Duration) error {
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				return app.Run(ctx, moduletest.NewMediaCall(), []string{name + l.ext})
			}
			if g, ok := errors.AsType[*module.Goto](run("pin", 5*time.Second)); !ok || g.Exten != "ok" {
				t.Errorf("check_pin: %+v", g)
			}
			if g, ok := errors.AsType[*module.Goto](run("words", 5*time.Second)); !ok || g.Exten != "2, pound" {
				t.Errorf("digits: %+v", g)
			}
			for _, name := range []string{"kinds", "extra", "loadit", "escape"} {
				if err := run(name, 5*time.Second); err == nil {
					t.Errorf("%s: no error", name)
				}
			}
			if l.ext == ".star" {
				if err := run("twice", 5*time.Second); err == nil || !strings.Contains(err.Error(), "twice") {
					t.Errorf("twice: %v", err)
				}
			} else {
				if g, ok := errors.AsType[*module.Goto](run("twice", 5*time.Second)); !ok || g.Exten != "x" || len(h.said()) != 0 {
					t.Errorf("pcall(jump): %+v, said %q", g, h.said())
				}
			}
			start := time.Now()
			if err := run("spin", 300*time.Millisecond); err == nil || time.Since(start) > 3*time.Second {
				t.Errorf("spin: %v after %v", err, time.Since(start))
			}
			if err := run("missing", time.Second); err == nil {
				t.Error("missing: no error")
			}
		})
	}
}

// TestReload checks that a changed file is compiled again.
func TestReload(t *testing.T) {
	app, h := setup(t, "app.lua", ".lua", map[string]string{"r": `jump("", "one")`})
	ctx := context.Background()
	if g, _ := errors.AsType[*module.Goto](app.Run(ctx, moduletest.NewMediaCall(), []string{"r.lua"})); g == nil || g.Exten != "one" {
		t.Fatalf("first: %+v", g)
	}
	path := filepath.Join(h.dir, "r.lua")
	os.WriteFile(path, []byte(`jump("", "second")`), 0o644)
	later := time.Now().Add(time.Second)
	os.Chtimes(path, later, later)
	if g, _ := errors.AsType[*module.Goto](app.Run(ctx, moduletest.NewMediaCall(), []string{"r.lua"})); g == nil || g.Exten != "second" {
		t.Fatalf("after the change: %+v", g)
	}
}

// BenchmarkRun measures the cost of one script on one call: a new
// interpreter state, the builtins, and a short script that jumps.
func BenchmarkRun(b *testing.B) {
	src := map[string]string{
		".star": "n = 0\nfor i in range(100):\n    n += i\njump(exten=str(n))",
		".lua":  "local n = 0\nfor i = 0, 99 do n = n + i end\njump(\"\", tostring(n))",
	}
	for _, l := range languages {
		b.Run(l.app, func(b *testing.B) {
			h := &host{dir: b.TempDir()}
			os.WriteFile(filepath.Join(h.dir, "b"+l.ext), []byte(src[l.ext]), 0o644)
			m, err := module.Load(l.app, h)
			if err != nil {
				b.Fatal(err)
			}
			app, ctx, call := m.(module.App), context.Background(), new(moduletest.Call)
			b.ReportAllocs()
			for b.Loop() {
				if g, _ := errors.AsType[*module.Goto](app.Run(ctx, call, []string{"b" + l.ext})); g == nil || g.Exten != "4950" {
					b.Fatalf("goto %+v", g)
				}
			}
		})
	}
}

// TestLogin checks that jump logs the caller in only as a user whose
// PIN check_pin accepted.
func TestLogin(t *testing.T) {
	pin.Default = pin.Checker{}
	app, _ := setup(t, "app.starlark", ".star", map[string]string{
		"good":  `check_pin("201", "1234") or fail("pin")` + "\n" + `jump(context="local", login="201")`,
		"other": `check_pin("201", "1234")` + "\n" + `jump(context="local", login="202")`,
		"none":  `jump(context="local", login="201")`,
	})
	ctx := context.Background()
	call := &moduletest.Call{From: &guard.Caller{User: "anonymous", Context: "jail"}}
	g, _ := errors.AsType[*module.Goto](app.Run(ctx, call, []string{"good.star"}))
	if g == nil || g.Caller == nil || !g.Caller.Authenticated || g.Caller.User != "201" || g.Caller.Context != "local" {
		t.Fatalf("good: %+v", g)
	}
	for _, name := range []string{"other.star", "none.star"} {
		if err := app.Run(ctx, call, []string{name}); err == nil || !strings.Contains(err.Error(), "login=") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestExamples compiles the example scripts.
func TestExamples(t *testing.T) {
	files, _ := filepath.Glob("../../examples/scripts/*")
	if len(files) == 0 {
		t.Fatal("no example scripts")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		switch filepath.Ext(f) {
		case ".star":
			_, err = starlarkEngine.compile(f, src)
		case ".lua":
			_, err = luaEngine.compile(f, src)
		default:
			t.Fatalf("%s: not a script", f)
		}
		if err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// TestClient checks caller["client"]: the client of the caller ID.
func TestClient(t *testing.T) {
	scripts := map[string]string{
		".star": `jump(exten=caller["client"] or "none")`,
		".lua":  `if caller.client ~= "" then jump("", caller.client) else jump("", "none") end`,
	}
	for _, l := range languages {
		app, _ := setup(t, l.app, l.ext, map[string]string{"c": scripts[l.ext]})
		for number, want := range map[string]string{"+15551234567": "Sydney", "201": "none"} {
			call := &moduletest.Call{From: &guard.Caller{User: number, Trunk: "pstn"}}
			g, _ := errors.AsType[*module.Goto](app.Run(context.Background(), call, []string{"c" + l.ext}))
			if g == nil || g.Exten != want {
				t.Errorf("%s, %s: %+v, want %s", l.app, number, g, want)
			}
		}
	}
}

// Recognize gives "yes please" for audio with sound, and "" for none.
func (h *host) Recognize(_ context.Context, audio []int16, lang string) (string, error) {
	for _, s := range audio {
		if s > 1000 || s < -1000 {
			return "yes please " + lang, nil
		}
	}
	return "", nil
}

// speak sends 400 ms of a loud tone, then quiet, to the call, after the
// script says text.
func speak(c *moduletest.MediaCall, h *host, text string) {
	for !slices.Contains(h.said(), text) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // the end of the question
	pcm := make([]int16, 160)
	for i := range 120 {
		for j := range pcm {
			pcm[j] = 0
			if i < 20 {
				pcm[j] = int16(8000 - 16000*(j/10%2))
			}
		}
		f := media.NewFrame(media.G711u20, 160)
		g711.EncodeTo(f.Payload, pcm, media.CodecPCMU)
		if c.M.In.WriteFrame(context.Background(), f) != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func TestListen(t *testing.T) {
	scripts := map[string]string{
		".star": `
w = listen("Say yes", seconds=5, silence=1, lang="en")
if w == "yes please en":
    jump(context="main", exten="1")
hangup(17)
`,
		".lua": `
local w = listen("Say yes", 5, 1, "en")
if w == "yes please en" then
  jump("main", "1")
end
hangup(17)
`,
	}
	for _, l := range languages {
		t.Run(l.app, func(t *testing.T) {
			app, h := setup(t, l.app, l.ext, map[string]string{"listen": scripts[l.ext]})
			c := moduletest.NewMediaCall()
			go speak(c, h, "Say yes")
			g, ok := errors.AsType[*module.Goto](app.Run(context.Background(), c, []string{"listen" + l.ext}))
			if !ok || g.Exten != "1" {
				t.Fatalf("goto %+v", g)
			}
		})
	}
}
