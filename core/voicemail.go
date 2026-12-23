package core

import (
	"context"

	"github.com/D-Modem/pbx/module"
)

// SetVoicemail sets the voicemail boxes of the hosts.
//
//   - vm: the boxes; nil for no voicemail.
func (s *Switch) SetVoicemail(vm module.Voicemail) { s.voicemail.Store(&vm) }

// mailboxes returns the voicemail boxes, or nil.
func (s *Switch) mailboxes() module.Voicemail {
	if p := s.voicemail.Load(); p != nil {
		return *p
	}
	return nil
}

// MessageWaiting gives the message counts of a user to each channel
// that can light a message waiting lamp. Use it as the change function
// of the voicemail boxes.
func (s *Switch) MessageWaiting(user string, newMsgs, oldMsgs int) {
	for _, ch := range s.channels {
		if mw, ok := ch.(module.MessageWaiting); ok {
			mw.SetMessageWaiting(user, newMsgs, oldMsgs)
		}
	}
}

// MessageCounts returns the counts of the box of a user, for a channel
// that lights the lamp when the phone registers or subscribes. ok is
// false if the user has no box.
func (s *Switch) MessageCounts(user string) (newMsgs, oldMsgs int, ok bool) {
	vm := s.mailboxes()
	if vm == nil || !vm.HasMailbox(user) {
		return 0, 0, false
	}
	n, o := vm.Counts(user)
	return n, o, true
}

// The host methods of module.Voicemail. With no voicemail, a host has
// no boxes.

// HasMailbox tells if a box exists.
func (h *host) HasMailbox(box string) bool {
	vm := h.sw.mailboxes()
	return vm != nil && vm.HasMailbox(box)
}

// Save adds a message to a box.
func (h *host) Save(ctx context.Context, box string, m module.VoicemailMessage, audio []int16) error {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Save(ctx, box, m, audio)
	}
	return module.ErrNoVoicemail
}

// Messages returns the messages of a box.
func (h *host) Messages(box string) ([]module.VoicemailMessage, error) {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Messages(box)
	}
	return nil, module.ErrNoVoicemail
}

// Audio returns the samples of a message.
func (h *host) Audio(box, id string) ([]int16, error) {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Audio(box, id)
	}
	return nil, module.ErrNoVoicemail
}

// MarkOld marks a message as heard.
func (h *host) MarkOld(box, id string) error {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.MarkOld(box, id)
	}
	return module.ErrNoVoicemail
}

// Delete removes a message.
func (h *host) Delete(box, id string) error {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Delete(box, id)
	}
	return module.ErrNoVoicemail
}

// Greeting returns the recorded greeting of a box.
func (h *host) Greeting(box string) []int16 {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Greeting(box)
	}
	return nil
}

// SetGreeting records the greeting of a box.
func (h *host) SetGreeting(box string, audio []int16) error {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.SetGreeting(box, audio)
	}
	return module.ErrNoVoicemail
}

// Counts returns the counts of a box.
func (h *host) Counts(box string) (newMsgs, oldMsgs int) {
	if vm := h.sw.mailboxes(); vm != nil {
		return vm.Counts(box)
	}
	return 0, 0
}

// MessageCounts returns the counts of the box of a user, for the
// message waiting lamp.
func (h *host) MessageCounts(user string) (newMsgs, oldMsgs int, ok bool) {
	return h.sw.MessageCounts(user)
}

// Email returns the address of a box, if the boxes know addresses.
func (h *host) Email(box string) string {
	if me, ok := h.sw.mailboxes().(module.MailboxEmail); ok {
		return me.Email(box)
	}
	return ""
}

// BoxOfEmail returns the box of an address, if the boxes know addresses.
func (h *host) BoxOfEmail(addr string) (string, bool) {
	if me, ok := h.sw.mailboxes().(module.MailboxEmail); ok {
		return me.BoxOfEmail(addr)
	}
	return "", false
}

var (
	_ module.Voicemail    = (*host)(nil)
	_ module.MailboxEmail = (*host)(nil)
)
