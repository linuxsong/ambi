package main

import (
	"go/build/constraint"
	"go/parser"
	"go/token"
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

func TestBuildConstraintsOverlap(t *testing.T) {
	mustExpr := func(line string) constraint.Expr {
		t.Helper()
		if line == "" {
			return nil
		}
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("constraint.Parse(%q): %v", line, err)
		}
		return expr
	}

	cases := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{name: "both unconstrained", a: "", b: "", want: true},
		{name: "darwin vs linux disjoint", a: "//go:build darwin", b: "//go:build linux", want: false},
		{name: "unix overlaps darwin", a: "//go:build unix", b: "//go:build darwin", want: true},
		{name: "unix disjoint windows", a: "//go:build unix", b: "//go:build windows", want: false},
		{name: "ios overlaps darwin", a: "//go:build ios", b: "//go:build darwin", want: true},
		{name: "android overlaps linux", a: "//go:build android", b: "//go:build linux", want: true},
		{name: "illumos overlaps solaris", a: "//go:build illumos", b: "//go:build solaris", want: true},
		{name: "not js disjoint js", a: "//go:build !js", b: "//go:build js", want: false},
		{name: "not js overlaps wasm via wasip1", a: "//go:build !js", b: "//go:build wasm", want: true},
		{name: "race disjoint not race", a: "//go:build race", b: "//go:build !race", want: false},
		{name: "custom tag overlaps unconstrained", a: "//go:build ambi_metrics", b: "", want: true},
		{name: "ignore never overlaps", a: "//go:build ignore", b: "", want: false},
		{name: "plus build fallback", a: "// +build darwin linux", b: "// +build linux", want: true},
		{name: "too many extra tags conservatively overlaps", a: "//go:build t1 && t2 && t3 && t4 && t5 && t6", b: "//go:build t7 && t8 && t9 && t10 && t11", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildConstraintsOverlap(mustExpr(tc.a), mustExpr(tc.b))
			if got != tc.want {
				t.Fatalf("buildConstraintsOverlap(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}

	fileCases := []struct {
		name  string
		pathA string
		srcA  string
		pathB string
		srcB  string
		want  bool
	}{
		{
			name:  "os and arch suffixes disjoint",
			pathA: "p/a_linux_amd64_test.go",
			srcA:  "package p\n",
			pathB: "p/b_linux_arm64_test.go",
			srcB:  "package p_test\n",
			want:  false,
		},
		{
			name:  "single segment os filename is unconstrained",
			pathA: "p/linux_test.go",
			srcA:  "package p\n",
			pathB: "p/other_windows_test.go",
			srcB:  "package p_test\n",
			want:  true,
		},
		{
			name:  "go build overrides plus build",
			pathA: "p/a_test.go",
			srcA:  "//go:build darwin\n// +build linux\n\npackage p\n",
			pathB: "p/b_test.go",
			srcB:  "//go:build linux\n\npackage p_test\n",
			want:  false,
		},
		{
			name:  "plus build attached to package doc is ignored",
			pathA: "p/a_test.go",
			srcA:  "// +build darwin\npackage p\n",
			pathB: "p/b_test.go",
			srcB:  "//go:build linux\n\npackage p_test\n",
			want:  true,
		},
	}
	for _, tc := range fileCases {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			fa, err := parser.ParseFile(fset, tc.pathA, tc.srcA, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse A: %v", err)
			}
			fb, err := parser.ParseFile(fset, tc.pathB, tc.srcB, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse B: %v", err)
			}
			got := buildConstraintsOverlap(parseFileBuildConstraint(tc.pathA, fa), parseFileBuildConstraint(tc.pathB, fb))
			if got != tc.want {
				t.Fatalf("file constraint overlap = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseDupTestFileEntryClassification(t *testing.T) {
	src := []byte(`package p

import (
	gt "testing"
)

func TestValid(t *gt.T) {}
func Test(t *gt.T) {}
func TestMain(m *gt.M) {}
func BenchmarkValid(b *gt.B) {}
func FuzzValid(f *gt.F) {}
func ExampleValid() {}
func Example() {}

// Non-entry functions that must be ignored.
func Testlower(t *gt.T) {}
func TestHelper(a int) {}
func TestTwoParams(t *gt.T, extra int) {}
func TestWithResult(t *gt.T) int { return 0 }
func TestGeneric[T any](t *gt.T) {}
func BenchmarkBad(t *gt.T) {}
func ExampleWithParam(x int) {}
type s struct{}
func (s) TestMethod(t *gt.T) {}
`)
	sites, err := parseDupTestFile("p/sample_test.go", src)
	if err != nil {
		t.Fatalf("parseDupTestFile: %v", err)
	}
	want := []string{"TestValid", "Test", "TestMain", "BenchmarkValid", "FuzzValid", "ExampleValid", "Example"}
	if len(sites) != len(want) {
		t.Fatalf("got %d sites (%+v), want %d (%v)", len(sites), sites, len(want), want)
	}
	for i, w := range want {
		if sites[i].name != w {
			t.Errorf("site[%d].name = %q, want %q", i, sites[i].name, w)
		}
	}

	dotSrc := []byte(`package p
import . "testing"
func TestDotImport(t *T) {}
`)
	dotSites, err := parseDupTestFile("p/dot_test.go", dotSrc)
	if err != nil {
		t.Fatalf("parseDupTestFile dot import: %v", err)
	}
	if len(dotSites) != 1 || dotSites[0].name != "TestDotImport" {
		t.Fatalf("dotSites = %+v, want [TestDotImport]", dotSites)
	}
}
