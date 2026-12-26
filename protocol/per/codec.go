package per

import (
	"encoding/asn1"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
)

// Null is the ASN.1 NULL type.
type Null struct{}

// Unsupported is a placeholder for an ASN.1 type that the Go types do
// not describe. Unmarshal stops with ErrUnsupported when it finds one.
// The values that Unmarshal decoded before it stays in the result.
type Unsupported struct{}

// ErrUnsupported is returned when the input has a value of a type that
// the Go types do not describe.
var ErrUnsupported = errors.New("per: unsupported type")

// Open holds the octets of an extension addition that the Go type
// does not describe. Marshal writes the octets again as they are.
type Open []byte

// The struct tags
//
// A struct is an ASN.1 SEQUENCE. A blank field with the tag "choice"
// makes it a CHOICE, and a blank field with the tag "ext" gives it an
// extension marker ("...") (both can be in one tag: "choice,ext"):
//
//	type AliasAddress struct {
//		_           struct{} `per:"choice,ext"`
//		DialedDigits *string `per:"lb=1,ub=128,alpha=dialed"`
//		H323ID       *string `per:"lb=1,ub=256,bmp"`
//		URLID        *string `per:"add,lb=1,ub=512"`
//	}
//
// The fields have the order of the ASN.1 components. These options are
// in the "per" tag of a field:
//
//   - opt: the component is OPTIONAL or has a DEFAULT. A nil pointer or
//     a nil slice is absent.
//   - add: the component is an extension addition. A nil pointer, a nil
//     slice or a nil Open is absent; other kinds are always present.
//   - lb=N, ub=N: the bounds of an INTEGER value or of the size of a
//     string, OCTET STRING or SEQUENCE OF. With no lb, an INTEGER has
//     no bounds. With lb and no ub, it has a lower bound only.
//   - ext: the value or size constraint has an extension marker.
//   - bmp: a string is a BMPString. Other strings are IA5String.
//   - gen: a string is a GeneralString: a length and octets.
//   - alpha=NAME: a permitted alphabet from Alphabets.
//   - enum=N: an integer is an ENUMERATED with N root values.
//   - choice=N: an integer is a CHOICE of N root NULL alternatives;
//     with ext, indexes from N up are NULL extension alternatives.
//   - e.OPTION: an option for the elements of a SEQUENCE OF, for
//     example e.lb=1.
//
// In a CHOICE, each field is a pointer, and exactly one is not nil.
//
// Other Go kinds: bool is BOOLEAN, an integer is INTEGER, []byte is
// OCTET STRING, asn1.ObjectIdentifier is OBJECT IDENTIFIER, Null is
// NULL and other slices are SEQUENCE OF.

// Alphabets has the permitted alphabets for the alpha option. Each
// string has its characters in increasing order.
var Alphabets = map[string]string{
	"dialed": "#*,0123456789",
	"signal": "!#*0123456789ABCD",
}

// opts holds the parsed tag of one field.
type opts struct {
	opt, add, ext, bmp bool
	gen                bool
	hasLB, hasUB       bool
	lb, ub             int64
	alpha              string
	enum, choice       int
	elem               *opts
}

// field is one component of a struct type.
type field struct {
	index int
	name  string
	o     opts
}

// structInfo describes a struct type.
type structInfo struct {
	choice, ext bool
	root, adds  []field
	nopt        int // optional root components of a SEQUENCE
}

var infoCache sync.Map // reflect.Type → *structInfo

var (
	typeOID  = reflect.TypeFor[asn1.ObjectIdentifier]()
	typeNull = reflect.TypeFor[Null]()
	typeOpen = reflect.TypeFor[Open]()
	typeUns  = reflect.TypeFor[Unsupported]()
)

