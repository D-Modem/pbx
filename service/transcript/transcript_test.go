package transcript

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/system/store"
)

// fakeStore keeps the records in memory.
type fakeStore struct {
	pending []store.PendingRecording
	set     map[int64][3]string // state, transcript, summary
}

func (f *fakeStore) PendingRecordings(_ context.Context, _ int64, _ time.Time, limit int) ([]store.PendingRecording, error) {
	var out []store.PendingRecording
	for _, p := range f.pending {
		if _, done := f.set[p.ID]; !done && len(out) < limit {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeStore) SetTranscript(_ context.Context, id int64, state, text, summary string) error {
	f.set[id] = [3]string{state, text, summary}
	return nil
}

// fakeEngine gives one part for each loud channel: the left channel
// says "hello" at 0.5 s, the right channel says "hi" at 1.2 s and
// "bye" at 3 s.
type fakeEngine struct {
	err, chatErr error
	calls        int
	prompt       string
}

func (e *fakeEngine) TranscribeSegments(_ context.Context, b []byte, _ string) ([]ai.Segment, error) {
	e.calls++
	if e.err != nil {
		return nil, e.err
	}
	s, _, _ := wav.Decode(strings.NewReader(string(b)))
	if s[0] == 1000 {
		return []ai.Segment{{Start: 0.5, Text: " Hello,\n there. "}}, nil
	}
	return []ai.Segment{{Start: 1.2, Text: "Hi."}, {Start: 3, Text: "Bye."}}, nil
}

func (e *fakeEngine) Chat(_ context.Context, system, user string) (string, error) {
	e.prompt = system
	if e.chatErr != nil {
		return "", e.chatErr
	}
	return "A short call.", nil
}

// stereo writes a stereo WAV file at 8000 Hz: left and right are the
// values of all the samples of the two channels.
func stereo(t *testing.T, path string, left, right int16) {
	t.Helper()
	const n = 8000
	b := make([]byte, 44+n*4)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+n*4))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 2)
	binary.LittleEndian.PutUint32(b[24:], 8000)
	binary.LittleEndian.PutUint32(b[28:], 8000*4)
	binary.LittleEndian.PutUint16(b[32:], 4)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], n*4)
	for i := range n {
		binary.LittleEndian.PutUint16(b[44+4*i:], uint16(left))
		binary.LittleEndian.PutUint16(b[46+4*i:], uint16(right))
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*Worker, *fakeStore, *fakeEngine, string, *[]Result) {
	dir := t.TempDir()
	at := time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC)
	st := &fakeStore{set: map[int64][3]string{}}
	e := &fakeEngine{}
	var events []Result
	w := newWorker(Config{}, st, 1, e, dir, func(kind string, d any) {
		if kind == "call.transcript" {
			events = append(events, d.(Result))
		}
	}, slog.New(slog.DiscardHandler))
	w.now = func() time.Time { return at }
	add := func(id int64, file string, talk time.Duration) {
		st.pending = append(st.pending, store.PendingRecording{ID: id, CallID: "c" + string(rune('0'+id)), Src: "201",
			Dst: "5551234", Peer: "sip:202", Recording: file, Answered: at, Ended: at.Add(talk)})
	}
	stereo(t, filepath.Join(dir, "a.wav"), 1000, 2000)
	stereo(t, filepath.Join(dir, "quiet.wav"), 0, 0)
	add(1, filepath.Join(dir, "a.wav"), time.Minute)
	add(2, filepath.Join(dir, "a.wav"), 2*time.Second) // too short
	add(3, filepath.Join(dir, "quiet.wav"), time.Minute)
	add(4, "/etc/passwd", time.Minute) // not in the folder
	return w, st, e, dir, &events
}

func TestOnce(t *testing.T) {
	w, st, e, _, events := setup(t)
	if n := w.Once(context.Background()); n != 4 {
		t.Fatalf("Once: %d", n)
	}
	want := "[00:00] 201: Hello, there.\n[00:01] 202: Hi.\n[00:03] 202: Bye."
	if got := st.set[1]; got != [3]string{StateDone, want, "A short call."} {
		t.Errorf("record 1: %q", got)
	}
	for id, state := range map[int64]string{2: StateSkipped, 3: StateSkipped, 4: StateFailed} {
		if got := st.set[id]; got[0] != state || got[1] != "" {
			t.Errorf("record %d: %q", id, got)
		}
	}
	if e.calls != 2 || e.prompt != DefaultPrompt { // the quiet file makes no request
		t.Errorf("calls %d, prompt %q", e.calls, e.prompt)
	}
	if len(*events) != 4 || (*events)[0] != (Result{ID: 1, CallID: "c1", State: StateDone, Summary: "A short call."}) {
		t.Errorf("events %+v", *events)
	}
}

// TestNoServer: with no AI server, the records stay to do, and the next
// look does them.
func TestNoServer(t *testing.T) {
	w, st, e, _, _ := setup(t)
	e.err = ai.ErrNoServer
	if n := w.Once(context.Background()); n != 0 || st.set[1][0] != "" {
		t.Fatalf("Once: %d, %q", n, st.set[1])
	}
	e.err = nil
	e.chatErr = ai.ErrNoServer
	if w.Once(context.Background()); st.set[1][0] != "" {
		t.Fatalf("no llm server: %q", st.set[1])
	}
	e.chatErr = nil
	if w.Once(context.Background()); st.set[1][0] != StateDone {
		t.Fatalf("after: %q", st.set[1])
	}
}

// TestErrors: an error of the request marks the record failed; an
// error of the summary keeps the transcript.
func TestErrors(t *testing.T) {
	w, st, e, _, _ := setup(t)
	e.chatErr = errors.New("400 Bad Request")
	w.Once(context.Background())
	if got := st.set[1]; got[0] != StateDone || got[1] == "" || got[2] != "" {
		t.Errorf("summary error: %q", got)
	}
	w, st, e, _, _ = setup(t)
	e.err = errors.New("400 Bad Request")
	w.Once(context.Background())
	if got := st.set[1]; got[0] != StateFailed {
		t.Errorf("transcript error: %q", got)
	}
}

func TestNoSummary(t *testing.T) {
	w, st, e, _, _ := setup(t)
	w.summaries = false
	w.Once(context.Background())
	if got := st.set[1]; got[0] != StateDone || got[2] != "" || e.prompt != "" {
		t.Errorf("%q, prompt %q", got, e.prompt)
	}
}

func TestQuiet(t *testing.T) {
	loud := make([]int16, 16000)
	loud[12000] = 32000
	if quiet(loud, 8000) || !quiet(make([]int16, 16000), 8000) || !quiet(nil, 8000) {
		t.Error("quiet")
	}
}

// BenchmarkQuiet measures the check of one hour of a quiet channel.
func BenchmarkQuiet(b *testing.B) {
	s := make([]int16, 3600*8000)
	b.ReportAllocs()
	for b.Loop() {
		quiet(s, 8000)
	}
}
