package main

import (
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	fxsch "github.com/D-Modem/pbx/modules/fxs"
	h323ch "github.com/D-Modem/pbx/modules/h323"
	mgcpch "github.com/D-Modem/pbx/modules/mgcp"
	r2ch "github.com/D-Modem/pbx/modules/r2"
	sccpch "github.com/D-Modem/pbx/modules/sccp"
	unistimch "github.com/D-Modem/pbx/modules/unistim"
	"github.com/D-Modem/pbx/system/store"
)

// TestDialplanContexts checks that the file routes, the file contexts
// and the store routes go to the right contexts, and that the merge
// does not change the maps of the file.
func TestDialplanContexts(t *testing.T) {
	jail := map[string]core.Target{"_X.": {App: "app.goto", Args: []string{"local"}}}
	cfg := &fileConfig{
		Routes:   map[string]core.Target{"600": {App: "app.echo"}},
		Contexts: map[string]core.Context{"jail": {Routes: jail}, core.ContextLocal: {Include: []string{"jail"}}},
	}
	mergeRoutes(cfg, []store.Route{
		{Direction: store.DirectionIncoming, Pattern: "15552234567", App: "app.echo"},
		{Direction: "jail", Pattern: "0", App: "app.echo"},
	})
	if len(jail) != 1 {
		t.Error("mergeRoutes changed the routes map of the file")
	}
	cs := dialplanContexts(cfg)
	local, incoming := cs[core.ContextLocal], cs[core.ContextIncoming]
	if _, ok := local.Routes["600"]; !ok || len(local.Include) != 1 {
		t.Errorf("local: %+v", local)
	}
	if _, ok := incoming.Routes["15552234567"]; !ok {
		t.Errorf("incoming: %+v", incoming)
	}
	if len(cs["jail"].Routes) != 2 {
		t.Errorf("jail: %+v", cs["jail"])
	}
	if _, err := core.NewDialplanContexts(cs, nil); err != nil {
		t.Error(err)
	}
}

