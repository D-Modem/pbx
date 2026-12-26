package sms

import (
	"testing"

	"github.com/D-Modem/pbx/module"
)

// answerPhones are phones with the inboxes of the apps.
type answerPhones struct {
	phones
	inbox map[string]chan module.Text
}

func (p *answerPhones) OpenInbox(addr string, take func(module.Text)) (func(), error) {
	panic("not used")
}

func (p *answerPhones) TakeText(addr string, t module.Text) bool {
	ch, ok := p.inbox[addr]
	if ok {
		ch <- t
	}
	return ok
}

// TestAnswerInbox checks that a one-key reply goes to the inbox of an
// app that waits for an answer from the number, and that other SMS go
// to the phones.
func TestAnswerInbox(t *testing.T) {
	answers := make(chan module.Text, 4)
	ph := &answerPhones{inbox: map[string]chan module.Text{module.AnswerInbox("+15559870000"): answers}}
	c, err := New(Config{Accounts: []Account{{Name: "tw", Provider: "twilio", Number: "+15552230101",
		AccountSID: "AC1", AuthToken: "tok", SMSTo: []string{"sip:203"}}}}, ph, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := c.accounts[0]
	c.deliver(a, Incoming{From: "+15559870000", Body: " 4 "})
	c.deliver(a, Incoming{From: "+15559870000", Body: "Thanks!"})
	c.deliver(a, Incoming{From: "+15551110000", Body: "5"})
	if len(answers) != 1 || (<-answers).Body != " 4 " {
		t.Fatalf("the inbox got %d answers", len(answers))
	}
	if got := ph.list(); len(got) != 2 {
		t.Fatalf("the phones got %q", got)
	}
}
