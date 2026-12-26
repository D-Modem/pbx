package sip

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
)

// pidfBody is a PIDF document with one tuple.
func pidfBody(basic, note string) string {
	return `<?xml version="1.0"?><presence xmlns="urn:ietf:params:xml:ns:pidf" entity="sip:201@pbx">` +
		`<tuple id="a"><status><basic>` + basic + `</basic></status><note>` + note + `</note></tuple></presence>`
}

// nextPresence waits for a presence NOTIFY whose document has want.
func nextPresence(t *testing.T, c <-chan *sip.Request, want string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case n := <-c:
			if n.GetHeader("Event").Value() != evPresence {
				continue
			}
			if n.GetHeader("Content-Type").Value() != pidfType {
				t.Fatalf("content type: %s", n.GetHeader("Content-Type").Value())
			}
			if strings.Contains(string(n.Body()), want) {
				return
			}
		case <-deadline:
			t.Fatalf("no presence NOTIFY with %q", want)
		}
	}
}

// sendAuth sends a request from a phone and answers a digest
// challenge.
func sendAuth(ctx context.Context, t *testing.T, p *phone, password string, req *sip.Request) *sip.Response {
	t.Helper()
	res, err := p.cli.Do(ctx, req)
	if err == nil && (res.StatusCode == 401 || res.StatusCode == 407) {
		res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: p.user, Password: password})
	}
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// TestParsePIDF checks the basic state and the note of PIDF documents.
func TestParsePIDF(t *testing.T) {
	for _, tc := range []struct {
		body, basic, note string
		ok                bool
	}{
		{pidfBody("open", "Away"), "open", "Away", true},
		{`<presence><tuple id="a"><status><basic>closed</basic></status></tuple><note>Gone home</note></presence>`, "closed", "Gone home", true},
		{pidfBody("maybe", ""), "", "", false},
		{`<presence/>`, "", "", false},
		{`not xml`, "", "", false},
	} {
		basic, note, err := parsePIDF([]byte(tc.body))
		if (err == nil) != tc.ok || basic != tc.basic || note != tc.note {
			t.Errorf("%s: %q %q %v", tc.body, basic, note, err)
		}
	}
}

// TestPresence checks the presence of a user as a watcher sees it:
// offline, available after REGISTER, the published status, a refresh
// and a wrong entity tag, and on the phone during a call.
func TestPresence(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "a", "202": "b"}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	notify := make(chan *sip.Request, 16)
	watcher := newPhone(t, "202", &answerOpts{code: 486, gotNotify: notify})
	if code := subscribeEvent(ctx, t, ch, watcher, "b", "201", evPresence, 0, 600); code != 200 {
		t.Fatalf("SUBSCRIBE presence: %d", code)
	}
	nextPresence(t, notify, "<basic>closed</basic></status><note>Offline</note>")

	answered := make(chan *sipgo.DialogServerSession, 1)
	p201 := newPhone(t, "201", &answerOpts{code: 200, gotDlg: answered})
	if res, err := p201.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	nextPresence(t, notify, "<note>Available</note>")

	publish := func(body, match string) *sip.Response {
		req := sip.NewRequest(sip.PUBLISH, uri(ch, "201"))
		req.AppendHeader(sip.NewHeader("Event", "presence"))
		req.AppendHeader(sip.NewHeader("Expires", "600"))
		if match != "" {
			req.AppendHeader(sip.NewHeader("SIP-If-Match", match))
		}
		if body != "" {
			req.AppendHeader(sip.NewHeader("Content-Type", pidfType))
			req.SetBody([]byte(body))
		}
		return sendAuth(ctx, t, p201, "a", req)
	}
	res := publish(pidfBody("open", "In a meeting"), "")
	etag := res.GetHeader("SIP-ETag")
	if res.StatusCode != 200 || etag == nil {
		t.Fatalf("PUBLISH: %d", res.StatusCode)
	}
	nextPresence(t, notify, "<note>In a meeting</note>")
	if res := publish("", etag.Value()); res.StatusCode != 200 {
		t.Fatalf("refresh: %d", res.StatusCode)
	}
	if res := publish("", "wrong"); res.StatusCode != 412 {
		t.Fatalf("wrong entity tag: %d, want 412", res.StatusCode)
	}

	leg, err := ch.Dial(ctx, "sip:201", module.DialOptions{Formats: []media.Format{media.G711u20}, Mode: media.ModeVoice})
	if err != nil {
		t.Fatal(err)
	}
	nextPresence(t, notify, "<note>On the phone</note>")
	<-answered // the phone has the ACK: a BYE now does not race it
	leg.Hangup(ctx, 16)
	nextPresence(t, notify, "<note>In a meeting</note>")
}

