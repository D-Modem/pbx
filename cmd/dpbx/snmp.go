package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/D-Modem/pbx/internal/buildinfo"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/snmp"
)

// startSNMP starts the SNMP agent, if the configuration has "snmp". The
// agent serves the status and the alarms of board and sends the alarm
// traps until ctx ends.
//
//   - cfg: the configuration file.
//   - board: the alarm board.
//   - log: the log of the agent.
func startSNMP(ctx context.Context, cfg *fileConfig, board *alarm.Board, log *slog.Logger) error {
	if cfg.SNMP == nil {
		return nil
	}
	scfg := *cfg.SNMP
	var err error
	if scfg.Listen, err = onNetwork(cfg.Networks, scfg.Network, scfg.Listen, "127.0.0.1:161"); err != nil {
		return err
	}
	host, _ := os.Hostname()
	sys := snmp.System{Descr: buildinfo.UserAgent(), Name: host, Started: time.Now()}
	a, err := snmp.New(scfg, sys, board, log)
	if err != nil {
		return err
	}
	conn, err := a.Listen()
	if err != nil {
		return err
	}
	log.Info("dpbx: SNMP agent", "addr", conn.LocalAddr().String(), "traps", len(scfg.Traps))
	go func() {
		if err := a.Serve(ctx, conn); err != nil {
			log.Error("dpbx: SNMP agent", "err", err)
		}
	}()
	return nil
}
