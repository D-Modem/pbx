package webhook

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/D-Modem/pbx/system/api"
)

// MaxHooks is the most webhooks that the API can make.
const MaxHooks = 100

// Registry keeps the webhooks that clients make with the control API
// (api.Hooks), for example the triggers of Zapier, Make and n8n. Each
// webhook has its own sender, as a webhook of the configuration file.
type Registry struct {
	ctx  context.Context
	hub  *api.Hub
	file string
	log  *slog.Logger
	// policy tells which addresses the webhooks can reach: a client of
	// the API must not make D-PBX send requests into its own networks.
	policy AddrPolicy

	mu    sync.Mutex
	hooks map[string]*regHook
}

// regHook is one webhook of the registry and the stop of its sender.
type regHook struct {
	spec api.HookSpec
	stop context.CancelFunc
	done chan struct{}
}

// NewRegistry makes a registry, and starts the webhooks of the file.
// The senders stop with ctx.
//
//   - hub: the events.
//   - file: the JSON file of the webhooks; empty for no file.
//   - policy: the addresses that the webhooks can reach.
func NewRegistry(ctx context.Context, hub *api.Hub, file string, policy AddrPolicy, log *slog.Logger) (*Registry, error) {
	r := &Registry{ctx: ctx, hub: hub, file: file, log: log, policy: policy, hooks: map[string]*regHook{}}
	if file == "" {
		return r, nil
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("webhook: %w", err)
	}
	var list []api.HookSpec
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("webhook: %s: %w", file, err)
	}
	for _, s := range list {
		if err := (Config{URL: s.URL, Events: s.Events}).Validate(); err != nil {
			log.Warn("webhook: a saved webhook is not valid; it is removed", "url", s.URL, "err", err)
			continue
		}
		r.start(s)
	}
	return r, nil
}

// start starts the sender of a webhook. The caller holds r.mu, or no
// other goroutine has r.
func (r *Registry) start(s api.HookSpec) {
	ctx, cancel := context.WithCancel(r.ctx)
	h := &Hook{cfg: Config{URL: s.URL, Events: s.Events, Secret: s.Secret, Timeout: 5, Queue: 256},
		log: r.log, client: r.policy.Client(5 * time.Second)}
	ch, unsubscribe := r.hub.Subscribe(256, &h.Lost)
	rh := &regHook{spec: s, stop: cancel, done: make(chan struct{})}
	r.hooks[s.ID] = rh
	go func() {
		defer close(rh.done)
		defer unsubscribe()
		h.run(ctx, ch)
	}()
}

// AddHook checks and starts a webhook, and saves the file (api.Hooks).
func (r *Registry) AddHook(s api.HookSpec) (api.HookSpec, error) {
	if err := (Config{URL: s.URL, Events: s.Events}).Validate(); err != nil {
		return s, fmt.Errorf("%w: %w", api.ErrBadHook, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hooks) >= MaxHooks {
		return s, fmt.Errorf("%w: there are %d webhooks; delete one first", api.ErrBadHook, MaxHooks)
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	s.ID, s.Created = hex.EncodeToString(b), time.Now().UTC().Truncate(time.Second)
	r.start(s)
	r.log.Info("webhook: added by the API", "id", s.ID, "url", s.URL, "events", s.Events)
	return s, r.save()
}

// RemoveHook stops a webhook and saves the file (api.Hooks).
func (r *Registry) RemoveHook(id string) bool {
	r.mu.Lock()
	h, ok := r.hooks[id]
	if ok {
		delete(r.hooks, id)
		if err := r.save(); err != nil {
			r.log.Warn("webhook: the file is not saved", "err", err)
		}
	}
	r.mu.Unlock()
	if ok {
		h.stop()
		<-h.done
		r.log.Info("webhook: removed by the API", "id", id, "url", h.spec.URL)
	}
	return ok
}

// ListHooks returns the webhooks, oldest first, without their secrets
// (api.Hooks).
func (r *Registry) ListHooks() []api.HookSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]api.HookSpec, 0, len(r.hooks))
	for _, h := range r.hooks {
		s := h.spec
		s.Secret = ""
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Created.Before(out[j].Created) || (out[i].Created.Equal(out[j].Created) && out[i].ID < out[j].ID)
	})
	return out
}

// save writes the webhooks to the file. The caller holds r.mu.
func (r *Registry) save() error {
	if r.file == "" {
		return nil
	}
	list := make([]api.HookSpec, 0, len(r.hooks))
	for _, h := range r.hooks {
		list = append(list, h.spec)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil { // the file has the secrets
		return err
	}
	return os.Rename(tmp, r.file)
}