// parseOpts parses the "per" tag of a field.
//
//   - tag: the tag value.
func parseOpts(tag string) (opts, error) {
	var o opts
	var elem []string
	for _, p := range strings.Split(tag, ",") {
		if p == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(p, "e."); ok {
			elem = append(elem, rest)
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		var err error
		switch k {
		case "opt":
			o.opt = true
		case "add":
			o.add = true
		case "ext":
			o.ext = true
		case "bmp":
			o.bmp = true
		case "gen":
			o.gen = true
		case "lb":
			o.hasLB = true
			o.lb, err = strconv.ParseInt(v, 10, 64)
		case "ub":
			o.hasUB = true
			o.ub, err = strconv.ParseInt(v, 10, 64)
		case "alpha":
			if _, ok := Alphabets[v]; !ok {
				err = fmt.Errorf("unknown alphabet %q", v)
			}
			o.alpha = Alphabets[v]
		case "enum":
			o.enum, err = strconv.Atoi(v)
		case "choice":
			o.choice, err = strconv.Atoi(v)
		default:
			err = fmt.Errorf("unknown option %q", k)
		}
		if err != nil {
			return o, err
		}
	}
	if elem != nil {
		e, err := parseOpts(strings.Join(elem, ","))
		if err != nil {
			return o, err
		}
		o.elem = &e
	}
	return o, nil
}

// infoOf gives the description of a struct type, from the cache.
//
//   - t: the struct type.
func infoOf(t reflect.Type) (*structInfo, error) {
	if v, ok := infoCache.Load(t); ok {
		return v.(*structInfo), nil
	}
	si := &structInfo{}
	for i := range t.NumField() {
		sf := t.Field(i)
		tag := sf.Tag.Get("per")
		if sf.Name == "_" {
			for _, p := range strings.Split(tag, ",") {
				si.choice = si.choice || p == "choice"
				si.ext = si.ext || p == "ext"
			}
			continue
		}
		if !sf.IsExported() {
			continue
		}
		o, err := parseOpts(tag)
		if err != nil {
			return nil, fmt.Errorf("per: %s.%s: %w", t.Name(), sf.Name, err)
		}
		f := field{index: i, name: sf.Name, o: o}
		if o.add {
			si.adds = append(si.adds, f)
			continue
		}
		si.root = append(si.root, f)
		if o.opt {
			si.nopt++
		}
	}
	infoCache.Store(t, si)
	return si, nil
}

// Marshal encodes v with the aligned Packed Encoding Rules. The
// result is a complete encoding: it has at least one octet.
//
//   - v: a struct, or a pointer to a struct.
func Marshal(v any) ([]byte, error) {
	w := &Writer{}
	if err := encode(w, reflect.ValueOf(v), opts{}); err != nil {
		return nil, err
	}
	if len(w.buf) == 0 {
		return []byte{0}, nil
	}
	return w.buf, nil
}

// Unmarshal decodes b into v. Octet strings in v can share memory
// with b.
//
//   - b: the encoding.
//   - v: a pointer to a struct.
func Unmarshal(b []byte, v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("per: Unmarshal needs a pointer")
	}
	return decode(NewReader(b), rv.Elem(), opts{})
}

// present tells if an optional or added component has a value.
//
//   - v: the field value.
func present(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice:
		return !v.IsNil()
	}
	return true
}

// encode writes one value.
//
//   - w: the writer.
//   - v: the value.
//   - o: the options of its field.
func encode(w *Writer, v reflect.Value, o opts) error {
	if v.Type() == typeOID {
		return encodeOID(w, v.Interface().(asn1.ObjectIdentifier))
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return errors.New("per: nil value")
		}
		return encode(w, v.Elem(), o)
	case reflect.Bool:
		w.Bit(v.Bool())
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return encodeInt(w, v.Int(), o)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return encodeInt(w, int64(v.Uint()), o)
	case reflect.String:
		return encodeString(w, v.String(), o)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return encodeOctets(w, v.Bytes(), o)
		}
		return encodeSeqOf(w, v, o)
	case reflect.Struct:
		switch v.Type() {
		case typeNull:
			return nil
		case typeUns:
			return ErrUnsupported
		}
		si, err := infoOf(v.Type())
		if err != nil {
			return err
		}
		if si.choice {
			return encodeChoice(w, v, si)
		}
		return encodeSeq(w, v, si)
	}
	return fmt.Errorf("per: kind %s is not supported", v.Kind())
}

