#!/bin/sh
# build-iso.sh - make the D-PBX install CD for one arch with mkimage.sh
# of Alpine.
#
# Usage: build-iso.sh
#
# Run it as root in an Alpine container of the target arch, with the
# repository at /work. It needs the packages of build.sh in
# /work/out/apk/<arch>/ and their public key in /work/out/keys/. The ISO
# goes to /work/out/iso/dpbx-<version>-<arch>.iso.
#
# Environment:
#   DPBX_PKGVER            The D-PBX version, for example 0_git20261223142407.
#                          Required.
#   DPBX_CHANNEL           "stable" (default) or "edge".
#   APK_BUILD_PRIVATE_KEY  The private key that signs the repository of the
#                          CD and the modloop. If it is not set, the
#                          script makes a throwaway key.
#   ABUILD_KEY_NAME        The name of the key (default d-modem-alpine).
set -eu

WORK=/work
: "${DPBX_PKGVER:?DPBX_PKGVER is not set}"
keyname=${ABUILD_KEY_NAME:-d-modem-alpine}
arch=$(apk --print-arch)
branch=$(cut -d. -f1,2 /etc/alpine-release)
mirror=https://dl-cdn.alpinelinux.org/alpine/v$branch
iso=$WORK/packaging/iso
build=/tmp/iso
mkdir -p "$build"/keys "$WORK"/out/iso

apk add --quiet abuild alpine-conf apk-tools fakeroot syslinux xorriso squashfs-tools \
	grub grub-efi mtools dosfstools curl

# The scripts of mkimage come from aports, at the branch of this
# container. The D-PBX profile comes next to them.
mkdir -p "$build"/scripts
for f in mkimage.sh mkimg.base.sh mkimg.standard.sh; do
	curl -fsSL -o "$build/scripts/$f" \
		"https://raw.githubusercontent.com/alpinelinux/aports/$branch-stable/scripts/$f"
done
cp "$iso"/mkimg.dpbx.sh "$iso"/genapkovl-dpbx.sh "$build"/scripts/
chmod +x "$build"/scripts/*.sh

# mkimage.sh does not run as root. The builder user runs it.
adduser -D builder 2>/dev/null || true
addgroup builder abuild
home=/home/builder

# The signing key of the CD repository and the modloop. Its public key
# goes on the CD, with the key of the D-PBX packages. A throwaway key
# has a name of its own, so that it does not replace the key of the
# packages.
mkdir -p "$home"/.abuild
if [ -n "${APK_BUILD_PRIVATE_KEY:-}" ]; then
	priv=$home/.abuild/$keyname
	printf '%s\n' "$APK_BUILD_PRIVATE_KEY" > "$priv"
else
	echo "build-iso.sh: no APK_BUILD_PRIVATE_KEY, so a throwaway key signs the CD"
	priv=$home/.abuild/dpbx-iso-throwaway
	openssl genrsa -out "$priv" 2048 2>/dev/null
fi
chmod 600 "$priv"
openssl rsa -in "$priv" -pubout -out "$priv".pub 2>/dev/null
echo "PACKAGER_PRIVKEY=$priv" > "$home"/.abuild/abuild.conf
cp "$WORK"/out/keys/*.pub "$priv".pub "$build"/keys/
cp "$build"/keys/*.pub /etc/apk/keys/

# The D-PBX packages as a repository: an index, and the noarch folder
# of apk 3.
repo=$WORK/out/apk
apk index --quiet --rewrite-arch "$arch" -o "$repo/$arch"/APKINDEX.tar.gz "$repo/$arch"/*.apk
abuild-sign -q -k "$priv" "$repo/$arch"/APKINDEX.tar.gz
ln -sfn "$arch" "$repo"/noarch

# The lists of the profile. dpbx-setup of this arch gives the packages
# of an install and the kernel options.
"$WORK"/out/bin/dpbx-setup-"$arch" -cd-packages > "$build"/packages
export DPBX_ISO_DIR="$iso"
export DPBX_ISO_PACKAGES="$build"/packages
export DPBX_ISO_LIVE="$WORK"/packaging/image/live-packages
export DPBX_ISO_CMDLINE="$("$WORK"/out/bin/dpbx-setup-"$arch" -cd-cmdline)"
export DPBX_ISO_IMAGE="$WORK"/packaging/image
export DPBX_ISO_CHANNEL="${DPBX_CHANNEL:-stable}"
export DPBX_ISO_VERSION="$DPBX_PKGVER"
export DPBX_ISO_KEYS="$build"/keys

chown -R builder "$home" "$build"
su builder -c "cd $build/scripts && sh mkimage.sh \
	--tag $DPBX_PKGVER \
	--arch $arch \
	--profile dpbx \
	--hostkeys \
	--workdir $build/work \
	--outdir $build/out \
	--repository $mirror/main \
	--repository $mirror/community \
	--repository $repo"

out=$WORK/out/iso/dpbx-$DPBX_PKGVER-$arch.iso
mv "$build"/out/*.iso "$out"
sha256sum "$out" | sed "s| .*/| |" > "$out".sha256
ls -l "$WORK"/out/iso
