package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/build"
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
	CgoFiles     []string
	TestGoFiles  []string
	XTestGoFiles []string
	SFiles       []string
	CFiles       []string
	CXXFiles     []string
	MFiles       []string
}

func runGoListOracle(t *testing.T, repoDir, goos, goarch, rawTags string) map[string]pkgSnapshot {
	t.Helper()
	args := []string{"list", "-json=ImportPath,Name,GoFiles,CgoFiles,TestGoFiles,XTestGoFiles,SFiles,CFiles,CXXFiles,MFiles"}
	if rawTags != "" {
		args = append(args, "-tags", rawTags)
	}
	args = append(args, "./...")
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = repoDir
	cmd.Env = append(stripEnvKeys(os.Environ(), "GOFLAGS"), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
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
		if len(p.GoFiles) == 0 && len(p.CgoFiles) == 0 && len(p.TestGoFiles) == 0 && len(p.XTestGoFiles) == 0 {
			continue
		}
		native := make([]string, 0, len(p.CFiles)+len(p.CXXFiles)+len(p.MFiles))
		native = append(native, p.CFiles...)
		native = append(native, p.CXXFiles...)
		native = append(native, p.MFiles...)
		slices.Sort(p.GoFiles)
		slices.Sort(p.CgoFiles)
		slices.Sort(p.TestGoFiles)
		slices.Sort(p.XTestGoFiles)
		slices.Sort(p.SFiles)
		slices.Sort(native)
		res[p.ImportPath] = pkgSnapshot{
			importPath:   p.ImportPath,
			name:         p.Name,
			goFiles:      p.GoFiles,
			cgoFiles:     p.CgoFiles,
			testGoFiles:  p.TestGoFiles,
			xTestGoFiles: p.XTestGoFiles,
			sFiles:       p.SFiles,
			nativeFiles:  native,
		}
	}
	return res
}

