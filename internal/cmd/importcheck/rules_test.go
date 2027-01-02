package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIsStdlibExcludesCAndDots(t *testing.T) {
	cases := []struct {
		imp  string
		want bool
	}{
		{"fmt", true},
		{"net/http", true},
		{"encoding/json/v2", true},
		{"C", false},
		{"github.com/linuxsong/ambi/core", false},
		{"golang.org/x/sys/unix", false},
		{"example.com/foo", false},
	}
	for _, tc := range cases {
		if got := isStdlib(tc.imp); got != tc.want {
			t.Fatalf("isStdlib(%q) = %v, want %v", tc.imp, got, tc.want)
		}
	}
}

func TestIsAllowedInternalTestFile(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"client_internal_test.go", true},
		{"_internal_test.go", true},
		{"foo_bar_internal_test.go", true},
		{"foo_internal_darwin_test.go", true},
		{"foo_internal_linux_test.go", true},
		{"foo_internal_windows_test.go", true},
		{"foo_internal_js_test.go", true},
		{"foo_internal_arm64_test.go", true},
		{"foo_internal_amd64_test.go", true},
		{"foo_internal_wasm_test.go", true},
		{"foo_internal_darwin_arm64_test.go", true},
		{"foo_internal_linux_amd64_test.go", true},
		{"foo_internal_js_wasm_test.go", true},
		{"foo_internal_ios_arm64_test.go", true},
		{"foo_internal_android_arm64_test.go", true},
		{"foo_internal_test_internal_darwin_test.go", true},
		{"protocol_test.go", false},
		{"internal_test.go", false},
		{"foo_internal_helper_test.go", false},
		{"foo_internal_unix_test.go", false},
		{"foo_internal_arm64_darwin_test.go", false},
		{"foo_internal_darwin_arm64_extra_test.go", false},
		{"foo_internal_test.txt", false},
		{"foo_internal.go", false},
	}
	for _, tc := range cases {
		if got := isAllowedInternalTestFile(tc.name); got != tc.want {
			t.Fatalf("isAllowedInternalTestFile(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestValidateLoadedPackagesIOSPrecise(t *testing.T) {
	iosSpec := loadSpec{target: target{goos: "ios", goarch: "arm64"}, cgoEnabled: "0"}
	linuxSpec := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}

	t.Run("ios_allows_exact_main_cgo_link_error", func(t *testing.T) {
		imports, err := validateLoadedPackages(iosSpec, []pkgInfo{
			{ImportPath: modPrefix + "/cmd/ambi-agent", Name: "main", Imports: []string{"fmt", modPrefix + "/agent", "fmt"}, Error: &pkgError{Err: iosNoCgoLinkErr}},
			{ImportPath: modPrefix + "/agent", Name: "agent"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"fmt", modPrefix + "/agent"}
		if len(imports) != len(want) || imports[0] != want[0] || imports[1] != want[1] {
			t.Fatalf("iosMainImports = %v, want %v", imports, want)
		}
	})

	t.Run("ios_rejects_non_main_or_other_error", func(t *testing.T) {
		cases := []struct {
			name string
			spec loadSpec
			pkgs []pkgInfo
		}{
			{
				name: "empty_packages",
				spec: iosSpec,
				pkgs: nil,
			},
			{
				name: "non_main_with_cgo_err",
				spec: iosSpec,
				pkgs: []pkgInfo{{ImportPath: modPrefix + "/core", Name: "core", Error: &pkgError{Err: iosNoCgoLinkErr}}},
			},
			{
				name: "main_with_other_err",
				spec: iosSpec,
				pkgs: []pkgInfo{{ImportPath: modPrefix + "/cmd/x", Name: "main", Error: &pkgError{Err: "syntax error"}}},
			},
			{
				name: "main_importing_C",
				spec: iosSpec,
				pkgs: []pkgInfo{{ImportPath: modPrefix + "/cmd/x", Name: "main", Imports: []string{"C"}, Error: &pkgError{Err: iosNoCgoLinkErr}}},
			},
			{
				name: "deps_error",
				spec: iosSpec,
				pkgs: []pkgInfo{{ImportPath: modPrefix + "/core", Name: "core", DepsErrors: []pkgError{{Err: "missing dep"}}}},
			},
			{
				name: "linux_with_ios_err",
				spec: linuxSpec,
				pkgs: []pkgInfo{{ImportPath: modPrefix + "/cmd/x", Name: "main", Error: &pkgError{Err: iosNoCgoLinkErr}}},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := validateLoadedPackages(tc.spec, tc.pkgs); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})

	t.Run("validate_import_closure", func(t *testing.T) {
		if err := validateImportClosure(iosSpec, "ios main import closure", []pkgInfo{{ImportPath: "fmt", Name: "fmt"}}); err != nil {
			t.Fatalf("unexpected closure error: %v", err)
		}
		if err := validateImportClosure(iosSpec, "ios main import closure", nil); err == nil {
			t.Fatal("expected error for empty closure")
		}
		if err := validateImportClosure(iosSpec, "ios main import closure", []pkgInfo{{ImportPath: modPrefix + "/x", Error: &pkgError{Err: "missing"}}}); err == nil {
			t.Fatal("expected error for closure package error")
		}
		if err := validateImportClosure(iosSpec, "ios main import closure", []pkgInfo{{ImportPath: modPrefix + "/x", DepsErrors: []pkgError{{Err: "cycle"}}}}); err == nil {
			t.Fatal("expected error for closure deps error")
		}
	})
}

func TestIsUnicodeNormDepBranches(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{path: "unicode/norm", want: true},
		{path: "unicode/norm/sub", want: true},
		{path: "golang.org/x/text/unicode/norm", want: true},
		{path: "golang.org/x/text/unicode/norm/internal", want: true},
		{path: "unicode/norm2", want: false},
		{path: "golang.org/x/text/unicode/norm2", want: false},
		{path: "myunicode/norm", want: false},
		{path: "unicode/utf8", want: false},
	}
	for _, tc := range cases {
		if got := isUnicodeNormDep(tc.path); got != tc.want {
			t.Fatalf("isUnicodeNormDep(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestValidateCoreTestPackagesAndIOSClosure(t *testing.T) {
	iosSpec := loadSpec{target: target{goos: "ios", goarch: "arm64"}, cgoEnabled: "0"}
	linuxSpec := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}
	corePath := modPrefix + "/core"
	coreSubPath := modPrefix + "/core/sub"
	coreVariant := corePath + " [" + corePath + ".test]"
	coreXTestVariant := corePath + "_test [" + corePath + ".test]"

	t.Run("ios_second_stage_closure_success_via_goListFn", func(t *testing.T) {
		orig := goListFn
		t.Cleanup(func() { goListFn = orig })

		type callRecord struct {
			withErrFlag bool
			extraArgs   []string
			patterns    []string
		}
		var calls []callRecord
		goListFn = func(_ context.Context, _ string, _ loadSpec, withErrFlag bool, extraArgs, patterns []string) ([]pkgInfo, error) {
			calls = append(calls, callRecord{
				withErrFlag: withErrFlag,
				extraArgs:   slices.Clone(extraArgs),
				patterns:    slices.Clone(patterns),
			})
			switch len(calls) {
			case 1:
				return []pkgInfo{
					{ImportPath: corePath, Name: "core", Imports: []string{"fmt"}},
					{ImportPath: coreSubPath, Name: "sub", Imports: []string{"strings"}},
				}, nil
			case 2:
				return []pkgInfo{
					{ImportPath: corePath, Name: "core", Imports: []string{"fmt"}},
					{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{"fmt", "net/url"}, Deps: []string{"net/url", "errors"}},
					{ImportPath: coreXTestVariant, Name: "core_test", ForTest: corePath, Imports: []string{"testing", coreVariant}, Deps: []string{"testing", "net/http/httptest"}},
					{
						ImportPath: corePath + ".test",
						Name:       "main",
						Imports:    []string{"os", "testing", coreVariant, coreXTestVariant},
						Deps:       []string{"os", "testing", "crypto/tls"},
						Error:      &pkgError{Err: iosNoCgoLinkErr},
					},
					{ImportPath: coreSubPath, Name: "sub", Imports: []string{"strings"}},
				}, nil
			case 3:
				return []pkgInfo{
					{ImportPath: "fmt", Name: "fmt"},
					{ImportPath: "net/url", Name: "url"},
					{ImportPath: "os", Name: "os"},
					{ImportPath: "testing", Name: "testing"},
				}, nil
			default:
				return nil, errors.New("unexpected extra goListFn call")
			}
		}

		pkgs, err := runGoList(t.Context(), ".", iosSpec)
		if err != nil {
			t.Fatalf("runGoList failed: %v", err)
		}
		if len(calls) != 3 {
			t.Fatalf("goListFn call count = %d, want 3", len(calls))
		}
		if !calls[1].withErrFlag || !slices.Equal(calls[1].extraArgs, []string{"-test"}) {
			t.Fatalf("call[1] = %+v, want withErrFlag=true extraArgs=[-test]", calls[1])
		}
		wantClosurePatterns := []string{"fmt", "net/url", "os", "testing"}
		if calls[2].withErrFlag || len(calls[2].extraArgs) != 0 || !slices.Equal(calls[2].patterns, wantClosurePatterns) {
			t.Fatalf("call[2] = %+v, want withErrFlag=false extraArgs=[] patterns=%v", calls[2], wantClosurePatterns)
		}
		if len(pkgs) != 2 {
			t.Fatalf("returned pkgs count = %d, want 2 (test packages must not leak into set.pkgs)", len(pkgs))
		}
		for _, wantDep := range []string{"crypto/tls", "errors", "fmt", "net/http/httptest", "net/url", "os", "testing"} {
			if !slices.Contains(pkgs[0].TestDeps, wantDep) {
				t.Fatalf("pkgs[0].TestDeps = %v, missing %q", pkgs[0].TestDeps, wantDep)
			}
		}
		for _, dep := range pkgs[0].TestDeps {
			if isSyntheticTestVariant(dep) {
				t.Fatalf("synthetic test variant %q leaked into TestDeps", dep)
			}
		}
	})

	t.Run("ios_second_stage_closure_errors", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			closurePkgs []pkgInfo
			closureErr  error
			wantSub     string
		}{
			{
				name:       "exec_error",
				closureErr: errors.New("cannot find package missing/pkg"),
				wantSub:    "ios core test import closure",
			},
			{
				name:        "pkg_error_in_closure",
				closurePkgs: []pkgInfo{{ImportPath: "missing/pkg", Error: &pkgError{Err: "not found"}}},
				wantSub:     "ios core test import closure package error",
			},
			{
				name:        "empty_closure",
				closurePkgs: nil,
				wantSub:     "ios core test import closure returned no packages",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				call := 0
				listFn := func(_ context.Context, _ string, _ loadSpec, withErrFlag bool, _, _ []string) ([]pkgInfo, error) {
					call++
					switch call {
					case 1:
						return []pkgInfo{{ImportPath: corePath, Name: "core"}}, nil
					case 2:
						return []pkgInfo{
							{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{"missing/pkg"}},
							{ImportPath: corePath + ".test", Name: "main", Imports: []string{"testing", coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
						}, nil
					case 3:
						if withErrFlag {
							t.Fatal("second-stage closure must run with withErrFlag=false")
						}
						return tc.closurePkgs, tc.closureErr
					default:
						return nil, errors.New("unexpected call")
					}
				}
				_, err := runGoListWith(t.Context(), ".", iosSpec, listFn)
				if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantSub)
				}
			})
		}
	})

	t.Run("validateCoreTestPackages_rejects_errors_and_C", func(t *testing.T) {
		targets := map[string]int{corePath: 0}
		cases := []struct {
			name     string
			spec     loadSpec
			testPkgs []pkgInfo
			wantSub  string
		}{
			{
				name:     "empty_test_pkgs",
				spec:     iosSpec,
				testPkgs: nil,
				wantSub:  "returned no packages",
			},
			{
				name: "deps_error",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, ForTest: corePath, DepsErrors: []pkgError{{Err: "missing dep"}}},
				},
				wantSub: "dependency error",
			},
			{
				name: "non_core_target_test_main_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: modPrefix + "/widgets.test", Name: "main", Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "package error",
			},
			{
				name: "linux_disallows_ios_link_error",
				spec: linuxSpec,
				testPkgs: []pkgInfo{
					{ImportPath: corePath + ".test", Name: "main", Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "package error",
			},
			{
				name: "ios_test_main_imports_C_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{"C"}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "must not import C",
			},
			{
				name: "synthetic_variant_imports_C_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{"C"}},
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "must not import C",
			},
			{
				name: "synthetic_xtest_variant_imports_C_rejected",
				spec: linuxSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreXTestVariant, Name: "core_test", ForTest: corePath, Imports: []string{"C"}},
				},
				wantSub: "must not import C",
			},
			{
				name: "synthetic_variant_without_ForTest_imports_C_rejected",
				spec: linuxSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, Name: "core", Imports: []string{"C"}},
				},
				wantSub: "must not import C",
			},
			{
				name: "missing_synthetic_variant_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "missing synthetic test variant",
			},
			{
				name: "nested_synthetic_variant_missing_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{coreXTestVariant}},
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "missing synthetic test variant",
			},
			{
				name: "deep_nested_synthetic_variant_missing_propagates_error",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{coreXTestVariant}},
					{ImportPath: coreXTestVariant, Name: "core_test", ForTest: corePath, Imports: []string{modPrefix + "/sub [" + corePath + ".test]"}},
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "missing synthetic test variant",
			},
			{
				name: "nested_synthetic_variant_imports_C_rejected",
				spec: iosSpec,
				testPkgs: []pkgInfo{
					{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{coreXTestVariant}},
					{ImportPath: coreXTestVariant, Name: "core_test", ForTest: corePath, Imports: []string{"C"}},
					{ImportPath: corePath + ".test", Name: "main", Imports: []string{coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
				},
				wantSub: "must not import C",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := validateCoreTestPackages(tc.spec, tc.testPkgs, targets)
				if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
					t.Fatalf("validateCoreTestPackages(%s) err = %v, want substring %q", tc.name, err, tc.wantSub)
				}
			})
		}

		// Chained nested synthetic test variants (including cycle guard via visited) recursively expand real imports.
		nestedImports, err := validateCoreTestPackages(iosSpec, []pkgInfo{
			{ImportPath: coreVariant, Name: "core", ForTest: corePath, Imports: []string{"fmt", coreXTestVariant}},
			{ImportPath: coreXTestVariant, Name: "core_test", ForTest: corePath, Imports: []string{"net/url", coreVariant}},
			{ImportPath: corePath + ".test", Name: "main", Imports: []string{"testing", coreVariant}, Error: &pkgError{Err: iosNoCgoLinkErr}},
		}, targets)
		if err != nil {
			t.Fatalf("chained nested synthetic variants unexpected err = %v", err)
		}
		wantNested := []string{"fmt", "net/url", "testing"}
		if !slices.Equal(nestedImports, wantNested) {
			t.Fatalf("chained nested imports = %v, want %v", nestedImports, wantNested)
		}

		// Main import closure error prefix stays distinct from core test import closure prefix.
		if err := validateImportClosure(iosSpec, "ios main import closure", nil); err == nil || !strings.Contains(err.Error(), "ios main import closure") {
			t.Fatalf("expected distinct ios main import closure prefix, got %v", err)
		}
	})
}

