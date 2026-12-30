package core

import (
	"errors"
	"slices"
	"testing"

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

type sysEnvWatcherDetachPlatform struct {
	*fakeRealPlatform
	onWatchPrefs  func(func())
	onWatchLocale func(func())
}

func (p *sysEnvWatcherDetachPlatform) WatchAppearance(fn func()) {
	if p.onWatchPrefs != nil {
		p.onWatchPrefs(fn)
	}
}

func (p *sysEnvWatcherDetachPlatform) WatchLocale(fn func()) {
	if p.onWatchLocale != nil {
		p.onWatchLocale(fn)
	}
}

// TestSystemEnvNormalQuitDetachesWatchers verifies that normal Quit
// (hostStopping) executes closeSystemEnvOnClose watcher detaches via
// acquirePlatformOutbound.
func TestSystemEnvNormalQuitDetachesWatchers(t *testing.T) {
	spy := &sysEnvWatcherDetachPlatform{fakeRealPlatform: newFakeRealPlatform()}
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
}
