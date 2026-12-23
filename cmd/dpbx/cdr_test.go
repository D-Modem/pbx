package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/cdr"
	"github.com/D-Modem/pbx/system/store"
)

// TestOpenCDR writes a record to a CSV file and to SQLite, and checks
// the errors of the "cdr" object.
func TestOpenCDR(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	dir := t.TempDir()
	dsn := "file:" + filepath.Join(dir, "db.sqlite")
	st, err := store.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	st.Close()

	cfg := &fileConfig{Store: &storeConfig{Database: "sqlite", DSN: dsn}}
	if w, err := openCDR(ctx, cfg, log); w != nil || err != nil {
		t.Fatalf("no cdr object: %v %v", w, err)
	}
	cfg.CDR = &cdr.Config{}
	if _, err := openCDR(ctx, cfg, log); err == nil {
		t.Fatal("no error for a cdr object with no sink")
	}
	cfg.CDR.CSV, cfg.CDR.Database = filepath.Join(dir, "cdr.csv"), true
	w, err := openCDR(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	w.RecordCall(module.CallRecord{ID: "c1", Src: "201", Dst: "202", Disposition: module.DispBusy, Cause: 17, Mode: "voice", Started: now, Ended: now})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfg.CDR.CSV)
	if !strings.Contains(string(b), "c1,") {
		t.Fatalf("csv: %s", b)
	}
	st, _ = store.Open(ctx, "sqlite", dsn)
	defer st.Close()
	var n int
	if err := st.QueryRow(ctx, "SELECT COUNT(*) FROM pbx_cdr WHERE call_id = ?", "c1").Scan(&n); err != nil || n != 1 {
		t.Fatalf("database: %d %v", n, err)
	}
}
