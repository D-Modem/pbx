package portmap

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeGateway answers NAT-PMP, and PCP if pcp is true. It records the
// mappings by "udp:5060".
type fakeGateway struct {
	pcp  bool
	mu   sync.Mutex
	maps map[string]uint32 // the lifetime of each mapping
}

// serve starts the gateway on 127.0.0.1 and sets natpmpPort to its port.
func (g *fakeGateway) serve(t *testing.T) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	old := natpmpPort
	natpmpPort = uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	t.Cleanup(func() { natpmpPort = old })
	g.maps = map[string]uint32{}
	go func() {
		buf := make([]byte, 1100)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if res := g.answer(buf[:n]); res != nil {
				pc.WriteTo(res, from)
			}
		}
	}()
}

// answer returns the answer to one request.
func (g *fakeGateway) answer(req []byte) []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case req[0] == 2 && !g.pcp:
		return []byte{0, 128, 0, 1, 0, 0, 0, 0} // NAT-PMP: unsupported version
	case req[0] == 2 && len(req) == 60:
		res := make([]byte, 60)
		copy(res, req)
		res[1] = 0x81
		res[3] = 0
		proto := map[byte]string{17: "udp", 6: "tcp"}[req[36]]
		life := binary.BigEndian.Uint32(req[4:])
		g.record(fmt.Sprintf("%s:%d", proto, binary.BigEndian.Uint16(req[40:])), life)
		binary.BigEndian.PutUint16(res[42:], binary.BigEndian.Uint16(req[40:])+1000)
		ext := netip.MustParseAddr("198.51.100.50").As16()
		copy(res[44:], ext[:])
		return res
	case req[0] == 0 && req[1] == 0:
		return []byte{0, 128, 0, 0, 0, 0, 0, 1, 198, 51, 100, 60}
	case req[0] == 0 && (req[1] == 1 || req[1] == 2):
		res := make([]byte, 16)
		res[1] = 128 + req[1]
		copy(res[8:], req[4:6])
		copy(res[10:], req[4:6]) // the same external port
		copy(res[12:], req[8:12])
		proto := map[byte]string{1: "udp", 2: "tcp"}[req[1]]
		g.record(fmt.Sprintf("%s:%d", proto, binary.BigEndian.Uint16(req[4:])), binary.BigEndian.Uint32(req[8:]))
		return res
	}
	return nil
}

// record stores a mapping, or removes it for lifetime 0. g.mu is held.
func (g *fakeGateway) record(key string, life uint32) {
	if life == 0 {
		delete(g.maps, key)
		return
	}
	g.maps[key] = life
}

// count returns the number of mappings.
func (g *fakeGateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.maps)
}

