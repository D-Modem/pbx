// Package callme is the "call me" web form of D-PBX. A visitor of a
// web site keys a phone number. D-PBX calls that number and, when the
// visitor answers, routes the call to a number of the dialplan, for
// example a queue. The form is public: limits on each address, on each
// number and on the calls at a time stop abuse.
package callme

import (
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/guard"
)

// Config is the "callme" object of the configuration file.
type Config struct {
	// Addr is the listen address; default ":8095".
	Addr string `json:"addr"`
	// Network is the network (from "networks") to listen on. dpbx
	// puts its address in Addr and keeps the port of Addr.
	Network string `json:"network"`
	// Target is what D-PBX dials; "{number}" is the number of the
	// visitor. For example "sip:{number}@pstn".
	Target string `json:"target"`
	// Exten is the number of the dialplan that the answered call goes
	// to, for example a queue.
	Exten string `json:"exten"`
	// Context is the dialplan context of Exten; default "local".
	Context string `json:"context"`
	// Caller is the user of the calls, for the call records and the
	// toll fraud policy; default "callme".
	Caller string `json:"caller"`
	// Numbers is a regular expression that a number must match, after
	// D-PBX removes spaces, dashes, dots and brackets. Default
	// `^\+?[0-9]{7,15}$`.
	Numbers string `json:"numbers"`
	// Origins are the web sites that can send the form with
	// JavaScript or show it in a frame, for example
	// "https://www.example.com". Empty: only the page of D-PBX.
	Origins []string `json:"origins"`
	// Title is the heading of the page; default "Call me".
	Title string `json:"title"`
	// Ring is the seconds that the phone of the visitor rings;
	// default 30.
	Ring int `json:"ring"`
	// PerHour is the most requests in one hour from one address;
	// default 5.
	PerHour int `json:"per_hour"`
	// MaxCalls is the most calls at a time; default 5.
	MaxCalls int `json:"max_calls"`
}

// Originator dials a target and, when it answers, routes the leg to a
// number of the dialplan (core.Switch.Originate).
type Originator func(target, dest string, caller guard.Caller, ring time.Duration) (string, <-chan error, error)

// numberGap is the time between two calls to one number.
const numberGap = 10 * time.Minute

// Server is the HTTP server of the form.
type Server struct {
	cfg     Config
	numbers *regexp.Regexp
	dial    Originator
	log     *slog.Logger
	now     func() time.Time // time.Now; tests change it
	page    *template.Template

	byAddr   *window // requests of each address in the last hour
	byNumber *window // calls to each number in the last numberGap
	calls    chan struct{}
	wg       sync.WaitGroup
}

//go:embed page.html
var files embed.FS

// New checks the configuration and makes the server.
//
//   - dial: places the calls.
func New(cfg Config, dial Originator, log *slog.Logger) (*Server, error) {
	if !strings.Contains(cfg.Target, "{number}") || !strings.Contains(cfg.Target, ":") {
		return nil, errors.New(`callme: "target" needs "{number}", for example "sip:{number}@pstn"`)
	}
	if cfg.Exten == "" {
		return nil, errors.New(`callme: "exten" is necessary: the number that the answered call goes to`)
	}
	if cfg.Ring < 0 || cfg.PerHour < 0 || cfg.MaxCalls < 0 {
		return nil, errors.New("callme: a negative number")
	}
	cfg.Addr = cmp.Or(cfg.Addr, ":8095")
	cfg.Context = cmp.Or(cfg.Context, core.ContextLocal)
	cfg.Caller = cmp.Or(cfg.Caller, "callme")
	cfg.Numbers = cmp.Or(cfg.Numbers, `^\+?[0-9]{7,15}$`)
	cfg.Title = cmp.Or(cfg.Title, "Call me")
	cfg.Ring = cmp.Or(cfg.Ring, 30)
	cfg.PerHour = cmp.Or(cfg.PerHour, 5)
	cfg.MaxCalls = cmp.Or(cfg.MaxCalls, 5)
	re, err := regexp.Compile(cfg.Numbers)
	if err != nil {
		return nil, fmt.Errorf("callme: numbers: %w", err)
	}
	for _, o := range cfg.Origins {
		if !strings.HasPrefix(o, "https://") && !strings.HasPrefix(o, "http://") {
			return nil, fmt.Errorf("callme: origin %q: use the form https://www.example.com", o)
		}
	}
	page, err := template.ParseFS(files, "page.html")
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Server{cfg: cfg, numbers: re, dial: dial, log: log, now: time.Now, page: page,
		byAddr: newWindow(), byNumber: newWindow(), calls: make(chan struct{}, cfg.MaxCalls)}, nil
}

// Addr returns the listen address.
func (s *Server) Addr() string { return s.cfg.Addr }

// refusal is a refused request. Its text is for the visitor.
type refusal string

func (r refusal) Error() string { return string(r) }

// The refused requests.
const (
	errNumber refusal = "That is not a phone number that we can call."
	errLimit  refusal = "Too many requests. Please try again later."
	errBusy   refusal = "All lines are busy. Please try again in some minutes."
	errAgain  refusal = "We called this number a short time ago. Please try again later."
)

