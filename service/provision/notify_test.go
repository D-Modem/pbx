package provision

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestSIPNotify checks the "sip-notify" resync of the DP752: with no SIP
// channel it fails; then it sends check-sync to the first line that
// answers.
func TestSIPNotify(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := f.srv.Resync(ctx, f.dev); err == nil || !strings.Contains(err.Error(), "no SIP channel") {
		t.Fatalf("no channel: %v", err)
	}
	var sent []string
	f.srv.SetNotifier(func(_ context.Context, user, event string) error {
		sent = append(sent, user+" "+event)
		if user == "201" {
			return errors.New("not registered")
		}
		return nil
	})
	if err := f.srv.Resync(ctx, f.dev); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "201 check-sync,202 check-sync" {
		t.Errorf("sent %v", sent)
	}
	// No line answers: the error names each user.
	f.srv.SetNotifier(func(context.Context, string, string) error { return errors.New("not registered") })
	if err := f.srv.Resync(ctx, f.dev); err == nil || !strings.Contains(err.Error(), "202: not registered") {
		t.Errorf("all fail: %v", err)
	}
}
