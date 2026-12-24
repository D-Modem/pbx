package sip

import (
	"context"
	"errors"
	"mime"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/location"
)

// TestGeolocation checks that an emergency call to a trunk carries the
// location (RFC 6442), and that a phone location in an INVITE is read.
func TestGeolocation(t *testing.T) {
	reqs := make(chan *sip.Request, 2)
	provider := newProvider(t, "tcp", nil, answerOpts{code: 486, gotReq: reqs})
	cfg := trunkConfig(provider)
	tc := cfg.Trunks["itsp"]
	tc.Transport = "tcp"
	cfg.Trunks["itsp"] = tc
	ch := startPBX(t, cfg)
	loc := &location.Location{Civic: &location.Civic{Country: "US", City: "Springfield", Street: "Main", Number: "123", Room: "201"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, emergency := range []bool{true, false} {
		c := guard.Caller{User: "+15552230100", Authenticated: true, Location: loc}
		if emergency {
			c.Context = guard.ContextEmergency
		}
		_, err := ch.Dial(ctx, "sip:911@itsp", module.DialOptions{Caller: c, From: "+15552230100"})
		wantBusy(t, err)
		req := <-reqs
		body, boundary := messageBody(req)
		geo := req.GetHeader("Geolocation")
		if !emergency {
			if geo != nil || boundary != "" {
				t.Fatalf("a call that is not an emergency call has a location: %s", req)
			}
			continue
		}
		if geo == nil || req.GetHeader("Geolocation-Routing").Value() != "yes" || boundary == "" || len(body) == 0 {
			t.Fatalf("no location: %s", req)
		}
		mt, _, _ := mime.ParseMediaType(req.GetHeader("Content-Type").Value())
		if mt != "multipart/mixed" {
			t.Fatal(mt)
		}
		got := phoneLocation(req, boundary)
		if got == nil || got.Civic.Room != "201" || !strings.Contains(string(got.Raw), "pres:+15552230100@") {
			t.Fatalf("%+v", got)
		}
		// The cid: of the header names the part.
		id := strings.Trim(strings.TrimPrefix(geo.Value(), "<cid:"), ">")
		if !strings.Contains(string(req.Body()), "Content-ID: <"+id+">") {
			t.Fatalf("no part %s in %s", id, req.Body())
		}
	}
	// Over UDP the INVITE is too large: the call goes with no location.
	udpReqs := make(chan *sip.Request, 1)
	udp := newPhone(t, "itsp", &answerOpts{code: 486, gotReq: udpReqs})
	ch = startPBX(t, trunkConfig(udp))
	_, err := ch.Dial(ctx, "sip:911@itsp", module.DialOptions{From: "+15552230100",
		Caller: guard.Caller{User: "+15552230100", Authenticated: true, Context: guard.ContextEmergency, Location: loc}})
	wantBusy(t, err)
	if req := <-udpReqs; req.GetHeader("Geolocation") != nil {
		t.Fatal("a location over UDP")
	}
	// A plain INVITE has no location.
	plain := sip.NewRequest(sip.INVITE, sip.Uri{User: "911", Host: "x"})
	plain.SetBody([]byte("v=0\r\n"))
	if _, b := messageBody(plain); b != "" || phoneLocation(plain, b) != nil {
		t.Fatal("a location in a plain INVITE")
	}
}

// wantBusy checks that a dial got busy (486, cause 17).
func wantBusy(t *testing.T, err error) {
	t.Helper()
	if de, ok := errors.AsType[*module.DialError](err); !ok || de.Cause != 17 {
		t.Fatalf("err %v, want busy", err)
	}
}
