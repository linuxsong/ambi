package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMatchProcessTestFilename(t *testing.T) {
	blocked := []string{
		"core/regression_r1_test.go",
		"core/virtual_scroll_r8_closure_test.go",
		"core/virtual_scroll_d4720_test.go",
		"core/virtual_scroll_d_4720_test.go",
		"core/d4720_smoke_test.go",
		"core/virtual_scroll_r1_smoke_test.go",
		"core/editable_ime_converge_test.go",
		"core/virtual_scroll_route3_test.go",
		"core/virtual_scroll_phase3b_test.go",
		"core/core_pre_2b_test.go",
		"dev/m1_6c_2_test.go",
		"internal/platform/win32/gui_uia_native_stage2a_windows_test.go",
		"core/adr125_clip_test.go",
		"core/adr_125_clip_test.go",
		"core/scroll_round2_test.go",
		"core/overlay_wave4_test.go",
		"core/focus_regression_test.go",
	}
	for _, p := range blocked {
		if _, hit := matchProcessTestFilename(p); !hit {
			t.Errorf("matchProcessTestFilename(%q) = false, want blocked", p)
		}
	}

	allowed := []string{
		"core/scroll_test.go",
		"core/scroll_alloc_test.go",
		"core/test_harness_test.go",
		"core/test_fakes_test.go",
		"core/paint_phase_test.go",
		"core/paint_phase2_test.go",
		"core/circle_r1_radius_test.go",
		"core/gui_real_window_smoke_test.go",
		"internal/gpu/gpu_smoke_darwin_test.go",
		"internal/gpu/r8_mask_upload_test.go",
		"internal/gpu/glyph_atlas_r8_test.go",
		"internal/gpu/display_p3_gamut_test.go",
		"core/not_a_test.go",
		"core/testdata/virtual_scroll_r1_test.go",
	}
	for _, p := range allowed {
		if hasPathSegment(p, "testdata") {
			if isCandidateGoFile(p, nil) {
				t.Errorf("isCandidateGoFile(%q) = true, want false for testdata", p)
			}
			continue
		}
		if reason, hit := matchProcessTestFilename(p); hit {
			t.Errorf("matchProcessTestFilename(%q) = (%q, true), want allowed", p, reason)
		}
	}
}

func TestMatchProcessTestFuncAndSubtestNames(t *testing.T) {
	blockedFuncs := []string{
		"TestOverlayR1Regressions",
		"TestVirtualScrollD4720Fallback",
		"TestVirtualScrollD_4720Fallback",
		"TestVirtualScrollPhase3bRollback",
		"TestVirtualScrollR4FinalClosureP1AndP2",
		"TestPinnedRowDeepClosure_P0_1",
		"TestScrollClosure",
		"TestVirtualScrollConverge",
		"TestScrollRegression",
		"TestSplitViewStage2BKeyboard",
		"TestScrollRound3Focus",
		"TestVirtualScrollRoute3Recovery",
		"TestM1_4cScrollbarLifecycle",
		"TestADR125ClipBounds",
		"TestReplayIntentCoalescingAndP0_07",
		"TestScrollPatchSmellGuard",
	}
	for _, fn := range blockedFuncs {
		if _, hit := matchProcessTestFuncName(fn); !hit {
			t.Errorf("matchProcessTestFuncName(%q) = false, want blocked", fn)
		}
	}

	allowedFuncs := []string{
		"TestScrollWheelZeroAllocs",
		"TestGlyphAtlasR8MaskUpload",
		"TestDisplayP3ColorConversion",
		"TestBezierP0P1P2P3",
		"TestBezierP0ToP1",
		"TestCircleR1Radius",
		"TestMatrixM4x4Multiply",
		"TestStyleTransitionPhase2Restart",
		"TestOverlayModalDismissOnEscape",
		"TestPackageVarClosureAnalysis",
		"TestRadioGroupFreshClosureValueSafetyRovingAndActions",
		"TestControlledStrictInputFilterFocusOnOpenConverges",
		"TestIMENativeWindowOpFollowsOutermostConvergence",
		"TestUTF8BoundaryTrim",
		"Test",
	}
	for _, fn := range allowedFuncs {
		if reason, hit := matchProcessTestFuncName(fn); hit {
			t.Errorf("matchProcessTestFuncName(%q) = (%q, true), want allowed", fn, reason)
		}
	}

	blockedSubtests := []string{
		"R1_P0_03_focus_restore",
		"U_P1_patch_smell_1_menu_bar",
		"U_P1_overflow",
		"R_P0_crash",
		"R_P1_overflow",
		"P1_2_scroll_sync",
		"r1_focus_cleanup",
		"r1_to_r2_transition",
		"r3_row_leave_cleanup",
		"r3_2d_clip",
		"scroll_r1_fixed",
		"scroll_r2",
		"route3_recovery",
		"wave4_sync",
		"m1_4c_scrollbar",
		"D4720_fallback_restart",
		"ADR-125_clip_bounds",
		"stage2a_focus_trap",
		"phase3b_rollback",
		"round3_dead_node_check",
		"M1a_overlay_clip",
		"patch_smell_cleanup",
	}
	for _, sub := range blockedSubtests {
		if _, hit := matchProcessSubtestName(sub); !hit {
			t.Errorf("matchProcessSubtestName(%q) = false, want blocked", sub)
		}
	}

	allowedSubtests := []string{
		"wheel_sub_row_zero_allocs",
		"modal_escape_dismisses_topmost",
		"r8_mask_upload_stride",
		"p0_to_p1_bezier_segment",
		"r1_radius",
		"M4x4_identity",
		"M3x3",
		"M2d_transform",
		"phase2_restart",
		"display_p3_gamut",
		"utf8_multibyte_boundary",
		"empty_root_frame",
	}
	for _, sub := range allowedSubtests {
		if reason, hit := matchProcessSubtestName(sub); hit {
			t.Errorf("matchProcessSubtestName(%q) = (%q, true), want allowed", sub, reason)
		}
	}
}