func TestRulesMatrixTable(t *testing.T) {
	darwin := target{goos: "darwin", goarch: "arm64"}
	linux := target{goos: "linux", goarch: "amd64"}
	windows := target{goos: "windows", goarch: "amd64"}
	js := target{goos: "js", goarch: "wasm"}
	android := target{goos: "android", goarch: "arm64"}
	ios := target{goos: "ios", goarch: "arm64"}

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		// Zero CGO + full rules check under CGO_ENABLED=1 (P0 / P1).
		{
			name:     "cgo_files_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "1"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/x11", CgoFiles: []string{"bridge.go"}},
			wantFail: true,
			wantSub:  "cgo is not allowed",
		},
		{
			name:     "cgo_files_rejected_under_ambi_dev",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "1"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", CgoFiles: []string{"dev_cgo.go"}},
			wantFail: true,
			wantSub:  "cgo is not allowed",
		},
		{
			name:     "cgo_build_still_enforces_import_rules",
			spec:     loadSpec{target: linux, cgoEnabled: "1"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/corebridge", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "corebridge uses the standard library only",
		},
		{
			name: "cgo_empty_ok",
			spec: loadSpec{target: darwin, cgoEnabled: "1"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core"},
		},
		// Inherited general rules.
		{
			name:     "examples_internal_import_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{modPrefix + "/internal/layout"}},
			wantFail: true,
			wantSub:  "examples use public packages only",
		},
		{
			name: "examples_test_allows_testexcl",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/examples/sample", TestImports: []string{modPrefix + "/internal/testexcl"}},
		},
		{
			name:     "examples_test_rejects_other_internal",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", XTestImports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "internal/testexcl only",
		},
		{
			name:     "non_testexcl_rejects_testing_dep",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/scene", Deps: []string{"testing"}},
			wantFail: true,
			wantSub:  "must not depend on testing",
		},
		{
			name: "testexcl_allows_testing",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/testexcl", Imports: []string{"testing"}},
		},
		{
			name:     "cmd_ambi_agent_rejects_core",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/cmd/ambi-agent", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "ambi-agent uses the agent protocol only",
		},
		{
			name: "cmd_ambi_deps_desktop_allows_unix",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/cmd/ambi-dependencies", Imports: []string{modPrefix + "/internal/nativedeps", "golang.org/x/sys/unix"}},
		},
		{
			name:     "cmd_ambi_deps_mobile_rejects_unix",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/cmd/ambi-dependencies", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "mobile/js builds use nativedeps and stdlib only",
		},
		{
			name:     "agent_rejects_non_stdlib",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/agent", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "agent protocol uses the standard library only",
		},
		// internal/agentserver allowing unix/windows while isolating core/dev.
		{
			name: "agentserver_allows_agent_corebridge_unix_windows",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/agentserver",
				Imports:    []string{"encoding/json", modPrefix + "/agent", modPrefix + "/internal/corebridge", "golang.org/x/sys/unix", "golang.org/x/sys/windows"},
			},
		},
		{
			name:     "agentserver_rejects_platform",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/agentserver", Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "agentserver uses stdlib, agent, corebridge and golang.org/x/sys/(unix|windows) only",
		},
		{
			name:     "agentserver_rejects_core_caller_in_default",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/agentserver"}},
			wantFail: true,
			wantSub:  "default builds outside dev must not import internal/agentserver",
		},
		{
			name: "agentserver_allows_core_caller_in_ambi_dev",
			spec: loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/agentserver"}},
		},
		{
			name:     "agentserver_rejects_widgets_in_ambi_dev",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/agentserver"}},
			wantFail: true,
			wantSub:  "only core (-tags ambi_dev) and dev may import internal/agentserver",
		},
		// internal/corebridge restrictions.
		{
			name:     "corebridge_rejects_non_stdlib",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/corebridge", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "corebridge uses the standard library only",
		},
		{
			name:     "corebridge_rejects_widgets_test_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", XTestImports: []string{modPrefix + "/internal/corebridge"}},
			wantFail: true,
			wantSub:  "only core, dev, desktop and internal/agentserver",
		},
		// P1-1: D2-Q5 non-core public package rules.
		{
			name:     "p1_1_non_internal_test_filename_rejected_default",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/agent", TestGoFiles: []string{"protocol_test.go"}},
			wantFail: true,
			wantSub:  "*_internal_test.go",
		},
		{
			name:     "p1_1_non_internal_test_filename_rejected_ambi_dev",
			spec:     loadSpec{target: darwin, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", TestGoFiles: []string{"button_test.go"}},
			wantFail: true,
			wantSub:  "*_internal_test.go",
		},
		{
			name:     "p1_1_non_internal_test_filename_rejected_ambi_metrics",
			spec:     loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart", TestGoFiles: []string{"axis_test.go"}},
			wantFail: true,
			wantSub:  "*_internal_test.go",
		},
		{
			name: "p1_1_private_subpkg_test_filename_exempt",
			spec: loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/chart/internal/scale", TestGoFiles: []string{"scale_test.go"}},
		},
		{
			name:     "p1_1_private_subpkg_test_imports_dev_rejected",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/internal/scale", TestGoFiles: []string{"scale_test.go"}, TestImports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "must not import ambi/dev",
		},
		{
			name:     "p1_1_private_subpkg_test_imports_internal_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/internal/scale", XTestImports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "must not import ambi internals from tests",
		},
		{
			name:     "p1_1_d2q5_enforced_under_ambi_metal_native",
			spec:     loadSpec{target: darwin, tags: "ambi_metal_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", TestGoFiles: []string{"metal_test.go"}, TestImports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "*_internal_test.go",
		},
		{
			name:     "p1_1_d2q5_dev_import_rejected_under_ambi_metal_native",
			spec:     loadSpec{target: darwin, tags: "ambi_metal_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", TestGoFiles: []string{"metal_internal_test.go"}, TestImports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "must not import ambi/dev",
		},
		{
			name:     "p1_1_internal_test_dev_import_rejected_under_ambi_metrics",
			spec:     loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", TestGoFiles: []string{"button_internal_test.go"}, TestImports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "must not import ambi/dev",
		},
		{
			name:     "p1_1_upper_prod_never_allows_testexcl",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/testexcl"}},
			wantFail: true,
			wantSub:  "must not import ambi internals",
		},
		{
			name: "p1_1_upper_test_allows_testexcl",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/widgets", XTestImports: []string{modPrefix + "/internal/testexcl"}},
		},
		{
			name:     "p1_1_calendar_prod_allows_cldr_only",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/calendar", Imports: []string{modPrefix + "/internal/cldr", modPrefix + "/internal/testexcl"}},
			wantFail: true,
			wantSub:  "calendar may only import internal/cldr",
		},
		{
			name: "p1_1_calendar_test_allows_cldr_and_testexcl",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/calendar", XTestImports: []string{modPrefix + "/internal/cldr", modPrefix + "/internal/testexcl"}},
		},
		{
			name: "p1_1_dev_allows_corebridge_agentserver_and_test_testexcl",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/dev",
				Imports:      []string{modPrefix + "/internal/corebridge", modPrefix + "/internal/agentserver"},
				XTestImports: []string{modPrefix + "/internal/testexcl"},
			},
		},
		{
			name:     "p1_1_desktop_rejects_agentserver",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/desktop", Imports: []string{modPrefix + "/internal/agentserver"}},
			wantFail: true,
			wantSub:  "desktop may only import internal/corebridge",
		},
		{
			name:     "p1_1_chart_test_rejects_other_internal",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart", XTestImports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "must not import ambi internals from tests",
		},
		// P1-2: transitive mobile/js core deps, core under ambi_dev, layer 2 isolation, excluded internal/*.
		{
			name:     "p1_2_js_core_transitive_metalnative_rejected",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/metalnative"}},
			wantFail: true,
			wantSub:  "js core has no desktop backend or purego binding",
		},
		{
			name:     "p1_2_android_core_transitive_accesskit_rejected",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/platform/accesskit"}},
			wantFail: true,
			wantSub:  "android core has no desktop backend or purego binding",
		},
		{
			name:     "adr135_android_core_transitive_atspi_rejected",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/platform/atspi"}},
			wantFail: true,
			wantSub:  "android core has no desktop backend or purego binding",
		},
		{
			name:     "followup104_android_core_transitive_dbusconn_rejected",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/platform/dbusconn"}},
			wantFail: true,
			wantSub:  "android core has no desktop backend or purego binding",
		},
		{
			name: "followup104_dbusconn_allows_expected_and_self_xtest",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/platform/dbusconn",
				Imports:      []string{"context", "net", "github.com/godbus/dbus/v5"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/platform/dbusconn"},
			},
		},
		{
			name:     "followup104_dbusconn_rejects_platform_and_linuxdesktop",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/dbusconn", Imports: []string{modPrefix + "/internal/platform/linuxdesktop"}},
			wantFail: true,
			wantSub:  "dbusconn depends on stdlib and godbus only",
		},
		{
			name:     "followup104_dbusconn_xtest_rejects_atspi",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/dbusconn", XTestImports: []string{modPrefix + "/internal/platform/atspi"}},
			wantFail: true,
			wantSub:  "dbusconn depends on stdlib and godbus only",
		},
		{
			name:     "followup104_public_pkg_rejects_dbusconn",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/platform/dbusconn"}},
			wantFail: true,
			wantSub:  "only platform backends use dbusconn",
		},
		{
			name: "adr135_atspi_allows_expected_and_self_xtest",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/platform/atspi",
				Imports:      []string{"context", modPrefix + "/internal/platform", modPrefix + "/internal/platform/axplan", modPrefix + "/internal/platform/dbusconn", modPrefix + "/internal/platform/linuxdesktop", "github.com/godbus/dbus/v5"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/platform/atspi"},
			},
		},
		{
			name:     "adr135_atspi_rejects_accesskit_and_purego",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/atspi", Imports: []string{modPrefix + "/internal/platform/accesskit"}},
			wantFail: true,
			wantSub:  "atspi depends on stdlib, platform, axplan, dbusconn, linuxdesktop and godbus only",
		},
		{
			name:     "adr135_atspi_xtest_rejects_core",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/atspi", XTestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "atspi depends on stdlib, platform, axplan, dbusconn, linuxdesktop and godbus only",
		},
		{
			name: "d4640_axplan_allows_stdlib_platform_and_self_xtest",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/platform/axplan",
				Imports:      []string{"math", "slices", modPrefix + "/internal/platform"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/platform/axplan"},
			},
		},
		{
			name:     "d4640_axplan_rejects_purego",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/axplan", Imports: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "axplan depends on stdlib and internal/platform only",
		},
		{
			name:     "d4640_axplan_rejects_atspi_in_xtest",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/axplan", XTestImports: []string{modPrefix + "/internal/platform/atspi"}},
			wantFail: true,
			wantSub:  "axplan depends on stdlib and internal/platform only",
		},
		{
			name:     "d4640_public_pkg_rejects_axplan",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/platform/axplan"}},
			wantFail: true,
			wantSub:  "only platform backends use axplan",
		},
		{
			name: "d4640_mobile_and_js_core_allow_transitive_axplan",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/platform/axplan"}},
		},
		{
			name:     "adr135_public_pkg_rejects_atspi",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/platform/atspi"}},
			wantFail: true,
			wantSub:  "only platform backends use atspi",
		},
		{
			name:     "p1_2_ios_core_transitive_sni_and_purego_rejected",
			spec:     loadSpec{target: ios, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/platform/sni"}},
			wantFail: true,
			wantSub:  "ios core has no desktop backend or purego binding",
		},
		{
			name:     "p1_2_core_ambi_dev_rejects_encoding_json",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{"encoding/json"}},
			wantFail: true,
			wantSub:  "core (-tags ambi_dev) must not directly import",
		},
		{
			name:     "p1_2_core_ambi_dev_rejects_net_http_dep",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"net/http"}},
			wantFail: true,
			wantSub:  "core (-tags ambi_dev) must not transitively depend",
		},
		{
			name:     "p1_2_core_ambi_dev_rejects_regexp_dep_off_darwin",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"regexp"}},
			wantFail: true,
			wantSub:  "linux core must not transitively depend on regexp",
		},
		{
			name:     "p1_2_core_ambi_dev_rejects_direct_agent_import",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/agent"}},
			wantFail: true,
			wantSub:  "core (-tags ambi_dev) must not directly import",
		},
		{
			name: "p1_2_core_ambi_dev_allows_agentserver_and_transitive_agent_and_darwin_regexp",
			spec: loadSpec{target: darwin, tags: "ambi_dev", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/core",
				Imports:    []string{modPrefix + "/internal/agentserver"},
				Deps:       []string{modPrefix + "/agent", "regexp"},
			},
		},
		{
			name:     "adr123_core_direct_crypto_tls_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{"crypto/tls"}},
			wantFail: true,
			wantSub:  "crypto/tls",
		},
		{
			name:     "adr123_core_transitive_crypto_tls_rejected",
			spec:     loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"crypto/tls"}},
			wantFail: true,
			wantSub:  "crypto/tls",
		},
		{
			name:     "adr123_core_direct_unicode_norm_subpkg_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{"golang.org/x/text/unicode/norm/sub"}},
			wantFail: true,
			wantSub:  "unicode/norm",
		},
		{
			name:     "adr123_core_transitive_unicode_norm_rejected",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"golang.org/x/text/unicode/norm"}},
			wantFail: true,
			wantSub:  "unicode/norm",
		},
		{
			name:     "adr123_core_test_direct_net_http_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestImports: []string{"net/http"}},
			wantFail: true,
			wantSub:  "core tests must not depend on net/http or crypto/tls",
		},
		{
			name:     "adr123_core_xtest_crypto_tls_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", XTestImports: []string{"crypto/tls"}},
			wantFail: true,
			wantSub:  "core tests must not depend on net/http or crypto/tls",
		},
		{
			name:     "adr123_core_test_transitive_net_http_rejected",
			spec:     loadSpec{target: ios, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestDeps: []string{"net/http/httptest"}},
			wantFail: true,
			wantSub:  "core tests must not depend on net/http or crypto/tls",
		},
		{
			name: "adr123_core_and_tests_allow_net_url",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/core",
				Imports:      []string{"net/url"},
				TestImports:  []string{"net/url"},
				XTestImports: []string{"net/url"},
				TestDeps:     []string{"net/url"},
			},
		},
		{
			name:     "p1_2_text_rejects_regexp_on_darwin",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/text/shaper", Deps: []string{"regexp/syntax"}},
			wantFail: true,
			wantSub:  "internal/text must not depend on regexp on any platform",
		},
		{
			name:     "p1_2_dev_rejects_widgets",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/dev", Imports: []string{modPrefix + "/widgets"}},
			wantFail: true,
			wantSub:  "dev must not import widgets, theme, chart, netimage or collections",
		},
		{
			name:     "p1_2_widgets_rejects_theme",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/theme"}},
			wantFail: true,
			wantSub:  "widgets must not import theme",
		},
		{
			name:     "p1_2_theme_rejects_external_pkg",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/theme", Imports: []string{modPrefix + "/widgets"}},
			wantFail: true,
			wantSub:  "theme may only import stdlib, core, internal/themecalc and theme packages",
		},
		{
			name: "p1_2_theme_allows_internal_themecalc",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/theme", Imports: []string{"math", modPrefix + "/core", modPrefix + "/internal/themecalc"}},
		},
		{
			name:     "p1_2_theme_rejects_other_internal_pkg",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/theme", Imports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "theme may only import internal/themecalc among ambi internals",
		},
		{
			name:     "p1_2_themecalc_rejects_non_stdlib",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/themecalc", Imports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "themecalc uses the standard library only",
		},
		{
			name: "p1_2_themecalc_allows_stdlib_and_xtest_self",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/themecalc", Imports: []string{"math", "slices"}, XTestImports: []string{"testing", modPrefix + "/internal/themecalc"}},
		},
		{
			name: "p1_2_collections_allows_core_and_self",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/collections", Imports: []string{"slices", modPrefix + "/core", modPrefix + "/collections/rbtree"}},
		},
		{
			name:     "p1_2_chart_subpkg_rejects_widgets",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/series", Imports: []string{modPrefix + "/widgets"}},
			wantFail: true,
			wantSub:  "chart uses the standard library, core and chart only",
		},
		{
			name:     "p1_2_chart_internal_rejects_core",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/internal/geom", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "chart internals use the standard library and chart internals only",
		},
		{
			name:     "p1_2_chart_nested_private_subpkg_rejects_core",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/series/internal/helper", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "chart internals use the standard library and chart internals only",
		},
		{
			name:     "p1_2_chart_nested_private_subpkg_rejects_ambi_internal",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/series/internal/helper", Imports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "chart internals do not use ambi internals",
		},
		{
			name:     "p1_2_chart_internal_scale_rejects_agent",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/chart/internal/scale", Imports: []string{modPrefix + "/agent"}},
			wantFail: true,
			wantSub:  "chart scales and shapes are pure",
		},
		{
			name:     "p2_js_text_subpkg_rejects_transitive_purego",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/text/shaper", Deps: []string{puregoPkg + "/objc"}},
			wantFail: true,
			wantSub:  "js text has no desktop purego binding",
		},
		{
			name:     "p2_android_platform_rejects_transitive_purego",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/touch", Deps: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "android platform packages have no desktop purego binding",
		},
		{
			name:     "p2_ios_inputinject_rejects_transitive_purego",
			spec:     loadSpec{target: ios, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/inputinject", Deps: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "ios input injection has no desktop purego binding",
		},
		{
			name:     "p1_2_future_swrender_internal_rejects_core",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swrender/cpu", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "low-level internal packages must not import public packages",
		},
		{
			name: "swrender_allows_stdlib_scene_and_self",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/swrender",
				Imports:    []string{"image", "math", "sync", modPrefix + "/internal/scene", modPrefix + "/internal/swrender/sub"},
			},
		},
		{
			name:     "swrender_rejects_gpu",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swrender", Imports: []string{gpuPkg}},
			wantFail: true,
			wantSub:  "swrender uses stdlib and internal/scene only",
		},
		{
			name:     "swrender_subpkg_rejects_paint_and_text_and_platform",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swrender/sub", Imports: []string{modPrefix + "/internal/paint", modPrefix + "/internal/text", modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "swrender uses stdlib and internal/scene only",
		},
		{
			name:     "swrender_rejects_external_dep",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swrender", Imports: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "swrender uses stdlib and internal/scene only",
		},
		{
			name: "p1_2_internal_cmd_gen_loads_excluded",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/loads/bench", Imports: []string{modPrefix + "/core"}},
		},
		// GPU & metalnative rules.
		{
			name: "gpu_allows_platform_root_package",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg, Imports: []string{modPrefix + "/internal/platform"}},
		},
		{
			name:     "gpu_rejects_platform_wayland",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{modPrefix + "/internal/platform/wayland"}},
			wantFail: true,
			wantSub:  "gpu renders scenes only",
		},
		{
			name:     "gpu_rejects_platform_accesskit",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{modPrefix + "/internal/platform/accesskit"}},
			wantFail: true,
			wantSub:  "gpu renders scenes only",
		},
		{
			name:     "gpu_rejects_platform_sni",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{modPrefix + "/internal/platform/sni"}},
			wantFail: true,
			wantSub:  "gpu renders scenes only",
		},
		{
			name:     "gpu_rejects_platform_linuxwpe",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{modPrefix + "/internal/platform/linuxwpe"}},
			wantFail: true,
			wantSub:  "gpu renders scenes only",
		},
		{
			name: "metalnative_darwin_arm64_allows_purego_objc",
			spec: loadSpec{target: darwin, tags: "ambi_metal_native", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/metalnative", Imports: []string{gpuPkg + "/webgpu", modPrefix + "/internal/platform", puregoPkg + "/objc"}},
		},
		{
			name:     "metalnative_default_build_disallows_dep",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/metalnative"}},
			wantFail: true,
			wantSub:  "default build must not depend on metalnative",
		},
		{
			name:     "metal_tag_disallows_wgpunative_in_core_tests",
			spec:     loadSpec{target: darwin, tags: "ambi_metrics,ambi_metal_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestImports: []string{gpuPkg + "/wgpunative"}},
			wantFail: true,
			wantSub:  "core tests must not import wgpunative",
		},
		{
			name:     "metalnative_non_darwin_rejects_platform",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/metalnative", Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "non-darwin/arm64 Metal stub depends on webgpu only",
		},
		// ADR-134 Stage 0A: gpu/vulkannative isolation rules.
		{
			name: "vulkannative_linux_amd64_allows_purego_platform_webgpu",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{"unsafe", gpuPkg + "/webgpu", modPrefix + "/internal/platform", puregoPkg}},
		},
		{
			name: "vulkannative_linux_arm64_allows_purego_platform_webgpu",
			spec: loadSpec{target: target{goos: "linux", goarch: "arm64"}, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{"unsafe", gpuPkg + "/webgpu", modPrefix + "/internal/platform", puregoPkg}},
		},
		{
			name:     "vulkannative_linux_amd64_rejects_gpu_root",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{gpuPkg}},
			wantFail: true,
			wantSub:  "native Vulkan backend depends on the device contract, surface target and purego only",
		},
		{
			name: "vulkannative_android_arm64_allows_platform",
			spec: loadSpec{target: android, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{gpuPkg + "/webgpu", modPrefix + "/internal/platform"}},
		},
		{
			name:     "vulkannative_android_arm64_rejects_purego",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{modPrefix + "/internal/platform", puregoPkg}},
			wantFail: true,
			wantSub:  "non-linux desktop Vulkan stub depends on webgpu and platform only",
		},
		{
			name:     "vulkannative_darwin_arm64_rejects_purego",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/vulkannative", Imports: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "non-linux desktop Vulkan stub depends on webgpu and platform only",
		},
		{
			name:     "vulkannative_default_build_disallows_dep",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/vulkannative"}},
			wantFail: true,
			wantSub:  "default build must not depend on vulkannative",
		},
		{
			name:     "gpu_rejects_vulkannative",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{gpuPkg + "/vulkannative"}},
			wantFail: true,
			wantSub:  "renderer and interface are backend-independent",
		},
		{
			name:     "js_core_transitive_vulkannative_rejected",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/vulkannative"}},
			wantFail: true,
			wantSub:  "js core has no desktop backend or purego binding",
		},
		// ADR-133 Stage 1A: gpu/d3d11native isolation rules.
		{
			name: "d3d11native_windows_amd64_allows_stdlib_webgpu_platform_xsys",
			spec: loadSpec{target: windows, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{"unsafe", "syscall", gpuPkg + "/webgpu", modPrefix + "/internal/platform", "golang.org/x/sys/windows"}},
		},
		{
			name: "d3d11native_windows_arm64_allows_stdlib_webgpu_platform_xsys",
			spec: loadSpec{target: target{goos: "windows", goarch: "arm64"}, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{"unsafe", "syscall", gpuPkg + "/webgpu", modPrefix + "/internal/platform", "golang.org/x/sys/windows"}},
		},
		{
			name:     "d3d11native_windows_rejects_win32",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{modPrefix + "/internal/platform/win32"}},
			wantFail: true,
			wantSub:  "native D3D11 backend depends on stdlib, webgpu, platform and x/sys/windows only",
		},
		{
			name:     "d3d11native_windows_rejects_gpu_root",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{gpuPkg}},
			wantFail: true,
			wantSub:  "native D3D11 backend depends on stdlib, webgpu, platform and x/sys/windows only",
		},
		{
			name:     "d3d11native_windows_rejects_purego",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{puregoPkg}},
			wantFail: true,
			wantSub:  "native D3D11 backend depends on stdlib, webgpu, platform and x/sys/windows only",
		},
		{
			name:     "d3d11native_darwin_rejects_xsys_windows",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{"golang.org/x/sys/windows"}},
			wantFail: true,
			wantSub:  "non-windows D3D11 stub depends on webgpu only",
		},
		{
			name:     "d3d11native_linux_rejects_platform",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/d3d11native", Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "non-windows D3D11 stub depends on webgpu only",
		},
		{
			name:     "d3d11native_default_build_disallows_dep",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/d3d11native"}},
			wantFail: true,
			wantSub:  "default build must not depend on d3d11native",
		},
		{
			name: "d3d11_tag_core_allows_d3d11native",
			spec: loadSpec{target: windows, tags: "ambi_d3d11_native", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{gpuPkg + "/d3d11native"}},
		},
		{
			name:     "d3d11_tag_non_core_rejects_d3d11native",
			spec:     loadSpec{target: windows, tags: "ambi_d3d11_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/desktop", Imports: []string{gpuPkg + "/d3d11native"}},
			wantFail: true,
			wantSub:  "only core assembles d3d11native under ambi_d3d11_native",
		},
		{
			name:     "d3d11_tag_core_rejects_wgpunative_dep",
			spec:     loadSpec{target: windows, tags: "ambi_d3d11_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/wgpunative"}},
			wantFail: true,
			wantSub:  "ambi_d3d11_native packages outside gpu-device-cost must not depend on wgpunative",
		},
		{
			name:     "d3d11_metrics_tag_core_tests_reject_wgpunative",
			spec:     loadSpec{target: target{goos: "windows", goarch: "arm64"}, tags: "ambi_metrics,ambi_d3d11_native", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestImports: []string{gpuPkg + "/wgpunative"}},
			wantFail: true,
			wantSub:  "ambi_metrics,ambi_d3d11_native core tests must not import wgpunative",
		},
		{
			name: "d3d11_tag_gpu_device_cost_exempt_from_wgpunative_ban",
			spec: loadSpec{target: windows, tags: "ambi_d3d11_native", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/cmd/gpu-device-cost", Imports: []string{gpuPkg + "/wgpunative"}, Deps: []string{gpuPkg + "/wgpunative"}},
		},
		{
			name:     "gpu_rejects_d3d11native",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg, Imports: []string{gpuPkg + "/d3d11native"}},
			wantFail: true,
			wantSub:  "renderer and interface are backend-independent",
		},
		{
			name:     "js_core_transitive_d3d11native_rejected",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{gpuPkg + "/d3d11native"}},
			wantFail: true,
			wantSub:  "js core has no desktop backend or purego binding",
		},
		{
			name:     "inputinject_caller_rejected",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/x11", Imports: []string{modPrefix + "/internal/inputinject"}},
			wantFail: true,
			wantSub:  "only tests inject system input",
		},
		// ADR-084 stage 1A: gpu/browser, web-gpu-smoke, and syscall/js rules.
		{
			name: "browser_js_allows_stdlib_syscall_js_webgpu_platform_self",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:  gpuPkg + "/browser",
				Imports:     []string{"syscall/js", "encoding/binary", gpuPkg + "/webgpu", modPrefix + "/internal/platform", gpuPkg + "/browser/sub"},
				TestImports: []string{"syscall/js", "testing"},
			},
		},
		{
			name: "browser_js_allows_imagepolicy",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: gpuPkg + "/browser",
				Imports:    []string{modPrefix + "/internal/imagepolicy"},
			},
		},
		{
			name:     "browser_rejects_gpu_root",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/browser", Imports: []string{gpuPkg}},
			wantFail: true,
			wantSub:  "browser backend uses stdlib, webgpu, platform, imagepolicy and browser packages only",
		},
		{
			name:     "browser_non_js_rejects_syscall_js_import",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/browser", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web on js/wasm may import syscall/js",
		},
		{
			name:     "browser_non_js_rejects_syscall_js_test_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/browser", XTestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js",
		},
		{
			name: "web_gpu_smoke_allows_expected_without_syscall_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke",
				Imports:    []string{"fmt", gpuPkg, gpuPkg + "/webgpu", gpuPkg + "/browser", modPrefix + "/internal/platform", modPrefix + "/internal/scene", modPrefix + "/internal/swrender"},
			},
		},
		{
			name: "web_image_smoke_allows_imagepolicy_without_syscall_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/cmd/web-image-smoke",
				Imports: []string{
					"fmt", gpuPkg, gpuPkg + "/webgpu", gpuPkg + "/browser",
					modPrefix + "/internal/platform", modPrefix + "/internal/scene",
					modPrefix + "/internal/swrender", modPrefix + "/internal/imagepolicy",
				},
			},
		},
		{
			name:     "web_gpu_smoke_rejects_syscall_js_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web-gpu-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_gpu_smoke_rejects_layout_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", Imports: []string{modPrefix + "/internal/layout"}},
			wantFail: true,
			wantSub:  "web-gpu-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_gpu_smoke_rejects_imagepolicy_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", Imports: []string{modPrefix + "/internal/imagepolicy"}},
			wantFail: true,
			wantSub:  "web-gpu-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_image_smoke_rejects_syscall_js_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-image-smoke", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web-image-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_image_smoke_rejects_sha256_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-image-smoke", Imports: []string{modPrefix + "/internal/sha256"}},
			wantFail: true,
			wantSub:  "only internal/text and internal/cmd/web-gpu-smoke may import internal/sha256",
		},
		{
			name:     "web_gpu_smoke_rejects_syscall_js_test_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", TestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js",
		},
		{
			name:     "non_allowlisted_rejects_browser_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{gpuPkg + "/browser"}},
			wantFail: true,
			wantSub:  "only gpu/browser, web-gpu-smoke, web-image-smoke, ambi-web and web-platform-smoke may import gpu/browser",
		},
		{
			name:     "non_allowlisted_rejects_browser_test_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/gpu", TestImports: []string{gpuPkg + "/browser"}},
			wantFail: true,
			wantSub:  "only gpu/browser, web-gpu-smoke, web-image-smoke, ambi-web and web-platform-smoke tests may import gpu/browser",
		},
		{
			name:     "non_browser_rejects_syscall_js_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web on js/wasm may import syscall/js",
		},
		{
			name:     "non_browser_rejects_syscall_js_test_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", XTestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js",
		},
		{
			name: "transitive_syscall_js_dep_allowed_for_stdlib_on_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/platform", Imports: []string{"net/http"}, Deps: []string{"syscall/js"}},
		},
		// ADR-084 stage 1B-1: internal/platform/web, ambi-web, and web-platform-smoke rules across all 6 targets.
		{
			name: "platform_web_js_allows_stdlib_syscall_js_platform_and_self",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/platform/web",
				Imports:      []string{"encoding/binary", "syscall/js", modPrefix + "/internal/platform", modPrefix + "/internal/platform/axplan", modPrefix + "/internal/platform/web/sub"},
				TestImports:  []string{"syscall/js", "testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/platform/web"},
			},
		},
		{
			name: "platform_web_host_allows_stdlib_platform_without_syscall_js",
			spec: loadSpec{target: darwin, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/internal/platform/web",
				Imports:     []string{"embed", "encoding/binary", modPrefix + "/internal/platform", modPrefix + "/internal/platform/axplan"},
				TestImports: []string{"testing", modPrefix + "/internal/platform/web/sub"},
			},
		},
		{
			name:     "platform_web_rejects_browser_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", Imports: []string{gpuPkg + "/browser"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "platform_web_rejects_browser_test_import_on_windows",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", TestImports: []string{gpuPkg + "/browser"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "platform_web_rejects_ui_xtest_import_on_android",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web/sub", XTestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "platform_web_non_js_rejects_syscall_js_import_on_ios",
			spec:     loadSpec{target: ios, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib (syscall/js on js/wasm only)",
		},
		{
			name:     "platform_web_non_js_rejects_syscall_js_xtest_import_on_linux",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", XTestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js",
		},
		{
			name: "ambi_web_allows_stdlib_platform_web_and_browser",
			spec: loadSpec{target: darwin, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/cmd/ambi-web",
				Imports:      []string{"net/http", modPrefix + "/internal/platform/web", gpuPkg + "/browser"},
				TestImports:  []string{"net/http/httptest", "testing"},
				XTestImports: []string{"os/exec", "testing"},
			},
		},
		{
			name:     "ambi_web_rejects_syscall_js_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/ambi-web", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "ambi-web uses stdlib (without syscall/js)",
		},
		{
			name:     "ambi_web_rejects_core_test_import_on_windows",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/ambi-web", TestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "ambi-web uses stdlib (without syscall/js)",
		},
		{
			name:     "ambi_web_rejects_platform_root_xtest_import_on_linux",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/ambi-web", XTestImports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "ambi-web uses stdlib (without syscall/js)",
		},
		{
			name: "web_platform_smoke_allows_expected_without_syscall_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/cmd/web-platform-smoke",
				Imports:      []string{"fmt", modPrefix + "/internal/platform", modPrefix + "/internal/platform/web", gpuPkg + "/webgpu", gpuPkg + "/browser"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing"},
			},
		},
		{
			name:     "web_platform_smoke_rejects_syscall_js_test_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-platform-smoke", TestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web-platform-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_platform_smoke_rejects_gpu_root_on_android",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-platform-smoke", Imports: []string{gpuPkg}},
			wantFail: true,
			wantSub:  "web-platform-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_platform_smoke_rejects_scene_xtest_import_on_ios",
			spec:     loadSpec{target: ios, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-platform-smoke", XTestImports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "web-platform-smoke uses stdlib (without syscall/js)",
		},
		{
			name: "web_glyph_smoke_allows_expected_without_syscall_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/cmd/web-glyph-smoke",
				Imports:      []string{"encoding/json", modPrefix + "/internal/platform/web", modPrefix + "/internal/text", modPrefix + "/internal/webglyph", modPrefix + "/internal/scene"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing"},
			},
		},
		{
			name:     "web_glyph_smoke_rejects_syscall_js_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_syscall_js_test_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", TestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_platform_root_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_core_xtest_import_on_linux",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", XTestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_text_subpackage_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Imports: []string{modPrefix + "/internal/text/sub"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_third_party_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Imports: []string{"github.com/go-text/typesetting/language"}},
			wantFail: true,
			wantSub:  "web-glyph-smoke uses stdlib (without syscall/js)",
		},
		{
			name:     "web_glyph_smoke_rejects_gpu_browser_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Imports: []string{gpuPkg + "/browser"}},
			wantFail: true,
			wantSub:  "may import gpu/browser",
		},
		{
			name:     "non_allowlisted_rejects_platform_web_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/platform/web"}},
			wantFail: true,
			wantSub:  "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke may import internal/platform/web",
		},
		{
			name:     "non_allowlisted_rejects_platform_web_test_import_on_windows",
			spec:     loadSpec{target: windows, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform", TestImports: []string{modPrefix + "/internal/platform/web"}},
			wantFail: true,
			wantSub:  "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke tests may import internal/platform/web",
		},
		{
			name:     "non_allowlisted_rejects_platform_web_xtest_import_on_android",
			spec:     loadSpec{target: android, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/darwin", XTestImports: []string{modPrefix + "/internal/platform/web"}},
			wantFail: true,
			wantSub:  "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke tests may import internal/platform/web",
		},
		{
			name:     "web_gpu_smoke_rejects_platform_web_import_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", Imports: []string{modPrefix + "/internal/platform/web"}},
			wantFail: true,
			wantSub:  "only internal/platform/web, ambi-web, web-platform-smoke and web-glyph-smoke may import internal/platform/web",
		},
		{
			name: "web_platform_smoke_allowlisted_browser_on_ios",
			spec: loadSpec{target: ios, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-platform-smoke", Imports: []string{gpuPkg + "/browser"}},
		},
		{
			name: "ambi_web_allowlisted_platform_web_on_windows",
			spec: loadSpec{target: windows, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/internal/cmd/ambi-web", Imports: []string{modPrefix + "/internal/platform/web"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				if len(got) == 0 {
					t.Fatalf("expected violation containing %q, got none", tc.wantSub)
				}
				found := false
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
				}
				return
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestImportHelloAndCoreRootRules(t *testing.T) {
	linux := target{goos: "linux", goarch: "amd64"}
	darwin := target{goos: "darwin", goarch: "arm64"}
	defaultSpec := loadSpec{target: linux, cgoEnabled: "0"}
	devSpec := loadSpec{target: darwin, tags: "ambi_dev", cgoEnabled: "0"}

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "hello_allows_exact_prod_and_test_allowlists",
			spec: defaultSpec,
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/examples/hello",
				Imports:      []string{"fmt", "os", modPrefix + "/core"},
				TestImports:  []string{"testing", modPrefix + "/dev"},
				XTestImports: []string{"testing", modPrefix + "/dev"},
			},
		},
		{
			name:     "hello_rejects_encoding_json",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{"encoding/json"}},
			wantFail: true,
			wantSub:  "examples/hello must not directly import encoding/json or core/webview",
		},
		{
			name:     "hello_rejects_encoding_json_v2",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{"encoding/json/v2"}},
			wantFail: true,
			wantSub:  "examples/hello must not directly import encoding/json or core/webview",
		},
		{
			name:     "hello_rejects_core_webview",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{modPrefix + "/core/webview"}},
			wantFail: true,
			wantSub:  "examples/hello must not directly import encoding/json or core/webview",
		},
		{
			name:     "hello_rejects_net_http",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{"net/http"}},
			wantFail: true,
			wantSub:  "examples/hello production code may only import fmt, os and core",
		},
		{
			name:     "hello_rejects_agent",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{modPrefix + "/agent"}},
			wantFail: true,
			wantSub:  "examples/hello production code may only import fmt, os and core",
		},
		{
			name:     "hello_rejects_ui",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", Imports: []string{modPrefix + "/ui"}},
			wantFail: true,
			wantSub:  "examples/hello production code may only import fmt, os and core",
		},
		{
			name:     "hello_test_rejects_testexcl",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", TestImports: []string{modPrefix + "/internal/testexcl"}},
			wantFail: true,
			wantSub:  "examples/hello tests may only import testing and dev",
		},
		{
			name:     "hello_xtest_rejects_testexcl",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", XTestImports: []string{modPrefix + "/internal/testexcl"}},
			wantFail: true,
			wantSub:  "examples/hello tests may only import testing and dev",
		},
		{
			name:     "hello_test_rejects_extra_stdlib",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/examples/hello", TestImports: []string{"testing", "fmt"}},
			wantFail: true,
			wantSub:  "examples/hello tests may only import testing and dev",
		},
		{
			name:     "core_root_rejects_encoding_json_v2_default",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{"encoding/json/v2"}},
			wantFail: true,
			wantSub:  "core default build must not directly import",
		},
		{
			name:     "core_root_rejects_encoding_json_v2_ambi_dev",
			spec:     devSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{"encoding/json/v2"}},
			wantFail: true,
			wantSub:  "core (-tags ambi_dev) must not directly import",
		},
		{
			name:     "core_root_rejects_core_webview_default",
			spec:     defaultSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/core/webview"}},
			wantFail: true,
			wantSub:  "core/webview",
		},
		{
			name:     "core_root_rejects_core_webview_subpkg_ambi_dev",
			spec:     devSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/core/webview/internal"}},
			wantFail: true,
			wantSub:  "core/webview",
		},
		{
			name: "core_webview_subpkg_not_blocked_by_core_root_rules",
			spec: defaultSpec,
			pkg: pkgInfo{
				ImportPath: modPrefix + "/core/webview",
				Imports:    []string{"encoding/json", "encoding/json/v2", modPrefix + "/core", modPrefix + "/core/webview/internal"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				if len(got) == 0 {
					t.Fatalf("expected violation containing %q, got none", tc.wantSub)
				}
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestBuildLoadSpecsIncludesWindowsArm64AndD3D11Tags(t *testing.T) {
	specs := buildLoadSpecs()
	want := map[string]bool{
		"windows/amd64|":                               false,
		"windows/amd64|ambi_d3d11_native":              false,
		"windows/amd64|ambi_metrics,ambi_d3d11_native": false,
		"windows/arm64|":                               false,
		"windows/arm64|ambi_d3d11_native":              false,
		"windows/arm64|ambi_metrics,ambi_d3d11_native": false,
		"js/wasm|ambi_web_no_gofont":                   false,
	}
	for _, s := range specs {
		if s.cgoEnabled != "0" {
			continue
		}
		key := s.target.String() + "|" + s.tags
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for key, found := range want {
		if !found {
			t.Fatalf("buildLoadSpecs missing required target/tag entry %q", key)
		}
	}
}

func TestChartRejectsProductionReflect(t *testing.T) {
	spec := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}
	cases := []struct {
		name string
		path string
	}{
		{name: "chart_root", path: modPrefix + "/chart"},
		{name: "chart_public_subpkg", path: modPrefix + "/chart/series"},
		{name: "chart_internal_subpkg", path: modPrefix + "/chart/internal/scale"},
		{name: "chart_nested_private_subpkg", path: modPrefix + "/chart/series/internal/helper"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{
				spec: spec,
				pkgs: []pkgInfo{{
					ImportPath: tc.path,
					Imports:    []string{"reflect"},
				}},
			})
			if len(got) == 0 {
				t.Fatalf("expected reflect violation for %s, got none", tc.path)
			}
			found := false
			for _, v := range got {
				if strings.Contains(v.rule, "chart production code must not import reflect") {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("violations %+v did not contain reflect rule", got)
			}
		})
	}
}

func TestChartAllowsTestOnlyReflect(t *testing.T) {
	spec := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}
	cases := []struct {
		name string
		pkg  pkgInfo
	}{
		{
			name: "chart_root_test_imports",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/chart",
				Imports:      []string{"fmt", modPrefix + "/core"},
				TestImports:  []string{"reflect", "testing"},
				XTestImports: []string{"reflect", "testing", modPrefix + "/chart"},
			},
		},
		{
			name: "chart_public_subpkg_test_imports",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/chart/series",
				Imports:      []string{"math", modPrefix + "/core"},
				TestImports:  []string{"reflect", "testing"},
				XTestImports: []string{"reflect", "testing", modPrefix + "/chart/series"},
			},
		},
		{
			name: "chart_internal_subpkg_test_imports",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/chart/internal/scale",
				Imports:      []string{"math"},
				TestImports:  []string{"reflect", "testing"},
				XTestImports: []string{"reflect", "testing", modPrefix + "/chart/internal/scale"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkLoadedSet(loadedSet{spec: spec, pkgs: []pkgInfo{tc.pkg}}); len(got) > 0 {
				t.Fatalf("expected no violations for test-only reflect in %s, got %+v", tc.pkg.ImportPath, got)
			}
		})
	}
}

