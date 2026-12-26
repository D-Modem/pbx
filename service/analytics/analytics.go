// Package analytics analyzes the calls that have a transcript: the
// keyword rules, the sentiment of the two sides with one request to the
// language model, and the talk ratio, the silence and the overtalk of
// the recording. The worker writes the results to the call record and
// sends events for the alerts.
package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/system/store"
)

// DefaultPrompt is the instruction to the language model.
const DefaultPrompt = "You analyze the transcript of a phone call between a caller and an agent. " +
	"Answer with one JSON object and no other text: " +
	`{"caller": number, "agent": number, "overall": number, "topics": [string]}. ` +
	"The numbers are the sentiment from -1 (very negative) to 1 (very positive). " +
	"The topics are at most three short subjects of the call."

// Config is the "analytics" object of the configuration file.
type Config struct {
	// Rules are the keyword rules.
	Rules []Rule `json:"keywords"`
	// NoSentiment: no request to the language model. With no
	// llm_model in the "ai" object, the worker asks for no sentiment.
	NoSentiment bool `json:"no_sentiment"`
	// Prompt is the instruction to the language model; default
	// DefaultPrompt.
	Prompt string `json:"prompt"`
	// AlertBelow: a call with an overall sentiment under this value
	// (-1 to 1) sends an alert; 0 for no sentiment alert.
	AlertBelow float64 `json:"alert_below"`
	// Days: the worker does not do calls that are older; default 7.
	Days int `json:"days"`
	// Interval is the time in seconds between two looks at the
	// database; default 30.
	Interval int `json:"interval"`
}

// Sides of a keyword rule.
const (
	SideAny    = "any"    // the two sides
	SideCaller = "caller" // the caller: the left channel of the recording
	SideAgent  = "agent"  // the other side: the right channel
)

// Rule is a keyword rule: words or phrases on one side of the call.
type Rule struct {
	Name  string   `json:"name"`
	Words []string `json:"words"` // the words or phrases; case does not matter
	Side  string   `json:"side"`  // SideAny (the default), SideCaller or SideAgent
	Alert bool     `json:"alert"` // a match sends the alert event
	re    *regexp.Regexp
}

// Store is the part of the database that the worker uses.
type Store interface {
	PendingAnalyses(ctx context.Context, tenant int64, since time.Time, limit int) ([]store.PendingAnalysis, error)
	SetAnalysis(ctx context.Context, id int64, a store.Analysis) error
}

// Engine is the part of the AI pool that the worker uses.
type Engine interface {
	Chat(ctx context.Context, system, user string) (string, error)
}

// Result is the event of one analysis ("call.analytics").
type Result struct {
	ID              int64          `json:"id"` // the id of the call record
	CallID          string         `json:"call_id"`
	Caller          string         `json:"caller,omitempty"` // the src of the call record
	Queue           string         `json:"queue,omitempty"`
	Agent           string         `json:"agent,omitempty"` // the peer that answered, for example "sip:201"
	State           string         `json:"state"`
	Sentiment       *float64       `json:"sentiment,omitempty"` // -1 to 1
	CallerSentiment *float64       `json:"caller_sentiment,omitempty"`
	AgentSentiment  *float64       `json:"agent_sentiment,omitempty"`
	CallerTalk      float64        `json:"caller_talk_pct"` // the speech of the caller in percent of all speech
	Silence         int64          `json:"silence_ms"`
	LongestSilence  int64          `json:"longest_silence_ms"`
	Overtalk        int64          `json:"overtalk_ms"`
	Keywords        map[string]int `json:"keywords,omitempty"`
	Topics          []string       `json:"topics,omitempty"`
	// Alerts tell why the call sends "call.analytics_alert": the
	// names of the alert rules that matched, and "sentiment".
	Alerts []string `json:"alerts,omitempty"`
}

// Worker analyzes the calls in the background.
type Worker struct {
	cfg       Config
	st        Store
	tenant    int64
	engine    Engine // nil: no sentiment
	dir       string // the folder of the recordings
	events    func(kind string, data any)
	log       *slog.Logger
	now       func() time.Time
	sentiment bool
}

