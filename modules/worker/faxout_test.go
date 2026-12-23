package worker

import (
	"context"
	"encoding/base64"
	"errors"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/bus"
	"github.com/D-Modem/pbx/imap"
	"github.com/D-Modem/pbx/imap/imaptest"
	"github.com/D-Modem/pbx/mailer"
	"github.com/D-Modem/pbx/mailer/mailertest"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
)

// dialHost is a host that can make calls: each call answers at once
// with media pipes. The targets go to dialled.
type dialHost struct {
	host
	mu      sync.Mutex
	dialled []string
	busy    int // the first busy calls answer with cause 17
}

func (h *dialHost) Dial(_ context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dialled = append(h.dialled, target)
	if h.busy > 0 {
		h.busy--
		return nil, &module.DialError{Cause: 17, Text: "busy"}
	}
	if opts.Mode != media.ModeData || opts.Caller.User != "fax" || !opts.Caller.Authenticated {
		return nil, errors.New("bad options")
	}
	call := moduletest.NewMediaCall()
	return call, nil
}

// faxEmail is an email with a TIFF attachment.
func faxEmail(from, to, subject string, tif []byte) string {
	return "From: " + from + "\nTo: " + to + "\nSubject: " + subject + "\n" +
		"MIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=XX\n\n" +
		"--XX\nContent-Type: text/plain\n\nPlease fax this.\n" +
		"--XX\nContent-Type: image/tiff; name=\"doc.tif\"\nContent-Transfer-Encoding: base64\n\n" +
		base64.StdEncoding.EncodeToString(tif) + "\n--XX--\n"
}

// TestEmailToFax checks a fax from an allowed sender: a busy try, then
// a call to the number in the address, the worker gets faxsend with the
// file, and the sender gets a reply. Email from another sender makes no
// call.
func TestEmailToFax(t *testing.T) {
	dir := t.TempDir()
	tif, err := os.ReadFile("../../fax/testdata/gopher.tif")
	if err != nil {
		t.Fatal(err)
	}
	box := imaptest.New(t, "faxbox", "pw")
	good := box.Add(faxEmail("Ann <ann@example.com>", "fax+15551234567@example.com", "hello", tif))
	bad := box.Add(faxEmail("eve@evil.test", "fax+19005550000@example.com", "x", tif))
	forged := box.Add("Authentication-Results: mx.example.com; dmarc=fail\n" + faxEmail("bob@example.com", "fax@example.com", "15550001111", tif))
	smtpAddr, replies := mailertest.Server(t)

	socket := filepath.Join(dir, "bus.sock")
	h := &dialHost{host: host{socket: socket, fax: &FaxConfig{
		SMTP: mailer.SMTP{Addr: smtpAddr, From: "pbx@example.com"},
		Send: &FaxSendConfig{
			IMAP:    imap.Config{Addr: box.Addr, Plain: true, User: "faxbox", Password: "pw"},
			Senders: []string{"*@example.com"},
			Target:  "sip:{number}@pstn",
			Caller:  "fax",
			Spool:   filepath.Join(dir, "spool"),
			Retry:   1,
			Profile: "office",
		},
	}}, busy: 1}
	m, err := module.Load("app.worker", h)
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()
	opened := make(chan *bus.Open, 4)
	fakeFaxWorker(t, socket, "faxsend", 0, opened, "fax=1 send=1 result=NO_ERROR pages=2 rate=9600 remote=ACME file=x")
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var o *bus.Open
	select {
	case o = <-opened:
	case <-ctx.Done():
		t.Fatal("no fax call")
	}
	file, profile, _ := strings.Cut(o.Args, " ")
	if o.App != "faxsend" || profile != "office" || o.Dialled != "15551234567" || !strings.HasPrefix(file, filepath.Join(dir, "spool")) {
		t.Fatalf("open %+v", o)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != string(tif) {
		t.Fatalf("the spool file: %v", err)
	}
	var reply string
	select {
	case reply = <-replies:
	case <-ctx.Done():
		t.Fatal("no reply")
	}
	msg, _ := mail.ReadMessage(strings.NewReader(reply))
	if msg.Header.Get("To") != "<ann@example.com>" || msg.Header.Get("Subject") != "Fax to 15551234567 sent" {
		t.Errorf("reply %q", reply)
	}
	app.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.dialled) != 2 || h.dialled[1] != "sip:15551234567@pstn" {
		t.Errorf("dialled %v", h.dialled)
	}
	for _, uid := range []uint32{good, bad, forged} {
		if !box.Seen(uid) {
			t.Errorf("message %d is not seen", uid)
		}
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("the spool file stays")
	}
}

// TestFaxNumber checks the number from the address and the subject.
func TestFaxNumber(t *testing.T) {
	for _, tc := range []struct{ to, subject, want string }{
		{"fax+15551234567@example.com", "", "15551234567"},
		{"fax@example.com", "+1 (555) 123-4567 the contract", "+15551234567"},
		{"fax@example.com", "+1(555)123-4567", "+15551234567"},
		{"fax@example.com", "=?utf-8?q?5551234?=", "5551234"},
		{"fax@example.com", "hello", ""},
		{"fax+12@example.com", "12", ""},
		{"fax@example.com", "555+1234", ""},
		{"fax@example.com", "123456789012345678901", ""},
	} {
		h := mail.Header{"To": {tc.to}, "Subject": {tc.subject}}
		if got := faxNumber(h); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.to, tc.subject, got, tc.want)
		}
	}
}

// TestFaxSendConfig checks the settings that must be there.
func TestFaxSendConfig(t *testing.T) {
	ok := FaxSendConfig{IMAP: imap.Config{Addr: "x:993"}, Senders: []string{"a@b"}, Target: "sip:{number}@pstn", Caller: "fax"}
	if err := ok.validate(); err != nil || ok.Tries != 3 || ok.Convert[0] != "gs" {
		t.Fatalf("%v %+v", err, ok)
	}
	for name, change := range map[string]func(*FaxSendConfig){
		"no imap":    func(c *FaxSendConfig) { c.IMAP.Addr = "" },
		"no senders": func(c *FaxSendConfig) { c.Senders = nil },
		"no number":  func(c *FaxSendConfig) { c.Target = "sip:1@pstn" },
		"no caller":  func(c *FaxSendConfig) { c.Caller = "" },
	} {
		c := ok
		change(&c)
		if c.validate() == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if !ok.allowed("A@B") || ok.allowed("ann@b") || ok.allowed("a@c") {
		t.Error("allowed")
	}
}
