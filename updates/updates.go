// Package updates looks for system updates (the packages of the
// system, D-PBX itself included) and installs them. It knows apk (the
// D-PBX distribution and Alpine Linux), apt, dnf, yum, zypper and
// pacman. A checker reads the package indexes on a schedule and keeps
// the list of the packages that have a newer version. The web GUI and the console show
// the list and can install the updates.
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config is the "updates" object of the configuration file.
type Config struct {
	// EveryHours is the time between two checks; default 24. A
	// negative value turns the automatic check off.
	EveryHours int `json:"every_hours"`
	// Auto installs the updates after each check that finds some. A
	// kernel update still needs a restart of the machine by a person.
	Auto bool `json:"auto"`
	// Manager is the package manager: apk, apt, dnf, yum, zypper or
	// pacman. Empty: the first of these that the system has.
	Manager string `json:"manager"`
	// State is the file of the last result, which the console also
	// reads; default /var/lib/dpbx/updates.json.
	State string `json:"state"`
}

// DefaultState is the default file of the last result.
const DefaultState = "/var/lib/dpbx/updates.json"

// Package is a package with a newer version.
type Package struct {
	Name      string `json:"name"`
	Installed string `json:"installed"` // empty if apk does not tell it
	Available string `json:"available"`
}

// State is the result of the last check or install.
type State struct {
	Checked  time.Time `json:"checked"`  // the end of the last check; zero: never
	Packages []Package `json:"packages"` // the updates; none if the system is current
	Err      string    `json:"error,omitempty"`
	// Running tells that an install runs now.
	Running bool `json:"running,omitempty"`
	// Output is the output of the last install.
	Output string `json:"output,omitempty"`
	// Installed is the end of the last good install.
	Installed time.Time `json:"installed"`
	// Reboot tells that the last install changed the kernel or its
	// modules: the machine must restart to use them.
	Reboot bool `json:"reboot,omitempty"`
}

// Runner runs a program and returns its output and error output.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// Exec is the Runner of the system.
func Exec(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// ErrRunning tells that an install runs already.
var ErrRunning = errors.New("updates: an install runs already")

// Checker looks for updates and installs them. Its methods are safe
// for concurrent use.
type Checker struct {
	cfg Config
	mgr Manager
	run Runner
	log *slog.Logger

	mu sync.Mutex
	st State
}

// New returns a checker with the last state from its file.
//
//   - cfg: the setting.
//   - mgr: the package manager (Detect or Lookup).
//   - run: runs the manager; nil for Exec.
//   - log: the logger; nil for the default.
func New(cfg Config, mgr Manager, run Runner, log *slog.Logger) *Checker {
	if cfg.EveryHours == 0 {
		cfg.EveryHours = 24
	}
	if cfg.State == "" {
		cfg.State = DefaultState
	}
	if run == nil {
		run = Exec
	}
	if log == nil {
		log = slog.Default()
	}
	c := &Checker{cfg: cfg, mgr: mgr, run: run, log: log}
	c.st = c.load()
	c.st.Running = false // a process that stopped during an install
	if c.st.Reboot && bootTime().After(c.st.Installed) {
		c.st.Reboot = false // the machine has restarted since
	}
	return c
}

// bootTime returns the start time of the machine from /proc/stat, or
// the zero time if it is not known.
func bootTime() time.Time {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(n, 0)
			}
		}
	}
	return time.Time{}
}

// load reads the state file. A missing or bad file is an empty state.
func (c *Checker) load() State {
	var st State
	if b, err := os.ReadFile(c.cfg.State); err == nil {
		json.Unmarshal(b, &st)
	}
	return st
}

// ReadState reads the last state from a state file, for a process
// that does not check, such as the console.
//
//   - path: the state file; empty for DefaultState.
func ReadState(path string) State {
	if path == "" {
		path = DefaultState
	}
	return (&Checker{cfg: Config{State: path}}).load()
}

