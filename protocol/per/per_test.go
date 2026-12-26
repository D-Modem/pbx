package per

import (
	"bytes"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// sample is a type with most of the ASN.1 forms.
type sample struct {
	_      struct{} `per:"ext"`
	Small  int      `per:"lb=0,ub=7"`
	Octet  int      `per:"lb=0,ub=255"`
	Word   int      `per:"lb=1,ub=65535"`
	Big    int64    `per:"lb=0,ub=4294967295"`
	Semi   int      `per:"lb=1"`
	Any    int      `per:"opt"`
	Flag   bool
	Name   string `per:"lb=1,ub=128,bmp"`
	Digits string `per:"lb=1,ub=128,alpha=dialed"`
	Text   string `per:"opt"`
	Fixed  []byte `per:"lb=4,ub=4"`
	Two    []byte `per:"lb=2,ub=2"`
	Data   []byte `per:"opt"`
	OID    asn1.ObjectIdentifier
	List   []int `per:"lb=0,ub=3,e.lb=0,e.ub=15"`
	Pick   *pick `per:"opt"`
	Choice int   `per:"choice=3,ext"`
	Enum   int   `per:"enum=4,ext"`
	Added  *int  `per:"add,lb=0,ub=1023"`
	Later  bool  `per:"add"`
}

// pick is a CHOICE with an extension alternative.
type pick struct {
	_     struct{} `per:"choice,ext"`
	A     *int     `per:"lb=0,ub=3"`
	B     *string
	Extra *[]byte `per:"add"`
}

// TestRoundTrip encodes and decodes values with edge cases.
func TestRoundTrip(t *testing.T) {
	ten, n := 3, 1000
	extra := []byte{1, 2, 3}
	b := "bee"
	for _, v := range []sample{
		{Small: 7, Octet: 255, Word: 65535, Big: 4294967295, Semi: 1, Flag: true, Name: "Zoë", Digits: "#*,09",
			Fixed: []byte{1, 2, 3, 4}, Two: []byte{9, 8}, OID: asn1.ObjectIdentifier{0, 0, 8, 2250, 0, 4}},
		{Word: 1, Big: 70000, Semi: 100000, Any: -129, Text: strings.Repeat("x", 200), Name: strings.Repeat("n", 128),
			Digits: "1", Fixed: make([]byte, 4), Two: make([]byte, 2), Data: make([]byte, 300),
			OID: asn1.ObjectIdentifier{2, 999, 3}, List: []int{0, 15, 3}, Pick: &pick{A: &ten}, Choice: 5, Enum: 9,
			Added: &n, Later: true},
		{Word: 2, Semi: 2, Name: "a", Digits: "2", Fixed: make([]byte, 4), Two: make([]byte, 2),
			OID: asn1.ObjectIdentifier{1, 2}, Pick: &pick{Extra: &extra}, Choice: 2, Enum: 3},
		{Word: 2, Semi: 2, Name: "a", Digits: "2", Fixed: make([]byte, 4), Two: make([]byte, 2),
			OID: asn1.ObjectIdentifier{1, 2}, Pick: &pick{B: &b}, Later: true},
	} {
		enc, err := Marshal(&v)
		if err != nil {
			t.Fatal(err)
		}
		var got sample
		if err := Unmarshal(enc, &got); err != nil {
			t.Fatalf("%x: %v", enc, err)
		}
		if !reflect.DeepEqual(normal(v), normal(got)) {
			t.Errorf("round trip:\n got %+v\nwant %+v", got, v)
		}
	}
}

// normal makes nil and empty slices the same, for DeepEqual.
func normal(s sample) sample {
	if len(s.List) == 0 {
		s.List = nil
	}
	return s
}

// TestKnown checks encodings from X.691 rules that are easy to get
// wrong.
func TestKnown(t *testing.T) {
	type small struct {
		V int `per:"lb=0,ub=4294967295"`
	}
	type dialed struct {
		D string `per:"lb=1,ub=128,alpha=dialed"`
	}
	type semi struct {
		V int `per:"lb=0"`
	}
	for _, c := range []struct {
		v    any
		want string
	}{
		// 4 octets of range: a 2-bit length of octets, aligned
		// octets.
		{&small{V: 256}, "400100"},
		// 13 characters: 4 bits each, as indexes ('#' is 0, '0' is
		// 3). The length 1..128 takes 7 bits.
		{&dialed{D: "60"}, "02" + "93"},
		{&semi{V: 128}, "0180"},
	} {
		got, err := Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if hex.EncodeToString(got) != c.want {
			t.Errorf("%+v: got %x, want %s", c.v, got, c.want)
		}
	}
}

// TestErrors checks that bad values and short input give errors.
func TestErrors(t *testing.T) {
	type bounded struct {
		V int    `per:"lb=1,ub=3"`
		S string `per:"lb=1,ub=4,alpha=dialed"`
	}
	for _, v := range []bounded{{V: 4, S: "1"}, {V: 1, S: ""}, {V: 1, S: "12345"}, {V: 1, S: "a"}} {
		if _, err := Marshal(&v); err == nil {
			t.Errorf("no error for %+v", v)
		}
	}
	enc, _ := Marshal(&sample{Word: 1, Semi: 1, Name: "a", Digits: "1", Fixed: make([]byte, 4), Two: make([]byte, 2),
		OID: asn1.ObjectIdentifier{1, 2}})
	for i := range len(enc) {
		var s sample
		if err := Unmarshal(enc[:i], &s); err == nil {
			t.Errorf("no error for %d of %d octets", i, len(enc))
		}
	}
	type hugeSize struct {
		B []byte `per:"ub=4294967296"`
	}
	if _, err := Marshal(&hugeSize{B: []byte{1}}); !errors.Is(err, ErrRange) {
		t.Errorf("got %v for a size bound past 32 bits", err)
	}
	type withUnsupported struct {
		A int `per:"lb=0,ub=255"`
		U *Unsupported
	}
	var w withUnsupported
	if err := Unmarshal([]byte{7}, &w); !errors.Is(err, ErrUnsupported) || w.A != 7 {
		t.Errorf("got %v %+v", err, w)
	}
}

// TestUnknownAdditions checks that a decoder skips additions that its
// type does not have.
func TestUnknownAdditions(t *testing.T) {
	type v2 struct {
		_ struct{} `per:"ext"`
		A int      `per:"lb=0,ub=7"`
		B *int     `per:"add,lb=0,ub=7"`
		C *string  `per:"add"`
	}
	type v1 struct {
		_ struct{} `per:"ext"`
		A int      `per:"lb=0,ub=7"`
		B *int     `per:"add,lb=0,ub=7"`
	}
	b, c := 5, "new"
	enc, err := Marshal(&v2{A: 3, B: &b, C: &c})
	if err != nil {
		t.Fatal(err)
	}
	var old v1
	if err := Unmarshal(enc, &old); err != nil || old.A != 3 || *old.B != 5 {
		t.Fatalf("got %+v, %v", old, err)
	}
	var keep struct {
		_ struct{} `per:"ext"`
		A int      `per:"lb=0,ub=7"`
		B Open     `per:"add"`
		C Open     `per:"add"`
	}
	if err := Unmarshal(enc, &keep); err != nil {
		t.Fatal(err)
	}
	again, err := Marshal(&keep)
	if err != nil || !bytes.Equal(again, enc) {
		t.Fatalf("got %x, want %x (%v)", again, enc, err)
	}
}

// BenchmarkRoundTrip measures one encode and one decode of a value
// with most forms.
func BenchmarkRoundTrip(b *testing.B) {
	n := 1000
	v := sample{Word: 1, Big: 70000, Semi: 100000, Name: "Alice", Digits: "5551234", Fixed: make([]byte, 4),
		Two: make([]byte, 2), OID: asn1.ObjectIdentifier{0, 0, 8, 2250, 0, 4}, List: []int{1, 2}, Added: &n}
	b.ReportAllocs()
	for b.Loop() {
		enc, err := Marshal(&v)
		if err != nil {
			b.Fatal(err)
		}
		var got sample
		if err := Unmarshal(enc, &got); err != nil {
			b.Fatal(err)
		}
	}
}
