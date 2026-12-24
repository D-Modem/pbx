// Package cluster joins two or more D-PBX servers. The nodes send
// heartbeats to each other, choose one active node, and copy the
// shared state (for example the SIP registrations) to all nodes. When
// the active node stops, a standby node becomes active in a few
// seconds. A command on each change of role can move a floating IP
// address to the active node.
package cluster

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"
)

// Config is the "cluster" object of the configuration file.
type Config struct {
	// Node is the name of this server. It is different on each node.
	Node string `json:"node"`
	// Listen is the TCP address for the links from the peers; default
	// ":7480".
	Listen string `json:"listen"`
	// Network puts Listen on a named network of "networks".
	Network string `json:"network"`
	// Peers are the other nodes.
	Peers []Peer `json:"peers"`
	// Key is the shared secret of the cluster, 16 characters or more.
	// It is the same on all nodes.
	Key string `json:"key"`
	// Priority chooses the active node: the live node with the highest
	// priority. Two nodes with the same priority sort by name.
	Priority int `json:"priority"`
	// Preempt lets a node with a higher priority take the active role
	// from a live active node. Without it, the active node keeps its
	// role until it stops, so its calls continue.
	Preempt bool `json:"preempt"`
	// Interval is the seconds between two heartbeats; default 1.
	Interval float64 `json:"interval"`
	// Dead is the seconds without a heartbeat after which a peer is
	// dead; default 3 times Interval.
	Dead float64 `json:"dead"`
	// OnActive is the command and its arguments that run when this
	// node becomes active, for example to add the floating address.
	OnActive []string `json:"on_active"`
	// OnStandby is the command and its arguments that run when this
	// node becomes standby.
	OnStandby []string `json:"on_standby"`
	// Role is "" for a usual node, or RoleBranch for a node at a branch
	// office. A branch node never takes part in the choice of the
	// active node. It is "active" only for the phones of its site, and
	// only when the head office does not answer (docs/cluster.md).
	Role string `json:"role"`
	// Site is the site of a branch node, a name of the "sites" object.
	Site string `json:"site"`
	// Survive is the seconds without a heartbeat from the head office
	// after which a branch node serves its site; default 30.
	Survive float64 `json:"survive"`
	// Check are the SIP addresses of the head office, host:port. A
	// branch node serves its site only when none of them answers a SIP
	// OPTIONS request, so that only a cut cluster link does not start
	// it. Empty: no check.
	Check []string `json:"check"`
}

// RoleBranch is the Role of a node at a branch office.
const RoleBranch = "branch"

// Peer is another node of the cluster.
type Peer struct {
	Name string `json:"name"` // the Node of the peer
	Addr string `json:"addr"` // the Listen address of the peer, host:port
	// Site marks the peer as a branch node of that site. The node then
	// sends to the peer only the entries of the site (SetFilter).
	Site string `json:"site"`
}

// DefaultListen is the address of the links when Listen is empty.
const DefaultListen = ":7480"

// Defaults sets the default values and checks the configuration.
func (c *Config) Defaults() error {
	if c.Node == "" {
		return errors.New(`cluster: "node" is empty`)
	}
	if len(c.Key) < 16 {
		return errors.New(`cluster: "key" must have 16 characters or more`)
	}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.Interval <= 0 {
		c.Interval = 1
	}
	if c.Dead <= 0 {
		c.Dead = 3 * c.Interval
	}
	if c.Dead <= c.Interval {
		return errors.New(`cluster: "dead" must be longer than "interval"`)
	}
	switch c.Role {
	case "":
	case RoleBranch:
		if c.Site == "" {
			return errors.New(`cluster: a branch node needs a "site"`)
		}
		if c.Survive <= 0 {
			c.Survive = 30
		}
		if c.Survive < c.Dead {
			return errors.New(`cluster: "survive" must be at least "dead"`)
		}
	default:
		return fmt.Errorf("cluster: unknown role %q", c.Role)
	}
	seen := map[string]bool{c.Node: true}
	for _, p := range c.Peers {
		if p.Name == "" || p.Addr == "" {
			return errors.New("cluster: a peer needs a name and an addr")
		}
		if seen[p.Name] {
			return fmt.Errorf("cluster: the name %q is used twice", p.Name)
		}
		seen[p.Name] = true
	}
	return nil
}

