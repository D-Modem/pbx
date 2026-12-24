// Package srtp encrypts and decrypts RTP packets (SRTP, RFC 3711) with
// keys from SDP security descriptions (SDES, RFC 4568). The ciphers
// come from the pion/srtp library.
package srtp

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"

	pion "github.com/pion/srtp/v3"
)

// The crypto suites that D-PBX offers and answers, in order of
// preference (RFC 4568 section 6.2).
const (
	AESCM128SHA1_80 = "AES_CM_128_HMAC_SHA1_80"
	AESCM128SHA1_32 = "AES_CM_128_HMAC_SHA1_32"
)

// Suites are the supported suites in order of preference.
var Suites = []string{AESCM128SHA1_80, AESCM128SHA1_32}

// profiles maps a suite to its pion profile.
var profiles = map[string]pion.ProtectionProfile{
	AESCM128SHA1_80: pion.ProtectionProfileAes128CmHmacSha1_80,
	AESCM128SHA1_32: pion.ProtectionProfileAes128CmHmacSha1_32,
}

// KeyLen is the length of the master key and salt of the suites: a
// 16-byte AES key and a 14-byte salt.
const KeyLen = 30

// replayWindow is the number of packets in the replay window.
const replayWindow = 64

// Supported tells if D-PBX has a suite.
func Supported(suite string) bool { _, ok := profiles[suite]; return ok }

// NewKey returns a random master key and salt.
func NewKey() []byte {
	k := make([]byte, KeyLen)
	rand.Read(k)
	return k
}

// Cipher encrypts the packets that D-PBX sends and decrypts the
// packets that it receives, for one RTP session. It implements
// rtp.Cipher. Encrypt and Decrypt can run in two goroutines at the same
// time; each one is for one goroutine only.
type Cipher struct {
	tx, rx *pion.Context
	txMu   sync.Mutex
	rxMu   sync.Mutex
}

// New makes the cipher of a session.
//
//   - suite: the crypto suite of the answer.
//   - local: the key and salt that D-PBX sent in its SDP; it encrypts.
//   - remote: the key and salt of the other side; it decrypts.
func New(suite string, local, remote []byte) (*Cipher, error) {
	p, ok := profiles[suite]
	if !ok {
		return nil, fmt.Errorf("srtp: unknown suite %q", suite)
	}
	if len(local) != KeyLen || len(remote) != KeyLen {
		return nil, errors.New("srtp: a key and salt has a bad length")
	}
	tx, err := pion.CreateContext(local[:16], local[16:], p)
	if err != nil {
		return nil, err
	}
	// The replay window of 64 packets is the size that RFC 3711
	// section 3.3.2 gives as the minimum.
	rx, err := pion.CreateContext(remote[:16], remote[16:], p, pion.SRTPReplayProtection(replayWindow))
	if err != nil {
		return nil, err
	}
	return &Cipher{tx: tx, rx: rx}, nil
}

// Encrypt appends the SRTP packet of an RTP packet to dst.
func (c *Cipher) Encrypt(dst, pkt []byte) ([]byte, error) {
	c.txMu.Lock()
	defer c.txMu.Unlock()
	return c.tx.EncryptRTP(dst, pkt, nil)
}

// Decrypt appends the RTP packet of an SRTP packet to dst. It fails
// for a packet with a bad authentication tag or a replay.
func (c *Cipher) Decrypt(dst, pkt []byte) ([]byte, error) {
	c.rxMu.Lock()
	defer c.rxMu.Unlock()
	return c.rx.DecryptRTP(dst, pkt, nil)
}

// EncryptRTCP appends the SRTCP packet of an RTCP packet to dst.
func (c *Cipher) EncryptRTCP(dst, pkt []byte) ([]byte, error) {
	c.txMu.Lock()
	defer c.txMu.Unlock()
	return c.tx.EncryptRTCP(dst, pkt, nil)
}

// DecryptRTCP appends the RTCP packet of an SRTCP packet to dst. It
// fails for a packet with a bad authentication tag or a replay.
func (c *Cipher) DecryptRTCP(dst, pkt []byte) ([]byte, error) {
	c.rxMu.Lock()
	defer c.rxMu.Unlock()
	return c.rx.DecryptRTCP(dst, pkt, nil)
}
