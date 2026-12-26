package chatbridge

import (
	"bufio"
	"context"
	"crypto/sha1" //nolint:gosec // XEP-0114
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// fakePBX records what the bridge gives to D-PBX.
type fakePBX struct {
	mu     sync.Mutex
	rooms  []string // "room|who|text"
	texts  []string // "target|from|name|text"
	status map[string][2]string
}

// PostToRoom records a room message.
func (p *fakePBX) PostToRoom(_ context.Context, room, who, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rooms = append(p.rooms, room+"|"+who+"|"+text)
	return nil
}

// SendText records a direct message.
func (p *fakePBX) SendText(_ context.Context, target string, t module.Text) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.texts = append(p.texts, target+"|"+t.From+"|"+t.Name+"|"+t.Body)
	return nil
}

// Status returns the status that the test set.
func (p *fakePBX) Status(user string) (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.status[user]
	if !ok {
		return "open", "Available"
	}
	return s[0], s[1]
}

// setStatus sets the status of a user.
func (p *fakePBX) setStatus(user, basic, note string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status == nil {
		p.status = map[string][2]string{}
	}
	p.status[user] = [2]string{basic, note}
}

// got returns a copy of the recorded room and direct messages.
func (p *fakePBX) got() (rooms, texts []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.rooms), slices.Clone(p.texts)
}

// fakeInboxes are the inboxes of a switch.
type fakeInboxes struct {
	mu sync.Mutex
	by map[string]func(module.Text)
}

// OpenInbox adds an inbox.
func (f *fakeInboxes) OpenInbox(addr string, take func(module.Text)) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.by == nil {
		f.by = map[string]func(module.Text){}
	}
	if _, ok := f.by[addr]; ok {
		return nil, module.ErrInboxTaken
	}
	f.by[addr] = take
	return func() { f.mu.Lock(); delete(f.by, addr); f.mu.Unlock() }, nil
}

// TakeText gives a message to an inbox and waits until it is done.
func (f *fakeInboxes) TakeText(addr string, t module.Text) bool {
	f.mu.Lock()
	take, ok := f.by[addr]
	f.mu.Unlock()
	if ok {
		take(t)
	}
	return ok
}

// homeserver is a fake Matrix homeserver. It records the requests as
// "METHOD path user_id body".
type homeserver struct {
	mu       sync.Mutex
	reqs     []string
	joinFail bool
}

// ServeHTTP answers a request of the client API.
func (h *homeserver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.reqs = append(h.reqs, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", r.Method, r.URL.Path, r.URL.Query().Get("user_id"), body)))
	fail := h.joinFail
	h.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer as-secret" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/register"):
		if strings.Contains(string(body), "pbx_202") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"errcode":"M_USER_IN_USE"}`)
			return
		}
	case strings.Contains(r.URL.Path, "/join/") && fail && r.URL.Query().Get("user_id") != "@pbx:example.org":
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"errcode":"M_FORBIDDEN","error":"invite only"}`)
		return
	case strings.HasSuffix(r.URL.Path, "/displayname") && r.Method == http.MethodGet:
		_, _ = io.WriteString(w, `{"displayname":"Alice"}`)
		return
	case strings.HasSuffix(r.URL.Path, "/createRoom"):
		_, _ = io.WriteString(w, `{"room_id":"!dm2:example.org"}`)
		return
	}
	_, _ = io.WriteString(w, `{}`)
}

// take returns the recorded requests and forgets them.
func (h *homeserver) take() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := h.reqs
	h.reqs = nil
	return out
}

// has tells if a recorded request contains part.
func (h *homeserver) has(part string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.ContainsFunc(h.reqs, func(r string) bool { return strings.Contains(r, part) })
}

// hasReq tells if a request starts with want, and fails the test with
// all requests if none does.
func hasReq(t *testing.T, reqs []string, want string) {
	t.Helper()
	for _, r := range reqs {
		if strings.HasPrefix(r, want) {
			return
		}
	}
	t.Errorf("no request %q in:\n%s", want, strings.Join(reqs, "\n"))
}

