#!/usr/bin/env bash
# Exercise scripts/lint-diff.sh and scripts/check.sh incremental lint gates
# in disposable repositories (bash 3.2 compatible).
set -euo pipefail
cd "$(dirname "$0")/.."
repo_root=$(pwd -P)

work=$(mktemp -d 2>/dev/null || mktemp -d -t ambi-lint-test)
trap 'rm -rf "$work"' EXIT

write_stub_lint() {
	local path=$1 version_line=$2 log_file=${3:-}
	mkdir -p "$(dirname "$path")"
	cat >"$path" <<EOF
#!/usr/bin/env bash
if [[ \${1:-} == "--version" ]]; then
	echo "$version_line"
	exit 0
fi
if [[ -n "$log_file" ]]; then
	printf '%s\n' "\$*" >>"$log_file"
fi
exit 0
EOF
	chmod +x "$path"
}

echo "=== 1. Tool discovery (GOBIN, multi-entry GOPATH) and version parsing ==="
bin_empty="$work/bin_empty"
mkdir -p "$bin_empty"
# Link essential system utilities without exposing any system golangci-lint.
for tool in bash git go grep cat sed awk sort comm printf dirname basename mkdir rm mktemp cp mv chmod tr find xargs shasum sha256sum; do
	if found=$(command -v "$tool" 2>/dev/null); then
		ln -sf "$found" "$bin_empty/$tool"
	fi
done

t1_repo="$work/t1_repo"
mkdir -p "$t1_repo/scripts/lib"
cp "$repo_root/scripts/lint-diff.sh" "$t1_repo/scripts/"
cp "$repo_root/scripts/lib/cached-go-tool.sh" "$t1_repo/scripts/lib/"

# GOBIN lookup when not on PATH.
gobin_dir="$work/gobin"
write_stub_lint "$gobin_dir/golangci-lint" "golangci-lint has version 2.13.0 built with go1.27.0"
got_bin=$(PATH="$bin_empty" GOBIN="$gobin_dir" GOPATH="" "$BASH" "$t1_repo/scripts/lint-diff.sh" --check-tool)
if [[ $got_bin != "$gobin_dir/golangci-lint" ]]; then
	echo "expected GOBIN discovery, got: $got_bin" >&2
	exit 1
fi

# Multi-entry GOPATH lookup (second segment has binary).
gp1="$work/gp1"
gp2="$work/gp2"
mkdir -p "$gp1/bin"
write_stub_lint "$gp2/bin/golangci-lint" "golangci-lint has version v2.16.0 built with go1.27.4"
got_bin=$(PATH="$bin_empty" GOBIN="" GOPATH="$gp1:$gp2" "$BASH" "$t1_repo/scripts/lint-diff.sh" --check-tool)
if [[ $got_bin != "$gp2/bin/golangci-lint" ]]; then
	echo "expected multi-entry GOPATH discovery, got: $got_bin" >&2
	exit 1
fi

# Reject (devel) output containing go1.27.0 and reject versions < v2.13.0.
bad_bin_dir="$work/bad_bin"
for bad_ver in \
	"golangci-lint has version (devel) built with go1.27.0" \
	"golangci-lint has version 2.12.9 built with go1.27.0" \
	"golangci-lint has version 1.64.8 built with go1.24.0"; do
	write_stub_lint "$bad_bin_dir/golangci-lint" "$bad_ver"
	if PATH="$bad_bin_dir:$bin_empty" GOBIN="" GOPATH="" "$BASH" "$t1_repo/scripts/lint-diff.sh" --check-tool >"$work/ver.out" 2>&1; then
		echo "expected version check failure for: $bad_ver" >&2
		exit 1
	fi
done

# Empty GOPATH / colon / glob-like entries must not trigger bash 3.2 unbound variable or glob errors.
empty_home="$work/empty_home"
mkdir -p "$empty_home"
for gp_val in "" ":" "/no*such*gopath*"; do
	rc=0
	HOME="$empty_home" PATH="$bin_empty" GOBIN="" GOPATH="$gp_val" "$BASH" "$t1_repo/scripts/lint-diff.sh" --check-tool >"$work/gp.out" 2>&1 || rc=$?
	if [[ $rc -ne 1 ]] || ! grep -q "not found" "$work/gp.out"; then
		echo "unexpected result for GOPATH=$gp_val: rc=$rc out=$(cat "$work/gp.out")" >&2
		exit 1
	fi
