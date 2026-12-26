// Package worker is the app.worker module: it sends a call to a worker
// process over the media bus (docs/media-bus.md). The modem worker of
// D-Modem is the first worker: it answers modem calls with a softmodem.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/bus"
)

// info is the registry entry of the module.
var info = module.Info{ID: "app.worker", New: func() module.Module { return new(App) }}

func init() { module.Register(info) }

// Config is the configuration of app.worker.
type Config struct {
	// Socket is the path of the unix socket that workers connect to.
	Socket string `json:"socket"`
	// Fax sends each fax that a worker receives by email, as PDF; nil
	// for none. See docs/fax.md.
	Fax *FaxConfig `json:"fax"`
}

// ErrNoWorker tells that no worker is connected.
var ErrNoWorker = errors.New("app.worker: no worker for the application is connected")

// App is the worker application. It listens on the bus socket and
// keeps the connected workers.
type App struct {
	cfg Config
	log *slog.Logger
	ln  net.Listener

	mu      sync.Mutex
	workers map[*conn]struct{}
	nextID  atomic.Uint32
	wg      sync.WaitGroup
	mails   sync.WaitGroup      // the faxes that go by email
	faxOut  *faxSender          // email to fax; nil for none
	demand  *faxDemand          // fax-on-demand; nil for none
	boxes   module.MailboxEmail // the addresses of the voicemail boxes; nil for none
	speaker module.Speaker      // for fax-on-demand; nil if the host has none
	prompts module.Prompts      // recorded prompts; nil for none
}

// ModuleInfo returns the registry entry of the module.
func (*App) ModuleInfo() module.Info { return info }

// Provision reads the configuration, opens the socket and starts to
// accept workers.
func (a *App) Provision(host module.Host) error {
	a.log = slog.Default()
	a.cfg.Socket = "dpbx-bus.sock"
	if host != nil {
		a.boxes, _ = host.(module.MailboxEmail)
		a.speaker, _ = host.(module.Speaker)
		a.prompts, _ = host.(module.Prompts)
		a.log = host.Logger()
		if err := host.Decode(&a.cfg); err != nil {
			return err
		}
	}
	if a.cfg.Fax != nil {
		if err := a.cfg.Fax.validate(); err != nil {
			return fmt.Errorf("app.worker: fax: %w", err)
		}
	}

	os.Remove(a.cfg.Socket) // a socket file from an earlier run
	ln, err := net.Listen("unix", a.cfg.Socket)
	if err != nil {
		return err
	}
	a.ln, a.workers = ln, make(map[*conn]struct{})
	if a.cfg.Fax != nil && a.cfg.Fax.Demand != nil {
		if err := a.startFaxDemand(a.cfg.Fax.Demand); err != nil {
			ln.Close()
			return err
		}
	}
	if a.cfg.Fax != nil && a.cfg.Fax.Send != nil {
		sw, _ := host.(module.Switch)
		if err := a.startFaxSender(a.cfg.Fax, sw); err != nil {
			ln.Close()
			return err
		}
	}
	a.wg.Add(1)
	go a.accept()
	return nil
}

// accept takes worker connections until the listener closes.
func (a *App) accept() {
	defer a.wg.Done()
	for {
		nc, err := a.ln.Accept()
		if err != nil {
			return
		}
		c := newConn(nc, a.log)
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			if err := c.handshake(); err != nil {
				a.log.Warn("app.worker: handshake", "err", err)
				nc.Close()
				return
			}
			a.log.Info("app.worker: worker connected", "name", c.name)
			a.mu.Lock()
			a.workers[c] = struct{}{}
			a.mu.Unlock()
			err := c.serve()
			a.mu.Lock()
			delete(a.workers, c)
			a.mu.Unlock()
			a.log.Info("app.worker: worker gone", "name", c.name, "err", err)
		}()
	}
}

// pick returns the connected worker with the fewest calls that has an
// application.
//
//   - app: the application, for example "modem".
func (a *App) pick(app string) (*conn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var best *conn
	for c := range a.workers {
		if !c.takes(app) {
			continue
		}
		if best == nil || c.load() < best.load() {
			best = c
		}
	}
	if best == nil {
		return nil, ErrNoWorker
	}
	return best, nil
}

// Run answers the call in data mode and connects it to a worker until
// one side ends the call.
//
// Open also gives the worker the caller ID, the caller ID name and the
// dialled number (module.Dialled).
//
//   - call: the call.
//   - args: args[0] is what the worker does, for example "modem". The
//     other arguments go to the worker as one string, for example the
//     name of a dmodem.conf profile. "faxdemand" is the voice menu of
//     fax-on-demand (demand.go), with "callback" as an option.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New("app.worker: no worker application")
	}
	if args[0] == "faxdemand" {
		return a.faxDemandCall(ctx, call, args[1:])
	}
	c, err := a.pick(args[0])
	if err != nil {
		return errors.Join(err, call.Hangup(ctx, 34)) // no circuit available
	}
	if err := call.SetMode(media.ModeData); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	caller := call.Caller()
	open := bus.Open{
		App: args[0], Args: strings.Join(args[1:], " "),
		Caller: caller.User, CallerName: caller.Name, Dialled: module.Dialled(ctx),
	}
	if db, ok := module.As[module.DataBearer](call); ok {
		open.Bearer = db.DataProtocol() // V.110 or V.120 on an ISDN data call
	}
	stats, err := a.connect(ctx, c, call.Media(), open)
	if stats != "" {
		a.faxReceived(caller, module.Dialled(ctx), stats)
	}
	return err
}

// connect runs one call on a worker: Open, then the audio in the two
// directions until one side ends the call. It returns the fax
// Statistics event of the call, or "".
//
//   - c: the worker.
//   - ep: the audio of the call, answered already.
//   - open: the Open message; connect sets the format and the mode.
func (a *App) connect(ctx context.Context, c *conn, ep media.Endpoint, open bus.Open) (string, error) {
	id := a.nextID.Add(1)
	wc := c.open(id, ep.Format())
	defer c.release(id)
	wc.onHold = func(on bool) {
		// A V.92 modem on hold (modem-on-hold): the ATA holds the call
		// while its user takes a waiting call.
		a.log.Info("app.worker: call hold", "call", id, "app", open.App, "caller", open.Caller, "held", on)
	}
	open.Format, open.Mode = ep.Format(), media.ModeData
	if err := c.w.Write(id, &open); err != nil {
		return "", err
	}
	err := wc.run(ctx, ep, c.w)
	if n := wc.dropped.Load(); n > 0 {
		a.log.Warn("app.worker: frames dropped", "call", id, "frames", n)
	}
	if s := wc.fax.Load(); s != nil {
		return *s, err
	}
	return "", err
}

// Close stops the listener and closes the worker connections.
func (a *App) Close() error {
	if a.ln == nil {
		return nil
	}
	err := a.ln.Close()
	a.mu.Lock()
	for c := range a.workers {
		c.nc.Close()
	}
	a.mu.Unlock()
	if a.faxOut != nil {
		a.faxOut.close()
	}
	a.wg.Wait()
	a.mails.Wait() // the faxes that go by email
	os.Remove(a.cfg.Socket)
	return err
}

// Workers returns the number of connected workers.
func (a *App) Workers() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.workers)
}

// errClosed is the error of a call that the worker closed.
type errClosed struct {
	cause  uint16
	reason string
}

// Error returns the cause and the reason of the Close message.
func (e *errClosed) Error() string {
	return fmt.Sprintf("app.worker: closed by the worker: cause %d: %s", e.cause, e.reason)
}
