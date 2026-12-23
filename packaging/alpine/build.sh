#!/bin/sh
# build.sh - make the dpbx packages for one arch with abuild.
#
# Usage: build.sh BINARY SETUP-BINARY [LOGIN-BINARY LOGIN-SRC BBS-BINARY BBS-SRC]
#
# Run it in an Alpine container of the target arch, with the repository
# at /work. BINARY is the dpbx program for that arch and SETUP-BINARY is
# the dpbx-setup program. LOGIN-BINARY and BBS-BINARY are the
# dmodem-login and bbs programs, and LOGIN-SRC and BBS-SRC are the
# checkouts of their repositories, for the sample settings. All paths
# are relative to /work. Without the last four, only the dpbx packages
# are made. The packages go to /work/out/apk/<arch>/.
#
# Environment:
#   DPBX_PKGVER            The package version, for example 0_git20261223142407.
#                          Required.
#   LOGIN_PKGVER           The version of dmodem-login. Required with LOGIN-BINARY.
#   BBS_PKGVER             The version of the BBS. Required with BBS-BINARY.
#   APK_BUILD_PRIVATE_KEY  The private signing key (PEM text). If it is not
#                          set, the script makes a throwaway key: the
#                          packages of a pull request are for the test only.
#   ABUILD_KEY_NAME        The name of the private key file (default d-modem-alpine).
#                          The public key is this name and ".pub".
set -eu

WORK=/work
bin=$WORK/${1:?usage: build.sh BINARY SETUP-BINARY}
setupbin=$WORK/${2:?usage: build.sh BINARY SETUP-BINARY}
loginbin=${3:+$WORK/$3}
loginsrc=${4:+$WORK/$4}
bbsbin=${5:+$WORK/$5}
bbssrc=${6:+$WORK/$6}
: "${DPBX_PKGVER:?DPBX_PKGVER is not set}"
keyname=${ABUILD_KEY_NAME:-d-modem-alpine}
arch=$(apk --print-arch)

apk add --quiet abuild openssl

# abuild does not run as root. The builder user owns a copy of the
# package files.
adduser -D builder 2>/dev/null || true
addgroup builder abuild
home=/home/builder
mkdir -p "$home"/.abuild
# abuild names the signature of a package after the public key file:
# ".SIGN.RSA.<name>.pub". So the private key file has the name of the
# published key without ".pub".
priv=$home/.abuild/$keyname
if [ -n "${APK_BUILD_PRIVATE_KEY:-}" ]; then
	printf '%s\n' "$APK_BUILD_PRIVATE_KEY" > "$priv"
else
	echo "build.sh: no APK_BUILD_PRIVATE_KEY, so a throwaway key signs the packages"
	openssl genrsa -out "$priv" 2048 2>/dev/null
fi
chmod 600 "$priv"
openssl rsa -in "$priv" -pubout -out "$priv".pub 2>/dev/null
# The secret must be the private half of the published key.
if [ -n "${APK_BUILD_PRIVATE_KEY:-}" ] &&
	! cmp -s "$priv".pub "$WORK"/packaging/alpine/keys/"$keyname".pub; then
	echo "APK_BUILD_PRIVATE_KEY does not match packaging/alpine/keys/$keyname.pub" >&2
	exit 1
fi
cp "$priv".pub /etc/apk/keys/
{
	echo "PACKAGER_PRIVKEY=$priv"
	echo 'PACKAGER="D-Modem Authors <321592+Neo-Desktop@users.noreply.github.com>"'
} > "$home"/.abuild/abuild.conf

# abuild_pkg - run abuild in a folder of package files.
#   $1: the folder, under $home. The other arguments are VAR=value
#   settings for the APKBUILD, for example DPBX_PKGVER=0_git20261223.
abuild_pkg() {
	local dir=$1
	shift
	chown -R builder "$home"
	su builder -c "cd $dir && env $* abuild checksum && env $* abuild -d -P $home/packages"
}

# The package files of dpbx: the APKBUILD, the programs, the services,
# the shell and boot files, the files of the install CD and the key.
src=$WORK/packaging
pkg=$home/pkg/dpbx
mkdir -p "$pkg"
cp "$src"/alpine/APKBUILD "$pkg"/
cp "$bin" "$pkg"/dpbx
cp "$src"/openrc/dpbx.initd "$src"/openrc/dpbx.confd "$pkg"/
cp "$src"/shell/dpbx-console "$src"/shell/dpbx-bashrc.sh "$src"/shell/dpbx-motd.sh "$src"/shell/dpbx-completion.bash \
	"$src"/shell/dpbx.nanorc "$src"/shell/dpbx.screenrc "$src"/shell/dpbx.theme "$pkg"/
cp "$src"/boot/dpbx-splash.initd "$src"/boot/dpbx-logo.ppm "$src"/boot/dpbx-ready.start "$pkg"/
cp "$setupbin" "$pkg"/dpbx-setup
cp "$src"/image/dpbx-setup.initd "$src"/image/sshd-installer.conf "$src"/image/doas-installer.conf \
	"$src"/image/splash.bmp "$pkg"/
cp "$src"/alpine/keys/"$keyname".pub "$pkg"/
abuild_pkg "$pkg" DPBX_PKGVER="$DPBX_PKGVER"

# dmodem-login: the program, its service and its sample settings, with
# the paths of the package.
if [ -n "$loginbin" ]; then
	: "${LOGIN_PKGVER:?LOGIN_PKGVER is not set}"
	pkg=$home/pkg/dmodem-login
	mkdir -p "$pkg"
	cp "$src"/alpine/dmodem-login/APKBUILD "$pkg"/
	cp "$loginbin" "$pkg"/dmodem-login
	cp "$src"/login/dmodem-login.initd "$src"/login/dmodem-login.confd "$pkg"/
	sed -e 's|/etc/asterisk/|/etc/dmodem-login/|g' -e 's|/var/lib/asterisk/|/var/lib/dmodem-login/|g' \
		-e 's|/usr/local/bin/|/usr/bin/|g' \
		"$loginsrc"/samples/dmodem-login.conf.sample > "$pkg"/dmodem-login.conf
	cp "$loginsrc"/samples/dmodem-login.users.sample "$pkg"/dmodem-login.users
	abuild_pkg "$pkg" LOGIN_PKGVER="$LOGIN_PKGVER"
fi

# The BBS: the program, its service and its sample settings.
if [ -n "$bbsbin" ]; then
	: "${BBS_PKGVER:?BBS_PKGVER is not set}"
	pkg=$home/pkg/dmodem-bbs
	mkdir -p "$pkg"
	cp "$src"/alpine/dmodem-bbs/APKBUILD "$pkg"/
	cp "$bbsbin" "$pkg"/bbs
	cp "$src"/bbs/dmodem-bbs.initd "$src"/bbs/dmodem-bbs.confd \
		"$src"/bbs/dmodem-bbs.pre-install "$src"/bbs/dmodem-bbs.post-install "$pkg"/
	cp "$bbssrc"/bbs.conf.sample "$pkg"/bbs.conf
	abuild_pkg "$pkg" BBS_PKGVER="$BBS_PKGVER"
fi

mkdir -p "$WORK"/out/apk/"$arch" "$WORK"/out/keys
cp "$home"/packages/*/"$arch"/*.apk "$WORK"/out/apk/"$arch"/
cp "$priv".pub "$WORK"/out/keys/
ls -l "$WORK"/out/apk/"$arch"
