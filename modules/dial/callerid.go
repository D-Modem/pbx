package dial

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/D-Modem/pbx/service/guard"
)

// CallerID is a caller ID that a route can send with the option
// "cid=name", for example the main number of the company or the number
// of a department.
type CallerID struct {
	// Number is the caller ID to send, for example "+15552223333".
	Number string `json:"number"`
	// Users are the users that can send it; empty for all users.
	Users []string `json:"users"`
}

// checkCallerIDs checks the caller IDs of the configuration.
func checkCallerIDs(ids map[string]CallerID) error {
	for name, id := range ids {
		n := strings.TrimPrefix(id.Number, "+")
		if n == "" || strings.Trim(n, "0123456789") != "" {
			return fmt.Errorf("caller_ids: %q: the number %q is not digits", name, id.Number)
		}
	}
	return nil
}

// errCallerID is a caller ID that the caller cannot send.
var errCallerID = errors.New("the user cannot send this caller ID")

// callerID returns the number of a named caller ID, if the caller can
// send it.
//
//   - caller: the caller of the call. Only a user that logged in can
//     send a caller ID that has a list of users.
//   - name: the name in CallerIDs; "" for none.
//
// It returns "" for no name.
func (a *App) callerID(caller guard.Caller, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	id, ok := a.cfg.CallerIDs[name]
	if !ok {
		return "", fmt.Errorf("no caller ID %q in caller_ids", name)
	}
	if len(id.Users) > 0 && (!caller.Authenticated || caller.Trunk != "" || !slices.Contains(id.Users, caller.User)) {
		return "", errCallerID
	}
	return id.Number, nil
}
