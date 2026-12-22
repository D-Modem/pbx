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
)

// fileConfig is the JSON configuration file of "dpbx -config". It is a
// first, small format; the database schema replaces it in a later phase.
type fileConfig struct {
	// SIP is the configuration of channel.sip.
	SIP json.RawMessage `json:"sip"`
	// Routes maps a dialled number to an app.
	Routes map[string]core.Target `json:"routes"`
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

// serve loads channel.sip and the dialplan and receives calls until ctx
// ends.
//
//   - cfg: the configuration from the file.
//   - log: the root logger.
func serve(ctx context.Context, cfg *fileConfig, log *slog.Logger) (err error) {
	sw := core.NewSwitch(log)
	m, err := module.Load("channel.sip", sw.Host("channel.sip", jsonDecoder(cfg.SIP)))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, module.Close(m)) }()
	ch, ok := m.(module.Channel)
	recv, ok2 := m.(module.Receiver)
	if !ok || !ok2 {
		return errors.New("channel.sip is not a receiving channel")
	}
	sw.AddChannel(ch)

	dp, err := core.NewDialplan(cfg.Routes, func(id string) module.Host { return sw.Host(id, jsonDecoder(cfg.Apps[id])) })
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dp.Close()) }()

	log.Info("dpbx: ready", "routes", len(cfg.Routes))
	return recv.Receive(ctx, dp)
}
