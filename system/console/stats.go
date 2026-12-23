package console

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Sample is one reading of the load of the machine.
type Sample struct {
	CPU      float64    // the busy part of the CPU time since the last sample, 0 to 1
	Load     [3]float64 // the load average of 1, 5 and 15 minutes
	CPUs     int        // the number of CPUs
	MemTotal uint64     // bytes
	MemAvail uint64     // bytes
	Disks    []Disk
	Temps    []Temp
	Net      []NetRate
}

// Disk is the space of one file system.
type Disk struct {
	Mount       string
	Total, Free uint64 // bytes
}

// Temp is one temperature sensor.
type Temp struct {
	Name string
	C    float64 // degrees Celsius
}

// NetRate is the traffic of one interface since the last sample.
type NetRate struct {
	Iface        string
	Rx, Tx       float64 // bytes per second
	RxAll, TxAll uint64  // bytes since the boot
}

// Stats gives samples of the load of the machine. Proc is the
// implementation for Linux; tests use a fake.
type Stats interface {
	Sample() Sample
}

// Proc reads the load from /proc and /sys. It keeps the counters of the
// last sample to make rates.
type Proc struct {
	Root   string   // the root of /proc and /sys; "" is "/"
	Mounts []string // the file systems to show; default "/" and "/var"

	last   time.Time
	idle   uint64
	total  uint64
	rx, tx map[string]uint64
}

// path returns a path under Root.
//
//   - p: the path from "/".
func (p *Proc) path(parts ...string) string {
	return filepath.Join(append([]string{or(p.Root, "/")}, parts...)...)
}

// Sample reads all values. A value that cannot be read stays zero.
func (p *Proc) Sample() Sample {
	var s Sample
	now := time.Now()
	dt := now.Sub(p.last).Seconds()
	first := p.last.IsZero()
	p.last = now

	// CPU: the first line of /proc/stat has the time in each state.
	if f, err := os.Open(p.path("proc", "stat")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) == 0 {
				continue
			}
			if fs[0] == "cpu" && len(fs) >= 5 {
				var total, idle uint64
				for i, v := range fs[1:] {
					n, _ := strconv.ParseUint(v, 10, 64)
					total += n
					if i == 3 || i == 4 { // idle and iowait
						idle += n
					}
				}
				if !first && total > p.total {
					s.CPU = 1 - float64(idle-p.idle)/float64(total-p.total)
				}
				p.idle, p.total = idle, total
			} else if strings.HasPrefix(fs[0], "cpu") {
				s.CPUs++
			}
		}
		f.Close()
	}

	if b, err := os.ReadFile(p.path("proc", "loadavg")); err == nil {
		fs := strings.Fields(string(b))
		for i := 0; i < 3 && i < len(fs); i++ {
			s.Load[i], _ = strconv.ParseFloat(fs[i], 64)
		}
	}

	if f, err := os.Open(p.path("proc", "meminfo")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 2 {
				continue
			}
			kb, _ := strconv.ParseUint(fs[1], 10, 64)
			switch fs[0] {
			case "MemTotal:":
				s.MemTotal = kb * 1024
			case "MemAvailable:":
				s.MemAvail = kb * 1024
			}
		}
		f.Close()
	}

	mounts := p.Mounts
	if mounts == nil {
		mounts = []string{"/", "/var"}
	}
	seen := map[uint64]bool{}
	for _, m := range mounts {
		var st unix.Statfs_t
		if unix.Statfs(p.path(m), &st) != nil {
			continue
		}
		// /var on the root file system is the same disk: show it once.
		var fsid uint64
		if fi, err := os.Stat(p.path(m)); err == nil {
			if sys, ok := fi.Sys().(*unix.Stat_t); ok {
				fsid = sys.Dev
			}
		}
		if seen[fsid] {
			continue
		}
		seen[fsid] = true
		s.Disks = append(s.Disks, Disk{Mount: m, Total: st.Blocks * uint64(st.Bsize), Free: st.Bavail * uint64(st.Bsize)})
	}

	s.Temps = p.temps()

	// Network: the byte counters of /proc/net/dev.
	if f, err := os.Open(p.path("proc", "net", "dev")); err == nil {
		rx, tx := map[string]uint64{}, map[string]uint64{}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			name, rest, ok := strings.Cut(sc.Text(), ":")
			name = strings.TrimSpace(name)
			fs := strings.Fields(rest)
			if !ok || name == "lo" || len(fs) < 9 {
				continue
			}
			r, _ := strconv.ParseUint(fs[0], 10, 64)
			t, _ := strconv.ParseUint(fs[8], 10, 64)
			rx[name], tx[name] = r, t
			n := NetRate{Iface: name, RxAll: r, TxAll: t}
			if !first && dt > 0 && r >= p.rx[name] && t >= p.tx[name] {
				n.Rx = float64(r-p.rx[name]) / dt
				n.Tx = float64(t-p.tx[name]) / dt
			}
			s.Net = append(s.Net, n)
		}
		f.Close()
		p.rx, p.tx = rx, tx
		sort.Slice(s.Net, func(i, j int) bool { return s.Net[i].Iface < s.Net[j].Iface })
	}
	return s
}

// temps reads the thermal zones and the hwmon sensors.
func (p *Proc) temps() []Temp {
	var out []Temp
	zones, _ := filepath.Glob(p.path("sys", "class", "thermal", "thermal_zone*"))
	for _, z := range zones {
		if c, ok := readMilli(filepath.Join(z, "temp")); ok {
			out = append(out, Temp{Name: readLine(filepath.Join(z, "type"), filepath.Base(z)), C: c})
		}
	}
	inputs, _ := filepath.Glob(p.path("sys", "class", "hwmon", "hwmon*", "temp*_input"))
	for _, in := range inputs {
		c, ok := readMilli(in)
		if !ok {
			continue
		}
		dir := filepath.Dir(in)
		chip := readLine(filepath.Join(dir, "name"), filepath.Base(dir))
		label := readLine(strings.TrimSuffix(in, "_input")+"_label", strings.TrimSuffix(filepath.Base(in), "_input"))
		out = append(out, Temp{Name: chip + " " + label, C: c})
	}
	return out
}

// readMilli reads a value in thousandths from a sysfs file.
//
//   - path: the file.
func readMilli(path string) (float64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	return v / 1000, err == nil
}

// readLine reads the first line of a file, or returns def.
//
//   - path: the file.
//   - def: the value if the file cannot be read.
func readLine(path, def string) string {
	b, err := os.ReadFile(path)
	if s := strings.TrimSpace(string(b)); err == nil && s != "" {
		return s
	}
	return def
}

// history keeps the last values of a series for a graph.
type history struct {
	vals []float64
	size int
}

// add appends a value and drops the oldest one past the size.
//
//   - v: the value.
func (h *history) add(v float64) {
	h.vals = append(h.vals, v)
	if len(h.vals) > h.size {
		h.vals = h.vals[len(h.vals)-h.size:]
	}
}
