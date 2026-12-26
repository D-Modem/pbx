package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/system/network"
)

// Switch finds the channel driver for a dial target. Its Host method
// makes module hosts that implement module.Switch, so that apps such
// as app.dial can make calls.
type Switch struct {
	log       *slog.Logger
	channels  map[string]module.Channel // by scheme
	dir       atomic.Pointer[module.Directory]
	speaker   atomic.Pointer[module.Speaker]
	recognize atomic.Pointer[module.Recognizer]
	assistant atomic.Pointer[module.Assistant]
	prompts   atomic.Pointer[module.Prompts]
	clients   atomic.Pointer[module.Clients]
	music     atomic.Pointer[module.Music]
	features  atomic.Pointer[module.Features]
	pickups   pickups // the calls that ring now, for call pickup
	exchange  exchange
	monitors  monitors // the calls that supervisors can monitor
	phonebook atomic.Pointer[module.Phonebook]
	hotDesks  hotDesks // the users at shared phones
	router    atomic.Pointer[module.Router]
	voicemail atomic.Pointer[module.Voicemail]
	networks  atomic.Pointer[network.Set]
	publicIP  atomic.Pointer[module.PublicIP]    // the source of the public address; nil for none
	calendars atomic.Pointer[module.Calendars]   // the calendars; nil for none
	cert      atomic.Pointer[module.Certificate] // the ACME certificate; nil for none
	sites     atomic.Pointer[module.Admission]
	inboxes   inboxes // the text inboxes of the apps
	events    atomic.Pointer[module.EventSink]
	surveys   atomic.Pointer[module.Surveys]
	lookups   atomic.Pointer[module.Lookups] // the named sources of service/lookup; nil: none
}

// NewSwitch makes a switch with no channels.
//
//   - log: the root logger; each host adds the module ID.
func NewSwitch(log *slog.Logger) *Switch {
	return &Switch{log: log, channels: make(map[string]module.Channel)}
}

// AddChannel adds a channel driver. Call it before calls start.
func (s *Switch) AddChannel(ch module.Channel) { s.channels[ch.Scheme()] = ch }

// Dial makes an outgoing leg with the channel of the target scheme.
//
//   - target: for example "sip:201".
//   - opts: the options of the leg.
func (s *Switch) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	scheme, _, ok := strings.Cut(target, ":")
	ch := s.channels[scheme]
	if !ok || ch == nil {
		return nil, &module.DialError{Cause: CauseUnallocated, Text: fmt.Sprintf("no channel for %q", target)}
	}
	return ch.Dial(ctx, target, opts)
}

// LocalUser returns the user of a target that rings a phone of a
// local user (module.LocalUsers). It asks the channel of the target.
// For a channel that does not implement LocalUsers, a target with no
// "@" is a local user.
func (h *host) LocalUser(target string) (string, bool) {
	scheme, u, _ := strings.Cut(target, ":")
	if lu, ok := h.sw.channels[scheme].(module.LocalUsers); ok {
		return lu.LocalUser(target)
	}
	if u == "" || strings.Contains(u, "@") {
		return "", false
	}
	return u, true
}

// InCall tells if a local user has a call (module.LineState).
func (h *host) InCall(user string) bool { return h.sw.InCall(user) }

// InCall tells if a local user has a call on any channel that tracks
// the calls of its users (module.LineState). With no such channel, the
// user is never in a call. The operator panel uses it for its busy
// lamps.
//
//   - user: the user of the channel, for example the SIP user "201".
func (s *Switch) InCall(user string) bool {
	for _, ch := range s.channels {
		if ls, ok := ch.(module.LineState); ok && ls.InCall(user) {
			return true
		}
	}
	return false
}

// SetDirectory sets where the hosts find the credentials of users. It
// is safe while calls run, so that a reload can change the users.
//
//   - d: the directory; nil for none.
func (s *Switch) SetDirectory(d module.Directory) { s.dir.Store(&d) }

// Credentials returns the credentials of a user from the directory.
//
//   - user: the number of the user.
func (s *Switch) Credentials(user string) (module.Credentials, bool) {
	if d := s.dir.Load(); d != nil && *d != nil {
		return (*d).Credentials(user)
	}
	return module.Credentials{}, false
}

// SetClients sets the client directory of the hosts (the users of
// the BBS).
//
//   - c: the directory; nil for none.
func (s *Switch) SetClients(c module.Clients) { s.clients.Store(&c) }

// ClientOf returns the client that has a phone number. With no client
// directory, it returns false.
//
//   - number: the caller ID.
func (s *Switch) ClientOf(ctx context.Context, number string) (string, bool) {
	if c := s.clients.Load(); c != nil && *c != nil {
		return (*c).ClientOf(ctx, number)
	}
	return "", false
}

// Login checks the password of a client (module.Logins). With no
// client directory, or a directory that cannot check passwords, it
// returns module.ErrNoLogins.
//
//   - user: the user name of the client.
//   - password: the password, in clear text.
func (s *Switch) Login(ctx context.Context, user, password string) ([]string, error) {
	if c := s.clients.Load(); c != nil && *c != nil {
		if l, ok := (*c).(module.Logins); ok {
			return l.Login(ctx, user, password)
		}
	}
	return nil, module.ErrNoLogins
}

