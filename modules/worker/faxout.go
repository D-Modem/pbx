package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/bus"
	"github.com/D-Modem/pbx/guard"
	"github.com/D-Modem/pbx/imap"
	"github.com/D-Modem/pbx/mailer"
	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// FaxSendConfig is email to fax: app.worker reads a mailbox, and sends
// the PDF or TIFF files of each email from an allowed sender as a fax.
type FaxSendConfig struct {
	IMAP imap.Config `json:"imap"`
	// Poll is the time between two reads of the mailbox, in seconds;
	// default 60.
	Poll int `json:"poll"`
	// Senders are the addresses that can send faxes: "ann@example.com"
	// or "*@example.com". Email from other addresses is ignored.
	Senders []string `json:"senders"`
	// Target is what to dial; "{number}" is the fax number, for example
	// "sip:{number}@pstn".
	Target string `json:"target"`
	// Caller is the user that the fax calls come from, for the toll
	// fraud policy and the caller ID.
	Caller string `json:"caller"`
	// Spool is the folder of the fax files; the worker must be able to
	// read it. Default "/var/spool/dpbx/faxout".
	Spool string `json:"spool"`
	// Convert is the program that makes a TIFF fax file of a PDF file:
	// "{in}" is the PDF and "{out}" the TIFF. Default: Ghostscript.
	Convert []string `json:"convert"`
	// Paper is the paper size of a converted PDF, for Ghostscript:
	// default "letter"; "a4" for Europe.
	Paper string `json:"paper"`
	// Profile is the dmodem.conf profile of the fax settings, for
	// example the header line; empty for [general].
	Profile string `json:"profile"`
	// Tries is how many calls to make before the fax fails; default 3.
	// Retry is the wait between two tries, in seconds; default 300.
	// Ring is how long a call rings, in seconds; default 60.
	Tries int `json:"tries"`
	Retry int `json:"retry"`
	Ring  int `json:"ring"`
	// Parallel is how many faxes go at the same time; default 2.
	Parallel int `json:"parallel"`
}

// Limits of email to fax.
const (
	maxFaxFiles  = 8
	maxNumberLen = 20
)

// validate checks the settings and sets the defaults.
func (c *FaxSendConfig) validate() error {
	switch {
	case c.IMAP.Addr == "":
		return errors.New("send: no imap addr")
	case len(c.Senders) == 0:
		return errors.New("send: no senders: email from anyone would make calls")
	case !strings.Contains(c.Target, "{number}"):
		return errors.New(`send: the target has no "{number}"`)
	case c.Caller == "":
		return errors.New("send: no caller")
	}
	if c.Poll <= 0 {
		c.Poll = 60
	}
	if c.Spool == "" {
		c.Spool = "/var/spool/dpbx/faxout"
	}
	if c.Paper == "" {
		c.Paper = "letter"
	}
	if len(c.Convert) == 0 {
		c.Convert = []string{"gs", "-q", "-dNOPAUSE", "-dBATCH", "-dSAFER", "-sDEVICE=tiffg3", "-r204x196",
			"-dFIXEDMEDIA", "-sPAPERSIZE=" + c.Paper, "-dPDFFitPage", "-sOutputFile={out}", "{in}"}
	}
	if c.Tries <= 0 {
		c.Tries = 3
	}
	if c.Retry <= 0 {
		c.Retry = 300
	}
	if c.Ring <= 0 {
		c.Ring = 60
	}
	if c.Parallel <= 0 {
		c.Parallel = 2
	}
	return nil
}

// allowed tells if a sender address can send faxes.
func (c *FaxSendConfig) allowed(addr string) bool {
	addr = strings.ToLower(addr)
	_, domain, _ := strings.Cut(addr, "@")
	for _, s := range c.Senders {
		s = strings.ToLower(s)
		if s == addr || s == "*@"+domain {
			return true
		}
	}
	return false
}

// faxJob is one email to send as a fax.
type faxJob struct {
	from   string   // the address of the sender, for the reply
	number string   // the fax number
	files  []string // the TIFF files in the spool, in order
	pages  int      // the pages of the last try, for the reply
}

