package provision

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/network"
	"github.com/D-Modem/pbx/system/store"
	_ "github.com/D-Modem/pbx/system/store/sqlite"
)

// update rewrites the golden files: go test ./provision -update
var update = flag.Bool("update", false, "rewrite the golden files")

// fixture is a store with one DP752 and two handset lines.
type fixture struct {
	s      *store.Store
	srv    *Server
	tenant int64
	dev    store.Device
}

// newFixture makes a SQLite store in memory with a DP752 device whose
// handset 1 is a voice line and handset 2 is a data-safe line.
func newFixture(t testing.TB) *fixture {
	t.Helper()
	ctx := context.Background()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))
	s, err := store.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, err := s.Tenant(ctx, "default", true)
	if err != nil {
		t.Fatal(err)
	}
	var lines []store.DeviceLine
	for i, e := range []store.Extension{
		{Number: "201", Name: "Front desk", SIPUser: "201", SIPSecret: "s3cret-201", Enabled: true},
		{Number: "202", Name: "Modem & fax", SIPUser: "202", SIPSecret: "s3cret-202", ModemSafe: true, Enabled: true},
	} {
		id, err := s.AddExtension(ctx, tenant, e)
		if err != nil {
			t.Fatal(err)
		}
		e.ID = id
		lines = append(lines, store.DeviceLine{Port: i + 1, Extension: e, Settings: map[string]string{"ipei": fmt.Sprintf("02c332b51%d", i)}})
	}
	dev := store.Device{MAC: "000b82123456", Profile: "grandstream-dp75x", Model: "DP752", Name: "Office DECT",
		AdminUser: "admin", AdminSecret: "adm1n", Token: "TOKEN1234567890", Enabled: true,
		Settings: map[string]string{"raw.P30": "pool.ntp.org"}}
	if dev.ID, err = s.AddDevice(ctx, tenant, dev); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceLines(ctx, tenant, dev.ID, lines); err != nil {
		t.Fatal(err)
	}
	cat, err := LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Addresses: Addresses{SIPHost: "10.20.0.1", SIPPort: 5060, Transport: "udp",
		ports: map[string]uint16{"http": 8088, "https": 8443}},
		Ban: guard.NewBanlist(3, time.Minute, time.Hour, nil)}
	return &fixture{s: s, srv: NewServer(s, cat, opt), tenant: tenant, dev: dev}
}

// fetch asks the server for a file over HTTP.
//
//   - path: the URL path.
//   - remote: the source address with a port.
func (f *fixture) fetch(t testing.TB, path, remote string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = remote
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(body)
}

// golden compares got with testdata/name, or writes it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run go test ./provision -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden file:\n%s", name, got)
	}
}

func TestCatalog(t *testing.T) {
	c, err := LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	if c.Profile("grandstream-base") == nil {
		t.Fatal("no family profile")
	}
	for _, n := range c.Names() {
		if c.Profile(n).Abstract {
			t.Errorf("Names has the abstract profile %s", n)
		}
	}
	p := c.Profile("grandstream-dp75x")
	if p == nil || p.Vendor != "Grandstream" || p.Lines.Count != 5 || len(p.Transports) != 3 || p.Resync.Event != "check-sync" {
		t.Fatalf("dp75x did not get the family values: %+v", p)
	}
}

// writeProfile writes a profile folder for a test.
func writeProfile(t *testing.T, dir, name, manifest string, tmpls map[string]string) {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "profile.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	for n, body := range tmpls {
		if err := os.WriteFile(filepath.Join(d, n), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCatalogFolder(t *testing.T) {
	dir := t.TempDir()
	// A new model that only replaces one block of the family.
	writeProfile(t, dir, "acme-ata", `{"extends":"grandstream-base","models":["HT802"],"lines":{"kind":"fxs","count":2}}`,
		map[string]string{"config.tmpl": `{{define "config"}}<P1>acme</P1>{{end}}`})
	c, err := LoadCatalog(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Profile("acme-ata")
	body, err := p.Render(p.Files[0], newData(p, store.Device{MAC: "000b82000001"}, nil, Addresses{}.forScheme("tftp", "x"), nil, false))
	if err != nil || !strings.Contains(string(body), "<P1>acme</P1>") || !strings.Contains(string(body), "<P212>0</P212>") {
		t.Fatalf("render: %v\n%s", err, body)
	}

	for name, tc := range map[string]struct{ manifest, want string }{
		"loop":     {`{"extends":"loop"}`, "extends loop"},
		"orphan":   {`{"extends":"nobody"}`, "no parent"},
		"badfield": {`{"colour":"red"}`, "unknown field"},
		"nolines":  {`{"extends":"grandstream-base"}`, "lines.count"},
		"badid":    {`{"extends":"grandstream-base","lines":{"count":1},"identify":["psychic"]}`, "identify method"},
	} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			writeProfile(t, d, name, tc.manifest, nil)
			if _, err := LoadCatalog(d); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v; want %q", err, tc.want)
			}
		})
	}
}

