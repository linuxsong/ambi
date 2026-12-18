#!/usr/bin/env bash
# Fast incremental gate: runs golangci-lint v2 and structcheck only against
# packages touched since a git base ref/commit (never full-repo ./... by default).
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
	cat <<'EOF'
Usage: scripts/lint-diff.sh [--base <ref> | --new-from-rev <rev>] [packages...]

Options:
  --base <ref>          Git ref for merge-base comparison (default: origin/main)
  --new-from-rev <rev>  Explicit git commit revision for incremental baseline
  --check-tool          Verify golangci-lint v2 (>= v2.13.0) availability and exit
  -h, --help            Show this help message
EOF
}

find_golangci_lint() {
	local bin=""
	if command -v golangci-lint >/dev/null 2>&1; then
		bin=$(command -v golangci-lint)
	elif [[ -n ${GOPATH:-} && -x ${GOPATH}/bin/golangci-lint ]]; then
		bin="${GOPATH}/bin/golangci-lint"
	else
		local gopath
		gopath=$(go env GOPATH 2>/dev/null || true)
		if [[ -n $gopath && -x $gopath/bin/golangci-lint ]]; then
			bin="$gopath/bin/golangci-lint"
		fi
	fi
	if [[ -z $bin ]]; then
		return 1
	fi
	printf '%s\n' "$bin"
}

check_golangci_lint_version() {
	local bin=$1
	local ver_out
	ver_out=$("$bin" --version 2>&1 || true)
	if ! [[ $ver_out =~ ([0-9]+)\.([0-9]+)\.([0-9]+) ]]; then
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

base_ref="origin/main"
base_set=0
rev=""
check_tool=0
pkgs=()

while [[ $# -gt 0 ]]; do
	case $1 in
	--check-tool)
		check_tool=1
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
		shift 2
		;;
	--new-from-rev=*)
		rev=${1#*=}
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

if [[ $base_set -eq 1 && -n $rev ]]; then
	echo "lint-diff: --base and --new-from-rev are mutually exclusive" >&2
	exit 2
fi

if [[ $check_tool -eq 1 ]]; then
	if ! golangci_bin=$(find_golangci_lint); then
		echo "lint-diff: golangci-lint v2 (>= v2.13.0) not found in PATH or GOPATH/bin" >&2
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

	while IFS= read -r dir; do
		[[ -n $dir && -d $dir ]] || continue
		has_go=0
		for gf in "$dir"/*.go; do
			if [[ -e $gf ]]; then
				has_go=1
				break
			fi
		done
		if [[ $has_go -eq 1 ]]; then
			pkgs[${#pkgs[@]}]=$dir
		fi
	done < <(printf '%s\n' "${raw_dirs[@]}" | LC_ALL=C sort -u)

	if [[ ${#pkgs[@]} -eq 0 ]]; then
		echo "lint-diff: no remaining Go packages with source files against $baseline_desc"
		exit 0
	fi
fi

if ! golangci_bin=$(find_golangci_lint); then
	echo "lint-diff: golangci-lint v2 (>= v2.13.0) not found in PATH or GOPATH/bin" >&2
	exit 1
fi
check_golangci_lint_version "$golangci_bin"

echo "lint-diff: running golangci-lint ($lint_flag) on ${#pkgs[@]} package(s): ${pkgs[*]}"
"$golangci_bin" run "$lint_flag" "${pkgs[@]}"

echo "lint-diff: running structcheck (${struct_args[*]})"
if [[ $explicit_targets -eq 1 ]]; then
	go run ./internal/cmd/structcheck "${struct_args[@]}" -- "${pkgs[@]}"
else
	go run ./internal/cmd/structcheck "${struct_args[@]}"
fi
