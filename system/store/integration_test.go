package store_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/mysql"
	_ "github.com/D-Modem/pbx/system/store/postgres"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
	_ "github.com/D-Modem/pbx/system/store/sqlserver"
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
	for _, tbl := range []string{"pbx_device_pending", "pbx_device_lines", "pbx_devices", "pbx_features", "pbx_online", "pbx_sessions", "pbx_client_numbers", "pbx_cdr", "pbx_routes", "pbx_trunks", "pbx_extensions", "pbx_tenants", "pbx_schema"} {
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

	// The call history: a part of the number, with LIKE and its escape
	// character, and the name of the trunk.
	calls, err := s.ListCalls(ctx, tenant, store.CallFilter{Number: "5552"})
	if err != nil || len(calls) != 1 || calls[0].Trunk != "telnyx" || !calls[0].Answered.IsZero() || calls[0].MOS != 0 {
		t.Fatalf("ListCalls: %+v %v", calls, err)
	}
	if calls, err := s.ListCalls(ctx, tenant, store.CallFilter{Number: "5_5"}); err != nil || len(calls) != 0 {
		t.Fatalf("ListCalls must escape _: %+v %v", calls, err)
	}

	checkTranscripts(t, ctx, s, tenant, now)
	checkAnalytics(t, ctx, s, tenant, now)
	checkBilling(t, ctx, s, tenant, now)

	// The unique index on (tenant_id, name) must refuse a second trunk
	// with the same name.
	if _, err := s.Insert(ctx, "pbx_trunks",
		[]string{"tenant_id", "name", "host", "codecs", "max_calls", "max_calls_hour", "max_spend_day", "modem_safe", "enabled"},
		tenant, "telnyx", "x", "PCMU", 0, 0, int64(0), false, true); err == nil {
		t.Fatal("duplicate trunk name: no error")
	}

	checkConfig(t, ctx, s)
	checkDump(t, ctx, s)
}

// checkBilling reads the calls that billing rates: answered, and not
// from a trunk. The calls of checkBackend and checkTranscripts are in
// the table too.
func checkBilling(t *testing.T, ctx context.Context, s *store.Store, tenant int64, now time.Time) {
	cols := []string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "peer", "disposition", "cause", "mode", "bytes_in", "bytes_out", "account"}
	if _, err := s.Insert(ctx, "pbx_cdr", cols, tenant, "b1", now, now, now.Add(90*time.Second), "201", "915551234567", "sip:+15551234567@pstn", "answered", 16, "voice", int64(0), int64(0), "4711"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Insert(ctx, "pbx_cdr", cols, tenant, "b2", now, nil, nil, "201", "915550000000", nil, "no-answer", 19, "voice", int64(0), int64(0), nil); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := s.BillCalls(ctx, tenant, now.Add(-time.Hour), now.Add(time.Hour), func(b store.BillCall) error {
		got = append(got, b.Src+" "+b.Peer+" "+b.Account+" "+b.Ended.Sub(b.Answered).String())
		return nil
	})
	if want := "7770001 sip:202  1m0s|201 sip:+15551234567@pstn 4711 1m30s"; err != nil || strings.Join(got, "|") != want {
		t.Fatalf("BillCalls: %q %v, want %q", got, err, want)
	}
}

