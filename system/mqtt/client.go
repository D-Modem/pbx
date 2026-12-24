package mqtt

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"

	"github.com/D-Modem/pbx/system/api"
)

// client is the connection to the broker. It reconnects by itself.
type client struct {
	cm atomic.Pointer[autopaho.ConnectionManager]
}

// Publish sends a message with QoS 1 and waits for the broker.
func (c *client) Publish(ctx context.Context, m Message) error {
	cm := c.cm.Load()
	if cm == nil {
		return errNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := cm.Publish(ctx, &paho.Publish{Topic: m.Topic, Payload: m.Payload, Retain: m.Retain, QoS: 1})
	return err
}

// errNotConnected tells that the client is not connected yet.
var errNotConnected = errors.New("mqtt: not connected to the broker")

// brokerURL returns the URL of the broker in the form of autopaho:
// "mqtt" or "tls".
func brokerURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	switch u.Scheme {
	case "mqtts", "ssl":
		u.Scheme = "tls"
	case "tcp":
		u.Scheme = "mqtt"
	}
	return u, nil
}

// Start connects to the broker and runs the bridge until ctx ends.
// D-PBX publishes "offline" on the status topic before it disconnects;
// the broker publishes it (the will) if the connection breaks. It
// returns a function that waits for the end of the connection.
//
//   - cfg: the "mqtt" object.
//   - deps: the calls, the schedules, the doors and originate.
//   - hub: the event hub.
func Start(ctx context.Context, cfg Config, deps api.Deps, hub *api.Hub, log *slog.Logger) (func(), error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	u, err := brokerURL(cfg.Broker)
	if err != nil {
		return nil, err
	}
	c := new(client)
	b := NewBridge(cfg, deps, c, log)
	status := b.topic("status")
	cc := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{u},
		TlsCfg:                        &tls.Config{MinVersion: tls.VersionTLS12},
		KeepAlive:                     30,
		CleanStartOnInitialConnection: true,
		ConnectUsername:               cfg.User,
		ConnectPassword:               []byte(cfg.Password),
		WillMessage:                   &paho.WillMessage{Topic: status, Payload: []byte("offline"), Retain: true, QoS: 1},
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			c.cm.Store(cm)
			log.Info("mqtt: connected", "broker", u.Redacted())
			go func() {
				if subs := b.Subscriptions(); len(subs) > 0 {
					opts := make([]paho.SubscribeOptions, len(subs))
					for i, s := range subs {
						opts[i] = paho.SubscribeOptions{Topic: s, QoS: 1}
					}
					if _, err := cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: opts}); err != nil {
						log.Warn("mqtt: subscribe", "err", err)
					}
				}
				b.Online(ctx)
			}()
		},
		OnConnectError: func(err error) { log.Warn("mqtt: connect", "broker", u.Redacted(), "err", err) },
		ClientConfig: paho.ClientConfig{
			ClientID: cfg.ClientID,
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(pr paho.PublishReceived) (bool, error) {
				topic, payload := pr.Packet.Topic, pr.Packet.Payload
				go func() {
					if err := b.Command(ctx, topic, payload); err != nil {
						log.Warn("mqtt: command", "topic", topic, "err", err)
					}
				}()
				return true, nil
			}},
		},
	}
	// The connection lives past ctx, so that the bridge can publish
	// "offline" when ctx ends.
	connCtx, connCancel := context.WithCancel(context.Background())
	cm, err := autopaho.NewConnection(connCtx, cc)
	if err != nil {
		connCancel()
		return nil, err
	}
	events, unsubscribe := hub.Subscribe(256, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer unsubscribe()
		b.Run(ctx, events)
		// ctx ended: say goodbye with a new context.
		bye, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		b.publish(bye, status, "offline", true)
		cm.Disconnect(bye)
		connCancel()
	}()
	return func() { <-done; <-cm.Done() }, nil
}
