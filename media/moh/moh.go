// Package moh plays music on hold. A class is one music source: a folder
// of WAV files, a stream at a URL, or a program that writes audio. Each
// class plays once for all its listeners, as a radio does, so 100 calls
// on hold cost the same as one.
package moh

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/sandbox"
)

// ClassConfig is one class in the "moh" object. Set one of Files, URL
// and Command.
type ClassConfig struct {
	// Files is a folder of WAV files (16-bit PCM, any rate, mono or
	// stereo). The class plays them in name order, again and again.
	Files string `json:"files"`
	// Shuffle plays the files in a random order.
	Shuffle bool `json:"shuffle"`
	// URL is a stream, for example an Internet radio station. D-PBX runs
	// ffmpeg to decode it, so any format that ffmpeg reads works. ffmpeg
	// runs in the sandbox profile "stream", which has the network.
	URL string `json:"url"`
	// Command is a program and its arguments. It must write 8000 Hz
	// 16-bit little-endian mono samples to its standard output.
	Command []string `json:"command"`
	// Network gives the network to Command: it runs in the sandbox
	// profile "stream" and not in "media".
	Network bool `json:"network"`
}

// DefaultClass is the class of a hold with no class name.
const DefaultClass = "default"

// frameSamples is the size of one chunk of music: 20 ms.
const frameSamples = 160

// linger is how long a class keeps its source open after the last
// listener leaves, so that a short hold does not open a stream again.
var linger = 30 * time.Second

// retry is the wait before a class opens a source again after it
// failed.
var retry = 5 * time.Second

// chunk is 20 ms of music in both G.711 laws.
type chunk struct {
	ulaw, alaw [frameSamples]byte
}

// Server holds the classes.
type Server struct {
	classes map[string]*class
	log     *slog.Logger
}

// New checks the classes and returns the server. No source opens until
// a call goes on hold.
//
//   - cfg: the classes by name.
//   - log: the logger.
func New(cfg map[string]ClassConfig, log *slog.Logger) (*Server, error) {
	s := &Server{classes: make(map[string]*class), log: log}
	for name, c := range cfg {
		open, err := opener(c, log)
		if err != nil {
			return nil, fmt.Errorf("moh: class %q: %w", name, err)
		}
		s.classes[name] = &class{name: name, open: open, log: log, listeners: map[*Listener]struct{}{}}
	}
	return s, nil
}

// Listen adds a listener to a class. Close the listener at the end of
// the hold.
//
//   - name: the class; "" is DefaultClass.
func (s *Server) Listen(name string) (*Listener, error) {
	if name == "" {
		name = DefaultClass
	}
	c, ok := s.classes[name]
	if !ok {
		return nil, fmt.Errorf("moh: no class %q", name)
	}
	return c.add(), nil
}

// source gives 8000 Hz samples. Read returns 0 at the end.
type source interface {
	tone.Source
	Close() error
}

// opener returns the function that opens the source of a class.
func opener(c ClassConfig, log *slog.Logger) (func(ctx context.Context) (source, error), error) {
	set := 0
	for _, ok := range []bool{c.Files != "", c.URL != "", len(c.Command) > 0} {
		if ok {
			set++
		}
	}
	if set != 1 {
		return nil, errors.New("set one of files, url and command")
	}
	if c.Network && len(c.Command) == 0 {
		return nil, errors.New("network is only for command")
	}
	switch {
	case c.Files != "":
		return func(context.Context) (source, error) { return openFiles(c.Files, c.Shuffle) }, nil
	case c.URL != "":
		if !strings.HasPrefix(c.URL, "http://") && !strings.HasPrefix(c.URL, "https://") {
			return nil, errors.New("url must start with http:// or https://")
		}
		args := streamArgs(c.URL)
		return func(ctx context.Context) (source, error) { return openCommand(ctx, args, sandbox.Stream, log) }, nil
	default:
		args := slices.Clone(c.Command)
		profile := sandbox.Media
		if c.Network {
			profile = sandbox.Stream
		}
		return func(ctx context.Context) (source, error) { return openCommand(ctx, args, profile, log) }, nil
	}
}

// streamProtocols are the only protocols that ffmpeg may open for a
// stream. A playlist (HLS, M3U) at the URL can name other addresses, and
// with this list it cannot make ffmpeg read a local file.
const streamProtocols = "http,https,tcp,tls,crypto"

