package sip

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/netip"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/media/g711"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/rtp"
)

// SIPREC (RFC 7866): D-PBX is the session recording client. For each
// recorded call it sends an INVITE to the recording server with two
// send-only audio streams, one for each side of the call, and the
// metadata of the call (RFC 7865). The call goes on when the server
// does not answer.

// SIPRECConfig is the "siprec" object of channel.sip.
type SIPRECConfig struct {
	// Server is the SIP URI of the recording server, for example
	// "sip:srs@10.0.0.20:5060" or "sip:srs@rec.example.com;transport=tls".
	// The transport is TCP when the URI does not give one.
	Server string `json:"server"`
	// Network is the network of the endpoint that sends the INVITE and
	// the RTP; empty for the first endpoint.
	Network string `json:"network"`
	// Timeout is the time in seconds that the server has to answer;
	// default 5.
	Timeout int `json:"timeout"`
}

// siprecBoundary separates the SDP and the metadata in the INVITE.
const siprecBoundary = "dpbx-siprec-boundary"

// siprecLabels are the a=label values of the two streams: side 0 (the
// caller) and side 1 (the called party).
var siprecLabels = [2]string{"1", "2"}

// RecordSession starts a SIPREC session for a call
// (module.SessionRecorder). It returns module.ErrNoRecorder if the
// channel has no "siprec".
func (c *Channel) RecordSession(ctx context.Context, m module.RecordingMeta) (module.RecordingSession, error) {
	cfg := c.cfg.SIPREC
	if cfg == nil || cfg.Server == "" {
		return nil, module.ErrNoRecorder
	}
	var to sip.Uri
	if err := sip.ParseUri(cfg.Server, &to); err != nil {
		return nil, fmt.Errorf("sip: siprec server %q: %w", cfg.Server, err)
	}
	// The INVITE is larger than 1300 bytes with the metadata, so it
	// cannot go by UDP (RFC 3261, section 18.1.1): TCP is the default.
	if to.UriParams == nil {
		to.UriParams = sip.NewParams()
	}
	if _, ok := to.UriParams.Get("transport"); !ok {
		to.UriParams.Add("transport", "tcp")
	}
	ep := c.endpointNamed(cfg.Network)
	s := &siprecSession{ch: c}
	for i := range s.rtp {
		sess, err := c.openRTP(ep.bind, rtp.SessionConfig{})
		if err != nil {
			s.closeRTP()
			return nil, err
		}
		s.rtp[i] = sess
	}
	local := ep.offerAddr()
	offer := siprecOffer(local, s.rtp[0].LocalAddr().Port(), s.rtp[1].LocalAddr().Port())
	meta, err := siprecMetadata(m, time.Now())
	if err != nil {
		s.closeRTP()
		return nil, err
	}
	body, ctype := siprecBody(offer, meta)

	req := c.newInvite(to, sip.Uri{Scheme: "sip", User: "dpbx-src", Host: ep.contactHost()})
	contact := ep.contactHeader()
	contact.Params.Add("+sip.src", "") // RFC 7866, section 6.1.1
	req.AppendHeader(contact)
	req.AppendHeader(sip.NewHeader("Require", "siprec"))
	req.AppendHeader(sip.NewHeader("Content-Type", ctype))
	req.SetBody(body)

	wait := time.Duration(cfg.Timeout) * time.Second
	if wait <= 0 {
		wait = 5 * time.Second
	}
	// The dialog lives as long as the call, not as long as the start.
	dctx := context.WithoutCancel(ctx)
	// A server that does not answer in time gets no CANCEL wait: the
	// call must not wait for Timer B.
	ictx, cancel := context.WithTimeoutCause(dctx, wait, sipgo.WaitAnswerForceCancelErr)
	defer cancel()
	dlg, err := ep.dialogs.WriteInvite(ictx, req)
	if err == nil {
		if err = dlg.WaitAnswer(ictx, sipgo.AnswerOptions{}); err != nil {
			dlg.Close()
		}
	}
	if err != nil {
		s.closeRTP()
		return nil, fmt.Errorf("sip: siprec server %s: %w", cfg.Server, err)
	}
	if err := dlg.Ack(dctx); err != nil {
		c.log.Debug("sip: siprec ACK", "err", err)
	}
	s.bye = func() { _ = dlg.Bye(dctx); dlg.Close() }
	streams, err := siprecAnswer(dlg.InviteResponse)
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("sip: siprec answer: %w", err)
	}
	for i, st := range streams {
		s.rtp[i].Configure(st.format, st.pt, 0, 0, st.addr)
		s.codec[i] = st.format.Codec
	}
	// When the server ends the session, stop the copies.
	context.AfterFunc(dlg.Context(), s.closeRTP)
	c.log.Info("sip: siprec session", "server", cfg.Server, "call", m.CallID)
	return s, nil
}