// checkDump dumps the database, loads the dump back over the rows,
// and checks that a second dump is the same and that new rows get new
// ids.
func checkDump(t *testing.T, ctx context.Context, s *store.Store) {
	tables := store.Schema(store.Migrations)
	var first bytes.Buffer
	n, err := s.Dump(ctx, &first, tables)
	if err != nil || n < 5 {
		t.Fatalf("Dump: %d rows, %v", n, err)
	}
	if _, err := s.Load(ctx, bytes.NewReader(first.Bytes()), tables, false); !errors.Is(err, store.ErrNotEmpty) {
		t.Fatalf("Load into rows: %v", err)
	}
	if got, err := s.Load(ctx, bytes.NewReader(first.Bytes()), tables, true); err != nil || got != n {
		t.Fatalf("Load: %d rows, %v; want %d", got, err, n)
	}
	var second bytes.Buffer
	if _, err := s.Dump(ctx, &second, tables); err != nil {
		t.Fatal(err)
	}
	// The first lines are the headers, with the time of each dump.
	_, a, _ := bytes.Cut(first.Bytes(), []byte("\n"))
	_, b, _ := bytes.Cut(second.Bytes(), []byte("\n"))
	if !bytes.Equal(a, b) {
		t.Fatalf("the dumps are not the same:\n%s\n---\n%s", a, b)
	}
	tenant, err := s.Tenant(ctx, "after-restore", true)
	if err != nil {
		t.Fatal(err)
	}
	var max int64
	if err := s.QueryRow(ctx, "SELECT MAX(id) FROM pbx_tenants WHERE id <> ?", tenant).Scan(&max); err != nil || tenant <= max {
		t.Fatalf("new tenant id %d after the restore, the largest before is %d (%v)", tenant, max, err)
	}
	if _, err := s.Load(ctx, strings.NewReader(`{"format":1,"version":999}`), tables, true); err == nil {
		t.Fatal("Load of a newer schema: no error")
	}
}

