// Package sipprov has the settings of well-known SIP trunk providers.
// A trunk names a provider, and the preset gives the settings that the
// trunk does not set: the host, the transport, the registration, the
// codecs and the media encryption.
//
// The host of a preset can have two fields:
//
//   - {account}: the name of the trunk or the domain at the provider,
//     for example "acme" in "acme.pstn.twilio.com".
//   - {region}: a region or data center, for example "us-east-va".
package sipprov

import (
	"fmt"
	"slices"
	"strings"
)

// Preset is the settings of one provider.
type Preset struct {
	Name      string   // the key in the configuration, for example "telnyx"
	Title     string   // the name to show, for example "Telnyx"
	Host      string   // the host, with {account} and {region} fields
	Proxy     string   // an outbound proxy, or empty
	Transport string   // "udp", "tcp", "tls" or "auto"
	Register  bool     // the provider sends incoming calls to a registered contact
	SRTP      string   // "", "optional" or "required"
	Codecs    []string // in order of preference; empty: the defaults
	Regions   []string // the values of {region}; the first is the default
	Note      string   // a short note for the operator

	// The fields below are for cloud phone systems (Microsoft Teams
	// Direct Routing, Zoom Phone BYOC). D-PBX is then the session
	// border controller (SBC) of the customer.
	Fallback  []string          // more hosts after Host, in order, for failover
	Match     []string          // the signaling prefixes of the provider, if they are fixed
	Headers   map[string]string // headers to add to INVITE and OPTIONS
	Keepalive int               // send OPTIONS each so many seconds; 0: no keepalive
	FQDN      bool              // the trunk needs contact_host: a DNS name with a public TLS certificate
}