// seconds converts seconds of the configuration to a duration.
func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// Member is the state of one node, for the status pages.
type Member struct {
	Name     string
	Self     bool      // this node
	Up       bool      // this node, or a peer that sent a heartbeat in time
	Active   bool      // the node has the active role
	Priority int       // the priority that the node sent
	LastSeen time.Time // the last heartbeat of a peer
}

// message is the payload of one frame.
type message struct {
	Node     string  `json:"node"`
	Priority int     `json:"priority"`
	Active   bool    `json:"active"`
	Branch   bool    `json:"branch,omitempty"` // the sender is a branch node
	Entries  []Entry `json:"entries,omitempty"`
}

// maxEntries is the most entries in one message. A larger snapshot
// goes in more than one message.
const maxEntries = 1000

// maxPending is the most changes that wait for one peer. With more,
// the peer gets a new snapshot.
const maxPending = 10 * maxEntries

// peer is the state of one peer.
type peer struct {
	Peer
	lastSeen time.Time
	priority int
	active   bool
	branch   bool          // the peer is a branch node: Site, or it says so
	heard    bool          // a message came since the start
	pending  []Entry       // the changes to send
	resync   bool          // send a full snapshot, not pending
	wake     chan struct{} // the sender sends now
}

// Node is this server in the cluster.
type Node struct {
	cfg      Config
	key      []byte
	log      *slog.Logger
	ln       net.Listener
	interval time.Duration
	dead     time.Duration
	now      func() time.Time

	mu       sync.Mutex
	peers    map[string]*peer
	state    table
	active   bool
	decided  bool // the first choice of the role was made
	start    time.Time
	handlers map[string]func(Entry)
	roles    []func(active bool)
	filter   func(site string, e Entry) bool // the entries for a branch peer; nil sends all
	probe    func(ctx context.Context) bool  // a branch node: the head office answers
}

// Listen checks the configuration and opens the socket of the links.
// Run then serves the cluster.
//
//   - cfg: the configuration.
//   - log: the logger.
func Listen(cfg Config, log *slog.Logger) (*Node, error) {
	if err := cfg.Defaults(); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("cluster: %w", err)
	}
	n := &Node{
		cfg: cfg, key: []byte(cfg.Key), log: log, ln: ln,
		interval: seconds(cfg.Interval), dead: seconds(cfg.Dead), now: time.Now,
		peers: map[string]*peer{}, state: table{}, handlers: map[string]func(Entry){},
	}
	for _, p := range cfg.Peers {
		n.peers[p.Name] = &peer{Peer: p, branch: p.Site != "", wake: make(chan struct{}, 1)}
	}
	return n, nil
}

// Addr returns the address of the socket of the links.
func (n *Node) Addr() net.Addr { return n.ln.Addr() }

// Name returns the name of this node.
func (n *Node) Name() string { return n.cfg.Node }

// Subscribe sets the function that gets the changes of one kind from
// the peers. The function runs on the goroutine of a link, so it must
// not block. Call Subscribe before Run.
//
//   - kind: the kind of the entries.
//   - fn: the function.
func (n *Node) Subscribe(kind string, fn func(Entry)) {
	n.mu.Lock()
	n.handlers[kind] = fn
	n.mu.Unlock()
}

// OnRole adds a function that runs on each change of role, and once
// at the first choice of the role. Call OnRole before Run.
//
//   - fn: the function; active is true for the active role.
func (n *Node) OnRole(fn func(active bool)) {
	n.mu.Lock()
	n.roles = append(n.roles, fn)
	n.mu.Unlock()
}

