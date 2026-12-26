package flow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/system/store"
)

// sample is a flow: a time rule, a menu in office hours, and voicemail
// after hours.
const sample = `{"start":"n1","nodes":[
 {"id":"n1","type":"time","target":"office","next":{"open":"n2","closed":"n5"}},
 {"id":"n2","type":"menu","text":"Press 1 for sales, 2 for the BBS.","options":{"tries":"2"},"next":{"1":"n3","2":"n4","t":"n6"}},
 {"id":"n3","type":"dial","target":"sip:201","options":{"seconds":"30"}},
 {"id":"n4","type":"goto","target":"local, 600"},
 {"id":"n5","type":"say","text":"We are closed.","next":{"next":"n7"}},
 {"id":"n6","type":"hangup"},
 {"id":"n7","type":"voicemail","target":"201"}]}`

// find returns the route of a context and a pattern.
func find(rs []store.Route, dir, pattern string) (store.Route, bool) {
	i := slices.IndexFunc(rs, func(r store.Route) bool { return r.Direction == dir && r.Pattern == pattern })
	if i < 0 {
		return store.Route{}, false
	}
	return rs[i], true
}

func TestCompile(t *testing.T) {
	var g Graph
	if err := json.Unmarshal([]byte(sample), &g); err != nil {
		t.Fatal(err)
	}
	rs, err := Compile("main", "in", "15552234567", g)
	if err != nil {
		t.Fatal(err)
	}
	want := map[[2]string]string{
		{"in", "15552234567"}:  "app.goto flow-main n1",
		{"flow-main", "n1"}:    "app.timecond office flow-main,n2 flow-main,n5",
		{"flow-main", "n2"}:    "app.menu Press 1 for sales, 2 for the BBS.|context=flow-main--n2|tries=2",
		{"flow-main--n2", "1"}: "app.goto flow-main n3",
		{"flow-main--n2", "t"}: "app.goto flow-main n6",
		{"flow-main", "n3"}:    "app.dial sip:201 30",
		{"flow-main", "n4"}:    "app.goto local 600",
		{"flow-main", "n5"}:    "app.say We are closed.|next=flow-main,n7",
		{"flow-main", "n6"}:    "app.hangup",
		{"flow-main", "n7"}:    "app.voicemail 201",
	}
	for k, w := range want {
		r, ok := find(rs, k[0], k[1])
		if !ok {
			t.Errorf("no route %s %s", k[0], k[1])
			continue
		}
		sep := " "
		if r.App == "app.menu" || r.App == "app.say" {
			sep = "|"
		}
		got := strings.TrimSpace(r.App + " " + strings.Join(r.Args, sep))
		if got != w {
			t.Errorf("%s %s: %q, want %q", k[0], k[1], got, w)
		}
	}
	if len(rs) != 11 {
		t.Errorf("%d routes, want 11", len(rs))
	}
	for _, r := range rs {
		if !Owns("main", r) {
			t.Errorf("the flow does not own %+v", r)
		}
		if Owns("main-x", r) {
			t.Errorf("flow main-x owns %+v", r)
		}
	}
	if Owns("main", store.Route{Direction: "flow-main-x", Pattern: "n1"}) {
		t.Error("main owns a route of main-x")
	}
}

func TestValidate(t *testing.T) {
	for name, g := range map[string]Graph{
		"no start":     {Nodes: []Node{{ID: "n1", Type: TypeHangup}}},
		"bad id":       {Start: "x", Nodes: []Node{{ID: "x", Type: TypeHangup}}},
		"twice":        {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeHangup}, {ID: "n1", Type: TypeHangup}}},
		"bad type":     {Start: "n1", Nodes: []Node{{ID: "n1", Type: "fax"}}},
		"no text":      {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeMenu}}},
		"no target":    {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeDial}}},
		"bad key":      {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeMenu, Text: "x", Next: map[string]string{"1;": "n1"}}}},
		"bad output":   {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeTime, Target: "o", Next: map[string]string{"maybe": "n1"}}}},
		"missing node": {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeSay, Text: "x", Next: map[string]string{"next": "n9"}}}},
		"bad option":   {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeSay, Text: "x", Options: map[string]string{"context": "evil"}}}},
		"line break":   {Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeSay, Text: "a\nb"}}},
	} {
		if err := g.Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := Compile("Bad--Name", "in", "1", Graph{Start: "n1", Nodes: []Node{{ID: "n1", Type: TypeHangup}}}); err == nil {
		t.Error("a bad name: no error")
	}
}
