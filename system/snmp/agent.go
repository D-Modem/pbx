package snmp

import (
	"cmp"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/alarm"
)

// DocumentationPEN is the private enterprise number for documentation
// (RFC 5612). It is the default until the project has its own number.
const DocumentationPEN = 32473

// Config is the "snmp" object of the configuration file.
type Config struct {
	// Listen is the UDP address of the agent; default "127.0.0.1:161".
	Listen string `json:"listen"`
	// Network is the network (from "networks") to listen on, usually
	// the management network. Empty: Listen.
	Network string `json:"network"`
	// Community is the read-only community of SNMP v1 and v2c. Empty:
	// the agent answers no query; it only sends traps.
	Community string `json:"community"`
	// Allow are the networks of the managers that can query; default
	// the private networks and the loopback addresses.
	Allow []string `json:"allow"`
	// Contact and Location are sysContact and sysLocation.
	Contact  string `json:"contact"`
	Location string `json:"location"`
	// Enterprise is the private enterprise number of D-PBX-MIB; default
	// DocumentationPEN.
	Enterprise uint32 `json:"enterprise"`
	// Traps are the managers that get the alarm traps.
	Traps []TrapConfig `json:"traps"`
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	if _, err := guard.ParseAllow(c.Allow); err != nil {
		return fmt.Errorf("snmp: allow: %w", err)
	}
	for i := range c.Traps {
		if err := c.Traps[i].validate(); err != nil {
			return fmt.Errorf("snmp: traps[%d]: %w", i, err)
		}
	}
	return nil
}

// Agent answers the SNMP queries and sends the traps.
type Agent struct {
	cfg   Config
	tree  tree
	sys   System
	board *alarm.Board
	allow guard.AllowList
	log   *slog.Logger
	codec gosnmp.GoSNMP // decodes the requests
	// Answered and Refused count the requests.
	Answered, Refused atomic.Int64
	now               func() time.Time
	traps             chan alarm.Event // the events for the traps; nil with no trap manager

	// The objects of the last request. A manager that walks the tree
	// sends many requests in a row; they share one snapshot for up to
	// one second.
	mu     sync.Mutex
	vars   []variable
	varsAt time.Time
}

// snapshot returns the objects, from the cache if it is new.
func (a *Agent) snapshot() []variable {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vars == nil || now.Sub(a.varsAt) >= time.Second || now.Before(a.varsAt) {
		a.vars, a.varsAt = a.tree.snapshot(a.sys, a.board, now), now
	}
	return a.vars
}

// New makes an agent. The configuration must be valid.
//
//   - sys: the system group; sys.Started is the start of D-PBX.
//   - board: the alarms.
func New(cfg Config, sys System, board *alarm.Board, log *slog.Logger) (*Agent, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	al, _ := guard.ParseAllow(cfg.Allow)
	a := &Agent{cfg: cfg, tree: newTree(cmp.Or(cfg.Enterprise, DocumentationPEN)), sys: sys, board: board, allow: al,
		log: cmp.Or(log, slog.Default()), now: time.Now}
	a.codec.Logger = gosnmp.NewLogger(nil)
	a.queueTraps()
	return a, nil
}

// Listen opens the UDP socket of the agent.
func (a *Agent) Listen() (net.PacketConn, error) {
	return net.ListenPacket("udp", cmp.Or(a.cfg.Listen, "127.0.0.1:161"))
}

// Serve answers the queries on conn until ctx ends, and sends the
// traps of the alarms. It closes conn.
func (a *Agent) Serve(ctx context.Context, conn net.PacketConn) error {
	a.startTraps(ctx)
	go func() { <-ctx.Done(); conn.Close() }()
	buf := make([]byte, 65535)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue
		}
		ap, _ := netip.ParseAddrPort(from.String())
		if out := a.answer(ap.Addr(), buf[:n]); out != nil {
			conn.WriteTo(out, from)
		}
	}
}

