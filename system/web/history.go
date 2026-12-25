package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/system/store"
)

// historyPage is the number of call records on one page of the history.
const historyPage = 50

// dateForm is the format of the date fields of the history filter.
const dateForm = "2006-01-02"

// historyRoutes registers the call history, if D-PBX writes its call
// records to the store.
func (s *Server) historyRoutes() {
	if !s.deps.History {
		return
	}
	s.mux.HandleFunc("GET /history", s.auth(s.history))
	s.mux.HandleFunc("GET /history/modems", s.auth(s.modemReport))
	s.mux.HandleFunc("GET /history/{id}/recording", s.auth(s.recording))
	if s.deps.Transcripts {
		s.mux.HandleFunc("GET /history/{id}/transcript", s.auth(func(w http.ResponseWriter, r *http.Request) {
			s.sendTranscript(w, r, "")
		}))
	}
}

// historyView is the data of the call history page.
type historyView struct {
	Calls  []store.CallRow
	Filter url.Values // the filter of the form, for the fields and the next page
	Next   string     // the address of the next page; empty on the last page
	Poor   float64    // a MOS under this value shows in red
	// Transcripts tells that the rows have the summaries.
	Transcripts bool
}

// history shows the call records, the newest first, 50 on each page.
// The query has the filter: "from" and "to" (dates, local time, "to"
// included), "number" (a part of the caller, the number or the peer),
// "result" (a disposition) and "before" (the id after the last row of
// the previous page).
func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := page{Title: "History"}
	f, err := historyFilter(q)
	if err != nil {
		p.Error = err.Error()
	}
	f.Limit = historyPage + 1 // one more row tells that a next page exists
	f.Transcripts = s.deps.Transcripts
	rows, err := s.deps.Store.ListCalls(r.Context(), s.deps.Tenant, f)
	if err != nil {
		s.deps.Log.Error("web: history", "err", err)
		p.Error = "The call history is not available: " + err.Error()
	}
	v := historyView{Filter: q, Poor: metrics.PoorMOS, Transcripts: s.deps.Transcripts}
	if len(rows) > historyPage {
		rows = rows[:historyPage]
		next := url.Values{}
		for k, vs := range q {
			next[k] = vs
		}
		next.Set("before", strconv.FormatInt(rows[len(rows)-1].ID, 10))
		v.Next = "/history?" + next.Encode()
	}
	v.Calls = rows
	p.Items = v
	s.render(w, r, "history", p)
}

// historyFilter reads the filter of the history from the query.
//
//   - q: the query of the request.
//
// It returns the filter and an error that names a field that is not
// valid. The filter does not use a field that is not valid.
func historyFilter(q url.Values) (store.CallFilter, error) {
	var f store.CallFilter
	var errs []error
	if v := q.Get("from"); v != "" {
		t, err := time.ParseInLocation(dateForm, v, time.Local)
		if err != nil {
			errs = append(errs, errors.New("the date From is not valid"))
		}
		f.From = t
	}
	if v := q.Get("to"); v != "" {
		t, err := time.ParseInLocation(dateForm, v, time.Local)
		if err != nil {
			errs = append(errs, errors.New("the date To is not valid"))
		} else {
			f.To = t.AddDate(0, 0, 1) // the day of To is included
		}
	}
	f.Number = strings.TrimSpace(q.Get("number"))
	f.Disposition = q.Get("result")
	f.Before, _ = strconv.ParseInt(q.Get("before"), 10, 64)
	return f, errors.Join(errs...)
}

// recording sends the recording of the call record of the path.
func (s *Server) recording(w http.ResponseWriter, r *http.Request) { s.sendRecording(w, r, "") }

// sendRecording sends the recording of the call record "id" of the
// path. The file must be in the folder of the recordings: a changed
// database cannot read other files. "download=1" asks the browser to
// save the file.
//
//   - user: only a call of this user; "" for all.
func (s *Server) sendRecording(w http.ResponseWriter, r *http.Request, user string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path, err := s.deps.Store.CallRecording(r.Context(), s.deps.Tenant, id, user)
	if err != nil || !inside(s.deps.RecordDir, path) {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.deps.Log.Error("web: recording", "id", id, "err", err)
		}
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+filepath.Base(path)+`"`)
	}
	// ServeFile answers range requests: the audio player can seek.
	http.ServeFile(w, r, path)
}

// sendTranscript sends the summary and the transcript of the call
// record "id" of the path, as plain text. "download=1" asks the browser
// to save the file.
//
//   - user: only a call of this user; "" for all.
func (s *Server) sendTranscript(w http.ResponseWriter, r *http.Request, user string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	text, summary, err := s.deps.Store.CallTranscript(r.Context(), s.deps.Tenant, id, user)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.deps.Log.Error("web: transcript", "id", id, "err", err)
		}
		http.NotFound(w, r)
		return
	}
	// Plain text: the words of the callers cannot become HTML.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="call-`+strconv.FormatInt(id, 10)+`-transcript.txt"`)
	}
	if summary != "" {
		io.WriteString(w, "Summary:\n"+summary+"\n\nTranscript:\n")
	}
	io.WriteString(w, text+"\n")
}

// inside tells if a file is in a folder or below it.
//
//   - dir: the folder; empty is no folder, and nothing is inside it.
//   - path: the file.
func inside(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && filepath.IsAbs(path) && rel != "." && filepath.IsLocal(rel)
}
