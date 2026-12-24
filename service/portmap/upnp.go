package portmap

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ssdpAddr is the multicast address of SSDP discovery.
const ssdpAddr = "239.255.255.250:1900"

// igdTypes are the device types to search for, in order.
var igdTypes = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
}

// wanServices are the service types that map ports, in order of
// preference.
var wanServices = []string{
	"urn:schemas-upnp-org:service:WANIPConnection:2",
	"urn:schemas-upnp-org:service:WANIPConnection:1",
	"urn:schemas-upnp-org:service:WANPPPConnection:1",
}

// upnp is a client of the WANIPConnection service of a UPnP Internet
// Gateway Device.
type upnp struct {
	control string     // the control URL of the service
	service string     // the service type
	client  netip.Addr // the address of this machine on the route to the gateway
	desc    string     // the description of the mappings
	http    *http.Client
}

func (u *upnp) name() string { return "upnp" }

// discover finds a gateway with SSDP (an M-SEARCH to the multicast
// address) and reads its description. Tests replace it.
var discover = func(ctx context.Context) (string, error) {
	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return "", err
	}
	defer conn.Close()
	dst, _ := net.ResolveUDPAddr("udp4", ssdpAddr)
	for _, st := range igdTypes {
		msg := "M-SEARCH * HTTP/1.1\r\nHOST: " + ssdpAddr + "\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " + st + "\r\n\r\n"
		if _, err := conn.WriteTo([]byte(msg), dst); err != nil {
			return "", err
		}
	}
	dl := time.Now().Add(3 * time.Second)
	if cd, ok := ctx.Deadline(); ok && cd.Before(dl) {
		dl = cd
	}
	conn.SetReadDeadline(dl)
	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			return "", errors.New("upnp: no gateway answered")
		}
		res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
		if err != nil {
			continue
		}
		res.Body.Close()
		if loc := res.Header.Get("Location"); loc != "" {
			return loc, nil
		}
	}
}

