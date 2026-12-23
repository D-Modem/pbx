package media

import "context"

// MaxDatagram is the largest packet that a packet endpoint reads.
const MaxDatagram = 1500

// PacketEndpoint is a source and sink of whole packets, for media that
// is not audio frames: for example T.38 fax over UDPTL. A bridge
// relays the packets with no change.
type PacketEndpoint interface {
	// ReadDatagram reads the next packet into buf and returns its
	// length.
	ReadDatagram(ctx context.Context, buf []byte) (int, error)
	// WriteDatagram sends one packet.
	WriteDatagram(ctx context.Context, pkt []byte) error
}

// RelayPackets connects two packet endpoints in both directions until
// ctx is cancelled or one direction stops. It returns the error of the
// direction that stopped first.
func RelayPackets(ctx context.Context, a, b PacketEndpoint) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 2)
	relay := func(src, dst PacketEndpoint) {
		buf := make([]byte, MaxDatagram)
		for {
			n, err := src.ReadDatagram(ctx, buf)
			if err == nil {
				err = dst.WriteDatagram(ctx, buf[:n])
			}
			if err != nil {
				errs <- err
				return
			}
		}
	}
	go relay(a, b)
	go relay(b, a)
	err := <-errs
	cancel()
	<-errs
	return err
}
