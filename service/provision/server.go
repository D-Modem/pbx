package provision

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/D-Modem/pbx/service/guard"
	"github.com/D-Modem/pbx/system/store"
)

// ErrNotFound is the answer to every request that gets no file: an
// unknown device, a bad token, a refused address or a banned one. The
// answer is the same for each, so that a scan learns nothing.
var ErrNotFound = errors.New("provision: not found")

// Store is what the server uses from the store. *store.Store has it.
type Store interface {
	DeviceByMAC(ctx context.Context, mac string) (store.Device, error)
	DeviceByIP(ctx context.Context, ip string) (store.Device, error)
	DeviceLines(ctx context.Context, id int64) ([]store.DeviceLine, error)
	TouchDevice(ctx context.Context, id int64, ip, userAgent string) error
	NotePending(ctx context.Context, p store.PendingDevice) error
	UpdateDevice(ctx context.Context, tenant int64, d store.Device) error
}

// Request is a file request from a device, on any transport.
type Request struct {
	Transport string     // "tftp", "http" or "https"
	File      string     // the file name, with no token and no leading slash
	Token     string     // the provisioning token from the URL or HTTP authentication; empty for TFTP
	Remote    netip.Addr // the source address
	UserAgent string     // the HTTP user agent; empty for TFTP
}

// File is a rendered file.
type File struct {
	Name        string
	ContentType string
	Body        []byte
	spec        int // the index of its FileSpec in the profile
}

// Options are the settings of a Server.
type Options struct {
	// Allow are the source prefixes that can fetch files. nil permits
	// the private address ranges only.
	Allow []netip.Prefix
	// Addresses are the addresses of D-PBX for the templates.
	// ProvScheme and ProvPath are set for each request.
	Addresses Addresses
	// Codecs are the codecs of the lines that are not data-safe; nil
	// for PCMU and PCMA.
	Codecs []string
	// Ban bans an address after a number of "not found" answers; nil
	// for 20 in 10 minutes, then 1 hour.
	Ban *guard.Banlist
	// SSH is the client of the "ssh-push" method; nil for none.
	SSH *SSHPusher
	// TFTPPort is the port of the TFTP server, for the URLs that the GUI
	// shows; 0 for no TFTP server.
	TFTPPort uint16
	// ResyncDelay is the wait after a file with Then "resync", so that
	// the device can apply it; default 1 minute.
	ResyncDelay time.Duration
	Log         *slog.Logger
}

// Server finds the device of a request and renders its file.
type Server struct {
	store   Store
	catalog *Catalog
	opt     Options
	notify  atomic.Pointer[Notifier] // the SIP channel for "sip-notify"; nil until SetNotifier
}

// privateRanges are the default Allow prefixes.
var privateRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("::1/128"),
}