func TestPathPattern(t *testing.T) {
	re, err := pathPattern("cfg{mac}.xml")
	if err != nil {
		t.Fatal(err)
	}
	if caps, ok := match(re, "cfg000b82123456.xml"); !ok || caps["mac"] != "000b82123456" {
		t.Errorf("match = %v, %v", caps, ok)
	}
	for _, bad := range []string{"cfg000b8212345.xml", "cfg000B82123456.xml", "xcfg000b82123456.xml", "cfg000b82123456.xml.bak", "cfg.xml"} {
		if _, ok := match(re, bad); ok {
			t.Errorf("%s matched", bad)
		}
	}
	re, _ = pathPattern("SEP{MAC}.cnf.xml")
	if caps, ok := match(re, "SEP000B82123456.cnf.xml"); !ok || caps["mac"] != "000b82123456" {
		t.Errorf("upper match = %v, %v", caps, ok)
	}
	re, _ = pathPattern("ipei_{line.ipei}.xml")
	if caps, ok := match(re, "ipei_02c332b510.xml"); !ok || caps["line_ipei"] != "02c332b510" {
		t.Errorf("line match = %v, %v", caps, ok)
	}
	if got := expandPath("ipei_{line.ipei}-{MAC}.xml", "000b82123456", map[string]string{"ipei": "7"}); got != "ipei_7-000B82123456.xml" {
		t.Errorf("expandPath = %s", got)
	}
}

func TestFetchHTTP(t *testing.T) {
	f := newFixture(t)
	code, body := f.fetch(t, "/p/TOKEN1234567890/cfg000b82123456.xml", "10.20.0.50:5000")
	if code != http.StatusOK {
		t.Fatalf("code %d", code)
	}
	golden(t, "grandstream-dp75x/cfg000b82123456.xml", body)

	// The handset file comes from the address of the base.
	code, body = f.fetch(t, "/p/TOKEN1234567890/ipei_02c332b511.xml", "10.20.0.50:5001")
	if code != http.StatusOK {
		t.Fatalf("handset: code %d", code)
	}
	golden(t, "grandstream-dp75x/ipei_02c332b511.xml", body)

	// The token as the password of basic authentication.
	r := httptest.NewRequest(http.MethodGet, "/cfg000b82123456.xml", nil)
	r.RemoteAddr = "10.20.0.50:5002"
	r.SetBasicAuth("000b82123456", "TOKEN1234567890")
	w := httptest.NewRecorder()
	f.srv.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Errorf("basic auth: code %d", w.Code)
	}

	dev, err := f.s.DeviceByMAC(context.Background(), "000b82123456")
	if err != nil || dev.IP != "10.20.0.50" || dev.LastFetch.IsZero() {
		t.Errorf("fetch not recorded: %+v, %v", dev, err)
	}
}

func TestFetchRefused(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct{ path, remote string }{
		"bad token":      {"/p/WRONG/cfg000b82123456.xml", "10.20.0.60:1"},
		"no token":       {"/cfg000b82123456.xml", "10.20.0.61:1"},
		"public address": {"/p/TOKEN1234567890/cfg000b82123456.xml", "203.0.113.9:1"},
		"generic file":   {"/p/TOKEN1234567890/cfg.xml", "10.20.0.62:1"},
		"sub folder":     {"/p/TOKEN1234567890/a/cfg000b82123456.xml", "10.20.0.63:1"},
		"other handset":  {"/p/TOKEN1234567890/ipei_ffffffffff.xml", "10.20.0.64:1"},
	} {
		if code, body := f.fetch(t, tc.path, tc.remote); code != http.StatusNotFound || strings.Contains(body, "s3cret") {
			t.Errorf("%s: code %d", name, code)
		}
	}
}

func TestPendingAndBan(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.fetch(t, "/p/x/cfg000b82abcdef.xml", "10.20.0.70:1")
	f.fetch(t, "/p/x/cfg000b82abcdef.xml", "10.20.0.70:1")
	p, err := f.s.ListPending(ctx)
	if err != nil || len(p) != 1 || p[0].MAC != "000b82abcdef" || p[0].Profile != "grandstream-dp75x" || p[0].IP != "10.20.0.70" {
		t.Fatalf("pending = %+v, %v", p, err)
	}
	// The third failure bans the address: then even a good request fails.
	f.fetch(t, "/p/x/cfg000b82abcdef.xml", "10.20.0.70:1")
	if code, _ := f.fetch(t, "/p/TOKEN1234567890/cfg000b82123456.xml", "10.20.0.70:1"); code != http.StatusNotFound {
		t.Errorf("banned address got %d", code)
	}
}

