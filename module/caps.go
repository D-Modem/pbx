package module

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/network"
)

// Host is what the core gives to a module instance when it loads it.
type Host interface {
	// Logger returns the logger of the instance. Each record has the
	// module ID.
	Logger() *slog.Logger
	// Decode puts the configuration of the instance into v (a pointer
	// to a struct of the module).
	Decode(v any) error
}

// Leg is one side of a call: a SIP dialog, a DAHDI channel or a USB
// modem line.
type Leg interface {
	// ID returns a unique ID of the leg, for the logs and the CDR.
	ID() string
	// Media returns the audio of the leg.
	Media() media.Endpoint
	// Hangup ends the leg.
	//
	//   - cause: the Q.850 cause code, for example 16 (normal clearing).
	Hangup(ctx context.Context, cause int) error
}

// Call is an incoming leg that a dialplan application controls.
type Call interface {
	Leg
	// Caller returns who makes the call, for the toll fraud policy and
	// the caller ID of outgoing legs.
	Caller() guard.Caller
	// Offered returns the formats that the caller can use, in the
	// order of the caller.
	Offered() []media.Format
	// Ring tells the caller that the far end rings (SIP 180).
	Ring(ctx context.Context) error
	// Answer answers the call, if it is not answered.
	Answer(ctx context.Context) error
	// SetMode sets the media mode of the call. Modem, fax and ISDN
	// data applications set media.ModeData before they answer.
	SetMode(mode media.Mode) error
	// SetFormat makes Answer use this format. It must be one of
	// Offered. A bridge uses it to give both legs the same codec, so
	// that no transcoding is necessary.
	SetFormat(f media.Format) error
}

// DialOptions are the options of an outgoing leg.
type DialOptions struct {
	Caller guard.Caller // who makes the call; the policy checks it
	From   string       // the caller ID (number or user) to send
	// KeepFrom tells that the route chose From (app.dial "cid="): a
	// trunk sends it in place of its own fixed caller ID.
	KeepFrom bool
	// Hide asks the far end to show no caller ID (privacy). A trunk
	// still gets the caller ID in a separate header, for emergency
	// calls and the trace of the carrier.
	Hide    bool
	Formats []media.Format // the formats to offer, in order of preference
	Mode    media.Mode     // the media mode of the leg
	// AutoAnswer asks the phone to answer at once, on its speaker, for
	// paging and intercom. A trunk ignores it.
	AutoAnswer bool
	// Alert is the value of the Alert-Info header for a distinctive
	// ring, for example "<http://127.0.0.1/Bellcore-dr2>;info=Bellcore-dr2";
	// empty for the usual ring. A phone gets it only without
	// AutoAnswer. A trunk ignores it.
	Alert string
	// Video are the video codecs to offer, usually the video of the
	// incoming call; nil offers no video.
	Video []VideoCodec
	// RTT asks the leg to offer a real-time text stream (T.140),
	// usually because the incoming call has one.
	RTT bool
	// Tariff is the price of a call on a trunk. The trunk adds the cost
	// of the call to its spend for today (guard.TrunkLimits). nil: the
	// cost is not known.
	Tariff *Tariff
	// Parent is the ID of the call that the leg is for, for example the
	// call that rings a phone; empty if none. The line events give it.
	Parent string
}

// Tariff is the price of a call. The trunk bills the first Minimum
// seconds, then each Increment seconds or part of it, at Rate.
type Tariff struct {
	Rate      int64 // the price of one minute, in 1/1000000 of the currency
	Minimum   int   // the seconds that each answered call costs at least; 0 for none
	Increment int   // the billing step in seconds after Minimum; 0 is 1
}

// Cost returns the cost of an answered call, in 1/1000 of the currency
// (the unit of guard.TrunkLimits.MaxSpendDay), rounded up.
//
//   - talk: the time from the answer to the end.
func (t Tariff) Cost(talk time.Duration) int64 {
	if talk <= 0 {
		return 0
	}
	sec := int64((talk + time.Second - 1) / time.Second) // part of a second counts
	min, inc := int64(t.Minimum), int64(max(t.Increment, 1))
	if sec <= min {
		sec = min
	} else {
		sec = min + (sec-min+inc-1)/inc*inc
	}
	micro := sec * t.Rate / 60
	if sec*t.Rate%60 != 0 {
		micro++
	}
	return (micro + 999) / 1000
}

// Channel is the capability of a channel driver (KindChannel).
type Channel interface {
	Module
	// Scheme returns the prefix of the targets of the driver, for
	// example "sip" for "sip:201".
	Scheme() string
	// Dial makes an outgoing leg and returns when the far end answers.
	// If the far end does not answer, the error is a *DialError.
	//
	//   - target: the address in the format of the driver, for
	//     example "sip:201" or "sip:+15551000@pstn".
	//   - opts: the options of the leg.
	Dial(ctx context.Context, target string, opts DialOptions) (Leg, error)
}

// DialError tells why an outgoing leg did not answer.
type DialError struct {
	Cause int    // the Q.850 cause code, for example 17 (user busy)
	Text  string // the reason, for the logs
	// Declined tells that the person refused the call on the phone,
	// for example with the decline key (SIP 603 from a phone). The
	// routes treat it as busy, so that the call goes to voicemail.
	Declined bool
	// Completion is the call completion that the far network offers,
	// or nil (CCBS, CCNR).
	Completion Completion
}

