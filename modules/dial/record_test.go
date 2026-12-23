package dial

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// TestRecordOption records a bridge, and checks that the call record
// gets the file and the target that answered.
func TestRecordOption(t *testing.T) {
	dir := t.TempDir()
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	leg := newLeg("b-leg")
	sw.AddChannel(&fakeChannel{targets: map[string]behaviour{"sip:202": answerAfter(0, leg)}})
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error {
		v.(*Config).RecordDir = dir
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)

	notes := &module.Notes{}
	ctx := module.WithDialled(module.WithNotes(context.Background(), notes), "202")
	call := newCall()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, call, []string{"sip:202", "nocn", "record"}) }()
	waitAnswer(t, call)
	for range 10 {
		f := media.NewFrame(media.G711u20, 160)
		call.pipe.WriteFrame(ctx, f)
		time.Sleep(20 * time.Millisecond)
	}
	leg.drop()
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	peer, path := notes.Get()
	if peer != "sip:202" {
		t.Errorf("peer %q", peer)
	}
	if !strings.HasPrefix(path, dir+"/") || !strings.HasSuffix(path, "-test-202-test.wav") {
		t.Fatalf("recording %q", path)
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() <= 44 {
		t.Fatalf("recording file: %v %v", st, err)
	}
}

// TestSafeName checks that a file name part keeps only safe characters.
func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"201": "201", "../../etc/passwd": "etcpasswd", "": "x", "+1555 123": "+1555123",
		strings.Repeat("9", 40): strings.Repeat("9", 32),
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}