func TestFetchTFTPSecrets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	req := Request{Transport: "tftp", File: "cfg000b82123456.xml", Remote: netip.MustParseAddr("10.20.0.80")}
	if _, err := f.srv.Fetch(ctx, req); err == nil {
		t.Fatal("a file with passwords went over TFTP")
	}
	f.dev.TFTPSecrets = true
	if err := f.s.UpdateDevice(ctx, f.tenant, f.dev); err != nil {
		t.Fatal(err)
	}
	file, err := f.srv.Fetch(ctx, req)
	if err != nil || !strings.Contains(string(file.Body), "<P212>0</P212>") || !strings.Contains(string(file.Body), "<P237>10.20.0.1</P237>") {
		t.Fatalf("permitted TFTP: %v\n%s", err, file.Body)
	}
}

func TestPreview(t *testing.T) {
	f := newFixture(t)
	lines, err := f.s.DeviceLines(context.Background(), f.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	files, err := f.srv.Preview(f.dev, lines, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range files {
		names = append(names, file.Name)
		if strings.Contains(string(file.Body), "s3cret") || strings.Contains(string(file.Body), "TOKEN") {
			t.Errorf("%s shows a secret", file.Name)
		}
	}
	if strings.Join(names, " ") != "cfg000b82123456.xml ipei_02c332b510.xml ipei_02c332b511.xml" {
		t.Errorf("files = %v", names)
	}
	files, _ = f.srv.Preview(f.dev, lines, true)
	if !strings.Contains(string(files[0].Body), "s3cret-201") {
		t.Error("reveal did not show the secret")
	}
}

func TestFuncs(t *testing.T) {
	for format, want := range map[string]string{"colon": "00:0b:82:12:34:56", "dash": "00-0B-82-12-34-56", "dot": "000b.8212.3456", "upper": "000B82123456", "plain": "000b82123456"} {
		if got, err := macFormat(format, "000b82123456"); err != nil || got != want {
			t.Errorf("mac %s = %s, %v", format, got, err)
		}
	}
	if _, err := macFormat("colon", "1234"); err == nil {
		t.Error("short MAC")
	}
	if got, _ := iosEscape("Front desk"); got != `"Front desk"` {
		t.Errorf("ios = %s", got)
	}
	for _, bad := range []string{"a\nshutdown", "a?", `a"b`} {
		if _, err := iosEscape(bad); err == nil {
			t.Errorf("ios accepted %q", bad)
		}
	}
	if xmlEscape(`<a&"b">`) != "&lt;a&amp;&#34;b&#34;&gt;" {
		t.Errorf("xml = %s", xmlEscape(`<a&"b">`))
	}
}

// BenchmarkRender renders the base file of a DP752 with 5 lines. A full
// resync of 1,000 devices takes 1,000 times this.
func BenchmarkRender(b *testing.B) {
	c, err := LoadCatalog("")
	if err != nil {
		b.Fatal(err)
	}
	p := c.Profile("grandstream-dp75x")
	var lines []store.DeviceLine
	for i := 1; i <= 5; i++ {
		lines = append(lines, store.DeviceLine{Port: i, Extension: store.Extension{Number: fmt.Sprint(200 + i), Name: "Handset", SIPUser: fmt.Sprint(200 + i), SIPSecret: "secret"}})
	}
	data := newData(p, store.Device{MAC: "000b82123456", Token: "t"}, lines, Addresses{SIPHost: "10.0.0.1", SIPPort: 5060}.forScheme("https", "t"), nil, false)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Render(p.Files[0], data); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFetch is a whole HTTP fetch with the SQLite store.
func BenchmarkFetch(b *testing.B) {
	f := newFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		if code, _ := f.fetch(b, "/p/TOKEN1234567890/cfg000b82123456.xml", "10.20.0.50:5000"); code != http.StatusOK {
			b.Fatal(code)
		}
	}
}

// freePort returns a TCP port that is free now.
func freePort(t *testing.T) uint16 {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return uint16(l.Addr().(*net.TCPAddr).Port)
}

// TestStart starts the HTTP and HTTPS servers with a self-signed
// certificate and fetches a file over each.
func TestStart(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nets := network.Set{"voice": {Role: network.RoleVoice, Address: "127.0.0.1", VLAN: 20}}
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tftpPort := uint16(udp.LocalAddr().(*net.UDPAddr).Port)
	udp.Close()
	cfg := Config{HTTPPort: freePort(t), HTTPSPort: freePort(t), TFTPPort: tftpPort}
	svc, err := Start(ctx, cfg, nets, f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	for scheme, port := range map[string]uint16{"http": cfg.HTTPPort, "https": cfg.HTTPSPort} {
		resp, err := client.Get(fmt.Sprintf("%s://127.0.0.1:%d/p/TOKEN1234567890/cfg000b82123456.xml", scheme, port))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		want := fmt.Sprintf("<P237>127.0.0.1:%d/p/TOKEN1234567890</P237>", port)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
			t.Errorf("%s: %d\n%s", scheme, resp.StatusCode, body)
		}
	}
	// TFTP answers too: this file has passwords, so it is "not found".
	if _, _, msg := tftpGet(t, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(tftpPort)}, "cfg000b82123456.xml", "octet", nil, false); msg != "file not found" {
		t.Errorf("TFTP: %q", msg)
	}
}
