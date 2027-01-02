package main

import (
	"os"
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
		"core/scrollD4720_test.go",
		"core/scroll-r1_test.go",
		"core/scroll-D4720_test.go",
		"core/scroll.phase3b_test.go",
		"core/scroll_U_P1Focus_test.go",
		"core/scroll_U_P3Focus_test.go",
		"core/d4720_smoke_test.go",
		"core/virtual_scroll_r1_smoke_test.go",
		"core/scroll_p1_smoke_test.go",
		"core/patch_smell_test.go",
		"core/editable_ime_converge_test.go",
		"core/virtual_scroll_route3_test.go",
		"core/virtual_scroll_phase3b_test.go",
		"core/virtual_scroll_Phase3B_test.go",
		"core/core_pre_2b_test.go",
		"dev/m1_6c_2_test.go",
		"core/m1a_overlay_test.go",
		"core/M1A_overlay_test.go",
		"internal/platform/win32/gui_uia_native_stage2a_windows_test.go",
		"core/adr125_clip_test.go",
		"core/adr_125_clip_test.go",
		"core/scroll_round2_test.go",
		"core/overlay_wave4_test.go",
		"core/focus_regression_test.go",
		"internal/gpu/vulkannative/fence_r8_test.go",
		"core/render_r8_test.go",
		"core/ring_buffer_r8_test.go",
		"core/keyboard_ctrl_p1_test.go",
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
		"internal/gpu/render_r8_sampling_test.go",
		"internal/gpu/rendering_r8_sampling_test.go",
		"internal/gpu/glyph_atlas_r8_test.go",
		"internal/paint/r8_blend_test.go",
		"internal/swrender/r8_blit_test.go",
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
		"TestVirtualScrollPhase3BRollback",
		"TestVirtualScrollR4FinalClosureP1AndP2",
		"TestPinnedRowDeepClosure_P0_1",
		"TestScrollClosure",
		"TestVirtualScrollConverge",
		"TestScrollRegression",
		"TestSplitViewStage2BKeyboard",
		"TestScrollRound3Focus",
		"TestVirtualScrollRoute3Recovery",
		"TestM1_4cScrollbarLifecycle",
		"TestM1aOverlayClip",
		"Test_m1a_overlay",
		"TestM1AOverlayClip",
		"TestU_P3Focus",
		"TestPathU_P1Focus",
		"TestClipboardFilePathP1",
		"TestPointP1Recovery",
		"TestAccessControlP1",
		"TestKeyboardCtrlP1",
		"TestScrollControlP1",
		"TestVirtualScrollCtrlP1Deferral",
		"TestFocusRingQuadP1",
		"TestFocusP1P3",
		"TestStepP3P1Recovery",
		"TestRenderR8Focus",
		"TestRingBufferR8Wrap",
		"TestProfileSamplingR8",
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
		"TestRenderR8Sampling",
		"TestRenderingR8Sampling",
		"TestR8BlendAlpha",
		"TestR8BlitRow",
		"TestDisplayP3ColorConversion",
		"TestBezierP0P1P2P3",
		"TestBezierControlPointP1",
		"TestControlPointP1",
		"TestBezierP0ToP1",
		"TestCircleR1Radius",
		"TestMatrixM4x4Multiply",
		"TestStyleTransitionPhase2Restart",
		"TestPaintPhase2Alpha",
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
		"U_P3_focus",
		"path_U_P1_focus",
		"R_P0_crash",
		"R_P1_overflow",
		"P1_2_scroll_sync",
		"p0_p3_cleanup",
		"r1_focus_cleanup",
		"r1_to_r2_transition",
		"r3_row_leave_cleanup",
		"r3_2d_clip",
		"scroll_r1_fixed",
		"scroll_r2",
		"buffer_r8_cleanup",
		"channel_r8_sync",
		"profile_sampling_r8",
		"route3_recovery",
		"wave4_sync",
		"m1_4c_scrollbar",
		"m1a_overlay_clip",
		"M1a_overlay_clip",
		"M1A_overlay_clip",
		"D4720_fallback_restart",
		"ADR-125_clip_bounds",
		"stage2a_focus_trap",
		"phase3b_rollback",
		"Phase3B_rollback",
		"round3_dead_node_check",
		"patch_smell_cleanup",
		"FinalClosure",
		"scroll_closure",
		"Converge",
		"Regression",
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
		"render_r8_sampling",
		"r8_blend_premultiplied",
		"p0_to_p1_bezier_segment",
		"control_point_p0_bezier",
		"phase2_a_valid_case",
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

	t.Run("cross-package and cross-directory moves do not share before pools", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1Move(t *testing.T) {}
`,
			"a/legacy_r2_test.go": `package a

import "testing"

func TestLegacyR2DirMove(t *testing.T) {}
`,
		})
		repo.git("rm", "p/legacy_r1_test.go")
		repo.writeFile("p/blackbox_behavior_test.go", `package p_test

import "testing"

func TestLegacyR1Move(t *testing.T) {}
`)
		if err := os.MkdirAll(filepath.Join(repo.dir, "b"), 0o755); err != nil {
			t.Fatal(err)
		}
		repo.git("mv", "a/legacy_r2_test.go", "b/scroll_behavior_test.go")
		repo.writeFile("b/scroll_behavior_test.go", `package b

import "testing"

func TestLegacyR2DirMove(t *testing.T) {}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 {
			t.Fatalf("expected failure for cross-package and cross-dir process moves, got code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		for _, want := range []string{"TestLegacyR1Move", "TestLegacyR2DirMove"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing expected violation %q:\n%s", want, stdout)
			}
		}
	})

	t.Run("renaming governed test into testdata releases pool for same package", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_r1_test.go": `package p

import "testing"

func TestLegacyR1Move(t *testing.T) {}
`,
		})
		if err := os.MkdirAll(filepath.Join(repo.dir, "p", "testdata"), 0o755); err != nil {
			t.Fatal(err)
		}
		repo.git("mv", "p/legacy_r1_test.go", "p/testdata/legacy_r1_test.go")
		repo.writeFile("p/scroll_behavior_test.go", `package p

import "testing"

func TestLegacyR1Move(t *testing.T) {}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("expected governed->testdata rename to release same-pkg pool: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("deleting only a test file reports deleted test file count", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/old_test.go": "package p\n",
		})
		repo.git("rm", "p/old_test.go")
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("deleting test file should succeed: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "1 deleted test file(s)") || strings.Contains(stdout, "no modified production Go files") {
			t.Fatalf("unexpected report for deleted-only test file:\n%s", stdout)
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

	t.Run("non-testing Run receiver and lexical shadowing handled accurately", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/scroll_test.go": `package p

import "testing"

func TestScrollBase(t *testing.T) {}
`,
		})
		repo.writeFile("p/scroll_test.go", `package p

import "testing"

type fakeRunner struct{}

func (fakeRunner) Run(name string, fn func()) {}

type suiteHelper struct{}

func (*suiteHelper) runSuite(t *testing.T) {
	t.Run("R1_method_helper", func(sub *testing.T) {})
}

func helperMatrix(t *testing.T, subs []*testing.T, subMap map[string]*testing.T, subCh chan *testing.T) {
	t.Run("U_P1_overflow", func(sub *testing.T) {
		sub.Run("r2_nested_bug", func(inner *testing.T) {})
	})
	_ = func(t fakeRunner) {
		t.Run("R1_param_shadowed", func() {})
	}
	_ = func() (t fakeRunner) {
		t.Run("R1_named_result_shadowed", func() {})
		return t
	}
	{
		t := fakeRunner{}
		t.Run("R1_block_shadowed", func() {})
	}
	if t := (fakeRunner{}); true {
		t.Run("R1_if_shadowed", func() {})
	}
	for t := (fakeRunner{}); false; {
		t.Run("R1_for_shadowed", func() {})
	}
	switch t := (fakeRunner{}); {
	default:
		t.Run("R1_switch_shadowed", func() {})
	}
	for _, t := range []fakeRunner{{}} {
		t.Run("R1_range_shadowed", func() {})
	}
	var anyVal any = fakeRunner{}
	switch t := anyVal.(type) {
	case fakeRunner:
		t.Run("R1_typeswitch_shadowed", func() {})
	}
	// Outer t is restored after inner shadowing blocks exit.
	t.Run("R2_after_block_shadow", func(sub *testing.T) {})
	// Same-block short redeclaration preserves *testing.T type per Go spec.
	t, ok := t, true
	_ = ok
	t.Run("R1_redeclared_testing", func(sub *testing.T) {})
	// Aliasing, typed range, single-type *testing.T switch, var *testing.T, and named result.
	alias := t
	alias.Run("R1_alias_testing", func(sub *testing.T) {})
	for _, rt := range []*testing.T{t} {
		rt.Run("R1_range_testing", func(sub *testing.T) {})
	}
	var tv any = t
	switch st := tv.(type) {
	case *testing.T:
		st.Run("R1_typeswitch_testing", func(sub *testing.T) {})
	}
	var vt *testing.T = t
	vt.Run("R1_var_testing", func(sub *testing.T) {})
	_ = func() (nt *testing.T) {
		nt = t
		nt.Run("R1_named_result_testing", func(sub *testing.T) {})
		return nt
	}
	// Typed testing containers (slice/map/chan params, make/append, direct index/recv, comma-ok var).
	for _, s := range subs {
		s.Run("R1_range_param_slice", func(sub *testing.T) {})
	}
	for _, s := range subMap {
		s.Run("R1_range_param_map", func(sub *testing.T) {})
	}
	for s := range subCh {
		s.Run("R1_range_param_chan", func(sub *testing.T) {})
	}
	localSubs := subs[:1]
	firstSub := localSubs[0]
	firstSub.Run("R1_index_testing_slice", func(sub *testing.T) {})
	subs[0].Run("R1_direct_index_run", func(sub *testing.T) {})
	madeSlice := make([]*testing.T, 1)
	madeSlice = append(madeSlice, t)
	madeSlice[0].Run("R1_make_slice_run", func(sub *testing.T) {})
	madeMap := make(map[string]*testing.T)
	if ms, ok := madeMap["a"]; ok {
		ms.Run("R1_make_map_run", func(sub *testing.T) {})
	}
	madeCh := make(chan *testing.T, 1)
	for mc := range madeCh {
		mc.Run("R1_make_chan_range", func(sub *testing.T) {})
	}
	if fromCh, ok := <-subCh; ok {
		fromCh.Run("R1_recv_testing_chan", func(sub *testing.T) {})
	}
	var varFromCh, _ = <-madeCh
	varFromCh.Run("R1_var_comma_ok_chan", func(sub *testing.T) {})
	if asserted, ok := tv.(*testing.T); ok {
		asserted.Run("R1_type_assert_testing", func(sub *testing.T) {})
	}
	// Negative: range key on slice shadows outer t with int; comma-ok 2nd value shadows t with bool.
	for t := range subs {
		_ = t
	}
	{
		if _, t := <-subCh; t {
			_ = t
		}
	}
	// Parallel short-var-decl and parallel var evaluate all RHS against pre-declaration scope.
	{
		t, sub := fakeRunner{}, t
		t.Run("R1_parallel_shadowed_fake", func() {})
		sub.Run("R1_parallel_rhs_testing", func(inner *testing.T) {})
	}
	{
		var t, sub = fakeRunner{}, t
		t.Run("R1_parallel_var_fake", func() {})
		sub.Run("R1_parallel_var_testing", func(inner *testing.T) {})
	}
	{
		other := fakeRunner{}
		{
			other, t := t, other
			t.Run("R1_swapped_fake", func() {})
			other.Run("R1_swapped_testing", func(inner *testing.T) {})
		}
	}
}

func variadicHelper(subs ...*testing.T) {
	for _, s := range subs {
		s.Run("R1_variadic_testing", func(sub *testing.T) {})
	}
}

func callbackFactory() func(*testing.T) {
	return func(t *testing.T) {
		t.Run("R1_missed_closure", func(sub *testing.T) {})
	}
}

func TestScrollBase(t *testing.T) {
	var r fakeRunner
	r.Run("D4720_not_subtest", func() {})
	helperMatrix(t, []*testing.T{t}, map[string]*testing.T{"a": t}, make(chan *testing.T))
	(&suiteHelper{}).runSuite(t)
	callbackFactory()(t)
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 1 || stderr != "" {
			t.Fatalf("expected helper t.Run failure without stderr, got code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		for _, ignored := range []string{
			"D4720_not_subtest",
			"R1_param_shadowed",
			"R1_named_result_shadowed",
			"R1_block_shadowed",
			"R1_if_shadowed",
			"R1_for_shadowed",
			"R1_switch_shadowed",
			"R1_range_shadowed",
			"R1_typeswitch_shadowed",
			"R1_parallel_shadowed_fake",
			"R1_parallel_var_fake",
			"R1_swapped_fake",
		} {
			if strings.Contains(stdout, ignored) {
				t.Errorf("non-testing or shadowed Run receiver should not be flagged (%s):\n%s", ignored, stdout)
			}
		}
		for _, want := range []string{
			"helperMatrix/U_P1_overflow",
			"helperMatrix/r2_nested_bug",
			"helperMatrix/R2_after_block_shadow",
			"helperMatrix/R1_redeclared_testing",
			"helperMatrix/R1_alias_testing",
			"helperMatrix/R1_range_testing",
			"helperMatrix/R1_typeswitch_testing",
			"helperMatrix/R1_var_testing",
			"helperMatrix/R1_named_result_testing",
			"helperMatrix/R1_range_param_slice",
			"helperMatrix/R1_range_param_map",
			"helperMatrix/R1_range_param_chan",
			"helperMatrix/R1_index_testing_slice",
			"helperMatrix/R1_direct_index_run",
			"helperMatrix/R1_make_slice_run",
			"helperMatrix/R1_make_map_run",
			"helperMatrix/R1_make_chan_range",
			"helperMatrix/R1_recv_testing_chan",
			"helperMatrix/R1_var_comma_ok_chan",
			"helperMatrix/R1_type_assert_testing",
			"helperMatrix/R1_parallel_rhs_testing",
			"helperMatrix/R1_parallel_var_testing",
			"helperMatrix/R1_swapped_testing",
			"variadicHelper/R1_variadic_testing",
			"suiteHelper.runSuite/R1_method_helper",
			"callbackFactory/R1_missed_closure",
		} {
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

	t.Run("T3 warns for private unshadowed harness wrappers and large fakes in same package only", func(t *testing.T) {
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

func newDupAfterBlockShadow(t *testing.T) {
	{
		newHeadlessCore := func() {}
		newHeadlessCore()
	}
	newHeadlessCore()
}

func newDupBeforeLaterShadow(t *testing.T) {
	cb := cb.NewHeadless()
	_ = cb
}

func newDupAfterRangeShadow(t *testing.T) {
	for _, cb := range []fakeOther{{}} {
		cb.NewHeadless()
	}
	cb.NewHeadless()
}

func newShadowedBridgeHelper(t *testing.T) {
	cb := fakeOther{}
	cb.NewHeadless()
}

func newShadowedCoreHelper(t *testing.T) {
	newHeadlessCore := func() {}
	newHeadlessCore()
}

func newShadowedRangeHelper(t *testing.T) {
	for _, cb := range []fakeOther{{}} {
		cb.NewHeadless()
	}
}

func newShadowedNamedResultHelper(t *testing.T) (cb fakeOther) {
	cb.NewHeadless()
	return cb
}

func newShadowedLocalTypeHelper(t *testing.T) {
	type newHeadlessCore int
	_ = newHeadlessCore(0)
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
		// External _test package cannot reuse private package p test_harness_test.go helpers.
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
		for _, want := range []string{"T3-harness", "newDupHeadless", "newDupBridgeHeadless", "newDupAfterBlockShadow", "newDupBeforeLaterShadow", "newDupAfterRangeShadow", "T3-fake", "bigLocalFake", "6 warning(s), 0 failure(s)"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout missing %q:\n%s", want, stdout)
			}
		}
		for _, unwanted := range []string{"newExistingHeadless", "newShadowedBridgeHelper", "newShadowedCoreHelper", "newShadowedRangeHelper", "newShadowedNamedResultHelper", "newShadowedLocalTypeHelper", "ExportedHelper", "newBenchHelper", "newNonBridgeHelper", "newClosureOnlyHelper", "newExternalHeadless"} {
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