// faxSender reads the mailbox and sends the faxes. It runs from
// Provision to Close.
type faxSender struct {
	a    *App
	cfg  *FaxSendConfig
	smtp *mailer.SMTP // for the replies; nil for none
	sw   module.Switch
	slot chan struct{} // a token for each fax that can go now
	stop context.CancelFunc
	wg   sync.WaitGroup
	seq  atomic.Int64 // for the spool file names
}

// startFaxSender starts email to fax.
func (a *App) startFaxSender(cfg *FaxConfig, sw module.Switch) error {
	if sw == nil {
		return errors.New("app.worker: fax send: the host cannot make calls")
	}
	if err := os.MkdirAll(cfg.Send.Spool, 0o750); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	fs := &faxSender{a: a, cfg: cfg.Send, sw: sw, slot: make(chan struct{}, cfg.Send.Parallel), stop: cancel}
	if cfg.SMTP.Addr != "" {
		fs.smtp = &cfg.SMTP
	}
	a.faxOut = fs
	fs.wg.Add(1)
	go fs.poll(ctx)
	return nil
}

// close stops the reads and waits for the faxes that run.
func (fs *faxSender) close() {
	fs.stop()
	fs.wg.Wait()
}

// poll reads the mailbox every Poll seconds until ctx ends.
func (fs *faxSender) poll(ctx context.Context) {
	defer fs.wg.Done()
	t := time.NewTicker(time.Duration(fs.cfg.Poll) * time.Second)
	defer t.Stop()
	for {
		if err := fs.readMailbox(ctx); err != nil && ctx.Err() == nil {
			fs.a.log.Warn("app.worker: fax mailbox", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// readMailbox takes each unseen email, marks it seen, and starts its
// fax. An email is marked seen before the fax, so that a restart never
// sends a fax two times.
func (fs *faxSender) readMailbox(ctx context.Context) error {
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := imap.Dial(rctx, fs.cfg.IMAP)
	if err != nil {
		return err
	}
	defer c.Close()
	uids, err := c.Unseen()
	if err != nil {
		return err
	}
	for _, uid := range uids {
		msg, err := c.Fetch(uid)
		if err == nil {
			err = c.MarkSeen(uid)
		}
		if err != nil {
			return err
		}
		job, problem := fs.parse(msg)
		if problem != "" {
			fs.reply(ctx, job, problem, "")
			continue
		}
		if job == nil {
			continue // not from an allowed sender: no reply
		}
		fs.wg.Add(1)
		go fs.send(ctx, job)
	}
	return nil
}

// parse reads an email. It returns the job, or the job (for the reply)
// and the problem to tell the sender. A nil job with no problem is an
// email to ignore.
func (fs *faxSender) parse(raw []byte) (*faxJob, string) {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, ""
	}
	from, err := mail.ParseAddress(m.Header.Get("From"))
	if err != nil || !fs.cfg.allowed(from.Address) || failedAuth(m.Header) {
		fs.a.log.Warn("app.worker: fax email from a sender that is not allowed", "from", m.Header.Get("From"))
		return nil, ""
	}
	job := &faxJob{from: from.Address, number: faxNumber(m.Header)}
	if job.number == "" {
		return &faxJob{from: from.Address}, "no fax number: put it in the subject, or after + in the address (fax+15551234567@...)"
	}
	files, err := fs.saveAttachments(m)
	if err != nil {
		return &faxJob{from: from.Address, number: job.number}, err.Error()
	}
	job.files = files
	return job, ""
}

// failedAuth tells if the mail server found the sender forged: an
// Authentication-Results header (RFC 8601) with a failed DMARC, DKIM or
// SPF check.
func failedAuth(h mail.Header) bool {
	for _, v := range h["Authentication-Results"] {
		v = strings.ToLower(v)
		for _, bad := range []string{"dmarc=fail", "dkim=fail", "spf=fail"} {
			if strings.Contains(v, bad) {
				return true
			}
		}
	}
	return false
}

// faxNumber returns the fax number of an email: the tag after "+" in the
// To address, or the first word of the subject. It keeps a leading "+"
// and the digits; "" if that is not a number.
func faxNumber(h mail.Header) string {
	var candidates []string
	if to, err := mail.ParseAddress(h.Get("To")); err == nil {
		local, _, _ := strings.Cut(to.Address, "@")
		if _, tag, ok := strings.Cut(local, "+"); ok {
			candidates = append(candidates, tag)
		}
	}
	// The subject: its start, up to the first character that is not
	// part of a number, as in "+1 (555) 123-4567 the contract".
	subject, _ := new(mime.WordDecoder).DecodeHeader(h.Get("Subject"))
	subject = strings.TrimSpace(subject)
	if i := strings.IndexFunc(subject, func(r rune) bool { return !strings.ContainsRune("0123456789+-.() ", r) }); i >= 0 {
		subject = subject[:i]
	}
	if subject != "" {
		candidates = append(candidates, subject)
	}
	for _, c := range candidates {
		n := strings.Map(func(r rune) rune {
			switch {
			case r >= '0' && r <= '9', r == '+':
				return r
			case r == '-' || r == '.' || r == '(' || r == ')' || r == ' ':
				return -1
			}
			return '?'
		}, c)
		if strings.ContainsRune(n, '?') || strings.LastIndexByte(n, '+') > 0 {
			continue
		}
		if d := strings.TrimPrefix(n, "+"); len(d) >= 3 && len(n) <= maxNumberLen {
			return n
		}
	}
	return ""
}

// saveAttachments writes the PDF and TIFF attachments of an email to the
// spool, as TIFF files. It returns the files in order.
func (fs *faxSender) saveAttachments(m *mail.Message) ([]string, error) {
	var files []string
	var walk func(ctype string, body io.Reader, disp string) error
	walk = func(ctype string, body io.Reader, disp string) error {
		mt, params, _ := mime.ParseMediaType(ctype)
		if strings.HasPrefix(mt, "multipart/") {
			mr := multipart.NewReader(body, params["boundary"])
			for {
				p, err := mr.NextRawPart()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				if err := walk(p.Header.Get("Content-Type"), decodePart(p.Header.Get("Content-Transfer-Encoding"), p), p.Header.Get("Content-Disposition")); err != nil {
					return err
				}
			}
		}
		_, dparams, _ := mime.ParseMediaType(disp)
		name := strings.ToLower(dparams["filename"] + params["name"])
		var kind string
		switch {
		case mt == "application/pdf" || strings.HasSuffix(name, ".pdf"):
			kind = "pdf"
		case mt == "image/tiff" || strings.HasSuffix(name, ".tif") || strings.HasSuffix(name, ".tiff"):
			kind = "tif"
		default:
			return nil // the text of the email, or a file that is not a document
		}
		if len(files) == maxFaxFiles {
			return fmt.Errorf("more than %d files", maxFaxFiles)
		}
		data, err := io.ReadAll(io.LimitReader(body, maxFaxFile+1))
		if err != nil {
			return err
		}
		if len(data) > maxFaxFile {
			return fmt.Errorf("a file is larger than %d MB", maxFaxFile>>20)
		}
		f, err := fs.store(kind, data)
		if err != nil {
			return err
		}
		files = append(files, f)
		return nil
	}
	err := walk(m.Header.Get("Content-Type"), decodePart(m.Header.Get("Content-Transfer-Encoding"), m.Body), m.Header.Get("Content-Disposition"))
	if err == nil && len(files) == 0 {
		err = errors.New("no PDF or TIFF file is attached")
	}
	if err != nil {
		removeAll(files)
		return nil, err
	}
	return files, nil
}

// decodePart returns the decoded body of a MIME part.
func decodePart(encoding string, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		return base64Reader(r)
	case "quoted-printable":
		return quotedPrintableReader(r)
	}
	return r
}

// store writes one file to the spool; a PDF becomes TIFF with Convert.
func (fs *faxSender) store(kind string, data []byte) (string, error) {
	base := filepath.Join(fs.cfg.Spool, fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), fs.seq.Add(1)))
	tif := base + ".tif"
	if kind == "tif" {
		return tif, os.WriteFile(tif, data, 0o640)
	}
	pdf := base + ".pdf"
	if err := os.WriteFile(pdf, data, 0o640); err != nil {
		return "", err
	}
	defer os.Remove(pdf)
	args := make([]string, len(fs.cfg.Convert))
	for i, a := range fs.cfg.Convert {
		args[i] = strings.NewReplacer("{in}", pdf, "{out}", tif).Replace(a)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
		os.Remove(tif)
		fs.a.log.Warn("app.worker: fax convert", "err", err, "output", string(out))
		return "", errors.New("the PDF file could not be converted to fax pages")
	}
	return tif, nil
}

