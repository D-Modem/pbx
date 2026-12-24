package dial

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
)

// textChannel is the fake "sip" channel that also sends texts.
type textChannel struct {
	*fakeChannel
	mu    sync.Mutex
	texts []module.Text
}

func (c *textChannel) SendText(_ context.Context, _ string, t module.Text) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, t)
	return nil
}

// eventSink keeps the events.
type eventSink chan any

func (e eventSink) Event(kind string, data any) {
	if kind == "alert.sent" {
		e <- data
	}
}

// TestAlert sends an alert from a phone: the page, the text and the
// call list, then the event with the results.
func TestAlert(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &textChannel{fakeChannel: &fakeChannel{targets: map[string]behaviour{
		"sip:201":            answerAfter(0, newLeg("201")),
		"sip:+15550001@pstn": answerAfter(0, newLeg("mobile")),
		"sip:+15550002@pstn": fails(19), // no answer
	}}}
	sw.AddChannel(ch)
	events := make(eventSink, 1)
	sw.SetEvents(events)
	m, err := module.Load("app.alert", sw.Host("app.alert", func(v any) error {
		v.(*Config).Alerts = map[string]Alert{"fire": {
			Text: "Fire alarm. Leave the building.", Repeat: 1, Ring: 2,
			Page: []string{"sip:201"}, Texts: []string{"sip:202"}, Call: []string{"sip:+15550001@pstn", "sip:+15550002@pstn"},
		}}
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	defer a.Close()
	if got := a.AlertNames(); len(got) != 1 || got[0] != "fire" {
		t.Errorf("names %v", got)
	}
	call := newCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(context.Background(), call, []string{"fire"}) }()
	waitAnswer(t, call)
	drainCall(call)
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-events:
		ev := d.(alertSent)
		if ev.Name != "fire" || ev.By != "test" || ev.Paged != 1 || ev.Texted != 1 || ev.Answered != 1 {
			t.Errorf("event %+v", ev)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no event")
	}
	ch.mu.Lock()
	if len(ch.texts) != 1 || ch.texts[0].Body != "Fire alarm. Leave the building." || ch.texts[0].To != "sip:202" {
		t.Errorf("texts %+v", ch.texts)
	}
	ch.mu.Unlock()
	if err := a.SendAlert(context.Background(), "flood", "api"); err == nil {
		t.Error("unknown alert")
	}
}

// TestCheckAlerts checks the configuration.
func TestCheckAlerts(t *testing.T) {
	for _, al := range []map[string]Alert{
		{"a b": {Text: "x", Page: []string{"sip:1"}}},
		{"a": {Page: []string{"sip:1"}}},
		{"a": {Text: "x"}},
		{"a": {Sound: "x.wav", Texts: []string{"sip:1"}}},
	} {
		if err := checkAlerts(al); err == nil {
			t.Errorf("%+v: no error", al)
		}
	}
}