// streamArgs returns the ffmpeg command that decodes a stream to 8000 Hz
// 16-bit mono samples on its standard output.
//
//   - url: the stream, http:// or https://.
func streamArgs(url string) []string {
	return []string{"ffmpeg", "-nostdin", "-loglevel", "error",
		"-protocol_whitelist", streamProtocols,
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "10",
		"-i", url, "-vn", "-f", "s16le", "-ar", "8000", "-ac", "1", "-"}
}

// files plays the WAV files of a folder.
type files struct {
	names []string
	next  int
	cur   tone.Source
}

// openFiles lists the WAV files of a folder.
//
//   - dir: the folder.
//   - shuffle: play them in a random order.
func openFiles(dir string, shuffle bool) (source, error) {
	names, err := filepath.Glob(filepath.Join(dir, "*.[wW][aA][vV]"))
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no WAV files in %s", dir)
	}
	slices.Sort(names)
	if shuffle {
		rand.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
	}
	return &files{names: names}, nil
}

// Read gives the next samples of the files. It goes to the next file at
// the end of one, and returns 0 after the last file. A file that cannot
// be read is skipped.
func (f *files) Read(p []int16) int {
	for range len(f.names) + 1 {
		if f.cur != nil {
			if n := f.cur.Read(p); n > 0 {
				return n
			}
			f.cur = nil
		}
		if f.next >= len(f.names) {
			return 0
		}
		src, err := prompt.LoadWAV(f.names[f.next])
		f.next++
		if err == nil {
			f.cur = src
		}
	}
	return 0
}

// Close does nothing: each file is read whole when it starts.
func (f *files) Close() error { return nil }

// command is the output of a program.
type command struct {
	tone.Source
	cmd  *exec.Cmd
	done func() // the end of the sandbox of the program
}

// openCommand starts a program and reads its standard output.
//
//   - args: the program and its arguments.
//   - profile: the sandbox profile of the program.
func openCommand(ctx context.Context, args []string, profile string, log *slog.Logger) (source, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	done := sandbox.Apply(cmd, profile)
	out, err := cmd.StdoutPipe()
	if err != nil {
		done()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		done()
		return nil, err
	}
	log.Info("moh: program started", "program", args[0], "profile", profile, "pid", cmd.Process.Pid)
	return &command{Source: tone.Stream(out), cmd: cmd, done: done}, nil
}

// Close stops the program.
func (c *command) Close() error {
	c.cmd.Process.Kill()
	c.cmd.Wait()
	c.done()
	return nil
}

// class is one music source and its listeners.
type class struct {
	name string
	open func(ctx context.Context) (source, error)
	log  *slog.Logger

	mu        sync.Mutex
	listeners map[*Listener]struct{}
	running   bool
	idle      *time.Timer // stops the player after linger
	stop      context.CancelFunc
}

// add adds a listener and starts the player if it does not run.
func (c *class) add() *Listener {
	l := &Listener{c: c, ch: make(chan *chunk, 10)}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listeners[l] = struct{}{}
	if c.idle != nil {
		c.idle.Stop()
		c.idle = nil
	}
	if !c.running {
		c.running = true
		ctx, cancel := context.WithCancel(context.Background())
		c.stop = cancel
		go c.play(ctx)
	}
	return l
}

// remove removes a listener. After the last one, the player stops when
// no listener comes in the linger time.
func (c *class) remove(l *Listener) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.listeners, l)
	if len(c.listeners) == 0 && c.running && c.idle == nil {
		c.idle = time.AfterFunc(linger, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if len(c.listeners) == 0 && c.running {
				c.running = false
				c.idle = nil
				c.stop()
			}
		})
	}
}