// encodeInt writes an INTEGER, an ENUMERATED or a CHOICE of NULLs.
//
//   - w: the writer.
//   - n: the value.
//   - o: the options of its field.
func encodeInt(w *Writer, n int64, o opts) error {
	if o.enum > 0 || o.choice > 0 {
		root := int64(max(o.enum, o.choice))
		if o.ext {
			w.Bit(n >= root)
			if n >= root {
				putSmall(w, int(n-root))
				if o.choice > 0 {
					return putOpen(w, nil)
				}
				return nil
			}
		}
		return putConstrained(w, n, 0, root-1)
	}
	if o.ext {
		in := (!o.hasLB || n >= o.lb) && (!o.hasUB || n <= o.ub)
		w.Bit(!in)
		if !in {
			putUnconstrained(w, n)
			return nil
		}
	}
	switch {
	case o.hasLB && o.hasUB:
		return putConstrained(w, n, o.lb, o.ub)
	case o.hasLB:
		return putSemi(w, n, o.lb)
	}
	putUnconstrained(w, n)
	return nil
}

// sizeBounds returns the bounds of a size as int, and -1 for no upper
// bound. A size bound must be from 0 to math.MaxInt32.
//
//   - o: the options of the field.
func sizeBounds(o opts) (lb, ub int, err error) {
	if o.lb < 0 || o.lb > math.MaxInt32 {
		return 0, 0, ErrRange
	}
	lb, ub = int(o.lb), -1
	if o.hasUB {
		if o.ub < o.lb || o.ub > math.MaxInt32 {
			return 0, 0, ErrRange
		}
		ub = int(o.ub)
	}
	return lb, ub, nil
}

// putSize writes the extension bit and the length of a sized value.
//
//   - w: the writer.
//   - n: the size.
//   - o: the options of its field.
func putSize(w *Writer, n int, o opts) error {
	lb, ub, err := sizeBounds(o)
	if err != nil {
		return err
	}
	if o.ext {
		out := n < lb || (ub >= 0 && n > ub)
		w.Bit(out)
		if out {
			return putLength(w, n, 0, -1)
		}
	}
	if n < lb || (ub >= 0 && n > ub) {
		return ErrRange
	}
	if lb == ub {
		return nil
	}
	return putLength(w, n, lb, ub)
}

// getSize reads the extension bit and the length of a sized value.
//
//   - r: the reader.
//   - o: the options of its field.
//
// The second result tells if the size is in the root constraint.
func getSize(r *Reader, o opts) (int, bool, error) {
	lb, ub, err := sizeBounds(o)
	if err != nil {
		return 0, false, err
	}
	if o.ext {
		out, err := r.Bit()
		if err != nil {
			return 0, false, err
		}
		if out {
			n, err := getLength(r, 0, -1)
			return n, false, err
		}
	}
	if lb == ub {
		return lb, true, nil
	}
	n, err := getLength(r, lb, ub)
	return n, true, err
}

// encodeOctets writes an OCTET STRING.
//
//   - w: the writer.
//   - b: the octets.
//   - o: the options of its field.
func encodeOctets(w *Writer, b []byte, o opts) error {
	if err := putSize(w, len(b), o); err != nil {
		return err
	}
	fixed := o.hasUB && o.lb == o.ub && !o.ext
	if fixed && len(b) <= 2 {
		for _, c := range b {
			w.Bits(uint64(c), 8)
		}
		return nil
	}
	w.Octets(b)
	return nil
}

// charBits gives the bits for one character, and tells if the
// characters are sent as indexes into the alphabet.
//
//   - o: the options of the field.
func charBits(o opts) (int, bool) {
	if o.bmp {
		return 16, false
	}
	if o.alpha == "" {
		return 8, false
	}
	b := bitLen(uint64(len(o.alpha) - 1))
	// The aligned variant rounds up to a power of 2.
	for _, p := range []int{1, 2, 4, 8, 16} {
		if b <= p {
			b = p
			break
		}
	}
	return b, int(o.alpha[len(o.alpha)-1]) >= 1<<b
}

// alignString tells if the characters of a string start on an octet.
//
//   - o: the options of the field.
//   - b: the bits for one character.
func alignString(o opts, b int) bool {
	return !o.hasUB || o.ub*int64(b) > 16
}