// siprecOffer returns the SDP offer: two send-only PCMU and PCMA
// streams on the ports of the two sides.
func siprecOffer(local netip.Addr, port0, port1 uint16) []byte {
	ip := "IP4"
	if local.Is6() {
		ip = "IP6"
	}
	var b strings.Builder
	id := strconv.FormatInt(time.Now().Unix(), 10)
	fmt.Fprintf(&b, "v=0\r\no=dpbx %s %s IN %s %s\r\ns=SIPREC\r\nc=IN %s %s\r\nt=0 0\r\n", id, id, ip, local, ip, local)
	for i, port := range []uint16{port0, port1} {
		fmt.Fprintf(&b, "m=audio %d RTP/AVP 0 8\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=ptime:20\r\na=sendonly\r\na=label:%s\r\n",
			port, siprecLabels[i])
	}
	return []byte(b.String())
}

// siprecBody returns the multipart body of the INVITE and its
// Content-Type.
func siprecBody(offer, meta []byte) ([]byte, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.SetBoundary(siprecBoundary)
	p, _ := w.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/sdp"}})
	p.Write(offer)
	p, _ = w.CreatePart(textproto.MIMEHeader{
		"Content-Type":        {"application/rs-metadata+xml"},
		"Content-Disposition": {"recording-session"},
	})
	p.Write(meta)
	w.Close()
	return buf.Bytes(), "multipart/mixed;boundary=" + siprecBoundary
}

// The XML of the recording metadata (RFC 7865).
type (
	rsRecording struct {
		XMLName      xml.Name            `xml:"urn:ietf:params:xml:ns:recording:1 recording"`
		DataMode     string              `xml:"datamode"`
		Session      rsSession           `xml:"session"`
		Participants []rsParticipant     `xml:"participant"`
		Streams      []rsStream          `xml:"stream"`
		SessionAssoc rsAssoc             `xml:"sessionrecordingassoc"`
		PartAssoc    []rsPartAssoc       `xml:"participantsessionassoc"`
		StreamAssoc  []rsPartStreamAssoc `xml:"participantstreamassoc"`
	}
	rsSession struct {
		ID           string `xml:"session_id,attr"`
		SIPSessionID string `xml:"sipSessionID"`
		StartTime    string `xml:"start-time"`
	}
	rsParticipant struct {
		ID     string   `xml:"participant_id,attr"`
		NameID rsNameID `xml:"nameID"`
	}
	rsNameID struct {
		AOR  string `xml:"aor,attr"`
		Name string `xml:"name,omitempty"`
	}
	rsStream struct {
		ID        string `xml:"stream_id,attr"`
		SessionID string `xml:"session_id,attr"`
		Label     string `xml:"label"`
	}
	rsAssoc struct {
		SessionID string `xml:"session_id,attr"`
		Time      string `xml:"associate-time"`
	}
	rsPartAssoc struct {
		ParticipantID string `xml:"participant_id,attr"`
		SessionID     string `xml:"session_id,attr"`
		Time          string `xml:"associate-time"`
	}
	rsPartStreamAssoc struct {
		ParticipantID string `xml:"participant_id,attr"`
		Send          string `xml:"send"`
		Recv          string `xml:"recv"`
	}
)

// siprecMetadata returns the metadata XML of a call: one session, two
// participants (the caller and the called party), and the stream that
// each one sends.
func siprecMetadata(m module.RecordingMeta, now time.Time) ([]byte, error) {
	id := func() string {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		return base64.StdEncoding.EncodeToString(b)
	}
	start := m.Start
	if start.IsZero() {
		start = now
	}
	at := now.UTC().Format(time.RFC3339)
	sess, parts, streams := id(), [2]string{id(), id()}, [2]string{id(), id()}
	aor := func(user string) string {
		if user == "" {
			user = "anonymous"
		}
		return "sip:" + user + "@dpbx"
	}
	r := rsRecording{
		DataMode: "complete",
		Session:  rsSession{ID: sess, SIPSessionID: m.CallID, StartTime: start.UTC().Format(time.RFC3339)},
		Participants: []rsParticipant{
			{ID: parts[0], NameID: rsNameID{AOR: aor(m.From), Name: m.FromName}},
			{ID: parts[1], NameID: rsNameID{AOR: aor(m.To)}},
		},
		SessionAssoc: rsAssoc{SessionID: sess, Time: at},
	}
	for i := range 2 {
		r.Streams = append(r.Streams, rsStream{ID: streams[i], SessionID: sess, Label: siprecLabels[i]})
		r.PartAssoc = append(r.PartAssoc, rsPartAssoc{ParticipantID: parts[i], SessionID: sess, Time: at})
		r.StreamAssoc = append(r.StreamAssoc, rsPartStreamAssoc{ParticipantID: parts[i], Send: streams[i], Recv: streams[1-i]})
	}
	out, err := xml.Marshal(r)
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), out...), nil
}

// siprecStream is one stream of the answer of the recording server.
type siprecStream struct {
	addr   netip.AddrPort // the address of the server for the RTP; not valid if the server refused the stream
	format media.Format
	pt     uint8
}

