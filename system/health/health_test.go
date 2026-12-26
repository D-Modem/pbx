package health

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/alarm"
)

// TestSoak checks that a fault raises an alarm after Soak runs, a new
// severity changes it at once, and it clears after Soak good runs.
func TestSoak(t *testing.T) {
	b := alarm.New(0)
	sev := alarm.Major
	c := Check{Name: "x", Title: "X", Run: func(context.Context) []Result { return []Result{{Object: "o", Severity: sev, Text: "t"}} }}
	m := New(b, []Check{c}, Options{Soak: 2})
	ctx := context.Background()
	run := func() alarm.Severity {
		m.RunOnce(ctx, time.Second)
		return b.Counts().Highest()
	}
	if got := run(); got != alarm.Cleared {
		t.Fatalf("first run raised %v", got)
	}
	if got := run(); got != alarm.Major {
		t.Fatalf("second run: %v", got)
	}
	sev = alarm.Critical
	if got := run(); got != alarm.Critical {
		t.Fatalf("change: %v", got)
	}
	sev = alarm.Cleared
	if got := run(); got != alarm.Critical {
		t.Fatalf("one good run cleared it")
	}
	if got := run(); got != alarm.Cleared {
		t.Fatalf("two good runs: %v", got)
	}
	if st := m.States(); len(st) != 1 || st[0].Severity != alarm.Cleared || st[0].Checked.IsZero() {
		t.Errorf("states = %+v", st)
	}
}

// TestGone checks that an item that leaves the results clears.
func TestGone(t *testing.T) {
	b := alarm.New(0)
	res := []Result{{Object: "a", Severity: alarm.Minor}}
	m := New(b, []Check{{Name: "x", Run: func(context.Context) []Result { return res }}}, Options{Soak: 1})
	m.RunOnce(context.Background(), time.Second)
	if b.Counts().Total() != 1 {
		t.Fatal("not raised")
	}
	res = nil
	m.RunOnce(context.Background(), time.Second)
	if b.Counts().Total() != 0 {
		t.Fatal("not cleared")
	}
}

// TestSpanResult checks the carrier alarms of /proc/dahdi.
func TestSpanResult(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
		sev  alarm.Severity
	}{
		{`Span 1: TE2/0/1 "T2XXP (PCI) Card 0 Span 1" HDB3/CCS/CRC4 RED`, true, alarm.Critical},
		{`Span 2: TE2/0/2 "T2XXP (PCI) Card 0 Span 2" B8ZS/ESF YELLOW`, true, alarm.Major},
		{`Span 3: TE2/0/3 "T2XXP (PCI) Card 0 Span 3" B8ZS/ESF`, true, alarm.Cleared},
		{`Span 4: TE2/0/4 "Card 0 Span 4" (MASTER) AMI/D4 BLUE YELLOW`, true, alarm.Critical},
		{`Span 5: WCTDM/0 "Wildcard TDM400P REV I Board 1" (MASTER)`, false, 0},
	}
	for _, c := range cases {
		r, ok := spanResult(c.line)
		if ok != c.ok || r.Severity != c.sev {
			t.Errorf("%s: %v %+v", c.line, ok, r)
		}
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "1"), []byte(cases[0].line+"\n\n           1 TE2/0/1/1 Clear\n"), 0o644)
	if r := Spans(dir).Run(context.Background()); len(r) != 1 || r[0].Object != "span 1" {
		t.Errorf("Spans = %+v", r)
	}
}

// TestMemory reads a meminfo file.
func TestMemory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(p, []byte("MemTotal:       1000000 kB\nMemFree:  10 kB\nMemAvailable:     40000 kB\n"), 0o644)
	r := Memory(p, MemoryLevels).Run(context.Background())
	if len(r) != 1 || r[0].Severity != alarm.Critical {
		t.Errorf("Memory = %+v", r)
	}
}

// TestCerts checks the end dates.
func TestCerts(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		left time.Duration
		sev  alarm.Severity
	}{{-time.Hour, alarm.Critical}, {3 * 24 * time.Hour, alarm.Major}, {10 * 24 * time.Hour, alarm.Minor}, {25 * 24 * time.Hour, alarm.Warning}, {90 * 24 * time.Hour, alarm.Cleared}} {
		if r := certResult("x", &x509.Certificate{NotAfter: now.Add(c.left)}, now); r.Severity != c.sev {
			t.Errorf("%v left: %v", c.left, r.Severity)
		}
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pbx"}, NotBefore: now, NotAfter: now.Add(5 * 24 * time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	p := filepath.Join(t.TempDir(), "c.pem")
	os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	r := Certs([]CertFile{{"web", p}, {"sip", p + ".missing"}}, nil).Run(context.Background())
	if len(r) != 2 || r[0].Severity != alarm.Major || r[1].Severity != alarm.Major {
		t.Errorf("Certs = %+v", r)
	}
}

