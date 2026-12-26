package isdn

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/D-Modem/pbx/media"
	"github.com/D-Modem/pbx/module"
	"github.com/D-Modem/pbx/protocol/isdn/q931"
	"github.com/D-Modem/pbx/protocol/isdn/rose"
)

// monitor is a test network that offers CCBS-T on each first call,
// accepts the request, and tells that the called user is free when free
// closes.
type monitor struct {
	requests chan rose.CCRequest
	free     chan struct{}
	recalls  chan *q931.Call
	links    chan *q931.Call
}

// incoming takes a call or a REGISTER of the user side.
func (m *monitor) incoming(call *q931.Call) {
	switch {
	case call.Register:
		c, ok := rose.Find(call.Setup.Facility, rose.Invoke, rose.CCBSTRequest)
		if !ok {
			call.Release(69)
			return
		}
		r, _ := rose.ParseCCRequest(c.Arg)
		m.requests <- r
		call.SendFacility(rose.Facility(rose.Component{Kind: rose.Result, InvokeID: c.InvokeID, Code: rose.CCBSTRequest, Arg: rose.RetentionResult(false)}))
		m.links <- call
		<-m.free
		call.SendFacility(rose.Facility(rose.Component{Kind: rose.Invoke, InvokeID: 9, Code: rose.CCBSTRemoteUserFree}))
	case call.Setup.Facility != nil:
		if _, ok := rose.Find(call.Setup.Facility, rose.Invoke, rose.CCBSTCall); ok {
			m.recalls <- call
			call.Answer()
			return
		}
		call.Release(100)
	default:
		call.ReleaseFacility(17, rose.Facility(rose.Component{Kind: rose.Invoke, InvokeID: 1, Code: rose.CCBSTAvailable}))
	}
}

// TestCCBST checks call completion on a primary rate line: the network
// offers CCBS-T in the DISCONNECT of a busy call, the user side sends
// the request in a REGISTER, the network tells that the called user is
// free, and the recall SETUP has CCBS-T-Call.
func TestCCBST(t *testing.T) {
	w := newWire()
	user, _ := start(t, SpanConfig{Name: "telco", Channel: 1, CallCompletion: true}, end{w, 0})
	m := &monitor{requests: make(chan rose.CCRequest, 1), free: make(chan struct{}), recalls: make(chan *q931.Call, 1), links: make(chan *q931.Call, 1)}
	startNetwork(t, end{w, 1}, m.incoming)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var de *module.DialError
	for {
		_, err := user.Dial(ctx, "isdn:+15551000@telco", module.DialOptions{From: "200"})
		if errors.As(err, &de) && de.Cause == 17 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond) // the data link is not up yet
	}
	if de.Completion == nil || de.Completion.NoAnswer() {
		t.Fatalf("no CCBS offer: %+v", de)
	}
	done := make(chan error, 1)
	go func() { done <- de.Completion.Wait(ctx) }()
	if r := <-m.requests; r.Destination != "+15551000" || r.Originating != "200" || len(r.Bearer) < 3 || r.Bearer[0] != q931.IEBearer {
		t.Fatalf("request %+v", r)
	}
	link := <-m.links
	select {
	case err := <-done:
		t.Fatalf("Wait returned before the user was free: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(m.free)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	leg, err := de.Completion.Recall(ctx, []media.Format{media.G711a20})
	if err != nil {
		t.Fatal(err)
	}
	<-m.recalls
	de.Completion.Cancel()
	select {
	case <-link.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the link was not released")
	}
	leg.Hangup(ctx, 16)
}

// TestCCBSTNotOffered checks that a span with no call_completion gives
// no offer.
func TestCCBSTNotOffered(t *testing.T) {
	fac := rose.Facility(rose.Component{Kind: rose.Invoke, InvokeID: 1, Code: rose.CCBSTAvailable})
	c := &Channel{}
	if c.completion(&span{}, q931.Setup{}, fac, false) != nil {
		t.Error("an offer on a span with no call_completion")
	}
	if c.completion(&span{cfg: SpanConfig{CallCompletion: true}}, q931.Setup{}, []byte{0x91}, false) != nil {
		t.Error("an offer with no CCBS-T-Available")
	}
}

// startNetwork starts the network side of a primary rate line whose
// calls go to a test function, and not to a router. It returns the call
// control of the line.
func startNetwork(t *testing.T, e end, incoming func(*q931.Call)) *q931.Span {
	t.Helper()
	c, err := newChannel(Config{Spans: []SpanConfig{{Name: "net", Side: "network", Channel: 1}}}, nil, map[string]line{"net": e})
	if err != nil {
		t.Fatal(err)
	}
	s := c.spans[0]
	chans, _ := parseRanges("1-15,17-31")
	s.q931 = q931.NewSpan(q931.Config{Network: true, PRI: true, Channels: chans}, s.dl, incoming)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Receive(ctx, nil); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s.q931
}
