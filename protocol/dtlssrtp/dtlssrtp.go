// Package dtlssrtp makes the SRTP keys of a media stream with a DTLS
// handshake on the RTP socket (DTLS-SRTP, RFC 5763 and RFC 5764), as
// WebRTC does. The two sides check the certificate of the other side
// with the fingerprint in the SDP. The DTLS protocol comes from the
// pion/dtls library.
package dtlssrtp

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/pion/dtls/v3/pkg/crypto/selfsign"

	"github.com/D-Modem/pbx/protocol/srtp"
)

// IsDTLS tells if a packet on the RTP socket is DTLS: the first byte is
// 20 to 63 (RFC 7983).
func IsDTLS(pkt []byte) bool { return len(pkt) > 0 && pkt[0] >= 20 && pkt[0] <= 63 }

// The certificate of D-PBX: one self-signed certificate for all calls,
// made at the first call. A new certificate is made when D-PBX starts.
var (
	certOnce sync.Once
	cert     tls.Certificate
	certFP   string
	certErr  error
)

// Certificate returns the certificate of D-PBX and its SHA-256
// fingerprint, as the SDP gives it: "sha-256 AB:CD:...".
func Certificate() (tls.Certificate, string, error) {
	certOnce.Do(func() {
		if cert, certErr = selfsign.GenerateSelfSigned(); certErr == nil {
			certFP = "sha-256 " + fingerprint(cert.Certificate[0])
		}
	})
	return cert, certFP, certErr
}

// fingerprint returns the SHA-256 hash of a DER certificate in
// uppercase hex with colons (RFC 8122 section 5).
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

// ParseFingerprint checks an a=fingerprint value of the far end. Only
// SHA-256 is supported. It returns the hash in the form of
// Certificate.
//
//   - v: for example "sha-256 AB:CD:...".
func ParseFingerprint(v string) (string, error) {
	alg, hash, ok := strings.Cut(strings.TrimSpace(v), " ")
	hash = strings.ToUpper(strings.TrimSpace(hash))
	if !ok || !strings.EqualFold(alg, "sha-256") || len(hash) != 32*3-1 {
		return "", fmt.Errorf("dtlssrtp: unsupported fingerprint %q", v)
	}
	return "sha-256 " + hash, nil
}

// profiles maps a DTLS SRTP profile (RFC 5764 section 4.1.2) to a
// suite of the srtp package.
var profiles = map[dtls.SRTPProtectionProfile]string{
	dtls.SRTP_AES128_CM_HMAC_SHA1_80: srtp.AESCM128SHA1_80,
	dtls.SRTP_AES128_CM_HMAC_SHA1_32: srtp.AESCM128SHA1_32,
}

// Role is the DTLS role of D-PBX, from a=setup (RFC 4145).
type Role int

const (
	Server Role = iota // a=setup:passive: the far end starts the handshake
	Client             // a=setup:active: D-PBX starts the handshake
)

// handshakeTimeout is the time for the handshake. ICE can take some
// seconds before the first DTLS packet arrives.
const handshakeTimeout = 30 * time.Second

// errNotReady tells that the handshake is not complete: no SRTP packet
// can go in or out yet.
var errNotReady = errors.New("dtlssrtp: no keys yet")

// Transport is the DTLS-SRTP part of one media stream. It implements
// rtp.Cipher: until the handshake is complete, it refuses all packets.
// The session gives it the DTLS packets that arrive with Handle, and it
// sends its DTLS packets with the write function.
type Transport struct {
	remoteFP string
	role     Role
	write    func(pkt []byte, to netip.AddrPort) error

	in     chan packet // DTLS packets from the reader of the session
	start  sync.Once
	ctx    context.Context
	cancel context.CancelFunc
	conn   *dtls.Conn
	connMu sync.Mutex
	cipher atomic.Pointer[srtp.Cipher]
	done   chan struct{} // closed when the handshake ends
	err    error         // the result of the handshake; read after done
	// app gets the application data of the DTLS connection, for
	// AppConn: SCTP for WebRTC data channels.
	app chan []byte
}

// packet is one DTLS packet with its source.
type packet struct {
	b    []byte
	from netip.AddrPort
}

// New makes the DTLS-SRTP part of a stream.
//
//   - remoteFP: the fingerprint of the far end, from ParseFingerprint.
//   - role: the DTLS role of D-PBX.
//   - write: sends a packet on the RTP socket.
func New(remoteFP string, role Role, write func(pkt []byte, to netip.AddrPort) error) *Transport {
	ctx, cancel := context.WithCancel(context.Background())
	return &Transport{remoteFP: remoteFP, role: role, write: write, in: make(chan packet, 32),
		ctx: ctx, cancel: cancel, done: make(chan struct{}), app: make(chan []byte, appQueue)}
}

