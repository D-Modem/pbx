package main

import (
	"context"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/sip"
	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/trunkmon"
)

// sipTrunks gives the trunks of the SIP channel to the trunk tests.
type sipTrunks struct{ ch *sip.Channel }

// TrunkNames returns the names of all trunks.
func (t sipTrunks) TrunkNames() []string {
	var out []string
	for _, s := range t.ch.TrunkStatus() {
		out = append(out, s.Name)
	}
	return out
}

// Probe sends OPTIONS to each server of a trunk.
func (t sipTrunks) Probe(ctx context.Context, name string) ([]trunkmon.Probe, error) {
	probes, err := t.ch.TestTrunk(ctx, name)
	out := make([]trunkmon.Probe, len(probes))
	for i, p := range probes {
		out[i] = trunkmon.Probe{RTT: p.RTT, Status: p.Status}
	}
	return out, err
}

// startTrunkTests starts the scheduled trunk tests, if the configuration
// has "trunk_tests" and the SIP channel has trunks. It returns nil when
// it starts none.
//
//   - m: the SIP channel module.
//   - dial: makes the test calls: the switch.
//   - board: gets the alarms; nil for none.
func startTrunkTests(ctx context.Context, cfg *fileConfig, m module.Module, dial trunkmon.Dialer, board *alarm.Board) *trunkmon.Monitor {
	ch, ok := m.(*sip.Channel)
	if cfg.TrunkTests == nil || !ok {
		return nil
	}
	mon := trunkmon.New(*cfg.TrunkTests, sipTrunks{ch}, dial, board, nil)
	go mon.Run(ctx)
	return mon
}
