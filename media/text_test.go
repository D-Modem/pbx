package media

import (
	"context"
	"slices"
	"testing"
)

// TestTextLine checks the lines of typed text: the erase character and
// the four kinds of line end.
func TestTextLine(t *testing.T) {
	var l TextLine
	got := l.Write("helx\blo\r\nnext\u2028a\rb\nc\b\bd")
	if want := []string{"hello", "next", "a", "b"}; !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
	if l.Pending() != "d" {
		t.Errorf("pending %q", l.Pending())
	}
	if l.Write("\ufeffe") != nil || l.Flush() != "de" || l.Pending() != "" {
		t.Error("flush")
	}
	// An LF after a CR in a later write is still one line end.
	l.Write("x\r")
	if got := l.Write("\ny\n"); !slices.Equal(got, []string{"y"}) {
		t.Errorf("split CR LF: %q", got)
	}
}

// textPipe is a text endpoint that keeps what it gets and gives the
// texts of in.
type textPipe struct {
	in  chan string
	out chan string
}

// ReadText gives the next text of in.
func (p *textPipe) ReadText(ctx context.Context) (string, error) {
	select {
	case s, ok := <-p.in:
		if !ok {
			return "", ErrClosed
		}
		return s, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// WriteText keeps the text.
func (p *textPipe) WriteText(_ context.Context, s string) error {
	p.out <- s
	return nil
}

// TestRelayText checks that the relay copies text in both directions
// and stops when one side ends.
func TestRelayText(t *testing.T) {
	a := &textPipe{in: make(chan string, 1), out: make(chan string, 1)}
	b := &textPipe{in: make(chan string, 1), out: make(chan string, 1)}
	done := make(chan error)
	go func() { done <- RelayText(context.Background(), a, b) }()
	a.in <- "from a"
	if got := <-b.out; got != "from a" {
		t.Errorf("b got %q", got)
	}
	b.in <- "from b"
	if got := <-a.out; got != "from b" {
		t.Errorf("a got %q", got)
	}
	close(a.in)
	if err := <-done; err != ErrClosed {
		t.Errorf("relay ended with %v", err)
	}
}
