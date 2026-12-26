package dial

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/module"
)

// SurveyConfig is the post-call survey of a queue. With the keypad
// survey, when the member hangs up first, the caller stays on the line
// and answers each question with a key from 1 to Scale. With the SMS
// survey, the caller gets one question by SMS after the call and
// answers with one digit.
type SurveyConfig struct {
	// Via is how the caller answers: SurveyKeys (the default), SurveySMS,
	// or SurveyBoth (the keypad when the member hangs up first, else an
	// SMS).
	Via string `json:"via"`
	// SMS is the SMS survey; necessary for SurveySMS and SurveyBoth.
	SMS *SMSSurvey `json:"sms"`
	// Alert tells the supervisors about a low score; nil for none.
	Alert *SurveyAlert `json:"alert"`
	// Questions are said one after the other; at least one. For
	// example "How satisfied are you with the agent? Press 1 to 5."
	Questions []string `json:"questions"`
	// Intro is said before the first question; empty for the default
	// text.
	Intro string `json:"intro"`
	// Thanks is said after the last question; empty for the default
	// text.
	Thanks string `json:"thanks"`
	// Scale is the highest key of an answer, from 2 to 9; default 5.
	Scale int `json:"scale"`
	// Timeout is the seconds to wait for each answer; default 6.
	Timeout int `json:"timeout"`
}

// The ways of a survey (SurveyConfig.Via).
const (
	SurveyKeys = "keys" // the keypad, on the call
	SurveySMS  = "sms"  // one question by SMS after the call
	SurveyBoth = "both" // the keypad when the member hangs up first, else SMS
)

// SMSSurvey is the SMS survey of a queue.
type SMSSurvey struct {
	// Text is the question, for example "Thank you for your call to
	// Acme. How did we do? Reply 1 (bad) to 5 (very good)."
	Text string `json:"text"`
	// From is the local user that sends the SMS, for the SMS account
	// ("senders"); default "survey".
	From string `json:"from"`
	// Target is the dial target of the SMS. "{number}" is the number of
	// the caller; default "sms:{number}".
	Target string `json:"target"`
	// Wait is the minutes that D-PBX waits for the answer; default 60.
	Wait int `json:"wait"`
}

// SurveyAlert tells the supervisors about a low score of a survey.
type SurveyAlert struct {
	// Below: a mean score under this value is low; default 3.
	Below float64 `json:"below"`
	// To are the targets of a text message about a low score, for
	// example ["sip:300"]; empty sends only the event.
	To []string `json:"to"`
}

// The default texts of the survey.
const (
	surveyIntro  = "Please stay on the line for a short survey about your call."
	surveyThanks = "Thank you for your answers. Goodbye."
)

// SurveyEvent is the event of one survey ("queue.survey").
type SurveyEvent struct {
	CallID string `json:"call_id"`
	Queue  string `json:"queue"`
	Member string `json:"member"` // the member that took the call, for example "sip:201"
	Caller string `json:"caller"` // the user or the number of the caller
	// Scores has one value for each question: the key, or 0 for no
	// answer.
	Scores []int  `json:"scores"`
	Via    string `json:"via"` // SurveyKeys or SurveySMS
}

// validate checks the survey and sets the defaults.
func (c *SurveyConfig) validate() error {
	if len(c.Questions) == 0 {
		return errors.New("survey: no questions")
	}
	if c.Scale == 0 {
		c.Scale = 5
	}
	if c.Scale < 2 || c.Scale > 9 {
		return fmt.Errorf("survey: scale %d is not from 2 to 9", c.Scale)
	}
	if c.Timeout < 0 {
		return errors.New("survey: a negative timeout")
	}
	if c.Timeout == 0 {
		c.Timeout = 6
	}
	if c.Intro == "" {
		c.Intro = surveyIntro
	}
	if c.Thanks == "" {
		c.Thanks = surveyThanks
	}
	switch c.Via {
	case "":
		c.Via = SurveyKeys
	case SurveyKeys:
	case SurveySMS, SurveyBoth:
		if c.SMS == nil || c.SMS.Text == "" {
			return fmt.Errorf("survey: via %q needs \"sms\" with a \"text\"", c.Via)
		}
		sms := *c.SMS
		if sms.Wait < 0 {
			return errors.New("survey: a negative sms wait")
		}
		sms.From = cmp.Or(sms.From, "survey")
		sms.Target = cmp.Or(sms.Target, "sms:{number}")
		sms.Wait = cmp.Or(sms.Wait, 60)
		c.SMS = &sms
	default:
		return fmt.Errorf("survey: via %q is not keys, sms or both", c.Via)
	}
	if c.Alert != nil {
		al := *c.Alert
		if al.Below < 0 {
			return errors.New("survey: a negative alert level")
		}
		al.Below = cmp.Or(al.Below, 3)
		c.Alert = &al
	}
	return nil
}

// keys tells if the survey asks on the call, when the member hangs up
// first.
func (c *SurveyConfig) keys() bool { return c != nil && c.Via != SurveySMS }

// sms tells if the survey sends an SMS when the caller does not get the
// keypad survey.
func (c *SurveyConfig) sms() bool { return c != nil && (c.Via == SurveySMS || c.Via == SurveyBoth) }