func TestSwscreenshotQ3RulesMatrix(t *testing.T) {
	linux := target{goos: "linux", goarch: "amd64"}
	defSpec := loadSpec{target: linux, cgoEnabled: "0"}
	devSpec := loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"}

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "dev_allows_swscreenshot",
			spec: defSpec,
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/dev",
				Imports:      []string{modPrefix + "/internal/corebridge", modPrefix + "/internal/agentserver", modPrefix + "/internal/swscreenshot"},
				XTestImports: []string{modPrefix + "/internal/swscreenshot", modPrefix + "/internal/testexcl"},
			},
		},
		{
			name: "swscreenshot_allows_stdlib_scene_swrender_and_self",
			spec: defSpec,
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/swscreenshot",
				Imports:      []string{"errors", "image", "reflect", modPrefix + "/internal/scene", modPrefix + "/internal/swrender"},
				TestImports:  []string{"testing", modPrefix + "/internal/scene"},
				XTestImports: []string{"testing", modPrefix + "/internal/swscreenshot"},
			},
		},
		{
			name:     "swscreenshot_rejects_corebridge",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swscreenshot", Imports: []string{modPrefix + "/internal/corebridge"}},
			wantFail: true,
			wantSub:  "swscreenshot uses stdlib, internal/scene and internal/swrender only",
		},
		{
			name:     "swscreenshot_test_rejects_core",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swscreenshot", TestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "swscreenshot uses stdlib, internal/scene and internal/swrender only",
		},
		{
			name:     "swscreenshot_rejects_dev",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/swscreenshot", Imports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "swscreenshot uses stdlib, internal/scene and internal/swrender only",
		},
		{
			name:     "core_default_rejects_direct_swrender",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/swrender"}},
			wantFail: true,
			wantSub:  "core must not directly or transitively depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)",
		},
		{
			name:     "core_default_rejects_transitive_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "core must not directly or transitively depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)",
		},
		{
			name:     "core_dev_tag_rejects_transitive_swrender",
			spec:     devSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/swrender"}},
			wantFail: true,
			wantSub:  "core must not directly or transitively depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)",
		},
		{
			name:     "core_test_direct_rejects_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestImports: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "core tests must not depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)",
		},
		{
			name:     "core_test_transitive_rejects_swrender",
			spec:     devSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestDeps: []string{modPrefix + "/internal/swrender"}},
			wantFail: true,
			wantSub:  "core tests must not depend on internal/swrender or internal/swscreenshot (ADR-128 Q3)",
		},
		{
			name:     "widgets_rejects_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "only dev may import internal/swscreenshot",
		},
		{
			name:     "desktop_test_rejects_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/desktop", XTestImports: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "only dev tests may import internal/swscreenshot",
		},
		{
			name:     "agentserver_rejects_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/agentserver", Imports: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "only dev may import internal/swscreenshot",
		},
		{
			name:     "corebridge_rejects_swscreenshot",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/corebridge", Imports: []string{modPrefix + "/internal/swscreenshot"}},
			wantFail: true,
			wantSub:  "only dev may import internal/swscreenshot",
		},
		{
			name:     "dev_rejects_unlisted_internal_with_updated_msg",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/dev", Imports: []string{modPrefix + "/internal/swrender"}},
			wantFail: true,
			wantSub:  "dev may only import internal/corebridge, internal/agentserver and internal/swscreenshot among ambi internals",
		},
		{
			name:     "core_adr123_rule_text_preserved",
			spec:     defSpec,
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestDeps: []string{"net/http"}},
			wantFail: true,
			wantSub:  "core tests must not depend on net/http or crypto/tls (ADR-123 §5)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if !tc.wantFail {
				if len(got) > 0 {
					t.Fatalf("expected no violations, got %+v", got)
				}
				return
			}
			if len(got) == 0 {
				t.Fatalf("expected violation containing %q, got none", tc.wantSub)
			}
			for _, v := range got {
				if strings.Contains(v.rule, tc.wantSub) {
					return
				}
			}
			t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
		})
	}
}

