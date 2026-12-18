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
	printf '%s\n' "\$*" >"$log_file"
fi
exit 0
EOF
	chmod +x "$path"
}

echo "=== 1. Tool discovery (GOBIN, multi-entry GOPATH) and version parsing ==="
bin_empty="$work/bin_empty"
mkdir -p "$bin_empty"
# Link essential system utilities without exposing any system golangci-lint.
for tool in bash git go grep cat sed awk sort comm printf dirname basename mkdir rm mktemp cp tr find xargs; do
	if found=$(command -v "$tool" 2>/dev/null); then
		ln -sf "$found" "$bin_empty/$tool"
	fi
done

t1_repo="$work/t1_repo"
mkdir -p "$t1_repo/scripts"
cp "$repo_root/scripts/lint-diff.sh" "$t1_repo/scripts/"

# GOBIN lookup when not on PATH.
gobin_dir="$work/gobin"
write_stub_lint "$gobin_dir/golangci-lint" "golangci-lint has version 2.13.0 built with go1.27.0"
got_bin=$(PATH="$bin_empty" GOBIN="$gobin_dir" GOPATH="" bash "$t1_repo/scripts/lint-diff.sh" --check-tool)
if [[ $got_bin != "$gobin_dir/golangci-lint" ]]; then
	echo "expected GOBIN discovery, got: $got_bin" >&2
	exit 1
fi

# Multi-entry GOPATH lookup (second segment has binary).
gp1="$work/gp1"
gp2="$work/gp2"
mkdir -p "$gp1/bin"
write_stub_lint "$gp2/bin/golangci-lint" "golangci-lint has version v2.16.0 built with go1.27.4"
got_bin=$(PATH="$bin_empty" GOBIN="" GOPATH="$gp1:$gp2" bash "$t1_repo/scripts/lint-diff.sh" --check-tool)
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
	if PATH="$bad_bin_dir:$bin_empty" GOBIN="" GOPATH="" bash "$t1_repo/scripts/lint-diff.sh" --check-tool >"$work/ver.out" 2>&1; then
		echo "expected version check failure for: $bad_ver" >&2
		exit 1
	fi
done

echo "=== 2. Filter non-host-buildable / nested go.mod packages while still running structcheck ==="
t2_repo="$work/t2_repo"
mkdir -p "$t2_repo/scripts" "$t2_repo/internal/cmd/structcheck" "$t2_repo/okpkg" "$t2_repo/winonly" "$t2_repo/nestedmod"
cp "$repo_root/scripts/lint-diff.sh" "$t2_repo/scripts/"
cp "$repo_root"/internal/cmd/structcheck/*.go "$t2_repo/internal/cmd/structcheck/"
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
if PATH="$stub_dir:$PATH" bash "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2a.out" 2>&1; then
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
PATH="$stub_dir:$PATH" bash "$t2_repo/scripts/lint-diff.sh" --base origin/main >"$work/t2b.out"
got_args=$(cat "$lint_log")
if [[ $got_args != "run --new-from-merge-base=origin/main ./okpkg" ]]; then
	echo "expected golangci-lint args 'run --new-from-merge-base=origin/main ./okpkg', got: $got_args" >&2
	exit 1
fi
if ! grep -q "winonly/win.go" "$work/t2b.out" || ! grep -q "okpkg/ok.go" "$work/t2b.out"; then
	echo "expected structcheck to scan both okpkg and winonly:" >&2
	cat "$work/t2b.out" >&2
	exit 1
fi

echo "=== 3. CI base resolution 5 scenarios ==="
ci_remote="$work/ci_remote.git"
ci_local="$work/ci_local"
git init --bare -q -b main "$ci_remote"
LC_ALL=C git clone -q "$ci_remote" "$ci_local"
mkdir -p "$ci_local/scripts" "$ci_local/internal/cmd/structcheck" "$ci_local/p"
cp "$repo_root/scripts/lint-diff.sh" "$ci_local/scripts/"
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
	got=$(EVENT_NAME=pull_request PR_BASE_SHA="$m1" DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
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
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA=0000000000000000000000000000000000000000 DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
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
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$f2" DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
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
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$old_tip" DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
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
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$m1" DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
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
	got=$(EVENT_NAME=push PUSH_BEFORE_SHA="$before_ff" DEFAULT_BRANCH=main bash scripts/lint-diff.sh --resolve-ci-base)
	if [[ $got != "$before_ff" ]]; then
		echo "scenario 3.5 main fast-forward mismatch: got=$got want=$before_ff" >&2
		exit 1
	fi
)

echo "=== 4. check.sh AMBI_CHECK_REQUIRE_LINT=1 without git baseline ==="
t4_repo="$work/t4_repo"
mkdir -p "$t4_repo/scripts" "$t4_repo/ui"
cp "$repo_root/scripts/check.sh" "$repo_root/scripts/lint-diff.sh" "$t4_repo/scripts/"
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
if (cd "$t4_repo" && PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_CHECK_REQUIRE_LINT=1 bash scripts/check.sh >"$work/t4a.out" 2>&1); then
	echo "expected check.sh to fail when AMBI_CHECK_REQUIRE_LINT=1 and no git base exists" >&2
	exit 1
fi
if ! grep -q "incremental lint baseline not found" "$work/t4a.out"; then
	echo "unexpected check.sh error output:" >&2
	cat "$work/t4a.out" >&2
	exit 1
fi

# Non-git directory without AMBI_CHECK_REQUIRE_LINT skips cleanly.
(cd "$t4_repo" && PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 bash scripts/check.sh >"$work/t4b.out" 2>&1)
if ! grep -q "skipping incremental lint (no git base ref found)" "$work/t4b.out"; then
	echo "expected clean skip without AMBI_CHECK_REQUIRE_LINT:" >&2
	cat "$work/t4b.out" >&2
	exit 1
fi

# AMBI_CHECK_SKIP_LINT=1 bypasses lint even when AMBI_CHECK_REQUIRE_LINT=1.
(cd "$t4_repo" && PATH="$t4_bin:$bin_empty" AMBI_CHECK_SKIP_MATRIX=1 AMBI_CHECK_SKIP_LINT=1 AMBI_CHECK_REQUIRE_LINT=1 bash scripts/check.sh >"$work/t4c.out" 2>&1)

echo "lint-diff gate tests: ok"