// testBridge makes a bridge with a fake homeserver and runs it.
func testBridge(t *testing.T, cfg Config) (*Bridge, *fakePBX, *fakeInboxes) {
	t.Helper()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	pbx, inboxes := &fakePBX{}, &fakeInboxes{}
	b, err := New(cfg, pbx, inboxes, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return b, pbx, inboxes
}

// matrixConfig returns a Matrix configuration for a fake homeserver.
func matrixConfig(hs string) *MatrixConfig {
	return &MatrixConfig{Homeserver: hs, Domain: "example.org", Listen: "127.0.0.1:0", ASToken: "as-secret", HSToken: "hs-secret",
		Rooms: map[string]string{"sales": "!sales:example.org"}}
}

// push sends a transaction to the application service, as the
// homeserver does, and returns the status.
func push(t *testing.T, m *matrix, txn, token string, events ...string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/_matrix/app/v1/transactions/"+txn, strings.NewReader(`{"events":[`+strings.Join(events, ",")+`]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	m.handler(context.Background()).ServeHTTP(rec, req)
	return rec.Code
}

// waitFor waits until cond is true, or fails the test.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

func TestMatrixRoom(t *testing.T) {
	hs := &homeserver{}
	srv := httptest.NewServer(hs)
	defer srv.Close()
	b, pbx, _ := testBridge(t, Config{Matrix: matrixConfig(srv.URL)})
	m := b.nets[0].(*matrix)

	// A message in the linked room goes to the D-PBX room.
	msg := `{"type":"m.room.message","room_id":"!sales:example.org","sender":"@alice:example.org","content":{"msgtype":"m.text","body":"hello"}}`
	if code := push(t, m, "t1", "hs-secret", msg); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	// The same transaction again does nothing; a wrong token is refused.
	push(t, m, "t1", "hs-secret", msg)
	if code := push(t, m, "t2", "wrong", msg); code != http.StatusForbidden {
		t.Errorf("wrong token: status %d", code)
	}
	// The messages of the puppets and other rooms do not go.
	push(t, m, "t3", "hs-secret",
		`{"type":"m.room.message","room_id":"!sales:example.org","sender":"@pbx_201:example.org","content":{"msgtype":"m.text","body":"echo"}}`,
		`{"type":"m.room.message","room_id":"!other:example.org","sender":"@alice:example.org","content":{"msgtype":"m.text","body":"other"}}`,
		`{"type":"m.room.message","room_id":"!sales:example.org","sender":"@alice:example.org","content":{"msgtype":"m.image","body":"cat.png"}}`)
	if rooms, _ := pbx.got(); !slices.Equal(rooms, []string{"sales|Alice|hello"}) {
		t.Errorf("rooms %q", rooms)
	}
	hs.take()

	// A message of the D-PBX room goes to Matrix as the puppet.
	b.RoomText("sales", "201", "Bob", "hi all")
	waitFor(t, "puppet message", func() bool { return hs.has("/send/") })
	reqs := hs.take()
	hasReq(t, reqs, `POST /_matrix/client/v3/register  {"type":"m.login.application_service","username":"pbx_201"}`)
	hasReq(t, reqs, `PUT /_matrix/client/v3/profile/@pbx_201:example.org/displayname @pbx_201:example.org {"displayname":"Bob"}`)
	hasReq(t, reqs, `POST /_matrix/client/v3/join/!sales:example.org @pbx_201:example.org`)
	hasReq(t, reqs, `PUT /_matrix/client/v3/rooms/!sales:example.org/send/m.room.message/`)
	if !strings.HasSuffix(reqs[len(reqs)-1], `@pbx_201:example.org {"body":"hi all","msgtype":"m.text"}`) {
		t.Errorf("send %q", reqs[len(reqs)-1])
	}

	// A puppet that cannot join: the bot sends with the name in front.
	hs.mu.Lock()
	hs.joinFail = true
	hs.mu.Unlock()
	b.RoomText("sales", "202", "", "from 202")
	waitFor(t, "bot message", func() bool { return hs.has("/send/") })
	reqs = hs.take()
	if !strings.HasSuffix(reqs[len(reqs)-1], `@pbx:example.org {"body":"202: from 202","msgtype":"m.text"}`) {
		t.Errorf("send %q", reqs[len(reqs)-1])
	}
}

func TestMatrixDirect(t *testing.T) {
	hs := &homeserver{}
	srv := httptest.NewServer(hs)
	defer srv.Close()
	state := filepath.Join(t.TempDir(), "state.json")
	b, pbx, inboxes := testBridge(t, Config{Matrix: matrixConfig(srv.URL), State: state})
	m := b.nets[0].(*matrix)

	// Alice invites the puppet of 201 to a direct chat, and writes.
	push(t, m, "t1", "hs-secret",
		`{"type":"m.room.member","room_id":"!dm:example.org","sender":"@alice:example.org","state_key":"@pbx_201:example.org","content":{"membership":"invite","is_direct":true}}`,
		`{"type":"m.room.message","room_id":"!dm:example.org","sender":"@alice:example.org","content":{"msgtype":"m.text","body":"are you there?"}}`)
	hasReq(t, hs.take(), `POST /_matrix/client/v3/join/!dm:example.org @pbx_201:example.org`)
	if _, texts := pbx.got(); !slices.Equal(texts, []string{"sip:201|mx_alice_example.org|Alice|are you there?"}) {
		t.Errorf("texts %q", texts)
	}

	// The phone answers to the contact address: the answer goes to the chat.
	if !inboxes.TakeText("mx_alice_example.org", module.Text{From: "201", Body: "yes"}) {
		t.Fatal("no inbox for the contact")
	}
	reqs := hs.take()
	if len(reqs) == 0 || !strings.HasPrefix(reqs[len(reqs)-1], "PUT /_matrix/client/v3/rooms/!dm:example.org/send/m.room.message/") ||
		!strings.HasSuffix(reqs[len(reqs)-1], `@pbx_201:example.org {"body":"yes","msgtype":"m.text"}`) {
		t.Errorf("reply %q", reqs)
	}

	// 202 writes first to Alice: D-PBX makes a direct chat.
	inboxes.TakeText("mx_alice_example.org", module.Text{From: "202", Body: "hello"})
	reqs = hs.take()
	hasReq(t, reqs, `POST /_matrix/client/v3/createRoom @pbx_202:example.org {"invite":["@alice:example.org"],"is_direct":true,"preset":"trusted_private_chat"}`)
	hasReq(t, reqs, "PUT /_matrix/client/v3/rooms/!dm2:example.org/send/")

	// After a restart, the contact and the chats are still there.
	st, err := loadState(state)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.get("matrix", "contact:@alice:example.org"); got != "mx_alice_example.org" {
		t.Errorf("saved contact %q", got)
	}
	if got := st.get("matrix", "dm:!dm2:example.org"); got != "202|@alice:example.org" {
		t.Errorf("saved chat %q", got)
	}
}

func TestMatrixPresence(t *testing.T) {
	hs := &homeserver{}
	srv := httptest.NewServer(hs)
	defer srv.Close()
	b, pbx, _ := testBridge(t, Config{Matrix: matrixConfig(srv.URL)})
	pbx.setStatus("201", "open", "On the phone")
	b.Presence("201")
	b.Presence("201") // no change: no second request
	waitFor(t, "first presence", func() bool { return hs.has("/presence/") })
	pbx.setStatus("201", "closed", "Offline")
	b.Presence("201")
	var got []string
	waitFor(t, "presence", func() bool {
		hs.mu.Lock()
		defer hs.mu.Unlock()
		got = nil
		for _, r := range hs.reqs {
			if strings.Contains(r, "/presence/") {
				got = append(got, r)
			}
		}
		return len(got) >= 2
	})
	time.Sleep(50 * time.Millisecond)
	want := []string{
		`PUT /_matrix/client/v3/presence/@pbx_201:example.org/status @pbx_201:example.org {"presence":"unavailable","status_msg":"On the phone"}`,
		`PUT /_matrix/client/v3/presence/@pbx_201:example.org/status @pbx_201:example.org {"presence":"offline","status_msg":"Offline"}`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("presence\n got %q\nwant %q", got, want)
	}
}

// xmppServer is a fake XMPP server with a component port. It records
// the stanzas of the component.
type xmppServer struct {
	ln   net.Listener
	mu   sync.Mutex
	got  []string
	conn net.Conn
}

// newXMPPServer starts a fake server that accepts the secret "s3cret".
func newXMPPServer(t *testing.T) *xmppServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &xmppServer{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go s.serve(t)
	return s
}

// serve takes one component connection.
func (s *xmppServer) serve(t *testing.T) {
	conn, err := s.ln.Accept()
	if err != nil {
		return
	}
	dec := xml.NewDecoder(bufio.NewReader(conn))
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "stream" {
			break
		}
	}
	_, _ = io.WriteString(conn, `<stream:stream xmlns:stream='http://etherx.jabber.org/streams' xmlns='jabber:component:accept' id='abc123' from='pbx.example.org'>`)
	var hs struct {
		Value string `xml:",chardata"`
	}
	if err := dec.Decode(&hs); err != nil {
		return
	}
	sum := sha1.Sum([]byte("abc123s3cret")) //nolint:gosec // XEP-0114
	if hs.Value != hex.EncodeToString(sum[:]) {
		_, _ = io.WriteString(conn, `<stream:error><not-authorized/></stream:error>`)
		conn.Close()
		return
	}
	_, _ = io.WriteString(conn, `<handshake/>`)
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		if se, ok := tok.(xml.StartElement); ok {
			var raw struct {
				Inner string `xml:",innerxml"`
			}
			_ = dec.DecodeElement(&raw, &se)
			attrs := make([]string, 0, len(se.Attr))
			for _, a := range se.Attr {
				attrs = append(attrs, a.Name.Local+"="+a.Value)
			}
			slices.Sort(attrs)
			s.mu.Lock()
			s.got = append(s.got, se.Name.Local+" "+strings.Join(attrs, " ")+" "+raw.Inner)
			s.mu.Unlock()
		}
	}
}

