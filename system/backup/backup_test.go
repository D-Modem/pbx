package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// testStore opens a new SQLite database in memory with the schema.
func testStore(t testing.TB, name string) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, "sqlite", "file:"+name+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	return s
}

// writeFiles makes files under dir, with the contents by relative path.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o640); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRoundTrip makes a backup and restores it into a new database and
// a new folder.
func TestRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := testStore(t, t.Name()+"src")
	tenant, err := src.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.AddExtension(ctx, tenant, store.Extension{Number: "201", SIPUser: "201", SIPSecret: "pw", PIN: "4321", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	spool := filepath.Join(dir, "spool")
	writeFiles(t, spool, map[string]string{"voicemail/201/msg1.wav": "RIFF1", "wakeup.json": "[]", "recordings/big.wav": "RIFF2"})
	cfg := filepath.Join(dir, "dpbx.json")
	writeFiles(t, dir, map[string]string{"dpbx.json": `{"sip":{}}`})

	var buf bytes.Buffer
	m, err := Write(ctx, &buf, Options{Config: cfg, Store: src, Paths: []string{spool, filepath.Join(dir, "missing")}, Exclude: []string{filepath.Join(spool, "recordings")}})
	if err != nil {
		t.Fatal(err)
	}
	if !m.Config || m.Store != "sqlite" || m.Rows != 2 || m.Files != 2 {
		t.Fatalf("manifest %+v", m)
	}

	dst := testStore(t, t.Name()+"dst")
	root := t.TempDir()
	res, err := Restore(ctx, bytes.NewReader(buf.Bytes()), RestoreOptions{Config: cfg, Store: dst, Files: true, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if res.Config != cfg+".restored" || res.Rows != 2 || res.Files != 2 || res.Skipped != 0 {
		t.Fatalf("restored %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(root, spool, "voicemail/201/msg1.wav")); string(b) != "RIFF1" {
		t.Errorf("voicemail file %q", b)
	}
	if _, err := os.Stat(filepath.Join(root, spool, "recordings/big.wav")); err == nil {
		t.Error("the excluded file is in the backup")
	}
	exts, err := dst.ListExtensions(ctx, tenant)
	if err != nil || len(exts) != 1 || exts[0].PIN != "4321" {
		t.Fatalf("extensions %+v %v", exts, err)
	}

	// Again: the files are there, and the database has rows.
	if _, err := Restore(ctx, bytes.NewReader(buf.Bytes()), RestoreOptions{Store: dst}); !errors.Is(err, store.ErrNotEmpty) {
		t.Errorf("restore into rows: %v", err)
	}
	res, err = Restore(ctx, bytes.NewReader(buf.Bytes()), RestoreOptions{Store: dst, Replace: true, Files: true, Root: root})
	if err != nil || res.Files != 0 || res.Skipped != 2 {
		t.Errorf("second restore %+v %v", res, err)
	}
}

// TestRestoreRefuses checks that a changed archive cannot write
// outside the paths of its manifest, and that other files are refused.
func TestRestoreRefuses(t *testing.T) {
	for name, entry := range map[string]tar.Header{
		"outside": {Name: "files/etc/passwd", Typeflag: tar.TypeReg},
		"dotdot":  {Name: "files/var/spool/dpbx/../../../etc/passwd", Typeflag: tar.TypeReg},
		"link":    {Name: "files/var/spool/dpbx/x", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
	} {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		addBytes(tw, manifestName, []byte(`{"format":1,"paths":["/var/spool/dpbx"]}`), entry.ModTime)
		entry.Mode = 0o600
		tw.WriteHeader(&entry)
		tw.Close()
		gz.Close()
		_, err := Restore(context.Background(), &buf, RestoreOptions{Files: true, Root: t.TempDir()})
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// A backup that names "/" as its path, with Allow.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	addBytes(tw, manifestName, []byte(`{"format":1,"paths":["/"]}`), time.Time{})
	addBytes(tw, "files/etc/cron.d/x", []byte("x"), time.Time{})
	tw.Close()
	gz.Close()
	if _, err := Restore(context.Background(), &buf, RestoreOptions{Files: true, Root: t.TempDir(), Allow: DefaultPaths}); err == nil {
		t.Error("a path outside Allow: no error")
	}
	if _, err := Restore(context.Background(), strings.NewReader("not gzip"), RestoreOptions{}); err == nil {
		t.Error("not gzip: no error")
	}
}

// TestSave checks the names of the automatic backups and that the
// oldest go.
func TestSave(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"dpbx-20260101-000000.tar.gz": "", "dpbx-20260102-000000.tar.gz": "", "dpbx-20260103-000000.tar.gz": "", "other.txt": "",
	})
	name, _, err := Save(context.Background(), dir, 2, Options{})
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != 3 || got[0] != "dpbx-20260103-000000.tar.gz" || got[1] != filepath.Base(name) || got[2] != "other.txt" {
		t.Errorf("files after Save: %v", got)
	}
	if st, _ := os.Stat(name); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
}

// BenchmarkDumpLoad measures a backup and a restore of 10,000 call
// records, the largest table.
func BenchmarkDumpLoad(b *testing.B) {
	ctx := context.Background()
	src, dst := testStore(b, "bsrc"), testStore(b, "bdst")
	tenant, _ := src.Tenant(ctx, "default", true)
	now := time.Now()
	for i := range 10000 {
		if _, err := src.Insert(ctx, "pbx_cdr", []string{"tenant_id", "call_id", "started", "src", "dst", "disposition", "cause", "mode", "rate_down", "rate_up", "bytes_in", "bytes_out"},
			tenant, "c"+strconv.Itoa(i), now, "201", "5551234", "answered", 16, "voice", 0, 0, int64(0), int64(0)); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for b.Loop() {
		var buf bytes.Buffer
		if _, err := Write(ctx, &buf, Options{Store: src}); err != nil {
			b.Fatal(err)
		}
		if _, err := Restore(ctx, &buf, RestoreOptions{Store: dst, Replace: true}); err != nil {
			b.Fatal(err)
		}
	}
}
