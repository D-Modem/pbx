// Package phonebook keeps the company phonebook: the names and numbers
// of the users and of other contacts. It finds names by the keys of a
// phone (dial by name), finds the name of a number, and writes the
// phonebook in the formats that desk phones download.
package phonebook

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/D-Modem/pbx/module"
)

// Book is a phonebook. It does not change after New, so many
// goroutines can read it. It implements module.Phonebook.
type Book struct {
	contacts []module.Contact // sorted by name
	byNumber map[string]int   // the index of each number in contacts
	byKey    map[string]int   // the index of each number by its last 10 digits; numbers of 7 digits or more
	keys     [][]string       // the keypad digits of the words of each name
}

// New makes a phonebook. A contact with no name or no number is an
// error. Two contacts with the same number are an error too: a number
// has one name.
func New(contacts []module.Contact) (*Book, error) {
	b := &Book{contacts: slices.Clone(contacts), byNumber: make(map[string]int, len(contacts)), byKey: map[string]int{}}
	slices.SortStableFunc(b.contacts, func(x, y module.Contact) int {
		return cmp.Or(cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)), cmp.Compare(x.Number, y.Number))
	})
	var errs []error
	for i, c := range b.contacts {
		switch {
		case strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.Number) == "":
			errs = append(errs, fmt.Errorf("phonebook: contact %q %q: a name and a number are necessary", c.Name, c.Number))
		case strings.ContainsAny(c.Number, " <>&\"'"):
			errs = append(errs, fmt.Errorf("phonebook: contact %q: the number %q has a bad character", c.Name, c.Number))
		}
		if j, dup := b.byNumber[c.Number]; dup {
			errs = append(errs, fmt.Errorf("phonebook: %q and %q have the same number %s", b.contacts[j].Name, c.Name, c.Number))
		}
		b.byNumber[c.Number] = i
		if k := key(c.Number); k != "" {
			if _, ok := b.byKey[k]; !ok {
				b.byKey[k] = i
			}
		}
		b.keys = append(b.keys, wordKeys(c.Name))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return b, nil
}

// Contacts returns the contacts, sorted by name (module.Phonebook).
// The caller must not change the slice.
func (b *Book) Contacts() []module.Contact {
	if b == nil {
		return nil
	}
	return b.contacts
}

// Name returns the name of a number, and false if the number is not in
// the phonebook. A number with a "+" also matches the same digits with
// no "+", and the other way: trunks send both forms. Last, a number of
// 7 digits or more matches a contact with the same last 10 digits, so
// that "+15551234567" finds "5551234567".
func (b *Book) Name(number string) (string, bool) {
	if b == nil || number == "" {
		return "", false
	}
	i, ok := b.byNumber[number]
	if !ok {
		if n, cut := strings.CutPrefix(number, "+"); cut {
			i, ok = b.byNumber[n]
		} else {
			i, ok = b.byNumber["+"+number]
		}
	}
	if !ok {
		if k := key(number); k != "" {
			i, ok = b.byKey[k]
		}
	}
	if !ok {
		return "", false
	}
	return b.contacts[i].Name, true
}

// key returns the last 10 digits of a number of 7 digits or more, or "".
func key(number string) string {
	d := make([]byte, 0, len(number))
	for i := range len(number) {
		if number[i] >= '0' && number[i] <= '9' {
			d = append(d, number[i])
		}
	}
	if len(d) < 7 {
		return ""
	}
	return string(d[max(0, len(d)-10):])
}

// Match returns the contacts with a word of the name that starts with
// the letters of keys on a phone keypad, sorted by name. For example,
// "527" finds "Ada Lovelace" (L, O, V) and "Jasper Kay" (J, A, S).
//
//   - keys: the digits 2 to 9 that the caller pressed.
//   - last: only the last word of the name (the family name).
func (b *Book) Match(keys string, last bool) []module.Contact {
	if b == nil || keys == "" {
		return nil
	}
	var out []module.Contact
	for i, words := range b.keys {
		if last && len(words) > 0 {
			words = words[len(words)-1:]
		}
		if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, keys) }) {
			out = append(out, b.contacts[i])
		}
	}
	return out
}

// Keypad returns the digit of a letter on a phone keypad (ITU-T E.161),
// or 0 for a character that is not a letter A to Z.
func Keypad(r rune) byte {
	const pad = "22233344455566677778889999"
	r = unicode.ToUpper(r)
	if r < 'A' || r > 'Z' {
		return 0
	}
	return pad[r-'A']
}

// wordKeys returns the keypad digits of each word of a name. Letters
// with accents count as the letter with no accent, if it is A to Z.
func wordKeys(name string) []string {
	var out []string
	for w := range strings.FieldsFuncSeq(name, func(r rune) bool { return unicode.IsSpace(r) || r == '-' }) {
		var k []byte
		for _, r := range w {
			if d := Keypad(fold(r)); d != 0 {
				k = append(k, d)
			}
		}
		if len(k) > 0 {
			out = append(out, string(k))
		}
	}
	return out
}

// folded maps the usual Latin letters with accents to the letter with
// no accent.
var folded = func() map[rune]rune {
	from, to := []rune("ÀÁÂÃÄÅàáâãäåÇçÈÉÊËèéêëÌÍÎÏìíîïÑñÒÓÔÕÖØòóôõöøÙÚÛÜùúûüÝýÿ"), []rune("AAAAAAaaaaaaCcEEEEeeeeIIIIiiiiNnOOOOOOooooooUUUUuuuuYyy")
	m := make(map[rune]rune, len(from))
	for i, r := range from {
		m[r] = to[i]
	}
	return m
}()

// fold returns the letter with no accent of r, or r.
func fold(r rune) rune {
	if f, ok := folded[r]; ok {
		return f
	}
	return r
}
