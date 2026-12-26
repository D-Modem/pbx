// Package deskpair logs a user in at a hot desk phone when the user logs
// in at the computer of the desk, and logs the user out again.
//
// A pair is a computer and a desk phone (app.hotdesk). Two sources tell
// who is at the computer:
//
//   - The desk agent (cmd/dpbx-desk), a small program that runs in the
//     session of the user. It sends the log-in, the lock, the unlock and
//     the log-out of the session, and a message each minute. A token of
//     the pair identifies the computer.
//   - The user portal of the web GUI: a log-in with a password, a
//     passkey or single sign-on from the address of a paired computer.
package deskpair

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultFile keeps the pairs of the web GUI.
const DefaultFile = "/var/spool/dpbx/desk-pairs.json"

// defaultAlive is the minutes with no message from an agent after which
// the log-in of the agent ends: the computer is off or lost the network.
const defaultAlive = 5

// The sources of a log-in.
const (
	SourceAgent = "agent"
	SourceWeb   = "web"
)

// The events of the desk agent.
const (
	EventLogin  = "login"  // the user logged in at the computer
	EventLogout = "logout" // the user logged out, or the agent stops
	EventLock   = "lock"   // the user locked the screen
	EventUnlock = "unlock" // the user unlocked the screen
	EventAlive  = "alive"  // the agent runs; sent each minute
)

// ErrNotFound tells that no pair has the computer, the token or the
// address.
var ErrNotFound = errors.New("deskpair: no such pair")

// Pair is a computer and the desk phone next to it.
type Pair struct {
	Computer string `json:"computer"`        // the name of the computer, for example "pc-reception"
	Desk     string `json:"desk"`            // the SIP user of the desk phone, for example "desk1"
	IP       string `json:"ip,omitempty"`    // the address of the computer, for log-ins of the user portal; empty for none
	Token    string `json:"token,omitempty"` // the SHA-256 (hex) of the token of the agent; empty for no agent
	Config   bool   `json:"-"`               // the pair is in the configuration file, so the GUI cannot change it
}

// Config is the "desk_pairs" object of the configuration.
type Config struct {
	// Pairs are the pairs of the configuration file. The web GUI adds
	// more pairs to File.
	Pairs []Pair `json:"pairs"`
	// File keeps the pairs of the web GUI; default DefaultFile.
	File string `json:"file"`
	// Lock is what a lock of the screen does: "logout" (the default)
	// logs out the desk, "keep" keeps the user at the desk.
	Lock string `json:"lock"`
	// Alive is the minutes with no message from an agent after which
	// the log-in of the agent ends; default 5.
	Alive int `json:"alive"`
}

// Validate checks the configuration and sets the defaults.
func (c *Config) Validate() error {
	if c.File == "" {
		c.File = DefaultFile
	}
	switch c.Lock {
	case "":
		c.Lock = "logout"
	case "logout", "keep":
	default:
		return fmt.Errorf("desk_pairs: lock %q is not logout or keep", c.Lock)
	}
	if c.Alive < 0 {
		return errors.New("desk_pairs: alive is less than 0")
	}
	if c.Alive == 0 {
		c.Alive = defaultAlive
	}
	for i := range c.Pairs {
		c.Pairs[i].Config = true
	}
	return checkPairs(c.Pairs)
}

// checkPairs checks each pair, and that no two pairs have the same
// computer, desk or address.
func checkPairs(pairs []Pair) error {
	seen := map[string]bool{}
	for _, p := range pairs {
		if err := p.check(); err != nil {
			return err
		}
		for _, k := range []string{"computer " + p.Computer, "desk " + p.Desk, "ip " + p.IP} {
			if k == "ip " {
				continue
			}
			if seen[k] {
				return fmt.Errorf("desk_pairs: two pairs have the %s", k)
			}
			seen[k] = true
		}
	}
	return nil
}

// check checks the fields of one pair.
func (p Pair) check() error {
	switch {
	case p.Computer == "" || p.Desk == "":
		return errors.New("desk_pairs: a pair needs a computer and a desk")
	case strings.ContainsAny(p.Computer+p.Desk, " \t\r\n/"):
		return fmt.Errorf("desk_pairs: %q: the computer and the desk cannot have spaces or /", p.Computer)
	case p.Token != "" && !isHash(p.Token):
		return fmt.Errorf("desk_pairs: %q: the token must be a SHA-256 hash in hex", p.Computer)
	}
	if p.IP != "" {
		if _, err := netip.ParseAddr(p.IP); err != nil {
			return fmt.Errorf("desk_pairs: %q: %w", p.Computer, err)
		}
	}
	return nil
}

