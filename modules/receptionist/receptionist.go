// Package receptionist has app.receptionist, the AI receptionist. It
// greets the caller and listens. The speech recognition engine changes
// the words to text, and the language model selects what to do: send
// the call to a department, say one of the set answers, or ask again.
//
// The language model only selects from the configuration. The words
// that the caller hears are the texts of the configuration, so that
// the model cannot say a wrong fact.
package receptionist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/asr"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

func init() { module.RegisterApp("app.receptionist", provision) }

// Config is the configuration of app.receptionist ("apps" object).
type Config struct {
	// Receptionists are the receptionists by name. The argument of the
	// route selects one.
	Receptionists map[string]*Receptionist `json:"receptionists"`
}

// Receptionist is one AI receptionist.
type Receptionist struct {
	// Greeting is the first text, for example "Thank you for calling
	// Acme. How can I help you?"
	Greeting string `json:"greeting"`
	// Context is the dialplan context of the departments and of the
	// keys. Empty: the context of the call.
	Context string `json:"context"`
	// Departments are where the calls go.
	Departments []Department `json:"departments"`
	// Answers are the set answers to common questions.
	Answers []Answer `json:"answers"`
	// Operator is the number in Context for a caller that the model
	// does not understand after Tries; empty: "t".
	Operator string `json:"operator"`
	// Tries is the number of answers that the model does not
	// understand before the call goes to Operator; default 3.
	Tries int `json:"tries"`
	// Turns is the most questions of one call; default 8.
	Turns int `json:"turns"`
	// Language is the language of the callers, for example "en".
	Language string `json:"language"`
	// Listen is the longest answer in seconds; default 15.
	Listen int `json:"listen"`
	// Silence is the quiet time in seconds that ends an answer;
	// default 1.
	Silence int `json:"silence"`

	// The texts of the receptionist. The defaults are in English.
	Transfer   string `json:"transfer"`    // before a transfer; "%s" is the name of the department
	Again      string `json:"again"`       // when the model does not understand
	NoInput    string `json:"no_input"`    // when the caller says nothing
	More       string `json:"more"`        // after a set answer
	Goodbye    string `json:"goodbye"`     // when the caller has no more questions
	ToOperator string `json:"to_operator"` // before the call goes to Operator
}

// Department is one place where calls go.
type Department struct {
	Name  string `json:"name"`  // for example "Sales"
	About string `json:"about"` // what the department does, for the model
	Exten string `json:"exten"` // the number in Context
}

// Answer is a set answer.
type Answer struct {
	Question string `json:"question"` // for example "opening hours"
	Text     string `json:"text"`     // what the caller hears
}

// defaults sets the empty fields and checks the configuration.
func (r *Receptionist) defaults(name string) error {
	if len(r.Departments) == 0 && len(r.Answers) == 0 {
		return fmt.Errorf("app.receptionist %q: no departments and no answers", name)
	}
	for _, d := range r.Departments {
		if d.Name == "" || d.Exten == "" {
			return fmt.Errorf("app.receptionist %q: a department needs a name and an exten", name)
		}
	}
	for _, a := range r.Answers {
		if a.Question == "" || a.Text == "" {
			return fmt.Errorf("app.receptionist %q: an answer needs a question and a text", name)
		}
	}
	set := func(v *int, def, lo, hi int, key string) error {
		if *v == 0 {
			*v = def
		}
		if *v < lo || *v > hi {
			return fmt.Errorf("app.receptionist %q: %s=%d is not from %d to %d", name, key, *v, lo, hi)
		}
		return nil
	}
	if err := errors.Join(set(&r.Tries, 3, 1, 10, "tries"), set(&r.Turns, 8, 1, 30, "turns"),
		set(&r.Listen, 15, 2, 60, "listen"), set(&r.Silence, 1, 1, 10, "silence")); err != nil {
		return err
	}
	text := func(v *string, def string) {
		if *v == "" {
			*v = def
		}
	}
	text(&r.Greeting, "Hello. How can I help you?")
	text(&r.Transfer, "I will connect you to %s.")
	text(&r.Again, "Sorry, I did not understand. Please say it in a different way.")
	text(&r.NoInput, "Sorry, I did not hear you.")
	text(&r.More, "Can I help you with something else?")
	text(&r.Goodbye, "Thank you for calling. Goodbye.")
	text(&r.ToOperator, "I will connect you to a person.")
	if r.Operator == "" {
		r.Operator = "t"
	}
	return nil
}

