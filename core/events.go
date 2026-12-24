package core

import "github.com/D-Modem/pbx/module"

// SetEvents sets where the events of the apps go (module.EventSink),
// for example the event stream of the control API. nil drops them.
func (s *Switch) SetEvents(e module.EventSink) {
	if e == nil {
		s.events.Store(nil)
		return
	}
	s.events.Store(&e)
}

// Event sends an event of D-PBX itself, for example of an emergency
// call, to the sink of the switch. With no sink, the event goes
// nowhere.
func (s *Switch) Event(kind string, data any) {
	if e := s.events.Load(); e != nil {
		(*e).Event(kind, data)
	}
}

// Event sends an event of an app to the sink of the switch
// (module.EventSink). With no sink, it does nothing.
func (h *host) Event(kind string, data any) { h.sw.Event(kind, data) }

var _ module.EventSink = (*host)(nil)
