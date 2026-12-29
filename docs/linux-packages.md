# Linux packages

D-PBX has packages for the most used Linux distributions. Each package
installs D-PBX as a systemd service. The first start opens the setup
wizard in the web GUI.

| Distribution | Package |
| --- | --- |
| Debian, Ubuntu | `.deb` |
| Fedora, RHEL, AlmaLinux, Rocky Linux, openSUSE | `.rpm` |
| Arch Linux | `.pkg.tar.zst` |
| Alpine Linux | `.apk`, from the signed repository ([packages.md](packages.md)) |

Each package is available for 64-bit PCs (x86_64), 32-bit PCs (x86)
and 64-bit ARM (aarch64). The CI tests the packages
on each release of these distributions that is not at end of life.

The package manager also installs the programs that D-PBX uses: ffmpeg,
Ghostscript, Flite, eSpeak NG and SoX.

## Install

Add the D-Modem repository, then install `dpbx` with your package
manager. The repository is signed, and your package manager installs
the dependencies and finds new versions with your other updates.
[Linux packages](https://d-modem.github.io/linux/) on the D-Modem site
gives the steps for each distribution.

On RHEL, AlmaLinux and Rocky Linux, first turn on EPEL and RPM Fusion.
They have ffmpeg, Flite and SoX:

    sudo dnf install epel-release dnf-plugins-core
    sudo dnf config-manager --set-enabled crb   # powertools on version 8
    sudo dnf install https://mirrors.rpmfusion.org/free/el/rpmfusion-free-release-$(rpm -E %rhel).noarch.rpm

Then start the service:

    sudo systemctl enable --now dpbx

Open `http://<address of the server>/` in a browser. The setup code is
in the log (`journalctl -u dpbx`). The [setup guide](setup.md) tells
the steps.

The web GUI uses port 80. If a web server uses this port, change `addr`
in `/etc/dpbx/dpbx.json` before you start the service.

### Without the repository

The [linux-latest release](https://github.com/D-Modem/pbx/releases/tag/linux-latest)
has the package files of the newest build. Install a file with your
package manager, for example `sudo apt install ./dpbx_*_amd64.deb` or
`sudo dnf install ./dpbx-*.x86_64.rpm`. You must then install new
versions yourself.

The release also has the Alpine packages. The name of each `.apk` file
ends with its architecture, for example `dpbx-<version>-r0.x86_64.apk`.
Put `d-modem-alpine.pub` in `/etc/apk/keys`, then install the files of
your architecture, for example
`apk add ./dpbx-*.x86_64.apk ./dpbx-openrc-*.x86_64.apk ./d-modem-keys-*.x86_64.apk`.
The [apk repository](packages.md) is the better method, because it
gives you updates.

## Updates

With the repository, new versions come with your other updates
(`apt upgrade`, `dnf upgrade`, `zypper update`, `pacman -Syu`), and the
[system updates](updates.md) of D-PBX find them. An upgrade keeps your
configuration and restarts a running service.

## Remove

Remove the `dpbx` package with your package manager. The removal stops
the service. Your configuration in `/etc/dpbx` and your data in
`/var/lib/dpbx` stay.

The [technical details](linux-packages-details.md) tell how the
packages are made and tested.
