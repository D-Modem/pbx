package sip

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
)

// TestTrunkPreset makes trunks from provider presets.
func TestTrunkPreset(t *testing.T) {
	dns := fakeDNS{}
	tr, err := newTrunk("t", TrunkConfig{Provider: "flowroute", User: "u", Password: "p"}, dns)
	if err != nil {
		t.Fatal(err)
	}
	if tr.host != "us-east-va.sip.flowroute.com" || !tr.cfg.Register || tr.cfg.Transport != "udp" {
		t.Errorf("flowroute: host %s %+v", tr.host, tr.cfg)
	}
	if tr.given.Host != "" {
		t.Error("the given configuration has the host of the preset")
	}
	tr, err = newTrunk("t", TrunkConfig{Provider: "sipgate", User: "u", Password: "p", Codecs: []string{"PCMU"}}, dns)
	if err != nil {
		t.Fatal(err)
	}
	if tr.cfg.Proxy != "sip.sipgate.de:5061" || tr.cfg.Transport != "tls" || tr.cfg.SRTP != "required" || !slices.Equal(tr.cfg.Codecs, []string{"PCMU"}) {
		t.Errorf("sipgate: %+v", tr.cfg)
	}
	// IP authentication: no password, no registration.
	tr, err = newTrunk("t", TrunkConfig{Provider: "telnyx"}, dns)
	if err != nil || tr.cfg.Register {
		t.Errorf("telnyx with no password: %v register %v", err, tr != nil && tr.cfg.Register)
	}
	// The trunk can set its own host.
	if tr, err = newTrunk("t", TrunkConfig{Provider: "twilio", Host: "acme.pstn.ashburn-ix.twilio.com"}, dns); err != nil || tr.host != "acme.pstn.ashburn-ix.twilio.com" {
		t.Errorf("twilio with a host: %v", err)
	}
	for _, bad := range []TrunkConfig{
		{Provider: "nope"},
		{Provider: "twilio"},
		{Provider: "voipms", Region: "mars"},
	} {
		if _, err := newTrunk("bad", bad, dns); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// TestTrunkGIN registers with "gin": the contact has no user and the
// bnc parameter (RFC 6140).
func TestTrunkGIN(t *testing.T) {
	users, reqs := make(chan string, 4), make(chan *sip.Request, 4)
	provider := newProvider(t, "tcp", nil, answerOpts{regAuth: providerAuth(), regUser: users, gotReq: reqs})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Transport, tc.Register, tc.GIN = "tcp", true, true
	tc.User, tc.AuthUser = "15550001111", "acct"
	cfg.Trunks["itsp"] = tc
	startPBX(t, cfg)

	_, req := waitRegister(t, users, reqs)
	c := req.Contact()
	if c.Address.User != "" || !c.Address.UriParams.Has("bnc") {
		t.Errorf("Contact %s, want no user and bnc", c.Value())
	}
	if v := c.Address.String(); !strings.Contains(v, ";bnc") || strings.Contains(v, "bnc=") {
		t.Errorf("Contact URI %s, want a bare bnc parameter", v)
	}
	for _, h := range []string{"Require", "Proxy-Require"} {
		if got := req.GetHeader(h); got == nil || got.Value() != "gin" {
			t.Errorf("%s: %v, want gin", h, got)
		}
	}
}

// TestTestTrunk sends OPTIONS to the server of a trunk.
func TestTestTrunk(t *testing.T) {
	provider := newProvider(t, "tcp", nil, answerOpts{code: 200})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Transport = "tcp"
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	probes, err := ch.TestTrunk(ctx, "itsp")
	if err != nil {
		t.Fatal(err)
	}
	want := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(provider.port))
	if len(probes) != 1 || probes[0].Server != want || probes[0].Err != nil || probes[0].Status == 0 {
		t.Fatalf("probes %+v, want one answer from %s", probes, want)
	}
	if _, err := ch.TestTrunk(ctx, "nope"); err == nil {
		t.Error("an unknown trunk: no error")
	}
}
