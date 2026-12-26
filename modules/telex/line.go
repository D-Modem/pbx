package telex

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/baudot"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/media/tone"
)

// The timing of a teleprinter line.
const (
	startLimit = 10 * time.Second // the time for the teleprinter to send its mark level
	clearTime  = 2 * time.Second  // the time with no signal after which the teleprinter is off
	drainLimit = 30 * time.Second // the longest wait for the printing of the backlog
	// charSamples are the samples of one character: the start bit,
	// five data bits and the stop bits.
	charSamples = 6*160 + 240
)

// line is a teleprinter on an ED1000 line: the audio of a call or a
// leg. D-PBX sends the mark tone while the line is online, and stops
// it to go offline.
type line struct {
	ep media.Endpoint

	mu     sync.Mutex
	enc    *baudot.Encoder
	online bool

	text    chan string   // the characters of the teleprinter
	started chan struct{} // closed at the first signal of the teleprinter
	ended   chan struct{} // closed when the signal stops or the call ends
	stop    context.CancelFunc
	once    sync.Once
	rest    string // the characters after the destination, for read
}

// newLine makes a teleprinter party on the audio of a call, and starts
// to send and to receive. The line is online.
//
//   - ctx: the call; the line stops when it ends.
//   - ep: the audio.
func newLine(ctx context.Context, ep media.Endpoint) *line {
	ctx, stop := context.WithCancel(ctx)
	l := &line{ep: ep, enc: baudot.NewEncoderFor(baudot.ED1000), online: true,
		text: make(chan string, 64), started: make(chan struct{}), ended: make(chan struct{}), stop: stop}
	go func() { _ = tone.NewPlayer(ep).Play(ctx, l, 0) }()
	go l.listen(ctx)
	return l
}

// Read gives the sound of the line to the player: the queued text and
// the mark tone, or silence when the line is offline.
//
//   - p: the samples to fill.
func (l *line) Read(p []int16) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.online {
		copy(p, l.enc.Read(len(p)))
	} else {
		clear(p)
	}
	return len(p)
}

// listen decodes the sound of the teleprinter until the signal stops
// or the call ends.
//
//   - ctx: the call.
func (l *line) listen(ctx context.Context) {
	defer close(l.ended)
	decode := g711.DecodeULaw
	if l.ep.Format().Codec == media.CodecPCMA {
		decode = g711.DecodeALaw
	}
	dec := baudot.NewDecoderFor(baudot.ED1000)
	var pcm []int16
	var out []byte
	var heard time.Time
	for {
		f, err := l.ep.ReadFrame(ctx)
		if err != nil {
			return
		}
		if f.Event {
			f.Release()
			continue
		}
		pcm = pcm[:0]
		for _, b := range f.Payload {
			pcm = append(pcm, decode(b))
		}
		f.Release()
		out = dec.Write(pcm, out[:0])
		switch {
		case dec.Carrier():
			if heard.IsZero() {
				close(l.started)
			}
			heard = time.Now()
		case !heard.IsZero() && time.Since(heard) > clearTime:
			return // the teleprinter stopped its signal: the end of the connection
		}
		if len(out) > 0 {
			select {
			case l.text <- string(out):
			case <-ctx.Done():
				return
			}
		}
	}
}

// waitStart waits for the signal of the teleprinter.
//
//   - ctx: ends the wait.
//
// It returns false when the teleprinter sends no signal in time.
func (l *line) waitStart(ctx context.Context) bool {
	select {
	case <-l.started:
		return true
	case <-time.After(startLimit):
	case <-l.ended:
	case <-ctx.Done():
	}
	return false
}

// read returns the characters of the teleprinter, and io.EOF when the
// teleprinter stops.
//
//   - ctx: ends the wait.
func (l *line) read(ctx context.Context) (string, error) {
	if l.rest != "" {
		t := l.rest
		l.rest = ""
		return t, nil
	}
	select {
	case t := <-l.text:
		return t, nil
	case <-l.ended:
		select {
		case t := <-l.text:
			return t, nil
		default:
			return "", io.EOF
		}
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// readLine reads characters until a line end or "+". The teleprinter
// prints its own characters.
//
//   - ctx: ends the wait.
//   - limit: the longest wait.
func (l *line) readLine(ctx context.Context, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var b strings.Builder
	for {
		t, err := l.read(ctx)
		if err != nil {
			return "", err
		}
		if i := strings.IndexAny(t, "\r\n+"); i >= 0 {
			b.WriteString(t[:i])
			l.rest = strings.TrimLeft(t[i+1:], "\r\n")
			return strings.TrimSpace(b.String()), nil
		}
		b.WriteString(t)
	}
}

// write queues text for the teleprinter.
//
//   - text: the text.
func (l *line) write(_ context.Context, text string) error {
	select {
	case <-l.ended:
		return io.EOF
	default:
	}
	l.mu.Lock()
	l.enc.Queue(text)
	l.mu.Unlock()
	return nil
}

// backlog gives the characters that the teleprinter did not get yet.
func (l *line) backlog() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return (l.enc.Pending() + charSamples - 1) / charSamples
}

// close prints the reason of a reject, waits for the backlog, and
// stops the signal: the line goes offline.
//
//   - reason: empty for a normal end.
func (l *line) close(reason string) {
	l.once.Do(func() {
		if reason != "" {
			l.write(context.Background(), "\r\n"+strings.ToUpper(reason)+"\r\n")
		}
		limit := time.Now().Add(drainLimit)
		for l.backlog() > 0 && time.Now().Before(limit) {
			select {
			case <-l.ended:
				limit = time.Now()
			case <-time.After(20 * time.Millisecond):
			}
		}
		l.mu.Lock()
		l.online = false
		l.mu.Unlock()
		time.Sleep(200 * time.Millisecond)
		l.stop()
	})
}