func TestInternalSHA256AndWebCryptoRules(t *testing.T) {
	shaPkg := modPrefix + "/internal/sha256"
	darwin := target{goos: "darwin", goarch: "arm64"}
	linux := target{goos: "linux", goarch: "amd64"}
	js := target{goos: "js", goarch: "wasm"}
	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "sha256_allows_non_crypto_stdlib_and_self_test",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   shaPkg,
				Imports:      []string{"encoding/binary", "math/bits"},
				TestImports:  []string{"crypto/sha256", "testing"},
				XTestImports: []string{shaPkg, "crypto/sha256", "testing"},
			},
		},
		{
			name:     "sha256_rejects_crypto_stdlib",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: shaPkg, Imports: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "internal/sha256 uses non-crypto standard library only",
		},
		{
			name:     "sha256_rejects_third_party",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: shaPkg, Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "internal/sha256 uses non-crypto standard library only",
		},
		{
			name:     "sha256_rejects_transitive_crypto_dep",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: shaPkg, Deps: []string{"crypto/internal/fips140"}},
			wantFail: true,
			wantSub:  "internal/sha256 must depend on non-crypto standard library only",
		},
		{
			name:     "sha256_rejects_transitive_third_party_dep",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: shaPkg, Deps: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "internal/sha256 must depend on non-crypto standard library only",
		},
		{
			name:     "text_subpkg_rejects_sha256_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/text/sub", Imports: []string{shaPkg}},
			wantFail: true,
			wantSub:  "only internal/text and internal/cmd/web-gpu-smoke may import internal/sha256",
		},
		{
			name:     "js_browser_rejects_embed_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/browser", Imports: []string{"embed"}},
			wantFail: true,
			wantSub:  "js browser and platform/web production code must not import embed",
		},
		{
			name:     "js_platform_web_rejects_embed_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", Imports: []string{"embed"}},
			wantFail: true,
			wantSub:  "js browser and platform/web production code must not import embed",
		},
		{
			name: "js_browser_allows_embed_test_import",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: gpuPkg + "/browser", TestImports: []string{"embed", "testing"}},
		},
		{
			name:     "js_core_no_gofont_rejects_crypto_sha256",
			spec:     loadSpec{target: js, tags: "ambi_web_no_gofont", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "js core default build must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name: "text_allows_internal_sha256_and_test_crypto_sha256",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/internal/text",
				Imports:     []string{shaPkg},
				TestImports: []string{"crypto/sha256", "testing"},
				TestDeps:    []string{"crypto/sha256", "crypto/internal/fips140/sha256"},
			},
		},
		{
			name: "web_gpu_smoke_allows_internal_sha256",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke",
				Imports:    []string{"fmt", shaPkg, gpuPkg, gpuPkg + "/browser"},
			},
		},
		{
			name:     "non_allowlisted_rejects_sha256_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{shaPkg}},
			wantFail: true,
			wantSub:  "only internal/text and internal/cmd/web-gpu-smoke may import internal/sha256",
		},
		{
			name:     "non_allowlisted_rejects_sha256_test_import",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/ambi-web", TestImports: []string{shaPkg}},
			wantFail: true,
			wantSub:  "only internal/text and internal/cmd/web-gpu-smoke tests may import internal/sha256",
		},
		{
			name:     "text_rejects_crypto_sha256_dep_all_platforms",
			spec:     loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/text", Deps: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "internal/text must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "text_rejects_fips140deps_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/text", Deps: []string{"crypto/internal/fips140deps/byteorder"}},
			wantFail: true,
			wantSub:  "internal/text must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_core_default_rejects_fips140only",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"crypto/internal/fips140only"}},
			wantFail: true,
			wantSub:  "js core default build must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name: "js_core_ambi_dev_allows_crypto_sha256",
			spec: loadSpec{target: js, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"crypto/sha256", "crypto/fips140"}},
		},
		{
			name: "desktop_core_allows_crypto_sha256",
			spec: loadSpec{target: darwin, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{"crypto/sha256"}},
		},
		{
			name:     "js_browser_rejects_crypto_fips140",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: gpuPkg + "/browser", Deps: []string{"crypto/fips140"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_platform_web_rejects_crypto_sha256",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", Deps: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_gpu_smoke_rejects_fips140",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-gpu-smoke", Deps: []string{"crypto/internal/fips140/sha256"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_image_smoke_rejects_crypto_sha256",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-image-smoke", Deps: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_image_smoke_rejects_fips140",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-image-smoke", Deps: []string{"crypto/internal/fips140/sha256"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_platform_smoke_rejects_fips140",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-platform-smoke", Deps: []string{"crypto/fips140"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_glyph_smoke_rejects_crypto_sha256",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Deps: []string{"crypto/sha256"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
		{
			name:     "js_web_glyph_smoke_rejects_fips140",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cmd/web-glyph-smoke", Deps: []string{"crypto/fips140"}},
			wantFail: true,
			wantSub:  "js browser/web packages must not depend on crypto/sha256 or crypto/fips140",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestLocaledataAndCLDRImportRules(t *testing.T) {
	linux := target{goos: "linux", goarch: "amd64"}
	js := target{goos: "js", goarch: "wasm"}
	android := target{goos: "android", goarch: "arm64"}

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		// localedata positive cases.
		{
			name: "localedata_allows_stdlib_and_self_xtest_linux",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/localedata",
				Imports:      []string{"slices", "strings", "time"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/localedata"},
			},
		},
		{
			name: "localedata_allows_stdlib_and_self_xtest_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/localedata",
				Imports:      []string{"slices", "strings", "time"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/localedata"},
			},
		},
		{
			name: "localedata_subpkg_allows_stdlib_and_self_tree_xtest",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/localedata/sub",
				Imports:      []string{"strings"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/localedata", modPrefix + "/internal/localedata/sub"},
			},
		},
		// localedata negative cases.
		{
			name:     "localedata_rejects_cldr_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata", Imports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_rejects_core_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_rejects_third_party_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_test_rejects_cldr",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata", TestImports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_xtest_rejects_text",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata", XTestImports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_subpkg_rejects_parent_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata/sub", Imports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_subpkg_test_rejects_parent_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata/sub", TestImports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_subpkg_rejects_cldr",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata/sub", Imports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		{
			name:     "localedata_subpkg_rejects_third_party",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/localedata/sub", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "localedata uses the standard library only",
		},
		// cldr positive cases.
		{
			name: "cldr_allows_stdlib_localedata_and_self_xtest",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/cldr",
				Imports:      []string{"slices", "strings", "time", modPrefix + "/internal/localedata"},
				TestImports:  []string{"testing", modPrefix + "/internal/localedata"},
				XTestImports: []string{"testing", modPrefix + "/internal/cldr"},
			},
		},
		{
			name: "cldr_subpkg_allows_stdlib_localedata_and_self_xtest",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/cldr/sub",
				Imports:      []string{"time", modPrefix + "/internal/localedata"},
				TestImports:  []string{"testing", modPrefix + "/internal/localedata"},
				XTestImports: []string{"testing", modPrefix + "/internal/cldr"},
			},
		},
		// cldr negative cases.
		{
			name:     "cldr_rejects_text_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr", Imports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_rejects_core_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr", Imports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_rejects_third_party_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_test_rejects_text",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr", TestImports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_xtest_rejects_text",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr", XTestImports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_subpkg_rejects_parent_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr/sub", Imports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_subpkg_test_rejects_parent_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr/sub", TestImports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		{
			name:     "cldr_subpkg_rejects_text",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/cldr/sub", Imports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "cldr uses the standard library and internal/localedata only",
		},
		// core allows localedata across targets/tags and keeps forbidding cldr.
		{
			name: "core_allows_localedata_default",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/localedata"}, Deps: []string{modPrefix + "/internal/localedata"}},
		},
		{
			name: "core_allows_localedata_ambi_dev",
			spec: loadSpec{target: linux, tags: "ambi_dev", cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/localedata"}, Deps: []string{modPrefix + "/internal/localedata"}},
		},
		{
			name: "core_allows_localedata_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/localedata"}, Deps: []string{modPrefix + "/internal/localedata"}},
		},
		{
			name: "core_allows_localedata_android",
			spec: loadSpec{target: android, cgoEnabled: "0"},
			pkg:  pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/localedata"}, Deps: []string{modPrefix + "/internal/localedata"}},
		},
		{
			name:     "core_rejects_direct_cldr",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "cldr",
		},
		{
			name:     "core_rejects_transitive_cldr",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Deps: []string{modPrefix + "/internal/cldr"}},
			wantFail: true,
			wantSub:  "cldr",
		},
		// Upper public packages reject direct and test imports of localedata.
		{
			name:     "widgets_rejects_localedata_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "cross-platform upper public packages must not import ambi internals",
		},
		{
			name:     "widgets_rejects_localedata_test_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", TestImports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "cross-platform upper public packages must not import ambi internals from tests",
		},
		{
			name:     "calendar_rejects_localedata_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/calendar", Imports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "calendar may only import internal/cldr among ambi internals",
		},
		{
			name:     "calendar_rejects_localedata_xtest_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/calendar", XTestImports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "calendar may only import internal/cldr among ambi internals from tests",
		},
		{
			name:     "dev_rejects_localedata_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/dev", Imports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "dev may only import internal/corebridge, internal/agentserver and internal/swscreenshot among ambi internals",
		},
		{
			name:     "dev_rejects_localedata_test_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/dev", TestImports: []string{modPrefix + "/internal/localedata"}},
			wantFail: true,
			wantSub:  "dev may only import internal/corebridge, internal/agentserver and internal/swscreenshot among ambi internals from tests",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestNetimageRulesProdAllowlist(t *testing.T) {
	linux := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}
	js := loadSpec{target: target{goos: "js", goarch: "wasm"}, cgoEnabled: "0"}

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "netimage_allows_stdlib_core_self_and_decoders",
			spec: linux,
			pkg: pkgInfo{
				ImportPath: modPrefix + "/netimage",
				Imports: []string{
					"context",
					"net/http",
					modPrefix + "/core",
					modPrefix + "/internal/imagepolicy",
					modPrefix + "/netimage/sub",
					"golang.org/x/image/webp",
					"golang.org/x/image/bmp",
					"golang.org/x/image/tiff",
				},
			},
		},
		{
			name: "netimage_js_allows_stdlib_core_and_decoders_without_syscall_js",
			spec: js,
			pkg: pkgInfo{
				ImportPath: modPrefix + "/netimage",
				Imports: []string{
					"net/http",
					modPrefix + "/core",
					modPrefix + "/internal/imagepolicy",
					"golang.org/x/image/webp",
					"golang.org/x/image/bmp",
					"golang.org/x/image/tiff",
				},
			},
		},
		{
			name:     "netimage_rejects_other_x_image_pkg",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{"golang.org/x/image/font"}},
			wantFail: true,
			wantSub:  "netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)",
		},
		{
			name:     "netimage_rejects_widgets",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{modPrefix + "/widgets"}},
			wantFail: true,
			wantSub:  "netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)",
		},
		{
			name:     "netimage_rejects_dev",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{modPrefix + "/dev"}},
			wantFail: true,
			wantSub:  "netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)",
		},
		{
			name:     "netimage_rejects_ambi_internal",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{modPrefix + "/internal/scene"}},
			wantFail: true,
			wantSub:  "netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)",
		},
		{
			name:     "netimage_rejects_imagepolicy_subpkg",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{modPrefix + "/internal/imagepolicy/sub"}},
			wantFail: true,
			wantSub:  "netimage may only import stdlib, core, internal/imagepolicy, netimage and x/image/(webp|bmp|tiff)",
		},
		{
			name: "imagepolicy_allows_stdlib_and_self_xtest_linux",
			spec: linux,
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/imagepolicy",
				Imports:      []string{"encoding/binary", "image/jpeg", "image/png"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/imagepolicy"},
			},
		},
		{
			name: "imagepolicy_allows_stdlib_and_self_xtest_js",
			spec: js,
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/imagepolicy",
				Imports:      []string{"encoding/binary", "image"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/imagepolicy"},
			},
		},
		{
			name:     "imagepolicy_rejects_x_image_webp",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/imagepolicy", Imports: []string{"golang.org/x/image/webp"}},
			wantFail: true,
			wantSub:  "imagepolicy uses the standard library only",
		},
		{
			name:     "imagepolicy_test_rejects_x_image_webp",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/imagepolicy", TestImports: []string{"golang.org/x/image/webp"}},
			wantFail: true,
			wantSub:  "imagepolicy uses the standard library only",
		},
		{
			name:     "imagepolicy_xtest_rejects_core",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/imagepolicy", XTestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "imagepolicy uses the standard library only",
		},
		{
			name:     "theme_rejects_imagepolicy",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/theme", Imports: []string{modPrefix + "/internal/imagepolicy"}},
			wantFail: true,
			wantSub:  "theme may only import internal/themecalc among ambi internals",
		},
		{
			name:     "platform_web_js_rejects_imagepolicy_import",
			spec:     js,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", Imports: []string{modPrefix + "/internal/imagepolicy"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "platform_web_js_rejects_imagepolicy_test_import",
			spec:     js,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", TestImports: []string{modPrefix + "/internal/imagepolicy"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "platform_web_js_rejects_imagepolicy_xtest_import",
			spec:     js,
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/web", XTestImports: []string{modPrefix + "/internal/imagepolicy"}},
			wantFail: true,
			wantSub:  "web platform uses stdlib",
		},
		{
			name:     "netimage_js_rejects_syscall_js",
			spec:     js,
			pkg:      pkgInfo{ImportPath: modPrefix + "/netimage", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "syscall/js",
		},
		// Regression: theme and collections keep their stricter allowlist unchanged.
		{
			name: "theme_allows_stdlib_core_and_self",
			spec: linux,
			pkg: pkgInfo{
				ImportPath: modPrefix + "/theme",
				Imports:    []string{"strings", modPrefix + "/core", modPrefix + "/theme/tokens"},
			},
		},
		{
			name:     "theme_rejects_x_image_webp",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/theme", Imports: []string{"golang.org/x/image/webp"}},
			wantFail: true,
			wantSub:  "theme may only import stdlib, core, internal/themecalc and theme packages",
		},
		{
			name: "collections_allows_stdlib_core_and_self",
			spec: linux,
			pkg: pkgInfo{
				ImportPath: modPrefix + "/collections",
				Imports:    []string{"slices", modPrefix + "/core", modPrefix + "/collections/sub"},
			},
		},
		{
			name:     "collections_rejects_x_image_tiff",
			spec:     linux,
			pkg:      pkgInfo{ImportPath: modPrefix + "/collections", Imports: []string{"golang.org/x/image/tiff"}},
			wantFail: true,
			wantSub:  "collections may only import stdlib, core and collections packages",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestNetimageRulesTestAndXTestAllowlist(t *testing.T) {
	linux := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}

	cases := []struct {
		name     string
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "internal_test_allows_prod_deps_and_testexcl",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/netimage",
				TestGoFiles: []string{"decode_internal_test.go"},
				TestImports: []string{
					"testing",
					modPrefix + "/core",
					modPrefix + "/internal/imagepolicy",
					modPrefix + "/netimage",
					"golang.org/x/image/webp",
					"golang.org/x/image/bmp",
					"golang.org/x/image/tiff",
					modPrefix + "/internal/testexcl",
				},
			},
		},
		{
			name: "internal_test_rejects_dev",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/netimage",
				TestGoFiles: []string{"decode_internal_test.go"},
				TestImports: []string{"testing", modPrefix + "/dev"},
			},
			wantFail: true,
			wantSub:  "netimage internal tests may only import stdlib, core, internal/imagepolicy, netimage, x/image/(webp|bmp|tiff) and internal/testexcl",
		},
		{
			name: "internal_test_rejects_other_x_image",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/netimage",
				TestGoFiles: []string{"decode_internal_test.go"},
				TestImports: []string{"testing", "golang.org/x/image/font"},
			},
			wantFail: true,
			wantSub:  "netimage internal tests may only import stdlib, core, internal/imagepolicy, netimage, x/image/(webp|bmp|tiff) and internal/testexcl",
		},
		{
			name: "internal_test_rejects_non_d2q5_filename",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/netimage",
				TestGoFiles: []string{"loader_test.go"},
				TestImports: []string{"testing"},
			},
			wantFail: true,
			wantSub:  "D2-Q5",
		},
		{
			name: "external_test_allows_prod_deps_dev_and_testexcl",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/netimage",
				XTestImports: []string{
					"testing",
					modPrefix + "/core",
					modPrefix + "/internal/imagepolicy",
					modPrefix + "/netimage",
					modPrefix + "/dev",
					"golang.org/x/image/webp",
					"golang.org/x/image/bmp",
					"golang.org/x/image/tiff",
					modPrefix + "/internal/testexcl",
				},
			},
		},
		{
			name: "external_test_rejects_widgets",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/netimage",
				XTestImports: []string{"testing", modPrefix + "/widgets"},
			},
			wantFail: true,
			wantSub:  "netimage external tests may only import stdlib, core, internal/imagepolicy, netimage, dev, x/image/(webp|bmp|tiff) and internal/testexcl",
		},
		{
			name: "external_test_rejects_x_image_font",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/netimage",
				XTestImports: []string{"testing", "golang.org/x/image/font"},
			},
			wantFail: true,
			wantSub:  "netimage external tests may only import stdlib, core, internal/imagepolicy, netimage, dev, x/image/(webp|bmp|tiff) and internal/testexcl",
		},
		{
			name: "external_test_rejects_ambi_internal",
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/netimage",
				XTestImports: []string{"testing", modPrefix + "/internal/scene"},
			},
			wantFail: true,
			wantSub:  "netimage external tests may only import stdlib, core, internal/imagepolicy, netimage, dev, x/image/(webp|bmp|tiff) and internal/testexcl",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: linux, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestWidgetsWhitelistNoReflectAndExternalTestLock(t *testing.T) {
	linux := loadSpec{target: target{goos: "linux", goarch: "amd64"}, cgoEnabled: "0"}

	cases := []struct {
		name     string
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "allow_stdlib_core_and_widgets",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets",
				Imports:    []string{"errors", "fmt", "math", modPrefix + "/core", modPrefix + "/widgets/sub"},
			},
		},
		{
			name: "reject_theme_import",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets",
				Imports:    []string{modPrefix + "/theme"},
			},
			wantFail: true,
			wantSub:  "widgets must not import theme",
		},
		{
			name: "reject_other_layer_import",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets",
				Imports:    []string{modPrefix + "/collections"},
			},
			wantFail: true,
			wantSub:  "widgets may only import stdlib, core and widgets packages",
		},
		{
			name: "reject_reflect_in_production",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets",
				Imports:    []string{"reflect", modPrefix + "/core"},
			},
			wantFail: true,
			wantSub:  "widgets production packages must not import reflect",
		},
		{
			name: "reject_reflect_in_private_subpackage",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets/internal/helper",
				Imports:    []string{"reflect"},
			},
			wantFail: true,
			wantSub:  "widgets production packages must not import reflect",
		},
		{
			name: "reject_public_in_package_test_even_with_internal_suffix",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/widgets",
				TestGoFiles: []string{"button_internal_test.go"},
			},
			wantFail: true,
			wantSub:  "widgets public packages must use external package widgets_test tests",
		},
		{
			name: "allow_private_subpackage_internal_non_dev_test",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/widgets/internal/helper",
				TestGoFiles: []string{"helper_test.go"},
				TestImports: []string{"testing"},
			},
		},
		{
			name: "reject_private_subpackage_internal_dev_test",
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/widgets/internal/helper",
				TestGoFiles: []string{"helper_test.go"},
				TestImports: []string{modPrefix + "/dev"},
			},
			wantFail: true,
			wantSub:  "must not import ambi/dev",
		},
		{
			name: "allow_xtest_dev_theme_reflect_and_testexcl",
			pkg: pkgInfo{
				ImportPath: modPrefix + "/widgets",
				Imports:    []string{"errors", modPrefix + "/core"},
				XTestImports: []string{
					"reflect",
					"testing",
					modPrefix + "/core",
					modPrefix + "/dev",
					modPrefix + "/theme",
					modPrefix + "/widgets",
					modPrefix + "/internal/testexcl",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: linux, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestWebGlyphRules(t *testing.T) {
	linux := target{goos: "linux", goarch: "amd64"}
	js := target{goos: "js", goarch: "wasm"}
	darwin := target{goos: "darwin", goarch: "arm64"}
	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "webglyph_allows_stdlib_and_self_xtest_linux",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/webglyph",
				Imports:      []string{"math"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", modPrefix + "/internal/webglyph"},
			},
		},
		{
			name: "webglyph_allows_stdlib_on_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/internal/webglyph",
				Imports:     []string{"math"},
				TestImports: []string{"testing"},
			},
		},
		{
			name:     "webglyph_rejects_syscall_js_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", Imports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web on js/wasm may import syscall/js",
		},
		{
			name:     "webglyph_rejects_syscall_js_test_on_js",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", TestImports: []string{"syscall/js"}},
			wantFail: true,
			wantSub:  "only gpu/browser and internal/platform/web tests on js/wasm may import syscall/js",
		},
		{
			name:     "webglyph_rejects_text_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", Imports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "webglyph uses the standard library only",
		},
		{
			name:     "webglyph_rejects_platform_import",
			spec:     loadSpec{target: js, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "webglyph uses the standard library only",
		},
		{
			name:     "webglyph_rejects_third_party_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "webglyph uses the standard library only",
		},
		{
			name:     "webglyph_xtest_rejects_text",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/webglyph", XTestImports: []string{modPrefix + "/internal/text"}},
			wantFail: true,
			wantSub:  "webglyph uses the standard library only",
		},
		{
			name: "platform_web_allows_webglyph_on_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   modPrefix + "/internal/platform/web",
				Imports:      []string{"syscall/js", modPrefix + "/internal/platform", modPrefix + "/internal/webglyph"},
				XTestImports: []string{"testing", modPrefix + "/internal/webglyph"},
			},
		},
		{
			name: "platform_web_allows_webglyph_on_host",
			spec: loadSpec{target: darwin, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/platform/web",
				Imports:    []string{modPrefix + "/internal/platform", modPrefix + "/internal/webglyph"},
			},
		},
		{
			name: "text_allows_webglyph_on_js",
			spec: loadSpec{target: js, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/text",
				Imports:    []string{modPrefix + "/internal/webglyph"},
			},
		},
		{
			name:     "widgets_rejects_webglyph_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/widgets", Imports: []string{modPrefix + "/internal/webglyph"}},
			wantFail: true,
			wantSub:  "cross-platform upper public packages must not import ambi internals",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}

func TestIdleprobeImportRules(t *testing.T) {
	darwin := target{goos: "darwin", goarch: "arm64"}
	linux := target{goos: "linux", goarch: "amd64"}
	win := target{goos: "windows", goarch: "amd64"}
	idlePkg := modPrefix + "/internal/idleprobe"

	cases := []struct {
		name     string
		spec     loadSpec
		pkg      pkgInfo
		wantFail bool
		wantSub  string
	}{
		{
			name: "idleprobe_stdlib_and_self_xtest_allowed",
			spec: loadSpec{target: linux, cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:   idlePkg,
				Imports:      []string{"errors", "runtime", "sync", "sync/atomic"},
				TestImports:  []string{"testing"},
				XTestImports: []string{"testing", idlePkg},
			},
		},
		{
			name:     "idleprobe_rejects_ambi_internal_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: idlePkg, Imports: []string{modPrefix + "/internal/platform"}},
			wantFail: true,
			wantSub:  "internal/idleprobe uses the standard library only",
		},
		{
			name:     "idleprobe_rejects_third_party_import",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: idlePkg, Imports: []string{"golang.org/x/sys/unix"}},
			wantFail: true,
			wantSub:  "internal/idleprobe uses the standard library only",
		},
		{
			name:     "idleprobe_xtest_rejects_non_self",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: idlePkg, XTestImports: []string{modPrefix + "/core"}},
			wantFail: true,
			wantSub:  "internal/idleprobe uses the standard library only",
		},
		{
			name: "core_allows_idleprobe_under_ambi_metrics",
			spec: loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath:  modPrefix + "/core",
				Imports:     []string{idlePkg},
				TestImports: []string{idlePkg},
			},
		},
		{
			name: "core_allows_idleprobe_under_compound_metal_metrics_tags",
			spec: loadSpec{target: darwin, tags: "ambi_metrics,ambi_metal_native", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/core",
				Imports:    []string{idlePkg},
			},
		},
		{
			name: "core_allows_idleprobe_under_compound_d3d11_metrics_tags",
			spec: loadSpec{target: win, tags: "ambi_metrics,ambi_d3d11_native", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/core",
				Imports:    []string{idlePkg},
			},
		},
		{
			name: "idleprobe_fixture_allows_idleprobe_under_ambi_metrics",
			spec: loadSpec{target: darwin, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/e2e/testdata/idleprobe",
				Imports:    []string{modPrefix + "/core", idlePkg},
			},
		},
		{
			name: "idlecheck_allows_idleprobe_under_ambi_metrics",
			spec: loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg: pkgInfo{
				ImportPath: modPrefix + "/internal/cmd/idlecheck",
				Imports:    []string{idlePkg},
			},
		},
		{
			name:     "core_default_build_rejects_idleprobe",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", Imports: []string{idlePkg}},
			wantFail: true,
			wantSub:  "only core, e2e/testdata/idleprobe and internal/cmd/idlecheck under ambi_metrics may import internal/idleprobe",
		},
		{
			name:     "core_default_build_test_rejects_idleprobe",
			spec:     loadSpec{target: linux, cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/core", TestImports: []string{idlePkg}},
			wantFail: true,
			wantSub:  "from tests",
		},
		{
			name:     "dev_under_ambi_metrics_rejects_idleprobe",
			spec:     loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/dev", Imports: []string{idlePkg}},
			wantFail: true,
			wantSub:  "only core, e2e/testdata/idleprobe and internal/cmd/idlecheck under ambi_metrics may import internal/idleprobe",
		},
		{
			name:     "platform_under_ambi_metrics_rejects_idleprobe",
			spec:     loadSpec{target: linux, tags: "ambi_metrics", cgoEnabled: "0"},
			pkg:      pkgInfo{ImportPath: modPrefix + "/internal/platform/darwin", Imports: []string{idlePkg}},
			wantFail: true,
			wantSub:  "only core, e2e/testdata/idleprobe and internal/cmd/idlecheck under ambi_metrics may import internal/idleprobe",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkLoadedSet(loadedSet{spec: tc.spec, pkgs: []pkgInfo{tc.pkg}})
			if tc.wantFail {
				for _, v := range got {
					if strings.Contains(v.rule, tc.wantSub) {
						return
					}
				}
				t.Fatalf("violations %+v did not contain %q", got, tc.wantSub)
			}
			if len(got) > 0 {
				t.Fatalf("expected no violations, got %+v", got)
			}
		})
	}
}
