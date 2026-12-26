package cdr

import (
	"context"
	"sync"
	"time"

	"github.com/D-Modem/pbx/module"
)

// SurveySink is a sink that can add a late survey to a written record.
type SurveySink interface {
	// SetSurvey adds the survey to the record of callID. ok is false
	// when the sink has no such record yet.
	SetSurvey(ctx context.Context, callID string, s module.SurveyNote) (ok bool, err error)
}

// retryWait is a wait that tests can change.
type retryWait struct {
	mu sync.Mutex
	d  time.Duration
}

// get returns the wait.
func (r *retryWait) get() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.d
}

// set changes the wait and returns the function that sets it back.
func (r *retryWait) set(d time.Duration) func() {
	r.mu.Lock()
	old := r.d
	r.d = d
	r.mu.Unlock()
	return func() { r.set(old) }
}

// surveyRetry is the wait before the second try of a survey whose call
// record is not written yet.
var surveyRetry = &retryWait{d: 10 * time.Second}

// RecordSurvey adds a late survey, for example an SMS answer, to the
// call record in each sink that can keep it (module.Surveys). It
// returns at once; the write runs in the background. When the record
// is not written yet, the write tries again one time after a short
// wait.
func (w *Writer) RecordSurvey(callID string, s module.SurveyNote) {
	for _, sink := range w.sinks {
		ss, ok := sink.(SurveySink)
		if !ok {
			continue
		}
		go func() {
			for try := range 2 {
				if try > 0 {
					time.Sleep(surveyRetry.get())
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				ok, err := ss.SetSurvey(ctx, callID, s)
				cancel()
				if err == nil && ok {
					return
				}
				if err != nil {
					w.log.Error("cdr: survey not written", "call_id", callID, "err", err)
				}
			}
			w.log.Warn("cdr: survey with no call record", "call_id", callID)
		}()
	}
}

// SetSurvey writes a survey to the call record of callID (SurveySink).
func (s *StoreSink) SetSurvey(ctx context.Context, callID string, v module.SurveyNote) (bool, error) {
	a := surveyArgs(v)
	keys, _ := a[0].(string)
	n, err := s.st.SetSurvey(ctx, s.tenant, callID, keys, a[1], v.Member)
	return n > 0, err
}

var _ module.Surveys = (*Writer)(nil)