// SetFilter sets the function that chooses the entries for a branch
// peer (Peer.Site). Without it, a branch peer gets all entries. Call
// SetFilter before Run.
//
//   - fn: true sends the entry to the branch node of site.
func (n *Node) SetFilter(fn func(site string, e Entry) bool) {
	n.mu.Lock()
	n.filter = fn
	n.mu.Unlock()
}

// SetProbe sets the check of a branch node that the head office is
// down: fn returns true if the head office answers. The branch node
// serves its site only if fn returns false. Call SetProbe before Run.
func (n *Node) SetProbe(fn func(ctx context.Context) bool) {
	n.mu.Lock()
	n.probe = fn
	n.mu.Unlock()
}

// Branch tells if this node is a branch node.
func (n *Node) Branch() bool { return n.cfg.Role == RoleBranch }

// Active tells if this node has the active role.
func (n *Node) Active() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.active
}

// Set adds, replaces or removes (nil Value) an entry of the shared
// state, and sends it to the peers. Set fills in At when it is zero.
//
//   - e: the entry.
func (n *Node) Set(e Entry) {
	now := n.now()
	if e.At.IsZero() {
		e.At = now
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.state.apply(e, now) {
		return
	}
	for _, p := range n.peers {
		switch {
		case p.resync:
		case len(p.pending) >= maxPending:
			p.pending, p.resync = nil, true
		default:
			p.pending = append(p.pending, e)
		}
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

// Entries returns the entries of one kind that did not expire, removed
// entries included.
func (n *Node) Entries(kind string) []Entry {
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []Entry
	for k, e := range n.state {
		if k.kind == kind && e.Expires.After(now) {
			out = append(out, e)
		}
	}
	return out
}

// Members returns this node and its peers, this node first and the
// peers by name.
func (n *Node) Members() []Member {
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	out := []Member{{Name: n.cfg.Node, Self: true, Up: true, Active: n.active, Priority: n.cfg.Priority}}
	for _, p := range n.peers {
		up := n.alive(p, now)
		out = append(out, Member{Name: p.Name, Up: up, Active: up && p.active, Priority: p.priority, LastSeen: p.lastSeen})
	}
	slices.SortFunc(out[1:], func(a, b Member) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// alive tells if a peer sent a heartbeat in time. The caller holds
// n.mu.
func (n *Node) alive(p *peer, now time.Time) bool {
	return p.heard && now.Sub(p.lastSeen) < n.dead
}

// Run serves the cluster until ctx ends: it accepts the links of the
// peers, sends the heartbeats and the changes to each peer, and
// chooses the role of this node at each heartbeat.
func (n *Node) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	conns := newConnSet()
	wg.Go(func() { n.accept(ctx, conns) })
	for _, p := range n.peers {
		wg.Go(func() { n.send(ctx, p) })
	}
	n.mu.Lock()
	n.start = n.now()
	n.mu.Unlock()
	t := time.NewTicker(n.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			n.ln.Close()
			conns.closeAll()
			wg.Wait()
			return nil
		case <-t.C:
			n.elect()
		}
	}
}

// candidate is one node in the choice of the active node.
type candidate struct {
	name     string
	priority int
	active   bool
}

// better tells if a is a better active node than b: a higher
// priority, or the same priority and a lower name.
func better(a, b candidate) bool {
	if a.priority != b.priority {
		return a.priority > b.priority
	}
	return a.name < b.name
}

// choose tells if self must be active.
//
//   - self: this node.
//   - alive: the peers that are alive.
//   - preempt: a better node takes the role from a live active node.
func choose(self candidate, alive []candidate, preempt bool) bool {
	var claim *candidate // the best peer that says it is active
	for i, c := range alive {
		if c.active && (claim == nil || better(c, *claim)) {
			claim = &alive[i]
		}
	}
	if self.active {
		// Of two active nodes, the better one stays active.
		return claim == nil || better(self, *claim)
	}
	if claim != nil && !preempt {
		return false
	}
	for _, c := range alive {
		if better(c, self) {
			return false
		}
	}
	return true
}

// elect chooses the role of this node and runs the role functions on
// a change. The first choice waits until all peers sent a heartbeat,
// or until the dead time passed, so that a node that starts does not
// take the role from a live active node.
func (n *Node) elect() {
	if n.Branch() {
		n.survive()
		return
	}
	now := n.now()
	n.mu.Lock()
	self := candidate{n.cfg.Node, n.cfg.Priority, n.active}
	var alive []candidate
	all := true
	for _, p := range n.peers {
		if p.branch {
			continue // a branch node is never the active node
		}
		if n.alive(p, now) {
			alive = append(alive, candidate{p.Name, p.priority, p.active})
		} else {
			all = false
		}
	}
	n.state.prune(now)
	if !n.decided && !all && now.Sub(n.start) < n.dead {
		n.mu.Unlock()
		return
	}
	active := choose(self, alive, n.cfg.Preempt)
	n.setRoleLocked(active)
}

// setRoleLocked sets the role and runs the role functions on a change,
// or at the first choice. The caller holds n.mu; setRoleLocked unlocks
// it.
//
//   - active: the new role.
func (n *Node) setRoleLocked(active bool) {
	changed := !n.decided || active != n.active
	n.active, n.decided = active, true
	roles := slices.Clone(n.roles)
	n.mu.Unlock()
	if !changed {
		return
	}
	n.log.Info("cluster: role", "node", n.cfg.Node, "active", active)
	n.hook(active)
	for _, fn := range roles {
		fn(active)
	}
}

// probeTimeout is the longest time of one check of the head office.
const probeTimeout = 3 * time.Second

// survive chooses the role of a branch node. The node becomes active
// (it serves its site) when no head office node sent a heartbeat for
// Survive seconds and the probe gets no answer. It stops when a head
// office node sends a heartbeat again.
func (n *Node) survive() {
	now := n.now()
	n.mu.Lock()
	last := n.start // the last heartbeat from the head office
	for _, p := range n.peers {
		if p.branch {
			continue
		}
		if n.alive(p, now) {
			n.setRoleLocked(false)
			return
		}
		if p.heard && p.lastSeen.After(last) {
			last = p.lastSeen
		}
	}
	if now.Sub(last) < seconds(n.cfg.Survive) || n.active {
		n.setRoleLocked(n.active)
		return
	}
	probe := n.probe
	n.mu.Unlock()
	if probe != nil {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		up := probe(ctx)
		cancel()
		if up {
			n.log.Warn("cluster: no heartbeats, but the head office answers: the branch does not serve", "node", n.cfg.Node)
			n.mu.Lock()
			n.setRoleLocked(false)
			return
		}
	}
	n.mu.Lock()
	n.setRoleLocked(true)
}

// connSet holds the accepted links, to close them at the end of Run.
type connSet struct {
	mu sync.Mutex
	m  map[net.Conn]struct{}
}

// newConnSet makes an empty set.
func newConnSet() *connSet { return &connSet{m: map[net.Conn]struct{}{}} }

// add adds a link; it returns false after closeAll.
func (s *connSet) add(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		return false
	}
	s.m[c] = struct{}{}
	return true
}

// remove removes a link.
func (s *connSet) remove(c net.Conn) {
	s.mu.Lock()
	delete(s.m, c)
	s.mu.Unlock()
}

// closeAll closes all links and stops new ones.
func (s *connSet) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.m {
		c.Close()
	}
	s.m = nil
}

// accept accepts the links of the peers until the socket closes.
func (n *Node) accept(ctx context.Context, conns *connSet) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := n.ln.Accept()
		if err != nil {
			if ctx.Err() == nil {
				n.log.Warn("cluster: accept", "err", err)
			}
			return
		}
		if !conns.add(c) {
			c.Close()
			return
		}
		wg.Go(func() {
			defer conns.remove(c)
			defer c.Close()
			if err := n.receive(c); err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
				n.log.Warn("cluster: link closed", "from", c.RemoteAddr().String(), "err", err)
			}
		})
	}
}

