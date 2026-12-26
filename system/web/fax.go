package web

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/D-Modem/pbx/module"
)

// maxFaxUpload is the largest upload of the fax page, all files and the
// form together.
const maxFaxUpload = 32 << 20

// faxRoutes registers the fax page, if D-PBX can send faxes.
func (s *Server) faxRoutes() {
	if s.deps.SendFax == nil {
		return
	}
	s.mux.HandleFunc("GET /fax", s.auth(s.faxPage))
	s.mux.HandleFunc("POST /fax", limitBody(maxFaxUpload, s.auth(s.sendFax)))
	if s.deps.Broadcasts != nil {
		s.mux.HandleFunc("POST /fax/broadcast", limitBody(maxFaxUpload, s.auth(s.sendBroadcast)))
		s.mux.HandleFunc("GET /fax/broadcast/{id}", s.auth(s.broadcastPage))
		s.mux.HandleFunc("GET /fax/broadcast/{id}/csv", s.auth(s.broadcastCSV))
	}
}

// FaxBroadcaster sends one document to a list of fax numbers and keeps
// the state of the last broadcasts.
type FaxBroadcaster interface {
	// SendFaxBroadcast queues the faxes and returns the ID of the
	// broadcast.
	SendFaxBroadcast(b module.FaxBroadcast) (string, error)
	// FaxBroadcasts returns the last broadcasts, newest first, without
	// their faxes.
	FaxBroadcasts() []module.FaxBroadcastStatus
	// FaxBroadcast returns one broadcast with its faxes, and false for
	// an unknown ID.
	FaxBroadcast(id string) (module.FaxBroadcastStatus, bool)
}

// limitBody refuses a request body larger than n bytes. It wraps the
// handler before auth, which reads the form.
//
//   - n: the largest body in bytes.
//   - next: the handler.
func limitBody(n int64, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, n)
		next(w, r)
	}
}

// faxView is the data of the fax page.
type faxView struct {
	Number     string                      // the number of the form, after an error
	Numbers    string                      // the list of the broadcast form, after an error
	Faxes      []module.FaxStatus          // the last faxes, newest first
	Broadcast  bool                        // the page has the broadcast form
	Broadcasts []module.FaxBroadcastStatus // the last broadcasts, newest first
	Documents  []module.FaxDocument        // the documents of fax-on-demand
}

// faxPage shows the upload form and the last faxes. The page loads again
// every 10 seconds while a fax waits or goes.
func (s *Server) faxPage(w http.ResponseWriter, r *http.Request) {
	s.renderFax(w, r, "", r.URL.Query().Get("sent"), "")
}

// faxView returns the data of the fax page.
func (s *Server) faxView() faxView {
	var v faxView
	if s.deps.Faxes != nil {
		v.Faxes = s.deps.Faxes()
	}
	if b := s.deps.Broadcasts; b != nil {
		v.Broadcast, v.Broadcasts = true, b.FaxBroadcasts()
	}
	if s.deps.FaxDocuments != nil {
		v.Documents = s.deps.FaxDocuments()
	}
	return v
}

// renderFax shows the fax page.
//
//   - problem: an error to show; "" for none.
//   - sent: the ID of a fax that was queued; "" for none.
//   - number: the number to put back in the form.
func (s *Server) renderFax(w http.ResponseWriter, r *http.Request, problem, sent, number string) {
	v := s.faxView()
	v.Number = number
	s.renderFaxView(w, r, v, problem, sent)
}

// renderFaxView shows the fax page with its data.
//
//   - v: the data, with the form values after an error.
//   - problem: an error to show; "" for none.
//   - sent: the ID of a fax or a broadcast that was queued; "" for none.
func (s *Server) renderFaxView(w http.ResponseWriter, r *http.Request, v faxView, problem, sent string) {
	p := page{Title: "Fax", Error: problem, Status: v}
	if sent != "" {
		p.Notice = "The fax is in the queue. Its state shows below."
	}
	for _, f := range v.Faxes {
		if f.State == module.FaxQueued || f.State == module.FaxSending {
			p.Refresh = 10
			break
		}
	}
	for _, b := range v.Broadcasts {
		if !b.Done {
			p.Refresh = 10
			break
		}
	}
	if problem != "" {
		w.WriteHeader(http.StatusBadRequest)
	}
	s.render(w, r, "fax", p)
}