// TestBackup checks the age of the newest backup.
func TestBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "dpbx-20270101-030000.tar.gz")
	os.WriteFile(p, nil, 0o600)
	old := time.Now().Add(-40 * time.Hour)
	os.Chtimes(p, old, old)
	if r := Backup(dir, 24*time.Hour).Run(context.Background()); r[0].Severity != alarm.Minor {
		t.Errorf("40 h: %+v", r)
	}
	if r := Backup(dir, 10*time.Hour).Run(context.Background()); r[0].Severity != alarm.Major {
		t.Errorf("40 h of 10: %+v", r)
	}
}

// fakeResolver answers for "good" only.
type fakeResolver struct{}

func (fakeResolver) LookupHost(_ context.Context, h string) ([]string, error) {
	if h == "good" {
		return []string{"192.0.2.1"}, nil
	}
	return nil, errors.New("timeout")
}

// TestDNSTrunks checks the DNS check and the trunk check.
func TestDNSTrunks(t *testing.T) {
	r := DNS(func() []string { return []string{"good", "bad", "192.0.2.9", "good"} }, fakeResolver{}).Run(context.Background())
	if len(r) != 2 || r[0].Severity != alarm.Cleared || r[1].Severity != alarm.Major {
		t.Errorf("DNS = %+v", r)
	}
	ts := []Trunk{{Name: "a", Registered: true}, {Name: "b", Fails: 2, Error: "403"}}
	if r := Trunks(func() []Trunk { return ts }).Run(context.Background()); r[1].Severity != alarm.Major {
		t.Errorf("one down: %+v", r)
	}
	ts[0] = Trunk{Name: "a", Fails: 1}
	if r := Trunks(func() []Trunk { return ts }).Run(context.Background()); r[0].Severity != alarm.Critical {
		t.Errorf("all down: %+v", r)
	}
	// A keepalive trunk (Microsoft Teams) is down when it does not
	// answer OPTIONS.
	ts = []Trunk{{Name: "a", Registered: true}, {Name: "teams", Keepalive: true, Error: "timeout"}}
	if r := Trunks(func() []Trunk { return ts }).Run(context.Background()); r[1].Severity != alarm.Major || r[1].Text != "no answer to OPTIONS: timeout" {
		t.Errorf("keepalive down: %+v", r)
	}
}

// TestRegistrations checks the fall of the registrations.
func TestRegistrations(t *testing.T) {
	n := 40
	c := Registrations(func() int { return n }, 10)
	c.Run(context.Background())
	n = 12
	if r := c.Run(context.Background()); r[0].Severity != alarm.Major {
		t.Errorf("fall: %+v", r)
	}
}

// TestDisk checks the file system of the temporary folder.
func TestDisk(t *testing.T) {
	r := Disk([]string{t.TempDir(), t.TempDir(), "/no/such/dir"}, Levels{Minor: 0.0001}).Run(context.Background())
	if _, err := diskUsage(t.TempDir()); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no statfs")
	}
	if len(r) != 1 || r[0].Severity != alarm.Minor {
		t.Errorf("Disk = %+v", r)
	}
}

// TestQueues checks the alarm of a queue under its service level.
func TestQueues(t *testing.T) {
	c := Queues(func() []Queue {
		return []Queue{
			{Name: "sales", Level: 60, Calls: 10, Target: 80, MinCalls: 5},
			{Name: "quiet", Level: 0, Calls: 2, Target: 80, MinCalls: 5},
			{Name: "good", Level: 90, Calls: 10, Target: 80, MinCalls: 5},
			{Name: "none", Level: 10, Calls: 10},
		}
	})
	rs := c.Run(context.Background())
	if len(rs) != 3 || rs[0].Severity != alarm.Minor || rs[1].Severity != alarm.Cleared || rs[2].Severity != alarm.Cleared {
		t.Fatalf("results %+v", rs)
	}
}
