package main

import (
	"context"
	"log/slog"
	"testing"
)

// TestProvisionExample reads the provisioning example and checks its
// networks.
func TestProvisionExample(t *testing.T) {
	cfg, err := readConfig("../../examples/dpbx-provision.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Networks.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Provision == nil || cfg.Provision.Network != "voice" {
		t.Fatalf("provision = %+v", cfg.Provision)
	}
	cfg.Store = nil
	if _, _, err := startProvision(context.Background(), cfg, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("provisioning started with no store")
	}
}
