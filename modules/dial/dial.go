// Package dial has the apps that connect a call to other phones:
//
//   - app.dial: rings one target, or a group of targets at the same
//     time, as Dial does in Asterisk
//   - app.hunt: rings targets one step after the other, until one
//     answers (a hunt list)
//   - app.park: call parking
//   - app.retrieve: a call that replaces a leg takes its far side (a
//     held call of a shared line)
//
// A phone in a bridge of these apps can transfer the call (blind or
// attended), for example to a parking space.
//
// app.dial and app.hunt apply the settings of the users (module.Features): do not
// disturb and call forwarding. A ringing call can be picked up from
// another phone (module.Pickup).
package dial

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/lcr"
)

// The registry entries of the modules. init sets them, because each
// New refers to its own entry.
var dialInfo, huntInfo module.Info

func init() {
	dialInfo = module.Info{ID: "app.dial", New: func() module.Module { return &App{info: dialInfo} }}
	huntInfo = module.Info{ID: "app.hunt", New: func() module.Module { return &App{info: huntInfo} }}
	module.Register(dialInfo)
	module.Register(huntInfo)
}

// App is app.dial or app.hunt. The two apps share the ring and bridge
// code; only the arguments differ.
type App struct {
	info     module.Info
	sw       module.Switch
	music    module.Music           // nil if the core has no music on hold
	features module.Features        // nil if the core keeps no user settings
	pickup   module.Pickup          // nil if the core has no call pickup
	exchange module.Exchange        // nil: no attended transfer and no parking
	router   module.Router          // nil: no blind transfer of a leg
	monitor  module.Monitor         // nil: no supervisors (app.spy)
	recorder module.SessionRecorder // the SIPREC client; nil for none
	texts    module.Texter          // app.alert: sends the texts; nil if not
	events   module.EventSink       // app.alert: the event of each alert; nil if not
	surveys  module.Surveys         // app.queue: keeps the SMS survey answers; nil if not
	inboxes  module.Inboxes         // app.queue: gets the SMS survey answers; nil if not
	speaker  module.Speaker         // nil: beeps in place of the queue texts
	log      *slog.Logger
	cfg      Config
	queues   map[string]*queue // app.queue: the queues of cfg.Queues
	plan     *lcr.Plan         // app.lcr: the rates of cfg.Config
	limits   *limits           // the call limits of cfg.CallLimits
	rings    *rings            // the distinctive ring patterns of cfg.Rings
	prepaid  *prepaidState     // app.prepaid: the accounts and rates; nil for the other apps
	campons  campons           // the camp-ons that wait

	campaigns     map[string]*campaign // app.queue: the campaigns of cfg.Campaigns
	stopCampaigns func()               // stops the pacers; nil if none run
	// base is the context of the work of the app after a call: the
	// scheduled and valet pages and the camp-on calls. Close ends it.
	base     context.Context
	stopBase func()
	running  sync.WaitGroup // the pacers of the campaigns
}

