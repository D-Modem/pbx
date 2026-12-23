#!/bin/sh
# build.sh - make the dpbx packages for one arch with abuild.
#
# Usage: build.sh BINARY
#
# Run it in an Alpine container of the target arch, with the repository
# at /work. BINARY is the dpbx program for that arch, relative to /work.
# The packages go to /work/out/apk/<arch>/.
#
# Environment:
#   DPBX_PKGVER            The package version, for example 0_git20261223142407.
#                          Required.
#   APK_BUILD_PRIVATE_KEY  The private signing key (PEM text). If it is not
#                          set, the script makes a throwaway key: the
#                          packages of a pull request are for the test only.
#   ABUILD_KEY_NAME        The key file name (default d-modem-dahdi-alpine.rsa).
set -eu

WORK=/work
bin=$WORK/${1:?usage: build.sh BINARY}
: "${DPBX_PKGVER:?DPBX_PKGVER is not set}"
keyname=${ABUILD_KEY_NAME:-d-modem-dahdi-alpine.rsa}
arch=$(apk --print-arch)

apk add --quiet abuild openssl

# abuild does not run as root. The builder user owns a copy of the
# package files.
adduser -D builder 2>/dev/null || true
addgroup builder abuild
home=/home/builder
mkdir -p "$home"/.abuild "$home"/pkg
if [ -n "${APK_BUILD_PRIVATE_KEY:-}" ]; then
	printf '%s\n' "$APK_BUILD_PRIVATE_KEY" > "$home"/.abuild/"$keyname"
	openssl rsa -in "$home"/.abuild/"$keyname" -pubout -out "$home"/.abuild/"$keyname".pub 2>/dev/null
	# The secret must be the private half of the published key.
	cmp -s "$home"/.abuild/"$keyname".pub "$WORK"/packaging/alpine/keys/"$keyname".pub || {
		echo "APK_BUILD_PRIVATE_KEY does not match packaging/alpine/keys/$keyname.pub" >&2
		exit 1
	}
	echo "PACKAGER_PRIVKEY=$home/.abuild/$keyname" > "$home"/.abuild/abuild.conf
else
	echo "build.sh: no APK_BUILD_PRIVATE_KEY, so a throwaway key signs the packages"
	chown -R builder "$home"
	su builder -c "abuild-keygen -a -n -q"
fi
echo 'PACKAGER="D-Modem Authors <321592+Neo-Desktop@users.noreply.github.com>"' >> "$home"/.abuild/abuild.conf
chmod 600 "$home"/.abuild/*.rsa
cp "$home"/.abuild/*.rsa.pub /etc/apk/keys/

# The package files: the APKBUILD, the program, the service and the key.
src=$WORK/packaging
cp "$src"/alpine/APKBUILD "$home"/pkg/
cp "$bin" "$home"/pkg/dpbx
cp "$src"/openrc/dpbx.initd "$src"/openrc/dpbx.confd "$home"/pkg/
cp "$src"/alpine/keys/"$keyname".pub "$home"/pkg/
chown -R builder "$home"

su builder -c "cd $home/pkg && DPBX_PKGVER=$DPBX_PKGVER abuild checksum && \
	DPBX_PKGVER=$DPBX_PKGVER abuild -d -P $home/packages"

mkdir -p "$WORK"/out/apk/"$arch" "$WORK"/out/keys
cp "$home"/packages/*/"$arch"/*.apk "$WORK"/out/apk/"$arch"/
cp "$home"/.abuild/*.rsa.pub "$WORK"/out/keys/
ls -l "$WORK"/out/apk/"$arch"
