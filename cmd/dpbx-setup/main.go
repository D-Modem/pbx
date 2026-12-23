// Command dpbx-setup is the setup wizard of the D-PBX install CD.
//
// With no option, it shows the wizard on its terminal and lets SSH
// sessions show the same wizard. With -autoinstall FILE, it reads the
// answers from a cloud-init file. docs/install.md tells how to use it.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/D-Modem/pbx/system/installer"
)

// options are the command-line options.
type options struct {
	auto    string // a cloud-init file
	text    bool   // no wizard: the log goes to standard output
	target  string
	work    string
	socket  string
	serve   bool
	attach  bool
	sshHelp string // the file with the SSH password of the installer user
	setPW   bool
	cdList  bool // print the packages of the CD repository, then exit
	cdBoot  bool // print the kernel options of the CD, then exit
}

func main() {
	var o options
	flag.StringVar(&o.auto, "autoinstall", "", "read the answers from this cloud-init `file` (#cloud-config with autoinstall)")
	flag.BoolVar(&o.text, "text", false, "with -autoinstall: no wizard; write the log to standard output")
	flag.StringVar(&o.target, "target", "/mnt", "the mount point of the new system")
	flag.StringVar(&o.work, "work", "/run/dpbx-setup", "the folder for the state of the installer")
	flag.StringVar(&o.socket, "socket", "/run/dpbx-setup/wizard.sock", "the socket of the shared wizard")
	flag.BoolVar(&o.serve, "serve", false, "run the shared wizard for the terminals that attach")
	flag.BoolVar(&o.attach, "attach", false, "show the shared wizard on this terminal")
	flag.StringVar(&o.sshHelp, "ssh-password", "/run/dpbx-setup/ssh-password", "the `file` with the password of the installer user for SSH")
	flag.BoolVar(&o.setPW, "set-ssh-password", false, "give the installer user a new random password for SSH, then exit")
	flag.BoolVar(&o.cdList, "cd-packages", false, "print the packages that the repository of the CD must have, then exit")
	flag.BoolVar(&o.cdBoot, "cd-cmdline", false, "print the kernel options of the D-PBX look for the CD, then exit")
	flag.Parse()

	// The ISO build (packaging/iso) gets the package list and the
	// kernel options here. It does not run on the CD, so this comes
	// before the check of the CD.
	switch {
	case o.cdList:
		fmt.Println(strings.Join(installer.CDPackages(basePackages()), "\n"))
		return
	case o.cdBoot:
		fmt.Println(installer.BootOptions())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dpbx-setup:", err)
		os.Exit(1)
	}
}

// run starts the mode of the options.
//
//   - ctx: the life of the command.
//   - o: the options.
//   - out: standard output.
func run(ctx context.Context, o options, out io.Writer) error {
	if err := os.MkdirAll(o.work, 0o700); err != nil {
		return err
	}
	live := installer.ReadLive()
	// The wizard erases disks: it runs only on the install CD, never on
	// an installed system. DPBX_SETUP_ANYWHERE=1 is for the tests of
	// the CD in a VM or a container.
	if !live.CD && !o.attach && os.Getenv("DPBX_SETUP_ANYWHERE") != "1" {
		return fmt.Errorf("this is not the D-PBX install CD: dpbx-setup runs only from the CD")
	}
	switch {
	case o.setPW:
		return setSSHPassword(o.sshHelp)
	case o.attach:
		return attach(ctx, o.socket)
	case o.text:
		if o.auto == "" {
			return fmt.Errorf("-text needs -autoinstall")
		}
		return runText(ctx, o, live, out)
	case o.serve:
		return serve(ctx, o, live)
	}
	return local(ctx, o, live)
}

// newEngine returns the engine of a plan with the paths of the CD.
//
//   - o: the options.
//   - p: the plan.
//   - log: gets each line of the log.
func newEngine(o options, p *installer.Plan, log func(string)) *installer.Engine {
	return &installer.Engine{Plan: p, Run: installer.Exec{}, Target: o.target, Work: o.work,
		RepoFile: "/etc/apk/repositories", KeysDir: "/etc/apk/keys", Assets: "/usr/share/dpbx-setup",
		Base: basePackages(), Log: log}
}

// basePackages returns the base package list of the CD
// (/usr/share/dpbx-setup/packages, one name on each line), or nil for
// the default list.
func basePackages() []string {
	b, err := os.ReadFile("/usr/share/dpbx-setup/packages")
	if err != nil {
		return nil
	}
	return strings.Fields(string(b))
}

// runText installs from a cloud-init file with no wizard.
//
//   - o: the options.
//   - live: the CD.
//   - out: gets the log.
func runText(ctx context.Context, o options, live installer.Live, out io.Writer) error {
	p, err := loadAuto(o.auto, live)
	if err != nil {
		return err
	}
	e := newEngine(o, p, func(l string) { fmt.Fprintln(out, l) })
	return e.Install(ctx)
}

// loadAuto reads a cloud-init file and finds its disk.
//
//   - path: the file.
//   - live: the CD.
func loadAuto(path string, live installer.Live) (*installer.Plan, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, dm, err := installer.ParseCloudConfig(b, installer.NewPlan(live.Boot, live.Channel))
	if err != nil {
		return nil, err
	}
	if p.Disk, err = dm.Resolve(installer.ListDisks("/sys/block", live.Skip)); err != nil {
		return nil, err
	}
	return p, nil
}