// Completion is the call completion that the far network offers for an
// outside call that got busy (CCBS) or no answer (CCNR). The far network
// watches the number and tells when it is free.
type Completion interface {
	// NoAnswer tells if the offer is for no answer. Else it is for busy.
	NoAnswer() bool
	// Wait asks the far network to watch the number. It returns nil
	// when the number is free. When ctx ends, it stops the watch.
	Wait(ctx context.Context) error
	// Recall calls the number again, after Wait. The far network gives
	// the call to the number before other calls. The leg has the
	// options of the first call, with other formats.
	//
	//   - formats: the formats that the leg can use.
	Recall(ctx context.Context, formats []media.Format) (Leg, error)
	// Cancel stops the watch, if Recall did not come.
	Cancel()
}

// Error returns the cause and the reason.
func (e *DialError) Error() string { return fmt.Sprintf("dial: cause %d: %s", e.Cause, e.Text) }

// Switch is a Host that can make calls. The core gives a Switch to apps
// that connect calls, for example app.dial.
type Switch interface {
	Host
	// Dial makes an outgoing leg with the channel driver of the
	// scheme of target.
	Dial(ctx context.Context, target string, opts DialOptions) (Leg, error)
}

// Credentials are the secrets that a user keys on the phone keypad to
// log in, for example in app.auth or for voicemail.
type Credentials struct {
	PIN  string `json:"pin"`  // a fixed PIN of digits; empty for none
	TOTP string `json:"totp"` // the base32 secret of a time-based PIN (package otp); empty for none
}

// Directory finds the credentials of users. The core gives a host that
// implements it to all apps.
type Directory interface {
	// Credentials returns the credentials of a user, and false if the
	// user is not known.
	//
	//   - user: the number of the user, for example "201".
	Credentials(user string) (Credentials, bool)
}

// Clients finds the client (a user of the BBS) of a phone number. The
// core gives a host that implements it to all apps. A caller ID can be
// false: use the result to greet a caller or to fill in a form, not to
// give access.
type Clients interface {
	// ClientOf returns the user name of the client that has the
	// number, and false if no client has it.
	//
	//   - number: the caller ID.
	ClientOf(ctx context.Context, number string) (string, bool)
}

// Logins checks the passwords of clients (the users of the BBS). The
// core gives a host that implements it to all apps.
type Logins interface {
	// Login checks the user name and the password of a client. It
	// returns the phone numbers of the client. It returns ErrNoLogins
	// when there is no client directory, and another error when the
	// log-in is not correct.
	//
	//   - user: the user name of the client.
	//   - password: the password, in clear text.
	Login(ctx context.Context, user, password string) ([]string, error)
}

// ErrNoLogins tells that the PBX has no client directory.
var ErrNoLogins = errors.New("module: no client directory; set the \"store\" object")

// Music gives music on hold. The core gives a host that implements it
// to all apps.
type Music interface {
	// MusicOnHold returns the music of a class for one call, and false
	// if the class does not exist. Close it at the end of the call.
	//
	//   - class: the class name; "" is the default class.
	MusicOnHold(class string) (MusicStream, bool)
}

// MusicStream is the music on hold of one call.
type MusicStream interface {
	// Fill writes the next music into p, encoded for codec, and
	// returns false if it cannot make that codec.
	Fill(codec media.Codec, p []byte) bool
	// Idle tells that the hold ended: the stream can stop to listen.
	Idle()
	// Close ends the music of the call.
	Close()
}

// Speaker makes speech from text, for prompts. The core gives a host
// that implements it to all apps.
type Speaker interface {
	// Speak returns the speech of a text as 16-bit samples at 8000 Hz.
	// The caller must not change the result.
	Speak(ctx context.Context, text string) ([]int16, error)
}

// ErrNoSpeech tells that the core has no speech engine.
var ErrNoSpeech = errors.New("module: no text-to-speech engine")

// Recognizer changes speech to text, for apps that listen to the
// caller. The core gives a host that implements it to all apps.
type Recognizer interface {
	// Recognize returns the text of the speech in audio; "" if the
	// audio has no words.
	//
	//   - audio: 16-bit samples at 8000 Hz.
	//   - lang: the language, for example "en"; "" uses the default.
	Recognize(ctx context.Context, audio []int16, lang string) (string, error)
}

// ErrNoRecognizer tells that the core has no speech recognition engine.
var ErrNoRecognizer = errors.New("module: no speech recognition engine")

// Assistant asks a language model, for apps that understand what the
// caller says, for example app.receptionist. The core gives a host
// that implements it to all apps.
type Assistant interface {
	// Chat returns the answer of the language model.
	//
	//   - system: the instructions.
	//   - user: the input, for example the words of the caller.
	Chat(ctx context.Context, system, user string) (string, error)
}

// ErrNoAssistant tells that the core has no language model.
var ErrNoAssistant = errors.New("module: no language model; set llm_model in the \"ai\" object")

// Prompts plays recorded voice prompts by name, for example the
// prompt sets of Asterisk that "dpbx -fetch-prompts" downloads. The
// core gives a host that implements it to all apps.
type Prompts interface {
	// Prompt returns the named prompts, joined end to end, as 16-bit
	// samples at 8000 Hz. If one name is missing, it returns
	// ErrNoPrompt and no samples, so that the app can say the full
	// sentence with Speaker in place of the prompts. The caller must
	// not change the result.
	//
	//   - lang: the language, for example "en" or "en_GB"; "" is the
	//     default language. A missing "en_GB" prompt comes from "en".
	//   - names: the prompt names, for example "vm-youhave" or
	//     "digits/20".
	Prompt(ctx context.Context, lang string, names ...string) ([]int16, error)
}

