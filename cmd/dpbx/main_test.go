package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/store"
)

// TestPrintModules checks that the built-in modules are in the list.
func TestPrintModules(t *testing.T) {
	var b strings.Builder
	printModules(&b)
	if !strings.Contains(b.String(), "app.echo") {
		t.Fatalf("app.echo is not in the list:\n%s", b.String())
	}
}

// TestRunMigrate makes a new SQLite database twice.
func TestRunMigrate(t *testing.T) {
	dsn := t.TempDir() + "/dpbx.db"
	for range 2 {
		if err := runMigrate("sqlite", dsn); err != nil {
			t.Fatal(err)
		}
	}
}

// TestServeExample loads the example configuration on a free port and
// stops.
func TestServeExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SIP = []byte(`{"addr": "127.0.0.1:0", "users": {"201": "x"}}`)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err != nil {
		t.Fatal(err)
	}
}

// TestServeBadConfig checks that an unknown field is an error.
func TestServeBadConfig(t *testing.T) {
	cfg := &fileConfig{SIP: []byte(`{"adr": "127.0.0.1:0"}`)}
	if err := serve(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err == nil {
		t.Fatal("no error for an unknown field")
	}
}

// TestServeStore loads users, a trunk and routes from a SQLite store
// and adds them to the file configuration.
func TestServeStore(t *testing.T) {
	ctx := context.Background()
	dsn := t.TempDir() + "/dpbx.db"
	if err := runMigrate("sqlite", dsn); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := s.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddExtension(ctx, tenant, store.Extension{Number: "203", SIPUser: "203", SIPSecret: "pw", Enabled: true})
	if err == nil {
		_, err = s.AddTrunk(ctx, tenant, store.Trunk{Name: "pstn", Host: "192.0.2.1", Codecs: []string{"PCMU"}, Enabled: true})
	}
	if err == nil {
		_, err = s.AddRoute(ctx, tenant, store.Route{Direction: store.DirectionIncoming, Pattern: "15552234567", App: "app.dial", Args: []string{"sip:203"}, Enabled: true})
	}
	s.Close()
	if err != nil {
		t.Fatal(err)
	}

	cfg := &fileConfig{
		SIP:    []byte(`{"addr": "127.0.0.1:0", "users": {"201": "x"}}`),
		Routes: map[string]core.Target{"600": {App: "app.echo"}},
		Store:  &storeConfig{Database: "sqlite", DSN: dsn},
	}
	n, err := loadStore(ctx, cfg)
	if err != nil || n != 3 {
		t.Fatalf("loadStore = %d, %v; want 3 entries", n, err)
	}
	var sc sip.Config
	if err := json.Unmarshal(cfg.SIP, &sc); err != nil {
		t.Fatal(err)
	}
	if sc.Users["201"] != "x" || sc.Users["203"] != "pw" || sc.Trunks["pstn"].Host != "192.0.2.1" {
		t.Errorf("sip config %+v", sc)
	}
	if cfg.Incoming["15552234567"].App != "app.dial" || cfg.Routes["600"].App != "app.echo" {
		t.Errorf("routes %v, incoming %v", cfg.Routes, cfg.Incoming)
	}

	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if err := serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil); err != nil {
		t.Fatal(err)
	}
}

// fakeChannel records a Reconfigure call.
type fakeChannel struct {
	users  map[string]string
	trunks map[string]sip.TrunkConfig
}

// Reconfigure records the users and the trunks.
func (f *fakeChannel) Reconfigure(users map[string]string, trunks map[string]sip.TrunkConfig) error {
	f.users, f.trunks = users, trunks
	return nil
}

// TestApply reads a changed configuration and applies its users,
// trunks and routes.
func TestApply(t *testing.T) {
	dp, err := core.NewDialplan(map[string]core.Target{"600": {App: "app.echo"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dp.Close()
	next := &fileConfig{
		SIP:      []byte(`{"users": {"205": "pw"}, "trunks": {"pstn": {"host": "192.0.2.1"}}}`),
		Routes:   map[string]core.Target{"601": {App: "app.echo", Args: []string{"data"}}},
		Incoming: map[string]core.Target{"15552234567": {App: "app.echo"}},
	}
	var fc fakeChannel
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := apply(context.Background(), &fc, dp, func() (*fileConfig, error) { return next, nil }, log); err != nil {
		t.Fatal(err)
	}
	if fc.users["205"] != "pw" || fc.trunks["pstn"].Host != "192.0.2.1" {
		t.Errorf("Reconfigure got %v %v", fc.users, fc.trunks)
	}
	if err := dp.Route(context.Background(), new(moduletest.Call), "600"); !errors.Is(err, core.ErrNoRoute) {
		t.Errorf("600 after the reload: %v, want no route", err)
	}

	bad := &fileConfig{SIP: []byte(`{"user": {}}`)}
	if err := apply(context.Background(), &fc, dp, func() (*fileConfig, error) { return bad, nil }, log); err == nil {
		t.Error("no error for an unknown field")
	}
}