// siprecAnswer reads the two streams of the answer. A label selects
// the side of a stream; the streams with no known label take the free
// sides in order. A stream that the server refused (port 0) has no
// address, and its copies are dropped.
func siprecAnswer(res *sip.Response) ([2]siprecStream, error) {
	body := res.Body()
	if ct := res.GetHeader("Content-Type"); ct != nil {
		if mt, params, err := mime.ParseMediaType(ct.Value()); err == nil && strings.HasPrefix(mt, "multipart/") {
			if body = sdpPart(body, params["boundary"]); body == nil {
				return [2]siprecStream{}, errors.New("no SDP in the multipart body")
			}
		}
	}
	// One pass reads the audio streams in order, each with its port,
	// first payload type, label and c= line.
	type mline struct {
		port  uint16
		pt    uint8
		label string
		conn  netip.Addr
	}
	var conn netip.Addr // the c= line of the session
	var ms []*mline
	var cur *mline // the audio stream of the lines; nil in the session part or another stream
	inMedia := false
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "m="):
			inMedia, cur = true, nil
			f := strings.Fields(line[2:])
			if len(f) >= 4 && f[0] == "audio" {
				port, _ := strconv.ParseUint(f[1], 10, 16)
				pt, _ := strconv.ParseUint(f[3], 10, 7)
				cur = &mline{port: uint16(port), pt: uint8(pt)}
				ms = append(ms, cur)
			}
		case strings.HasPrefix(line, "c="):
			f := strings.Fields(line[2:])
			if len(f) != 3 {
				continue
			}
			a, _ := netip.ParseAddr(f[2])
			if !inMedia {
				conn = a
			} else if cur != nil {
				cur.conn = a
			}
		case strings.HasPrefix(line, "a=label:") && cur != nil:
			cur.label = strings.TrimPrefix(line, "a=label:")
		}
	}
	if len(ms) == 0 {
		return [2]siprecStream{}, errors.New("no audio stream")
	}
	var sides [2]*mline
	var rest []*mline
	for _, m := range ms {
		if i := slices.Index(siprecLabels[:], m.label); i >= 0 && sides[i] == nil {
			sides[i] = m
		} else {
			rest = append(rest, m)
		}
	}
	for i := range sides {
		if sides[i] == nil && len(rest) > 0 {
			sides[i], rest = rest[0], rest[1:]
		}
	}
	var out [2]siprecStream
	for i, m := range sides {
		out[i].format = media.G711u20
		if m == nil {
			continue
		}
		if m.pt == 8 {
			out[i].format, out[i].pt = media.G711a20, 8
		}
		a := m.conn
		if !a.IsValid() {
			a = conn
		}
		if m.port != 0 && a.IsValid() {
			out[i].addr = netip.AddrPortFrom(a, m.port)
		}
	}
	return out, nil
}

// sdpPart returns the application/sdp part of a multipart body, or nil.
func sdpPart(body []byte, boundary string) []byte {
	if boundary == "" {
		return nil
	}
	r := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		p, err := r.NextPart()
		if err != nil {
			return nil
		}
		if strings.HasPrefix(p.Header.Get("Content-Type"), "application/sdp") {
			var b bytes.Buffer
			_, _ = b.ReadFrom(p)
			return b.Bytes()
		}
	}
}

// siprecSession is a recording session (module.RecordingSession).
type siprecSession struct {
	ch    *Channel
	rtp   [2]*rtp.Session // the stream of each side
	codec [2]media.Codec  // the codec of each stream
	bye   func()          // ends the dialog; nil before the answer

	once sync.Once
	mu   [2]sync.Mutex // one writer for each stream
}

// Tap returns an endpoint that copies the frames that ep reads to the
// stream of a side.
func (s *siprecSession) Tap(ep media.Endpoint, side int) media.Endpoint {
	return &siprecTap{Endpoint: ep, s: s, side: side & 1}
}

// Close sends BYE and closes the streams.
func (s *siprecSession) Close() {
	s.once.Do(func() {
		if s.bye != nil {
			s.bye()
		}
		s.closeRTP()
	})
}

// closeRTP closes the RTP sessions. A closed session drops the copies.
func (s *siprecSession) closeRTP() {
	for _, r := range s.rtp {
		if r != nil {
			r.Close()
		}
	}
}

// send writes a copy of a frame to the stream of a side.
func (s *siprecSession) send(ctx context.Context, side int, f *media.Frame) {
	if f.Event || f.CN {
		return // the server records audio only
	}
	cp := media.NewFrame(f.Format, len(f.Payload))
	copy(cp.Payload, f.Payload)
	cp.Seq, cp.Timestamp, cp.Marker = f.Seq, f.Timestamp, f.Marker
	g711.ConvertFrame(cp, s.codec[side])
	s.mu[side].Lock()
	defer s.mu[side].Unlock()
	_ = s.rtp[side].WriteFrame(ctx, cp) // a lost copy does not stop the call
}

// siprecTap is an endpoint that copies the frames that it reads to a
// recording session.
type siprecTap struct {
	media.Endpoint
	s    *siprecSession
	side int
}

// ReadFrame reads a frame and sends a copy to the recording server.
func (t *siprecTap) ReadFrame(ctx context.Context) (*media.Frame, error) {
	f, err := t.Endpoint.ReadFrame(ctx)
	if err == nil {
		t.s.send(ctx, t.side, f)
	}
	return f, err
}
