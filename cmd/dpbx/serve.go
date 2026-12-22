package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
)

// fileConfig is the JSON configuration file of "dpbx -config". With a
// "store", the users, trunks and routes in the database are added to
// the ones in the file.
type fileConfig struct {
	// SIP is the configuration of channel.sip.
	SIP json.RawMessage `json:"sip"`
	// Routes maps a dialled number to an app, for calls from users.
	Routes map[string]core.Target `json:"routes"`
	// Incoming maps a dialled number to an app, for calls from trunks
	// and trusted addresses. If it is empty, those calls use Routes.
	Incoming map[string]core.Target `json:"incoming"`
	// Store is the database of the configuration; nil for none.
	Store *storeConfig `json:"store"`
	// Apps has the configuration of each app, by module ID, for
	// example "app.worker".
	Apps map[string]json.RawMessage `json:"apps"`
}

// jsonDecoder returns a decode function for a module's JSON
// configuration. Unknown fields are an error, so that a typing error in
// the file does not go unseen.
func jsonDecoder(raw json.RawMessage) func(v any) error {
	return func(v any) error {
		if len(raw) == 0 {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		return dec.Decode(v)
	}
}

// readConfig reads and decodes a configuration file.
//
//   - path: the file path.
func readConfig(path string) (*fileConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg fileConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &cfg, nil
}

// reconfigurer is a channel that can change its users and trunks while
// it runs (channel.sip).
type reconfigurer interface {
	Reconfigure(users map[string]string, trunks map[string]sip.TrunkConfig) error
}

// prepare adds the configuration of the store, if the file has one.
//
//   - cfg: the configuration from the file. prepare changes it.
//   - log: the root logger.
func prepare(ctx context.Context, cfg *fileConfig, log *slog.Logger) error {
	if cfg.Store == nil {
		return nil
	}
	n, err := loadStore(ctx, cfg)
	if err != nil {
		return err
	}
	log.Info("dpbx: configuration from the store", "database", cfg.Store.Database, "entries", n)
	return nil
}

// incomingRoutes returns the incoming routes of cfg, or nil if it has
// none, so that the dialplan uses the local routes for all calls.
func incomingRoutes(cfg *fileConfig) map[string]core.Target {
	if len(cfg.Incoming) == 0 {
		return nil
	}
	return cfg.Incoming
}

// serve loads channel.sip and the dialplan and receives calls until ctx
// ends.
//
//   - cfg: the configuration from the file.
//   - log: the root logger.
//   - reload: each value reads the configuration again with reread and
//     applies the users, trunks and routes. nil for no reload.
//   - reread: reads the configuration file again.
func serve(ctx context.Context, cfg *fileConfig, log *slog.Logger, reload <-chan struct{}, reread func() (*fileConfig, error)) (err error) {
	if err := prepare(ctx, cfg, log); err != nil {
		return err
	}
	sw := core.NewSwitch(log)
	m, err := module.Load("channel.sip", sw.Host("channel.sip", jsonDecoder(cfg.SIP)))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, module.Close(m)) }()
	ch, ok := m.(module.Channel)
	recv, ok2 := m.(module.Receiver)
	rc, ok3 := m.(reconfigurer)
	if !ok || !ok2 || !ok3 {
		return errors.New("channel.sip is not a receiving channel")
	}
	sw.AddChannel(ch)

	dp, err := core.NewDialplanIn(cfg.Routes, incomingRoutes(cfg), func(id string) module.Host { return sw.Host(id, jsonDecoder(cfg.Apps[id])) })
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dp.Close()) }()

	if reload != nil {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-reload:
					if err := apply(ctx, rc, dp, reread, log); err != nil {
						log.Error("dpbx: reload failed; the old configuration stays", "err", err)
					}
				}
			}
		}()
	}

	log.Info("dpbx: ready", "routes", len(cfg.Routes), "incoming", len(cfg.Incoming))
	return recv.Receive(ctx, dp)
}

// apply reads the configuration again and applies the users, trunks
// and routes. A change to the other settings needs a restart.
//
//   - rc: the SIP channel.
//   - dp: the dialplan.
//   - reread: reads the configuration file again.
func apply(ctx context.Context, rc reconfigurer, dp *core.Dialplan, reread func() (*fileConfig, error), log *slog.Logger) error {
	cfg, err := reread()
	if err != nil {
		return err
	}
	if err := prepare(ctx, cfg, log); err != nil {
		return err
	}
	var sc sip.Config
	if err := jsonDecoder(cfg.SIP)(&sc); err != nil {
		return fmt.Errorf("sip: %w", err)
	}
	if err := rc.Reconfigure(sc.Users, sc.Trunks); err != nil {
		return err
	}
	if err := dp.SetRoutes(cfg.Routes, incomingRoutes(cfg)); err != nil {
		return err
	}
	log.Info("dpbx: reloaded", "users", len(sc.Users), "trunks", len(sc.Trunks), "routes", len(cfg.Routes), "incoming", len(cfg.Incoming))
	return nil
}
