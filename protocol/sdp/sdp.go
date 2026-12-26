// Package sdp reads and writes the small part of SDP (RFC 4566) that
// D-PBX needs: one audio stream, its address and port, its codecs, the
// packet time and the direction. Offer and answer follow RFC 3264.
package sdp

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/D-Modem/pbx/media"
)

// Codec is one payload type in an SDP media line.
type Codec struct {
	PT       uint8  // the RTP payload type
	Name     string // the encoding name, for example "PCMU"
	Rate     int    // the clock rate
	Channels int    // the encoding parameter of rtpmap, for example 2 for Opus; 0 writes none
}

// The codecs that D-PBX knows, with their usual payload types.
var (
	PCMU           = Codec{PT: 0, Name: "PCMU", Rate: 8000}
	PCMA           = Codec{PT: 8, Name: "PCMA", Rate: 8000}
	Clearmode      = Codec{PT: 97, Name: "CLEARMODE", Rate: 8000}
	TelephoneEvent = Codec{PT: 101, Name: "telephone-event", Rate: 8000}
	// CN is comfort noise (RFC 3389). Offer it only for voice calls.
	CN = Codec{PT: 13, Name: "CN", Rate: 8000}
	// G722 has a clock of 8000 Hz for 16 kHz audio (RFC 3551 section 4.5.2).
	G722 = Codec{PT: 9, Name: "G722", Rate: 8000}
	// GSM is GSM 06.10 full rate (RFC 3551 section 4.5.8).
	GSM = Codec{PT: 3, Name: "GSM", Rate: 8000}
	// Opus always has rtpmap "opus/48000/2" (RFC 7587 section 7).
	Opus = Codec{PT: 111, Name: "opus", Rate: 48000, Channels: 2}
)

// IsMedia tells if a codec carries the media, and is not
// telephone-event or comfort noise.
func (c Codec) IsMedia() bool {
	return !strings.EqualFold(c.Name, TelephoneEvent.Name) && !strings.EqualFold(c.Name, CN.Name)
}

// MediaCodec returns the media.Codec of an SDP codec, or
// media.CodecUnknown.
func (c Codec) MediaCodec() media.Codec {
	switch strings.ToUpper(c.Name) {
	case "PCMU":
		return media.CodecPCMU
	case "PCMA":
		return media.CodecPCMA
	case "CLEARMODE":
		return media.CodecClearmode
	case "G722":
		return media.CodecG722
	case "OPUS":
		return media.CodecOpus
	case "GSM":
		return media.CodecGSM
	}
	return media.CodecUnknown
}

// Format returns the media format of a codec.
//
//   - ptime: the packet time; 0 is 20 ms.
func (c Codec) Format(ptime time.Duration) media.Format {
	if ptime == 0 {
		ptime = 20 * time.Millisecond
	}
	f := media.Format{Codec: c.MediaCodec(), Rate: c.Rate, Ptime: ptime}
	if f.Codec == media.CodecG722 {
		f.Rate = 16000 // the audio rate; the clock stays 8000
	}
	return f
}

// CodecOf returns the SDP codec of a media codec, with its usual
// payload type. An unknown codec gives PCMU.
func CodecOf(mc media.Codec) Codec {
	switch mc {
	case media.CodecPCMA:
		return PCMA
	case media.CodecClearmode:
		return Clearmode
	case media.CodecG722:
		return G722
	case media.CodecOpus:
		return Opus
	case media.CodecGSM:
		return GSM
	}
	return PCMU
}