// encodeString writes an IA5String or a BMPString.
//
//   - w: the writer.
//   - s: the string.
//   - o: the options of its field.
func encodeString(w *Writer, s string, o opts) error {
	if o.gen {
		return encodeOctets(w, []byte(s), o)
	}
	var chars []rune
	if o.bmp {
		for _, c := range utf16.Encode([]rune(s)) {
			chars = append(chars, rune(c))
		}
	} else {
		chars = []rune(s)
	}
	if err := putSize(w, len(chars), o); err != nil {
		return err
	}
	b, index := charBits(o)
	if alignString(o, b) {
		w.Align()
	}
	for _, c := range chars {
		if o.alpha != "" {
			i := strings.IndexRune(o.alpha, c)
			if i < 0 {
				return fmt.Errorf("per: character %q is not permitted", c)
			}
			if index {
				c = rune(i)
			}
		} else if !o.bmp && c > 0x7f {
			return fmt.Errorf("per: character %q is not IA5", c)
		}
		w.Bits(uint64(c), b)
	}
	return nil
}

// encodeOID writes an OBJECT IDENTIFIER.
//
//   - w: the writer.
//   - oid: the value, with at least 2 arcs.
func encodeOID(w *Writer, oid asn1.ObjectIdentifier) error {
	if len(oid) < 2 {
		return errors.New("per: object identifier is too short")
	}
	var b []byte
	b = appendArc(b, oid[0]*40+oid[1])
	for _, a := range oid[2:] {
		b = appendArc(b, a)
	}
	if err := putLength(w, len(b), 0, -1); err != nil {
		return err
	}
	w.Octets(b)
	return nil
}

// appendArc appends one arc of an object identifier, base 128.
//
//   - b: the buffer.
//   - a: the arc.
func appendArc(b []byte, a int) []byte {
	n := 1
	for v := a >> 7; v > 0; v >>= 7 {
		n++
	}
	for i := n - 1; i >= 0; i-- {
		c := byte(a>>(7*i)) & 0x7f
		if i > 0 {
			c |= 0x80
		}
		b = append(b, c)
	}
	return b
}

// encodeSeqOf writes a SEQUENCE OF.
//
//   - w: the writer.
//   - v: the slice.
//   - o: the options of its field.
func encodeSeqOf(w *Writer, v reflect.Value, o opts) error {
	if err := putSize(w, v.Len(), o); err != nil {
		return err
	}
	var eo opts
	if o.elem != nil {
		eo = *o.elem
	}
	for i := range v.Len() {
		if err := encode(w, v.Index(i), eo); err != nil {
			return err
		}
	}
	return nil
}

// complete gives the complete encoding of a value, for an open type.
//
//   - v: the value.
//   - o: the options of its field.
func complete(v reflect.Value, o opts) ([]byte, error) {
	if v.Type() == typeOpen {
		return v.Bytes(), nil
	}
	sub := &Writer{}
	if err := encode(sub, v, o); err != nil {
		return nil, err
	}
	return sub.buf, nil
}

// encodeChoice writes a CHOICE.
//
//   - w: the writer.
//   - v: the struct value.
//   - si: the description of its type.
func encodeChoice(w *Writer, v reflect.Value, si *structInfo) error {
	for i, f := range si.root {
		fv := v.Field(f.index)
		if fv.IsNil() {
			continue
		}
		if si.ext {
			w.Bit(false)
		}
		if err := putConstrained(w, int64(i), 0, int64(len(si.root)-1)); err != nil {
			return err
		}
		return encode(w, fv, f.o)
	}
	for i, f := range si.adds {
		fv := v.Field(f.index)
		if fv.IsNil() {
			continue
		}
		w.Bit(true)
		putSmall(w, i)
		b, err := complete(fv, f.o)
		if err != nil {
			return err
		}
		return putOpen(w, b)
	}
	return fmt.Errorf("per: %s has no alternative", v.Type().Name())
}

