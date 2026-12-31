package main

import (
	"os"
	"slices"
	"testing"
)

func TestTargetTagsForIncludesWindowsD3D11Native(t *testing.T) {
	t.Parallel()
	cases := []struct {
		goos, goarch string
		wantMetal    bool
		wantD3D11    bool
	}{
		{"darwin", "arm64", true, false},
		{"windows", "amd64", false, true},
		{"windows", "arm64", false, true},
		{"linux", "amd64", false, false},
		{"linux", "arm64", false, false},
		{"js", "wasm", false, false},
	}
	for _, tc := range cases {
		tags := targetTagsFor(tc.goos, tc.goarch)
		for _, mt := range darwinArm64ExtraTags {
			if got := slices.Contains(tags, mt); got != tc.wantMetal {
				t.Errorf("%s/%s contains %q = %v, want %v (tags=%v)", tc.goos, tc.goarch, mt, got, tc.wantMetal, tags)
			}
		}
		for _, dt := range windowsD3D11ExtraTags {
			if got := slices.Contains(tags, dt); got != tc.wantD3D11 {
				t.Errorf("%s/%s contains %q = %v, want %v (tags=%v)", tc.goos, tc.goarch, dt, got, tc.wantD3D11, tags)
			}
		}
	}
}

func TestBuildMatrixPlanWindowsD3D11NativeTagJob(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeTestFile(t, repo, "go.mod", "module example.com/d3dmat\n\ngo 1.27\n")
	writeTestFile(t, repo, "core/gpu_wgpu.go", "//go:build !(windows && (amd64 || arm64) && ambi_d3d11_native)\n\npackage core\nfunc Backend() string { return \"wgpu\" }\n")
	writeTestFile(t, repo, "core/gpu_d3d11.go", "//go:build windows && (amd64 || arm64) && ambi_d3d11_native\n\npackage core\nfunc Backend() string { return \"d3d11\" }\n")
	writeTestFile(t, repo, "core/gpu_test.go", "package core\nimport \"testing\"\nfunc TestBackend(t *testing.T) {}\n")
	writeTestFile(t, repo, "core/metrics_d3d11_test.go", "//go:build windows && (amd64 || arm64) && ambi_metrics && ambi_d3d11_native\n\npackage core\nimport \"testing\"\nfunc TestMetrics(t *testing.T) {}\n")

	plan, err := buildMatrixPlan(t.Context(), repo, []string{"windows/amd64", "windows/arm64", "linux/amd64"}, "darwin/arm64/0", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	for _, idx := range []int{0, 1} {
		tp := plan.targets[idx]
		var sawD3D11, sawMetricsD3D11 bool
		for _, job := range tp.tagJobs {
			switch job.tags {
			case "ambi_d3d11_native":
				sawD3D11 = slices.ContainsFunc(job.testBatches, func(b []string) bool {
					return slices.Contains(b, "example.com/d3dmat/core")
				})
			case "ambi_metrics,ambi_d3d11_native":
				sawMetricsD3D11 = slices.ContainsFunc(job.testBatches, func(b []string) bool {
					return slices.Contains(b, "example.com/d3dmat/core")
				})
			}
		}
		if !sawD3D11 || !sawMetricsD3D11 {
			t.Fatalf("%s missing expected d3d11 tag jobs: sawD3D11=%v sawMetricsD3D11=%v jobs=%+v", tp.target, sawD3D11, sawMetricsD3D11, tp.tagJobs)
		}
	}
	linuxTP := plan.targets[2]
	for _, job := range linuxTP.tagJobs {
		if slices.Contains(windowsD3D11ExtraTags, job.tags) {
			t.Fatalf("linux/amd64 unexpectedly scheduled %q", job.tags)
		}
	}
}
