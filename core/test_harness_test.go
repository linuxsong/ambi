package core

import (
	"errors"
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type testCoreSpec struct {
	cfg          corebridge.HeadlessConfig
	wakeCount    *int
	onError      func(error)
	noAutoVerify bool
}

// testCoreOption configures a headless test core constructed by newTestCore.
type testCoreOption func(*testCoreSpec)

func withSize(w, h float32) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.Width = w
		s.cfg.Height = h
	}
}

func withScale(scale float32) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.Scale = scale
	}
}

func withApp(app *App) testCoreOption {
	return func(s *testCoreSpec) {
		if app != nil {
			s.cfg.App = app
		}
	}
}

func withDirection(dir LayoutDirection) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.Direction = uint8(dir)
	}
}

func withLocale(locale string) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.Locale = locale
	}
}

func withManualClock(enabled bool) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.ManualClock = enabled
	}
}

func withAllowDuplicateIDs() testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.AllowDuplicateIDs = true
	}
}

func withWakeCounter(counter *int) testCoreOption {
	return func(s *testCoreSpec) {
		s.wakeCount = counter
	}
}

func withOnError(fn func(error)) testCoreOption {
	return func(s *testCoreSpec) {
		s.onError = fn
	}
}

// withVerifyIncremental overrides the default AMBI_VERIFY_INCREMENTAL gating.
// Only use withVerifyIncremental(true) for tests that directly assert oracle
// diagnostics, or withVerifyIncremental(false) for alloc/perf/negative tests.
func withVerifyIncremental(enabled bool) testCoreOption {
	return func(s *testCoreSpec) {
		s.cfg.VerifyIncremental = enabled
		s.cfg.VerifyIncrementalSet = true
	}
}

// withNoAutoVerifyAssert disables the automatic cleanup check on incremental
// verification errors. Use only for negative tests that intentionally provoke
// an oracle mismatch.
func withNoAutoVerifyAssert() testCoreOption {
	return func(s *testCoreSpec) {
		s.noAutoVerify = true
	}
}

// newTestCore creates a headlessCore with deterministic test defaults:
//   - 400x300 @ 1x, ManualClock enabled.
//   - VerifyIncremental inherits AMBI_VERIFY_INCREMENTAL unless overridden,
//     preserving scripts/check.sh 3-pass stratification.
//   - Registers t.Cleanup to assert no verified frame failed before closing.
func newTestCore(tb testing.TB, root Element, opts ...testCoreOption) *headlessCore {
	tb.Helper()
	spec := testCoreSpec{
		cfg: corebridge.HeadlessConfig{
			Root:        root,
			Width:       400,
			Height:      300,
			Scale:       1,
			ManualClock: true,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&spec)
		}
	}
	return buildTestCore(tb, spec)
}

// newTestCoreWithConfig wraps an explicit HeadlessConfig with the shared test
// harness defaults (positive finite dimension/scale fallbacks to 400x300 @ 1x,
// AMBI_VERIFY_INCREMENTAL inheritance unless explicitly overridden, and
// automatic cleanup verification).
func newTestCoreWithConfig(tb testing.TB, cfg corebridge.HeadlessConfig, opts ...testCoreOption) *headlessCore {
	tb.Helper()
	cfg.Width = normPositiveOrDefault(cfg.Width, 400)
	cfg.Height = normPositiveOrDefault(cfg.Height, 300)
	cfg.Scale = normalizeScale(cfg.Scale)
	spec := testCoreSpec{cfg: cfg}
	for _, opt := range opts {
		if opt != nil {
			opt(&spec)
		}
	}
	return buildTestCore(tb, spec)
}

func buildTestCore(tb testing.TB, spec testCoreSpec) *headlessCore {
	tb.Helper()
	var ownedApp *App
	if spec.onError != nil {
		app, _ := spec.cfg.App.(*App)
		if app == nil {
			ownedApp = newInitializedApp()
			if spec.cfg.Identity != (corebridge.AppIdentityDTO{}) {
				ownedApp.ensureSysOps().identity = AppIdentity{
					ID:      spec.cfg.Identity.ID,
					Name:    spec.cfg.Identity.Name,
					Version: spec.cfg.Identity.Version,
				}
			}
			app = ownedApp
			spec.cfg.App = app
		}
		app.OnError(spec.onError)
	}
	defer func() {
		if ownedApp != nil {
			ownedApp.closeApp()
		}
	}()
	hc := newHeadlessCore(spec.cfg)
	if ownedApp != nil {
		hc.ownsApp = true
		ownedApp = nil
	}
	if spec.wakeCount != nil {
		counter := spec.wakeCount
		hc.win.setOnNeedsFrame(func() { *counter++ })
	}
	tb.Cleanup(func() {
		if !spec.noAutoVerify && !tb.Failed() {
			if err := lastVerifyErrOf(hc); err != nil {
				tb.Errorf("incremental verification failed: %v", err)
			}
		}
		hc.Close()
	})
	return hc
}