// appQueue is the number of application data packets that wait for
// AppConn. When it is full, a new packet is lost: SCTP sends it again.
const appQueue = 64

// Handle takes one DTLS packet that the RTP socket received. The first
// packet starts the handshake of a server. Only the reader of the
// session calls it.
//
//   - pkt: the packet; Handle copies it.
//   - from: the address that sent it.
func (t *Transport) Handle(pkt []byte, from netip.AddrPort) {
	if t.role == Server {
		t.Start(from)
	}
	select {
	case t.in <- packet{b: append([]byte(nil), pkt...), from: from}:
	default: // the handshake is slow: DTLS sends the packet again
	}
}

// Start starts the handshake with the far end at the address to. A
// client calls it when it knows the address of the far end; a server
// starts at its first packet. Only the first call does something.
func (t *Transport) Start(to netip.AddrPort) {
	t.start.Do(func() { go t.run(to) })
}

// Done returns a channel that is closed when the handshake ends.
func (t *Transport) Done() <-chan struct{} { return t.done }

// Err returns the result of the handshake, after Done is closed.
func (t *Transport) Err() error {
	<-t.done
	return t.err
}

// run does the handshake, makes the SRTP cipher, and then reads the
// DTLS connection until it closes, so that alerts are processed.
func (t *Transport) run(to netip.AddrPort) {
	err := t.handshake(to)
	t.err = err
	close(t.done)
	if err != nil {
		return
	}
	buf := make([]byte, 1<<16)
	for {
		n, err := t.conn.Read(buf)
		if err != nil {
			return
		}
		select {
		case t.app <- append([]byte(nil), buf[:n]...):
		default:
		}
	}
}

// AppConn returns the application data of the DTLS connection as a
// net.Conn, for SCTP (the WebRTC data channels, RFC 8261). A write
// waits for the end of the handshake. Close of the conn does not close
// the transport.
func (t *Transport) AppConn() net.Conn {
	return &appConn{t: t, closed: make(chan struct{})}
}

// appConn is the application data of a transport. It has no deadlines.
type appConn struct {
	t      *Transport
	once   sync.Once
	closed chan struct{}
}

// Read returns the next application data packet.
func (a *appConn) Read(b []byte) (int, error) {
	select {
	case pkt := <-a.t.app:
		return copy(b, pkt), nil
	case <-a.closed:
		return 0, net.ErrClosed
	case <-a.t.ctx.Done():
		return 0, net.ErrClosed
	}
}

// Write sends one application data packet, after the handshake.
func (a *appConn) Write(b []byte) (int, error) {
	select {
	case <-a.t.done:
	case <-a.closed:
		return 0, net.ErrClosed
	}
	if a.t.err != nil {
		return 0, a.t.err
	}
	return a.t.conn.Write(b)
}

// Close stops Read and Write.
func (a *appConn) Close() error {
	a.once.Do(func() { close(a.closed) })
	return nil
}

func (a *appConn) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (a *appConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (a *appConn) SetDeadline(time.Time) error      { return nil }
func (a *appConn) SetReadDeadline(time.Time) error  { return nil }
func (a *appConn) SetWriteDeadline(time.Time) error { return nil }

// handshake does the DTLS handshake and makes the SRTP cipher.
//
//   - to: the address of the far end.
func (t *Transport) handshake(to netip.AddrPort) error {
	crt, _, err := Certificate()
	if err != nil {
		return err
	}
	cfg := &dtls.Config{
		Certificates:           []tls.Certificate{crt},
		SRTPProtectionProfiles: []dtls.SRTPProtectionProfile{dtls.SRTP_AES128_CM_HMAC_SHA1_80, dtls.SRTP_AES128_CM_HMAC_SHA1_32},
		ExtendedMasterSecret:   dtls.RequireExtendedMasterSecret,
		ClientAuth:             dtls.RequireAnyClientCert,
		// The certificates are self-signed: the fingerprint in the SDP
		// is the check (RFC 5763 section 5).
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: t.verify,
	}
	pc := &packetConn{t: t, peer: to, changed: make(chan struct{})}
	var conn *dtls.Conn
	if t.role == Client {
		conn, err = dtls.Client(pc, net.UDPAddrFromAddrPort(to), cfg)
	} else {
		conn, err = dtls.Server(pc, net.UDPAddrFromAddrPort(to), cfg)
	}
	if err != nil {
		return err
	}
	t.connMu.Lock()
	t.conn = conn
	t.connMu.Unlock()
	ctx, cancel := context.WithTimeout(t.ctx, handshakeTimeout)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		conn.Close()
		return err
	}
	profile, ok := conn.SelectedSRTPProtectionProfile()
	suite := profiles[profile]
	if !ok || suite == "" {
		conn.Close()
		return errors.New("dtlssrtp: no common SRTP profile")
	}
	state, _ := conn.ConnectionState()
	// The keys: client key, server key, client salt, server salt
	// (RFC 5764 section 4.2).
	km, err := state.ExportKeyingMaterial("EXTRACTOR-dtls_srtp", nil, 2*srtp.KeyLen)
	if err != nil {
		conn.Close()
		return err
	}
	clientKey := append(append([]byte(nil), km[0:16]...), km[32:46]...)
	serverKey := append(append([]byte(nil), km[16:32]...), km[46:60]...)
	local, remote := serverKey, clientKey
	if t.role == Client {
		local, remote = clientKey, serverKey
	}
	c, err := srtp.New(suite, local, remote)
	if err != nil {
		conn.Close()
		return err
	}
	t.cipher.Store(c)
	return nil
}