// Session is one SDP description with one audio stream.
type Session struct {
	Origin   string         // the user name in the o= line
	ID       uint64         // the session ID in the o= line
	Version  uint64         // the session version in the o= line; 0 writes ID
	Addr     netip.AddrPort // the address and port of the audio
	Codecs   []Codec        // in order of preference
	Ptime    time.Duration  // 0 if not given
	SendRecv string         // "sendrecv", "sendonly", "recvonly" or "inactive"
	// Proto is the transport of the m= line: "RTP/AVP" (empty) or
	// "RTP/SAVP" for SRTP.
	Proto  string
	Crypto []Crypto // the a=crypto lines (RFC 4568), in order of preference

	// ICE (RFC 8839). ICEUfrag is empty if the side does not do ICE.
	ICEUfrag   string
	ICEPwd     string
	ICELite    bool        // the side is an ICE-lite agent
	Candidates []Candidate // the candidates of component 1 (RTP)
	RTCPMux    bool        // RTCP goes on the RTP port (RFC 5761)

	// DTLS-SRTP (RFC 5763). Fingerprint is empty if the side does not
	// do DTLS.
	Fingerprint string // for example "sha-256 AB:CD:..."
	Setup       string // "actpass", "active" or "passive" (RFC 4145)

	MID    string  // the a=mid of the audio stream (RFC 5888), or empty
	Bundle bool    // the SDP has a=group:BUNDLE (RFC 9143)
	Index  int     // the position of the audio stream in the m= lines
	Other  []Other // the other m= lines, which D-PBX refuses

	// Image is the T.38 fax stream (m=image udptl t38), or nil.
	Image *Image

	// Video is the first video stream on RTP/AVP or RTP/AVPF, or nil.
	// Parse also puts it in Other, so that an answer refuses it. An
	// answer that accepts it sets Video: Marshal then writes Video in
	// place of its entry in Other.
	Video *Video

	// More are the other video streams of the offer, after Video, for
	// example the tiles of a grid and a shared screen of a browser.
	// Parse keeps only the ones with a port or a=bundle-only. Like
	// Video, they are also in Other, and an answer that accepts one
	// puts it here.
	More []*Video

	// Text is the real-time text stream (m=text, T.140 in RTP, RFC
	// 4103), or nil. Like Video, it is also in Other, and an answer
	// that accepts it sets Text.
	Text *Video

	// Data is the WebRTC data channel stream (m=application
	// UDP/DTLS/SCTP webrtc-datachannel, RFC 8841), or nil. A browser
	// sends real-time text on it (RFC 8865). Like Video, it is also in
	// Other, and an answer that accepts it sets Data.
	Data *Data
}

// Data is the SCTP stream of WebRTC data channels. It is always on the
// transport of the audio (BUNDLE): its m= line has the port of the
// audio, or 0 with a=bundle-only.
type Data struct {
	Index      int    // the position in the m= lines
	MID        string // the a=mid
	SCTPPort   int    // the a=sctp-port; 0 is 5000
	MaxMessage int    // the a=max-message-size; 0 is not given
}

// Video is a video stream, or a real-time text stream. D-PBX does not
// decode video: it gives the codecs of one leg to the other, and
// relays the packets.
type Video struct {
	Media    string         // "video" (empty) or "text"
	Index    int            // the position in the m= lines
	Addr     netip.AddrPort // the address and port of the video RTP
	Proto    string         // "RTP/AVP" or "RTP/AVPF"
	Codecs   []VideoCodec   // in order of preference
	SendRecv string         // the direction; empty is "sendrecv"
	RTCPMux  bool           // RTCP goes on the RTP port (RFC 5761)
	MID      string         // the a=mid, or empty
	// SSRCs are the a=ssrc values in their first order (RFC 5576): the
	// streams that the side sends. Marshal writes them with a cname.
	SSRCs []uint32
	// BundleOnly tells that the stream has port 0 and a=bundle-only
	// (RFC 9143 section 6): it is on the transport of the audio.
	BundleOnly bool
	// Bundled puts the video on the transport of the audio (BUNDLE, RFC
	// 9143), as a browser does: Marshal adds MID to the BUNDLE group and
	// writes the ICE and DTLS attributes of the audio in the video
	// section too.
	Bundled bool
}

// VideoCodec is one video payload type with its parameters.
type VideoCodec struct {
	PT   uint8
	Name string   // for example "H264" or "VP8"
	Rate int      // the clock rate, usually 90000
	Fmtp string   // the a=fmtp parameters, or empty
	FB   []string // the a=rtcp-fb values, for example "nack pli"
}

// Image is a T.38 fax stream over UDPTL (ITU-T T.38 annex D, RFC 3362).
// D-PBX relays T.38 between two legs, so it keeps the T.38 attributes
// as they are.
type Image struct {
	Index int            // the position in the m= lines
	Addr  netip.AddrPort // the address and port of the UDPTL packets
	Attrs []string       // the T38* attributes, for example "T38FaxVersion:0"
}

// Fmt returns the payload types of the audio stream, as the m= line
// gives them.
func (s *Session) Fmt() string {
	pts := make([]string, len(s.Codecs))
	for i, c := range s.Codecs {
		pts[i] = strconv.Itoa(int(c.PT))
	}
	return strings.Join(pts, " ")
}

// Other is an m= line that is not the audio stream of D-PBX, for
// example video. An answer must have the same m= lines in the same
// order (RFC 3264 section 6), so the answer refuses it with port 0.
type Other struct {
	Index int    // the position in the m= lines
	Media string // for example "video"
	Proto string
	Fmt   string // the formats of the offer
	MID   string
}

// Candidate is one a=candidate line of component 1 (RFC 8839 section
// 5.1). D-PBX reads only UDP candidates.
type Candidate struct {
	Foundation string
	Priority   uint32
	Addr       netip.AddrPort
	Type       string // "host", "srflx", "prflx" or "relay"
}

