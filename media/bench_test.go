package media

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// BenchmarkFrame compares a pooled frame with a new allocation for each
// 20 ms G.711 packet.
func BenchmarkFrame(b *testing.B) {
	b.Run("pool", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			NewFrame(G711u20, 160).Release()
		}
	})
	b.Run("alloc", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			f := &Frame{Format: G711u20}
			f.Payload = f.buf[:160]
			sink = f
		}
	})
}

var sink *Frame

// BenchmarkRelayConcurrent is a synthetic load: many calls at the same
// time, each with a relay that copies G.711 frames between two pipes.
// The result is the cost of one frame through one relay, with all the
// calls in competition for the CPUs. It has no 20 ms pacing, so it
// measures the CPU cost and not the delay.
func BenchmarkRelayConcurrent(b *testing.B) {
	for _, calls := range []int{1, 100, 2000} {
		b.Run(fmt.Sprintf("calls=%d", calls), func(b *testing.B) {
			b.ReportAllocs()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			perCall := max(b.N/calls, 1)

			var wg sync.WaitGroup
			b.ResetTimer()
			for range calls {
				src, dst := NewPipe(G711u20, 8), NewPipe(G711u20, 8)
				go Relay(ctx, ModeData, src, dst)
				wg.Add(2)
				// The sender is the far end of the call.
				go func() {
					defer wg.Done()
					for i := range perCall {
						f := NewFrame(G711u20, 160)
						f.Seq = uint16(i)
						src.WriteFrame(ctx, f)
					}
				}()
				// The receiver is the near end of the call.
				go func() {
					defer wg.Done()
					for range perCall {
						f, err := dst.ReadFrame(ctx)
						if err != nil {
							return
						}
						f.Release()
					}
				}()
			}
			wg.Wait()
		})
	}
}
