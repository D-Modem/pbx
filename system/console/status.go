package console

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Status is the state of D-PBX from its Prometheus metrics.
type Status struct {
	OK            bool // the metrics were read
	Calls         int  // calls now
	TrunkCalls    int  // calls on trunks now
	Registrations int  // phones that are registered
	Started       time.Time
	Active        bool // the active node of a cluster, or no cluster
	Cluster       bool // the node is in a cluster
	// Alarms are the active alarms of each severity, for example
	// "critical"; nil when D-PBX gives no alarm count.
	Alarms map[string]int
}

// label returns the value of a label of a sample, for example the
// value of severity in `{severity="major"}`.
func label(labels, name string) (string, bool) {
	_, rest, ok := strings.Cut(labels, name+`="`)
	if !ok {
		return "", false
	}
	v, _, ok := strings.Cut(rest, `"`)
	return v, ok
}

// Metrics reads Status from the /metrics page of D-PBX.
type Metrics struct {
	URL    string // for example "http://127.0.0.1:9180/metrics"; empty: no metrics
	Token  string // the bearer token of the metrics, if it has one
	Node   string // the name of this node in a cluster
	Client *http.Client
}

// Read gets the metrics page and returns the status. A Metrics with no
// URL or an error gives a Status with OK false.
//
//   - ctx: the time limit of the request.
func (m Metrics) Read(ctx context.Context) Status {
	if m.URL == "" {
		return Status{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.URL, nil)
	if err != nil {
		return Status{}
	}
	if m.Token != "" {
		req.Header.Set("Authorization", "Bearer "+m.Token)
	}
	cl := m.Client
	if cl == nil {
		cl = &http.Client{Timeout: 3 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		return Status{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Status{}
	}
	return ParseMetrics(io.LimitReader(resp.Body, 4<<20), m.Node)
}

// ParseMetrics reads the values that the console shows from the
// Prometheus text format.
//
//   - r: the text.
//   - node: the name of this node in a cluster, or "".
func ParseMetrics(r io.Reader, node string) Status {
	s := Status{OK: true, Active: true}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		if i < 0 {
			continue
		}
		name, val := line[:i], line[i+1:]
		labels := ""
		if j := strings.IndexByte(name, '{'); j >= 0 {
			name, labels = name[:j], name[j:]
		}
		v, err := strconv.ParseFloat(val, 64)
		if err != nil {
			continue
		}
		switch name {
		case "dpbx_active_calls":
			s.Calls = int(v)
		case "dpbx_active_trunk_calls":
			s.TrunkCalls += int(v)
		case "dpbx_registrations":
			s.Registrations = int(v)
		case "dpbx_start_time_seconds":
			s.Started = time.Unix(int64(v), 0)
		case "dpbx_alarms":
			if s.Alarms == nil {
				s.Alarms = map[string]int{}
			}
			if sev, ok := label(labels, "severity"); ok {
				s.Alarms[sev] = int(v)
			}
		case "dpbx_cluster_node_active":
			// One line for each node of the cluster.
			s.Cluster = true
			if strings.Contains(labels, `node="`+node+`"`) {
				s.Active = v == 1
			}
		}
	}
	return s
}
