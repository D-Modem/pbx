package module

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// Text is a short text message: a SIP MESSAGE, an SMS or a USSD
// request.
type Text struct {
	From string // the sender: a local user ("201") or a number ("+15551234")
	// Name is the display name of the sender; it can be empty.
	Name string
	To   string // the receiver as the sender gave it: a number, a user or a USSD code
	Body string // the text, in UTF-8
	// ReplyTo is the target that gets a reply, for example "sip:201"
	// for the answer to a USSD request. It can be empty.
	ReplyTo string
}

// Texter is an optional interface of a channel that sends text
// messages. The host of the core also implements it, and finds the
// channel of the target scheme.
type Texter interface {
	// SendText sends a message. It returns when the receiver has the
	// message, or when the channel took it.
	//
	//   - target: for example "sip:201" or "gsm:+15551234@sim1".
	SendText(ctx context.Context, target string, t Text) error
}

// ErrNoText tells that the channel of a target cannot send text
// messages.
var ErrNoText = errors.New("module: the channel cannot send text messages")

// ErrTextForbidden tells that the sender cannot send a message on
// that channel.
var ErrTextForbidden = errors.New("module: the sender cannot send messages on this channel")

// MaxPhoneText is the largest text that D-PBX gives to a phone in one
// message. A SIP MESSAGE over UDP must stay below the path MTU.
const MaxPhoneText = 900

// SplitText cuts s into parts of at most n bytes, at character
// boundaries.
func SplitText(s string, n int) []string {
	var out []string
	for len(s) > n {
		cut := n
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return append(out, s)
}

// DeliverText gives an incoming message to each target, in parts of
// MaxPhoneText bytes. It stops at the first part that a target refuses.
//
//   - tx: sends the parts; usually the switch.
//   - targets: for example ["sip:201"].
//   - t: the message.
//
// It returns one error for each target, in the order of targets; nil
// for a target that took all parts.
func DeliverText(ctx context.Context, tx Texter, targets []string, t Text) []error {
	errs := make([]error, len(targets))
	for i, target := range targets {
		for _, part := range SplitText(t.Body, MaxPhoneText) {
			p := t
			p.Body = part
			if errs[i] = tx.SendText(ctx, target, p); errs[i] != nil {
				break
			}
		}
	}
	return errs
}

// Inboxes is an optional capability of the host: an app takes the
// text messages to an address of its own while it runs, for example
// the TTY relay (app.tty). A channel gives a message to an inbox when
// its receiver is not a user.
type Inboxes interface {
	// OpenInbox makes an inbox. take gets each message to addr, in
	// its own goroutine. close removes the inbox.
	//
	//   - addr: the user part of the address, for example "tty-3f9a1c2e".
	OpenInbox(addr string, take func(Text)) (close func(), err error)
	// TakeText gives a message to the inbox of addr, and tells if the
	// inbox exists.
	TakeText(addr string, t Text) bool
}

// AnswerInbox returns the inbox address that gets a short answer by
// text message from a number, for example the SMS reply to a survey.
// A channel gives a message of one key ("1" to "9") from the number to
// this inbox, when an app has it open.
//
//   - number: the number of the sender, for example "+15551234567".
func AnswerInbox(number string) string {
	return "answer-" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, number)
}

// IsAnswer tells if the body of a text message is a short answer: one
// key from "1" to "9", with spaces around it.
func IsAnswer(body string) bool {
	b := strings.TrimSpace(body)
	return len(b) == 1 && b[0] >= '1' && b[0] <= '9'
}

// ErrInboxTaken tells that another app has an inbox with the address.
var ErrInboxTaken = errors.New("module: the inbox address is taken")
