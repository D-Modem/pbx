package main

import (
	"bytes"
	"os/exec"
	"regexp"
)

// lockedRE finds the lock flag of the session in the output of ioreg.
var lockedRE = regexp.MustCompile(`<key>CGSSessionScreenIsLocked</key>\s*<true/>`)

// screenLocked tells if the screen of the session is locked: the flag
// CGSSessionScreenIsLocked of the window server, from ioreg.
func screenLocked() (bool, error) {
	out, err := exec.Command("ioreg", "-n", "Root", "-d1", "-a").Output()
	if err != nil {
		return false, err
	}
	return lockedRE.Match(bytes.TrimSpace(out)), nil
}
