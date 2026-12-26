// Package r2 is MFC-R2 signalling (ITU-T Q.400 to Q.490): the line
// signals in the ABCD bits of an E1 timeslot (Q.421), and the
// compelled register signals of the calls (Q.440 to Q.480), with the
// variants of the countries.
package r2

import (
	"slices"
	"sort"
)

// GroupA are the backward signals that ask for the address and the
// category (the tones 1 to 15; 0 is "not in the variant").
type GroupA struct {
	NextDNIS      int // send the next digit of the called number
	DNISMinus1    int // send the last digit but one again
	DNISMinus2    int
	DNISMinus3    int
	AllDNISAgain  int // send the called number again from its first digit
	NextANI       int // send the next digit of the calling number
	Category      int // send the category of the caller
	CategoryToGC  int // send the category, then group C follows (Mexico)
	ChangeToGII   int // the address is complete: send the category, then group B follows
	AddressCharge int // the address is complete: connect with charge, no group B
	Congestion    int
}

// GroupB are the backward signals that end the register phase.
type GroupB struct {
	AcceptCharge   int // the line is free: answer comes, with charge
	AcceptNoCharge int // the line is free: answer comes, with no charge
	Busy           int
	Congestion     int
	Unallocated    int
	OutOfOrder     int
	SpecialInfo    int // send the special information tone
	NumberChanged  int
}

// GroupC are the backward signals of Mexico after CategoryToGC.
type GroupC struct {
	NextANI      int
	ChangeToGII  int
	NextDNISToGA int // send the next digit of the called number, then group A follows
	Congestion   int
}

// GroupI are the forward signals other than the digits 1 to 10.
type GroupI struct {
	NoMoreDNIS    int // the end of the called number
	NoMoreANI     int // the end of the calling number
	ANIRestricted int // the end of the calling number: do not show it
}

// GroupII are the forward signals of the category of the caller.
type GroupII struct {
	National              int
	NationalPriority      int
	Test                  int
	International         int
	InternationalPriority int
	Collect               int
	PayPhone              int
}

// Variant is the R2 signalling of one country.
type Variant struct {
	Name, Country string
	A             GroupA
	B             GroupB
	C             GroupC
	I             GroupI
	II            GroupII
	// CD are the C and D bits of the line signals: 01, or 11 in China.
	CD byte
	// ANIFirst asks for the calling number after the first digit of
	// the called number.
	ANIFirst bool
}

// itu is the variant of the ITU-T recommendations. The other variants
// change it.
var itu = Variant{
	Name: "ITU", Country: "ITU-T",
	A: GroupA{NextDNIS: 1, DNISMinus1: 2, DNISMinus2: 7, DNISMinus3: 8, NextANI: 5, Category: 5,
		ChangeToGII: 3, AddressCharge: 6, Congestion: 4},
	B:  GroupB{AcceptCharge: 6, AcceptNoCharge: 7, Busy: 3, Congestion: 4, Unallocated: 5, OutOfOrder: 8, SpecialInfo: 2},
	I:  GroupI{NoMoreDNIS: 15, NoMoreANI: 15, ANIRestricted: 12},
	II: GroupII{National: 1, NationalPriority: 2, Test: 3, International: 7, InternationalPriority: 9},
	CD: 0b01,
}

// variant makes a variant from the ITU variant.
//
//   - name, country: the names.
//   - change: changes the copy; nil for none.
func variant(name, country string, change func(v *Variant)) *Variant {
	v := itu
	v.Name, v.Country = name, country
	if change != nil {
		change(&v)
	}
	return &v
}

// The variants, by name.
var variants = map[string]*Variant{
	"ITU": variant("ITU", "ITU-T", nil),
	"AR": variant("AR", "Argentina", func(v *Variant) {
		v.I = GroupI{ANIRestricted: 15, NoMoreANI: 12}
		v.II.PayPhone = 4
	}),
	"BR": variant("BR", "Brazil", func(v *Variant) {
		v.I.NoMoreDNIS = 0
		v.II.Collect = 8
		v.A.AddressCharge, v.A.DNISMinus1, v.A.AllDNISAgain = 0, 9, 2
		v.B = GroupB{AcceptCharge: 1, Busy: 2, NumberChanged: 3, Congestion: 4, AcceptNoCharge: 5,
			SpecialInfo: 6, Unallocated: 7, OutOfOrder: 8}
	}),
	"CN": variant("CN", "China", func(v *Variant) {
		v.CD = 0b11
		v.A.NextANI, v.A.Category, v.A.AddressCharge = 1, 6, 0
		v.B.AcceptCharge, v.B.Busy, v.B.SpecialInfo = 1, 2, 0
		v.I.NoMoreDNIS = 0
		v.ANIFirst = true
	}),
	"CO": variant("CO", "Colombia", func(v *Variant) {
		v.B.AcceptCharge, v.B.Busy, v.B.AcceptNoCharge, v.B.Unallocated = 1, 2, 5, 6
	}),
	"CZ": variant("CZ", "Czech Republic", nil),
	"EC": variant("EC", "Ecuador", nil),
	"MX": variant("MX", "Mexico", func(v *Variant) {
		v.A.Category, v.A.CategoryToGC, v.A.AddressCharge, v.A.NextANI = 0, 6, 0, 0
		v.B = GroupB{AcceptCharge: 1, AcceptNoCharge: 5, Busy: 2, Congestion: 4, Unallocated: 2, OutOfOrder: 8}
		v.C = GroupC{NextANI: 1, ChangeToGII: 3, NextDNISToGA: 5, Congestion: 4}
		v.I.NoMoreDNIS, v.I.ANIRestricted = 0, 15
	}),
	"PH": variant("PH", "Philippines", nil),
	"VE": variant("VE", "Venezuela", func(v *Variant) {
		v.A.NextANI = 9
		v.I.NoMoreDNIS = 0
	}),
}

// Lookup returns the variant of a name, for example "MX", and false if
// it is not known.
//
//   - name: the name; "" is ITU.
func Lookup(name string) (*Variant, bool) {
	if name == "" {
		name = "ITU"
	}
	v, ok := variants[name]
	return v, ok
}

// Names returns the names of the variants, in order.
func Names() []string {
	names := make([]string, 0, len(variants))
	for n := range variants {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Category is the category of a caller.
type Category int

// The categories.
const (
	CategoryUnknown Category = iota
	CategoryNational
	CategoryNationalPriority
	CategoryTest
	CategoryInternational
	CategoryInternationalPriority
	CategoryCollect
	CategoryPayPhone
)

// tones gives the group II tones of the categories, in the order of
// the constants.
func (g GroupII) tones() []int {
	return []int{0, g.National, g.NationalPriority, g.Test, g.International, g.InternationalPriority, g.Collect, g.PayPhone}
}

// CategoryOf gives the category of a group II tone.
//
//   - tone: the tone.
func (v *Variant) CategoryOf(tone int) Category {
	if i := slices.Index(v.II.tones(), tone); i > 0 {
		return Category(i)
	}
	return CategoryUnknown
}

// ToneOf gives the group II tone of a category: the national
// subscriber when the variant does not have the category.
//
//   - c: the category.
func (v *Variant) ToneOf(c Category) int {
	t := v.II.tones()
	if c > 0 && int(c) < len(t) && t[c] != 0 {
		return t[c]
	}
	return v.II.National
}
