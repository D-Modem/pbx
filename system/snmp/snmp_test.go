package snmp

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/D-Modem/pbx/system/alarm"
)

// startAgent runs an agent on a free port and returns a client.
func startAgent(t *testing.T, cfg Config, b *alarm.Board) (*Agent, *gosnmp.GoSNMP) {
	t.Helper()
	cfg.Listen = "127.0.0.1:0"
	a, err := New(cfg, System{Descr: "D-PBX test", Name: "pbx1", Started: time.Now().Add(-time.Minute)}, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := a.Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.Serve(ctx, conn)
	addr := conn.LocalAddr().(*net.UDPAddr)
	c := &gosnmp.GoSNMP{Target: "127.0.0.1", Port: uint16(addr.Port), Community: "secret", Version: gosnmp.Version2c,
		Timeout: time.Second, Retries: 0, MaxOids: gosnmp.MaxOids, Transport: "udp"}
	if err := c.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Conn.Close() })
	return a, c
}

// TestAgent reads the status, walks the alarm table and checks a
// wrong community.
func TestAgent(t *testing.T) {
	b := alarm.New(0)
	b.Set("trunk", "telnyx", alarm.Critical, "registration failed")
	b.Set("disk", "/", alarm.Minor, "82% used")
	_, c := startAgent(t, Config{Community: "secret", Enterprise: 99999}, b)
	base := ".1.3.6.1.4.1.99999.1.1"
	r, err := c.Get([]string{base + ".1.0", base + ".2.0", base + ".3.0", ".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.9.0"})
	if err != nil {
		t.Fatal(err)
	}
	v := r.Variables
	if v[0].Value != ituCritical || string(v[1].Value.([]byte)) != "Critical" || v[2].Value != uint(1) || string(v[3].Value.([]byte)) != "pbx1" || v[4].Type != gosnmp.NoSuchObject {
		t.Fatalf("get = %+v", v)
	}
	// A walk of the table: 7 columns of 2 rows.
	var rows []gosnmp.SnmpPDU
	if err := c.BulkWalk(base+".7", func(p gosnmp.SnmpPDU) error { rows = append(rows, p); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 14 {
		t.Fatalf("walk: %d rows", len(rows))
	}
	var texts []string
	for _, p := range rows {
		if strings.HasPrefix(p.Name, base+".7.1.5.") {
			texts = append(texts, string(p.Value.([]byte)))
		}
	}
	if strings.Join(texts, "|") != "registration failed|82% used" {
		t.Errorf("texts = %v", texts)
	}
	// GetNext walks the whole tree from the start.
	var all int
	if err := c.Walk(".1.3", func(gosnmp.SnmpPDU) error { all++; return nil }); err != nil || all != 6+6+14 {
		t.Errorf("walk of all: %d, %v", all, err)
	}
	c.Community = "wrong"
	if _, err := c.Get([]string{base + ".1.0"}); err == nil {
		t.Error("a wrong community got an answer")
	}
}

// TestAllow checks that a manager outside allow gets no answer.
func TestAllow(t *testing.T) {
	a, c := startAgent(t, Config{Community: "secret", Allow: []string{"192.0.2.0/24"}}, alarm.New(0))
	if _, err := c.Get([]string{".1.3.6.1.2.1.1.5.0"}); err == nil || a.Refused.Load() == 0 {
		t.Errorf("answered: %v", err)
	}
}

// TestTraps receives a v2c trap of a raise.
func TestTraps(t *testing.T) {
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	b := alarm.New(0)
	startAgent(t, Config{Community: "secret", Traps: []TrapConfig{{Addr: l.LocalAddr().String(), Community: "traps", MinSeverity: "major"}}}, b)
	b.Set("disk", "/", alarm.Minor, "low") // under min_severity
	b.Set("span", "span 1", alarm.Critical, "red alarm")
	buf := make([]byte, 4096)
	l.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, _, err := l.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	var codec gosnmp.GoSNMP
	codec.Logger = gosnmp.NewLogger(nil)
	p, err := codec.SnmpDecodePacket(buf[:n])
	if err != nil {
		t.Fatal(err)
	}
	if p.Community != "traps" || p.PDUType != gosnmp.SNMPv2Trap || len(p.Variables) != 6 {
		t.Fatalf("trap = %+v", p)
	}
	if p.Variables[1].Value != ".1.3.6.1.4.1.32473.1.2.0.1" || string(p.Variables[5].Value.([]byte)) != "red alarm" {
		t.Errorf("variables = %+v", p.Variables)
	}
}

// TestValidate checks the trap settings.
func TestValidate(t *testing.T) {
	for _, bad := range []TrapConfig{{Addr: "nms", Version: "1"}, {Addr: "nms", Version: "3"}, {Addr: "nms", Version: "3", User: "u", AuthPassword: "short"}, {Addr: "nms", MinSeverity: "red"}, {Addr: "nms:70000"}} {
		c := Config{Traps: []TrapConfig{bad}}
		if c.Validate() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
	good := Config{Traps: []TrapConfig{{Addr: "nms.example.com"}, {Addr: "192.0.2.1:1162", Version: "3", User: "dpbx", AuthPassword: "authpass1", PrivPassword: "privpass1"}}}
	if err := good.Validate(); err != nil {
		t.Error(err)
	}
	if dt := dateAndTime(time.Date(2026, 12, 25, 1, 2, 3, 400e6, time.UTC)); len(dt) != 11 || dt[0] != 0x07 || dt[1] != 0xea || dt[7] != 4 {
		t.Errorf("DateAndTime = %x", dt)
	}
}

// BenchmarkGet measures a GET of the status with 100 alarms.
func BenchmarkGet(b *testing.B) {
	bd := alarm.New(0)
	for i := range 100 {
		bd.Set("s", string(rune('a'+i%26))+string(rune('a'+i/26)), alarm.Minor, "x")
	}
	a, _ := New(Config{Community: "c"}, System{}, bd, nil)
	req := &gosnmp.SnmpPacket{Version: gosnmp.Version2c, Community: "c", PDUType: gosnmp.GetRequest, RequestID: 1,
		Variables: []gosnmp.SnmpPDU{{Name: a.tree.status().String(), Type: gosnmp.Null}}, Logger: gosnmp.NewLogger(nil)}
	raw, _ := req.MarshalMsg()
	from := netipLoopback()
	for b.Loop() {
		if a.answer(from, raw) == nil {
			b.Fatal("no answer")
		}
	}
}

// netipLoopback returns 127.0.0.1.
func netipLoopback() netip.Addr { return netip.MustParseAddr("127.0.0.1") }