// play reads the source in real time and sends each chunk to all the
// listeners until ctx ends. At the end of the source it opens it again,
// so the music loops. While the source cannot open, it sends silence.
func (c *class) play(ctx context.Context) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	var src source
	var retryAt time.Time
	got := 0 // the samples from src since it opened
	defer func() {
		if src != nil {
			src.Close()
		}
	}()
	buf := make([]int16, frameSamples)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if src == nil && time.Now().After(retryAt) {
			var err error
			if src, err = c.open(ctx); err != nil {
				c.log.Warn("moh: the music cannot start", "class", c.name, "err", err)
				src, retryAt = nil, time.Now().Add(retry)
			}
			got = 0
		}
		n := 0
		if src != nil {
			n = fill(src, buf)
			got += n
			if n == 0 {
				// The end of the files or of the stream: open it again,
				// so that the music loops. A source that gave less than
				// one second (no files that can play, or a program that
				// stops at once) waits before it opens again.
				src.Close()
				src = nil
				if got < 8000 {
					c.log.Warn("moh: the music stopped at once", "class", c.name)
					retryAt = time.Now().Add(retry)
				}
			}
		}
		clear(buf[n:])
		ck := new(chunk)
		for i, s := range buf {
			ck.ulaw[i], ck.alaw[i] = g711.EncodeULaw(s), g711.EncodeALaw(s)
		}
		c.mu.Lock()
		for l := range c.listeners {
			l.push(ck)
		}
		c.mu.Unlock()
	}
}

// fill reads until p is full or the source ends.
func fill(src tone.Source, p []int16) int {
	n := 0
	for n < len(p) {
		m := src.Read(p[n:])
		if m == 0 {
			break
		}
		n += m
	}
	return n
}

// Listener is one call on hold. It implements the music source of
// cn.Filter.
type Listener struct {
	c    *class
	ch   chan *chunk
	cur  *chunk
	used int // the bytes of cur that are used
	once sync.Once
}

// push gives a chunk to the listener. If the listener is 200 ms behind,
// the oldest chunk is dropped.
func (l *Listener) push(ck *chunk) {
	for {
		select {
		case l.ch <- ck:
			return
		default:
			select {
			case <-l.ch:
			default:
			}
		}
	}
}

// Fill writes the next music into p, encoded for codec. If no music is
// ready, it writes silence.
//
//   - codec: media.CodecPCMU or media.CodecPCMA. For another codec,
//     Fill writes nothing and returns false.
func (l *Listener) Fill(codec media.Codec, p []byte) bool {
	var silence byte
	switch codec {
	case media.CodecPCMU:
		silence = 0xff
	case media.CodecPCMA:
		silence = 0xd5
	default:
		return false
	}
	for len(p) > 0 {
		if l.cur == nil || l.used == frameSamples {
			select {
			case l.cur = <-l.ch:
				l.used = 0
			default:
				for i := range p {
					p[i] = silence
				}
				return true
			}
		}
		src := l.cur.ulaw[l.used:]
		if codec == media.CodecPCMA {
			src = l.cur.alaw[l.used:]
		}
		n := copy(p, src)
		p, l.used = p[n:], l.used+n
	}
	return true
}

// Close ends the hold of the listener.
func (l *Listener) Close() { l.once.Do(func() { l.c.remove(l) }) }

// Hold is the music on hold of one call. It listens to its class only
// while the call is on hold: a call that never holds opens no stream.
type Hold struct {
	s     *Server
	class string
	mu    sync.Mutex
	l     *Listener
}

// Hold returns the music of a class for one call. Close it at the end
// of the call.
//
//   - name: the class; "" is DefaultClass.
func (s *Server) Hold(name string) (*Hold, bool) {
	if s == nil {
		return nil, false
	}
	if name == "" {
		name = DefaultClass
	}
	if _, ok := s.classes[name]; !ok {
		return nil, false
	}
	return &Hold{s: s, class: name}, true
}

// Fill writes the next music into p, and starts to listen if the hold
// just started.
//
//   - codec: media.CodecPCMU or media.CodecPCMA.
func (h *Hold) Fill(codec media.Codec, p []byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.l == nil {
		l, err := h.s.Listen(h.class)
		if err != nil {
			return false
		}
		h.l = l
	}
	return h.l.Fill(codec, p)
}

// Idle stops the listening at the end of a hold.
func (h *Hold) Idle() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.l != nil {
		h.l.Close()
		h.l = nil
	}
}

// Close ends the music of the call.
func (h *Hold) Close() { h.Idle() }

// Music adapts a Server to module.Music.
type Music struct{ S *Server }

// MusicOnHold returns the music of a class for one call.
//
//   - class: the class name; "" is DefaultClass.
func (m Music) MusicOnHold(class string) (module.MusicStream, bool) {
	h, ok := m.S.Hold(class)
	if !ok {
		return nil, false
	}
	return h, true
}