// answer returns the response to one request, or nil for no response.
func (a *Agent) answer(from netip.Addr, req []byte) []byte {
	if a.cfg.Community == "" || !a.allow.Contains(from) {
		a.Refused.Add(1)
		return nil
	}
	p, err := a.codec.SnmpDecodePacket(req)
	if err != nil || p.Version == gosnmp.Version3 ||
		subtle.ConstantTimeCompare([]byte(p.Community), []byte(a.cfg.Community)) != 1 {
		a.Refused.Add(1) // a wrong community gets no answer (RFC 3584)
		return nil
	}
	vars := a.snapshot()
	resp := &gosnmp.SnmpPacket{Version: p.Version, Community: p.Community, PDUType: gosnmp.GetResponse,
		RequestID: p.RequestID, Logger: a.codec.Logger}
	switch p.PDUType {
	case gosnmp.GetRequest:
		resp.Variables = a.get(p, vars)
	case gosnmp.GetNextRequest:
		resp.Variables = a.walk(p.Variables, vars, 1, p.Version)
	case gosnmp.GetBulkRequest:
		resp.Variables = a.bulk(p, vars)
	case gosnmp.SetRequest:
		resp.Error, resp.ErrorIndex = gosnmp.NotWritable, 1
		resp.Variables = p.Variables
	default:
		a.Refused.Add(1)
		return nil
	}
	if resp.Error == gosnmp.NoError && p.Version == gosnmp.Version1 {
		v1Errors(resp)
	}
	out, err := resp.MarshalMsg()
	if err != nil {
		a.log.Warn("snmp: the response was not made", "err", err)
		return nil
	}
	a.Answered.Add(1)
	return out
}

// find returns the index of the first variable at or after o, and true
// if it is o.
func find(vars []variable, o oid) (int, bool) {
	return slices.BinarySearchFunc(vars, o, func(v variable, o oid) int { return compare(v.oid, o) })
}

// get answers a GetRequest.
func (a *Agent) get(p *gosnmp.SnmpPacket, vars []variable) []gosnmp.SnmpPDU {
	out := make([]gosnmp.SnmpPDU, len(p.Variables))
	for i, q := range p.Variables {
		o, _ := parseOID(q.Name)
		if j, ok := find(vars, o); ok {
			out[i] = vars[j].pdu
		} else {
			out[i] = gosnmp.SnmpPDU{Name: q.Name, Type: gosnmp.NoSuchObject}
		}
	}
	return out
}

// walk answers a GetNextRequest: for each name, the next variables
// after it, n times.
func (a *Agent) walk(names []gosnmp.SnmpPDU, vars []variable, n int, _ gosnmp.SnmpVersion) []gosnmp.SnmpPDU {
	var out []gosnmp.SnmpPDU
	for _, q := range names {
		o, _ := parseOID(q.Name)
		j, ok := find(vars, o)
		if ok {
			j++
		}
		for k := range n {
			if j+k >= len(vars) {
				out = append(out, gosnmp.SnmpPDU{Name: q.Name, Type: gosnmp.EndOfMibView})
				break
			}
			out = append(out, vars[j+k].pdu)
		}
	}
	return out
}

// bulk answers a GetBulkRequest (RFC 3416 section 4.2.3).
func (a *Agent) bulk(p *gosnmp.SnmpPacket, vars []variable) []gosnmp.SnmpPDU {
	nr := min(int(p.NonRepeaters), len(p.Variables))
	reps := min(int(p.MaxRepetitions), 50)
	out := a.walk(p.Variables[:nr], vars, 1, p.Version)
	for r := range reps {
		row := make([]gosnmp.SnmpPDU, 0, len(p.Variables)-nr)
		end := true
		for _, q := range p.Variables[nr:] {
			o, _ := parseOID(q.Name)
			j, ok := find(vars, o)
			if ok {
				j++
			}
			if j+r < len(vars) {
				row = append(row, vars[j+r].pdu)
				end = false
			} else {
				row = append(row, gosnmp.SnmpPDU{Name: q.Name, Type: gosnmp.EndOfMibView})
			}
		}
		out = append(out, row...)
		if end {
			break
		}
	}
	return out
}

// v1Errors changes the exceptions of a v2c response into the noSuchName
// error of SNMP v1.
func v1Errors(resp *gosnmp.SnmpPacket) {
	for i, v := range resp.Variables {
		switch v.Type {
		case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView:
			resp.Error, resp.ErrorIndex = gosnmp.NoSuchName, uint8(min(i+1, 255))
			return
		}
	}
}
