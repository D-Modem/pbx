#!/bin/sh
# test.sh - install the dpbx packages of this arch in a clean Alpine
# container and check them.
#
# Usage: test.sh
#
# Run it in an Alpine container of the target arch and branch, with the
# repository at /work and the packages of build.sh in /work/out/. apk
# checks the package signatures with the key in /work/out/keys/: there is
# no --allow-untrusted.
set -eu

WORK=/work
arch=$(apk --print-arch)

cp "$WORK"/out/keys/*.rsa.pub /etc/apk/keys/
apk add --quiet openrc
apk add "$WORK"/out/apk/"$arch"/*.apk

# fail - print an error and stop.
fail() {
	echo "test.sh: $*" >&2
	exit 1
}

[ -x /usr/bin/dpbx ] || fail "no /usr/bin/dpbx"
[ -x /etc/init.d/dpbx ] || fail "no /etc/init.d/dpbx"
[ -f /etc/conf.d/dpbx ] || fail "no /etc/conf.d/dpbx"
[ -f /etc/apk/keys/d-modem-dahdi-alpine.rsa.pub ] || fail "no signing key"
dpbx -modules | grep -q . || fail "dpbx -modules wrote nothing"
echo "test.sh: $(cat /etc/alpine-release) $arch: the packages install and dpbx runs"
