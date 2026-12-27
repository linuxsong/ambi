#!/usr/bin/env bash
# Fast incremental gate: runs golangci-lint v2 and structcheck only against
# packages touched since a git base ref/commit (never full-repo ./... by default).
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=scripts/lib/cached-go-tool.sh
source scripts/lib/cached-go-tool.sh

usage() {
	cat <<'EOF'
Usage: scripts/lint-diff.sh [--base <ref> | --new-from-rev <rev>] [packages...]

Options:
  --base <ref>          Git ref for merge-base comparison (default: origin/main)
  --new-from-rev <rev>  Explicit git commit revision for incremental baseline
  --check-tool          Verify golangci-lint v2 (>= v2.13.0) availability and exit
  --resolve-ci-base     Resolve incremental base commit for CI push/pull_request events
  -h, --help            Show this help message
EOF
}

find_golangci_lint() {
	if command -v golangci-lint >/dev/null 2>&1; then
		command -v golangci-lint
		return 0
	fi

	local gobin=""
	gobin=$(go env GOBIN 2>/dev/null || true)
	if [[ -n $gobin && -f $gobin/golangci-lint && -x $gobin/golangci-lint ]]; then
		printf '%s\n' "$gobin/golangci-lint"
		return 0
	fi

	local raw_gopaths=()
	[[ -n ${GOPATH:-} ]] && raw_gopaths[${#raw_gopaths[@]}]=$GOPATH
	local env_gopath=""
	env_gopath=$(go env GOPATH 2>/dev/null || true)
	[[ -n $env_gopath ]] && raw_gopaths[${#raw_gopaths[@]}]=$env_gopath

	[[ ${#raw_gopaths[@]} -gt 0 ]] || return 1

	local gp entry entries=()
	for gp in "${raw_gopaths[@]}"; do
		IFS=: read -r -a entries <<<"$gp"
		[[ ${#entries[@]} -gt 0 ]] || continue
		for entry in "${entries[@]}"; do
			if [[ -n $entry && -f $entry/bin/golangci-lint && -x $entry/bin/golangci-lint ]]; then
				printf '%s\n' "$entry/bin/golangci-lint"
				return 0
			fi
		done
	done
	return 1
}

check_golangci_lint_version() {
	local bin=$1
	local ver_out
	ver_out=$("$bin" --version 2>&1 || true)
	if ! [[ $ver_out =~ version[[:space:]]+v?([0-9]+)\.([0-9]+)\.([0-9]+) ]]; then
		echo "lint-diff: unable to parse golangci-lint version from: $ver_out" >&2
		return 1
	fi
	local major=${BASH_REMATCH[1]}
	local minor=${BASH_REMATCH[2]}
	local patch=${BASH_REMATCH[3]}
	if [[ $major -ne 2 || $minor -lt 13 ]]; then
		echo "lint-diff: golangci-lint v2 >= v2.13.0 is required (found $major.$minor.$patch at $bin)" >&2
		return 1
	fi
	return 0
}

find_ci_default_ref() {
	local default_branch=${DEFAULT_BRANCH:-main}
	local cand
	for cand in "origin/$default_branch" "origin/main"; do
		if git rev-parse --verify "${cand}^{commit}" >/dev/null 2>&1; then
			printf '%s\n' "$cand"
			return 0
		fi
	done
	return 1
}

resolve_ci_base() {
	local event_name=${EVENT_NAME:-}
	local pr_base=${PR_BASE_SHA:-}
	local push_before=${PUSH_BEFORE_SHA:-}
	local default_ref=""
	default_ref=$(find_ci_default_ref || true)

	case $event_name in
	pull_request)
		[[ -z $pr_base ]] && return 0
		git merge-base "$pr_base" HEAD 2>/dev/null || printf '%s\n' "$pr_base"
		;;
	push)
		local head_sha mb=""
		head_sha=$(git rev-parse HEAD) || return $?
		if [[ -n $default_ref ]]; then
			mb=$(git merge-base "$default_ref" HEAD 2>/dev/null || true)
			if [[ -n $mb && $mb != "$head_sha" ]]; then
				printf '%s\n' "$mb"
				return 0
			fi
		fi
		if [[ -n $push_before && ! $push_before =~ ^0+$ ]] && git merge-base --is-ancestor "$push_before" HEAD 2>/dev/null; then
			printf '%s\n' "$push_before"
			return 0
		fi
		if git rev-parse --verify HEAD~1 >/dev/null 2>&1; then
			git rev-parse --verify HEAD~1
		fi
		;;
	*)
		local head_sha mb=""
		head_sha=$(git rev-parse HEAD) || return $?
		if [[ -n $default_ref ]]; then
			mb=$(git merge-base "$default_ref" HEAD 2>/dev/null || true)
			if [[ -n $mb && $mb != "$head_sha" ]]; then
				printf '%s\n' "$mb"
				return 0
			fi
		fi
		if git rev-parse --verify HEAD~1 >/dev/null 2>&1; then
			git rev-parse --verify HEAD~1
		fi
		;;
	esac
}

list_host_buildable_dirs() {
	local tags=${1:-} mod_path imp pkg_list
	local tag_args=()
	if [[ -n $tags ]]; then
		tag_args=(-tags "$tags")
	fi
	mod_path=$(go list -m -f '{{.Path}}') || return $?
	pkg_list=$(go list ${tag_args[@]+"${tag_args[@]}"} -f '{{if or (gt (len .GoFiles) 0) (gt (len .TestGoFiles) 0) (gt (len .XTestGoFiles) 0)}}{{.ImportPath}}{{end}}' ./...) || return $?
	while IFS= read -r imp; do
		[[ -n $imp ]] || continue
		if [[ $imp == "$mod_path" ]]; then
			printf '.\n'
		elif [[ $imp == "$mod_path"/* ]]; then
			printf './%s\n' "${imp#"$mod_path"/}"
		fi
	done <<<"$pkg_list"
}

dir_has_metrics_constraint() {
	local dir=$1
	local f
	for f in "$dir"/*.go; do
		[[ -f $f ]] || continue
		if awk '
			/^[[:space:]]*package[[:space:]]/ { exit 1 }
			/^[[:space:]]*\/\/(go:build|[[:space:]]*\+build)[[:space:]].*ambi_metrics([^A-Za-z0-9_]|$)/ { found = 1; exit 0 }
			END { exit(found ? 0 : 1) }
		' "$f"; then
			return 0
		fi
	done
	return 1
}

match_changed_dirs() {
	local raw_sorted=$1 host_dirs=$2
	[[ -n $host_dirs ]] || return 0
	local host_sorted
	host_sorted=$(printf '%s\n' "$host_dirs" | LC_ALL=C sort -u)
	LC_ALL=C comm -12 <(printf '%s\n' "$raw_sorted") <(printf '%s\n' "$host_sorted")
}

filter_explicit_targets() {
	local tags=$1
	shift
	local mod_path list_out kind imp errstr
	local tag_args=()
	if [[ -n $tags ]]; then
		tag_args=(-tags "$tags")
	fi
	mod_path=$(go list -m -f '{{.Path}}') || return $?
	# Use go list -e so build-constraint-only exclusions can be skipped per pass
	# while real load errors (package conflicts, missing paths) still fail hard.
	list_out=$(go list -e ${tag_args[@]+"${tag_args[@]}"} -f '{{if .Error}}{{printf "ERR\t%s\t%q\n" .ImportPath .Error.Err}}{{else if or (gt (len .GoFiles) 0) (gt (len .TestGoFiles) 0) (gt (len .XTestGoFiles) 0)}}{{printf "OK\t%s\n" .ImportPath}}{{else}}{{printf "EMPTY\t%s\n" .ImportPath}}{{end}}' -- "$@") || return $?
	while IFS=$'\t' read -r kind imp errstr; do
		case $kind in
		OK)
			if [[ $imp == "$mod_path" ]]; then
				printf '.\n'
			elif [[ $imp == "$mod_path"/* ]]; then
				printf './%s\n' "${imp#"$mod_path"/}"
			else
				printf '%s\n' "$imp"
			fi
			;;
		ERR)
			if [[ $errstr == *"build constraints exclude all Go files"* ]]; then
				continue
			fi
			echo "lint-diff: go list error for $imp: $errstr" >&2
			return 1
			;;
		EMPTY | "")
			continue
			;;
		esac
	done <<<"$list_out" | LC_ALL=C sort -u
}

base_ref="origin/main"
base_set=0
rev=""
rev_set=0
check_tool=0
resolve_ci=0
pkgs=()

while [[ $# -gt 0 ]]; do
	case $1 in
	--check-tool)
		check_tool=1
		shift
		;;
	--resolve-ci-base)
		resolve_ci=1
		shift
		;;
	--base)
		[[ $# -ge 2 ]] || {
			echo "lint-diff: --base requires an argument" >&2
			exit 2
		}
		base_ref=$2
		base_set=1
		shift 2
		;;
	--base=*)
		base_ref=${1#*=}
		base_set=1
		shift
		;;
	--new-from-rev)
		[[ $# -ge 2 ]] || {
			echo "lint-diff: --new-from-rev requires an argument" >&2
			exit 2
		}
		rev=$2
		rev_set=1
		shift 2
		;;
	--new-from-rev=*)
		rev=${1#*=}
		rev_set=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	--)
		shift
		while [[ $# -gt 0 ]]; do
			pkgs[${#pkgs[@]}]=$1
			shift
		done
		break
		;;
	-*)
		echo "lint-diff: unknown option: $1" >&2
		exit 2
		;;
	*)
		pkgs[${#pkgs[@]}]=$1
		shift
		;;
	esac
done

if [[ $base_set -eq 1 && $rev_set -eq 1 ]]; then
	echo "lint-diff: --base and --new-from-rev are mutually exclusive" >&2
	exit 2
fi
if [[ $base_set -eq 1 && -z $base_ref ]]; then
	echo "lint-diff: --base must not be empty" >&2
	exit 2
fi
if [[ $rev_set -eq 1 && -z $rev ]]; then
	echo "lint-diff: --new-from-rev must not be empty" >&2
	exit 2
fi

if [[ $resolve_ci -eq 1 ]]; then
	if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
		echo "lint-diff: not inside a git work tree" >&2
		exit 1
	fi
	resolve_ci_base
	exit 0
fi

if [[ $check_tool -eq 1 ]]; then
	if ! golangci_bin=$(find_golangci_lint); then
		echo "lint-diff: golangci-lint v2 (>= v2.13.0) not found in PATH, GOBIN, or GOPATH/bin" >&2
		exit 1
	fi
	check_golangci_lint_version "$golangci_bin"
	printf '%s\n' "$golangci_bin"
	exit 0
fi

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
	echo "lint-diff: not inside a git work tree" >&2
	exit 1
fi

if [[ -n $rev ]]; then
	base_sha=$(git rev-parse --verify "${rev}^{commit}")
	lint_flag="--new-from-rev=$rev"
	struct_args=(--base-rev "$rev")
	baseline_desc="$rev"
else
	base_sha=$(git merge-base "$base_ref" HEAD)
	lint_flag="--new-from-merge-base=$base_ref"
	struct_args=(--base "$base_ref")
	baseline_desc="$base_ref"
fi

explicit_targets=0
if [[ ${#pkgs[@]} -gt 0 ]]; then
	explicit_targets=1
fi

lint_default_pkgs=()
lint_metrics_pkgs=()
if [[ $explicit_targets -eq 0 ]]; then
	changed_files=()
	while IFS= read -r -d '' f; do
		[[ -n $f ]] && changed_files[${#changed_files[@]}]=$f
	done < <(git diff --name-only --diff-filter=ACMRTUXB -z "$base_sha" -- '*.go')
	while IFS= read -r -d '' f; do
		[[ -n $f ]] && changed_files[${#changed_files[@]}]=$f
	done < <(git ls-files -z --others --exclude-standard -- '*.go')

	if [[ ${#changed_files[@]} -eq 0 ]]; then
		echo "lint-diff: no modified Go files against $baseline_desc"
		exit 0
	fi

	raw_dirs=()
	for f in "${changed_files[@]}"; do
		if [[ $f == */* ]]; then
			dir="./${f%/*}"
		else
			dir="."
		fi
		raw_dirs[${#raw_dirs[@]}]=$dir
	done

	raw_sorted=$(printf '%s\n' "${raw_dirs[@]}" | LC_ALL=C sort -u)
	host_default_dirs=$(list_host_buildable_dirs "")
	matched_default=$(match_changed_dirs "$raw_sorted" "$host_default_dirs")
	while IFS= read -r dir; do
		[[ -n $dir ]] && lint_default_pkgs[${#lint_default_pkgs[@]}]=$dir
	done <<<"$matched_default"

	metrics_candidates=()
	while IFS= read -r dir; do
		[[ -n $dir ]] || continue
		if dir_has_metrics_constraint "$dir"; then
			metrics_candidates[${#metrics_candidates[@]}]=$dir
		fi
	done <<<"$raw_sorted"
	if [[ ${#metrics_candidates[@]} -gt 0 ]]; then
		metrics_sorted=$(printf '%s\n' "${metrics_candidates[@]}" | LC_ALL=C sort -u)
		host_metrics_dirs=$(list_host_buildable_dirs "ambi_metrics")
		matched_metrics=$(match_changed_dirs "$metrics_sorted" "$host_metrics_dirs")
		while IFS= read -r dir; do
			[[ -n $dir ]] && lint_metrics_pkgs[${#lint_metrics_pkgs[@]}]=$dir
		done <<<"$matched_metrics"
	fi
else
	matched_default=$(filter_explicit_targets "" "${pkgs[@]}")
	while IFS= read -r dir; do
		[[ -n $dir ]] && lint_default_pkgs[${#lint_default_pkgs[@]}]=$dir
	done <<<"$matched_default"

	metrics_targets=()
	has_wildcard=0
	for p in "${pkgs[@]}"; do
		if [[ $p == *"..."* ]]; then
			has_wildcard=1
			break
		fi
		if [[ -d $p ]] && dir_has_metrics_constraint "$p"; then
			metrics_targets[${#metrics_targets[@]}]=$p
		fi
	done
	if [[ $has_wildcard -eq 1 ]]; then
		matched_metrics=$(filter_explicit_targets "ambi_metrics" "${pkgs[@]}")
		while IFS= read -r dir; do
			[[ -n $dir ]] && lint_metrics_pkgs[${#lint_metrics_pkgs[@]}]=$dir
		done <<<"$matched_metrics"
	elif [[ ${#metrics_targets[@]} -gt 0 ]]; then
		matched_metrics=$(filter_explicit_targets "ambi_metrics" "${metrics_targets[@]}")
		while IFS= read -r dir; do
			[[ -n $dir ]] && lint_metrics_pkgs[${#lint_metrics_pkgs[@]}]=$dir
		done <<<"$matched_metrics"
	fi
fi

if ! golangci_bin=$(find_golangci_lint); then
	echo "lint-diff: golangci-lint v2 (>= v2.13.0) not found in PATH, GOBIN, or GOPATH/bin" >&2
	exit 1
fi
check_golangci_lint_version "$golangci_bin"

if [[ ${#lint_default_pkgs[@]} -gt 0 || ${#lint_metrics_pkgs[@]} -gt 0 ]]; then
	if [[ ${#lint_default_pkgs[@]} -gt 0 ]]; then
		echo "lint-diff: running golangci-lint ($lint_flag) on ${#lint_default_pkgs[@]} package(s): ${lint_default_pkgs[*]}"
		"$golangci_bin" run "$lint_flag" "${lint_default_pkgs[@]}"
	fi
	if [[ ${#lint_metrics_pkgs[@]} -gt 0 ]]; then
		echo "lint-diff: running golangci-lint (--build-tags=ambi_metrics $lint_flag) on ${#lint_metrics_pkgs[@]} package(s): ${lint_metrics_pkgs[*]}"
		"$golangci_bin" run --build-tags=ambi_metrics "$lint_flag" "${lint_metrics_pkgs[@]}"
	fi
else
	echo "lint-diff: no host-buildable Go packages touched; skipping golangci-lint"
fi

echo "lint-diff: running structcheck (${struct_args[*]})"
if [[ $explicit_targets -eq 1 ]]; then
	ambi_run_cached_go_tool ./internal/cmd/structcheck "${struct_args[@]}" -- "${pkgs[@]}"
else
	ambi_run_cached_go_tool ./internal/cmd/structcheck "${struct_args[@]}"
fi