// verify checks the certificate of the far end against the fingerprint
// of its SDP.
func (t *Transport) verify(raw [][]byte, _ [][]*x509.Certificate) error {
	if len(raw) == 0 || "sha-256 "+fingerprint(raw[0]) != t.remoteFP {
		return errors.New("dtlssrtp: the certificate does not agree with the fingerprint")
	}
	return nil
}

// Encrypt encrypts an RTP packet after the handshake (rtp.Cipher).
func (t *Transport) Encrypt(dst, pkt []byte) ([]byte, error) {
	if c := t.cipher.Load(); c != nil {
		return c.Encrypt(dst, pkt)
	}
	return nil, errNotReady
}

// Decrypt decrypts an SRTP packet after the handshake (rtp.Cipher).
func (t *Transport) Decrypt(dst, pkt []byte) ([]byte, error) {
	if c := t.cipher.Load(); c != nil {
		return c.Decrypt(dst, pkt)
	}
	return nil, errNotReady
}

// EncryptRTCP encrypts an RTCP packet after the handshake
// (rtp.RTCPCipher).
func (t *Transport) EncryptRTCP(dst, pkt []byte) ([]byte, error) {
	if c := t.cipher.Load(); c != nil {
		return c.EncryptRTCP(dst, pkt)
	}
	return nil, errNotReady
}

// DecryptRTCP decrypts an SRTCP packet after the handshake
// (rtp.RTCPCipher).
func (t *Transport) DecryptRTCP(dst, pkt []byte) ([]byte, error) {
	if c := t.cipher.Load(); c != nil {
		return c.DecryptRTCP(dst, pkt)
	}
	return nil, errNotReady
}

// Close stops the handshake and closes the DTLS connection.
func (t *Transport) Close() error {
	t.cancel()
	t.connMu.Lock()
	defer t.connMu.Unlock()
	if t.conn != nil {
		return t.conn.Close()
	}
	return nil
}

// packetConn is the net.PacketConn of the DTLS connection. It reads the
// packets that Handle gives, and writes with the write function of the
// transport, to the address of the last DTLS packet from the far end.
type packetConn struct {
	t        *Transport
	mu       sync.Mutex
	peer     netip.AddrPort
	deadline time.Time
	changed  chan struct{} // closed when the deadline changes
}

// ReadFrom returns the next DTLS packet. A change of the deadline
// applies also to a ReadFrom that waits.
func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		p.mu.Lock()
		dl, changed := p.deadline, p.changed
		p.mu.Unlock()
		var timeout <-chan time.Time
		if !dl.IsZero() {
			tm := time.NewTimer(time.Until(dl))
			defer tm.Stop()
			timeout = tm.C
		}
		select {
		case pkt := <-p.t.in:
			p.mu.Lock()
			p.peer = pkt.from // the far end can move, for example after ICE
			p.mu.Unlock()
			return copy(b, pkt.b), net.UDPAddrFromAddrPort(pkt.from), nil
		case <-timeout:
			return 0, nil, timeoutError{}
		case <-changed:
		case <-p.t.ctx.Done():
			return 0, nil, net.ErrClosed
		}
	}
}

// WriteTo sends a DTLS packet to the far end.
func (p *packetConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	p.mu.Lock()
	to := p.peer
	p.mu.Unlock()
	if err := p.t.write(b, to); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close does nothing: the RTP session owns the socket.
func (p *packetConn) Close() error { return nil }

// LocalAddr returns no address.
func (p *packetConn) LocalAddr() net.Addr { return &net.UDPAddr{} }

// SetDeadline sets the read deadline.
func (p *packetConn) SetDeadline(t time.Time) error { return p.SetReadDeadline(t) }

// SetReadDeadline sets the time at which ReadFrom stops.
func (p *packetConn) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	p.deadline = t
	close(p.changed)
	p.changed = make(chan struct{})
	p.mu.Unlock()
	return nil
}

// SetWriteDeadline does nothing: a write does not block.
func (p *packetConn) SetWriteDeadline(time.Time) error { return nil }

// timeoutError is the net.Error of a read deadline.
type timeoutError struct{}

func (timeoutError) Error() string   { return "dtlssrtp: read timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }
