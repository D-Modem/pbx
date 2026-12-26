package provision

import (
	"context"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// brandFiles are the profiles of the brands, with the files to check
// against the golden files. Each device has a voice line and a
// data-safe line.
var brandFiles = []struct {
	profile, mac string
	files        []string
}{
	{"yealink-t4x", "805ec0123456", []string{"805ec0123456.cfg"}},
	{"polycom-vvx", "0004f2123456", []string{"0004f2123456.cfg", "phone0004f2123456.cfg"}},
	{"cisco-spa-ata", "0021a0123456", []string{"spa0021a0123456.xml"}},
	{"grandstream-gxp", "000b82654321", []string{"cfg000b82654321.xml"}},
	{"grandstream-ht80x", "c074ad123456", []string{"cfgc074ad123456.xml"}},
	{"cisco-79xx-sccp", "001b54123456", []string{"SEP001B54123456.cnf.xml"}},
}

// TestBrandFiles renders the files of each brand and compares them
// with the golden files. The XML files must be well formed.
func TestBrandFiles(t *testing.T) {
	c, err := LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	lines := []store.DeviceLine{
		{Port: 1, Extension: store.Extension{Number: "201", Name: "Front <desk>", SIPUser: "201", SIPSecret: "s3cret\n201"}, Settings: map[string]string{"shared": "1"}},
		{Port: 2, Extension: store.Extension{Number: "202", Name: "Modem & fax", SIPUser: "202", SIPSecret: "s3cret-202", ModemSafe: true}},
	}
	srv := Addresses{SIPHost: "10.20.0.1", SIPPort: 5060, Transport: "udp", NTP: "pool.ntp.org",
		ports: map[string]uint16{"https": 8443}}.forScheme("https", "TOKEN")
	for _, b := range brandFiles {
		t.Run(b.profile, func(t *testing.T) {
			p := c.Profile(b.profile)
			if p == nil {
				t.Fatal("no profile")
			}
			data := newData(p, store.Device{MAC: b.mac, Name: "Office", Token: "TOKEN", Settings: map[string]string{"backup_server": "10.30.0.1"}}, lines, srv, []string{"PCMU", "G722"}, false)
			for i, f := range p.Files {
				body, err := p.Render(f, data)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(body), "s3cret\n") {
					t.Errorf("%s: a line break in a value went through", b.files[i])
				}
				if strings.HasSuffix(f.Path, ".xml") || strings.HasPrefix(string(body), "<?xml") {
					wellFormed(t, b.files[i], body)
				}
				golden(t, b.profile+"/"+b.files[i], string(body))
			}
		})
	}
}

// wellFormed checks that body is well-formed XML.
func wellFormed(t *testing.T, name string, body []byte) {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(string(body)))
	for {
		if _, err := d.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
	}
}

// TestPendingOUI checks that an unknown device is noted with the
// profile of its vendor when two profiles have the same file name, and
// that the shared default file of Poly phones is not a device.
func TestPendingOUI(t *testing.T) {
	f := newFixture(t)
	for _, file := range []string{"0004f2aabbcc.cfg", "805ec0aabbcc.cfg", "000000000000.cfg"} {
		if code, _ := f.fetch(t, "/p/NOPE/"+file, "10.20.0.60:5000"); code != 404 {
			t.Errorf("%s: %d", file, code)
		}
	}
	p, err := f.s.ListPending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range p {
		got[d.MAC] = d.Profile
	}
	if len(got) != 2 || got["0004f2aabbcc"] != "polycom-vvx" || got["805ec0aabbcc"] != "yealink-t4x" {
		t.Errorf("pending = %v", got)
	}
}

// TestModemOnHold checks the call waiting of data lines on the Cisco
// SPA ATAs: off by default, and on with caller ID when the line setting
// modem_on_hold is yes. A voice line keeps the call waiting setting of
// its user, with the caller ID of the waiting call on.
func TestModemOnHold(t *testing.T) {
	c, err := LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Profile("cisco-spa-ata")
	lines := []store.DeviceLine{
		{Port: 1, Extension: store.Extension{Number: "201", SIPUser: "201", ModemSafe: true}, Settings: map[string]string{"modem_on_hold": "Yes"}},
		{Port: 2, Extension: store.Extension{Number: "202", SIPUser: "202"}, Settings: map[string]string{"modem_on_hold": "yes"}},
	}
	srv := Addresses{SIPHost: "10.20.0.1", SIPPort: 5060}.forScheme("http", "T")
	data := newData(p, store.Device{MAC: "0021a0123456"}, lines, srv, nil, false)
	if !data.Lines[0].ModemOnHold || data.Lines[1].ModemOnHold {
		t.Fatalf("ModemOnHold: %v %v, want true false", data.Lines[0].ModemOnHold, data.Lines[1].ModemOnHold)
	}
	body, err := p.Render(p.Files[0], data)
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	for _, want := range []string{`<CW_Setting_1_ ua="na">Yes`, `<CWCID_Setting_1_ ua="na">Yes`, `<Call_Waiting_Serv_1_ ua="na">Yes`} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(s, "CW_Setting_2_") {
		t.Error("the voice line got a call waiting setting")
	}
	// A voice line shows the caller ID of a waiting call.
	for _, want := range []string{`<CWCID_Serv_2_ ua="na">Yes`, `<CWCID_Setting_2_ ua="na">Yes`} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s", want)
		}
	}
}

// TestHotlineLines checks the hotline and warm line settings: the dial
// plan of the Cisco SPA ATAs, PLAR on Cisco IOS for a hotline only, and
// no hotline for a number with other characters.
func TestHotlineLines(t *testing.T) {
	c, err := LoadCatalog("")
	if err != nil {
		t.Fatal(err)
	}
	lines := []store.DeviceLine{
		{Port: 1, Extension: store.Extension{Number: "201", SIPUser: "201"}, Settings: map[string]string{"hotline": "2000"}},
		{Port: 2, Extension: store.Extension{Number: "202", SIPUser: "202"}, Settings: map[string]string{"hotline": "911", "hotline_delay": "5"}},
		{Port: 3, Extension: store.Extension{Number: "203", SIPUser: "203"}, Settings: map[string]string{"hotline": "20<00", "hotline_delay": "99"}},
	}
	srv := Addresses{SIPHost: "10.20.0.1", SIPPort: 5060}.forScheme("http", "T")
	for _, tc := range []struct {
		profile   string
		has, nots []string
	}{
		{"cisco-spa-ata", []string{`<Dial_Plan_1_ ua="na">(P0&lt;:2000&gt;)`, `<Dial_Plan_2_ ua="na">(P5&lt;:911&gt;|[x*#].)`}, []string{"Dial_Plan_3_", "20<00"}},
		{"cisco-vg204", []string{"connection plar 2000"}, []string{"plar 911", "20<00"}},
	} {
		p := c.Profile(tc.profile)
		data := newData(p, store.Device{MAC: "0021a0123456"}, lines, srv, nil, false)
		if l := data.Lines[2]; l.Hotline != "" || l.HotlineDelay != 0 {
			t.Errorf("bad hotline: %+v", l)
		}
		f := p.Files[len(p.Files)-1]
		body, err := p.Render(f, data)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.has {
			if !strings.Contains(string(body), want) {
				t.Errorf("%s: no %s", tc.profile, want)
			}
		}
		for _, bad := range tc.nots {
			if strings.Contains(string(body), bad) {
				t.Errorf("%s: has %s", tc.profile, bad)
			}
		}
	}
}
