package moduletest

import (
	"context"
	"log/slog"

	"github.com/D-Modem/pbx/media"
)

// Duplex is the media of a MediaCall: the app reads In and writes Out.
// A test writes the frames of the caller to In and reads the frames of
// the app from Out.
type Duplex struct{ In, Out *media.Pipe }

// Format returns G.711 mu-law, 20 ms.
func (d Duplex) Format() media.Format { return media.G711u20 }

// ReadFrame reads the next frame of the caller.
func (d Duplex) ReadFrame(ctx context.Context) (*media.Frame, error) { return d.In.ReadFrame(ctx) }

// WriteFrame sends a frame to the caller.
func (d Duplex) WriteFrame(ctx context.Context, f *media.Frame) error {
	return d.Out.WriteFrame(ctx, f)
}

// MediaCall is a Call with media.
type MediaCall struct {
	Call
	M Duplex
}

// NewMediaCall returns a call with empty pipes. Out holds 10 minutes
// of frames, so that a test can read them late.
func NewMediaCall() *MediaCall {
	return &MediaCall{M: Duplex{In: media.NewPipe(media.G711u20, 200), Out: media.NewPipe(media.G711u20, 30000)}}
}

// Media returns the duplex media.
func (c *MediaCall) Media() media.Endpoint { return c.M }

// Host is a module.Host with no configuration and no capabilities.
type Host struct{}

// Logger returns a logger that writes nothing.
func (Host) Logger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// Decode leaves v as it is.
func (Host) Decode(any) error { return nil }
