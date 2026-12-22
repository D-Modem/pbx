package ppp

import (
	"encoding/binary"
	"math/rand/v2"
)

// The LCP options that D-PBX knows (RFC 1661 section 6, RFC 1662).
const (
	lcpMRU   = 1
	lcpACCM  = 2
	lcpAuth  = 3
	lcpMagic = 5
)

// The authentication protocols, as LCP names them.
const (
	AuthNone = ""
	AuthPAP  = "pap"
	AuthCHAP = "chap" // CHAP with MD5 (RFC 1994)
)

// chapMD5 is the algorithm byte of CHAP with MD5.
const chapMD5 = 5

// lcp is the Link Control Protocol of one link. It implements
// negotiator.
type lcp struct {
	l *Link

	// Our side.
	magic    uint32
	wantAuth string // the protocol that the server asks for; AuthNone for a client
	sendACCM bool   // false after the peer rejects the ACCM option

	// The peer side, from its Configure-Request.
	peerAuth  string // the protocol that the peer asks us to use (client)
	peerMagic uint32
	peerACCM  uint32 // the writer uses it when LCP is open (RFC 1662 section 7.1)
}

// newLCP makes the LCP of a link.
func newLCP(l *Link) *lcp {
	return &lcp{l: l, magic: rand.Uint32() | 1, wantAuth: l.cfg.Auth, sendACCM: true, peerACCM: 0xffffffff}
}

// request returns our options: an ACCM of 0 (D-PBX reads all control
// characters), the magic number and, on a server, the authentication
// protocol.
func (p *lcp) request() []option {
	var opts []option
	if p.sendACCM {
		opts = append(opts, u32Option(lcpACCM, 0))
	}
	opts = append(opts, u32Option(lcpMagic, p.magic))
	switch p.wantAuth {
	case AuthPAP:
		opts = append(opts, option{typ: lcpAuth, data: binary.BigEndian.AppendUint16(nil, ProtoPAP)})
	case AuthCHAP:
		opts = append(opts, option{typ: lcpAuth, data: append(binary.BigEndian.AppendUint16(nil, ProtoCHAP), chapMD5)})
	}
	return opts
}

// check examines the options of the peer. D-PBX accepts an MRU of 576
// or more, any ACCM, a magic number that is not its own and, on a
// client, PAP or CHAP-MD5. It rejects all other options, also the
// field compression options.
func (p *lcp) check(opts []option) (byte, []option) {
	var naks, rejs []option
	auth := AuthNone
	for _, o := range opts {
		switch o.typ {
		case lcpMRU:
			if v, ok := o.u16(); !ok {
				rejs = append(rejs, o)
			} else if v < 576 {
				naks = append(naks, option{typ: lcpMRU, data: binary.BigEndian.AppendUint16(nil, 576)})
			}
		case lcpACCM:
			if _, ok := o.u32(); !ok {
				rejs = append(rejs, o)
			}
		case lcpMagic:
			if v, ok := o.u32(); !ok {
				rejs = append(rejs, o)
			} else if v == p.magic {
				// The link loops back to us, or both sides picked the
				// same number. Ask for another one.
				naks = append(naks, u32Option(lcpMagic, rand.Uint32()|1))
			}
		case lcpAuth:
			var proto uint16
			if len(o.data) >= 2 {
				proto = binary.BigEndian.Uint16(o.data)
			}
			switch {
			case len(o.data) < 2 || p.l.cfg.User == "":
				rejs = append(rejs, o) // a server, or a client with no account
			case proto == ProtoPAP && len(o.data) == 2:
				auth = AuthPAP
			case proto == ProtoCHAP && len(o.data) == 3 && o.data[2] == chapMD5:
				auth = AuthCHAP
			default:
				naks = append(naks, option{typ: lcpAuth, data: append(binary.BigEndian.AppendUint16(nil, ProtoCHAP), chapMD5)})
			}
		default:
			rejs = append(rejs, o)
		}
	}
	switch {
	case len(rejs) > 0:
		return codeConfRej, rejs
	case len(naks) > 0:
		return codeConfNak, naks
	}
	// Apply the accepted options.
	p.peerAuth, p.peerACCM = auth, 0xffffffff
	for _, o := range opts {
		switch o.typ {
		case lcpACCM:
			p.peerACCM, _ = o.u32()
		case lcpMagic:
			p.peerMagic, _ = o.u32()
		}
	}
	return codeConfAck, opts
}

// nak takes the values that the peer suggests: a new magic number, or
// the other authentication protocol if the server permits it.
func (p *lcp) nak(opts []option) {
	for _, o := range opts {
		switch o.typ {
		case lcpMagic:
			p.magic = rand.Uint32() | 1
		case lcpAuth:
			// A server keeps its protocol: the peer must use it.
		}
	}
}

// reject removes options that the peer does not know. If the peer
// rejects the authentication of a server, the link ends.
func (p *lcp) reject(opts []option) {
	for _, o := range opts {
		switch o.typ {
		case lcpACCM:
			p.sendACCM = false
		case lcpAuth:
			p.l.authFailed("the peer does not authenticate")
		}
	}
}

// up applies the ACCM of the peer and starts the authentication, or
// IPCP if there is none.
func (p *lcp) up() {
	p.l.w.SetACCM(p.peerACCM)
	p.l.lcpUp()
}

// down escapes all control characters again and stops the protocols
// above LCP.
func (p *lcp) down() {
	p.l.w.SetACCM(0xffffffff)
	p.l.lcpDown()
}

// extra answers Echo-Request and drops Echo-Reply, Discard-Request and
// Protocol-Reject.
func (p *lcp) extra(c control) bool {
	switch c.code {
	case codeEchoReq:
		if p.l.lcp.opened() {
			p.l.sendControl(ProtoLCP, control{code: codeEchoReply, id: c.id, data: binary.BigEndian.AppendUint32(nil, p.magic)})
		}
	case codeEchoReply, codeDiscard, codeProtoRej:
	default:
		return false
	}
	return true
}