func lastVerifyErrOf(hc *headlessCore) error {
	if hc == nil || hc.win == nil {
		return nil
	}
	return hc.win.pipeline.verifyErr()
}

// assertLastVerifyClean fails immediately if any verified frame recorded an
// incremental verification mismatch (O(1), does not force an oracle run when
// AMBI_VERIFY_INCREMENTAL is off).
func assertLastVerifyClean(tb testing.TB, hc *headlessCore) {
	tb.Helper()
	if err := lastVerifyErrOf(hc); err != nil {
		tb.Fatalf("incremental verification failed: %v", err)
	}
}

// assertInFrameVerifyClean requires incremental oracle verification to be
// actively enabled on hc and fails immediately if any verified frame recorded
// an error. Use together with withVerifyIncremental(true) in tests that
// directly validate oracle behavior.
func assertInFrameVerifyClean(tb testing.TB, hc *headlessCore) {
	tb.Helper()
	if hc == nil || hc.win == nil || hc.win.pipeline == nil {
		tb.Fatal("assertInFrameVerifyClean: nil headlessCore/pipeline")
	}
	if !hc.win.pipeline.verifyIncremental {
		tb.Fatal("assertInFrameVerifyClean: verifyIncremental is disabled; pass withVerifyIncremental(true)")
	}
	assertLastVerifyClean(tb, hc)
}

// assertVerifyClean runs an immediate on-demand incremental oracle verification
// on hc and fails the test if any discrepancy is reported.
func assertVerifyClean(t *testing.T, hc *headlessCore) {
	t.Helper()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func sendMouseDown(w *Window, btn PointerButton, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    btn,
		Position:  pt,
	})
}

func sendMouseMove(w *Window, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerMove,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Position:  pt,
	})
}

func sendMouseUp(w *Window, btn PointerButton, pt Point) {
	w.sendPointer(PointerEvent{
		Phase:     PointerUp,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Button:    btn,
		Position:  pt,
	})
}

func sendKey(w *Window, key KeyName, mods Modifiers, repeat bool) {
	w.sendKey(KeyEvent{
		Key:       key,
		Modifiers: mods,
		Repeat:    repeat,
	})
}

