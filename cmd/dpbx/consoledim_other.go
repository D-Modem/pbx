//go:build !linux

package main

import "os"

// consoleDimmer returns nil: only the Linux console has a palette that
// D-PBX can dim. The console draws a gray screen.
//
//   - f: the terminal.
func consoleDimmer(f *os.File) func(on bool) { return nil }
