package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
)

// Meet is the SIP channel for the meeting page of the user portal.
type Meet interface {
	// MeetPass makes a one-time SIP password of a user, good for one
	// INVITE for a short time.
	MeetPass(user string) string
}

// MeetConfig is the meeting page of the user portal: a video meeting in
// the browser, at /phone/meet/<room>. The browser calls the number of
// the room with SIP over WebSocket and WebRTC.
type MeetConfig struct {
	// WebSocket is the URL of the SIP WebSocket socket, as the browser
	// sees it, for example "wss://pbx.example.com:8089". Empty: no
	// meeting page.
	WebSocket string `json:"websocket"`
	// TURN are the TURN and STUN servers of the browser, for a browser
	// that cannot send UDP to D-PBX. Empty: the browser uses only its
	// own addresses.
	TURN []ICEServer `json:"turn"`
}

// ICEServer is one STUN or TURN server for the browser, as in the
// RTCIceServer of the WebRTC API.
type ICEServer struct {
	URLs       []string `json:"urls"`                 // for example "turn:turn.example.com:3478"
	Username   string   `json:"username,omitempty"`   // for TURN
	Credential string   `json:"credential,omitempty"` // for TURN
}

// meetRoom is the pattern of a room number on the meeting page: what a
// SIP URI user part can hold with no escapes.
var meetRoom = regexp.MustCompile(`^[0-9A-Za-z*#+._-]{1,32}$`)

// meetView is the data of the meeting page.
type meetView struct {
	Room      string
	WebSocket string
	ICE       string // the ICE servers in JSON
	Domain    string // the host of the SIP URIs
}

// meetRoutes registers the meeting page of the user portal.
func (s *Server) meetRoutes() {
	if s.deps.Meet == nil || s.cfg.Meet.WebSocket == "" {
		return
	}
	s.mux.HandleFunc("GET /phone/meet", s.phoneAuth(s.meetForm))
	s.mux.HandleFunc("GET /phone/meet/{room}", s.phoneAuth(s.meetPage))
	s.mux.HandleFunc("POST /phone/meet/{room}/pass", s.phoneAuth(s.meetPass))
}

// meetForm sends the form of the portal page ("room") to the meeting
// page of the room.
func (s *Server) meetForm(w http.ResponseWriter, r *http.Request) {
	room := r.URL.Query().Get("room")
	if !meetRoom.MatchString(room) {
		http.Redirect(w, r, "/phone?error="+url.QueryEscape("Type the number of the room."), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/phone/meet/"+room, http.StatusSeeOther)
}

// meetPage shows the meeting of a room. The script of the page
// (static/meet.js) does the call.
func (s *Server) meetPage(w http.ResponseWriter, r *http.Request) {
	room := r.PathValue("room")
	if !meetRoom.MatchString(room) {
		http.NotFound(w, r)
		return
	}
	ws, err := url.Parse(s.cfg.Meet.WebSocket)
	if err != nil {
		http.Error(w, "the websocket setting is not a URL", http.StatusInternalServerError)
		return
	}
	ice, _ := json.Marshal(s.cfg.Meet.TURN)
	if s.cfg.Meet.TURN == nil {
		ice = []byte("[]")
	}
	// The script connects to the SIP WebSocket, which is not this
	// origin.
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' "+ws.Scheme+"://"+ws.Host+"; frame-ancestors 'none'; form-action 'self'")
	p := page{Title: "Meeting " + room, Phone: true}
	p.Item = meetView{Room: room, WebSocket: s.cfg.Meet.WebSocket, ICE: string(ice), Domain: ws.Hostname()}
	s.render(w, r, "meet", p)
}

// meetPass gives the browser a one-time SIP password for the call to
// the room, as JSON: {"user": ..., "password": ...}.
func (s *Server) meetPass(w http.ResponseWriter, r *http.Request) {
	e := phoneUser(r)
	if !meetRoom.MatchString(r.PathValue("room")) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]string{"user": e.Number, "password": s.deps.Meet.MeetPass(e.SIPUser)})
	s.deps.Log.Info("web: user portal: meeting", "user", e.Number, "room", r.PathValue("room"))
}