// receive reads the messages of one link until it closes or fails.
func (n *Node) receive(c net.Conn) error {
	nonce, err := newNonce()
	if err != nil {
		return err
	}
	c.SetWriteDeadline(time.Now().Add(n.dead))
	if _, err := c.Write(nonce[:]); err != nil {
		return err
	}
	fr := frameReader{r: bufio.NewReader(c), f: newFramer(n.key, nonce)}
	for {
		c.SetReadDeadline(time.Now().Add(2 * n.dead))
		b, err := fr.read()
		if err != nil {
			return err
		}
		var m message
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("cluster: bad message: %w", err)
		}
		if err := n.handle(m); err != nil {
			return err
		}
	}
}

// handle records the heartbeat of a message and applies its entries.
// The handlers run after the lock.
func (n *Node) handle(m message) error {
	now := n.now()
	n.mu.Lock()
	p, ok := n.peers[m.Node]
	if !ok {
		n.mu.Unlock()
		return fmt.Errorf("cluster: %q is not a peer", m.Node)
	}
	p.lastSeen, p.priority, p.active, p.heard = now, m.Priority, m.Active, true
	p.branch = p.branch || m.Branch
	type call struct {
		fn func(Entry)
		e  Entry
	}
	var calls []call
	for _, e := range m.Entries {
		if n.state.apply(e, now) {
			if fn := n.handlers[e.Kind]; fn != nil {
				calls = append(calls, call{fn, e})
			}
		}
	}
	n.mu.Unlock()
	for _, c := range calls {
		c.fn(c.e)
	}
	return nil
}

