package gsm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/mobile/at"
	"github.com/D-Modem/pbx/protocol/mobile/pdu"
)

// The times of a modem.
var (
	reopenDelay  = 10 * time.Second       // after the AT port fails
	scanInterval = time.Minute            // between scans of the stored SMS
	pollActive   = time.Second            // AT+CLCC in a call
	pollDialing  = 250 * time.Millisecond // AT+CLCC while an outgoing call rings
	dialGrace    = 2 * time.Second        // after ATD, an empty AT+CLCC does not end the call
	clipWait     = 300 * time.Millisecond // for +CLIP after the first RING
	partsTimeout = 10 * time.Minute       // for the missing parts of a long SMS
)

// modem is one USB modem.
type modem struct {
	c      *Channel
	cfg    ModemConfig
	prof   profile
	format media.Format
	open   opener
	log    *slog.Logger
	scan   chan struct{} // asks for a scan of the stored SMS
	poke   chan struct{} // asks for an AT+CLCC now

	mu        sync.Mutex
	port      *at.Port // nil while the modem is down
	call      *call    // the call; nil when the modem is free
	ref       byte     // the reference of the next long SMS
	pinSent   bool     // the PIN is sent one time only
	session   ussdSession
	firstSeen map[string]time.Time // the parts of long SMS that wait
}

// ussdSession is the USSD dialogue of a modem.
type ussdSession struct {
	code    string // the code of the request, for example "*100#"
	replyTo string // the target of the answers
	open    bool   // the network waits for a reply
}

// newModem makes a modem; run opens it.
func newModem(c *Channel, cfg ModemConfig, prof profile, format media.Format, open opener) *modem {
	return &modem{
		c: c, cfg: cfg, prof: prof, format: format, open: open,
		log:       c.log.With("modem", cfg.Name),
		scan:      make(chan struct{}, 1),
		poke:      make(chan struct{}, 1),
		firstSeen: map[string]time.Time{},
	}
}

// signal puts a token in a channel of one slot, if it is empty.
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// up tells if the AT port is open and ready.
func (m *modem) up() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.port != nil
}

// idle tells if the modem is up and has no call.
func (m *modem) idle() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.port != nil && m.call == nil
}

// allows tells if a local user can send SMS and USSD with the modem.
func (m *modem) allows(user string) bool {
	return len(m.cfg.Senders) == 0 || slices.Contains(m.cfg.Senders, user)
}

// at returns the AT port, or nil while the modem is down.
func (m *modem) at() *at.Port {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.port
}

// cmd sends one command.
func (m *modem) cmd(ctx context.Context, cmd string, timeout time.Duration) ([]string, error) {
	p := m.at()
	if p == nil {
		return nil, errDown
	}
	return p.Cmd(ctx, cmd, timeout)
}

// cmds sends a list of commands of the profile, and logs the failures.
func (m *modem) cmds(ctx context.Context, list []string) {
	for _, c := range list {
		if _, err := m.cmd(ctx, c, 0); err != nil {
			m.log.Warn("gsm: command failed", "cmd", c, "err", err)
		}
	}
}

// run opens the AT port, and opens it again after a failure, until ctx
// ends.
func (m *modem) run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := m.attach(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("gsm: modem down", "err", err)
		}
		sleep(ctx, reopenDelay)
	}
}

// attach runs one open AT port until it fails or ctx ends.
func (m *modem) attach(ctx context.Context) error {
	rw, err := m.open(m.cfg.AT)
	if err != nil {
		return err
	}
	p := at.New(rw)
	defer p.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // a failed port ends the session
		select {
		case <-p.Done():
			cancel()
		case <-sctx.Done():
		}
	}()
	if err := m.start(sctx, p); err != nil {
		return err
	}
	m.mu.Lock()
	m.port = p
	m.mu.Unlock()
	defer func() {
		m.endCall(31) // the call cannot go on without the AT port
		m.mu.Lock()
		m.port = nil
		m.mu.Unlock()
	}()
	m.log.Info("gsm: modem ready")
	var wg sync.WaitGroup
	wg.Go(func() { m.urcs(sctx, p) })
	wg.Go(func() { m.poll(sctx) })
	wg.Go(func() { m.smsLoop(sctx) })
	wg.Wait()
	if err := p.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// start sends the start commands, the PIN and the commands of the
