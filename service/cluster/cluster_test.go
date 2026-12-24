package cluster

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "0123456789abcdef-test"

// testCluster starts nodes on loopback with short times. Each config
// gets its peers from the other configs. It returns the nodes and a
// function that stops one node.
func testCluster(t *testing.T, cfgs ...Config) ([]*Node, func(i int)) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	nodes := make([]*Node, len(cfgs))
	for i := range cfgs {
		c := &cfgs[i]
		c.Listen = "127.0.0.1:0"
		c.Interval, c.Dead = 0.02, 0.15
		if c.Key == "" {
			c.Key = testKey
		}
		for j := range cfgs {
			if j != i {
				c.Peers = append(c.Peers, Peer{Name: cfgs[j].Node, Addr: "pending"})
			}
		}
		n, err := Listen(*c, log)
		if err != nil {
			t.Fatal(err)
		}
		nodes[i] = n
	}
	for _, n := range nodes {
		for _, m := range nodes {
			if p, ok := n.peers[m.Name()]; ok {
				p.Addr = m.Addr().String()
			}
		}
	}
	stops := make([]context.CancelFunc, len(nodes))
	done := make([]chan struct{}, len(nodes))
	for i, n := range nodes {
		ctx, cancel := context.WithCancel(context.Background())
		stops[i], done[i] = cancel, make(chan struct{})
		go func() { n.Run(ctx); close(done[i]) }()
	}
	stop := func(i int) { stops[i](); <-done[i] }
	t.Cleanup(func() {
		for i := range nodes {
			stop(i)
		}
	})
	return nodes, stop
}

