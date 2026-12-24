// Package location is the location of a caller for emergency calls:
// a civic address (RFC 5139) or a point, in the PIDF-LO format
// (RFC 4119, RFC 5491) that a SIP INVITE carries to the carrier
// (RFC 6442). The location comes from the phone, from a location
// server (HELD, RFC 5985), from the network of the phone, or from the
// configuration.
package location

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Civic is a civic address. The JSON keys are the words of the
// configuration; the comments give the elements of RFC 5139.
type Civic struct {
	Country  string `json:"country"`  // the ISO 3166 code, for example "US"
	State    string `json:"state"`    // A1: the state or province, for example "IL"
	County   string `json:"county"`   // A2
	City     string `json:"city"`     // A3
	PreDir   string `json:"pre_dir"`  // PRD: the direction before the street name, for example "N"
	Street   string `json:"street"`   // RD
	Suffix   string `json:"suffix"`   // STS: for example "St" or "Ave"
	PostDir  string `json:"post_dir"` // POD
	Number   string `json:"number"`   // HNO: the house number
	NumSuf   string `json:"num_suf"`  // HNS: for example "A" or "1/2"
	Building string `json:"building"` // BLD
	Floor    string `json:"floor"`    // FLR
	Unit     string `json:"unit"`     // UNIT
	Room     string `json:"room"`     // ROOM
	Seat     string `json:"seat"`     // SEAT: a desk or a cubicle
	Extra    string `json:"location"` // LOC: more text about the place
	Name     string `json:"name"`     // NAM: the name of the business or the resident
	Zip      string `json:"zip"`      // PC: the postal code
	Landmark string `json:"landmark"` // LMK
	Lang     string `json:"lang"`     // the language of the text; default "en-US"
}

// fields maps each RFC 5139 element to its field of c, in the order of
// the XML.
func (c *Civic) fields() []struct {
	el string
	p  *string
} {
	return []struct {
		el string
		p  *string
	}{
		{"country", &c.Country}, {"A1", &c.State}, {"A2", &c.County}, {"A3", &c.City},
		{"PRD", &c.PreDir}, {"RD", &c.Street}, {"STS", &c.Suffix}, {"POD", &c.PostDir},
		{"HNO", &c.Number}, {"HNS", &c.NumSuf}, {"LMK", &c.Landmark}, {"LOC", &c.Extra},
		{"FLR", &c.Floor}, {"NAM", &c.Name}, {"PC", &c.Zip}, {"BLD", &c.Building},
		{"UNIT", &c.Unit}, {"ROOM", &c.Room}, {"SEAT", &c.Seat},
	}
}

// Empty tells if the address has no street and no city.
func (c Civic) Empty() bool { return c.Street == "" && c.City == "" && c.Number == "" }

