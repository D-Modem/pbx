package rose

import (
	"bytes"
	"strings"
	"testing"
)

func TestQSIGFacility(t *testing.T) {
	fac := QSIGFacility(Component{Kind: Invoke, InvokeID: 7, Code: CallingName, Arg: Name{Text: "Zoë Smith"}.Append(nil)})
	// The header of libpri and of most PBXs: 9f aa 06 80 01 00 82 01 00 8b 01 00.
	if want := []byte{0x9f, 0xaa, 0x06, 0x80, 0x01, 0x00, 0x82, 0x01, 0x00, 0x8b, 0x01, 0x00, 0xa1}; !bytes.HasPrefix(fac, want) {
		t.Fatalf("% x", fac)
	}
	c, ok := Find(fac, Invoke, CallingName)
	if !ok || c.InvokeID != 7 {
		t.Fatalf("%+v", c)
	}
	n, err := ParseName(c.Arg)
	if err != nil || n.Text != "Zoë Smith" || n.Restricted {
		t.Fatalf("%+v %v", n, err)
	}
	if !bytes.Contains(c.Arg, []byte{'Z', 'o', 0xeb}) {
		t.Errorf("not ISO 8859-1: % x", c.Arg)
	}
}

func TestName(t *testing.T) {
	for _, n := range []Name{{Text: "Front desk"}, {Text: "Ops", Restricted: true}, {Restricted: true}, {}} {
		got, err := ParseName(n.Append(nil))
		if err != nil || got != n {
			t.Errorf("%+v: %+v %v", n, got, err)
		}
	}
	// An extended name: the octets, then the character set.
	if n, err := ParseName([]byte{0xa1, 0x07, 0x04, 0x02, 'H', 'i', 0x02, 0x01, 0x01}); err != nil || n.Text != "Hi" {
		t.Errorf("extended: %+v %v", n, err)
	}
	if n := (Name{Text: strings.Repeat("a", 60) + "→"}).Append(nil); len(n) != 2+maxName {
		t.Errorf("long name: %d octets", len(n))
	}
	if b := (Name{Text: "a→b"}).Append(nil); !bytes.Equal(b[2:], []byte("a?b")) {
		t.Errorf("% x", b)
	}
	for _, bad := range [][]byte{nil, {0x81, 0x00}, {0xa1, 0x02, 0x02, 0x00}} {
		if _, err := ParseName(bad); err == nil {
			t.Errorf("% x: no error", bad)
		}
	}
}

func TestDiversion(t *testing.T) {
	for _, d := range []Diversion{
		{Counter: 1, Reason: DivertCFB, Diverting: "4201", Name: Name{Text: "Front desk"}},
		{Counter: 2, Reason: DivertCFU, Diverting: "+15551000", Original: "4300"},
		{Counter: 1, Reason: DivertCFNR},
	} {
		b := d.Append(nil)
		got, err := ParseDiversion(b)
		if err != nil || got != d {
			t.Errorf("%+v: %+v %v (% x)", d, got, err, b)
		}
	}
	// A restricted diverting number ([1] { [1] NULL }) reads as "".
	b := []byte{0x30, 0x0a, 0x02, 0x01, 0x01, 0x0a, 0x01, 0x03, 0xa1, 0x02, 0x81, 0x00}
	if d, err := ParseDiversion(b); err != nil || d.Diverting != "" || d.Reason != DivertCFNR {
		t.Errorf("restricted: %+v %v", d, err)
	}
	for _, bad := range [][]byte{{0x30, 0x00}, {0x30, 0x03, 0x02, 0x01, 0x01}, {0x31, 0x00}} {
		if _, err := ParseDiversion(bad); err == nil {
			t.Errorf("% x: no error", bad)
		}
	}
}

func TestMWI(t *testing.T) {
	for _, m := range []MWI{{User: "4201", Count: 3}, {User: "+15551000", Count: -1}} {
		b := m.Append(nil)
		got, err := ParseMWI(b)
		if err != nil || got != m {
			t.Errorf("%+v: %+v %v (% x)", m, got, err, b)
		}
	}
	// From libpri: SEQUENCE { unknownPartyNumber "201", speech(1) }.
	if m, err := ParseMWI([]byte{0x30, 0x08, 0x80, 0x03, '2', '0', '1', 0x0a, 0x01, 0x01}); err != nil || m.User != "201" || m.Count != -1 {
		t.Errorf("%+v %v", m, err)
	}
	// A private number: [5] { localNumber(6), "4201" }.
	if m, err := ParseMWI([]byte{0x30, 0x0e, 0xa5, 0x09, 0x0a, 0x01, 0x06, 0x12, 0x04, '4', '2', '0', '1', 0x0a, 0x01, 0x01}); err != nil || m.User != "4201" {
		t.Errorf("private: %+v %v", m, err)
	}
	if _, err := ParseMWI([]byte{0x30, 0x00}); err == nil {
		t.Error("no user")
	}
}