// TestMatrixPlanMatchesRealGoListOracle verifies every target and every tag
// in the current repository against real `go list` package by package, file by file.
func TestMatrixPlanMatchesRealGoListOracle(t *testing.T) {
	t.Parallel()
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
		// Verify resolveTargetToolTags matches real `go list` on ./core exactly.
		ttCmd := exec.CommandContext(t.Context(), "go", "list", "-f", `{{join context.ToolTags ","}}`, "./core")
		ttCmd.Dir = repoRoot
		ttCmd.Env = append(stripEnvKeys(os.Environ(), "GOFLAGS"), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		ttOut, err := ttCmd.Output()
		if err != nil {
			t.Fatalf("go list ToolTags (%s): %v", target, err)
		}
		wantTT := splitBuildTags(strings.TrimSpace(string(ttOut)))
		gotTT, err := resolveTargetToolTags(t.Context(), repoRoot, goos, goarch, os.Environ())
		if err != nil {
			t.Fatalf("resolveTargetToolTags(%s): %v", target, err)
		}
		slices.Sort(wantTT)
		slices.Sort(gotTT)
		if !slices.Equal(gotTT, wantTT) {
			t.Fatalf("%s ToolTags mismatch:\ngot : %v\nwant: %v", target, gotTT, wantTT)
		}
		if goos == "ios" {
			// ios/arm64 library packages match go list -e filtering (non-main, len(GoFiles) > 0).
			baseView, _, err := vfs.evaluateView(goos, goarch, gotTT, "")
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
			cmd.Env = append(stripEnvKeys(os.Environ(), "GOFLAGS"), "GOOS=ios", "GOARCH=arm64", "CGO_ENABLED=0")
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
			gotView, _, err := vfs.evaluateView(goos, goarch, gotTT, rawTags)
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
					!slices.Equal(got.cgoFiles, want.cgoFiles) ||
					!slices.Equal(got.testGoFiles, want.testGoFiles) ||
					!slices.Equal(got.xTestGoFiles, want.xTestGoFiles) ||
					!slices.Equal(got.sFiles, want.sFiles) ||
					!slices.Equal(got.nativeFiles, want.nativeFiles) {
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
	t.Parallel()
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
	// Duplicate basename packages (including case collision and /v2 suffix) for batch splitting.
	writeTestFile(t, repo, "a/Util/u.go", "package util\n")
	writeTestFile(t, repo, "a/Util/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	writeTestFile(t, repo, "b/util/u.go", "package util\n")
	writeTestFile(t, repo, "b/util/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	writeTestFile(t, repo, "c/util/v2/u.go", "package util\n")
	writeTestFile(t, repo, "c/util/v2/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	writeTestFile(t, repo, "d/util/v10/u.go", "package util\n")
	writeTestFile(t, repo, "d/util/v10/u_test.go", "package util\nimport \"testing\"\nfunc TestU(t *testing.T) {}\n")
	// Multi-hop prod reverse dep through a test-only-changed intermediate package:
	// hopA (prod diff) <- hopB (test-only diff) <- hopC (no tag diff).
	writeTestFile(t, repo, "hopA/a.go", "//go:build !ambi_metrics\n\npackage hopA\nfunc A() int { return 0 }\n")
	writeTestFile(t, repo, "hopA/a_on.go", "//go:build ambi_metrics\n\npackage hopA\nfunc A() int { return 1 }\n")
	writeTestFile(t, repo, "hopB/b.go", "package hopB\nimport \"example.com/mat/hopA\"\nfunc B() int { return hopA.A() }\n")
	writeTestFile(t, repo, "hopB/b_test.go", "//go:build ambi_metrics\n\npackage hopB\nimport \"testing\"\nfunc TestB(t *testing.T) {}\n")
	writeTestFile(t, repo, "hopC/c.go", "package hopC\nimport \"example.com/mat/hopB\"\nfunc C() int { return hopB.B() }\n")
	// Directory symlink pointing to a conflicting package directory must NOT be followed.
	conflictDir := t.TempDir()
	writeTestFile(t, conflictDir, "x.go", "package one\n")
	writeTestFile(t, conflictDir, "y.go", "package two\n")
	if err := os.Symlink(conflictDir, filepath.Join(repo, "symdir")); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("skipping directory symlink fixture on windows: %v", err)
		} else {
			t.Fatal(err)
		}
	}
	// Metal native tag without gpufault intersection -> composite tag matches ambi_metal_native.
	writeTestFile(t, repo, "gfx/gfx_metal.go", "//go:build darwin && arm64 && ambi_metal_native\n\npackage gfx\nfunc Metal() {}\n")
	// Nested module must be skipped completely (even with multiple packages inside).
	writeTestFile(t, repo, "nested/go.mod", "module example.com/nested\n\ngo 1.27\n")
	writeTestFile(t, repo, "nested/a.go", "package one\n")
	writeTestFile(t, repo, "nested/b.go", "package two\n")

	// Verify darwin/arm64 plan.
	plan, err := buildMatrixPlan(t.Context(), repo, []string{"darwin/arm64", "windows/amd64"}, "darwin/arm64/0", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	darwinTP := plan.targets[0]
	if darwinTP.runVet {
		t.Fatal("host target darwin/arm64/0 must skip go vet")
	}
	if len(darwinTP.baseTests) != 4 {
		t.Fatalf("case-folded, /v2, and /v10 duplicate basename util must split into 4 batches, got %v", darwinTP.baseTests)
	}
	// Check ambi_metrics job picked up base (test), lib (build), mid (revDep build), cmd/app (revDep main build),
	// and multi-hop hopA -> hopB(test-only diff) -> hopC(revDep build).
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
		!slices.Contains(metricsJob.buildPkgs, "example.com/mat/hopC") ||
		!slices.Equal(metricsJob.mainBuildPkgs, []string{"example.com/mat/cmd/app"}) ||
		metricsJob.revDepCount < 3 {
		t.Fatalf("unexpected ambi_metrics job (multi-hop reverse deps / main build): %+v", *metricsJob)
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
	darwinTT, err := resolveTargetToolTags(t.Context(), repo, "darwin", "arm64", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	darwinBase, _, err := vfs.evaluateView("darwin", "arm64", darwinTT, "")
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
	winTT, err := resolveTargetToolTags(t.Context(), repo, "windows", "amd64", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	winBase, _, err := vfs.evaluateView("windows", "amd64", winTT, "")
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
	if _, err := buildMatrixPlan(t.Context(), badRepo, []string{"linux/amd64"}, "darwin/arm64/0", os.Environ()); err == nil || !strings.Contains(err.Error(), "found packages") {
		t.Fatalf("expected MultiplePackageError fail-closed, got: %v", err)
	}

	// 3. Invalid build constraint / syntax error must fail closed.
	synRepo := t.TempDir()
	writeTestFile(t, synRepo, "go.mod", "module example.com/syn\n\ngo 1.27\n")
	writeTestFile(t, synRepo, "p/bad.go", "//go:build (\n\npackage p\n")
	if _, err := buildMatrixPlan(t.Context(), synRepo, []string{"linux/amd64"}, "darwin/arm64/0", os.Environ()); err == nil {
		t.Fatal("expected invalid //go:build syntax error to fail closed")
	}
}

func TestMatrixTargetsAndJobsValidation(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	g, err := pool.acquire(context.Background(), func() int { return 0 })
	if err != nil || g != 8 {
		t.Fatalf("single tail acquire = (%d, %v), want (8, nil)", g, err)
	}
	pool.release(g)

	// Two ready tasks (1 popped + 1 queued) must split 8 cores 4/4, not 8/wait.
	pairPool := newMatrixCorePool(8, 4)
	g1, err := pairPool.acquire(context.Background(), func() int { return 1 })
	if err != nil || g1 != 4 {
		t.Fatalf("first of two ready tasks acquire = (%d, %v), want (4, nil)", g1, err)
	}
	g2, err := pairPool.acquire(context.Background(), func() int { return 0 })
	if err != nil || g2 != 4 {
		t.Fatalf("second of two ready tasks acquire = (%d, %v), want (4, nil)", g2, err)
	}
	pairPool.release(g1)
	pairPool.release(g2)

	// Ceiling division avoids leaving remainder cores idle (10 / 4 -> 3).
	ceilPool := newMatrixCorePool(10, 4)
	gc, err := ceilPool.acquire(context.Background(), func() int { return 3 })
	if err != nil || gc != 3 {
		t.Fatalf("ceil acquire(10, 4 slots) = (%d, %v), want (3, nil)", gc, err)
	}
	ceilPool.release(gc)

	// maxJobs caps concurrency even when free cores remain.
	capPool := newMatrixCorePool(16, 2)
	c1, err := capPool.acquire(context.Background(), func() int { return 2 })
	if err != nil {
		t.Fatal(err)
	}
	c2, err := capPool.acquire(context.Background(), func() int { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	blockedDone := make(chan struct{})
	go func() {
		defer close(blockedDone)
		c3, aErr := capPool.acquire(context.Background(), func() int { return 0 })
		if aErr != nil {
			t.Errorf("third acquire after release failed: %v", aErr)
			return
		}
		capPool.release(c3)
	}()
	select {
	case <-blockedDone:
		t.Fatal("acquire exceeded maxJobs=2 despite free cores")
	case <-time.After(30 * time.Millisecond):
	}
	capPool.release(c1)
	select {
	case <-blockedDone:
	case <-time.After(2 * time.Second):
		t.Fatal("acquire stayed blocked after release")
	}
	capPool.release(c2)

	// Canceled context must wake a blocked acquire via wakeAll and executeMatrixPlan must not return 0.
	pool = newMatrixCorePool(8, 4)
	g, err = pool.acquire(context.Background(), func() int { return 0 })
	if err != nil || g != 8 {
		t.Fatalf("acquire before cancel = (%d, %v), want (8, nil)", g, err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	acqErrCh := make(chan error, 1)
	go func() {
		_, aErr := pool.acquire(cancelCtx, func() int { return 0 })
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

	var cancelBuf bytes.Buffer
	preCanceled, preCancel := context.WithCancel(context.Background())
	preCancel()
	if rc := executeMatrixPlanWithRunner(preCanceled, plan, nil, 4, 2, &cancelBuf,
		func(context.Context, string, []string, targetPlan, matrixWorkItem, int) ([]byte, int) {
			return nil, 0
		}); rc == 0 || !strings.Contains(cancelBuf.String(), "matrix canceled") {
		t.Fatalf("canceled executeMatrixPlan rc=%d stderr=%q, want non-zero with canceled message", rc, cancelBuf.String())
	}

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
	t.Parallel()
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
	// Strip GOFLAGS must prevent inherited bad flags from breaking subprocesses.
	stripped := stripEnvKeys([]string{"PATH=/bin", "GOFLAGS=-tags=bad", "GOOS=plan9"}, "GOFLAGS", "GOOS")
	if !slices.Equal(stripped, []string{"PATH=/bin"}) {
		t.Fatalf("stripEnvKeys = %v, want [PATH=/bin]", stripped)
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

func TestMetricsAffectedDirsAndEdgeCases(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeTestFile(t, repo, "go.mod", "module example.com/ma\n\ngo 1.27\n")
	writeTestFile(t, repo, "plain/p.go", "package plain\nfunc P() {}\n")
	writeTestFile(t, repo, "bom/b.go", "\xef\xbb\xbf//go:build ambi_metrics\n\npackage bom\nfunc B() {}\n")
	writeTestFile(t, repo, "blk/b.go", "/*\npackage fake\n*/\n//go:build ambi_metrics\n\npackage blk\nfunc B() {}\n")
	writeTestFile(t, repo, "plat/flag_off.go", "//go:build !ambi_metrics\n\npackage plat\nconst Enabled = false\n")
	writeTestFile(t, repo, "plat/flag_on.go", "//go:build ambi_metrics\n\npackage plat\nconst Enabled = true\n")
	writeTestFile(t, repo, "consumer/c.go", "package consumer\nimport \"example.com/ma/plat\"\nfunc C() bool { return plat.Enabled }\n")
	writeTestFile(t, repo, "tconsumer/tc_test.go", "package tconsumer\nimport (\n\t\"testing\"\n\t\"example.com/ma/plat\"\n)\nfunc TestTC(t *testing.T) { _ = plat.Enabled }\n")

	got, err := computeMetricsAffectedDirs(t.Context(), repo, runtime.GOOS, runtime.GOARCH, false, os.Environ(), []string{
		"./plain",
		"./bom",
		"./blk",
		"example.com/ma/consumer",
		"./tconsumer",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"./blk", "./bom", "./consumer", "./tconsumer"}
	if !slices.Equal(got, want) {
		t.Fatalf("computeMetricsAffectedDirs = %v, want %v", got, want)
	}

	// Wildcard ./... returns all affected packages including plat itself.
	allGot, err := computeMetricsAffectedDirs(t.Context(), repo, runtime.GOOS, runtime.GOARCH, false, os.Environ(), []string{"./..."})
	if err != nil {
		t.Fatal(err)
	}
	allWant := []string{"./blk", "./bom", "./consumer", "./plat", "./tconsumer"}
	if !slices.Equal(allGot, allWant) {
		t.Fatalf("wildcard computeMetricsAffectedDirs = %v, want %v", allGot, allWant)
	}

	// Cross-target query exercises resolveTargetToolTags (non-host goos/goarch).
	crossOS, crossArch := "linux", "amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		crossOS, crossArch = "darwin", "arm64"
	}
	crossGot, err := computeMetricsAffectedDirs(t.Context(), repo, crossOS, crossArch, false, os.Environ(), []string{"./plain", "./bom", "./blk"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(crossGot, []string{"./blk", "./bom"}) {
		t.Fatalf("cross-target (%s/%s) computeMetricsAffectedDirs = %v, want [./blk ./bom]", crossOS, crossArch, crossGot)
	}

	// MultiplePackageError fails closed.
	writeTestFile(t, repo, "bad/a.go", "package one\n")
	writeTestFile(t, repo, "bad/b.go", "package two\n")
	if _, err := computeMetricsAffectedDirs(t.Context(), repo, runtime.GOOS, runtime.GOARCH, false, os.Environ(), []string{"./bad"}); err == nil {
		t.Fatal("expected MultiplePackageError to fail closed")
	}

	// Subcommand CLI returns exit 2 without args.
	var stdout, stderr bytes.Buffer
	if rc := runMetricsAffectedCommand(nil, os.Environ(), repo, &stdout, &stderr); rc != 2 {
		t.Fatalf("empty args rc=%d, want 2", rc)
	}

	// cgoEnabled=true: baseline files keep clib and nlib in both views so
	// prodEqual and computeViewSnapshotHash must detect cgoFiles-only and
	// nativeFiles-only diffs directly (no "new package" bypass).
	cgoOnlyRepo := t.TempDir()
	writeTestFile(t, cgoOnlyRepo, "go.mod", "module example.com/cgo\n\ngo 1.27\n")
	writeTestFile(t, cgoOnlyRepo, "clib/base.go", "package clib\nfunc Base() int { return 0 }\n")
	writeTestFile(t, cgoOnlyRepo, "clib/c_on.go", "//go:build ambi_metrics\n\npackage clib\nimport \"C\"\nfunc Probe() int { return 1 }\n")
	writeTestFile(t, cgoOnlyRepo, "cuser/u.go", "package cuser\nimport \"example.com/cgo/clib\"\nfunc Use() int { return clib.Base() }\n")

	cgoVFS, err := scanRepoVFS(cgoOnlyRepo, "example.com/cgo")
	if err != nil {
		t.Fatal(err)
	}
	cgoBaseView, cgoBaseHash, err := cgoVFS.evaluateViewWithCgo(runtime.GOOS, runtime.GOARCH, true, build.Default.ToolTags, "")
	if err != nil {
		t.Fatal(err)
	}
	cgoMetricsView, cgoMetricsHash, err := cgoVFS.evaluateViewWithCgo(runtime.GOOS, runtime.GOARCH, true, build.Default.ToolTags, metricsBuildTag)
	if err != nil {
		t.Fatal(err)
	}
	cb := cgoBaseView["example.com/cgo/clib"]
	cm := cgoMetricsView["example.com/cgo/clib"]
	if cb.name == "" || cm.name == "" || !slices.Equal(cb.goFiles, cm.goFiles) || !slices.Equal(cb.sFiles, cm.sFiles) || !slices.Equal(cb.nativeFiles, cm.nativeFiles) || cb.prodEqual(cm) {
		t.Fatalf("expected cgoFiles-only prodEqual diff: base=%+v metrics=%+v", cb, cm)
	}
	if cgoBaseHash == cgoMetricsHash {
		t.Fatalf("expected cgoFiles-only diff to change snapshot hash, both=%s", cgoBaseHash)
	}
	cgoGot, err := computeMetricsAffectedDirs(t.Context(), cgoOnlyRepo, runtime.GOOS, runtime.GOARCH, true, os.Environ(), []string{"./clib", "./cuser"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cgoGot, []string{"./clib", "./cuser"}) {
		t.Fatalf("cgoEnabled=true computeMetricsAffectedDirs = %v, want [./clib ./cuser]", cgoGot)
	}
	cgoOff, err := computeMetricsAffectedDirs(t.Context(), cgoOnlyRepo, runtime.GOOS, runtime.GOARCH, false, os.Environ(), []string{"./clib", "./cuser"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cgoOff) != 0 {
		t.Fatalf("cgoEnabled=false should exclude import \"C\" file, got %v", cgoOff)
	}

	nativeOnlyRepo := t.TempDir()
	writeTestFile(t, nativeOnlyRepo, "go.mod", "module example.com/nat\n\ngo 1.27\n")
	writeTestFile(t, nativeOnlyRepo, "nlib/base.go", "package nlib\nfunc Base() int { return 0 }\n")
	writeTestFile(t, nativeOnlyRepo, "nlib/helper.c", "//go:build ambi_metrics\n\nint helper(void) { return 1; }\n")
	writeTestFile(t, nativeOnlyRepo, "nuser/u.go", "package nuser\nimport \"example.com/nat/nlib\"\nfunc Use() int { return nlib.Base() }\n")

	natVFS, err := scanRepoVFS(nativeOnlyRepo, "example.com/nat")
	if err != nil {
		t.Fatal(err)
	}
	natBaseView, natBaseHash, err := natVFS.evaluateViewWithCgo(runtime.GOOS, runtime.GOARCH, true, build.Default.ToolTags, "")
	if err != nil {
		t.Fatal(err)
	}
	natMetricsView, natMetricsHash, err := natVFS.evaluateViewWithCgo(runtime.GOOS, runtime.GOARCH, true, build.Default.ToolTags, metricsBuildTag)
	if err != nil {
		t.Fatal(err)
	}
	nb := natBaseView["example.com/nat/nlib"]
	nm := natMetricsView["example.com/nat/nlib"]
	if nb.name == "" || nm.name == "" || !slices.Equal(nb.goFiles, nm.goFiles) || !slices.Equal(nb.cgoFiles, nm.cgoFiles) || !slices.Equal(nb.sFiles, nm.sFiles) || nb.prodEqual(nm) {
		t.Fatalf("expected nativeFiles-only prodEqual diff: base=%+v metrics=%+v", nb, nm)
	}
	if natBaseHash == natMetricsHash {
		t.Fatalf("expected nativeFiles-only diff to change snapshot hash, both=%s", natBaseHash)
	}
	natGot, err := computeMetricsAffectedDirs(t.Context(), nativeOnlyRepo, runtime.GOOS, runtime.GOARCH, true, os.Environ(), []string{"./nlib", "./nuser"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(natGot, []string{"./nlib", "./nuser"}) {
		t.Fatalf("nativeFiles-only computeMetricsAffectedDirs = %v, want [./nlib ./nuser]", natGot)
	}
}

func TestResolveTargetToolTagsOverrides(t *testing.T) {
	t.Parallel()
	repoDir := t.TempDir()
	baseEnv := stripEnvKeys(os.Environ(), "GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFLAGS")
	cases := []struct {
		name      string
		goos      string
		goarch    string
		goamd64   string
		goarm64   string
		goexp     string
		wantHas   []string
		wantAvoid []string
	}{
		{
			name:      "amd64_v3_cumulative",
			goos:      "linux",
			goarch:    "amd64",
			goamd64:   "v3",
			wantHas:   []string{"amd64.v1", "amd64.v2", "amd64.v3", "goexperiment.dwarf5"},
			wantAvoid: []string{"amd64.v4", "arm64.v8.0"},
		},
		{
			name:      "arm64_v80_lse_strips_features",
			goos:      "linux",
			goarch:    "arm64",
			goarm64:   "v8.0,lse",
			wantHas:   []string{"arm64.v8.0", "goexperiment.dwarf5"},
			wantAvoid: []string{"arm64.v8.0,lse", "arm64.v8.1"},
		},
		{
			name:      "arm64_v82_cumulative",
			goos:      "linux",
			goarch:    "arm64",
			goarm64:   "v8.2",
			wantHas:   []string{"arm64.v8.0", "arm64.v8.1", "arm64.v8.2"},
			wantAvoid: []string{"arm64.v8.3"},
		},
		{
			name:      "arm64_v90_expands_v8_and_v9",
			goos:      "linux",
			goarch:    "arm64",
			goarm64:   "v9.0",
			wantHas:   []string{"arm64.v9.0", "arm64.v8.0", "arm64.v8.5"},
			wantAvoid: []string{"arm64.v9.1", "arm64.v8.6"},
		},
		{
			name:      "arm64_v95_caps_v8_at_v89",
			goos:      "linux",
			goarch:    "arm64",
			goarm64:   "v9.5",
			wantHas:   []string{"arm64.v9.5", "arm64.v8.9"},
			wantAvoid: []string{"arm64.v8.10"},
		},
		{
			name:      "goexperiment_nodwarf5",
			goos:      "linux",
			goarch:    "amd64",
			goexp:     "nodwarf5",
			wantHas:   []string{"amd64.v1"},
			wantAvoid: []string{"goexperiment.dwarf5"},
		},
		{
			name:      "goexperiment_none",
			goos:      "linux",
			goarch:    "amd64",
			goexp:     "none",
			wantHas:   []string{"amd64.v1", "goexperiment.regabiwrappers", "goexperiment.regabiargs"},
			wantAvoid: []string{"goexperiment.dwarf5", "goexperiment.jsonv2"},
		},
		{
			name:      "goexperiment_none_jsonv2",
			goos:      "linux",
			goarch:    "amd64",
			goexp:     "none,jsonv2",
			wantHas:   []string{"amd64.v1", "goexperiment.jsonv2"},
			wantAvoid: []string{"goexperiment.dwarf5"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := slices.Clone(baseEnv)
			if tc.goamd64 != "" {
				env = append(env, "GOAMD64="+tc.goamd64)
			}
			if tc.goarm64 != "" {
				env = append(env, "GOARM64="+tc.goarm64)
			}
			if tc.goexp != "" {
				env = append(env, "GOEXPERIMENT="+tc.goexp)
			}
			got, err := resolveTargetToolTags(t.Context(), repoDir, tc.goos, tc.goarch, env)
			if err != nil {
				t.Fatalf("resolveTargetToolTags(%s/%s): %v", tc.goos, tc.goarch, err)
			}
			for _, w := range tc.wantHas {
				if !slices.Contains(got, w) {
					t.Errorf("got=%v missing %q", got, w)
				}
			}
			for _, a := range tc.wantAvoid {
				if slices.Contains(got, a) {
					t.Errorf("got=%v unexpectedly contains %q", got, a)
				}
			}
		})
	}
	// Confirm isMajorVersionSegment covers v2..v9 and v10+ while rejecting v0, v1, v02.
	for _, ok := range []string{"v2", "v9", "v10", "v19", "v20"} {
		if !isMajorVersionSegment(ok) {
			t.Errorf("isMajorVersionSegment(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"v", "v0", "v1", "v02", "v1a", "foo"} {
		if isMajorVersionSegment(bad) {
			t.Errorf("isMajorVersionSegment(%q) = true, want false", bad)
		}
	}
}

func TestResolveTargetToolTagsErrorsAndCancellation(t *testing.T) {
	t.Parallel()
	baseEnv := stripEnvKeys(os.Environ(), "GOEXPERIMENT", "GOFLAGS")

	t.Run("missing_repo_dir_non_exit_error", func(t *testing.T) {
		t.Parallel()
		missingDir := filepath.Join(t.TempDir(), "does-not-exist")
		_, err := resolveTargetToolTags(t.Context(), missingDir, "linux", "amd64", baseEnv)
		if err == nil {
			t.Fatal("expected error for nonexistent repoDir")
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("expected non-ExitError for missing cmd.Dir, got ExitError: %v", err)
		}
		if !strings.Contains(err.Error(), "resolve ToolTags for linux/amd64") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("invalid_goexperiment_propagates_stderr_and_cancels", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		writeTestFile(t, repo, "go.mod", "module example.com/badexp\n\ngo 1.27\n")
		writeTestFile(t, repo, "p/p.go", "package p\n")
		// Do not prefix with "no": Go 1.27 strips a leading "no" when parsing GOEXPERIMENT.
		badEnv := append(slices.Clone(baseEnv), "GOEXPERIMENT=ambi_invalid_exp")

		_, err := resolveTargetToolTags(t.Context(), repo, "linux", "amd64", badEnv)
		if err == nil || !strings.Contains(err.Error(), "ambi_invalid_exp") {
			t.Fatalf("expected ExitError stderr mentioning ambi_invalid_exp, got: %v", err)
		}
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			t.Fatalf("expected *exec.ExitError wrapped in error, got: %v", err)
		}

		if _, err := buildMatrixPlan(t.Context(), repo, []string{"linux/amd64", "windows/amd64"}, "darwin/arm64/0", badEnv); err == nil || !strings.Contains(err.Error(), "ambi_invalid_exp") {
			t.Fatalf("buildMatrixPlan err = %v, want ambi_invalid_exp failure", err)
		}

		crossOS, crossArch := "linux", "amd64"
		if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
			crossOS, crossArch = "darwin", "arm64"
		}
		if _, err := computeMetricsAffectedDirs(t.Context(), repo, crossOS, crossArch, false, badEnv, []string{"./p"}); err == nil || !strings.Contains(err.Error(), "ambi_invalid_exp") {
			t.Fatalf("computeMetricsAffectedDirs cross-target err = %v, want ambi_invalid_exp failure", err)
		}
	})

	t.Run("missing_gomod_cancels_tool_ctx", func(t *testing.T) {
		t.Parallel()
		emptyRepo := t.TempDir()
		_, err := buildMatrixPlan(t.Context(), emptyRepo, []string{"linux/amd64", "windows/amd64"}, "darwin/arm64/0", baseEnv)
		if err == nil || !strings.Contains(err.Error(), "go.mod") {
			t.Fatalf("expected missing go.mod error, got: %v", err)
		}
	})
}