// isHash tells if s is 64 hex digits.
func isHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

// Desks logs users in and out of hot desks: app.hotdesk, or the switch
// when no route uses app.hotdesk.
type Desks interface {
	// Login logs a user in at a desk. It replaces the user of the desk.
	Login(desk, user string) error
	// Logout logs out the user of a desk and tells if a user was there.
	Logout(desk string) bool
	// DeskUser returns the user at a desk.
	DeskUser(desk string) (string, bool)
}

// state is the log-in that a pair made.
type state struct {
	user   string    // the user that the pair logged in
	source string    // SourceAgent or SourceWeb
	seen   time.Time // the last message of the agent
}

// Status is a pair and its log-in, for the web GUI.
type Status struct {
	Pair
	User   string    // the user that the pair logged in; empty for none
	Source string    // SourceAgent or SourceWeb
	Seen   time.Time // the last message of the agent; zero for none
	Agent  bool      // the pair has an agent token
}

// Manager keeps the pairs and logs users in and out of the desks.
type Manager struct {
	cfg   Config
	desks Desks
	log   *slog.Logger
	now   func() time.Time

	mu    sync.Mutex
	gui   []Pair            // the pairs of File
	state map[string]*state // by computer
}

// New returns a manager. It reads the pairs of cfg.File.
//
//   - cfg: the configuration; Validate must have passed.
//   - desks: logs users in and out of the desks.
//   - log: the log.
func New(cfg Config, desks Desks, log *slog.Logger) (*Manager, error) {
	m := &Manager{cfg: cfg, desks: desks, log: log, now: time.Now, state: map[string]*state{}}
	b, err := os.ReadFile(cfg.File)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("desk_pairs: %w", err)
	default:
		if err := json.Unmarshal(b, &m.gui); err != nil {
			return nil, fmt.Errorf("desk_pairs: %s: %w", cfg.File, err)
		}
		if err := checkPairs(m.all()); err != nil {
			return nil, fmt.Errorf("%w (%s)", err, cfg.File)
		}
	}
	return m, nil
}

// all returns the pairs of the configuration, then the pairs of the GUI.
func (m *Manager) all() []Pair { return append(slices.Clip(m.cfg.Pairs), m.gui...) }

// Run ends the log-ins of the agents that stopped sending messages,
// until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.expire()
		}
	}
}

// expire logs out the desks of the agents with no message in Alive
// minutes.
func (m *Manager) expire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := m.now().Add(-time.Duration(m.cfg.Alive) * time.Minute)
	for _, p := range m.all() {
		if st := m.state[p.Computer]; st != nil && st.source == SourceAgent && st.seen.Before(limit) {
			m.logoutLocked(p, "no message from the agent")
		}
	}
}

// ByToken returns the pair of an agent token. It compares the hashes in
// constant time.
func (m *Manager) ByToken(token string) (Pair, bool) {
	if token == "" {
		return Pair{}, false
	}
	sum := sha256.Sum256([]byte(token))
	want := []byte(hex.EncodeToString(sum[:]))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.all() {
		if p.Token != "" && subtle.ConstantTimeCompare([]byte(p.Token), want) == 1 {
			return p, true
		}
	}
	return Pair{}, false
}

// Agent applies an event of the desk agent of a pair.
//
//   - p: the pair, from ByToken.
//   - event: one of the Event constants.
//   - user: the SIP user of the person at the computer; empty if the
//     computer user is not a user of D-PBX.
func (m *Manager) Agent(p Pair, event, user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.state[p.Computer]
	if st != nil && st.source == SourceAgent {
		st.seen = m.now()
	}
	switch event {
	case EventLogin, EventUnlock:
		return m.loginLocked(p, user, SourceAgent)
	case EventAlive:
		// After a restart of D-PBX, the first message logs in again. A
		// log-out at the phone (*45) stays until the next log-in.
		if st == nil && user != "" {
			return m.loginLocked(p, user, SourceAgent)
		}
		return nil
	case EventLock:
		if m.cfg.Lock == "keep" {
			return nil
		}
		m.logoutLocked(p, "the screen is locked")
		return nil
	case EventLogout:
		m.logoutLocked(p, "the user logged out of the computer")
		return nil
	}
	return fmt.Errorf("deskpair: event %q is not login, logout, lock, unlock or alive", event)
}