// Text returns the address on one line, for example "123 N Main St,
// Floor 2, Room 201, Springfield, IL 62701".
func (c Civic) Text() string {
	join := func(sep string, s ...string) string {
		var out []string
		for _, v := range s {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return strings.Join(out, sep)
	}
	parts := []string{
		join(" ", c.Name),
		join(" ", c.Number+c.NumSuf, c.PreDir, c.Street, c.Suffix, c.PostDir),
	}
	for _, p := range []struct{ label, v string }{{"Building", c.Building}, {"Floor", c.Floor}, {"Unit", c.Unit}, {"Room", c.Room}, {"Seat", c.Seat}} {
		if p.v != "" {
			parts = append(parts, p.label+" "+p.v)
		}
	}
	parts = append(parts, c.Extra, c.Landmark, c.City, join(" ", c.State, c.Zip))
	return join(", ", parts...)
}

// Point is a place in WGS 84 (EPSG 4326).
type Point struct {
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Radius float64 `json:"radius"` // the uncertainty in meters; 0 for a point
}

// The methods of a location (gp:method, the IANA registry of RFC 4119).
const (
	MethodManual = "Manual" // set by a person: the configuration or the user
	MethodDHCP   = "DHCP"
	MethodLLDP   = "LLDP-MED"
	MethodGPS    = "GPS"
	MethodWiFi   = "Wiremap" // a map of the network: a switch port, a subnet or an access point
)

// Location is the location of a caller.
type Location struct {
	Civic  *Civic `json:"civic,omitempty"`
	Point  *Point `json:"point,omitempty"`
	Method string `json:"method,omitempty"` // for example MethodManual
	// Source tells where D-PBX got the location, for the logs: "phone",
	// "held", "network" or "user".
	Source string `json:"source,omitempty"`
	// Raw is the PIDF-LO document that the phone sent; D-PBX sends it
	// to the carrier with no change. Empty: PIDF makes the document.
	Raw []byte `json:"-"`
}

// Text returns the location on one line, for an alert.
func (l *Location) Text() string {
	if l == nil {
		return ""
	}
	var out []string
	if l.Civic != nil {
		out = append(out, l.Civic.Text())
	}
	if p := l.Point; p != nil {
		s := strconv.FormatFloat(p.Lat, 'f', 6, 64) + ", " + strconv.FormatFloat(p.Lon, 'f', 6, 64)
		if p.Radius > 0 {
			s += fmt.Sprintf(" (±%.0f m)", p.Radius)
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

// The namespaces of PIDF-LO.
const (
	nsPIDF  = "urn:ietf:params:xml:ns:pidf"
	nsGP    = "urn:ietf:params:xml:ns:pidf:geopriv10"
	nsCA    = "urn:ietf:params:xml:ns:pidf:geopriv10:civicAddr"
	nsGML   = "http://www.opengis.net/gml"
	nsGS    = "http://www.opengis.net/pidflo/1.0"
	nsDM    = "urn:ietf:params:xml:ns:pidf:data-model"
	srsName = "urn:ogc:def:crs:EPSG::4326"
	uomM    = "urn:ogc:def:uom:EPSG::9001"
)

// PIDF returns the PIDF-LO document of the location.
//
//   - entity: the caller, for example "pres:201@pbx.example.com".
//   - now: the time stamp of the document.
func (l *Location) PIDF(entity string, now time.Time) []byte {
	if len(l.Raw) > 0 {
		return l.Raw
	}
	var b bytes.Buffer
	esc := func(s string) string {
		var e bytes.Buffer
		xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<presence xmlns="%s" xmlns:gp="%s" xmlns:ca="%s" xmlns:gml="%s" xmlns:gs="%s" xmlns:dm="%s" entity="%s">`,
		nsPIDF, nsGP, nsCA, nsGML, nsGS, nsDM, esc(entity))
	b.WriteString(`<dm:device id="d1"><gp:geopriv><gp:location-info>`)
	if c := l.Civic; c != nil {
		fmt.Fprintf(&b, `<ca:civicAddress xml:lang="%s">`, esc(cmp.Or(c.Lang, "en-US")))
		for _, f := range c.fields() {
			if *f.p != "" {
				fmt.Fprintf(&b, "<ca:%s>%s</ca:%s>", f.el, esc(*f.p), f.el)
			}
		}
		b.WriteString(`</ca:civicAddress>`)
	}
	if p := l.Point; p != nil {
		pos := strconv.FormatFloat(p.Lat, 'f', -1, 64) + " " + strconv.FormatFloat(p.Lon, 'f', -1, 64)
		if p.Radius > 0 {
			fmt.Fprintf(&b, `<gs:Circle srsName="%s"><gml:pos>%s</gml:pos><gs:radius uom="%s">%s</gs:radius></gs:Circle>`,
				srsName, pos, uomM, strconv.FormatFloat(p.Radius, 'f', -1, 64))
		} else {
			fmt.Fprintf(&b, `<gml:Point srsName="%s"><gml:pos>%s</gml:pos></gml:Point>`, srsName, pos)
		}
	}
	b.WriteString(`</gp:location-info><gp:usage-rules/>`)
	fmt.Fprintf(&b, `<gp:method>%s</gp:method></gp:geopriv>`, esc(cmp.Or(l.Method, MethodManual)))
	fmt.Fprintf(&b, `<dm:timestamp>%s</dm:timestamp></dm:device></presence>`, now.UTC().Format(time.RFC3339))
	return b.Bytes()
}

// ErrNoLocation tells that a document has no civic address and no
// point.
var ErrNoLocation = errors.New("location: no civic address and no point")

// maxDoc is the largest PIDF-LO document that Parse reads.
const maxDoc = 64 << 10

// Parse reads the first location of a PIDF-LO document, or of a
// document that has one, for example a HELD response. It keeps the
// document in Raw only when keep is true.
func Parse(doc []byte, keep bool) (*Location, error) {
	if len(doc) > maxDoc {
		return nil, fmt.Errorf("location: the document has more than %d bytes", maxDoc)
	}
	d := xml.NewDecoder(bytes.NewReader(doc))
	var (
		loc   Location
		civic Civic
		inCA  bool
		text  strings.Builder
		pos   string
		rad   string
	)
	byEl := map[string]*string{}
	for _, f := range civic.fields() {
		byEl[f.el] = f.p
	}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("location: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			text.Reset()
			if t.Name.Space == nsCA && t.Name.Local == "civicAddress" && loc.Civic == nil {
				inCA = true
				for _, a := range t.Attr {
					if a.Name.Local == "lang" {
						civic.Lang = a.Value
					}
				}
			}
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			v := strings.TrimSpace(text.String())
			switch {
			case inCA && t.Name.Space == nsCA && t.Name.Local == "civicAddress":
				inCA = false
				c := civic
				loc.Civic = &c
			case inCA && t.Name.Space == nsCA:
				if p := byEl[t.Name.Local]; p != nil {
					*p = v
				}
			case t.Name.Space == nsGML && t.Name.Local == "pos" && pos == "":
				pos = v
			case t.Name.Space == nsGS && t.Name.Local == "radius" && rad == "":
				rad = v
			case t.Name.Space == nsGP && t.Name.Local == "method" && loc.Method == "":
				loc.Method = v
			}
			text.Reset()
		}
	}
	if f := strings.Fields(pos); len(f) >= 2 {
		lat, err1 := strconv.ParseFloat(f[0], 64)
		lon, err2 := strconv.ParseFloat(f[1], 64)
		if err1 == nil && err2 == nil {
			r, _ := strconv.ParseFloat(rad, 64)
			loc.Point = &Point{Lat: lat, Lon: lon, Radius: r}
		}
	}
	if loc.Civic == nil && loc.Point == nil {
		return nil, ErrNoLocation
	}
	if keep {
		loc.Raw = bytes.Clone(doc)
	}
	return &loc, nil
}

// Network is the place of the phones on an IP prefix, for example one
// floor or one building.
type Network struct {
	Prefix  string `json:"prefix"` // for example "10.1.2.0/24"
	Address Civic  `json:"address"`
	prefix  netip.Prefix
}

// Networks finds the place of a phone from its IP address. The
// longest prefix wins.
type Networks []Network

// ParseNetworks checks the prefixes.
func ParseNetworks(in []Network) (Networks, error) {
	out := make(Networks, len(in))
	for i, n := range in {
		p, err := netip.ParsePrefix(n.Prefix)
		if err != nil {
			return nil, fmt.Errorf("location: network %q: %w", n.Prefix, err)
		}
		if n.Address.Empty() {
			return nil, fmt.Errorf("location: network %q has no address", n.Prefix)
		}
		n.prefix = p.Masked()
		out[i] = n
	}
	return out, nil
}

// Find returns the location of the network of ip; nil if no prefix
// has it.
func (ns Networks) Find(ip netip.Addr) *Location {
	ip = ip.Unmap()
	best := -1
	for i, n := range ns {
		if n.prefix.Contains(ip) && (best < 0 || n.prefix.Bits() > ns[best].prefix.Bits()) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	c := ns[best].Address
	return &Location{Civic: &c, Method: MethodWiFi, Source: "network"}
}