// ErrNoPrompt tells that a prompt is not installed, or that the core
// has no prompts.
var ErrNoPrompt = errors.New("module: no such voice prompt")

// Router sends an incoming call to its destination. The core
// implements it; a channel driver calls it for each new call. The host
// of an app implements it too, so that an app can send a leg to a new
// number, for example after a blind transfer.
type Router interface {
	// Route runs the dialplan for a call and returns when the call is
	// done with it.
	//
	//   - call: the incoming call. It is not answered yet.
	//   - dest: the dialled number or user, for example "600".
	Route(ctx context.Context, call Call, dest string) error
}

// Goto is the error that an app returns to send the call to another
// route of the dialplan, as Goto in Asterisk. The core runs the route
// of the new context and number. The call is not answered or hung up
// by the jump.
type Goto struct {
	Context  string        // the new context; empty keeps the context
	Exten    string        // the new number; empty keeps the number
	Fallback string        // the number to use if Exten has no route, for example "i" for a menu; empty for none
	Caller   *guard.Caller // the new caller, for example after a log-in; nil keeps the caller
}

// Error tells where the call goes.
func (g *Goto) Error() string { return fmt.Sprintf("goto %s,%s", g.Context, g.Exten) }

// Receiver is an optional interface of a channel driver that receives
// calls, for example a SIP listener.
type Receiver interface {
	// Receive runs the listener of the channel. It gives each incoming
	// call to r, in a new goroutine, until ctx ends.
	Receive(ctx context.Context, r Router) error
}

// App is the capability of a dialplan application (KindApp).
type App interface {
	Module
	// Run runs the application on a call. It returns when the
	// application is done with the call.
	//
	//   - call: the call to work on.
	//   - args: the arguments from the dialplan.
	Run(ctx context.Context, call Call, args []string) error
}

// Service is the capability of a background service (KindService).
type Service interface {
	Module
	// Run runs the service until ctx is cancelled.
	Run(ctx context.Context) error
}

// Optional lifecycle interfaces. A module implements only the ones that
// it needs. Load and Close call them in this order: Provision, Validate,
// (use), Close.
type (
	// Provisioner reads the configuration and gets resources.
	Provisioner interface{ Provision(host Host) error }
	// Validator makes sure the provisioned module is correct.
	Validator interface{ Validate() error }
	// Closer releases the resources of the module.
	Closer = io.Closer
)

// Load makes, provisions and validates one instance of a module.
//
//   - id: the module ID, for example "app.echo".
//   - host: the host of this instance.
//
// If Validate fails, Load closes the instance before it returns the error.
func Load(id string, host Host) (Module, error) {
	info, ok := Lookup(id)
	if !ok {
		return nil, fmt.Errorf("module: %q is not in this binary", id)
	}
	m := info.New()
	if p, ok := m.(Provisioner); ok {
		if err := p.Provision(host); err != nil {
			return nil, fmt.Errorf("module %s: provision: %w", id, err)
		}
	}
	if v, ok := m.(Validator); ok {
		if err := v.Validate(); err != nil {
			return nil, errors.Join(fmt.Errorf("module %s: validate: %w", id, err), Close(m))
		}
	}
	return m, nil
}

// Close closes a module instance if it implements Closer.
//
//   - m: the instance from Load.
func Close(m Module) error {
	if c, ok := m.(Closer); ok {
		return c.Close()
	}
	return nil
}

// UserFeatures are the call settings that a user sets from the phone
// with feature codes: do not disturb and call forwarding.
type UserFeatures struct {
	DND             bool   // do not disturb: calls to the user are busy
	ForwardAll      string // the number that gets all calls; empty for none
	ForwardBusy     string // the number that gets calls when the user is busy; empty for none
	ForwardNoAnswer string // the number that gets calls that the user does not answer; empty for none
	// RejectAnonymous refuses calls with no caller ID.
	RejectAnonymous bool
	// CallWaitingOff makes the user busy for a new call while the user
	// is in a call.
	CallWaitingOff bool
	// FollowMeOff rings only the phones of local users in a hunt list
	// of the user (follow-me).
	FollowMeOff bool
	// HideCallerID sends the calls of the user with no caller ID. The
	// option "show" of app.dial shows it for one call.
	HideCallerID bool
	// SpeedDial are the numbers of the speed dial keys 0 to 9; empty
	// for none.
	SpeedDial [10]string
	// Blocked are the caller IDs that cannot call the user.
	Blocked []string
	// FilterOff turns off the filter of an executive: calls ring the
	// executive and not the assistant (app.dial "executives").
	FilterOff bool
}

// IsZero tells if the user has no settings.
func (f UserFeatures) IsZero() bool {
	return f.Equal(UserFeatures{})
}

// Equal tells if two sets of settings are the same.
func (f UserFeatures) Equal(g UserFeatures) bool {
	return f.DND == g.DND && f.ForwardAll == g.ForwardAll && f.ForwardBusy == g.ForwardBusy &&
		f.ForwardNoAnswer == g.ForwardNoAnswer && f.RejectAnonymous == g.RejectAnonymous &&
		f.CallWaitingOff == g.CallWaitingOff && f.FollowMeOff == g.FollowMeOff &&
		f.HideCallerID == g.HideCallerID && f.SpeedDial == g.SpeedDial && slices.Equal(f.Blocked, g.Blocked) &&
		f.FilterOff == g.FilterOff
}

