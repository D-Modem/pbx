package provision

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// The TFTP opcodes (RFC 1350, RFC 2347).
const (
	tftpRRQ   = 1
	tftpWRQ   = 2
	tftpDATA  = 3
	tftpACK   = 4
	tftpERROR = 5
	tftpOACK  = 6
)

// The TFTP error codes that the server sends.
const (
	tftpErrNotFound = 1 // file not found
	tftpErrAccess   = 2 // access violation: the server is read-only
	tftpErrOption   = 8 // option negotiation failed (RFC 2347)
)

// TFTP is a read-only TFTP server (RFC 1350) with the options blksize
// (RFC 2348), timeout and tsize (RFC 2349). It serves the files of a
// Server, for devices that can use only TFTP (for example Cisco IOS
// autoinstall).
type TFTP struct {
	srv     *Server
	conn    net.PacketConn
	timeout time.Duration // the retransmission time
	retries int           // the retransmissions of one packet before the transfer stops
}

// NewTFTP returns a TFTP server on an open socket.
//
//   - srv: the server that finds and renders the files.
//   - conn: the UDP socket of port 69.
func NewTFTP(srv *Server, conn net.PacketConn) *TFTP {
	return &TFTP{srv: srv, conn: conn, timeout: time.Second, retries: 5}
}

// Serve answers read requests until ctx ends or the socket closes. Each
// transfer runs in its own goroutine on its own socket, as RFC 1350
// requires (a new transfer ID).
func (t *TFTP) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { t.conn.Close() })
	defer stop()
	buf := make([]byte, 1500)
	for {
		n, addr, err := t.conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		ua, ok := addr.(*net.UDPAddr)
		if !ok || n < 2 {
			continue
		}
		pkt := bytes.Clone(buf[:n])
		go t.transfer(ctx, ua.AddrPort(), pkt)
	}
}

// transfer answers one request packet from a client.
func (t *TFTP) transfer(ctx context.Context, client netip.AddrPort, pkt []byte) {
	// The transfer socket: same local address as the server, a new port.
	local := t.conn.LocalAddr().(*net.UDPAddr)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: local.IP, Zone: local.Zone})
	if err != nil {
		return
	}
	defer conn.Close()
	dst := net.UDPAddrFromAddrPort(client)

	op := binary.BigEndian.Uint16(pkt)
	if op == tftpWRQ {
		sendError(conn, dst, tftpErrAccess, "read-only server")
		return
	}
	if op != tftpRRQ {
		return
	}
	file, mode, opts, ok := parseRRQ(pkt[2:])
	if !ok || (mode != "octet" && mode != "netascii") {
		sendError(conn, dst, tftpErrOption, "bad request")
		return
	}
	f, err := t.srv.Fetch(ctx, Request{Transport: "tftp", File: strings.TrimPrefix(file, "/"), Remote: client.Addr()})
	if err != nil {
		sendError(conn, dst, tftpErrNotFound, "file not found")
		return
	}
	body := f.Body
	if mode == "netascii" {
		body = toNetascii(body)
	}

	blksize, timeout := 512, t.timeout
	oack := negotiate(opts, len(body), &blksize, &timeout)
	s := &tftpSession{conn: conn, dst: dst, timeout: timeout, retries: t.retries}
	if len(oack) > 0 {
		// Block 0 is the acknowledgement of the OACK.
		if !s.send(append([]byte{0, tftpOACK}, oack...), 0) {
			return
		}
	}
	// The last block is shorter than blksize; it can be empty.
	for block := 1; ; block++ {
		start := (block - 1) * blksize
		end := min(start+blksize, len(body))
		data := make([]byte, 4, 4+end-start)
		binary.BigEndian.PutUint16(data, tftpDATA)
		binary.BigEndian.PutUint16(data[2:], uint16(block)) // the block number wraps after 65535
		data = append(data, body[start:end]...)
		if !s.send(data, uint16(block)) || end-start < blksize {
			return
		}
	}
}

// tftpSession is one transfer: it sends a packet and waits for its ACK.
type tftpSession struct {
	conn    *net.UDPConn
	dst     *net.UDPAddr
	timeout time.Duration
	retries int
	buf     [516]byte
}

