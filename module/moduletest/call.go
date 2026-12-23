// Package moduletest has test helpers for modules.
package moduletest

import (
	"context"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/service/guard"
)

// Call is a module.Call that does nothing. A test embeds it and
// overrides the methods that it checks.
type Call struct {
	Mode     media.Mode    // set by SetMode
	Format   media.Format  // set by SetFormat
	Cause    int           // set by Hangup
	Rang     bool          // set by Ring
	Answered bool          // set by Answer
	From     *guard.Caller // the caller; nil is the authenticated user "test"
}

// The methods of Call record their arguments in the fields above.

func (c *Call) ID() string                            { return "test" }
func (c *Call) Media() media.Endpoint                 { return nil }
func (c *Call) Hangup(_ context.Context, n int) error { c.Cause = n; return nil }
func (c *Call) Caller() guard.Caller {
	if c.From != nil {
		return *c.From
	}
	return guard.Caller{Authenticated: true, User: "test"}
}
func (c *Call) Offered() []media.Format        { return []media.Format{media.G711u20, media.G711a20} }
func (c *Call) Ring(context.Context) error     { c.Rang = true; return nil }
func (c *Call) Answer(context.Context) error   { c.Answered = true; return nil }
func (c *Call) SetMode(m media.Mode) error     { c.Mode = m; return nil }
func (c *Call) SetFormat(f media.Format) error { c.Format = f; return nil }
