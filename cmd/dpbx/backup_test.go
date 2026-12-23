package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// TestBackupRestore backs up a configuration with a SQLite database and
// a spool folder, removes them all, and restores them from the backup.
func TestBackupRestore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, spool, cfgPath := filepath.Join(dir, "dpbx.db"), filepath.Join(dir, "spool"), filepath.Join(dir, "dpbx.json")
	cfg := fmt.Sprintf(`{"store": {"database": "sqlite", "dsn": %q}, "backup": {"paths": [%q]}}`, db, spool)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(spool, "voicemail"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spool, "voicemail", "m.wav"), []byte("RIFF"), 0o640); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(ctx, "sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := s.Tenant(ctx, "default", true)
	if _, err := s.AddExtension(ctx, tenant, store.Extension{Number: "201", SIPUser: "201", SIPSecret: "pw", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	out := filepath.Join(t.TempDir(), "b.tar.gz")
	var msg strings.Builder
	if err := runBackup(ctx, cfgPath, out, &msg); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.String(), "2 database rows, 1 files") {
		t.Errorf("backup message %q", msg.String())
	}
	if st, err := os.Stat(out); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("backup file: %v %v", st, err)
	}

	// The machine is lost.
	for _, p := range []string{db, spool, cfgPath} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := runRestore(ctx, cfgPath, out, false, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(spool, "voicemail", "m.wav")); err != nil || string(b) != "RIFF" {
		t.Fatalf("spool file: %q %v", b, err)
	}
	s, err = store.Open(ctx, "sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if exts, err := s.ListExtensions(ctx, tenant); err != nil || len(exts) != 1 || exts[0].SIPSecret != "pw" {
		t.Fatalf("extensions after the restore: %+v %v", exts, err)
	}
	// A second restore finds rows and needs -replace.
	if err := runRestore(ctx, cfgPath, out, false, false, io.Discard); err == nil {
		t.Error("restore into rows: no error")
	}
	if err := runRestore(ctx, cfgPath, out, true, false, io.Discard); err != nil {
		t.Errorf("restore with replace: %v", err)
	}
}