// New checks the configuration and makes a worker.
//
//   - st, tenant: the database and the tenant of the call records.
//   - pool: the AI servers; nil for no sentiment.
//   - dir: the folder of the recordings. The worker reads only files
//     in it.
//   - events: gets the events; nil for none.
func New(cfg Config, st Store, tenant int64, pool *ai.Pool, dir string, events func(string, any), log *slog.Logger) (*Worker, error) {
	var e Engine
	if pool != nil && pool.Config().LLMModel != "" && !cfg.NoSentiment {
		e = pool
	} else if !cfg.NoSentiment {
		log.Info("analytics: no sentiment; set llm_model in the \"ai\" object")
	}
	return newWorker(cfg, st, tenant, e, dir, events, log)
}

// newWorker checks the rules and sets the defaults.
func newWorker(cfg Config, st Store, tenant int64, e Engine, dir string, events func(string, any), log *slog.Logger) (*Worker, error) {
	if cfg.AlertBelow < -1 || cfg.AlertBelow > 1 {
		return nil, errors.New("analytics: alert_below must be from -1 to 1")
	}
	rules := make([]Rule, len(cfg.Rules))
	for i, r := range cfg.Rules {
		if err := r.compile(); err != nil {
			return nil, err
		}
		rules[i] = r
	}
	cfg.Rules = rules
	if cfg.Prompt == "" {
		cfg.Prompt = DefaultPrompt
	}
	if cfg.Days <= 0 {
		cfg.Days = 7
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 30
	}
	return &Worker{cfg: cfg, st: st, tenant: tenant, engine: e, sentiment: e != nil, dir: dir, events: events, log: log, now: time.Now}, nil
}

// compile checks a rule and makes its pattern: each word or phrase
// as whole words, with any spaces between the words of a phrase.
func (r *Rule) compile() error {
	if r.Name == "" || len(r.Words) == 0 {
		return errors.New("analytics: a keyword rule needs a name and words")
	}
	switch r.Side {
	case "":
		r.Side = SideAny
	case SideAny, SideCaller, SideAgent:
	default:
		return fmt.Errorf("analytics: rule %q: side %q is not any, caller or agent", r.Name, r.Side)
	}
	parts := make([]string, 0, len(r.Words))
	for _, w := range r.Words {
		f := strings.Fields(strings.ToLower(w))
		if len(f) == 0 {
			return fmt.Errorf("analytics: rule %q has an empty word", r.Name)
		}
		for i := range f {
			f[i] = regexp.QuoteMeta(f[i])
		}
		parts = append(parts, strings.Join(f, `\s+`))
	}
	r.re = regexp.MustCompile(`\b(?:` + strings.Join(parts, "|") + `)\b`)
	return nil
}

// batch is the most records of one look at the database.
const batch = 20

