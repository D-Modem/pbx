package web

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/store"
)

// fakeLines gives line events to the watchers, as the SIP channel does.
type fakeLines struct {
	mu       sync.Mutex
	watchers map[int]func(module.LineEvent)
	next     int
}

// watch adds a watcher (Deps.Lines).
func (f *fakeLines) watch(fn func(module.LineEvent)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.watchers == nil {
		f.watchers = map[int]func(module.LineEvent){}
	}
	id := f.next
	f.next++
	f.watchers[id] = fn
	return func() { f.mu.Lock(); delete(f.watchers, id); f.mu.Unlock() }
}

// send gives an event to each watcher, after a watcher is there.
func (f *fakeLines) send(t *testing.T, e module.LineEvent) {
	t.Helper()
	for range 200 {
		f.mu.Lock()
		n := len(f.watchers)
		for _, w := range f.watchers {
			w(e)
		}
		f.mu.Unlock()
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no watcher")
}

// TestScreenPop checks the screen pop page: the link from the portal,
// the event stream of the calls of the user only, the CRM page of a
// call that rings, and the removal of a link that is not http.
func TestScreenPop(t *testing.T) {
	lines := &fakeLines{}
	srv, st, tenant, _ := testGUIConfig(t, func(d *Deps) {
		d.Lines = lines.watch
		d.ScreenPop = func(_ context.Context, number string) (string, string) {
			if number == "+15551234567" {
				return "Ada Lovelace (Acme)", "https://crm.example/c/7"
			}
			return "", "javascript:alert(1)"
		}
	}, nil)
	if _, err := st.AddExtension(context.Background(), tenant, store.Extension{Number: "201", SIPUser: "ann", SIPSecret: "x", PIN: "4711", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	phoneLogIn(t, c, srv.URL, "201", "4711")
	if page := getOK(t, c, srv.URL+"/phone"); !strings.Contains(page, `href="/phone/screenpop"`) {
		t.Fatal("the portal has no link to the screen pop page")
	}
	if page := getOK(t, c, srv.URL+"/phone/screenpop"); !strings.Contains(page, "/static/screenpop.js") || !strings.Contains(page, `data-crm="1"`) {
		t.Fatal("the screen pop page has no script")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/phone/screenpop/events", nil)
	res, err := c.Do(req)
	if err != nil || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %v %v", res, err)
	}
	defer res.Body.Close()
	rd := bufio.NewReader(res.Body)
	// next returns the data of the next event.
	next := func() string {
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if d, ok := strings.CutPrefix(line, "data: "); ok {
				return strings.TrimSpace(d)
			}
		}
	}
	lines.send(t, module.LineEvent{User: "bob", ID: "x", Peer: "+15550000000", Incoming: true, State: module.LineRinging})
	lines.send(t, module.LineEvent{User: "ann", ID: "c1", Peer: "+15551234567", Incoming: true, State: module.LineRinging})
	if got := next(); got != `{"id":"c1","state":"ringing","number":"+15551234567","in":true,"name":"Ada Lovelace (Acme)","link":"https://crm.example/c/7"}` {
		t.Errorf("ringing %s", got)
	}
	lines.send(t, module.LineEvent{User: "ann", ID: "c1", Peer: "+15551234567", Incoming: true, State: module.LineConnected})
	if got := next(); got != `{"id":"c1","state":"connected","number":"+15551234567","in":true}` {
		t.Errorf("connected %s", got)
	}
	lines.send(t, module.LineEvent{User: "ann", ID: "c2", Peer: "+15559999999", Incoming: true, State: module.LineRinging})
	if got := next(); strings.Contains(got, "javascript") {
		t.Errorf("a javascript link went to the page: %s", got)
	}
}
