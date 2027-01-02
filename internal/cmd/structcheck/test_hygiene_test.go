//go:build !js

package main

import (
	"strings"
	"testing"
)

func TestMatchProcessTestFilename(t *testing.T) {
	blocked := []string{
		"core/editable_controlled_r7_test.go",
		"core/virtual_scroll_d4720_test.go",
		"core/virtual_scroll_r8_closure_test.go",
		"core/virtual_scroll_route3_test.go",
		"core/regression_r1_test.go",
		"core/editable_ime_closure_test.go",
		"core/editable_ime_converge_test.go",
		"core/core_pre_1_test.go",
		"dev/m1_6c_2_test.go",
		"internal/platform/win32/gui_uia_stage2b1_windows_test.go",
		"internal/platform/linuxwpe/stage3_mock_linux_test.go",
		"internal/scene/boundary_regression_test.go",
		"core/adr095_test.go",
		"core/scroll_phase3b_test.go",
		"core/layout_round2_test.go",
		"core/focus_wave4_test.go",
	}
	for _, p := range blocked {
		if _, hit := matchProcessTestFilename(p); !hit {
			t.Errorf("expected process filename %q to be blocked", p)
		}
	}

	allowed := []string{
		"core/virtual_scroll_budgets_test.go",
		"core/paint_phase_test.go",
		"core/effect_25d_test.go",
		"internal/gpu/d3d11_windows_test.go",
		"internal/gpu/r8_mask_test.go",
		"internal/paint/r8_texture_format_test.go",
		"core/gui_real_window_smoke_test.go",
		"internal/gpu/gpu_smoke_darwin_test.go",
		"core/preferences_test.go",
		"core/preedit_test.go",
		"core/test_harness_test.go",
		"core/test_fakes_test.go",
		"core/scroll_alloc_test.go",
		"internal/platform/darwin/lifecycle_hardening_darwin_test.go",
	}
	for _, p := range allowed {
		if reason, hit := matchProcessTestFilename(p); hit {
			t.Errorf("expected behavior filename %q to pass, got %s", p, reason)
		}
	}
}

func TestMatchProcessTestFuncAndSubtestNames(t *testing.T) {
	blockedFuncs := []string{
		"TestTabsR8CloseSelectedStyle",
		"TestReadOnlySelectionR1Regressions",
		"TestReadOnlySelectionFinalZeroingRegressions",
		"TestVirtualScrollD4720Teardown",
		"TestADR125YearBounds",
		"TestWin32UIANativeStage2AEndToEnd",
		"TestVirtualScrollR4FinalClosureP1AndP2",
		"TestWaylandGeometryRound2Fixes",
		"TestReplayIntentCoalescingAndP0_07",
		"TestLocalePatchSmellGuard",
		"TestVirtualScrollRoute3Recovery",
		"TestOperationUserSpaceEpsAndExactRectR5",
	}
	for _, name := range blockedFuncs {
		if _, hit := matchProcessTestFuncName(name); !hit {
			t.Errorf("expected process func name %q to be blocked", name)
		}
	}

	allowedFuncs := []string{
		"TestVirtualScrollWindowMath",
		"TestDisplayP3ColorSpaceConversion",
		"TestR8TextureMaskUpload",
		"TestA8R8MaskAtlas",
		"TestD3D11QuadOffscreen",
		"TestScrollUTF8Boundaries",
		"TestStyleTransitionPhase2Restart",
		"TestOverlay25DTransform",
		"TestPointerHitTest",
	}
	for _, name := range allowedFuncs {
		if reason, hit := matchProcessTestFuncName(name); hit {
			t.Errorf("expected behavior func name %q to pass, got %s", name, reason)
		}
	}

	blockedSubs := []string{
		"U_P1_patch_smell_1_headless_seed",
		"P1_2_ChordedAndLinkPromo",
		"r1_p0_2_mid_fixed_divider",
		"r4_reopen_drag_large",
		"scroll_r3_closure",
		"d4666_cx_dispatch_direct_return",
		"D4721_ParagraphAroundTripleClick",
		"turn_budget_64_vs_65_and_stage3_wake",
		"M14f25D_scale_clip",
		"round2_sync_edge",
		"adr095_hover_skip",
	}
	for _, name := range blockedSubs {
		if _, hit := matchProcessSubtestName(name); !hit {
			t.Errorf("expected process subtest name %q to be blocked", name)
		}
	}

	allowedSubs := []string{
		"empty_clears",
		"single/press_scroll/frame_ends_override",
		"p0_to_p1_bezier_segment",
		"r1_radius",
		"r1_to_r2_transition",
		"r8_mask_upload",
		"display_p3_linear",
		"utf8_multibyte_boundary",
		"nested=true",
	}
	for _, name := range allowedSubs {
		if reason, hit := matchProcessSubtestName(name); hit {
			t.Errorf("expected behavior subtest name %q to pass, got %s", name, reason)
		}
	}
}