// checkConfig writes a configuration with the config API and reads it
// back.
func checkConfig(t *testing.T, ctx context.Context, s *store.Store) {
	tenant, err := s.Tenant(ctx, "config", true)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.Tenant(ctx, "config", false); err != nil || again != tenant {
		t.Fatalf("Tenant again = %d, %v; want %d", again, err, tenant)
	}
	if _, err := s.Tenant(ctx, "none", false); err == nil {
		t.Fatal("no error for a tenant that does not exist")
	}
	for _, e := range []store.Extension{
		{Number: "201", Name: "VG204 port 1", SIPUser: "201", SIPSecret: "pw1", Profile: "cisco-vg204", PIN: "4321", TOTP: "GEZDGNBVGY3TQOJQ", Enabled: true},
		{Number: "202", SIPUser: "202", SIPSecret: "pw2", Enabled: false},
	} {
		if _, err := s.AddExtension(ctx, tenant, e); err != nil {
			t.Fatal(err)
		}
	}
	want := store.Trunk{
		Name: "pstn", Host: "sip.example.net", Transport: "tls", User: "15550001111", AuthUser: "acct",
		Password: "pw", FromUser: "+15550001111", Register: true, Expires: 300,
		Codecs: []string{"PCMU", "PCMA"}, Match: []string{"192.0.2.0/24", "198.51.100.1"},
		Deny: []string{"1900"}, MaxCalls: 4, Context: "from-pstn", Enabled: true,
	}
	if _, err := s.AddTrunk(ctx, tenant, want); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTrunk(ctx, tenant, store.Trunk{Name: "ip", Host: "192.0.2.9", Codecs: []string{"PCMU"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []store.Route{
		{Direction: store.DirectionLocal, Pattern: "_2XX", Priority: 10, App: "app.dial", Args: []string{"sip:${EXTEN}", "30"}, Enabled: true},
		{Direction: store.DirectionLocal, Pattern: "_2XX", Priority: 20, App: "app.echo", Enabled: true},
		{Direction: store.DirectionIncoming, Pattern: "15552234567", Priority: 0, App: "app.dial", Args: []string{"sip:201"}, Enabled: true},
		{Direction: store.DirectionLocal, Pattern: "600", App: "app.echo", Enabled: false},
	} {
		if _, err := s.AddRoute(ctx, tenant, r); err != nil {
			t.Fatal(err)
		}
	}

	cfg, err := s.LoadConfig(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Extensions) != 1 || cfg.Extensions[0].SIPUser != "201" || cfg.Extensions[0].Profile != "cisco-vg204" ||
		cfg.Extensions[0].PIN != "4321" || cfg.Extensions[0].TOTP != "GEZDGNBVGY3TQOJQ" {
		t.Errorf("extensions %+v", cfg.Extensions)
	}
	if len(cfg.Trunks) != 2 {
		t.Fatalf("%d trunks, want 2", len(cfg.Trunks))
	}
	got := cfg.Trunks[1] // in name order: "ip", "pstn"
	got.ID = 0
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("trunk\n got %+v\nwant %+v", got, want)
	}
	if ip := cfg.Trunks[0]; ip.Transport != "" || ip.User != "" || ip.Match != nil || ip.Register || ip.Context != "" {
		t.Errorf("trunk with NULL columns %+v", ip)
	}
	if len(cfg.Routes) != 2 {
		t.Fatalf("routes %+v, want 2", cfg.Routes)
	}
	for _, r := range cfg.Routes {
		if r.Pattern == "_2XX" && (r.App != "app.dial" || fmt.Sprint(r.Args) != "[sip:${EXTEN} 30]") {
			t.Errorf("the route with the lowest priority did not win: %+v", r)
		}
	}

	checkCRUD(t, ctx, s, tenant)
}

// checkCRUD lists, changes and removes rows with the config API.
func checkCRUD(t *testing.T, ctx context.Context, s *store.Store, tenant int64) {
	exts, err := s.ListExtensions(ctx, tenant)
	if err != nil || len(exts) != 2 {
		t.Fatalf("ListExtensions = %d, %v; want 2 with the disabled one", len(exts), err)
	}
	e := exts[1] // 202, disabled
	e.Enabled, e.Name = true, "DECT handset"
	if err := s.UpdateExtension(ctx, tenant, e); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateExtension(ctx, tenant, e); err != nil {
		t.Fatalf("an update with no change: %v", err)
	}
	if err := s.UpdateExtension(ctx, tenant+1000, e); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update in another tenant: %v, want ErrNotFound", err)
	}
	cfg, err := s.LoadConfig(ctx, tenant)
	if err != nil || len(cfg.Extensions) != 2 || cfg.Extensions[1].Name != "DECT handset" {
		t.Fatalf("after the update: %+v %v", cfg, err)
	}

	trunks, err := s.ListTrunks(ctx, tenant)
	if err != nil || len(trunks) != 2 {
		t.Fatalf("ListTrunks = %d, %v", len(trunks), err)
	}
	tr := trunks[0]
	tr.Transport, tr.Match = "tcp", []string{"203.0.113.0/24"}
	if err := s.UpdateTrunk(ctx, tenant, tr); err != nil {
		t.Fatal(err)
	}

	routes, err := s.ListRoutes(ctx, tenant)
	if err != nil || len(routes) != 4 {
		t.Fatalf("ListRoutes = %d, %v; want 4", len(routes), err)
	}
	r := routes[0]
	r.Args = []string{"sip:${EXTEN}", "45"}
	if err := s.UpdateRoute(ctx, tenant, r); err != nil {
		t.Fatal(err)
	}
	for _, rt := range routes[1:] {
		if err := s.DeleteRoute(ctx, tenant, rt.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteRoute(ctx, tenant, routes[1].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete: %v, want ErrNotFound", err)
	}
	if err := s.DeleteExtension(ctx, tenant, e.ID); err != nil {
		t.Fatal(err)
	}

	cfg, err = s.LoadConfig(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Routes) != 1 || fmt.Sprint(cfg.Routes[0].Args) != "[sip:${EXTEN} 45]" {
		t.Errorf("routes %+v", cfg.Routes)
	}
	if len(cfg.Extensions) != 1 {
		t.Errorf("extensions %+v", cfg.Extensions)
	}
	if cfg.Trunks[0].Transport != "tcp" || fmt.Sprint(cfg.Trunks[0].Match) != "[203.0.113.0/24]" {
		t.Errorf("trunk %+v", cfg.Trunks[0])
	}
}

// checkTranscripts writes a call record with a recording, and checks
// the queries of the transcript worker and of the history.
func checkTranscripts(t *testing.T, ctx context.Context, s *store.Store, tenant int64, now time.Time) {
	id, err := s.Insert(ctx, "pbx_cdr",
		[]string{"tenant_id", "call_id", "started", "answered", "ended", "src", "dst", "peer", "disposition", "cause", "mode", "bytes_in", "bytes_out", "recording"},
		tenant, "c2", now, now, now.Add(time.Minute), "7770001", "7770002", "sip:202", "answered", 16, "voice", int64(0), int64(0), "/rec/c2.wav")
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.PendingRecordings(ctx, tenant, now.Add(-time.Hour), 10)
	if err != nil || len(p) != 1 || p[0].ID != id || p[0].Peer != "sip:202" || p[0].Recording != "/rec/c2.wav" || !p[0].Ended.Equal(now.Add(time.Minute)) {
		t.Fatalf("PendingRecordings: %+v %v", p, err)
	}
	if _, _, err := s.CallTranscript(ctx, tenant, id, ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("CallTranscript before: %v", err)
	}
	if err := s.SetTranscript(ctx, id, "done", "[00:01] 7770001: Hello.", "A test call."); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PendingRecordings(ctx, tenant, now.Add(-time.Hour), 10); err != nil || len(p) != 0 {
		t.Fatalf("PendingRecordings after: %+v %v", p, err)
	}
	text, sum, err := s.CallTranscript(ctx, tenant, id, "202")
	if err != nil || text != "[00:01] 7770001: Hello." || sum != "A test call." {
		t.Fatalf("CallTranscript: %q %q %v", text, sum, err)
	}
	calls, err := s.ListCalls(ctx, tenant, store.CallFilter{Number: "777", Transcripts: true})
	if err != nil || len(calls) != 1 || calls[0].Summary != "A test call." || calls[0].TranscriptState != "done" {
		t.Fatalf("ListCalls with transcripts: %+v %v", calls, err)
	}
}

// checkAnalytics checks the queries of the analytics worker and of the
// reports on the call record of checkTranscripts.
func checkAnalytics(t *testing.T, ctx context.Context, s *store.Store, tenant int64, now time.Time) {
	p, err := s.PendingAnalyses(ctx, tenant, now.Add(-time.Hour), 10)
	if err != nil || len(p) != 1 || p[0].CallID != "c2" || p[0].Src != "7770001" || p[0].Transcript != "[00:01] 7770001: Hello." {
		t.Fatalf("PendingAnalyses: %+v %v", p, err)
	}
	if rows, err := s.ListCalls(ctx, tenant, store.CallFilter{ID: p[0].ID}); err != nil || len(rows) != 1 || rows[0].CallID != "c2" {
		t.Fatalf("ListCalls by id: %+v %v", rows, err)
	}
	sent, talk := -40, int64(1500)
	a := store.Analysis{State: "done", Sentiment: &sent, TalkCaller: &talk, TalkAgent: &talk, Overtalk: new(int64), Silence: new(int64),
		Keywords: map[string]int{"cancel": 2}, Topics: []string{"billing", "refund"}}
	if err := s.SetAnalysis(ctx, p[0].ID, a); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PendingAnalyses(ctx, tenant, now.Add(-time.Hour), 10); err != nil || len(p) != 0 {
		t.Fatalf("PendingAnalyses after: %+v %v", p, err)
	}
	calls, err := s.AnalyzedCalls(ctx, tenant, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(calls) != 1 {
		t.Fatalf("AnalyzedCalls: %+v %v", calls, err)
	}
	c := calls[0]
	if c.Peer != "sip:202" || c.Summary != "A test call." || *c.Sentiment != -40 || c.CallerSentiment != nil || *c.TalkCaller != 1500 ||
		c.Keywords["cancel"] != 2 || fmt.Sprint(c.Topics) != "[billing refund]" {
		t.Fatalf("AnalyzedCall %+v", c)
	}
}
