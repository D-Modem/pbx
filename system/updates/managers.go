package updates

import (
	"errors"
	"os/exec"
	"regexp"
	"strings"
)

// Manager is a package manager: the commands that read the package
// indexes, list the updates and install them.
type Manager struct {
	Name    string
	Refresh []string // reads the package indexes again; nil: List does it
	List    []string // lists the updates
	Upgrade []string // installs all the updates, with no questions
	// Parse reads the output of List.
	Parse func(out string) []Package
	// ListOK tells if an error of List is a good result (dnf and yum
	// exit with 100 when they find updates). nil: no error is good.
	ListOK func(err error) bool
	// Reboot matches the names of the packages that need a restart of
	// the machine: the kernels, their modules and the firmware.
	Reboot *regexp.Regexp
}

// Managers are the package managers that the checker knows, in the
// order that Detect tries them.
var Managers = []Manager{
	{
		Name:    "apk",
		Refresh: []string{"apk", "update", "--quiet"},
		List:    []string{"apk", "list", "-u"},
		Upgrade: []string{"apk", "upgrade", "--no-interactive"},
		Parse:   parseAPK,
		Reboot:  regexp.MustCompile(`^(linux-(lts|virt|edge|rpi|stable)|linux-firmware.*|dahdi-linux.*|.*-akms)$`),
	},
	{
		Name:    "apt",
		Refresh: []string{"apt-get", "update", "-qq"},
		List:    []string{"apt", "list", "--upgradable"},
		Upgrade: []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "-y", "-o", "Dpkg::Options::=--force-confold", "upgrade"},
		Parse:   parseAPT,
		Reboot:  regexp.MustCompile(`^(linux-image-.*|linux-firmware|dahdi-.*-dkms|.*-dkms|libc6|systemd)$`),
	},
	{
		Name:    "dnf",
		List:    []string{"dnf", "-q", "--refresh", "check-update"},
		Upgrade: []string{"dnf", "-y", "upgrade"},
		Parse:   parseDNF,
		ListOK:  exit100,
		Reboot:  regexp.MustCompile(`^(kernel(-core|-modules.*)?|linux-firmware|glibc|systemd|dahdi-.*)$`),
	},
	{
		Name:    "yum",
		List:    []string{"yum", "-q", "check-update"},
		Upgrade: []string{"yum", "-y", "update"},
		Parse:   parseDNF,
		ListOK:  exit100,
		Reboot:  regexp.MustCompile(`^(kernel(-core|-modules.*)?|linux-firmware|glibc|systemd|dahdi-.*)$`),
	},
	{
		Name:    "zypper",
		Refresh: []string{"zypper", "--non-interactive", "--quiet", "refresh"},
		List:    []string{"zypper", "--non-interactive", "--quiet", "list-updates"},
		Upgrade: []string{"zypper", "--non-interactive", "update"},
		Parse:   parseZypper,
		Reboot:  regexp.MustCompile(`^(kernel-.*|kernel-firmware.*|glibc|systemd|dahdi-.*)$`),
	},
	{
		Name:    "pacman",
		Refresh: []string{"pacman", "-Sy", "--noconfirm"},
		List:    []string{"pacman", "-Qu"},
		Upgrade: []string{"pacman", "-Su", "--noconfirm"},
		Parse:   parsePacman,
		ListOK:  exit1Empty,
		Reboot:  regexp.MustCompile(`^(linux(-lts|-zen|-hardened)?|linux-firmware.*|glibc|systemd|dahdi-.*)$`),
	},
}

// The programs that tell which manager the system has, by manager name.
var managerProgram = map[string]string{"apk": "apk", "apt": "apt-get", "dnf": "dnf", "yum": "yum", "zypper": "zypper", "pacman": "pacman"}

// Detect returns the manager of the system: the first of Managers with
// its program in PATH. It returns false if the system has none.
func Detect() (Manager, bool) {
	for _, m := range Managers {
		if _, err := exec.LookPath(managerProgram[m.Name]); err == nil {
			return m, true
		}
	}
	return Manager{}, false
}

