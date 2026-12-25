package snmp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/D-Modem/pbx/system/alarm"
)

// TrapConfig is one manager that gets the alarm traps.
type TrapConfig struct {
	// Addr is the host and port of the manager; the default port is 162.
	Addr string `json:"addr"`
	// Version is "2c" (default) or "3".
	Version string `json:"version"`
	// Community is the community of a v2c trap; default "public".
	Community string `json:"community"`
	// User, Auth, AuthPassword, Priv and PrivPassword are the USM
	// settings of a v3 trap. Auth is "SHA", "SHA256" (default) or
	// "SHA512"; Priv is "AES" (default), "AES256" or "none".
	User         string `json:"user"`
	Auth         string `json:"auth"`
	AuthPassword string `json:"auth_password"`
	Priv         string `json:"priv"`
	PrivPassword string `json:"priv_password"`
	// MinSeverity is the lowest severity to send; default "minor".
	MinSeverity string `json:"min_severity"`
}

// The USM protocols of the names of TrapConfig.
var (
	authProtocols = map[string]gosnmp.SnmpV3AuthProtocol{"SHA": gosnmp.SHA, "SHA256": gosnmp.SHA256, "SHA512": gosnmp.SHA512}
	privProtocols = map[string]gosnmp.SnmpV3PrivProtocol{"AES": gosnmp.AES, "AES256": gosnmp.AES256C, "NONE": gosnmp.NoPriv}
)

// validate checks one trap manager.
func (t *TrapConfig) validate() error {
	_, port, err := net.SplitHostPort(t.addr())
	if err != nil {
		return fmt.Errorf("addr %q: %w", t.Addr, err)
	}
	if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
		return fmt.Errorf("addr %q: the port is not 1 to 65535", t.Addr)
	}
	if t.MinSeverity != "" {
		if s, err := alarm.ParseSeverity(t.MinSeverity); err != nil || s == alarm.Cleared {
			return fmt.Errorf("min_severity %q is not critical, major, minor or warning", t.MinSeverity)
		}
	}
	switch t.Version {
	case "", "2c":
		return nil
	case "3":
	default:
		return fmt.Errorf("version %q is not 2c or 3", t.Version)
	}
	if t.User == "" {
		return errors.New("a v3 trap needs user")
	}
	if _, ok := authProtocols[strings.ToUpper(cmp.Or(t.Auth, "SHA256"))]; !ok {
		return fmt.Errorf("auth %q is not SHA, SHA256 or SHA512", t.Auth)
	}
	priv := strings.ToUpper(cmp.Or(t.Priv, "AES"))
	if _, ok := privProtocols[priv]; !ok {
		return fmt.Errorf("priv %q is not AES, AES256 or none", t.Priv)
	}
	if len(t.AuthPassword) < 8 || (priv != "NONE" && len(t.PrivPassword) < 8) {
		return errors.New("the v3 passwords need 8 characters or more")
	}
	return nil
}

// addr returns Addr with the default port.
func (t *TrapConfig) addr() string {
	if _, _, err := net.SplitHostPort(t.Addr); err != nil {
		return net.JoinHostPort(t.Addr, "162")
	}
	return t.Addr
}

// client returns the gosnmp client of the manager.
func (t *TrapConfig) client(engineID string, boots uint32) *gosnmp.GoSNMP {
	host, port, _ := net.SplitHostPort(t.addr())
	p, _ := strconv.ParseUint(port, 10, 16) // validate checks it
	c := &gosnmp.GoSNMP{Target: host, Port: uint16(p), Transport: "udp", Timeout: 5 * time.Second, Retries: 1,
		Version: gosnmp.Version2c, Community: cmp.Or(t.Community, "public"), MaxOids: gosnmp.MaxOids}
	if t.Version == "3" {
		priv := privProtocols[strings.ToUpper(cmp.Or(t.Priv, "AES"))]
		level := gosnmp.AuthPriv
		if priv == gosnmp.NoPriv {
			level = gosnmp.AuthNoPriv
		}
		c.Version, c.SecurityModel, c.MsgFlags = gosnmp.Version3, gosnmp.UserSecurityModel, level
		c.SecurityParameters = &gosnmp.UsmSecurityParameters{
			UserName:                 t.User,
			AuthenticationProtocol:   authProtocols[strings.ToUpper(cmp.Or(t.Auth, "SHA256"))],
			AuthenticationPassphrase: t.AuthPassword,
			PrivacyProtocol:          priv,
			PrivacyPassphrase:        t.PrivPassword,
			// A trap comes from the agent: its engine is authoritative.
			AuthoritativeEngineID:    engineID,
			AuthoritativeEngineBoots: boots,
			AuthoritativeEngineTime:  0,
		}
	}
	return c
}

