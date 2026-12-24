// Package espa is channel.espa: ESPA 4.4.4 links to nurse call, alarm
// and paging systems. A nurse call system sends its calls to D-PBX,
// and D-PBX gives them as text messages to the phones (the screens of
// DECT and SIP handsets). D-PBX also sends texts to the pagers of a
// paging system: the target "espa:<pager>@<link>".
package espa

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/espa"
	"github.com/D-Modem/pbx/protocol/mobile/serial"
)

// info is the registry entry of the channel; serve makes it with New.
var info = module.Info{ID: "channel.espa"}

// Config is the "espa" object of the configuration.
type Config struct {
	Links map[string]Link `json:"links"` // the links by name
}

// Link is one ESPA 4.4.4 link. Give one of Port, Dial or Listen.
type Link struct {
	Port   string `json:"port"`   // a serial port, for example /dev/ttyS0
	Baud   int    `json:"baud"`   // the speed of Port; default 9600
	Format string `json:"format"` // the characters of Port; default "7E2" (ESPA 4.4.4)
	Dial   string `json:"dial"`   // host:port of a serial server (TCP raw mode)
	Listen string `json:"listen"` // a TCP address where the other system connects
	// Address is the address of D-PBX on the link, "0" to "9";
	// default "2" (the paging system).
	Address string `json:"address"`
	Peer    string `json:"peer"` // the address of the other system; default "1"
	// Control makes D-PBX the control station that polls the other
	// system. Most nurse call systems are the control station.
	Control bool `json:"control"`
	// Pagers maps a call address of the other system to the targets
	// of its texts, for example "sip:201". The key "*" is for the
	// other addresses. With no targets, a call to address A goes to
	// "sip:A".
	Pagers map[string][]string `json:"pagers"`
	// Status sends the status of each call back: "paged" when a
	// target got the text, "absent" when none did.
	Status bool `json:"status"`
	// Cancel sends a text for a reset (cancelled) call. Without it,
	// D-PBX only logs it.
	Cancel bool `json:"cancel"`
}

// The limits of the channel.
const (
	deliverTime  = 30 * time.Second // the time to give a call to the phones
	retryTime    = 5 * time.Second  // the wait before D-PBX opens a failed link again
	causeNoCalls = 79               // service or option not implemented
)

// link is a checked Link and its station.
type link struct {
	Link
	name    string
	station *espa.Link
	open    func(ctx context.Context) (io.ReadWriteCloser, error) // nil with Listen
	mode    serial.Mode

	mu   sync.Mutex
	last map[string]string // the last status of each call address
}

// Channel is the ESPA channel driver.
type Channel struct {
	links  map[string]*link
	texts  module.Texter    // gives the calls to the phones
	events module.EventSink // nil for none
	log    *slog.Logger
}

// call is the data of the event "espa.call".
type call struct {
	Link      string `json:"link"`
	Address   string `json:"address"`
	Message   string `json:"message,omitempty"`
	Priority  string `json:"priority"` // "alarm", "high" or "normal"
	Reset     bool   `json:"reset,omitempty"`
	Delivered int    `json:"delivered"` // the targets that got the text
}

// priorities are the names of the priorities in the event.
var priorities = map[string]string{espa.PrioAlarm: "alarm", espa.PrioHigh: "high", espa.PrioNormal: "normal", "": "normal"}

// New checks the configuration and makes the channel.
//
//   - texts: sends the texts of the calls; usually the switch. If it
//     is also a module.EventSink, it gets the event "espa.call".
func New(cfg Config, texts module.Texter, log *slog.Logger) (*Channel, error) {
	c := &Channel{links: map[string]*link{}, texts: texts, log: cmp.Or(log, slog.Default())}
	c.events, _ = texts.(module.EventSink)
	for name, l := range cfg.Links {
		k, err := c.check(name, l)
		if err != nil {
			return nil, err
		}
		c.links[name] = k
	}
	if len(c.links) == 0 {
		return nil, errors.New("espa: no links")
	}
	return c, nil
}

