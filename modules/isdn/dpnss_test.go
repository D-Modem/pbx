package isdn

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// TestDPNSS makes calls between two DPNSS spans: PBX A (network side)
// and PBX B (user side).
func TestDPNSS(t *testing.T) {
	w := newWire()
	a, _ := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "dpnss", Side: "network"}, end{w, 0})
	_, rb := start(t, SpanConfig{Name: "tie", Channel: 1, Protocol: "dpnss", Context: "from-a"}, end{w, 1})
	caller := guard.Caller{User: "201", Name: "Zoë Smith", Diverted: "202", DivertReason: guard.DivertNoAnswer}
	l := dialUp(t, a, "isdn:4201@tie", module.DialOptions{Caller: caller})
	if d := <-rb.dests; d != "4201" {
		t.Errorf("dest %q", d)
	}
	c := <-rb.callers
	if c.User != "201" || c.Name != "Zoe Smith" || c.Diverted != "202" || c.DivertReason != guard.DivertNoAnswer ||
		c.Trunk != "tie" || c.Context != "from-a" {
		t.Errorf("caller %+v", c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m := l.Media()
	f := media.NewFrame(m.Format(), 160)
	f.Payload[3] = 42
	m.WriteFrame(ctx, f)
	if got, err := m.ReadFrame(ctx); err != nil || got.Payload[3] != 42 {
		t.Fatalf("echo: %v", err)
	}
	l.Hangup(ctx, 16)
	// The number 17 is busy at PBX B.
	_, err := a.Dial(ctx, "isdn:17@tie", module.DialOptions{})
	var de *module.DialError
	if !errors.As(err, &de) || de.Cause != 17 {
		t.Errorf("busy: %v", err)
	}
	for _, bad := range []string{"isdn:+4420@tie", "isdn:*72@tie"} {
		if _, err := a.Dial(ctx, bad, module.DialOptions{}); !errors.As(err, &de) || de.Cause != 28 {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if _, err := a.Dial(ctx, "isdn:4201@tie", module.DialOptions{Mode: media.ModeData}); !errors.As(err, &de) || de.Cause != 65 {
		t.Errorf("data: %v", err)
	}
}
