package provision

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/D-Modem/pbx/store"
)

// hostKeySetting is the device setting that keeps the SSH host key
// fingerprint of the device, from the first connection (trust on first
// use).
const hostKeySetting = "ssh.hostkey"

// SSHPusher sends the "ssh-push" files of a device as command lines over
// SSH, for Cisco IOS and other devices with a command line.
type SSHPusher struct {
	// Local is the local address for the connection, normally the
	// address of the management network; zero for any.
	Local netip.Addr
	// Timeout is the time for the whole push; default 2 minutes.
	Timeout time.Duration
	// Port is the SSH port of the devices; default 22. A device
	// setting "ssh.port" replaces it.
	Port string
}

// Push renders the "ssh-push" files of a device and sends their lines
// in configuration mode. It saves the configuration at the end. An IOS
// error message ("% Invalid input" and others) stops the push with an
// error that names the line.
//
//   - s: the server, for the profile, the store and the addresses.
//   - dev: the device. The address is the "mgmt_ip" setting, or IP.
func (p *SSHPusher) Push(ctx context.Context, s *Server, dev store.Device) error {
	lines, err := s.store.DeviceLines(ctx, dev.ID)
	if err != nil {
		return err
	}
	all, err := s.Preview(dev, lines, true)
	if err != nil {
		return err
	}
	prof := s.catalog.Profile(dev.Profile)
	var cmds []string
	for i, f := range prof.Files {
		if f.Deliver != "ssh-push" {
			continue
		}
		cmds = append(cmds, configLines(all[fileIndex(prof, i, len(lines))].Body)...)
	}
	if len(cmds) == 0 {
		return errors.New("provision: ssh-push: the profile has no ssh-push file")
	}
	host := cmpOr(dev.Settings["mgmt_ip"], dev.IP)
	if host == "" {
		return errors.New("provision: ssh-push: the device has no address")
	}
	return p.run(ctx, s, dev, net.JoinHostPort(host, cmpOr(dev.Settings["ssh.port"], cmpOr(p.Port, "22"))), cmds)
}

// fileIndex returns the index in the Preview list of the first file of
// profile file i. A file with Each "line" gives one Preview file for
// each line.
func fileIndex(p *Profile, i, lines int) int {
	n := 0
	for j := range i {
		if p.Files[j].Each == "line" {
			n += lines
		} else {
			n++
		}
	}
	return n
}

// configLines returns the command lines of a configuration file: with
// no empty lines and no "!" comment lines.
func configLines(b []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), " \t\r")
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "!") {
			out = append(out, l)
		}
	}
	return out
}

// run connects, sends the commands in configuration mode, and saves.
func (p *SSHPusher) run(ctx context.Context, s *Server, dev store.Device, addr string, cmds []string) error {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The admin password works after stage 2. Before that, in the
	// "once" mode, the device knows only the one-time password.
	passwords := []string{dev.AdminSecret}
	if dev.Settings["first_secret"] == "once" {
		passwords = append(passwords, ciscoOnce(dev.Token))
	}
	var (
		newKey string
		client *ssh.Client
		err    error
	)
	for _, pw := range passwords {
		if client, newKey, err = p.dial(ctx, dev, addr, pw); err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
			break
		}
	}
	if err != nil {
		return err
	}
	defer client.Close()

	if newKey != "" {
		// Trust on first use: keep the key of the first connection.
		if dev.Settings == nil {
			dev.Settings = map[string]string{}
		}
		dev.Settings[hostKeySetting] = newKey
		if err := s.store.UpdateDevice(ctx, dev.Tenant, dev); err != nil {
			return fmt.Errorf("provision: keep the host key: %w", err)
		}
	}

	sess, err := client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	if err := sess.RequestPty("vt100", 24, 200, ssh.TerminalModes{ssh.ECHO: 0}); err != nil {
		return err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	out := &lockedBuffer{}
	sess.Stdout, sess.Stderr = out, out
	if err := sess.Shell(); err != nil {
		return err
	}
	script := append(append([]string{"terminal length 0", "configure terminal"}, cmds...), "end", "write memory", "exit")
	for _, l := range script {
		if _, err := io.WriteString(in, l+"\n"); err != nil {
			return err
		}
	}
	waitErr := sess.Wait()
	if ctx.Err() != nil {
		return fmt.Errorf("provision: ssh-push: %w", ctx.Err())
	}
	if line := iosError(out.String()); line != "" {
		return fmt.Errorf("provision: ssh-push: the device refused a command: %s", line)
	}
	var exit *ssh.ExitMissingError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		return waitErr
	}
	return nil
}

// dial connects and logs in to a device with one password.
//
//   - dev: the device; its host key setting is checked.
//   - addr: the host and port.
//   - password: the password to try.
//
// It returns the client, and the fingerprint of the host key if the
// device had no known key (trust on first use).
func (p *SSHPusher) dial(ctx context.Context, dev store.Device, addr, password string) (*ssh.Client, string, error) {
	var newKey string
	cfg := &ssh.ClientConfig{
		User: cmpOr(dev.AdminUser, "dpbx"),
		Auth: []ssh.AuthMethod{
			ssh.Password(password),
			// IOS often asks for the password with keyboard-interactive.
			ssh.KeyboardInteractive(func(_, _ string, q []string, _ []bool) ([]string, error) {
				a := make([]string, len(q))
				for i := range a {
					a[i] = password
				}
				return a, nil
			}),
		},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			known := dev.Settings[hostKeySetting]
			if known == "" {
				newKey = fp
				return nil
			}
			if subtle.ConstantTimeCompare([]byte(fp), []byte(known)) != 1 {
				return fmt.Errorf("host key %s is not the known key %s: clear the %s setting if the device was replaced", fp, known, hostKeySetting)
			}
			return nil
		},
		Timeout: 15 * time.Second,
	}
	// Older IOS releases have only these algorithms. The connection is
	// on the management network.
	cfg.KeyExchanges = append(ssh.SupportedAlgorithms().KeyExchanges, "diffie-hellman-group14-sha1", "diffie-hellman-group1-sha1")
	cfg.Ciphers = append(ssh.SupportedAlgorithms().Ciphers, "aes128-cbc", "3des-cbc")
	cfg.HostKeyAlgorithms = append(ssh.SupportedAlgorithms().HostKeys, ssh.KeyAlgoRSA)

	d := net.Dialer{}
	if p.Local.IsValid() {
		d.LocalAddr = &net.TCPAddr{IP: p.Local.AsSlice()}
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		stop()
		conn.Close()
		return nil, "", err
	}
	// The connection closes with the client; ctx still closes it early.
	return ssh.NewClient(c, chans, reqs), newKey, nil
}

// iosError returns the first IOS error line of an output and the line
// before it (the command), or "" if there is none.
func iosError(out string) string {
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "% Invalid") || strings.HasPrefix(t, "% Incomplete") || strings.HasPrefix(t, "% Ambiguous") {
			if i > 0 {
				return strings.TrimSpace(lines[i-1]) + ": " + t
			}
			return t
		}
	}
	return ""
}

// lockedBuffer is a bytes.Buffer that two goroutines can write.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
