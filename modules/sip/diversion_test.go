package sip

import (
	"testing"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/service/guard"
)

func TestDiversion(t *testing.T) {
	for _, tc := range []struct{ header, user, reason string }{
		{"<sip:4201@oldpbx.example>;reason=user-busy;counter=1", "4201", guard.DivertBusy},
		{`"Front desk" <sip:+15551000@carrier.example;user=phone>;reason="no-answer", <sip:4300@oldpbx.example>;reason=unconditional`, "+15551000", guard.DivertNoAnswer},
		{"<tel:+15551000;phone-context=x>;reason=deflection", "+15551000", ""},
		{"<sip:4202@oldpbx.example>;reason=time-of-day", "4202", ""},
		{"sip:4203@oldpbx.example", "", ""},
	} {
		req := sip.NewRequest(sip.INVITE, sip.Uri{User: "600", Host: "pbx.example"})
		req.AppendHeader(sip.NewHeader("Diversion", tc.header))
		if u, r := diversion(req); u != tc.user || r != tc.reason {
			t.Errorf("%s: %q %q", tc.header, u, r)
		}
	}
	if u, r := diversion(sip.NewRequest(sip.INVITE, sip.Uri{User: "600"})); u != "" || r != "" {
		t.Errorf("no header: %q %q", u, r)
	}
}