// profile, and logs the network and the signal.
func (m *modem) start(ctx context.Context, p *at.Port) error {
	// The first AT can meet old data in the modem: try three times.
	var err error
	for range 3 {
		if _, err = p.Cmd(ctx, "AT", 2*time.Second); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("no answer to AT: %w", err)
	}
	for _, c := range common {
		if _, err := p.Cmd(ctx, c, 0); err != nil {
			m.log.Warn("gsm: command failed", "cmd", c, "err", err)
		}
	}
	if err := m.unlock(ctx, p); err != nil {
		return err
	}
	for _, c := range append(slices.Clone(m.prof.init), m.cfg.Init...) {
		if _, err := p.Cmd(ctx, c, 0); err != nil {
			m.log.Warn("gsm: command failed", "cmd", c, "err", err)
		}
	}
	info := []any{}
	for _, q := range []struct{ name, cmd string }{{"operator", "AT+COPS?"}, {"signal", "AT+CSQ"}} {
		if l, err := p.Cmd(ctx, q.cmd, 0); err == nil && len(l) > 0 {
			info = append(info, q.name, strings.Join(at.Field(l[0]), ","))
		}
	}
	m.log.Info("gsm: network", info...)
	return nil
}

// errPIN tells that the SIM card needs a PIN or PUK that D-PBX cannot
// give. D-PBX does not try again, so that the SIM card does not lock.
var errPIN = errors.New("gsm: the SIM card is locked; check the pin, then restart D-PBX")

// unlock sends the PIN if the SIM card asks for it.
func (m *modem) unlock(ctx context.Context, p *at.Port) error {
	l, err := p.Cmd(ctx, "AT+CPIN?", 0)
	if err != nil || len(l) == 0 {
		return fmt.Errorf("SIM card: %v", err)
	}
	state := strings.TrimSpace(at.Field(l[0])[0])
	switch {
	case state == "READY":
		return nil
	case state != "SIM PIN" || m.cfg.PIN == "":
		return fmt.Errorf("%w (%s)", errPIN, state)
	}
	m.mu.Lock()
	sent := m.pinSent
	m.pinSent = true
	m.mu.Unlock()
	if sent {
		return fmt.Errorf("%w (the pin was refused before)", errPIN)
	}
	if _, err := p.Cmd(ctx, `AT+CPIN="`+m.cfg.PIN+`"`, 20*time.Second); err != nil {
		return fmt.Errorf("%w: %v", errPIN, err)
	}
	sleep(ctx, 3*time.Second) // the SIM card reads its files
	return nil
}

