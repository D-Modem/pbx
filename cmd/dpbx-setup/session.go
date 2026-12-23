package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/D-Modem/pbx/system/installer"
)

// newSession makes the wizard and its session: from a cloud-init file
// (-autoinstall, or one that FindAutoinstall finds), else with the
// defaults. It runs the early commands of the file first.
//
//   - o: the options.
//   - live: the CD.
func newSession(ctx context.Context, o options, live installer.Live) (*installer.Session, error) {
	env := &installer.LiveEnv{Live: live, Work: o.work, Assets: "/usr/share/dpbx-setup",
		Password: func() string { return sshPassword(o.sshHelp) }}
	env.NewEngine = func(p *installer.Plan) *installer.Engine { return newEngine(o, p, nil) }
	base := installer.NewPlan(live.Boot, live.Channel)
	p, auto, ask := base, false, false
	var ai *installer.Autoinstall
	if o.auto != "" {
		b, err := os.ReadFile(o.auto)
		if err != nil {
			return nil, err
		}
		ai = &installer.Autoinstall{Data: b, From: o.auto}
	} else {
		cmdline, _ := os.ReadFile("/proc/cmdline")
		var err error
		if ai, err = installer.FindAutoinstall(ctx, installer.Exec{}, cmdline, o.work); err != nil {
			fmt.Fprintln(os.Stderr, "dpbx-setup: autoinstall:", err)
		}
	}
	if ai != nil {
		ap, dm, err := installer.ParseCloudConfig(ai.Data, base)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ai.From, err)
		}
		ap.Disk, _ = dm.Resolve(env.Disks())
		p, auto, ask = ap, true, ai.Ask
		for _, c := range p.Early {
			// The early commands run before the wizard, on the CD.
			if out, err := exec.CommandContext(ctx, "/bin/sh", "-c", c).CombinedOutput(); err != nil {
				return nil, fmt.Errorf("early command %q: %v: %s", c, err, out)
			}
		}
	}
	w := installer.NewWizard(p, live, env, auto, ask)
	w.LogFile = "/var/log/dpbx-setup-install.log"
	s := installer.NewSession(w)
	s.Do(func(w *installer.Wizard) { w.Begin() })
	return s, nil
}

// serve runs the shared wizard on the socket until ctx ends.
//
//   - o: the options.
//   - live: the CD.
func serve(ctx context.Context, o options, live installer.Live) error {
	s, err := newSession(ctx, o, live)
	if err != nil {
		return err
	}
	os.Remove(o.socket)
	l, err := net.Listen("unix", o.socket)
	if err != nil {
		return err
	}
	// The group of the installer user can connect (mode 0660 and the
	// group of the folder).
	os.Chmod(o.socket, 0o660)
	if st, err := os.Stat(filepath.Dir(o.socket)); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			os.Chown(o.socket, 0, int(sys.Gid))
		}
	}
	go func() { <-ctx.Done(); l.Close() }()
	err = s.Serve(l)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// local runs the wizard in this process, shows it on this terminal,
// and serves the socket for SSH too.
//
//   - o: the options.
//   - live: the CD.
func local(ctx context.Context, o options, live installer.Live) error {
	s, err := newSession(ctx, o, live)
	if err != nil {
		return err
	}
	if l, err := net.Listen("unix", o.socket); err == nil {
		os.Chmod(o.socket, 0o660)
		go s.Serve(l)
		defer os.Remove(o.socket)
	}
	a, b := net.Pipe()
	go s.Handle(a)
	return terminal(ctx, b)
}

// attach shows the shared wizard of the socket on this terminal. It
// waits up to 30 seconds for the socket, because the service can start
// after the terminal.
//
//   - sock: the socket.
func attach(ctx context.Context, sock string) error {
	var conn net.Conn
	var err error
	for range 30 {
		if conn, err = net.Dial("unix", sock); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		return fmt.Errorf("the setup wizard does not run: %w", err)
	}
	return terminal(ctx, conn)
}

// terminal connects this terminal (raw mode) to the session: the keys
// go to it and its screens come back. A shell frame runs a shell here.
//
//   - conn: the connection to the session.
func terminal(ctx context.Context, conn net.Conn) error {
	defer conn.Close()
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() {
		term.Restore(fd, old)
		os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[H\x1b[?25h")
	}()
	size := func() {
		w, h, err := term.GetSize(int(os.Stdout.Fd()))
		if err != nil {
			w, h = 80, 24
		}
		installer.WriteFrame(conn, 's', installer.SizeFrame(w, h))
	}
	size()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go func() {
		for range winch {
			size()
		}
	}()
	// The keyboard reader reads only after the session answered the
	// last key, so that it does not take the keys of a shell.
	want := make(chan struct{}, 1)
	keys := make(chan []byte)
	go func() {
		b := make([]byte, 256)
		for range want {
			n, err := os.Stdin.Read(b)
			if err != nil {
				conn.Close()
				return
			}
			keys <- slices.Clone(b[:n])
		}
	}()
	want <- struct{}{}
	type frame struct {
		typ  byte
		data []byte
		err  error
	}
	frames := make(chan frame)
	go func() {
		r := bufio.NewReader(conn)
		for {
			typ, data, err := installer.ReadFrame(r)
			frames <- frame{typ, data, err}
			if err != nil {
				return
			}
		}
	}()
	waiting := false // a key went to the session; no answer yet
	for {
		select {
		case <-ctx.Done():
			return nil
		case k := <-keys:
			if installer.WriteFrame(conn, 'k', k) != nil {
				return nil
			}
			waiting = true
		case f := <-frames:
			if f.err != nil {
				if errors.Is(f.err, io.EOF) || ctx.Err() != nil {
					return nil
				}
				return f.err
			}
			switch f.typ {
			case 'o':
				os.Stdout.Write(f.data)
			case 'x':
				term.Restore(fd, old)
				runShell()
				term.MakeRaw(fd)
				installer.WriteFrame(conn, 'r', nil)
			}
			if waiting {
				waiting = false
				want <- struct{}{}
			}
		}
	}
}

// runShell runs a login shell on this terminal: as root on the console,
// or with doas for the installer user over SSH.
func runShell() {
	os.Stdout.WriteString("\x1b[0m\x1b[2J\x1b[H\x1b[?25hType exit to return to the installer.\r\n")
	cmd := exec.Command("/bin/sh", "-l")
	if os.Geteuid() != 0 {
		cmd = exec.Command("doas", "/bin/sh", "-l")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Run()
}

// sshPassword returns the password of the installer user. The image
// sets it at boot (dpbx-setup -set-ssh-password) and writes it to a file
// that only root can read.
//
//   - path: the file.
func sshPassword(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "(not set)"
	}
	return strings.TrimSpace(string(b))
}

// newPassword returns a random password of 16 letters and digits, with
// no characters that look the same (0 O 1 l I).
func newPassword() string {
	const set = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 16)
	rand.Read(b)
	for i := range b {
		b[i] = set[int(b[i])%len(set)]
	}
	return string(b)
}

// setSSHPassword gives the installer user a new random password and
// writes it to the file of the SSH help, mode 0600.
//
//   - path: the file.
func setSSHPassword(path string) error {
	pw := newPassword()
	hash, err := installer.HashPassword(pw)
	if err != nil {
		return err
	}
	cmd := exec.Command("chpasswd", "-e")
	cmd.Stdin = strings.NewReader("installer:" + hash + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("chpasswd: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(pw+"\n"), 0o600)
}