func TestParsePorts(t *testing.T) {
	got, err := ParsePorts([]string{"udp:5060", "TCP:5061", "udp:10000-10002"})
	if err != nil || len(got) != 5 || got[1] != (Mapping{Proto: "tcp", Internal: 5061}) || got[4].Internal != 10002 {
		t.Errorf("%v, %v", got, err)
	}
	for _, bad := range []string{"5060", "sctp:1", "udp:0", "udp:20-10", "udp:1-100"} {
		if _, err := ParsePorts([]string{bad}); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// runMapper runs a Mapper until all ports are mapped, then stops it.
func runMapper(t *testing.T, cfg Config, g *fakeGateway, ports int) Status {
	t.Helper()
	cfg.Gateway = "127.0.0.1"
	m, err := New(cfg, []string{"udp:5060"}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for g.count() < ports || m.Status().External == (netip.Addr{}) {
		if time.Now().After(deadline) {
			t.Fatalf("mappings %d, status %+v", g.count(), m.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := m.Status()
	cancel()
	<-done
	if g.count() != 0 {
		t.Errorf("%d mappings stay after the stop", g.count())
	}
	return st
}

func TestPCP(t *testing.T) {
	g := &fakeGateway{pcp: true}
	g.serve(t)
	st := runMapper(t, Config{Ports: []string{"udp:5060", "udp:10000-10001"}}, g, 3)
	if st.Method != "pcp" || st.External != netip.MustParseAddr("198.51.100.50") || st.Granted["udp:5060"].External != 6060 {
		t.Errorf("status %+v", st)
	}
}

func TestNATPMP(t *testing.T) {
	g := &fakeGateway{} // no PCP: the Mapper uses NAT-PMP
	g.serve(t)
	st := runMapper(t, Config{Ports: []string{"udp:5060", "tcp:5061"}, Lifetime: 600}, g, 2)
	if st.Method != "natpmp" || st.External != netip.MustParseAddr("198.51.100.60") ||
		st.Granted["tcp:5061"].Lifetime != 600*time.Second {
		t.Errorf("status %+v", st)
	}
}

// igdXML is the description of a gateway, with the service in an
// embedded device, as most routers give it.
const igdXML = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0"><device>
<deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
<deviceList><device><deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
<deviceList><device><deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
<serviceList><service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
<controlURL>/ctl/IPConn</controlURL></service></serviceList>
</device></deviceList></device></deviceList></device></root>`

func TestUPnP(t *testing.T) {
	var mu sync.Mutex
	maps := map[string]string{}
	permanentOnly := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/desc.xml" {
			io.WriteString(w, igdXML)
			return
		}
		body, _ := io.ReadAll(r.Body)
		b := string(body)
		action := r.Header.Get("SOAPAction")
		mu.Lock()
		defer mu.Unlock()
		val := func(n string) string { _, v, _ := strings.Cut(b, "<"+n+">"); v, _, _ = strings.Cut(v, "</"); return v }
		switch {
		case strings.HasSuffix(action, `#AddPortMapping"`):
			if permanentOnly && val("NewLeaseDuration") != "0" {
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, `<s:Envelope><s:Body><s:Fault><detail><UPnPError><errorCode>725</errorCode><errorDescription>OnlyPermanentLeasesSupported</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`)
				return
			}
			maps[val("NewProtocol")+":"+val("NewExternalPort")] = val("NewInternalClient")
		case strings.HasSuffix(action, `#DeletePortMapping"`):
			delete(maps, val("NewProtocol")+":"+val("NewExternalPort"))
		case strings.HasSuffix(action, `#GetExternalIPAddress"`):
			io.WriteString(w, `<s:Envelope><s:Body><u:GetExternalIPAddressResponse><NewExternalIPAddress>198.51.100.70</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`)
			return
		}
		io.WriteString(w, `<s:Envelope><s:Body/></s:Envelope>`)
	}))
	defer srv.Close()
	old := discover
	discover = func(context.Context) (string, error) { return srv.URL + "/desc.xml", nil }
	defer func() { discover = old }()

	m, err := New(Config{Method: "upnp", Ports: []string{"udp:5060", "udp:10000"}}, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for m.Status().External == (netip.Addr{}) {
		if time.Now().After(deadline) {
			t.Fatal("no external address")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(maps) != 2 || maps["UDP:5060"] != "127.0.0.1" {
		t.Errorf("mappings %v", maps)
	}
	mu.Unlock()
	if st := m.Status(); st.External != netip.MustParseAddr("198.51.100.70") || st.Granted["udp:5060"].Lifetime != 0 {
		t.Errorf("status %+v", st)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(maps) != 0 {
		t.Errorf("mappings stay after the stop: %v", maps)
	}
}

func TestDefaultGateway(t *testing.T) {
	f := filepath.Join(t.TempDir(), "route")
	os.WriteFile(f, []byte("Iface\tDestination\tGateway \tFlags\n"+
		"eth0\t0000A8C0\t00000000\t0001\n"+
		"eth0\t00000000\t0101A8C0\t0003\n"), 0o644)
	old := routeFile
	routeFile = f
	defer func() { routeFile = old }()
	gw, err := defaultGateway()
	if err != nil || gw != netip.MustParseAddr("192.168.1.1") {
		t.Errorf("%v, %v", gw, err)
	}
}
