#!/bin/sh
# build.sh - make the dpbx packages for Debian and Ubuntu (deb), Fedora,
# RHEL and openSUSE (rpm) and Arch Linux (pkg.tar.zst) for one arch.
#
# Usage: build.sh BINARY GOARCH [GOARM]
#
# Run it from the repository root, on any Linux machine with nfpm
# (go install github.com/goreleaser/nfpm/v2/cmd/nfpm). nfpm needs no
# tools of the target distributions, so one machine makes the packages
# of all the arches. BINARY is the dpbx program for that arch. GOARCH
# and GOARM are the values that built it. The packages go to
# out/linux/<GOARCH><GOARM>/.
#
# Environment:
#   DPBX_PKGVER  The Alpine package version, for example
#                0_git20261223142407. Required. The other formats get
#                the same version with "." for "_" (0.git20261223142407):
#                deb does not permit "_", and Arch does not permit "-".
#   NFPM         The nfpm command (default nfpm).
set -eu

bin=${1:?usage: build.sh BINARY GOARCH [GOARM]}
goarch=${2:?usage: build.sh BINARY GOARCH [GOARM]}
goarm=${3:-}
: "${DPBX_PKGVER:?DPBX_PKGVER is not set}"
nfpm=${NFPM:-nfpm}

# nfpm names a 32-bit ARM arch "arm" and the ARM version: arm7 is
# armhf (deb), armv7hl (rpm) and armv7h (Arch).
DPBX_ARCH=$goarch$goarm
DPBX_VERSION=$(echo "$DPBX_PKGVER" | tr _ .)
export DPBX_ARCH DPBX_VERSION

# nfpm does not expand variables in the file paths of nfpm.yaml.
mkdir -p out/linux/stage
cp "$bin" out/linux/stage/dpbx

dest=out/linux/$DPBX_ARCH
mkdir -p "$dest"
for format in deb rpm archlinux; do
	"$nfpm" package --config packaging/linux/nfpm.yaml --packager "$format" --target "$dest"/
done
rm -r out/linux/stage
ls -l "$dest"
