package core

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

// TestD4721SharedFontLocaleOwnershipAndFailFast verifies D4668 Q6=A & D4721:
//  1. Windowless App.SetLocale(ja-JP) is inherited by the first OpenWindow.
//  2. Two headless windows on the same App with conflicting explicit WithLocale
//     fail fast, while case/duplicate canonical equivalents ("en-us" vs "en-US")
//     and auto-inherit (Locale == "") succeed cleanly.
//  3. Closing one sibling window never closes the App's shared FontSystem; only
//     App close calls FontSystem.Close.
func TestD4721SharedFontLocaleOwnershipAndFailFast(t *testing.T) {
	t.Run("WindowlessSetLocaleInheritedByRealOpenWindow", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		app.SetLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
		if app.fonts.sys != nil {
			t.Fatal("expected lazy shared FontSystem before OpenWindow")
		}
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			if a.fonts.sys == nil || w.pipeline.fonts != a.fonts.sys {
				t.Fatalf("real window did not share App FontSystem: app=%v win=%v", a.fonts.sys, w.pipeline.fonts)
			}
			if !slices.Equal(a.fonts.langs, []string{"ja-JP"}) {
				t.Fatalf("a.fonts.langs = %v, want [ja-JP]", a.fonts.langs)
			}
			if a.fonts.sys.SetLanguages([]string{"ja-JP"}) {
				t.Fatal("real OpenWindow shared FontSystem did not inherit windowless SetLocale(ja-JP)")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("DualHeadlessWithLocaleFailFastAndCanonicalEquivalence", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 100,
			Locale: "en-us",
			Root:   Text("Hello"),
		})
		defer hc1.Close()

		// Canonical case-equivalent explicit WithLocale ("en-US") must NOT false-positive.
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 100,
			Locale: "en-US",
			Root:   Text("World"),
		})
		if hc2.win.pipeline.fonts != hc1.win.pipeline.fonts || hc1.win.pipeline.fonts != app.fonts.sys {
			t.Fatal("expected canonical-equivalent headless windows to share App FontSystem")
		}

		// Auto-inherit (Locale == "") must NOT fail-fast even when existing langs is ["en-US"].
		hcAuto := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 100,
			Root:   Text("Auto"),
		})
		defer hcAuto.Close()

		// Closing a sibling window clears only its pipeline pointer, never closing App's shared FontSystem.
		hc2.Close()
		if hc2.win.pipeline.fonts != nil {
			t.Fatal("closed sibling window must clear win.pipeline.fonts")
		}
		if app.fonts.sys == nil || hc1.win.pipeline.fonts != app.fonts.sys {
			t.Fatal("closing sibling window must keep App's shared FontSystem alive")
		}

		// Conflicting explicit WithLocale ("ja-JP") must fail fast with errFontLocaleConflict.
		var conflictPanic any
		func() {
			defer func() { conflictPanic = recover() }()
			_ = newHeadlessCore(corebridge.HeadlessConfig{
				App:    app,
				Width:  160,
				Height: 100,
				Locale: "ja-JP",
				Root:   Text("Conflict"),
			})
		}()
		if conflictPanic == nil {
			t.Fatal("expected conflicting WithLocale on second headless window to fail fast")
		}
		errObj, ok := conflictPanic.(error)
		if !ok || !errors.Is(errObj, errFontLocaleConflict) {
			t.Fatalf("conflict panic = %#v, want wrapped errFontLocaleConflict", conflictPanic)
		}

		// Direct ensureFontsWithLocale check for duplicate canonical tags (e.g. ["en-us", "EN_US"]).
		if fs, err := app.ensureFontsWithLocale(false, fontLocaleRequest{langs: []string{"en-us", "EN_US"}, strict: true}); err != nil || fs != app.fonts.sys {
			t.Fatalf("canonical duplicate tags failed: fs=%v err=%v", fs, err)
		}
		if _, err := app.ensureFontsWithLocale(false, fontLocaleRequest{langs: []string{"fr-FR"}, strict: true}); !errors.Is(err, errFontLocaleConflict) {
			t.Fatalf("strict conflict err = %v, want errFontLocaleConflict", err)
		}
		// Package-internal wrapper ensureFonts stays non-strict and returns existing shared fonts.
		if fs, err := app.ensureFonts(false, []string{"de-DE"}); err != nil || fs != app.fonts.sys {
			t.Fatalf("non-strict ensureFonts = (%v, %v), want shared fonts", fs, err)
		}
	})

	t.Run("PreFirstWindowEmbeddedHeadlessRejectedInRealApp", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if a.fonts.sys != nil {
				t.Fatal("expected nil shared FontSystem before first OpenWindow")
			}
			var mixedPanic any
			func() {
				defer func() { mixedPanic = recover() }()
				_ = newHeadlessCore(corebridge.HeadlessConfig{
					App:    a,
					Width:  160,
					Height: 100,
					Root:   Text("EmbeddedInRealApp"),
				})
			}()
			errObj, ok := mixedPanic.(error)
			if !ok || !errors.Is(errObj, errMixedFontMode) {
				t.Fatalf("pre-first-window headless panic = %#v, want wrapped errMixedFontMode", mixedPanic)
			}
			if a.fonts.sys != nil {
				t.Fatal("rejected headless creation must not populate App.fonts")
			}

			// Subsequent real OpenWindow still initializes system fonts cleanly.
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Text("RealSystemFont"))
			if werr != nil {
				return werr
			}
			if a.fonts.sys == nil || !a.fonts.system || w.pipeline.fonts != a.fonts.sys {
				t.Fatalf("real OpenWindow after rejected headless mismatch: sys=%v system=%v winFonts=%v",
					a.fonts.sys, a.fonts.system, w.pipeline.fonts)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestRealWindowScaleSourceResizeAndClose verifies Window.ScaleSource() sync on
// initial OpenWindow HiDPI scale, live Resized scale updates, and close reset/notify.
func TestRealWindowScaleSourceResizeAndClose(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 2}
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		a.SetQuitOnLastWindowClosed(false)
		w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		// Initial HiDPI scale=2 committed immediately during OpenWindow.
		scaleSrc := w.ScaleSource()
		if got := scaleSrc.Peek(); got != 2 {
			t.Fatalf("initial real window ScaleSource.Peek() = %v, want 2", got)
		}

		var seen []float32
		eff := Effect(&Cx{app: a, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			seen = append(seen, scaleSrc.Get(cx))
			return nil
		})
		defer eff.Dispose()
		a.drainPost()
		if !slices.Equal(seen, []float32{2}) {
			t.Fatalf("initial ScaleSource effect seen = %v, want [2]", seen)
		}

		// Consume the initial open-window frame so frameRequested resets to false.
		fw.h.Frame(platform.FrameInfo{})

		// Live Resized changing scale to 1.5 notifies ScaleSource subscribers and requests frame once.
		reqBefore := fw.requestFrameCnt
		fw.h.Resized(300, 180, 1.5)
		plat.drainPosts()
		if got := scaleSrc.Peek(); got != 1.5 {
			t.Fatalf("post-Resized ScaleSource.Peek() = %v, want 1.5", got)
		}
		if !slices.Equal(seen, []float32{2, 1.5}) {
			t.Fatalf("post-Resized ScaleSource effect seen = %v, want [2 1.5]", seen)
		}
		if fw.requestFrameCnt != reqBefore+1 {
			t.Fatalf("Resized scale change RequestFrame delta = %d, want 1", fw.requestFrameCnt-reqBefore)
		}

		// Closing window resets ScaleSource to 1 and notifies live subscribers via destroyCore.
		w.Close()
		plat.drainPosts()
		if got := scaleSrc.Peek(); got != 1 {
			t.Fatalf("closed real window ScaleSource.Peek() = %v, want 1", got)
		}
		if !slices.Equal(seen, []float32{2, 1.5, 1}) {
			t.Fatalf("post-Close ScaleSource effect seen = %v, want [2 1.5 1]", seen)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

type sysEnvFFITripPlatform struct {
	*fakeRealPlatform
	onWatchPrefs   func(func())
	onWatchLocale  func(func())
	onDark         func() bool
	onMotion       func(bool) platform.MotionMode
	onDoubleClick  func() time.Duration
	onLocale       func() platform.LocaleSnapshot
	onDatePrefs    func() platform.DatePreferences
	onNumberPrefs  func() platform.NumberPreferences
	watchPrefCalls int
	watchLocCalls  int
	darkCalls      int
	motionCalls    int
	dciCalls       int
	localeCalls    int
	dateCalls      int
	numCalls       int
}

func (p *sysEnvFFITripPlatform) WatchAppearance(fn func()) {
	p.watchPrefCalls++
	if p.onWatchPrefs != nil {
		p.onWatchPrefs(fn)
	}
}

func (p *sysEnvFFITripPlatform) WatchLocale(fn func()) {
	p.watchLocCalls++
	if p.onWatchLocale != nil {
		p.onWatchLocale(fn)
	}
}

func (p *sysEnvFFITripPlatform) DarkAppearance() bool {
	p.darkCalls++
	if p.onDark != nil {
		return p.onDark()
	}
	return false
}

func (p *sysEnvFFITripPlatform) MotionMode(forced bool) platform.MotionMode {
	p.motionCalls++
	if p.onMotion != nil {
		return p.onMotion(forced)
	}
	return platform.MotionFull
}

func (p *sysEnvFFITripPlatform) DoubleClickInterval() time.Duration {
	p.dciCalls++
	if p.onDoubleClick != nil {
		return p.onDoubleClick()
	}
	return 500 * time.Millisecond
}

func (p *sysEnvFFITripPlatform) DatePreferences() platform.DatePreferences {
	p.dateCalls++
	if p.onDatePrefs != nil {
		return p.onDatePrefs()
	}
	return platform.DatePreferences{}
}

func (p *sysEnvFFITripPlatform) NumberPreferences() platform.NumberPreferences {
	p.numCalls++
	if p.onNumberPrefs != nil {
		return p.onNumberPrefs()
	}
	return platform.NumberPreferences{}
}

type sysEnvFFIRichLocalePlatform struct {
	*sysEnvFFITripPlatform
}

func (p *sysEnvFFIRichLocalePlatform) SystemLocale() platform.LocaleSnapshot {
	p.localeCalls++
	if p.onLocale != nil {
		return p.onLocale()
	}
	return platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"}
}

// TestSystemEnvPerCallFFIGateAndNormalQuitDetach verifies Commit 2 §3:
//  1. Normal Quit (hostStopping) executes closeSystemEnvOnClose watcher detaches.
//  2. Per-call FFI gating stops mid-chain inside DarkAppearance/MotionMode/
//     DoubleClickInterval, SystemLocale/DatePreferences/NumberPreferences, and
//     detachPlatformMaskCollectPanic between watcher detaches.
func TestSystemEnvPerCallFFIGateAndNormalQuitDetach(t *testing.T) {
	t.Run("NormalQuitDetachesSystemEnvWatchers", func(t *testing.T) {
		spy := &sysEnvFFITripPlatform{fakeRealPlatform: newFakeRealPlatform()}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var detachAppear, detachLocale int
		err := app.runWithPlatform(spy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			spy.onWatchPrefs = func(fn func()) {
				if fn == nil {
					detachAppear++
				}
			}
			spy.onWatchLocale = func(fn func()) {
				if fn == nil {
					detachLocale++
				}
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if detachAppear != 1 || detachLocale != 1 {
			t.Fatalf("normal Quit skipped system_env watcher detaches: appear=%d locale=%d, want 1/1",
				detachAppear, detachLocale)
		}
	})

	t.Run("PerCallPrefLocaleAndDetachChainStopOnFFITrip", func(t *testing.T) {
		// 1. DarkAppearance trips FFI -> MotionMode(false) and DoubleClickInterval() MUST NOT run.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := &sysEnvFFITripPlatform{
				fakeRealPlatform: newFakeRealPlatform(),
				onDark: func() bool {
					g.Catch("ffi-during-dark-appearance")
					return true
				},
			}
			_, _ = readPlatformPreferencesAndMotion(spy)
			if spy.darkCalls != 1 || spy.motionCalls != 0 || spy.dciCalls != 0 {
				t.Fatalf("pref chain leaked after DarkAppearance trip: dark=%d motion=%d dci=%d",
					spy.darkCalls, spy.motionCalls, spy.dciCalls)
			}
		}()

		// 2. SystemLocale trips FFI -> DatePreferences and NumberPreferences MUST NOT run.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			base := &sysEnvFFITripPlatform{
				fakeRealPlatform: newFakeRealPlatform(),
				onLocale: func() platform.LocaleSnapshot {
					g.Catch("ffi-during-system-locale")
					return platform.LocaleSnapshot{Languages: []string{"fr-FR"}}
				},
			}
			spy := &sysEnvFFIRichLocalePlatform{sysEnvFFITripPlatform: base}
			_ = readPlatformLocale(spy)
			if base.localeCalls != 1 || base.dateCalls != 0 || base.numCalls != 0 {
				t.Fatalf("locale chain leaked after SystemLocale trip: loc=%d date=%d num=%d",
					base.localeCalls, base.dateCalls, base.numCalls)
			}
		}()

		// 3. DatePreferences trips FFI -> NumberPreferences MUST NOT run.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			base := &sysEnvFFITripPlatform{
				fakeRealPlatform: newFakeRealPlatform(),
				onDatePrefs: func() platform.DatePreferences {
					g.Catch("ffi-during-date-prefs")
					return platform.DatePreferences{}
				},
			}
			spy := &sysEnvFFIRichLocalePlatform{sysEnvFFITripPlatform: base}
			_ = readPlatformLocale(spy)
			if base.localeCalls != 1 || base.dateCalls != 1 || base.numCalls != 0 {
				t.Fatalf("locale chain leaked after DatePreferences trip: loc=%d date=%d num=%d",
					base.localeCalls, base.dateCalls, base.numCalls)
			}
		}()

		// 4. WatchAppearance(nil) trips FFI inside closeSystemEnvOnClose -> WatchLocale(nil) MUST NOT run.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := &sysEnvFFITripPlatform{fakeRealPlatform: newFakeRealPlatform()}
			app := NewApp()
			app.attachPlatform(spy)
			var detachAppear, detachLocale int
			spy.onWatchPrefs = func(fn func()) {
				if fn == nil {
					detachAppear++
					g.Catch("ffi-during-watch-appear-detach")
				}
			}
			spy.onWatchLocale = func(fn func()) {
				if fn == nil {
					detachLocale++
				}
			}
			app.closeSystemEnvOnClose()
			if detachAppear != 1 || detachLocale != 0 {
				t.Fatalf("closeSystemEnvOnClose leaked WatchLocale(nil) after WatchAppearance(nil) trip: appear=%d locale=%d",
					detachAppear, detachLocale)
			}
			// Keep strings import exercised for diagnostic sanity.
			if !strings.Contains(errFontLocaleConflict.Error(), "WithLocale") {
				t.Fatalf("unexpected errFontLocaleConflict message: %v", errFontLocaleConflict)
			}
		}()
	})
}