// SetMusic sets the music on hold of the hosts.
//
//   - m: the music; nil for none.
func (s *Switch) SetMusic(m module.Music) { s.music.Store(&m) }

// MusicOnHold returns the music of a class for one call. With no music,
// it returns false.
//
//   - class: the class name; "" is the default class.
func (s *Switch) MusicOnHold(class string) (module.MusicStream, bool) {
	if m := s.music.Load(); m != nil && *m != nil {
		return (*m).MusicOnHold(class)
	}
	return nil, false
}

// SetSpeaker sets the speech engine of the hosts.
//
//   - sp: the engine; nil for none.
func (s *Switch) SetSpeaker(sp module.Speaker) { s.speaker.Store(&sp) }

// SetRecognizer sets the speech recognition engine of the hosts.
//
//   - r: the engine; nil for none.
func (s *Switch) SetRecognizer(r module.Recognizer) { s.recognize.Store(&r) }

// SetAssistant sets the language model of the hosts.
//
//   - a: the model; nil for none.
func (s *Switch) SetAssistant(a module.Assistant) { s.assistant.Store(&a) }

// Chat asks the language model (module.Assistant). With no model, it
// returns module.ErrNoAssistant.
func (s *Switch) Chat(ctx context.Context, system, user string) (string, error) {
	if a := s.assistant.Load(); a != nil && *a != nil {
		return (*a).Chat(ctx, system, user)
	}
	return "", module.ErrNoAssistant
}

// Recognize changes speech to text with the recognition engine
// (module.Recognizer). With no engine, it returns
// module.ErrNoRecognizer.
func (s *Switch) Recognize(ctx context.Context, audio []int16, lang string) (string, error) {
	if r := s.recognize.Load(); r != nil && *r != nil {
		return (*r).Recognize(ctx, audio, lang)
	}
	return "", module.ErrNoRecognizer
}

// Speak makes speech with the speech engine (module.Speaker). With no
// engine, it returns module.ErrNoSpeech.
func (s *Switch) Speak(ctx context.Context, text string) ([]int16, error) {
	if sp := s.speaker.Load(); sp != nil && *sp != nil {
		return (*sp).Speak(ctx, text)
	}
	return nil, module.ErrNoSpeech
}

// SetPrompts sets the recorded voice prompts of the hosts.
//
//   - p: the prompts; nil for none.
func (s *Switch) SetPrompts(p module.Prompts) { s.prompts.Store(&p) }

// SetPhonebook sets the company phonebook (module.Phonebook). The
// calls that run keep the old one until they ask again.
//
//   - p: the phonebook; nil for none.
func (s *Switch) SetPhonebook(p module.Phonebook) { s.phonebook.Store(&p) }

// Phonebook returns the phonebook of SetPhonebook, or nil.
func (s *Switch) Phonebook() module.Phonebook {
	if p := s.phonebook.Load(); p != nil {
		return *p
	}
	return nil
}

// Contacts returns the contacts of the phonebook (module.Phonebook),
// or nil if there is none.
func (s *Switch) Contacts() []module.Contact {
	if b := s.Phonebook(); b != nil {
		return b.Contacts()
	}
	return nil
}

// Match finds contacts by keypad digits (module.Phonebook).
func (s *Switch) Match(keys string, last bool) []module.Contact {
	if b := s.Phonebook(); b != nil {
		return b.Match(keys, last)
	}
	return nil
}

// Name returns the name of a number in the phonebook
// (module.Phonebook).
func (s *Switch) Name(number string) (string, bool) {
	if b := s.Phonebook(); b != nil {
		return b.Name(number)
	}
	return "", false
}

// Prompt returns named voice prompts (module.Prompts). With no
// prompts, it returns module.ErrNoPrompt.
//
//   - lang: the language; "" is the default language.
//   - names: the prompt names, for example "vm-youhave".
func (s *Switch) Prompt(ctx context.Context, lang string, names ...string) ([]int16, error) {
	if p := s.prompts.Load(); p != nil && *p != nil {
		return (*p).Prompt(ctx, lang, names...)
	}
	return nil, module.ErrNoPrompt
}

// Host returns the host of one module instance. The host implements
// module.Switch, module.Directory, module.Clients, module.Logins, module.Speaker,
// module.Recognizer, module.Prompts, module.Music, module.Features, module.Pickup,
// module.Exchange, module.Monitor, module.Phonebook and module.Router.
//
//   - id: the module ID, for the logs.
//   - decode: reads the configuration of the instance; nil means no
//     configuration.
func (s *Switch) Host(id string, decode func(v any) error) module.Host {
	return &host{sw: s, log: s.log.With("module", id), decode: decode}
}

// host implements module.Switch for one module instance.
type host struct {
	sw     *Switch
	log    *slog.Logger
	decode func(v any) error
}

// Logger returns the logger of the instance.
func (h *host) Logger() *slog.Logger { return h.log }

