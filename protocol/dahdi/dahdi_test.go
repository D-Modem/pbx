package dahdi

import (
	"bytes"
	"context"
	"testing"

	"github.com/D-Modem/pbx/media"
)

// fake is a channel file that records the writes and gives the reads.
type fake struct {
	reads  [][]byte
	writes [][]byte
}

func (f *fake) Read(b []byte) (int, error) {
	r := f.reads[0]
	f.reads = f.reads[1:]
	return copy(b, r), nil
}

func (f *fake) Write(b []byte) error {
	f.writes = append(f.writes, append([]byte(nil), b...))
	return nil
}

func (f *fake) Close() error { return nil }

func TestDChannelFCS(t *testing.T) {
	f := &fake{reads: [][]byte{{1, 2}, {0x00, 0x01, 0x7f, 0xaa, 0xbb}}}
	d := &DChannel{f: f}
	buf := make([]byte, 64)
	n, err := d.ReadFrame(buf)
	if err != nil || !bytes.Equal(buf[:n], []byte{0x00, 0x01, 0x7f}) {
		t.Errorf("% x %v", buf[:n], err)
	}
	d.WriteFrame([]byte{0x02, 0x01, 0x73})
	if !bytes.Equal(f.writes[0], []byte{0x02, 0x01, 0x73, 0, 0}) {
		t.Errorf("% x", f.writes[0])
	}
}

func TestBChannel(t *testing.T) {
	f := &fake{reads: [][]byte{bytes.Repeat([]byte{0xd5}, BlockSize), bytes.Repeat([]byte{0x55}, BlockSize)}}
	b := &BChannel{f: f, format: media.G711a20}
	ctx := context.Background()
	for i, want := range []byte{0xd5, 0x55} {
		fr, err := b.ReadFrame(ctx)
		if err != nil || len(fr.Payload) != BlockSize || fr.Payload[0] != want || fr.Timestamp != uint32(i*BlockSize) {
			t.Errorf("frame %d: %v", i, err)
		}
		fr.Release()
	}
	fr := media.NewFrame(media.G711a20, BlockSize)
	b.WriteFrame(ctx, fr)
	ev := media.NewFrame(media.G711a20, 4)
	ev.Event = true
	b.WriteFrame(ctx, ev)
	if len(f.writes) != 1 {
		t.Errorf("%d writes", len(f.writes))
	}
}
