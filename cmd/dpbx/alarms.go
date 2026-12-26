package main

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/service/cluster"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/backup"
	"github.com/D-Modem/pbx/system/health"
	"github.com/D-Modem/pbx/system/notice"
)

// alarmsConfig is the "alarms" object of the configuration file. The
// alarms and the health checks run also with no object.
type alarmsConfig struct {
	Every int      `json:"every"` // the seconds between two runs of the checks; default 30
	Soak  int      `json:"soak"`  // the runs in a row that raise or clear an alarm; default 2
	Disk  []string `json:"disk"`  // more folders for the disk check
	DNS   []string `json:"dns"`   // more names for the DNS check
	Off   []string `json:"off"`   // the checks to turn off, for example "clock"
	// Email sends the alarms by email; nil for none.
	Email *alarm.EmailConfig `json:"email"`
}

// checkNames are the names of the health checks, for "off".
var checkNames = []string{"trunk", "span", "disk", "memory", "clock", "cert", "backup", "dns", "registrations", "cluster"}

// validate checks the "alarms" object; nil is valid.
func (c *alarmsConfig) validate() error {
	if c == nil {
		return nil
	}
	if c.Every < 0 || c.Soak < 0 {
		return fmt.Errorf("alarms: every and soak must not be negative")
	}
	for _, n := range c.Off {
		if !slices.Contains(checkNames, n) {
			return fmt.Errorf("alarms: unknown check %q in off; the checks are %s", n, strings.Join(checkNames, ", "))
		}
	}
	if c.Email != nil {
		return c.Email.Validate()
	}
	return nil
}

// diagnostics are the alarm board and the health checks of a running
// D-PBX.
type diagnostics struct {
	board   *alarm.Board
	monitor *health.Monitor
	every   time.Duration
}

// health returns the last run of each check, for the GUI and the API.
func (d *diagnostics) health() []health.State { return d.monitor.States() }

// newDiagnostics makes the alarm board and the health checks, and
// gives the alarm counts to /metrics. Start them with start.
//
//   - ch: the SIP channel, for the trunks and the registrations.
//   - node: the cluster node; nil for no cluster.
//   - queues: the service levels of the call queues; nil for none.
//   - collector: gets the alarm counts.
func newDiagnostics(cfg *fileConfig, ch module.Module, node *cluster.Node, acme func() *x509.Certificate, queues func() []health.Queue, collector *metrics.Collector, log *slog.Logger) (*diagnostics, error) {
	ac := cfg.Alarms
	if ac == nil {
		ac = &alarmsConfig{}
	}
	if err := ac.validate(); err != nil {
		return nil, err
	}
	d := &diagnostics{board: alarm.New(0), every: time.Duration(cmp.Or(ac.Every, 30)) * time.Second}
	d.board.Notify(func(e alarm.Event) {
		if e.Kind == alarm.Clear || e.Kind == alarm.Ack {
			log.Info("alarm: "+e.Text(), "id", e.Alarm.ID)
			return
		}
		log.Warn("alarm: "+e.Text(), "id", e.Alarm.ID)
	})
	collector.SetAlarms(func() map[string]int {
		c := d.board.Counts()
		out := map[string]int{}
		for _, s := range alarm.Severities {
			out[s.String()] = c[s]
		}
		return out
	})
	var checks []health.Check
	for _, c := range diagnosticChecks(cfg, ac, ch, node, acme, queues) {
		if !slices.Contains(ac.Off, c.Name) {
			checks = append(checks, c)
		}
	}
	d.monitor = health.New(d.board, checks, health.Options{Soak: ac.Soak, Log: log})
	return d, nil
}

// start sends the alarms to the event hub and by email, and runs the
// checks, until ctx ends.
//
//   - hub: the event hub; nil for none.
func (d *diagnostics) start(ctx context.Context, cfg *fileConfig, hub *api.Hub, log *slog.Logger) {
	if hub != nil {
		d.board.Notify(func(e alarm.Event) {
			hub.Event("alarm."+e.Kind, notice.AlarmEvent{Alarm: e.Alarm, From: e.From})
		})
	}
	if ac := cfg.Alarms; ac != nil && ac.Email != nil {
		alarm.Email(ctx, d.board, *ac.Email, log)
	}
	go d.monitor.Run(ctx, d.every)
}

