package worker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/bus"
)

// FaxDemandConfig is fax-on-demand: a caller keys the code of a
// document, and D-PBX sends the document as a fax. The fax goes on the
// same call (the caller pushes the start key of the fax machine), or
// to a number that the caller keys (callback).
type FaxDemandConfig struct {
	// Documents are the files by code, for example
	// {"1": "/srv/fax/prices.pdf", "20": "/srv/fax/menu.tif"}. A PDF
	// file becomes TIFF fax pages at the start, with Convert.
	Documents map[string]string `json:"documents"`
	// Spool is the folder of the converted PDF files; the worker must
	// be able to read it. Default "/var/spool/dpbx/faxdemand".
	Spool string `json:"spool"`
	converter
	// Profile is the dmodem.conf profile of the fax settings; empty
	// for [general].
	Profile string `json:"profile"`
	// Callback are the prefixes of the numbers that a callback can
	// dial, for example ["1", "+1"]. Empty: no callback. A callback
	// uses the "send" settings: the target, the caller and the tries.
	Callback []string `json:"callback"`
	// Lang is the language of the speech; empty for the default.
	Lang string `json:"lang"`
	// The texts of the voice menu; empty for the defaults.
	Ask     string `json:"ask"`     // ask for the code of the document
	Invalid string `json:"invalid"` // the code is not known
	Start   string `json:"start"`   // the fax starts on this call
	Number  string `json:"number"`  // ask for the fax number (callback)
	Queued  string `json:"queued"`  // the fax goes to the number later
	Busy    string `json:"busy"`    // no fax line is free now
}

// The default texts of fax-on-demand.
const (
	demandAsk     = "Enter the number of the document, then push the hash key."
	demandInvalid = "That document number is not known."
	demandStart   = "Push the start key of your fax machine now."
	demandNumber  = "Enter your fax number, then push the hash key."
	demandQueued  = "Thank you. Your fax will come in a few minutes."
	demandBusy    = "No fax line is free now. Please call again later."
	demandNoCall  = "That fax number cannot get a fax from this service."
)

// validate checks the documents and sets the defaults.
func (c *FaxDemandConfig) validate() error {
	if len(c.Documents) == 0 {
		return errors.New("demand: no documents")
	}
	for code, file := range c.Documents {
		if code == "" || strings.Trim(code, "0123456789") != "" || len(code) > 10 {
			return fmt.Errorf("demand: the code %q is not 1 to 10 digits", code)
		}
		if strings.ContainsAny(file, " &") {
			return fmt.Errorf("demand: the path %q has a space or &", file)
		}
	}
	if c.Spool == "" {
		c.Spool = "/var/spool/dpbx/faxdemand"
	}
	c.defaults()
	texts := []struct {
		p   *string
		def string
	}{{&c.Ask, demandAsk}, {&c.Invalid, demandInvalid}, {&c.Start, demandStart}, {&c.Number, demandNumber}, {&c.Queued, demandQueued}, {&c.Busy, demandBusy}}
	for _, t := range texts {
		if *t.p == "" {
			*t.p = t.def
		}
	}
	return nil
}

// demandDoc is one document of fax-on-demand.
type demandDoc struct {
	file  string // the TIFF file that the worker sends
	stats module.FaxDocument
}

// faxDemand is the library of fax-on-demand.
type faxDemand struct {
	cfg    *FaxDemandConfig
	maxLen int // the longest code

	mu   sync.Mutex
	docs map[string]*demandDoc
}

// startFaxDemand prepares the documents: it converts each PDF file to
// a TIFF file in the spool, and checks that each TIFF file can be read.
//
//   - cfg: the checked settings.
func (a *App) startFaxDemand(cfg *FaxDemandConfig) error {
	if a.speaker == nil {
		return errors.New("app.worker: fax demand: the host has no speech engine")
	}
	d := &faxDemand{cfg: cfg, docs: make(map[string]*demandDoc)}
	for _, code := range slices.Sorted(maps.Keys(cfg.Documents)) {
		file := cfg.Documents[code]
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("app.worker: fax demand: %w", err)
		}
		tif := file
		switch sniffKind(data) {
		case "pdf":
			if err := os.MkdirAll(cfg.Spool, 0o750); err != nil {
				return err
			}
			tif = filepath.Join(cfg.Spool, "doc-"+code+".tif")
			if err := cfg.toTIFF(file, tif, a.log); err != nil {
				return fmt.Errorf("app.worker: fax demand: %s: %w", file, err)
			}
		case "tif":
		default:
			return fmt.Errorf("app.worker: fax demand: %s is not a PDF or TIFF file", file)
		}
		d.docs[code] = &demandDoc{file: tif, stats: module.FaxDocument{Code: code, Name: filepath.Base(file)}}
		d.maxLen = max(d.maxLen, len(code))
	}
	a.demand = d
	return nil
}

// FaxDocuments returns the documents of fax-on-demand, in the order of
// their codes, with their counts.
func (a *App) FaxDocuments() []module.FaxDocument {
	d := a.demand
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]module.FaxDocument, 0, len(d.docs))
	for _, code := range slices.Sorted(maps.Keys(d.docs)) {
		out = append(out, d.docs[code].stats)
	}
	return out
}

// count adds one to a count of a document.
//
//   - fn: changes the counts.
func (d *faxDemand) count(doc *demandDoc, fn func(s *module.FaxDocument)) {
	d.mu.Lock()
	fn(&doc.stats)
	d.mu.Unlock()
}

