package main

import (
	"context"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"golang.org/x/term"

	"github.com/D-Modem/pbx/console"
)

// consoleConfig makes the setting of the console from the configuration
// file: the address of the web GUI, its password and the metrics.
//
//   - cfg: the configuration file.
func consoleConfig(cfg *fileConfig) console.Config {
	var c console.Config
	if bi, ok := debug.ReadBuildInfo(); ok {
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
		c.PasswordHash = w.PasswordHash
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
	size := func() (int, int) {
		w, h, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			return 80, 25
		}
		return w, h
	}
	os.Stdout.WriteString("\x1b[2J")
	return console.New(consoleConfig(cfg), console.Alpine{}).Run(ctx, os.Stdin, os.Stdout, size)
}
