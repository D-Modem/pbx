package sip

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
	"github.com/D-Modem/pbx/protocol/sdp"
	"github.com/D-Modem/pbx/system/network"
)

// testNetworks are two networks on loopback addresses: "voice" for
// phones and "inet" for trunks, with a public address.
var testNetworks = network.Set{
	"voice": {Role: network.RoleVoice, Address: "127.0.0.1"},
	"inet":  {Role: network.RoleInternet, Address: "127.0.0.2", Public: "203.0.113.7"},
}

// startNetworks loads channel.sip with one socket on each test network.
func startNetworks(t *testing.T) *Channel {
	t.Helper()
	cfg := Config{Addr: "127.0.0.1:0", Users: map[string]string{"201": "a"},
		Listen: []ListenConfig{{Network: "voice"}, {Network: "inet", NoRegister: true}}}
	sw := core.NewSwitch(slog.New(slog.NewTextHandler(io.Discard, nil)))
	sw.SetNetworks(testNetworks)
	m, err := module.Load("channel.sip", sw.Host("channel.sip", testHost{cfg}.Decode))
	if err != nil {
		t.Fatal(err)
	}
	ch := m.(*Channel)
	sw.AddChannel(ch)
	dp, err := core.NewDialplanContexts(map[string]core.Context{core.ContextLocal: {Routes: testRoutes}}, func(id string) module.Host { return sw.Host(id, nil) })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ch.Receive(ctx, dp) }()
	t.Cleanup(func() {
		cancel()
		<-done
		ch.Close()
		dp.Close()
	})
	return ch
}

// epURI returns the URI of a user on one endpoint of the channel.
func epURI(ch *Channel, i int, user string) sip.Uri {
	a := ch.eps[i].localAddr()
	return sip.Uri{Scheme: "sip", User: user, Host: a.Addr().String(), Port: int(a.Port())}
}

// TestNetworks checks the sockets of two networks: each binds to its
// address, REGISTER is refused where no phones may register, and the
// SDP of a call gives the address of the network of the call.
func TestNetworks(t *testing.T) {
	ch := startNetworks(t)
	if len(ch.eps) != 2 || ch.eps[0].bind.String() != "127.0.0.1" || ch.eps[1].bind.String() != "127.0.0.2" {
		t.Fatalf("endpoints: %v %v", ch.eps[0].bind, ch.eps[1].bind)
	}
	notify, info := make(chan *sip.Request, 2), make(chan *sip.Request, 1)
	p := newPhone(t, "201", &answerOpts{code: 486, gotNotify: notify, gotInfo: info})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	register := func(i int) int {
		t.Helper()
		req := sip.NewRequest(sip.REGISTER, epURI(ch, i, "201"))
		req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:201@127.0.0.1:%d>", p.port)))
		res, err := p.cli.Do(ctx, req)
		if err == nil && res.StatusCode == 401 {
			res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "201", Password: "a"})
		}
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if code := register(1); code != 403 {
		t.Fatalf("REGISTER on the internet network: %d, want 403", code)
	}
	if code := register(0); code != 200 {
		t.Fatalf("REGISTER on the voice network: %d", code)
	}
	if b, ok := ch.Registered("201"); !ok || b.Network != "voice" {
		t.Fatalf("binding %+v", b)
	}

	// The SDP answer of a call on each network.
	for i, want := range []string{"127.0.0.1", "203.0.113.7"} {
		if got := answerAddr(t, ctx, p, epURI(ch, i, "600")); got != want {
			t.Errorf("network %s: SDP address %s, want %s", ch.eps[i].name, got, want)
		}
	}

	// A NOTIFY with no dialog, for example to make a phone read its
	// configuration again.
	if err := ch.Notify(ctx, "201", "check-sync"); err != nil {
		t.Fatal(err)
	}
	select {
	case n := <-notify:
		if n.GetHeader("Event").Value() != "check-sync" {
			t.Fatalf("NOTIFY event %q", n.GetHeader("Event").Value())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no NOTIFY")
	}
	if err := ch.Notify(ctx, "999", "check-sync"); err == nil {
		t.Fatal("NOTIFY to a user that is not registered")
	}

	// An INFO with a body, as the uaCSTA control of a desk phone.
	if err := ch.PhoneRequest(ctx, "201", PhoneMessage{Method: "INFO", ContentType: "application/csta+xml", Body: []byte("<HoldCall/>")}); err != nil {
		t.Fatal(err)
	}
	select {
	case n := <-info:
		if n.GetHeader("Content-Type").Value() != "application/csta+xml" || string(n.Body()) != "<HoldCall/>" {
			t.Fatalf("INFO %s", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no INFO")
	}
}

// answerAddr makes a call and returns the address in the SDP answer.
func answerAddr(t *testing.T, ctx context.Context, p *phone, to sip.Uri) string {
	t.Helper()
	m, err := rtp.Listen(netip.MustParseAddrPort("127.0.0.1:0"), rtp.SessionConfig{Format: media.G711u20, PT: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	offer := &sdp.Session{Origin: "test", ID: 1, Addr: m.LocalAddr(), SendRecv: "sendrecv", Codecs: []sdp.Codec{sdp.PCMU}, Ptime: 20 * time.Millisecond}
	dlg, err := p.dialogs.Invite(ctx, to, offer.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	defer dlg.Close()
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{Username: "201", Password: "a"}); err != nil {
		t.Fatal(err)
	}
	// The public address of the internet network is not real: the ACK
	// and BYE to it get no answer, so they get a short time.
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	dlg.Ack(short)
	defer dlg.Bye(short)
	ans, err := sdp.Parse(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	return ans.Addr.Addr().String()
}

// TestListenErrors checks the configuration errors of Listen.
func TestListenErrors(t *testing.T) {
	for _, l := range [][]ListenConfig{
		{{Network: "nope"}},
		{{Network: "voice"}, {Network: "voice"}},
	} {
		c := &Channel{cfg: Config{Addr: "127.0.0.1:0", Listen: l}}
		if _, err := c.specs(testNetworks); err == nil {
			t.Errorf("no error for %+v", l)
		}
	}
}

// TestTrunkNetwork checks that a trunk uses the socket of its network,
// and that a network with no socket is an error.
func TestTrunkNetwork(t *testing.T) {
	ch := startNetworks(t)
	if ep := ch.endpointNamed("inet"); ep.bind.String() != "127.0.0.2" || ep.offerAddr().String() != "203.0.113.7" {
		t.Fatalf("inet endpoint: bind %v, offer %v", ep.bind, ep.offerAddr())
	}
	err := ch.Reconfigure(nil, map[string]TrunkConfig{"t": {Host: "127.0.0.1", Network: "mgmt"}})
	if err == nil {
		t.Fatal("no error for a trunk on a network with no socket")
	}
	if err := ch.Reconfigure(nil, map[string]TrunkConfig{"t": {Host: "127.0.0.1", Network: "inet"}}); err != nil {
		t.Fatal(err)
	}
}
