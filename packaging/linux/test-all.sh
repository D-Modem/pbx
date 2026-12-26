#!/bin/sh
# test-all.sh - run test.sh in a container of each image that has the
# platform, some at the same time, and skip the others.
#
# Usage: test-all.sh PLATFORM DIR IMAGE...
#
# Run it from the repository root, on a machine with Docker (and QEMU
# for other architectures). PLATFORM is a Docker platform, for example
# linux/arm/v7. DIR is the folder of build.sh, for example
# out/linux/arm7. The IMAGE list comes from distros.py. Not all images
# have all platforms: for example, Fedora has no 32-bit images.
#
# Environment:
#   JOBS                 The number of containers at the same time
#                        (default: the number of CPUs).
#   SKIP                 IMAGE=PLATFORM words for tests to skip, for
#                        example a port with a broken repository.
#   DOCKER_RUN_ARGS      More arguments of "docker run", for example a
#                        volume with the CA certificates of a proxy.
#   GITHUB_STEP_SUMMARY  If set, the script writes a table of the results
#                        to this file.
set -eu

# test_one - test one image and write its log and its result.
#   $1: the platform. $2: the folder of the packages. $3: the image.
#   $4: the folder of the logs. The result file has "pass", "FAIL",
#   "no image" or "skipped".
test_one() {
	platform=$1 dir=$2 image=$3 logs=$4
	name=$(echo "$image" | tr '/:' '__')
	for skip in ${SKIP:-}; do
		if [ "$skip" = "$image=$platform" ]; then
			echo "skipped" > "$logs/$name.result"
			return 0
		fi
	done
	# linux/arm/v7 -> architecture "arm", variant "v7".
	arch=$(echo "$platform" | cut -d/ -f2)
	variant=$(echo "$platform" | cut -d/ -f3)
	if ! docker manifest inspect "$image" 2>/dev/null | jq -e --arg a "$arch" --arg v "$variant" \
		'.manifests[]? | select(.platform.os == "linux" and .platform.architecture == $a
			and ($v == "" or .platform.variant == $v))' >/dev/null; then
		echo "no image" > "$logs/$name.result"
		return 0
	fi
	# shellcheck disable=SC2086 # DOCKER_RUN_ARGS is a list of words.
	if docker run --rm --platform "$platform" ${DOCKER_RUN_ARGS:-} -v "$PWD:/work" "$image" \
		/work/packaging/linux/test.sh "$dir" > "$logs/$name.log" 2>&1; then
		echo pass > "$logs/$name.result"
	else
		echo FAIL > "$logs/$name.result"
	fi
}

# xargs starts the script again for each image.
if [ "${1:-}" = --one ]; then
	shift
	test_one "$@"
	exit 0
fi

platform=${1:?usage: test-all.sh PLATFORM DIR IMAGE...}
dir=${2:?usage: test-all.sh PLATFORM DIR IMAGE...}
shift 2
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
logs=$(mktemp -d)

printf '%s\n' "$@" | xargs -P "${JOBS:-$(nproc)}" -I{} sh "$0" --one "$platform" "$dir" {} "$logs"

# The logs and the results, in the order of the list.
failed=0
printf '| Image | %s |\n| --- | --- |\n' "$platform" >> "$summary"
for image in "$@"; do
	name=$(echo "$image" | tr '/:' '__')
	result=$(cat "$logs/$name.result" 2>/dev/null || echo FAIL)
	if [ -f "$logs/$name.log" ]; then
		echo "::group::$image"
		cat "$logs/$name.log"
		echo "::endgroup::"
	fi
	[ "$result" = FAIL ] && failed=$((failed + 1))
	echo "test-all.sh: $image: $result"
	printf '| `%s` | %s |\n' "$image" "$result" >> "$summary"
done
rm -r "$logs"
[ "$failed" -eq 0 ] || { echo "test-all.sh: $failed images failed" >&2; exit 1; }
