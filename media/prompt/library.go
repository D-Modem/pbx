package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/D-Modem/pbx/internal/lru"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tts"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
)

// LibraryConfig is the "prompts" object of the configuration file.
type LibraryConfig struct {
	// Dir is the root folder of the prompts. It has one folder for each
	// language, for example "en" and "en_GB", in the layout of the
	// Asterisk "sounds" folder. "dpbx -fetch-prompts" writes this
	// layout. Default "prompts".
	Dir string `json:"dir"`
	// Language is the default language. Default "en".
	Language string `json:"language"`
}

// DefaultDir and DefaultLanguage are the defaults of LibraryConfig.
const (
	DefaultDir      = "prompts"
	DefaultLanguage = "en"
)

// librarySize is the most prompts that a Library keeps decoded in
// memory. The English core set of Asterisk has about 570 prompts.
const librarySize = 2048

// formats are the file types that a Library reads, in the order that it
// tries them. All are 8000 Hz except WAV, which can have any rate.
var formats = []struct {
	ext    string
	decode func(b []byte) ([]int16, error)
}{
	{".wav", decodeWAV},
	{".sln", decodeSLin},
	{".ulaw", decodeLaw(g711.DecodeULaw)},
	{".alaw", decodeLaw(g711.DecodeALaw)},
}

// Library reads recorded prompts from a folder and keeps the decoded
// prompts in memory. It implements module.Prompts. It is safe for
// concurrent use.
type Library struct {
	root  string
	lang  string
	cache *lru.Cache[string, []int16] // "lang/name" to the samples
}

// NewLibrary makes a library. It does not read files until a call
// wants a prompt, so that a new download is used with no restart.
//
//   - cfg: the folder and the default language; empty fields use the
//     defaults.
func NewLibrary(cfg LibraryConfig) *Library {
	l := &Library{root: cfg.Dir, lang: cfg.Language, cache: lru.New[string, []int16](librarySize)}
	if l.root == "" {
		l.root = DefaultDir
	}
	if l.lang == "" {
		l.lang = DefaultLanguage
	}
	return l
}

// Prompt returns the named prompts, joined end to end, at 8000 Hz
// (module.Prompts). If one name is missing in all the languages of the
// chain (see Languages), it returns module.ErrNoPrompt.
//
//   - lang: the language; "" is the default language.
//   - names: the prompt names, for example "vm-youhave", "digits/20".
func (l *Library) Prompt(ctx context.Context, lang string, names ...string) ([]int16, error) {
	langs := Languages(lang, l.lang)
	parts := make([][]int16, 0, len(names))
	total := 0
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s, err := l.find(langs, name)
		if err != nil {
			return nil, err
		}
		parts = append(parts, s)
		total += len(s)
	}
	if len(parts) == 1 {
		return parts[0], nil // the cached slice; the caller must not change it
	}
	out := make([]int16, 0, total)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out, nil
}

// find returns one prompt from the first language that has it.
func (l *Library) find(langs []string, name string) ([]int16, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("prompt: %q is not a prompt name: %w", name, module.ErrNoPrompt)
	}
	for _, lang := range langs {
		key := lang + "/" + name
		if s, ok := l.cache.Get(key); ok {
			return s, nil
		}
		s, err := l.read(lang, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue // a missing file is not cached: a download can add it
		}
		if err != nil {
			return nil, err
		}
		l.cache.Put(key, s)
		return s, nil
	}
	return nil, fmt.Errorf("prompt: %q (languages %s): %w", name, strings.Join(langs, ", "), module.ErrNoPrompt)
}

// read decodes the first file of the prompt in the order of formats.
// It returns fs.ErrNotExist if the language has no file of the prompt.
func (l *Library) read(lang, name string) ([]int16, error) {
	base := filepath.Join(l.root, lang, filepath.FromSlash(name))
	for _, f := range formats {
		b, err := os.ReadFile(base + f.ext)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s, err := f.decode(b)
		if err != nil {
			return nil, fmt.Errorf("prompt: %s%s: %w", base, f.ext, err)
		}
		return s, nil
	}
	return nil, fs.ErrNotExist
}

// Languages returns the languages to try for a prompt, the most
// specific first. Each language is followed by its parents ("en_GB"
// then "en"), and then the chain of the default language.
//
//   - lang: the language that the call wants; "" for none.
//   - def: the default language.
func Languages(lang, def string) []string {
	var out []string
	for _, l := range []string{lang, def} {
		for l != "" {
			if ValidLanguage(l) && !slices.Contains(out, l) {
				out = append(out, l)
			}
			i := strings.LastIndexAny(l, "_-")
			if i < 0 {
				break
			}
			l = l[:i]
		}
	}
	return out
}

// ValidLanguage tells if s is a safe language folder name: letters,
// digits, "_" and "-", at most 32 characters.
func ValidLanguage(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if !isNameRune(r) {
			return false
		}
	}
	return true
}

// ValidName tells if s is a safe prompt name: one or more parts of
// letters, digits, "_", "-" and "." joined by "/", with no part "." or
// "..", and at most 128 characters. A name cannot leave the language
// folder.
func ValidName(s string) bool {
	if s == "" || len(s) > 128 || path.Clean(s) != s {
		return false
	}
	for part := range strings.SplitSeq(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if !isNameRune(r) && r != '.' {
				return false
			}
		}
	}
	return true
}

// isNameRune tells if r can be in a language or a prompt name.
func isNameRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// decodeWAV decodes a WAV file at any rate to 8000 Hz.
func decodeWAV(b []byte) ([]int16, error) {
	s, rate, err := wav.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return wav.Resample(s, rate, tts.Rate), nil
}

// decodeSLin decodes raw 16-bit little-endian samples at 8000 Hz (the
// ".sln" files of Asterisk).
func decodeSLin(b []byte) ([]int16, error) {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	return out, nil
}

// decodeLaw returns a decoder of raw G.711 bytes at 8000 Hz.
func decodeLaw(dec func(byte) int16) func(b []byte) ([]int16, error) {
	return func(b []byte) ([]int16, error) {
		out := make([]int16, len(b))
		for i, c := range b {
			out[i] = dec(c)
		}
		return out, nil
	}
}
