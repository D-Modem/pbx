package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/module/moduletest"
	"github.com/D-Modem/pbx/protocol/bus"
	"github.com/D-Modem/pbx/service/guard"
)

// speakHost is a dialHost with a fake speech engine: 40 ms of sound for
// each text. It records the texts.
type speakHost struct {
	dialHost
	smu   sync.Mutex
	texts []string
}

func (h *speakHost) Speak(_ context.Context, text string) ([]int16, error) {
	h.smu.Lock()
	h.texts = append(h.texts, text)
	h.smu.Unlock()
	return make([]int16, 320), nil
}

// said returns the texts so far.
func (h *speakHost) said() []string {
	h.smu.Lock()
	defer h.smu.Unlock()
	return append([]string(nil), h.texts...)
}

// press sends keys as RFC 4733 end packets.
func press(c *moduletest.MediaCall, keys string) {
	for i := range len(keys) {
		code, _ := media.EventCode(keys[i])
		f := media.NewFrame(media.G711u20, 0)
		f.Event, f.Timestamp = true, uint32(time.Now().UnixNano()/1000)+uint32(i)
		f.Payload = media.Event{Code: code, End: true}.Append(f.Payload)
		c.M.In.WriteFrame(context.Background(), f)
	}
}

// demandApp loads app.worker with one document "12" and a fake fax
// worker. It returns the app, the host and the Open messages of the
// worker.
func demandApp(t *testing.T, callback bool) (*App, *speakHost, chan *bus.Open) {
	t.Helper()
	dir := t.TempDir()
	tif, err := os.ReadFile("../../media/fax/testdata/gopher.tif")
	if err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "prices.tif")
	if err := os.WriteFile(doc, tif, 0o644); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "bus.sock")
	cfg := &FaxConfig{Demand: &FaxDemandConfig{Documents: map[string]string{"12": doc}, Profile: "fod"}}
	if callback {
		cfg.Send = &FaxSendConfig{Target: "sip:{number}@pstn", Caller: "fax", Spool: filepath.Join(dir, "spool")}
		cfg.Demand.Callback = []string{"1555"}
	}
	h := &speakHost{dialHost: dialHost{host: host{socket: socket, fax: cfg}}}
	m, err := module.Load("app.worker", h)
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	t.Cleanup(func() { app.Close() })
	opened := make(chan *bus.Open, 2)
	fakeFaxWorker(t, socket, "faxsend", 0, opened, "fax=1 send=1 result=NO_ERROR pages=1 rate=9600 file=x")
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}
	return app, h, opened
}

// TestFaxDemand checks a fax on the same call: a wrong code, then the
// right code, the start text, and the worker gets faxsend with the
// document and the profile, in data mode.
func TestFaxDemand(t *testing.T) {
	app, h, opened := demandApp(t, false)
	call := moduletest.NewMediaCall()
	call.From = &guard.Caller{User: "+15550001111"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, call, []string{"faxdemand"}) }()
	press(call, "99#")
	for !strings.Contains(strings.Join(h.said(), "|"), demandInvalid) {
		time.Sleep(5 * time.Millisecond)
	}
	press(call, "12#")
	var o *bus.Open
	select {
	case o = <-opened:
	case <-ctx.Done():
		t.Fatalf("no fax call; said %q", h.said())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(o.Args, "prices.tif fod") || o.App != "faxsend" || o.Caller != "+15550001111" {
		t.Errorf("open %+v", o)
	}
	if call.Mode != media.ModeData || !call.Answered {
		t.Errorf("mode %v answered %v", call.Mode, call.Answered)
	}
	said := h.said()
	if len(said) < 3 || said[len(said)-1] != demandStart {
		t.Errorf("said %q", said)
	}
	docs := app.FaxDocuments()
	if len(docs) != 1 || docs[0].Code != "12" || docs[0].Name != "prices.tif" || docs[0].Asked != 1 || docs[0].Sent != 1 {
		t.Errorf("documents %+v", docs)
	}
}

// TestFaxDemandCallback checks a callback: a number with no allowed
// prefix is refused, then the fax goes to the allowed number, and the
// document file stays.
func TestFaxDemandCallback(t *testing.T) {
	app, h, opened := demandApp(t, true)
	call := moduletest.NewMediaCall()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx, call, []string{"faxdemand", "callback"}) }()
	press(call, "12#")
	for !strings.Contains(strings.Join(h.said(), "|"), demandNumber) {
		time.Sleep(5 * time.Millisecond)
	}
	press(call, "19005550000#")
	for !strings.Contains(strings.Join(h.said(), "|"), demandNoCall) {
		time.Sleep(5 * time.Millisecond)
	}
	press(call, "15551234567#")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if call.Cause != 16 {
		t.Errorf("cause %d", call.Cause)
	}
	var o *bus.Open
	select {
	case o = <-opened:
	case <-ctx.Done():
		t.Fatal("no fax call")
	}
	if o.Dialled != "15551234567" {
		t.Errorf("dialled %q", o.Dialled)
	}
	for deadline := time.Now().Add(5 * time.Second); app.FaxDocuments()[0].Sent != 1; {
		if time.Now().After(deadline) {
			t.Fatalf("documents %+v", app.FaxDocuments())
		}
		time.Sleep(5 * time.Millisecond)
	}
	file, _, _ := strings.Cut(o.Args, " ")
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the document is gone: %v", err)
	}
	if f := app.Faxes(); len(f) != 1 || f[0].Source != "demand" {
		t.Errorf("faxes %+v", f)
	}
}

// TestFaxDemandConfig checks the codes, the paths and the defaults.
func TestFaxDemandConfig(t *testing.T) {
	ok := FaxDemandConfig{Documents: map[string]string{"1": "/a.tif"}}
	if err := ok.validate(); err != nil || ok.Start != demandStart || ok.Convert[0] != "gs" {
		t.Fatalf("%v %+v", err, ok)
	}
	for name, docs := range map[string]map[string]string{
		"none":     {},
		"letters":  {"1a": "/a.tif"},
		"space":    {"1": "/my docs/a.tif"},
		"two":      {"1": "/a.tif&/b.tif"},
		"too long": {"12345678901": "/a.tif"},
	} {
		c := FaxDemandConfig{Documents: docs}
		if c.validate() == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	// No speech engine: fax-on-demand cannot start.
	dir := t.TempDir()
	_, err := module.Load("app.worker", host{socket: filepath.Join(dir, "bus.sock"), fax: &FaxConfig{Demand: &FaxDemandConfig{Documents: map[string]string{"1": "/x.tif"}}}})
	if err == nil {
		t.Error("fax demand with no speech engine is accepted")
	}
}
