#!/bin/sh
# publish.sh - add new dpbx packages to the published apk repository of
# one Alpine branch, remove old ones, and sign a new index.
#
# Usage: publish.sh
#
# Run it in a container of the same Alpine branch, so that the index has
# the format that this branch's apk reads. The repository must be at
# /work. The script reads:
#   /work/out/apk/<arch>/*.apk        the new packages (from build.sh)
#   /work/site/<branch>/dpbx/<arch>/  the published repository
# and writes the result to the published repository. It removes the
# folders of the arches that this build did not make.
#
# Environment:
#   APK_BUILD_PRIVATE_KEY  The private signing key (PEM text). Required.
#   ABUILD_KEY_NAME        The name of the private key file (default d-modem-alpine).
#                          The public key is this name and ".pub".
#   KEEP                   How many versions of each package to keep
#                          (default 3), so that a user can go back.
set -eu

WORK=/work
KEEP=${KEEP:-3}
keyname=${ABUILD_KEY_NAME:-d-modem-alpine}

case "$(cat /etc/alpine-release)" in
	*_alpha*) branch=edge ;;
	*) branch=v$(cut -d. -f1,2 /etc/alpine-release) ;;
esac

# pkginfo - print one field of an .apk file's .PKGINFO.
#   $1: the .apk file.  $2: the field, for example pkgname.
pkginfo() {
	tar -xzOf "$1" .PKGINFO 2>/dev/null | sed -n "s/^$2 = //p" | head -n1
}

# prune - keep the newest $KEEP versions of each package in a directory.
#   $1: the directory.
prune() {
	local dir=$1 name
	for name in $(for f in "$dir"/*.apk; do pkginfo "$f" pkgname; done | sort -u); do
		for f in "$dir"/"$name"-[0-9]*.apk; do
			# "dpbx-[0-9]*" also finds no other package: the names
			# after dpbx- start with a letter.
			[ "$(pkginfo "$f" pkgname)" = "$name" ] && printf '%s %s\n' "$(pkginfo "$f" pkgver)" "$f"
		done | sort -rV | tail -n +$((KEEP + 1)) | while read -r _ver file; do
			echo "publish.sh: removing old $(basename "$file")"
			rm -f "$file"
		done
	done
}

[ -n "${APK_BUILD_PRIVATE_KEY:-}" ] || { echo "APK_BUILD_PRIVATE_KEY is not set" >&2; exit 1; }
apk add --quiet abuild openssl
mkdir -p /root/.abuild
printf '%s\n' "$APK_BUILD_PRIVATE_KEY" > /root/.abuild/"$keyname"
chmod 600 /root/.abuild/"$keyname"
# "apk index" checks the package signatures.
cp "$WORK"/packaging/alpine/keys/"$keyname".pub /etc/apk/keys/

for new in "$WORK"/out/apk/*/; do
	arch=$(basename "$new")
	dest=$WORK/site/$branch/dpbx/$arch
	echo "publish.sh: $branch/$arch"
	mkdir -p "$dest"
	cp "$new"/*.apk "$dest"/
	# dmodem-login and the BBS now have repositories of their own
	# (docs/login-bbs.md). Their old packages must not stay here.
	rm -f "$dest"/dmodem-login-*.apk "$dest"/dmodem-bbs-*.apk
	# A package that another key signed (an old key name) cannot stay:
	# apk would not trust it.
	for f in "$dest"/*.apk; do
		tar -tzf "$f" 2>/dev/null | grep -qxF ".SIGN.RSA.$keyname.pub" || {
			echo "publish.sh: removing $(basename "$f"): not signed with $keyname"
			rm -f "$f"
		}
	done
	prune "$dest"
	rm -f "$dest"/APKINDEX.tar.gz
	apk index --quiet --no-warnings --rewrite-arch "$arch" \
		--description "D-PBX $branch $(date -u +%Y-%m-%d)" \
		-o "$dest"/APKINDEX.tar.gz "$dest"/*.apk
	abuild-sign -k /root/.abuild/"$keyname" "$dest"/APKINDEX.tar.gz
done

# An arch that this build did not make (a paused one, such as armv7)
# must not keep old packages in the repository.
for old in "$WORK"/site/"$branch"/dpbx/*/; do
	[ -d "$WORK/out/apk/$(basename "$old")" ] && continue
	echo "publish.sh: removing $branch/$(basename "$old"): not built"
	rm -rf "$old"
done
