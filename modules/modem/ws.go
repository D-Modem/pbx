package modem

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// wsConn is the data side over a WebSocket, as many videotex servers
// of today have it. Each write is one message. A message from the
// server can be text or binary: its payload goes to the caller as it
// is. The messages to the server have the type of the last message of
// the server; before the first, text when the characters are 7-bit and
// binary when not.
type wsConn struct {
	conn net.Conn
	r    io.Reader // the buffered reader of the handshake, then conn

	rmu  sync.Mutex
	rest []byte // the part of the last message that Read did not return

	mu sync.Mutex // the lock of the writes and of op
	op ws.OpCode  // the type of the next message to the server
}

// dialWS opens a WebSocket to a ws:// or wss:// address.
//
//   - text: true sends text messages until the server sends a message.
func dialWS(ctx context.Context, url string, text bool) (*wsConn, error) {
	conn, br, _, err := ws.Dial(ctx, url)
	if err != nil {
		return nil, err
	}
	c := &wsConn{conn: conn, r: conn, op: ws.OpBinary}
	if br != nil {
		c.r = br // the server sent data after the handshake
	}
	if text {
		c.op = ws.OpText
	}
	return c, nil
}

// Read returns the data of the messages of the server.
func (c *wsConn) Read(b []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	for len(c.rest) == 0 {
		// ReadServerData answers pings and stops at a close message.
		data, op, err := wsutil.ReadServerData(struct {
			io.Reader
			io.Writer
		}{c.r, c.lockedWriter()})
		if err != nil {
			return 0, err
		}
		c.mu.Lock()
		c.op = op
		c.mu.Unlock()
		c.rest = data
	}
	n := copy(b, c.rest)
	c.rest = c.rest[n:]
	return n, nil
}

// Write sends b as one message.
func (c *wsConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := wsutil.WriteClientMessage(c.conn, c.op, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

// Close closes the connection.
func (c *wsConn) Close() error { return c.conn.Close() }

// lockedWriter writes the control answers of Read (pong, close) under
// the lock of Write, so that they do not mix with a message.
func (c *wsConn) lockedWriter() io.Writer {
	return writerFunc(func(p []byte) (int, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.conn.Write(p)
	})
}

// writerFunc is a function as an io.Writer.
type writerFunc func(p []byte) (int, error)

// Write calls the function.
func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
