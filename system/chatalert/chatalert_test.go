package chatalert

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/notice"
)

func testRoom(c Config) *room {
	if len(c.Alerts) == 0 {
		c.Alerts = defaultKinds
	}
	if c.MinMOS == 0 {
		c.MinMOS = 3.5
	}
	return &room{Config: c}
}

func TestAlert(t *testing.T) {
	start := time.Date(2026, 12, 24, 14, 5, 0, 0, time.Local)
	missed := api.Event{Type: "call.end", Record: &api.Record{Src: "+15550001111", Dst: "15552234567", Trunk: "pstn", Mode: "voice", Started: start, Ended: start.Add(20 * time.Second)}}
	answered := *missed.Record
	answered.Answered = &start
	answered.Quality = &api.Quality{MOS: 2.9}
	vm := api.Event{Type: "voicemail.message", Data: map[string]any{"mailbox": "201", "from": "+15550001111", "from_name": "Ann", "seconds": 12}}
	em := api.Event{Type: "emergency.call", Data: map[string]any{"text": "EMERGENCY: 201 called 911"}}
	start2 := api.Event{Type: "call.start", Call: &api.Call{From: "", Trunk: "pstn", Dest: "15552234567"}}

	r := testRoom(Config{})
	for _, c := range []struct {
		e    api.Event
		want string
	}{
		{missed, "📵 Missed call from +15550001111 to 15552234567 at 14:05"},
		{vm, "📼 New voicemail for 201 from Ann (+15550001111), 12 s"},
		{em, "🚨 EMERGENCY: 201 called 911"},
		{api.Event{Type: "call.end", Record: &answered}, ""}, // quality is not a default alert
		{start2, ""},
	} {
		if got, _ := r.alert(c.e); got != c.want {
			t.Errorf("%s: %q, want %q", c.e.Type, got, c.want)
		}
	}
	all := testRoom(Config{Alerts: Kinds, Numbers: []string{"15552234567"}})
	if got, _ := all.alert(api.Event{Type: "call.end", Record: &answered}); !strings.HasPrefix(got, "⚠️ Poor call quality (MOS 2.9)") {
		t.Errorf("quality: %q", got)
	}
	if got, _ := all.alert(start2); got != "📞 Call from an unknown number to 15552234567" {
		t.Errorf("call: %q", got)
	}
	if _, ok := all.alert(vm); ok {
		t.Error("a mailbox that is not in numbers got an alert")
	}
}

func TestValidate(t *testing.T) {
	if err := (Config{Type: "slack", URL: "https://hooks.slack.com/services/x"}).Validate(); err != nil {
		t.Error(err)
	}
	for _, bad := range []Config{
		{Type: "irc", URL: "https://x"},
		{Type: "slack", URL: "http://hooks.slack.com/x"},
		{Type: "slack", URL: "https://x", Alerts: []string{"everything"}},
	} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// TestPost posts a missed call to a fake room of each type.
func TestPost(t *testing.T) {
	got := make(chan map[string]any, 8)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		body["path"] = r.URL.Path
		got <- body
	}))
	defer srv.Close()
	hub := api.NewHub()
	var cfgs []Config
	for _, typ := range []string{"slack", "teams", "discord"} {
		cfgs = append(cfgs, Config{Type: typ, URL: srv.URL + "/" + typ, Prefix: "[HQ]"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	wait := start(ctx, hub, cfgs, log, srv.Client())
	hub.CallStarted(core.CallInfo{ID: "1", Trunk: "pstn", Dest: "201", Start: time.Now()}) // no alert
	hub.RecordCall(module.CallRecord{ID: "1", Src: "+15550001111", Dst: "201", Trunk: "pstn", Mode: "voice", Started: time.Now(), Ended: time.Now()})
	texts := map[string]string{}
	for range 3 {
		select {
		case b := <-got:
			raw, _ := json.Marshal(b)
			texts[b["path"].(string)] = string(raw)
		case <-time.After(5 * time.Second):
			t.Fatal("no post")
		}
	}
	cancel()
	wait()
	for path, want := range map[string]string{
		"/slack":   `"text":"[HQ] 📵 Missed call from +15550001111 to 201`,
		"/discord": `"content":"[HQ] 📵 Missed call`,
		"/teams":   `"type":"AdaptiveCard"`,
	} {
		if !strings.Contains(texts[path], want) {
			t.Errorf("%s: %s, want %s", path, texts[path], want)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("ab€", 3); got != "ab" {
		t.Errorf("truncate %q", got)
	}
}

// TestAlarmAlerts checks the alarm alerts and min_severity.
func TestAlarmAlerts(t *testing.T) {
	r := &room{Config: Config{Alerts: []string{notice.Alarm}, MinSeverity: "major"}}
	r.minSev = alarm.Major
	ev := func(kind string, sev, from alarm.Severity) api.Event {
		return api.Event{Type: "alarm." + kind, Data: notice.AlarmEvent{Alarm: alarm.Alarm{Source: "trunk", Object: "telnyx", Severity: sev, Text: "registration failed: 403"}, From: from}}
	}
	cases := []struct {
		e    api.Event
		want string
	}{
		{ev(alarm.Raise, alarm.Critical, 0), "🔴 CRITICAL alarm: trunk telnyx: registration failed: 403"},
		{ev(alarm.Raise, alarm.Minor, 0), ""},
		{ev(alarm.Change, alarm.Minor, alarm.Major), "🟡 MINOR alarm (was MAJOR): trunk telnyx: registration failed: 403"},
		{ev(alarm.Clear, alarm.Cleared, alarm.Critical), "✅ Cleared CRITICAL alarm: trunk telnyx"},
		{ev(alarm.Ack, alarm.Critical, alarm.Critical), ""},
	}
	for _, c := range cases {
		got, ok := r.alert(c.e)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, want %q", c.e.Type, got, c.want)
		}
	}
	if err := (Config{Type: "slack", URL: "https://x", MinSeverity: "red"}).Validate(); err == nil {
		t.Error("min_severity red is accepted")
	}
}
