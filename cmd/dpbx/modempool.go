package main

import (
	"context"
	"log/slog"
	"net"

	"github.com/D-Modem/pbx/service/modempool"
)

// startModemPool starts the dial-out modem pool on its TCP address. It
// returns the function that stops it.
//
//   - ctx: ends the sessions.
//   - cfg: the "modem_pool" object.
//   - sw: the switch, which makes the calls of the modems.
//   - log: the logger.
func startModemPool(ctx context.Context, cfg modempool.Config, sw modempool.Dialer, log *slog.Logger) (stop func(), err error) {
	p, err := modempool.New(cfg, sw, log)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithCancel(ctx)
	go p.Serve(pctx, ln)
	log.Info("modem_pool: listening", "addr", cfg.Listen)
	return func() { cancel(); ln.Close() }, nil
}
