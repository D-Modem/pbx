package mqtt

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/api"
)

// fakePub keeps the published messages by topic.
type fakePub struct {
	mu   sync.Mutex
	msgs map[string]Message
}

func (f *fakePub) Publish(_ context.Context, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[m.Topic] = m
	return nil
}

func (f *fakePub) get(topic string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.msgs[topic]
	return string(m.Payload), ok
}

// fakeDeps are a switch with one call, one schedule and one door.
type fakeDeps struct {
	mu       sync.Mutex
	override string
	opened   []string
	dialled  chan string
}

func (f *fakeDeps) deps() api.Deps {
	return api.Deps{
		Calls: func() []core.CallInfo { return []core.CallInfo{{ID: "1"}} },
		Schedules: func() []api.Schedule {
			f.mu.Lock()
			defer f.mu.Unlock()
			return []api.Schedule{{Name: "office", Open: f.override != "closed", Override: f.override}}
		},
		SetSchedule: func(name, mode string) error {
			if name != "office" {
				return errors.New("no schedule")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.override = mode
			return nil
		},
		Doors: func() []string { return []string{"front"} },
		OpenDoor: func(_ context.Context, name string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.opened = append(f.opened, name)
			return nil
		},
		Originate: func(target, dest string, c guard.Caller, _ time.Duration) (string, <-chan error, error) {
			f.dialled <- target + ">" + dest + " " + c.User + "@" + c.Context
			return "id", nil, nil
		},
	}
}

func testCfg(t *testing.T, c Config) Config {
	t.Helper()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	return c
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestBridge(t *testing.T) {
	fd := &fakeDeps{override: "auto", dialled: make(chan string, 1)}
	pub := &fakePub{msgs: map[string]Message{}}
	b := NewBridge(testCfg(t, Config{Broker: "mqtt://localhost:1883", Control: true, HomeAssistant: true}), fd.deps(), pub, quiet)
	ctx := context.Background()
	b.Online(ctx)
	for topic, want := range map[string]string{
		"dpbx/status":                "online",
		"dpbx/calls/active":          "1",
		"dpbx/schedule/office/state": `{"name":"office","open":true,"override":"auto"}`,
	} {
		if got, _ := pub.get(topic); got != want {
			t.Errorf("%s: %q, want %q", topic, got, want)
		}
	}
	sel, ok := pub.get("homeassistant/select/dpbx_schedule_office_mode/config")
	if !ok || !strings.Contains(sel, `"command_topic":"dpbx/schedule/office/set"`) || !strings.Contains(sel, `"availability_topic":"dpbx/status"`) {
		t.Errorf("select discovery: %s", sel)
	}
	if _, ok := pub.get("homeassistant/button/dpbx_door_front/config"); !ok {
		t.Error("no door button")
	}

	if err := b.Command(ctx, "dpbx/schedule/office/set", []byte("closed")); err != nil {
		t.Fatal(err)
	}
	if got, _ := pub.get("dpbx/schedule/office/state"); got != `{"name":"office","open":false,"override":"closed"}` {
		t.Errorf("after set: %s", got)
	}
	if err := b.Command(ctx, "dpbx/door/front/open", []byte("open")); err != nil || len(fd.opened) != 1 {
		t.Errorf("door: %v %v", err, fd.opened)
	}
	if err := b.Command(ctx, "dpbx/originate", []byte(`{"target":"sip:201","exten":"15552234567"}`)); err != nil {
		t.Fatal(err)
	}
	if got := <-fd.dialled; got != "sip:201>15552234567 mqtt@local" {
		t.Errorf("originate: %s", got)
	}
	for _, bad := range [][2]string{{"dpbx/originate", `{"target":"201"}`}, {"dpbx/other", ""}, {"x/door/front/open", ""}} {
		if err := b.Command(ctx, bad[0], []byte(bad[1])); err == nil {
			t.Errorf("%s: no error", bad[0])
		}
	}

	// Without control: no commands, no command entities.
	pub2 := &fakePub{msgs: map[string]Message{}}
	ro := NewBridge(testCfg(t, Config{Broker: "mqtt://h:1883", HomeAssistant: true}), fd.deps(), pub2, quiet)
	ro.Online(ctx)
	if _, ok := pub2.get("homeassistant/button/dpbx_door_front/config"); ok || len(ro.Subscriptions()) != 0 {
		t.Error("a bridge with no control has command entities")
	}
	if err := ro.Command(ctx, "dpbx/door/front/open", nil); err == nil {
		t.Error("a bridge with no control ran a command")
	}
}

func TestValidate(t *testing.T) {
	for _, bad := range []Config{{Broker: "http://h"}, {Broker: "mqtt://"}, {Broker: "mqtt://h:1883", Topic: "a/#"}} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// TestBroker runs the bridge against a real broker in the test: the
// retained states, an event, and a command from another client.
func TestBroker(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	srv := mochi.New(&mochi.Options{InlineClient: true, Logger: quiet})
	srv.AddHook(new(auth.AllowHook), nil)
	if err := srv.AddListener(listeners.NewTCP(listeners.Config{ID: "t", Address: addr})); err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	got := make(chan string, 64)
	srv.Subscribe("dpbx/#", 1, func(_ *mochi.Client, _ packets.Subscription, pk packets.Packet) {
		got <- pk.TopicName + " " + string(pk.Payload)
	})
	fd := &fakeDeps{override: "auto", dialled: make(chan string, 1)}
	hub := api.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	wait, err := Start(ctx, testCfg(t, Config{Broker: "mqtt://" + addr, Control: true}), fd.deps(), hub, quiet)
	if err != nil {
		t.Fatal(err)
	}
	waitFor := func(want string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case m := <-got:
				if strings.HasPrefix(m, want) {
					return
				}
			case <-deadline:
				t.Fatalf("no message %q", want)
			}
		}
	}
	waitFor("dpbx/status online")
	waitFor("dpbx/schedule/office/state")
	// The subscription is in place when the states are out.
	time.Sleep(200 * time.Millisecond)
	hub.CallStarted(core.CallInfo{ID: "2", From: "+15550001111", Trunk: "pstn", Dest: "201", Start: time.Now()})
	waitFor(`dpbx/event/call.start {"type":"call.start"`)
	waitFor(`dpbx/calls/last {"from":"+15550001111"`)
	if err := srv.Publish("dpbx/schedule/office/set", []byte("closed"), false, 1); err != nil {
		t.Fatal(err)
	}
	waitFor(`dpbx/schedule/office/state {"name":"office","open":false,"override":"closed"}`)
	cancel()
	wait()
	waitFor("dpbx/status offline")
}