// send sends a packet and waits for the ACK of a block number. It sends
// the packet again after each timeout. It returns false if no ACK came
// or the client sent an error.
func (s *tftpSession) send(pkt []byte, block uint16) bool {
	for try := 0; try <= s.retries; try++ {
		if _, err := s.conn.WriteToUDP(pkt, s.dst); err != nil {
			return false
		}
		deadline := time.Now().Add(s.timeout)
		for {
			_ = s.conn.SetReadDeadline(deadline)
			n, from, err := s.conn.ReadFromUDP(s.buf[:])
			if err != nil {
				break // timeout: send again
			}
			if from.Port != s.dst.Port || !from.IP.Equal(s.dst.IP) {
				// A packet from another transfer ID (RFC 1350 section 4).
				sendError(s.conn, from, 5, "unknown transfer ID")
				continue
			}
			if n < 4 {
				continue
			}
			switch binary.BigEndian.Uint16(s.buf[:]) {
			case tftpACK:
				if binary.BigEndian.Uint16(s.buf[2:]) == block {
					return true
				}
				// An old ACK: ignore it, so that a duplicate ACK does not
				// send the next block two times (the Sorcerer's
				// Apprentice problem).
			case tftpERROR:
				return false
			}
		}
	}
	return false
}

// parseRRQ reads the fields of a read request after the opcode: the
// file name, the mode, and the options as name and value pairs.
func parseRRQ(b []byte) (file, mode string, opts map[string]string, ok bool) {
	parts := strings.Split(string(b), "\x00")
	if len(parts) < 3 || parts[len(parts)-1] != "" {
		return "", "", nil, false
	}
	parts = parts[:len(parts)-1]
	file, mode = parts[0], strings.ToLower(parts[1])
	opts = make(map[string]string)
	for i := 2; i+1 < len(parts); i += 2 {
		opts[strings.ToLower(parts[i])] = parts[i+1]
	}
	return file, mode, opts, file != ""
}

// negotiate applies the options that the server supports and returns
// the body of the OACK; nil if the client sent no supported option.
//
//   - opts: the options of the request.
//   - size: the file size, for tsize.
//   - blksize, timeout: set to the accepted values.
func negotiate(opts map[string]string, size int, blksize *int, timeout *time.Duration) []byte {
	var out []byte
	add := func(k, v string) { out = append(append(append(append(out, k...), 0), v...), 0) }
	if v, err := strconv.Atoi(opts["blksize"]); err == nil && v >= 8 {
		// 1428 bytes of data fit in one Ethernet frame with the
		// headers: never more, so that no IP fragment is needed.
		*blksize = min(v, 1428)
		add("blksize", strconv.Itoa(*blksize))
	}
	if v, err := strconv.Atoi(opts["timeout"]); err == nil && v >= 1 && v <= 255 {
		*timeout = time.Duration(v) * time.Second
		add("timeout", strconv.Itoa(v))
	}
	if _, ok := opts["tsize"]; ok {
		add("tsize", strconv.Itoa(size))
	}
	return out
}

// sendError sends a TFTP ERROR packet. Errors of the send are ignored:
// an ERROR packet is not acknowledged or sent again.
func sendError(conn *net.UDPConn, dst *net.UDPAddr, code uint16, msg string) {
	pkt := make([]byte, 4, 5+len(msg))
	binary.BigEndian.PutUint16(pkt, tftpERROR)
	binary.BigEndian.PutUint16(pkt[2:], code)
	pkt = append(append(pkt, msg...), 0)
	_, _ = conn.WriteToUDP(pkt, dst)
}

// toNetascii changes each LF that has no CR before it to CR LF, and each
// lone CR to CR NUL (RFC 764).
func toNetascii(b []byte) []byte {
	var out bytes.Buffer
	for i, c := range b {
		switch {
		case c == '\n' && (i == 0 || b[i-1] != '\r'):
			out.WriteString("\r\n")
		case c == '\r' && (i+1 == len(b) || b[i+1] != '\n'):
			out.WriteString("\r\x00")
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}
