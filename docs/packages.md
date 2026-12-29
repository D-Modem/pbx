# Alpine packages

The D-PBX packages for Alpine Linux are in the shared apk repository of
the D-Modem suite, with dmodem-login and the BBS
([d-modem.github.io/packages](https://d-modem.github.io/packages/)). The
CI makes the packages from each commit on `main`, signs them, and
stores them in the `gh-pages` branch of this repository. Then the
shared repository collects them. The D-PBX distribution uses
the shared repository. You can also add it to a standard Alpine system.

For Debian, Ubuntu, Fedora, RHEL, openSUSE and Arch Linux, see
[Linux packages](linux-packages.md).

## Install

1. Get the public signing key. Put it in `/etc/apk/keys`:

        wget -O /etc/apk/keys/d-modem-alpine.pub \
          https://d-modem.github.io/apk/keys/d-modem-alpine.pub

2. Add the repository of your Alpine branch. Use `edge` on Alpine edge:

        echo "https://d-modem.github.io/apk/v$(cut -d. -f1,2 /etc/alpine-release)/d-modem" \
          >> /etc/apk/repositories

3. Install D-PBX and start the service:

        apk update
        apk add dpbx
        rc-update add dpbx default
        rc-service dpbx start

The [setup wizard](setup.md) starts when the configuration has no web
password. The [system updates](updates.md) find new D-PBX packages from
then on.

## Packages

| Package | Contents |
| --- | --- |
| `dpbx` | The `dpbx` and `dpbx-console` programs in `/usr/bin`, the folders `/etc/dpbx` and `/var/lib/dpbx`, the bash prompt (`/etc/bash/dpbx.sh`) and the message of the day (`/etc/profile.d/dpbx-motd.sh`). See [The shell](console.md#the-shell). |
| `dpbx-openrc` | The OpenRC service (`/etc/init.d/dpbx`, `/etc/conf.d/dpbx`). apk installs it when OpenRC is installed. |
| `d-modem-keys` | The public signing key in `/etc/apk/keys`. `dpbx` needs it, so apk keeps the key up to date. |
| `dpbx-setup` | The setup wizard of the install CD. Only the live system of the CD installs it. It does not run on an installed system ([install-details.md](install-details.md#the-live-system-of-the-cd)). |

dmodem-login and the D-Modem BBS have their own repositories
([login-bbs.md](login-bbs.md)). The same key signs them.

The helper programs (for example `ffmpeg`, `sox` and `ghostscript`) are
in the Alpine repositories. Install the ones that your configuration uses.

## Signing key

One RSA key signs the packages and the indexes of all D-Modem apk
repositories: D-PBX and the [DAHDI packages](https://d-modem.github.io/dahdi-alpine/).
The public key is `packaging/alpine/keys/d-modem-alpine.pub` in
this repository. The private key is the `APK_BUILD_PRIVATE_KEY` secret of
the repository. Only the Packages workflow on `main` can read it.

The build stops when the secret is not the private half of the public
key in the repository.

## Architectures and branches

| Item | Values |
| --- | --- |
| Architectures | `x86_64`, `x86`, `aarch64`. The `armv7` build is paused. |
| Alpine branches | Each branch that is not at end of life, and `edge` |
| Version | `0_git<time of the commit, UTC>`, for example `0_git20261223142407`. |

`dpbx` is a static program, so the same package works on all branches.
Each branch gets its own index, made by the `apk` of that branch. The
repository keeps the 3 newest versions of each package.

## CI

The Packages workflow (`.github/workflows/packages.yml`):

- A pull request that changes `packaging/` builds and tests the packages.
  A throwaway key signs them. It publishes nothing.
- A push to `main` builds the packages, and signs them with
  `APK_BUILD_PRIVATE_KEY`. Then it stores them in the `gh-pages`
  branch and starts the shared repository, which serves them. The
  D-PBX site does not serve the `gh-pages` branch.

The steps for each architecture:

1. `go build` makes a static `dpbx` and `dpbx-setup`.
   The Go module cache stays between runs.
2. `packaging/alpine/build.sh` runs `abuild` in an Alpine container of
   the newest stable branch. The `aarch64` job runs on an ARM runner.
3. `packaging/alpine/test.sh` installs the packages in a clean container
   of each branch. `apk` checks the signatures. Then the test runs
   `dpbx -modules`, and checks that `dpbx-setup` stops on a system that
   is not the CD.
4. For x86_64, a push to `main` builds the install CD from the packages
   and boots it in QEMU. A pull request does not build the CD
   ([install-details.md](install-details.md#build-the-cd)).

`packaging/alpine/publish.sh` adds the packages to the repository of a
branch, removes old versions, and signs the new index.

## Paused architectures

The `armv7` build is paused. The runners have no 32-bit ARM, and QEMU
makes the job much slower than the others. The repository does not get
new `armv7` packages. To start the build again, remove the `#` from the
`armv7` entry of the `build` matrix in `.github/workflows/packages.yml`.
