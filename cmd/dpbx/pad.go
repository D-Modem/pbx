package main

import (
	"context"
	"errors"
	"log/slog"
	"net"

	"github.com/D-Modem/pbx/service/pad"
)

// startPAD starts the X.25 PAD on its TCP address. It returns the
// function that stops it.
//
//   - ctx: ends the sessions.
//   - cfg: the "pad" object.
//   - log: the logger.
func startPAD(ctx context.Context, cfg pad.Config, log *slog.Logger) (stop func(), err error) {
	if cfg.Listen == "" {
		return nil, errors.New(`pad: "listen" is empty`)
	}
	p, err := pad.New(cfg, log)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithCancel(ctx)
	go p.Serve(pctx, ln)
	log.Info("pad: listening", "addr", cfg.Listen)
	return func() { cancel(); ln.Close() }, nil
}