// Config is the configuration of app.dial and app.hunt.
type Config struct {
	// RecordDir is the folder of the call recordings (option
	// "record"); default /var/spool/dpbx/recordings.
	RecordDir string `json:"record_dir"`
	// RecordKeys is the key sequence that starts, pauses and resumes a
	// recording during a call (option "reckeys"); default "*1".
	RecordKeys string `json:"record_keys"`
	// SIPREC sends each bridged call to the recording server of
	// channel.sip ("siprec"), as the option "siprec" does.
	SIPREC bool `json:"siprec"`
	// Queues are the call queues of app.queue, by name.
	Queues map[string]QueueConfig `json:"queues"`
	// Skills are the skills of the queue members, by target, for
	// example {"sip:201": {"spanish": 5}}. See QueueConfig.Needs.
	Skills map[string]Skills `json:"skills"`
	// Campaigns are the outbound campaigns of app.queue, by name.
	Campaigns map[string]CampaignConfig `json:"campaigns"`
	// DoNotCall is a file of numbers that the campaigns never call,
	// one on each line; empty for none.
	DoNotCall string `json:"do_not_call"`
	// Fax hands a caller that is a fax machine to a fax context, after
	// a person answered (app.dial and app.hunt).
	Fax FaxConfig `json:"fax"`
	// CallerIDs are the caller IDs that a route can send with the
	// option "cid=name", by name.
	CallerIDs map[string]CallerID `json:"caller_ids"`
	// CallLimits limit the calls to one number in a period (option
	// "limit=name"), by name.
	CallLimits map[string]CallLimit `json:"call_limits"`
	// Pages are the pages that app.page sends at a time of day.
	Pages []ScheduledPage `json:"pages"`
	// Alerts are the mass notifications of app.alert, by name.
	Alerts map[string]Alert `json:"alerts"`
	// Rings are the distinctive ring patterns (option "alert=name")
	// and the patterns of callers.
	Rings RingConfig `json:"rings"`
	// Executives are the executives whose calls ring an assistant
	// first, by local user.
	Executives map[string]ExecConfig `json:"executives"`
	// Prepaid is the accounts, rates and target of app.prepaid.
	Prepaid PrepaidConfig `json:"prepaid"`
	// Config has the trunks and rates of app.lcr: "trunks" and
	// "max_rate".
	lcr.Config
}

// ModuleInfo returns the registry entry of the module.
func (a *App) ModuleInfo() module.Info { return a.info }

// DefaultRecordDir is the folder of the call recordings when the
// configuration sets none.
const DefaultRecordDir = "/var/spool/dpbx/recordings"

// RecordDir returns the folder of the call recordings.
func (a *App) RecordDir() string { return a.cfg.RecordDir }

// Provision keeps the switch of the core and its optional
// capabilities.
func (a *App) Provision(host module.Host) error {
	sw, ok := host.(module.Switch)
	if !ok {
		return fmt.Errorf("%s: the host cannot make calls", a.info.ID)
	}
	a.sw, a.log = sw, host.Logger()
	a.base, a.stopBase = context.WithCancel(context.Background())
	if err := host.Decode(&a.cfg); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	if a.cfg.RecordDir == "" {
		a.cfg.RecordDir = DefaultRecordDir
	}
	if a.cfg.RecordKeys == "" {
		a.cfg.RecordKeys = defaultRecordKeys
	}
	if strings.Trim(a.cfg.RecordKeys, "0123456789*#") != "" {
		return fmt.Errorf("%s: record_keys %q has a character that is not a key", a.info.ID, a.cfg.RecordKeys)
	}
	if err := a.cfg.Fax.check(); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	if err := checkCallerIDs(a.cfg.CallerIDs); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	var err error
	if a.limits, err = newLimits(a.cfg.CallLimits); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	if a.rings, err = newRings(a.cfg.Rings); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	if err = checkExecutives(a.cfg.Executives, a.localUser); err != nil {
		return fmt.Errorf("%s: %w", a.info.ID, err)
	}
	a.music, _ = host.(module.Music)
	a.features, _ = host.(module.Features)
	a.pickup, _ = host.(module.Pickup)
	a.exchange, _ = host.(module.Exchange)
	a.router, _ = host.(module.Router)
	a.monitor, _ = host.(module.Monitor)
	a.recorder, _ = host.(module.SessionRecorder)
	a.speaker, _ = host.(module.Speaker)
	a.texts, _ = host.(module.Texter)
	a.events, _ = host.(module.EventSink)
	a.surveys, _ = host.(module.Surveys)
	a.inboxes, _ = host.(module.Inboxes)
	switch a.info.ID {
	case alertInfo.ID:
		return checkAlerts(a.cfg.Alerts)
	case queueInfo.ID:
		if err := a.provisionQueues(); err != nil {
			return err
		}
		return a.provisionCampaigns()
	case lcrInfo.ID:
		return a.provisionLCR()
	case prepaidInfo.ID:
		return a.provisionPrepaid()
	case pageInfo.ID:
		return a.provisionPages()
	}
	return nil
}

