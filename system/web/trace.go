package web

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/protocol/pcap"
	"github.com/D-Modem/pbx/protocol/siptrace"
	"github.com/D-Modem/pbx/system/capture"
)

// traceRoutes registers the SIP trace and the capture pages.
func (s *Server) traceRoutes() {
	if s.deps.SIPTrace != nil {
		s.mux.HandleFunc("GET /sip-trace", s.auth(s.traceList))
		s.mux.HandleFunc("GET /sip-trace/{id}", s.auth(s.traceLadder))
		s.mux.HandleFunc("GET /sip-trace/{id}/pcap", s.auth(s.tracePCAP))
	}
	if s.deps.Captures != nil {
		s.mux.HandleFunc("GET /captures", s.auth(s.captureList))
		s.mux.HandleFunc("POST /captures", s.auth(s.captureStart))
		s.mux.HandleFunc("POST /captures/{id}/stop", s.auth(s.captureStop))
		s.mux.HandleFunc("POST /captures/{id}/delete", s.auth(s.captureDelete))
		s.mux.HandleFunc("GET /captures/{file}", s.auth(s.captureFile))
	}
}

// traceListView is the data of the SIP trace page.
type traceListView struct {
	Query    string
	Dialogs  []siptrace.Dialog
	Captures bool // the GUI has the capture pages
}

// traceList shows the last SIP dialogs, the newest first. The query q
// keeps the dialogs whose Call-ID, users or address contain it.
func (s *Server) traceList(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var match func(siptrace.Dialog) bool
	if q != "" {
		match = func(d siptrace.Dialog) bool {
			return strings.Contains(d.CallID, q) || strings.Contains(d.From, q) || strings.Contains(d.To, q) ||
				strings.Contains(d.Remote.String(), q)
		}
	}
	v := traceListView{Query: q, Dialogs: s.deps.SIPTrace.Dialogs(match, 200), Captures: s.deps.Captures != nil}
	s.render(w, r, "sip-trace", page{Title: "SIP trace", Item: v})
}

// The geometry of a ladder in the SVG, in pixels.
const (
	ladderCol    = 190 // the distance between two columns
	ladderRow    = 28  // the distance between two arrows
	ladderTop    = 50  // the space for the names of the columns
	ladderMargin = 100 // the space left of the first column
)

// ladderView is the data of a call ladder page.
type ladderView struct {
	IDs      []string // the Call-IDs on the ladder
	Width    int
	Height   int
	Columns  []ladderColumn
	Arrows   []ladderArrow
	Messages []ladderMessage
	PCAP     string     // the link of the pcap file
	Near     []nearCall // other dialogs at the same time, to add to the ladder
	Captures bool
}

// nearCall is a dialog that a link adds to the ladder.
type nearCall struct {
	siptrace.Dialog
	Href string
}

// ladderLink returns the link of the ladder of Call-IDs.
//
//   - ids: the Call-IDs; the first is the path.
//   - suffix: a path after the Call-ID, for example "/pcap".
func ladderLink(ids []string, suffix string) string {
	q := url.Values{"also": ids[1:]}
	link := "/sip-trace/" + url.PathEscape(ids[0]) + suffix
	if len(ids) > 1 {
		link += "?" + q.Encode()
	}
	return link
}

// ladderColumn is one address on the ladder.
type ladderColumn struct {
	X    int
	Name string
	PBX  bool
}

// ladderArrow is one message on the ladder.
type ladderArrow struct {
	N            int // the number of the message, from 1, for the link to its text
	X1, X2, Y    int
	TextX        int
	Label, Class string // the class is "req", "prov", "ok" or "err"
	At           string // the time after the first message
}

// ladderMessage is the text of one message.
type ladderMessage struct {
	N     int
	Time  time.Time
	Dir   string // for example "192.0.2.10:5060 → D-PBX (UDP)"
	Label string
	Raw   string
}

// traceLadder shows the call ladder and the messages of a Call-ID. The
// query "also" adds more Call-IDs, for example the other leg of a call.
func (s *Server) traceLadder(w http.ResponseWriter, r *http.Request) {
	ids := traceIDs(r)
	msgs := s.deps.SIPTrace.Messages(ids...)
	if len(msgs) == 0 {
		http.Error(w, "no SIP messages for this call: they are too old or the Call-ID is wrong", http.StatusNotFound)
		return
	}
	l := siptrace.MakeLadder(msgs)
	v := ladderView{IDs: ids, Width: ladderMargin + ladderCol*(len(l.Columns)-1) + ladderMargin,
		Height: ladderTop + ladderRow*len(l.Arrows) + 20, Captures: s.deps.Captures != nil}
	for i, c := range l.Columns {
		v.Columns = append(v.Columns, ladderColumn{X: ladderMargin + ladderCol*i, Name: c, PBX: c == siptrace.PBX})
	}
	for i, a := range l.Arrows {
		x1, x2 := v.Columns[a.From].X, v.Columns[a.To].X
		v.Arrows = append(v.Arrows, ladderArrow{N: i + 1, X1: x1, X2: x2, Y: ladderTop + ladderRow*i + 14, TextX: (x1 + x2) / 2,
			Label: a.Label, Class: arrowClass(a.Status), At: fmt.Sprintf("%.3f", a.At.Seconds())})
		m := msgs[i]
		dir := m.Remote.String() + " → " + siptrace.PBX
		if m.Out {
			dir = siptrace.PBX + " → " + m.Remote.String()
		}
		v.Messages = append(v.Messages, ladderMessage{N: i + 1, Time: m.Time, Dir: dir + " (" + m.Transport + ")", Label: a.Label, Raw: string(m.Raw)})
	}
	// The dialogs that overlap this one, for the other legs.
	start, end := msgs[0].Time.Add(-5*time.Second), msgs[len(msgs)-1].Time.Add(5*time.Second)
	near := s.deps.SIPTrace.Dialogs(func(d siptrace.Dialog) bool {
		return !slices.Contains(ids, d.CallID) && d.Method == "INVITE" && !d.Start.After(end) && !d.Last.Before(start)
	}, 10)
	for _, d := range near {
		v.Near = append(v.Near, nearCall{Dialog: d, Href: ladderLink(append(slices.Clone(ids), d.CallID), "")})
	}
	v.PCAP = ladderLink(ids, "/pcap")
	s.render(w, r, "sip-ladder", page{Title: "SIP trace", Item: v})
}

