package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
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
	if err := serve(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
}

// TestServeBadConfig checks that an unknown field is an error.
func TestServeBadConfig(t *testing.T) {
	cfg := &fileConfig{SIP: []byte(`{"adr": "127.0.0.1:0"}`)}
	if err := serve(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Fatal("no error for an unknown field")
	}
}