// encodeSeq writes a SEQUENCE.
//
//   - w: the writer.
//   - v: the struct value.
//   - si: the description of its type.
func encodeSeq(w *Writer, v reflect.Value, si *structInfo) error {
	last := -1
	for i, f := range si.adds {
		if present(v.Field(f.index)) {
			last = i
		}
	}
	if si.ext {
		w.Bit(last >= 0)
	}
	for _, f := range si.root {
		if f.o.opt {
			w.Bit(present(v.Field(f.index)))
		}
	}
	for _, f := range si.root {
		fv := v.Field(f.index)
		if f.o.opt && !present(fv) {
			continue
		}
		if err := encode(w, fv, f.o); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if last < 0 {
		return nil
	}
	n := last + 1
	putSmall(w, n-1)
	for _, f := range si.adds[:n] {
		w.Bit(present(v.Field(f.index)))
	}
	for _, f := range si.adds[:n] {
		fv := v.Field(f.index)
		if !present(fv) {
			continue
		}
		b, err := complete(fv, f.o)
		if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
		if err := putOpen(w, b); err != nil {
			return err
		}
	}
	return nil
}

// decode reads one value.
//
//   - r: the reader.
//   - v: the value to set; it is settable.
//   - o: the options of its field.
func decode(r *Reader, v reflect.Value, o opts) error {
	if v.Type() == typeOID {
		oid, err := decodeOID(r)
		v.Set(reflect.ValueOf(oid))
		return err
	}
	switch v.Kind() {
	case reflect.Pointer:
		// Set the pointer first: after ErrUnsupported, the result
		// keeps the part that was decoded.
		p := reflect.New(v.Type().Elem())
		v.Set(p)
		return decode(r, p.Elem(), o)
	case reflect.Bool:
		b, err := r.Bit()
		v.SetBool(b)
		return err
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := decodeInt(r, o)
		v.SetInt(n)
		return err
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := decodeInt(r, o)
		v.SetUint(uint64(n))
		return err
	case reflect.String:
		s, err := decodeString(r, o)
		v.SetString(s)
		return err
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			b, err := decodeOctets(r, o)
			v.SetBytes(b)
			return err
		}
		return decodeSeqOf(r, v, o)
	case reflect.Struct:
		switch v.Type() {
		case typeNull:
			return nil
		case typeUns:
			return ErrUnsupported
		}
		si, err := infoOf(v.Type())
		if err != nil {
			return err
		}
		if si.choice {
			return decodeChoice(r, v, si)
		}
		return decodeSeq(r, v, si)
	}
	return fmt.Errorf("per: kind %s is not supported", v.Kind())
}

// decodeInt reads an INTEGER, an ENUMERATED or a CHOICE of NULLs.
//
//   - r: the reader.
//   - o: the options of its field.
func decodeInt(r *Reader, o opts) (int64, error) {
	if o.enum > 0 || o.choice > 0 {
		root := int64(max(o.enum, o.choice))
		if o.ext {
			out, err := r.Bit()
			if err != nil {
				return 0, err
			}
			if out {
				i, err := getSmall(r)
				if err == nil && o.choice > 0 {
					_, err = getOpen(r)
				}
				return root + int64(i), err
			}
		}
		return getConstrained(r, 0, root-1)
	}
	if o.ext {
		out, err := r.Bit()
		if err != nil {
			return 0, err
		}
		if out {
			return getUnconstrained(r)
		}
	}
	switch {
	case o.hasLB && o.hasUB:
		return getConstrained(r, o.lb, o.ub)
	case o.hasLB:
		return getSemi(r, o.lb)
	}
	return getUnconstrained(r)
}

// decodeOctets reads an OCTET STRING.
//
//   - r: the reader.
//   - o: the options of its field.
func decodeOctets(r *Reader, o opts) ([]byte, error) {
	n, root, err := getSize(r, o)
	if err != nil {
		return nil, err
	}
	if root && o.hasUB && o.lb == o.ub && n <= 2 {
		b := make([]byte, n)
		for i := range b {
			c, err := r.Bits(8)
			if err != nil {
				return nil, err
			}
			b[i] = byte(c)
		}
		return b, nil
	}
	return r.Octets(n)
}

// decodeString reads an IA5String or a BMPString.
//
//   - r: the reader.
//   - o: the options of its field.
func decodeString(r *Reader, o opts) (string, error) {
	if o.gen {
		b, err := decodeOctets(r, o)
		return string(b), err
	}
	n, _, err := getSize(r, o)
	if err != nil {
		return "", err
	}
	b, index := charBits(o)
	if alignString(o, b) {
		r.Align()
	}
	chars := make([]uint16, n)
	for i := range chars {
		c, err := r.Bits(b)
		if err != nil {
			return "", err
		}
		if index {
			if int(c) >= len(o.alpha) {
				return "", ErrRange
			}
			c = uint64(o.alpha[c])
		}
		chars[i] = uint16(c)
	}
	return string(utf16.Decode(chars)), nil
}

