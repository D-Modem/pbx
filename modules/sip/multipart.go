package sip

import (
	"bytes"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"

	"github.com/emiago/sipgo/sip"
)

// mimePart is one part of a multipart body.
type mimePart struct {
	header textproto.MIMEHeader // Content-Type and the other headers of the part
	data   []byte
}

// multipartBody returns a multipart/mixed body and its Content-Type.
//
//   - boundary: the boundary; it must not be in the data.
func multipartBody(boundary string, parts ...mimePart) ([]byte, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.SetBoundary(boundary)
	for _, p := range parts {
		pw, _ := w.CreatePart(p.header)
		pw.Write(p.data)
	}
	w.Close()
	return buf.Bytes(), "multipart/mixed;boundary=" + boundary
}

// bodyPart returns the first part of a multipart body with the media
// type ctype, or nil.
func bodyPart(body []byte, boundary, ctype string) []byte {
	if boundary == "" {
		return nil
	}
	r := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		p, err := r.NextPart()
		if err != nil {
			return nil
		}
		if mt, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); strings.EqualFold(mt, ctype) {
			var b bytes.Buffer
			_, _ = b.ReadFrom(p)
			return b.Bytes()
		}
	}
}

// sdpPart returns the application/sdp part of a multipart body, or nil.
func sdpPart(body []byte, boundary string) []byte { return bodyPart(body, boundary, "application/sdp") }

// message is a SIP request or response.
type message interface {
	GetHeader(name string) sip.Header
	Body() []byte
}

// messageBody returns the SDP of a request or a response, and the
// boundary when the body is multipart ("" if not). The SDP is nil when
// a multipart body has no SDP.
func messageBody(m message) ([]byte, string) {
	ct := m.GetHeader("Content-Type")
	if ct == nil {
		return m.Body(), ""
	}
	mt, params, err := mime.ParseMediaType(ct.Value())
	if err != nil || !strings.HasPrefix(mt, "multipart/") {
		return m.Body(), ""
	}
	return sdpPart(m.Body(), params["boundary"]), params["boundary"]
}