// Blocks tells if the user blocked a caller ID. The last 10 digits
// must be the same, so that "+15555550100" and "5555550100" match.
//
//   - number: the caller ID.
func (f UserFeatures) Blocks(number string) bool {
	n := lastDigits(number)
	if n == "" {
		return false
	}
	for _, b := range f.Blocked {
		if lastDigits(b) == n {
			return true
		}
	}
	return false
}

// lastDigits returns the last 10 digits of a number, or "" if it has
// no digits.
func lastDigits(number string) string {
	d := make([]byte, 0, len(number))
	for i := 0; i < len(number); i++ {
		if c := number[i]; c >= '0' && c <= '9' {
			d = append(d, c)
		}
	}
	if len(d) > 10 {
		d = d[len(d)-10:]
	}
	return string(d)
}

// Anonymous tells if a caller ID shows no number: it is empty, it has
// no digits, or it is "anonymous" or similar.
//
//   - number: the caller ID.
func Anonymous(number string) bool {
	return lastDigits(number) == ""
}

// Features keeps the UserFeatures of the users. The core gives a host
// that implements it to all apps.
type Features interface {
	// UserFeatures returns the settings of a user. A user with no
	// settings gets the zero value.
	//
	//   - user: the number of the user, for example "201".
	UserFeatures(ctx context.Context, user string) (UserFeatures, error)
	// SetUserFeatures replaces the settings of a user.
	//
	//   - user: the number of the user.
	//   - f: the new settings.
	SetUserFeatures(ctx context.Context, user string, f UserFeatures) error
}

// Handoff is a call that one app lends to another app, for example a
// call that picks up a call that rings another phone. The app that
// takes the call answers it and uses it. The lender keeps the call
// until Release, and then ends it.
type Handoff struct {
	Call Call
	// Release gives the call back. err is nil if the other app used
	// the call, or tells why it did not.
	Release func(err error)
}

// Pickup lets a user answer a call that rings another user. The core
// gives a host that implements it to all apps.
type Pickup interface {
	// Ringing records that a call rings some users. A call from Pick
	// comes on picks. Call done when the users stop ringing; then
	// release each handoff that is still on picks.
	//
	//   - users: the numbers of the users, for example ["201", "202"].
	Ringing(users ...string) (picks <-chan Handoff, done func())
	// Pick gives a call to a call that rings a user. It tells if a
	// ringing call took it.
	//
	//   - user: the user that rings; "" picks the call that has rung
	//     for the longest time.
	//   - h: the call that picks up.
	Pick(user string, h Handoff) bool
	// PickAny gives a call to the call that has rung for the longest
	// time and that rings one of some users. It tells if a ringing
	// call took it.
	//
	//   - users: the users, for example the members of a pickup group.
	//   - h: the call that picks up.
	PickAny(users []string, h Handoff) bool
}

// ErrNotPicked tells a call that picks up that the ringing call
// stopped, or that the two calls have no common codec.
var ErrNotPicked = errors.New("module: the call was not picked up")

// Transfer is a request from a phone to transfer its call: SIP REFER
// (RFC 3515). The bridge of the call does the transfer.
type Transfer struct {
	// Target is the number for a blind transfer: the other side of the
	// call goes to it. Empty for an attended transfer.
	Target string
	// Replaces is the ID of the other leg of the phone, for an
	// attended transfer: the other side of the call joins the far side
	// of that leg (RFC 3891). Empty for a blind transfer.
	Replaces string
	// Done tells the phone the result.
	Done func(ok bool)
}

// Replacing is an incoming call that takes the place of a dialog of
// another call: SIP INVITE with a Replaces header (RFC 3891). A phone
// of a shared line sends one to take a call that another phone holds.
// The core does not route such a call by its number: app.retrieve
// takes the far side of the other call with Exchange.Take.
type Replacing interface {
	Call
	// Replaces returns the ID of the leg to replace, or "" for a
	// usual call.
	Replaces() string
}

// Transferable is a leg whose far end can transfer the call. A channel
// driver implements it on a leg of a phone of a user that logged in.
type Transferable interface {
	Leg
	// Transfers returns the transfer requests of the far end.
	Transfers() <-chan Transfer
	// Transferrer returns the user of the far end: a transfer goes
	// through the routes of this user.
	Transferrer() guard.Caller
	// Ended closes when the far end hangs up.
	Ended() <-chan struct{}
}

// T38Params are the T.38 attributes of an SDP (ITU-T T.38 annex D),
// for example "T38FaxVersion:0". A relay gives them from one leg to the
// other with no change.
type T38Params struct {
	Attrs []string
}

// NoiseStopper is a leg that can stop comfort noise (RFC 3389) on a
// voice call: it drops the comfort noise packets of the far end and
// sends none. A bridge calls it when it hears a modem or a fax machine.
type NoiseStopper interface {
	StopComfortNoise()
}

// T38Switch is a request of the far end of a leg to change the media of
// the call from audio to T.38 fax (a re-INVITE with m=image).
type T38Switch struct {
	Params T38Params
	// Reply answers the request: the parameters of the answer and true,
	// or false to refuse it (the call stays on audio).
	Reply func(p T38Params, ok bool)
}

