package webhook

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/system/api"
)

// testPolicy lets the tests reach their httptest servers on loopback.
var testPolicy = AddrPolicy{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}}

// TestPermits checks the addresses that the default policy refuses,
// and the effect of the allow list.
func TestPermits(t *testing.T) {
	var def AddrPolicy
	for _, c := range []struct {
		addr string
		ok   bool
	}{
		{"8.8.8.8", true},
		{"2606:4700::1111", true},
		{"127.0.0.1", false},
		{"::1", false},
		{"169.254.169.254", false},
		{"::ffff:169.254.169.254", false},
		{"10.1.2.3", false},
		{"172.20.0.1", false},
		{"192.168.1.1", false},
		{"100.64.0.1", false},
		{"0.0.0.0", false},
		{"fd00::1", false},
		{"fe80::1", false},
		{"239.1.1.1", false},
	} {
		if got := def.Permits(netip.MustParseAddr(c.addr)); got != c.ok {
			t.Errorf("%s: permitted %v, want %v", c.addr, got, c.ok)
		}
	}
	p, err := ParseAddrPolicy([]string{"192.168.1.0/24", "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Permits(netip.MustParseAddr("192.168.1.40")) || !p.Permits(netip.MustParseAddr("127.0.0.1")) {
		t.Error("the allow list must permit its networks")
	}
	if p.Permits(netip.MustParseAddr("192.168.2.1")) || p.Permits(netip.MustParseAddr("127.0.0.2")) {
		t.Error("the allow list must not permit other private addresses")
	}
	if _, err := ParseAddrPolicy([]string{"lan"}); err == nil {
		t.Error("a bad network must be an error")
	}
}

// TestClientBlocks checks that the client of the policy refuses a
// connection to loopback, and to link-local after a redirect from a
// permitted receiver.
func TestClientBlocks(t *testing.T) {
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer inner.Close()

	// The default policy refuses loopback.
	if _, err := post(context.Background(), AddrPolicy{}.Client(time.Second), inner.URL, nil, []byte("{}")); !errors.Is(err, ErrBlockedAddr) {
		t.Fatalf("loopback: err %v, want ErrBlockedAddr", err)
	}

	// A receiver on 127.0.0.1, which the policy permits, redirects to
	// the metadata service of a cloud server, which it does not permit.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	only4 := AddrPolicy{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	if _, err := post(context.Background(), only4.Client(time.Second), redir.URL, nil, []byte("{}")); !errors.Is(err, ErrBlockedAddr) {
		t.Fatalf("redirect: err %v, want ErrBlockedAddr", err)
	}
}

// TestRegistryBlocksLocal checks that a webhook of the API to a local
// address is not sent with the default policy.
func TestRegistryBlocksLocal(t *testing.T) {
	rcv := &receiver{}
	target := httptest.NewServer(rcv)
	defer target.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := api.NewHub()
	reg, err := NewRegistry(ctx, hub, "", AddrPolicy{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	added, err := reg.AddHook(api.HookSpec{URL: target.URL})
	if err != nil {
		t.Fatal(err)
	}
	// Stop the sender before the end of the test, so that it does not
	// run in the next tests.
	defer reg.RemoveHook(added.ID)
	if _, err := reg.AddHook(api.HookSpec{URL: "http://admin:pw@example.com/"}); !errors.Is(err, api.ErrBadHook) {
		t.Fatalf("a URL with a password: err %v, want ErrBadHook", err)
	}
	hub.CallStarted(core.CallInfo{ID: "c1", From: "201", Dest: "600"})
	time.Sleep(200 * time.Millisecond)
	if rcv.count() != 0 {
		t.Fatalf("the local receiver got %d requests, want 0", rcv.count())
	}
}

// TestPostRefusesBadURL checks the check of the URL before a request.
func TestPostRefusesBadURL(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "gopher://x/", "http://u:p@x/"} {
		if _, err := post(context.Background(), http.DefaultClient, u, nil, nil); err == nil {
			t.Errorf("%s: no error", u)
		}
	}
}
