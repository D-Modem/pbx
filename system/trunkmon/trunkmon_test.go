package trunkmon

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/system/alarm"
)

// fakeTrunks has trunk "up", which answers, and "down", which does not.
type fakeTrunks struct{}

func (fakeTrunks) TrunkNames() []string { return []string{"up", "down"} }

func (fakeTrunks) Probe(_ context.Context, name string) ([]Probe, error) {
	if name == "down" {
		return []Probe{{RTT: 5 * time.Second}}, nil
	}
	return []Probe{{RTT: 40 * time.Millisecond, Status: 200}, {RTT: 20 * time.Millisecond, Status: 404}}, nil
}

// echoLeg sends back what it gets, with a fixed quality.
type echoLeg struct {
	*moduletest.MediaCall
	mos float64
}

func (l echoLeg) MediaQuality() module.MediaQuality {
	return module.MediaQuality{Received: 99, Lost: 1, Jitter: 2 * time.Millisecond, MOS: l.mos}
}

// fakeDialer answers the number "echo" and fails other numbers.
type fakeDialer struct {
	mos    float64
	frames atomic.Int64
}

func (d *fakeDialer) Dial(ctx context.Context, target string, _ module.DialOptions) (module.Leg, error) {
	if target != "sip:echo@up" {
		return nil, &module.DialError{Cause: 1, Text: "unallocated number"}
	}
	c := moduletest.NewMediaCall()
	go func() {
		for {
			f, err := c.M.Out.ReadFrame(context.Background())
			if err != nil {
				return
			}
			d.frames.Add(1)
			c.M.In.WriteFrame(context.Background(), f)
		}
	}()
	return echoLeg{MediaCall: c, mos: d.mos}, nil
}

// TestRun checks the results, the alarms and the file.
func TestRun(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tests.json")
	b := alarm.New(0)
	d := &fakeDialer{mos: 4.4}
	cfg := Config{File: file, Trunks: []TrunkConfig{{Name: "up", Number: "echo", Seconds: 1}, {Name: "down"}, {Name: "bad", Number: "nothing"}}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	m := New(cfg, fakeTrunks{}, d, b, nil)
	rs := m.RunOnce(context.Background())
	if len(rs) != 3 {
		t.Fatalf("%d results", len(rs))
	}
	up, down, bad := rs[0], rs[1], rs[2]
	if !up.OK() || up.OptionsRTT != 20*time.Millisecond || up.OptionsStatus != 404 || !up.Answered || up.MOS != 4.4 || up.LossPct != 1 || d.frames.Load() < 40 {
		t.Errorf("up = %+v, %d frames", up, d.frames.Load())
	}
	if down.OK() || down.Error == "" {
		t.Errorf("down = %+v", down)
	}
	if bad.Answered || bad.Cause != 1 {
		t.Errorf("bad = %+v", bad)
	}
	act := b.Active()
	if len(act) != 2 || act[0].Severity != alarm.Major {
		t.Fatalf("alarms = %+v", act)
	}
	// Poor quality: a minor alarm. The results come back from the file.
	d.mos = 3.1
	cfg.Trunks = cfg.Trunks[:1]
	m = New(cfg, fakeTrunks{}, d, b, nil)
	if len(m.Results()["down"]) != 1 {
		t.Errorf("results from the file = %+v", m.Results())
	}
	m.RunOnce(context.Background())
	if a := b.Active(); len(a) != 3 || a[2].Object != "up" || a[2].Severity != alarm.Minor {
		t.Errorf("alarms = %+v", a)
	}
	if len(m.Results()["up"]) != 2 {
		t.Errorf("up has %d results", len(m.Results()["up"]))
	}
	// Results older than keep_days go.
	m.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	m.keep(nil)
	if r := m.Results(); len(r["up"]) != 0 {
		t.Errorf("old results kept: %+v", r)
	}
}

// TestAllTrunks tests all trunks with OPTIONS when none is set.
func TestAllTrunks(t *testing.T) {
	m := New(Config{File: filepath.Join(t.TempDir(), "x.json")}, fakeTrunks{}, nil, nil, nil)
	rs := m.RunOnce(context.Background())
	if len(rs) != 2 || rs[0].Called || !rs[0].OK() || rs[1].OK() {
		t.Errorf("results = %+v", rs)
	}
}

// TestValidate checks the settings.
func TestValidate(t *testing.T) {
	for _, c := range []Config{{Every: "10s"}, {KeepDays: -1}, {Trunks: []TrunkConfig{{}}}, {Trunks: []TrunkConfig{{Name: "a"}, {Name: "a"}}},
		{Trunks: []TrunkConfig{{Name: "a", MaxSetup: "x"}}}, {Trunks: []TrunkConfig{{Name: "a", MinMOS: 5}}}} {
		if c.Validate() == nil {
			t.Errorf("%+v is accepted", c)
		}
	}
	if err := (&Config{Every: "30m"}).Validate(); err != nil {
		t.Error(err)
	}
}