// result counts the end of a fax of a document.
func (d *faxDemand) result(doc *demandDoc, sent bool) {
	d.count(doc, func(s *module.FaxDocument) {
		if sent {
			s.Sent++
		} else {
			s.Failed++
		}
	})
}

// callbackAllowed tells if a callback can dial a number: it must start
// with one of the Callback prefixes.
func (d *faxDemand) callbackAllowed(number string) bool {
	return slices.ContainsFunc(d.cfg.Callback, func(p string) bool { return strings.HasPrefix(number, p) })
}

// demandCall is the voice part of one fax-on-demand call.
type demandCall struct {
	a    *App
	d    *faxDemand
	p    *tone.Player
	keys *dtmf.Reader
}

// say plays a text.
func (c *demandCall) say(ctx context.Context, text string) error {
	src, err := prompt.Phrase(ctx, c.a.prompts, c.a.speaker, c.d.cfg.Lang, nil, text, c.a.log)
	if err != nil {
		return err
	}
	return c.p.Play(ctx, tone.Concat(src, tone.Silence(300*time.Millisecond)), 0)
}

// ask says a text and reads keys up to "#", up to three times. It
// returns "" if the caller keys nothing, or if check refuses each
// entry.
//
//   - text: the question.
//   - most: the most keys.
//   - check: returns "" for a good entry, or the text to say.
func (c *demandCall) ask(ctx context.Context, text string, most int, check func(string) string) (string, error) {
	entry := prompt.Entry{Max: most, End: '#', Wait: 8 * time.Second, Between: 5 * time.Second}
	for range 3 {
		src, err := prompt.Phrase(ctx, c.a.prompts, c.a.speaker, c.d.cfg.Lang, nil, text, c.a.log)
		if err != nil {
			return "", err
		}
		got, err := prompt.Ask(ctx, c.p, c.keys, src, entry)
		if errors.Is(err, dtmf.ErrTimeout) || (err == nil && got == "") {
			continue
		}
		if err != nil {
			return "", err
		}
		problem := check(got)
		if problem == "" {
			return got, nil
		}
		if err := c.say(ctx, problem); err != nil {
			return "", err
		}
	}
	return "", nil
}

// faxDemandCall runs fax-on-demand on a call: the voice menu, then the
// fax on the call, or a callback.
//
//   - call: the call, not answered.
//   - args: "callback" sends the fax to a number that the caller keys.
func (a *App) faxDemandCall(ctx context.Context, call module.Call, args []string) error {
	d := a.demand
	if d == nil {
		return errors.New(`app.worker: faxdemand: the "fax" object has no "demand"`)
	}
	callback := slices.Contains(args, "callback")
	if callback && (a.faxOut == nil || len(d.cfg.Callback) == 0) {
		return errors.New(`app.worker: faxdemand callback: set "send" and the "callback" prefixes`)
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	c := &demandCall{a: a, d: d, p: tone.NewPlayer(call.Media()), keys: dtmf.NewReader(ctx, call.Media())}
	defer c.keys.Stop()
	// One key more than the longest code: "#" ends a full code, and
	// the "#" does not stay for the next question.
	code, err := c.ask(ctx, d.cfg.Ask, d.maxLen+1, func(k string) string {
		if _, ok := d.docs[k]; ok {
			return ""
		}
		return d.cfg.Invalid
	})
	if err != nil || code == "" {
		return errors.Join(err, call.Hangup(ctx, 16))
	}
	doc := d.docs[code]
	d.count(doc, func(s *module.FaxDocument) { s.Asked++ })
	caller := call.Caller()
	a.log.Info("app.worker: fax demand", "caller", caller.User, "code", code, "callback", callback)
	if callback {
		return a.demandCallback(ctx, c, call, doc)
	}

	w, err := a.pick("faxsend")
	if err != nil {
		d.result(doc, false)
		return errors.Join(c.say(ctx, d.cfg.Busy), call.Hangup(ctx, 34))
	}
	if err := c.say(ctx, d.cfg.Start); err != nil {
		return err
	}
	c.keys.Stop() // the worker reads the media now
	if err := call.SetMode(media.ModeData); err != nil {
		return err
	}
	open := bus.Open{App: "faxsend", Args: strings.TrimSpace(doc.file + " " + d.cfg.Profile),
		Caller: caller.User, CallerName: caller.Name, Dialled: module.Dialled(ctx)}
	stats, err := a.connect(ctx, w, call.Media(), open)
	r := parseFax(stats)
	sent := r.result == "NO_ERROR"
	d.result(doc, sent)
	a.log.Info("app.worker: fax demand done", "caller", caller.User, "code", code, "result", r.result, "pages", r.pages)
	return err
}

// demandCallback asks for the fax number and queues the fax to it,
// with the "send" settings.
func (a *App) demandCallback(ctx context.Context, c *demandCall, call module.Call, doc *demandDoc) error {
	d := c.d
	got, err := c.ask(ctx, d.cfg.Number, maxNumberLen, func(k string) string {
		if n := cleanNumber(k); n != "" && d.callbackAllowed(n) {
			return ""
		}
		return demandNoCall
	})
	if err != nil || got == "" {
		d.result(doc, false)
		return errors.Join(err, call.Hangup(ctx, 16))
	}
	job := &faxJob{number: cleanNumber(got), files: []string{doc.file}, done: func(sent bool) { d.result(doc, sent) }}
	a.faxOut.start(job, "demand", call.Caller().User)
	return errors.Join(c.say(ctx, d.cfg.Queued), call.Hangup(ctx, 16))
}
