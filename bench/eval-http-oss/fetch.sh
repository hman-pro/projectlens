#!/usr/bin/env bash
# Shallow-fetch the pinned benchmark repos into $BENCH_SRC and render
# workspaces.yaml from workspaces.template.yaml. The default, ./_src, starts with
# an underscore so `go list ./...` (and `make test`/`make vet`) skips the fetched code.
# Usage: ./fetch.sh [member-slug ...]   (no args: every member in repos.lock)
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
if [ -z "${BENCH_SRC:-}" ] && [ -d "$here/src" ] && [ ! -d "$here/_src" ]; then
	echo "error: checkouts are in the old $here/src; move them with: mv '$here/src' '$here/_src'" >&2
	exit 1
fi
src=${BENCH_SRC:-$here/_src}
mkdir -p "$src"
src=$(cd "$src" && pwd)

wanted=" $* "

# Validate every argument against the member slugs before doing anything.
slugs=$(awk '$1 != "" && $1 !~ /^#/ {print $2}' "$here/repos.lock")
for arg in "$@"; do
	if [ "${slugs#*"$arg"}" = "$slugs" ] || ! grep -qxF -- "$arg" <<<"$slugs"; then
		echo "error: unknown member slug '$arg'; valid: $(printf '%s' "$slugs" | tr '\n' ' ')" >&2
		exit 1
	fi
done

while read -r _ws member dir url commit _rest; do
	case "$_ws" in '' | '#'*) continue ;; esac
	if [ "$#" -gt 0 ] && [ "${wanted#* "$member" }" = "$wanted" ]; then
		continue
	fi
	target=$src/$dir
	if [ -d "$target" ]; then
		head=$(git -C "$target" rev-parse HEAD 2>/dev/null || true)
		if [ "$head" = "$commit" ]; then
			echo "ok    $member already at ${commit:0:12}"
			continue
		fi
		echo "error: $target exists at '${head:-unknown}', expected $commit; remove it yourself and re-run" >&2
		exit 1
	fi
	echo "fetch $member $url @ ${commit:0:12}"
	# Work in $target.partial (ours: reuse it after an interrupted run) and move
	# it into place only once verified, so $target never holds a half fetch.
	part=$target.partial
	git init -q "$part"
	git -C "$part" remote remove origin 2>/dev/null || true
	git -C "$part" remote add origin "$url"
	git -C "$part" fetch -q --depth 1 origin "$commit"
	git -C "$part" checkout -q --detach FETCH_HEAD
	head=$(git -C "$part" rev-parse HEAD)
	if [ "$head" != "$commit" ]; then
		echo "error: $member HEAD is $head, expected $commit" >&2
		exit 1
	fi
	mv "$part" "$target"
done <"$here/repos.lock"

# Render with a sed delimiter that cannot appear in a path.
sed "s|\${BENCH_SRC}|$src|g" "$here/workspaces.template.yaml" >"$here/workspaces.yaml"
echo "rendered $here/workspaces.yaml"
