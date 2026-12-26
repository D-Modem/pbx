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

// SetSurveys sets what keeps the late answers of surveys
// (module.Surveys), for example the call records in the database. nil
// drops them.
func (s *Switch) SetSurveys(v module.Surveys) {
	if v == nil {
		s.surveys.Store(nil)
		return
	}
	s.surveys.Store(&v)
}

// RecordSurvey gives a survey to the keeper of the switch
// (module.Surveys). With no keeper, it does nothing.
func (h *host) RecordSurvey(callID string, v module.SurveyNote) {
	if k := h.sw.surveys.Load(); k != nil {
		(*k).RecordSurvey(callID, v)
	}
}

var _ module.Surveys = (*host)(nil)