done

# Explicitly verify empty raw_gopaths when go env GOPATH also prints empty.
empty_go_bin="$work/empty_go_bin"
mkdir -p "$empty_go_bin"
printf '#!/bin/sh\nexit 0\n' >"$empty_go_bin/go"
chmod +x "$empty_go_bin/go"
rc=0
HOME="$empty_home" PATH="$empty_go_bin:$bin_empty" GOBIN="" GOPATH="" "$BASH" "$t1_repo/scripts/lint-diff.sh" --check-tool >"$work/gp_empty.out" 2>&1 || rc=$?
if [[ $rc -ne 1 ]] || ! grep -q "not found" "$work/gp_empty.out"; then
	echo "unexpected result for completely empty GOPATH: rc=$rc out=$(cat "$work/gp_empty.out")" >&2
	exit 1
fi

# Empty --base / --new-from-rev values must exit 2; combining --base and empty --new-from-rev stays mutually exclusive.
for flag_pair in "--base=" "--new-from-rev="; do
	rc=0
	"$BASH" "$t1_repo/scripts/lint-diff.sh" "$flag_pair" >"$work/emptyflag.out" 2>&1 || rc=$?
	if [[ $rc -ne 2 ]] || ! grep -q "must not be empty" "$work/emptyflag.out"; then
		echo "expected exit 2 for $flag_pair, got rc=$rc out=$(cat "$work/emptyflag.out")" >&2
		exit 1
	fi
done
for flag_name in "--base" "--new-from-rev"; do
	rc=0
	"$BASH" "$t1_repo/scripts/lint-diff.sh" "$flag_name" "" >"$work/emptyflag2.out" 2>&1 || rc=$?
	if [[ $rc -ne 2 ]] || ! grep -q "must not be empty" "$work/emptyflag2.out"; then
		echo "expected exit 2 for $flag_name '', got rc=$rc out=$(cat "$work/emptyflag2.out")" >&2
		exit 1
	fi
done
rc=0
"$BASH" "$t1_repo/scripts/lint-diff.sh" --base main --new-from-rev="" >"$work/mutex.out" 2>&1 || rc=$?
if [[ $rc -ne 2 ]] || ! grep -q "mutually exclusive" "$work/mutex.out"; then
	echo "expected exit 2 mutual exclusion for --base main --new-from-rev='': rc=$rc out=$(cat "$work/mutex.out")" >&2
	exit 1
fi