// FaxRelay is a leg whose media can change to T.38 fax over UDPTL. A
// bridge of two such legs relays the T.38 packets (T.38 pass-through).
// A channel driver implements it on legs that can do T.38.
type FaxRelay interface {
	Leg
	// T38Switches returns the requests of the far end to change to T.38.
	T38Switches() <-chan T38Switch
	// SwitchT38 asks the far end to change to T.38 with the parameters
	// of the other leg. It returns the parameters of the answer.
	SwitchT38(ctx context.Context, p T38Params) (T38Params, error)
	// FaxMedia returns the UDPTL packets of the leg after a change to
	// T.38.
	FaxMedia() media.PacketEndpoint
}

// VideoCodec is one video payload type of a call, as the SDP gives
// it. D-PBX does not decode video: it gives the codecs of one leg to
// the other, and relays the packets.
type VideoCodec struct {
	PT   uint8    // the RTP payload type
	Name string   // for example "H264" or "VP8"
	Rate int      // the clock rate, usually 90000
	Fmtp string   // the a=fmtp parameters, or empty
	FB   []string // the a=rtcp-fb values, for example "nack pli"
}

// Video is a leg with a video stream. A bridge of two such legs relays
// the video packets (video pass-through). A channel driver implements
// it on legs that can carry video.
type Video interface {
	Leg
	// VideoCodecs returns the video codecs: the offer of an incoming
	// call before Answer, else the codecs of the answer. nil if the
	// leg has no video.
	VideoCodecs() []VideoCodec
	// VideoMedia returns the video RTP and RTCP packets after the
	// answer, or nil if the leg has no video.
	VideoMedia() media.PacketEndpoint
}

// VideoCall is an incoming call that can answer with video.
type VideoCall interface {
	Call
	Video
	// AcceptVideo makes Answer accept the video stream with these
	// codecs, which must be in the offer. Without it, Answer refuses
	// the video stream.
	AcceptVideo(codecs []VideoCodec) error
}

// VideoGrid is an incoming call that can carry more than one video
// stream on its transport, as the meeting page of a browser does: more
// streams that it gets (the tiles of a grid), and a shared screen that
// it sends. A conference room uses it. Other apps see one video stream.
type VideoGrid interface {
	VideoCall
	// GridOffer returns, before Answer, the number of tiles that the
	// offer can get, and if it can send a shared screen.
	GridOffer() (tiles int, screen bool)
	// AcceptGrid makes Answer accept this number of tiles and, if
	// screen is true, the shared screen, in the codec of AcceptVideo.
	// Call it after AcceptVideo.
	AcceptGrid(tiles int, screen bool)
	// GridStreams returns, after Answer, the SSRCs of the streams that
	// the call gets: the main stream first, then the tiles. It also
	// returns the SSRC of the shared screen that the call sends, or 0.
	// out is empty when the call accepted no grid.
	GridStreams() (out []uint32, screen uint32)
}

// RTT is a leg with a real-time text stream (T.140, RFC 4103): the
// characters that a person types, at the time that they type them. A
// bridge of two such legs relays the text. A channel driver implements
// it on legs that can carry text.
type RTT interface {
	Leg
	// RTTMedia returns the text of the leg after the answer, or nil if
	// the leg has no text stream.
	RTTMedia() media.TextEndpoint
}

// RTTCall is an incoming call that can answer with real-time text.
type RTTCall interface {
	Call
	RTT
	// RTTOffered tells if the offer of the call has a text stream that
	// the channel can accept.
	RTTOffered() bool
	// AcceptRTT makes Answer accept the text stream of the offer.
	// Without it, Answer refuses the text stream.
	AcceptRTT() error
}

// Lent is a leg that one app lends to another: the far side of a
// bridge for an attended transfer, or a parked call. The app that takes
// it calls Release when it is done, and then the lender ends the leg.
type Lent struct {
	Leg     Leg
	Release func()
}

// Exchange lets an app take a leg that another app offers. The core
// gives a host that implements it to all apps.
type Exchange interface {
	// Offer offers a leg under an ID until withdraw. take gives the leg,
	// or false if it cannot.
	//
	//   - id: the key, for example the ID of the transferring leg of a
	//     bridge, or "park:701".
	//   - take: called by Take. by is the user that takes, or "".
	Offer(id string, take func(by string) (Lent, bool)) (withdraw func())
	// Take takes the leg that is offered under an ID.
	//
	//   - by: the user that takes; the offer can check it.
	Take(id, by string) (Lent, bool)
}

// VoicemailMessage is one message in a voicemail box.
type VoicemailMessage struct {
	ID       string        // unique in the box
	From     string        // the caller's number or user; empty if unknown
	FromName string        // the caller ID name; empty if none
	Time     time.Time     // when the message was left
	Duration time.Duration // the length of the audio
	New      bool          // nobody listened to it yet
	// Transcript is the text of the message from the speech
	// recognition engine; empty if none.
	Transcript string
}

// Voicemail keeps the voicemail boxes. The core gives a host that
// implements it to all apps; with no voicemail configured, each method
// returns ErrNoVoicemail or reports no box.
type Voicemail interface {
	// HasMailbox tells if a box exists.
	HasMailbox(box string) bool
	// Save adds a message to a box.
	//
	//   - m: the message; Save sets ID and New.
	//   - audio: 16-bit samples at 8000 Hz.
	Save(ctx context.Context, box string, m VoicemailMessage, audio []int16) error
	// Messages returns the messages of a box: the new ones first, each
	// group from the oldest to the newest.
	Messages(box string) ([]VoicemailMessage, error)
	// Audio returns the samples of a message.
	Audio(box, id string) ([]int16, error)
	// MarkOld marks a message as heard.
	MarkOld(box, id string) error
	// Delete removes a message.
	Delete(box, id string) error
	// Greeting returns the recorded greeting of a box; nil if none.
	Greeting(box string) []int16
	// SetGreeting records the greeting of a box; nil removes it.
	SetGreeting(box string, audio []int16) error
	// Counts returns the number of new and old messages of a box.
	Counts(box string) (newMsgs, oldMsgs int)
}

