package cdr

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/mailer"
	"github.com/D-Modem/pbx/system/store"
)

// fakeSMTP accepts one message on a local port and sends its data on
// got.
func fakeSMTP(t *testing.T) (addr string, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	out := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		reply := func(s string) { c.Write([]byte(s + "\r\n")) }
		reply("220 test")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case inData && line == ".\r\n":
				inData = false
				out <- data.String()
				reply("250 ok")
			case inData:
				data.WriteString(line)
			case strings.HasPrefix(line, "DATA"):
				inData = true
				reply("354 go")
			case strings.HasPrefix(line, "QUIT"):
				reply("221 bye")
				return
			default:
				reply("250 ok")
			}
		}
	}()
	return ln.Addr().String(), out
}

// TestReportConfig checks the defaults and the errors.
func TestReportConfig(t *testing.T) {
	c := ReportConfig{To: []string{"ann@example.com"}, SMTP: mailer.SMTP{Addr: "localhost:25", From: "pbx@example.com"}}
	if err := c.validate(); err != nil || c.At != "07:00" || c.Level != 20 {
		t.Errorf("defaults %+v %v", c, err)
	}
	for _, bad := range []ReportConfig{
		{SMTP: c.SMTP},
		{To: []string{"not an address"}, SMTP: c.SMTP},
		{To: c.To, At: "7 am", SMTP: c.SMTP},
		{To: c.To, SMTP: mailer.SMTP{Addr: "nohost"}},
	} {
		if bad.validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

// TestNextRun checks the next time of the report.
func TestNextRun(t *testing.T) {
	now := time.Date(2026, 12, 24, 6, 30, 0, 0, time.UTC)
	if got := nextRun(now, "07:00"); !got.Equal(time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("before the time: %v", got)
	}
	if got := nextRun(now, "06:30"); !got.Equal(time.Date(2026, 12, 25, 6, 30, 0, 0, time.UTC)) {
		t.Errorf("at the time: %v", got)
	}
}

// TestSendQueueReport sends the report of a day with one queue call.
func TestSendQueueReport(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := st.Tenant(ctx, "default", true)
	sink := NewStoreSink(st, tenant, nil)
	r := sample("q1")
	r.Peer, r.QueueResult = "sip:201", module.QueueAnswered
	if err := sink.Write(ctx, []module.CallRecord{r}); err != nil {
		t.Fatal(err)
	}
	addr, got := fakeSMTP(t)
	cfg := ReportConfig{To: []string{"ann@localhost"}, SMTP: mailer.SMTP{Addr: addr, From: "pbx@localhost"}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	// The run on the day after the call sends the report of its day.
	at := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	if err := sink.sendQueueReport(ctx, cfg, at); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-got:
		for _, want := range []string{"Call queues on 2026-12-23", "support", "sip:201"} {
			if !strings.Contains(msg, want) {
				t.Errorf("no %q in the message:\n%s", want, msg)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
	if err := sink.StartQueueReports(cfg, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil { // stops the reports
		t.Fatal(err)
	}
}
