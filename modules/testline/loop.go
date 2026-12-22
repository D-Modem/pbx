package testline

import (
	"context"
	"errors"
	"sync"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/module"
)

// loops holds the low sides that wait for a high side, by loop name.
// It is safe for concurrent use.
type loops struct {
	mu      sync.Mutex
	waiting map[string]*lowSide
}

// lowSide is a call that waits on the low side of a loop.
type lowSide struct {
	call module.Call
	join chan join     // the high side sends one join
	gone chan struct{} // closed when the low side returns
}

// join is the hand-over of the low side media to the high side.
type join struct {
	ready chan struct{} // the low side closes it when its tone stopped
	done  chan struct{} // the high side closes it when the bridge ended
}

// newLoops returns an empty loop table.
func newLoops() *loops { return &loops{waiting: make(map[string]*lowSide)} }

// run is app.loop: a loop-around test line. The low side hears 1004 Hz
// until a high side calls. Then the two calls connect directly, in data
// mode, so that two modems can call each other through the PBX. Only
// one low side of a loop can wait; a second one gets busy.
//
//   - args: args[0] is "low" or "high". args[1], if given, is the name
//     of the loop (default "loop"), for more than one loop.
func (l *loops) run(ctx context.Context, call module.Call, args []string) error {
	if len(args) == 0 {
		return errors.New(`app.loop: no side ("low" or "high")`)
	}
	name := "loop"
	if len(args) > 1 {
		name = args[1]
	}
	switch args[0] {
	case "low":
		return l.low(ctx, call, name)
	case "high":
		return l.high(ctx, call, name)
	}
	return errors.New(`app.loop: the side must be "low" or "high"`)
}

// low waits on the low side of the loop name.
func (l *loops) low(ctx context.Context, call module.Call, name string) error {
	side := &lowSide{call: call, join: make(chan join, 1), gone: make(chan struct{})}
	defer close(side.gone)
	l.mu.Lock()
	if _, busy := l.waiting[name]; busy {
		l.mu.Unlock()
		return call.Hangup(ctx, causeBusy)
	}
	l.waiting[name] = side
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.waiting[name] == side {
			delete(l.waiting, name)
		}
		l.mu.Unlock()
	}()

	if err := call.SetMode(media.ModeData); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	tctx, stop := context.WithCancel(ctx)
	defer stop()
	played := make(chan struct{})
	go func() {
		defer close(played)
		tone.NewPlayer(call.Media()).Play(tctx, testTone.Source(), maxTime)
	}()
	select {
	case <-ctx.Done():
		return nil
	case j := <-side.join:
		// Stop the tone before the bridge writes to the same media.
		stop()
		<-played
		close(j.ready)
		select {
		case <-j.done:
		case <-ctx.Done():
		}
		return nil
	}
}

// high connects to the low side of the loop name, or gets reorder if
// no low side waits.
func (l *loops) high(ctx context.Context, call module.Call, name string) error {
	l.mu.Lock()
	side := l.waiting[name]
	delete(l.waiting, name)
	l.mu.Unlock()
	if side == nil {
		return call.Hangup(ctx, causeCongestion)
	}
	if err := call.SetMode(media.ModeData); err != nil {
		return err
	}
	if err := call.Answer(ctx); err != nil {
		return err
	}
	j := join{ready: make(chan struct{}), done: make(chan struct{})}
	defer close(j.done)
	side.join <- j
	select {
	case <-j.ready:
	case <-side.gone: // the low side hung up first
		return nil
	case <-ctx.Done():
		return nil
	}
	return media.Bridge(ctx, media.ModeData, call.Media(), side.call.Media())
}