echo "=== 2. Filter non-host-buildable / nested go.mod packages while still running structcheck ==="
t2_repo="$work/t2_repo"
mkdir -p "$t2_repo/scripts/lib" "$t2_repo/internal/cmd/structcheck" "$t2_repo/internal/cmd/ambi-test" "$t2_repo/internal/nativedeps" "$t2_repo/okpkg" "$t2_repo/winonly" "$t2_repo/nestedmod"
cp "$repo_root/scripts/lint-diff.sh" "$t2_repo/scripts/"
cp "$repo_root/scripts/lib/cached-go-tool.sh" "$t2_repo/scripts/lib/"
cp "$repo_root"/internal/cmd/structcheck/*.go "$t2_repo/internal/cmd/structcheck/"
for f in "$repo_root"/internal/cmd/ambi-test/*.go; do
	[[ $f == *_test.go ]] && continue
	sed 's|github.com/linuxsong/ambi/internal/nativedeps|example.com/lintdifftest/internal/nativedeps|g' "$f" >"$t2_repo/internal/cmd/ambi-test/$(basename "$f")"
done
for f in "$repo_root"/internal/nativedeps/*.go; do
	[[ $f == *_test.go ]] && continue
	cp "$f" "$t2_repo/internal/nativedeps/"
done
export AMBI_TEST_STATE_DIR="$work/t2_state"
cat >"$t2_repo/go.mod" <<'EOF'
module example.com/lintdifftest

go 1.27.0
EOF
cat >"$t2_repo/okpkg/ok.go" <<'EOF'
package okpkg

func ok() {}
EOF
cat >"$t2_repo/winonly/win.go" <<'EOF'
//go:build windows

package winonly

func winInit() {}
EOF
cat >"$t2_repo/nestedmod/go.mod" <<'EOF'
module example.com/nestedmod

go 1.27.0
EOF
cat >"$t2_repo/nestedmod/main.go" <<'EOF'
package main

func main() {}
EOF

(
	cd "$t2_repo"
	git init -q -b main
	git config user.name "Test User"
	git config user.email "test@example.com"
	git add -A
	git commit -q -m "base"
	git branch -f origin/main HEAD
)

# Case 2a: Only winonly (incompatible build tag) and nestedmod (nested go.mod) modified,
# with a depth-5 violation in winonly -> golangci-lint must be skipped (not fail),
# and structcheck must STILL run and catch the depth-5 violation.
host_os=$(go env GOOS)
non_host_tag="windows"
if [[ $host_os == "windows" ]]; then
	non_host_tag="linux"
fi
cat >"$t2_repo/winonly/win.go" <<EOF
//go:build $non_host_tag

package winonly

func winDeep(a bool) {
	if a {
		if a {
			if a {
				if a {
					if a {
						_ = a
					}
				}
			}
		}
	}
}
EOF
cat >"$t2_repo/nestedmod/main.go" <<'EOF'
package main

func helper() {}
EOF

lint_log="$work/lint_args.log"
stub_dir="$work/stub_ok"
write_stub_lint "$stub_dir/golangci-lint" "golangci-lint has version 2.16.0 built with go1.27.0" "$lint_log"
: >"$lint_log"
if PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2a.out" 2>&1; then
	echo "expected structcheck failure on non-host OS depth-5 file, got 0:" >&2
	cat "$work/t2a.out" >&2
	exit 1
fi
if [[ -s $lint_log ]]; then
	echo "golangci-lint should have been skipped when only non-host/nested packages changed, got args: $(cat "$lint_log")" >&2
	exit 1
fi
if ! grep -q "skipping golangci-lint" "$work/t2a.out" || ! grep -q "winonly/win.go" "$work/t2a.out"; then
	echo "unexpected output in case 2a:" >&2
	cat "$work/t2a.out" >&2
	exit 1
fi

# Case 2b: Fix winonly to depth 2 and also touch okpkg -> golangci-lint receives ONLY ./okpkg.
cat >"$t2_repo/winonly/win.go" <<EOF
//go:build $non_host_tag

package winonly

func winOk(a bool) {
	if a {
		_ = a
	}
}
EOF
cat >"$t2_repo/okpkg/ok.go" <<'EOF'
package okpkg

func ok(a bool) {
	if a {
		_ = a
	}
}
EOF
: >"$lint_log"
PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2b.out"
got_args=$(cat "$lint_log")
want_args="run --new-from-merge-base=origin/main ./okpkg"
if [[ $got_args != "$want_args" ]]; then
	echo "expected golangci-lint args:" >&2
	printf '%s\n' "$want_args" >&2
	echo "got:" >&2
	printf '%s\n' "$got_args" >&2
	exit 1
fi
if ! grep -q "winonly/win.go" "$work/t2b.out" || ! grep -q "okpkg/ok.go" "$work/t2b.out"; then
	echo "expected structcheck to scan both okpkg and winonly:" >&2
	cat "$work/t2b.out" >&2
	exit 1
fi

# Case 2c: Package loading error (mismatched package names) must fail non-zero and never skip cleanly.
cat >"$t2_repo/okpkg/bad_test.go" <<'EOF'
package wrongpkg
EOF
if PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2c.out" 2>&1; then
	echo "expected lint-diff.sh to fail on go list package conflict, got 0:" >&2
	cat "$work/t2c.out" >&2
	exit 1
fi
if PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main ./okpkg >"$work/t2c_exp.out" 2>&1; then
	echo "expected explicit lint-diff.sh to fail on package conflict, got 0:" >&2
	cat "$work/t2c_exp.out" >&2
	exit 1
fi
rm -f "$t2_repo/okpkg/bad_test.go"

# Case 2d: Explicit targets targeting ambi_metrics-only and !ambi_metrics-only packages
# invoke only the matching build-tag pass without failing on build-constraint exclusions.
mkdir -p "$t2_repo/metricsonly" "$t2_repo/nometrics"
cat >"$t2_repo/metricsonly/m.go" <<'EOF'
//go:build ambi_metrics

package metricsonly

func m() {}
EOF
cat >"$t2_repo/nometrics/n.go" <<'EOF'
//go:build !ambi_metrics

package nometrics

func n() {}
EOF
: >"$lint_log"
PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main ./metricsonly >"$work/t2d_m.out"
got_args=$(cat "$lint_log")
want_args="run --build-tags=ambi_metrics --new-from-merge-base=origin/main ./metricsonly"
if [[ $got_args != "$want_args" ]]; then
	echo "case 2d metricsonly args mismatch: got=$got_args want=$want_args" >&2
	exit 1
fi
: >"$lint_log"
PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main ./nometrics >"$work/t2d_n.out"
got_args=$(cat "$lint_log")
want_args="run --new-from-merge-base=origin/main ./nometrics"
if [[ $got_args != "$want_args" ]]; then
	echo "case 2d nometrics args mismatch: got=$got_args want=$want_args" >&2
	exit 1
fi

# Case 2e: Mixed diff (okpkg without ambi_metrics constraint + mixedpkg with one)
# runs the default pass on both, runs --build-tags=ambi_metrics ONLY on ./mixedpkg,
# and reuses the cached structcheck binary on repeat invocations without rebuilding.
mkdir -p "$t2_repo/mixedpkg"
cat >"$t2_repo/mixedpkg/base.go" <<'EOF'
package mixedpkg

func baseFn() {}
EOF
cat >"$t2_repo/mixedpkg/m.go" <<'EOF'
//go:build ambi_metrics

package mixedpkg

func metricsFn() {}
EOF
t2e_state="$work/t2e_state"
t2e_build_log="$work/t2e_build.log"
t2e_go_bin="$work/t2e_go_bin"
mkdir -p "$t2e_go_bin"
real_go=$(command -v go)
cat >"$t2e_go_bin/go" <<EOF
#!/usr/bin/env bash
if [[ \${1:-} == "build" ]]; then
	printf '%s\n' "\$*" >>"$t2e_build_log"
fi
exec "$real_go" "\$@"
EOF
chmod +x "$t2e_go_bin/go"
: >"$lint_log"
: >"$t2e_build_log"
AMBI_TEST_STATE_DIR="$t2e_state" PATH="$t2e_go_bin:$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2e_1.out"
got_args=$(cat "$lint_log")
want_args=$(printf 'run --new-from-merge-base=origin/main ./mixedpkg ./nometrics ./okpkg\nrun --build-tags=ambi_metrics --new-from-merge-base=origin/main ./metricsonly ./mixedpkg')
if [[ $got_args != "$want_args" ]]; then
	echo "case 2e mixed args mismatch: got=$got_args want=$want_args" >&2
	exit 1
fi
first_builds=$(wc -l <"$t2e_build_log" | tr -d ' ')
if [[ $first_builds -ne 2 ]]; then
	echo "case 2e expected 2 initial tool builds (ambi-test + structcheck), got $first_builds" >&2
	exit 1
fi
: >"$lint_log"
AMBI_TEST_STATE_DIR="$t2e_state" PATH="$t2e_go_bin:$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2e_2.out"
second_builds=$(wc -l <"$t2e_build_log" | tr -d ' ')
if [[ $second_builds -ne 2 ]]; then
	echo "case 2e expected cached tool hits (2 total builds), got $second_builds" >&2
	exit 1
fi
# Case 2f: BOM, block comment before package, transitive dependency (wayland/input_time
# pattern), and explicit full import path.
mkdir -p "$t2_repo/bompkg" "$t2_repo/blkpkg" "$t2_repo/mbase" "$t2_repo/mconsumer"
printf '\357\273\277//go:build ambi_metrics\n\npackage bompkg\nfunc B() {}\n' >"$t2_repo/bompkg/b.go"
printf '/*\npackage fake\n*/\n//go:build ambi_metrics\n\npackage blkpkg\nfunc K() {}\n' >"$t2_repo/blkpkg/k.go"
printf '//go:build !ambi_metrics\n\npackage mbase\nconst Flag = false\n' >"$t2_repo/mbase/off.go"
printf '//go:build ambi_metrics\n\npackage mbase\nconst Flag = true\n' >"$t2_repo/mbase/on.go"
printf 'package mconsumer\nimport "example.com/lintdifftest/mbase"\nfunc Use() bool { return mbase.Flag }\n' >"$t2_repo/mconsumer/c.go"
: >"$lint_log"
AMBI_TEST_STATE_DIR="$t2e_state" PATH="$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main ./okpkg example.com/lintdifftest/mconsumer ./bompkg ./blkpkg >"$work/t2f.out"
got_args=$(cat "$lint_log")
want_args=$(printf 'run --new-from-merge-base=origin/main ./blkpkg ./bompkg ./mconsumer ./okpkg\nrun --build-tags=ambi_metrics --new-from-merge-base=origin/main ./blkpkg ./bompkg ./mconsumer')
# Note: blkpkg and bompkg have only ambi_metrics files, so default pass excludes them.
want_args=$(printf 'run --new-from-merge-base=origin/main ./mconsumer ./okpkg\nrun --build-tags=ambi_metrics --new-from-merge-base=origin/main ./blkpkg ./bompkg ./mconsumer')
if [[ $got_args != "$want_args" ]]; then
	echo "case 2f args mismatch: got=$got_args want=$want_args" >&2
	exit 1
