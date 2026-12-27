package main

import (
	"errors"
	"fmt"
	"go/build/constraint"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverMetricsTests(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Positive //go:build ambi_metrics (with non-test helpers/methods/functions).
	writeFile("a_metrics_test.go", `//go:build ambi_metrics

package demo

import "testing"

func TestZeta(t *testing.T) {}
func TestAlpha(t *testing.T) {}
func helperNotATest(t *testing.T) {}
func TestlowercaseNotATest(t *testing.T) {}
func TestMain(m *testing.M) {}
func BenchmarkIgnored(b *testing.B) {}
func TestBadReturn(t *testing.T) int { return 0 }
type s struct{}
func (s) TestMethodIgnored(t *testing.T) {}
`)

	// Positive compound //go:build constraint (like ui/profile_render_test.go) + duplicate TestAlpha across files.
	writeFile("b_compound_test.go", `//go:build ambi_metrics && ((darwin && !ios && arm64) || linux)

package demo

import myt "testing"

func TestBeta(t *myt.T) {}
func TestAlpha(t *myt.T) {}
`)

	// Legacy // +build positive constraint.
	writeFile("c_plusbuild_test.go", `// +build ambi_metrics

package demo

import "testing"

func TestGamma(*testing.T) {}
`)

	// Negative !ambi_metrics must be excluded.
	writeFile("off_test.go", `//go:build !ambi_metrics

package demo

import "testing"

func TestOffExcluded(t *testing.T) {}
`)

	// Parenthesized negation !(ambi_metrics && linux) must be excluded.
	writeFile("neg_group_test.go", `//go:build !(ambi_metrics && linux)

package demo

import "testing"

func TestNegGroupExcluded(t *testing.T) {}
`)

	// Contradictory tag (ambi_metrics && !ambi_metrics) must be excluded.
	writeFile("contradiction_test.go", `//go:build ambi_metrics && !ambi_metrics

package demo

import "testing"

func TestContradictionExcluded(t *testing.T) {}
`)

	// Block comment / post-package pseudo-tag must be excluded.
	writeFile("block_comment_test.go", `/*
//go:build ambi_metrics
*/
package demo

//go:build ambi_metrics

import "testing"

func TestBlockCommentExcluded(t *testing.T) {}
`)

	// Disjunctive ambi_metrics || linux is not exclusively gated on ambi_metrics and must be excluded.
	writeFile("or_excluded_test.go", `//go:build ambi_metrics || linux

package demo

import "testing"

func TestOrExcluded(t *testing.T) {}
`)

	// Unconstrained test file must be excluded.
	writeFile("plain_test.go", `package demo

import "testing"

func TestPlainExcluded(t *testing.T) {}
`)

	// Different unrelated build tag must be excluded.
	writeFile("darwin_test.go", `//go:build darwin

package demo

import "testing"

func TestDarwinExcluded(t *testing.T) {}
`)

	// Non-test Go file with ambi_metrics must be ignored.
	writeFile("impl_on.go", `//go:build ambi_metrics

package demo

import "testing"

func TestNotATestFile(t *testing.T) {}
`)

	// Platform-gated files (by build constraint and by filename suffix).
	writeFile("only_linux_test.go", `//go:build ambi_metrics && linux

package demo

import "testing"

func TestLinuxOnly(t *testing.T) {}
`)
	writeFile("suffix_windows_test.go", `//go:build ambi_metrics

package demo

import "testing"

func TestWindowsSuffixOnly(t *testing.T) {}
`)

	gotDarwin, err := DiscoverMetricsTestsForPlatform(dir, "darwin", "arm64")
	if err != nil {
		t.Fatalf("DiscoverMetricsTestsForPlatform(darwin): %v", err)
	}
	wantDarwin := []string{"TestAlpha", "TestBeta", "TestGamma", "TestZeta"}
	if !slices.Equal(gotDarwin, wantDarwin) {
		t.Fatalf("darwin DiscoverMetricsTests = %v, want %v", gotDarwin, wantDarwin)
	}

	gotLinux, err := DiscoverMetricsTestsForPlatform(dir, "linux", "amd64")
	if err != nil {
		t.Fatalf("DiscoverMetricsTestsForPlatform(linux): %v", err)
	}
	wantLinux := []string{"TestAlpha", "TestBeta", "TestGamma", "TestLinuxOnly", "TestZeta"}
	if !slices.Equal(gotLinux, wantLinux) {
		t.Fatalf("linux DiscoverMetricsTests = %v, want %v", gotLinux, wantLinux)
	}

	gotWindows, err := DiscoverMetricsTestsForPlatform(dir, "windows", "amd64")
	if err != nil {
		t.Fatalf("DiscoverMetricsTestsForPlatform(windows): %v", err)
	}
	wantWindows := []string{"TestAlpha", "TestGamma", "TestWindowsSuffixOnly", "TestZeta"}
	if !slices.Equal(gotWindows, wantWindows) {
		t.Fatalf("windows DiscoverMetricsTests = %v, want %v", gotWindows, wantWindows)
	}

	gotRegex := FormatTestRunRegex(gotDarwin)
	wantRegex := `^(TestAlpha|TestBeta|TestGamma|TestZeta)$`
	if gotRegex != wantRegex {
		t.Fatalf("FormatTestRunRegex = %q, want %q", gotRegex, wantRegex)
	}
}

func TestRequiresPositiveTagThreshold14And15(t *testing.T) {
	t.Parallel()
	// Exercise both the truth-table fast path (others == 14) and the
	// three-valued evalTriConstraint slow path (others == 15) across &&, ||, !,
	// and contradictory expressions.
	for _, n := range []int{14, 15} {
		tags := make([]string, n)
		for i := range n {
			tags[i] = fmt.Sprintf("tag%02d", i+1)
		}
		joinedAnd := strings.Join(tags, " && ")
		cases := []struct {
			name string
			line string
			want bool
		}{
			{
				name: "and_positive",
				line: "//go:build ambi_metrics && " + joinedAnd,
				want: true,
			},
			{
				name: "and_mixed_or_not",
				line: "//go:build ambi_metrics && (!" + tags[0] + " || " + tags[1] + ") && " + strings.Join(tags[2:], " && "),
				want: true,
			},
			{
				name: "or_bypass",
				line: "//go:build ambi_metrics || (" + joinedAnd + ")",
				want: false,
			},
			{
				name: "negated_group",
				line: "//go:build !(ambi_metrics && " + joinedAnd + ")",
				want: false,
			},
			{
				name: "negated_tag",
				line: "//go:build !ambi_metrics && " + joinedAnd,
				want: false,
			},
			{
				name: "contradiction_and",
				line: "//go:build ambi_metrics && !ambi_metrics && " + joinedAnd,
				want: false,
			},
			{
				name: "contradiction_or_other",
				line: "//go:build (ambi_metrics && !ambi_metrics) || (" + joinedAnd + ")",
				want: false,
			},
		}
		for _, tc := range cases {
			t.Run(fmt.Sprintf("n=%d/%s", n, tc.name), func(t *testing.T) {
				expr, err := constraint.Parse(tc.line)
				if err != nil {
					t.Fatalf("parse %q: %v", tc.line, err)
				}
				if got := requiresPositiveTag(expr, metricsBuildTag); got != tc.want {
					t.Fatalf("requiresPositiveTag(%q) = %v, want %v", tc.line, got, tc.want)
				}
			})
		}
	}
}

func TestDiscoverMetricsTestsEmptyDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	got, err := DiscoverMetricsTests(dir)
	if err != nil {
		t.Fatalf("DiscoverMetricsTests(empty): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 tests in empty dir, got %v", got)
	}
	if rx := FormatTestRunRegex(got); rx != "" {
		t.Fatalf("FormatTestRunRegex(nil) = %q, want empty", rx)
	}
}

