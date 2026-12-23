package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// TestDevices writes and reads devices, their lines and the unknown
// devices on SQLite in memory.
func TestDevices(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, "sqlite", "file:devices?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := s.Tenant(ctx, "a", true)
	other, _ := s.Tenant(ctx, "b", true)
	ext, err := s.AddExtension(ctx, tenant, store.Extension{Number: "201", Name: "Port 1", SIPUser: "201", SIPSecret: "pw", ModemSafe: true, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := s.AddExtension(ctx, other, store.Extension{Number: "201", Name: "B", SIPUser: "b201", SIPSecret: "pw", Enabled: true})

	d := store.Device{MAC: "000b82123456", Profile: "grandstream-dp75x", Model: "DP752", Name: "DECT", Token: "tok",
		Settings: map[string]string{"tz": "UTC"}, Enabled: true}
	if d.ID, err = s.AddDevice(ctx, tenant, d); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDevice(ctx, other, d); err == nil {
		t.Error("a MAC address was added two times")
	}
	if err := s.SetDeviceLines(ctx, tenant, d.ID, []store.DeviceLine{{Port: 1, Extension: store.Extension{ID: foreign}}}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a line of another tenant: %v", err)
	}
	if err := s.SetDeviceLines(ctx, tenant, d.ID, []store.DeviceLine{{Port: 1, Extension: store.Extension{ID: ext}, Settings: map[string]string{"ipei": "x1"}}}); err != nil {
		t.Fatal(err)
	}
	lines, err := s.DeviceLines(ctx, d.ID)
	if err != nil || len(lines) != 1 || lines[0].Extension.SIPSecret != "pw" || !lines[0].Extension.ModemSafe || lines[0].Settings["ipei"] != "x1" {
		t.Fatalf("lines = %+v, %v", lines, err)
	}

	if _, err := s.DeviceByIP(ctx, "10.0.0.9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeviceByIP before a fetch: %v", err)
	}
	if err := s.TouchDevice(ctx, d.ID, "10.0.0.9", "Grandstream DP752"); err != nil {
		t.Fatal(err)
	}
	got, err := s.DeviceByIP(ctx, "10.0.0.9")
	if err != nil || got.ID != d.ID || got.Tenant != tenant || got.Settings["tz"] != "UTC" || got.UserAgent != "Grandstream DP752" || got.LastFetch.IsZero() {
		t.Fatalf("DeviceByIP = %+v, %v", got, err)
	}

	got.Name = "Office DECT"
	if err := s.UpdateDevice(ctx, tenant, got); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDevice(ctx, other, got); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update from another tenant: %v", err)
	}
	if list, _ := s.ListDevices(ctx, tenant); len(list) != 1 || list[0].Name != "Office DECT" || list[0].IP != "10.0.0.9" {
		t.Errorf("list = %+v", list)
	}

	for range 2 {
		if err := s.NotePending(ctx, store.PendingDevice{MAC: "000b82ffffff", IP: "10.0.0.7", File: "cfg000b82ffffff.xml"}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := s.ListPending(ctx); err != nil || len(p) != 1 || p[0].IP != "10.0.0.7" {
		t.Errorf("pending = %+v, %v", p, err)
	}
	if err := s.DeletePending(ctx, "000b82ffffff"); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteDevice(ctx, other, d.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete from another tenant: %v", err)
	}
	if err := s.DeleteDevice(ctx, tenant, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDevice(ctx, tenant, d.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if ext, _ := s.ListExtensions(ctx, tenant); len(ext) != 1 {
		t.Error("the extension went with the device")
	}
}

// TestDeviceRandomSecrets checks that a new device with no token and no
// admin password gets random ones.
func TestDeviceRandomSecrets(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, "sqlite", "file:devrand?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(ctx, store.Migrations); err != nil {
		t.Fatal(err)
	}
	tenant, _ := s.Tenant(ctx, "a", true)
	var got [2]store.Device
	for i, mac := range []string{"000b82000001", "000b82000002"} {
		id, err := s.AddDevice(ctx, tenant, store.Device{MAC: mac, Profile: "p", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if got[i], err = s.GetDevice(ctx, tenant, id); err != nil {
			t.Fatal(err)
		}
		if len(got[i].Token) < 26 || len(got[i].AdminSecret) < 26 {
			t.Fatalf("device %d: token %q, admin %q", i, got[i].Token, got[i].AdminSecret)
		}
	}
	if got[0].Token == got[1].Token || got[0].AdminSecret == got[1].AdminSecret {
		t.Error("the random values are the same")
	}
}
