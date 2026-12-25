// Package capture records packet captures of calls: the SIP messages
// and the RTP packets that match a filter, in pcap files that
// Wireshark opens. A capture stops at its time limit, at its size
// limit, or when an operator stops it. The web GUI lists the files,
// downloads them, and plays the G.711 audio as a WAV file.
package capture

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/protocol/pcap"
	"github.com/D-Modem/pbx/protocol/siptrace"
)

// Limits of a capture.
const (
	DefaultDuration = 10 * time.Minute
	MaxDuration     = 24 * time.Hour
	DefaultBytes    = 50 << 20
	MaxBytes        = 1 << 30
	DefaultDir      = "/var/spool/dpbx/captures"
)

// ErrNotFound is the error for a capture that does not exist.
var ErrNotFound = errors.New("capture: not found")

// Filter selects the calls of a capture. A call matches if one of the
// set fields matches. An empty filter matches all calls.
type Filter struct {
	CallID string     `json:"call_id,omitempty"` // the SIP Call-ID
	User   string     `json:"user,omitempty"`    // the user part of From or To, for example an extension or a number
	Addr   netip.Addr `json:"addr,omitzero"`     // the address of the phone or the trunk
}

// String returns the filter as text for a list.
func (f Filter) String() string {
	var parts []string
	if f.CallID != "" {
		parts = append(parts, "call "+f.CallID)
	}
	if f.User != "" {
		parts = append(parts, "user "+f.User)
	}
	if f.Addr.IsValid() {
		parts = append(parts, "address "+f.Addr.String())
	}
	if len(parts) == 0 {
		return "all calls"
	}
	return strings.Join(parts, " or ")
}

// empty tells if the filter matches all calls.
func (f Filter) empty() bool { return f.CallID == "" && f.User == "" && !f.Addr.IsValid() }

// sip tells if a SIP message matches the filter.
func (f Filter) sip(m siptrace.Message) bool {
	return f.empty() || (f.CallID != "" && m.CallID == f.CallID) ||
		(f.User != "" && (m.From == f.User || m.To == f.User)) ||
		(f.Addr.IsValid() && m.Remote.Addr().Unmap() == f.Addr.Unmap())
}

// Info is the state of one capture.
type Info struct {
	ID       string    `json:"id"`
	Filter   Filter    `json:"filter"`
	Started  time.Time `json:"started"`
	Until    time.Time `json:"until"`     // the time limit
	MaxBytes int64     `json:"max_bytes"` // the size limit
	Bytes    int64     `json:"bytes"`
	Packets  int       `json:"packets"`
	Calls    int       `json:"calls"`             // the Call-IDs that matched
	Stopped  time.Time `json:"stopped,omitzero"`  // zero while the capture runs
	Reason   string    `json:"reason,omitempty"`  // why it stopped: "time", "size", "stopped" or "shutdown"
	By       string    `json:"by,omitempty"`      // the operator who started it
	Running  bool      `json:"running,omitempty"` // only in lists; not in the file
}

// capture is one running capture.
type capture struct {
	m     *Manager
	mu    sync.Mutex
	info  Info
	file  *os.File
	buf   *bufio.Writer
	w     *pcap.Writer
	calls map[string]bool // the Call-IDs that matched
	untap func()
	timer *time.Timer
}

// Manager runs the captures and keeps their files in a directory. It
// is safe for concurrent use.
type Manager struct {
	dir string
	rec *siptrace.Recorder
	now func() time.Time

	mu      sync.RWMutex
	running map[string]*capture
	count   atomic.Int32 // len(running), read for each RTP packet
}

// New makes a manager.
//
//   - dir: the directory of the files; empty for DefaultDir. New makes it.
//   - rec: the SIP trace that gives the SIP messages.
func New(dir string, rec *siptrace.Recorder) (*Manager, error) {
	dir = cmp.Or(dir, DefaultDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("capture: %w", err)
	}
	m := &Manager{dir: dir, rec: rec, now: time.Now, running: map[string]*capture{}}
	m.recover()
	return m, nil
}

