// Package sandbox runs the helper programs of D-PBX (ffmpeg,
// ghostscript, the speech programs, whisper, the modem programs and the
// scripts) with limits, so that a bad input file or a runaway program
// cannot take the CPU, the memory or the network from the calls.
//
// On Linux, each helper runs:
//
//   - in a cgroup v2 of its profile, with a memory limit, a CPU limit
//     and a limit on the number of processes;
//   - in a network namespace of its own, with no network, unless the
//     profile permits the network;
//   - with a private temporary folder (TMPDIR) that is removed after it;
//   - in a process group of its own, killed when D-PBX stops.
//
// Setup turns the sandbox on. Until then, and on other systems, Apply
// changes nothing.
package sandbox

import (
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"sync"
)

// The profiles of the helpers.
const (
	Media  = "media"  // ffmpeg, sox, ghostscript, the speaking clock
	Stream = "stream" // the music-on-hold streams (ffmpeg on a URL); with network
	Speech = "speech" // the text-to-speech programs
	ASR    = "asr"    // the speech recognition programs (whisper)
	Script = "script" // the modem programs and the cluster hooks; with network
	Login  = "login"  // dmodem-login for each modem call; with network
)

// Limits are the limits of one profile.
type Limits struct {
	// MemoryMB is the memory limit in MiB; 0: no limit.
	MemoryMB int `json:"memory_mb"`
	// CPUPercent is the CPU limit in percent of one CPU, for all the
	// programs of the profile together; 0: no limit.
	CPUPercent int `json:"cpu_percent"`
	// Pids is the limit of processes and threads; 0: no limit.
	Pids int `json:"pids"`
	// Network permits the network. false: the program has no network.
	Network bool `json:"network"`
}

// Config is the "sandbox" object of the configuration file.
type Config struct {
	// Off turns the sandbox off: the helpers run with no limits.
	Off bool `json:"off"`
	// Profiles change the limits of the profiles, by name. A profile
	// that is not given keeps its default limits.
	Profiles map[string]Limits `json:"profiles"`
}

// Defaults are the default limits of the profiles.
var Defaults = map[string]Limits{
	Media:  {MemoryMB: 512, CPUPercent: 100, Pids: 64},
	Stream: {MemoryMB: 256, CPUPercent: 50, Pids: 32, Network: true},
	Speech: {MemoryMB: 256, CPUPercent: 50, Pids: 32},
	ASR:    {MemoryMB: 2048, CPUPercent: 200, Pids: 64},
	Script: {MemoryMB: 256, CPUPercent: 50, Pids: 64, Network: true},
	Login:  {MemoryMB: 256, CPUPercent: 50, Pids: 128, Network: true},
}

// profiles merges the profiles of a setting with the defaults.
func (c Config) profiles() map[string]Limits {
	out := maps.Clone(Defaults)
	maps.Copy(out, c.Profiles)
	return out
}

// box is the state of the sandbox after Setup.
type box struct {
	limits  map[string]Limits
	cgroups map[string]string // the cgroup folder of each profile; none: no cgroups
	netns   bool              // the system can make network namespaces
	userns  bool              // a network namespace needs a user namespace (not root)
}

// current is the sandbox of the process; nil: off.
var (
	mu      sync.RWMutex
	current *box
)

// Setup turns the sandbox on with a setting. It finds what the system
// permits: a part that the system does not permit is off, and the log
// tells it. Setup is for the start of D-PBX.
//
//   - cfg: the setting.
//   - log: the logger; nil for the default.
func Setup(cfg Config, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	mu.Lock()
	defer mu.Unlock()
	current = nil
	if cfg.Off {
		return
	}
	current = setup(cfg.profiles(), log)
}

// Apply prepares a command for its profile. Call it before Start, and
// call the returned function after Wait: it removes the temporary
// folder. An unknown profile, or a sandbox that is off, changes
// nothing.
//
//   - cmd: the command; Apply changes its SysProcAttr and its Env.
//   - profile: Media, Stream, Speech, ASR, Script or Login.
func Apply(cmd *exec.Cmd, profile string) (done func()) {
	mu.RLock()
	b := current
	mu.RUnlock()
	if b == nil {
		return func() {}
	}
	l, ok := b.limits[profile]
	if !ok {
		return func() {}
	}
	tmp, err := os.MkdirTemp("", "dpbx-"+profile+"-")
	if err != nil {
		tmp = ""
	} else {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
	}
	closeFD := b.apply(cmd, profile, l)
	return func() {
		closeFD()
		if tmp != "" {
			os.RemoveAll(tmp)
		}
	}
}

// Status tells what the sandbox does, for the log and the tests: on,
// with cgroups, with network namespaces.
func Status() (on, cgroups, netns bool) {
	mu.RLock()
	defer mu.RUnlock()
	if current == nil {
		return false, false, false
	}
	return true, len(current.cgroups) > 0, current.netns
}