func TestIncrementalTestHygieneRatchet(t *testing.T) {
	t.Run("modifying legacy process file does not fail existing process symbols", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1Regressions(t *testing.T) {
	t.Run("R1_P0_1_existing_case", func(t *testing.T) {})
}
`,
		})
		repo.writeFile("p/legacy_r1_test.go", `package p

import "testing"

func TestLegacyR1Regressions(t *testing.T) {
	t.Run("R1_P0_1_existing_case", func(t *testing.T) {})
	t.Run("focus_restores_after_modal_dismiss", func(t *testing.T) {})
}

func TestModalDismissRestoresFocus(t *testing.T) {}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("legacy file modification with clean additions failed: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "scanned 0 production file(s), 1 test file(s)") ||
			!strings.Contains(stdout, "0 production + 1 test file(s) scanned") {
			t.Fatalf("expected test scan summary for test-only clean diff, got:\n%s", stdout)
		}
	})

	t.Run("adding process filename or process func or subtest fails", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/scroll_test.go": `package p

import "testing"

func TestScrollBase(t *testing.T) {}
`,
		})
		repo.writeFile("p/scroll_r2_test.go", `package p

import "testing"

func TestScrollD4720Behavior(t *testing.T) {
	t.Run("U_P1_patch_smell_1_scroll", func(t *testing.T) {})
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 {
			t.Fatalf("expected failure code 1, got %d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		for _, want := range []string{"T1-filename", "T2-func", "T2-subtest", "3 failure(s)"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("moving legacy func across files and renaming func with unchanged subtest do not trigger", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1MoveMe(t *testing.T) {
	t.Run("R1_P0_1_moved_case", func(t *testing.T) {})
}

func TestLegacyR1RenameMe(t *testing.T) {
	t.Run("r1_existing_subtest", func(t *testing.T) {})
}
`,
		})
		repo.writeFile("p/legacy_r1_test.go", `package p

import "testing"

func TestRenamedBehavior(t *testing.T) {
	t.Run("r1_existing_subtest", func(t *testing.T) {})
}
`)
		repo.writeFile("p/scroll_behavior_test.go", `package p

import "testing"

func TestLegacyR1MoveMe(t *testing.T) {
	t.Run("R1_P0_1_moved_case", func(t *testing.T) {})
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("moving/renaming legacy tests should not fail: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("renaming testdata file into governed package enforces T2", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/testdata/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1FromTestdata(t *testing.T) {
	t.Run("r1_p0_1_from_testdata", func(t *testing.T) {})
}
`,
		})
		repo.git("mv", "p/testdata/legacy_r1_test.go", "p/scroll_behavior_test.go")
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 {
			t.Fatalf("expected failure when promoting testdata file with process names, got %d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		for _, want := range []string{"T2-func", "T2-subtest"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("non-testing Run receiver ignored while helper t.Run enforced", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/scroll_test.go": `package p

import "testing"

func TestScrollBase(t *testing.T) {}
`,
		})
		repo.writeFile("p/scroll_test.go", `package p

import "testing"

type fakeRunner struct{}

func (fakeRunner) Run(name string, a, b int) {}
func (fakeRunner) Run2(name string, fn func()) {}

func helperMatrix(t *testing.T) {
	t.Run("U_P1_overflow", func(sub *testing.T) {
		sub.Run("r2_nested_bug", func(inner *testing.T) {})
	})
}

func TestScrollBase(t *testing.T) {
	var r fakeRunner
	r.Run("D4720_not_subtest", 1, 2)
	r.Run2("R1_P0_1_not_subtest", func() {})
	helperMatrix(t)
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 {
			t.Fatalf("expected helper t.Run failure, got code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, "D4720_not_subtest") || strings.Contains(stdout, "R1_P0_1_not_subtest") {
			t.Errorf("non-testing Run receiver should not be flagged:\n%s", stdout)
		}
		for _, want := range []string{"helperMatrix/U_P1_overflow", "helperMatrix/r2_nested_bug"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing helper subtest %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("renaming clean file to process filename triggers T1", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/scroll_behavior_test.go": `package p

import "testing"

func TestScrollBehavior(t *testing.T) {}
`,
		})
		repo.git("mv", "p/scroll_behavior_test.go", "p/scroll_r3_test.go")
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "T1-filename") {
			t.Fatalf("expected T1-filename failure on rename, got code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("T3 warns for private harness wrappers and large fakes in same package only", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/test_harness_test.go": `package p

import "testing"

func newTestCore(tb testing.TB) {}
`,
			"p/test_fakes_test.go": `package p

type sharedFake struct{}
`,
			"p/existing_test.go": `package p

import "testing"

func newExistingHeadless(t *testing.T) { newHeadlessCore() }
func newHeadlessCore() {}
`,
		})
		repo.writeFile("p/new_feature_test.go", `package p

import (
	"testing"

	cb "github.com/linuxsong/ambi/internal/corebridge"
)

type fakeOther struct{}

func (fakeOther) NewHeadless() {}

func newDupHeadless(t *testing.T) {
	newHeadlessCore()
}

func newDupBridgeHeadless(tb testing.TB) {
	cb.NewHeadless()
}

func ExportedHelper(t *testing.T) {
	newHeadlessCore()
}

func newBenchHelper(b *testing.B) {
	newHeadlessCore()
}

func newNonBridgeHelper(t *testing.T) {
	var o fakeOther
	o.NewHeadless()
}

func newClosureOnlyHelper(t *testing.T) {
	_ = func() { newHeadlessCore() }
}

type bigLocalFake[T any] struct{}

func (*bigLocalFake[T]) M1() {}
func (*bigLocalFake[T]) M2() {}
func (*bigLocalFake[T]) M3() {}
func (*bigLocalFake[T]) M4() {}
func (*bigLocalFake[T]) M5() {}
func (*bigLocalFake[T]) M6() {}
`)
		// External _test package cannot reuse private test_harness_test.go helpers.
		repo.writeFile("p/external_blackbox_test.go", `package p_test

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newExternalHeadless(t *testing.T) {
	corebridge.NewHeadless()
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("T3 warnings must not fail CLI: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		for _, want := range []string{"T3-harness", "newDupHeadless", "newDupBridgeHeadless", "T3-fake", "bigLocalFake", "3 warning(s), 0 failure(s)"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, stdout)
			}
		}
		for _, unwanted := range []string{"newExistingHeadless", "ExportedHelper", "newBenchHelper", "newNonBridgeHelper", "newClosureOnlyHelper", "newExternalHeadless"} {
			if strings.Contains(stdout, unwanted) {
				t.Errorf("stdout unexpectedly warned on %q:\n%s", unwanted, stdout)
			}
		}
	})

	t.Run("generated test files are skipped", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/base_test.go": "package p\n",
		})
		repo.writeFile("p/mock_r1_test.go", `// Code generated by mockgen. DO NOT EDIT.

package p

import "testing"

func TestMockR1Regressions(t *testing.T) {}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("generated test file should be skipped: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		if strings.Contains(stdout, "T1-filename") || strings.Contains(stdout, "T2-func") {
			t.Errorf("generated test file unexpectedly reported issues:\n%s", stdout)
		}
	})

	t.Run("samePackageTestFileExists checks package clause", func(t *testing.T) {
		dir := t.TempDir()
		if samePackageTestFileExists(filepath.Join(dir, "missing_test.go"), "p") {
			t.Fatal("missing file returned true")
		}
		if samePackageTestFileExists(filepath.Join(dir, "missing_test.go"), "") {
			t.Fatal("empty pkg returned true")
		}
	})
}