// save writes the state file. The caller holds c.mu.
func (c *Checker) save() {
	b, err := json.MarshalIndent(c.st, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(c.cfg.State), 0o755); err == nil {
		tmp := c.cfg.State + ".tmp"
		if err = os.WriteFile(tmp, b, 0o644); err == nil {
			err = os.Rename(tmp, c.cfg.State)
		}
		if err == nil {
			return
		}
	}
	c.log.Warn("updates: cannot write the state", "file", c.cfg.State)
}

// State returns a copy of the current state.
func (c *Checker) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.st
	st.Packages = append([]Package(nil), c.st.Packages...)
	return st
}

// Check reads the package indexes again and makes the list of updates.
//
//   - ctx: the time limit.
func (c *Checker) Check(ctx context.Context) error {
	pkgs, err := c.list(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.st.Checked = time.Now()
	c.st.Err = ""
	if err != nil {
		c.st.Err = err.Error()
		c.save()
		return err
	}
	c.st.Packages = pkgs
	c.save()
	if len(pkgs) > 0 {
		c.log.Info("updates: updates are available", "packages", len(pkgs))
	}
	return nil
}

// list reads the package indexes again and lists the updates.
func (c *Checker) list(ctx context.Context) ([]Package, error) {
	if r := c.mgr.Refresh; r != nil {
		if out, err := c.run(ctx, r[0], r[1:]...); err != nil {
			return nil, errors.New(c.mgr.Name + ": " + firstLine(out, err))
		}
	}
	l := c.mgr.List
	out, err := c.run(ctx, l[0], l[1:]...)
	if err != nil && (c.mgr.ListOK == nil || !c.mgr.ListOK(err)) {
		return nil, errors.New(c.mgr.Name + ": " + firstLine(out, err))
	}
	return c.mgr.Parse(out), nil
}

// Manager returns the name of the package manager.
func (c *Checker) Manager() string { return c.mgr.Name }

// firstLine returns the first line of an output, or the error.
func firstLine(out string, err error) string {
	if l, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); l != "" {
		return l
	}
	return err.Error()
}

// Install installs all the updates with the package manager and then
// checks again. Only one install runs at a time.
//
//   - ctx: the time limit.
func (c *Checker) Install(ctx context.Context) error {
	c.mu.Lock()
	if c.st.Running {
		c.mu.Unlock()
		return ErrRunning
	}
	c.st.Running, c.st.Output = true, ""
	before := c.st.Packages
	c.save()
	c.mu.Unlock()

	c.log.Info("updates: install starts")
	u := c.mgr.Upgrade
	out, err := c.run(ctx, u[0], u[1:]...)
	c.mu.Lock()
	c.st.Running, c.st.Output = false, out
	if err == nil {
		c.st.Installed = time.Now()
		for _, p := range before {
			if c.mgr.Reboot.MatchString(p.Name) {
				c.st.Reboot = true
			}
		}
	} else {
		c.st.Err = c.mgr.Name + ": " + firstLine(out, err)
	}
	c.save()
	c.mu.Unlock()
	if err != nil {
		c.log.Warn("updates: install failed", "err", err)
		return errors.New(c.mgr.Name + ": " + firstLine(out, err))
	}
	c.log.Info("updates: install done")
	return c.Check(ctx)
}

// Run checks on the schedule of the setting until ctx ends. The first
// check is one minute after the start, or later if the last check is
// newer than the time between two checks. With Auto, an install
// follows each check that finds updates.
//
//   - ctx: the life of the checker.
func (c *Checker) Run(ctx context.Context) {
	if c.cfg.EveryHours < 0 {
		return
	}
	every := time.Duration(c.cfg.EveryHours) * time.Hour
	wait := time.Minute
	if last := c.State().Checked; !last.IsZero() {
		wait = max(wait, time.Until(last.Add(every)))
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err := c.Check(cctx)
		if err != nil {
			c.log.Warn("updates: check failed", "err", err)
		} else if c.cfg.Auto && len(c.State().Packages) > 0 {
			c.Install(cctx)
		}
		cancel()
		t.Reset(every)
	}
}