// ErrNoVoicemail tells that D-PBX has no voicemail, or that the box
// does not exist.
var ErrNoVoicemail = errors.New("module: no such voicemail box")

// MessageWaiting is an optional interface of a channel driver that can
// light the message waiting lamp of a phone (RFC 3842 in SIP).
type MessageWaiting interface {
	// SetMessageWaiting tells the phone of a user the number of its
	// voicemail messages.
	SetMessageWaiting(user string, newMsgs, oldMsgs int)
}

// LocalUsers is an optional interface of a channel, and of the host
// of the core: it tells if a target rings a phone of a local user,
// and gives the user name. The apps use the name for the user
// settings, call pickup and voicemail.
type LocalUsers interface {
	// LocalUser returns the user of a target, for example "201" for
	// "sip:201" or "201@acme" for "sip:201@acme" of tenant acme. ok is
	// false for a trunk target.
	LocalUser(target string) (user string, ok bool)
}

// LineState tells if the phone of a local user is in a call. A channel
// that tracks the calls of its users implements it, and the core gives
// a host that implements it to all apps.
type LineState interface {
	// InCall tells if a user has a call that rings or is connected.
	//
	//   - user: the local user, for example "201".
	InCall(user string) bool
}

// The states of a LineEvent.
const (
	LineRinging   = "ringing"   // the phone rings
	LineConnected = "connected" // the call is connected, or the user dials out
	LineEnded     = "ended"
)

// LineEvent is a change of a call on the phone of a local user.
type LineEvent struct {
	User     string // the local user, for example "201"
	ID       string // the ID of the call on the phone, for example the SIP Call-ID
	Parent   string // the ID of the call in the dialplan; the same as ID for a call that the user makes
	Peer     string // the other party: the caller ID, or the dialled number
	Incoming bool   // the user gets the call
	State    string // LineRinging, LineConnected or LineEnded
}

// LineEvents is an optional interface of a channel that tracks the
// calls of its users, for computer telephony (CTI).
type LineEvents interface {
	// WatchLines calls f for each LineEvent until stop. f must not
	// block.
	WatchLines(f func(LineEvent)) (stop func())
}

// CallHistory gives the last calls of each local user. The dialplan
// keeps them in memory, and the core gives a host that implements it
// to all apps. The feature codes use it: malicious call trace
// (app.trace), call return, redial and block the last caller
// (app.features).
type CallHistory interface {
	// LastAnswered returns the record of the last call that a user
	// answered. ok is false if the user answered no call since the
	// start.
	//
	//   - user: the local user, for example "201".
	LastAnswered(user string) (rec CallRecord, ok bool)
	// LastCaller returns the record of the last call that rang the
	// phone of a user, answered or not.
	//
	//   - user: the local user.
	LastCaller(user string) (rec CallRecord, ok bool)
	// LastDialled returns the last number that a user dialled with
	// app.dial, app.hunt or app.lcr.
	//
	//   - user: the local user.
	LastDialled(user string) (number string, ok bool)
}

// Surveys keeps the answers of a survey that comes after the call
// record, for example an SMS reply to a post-call survey. The core gives
// a host that implements it to all apps; with no call records in a
// database, the answers go nowhere.
type Surveys interface {
	// RecordSurvey adds the survey to the call record of callID. It
	// must not block for long.
	RecordSurvey(callID string, s SurveyNote)
}

// EventSink sends the events of apps to the event stream and the
// webhooks of the control API, for example the result of a reminder
// call. The core gives a host that implements it to all apps; with no
// stream, the events go nowhere.
type EventSink interface {
	// Event sends an event.
	//
	//   - kind: the event type, for example "reminder.result".
	//   - data: the data of the event; it must encode as JSON.
	Event(kind string, data any)
}

// Networks gives the named networks of the configuration (usually
// VLANs). The core gives a host that implements it to all modules; with
// no networks configured, the set is empty.
type Networks interface {
	Networks() network.Set
}

// PublicIP gives the public IPv4 address of D-PBX behind NAT, as the
// "public_ip" service finds it. The core gives a host that implements
// it to all modules.
type PublicIP interface {
	// PublicIP returns the last public address. It is not valid if
	// D-PBX does not know it.
	PublicIP() netip.Addr
	// OnPublicIP calls f after each change of the public address,
	// until cancel is called. f must not block.
	OnPublicIP(f func(netip.Addr)) (cancel func())
}

// Certificate gives the TLS certificate that D-PBX gets with ACME
// ("acme" in the configuration). The core gives a host that implements
// it to all modules. GetCertificate fails while there is no
// certificate.
type Certificate interface {
	GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error)
}

// Calendars gives the busy times of the calendars of D-PBX
// ("calendars" in the configuration). The core gives a host that
// implements it to all modules.
type Calendars interface {
	// Busy tells if a calendar has a busy event at a time. It fails
	// for a calendar that is not configured.
	Busy(name string, t time.Time) (bool, error)
}

// NativeMedia is a leg whose network codec is not G.711, for example
// G.722 or Opus. Media gives its audio as G.711, for the apps;
// NativeMedia gives the packets in the network codec, for a bridge to
// a leg with the same codec.
type NativeMedia interface {
	NativeMedia() media.Endpoint
}

