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

cp "$WORK"/out/keys/*.pub /etc/apk/keys/
apk add --quiet openrc bash
apk add "$WORK"/out/apk/"$arch"/*.apk

# fail - print an error and stop.
fail() {
	echo "test.sh: $*" >&2
	exit 1
}

[ -x /usr/bin/dpbx ] || fail "no /usr/bin/dpbx"
[ -x /etc/init.d/dpbx ] || fail "no /etc/init.d/dpbx"
[ -f /etc/conf.d/dpbx ] || fail "no /etc/conf.d/dpbx"
[ -f /etc/apk/keys/d-modem-alpine.pub ] || fail "no signing key"
dpbx -modules | grep -q . || fail "dpbx -modules wrote nothing"
[ -x /usr/bin/dpbx-console ] || fail "no /usr/bin/dpbx-console"
[ -x /etc/init.d/dpbx-splash ] || fail "no /etc/init.d/dpbx-splash"
[ -s /usr/share/dpbx/logo.ppm ] || fail "no boot logo"
/etc/local.d/dpbx-ready.start | grep -q Uptime || fail "no status at the end of the boot"
# A log-in shell must show the MOTD once and get the D-PBX prompt.
out=$(TERM=xterm-256color bash -l -i -c 'echo "PS1=$PS1"' 2>&1) || fail "bash -l failed"
echo "$out" | grep -q "Uptime" || fail "no MOTD at log-in"
echo "$out" | grep -q "PS1=.*_dpbx_status" || fail "no D-PBX prompt"
echo "test.sh: $(cat /etc/alpine-release) $arch: the packages install and dpbx runs"