// engineID returns the snmpEngineID of the agent for v3 traps (RFC
// 3411): the enterprise number, the format "text" and the host name.
func (a *Agent) engineID() string {
	pen := cmp.Or(a.cfg.Enterprise, DocumentationPEN)
	name := cmp.Or(a.sys.Name, "dpbx")
	name = name[:min(len(name), 27)] // an engine ID has 32 octets at most
	return string([]byte{byte(pen>>24) | 0x80, byte(pen >> 16), byte(pen >> 8), byte(pen), 4}) + name
}

// queueTraps puts each raise, change and clear of an alarm in the trap
// queue, from the start of the agent. A full queue loses the event.
func (a *Agent) queueTraps() {
	if len(a.cfg.Traps) == 0 {
		return
	}
	a.traps = make(chan alarm.Event, 64)
	a.board.Notify(func(e alarm.Event) {
		if e.Kind == alarm.Ack {
			return
		}
		select {
		case a.traps <- e:
		default:
			a.log.Warn("snmp: the trap queue is full; the trap is lost", "alarm", e.Alarm.Name())
		}
	})
}

// startTraps sends a trap to each manager for each event of the queue,
// in its own goroutine, until ctx ends.
func (a *Agent) startTraps(ctx context.Context) {
	if a.traps == nil {
		return
	}
	queue := a.traps
	boots := uint32(a.sys.Started.Unix() & 0x7fffffff) // a new value at each start
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-queue:
				for i := range a.cfg.Traps {
					t := &a.cfg.Traps[i]
					minSev, _ := alarm.ParseSeverity(cmp.Or(t.MinSeverity, "minor"))
					if e.Level() < minSev {
						continue
					}
					if err := a.sendTrap(t, e, boots); err != nil {
						a.log.Warn("snmp: the trap was not sent", "to", t.Addr, "err", err)
					}
				}
			}
		}
	}()
}

// sendTrap sends the trap of one event to one manager.
func (a *Agent) sendTrap(t *TrapConfig, e alarm.Event, boots uint32) error {
	c := t.client(a.engineID(), boots)
	if err := c.Connect(); err != nil {
		return err
	}
	defer c.Conn.Close()
	_, err := c.SendTrap(gosnmp.SnmpTrap{Variables: a.trapVars(e)})
	return err
}

// trapVars returns the variables of the trap of an event: sysUpTime,
// snmpTrapOID, and the index, the severity, the source, the item and
// the text of the alarm.
func (a *Agent) trapVars(e alarm.Event) []gosnmp.SnmpPDU {
	n := notifyRaised
	switch e.Kind {
	case alarm.Change:
		n = notifyChanged
	case alarm.Clear:
		n = notifyCleared
	}
	al := e.Alarm
	id := uint32(al.ID)
	ticks := uint32(a.now().Sub(a.sys.Started) / (10 * time.Millisecond))
	str := func(c int, s string) gosnmp.SnmpPDU {
		return gosnmp.SnmpPDU{Name: a.tree.column(c).with(id).String(), Type: gosnmp.OctetString, Value: s}
	}
	return []gosnmp.SnmpPDU{
		{Name: sysUpTime.String(), Type: gosnmp.TimeTicks, Value: ticks},
		{Name: snmpTrapOID.String(), Type: gosnmp.ObjectIdentifier, Value: a.tree.notify(n).String()},
		{Name: a.tree.column(colSeverity).with(id).String(), Type: gosnmp.Integer, Value: itu(al.Severity)},
		str(colSource, al.Source), str(colObject, al.Object), str(colText, al.Text),
	}
}