// Web applies a log-in or a log-out of the user portal from an address.
// Nothing happens if no pair has the address.
//
//   - ip: the address of the browser.
//   - user: the SIP user of the portal session.
//   - login: true for a log-in, false for a log-out.
func (m *Manager) Web(ip, user string, login bool) {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.all() {
		if a, err := netip.ParseAddr(p.IP); err != nil || a.Unmap() != addr.Unmap() {
			continue
		}
		if login {
			if err := m.loginLocked(p, user, SourceWeb); err != nil {
				m.log.Warn("desk pair: log-in", "computer", p.Computer, "err", err)
			}
		} else if st := m.state[p.Computer]; st != nil && st.user == user {
			m.logoutLocked(p, "the user logged out of the user portal")
		}
		return
	}
}

// loginLocked logs a user in at the desk of a pair. m.mu is locked.
func (m *Manager) loginLocked(p Pair, user, source string) error {
	if user == "" {
		// The computer user is not a user of D-PBX: the desk is free.
		m.logoutLocked(p, "the computer user is not a user of D-PBX")
		return nil
	}
	if cur, ok := m.desks.DeskUser(p.Desk); !ok || cur != user {
		if err := m.desks.Login(p.Desk, user); err != nil {
			return err
		}
		m.log.Info("desk pair: log-in", "computer", p.Computer, "desk", p.Desk, "user", user, "source", source)
	}
	m.state[p.Computer] = &state{user: user, source: source, seen: m.now()}
	return nil
}

// logoutLocked logs out the desk of a pair, if the user at the desk is
// the user that the pair logged in. A user that logged in at the phone
// stays. m.mu is locked.
//
//   - why: the reason, for the log.
func (m *Manager) logoutLocked(p Pair, why string) {
	st := m.state[p.Computer]
	delete(m.state, p.Computer)
	if st == nil {
		return
	}
	if cur, ok := m.desks.DeskUser(p.Desk); ok && cur == st.user && m.desks.Logout(p.Desk) {
		m.log.Info("desk pair: log-out", "computer", p.Computer, "desk", p.Desk, "user", st.user, "why", why)
	}
}

// DeskOf returns the desk where a pair logged a user in. The user
// portal controls the calls of that desk phone (service/phonectl).
//
//   - user: the user, as the pair logged it in.
func (m *Manager) DeskOf(user string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.all() {
		if st := m.state[p.Computer]; st != nil && st.user == user {
			return p.Desk, true
		}
	}
	return "", false
}

// List returns the pairs and their log-ins, sorted by computer.
func (m *Manager) List() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for _, p := range m.all() {
		s := Status{Pair: p, Agent: p.Token != ""}
		if st := m.state[p.Computer]; st != nil {
			s.User, s.Source = st.user, st.source
			if st.source == SourceAgent {
				s.Seen = st.seen
			}
		}
		s.Token = ""
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Computer, b.Computer) })
	return out
}

// Add adds a pair of the web GUI with a new agent token, and saves the
// file. It returns the token: only its hash stays.
//
//   - p: the pair; Token is ignored.
func (m *Manager) Add(p Pair) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	p.Token, p.Config = hash, false
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := checkPairs(append(m.all(), p)); err != nil {
		return "", err
	}
	m.gui = append(m.gui, p)
	if err := m.saveLocked(); err != nil {
		m.gui = m.gui[:len(m.gui)-1]
		return "", err
	}
	return token, nil
}

// NewToken gives a pair of the web GUI a new agent token, and returns
// it. The old token stops.
func (m *Manager) NewToken(computer string) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.gui, func(p Pair) bool { return p.Computer == computer })
	if i < 0 {
		return "", ErrNotFound
	}
	old := m.gui[i].Token
	m.gui[i].Token = hash
	if err := m.saveLocked(); err != nil {
		m.gui[i].Token = old
		return "", err
	}
	return token, nil
}

// Remove removes a pair of the web GUI, logs out its desk and saves the
// file.
func (m *Manager) Remove(computer string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.gui, func(p Pair) bool { return p.Computer == computer })
	if i < 0 {
		return ErrNotFound
	}
	p := m.gui[i]
	m.gui = slices.Delete(m.gui, i, i+1)
	if err := m.saveLocked(); err != nil {
		m.gui = slices.Insert(m.gui, i, p)
		return err
	}
	m.logoutLocked(p, "the pair is removed")
	return nil
}

// saveLocked writes the pairs of the GUI to the file, with mode 0600
// because it has the token hashes. m.mu is locked.
func (m *Manager) saveLocked() error {
	b, err := json.MarshalIndent(m.gui, "", " ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(m.cfg.File), 0o750)
	}
	if err == nil {
		tmp := m.cfg.File + ".new"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, m.cfg.File)
		}
	}
	if err != nil {
		return fmt.Errorf("desk_pairs: %w", err)
	}
	return nil
}

// newToken returns a random agent token and its SHA-256 in hex.
func newToken() (token, hash string, err error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:]), nil
}
