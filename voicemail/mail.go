package voicemail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
)

// SMTP is the mail server for voicemail to email.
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

// send sends one message by email.
//
//   - to: the address of the box.
//   - m: the message.
//   - box: the box number, for the subject.
//   - wavBytes: the WAV file.
//   - attach: attach the WAV file.
func (c *SMTP) send(ctx context.Context, to string, m module.VoicemailMessage, box string, wavBytes []byte, attach bool) error {
	from, err := mail.ParseAddress(c.From)
	if err != nil {
		return fmt.Errorf("voicemail: smtp from: %w", err)
	}
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("voicemail: email of box %s: %w", box, err)
	}
	msg, err := buildMail(from, rcpt, m, box, wavBytes, attach)
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return fmt.Errorf("voicemail: smtp addr: %w", err)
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

// clean removes the control characters from a caller ID, so that a
// caller cannot add mail headers.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// caller returns the caller as text, for example `"Ann" <202>`.
func caller(m module.VoicemailMessage) string {
	from := clean(m.From)
	if from == "" {
		from = "an unknown number"
	}
	if name := clean(m.FromName); name != "" {
		return fmt.Sprintf("%s (%s)", name, from)
	}
	return from
}

// buildMail makes the MIME message: a text part and, with attach, the
// WAV file.
func buildMail(from, to *mail.Address, m module.VoicemailMessage, box string, wavBytes []byte, attach bool) ([]byte, error) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	who := caller(m)
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", to.String())
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", "New voicemail from "+who))
	fmt.Fprintf(&b, "Date: %s\r\n", m.Time.Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%s\r\n\r\n", mw.Boundary())

	text, err := mw.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"text/plain; charset=utf-8"},
		"Content-Transfer-Encoding": {"8bit"},
	})
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(text, "Box %s has a new message.\r\n\r\nFrom: %s\r\nTime: %s\r\nLength: %s\r\n",
		box, who, m.Time.Format("Mon 2 Jan 2006 15:04 MST"), m.Duration.Round(time.Second))
	if m.Transcript != "" {
		fmt.Fprintf(text, "\r\nTranscript (made by a machine, can have errors):\r\n%s\r\n", m.Transcript)
	}
	if !attach {
		fmt.Fprint(text, "\r\nCall your voicemail to listen to it.\r\n")
	}

	if attach {
		part, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {"audio/wav"},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {`attachment; filename="voicemail-` + m.ID + `.wav"`},
		})
		if err != nil {
			return nil, err
		}
		if err := writeBase64(part, wavBytes); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// writeBase64 writes base64 in lines of 76 characters (RFC 2045).
func writeBase64(w interface{ Write([]byte) (int, error) }, data []byte) error {
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 0 {
		n := min(76, len(enc))
		if _, err := w.Write([]byte(enc[:n] + "\r\n")); err != nil {
			return err
		}
		enc = enc[n:]
	}
	return nil
}