// diagnosticChecks returns the health checks of the configuration.
func diagnosticChecks(cfg *fileConfig, ac *alarmsConfig, ch module.Module, node *cluster.Node, acme func() *x509.Certificate, queues func() []health.Queue) []health.Check {
	sc, _ := ch.(*sip.Channel)
	trunks := func() []sip.TrunkStatus {
		if sc == nil {
			return nil
		}
		return sc.TrunkStatus()
	}
	checks := []health.Check{
		health.Trunks(func() []health.Trunk {
			var out []health.Trunk
			for _, t := range trunks() {
				switch {
				case t.Standby:
				case t.Register:
					out = append(out, health.Trunk{Name: t.Name, Registered: t.Registered, Error: t.Error, Fails: t.Fails})
				case t.Keepalive && !t.UpSince.IsZero():
					// A trunk with no registration (Microsoft Teams, Zoom) is
					// up while it answers the keepalive OPTIONS.
					out = append(out, health.Trunk{Name: t.Name, Registered: t.Up, Error: t.UpError, Keepalive: true})
				}
			}
			return out
		}),
		health.Spans("/proc/dahdi"),
		health.Disk(diskPaths(cfg, ac), health.DiskLevels),
		health.Memory("/proc/meminfo", health.MemoryLevels),
		health.Clock(15 * time.Minute),
		health.Certs(certFiles(cfg), func() []health.CertLeaf {
			if acme == nil {
				return nil
			}
			return []health.CertLeaf{{Name: "ACME", Cert: acme()}}
		}),
	}
	if b := cfg.Backup; b != nil && b.Dir != "" {
		every := cmp.Or(b.Every, 24)
		checks = append(checks, health.Backup(b.Dir, time.Duration(every)*time.Hour))
	}
	checks = append(checks, health.DNS(func() []string {
		names := slices.Clone(ac.DNS)
		for _, t := range trunks() {
			names = append(names, t.Host)
		}
		return names
	}, nil))
	if sc != nil {
		checks = append(checks, health.Registrations(func() int { return len(sc.Registrations()) }, 5))
	}
	if queues != nil {
		checks = append(checks, health.Queues(queues))
	}
	if node != nil {
		checks = append(checks, health.Cluster(func() []health.Node {
			var out []health.Node
			for _, m := range node.Members() {
				if !m.Self {
					out = append(out, health.Node{Name: m.Name, Up: m.Up})
				}
			}
			return out
		}))
	}
	return checks
}

// diskPaths returns the folders of the disk check: the root, the spool
// and data folders, the folder of a SQLite database, the backups, and
// the folders of "alarms". The check leaves out the folders that do
// not exist, and gives one result for each file system.
func diskPaths(cfg *fileConfig, ac *alarmsConfig) []string {
	paths := []string{"/", "/var/spool/dpbx", "/var/lib/dpbx"}
	if s := cfg.Store; s != nil && s.Database == "sqlite" && s.DSN != "" {
		file, _, _ := strings.Cut(strings.TrimPrefix(s.DSN, "file:"), "?")
		paths = append(paths, filepath.Dir(file))
	}
	if b := cfg.Backup; b != nil {
		paths = append(paths, b.Dir)
		if b.Paths != nil {
			paths = append(paths, b.Paths...)
		} else {
			paths = append(paths, backup.DefaultPaths...)
		}
	}
	paths = append(paths, ac.Disk...)
	var out []string
	for _, p := range paths {
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// certFiles returns the certificate files of the configuration: the
// web GUI and the WebSocket sockets of SIP.
func certFiles(cfg *fileConfig) []health.CertFile {
	var out []health.CertFile
	if w := cfg.Web; w != nil && w.TLSCert != "" {
		out = append(out, health.CertFile{Name: "web GUI", Path: w.TLSCert})
	}
	var sc struct {
		WebSocket []sip.WebSocketConfig `json:"websocket"`
	}
	if len(cfg.SIP) > 0 && json.Unmarshal(cfg.SIP, &sc) == nil {
		for _, ws := range sc.WebSocket {
			if ws.TLSCert != "" {
				out = append(out, health.CertFile{Name: "SIP WebSocket " + ws.Addr, Path: ws.TLSCert})
			}
		}
	}
	return out
}
