package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media/fax"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/mailer"
)

// FaxConfig is fax to email: the worker receives a fax into a TIFF file,
// and app.worker sends it as PDF to an address.
type FaxConfig struct {
	SMTP mailer.SMTP `json:"smtp"`
	// To are the addresses by dialled number, for example
	// {"15552234569": "office@example.com"}.
	To map[string]string `json:"to"`
	// Voicemail sends a fax to the address of the voicemail box of the
	// dialled number, when To has no entry: each user with a box gets
	// a personal fax machine.
	Voicemail bool `json:"voicemail"`
	// Default is the address of a number that is not in To and has no
	// box address; empty: such a fax stays in the directory of the
	// worker only.
	Default string `json:"default"`
	// Keep keeps the TIFF file after the email. Without it, app.worker
	// deletes the file when the email is sent.
	Keep bool `json:"keep"`
	// Send is email to fax, fax from the web GUI and fax broadcast;
	// nil for none. See faxout.go and broadcast.go.
	Send *FaxSendConfig `json:"send"`
	// Demand is fax-on-demand; nil for none. See demand.go.
	Demand *FaxDemandConfig `json:"demand"`
}

// maxFaxFile is the largest TIFF file that app.worker reads.
const maxFaxFile = 64 << 20

// validate checks the server and the addresses. The SMTP server is
// needed for fax to email; with "send" only, it is optional and sends
// the results.
func (c *FaxConfig) validate() error {
	if len(c.To) == 0 && c.Default == "" && !c.Voicemail && c.Send == nil && c.Demand == nil {
		return errors.New("no address: set to, voicemail, default, send or demand")
	}
	if c.SMTP.Addr != "" || len(c.To) > 0 || c.Default != "" || c.Voicemail {
		if err := c.SMTP.Validate(); err != nil {
			return err
		}
	}
	if c.Send != nil {
		if err := c.Send.validate(); err != nil {
			return err
		}
	}
	if c.Demand != nil {
		return c.Demand.validate()
	}
	return nil
}

// faxAddress returns the address of a fax to a dialled number: the
// entry of To, then the address of the voicemail box of the number
// (with Voicemail), then Default. It returns "" for none.
func (a *App) faxAddress(dialled string) string {
	c := a.cfg.Fax
	if to, ok := c.To[dialled]; ok {
		return to
	}
	if c.Voicemail && a.boxes != nil {
		if to := a.boxes.Email(dialled); to != "" {
			return to
		}
	}
	return c.Default
}

// faxResult is a parsed fax Statistics event.
type faxResult struct {
	result, file, remote string
	pages, rate          int
	send                 bool // the worker sent the fax (faxsend)
}

// parseFax parses "fax=1 result=NO_ERROR pages=2 rate=14400 ... file=x".
// The worker writes values with no spaces, and "-" for none.
func parseFax(s string) faxResult {
	var r faxResult
	for f := range strings.FieldsSeq(s) {
		k, v, _ := strings.Cut(f, "=")
		if v == "-" {
			v = ""
		}
		switch k {
		case "result":
			r.result = v
		case "file":
			r.file = v
		case "remote":
			r.remote = v
		case "pages":
			r.pages, _ = strconv.Atoi(v)
		case "rate":
			r.rate, _ = strconv.Atoi(v)
		case "send":
			r.send = v == "1"
		}
	}
	return r
}

// faxReceived sends a received fax by email, in a new goroutine, so
// that the call does not wait. A fax with an error, or with no address,
// only goes to the log.
//
//   - caller: the caller of the call.
//   - dialled: the dialled number, which selects the address.
//   - stats: the Statistics event of the fax.
func (a *App) faxReceived(caller guard.Caller, dialled, stats string) {
	r := parseFax(stats)
	a.log.Info("app.worker: fax received", "from", caller.User, "to", dialled, "result", r.result, "pages", r.pages, "file", r.file)
	cfg := a.cfg.Fax
	if cfg == nil || r.send || r.result != "NO_ERROR" || r.file == "" {
		return
	}
	to := a.faxAddress(dialled)
	if to == "" {
		return
	}
	a.mails.Add(1)
	go func() {
		defer a.mails.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := sendFax(ctx, cfg, to, caller, dialled, r, time.Now()); err != nil {
			a.log.Error("app.worker: fax to email", "to", to, "file", r.file, "err", err)
			return // the file stays, for a person to send
		}
		a.log.Info("app.worker: fax sent by email", "to", to, "file", r.file)
		if !cfg.Keep {
			os.Remove(r.file)
		}
	}()
}

// sendFax converts the TIFF file of a fax to PDF and sends it. If the
// file cannot be converted, the email has the TIFF file.
func sendFax(ctx context.Context, cfg *FaxConfig, to string, caller guard.Caller, dialled string, r faxResult, when time.Time) error {
	f, err := os.Open(r.file)
	if err != nil {
		return err
	}
	tiff, err := io.ReadAll(io.LimitReader(f, maxFaxFile+1))
	f.Close()
	if err != nil {
		return err
	}
	if len(tiff) > maxFaxFile {
		return fmt.Errorf("the file is larger than %d bytes", maxFaxFile)
	}
	m := faxMessage(to, caller, dialled, r, when)
	base := strings.TrimSuffix(filepath.Base(r.file), filepath.Ext(r.file))
	var pdf bytes.Buffer
	pages, err := fax.ReadTIFF(tiff)
	if err == nil {
		err = fax.WritePDF(&pdf, pages, m.Subject)
	}
	if err != nil {
		m.Text += "\nD-PBX could not convert the fax to PDF (" + err.Error() + "). The TIFF file is attached.\n"
		m.Attachments = []mailer.Attachment{{Name: base + ".tif", Type: "image/tiff", Data: tiff}}
	} else {
		m.Attachments = []mailer.Attachment{{Name: base + ".pdf", Type: "application/pdf", Data: pdf.Bytes()}}
	}
	return cfg.SMTP.Send(ctx, m)
}

// faxMessage makes the email of a fax, without the attachment.
func faxMessage(to string, caller guard.Caller, dialled string, r faxResult, when time.Time) mailer.Message {
	from := mailer.Clean(caller.User)
	if from == "" {
		from = "an unknown number"
	}
	if name := mailer.Clean(caller.Name); name != "" {
		from = name + " (" + from + ")"
	}
	pages := "1 page"
	if r.pages != 1 {
		pages = strconv.Itoa(r.pages) + " pages"
	}
	var t strings.Builder
	fmt.Fprintf(&t, "A fax came in.\n\nFrom: %s\n", from)
	if r.remote != "" {
		fmt.Fprintf(&t, "Fax machine ID: %s\n", mailer.Clean(r.remote))
	}
	fmt.Fprintf(&t, "To: %s\nTime: %s\nPages: %d\nSpeed: %d bit/s\n", mailer.Clean(dialled), when.Format("Mon 2 Jan 2006 15:04 MST"), r.pages, r.rate)
	return mailer.Message{To: to, Subject: "Fax from " + from + ", " + pages, Date: when, Text: t.String(),
		Kind: "fax", Fields: map[string]string{"From": from, "To": mailer.Clean(dialled), "Pages": strconv.Itoa(r.pages),
			"Time": when.Format("Mon 2 Jan 2006 15:04 MST"), "Station": mailer.Clean(r.remote)}}
}
