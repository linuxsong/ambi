#!/usr/bin/env bash
# Test tiers (D2082, D2092). Thin wrapper around internal/cmd/ambi-test:
# builds and caches the runner binary by source hash, then execs it.
set -euo pipefail
cd "$(dirname "$0")/.."

hash_cmd() {
	if command -v shasum >/dev/null 2>&1; then
		shasum -a 256
	else
		sha256sum
	fi
}

runner_hash=$(
	LC_ALL=C
	{
		go version
		cat go.mod
		cat go.sum
		for f in internal/cmd/ambi-test/*.go internal/nativedeps/*.go; do
			[[ $f == *_test.go ]] && continue
			printf '=== %s ===\n' "$f"
			cat "$f"
		done
	} | hash_cmd | awk '{print substr($1, 1, 16)}'
)

cache_base=${AMBI_TEST_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/ambi-test}
cache_dir=$cache_base/bin
if ! mkdir -p "$cache_dir" 2>/dev/null; then
	cache_dir=${TMPDIR:-/tmp}/ambi-test-bin
	mkdir -p "$cache_dir"
fi
bin=$cache_dir/ambi-test-$runner_hash

if [[ ! -x $bin ]]; then
	tmp=$cache_dir/.ambi-test-$runner_hash.$$
	trap 'rm -f "$tmp"' EXIT
	go build -o "$tmp" ./internal/cmd/ambi-test
	mv -f "$tmp" "$bin"
	trap - EXIT
fi

exec "$bin" "$@"
