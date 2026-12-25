#!/bin/sh
# test.sh - install the dpbx package of this arch in a clean container of
# a Linux distribution, check it, start the setup wizard, and remove it.
#
# Usage: test.sh DIR
#
# Run it in a container of the target distribution and arch, with the
# repository at /work. DIR is the folder of build.sh under /work, for
# example out/linux/amd64. The script finds the package manager:
# apt-get (deb), dnf or zypper (rpm), or pacman (Arch Linux). The
# packages have no signature, so the test installs the files directly.
# dpbx needs no other packages, so the test uses no repositories.
set -eu

dir=/work/${1:?usage: test.sh DIR}

# fail - print an error and stop.
fail() {
	echo "test.sh: $*" >&2
	exit 1
}

# The install and remove commands of each package manager.
if command -v apt-get >/dev/null; then
	install() { apt-get install -y -q "$dir"/*.deb; }
	remove() { apt-get remove -y -q dpbx; }
elif command -v dnf >/dev/null; then
	install() { dnf install -y -q --disablerepo="*" "$dir"/*.rpm; }
	remove() { dnf remove -y -q --disablerepo="*" dpbx; }
elif command -v zypper >/dev/null; then
	# Exit code 106: zypper could not refresh a repository. The test
	# does not need the repositories.
	install() { zypper --non-interactive --no-refresh install --allow-unsigned-rpm "$dir"/*.rpm || [ $? -eq 106 ]; }
	remove() { zypper --non-interactive --no-refresh remove dpbx || [ $? -eq 106 ]; }
elif command -v pacman >/dev/null; then
	install() { pacman -U --noconfirm "$dir"/*.pkg.tar.zst; }
	remove() { pacman -R --noconfirm dpbx; }
else
	fail "no known package manager"
fi

install || fail "the package does not install"

# The files of the package.
for f in /usr/bin/dpbx /usr/bin/dpbx-console; do
	[ -x "$f" ] || fail "no $f"
done
for f in /usr/lib/systemd/system/dpbx.service /usr/share/bash-completion/completions/dpbx \
	/etc/dpbx/dpbx.json; do
	[ -s "$f" ] || fail "no $f"
done
[ -d /var/lib/dpbx ] || fail "no /var/lib/dpbx"
[ -f /etc/default/dpbx ] || [ -f /etc/sysconfig/dpbx ] || [ -f /etc/conf.d/dpbx ] ||
	fail "no settings file of the service"
[ "$(stat -c %a /etc/dpbx/dpbx.json)" = 600 ] || fail "/etc/dpbx/dpbx.json is not mode 600"
dpbx -modules | grep -q . || fail "dpbx -modules wrote nothing"

# The unit file, where the distribution has systemd-analyze.
if command -v systemd-analyze >/dev/null; then
	systemd-analyze verify /usr/lib/systemd/system/dpbx.service || fail "the unit file has errors"
fi

# The default configuration starts the setup wizard, which writes the
# setup code to /run/dpbx/setup-code (docs/setup.md).
dpbx -config /etc/dpbx/dpbx.json >/tmp/dpbx.log 2>&1 &
pid=$!
i=0
while [ ! -s /run/dpbx/setup-code ]; do
	i=$((i + 1))
	if [ "$i" -gt 60 ] || ! kill -0 "$pid" 2>/dev/null; then
		cat /tmp/dpbx.log >&2
		fail "the setup wizard did not start"
	fi
	sleep 1
done
grep -q "setup wizard waits" /tmp/dpbx.log || fail "no setup code in the log"
kill "$pid"
wait "$pid" 2>/dev/null || true

remove || fail "the package does not remove"
[ ! -e /usr/bin/dpbx ] || fail "/usr/bin/dpbx stays after the removal"
[ ! -e /usr/lib/systemd/system/dpbx.service ] || fail "the unit file stays after the removal"

name=$(. /etc/os-release && echo "$PRETTY_NAME")
echo "test.sh: $name, $1: the package installs, the setup wizard starts, and the package removes"
