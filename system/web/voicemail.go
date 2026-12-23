package web

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
)

// Mailboxes is the voicemail store of the voicemail pages.
type Mailboxes interface {
	module.Voicemail
	// Boxes returns the names of all boxes, sorted.
	Boxes() []string
	// Email returns the address of a box; "" for none.
	Email(box string) string
}

// voicemailNotices are the messages of the voicemail pages after a
// change, by the "done" value of the query.
var voicemailNotices = map[string]string{
	"heard":   "The message is marked as heard.",
	"deleted": "The message is deleted.",
}

// voicemailRoutes registers the voicemail pages, if D-PBX has voicemail.
func (s *Server) voicemailRoutes() {
	if s.deps.Voicemail == nil {
		return
	}
	s.mux.HandleFunc("GET /voicemail", s.auth(s.mailboxes))
	s.mux.HandleFunc("GET /voicemail/{box}", s.auth(s.mailbox))
	s.mux.HandleFunc("GET /voicemail/{box}/{id}/audio", s.auth(s.messageAudio))
	s.mux.HandleFunc("POST /voicemail/{box}/{id}/heard", s.auth(s.messageChange("heard")))
	s.mux.HandleFunc("POST /voicemail/{box}/{id}/delete", s.auth(s.messageChange("deleted")))
}

// boxRow is one box on the voicemail page.
type boxRow struct {
	Name     string
	New, Old int
	Email    string
}

// mailboxes shows all boxes with their message counts.
func (s *Server) mailboxes(w http.ResponseWriter, r *http.Request) {
	vm := s.deps.Voicemail
	var rows []boxRow
	for _, b := range vm.Boxes() {
		n, o := vm.Counts(b)
		rows = append(rows, boxRow{Name: b, New: n, Old: o, Email: vm.Email(b)})
	}
	s.render(w, r, "voicemail", page{Title: "Voicemail", Items: rows})
}

// boxView is the data of the page of one box.
type boxView struct {
	Box      string
	Messages []module.VoicemailMessage
}

// mailbox shows the messages of one box: the new ones first.
func (s *Server) mailbox(w http.ResponseWriter, r *http.Request) {
	box := r.PathValue("box")
	if !s.deps.Voicemail.HasMailbox(box) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	p := page{Title: "Voicemail", Notice: voicemailNotices[q.Get("done")], Error: q.Get("error")}
	msgs, err := s.deps.Voicemail.Messages(box)
	if err != nil {
		s.deps.Log.Error("web: voicemail", "box", box, "err", err)
		p.Error = "The messages are not available: " + err.Error()
	}
	p.Items = boxView{Box: box, Messages: msgs}
	s.render(w, r, "mailbox", p)
}

// messageAudio sends the audio of a message as a WAV file. Listening on
// the web does not mark the message as heard: the user of the box must
// still see it as new on the phone.
func (s *Server) messageAudio(w http.ResponseWriter, r *http.Request) {
	s.sendMessageAudio(w, r, r.PathValue("box"), r.PathValue("id"))
}

// sendMessageAudio sends the audio of a message of a box as a WAV file.
// "download=1" asks the browser to save the file.
func (s *Server) sendMessageAudio(w http.ResponseWriter, r *http.Request, box, id string) {
	audio, err := s.deps.Voicemail.Audio(box, id)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, module.ErrNoVoicemail) {
			s.deps.Log.Warn("web: voicemail audio", "box", box, "id", id, "err", err)
		}
		http.NotFound(w, r)
		return
	}
	var b bytes.Buffer
	if err := wav.Encode(&b, audio, 8000); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+box+"-"+id+`.wav"`)
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b.Bytes()))
}

// messageChange returns the handler that marks a message as heard or
// deletes it, and goes back to the box.
//
//   - done: "heard" or "deleted".
func (s *Server) messageChange(done string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		box := r.PathValue("box")
		user, _, _ := s.sess.user(r)
		query := s.changeMessage(user, box, r.PathValue("id"), done)
		http.Redirect(w, r, "/voicemail/"+url.PathEscape(box)+query, http.StatusSeeOther)
	}
}

// changeMessage marks a message as heard or deletes it, and logs the
// change.
//
//   - by: who makes the change, for the log.
//   - box, id: the message.
//   - done: "heard" or "deleted".
//
// It returns the query of the page after the change: "?done=" or
// "?error=".
func (s *Server) changeMessage(by, box, id, done string) string {
	var err error
	if done == "heard" {
		err = s.deps.Voicemail.MarkOld(box, id)
	} else {
		err = s.deps.Voicemail.Delete(box, id)
	}
	if err != nil {
		s.deps.Log.Warn("web: voicemail change", "user", by, "box", box, "id", id, "err", err)
		return "?error=" + url.QueryEscape("The message was not changed: "+err.Error())
	}
	s.deps.Log.Info("web: voicemail "+done, "user", by, "box", box, "id", id)
	return "?done=" + done
}
