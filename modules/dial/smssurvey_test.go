package dial

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// surveyHost is the text messages, the inboxes and the survey keeper
// of a test.
type surveyHost struct {
	mu      sync.Mutex
	sent    []string // target and body of each text
	inboxes map[string]func(module.Text)
	kept    map[string]module.SurveyNote
}

func (h *surveyHost) SendText(_ context.Context, target string, t module.Text) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sent = append(h.sent, target+" "+t.Body)
	return nil
}

func (h *surveyHost) OpenInbox(addr string, take func(module.Text)) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.inboxes[addr]; ok {
		return nil, module.ErrInboxTaken
	}
	h.inboxes[addr] = take
	return func() { h.mu.Lock(); delete(h.inboxes, addr); h.mu.Unlock() }, nil
}

func (h *surveyHost) TakeText(addr string, t module.Text) bool {
	h.mu.Lock()
	take, ok := h.inboxes[addr]
	h.mu.Unlock()
	if ok {
		go take(t)
	}
	return ok
}

func (h *surveyHost) RecordSurvey(callID string, s module.SurveyNote) {
	h.mu.Lock()
	h.kept[callID] = s
	h.mu.Unlock()
}

// texts returns the sent texts.
func (h *surveyHost) texts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sent)
}

// TestSMSSurvey checks the SMS survey after a queue call: the question
// goes to the number of the caller, the one-digit answer goes to the
// call record and the events, and a low score sends the alert.
func TestSMSSurvey(t *testing.T) {
	leg := newLeg("201")
	a, _, _ := setupQueue(t, QueueConfig{Members: []string{"sip:201"},
		Survey: &SurveyConfig{Questions: []string{"Agent?"}, Via: SurveyBoth,
			SMS:   &SMSSurvey{Text: "How did we do? Reply 1 to 5."},
			Alert: &SurveyAlert{To: []string{"sip:300"}}}},
		map[string]behaviour{"sip:201": answerAfter(0, leg)})
	h := &surveyHost{inboxes: map[string]func(module.Text){}, kept: map[string]module.SurveyNote{}}
	ev := &fakeEvents{}
	a.texts, a.inboxes, a.surveys, a.events = h, h, h, ev
	call := newCall()
	call.From = &guard.Caller{User: "+15551234567", Trunk: "pstn"}
	ctx, hangUp := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"q", "nocn"}) }()
	waitAnswer(t, call)
	waitFor(t, "member on the call", func() bool { return a.Queues()[0].Members[0].State == StateOnCall })
	// The caller hangs up first: no keypad survey, but an SMS.
	hangUp()
	call.pipe.Close()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "question", func() bool { return len(h.texts()) == 1 })
	if got := h.texts()[0]; got != "sms:+15551234567 How did we do? Reply 1 to 5." {
		t.Fatalf("question %q", got)
	}
	if !h.TakeText(module.AnswerInbox("+15551234567"), module.Text{Body: "2"}) {
		t.Fatal("no inbox for the answer")
	}
	waitFor(t, "alert", func() bool { return len(h.texts()) == 2 })
	if got := h.texts()[1]; !strings.HasPrefix(got, "sip:300 Low survey score 2.0 of 5 in queue q for sip:201") {
		t.Errorf("alert %q", got)
	}
	h.mu.Lock()
	kept := h.kept[call.ID()]
	h.mu.Unlock()
	if !slices.Equal(kept.Scores, []int{2}) || kept.Member != "sip:201" {
		t.Errorf("kept %+v", kept)
	}
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if len(ev.list) != 2 || ev.list[0].(SurveyEvent).Via != SurveySMS {
		t.Errorf("events %+v", ev.list)
	}
	waitFor(t, "closed inbox", func() bool { return !h.TakeText(module.AnswerInbox("+15551234567"), module.Text{Body: "5"}) })
}

// TestSurveyConfig checks the defaults and the errors of a survey.
func TestSurveyConfig(t *testing.T) {
	c := SurveyConfig{Questions: []string{"a"}, Via: SurveySMS, SMS: &SMSSurvey{Text: "Rate us"}, Alert: &SurveyAlert{}}
	if err := c.validate(); err != nil || c.SMS.From != "survey" || c.SMS.Target != "sms:{number}" || c.SMS.Wait != 60 || c.Alert.Below != 3 || c.keys() || !c.sms() {
		t.Fatalf("defaults %+v %+v %v", c.SMS, c.Alert, err)
	}
	k := SurveyConfig{Questions: []string{"a"}}
	if err := k.validate(); err != nil || k.Via != SurveyKeys || !k.keys() || k.sms() {
		t.Fatalf("keys %+v %v", k, err)
	}
	for _, bad := range []SurveyConfig{
		{Questions: []string{"a"}, Via: "fax"},
		{Questions: []string{"a"}, Via: SurveySMS},
		{Questions: []string{"a"}, Via: SurveyBoth, SMS: &SMSSurvey{Text: "x", Wait: -1}},
		{Questions: []string{"a"}, Alert: &SurveyAlert{Below: -1}},
	} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}
