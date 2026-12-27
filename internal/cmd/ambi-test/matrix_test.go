package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type goListPkg struct {
	ImportPath   string
	Name         string
	GoFiles      []string
	TestGoFiles  []string
	XTestGoFiles []string
	SFiles       []string
}

func runGoListOracle(t *testing.T, repoDir, goos, goarch, rawTags string) map[string]pkgSnapshot {
	t.Helper()
	args := []string{"list", "-json=ImportPath,Name,GoFiles,TestGoFiles,XTestGoFiles,SFiles"}
	if rawTags != "" {
		args = append(args, "-tags", rawTags)
	}
	args = append(args, "./...")
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = repoDir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list (%s/%s tags=%q) failed: %v", goos, goarch, rawTags, err)
	}
	res := make(map[string]pkgSnapshot)
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p goListPkg
		if err := dec.Decode(&p); err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		if len(p.GoFiles) == 0 && len(p.TestGoFiles) == 0 && len(p.XTestGoFiles) == 0 {
			continue
		}
		slices.Sort(p.GoFiles)
		slices.Sort(p.TestGoFiles)
		slices.Sort(p.XTestGoFiles)
		slices.Sort(p.SFiles)
		res[p.ImportPath] = pkgSnapshot{
			importPath:   p.ImportPath,
			name:         p.Name,
			goFiles:      p.GoFiles,
			testGoFiles:  p.TestGoFiles,
			xTestGoFiles: p.XTestGoFiles,
			sFiles:       p.SFiles,
		}
	}
	return res
}