// decodeOID reads an OBJECT IDENTIFIER.
//
//   - r: the reader.
func decodeOID(r *Reader) (asn1.ObjectIdentifier, error) {
	n, err := getLength(r, 0, -1)
	if err != nil {
		return nil, err
	}
	b, err := r.Octets(n)
	if err != nil {
		return nil, err
	}
	var oid asn1.ObjectIdentifier
	a := 0
	for i, c := range b {
		a = a<<7 | int(c&0x7f)
		if c&0x80 != 0 {
			if i == len(b)-1 {
				return nil, ErrShort
			}
			continue
		}
		if oid == nil {
			first := min(a/40, 2)
			oid = append(oid, first, a-first*40)
		} else {
			oid = append(oid, a)
		}
		a = 0
	}
	if oid == nil {
		return nil, ErrShort
	}
	return oid, nil
}

// decodeSeqOf reads a SEQUENCE OF.
//
//   - r: the reader.
//   - v: the slice to set.
//   - o: the options of its field.
func decodeSeqOf(r *Reader, v reflect.Value, o opts) error {
	n, _, err := getSize(r, o)
	if err != nil {
		return err
	}
	// Each element takes at least one bit, except NULL.
	if n > len(r.b)*8 {
		return ErrShort
	}
	var eo opts
	if o.elem != nil {
		eo = *o.elem
	}
	s := reflect.MakeSlice(v.Type(), n, n)
	v.Set(s)
	for i := range n {
		if err := decode(r, s.Index(i), eo); err != nil {
			return err
		}
	}
	return nil
}

// decodeOpen decodes the octets of an open type into v.
//
//   - b: the octets.
//   - v: the value to set.
//   - o: the options of its field.
func decodeOpen(b []byte, v reflect.Value, o opts) error {
	if v.Type() == typeOpen {
		v.SetBytes(b)
		return nil
	}
	return decode(NewReader(b), v, o)
}

// decodeChoice reads a CHOICE. An extension alternative that the type
// does not describe leaves all fields nil.
//
//   - r: the reader.
//   - v: the struct value.
//   - si: the description of its type.
func decodeChoice(r *Reader, v reflect.Value, si *structInfo) error {
	ext := false
	if si.ext {
		var err error
		if ext, err = r.Bit(); err != nil {
			return err
		}
	}
	if !ext {
		i, err := getConstrained(r, 0, int64(len(si.root)-1))
		if err != nil {
			return err
		}
		f := si.root[i]
		return decode(r, v.Field(f.index), f.o)
	}
	i, err := getSmall(r)
	if err != nil {
		return err
	}
	b, err := getOpen(r)
	if err != nil || i >= len(si.adds) {
		return err
	}
	f := si.adds[i]
	return decodeOpen(b, v.Field(f.index), f.o)
}

// decodeSeq reads a SEQUENCE. Extension additions that the type does
// not describe are skipped.
//
//   - r: the reader.
//   - v: the struct value.
//   - si: the description of its type.
func decodeSeq(r *Reader, v reflect.Value, si *structInfo) error {
	ext := false
	var err error
	if si.ext {
		if ext, err = r.Bit(); err != nil {
			return err
		}
	}
	have := make([]bool, si.nopt)
	for i := range have {
		if have[i], err = r.Bit(); err != nil {
			return err
		}
	}
	k := 0
	for _, f := range si.root {
		if f.o.opt {
			k++
			if !have[k-1] {
				continue
			}
		}
		if err := decode(r, v.Field(f.index), f.o); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if !ext {
		return nil
	}
	n, err := getSmall(r)
	if err != nil {
		return err
	}
	n++
	bitmap := make([]bool, n)
	for i := range bitmap {
		if bitmap[i], err = r.Bit(); err != nil {
			return err
		}
	}
	for i, ok := range bitmap {
		if !ok {
			continue
		}
		b, err := getOpen(r)
		if err != nil {
			return err
		}
		if i >= len(si.adds) {
			continue
		}
		f := si.adds[i]
		if err := decodeOpen(b, v.Field(f.index), f.o); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return nil
}
