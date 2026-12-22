package ppp

import (
	"context"
	"io"
)

// Forward copies IPv4 packets between a link and a device, for
// example a TUN interface, until ctx ends or one side fails. A Read of
// dev must return one packet. Close dev to stop a blocked Read.
//
//   - l: a link with IP up.
//   - dev: the network side.
func Forward(ctx context.Context, l *Link, dev io.ReadWriter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 2)
	go func() { // the network to the caller
		buf := make([]byte, MaxFrame)
		for {
			n, err := dev.Read(buf)
			if err != nil {
				errs <- err
				return
			}
			if err := l.WritePacket(buf[:n]); err != nil {
				errs <- err
				return
			}
		}
	}()
	go func() { // the caller to the network
		for {
			p, err := l.ReadPacket(ctx)
			if err != nil {
				errs <- err
				return
			}
			if _, err := dev.Write(p); err != nil {
				errs <- err
				return
			}
		}
	}()
	return <-errs
}