// check checks one link and makes its station.
func (c *Channel) check(name string, l Link) (*link, error) {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("espa: link %q: "+format, append([]any{name}, a...)...)
	}
	if name == "" || strings.ContainsAny(name, "@:/ ") {
		return nil, fmt.Errorf("espa: link name %q is empty or has @, :, / or a space", name)
	}
	k := &link{Link: l, name: name, last: map[string]string{}}
	switch n := btoi(l.Port != "") + btoi(l.Dial != "") + btoi(l.Listen != ""); {
	case n != 1:
		return nil, bad("give one of port, dial or listen")
	case l.Port != "":
		mode, err := serial.ParseMode(cmp.Or(l.Format, "7E2"), cmp.Or(l.Baud, 9600))
		if err != nil {
			return nil, bad("%v", err)
		}
		k.open = func(context.Context) (io.ReadWriteCloser, error) { return serial.OpenMode(l.Port, mode) }
	case l.Dial != "":
		k.open = func(ctx context.Context) (io.ReadWriteCloser, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", l.Dial)
		}
	}
	addr, err := address(l.Address, '2')
	if err != nil {
		return nil, bad("address: %v", err)
	}
	peer, err := address(l.Peer, '1')
	if err != nil {
		return nil, bad("peer: %v", err)
	}
	if addr == peer {
		return nil, bad("address and peer are the same")
	}
	k.station = espa.New(espa.Config{Address: addr, Peer: peer, Control: l.Control,
		Log: c.log, Handle: func(b espa.Block) byte { return c.handle(k, b) }})
	return k, nil
}

// address reads a station address, "0" to "9".
func address(s string, def byte) (byte, error) {
	switch {
	case s == "":
		return def, nil
	case len(s) == 1 && s[0] >= '0' && s[0] <= '9':
		return s[0], nil
	}
	return 0, fmt.Errorf("%q is not 0 to 9", s)
}

// btoi returns 1 for true.
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ModuleInfo returns the registry entry.
func (*Channel) ModuleInfo() module.Info { return info }

// Scheme returns "espa".
func (*Channel) Scheme() string { return "espa" }

// Dial refuses all calls: the channel has only text messages.
func (*Channel) Dial(context.Context, string, module.DialOptions) (module.Leg, error) {
	return nil, &module.DialError{Cause: causeNoCalls, Text: "channel.espa has no calls"}
}