// send writes a stanza to the component.
func (s *xmppServer) send(stanza string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = io.WriteString(s.conn, stanza)
}

// wait waits for a stanza that starts with want, and removes the
// stanzas up to it.
func (s *xmppServer) wait(t *testing.T, want string) {
	t.Helper()
	waitFor(t, want, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i, g := range s.got {
			if strings.HasPrefix(g, want) {
				s.got = s.got[i+1:]
				return true
			}
		}
		return false
	})
}

func TestXMPP(t *testing.T) {
	srv := newXMPPServer(t)
	cfg := Config{XMPP: &XMPPConfig{Server: srv.ln.Addr().String(), Domain: "pbx.example.org", Secret: "s3cret",
		Rooms: map[string]string{"sales": "sales@conference.example.org"}}}
	b, pbx, inboxes := testBridge(t, cfg)

	// The bridge joins the group chat with no history.
	srv.wait(t, "presence from=pbx.example.org to=sales@conference.example.org/D-PBX <x xmlns")
	// A group chat message to the bridge goes to the D-PBX room; the
	// copies to the puppets, the old messages and its own do not.
	srv.send(`<message type='groupchat' from='sales@conference.example.org/carol' to='pbx.example.org'><body>hi &amp; welcome</body></message>`)
	srv.send(`<message type='groupchat' from='sales@conference.example.org/carol' to='201@pbx.example.org'><body>copy</body></message>`)
	srv.send(`<message type='groupchat' from='sales@conference.example.org/D-PBX' to='pbx.example.org'><body>own</body></message>`)
	srv.send(`<message type='groupchat' from='sales@conference.example.org/carol' to='pbx.example.org'><body>old</body><delay xmlns='urn:xmpp:delay' stamp='2026-01-01T00:00:00Z'/></message>`)
	// A chat message to a puppet goes to the phone.
	srv.send(`<message type='chat' from='alice@example.org/phone' to='201\40acme@pbx.example.org'><body>call me</body></message>`)
	waitFor(t, "direct", func() bool { _, texts := pbx.got(); return len(texts) == 1 })
	rooms, texts := pbx.got()
	if !slices.Equal(rooms, []string{"sales|carol|hi & welcome"}) {
		t.Errorf("rooms %q", rooms)
	}
	if !slices.Equal(texts, []string{"sip:201@acme|xmpp_alice_example.org|alice|call me"}) {
		t.Errorf("texts %q", texts)
	}

	// The phone answers: a chat message from the puppet.
	inboxes.TakeText("xmpp_alice_example.org", module.Text{From: "201@acme", Body: "ok <3"})
	srv.wait(t, `message from=201\40acme@pbx.example.org to=alice@example.org type=chat <body>ok &lt;3</body>`)

	// A D-PBX room message goes to the group chat.
	b.RoomText("sales", "202", "Bob", "lunch?")
	srv.wait(t, "message from=pbx.example.org to=sales@conference.example.org type=groupchat <body>Bob: lunch?</body>")

	// Alice subscribes to the presence of 202, then 202 is on the phone.
	srv.send(`<presence type='subscribe' from='alice@example.org' to='202@pbx.example.org'/>`)
	srv.wait(t, "presence from=202@pbx.example.org to=alice@example.org type=subscribed")
	srv.wait(t, "presence from=202@pbx.example.org to=alice@example.org <status>Available</status>")
	pbx.setStatus("202", "open", "On the phone")
	b.Presence("202")
	srv.wait(t, "presence from=202@pbx.example.org to=alice@example.org <show>dnd</show><status>On the phone</status>")

	// An iq gets an error.
	srv.send(`<iq type='get' id='q1' from='alice@example.org/phone' to='pbx.example.org'><query xmlns='http://jabber.org/protocol/disco#info'/></iq>`)
	srv.wait(t, "iq from=pbx.example.org id=q1 to=alice@example.org/phone type=error")
}

