package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/D-Modem/pbx/core"
	"github.com/D-Modem/pbx/media/asr"
	"github.com/D-Modem/pbx/media/moh"
	"github.com/D-Modem/pbx/media/prompt"
	"github.com/D-Modem/pbx/media/tts"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/modules/dial"
	espach "github.com/D-Modem/pbx/modules/espa"
	fxsch "github.com/D-Modem/pbx/modules/fxs"
	gsmch "github.com/D-Modem/pbx/modules/gsm"
	h323ch "github.com/D-Modem/pbx/modules/h323"
	isdnch "github.com/D-Modem/pbx/modules/isdn"
	isupch "github.com/D-Modem/pbx/modules/isup"
	mgcpch "github.com/D-Modem/pbx/modules/mgcp"
	"github.com/D-Modem/pbx/modules/multicast"
	r2ch "github.com/D-Modem/pbx/modules/r2"
	sccpch "github.com/D-Modem/pbx/modules/sccp"
	"github.com/D-Modem/pbx/modules/sip"
	smsch "github.com/D-Modem/pbx/modules/sms"
	unistimch "github.com/D-Modem/pbx/modules/unistim"
	"github.com/D-Modem/pbx/modules/worker"
	"github.com/D-Modem/pbx/protocol/siptrace"
	"github.com/D-Modem/pbx/protocol/ss7"
	"github.com/D-Modem/pbx/service/acme"
	"github.com/D-Modem/pbx/service/ai"
	"github.com/D-Modem/pbx/service/analytics"
	"github.com/D-Modem/pbx/service/billing"
	"github.com/D-Modem/pbx/service/brand"
	"github.com/D-Modem/pbx/service/calendar"
	"github.com/D-Modem/pbx/service/cdr"
	"github.com/D-Modem/pbx/service/clients"
	"github.com/D-Modem/pbx/service/cluster"
	"github.com/D-Modem/pbx/service/crm"
	"github.com/D-Modem/pbx/service/deskpair"
	"github.com/D-Modem/pbx/service/features"
	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/service/ldapdir"
	"github.com/D-Modem/pbx/service/lookup"
	"github.com/D-Modem/pbx/service/mailer"
	"github.com/D-Modem/pbx/service/mdns"
	"github.com/D-Modem/pbx/service/metrics"
	"github.com/D-Modem/pbx/service/modempool"
	"github.com/D-Modem/pbx/service/otp"
	"github.com/D-Modem/pbx/service/pad"
	"github.com/D-Modem/pbx/service/payments"
	"github.com/D-Modem/pbx/service/phonebook"
	"github.com/D-Modem/pbx/service/phonectl"
	"github.com/D-Modem/pbx/service/portmap"
	"github.com/D-Modem/pbx/service/prepaid"
	"github.com/D-Modem/pbx/service/provision"
	"github.com/D-Modem/pbx/service/publicip"
	"github.com/D-Modem/pbx/service/screen"
	"github.com/D-Modem/pbx/service/sites"
	"github.com/D-Modem/pbx/service/transcript"
	"github.com/D-Modem/pbx/service/voicemail"
	"github.com/D-Modem/pbx/system/addon"
	"github.com/D-Modem/pbx/system/api"
	"github.com/D-Modem/pbx/system/backup"
	"github.com/D-Modem/pbx/system/callme"
	"github.com/D-Modem/pbx/system/capture"
	"github.com/D-Modem/pbx/system/chatalert"
	"github.com/D-Modem/pbx/system/chatbridge"
	"github.com/D-Modem/pbx/system/csta"
	"github.com/D-Modem/pbx/system/helpdesk"
	"github.com/D-Modem/pbx/system/mqtt"
	"github.com/D-Modem/pbx/system/network"
	"github.com/D-Modem/pbx/system/sandbox"
	"github.com/D-Modem/pbx/system/snmp"
	"github.com/D-Modem/pbx/system/store"
	"github.com/D-Modem/pbx/system/trunkmon"
	"github.com/D-Modem/pbx/system/updates"
	"github.com/D-Modem/pbx/system/web"
	"github.com/D-Modem/pbx/system/webhook"
)

