package main

import (
	"errors"
	"sync"

	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/protocol/siptrace"
	"github.com/D-Modem/pbx/system/capture"
)

// traceConfig is the "sip_trace" object of the configuration file.
type traceConfig struct {
	Off   bool   `json:"off"`   // no SIP trace and no captures
	Calls int    `json:"calls"` // the Call-IDs to keep in memory; 0 for 500
	MB    int    `json:"mb"`    // the memory for the messages in MB; 0 for 16
	Dir   string `json:"dir"`   // the directory of the captures; empty for /var/spool/dpbx/captures
}

// validate checks the settings.
func (c *traceConfig) validate() error {
	if c != nil && (c.Calls < 0 || c.Calls > 100000 || c.MB < 0 || c.MB > 1024) {
		return errors.New("sip_trace: calls is 0 to 100000 and mb is 0 to 1024")
	}
	return nil
}

// The SIP trace and the captures live for all of the process: sipgo
// has one tracer for all transports, and a reload must not stop a
// capture.
var (
	traceOnce sync.Once
	sipTrace  *siptrace.Recorder
	captures  *capture.Manager
	traceErr  error
)

// startTrace starts the SIP trace and the capture manager at the first
// call, before the SIP channel opens its sockets. The settings of a
// reload do not change them.
//
//   - cfg: the configuration file.
//
// It returns nil, nil when the trace is off.
func startTrace(cfg *fileConfig) (*siptrace.Recorder, *capture.Manager, error) {
	if c := cfg.SIPTrace; c != nil && c.Off {
		return nil, nil, nil
	}
	traceOnce.Do(func() {
		c := cfg.SIPTrace
		if c == nil {
			c = &traceConfig{}
		}
		rec := siptrace.New(c.Calls, c.MB<<20)
		if captures, traceErr = capture.New(c.Dir, rec); traceErr != nil {
			return
		}
		sipTrace = rec
		sip.SIPDebugTracer(rec)
		sip.SIPDebug = true
	})
	return sipTrace, captures, traceErr
}
