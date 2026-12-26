package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/bus"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/imap"
	"github.com/D-Modem/pbx/service/mailer"
	"github.com/D-Modem/pbx/system/sandbox"
)

// FaxSendConfig is the sending of faxes: app.worker reads a mailbox,
// and sends the PDF or TIFF files of each email from an allowed sender
// as a fax (email to fax). The web GUI can also send faxes.
type FaxSendConfig struct {
	// IMAP is the mailbox of email to fax; an empty Addr turns email
	// to fax off, for faxes from the web GUI only.
	IMAP imap.Config `json:"imap"`
	// Poll is the time between two reads of the mailbox, in seconds;
	// default 60.
	Poll int `json:"poll"`
	// Senders are the addresses that can send faxes: "ann@example.com"
	// or "*@example.com". Email from other addresses is ignored. It
	// must be set with IMAP, unless Users is on.
	Senders []string `json:"senders"`
	// Users lets the owner of each voicemail box send faxes from the
	// address of the box. The fax goes as that user: the toll fraud
	// policy checks the user, and the caller ID is the box number.
	Users bool `json:"users"`
	// Target is what to dial; "{number}" is the fax number, for example
	// "sip:{number}@pstn".
	Target string `json:"target"`
	// Caller is the user that the fax calls come from, for the toll
	// fraud policy and the caller ID.
	Caller string `json:"caller"`
	// Spool is the folder of the fax files; the worker must be able to
	// read it. Default "/var/spool/dpbx/faxout".
	Spool string `json:"spool"`
	converter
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
	// BroadcastParallel is how many faxes of broadcasts go at the same
	// time, in the Parallel slots. Default Parallel-1 (at least 1), so
	// that a long list keeps one line free for single faxes.
	BroadcastParallel int `json:"broadcast_parallel"`
}

// converter is the conversion of PDF files to TIFF fax pages. The fax
// settings that read PDF files have it.
type converter struct {
	// Convert is the program that makes a TIFF fax file of a PDF file:
	// "{in}" is the PDF and "{out}" the TIFF. Default: Ghostscript.
	Convert []string `json:"convert"`
	// Paper is the paper size of a converted PDF, for Ghostscript:
	// default "letter"; "a4" for Europe.
	Paper string `json:"paper"`
}

// defaults sets the paper and the program, if they are not set.
func (c *converter) defaults() {
	if c.Paper == "" {
		c.Paper = "letter"
	}
	if len(c.Convert) == 0 {
		c.Convert = []string{"gs", "-q", "-dNOPAUSE", "-dBATCH", "-dSAFER", "-sDEVICE=tiffg3", "-r204x196",
			"-dFIXEDMEDIA", "-sPAPERSIZE=" + c.Paper, "-dPDFFitPage", "-sOutputFile={out}", "{in}"}
	}
}

