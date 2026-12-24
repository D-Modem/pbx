package publicip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/pion/stun/v3"
)

func init() {
	RegisterScheme("stun", func(rest string) (Source, error) {
		if _, _, err := net.SplitHostPort(rest); err != nil {
			return nil, fmt.Errorf("publicip: stun:%s: %w", rest, err)
		}
		return stunSource{server: rest}, nil
	})
	RegisterScheme("interface", func(rest string) (Source, error) {
		if rest == "" {
			return nil, errors.New("publicip: interface: no name")
		}
		return ifaceSource{name: rest}, nil
	})
}

// stunSource asks a STUN server (RFC 8489) for the mapped address of a
// UDP socket.
type stunSource struct {
	server string // host:port
}

// Lookup sends a binding request and returns the XOR-MAPPED-ADDRESS of
// the answer. It sends the request three times, at 0, 500 and 1500
// milliseconds, because UDP can lose packets.
func (s stunSource) Lookup(ctx context.Context, v6 bool) (netip.Addr, error) {
	network := "udp4"
	if v6 {
		network = "udp6"
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, s.server)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest, stun.Fingerprint)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for _, wait := range []time.Duration{0, 500 * time.Millisecond, time.Second} {
			select {
			case <-stop:
				return
			case <-time.After(wait):
			}
			conn.Write(req.Raw)
		}
	}()
	buf := make([]byte, 1500)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return netip.Addr{}, err
		}
		res := &stun.Message{Raw: append([]byte(nil), buf[:n]...)}
		if res.Decode() != nil || res.TransactionID != req.TransactionID {
			continue // not the answer
		}
		if res.Type != stun.BindingSuccess {
			return netip.Addr{}, fmt.Errorf("stun %s: %s", s.server, res.Type)
		}
		var xor stun.XORMappedAddress
		if err := xor.GetFrom(res); err != nil {
			var mapped stun.MappedAddress // an old server (RFC 3489)
			if err := mapped.GetFrom(res); err != nil {
				return netip.Addr{}, fmt.Errorf("stun %s: no mapped address", s.server)
			}
			xor.IP = mapped.IP
		}
		a, ok := netip.AddrFromSlice(xor.IP)
		if !ok {
			return netip.Addr{}, fmt.Errorf("stun %s: bad address", s.server)
		}
		return a.Unmap(), nil
	}
}

// httpSource gets a page that has only the address as text, for
// example "https://api.ipify.org".
type httpSource struct {
	url string
}

// Lookup gets the page. A page for one family must use a host name that
// has only addresses of that family, so D-PBX dials only that family.
func (s httpSource) Lookup(ctx context.Context, v6 bool) (netip.Addr, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("User-Agent", "D-PBX")
	res, err := familyClient(v6).Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("%s: %s", s.url, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 256))
	if err != nil {
		return netip.Addr{}, err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%s: %w", s.url, err)
	}
	return a.Unmap(), nil
}

// familyClient returns an HTTP client that connects over one IP family
// only, so that the page sees the address of that family. Tests
// replace it.
var familyClient = func(v6 bool) *http.Client {
	network := "tcp4"
	if v6 {
		network = "tcp6"
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true // one request at each interval
	var d net.Dialer
	tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: tr}
}

// ifaceSource gives the global address of a local interface, for
// example the PPPoE interface of a router on the same machine.
type ifaceSource struct {
	name string
}

// interfaceAddrs returns the addresses of an interface. Tests replace
// it.
var interfaceAddrs = func(name string) ([]net.Addr, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return ifc.Addrs()
}

// Lookup returns the first global unicast address of the family.
func (s ifaceSource) Lookup(_ context.Context, v6 bool) (netip.Addr, error) {
	addrs, err := interfaceAddrs(s.name)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := p.Addr().Unmap()
		if ip.Is6() == v6 && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return ip, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("interface %s: no public address", s.name)
}
