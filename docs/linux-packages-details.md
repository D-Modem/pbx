# Linux packages: technical details

This page tells how the CI makes and tests the deb, rpm and Arch Linux
packages of D-PBX. To install them, see
[linux-packages.md](linux-packages.md). The Alpine packages have their
own page ([packages.md](packages.md)).

## Files

| File | Purpose |
| --- | --- |
| `packaging/linux/nfpm.yaml` | The [nFPM](https://nfpm.goreleaser.com/) configuration. One file makes the three formats. |
| `packaging/linux/build.sh` | Runs nFPM for one architecture. |
| `packaging/linux/distros.py` | Prints the test containers: each release that is not at end of life. |
| `packaging/linux/test-all.sh` | Runs `test.sh` in each container that has the architecture. |
| `packaging/linux/test.sh` | Installs, checks and removes the package in a container of a distribution. |
| `packaging/linux/publish.sh` | Adds the packages to `linux/` of the `gh-pages` branch, and keeps the newest 3 versions. |
| `packaging/linux/keys/d-modem-packages.asc` | The public key of the repositories. |
| `packaging/linux/scripts/` | The scripts that the package managers run at install, upgrade and removal. |
| `packaging/linux/dpbx.json` | The default configuration. It starts the setup wizard. |
| `packaging/linux/dpbx.env` | The settings file of the service. |
| `packaging/systemd/dpbx.service` | The systemd unit. |

## Contents of the package

| Path | Contents |
| --- | --- |
| `/usr/bin/dpbx`, `/usr/bin/dpbx-console` | The programs. `dpbx` is a static Go program. |
| `/usr/lib/systemd/system/dpbx.service` | The systemd unit |
| `/etc/dpbx/dpbx.json` | The default configuration (mode 0600). An upgrade does not replace it. |
| `/etc/default/dpbx` (deb), `/etc/sysconfig/dpbx` (rpm), `/etc/conf.d/dpbx` (Arch) | `DPBX_CONFIG` and `DPBX_ARGS` of the service |
| `/var/lib/dpbx` | The data folder (mode 0750) |
| `/usr/share/bash-completion/completions/dpbx` | The bash completion |
| `/usr/share/dpbx/`, `/usr/share/btop/themes/dpbx.theme` | The colors of nano, screen and btop |

## Dependencies

`dpbx` is a static program, but it needs the CA certificates (TLS) and
the time zone data of the system. The helper programs are the same as
on a new D-PBX system on Alpine (`BasePackages` in
`system/installer/engine.go`).

| Program | Use | deb | rpm | Arch Linux |
| --- | --- | --- | --- | --- |
| CA certificates | TLS | `Depends: ca-certificates` | `Requires: ca-certificates` | `depends` |
| Time zone data | Time conditions, call records | `Depends: tzdata` | `Requires: (tzdata or timezone)` | `depends` |
| `ffmpeg` | Music on hold, prompts | `Recommends` | `Recommends: (ffmpeg or ffmpeg-free or /usr/bin/ffmpeg)` | `depends` |
| `gs` (Ghostscript) | Fax | `Recommends` | `Recommends` | `depends` |
| `flite`, `espeak-ng` | Text-to-speech | `Recommends` | `Recommends` | `depends` |
| `sox` | Audio conversion | `Recommends` | `Recommends` | `depends` |
| `dahdi-tools` | Telephony cards | `Suggests` | `Suggests` | `optdepends` |

- apt, dnf and zypper install `Recommends` by default. The
  administrator can leave them out (`apt install --no-install-recommends`,
  `dnf install --setopt=install_weak_deps=False`).
- dnf and zypper skip a `Recommends` that no enabled repository has, so
  the install never stops. ffmpeg has other names: `ffmpeg` in RPM
  Fusion, `ffmpeg-free` in Fedora, and `ffmpeg-7` in openSUSE, which
  zypper finds by the file name. dnf 5 does not find a weak dependency
  by its file name, so the package names come first. openSUSE has
  `timezone` in place of `tzdata`.
- RHEL, AlmaLinux and Rocky Linux have ffmpeg, Flite and SoX only in
  EPEL and RPM Fusion. These have no 32-bit packages, so on the 32-bit
  x86 images of AlmaLinux the test only expects Ghostscript.
- pacman does not install optional dependencies, so the helpers are
  `depends` on Arch Linux.

The packages do not have the boot logo, the bash prompt, the message of
the day and the setup wizard of the install CD. These files are only for
the D-PBX distribution.

## The systemd unit

The unit does the same work as the OpenRC service of Alpine
(`packaging/openrc/dpbx.initd`):

| Setting | Purpose |
| --- | --- |
| `Delegate=yes` | D-PBX can make child cgroups for its helper programs ([sandbox.md](sandbox.md)). |
| `CPUWeight=1000`, `MemoryLow=256M` | The calls get the CPU first, and the kernel takes memory from D-PBX last. |
| `Restart=always`, `RestartSec=2` | systemd starts D-PBX again after a stop. |
| `ExecReload` | `systemctl reload dpbx` sends `SIGHUP`. |
| `KillMode=control-group` | A stop also stops the helper programs. |

The service runs as root, as on Alpine. D-PBX needs root to install
system updates and to use the telephony cards.

## Install scripts

| Event | Action |
| --- | --- |
| New install | `systemctl daemon-reload`. The service does not start: the administrator enables it. |
| Upgrade | `systemctl daemon-reload`, then `systemctl try-restart dpbx` |
| Removal | `systemctl disable --now dpbx`, then `systemctl daemon-reload` |

The scripts do nothing to systemd when systemd does not run, for
example in a container. Each package manager gives other arguments to
the scripts. The comments in the scripts tell them.

## Versions

The version comes from the Alpine version of the same build, with `.`
in place of `_`: Alpine `0_git20261223142407` is `0.git20261223142407`.
Debian does not permit `_` in a version, and Arch Linux does not permit
`-`. The package release is always `1`.

| Go arch | deb | rpm | Arch Linux |
| --- | --- | --- | --- |
| `amd64` | `amd64` | `x86_64` | `x86_64` |
| `386` | `i386` | `i386` | `i686` |
| `arm64` | `arm64` | `aarch64` | `aarch64` |
| `arm` (`GOARM=7`) | `armhf` | `armv7hl` | `armv7h` |

## CI

The Packages workflow (`.github/workflows/packages.yml`) makes these
packages in the same job as the Alpine packages, for each architecture:

1. The job downloads the nFPM release binary (`NFPM_VERSION`) and
   checks it with `NFPM_SHA256`. `go install` needs a newer Go than
   `go.mod`.
2. `packaging/linux/build.sh` makes the three packages from the `dpbx`
   program of the job. nFPM needs no tools of the distributions, so
   this step takes some seconds.
3. `packaging/linux/test-all.sh` runs `packaging/linux/test.sh` in a
   container of each distribution of the architecture. It runs one
   container for each CPU at the same time (`JOBS`). The `aarch64` job
   runs on an ARM runner (`ubuntu-24.04-arm`), because QEMU is too slow
   for all the containers. The `armv7` job is paused
   ([packages.md](packages.md#paused-architectures)).

`packaging/linux/distros.py` makes the list of test containers in the
`plan` job. It reads the releases that are not at end of life from the
[endoflife.date](https://endoflife.date) API, as the Alpine branches
come from `releases.json` of Alpine. A new release goes into the test
at the next run, and a release goes out of it at its end of life.

| Distribution | Container image | Releases |
| --- | --- | --- |
| Debian | `debian:<release>-slim` | Each release that is not at end of life |
| Ubuntu | `ubuntu:<release>` | The same |
| Fedora | `fedora:<release>` | The same |
| AlmaLinux | `almalinux:<release>` | The same |
| Rocky Linux | `rockylinux/rockylinux:<release>` | The same |
| openSUSE Leap | `opensuse/leap:<release>` | The same |
| Arch Linux | `archlinux:latest` | Rolling |
| openSUSE Tumbleweed | `opensuse/tumbleweed:latest` | Rolling |

`packaging/linux/test-all.sh` skips a container that has no image for
the architecture (`docker manifest inspect`). For example, Ubuntu and
Fedora have no x86 images, and Fedora has no armv7 images. `SKIP` in the workflow
names the tests that the job does not run: the armv7 port of
Tumbleweed is a community port, and its repository serves files that
do not match its index. The step summary of each job shows a table of
the results.

The test:

1. Upgrades the container, as on a usual system that is up to date.
   Then it installs the package with the package manager of the
   distribution, which gets the dependencies from the repositories of
   the distribution. On RHEL clones, the test first turns on EPEL, CRB
   (PowerTools on version 8) and RPM Fusion. The container images turn
   off `Recommends` for dnf and zypper, so the test turns them on.
2. Checks the files and their modes, the CA certificates, the time zone
   data and the helper programs, and runs `dpbx -modules`.
3. Checks the unit with `systemd-analyze verify`, where the container
   has it.
4. Starts `dpbx` with the default configuration, and waits until the
   setup wizard writes `/run/dpbx/setup-code`.
5. Removes the package, and checks that the program and the unit go.

A pull request that changes `packaging/` runs the build and the test.
A push to `main` also:

- Puts all the packages and a `SHA256SUMS` file on the `linux-latest`
  release. Each push replaces the release.
- Adds the packages to `linux/` of the `gh-pages` branch
  (`packaging/linux/publish.sh`, in the `publish` job), and starts the
  shared repositories of the suite. `tools/linux-merge.sh` of
  D-Modem/D-Modem.github.io signs them and makes the apt, rpm and
  pacman repositories at <https://d-modem.github.io/linux/>.

## Build on your computer

    CGO_ENABLED=0 GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o out/dpbx ./cmd/dpbx
    # nfpm: download from https://github.com/goreleaser/nfpm/releases
    DPBX_PKGVER=0_git$(date -u +%Y%m%d%H%M%S) packaging/linux/build.sh out/dpbx amd64
    docker run --rm -v "$PWD:/work" debian:stable-slim /work/packaging/linux/test.sh out/linux/amd64

## Signing key

One OpenPGP key (RSA 4096) signs the deb, rpm and Arch Linux
repositories. The shared repository signs the packages and the indexes.
The packages in this repository have no signature. The Alpine
repositories use their own key
([packages.md](packages.md#signing-key)).

| Item | Value |
| --- | --- |
| Public key | `packaging/linux/keys/d-modem-packages.asc` |
| Fingerprint | `78D0 D208 6C40 0F65 FE38  B22D 820C EEA4 F1EE E839` |
| User ID | `D-Modem Packages <321592+Neo-Desktop@users.noreply.github.com>` |
| Expires | 2031-12-25 |
| Secrets | `PKG_GPG_PRIVATE_KEY` (the armored private key) and `PKG_GPG_PASSPHRASE` |
