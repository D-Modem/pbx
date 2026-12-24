package dial

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/amd"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
)

// talks is a number that answers and sends audio: sound for each
// duration at an even index, silence at an odd index.
func talks(parts ...time.Duration) behaviour {
	return func(context.Context) (module.Leg, error) {
		l := newLeg("talker")
		go func() {
			var pcm [160]int16
			for i, d := range parts {
				for range int(d / (20 * time.Millisecond)) {
					for j := range pcm {
						pcm[j] = 0
						if i%2 == 0 {
							pcm[j] = int16(6000 * math.Sin(2*math.Pi*300*float64(j)/8000))
						}
					}
					f := media.NewFrame(media.G711u20, 160)
					g711.EncodeTo(f.Payload, pcm[:], media.CodecPCMU)
					if l.pipe.WriteFrame(context.Background(), f) != nil {
						return
					}
				}
			}
		}()
		return l, nil
	}
}

// TestCampaignMachine checks that a campaign with detection gives a
// person to a member, and hangs up on a machine with the state
// "machine".
func TestCampaignMachine(t *testing.T) {
	a, _ := setupCampaign(t, QueueConfig{Members: []string{"sip:201"}}, CampaignConfig{Tries: 1, AMD: &amd.Options{Config: amd.Config{Total: 2000}}}, map[string]behaviour{
		"sip:201": agentAnswers(100 * time.Millisecond),
		"sip:1":   talks(4 * time.Second),                     // a long greeting
		"sip:2":   talks(400*time.Millisecond, 2*time.Second), // "Hello?"
	})
	a.AddNumbers("c", []string{"1", "2"})
	a.SetCampaign("c", true)
	waitFor(t, "results", func() bool { s := status(a); return s.Machine == 1 && s.Connected == 1 })
	nums, _ := a.Numbers("c")
	for _, n := range nums {
		if want := map[string]string{"1": NumberMachine, "2": NumberConnected}[n.Number]; n.State != want {
			t.Errorf("%s: %s, want %s", n.Number, n.State, want)
		}
	}
}
