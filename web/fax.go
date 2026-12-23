package web

import (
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
	Number string             // the number of the form, after an error
	Faxes  []module.FaxStatus // the last faxes, newest first
}

// faxPage shows the upload form and the last faxes. The page loads again
// every 10 seconds while a fax waits or goes.
func (s *Server) faxPage(w http.ResponseWriter, r *http.Request) {
	s.renderFax(w, r, "", r.URL.Query().Get("sent"), "")
}

// renderFax shows the fax page.
//
//   - problem: an error to show; "" for none.
//   - sent: the ID of a fax that was queued; "" for none.
//   - number: the number to put back in the form.
func (s *Server) renderFax(w http.ResponseWriter, r *http.Request, problem, sent, number string) {
	v := faxView{Number: number}
	if s.deps.Faxes != nil {
		v.Faxes = s.deps.Faxes()
	}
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
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := readUpload(fh)
		if err != nil {
			s.renderFax(w, r, "The file "+fh.Filename+" could not be read.", "", number)
			return
		}
		u.Files = append(u.Files, f)
	}
	id, err := s.deps.SendFax(u)
	if err != nil {
		s.renderFax(w, r, "The fax was not sent: "+err.Error()+".", "", number)
		return
	}
	http.Redirect(w, r, "/fax?sent="+url.QueryEscape(id), http.StatusSeeOther)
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
