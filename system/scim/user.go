package scim

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/D-Modem/pbx/system/store"
)

// User is a SCIM user resource. Only the attributes that D-PBX keeps
// are here; the decode ignores the others.
type User struct {
	Schemas      []string  `json:"schemas"`
	ID           string    `json:"id,omitempty"`
	ExternalID   string    `json:"externalId,omitempty"`
	UserName     string    `json:"userName"`
	Name         *Name     `json:"name,omitempty"`
	DisplayName  string    `json:"displayName,omitempty"`
	Active       *flexBool `json:"active,omitempty"`
	PhoneNumbers []Multi   `json:"phoneNumbers,omitempty"`
	Emails       []Multi   `json:"emails,omitempty"`
	Meta         *Meta     `json:"meta,omitempty"`
}

// Name is the "name" attribute.
type Name struct {
	Formatted  string `json:"formatted,omitempty"`
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
}

// Multi is an item of a multi-valued attribute, such as a phone number.
type Multi struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary bool   `json:"primary,omitempty"`
}

// Meta is the "meta" attribute.
type Meta struct {
	ResourceType string `json:"resourceType"`
	Location     string `json:"location"`
}

// flexBool is a boolean that also reads the strings "True" and "False":
// Entra ID sends them in PATCH.
type flexBool bool

// UnmarshalJSON reads true, false, "true" or "false" in any case.
func (b *flexBool) UnmarshalJSON(data []byte) error {
	v, err := strconv.ParseBool(strings.ToLower(strings.Trim(string(data), `"`)))
	if err != nil {
		return errorf(http.StatusBadRequest, "invalidValue", "%s is not a boolean", data)
	}
	*b = flexBool(v)
	return nil
}

// toUser returns the SCIM user of an extension.
func toUser(e store.Extension) *User {
	id := strconv.FormatInt(e.ID, 10)
	active := flexBool(e.Enabled)
	u := &User{
		Schemas: []string{schemaUser}, ID: id, ExternalID: e.ExternalID, UserName: e.DirectoryUser,
		DisplayName: e.Name, Active: &active,
		PhoneNumbers: []Multi{{Value: e.Number, Type: "work", Primary: true}},
		Meta:         &Meta{ResourceType: "User", Location: Prefix + "/Users/" + id},
	}
	if e.Name != "" {
		u.Name = &Name{Formatted: e.Name}
	}
	if strings.Contains(e.DirectoryUser, "@") {
		u.Emails = []Multi{{Value: e.DirectoryUser, Type: "work", Primary: true}}
	}
	return u
}

// fullName returns the name for the extension: the display name, else
// the formatted name, else the given and family names.
func (u *User) fullName() string {
	if u.DisplayName != "" {
		return u.DisplayName
	}
	if u.Name == nil {
		return ""
	}
	if u.Name.Formatted != "" {
		return u.Name.Formatted
	}
	return strings.TrimSpace(u.Name.GivenName + " " + u.Name.FamilyName)
}

// workPhone returns the work phone number, else the first number.
func (u *User) workPhone() string {
	for _, p := range u.PhoneNumbers {
		if strings.EqualFold(p.Type, "work") {
			return strings.TrimSpace(p.Value)
		}
	}
	if len(u.PhoneNumbers) > 0 {
		return strings.TrimSpace(u.PhoneNumbers[0].Value)
	}
	return ""
}

// patchRequest is the body of PATCH.
type patchRequest struct {
	Operations []patchOp `json:"Operations"`
}

// patchOp is one operation of PATCH.
type patchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// applyOp applies one PATCH operation. The paths that D-PBX does not
// keep (for example "title") are ignored, because the directories send
// all the attributes that they map.
func (u *User) applyOp(op patchOp) error {
	kind := strings.ToLower(op.Op)
	if kind != "add" && kind != "replace" && kind != "remove" {
		return errorf(http.StatusBadRequest, "invalidSyntax", "the op %q is not add, replace or remove", op.Op)
	}
	if kind == "remove" {
		return u.set(op.Path, nil)
	}
	if op.Path != "" {
		return u.set(op.Path, op.Value)
	}
	// No path: the value is an object of attributes.
	var attrs map[string]json.RawMessage
	if err := json.Unmarshal(op.Value, &attrs); err != nil {
		return errorf(http.StatusBadRequest, "invalidValue", "an op with no path needs an object value")
	}
	for k, v := range attrs {
		if err := u.set(k, v); err != nil {
			return err
		}
	}
	return nil
}