// options are the arguments of the apps that are not targets.
type options struct {
	ring  time.Duration // the ring time of one step
	mode  media.Mode
	cn    bool   // comfort noise on a voice bridge
	moh   bool   // music on hold on a voice bridge
	class string // the class of the music on hold; "" is the default
	vm    bool   // send a busy or unanswered call to voicemail
	vmBox string // the voicemail box; "" is the box of the user
	rec   bool   // record the bridge to a WAV file
	// siprec sends the bridge to the recording server (SIPREC).
	siprec bool
	// recKeys is the sides that start, pause and resume the recording
	// with the record keys (recKeysCaller, recKeysCalled).
	recKeys int
	// intercom asks the phones to answer at once, on the speaker
	intercom bool
	// confirm is the legs that must accept the call with a key
	// (confirmTrunk, confirmAll); confirmNone for none.
	confirm int
	// tariff is the price of the call on a trunk (app.lcr); nil if not
	// known.
	tariff *module.Tariff
	// wait is the longest wait in a queue; 0 for the wait of the queue.
	wait time.Duration
	// exit is the number after the wait in a queue; "" for the exit of
	// the queue.
	exit string
	// prio is the priority of the caller in a queue.
	prio int
	// needs are the skills that the caller in a queue needs, from the
	// option "skill="; nil for none.
	needs Skills
	// stay keeps the incoming call up when the far side hangs up
	// first: connect then returns errFarEnded, for example for the
	// post-call survey of a queue.
	stay bool
	// cid is the name of the caller ID to send (Config.CallerIDs); ""
	// for the number of the caller.
	cid string
	// limit is the name of the call limit (Config.CallLimits); "" for
	// none.
	limit string
	// campon offers a call back when the one local user is busy or does
	// not answer.
	campon bool
	// privacy hides or shows the caller ID (privacyHide, privacyShow);
	// privacyUser for the setting of the caller.
	privacy int
	// talk is the longest talk time of the bridge; 0 for no limit. The
	// caller hears a beep one minute before the end (app.prepaid).
	talk time.Duration
	// alert is the name of the distinctive ring pattern (Config.Rings);
	// "" for the pattern of the caller, or none.
	alert string
	// collect is a collect call (app.collect): the legs hear the offer
	// with the recorded name of the caller in offer (nil if the caller
	// said nothing).
	collect bool
	offer   []int16
	// tty makes a gateway between real-time text on one side and the
	// Baudot tones of a TTY on the other side (rtt.go).
	tty bool
	// nofilter rings an executive and not the assistant (a transfer
	// from the assistant).
	nofilter bool
	// cc gets the call completion offer of a failed trunk leg, if it
	// is not nil (option "campon").
	cc *module.Completion
}

// ContextVoicemail is the context that gets the calls that app.dial
// sends to voicemail. Its routes usually run app.voicemail with the
// dialled number as the box.
const ContextVoicemail = "voicemail"

// parseOptions reads the options from the arguments.
//
//   - args: "data", "nocn", "nomoh", "moh=class", "ring=seconds", "vm",
//     "vm=box", "record", "siprec", "reckeys", "reckeys=caller", "reckeys=called",
//     "intercom", "cid=name", "limit=name", "campon", "hide",
//     "show", "alert=name" and "tty".
//     Other arguments are not options and stay for the app.
//   - ring: the default ring time.
func parseOptions(args []string, ring time.Duration) (options, []string) {
	o := options{ring: ring, mode: media.ModeVoice, cn: true, moh: true}
	var rest []string
	for _, a := range args {
		switch {
		case a == "data":
			o.mode = media.ModeData
		case a == "nocn":
			o.cn = false
		case a == "nomoh":
			o.moh = false
		case a == "vm":
			o.vm = true
		case a == "record":
			o.rec = true
		case a == "siprec":
			o.siprec = true
		case a == "reckeys" || strings.HasPrefix(a, "reckeys="):
			_, v, _ := strings.Cut(a, "=")
			o.recKeys = parseRecKeys(v)
		case a == "intercom":
			o.intercom = true
		case a == "tty":
			o.tty = true
		case a == "campon":
			o.campon = true
		case a == "nofilter":
			o.nofilter = true
		case a == "hide":
			o.privacy = privacyHide
		case a == "show":
			o.privacy = privacyShow
		case a == "confirm" || strings.HasPrefix(a, "confirm="):
			_, v, _ := strings.Cut(a, "=")
			o.confirm = parseConfirm(v)
		case strings.HasPrefix(a, "vm="):
			o.vm, o.vmBox = true, strings.TrimPrefix(a, "vm=")
		case strings.HasPrefix(a, "cid="):
			o.cid = strings.TrimPrefix(a, "cid=")
		case strings.HasPrefix(a, "alert="):
			o.alert = strings.TrimPrefix(a, "alert=")
		case strings.HasPrefix(a, "limit="):
			o.limit = strings.TrimPrefix(a, "limit=")
		case strings.HasPrefix(a, "moh="):
			o.class = strings.TrimPrefix(a, "moh=")
		case strings.HasPrefix(a, "ring="):
			if s, err := strconv.Atoi(strings.TrimPrefix(a, "ring=")); err == nil && s > 0 {
				o.ring = time.Duration(s) * time.Second
			}
		default:
			rest = append(rest, a)
		}
	}
	return o, rest
}

