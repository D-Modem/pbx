package core

import (
	"testing"

	"github.com/D-Modem/pbx/module"
)

// TestPickup checks directed pickup, pickup of the oldest call, and
// that a call takes only one pick.
func TestPickup(t *testing.T) {
	s := NewSwitch(nil)
	if s.Pick("", module.Handoff{}) {
		t.Fatal("picked with no ringing call")
	}
	old, doneOld := s.Ringing("201", "202")
	young, doneYoung := s.Ringing("203")
	defer doneYoung()

	if !s.Pick("203", module.Handoff{Release: func(error) {}}) {
		t.Fatal("directed pickup failed")
	}
	if len(young) != 1 || len(old) != 0 {
		t.Fatal("the pick went to the wrong call")
	}
	if s.Pick("203", module.Handoff{}) {
		t.Fatal("a second pick of the same call")
	}
	if !s.Pick("", module.Handoff{}) || len(old) != 1 {
		t.Fatal("pickup of the oldest call failed")
	}
	doneOld()
	if s.Pick("201", module.Handoff{}) {
		t.Fatal("picked a call that stopped ringing")
	}
}

// TestPickAny checks that a group pickup takes the oldest call that
// rings a user of the group, and no call of other users.
func TestPickAny(t *testing.T) {
	s := NewSwitch(nil)
	other, doneOther := s.Ringing("301")
	defer doneOther()
	old, doneOld := s.Ringing("202")
	defer doneOld()
	young, doneYoung := s.Ringing("201")
	defer doneYoung()
	group := []string{"201", "202"}
	if !s.PickAny(group, module.Handoff{}) || len(old) != 1 || len(young) != 0 || len(other) != 0 {
		t.Fatal("the group pick did not go to the oldest call of the group")
	}
	if !s.PickAny(group, module.Handoff{}) || len(young) != 1 {
		t.Fatal("the second group pick failed")
	}
	if s.PickAny(group, module.Handoff{}) || len(other) != 0 {
		t.Fatal("the group picked a call of another user")
	}
}
