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
}

// Presets are the known providers, in the order of Title (case is
// ignored).
var Presets = []Preset{
	{Name: "bandwidth", Title: "Bandwidth", Host: "{account}", Transport: "udp",
		Note: "IP authentication. Set the host to the SIP peer address that Bandwidth gives, and the incoming addresses to the Bandwidth ranges."},
	{Name: "flowroute", Title: "Flowroute", Host: "{region}.sip.flowroute.com", Transport: "udp", Register: true,
		Regions: []string{"us-east-va", "us-west-or", "eu-west-ldn", "sa-east-sp", "ap-southeast-sg"},
		Note:    "Use the PoP that the Flowroute portal shows under Interconnection."},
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
	{Name: "vonage", Title: "Vonage", Host: "{account}.sip-{region}.vonage.com", Transport: "udp", SRTP: "required",
		Regions: []string{"us", "eu", "ap"},
		Note:    "The account is the domain of the trunk. The user and password are the key and the secret."},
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