// set sets or, with a nil value, removes one attribute of a path.
func (u *User) set(path string, v json.RawMessage) error {
	str := func(dst *string) error {
		*dst = ""
		if v == nil {
			return nil
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return errorf(http.StatusBadRequest, "invalidValue", "%s needs a string", path)
		}
		return nil
	}
	name := func() *Name {
		if u.Name == nil {
			u.Name = &Name{}
		}
		return u.Name
	}
	p := strings.ToLower(path)
	switch {
	case p == "username":
		return str(&u.UserName)
	case p == "externalid":
		return str(&u.ExternalID)
	case p == "displayname":
		return str(&u.DisplayName)
	case p == "active":
		var b flexBool
		if v != nil {
			if err := json.Unmarshal(v, &b); err != nil {
				return err
			}
		}
		u.Active = &b
	case p == "name":
		u.Name = nil
		if v != nil {
			if err := json.Unmarshal(v, name()); err != nil {
				return errorf(http.StatusBadRequest, "invalidValue", "name needs an object")
			}
		}
	case p == "name.formatted":
		return str(&name().Formatted)
	case p == "name.givenname", p == "name.familyname":
		// The stored name is one field: a new part makes the
		// formatted name again from the parts.
		n := name()
		n.Formatted = ""
		if p == "name.givenname" {
			return str(&n.GivenName)
		}
		return str(&n.FamilyName)
	case p == "phonenumbers":
		u.PhoneNumbers = nil
		if v != nil {
			if err := json.Unmarshal(v, &u.PhoneNumbers); err != nil {
				return errorf(http.StatusBadRequest, "invalidValue", "phoneNumbers needs a list")
			}
		}
	case strings.HasPrefix(p, "phonenumbers["):
		// phoneNumbers[type eq "work"].value, the form of Entra ID.
		if !strings.Contains(p, `"work"`) {
			return nil
		}
		var n string
		if err := str(&n); err != nil {
			return err
		}
		u.PhoneNumbers = []Multi{{Value: n, Type: "work"}}
	}
	return nil
}

// filterRE is the filter form that the directories send to find a
// user: attribute eq "value".
var filterRE = regexp.MustCompile(`(?i)^\s*([a-z.]+)\s+eq\s+"((?:[^"\\]|\\.)*)"\s*$`)

// parseFilter returns the match function of a filter. An empty filter
// matches all users.
func parseFilter(f string) (func(*User) bool, error) {
	if f == "" {
		return func(*User) bool { return true }, nil
	}
	m := filterRE.FindStringSubmatch(f)
	if m == nil {
		return nil, errorf(http.StatusBadRequest, "invalidFilter", "only the filter attribute eq \"value\" is supported")
	}
	var want string
	if err := json.Unmarshal([]byte(`"`+m[2]+`"`), &want); err != nil {
		return nil, errorf(http.StatusBadRequest, "invalidFilter", "the value of the filter is not valid")
	}
	var get func(*User) string
	switch strings.ToLower(m[1]) {
	case "username", "emails.value", "emails":
		get = func(u *User) string { return u.UserName }
	case "externalid":
		get = func(u *User) string { return u.ExternalID }
	case "id":
		get = func(u *User) string { return u.ID }
	default:
		return nil, errorf(http.StatusBadRequest, "invalidFilter", "the filter attribute %q is not supported", m[1])
	}
	// The user name ignores the case (RFC 7643 section 4.1.1).
	return func(u *User) bool { return get(u) != "" && strings.EqualFold(get(u), want) }, nil
}
