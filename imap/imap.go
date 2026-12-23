// Package imap is a small IMAP4rev1 client (RFC 3501): it logs in, finds
// the unseen messages of a mailbox, fetches them and marks them seen.
// Email to fax uses it to read a mailbox.
package imap

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Config is the server and the mailbox.
type Config struct {
	// Addr is the server, host:port, normally port 993 (TLS).
	Addr string `json:"addr"`
	// Plain connects with no TLS. Use it only for a server on the same
	// machine: the password goes in clear.
	Plain    bool   `json:"plain,omitempty"`
	User     string `json:"user"`
	Password string `json:"password"`
	// Mailbox is the folder to read; default "INBOX".
	Mailbox string `json:"mailbox,omitempty"`
}

// maxMessage is the largest message that Fetch reads.
const maxMessage = 32 << 20

// ErrTooLarge tells that a message is larger than Fetch reads.
var ErrTooLarge = errors.New("imap: the message is too large")

// Client is one connection, logged in, with the mailbox selected. It is
// not safe for concurrent use.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
	tag  int
}

// Dial connects, logs in and selects the mailbox.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("imap: addr: %w", err)
	}
	d := net.Dialer{Timeout: 30 * time.Second}
	var conn net.Conn
	if cfg.Plain {
		conn, err = d.DialContext(ctx, "tcp", cfg.Addr)
	} else {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: host}}).DialContext(ctx, "tcp", cfg.Addr)
	}
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c := &Client{conn: conn, r: bufio.NewReader(conn)}
	if line, err := c.line(); err != nil || !strings.HasPrefix(line, "* OK") {
		conn.Close()
		return nil, fmt.Errorf("imap: greeting %q: %v", line, err)
	}
	mailbox := cfg.Mailbox
	if mailbox == "" {
		mailbox = "INBOX"
	}
	if _, err := c.cmd("LOGIN", quote(cfg.User)+" "+quote(cfg.Password)); err != nil {
		conn.Close()
		return nil, err
	}
	if _, err := c.cmd("SELECT", quote(mailbox)); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

// Close logs out and closes the connection.
func (c *Client) Close() error {
	c.cmd("LOGOUT", "")
	return c.conn.Close()
}

// Unseen returns the UIDs of the messages with no \Seen flag.
func (c *Client) Unseen() ([]uint32, error) {
	lines, err := c.cmd("UID SEARCH", "UNSEEN")
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, l := range lines {
		rest, ok := strings.CutPrefix(l.text, "* SEARCH")
		if !ok {
			continue
		}
		for f := range strings.FieldsSeq(rest) {
			if n, err := strconv.ParseUint(f, 10, 32); err == nil {
				uids = append(uids, uint32(n))
			}
		}
	}
	return uids, nil
}

// Fetch returns the whole message (RFC 5322) of a UID. It does not set
// the \Seen flag.
func (c *Client) Fetch(uid uint32) ([]byte, error) {
	lines, err := c.cmd("UID FETCH", fmt.Sprintf("%d BODY.PEEK[]", uid))
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if l.literal != nil {
			return l.literal, nil
		}
	}
	return nil, fmt.Errorf("imap: no message %d", uid)
}

// MarkSeen sets the \Seen flag of a UID.
func (c *Client) MarkSeen(uid uint32) error {
	_, err := c.cmd("UID STORE", fmt.Sprintf(`%d +FLAGS.SILENT (\Seen)`, uid))
	return err
}

// response is one untagged response line, with the literal that it
// carries, if any.
type response struct {
	text    string
	literal []byte
}

// cmd sends a command and reads the responses until its tagged one. It
// returns an error if the tagged response is not OK. The error names
// only the verb, so that a password in args never goes into a log.
//
//   - verb: the command name, for example "LOGIN".
//   - args: the arguments, or "".
func (c *Client) cmd(verb, args string) ([]response, error) {
	c.tag++
	tag := "a" + strconv.Itoa(c.tag)
	send := tag + " " + verb
	if args != "" {
		send += " " + args
	}
	if _, err := io.WriteString(c.conn, send+"\r\n"); err != nil {
		return nil, err
	}
	var out []response
	for {
		line, err := c.line()
		if err != nil {
			return nil, err
		}
		if rest, ok := strings.CutPrefix(line, tag+" "); ok {
			if !strings.HasPrefix(rest, "OK") {
				return nil, fmt.Errorf("imap: %s: %s", verb, rest)
			}
			return out, nil
		}
		r := response{text: line}
		// A literal "{n}" at the end: n bytes, then the rest of the line.
		if strings.HasSuffix(line, "}") {
			if i := strings.LastIndexByte(line, '{'); i >= 0 {
				n, err := strconv.Atoi(line[i+1 : len(line)-1])
				if err != nil || n < 0 {
					return nil, fmt.Errorf("imap: bad literal in %q", line)
				}
				if n > maxMessage {
					return nil, ErrTooLarge
				}
				r.literal = make([]byte, n)
				if _, err := io.ReadFull(c.r, r.literal); err != nil {
					return nil, err
				}
				if _, err := c.line(); err != nil { // the end of the response, for example ")"
					return nil, err
				}
			}
		}
		out = append(out, r)
	}
}

// line reads one line without its CRLF.
func (c *Client) line() (string, error) {
	l, err := c.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(l, "\r\n"), nil
}

// quote returns s as an IMAP quoted string.
func quote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s)
	return `"` + s + `"`
}