// NewServer returns a Server.
//
//   - s: the store.
//   - c: the profiles.
//   - opt: the options; zero values give the defaults.
func NewServer(s Store, c *Catalog, opt Options) *Server {
	if opt.Allow == nil {
		opt.Allow = privateRanges
	}
	if opt.Codecs == nil {
		opt.Codecs = dataSafeCodecs
	}
	if opt.Ban == nil {
		opt.Ban = guard.NewBanlist(20, 10*time.Minute, time.Hour, nil)
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.ResyncDelay == 0 {
		opt.ResyncDelay = time.Minute
	}
	return &Server{store: s, catalog: c, opt: opt}
}

// Fetch answers a file request. It applies the address rules and the
// ban list, so that each transport only has to call it.
func (s *Server) Fetch(ctx context.Context, r Request) (File, error) {
	ip := r.Remote.Unmap()
	key := ip.String()
	if !slices.ContainsFunc(s.opt.Allow, func(p netip.Prefix) bool { return p.Contains(ip) }) || s.opt.Ban.Banned(key) {
		return File{}, ErrNotFound
	}
	f, dev, then, err := s.lookup(ctx, r)
	if errors.Is(err, ErrNotFound) {
		s.opt.Ban.Fail(key)
		s.opt.Log.Info("provision: not found", "file", r.File, "from", key, "transport", r.Transport)
		return File{}, ErrNotFound
	}
	if err != nil {
		s.opt.Log.Error("provision: render", "file", r.File, "device", dev.MAC, "err", err)
		return File{}, ErrNotFound
	}
	s.opt.Ban.Success(key)
	if err := s.store.TouchDevice(ctx, dev.ID, key, r.UserAgent); err != nil {
		s.opt.Log.Warn("provision: record fetch", "device", dev.MAC, "err", err)
	}
	s.opt.Log.Info("provision: sent", "file", r.File, "device", dev.MAC, "from", key, "transport", r.Transport)
	if then == "resync" {
		dev.IP = key
		s.resyncLater(dev)
	}
	return f, nil
}

// lookup finds the profile file and the device of a request, and
// renders the file. It tries each profile file whose name matches. It
// also returns the Then value of the file.
func (s *Server) lookup(ctx context.Context, r Request) (File, store.Device, string, error) {
	// The profile to note for an unknown device: the first whose file
	// name matched, or the first of those with the OUI of the device.
	var pendMAC, pendProfile string
	pendOUI := false
	for _, name := range s.catalog.Names() {
		p := s.catalog.Profile(name)
		if !slices.Contains(p.Transports, r.Transport) {
			continue
		}
		for i, f := range p.Files {
			caps, ok := match(p.patterns[i], r.File)
			if !ok || f.Deliver != "" {
				continue
			}
			dev, err := s.identify(ctx, p, f, r, caps)
			if errors.Is(err, ErrNotFound) {
				if mac := caps["mac"]; mac != "" && mac != zeroMAC && !pendOUI {
					if pendProfile == "" || p.hasOUI(mac) {
						pendMAC, pendProfile, pendOUI = mac, name, p.hasOUI(mac)
					}
				}
				continue
			}
			if err != nil {
				return File{}, dev, "", err
			}
			if dev.Profile != name || !dev.Enabled {
				continue
			}
			if !s.permitted(f, dev, r) {
				return File{}, dev, "", ErrNotFound
			}
			out, err := s.render(ctx, p, f, dev, r, caps)
			return out, dev, f.Then, err
		}
	}
	if pendProfile != "" {
		s.notePending(ctx, pendMAC, pendProfile, r)
	}
	return File{}, store.Device{}, "", ErrNotFound
}

// zeroMAC is the MAC address in the name of a shared default file, for
// example 000000000000.cfg of Poly phones. It is not a device.
const zeroMAC = "000000000000"

// permitted checks the token and the secrets rule of a request for a
// file of a known device.
func (s *Server) permitted(f FileSpec, dev store.Device, r Request) bool {
	if r.Transport == "tftp" {
		// TFTP has no token. A file with passwords goes over TFTP only
		// if the sysop permits it for the device.
		return !f.Secrets || dev.TFTPSecrets
	}
	return dev.Token != "" && subtle.ConstantTimeCompare([]byte(r.Token), []byte(dev.Token)) == 1
}

// render renders a file of a device for a request.
func (s *Server) render(ctx context.Context, p *Profile, f FileSpec, dev store.Device, r Request, caps map[string]string) (File, error) {
	lines, err := s.store.DeviceLines(ctx, dev.ID)
	if err != nil {
		return File{}, err
	}
	data := newData(p, dev, lines, s.opt.Addresses.forScheme(r.Transport, dev.Token), s.opt.Codecs, false)
	if f.Each == "line" {
		data.Line = findLine(data.Lines, caps)
		if data.Line == nil {
			return File{}, ErrNotFound
		}
	}
	body, err := p.Render(f, data)
	if err != nil {
		return File{}, err
	}
	return File{Name: r.File, ContentType: contentType(f), Body: body}, nil
}

// Preview renders each file of a device with its secrets masked, for
// the GUI. A file with Each "line" gives one file for each line; a line
// with no value for a {line.KEY} placeholder of the path gets no file,
// because no device can ask for it.
//
//   - dev: the device.
//   - lines: its lines.
//   - reveal: do not mask the secrets (for a download).
func (s *Server) Preview(dev store.Device, lines []store.DeviceLine, reveal bool) ([]File, error) {
	p := s.catalog.Profile(dev.Profile)
	if p == nil {
		return nil, fmt.Errorf("provision: no profile %q", dev.Profile)
	}
	scheme := "https"
	if _, ok := s.opt.Addresses.ports["https"]; !ok && slices.Contains(p.Transports, "http") {
		scheme = "http"
	}
	token := dev.Token
	if !reveal {
		token = mask
	}
	data := newData(p, dev, lines, s.opt.Addresses.forScheme(scheme, token), s.opt.Codecs, !reveal)
	var out []File
	for i, f := range p.Files {
		targets := []*Line{nil}
		if f.Each == "line" {
			targets = targets[:0]
			for i := range data.Lines {
				if hasLineKeys(f.Path, data.Lines[i].Settings) {
					targets = append(targets, &data.Lines[i])
				}
			}
		}
		for _, l := range targets {
			data.Line = l
			var ls map[string]string
			if l != nil {
				ls = l.Settings
			}
			body, err := p.Render(f, data)
			if err != nil {
				return nil, err
			}
			out = append(out, File{Name: expandPath(f.Path, dev.MAC, ls), ContentType: contentType(f), Body: body, spec: i})
		}
	}
	return out, nil
}

// notePending records an unknown device. A store error is only logged.
func (s *Server) notePending(ctx context.Context, mac, profile string, r Request) {
	err := s.store.NotePending(ctx, store.PendingDevice{MAC: mac, Profile: profile, IP: r.Remote.Unmap().String(),
		UserAgent: r.UserAgent, File: r.File})
	if err != nil {
		s.opt.Log.Warn("provision: record unknown device", "mac", mac, "err", err)
	}
}

// match returns the placeholder values of a file name, by group name,
// with the MAC address in lower case.
func match(re interface {
	FindStringSubmatch(string) []string
	SubexpNames() []string
}, file string) (map[string]string, bool) {
	m := re.FindStringSubmatch(file)
	if m == nil {
		return nil, false
	}
	caps := make(map[string]string)
	for i, name := range re.SubexpNames() {
		if name != "" {
			caps[name] = m[i]
		}
	}
	if mac, ok := caps["mac"]; ok {
		caps["mac"] = strings.ToLower(mac)
	}
	return caps, true
}

// findLine returns the line whose settings match the {line.KEY} values
// of a file name, or nil.
func findLine(lines []Line, caps map[string]string) *Line {
	for i := range lines {
		ok := true
		for k, v := range caps {
			if key, isLine := strings.CutPrefix(k, "line_"); isLine && !strings.EqualFold(lines[i].Settings[key], v) {
				ok = false
			}
		}
		if ok {
			return &lines[i]
		}
	}
	return nil
}

// contentType returns the HTTP content type of a file.
func contentType(f FileSpec) string {
	if f.ContentType != "" {
		return f.ContentType
	}
	if t := mime.TypeByExtension(path.Ext(f.Path)); t != "" {
		return t
	}
	return "text/plain; charset=utf-8"
}