func TestTestCoreHarnessStratificationAndOptions(t *testing.T) {
	t.Run("inherits_AMBI_VERIFY_INCREMENTAL_when_unset", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		hcOff := newTestCore(t, Div())
		if hcOff.win.pipeline.verifyIncremental {
			t.Fatal("expected verifyIncremental=false when AMBI_VERIFY_INCREMENTAL is unset")
		}

		t.Setenv("AMBI_VERIFY_INCREMENTAL", "1")
		hcOn := newTestCore(t, Div())
		if !hcOn.win.pipeline.verifyIncremental {
			t.Fatal("expected verifyIncremental=true when AMBI_VERIFY_INCREMENTAL=1")
		}

		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		hcExplicitOn := newTestCore(t, Div(), withManualClock(true), withVerifyIncremental(true))
		if !hcExplicitOn.win.pipeline.verifyIncremental || !hcExplicitOn.win.pipeline.manualClock {
			t.Fatal("explicit withVerifyIncremental(true) / withManualClock(true) must take effect")
		}
		assertInFrameVerifyClean(t, hcExplicitOn)

		hcFromCfg := newTestCoreWithConfig(t, corebridge.HeadlessConfig{Root: Div()}, withVerifyIncremental(false))
		if hcFromCfg.win.pipeline.verifyIncremental {
			t.Fatal("newTestCoreWithConfig option must override default verification")
		}
	})

	t.Run("explicit_options_and_auto_verify_override", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "1")
		var gotErr error
		wakes := 0
		hc := newTestCore(
			t,
			Div(Div().ID("dup"), Div().ID("dup")),
			withDirection(LayoutDirectionRightToLeft),
			withLocale("en-US"),
			withAllowDuplicateIDs(),
			withWakeCounter(&wakes),
			withOnError(func(err error) { gotErr = err }),
			withVerifyIncremental(false),
			withNoAutoVerifyAssert(),
		)
		if hc.win.pipeline.verifyIncremental {
			t.Fatal("withVerifyIncremental(false) must override AMBI_VERIFY_INCREMENTAL=1")
		}
		if hc.liveTree().windowDir != LayoutDirectionRightToLeft {
			t.Fatalf("windowDir = %v, want RightToLeft", hc.liveTree().windowDir)
		}
		if !hc.liveTree().allowDuplicateIDs {
			t.Fatal("withAllowDuplicateIDs did not propagate")
		}
		if gotErr != nil {
			t.Fatalf("unexpected OnError: %v", gotErr)
		}
		assertLastVerifyClean(t, hc)

		hcLTR := newTestCore(t, Div(), withDirection(LayoutDirectionLeftToRight))
		if hcLTR.liveTree().windowDir != LayoutDirectionLeftToRight {
			t.Fatalf("windowDir = %v, want LeftToRight", hcLTR.liveTree().windowDir)
		}
	})

	t.Run("withOnError_owns_app_preserves_identity_and_closes_on_cleanup", func(t *testing.T) {
		var ownedApp *App
		t.Run("inner", func(t *testing.T) {
			hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
				Root:     Div(),
				Identity: corebridge.AppIdentityDTO{ID: "harness.test.app", Name: "Harness", Version: "1.0"},
			}, withOnError(func(error) {}))
			if !hc.ownsApp {
				t.Fatal("expected hc.ownsApp == true when buildTestCore creates app for withOnError")
			}
			ownedApp = hc.app
			if got := ownedApp.ensureSysOps().identity; got.ID != "harness.test.app" || got.Name != "Harness" || got.Version != "1.0" {
				t.Fatalf("identity not preserved: %+v", got)
			}
		})
		if ownedApp == nil || ownedApp.canAcceptWindow() {
			t.Fatalf("owned app was not closed on subtest cleanup: app=%v canAcceptWindow=%v", ownedApp, ownedApp != nil && ownedApp.canAcceptWindow())
		}
	})

	t.Run("config_dimension_normalization_handles_zero_negative_and_nan", func(t *testing.T) {
		nan := float32(math.NaN())
		for _, tc := range []struct {
			name  string
			w, h  float32
			wantW float32
			wantH float32
		}{
			{name: "zero", w: 0, h: 0, wantW: 400, wantH: 300},
			{name: "negative", w: -10, h: -20, wantW: 400, wantH: 300},
			{name: "nan", w: nan, h: nan, wantW: 400, wantH: 300},
			{name: "positive", w: 250, h: 180, wantW: 250, wantH: 180},
		} {
			t.Run(tc.name, func(t *testing.T) {
				hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
					Root:   Div(),
					Width:  tc.w,
					Height: tc.h,
				})
				if hc.win.pipeline.viewWidth != tc.wantW || hc.win.pipeline.viewHeight != tc.wantH {
					t.Fatalf("view=(%v,%v), want (%v,%v)",
						hc.win.pipeline.viewWidth, hc.win.pipeline.viewHeight, tc.wantW, tc.wantH)
				}
			})
		}
	})

	t.Run("sticky_firstVerifyErr_survives_subsequent_clean_frame", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		extWidth := float32(20)
		hc := newTestCore(t, Func(func(*Cx) Element {
			return Div().Style(NewStyle().Width(extWidth).Height(10).Build())
		}), withVerifyIncremental(true), withNoAutoVerifyAssert())
		assertInFrameVerifyClean(t, hc)

		// Drift external non-State variable so Frame 2 fails oracle verification.
		extWidth = 40
		hc.Frame()
		if hc.win.pipeline.lastVerifyErr == nil || hc.win.pipeline.firstVerifyErr == nil {
			t.Fatalf("expected oracle mismatch on drifted frame: last=%v first=%v",
				hc.win.pipeline.lastVerifyErr, hc.win.pipeline.firstVerifyErr)
		}

		// Restore external variable so Frame 3's single-frame lastVerifyErr clears,
		// while sticky firstVerifyErr remains visible across lastVerifyErrOf,
		// VerifyIncremental, and Errors() before and after Close().
		firstErr := hc.win.pipeline.firstVerifyErr
		extWidth = 20
		hc.Frame()
		if hc.win.pipeline.lastVerifyErr != nil {
			t.Fatalf("expected clean frame to clear single-frame lastVerifyErr, got %v", hc.win.pipeline.lastVerifyErr)
		}
		if got := lastVerifyErrOf(hc); !errors.Is(got, firstErr) {
			t.Fatalf("lastVerifyErrOf = %v, want sticky %v", got, firstErr)
		}
		if got := hc.VerifyIncremental(); !errors.Is(got, firstErr) {
			t.Fatalf("VerifyIncremental after clean frame = %v, want sticky %v", got, firstErr)
		}
		if errs := hc.Errors(); len(errs) != 1 || !errors.Is(errs[0], firstErr) {
			t.Fatalf("live Errors() after clean frame = %v, want [%v]", errs, firstErr)
		}
		hc.Close()
		if errs := hc.Errors(); len(errs) != 1 || !errors.Is(errs[0], firstErr) {
			t.Fatalf("closed Errors() after clean frame = %v, want [%v]", errs, firstErr)
		}
		if (*framePipeline)(nil).verifyErr() != nil {
			t.Fatal("nil framePipeline.verifyErr() must return nil")
		}
		lastOnlyErr := errors.New("last-only verify error")
		if got := (&framePipeline{lastVerifyErr: lastOnlyErr}).verifyErr(); !errors.Is(got, lastOnlyErr) {
			t.Fatalf("verifyErr fallback to lastVerifyErr = %v, want %v", got, lastOnlyErr)
		}
	})
}
