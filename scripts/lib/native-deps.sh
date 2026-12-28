#!/usr/bin/env bash
# Shared shell helpers for locating and verifying third_party native runtime
# libraries across the current worktree and main repository (D2097).
# Must remain compatible with macOS /bin/bash 3.2.

# ambi_main_repo_root [dir] prints the main repository root (resolving linked
# git worktrees via `git rev-parse --git-common-dir`).
ambi_main_repo_root() {
	local dir=${1:-.}
	local abs_dir common
	abs_dir=$(cd "$dir" && pwd -P)
	common=$(git -C "$abs_dir" rev-parse --git-common-dir 2>/dev/null) || {
		printf '%s\n' "$abs_dir"
		return 0
	}
	if [[ $common != /* ]]; then
		common="$abs_dir/$common"
	fi
	if [[ -d $common ]]; then
		common=$(cd "$common" && pwd -P)
	fi
	if [[ $(basename "$common") == ".git" ]]; then
		dirname "$common"
	else
		printf '%s\n' "$common"
	fi
}

# ambi_resolve_file <path> prints the absolute path with canonicalized directory.
ambi_resolve_file() {
	local path dir base
	path=${1-}
	[[ -n $path ]] || return 1
	dir=$(CDPATH='' cd -- "$(dirname -- "$path")" && pwd -P) || return 1
	base=$(basename -- "$path")
	if [[ $dir == / ]]; then
		printf '/%s\n' "$base"
	else
		printf '%s/%s\n' "$dir" "$base"
	fi
}

# ambi_verify_third_party <component> <target> <relpath> <root_dir> <wt_root>
# checks that <root_dir>/third_party/<relpath> exists and that all installed
# manifest files (primary library, headers, version, licenses) match the current
# worktree's pinned digests via cmd/ambi-dependencies path.
ambi_verify_third_party() {
	local component=$1
	local target=$2
	local relpath=$3
	local root_dir=$4
	local wt_root=$5

	local cand="$root_dir/third_party/$relpath"
	if [[ ! -f $cand ]]; then
		return 1
	fi
	# Capture only stdout, the path: warnings and errors on stderr pass
	# through, so they never end up in the path.
	local resolved
	if resolved=$(cd "$wt_root" && go run ./cmd/ambi-dependencies path -dir "$root_dir" -components "$component" -target "$target"); then
		ambi_resolve_file "$resolved" && return 0
	fi
	echo "native-deps: ignoring $cand (incomplete or mismatched installation; missing/mismatched manifest files or SHA-256)" >&2
	return 1
}

# ambi_find_third_party <component> <target> <relpath> [worktree_root]
# searches in order, verifying pinned version/SHA-256 against the current
# worktree's internal/nativedeps manifest:
#   1. <worktree_root>/third_party/<relpath>
#   2. <main_repo_root>/third_party/<relpath>
# Prints the resolved absolute path on verified hit and returns 0, else returns 1.
ambi_find_third_party() {
	local component=$1
	local target=$2
	local relpath=$3
	local wt_root=${4:-.}
	wt_root=$(cd "$wt_root" && pwd -P)

	local resolved
	if resolved=$(ambi_verify_third_party "$component" "$target" "$relpath" "$wt_root" "$wt_root"); then
		printf '%s\n' "$resolved"
		return 0
	fi

	local main_root
	main_root=$(ambi_main_repo_root "$wt_root")
	if [[ $main_root != "$wt_root" ]]; then
		if resolved=$(ambi_verify_third_party "$component" "$target" "$relpath" "$main_root" "$wt_root"); then
			printf '%s\n' "$resolved"
			return 0
		fi
	fi
	return 1
}

# ambi_ensure_third_party <component> <target> <relpath> [worktree_root]
# reuses a verified third_party library from the current worktree or main repo.
# If missing or mismatched, first attempts an offline install from the local
# ambi-dependencies cache into the current worktree (never mutating the main
# repository checkout). Network download into the current worktree is only
# attempted when AMBI_AUTO_FETCH=1 is explicitly set.
ambi_ensure_third_party() {
	local component=$1
	local target=$2
	local relpath=$3
	local wt_root=${4:-.}
	wt_root=$(cd "$wt_root" && pwd -P)

	local found
	if found=$(ambi_find_third_party "$component" "$target" "$relpath" "$wt_root"); then
		printf '%s\n' "$found"
		return 0
	fi

	if (cd "$wt_root" && go run ./cmd/ambi-dependencies install -offline -components "$component" -target "$target" -dir "$wt_root") >&2 2>/dev/null; then
		if found=$(ambi_verify_third_party "$component" "$target" "$relpath" "$wt_root" "$wt_root"); then
			printf '%s\n' "$found"
			return 0
		fi
	fi

	if [[ ${AMBI_AUTO_FETCH:-} == 1 ]]; then
		if (cd "$wt_root" && go run ./cmd/ambi-dependencies install -components "$component" -target "$target" -dir "$wt_root") >&2; then
			if found=$(ambi_verify_third_party "$component" "$target" "$relpath" "$wt_root" "$wt_root"); then
				printf '%s\n' "$found"
				return 0
			fi
		fi
	fi

	return 1
}
