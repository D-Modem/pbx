package location

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// office is the address of the tests.
var office = Civic{Country: "US", State: "IL", City: "Springfield", Number: "123", PreDir: "N",
	Street: "Main", Suffix: "St", Floor: "2", Room: "201", Zip: "62701", Name: "Acme & Co"}

// TestPIDF makes a PIDF-LO document and reads it again.
func TestPIDF(t *testing.T) {
	l := &Location{Civic: &office, Point: &Point{Lat: 39.7817, Lon: -89.6501, Radius: 15}}
	doc := l.PIDF("pres:201@pbx.example.com", time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC))
	for _, want := range []string{`<ca:A1>IL</ca:A1>`, `<ca:RD>Main</ca:RD>`, `<ca:NAM>Acme &amp; Co</ca:NAM>`,
		`<gs:radius uom="urn:ogc:def:uom:EPSG::9001">15</gs:radius>`, `<gp:method>Manual</gp:method>`, `2026-12-24T15:00:00Z`} {
		if !strings.Contains(string(doc), want) {
			t.Fatalf("no %s in %s", want, doc)
		}
	}
	got, err := Parse(doc, true)
	if err != nil {
		t.Fatal(err)
	}
	if *got.Civic != (func() Civic { c := office; c.Lang = "en-US"; return c })() || got.Point.Radius != 15 || got.Method != MethodManual {
		t.Fatalf("%+v %+v", got.Civic, got.Point)
	}
	if string(got.PIDF("x", time.Now())) != string(doc) {
		t.Fatal("Raw is not sent as is")
	}
	if s := got.Text(); s != "Acme & Co, 123 N Main St, Floor 2, Room 201, Springfield, IL 62701; 39.781700, -89.650100 (±15 m)" {
		t.Fatal(s)
	}
	if _, err := Parse([]byte(`<presence xmlns="urn:ietf:params:xml:ns:pidf"/>`), false); err != ErrNoLocation {
		t.Fatal(err)
	}
}

// TestNetworks checks that the longest prefix wins.
func TestNetworks(t *testing.T) {
	floor1 := office
	floor1.Floor = "1"
	ns, err := ParseNetworks([]Network{{Prefix: "10.0.0.0/16", Address: floor1}, {Prefix: "10.0.2.0/24", Address: office}})
	if err != nil {
		t.Fatal(err)
	}
	if l := ns.Find(netip.MustParseAddr("10.0.2.9")); l == nil || l.Civic.Floor != "2" {
		t.Fatalf("%+v", l)
	}
	if l := ns.Find(netip.MustParseAddr("::ffff:10.0.9.9")); l == nil || l.Civic.Floor != "1" {
		t.Fatalf("%+v", l)
	}
	if ns.Find(netip.MustParseAddr("192.168.1.1")) != nil {
		t.Fatal("a location for an address of no network")
	}
	if _, err := ParseNetworks([]Network{{Prefix: "10.0.0.0/33", Address: office}}); err == nil {
		t.Fatal("a bad prefix")
	}
	if _, err := ParseNetworks([]Network{{Prefix: "10.0.0.0/8"}}); err == nil {
		t.Fatal("a network with no address")
	}
}

// TestHELD asks a fake location server.
func TestHELD(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", heldType)
		if !strings.Contains(string(b), `<ip v="4">10.0.2.9</ip>`) || r.Header.Get("Content-Type") != heldType {
			io.WriteString(w, `<error xmlns="urn:ietf:params:xml:ns:geopriv:held" code="locationUnknown" message="no such device"/>`)
			return
		}
		io.WriteString(w, `<locationResponse xmlns="urn:ietf:params:xml:ns:geopriv:held">`+
			string((&Location{Civic: &office, Method: MethodLLDP}).PIDF("pres:x@lis", time.Now()))[len(`<?xml version="1.0" encoding="UTF-8"?>`)+1:]+
			`</locationResponse>`)
	}))
	defer srv.Close()
	h := HELD{URL: srv.URL}
	l, err := h.Locate(context.Background(), netip.MustParseAddr("10.0.2.9"))
	if err != nil || l.Civic.Room != "201" || l.Method != MethodLLDP || l.Source != "held" || l.Raw != nil {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := h.Locate(context.Background(), netip.MustParseAddr("10.0.2.10")); err == nil || !strings.Contains(err.Error(), "locationUnknown") {
		t.Fatal(err)
	}
}
