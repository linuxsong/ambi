#!/usr/bin/env bash
# Content-addressed build cache for Go helper tools (structcheck, importcheck,
# ambi-test). Bash 3.2 compatible; safe to source or execute.

ambi_cached_tool_hash_cmd() {
	if command -v shasum >/dev/null 2>&1; then
		shasum -a 256
	else
		sha256sum
	fi
}

ambi_run_cached_go_tool() {
	if [[ $# -lt 1 ]]; then
		echo "cached-go-tool: missing package path" >&2
		return 2
	fi
	local pkg=$1
	shift
	local norm_pkg=${pkg#./}
	norm_pkg=${norm_pkg%/}
	if [[ -z $norm_pkg || ! -d $norm_pkg ]]; then
		echo "cached-go-tool: tool package directory not found: $pkg" >&2
		return 1
	fi
	local tool_name=${norm_pkg##*/}
	local host_env
	host_env=$(unset GOOS GOARCH GOFLAGS && go version && go env GOOS GOARCH) || return 1

	local extra_dirs=()
	if [[ $norm_pkg == "internal/cmd/ambi-test" && -d internal/nativedeps ]]; then
		extra_dirs[${#extra_dirs[@]}]="internal/nativedeps"
	fi

	local tool_hash
	tool_hash=$(
		LC_ALL=C
		{
			printf 'recipe=v2\n'
			printf '%s\n' "$host_env"
			if [[ -f go.mod ]]; then
				printf '=== go.mod ===\n'
				cat go.mod
			fi
			if [[ -f go.sum ]]; then
				printf '=== go.sum ===\n'
				cat go.sum
			fi
			local d f
			for d in "$norm_pkg" ${extra_dirs[@]+"${extra_dirs[@]}"}; do
				for f in "$d"/*.go; do
					[[ -f $f ]] || continue
					[[ $f == *_test.go ]] && continue
					printf '=== %s ===\n' "$f"
					cat "$f"
				done
			done
		} | ambi_cached_tool_hash_cmd | awk '{print substr($1, 1, 16)}'
	) || return 1

	local cache_base=${AMBI_TEST_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/ambi-test}
	local cache_dir=$cache_base/tools
	local fallback_dir=""
	if ! mkdir -p "$cache_dir" 2>/dev/null || [[ ! -w $cache_dir ]]; then
		local tmp_root=${TMPDIR:-/tmp}
		fallback_dir=$(umask 077 && mktemp -d "${tmp_root%/}/ambi-test-tools-$(id -u).XXXXXX") || return 1
		chmod 700 "$fallback_dir" || {
			rm -rf "$fallback_dir"
			return 1
		}
		cache_dir=$fallback_dir
	fi
	local bin=$cache_dir/$tool_name-$tool_hash
	if [[ ! -x $bin ]]; then
		if ! (
			tmp=$(mktemp "$cache_dir/.$tool_name-$tool_hash.XXXXXX") || exit 1
			trap 'rm -f "$tmp"' EXIT INT TERM
			unset GOOS GOARCH GOFLAGS
			go build -o "$tmp" "./$norm_pkg" || exit 1
			mv -f "$tmp" "$bin" || exit 1
			trap - EXIT INT TERM
		); then
			[[ -n $fallback_dir ]] && rm -rf "$fallback_dir"
			return 1
		fi
	fi
	local rc=0
	"$bin" "$@" || rc=$?
	if [[ -n $fallback_dir ]]; then
		rm -rf "$fallback_dir"
	fi
	return "$rc"
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
	set -euo pipefail
	cd "$(dirname "$0")/../.."
	ambi_run_cached_go_tool "$@"
fi
