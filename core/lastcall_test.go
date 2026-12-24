package core

import (
	"testing"
	"time"

	"github.com/D-Modem/pbx/module"
)

// TestLastCalls checks the three kinds of last calls: only an answered
// call to a local user is the last answered call, a call that rang is
// the last caller, and only a call of a user through a dial app is the
// last dialled number.
func TestLastCalls(t *testing.T) {
	local := func(target string) (string, bool) {
		if target == "sip:201" {
			return "201", true
		}
		return "", false
	}
	now := time.Now()
	var l lastCalls
	l.remember(module.CallRecord{ID: "a", Src: "+15550100", Peer: "sip:201"}, "201", []string{"201"}, local)
	l.remember(module.CallRecord{ID: "b", Peer: "sip:555@pstn", Answered: now}, "555", nil, local)
	if _, ok := get(&l, &l.answered, "201"); ok {
		t.Fatal("kept a call that 201 did not answer")
	}
	if r, ok := get(&l, &l.rang, "201"); !ok || r.ID != "a" {
		t.Fatalf("last caller of 201: %q, %v; want a", r.ID, ok)
	}
	l.remember(module.CallRecord{ID: "c", Peer: "sip:201", Answered: now}, "201", nil, local)
	l.remember(module.CallRecord{ID: "d", Peer: "sip:201", Answered: now}, "201", nil, local)
	if r, ok := get(&l, &l.answered, "201"); !ok || r.ID != "d" {
		t.Fatalf("last call of 201: %q, %v; want d", r.ID, ok)
	}

	l.remember(module.CallRecord{Src: "202", Authenticated: true, App: "app.dial"}, "5550199", nil, local)
	l.remember(module.CallRecord{Src: "202", Authenticated: true, App: "app.vmmain"}, "*97", nil, local)
	l.remember(module.CallRecord{Src: "+15550100", Trunk: "pstn", App: "app.dial"}, "202", nil, local)
	if n, ok := get(&l, &l.dialled, "202"); !ok || n != "5550199" {
		t.Fatalf("last dialled of 202: %q, %v", n, ok)
	}
	if _, ok := get(&l, &l.dialled, "+15550100"); ok {
		t.Fatal("kept the number that a trunk caller dialled")
	}
}
