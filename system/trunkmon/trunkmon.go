// Package trunkmon tests the trunks on a schedule. Each run sends
// OPTIONS to the servers of each trunk and, for a trunk with a test
// number, makes a short test call. It keeps the results for the graphs
// of the web GUI and raises an alarm when a trunk fails or its quality
// is poor.
package trunkmon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/alarm"
)

// Defaults of the configuration.
const (
	DefaultEvery   = time.Hour
	DefaultKeep    = 7 * 24 * time.Hour
	DefaultSeconds = 10
	DefaultSetup   = 5 * time.Second
	DefaultMOS     = 3.6
	DefaultFile    = "/var/lib/dpbx/trunk-tests.json"
	source         = "trunk-test" // the source of the alarms
)

// Config is the "trunk_tests" object of the configuration file.
type Config struct {
	// Every is the time between two runs, for example "1h"; default 1
	// hour, at least 1 minute.
	Every string `json:"every"`
	// KeepDays is the days of results to keep; default 7.
	KeepDays int `json:"keep_days"`
	// File keeps the results across restarts; default DefaultFile.
	File string `json:"file"`
	// Caller is the caller ID of the test calls; empty: the caller ID
	// of the trunk.
	Caller string `json:"caller"`
	// Trunks are the trunks to test. Empty: all trunks, with OPTIONS
	// only.
	Trunks []TrunkConfig `json:"trunks"`
}

// TrunkConfig is the test of one trunk.
type TrunkConfig struct {
	Name string `json:"name"`
	// Number is the number of the test call, for example an echo test
	// or a milliwatt line of the carrier. Empty: OPTIONS only.
	Number string `json:"number"`
	// Seconds is the length of the test call; default 10.
	Seconds int `json:"seconds"`
	// MaxSetup is the longest good setup time of the test call, for
	// example "5s"; default 5 s. A longer setup raises a minor alarm.
	MaxSetup string `json:"max_setup"`
	// MinMOS is the lowest good MOS of the test call; default 3.6. A
	// lower MOS raises a minor alarm.
	MinMOS float64 `json:"min_mos"`
}

// every returns the time between two runs.
func (c *Config) every() time.Duration {
	d, err := time.ParseDuration(c.Every)
	if err != nil || d <= 0 {
		return DefaultEvery
	}
	return d
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if c.Every != "" {
		if d, err := time.ParseDuration(c.Every); err != nil || d < time.Minute {
			return fmt.Errorf("trunk_tests: every %q is not a time of 1m or more", c.Every)
		}
	}
	if c.KeepDays < 0 || c.KeepDays > 366 {
		return errors.New("trunk_tests: keep_days is 0 to 366")
	}
	seen := map[string]bool{}
	for _, t := range c.Trunks {
		if t.Name == "" || seen[t.Name] {
			return fmt.Errorf("trunk_tests: trunk %q: each trunk needs a name, once", t.Name)
		}
		seen[t.Name] = true
		if t.MaxSetup != "" {
			if d, err := time.ParseDuration(t.MaxSetup); err != nil || d <= 0 {
				return fmt.Errorf("trunk_tests: trunk %s: max_setup %q is not a time", t.Name, t.MaxSetup)
			}
		}
		if t.Seconds < 0 || t.Seconds > 120 || t.MinMOS < 0 || t.MinMOS > 4.5 {
			return fmt.Errorf("trunk_tests: trunk %s: seconds is 0 to 120 and min_mos is 0 to 4.5", t.Name)
		}
	}
	return nil
}

// Result is one test of one trunk.
type Result struct {
	Trunk string    `json:"trunk"`
	Time  time.Time `json:"time"`
	// OptionsOK tells that a server answered OPTIONS. OptionsRTT is the
	// time of the fastest answer, and OptionsStatus its status code.
	OptionsOK     bool          `json:"options_ok"`
	OptionsRTT    time.Duration `json:"options_rtt_ns,omitempty"`
	OptionsStatus int           `json:"options_status,omitempty"`
	// Called tells that the test made a call.
	Called   bool          `json:"called,omitempty"`
	Answered bool          `json:"answered,omitempty"`
	Setup    time.Duration `json:"setup_ns,omitempty"` // from the INVITE to the answer
	Cause    int           `json:"cause,omitempty"`    // the Q.850 cause of a call that failed
	MOS      float64       `json:"mos,omitempty"`
	LossPct  float64       `json:"loss_pct,omitempty"`
	Jitter   time.Duration `json:"jitter_ns,omitempty"`
	Error    string        `json:"error,omitempty"`
}

