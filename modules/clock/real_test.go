package clock

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module/moduletest"
)

// TestRealClock runs the real sclock-render when DPBX_TEST_SCLOCK is
// its path and DPBX_TEST_SCLOCK_VOICES the voices directory.
func TestRealClock(t *testing.T) {
	bin, voices := os.Getenv("DPBX_TEST_SCLOCK"), os.Getenv("DPBX_TEST_SCLOCK_VOICES")
	if bin == "" {
		t.Skip("set DPBX_TEST_SCLOCK and DPBX_TEST_SCLOCK_VOICES")
	}
	a := &App{cfg: Config{Command: bin, Voices: voices}, now: time.Now}
	c := moduletest.NewMediaCall()
	if err := a.Run(context.Background(), c, []string{"tim-pat-simmons", "Europe/London", "time=12"}); err != nil {
		t.Fatal(err)
	}
	loud := 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		f, err := c.M.Out.ReadFrame(ctx)
		cancel()
		if err != nil {
			break
		}
		for _, b := range f.Payload {
			if s := g711.DecodeULaw(b); s > 2000 || s < -2000 {
				loud++
			}
		}
		f.Release()
	}
	if loud < 1000 {
		t.Errorf("%d loud samples in 12 s; the clock said nothing", loud)
	}
}
