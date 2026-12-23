package fetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/wav"
)

// entry is one file of a test archive.
type entry struct {
	name string
	body []byte
	link bool // a symbolic link in place of a file
}

// makeArchive returns a .tar.gz archive of the entries and its hash.
func makeArchive(t *testing.T, entries []entry) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		if e.link {
			h = &tar.Header{Name: e.name, Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink}
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(e.body); err != nil && !e.link {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(sum[:])
}

// wavBytes returns a short WAV file of a constant value.
func wavBytes(t *testing.T, v int16) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := wav.Encode(&b, []int16{v, v, v, v}, 8000); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// serve returns a test server that gives body at every path.
func serve(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(srv.Close)
	return srv
}

// TestFetchWAV installs a WAV set and checks the prompts, the license
// files, the manifest and the notice, and that unsafe entries are
// skipped.
func TestFetchWAV(t *testing.T) {
	archive, sum := makeArchive(t, []entry{
		{name: "./LICENSE-test-1.0", body: []byte("the license")},
		{name: "CREDITS-test-1.0", body: []byte("the voice")},
		{name: "vm-youhave.wav", body: wavBytes(t, 100)},
		{name: "digits/2.wav", body: wavBytes(t, 200)},
		{name: "../evil.wav", body: wavBytes(t, 1)},
		{name: "link.wav", link: true},
		{name: "notes.gsm", body: []byte("not the format of the set")},
	})
	srv := serve(t, archive)
	dir := t.TempDir()
	set := Set{ID: "test-en", Language: "en", Title: "Test", Voice: "V", Copyright: "Copyright T",
		License: ccBYSA30, URL: srv.URL + "/test.tar.gz", SHA256: sum, Format: WAV}
	f := &Fetcher{Now: func() time.Time { return time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC) }}

	rec, err := f.Fetch(context.Background(), dir, set)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Prompts != 2 {
		t.Errorf("Prompts = %d, want 2", rec.Prompts)
	}
	s, err := prompt.NewLibrary(prompt.LibraryConfig{Dir: dir}).Prompt(context.Background(), "", "vm-youhave", "digits/2")
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 8 || s[0] != 100 || s[4] != 200 {
		t.Errorf("prompts = %v", s)
	}
	for _, name := range []string{"en/licenses/test-en/LICENSE-test-1.0", "en/licenses/test-en/CREDITS-test-1.0", "en/licenses/test-en/ATTRIBUTION.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	for _, name := range []string{"evil.wav", "en/evil.wav", "en/link.wav"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was installed", name)
		}
	}
	notice, err := os.ReadFile(filepath.Join(dir, NoticeFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"test-en: Test", "Copyright T", "CC-BY-SA-3.0", sum, "Changes: none."} {
		if !strings.Contains(string(notice), want) {
			t.Errorf("the notice has no %q:\n%s", want, notice)
		}
	}

	// A second fetch of the same set replaces its record.
	if _, err := f.Fetch(context.Background(), dir, set); err != nil {
		t.Fatal(err)
	}
	var recs []Installed
	b, _ := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err := json.Unmarshal(b, &recs); err != nil || len(recs) != 1 {
		t.Errorf("manifest: %d records, err %v; want 1", len(recs), err)
	}
}

// TestFetchGSM installs a GSM set with the layout of the German set,
// with a test converter in place of ffmpeg.
func TestFetchGSM(t *testing.T) {
	archive, sum := makeArchive(t, []entry{
		{name: "top/sounds/de/vm-youhave.gsm", body: []byte{1}},
		{name: "top/sounds/digits/de/2.gsm", body: []byte{2}},
		{name: "top/other/x.gsm", body: []byte{3}},
	})
	srv := serve(t, archive)
	dir := t.TempDir()
	set := Set{ID: "test-de", Language: "de", Title: "Test", License: gpl2, URL: srv.URL, SHA256: sum,
		Format: GSM, Strip: "top/sounds/", Drop: "de"}
	f := &Fetcher{ConvertGSM: func(_ context.Context, b []byte) ([]int16, error) { return []int16{int16(b[0]) * 10}, nil }}
	rec, err := f.Fetch(context.Background(), dir, set)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Prompts != 2 || !rec.Converted {
		t.Errorf("record = %+v", rec)
	}
	s, err := prompt.NewLibrary(prompt.LibraryConfig{Dir: dir, Language: "de"}).Prompt(context.Background(), "", "vm-youhave", "digits/2")
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 2 || s[0] != 10 || s[1] != 20 {
		t.Errorf("prompts = %v", s)
	}
}

// TestFetchBadHash checks that a changed archive is refused and
// nothing is installed.
func TestFetchBadHash(t *testing.T) {
	archive, _ := makeArchive(t, []entry{{name: "a.wav", body: wavBytes(t, 1)}})
	srv := serve(t, archive)
	dir := t.TempDir()
	set := Set{ID: "x", Language: "en", URL: srv.URL, SHA256: strings.Repeat("0", 64), Format: WAV}
	if _, err := new(Fetcher).Fetch(context.Background(), dir, set); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("err = %v, want a hash error", err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 0 {
		t.Errorf("files left in the folder: %v", left)
	}
}

// TestFind checks the selection of sets by ID, language and "all".
func TestFind(t *testing.T) {
	sets, err := Find("asterisk-core-en, fr")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range sets {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "asterisk-core-en,asterisk-core-fr,asterisk-extra-fr" {
		t.Errorf("Find = %v", ids)
	}
	if all, _ := Find("all,en"); len(all) != len(Catalogue) {
		t.Errorf("all: %d sets, want %d", len(all), len(Catalogue))
	}
	if _, err := Find("klingon"); err == nil {
		t.Error("an unknown set was found")
	}
}

// TestCatalogue checks that each set has the fields that the
// attribution needs, a unique ID, and a safe language folder.
func TestCatalogue(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Catalogue {
		if seen[s.ID] {
			t.Errorf("%s: the ID is not unique", s.ID)
		}
		seen[s.ID] = true
		if !prompt.ValidLanguage(s.Language) || s.Title == "" || s.Voice == "" || s.Copyright == "" ||
			s.License.Name == "" || len(s.SHA256) != 64 || !strings.HasPrefix(s.URL, "https://") || s.Size <= 0 {
			t.Errorf("%s: a field is missing: %+v", s.ID, s)
		}
	}
}
