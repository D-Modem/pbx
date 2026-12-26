package sipprov

import (
	"slices"
	"strings"
	"testing"
)

func TestHostFor(t *testing.T) {
	for _, c := range []struct{ name, account, region, want string }{
		{"telnyx", "", "", "sip.telnyx.com"},
		{"twilio", "acme", "", "acme.pstn.twilio.com"},
		{"flowroute", "", "", "us-east-va.sip.flowroute.com"},
		{"voipms", "", "montreal", "montreal.voip.ms"},
		{"vonage", "acme", "eu", "acme.sip-eu.vonage.com"},
		{"signalwire", "acme", "", "acme.sip.signalwire.com"},
		{"plivo", "21784177241578", "", "21784177241578.zt.plivo.com"},
		{"teams", "", "", "sip.pstnhub.microsoft.com:5061"},
		{"zoom", "203.0.113.10", "", "203.0.113.10"},
		{"callcentric", "", "", "sip.callcentric.net"},
	} {
		p, ok := Find(c.name)
		if !ok {
			t.Fatalf("no preset %s", c.name)
		}
		if got, err := p.HostFor(c.account, c.region); err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, err, c.want)
		}
	}
	tw, _ := Find("Twilio")
	if _, err := tw.HostFor("", ""); err == nil {
		t.Error("twilio with no account: no error")
	}
	fr, _ := Find("flowroute")
	if _, err := fr.HostFor("", "mars"); err == nil {
		t.Error("an unknown region: no error")
	}
}

// TestPresets checks that the table is in order and complete.
func TestPresets(t *testing.T) {
	if !slices.IsSortedFunc(Presets, func(a, b Preset) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) }) {
		t.Error("the presets are not in the order of Title")
	}
	for _, p := range Presets {
		if strings.Contains(p.Host, "{region}") != (len(p.Regions) > 0) {
			t.Errorf("%s: the {region} field and Regions do not agree", p.Name)
		}
		if !slices.Contains([]string{"udp", "tcp", "tls", "auto"}, p.Transport) {
			t.Errorf("%s: transport %q", p.Name, p.Transport)
		}
		// A cloud phone system connects to D-PBX with TLS and checks it
		// with OPTIONS.
		if p.FQDN && (p.Transport != "tls" || p.Keepalive == 0) {
			t.Errorf("%s: an FQDN preset needs tls and a keepalive", p.Name)
		}
	}
}