// SpyMode is what a supervisor does on a call that it monitors.
type SpyMode int32

// The monitor modes.
const (
	// SpyListen: the supervisor hears the two sides. Nobody hears the
	// supervisor.
	SpyListen SpyMode = iota
	// SpyWhisper: the supervisor also speaks to the user that it
	// monitors (for example an agent). The other side does not hear it.
	SpyWhisper
	// SpyBarge: the supervisor speaks to the two sides.
	SpyBarge
)

// String returns the name of the mode: listen, whisper or barge.
func (m SpyMode) String() string {
	switch m {
	case SpyWhisper:
		return "whisper"
	case SpyBarge:
		return "barge"
	}
	return "listen"
}

// Spy is a request of a supervisor to monitor the call of a user.
type Spy struct {
	// Call is the call of the supervisor. The monitored bridge answers
	// it.
	Call Call
	// By is the user of the supervisor, for the logs.
	By string
	// Mode is the first mode.
	Mode SpyMode
	// Switch lets the supervisor change the mode with keys: 4 listen,
	// 5 whisper, 6 barge.
	Switch bool
	// Beep plays a short tone to the two sides when the supervisor
	// joins. Some laws require it.
	Beep bool
}

// ErrNotMonitored tells that a user has no call that a supervisor can
// monitor: no bridge, or a data call.
var ErrNotMonitored = errors.New("module: the user has no call to monitor")

// Monitor connects a supervisor to the call of a user: listen, whisper
// and barge. The core gives a host that implements it to all apps.
type Monitor interface {
	// Watch makes a call of a user available to supervisors until
	// withdraw.
	//
	//   - user: the user on the call.
	//   - join: connects a supervisor; it returns when the supervisor
	//     hangs up or the call ends.
	Watch(user string, join func(ctx context.Context, s Spy) error) (withdraw func())
	// Spy connects a supervisor to the newest call of a user. It
	// returns ErrNotMonitored if the user has no call.
	Spy(ctx context.Context, user string, s Spy) error
}

// HotDesk is the log-in of a user at a shared phone (hot-desking).
type HotDesk struct {
	Desk  string    `json:"desk"`  // the device account of the shared phone, for example "desk1"
	User  string    `json:"user"`  // the user that is logged in
	Since time.Time `json:"since"` // when the user logged in
	Until time.Time `json:"until"` // when the log-in ends; zero for no end
}

// HotDesks keeps the users that are logged in at shared phones. The
// core gives a host that implements it to all modules. A user is at
// one desk only, and a desk has one user only.
type HotDesks interface {
	// HotLogin logs a user in at a desk. It logs out the user of the
	// desk and logs the user out of another desk.
	HotLogin(d HotDesk)
	// HotLogout logs out the user of a desk. It returns the user, or
	// false if no user was logged in.
	HotLogout(desk string) (user string, ok bool)
	// DeskUser returns the user that is logged in at a desk.
	DeskUser(desk string) (user string, ok bool)
	// UserDesk returns the desk that a user is logged in at.
	UserDesk(user string) (desk string, ok bool)
	// HotDesks returns all log-ins, sorted by desk.
	HotDesks() []HotDesk
}

// Contact is one entry of the company phonebook.
type Contact struct {
	Name   string `json:"name"`   // the name, for example "Ada Lovelace"
	Number string `json:"number"` // the number to dial
	Group  string `json:"group"`  // a group, for example "Sales"; empty for none
}

// Phonebook gives the company phonebook. The core gives a host that
// implements it to all apps; with no phonebook, it has no contacts.
type Phonebook interface {
	// Contacts returns the contacts, sorted by name. The caller must not
	// change the slice.
	Contacts() []Contact
	// Match returns the contacts with a word of the name that starts
	// with the letters of the keypad digits keys (dial by name).
	//
	//   - last: only the last word of the name.
	Match(keys string, last bool) []Contact
	// Name returns the name of a number, and false if the number is
	// not in the phonebook.
	Name(number string) (string, bool)
}

// The states of a fax.
const (
	FaxQueued  = "queued"  // the fax waits for a free line or for the next try
	FaxSending = "sending" // a call is up
	FaxSent    = "sent"
	FaxFailed  = "failed"
)

// FaxStatus is the state of one fax that D-PBX sends.
type FaxStatus struct {
	ID      string
	Number  string
	Source  string // "email", "web", "broadcast" or "demand"
	By      string // the sender address or the GUI user
	Files   int
	State   string // FaxQueued, FaxSending, FaxSent or FaxFailed
	Tries   int
	Pages   int    // the pages that went, after FaxSent
	Problem string // why the fax failed, or why the last try failed
	Created time.Time
	Updated time.Time
}

// FaxFile is one document of a fax from the web GUI.
type FaxFile struct {
	Name string // the file name, for the errors; the data tells PDF or TIFF
	Data []byte
}

// FaxUpload is a fax from the web GUI.
type FaxUpload struct {
	Number string    // the fax number, with or without "+" and separators
	Files  []FaxFile // the documents, in order
	By     string    // the GUI user, for the log and the list
	Notify string    // an email address for the result; "" for none
}

// FaxBroadcast is one document that the web GUI sends to a list of fax
// numbers.
type FaxBroadcast struct {
	Name    string    // a name for the list and the report; "" for none
	Numbers []string  // the fax numbers, with or without "+" and separators
	Files   []FaxFile // the documents, in order, the same for each number
	By      string    // the GUI user, for the log and the list
	Notify  string    // an email address for the report; "" for none
}

