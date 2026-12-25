package modem

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/D-Modem/dmodem-go/async"
	"github.com/D-Modem/dmodem-go/g711"
	"github.com/D-Modem/dmodem-go/pump"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// TestCall calls app.modem from a Go modem pump. The app's program is
// cat, so the data comes back.
func TestCall(t *testing.T) {
	a := &App{}
	if err := a.Provision(nil); err != nil {
		t.Fatal(err)
	}
	call := moduletest.NewMediaCall()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	notes := &module.Notes{}
	done := make(chan error, 1)
	go func() { done <- a.Run(module.WithNotes(ctx, notes), call, []string{"exec=cat"}) }()

	var tx async.Tx
	var got []byte
	rx := async.Rx{Deliver: func(b byte) { got = append(got, b) }}
	p, err := pump.New(pump.Config{ID: pump.V22bis, Caller: true, Source: &tx, Sink: &rx})
	if err != nil {
		t.Fatal(err)
	}
	in, out := make([]int16, 160), make([]int16, 160)
	msg := []byte("app.modem in the D-PBX process")
	// The answerer looks for V.42 for 3*T400 (2.25 s) after the connect
	// and drops what comes in that time, so the caller sends 3 s later.
	connected := -1
	for f := 0; f < 1500 && !bytes.Contains(got, msg); f++ {
		if p.Process(in, out) == pump.Connect && connected < 0 {
			connected = f
		}
		if connected >= 0 && f == connected+150 {
			tx.Write(msg)
		}
		fr := media.NewFrame(media.G711u20, 160)
		g711.Encode(g711.ULaw, fr.Payload, out)
		fr.Seq, fr.Timestamp = uint16(f), uint32(f*160)
		if err := call.M.In.WriteFrame(ctx, fr); err != nil {
			t.Fatal(err)
		}
		back, err := call.M.Out.ReadFrame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		g711.Decode(g711.ULaw, in, back.Payload)
		back.Release()
	}
	if !bytes.Contains(got, msg) {
		t.Fatalf("echo %q", got)
	}
	if call.Mode != media.ModeData || !call.Answered {
		t.Errorf("mode %v, answered %v", call.Mode, call.Answered)
	}

	// The caller stops: the modem loses the carrier and the app hangs up.
	clear(out)
	for range 200 {
		fr := media.NewFrame(media.G711u20, 160)
		g711.Encode(g711.ULaw, fr.Payload, out)
		if call.M.In.WriteFrame(ctx, fr) != nil {
			break
		}
		// (After the end the app sends no frame: wait a short time.)
		rctx, rcancel := context.WithTimeout(ctx, 100*time.Millisecond)
		if back, err := call.M.Out.ReadFrame(rctx); err == nil {
			back.Release()
		}
		rcancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			if call.Cause != causeNormal {
				t.Errorf("cause %d", call.Cause)
			}
			// The line report of the call record.
			n := notes.Modem()
			if n.Modulation != "V.22bis" || n.RxRate != 2400 || n.TxRate != 2400 || n.Reason != "NO CARRIER" ||
				n.Handshake <= 0 || n.Handshake > 10*time.Second || n.BytesIn < int64(len(msg)) || n.BytesOut < int64(len(msg)) {
				t.Errorf("modem note = %+v", n)
			}
			return
		default:
		}
	}
	t.Fatal("the app did not end after the carrier loss")
}

// TestSettings checks the arguments of a route.
func TestSettings(t *testing.T) {
	a := &App{cfg: Config{TCP: "127.0.0.1:2323"}}
	if _, id, err := a.settings([]string{"modulation=v21"}); err != nil || id != pump.V21 {
		t.Errorf("modulation=v21: %v %v", id, err)
	}
	if _, id, err := a.settings([]string{"modulation=v32b"}); err != nil || id != pump.V32bis {
		t.Errorf("modulation=v32b: %v %v", id, err)
	}
	if _, _, err := a.settings([]string{"modulation=V34"}); err == nil {
		t.Error("V34 is not in the Go modem yet")
	}
	if _, _, err := (&App{}).settings(nil); err == nil {
		t.Error("no tcp and no exec must fail")
	}
}
