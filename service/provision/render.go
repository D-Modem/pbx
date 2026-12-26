package provision

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"maps"
	"net"
	"strconv"
	"strings"
	"text/template"

	"github.com/D-Modem/pbx/system/store"
)

// Data is the data of a template.
type Data struct {
	MAC      string            // 12 lower-case hex digits
	Device   store.Device      // the device row; AdminSecret is masked in a preview
	Model    string            // the model of the device, or the first model of the profile
	Lines    []Line            // the lines, in port order
	Line     *Line             // the line of a file with Each "line"; nil otherwise
	Server   Addresses         // the addresses of D-PBX
	Settings map[string]string // the profile defaults with the device settings on top
	// Raw are the device settings whose key starts with "raw.", with
	// that prefix removed. A template can write them as vendor
	// parameters, for example Grandstream P-values, so that the sysop
	// can set a value that the template does not know.
	Raw map[string]string
}

// Line is one line of a device in the template data.
type Line struct {
	Port      int
	Number    string // the extension number
	Name      string // the caller name
	User      string // the SIP user name
	Secret    string // the SIP password; masked in a preview
	ModemSafe bool   // the line carries modems or fax: use the data-safe settings
	// ModemOnHold keeps call waiting on for a data line, with the
	// caller ID of the waiting call, for V.92 modem-on-hold. It comes
	// from the line setting "modem_on_hold". A data line without it
	// gets call waiting off: the call waiting tone stops other modems.
	ModemOnHold bool
	// Hotline is the number that the line dials when the handset goes
	// off hook, from the line setting "hotline"; empty for none. It has
	// only the characters 0-9, *, # and +.
	Hotline string
	// HotlineDelay is the dial tone time in seconds before the hotline
	// dials (a warm line), from the line setting "hotline_delay": 0 to
	// 60, default 0. In this time the user can dial another number.
	HotlineDelay int
	Codecs       []string
	Settings     map[string]string
}

// Addresses are the addresses of D-PBX for the device, in the template data.
type Addresses struct {
	SIPHost    string // the SIP server address on the network of the device
	SIPPort    int
	Transport  string // "udp", "tcp" or "tls"
	ProvScheme string // "https", "http" or "tftp": how the device fetches its files
	ProvHost   string // host:port of the provisioning server
	ProvPath   string // the URL path of the device files, with no leading or trailing slash
	VoiceVLAN  int    // the 802.1Q tag of the voice network; 0 for untagged
	MgmtVLAN   int    // the 802.1Q tag of the management network; 0 for untagged
	NTP        string // the time server; empty for none

	ports map[string]uint16 // the server port of each scheme
}

// forScheme returns the addresses for a device that fetches its files
// with a scheme, with ProvScheme, ProvHost and ProvPath set.
//
//   - scheme: "https", "http" or "tftp".
//   - token: the provisioning token of the device.
func (a Addresses) forScheme(scheme, token string) Addresses {
	a.ProvScheme, a.ProvHost, a.ProvPath = scheme, a.SIPHost, "p/"+token
	if port, ok := a.ports[scheme]; ok {
		a.ProvHost = net.JoinHostPort(a.SIPHost, strconv.Itoa(int(port)))
	}
	return a
}

// dataSafeCodecs are the codecs of a line that carries modems or fax:
// G.711 only, because compressed codecs destroy modem signals.
var dataSafeCodecs = []string{"PCMU", "PCMA"}

// mask is the text that replaces a secret in a preview.
const mask = "********"

// newData makes the template data of a device.
//
//   - p: the profile of the device.
//   - d: the device.
//   - lines: its lines.
//   - srv: the server addresses.
//   - codecs: the codecs of the lines that are not data-safe.
//   - preview: mask the secrets.
func newData(p *Profile, d store.Device, lines []store.DeviceLine, srv Addresses, codecs []string, preview bool) Data {
	data := Data{MAC: d.MAC, Device: d, Model: d.Model, Server: srv, Settings: map[string]string{}, Raw: map[string]string{}}
	if data.Model == "" && len(p.Models) > 0 {
		data.Model = p.Models[0]
	}
	for _, s := range p.Settings {
		data.Settings[s.Key] = s.Default
	}
	for k, v := range d.Settings {
		if raw, ok := strings.CutPrefix(k, "raw."); ok {
			data.Raw[raw] = v
		} else {
			data.Settings[k] = v
		}
	}
	if preview {
		data.Device.AdminSecret, data.Device.Token = mask, mask
	}
	for _, l := range lines {
		line := Line{Port: l.Port, Number: l.Extension.Number, Name: l.Extension.Name, User: l.Extension.SIPUser,
			Secret: l.Extension.SIPSecret, ModemSafe: l.Extension.ModemSafe, Codecs: codecs, Settings: maps.Clone(l.Settings)}
		if line.ModemSafe {
			line.Codecs = dataSafeCodecs
		}
		if line.Settings == nil {
			line.Settings = map[string]string{}
		}
		line.ModemOnHold = line.ModemSafe && isYes(line.Settings["modem_on_hold"])
		line.Hotline, line.HotlineDelay = hotline(line.Settings)
		if preview {
			line.Secret = mask
		}
		data.Lines = append(data.Lines, line)
	}
	return data
}

