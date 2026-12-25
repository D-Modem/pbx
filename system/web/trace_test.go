package web

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/D-Modem/pbx/protocol/siptrace"
	"github.com/D-Modem/pbx/system/capture"
)

// sipMessage makes a SIP message of a Call-ID.
func sipMessage(first, callID string) []byte {
	return []byte(first + "\r\nVia: SIP/2.0/UDP 192.0.2.10;branch=z9hG4bK1\r\nFrom: <sip:201@pbx>;tag=a\r\nTo: <sip:300@pbx>\r\nCall-ID: " +
		callID + "\r\nCSeq: 1 INVITE\r\nContent-Length: 0\r\n\r\n")
}

// TestTracePages checks the SIP trace, the ladder and the captures.
func TestTracePages(t *testing.T) {
	rec := siptrace.New(0, 0)
	rec.SIPTraceRead("UDP", "0.0.0.0:5060", "192.0.2.10:5060", sipMessage("INVITE sip:300@pbx SIP/2.0", "abc@phone"))
	rec.SIPTraceWrite("UDP", "0.0.0.0:5060", "192.0.2.10:5060", sipMessage("SIP/2.0 180 Ringing", "abc@phone"))
	rec.SIPTraceWrite("UDP", "0.0.0.0:5060", "198.51.100.5:5060", sipMessage("INVITE sip:300@itsp SIP/2.0", "leg2"))
	caps, err := capture.New(t.TempDir(), rec)
	if err != nil {
		t.Fatal(err)
	}
	srv, _, _, _ := testGUIWith(t, func(d *Deps) { d.SIPTrace, d.Captures = rec, caps })
	c := client(t)
	csrf := logIn(t, c, srv.URL)
	load := func(u string) string { _, _, b := get(t, c, u); return b }
	body := load(srv.URL + "/sip-trace?q=192.0.2.10")
	if !strings.Contains(body, "/sip-trace/abc@phone") || strings.Contains(body, "leg2") || !strings.Contains(body, `href="/sip-trace"`) {
		t.Errorf("trace list: %s", body)
	}
	body = load(srv.URL + "/sip-trace/abc@phone")
	for _, want := range []string{"<svg", "180 Ringing", "192.0.2.10:5060", "D-PBX", "also=leg2", "Other calls at the same time"} {
		if !strings.Contains(body, want) {
			t.Errorf("ladder has no %q", want)
		}
	}
	body = load(srv.URL + "/sip-trace/abc@phone?also=leg2")
	if !strings.Contains(body, "198.51.100.5:5060") || !strings.Contains(body, "pcap?also=leg2") {
		t.Errorf("ladder of two legs: %s", body)
	}
	r, _ := c.Get(srv.URL + "/sip-trace/abc@phone/pcap")
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || len(b) < 24+2*28 || r.Header.Get("Content-Disposition") == "" {
		t.Errorf("pcap: %d, %d bytes", r.StatusCode, len(b))
	}
	if r, _ := c.Get(srv.URL + "/sip-trace/nothing"); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown Call-ID: %d", r.StatusCode)
	}
	// Start a capture, stop it, download it.
	if !strings.Contains(load(srv.URL+"/captures?call_id=abc@phone"), `name="call_id" value="abc@phone"`) {
		t.Error("the form has no Call-ID")
	}
	r, _ = c.PostForm(srv.URL+"/captures", url.Values{"csrf": {csrf}, "call_id": {"abc@phone"}, "minutes": {"5"}, "mb": {"10"}})
	r.Body.Close()
	list := caps.List()
	if len(list) != 1 || !list[0].Running || list[0].Packets != 2 || list[0].By == "" {
		t.Fatalf("captures = %+v", list)
	}
	r, _ = c.PostForm(srv.URL+"/captures", url.Values{"csrf": {csrf}, "addr": {"pbx.example.com"}})
	r.Body.Close()
	if loc := r.Header.Get("Location"); !strings.Contains(loc, "error=") || !strings.Contains(load(srv.URL+loc), "not an IP address") {
		t.Errorf("a bad address is accepted: %s", loc)
	}
	r, _ = c.PostForm(srv.URL+"/captures/"+list[0].ID+"/stop", url.Values{"csrf": {csrf}})
	r.Body.Close()
	r, _ = c.Get(srv.URL + "/captures/" + list[0].ID + ".pcap")
	b, _ = io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || len(b) < 24 {
		t.Errorf("capture pcap: %d", r.StatusCode)
	}
	if r, _ := c.Get(srv.URL + "/captures/" + list[0].ID + ".wav"); r.StatusCode != http.StatusNotFound {
		t.Errorf("a capture with no audio: %d", r.StatusCode)
	}
	if body := load(srv.URL + "/captures"); !strings.Contains(body, "Stopped: stopped") || !strings.Contains(body, "call abc@phone") {
		t.Errorf("captures page: %s", body)
	}
	r, _ = c.PostForm(srv.URL+"/captures/"+list[0].ID+"/delete", url.Values{"csrf": {csrf}})
	r.Body.Close()
	if len(caps.List()) != 0 {
		t.Error("the capture is not deleted")
	}
}
