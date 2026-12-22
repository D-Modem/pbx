#!/usr/bin/env bash
# test-affected.sh: run go vet and the race tests on the packages that a
# change affects.
#
# On a pull request (GITHUB_EVENT_NAME=pull_request), the checkout is
# the merge commit. Its first parent is the base branch, so
# "git diff HEAD^1 HEAD" gives the files of the pull request. The script
# tests each package with a changed .go file, and each package that
# imports one of them (directly or not).
#
# It tests all packages (./...) on any other event, or when go.mod,
# go.sum, this script or a workflow changes, or when git cannot find
# the first parent.
set -euo pipefail

# test runs vet and the race tests on the arguments (packages).
test() {
	echo "test-affected: $*"
	go vet "$@"
	go test -race "$@"
}

if [[ "${GITHUB_EVENT_NAME:-}" != pull_request ]]; then
	test ./...
	exit
fi

# The checkout has depth 1: get the first parent.
git fetch --quiet --no-tags --deepen=1 origin "$(git rev-parse HEAD)" || true
if ! changed=$(git diff --name-only HEAD^1 HEAD 2>/dev/null); then
	test ./...
	exit
fi

if grep -qE '^(go\.mod|go\.sum|scripts/test-affected\.sh|\.github/workflows/)' <<<"$changed"; then
	test ./...
	exit
fi

# The import paths of the directories with changed .go files.
module=$(go list -m)
declare -A dirty=()
while read -r file; do
	[[ "$file" == *.go ]] || continue
	dir=$(dirname "$file")
	[[ "$dir" == . ]] && dirty[$module]=1 || dirty[$module/$dir]=1
done <<<"$changed"

if ((${#dirty[@]} == 0)); then
	echo "test-affected: no Go files changed"
	exit
fi

# Each package of the module that is dirty or depends on a dirty one.
# (A package that a change deleted is not in the list, and that is
# correct: its importers changed too, or the build fails.)
# "go list -test" lists each package and its test variants, so a
# dependency of a test also counts. An external test package (pkg_test)
# counts as its package, which go test runs with it.
declare -A hit=()
while read -r pkg deps; do
	for p in "$pkg" $deps; do
		if [[ -n "${dirty[$p]:-}" ]]; then
			hit[$pkg]=1
			break
		fi
	done
done < <(go list -test -f '{{.ImportPath}} {{join .Deps " "}}' ./... |
	sed -E 's/^([^ ]+) \[[^]]*\]/\1/; s/^([^ ]+)\.test /\1 /; s/^([^ ]+)_test /\1 /' |
	grep -v '^[^ ]*\.test$' || true)
pkgs=("${!hit[@]}")

if ((${#pkgs[@]} == 0)); then
	echo "test-affected: no package to test"
	exit
fi
test "${pkgs[@]}"