// Run analyzes the calls until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(time.Duration(w.cfg.Interval) * time.Second)
	defer t.Stop()
	for {
		for w.Once(ctx) == batch && ctx.Err() == nil {
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once analyzes the calls that wait, at most one batch, and returns the
// number that it did. When no AI server is up, it stops, and the next
// look tries again.
func (w *Worker) Once(ctx context.Context) int {
	recs, err := w.st.PendingAnalyses(ctx, w.tenant, w.now().AddDate(0, 0, -w.cfg.Days), batch)
	if err != nil {
		w.log.Error("analytics: read the call records", "err", err)
		return 0
	}
	for i, r := range recs {
		a, res, err := w.analyze(ctx, r)
		if errors.Is(err, ai.ErrNoServer) || ctx.Err() != nil {
			w.log.Warn("analytics: no AI server; the next look tries again", "err", err)
			return i
		}
		if err := w.st.SetAnalysis(ctx, r.ID, a); err != nil {
			w.log.Error("analytics: write the analysis", "id", r.ID, "err", err)
			return i
		}
		if w.events != nil {
			w.events("call.analytics", res)
			if len(res.Alerts) > 0 {
				w.events("call.analytics_alert", res)
			}
		}
	}
	return len(recs)
}

// analyze makes the analysis of one call. A failure of the recording or
// of the language model leaves those parts out; only ai.ErrNoServer
// stops the analysis, so that the next look tries again.
func (w *Worker) analyze(ctx context.Context, r store.PendingAnalysis) (store.Analysis, Result, error) {
	a := store.Analysis{State: "done"}
	res := Result{ID: r.ID, CallID: r.CallID, Caller: r.Src, Queue: r.Queue, Agent: r.Peer, State: "done"}
	lines := parseTranscript(r.Transcript, r.Src)
	if len(lines) == 0 {
		a.State, res.State = "skipped", "skipped"
		return a, res, nil
	}
	a.Keywords = w.match(lines)
	res.Keywords = a.Keywords
	for _, rule := range w.cfg.Rules {
		if rule.Alert && a.Keywords[rule.Name] > 0 {
			res.Alerts = append(res.Alerts, rule.Name)
		}
	}
	if s, err := w.speech(r.Recording); err != nil {
		w.log.Warn("analytics: no speech times", "id", r.ID, "err", err)
	} else {
		a.TalkCaller, a.TalkAgent, a.Silence, a.LongestSilence, a.Overtalk = &s.caller, &s.agent, &s.silence, &s.longest, &s.overtalk
		res.CallerTalk, res.Silence, res.LongestSilence, res.Overtalk = s.callerPct(), s.silence, s.longest, s.overtalk
	}
	if w.sentiment {
		sm, err := w.ask(ctx, r.Transcript)
		switch {
		case errors.Is(err, ai.ErrNoServer):
			return a, res, err
		case err != nil:
			w.log.Warn("analytics: no sentiment", "id", r.ID, "err", err)
		default:
			a.Sentiment, a.CallerSentiment, a.AgentSentiment = pct(sm.Overall), pct(sm.Caller), pct(sm.Agent)
			res.Sentiment, res.CallerSentiment, res.AgentSentiment = sm.Overall, sm.Caller, sm.Agent
			a.Topics, res.Topics = sm.Topics, sm.Topics
			if w.cfg.AlertBelow != 0 && sm.Overall != nil && *sm.Overall < w.cfg.AlertBelow {
				res.Alerts = append(res.Alerts, "sentiment")
			}
		}
	}
	return a, res, nil
}

// pct returns a sentiment from -1 to 1 as an integer from -100 to 100,
// or nil.
func pct(v *float64) *int {
	if v == nil {
		return nil
	}
	n := int(math.Round(*v * 100))
	return &n
}

// line is one part of a transcript.
type line struct {
	caller bool   // the caller said it
	text   string // in lower case
}

// linePattern reads one line of a transcript: "[01:05] 201: Hello."
var linePattern = regexp.MustCompile(`^\[\d+:\d{2}\] (.*?): (.*)$`)

// parseTranscript reads the lines of a transcript.
//
//   - caller: the name of the caller in the transcript (the src of the
//     call record).
func parseTranscript(text, caller string) []line {
	var out []line
	for l := range strings.Lines(text) {
		m := linePattern.FindStringSubmatch(strings.TrimRight(l, "\r\n"))
		if m == nil {
			continue
		}
		out = append(out, line{caller: m[1] == caller, text: strings.ToLower(m[2])})
	}
	return out
}

// match counts the matches of each keyword rule on its side.
func (w *Worker) match(lines []line) map[string]int {
	var out map[string]int
	for _, r := range w.cfg.Rules {
		n := 0
		for _, l := range lines {
			if (r.Side == SideCaller && !l.caller) || (r.Side == SideAgent && l.caller) {
				continue
			}
			n += len(r.re.FindAllStringIndex(l.text, -1))
		}
		if n > 0 {
			if out == nil {
				out = map[string]int{}
			}
			out[r.Name] = n
		}
	}
	return out
}

// sentiment is the answer of the language model.
type sentiment struct {
	Caller  *float64 `json:"caller"`
	Agent   *float64 `json:"agent"`
	Overall *float64 `json:"overall"`
	Topics  []string `json:"topics"`
}

// ask asks the language model for the sentiment and the topics, in one
// request.
func (w *Worker) ask(ctx context.Context, transcript string) (sentiment, error) {
	answer, err := w.engine.Chat(ctx, w.cfg.Prompt, transcript)
	if err != nil {
		return sentiment{}, err
	}
	return parseSentiment(answer)
}

// parseSentiment reads the JSON object in the answer of the model. A
// model can put text or a code fence around it. The values are cut to
// -1 to 1, and the topics to three.
func parseSentiment(answer string) (sentiment, error) {
	start, end := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if start < 0 || end < start {
		return sentiment{}, fmt.Errorf("analytics: no JSON in the answer %q", snippet(answer))
	}
	var s sentiment
	if err := json.Unmarshal([]byte(answer[start:end+1]), &s); err != nil {
		return sentiment{}, fmt.Errorf("analytics: the answer %q: %w", snippet(answer), err)
	}
	for _, p := range []*float64{s.Caller, s.Agent, s.Overall} {
		if p != nil {
			*p = max(-1, min(1, *p))
		}
	}
	if len(s.Topics) > 3 {
		s.Topics = s.Topics[:3]
	}
	return s, nil
}

// snippet returns the start of a text for an error.
func snippet(s string) string { return s[:min(len(s), 80)] }

// speechTimes are the speech times of a recording, in ms.
type speechTimes struct {
	caller, agent    int64 // the speech of each side
	silence, longest int64 // no speech between the first and the last speech, and the longest such gap
	overtalk         int64 // speech on the two sides
}

// callerPct returns the speech of the caller in percent of all speech.
func (s speechTimes) callerPct() float64 {
	if s.caller+s.agent == 0 {
		return 0
	}
	return float64(s.caller) * 100 / float64(s.caller+s.agent)
}

// speech reads the recording of a call and measures its speech times.
func (w *Worker) speech(path string) (speechTimes, error) {
	if path == "" {
		return speechTimes{}, errors.New("no recording")
	}
	if !transcript.Inside(w.dir, path) {
		return speechTimes{}, fmt.Errorf("the recording %q is not in the folder of the recordings", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return speechTimes{}, err
	}
	defer f.Close()
	chans, rate, err := wav.DecodeChannels(f)
	if err != nil {
		return speechTimes{}, err
	}
	if len(chans) < 2 {
		return speechTimes{}, errors.New("the recording has one channel")
	}
	return measure(chans[0], chans[1], rate), nil
}

// The frames of the speech measure.
const (
	frameMS    = 100 // the length of one frame
	quietLevel = 100 // the RMS level under which a frame has no speech: about -50 dBFS
)

// measure finds the frames with speech on each side, and adds the
// times. The silence counts only between the first and the last frame
// with speech, so that the ring and the end do not count.
//
//   - left, right: the caller and the other side.
//   - rate: the samples in one second.
func measure(left, right []int16, rate int) speechTimes {
	n := max(rate*frameMS/1000, 1)
	frames := min(len(left), len(right)) / n
	var s speechTimes
	first, last := -1, -1
	loud := make([][2]bool, frames)
	for i := range frames {
		a, b := speaks(left[i*n:(i+1)*n]), speaks(right[i*n:(i+1)*n])
		loud[i] = [2]bool{a, b}
		if a || b {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	gap := int64(0)
	for i := max(first, 0); i <= last; i++ {
		a, b := loud[i][0], loud[i][1]
		switch {
		case a && b:
			s.caller, s.agent, s.overtalk = s.caller+frameMS, s.agent+frameMS, s.overtalk+frameMS
		case a:
			s.caller += frameMS
		case b:
			s.agent += frameMS
		default:
			s.silence += frameMS
			gap += frameMS
			s.longest = max(s.longest, gap)
			continue
		}
		gap = 0
	}
	return s
}

// speaks tells if a frame has speech: its RMS level is quietLevel or
// more.
func speaks(frame []int16) bool {
	var sum int64
	for _, v := range frame {
		sum += int64(v) * int64(v)
	}
	return sum >= int64(quietLevel*quietLevel)*int64(len(frame))
}