// textOK is the answer to a good request.
const textOK = "Thank you. We will call you now."

// ServeHTTP serves the page (GET /) and the requests (POST /call).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.headers(w, r)
	switch {
	case r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.render(w, http.StatusOK, "", false)
	case r.URL.Path == "/call" && r.Method == http.MethodOptions:
		w.WriteHeader(http.StatusNoContent) // a CORS preflight
	case r.URL.Path == "/call" && r.Method == http.MethodPost:
		s.request(w, r)
	default:
		http.NotFound(w, r)
	}
}

// headers sets the security headers, and the CORS headers for an
// origin in Origins.
func (s *Server) headers(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	ancestors := "'none'"
	if len(s.cfg.Origins) > 0 {
		ancestors = strings.Join(s.cfg.Origins, " ")
	}
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors "+ancestors)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if o := r.Header.Get("Origin"); o != "" && slices.Contains(s.cfg.Origins, o) {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Methods", "POST")
		h.Set("Access-Control-Allow-Headers", "Content-Type")
		h.Set("Vary", "Origin")
	}
}

// request answers POST /call. The body is a form or JSON with
// "number". A JSON request gets a JSON answer: {"ok": true} or
// {"error": "..."}.
func (s *Server) request(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	asJSON := strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	var number string
	if asJSON {
		var body struct {
			Number string `json:"number"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			s.render(w, http.StatusBadRequest, errNumber.Error(), true)
			return
		}
		number = body.Number
	} else {
		number = r.PostFormValue("number")
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	status, err := http.StatusAccepted, s.start(ip, number)
	switch {
	case err == errNumber:
		status = http.StatusBadRequest
	case err != nil:
		status = http.StatusTooManyRequests
	}
	msg := textOK
	if err != nil {
		msg = err.Error()
	}
	s.render(w, status, msg, asJSON)
}

// start checks a request and starts the call. The call runs after
// start returns.
//
//   - ip: the address of the visitor.
//   - number: the number as the visitor keyed it.
func (s *Server) start(ip, number string) error {
	now := s.now()
	if !s.byAddr.allow(ip, s.cfg.PerHour, time.Hour, now) {
		return errLimit
	}
	number = Clean(number)
	if !s.numbers.MatchString(number) {
		return errNumber
	}
	select {
	case s.calls <- struct{}{}:
	default:
		return errBusy
	}
	if !s.byNumber.allow(number, 1, numberGap, now) {
		<-s.calls
		return errAgain
	}
	s.log.Info("callme: request", "number", number, "ip", ip)
	s.wg.Go(func() {
		defer func() { <-s.calls }()
		target := strings.ReplaceAll(s.cfg.Target, "{number}", number)
		caller := guard.Caller{User: s.cfg.Caller, Name: "Web " + number, Authenticated: true, Context: s.cfg.Context}
		_, done, err := s.dial(target, s.cfg.Exten, caller, time.Duration(s.cfg.Ring)*time.Second)
		if err != nil {
			s.log.Info("callme: no answer", "number", number, "err", err)
			return
		}
		<-done // the line counts until the call ends
	})
	return nil
}

// Clean removes the spaces, dashes, dots and brackets of a number.
func Clean(number string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" -.()\t", r) {
			return -1
		}
		return r
	}, strings.TrimSpace(number))
}

// render writes the page, or the JSON answer.
//
//   - msg: the text of the result; empty for the form only.
//   - asJSON: write JSON in place of the page.
func (s *Server) render(w http.ResponseWriter, status int, msg string, asJSON bool) {
	if asJSON {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusAccepted {
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		} else {
			json.NewEncoder(w).Encode(map[string]string{"error": msg})
		}
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	s.page.Execute(w, map[string]any{"Title": s.cfg.Title, "Msg": msg, "OK": status == http.StatusAccepted})
}

// Serve serves the form on l until ctx ends, then waits for the calls
// that run.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	go s.prune(ctx)
	s.log.Info("callme: ready", "addr", l.Addr().String())
	err := srv.Serve(l)
	s.wg.Wait()
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// prune removes old entries of the limits each 10 minutes.
func (s *Server) prune(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := s.now()
			s.byAddr.prune(now.Add(-time.Hour))
			s.byNumber.prune(now.Add(-numberGap))
		}
	}
}

// window counts the events of each key in a sliding time window.
type window struct {
	mu     sync.Mutex
	events map[string][]time.Time
}

func newWindow() *window { return &window{events: map[string][]time.Time{}} }

// allow adds an event for key if the key has less than max events in
// the last period, and tells if it added it.
func (w *window) allow(key string, max int, period time.Duration, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	from := now.Add(-period)
	ev := slices.DeleteFunc(w.events[key], func(t time.Time) bool { return !t.After(from) })
	if len(ev) >= max {
		w.events[key] = ev
		return false
	}
	w.events[key] = append(ev, now)
	return true
}

// prune removes the events before a time, and the keys with no events.
func (w *window) prune(before time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, ev := range w.events {
		if ev = slices.DeleteFunc(ev, func(t time.Time) bool { return t.Before(before) }); len(ev) == 0 {
			delete(w.events, k)
		} else {
			w.events[k] = ev
		}
	}
}
