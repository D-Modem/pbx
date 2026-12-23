package sip

import (
	"context"
	"testing"
	"time"
)

// TestOnRegister checks that a REGISTER goes to the OnRegister
// function, and that Learn adds and removes a binding.
func TestOnRegister(t *testing.T) {
	ch := startPBX(t, Config{Users: map[string]string{"201": "secret"}})
	got := make(chan Binding, 1)
	ch.OnRegister(func(user string, b Binding) {
		if user == "201" {
			got <- b
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if res, err := newPhone(t, "201", nil).register(ctx, ch, "secret"); err != nil || res.StatusCode != 200 {
		t.Fatalf("REGISTER: %v %v", res, err)
	}
	select {
	case b := <-got:
		if b.Contact == "" || b.Expires.Before(time.Now()) {
			t.Errorf("binding = %+v", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnRegister did not run")
	}

	b := Binding{Contact: "sip:202@192.0.2.2", Source: "192.0.2.2:5060", Expires: time.Now().Add(time.Minute)}
	ch.Learn("202", b)
	if r, ok := ch.Registered("202"); !ok || r.Contact != b.Contact {
		t.Errorf("after Learn: %+v %v", r, ok)
	}
	ch.Learn("202", Binding{})
	if _, ok := ch.Registered("202"); ok {
		t.Error("a removal did not remove the binding")
	}
}

// TestStandbyTrunk checks that a standby node does not register its
// trunks, and that it registers them when it becomes active.
func TestStandbyTrunk(t *testing.T) {
	users := make(chan string, 4)
	provider := newPhone(t, "itsp", &answerOpts{
		regAuth: newAuth("itsp", func(u string) (string, bool) { return "trunkpw", u == "acct" }),
		regUser: users,
	})
	cfg := trunkConfig(provider)
	ch := startPBX(t, cfg) // no registration yet
	ch.SetStandby(true)
	tc := cfg.Trunks["itsp"]
	tc.Register = true
	if err := ch.Reconfigure(nil, map[string]TrunkConfig{"itsp": tc}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-users:
		t.Fatal("a standby node registered its trunk")
	case <-time.After(300 * time.Millisecond):
	}
	ch.SetStandby(false)
	select {
	case <-users:
	case <-time.After(5 * time.Second):
		t.Fatal("the active node did not register its trunk")
	}
}
