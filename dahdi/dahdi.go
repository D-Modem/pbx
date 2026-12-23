// Package dahdi opens the channels of telephony cards (E1, T1 and
// ISDN basic rate) through the DAHDI drivers of Linux: the D channel
// of an ISDN line as HDLC frames, and the B channels as G.711 audio.
package dahdi

import (
	"context"
	"errors"
	"sync"

	"github.com/D-Modem/pbx/media"
)

// ErrNotSupported tells that this system has no DAHDI.
var ErrNotSupported = errors.New("dahdi: DAHDI needs Linux")

// BlockSize is the number of bytes of each B channel read and write:
// 20 ms of 8 kHz G.711.
const BlockSize = 160

// file is the part of a DAHDI channel file that the channels use.
type file interface {
	Read(b []byte) (int, error)
	Write(b []byte) error
	Close() error
}

// BChannel is a B channel: G.711 audio in 20 ms frames
// (media.Endpoint).
type BChannel struct {
	f      file
	format media.Format
	seq    uint16
	ts     uint32
	rmu    sync.Mutex
}

// Format returns the G.711 format of the channel.
func (b *BChannel) Format() media.Format { return b.format }

// ReadFrame reads 20 ms of audio.
func (b *BChannel) ReadFrame(ctx context.Context) (*media.Frame, error) {
	b.rmu.Lock()
	defer b.rmu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := media.NewFrame(b.format, BlockSize)
	n, err := b.f.Read(f.Payload)
	if err != nil {
		f.Release()
		return nil, err
	}
	f.Payload = f.Payload[:n]
	f.Seq, f.Timestamp = b.seq, b.ts
	b.seq++
	b.ts += uint32(n)
	return f, nil
}

// WriteFrame writes the audio of a frame. Events and comfort noise are
// dropped: DTMF on a B channel is in the audio.
func (b *BChannel) WriteFrame(_ context.Context, f *media.Frame) error {
	defer f.Release()
	if f.Event || f.CN || len(f.Payload) == 0 {
		return nil
	}
	return b.f.Write(f.Payload)
}

// Close closes the channel.
func (b *BChannel) Close() error { return b.f.Close() }

// DChannel is the D channel of an ISDN line: one HDLC frame for each
// read and write (q921.Transport).
type DChannel struct{ f file }

// ReadFrame reads one frame, without its FCS.
func (d *DChannel) ReadFrame(buf []byte) (int, error) {
	for {
		n, err := d.f.Read(buf)
		if err != nil {
			return 0, err
		}
		// The driver gives the frame with its two FCS bytes.
		if n > 2 {
			return n - 2, nil
		}
	}
}

// WriteFrame writes one frame. The driver replaces the two last bytes
// with the FCS.
func (d *DChannel) WriteFrame(b []byte) error {
	return d.f.Write(append(append(make([]byte, 0, len(b)+2), b...), 0, 0))
}

// Close closes the channel.
func (d *DChannel) Close() error { return d.f.Close() }
