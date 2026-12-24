package core

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// TestLastCalls checks that only an answered call to a local user is
// kept, and that a newer call replaces an older one.
func TestLastCalls(t *testing.T) {
	local := func(target string) (string, bool) {
		if target == "sip:201" {
			return "201", true
		}
		return "", false
	}
	now := time.Now()
	var l lastCalls
	l.remember(module.CallRecord{ID: "a", Peer: "sip:201"}, local)                     // not answered
	l.remember(module.CallRecord{ID: "b", Peer: "sip:555@pstn", Answered: now}, local) // a trunk
	if _, ok := l.get("201"); ok {
		t.Fatal("kept a call that 201 did not answer")
	}
	l.remember(module.CallRecord{ID: "c", Peer: "sip:201", Answered: now}, local)
	l.remember(module.CallRecord{ID: "d", Peer: "sip:201", Answered: now}, local)
	if r, ok := l.get("201"); !ok || r.ID != "d" {
		t.Fatalf("last call of 201: %q, %v; want d", r.ID, ok)
	}
}
