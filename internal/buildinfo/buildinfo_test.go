package buildinfo

import (
	"runtime/debug"
	"testing"
)

// vcs makes build data of a work tree build.
//
//   - rev: the commit; empty for no VCS data.
//   - modified: "true" if the work tree had changes.
func vcs(rev, modified string) *debug.BuildInfo {
	bi := &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}
	if rev != "" {
		bi.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}}
	}
	return bi
}

// TestResolve checks the version of each kind of build.
func TestResolve(t *testing.T) {
	const rev = "e681312a4b5c6d7e8f9012345678901234567890"
	cases := []struct {
		name   string
		linked string
		bi     *debug.BuildInfo
		want   string
	}{
		{"release tag", "v1.2.3", vcs(rev, "false"), "1.2.3"},
		{"release with no v", "1.2.3", nil, "1.2.3"},
		{"git work tree", "", vcs(rev, "false"), "e681312"},
		{"dirty work tree", "", vcs(rev, "true"), "e681312-dirty"},
		{"go install of a tag", "", &debug.BuildInfo{Main: debug.Module{Version: "v1.4.0"}}, "1.4.0"},
		{"go install of a commit", "", &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261229143252-e681312a4b5c"}}, "e681312"},
		{"go install after a tag", "", &debug.BuildInfo{Main: debug.Module{Version: "v1.4.1-0.20261229143252-e681312a4b5c"}}, "e681312"},
		{"no VCS data", "", vcs("", ""), "dev"},
		{"no build data", "", nil, "dev"},
	}
	for _, c := range cases {
		if got := resolve(c.linked, c.bi); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestUserAgent checks the form of the User-Agent value.
func TestUserAgent(t *testing.T) {
	if got, want := UserAgent(), "D-PBX "+Version(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
