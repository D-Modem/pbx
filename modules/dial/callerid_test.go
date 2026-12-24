package dial

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
)

// callerIDConfig has a caller ID for all users and one for user 201.
const callerIDConfig = `{"caller_ids": {
	"main":  {"number": "+15552223333"},
	"sales": {"number": "15552224444", "users": ["201"]}
}}`

// TestCallerID checks the option "cid=": the number of the caller ID
// goes in From with KeepFrom, only a listed user can send a caller ID
// with users, and an unknown name refuses the call.
func TestCallerID(t *testing.T) {
	sw := core.NewSwitch(slog.New(slog.DiscardHandler))
	ch := &fakeChannel{targets: map[string]behaviour{"sip:5550100@pstn": fails(17)}}
	sw.AddChannel(ch)
	m, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(callerIDConfig), v) }))
	if err != nil {
		t.Fatal(err)
	}
	a := m.(*App)
	for _, tc := range []struct {
		user, cid string
		trunk     string
		from      string // "" for no dial
	}{
		{"202", "", "", "202"},
		{"202", "cid=main", "", "!+15552223333"},
		{"201", "cid=sales", "", "!15552224444"},
		{"202", "cid=sales", "", ""},
		{"201", "cid=sales", "pstn", ""},
		{"201", "cid=none", "", ""},
	} {
		ch.froms = nil
		call := newCall()
		call.From = &guard.Caller{Authenticated: true, User: tc.user, Trunk: tc.trunk}
		args := []string{"sip:5550100@pstn"}
		if tc.cid != "" {
			args = append(args, tc.cid)
		}
		a.Run(context.Background(), call, args)
		want := []string{tc.from}
		if tc.from == "" {
			want = nil
			if call.Cause != causeRejected {
				t.Errorf("%s %s: cause %d, want %d", tc.user, tc.cid, call.Cause, causeRejected)
			}
		}
		if !slices.Equal(ch.froms, want) {
			t.Errorf("%s %s: From %q, want %q", tc.user, tc.cid, ch.froms, want)
		}
	}
	bad := `{"caller_ids": {"x": {"number": "555-0100"}}}`
	if _, err := module.Load("app.dial", sw.Host("app.dial", func(v any) error { return json.Unmarshal([]byte(bad), v) })); err == nil {
		t.Fatal("no error for a caller ID that is not digits")
	}
}
