// Package asr changes speech to text (automatic speech recognition)
// for the voice apps. It sends the audio to a program, for example
// whisper.cpp or vosk, or to an HTTP server with the speech-to-text
// API of OpenAI (POST /v1/audio/transcriptions), which many local
// servers also have. With a Remote, for example the pool of AI
// servers, the remote servers do the work first, and the program or
// URL is the fallback.
package asr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/system/sandbox"
)

// Rate is the sample rate of the audio that Recognize takes.
const Rate = 8000

// The limits of one recognition.
const (
	MaxAudio   = 5 * time.Minute // the longest audio
	MaxText    = 64 << 10        // the most bytes of text
	runTimeout = 2 * time.Minute // the longest run of the program or request
)

// Config is the "asr" object of the configuration file. Set Command or
// URL.
type Config struct {
	// Command is the program and its arguments. In each argument,
	// "{in}" becomes a temporary WAV file (16-bit mono, 8000 Hz) and
	// "{lang}" the language. The program writes the text to standard
	// output. No shell runs.
	Command []string `json:"command,omitempty"`
	// URL is the transcriptions endpoint of an HTTP server, for
	// example "http://127.0.0.1:8080/v1/audio/transcriptions".
	URL string `json:"url,omitempty"`
	// Model is the "model" field of the request to URL; the default
	// is "whisper-1".
	Model string `json:"model,omitempty"`
	// Key is the bearer token of URL; empty sends none.
	Key string `json:"key,omitempty"`
	// Language is the default language, for example "en"; empty lets
	// the engine find it.
	Language string `json:"language,omitempty"`
}

// Remote is a set of servers that change speech to text, for example
// the pool of AI servers (service/ai).
type Remote interface {
	// Transcribe returns the text of a WAV file. lang is a language
	// tag or "".
	Transcribe(ctx context.Context, wavFile []byte, lang string) (string, error)
}

// Engine runs the program or sends the requests. It is safe for
// concurrent use.
type Engine struct {
	cfg    Config
	client *http.Client
	remote Remote // nil: only the local engine
}

// New makes an engine.
//
//   - cfg: the configuration. It must have Command or URL.
func New(cfg Config) (*Engine, error) {
	switch {
	case len(cfg.Command) == 0 && cfg.URL == "":
		return nil, errors.New("asr: set \"command\" or \"url\"")
	case len(cfg.Command) > 0 && cfg.URL != "":
		return nil, errors.New("asr: set \"command\" or \"url\", not both")
	case cfg.URL != "" && !strings.HasPrefix(cfg.URL, "http://") && !strings.HasPrefix(cfg.URL, "https://"):
		return nil, fmt.Errorf("asr: url %q: use http:// or https://", cfg.URL)
	}
	if cfg.Model == "" {
		cfg.Model = "whisper-1"
	}
	return &Engine{cfg: cfg, client: &http.Client{Timeout: runTimeout}}, nil
}

// NewRemote makes an engine that sends the audio to remote first.
//
//   - remote: the servers.
//   - local: the fallback when remote fails; nil for none.
func NewRemote(remote Remote, local *Config) (*Engine, error) {
	e := &Engine{remote: remote, client: &http.Client{Timeout: runTimeout}}
	if local != nil {
		var err error
		if e, err = New(*local); err != nil {
			return nil, err
		}
		e.remote = remote
	}
	return e, nil
}

// hasLocal tells if the engine has a program or a URL.
func (e *Engine) hasLocal() bool { return len(e.cfg.Command) > 0 || e.cfg.URL != "" }

// Recognize returns the text of the speech in audio.
//
//   - audio: 16-bit samples at Rate.
//   - lang: the language, for example "en"; "" uses Config.Language.
func (e *Engine) Recognize(ctx context.Context, audio []int16, lang string) (string, error) {
	if len(audio) == 0 {
		return "", nil
	}
	if len(audio) > int(MaxAudio/time.Second)*Rate {
		return "", fmt.Errorf("asr: the audio is longer than %s", MaxAudio)
	}
	if lang == "" {
		lang = e.cfg.Language
	}
	if !validLang(lang) {
		return "", fmt.Errorf("asr: bad language %q", lang)
	}
	var buf bytes.Buffer
	if err := wav.Encode(&buf, audio, Rate); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	if e.remote != nil {
		text, err := e.remote.Transcribe(ctx, buf.Bytes(), lang)
		if err == nil || !e.hasLocal() || ctx.Err() != nil {
			return clean(text), err
		}
		slog.Warn("asr: the AI servers failed; the local engine does the work", "err", err)
	}
	var text string
	var err error
	if e.cfg.URL != "" {
		text, err = e.post(ctx, buf.Bytes(), lang)
	} else {
		text, err = e.run(ctx, buf.Bytes(), lang)
	}
	return clean(text), err
}

// validLang tells if a language is empty or a tag such as "en" or
// "pt-BR": only letters, digits, '-' and '_'. The tag goes into
// program arguments, so other characters are refused.
func validLang(lang string) bool {
	if len(lang) > 16 {
		return false
	}
	for _, r := range lang {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// clean joins the lines of the text and removes the spaces at the
// ends and the control characters.
func clean(text string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, text)), " ")
}

// run runs the program with the WAV file and returns its output.
func (e *Engine) run(ctx context.Context, wavBytes []byte, lang string) (string, error) {
	dir, err := os.MkdirTemp("", "dpbx-asr-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in.wav")
	if err := os.WriteFile(in, wavBytes, 0o600); err != nil {
		return "", err
	}
	r := strings.NewReplacer("{in}", in, "{lang}", lang)
	args := make([]string, len(e.cfg.Command))
	for i, a := range e.cfg.Command {
		args[i] = r.Replace(a)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	defer sandbox.Apply(cmd, sandbox.ASR)()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &limited{&stdout, MaxText}, &limited{&stderr, 4096}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("asr: %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// post sends the WAV file to the HTTP server and returns the text.
func (e *Engine) post(ctx context.Context, wavBytes []byte, lang string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	fw.Write(wavBytes)
	mw.WriteField("model", e.cfg.Model)
	mw.WriteField("response_format", "text")
	if lang != "" {
		mw.WriteField("language", lang)
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.URL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if e.cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+e.cfg.Key)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("asr: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxText))
	if err != nil {
		return "", fmt.Errorf("asr: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asr: %s: %s", resp.Status, clean(string(b[:min(len(b), 200)])))
	}
	return string(b), nil
}

// limited is a writer that keeps only the first n bytes and drops the
// rest, so that a program cannot fill the memory.
type limited struct {
	w *bytes.Buffer
	n int
}

// Write keeps what fits and reports all of p as written.
func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		l.w.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
