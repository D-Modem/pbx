package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/mailer"
)

// Limits of fax broadcast.
const (
	maxBroadcastNumbers = 1000
	keepBroadcasts      = 20 // the broadcasts that FaxBroadcasts shows
)

// broadcast is one document that goes to a list of numbers. Its jobs
// share the files of the spool; the last job that ends removes them and
// sends the report.
type broadcast struct {
	status module.FaxBroadcastStatus // Faxes is not used: see jobs
	jobs   []*module.FaxStatus       // one for each number, in order
	files  []string
	notify string
	left   int // the jobs that did not end
}

// SendFaxBroadcast queues one document to a list of fax numbers from
// the web GUI. The documents are converted one time and sent to each
// number, with the tries of the "send" settings. It returns the ID of
// the broadcast.
//
//   - b: the numbers, the documents, the sender and the address of the
//     report.
func (a *App) SendFaxBroadcast(b module.FaxBroadcast) (string, error) {
	fs := a.faxOut
	if fs == nil {
		return "", errors.New(`fax sending is off: the "fax" object of app.worker has no "send"`)
	}
	if fs.ctx.Err() != nil {
		return "", errors.New("app.worker is closed")
	}
	numbers, err := broadcastNumbers(b.Numbers)
	if err != nil {
		return "", err
	}
	files, err := fs.storeFiles(b.Files)
	if err != nil {
		return "", err
	}
	now := time.Now()
	bc := &broadcast{files: files, notify: b.Notify, left: len(numbers)}
	bc.status = module.FaxBroadcastStatus{
		ID: fmt.Sprintf("b%s-%d", now.Format("20060102150405"), fs.seq.Add(1)), Name: b.Name, By: b.By,
		Total: len(numbers), Created: now, Updated: now,
	}
	jobs := make([]*faxJob, len(numbers))
	for i, n := range numbers {
		job := &faxJob{number: n, files: files, broadcast: true}
		fs.newStatus(job, "broadcast", b.By)
		job.done = func(sent bool) { fs.endBroadcastJob(bc, sent) }
		jobs[i], bc.jobs = job, append(bc.jobs, job.status)
	}
	fs.mu.Lock()
	fs.broadcasts = append(fs.broadcasts, bc)
	if len(fs.broadcasts) > keepBroadcasts {
		fs.broadcasts = slices.Delete(fs.broadcasts, 0, len(fs.broadcasts)-keepBroadcasts)
	}
	fs.mu.Unlock()
	for _, job := range jobs {
		fs.run(job)
	}
	a.log.Info("app.worker: fax broadcast", "id", bc.status.ID, "name", b.Name, "by", b.By, "numbers", len(numbers), "files", len(files))
	return bc.status.ID, nil
}

// broadcastNumbers cleans the numbers of a broadcast list and removes
// the empty lines and the numbers that are in the list two times. Each
// entry can hold more numbers, with a comma, a semicolon or a line
// break between them.
func broadcastNumbers(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	var bad []string
	for _, entry := range list {
		for f := range strings.FieldsFuncSeq(entry, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			n := cleanNumber(f)
			switch {
			case n == "":
				bad = append(bad, f)
			case !seen[n]:
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	switch {
	case len(bad) > 0:
		if len(bad) > 3 {
			bad = append(bad[:3], "...")
		}
		return nil, fmt.Errorf("these numbers are not valid: %s", strings.Join(bad, ", "))
	case len(out) == 0:
		return nil, errors.New("no fax number")
	case len(out) > maxBroadcastNumbers:
		return nil, fmt.Errorf("more than %d numbers", maxBroadcastNumbers)
	}
	return out, nil
}

// endBroadcastJob counts the result of one job of a broadcast. After
// the last job, it removes the files and sends the report.
//
//   - bc: the broadcast.
//   - sent: the fax of the job went.
func (fs *faxSender) endBroadcastJob(bc *broadcast, sent bool) {
	fs.mu.Lock()
	if sent {
		bc.status.Sent++
	} else {
		bc.status.Failed++
	}
	bc.left--
	bc.status.Updated = time.Now()
	last := bc.left == 0
	if last {
		bc.status.Done = true
	}
	fs.mu.Unlock()
	if !last {
		return
	}
	removeAll(bc.files)
	st := fs.broadcastStatus(bc)
	fs.a.log.Info("app.worker: fax broadcast done", "id", st.ID, "sent", st.Sent, "failed", st.Failed)
	fs.report(st, bc.notify)
}

// broadcastStatus returns a copy of the state of a broadcast, with its
// faxes.
func (fs *faxSender) broadcastStatus(bc *broadcast) module.FaxBroadcastStatus {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	st := bc.status
	st.Faxes = make([]module.FaxStatus, len(bc.jobs))
	for i, j := range bc.jobs {
		st.Faxes[i] = *j
	}
	return st
}

// FaxBroadcasts returns the last broadcasts, newest first, without the
// list of their faxes.
func (a *App) FaxBroadcasts() []module.FaxBroadcastStatus {
	fs := a.faxOut
	if fs == nil {
		return nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([]module.FaxBroadcastStatus, len(fs.broadcasts))
	for i, bc := range fs.broadcasts {
		out[len(fs.broadcasts)-1-i] = bc.status
	}
	return out
}

// FaxBroadcast returns one broadcast with the state of each fax, and
// false if D-PBX does not know the ID.
//
//   - id: the ID that SendFaxBroadcast returned.
func (a *App) FaxBroadcast(id string) (module.FaxBroadcastStatus, bool) {
	fs := a.faxOut
	if fs == nil {
		return module.FaxBroadcastStatus{}, false
	}
	fs.mu.Lock()
	i := slices.IndexFunc(fs.broadcasts, func(bc *broadcast) bool { return bc.status.ID == id })
	var bc *broadcast
	if i >= 0 {
		bc = fs.broadcasts[i]
	}
	fs.mu.Unlock()
	if bc == nil {
		return module.FaxBroadcastStatus{}, false
	}
	return fs.broadcastStatus(bc), true
}

// report sends the report of a broadcast by email, with the CSV file,
// if an SMTP server and an address are set.
//
//   - st: the broadcast, with its faxes.
//   - to: the address; "" for none.
func (fs *faxSender) report(st module.FaxBroadcastStatus, to string) {
	if fs.smtp == nil || to == "" {
		return
	}
	name := st.Name
	if name == "" {
		name = st.ID
	}
	var t strings.Builder
	fmt.Fprintf(&t, "The fax broadcast %s is done.\n\nNumbers: %d\nSent: %d\nFailed: %d\n", mailer.Clean(name), st.Total, st.Sent, st.Failed)
	if st.Failed > 0 {
		t.WriteString("\nThese faxes failed:\n")
		for _, f := range st.Faxes {
			if f.State == module.FaxFailed {
				fmt.Fprintf(&t, "  %s: %s\n", f.Number, mailer.Clean(f.Problem))
			}
		}
	}
	m := mailer.Message{
		To: to, Date: time.Now(), Text: t.String(),
		Subject:     fmt.Sprintf("Fax broadcast %s: %d of %d sent", mailer.Clean(name), st.Sent, st.Total),
		Attachments: []mailer.Attachment{{Name: st.ID + ".csv", Type: "text/csv", Data: st.CSV()}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := fs.smtp.Send(ctx, m); err != nil {
		fs.a.log.Warn("app.worker: fax broadcast report", "to", to, "err", err)
	}
}