// fileConfig is the JSON configuration file of "dpbx -config". With a
// "store", the users, trunks and routes in the database are added to
// the ones in the file.
type fileConfig struct {
	// AssetTag is the label of the machine on the console status
	// screen; empty for the asset tag of the firmware.
	AssetTag string `json:"asset_tag,omitempty"`
	// Console changes the look of the status screen of the console and
	// the time after which it dims; nil for the standard screen.
	Console *consoleFile `json:"console,omitempty"`
	// SIP is the configuration of channel.sip.
	SIP json.RawMessage `json:"sip"`
	// IAX is the configuration of channel.iax; empty for no IAX2.
	IAX json.RawMessage `json:"iax"`
	// SS7 is the SS7 signalling over SIGTRAN (M3UA); nil for none.
	SS7 *ss7.Config `json:"ss7"`
	// ISUP are the ISUP circuit groups on the SS7 links; nil for none.
	ISUP *isupch.Config `json:"isup"`
	// ISDN are the ISDN lines of DAHDI cards; nil for none.
	ISDN *isdnch.Config `json:"isdn"`
	// R2 are the E1 lines with MFC-R2 signalling of DAHDI cards; nil for
	// none.
	R2 *r2ch.Config `json:"r2"`
	// FXS are the analog phones on the FXS ports of DAHDI cards; nil for
	// none.
	FXS *fxsch.Config `json:"fxs"`
	// SCCP are the Cisco SCCP (Skinny) phones; nil for none.
	SCCP *sccpch.Config `json:"sccp"`
	// UNISTIM are the Nortel and Avaya UNISTIM phones; nil for none.
	UNISTIM *unistimch.Config `json:"unistim"`
	// MGCP are the MGCP media gateways and their lines; nil for none.
	MGCP *mgcpch.Config `json:"mgcp"`
	// H323 are the H.323 endpoints; nil for none.
	H323 *h323ch.Config `json:"h323"`
	// Screen checks the calls from trunks: block lists, caller names and
	// STIR/SHAKEN; nil for none.
	Screen *screen.Config `json:"screen"`
	// Emergency is the handling of 911 and other emergency numbers;
	// nil for none.
	Emergency *core.Emergency `json:"emergency"`
	// GSM are the USB cellular modems; nil for none.
	GSM *gsmch.Config `json:"gsm"`
	// SMS are the SMS accounts at SIP trunk providers (Telnyx, Twilio);
	// nil for none.
	SMS *smsch.Config `json:"sms"`
	// Multicast are the multicast paging groups, for the targets
	// "multicast:<group>" (docs/features.md); nil for none.
	Multicast *multicast.Config `json:"multicast"`
	// ESPA are the ESPA 4.4.4 links to nurse call and paging systems
	// (docs/espa.md).
	ESPA *espach.Config `json:"espa"`
	// CSTA is the CTI server: CSTA XML over TCP for CRMs and dialers
	// (docs/cti.md).
	CSTA *csta.Config `json:"csta"`
	// Routes maps a dialled number to an app, for calls from users.
	Routes map[string]core.Target `json:"routes"`
	// Incoming maps a dialled number to an app, for calls from trunks
	// and trusted addresses. If it is empty, those calls use Routes.
	Incoming map[string]core.Target `json:"incoming"`
	// Contexts are more named sets of routes, as contexts in Asterisk.
	// Routes are added to "local" and Incoming to "incoming".
	Contexts map[string]core.Context `json:"contexts"`
	// UserContexts give some local users another context, as a line
	// class, for example "payphone" (docs/payphone.md).
	UserContexts map[string]string `json:"user_contexts"`
	// Logins are the PINs of users for app.auth, by user number.
	Logins map[string]module.Credentials `json:"logins"`
	// Store is the database of the configuration; nil for none.
	Store *storeConfig `json:"store"`
	// Web is the web GUI; nil for none. It needs Store.
	Web *web.Config `json:"web"`
	// Apps has the configuration of each app, by module ID, for
	// example "app.worker".
	Apps map[string]json.RawMessage `json:"apps"`
	// TTS is the text-to-speech program of the voice apps. nil uses
	// flite if it is in PATH, or no speech.
	TTS *tts.Config `json:"tts"`
	// ASR is the speech recognition engine of the voice apps and the
	// voicemail transcripts; nil for none. With AI, it is the fallback.
	ASR *asr.Config `json:"asr"`
	// AI are the AI servers, for example servers with a GPU. They do
	// the speech recognition and the text to speech; "tts" and "asr"
	// are the fallback when all servers are down. nil for none.
	AI *ai.Config `json:"ai"`
	// Transcripts makes a transcript and a summary of each call
	// recording on the AI servers; nil for none. It needs AI and the
	// call records in the database.
	Transcripts *transcript.Config `json:"transcripts"`
	// Analytics analyzes the transcripts: keyword rules, sentiment,
	// talk ratio and silence; nil for none. It needs Transcripts.
	Analytics *analytics.Config `json:"analytics"`
	// CRM looks up the callers in a CRM and writes the calls to it;
	// nil for none.
	CRM *crm.Config `json:"crm"`
	// Billing rates the answered calls and makes the invoices on the
	// billing page of the GUI; nil for none. It needs the call records
	// in the database.
	Billing *billing.Config `json:"billing"`
	// Payments takes online payments with Stripe or WHMCS: top-ups of
	// prepaid accounts and invoices, in the web GUI; nil for none.
	Payments *payments.Config `json:"payments"`
	// Prompts is the folder of the recorded voice prompts that
	// "dpbx -fetch-prompts" downloads. nil uses the folder "prompts" if
	// it exists, or no prompts.
	Prompts *prompt.LibraryConfig `json:"prompts"`
	// PPP is the PPP server of "dpbx -ppp"; nil for none.
	PPP *pppConfig `json:"ppp"`
	// Radius is the RADIUS server for the clients; nil for none. It
	// needs Store with the users table of the BBS.
	Radius *radiusConfig `json:"radius"`
	// PAD is the X.25 PAD for dial-up callers (docs/pad.md); nil for
	// none.
	PAD *pad.Config `json:"pad"`
	// ModemPool is the dial-out modem pool: Telnet clients get a modem
	// with AT commands (docs/modem-pool.md); nil for none.
	ModemPool *modempool.Config `json:"modem_pool"`
	// MOH are the classes of music on hold, by name; "default" plays
	// when a route gives no class.
	MOH map[string]moh.ClassConfig `json:"moh"`
	// Voicemail are the voicemail boxes; nil for no voicemail.
	Voicemail *voicemail.Config `json:"voicemail"`
	// Networks are the named networks (usually VLANs) that the servers
	// bind to: management, voice and internet. nil for none.
	Networks network.Set `json:"networks"`
	// Sites are the branch offices and the bandwidth of their WAN links
	// (docs/sites.md); nil for none.
	Sites map[string]sites.Config `json:"sites"`
	// Provision is the device provisioning server; nil for none. It
	// needs Store.
	Provision *provision.Config `json:"provision"`
	// CDR are the call records; nil for none.
	CDR *cdr.Config `json:"cdr"`
	// API is the control API; nil for none.
	API *api.Config `json:"api"`
	// CallMe is the public "call me" web form; nil for none.
	CallMe *callme.Config `json:"callme"`
	// Webhooks get the call events by HTTP POST (docs/api.md#webhooks).
	Webhooks []webhook.Config `json:"webhooks"`
	// ChatAlerts post alerts about calls to Slack, Teams, Discord and
	// other chat rooms (docs/chat-alerts.md).
	ChatAlerts []chatalert.Config `json:"chat_alerts"`
	// ChatBridge links the chat rooms, the text messages and the
	// presence to Matrix and XMPP (docs/chat-bridge.md); nil for none.
	ChatBridge *chatbridge.Config `json:"chat_bridge"`
	// DeskPairs log users in at hot desk phones when they log in at the
	// computer of the desk (docs/features.md#desk-pairs); nil for none.
	// They need the web GUI.
	DeskPairs *deskpair.Config `json:"desk_pairs"`
	// PhoneControl answers, holds and ends the calls of the desk phones
	// from the CRM and the web GUI, and shows texts on them
	// (docs/phone-control.md); nil for none.
	PhoneControl *phonectl.Config `json:"phone_control"`
	// Lookups are the named SQL, HTTP and LDAP sources of the site for
	// caller names, routing and scripts (docs/lookups.md); nil for none.
	Lookups *lookup.Config `json:"lookups"`
	// Branding is the look of the web pages and the texts of the emails
	// of each site (docs/branding.md); nil for the standard look.
	Branding *brand.Config `json:"branding"`
	// Helpdesk opens tickets for missed calls and voicemail in
	// Zendesk, Freshdesk, ServiceNow or Jira (docs/helpdesk.md).
	Helpdesk []helpdesk.Config `json:"helpdesk"`
	// MQTT connects D-PBX to an MQTT broker, for Home Assistant and
	// other automation (docs/mqtt.md); nil for none.
	MQTT *mqtt.Config `json:"mqtt"`
	// Phonebook is the company phonebook: dial by name, the names of
	// callers, and the phonebook files of the phones; nil for none.
	Phonebook *phonebook.Config `json:"phonebook"`
	// Metrics serves the call counts and the state of the switch for
	// Prometheus at /metrics.
	Metrics *metrics.Config `json:"metrics"`
	// Backup sets the files of a backup (-backup) and the automatic
	// backups.
	Backup *backup.Config `json:"backup"`
	// Cluster joins this server to other D-PBX servers, for failover.
	Cluster *cluster.Config `json:"cluster"`
	// Sandbox sets the limits of the helper programs. nil: on, with
	// the default limits.
	Sandbox *sandbox.Config `json:"sandbox"`
	// Updates looks for system updates. nil: the defaults, with the
	// package manager of the system.
	Updates *updates.Config `json:"updates"`
	// LDAP reads the users from a directory server ([ldapdir]); nil for
	// none.
	LDAP *ldapdir.Config `json:"ldap"`
	// PublicIP finds the public address of D-PBX behind NAT. nil: the
	// default STUN servers, if a setting needs the address.
	PublicIP *publicip.Config `json:"public_ip"`
	// DNS are the DNS providers and the dynamic DNS names; nil for none.
	DNS *dnsConfig `json:"dns"`
	// PortForward asks the router to forward ports to D-PBX (PCP,
	// NAT-PMP or UPnP); nil for none.
	PortForward *portmap.Config `json:"port_forward"`
	// ACME gets the TLS certificate of D-PBX from Let's Encrypt or
	// another ACME authority; nil for none.
	ACME *acme.Config `json:"acme"`
	// Calendars are the calendars for presence and schedules; nil for
	// none.
	Calendars *calendar.Config `json:"calendars"`
	// MDNS announces D-PBX on the LAN with multicast DNS; nil for
	// none.
	MDNS *mdns.Config `json:"mdns"`
	// Alarms sets the health checks and sends the alarms by email
	// (docs/alarms.md). nil: the checks run with the defaults.
	Alarms *alarmsConfig `json:"alarms,omitempty"`
	// SIPTrace keeps the SIP messages of the last calls for the call
	// ladder, and runs the packet captures (docs/sip-trace.md). nil:
	// the defaults.
	SIPTrace *traceConfig `json:"sip_trace,omitempty"`
	// SNMP serves the status and the alarms to a network monitor and
	// sends alarm traps (docs/snmp.md); nil for none.
	SNMP *snmp.Config `json:"snmp,omitempty"`
	// TrunkTests tests the trunks on a schedule with OPTIONS and test
	// calls (docs/alarms.md); nil for none.
	TrunkTests *trunkmon.Config `json:"trunk_tests,omitempty"`

	// storeContacts are the extensions of the store with a name (set
	// by loadStore); book is the phonebook (set by prepare).
	storeContacts []module.Contact
	// updater looks for system updates; nil for none.
	updater *updates.Checker
	// diag are the alarms and the health checks (set by serve).
	diag *diagnostics
	// analytics reads the call analytics for the control API (set by
	// startTranscripts); nil for none.
	analytics func(ctx context.Context, from, to time.Time) (analytics.Summary, error)
	// brand is the look of Branding; nil for the standard look. Validate
	// makes it.
	brand *brand.Brand
	// phones controls the desk phones; nil without "phone_control".
	phones *phonectl.Controller
	// trunkTests runs the trunk tests (set by serve); nil for none.
	trunkTests *trunkmon.Monitor
	// trace and captures are the SIP trace and the packet captures
	// (set by serve); nil when the trace is off.
	trace    *siptrace.Recorder
	captures *capture.Manager
	book     *phonebook.Book
	path     string // the file of the configuration (set by readConfig), for the backups
}

