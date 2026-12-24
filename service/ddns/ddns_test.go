package ddns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/service/dnsprov"
	"github.com/D-Modem/pbx/service/publicip"
)

// fakeUpdater records the updates and gives the error that the test
// sets.
type fakeUpdater struct {
	got []string
	err error
}

func (f *fakeUpdater) UpdateAddress(_ context.Context, name string, v4, v6 netip.Addr) error {
	f.got = append(f.got, fmt.Sprint(name, " ", v4, " ", v6))
	return f.err
}

func TestSync(t *testing.T) {
	f := &fakeUpdater{}
	u, err := New([]Name{{Name: "pbx.example.net", Provider: "p"}}, dnsprov.Set{"p": f}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	u.now = func() time.Time { return now }
	a := publicip.Addrs{V4: netip.MustParseAddr("198.51.100.1"), V6: netip.MustParseAddr("2001:db8::1")}
	ctx := context.Background()

	u.Sync(ctx, publicip.Addrs{}) // no address yet: no update
	u.Sync(ctx, a)
	u.Sync(ctx, a) // no change: no update
	if len(f.got) != 1 || f.got[0] != "pbx.example.net 198.51.100.1 invalid IP" {
		t.Fatalf("updates %q", f.got) // IPv6 is off for the name
	}
	now = now.Add(refreshEvery)
	u.Sync(ctx, a) // one day: the same address again
	if len(f.got) != 2 {
		t.Errorf("no refresh after one day: %q", f.got)
	}

	// A temporary error: the retry waits 1, then 2 minutes.
	f.err = errors.New("timeout")
	a.V4 = netip.MustParseAddr("198.51.100.2")
	u.Sync(ctx, a)
	u.Sync(ctx, a) // before the retry time
	now = now.Add(retryFirst)
	u.Sync(ctx, a)
	if len(f.got) != 4 {
		t.Errorf("retries: %d updates, want 4", len(f.got))
	}
	now = now.Add(retryFirst)
	u.Sync(ctx, a) // the wait is now 2 minutes
	if len(f.got) != 4 {
		t.Errorf("the retry did not wait longer: %d updates", len(f.got))
	}

	// A permanent error stops the tries.
	f.err = fmt.Errorf("%w: badauth", dnsprov.ErrPermanent)
	now = now.Add(time.Hour)
	u.Sync(ctx, a)
	now = now.Add(time.Hour)
	a.V4 = netip.MustParseAddr("198.51.100.3")
	u.Sync(ctx, a)
	if len(f.got) != 5 {
		t.Errorf("after a permanent error: %d updates, want 5", len(f.got))
	}

	if _, err := New([]Name{{Name: "x", Provider: "none"}}, dnsprov.Set{}, nil); err == nil {
		t.Error("an unknown provider: no error")
	}
	if _, err := New([]Name{{Name: "x", Provider: "p"}}, dnsprov.Set{"p": struct{}{}}, nil); err == nil {
		t.Error("a provider that cannot set addresses: no error")
	}
}
