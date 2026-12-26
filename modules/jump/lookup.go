package jump

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/D-Modem/pbx/module"
)

func init() { module.RegisterApp("app.lookup", provisionLookup) }

// provisionLookup makes app.lookup. The host must give the named
// lookup sources (module.Lookups).
func provisionLookup(host module.Host) (module.RunFunc, error) {
	l, ok := host.(module.Lookups)
	if !ok {
		return nil, errors.New("app.lookup: the host has no lookup sources")
	}
	return func(ctx context.Context, _ module.Call, args []string) error { return runLookup(ctx, l, args) }, nil
}

// lookupArgs are the arguments of app.lookup.
type lookupArgs struct {
	source, key       string
	field, prefix     string
	context, fallback string
}

// parseLookup reads the arguments of app.lookup:
//
//	SOURCE KEY field=F [prefix=P] [context=C] [fallback=N]
func parseLookup(args []string) (lookupArgs, error) {
	var a lookupArgs
	var pos []string
	for _, s := range args {
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			pos = append(pos, s)
			continue
		}
		switch k {
		case "field":
			a.field = v
		case "prefix":
			a.prefix = v
		case "context":
			a.context = v
		case "fallback":
			a.fallback = v
		default:
			return a, fmt.Errorf("app.lookup: no argument %q", k)
		}
	}
	if len(pos) != 2 || a.field == "" {
		return a, errors.New("app.lookup: give SOURCE KEY field=FIELD")
	}
	a.source, a.key = pos[0], pos[1]
	return a, nil
}

// runLookup is app.lookup: it reads the record of a key in a source and
// goes to the route of one field. For example, a field "queue" with the
// value "gold" and prefix=q- goes to the number "q-gold". A key with no
// record, an empty field or an error of the source goes to fallback;
// with no fallback, the error stops the call.
//
//   - l: the lookup sources of the host.
//   - args: SOURCE KEY field=FIELD [prefix=P] [context=C] [fallback=N].
func runLookup(ctx context.Context, l module.Lookups, args []string) error {
	a, err := parseLookup(args)
	if err != nil {
		return err
	}
	rec, err := l.Lookup(ctx, a.source, a.key)
	value := rec[a.field]
	if err == nil && value != "" && validExten(value) {
		return &module.Goto{Context: a.context, Exten: a.prefix + value}
	}
	if a.fallback == "" {
		if err == nil {
			err = fmt.Errorf("no usable %q for %q", a.field, a.key)
		}
		return fmt.Errorf("app.lookup %s: %w", a.source, err)
	}
	return &module.Goto{Context: a.context, Exten: a.fallback}
}

// validExten tells if a value can be a part of a number of a route:
// letters, digits and - _ . * # +, at most 64 characters. Other values
// go to the fallback, so that data cannot pick an odd route.
func validExten(v string) bool {
	if len(v) > 64 {
		return false
	}
	for _, r := range v {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune("-_.*#+", r)) {
			return false
		}
	}
	return true
}
