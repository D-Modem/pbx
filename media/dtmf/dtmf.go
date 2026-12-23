// Package dtmf reads the keys that a caller presses, from the RFC 4733
// telephone events of a call.
package dtmf

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
)

// ErrTimeout tells that the caller pressed no key in time.
var ErrTimeout = errors.New("dtmf: no key in time")

// Reader reads the media of a call in its own goroutine and keeps the
// keys. The audio frames go to the function of Tap, or are dropped.
type Reader struct {
	tap  atomic.Pointer[func(*media.Frame)]
	stop context.CancelFunc
	keys chan byte
	done chan struct{} // closed when the read loop stops
	err  error         // why the read loop stopped; read it after done
}

// NewReader starts to read the media of a call. It reads until Stop,
// until ctx ends, or until the endpoint fails. Only one goroutine can
// read an endpoint, so nothing else must read ep before Stop returns.
//
//   - ep: the media of the call.
func NewReader(ctx context.Context, ep media.Endpoint) *Reader {
	ctx, stop := context.WithCancel(ctx)
	r := &Reader{stop: stop, keys: make(chan byte, 32), done: make(chan struct{})}
	go r.loop(ctx, ep)
	return r
}

// Stop stops the read loop and waits for it, so that another app can
// read the endpoint.
func (r *Reader) Stop() {
	r.stop()
	<-r.done
}

// loop reads frames and sends one key for each event. An event has
// many packets with the same timestamp, and its end packet is sent
// three times (RFC 4733 section 2.5.1.4), so loop sends the key at the
// first end packet of each timestamp.
func (r *Reader) loop(ctx context.Context, ep media.Endpoint) {
	defer close(r.done)
	var last uint32
	seen := false
	for {
		f, err := ep.ReadFrame(ctx)
		if err != nil {
			r.err = err
			return
		}
		if f.Event {
			if e, err := media.ParseEvent(f.Payload); err == nil && e.End && (!seen || f.Timestamp != last) {
				last, seen = f.Timestamp, true
				if d := e.Digit(); d != 0 {
					select {
					case r.keys <- d:
					default: // the caller pressed more keys than anyone reads
					}
				}
			}
		}
		if t := r.tap.Load(); t != nil && !f.Event {
			(*t)(f)
		}
		f.Release()
	}
}

// Tap gives each audio frame to fn, in the read goroutine, for example
// to record the caller. fn must copy what it keeps: the frame goes back
// to the pool after fn returns. A nil fn stops the tap.
func (r *Reader) Tap(fn func(*media.Frame)) {
	if fn == nil {
		r.tap.Store(nil)
		return
	}
	r.tap.Store(&fn)
}

// Next returns the next key.
//
//   - wait: the longest time to wait.
func (r *Reader) Next(ctx context.Context, wait time.Duration) (byte, error) {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case k := <-r.keys:
		return k, nil
	case <-r.done:
		return 0, r.err
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-t.C:
		return 0, ErrTimeout
	}
}

// Done returns a channel that closes when the read loop stops: after
// Stop, or when the endpoint fails, for example when the far end hangs
// up.
func (r *Reader) Done() <-chan struct{} { return r.done }

// Keys returns the channel of the keys, for a select that also waits
// for other events. A key read from it is not given to Next again.
func (r *Reader) Keys() <-chan byte { return r.keys }

// Flush drops the keys that the caller pressed before now.
func (r *Reader) Flush() {
	for {
		select {
		case <-r.keys:
		default:
			return
		}
	}
}

// Collect reads keys until the end key, max keys, or a timeout. The
// end key is not in the result.
//
//   - max: the most keys.
//   - end: the key that ends the entry, usually '#'.
//   - first: the time to wait for the first key.
//   - between: the time to wait for each next key. A timeout after
//     one or more keys ends the entry with no error.
func (r *Reader) Collect(ctx context.Context, max int, end byte, first, between time.Duration) (string, error) {
	var b strings.Builder
	wait := first
	for b.Len() < max {
		k, err := r.Next(ctx, wait)
		if errors.Is(err, ErrTimeout) && b.Len() > 0 {
			break
		}
		if err != nil {
			return b.String(), err
		}
		if k == end {
			break
		}
		b.WriteByte(k)
		wait = between
	}
	return b.String(), nil
}