// Run runs app.dial or app.hunt.
//
// app.dial arguments: args[0] is the target, for example "sip:201".
// Targets joined with "&", for example "sip:201&sip:202", ring at the
// same time (a ring group); the first to answer gets the call.
// args[1], if it is a number, is the ring time in seconds (default
// 60).
//
// app.hunt arguments: each argument that has a ":" is one step of
// targets, as the first argument of app.dial. The steps ring one after
// the other, each for the ring time (default 20 seconds).
//
// Options of both apps, in any position after the targets: "data" sets
// data mode on both legs; "nocn" turns off the comfort noise of a
// voice bridge; "moh=class" selects the class of the music on hold;
// "nomoh" turns off the music; "ring=seconds" sets the ring time;
// "vm" sends a busy or unanswered call to the voicemail box of the one
// phone that rang, and "vm=box" to that box (route "box" of the
// context "voicemail"). The forwards of the user come first. "record"
// records the bridge to a stereo WAV file in RecordDir. "reckeys" lets
// the users start, pause and resume the recording with RecordKeys
// during the call; "reckeys=caller" or "reckeys=called" limits it to
// one side. "intercom" asks
// the phones to answer at once, on the speaker. "cid=name" sends the
// caller ID "name" of CallerIDs in place of the number of the caller.
// "limit=name" rings a target only if the call limit "name" of
// CallLimits lets it. "campon" offers a call back when the one local
// user is busy or does not answer. "hide" sends the call with no caller
// ID, and "show" with the caller ID, in place of the setting of the
// caller. "tty" makes a gateway between the real-time text of one side
// and the Baudot tones of a TTY on the other side.
//
//   - call: the incoming call. It is answered only when a target
//     answers, with the same codec, so that no transcoding is
//     necessary.
func (a *App) Run(ctx context.Context, call module.Call, args []string) error {
	switch a.info.ID {
	case parkInfo.ID:
		return a.park(ctx, call, args)
	case retrieveInfo.ID:
		return a.retrieve(ctx, call, args)
	case queueInfo.ID:
		return a.queue(ctx, call, args)
	case pageInfo.ID:
		return a.page(ctx, call, args)
	case alertInfo.ID:
		return a.alert(ctx, call, args)
	case spyInfo.ID:
		return a.spy(ctx, call, args)
	case lcrInfo.ID:
		return a.leastCost(ctx, call, args)
	case prepaidInfo.ID:
		return a.prepaidRun(ctx, call, args)
	case collectInfo.ID:
		return a.collectRun(ctx, call, args)
	}
	steps, opts, err := a.parse(args)
	if err != nil {
		return err
	}
	if a.info.ID == huntInfo.ID {
		if steps = a.followMeTargets(ctx, steps); len(steps) == 0 {
			return call.Hangup(ctx, causeBusy)
		}
	}
	if c := call.Caller(); module.NotesFrom(ctx).NoWait() && c.Authenticated && c.User != "" {
		defer holdNoWait(c.User)()
	}
	if opts.mode == media.ModeData {
		if err := call.SetMode(opts.mode); err != nil {
			return err
		}
	}
	// One local user is a phone of a person: apply its settings.
	user, single := "", len(steps) == 1 && len(steps[0]) == 1
	if single {
		user = a.localUser(steps[0][0])
	}
	f, box := a.userFeatures(ctx, user), user
	if single && user != "" {
		// The assistant of an executive takes the call, with the
		// forwards of the assistant. Voicemail stays the box of the
		// executive.
		if t := a.filtered(steps[0][0], user, f, call.Caller(), opts); t != steps[0][0] {
			steps, user = [][]string{{t}}, a.localUser(t)
			f = a.userFeatures(ctx, user)
		}
	}
	if f.ForwardAll != "" {
		return forward(call, user, f.ForwardAll, guard.DivertUnconditional)
	}

	var cc module.Completion
	if opts.campon && single {
		opts.cc = &cc
	}
	call.Ring(ctx)
	cause := causeNoAnswer
	for _, targets := range steps {
		var peer peer
		peer, cause = a.ring(ctx, call, targets, opts)
		if ctx.Err() != nil {
			return ctx.Err() // the caller hung up
		}
		if peer != nil {
			return a.bridge(ctx, call, peer, opts)
		}
	}
	// No target answered. The user's settings can send the call on,
	// but not a call that the user refused.
	switch {
	case cause == causeRejected:
		return call.Hangup(ctx, cause)
	case cause == causeBusy && f.ForwardBusy != "":
		return forward(call, user, f.ForwardBusy, guard.DivertBusy)
	case noAnswer(cause) && f.ForwardNoAnswer != "":
		return forward(call, user, f.ForwardNoAnswer, guard.DivertNoAnswer)
	}
	if opts.campon && (cause == causeBusy || noAnswer(cause)) {
		if t := a.campTargetOf(user, cc, steps[0][0], cause, opts); t != nil && single && a.offerCampOn(ctx, call, t, cause) {
			return nil
		}
	}
	if opts.vm && (cause == causeBusy || noAnswer(cause)) {
		if opts.vmBox != "" {
			box = opts.vmBox
		}
		if box != "" {
			return &module.Goto{Context: ContextVoicemail, Exten: box}
		}
	}
	return call.Hangup(ctx, cause)
}

