package bus

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/D-Modem/pbx/media"
)

// roundTrip writes each message and reads it back.
func TestRoundTrip(t *testing.T) {
	msgs := []Message{
		&Hello{Role: RoleWorker, Caps: 3, Name: "dmodem-worker 1.0", Apps: "modem fax"},
		&Open{Format: media.G711a20, Mode: media.ModeData, App: "modem", Args: "bbs",
			Caller: "201", CallerName: "Front desk", Dialled: "9920"},
		&Open{Format: media.Format{Codec: media.CodecClearmode, Rate: 8000, Ptime: 20000000}, Mode: media.ModeData,
			App: "modem", Args: "isdn", Caller: "5550100", Dialled: "9921", Bearer: "v110 9600 async"},
		&Audio{Seq: 65535, Timestamp: 160, Payload: []byte{0x00, 0x55, 0xd5, 0xff}},
		&Event{Kind: EventConnect, Text: "CONNECT 52000/31200 V.92"},
		&Close{Cause: 16, Reason: "normal clearing"},
		&Ping{Nonce: 1 << 60},
		&Pong{Nonce: 7},
	}
	var buf bytes.Buffer
	w := NewWriter(&buf)
	for i, m := range msgs {
		if err := w.Write(uint32(i), m); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReader(&buf)
	for i, want := range msgs {
		h, got, err := r.Next()
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if h.Call != uint32(i) || h.Type != want.Type() {
			t.Fatalf("message %d: header %+v", i, h)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("message %d: got %+v, want %+v", i, got, want)
		}
	}
	if _, _, err := r.Next(); err != io.EOF {
		t.Fatalf("after the last message: %v, want EOF", err)
	}
}

// TestVersion1Bodies checks that bodies without the fields after
// version 1 parse, with empty strings for those fields.
func TestVersion1Bodies(t *testing.T) {
	var h Hello
	if err := h.parseBody([]byte{2, 0, 0, 0, 0, 0, 1, 'w'}); err != nil || h.Name != "w" || h.Apps != "" {
		t.Fatalf("Hello: %+v, %v", h, err)
	}
	full := (&Open{Format: media.G711u20, App: "fax", Args: "p"}).appendBody(nil)
	v1 := full[:len(full)-6] // without the three empty strings
	var o Open
	if err := o.parseBody(v1); err != nil || o.App != "fax" || o.Args != "p" || o.Caller != "" {
		t.Fatalf("Open: %+v, %v", o, err)
	}
	// A field that starts but ends early is an error.
	if err := o.parseBody(append(v1, 0, 5, 'x')); !errors.Is(err, ErrShort) {
		t.Fatalf("a cut field: %v, want ErrShort", err)
	}
}

// TestWireFormat checks the exact bytes of one message against the
// specification (docs/media-bus.md).
func TestWireFormat(t *testing.T) {
	var buf bytes.Buffer
	NewWriter(&buf).Write(0x01020304, &Close{Cause: 16, Reason: "ok"})
	want := []byte{
		1, 5, 0, 0, // version, type, flags
		1, 2, 3, 4, // call ID
		0, 0, 0, 6, // body length
		0, 16, // cause
		0, 2, 'o', 'k', // reason
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("bytes = % x\nwant    % x", buf.Bytes(), want)
	}
}

func TestReaderErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []byte
		want error
	}{
		{"version", []byte{2, 6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, ErrVersion},
		{"too long", []byte{1, 3, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1}, ErrTooLong},
		{"short body", []byte{1, 6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0}, ErrShort},
		{"unknown type", []byte{1, 99, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, ErrType},
		{"cut body", []byte{1, 6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 8, 0}, io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := NewReader(bytes.NewReader(tc.in)).Next()
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// FuzzReader makes sure that no input makes the reader panic, and that
// each message it accepts encodes back to the same bytes.
func FuzzReader(f *testing.F) {
	var seed bytes.Buffer
	w := NewWriter(&seed)
	w.Write(1, &Open{Format: media.G711u20, App: "fax"})
	w.Write(1, &Audio{Seq: 1, Payload: make([]byte, 160)})
	f.Add(seed.Bytes())
	f.Fuzz(func(t *testing.T, in []byte) {
		r := NewReader(bytes.NewReader(in))
		for {
			h, m, err := r.Next()
			if err != nil {
				return
			}
			var out bytes.Buffer
			if err := NewWriter(&out).Write(h.Call, m); err != nil {
				t.Fatal(err)
			}
			_, m2, err := NewReader(&out).Next()
			if err != nil || !reflect.DeepEqual(m, m2) {
				t.Fatalf("re-encode: %v, %+v != %+v", err, m, m2)
			}
		}
	})
}

// BenchmarkAudio is the cost of one 20 ms G.711 frame through the
// writer and the reader.
func BenchmarkAudio(b *testing.B) {
	var buf bytes.Buffer
	w, r := NewWriter(&buf), NewReader(&buf)
	m := &Audio{Payload: make([]byte, 160)}
	b.ReportAllocs()
	for b.Loop() {
		m.Seq++
		if err := w.Write(1, m); err != nil {
			b.Fatal(err)
		}
		if _, _, err := r.Next(); err != nil {
			b.Fatal(err)
		}
	}
}
