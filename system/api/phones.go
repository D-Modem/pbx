package api

import (
	"errors"
	"net/http"
	"slices"

	"github.com/D-Modem/pbx/service/phonectl"
)

// PhoneControl controls the calls of the desk phones.
type PhoneControl = phonectl.Control

// phoneAction answers POST /api/v1/phones/{user}/{action}: it presses
// a key on the desk phone of a user. The action "text" shows the text
// of the body {"text": "..."} on the phone.
func (s *Server) phoneAction(w http.ResponseWriter, r *http.Request) {
	if s.deps.Phones == nil {
		notImplemented(w)
		return
	}
	user, action := r.PathValue("user"), r.PathValue("action")
	var err error
	switch {
	case action == "text":
		var body struct {
			Text string `json:"text"`
		}
		if !decodeBody(w, r, &body) {
			return
		}
		if body.Text == "" {
			writeError(w, http.StatusBadRequest, "no text")
			return
		}
		err = s.deps.Phones.Text(r.Context(), user, body.Text)
	case slices.Contains(phonectl.Actions, action):
		err = s.deps.Phones.Do(r.Context(), user, action)
	default:
		writeError(w, http.StatusNotFound, "no such action")
		return
	}
	switch {
	case errors.Is(err, phonectl.ErrNotSupported):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
