package sip

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// hotDesks names the embedded interface, because its field name cannot
// be HotDesks, the name of a method.
type hotDesks = module.HotDesks

// oneDesk is a module.HotDesks with user 201 at desk1.
type oneDesk struct{ hotDesks }

func (oneDesk) UserDesk(user string) (string, bool) { return "desk1", user == "201" }

// TestDeskBinding checks that a call to a user at a desk rings the
// desk, and that a user with no registered desk keeps its own phone.
func TestDeskBinding(t *testing.T) {
	c := &Channel{reg: newRegistrar(nil), desks: oneDesk{}}
	c.reg.set("desk1", Binding{Contact: "sip:desk1@10.0.0.5"}, time.Minute)
	c.reg.set("202", Binding{Contact: "sip:202@10.0.0.6"}, time.Minute)
	if b, ok := c.binding("201"); !ok || b.Contact != "sip:desk1@10.0.0.5" {
		t.Errorf("201: %+v %v", b, ok)
	}
	if b, ok := c.binding("202"); !ok || b.Contact != "sip:202@10.0.0.6" {
		t.Errorf("202: %+v %v", b, ok)
	}
	// The desk phone is offline: 201 has no binding of its own.
	c.reg.set("desk1", Binding{}, 0)
	if _, ok := c.binding("201"); ok {
		t.Error("201 rings with the desk offline")
	}
	c.desks = nil
	if _, ok := c.binding("202"); !ok {
		t.Error("no desks: 202")
	}
}
