package module

import (
	"context"
	"errors"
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
