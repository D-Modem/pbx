package rtp

import (
	"context"
	"errors"
	"net"
	"sync"

	"github.com/D-Modem/pbx/media"
)

// RTCPCipher is a Cipher that also encrypts and decrypts RTCP (SRTCP,
// RFC 3711 section 3.4). A bundled video stream needs it, because its
// RTCP feedback goes on the socket of the audio.
type RTCPCipher interface {
	Cipher
	// EncryptRTCP appends the SRTCP packet of the RTCP packet pkt to dst.
	EncryptRTCP(dst, pkt []byte) ([]byte, error)
	// DecryptRTCP appends the plain packet of the SRTCP packet pkt to
	// dst. It fails if the packet is not authentic.
	DecryptRTCP(dst, pkt []byte) ([]byte, error)
}

// bundleQueue is the most packets that wait for the reader of a
// bundled stream. With more, new packets are dropped.
const bundleQueue = 256

// errNoRTCPCipher tells that the cipher of the session cannot do SRTCP.
var errNoRTCPCipher = errors.New("rtp: the cipher has no SRTCP")

// Bundle is a video stream on the socket of the audio of a session
// (BUNDLE, RFC 9143). The reader of the audio (ReadFrame) gives it the
// RTP packets with its payload types and all RTCP packets, decrypted.
// It sends on the socket of the audio, encrypted with the cipher of
// the session. It implements media.PacketEndpoint.
//
// The video gets packets only while a reader of the audio runs.
type Bundle struct {
	s    *Session
	pts  [128]bool // the payload types of the video
	q    chan []byte
	done chan struct{} // closed when the session closes

	mu   sync.Mutex // for the writes, which can come from many goroutines
	wbuf []byte
}

// Bundle makes the video stream of the session. Call it once, before
// the reads start.
//
//   - pts: the payload types of the video codecs.
func (s *Session) Bundle(pts []uint8) *Bundle {
	b := &Bundle{s: s, q: make(chan []byte, bundleQueue), done: make(chan struct{})}
	for _, pt := range pts {
		b.pts[pt&0x7f] = true
	}
	s.bundle.Store(b)
	return b
}

// isRTCP tells if a packet on a muxed socket is RTCP (RFC 5761): its
// packet type is 192 to 223.
func isRTCP(pkt []byte) bool {
	return len(pkt) >= 8 && pkt[0]>>6 == 2 && pkt[1] >= 192 && pkt[1] <= 223
}

// take keeps a packet of the bundled stream: RTCP, or RTP with a video
// payload type. It decrypts the packet if the session has a cipher. It
// returns false for a packet of the audio. The reader of the session
// calls it, with s.readMu held.
func (b *Bundle) take(pkt []byte) bool {
	rtcp := isRTCP(pkt)
	if !rtcp && (len(pkt) < 12 || !b.pts[pkt[1]&0x7f]) {
		return false
	}
	if c := b.s.cipher.Load(); c != nil {
		var err error
		if rtcp {
			rc, ok := (*c).(RTCPCipher)
			if !ok {
				return true
			}
			pkt, err = rc.DecryptRTCP(b.s.dbuf[:0], pkt)
		} else {
			pkt, err = (*c).Decrypt(b.s.dbuf[:0], pkt)
		}
		if err != nil {
			return true // not authentic: dropped
		}
	}
	select {
	case b.q <- append([]byte(nil), pkt...):
	default: // the reader is slow: drop
	}
	return true
}

// ReadDatagram returns the next video or RTCP packet, decrypted.
func (b *Bundle) ReadDatagram(ctx context.Context, buf []byte) (int, error) {
	select {
	case p := <-b.q:
		return copy(buf, p), nil
	case <-b.done:
		return 0, media.ErrClosed
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// WriteDatagram encrypts a video RTP or RTCP packet and sends it on the
// socket of the audio. It drops the packet before the session has an
// address or a key.
func (b *Bundle) WriteDatagram(_ context.Context, pkt []byte) error {
	remote := *b.s.remote.Load()
	if !remote.IsValid() {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := pkt
	if c := b.s.cipher.Load(); c != nil {
		var err error
		if isRTCP(pkt) {
			rc, ok := (*c).(RTCPCipher)
			if !ok {
				return errNoRTCPCipher
			}
			b.wbuf, err = rc.EncryptRTCP(b.wbuf[:0], pkt)
		} else {
			b.wbuf, err = (*c).Encrypt(b.wbuf[:0], pkt)
		}
		if err != nil {
			return nil // for example before the DTLS handshake
		}
		out = b.wbuf
	}
	_, err := b.s.conn.WriteToUDPAddrPort(out, remote)
	if errors.Is(err, net.ErrClosed) {
		return media.ErrClosed
	}
	return err
}

// close ends the readers of the stream. Session.Close calls it.
func (b *Bundle) close() {
	select {
	case <-b.done:
	default:
		close(b.done)
	}
}