// parse splits the arguments into the steps of targets and the
// options.
func (a *App) parse(args []string) ([][]string, options, error) {
	var (
		steps [][]string
		opts  options
		rest  []string
	)
	if a.info.ID == huntInfo.ID {
		opts, rest = parseOptions(args, 20*time.Second)
		for _, r := range rest {
			if strings.Contains(r, ":") {
				steps = append(steps, strings.Split(r, "&"))
			}
		}
	} else {
		opts, rest = parseOptions(args, 60*time.Second)
		if len(rest) > 0 {
			steps = [][]string{strings.Split(rest[0], "&")}
		}
		// The second argument of app.dial can be the ring time.
		if len(rest) > 1 {
			if s, err := strconv.Atoi(rest[1]); err == nil && s > 0 {
				opts.ring = time.Duration(s) * time.Second
			}
		}
	}
	if len(steps) == 0 {
		return nil, opts, fmt.Errorf("%s: no target", a.info.ID)
	}
	for _, s := range steps {
		if slices.Contains(s, "") {
			return nil, opts, fmt.Errorf("%s: an empty target", a.info.ID)
		}
	}
	return steps, opts, nil
}

// Q.850 cause codes of a call that no target answered.
const (
	causeBusy     = 17 // user busy
	causeNoAnswer = 18 // no user responding: the ring time is over
)

// Q.850 cause codes of app.retrieve.
const (
	causeNoCall      = 1  // no call to retrieve: SIP 404
	causeUnavailable = 47 // no exchange in the core
)

// noAnswer tells if a cause means that the user did not answer: the
// ring time ended, the phone did not answer, or it is not registered.
func noAnswer(cause int) bool { return cause == 18 || cause == 19 || cause == 20 }
