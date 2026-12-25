package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/D-Modem/pbx/system/alarm"
	"github.com/D-Modem/pbx/system/snmp"
)

// TestStartSNMP checks that a bad "snmp" object stops the start, and
// that no object starts nothing.
func TestStartSNMP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, log := alarm.New(0), slog.New(slog.DiscardHandler)
	if err := startSNMP(ctx, &fileConfig{}, b, log); err != nil {
		t.Error(err)
	}
	bad := &fileConfig{SNMP: &snmp.Config{Traps: []snmp.TrapConfig{{Addr: "nms", Version: "1"}}}}
	if startSNMP(ctx, bad, b, log) == nil {
		t.Error("a bad trap version is accepted")
	}
	good := &fileConfig{SNMP: &snmp.Config{Listen: "127.0.0.1:0", Community: "c"}}
	if err := startSNMP(ctx, good, b, log); err != nil {
		t.Error(err)
	}
}