fi
rm -rf "$t2_repo/bompkg" "$t2_repo/blkpkg" "$t2_repo/mbase" "$t2_repo/mconsumer"
# Clean up Case 2e files and confirm zero metrics-constrained packages skip the second go list.
rm -rf "$t2_repo/mixedpkg" "$t2_repo/metricsonly" "$t2_repo/nometrics"
t2e_list_log="$work/t2e_list.log"
cat >"$t2e_go_bin/go" <<EOF
#!/usr/bin/env bash
if [[ \${1:-} == "list" && \${2:-} != "-m" ]]; then
	printf '%s\n' "\$*" >>"$t2e_list_log"
fi
exec "$real_go" "\$@"
EOF
chmod +x "$t2e_go_bin/go"
: >"$lint_log"
: >"$t2e_list_log"
AMBI_TEST_STATE_DIR="$t2e_state" PATH="$t2e_go_bin:$stub_dir:$PATH" "$BASH" "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2e_skip.out"
list_calls=$(wc -l <"$t2e_list_log" | tr -d ' ')
if [[ $list_calls -ne 1 ]]; then
	echo "case 2e expected 1 go list call when zero metrics-constrained packages changed, got $list_calls: $(cat "$t2e_list_log")" >&2
	exit 1
fi

echo "=== 3. CI base resolution 5 scenarios ==="
ci_remote="$work/ci_remote.git"
ci_local="$work/ci_local"
git init --bare -q -b main "$ci_remote"
LC_ALL=C git clone -q "$ci_remote" "$ci_local"
mkdir -p "$ci_local/scripts/lib" "$ci_local/internal/cmd/structcheck" "$ci_local/p"
cp "$repo_root/scripts/lint-diff.sh" "$ci_local/scripts/"
cp "$repo_root/scripts/lib/cached-go-tool.sh" "$ci_local/scripts/lib/"
cp "$repo_root"/internal/cmd/structcheck/*.go "$ci_local/internal/cmd/structcheck/"
cat >"$ci_local/go.mod" <<'EOF'
module example.com/citest

go 1.27.0
EOF
cat >"$ci_local/p/p.go" <<'EOF'
package p

func baseFunc() {}
EOF
(
	cd "$ci_local"
	git config user.name "Test User"
	git config user.email "test@example.com"
	git add -A
	git commit -q -m "M0"
	m0=$(git rev-parse HEAD)
	echo "// m1" >>p/p.go
	git commit -am "M1" -q
	m1=$(git rev-parse HEAD)
	git push -q -u origin main

	# Scenario 3.1: pull_request merge commit.
	git checkout -q -b pr-branch "$m1"
	cat >p/pr.go <<'EOF'
package p

func prFunc() {}
EOF
	git add p/pr.go
	git commit -q -m "PR1"
	pr_head=$(git rev-parse HEAD)
	git checkout -q --detach "$m1"
	git merge -q --no-ff "$pr_head" -m "Merge PR"
	got=$(EVENT_NAME=pull_request PR_BASE_SHA="$m1" DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$m1" ]]; then
		echo "scenario 3.1 PR merge base mismatch: got=$got want=$m1" >&2
		exit 1
	fi

	# Scenario 3.2: multi-commit initial push to feature branch (before=0000...).
	git checkout -q -b feat "$m1"
	cat >p/f1.go <<'EOF'
package p

func f1(a bool) {
	if a {
		if a {
			if a {
				if a {
					if a {
						_ = a
					}
				}
			}
		}
	}
}
EOF
	git add p/f1.go
	git commit -q -m "F1"
	cat >p/f2.go <<'EOF'
package p

func f2() {}
EOF
	git add p/f2.go
	git commit -q -m "F2"
	f2=$(git rev-parse HEAD)
	git push -q -u origin feat
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA=0000000000000000000000000000000000000000 DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$m1" ]]; then
		echo "scenario 3.2 initial branch multi-commit push mismatch: got=$got want=$m1" >&2
		exit 1
	fi

	# Scenario 3.3: second push to feature branch must still catch F1's depth-5 violation.
	cat >p/f3.go <<'EOF'
package p

func f3() {}
EOF
	git add p/f3.go
	git commit -q -m "F3"
	git push -q origin feat
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$f2" DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$m1" ]]; then
		echo "scenario 3.3 second push mismatch: got=$got want=$m1" >&2
		exit 1
	fi
	if go run ./internal/cmd/structcheck --base-rev "$got" >"$work/s3.out" 2>&1; then
		echo "scenario 3.3 structcheck should catch F1 violation across second push" >&2
		exit 1
	fi
	if ! grep -q "p/f1.go" "$work/s3.out"; then
		echo "scenario 3.3 missing p/f1.go in structcheck output:" >&2
		cat "$work/s3.out" >&2
		exit 1
	fi

	# Scenario 3.4: non-ancestor force push (a: feature branch, b: default branch main).
	old_tip=$(git rev-parse HEAD)
	git reset --hard -q "$m1"
	cat >p/f_rebased.go <<'EOF'
package p

func fRebased() {}
EOF
	git add p/f_rebased.go
	git commit -q -m "F rebased"
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$old_tip" DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$m1" ]]; then
		echo "scenario 3.4a feature force-push mismatch: got=$got want=$m1" >&2
		exit 1
	fi

	git checkout -q main
	git reset --hard -q "$m0"
	cat >p/rewritten.go <<'EOF'
package p

func rewritten() {}
EOF
	git add p/rewritten.go
	git commit -q -m "Rewritten M2"
	rewritten_head=$(git rev-parse HEAD)
	git push -q --force origin main
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$m1" DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	want_parent=$(git rev-parse "${rewritten_head}~1")
	if [[ $got != "$want_parent" ]]; then
		echo "scenario 3.4b main non-ancestor force-push mismatch: got=$got want=$want_parent" >&2
		exit 1
	fi

	# Scenario 3.5: direct push to main fast-forwarding multiple commits.
	before_ff=$(git rev-parse HEAD)
	echo "// m3" >>p/p.go
	git commit -am "M3" -q
	echo "// m4" >>p/p.go
	git commit -am "M4" -q
	git push -q origin main
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$before_ff" DEFAULT_BRANCH=main "$BASH" scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$before_ff" ]]; then
		echo "scenario 3.5 main fast-forward mismatch: got=$got want=$before_ff" >&2
		exit 1
	fi
)

echo "=== 4. check.sh AMBI_CHECK_REQUIRE_LINT=1 without git baseline ==="
t4_repo="$work/t4_repo"
mkdir -p "$t4_repo/scripts/lib" "$t4_repo/ui" "$t4_repo/internal/cmd/structcheck"
cp "$repo_root/scripts/check.sh" "$repo_root/scripts/lint-diff.sh" "$t4_repo/scripts/"
cp "$repo_root/scripts/lib/cached-go-tool.sh" "$t4_repo/scripts/lib/"
printf 'package main\nfunc main() {}\n' >"$t4_repo/internal/cmd/structcheck/main.go"
for s in check-docs.sh test.sh check-imports.sh profile-selfcheck.sh; do
	printf '#!/bin/sh\nexit 0\n' >"$t4_repo/scripts/$s"
	chmod +x "$t4_repo/scripts/$s"
done
t4_bin="$work/t4_bin"
mkdir -p "$t4_bin"
printf '#!/bin/sh\nexit 0\n' >"$t4_bin/go"
printf '#!/bin/sh\nexit 0\n' >"$t4_bin/gofmt"
chmod +x "$t4_bin/go" "$t4_bin/gofmt"

# Non-git directory with AMBI_CHECK_REQUIRE_LINT=1 must fail.
if (cd "$t4_repo" && HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_CHECK_REQUIRE_LINT=1 "$BASH" scripts/check.sh >"$work/t4a.out" 2>&1); then
	echo "expected check.sh to fail when AMBI_CHECK_REQUIRE_LINT=1 and no git base exists" >&2
	exit 1
fi
if ! grep -q "incremental lint baseline not found" "$work/t4a.out"; then
	echo "unexpected check.sh error output:" >&2
	cat "$work/t4a.out" >&2
	exit 1
fi

# Non-git directory without AMBI_CHECK_REQUIRE_LINT skips cleanly.
(cd "$t4_repo" && HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 "$BASH" scripts/check.sh >"$work/t4b.out" 2>&1)
if ! grep -q "skipping incremental lint (no git base ref found)" "$work/t4b.out"; then
	echo "expected clean skip without AMBI_CHECK_REQUIRE_LINT:" >&2
	cat "$work/t4b.out" >&2
	exit 1
fi

# AMBI_CHECK_SKIP_LINT=1 bypasses lint even when AMBI_CHECK_REQUIRE_LINT=1.
(cd "$t4_repo" && HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_CHECK_SKIP_LINT=1 AMBI_CHECK_REQUIRE_LINT=1 "$BASH" scripts/check.sh >"$work/t4c.out" 2>&1)

# Git repo with AMBI_TEST_BASE fallback when AMBI_LINT_BASE is unset.
t4_go_log="$work/t4_go.log"
export MOCK_T4_GO_LOG="$t4_go_log"
cat >"$t4_bin/go" <<'EOF'
#!/bin/sh
if [ "$1" = "version" ]; then
	echo "go version go1.27.0"
	exit 0
fi
if [ "$1" = "build" ] && [ "$2" = "-o" ]; then
	out=$3
	cat >"$out" <<'STUB'
#!/bin/sh
printf 'run ./internal/cmd/structcheck %s\n' "$*" >>"$MOCK_T4_GO_LOG"
exit 0
STUB
	chmod +x "$out"
	exit 0
fi
exit 0
EOF
chmod +x "$t4_bin/go"
export AMBI_TEST_STATE_DIR="$work/t4_state"
(
	cd "$t4_repo"
	git init -q -b dev
	git config user.name "Test User"
	git config user.email "test@example.com"
	touch a.go
	git add -A
	git commit -q -m "c1"
	c1=$(git rev-parse HEAD)
	echo "// c2" >>a.go
	git commit -am "c2" -q
	c2=$(git rev-parse HEAD)

	# AMBI_TEST_BASE resolves merge-base when AMBI_LINT_BASE is unset.
	: >"$t4_go_log"
	HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_TEST_BASE="$c1" "$BASH" scripts/check.sh >"$work/t4d.out" 2>&1
	if ! grep -Fxq "run ./internal/cmd/structcheck --base-rev $c1" "$t4_go_log"; then
		echo "expected check.sh to fall back to AMBI_TEST_BASE=$c1, log=$(cat "$t4_go_log")" >&2
		exit 1
	fi

	# Invalid AMBI_TEST_BASE returns non-zero when AMBI_LINT_BASE is unset.
	if HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_TEST_BASE="no_such_ref" "$BASH" scripts/check.sh >"$work/t4e.out" 2>&1; then
		echo "expected invalid AMBI_TEST_BASE to fail check.sh" >&2
		exit 1
	fi
	if ! grep -q "invalid AMBI_TEST_BASE=no_such_ref" "$work/t4e.out"; then
		echo "unexpected error for invalid AMBI_TEST_BASE: $(cat "$work/t4e.out")" >&2
		exit 1
	fi

	# AMBI_LINT_BASE takes precedence over AMBI_TEST_BASE.
	: >"$t4_go_log"
	HOME="$empty_home" GOBIN="" GOPATH="" PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_LINT_BASE="$c2" AMBI_TEST_BASE="no_such_ref" "$BASH" scripts/check.sh >"$work/t4f.out" 2>&1
	if ! grep -Fxq "run ./internal/cmd/structcheck --base-rev $c2" "$t4_go_log"; then
		echo "expected AMBI_LINT_BASE to override AMBI_TEST_BASE, log=$(cat "$t4_go_log")" >&2
		exit 1
	fi
)

echo "lint-diff gate tests: ok"
