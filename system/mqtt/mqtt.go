// Package mqtt connects D-PBX to an MQTT broker (MQTT 5), for home and
// building automation such as Home Assistant, Node-RED or openHAB.
//
// D-PBX publishes the call events, the number of active calls, the last
// caller and the state of each time condition schedule. With "control"
// on, it also takes commands: set a schedule (day and night mode), open
// a door, and start a call. With "home_assistant" on, it publishes the
// discovery messages, so that Home Assistant makes the entities by
// itself.
//
// The topics, with the default base "dpbx":
//
//	dpbx/status                    "online" or "offline" (retained)
//	dpbx/event/<type>              each event of the event hub, as JSON
//	dpbx/calls/active              the number of active calls (retained)
//	dpbx/calls/last                the last call from a trunk, as JSON (retained)
//	dpbx/schedule/<name>/state     {"open": true, "override": "auto"} (retained)
//	dpbx/schedule/<name>/set       command: "open", "closed", "auto" or "toggle"
//	dpbx/door/<name>/open          command: any payload opens the door
//	dpbx/originate                 command: {"target": "sip:201", "exten": "15552234567"}
package mqtt

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/api"
)

// Config is the "mqtt" object.
type Config struct {
	Broker   string `json:"broker"`    // "mqtt://host:1883" or "mqtts://host:8883"
	User     string `json:"user"`      // empty: no log-in
	Password string `json:"password"`  //
	ClientID string `json:"client_id"` // default "dpbx"
	Topic    string `json:"topic"`     // the base of the topics; default "dpbx"
	// Control takes commands on the command topics. Anyone that can
	// publish to the broker can then open doors and start calls: use
	// the access control of the broker.
	Control bool `json:"control"`
	// HomeAssistant publishes the discovery messages of Home Assistant.
	HomeAssistant   bool   `json:"home_assistant"`
	DiscoveryPrefix string `json:"discovery_prefix"` // default "homeassistant"
	// Context is the dialplan context of calls that "originate"
	// starts; default "local".
	Context string `json:"context"`
}

// Message is one message to publish.
type Message struct {
	Topic   string
	Payload []byte
	Retain  bool
}

// Publisher sends messages to the broker. The client implements it,
// and tests replace it.
type Publisher interface {
	Publish(ctx context.Context, m Message) error
}

// stateEvery is the time between two publications of the states of the
// schedules, which can change with the time of day.
const stateEvery = 30 * time.Second

// Bridge makes the messages of D-PBX and runs the commands.
type Bridge struct {
	cfg  Config
	deps api.Deps
	pub  Publisher
	log  *slog.Logger

	mu        sync.Mutex
	schedules map[string]api.Schedule // the last published state of each schedule
}

// Validate checks the configuration and fills the defaults.
func (c *Config) Validate() error {
	u, err := url.Parse(c.Broker)
	if err != nil || (u.Scheme != "mqtt" && u.Scheme != "mqtts" && u.Scheme != "tcp" && u.Scheme != "ssl" && u.Scheme != "tls") || u.Host == "" {
		return fmt.Errorf("mqtt: broker %q must be mqtt://host:port or mqtts://host:port", c.Broker)
	}
	c.ClientID = cmp.Or(c.ClientID, "dpbx")
	c.Topic = strings.TrimSuffix(cmp.Or(c.Topic, "dpbx"), "/")
	c.DiscoveryPrefix = cmp.Or(c.DiscoveryPrefix, "homeassistant")
	c.Context = cmp.Or(c.Context, "local")
	if strings.ContainsAny(c.Topic, "+#") {
		return fmt.Errorf("mqtt: topic %q has a wildcard", c.Topic)
	}
	return nil
}

// NewBridge makes a bridge. cfg must be valid.
//
//   - deps: what D-PBX gives: the calls, the schedules, the doors and
//     originate, as for the control API.
func NewBridge(cfg Config, deps api.Deps, pub Publisher, log *slog.Logger) *Bridge {
	return &Bridge{cfg: cfg, deps: deps, pub: pub, log: log, schedules: map[string]api.Schedule{}}
}

// topic returns a topic under the base.
func (b *Bridge) topic(parts ...string) string {
	return b.cfg.Topic + "/" + strings.Join(parts, "/")
}

// publish sends a message; an error goes to the log.
func (b *Bridge) publish(ctx context.Context, topic string, v any, retain bool) {
	var payload []byte
	switch x := v.(type) {
	case string:
		payload = []byte(x)
	default:
		var err error
		if payload, err = json.Marshal(v); err != nil {
			b.log.Warn("mqtt: encode", "topic", topic, "err", err)
			return
		}
	}
	if err := b.pub.Publish(ctx, Message{Topic: topic, Payload: payload, Retain: retain}); err != nil {
		b.log.Warn("mqtt: publish", "topic", topic, "err", err)
	}
}

