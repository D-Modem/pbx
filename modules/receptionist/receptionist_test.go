package receptionist

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// cfg is the configuration of the tests: two departments and one
// answer.
const cfg = `{"receptionists": {"main": {
	"greeting": "Welcome to Acme.",
	"context": "reception",
	"operator": "0",
	"tries": 2,
	"departments": [
		{"name": "Sales", "about": "prices and orders", "exten": "200"},
		{"name": "Support", "about": "help with a product", "exten": "300"}
	],
	"answers": [{"question": "opening hours", "text": "We are open from 9 to 5."}]
}}}`

// host is a fake host. The speech engine records the texts. The
// recognizer gives the next of words for audio with sound. The model
// gives the next of replies.
type host struct {
	mu      sync.Mutex
	texts   []string
	words   []string
	replies []string
	chatErr error
	system  string
}

func (*host) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }
func (*host) Decode(v any) error   { return json.Unmarshal([]byte(cfg), v) }
func (h *host) Speak(_ context.Context, text string) ([]int16, error) {
	h.mu.Lock()
	h.texts = append(h.texts, text)
	h.mu.Unlock()
	return make([]int16, 160), nil
}
func (h *host) Recognize(_ context.Context, audio []int16, _ string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.words[0]
	h.words = h.words[1:]
	return w, nil
}
func (h *host) Chat(_ context.Context, system, user string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.system = system
	if h.chatErr != nil {
		return "", h.chatErr
	}
	r := h.replies[0]
	h.replies = h.replies[1:]
	return r, nil
}

// said returns the texts so far.
func (h *host) said() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.texts)
}

// caller speaks after each of the texts: 400 ms of a loud tone, then
// quiet.
func caller(c *moduletest.MediaCall, h *host, after ...string) {
	for _, text := range after {
		for !slices.Contains(h.said(), text) {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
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
}

// run runs the receptionist "main" on a call.
func run(t *testing.T, h *host, after ...string) (*module.Goto, *moduletest.MediaCall) {
	t.Helper()
	m, err := module.Load("app.receptionist", h)
	if err != nil {
		t.Fatal(err)
	}
	c := moduletest.NewMediaCall()
	go caller(c, h, after...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = m.(module.App).Run(ctx, c, []string{"main"})
	g, _ := errors.AsType[*module.Goto](err)
	return g, c
}

// TestAnswerThenRoute: the caller asks a set question, then wants
// sales.
func TestAnswerThenRoute(t *testing.T) {
	h := &host{
		words:   []string{"when are you open", "I want to buy a phone"},
		replies: []string{"```json\n{\"action\":\"answer\",\"answer\":0}\n```", `{"action":"route","department":"0"}`},
	}
	g, _ := run(t, h, "Welcome to Acme.", "We are open from 9 to 5. Can I help you with something else?")
	if g == nil || g.Context != "reception" || g.Exten != "200" {
		t.Fatalf("goto %+v", g)
	}
	if !slices.Contains(h.said(), "I will connect you to Sales.") {
		t.Errorf("said %q", h.said())
	}
	if !strings.Contains(h.system, "0. Sales: prices and orders") || !strings.Contains(h.system, "0. opening hours") {
		t.Errorf("instructions:\n%s", h.system)
	}
}

// TestUnclear: after two answers that the model does not understand,
// the call goes to the operator.
func TestUnclear(t *testing.T) {
	h := &host{words: []string{"blah", "blah blah"}, replies: []string{`{"action":"route","department":7}`, "I am not sure"}}
	g, _ := run(t, h, "Welcome to Acme.", "Sorry, I did not understand. Please say it in a different way.")
	if g == nil || g.Exten != "0" || !slices.Contains(h.said(), "I will connect you to a person.") {
		t.Fatalf("goto %+v, said %q", g, h.said())
	}
}

// TestModelDown: when the model fails, the call goes to the operator.
func TestModelDown(t *testing.T) {
	h := &host{words: []string{"sales please"}, chatErr: errors.New("ai: no server is up")}
	if g, _ := run(t, h, "Welcome to Acme."); g == nil || g.Exten != "0" {
		t.Fatalf("goto %+v", g)
	}
}

// TestDone: the caller says goodbye; the app hangs up.
func TestDone(t *testing.T) {
	h := &host{words: []string{"no thanks bye"}, replies: []string{`{"action":"done"}`}}
	g, c := run(t, h, "Welcome to Acme.")
	if g != nil || c.Cause != 16 || !slices.Contains(h.said(), "Thank you for calling. Goodbye.") {
		t.Fatalf("goto %+v, cause %d, said %q", g, c.Cause, h.said())
	}
}

func TestParse(t *testing.T) {
	var c Config
	json.Unmarshal([]byte(cfg), &c)
	r := c.Receptionists["main"]
	for out, want := range map[string]decision{
		`{"action":"route","department":1}`:         {Action: actionRoute, Department: 1, Answer: -1},
		`Sure! {"action": "answer", "answer": "0"}`: {Action: actionAnswer, Department: -1, Answer: 0},
		`{"action":"answer","answer":3}`:            {Action: actionUnclear},
		`{"action":"transfer","department":0}`:      {Action: actionUnclear},
		`no json`:                                   {Action: actionUnclear},
		`{"action":"done"}`:                         {Action: actionDone, Department: -1, Answer: -1},
	} {
		if got := r.parse(out); got != want {
			t.Errorf("parse(%q) = %+v, want %+v", out, got, want)
		}
	}
}

func TestConfig(t *testing.T) {
	for _, r := range []Receptionist{
		{},
		{Departments: []Department{{Name: "Sales"}}},
		{Answers: []Answer{{Question: "x"}}},
		{Departments: []Department{{Name: "S", Exten: "1"}}, Tries: 50},
	} {
		if err := r.defaults("x"); err == nil {
			t.Errorf("%+v: no error", r)
		}
	}
}
