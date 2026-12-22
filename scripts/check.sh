#!/usr/bin/env bash
# Local and CI gate: docs check, format, vet, tests, cross builds, import rules,
# no profiling code in default builds.
# Docs-only changes: run scripts/check-docs.sh instead.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ -n ${AMBI_CHECK_SKIP_MATRIX:-} && -n ${AMBI_CHECK_ONLY_MATRIX:-} ]]; then
	echo "check.sh: AMBI_CHECK_SKIP_MATRIX and AMBI_CHECK_ONLY_MATRIX are mutually exclusive" >&2
	exit 1
fi
if [[ -z ${AMBI_CHECK_DRYRUN:-} && ${_AMBI_TEST_ENV_READY:-} != 1 ]]; then
	scripts/test.sh lock-status -wait
fi
if [[ -z ${AMBI_CHECK_DRYRUN:-} && -z ${AMBI_CHECK_ONLY_MATRIX:-} ]]; then
	# Tracked and untracked (not ignored) Go files: new files are checked
	# before they are added.
	unformatted=$(
		if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
			git ls-files -z --cached --others --exclude-standard -- '*.go'
		else
			find . -name '*.go' -print0
		fi | xargs -0 gofmt -l --
	)
	if [[ -n $unformatted ]]; then echo "gofmt needed:"; echo "$unformatted"; exit 1; fi
	scripts/check-docs.sh
	go vet ./...
	resolve_lint_base() {
		if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1 || ! git rev-parse --verify HEAD >/dev/null 2>&1; then
			return 1
		fi
		local explicit_base="" explicit_var=""
		if [[ -n ${AMBI_LINT_BASE:-} ]]; then
			explicit_base=$AMBI_LINT_BASE
			explicit_var="AMBI_LINT_BASE"
		elif [[ -n ${AMBI_TEST_BASE:-} ]]; then
			explicit_base=$AMBI_TEST_BASE
			explicit_var="AMBI_TEST_BASE"
		fi
		if [[ -n $explicit_base ]]; then
			local base_sha
			if ! base_sha=$(git merge-base "$explicit_base" HEAD 2>/dev/null); then
				echo "check.sh: invalid $explicit_var=$explicit_base" >&2
				return 2
			fi
			printf '%s\n' "$base_sha"
			return 0
		fi
		local cand base_sha
		for cand in origin/main main origin/master master; do
			if git rev-parse --verify "${cand}^{commit}" >/dev/null 2>&1; then
				if base_sha=$(git merge-base "$cand" HEAD 2>/dev/null); then
					printf '%s\n' "$base_sha"
					return 0
				fi
			fi
		done
		return 1
	}
	run_incremental_lint() {
		if [[ -n ${AMBI_CHECK_SKIP_LINT:-} ]]; then
			return 0
		fi
		local lint_base="" base_rc=0
		lint_base=$(resolve_lint_base) || base_rc=$?
		if [[ $base_rc -eq 2 ]]; then
			return 1
		fi
		if [[ $base_rc -ne 0 || -z $lint_base ]]; then
			if [[ -n ${AMBI_CHECK_REQUIRE_LINT:-} ]]; then
				echo "check.sh: incremental lint baseline not found (AMBI_CHECK_REQUIRE_LINT=1)" >&2
				return 1
			fi
			echo "check.sh: skipping incremental lint (no git base ref found)"
			return 0
		fi

		local lint_bin="" tool_msg=""
		if [[ -x scripts/lint-diff.sh ]]; then
			if lint_bin=$(scripts/lint-diff.sh --check-tool 2>&1); then
				if [[ -n ${AMBI_CHECK_LINT_ALL:-} ]]; then
					"$lint_bin" run --new-from-rev="$lint_base" ./...
					"$lint_bin" run --build-tags=ambi_metrics --new-from-rev="$lint_base" ./...
					go run ./internal/cmd/structcheck --base-rev "$lint_base"
				else
					scripts/lint-diff.sh --new-from-rev "$lint_base"
				fi
				return 0
			fi
			tool_msg=$lint_bin
		else
			tool_msg="scripts/lint-diff.sh not executable"
		fi

		if [[ -n ${AMBI_CHECK_REQUIRE_LINT:-} ]]; then
			echo "check.sh: incremental linter check failed ($tool_msg)" >&2
			return 1
		fi
		echo "check.sh: skipping golangci-lint ($tool_msg); running structcheck only (set AMBI_CHECK_REQUIRE_LINT=1 to require)" >&2
		go run ./internal/cmd/structcheck --base-rev "$lint_base"
	}
	run_incremental_lint
	run_gotest() {
		(
			# Keep offline unit tests hermetic and Go test cache reusable across
			# changing host/sandbox proxy ports and ephemeral CA cert paths (D2096).
			# Also strip check.sh matrix mode switches so unit tests invoking check.sh
			# do not inherit CI split flags.
			unset HTTP_PROXY HTTPS_PROXY http_proxy https_proxy NO_PROXY no_proxy SSL_CERT_FILE SSL_CERT_DIR AMBI_CHECK_SKIP_MATRIX AMBI_CHECK_ONLY_MATRIX AMBI_CHECK_TARGETS AMBI_CHECK_SKIP_UI_RACE AMBI_CHECK_SKIP_LINT AMBI_CHECK_REQUIRE_LINT AMBI_CHECK_LINT_ALL AMBI_LINT_BASE AMBI_TEST_SHARD_SLICE
			scripts/test.sh gotest "$@"
		)
	}
	race_all=
	race_ui=
	if [[ -n ${RACE:-} ]]; then
		race_scope=${RACE_SCOPE:-full}
		case $race_scope in
			full)
				race_all=1
				race_ui=1
				;;
			stage)
				race_all=1
				race_ui=
				;;
			*)
				echo "check.sh: unknown RACE_SCOPE=$race_scope (expected full or stage)" >&2
				exit 1
				;;
		esac
	fi
	# Three go test passes; gotest splits ./ui of each across processes
	# (D3403). The second pass passes -run='.*' so it gets a distinct Go test
	# cache ID while reusing the same compiled test binary. Otherwise Go's
	# single input-list slot per test ID ping-pongs with the plain pass on ui
	# tests that open/stat t.TempDir() paths (D2096).
	pass1_pkgs=(./...)
	if [[ -n ${AMBI_CHECK_SKIP_UI_RACE:-} ]]; then
		if [[ -z $race_all ]]; then
			echo "check.sh: AMBI_CHECK_SKIP_UI_RACE requires RACE=1" >&2
			exit 1
		fi
		pass1_pkgs=()
		while IFS= read -r pkg; do
			[[ -n $pkg && $pkg != "github.com/linuxsong/ambi/ui" ]] && pass1_pkgs[${#pass1_pkgs[@]}]=$pkg
		done < <(go list ./...)
		if [[ ${#pass1_pkgs[@]} -eq 0 ]]; then
			echo "check.sh: AMBI_CHECK_SKIP_UI_RACE left no packages for pass1" >&2
			exit 1
		fi
	fi
	pass1=(${race_all:+-race -timeout 35m} "${pass1_pkgs[@]}")
	pass2_pkgs=()
	for d in core dev theme widgets desktop netimage calendar editor chart kit; do
		[[ -d $d ]] && pass2_pkgs[${#pass2_pkgs[@]}]="./$d/..."
	done
	pass2=()
	if [[ ${#pass2_pkgs[@]} -gt 0 ]]; then
		pass2=(AMBI_VERIFY_INCREMENTAL=1 -run='.*' ${race_ui:+-race -timeout 35m} "${pass2_pkgs[@]}")
	fi
	pass3_pkgs=(./internal/layout/)
	[[ -d core ]] && pass3_pkgs=(./core/... "${pass3_pkgs[@]}")
	pass3=(AMBI_VERIFY_INCREMENTAL=1 ${race_ui:+-race -timeout 35m} -tags ambi_metrics "${pass3_pkgs[@]}")
	pass4=(${race_all:+-race -timeout 35m} -tags ambi_layoutcheck ./internal/layout/)
	if [[ -n $race_all ]]; then
		# Race builds multiply CPU and memory usage enough that running other
		# passes alongside a race pass starves 4-core hosts and triggers
		# wall-clock timeouts (D3409), so run passes sequentially when RACE=1.
		run_gotest "${pass1[@]}"
		if [[ ${#pass2[@]} -gt 0 ]]; then
			run_gotest "${pass2[@]}"
		fi
		run_gotest "${pass3[@]}"
		run_gotest "${pass4[@]}"
	else
		# The passes run at the same time and share one pool of shard
		# processes. AMBI_TEST_GO_SHARDS=1 runs them one after another as
		# plain go test.
		gotest_args=("${pass1[@]}")
		if [[ ${#pass2[@]} -gt 0 ]]; then
			gotest_args+=(--- "${pass2[@]}")
		fi
		gotest_args+=(--- "${pass3[@]}" --- "${pass4[@]}")
		run_gotest "${gotest_args[@]}"
	fi
fi

if [[ -z ${AMBI_CHECK_SKIP_MATRIX:-} ]]; then
# Cross-platform vet + build matrix (bash 3.2 compatible: no wait -n or declare -A).
ncpu=$(sysctl -n hw.ncpu 2>/dev/null || nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)
[[ $ncpu =~ ^[1-9][0-9]*$ ]] || ncpu=4
if [[ -n ${AMBI_CHECK_JOBS:-} ]]; then
	jobs=$AMBI_CHECK_JOBS
else
	if [[ $ncpu -le 2 ]]; then
		jobs=1
	elif [[ $ncpu -le 4 ]]; then
		jobs=2
	elif [[ $ncpu -le 8 ]]; then
		jobs=3
	else
		jobs=4
	fi
fi
if ! [[ $jobs =~ ^[1-9][0-9]*$ ]]; then
	echo "check.sh: invalid AMBI_CHECK_JOBS=$jobs (expected positive integer)" >&2
	exit 1
fi
per_job_p=$((ncpu / jobs))
if [[ $per_job_p -lt 1 ]]; then
	per_job_p=1
fi
host_triple="$(go env GOOS)/$(go env GOARCH)/$(go env CGO_ENABLED)"
special_test_tags=(
	"ambi_wayland_test"
	"ambigpu"
	"ambi_atspi_bench"
	"ambi_metrics"
	"ambi_layoutcheck"
	"ambi_accesskit_bench"
	"ambi_gpufault"
)

run_check_cmd() {
	if [[ -n ${AMBI_CHECK_DRYRUN:-} ]]; then
		echo "DRYRUN: GOOS=${GOOS:-} GOARCH=${GOARCH:-} CGO_ENABLED=${CGO_ENABLED:-} $*"
		return 0
	fi
	"$@"
}

compile_test_batches() {
	local p=$1
	local out_prefix=$2
	local pkgs_file=$3
	shift 3

	rm -f "$out_prefix".batch.* || return $?
	awk -v prefix="$out_prefix.batch." '
		NF == 0 { next }
		{
			n = split($0, parts, "/")
			base = parts[n]
			idx = ++seen[base]
			print $0 > (prefix idx)
		}
	' "$pkgs_file" || return $?

	local bf
	for bf in "$out_prefix".batch.*; do
		[[ -e $bf ]] || continue
		local batch_pkgs=()
		local pkg
		while IFS= read -r pkg; do
			[[ -n $pkg ]] && batch_pkgs[${#batch_pkgs[@]}]=$pkg
		done <"$bf"
		if [[ ${#batch_pkgs[@]} -eq 0 ]]; then
			continue
		fi
		local suffix=${bf##*.}
		local out_dir="${out_prefix}.bin.${suffix}"
		if [[ -z ${AMBI_CHECK_DRYRUN:-} ]]; then
			mkdir -p "$out_dir" || return $?
		fi
		run_check_cmd go test -c -p "$p" "$@" -o "$out_dir/" "${batch_pkgs[@]}" || return $?
		if [[ -z ${AMBI_CHECK_DRYRUN:-} ]]; then
			rm -rf "$out_dir" || return $?
		fi
	done
}

run_target() {
	local target=$1 p=$2 host_triple=$3 twork=$4
	local goos=${target%/*}
	local goarch=${target#*/}
	export GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 GOMAXPROCS="$p"
	mkdir -p "$twork" || return $?

	if [[ $goos == ios ]]; then
		local ios_pkgs
		# ios/arm64 requires external (cgo) linking even for go vet's synthesized test
		# packages (cmd/go load.TestPackagesFor), which fails under CGO_ENABLED=0 across
		# macOS/Linux CI. Keep empty-list guard and verify all library packages build;
		# skip test binary linking for ios for the same external-linking reason.
		ios_pkgs=$(go list -e -f '{{if and (ne .Name "main") (or (gt (len .GoFiles) 0) .Error)}}{{.ImportPath}}{{end}}' ./...) || return $?
		if [[ -z $ios_pkgs ]]; then
			echo "check.sh: ios/arm64 package list is empty" >&2
			return 1
		fi
		run_check_cmd go build -p "$p" $ios_pkgs || return $?
		return 0
	fi
	if [[ "$goos/$goarch/0" != "$host_triple" ]]; then
		run_check_cmd go vet -p "$p" ./... || return $?
	fi
	run_check_cmd go build -p "$p" ./... || return $?

	go list -f '{{.ImportPath}}	{{join .GoFiles ","}}|{{join .TestGoFiles ","}}|{{join .XTestGoFiles ","}}' ./... >"$twork/base.list" || return $?
	awk -F'\t' '
		{
			if (NF < 2 || $1 == "") {
				print "check.sh: malformed go list output row" > "/dev/stderr"
				exit 1
			}
			split($2, f, "|")
			if (f[2] != "" || f[3] != "") {
				print $1
			}
		}
	' "$twork/base.list" >"$twork/base.test_pkgs" || return $?
	if [[ ! -s $twork/base.test_pkgs ]]; then
		echo "check.sh: no default test packages discovered for $target" >&2
		return 1
	fi
	compile_test_batches "$p" "$twork/t-base" "$twork/base.test_pkgs" || return $?

	local target_tags=("${special_test_tags[@]}")
	if [[ $goos == darwin && $goarch == arm64 ]]; then
		target_tags+=(
			"ambi_metal_native"
			"ambi_metal_native,ambi_gpufault"
			"ambi_metrics,ambi_metal_native"
		)
	fi
	local tag
	for tag in "${target_tags[@]}"; do
		go list -tags "$tag" -f '{{.ImportPath}}	{{join .GoFiles ","}}|{{join .TestGoFiles ","}}|{{join .XTestGoFiles ","}}' ./... >"$twork/tag.$tag.list" || return $?
		: >"$twork/diff.$tag.test_pkgs" || return $?
		: >"$twork/diff.$tag.build_pkgs" || return $?
		awk -F'\t' -v test_out="$twork/diff.$tag.test_pkgs" -v build_out="$twork/diff.$tag.build_pkgs" '
			NR == FNR {
				if (NF < 2 || $1 == "") {
					print "check.sh: malformed base list row" > "/dev/stderr"
					exit 1
				}
				base[$1] = $2
				next
			}
			{
				if (NF < 2 || $1 == "") {
					print "check.sh: malformed tag list row" > "/dev/stderr"
					exit 1
				}
				if (!($1 in base) || base[$1] != $2) {
					split($2, f, "|")
					if (f[2] != "" || f[3] != "") {
						print $1 > test_out
					} else {
						print $1 > build_out
					}
				}
			}
		' "$twork/base.list" "$twork/tag.$tag.list" || return $?

		if [[ -s $twork/diff.$tag.build_pkgs ]]; then
			local build_pkgs=()
			local pkg
			while IFS= read -r pkg; do
				[[ -n $pkg ]] && build_pkgs[${#build_pkgs[@]}]=$pkg
			done <"$twork/diff.$tag.build_pkgs"
			if [[ ${#build_pkgs[@]} -gt 0 ]]; then
				run_check_cmd go build -tags "$tag" -p "$p" "${build_pkgs[@]}" || return $?
			fi
		fi
		if [[ -s $twork/diff.$tag.test_pkgs ]]; then
			compile_test_batches "$p" "$twork/t-$tag" "$twork/diff.$tag.test_pkgs" -tags "$tag" || return $?
		fi
	done
}

default_targets=(
	"darwin/arm64"
	"linux/amd64"
	"linux/arm64"
	"windows/amd64"
	"js/wasm"
	"android/arm64"
	"ios/arm64"
)
targets=()
if [[ -n ${AMBI_CHECK_TARGETS+x} ]]; then
	raw_targets=${AMBI_CHECK_TARGETS//,/ }
	for req_target in $raw_targets; do
		found=0
		for known_target in "${default_targets[@]}"; do
			if [[ $req_target == "$known_target" ]]; then
				found=1
				break
			fi
		done
		if [[ $found -eq 0 ]]; then
			echo "check.sh: unknown target in AMBI_CHECK_TARGETS: $req_target" >&2
			exit 1
		fi
		targets[${#targets[@]}]=$req_target
	done
	if [[ ${#targets[@]} -eq 0 ]]; then
		echo "check.sh: AMBI_CHECK_TARGETS must not be empty" >&2
		exit 1
	fi
else
	targets=("${default_targets[@]}")
fi
tmp_root="${TMPDIR:-/tmp}"
work=$(mktemp -d "${tmp_root%/}/ambi-check.XXXXXX")
active_pids=()
active_idxs=()
logs=()
rcs=()
cleanup_check() {
	if [[ ${#active_pids[@]} -gt 0 ]]; then
		local p
		for p in "${active_pids[@]}"; do
			pkill -P "$p" 2>/dev/null || true
			kill "$p" 2>/dev/null || true
		done
		wait "${active_pids[@]}" 2>/dev/null || true
	fi
	rm -rf "$work"
}
trap cleanup_check EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

reap_done_jobs() {
	local next_pids=()
	local next_idxs=()
	local k
	for k in "${!active_pids[@]}"; do
		local p=${active_pids[$k]}
		local idx=${active_idxs[$k]}
		if [[ -f "$work/done.$idx" ]] || ! kill -0 "$p" 2>/dev/null; then
			local rc=0
			wait "$p" || rc=$?
			rcs[$idx]=$rc
		else
			next_pids[${#next_pids[@]}]=$p
			next_idxs[${#next_idxs[@]}]=$idx
		fi
	done
	if [[ ${#next_pids[@]} -gt 0 ]]; then
		active_pids=("${next_pids[@]}")
		active_idxs=("${next_idxs[@]}")
	else
		active_pids=()
		active_idxs=()
	fi
}

for i in "${!targets[@]}"; do
	target=${targets[$i]}
	slug=${target//\//_}
	log="$work/$slug.log"
	twork="$work/$slug.work"
	logs[$i]=$log
	rcs[$i]=1
	if [[ $jobs -eq 1 ]]; then
		# Run inside a background subshell rather than "(...) || rc=$?" so set -e
		# stays enabled throughout run_target (bash disables errexit inside || lists).
		(
			run_target "$target" "$per_job_p" "$host_triple" "$twork" >"$log" 2>&1
		) &
		p=$!
		active_pids=("$p")
		rc=0
		wait "$p" || rc=$?
		active_pids=()
		rcs[$i]=$rc
		continue
	fi
	while [[ ${#active_pids[@]} -ge $jobs ]]; do
		reap_done_jobs
		if [[ ${#active_pids[@]} -ge $jobs ]]; then
			sleep 0.1
		fi
	done
	done_file="$work/done.$i"
	(
		trap 'rc=$?; printf "%s\n" "$rc" >"$done_file"' EXIT
		run_target "$target" "$per_job_p" "$host_triple" "$twork" >"$log" 2>&1
	) &
	active_pids[${#active_pids[@]}]=$!
	active_idxs[${#active_idxs[@]}]=$i
done

if [[ ${#active_pids[@]} -gt 0 ]]; then
	for k in "${!active_pids[@]}"; do
		p=${active_pids[$k]}
		idx=${active_idxs[$k]}
		rc=0
		wait "$p" || rc=$?
		rcs[$idx]=$rc
	done
	active_pids=()
	active_idxs=()
fi

matrix_fail=0
for i in "${!targets[@]}"; do
	if [[ ${rcs[$i]} -ne 0 ]]; then
		echo "=== check failed: ${targets[$i]} (exit ${rcs[$i]}) ===" >&2
		cat "${logs[$i]}" >&2
		matrix_fail=1
	elif [[ -n ${AMBI_CHECK_DRYRUN:-} ]]; then
		echo "=== dryrun: ${targets[$i]} ==="
		cat "${logs[$i]}"
	fi
done
if [[ $matrix_fail -ne 0 ]]; then
	exit 1
fi
fi
if [[ -n ${AMBI_CHECK_DRYRUN:-} ]]; then
	echo "check: dryrun ok"
	exit 0
fi
scripts/check-imports.sh
SYMBOLS_ONLY=1 scripts/profile-selfcheck.sh
echo "check: ok"
