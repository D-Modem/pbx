//go:build !linux

package main

import "os"

// makeRaw does nothing on this system: PPP on a terminal is only on
// Linux in this version.
func makeRaw(*os.File) (func(), error) { return func() {}, nil }
