package health

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/system/alarm"
)

// Levels are the limits of a check that measures a percentage: the
// lowest value of each severity. A zero limit is not used.
type Levels struct {
	Minor, Major, Critical float64
}

// of returns the severity of a value.
func (l Levels) of(v float64) alarm.Severity {
	switch {
	case l.Critical > 0 && v >= l.Critical:
		return alarm.Critical
	case l.Major > 0 && v >= l.Major:
		return alarm.Major
	case l.Minor > 0 && v >= l.Minor:
		return alarm.Minor
	}
	return alarm.Cleared
}

// DiskLevels are the default limits of the used disk space, in percent.
var DiskLevels = Levels{Minor: 80, Major: 90, Critical: 95}

// Disk checks the used space of the file systems of paths. Two paths
// on the same file system give one result, with the first path.
//
//   - paths: folders, for example "/" and the spool folder. A path
//     that does not exist is left out.
//   - lv: the limits in percent.
func Disk(paths []string, lv Levels) Check {
	return Check{Name: "disk", Title: "Disk space", Run: func(context.Context) []Result {
		var out []Result
		seen := map[uint64]bool{}
		for _, p := range paths {
			u, err := diskUsage(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				out = append(out, Result{Object: p, Severity: alarm.Minor, Text: err.Error()})
				continue
			}
			if seen[u.dev] {
				continue
			}
			seen[u.dev] = true
			pct := 100 * float64(u.total-u.free) / float64(max(u.total, 1))
			out = append(out, Result{Object: p, Severity: lv.of(pct),
				Text: fmt.Sprintf("%.0f%% used, %s free", pct, bytesText(u.free))})
		}
		return out
	}}
}

// usage is the space of one file system.
type usage struct {
	dev         uint64 // the file system ID
	total, free uint64 // in bytes; free is the space for users that are not root
}

// bytesText returns a size in GB or MB.
func bytesText(n uint64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// MemoryLevels are the default limits of the used memory, in percent:
// the memory that the kernel cannot make available.
var MemoryLevels = Levels{Minor: 85, Major: 90, Critical: 95}

// Memory checks the memory that is available, from a meminfo file.
//
//   - path: usually "/proc/meminfo". A missing file gives no result.
func Memory(path string, lv Levels) Check {
	return Check{Name: "memory", Title: "Memory", Run: func(context.Context) []Result {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		total, avail := meminfo(b, "MemTotal:"), meminfo(b, "MemAvailable:")
		if total == 0 {
			return nil
		}
		pct := 100 * float64(total-min(avail, total)) / float64(total)
		return []Result{{Severity: lv.of(pct), Text: fmt.Sprintf("%.0f%% used, %s available", pct, bytesText(avail<<10))}}
	}}
}

// meminfo returns a value of a meminfo file in kB, or 0.
func meminfo(b []byte, field string) uint64 {
	for line := range bytes.Lines(b) {
		if rest, ok := bytes.CutPrefix(line, []byte(field)); ok {
			f := bytes.Fields(rest)
			if len(f) > 0 {
				v, _ := strconv.ParseUint(string(f[0]), 10, 64)
				return v
			}
		}
	}
	return 0
}

// Clock checks that NTP synchronizes the clock of the system. The
// check gives no result during grace after the start, while the NTP
// client gets the time.
func Clock(grace time.Duration) Check {
	start := time.Now()
	return Check{Name: "clock", Title: "Clock", Run: func(context.Context) []Result {
		synced, known := clockSynced()
		switch {
		case !known:
			return nil
		case synced:
			return []Result{{Text: "synchronized"}}
		case time.Since(start) < grace:
			return []Result{{Text: "waiting for NTP"}}
		}
		return []Result{{Severity: alarm.Minor, Text: "the clock is not synchronized with NTP"}}
	}}
}

// CertFile is a certificate file to check.
type CertFile struct {
	Name string // the use, for example "web GUI"
	Path string // a PEM file; the first certificate is the one of the server
}

// CertLeaf is a certificate that D-PBX has in memory, for example the
// ACME certificate.
type CertLeaf struct {
	Name string
	Cert *x509.Certificate // nil: no certificate yet
}

// Certs checks the end dates of the certificates: warning 30 days
// before the end, minor 21 days, major 7 days, critical at the end.
//
//   - files: the certificate files.
//   - leaves: the certificates in memory; nil for none.
func Certs(files []CertFile, leaves func() []CertLeaf) Check {
	return Check{Name: "cert", Title: "Certificates", Run: func(context.Context) []Result {
		now := time.Now()
		var out []Result
		for _, f := range files {
			c, err := readCert(f.Path)
			if err != nil {
				out = append(out, Result{Object: f.Name, Severity: alarm.Major, Text: err.Error()})
				continue
			}
			out = append(out, certResult(f.Name, c, now))
		}
		if leaves != nil {
			for _, l := range leaves() {
				if l.Cert != nil {
					out = append(out, certResult(l.Name, l.Cert, now))
				}
			}
		}
		return out
	}}
}

// readCert reads the first certificate of a PEM file.
func readCert(path string) (*x509.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return nil, fmt.Errorf("%s: no certificate", path)
		}
		if blk.Type == "CERTIFICATE" {
			return x509.ParseCertificate(blk.Bytes)
		}
	}
}

