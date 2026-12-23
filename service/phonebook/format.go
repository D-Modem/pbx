package phonebook

import (
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/D-Modem/pbx/module"
)

// Format is a file format of a phonebook that a phone downloads.
type Format struct {
	Name        string // the name in the URL, for example "yealink"
	ContentType string
	write       func(w io.Writer, contacts []module.Contact, title string) error
}

// Formats are the formats of the phonebook, by name.
var Formats = map[string]Format{
	"grandstream": {"grandstream", "application/xml", writeGrandstream},
	"yealink":     {"yealink", "application/xml", directory("YealinkIPPhoneDirectory")},
	"cisco":       {"cisco", "text/xml", directory("CiscoIPPhoneDirectory")},
	"snom":        {"snom", "application/xml", directory("SnomIPPhoneDirectory")},
	"polycom":     {"polycom", "application/xml", writePolycom},
	"vcard":       {"vcard", "text/vcard; charset=utf-8", writeVCard},
	"csv":         {"csv", "text/csv; charset=utf-8", writeCSV},
}

// Write writes the contacts in the format.
//
//   - title: the title that some phones show, for example "Company".
func (f Format) Write(w io.Writer, contacts []module.Contact, title string) error {
	return f.write(w, contacts, title)
}

// split returns the first names and the last name of a name. A name of
// one word is a first name.
func split(name string) (first, last string) {
	words := strings.Fields(name)
	if len(words) < 2 {
		return name, ""
	}
	return strings.Join(words[:len(words)-1], " "), words[len(words)-1]
}

// writeXML writes the XML header and v.
func writeXML(w io.Writer, v any) error {
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	e := xml.NewEncoder(w)
	e.Indent("", " ")
	if err := e.Encode(v); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// writeGrandstream writes the XML phonebook of Grandstream phones
// (phonebook.xml). Account index 0 is the first SIP account.
func writeGrandstream(w io.Writer, contacts []module.Contact, _ string) error {
	type phone struct {
		Type    string `xml:"type,attr"`
		Number  string `xml:"phonenumber"`
		Account int    `xml:"accountindex"`
	}
	type contact struct {
		First string `xml:"FirstName"`
		Last  string `xml:"LastName"`
		Phone phone
	}
	book := struct {
		XMLName  xml.Name  `xml:"AddressBook"`
		Version  int       `xml:"version"`
		Contacts []contact `xml:"Contact"`
	}{Version: 1}
	for _, c := range contacts {
		f, l := split(c.Name)
		book.Contacts = append(book.Contacts, contact{First: f, Last: l, Phone: phone{Type: "Work", Number: c.Number}})
	}
	return writeXML(w, book)
}

// directory returns the writer of the "IPPhoneDirectory" format of
// Yealink, Cisco and Snom, with a root element of that name.
func directory(root string) func(io.Writer, []module.Contact, string) error {
	return func(w io.Writer, contacts []module.Contact, title string) error {
		type entry struct {
			Name      string
			Telephone string
		}
		d := struct {
			XMLName xml.Name
			Title   string  `xml:",omitempty"`
			Prompt  string  `xml:",omitempty"`
			Entries []entry `xml:"DirectoryEntry"`
		}{XMLName: xml.Name{Local: root}, Title: title}
		if title != "" {
			d.Prompt = "Select a contact"
		}
		for _, c := range contacts {
			d.Entries = append(d.Entries, entry{c.Name, c.Number})
		}
		return writeXML(w, d)
	}
}

// writePolycom writes the contact directory of Polycom phones
// (000000000000-directory.xml).
func writePolycom(w io.Writer, contacts []module.Contact, _ string) error {
	type item struct {
		Last    string `xml:"ln"`
		First   string `xml:"fn"`
		Contact string `xml:"ct"`
	}
	d := struct {
		XMLName xml.Name `xml:"directory"`
		Items   []item   `xml:"item_list>item"`
	}{}
	for _, c := range contacts {
		f, l := split(c.Name)
		d.Items = append(d.Items, item{Last: l, First: f, Contact: c.Number})
	}
	return writeXML(w, d)
}

// vcardEscaper escapes the text of a vCard value (RFC 6350 section
// 3.4).
var vcardEscaper = strings.NewReplacer(`\`, `\\`, ",", `\,`, ";", `\;`, "\n", `\n`, "\r", "")

// writeVCard writes one vCard 4.0 for each contact (RFC 6350).
func writeVCard(w io.Writer, contacts []module.Contact, _ string) error {
	for _, c := range contacts {
		f, l := split(c.Name)
		e := vcardEscaper.Replace
		group := ""
		if c.Group != "" {
			group = "CATEGORIES:" + e(c.Group) + "\r\n"
		}
		_, err := fmt.Fprintf(w, "BEGIN:VCARD\r\nVERSION:4.0\r\nFN:%s\r\nN:%s;%s;;;\r\nTEL;TYPE=work,voice;VALUE=text:%s\r\n%sEND:VCARD\r\n",
			e(c.Name), e(l), e(f), e(c.Number), group)
		if err != nil {
			return err
		}
	}
	return nil
}

// writeCSV writes "name,number,group" rows with a header row.
func writeCSV(w io.Writer, contacts []module.Contact, _ string) error {
	cw := csv.NewWriter(w)
	cw.Write([]string{"name", "number", "group"})
	for _, c := range contacts {
		cw.Write([]string{safeCell(c.Name), c.Number, safeCell(c.Group)})
	}
	cw.Flush()
	return cw.Error()
}

// safeCell stops a spreadsheet from running a cell as a formula
// (CSV injection): a cell that starts with = + - @ gets a "'" first.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// FormatNames returns the names of the formats, sorted.
func FormatNames() []string {
	names := make([]string, 0, len(Formats))
	for n := range Formats {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