// jsonDecoder returns a decode function for a module's JSON
// configuration. Unknown fields are an error, so that a typing error in
// the file does not go unseen.
func jsonDecoder(raw json.RawMessage) func(v any) error {
	return func(v any) error {
		if len(raw) == 0 {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		return dec.Decode(v)
	}
}

// readConfig reads and decodes a configuration file.
//
//   - path: the file path.
func readConfig(path string) (*fileConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := fileConfig{path: path}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &cfg, nil
}

// trunkTester is a channel that can test the servers of a trunk.
type trunkTester interface {
	TestTrunk(ctx context.Context, name string) ([]sip.TrunkProbe, error)
}

// reconfigurer is a channel that can change its users and trunks while
// it runs (channel.sip).
type reconfigurer interface {
	Reconfigure(users map[string]string, trunks map[string]sip.TrunkConfig) error
}

// prepare adds the configuration of the store, if the file has one,
// and checks the logins.
//
//   - cfg: the configuration from the file. prepare changes it.
//   - log: the root logger.
func prepare(ctx context.Context, cfg *fileConfig, log *slog.Logger) error {
	if err := cfg.Networks.Validate(); err != nil {
		return err
	}
	if err := cfg.checkDNS(log); err != nil {
		return err
	}
	if _, err := cfg.openCalendars(log); err != nil {
		return err
	}
	for _, c := range cfg.ChatAlerts {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	for _, c := range cfg.Helpdesk {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	if cfg.ChatBridge != nil {
		if err := cfg.ChatBridge.Validate(); err != nil {
			return err
		}
	}
	if cfg.Lookups != nil {
		if err := cfg.Lookups.Validate(); err != nil {
			return err
		}
	}
	if cfg.Branding != nil {
		if err := cfg.Branding.Validate(); err != nil {
			return err
		}
		cfg.brand = brand.New(*cfg.Branding)
	}
	if cfg.DeskPairs != nil {
		if cfg.Web == nil {
			return errors.New("desk_pairs: the desk pairs need the web GUI (\"web\")")
		}
		if err := cfg.DeskPairs.Validate(); err != nil {
			return err
		}
	}
	if cfg.PhoneControl != nil {
		if err := cfg.PhoneControl.Validate(); err != nil {
			return err
		}
	}
	if cfg.MQTT != nil {
		if err := cfg.MQTT.Validate(); err != nil { // it fills the defaults too
			return err
		}
	}
	if _, _, err := cfg.Console.setting(); err != nil {
		return err
	}
	if err := cfg.Alarms.validate(); err != nil {
		return err
	}
	if err := cfg.SIPTrace.validate(); err != nil {
		return err
	}
	if cfg.SNMP != nil {
		if err := cfg.SNMP.Validate(); err != nil {
			return err
		}
	}
	if cfg.TrunkTests != nil {
		if err := cfg.TrunkTests.Validate(); err != nil {
			return err
		}
	}
	if cfg.Screen != nil { // check it before a reload changes anything
		if _, err := screen.New(*cfg.Screen, log); err != nil {
			return err
		}
	}
	if cfg.Emergency != nil {
		if err := cfg.Emergency.Validate(); err != nil {
			return err
		}
	}
	if cfg.Store != nil {
		n, err := loadStore(ctx, cfg)
		if err != nil {
			return err
		}
		log.Info("dpbx: configuration from the store", "database", cfg.Store.Database, "entries", n)
	}
	if cfg.LDAP != nil {
		if err := loadLDAP(ctx, cfg, log); err != nil {
			return err
		}
	}
	if err := buildPhonebook(cfg); err != nil {
		return err
	}
	return checkLogins(cfg.Logins)
}

// buildPhonebook makes the phonebook of cfg: the contacts of the file,
// the extensions of the store with a name unless NoUsers, and the
// contacts of the sources. For a number in more than one of these, the
// first in this order wins.
func buildPhonebook(cfg *fileConfig) error {
	pc := cfg.Phonebook
	if pc == nil {
		return nil
	}
	if _, err := pc.Validate(); err != nil {
		return err
	}
	var users []module.Contact
	if !pc.NoUsers {
		users = cfg.storeContacts
	}
	b, err := phonebook.New(phonebook.Merge(pc.Contacts, users, liveBook.sourceContacts()))
	if err != nil {
		return err
	}
	cfg.book = b
	return nil
}

// setPhonebook gives the phonebook of cfg to the switch (dial by
// name and the HTTP server of the phonebook files) and to the dialplan
// (caller names). With no phonebook, each gets none.
func setPhonebook(dp *core.Dialplan, sw *core.Switch, cfg *fileConfig) {
	liveBook.mu.Lock()
	liveBook.cfg, liveBook.dp, liveBook.sw = cfg, dp, sw
	liveBook.mu.Unlock()
	if cfg.book == nil {
		sw.SetPhonebook(nil)
		dp.SetPhonebook(nil)
		return
	}
	sw.SetPhonebook(cfg.book)
	dp.SetPhonebook(cfg.book)
}

// liveBook keeps the contacts of the phonebook sources (CardDAV, Google)
// and the parts that use the phonebook, so that a new read of the
// sources makes a new phonebook with the current configuration.
var liveBook phonebookLive

// phonebookLive is the type of liveBook.
type phonebookLive struct {
	mu      sync.Mutex
	sources []module.Contact // the contacts of the last read of the sources
	cfg     *fileConfig      // the configuration that runs now
	dp      *core.Dialplan
	sw      *core.Switch
}

// sourceContacts returns the contacts of the last read of the sources.
func (l *phonebookLive) sourceContacts() []module.Contact {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sources
}

// startPhonebookSources reads the phonebook sources at an interval
// until ctx ends. After each read, it makes the phonebook again. A
// change of the sources needs a restart.
func startPhonebookSources(ctx context.Context, cfg *fileConfig, log *slog.Logger) {
	pc := cfg.Phonebook
	if pc == nil || len(pc.Sources) == 0 {
		return
	}
	s := phonebook.NewSyncer(pc, func(contacts []module.Contact) {
		liveBook.mu.Lock()
		liveBook.sources = contacts
		cur, dp, sw := liveBook.cfg, liveBook.dp, liveBook.sw
		liveBook.mu.Unlock()
		if cur == nil || cur.Phonebook == nil {
			return // the first apply makes the phonebook with the contacts
		}
		if err := buildPhonebook(cur); err != nil {
			log.Warn("phonebook: the contacts of the sources are not used", "err", err)
			return
		}
		sw.SetPhonebook(cur.book)
		dp.SetPhonebook(cur.book)
	}, log)
	go s.Run(ctx)
}

// checkLogins makes sure that each PIN has only digits and each
// time-based secret is base32, so that a bad entry is found at the
// start and not when a caller logs in.
func checkLogins(logins map[string]module.Credentials) error {
	for user, c := range logins {
		if strings.Trim(c.PIN, "0123456789") != "" {
			return fmt.Errorf("logins: the PIN of %s has a character that is not a digit", user)
		}
		if c.TOTP != "" {
			if _, err := otp.ParseSecret(c.TOTP); err != nil {
				return fmt.Errorf("logins: %s: %w", user, err)
			}
		}
	}
	return nil
}

// dialplanContexts returns all contexts of cfg: Contexts, with Routes
// added to core.ContextLocal and Incoming to core.ContextIncoming. A
// route in Routes or Incoming replaces a route of the same key in
// Contexts.
func dialplanContexts(cfg *fileConfig) map[string]core.Context {
	cs := make(map[string]core.Context, len(cfg.Contexts)+2)
	maps.Copy(cs, cfg.Contexts)
	add := func(name string, routes map[string]core.Target) {
		if len(routes) == 0 {
			return
		}
		c := cs[name]
		merged := maps.Clone(c.Routes)
		if merged == nil {
			merged = make(map[string]core.Target, len(routes))
		}
		maps.Copy(merged, routes)
		c.Routes = merged
		cs[name] = c
	}
	add(core.ContextLocal, cfg.Routes)
	add(core.ContextIncoming, cfg.Incoming)
	return cs
}

// directory is the module.Directory of dpbx: the logins of the file
// and the PINs of the extensions in the store.
type directory map[string]module.Credentials

// Credentials returns the credentials of a user number.
func (d directory) Credentials(user string) (module.Credentials, bool) {
	c, ok := d[user]
	return c, ok
}

// speaker returns the speech engine of the configuration: the AI
// servers of pool with the program as the fallback, or the program of
// cfg, or flite if cfg is nil and flite is in PATH. It returns nil for
// no engine; then the voice apps beep in place of speech.
func speaker(cfg *tts.Config, pool *ai.Pool, log *slog.Logger) module.Speaker {
	if pool != nil {
		if cfg == nil {
			cfg = &tts.Config{}
		}
		return tts.NewRemote(pool, *cfg)
	}
	if cfg == nil {
		if _, err := exec.LookPath(tts.DefaultCommand[0]); err != nil {
			log.Info("dpbx: no text-to-speech; install flite or set \"tts\"")
			return nil
		}
		cfg = &tts.Config{}
	}
	return tts.New(*cfg)
}

// serve loads channel.sip and the dialplan and receives calls until ctx
// ends.
//
//   - cfg: the configuration from the file.
//   - log: the root logger.
//   - reload: each value reads the configuration again with reread and
//     applies the users, trunks and routes. nil for no reload.
//   - reread: reads the configuration file again.
func serve(ctx context.Context, cfg *fileConfig, log *slog.Logger, reload <-chan struct{}, reread func() (*fileConfig, error)) (err error) {
	if err := prepare(ctx, cfg, log); err != nil {
		return err
	}
	// The helper programs run in the sandbox, with its limits.
	var sb sandbox.Config
	if cfg.Sandbox != nil {
		sb = *cfg.Sandbox
	}
	sandbox.Setup(sb, log)
	sw := core.NewSwitch(log)
	sw.SetNetworks(cfg.Networks) // the SIP sockets bind to these
	nsvc, waitNet, err := startNet(ctx, cfg, sw, log)
	defer waitNet()
	if err != nil {
		return err
	}
	cals, err := startCalendars(ctx, cfg, sw, log)
	if err != nil {
		return err
	}
	// The web GUI and the provisioning server serve HTTPS with the ACME
	// certificate if they have "acme": true.
	if cfg.Web != nil {
		cfg.Web.GetCertificate = nsvc.getCertificate()
	}
	if cfg.Provision != nil {
		cfg.Provision.GetCertificate = nsvc.getCertificate()
	}
	var siteSet *sites.Set // nil for no sites
	if len(cfg.Sites) > 0 {
		if siteSet, err = sites.New(cfg.Sites); err != nil {
			return err
		}
		sw.SetSites(siteSet) // the bandwidth of the branch offices
	}
	sw.SetDirectory(directory(cfg.Logins))
	// The AI servers, for example servers with a GPU.
	var pool *ai.Pool
	if cfg.AI != nil {
		if pool, err = ai.New(*cfg.AI, log); err != nil {
			return err
		}
		if pool.Config().LLMModel != "" {
			sw.SetAssistant(pool) // for app.receptionist
		}
		if !cfg.AI.NoPull {
			pool.Pull(ctx) // the servers download the models in the background
		}
	}
	if sp := speaker(cfg.TTS, pool, log); sp != nil {
		sw.SetSpeaker(sp)
	}
	if p := prompts(cfg.Prompts, log); p != nil {
		sw.SetPrompts(p)
	}
	var recognizer module.Recognizer // also for the voicemail transcripts
	if cfg.ASR != nil || pool != nil {
		var e *asr.Engine
		if pool != nil {
			e, err = asr.NewRemote(pool, cfg.ASR)
		} else {
			e, err = asr.New(*cfg.ASR)
		}
		if err != nil {
			return err
		}
		recognizer = e
		sw.SetRecognizer(e)
	}
	if len(cfg.MOH) > 0 {
		music, err := moh.New(cfg.MOH, log)
		if err != nil {
			return err
		}
		sw.SetMusic(moh.Music{S: music})
	}
	// The settings of the users: do not disturb and call forwarding.
	userFeatures, closeFeatures, err := openFeatures(ctx, cfg.Store, log)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeFeatures()) }()
	// A change of DND or a forward shows on the keys of the phones.
	watchedFeatures := &features.Watched{Features: userFeatures}
	userFeatures = watchedFeatures
	sw.SetFeatures(userFeatures)
	var (
		vm    module.Voicemail // for the control API
		spool *voicemail.Spool // for the GUI
	)
	if cfg.Voicemail != nil {
		// The voicemail boxes. A change of the counts lights the lamps.
		if spool, err = voicemail.New(*cfg.Voicemail, log, sw.MessageWaiting); err != nil {
			return err
		}
		spool.SetRecognizer(recognizer)
		sw.SetVoicemail(spool)
		vm = spool
	}
	var dir *clients.Directory
	if cfg.Store != nil {
		// The apps find the client of a caller ID (module.Clients).
		var st *store.Store
		switch dir, st, err = openClients(ctx, cfg.Store); {
		case err == nil:
			sw.SetClients(dir)
			defer st.Close()
		case errors.Is(err, clients.ErrNoTable):
			log.Info("dpbx: no clients: the database has no users table of the BBS")
		default:
			return err
		}
	}
	if cfg.Radius != nil {
		if dir == nil {
			return errors.New(`radius: the "radius" object needs a "store" with the users table of the BBS`)
		}
		var pppLimits *clients.Limits
		if cfg.PPP != nil {
			pppLimits = cfg.PPP.Limits
		}
		rctx, rcancel := context.WithCancel(ctx)
		stop, err := startRADIUS(rctx, cfg.Radius, dir, pppLimits, log)
		if err != nil {
			rcancel()
			return err
		}
		defer func() { rcancel(); err = errors.Join(err, stop()) }()
	}
	if cfg.PAD != nil {
		stop, err := startPAD(ctx, *cfg.PAD, log)
		if err != nil {
			return err
		}
		defer stop()
	}
	if cfg.ModemPool != nil {
		stop, err := startModemPool(ctx, *cfg.ModemPool, sw, log)
		if err != nil {
			return err
		}
		defer stop()
	}
	// The call records. The writer closes last, after the calls.
	records, err := openCDR(ctx, cfg, log)
	if err != nil {
		return err
	}
	if records != nil {
		defer func() { err = errors.Join(err, records.Close()) }()
		sw.SetSurveys(records) // the late answers of the post-call surveys
	}
	trace, caps, err := startTrace(cfg)
	if err != nil {
		log.Warn("dpbx: no SIP trace", "err", err)
	}
	m, err := module.Load("channel.sip", sw.Host("channel.sip", jsonDecoder(cfg.SIP)))
	if err != nil {
		return err
	}
	if s, ok := m.(*sip.Channel); ok && caps != nil {
		s.SetMediaTap(caps.RTP)
	}
	if s, ok := m.(*sip.Channel); ok {
		watchedFeatures.Watch(s.FeaturesChanged)
	}
	cfg.trace, cfg.captures = trace, caps
	defer func() { err = errors.Join(err, module.Close(m)) }()
	ch, ok := m.(module.Channel)
	recv, ok2 := m.(module.Receiver)
	rc, ok3 := m.(reconfigurer)
	if !ok || !ok2 || !ok3 {
		return errors.New("channel.sip is not a receiving channel")
	}
	sw.AddChannel(ch)
	if err := startChatBridge(ctx, cfg, m, sw, log); err != nil {
		return err
	}
	node, err := startCluster(ctx, cfg, m, siteSet, log)
	if err != nil {
		return err
	}
	iaxRecv, err := loadIAX(cfg, sw)
	if err != nil {
		return err
	}
	if iaxRecv != nil {
		defer func() { err = errors.Join(err, module.Close(iaxRecv.(module.Module))) }()
	}
	receivers := []module.Receiver{recv}
	if iaxRecv != nil {
		receivers = append(receivers, iaxRecv)
	}
	if cfg.ISDN != nil {
		ch, err := isdnch.New(*cfg.ISDN, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.R2 != nil {
		ch, err := r2ch.New(*cfg.R2, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.FXS != nil {
		ch, err := fxsch.New(*cfg.FXS, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.SCCP != nil {
		ch, err := sccpch.New(*cfg.SCCP, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.UNISTIM != nil {
		ch, err := unistimch.New(*cfg.UNISTIM, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.MGCP != nil {
		ch, err := mgcpch.New(*cfg.MGCP, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.H323 != nil {
		ch, err := h323ch.New(*cfg.H323, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.GSM != nil {
		ch, err := gsmch.New(*cfg.GSM, sw, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.Multicast != nil {
		ch, err := multicast.New(*cfg.Multicast)
		if err != nil {
			return err
		}
		sw.AddChannel(ch) // it only sends: no receiver
	}
	if cfg.ESPA != nil {
		ch, err := espach.New(*cfg.ESPA, sw, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.SMS != nil {
		ch, err := smsch.New(*cfg.SMS, sw, log)
		if err != nil {
			return err
		}
		sw.AddChannel(ch)
		receivers = append(receivers, ch)
	}
	if cfg.ISUP != nil && cfg.SS7 == nil {
		return errors.New("dpbx: the isup object needs an ss7 object")
	}
	if cfg.SS7 != nil {
		// The SS7 links, and the ISUP trunks on them.
		sig, err := ss7.Start(*cfg.SS7, log)
		if err != nil {
			return err
		}
		defer sig.Close()
		if cfg.ISUP != nil {
			ch, err := isupch.New(*cfg.ISUP, sig, log)
			if err != nil {
				return err
			}
			sw.AddChannel(ch)
			receivers = append(receivers, ch)
		}
	}

	dp, err := core.NewDialplanContexts(dialplanContexts(cfg), func(id string) module.Host { return sw.Host(id, jsonDecoder(cfg.Apps[id])) })
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dp.Close()) }()
	sw.SetRouter(dp) // a blind transfer of a leg routes it again
	if err := dp.SetUserContexts(cfg.UserContexts); err != nil {
		return err
	}
	if spool != nil {
		// The notify calls of the boxes. They stop before the dialplan.
		spool.SetOriginator(func(target, dest string, c guard.Caller, ring time.Duration) (string, <-chan error, error) {
			return sw.Originate(dp, target, dest, c, ring)
		})
		defer func() { err = errors.Join(err, spool.Close()) }()
	}
	if err := setScreen(dp, cfg.Screen, log); err != nil {
		return err
	}
	if err := setEmergency(dp, sw, cfg.Emergency, log); err != nil {
		return err
	}
	setPhonebook(dp, sw, cfg)
	startPhonebookSources(ctx, cfg, log)
	dp.SetHotDesks(sw) // a call from a shared phone is a call from its user
	if pc := cfg.Phonebook; pc != nil && pc.Listen != "" {
		// A reload changes the contacts; a new address needs a restart.
		book := func() *phonebook.Book { b, _ := sw.Phonebook().(*phonebook.Book); return b }
		go func() {
			if err := phonebook.Serve(ctx, pc, book, log); err != nil {
				log.Error("dpbx: phonebook server", "err", err)
			}
		}()
	}
	// The call records go to the CDR writer and to the event stream of
	// the control API.
	// The collector counts every call for the wallboard and /metrics.
	collector := newCollector(sw, dp, m, node, siteSet)
	recorders := []module.CallRecorder{collector}
	// The alarms and the health checks; they start after the hub.
	var leaf func() *x509.Certificate
	if nsvc.acme != nil {
		leaf = nsvc.acme.Leaf
	}
	if cfg.diag, err = newDiagnostics(cfg, m, node, leaf, liveApps{dp}.serviceLevels, collector, log); err != nil {
		return err
	}
	cfg.phones = newPhoneControl(cfg.PhoneControl, m)
	if err := startCSTA(ctx, cfg.CSTA, sw, dp, m, cfg.phones, log); err != nil {
		return err
	}
	if err := startMetrics(ctx, cfg, collector, log); err != nil {
		return err
	}
	startBackups(ctx, cfg, log)
	if records != nil {
		recorders = append(recorders, records)
	}
	var hub *api.Hub
	if cfg.API != nil || len(cfg.Webhooks) > 0 || len(cfg.ChatAlerts) > 0 || len(cfg.Helpdesk) > 0 || cfg.MQTT != nil ||
		(cfg.Lookups != nil && cfg.Lookups.Events != nil) {
		hub = api.NewHub()
		recorders = append(recorders, hub)
		dp.SetObserver(hub)
		sw.SetEvents(hub)
	}
	cfg.diag.start(ctx, cfg, hub, log)
	if err := startSNMP(ctx, cfg, cfg.diag.board, log); err != nil {
		return err
	}
	cfg.trunkTests = startTrunkTests(ctx, cfg, m, sw, cfg.diag.board)
	if len(cfg.Webhooks) > 0 {
		for _, w := range cfg.Webhooks {
			if err := w.Validate(); err != nil {
				return err
			}
		}
		hookCtx, hookCancel := context.WithCancel(ctx)
		_, wait := webhook.Start(hookCtx, hub, cfg.Webhooks, log)
		defer func() { hookCancel(); wait() }()
	}
	if len(cfg.ChatAlerts) > 0 {
		for _, c := range cfg.ChatAlerts {
			if err := c.Validate(); err != nil {
				return err
			}
		}
		alertCtx, alertCancel := context.WithCancel(ctx)
		wait := chatalert.Start(alertCtx, hub, cfg.ChatAlerts, log)
		defer func() { alertCancel(); wait() }()
	}
	if len(cfg.Helpdesk) > 0 {
		deskCtx, deskCancel := context.WithCancel(ctx)
		wait := helpdesk.Start(deskCtx, hub, cfg.Helpdesk, log)
		defer func() { deskCancel(); wait() }()
	}
	var notes noteSink // the CRM, for the call notes; nil for none
	var crmc *crm.CRM
	// The caller names of trunk calls: the lookup sources of the site
	// first, then the CRM.
	var names callerChain
	// The email templates of the brand apply to all the emails.
	if cfg.brand != nil {
		mailer.SetTemplates(cfg.brand)
	}
	lookups, err := startLookups(ctx, cfg, sw, hub, log)
	if err != nil {
		return err
	}
	if lookups != nil {
		defer lookups.Close()
		if cfg.Lookups.Caller != nil {
			names = append(names, lookups)
		}
	}
	if cfg.CRM != nil {
		// The CRM gives the caller names and gets the call records.
		c, err := crm.New(*cfg.CRM, log)
		if err != nil {
			return err
		}
		defer c.Close()
		crmc = c
		recorders = append(recorders, c)
		names = append(names, c)
		if cfg.CRM.Notes != nil {
			notes = c
		}
	}
	if len(names) > 0 {
		dp.SetCallerLookup(names)
	}
	// app.hotel gives the rooms their class of service and gets the
	// calls of the guests for their charges.
	hotels := hotelLink{dp}
	dp.SetRestrictor(hotels)
	recorders = append(recorders, hotels)
	dp.SetRecorder(module.Recorders(recorders...))
	if err := startTranscripts(ctx, cfg, dp, pool, hub, notes, log); err != nil {
		return err
	}

	if reread == nil {
		reread = func() (*fileConfig, error) { return nil, errors.New("this server cannot reload") }
	}
	var applyMu sync.Mutex // one reload at a time: SIGHUP and the GUI
	doApply := func(ctx context.Context) error {
		applyMu.Lock()
		defer applyMu.Unlock()
		return apply(ctx, rc, dp, sw, reread, log)
	}
	if cfg.LDAP != nil {
		// Read the directory again on a timer, so that new and removed
		// users take effect with no reload by hand.
		if d, err := ldapdir.New(*cfg.LDAP); err == nil {
			go func() {
				t := time.NewTicker(d.RefreshEvery())
				defer t.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-t.C:
						if err := doApply(ctx); err != nil {
							log.Error("dpbx: the directory refresh failed; the old configuration stays", "err", err)
						}
					}
				}
			}()
		}
	}
	if reload != nil {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-reload:
					if err := doApply(ctx); err != nil {
						log.Error("dpbx: reload failed; the old configuration stays", "err", err)
					}
				}
			}
		}()
	}
	// The provisioning server starts first: the GUI shows its devices.
	var prov *provision.Service
	if cfg.Provision != nil {
		var stop func() error
		if prov, stop, err = startProvision(ctx, cfg, log); err != nil {
			return err
		}
		defer func() { err = errors.Join(err, stop()) }()
		// The "sip-notify" resync sends NOTIFY through the SIP channel.
		if ch, ok := m.(*sip.Channel); ok {
			prov.SetNotifier(ch.Notify)
		}
	}

	if err := followCalendars(ctx, cfg, cals, m); err != nil {
		return err
	}

	if cfg.updater = newUpdater(cfg, log); cfg.updater != nil {
		go cfg.updater.Run(ctx)
	}

	if cfg.Web != nil {
		guiCtx, guiCancel := context.WithCancel(ctx)
		parts := guiParts{ch: m, dp: dp, prov: prov, collector: collector, spool: spool, features: userFeatures, sw: sw, crm: crmc}
		stop, err := startGUI(guiCtx, cfg, parts, doApply, log)
		if err != nil {
			guiCancel()
			return err
		}
		// Stop the GUI also when Receive fails before ctx ends.
		defer func() { guiCancel(); err = errors.Join(err, stop()) }()
	}

	if cfg.API != nil {
		apiCtx, apiCancel := context.WithCancel(ctx)
		stop, err := startAPI(apiCtx, cfg, sw, dp, m, node, vm, hub, doApply, pool, log)
		if err != nil {
			apiCancel()
			return err
		}
		defer func() { apiCancel(); err = errors.Join(err, stop()) }()
	}

	if cfg.MQTT != nil {
		mqttCtx, mqttCancel := context.WithCancel(ctx)
		wait, err := mqtt.Start(mqttCtx, *cfg.MQTT, apiDeps(sw, dp, m, node, vm, hub, doApply, pool, log), hub, log)
		if err != nil {
			mqttCancel()
			return err
		}
		defer func() { mqttCancel(); wait() }()
	}

	if cfg.CallMe != nil {
		cmCtx, cmCancel := context.WithCancel(ctx)
		stop, err := startCallMe(cmCtx, cfg, sw, dp, log)
		if err != nil {
			cmCancel()
			return err
		}
		defer func() { cmCancel(); err = errors.Join(err, stop()) }()
	}

	log.Info("dpbx: ready", "routes", len(cfg.Routes), "incoming", len(cfg.Incoming), "contexts", len(cfg.Contexts))
	if len(receivers) == 1 {
		return recv.Receive(ctx, dp)
	}
	// The channels receive calls until ctx ends or one fails.
	rctx, rcancel := context.WithCancel(ctx)
	defer rcancel()
	errs := make(chan error, len(receivers))
	for _, r := range receivers {
		go func() { errs <- r.Receive(rctx, dp); rcancel() }()
	}
	var all []error
	for range receivers {
		all = append(all, <-errs)
	}
	return errors.Join(all...)
}

// loadIAX loads channel.iax when the configuration has an "iax"
// object, and adds it to the switch. It returns nil when there is no
// "iax" object.
//
//   - cfg: the configuration.
//   - sw: the switch.
func loadIAX(cfg *fileConfig, sw *core.Switch) (module.Receiver, error) {
	if len(cfg.IAX) == 0 {
		return nil, nil
	}
	m, err := module.Load("channel.iax", sw.Host("channel.iax", jsonDecoder(cfg.IAX)))
	if err != nil {
		return nil, err
	}
	ch, ok := m.(module.Channel)
	recv, ok2 := m.(module.Receiver)
	if !ok || !ok2 {
		module.Close(m)
		return nil, errors.New("channel.iax is not a receiving channel")
	}
	sw.AddChannel(ch)
	return recv, nil
}

// apply reads the configuration again and applies the users, trunks
// and routes. A change to the other settings needs a restart.
//
//   - rc: the SIP channel.
//   - dp: the dialplan.
//   - sw: the switch; it gets the new logins.
//   - reread: reads the configuration file again.
func apply(ctx context.Context, rc reconfigurer, dp *core.Dialplan, sw *core.Switch, reread func() (*fileConfig, error), log *slog.Logger) error {
	cfg, err := reread()
	if err != nil {
		return err
	}
	if err := prepare(ctx, cfg, log); err != nil {
		return err
	}
	var sc sip.Config
	if err := jsonDecoder(cfg.SIP)(&sc); err != nil {
		return fmt.Errorf("sip: %w", err)
	}
	if err := rc.Reconfigure(sc.Users, sc.Trunks); err != nil {
		return err
	}
	if err := dp.SetContexts(dialplanContexts(cfg)); err != nil {
		return err
	}
	if err := dp.SetUserContexts(cfg.UserContexts); err != nil {
		return err
	}
	sw.SetDirectory(directory(cfg.Logins))
	if err := setScreen(dp, cfg.Screen, log); err != nil {
		return err
	}
	if err := setEmergency(dp, sw, cfg.Emergency, log); err != nil {
		return err
	}
	setPhonebook(dp, sw, cfg)
	log.Info("dpbx: reloaded", "users", len(sc.Users), "trunks", len(sc.Trunks), "routes", len(cfg.Routes), "incoming", len(cfg.Incoming), "contexts", len(cfg.Contexts))
	return nil
}

// setScreen applies the "screen" object: nil turns the screen off. A
// reload keeps the screen, and so its cache of caller names.
func setScreen(dp *core.Dialplan, cfg *screen.Config, log *slog.Logger) error {
	if cfg == nil {
		dp.SetScreener(nil)
		return nil
	}
	if s, ok := dp.Screener().(*screen.Screen); ok {
		return s.SetConfig(*cfg)
	}
	s, err := screen.New(*cfg, log)
	if err != nil {
		return err
	}
	dp.SetScreener(s)
	return nil
}

// emergencyEvent is the data of an "emergency.call" event.
type emergencyEvent struct {
	User     string `json:"user"`
	Number   string `json:"number"`
	Callback string `json:"callback"`
	Location string `json:"location,omitempty"`
	// Source tells where the location came from: "phone", "held",
	// "network" or "user"; empty if D-PBX found none.
	Source string `json:"location_source,omitempty"`
	Text   string `json:"text"` // the alert as one line
}

// setEmergency applies the "emergency" object: nil turns it off. Each
// emergency call from the site is logged as a warning, and its alert
// goes as a text to each target in Notify.
func setEmergency(dp *core.Dialplan, sw *core.Switch, cfg *core.Emergency, log *slog.Logger) error {
	if cfg == nil {
		return dp.SetEmergency(nil, nil)
	}
	notify := slices.Clone(cfg.Notify)
	return dp.SetEmergency(cfg, func(a core.EmergencyAlert) {
		var source string
		if a.Where != nil {
			source = a.Where.Source
		}
		log.Warn("dpbx: emergency call", "user", a.Caller.User, "number", a.Number, "callback", a.Callback, "location", a.Location, "source", source)
		sw.Event("emergency.call", emergencyEvent{User: a.Caller.User, Number: a.Number, Callback: a.Callback, Location: a.Location, Source: source, Text: a.Text()})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, to := range notify {
			if err := sw.SendText(ctx, to, module.Text{From: a.Callback, Name: "EMERGENCY", To: to, Body: a.Text()}); err != nil {
				log.Error("dpbx: emergency alert", "to", to, "err", err)
			}
		}
	})
}

// guiCalls returns the function that gives the active calls of the
// dialplan to the calls page.
func guiCalls(dp *core.Dialplan) func() []web.Call {
	return func() []web.Call {
		calls := dp.Calls()
		out := make([]web.Call, len(calls))
		for i, c := range calls {
			out[i] = web.Call{ID: c.ID, From: c.From, Trunk: c.Trunk, Dest: c.Dest, App: c.App, Start: c.Start}
		}
		return out
	}
}

// guiPayments makes the payments of the GUI, and polls a provider
// that sends no events until ctx ends. A paid top-up goes to the
// prepaid account. It returns nil with no "payments" object.
//
//   - accounts: the prepaid accounts of app.prepaid.
func guiPayments(ctx context.Context, cfg *fileConfig, accounts func() *prepaid.Store, log *slog.Logger) (*payments.Manager, error) {
	if cfg.Payments == nil {
		return nil, nil
	}
	m, err := payments.New(*cfg.Payments, log)
	if err != nil {
		return nil, err
	}
	m.OnPaid = func(p payments.Payment) error {
		if p.Kind != payments.KindTopUp {
			return nil
		}
		st := accounts()
		if st == nil {
			return errors.New("no route uses app.prepaid")
		}
		_, err := st.Add(p.Account, p.Amount)
		return err
	}
	if every := m.PollInterval(); every > 0 {
		go m.Poll(ctx, every)
	}
	return m, nil
}

// guiBilling makes the biller of the billing page. It returns nil with
// no "billing" object.
//
//   - s: the store of the GUI; billing needs its account codes.
func guiBilling(ctx context.Context, cfg *fileConfig, s *store.Store) (*billing.Biller, error) {
	if cfg.Billing == nil {
		return nil, nil
	}
	if cfg.CDR == nil || !cfg.CDR.Database {
		return nil, errors.New(`billing: it needs "cdr" with "database": true`)
	}
	if v, err := s.Version(ctx); err != nil || v < store.BillingVersion {
		return nil, errors.Join(errors.New("billing: the database has no account codes; run dpbx -migrate"), err)
	}
	return billing.New(*cfg.Billing)
}

// registrar is a channel that tells the registrations of its users
// (channel.sip).
type registrar interface {
	Registered(user string) (sip.Binding, bool)
}

// guiParts are the parts of the running D-PBX that the GUI shows.
type guiParts struct {
	ch        module.Module      // the SIP channel, for the registrations on the status page
	dp        *core.Dialplan     // the dialplan, for the calls, queues and conferences pages
	prov      *provision.Service // the provisioning server, for the devices pages; nil for none
	collector *metrics.Collector // the live state of the switch, for the wallboard
	spool     *voicemail.Spool   // the voicemail boxes; nil for none
	features  module.Features    // do not disturb and the forwards, for the user portal
	sw        *core.Switch       // dials the phone of a user for click to call
	crm       *crm.CRM           // the caller names and pages for the screen pop; nil for none
}

// startGUI opens the store for the GUI and starts it. It returns a
// function that waits for the GUI to stop after ctx ends, and closes the
// store.
//
//   - cfg: the configuration, with Web and Store.
//   - parts: the parts of D-PBX that the GUI shows.
//   - reload: applies the store to the running D-PBX.
func startGUI(ctx context.Context, cfg *fileConfig, parts guiParts, reload func(context.Context) error, log *slog.Logger) (func() error, error) {
	ch, dp, prov, spool := parts.ch, parts.dp, parts.prov, parts.spool
	if cfg.Store == nil {
		return nil, errors.New("web: the GUI needs a \"store\"")
	}
	s, err := store.Open(ctx, cfg.Store.Database, cfg.Store.DSN)
	if err != nil {
		return nil, err
	}
	tenant, err := s.Tenant(ctx, tenantName(cfg.Store), true)
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	deps := web.Deps{Store: s, Tenant: tenant, Brand: cfg.brand, Reload: reload, Log: log, Calls: guiCalls(dp), EndCall: dp.EndCall, Wallboard: parts.collector.Snapshot,
		Login: ldapLogin(cfg, log), Features: parts.features,
		// The switchboard moves calls in the default context of the call.
		Redirect: func(id, exten string) bool { return dp.Redirect(id, "", exten) },
		// The pages of dmodem-login and the BBS show when their packages
		// are installed.
		Addons: addon.New(addon.Defaults, nil)}
	if d := cfg.diag; d != nil {
		deps.Alarms, deps.Health = d.board, d.health
	}
	if cfg.phones != nil {
		deps.Phones = cfg.phones
	}
	if deps.DeskPairs, err = startDeskPairs(ctx, cfg, dp, parts.sw, log); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if cfg.trunkTests != nil {
		deps.TrunkTests = cfg.trunkTests
	}
	if cfg.trace != nil {
		deps.SIPTrace, deps.Captures = cfg.trace, cfg.captures
	}
	if cfg.updater != nil {
		deps.Updates = cfg.updater // not a nil pointer in the interface
	}
	if prov != nil {
		deps.Provision = prov // not a nil pointer in the interface
	}
	// The clients page needs the users table of the BBS in the same
	// database. Without it, the GUI has no clients page.
	switch dir, err := clients.Open(ctx, s, tenant); {
	case err == nil:
		deps.Clients = dir
	case errors.Is(err, clients.ErrNoTable):
		log.Info("web: no clients page: the database has no users table of the BBS")
		if cfg.Web.Portal {
			log.Warn("web: no client portal: the database has no users table of the BBS")
		}
	default:
		return nil, errors.Join(err, s.Close())
	}
	// The portal shows the same limits as "dpbx -ppp" uses.
	if cfg.PPP != nil {
		deps.Limits = cfg.PPP.Limits
	}
	setFax(&deps, dp)
	if spool != nil {
		deps.Voicemail = spool // not a nil pointer in the interface
	}
	setLive(&deps, dp)
	if h := (hotelLink{dp}); h.loaded() {
		deps.Hotel = h
	}
	deps.Changes = changedNumbers(dp)
	deps.InCall = parts.sw.InCall // the busy lamps of the switchboard
	// Click to call: ring the phone of the user, then call the number
	// with the routes of the user.
	deps.Dial = func(user, number string) error {
		_, _, err := parts.sw.Originate(dp, "sip:"+user, number, guard.Caller{User: user, Authenticated: true}, 30*time.Second)
		return err
	}
	// The history reads the call records that the "cdr" object writes
	// to the database.
	deps.History = cfg.CDR != nil && cfg.CDR.Database
	// startTranscripts checked the transcript columns of the database.
	deps.Transcripts = deps.History && cfg.Transcripts != nil
	// startTranscripts checked the analytics columns of the database.
	if deps.Transcripts {
		deps.Analytics = cfg.Analytics
	}
	if deps.Billing, err = guiBilling(ctx, cfg, s); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	deps.Prepaid = prepaidStore(dp)
	if deps.Payments, err = guiPayments(ctx, cfg, deps.Prepaid, log); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if a, _ := dp.App("app.dial"); a != nil {
		if d, ok := a.(*dial.App); ok {
			deps.RecordDir = d.RecordDir()
		}
	}
	if reg, ok := ch.(registrar); ok {
		deps.Registered = func(user string) (web.Registration, bool) {
			b, ok := reg.Registered(user)
			return web.Registration{Contact: b.Contact, Source: b.Source, Expires: b.Expires}, ok
		}
	}
	if tt, ok := ch.(trunkTester); ok {
		deps.TestTrunk = func(ctx context.Context, name string) ([]web.TrunkProbe, error) {
			probes, err := tt.TestTrunk(ctx, name)
			out := make([]web.TrunkProbe, len(probes))
			for i, p := range probes {
				out[i] = web.TrunkProbe{Server: p.Server.String(), Transport: p.Transport, RTT: p.RTT, Status: p.Status, Reason: p.Reason}
				if p.Err != nil {
					out[i].Reason = p.Err.Error()
				}
			}
			return out, err
		}
	}
	if team, ok := ch.(web.Team); ok {
		deps.Team = team // presence and team chat in the user portal
	}
	if meet, ok := ch.(web.Meet); ok {
		deps.Meet = meet // the meeting page of the user portal
	}
	if lines, ok := ch.(module.LineEvents); ok {
		deps.Lines = lines.WatchLines // the screen pop page of the user portal
		if parts.crm != nil {
			deps.ScreenPop = parts.crm.ScreenPop
		}
	}
	wcfg := *cfg.Web
	if wcfg.Addr, err = onNetwork(cfg.Networks, wcfg.Network, wcfg.Addr, "127.0.0.1:8080"); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	gui, err := web.New(wcfg, deps)
	if err == nil {
		var l net.Listener
		if l, err = gui.Listen(); err == nil {
			done := make(chan error, 1)
			go func() { done <- gui.Serve(ctx, l) }()
			return func() error { return errors.Join(<-done, s.Close()) }, nil
		}
	}
	return nil, errors.Join(err, s.Close())
}

// setFax gives the GUI the fax page when app.worker can send faxes (a
// "send" object in its "fax" settings). The functions find the app at
// each use, because a reload can make a new instance.
//
//   - deps: the dependencies of the GUI.
//   - dp: the dialplan, which has the apps.
func setFax(deps *web.Deps, dp *core.Dialplan) {
	sender := func() (*worker.App, bool) {
		a, _ := dp.App("app.worker")
		w, ok := a.(*worker.App)
		return w, ok && w.CanSendFax()
	}
	if _, ok := sender(); !ok {
		return
	}
	deps.SendFax = func(u module.FaxUpload) (string, error) {
		w, ok := sender()
		if !ok {
			return "", errors.New("fax sending is off in the configuration")
		}
		return w.SendFax(u)
	}
	deps.Faxes = func() []module.FaxStatus {
		if w, ok := sender(); ok {
			return w.Faxes()
		}
		return nil
	}
	deps.Broadcasts = faxBroadcaster{sender}
	deps.FaxDocuments = func() []module.FaxDocument {
		if w, ok := sender(); ok {
			return w.FaxDocuments()
		}
		return nil
	}
}

// faxBroadcaster gives the GUI the fax broadcasts of app.worker. It
// finds the app at each use, as setFax.
type faxBroadcaster struct {
	sender func() (*worker.App, bool)
}

// SendFaxBroadcast queues a broadcast (web.FaxBroadcaster).
func (f faxBroadcaster) SendFaxBroadcast(b module.FaxBroadcast) (string, error) {
	w, ok := f.sender()
	if !ok {
		return "", errors.New("fax sending is off in the configuration")
	}
	return w.SendFaxBroadcast(b)
}

// FaxBroadcasts lists the last broadcasts (web.FaxBroadcaster).
func (f faxBroadcaster) FaxBroadcasts() []module.FaxBroadcastStatus {
	if w, ok := f.sender(); ok {
		return w.FaxBroadcasts()
	}
	return nil
}

// FaxBroadcast returns one broadcast (web.FaxBroadcaster).
func (f faxBroadcaster) FaxBroadcast(id string) (module.FaxBroadcastStatus, bool) {
	if w, ok := f.sender(); ok {
		return w.FaxBroadcast(id)
	}
	return module.FaxBroadcastStatus{}, false
}

// onNetwork moves a listen address to a network and keeps its port.
//
//   - nets: the networks of the configuration.
//   - name: the network name; "" keeps addr.
//   - addr: the configured "host:port"; "" uses def.
//   - def: the default "host:port".
func onNetwork(nets network.Set, name, addr, def string) (string, error) {
	if addr == "" {
		addr = def
	}
	if name == "" {
		return addr, nil
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("web: addr %q: %w", addr, err)
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return "", fmt.Errorf("web: port %q: %w", port, err)
	}
	return nets.Listen(name, uint16(p))
}

// startChatBridge starts the bridge to Matrix and XMPP, if the
// configuration has one. The bridge stops with ctx.
//
//   - m: the SIP channel module.
//   - sw: the switch, for the inboxes of the remote contacts.
func startChatBridge(ctx context.Context, cfg *fileConfig, m module.Module, sw *core.Switch, log *slog.Logger) error {
	if cfg.ChatBridge == nil {
		return nil
	}
	ch, ok := m.(*sip.Channel)
	if !ok {
		return errors.New("chat_bridge: the SIP channel is not on")
	}
	b, err := chatbridge.New(*cfg.ChatBridge, ch, sw, log)
	if err != nil {
		return err
	}
	ch.SetChatHook(b)
	go b.Run(ctx)
	return nil
}