// Receive runs the links until ctx ends. A link that fails opens
// again after a short wait.
func (c *Channel) Receive(ctx context.Context, _ module.Router) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(c.links))
	for _, k := range c.links {
		if k.Listen != "" {
			l, err := net.Listen("tcp", k.Listen)
			if err != nil {
				return fmt.Errorf("espa: link %q: %w", k.name, err)
			}
			wg.Go(func() { errs <- c.serve(ctx, k, l) })
			continue
		}
		wg.Go(func() { c.run(ctx, k) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// run opens a serial port or a serial server, and opens it again when
// it fails, until ctx ends.
func (c *Channel) run(ctx context.Context, k *link) {
	for ctx.Err() == nil {
		rw, err := k.open(ctx)
		if err == nil {
			c.log.Info("espa: link up", "link", k.name)
			err = k.station.Run(ctx, rw)
		}
		if ctx.Err() != nil {
			return
		}
		c.log.Warn("espa: link down", "link", k.name, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(retryTime):
		}
	}
}

// serve takes the connections of the other system on l, one at a
// time, until ctx ends.
func (c *Channel) serve(ctx context.Context, k *link, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("espa: link %q: %w", k.name, err)
		}
		c.log.Info("espa: link up", "link", k.name, "from", conn.RemoteAddr())
		err = k.station.Run(ctx, conn)
		if ctx.Err() != nil {
			return nil
		}
		c.log.Warn("espa: link down", "link", k.name, "err", err)
	}
}

// handle takes one block from the other system and returns the
// answer: 0 for ACK or an error code for NAK.
func (c *Channel) handle(k *link, b espa.Block) byte {
	addr := b.Get(espa.RecAddress)
	switch b.Header {
	case espa.HeaderCall:
		if addr == "" {
			return espa.ErrInvalid
		}
		go c.deliver(k, b)
	case espa.HeaderRequest:
		if k.Status && addr != "" {
			k.mu.Lock()
			st := cmp.Or(k.last[addr], espa.StatusAbsent)
			k.mu.Unlock()
			go c.status(k, b, st)
		}
	default:
		c.log.Debug("espa: block not used", "link", k.name, "header", b.Header)
	}
	return 0
}

// deliver gives a call to the targets of its address and sends the
// status back.
func (c *Channel) deliver(k *link, b espa.Block) {
	addr, msg := b.Get(espa.RecAddress), b.Get(espa.RecMessage)
	ev := call{Link: k.name, Address: addr, Message: msg, Priority: cmp.Or(priorities[b.Get(espa.RecPrio)], "normal"),
		Reset: b.Get(espa.RecType) == espa.TypeReset}
	emit := func() {
		c.log.Info("espa: call", "link", k.name, "address", addr, "priority", ev.Priority, "reset", ev.Reset, "delivered", ev.Delivered)
		if c.events != nil {
			c.events.Event("espa.call", ev)
		}
	}
	if ev.Reset && !k.Cancel {
		emit()
		return
	}
	body := cmp.Or(msg, "Call "+addr)
	switch {
	case ev.Reset:
		body = "Cleared: " + body
	case ev.Priority == "alarm":
		body = "ALARM: " + body
	}
	targets := k.targets(addr)
	ctx, cancel := context.WithTimeout(context.Background(), deliverTime)
	defer cancel()
	t := module.Text{From: "espa", Name: k.name, To: addr, Body: body}
	for i, err := range module.DeliverText(ctx, c.texts, targets, t) {
		if err != nil {
			c.log.Warn("espa: call not delivered", "link", k.name, "address", addr, "target", targets[i], "err", err)
			continue
		}
		ev.Delivered++
	}
	emit()
	if ev.Reset {
		return
	}
	st := espa.StatusPaged
	if ev.Delivered == 0 {
		st = espa.StatusAbsent
	}
	k.mu.Lock()
	k.last[addr] = st
	k.mu.Unlock()
	if k.Status {
		c.status(k, b, st)
	}
}

// targets returns the targets of a call address.
func (k *link) targets(addr string) []string {
	if t, ok := k.Pagers[addr]; ok {
		return t
	}
	if t, ok := k.Pagers["*"]; ok {
		return t
	}
	return []string{"sip:" + addr}
}

// status sends the status of a call to the other system. The block
// has the records of the call that identify it (address, message and
// beep coding) and the status.
func (c *Channel) status(k *link, b espa.Block, st string) {
	out := espa.Block{Header: espa.HeaderStatus}
	for _, r := range b.Records {
		if r.ID == espa.RecAddress || r.ID == espa.RecMessage || r.ID == espa.RecBeep {
			out.Records = append(out.Records, r)
		}
	}
	out.Records = append(out.Records, espa.Record{ID: espa.RecStatus, Data: st})
	ctx, cancel := context.WithTimeout(context.Background(), deliverTime)
	defer cancel()
	if err := k.station.Send(ctx, out); err != nil {
		c.log.Warn("espa: status not sent", "link", k.name, "address", b.Get(espa.RecAddress), "err", err)
	}
}

// SendText sends a text to a pager of the paging system on a link
// (module.Texter). It returns when the paging system takes the call.
//
//   - target: "espa:<pager>@<link>"; with one link, "espa:<pager>".
//   - t: the message. The paging system gets printable ASCII, at most
//     128 characters.
func (c *Channel) SendText(ctx context.Context, target string, t module.Text) error {
	dest, ok := strings.CutPrefix(target, "espa:")
	pager, name, _ := strings.Cut(dest, "@")
	if !ok || pager == "" || len(pager) > espa.MaxAddress {
		return fmt.Errorf("%w: %q is not espa:pager@link", module.ErrNoText, target)
	}
	if name == "" && len(c.links) == 1 {
		name = slices.Collect(maps.Keys(c.links))[0]
	}
	k := c.links[name]
	if k == nil {
		return fmt.Errorf("%w: no espa link %q", module.ErrNoText, name)
	}
	b := espa.Block{Header: espa.HeaderCall, Records: []espa.Record{
		{ID: espa.RecAddress, Data: espa.Text(pager, espa.MaxAddress)},
		{ID: espa.RecMessage, Data: espa.Text(t.Body, espa.MaxMessage)},
	}}
	if err := k.station.Send(ctx, b); err != nil {
		return fmt.Errorf("espa: link %q: %w", name, err)
	}
	return nil
}