// FaxBroadcastStatus is the state of one fax broadcast.
type FaxBroadcastStatus struct {
	ID      string
	Name    string
	By      string
	Total   int  // the numbers of the list
	Sent    int  // the faxes that went
	Failed  int  // the faxes that failed after all tries
	Done    bool // no fax of the list waits or goes
	Created time.Time
	Updated time.Time
	Faxes   []FaxStatus // one for each number, in the order of the list
}

// CSV returns the report of a broadcast as CSV: one line for each
// number, with the state, the pages, the tries and the problem.
func (s FaxBroadcastStatus) CSV() []byte {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write([]string{"number", "state", "pages", "tries", "problem", "updated"})
	for _, f := range s.Faxes {
		w.Write([]string{f.Number, f.State, strconv.Itoa(f.Pages), strconv.Itoa(f.Tries), f.Problem, f.Updated.Format(time.RFC3339)})
	}
	w.Flush()
	return b.Bytes()
}

// FaxDocument is one document of fax-on-demand, with how many callers
// got it since D-PBX started.
type FaxDocument struct {
	Code   string // the keys that select the document
	Name   string // the file name, without the folder
	Asked  int    // the callers that selected the document
	Sent   int    // the faxes that went
	Failed int
}

// MailboxEmail is an optional interface of the voicemail boxes: the
// email address of the owner of each box. Fax to email and email to fax
// use it to give each user a personal fax machine.
type MailboxEmail interface {
	// Email returns the address of a box, or "" for none.
	Email(box string) string
	// BoxOfEmail returns the box that has an address, ignoring case.
	BoxOfEmail(addr string) (string, bool)
}

// Grant is the bandwidth that one call leg takes at a site
// (Admission). The zero Grant tells that the site has no limit.
type Grant struct {
	// Format is the format that the leg must use. The zero Format: the
	// leg can use any of its formats.
	Format media.Format
	// Release gives the bandwidth back at the end of the leg. nil for
	// none. It is safe to call more than once.
	Release func()
}

// Admission is the bandwidth budget of the sites: the call admission
// control (service/sites). The host gives it.
type Admission interface {
	// Site returns the site of a phone; "" for the main site.
	Site(user string, addr netip.Addr) string
	// Admit takes the bandwidth of one leg at a site, in the first
	// offered format or in a smaller codec of the site. It returns an
	// error when the site has no bandwidth for the leg.
	Admit(site string, offered []media.Format) (Grant, error)
	// OverLimit returns the dial plan target for a call that its site
	// has no bandwidth for; "" for none.
	OverLimit(site string) string
}

// SessionRecorder sends the audio of a call to a recording server
// (SIPREC, RFC 7866). The core gives a host that implements it to all
// modules; a channel that implements it does the work.
type SessionRecorder interface {
	// RecordSession starts a recording session for one call. It
	// returns ErrNoRecorder if no recording server is configured.
	RecordSession(ctx context.Context, m RecordingMeta) (RecordingSession, error)
}

// ErrNoRecorder tells that no recording server is configured.
var ErrNoRecorder = errors.New("module: no recording server")

// RecordingMeta describes the call of a recording session, for the
// metadata that the recording server gets.
type RecordingMeta struct {
	CallID   string    // the ID of the call
	From     string    // the caller ID
	FromName string    // the caller name; empty if not known
	To       string    // the dialled number
	Start    time.Time // when the call started
}

// RecordingSession is one call that a recording server records.
type RecordingSession interface {
	// Tap returns an endpoint that sends a copy of each frame that ep
	// reads to the recording server.
	//
	//   - side: 0 for the caller, 1 for the called party.
	Tap(ep media.Endpoint, side int) media.Endpoint
	// Close ends the recording session.
	Close()
}

// DataBearer is a call that tells the protocol of its data on the
// channel, for example an ISDN data call with V.110 or V.120 rate
// adaption. app.worker gives it to the worker in the Open message.
type DataBearer interface {
	// DataProtocol returns "v110 <rate> async", "v110 <rate> sync",
	// "v120", or "" when the call does not tell.
	DataProtocol() string
}

// Screen is an optional interface of a call or a leg whose phone has a
// text display that D-PBX can write: for example an ADSI phone on an
// analog line. The audio of the call stops for about one second while
// the text goes to the phone.
type Screen interface {
	// ShowText shows lines of text on the display of the phone. Each
	// line has at most 20 characters, and the display has at most 4
	// lines; the rest is dropped. It returns ErrNoScreen if the phone
	// cannot show text.
	//
	//   - lines: the text, one string for each line.
	ShowText(ctx context.Context, lines []string) error
}

// ErrNoScreen tells that the phone of a call cannot show text.
var ErrNoScreen = errors.New("module: the phone cannot show text")

// ErrNoLookups tells that the host has no lookup sources.
var ErrNoLookups = errors.New("no lookup sources are configured")

// Lookups reads and writes the records of the named sources of a site
// (service/lookup): SQL, HTTP with JSON and LDAP. Scripts and apps use
// only these sources, so they have no free network access.
type Lookups interface {
	// Lookup returns the record of a key in a source, or nil if the
	// source has no record.
	Lookup(ctx context.Context, source, key string) (map[string]string, error)
	// Store writes a record to a source.
	Store(ctx context.Context, source string, record map[string]string) error
}
