package jump

import (
	"context"
	"errors"
	"testing"

	"github.com/D-Modem/pbx/module"
)

// fakeLookups has one source "crm" with one record.
type fakeLookups struct{}

// Lookup returns the record of +1555 in "crm".
func (fakeLookups) Lookup(_ context.Context, source, key string) (map[string]string, error) {
	if source != "crm" {
		return nil, errors.New("no source")
	}
	if key == "+1555" {
		return map[string]string{"queue": "gold", "bad": "x y"}, nil
	}
	return nil, nil
}

// Store does nothing.
func (fakeLookups) Store(context.Context, string, map[string]string) error { return nil }

func TestLookup(t *testing.T) {
	cases := []struct {
		args []string
		want string // "context,exten", or "" for an error
	}{
		{[]string{"crm", "+1555", "field=queue", "prefix=q-"}, ",q-gold"},
		{[]string{"crm", "+1555", "field=queue", "context=vip"}, "vip,gold"},
		{[]string{"crm", "+1000", "field=queue", "fallback=q-std"}, ",q-std"},
		{[]string{"crm", "+1555", "field=bad", "fallback=q-std"}, ",q-std"},
		{[]string{"nope", "+1555", "field=queue", "fallback=q-std"}, ",q-std"},
		{[]string{"crm", "+1000", "field=queue"}, ""},
		{[]string{"crm", "field=queue"}, ""},
		{[]string{"crm", "+1555", "field=queue", "go=x"}, ""},
	}
	for _, c := range cases {
		err := runLookup(context.Background(), fakeLookups{}, c.args)
		g, ok := errors.AsType[*module.Goto](err)
		switch {
		case c.want == "" && ok:
			t.Errorf("%v: goto %s,%s, want an error", c.args, g.Context, g.Exten)
		case c.want != "" && (!ok || g.Context+","+g.Exten != c.want):
			t.Errorf("%v: %v, want %s", c.args, err, c.want)
		}
	}
}