// TestHeldMessage checks that a message to a phone that is not
// registered waits (202), and that the phone gets it when it registers.
func TestHeldMessage(t *testing.T) {
	cfg := Config{Users: map[string]string{"201": "a", "202": "b"}, MessageStore: filepath.Join(t.TempDir(), "held.json")}
	ch := startPBX(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender := newPhone(t, "202", nil)
	req := sip.NewRequest(sip.MESSAGE, uri(ch, "201"))
	req.AppendHeader(sip.NewHeader("Content-Type", "text/plain"))
	req.SetBody([]byte("call me back"))
	if res := sendAuth(ctx, t, sender, "b", req); res.StatusCode != 202 {
		t.Fatalf("MESSAGE to a phone that is not registered: %d, want 202", res.StatusCode)
	}
	got := make(chan *sip.Request, 1)
	p201 := newPhone(t, "201", &answerOpts{code: 486, gotMsg: got})
	if res, err := p201.register(ctx, ch, "a"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	select {
	case m := <-got:
		if string(m.Body()) != "call me back" || m.From().Address.User != "202" {
			t.Fatalf("held MESSAGE: %s", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the phone got no held MESSAGE")
	}
	if list, _ := ch.held.take("201"); len(list) != 0 {
		t.Fatalf("%d messages still wait", len(list))
	}
}

// TestChatRoom checks a MESSAGE to a chat room: each other member gets
// it from the room with the sender in front, a member that is offline
// gets it later, and a user that is not a member gets 403.
func TestChatRoom(t *testing.T) {
	cfg := Config{Users: map[string]string{"201": "a", "202": "b", "203": "c", "204": "d"},
		ChatRooms: map[string][]string{"sales": {"201", "202", "203"}}, MessageStore: filepath.Join(t.TempDir(), "held.json")}
	ch := startPBX(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan *sip.Request, 2)
	p202 := newPhone(t, "202", &answerOpts{code: 486, gotMsg: got})
	if res, err := p202.register(ctx, ch, "b"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	send := func(p *phone, password string) int {
		req := sip.NewRequest(sip.MESSAGE, uri(ch, "sales"))
		req.AppendHeader(sip.NewHeader("Content-Type", "text/plain"))
		req.SetBody([]byte("stand-up in 5"))
		return sendAuth(ctx, t, p, password, req).StatusCode
	}
	if code := send(newPhone(t, "201", nil), "a"); code != 200 {
		t.Fatalf("MESSAGE to the room: %d", code)
	}
	select {
	case m := <-got:
		if string(m.Body()) != "201: stand-up in 5" || m.From().Address.User != "sales" {
			t.Fatalf("room MESSAGE: %s", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the member got no MESSAGE")
	}
	if list, _ := ch.held.take("203"); len(list) != 1 || list[0].From != "sales" {
		t.Fatalf("the offline member: %v", list)
	}
	if code := send(newPhone(t, "204", nil), "d"); code != 403 {
		t.Fatalf("a user that is not a member: %d, want 403", code)
	}
}

// BenchmarkPresenceDoc measures the PIDF document of a user, as each
// presence NOTIFY builds it.
func BenchmarkPresenceDoc(b *testing.B) {
	ch := &Channel{reg: newRegistrar(nil)}
	ch.eps = []*endpoint{{client: mustClient(b)}}
	ch.reg.set("201", Binding{Contact: "sip:201@a"}, time.Hour)
	ch.status.by = map[string]published{"201": {basic: basicOpen, note: "In a meeting", expires: time.Now().Add(time.Hour)}}
	b.ReportAllocs()
	for b.Loop() {
		ch.presenceDoc("201")
	}
}

// TestPortalChat checks the methods of the user portal: the rooms of a
// user, a message to a room and to a user, a message to no user, and a
// status that the portal sets.
func TestPortalChat(t *testing.T) {
	cfg := Config{Users: map[string]string{"201": "a", "202": "b"}, ChatRooms: map[string][]string{"sales": {"201", "202"}, "ops": {"202"}}}
	ch := startPBX(t, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan *sip.Request, 2)
	p202 := newPhone(t, "202", &answerOpts{code: 486, gotMsg: got})
	if res, err := p202.register(ctx, ch, "b"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	if rooms := ch.Rooms("201"); len(rooms) != 1 || rooms[0] != "sales" {
		t.Fatalf("rooms of 201: %v", rooms)
	}
	if err := ch.Chat(ctx, "201", "Ann", "sales", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := ch.Chat(ctx, "201", "Ann", "202", "direct"); err != nil {
		t.Fatal(err)
	}
	// The two messages can come in either order.
	var bodies []string
	for range 2 {
		select {
		case m := <-got:
			bodies = append(bodies, string(m.Body()))
		case <-time.After(5 * time.Second):
			t.Fatalf("messages %q, want 2", bodies)
		}
	}
	if slices.Sort(bodies); !slices.Equal(bodies, []string{"Ann: hello", "direct"}) {
		t.Fatalf("messages %q", bodies)
	}
	if err := ch.Chat(ctx, "201", "", "999", "x"); err == nil {
		t.Fatal("a message to no user went")
	}
	ch.SetStatus("202", basicOpen, "Lunch", time.Hour)
	if _, note := ch.Status("202"); note != "Lunch" {
		t.Fatalf("status: %q", note)
	}
	ch.SetStatus("202", basicOpen, "", time.Hour)
	if _, note := ch.Status("202"); note != noteAvailable {
		t.Fatalf("status after a removal: %q", note)
	}
}

// recHook records the calls of a ChatHook.
type recHook struct {
	mu    sync.Mutex
	rooms []string
	users []string
}

// RoomText records a room message.
func (h *recHook) RoomText(room, user, name, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rooms = append(h.rooms, room+"|"+user+"|"+name+"|"+text)
}

// Presence records a status change.
func (h *recHook) Presence(user string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.users = append(h.users, user)
}

// TestChatHook checks the chat bridge side: a room message of a member
// goes to the hook, a message from the bridge goes to all members but
// not back to the hook, and a status change calls the hook.
func TestChatHook(t *testing.T) {
	cfg := Config{Users: map[string]string{"201": "a", "202": "b"}, ChatRooms: map[string][]string{"sales": {"201", "202"}}}
	ch := startPBX(t, cfg)
	h := &recHook{}
	ch.SetChatHook(h)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := make(chan *sip.Request, 4)
	p202 := newPhone(t, "202", &answerOpts{code: 486, gotMsg: got})
	if res, err := p202.register(ctx, ch, "b"); err != nil || res.StatusCode != 200 {
		t.Fatalf("register: %v %v", res, err)
	}
	if err := ch.Chat(ctx, "201", "Ann", "sales", "hello"); err != nil {
		t.Fatal(err)
	}
	<-got
	if err := ch.PostToRoom(ctx, "sales", "Alice", "from matrix"); err != nil {
		t.Fatal(err)
	}
	select {
	case m := <-got:
		if string(m.Body()) != "Alice: from matrix" || m.From().Address.User != "sales" {
			t.Fatalf("bridge MESSAGE: %s", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the member got no MESSAGE from the bridge")
	}
	if err := ch.PostToRoom(ctx, "nope", "Alice", "x"); err == nil {
		t.Fatal("a message to no room went")
	}
	ch.SetStatus("201", basicOpen, "Lunch", time.Hour)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Equal(h.rooms, []string{"sales|201|Ann|hello"}) {
		t.Errorf("hook rooms %q", h.rooms)
	}
	if !slices.Contains(h.users, "201") || !slices.Contains(h.users, "202") {
		t.Errorf("hook presence %q", h.users)
	}
	if rooms := ch.ChatRooms(); !slices.Equal(rooms, []string{"sales"}) {
		t.Errorf("rooms %q", rooms)
	}
}
