package dtmf

import (
	"context"
	"fmt"
	"time"

	"github.com/D-Modem/pbx/media"
)

// The timing of the keys that Send sends: each key is 100 ms long, and
// a pause of 60 ms follows it. Door stations and IVRs of carriers take
// keys of 40 ms and more.
const (
	sendPacket = 20 * time.Millisecond // the time between two event packets
	sendLength = 5                     // the packets of one key before its end packets
	sendEnds   = 3                     // the end packets (RFC 4733 section 2.5.1.4)
	sendPause  = 60 * time.Millisecond
)

// Send sends keys as telephone events (RFC 4733) in real time. Each key
// has packets with a growing duration, then three end packets.
//
//   - ep: the endpoint of the leg; its format gives the clock rate.
//   - keys: '0'-'9', '*', '#' and 'A'-'D'. ',' is a pause of 500 ms.
func Send(ctx context.Context, ep media.Endpoint, keys string) error {
	format := ep.Format()
	step := uint16(format.Rate * int(sendPacket/time.Millisecond) / 1000) // samples in one packet
	var seq uint16
	ts := uint32(time.Now().UnixNano())
	tick := time.NewTicker(sendPacket)
	defer tick.Stop()
	wait := func(d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	}
	for i := range len(keys) {
		if keys[i] == ',' {
			if err := wait(500 * time.Millisecond); err != nil {
				return err
			}
			continue
		}
		code, ok := media.EventCode(keys[i])
		if !ok {
			return fmt.Errorf("dtmf: %q is not a key", keys[i])
		}
		for n := range sendLength + sendEnds {
			end := n >= sendLength
			dur := step * uint16(min(n+1, sendLength))
			f := media.NewFrame(format, 0)
			f.Event, f.Marker, f.Seq, f.Timestamp = true, n == 0, seq, ts
			f.Payload = media.Event{Code: code, End: end, Volume: 10, Duration: dur}.Append(f.Payload)
			seq++
			if err := ep.WriteFrame(ctx, f); err != nil {
				return err
			}
			// The end packets go together, at the end of the key.
			if !end || n == sendLength+sendEnds-1 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
				}
			}
		}
		ts += uint32(step)*sendLength + uint32(format.Rate*int(sendPause/time.Millisecond)/1000)
		if err := wait(sendPause); err != nil {
			return err
		}
	}
	return nil
}
