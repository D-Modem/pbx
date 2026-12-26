// Package flow turns the call flows of the visual voice menu editor
// into dialplan routes. A flow is a graph of nodes: menus,
// announcements, time rules and targets. Each node becomes one route
// in the context of the flow, and each menu gets a context for its
// keys. The routes jump between the nodes with app.goto.
package flow

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/D-Modem/pbx/system/store"
)

// The node types.
const (
	TypeMenu      = "menu"      // says a prompt and waits for keys (app.menu)
	TypeSay       = "say"       // says a text, then goes to "next" or hangs up (app.say)
	TypeTime      = "time"      // goes to "open" or "closed" by a schedule (app.timecond)
	TypeDial      = "dial"      // calls a target (app.dial)
	TypeQueue     = "queue"     // puts the caller in a call queue (app.queue)
	TypeVoicemail = "voicemail" // the caller leaves a message (app.voicemail)
	TypeGoto      = "goto"      // goes to a number in a context (app.goto)
	TypeHangup    = "hangup"    // ends the call (app.hangup)
)

// Graph is a call flow as the editor saves it.
type Graph struct {
	Start string `json:"start"` // the ID of the first node
	Nodes []Node `json:"nodes"`
}

// Node is one box of the editor.
type Node struct {
	ID   string `json:"id"`   // "n" and a number, for example "n3"
	Type string `json:"type"` // one of the Type constants
	X    int    `json:"x"`    // the position of the box on the canvas, in pixels
	Y    int    `json:"y"`
	// Text is the words of a menu or an announcement.
	Text string `json:"text,omitempty"`
	// Target is the main argument of the node: the target of dial, the
	// queue, the voicemail box, the schedule of time, or
	// "context,number" of goto.
	Target string `json:"target,omitempty"`
	// Options are the "key=value" options of the app, for example
	// "digits" and "tries" of a menu or "lang" of a prompt.
	Options map[string]string `json:"options,omitempty"`
	// Next are the outputs: the keys of a menu (and "i" and "t"),
	// "next" of say, or "open" and "closed" of time. Each value is the
	// ID of a node.
	Next map[string]string `json:"next,omitempty"`
}

// nodeID is the form of a node ID.
var nodeID = regexp.MustCompile(`^n[0-9]{1,6}$`)

// NameRE is the form of a flow name: lower-case letters and digits,
// with single "-" between them. The flow contexts use "--", so that
// the contexts of two flows never mix.
var NameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// menuKey is the form of a key of a menu: keys, or a pattern that
// starts with "_", or "i" or "t".
var menuKey = regexp.MustCompile(`^([0-9*#]{1,20}|_[0-9*#XZN.\[\]-]{1,30}|i|t)$`)

// optionKey is the form of an option key and the characters that an
// option value cannot have: a value goes into one argument.
var (
	optionKey   = regexp.MustCompile(`^[a-z]{1,16}$`)
	allowedOpts = map[string][]string{
		TypeMenu: {"digits", "wait", "tries", "prompt", "lang", "sound"},
		TypeSay:  {"repeat", "prompt", "lang", "sound"},
		TypeDial: {"seconds"},
	}
)

// outputs returns the output names that a node type can have; nil for
// a menu (its keys) and for a node with no outputs.
func outputs(typ string) []string {
	switch typ {
	case TypeSay:
		return []string{"next"}
	case TypeTime:
		return []string{"open", "closed"}
	}
	return nil
}

// Context returns the context of the nodes of a flow.
func Context(name string) string { return "flow-" + name }

// menuContext returns the context of the keys of a menu node.
func menuContext(name, id string) string { return Context(name) + "--" + id }

// Validate checks a graph: the IDs, the types, the outputs, and that
// each output goes to a node of the graph.
func (g Graph) Validate() error {
	ids := make(map[string]bool, len(g.Nodes))
	for _, n := range g.Nodes {
		if !nodeID.MatchString(n.ID) {
			return fmt.Errorf("node %q: an ID is n and a number", n.ID)
		}
		if ids[n.ID] {
			return fmt.Errorf("node %s: two nodes have this ID", n.ID)
		}
		ids[n.ID] = true
	}
	if !ids[g.Start] {
		return errors.New("the flow has no start node")
	}
	for _, n := range g.Nodes {
		if err := n.validate(ids); err != nil {
			return fmt.Errorf("node %s: %w", n.ID, err)
		}
	}
	return nil
}

