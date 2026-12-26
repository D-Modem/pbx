package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// screenLocked tells if the screen of the session is locked: the
// LockedHint of systemd-logind, which GNOME, KDE and most lock programs
// set.
func screenLocked() (bool, error) {
	id := os.Getenv("XDG_SESSION_ID")
	if id == "" {
		// A program that the session did not start: the display
		// session of the user.
		out, err := exec.Command("loginctl", "show-user", strconv.Itoa(os.Getuid()), "-p", "Display", "--value").Output()
		if err != nil {
			return false, err
		}
		id = strings.TrimSpace(string(out))
	}
	out, err := exec.Command("loginctl", "show-session", id, "-p", "LockedHint", "--value").Output()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "yes", nil
}