// restart starts a stopped node again on the same address, with the
// same configuration.
func restart(t *testing.T, old *Node, nodes []*Node) *Node {
	t.Helper()
	cfg := old.cfg
	cfg.Listen = old.Addr().String()
	n, err := Listen(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range nodes {
		if p, ok := n.peers[m.Name()]; ok {
			p.Addr = m.Addr().String()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return n
}

// waitFor waits up to 3 seconds for cond.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

// activeNames returns the names of the active nodes.
func activeNames(nodes []*Node) string {
	var out []string
	for _, n := range nodes {
		if n.Active() {
			out = append(out, n.Name())
		}
	}
	return strings.Join(out, ",")
}

func TestChoose(t *testing.T) {
	a := candidate{"a", 10, false}
	b := candidate{"b", 5, false}
	bAct := candidate{"b", 5, true}
	for _, tc := range []struct {
		name    string
		self    candidate
		alive   []candidate
		preempt bool
		want    bool
	}{
		{"alone", b, nil, false, true},
		{"best of standbys", a, []candidate{b}, false, true},
		{"worse of standbys", b, []candidate{a}, false, false},
		{"active peer stays", a, []candidate{bAct}, false, false},
		{"preempt takes the role", a, []candidate{bAct}, true, true},
		{"active keeps its role", bAct, []candidate{a}, false, true},
		{"worse of two actives", bAct, []candidate{{"a", 10, true}}, false, false},
		{"better of two actives", candidate{"a", 10, true}, []candidate{bAct}, false, true},
		{"same priority sorts by name", candidate{"x", 1, false}, []candidate{{"y", 1, false}}, false, true},
	} {
		if got := choose(tc.self, tc.alive, tc.preempt); got != tc.want {
			t.Errorf("%s: choose = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDefaults(t *testing.T) {
	for _, c := range []Config{
		{Key: testKey},
		{Node: "a", Key: "short"},
		{Node: "a", Key: testKey, Peers: []Peer{{Name: "a", Addr: "x:1"}}},
		{Node: "a", Key: testKey, Peers: []Peer{{Name: "b"}}},
		{Node: "a", Key: testKey, Interval: 2, Dead: 1},
	} {
		if err := c.Defaults(); err == nil {
			t.Errorf("Defaults(%+v): no error", c)
		}
	}
	c := Config{Node: "a", Key: testKey}
	if err := c.Defaults(); err != nil || c.Listen != DefaultListen || c.Interval != 1 || c.Dead != 3 {
		t.Errorf("Defaults = %+v, %v", c, err)
	}
}

func TestFailover(t *testing.T) {
	nodes, stop := testCluster(t,
		Config{Node: "a", Priority: 10},
		Config{Node: "b", Priority: 5},
		Config{Node: "c", Priority: 1},
	)
	waitFor(t, "a active", func() bool { return activeNames(nodes) == "a" })
	waitFor(t, "b sees a active", func() bool { return nodes[1].Members()[1].Active })
	m := nodes[1].Members()
	if len(m) != 3 || !m[0].Self || m[0].Name != "b" || m[1].Name != "a" || !m[1].Active || !m[2].Up {
		t.Errorf("Members = %+v", m)
	}
	stop(0)
	waitFor(t, "b active", func() bool { return activeNames(nodes[1:]) == "b" })
	stop(1)
	waitFor(t, "c active", func() bool { return nodes[2].Active() })
}

func TestNoPreempt(t *testing.T) {
	// b starts alone and becomes active; a, with a higher priority,
	// joins later and stays standby.
	nodes, stop := testCluster(t,
		Config{Node: "a", Priority: 10},
		Config{Node: "b", Priority: 5},
	)
	stop(0)
	waitFor(t, "b active", func() bool { return nodes[1].Active() })
	a := restart(t, nodes[0], nodes)
	waitFor(t, "a hears b", func() bool { return a.Members()[1].Up })
	time.Sleep(200 * time.Millisecond)
	if a.Active() || !nodes[1].Active() {
		t.Errorf("a active %v, b active %v; want b only", a.Active(), nodes[1].Active())
	}
}

func TestPreempt(t *testing.T) {
	nodes, stop := testCluster(t,
		Config{Node: "a", Priority: 10, Preempt: true},
		Config{Node: "b", Priority: 5, Preempt: true},
	)
	stop(0)
	waitFor(t, "b active", func() bool { return nodes[1].Active() })
	a := restart(t, nodes[0], nodes)
	waitFor(t, "a takes the role", func() bool { return a.Active() && !nodes[1].Active() })
}

func TestReplicate(t *testing.T) {
	nodes, stop := testCluster(t, Config{Node: "a"}, Config{Node: "b"})
	got := make(chan Entry, 10)
	nodes[1].Subscribe("sip.reg", func(e Entry) { got <- e })
	expires := time.Now().Add(time.Hour)
	nodes[0].Set(Entry{Kind: "sip.reg", Key: "100", Value: json.RawMessage(`{"contact":"sip:100@10.0.0.2"}`), Expires: expires})
	select {
	case e := <-got:
		if e.Key != "100" || !strings.Contains(string(e.Value), "10.0.0.2") {
			t.Errorf("entry = %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no entry")
	}
	// A removal goes to the peer.
	nodes[0].Set(Entry{Kind: "sip.reg", Key: "100", Expires: expires})
	select {
	case e := <-got:
		if !e.Removed() {
			t.Errorf("entry = %+v; want removed", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no removal")
	}
	// A node that starts gets a snapshot of the state.
	nodes[0].Set(Entry{Kind: "sip.reg", Key: "200", Value: json.RawMessage(`1`), Expires: expires})
	waitFor(t, "b has 200", func() bool { return len(nodes[1].Entries("sip.reg")) == 2 })
	stop(1)
	b := restart(t, nodes[1], nodes)
	waitFor(t, "snapshot", func() bool { return len(b.Entries("sip.reg")) == 2 })
}

func TestApply(t *testing.T) {
	now := time.Now()
	tb := table{}
	e := Entry{Kind: "k", Key: "x", Value: json.RawMessage(`"new"`), At: now, Expires: now.Add(time.Hour)}
	if !tb.apply(e, now) {
		t.Fatal("first entry not applied")
	}
	old := e
	old.At, old.Value = now.Add(-time.Second), json.RawMessage(`"old"`)
	if tb.apply(old, now) {
		t.Error("an older entry replaced a newer one")
	}
	tie := e
	tie.Value = json.RawMessage(`"a"`)
	if tb.apply(tie, now) {
		t.Error("a tie with a smaller value won")
	}
	expired := e
	expired.Key, expired.Expires = "y", now.Add(-time.Second)
	if tb.apply(expired, now) {
		t.Error("an expired entry was applied")
	}
	tb.prune(now.Add(2 * time.Hour))
	if len(tb) != 0 {
		t.Errorf("prune left %d entries", len(tb))
	}
}

func TestBadKey(t *testing.T) {
	// A node with another key cannot send heartbeats.
	nodes, _ := testCluster(t,
		Config{Node: "a", Priority: 1},
		Config{Node: "b", Priority: 5, Key: "another-key-0123456789"},
	)
	waitFor(t, "both active", func() bool { return nodes[0].Active() && nodes[1].Active() })
	if nodes[0].Members()[1].Up || nodes[1].Members()[1].Up {
		t.Error("a peer with a bad key is up")
	}
}

func TestFrames(t *testing.T) {
	nonce, err := newNonce()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	fw := frameWriter{w: bufio.NewWriter(&buf), f: newFramer([]byte(testKey), nonce)}
	for i := range 3 {
		if err := fw.write(fmt.Appendf(nil, "frame %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	raw := buf.Bytes()
	fr := frameReader{r: bufio.NewReader(bytes.NewReader(raw)), f: newFramer([]byte(testKey), nonce)}
	for i := range 3 {
		b, err := fr.read()
		if err != nil || string(b) != fmt.Sprintf("frame %d", i) {
			t.Fatalf("frame %d = %q, %v", i, b, err)
		}
	}
	// A frame sent again (sequence 0 at position 1) fails.
	first := raw[:len(raw)/3]
	replay := append(append([]byte{}, first...), first...)
	fr = frameReader{r: bufio.NewReader(bytes.NewReader(replay)), f: newFramer([]byte(testKey), nonce)}
	if _, err := fr.read(); err != nil {
		t.Fatal(err)
	}
	if _, err := fr.read(); err != errTag {
		t.Errorf("replayed frame: err = %v, want errTag", err)
	}
	// Another nonce fails.
	other, _ := newNonce()
	fr = frameReader{r: bufio.NewReader(bytes.NewReader(raw)), f: newFramer([]byte(testKey), other)}
	if _, err := fr.read(); err != errTag {
		t.Errorf("other nonce: err = %v, want errTag", err)
	}
}

func TestHook(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "role")
	script := `echo "$DPBX_NODE $DPBX_ROLE" >> ` + out
	nodes, _ := testCluster(t, Config{Node: "a", OnActive: []string{"sh", "-c", script}, OnStandby: []string{"sh", "-c", script}})
	waitFor(t, "hook", func() bool {
		b, _ := os.ReadFile(out)
		return nodes[0].Active() && string(b) == "a active\n"
	})
}

// BenchmarkFrame measures one frame of 50 registrations: the JSON
// encoding, the tag, the check and the decoding.
func BenchmarkFrame(b *testing.B) {
	m := message{Node: "a", Priority: 1, Active: true}
	now := time.Now()
	for i := range 50 {
		m.Entries = append(m.Entries, Entry{Kind: "sip.reg", Key: fmt.Sprint(100 + i),
			Value: json.RawMessage(`{"contact":"sip:100@192.0.2.10:5060","source":"192.0.2.10:5060"}`), At: now, Expires: now.Add(time.Hour)})
	}
	nonce, _ := newNonce()
	pr, pw := io.Pipe()
	fw := frameWriter{w: bufio.NewWriter(pw), f: newFramer([]byte(testKey), nonce)}
	fr := frameReader{r: bufio.NewReader(pr), f: newFramer([]byte(testKey), nonce)}
	go func() {
		for {
			p, err := json.Marshal(m)
			if err != nil || fw.write(p) != nil {
				return
			}
		}
	}()
	b.ReportAllocs()
	for b.Loop() {
		p, err := fr.read()
		if err != nil {
			b.Fatal(err)
		}
		var got message
		if err := json.Unmarshal(p, &got); err != nil {
			b.Fatal(err)
		}
	}
	pr.Close()
}

// BenchmarkSet measures one change of the shared state with two peers.
func BenchmarkSet(b *testing.B) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n, err := Listen(Config{Node: "a", Key: testKey, Listen: "127.0.0.1:0", Peers: []Peer{{Name: "b", Addr: "x:1"}, {Name: "c", Addr: "x:1"}}}, log)
	if err != nil {
		b.Fatal(err)
	}
	defer n.ln.Close()
	v := json.RawMessage(`{"contact":"sip:100@192.0.2.10:5060"}`)
	exp := time.Now().Add(time.Hour)
	i := 0
	for b.Loop() {
		n.Set(Entry{Kind: "sip.reg", Key: fmt.Sprint(i % 1000), Value: v, Expires: exp})
		i++
		if i%maxEntries == 0 {
			for _, p := range n.peers {
				p.pending = p.pending[:0]
			}
		}
	}
}

// TestBranch checks a branch node: it never becomes the active node of
// the cluster, it gets only the entries of its site, it serves its site
// when the head office stops and the probe gets no answer, and it stops
// when the head office comes back.
func TestBranch(t *testing.T) {
	nodes, stop := testCluster(t,
		Config{Node: "hq", Priority: 1},
		Config{Node: "br", Priority: 99, Role: RoleBranch, Site: "north", Survive: 0.3})
	hq, br := nodes[0], nodes[1]
	var headUp atomic.Bool
	headUp.Store(true)
	br.SetProbe(func(context.Context) bool { return headUp.Load() })
	hq.mu.Lock()
	hq.peers["br"].Site, hq.peers["br"].branch = "north", true
	hq.mu.Unlock()
	hq.SetFilter(func(site string, e Entry) bool { return site == "north" && e.Key == "301" })

	waitFor(t, "hq active", func() bool { return activeNames(nodes) == "hq" })
	exp := time.Now().Add(time.Hour)
	for _, user := range []string{"301", "401"} {
		hq.Set(Entry{Kind: "sip.reg", Key: user, Value: json.RawMessage(`{}`), Expires: exp})
	}
	waitFor(t, "the entry of the site", func() bool { return len(br.Entries("sip.reg")) == 1 })
	time.Sleep(100 * time.Millisecond)
	if got := br.Entries("sip.reg"); len(got) != 1 || got[0].Key != "301" {
		t.Fatalf("branch entries: %+v", got)
	}

	stop(0)
	time.Sleep(600 * time.Millisecond) // longer than Survive
	if br.Active() {
		t.Fatal("the branch serves while the head office answers the probe")
	}
	headUp.Store(false)
	waitFor(t, "branch serves", br.Active)

	restart(t, hq, nodes)
	waitFor(t, "branch stops", func() bool { return !br.Active() })
}

// TestBranchConfig checks the configuration of a branch node.
func TestBranchConfig(t *testing.T) {
	base := Config{Node: "br", Key: testKey}
	for name, c := range map[string]Config{
		"no site":      {Role: RoleBranch},
		"short":        {Role: RoleBranch, Site: "north", Survive: 1},
		"unknown role": {Role: "edge"},
	} {
		c.Node, c.Key = base.Node, base.Key
		if err := c.Defaults(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	c := Config{Node: "br", Key: testKey, Role: RoleBranch, Site: "north"}
	if err := c.Defaults(); err != nil || c.Survive != 30 {
		t.Errorf("defaults: %v %v", err, c.Survive)
	}
}
