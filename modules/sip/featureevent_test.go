package sip

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/module"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// memFeatures keeps the settings of the users in a test.
type memFeatures struct {
	mu sync.Mutex
	by map[string]module.UserFeatures
}

// UserFeatures returns the settings of a user.
func (m *memFeatures) UserFeatures(_ context.Context, user string) (module.UserFeatures, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.by[user], nil
}

// SetUserFeatures keeps the settings of a user.
func (m *memFeatures) SetUserFeatures(_ context.Context, user string, f module.UserFeatures) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.by[user] = f
	return nil
}

// startFeatures starts a PBX with user 201 whose switch keeps the
// settings of the users in store.
func startFeatures(t *testing.T, store module.Features) *Channel {
	t.Helper()
	return startPBXSwitch(t, Config{Users: map[string]string{"201": "a"}},
		map[string]core.Context{core.ContextLocal: {Routes: testRoutes}},
		func(sw *core.Switch) { sw.SetFeatures(store) })
}

// featureNotifies reads the four NOTIFY requests of a feature state
// and returns their bodies, joined.
func featureNotifies(t *testing.T, c <-chan *sip.Request) string {
	t.Helper()
	var out []string
	for range 4 {
		select {
		case n := <-c:
			if n.GetHeader("Event").Value() != evFeature || n.GetHeader("Content-Type").Value() != featureType {
				t.Fatalf("NOTIFY %s", n)
			}
			out = append(out, string(n.Body()))
		case <-time.After(5 * time.Second):
			t.Fatalf("%d NOTIFY requests, want 4", len(out))
		}
	}
	return strings.Join(out, "\n")
}

// TestFeatureEvent checks the DND and forward keys: a key press of the
// phone changes the settings, and a change of the settings goes to the
// phone.
func TestFeatureEvent(t *testing.T) {
	// The switch gets the settings before the channel starts: the
	// SIP handlers read them on other goroutines.
	store := &memFeatures{by: map[string]module.UserFeatures{"201": {ForwardBusy: "500"}}}
	ch := startFeatures(t, store)
	notify := make(chan *sip.Request, 16)
	p := newPhone(t, "201", &answerOpts{code: 486, gotNotify: notify})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub := func(body string) *sip.Response {
		t.Helper()
		req := sip.NewRequest(sip.SUBSCRIBE, uri(ch, "201"))
		req.AppendHeader(sip.NewHeader("Event", evFeature))
		req.AppendHeader(sip.NewHeader("Expires", "3600"))
		req.AppendHeader(sip.NewHeader("Contact", fmt.Sprintf("<sip:201@127.0.0.1:%d>", p.port)))
		if body != "" {
			req.AppendHeader(sip.NewHeader("Content-Type", featureType))
			req.SetBody([]byte(body))
		}
		res, err := p.cli.Do(ctx, req)
		if err == nil && res.StatusCode == 401 {
			res, err = p.cli.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: "201", Password: "a"})
		}
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("SUBSCRIBE: %v %v", res, err)
		}
		return res
	}

	// The DND key of the phone.
	sub(`<SetDoNotDisturb xmlns="` + featureNS + `"><device>201</device><doNotDisturbOn>true</doNotDisturbOn></SetDoNotDisturb>`)
	got := featureNotifies(t, notify)
	for _, want := range []string{"<doNotDisturbOn>true</doNotDisturbOn>",
		"<forwardingType>forwardBusy</forwardingType><forwardStatus>true</forwardStatus><forwardTo>500</forwardTo>",
		"<forwardingType>forwardImmediate</forwardingType><forwardStatus>false</forwardStatus>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %s in\n%s", want, got)
		}
	}
	if f, _ := store.UserFeatures(ctx, "201"); !f.DND || f.ForwardBusy != "500" {
		t.Fatalf("settings %+v", f)
	}

	// A change in D-PBX goes to the subscribed phone.
	ch.FeaturesChanged("201", module.UserFeatures{ForwardAll: "300"})
	got = featureNotifies(t, notify)
	if !strings.Contains(got, "<doNotDisturbOn>false</doNotDisturbOn>") ||
		!strings.Contains(got, "<forwardingType>forwardImmediate</forwardingType><forwardStatus>true</forwardStatus><forwardTo>300</forwardTo>") {
		t.Fatalf("after the change:\n%s", got)
	}
}

// TestApplyFeature checks the forward requests of a phone.
func TestApplyFeature(t *testing.T) {
	store := &memFeatures{by: map[string]module.UserFeatures{}}
	ch := startFeatures(t, store)
	ctx := context.Background()
	set := func(typ, on, to string) bool {
		return ch.applyFeature(ctx, "201", []byte(`<SetForwarding xmlns="`+featureNS+`"><device>201</device><forwardingType>`+typ+
			`</forwardingType><activateForward>`+on+`</activateForward><forwardDN>`+to+`</forwardDN></SetForwarding>`))
	}
	if !set("forwardNoAns", "true", "+15550100") {
		t.Fatal("forward on")
	}
	if set("forwardNoAns", "true", "sip:evil@x") || set("forwardAll", "true", "300") || set("forwardBusy", "true", "") {
		t.Fatal("a bad request passed")
	}
	if f, _ := store.UserFeatures(ctx, "201"); f.ForwardNoAnswer != "+15550100" {
		t.Fatalf("%+v", f)
	}
	if !set("forwardNoAns", "false", "") {
		t.Fatal("forward off")
	}
	if f, _ := store.UserFeatures(ctx, "201"); f.ForwardNoAnswer != "" {
		t.Fatalf("%+v", f)
	}
	if ch.applyFeature(ctx, "201", []byte("not xml")) {
		t.Fatal("not xml passed")
	}
}
