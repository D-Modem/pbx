//go:build !linux && !darwin && !windows

package main

// screenLocked tells that this system cannot read the lock. The agent
// then sends only the log-in, "alive" and the log-out.
func screenLocked() (bool, error) { return false, errNoLock }