// certResult returns the result of one certificate.
func certResult(name string, c *x509.Certificate, now time.Time) Result {
	left := c.NotAfter.Sub(now)
	days := int(left.Hours() / 24)
	r := Result{Object: name, Text: fmt.Sprintf("ends %s, in %d days", c.NotAfter.Format(time.DateOnly), days)}
	day := 24 * time.Hour
	switch {
	case left <= 0:
		r.Severity, r.Text = alarm.Critical, "ended "+c.NotAfter.Format(time.DateOnly)
	case left < 7*day:
		r.Severity = alarm.Major
	case left < 21*day:
		r.Severity = alarm.Minor
	case left < 30*day:
		r.Severity = alarm.Warning
	}
	return r
}

// Backup checks the age of the newest automatic backup in dir: minor
// after 1.5 intervals, major after 3 intervals.
//
//   - dir: the folder of the backups.
//   - every: the time between two backups.
func Backup(dir string, every time.Duration) Check {
	start := time.Now()
	return Check{Name: "backup", Title: "Backups", Run: func(context.Context) []Result {
		newest, err := newestBackup(dir)
		now := time.Now()
		if err != nil && !os.IsNotExist(err) {
			return []Result{{Object: dir, Severity: alarm.Major, Text: err.Error()}}
		}
		if newest.IsZero() {
			if now.Sub(start) < every*3/2 {
				return []Result{{Object: dir, Text: "no backup yet"}}
			}
			return []Result{{Object: dir, Severity: alarm.Major, Text: "no backup"}}
		}
		age := now.Sub(newest)
		r := Result{Object: dir, Text: "last backup " + agoText(age) + " ago"}
		switch {
		case age > 3*every:
			r.Severity = alarm.Major
		case age > every*3/2:
			r.Severity = alarm.Minor
		}
		return []Result{r}
	}}
}

// newestBackup returns the time of the newest automatic backup of dir
// (dpbx-*.tar.gz), or the zero time.
func newestBackup(dir string) (time.Time, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, err
	}
	var newest time.Time
	for _, e := range entries {
		n := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(n, "dpbx-") || !strings.HasSuffix(n, ".tar.gz") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest, nil
}

