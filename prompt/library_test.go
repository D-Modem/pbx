package prompt

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
)

// The library must implement the capability that the core gives.
var _ module.Prompts = (*Library)(nil)

// writeWAV writes n samples of the value v as a WAV file at rate.
func writeWAV(t *testing.T, file string, v int16, n, rate int) {
	t.Helper()
	s := make([]int16, n)
	for i := range s {
		s[i] = v
	}
	var b bytes.Buffer
	if err := wav.Encode(&b, s, rate); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestPromptJoinAndFallback checks that Prompt joins the names, takes a
// missing "en_GB" prompt from "en", and reads raw G.711 files.
func TestPromptJoinAndFallback(t *testing.T) {
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "en", "vm-youhave.wav"), 1000, 80, 8000)
	writeWAV(t, filepath.Join(dir, "en_GB", "vm-youhave.wav"), 2000, 40, 8000)
	ulaw := bytes.Repeat([]byte{g711.EncodeULaw(3000)}, 16)
	if err := os.MkdirAll(filepath.Join(dir, "en", "digits"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "en", "digits", "2.ulaw"), ulaw, 0o644); err != nil {
		t.Fatal(err)
	}
	l := NewLibrary(LibraryConfig{Dir: dir})

	s, err := l.Prompt(context.Background(), "en_GB", "vm-youhave", "digits/2")
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 40+16 {
		t.Fatalf("got %d samples, want 56", len(s))
	}
	if s[0] != 2000 {
		t.Errorf("first sample %d: want the en_GB prompt (2000)", s[0])
	}
	if s[40] != g711.DecodeULaw(g711.EncodeULaw(3000)) {
		t.Errorf("sample 40 is %d: want the en digits/2 prompt", s[40])
	}
}

// TestPromptMissing checks that one missing name gives
// module.ErrNoPrompt, and that a name cannot leave the folder.
func TestPromptMissing(t *testing.T) {
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "en", "a.wav"), 1, 8, 8000)
	writeWAV(t, filepath.Join(dir, "secret.wav"), 1, 8, 8000)
	l := NewLibrary(LibraryConfig{Dir: dir})
	for _, names := range [][]string{{"a", "missing"}, {"../secret"}, {"/etc/passwd"}, {""}} {
		if _, err := l.Prompt(context.Background(), "", names...); !errors.Is(err, module.ErrNoPrompt) {
			t.Errorf("%q: err = %v, want ErrNoPrompt", names, err)
		}
	}
}

// TestPromptResample checks that a 16000 Hz WAV file plays at 8000 Hz.
func TestPromptResample(t *testing.T) {
	dir := t.TempDir()
	writeWAV(t, filepath.Join(dir, "en", "wide.wav"), 1000, 1600, 16000)
	s, err := NewLibrary(LibraryConfig{Dir: dir}).Prompt(context.Background(), "", "wide")
	if err != nil {
		t.Fatal(err)
	}
	if len(s) < 790 || len(s) > 810 {
		t.Errorf("got %d samples, want about 800", len(s))
	}
}

// TestLanguages checks the order of the language chain.
func TestLanguages(t *testing.T) {
	for _, c := range []struct {
		lang, def string
		want      []string
	}{
		{"en_GB", "en", []string{"en_GB", "en"}},
		{"", "fr", []string{"fr"}},
		{"es_CO", "en_NZ", []string{"es_CO", "es", "en_NZ", "en"}},
		{"../x", "en", []string{"en"}},
	} {
		if got := Languages(c.lang, c.def); !slices.Equal(got, c.want) {
			t.Errorf("Languages(%q, %q) = %q, want %q", c.lang, c.def, got, c.want)
		}
	}
}

// BenchmarkPrompt measures a phrase of four prompts of 1 second each:
// the first read decodes the files, the next reads come from the cache.
func BenchmarkPrompt(b *testing.B) {
	dir := b.TempDir()
	t := &testing.T{}
	names := []string{"vm-youhave", "digits/20", "digits/1", "vm-messages"}
	for _, n := range names {
		writeWAV(t, filepath.Join(dir, "en", filepath.FromSlash(n)+".wav"), 100, 8000, 8000)
	}
	ctx := context.Background()
	b.Run("cold", func(b *testing.B) {
		for b.Loop() {
			l := NewLibrary(LibraryConfig{Dir: dir})
			if _, err := l.Prompt(ctx, "en_GB", names...); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cached", func(b *testing.B) {
		l := NewLibrary(LibraryConfig{Dir: dir})
		for b.Loop() {
			if _, err := l.Prompt(ctx, "en_GB", names...); err != nil {
				b.Fatal(err)
			}
		}
	})
}
