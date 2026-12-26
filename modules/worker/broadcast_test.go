package worker

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/bus"
	"github.com/D-Modem/pbx/service/mailer"
	"github.com/D-Modem/pbx/service/mailer/mailertest"
)

// TestBroadcastNumbers checks the cleaning of a broadcast list.
func TestBroadcastNumbers(t *testing.T) {
	got, err := broadcastNumbers([]string{"+1 (555) 123-4567\n5551234, 5551234;\r\n\n 555.9876 "})
	if want := []string{"+15551234567", "5551234", "5559876"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %v %v, want %v", got, err, want)
	}
	for name, list := range map[string][]string{
		"empty": {" \n, "},
		"bad":   {"5551234\ncall me"},
		"too many": {func() string {
			var b strings.Builder
			for i := range maxBroadcastNumbers + 1 {
				fmt.Fprintf(&b, "1555%07d\n", i)
			}
			return b.String()
		}()},
	} {
		if _, err := broadcastNumbers(list); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestFaxBroadcast sends one document to three numbers. The first call
// is busy and goes again after the retry. All three faxes go, the spool
// file is removed after the last one, and the report comes by email
// with a CSV file.
func TestFaxBroadcast(t *testing.T) {
	dir := t.TempDir()
	tif, err := os.ReadFile("../../media/fax/testdata/gopher.tif")
	if err != nil {
		t.Fatal(err)
	}
	smtpAddr, reports := mailertest.Server(t)
	socket := filepath.Join(dir, "bus.sock")
	h := &dialHost{host: host{socket: socket, fax: &FaxConfig{
		SMTP: mailer.SMTP{Addr: smtpAddr, From: "pbx@example.com"},
		Send: &FaxSendConfig{Target: "sip:{number}@pstn", Caller: "fax", Spool: filepath.Join(dir, "spool"), Retry: 1, Parallel: 3},
	}}, busy: 1}
	m, err := module.Load("app.worker", h)
	if err != nil {
		t.Fatal(err)
	}
	app := m.(*App)
	defer app.Close()
	if got := app.faxOut.cfg.BroadcastParallel; got != 2 {
		t.Errorf("broadcast_parallel %d, want 2", got)
	}
	opened := make(chan *bus.Open, 8)
	fakeFaxWorker(t, socket, "faxsend", 0, opened, "fax=1 send=1 result=NO_ERROR pages=1 rate=9600 file=x")
	for app.Workers() == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, err := app.SendFaxBroadcast(module.FaxBroadcast{Numbers: []string{"5551234"}}); err == nil {
		t.Error("a broadcast with no files is accepted")
	}
	id, err := app.SendFaxBroadcast(module.FaxBroadcast{
		Name: "prices", Numbers: []string{"5551001\n5551002\n5551003"}, By: "admin", Notify: "ann@example.com",
		Files: []module.FaxFile{{Name: "a.tif", Data: tif}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var file string
	for range 3 {
		select {
		case o := <-opened:
			file, _, _ = strings.Cut(o.Args, " ")
		case <-time.After(10 * time.Second):
			t.Fatal("no fax call")
		}
	}
	var report string
	select {
	case report = <-reports:
	case <-time.After(10 * time.Second):
		t.Fatal("no report")
	}
	msg, _ := mail.ReadMessage(strings.NewReader(report))
	if s := msg.Header.Get("Subject"); s != "Fax broadcast prices: 3 of 3 sent" {
		t.Errorf("subject %q", s)
	}
	if !strings.Contains(report, ".csv") {
		t.Error("the report has no CSV file")
	}
	st, ok := app.FaxBroadcast(id)
	if !ok || !st.Done || st.Sent != 3 || st.Failed != 0 || len(st.Faxes) != 3 || st.Faxes[0].Number != "5551001" {
		t.Fatalf("status %+v", st)
	}
	if list := app.FaxBroadcasts(); len(list) != 1 || list[0].ID != id || list[0].Faxes != nil {
		t.Errorf("broadcasts %+v", list)
	}
	if len(app.Faxes()) != 0 {
		t.Error("the broadcast faxes are in the list of single faxes")
	}
	csv := string(st.CSV())
	if !strings.HasPrefix(csv, "number,state,pages,tries,problem,updated\n") || strings.Count(csv, ",sent,1,") != 3 {
		t.Errorf("csv %q", csv)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("the spool file stays after the broadcast")
	}
}

// TestBroadcastSlots checks that the broadcast faxes take at most
// BroadcastParallel lines, so that a single fax gets a line.
func TestBroadcastSlots(t *testing.T) {
	fs := &faxSender{slot: make(chan struct{}, 2), bc: make(chan struct{}, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	b := &faxJob{broadcast: true}
	if !fs.acquire(ctx, b) {
		t.Fatal("the first broadcast fax waits")
	}
	if fs.acquire(ctx, &faxJob{broadcast: true}) {
		t.Fatal("a second broadcast fax got a line")
	}
	if !fs.acquire(context.Background(), &faxJob{}) {
		t.Fatal("a single fax waits")
	}
	fs.release(b)
	if len(fs.bc) != 0 || len(fs.slot) != 1 {
		t.Errorf("slots %d %d", len(fs.bc), len(fs.slot))
	}
}