// send makes the calls of a job until the fax goes or the tries end,
// then tells the sender.
func (fs *faxSender) send(ctx context.Context, job *faxJob) {
	defer fs.wg.Done()
	defer removeAll(job.files)
	var last string
	for try := 1; try <= fs.cfg.Tries; try++ {
		select {
		case fs.slot <- struct{}{}:
		case <-ctx.Done():
			return
		}
		r, err := fs.call(ctx, job)
		<-fs.slot
		if err == nil && r.result == "NO_ERROR" {
			job.pages = r.pages
			fs.a.log.Info("app.worker: fax sent", "to", job.number, "pages", r.pages, "try", try)
			fs.reply(ctx, job, "", r.remote)
			return
		}
		last = r.result
		if err != nil {
			last = err.Error()
		}
		fs.a.log.Warn("app.worker: fax not sent", "to", job.number, "try", try, "reason", last)
		if try < fs.cfg.Tries {
			select {
			case <-time.After(time.Duration(fs.cfg.Retry) * time.Second):
			case <-ctx.Done():
				return
			}
		}
	}
	fs.reply(ctx, job, fmt.Sprintf("not sent after %d tries: %s", fs.cfg.Tries, last), "")
}

// call makes one call and gives it to a worker with faxsend.
func (fs *faxSender) call(ctx context.Context, job *faxJob) (faxResult, error) {
	c, err := fs.a.pick("faxsend")
	if err != nil {
		return faxResult{}, err
	}
	caller := guard.Caller{Authenticated: true, User: fs.cfg.Caller}
	target := strings.ReplaceAll(fs.cfg.Target, "{number}", job.number)
	dctx, cancel := context.WithTimeout(ctx, time.Duration(fs.cfg.Ring)*time.Second)
	leg, err := fs.sw.Dial(dctx, target, module.DialOptions{
		Caller: caller, From: caller.User, Mode: media.ModeData,
		Formats: []media.Format{media.G711u20, media.G711a20},
	})
	cancel()
	if err != nil {
		return faxResult{}, err
	}
	defer leg.Hangup(context.WithoutCancel(ctx), 16)
	args := strings.Join(job.files, "&")
	if fs.cfg.Profile != "" {
		args += " " + fs.cfg.Profile
	}
	stats, err := fs.a.connect(ctx, c, leg.Media(), bus.Open{App: "faxsend", Args: args, Caller: caller.User, Dialled: job.number})
	if stats == "" && err == nil {
		err = errors.New("the worker told no result")
	}
	return parseFax(stats), err
}

