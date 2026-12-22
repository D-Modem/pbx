//go:build unix

package pool

import (
	"errors"
	"net/netip"
	"testing"
)

// TestTake takes all addresses, gives one back and takes it again.
// flock locks of two open files conflict also in one process, so one
// test process can check the rules.
func TestTake(t *testing.T) {
	p, err := New(t.TempDir(), netip.MustParseAddr("10.77.0.10"), netip.MustParseAddr("10.77.0.12"))
	if err != nil {
		t.Fatal(err)
	}
	var leases []*Lease
	for _, want := range []string{"10.77.0.10", "10.77.0.11", "10.77.0.12"} {
		l, err := p.Take()
		if err != nil || l.Addr.String() != want {
			t.Fatalf("Take = %v %v, want %s", l, err, want)
		}
		leases = append(leases, l)
	}
	if _, err := p.Take(); !errors.Is(err, ErrFull) {
		t.Fatalf("a full pool: %v, want ErrFull", err)
	}
	leases[1].Release()
	if l, err := p.Take(); err != nil || l.Addr.String() != "10.77.0.11" {
		t.Fatalf("after Release: %v %v, want 10.77.0.11", l, err)
	}
	if _, err := New(t.TempDir(), netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("10.0.0.1")); err == nil {
		t.Error("a reversed range is valid")
	}
}
