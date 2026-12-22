package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/D-Modem/pbx/store"
	_ "github.com/D-Modem/pbx/store/mysql"
	_ "github.com/D-Modem/pbx/store/postgres"
	_ "github.com/D-Modem/pbx/store/sqlite"
	_ "github.com/D-Modem/pbx/store/sqlserver"
)

// backends returns the databases to test: SQLite in memory always, and
// each server whose DSN is in the environment. CI sets them
// (.github/workflows/store.yml).
func backends() map[string]string {
	out := map[string]string{"sqlite": "file:memdb?mode=memory&cache=shared"}
	for name, env := range map[string]string{
		"mysql":     "DPBX_TEST_MYSQL",
		"mariadb":   "DPBX_TEST_MARIADB",
		"postgres":  "DPBX_TEST_POSTGRES",
		"sqlserver": "DPBX_TEST_SQLSERVER",
	} {
		if dsn := os.Getenv(env); dsn != "" {
			out[name] = dsn
		}
	}
	return out
}

// TestBackends runs the same checks on each database.
func TestBackends(t *testing.T) {
	for name, dsn := range backends() {
		t.Run(name, func(t *testing.T) { checkBackend(t, name, dsn) })
	}
}

// checkBackend migrates a database and writes and reads rows with each
// column type that the schema uses.
//
//   - name: the database name for store.Open.
//   - dsn: its DSN.
func checkBackend(t *testing.T, name, dsn string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := store.Open(ctx, name, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Start with no D-PBX tables, so that a test can run again.
	for _, tbl := range []string{"pbx_cdr", "pbx_routes", "pbx_trunks", "pbx_extensions", "pbx_tenants", "pbx_schema"} {
		if _, err := s.DB.ExecContext(ctx, "DROP TABLE IF EXISTS "+s.Dialect.Quote(tbl)); err != nil {
			t.Fatal(err)
		}
	}

	// Two runs: the second must do nothing.
	for range 2 {
		if err := s.Migrate(ctx, store.Migrations); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := s.Version(ctx); err != nil || v != len(store.Migrations) {
		t.Fatalf("Version = %d, %v; want %d", v, err, len(store.Migrations))
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	tenant, err := s.Insert(ctx, "pbx_tenants", []string{"name", "created"}, "home", now)
	if err != nil {
		t.Fatal(err)
	}
	trunk, err := s.Insert(ctx, "pbx_trunks",
		[]string{"tenant_id", "name", "host", "username", "secret", "codecs", "max_calls", "max_calls_hour", "max_spend_day", "modem_safe", "enabled"},
		tenant, "telnyx", "sip.telnyx.com", nil, nil, "PCMU", 4, 30, int64(5_000_000_000), true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Insert(ctx, "pbx_cdr",
		[]string{"tenant_id", "call_id", "started", "answered", "src", "dst", "trunk_id", "disposition", "cause", "mode", "modem_standard", "rate_down", "rate_up", "bytes_in", "bytes_out"},
		tenant, "c1", now, nil, "5551000", "5552000", trunk, "answered", 16, "data", "V.92", 52000, 31200, int64(1<<40), int64(0)); err != nil {
		t.Fatal(err)
	}

	var (
		started  time.Time
		answered *time.Time
		std      string
		spend    int64
		safe     bool
		user     *string
	)
	err = s.QueryRow(ctx, `SELECT c.started, c.answered, c.modem_standard, t.max_spend_day, t.modem_safe, t.username
		FROM pbx_cdr c JOIN pbx_trunks t ON t.id = c.trunk_id WHERE c.call_id = ?`, "c1").
		Scan(&started, &answered, &std, &spend, &safe, &user)
	if err != nil {
		t.Fatal(err)
	}
	if !started.Equal(now) || answered != nil || std != "V.92" || spend != 5_000_000_000 || !safe || user != nil {
		t.Fatalf("read back: started=%v answered=%v std=%q spend=%d safe=%v user=%v", started, answered, std, spend, safe, user)
	}

	// The unique index on (tenant_id, name) must refuse a second trunk
	// with the same name.
	if _, err := s.Insert(ctx, "pbx_trunks",
		[]string{"tenant_id", "name", "host", "codecs", "max_calls", "max_calls_hour", "max_spend_day", "modem_safe", "enabled"},
		tenant, "telnyx", "x", "PCMU", 0, 0, int64(0), false, true); err == nil {
		t.Fatal("duplicate trunk name: no error")
	}
}