// HostPriority returns the priority of a host candidate (RFC 8445
// section 5.1.2.1), with the highest type and local preference, for
// component 1.
func HostPriority() uint32 { return 126<<24 | 65535<<8 | (256 - 1) }

// parseCandidate reads the value of an a=candidate attribute:
// "foundation component transport priority address port typ type ...".
// It returns false for another component, for TCP, and for an address
// that is not an IP address (an mDNS name).
func parseCandidate(arg string) (Candidate, bool) {
	f := strings.Fields(arg)
	if len(f) < 8 || f[1] != "1" || !strings.EqualFold(f[2], "udp") || f[6] != "typ" {
		return Candidate{}, false
	}
	prio, err1 := strconv.ParseUint(f[3], 10, 32)
	addr, err2 := netip.ParseAddr(f[4])
	port, err3 := strconv.ParseUint(f[5], 10, 16)
	if err1 != nil || err2 != nil || err3 != nil {
		return Candidate{}, false
	}
	return Candidate{Foundation: f[0], Priority: uint32(prio), Addr: netip.AddrPortFrom(addr, uint16(port)), Type: f[7]}, true
}

// The transports of an m= line.
const (
	AVP  = "RTP/AVP"
	SAVP = "RTP/SAVP"
)

// Crypto is one a=crypto line of a media stream (RFC 4568): a crypto
// suite with the master key and salt that the sender uses to encrypt.
// D-PBX reads only lines with one inline key and no MKI.
type Crypto struct {
	Tag   int    // the number that the answer gives back
	Suite string // for example "AES_CM_128_HMAC_SHA1_80"
	Key   []byte // the master key followed by the master salt
}

// Secure tells if the stream uses SRTP: the transport is secure, or
// the stream has a=crypto lines (some phones put the keys in an
// RTP/AVP offer).
func (s *Session) Secure() bool { return s.SecureProto() || len(s.Crypto) > 0 }

// SecureProto tells if the transport of the m= line is secure:
// "RTP/SAVP", "RTP/SAVPF" or "UDP/TLS/RTP/SAVPF".
func (s *Session) SecureProto() bool { return strings.Contains(s.Proto, "SAVP") }

// DTLS tells if the stream uses DTLS-SRTP (RFC 5764): the transport is
// "UDP/TLS/RTP/SAVP" or "UDP/TLS/RTP/SAVPF", with a fingerprint.
func (s *Session) DTLS() bool {
	return strings.HasPrefix(s.Proto, "UDP/TLS/RTP/SAVP") && s.Fingerprint != ""
}

// parseCrypto reads the value of an a=crypto attribute:
// "1 AES_CM_128_HMAC_SHA1_80 inline:KEY[|lifetime][|mki:len]". It
// returns false for a line that D-PBX cannot use: more than one key, a
// key with an MKI, or session parameters.
func parseCrypto(arg string) (Crypto, bool) {
	f := strings.Fields(arg)
	if len(f) != 3 {
		return Crypto{}, false
	}
	tag, err := strconv.Atoi(f[0])
	if err != nil || tag < 0 || tag > 999999999 {
		return Crypto{}, false
	}
	inline, ok := strings.CutPrefix(f[2], "inline:")
	if !ok || strings.Contains(inline, ";") { // ";" separates keys
		return Crypto{}, false
	}
	parts := strings.Split(inline, "|")
	for _, p := range parts[1:] {
		if strings.Contains(p, ":") { // an MKI
			return Crypto{}, false
		}
	}
	key, err := base64.StdEncoding.DecodeString(parts[0])
	if err != nil {
		if key, err = base64.RawStdEncoding.DecodeString(parts[0]); err != nil {
			return Crypto{}, false
		}
	}
	return Crypto{Tag: tag, Suite: f[1], Key: key}, true
}

// ErrNoAudio tells that an SDP has no usable audio stream.
var ErrNoAudio = errors.New("sdp: no audio stream")

