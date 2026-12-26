package metrics

import (
	"bufio"
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/guard"
)

// ContentType is the media type of the Prometheus text format.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Config is the "metrics" object of the configuration file.
type Config struct {
	// Listen is the address of the HTTP server of /metrics, for example
	// "127.0.0.1:9180".
	Listen string `json:"listen"`
	// Network is the network (from "networks") that the server listens
	// on, usually the management network. Empty: Listen.
	Network string `json:"network"`
	// Allow are the networks that can read the metrics. Empty allows
	// the private networks and the loopback addresses.
	Allow []string `json:"allow"`
	// Token, if set, must be in the request as
	// "Authorization: Bearer TOKEN" (bearer_token in Prometheus).
	Token string `json:"token"`
}

// promWriter writes the Prometheus text format.
type promWriter struct{ w *bufio.Writer }

// family writes the HELP and TYPE lines of a metric.
//
//   - name: the metric name, for example "dpbx_calls_total".
//   - typ: "counter", "gauge" or "histogram".
//   - help: one line that tells what the metric is.
func (p promWriter) family(name, typ, help string) {
	fmt.Fprintf(p.w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

// sample writes one value.
//
//   - labels: name and value pairs, for example "trunk", "pstn".
func (p promWriter) sample(name string, v float64, labels ...string) {
	p.w.WriteString(name)
	if len(labels) > 0 {
		p.w.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				p.w.WriteByte(',')
			}
			p.w.WriteString(labels[i])
			p.w.WriteString(`="`)
			p.w.WriteString(labelEscaper.Replace(labels[i+1]))
			p.w.WriteByte('"')
		}
		p.w.WriteByte('}')
	}
	p.w.WriteByte(' ')
	p.w.WriteString(strconv.FormatFloat(v, 'g', -1, 64))
	p.w.WriteByte('\n')
}

// labelEscaper escapes a label value: backslash, quote and new line.
var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// histogram writes the buckets, the sum and the count of a histogram.
func (p promWriter) histogram(name string, h histogram) {
	var cum uint64
	for i, b := range h.bounds {
		cum += h.counts[i]
		p.sample(name+"_bucket", float64(cum), "le", strconv.FormatFloat(b, 'g', -1, 64))
	}
	p.sample(name+"_bucket", float64(h.n), "le", "+Inf")
	p.sample(name+"_sum", h.sum)
	p.sample(name+"_count", float64(h.n))
}

// sortedKeys returns the keys of a map in a fixed order, so that the
// output does not change from one scrape to the next.
func sortedKeys[K comparable, V any](m map[K]V, less func(a, b K) int) []K {
	return slices.SortedFunc(maps.Keys(m), less)
}

