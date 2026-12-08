#!/usr/bin/env bash
# Shallow-fetch the pinned benchmark repos into $BENCH_SRC (default ./src) and
# render workspaces.yaml from workspaces.template.yaml.
# Usage: ./fetch.sh [member-slug ...]   (no args: every member in repos.lock)
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
src=${BENCH_SRC:-$here/src}
mkdir -p "$src"
src=$(cd "$src" && pwd)

wanted=" $* "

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
	git init -q "$target"
	git -C "$target" remote add origin "$url"
	git -C "$target" fetch -q --depth 1 origin "$commit"
	git -C "$target" checkout -q --detach FETCH_HEAD
	head=$(git -C "$target" rev-parse HEAD)
	if [ "$head" != "$commit" ]; then
		echo "error: $member HEAD is $head, expected $commit" >&2
		exit 1
	fi
done <"$here/repos.lock"

# Render with a sed delimiter that cannot appear in a path.
sed "s|\${BENCH_SRC}|$src|g" "$here/workspaces.template.yaml" >"$here/workspaces.yaml"
echo "rendered $here/workspaces.yaml"
