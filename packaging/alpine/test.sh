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
# The setup wizard of the CD: it must stop on a system that is not the CD.
[ -x /usr/sbin/dpbx-setup ] || fail "no /usr/sbin/dpbx-setup"
[ -s /usr/share/dpbx-setup/splash.bmp ] || fail "no splash of the unified kernel image"
dpbx-setup -cd-packages | grep -qx linux-lts || fail "dpbx-setup -cd-packages has no kernel"
if dpbx-setup -text 2>/tmp/setup.err; then fail "dpbx-setup ran outside the CD"; fi
grep -q "not the D-PBX install CD" /tmp/setup.err || fail "dpbx-setup: $(cat /tmp/setup.err)"
# A log-in shell must show the MOTD once and get the D-PBX prompt.
out=$(TERM=xterm-256color bash -l -i -c 'echo "PS1=$PS1"' 2>&1) || fail "bash -l failed"
echo "$out" | grep -q "Uptime" || fail "no MOTD at log-in"
echo "$out" | grep -q "PS1=.*_dpbx_status" || fail "no D-PBX prompt"
# dmodem-login and the BBS, when build.sh made them: the programs read
# the sample settings of the packages, and the services have cgroups.
if [ -x /usr/bin/dmodem-login ]; then
	dmodem-login -config /etc/dmodem-login/dmodem-login.conf -check || fail "dmodem-login -check failed"
	grep -q '^rc_cgroup_settings' /etc/conf.d/dmodem-login || fail "dmodem-login has no cgroup settings"
	[ -x /etc/init.d/dmodem-login ] || fail "no /etc/init.d/dmodem-login"
fi
if [ -x /usr/bin/bbs ]; then
	id bbs >/dev/null 2>&1 || fail "no bbs user"
	[ "$(stat -c %G /etc/bbs/bbs.conf)" = bbs ] || fail "bbs.conf is not of the bbs group"
	su -s /bin/sh bbs -c 'bbs -config /etc/bbs/bbs.conf check' || fail "bbs check failed"
	grep -q '^rc_cgroup_settings' /etc/conf.d/dmodem-bbs || fail "dmodem-bbs has no cgroup settings"
	[ -x /etc/init.d/dmodem-bbs ] || fail "no /etc/init.d/dmodem-bbs"
fi
echo "test.sh: $(cat /etc/alpine-release) $arch: the packages install and dpbx runs"
