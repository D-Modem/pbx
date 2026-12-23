package prompt

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/asr"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/g711"
)

// Listen records the answer of a caller: it returns when det finds
// the end of the answer, when the caller presses a key, or after max.
//
//   - keys: the key reader of the call; its tap gets the audio.
//   - codec: the codec of the call, media.CodecPCMU or media.CodecPCMA.
//   - det: finds the end of the answer.
//   - max: the longest answer.
//
// It returns the samples at 8000 Hz, and the key that stopped the
// recording, or 0. Without speech, the samples are nil.
func Listen(ctx context.Context, keys *dtmf.Reader, codec media.Codec, det *asr.Detector, max time.Duration) ([]int16, byte, error) {
	var (
		mu      sync.Mutex
		samples []int16
		once    sync.Once
	)
	limit := int(max/time.Second) * asr.Rate
	done := make(chan struct{})
	block := make([]int16, 0, 320)
	keys.Flush()
	keys.Tap(func(f *media.Frame) {
		if f.CN {
			return
		}
		block = g711.DecodeTo(block[:0], f.Payload, codec)
		mu.Lock()
		defer mu.Unlock()
		samples = append(samples, block...)
		if det.Feed(block) || len(samples) >= limit {
			once.Do(func() { close(done) })
		}
	})
	defer keys.Tap(nil)

	// Wait for a key on a context that the end of the answer cancels.
	kctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		k   byte
		err error
	}
	res := make(chan result, 1)
	go func() {
		k, err := keys.Next(kctx, max+time.Second)
		res <- result{k, err}
	}()
	var r result
	select {
	case r = <-res:
	case <-done:
		cancel()
		<-res // the key reader is free again
		r = result{}
	}
	keys.Tap(nil)
	if r.err != nil && !errors.Is(r.err, dtmf.ErrTimeout) {
		return nil, 0, r.err
	}
	mu.Lock()
	defer mu.Unlock()
	if !det.Heard() {
		return nil, r.k, nil
	}
	return samples, r.k, nil
}
