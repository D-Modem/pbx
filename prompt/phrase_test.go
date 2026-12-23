package prompt

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// fakeVoice is a host with one prompt ("hello", 2 samples) and a speech
// engine that gives 3 samples for each text.
type fakeVoice struct{ spoken []string }

func (*fakeVoice) Prompt(_ context.Context, _ string, names ...string) ([]int16, error) {
	for _, n := range names {
		if n != "hello" {
			return nil, module.ErrNoPrompt
		}
	}
	return make([]int16, 2*len(names)), nil
}

func (f *fakeVoice) Speak(_ context.Context, text string) ([]int16, error) {
	f.spoken = append(f.spoken, text)
	return make([]int16, 3), nil
}

// length reads a source to its end and returns the number of samples.
func length(t *testing.T, src interface{ Read([]int16) int }) int {
	t.Helper()
	n, buf := 0, make([]int16, 64)
	for {
		k := src.Read(buf)
		if k == 0 {
			return n
		}
		n += k
	}
}

// TestPhrase checks that Phrase plays the prompts when all are there,
// and says the text when one is missing or the host has no prompts.
func TestPhrase(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	v := new(fakeVoice)
	for _, c := range []struct {
		p     module.Prompts
		names []string
		want  int
	}{
		{v, []string{"hello", "hello"}, 4},
		{v, []string{"hello", "missing"}, 3},
		{nil, []string{"hello"}, 3},
		{v, nil, 3},
	} {
		src, err := Phrase(context.Background(), c.p, v, "", c.names, "hello", log)
		if err != nil {
			t.Fatal(err)
		}
		if got := length(t, src); got != c.want {
			t.Errorf("%q: %d samples, want %d", c.names, got, c.want)
		}
	}
	if len(v.spoken) != 3 {
		t.Errorf("spoken %d times, want 3", len(v.spoken))
	}
}