// Decode reads the configuration of the instance.
func (h *host) Decode(v any) error {
	if h.decode == nil {
		return nil
	}
	return h.decode(v)
}

// Credentials returns the credentials of a user (module.Directory).
func (h *host) Credentials(user string) (module.Credentials, bool) { return h.sw.Credentials(user) }

// ClientOf returns the client of a phone number (module.Clients).
func (h *host) ClientOf(ctx context.Context, number string) (string, bool) {
	return h.sw.ClientOf(ctx, number)
}

// Login checks the password of a client (module.Logins).
func (h *host) Login(ctx context.Context, user, password string) ([]string, error) {
	return h.sw.Login(ctx, user, password)
}

// MusicOnHold returns the music on hold of a class (module.Music).
func (h *host) MusicOnHold(class string) (module.MusicStream, bool) { return h.sw.MusicOnHold(class) }

// UserFeatures returns the settings of a user (module.Features). With
// no settings store, a user has no settings.
func (h *host) UserFeatures(ctx context.Context, user string) (module.UserFeatures, error) {
	if f := h.sw.userFeatures(); f != nil {
		return f.UserFeatures(ctx, user)
	}
	return module.UserFeatures{}, nil
}

// SetUserFeatures changes the settings of a user (module.Features).
// With no settings store, it returns an error.
func (h *host) SetUserFeatures(ctx context.Context, user string, f module.UserFeatures) error {
	if fs := h.sw.userFeatures(); fs != nil {
		return fs.SetUserFeatures(ctx, user, f)
	}
	return errors.New("core: no store for the user features")
}

// Ringing records a ringing call (module.Pickup).
func (h *host) Ringing(users ...string) (<-chan module.Handoff, func()) {
	return h.sw.Ringing(users...)
}

// Pick picks up a ringing call (module.Pickup).
func (h *host) Pick(user string, c module.Handoff) bool { return h.sw.Pick(user, c) }

// PickAny gives a call to the oldest call that rings one of some users.
func (h *host) PickAny(users []string, c module.Handoff) bool { return h.sw.PickAny(users, c) }

// Offer offers a leg (module.Exchange).
func (h *host) Offer(id string, take func(by string) (module.Lent, bool)) func() {
	return h.sw.Offer(id, take)
}

// Take takes an offered leg (module.Exchange).
func (h *host) Take(id, by string) (module.Lent, bool) { return h.sw.Take(id, by) }

// Contacts returns the company phonebook (module.Phonebook).
func (h *host) Contacts() []module.Contact { return h.sw.Contacts() }

// Match finds contacts by keypad digits (module.Phonebook).
func (h *host) Match(keys string, last bool) []module.Contact { return h.sw.Match(keys, last) }

// Name returns the name of a number in the phonebook
// (module.Phonebook).
func (h *host) Name(number string) (string, bool) { return h.sw.Name(number) }

// Watch makes a call available to supervisors (module.Monitor).
func (h *host) Watch(user string, join func(ctx context.Context, s module.Spy) error) func() {
	return h.sw.Watch(user, join)
}

// Spy connects a supervisor to the call of a user (module.Monitor).
func (h *host) Spy(ctx context.Context, user string, s module.Spy) error {
	return h.sw.Spy(ctx, user, s)
}

// Route routes a call through the dialplan (module.Router).
func (h *host) Route(ctx context.Context, call module.Call, dest string) error {
	return h.sw.Route(ctx, call, dest)
}

// Recognize changes speech to text (module.Recognizer).
func (h *host) Recognize(ctx context.Context, audio []int16, lang string) (string, error) {
	return h.sw.Recognize(ctx, audio, lang)
}

// Chat asks the language model (module.Assistant).
func (h *host) Chat(ctx context.Context, system, user string) (string, error) {
	return h.sw.Chat(ctx, system, user)
}

// Speak makes speech (module.Speaker).
func (h *host) Speak(ctx context.Context, text string) ([]int16, error) { return h.sw.Speak(ctx, text) }

// Prompt returns named voice prompts (module.Prompts).
func (h *host) Prompt(ctx context.Context, lang string, names ...string) ([]int16, error) {
	return h.sw.Prompt(ctx, lang, names...)
}

// Dial makes an outgoing leg.
func (h *host) Dial(ctx context.Context, target string, opts module.DialOptions) (module.Leg, error) {
	return h.sw.Dial(ctx, target, opts)
}

// SendText sends a text message with the channel of the target scheme
// (module.Texter).
//
//   - target: for example "sip:201" or "gsm:+15551234".
//   - t: the message.
func (s *Switch) SendText(ctx context.Context, target string, t module.Text) error {
	scheme, _, _ := strings.Cut(target, ":")
	tx, ok := s.channels[scheme].(module.Texter)
	if !ok {
		return fmt.Errorf("%w: %q", module.ErrNoText, target)
	}
	return tx.SendText(ctx, target, t)
}

// SendText sends a text message (module.Texter).
func (h *host) SendText(ctx context.Context, target string, t module.Text) error {
	return h.sw.SendText(ctx, target, t)
}