// urcs handles the unsolicited result codes of the modem.
func (m *modem) urcs(ctx context.Context, p *at.Port) {
	for {
		var l string
		select {
		case l = <-p.URCs():
		case <-ctx.Done():
			return
		}
		switch {
		case l == "RING" || strings.HasPrefix(l, "+CRING:"):
			m.ring(ctx, "")
		case strings.HasPrefix(l, "+CLIP:"):
			m.ring(ctx, at.Field(l)[0])
		case l == "NO CARRIER" || strings.HasPrefix(l, "VOICE CALL: END") ||
			strings.HasPrefix(l, "^CEND:") || strings.HasPrefix(l, "MISSED_CALL"):
			m.endCall(16)
		case l == "BUSY":
			m.endCall(17)
		case l == "NO ANSWER":
			m.endCall(19)
		case strings.HasPrefix(l, "VOICE CALL: BEGIN") || strings.HasPrefix(l, "^CONN:"):
			signal(m.poke)
		case strings.HasPrefix(l, "+CMTI:"):
			signal(m.scan)
		case strings.HasPrefix(l, "+CUSD:"):
			m.ussdResult(ctx, l)
		}
	}
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// smsLoop scans the stored SMS at the start, after each +CMTI, and
// each minute.
func (m *modem) smsLoop(ctx context.Context) {
	t := time.NewTicker(scanInterval)
	defer t.Stop()
	for {
		m.scanSMS(ctx)
		select {
		case <-m.scan:
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

// stored is one SMS in the memory of the modem.
type stored struct {
	index int
	msg   pdu.Message
}

// scanSMS reads all the stored SMS, gives the complete messages to the
// targets of SMSTo, and deletes them. A long message waits for its
// parts for partsTimeout. A message that no target took stays, for
// the next scan.
func (m *modem) scanSMS(ctx context.Context) {
	lines, err := m.cmd(ctx, "AT+CMGL=4", 30*time.Second)
	if err != nil {
		m.log.Warn("gsm: list SMS", "err", err)
		return
	}
	groups := map[string][]stored{}
	var keys []string
	for i := 0; i+1 < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "+CMGL:") {
			continue
		}
		idx, err := strconv.Atoi(at.Field(lines[i])[0])
		i++
		if err != nil {
			continue
		}
		msg, err := pdu.Decode(lines[i])
		switch {
		case err != nil:
			m.log.Warn("gsm: bad SMS", "index", idx, "err", err)
			continue
		case msg.Type == pdu.TypeSubmit:
			continue // a message to send that another program stored
		case msg.Type != pdu.TypeDeliver:
			m.deleteSMS(ctx, idx) // a status report
			continue
		}
		key := fmt.Sprintf("%d", idx)
		if msg.Total > 1 {
			key = fmt.Sprintf("%s/%d/%d", msg.From, msg.Ref, msg.Total)
		}
		if groups[key] == nil {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], stored{idx, msg})
	}
	now := time.Now()
	m.mu.Lock()
	for k := range m.firstSeen { // forget the parts that are gone
		if groups[k] == nil {
			delete(m.firstSeen, k)
		}
	}
	m.mu.Unlock()
	for _, k := range keys {
		parts := groups[k]
		slices.SortFunc(parts, func(a, b stored) int { return a.msg.Seq - b.msg.Seq })
		first := parts[0].msg
		if complete := len(parts) >= first.Total; !complete {
			m.mu.Lock()
			seen, ok := m.firstSeen[k]
			if !ok {
				m.firstSeen[k] = now
			}
			m.mu.Unlock()
			if !ok || now.Sub(seen) < partsTimeout {
				continue
			}
		}
		var body strings.Builder
		next := 1
		for _, p := range parts {
			if p.msg.Seq != next {
				body.WriteString("[…]") // a part that did not come
			}
			body.WriteString(p.msg.Text)
			next = p.msg.Seq + 1
		}
		if next <= first.Total {
			body.WriteString("[…]")
		}
		if !m.deliver(ctx, first.From, body.String()) {
			continue
		}
		for _, p := range parts {
			m.deleteSMS(ctx, p.index)
		}
		m.mu.Lock()
		delete(m.firstSeen, k)
		m.mu.Unlock()
	}
}

// deleteSMS deletes a stored SMS.
func (m *modem) deleteSMS(ctx context.Context, index int) {
	if _, err := m.cmd(ctx, "AT+CMGD="+strconv.Itoa(index), 0); err != nil {
		m.log.Warn("gsm: delete SMS", "index", index, "err", err)
	}
}

// maxText is the largest text that D-PBX gives to a phone in one
// message. A longer SMS goes in more than one message.
const maxText = 900

// deliver gives an incoming SMS to the targets of SMSTo. It tells if
// the message can be deleted: one target took it, or there are no
// targets.
func (m *modem) deliver(ctx context.Context, from, body string) bool {
	m.c.remember(from, m)
	if len(m.cfg.SMSTo) == 0 || m.c.texts == nil {
		m.log.Info("gsm: SMS with no target", "from", from, "chars", len([]rune(body)))
		return true
	}
	took := false
	for _, target := range m.cfg.SMSTo {
		ok := true
		for _, chunk := range chunks(body, maxText) {
			err := m.c.texts.SendText(ctx, target, module.Text{From: from, To: m.cfg.Name, Body: chunk})
			if err != nil {
				m.log.Warn("gsm: SMS not delivered", "from", from, "target", target, "err", err)
				ok = false
				break
			}
		}
		took = took || ok
	}
	m.log.Info("gsm: SMS", "from", from, "delivered", took)
	return took
}

// chunks cuts s into parts of at most n bytes, at character
// boundaries.
func chunks(s string, n int) []string {
	var out []string
	for len(s) > n {
		cut := n
		for cut > 0 && !utf8RuneStart(s[cut]) {
			cut--
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return append(out, s)
}

// utf8RuneStart tells if b is the first byte of a UTF-8 character.
func utf8RuneStart(b byte) bool { return b&0xc0 != 0x80 }

// sendSMS sends a message, in more than one part if it is long.
func (m *modem) sendSMS(ctx context.Context, num, body string) error {
	p := m.at()
	if p == nil {
		return errDown
	}
	m.mu.Lock()
	ref := m.ref
	m.ref++
	m.mu.Unlock()
	parts, err := pdu.Encode(num, body, ref)
	if err != nil {
		return err
	}
	for i, part := range parts {
		if _, err := p.CmdPrompt(ctx, "AT+CMGS="+strconv.Itoa(part.Len), part.Hex, 60*time.Second); err != nil {
			return fmt.Errorf("gsm: SMS part %d of %d: %w", i+1, len(parts), err)
		}
	}
	m.log.Info("gsm: SMS sent", "to", num, "parts", len(parts))
	return nil
}

// ussd sends a USSD request, or a reply in an open USSD dialogue. The
// answer comes later as +CUSD, and goes to t.ReplyTo.
func (m *modem) ussd(ctx context.Context, code string, t module.Text) error {
	m.mu.Lock()
	text := code
	if s := m.session; s.open && s.code == code && s.replyTo == t.ReplyTo && strings.TrimSpace(t.Body) != "" {
		text = strings.TrimSpace(t.Body) // the reply, for example "1"
	}
	m.session = ussdSession{code: code, replyTo: t.ReplyTo, open: true}
	m.mu.Unlock()
	req := pdu.USSDRequest(text, m.prof.packedUSSD)
	if _, err := m.cmd(ctx, `AT+CUSD=1,"`+req+`",15`, 20*time.Second); err != nil {
		m.mu.Lock()
		m.session.open = false
		m.mu.Unlock()
		return fmt.Errorf("gsm: USSD: %w", err)
	}
	return nil
}

// ussdStatus are the texts of the +CUSD results with no text.
var ussdStatus = map[string]string{
	"2": "The network ended the USSD session.",
	"4": "The network does not support this USSD request.",
	"5": "The USSD request timed out.",
}

// ussdResult gives the answer of the network to the user of the USSD
// session.
func (m *modem) ussdResult(ctx context.Context, line string) {
	f := at.Field(line)
	status := strings.TrimSpace(f[0])
	var text string
	if len(f) >= 2 {
		dcs := 15
		if len(f) >= 3 {
			if v, err := strconv.Atoi(strings.TrimSpace(f[2])); err == nil {
				dcs = v
			}
		}
		text = pdu.USSDText(f[1], dcs, m.prof.packedUSSD)
	}
	if text == "" {
		text = ussdStatus[status]
	}
	m.mu.Lock()
	s := m.session
	m.session.open = status == "1"
	m.mu.Unlock()
	if s.replyTo == "" || text == "" || m.c.texts == nil {
		m.log.Info("gsm: USSD answer with no user", "status", status)
		return
	}
	go func() {
		err := m.c.texts.SendText(ctx, s.replyTo, module.Text{From: s.code, To: s.replyTo, Body: text})
		if err != nil {
			m.log.Warn("gsm: USSD answer not delivered", "target", s.replyTo, "err", err)
		}
	}()
}