// OK tells if the test passed: OPTIONS answered, and the call answered
// if there was one.
func (r Result) OK() bool { return r.OptionsOK && (!r.Called || r.Answered) }

// Probe is the answer of one server to OPTIONS.
type Probe struct {
	RTT    time.Duration
	Status int // 0: no answer
}

// Trunks gives the trunks and their probes. The SIP channel implements
// it through a small adapter in cmd/dpbx.
type Trunks interface {
	// TrunkNames returns the names of all trunks.
	TrunkNames() []string
	// Probe sends OPTIONS to each server of a trunk.
	Probe(ctx context.Context, name string) ([]Probe, error)
}

// Dialer makes the test calls, usually the switch.
type Dialer interface {
	Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error)
}

// Monitor runs the tests and keeps the results. It is safe for
// concurrent use.
type Monitor struct {
	cfg    Config
	trunks Trunks
	dial   Dialer
	board  *alarm.Board
	log    *slog.Logger
	now    func() time.Time

	mu      sync.Mutex
	results map[string][]Result // by trunk, the oldest first
	running bool
}

// New makes a monitor and loads the results of the file.
//
//   - cfg: the configuration; it must be valid.
//   - trunks: the trunks.
//   - dial: makes the test calls; nil: OPTIONS only.
//   - board: gets the alarms; nil for none.
//   - log: the log.
func New(cfg Config, trunks Trunks, dial Dialer, board *alarm.Board, log *slog.Logger) *Monitor {
	m := &Monitor{cfg: cfg, trunks: trunks, dial: dial, board: board, log: cmp.Or(log, slog.Default()), now: time.Now,
		results: map[string][]Result{}}
	if b, err := os.ReadFile(m.file()); err == nil {
		var all []Result
		if json.Unmarshal(b, &all) == nil {
			for _, r := range all {
				m.results[r.Trunk] = append(m.results[r.Trunk], r)
			}
		}
	}
	return m
}

// file returns the file of the results.
func (m *Monitor) file() string { return cmp.Or(m.cfg.File, DefaultFile) }

// Run runs the tests at each interval until ctx ends. The first run is
// one minute after the start, when the trunks have registered.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.RunOnce(ctx)
		t.Reset(m.cfg.every())
	}
}

// Running tells if a run is in progress.
func (m *Monitor) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// RunOnce tests all trunks at the same time and returns the results.
// It returns nil when a run is in progress already.
func (m *Monitor) RunOnce(ctx context.Context) []Result {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	m.running = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()
	tests := m.tests()
	out := make([]Result, len(tests))
	var wg sync.WaitGroup
	for i, tc := range tests {
		wg.Go(func() { out[i] = m.test(ctx, tc) })
	}
	wg.Wait()
	if ctx.Err() != nil {
		return out // D-PBX stops: the results are not real
	}
	m.keep(out)
	for i, r := range out {
		m.alarm(tests[i], r)
	}
	return out
}

// tests returns the trunks to test: the configured ones, or all trunks
// with OPTIONS only.
func (m *Monitor) tests() []TrunkConfig {
	if len(m.cfg.Trunks) > 0 {
		return m.cfg.Trunks
	}
	var out []TrunkConfig
	for _, n := range m.trunks.TrunkNames() {
		out = append(out, TrunkConfig{Name: n})
	}
	return out
}

// test runs the test of one trunk.
func (m *Monitor) test(ctx context.Context, tc TrunkConfig) Result {
	r := Result{Trunk: tc.Name, Time: m.now()}
	probes, err := m.trunks.Probe(ctx, tc.Name)
	if err != nil {
		r.Error = err.Error()
	}
	for _, p := range probes {
		if p.Status > 0 && (!r.OptionsOK || p.RTT < r.OptionsRTT) {
			r.OptionsOK, r.OptionsRTT, r.OptionsStatus = true, p.RTT, p.Status
		}
	}
	if err == nil && !r.OptionsOK {
		r.Error = "no server answered OPTIONS"
	}
	if tc.Number != "" && m.dial != nil {
		m.call(ctx, tc, &r)
	}
	return r
}