// Parse reads an SDP. It uses the first m=audio line with a port that
// is not 0, and ignores all other media.
//
//   - b: the SDP body.
func Parse(b []byte) (*Session, error) {
	s := &Session{SendRecv: "sendrecv"}
	var sessAddr, mediaAddr netip.Addr
	inAudio, found := false, false
	var other *Other // the current m= line if it is not the audio stream
	var image *Image // the current m= line if it is the T.38 stream
	var imageAddr netip.Addr
	var video *Video        // the current m= line if it is a video or text stream
	var data *Data          // the current m= line if it is the data channel stream
	index := 0              // the number of m= lines before this one
	byPT := map[uint8]int{} // payload type to index in Codecs

	for line := range strings.Lines(string(b)) {
		line = strings.TrimRight(line, "\r\n")
		if len(line) < 2 || line[1] != '=' {
			continue
		}
		key, val := line[0], line[2:]
		switch key {
		case 'o':
			f := strings.Fields(val)
			if len(f) >= 3 {
				s.Origin = f[0]
				s.ID, _ = strconv.ParseUint(f[1], 10, 64)
				s.Version, _ = strconv.ParseUint(f[2], 10, 64)
			}
		case 'c':
			a, err := parseConn(val)
			if err != nil {
				return nil, err
			}
			if inAudio {
				mediaAddr = a
			} else if video != nil {
				video.Addr = netip.AddrPortFrom(a, video.Addr.Port())
			} else if image != nil {
				imageAddr = a
			} else if index == 0 {
				sessAddr = a
			}
		case 'm':
			f := strings.Fields(val)
			index++
			image, video, data = nil, nil, nil
			if s.Image == nil && len(f) >= 4 && f[0] == "image" && f[1] != "0" && strings.EqualFold(f[2], "udptl") && strings.EqualFold(f[3], "t38") {
				port, err := strconv.ParseUint(f[1], 10, 16)
				if err != nil {
					return nil, fmt.Errorf("sdp: bad port %q", f[1])
				}
				inAudio, other = false, nil
				s.Image = &Image{Index: index - 1, Addr: netip.AddrPortFrom(netip.Addr{}, uint16(port))}
				image = s.Image
				continue
			}
			if found || len(f) < 4 || f[0] != "audio" || f[1] == "0" {
				// Only the first audio stream; refuse the others.
				inAudio = false
				o := Other{Index: index - 1}
				if len(f) >= 3 {
					o.Media, o.Proto, o.Fmt = f[0], f[2], strings.Join(f[3:], " ")
				}
				s.Other = append(s.Other, o)
				other = &s.Other[len(s.Other)-1]
				if s.Data == nil && len(f) >= 4 && f[0] == "application" && f[2] == DataProto && f[3] == "webrtc-datachannel" {
					s.Data = &Data{Index: index - 1}
					data = s.Data
				}
				if v := parseVideoLine(f, index-1); v != nil {
					switch {
					case v.Media == "text":
						if s.Text == nil && v.Addr.Port() != 0 {
							s.Text, video = v, v
						}
					case s.Video == nil && v.Addr.Port() != 0:
						s.Video, video = v, v
					case s.Video != nil:
						s.More, video = append(s.More, v), v
					}
				}
				continue
			}
			other = nil
			s.Index = index - 1
			port, err := strconv.ParseUint(f[1], 10, 16)
			if err != nil {
				return nil, fmt.Errorf("sdp: bad port %q", f[1])
			}
			inAudio, found = true, true
			s.Proto = f[2]
			s.Addr = netip.AddrPortFrom(netip.Addr{}, uint16(port))
			for _, p := range f[3:] {
				pt, err := strconv.ParseUint(p, 10, 7)
				if err != nil {
					continue
				}
				byPT[uint8(pt)] = len(s.Codecs)
				s.Codecs = append(s.Codecs, staticCodec(uint8(pt)))
			}
		case 'a':
			name, arg, _ := strings.Cut(val, ":")
			if image != nil {
				if len(name) > 3 && strings.EqualFold(name[:3], "T38") {
					image.Attrs = append(image.Attrs, val)
				}
				continue
			}
			if other != nil {
				if name == "mid" {
					other.MID = arg
				}
				if video != nil {
					video.attr(name, arg)
				}
				if data != nil {
					data.attr(name, arg)
				}
				continue
			}
			switch name {
			case "fingerprint":
				s.Fingerprint = arg
			case "setup":
				s.Setup = arg
			case "mid":
				s.MID = arg
			case "group":
				s.Bundle = strings.HasPrefix(arg, "BUNDLE")
			case "rtpmap":
				pt, enc, ok := strings.Cut(arg, " ")
				n, err := strconv.ParseUint(pt, 10, 7)
				if !ok || err != nil {
					continue
				}
				if i, ok := byPT[uint8(n)]; ok {
					encName, rest, _ := strings.Cut(enc, "/")
					rate, chans, _ := strings.Cut(rest, "/")
					s.Codecs[i].Name = encName
					s.Codecs[i].Rate, _ = strconv.Atoi(rate)
					s.Codecs[i].Channels, _ = strconv.Atoi(chans)
				}
			case "ptime":
				if ms, err := strconv.ParseFloat(arg, 64); err == nil {
					s.Ptime = time.Duration(ms * float64(time.Millisecond))
				}
			case "sendrecv", "sendonly", "recvonly", "inactive":
				s.SendRecv = name
			case "ice-ufrag":
				s.ICEUfrag = arg
			case "ice-pwd":
				s.ICEPwd = arg
			case "ice-lite":
				s.ICELite = true
			case "rtcp-mux":
				s.RTCPMux = inAudio
			case "candidate":
				if c, ok := parseCandidate(arg); ok && inAudio {
					s.Candidates = append(s.Candidates, c)
				}
			case "crypto":
				if inAudio {
					if c, ok := parseCrypto(arg); ok {
						s.Crypto = append(s.Crypto, c)
					}
				}
			}
		}
	}
	s.Video = usable(s.Video, sessAddr)
	s.Text = usable(s.Text, sessAddr)
	s.More = usableMore(s.Video, s.More)
	if s.Image != nil {
		a := imageAddr
		if !a.IsValid() {
			a = sessAddr
		}
		if !a.IsValid() {
			return nil, fmt.Errorf("%w: no c= line for T.38", ErrNoAudio)
		}
		s.Image.Addr = netip.AddrPortFrom(a, s.Image.Addr.Port())
		if !found {
			return s, nil // a T.38 offer with no audio
		}
	}
	if !found {
		return nil, ErrNoAudio
	}
	addr := mediaAddr
	if !addr.IsValid() {
		addr = sessAddr
	}
	if !addr.IsValid() {
		return nil, fmt.Errorf("%w: no c= line", ErrNoAudio)
	}
	s.Addr = netip.AddrPortFrom(addr, s.Addr.Port())
	return s, nil
}