// agoText returns a time span in minutes, hours or days.
func agoText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// Resolver looks up host names (net.Resolver).
type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// DNS checks that the DNS servers answer for each name, for example
// the hosts of the trunks. A name that is an IP address is left out.
//
//   - names: returns the names at each run, because the trunks change.
//   - r: the resolver; nil for net.DefaultResolver.
func DNS(names func() []string, r Resolver) Check {
	if r == nil {
		r = net.DefaultResolver
	}
	return Check{Name: "dns", Title: "DNS", Run: func(ctx context.Context) []Result {
		var hosts []string
		for _, n := range names() {
			if _, err := netip.ParseAddr(n); err == nil || n == "" || slices.Contains(hosts, n) {
				continue
			}
			hosts = append(hosts, n)
		}
		out := make([]Result, len(hosts))
		var wg sync.WaitGroup
		for i, h := range hosts {
			wg.Go(func() {
				addrs, err := r.LookupHost(ctx, h)
				switch {
				case err != nil:
					out[i] = Result{Object: h, Severity: alarm.Major, Text: "no answer: " + err.Error()}
				default:
					out[i] = Result{Object: h, Text: strings.Join(addrs, ", ")}
				}
			})
		}
		wg.Wait()
		return out
	}}
}

// Trunk is the registration state of one SIP trunk.
type Trunk struct {
	Name       string
	Registered bool
	Error      string // why the last REGISTER failed
	Fails      int    // the REGISTER failures in a row
	// Keepalive: the trunk does not register; Registered tells that
	// it answers the keepalive OPTIONS (Microsoft Teams, Zoom).
	Keepalive bool
}

// Trunks checks the registrations of the SIP trunks. A trunk that
// cannot register is major. When no trunk can register, each one is
// critical: no call can come in.
//
//   - list: the trunks that register or send a keepalive.
func Trunks(list func() []Trunk) Check {
	return Check{Name: "trunk", Title: "Trunk registrations", Run: func(context.Context) []Result {
		ts := list()
		var out []Result
		down := 0
		for _, t := range ts {
			switch {
			case t.Keepalive && t.Registered:
				out = append(out, Result{Object: t.Name, Text: "answers OPTIONS"})
			case t.Keepalive:
				down++
				out = append(out, Result{Object: t.Name, Severity: alarm.Major, Text: "no answer to OPTIONS: " + t.Error})
			case t.Registered:
				out = append(out, Result{Object: t.Name, Text: "registered"})
			case t.Fails == 0:
				out = append(out, Result{Object: t.Name, Text: "registering"})
			default:
				down++
				out = append(out, Result{Object: t.Name, Severity: alarm.Major, Text: "registration failed: " + t.Error})
			}
		}
		if down > 0 && down == len(ts) {
			for i := range out {
				out[i].Severity = alarm.Critical
			}
		}
		return out
	}}
}

// spanAlarms are the alarm words of a DAHDI span in /proc/dahdi, with
// their severity and text. They are the carrier alarms of T1 and E1
// lines.
var spanAlarms = []struct {
	word string
	sev  alarm.Severity
	text string
}{
	{"RED", alarm.Critical, "red alarm: no signal or no framing from the line (LOS/LOF)"},
	{"BLUE", alarm.Critical, "blue alarm: the line sends AIS, a fault before the far end"},
	{"YELLOW", alarm.Major, "yellow alarm: the far end does not get our signal (RAI)"},
	{"LOOP", alarm.Minor, "loopback: the span sends its own signal back"},
	{"RECOVERING", alarm.Warning, "recovering from an alarm"},
}

// Spans checks the carrier alarms of the DAHDI spans: the T1, E1 and
// basic rate lines of ISDN and SS7.
//
//   - dir: usually "/proc/dahdi". A missing folder gives no result.
func Spans(dir string) Check {
	return Check{Name: "span", Title: "T1/E1 spans", Run: func(context.Context) []Result {
		files, _ := filepath.Glob(filepath.Join(dir, "[0-9]*"))
		var out []Result
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			line, _, _ := bytes.Cut(b, []byte("\n"))
			if r, ok := spanResult(string(line)); ok {
				out = append(out, r)
			}
		}
		return out
	}}
}