// igdDevice is a device of the description XML, with its services and
// embedded devices.
type igdDevice struct {
	Services []struct {
		Type    string `xml:"serviceType"`
		Control string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []igdDevice `xml:"deviceList>device"`
}

// findService returns the control URL of the first service of a type
// in the device tree.
func (d igdDevice) findService(typ string) (string, bool) {
	for _, s := range d.Services {
		if strings.TrimSpace(s.Type) == typ {
			return strings.TrimSpace(s.Control), true
		}
	}
	for _, sub := range d.Devices {
		if c, ok := sub.findService(typ); ok {
			return c, true
		}
	}
	return "", false
}

// newUPnP finds the gateway and the port mapping service in its
// description.
//
//   - desc: the description of the mappings, for example "D-PBX".
func newUPnP(ctx context.Context, desc string) (*upnp, error) {
	loc, err := discover(ctx)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	if err != nil {
		return nil, err
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var root struct {
		URLBase string    `xml:"URLBase"`
		Device  igdDevice `xml:"device"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&root); err != nil {
		return nil, fmt.Errorf("upnp: description: %w", err)
	}
	base, err := url.Parse(loc)
	if err != nil {
		return nil, err
	}
	if root.URLBase != "" {
		if b, err := url.Parse(strings.TrimSpace(root.URLBase)); err == nil {
			base = b
		}
	}
	for _, typ := range wanServices {
		c, ok := root.Device.findService(typ)
		if !ok {
			continue
		}
		ctl, err := base.Parse(c)
		if err != nil {
			return nil, err
		}
		// The route to the gateway gives the address of this machine.
		ip, err := netip.ParseAddr(ctl.Hostname())
		if err != nil {
			return nil, fmt.Errorf("upnp: the control URL %s has no IP address", ctl)
		}
		port, err := strconv.ParseUint(cmp.Or(ctl.Port(), "80"), 10, 16)
		if err != nil {
			return nil, fmt.Errorf("upnp: the control URL %s: %w", ctl, err)
		}
		local, err := localAddr(netip.AddrPortFrom(ip, uint16(port)))
		if err != nil {
			return nil, err
		}
		return &upnp{control: ctl.String(), service: typ, client: local.Unmap(), desc: desc, http: hc}, nil
	}
	return nil, errors.New("upnp: the gateway has no WANIPConnection service")
}

// soapError is the UPnP error of a SOAP fault.
type soapError struct {
	Code int
	Text string
}

func (e *soapError) Error() string { return fmt.Sprintf("upnp: error %d %s", e.Code, e.Text) }

// call sends one SOAP action and returns the values of the answer.
//
//   - action: the action name, for example "AddPortMapping".
//   - args: the arguments, in the order of the service description.
func (u *upnp) call(ctx context.Context, action string, args [][2]string) (map[string]string, error) {
	var body strings.Builder
	body.WriteString(`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body>`)
	fmt.Fprintf(&body, `<u:%s xmlns:u="%s">`, action, u.service)
	for _, a := range args {
		fmt.Fprintf(&body, "<%s>", a[0])
		xml.EscapeText(&body, []byte(a[1]))
		fmt.Fprintf(&body, "</%s>", a[0])
	}
	fmt.Fprintf(&body, "</u:%s></s:Body></s:Envelope>", action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.control, strings.NewReader(body.String()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+u.service+"#"+action+`"`)
	res, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return parseSOAP(io.LimitReader(res.Body, 1<<20), res.StatusCode)
}

// parseSOAP reads the values of a SOAP answer: the text of each element
// with no children. A fault gives a soapError.
func parseSOAP(r io.Reader, status int) (map[string]string, error) {
	out := map[string]string{}
	dec := xml.NewDecoder(r)
	var name string
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("upnp: answer: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name = t.Name.Local
			text.Reset()
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			if t.Name.Local == name {
				out[name] = strings.TrimSpace(text.String())
			}
			name = ""
		}
	}
	if code, ok := out["errorCode"]; ok || status != http.StatusOK {
		n, _ := strconv.Atoi(code)
		return nil, &soapError{Code: n, Text: cmp.Or(out["errorDescription"], http.StatusText(status))}
	}
	return out, nil
}

// external returns the public address of the gateway.
func (u *upnp) external(ctx context.Context) (netip.Addr, error) {
	out, err := u.call(ctx, "GetExternalIPAddress", nil)
	if err != nil {
		return netip.Addr{}, err
	}
	return netip.ParseAddr(out["NewExternalIPAddress"])
}

// errOnlyPermanent is the UPnP error of a gateway that takes only
// mappings with no lease time (725 OnlyPermanentLeasesSupported).
const errOnlyPermanent = 725

// add adds a mapping. A gateway that takes only permanent mappings gets
// lease time 0; then the Mapper removes the mapping when it stops.
func (u *upnp) add(ctx context.Context, m Mapping, life time.Duration) (Granted, error) {
	ext := m.External
	if ext == 0 {
		ext = m.Internal
	}
	args := func(lease time.Duration) [][2]string {
		return [][2]string{
			{"NewRemoteHost", ""},
			{"NewExternalPort", strconv.Itoa(int(ext))},
			{"NewProtocol", strings.ToUpper(m.Proto)},
			{"NewInternalPort", strconv.Itoa(int(m.Internal))},
			{"NewInternalClient", u.client.String()},
			{"NewEnabled", "1"},
			{"NewPortMappingDescription", u.desc},
			{"NewLeaseDuration", strconv.Itoa(int(lease / time.Second))},
		}
	}
	_, err := u.call(ctx, "AddPortMapping", args(life))
	if se, ok := errors.AsType[*soapError](err); ok && se.Code == errOnlyPermanent {
		life = 0
		_, err = u.call(ctx, "AddPortMapping", args(0))
	}
	if err != nil {
		return Granted{}, err
	}
	return Granted{External: ext, Lifetime: life}, nil
}

// remove removes a mapping.
func (u *upnp) remove(ctx context.Context, m Mapping) error {
	ext := m.External
	if ext == 0 {
		ext = m.Internal
	}
	_, err := u.call(ctx, "DeletePortMapping", [][2]string{
		{"NewRemoteHost", ""},
		{"NewExternalPort", strconv.Itoa(int(ext))},
		{"NewProtocol", strings.ToUpper(m.Proto)},
	})
	return err
}