// app is the loaded app.
type app struct {
	cfg       Config
	speaker   module.Speaker
	asr       module.Recognizer
	assistant module.Assistant
	log       *slog.Logger
}

// provision loads the configuration and takes the engines of the host.
func provision(host module.Host) (module.RunFunc, error) {
	a := &app{log: host.Logger()}
	if err := host.Decode(&a.cfg); err != nil {
		return nil, err
	}
	for name, r := range a.cfg.Receptionists {
		if err := r.defaults(name); err != nil {
			return nil, err
		}
	}
	var ok bool
	if a.speaker, ok = host.(module.Speaker); !ok {
		return nil, errors.New("app.receptionist: the host has no speech engine")
	}
	if a.asr, ok = host.(module.Recognizer); !ok {
		return nil, errors.New("app.receptionist: the host has no speech recognition")
	}
	if a.assistant, ok = host.(module.Assistant); !ok {
		return nil, errors.New("app.receptionist: the host has no language model")
	}
	return a.run, nil
}

// run is app.receptionist.
//
//   - args: the name of the receptionist.
func (a *app) run(ctx context.Context, call module.Call, args []string) error {
	if len(args) != 1 {
		return errors.New("app.receptionist: give the name of the receptionist")
	}
	r := a.cfg.Receptionists[args[0]]
	if r == nil {
		return fmt.Errorf("app.receptionist: no receptionist %q", args[0])
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	p, keys := tone.NewPlayer(call.Media()), dtmf.NewReader(ctx, call.Media())
	defer keys.Stop() // the app of the transfer reads the media
	s := &session{app: a, r: r, call: call, p: p, keys: keys, system: r.instructions()}
	return s.talk(ctx)
}

// session is one call to the receptionist.
type session struct {
	*app
	r      *Receptionist
	call   module.Call
	p      *tone.Player
	keys   *dtmf.Reader
	system string // the instructions to the model
}

// talk asks the caller and does what the model selects, until a
// transfer, the end of the tries, or the end of the turns.
func (s *session) talk(ctx context.Context) error {
	say := s.r.Greeting
	misses := 0
	for range s.r.Turns {
		words, key, err := s.ask(ctx, say)
		if err != nil {
			return err
		}
		if key != 0 {
			// A key works as in a voice menu: the number in the context.
			return &module.Goto{Context: s.r.Context, Exten: string(key), Fallback: "i"}
		}
		if words == "" {
			misses++
			say = s.r.NoInput + " " + s.r.Greeting
		} else {
			d, err := s.decide(ctx, words)
			if err != nil {
				return s.toOperator(ctx, err)
			}
			s.log.Info("app.receptionist: decision", "call", s.call.ID(), "words", words, "action", d.Action, "department", d.Department, "answer", d.Answer)
			switch d.Action {
			case actionRoute:
				dep := s.r.Departments[d.Department]
				s.say(ctx, fmt.Sprintf(s.r.Transfer, dep.Name))
				return &module.Goto{Context: s.r.Context, Exten: dep.Exten}
			case actionAnswer:
				misses = 0
				say = s.r.Answers[d.Answer].Text + " " + s.r.More
				continue
			case actionDone:
				s.say(ctx, s.r.Goodbye)
				return s.call.Hangup(ctx, 16)
			default:
				misses++
				say = s.r.Again
			}
		}
		if misses >= s.r.Tries {
			return s.toOperator(ctx, nil)
		}
	}
	return s.toOperator(ctx, nil)
}

// toOperator sends the call to the operator.
//
//   - err: why; nil when the model did not understand.
func (s *session) toOperator(ctx context.Context, err error) error {
	if err != nil {
		s.log.Warn("app.receptionist: the language model failed; the call goes to the operator", "call", s.call.ID(), "err", err)
	}
	s.say(ctx, s.r.ToOperator)
	return &module.Goto{Context: s.r.Context, Exten: s.r.Operator}
}

// say says a text to the end. An error stays in the log: the call
// continues without the text.
func (s *session) say(ctx context.Context, text string) {
	src, err := prompt.SpeakOrBeep(ctx, s.speaker, text, s.log)
	if err == nil {
		err = s.p.Play(ctx, src, 0)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("app.receptionist: say", "call", s.call.ID(), "err", err)
	}
}

// ask says a text and returns the words of the answer, or the key that
// the caller pressed.
func (s *session) ask(ctx context.Context, text string) (string, byte, error) {
	src, err := prompt.SpeakOrBeep(ctx, s.speaker, text, s.log)
	if err != nil {
		return "", 0, err
	}
	if k, err := prompt.PlayUntilKey(ctx, s.p, s.keys, src); err != nil || k != 0 {
		return "", k, err
	}
	max := time.Duration(s.r.Listen) * time.Second
	det := &asr.Detector{Silence: time.Duration(s.r.Silence) * time.Second, NoInput: 5 * time.Second}
	audio, key, err := prompt.Listen(ctx, s.keys, s.call.Media().Format().Codec, det, max)
	if err != nil || key != 0 || audio == nil {
		return "", key, err
	}
	words, err := s.asr.Recognize(ctx, audio, s.r.Language)
	if err != nil {
		s.log.Warn("app.receptionist: speech recognition", "call", s.call.ID(), "err", err)
		return "", 0, ctx.Err()
	}
	return words, 0, nil
}

// The actions of a decision.
const (
	actionRoute   = "route"   // send the call to a department
	actionAnswer  = "answer"  // say a set answer
	actionDone    = "done"    // the caller has no more questions
	actionUnclear = "unclear" // ask again
)

// decision is what the model selects.
type decision struct {
	Action     string `json:"action"`
	Department int    `json:"department"` // the index in Departments, for "route"
	Answer     int    `json:"answer"`     // the index in Answers, for "answer"
}

// instructions returns the instructions to the model, with the
// departments and the questions of the receptionist.
func (r *Receptionist) instructions() string {
	var b strings.Builder
	b.WriteString("You are the receptionist of a phone system. You get the words of a caller, from speech recognition. " +
		"Select one action and answer with only one JSON object, with no other text.\n" +
		`- {"action":"route","department":N}: the caller wants to talk to department N.` + "\n" +
		`- {"action":"answer","answer":N}: the caller asks question N.` + "\n" +
		`- {"action":"done"}: the caller has no more questions or says goodbye.` + "\n" +
		`- {"action":"unclear"}: none of these, or you are not sure.` + "\n")
	if len(r.Departments) > 0 {
		b.WriteString("\nDepartments:\n")
		for i, d := range r.Departments {
			fmt.Fprintf(&b, "%d. %s: %s\n", i, d.Name, d.About)
		}
	}
	if len(r.Answers) > 0 {
		b.WriteString("\nQuestions:\n")
		for i, a := range r.Answers {
			fmt.Fprintf(&b, "%d. %s\n", i, a.Question)
		}
	}
	return b.String()
}

// decide asks the model what to do with the words of the caller. An
// answer that is not valid JSON, or a number that is not in the
// configuration, is "unclear".
func (s *session) decide(ctx context.Context, words string) (decision, error) {
	out, err := s.assistant.Chat(ctx, s.system, words)
	if err != nil {
		return decision{}, err
	}
	return s.r.parse(out), nil
}

// parse reads the answer of the model. Models often put the JSON in a
// code block or add words: parse takes the first JSON object.
func (r *Receptionist) parse(out string) decision {
	unclear := decision{Action: actionUnclear}
	i, j := strings.IndexByte(out, '{'), strings.LastIndexByte(out, '}')
	if i < 0 || j < i {
		return unclear
	}
	var raw struct {
		Action     string          `json:"action"`
		Department json.RawMessage `json:"department"`
		Answer     json.RawMessage `json:"answer"`
	}
	if json.Unmarshal([]byte(out[i:j+1]), &raw) != nil {
		return unclear
	}
	d := decision{Action: raw.Action, Department: index(raw.Department), Answer: index(raw.Answer)}
	switch {
	case d.Action == actionRoute && d.Department >= 0 && d.Department < len(r.Departments),
		d.Action == actionAnswer && d.Answer >= 0 && d.Answer < len(r.Answers),
		d.Action == actionDone:
		return d
	}
	return unclear
}

// index reads a number that a model wrote as 2 or "2"; -1 if it is
// not a number.
func index(v json.RawMessage) int {
	n, err := strconv.Atoi(strings.Trim(string(v), `"`))
	if err != nil {
		return -1
	}
	return n
}
