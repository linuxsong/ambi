#!/usr/bin/env bash
# go test -exec wrapper that runs a js/wasm test binary with Node (D1201).
# Go's wasm loader caps arguments plus environment at about 8 KB, which
# ordinary shells exceed, so only the variables the tests use are kept.
set -euo pipefail
keep=(PATH="$PATH" HOME="$HOME")
[[ -n ${TMPDIR:-} ]] && keep+=(TMPDIR="$TMPDIR")
while IFS= read -r v; do keep+=("$v"); done < <(env | grep '^AMBI_' || true)
exec env -i "${keep[@]}" "$(go env GOROOT)/lib/wasm/go_js_wasm_exec" "$@"
