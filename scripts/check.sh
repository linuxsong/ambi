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
					# shellcheck source=scripts/lib/cached-go-tool.sh
					source scripts/lib/cached-go-tool.sh
					ambi_run_cached_go_tool ./internal/cmd/structcheck --base-rev "$lint_base"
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
		# shellcheck source=scripts/lib/cached-go-tool.sh
		source scripts/lib/cached-go-tool.sh
		ambi_run_cached_go_tool ./internal/cmd/structcheck --base-rev "$lint_base"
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
	[[ -d internal/idleprobe ]] && pass3_pkgs=(./internal/idleprobe/ "${pass3_pkgs[@]}")
	[[ -d e2e/testdata/idleprobe ]] && pass3_pkgs=(./e2e/testdata/idleprobe "${pass3_pkgs[@]}")
	[[ -d core ]] && pass3_pkgs=(./core/... "${pass3_pkgs[@]}")
	pass3=(AMBI_VERIFY_INCREMENTAL=1 ${race_ui:+-race -timeout 35m} -tags ambi_metrics "${pass3_pkgs[@]}")
	pass4=(${race_all:+-race -timeout 35m} -tags ambi_layoutcheck ./internal/layout/)
	if [[ -n $race_all ]]; then
		# Race builds multiply CPU and memory usage enough that running other
		# passes alongside a race pass starves 4-core hosts and triggers
		# wall-clock timeouts (D3409), so run passes sequentially when RACE=1.
		run_gotest "${pass1[@]}"
		if [[ -z $race_ui && ${#pass2[@]} -gt 0 ]]; then
			# In RACE_SCOPE=stage, pass2 and pass3 are both non-race; run them
			# together in one gotest call while keeping -race passes isolated (D3409).
			run_gotest "${pass2[@]}" --- "${pass3[@]}"
		else
			if [[ ${#pass2[@]} -gt 0 ]]; then
				run_gotest "${pass2[@]}"
			fi
			run_gotest "${pass3[@]}"
		fi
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
	scripts/test.sh check-matrix
fi

if [[ -n ${AMBI_CHECK_DRYRUN:-} ]]; then
	echo "check: dryrun ok"
	exit 0
fi
scripts/check-imports.sh
SYMBOLS_ONLY=1 scripts/profile-selfcheck.sh
echo "check: ok"
