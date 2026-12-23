// Package tts makes speech for prompts with a text-to-speech program,
// for example flite or espeak-ng. The program runs once for each new
// text; the result stays in a cache, because menus say the same text
// many times.
package tts

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/system/sandbox"
)

// Rate is the sample rate of the speech that Speak returns.
const Rate = 8000

// The limits of one text.
const (
	MaxText    = 1000             // characters
	runTimeout = 30 * time.Second // the longest run of the program
	cacheSize  = 256              // texts in the cache
)

// DefaultCommand is the program of a zero Config: flite, which D-Modem
// also uses. "{text}" is the text and "{out}" is the WAV file to write.
var DefaultCommand = []string{"flite", "-t", "{text}", "-o", "{out}"}

// Config is the "tts" object of the configuration file.
type Config struct {
	// Command is the program and its arguments. In each argument,
	// "{text}" becomes the text and "{out}" a temporary WAV file. With
	// no "{out}", the program writes the WAV file to standard output.
	// No shell runs, so the text cannot start other programs.
	Command []string `json:"command"`
}

// Engine runs the program and keeps the results. It is safe for
// concurrent use.
type Engine struct {
	cmd []string

	mu    sync.Mutex
	cache map[string]*list.Element // the text to its entry in order
	order *list.List               // the entries, the most recent first
	runs  map[string]*run          // the texts that the program makes now
}

// entry is one text in the cache.
type entry struct {
	text  string
	audio []int16
}

// run is one run of the program. Callers that want the same text wait
// for it.
type run struct {
	done  chan struct{}
	audio []int16
	err   error
}

// New makes an engine.
//
//   - cfg: the configuration; an empty Command uses DefaultCommand.
func New(cfg Config) *Engine {
	cmd := cfg.Command
	if len(cmd) == 0 {
		cmd = DefaultCommand
	}
	return &Engine{cmd: cmd, cache: make(map[string]*list.Element), order: list.New(), runs: make(map[string]*run)}
}

// Speak returns the speech of a text: 16-bit samples at Rate. Do not
// change the result: the cache keeps it.
//
//   - text: the words. Control characters become spaces.
func (e *Engine) Speak(ctx context.Context, text string) ([]int16, error) {
	text = clean(text)
	if text == "" {
		return nil, nil
	}
	if len(text) > MaxText {
		return nil, fmt.Errorf("tts: the text has more than %d characters", MaxText)
	}
	e.mu.Lock()
	if el, ok := e.cache[text]; ok {
		e.order.MoveToFront(el)
		e.mu.Unlock()
		return el.Value.(*entry).audio, nil
	}
	r, running := e.runs[text]
	if !running {
		r = &run{done: make(chan struct{})}
		e.runs[text] = r
	}
	e.mu.Unlock()

	if !running {
		// The run does not stop when this caller hangs up: other
		// callers can wait for it, and the cache keeps the result.
		r.audio, r.err = e.render(context.WithoutCancel(ctx), text)
		e.mu.Lock()
		delete(e.runs, text)
		if r.err == nil {
			e.add(text, r.audio)
		}
		e.mu.Unlock()
		close(r.done)
	}
	select {
	case <-r.done:
		return r.audio, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// add puts a text in the cache and removes the oldest text if the
// cache is full. e.mu is held.
func (e *Engine) add(text string, audio []int16) {
	e.cache[text] = e.order.PushFront(&entry{text: text, audio: audio})
	if e.order.Len() > cacheSize {
		old := e.order.Remove(e.order.Back()).(*entry)
		delete(e.cache, old.text)
	}
}

// clean makes control characters spaces and removes the spaces at the
// ends.
func clean(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, text))
}

// render runs the program for one text and returns its speech at Rate.
func (e *Engine) render(ctx context.Context, text string) ([]int16, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "dpbx-tts-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out.wav")

	args := make([]string, len(e.cmd))
	toFile := false
	for i, a := range e.cmd {
		if strings.Contains(a, "{out}") {
			toFile = true
		}
		args[i] = strings.NewReplacer("{text}", text, "{out}", out).Replace(a)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	defer sandbox.Apply(cmd, sandbox.Speech)()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("tts: %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	src := &stdout
	if toFile {
		b, err := os.ReadFile(out)
		if err != nil {
			return nil, fmt.Errorf("tts: %s wrote no file: %w", args[0], err)
		}
		src = bytes.NewBuffer(b)
	}
	samples, rate, err := wav.Decode(src)
	if err != nil {
		return nil, fmt.Errorf("tts: %s: %w", args[0], err)
	}
	if len(samples) == 0 {
		return nil, errors.New("tts: the program made no speech")
	}
	return wav.Resample(samples, rate, Rate), nil
}
