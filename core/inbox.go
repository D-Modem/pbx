package core

import (
	"sync"

	"github.com/D-Modem/pbx/module"
)

// inboxes are the text inboxes of the apps (module.Inboxes).
type inboxes struct {
	mu sync.Mutex
	by map[string]func(module.Text)
}

// OpenInbox makes an inbox for the messages to addr (module.Inboxes).
func (s *Switch) OpenInbox(addr string, take func(module.Text)) (func(), error) {
	b := &s.inboxes
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.by[addr]; ok {
		return nil, module.ErrInboxTaken
	}
	if b.by == nil {
		b.by = map[string]func(module.Text){}
	}
	b.by[addr] = take
	return sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.by, addr)
	}), nil
}

// TakeText gives a message to the inbox of addr (module.Inboxes).
func (s *Switch) TakeText(addr string, t module.Text) bool {
	s.inboxes.mu.Lock()
	take, ok := s.inboxes.by[addr]
	s.inboxes.mu.Unlock()
	if ok {
		go take(t)
	}
	return ok
}

// OpenInbox makes an inbox (module.Inboxes).
func (h *host) OpenInbox(addr string, take func(module.Text)) (func(), error) {
	return h.sw.OpenInbox(addr, take)
}

// TakeText gives a message to an inbox (module.Inboxes).
func (h *host) TakeText(addr string, t module.Text) bool { return h.sw.TakeText(addr, t) }
