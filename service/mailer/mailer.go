// Package mailer sends email through an SMTP server: the notices of
// voicemail and the documents of fax to email.
package mailer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync/atomic"
	"time"
)

// SMTP is the mail server and the sender.
type SMTP struct {
	// Addr is the server, host:port. Port 587 uses STARTTLS; port 465
	// with TLS set uses TLS from the start.
	Addr string `json:"addr"`
	// TLS starts TLS before SMTP (port 465). Without it, D-PBX uses
	// STARTTLS when the server offers it.
	TLS bool `json:"tls,omitempty"`
	// User and Password log in to the server; empty for no log-in. The
	// log-in needs TLS, except to localhost.
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// From is the sender address, for example "D-PBX <pbx@example.com>".
	From string `json:"from"`
}

// Attachment is one file of a message.
type Attachment struct {
	Name string // the file name, for example "fax.pdf"
	Type string // the MIME type, for example "application/pdf"
	Data []byte
}

// Message is one email.
type Message struct {
	To          string // the address of the receiver, for example "Ann <ann@example.com>"
	Subject     string
	Date        time.Time
	Text        string // the body, plain text; lines end with "\n" or "\r\n"
	Attachments []Attachment
	// Kind is the kind of the email for the templates of the site, for
	// example "voicemail"; empty for none (SetTemplates).
	Kind string
	// Fields are the values of the email for the templates, for example
	// "from" and "box".
	Fields map[string]string
}

// Templates change the subject and the text of the emails of a kind,
// for the brand of a site (service/brand).
type Templates interface {
	// Mail returns the subject and the text of an email of a kind.
	Mail(kind string, fields map[string]string, subject, text string) (string, string)
}

// templates are the email templates of the process; nil for none.
var templates atomic.Pointer[Templates]

// SetTemplates sets the email templates of the process; nil for none.
func SetTemplates(t Templates) {
	if t == nil {
		templates.Store(nil)
		return
	}
	templates.Store(&t)
}

// applyTemplates changes the subject and the text of a message with a
// Kind by the templates of the process.
func applyTemplates(m Message) Message {
	if t := templates.Load(); t != nil && m.Kind != "" {
		m.Subject, m.Text = (*t).Mail(m.Kind, m.Fields, m.Subject, m.Text)
	}
	return m
}

// Validate checks the addresses of the server configuration.
func (c *SMTP) Validate() error {
	if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return fmt.Errorf("smtp addr: %w", err)
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return fmt.Errorf("smtp from: %w", err)
	}
	return nil
}

// Send sends one message.
func (c *SMTP) Send(ctx context.Context, m Message) error {
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return fmt.Errorf("smtp from: %w", err)
	}
	rcpt, err := mail.ParseAddress(m.To)
	if err != nil {
		return fmt.Errorf("smtp to: %w", err)
	}
	msg, err := Build(from, rcpt, applyTemplates(m))
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return fmt.Errorf("smtp addr: %w", err)
	}
	d := net.Dialer{Timeout: 30 * time.Second}
	var conn net.Conn
	if c.TLS {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: host}}).DialContext(ctx, "tcp", c.Addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", c.Addr)
	}
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	cl, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return err
	}
	defer cl.Close()
	if !c.TLS {
		if ok, _ := cl.Extension("STARTTLS"); ok {
			if err := cl.StartTLS(&tls.Config{ServerName: host}); err != nil {
				return err
			}
		}
	}
	if c.User != "" {
		// PlainAuth refuses to send the password with no TLS, except
		// to localhost.
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Password, host)); err != nil {
			return err
		}
	}
	if err := cl.Mail(from.Address); err != nil {
		return err
	}
	if err := cl.Rcpt(rcpt.Address); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

// Clean removes the control characters from text that a caller sets,
// for example a caller name, so that it cannot add mail headers.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// cleanBody makes the text of a message safe for the SMTP DATA: each
// line break (CR LF, a lone LF or a lone CR) becomes CR LF, and the
// other control characters, except tab, are removed. A lone CR or LF
// can end the DATA early on some servers (SMTP smuggling), so the text
// must not keep one.
//
//   - s: the text, from the caller and possibly from a user.
func cleanBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// mediaType returns a MIME type that is safe in a part header: the
// parsed and formatted form of t, or application/octet-stream when t
// is not a valid type.
//
//   - t: the type of an attachment, for example "application/pdf".
func mediaType(t string) string {
	mt, params, err := mime.ParseMediaType(t)
	if err != nil {
		return "application/octet-stream"
	}
	if f := mime.FormatMediaType(mt, params); f != "" {
		return f
	}
	return "application/octet-stream"
}

// Build makes the MIME message: a text part and the attachments. The
// subject, the text, the types and the file names are cleaned, so that
// no value can add a header, a MIME part or an end of the DATA.
func Build(from, to *mail.Address, m Message) ([]byte, error) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	date := m.Date
	if date.IsZero() {
		date = time.Now()
	}
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", to.String())
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", Clean(m.Subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", date.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%s\r\n\r\n", mw.Boundary())

	text, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/plain; charset=utf-8"},
		"Content-Transfer-Encoding": {"8bit"},
	})
	if err != nil {
		return nil, err
	}
	io.WriteString(text, cleanBody(m.Text))
	for _, a := range m.Attachments {
		name := strings.Map(func(r rune) rune {
			if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
				return '_'
			}
			return r
		}, a.Name)
		part, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {mediaType(a.Type)},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {`attachment; filename="` + name + `"`},
		})
		if err != nil {
			return nil, err
		}
		if err := writeBase64(part, a.Data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// writeBase64 writes base64 in lines of 76 characters (RFC 2045).
func writeBase64(w io.Writer, data []byte) error {
	const line = 57 // bytes that make 76 characters
	buf := make([]byte, 0, 78)
	for len(data) > 0 {
		n := min(line, len(data))
		buf = base64.StdEncoding.AppendEncode(buf[:0], data[:n])
		buf = append(buf, '\r', '\n')
		if _, err := w.Write(buf); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