// WriteTo writes all metrics in the Prometheus text format.
func (c *Collector) WriteTo(w io.Writer) (int64, error) {
	cw := &countWriter{w: w}
	p := promWriter{bufio.NewWriter(cw)}
	s := c.Snapshot()

	p.family("dpbx_active_calls", "gauge", "Calls in progress, by origin.")
	for _, o := range []string{OriginTrunk, OriginUser, OriginAnonymous} {
		p.sample("dpbx_active_calls", float64(s.ByOrigin[o]), "origin", o)
	}
	p.family("dpbx_active_trunk_calls", "gauge", "Calls in progress from each trunk.")
	for _, t := range sortedKeys(s.ByTrunk, strings.Compare) {
		p.sample("dpbx_active_trunk_calls", float64(s.ByTrunk[t]), "trunk", t)
	}
	p.family("dpbx_registrations", "gauge", "SIP registrations that did not expire.")
	p.sample("dpbx_registrations", float64(s.Registrations))
	p.family("dpbx_hotdesk_logins", "gauge", "Users that are logged in at shared phones.")
	p.sample("dpbx_hotdesk_logins", float64(s.HotDesks))
	if s.Cluster != nil {
		p.family("dpbx_cluster_node_up", "gauge", "1 if the node of the cluster sends heartbeats.")
		for _, n := range s.Cluster {
			p.sample("dpbx_cluster_node_up", b2f(n.Up), "node", n.Name)
		}
		p.family("dpbx_cluster_node_active", "gauge", "1 if the node of the cluster has the active role.")
		for _, n := range s.Cluster {
			p.sample("dpbx_cluster_node_active", b2f(n.Active), "node", n.Name)
		}
	}

	if s.Sites != nil {
		p.family("dpbx_site_kbps", "gauge", "The bandwidth in kbit/s that the calls of each site use on its WAN link.")
		for _, st := range s.Sites {
			p.sample("dpbx_site_kbps", float64(st.Kbps), "site", st.Name)
		}
		p.family("dpbx_site_limit_kbps", "gauge", "The bandwidth limit in kbit/s of each site; 0 for no limit.")
		for _, st := range s.Sites {
			p.sample("dpbx_site_limit_kbps", float64(st.Limit), "site", st.Name)
		}
		p.family("dpbx_site_legs", "gauge", "The call legs on the WAN link of each site.")
		for _, st := range s.Sites {
			p.sample("dpbx_site_legs", float64(st.Legs), "site", st.Name)
		}
	}

	if c.src.Alarms != nil {
		al := c.src.Alarms()
		p.family("dpbx_alarms", "gauge", "Active alarms, by severity.")
		for _, sev := range sortedKeys(al, strings.Compare) {
			p.sample("dpbx_alarms", float64(al[sev]), "severity", sev)
		}
	}

	p.family("dpbx_queue_waiting", "gauge", "Callers that wait in each queue.")
	for _, q := range s.Queues {
		p.sample("dpbx_queue_waiting", float64(q.Waiting), "queue", q.Name)
	}
	p.family("dpbx_queue_longest_wait_seconds", "gauge", "The wait of the caller that waited longest in each queue.")
	for _, q := range s.Queues {
		p.sample("dpbx_queue_longest_wait_seconds", q.Longest.Seconds(), "queue", q.Name)
	}
	p.family("dpbx_queue_members", "gauge", "Members of each queue, by state.")
	for _, q := range s.Queues {
		p.sample("dpbx_queue_members", float64(q.Members-q.Busy-q.Paused-q.Wrapup), "queue", q.Name, "state", "idle")
		p.sample("dpbx_queue_members", float64(q.Busy), "queue", q.Name, "state", "busy")
		p.sample("dpbx_queue_members", float64(q.Paused), "queue", q.Name, "state", "paused")
		p.sample("dpbx_queue_members", float64(q.Wrapup), "queue", q.Name, "state", "wrapup")
	}
	p.family("dpbx_queue_service_level_percent", "gauge", "The live service level of each queue: the calls in the window that a member answered in time.")
	for _, q := range s.Queues {
		if q.LevelCalls > 0 {
			p.sample("dpbx_queue_service_level_percent", q.Level, "queue", q.Name)
		}
	}
	p.family("dpbx_conference_members", "gauge", "Members of each conference room.")
	for _, r := range s.Conferences {
		p.sample("dpbx_conference_members", float64(r.Members), "room", r.Name)
	}

	c.mu.Lock()
	p.family("dpbx_calls_total", "counter", "Calls that ended, by origin, disposition and mode.")
	for _, k := range sortedKeys(c.calls, func(a, b callKey) int {
		return cmp.Or(strings.Compare(a.origin, b.origin), strings.Compare(a.disposition, b.disposition), strings.Compare(a.mode, b.mode))
	}) {
		p.sample("dpbx_calls_total", float64(c.calls[k]), "origin", k.origin, "disposition", k.disposition, "mode", k.mode)
	}
	p.family("dpbx_trunk_calls_total", "counter", "Calls from each trunk that ended, by disposition.")
	for _, k := range sortedKeys(c.trunks, func(a, b trunkKey) int {
		return cmp.Or(strings.Compare(a.trunk, b.trunk), strings.Compare(a.disposition, b.disposition))
	}) {
		p.sample("dpbx_trunk_calls_total", float64(c.trunks[k]), "trunk", k.trunk, "disposition", k.disposition)
	}
	p.family("dpbx_call_duration_seconds", "histogram", "Talk time of answered calls.")
	p.histogram("dpbx_call_duration_seconds", c.duration)
	p.family("dpbx_call_answer_seconds", "histogram", "Time from the start of a call to its answer.")
	p.histogram("dpbx_call_answer_seconds", c.answer)
	p.family("dpbx_call_mos", "histogram", "Estimated mean opinion score of each leg of a voice call (E-model).")
	p.histogram("dpbx_call_mos", c.mos)
	c.mu.Unlock()

	p.family("dpbx_start_time_seconds", "gauge", "Start time of D-PBX, in seconds since the Unix epoch.")
	p.sample("dpbx_start_time_seconds", float64(c.start.Unix()))
	p.family("go_goroutines", "gauge", "Goroutines that exist now.")
	p.sample("go_goroutines", float64(runtime.NumGoroutine()))
	err := p.w.Flush()
	return cw.n, err
}

// countWriter counts the bytes that it writes, for WriteTo.
type countWriter struct {
	w io.Writer
	n int64
}

// Write writes b and counts it.
func (c *countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// Handler serves the metrics at /metrics. Only the networks of allow
// can read them, and only with the token if it is set.
//
//   - allow: the networks that can read the metrics.
//   - token: the bearer token; empty for none.
func (c *Collector) Handler(allow guard.AllowList, token string) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/metrics":
			http.NotFound(w, r)
			return
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		case !allow.Remote(r.RemoteAddr):
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		case token != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1:
			w.Header().Set("WWW-Authenticate", `Bearer realm="dpbx"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", ContentType)
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodGet {
			_, _ = c.WriteTo(w)
		}
	})
}

// Serve runs the HTTP server of /metrics until ctx ends.
//
//   - cfg: the configuration; Listen must be set.
func (c *Collector) Serve(ctx context.Context, cfg *Config, log *slog.Logger) error {
	allow, err := guard.ParseAllow(cfg.Allow)
	if err != nil {
		return fmt.Errorf("metrics: %w", err)
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("metrics: %w", err)
	}
	srv := &http.Server{Handler: c.Handler(allow, cfg.Token), ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	})
	defer stop()
	log.Info("metrics: serving", "addr", ln.Addr().String())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// b2f returns 1 for true and 0 for false.
func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
