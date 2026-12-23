package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/D-Modem/pbx/system/console"
)

// version is the version of the package, which the package build sets
// with -ldflags "-X main.version=...". Empty: the version of the Go
// module.
var version string

// consoleConfig makes the setting of the console from the configuration
// file: the address of the web GUI, its password and the metrics.
//
//   - cfg: the configuration file.
func consoleConfig(cfg *fileConfig) console.Config {
	c := console.Config{AssetTag: cfg.AssetTag, Version: version,
		Uptime: &console.UptimeRecord{Path: "/var/lib/dpbx/uptime-record"}}
	if bi, ok := debug.ReadBuildInfo(); ok && c.Version == "" {
		c.Version = bi.Main.Version
	}
	if w := cfg.Web; w != nil {
		addr := w.Addr
		if addr == "" {
			addr = "127.0.0.1:8080"
		}
		host, port, _ := net.SplitHostPort(addr)
		if w.Network != "" {
			if ip, err := cfg.Networks.Addr(w.Network); err == nil {
				host = ip.String()
			}
		}
		c.WebHost, c.WebPort, c.WebTLS = host, port, w.Secure
		c.PasswordHash, c.AdminUser = w.PasswordHash, w.User
		if c.AdminUser == "" {
			c.AdminUser = "admin"
		}
	}
	if m := cfg.Metrics; m != nil && m.Listen != "" {
		host, port, _ := net.SplitHostPort(m.Listen)
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		if m.Network != "" {
			if ip, err := cfg.Networks.Addr(m.Network); err == nil {
				host = ip.String()
			}
		}
		c.Metrics = console.Metrics{URL: "http://" + net.JoinHostPort(host, port) + "/metrics", Token: m.Token}
	}
	if cfg.Cluster != nil {
		c.Metrics.Node = cfg.Cluster.Node
	}
	return c
}

// runConsole shows the full-screen console on the terminal of standard
// input and output, usually tty1, until the terminal closes.
//
//   - path: the configuration file of D-PBX.
func runConsole(path string) error {
	cfg, err := readConfig(path)
	if err != nil {
		return err
	}
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() {
		term.Restore(fd, old)
		os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[H\x1b[?25h")
	}()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// Ctrl+C in the shell must not stop the console. A caught signal,
	// not an ignored one, goes back to the default in the shell.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	size := func() (int, int) {
		w, h, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			return 80, 25
		}
		return w, h
	}
	os.Stdout.WriteString("\x1b[2J")
	cc := consoleConfig(cfg)
	if login := ldapLogin(cfg, slog.New(slog.DiscardHandler)); login != nil {
		cc.Login = func(user, password string) bool {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return login(ctx, user, password)
		}
	}
	cc.Directory = directorySetting{path: path}
	cc.SaveAssetTag = func(tag string) error { return saveAssetTag(path, tag) }
	if u := newUpdater(cfg, slog.New(slog.DiscardHandler)); u != nil {
		cc.Updates = u // the state file is the one of D-PBX
	}
	cc.SetupCode = func() string {
		b, _ := os.ReadFile(setupCodeFile)
		return strings.TrimSpace(string(b))
	}
	cc.Shell = func() error {
		term.Restore(fd, old)
		defer term.MakeRaw(fd)
		os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[H\x1b[?25hD-PBX shell. Type exit to come back to the console.\n\n")
		return shell().Run()
	}
	return console.New(cc, console.Alpine{}, &console.Proc{}).Run(ctx, os.Stdin, os.Stdout, size)
}

// runMOTD writes the message of the day on standard output. It shows
// what it can: with no readable configuration file, only the machine.
//
//   - path: the configuration file of D-PBX, or "".
func runMOTD(path string) {
	cfg := &fileConfig{}
	if path != "" {
		if c, err := readConfig(path); err == nil {
			cfg = c
		}
	}
	cc := consoleConfig(cfg)
	if u := newUpdater(cfg, slog.New(slog.DiscardHandler)); u != nil {
		cc.Updates = u
	}
	cc.SetupCode = func() string {
		b, _ := os.ReadFile(setupCodeFile)
		return strings.TrimSpace(string(b))
	}
	width := 80
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		width = w
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	console.New(cc, console.Alpine{}, &console.Proc{}).MOTD(ctx, os.Stdout, console.TermDepth(os.Getenv), width)
}

// shell returns the log-in shell of the console: bash if it is
// installed, else sh. It uses the terminal of the console.
func shell() *exec.Cmd {
	path, err := exec.LookPath("bash")
	if err != nil {
		path = "/bin/sh"
	}
	c := exec.Command(path, "-l")
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	c.Env = append(os.Environ(), "TERM=linux")
	if t := os.Getenv("TERM"); t != "" {
		c.Env[len(c.Env)-1] = "TERM=" + t
	}
	return c
}