// spanResult reads the first line of a /proc/dahdi file, for example
// `Span 1: TE2/0/1 "T2XXP (PCI) Card 0 Span 1" HDB3/CCS/CRC4 RED`. It
// returns false for an analog span, which has no carrier alarms.
func spanResult(line string) (Result, bool) {
	name, rest, ok := strings.Cut(line, ":")
	if !ok || !strings.HasPrefix(name, "Span ") {
		return Result{}, false
	}
	// The words after the quoted description are the line coding and
	// the alarms.
	words := strings.Fields(rest[strings.LastIndexByte(rest, '"')+1:])
	digital := false
	for _, w := range words {
		if strings.Contains(w, "/") { // for example "B8ZS/ESF" or "HDB3/CCS/CRC4"
			digital = true
		}
	}
	if !digital {
		return Result{}, false
	}
	r := Result{Object: strings.ToLower(name), Text: "OK"}
	var texts []string
	for _, a := range spanAlarms {
		if slices.Contains(words, a.word) {
			r.Severity = max(r.Severity, a.sev)
			texts = append(texts, a.text)
		}
	}
	if len(texts) > 0 {
		r.Text = strings.Join(texts, "; ")
	}
	return r, true
}

// Registrations checks for a sudden fall of the SIP registrations, for
// example after a switch or a router failed: major when less than half
// of the most registrations of the last hour stay. The check is quiet
// with fewer than min registrations.
//
//   - count: the number of registrations now.
func Registrations(count func() int, minimum int) Check {
	type sample struct {
		at time.Time
		n  int
	}
	var mu sync.Mutex
	var samples []sample
	return Check{Name: "registrations", Title: "Phone registrations", Run: func(context.Context) []Result {
		n, now := count(), time.Now()
		mu.Lock()
		samples = append(samples, sample{now, n})
		for len(samples) > 0 && now.Sub(samples[0].at) > time.Hour {
			samples = samples[1:]
		}
		peak := 0
		for _, s := range samples {
			peak = max(peak, s.n)
		}
		mu.Unlock()
		r := Result{Text: fmt.Sprintf("%d registered", n)}
		if peak >= minimum && n < peak/2 {
			r.Severity = alarm.Major
			r.Text = fmt.Sprintf("%d registered, %d in the last hour", n, peak)
		}
		return []Result{r}
	}}
}

// Node is one node of a cluster.
type Node struct {
	Name string
	Up   bool // it sends heartbeats
}

// Cluster checks that the other nodes of the cluster send heartbeats.
//
//   - nodes: the other nodes.
func Cluster(nodes func() []Node) Check {
	return Check{Name: "cluster", Title: "Cluster", Run: func(context.Context) []Result {
		var out []Result
		for _, n := range nodes() {
			switch {
			case n.Up:
				out = append(out, Result{Object: n.Name, Text: "up"})
			default:
				out = append(out, Result{Object: n.Name, Severity: alarm.Major, Text: "no heartbeats"})
			}
		}
		return out
	}}
}

// pathError is an error of a path that keeps os.IsNotExist.
type pathError struct {
	path string
	err  error
}

func (e *pathError) Error() string { return e.path + ": " + e.err.Error() }
func (e *pathError) Unwrap() error { return e.err }

// Queue is the live service level of one call queue.
type Queue struct {
	Name     string
	Level    float64 // the service level in percent
	Calls    int     // the calls in the window of the level
	Target   int     // the lowest good level in percent; 0 for no check
	MinCalls int     // the fewest calls for an alarm
}

// Queues checks that the live service level of each call queue is at
// its target or higher. A queue with fewer calls than MinCalls is good,
// so that one slow call on a quiet line does not raise an alarm.
//
//   - queues: the queues.
func Queues(queues func() []Queue) Check {
	return Check{Name: "queues", Title: "Queue service levels", Run: func(context.Context) []Result {
		var out []Result
		for _, q := range queues() {
			if q.Target <= 0 {
				continue
			}
			r := Result{Object: q.Name, Text: fmt.Sprintf("%.0f%% of %d calls, target %d%%", q.Level, q.Calls, q.Target)}
			if q.Calls >= q.MinCalls && q.Level < float64(q.Target) {
				r.Severity = alarm.Minor
				r.Text = fmt.Sprintf("service level %.0f%% of %d calls, under the target %d%%", q.Level, q.Calls, q.Target)
			}
			out = append(out, r)
		}
		return out
	}}
}
