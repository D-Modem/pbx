package rose

import (
	"bytes"
	"testing"
)

// TestOID checks the encoding of the operation codes against the known
// octets of CCBS-T-Available: 0.4.0.359.2.6.
func TestOID(t *testing.T) {
	if want := []byte{0x04, 0x00, 0x82, 0x67, 0x02, 0x06}; !bytes.Equal([]byte(CCBSTAvailable.Global), want) {
		t.Fatalf("% x, want % x", CCBSTAvailable.Global, want)
	}
	if s := CCNRTRequest.String(); s != "0.4.0.1065.2.1" {
		t.Fatal(s)
	}
	if s := (Code{Local: 7}).String(); s != "7" {
		t.Fatal(s)
	}
}

// TestInt checks the INTEGER encoding at the edges of the octets.
func TestInt(t *testing.T) {
	for _, n := range []int{0, 1, 127, 128, 255, 256, -1, -128, -129, 32767, -32768} {
		if got := parseInt(appendInt(nil, n)); got != n {
			t.Errorf("%d: got %d (% x)", n, got, appendInt(nil, n))
		}
	}
	if !bytes.Equal(appendInt(nil, 128), []byte{0x00, 0x80}) {
		t.Error("128 needs a leading zero")
	}
}

// TestFacilityRoundTrip encodes and reads each kind of component.
func TestFacilityRoundTrip(t *testing.T) {
	req := CCRequest{Destination: "+15551000", Bearer: []byte{0x04, 0x03, 0x80, 0x90, 0xa3}, Retention: true, Originating: "200"}
	fac := Facility(
		Component{Kind: Invoke, InvokeID: 1, Code: CCBSTRequest, Arg: req.Append(nil)},
		Component{Kind: Result, InvokeID: 1, Code: CCBSTRequest, Arg: RetentionResult(true)},
		Component{Kind: Error, InvokeID: -2, Code: ShortTermDenial},
		Component{Kind: Invoke, InvokeID: 300, Code: CCBSTRemoteUserFree},
		Component{Kind: Result, InvokeID: 4},
	)
	cs, err := ParseFacility(fac)
	if err != nil || len(cs) != 5 {
		t.Fatalf("%v %+v", err, cs)
	}
	got, err := ParseCCRequest(cs[0].Arg)
	if err != nil || got.Destination != req.Destination || got.Originating != "200" || !got.Retention || !bytes.Equal(got.Bearer, req.Bearer) {
		t.Fatalf("request %+v %v", got, err)
	}
	if cs[1].Code != CCBSTRequest || !bytes.Equal(cs[1].Arg, RetentionResult(true)) {
		t.Fatalf("result %+v", cs[1])
	}
	if cs[2].InvokeID != -2 || cs[2].Code != ShortTermDenial {
		t.Fatalf("error %+v", cs[2])
	}
	if c, ok := Find(fac, Invoke, CCBSTRemoteUserFree); !ok || c.InvokeID != 300 || c.Arg != nil {
		t.Fatalf("find %+v", c)
	}
	if c, ok := FindID(fac, 4); !ok || c.Kind != Result {
		t.Fatalf("find ID %+v", c)
	}
	if _, ok := Find(fac, Invoke, CCBSTCall); ok {
		t.Fatal("found an operation that is not there")
	}
}

// TestParseErrors checks that bad elements give errors and no panic.
func TestParseErrors(t *testing.T) {
	good := Facility(Component{Kind: Invoke, InvokeID: 1, Code: CCBSTAvailable})
	for i := range good {
		ParseFacility(good[:i]) // must not panic
	}
	for _, b := range [][]byte{nil, {0x92}, {0x91, 0xa1, 0x05, 0x02}, {0x91, 0xa1, 0x80}, {0x91, 0xa1, 0x02, 0x04, 0x00}} {
		if _, err := ParseFacility(b); err == nil {
			t.Errorf("% x: no error", b)
		}
	}
	if _, err := ParseCCRequest([]byte{0x30, 0x02, 0x30, 0x00}); err == nil {
		t.Error("an empty address")
	}
}

// FuzzParseFacility checks that no input makes the parser panic.
func FuzzParseFacility(f *testing.F) {
	f.Add(Facility(Component{Kind: Invoke, InvokeID: 1, Code: CCBSTRequest, Arg: CCRequest{Destination: "+1", Bearer: []byte{4, 1, 0x80}}.Append(nil)}))
	f.Fuzz(func(t *testing.T, b []byte) {
		cs, err := ParseFacility(b)
		if err != nil {
			return
		}
		for _, c := range cs {
			ParseCCRequest(c.Arg)
			ParseName(c.Arg)
			ParseMWI(c.Arg)
			ParseDiversion(c.Arg)
		}
	})
}

// BenchmarkParseFacility measures the read of a CCBS-T-Request
// facility element, as the network side reads it.
func BenchmarkParseFacility(b *testing.B) {
	fac := Facility(Component{Kind: Invoke, InvokeID: 1, Code: CCBSTRequest,
		Arg: CCRequest{Destination: "+15551000", Bearer: []byte{4, 3, 0x80, 0x90, 0xa3}, Originating: "200"}.Append(nil)})
	b.ReportAllocs()
	for b.Loop() {
		c, _ := Find(fac, Invoke, CCBSTRequest)
		ParseCCRequest(c.Arg)
	}
}