// reply tells the sender the result of a fax, if an SMTP server is set.
//
//   - problem: why the fax failed; "" if it went.
//   - remote: the ID of the far fax machine.
func (fs *faxSender) reply(ctx context.Context, job *faxJob, problem, remote string) {
	if fs.smtp == nil || job == nil {
		return
	}
	m := mailer.Message{To: job.from, Date: time.Now()}
	if problem == "" {
		m.Subject = fmt.Sprintf("Fax to %s sent", job.number)
		m.Text = fmt.Sprintf("Your fax to %s went through: %d pages.\n", job.number, job.pages)
		if remote != "" {
			m.Text += "Fax machine ID: " + mailer.Clean(remote) + "\n"
		}
	} else {
		m.Subject = "Fax not sent"
		if job.number != "" {
			m.Subject = "Fax to " + job.number + " not sent"
		}
		m.Text = "Your fax was not sent: " + problem + ".\n"
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := fs.smtp.Send(sctx, m); err != nil {
		fs.a.log.Warn("app.worker: fax reply", "to", job.from, "err", err)
	}
}

// removeAll deletes files.
func removeAll(files []string) {
	for _, f := range files {
		os.Remove(f)
	}
}

// base64Reader decodes base64; the decoder ignores the line breaks.
func base64Reader(r io.Reader) io.Reader { return base64.NewDecoder(base64.StdEncoding, r) }

// quotedPrintableReader decodes quoted-printable (RFC 2045).
func quotedPrintableReader(r io.Reader) io.Reader { return quotedprintable.NewReader(r) }
