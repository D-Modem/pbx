// Package buildinfo gives the version of the D-PBX build and the
// product name that D-PBX sends to other systems, for example in the
// SIP User-Agent header.
package buildinfo

import (
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
)

// Product is the name of the product.
const Product = "D-PBX"

// version is the release version. A build of a release tag sets it with
// -ldflags "-X github.com/D-Modem/pbx/internal/buildinfo.version=v1.2.3".
// Empty: the build is not a release, or the Go module version applies.
var version string

// shortRefLen is the length of a short commit ref, as git shows it.
const shortRefLen = 7

// pseudoRev finds the commit in a Go pseudo-version, for example
// v0.0.0-20261229143252-0123456789ab.
var pseudoRev = regexp.MustCompile(`-(?:\d+\.)?\d{14}-([0-9a-f]{12})(?:\+.*)?$`)

// cached keeps the result of Version: the build does not change.
var cached = sync.OnceValue(func() string {
	bi, _ := debug.ReadBuildInfo()
	return resolve(version, bi)
})

// Version returns the version of the build:
//   - a release build: its tag without the "v", for example 1.2.3;
//   - another build: the short ref of its commit, for example 0123456,
//     with "-dirty" when the work tree had changes;
//   - a build with no version data: "dev".
func Version() string { return cached() }

// UserAgent returns the product and the version, for example
// "D-PBX 1.2.3" or "D-PBX 0123456". D-PBX sends it in the SIP
// User-Agent header.
func UserAgent() string { return Product + " " + Version() }

// resolve finds the version from the linker value and the build data.
//
//   - linked: the value that -ldflags set; empty if the build did not set it.
//   - bi: the build data of the binary; nil if there is none.
func resolve(linked string, bi *debug.BuildInfo) string {
	if linked != "" {
		return strings.TrimPrefix(linked, "v")
	}
	if bi == nil {
		return "dev"
	}
	// "go install ...@v1.2.3" gives the tag. A pseudo-version holds the
	// commit. "(devel)" is a build from a work tree: use the VCS data.
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		if m := pseudoRev.FindStringSubmatch(v); m != nil {
			return m[1][:shortRefLen]
		}
		return strings.TrimPrefix(v, "v")
	}
	var rev string
	dirty := false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	rev = rev[:min(len(rev), shortRefLen)]
	if dirty {
		rev += "-dirty"
	}
	return rev
}
