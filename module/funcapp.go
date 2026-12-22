package module

import "context"

// RunFunc is the Run method of an app as a function.
type RunFunc func(ctx context.Context, call Call, args []string) error

// RegisterApp registers an app that is one function. A package with
// many small apps uses it in place of one type for each app.
//
//   - id: the module ID, for example "app.say".
//   - provision: makes the run function from the host of the instance;
//     it can read the configuration and the capabilities of the host.
//     A nil host is possible in tests.
func RegisterApp(id string, provision func(host Host) (RunFunc, error)) {
	var info Info
	info = Info{ID: id, New: func() Module { return &funcApp{info: info, provision: provision} }}
	Register(info)
}

// funcApp is an app of RegisterApp.
type funcApp struct {
	info      Info
	provision func(Host) (RunFunc, error)
	run       RunFunc
}

// ModuleInfo returns the registry entry of the app.
func (a *funcApp) ModuleInfo() Info { return a.info }

// Provision makes the run function.
func (a *funcApp) Provision(host Host) error {
	run, err := a.provision(host)
	a.run = run
	return err
}

// Run runs the app on a call.
func (a *funcApp) Run(ctx context.Context, call Call, args []string) error {
	return a.run(ctx, call, args)
}