// call makes the test call of a trunk: it sends a quiet tone for the
// length of the test and measures the setup time and the quality of
// the audio that comes back.
func (m *Monitor) call(ctx context.Context, tc TrunkConfig, r *Result) {
	r.Called = true
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	start := m.now()
	leg, err := m.dial.Dial(dctx, "sip:"+tc.Number+"@"+tc.Name, module.DialOptions{
		Caller:  guard.Caller{Authenticated: true, User: "trunk-test"},
		From:    m.cfg.Caller,
		Formats: []media.Format{media.G711u20, media.G711a20},
		Mode:    media.ModeVoice,
	})
	cancel()
	if err != nil {
		r.Error = "test call: " + err.Error()
		if de, ok := errors.AsType[*module.DialError](err); ok {
			r.Cause = de.Cause
		}
		return
	}
	r.Answered, r.Setup = true, m.now().Sub(start)
	defer leg.Hangup(context.WithoutCancel(ctx), 16)
	talk(ctx, leg.Media(), time.Duration(cmp.Or(tc.Seconds, DefaultSeconds))*time.Second)
	if q, ok := module.As[module.MediaReporter](leg); ok {
		mq := q.MediaQuality()
		r.MOS, r.LossPct, r.Jitter = math.Round(mq.MOS*100)/100, mq.LossPercent(), mq.Jitter
	}
}

// talk sends a 1 kHz tone at -20 dBm0 and reads the audio that comes
// back, for d. An echo test needs audio to send back.
//
//   - ep: the audio of the call.
//   - d: the length.
func talk(ctx context.Context, ep media.Endpoint, d time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	go func() {
		for {
			f, err := ep.ReadFrame(ctx)
			if err != nil {
				return
			}
			f.Release()
		}
	}()
	format := ep.Format()
	n := format.Samples()
	pcm := make([]int16, n)
	tick := time.NewTicker(format.Ptime)
	defer tick.Stop()
	for i := 0; ; i++ {
		for k := range pcm {
			pcm[k] = int16(3270 * math.Sin(2*math.Pi*1000*float64(i*n+k)/float64(format.Rate)))
		}
		f := media.NewFrame(format, n)
		law := media.CodecPCMU
		if format.Codec == media.CodecPCMA {
			law = media.CodecPCMA
		}
		g711.EncodeTo(f.Payload, pcm, law)
		f.Seq, f.Timestamp = uint16(i), uint32(i*n)
		if ep.WriteFrame(ctx, f) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// keep adds results, drops the old ones and writes the file.
func (m *Monitor) keep(rs []Result) {
	keep := time.Duration(cmp.Or(m.cfg.KeepDays, 7)) * 24 * time.Hour
	cut := m.now().Add(-keep)
	m.mu.Lock()
	for _, r := range rs {
		m.results[r.Trunk] = append(m.results[r.Trunk], r)
	}
	var all []Result
	for t, list := range m.results {
		i, _ := slices.BinarySearchFunc(list, cut, func(r Result, t time.Time) int { return r.Time.Compare(t) })
		m.results[t] = list[i:]
		all = append(all, list[i:]...)
	}
	m.mu.Unlock()
	b, _ := json.Marshal(all)
	tmp := m.file() + ".tmp"
	if err := os.MkdirAll(filepath.Dir(tmp), 0o750); err == nil {
		if err = os.WriteFile(tmp, b, 0o640); err == nil {
			err = os.Rename(tmp, m.file())
		}
		if err != nil {
			m.log.Warn("trunkmon: the results are not saved", "err", err)
		}
	}
}

// alarm raises or clears the alarm of a trunk from its last result.
func (m *Monitor) alarm(tc TrunkConfig, r Result) {
	if m.board == nil {
		return
	}
	maxSetup := DefaultSetup
	if d, err := time.ParseDuration(tc.MaxSetup); err == nil {
		maxSetup = d
	}
	minMOS := cmp.Or(tc.MinMOS, DefaultMOS)
	switch {
	case !r.OptionsOK:
		m.board.Set(source, tc.Name, alarm.Major, "the servers do not answer OPTIONS: "+r.Error)
	case r.Called && !r.Answered:
		m.board.Set(source, tc.Name, alarm.Major, "the test call failed: "+r.Error)
	case r.Called && r.MOS > 0 && r.MOS < minMOS:
		m.board.Set(source, tc.Name, alarm.Minor, fmt.Sprintf("the test call has MOS %.2f, under %.2f (%.1f%% lost)", r.MOS, minMOS, r.LossPct))
	case r.Called && r.Setup > maxSetup:
		m.board.Set(source, tc.Name, alarm.Minor, fmt.Sprintf("the test call took %.1f s to answer, more than %v", r.Setup.Seconds(), maxSetup))
	default:
		m.board.Clear(source, tc.Name)
	}
}

// Results returns the results of each trunk, the oldest first, sorted
// by trunk.
func (m *Monitor) Results() map[string][]Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]Result, len(m.results))
	for t, list := range m.results {
		out[t] = slices.Clone(list)
	}
	return out
}

// Configured returns the tests, for the page.
func (m *Monitor) Configured() []TrunkConfig { return m.tests() }