// send dials a peer and sends the heartbeats and the changes until ctx
// ends. After a failure it dials again after one interval.
func (n *Node) send(ctx context.Context, p *peer) {
	for {
		err := n.link(ctx, p)
		if ctx.Err() != nil {
			return
		}
		n.log.Debug("cluster: link to peer", "peer", p.Name, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(n.interval):
		}
	}
}

// link sends to a peer on one connection: first a snapshot of the
// shared state, then a message at each interval and at each change.
func (n *Node) link(ctx context.Context, p *peer) error {
	d := net.Dialer{Timeout: n.dead}
	c, err := d.DialContext(ctx, "tcp", p.Addr)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	defer c.Close()
	var nonce [nonceSize]byte
	c.SetReadDeadline(time.Now().Add(n.dead))
	if _, err := io.ReadFull(c, nonce[:]); err != nil {
		return err
	}
	fw := frameWriter{w: bufio.NewWriter(c), f: newFramer(n.key, nonce)}
	n.mu.Lock()
	p.pending, p.resync = nil, true // a new link starts with a snapshot
	n.mu.Unlock()
	t := time.NewTicker(n.interval)
	defer t.Stop()
	for {
		if err := n.flush(c, &fw, p); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-p.wake:
		}
	}
}

// flush sends the snapshot or the pending changes of a peer, in one or
// more messages. A message with no entries is a heartbeat.
func (n *Node) flush(c net.Conn, fw *frameWriter, p *peer) error {
	n.mu.Lock()
	// A branch node is never active for the cluster: its role is
	// only for its site.
	m := message{Node: n.cfg.Node, Priority: n.cfg.Priority, Active: n.active && !n.Branch(), Branch: n.Branch()}
	entries := p.pending
	if p.resync {
		entries = n.state.snapshot(n.now())
	}
	p.pending, p.resync = nil, false
	if p.Site != "" && n.filter != nil {
		entries = slices.DeleteFunc(entries, func(e Entry) bool { return !n.filter(p.Site, e) })
	}
	n.mu.Unlock()
	for first := true; first || len(entries) > 0; first = false {
		k := min(len(entries), maxEntries)
		m.Entries, entries = entries[:k], entries[k:]
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		c.SetWriteDeadline(time.Now().Add(n.dead))
		if err := fw.write(b); err != nil {
			return err
		}
	}
	return nil
}