// toTIFF converts a PDF file to a TIFF fax file, in the media sandbox.
//
//   - pdf: the PDF file.
//   - tif: the TIFF file to write; it is removed if the conversion fails.
//   - log: for the output of the program.
func (c *converter) toTIFF(pdf, tif string, log *slog.Logger) error {
	args := make([]string, len(c.Convert))
	for i, a := range c.Convert {
		args[i] = strings.NewReplacer("{in}", pdf, "{out}", tif).Replace(a)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	defer sandbox.Apply(cmd, sandbox.Media)()
	if out, err := cmd.CombinedOutput(); err != nil {
		os.Remove(tif)
		log.Warn("app.worker: fax convert", "pdf", pdf, "err", err, "output", string(out))
		return errors.New("the PDF file could not be converted to fax pages")
	}
	return nil
}

// Limits of email to fax.
const (
	maxFaxFiles  = 8
	maxNumberLen = 20
	keepFaxes    = 50 // the faxes that Faxes shows
)

// validate checks the settings and sets the defaults.
func (c *FaxSendConfig) validate() error {
	switch {
	case c.IMAP.Addr != "" && len(c.Senders) == 0 && !c.Users:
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
	c.defaults()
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
	if c.BroadcastParallel <= 0 || c.BroadcastParallel > c.Parallel {
		c.BroadcastParallel = max(1, c.Parallel-1)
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

// faxJob is one fax to send, from an email or from the web GUI.
type faxJob struct {
	from   string   // the address for the reply; "" for none
	number string   // the fax number
	files  []string // the TIFF files in the spool, in order
	pages  int      // the pages of the last try, for the reply
	caller string   // the user of the calls; "" for the Caller of the configuration
	status *module.FaxStatus
	// done is called when the job ends, in place of the removal of the
	// files: a broadcast shares its files, and fax-on-demand keeps them.
	// nil: the files are removed.
	done func(sent bool)
	// broadcast tells that the job takes a slot of the broadcasts.
	broadcast bool
}

// faxSender reads the mailbox and sends the faxes. It runs from
// Provision to Close.
type faxSender struct {
	a    *App
	cfg  *FaxSendConfig
	smtp *mailer.SMTP // for the replies; nil for none
	sw   module.Switch
	slot chan struct{} // a token for each fax that can go now
	bc   chan struct{} // a token for each broadcast fax that can go now
	stop context.CancelFunc
	ctx  context.Context // ends at close
	wg   sync.WaitGroup
	seq  atomic.Int64 // for the spool file names

	mu         sync.Mutex
	jobs       []*module.FaxStatus // the last keepFaxes faxes, oldest first
	broadcasts []*broadcast        // the last keepBroadcasts broadcasts, oldest first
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
	fs := &faxSender{a: a, cfg: cfg.Send, sw: sw, slot: make(chan struct{}, cfg.Send.Parallel),
		bc: make(chan struct{}, cfg.Send.BroadcastParallel), stop: cancel, ctx: ctx}
	if cfg.SMTP.Addr != "" {
		fs.smtp = &cfg.SMTP
	}
	a.faxOut = fs
	if cfg.Send.IMAP.Addr != "" {
		fs.wg.Add(1)
		go fs.poll(ctx)
	}
	return nil
}

// CanSendFax tells if the configuration has "send" in its "fax"
// object, so that SendFax can send faxes.
func (a *App) CanSendFax() bool { return a.faxOut != nil }

// SendFax queues a fax from the web GUI. The PDF files become fax pages
// with Convert. It returns the ID of the fax.
//
//   - u: the number, the documents and the sender.
func (a *App) SendFax(u module.FaxUpload) (string, error) {
	fs := a.faxOut
	if fs == nil {
		return "", errors.New(`fax sending is off: the "fax" object of app.worker has no "send"`)
	}
	number := cleanNumber(u.Number)
	switch {
	case fs.ctx.Err() != nil:
		return "", errors.New("app.worker is closed")
	case number == "":
		return "", errors.New("the fax number is not valid")
	}
	files, err := fs.storeFiles(u.Files)
	if err != nil {
		return "", err
	}
	job := &faxJob{from: u.Notify, number: number, files: files}
	fs.start(job, "web", u.By)
	a.log.Info("app.worker: fax from the web", "to", number, "by", u.By, "files", len(u.Files))
	return job.status.ID, nil
}

// Faxes returns the last faxes that D-PBX sends or sent, newest first.
func (a *App) Faxes() []module.FaxStatus {
	fs := a.faxOut
	if fs == nil {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([]module.FaxStatus, len(fs.jobs))
	for i, st := range fs.jobs {
		out[len(fs.jobs)-1-i] = *st
	}
	return out
}

// start records a job in the list of the last faxes and starts its
// calls.
//
//   - job: the fax, with its files in the spool.
//   - source: "email", "web" or "demand".
//   - by: the sender.
func (fs *faxSender) start(job *faxJob, source, by string) {
	fs.newStatus(job, source, by)
	fs.mu.Lock()
	fs.jobs = append(fs.jobs, job.status)
	if len(fs.jobs) > keepFaxes {
		fs.jobs = slices.Delete(fs.jobs, 0, len(fs.jobs)-keepFaxes)
	}
	fs.mu.Unlock()
	fs.run(job)
}

// newStatus gives a job its status, in the queued state.
func (fs *faxSender) newStatus(job *faxJob, source, by string) {
	now := time.Now()
	job.status = &module.FaxStatus{
		ID: fmt.Sprintf("%s-%d", now.Format("20060102150405"), fs.seq.Add(1)), Number: job.number,
		Source: source, By: by, Files: len(job.files), State: module.FaxQueued, Created: now, Updated: now,
	}
}

// run starts the calls of a job that has its status.
func (fs *faxSender) run(job *faxJob) {
	fs.wg.Add(1)
	go fs.send(fs.ctx, job)
}

// update changes the state of a job.
func (fs *faxSender) update(job *faxJob, fn func(st *module.FaxStatus)) {
	fs.mu.Lock()
	fn(job.status)
	job.status.Updated = time.Now()
	fs.mu.Unlock()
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
		fs.start(job, "email", job.from)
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
	var box string // the voicemail box of the sender, with Users
	if err == nil && fs.cfg.Users && fs.a.boxes != nil {
		box, _ = fs.a.boxes.BoxOfEmail(from.Address)
	}
	if err != nil || (box == "" && !fs.cfg.allowed(from.Address)) || failedAuth(m.Header) {
		fs.a.log.Warn("app.worker: fax email from a sender that is not allowed", "from", m.Header.Get("From"))
		return nil, ""
	}
	job := &faxJob{from: from.Address, number: faxNumber(m.Header), caller: box}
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
		if n := cleanNumber(c); n != "" {
			return n
		}
	}
	return ""
}

// cleanNumber returns a fax number without its separators (space, "-",
// ".", "(" and ")"), with a leading "+" kept. It returns "" if the text
// is not a number.
func cleanNumber(c string) string {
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
		return ""
	}
	if d := strings.TrimPrefix(n, "+"); len(d) < 3 || len(n) > maxNumberLen {
		return ""
	}
	return n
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
		kind := fileKind(mt, name)
		if kind == "" {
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

// fileKind returns "pdf" or "tif" for a document by its media type or
// its file name, or "" for another file.
func fileKind(mediaType, name string) string {
	mediaType, _, _ = strings.Cut(mediaType, ";")
	name = strings.ToLower(name)
	switch {
	case mediaType == "application/pdf" || strings.HasSuffix(name, ".pdf"):
		return "pdf"
	case mediaType == "image/tiff" || strings.HasSuffix(name, ".tif") || strings.HasSuffix(name, ".tiff"):
		return "tif"
	}
	return ""
}

// sniffKind returns "pdf" or "tif" by the first bytes of a file, or ""
// for another file. A web upload must pass this check: its name and
// media type come from the browser.
func sniffKind(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(data, []byte("II*\x00")), bytes.HasPrefix(data, []byte("MM\x00*")):
		return "tif"
	}
	return ""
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
	if err := fs.cfg.toTIFF(pdf, tif, fs.a.log); err != nil {
		return "", err
	}
	return tif, nil
}

// storeFiles checks the uploaded documents and writes them to the
// spool as TIFF files. If one fails, it removes the files that it
// wrote.
//
//   - files: the documents of a web upload.
func (fs *faxSender) storeFiles(files []module.FaxFile) ([]string, error) {
	switch {
	case len(files) == 0:
		return nil, errors.New("no PDF or TIFF file")
	case len(files) > maxFaxFiles:
		return nil, fmt.Errorf("more than %d files", maxFaxFiles)
	}
	var out []string
	for _, f := range files {
		kind := sniffKind(f.Data)
		if kind == "" {
			removeAll(out)
			return nil, fmt.Errorf("%s is not a PDF or TIFF file", f.Name)
		}
		if len(f.Data) > maxFaxFile {
			removeAll(out)
			return nil, fmt.Errorf("%s is larger than %d MB", f.Name, maxFaxFile>>20)
		}
		name, err := fs.store(kind, f.Data)
		if err != nil {
			removeAll(out)
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		out = append(out, name)
	}
	return out, nil
}

// send makes the calls of a job until the fax goes or the tries end,
// then tells the sender.
func (fs *faxSender) send(ctx context.Context, job *faxJob) {
	defer fs.wg.Done()
	sent := false
	defer func() {
		if job.done != nil {
			job.done(sent)
		} else {
			removeAll(job.files)
		}
	}()
	var last string
	for try := 1; try <= fs.cfg.Tries; try++ {
		if !fs.acquire(ctx, job) {
			fs.update(job, func(st *module.FaxStatus) { st.State, st.Problem = module.FaxFailed, "D-PBX stopped" })
			return
		}
		fs.update(job, func(st *module.FaxStatus) { st.State, st.Tries = module.FaxSending, try })
		r, err := fs.call(ctx, job)
		fs.release(job)
		if err == nil && r.result == "NO_ERROR" {
			sent = true
			job.pages = r.pages
			fs.update(job, func(st *module.FaxStatus) { st.State, st.Pages, st.Problem = module.FaxSent, r.pages, "" })
			fs.a.log.Info("app.worker: fax sent", "to", job.number, "pages", r.pages, "try", try)
			fs.reply(ctx, job, "", r.remote)
			return
		}
		last = r.result
		if err != nil {
			last = err.Error()
		}
		fs.update(job, func(st *module.FaxStatus) { st.State, st.Problem = module.FaxQueued, last })
		fs.a.log.Warn("app.worker: fax not sent", "to", job.number, "try", try, "reason", last)
		if try < fs.cfg.Tries {
			select {
			case <-time.After(time.Duration(fs.cfg.Retry) * time.Second):
			case <-ctx.Done():
				fs.update(job, func(st *module.FaxStatus) { st.State = module.FaxFailed })
				return
			}
		}
	}
	fs.update(job, func(st *module.FaxStatus) { st.State = module.FaxFailed })
	fs.reply(ctx, job, fmt.Sprintf("not sent after %d tries: %s", fs.cfg.Tries, last), "")
}

// acquire waits for a free slot: first a broadcast slot for a job of
// a broadcast, then a line. It returns false if ctx ends first.
func (fs *faxSender) acquire(ctx context.Context, job *faxJob) bool {
	if job.broadcast {
		select {
		case fs.bc <- struct{}{}:
		case <-ctx.Done():
			return false
		}
	}
	select {
	case fs.slot <- struct{}{}:
		return true
	case <-ctx.Done():
		if job.broadcast {
			<-fs.bc
		}
		return false
	}
}

// release gives back the slots of acquire.
func (fs *faxSender) release(job *faxJob) {
	<-fs.slot
	if job.broadcast {
		<-fs.bc
	}
}

// call makes one call and gives it to a worker with faxsend.
func (fs *faxSender) call(ctx context.Context, job *faxJob) (faxResult, error) {
	c, err := fs.a.pick("faxsend")
	if err != nil {
		return faxResult{}, err
	}
	caller := guard.Caller{Authenticated: true, User: fs.cfg.Caller}
	if job.caller != "" {
		caller.User = job.caller // a user sends from the address of the box
	}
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
	if fs.smtp == nil || job == nil || job.from == "" {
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