// TestLogins checks the merge of the store PINs and the check of the
// logins.
func TestLogins(t *testing.T) {
	cfg := &fileConfig{Logins: map[string]module.Credentials{"201": {PIN: "1111"}}}
	mergeLogins(cfg, []store.Extension{{Number: "202", PIN: "2222", TOTP: "GEZDGNBV"}, {Number: "203"}})
	if len(cfg.Logins) != 2 || cfg.Logins["202"].TOTP != "GEZDGNBV" {
		t.Errorf("logins %+v", cfg.Logins)
	}
	if err := checkLogins(cfg.Logins); err != nil {
		t.Error(err)
	}
	for _, bad := range []module.Credentials{{PIN: "12a4"}, {TOTP: "not base32!"}} {
		if checkLogins(map[string]module.Credentials{"1": bad}) == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
}

// TestJailExample loads the examples of contexts and builds their
// dialplans.
func TestJailExample(t *testing.T) {
	for _, f := range []string{"dpbx-jail.json", "dpbx-testlines.json", "dpbx-time.json", "dpbx-scripts.json", "dpbx-features.json", "dpbx-voicemail.json", "dpbx-cdr.json", "dpbx-conference.json", "dpbx-queues.json", "dpbx-timecond.json", "dpbx-tenants.json"} {
		t.Run(f, func(t *testing.T) { checkExample(t, "../../examples/"+f) })
	}
}

// checkExample loads an example file and builds its dialplan.
func checkExample(t *testing.T, path string) {
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLogins(cfg.Logins); err != nil {
		t.Fatal(err)
	}
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	sw.SetDirectory(directory(cfg.Logins))
	// The worker listens on its socket: use a socket of the test.
	if _, ok := cfg.Apps["app.worker"]; ok {
		cfg.Apps["app.worker"] = json.RawMessage(`{"socket":"` + t.TempDir() + `/bus.sock"}`)
	}
	// The script apps open their directory: use the example scripts.
	for _, id := range []string{"app.starlark", "app.lua"} {
		if _, ok := cfg.Apps[id]; ok {
			cfg.Apps[id] = json.RawMessage(`{"dir":"../../examples/scripts"}`)
		}
	}
	dp, err := core.NewDialplanContexts(dialplanContexts(cfg), func(id string) module.Host { return sw.Host(id, jsonDecoder(cfg.Apps[id])) })
	if err != nil {
		t.Fatal(err)
	}
	dp.Close()
}

// TestIAXExample loads the IAX2 example and its channel.
func TestIAXExample(t *testing.T) {
	checkExample(t, "../../examples/dpbx-iax.json")
	cfg, err := readConfig("../../examples/dpbx-iax.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg.IAX = json.RawMessage(`{"addr":"127.0.0.1:0","users":{"301":"x"}}`)
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	r, err := loadIAX(cfg, sw)
	if err != nil || r == nil {
		t.Fatalf("loadIAX: %v %v", r, err)
	}
	module.Close(r.(module.Module))
}

// TestFXSExample loads the analog phone example and its channel.
func TestFXSExample(t *testing.T) {
	checkExample(t, "../../examples/dpbx-fxs.json")
	cfg, err := readConfig("../../examples/dpbx-fxs.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FXS == nil || len(cfg.FXS.Lines) != 3 {
		t.Fatalf("fxs: %+v", cfg.FXS)
	}
	if _, err := fxsch.New(*cfg.FXS, nil); err != nil {
		t.Fatal(err)
	}
}

// TestR2Example loads the R2 trunk example and its channel.
func TestR2Example(t *testing.T) {
	checkExample(t, "../../examples/dpbx-r2.json")
	cfg, err := readConfig("../../examples/dpbx-r2.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.R2 == nil || len(cfg.R2.Spans) != 1 {
		t.Fatalf("r2: %+v", cfg.R2)
	}
	if _, err := r2ch.New(*cfg.R2, nil); err != nil {
		t.Fatal(err)
	}
}

// TestUNISTIMExample loads the UNISTIM phone example and its channel.
func TestUNISTIMExample(t *testing.T) {
	checkExample(t, "../../examples/dpbx-unistim.json")
	cfg, err := readConfig("../../examples/dpbx-unistim.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UNISTIM == nil || len(cfg.UNISTIM.Phones) != 2 {
		t.Fatalf("unistim: %+v", cfg.UNISTIM)
	}
	if _, err := unistimch.New(*cfg.UNISTIM, nil); err != nil {
		t.Fatal(err)
	}
}

// TestSCCPExample loads the SCCP phone example and its channel.
func TestSCCPExample(t *testing.T) {
	checkExample(t, "../../examples/dpbx-sccp.json")
	cfg, err := readConfig("../../examples/dpbx-sccp.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SCCP == nil || len(cfg.SCCP.Devices) != 2 {
		t.Fatalf("sccp: %+v", cfg.SCCP)
	}
	if _, err := sccpch.New(*cfg.SCCP, nil); err != nil {
		t.Fatal(err)
	}
}

// TestMGCPExample loads the MGCP gateway example and its channel.
func TestMGCPExample(t *testing.T) {
	checkExample(t, "../../examples/dpbx-mgcp.json")
	cfg, err := readConfig("../../examples/dpbx-mgcp.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MGCP == nil || len(cfg.MGCP.Gateways) != 2 {
		t.Fatalf("mgcp: %+v", cfg.MGCP)
	}
	if _, err := mgcpch.New(*cfg.MGCP, nil); err != nil {
		t.Fatal(err)
	}
}

// TestH323Example loads the H.323 example and its channel.
func TestH323Example(t *testing.T) {
	checkExample(t, "../../examples/dpbx-h323.json")
	cfg, err := readConfig("../../examples/dpbx-h323.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.H323 == nil || len(cfg.H323.Endpoints) != 2 {
		t.Fatalf("h323: %+v", cfg.H323)
	}
	if _, err := h323ch.New(*cfg.H323, nil); err != nil {
		t.Fatal(err)
	}
}
