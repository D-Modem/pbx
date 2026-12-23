package iax

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/D-Modem/pbx/protocol/iax"
)

// Registration limits, in seconds.
const (
	minRefresh = 60
	maxRefresh = 3600
)

// Binding is the address of a registered IAX2 phone.
type Binding struct {
	Addr    netip.AddrPort
	Expires time.Time
}

// registrar keeps the addresses of the registered phones.
type registrar struct {
	mu    sync.Mutex
	users map[string]Binding
}

// newRegistrar makes an empty registrar.
func newRegistrar() *registrar { return &registrar{users: make(map[string]Binding)} }

// set records a binding; a zero refresh removes it.
func (r *registrar) set(user string, addr netip.AddrPort, refresh int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if refresh == 0 {
		delete(r.users, user)
		return
	}
	r.users[user] = Binding{Addr: addr, Expires: time.Now().Add(time.Duration(refresh) * time.Second)}
}

// get returns the binding of a user that did not expire.
func (r *registrar) get(user string) (Binding, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.users[user]
	if !ok || time.Now().After(b.Expires) {
		return Binding{}, false
	}
	return b, true
}

// prune removes the expired bindings.
func (r *registrar) prune() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for u, b := range r.users {
		if now.After(b.Expires) {
			delete(r.users, u)
		}
	}
}

// Registered returns the binding of a user, if the user is registered.
func (c *Channel) Registered(user string) (Binding, bool) { return c.reg.get(user) }

// dateTime encodes a time for IEDateTime (RFC 5456 section 8.6.28).
func dateTime(t time.Time) uint32 {
	t = t.UTC()
	return uint32(t.Second()/2) | uint32(t.Minute())<<5 | uint32(t.Hour())<<11 |
		uint32(t.Day())<<16 | uint32(t.Month())<<21 | uint32(t.Year()-2000)<<25
}

// registration answers a REGREQ or REGREL of a phone: a challenge, then
// REGACK or REGREJ.
//
//   - p: the call of the registration; its first frame is in p.in.
func (c *Channel) registration(p *pcall) {
	defer p.end(nil)
	f, err := p.next(time.Second)
	if err != nil {
		return
	}
	ies, _ := iax.ParseIEs(f.Data)
	user := ies.Str(iax.IEUsername)
	secret, known := c.cfg.Users[user]
	ip := p.addr.Addr().String()
	reject := func() {
		c.ban.Fail(ip)
		p.sendIEs(iax.CmdRegRej, iax.IEs{}.AddStr(iax.IECause, "Registration Refused").AddU8(iax.IECauseCode, 21))
		p.waitAcked(2 * time.Second)
	}
	// An unknown user gets a challenge too, so that the answer does
	// not tell which users exist.
	challenge := iax.NewChallenge()
	p.sendIEs(iax.CmdRegAuth, iax.IEs{}.AddStr(iax.IEUsername, user).AddU16(iax.IEAuthMethods, iax.AuthMD5).AddStr(iax.IEChallenge, challenge))
	if f, err = p.next(10 * time.Second); err != nil {
		return
	}
	ies, _ = iax.ParseIEs(f.Data)
	if !known || f.Sub != iax.CmdRegReq && f.Sub != iax.CmdRegRel || !iax.CheckMD5(challenge, secret, ies.Str(iax.IEMD5Result)) {
		c.log.Info("iax: registration failed", "user", user, "from", p.addr)
		reject()
		return
	}
	c.ban.Success(ip)
	refresh := int(ies.Uint(iax.IERefresh))
	switch {
	case f.Sub == iax.CmdRegRel:
		refresh = 0
	case refresh < minRefresh:
		refresh = minRefresh
	case refresh > maxRefresh:
		refresh = maxRefresh
	}
	c.reg.set(user, p.addr, refresh)
	c.log.Info("iax: registered", "user", user, "addr", p.addr, "refresh", refresh)
	p.sendIEs(iax.CmdRegAck, iax.IEs{}.AddStr(iax.IEUsername, user).AddU32(iax.IEDateTime, dateTime(time.Now())).AddU16(iax.IERefresh, uint16(refresh)))
	p.waitAcked(2 * time.Second)
}

// registerLoop registers D-PBX at a trunk until ctx ends.
func (c *Channel) registerLoop(ctx context.Context, t *trunk) {
	for {
		wait := time.Minute
		if refresh, err := c.register(t); err != nil {
			c.log.Warn("iax: trunk registration failed", "trunk", t.name, "err", err)
		} else {
			c.log.Info("iax: registered at trunk", "trunk", t.name, "refresh", refresh)
			wait = time.Duration(refresh) * time.Second * 3 / 4
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// register registers one time at a trunk and returns the registration
// time that the trunk gives.
func (c *Channel) register(t *trunk) (int, error) {
	if !t.addr.IsValid() {
		a, err := resolve(t.cfg.Host)
		if err != nil {
			return 0, err
		}
		t.addr = a
	}
	p, ok := c.newCall(t.addr)
	if !ok {
		return 0, errNoCallNo
	}
	defer p.end(nil)
	base := iax.IEs{}.AddStr(iax.IEUsername, t.cfg.User).AddU16(iax.IERefresh, uint16(t.cfg.Refresh))
	p.sendIEs(iax.CmdRegReq, base.AddStr(iax.IECallToken, ""))
	for {
		f, err := p.next(15 * time.Second)
		if err != nil {
			return 0, err
		}
		ies, _ := iax.ParseIEs(f.Data)
		if f.Type != iax.TypeIAX {
			continue
		}
		switch f.Sub {
		case iax.CmdCallToken:
			base = base.AddStr(iax.IECallToken, ies.Str(iax.IECallToken))
			p.restart(iax.CmdRegReq, base)
		case iax.CmdRegAuth:
			if ies.Uint(iax.IEAuthMethods)&iax.AuthMD5 == 0 {
				return 0, errNoMD5
			}
			p.sendIEs(iax.CmdRegReq, base.AddStr(iax.IEMD5Result, iax.MD5Result(ies.Str(iax.IEChallenge), t.cfg.Secret)))
		case iax.CmdRegAck:
			p.waitAcked(time.Second)
			return max(int(ies.Uint(iax.IERefresh)), 10), nil
		case iax.CmdRegRej:
			return 0, &rejectError{ies.Str(iax.IECause)}
		}
	}
}