// recover writes the info of each pcap file that has none: the file of
// a capture that ran when D-PBX stopped without a clean shutdown.
func (m *Manager) recover() {
	names, _ := filepath.Glob(filepath.Join(m.dir, "*.pcap"))
	for _, name := range names {
		id := strings.TrimSuffix(filepath.Base(name), ".pcap")
		st, err := os.Stat(name)
		if _, err2 := os.Stat(m.path(id, ".json")); err != nil || err2 == nil {
			continue
		}
		info := Info{ID: id, Started: st.ModTime(), Stopped: st.ModTime(), Bytes: st.Size(), Reason: "interrupted"}
		if b, err := json.MarshalIndent(info, "", "  "); err == nil {
			os.WriteFile(m.path(id, ".json"), b, 0o640)
		}
	}
}

// Start starts a capture.
//
//   - f: the calls to capture.
//   - d: the time limit; 0 for DefaultDuration.
//   - size: the size limit in bytes; 0 for DefaultBytes.
//   - by: the operator, for the list.
func (m *Manager) Start(f Filter, d time.Duration, size int64, by string) (Info, error) {
	d, size = cmp.Or(d, DefaultDuration), cmp.Or(size, DefaultBytes)
	if d < 0 || d > MaxDuration || size < 0 || size > MaxBytes {
		return Info{}, fmt.Errorf("capture: the limits are %v and %d MB", MaxDuration, MaxBytes>>20)
	}
	id := m.now().UTC().Format("20060102-150405-") + randomHex(3)
	file, err := os.OpenFile(m.path(id, ".pcap"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return Info{}, fmt.Errorf("capture: %w", err)
	}
	buf := bufio.NewWriterSize(file, 64<<10) // one write for each 64 KB, not for each packet
	w, err := pcap.NewWriter(buf)
	if err != nil {
		file.Close()
		return Info{}, err
	}
	now := m.now()
	c := &capture{m: m, file: file, buf: buf, w: w, calls: map[string]bool{},
		info: Info{ID: id, Filter: f, Started: now, Until: now.Add(d), MaxBytes: size, By: by}}
	// A capture of one call also gets the messages before the start.
	if f.CallID != "" && m.rec != nil {
		for _, msg := range m.rec.Messages(f.CallID) {
			c.sip(msg)
		}
	}
	m.mu.Lock()
	m.running[id] = c
	m.count.Store(int32(len(m.running)))
	m.mu.Unlock()
	if m.rec != nil {
		c.untap = m.rec.Tap(c.sip)
	}
	c.timer = time.AfterFunc(d, func() { m.stop(id, "time") })
	return c.snapshot(), nil
}

// randomHex returns n random bytes as hex.
func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// path returns the file of a capture.
func (m *Manager) path(id, ext string) string { return filepath.Join(m.dir, id+ext) }

// snapshot returns the info with c.mu held.
func (c *capture) snapshot() Info {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.info
	i.Calls = len(c.calls)
	return i
}

// sip writes a SIP message if it matches the filter or a call that
// matched before.
func (c *capture) sip(msg siptrace.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.calls[msg.CallID] {
		if !c.info.Filter.sip(msg) {
			return
		}
		c.calls[msg.CallID] = true
	}
	c.write(msg.Time, msg.Out, msg.Local, msg.Remote, msg.Raw)
}

// write writes one packet with c.mu held, and stops the capture at its
// size limit.
func (c *capture) write(t time.Time, out bool, local, remote netip.AddrPort, pkt []byte) {
	if c.w == nil {
		return
	}
	if err := c.w.WriteLocal(t, out, local, remote, pkt); err != nil {
		go c.m.stop(c.info.ID, "error: "+err.Error())
		c.w = nil
		return
	}
	c.info.Packets++
	c.info.Bytes += int64(len(pkt)) + 16 + 48 // the payload, the record header and the IP and UDP headers at most
	if c.info.Bytes >= c.info.MaxBytes {
		c.w = nil // no more packets; stop closes the file
		go c.m.stop(c.info.ID, "size")
	}
}

// RTP writes an RTP packet to each capture that has its call. It has
// the signature of sip.MediaTap. With no running capture, it returns
// after one atomic load.
//
//   - callID: the SIP Call-ID of the call.
//   - out: D-PBX sent the packet.
//   - local, remote: the addresses of the packet.
//   - pkt: the packet.
func (m *Manager) RTP(callID string, out bool, local, remote netip.AddrPort, pkt []byte) {
	if m.count.Load() == 0 {
		return
	}
	now := m.now()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.running {
		c.mu.Lock()
		f := c.info.Filter
		if c.calls[callID] || (f.Addr.IsValid() && remote.Addr().Unmap() == f.Addr.Unmap()) {
			c.write(now, out, local, remote, pkt)
		}
		c.mu.Unlock()
	}
}

// Stop stops a running capture.
func (m *Manager) Stop(id string) error {
	if !m.stop(id, "stopped") {
		return ErrNotFound
	}
	return nil
}

// Close stops all running captures, at the end of D-PBX.
func (m *Manager) Close() {
	m.mu.RLock()
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	for _, id := range ids {
		m.stop(id, "shutdown")
	}
}

// stop ends a capture: it closes the file and writes the info beside
// it. It returns false if the capture does not run.
func (m *Manager) stop(id, reason string) bool {
	m.mu.Lock()
	c := m.running[id]
	delete(m.running, id)
	m.count.Store(int32(len(m.running)))
	m.mu.Unlock()
	if c == nil {
		return false
	}
	if c.untap != nil {
		c.untap()
	}
	c.timer.Stop()
	c.mu.Lock()
	c.w = nil
	c.info.Stopped, c.info.Reason = m.now(), reason
	err := errors.Join(c.buf.Flush(), c.file.Close())
	if err != nil {
		c.info.Reason += "; error: " + err.Error()
	}
	c.mu.Unlock()
	info := c.snapshot()
	if b, err := json.MarshalIndent(info, "", "  "); err == nil {
		os.WriteFile(m.path(id, ".json"), b, 0o640)
	}
	return true
}

// List returns the running captures and the files, the newest first.
func (m *Manager) List() []Info {
	var list []Info
	m.mu.RLock()
	for _, c := range m.running {
		i := c.snapshot()
		i.Running = true
		list = append(list, i)
	}
	m.mu.RUnlock()
	names, _ := filepath.Glob(filepath.Join(m.dir, "*.json"))
	for _, name := range names {
		var i Info
		if b, err := os.ReadFile(name); err == nil && json.Unmarshal(b, &i) == nil && i.ID != "" {
			list = append(list, i)
		}
	}
	slices.SortFunc(list, func(a, b Info) int { return b.Started.Compare(a.Started) })
	return list
}

// Get returns the info of one capture.
func (m *Manager) Get(id string) (Info, error) {
	for _, i := range m.List() {
		if i.ID == id {
			return i, nil
		}
	}
	return Info{}, ErrNotFound
}

// Open opens the pcap file of a stopped capture. The caller closes it.
func (m *Manager) Open(id string) (*os.File, error) {
	i, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if i.Running {
		return nil, errors.New("capture: the capture runs; stop it first")
	}
	f, err := os.Open(m.path(i.ID, ".pcap"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

// Delete deletes the files of a stopped capture.
func (m *Manager) Delete(id string) error {
	i, err := m.Get(id)
	if err != nil {
		return err
	}
	if i.Running {
		return errors.New("capture: the capture runs; stop it first")
	}
	return errors.Join(os.Remove(m.path(i.ID, ".pcap")), os.Remove(m.path(i.ID, ".json")))
}
