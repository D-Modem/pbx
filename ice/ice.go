// Package ice is an ICE-lite agent (RFC 8445 section 2.5). It answers
// the STUN connectivity checks of the far end on the RTP socket and
// tells the session which address the far end nominated. A lite agent
// has only host candidates and never sends checks, so the far end must
// be a full agent. The STUN messages come from the pion/stun library.
package ice

import (
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"

	"github.com/pion/stun/v3"
)

// iceChars are the characters of ice-ufrag and ice-pwd (RFC 8839
// section 5.4).
const iceChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// Credentials are the ice-ufrag and ice-pwd of one side.
type Credentials struct {
	Ufrag string
	Pwd   string
}

// NewCredentials returns random credentials: a ufrag of 8 characters
// and a password of 24 characters (RFC 8445 needs at least 4 and 22).
func NewCredentials() Credentials {
	return Credentials{Ufrag: randomString(8), Pwd: randomString(24)}
}

// randomString returns n random ice-chars.
func randomString(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = iceChars[int(b[i])%len(iceChars)] // 256 is a multiple of 64: no bias
	}
	return string(b)
}

// Valid tells if the credentials of the far end can be used: a ufrag of
// 4 to 256 characters and a password of 22 to 256 characters.
func (c Credentials) Valid() bool {
	return len(c.Ufrag) >= 4 && len(c.Ufrag) <= 256 && len(c.Pwd) >= 22 && len(c.Pwd) <= 256
}

// Agent is the ICE-lite agent of one media stream. Its methods can run
// in many goroutines at the same time.
type Agent struct {
	mu     sync.Mutex
	local  Credentials
	remote Credentials
	msg    stun.Message // the request; only the reader goroutine of the session uses it
	res    stun.Message // the response
}

// New makes an agent.
//
//   - local: the credentials that D-PBX sent in its SDP.
//   - remote: the credentials of the far end.
func New(local, remote Credentials) *Agent { return &Agent{local: local, remote: remote} }

// Restart changes the credentials after an ICE restart (a new ice-ufrag
// in a re-INVITE).
//
//   - local: the new credentials of D-PBX.
//   - remote: the new credentials of the far end.
func (a *Agent) Restart(local, remote Credentials) {
	a.mu.Lock()
	a.local, a.remote = local, remote
	a.mu.Unlock()
}

// Remote returns the credentials of the far end.
func (a *Agent) Remote() Credentials {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.remote
}

// errRefused tells that a STUN packet is not a valid check for this
// stream.
var errRefused = errors.New("ice: not a valid connectivity check")

// Handle answers one connectivity check. The reader of the session
// calls it for each STUN packet; only one goroutine can call it.
//
//   - pkt: the STUN packet.
//   - from: the address that sent it.
//
// It returns the response to send to from, and true if the check
// nominates the address (USE-CANDIDATE): then the session sends its
// media to from. A packet that is not a valid check gets no response.
func (a *Agent) Handle(pkt []byte, from netip.AddrPort) ([]byte, bool, error) {
	a.mu.Lock()
	local, remote := a.local, a.remote
	a.mu.Unlock()

	m := &a.msg
	m.Raw = append(m.Raw[:0], pkt...)
	if err := m.Decode(); err != nil {
		return nil, false, err
	}
	if m.Type != stun.BindingRequest {
		return nil, false, errRefused
	}
	// USERNAME is "local:remote" from the view of D-PBX (RFC 8445
	// section 7.2.2).
	var user stun.Username
	if err := user.GetFrom(m); err != nil {
		return nil, false, errRefused
	}
	l, r, ok := strings.Cut(user.String(), ":")
	if !ok || l != local.Ufrag || (remote.Ufrag != "" && r != remote.Ufrag) {
		return nil, false, errRefused
	}
	if err := stun.NewShortTermIntegrity(local.Pwd).Check(m); err != nil {
		return nil, false, errRefused
	}
	if m.Contains(stun.AttrFingerprint) {
		if err := stun.Fingerprint.Check(m); err != nil {
			return nil, false, errRefused
		}
	}
	addr := from.Addr().Unmap()
	res := &a.res
	err := res.Build(
		stun.NewTransactionIDSetter(m.TransactionID),
		stun.BindingSuccess,
		&stun.XORMappedAddress{IP: net.IP(addr.AsSlice()), Port: int(from.Port())},
		stun.NewShortTermIntegrity(local.Pwd),
		stun.Fingerprint,
	)
	if err != nil {
		return nil, false, err
	}
	return res.Raw, m.Contains(stun.AttrUseCandidate), nil
}
