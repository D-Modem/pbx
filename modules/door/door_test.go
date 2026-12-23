package door

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/service/guard"
)

// station is a door station that answers a call: the test reads the
// keys that D-PBX sends.
type station struct {
	m    moduletest.Duplex
	once sync.Once
	hung chan struct{}
}

func (s *station) ID() string            { return "door1" }
func (s *station) Media() media.Endpoint { return s.m }
func (s *station) Hangup(context.Context, int) error {
	s.once.Do(func() { close(s.hung) })
	return nil
}

// channel is a "sip" channel that connects each call to the station.
type channel struct {
	st      *station
	dialled atomic.Value
}

func (*channel) ModuleInfo() module.Info { return module.Info{ID: "channel.fake"} }
func (*channel) Scheme() string          { return "sip" }
func (c *channel) Dial(_ context.Context, target string, _ module.DialOptions) (module.Leg, error) {
	c.dialled.Store(target)
	return c.st, nil
}

// load provisions app.door with cfg on a switch with the fake channel.
func load(t *testing.T, cfg Config, ch *channel) (*App, error) {
	t.Helper()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	if ch != nil {
		sw.AddChannel(ch)
	}
	raw, _ := json.Marshal(cfg)
	m, err := module.Load("app.door", sw.Host("app.door", func(v any) error { return json.Unmarshal(raw, v) }))
	if err != nil {
		return nil, err
	}
	return m.(*App), nil
}

// TestHTTP opens a door with an HTTP request, and checks the users and
// the answer of the relay.
func TestHTTP(t *testing.T) {
	var hits atomic.Int32
	fail := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "admin" || p != "2n" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		hits.Add(1)
	}))
	defer srv.Close()
	a, err := load(t, Config{Doors: map[string]Door{
		"front": {URL: srv.URL + "/api/switch/ctrl", Method: "POST", User: "admin", Password: "2n", Users: []string{"201"}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	call := moduletest.NewMediaCall()
	call.From = &guard.Caller{Authenticated: true, User: "201"}
	if err := a.Run(ctx, call, []string{"front"}); err != nil || hits.Load() != 1 || !call.Answered || call.Cause != causeNormal {
		t.Fatalf("err %v, hits %d, answered %v, cause %d", err, hits.Load(), call.Answered, call.Cause)
	}

	// A user that is not in Users, a guest and an unknown door are refused.
	for _, c := range []struct {
		from guard.Caller
		door string
	}{
		{guard.Caller{Authenticated: true, User: "202"}, "front"},
		{guard.Caller{User: "201"}, "front"},
		{guard.Caller{Authenticated: true, User: "201"}, "back"},
	} {
		call := moduletest.NewMediaCall()
		call.From = &c.from
		if err := a.Run(ctx, call, []string{c.door}); err == nil || call.Answered || call.Cause != causeRejected {
			t.Errorf("%+v %s: err %v, answered %v, cause %d", c.from, c.door, err, call.Answered, call.Cause)
		}
	}
	if hits.Load() != 1 {
		t.Errorf("hits %d after refused calls", hits.Load())
	}

	// The relay fails: the caller still gets an answer, and Open
	// returns the error.
	fail.Store(true)
	call = moduletest.NewMediaCall()
	call.From = &guard.Caller{Authenticated: true, User: "201"}
	if err := a.Run(ctx, call, []string{"front"}); err != nil || !call.Answered {
		t.Errorf("err %v, answered %v", err, call.Answered)
	}
	if err := a.Open(ctx, "front", "api"); err == nil {
		t.Error("Open: no error for a 500 answer")
	}
}

// TestDTMF opens a door with a call to the station, and reads the keys
// that the station gets.
func TestDTMF(t *testing.T) {
	st := &station{m: moduletest.Duplex{In: media.NewPipe(media.G711u20, 50), Out: media.NewPipe(media.G711u20, 100)}, hung: make(chan struct{})}
	ch := &channel{st: st}
	a, err := load(t, Config{Doors: map[string]Door{"gate": {Dial: "sip:door1", DTMF: "*1"}}}, ch)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := dtmf.NewReader(ctx, moduletest.Duplex{In: st.m.Out, Out: st.m.In})
	call := moduletest.NewMediaCall()
	if err := a.Run(ctx, call, []string{"gate"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Collect(ctx, 2, 0, time.Second, 200*time.Millisecond); got != "*1" {
		t.Errorf("the station got %q, want *1", got)
	}
	if ch.dialled.Load() != "sip:door1" {
		t.Errorf("dialled %v", ch.dialled.Load())
	}
	select {
	case <-st.hung:
	default:
		t.Error("the call to the station did not end")
	}
}

// TestConfig checks that a bad door is refused at start.
func TestConfig(t *testing.T) {
	for name, d := range map[string]Door{
		"none":   {},
		"both":   {URL: "http://x/", Dial: "sip:d", DTMF: "1"},
		"scheme": {URL: "ftp://x/"},
		"method": {URL: "http://x/", Method: "PUT"},
		"nodtmf": {Dial: "sip:d"},
		"badkey": {Dial: "sip:d", DTMF: "1x"},
	} {
		if _, err := load(t, Config{Doors: map[string]Door{name: d}}, &channel{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
