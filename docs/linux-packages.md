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

Each package is available for 64-bit PCs (x86_64), 32-bit PCs (x86),
64-bit ARM (aarch64) and 32-bit ARM (armv7). The CI tests the packages
on each release of these distributions that is not at end of life.

The package manager also installs the programs that D-PBX uses: ffmpeg,
Ghostscript, Flite, eSpeak NG and SoX.

## Install

1. Download the package for your distribution and architecture from the
   [linux-latest release](https://github.com/D-Modem/pbx/releases/tag/linux-latest).

   On RHEL, AlmaLinux and Rocky Linux, first turn on EPEL and RPM Fusion.
   They have ffmpeg, Flite and SoX:

        sudo dnf install epel-release dnf-plugins-core
        sudo dnf config-manager --set-enabled crb   # powertools on version 8
        sudo dnf install https://mirrors.rpmfusion.org/free/el/rpmfusion-free-release-$(rpm -E %rhel).noarch.rpm

2. Install it:

        # Debian, Ubuntu
        sudo apt install ./dpbx_*_amd64.deb
        # Fedora, RHEL, AlmaLinux, Rocky Linux
        sudo dnf install ./dpbx-*.x86_64.rpm
        # openSUSE
        sudo zypper install --allow-unsigned-rpm ./dpbx-*.x86_64.rpm
        # Arch Linux
        sudo pacman -U ./dpbx-*-x86_64.pkg.tar.zst

3. Start the service:

        sudo systemctl enable --now dpbx

4. Open `http://<address of the server>/` in a browser. The setup code
   is in the log (`journalctl -u dpbx`). The
   [setup guide](setup.md) tells the steps.

The web GUI uses port 80. If a web server uses this port, change `addr`
in `/etc/dpbx/dpbx.json` before step 3.

## Updates

Download the new package and install it as in step 2. The upgrade keeps
your configuration and restarts a running service.

The packages are not in an apt or dnf repository yet, so the
[system updates](updates.md) of D-PBX do not find new versions.

## Remove

Remove the `dpbx` package with your package manager. The removal stops
the service. Your configuration in `/etc/dpbx` and your data in
`/var/lib/dpbx` stay.

The [technical details](linux-packages-details.md) tell how the
packages are made and tested.
