package cluster

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
)

// The wire format of a link. A link is one TCP connection that sends
// in one direction: the node that dials sends, the node that accepts
// receives.
//
//	accepter -> dialer: a nonce of 32 random bytes
//	dialer -> accepter: frames, until the link closes
//	frame:  length (4 bytes, big endian) | payload | tag (32 bytes)
//	tag:    HMAC-SHA256(key, nonce | sequence (8 bytes, big endian) | payload)
//
// The sequence starts at 0 and increases by 1 for each frame. The
// nonce and the sequence make each tag different, so a frame cannot
// be sent again on this link or on a different link.
const (
	nonceSize = 32
	tagSize   = sha256.Size
	maxFrame  = 4 << 20 // the largest payload
)

// errTag is the error of a frame with a bad tag: the sender does not
// have the key, or the frame changed on the way.
var errTag = errors.New("cluster: bad frame tag")

// newNonce returns a random nonce for a new link.
func newNonce() ([nonceSize]byte, error) {
	var n [nonceSize]byte
	_, err := rand.Read(n[:])
	return n, err
}

// framer computes the tags of the frames of one link.
type framer struct {
	mac   hash.Hash
	nonce [nonceSize]byte
	seq   uint64
}

// newFramer makes the framer of a link.
//
//   - key: the shared key of the cluster.
//   - nonce: the nonce that the accepter sent.
func newFramer(key []byte, nonce [nonceSize]byte) framer {
	return framer{mac: hmac.New(sha256.New, key), nonce: nonce}
}

// tag returns the tag of the next frame and increases the sequence.
func (f *framer) tag(payload []byte, out []byte) []byte {
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], f.seq)
	f.seq++
	f.mac.Reset()
	f.mac.Write(f.nonce[:])
	f.mac.Write(seq[:])
	f.mac.Write(payload)
	return f.mac.Sum(out)
}

// frameWriter writes the frames of a link.
type frameWriter struct {
	w *bufio.Writer
	f framer
}

// write writes one frame and flushes it.
func (fw *frameWriter) write(payload []byte) error {
	if len(payload) > maxFrame {
		return fmt.Errorf("cluster: frame of %d bytes is too large", len(payload))
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(payload)))
	fw.w.Write(head[:])
	fw.w.Write(payload)
	var buf [tagSize]byte
	fw.w.Write(fw.f.tag(payload, buf[:0]))
	return fw.w.Flush()
}

// frameReader reads and checks the frames of a link.
type frameReader struct {
	r   *bufio.Reader
	f   framer
	buf []byte
}

// read returns the payload of the next frame. The payload is valid
// until the next read.
func (fr *frameReader) read() ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(fr.r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > maxFrame {
		return nil, fmt.Errorf("cluster: frame of %d bytes is too large", n)
	}
	if cap(fr.buf) < int(n)+tagSize {
		fr.buf = make([]byte, int(n)+tagSize)
	}
	b := fr.buf[:int(n)+tagSize]
	if _, err := io.ReadFull(fr.r, b); err != nil {
		return nil, err
	}
	payload, got := b[:n], b[n:]
	var want [tagSize]byte
	if !hmac.Equal(got, fr.f.tag(payload, want[:0])) {
		return nil, errTag
	}
	return payload, nil
}
