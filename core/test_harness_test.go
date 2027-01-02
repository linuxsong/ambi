package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type testCoreSpec struct {
	cfg          corebridge.HeadlessConfig
	wakeCount    *int
	onError      func(error)
	noCleanup    bool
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

// withNoAutoVerifyAssert disables the automatic cleanup check on lastVerifyErr.
// Use only for negative tests that intentionally provoke an oracle mismatch.
func withNoAutoVerifyAssert() testCoreOption {
	return func(s *testCoreSpec) {
		s.noAutoVerify = true
	}
}

// newTestCore creates a headlessCore with deterministic test defaults:
//   - 400x300 @ 1x, ManualClock enabled.
//   - VerifyIncremental inherits AMBI_VERIFY_INCREMENTAL unless overridden,
//     preserving scripts/check.sh 3-pass stratification.
//   - Registers t.Cleanup to assert lastVerifyErr == nil before closing.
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
// harness defaults (dimension/scale fallbacks, AMBI_VERIFY_INCREMENTAL
// inheritance unless explicitly disabled, and automatic cleanup verification).
func newTestCoreWithConfig(tb testing.TB, cfg corebridge.HeadlessConfig, opts ...testCoreOption) *headlessCore {
	tb.Helper()
	if cfg.Width == 0 {
		cfg.Width = 400
	}
	if cfg.Height == 0 {
		cfg.Height = 300
	}
	if cfg.Scale == 0 {
		cfg.Scale = 1
	}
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
	if spec.onError != nil {
		app, _ := spec.cfg.App.(*App)
		if app == nil {
			app = NewApp()
			spec.cfg.App = app
		}
		app.OnError(spec.onError)
	}
	hc := newHeadlessCore(spec.cfg)
	if spec.wakeCount != nil {
		counter := spec.wakeCount
		hc.win.setOnNeedsFrame(func() { *counter++ })
	}
	if !spec.noCleanup {
		tb.Cleanup(func() {
			if !spec.noAutoVerify && !tb.Failed() {
				if err := lastVerifyErrOf(hc); err != nil {
					tb.Errorf("incremental verification failed: %v", err)
				}
			}
			hc.Close()
		})
	}
	return hc
}

func lastVerifyErrOf(hc *headlessCore) error {
	if hc == nil || hc.win == nil || hc.win.pipeline == nil {
		return nil
	}
	return hc.win.pipeline.lastVerifyErr
}

// assertLastVerifyClean fails immediately if the most recent verified frame
// recorded an incremental verification mismatch (O(1), does not force an oracle
// run when AMBI_VERIFY_INCREMENTAL is off).
func assertLastVerifyClean(tb testing.TB, hc *headlessCore) {
	tb.Helper()
	if err := lastVerifyErrOf(hc); err != nil {
		tb.Fatalf("incremental verification failed: %v", err)
	}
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
}