// sendFax reads the upload form and queues the fax.
func (s *Server) sendFax(w http.ResponseWriter, r *http.Request) {
	number := r.PostFormValue("number") // also parses the multipart form
	if r.MultipartForm == nil {
		s.renderFax(w, r, "The upload is not valid, or larger than 32 MB.", "", number)
		return
	}
	defer r.MultipartForm.RemoveAll()
	user, _, _ := s.sess.user(r)
	u := module.FaxUpload{Number: number, By: user, Notify: r.PostFormValue("notify")}
	files, err := readUploads(r.MultipartForm)
	if err != nil {
		s.renderFax(w, r, err.Error(), "", number)
		return
	}
	u.Files = files
	id, err := s.deps.SendFax(u)
	if err != nil {
		s.renderFax(w, r, "The fax was not sent: "+err.Error()+".", "", number)
		return
	}
	http.Redirect(w, r, "/fax?sent="+url.QueryEscape(id), http.StatusSeeOther)
}

// sendBroadcast reads the broadcast form and queues the faxes.
func (s *Server) sendBroadcast(w http.ResponseWriter, r *http.Request) {
	numbers := r.PostFormValue("numbers") // also parses the multipart form
	v := s.faxView()
	v.Numbers = numbers
	if r.MultipartForm == nil {
		s.renderFaxView(w, r, v, "The upload is not valid, or larger than 32 MB.", "")
		return
	}
	defer r.MultipartForm.RemoveAll()
	user, _, _ := s.sess.user(r)
	b := module.FaxBroadcast{Name: r.PostFormValue("name"), Numbers: []string{numbers}, By: user, Notify: r.PostFormValue("notify")}
	files, err := readUploads(r.MultipartForm)
	if err != nil {
		s.renderFaxView(w, r, v, err.Error(), "")
		return
	}
	b.Files = files
	id, err := s.deps.Broadcasts.SendFaxBroadcast(b)
	if err != nil {
		s.renderFaxView(w, r, v, "The broadcast was not queued: "+err.Error()+".", "")
		return
	}
	http.Redirect(w, r, "/fax/broadcast/"+url.PathEscape(id), http.StatusSeeOther)
}

// broadcastPage shows the state of each fax of a broadcast. The page
// loads again every 10 seconds until the broadcast is done.
func (s *Server) broadcastPage(w http.ResponseWriter, r *http.Request) {
	st, ok := s.deps.Broadcasts.FaxBroadcast(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	p := page{Title: "Fax broadcast", Status: st}
	if !st.Done {
		p.Refresh = 10
	}
	s.render(w, r, "fax-broadcast", p)
}

// broadcastCSV sends the report of a broadcast as a CSV file.
func (s *Server) broadcastCSV(w http.ResponseWriter, r *http.Request) {
	st, ok := s.deps.Broadcasts.FaxBroadcast(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+url.PathEscape(st.ID)+`.csv"`)
	w.Write(st.CSV())
}

// readUploads reads the files of the "files" field of a form.
func readUploads(form *multipart.Form) ([]module.FaxFile, error) {
	var out []module.FaxFile
	for _, fh := range form.File["files"] {
		f, err := readUpload(fh)
		if err != nil {
			return nil, errors.New("The file " + fh.Filename + " could not be read.")
		}
		out = append(out, f)
	}
	return out, nil
}

// readUpload reads one uploaded file.
func readUpload(fh *multipart.FileHeader) (module.FaxFile, error) {
	f, err := fh.Open()
	if err != nil {
		return module.FaxFile{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	return module.FaxFile{Name: fh.Filename, Data: data}, err
}
