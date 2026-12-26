//go:build !unix

package qos

// setTOS does nothing on this system: Windows ignores IP_TOS, and
// marks packets only with a QoS policy of the system.
func setTOS(uintptr, int) error { return nil }
