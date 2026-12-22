package clock

import (
	"context"
	"encoding/binary"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module/moduletest"
)

// TestMain runs the test binary as a fake sclock-render when
// DPBX_CLOCK_FAKE is set. It writes its arguments to the file in
// DPBX_CLOCK_LOG and 2 s of samples with the value 1234 to the path
// of the fourth argument after the options.
func TestMain(m *testing.M) {
	if os.Getenv("DPBX_CLOCK_FAKE") == "" {
		os.Exit(m.Run())
	}
	args := os.Args[1:]
	os.WriteFile(os.Getenv("DPBX_CLOCK_LOG"), []byte(strings.Join(args, " ")), 0o600)
	var pos []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-v" || args[i] == "-o" {
			i++
			continue
		}
		pos = append(pos, args[i])
	}
	if pos[0] == "none" {
		os.Stderr.WriteString("No voice 'none'")
		os.Exit(1)
	}
	f, _ := os.OpenFile(pos[3], os.O_WRONLY, 0)
	b := make([]byte, 32000) // 2 s
	for i := 0; i < len(b); i += 2 {
		binary.LittleEndian.PutUint16(b[i:], 1234)
	}
	f.Write(b)
	f.Close()
	os.Exit(0)
}

// newApp makes an app with the fake program.
func newApp(t *testing.T) (*App, string) {
	log := t.TempDir() + "/args"
	t.Setenv("DPBX_CLOCK_FAKE", "1")
	t.Setenv("DPBX_CLOCK_LOG", log)
	a := &App{cfg: Config{Command: os.Args[0], Voices: "/voices", Options: map[string]string{"tts_program_dectalk": "/bin/say"}}, now: time.Now}
	return a, log
}

func TestClock(t *testing.T) {
	a, log := newApp(t)
	c := moduletest.NewMediaCall()
	begin := time.Now()
	// time=1 ends the call during the second chunk.
	if err := a.Run(context.Background(), c, []string{"tim-pat-simmons", "Europe/London", "time=1"}); err != nil {
		t.Fatal(err)
	}
	if !c.Answered || c.Cause != 16 {
		t.Errorf("answered %v, cause %d", c.Answered, c.Cause)
	}
	args, _ := os.ReadFile(log)
	f := strings.Fields(string(args))
	if len(f) != 9 || f[1] != "/voices" || f[3] != "tts_program_dectalk=/bin/say" || f[4] != "tim-pat-simmons" ||
		f[6] != "3600" || f[7] != "/dev/stdout" || f[8] != "Europe/London" {
		t.Fatalf("args %q", f)
	}
	// The audio of the last chunk starts at a whole second after the
	// start of the call.
	if start, err := strconv.ParseInt(f[5], 10, 64); err != nil || start <= begin.Unix() || start > begin.Unix()+3 {
		t.Errorf("start %s, begin %d", f[5], begin.Unix())
	}
	fr, err := c.M.Out.ReadFrame(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := g711.EncodeULaw(1234); fr.Payload[0] != want {
		t.Errorf("first byte %#x, want %#x", fr.Payload[0], want)
	}
}

func TestClockErrors(t *testing.T) {
	a, _ := newApp(t)
	for _, args := range [][]string{{}, {"-o"}, {"tim", "time=0"}, {"none"}} {
		if err := a.Run(context.Background(), moduletest.NewMediaCall(), args); err == nil {
			t.Errorf("no error for %q", args)
		}
	}
	if (&App{}).Validate() == nil {
		t.Error("no error with no voices directory")
	}
}