// survey asks the questions of the survey of a queue after the member
// hung up, records the scores in the call record, sends the event
// "queue.survey" and hangs up.
//
//   - member: the member that took the call.
func (a *App) survey(ctx context.Context, call module.Call, q *queue, member string) error {
	cfg := q.cfg.Survey
	keys := dtmf.NewReader(ctx, call.Media())
	defer keys.Stop()
	a.say(ctx, call, cfg.Intro)
	scores := make([]int, len(cfg.Questions))
	for i, text := range cfg.Questions {
		// A key during a text answers the next question (barge-in).
		a.say(ctx, call, text)
		v, err := a.answer(ctx, keys, cfg)
		if err != nil {
			break // the caller hung up
		}
		scores[i] = v
	}
	note := module.SurveyNote{Scores: scores, Member: member}
	module.NotesFrom(ctx).SetSurvey(note)
	a.surveyDone(ctx, q, SurveyEvent{CallID: call.ID(), Queue: q.name, Member: member,
		Caller: call.Caller().User, Scores: scores, Via: SurveyKeys})
	if ctx.Err() != nil {
		return nil
	}
	a.say(ctx, call, cfg.Thanks)
	return call.Hangup(ctx, 16)
}

// answer reads the answer to one question: a key from 1 to the scale.
// It returns 0 when the time is over or for a key that is not on the
// scale; an error only when the caller hung up.
func (a *App) answer(ctx context.Context, keys *dtmf.Reader, cfg *SurveyConfig) (int, error) {
	k, err := keys.Next(ctx, time.Duration(cfg.Timeout)*time.Second)
	switch {
	case errors.Is(err, dtmf.ErrTimeout):
		return 0, nil
	case err != nil:
		return 0, err
	case k < '1' || int(k-'0') > cfg.Scale:
		return 0, nil
	}
	return int(k - '0'), nil
}

// surveyDone logs a survey, sends the event "queue.survey", and tells
// the supervisors about a low score (event "queue.survey_low" and the
// text messages of the alert).
func (a *App) surveyDone(ctx context.Context, q *queue, ev SurveyEvent) {
	a.log.Info("dial: queue survey", "queue", ev.Queue, "member", ev.Member, "scores", ev.Scores, "via", ev.Via)
	if a.events != nil {
		a.events.Event("queue.survey", ev)
	}
	al := q.cfg.Survey.Alert
	mean, ok := module.SurveyNote{Scores: ev.Scores}.Mean()
	if al == nil || !ok || mean >= al.Below {
		return
	}
	if a.events != nil {
		a.events.Event("queue.survey_low", ev)
	}
	if a.texts == nil {
		return
	}
	body := fmt.Sprintf("Low survey score %.1f of %d in queue %s for %s. Caller %s.",
		mean, q.cfg.Survey.Scale, ev.Queue, ev.Member, cmp.Or(ev.Caller, "unknown"))
	ctx = context.WithoutCancel(ctx)
	for _, t := range al.To {
		if err := a.texts.SendText(ctx, t, module.Text{From: "survey", Name: "Survey", To: t, Body: body}); err != nil {
			a.log.Warn("dial: survey alert not sent", "target", t, "err", err)
		}
	}
}

// startSMSSurvey sends the SMS survey to the caller after the call, if
// the caller has a number. It returns at once; the wait for the answer
// runs in the background.
//
//   - member: the member that took the call.
func (a *App) startSMSSurvey(ctx context.Context, call module.Call, q *queue, member string) {
	number := call.Caller().User
	if len(number) < 2 || strings.Trim(number, "+0123456789") != "" {
		return // an extension or an anonymous caller
	}
	ev := SurveyEvent{CallID: call.ID(), Queue: q.name, Member: member, Caller: number, Via: SurveySMS}
	go a.smsSurvey(context.WithoutCancel(ctx), q, ev)
}

// smsSurvey sends the question of the SMS survey and waits for the
// answer: one digit from the number of the caller. The answer goes to
// the call record (module.Surveys) and to the events. With no answer
// in the wait time, nothing is recorded.
func (a *App) smsSurvey(ctx context.Context, q *queue, ev SurveyEvent) {
	sv := q.cfg.Survey
	if a.inboxes == nil || a.texts == nil {
		a.log.Warn("dial: no SMS survey: the switch has no text messages", "queue", q.name)
		return
	}
	answers := make(chan string, 1)
	closeInbox, err := a.inboxes.OpenInbox(module.AnswerInbox(ev.Caller), func(t module.Text) {
		select {
		case answers <- t.Body:
		default:
		}
	})
	if err != nil {
		a.log.Info("dial: no SMS survey: one waits for the number", "number", ev.Caller)
		return
	}
	defer closeInbox()
	target := strings.ReplaceAll(sv.SMS.Target, "{number}", ev.Caller)
	if err := a.texts.SendText(ctx, target, module.Text{From: sv.SMS.From, To: target, Body: sv.SMS.Text}); err != nil {
		a.log.Warn("dial: SMS survey not sent", "target", target, "err", err)
		return
	}
	t := time.NewTimer(time.Duration(sv.SMS.Wait) * time.Minute)
	defer t.Stop()
	select {
	case body := <-answers:
		v := int(strings.TrimSpace(body)[0] - '0')
		if v > sv.Scale {
			v = 0
		}
		ev.Scores = []int{v}
		if a.surveys != nil {
			a.surveys.RecordSurvey(ev.CallID, module.SurveyNote{Scores: ev.Scores, Member: ev.Member})
		}
		a.surveyDone(ctx, q, ev)
	case <-t.C:
		a.log.Info("dial: no answer to the SMS survey", "queue", q.name, "number", ev.Caller)
	case <-ctx.Done():
	}
}
