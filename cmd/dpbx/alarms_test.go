package main

import (
	"encoding/json"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/system/backup"
	"github.com/D-Modem/pbx/system/web"
)

// TestAlarmsConfig checks the "alarms" object and the checks that it
// gives.
func TestAlarmsConfig(t *testing.T) {
	for _, bad := range []*alarmsConfig{{Off: []string{"ups"}}, {Every: -1}} {
		if bad.validate() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
	cfg := &fileConfig{
		Alarms: &alarmsConfig{Off: []string{"clock"}, Disk: []string{"/srv"}},
		Store:  &storeConfig{Database: "sqlite", DSN: "file:/var/db/dpbx/pbx.db?_fk=1"},
		Backup: &backup.Config{Dir: "/backup"},
		Web:    &web.Config{TLSCert: "/etc/dpbx/web.pem"},
		SIP:    json.RawMessage(`{"websocket":[{"addr":"0.0.0.0:8089","tls_cert":"/etc/dpbx/ws.pem"}]}`),
	}
	d, err := newDiagnostics(cfg, nil, nil, nil, nil, metrics.New(metrics.Sources{}), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	names := d.monitor.Names()
	if slices.Contains(names, "clock") || !slices.Contains(names, "backup") || slices.Contains(names, "registrations") {
		t.Errorf("checks = %v", names)
	}
	if p := diskPaths(cfg, cfg.Alarms); !slices.Equal(p, []string{"/", "/var/spool/dpbx", "/var/lib/dpbx", "/var/db/dpbx", "/backup", "/srv"}) {
		t.Errorf("disk paths = %v", p)
	}
	if c := certFiles(cfg); len(c) != 2 || c[1].Path != "/etc/dpbx/ws.pem" {
		t.Errorf("cert files = %+v", c)
	}
}
