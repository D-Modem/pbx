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
| `packaging/linux/test.sh` | Installs, checks and removes the package in a container of a distribution. |
| `packaging/linux/scripts/` | The scripts that the package managers run at install, upgrade and removal. |
| `packaging/linux/dpbx.json` | The default configuration. It starts the setup wizard. |
| `packaging/linux/dpbx.env` | The settings file of the service. |
| `packaging/systemd/dpbx.service` | The systemd unit. |

## Contents of the package

| Path | Contents |
| --- | --- |
| `/usr/bin/dpbx`, `/usr/bin/dpbx-console` | The programs. `dpbx` is a static Go program, so the package has no dependencies. |
| `/usr/lib/systemd/system/dpbx.service` | The systemd unit |
| `/etc/dpbx/dpbx.json` | The default configuration (mode 0600). An upgrade does not replace it. |
| `/etc/default/dpbx` (deb), `/etc/sysconfig/dpbx` (rpm), `/etc/conf.d/dpbx` (Arch) | `DPBX_CONFIG` and `DPBX_ARGS` of the service |
| `/var/lib/dpbx` | The data folder (mode 0750) |
| `/usr/share/bash-completion/completions/dpbx` | The bash completion |
| `/usr/share/dpbx/`, `/usr/share/btop/themes/dpbx.theme` | The colors of nano, screen and btop |

The packages suggest `ffmpeg`, `sox`, `ghostscript` and `dahdi-tools`.
The package managers do not install them.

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
3. `packaging/linux/test.sh` runs in a container of each distribution
   of the architecture. QEMU runs the ARM containers.

| Architecture | Test containers |
| --- | --- |
| x86_64 | `debian:stable-slim`, `ubuntu:latest`, `fedora:latest`, `almalinux:latest`, `opensuse/leap:latest`, `archlinux:latest` |
| x86 | `debian:stable-slim` |
| aarch64 | `debian:stable-slim`, `ubuntu:latest`, `fedora:latest` |
| armv7 | `debian:stable-slim`, `ubuntu:latest` |

The test:

1. Installs the package with the package manager of the distribution,
   with no repositories.
2. Checks the files and their modes, and runs `dpbx -modules`.
3. Checks the unit with `systemd-analyze verify`, where the container
   has it.
4. Starts `dpbx` with the default configuration, and waits until the
   setup wizard writes `/run/dpbx/setup-code`.
5. Removes the package, and checks that the program and the unit go.

A pull request that changes `packaging/` runs the build and the test.
A push to `main` also puts all the packages and a `SHA256SUMS` file on
the `linux-latest` release. Each push replaces the release.

## Build on your computer

    CGO_ENABLED=0 GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o out/dpbx ./cmd/dpbx
    # nfpm: download from https://github.com/goreleaser/nfpm/releases
    DPBX_PKGVER=0_git$(date -u +%Y%m%d%H%M%S) packaging/linux/build.sh out/dpbx amd64
    docker run --rm -v "$PWD:/work" debian:stable-slim /work/packaging/linux/test.sh out/linux/amd64

## Not done yet

- A signed apt and dnf repository. It needs a GPG key in a repository
  secret. Then the system updates of D-PBX can find new versions.
