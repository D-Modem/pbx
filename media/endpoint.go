package media

import (
	"context"
	"errors"
	"fmt"
)

// Endpoint is a source and sink of frames: an RTP stream, a DAHDI
// channel or a worker on the media bus.
type Endpoint interface {
	// Format returns the format of the frames of the endpoint.
	Format() Format
	// ReadFrame returns the next frame. The caller owns it.
	ReadFrame(ctx context.Context) (*Frame, error)
	// WriteFrame sends a frame. The endpoint owns it after the call,
	// also when it returns an error.
	WriteFrame(ctx context.Context, f *Frame) error
}

// ErrFormatMismatch tells that a data-mode relay found two different
// formats. Data mode does not transcode.
var ErrFormatMismatch = errors.New("media: formats differ in data mode")

// ErrClosed tells that an endpoint is closed.
var ErrClosed = errors.New("media: endpoint closed")

// Relay copies frames from src to dst until ctx is cancelled or an
// endpoint fails.
//
//   - mode: in ModeData, the two formats must be equal, and the payload
//     goes through unchanged.
//   - src, dst: the endpoints. Relay copies in one direction only; a
//     bridge runs two relays.
func Relay(ctx context.Context, mode Mode, src, dst Endpoint) error {
	if mode == ModeData && src.Format() != dst.Format() {
		return fmt.Errorf("%w: %v to %v", ErrFormatMismatch, src.Format().Codec, dst.Format().Codec)
	}
	for {
		f, err := src.ReadFrame(ctx)
		if err != nil {
			return err
		}
		// Ownership goes to dst, also on error.
		if err := dst.WriteFrame(ctx, f); err != nil {
			return err
		}
	}
}

// Bridge connects two endpoints in both directions until ctx is
// cancelled or one direction stops. It returns the error of the
// direction that stopped first.
//
//   - mode: as for Relay.
//   - a, b: the endpoints.
func Bridge(ctx context.Context, mode Mode, a, b Endpoint) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, 2)
	go func() { errs <- Relay(ctx, mode, a, b) }()
	go func() { errs <- Relay(ctx, mode, b, a) }()
	err := <-errs
	cancel()
	<-errs
	return err
}

// Pipe is an in-memory endpoint. Frames written to it come out of
// ReadFrame in the same order. Tests and local bridges use it.
type Pipe struct {
	format Format
	ch     chan *Frame
	done   chan struct{}
}

// NewPipe makes a pipe.
//
//   - format: the format of the pipe's frames.
//   - depth: the number of frames that the pipe holds before
//     WriteFrame blocks.
func NewPipe(format Format, depth int) *Pipe {
	return &Pipe{format: format, ch: make(chan *Frame, depth), done: make(chan struct{})}
}

// Format returns the format of the pipe.
func (p *Pipe) Format() Format { return p.format }

// ReadFrame returns the next frame, or ErrClosed after Close.
func (p *Pipe) ReadFrame(ctx context.Context) (*Frame, error) {
	select {
	case f := <-p.ch:
		return f, nil
	case <-p.done:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFrame puts a frame in the pipe. If the pipe cannot take it, the
// frame is released.
func (p *Pipe) WriteFrame(ctx context.Context, f *Frame) error {
	select {
	case p.ch <- f:
		return nil
	case <-p.done:
		f.Release()
		return ErrClosed
	case <-ctx.Done():
		f.Release()
		return ctx.Err()
	}
}

// Close stops the pipe. Call it one time only.
func (p *Pipe) Close() { close(p.done) }
