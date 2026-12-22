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
}

// jsonHost is the module.Host of a module with a JSON configuration.
type jsonHost struct {
	log *slog.Logger
	raw json.RawMessage
}

// Logger returns the logger of the instance.
func (h jsonHost) Logger() *slog.Logger { return h.log }

// Decode reads the JSON configuration into v. Unknown fields are an
// error, so that a typing error in the file does not go unseen.
func (h jsonHost) Decode(v any) error {
	if len(h.raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(h.raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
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
	host := func(id string) module.Host { return jsonHost{log: log.With("module", id)} }
	dp, err := core.NewDialplan(cfg.Routes, host)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dp.Close()) }()

	m, err := module.Load("channel.sip", jsonHost{log: log.With("module", "channel.sip"), raw: cfg.SIP})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, module.Close(m)) }()
	recv, ok := m.(module.Receiver)
	if !ok {
		return errors.New("channel.sip does not receive calls")
	}
	log.Info("dpbx: ready", "routes", len(cfg.Routes))
	return recv.Receive(ctx, dp)
}
