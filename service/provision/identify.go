package provision

import (
	"context"
	"errors"

	"github.com/D-Modem/pbx/system/store"
)

// Identifier finds the device of a file request. It returns ErrNotFound
// if it finds none.
//
//   - s: the store.
//   - r: the request.
//   - caps: the placeholder values of the file name, for example "mac".
type Identifier func(ctx context.Context, s Store, r Request, caps map[string]string) (store.Device, error)

// identifiers are the identify methods by name.
var identifiers = map[string]Identifier{
	// path-mac: the MAC address in the file name.
	"path-mac": func(ctx context.Context, s Store, _ Request, caps map[string]string) (store.Device, error) {
		mac := caps["mac"]
		if mac == "" {
			return store.Device{}, ErrNotFound
		}
		return notFound(s.DeviceByMAC(ctx, mac))
	},
	// source-ip: the device whose last fetch came from the same address.
	// A device must first fetch a file by another method, or the sysop
	// must set its address.
	"source-ip": func(ctx context.Context, s Store, r Request, _ map[string]string) (store.Device, error) {
		return notFound(s.DeviceByIP(ctx, r.Remote.Unmap().String()))
	},
}

// RegisterIdentifier adds an identify method that manifests can name.
// Call it before LoadCatalog, for example from an init function.
func RegisterIdentifier(name string, id Identifier) { identifiers[name] = id }

// identify runs the identify methods of a file in order, and returns
// the first device found.
func (s *Server) identify(ctx context.Context, p *Profile, f FileSpec, r Request, caps map[string]string) (store.Device, error) {
	for _, name := range f.identify(p.Manifest) {
		d, err := identifiers[name](ctx, s.store, r, caps)
		if !errors.Is(err, ErrNotFound) {
			return d, err
		}
	}
	return store.Device{}, ErrNotFound
}

// notFound changes store.ErrNotFound to ErrNotFound.
func notFound(d store.Device, err error) (store.Device, error) {
	if errors.Is(err, store.ErrNotFound) {
		err = ErrNotFound
	}
	return d, err
}
