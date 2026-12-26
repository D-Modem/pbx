package phonebook

import (
	"strings"

	"github.com/D-Modem/pbx/module"
)

// card is the part of a vCard that the phonebook uses.
type card struct {
	name   string   // FN, or N, or ORG
	org    string   // the first part of ORG
	phones []string // the TEL values
	groups []string // CATEGORIES
}

// parseVCards reads the vCards of a text (vCard 3.0 or 4.0, RFC 6350).
// It unfolds the lines and ignores the properties that it does not use.
func parseVCards(text string) []card {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.NewReplacer("\n ", "", "\n\t", "").Replace(text) // unfold
	var out []card
	var c *card
	var n string // the N property, for a card with no FN
	for line := range strings.SplitSeq(text, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		// The property name without its group ("item1.TEL") and parameters.
		prop, _, _ := strings.Cut(key, ";")
		if i := strings.LastIndexByte(prop, '.'); i >= 0 {
			prop = prop[i+1:]
		}
		switch strings.ToUpper(prop) {
		case "BEGIN":
			if strings.EqualFold(value, "VCARD") {
				c, n = &card{}, ""
			}
		case "END":
			if c != nil && strings.EqualFold(value, "VCARD") {
				if c.name == "" {
					c.name = cmp2(n, c.org)
				}
				out = append(out, *c)
				c = nil
			}
		case "FN":
			if c != nil {
				c.name = unescape(value)
			}
		case "N":
			if c != nil {
				// N is family;given;additional;prefix;suffix.
				p := strings.Split(value, ";")
				if len(p) > 1 {
					n = strings.TrimSpace(unescape(p[1]) + " " + unescape(p[0]))
				} else {
					n = unescape(p[0])
				}
			}
		case "ORG":
			if c != nil {
				first, _, _ := strings.Cut(value, ";")
				c.org = unescape(first)
			}
		case "TEL":
			if c != nil {
				c.phones = append(c.phones, strings.TrimPrefix(value, "tel:"))
			}
		case "CATEGORIES":
			if c != nil {
				for g := range strings.SplitSeq(value, ",") {
					if g = strings.TrimSpace(unescape(g)); g != "" {
						c.groups = append(c.groups, g)
					}
				}
			}
		}
	}
	return out
}

// cmp2 returns a, or b if a is empty.
func cmp2(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// unescape removes the escapes of a vCard text value.
func unescape(s string) string {
	return strings.TrimSpace(strings.NewReplacer(`\,`, ",", `\;`, ";", `\n`, " ", `\N`, " ", `\\`, `\`).Replace(s))
}

// contactsOf makes one contact for each phone number of each card.
//
//   - group: the group of a card with no CATEGORIES.
func contactsOf(cards []card, group string) []module.Contact {
	var out []module.Contact
	for _, c := range cards {
		g := group
		if len(c.groups) > 0 {
			g = c.groups[0]
		}
		for _, p := range c.phones {
			if num := CleanNumber(p); num != "" && strings.TrimSpace(c.name) != "" {
				out = append(out, module.Contact{Name: strings.TrimSpace(c.name), Number: num, Group: g})
			}
		}
	}
	return out
}

// CleanNumber returns a phone number as a phone dials it: the digits,
// "*" and "#", with a "+" in front if it had one. It returns "" for a
// number with fewer than 3 digits or with letters (a SIP address).
func CleanNumber(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	digits := 0
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			digits++
		case r == '*' || r == '#':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')' || r == '/':
		default:
			return "" // an extension text, a letter or an address
		}
	}
	if digits < 3 {
		return ""
	}
	return b.String()
}
