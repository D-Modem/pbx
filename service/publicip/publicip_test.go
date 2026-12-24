package publicip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"

	"github.com/pion/stun/v3"
)

// quiet is a logger that writes nothing.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// stunServer answers each binding request with the mapped address a.
// It drops the first request, so that the client must send again.
func stunServer(t *testing.T, a netip.Addr) string {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		dropped := false
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if !dropped {
				dropped = true
				continue
			}
			req := &stun.Message{Raw: append([]byte(nil), buf[:n]...)}
			if req.Decode() != nil {
				continue
			}
			res := stun.MustBuild(stun.NewTransactionIDSetter(req.TransactionID), stun.BindingSuccess,
				&stun.XORMappedAddress{IP: a.AsSlice(), Port: 4000}, stun.Fingerprint)
			pc.WriteTo(res.Raw, from)
		}
	}()
	return pc.LocalAddr().String()
}

func TestSTUN(t *testing.T) {
	want := netip.MustParseAddr("198.51.100.20")
	s, err := parseSource("stun:" + stunServer(t, want))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Lookup(context.Background(), false)
	if err != nil || got != want {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
}

func TestHTTPSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "198.51.100.30")
	}))
	defer srv.Close()
	s, _ := parseSource(srv.URL)
	got, err := s.Lookup(context.Background(), false)
	if err != nil || got != netip.MustParseAddr("198.51.100.30") {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestInterfaceSource(t *testing.T) {
	old := interfaceAddrs
	defer func() { interfaceAddrs = old }()
	interfaceAddrs = func(string) ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("192.168.1.2"), Mask: net.CIDRMask(24, 32)},
			&net.IPNet{IP: net.ParseIP("198.51.100.40"), Mask: net.CIDRMask(32, 32)},
			&net.IPNet{IP: net.ParseIP("2001:db8::40"), Mask: net.CIDRMask(64, 128)},
		}, nil
	}
	s, _ := parseSource("interface:ppp0")
	if got, err := s.Lookup(context.Background(), false); err != nil || got != netip.MustParseAddr("198.51.100.40") {
		t.Errorf("v4: %v, %v", got, err)
	}
	if got, err := s.Lookup(context.Background(), true); err != nil || got != netip.MustParseAddr("2001:db8::40") {
		t.Errorf("v6: %v, %v", got, err)
	}
}

// fixedSource gives the address that the test sets, or an error.
type fixedSource struct {
	mu   sync.Mutex
	v4   netip.Addr
	err  error
	asks int
}

func (f *fixedSource) Lookup(context.Context, bool) (netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks++
	return f.v4, f.err
}

func TestWatcher(t *testing.T) {
	bad := &fixedSource{err: errors.New("down")}
	good := &fixedSource{v4: netip.MustParseAddr("198.51.100.1")}
	RegisterScheme("test-bad", func(string) (Source, error) { return bad, nil })
	RegisterScheme("test-good", func(string) (Source, error) { return good, nil })
	w, err := New(Config{Sources: []string{"test-bad:", "test-good:"}}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	var got []netip.Addr
	w.OnPublicIP(func(a netip.Addr) { got = append(got, a) })
	w.Check(context.Background())
	w.Check(context.Background()) // no change: no call
	if bad.asks != 2 || len(got) != 1 || got[0] != good.v4 {
		t.Fatalf("calls %v, asks of the first source %d", got, bad.asks)
	}
	// All sources fail: the last address stays.
	good.mu.Lock()
	good.err = errors.New("down")
	good.mu.Unlock()
	w.Check(context.Background())
	if w.PublicIP() != netip.MustParseAddr("198.51.100.1") || len(got) != 1 {
		t.Errorf("after a failure: %v, calls %v", w.PublicIP(), got)
	}
	good.mu.Lock()
	good.err, good.v4 = nil, netip.MustParseAddr("198.51.100.2")
	good.mu.Unlock()
	w.Check(context.Background())
	if len(got) != 2 || got[1] != good.v4 {
		t.Errorf("after a change: calls %v", got)
	}
	if _, err := New(Config{Sources: []string{"nothing:x"}}, quiet); err == nil {
		t.Error("an unknown scheme: no error")
	}
}
