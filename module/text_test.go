package module

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestSplitText checks the cut of long texts at character boundaries.
func TestSplitText(t *testing.T) {
	got := SplitText("aéé", 2)
	if len(got) != 3 || got[0] != "a" || got[1] != "é" || got[2] != "é" {
		t.Fatalf("%q", got)
	}
}

// textLog keeps the parts that it gets, and refuses the target "bad".
type textLog struct{ got []string }

func (l *textLog) SendText(_ context.Context, target string, t Text) error {
	if target == "bad" {
		return errors.New("refused")
	}
	l.got = append(l.got, target+":"+t.Body[:1])
	return nil
}

// TestDeliverText gives a long message to two targets.
func TestDeliverText(t *testing.T) {
	var l textLog
	body := strings.Repeat("a", MaxPhoneText) + "b"
	errs := DeliverText(context.Background(), &l, []string{"bad", "sip:201"}, Text{From: "+1555", Body: body})
	if errs[0] == nil || errs[1] != nil || strings.Join(l.got, ",") != "sip:201:a,sip:201:b" {
		t.Fatalf("errs %v, got %v", errs, l.got)
	}
}