// traceIDs returns the Call-ID of the path and the Call-IDs of "also".
func traceIDs(r *http.Request) []string {
	ids := []string{r.PathValue("id")}
	for _, id := range r.URL.Query()["also"] {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// arrowClass returns the class of an arrow: its color.
func arrowClass(status int) string {
	switch {
	case status == 0:
		return "req"
	case status < 200:
		return "prov"
	case status < 300:
		return "ok"
	}
	return "err"
}

// tracePCAP downloads the SIP messages of the ladder as a pcap file.
func (s *Server) tracePCAP(w http.ResponseWriter, r *http.Request) {
	ids := traceIDs(r)
	msgs := s.deps.SIPTrace.Messages(ids...)
	if len(msgs) == 0 {
		http.NotFound(w, r)
		return
	}
	var b bytes.Buffer
	pw, err := pcap.NewWriter(&b)
	if err == nil {
		err = siptrace.WritePCAP(pw, msgs)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	download(w, "sip-"+safeName(ids[0])+".pcap", "application/vnd.tcpdump.pcap")
	w.Write(b.Bytes())
}

// download sets the headers of a file download.
func download(w http.ResponseWriter, name, ctype string) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
}

// safeName keeps the letters, the digits, "-" and "." of a name for a
// file name, at most 40 of them.
func safeName(s string) string {
	b := []byte(s)
	b = slices.DeleteFunc(b, func(c byte) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.')
	})
	return string(b[:min(len(b), 40)])
}

// captureView is the data of the captures page.
type captureView struct {
	Captures []capture.Info
	Filter   capture.Filter // the filter of the form, from the query
}

// captureList shows the captures and the form that starts one. The
// query can fill the filter of the form: call_id, user and addr.
func (s *Server) captureList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v := captureView{Captures: s.deps.Captures.List(), Filter: capture.Filter{CallID: q.Get("call_id"), User: q.Get("user")}}
	v.Filter.Addr, _ = netip.ParseAddr(q.Get("addr"))
	refresh := 0
	for _, c := range v.Captures {
		if c.Running {
			refresh = 10
		}
	}
	s.render(w, r, "captures", page{Title: "Captures", Item: v, Refresh: refresh, Notice: notices[q.Get("done")], Error: q.Get("error")})
}

// captureStart starts a capture from the form.
func (s *Server) captureStart(w http.ResponseWriter, r *http.Request) {
	f := capture.Filter{CallID: strings.TrimSpace(r.FormValue("call_id")), User: strings.TrimSpace(r.FormValue("user"))}
	var err error
	if a := strings.TrimSpace(r.FormValue("addr")); a != "" {
		if f.Addr, err = netip.ParseAddr(a); err != nil {
			err = errors.New("the address is not an IP address")
		}
	}
	minutes, _ := strconv.ParseFloat(r.FormValue("minutes"), 64)
	mb, _ := strconv.ParseInt(r.FormValue("mb"), 10, 64)
	if err == nil {
		user, _, _ := s.sess.user(r)
		_, err = s.deps.Captures.Start(f, time.Duration(minutes*float64(time.Minute)), mb<<20, user)
	}
	if err != nil {
		http.Redirect(w, r, "/captures?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/captures?done=capture-started", http.StatusSeeOther)
}

// captureStop stops a running capture.
func (s *Server) captureStop(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Captures.Stop(r.PathValue("id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/captures?done=capture-stopped", http.StatusSeeOther)
}

// captureDelete deletes the files of a stopped capture.
func (s *Server) captureDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Captures.Delete(r.PathValue("id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/captures?done=capture-deleted", http.StatusSeeOther)
}

// captureFile downloads a capture: "<id>.pcap" is the file, and
// "<id>.wav" is its G.711 audio.
func (s *Server) captureFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	id, ext, _ := strings.Cut(name, ".")
	f, err := s.deps.Captures.Open(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	switch ext {
	case "pcap":
		download(w, "capture-"+safeName(id)+".pcap", "application/vnd.tcpdump.pcap")
		io.Copy(w, f)
	case "wav":
		var b bytes.Buffer
		if err := capture.Audio(&b, f); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(b.Bytes())
	default:
		http.NotFound(w, r)
	}
}