func TestCrossNetwork(t *testing.T) {
	hs := &homeserver{}
	hsrv := httptest.NewServer(hs)
	defer hsrv.Close()
	srv := newXMPPServer(t)
	cfg := Config{Matrix: matrixConfig(hsrv.URL), XMPP: &XMPPConfig{Server: srv.ln.Addr().String(), Domain: "pbx.example.org",
		Secret: "s3cret", Rooms: map[string]string{"sales": "sales@conference.example.org"}}}
	b, pbx, _ := testBridge(t, cfg)
	srv.wait(t, "presence from=pbx.example.org")

	// A Matrix message goes to D-PBX and to the XMPP group chat.
	push(t, b.nets[0].(*matrix), "t1", "hs-secret",
		`{"type":"m.room.message","room_id":"!sales:example.org","sender":"@alice:example.org","content":{"msgtype":"m.emote","body":"waves"}}`)
	srv.wait(t, "message from=pbx.example.org to=sales@conference.example.org type=groupchat <body>Alice: * waves</body>")
	// An XMPP message goes to D-PBX and to the Matrix room, as the bot.
	srv.send(`<message type='groupchat' from='sales@conference.example.org/carol' to='pbx.example.org'><body>hi</body></message>`)
	waitFor(t, "matrix", func() bool { return hs.has(`@pbx:example.org {"body":"carol: hi","msgtype":"m.text"}`) })
	if rooms, _ := pbx.got(); !slices.Equal(rooms, []string{"sales|Alice|* waves", "sales|carol|hi"}) {
		t.Errorf("rooms %q", rooms)
	}
}

