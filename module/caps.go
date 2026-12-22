package module

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/D-Modem/pbx/media"
)

// Host is what the core gives to a module instance when it loads it.
type Host interface {
	// Logger returns the logger of the instance. Each record has the
	// module ID.
	Logger() *slog.Logger
	// Decode puts the configuration of the instance into v (a pointer
	// to a struct of the module).
	Decode(v any) error
}

// Leg is one side of a call: a SIP dialog, a DAHDI channel or a USB
// modem line.
type Leg interface {
	// ID returns a unique ID of the leg, for the logs and the CDR.
	ID() string
	// Media returns the audio of the leg.
	Media() media.Endpoint
	// Hangup ends the leg.
	//
	//   - cause: the Q.850 cause code, for example 16 (normal clearing).
	Hangup(ctx context.Context, cause int) error
}

// Call is an incoming leg that a dialplan application controls.
type Call interface {
	Leg
	// Answer answers the call, if it is not answered.
	Answer(ctx context.Context) error
	// SetMode sets the media mode of the call. Modem, fax and ISDN
	// data applications set media.ModeData before they answer.
	SetMode(mode media.Mode) error
}

// Channel is the capability of a channel driver (KindChannel).
type Channel interface {
	Module
	// Dial makes an outgoing leg.
	//
	//   - target: the address in the format of the driver, for
	//     example "sip:5551000@trunk" or "dahdi:1/1".
	Dial(ctx context.Context, target string) (Leg, error)
}

// Router sends an incoming call to its destination. The core
// implements it; a channel driver calls it for each new call.
type Router interface {
	// Route runs the dialplan for a call and returns when the call is
	// done with it.
	//
	//   - call: the incoming call. It is not answered yet.
	//   - dest: the dialled number or user, for example "600".
	Route(ctx context.Context, call Call, dest string) error
}

// Receiver is an optional interface of a channel driver that receives
// calls, for example a SIP listener.
type Receiver interface {
	// Receive runs the listener of the channel. It gives each incoming
	// call to r, in a new goroutine, until ctx ends.
	Receive(ctx context.Context, r Router) error
}

// App is the capability of a dialplan application (KindApp).
type App interface {
	Module
	// Run runs the application on a call. It returns when the
	// application is done with the call.
	//
	//   - call: the call to work on.
	//   - args: the arguments from the dialplan.
	Run(ctx context.Context, call Call, args []string) error
}

// Service is the capability of a background service (KindService).
type Service interface {
	Module
	// Run runs the service until ctx is cancelled.
	Run(ctx context.Context) error
}

// Optional lifecycle interfaces. A module implements only the ones that
// it needs. Load and Close call them in this order: Provision, Validate,
// (use), Close.
type (
	// Provisioner reads the configuration and gets resources.
	Provisioner interface{ Provision(host Host) error }
	// Validator makes sure the provisioned module is correct.
	Validator interface{ Validate() error }
	// Closer releases the resources of the module.
	Closer = io.Closer
)

// Load makes, provisions and validates one instance of a module.
//
//   - id: the module ID, for example "app.echo".
//   - host: the host of this instance.
//
// If Validate fails, Load closes the instance before it returns the error.
func Load(id string, host Host) (Module, error) {
	info, ok := Lookup(id)
	if !ok {
		return nil, fmt.Errorf("module: %q is not in this binary", id)
	}
	m := info.New()
	if p, ok := m.(Provisioner); ok {
		if err := p.Provision(host); err != nil {
			return nil, fmt.Errorf("module %s: provision: %w", id, err)
		}
	}
	if v, ok := m.(Validator); ok {
		if err := v.Validate(); err != nil {
			return nil, errors.Join(fmt.Errorf("module %s: validate: %w", id, err), Close(m))
		}
	}
	return m, nil
}

// Close closes a module instance if it implements Closer.
//
//   - m: the instance from Load.
func Close(m Module) error {
	if c, ok := m.(Closer); ok {
		return c.Close()
	}
	return nil
}
