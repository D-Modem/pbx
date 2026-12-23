package ice

import (
	"net/netip"
	"testing"

	"github.com/pion/stun/v3"
)

// check builds a connectivity check from the far end, as a full agent
// sends it to D-PBX.
//
//   - to: the credentials of D-PBX.
//   - from: the credentials of the far end.
//   - nominate: add USE-CANDIDATE.
func check(t testing.TB, to, from Credentials, nominate bool) []byte {
	t.Helper()
	setters := []stun.Setter{stun.TransactionID, stun.BindingRequest,
		stun.NewUsername(to.Ufrag + ":" + from.Ufrag)}
	if nominate {
		setters = append(setters, stun.RawAttribute{Type: stun.AttrUseCandidate})
	}
	setters = append(setters, stun.NewShortTermIntegrity(to.Pwd), stun.Fingerprint)
	m, err := stun.Build(setters...)
	if err != nil {
		t.Fatal(err)
	}
	return m.Raw
}

func TestCredentials(t *testing.T) {
	c := NewCredentials()
	if !c.Valid() || len(c.Ufrag) != 8 || len(c.Pwd) != 24 {
		t.Fatalf("credentials %+v", c)
	}
	if c == NewCredentials() {
		t.Error("two credentials are the same")
	}
	if (Credentials{Ufrag: "abc", Pwd: c.Pwd}).Valid() || (Credentials{Ufrag: "abcd", Pwd: "short"}).Valid() {
		t.Error("short credentials are valid")
	}
}

func TestHandle(t *testing.T) {
	local, remote := NewCredentials(), NewCredentials()
	a := New(local, remote)
	from := netip.MustParseAddrPort("192.0.2.7:40000")

	res, nominate, err := a.Handle(check(t, local, remote, false), from)
	if err != nil || nominate {
		t.Fatalf("check: %v %v", nominate, err)
	}
	m := &stun.Message{Raw: append([]byte(nil), res...)}
	if err := m.Decode(); err != nil {
		t.Fatal(err)
	}
	if m.Type != stun.BindingSuccess {
		t.Fatalf("type %v", m.Type)
	}
	if err := stun.NewShortTermIntegrity(local.Pwd).Check(m); err != nil {
		t.Errorf("integrity: %v", err)
	}
	if err := stun.Fingerprint.Check(m); err != nil {
		t.Errorf("fingerprint: %v", err)
	}
	var xa stun.XORMappedAddress
	if err := xa.GetFrom(m); err != nil || xa.String() != from.String() {
		t.Errorf("mapped address %v %v, want %v", xa, err, from)
	}
	if _, nominate, err := a.Handle(check(t, local, remote, true), from); err != nil || !nominate {
		t.Errorf("USE-CANDIDATE: %v %v", nominate, err)
	}

	other := NewCredentials()
	for name, pkt := range map[string][]byte{
		"wrong ufrag":    check(t, Credentials{Ufrag: other.Ufrag, Pwd: local.Pwd}, remote, true),
		"wrong password": check(t, Credentials{Ufrag: local.Ufrag, Pwd: other.Pwd}, remote, true),
		"wrong remote":   check(t, local, other, true),
		"response":       res,
		"not STUN":       []byte("hello, this is not a STUN message"),
	} {
		if _, _, err := a.Handle(pkt, from); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// After a restart, only the new credentials work.
	l2, r2 := NewCredentials(), NewCredentials()
	a.Restart(l2, r2)
	if _, _, err := a.Handle(check(t, local, remote, false), from); err == nil {
		t.Error("old credentials accepted after a restart")
	}
	if _, _, err := a.Handle(check(t, l2, r2, false), from); err != nil {
		t.Errorf("new credentials: %v", err)
	}
}

// BenchmarkHandle measures one connectivity check. A full agent sends
// one check about every 50 ms before the nomination, then one every
// few seconds (consent freshness, RFC 7675).
func BenchmarkHandle(b *testing.B) {
	local, remote := NewCredentials(), NewCredentials()
	a := New(local, remote)
	pkt := check(b, local, remote, true)
	from := netip.MustParseAddrPort("192.0.2.7:40000")
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := a.Handle(pkt, from); err != nil {
			b.Fatal(err)
		}
	}
}