func TestDiscoverMetricsTestsRepoPackages(t *testing.T) {
	t.Parallel()
	// Verify discovery finds actual ambi_metrics tests in the real repo packages
	// without executing `go test` during discovery.
	repoRoot := filepath.Join("..", "..", "..")
	uiDir := filepath.Join(repoRoot, "ui")
	if _, err := os.Stat(uiDir); errors.Is(err, os.ErrNotExist) {
		t.Logf("skipping ./ui metrics discovery while ui/ is removed during next transition")
	} else {
		uiTests, err := DiscoverMetricsTests(uiDir)
		if err != nil {
			t.Fatalf("DiscoverMetricsTests(./ui): %v", err)
		}
		if len(uiTests) == 0 {
			t.Fatal("expected non-empty ambi_metrics tests in ./ui")
		}
		if !slices.Contains(uiTests, "TestProfileSession") || !slices.Contains(uiTests, "TestProfileSeparatesAcquire") {
			t.Errorf("missing expected ui metrics tests in %v", uiTests)
		}
		if slices.Contains(uiTests, "TestProfileNeedsMetricsBuild") {
			t.Errorf("unexpected !ambi_metrics test in ui metrics list")
		}
		if slices.Contains(uiTests, "TestStyleSizesAndBands") {
			t.Errorf("unexpected unconstrained test in ui metrics list")
		}
	}

	gpuTests, err := DiscoverMetricsTests(filepath.Join(repoRoot, "internal", "gpu"))
	if err != nil {
		t.Fatalf("DiscoverMetricsTests(./internal/gpu): %v", err)
	}
	wantGPU := []string{"TestSurfaceRenderTiming"}
	if !slices.Equal(gpuTests, wantGPU) {
		t.Fatalf("gpu metrics tests = %v, want %v", gpuTests, wantGPU)
	}
}