// Online publishes the state after each connection: the status, the
// discovery messages, the active calls and the schedules.
func (b *Bridge) Online(ctx context.Context) {
	b.publish(ctx, b.topic("status"), "online", true)
	if b.cfg.HomeAssistant {
		for _, m := range b.discovery() {
			if err := b.pub.Publish(ctx, m); err != nil {
				b.log.Warn("mqtt: publish", "topic", m.Topic, "err", err)
			}
		}
	}
	b.publishCalls(ctx)
	b.mu.Lock()
	clear(b.schedules) // publish all states again
	b.mu.Unlock()
	b.publishSchedules(ctx)
}

// publishCalls publishes the number of active calls.
func (b *Bridge) publishCalls(ctx context.Context) {
	if b.deps.Calls != nil {
		b.publish(ctx, b.topic("calls", "active"), fmt.Sprint(len(b.deps.Calls())), true)
	}
}

// publishSchedules publishes the state of each schedule that changed.
func (b *Bridge) publishSchedules(ctx context.Context) {
	if b.deps.Schedules == nil {
		return
	}
	for _, s := range b.deps.Schedules() {
		b.mu.Lock()
		same := b.schedules[s.Name] == s
		b.schedules[s.Name] = s
		b.mu.Unlock()
		if !same {
			b.publish(ctx, b.topic("schedule", s.Name, "state"), s, true)
		}
	}
}

// Run publishes each event of the hub and the states of the schedules
// until ctx ends.
func (b *Bridge) Run(ctx context.Context, events <-chan api.Event) {
	t := time.NewTicker(stateEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-events:
			b.publish(ctx, b.topic("event", e.Type), e, false)
			switch e.Type {
			case "call.start":
				b.publishCalls(ctx)
				if c := e.Call; c != nil && c.Trunk != "" {
					b.publish(ctx, b.topic("calls", "last"), map[string]any{"from": c.From, "to": c.Dest, "trunk": c.Trunk, "time": c.Start}, true)
				}
			case "call.end":
				b.publishCalls(ctx)
			}
		case <-t.C:
			b.publishSchedules(ctx)
		}
	}
}

// Subscriptions returns the command topics to subscribe to; none
// without "control".
func (b *Bridge) Subscriptions() []string {
	if !b.cfg.Control {
		return nil
	}
	return []string{b.topic("schedule", "+", "set"), b.topic("door", "+", "open"), b.topic("originate")}
}

// errUnknown tells that a topic is not a command topic.
var errUnknown = errors.New("mqtt: not a command topic")

// Command runs the command of one received message.
func (b *Bridge) Command(ctx context.Context, topic string, payload []byte) error {
	if !b.cfg.Control {
		return errUnknown
	}
	rest, ok := strings.CutPrefix(topic, b.cfg.Topic+"/")
	if !ok {
		return errUnknown
	}
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 3 && parts[0] == "schedule" && parts[2] == "set" && b.deps.SetSchedule != nil:
		mode := strings.ToLower(strings.TrimSpace(string(payload)))
		if err := b.deps.SetSchedule(parts[1], mode); err != nil {
			return err
		}
		b.publishSchedules(ctx)
		return nil
	case len(parts) == 3 && parts[0] == "alert" && parts[2] == "send" && b.deps.SendAlert != nil:
		return b.deps.SendAlert(ctx, parts[1], "mqtt")
	case len(parts) == 3 && parts[0] == "door" && parts[2] == "open" && b.deps.OpenDoor != nil:
		return b.deps.OpenDoor(ctx, parts[1])
	case len(parts) == 1 && parts[0] == "originate" && b.deps.Originate != nil:
		// The same fields as POST /api/v1/originate.
		var req struct {
			Target string `json:"target"` // what to dial first, for example "sip:201"
			Exten  string `json:"exten"`  // the number to route the answered leg to
			Ring   int    `json:"ring"`   // ring seconds; default 30, at most 300
		}
		if err := json.Unmarshal(payload, &req); err != nil || !strings.Contains(req.Target, ":") || req.Exten == "" {
			return errors.New(`mqtt: originate needs {"target": "sip:201", "exten": "15552234567"}`)
		}
		ring := time.Duration(min(cmp.Or(req.Ring, 30), 300)) * time.Second
		caller := guard.Caller{User: "mqtt", Authenticated: true, Context: b.cfg.Context}
		// Originate returns when the target answers: do not hold the
		// receive loop of the client.
		go func() {
			if _, _, err := b.deps.Originate(req.Target, req.Exten, caller, ring); err != nil {
				b.log.Warn("mqtt: originate", "target", req.Target, "exten", req.Exten, "err", err)
			}
		}()
		return nil
	}
	return errUnknown
}
