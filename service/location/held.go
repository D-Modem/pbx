package location

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"time"
)

// HELD asks a location information server (LIS) for the location of
// a device (HELD, RFC 5985), with the IP address of the device as its
// identity (RFC 6155). Enterprise 911 services and carriers run such
// servers.
type HELD struct {
	URL    string       // the HELD URL of the server, for example https://lis.example.com/held
	Client *http.Client // nil: a client with a 5 s timeout
}

// heldType is the media type of HELD.
const heldType = "application/held+xml"

// Locate returns the location of the device at ip.
func (h HELD) Locate(ctx context.Context, ip netip.Addr) (*Location, error) {
	ip = ip.Unmap()
	v := "4"
	if ip.Is6() {
		v = "6"
	}
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>`+
		`<locationRequest xmlns="urn:ietf:params:xml:ns:geopriv:held" responseTime="emergencyDispatch">`+
		`<locationType exact="false">civic geodetic</locationType>`+
		`<device xmlns="urn:ietf:params:xml:ns:geopriv:held:id"><ip v="%s">%s</ip></device>`+
		`</locationRequest>`, v, ip)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewBufferString(body))
	if err != nil {
		return nil, fmt.Errorf("location: held: %w", err)
	}
	req.Header.Set("Content-Type", heldType)
	req.Header.Set("Accept", heldType)
	hc := h.Client
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("location: held: %w", err)
	}
	defer res.Body.Close()
	doc, err := io.ReadAll(io.LimitReader(res.Body, maxDoc+1))
	if err != nil {
		return nil, fmt.Errorf("location: held: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("location: held: HTTP %d", res.StatusCode)
	}
	// An error answer has an error element with a code (RFC 5985, 4.3).
	var e struct {
		XMLName xml.Name
		Code    string `xml:"code,attr"`
		Message string `xml:"message,attr"`
	}
	if xml.Unmarshal(doc, &e) == nil && e.XMLName.Local == "error" {
		return nil, fmt.Errorf("location: held: %s: %s", e.Code, e.Message)
	}
	loc, err := Parse(doc, false)
	if err != nil {
		return nil, fmt.Errorf("location: held: %w", err)
	}
	loc.Source = "held"
	return loc, nil
}
