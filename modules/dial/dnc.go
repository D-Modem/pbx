package dial

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// dncCheck is the time between two checks of the do-not-call file for
// a change.
const dncCheck = time.Minute

// doNotCall is a do-not-call list in a file: one number on each line.
// A line that starts with "#" is a comment. D-PBX compares the digits
// only, so "+1 (555) 123-4567" and "+15551234567" are one number. The
// list reads the file again when it changes.
type doNotCall struct {
	path string

	mu      sync.Mutex
	numbers map[string]bool
	mod     time.Time // the modification time of the file that was read
	checked time.Time // the last check for a change
	now     func() time.Time
}

// newDoNotCall reads a do-not-call file. An empty path is a list with
// no numbers.
func newDoNotCall(path string) (*doNotCall, error) {
	d := &doNotCall{path: path, numbers: map[string]bool{}, now: time.Now}
	if path == "" {
		return d, nil
	}
	if err := d.load(); err != nil {
		return nil, err
	}
	return d, nil
}

// digits returns the digits of a number.
func digits(n string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, n)
}

// load reads the file. The caller holds d.mu, or d is not shared yet.
func (d *doNotCall) load() error {
	f, err := os.Open(d.path)
	if err != nil {
		return fmt.Errorf("do_not_call: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fmt.Errorf("do_not_call: %w", err)
	}
	numbers := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if n := digits(line); n != "" {
			numbers[n] = true
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("do_not_call: %w", err)
	}
	d.numbers, d.mod, d.checked = numbers, st.ModTime(), d.now()
	return nil
}

// blocked tells if the list has a number. It reads the file again when
// it changed, at most once each dncCheck. If the new file cannot be
// read, the old list stays. A nil list has no numbers.
func (d *doNotCall) blocked(n string) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path != "" && d.now().Sub(d.checked) >= dncCheck {
		d.checked = d.now()
		if st, err := os.Stat(d.path); err == nil && !st.ModTime().Equal(d.mod) {
			_ = d.load()
		}
	}
	return d.numbers[digits(n)]
}
