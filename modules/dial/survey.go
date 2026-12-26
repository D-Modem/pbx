package dial

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/module"
)

// SurveyConfig is the post-call survey of a queue. When the member
// hangs up first, the caller stays on the line and answers each
// question with a key from 1 to Scale.
type SurveyConfig struct {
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
	Scores []int `json:"scores"`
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
	return nil
}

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
	a.log.Info("dial: queue survey", "queue", q.name, "member", member, "scores", scores)
	if a.events != nil {
		a.events.Event("queue.survey", SurveyEvent{CallID: call.ID(), Queue: q.name, Member: member,
			Caller: call.Caller().User, Scores: scores})
	}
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
