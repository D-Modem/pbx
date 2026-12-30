#!/bin/sh
# publish.sh - add the deb, rpm and Arch Linux packages of build.sh to
# the published folder, and remove old versions.
#
# Usage: publish.sh SITE
#
# Run it from the repository root. The packages of all the arches are in
# out/linux/<arch>/. They go to SITE/linux/ (the gh-pages worktree).
# The shared repository of the suite (D-Modem/D-Modem.github.io,
# tools/linux-merge.sh) collects them from there and signs them. The
# packages of an arch that this build did not make are removed.
#
# Environment:
#   KEEP  How many versions of each package to keep (default 3).
set -eu

site=${1:?usage: publish.sh SITE}
keep=${KEEP:-3}
dest=$site/linux
mkdir -p "$dest"
# The keys of this build. A package of an arch that this build did not
# make (a paused one, such as armv7) does not stay.
built=$(find out/linux -type f \( -name '*.deb' -o -name '*.rpm' -o -name '*.pkg.tar.zst' \) \
	-exec basename {} \; | sed 's/[0-9]*\.git[0-9]*/@/' | sort -u)
[ -n "$built" ] || { echo "publish.sh: no packages in out/linux" >&2; exit 1; }
for f in "$dest"/*; do
	[ -f "$f" ] || continue
	key=$(basename "$f" | sed 's/[0-9]*\.git[0-9]*/@/')
	echo "$built" | grep -qxF "$key" || { echo "publish.sh: removing $(basename "$f"): not built"; rm -f "$f"; }
done
find out/linux -type f \( -name '*.deb' -o -name '*.rpm' -o -name '*.pkg.tar.zst' \) -exec cp {} "$dest"/ \;

# The key of a package file: the file name without the version. The
# version is the only part with "git" and digits, for example
# dpbx_0.git20261223142407-1_amd64.deb -> dpbx_@-1_amd64.deb.
for key in $(ls "$dest" | sed 's/[0-9]*\.git[0-9]*/@/' | sort -u); do
	ls "$dest" | while read -r f; do
		if [ "$(echo "$f" | sed 's/[0-9]*\.git[0-9]*/@/')" = "$key" ]; then echo "$f"; fi
	done | sort -rV | tail -n +$((keep + 1)) | while read -r old; do
		rm -f "$dest/$old"
	done
done
ls "$dest"