func TestConfig(t *testing.T) {
	for _, tc := range []struct {
		cfg  Config
		want string
	}{
		{Config{}, "set matrix, xmpp or both"},
		{Config{Matrix: &MatrixConfig{Homeserver: "https://m", Domain: "d", Listen: ":1"}}, "as_token and hs_token"},
		{Config{Matrix: &MatrixConfig{Homeserver: "ftp://m", Domain: "d", Listen: ":1", ASToken: "a", HSToken: "h"}}, "not an http"},
		{Config{Matrix: &MatrixConfig{Homeserver: "https://m", Domain: "d", Listen: ":1", ASToken: "a", HSToken: "h", Rooms: map[string]string{"x": "#alias:d"}}}, "not a room ID"},
		{Config{XMPP: &XMPPConfig{Server: "localhost", Domain: "d", Secret: "s"}}, "missing port"},
		{Config{XMPP: &XMPPConfig{Server: "localhost:5347", Domain: "d", Secret: "s", Rooms: map[string]string{"x": "room"}}}, "not the address"},
		{Config{XMPP: &XMPPConfig{Server: "localhost:5347", Domain: "d", Secret: "s"}}, ""},
	} {
		err := tc.cfg.Validate()
		if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: error %v, want %q", tc.cfg, err, tc.want)
		}
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]string{"@Alice:example.org": "alice_example.org", "bob@x.org": "bob_x.org", "a+b@c": "a_b_c"} {
		if got := addrPart(in); got != want {
			t.Errorf("addrPart(%q) = %q, want %q", in, got, want)
		}
	}
	for _, tc := range []struct{ basic, note, show string }{
		{"closed", "Offline", "offline"}, {"open", "Available", "online"}, {"open", "On the phone", "busy"},
		{"open", "Do not disturb", "busy"}, {"open", "In a meeting", "away"},
	} {
		if got := presenceOf(tc.basic, tc.note); got.Show != tc.show || got.Note != tc.note {
			t.Errorf("presenceOf(%s, %s) = %+v", tc.basic, tc.note, got)
		}
	}
	// Two remote users with the same address part get two addresses.
	st, _ := loadState("")
	used := map[string]bool{}
	a := st.contact("x", "a_b", func(s string) bool { return used[s] }, "mx_a_b")
	used[a] = true
	b := st.contact("x", "a+b", func(s string) bool { return used[s] }, "mx_a_b")
	if a != "mx_a_b" || b != "mx_a_b-2" {
		t.Errorf("contacts %q %q", a, b)
	}
}