// Lookup returns the manager with a name.
func Lookup(name string) (Manager, bool) {
	for _, m := range Managers {
		if m.Name == name {
			return m, true
		}
	}
	return Manager{}, false
}

// exitCode returns the exit status of a program, or -1.
func exitCode(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// exit100 accepts the exit status 100 of "dnf check-update": the
// system has updates.
func exit100(err error) bool { return exitCode(err) == 100 }

// exit1Empty accepts the exit status 1 of "pacman -Qu": the system has
// no updates.
func exit1Empty(err error) bool { return exitCode(err) == 1 }

// splitVersion splits "name-1.2.3-r0" of apk into the name and the
// version: the version is the last two parts after a dash.
func splitVersion(s string) (name, version string, ok bool) {
	r := strings.LastIndexByte(s, '-')
	if r <= 0 || r+2 > len(s) || s[r+1] != 'r' {
		return "", "", false
	}
	v := strings.LastIndexByte(s[:r], '-')
	if v <= 0 {
		return "", "", false
	}
	return s[:v], s[v+1:], true
}

// parseAPK reads "apk list -u":
//
//	musl-1.2.5-r9 x86_64 {musl} (MIT) [upgradable from: musl-1.2.5-r8]
func parseAPK(out string) []Package {
	var pkgs []Package
	for line := range strings.Lines(out) {
		first, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		name, ver, ok := splitVersion(first)
		if !ok {
			continue // a warning, not a package
		}
		p := Package{Name: name, Available: ver}
		if _, from, ok := strings.Cut(rest, "[upgradable from: "); ok {
			from, _, _ = strings.Cut(from, "]")
			_, p.Installed, _ = splitVersion(from)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

// parseAPT reads "apt list --upgradable":
//
//	libc6/noble-updates 2.39-0ubuntu8.4 amd64 [upgradable from: 2.39-0ubuntu8.3]
func parseAPT(out string) []Package {
	var pkgs []Package
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.Contains(f[0], "/") {
			continue // "Listing..." or a warning
		}
		name, _, _ := strings.Cut(f[0], "/")
		p := Package{Name: name, Available: f[1]}
		if _, from, ok := strings.Cut(line, "[upgradable from: "); ok {
			p.Installed, _, _ = strings.Cut(from, "]")
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

// parseDNF reads "dnf check-update": "name.arch version repo" lines,
// until the list of obsolete packages.
//
//	kernel-core.x86_64   6.12.5-200.fc41   updates
func parseDNF(out string) []Package {
	var pkgs []Package
	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "Obsoleting") || strings.HasPrefix(line, "Security:") {
			break
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		dot := strings.LastIndexByte(f[0], '.')
		if dot <= 0 {
			continue
		}
		pkgs = append(pkgs, Package{Name: f[0][:dot], Available: f[1]})
	}
	return pkgs
}

// parseZypper reads the table of "zypper list-updates":
//
//	S | Repository | Name   | Current Version | Available Version | Arch
//	v | repo-oss   | glibc  | 2.40-1.1        | 2.40-2.1          | x86_64
func parseZypper(out string) []Package {
	var pkgs []Package
	for line := range strings.Lines(out) {
		f := strings.Split(line, "|")
		if len(f) < 6 || strings.TrimSpace(f[0]) != "v" {
			continue
		}
		pkgs = append(pkgs, Package{Name: strings.TrimSpace(f[2]),
			Installed: strings.TrimSpace(f[3]), Available: strings.TrimSpace(f[4])})
	}
	return pkgs
}

// parsePacman reads "pacman -Qu": "name old -> new".
func parsePacman(out string) []Package {
	var pkgs []Package
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 4 || f[2] != "->" {
			continue
		}
		pkgs = append(pkgs, Package{Name: f[0], Installed: f[1], Available: f[3]})
	}
	return pkgs
}