// TestMatrixPlanMatchesRealGoListOracle verifies every target and every tag
// in the current repository against real `go list` package by package, file by file.
func TestMatrixPlanMatchesRealGoListOracle(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real go list oracle across 7 targets")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	modPath, err := readModulePath(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	vfs, err := scanRepoVFS(repoRoot, modPath)
	if err != nil {
		t.Fatal(err)
	}
	scanDur := time.Since(start)
	t.Logf("scanRepoVFS scanned %d pkg dirs in %s", len(vfs.pkgDirs), scanDur)

	for _, target := range defaultMatrixTargets {
		goos, goarch, _ := strings.Cut(target, "/")
		if goos == "ios" {
			// ios/arm64 library packages match go list -e filtering (non-main, len(GoFiles) > 0).
			baseView, _, err := vfs.evaluateView(goos, goarch, "")
			if err != nil {
				t.Fatalf("evaluateView(%s): %v", target, err)
			}
			var got []string
			for imp, p := range baseView {
				if p.name != "main" && len(p.goFiles) > 0 {
					got = append(got, imp)
				}
			}
			slices.Sort(got)
			cmd := exec.CommandContext(t.Context(), "go", "list", "-e", "-f", `{{if and (ne .Name "main") (or (gt (len .GoFiles) 0) .Error)}}{{.ImportPath}}{{end}}`, "./...")
			cmd.Dir = repoRoot
			cmd.Env = append(os.Environ(), "GOOS=ios", "GOARCH=arm64", "CGO_ENABLED=0")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("go list ios/arm64: %v", err)
			}
			want := strings.Fields(string(out))
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("ios/arm64 mismatch:\ngot  (%d): %v\nwant (%d): %v", len(got), got, len(want), want)
			}
			continue
		}

		tagsList := append([]string{""}, targetTagsFor(goos, goarch)...)
		for _, rawTags := range tagsList {
			gotView, _, err := vfs.evaluateView(goos, goarch, rawTags)
			if err != nil {
				t.Fatalf("evaluateView(%s tags=%q): %v", target, rawTags, err)
			}
			wantView := runGoListOracle(t, repoRoot, goos, goarch, rawTags)
			if len(gotView) != len(wantView) {
				t.Fatalf("%s tags=%q: pkg count got=%d want=%d", target, rawTags, len(gotView), len(wantView))
			}
			for imp, want := range wantView {
				got, ok := gotView[imp]
				if !ok {
					t.Fatalf("%s tags=%q: missing package %s", target, rawTags, imp)
				}
				if got.name != want.name ||
					!slices.Equal(got.goFiles, want.goFiles) ||
					!slices.Equal(got.testGoFiles, want.testGoFiles) ||
					!slices.Equal(got.xTestGoFiles, want.xTestGoFiles) ||
					!slices.Equal(got.sFiles, want.sFiles) {
					t.Fatalf("%s tags=%q pkg=%s mismatch:\ngot : %+v\nwant: %+v", target, rawTags, imp, got, want)
				}
			}
		}
	}
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMatrixPlanSyntheticFixtures(t *testing.T) {
	// 1. Covers import "C" exclusion, .s files, implicit unix tag, //go:build vs // +build
	// precedence, nested go.mod skipping, reverse-dep prod diff, independent main package,
	// and equivalent composite tag skipping.
	repo := t.TempDir()
	writeTestFile(t, repo, "go.mod", "module example.com/mat\n\ngo 1.27\n")
	writeTestFile(t, repo, "base/base.go", "package base\nfunc V() int { return 1 }\n")
	writeTestFile(t, repo, "base/base_test.go", "package base\nimport \"testing\"\nfunc TestBase(t *testing.T) {}\n")
	writeTestFile(t, repo, "base/unix_only.go", "//go:build unix\n\npackage base\nfunc Unix() {}\n")
	writeTestFile(t, repo, "base/cgo_only.go", "package base\nimport \"C\"\nfunc Cgo() {}\n")
	writeTestFile(t, repo, "base/asm_windows_amd64.s", "//go:build windows && amd64\nTEXT ·Asm(SB),$0\n\tRET\n")
	// //go:build takes precedence over conflicting // +build line.
	writeTestFile(t, repo, "base/prec_on.go", "//go:build ambi_metrics\n// +build !ambi_metrics\n\npackage base\nfunc M() {}\n")
	// Package with prod-only tag change and no tests -> triggers rev deps.
	writeTestFile(t, repo, "lib/lib.go", "//go:build !ambi_metrics\n\npackage lib\nfunc Lib() int { return 0 }\n")
	writeTestFile(t, repo, "lib/lib_on.go", "//go:build ambi_metrics\n\npackage lib\nfunc Lib() int { return 1 }\n")
	// Reverse dependency library and main binary importing lib.
	writeTestFile(t, repo, "mid/mid.go", "package mid\nimport \"example.com/mat/lib\"\nfunc Mid() int { return lib.Lib() }\n")
	writeTestFile(t, repo, "mid/mid_test.go", "package mid\nimport \"testing\"\nfunc TestMid(t *testing.T) {}\n")
	writeTestFile(t, repo, "cmd/app/main.go", "package main\nimport \"example.com/mat/mid\"\nfunc main() { _ = mid.Mid() }\n")
	// Duplicate basename packages for batch splitting.
	writeTestFile(t, repo, "a/util/u.go", "package util\n")
	writeTestFile(t, repo, "a/util/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	writeTestFile(t, repo, "b/util/u.go", "package util\n")
	writeTestFile(t, repo, "b/util/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	// Metal native tag without gpufault intersection -> composite tag matches ambi_metal_native.
	writeTestFile(t, repo, "gfx/gfx_metal.go", "//go:build darwin && arm64 && ambi_metal_native\n\npackage gfx\nfunc Metal() {}\n")
	// Nested module must be skipped completely (even with multiple packages inside).
	writeTestFile(t, repo, "nested/go.mod", "module example.com/nested\n\ngo 1.27\n")
	writeTestFile(t, repo, "nested/a.go", "package one\n")
	writeTestFile(t, repo, "nested/b.go", "package two\n")

	// Verify darwin/arm64 plan.
	plan, err := buildMatrixPlan(repo, []string{"darwin/arm64", "windows/amd64"}, "darwin/arm64/0")
	if err != nil {
		t.Fatal(err)
	}
	darwinTP := plan.targets[0]
	if darwinTP.runVet {
		t.Fatal("host target darwin/arm64/0 must skip go vet")
	}
	if len(darwinTP.baseTests) != 2 {
		t.Fatalf("duplicate basename util must split into 2 batches, got %v", darwinTP.baseTests)
	}
	// Check ambi_metrics job picked up base (test), lib (build), mid (revDep build), cmd/app (revDep main build).
	var metricsJob *tagJobPlan
	for i := range darwinTP.tagJobs {
		if darwinTP.tagJobs[i].tags == "ambi_metrics" {
			metricsJob = &darwinTP.tagJobs[i]
		}
	}
	if metricsJob == nil {
		t.Fatalf("missing ambi_metrics job in %+v", darwinTP.tagJobs)
	}
	if !slices.Contains(metricsJob.buildPkgs, "example.com/mat/lib") ||
		!slices.Contains(metricsJob.buildPkgs, "example.com/mat/mid") ||
		!slices.Equal(metricsJob.mainBuildPkgs, []string{"example.com/mat/cmd/app"}) ||
		metricsJob.revDepCount < 2 {
		t.Fatalf("unexpected ambi_metrics job (reverse deps / main build): %+v", *metricsJob)
	}
	// Check composite tag skip: ambi_metal_native,ambi_gpufault matches ambi_metal_native.
	var sawCompositeSkip, sawBaseSkip bool
	for _, sk := range darwinTP.skipped {
		if sk.tags == "ambi_metal_native,ambi_gpufault" && sk.reason == "matches:ambi_metal_native" {
			sawCompositeSkip = true
		}
		if sk.tags == "ambi_wayland_test" && sk.reason == "matches-base" {
			sawBaseSkip = true
		}
	}
	if !sawCompositeSkip || !sawBaseSkip {
		t.Fatalf("expected composite and base skips, got %+v", darwinTP.skipped)
	}

	// Verify VFS handles unix, CGO exclusion, //go:build precedence, and windows .s file.
	vfs, err := scanRepoVFS(repo, "example.com/mat")
	if err != nil {
		t.Fatal(err)
	}
	darwinBase, _, err := vfs.evaluateView("darwin", "arm64", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(darwinBase["example.com/mat/base"].goFiles, "unix_only.go") {
		t.Fatalf("darwin/arm64 should include unix_only.go, got %v", darwinBase["example.com/mat/base"].goFiles)
	}
	if slices.Contains(darwinBase["example.com/mat/base"].goFiles, "cgo_only.go") {
		t.Fatalf("CGO_ENABLED=0 should exclude cgo_only.go, got %v", darwinBase["example.com/mat/base"].goFiles)
	}
	if slices.Contains(darwinBase["example.com/mat/base"].goFiles, "prec_on.go") {
		t.Fatalf("//go:build ambi_metrics must override // +build !ambi_metrics")
	}
	winBase, _, err := vfs.evaluateView("windows", "amd64", "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(winBase["example.com/mat/base"].goFiles, "unix_only.go") {
		t.Fatalf("windows/amd64 must exclude unix_only.go")
	}
	if !slices.Equal(winBase["example.com/mat/base"].sFiles, []string{"asm_windows_amd64.s"}) {
		t.Fatalf("windows/amd64 missing .s file: %v", winBase["example.com/mat/base"].sFiles)
	}

	// 2. MultiplePackageError must fail closed.
	badRepo := t.TempDir()
	writeTestFile(t, badRepo, "go.mod", "module example.com/bad\n\ngo 1.27\n")
	writeTestFile(t, badRepo, "dup/a.go", "package alpha\n")
	writeTestFile(t, badRepo, "dup/b.go", "package beta\n")
	if _, err := buildMatrixPlan(badRepo, []string{"linux/amd64"}, "darwin/arm64/0"); err == nil || !strings.Contains(err.Error(), "found packages") {
		t.Fatalf("expected MultiplePackageError fail-closed, got: %v", err)
	}

	// 3. Invalid build constraint / syntax error must fail closed.
	synRepo := t.TempDir()
	writeTestFile(t, synRepo, "go.mod", "module example.com/syn\n\ngo 1.27\n")
	writeTestFile(t, synRepo, "p/bad.go", "//go:build (\n\npackage p\n")
	if _, err := buildMatrixPlan(synRepo, []string{"linux/amd64"}, "darwin/arm64/0"); err == nil {
		t.Fatal("expected invalid //go:build syntax error to fail closed")
	}
}

func TestMatrixTargetsAndJobsValidation(t *testing.T) {
	got, err := parseMatrixTargets("", false)
	if err != nil || !slices.Equal(got, defaultMatrixTargets) {
		t.Fatalf("default targets = %v, %v", got, err)
	}
	got, err = parseMatrixTargets("windows/amd64,js/wasm", true)
	if err != nil || !slices.Equal(got, []string{"windows/amd64", "js/wasm"}) {
		t.Fatalf("explicit targets = %v, %v", got, err)
	}
	if _, err := parseMatrixTargets("", true); err == nil || !strings.Contains(err.Error(), "AMBI_CHECK_TARGETS must not be empty") {
		t.Fatalf("empty targets err = %v", err)
	}
	if _, err := parseMatrixTargets("linux/amd64,plan9/386", true); err == nil || !strings.Contains(err.Error(), "unknown target in AMBI_CHECK_TARGETS") {
		t.Fatalf("unknown target err = %v", err)
	}
	for _, tc := range []struct {
		raw    string
		ncpu   int
		want   int
		wantOK bool
	}{
		{"", 2, 1, true},
		{"", 4, 2, true},
		{"", 8, 3, true},
		{"", 18, 4, true},
		{"3", 18, 3, true},
		{"0", 18, 0, false},
		{"-1", 18, 0, false},
		{"02", 18, 0, false},
		{"abc", 18, 0, false},
	} {
		j, err := resolveMatrixJobs(tc.raw, tc.ncpu)
		if (err == nil) != tc.wantOK || j != tc.want {
			t.Errorf("resolveMatrixJobs(%q, %d) = (%d, %v), want (%d, ok=%v)", tc.raw, tc.ncpu, j, err, tc.want, tc.wantOK)
		}
	}
}

func TestMatrixCorePoolTailExpansionAndWarmOrdering(t *testing.T) {
	plan := &matrixPlan{
		repoDir: t.TempDir(),
		targets: []targetPlan{
			{
				target:    "linux/amd64",
				goos:      "linux",
				goarch:    "amd64",
				runVet:    true,
				baseTests: [][]string{{"example.com/a"}},
				tagJobs:   []tagJobPlan{{tags: "ambi_metrics", mainBuildPkgs: []string{"example.com/cmd"}}},
			},
			{
				target:  "ios/arm64",
				goos:    "ios",
				goarch:  "arm64",
				isIOS:   true,
				iosPkgs: []string{"example.com/a"},
			},
		},
	}
	var (
		mu       sync.Mutex
		warmDone atomic.Bool
		vetSaw   atomic.Bool
		tailMax  atomic.Int32
		order    []string
	)
	rc := executeMatrixPlanWithRunner(context.Background(), plan, nil, 8, 2, io.Discard,
		func(_ context.Context, _ string, _ []string, tp targetPlan, item matrixWorkItem, p int) ([]byte, int) {
			mu.Lock()
			order = append(order, tp.target+":"+strings.Join(formatMatrixArgs(item, p), " "))
			mu.Unlock()
			switch item.kind {
			case workWarmBuild:
				time.Sleep(20 * time.Millisecond)
				warmDone.Store(true)
			case workVet:
				vetSaw.Store(warmDone.Load())
			case workTagMainBuild:
				// Tail item when alone should be eligible for full host core count.
				tailMax.Store(int32(p))
			}
			return nil, 0
		})
	if rc != 0 {
		t.Fatalf("executeMatrixPlan rc=%d, want 0", rc)
	}
	if !vetSaw.Load() {
		t.Fatalf("vet ran before warm build finished; order=%v", order)
	}
	if tailMax.Load() <= 0 || tailMax.Load() > 8 {
		t.Fatalf("unexpected tail grant %d", tailMax.Load())
	}

	// Single-item tail expansion must grant all 8 cores.
	pool := newMatrixCorePool(8, 4)
	g, err := pool.acquire(context.Background(), func() int { return 1 })
	if err != nil || g != 8 {
		t.Fatalf("single tail acquire = (%d, %v), want (8, nil)", g, err)
	}

	// Canceled context must wake a blocked acquire via wakeAll.
	cancelCtx, cancel := context.WithCancel(context.Background())
	acqErrCh := make(chan error, 1)
	go func() {
		_, aErr := pool.acquire(cancelCtx, func() int { return 1 })
		acqErrCh <- aErr
	}()
	time.Sleep(15 * time.Millisecond)
	cancel()
	pool.wakeAll()
	select {
	case aErr := <-acqErrCh:
		if !errors.Is(aErr, context.Canceled) {
			t.Fatalf("canceled acquire err = %v, want context.Canceled", aErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked acquire was not woken by wakeAll")
	}
	pool.release(g)

	// Failure propagation inside executeMatrixPlanWithRunner prints target header.
	var errBuf bytes.Buffer
	rc = executeMatrixPlanWithRunner(context.Background(), plan, nil, 4, 1, &errBuf,
		func(_ context.Context, _ string, _ []string, tp targetPlan, item matrixWorkItem, _ int) ([]byte, int) {
			if tp.target == "linux/amd64" && item.kind == workWarmBuild {
				return []byte("boom compile error\n"), 2
			}
			return nil, 0
		})
	if rc != 1 || !strings.Contains(errBuf.String(), "=== check failed: linux/amd64 (exit 2) ===") || !strings.Contains(errBuf.String(), "boom compile error") {
		t.Fatalf("failure propagation rc=%d stderr=%q", rc, errBuf.String())
	}
}

func TestCheckMatrixSubcommandDryrunAndIndependentMain(t *testing.T) {
	repo := t.TempDir()
	writeTestFile(t, repo, "go.mod", "module example.com/dry\n\ngo 1.27\n")
	writeTestFile(t, repo, "pkg/p.go", "package pkg\n")
	writeTestFile(t, repo, "pkg/p_test.go", "package pkg\nimport \"testing\"\nfunc TestP(t *testing.T) {}\n")
	writeTestFile(t, repo, "cmd/m/main.go", "//go:build ambi_metrics\n\npackage main\nfunc main() {}\n")

	var stdout, stderr bytes.Buffer
	rc := runCheckMatrixCommand(nil, []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"AMBI_CHECK_DRYRUN=1",
		"AMBI_CHECK_TARGETS=linux/amd64,ios/arm64",
		"AMBI_CHECK_JOBS=1",
	}, repo, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("dryrun rc=%d stderr=%s", rc, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "=== dryrun: linux/amd64 ===") ||
		!strings.Contains(out, "=== dryrun: ios/arm64 ===") ||
		!strings.Contains(out, "build -tags ambi_metrics") ||
		!strings.Contains(out, "-o <tmp>/main example.com/dry/cmd/m") {
		t.Fatalf("unexpected dryrun output:\n%s", out)
	}

	// Real execution of independent tagged main package must not leave a binary in repo.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		stdout.Reset()
		stderr.Reset()
		hostTarget := runtime.GOOS + "/" + runtime.GOARCH
		rc = runCheckMatrixCommand(nil, []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
			"GOCACHE=" + t.TempDir(),
			"AMBI_CHECK_TARGETS=" + hostTarget,
			"AMBI_CHECK_JOBS=1",
		}, repo, &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("real main build rc=%d stderr=%s", rc, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(repo, "m")); !os.IsNotExist(err) {
			t.Fatalf("tagged main build polluted repo root with binary m: %v", err)
		}
	}
}