func TestIncrementalTestHygieneRatchet(t *testing.T) {
	t.Run("existing process file modified cleanly passes while new process additions fail", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1Regressions(t *testing.T) {
	t.Run("r1_p1_1_existing", func(t *testing.T) {})
}
`,
		})

		// Editing an existing legacy process file with clean new behavior test passes (no retroactive failure).
		repo.writeFile("p/legacy_r1_test.go", `package p

import "testing"

func TestLegacyR1Regressions(t *testing.T) {
	t.Run("r1_p1_1_existing", func(t *testing.T) {})
	t.Run("scroll_preserves_anchor", func(t *testing.T) {})
}

func TestScrollPreservesAnchor(t *testing.T) {}
`)
		code, stdout, stderr := repo.runCLI("--base-rev", repo.base)
		if code != 0 {
			t.Fatalf("clean edit to legacy process file failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
		}

		// Adding a new process-named test function and subtest fails T2 without re-flagging legacy symbols.
		repo.writeFile("p/legacy_r1_test.go", `package p

import "testing"

func TestLegacyR1Regressions(t *testing.T) {
	t.Run("r1_p1_1_existing", func(t *testing.T) {})
	t.Run("U_P1_patch_smell_1_new", func(t *testing.T) {})
}

func TestNewR2Regressions(t *testing.T) {}
`)
		code, stdout, stderr = repo.runCLI("--base-rev", repo.base)
		if code == 0 {
			t.Fatalf("expected T2 failure for new process test func and subtest, got pass:\n%s", stdout)
		}
		if stderr != "" {
			t.Fatalf("unexpected stderr: %s", stderr)
		}
		if !strings.Contains(stdout, "T2-func") || !strings.Contains(stdout, "TestNewR2Regressions") {
			t.Fatalf("expected T2-func for TestNewR2Regressions, got:\n%s", stdout)
		}
		if !strings.Contains(stdout, "T2-subtest") || !strings.Contains(stdout, "U_P1_patch_smell_1_new") {
			t.Fatalf("expected T2-subtest for U_P1_patch_smell_1_new, got:\n%s", stdout)
		}
		if strings.Contains(stdout, "TestLegacyR1Regressions\t") || strings.Contains(stdout, "r1_p1_1_existing") || strings.Contains(stdout, "T1-filename") {
			t.Fatalf("legacy pre-existing symbols/filename must not be flagged:\n%s", stdout)
		}
	})

	t.Run("new or renamed process filename blocked while renaming to behavior domain passes", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": "package p\nimport \"testing\"\nfunc TestLegacyR1Case(t *testing.T) {}\n",
		})

		// Renaming legacy_r1_test.go to a behavior name passes T1 and does not re-flag preserved TestLegacyR1Case.
		repo.git("mv", "p/legacy_r1_test.go", "p/scroll_behavior_test.go")
		code, stdout, stderr := repo.runCLI("--base-rev", repo.base)
		if code != 0 {
			t.Fatalf("renaming to behavior filename failed (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
		}

		// Adding a brand new process-named file triggers T1.
		repo.writeFile("p/virtual_scroll_d4720_test.go", "package p\nimport \"testing\"\nfunc TestWindowMath(t *testing.T) {}\n")
		code, stdout, _ = repo.runCLI("--base-rev", repo.base)
		if code == 0 || !strings.Contains(stdout, "T1-filename") || !strings.Contains(stdout, "virtual_scroll_d4720_test.go") {
			t.Fatalf("expected T1-filename failure for new d4720 test file, code=%d stdout=%s", code, stdout)
		}
	})

	t.Run("T3 warns on duplicate harness wrapper and large fake without failing exit code", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/test_harness_test.go": "package p\nimport \"testing\"\nfunc newTestCore(t testing.TB) { _ = t }\n",
			"p/test_fakes_test.go":   "package p\ntype spyFileHandle struct{}\n",
			"p/existing_test.go": `package p

import "testing"

type existingBridge struct{}
func (existingBridge) NewHeadless() {}
var corebridge existingBridge

func existingWrapper(t testing.TB) { corebridge.NewHeadless() }

type existingFake[T any] struct{}
func (*existingFake[T]) M1() {}
func (*existingFake[T]) M2() {}
func (*existingFake[T]) M3() {}
func (*existingFake[T]) M4() {}
func (*existingFake[T]) M5() {}
func (*existingFake[T]) M6() {}
`,
		})

		repo.writeFile("p/existing_test.go", `package p

import "testing"

type existingBridge struct{}
func (existingBridge) NewHeadless() {}
var corebridge existingBridge

func existingWrapper(t testing.TB) { corebridge.NewHeadless() }
func newBridgeWrapper(t testing.TB) { corebridge.NewHeadless() }

type existingFake[T any] struct{}
func (*existingFake[T]) M1() {}
func (*existingFake[T]) M2() {}
func (*existingFake[T]) M3() {}
func (*existingFake[T]) M4() {}
func (*existingFake[T]) M5() {}
func (*existingFake[T]) M6() {}

type genericBigFake[K comparable, V any] struct{}
func (*genericBigFake[K, V]) M1() {}
func (*genericBigFake[K, V]) M2() {}
func (*genericBigFake[K, V]) M3() {}
func (*genericBigFake[K, V]) M4() {}
func (*genericBigFake[K, V]) M5() {}
func (*genericBigFake[K, V]) M6() {}
`)

		repo.writeFile("p/feature_test.go", `package p

import "testing"

func newHeadlessCore() {}

func newFeatureHeadless(t *testing.T) {
	t.Helper()
	newHeadlessCore()
}

type localBigFake struct{}
func (*localBigFake) M1() {}
func (*localBigFake) M2() {}
func (*localBigFake) M3() {}
func (*localBigFake) M4() {}
func (*localBigFake) M5() {}
func (*localBigFake) M6() {}

func TestFeatureBehavior(t *testing.T) {
	newFeatureHeadless(t)
	_ = &localBigFake{}
}
`)
		code, stdout, stderr := repo.runCLI("--base-rev", repo.base)
		if code != 0 {
			t.Fatalf("T3 warnings must not fail exit code (got %d): stdout=%s stderr=%s", code, stdout, stderr)
		}
		for _, want := range []string{"T3-harness", "newFeatureHeadless", "newBridgeWrapper", "T3-fake", "localBigFake", "genericBigFake", "4 warning(s), 0 failure(s)"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("expected %q in stdout:\n%s", want, stdout)
			}
		}
		if strings.Contains(stdout, "existingWrapper") || strings.Contains(stdout, "existingFake") {
			t.Fatalf("pre-existing wrapper/fake must not warn:\n%s", stdout)
		}
	})

	t.Run("generated test files and testdata are skipped", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/keep.go": "package p\n",
		})
		repo.writeFile("p/testdata/bad_r9_test.go", "package p\nimport \"testing\"\nfunc TestR9Regressions(t *testing.T) {}\n")
		repo.writeFile("p/gen_r9_test.go", "// Code generated by tool. DO NOT EDIT.\npackage p\nimport \"testing\"\nfunc TestR9Regressions(t *testing.T) {}\n")
		code, stdout, stderr := repo.runCLI("--base-rev", repo.base)
		if code != 0 {
			t.Fatalf("testdata and generated test files must be skipped (code=%d): stdout=%s stderr=%s", code, stdout, stderr)
		}
	})
}