// validate checks one node.
//
//   - ids: the IDs of the nodes of the graph.
func (n Node) validate(ids map[string]bool) error {
	switch n.Type {
	case TypeMenu, TypeSay:
		if strings.TrimSpace(n.Text) == "" && n.Options["sound"] == "" && n.Options["prompt"] == "" {
			return errors.New("give the words, a sound or a prompt")
		}
	case TypeTime, TypeDial, TypeQueue, TypeGoto:
		if strings.TrimSpace(n.Target) == "" {
			return fmt.Errorf("a %s node needs a target", n.Type)
		}
	case TypeVoicemail, TypeHangup:
	default:
		return fmt.Errorf("the type %q is not known", n.Type)
	}
	if strings.ContainsAny(n.Target, "\n\r") || strings.ContainsAny(n.Text, "\n\r") {
		return errors.New("the text has a line break")
	}
	for k, v := range n.Options {
		if !optionKey.MatchString(k) || !slices.Contains(allowedOpts[n.Type], k) {
			return fmt.Errorf("the option %q is not for a %s node", k, n.Type)
		}
		if strings.ContainsAny(v, "\n\r") {
			return fmt.Errorf("the option %s has a line break", k)
		}
	}
	for out, to := range n.Next {
		if n.Type == TypeMenu {
			if !menuKey.MatchString(out) {
				return fmt.Errorf("%q is not a key, a pattern, i or t", out)
			}
		} else if !slices.Contains(outputs(n.Type), out) {
			return fmt.Errorf("a %s node has no output %q", n.Type, out)
		}
		if !ids[to] {
			return fmt.Errorf("the output %s goes to %q, which is not a node", out, to)
		}
	}
	return nil
}

// Compile returns the routes of a flow. The entry route sends the
// number to the start node; each node is a route in the flow context;
// each menu has a context with a route for each key. The editor keeps
// the routes of a flow apart from all other routes by their contexts
// (see Owns).
//
//   - name: the flow name (NameRE).
//   - entry: the context of the entry route (store direction).
//   - number: the number or pattern that starts the flow.
//   - g: the graph; Validate must accept it.
func Compile(name, entry, number string, g Graph) ([]store.Route, error) {
	if !NameRE.MatchString(name) {
		return nil, fmt.Errorf("flow name %q: use lower-case letters, digits and single -", name)
	}
	if err := g.Validate(); err != nil {
		return nil, err
	}
	ctx := Context(name)
	jump := func(to string) (string, []string) { return "app.goto", []string{ctx, to} }
	route := func(dir, pattern, app string, args []string) store.Route {
		return store.Route{Direction: dir, Pattern: pattern, App: app, Args: args, Enabled: true}
	}
	app, args := jump(g.Start)
	out := []store.Route{route(entry, number, app, args)}
	for _, n := range g.Nodes {
		app, args := n.app(name)
		out = append(out, route(ctx, n.ID, app, args))
		if n.Type != TypeMenu {
			continue
		}
		mc := menuContext(name, n.ID)
		for _, key := range slices.Sorted(maps.Keys(n.Next)) {
			app, args := jump(n.Next[key])
			out = append(out, route(mc, key, app, args))
		}
	}
	return out, nil
}

// app returns the app and the arguments of the route of a node.
//
//   - name: the flow name.
func (n Node) app(name string) (string, []string) {
	ctx := Context(name)
	opts := func() []string {
		var o []string
		for _, k := range slices.Sorted(maps.Keys(n.Options)) {
			if v := n.Options[k]; v != "" && k != "seconds" {
				o = append(o, k+"="+v)
			}
		}
		return o
	}
	switch n.Type {
	case TypeMenu:
		return "app.menu", append([]string{n.Text, "context=" + menuContext(name, n.ID)}, opts()...)
	case TypeSay:
		args := append([]string{n.Text}, opts()...)
		if to := n.Next["next"]; to != "" {
			args = append(args, "next="+ctx+","+to)
		}
		return "app.say", args
	case TypeTime:
		at := func(out string) string {
			if to := n.Next[out]; to != "" {
				return ctx + "," + to
			}
			return ""
		}
		return "app.timecond", []string{n.Target, at("open"), at("closed")}
	case TypeDial:
		args := []string{n.Target}
		if s := n.Options["seconds"]; s != "" {
			if _, err := strconv.Atoi(s); err == nil {
				args = append(args, s)
			}
		}
		return "app.dial", args
	case TypeQueue:
		return "app.queue", []string{n.Target}
	case TypeVoicemail:
		if n.Target == "" {
			return "app.voicemail", nil
		}
		return "app.voicemail", []string{n.Target}
	case TypeGoto:
		c, num, _ := strings.Cut(n.Target, ",")
		return "app.goto", []string{strings.TrimSpace(c), strings.TrimSpace(num)}
	}
	return "app.hangup", nil
}

// Owns tells if a route belongs to a flow: a route in the flow context
// or in a menu context of the flow, or the entry route (an app.goto to
// the flow context).
func Owns(name string, r store.Route) bool {
	ctx := Context(name)
	if r.Direction == ctx || strings.HasPrefix(r.Direction, ctx+"--") {
		return true
	}
	return r.App == "app.goto" && len(r.Args) > 0 && r.Args[0] == ctx
}
