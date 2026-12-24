package sip

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emiago/sipgo"
)

// TestBranchIdle checks an idle branch node: it refuses REGISTER and
// calls with 503, and takes them again when it serves. Ping gets an
// answer from a running channel and an error from a closed port.
func TestBranchIdle(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch.SetBranchIdle(true)
	p := newPhone(t, "201", nil)
	res, err := p.register(ctx, ch, "a")
	if err != nil || res.StatusCode != 503 || res.GetHeader("Retry-After") == nil {
		t.Fatalf("idle REGISTER: %v %v", res, err)
	}
	_, _, err = dataCall(t, ch, p, "600", "a")
	if re, ok := errors.AsType[*sipgo.ErrDialogResponse](err); !ok || re.Res.StatusCode != 503 {
		t.Fatalf("idle call: %v, want 503", err)
	}
	ch.SetBranchIdle(false)
	if res, err := p.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("REGISTER: %v %v", res, err)
	}

	other := startPBX(t, Config{})
	if err := other.Ping(ctx, ch.LocalAddr().String()); err != nil {
		t.Errorf("ping: %v", err)
	}
	short, stop := context.WithTimeout(ctx, 500*time.Millisecond)
	defer stop()
	if err := other.Ping(short, "127.0.0.1:9"); err == nil {
		t.Error("ping to a closed port: no error")
	}
}