// parseConn reads the value of a c= line: "IN IP4 192.0.2.1".
func parseConn(val string) (netip.Addr, error) {
	f := strings.Fields(val)
	if len(f) < 3 || f[0] != "IN" {
		return netip.Addr{}, fmt.Errorf("sdp: bad c= line %q", val)
	}
	a, err := netip.ParseAddr(strings.SplitN(f[2], "/", 2)[0])
	if err != nil {
		return netip.Addr{}, fmt.Errorf("sdp: c= line: %w", err)
	}
	return a, nil
}

// staticCodec returns the codec of a static payload type (RFC 3551),
// or a codec with only the payload type.
func staticCodec(pt uint8) Codec {
	switch pt {
	case 0:
		return PCMU
	case 8:
		return PCMA
	case 9:
		return G722
	case 13:
		return CN
	}
	return Codec{PT: pt}
}

// Answer selects the codecs of an answer to an offer.
//
//   - offer: the parsed offer.
//   - prefer: the codecs that D-PBX accepts, in its order of preference.
//     For a modem call, use one G.711 law only.
//
// It returns the first offered codec that is in prefer (RFC 3264: the
// answer keeps the offer's payload type), followed by telephone-event
// at the clock of that codec if both sides have it. Comfort noise follows if both sides have it
// and prefer has CN: put CN in prefer only for a voice call.
func Answer(offer *Session, prefer []Codec) ([]Codec, error) {
	var out []Codec
	for _, want := range prefer {
		if !want.IsMedia() {
			continue
		}
		for _, c := range offer.Codecs {
			if strings.EqualFold(c.Name, want.Name) && c.Rate == want.Rate {
				out = append(out, c)
				break
			}
		}
		if len(out) > 0 {
			break
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("sdp: no common codec")
	}
	// The clock of telephone-event must be the clock of the codec
	// (RFC 4733 section 2.1): a browser offers it at 48000 and 8000.
	for _, c := range offer.Codecs {
		if strings.EqualFold(c.Name, TelephoneEvent.Name) && c.Rate == out[0].Rate {
			out = append(out, c)
			break
		}
	}
	if slices.ContainsFunc(prefer, func(c Codec) bool { return strings.EqualFold(c.Name, CN.Name) }) {
		for _, c := range offer.Codecs {
			if strings.EqualFold(c.Name, CN.Name) && c.Rate == 8000 {
				out = append(out, c)
				break
			}
		}
	}
	return out, nil
}

// Marshal writes an SDP with one audio stream.
func (s *Session) Marshal() []byte {
	ipv := "IP4"
	if s.Addr.Addr().Is6() && !s.Addr.Addr().Is4In6() {
		ipv = "IP6"
	}
	addr := s.Addr.Addr().Unmap().String()
	var b strings.Builder
	origin := s.Origin
	if origin == "" {
		origin = "dpbx"
	}
	version := s.Version
	if version == 0 {
		version = s.ID
	}
	fmt.Fprintf(&b, "v=0\r\no=%s %d %d IN %s %s\r\ns=D-PBX\r\nc=IN %s %s\r\nt=0 0\r\n", origin, s.ID, version, ipv, addr, ipv, addr)
	if s.ICELite && s.ICEUfrag != "" {
		b.WriteString("a=ice-lite\r\n") // a session attribute (RFC 8839 section 5.3)
	}
	videos := s.videos()
	if s.Bundle && s.MID != "" {
		b.WriteString("a=group:BUNDLE " + s.MID)
		for _, v := range videos {
			if v.Bundled && v.MID != "" {
				b.WriteString(" " + v.MID)
			}
		}
		if s.Data != nil && s.Data.MID != "" {
			b.WriteString(" " + s.Data.MID)
		}
		b.WriteString("\r\n")
	}
	// The m= lines in the order of their index: the audio stream (if
	// it has codecs or there is no T.38 stream), the T.38 stream, and
	// the refused streams.
	type section struct {
		index int
		write func()
	}
	var secs []section
	if len(s.Codecs) > 0 || s.Image == nil {
		secs = append(secs, section{s.Index, func() { s.marshalAudio(&b) }})
	}
	if s.Image != nil {
		secs = append(secs, section{s.Image.Index, func() { s.Image.marshal(&b) }})
	}
	accepted := map[int]bool{}
	if s.Text != nil {
		videos = append(videos[:len(videos):len(videos)], s.Text)
	}
	for _, v := range videos {
		accepted[v.Index] = true
		secs = append(secs, section{v.Index, func() { v.marshal(&b, s) }})
	}
	if s.Data != nil {
		accepted[s.Data.Index] = true
		secs = append(secs, section{s.Data.Index, func() { s.Data.marshal(&b, s) }})
	}
	for _, o := range s.Other {
		if accepted[o.Index] {
			continue // the video stream is accepted
		}
		secs = append(secs, section{o.Index, func() { o.marshal(&b) }})
	}
	slices.SortStableFunc(secs, func(x, y section) int { return x.index - y.index })
	for _, sec := range secs {
		sec.write()
	}
	return []byte(b.String())
}

// marshal writes the T.38 m= line and its attributes.
func (im *Image) marshal(b *strings.Builder) {
	fmt.Fprintf(b, "m=image %d udptl t38\r\n", im.Addr.Port())
	for _, a := range im.Attrs {
		b.WriteString("a=" + a + "\r\n")
	}
}

// marshal writes a refused m= line: port 0, with its a=mid.
func (o Other) marshal(b *strings.Builder) {
	fmt.Fprintf(b, "m=%s 0 %s %s\r\n", o.Media, o.Proto, o.Fmt)
	if o.MID != "" {
		fmt.Fprintf(b, "a=mid:%s\r\n", o.MID)
	}
}

// marshalAudio writes the m= line of the audio stream and its
// attributes.
func (s *Session) marshalAudio(b *strings.Builder) {
	proto := s.Proto
	if proto == "" {
		proto = AVP
	}
	fmt.Fprintf(b, "m=audio %d %s", s.Addr.Port(), proto)
	for _, c := range s.Codecs {
		fmt.Fprintf(b, " %d", c.PT)
	}
	b.WriteString("\r\n")
	for _, c := range s.Codecs {
		fmt.Fprintf(b, "a=rtpmap:%d %s/%d", c.PT, c.Name, c.Rate)
		if c.Channels > 0 {
			fmt.Fprintf(b, "/%d", c.Channels)
		}
		b.WriteString("\r\n")
		if strings.EqualFold(c.Name, TelephoneEvent.Name) {
			fmt.Fprintf(b, "a=fmtp:%d 0-16\r\n", c.PT)
		}
	}
	if s.Ptime > 0 {
		fmt.Fprintf(b, "a=ptime:%d\r\n", s.Ptime/time.Millisecond)
	}
	sr := s.SendRecv
	if sr == "" {
		sr = "sendrecv"
	}
	b.WriteString("a=" + sr + "\r\n")
	if s.ICEUfrag != "" {
		fmt.Fprintf(b, "a=ice-ufrag:%s\r\na=ice-pwd:%s\r\n", s.ICEUfrag, s.ICEPwd)
		for _, c := range s.Candidates {
			fmt.Fprintf(b, "a=candidate:%s 1 UDP %d %s %d typ %s\r\n", c.Foundation, c.Priority, c.Addr.Addr().Unmap(), c.Addr.Port(), c.Type)
		}
	}
	if s.RTCPMux {
		b.WriteString("a=rtcp-mux\r\n")
	}
	if s.MID != "" {
		b.WriteString("a=mid:" + s.MID + "\r\n")
	}
	if s.Fingerprint != "" {
		fmt.Fprintf(b, "a=fingerprint:%s\r\na=setup:%s\r\n", s.Fingerprint, s.Setup)
	}
	for _, c := range s.Crypto {
		fmt.Fprintf(b, "a=crypto:%d %s inline:%s\r\n", c.Tag, c.Suite, base64.StdEncoding.EncodeToString(c.Key))
	}
}

// videos returns the video streams of the session: Video, then More.
func (s *Session) videos() []*Video {
	if s.Video == nil {
		return nil
	}
	return append([]*Video{s.Video}, s.More...)
}

// usableMore returns the streams of more that D-PBX can use: with
// codecs, and with a port or a=bundle-only. There are none without a
// first video stream.
func usableMore(first *Video, more []*Video) []*Video {
	if first == nil {
		return nil
	}
	out := more[:0]
	for _, v := range more {
		if len(v.Codecs) > 0 && (v.Addr.Port() != 0 || v.BundleOnly) {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// usable returns a video or text stream with its address, or nil if
// D-PBX cannot use it: it has no address or no codecs.
//
//   - sessAddr: the address of the session c= line, for a stream
//     with no c= line of its own.
func usable(v *Video, sessAddr netip.Addr) *Video {
	if v == nil {
		return nil
	}
	a := v.Addr.Addr()
	if !a.IsValid() {
		a = sessAddr
	}
	if !a.IsValid() || len(v.Codecs) == 0 {
		return nil
	}
	v.Addr = netip.AddrPortFrom(a, v.Addr.Port())
	return v
}

// videoProtos are the transports of a video stream that Parse reads:
// plain RTP, and the DTLS-SRTP of a browser (WebRTC).
var videoProtos = []string{AVP, "RTP/AVPF", "UDP/TLS/RTP/SAVPF"}

// parseVideoLine returns the video or text stream of an m= line, or nil
// if the line is not such a stream on one of videoProtos. The port can
// be 0, for a stream with a=bundle-only.
//
//   - f: the fields of the m= line.
//   - index: the position of the line.
func parseVideoLine(f []string, index int) *Video {
	if len(f) < 4 || (f[0] != "video" && f[0] != "text") || !slices.Contains(videoProtos, f[2]) {
		return nil
	}
	port, err := strconv.ParseUint(f[1], 10, 16)
	if err != nil {
		return nil
	}
	v := &Video{Index: index, Proto: f[2], Addr: netip.AddrPortFrom(netip.Addr{}, uint16(port))}
	if f[0] == "text" {
		v.Media = "text"
	}
	for _, p := range f[3:] {
		if pt, err := strconv.ParseUint(p, 10, 7); err == nil {
			v.Codecs = append(v.Codecs, VideoCodec{PT: uint8(pt)})
		}
	}
	return v
}

// attr reads one attribute of the video stream.
func (v *Video) attr(name, arg string) {
	codec := func(arg string) (*VideoCodec, string) {
		pt, rest, _ := strings.Cut(arg, " ")
		n, err := strconv.ParseUint(pt, 10, 7)
		if err != nil {
			return nil, ""
		}
		for i := range v.Codecs {
			if v.Codecs[i].PT == uint8(n) {
				return &v.Codecs[i], rest
			}
		}
		return nil, ""
	}
	switch name {
	case "rtpmap":
		if c, rest := codec(arg); c != nil {
			enc, rate, _ := strings.Cut(rest, "/")
			c.Name = enc
			c.Rate, _ = strconv.Atoi(rate)
		}
	case "fmtp":
		if c, rest := codec(arg); c != nil {
			c.Fmtp = rest
		}
	case "rtcp-fb":
		if c, rest := codec(arg); c != nil && rest != "" {
			c.FB = append(c.FB, rest)
		}
	case "sendrecv", "sendonly", "recvonly", "inactive":
		v.SendRecv = name
	case "rtcp-mux":
		v.RTCPMux = true
	case "mid":
		v.MID = arg
	case "bundle-only":
		v.BundleOnly = true
	case "ssrc":
		id, _, _ := strings.Cut(arg, " ")
		if n, err := strconv.ParseUint(id, 10, 32); err == nil && !slices.Contains(v.SSRCs, uint32(n)) {
			v.SSRCs = append(v.SSRCs, uint32(n))
		}
	}
}

// marshal writes the video or text m= line and its attributes.
//
//   - s: the session, for the transport attributes of a bundled video.
func (v *Video) marshal(b *strings.Builder, s *Session) {
	proto := v.Proto
	if proto == "" {
		proto = AVP
	}
	kind := v.Media
	if kind == "" {
		kind = "video"
	}
	fmt.Fprintf(b, "m=%s %d %s", kind, v.Addr.Port(), proto)
	for _, c := range v.Codecs {
		fmt.Fprintf(b, " %d", c.PT)
	}
	b.WriteString("\r\n")
	if a := v.Addr.Addr(); a.IsValid() {
		ipv := "IP4"
		if a.Is6() && !a.Is4In6() {
			ipv = "IP6"
		}
		fmt.Fprintf(b, "c=IN %s %s\r\n", ipv, a.Unmap())
	}
	for _, c := range v.Codecs {
		fmt.Fprintf(b, "a=rtpmap:%d %s/%d\r\n", c.PT, c.Name, c.Rate)
		if c.Fmtp != "" {
			fmt.Fprintf(b, "a=fmtp:%d %s\r\n", c.PT, c.Fmtp)
		}
		for _, fb := range c.FB {
			fmt.Fprintf(b, "a=rtcp-fb:%d %s\r\n", c.PT, fb)
		}
	}
	sr := v.SendRecv
	if sr == "" {
		sr = "sendrecv"
	}
	b.WriteString("a=" + sr + "\r\n")
	if v.RTCPMux {
		b.WriteString("a=rtcp-mux\r\n")
	}
	if v.MID != "" {
		b.WriteString("a=mid:" + v.MID + "\r\n")
	}
	for _, id := range v.SSRCs {
		fmt.Fprintf(b, "a=ssrc:%d cname:dpbx\r\n", id)
	}
	if v.Bundled {
		// The same transport as the audio (RFC 9143 section 7.1).
		if s.ICEUfrag != "" {
			fmt.Fprintf(b, "a=ice-ufrag:%s\r\na=ice-pwd:%s\r\n", s.ICEUfrag, s.ICEPwd)
		}
		if s.Fingerprint != "" {
			fmt.Fprintf(b, "a=fingerprint:%s\r\na=setup:%s\r\n", s.Fingerprint, s.Setup)
		}
	}
}

// The codecs of a real-time text stream (RFC 4103): T.140, and T.140
// with redundancy (RFC 2198) with two older generations.
var (
	T140    = VideoCodec{PT: 98, Name: "t140", Rate: 1000}
	T140Red = VideoCodec{PT: 100, Name: "red", Rate: 1000, Fmtp: "98/98/98"}
)

// TextPTs returns the payload types of a text stream: the one of T.140,
// and the one of T.140 with redundancy, or 0 if the stream has no
// redundancy. ok is false if the stream has no T.140.
func (v *Video) TextPTs() (pt, red uint8, ok bool) {
	for _, c := range v.Codecs {
		if strings.EqualFold(c.Name, T140.Name) {
			pt, ok = c.PT, true
			break
		}
	}
	if !ok {
		return 0, 0, false
	}
	for _, c := range v.Codecs {
		if strings.EqualFold(c.Name, T140Red.Name) && (c.Fmtp == "" || strings.HasPrefix(c.Fmtp, strconv.Itoa(int(pt))+"/")) {
			return pt, c.PT, true
		}
	}
	return pt, 0, true
}

// TextCodecs returns the codecs of a text stream with these payload
// types: T.140 with redundancy first, if red is not 0.
func TextCodecs(pt, red uint8) []VideoCodec {
	t := T140
	t.PT = pt
	if red == 0 {
		return []VideoCodec{t}
	}
	r := T140Red
	r.PT = red
	r.Fmtp = fmt.Sprintf("%d/%d/%d", pt, pt, pt)
	return []VideoCodec{r, t}
}

// DataProto is the transport of a WebRTC data channel stream.
const DataProto = "UDP/DTLS/SCTP"

// attr reads one attribute of the data channel stream.
func (d *Data) attr(name, arg string) {
	switch name {
	case "mid":
		d.MID = arg
	case "sctp-port":
		d.SCTPPort, _ = strconv.Atoi(arg)
	case "max-message-size":
		d.MaxMessage, _ = strconv.Atoi(arg)
	}
}

// marshal writes the data channel m= line and its attributes. It is on
// the transport of the audio.
//
//   - s: the session, for the port and the transport attributes.
func (d *Data) marshal(b *strings.Builder, s *Session) {
	fmt.Fprintf(b, "m=application %d %s webrtc-datachannel\r\n", s.Addr.Port(), DataProto)
	if d.MID != "" {
		b.WriteString("a=mid:" + d.MID + "\r\n")
	}
	port := d.SCTPPort
	if port == 0 {
		port = 5000
	}
	fmt.Fprintf(b, "a=sctp-port:%d\r\n", port)
	if d.MaxMessage > 0 {
		fmt.Fprintf(b, "a=max-message-size:%d\r\n", d.MaxMessage)
	}
	if s.ICEUfrag != "" {
		fmt.Fprintf(b, "a=ice-ufrag:%s\r\na=ice-pwd:%s\r\n", s.ICEUfrag, s.ICEPwd)
	}
	if s.Fingerprint != "" {
		fmt.Fprintf(b, "a=fingerprint:%s\r\na=setup:%s\r\n", s.Fingerprint, s.Setup)
	}
}