// hotline returns the hotline number and the delay of a line from its
// settings. A number with other characters than 0-9, *, # and + gives
// no hotline, because the templates put it in the dial plan of the
// device. A delay that is not 0 to 60 gives 0.
//
//   - settings: the line settings.
func hotline(settings map[string]string) (string, int) {
	number := strings.TrimSpace(settings["hotline"])
	if number == "" || strings.Trim(number, "0123456789*#+") != "" {
		return "", 0
	}
	delay, err := strconv.Atoi(strings.TrimSpace(settings["hotline_delay"]))
	if err != nil || delay < 0 || delay > 60 {
		delay = 0
	}
	return number, delay
}

// isYes tells if a setting value means "on": yes, 1, true or on, in
// any case.
//
//   - v: the value of the setting.
func isYes(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "1", "true", "on":
		return true
	}
	return false
}

// Render runs the template of one file.
//
//   - f: the file, from p.Files.
//   - data: the template data; set data.Line for a file with Each "line".
func (p *Profile) Render(f FileSpec, data Data) ([]byte, error) {
	var b bytes.Buffer
	if err := p.tmpl.ExecuteTemplate(&b, f.Template, data); err != nil {
		return nil, fmt.Errorf("provision: %s: %s: %w", p.Name, f.Template, err)
	}
	return b.Bytes(), nil
}

// funcs are the functions that templates can use.
var funcs = template.FuncMap{
	"add":     add,
	"mac":     macFormat,
	"xml":     xmlEscape,
	"ios":     iosEscape,
	"iosText": iosText,
	"line":    lineValue,
	"list":    func(v ...any) []any { return v },
	"upper":   strings.ToUpper,
	"lower":   strings.ToLower,
	"default": func(def, v string) string { return cmpOr(v, def) },
	"type5":   ciscoType5,
	"once":    ciscoOnce,
}

// add returns the sum of integers, for parameter numbers such as
// Grandstream P-values: {{add 4060 .Port -1}}.
func add(n ...int) int {
	sum := 0
	for _, v := range n {
		sum += v
	}
	return sum
}

// macFormat writes a MAC address of 12 hex digits in a vendor format:
// "colon" (00:0b:82:12:34:56), "dash" (00-0B-82-12-34-56), "dot"
// (000b.8212.3456, Cisco), "upper" (000B82123456) or "plain".
func macFormat(format, mac string) (string, error) {
	if len(mac) != 12 {
		return "", fmt.Errorf("mac %q is not 12 hex digits", mac)
	}
	pairs := func(sep string) string {
		var parts []string
		for i := 0; i < 12; i += 2 {
			parts = append(parts, mac[i:i+2])
		}
		return strings.Join(parts, sep)
	}
	switch format {
	case "colon":
		return pairs(":"), nil
	case "dash":
		return strings.ToUpper(pairs("-")), nil
	case "dot":
		return mac[0:4] + "." + mac[4:8] + "." + mac[8:12], nil
	case "upper":
		return strings.ToUpper(mac), nil
	case "plain":
		return mac, nil
	}
	return "", fmt.Errorf("mac format %q is not known", format)
}

// xmlEscape escapes text for XML content and attributes.
func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// iosEscape checks a value for a Cisco IOS command line: a line break or
// a character that IOS does not accept in a word stops the template, so
// that a value cannot add a command.
func iosEscape(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00?\"") {
		return "", fmt.Errorf("value %q has a character that IOS does not accept", s)
	}
	if strings.ContainsAny(s, " \t") {
		return `"` + s + `"`, nil
	}
	return s, nil
}

// iosText checks the text at the end of an IOS command (for example
// "description"), which takes the rest of the line with no quotes.
func iosText(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00?") {
		return "", fmt.Errorf("value %q has a character that IOS does not accept", s)
	}
	return s, nil
}

// lineValue makes a value safe for a file with one "key = value" on
// each line (Yealink): control characters become spaces, so that a
// value cannot add a key.
func lineValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// cmpOr returns v, or def if v is empty.
func cmpOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