// Presets are the known providers, in the order of Title (case is
// ignored).
var Presets = []Preset{
	{Name: "aaisp", Title: "Andrews & Arnold (UK)", Host: "voiceless.aa.net.uk", Transport: "udp", Register: true,
		Codecs: []string{"PCMA", "PCMU"},
		Note:   "The account is the full number in international format. Make the SIP password in the control pages."},
	{Name: "anveo", Title: "Anveo Direct", Host: "sbc.anveo.com", Transport: "udp",
		Note: "IP authentication: give Anveo the static public address of D-PBX. Anveo Direct does not accept a dynamic address. Outgoing numbers start with the dialing prefix of the account."},
	{Name: "bandwidth", Title: "Bandwidth", Host: "{account}", Transport: "udp",
		Note: "IP authentication. Set the host to the SIP peer address that Bandwidth gives, and the incoming addresses to the Bandwidth ranges."},
	{Name: "callcentric", Title: "Callcentric", Host: "sip.callcentric.net", Transport: "udp", Register: true,
		Match: []string{"199.87.144.0/21", "204.11.192.0/22"},
		Note:  "The account is the 1777 number of the account or of an extension. Callcentric sends calls from all its servers: the incoming addresses are the Callcentric ranges."},
	{Name: "easybell", Title: "easybell (Germany)", Host: "secure.sip.easybell.de", Transport: "tls", Register: true,
		SRTP: "required", Codecs: []string{"PCMA", "PCMU"},
		Note: "SIP trunk with TLS and SRTP. Turn on encryption in the easybell portal: easybell then refuses calls with no SRTP."},
	{Name: "flowroute", Title: "Flowroute", Host: "{region}.sip.flowroute.com", Transport: "udp", Register: true,
		Regions: []string{"us-east-va", "us-west-or", "eu-west-ldn", "sa-east-sp", "ap-southeast-sg"},
		Note:    "Use the PoP that the Flowroute portal shows under Interconnection."},
	{Name: "teams", Title: "Microsoft Teams Direct Routing", Host: "sip.pstnhub.microsoft.com:5061", Transport: "tls",
		SRTP: "required", Codecs: []string{"PCMU", "PCMA"},
		Fallback:  []string{"sip2.pstnhub.microsoft.com:5061", "sip3.pstnhub.microsoft.com:5061"},
		Match:     []string{"52.112.0.0/14", "52.122.0.0/15"},
		Headers:   map[string]string{"X-MS-SBC": "D-Modem/D-PBX"},
		Keepalive: 60, FQDN: true,
		Note: "D-PBX is the SBC. Set contact_host to the SBC name that you add in the Teams admin center. The \"tls\" socket of channel.sip must have a public certificate for that name. See docs/teams.md."},
	{Name: "plivo", Title: "Plivo Zentrunk", Host: "{account}.zt.plivo.com", Transport: "udp",
		Note: "The account is the first part of the termination SIP domain of the trunk. Use the credentials or the IP access list of the trunk."},
	{Name: "signalwire", Title: "SignalWire", Host: "{account}.sip.signalwire.com", Transport: "udp", Register: true,
		Note: "The account is the name of the space. The user and the password are of a SIP endpoint of the space."},
	{Name: "sipgate", Title: "sipgate (Germany)", Host: "sipgate.de", Proxy: "sip.sipgate.de:5061", Transport: "tls",
		Register: true, SRTP: "required", Codecs: []string{"PCMA", "PCMU"},
		Note: "sipgate trunking: the account is the SIP ID. TLS needs SRTP."},
	{Name: "sipgate-uk", Title: "sipgate (UK)", Host: "sipconnect.sipgate.co.uk", Transport: "udp", Register: true,
		Codecs: []string{"PCMA", "PCMU"}},
	{Name: "telnyx", Title: "Telnyx", Host: "sip.telnyx.com", Transport: "auto", Register: true,
		Note: "A credentials SIP connection. For IP authentication, clear Register and set the incoming addresses."},
	{Name: "twilio", Title: "Twilio Elastic SIP Trunking", Host: "{account}.pstn.twilio.com", Transport: "udp",
		Note: "The account is the termination URI name. Twilio sends calls from many addresses: set the incoming addresses to the Twilio signaling ranges."},
	{Name: "voipms", Title: "VoIP.ms", Host: "{region}.voip.ms", Transport: "udp", Register: true,
		Regions: []string{"atlanta", "chicago", "dallas", "denver", "losangeles", "newyork", "seattle", "montreal", "toronto", "vancouver", "london", "amsterdam", "paris"},
		Note:    "The account is the main account or a sub account, for example 100000_pbx."},
	{Name: "voipfone", Title: "Voipfone (UK)", Host: "sip.voipfone.net", Transport: "udp", Register: true,
		Codecs: []string{"PCMA", "PCMU"},
		Note:   "The account is the 8-digit account number. Voipfone asks for a registration time of 60 seconds."},
	{Name: "vonage", Title: "Vonage", Host: "{account}.sip-{region}.vonage.com", Transport: "udp", SRTP: "required",
		Regions: []string{"us", "eu", "ap"},
		Note:    "The account is the domain of the trunk. The user and password are the key and the secret."},
	{Name: "zadarma", Title: "Zadarma", Host: "sip.zadarma.com", Transport: "udp", Register: true,
		Note: "The account is the SIP number from the personal profile, for example 111111."},
	{Name: "zoom", Title: "Zoom Phone BYOC", Host: "{account}", Transport: "tls", SRTP: "required",
		Codecs: []string{"PCMU", "PCMA"}, Keepalive: 60, FQDN: true,
		Note: "D-PBX is the SBC of a BYOC route group. The account is the Zoom SBC address of the region, from the Zoom admin portal. Set the incoming addresses to the Zoom signaling ranges. See docs/zoom.md."},
}

// Find returns the preset with a name, and false if there is none.
func Find(name string) (Preset, bool) {
	i := slices.IndexFunc(Presets, func(p Preset) bool { return p.Name == strings.ToLower(name) })
	if i < 0 {
		return Preset{}, false
	}
	return Presets[i], true
}

// NeedsAccount tells if the host of the preset has the {account} field.
func (p Preset) NeedsAccount() bool { return strings.Contains(p.Host, "{account}") }

// HostFor returns the host of the preset for an account and a region.
//
//   - account: the value of {account}. It must not be empty if the
//     host has the field.
//   - region: the value of {region}. Empty gives the first region.
func (p Preset) HostFor(account, region string) (string, error) {
	h := p.Host
	if strings.Contains(h, "{account}") {
		if account == "" {
			return "", fmt.Errorf("sipprov: %s needs the account (the host is %s)", p.Name, p.Host)
		}
		h = strings.ReplaceAll(h, "{account}", account)
	}
	if strings.Contains(h, "{region}") {
		if region == "" {
			region = p.Regions[0]
		}
		if !slices.Contains(p.Regions, region) {
			return "", fmt.Errorf("sipprov: %s has no region %q; the regions are %s", p.Name, region, strings.Join(p.Regions, ", "))
		}
		h = strings.ReplaceAll(h, "{region}", region)
	}
	return h, nil
}
