// Package door is the app.door module: a feature code that opens a
// door. The user dials the code, for example *551, and D-PBX opens the
// door of a door station (2N, Akuvox, DoorBird, Grandstream GDS and
// others): with an HTTP request to the relay of the station, or with a
// call to the station that sends its DTMF door code. The caller hears
// the accept tone when the door opens.
package door

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.door", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.door.
type Config struct {
	Doors map[string]Door `json:"doors"` // the doors, by name
}

// Door is one door. It has URL, or Dial and DTMF.
type Door struct {
	// URL is the HTTP address that opens the relay, for example
	// "http://10.0.5.20/api/switch/ctrl?switch=1&action=trigger" (2N).
	URL string `json:"url,omitempty"`
	// Method is "GET" (the default) or "POST".
	Method string `json:"method,omitempty"`
	// User and Password are the HTTP Basic credentials of URL; empty
	// for none.
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// Dial is the target of the door station, for example "sip:door1".
	// D-PBX calls it and sends DTMF when the station answers.
	Dial string `json:"dial,omitempty"`
	// DTMF is the door code of the station, for example "*1" or "#".
	DTMF string `json:"dtmf,omitempty"`
	// Users are the local users that can open the door. Empty: all
	// users that log in.
	Users []string `json:"users,omitempty"`
	// Timeout is the time in seconds for the request or for the answer
	// of the station; default 10.
	Timeout int `json:"timeout,omitempty"`
}

// The Q.850 causes of app.door.
const (
	causeNormal   = 16 // the door opened, or the caller hears why not
	causeRejected = 21 // the caller cannot open the door
)

// Errors of Run.
var (
	errNoDoor = errors.New("app.door: unknown door")
	errDenied = errors.New("app.door: the caller cannot open the door")
)

// opener opens one door. The two ways (HTTP and DTMF) implement it.
type opener interface {
	open(ctx context.Context) error
}

// App is the door application.
type App struct {
	sw    module.Switch
	log   *slog.Logger
	doors map[string]*door
}

// door is a Door with its opener.
type door struct {
	Door
	opener
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads and checks the configuration.
func (a *App) Provision(host module.Host) error {
	var cfg Config
	if err := host.Decode(&cfg); err != nil {
		return fmt.Errorf("app.door: %w", err)
	}
	a.log, a.doors = host.Logger(), map[string]*door{}
	a.sw, _ = host.(module.Switch)
	hc := &http.Client{}
	for name, d := range cfg.Doors {
		if d.Timeout <= 0 {
			d.Timeout = 10
		}
		timeout := time.Duration(d.Timeout) * time.Second
		var op opener
		switch {
		case d.URL != "" && d.Dial != "":
			return fmt.Errorf("app.door: door %q: set url or dial, not both", name)
		case d.URL != "":
			if !strings.HasPrefix(d.URL, "http://") && !strings.HasPrefix(d.URL, "https://") {
				return fmt.Errorf("app.door: door %q: url is not http or https", name)
			}
			if d.Method == "" {
				d.Method = http.MethodGet
			}
			if d.Method != http.MethodGet && d.Method != http.MethodPost {
				return fmt.Errorf("app.door: door %q: method %q is not GET or POST", name, d.Method)
			}
			op = httpOpener{d: d, hc: hc, timeout: timeout}
		case d.Dial != "":
			if d.DTMF == "" || strings.Trim(d.DTMF, "0123456789*#ABCD,") != "" {
				return fmt.Errorf("app.door: door %q: dial needs dtmf of keys 0-9, *, #, A-D", name)
			}
			if a.sw == nil {
				return fmt.Errorf("app.door: door %q: the host cannot make calls", name)
			}
			op = dtmfOpener{sw: a.sw, target: d.Dial, keys: d.DTMF, timeout: timeout}
		default:
			return fmt.Errorf("app.door: door %q: set url, or dial and dtmf", name)
		}
		a.doors[name] = &door{Door: d, opener: op}
	}
	return nil
}

// Run opens a door for a caller that logs in. The caller hears the
// accept tone when the door opens, and the busy tone when it does not.
//
//   - args: args[0] is the name of the door.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errNoDoor
	}
	d, ok := a.doors[args[0]]
	if !ok {
		return errors.Join(fmt.Errorf("%w %q", errNoDoor, args[0]), call.Hangup(ctx, causeRejected))
	}
	c := call.Caller()
	if !c.Authenticated || len(d.Users) > 0 && !slices.Contains(d.Users, c.User) {
		a.log.Warn("app.door: refused", "door", args[0], "user", c.User, "authenticated", c.Authenticated)
		return errors.Join(errDenied, call.Hangup(ctx, causeRejected))
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	play := tone.NewPlayer(call.Media())
	err := d.open(ctx)
	answer := tone.Accept.Source()
	if err != nil {
		a.log.Error("app.door: the door did not open", "door", args[0], "user", c.User, "err", err)
		answer = tone.Busy.Source()
	} else {
		a.log.Info("app.door: opened", "door", args[0], "user", c.User)
	}
	_ = play.Play(ctx, answer, 2*time.Second)
	return call.Hangup(ctx, causeNormal)
}

// Names returns the names of the doors, sorted.
func (a *App) Names() []string {
	return slices.Sorted(maps.Keys(a.doors))
}

// Open opens a door from outside a call, for other modules and tests.
//
//   - name: the door.
//   - by: who opens it, for the log.
func (a *App) Open(ctx context.Context, name, by string) error {
	d, ok := a.doors[name]
	if !ok {
		return fmt.Errorf("%w %q", errNoDoor, name)
	}
	err := d.open(ctx)
	a.log.Info("app.door: open", "door", name, "by", by, "err", err)
	return err
}

// httpOpener opens a door with an HTTP request to its relay.
type httpOpener struct {
	d       Door
	hc      *http.Client
	timeout time.Duration
}

// open sends the request. Any 2xx answer is a success.
func (o httpOpener) open(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, o.d.Method, o.d.URL, nil)
	if err != nil {
		return err
	}
	if o.d.User != "" {
		req.SetBasicAuth(o.d.User, o.d.Password)
	}
	res, err := o.hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("app.door: the station answered %s", res.Status)
	}
	return nil
}

// dtmfOpener opens a door with a call to the station that sends the
// door code.
type dtmfOpener struct {
	sw      module.Switch
	target  string
	keys    string
	timeout time.Duration
}

// open calls the station, sends the keys when it answers, waits a
// moment so that the station acts, and hangs up.
func (o dtmfOpener) open(ctx context.Context) error {
	rctx, cancel := context.WithTimeout(ctx, o.timeout)
	leg, err := o.sw.Dial(rctx, o.target, module.DialOptions{
		Caller:  guard.Caller{Authenticated: true, User: "door"},
		From:    "door",
		Formats: []media.Format{media.G711u20, media.G711a20},
		Mode:    media.ModeVoice,
	})
	cancel()
	if err != nil {
		return err
	}
	defer leg.Hangup(context.WithoutCancel(ctx), causeNormal)
	// Some stations miss keys right after the answer.
	t := time.NewTimer(300 * time.Millisecond)
	select {
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	case <-t.C:
	}
	if err := dtmf.Send(ctx, leg.Media(), o.keys); err != nil {
		return err
	}
	t.Reset(500 * time.Millisecond)
	select {
	case <-ctx.Done():
		t.Stop()
	case <-t.C:
	}
	return nil
}
