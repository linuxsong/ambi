package core

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type sysEnvRichPlatform struct {
	stubPlainPlatform
	mu sync.Mutex

	snap            platform.SystemPreferencesSnapshot
	startupScale    float32
	locSnap         platform.LocaleSnapshot
	prefsWatcher    func()
	appWatcher      func()
	localeWatcher   func()
	watchPrefsCalls int
	watchAppCalls   int
	watchLocCalls   int
	detachPrefs     int
	detachApp       int
	detachLoc       int

	onWatchPrefs func(fn func())
	onProbePrefs func()
	onProbeLoc   func()
	panicOnClose [3]any
}

func (p *sysEnvRichPlatform) SystemPreferences() platform.SystemPreferencesSnapshot {
	p.mu.Lock()
	hook := p.onProbePrefs
	snap := p.snap
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return snap
}

func (p *sysEnvRichPlatform) WatchSystemPreferences(fn func()) {
	p.mu.Lock()
	p.prefsWatcher = fn
	if fn == nil {
		p.detachPrefs++
		panicVal := p.panicOnClose[0]
		p.mu.Unlock()
		if panicVal != nil {
			panic(panicVal)
		}
		return
	}
	p.watchPrefsCalls++
	hook := p.onWatchPrefs
	p.mu.Unlock()
	if hook != nil {
		hook(fn)
	}
}

func (p *sysEnvRichPlatform) WatchAppearance(fn func()) {
	p.mu.Lock()
	p.appWatcher = fn
	if fn == nil {
		p.detachApp++
		panicVal := p.panicOnClose[1]
		p.mu.Unlock()
		if panicVal != nil {
			panic(panicVal)
		}
		return
	}
	p.watchAppCalls++
	p.mu.Unlock()
}

func (p *sysEnvRichPlatform) WatchLocale(fn func()) {
	p.mu.Lock()
	p.localeWatcher = fn
	if fn == nil {
		p.detachLoc++
		panicVal := p.panicOnClose[2]
		p.mu.Unlock()
		if panicVal != nil {
			panic(panicVal)
		}
		return
	}
	p.watchLocCalls++
	p.mu.Unlock()
}

func (p *sysEnvRichPlatform) SystemLocale() platform.LocaleSnapshot {
	p.mu.Lock()
	hook := p.onProbeLoc
	snap := platform.LocaleSnapshot{
		Languages:      slices.Clone(p.locSnap.Languages),
		RegionalFormat: p.locSnap.RegionalFormat,
	}
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return snap
}

func (p *sysEnvRichPlatform) fireLocaleWatcher() {
	p.mu.Lock()
	cb := p.localeWatcher
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

type sysEnvFullDetachPlatform struct {
	sysEnvRichPlatform
	detachClip   int
	detachAsync  int
	detachAct    int
	panicOnClip  any
	panicOnAsync any
	panicOnAct   any
}

func (p *sysEnvFullDetachPlatform) WatchClipboard(fn func()) {
	if fn == nil {
		p.detachClip++
		if p.panicOnClip != nil {
			panic(p.panicOnClip)
		}
	}
}

func (p *sysEnvFullDetachPlatform) SetClipboardWriteHandler(fn func(platform.ClipboardWriteResult)) {
	if fn == nil {
		p.detachAsync++
		if p.panicOnAsync != nil {
			panic(p.panicOnAsync)
		}
	}
}

func (p *sysEnvFullDetachPlatform) SetActivationHandler(fn func(platform.ActivationPayload)) {
	if fn == nil {
		p.detachAct++
		if p.panicOnAct != nil {
			panic(p.panicOnAct)
		}
	}
}

func (p *sysEnvRichPlatform) StartupTextScaleFactor() float32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.startupScale
}

func (p *sysEnvRichPlatform) firePrefsWatcher() {
	p.mu.Lock()
	cb := p.prefsWatcher
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

type sysEnvBasicPlatform struct {
	stubPlainPlatform
	mu          sync.Mutex
	dark        bool
	motion      platform.MotionMode
	doubleClick time.Duration
	appWatcher  func()
	watchCalls  int
	detachCalls int
	onWatchApp  func(fn func())
}

func (p *sysEnvBasicPlatform) DarkAppearance() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dark
}

func (p *sysEnvBasicPlatform) MotionMode(bool) platform.MotionMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.motion
}

func (p *sysEnvBasicPlatform) DoubleClickInterval() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.doubleClick
}

func (p *sysEnvBasicPlatform) WatchAppearance(fn func()) {
	p.mu.Lock()
	p.appWatcher = fn
	if fn == nil {
		p.detachCalls++
		p.mu.Unlock()
		return
	}
	p.watchCalls++
	hook := p.onWatchApp
	p.mu.Unlock()
	if hook != nil {
		hook(fn)
	}
}

func expectPanic(t *testing.T, op string, fn func()) (recovered any) {
	t.Helper()
	defer func() {
		recovered = recover()
		if recovered == nil {
			t.Fatalf("%s: expected panic, got none", op)
		}
	}()
	fn()
	return nil
}

func TestSystemEnvAttachTransactionRebindCallbackAndCloseFreeze(t *testing.T) {
	t.Run("cold_nil_attach_no_alloc", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		app.attachPlatform(nil)
		if app.sysEnv.Load() != nil {
			t.Fatal("cold attachPlatform(nil) must not allocate sysEnv")
		}
		if got := app.SystemPreferences(); got != defaultSystemPreferences() {
			t.Fatalf("cold SystemPreferences = %+v, want default %+v", got, defaultSystemPreferences())
		}
		if app.sysEnv.Load() != nil {
			t.Fatal("cold SystemPreferences() must not allocate sysEnv")
		}
		if app.ReducedMotion() {
			t.Fatal("cold ReducedMotion() = true, want false")
		}
		if app.sysEnv.Load() != nil {
			t.Fatal("cold ReducedMotion() must not allocate sysEnv")
		}
	})

	t.Run("install_time_sync_callback_deferred_and_first_observation_suppressed", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var notified []SystemPreferences
		app.OnSystemPreferencesChange(func(p SystemPreferences) {
			notified = append(notified, p)
		})
		plat := &sysEnvRichPlatform{
			startupScale: 1.5,
			snap: platform.SystemPreferencesSnapshot{
				Dark:                true,
				HasAccent:           true,
				AccentRGBA:          [4]float32{0.1, 0.2, 0.9, 1},
				MotionMode:          platform.MotionWithoutMovement,
				ReducedTransparency: true,
				HighContrast:        true,
				BoldText:            true,
				TextScale:           1.5,
				DoubleClickInterval: 350 * time.Millisecond,
				DragThreshold:       9,
				CaretBlinkInterval:  700 * time.Millisecond,
				FullKeyboardAccess:  false,
				HasFullKeyboard:     true,
				ScreenReaderActive:  true,
			},
		}
		syncFiredDuringInstall := false
		plat.onWatchPrefs = func(fn func()) {
			syncFiredDuringInstall = true
			// Mutate snapshot before firing synchronously during WatchSystemPreferences install.
			plat.mu.Lock()
			plat.snap.BoldText = false
			plat.mu.Unlock()
			fn()
			// Callback must be deferred via postExternal because attachingDepth > 0.
			if len(notified) != 0 {
				t.Errorf("install-time sync callback fired reentrantly during attachPlatform")
			}
		}
		app.attachPlatform(plat)
		if !syncFiredDuringInstall {
			t.Fatal("expected install-time callback hook to run")
		}
		// First attach observation must NOT notify OnSystemPreferencesChange.
		if len(notified) != 0 {
			t.Fatalf("first observation notified unexpectedly: %+v", notified)
		}
		// Mutate snapshot before draining the deferred postExternal callback so it observes a real change.
		plat.mu.Lock()
		plat.snap.TextScale = 2.0
		plat.mu.Unlock()
		app.drainExternalPosts()
		if len(notified) != 1 || notified[0].TextScale != 2.0 {
			t.Fatalf("deferred install-time callback deliveries = %+v, want 1 with TextScale=2.0", notified)
		}
		if got := app.startupTextScaleFactor(); got != 1.5 {
			t.Fatalf("startupTextScaleFactor = %v, want 1.5", got)
		}
		if got := app.layoutTextScale(); got != 2.0/1.5 {
			t.Fatalf("layoutTextScale = %v, want %v", got, float32(2.0/1.5))
		}
	})

	t.Run("reentrant_same_and_cross_platform_rebind_and_cap16", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var notified []Appearance
		app.OnSystemPreferencesChange(func(p SystemPreferences) {
			notified = append(notified, p.Appearance)
		})

		p1 := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		p2 := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: false}}
		p3 := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}

		// First attach p1 (initial seed, no notification).
		app.attachPlatform(p1)
		if len(notified) != 0 || app.SystemPreferences().Appearance != AppearanceDark {
			t.Fatalf("after initial p1: appearance=%v notified=%v", app.SystemPreferences().Appearance, notified)
		}

		// Rebind to p2, whose WatchSystemPreferences reentrantly schedules p3 (latest-wins).
		rebound := false
		p2.onWatchPrefs = func(func()) {
			if !rebound {
				rebound = true
				app.attachPlatform(p2) // overwritten by p3
				app.attachPlatform(p3)
			}
		}
		app.attachPlatform(p2)
		if app.plat != p3 {
			t.Fatalf("latest-wins rebind failed: got plat %p, want p3 %p", app.plat, p3)
		}
		if p2.detachPrefs == 0 {
			t.Fatal("aborted intermediate platform p2 was not rolled back")
		}
		// p3 matches p1 prefs (Dark), so no diff notification should be emitted.
		if len(notified) != 0 {
			t.Fatalf("identical rebind emitted unexpected notifications: %v", notified)
		}

		// Rebind from p3 (rich) to a basic Platform: clears leftover rich fields and emits diff notification.
		basic := &sysEnvBasicPlatform{
			dark:        false,
			motion:      platform.MotionWithoutMovement,
			doubleClick: 400 * time.Millisecond,
		}
		p3.mu.Lock()
		p3.snap = platform.SystemPreferencesSnapshot{
			Dark:               true,
			HasAccent:          true,
			AccentRGBA:         [4]float32{0.2, 0.4, 0.8, 1},
			HighContrast:       true,
			BoldText:           true,
			TextScale:          2.0,
			DragThreshold:      18,
			CaretBlinkInterval: 900 * time.Millisecond,
			FullKeyboardAccess: false,
			HasFullKeyboard:    true,
			ScreenReaderActive: true,
		}
		p3.startupScale = 2.0
		p3.mu.Unlock()
		app.attachPlatform(p3)
		notified = nil
		app.attachPlatform(basic)
		got := app.SystemPreferences()
		if got.Appearance != AppearanceLight ||
			!got.ReducedMotion ||
			got.DoubleClickInterval != 400*time.Millisecond ||
			got.HasAccentColor ||
			got.AccentColor != (Color{}) ||
			got.HighContrast ||
			got.BoldText ||
			got.TextScale != 1.0 ||
			got.DragThreshold != 4 ||
			got.CaretBlinkInterval != defaultCaretBlinkInterval ||
			!got.FullKeyboardAccess ||
			got.ScreenReaderActive ||
			app.startupTextScaleFactor() != 1.0 {
			t.Fatalf("basic platform did not clear leftover rich fields: %+v baseline=%v", got, app.startupTextScaleFactor())
		}
		if !slices.Equal(notified, []Appearance{AppearanceLight}) {
			t.Fatalf("rebind to basic platform notifications = %v, want [Light]", notified)
		}

		// Rebind cap 16 breaker.
		loopPlat := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		loopPlat.onWatchPrefs = func(func()) {
			app.attachPlatform(loopPlat)
		}
		var recordedErrs []error
		app.OnError(func(err error) {
			recordedErrs = append(recordedErrs, err)
		})
		app.attachPlatform(loopPlat)
		app.drainPost()
		if loopPlat.watchPrefsCalls != maxAttachPlatformRebinds+1 {
			t.Fatalf("cap16 watchPrefsCalls = %d, want %d", loopPlat.watchPrefsCalls, maxAttachPlatformRebinds+1)
		}
		if app.sysEnv.Load().pendingRebind {
			t.Fatal("pendingRebind remained true after cap16 breaker")
		}
		foundCapErr := false
		for _, err := range recordedErrs {
			if strings.Contains(err.Error(), "platform rebind loop exceeded") {
				foundCapErr = true
			}
		}
		if !foundCapErr {
			t.Fatalf("expected rebind cap error, got %v", recordedErrs)
		}
	})

	t.Run("probe_panic_rollback_and_stale_or_worker_callback_filtering", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		good := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0}}
		app.attachPlatform(good)
		staleGoodCb := good.prefsWatcher

		bad := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		var badDeferredCb func()
		bad.onWatchPrefs = func(fn func()) {
			badDeferredCb = fn
			fn() // queued via postExternal with bad's pre-rollback epoch
		}
		bad.onProbePrefs = func() {
			panic("probe-boom")
		}
		rec := expectPanic(t, "attachPlatform probe panic", func() {
			app.attachPlatform(bad)
		})
		if rec != "probe-boom" {
			t.Fatalf("probe panic = %v, want probe-boom", rec)
		}
		env := app.sysEnv.Load()
		if env.attachingDepth != 0 || env.watchersInstalled || bad.detachPrefs == 0 {
			t.Fatalf("rollback failed: depth=%d installed=%v detachPrefs=%d", env.attachingDepth, env.watchersInstalled, bad.detachPrefs)
		}
		// Deferred callback from bad (stale epoch) and staleGoodCb (stale platform) must be ignored.
		bad.onProbePrefs = nil
		app.drainExternalPosts()
		staleGoodCb()
		if badDeferredCb != nil {
			badDeferredCb()
		}
		app.drainExternalPosts()
		if app.SystemPreferences().Appearance != AppearanceLight {
			t.Fatalf("stale callback mutated preferences: %+v", app.SystemPreferences())
		}

		// Reattach active platform and fire callback from a worker goroutine under -race.
		live := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0}}
		app.attachPlatform(live)
		live.mu.Lock()
		live.snap.Dark = true
		live.snap.TextScale = 1.75
		live.mu.Unlock()
		var wg sync.WaitGroup
		wg.Go(func() {
			live.firePrefsWatcher()
		})
		wg.Wait()
		app.drainExternalPosts()
		if got := app.SystemPreferences(); got.Appearance != AppearanceDark || got.TextScale != 1.75 {
			t.Fatalf("worker callback not applied via postExternal: %+v", got)
		}

		// Callback while engine phase is busy defers via postExternal.
		live.mu.Lock()
		live.snap.Dark = false
		live.mu.Unlock()
		app.withPhase(phaseBuild, func() {
			live.firePrefsWatcher()
		})
		if app.SystemPreferences().Appearance != AppearanceDark {
			t.Fatal("callback fired immediately during phaseBuild instead of deferring")
		}
		app.drainExternalPosts()
		if app.SystemPreferences().Appearance != AppearanceLight {
			t.Fatal("deferred phaseBuild callback did not apply on drainExternalPosts")
		}
	})

	t.Run("close_three_watcher_independent_recover_and_cold_hot_freeze", func(t *testing.T) {
		// 1. All 3 watchers panic on close: every watcher still receives nil detach and first panic propagates.
		appPanic := NewApp()
		platPanic := &sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{Dark: true},
			panicOnClose: [3]any{"prefs-close-boom", "app-close-boom", "locale-close-boom"},
		}
		appPanic.attachPlatform(platPanic)
		rec := expectPanic(t, "Close watcher panics", func() {
			appPanic.closeApp()
		})
		if rec != "prefs-close-boom" {
			t.Fatalf("Close panic = %v, want prefs-close-boom", rec)
		}
		if platPanic.detachPrefs != 1 || platPanic.detachApp != 1 || platPanic.detachLoc != 1 {
			t.Fatalf("expected all 3 watchers independently detached: prefs=%d app=%d loc=%d",
				platPanic.detachPrefs, platPanic.detachApp, platPanic.detachLoc)
		}

		// 2. Cold close freeze: zero sysEnv allocation on close and all post-close reads/writes.
		coldApp := NewApp()
		coldApp.closeApp()
		if coldApp.sysEnv.Load() != nil {
			t.Fatal("cold Close allocated sysEnv")
		}
		coldSources := coldApp.PreferenceSources()
		if coldApp.sysEnv.Load() != nil {
			t.Fatal("cold closed PreferenceSources allocated sysEnv")
		}
		if coldApp.SystemPreferences() != defaultSystemPreferences() ||
			coldApp.ReducedMotion() ||
			coldSources.Appearance.Peek() != AppearanceLight ||
			coldSources.Appearance.Get(nil) != AppearanceLight ||
			coldSources.TextScale.Peek() != 1.0 ||
			!coldSources.FullKeyboardAccess.Peek() {
			t.Fatal("cold closed getters/sources did not return frozen defaults")
		}
		coldApp.SetReducedMotionOverride(true)
		coldApp.ClearReducedMotionOverride()
		coldApp.SetFullKeyboardAccessOverride(false)
		coldApp.ClearFullKeyboardAccessOverride()
		coldApp.SetTextScaleRange(1.5, 2.0)
		coldApp.OnSystemPreferencesChange(func(SystemPreferences) { t.Fatal("closed callback ran") })
		coldApp.SetTheme(DarkTheme())
		coldApp.attachPlatform(&sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}})
		if coldApp.sysEnv.Load() != nil {
			t.Fatal("post-close setters allocated sysEnv on cold app")
		}

		// 3. Hot close freeze: getters, ReadSource, and offline Cx stay frozen to pre-close values.
		hotApp := NewApp()
		hotPlat := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{
				Dark:                true,
				HasAccent:           true,
				AccentRGBA:          [4]float32{0.2, 0.5, 0.9, 1},
				MotionMode:          platform.MotionFull,
				ReducedTransparency: true,
				HighContrast:        true,
				ForcedColors:        true,
				BoldText:            true,
				TextScale:           2.5,
				DoubleClickInterval: 650 * time.Millisecond,
				DragThreshold:       12,
				CaretBlinkInterval:  800 * time.Millisecond,
				FullKeyboardAccess:  true,
				HasFullKeyboard:     true,
				ScreenReaderActive:  true,
			},
		}
		hotApp.attachPlatform(hotPlat)
		hotApp.SetReducedMotionOverride(true)
		hotApp.SetFullKeyboardAccessOverride(false)
		hotApp.SetTextScaleRange(1.0, 2.0)
		cbCalls := 0
		hotApp.OnSystemPreferencesChange(func(SystemPreferences) { cbCalls++ })
		beforePrefs := hotApp.SystemPreferences()
		beforeTheme := *hotApp.Theme()
		sourcesBefore := hotApp.PreferenceSources()

		hotApp.closeApp()
		// Mutate after close: all setters must be silent no-ops.
		hotApp.SetReducedMotionOverride(false)
		hotApp.ClearReducedMotionOverride()
		hotApp.SetFullKeyboardAccessOverride(true)
		hotApp.ClearFullKeyboardAccessOverride()
		hotApp.SetTextScaleRange(0.5, 4.0)
		hotApp.SetTheme(LightTheme())
		hotApp.OnSystemPreferencesChange(func(SystemPreferences) { cbCalls++ })
		hotApp.applySystemPreferences(defaultSystemPreferences(), platform.MotionFull, true)

		if cbCalls != 0 {
			t.Fatalf("post-close callback fired %d times", cbCalls)
		}
		if hotApp.SystemPreferences() != beforePrefs {
			t.Fatalf("hot closed SystemPreferences drifted: got %+v, want %+v", hotApp.SystemPreferences(), beforePrefs)
		}
		if !hotApp.ReducedMotion() {
			t.Fatal("hot closed ReducedMotion override did not remain frozen")
		}
		if *hotApp.Theme() != beforeTheme {
			t.Fatal("hot closed Theme drifted after post-close SetTheme")
		}
		sourcesAfter := hotApp.PreferenceSources()
		offCx := &Cx{app: hotApp, offline: &offlineNodeCtx{}}
		if sourcesBefore.Appearance.Peek() != AppearanceDark ||
			sourcesAfter.Appearance.Get(nil) != AppearanceDark ||
			sourcesAfter.TextScale.Peek() != 2.0 ||
			!sourcesAfter.ReducedMotion.Peek() ||
			sourcesAfter.FullKeyboardAccess.Peek() ||
			offCx.Appearance() != AppearanceDark ||
			offCx.TextScale() != 2.0 ||
			!offCx.ReducedMotion() ||
			offCx.FullKeyboardAccess() ||
			!offCx.HighContrast() ||
			!offCx.ForcedColors() ||
			!offCx.BoldText() ||
			!offCx.ReducedTransparency() ||
			!offCx.ScreenReaderActive() {
			t.Fatal("hot closed sources/Cx did not match frozen pre-close snapshot")
		}
		if col, ok := offCx.AccentColor(); !ok || col != beforePrefs.AccentColor {
			t.Fatalf("hot closed AccentColor = (%+v, %v), want (%+v, true)", col, ok, beforePrefs.AccentColor)
		}
	})
}

func TestSystemEnvR1ProbeRebindUnwindDetachAndStartupScaleRecovery(t *testing.T) {
	t.Run("R_P1_1_reentrant_probe_rebind_discards_stale_prefs_and_locale", func(t *testing.T) {
		// Symmetric case 1: preferences probe synchronously rebinds p1 -> p2.
		appPrefs := NewApp()
		defer appPrefs.closeApp()
		p1 := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0},
		}
		p2 := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{Dark: true, HighContrast: true, BoldText: true, TextScale: 1.5},
		}
		var prefEvents []SystemPreferences
		appPrefs.OnSystemPreferencesChange(func(sp SystemPreferences) {
			prefEvents = append(prefEvents, sp)
		})
		appPrefs.attachPlatform(p1)
		p1.mu.Lock()
		p1.snap = platform.SystemPreferencesSnapshot{Dark: false, HighContrast: false, BoldText: false, TextScale: 2.5}
		p1.onProbePrefs = func() {
			p1.onProbePrefs = nil
			appPrefs.attachPlatform(p2)
		}
		p1.mu.Unlock()

		p1.firePrefsWatcher()
		appPrefs.drainPost()
		gotPrefs := appPrefs.SystemPreferences()
		if gotPrefs.Appearance != AppearanceDark || !gotPrefs.HighContrast || !gotPrefs.BoldText || gotPrefs.TextScale != 1.5 {
			t.Fatalf("stale p1 prefs overwrote p2: got=%+v", gotPrefs)
		}
		if !appPrefs.Theme().HighContrast || appPrefs.Theme().Background != ThemeForPreferences(gotPrefs).Background {
			t.Fatalf("default theme did not stay aligned with p2: theme=%+v", appPrefs.Theme())
		}
		if len(prefEvents) == 0 || prefEvents[len(prefEvents)-1] != gotPrefs {
			t.Fatalf("prefs notifications drifted from p2: events=%+v wantLast=%+v", prefEvents, gotPrefs)
		}

		// Symmetric case 2: locale probe synchronously rebinds p1 -> p2.
		appLoc := NewApp()
		defer appLoc.closeApp()
		lp1 := &sysEnvRichPlatform{
			locSnap: platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		}
		lp2 := &sysEnvRichPlatform{
			locSnap: platform.LocaleSnapshot{Languages: []string{"ar-EG"}, RegionalFormat: "ar-EG"},
		}
		var locEvents []Locale
		appLoc.OnSystemLocaleChange(func(l Locale) {
			locEvents = append(locEvents, l)
		})
		appLoc.attachPlatform(lp1)
		lp1.mu.Lock()
		lp1.locSnap = platform.LocaleSnapshot{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"}
		lp1.onProbeLoc = func() {
			lp1.onProbeLoc = nil
			appLoc.attachPlatform(lp2)
		}
		lp1.mu.Unlock()

		lp1.fireLocaleWatcher()
		appLoc.drainPost()
		gotLoc := appLoc.SystemLocale()
		if !slices.Equal(gotLoc.Languages, []string{"ar-EG"}) || gotLoc.RegionalFormat != "ar-EG" {
			t.Fatalf("stale lp1 locale overwrote lp2: got=%+v", gotLoc)
		}
		if appLoc.LayoutDirection() != LayoutDirectionRightToLeft {
			t.Fatalf("auto RTL did not match lp2: got=%v", appLoc.LayoutDirection())
		}
		if len(locEvents) == 0 || !localeEqual(locEvents[len(locEvents)-1], gotLoc) {
			t.Fatalf("locale notifications drifted from lp2: events=%+v wantLast=%+v", locEvents, gotLoc)
		}
	})

	t.Run("U_P1_1_R_P2_2_batch_exit_and_pending_rebind_panic_deliver_outbox_and_sync_fonts", func(t *testing.T) {
		// 1. applySystemPreferences sync Effect panics during Batch exit -> recover -> drainPost delivers snapshot.
		app1 := NewApp()
		defer app1.closeApp()
		app1.postHook = app1.drainPost
		var seen1 []SystemPreferences
		app1.OnSystemPreferencesChange(func(sp SystemPreferences) {
			seen1 = append(seen1, sp)
		})
		panicOnce := true
		eff1 := Effect(&Cx{app: app1, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if app1.PreferenceSources().Appearance.Get(cx) == AppearanceDark && panicOnce {
				panicOnce = false
				panic("prefs-batch-effect-boom")
			}
			return nil
		})
		defer eff1.Dispose()
		app1.drainPost()

		pDark := defaultSystemPreferences()
		pDark.Appearance = AppearanceDark
		pDark.TextScale = 1.5
		pv := expectPanic(t, "applySystemPreferences batch-exit effect panic", func() {
			app1.applySystemPreferences(pDark, platform.MotionFull, true)
		})
		if pv != "prefs-batch-effect-boom" {
			t.Fatalf("panic = %v, want prefs-batch-effect-boom", pv)
		}
		if len(seen1) != 0 {
			t.Fatalf("outbox reentered during unwind: %+v", seen1)
		}
		app1.drainPost()
		if len(seen1) != 1 || seen1[0].Appearance != AppearanceDark || seen1[0].TextScale != 1.5 {
			t.Fatalf("drainPost after applySystemPreferences unwind missed snapshot: %+v", seen1)
		}

		// 2. attachPlatform sync Effect panics during Batch exit -> w.fonts updated AND drainPost delivers outboxes.
		app2 := NewApp()
		defer app2.closeApp()
		app2.postHook = app2.drainPost
		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app2,
			Width:  160,
			Height: 80,
			Root:   Text("Hello").ID("t2"),
		})
		defer hc2.Close()
		baseP := &sysEnvRichPlatform{
			snap:    platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0},
			locSnap: platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		}
		app2.attachPlatform(baseP)
		var seen2Prefs []SystemPreferences
		var seen2Loc []Locale
		app2.OnSystemPreferencesChange(func(sp SystemPreferences) { seen2Prefs = append(seen2Prefs, sp) })
		app2.OnSystemLocaleChange(func(l Locale) { seen2Loc = append(seen2Loc, l) })
		genBefore := hc2.win.fonts.Generation()
		panicAttach := true
		eff2 := Effect(&Cx{app: app2, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if slices.Equal(app2.LocaleSource().Get(cx).Languages, []string{"ja-JP"}) && panicAttach {
				panicAttach = false
				panic("attach-batch-effect-boom")
			}
			return nil
		})
		defer eff2.Dispose()
		app2.drainPost()

		nextP := &sysEnvRichPlatform{
			snap:    platform.SystemPreferencesSnapshot{Dark: true, TextScale: 1.25},
			locSnap: platform.LocaleSnapshot{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"},
		}
		pv = expectPanic(t, "attachPlatform batch-exit effect panic", func() {
			app2.attachPlatform(nextP)
		})
		if pv != "attach-batch-effect-boom" {
			t.Fatalf("panic = %v, want attach-batch-effect-boom", pv)
		}
		if hc2.win.fonts.Generation() <= genBefore {
			t.Fatalf("w.fonts not synced before Batch-exit panic: gen=%d <= %d", hc2.win.fonts.Generation(), genBefore)
		}
		if len(seen2Prefs) != 0 || len(seen2Loc) != 0 {
			t.Fatalf("attachPlatform outbox reentered during unwind: prefs=%d loc=%d", len(seen2Prefs), len(seen2Loc))
		}
		app2.drainPost()
		if len(seen2Prefs) != 1 || seen2Prefs[0].Appearance != AppearanceDark || len(seen2Loc) != 1 || seen2Loc[0].RegionalFormat != "ja-JP" {
			t.Fatalf("drainPost after attachPlatform batch-exit panic missed outboxes: prefs=%+v loc=%+v", seen2Prefs, seen2Loc)
		}

		// 3. p1 commits diff + pending p2 probe panics -> recover -> drainPost delivers p1 snapshot.
		app3 := NewApp()
		defer app3.closeApp()
		app3.postHook = app3.drainPost
		seedP := &sysEnvRichPlatform{
			snap:    platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0},
			locSnap: platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		}
		app3.attachPlatform(seedP)
		var seen3Prefs []SystemPreferences
		var seen3Loc []Locale
		app3.OnSystemPreferencesChange(func(sp SystemPreferences) { seen3Prefs = append(seen3Prefs, sp) })
		app3.OnSystemLocaleChange(func(l Locale) { seen3Loc = append(seen3Loc, l) })
		p1Commit := &sysEnvRichPlatform{
			snap:    platform.SystemPreferencesSnapshot{Dark: true, TextScale: 1.5},
			locSnap: platform.LocaleSnapshot{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"},
		}
		p2Bad := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{Dark: false},
			onProbePrefs: func() {
				panic("pending-p2-probe-boom")
			},
		}
		queuedPending := false
		eff3 := Effect(&Cx{app: app3, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if app3.PreferenceSources().Appearance.Get(cx) == AppearanceDark && !queuedPending {
				queuedPending = true
				app3.attachPlatform(p2Bad)
			}
			return nil
		})
		defer eff3.Dispose()
		app3.drainPost()

		pv = expectPanic(t, "pending p2 probe panic after p1 commit", func() {
			app3.attachPlatform(p1Commit)
		})
		if pv != "pending-p2-probe-boom" {
			t.Fatalf("panic = %v, want pending-p2-probe-boom", pv)
		}
		if len(seen3Prefs) != 0 || len(seen3Loc) != 0 {
			t.Fatalf("outbox fired before recovery: prefs=%d loc=%d", len(seen3Prefs), len(seen3Loc))
		}
		app3.drainPost()
		if len(seen3Prefs) != 1 || seen3Prefs[0].Appearance != AppearanceDark || len(seen3Loc) != 1 || seen3Loc[0].RegionalFormat != "de-DE" {
			t.Fatalf("drainPost after pending p2 probe panic missed p1 snapshots: prefs=%+v loc=%+v", seen3Prefs, seen3Loc)
		}
	})

	t.Run("U_P1_2_R_P1_2_startup_scale_abort_panic_invalidation_6_service_detach_and_rollback", func(t *testing.T) {
		// 1. Cap-16 rebind abort with TextScale=2, StartupTextScaleFactor=2 invalidates text layout and passes Oracle.
		appCap := NewApp()
		defer appCap.closeApp()
		hcCap := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appCap,
			Width:  260,
			Height: 120,
			Root:   Text("Startup baseline text").ID("cap-txt").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcCap.Close()
		pStart := &sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
			startupScale: 2.0,
			locSnap:      platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		}
		appCap.attachPlatform(pStart)
		hcCap.Frame()
		if err := hcCap.VerifyIncremental(); err != nil {
			t.Fatalf("initial startup baseline VerifyIncremental: %v", err)
		}
		hBefore := findNodeByID(hcCap.win.pipeline.tree.rootNode(), "cap-txt").bounds.Height
		var loopPlat *sysEnvRichPlatform
		loopPlat = &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{TextScale: 2.0},
			onWatchPrefs: func(func()) {
				appCap.attachPlatform(loopPlat)
			},
		}
		appCap.attachPlatform(loopPlat)
		hcCap.Frame()
		if err := hcCap.VerifyIncremental(); err != nil {
			t.Fatalf("cap-16 abort VerifyIncremental: %v", err)
		}
		hAfter := findNodeByID(hcCap.win.pipeline.tree.rootNode(), "cap-txt").bounds.Height
		if !(hAfter > hBefore*1.5) {
			t.Fatalf("cap-16 abort did not invalidate startupTextScale layout: before=%v after=%v", hBefore, hAfter)
		}

		// 2. Probe-panic recovery with TextScale=2, StartupTextScaleFactor=2 invalidates text layout and passes Oracle.
		appProbe := NewApp()
		defer appProbe.closeApp()
		hcProbe := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appProbe,
			Width:  260,
			Height: 120,
			Root:   Text("Startup panic text").ID("probe-txt").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcProbe.Close()
		appProbe.attachPlatform(&sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
			startupScale: 2.0,
			locSnap:      platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		})
		hcProbe.Frame()
		hProbeBefore := findNodeByID(hcProbe.win.pipeline.tree.rootNode(), "probe-txt").bounds.Height
		badProbe := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{TextScale: 2.0},
			onProbePrefs: func() {
				panic("startup-probe-boom")
			},
		}
		pv := expectPanic(t, "startupTextScale probe panic", func() {
			appProbe.attachPlatform(badProbe)
		})
		if pv != "startup-probe-boom" {
			t.Fatalf("panic = %v, want startup-probe-boom", pv)
		}
		hcProbe.Frame()
		if err := hcProbe.VerifyIncremental(); err != nil {
			t.Fatalf("probe-panic recovery VerifyIncremental: %v", err)
		}
		hProbeAfter := findNodeByID(hcProbe.win.pipeline.tree.rootNode(), "probe-txt").bounds.Height
		if !(hProbeAfter > hProbeBefore*1.5) {
			t.Fatalf("probe-panic recovery did not invalidate startupTextScale layout: before=%v after=%v", hProbeBefore, hProbeAfter)
		}

		// 3. detachOldPlatform runs all 6 services unconditionally even when WatchSystemPreferences(nil) and Clipboard panic.
		appDet := NewApp()
		defer appDet.closeApp()
		oldFull := &sysEnvFullDetachPlatform{
			panicOnClip: "old-clip-boom",
		}
		oldFull.snap = platform.SystemPreferencesSnapshot{Dark: false}
		oldFull.panicOnClose = [3]any{"old-prefs-boom", nil, nil}
		appDet.attachPlatform(oldFull)
		pv = expectPanic(t, "detachOldPlatform 6-service panic", func() {
			appDet.attachPlatform(&sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}})
		})
		if pv != "old-prefs-boom" {
			t.Fatalf("detachOldPlatform panic = %v, want old-prefs-boom", pv)
		}
		if oldFull.detachPrefs != 1 || oldFull.detachApp != 1 || oldFull.detachLoc != 1 ||
			oldFull.detachClip != 1 || oldFull.detachAsync != 1 || oldFull.detachAct != 1 {
			t.Fatalf("detachOldPlatform did not detach all 6 services once: prefs=%d app=%d loc=%d clip=%d async=%d act=%d",
				oldFull.detachPrefs, oldFull.detachApp, oldFull.detachLoc,
				oldFull.detachClip, oldFull.detachAsync, oldFull.detachAct)
		}

		// 4. rollbackSystemWatchersIfUncommitted preserves original probe panic when rollback detach also panics,
		// AND propagates abort-triggered rollback watcher panic while clearing pendingRebind.
		appRb := NewApp()
		defer appRb.closeApp()
		bothPanic := &sysEnvRichPlatform{
			panicOnClose: [3]any{"rb-detach-boom", nil, nil},
			onProbePrefs: func() { panic("rb-orig-boom") },
		}
		pv = expectPanic(t, "rollback preserves original panic", func() {
			appRb.attachPlatform(bothPanic)
		})
		if pv != "rb-orig-boom" {
			t.Fatalf("rollback panic = %v, want rb-orig-boom", pv)
		}
		if bothPanic.detachPrefs != 1 || bothPanic.detachApp != 1 || bothPanic.detachLoc != 1 {
			t.Fatalf("rollback did not detach all 3 system watchers: %d/%d/%d",
				bothPanic.detachPrefs, bothPanic.detachApp, bothPanic.detachLoc)
		}

		nextTarget := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		abortDetachPanic := &sysEnvRichPlatform{
			panicOnClose: [3]any{"abort-rollback-boom", nil, nil},
		}
		abortDetachPanic.onWatchPrefs = func(func()) {
			appRb.attachPlatform(nextTarget)
		}
		pv = expectPanic(t, "abort-triggered rollback detach panic propagates", func() {
			appRb.attachPlatform(abortDetachPanic)
		})
		if pv != "abort-rollback-boom" {
			t.Fatalf("abort rollback panic = %v, want abort-rollback-boom", pv)
		}
		if env := appRb.sysEnv.Load(); env.pendingRebind || env.pendingRebindPlat != nil || env.watchersInstalled {
			t.Fatalf("abort rollback panic left stale state: pending=%v installed=%v", env.pendingRebind, env.watchersInstalled)
		}
		appRb.attachPlatform(nextTarget)
		if appRb.SystemPreferences().Appearance != AppearanceDark {
			t.Fatalf("subsequent attachPlatform after rollback panic failed: %+v", appRb.SystemPreferences())
		}
	})
}

func TestSystemOutboxCoalesce32CapUnwindAndConstSources(t *testing.T) {
	t.Run("batch_dark_to_light_coalesces_to_latest_snapshot", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var deliveries []SystemPreferences
		app.OnSystemPreferencesChange(func(p SystemPreferences) {
			if p != app.SystemPreferences() {
				t.Errorf("callback snapshot %+v != live getter %+v", p, app.SystemPreferences())
			}
			deliveries = append(deliveries, p)
		})
		dark := defaultSystemPreferences()
		dark.Appearance = AppearanceDark
		light := defaultSystemPreferences()
		light.Appearance = AppearanceLight
		light.BoldText = true

		app.Batch(func() {
			app.applySystemPreferences(dark, platform.MotionFull, true)
			app.applySystemPreferences(light, platform.MotionFull, true)
			if len(deliveries) != 0 {
				t.Fatalf("callback fired inside Batch: %+v", deliveries)
			}
		})
		app.drainPost()
		if len(deliveries) != 1 || deliveries[0].Appearance != AppearanceLight || !deliveries[0].BoldText {
			t.Fatalf("Batch deliveries = %+v, want single coalesced Light+BoldText snapshot", deliveries)
		}
	})

	t.Run("outbox_31_32_33_step_breaker", func(t *testing.T) {
		runSteps := func(targetCalls int) (calls int, errs []error) {
			app := NewApp()
			defer app.closeApp()
			app.OnError(func(err error) { errs = append(errs, err) })
			app.OnSystemPreferencesChange(func(p SystemPreferences) {
				calls++
				if calls < targetCalls {
					next := p
					if next.Appearance == AppearanceLight {
						next.Appearance = AppearanceDark
					} else {
						next.Appearance = AppearanceLight
					}
					app.applySystemPreferences(next, platform.MotionFull, true)
				}
			})
			start := defaultSystemPreferences()
			start.Appearance = AppearanceDark
			app.applySystemPreferences(start, platform.MotionFull, true)
			app.drainPost()
			return calls, errs
		}

		if calls, errs := runSteps(31); calls != 31 || len(errs) != 0 {
			t.Fatalf("31 steps: calls=%d errs=%v", calls, errs)
		}
		if calls, errs := runSteps(32); calls != 32 || len(errs) != 0 {
			t.Fatalf("32 steps: calls=%d errs=%v", calls, errs)
		}
		calls, errs := runSteps(33)
		if calls != 32 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "exceeded 32 steps") {
			t.Fatalf("33 steps: calls=%d errs=%v, want 32 calls + 1 breaker error", calls, errs)
		}
	})

	t.Run("schedulePost_runaway_breaker_clears_outboxPostScheduled", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var errs []error
		app.OnError(func(err error) { errs = append(errs, err) })
		env := app.ensureSysEnv()
		env.outboxPostScheduled = true
		app.postQueue = append(app.postQueue, app.runScheduledSystemOutboxes)
		app.postHook = func() {
			// Do not drain postQueue so schedulePost hits maxEffectFlushDepth and resets queues.
			app.postScheduled = false
		}
		app.schedulePost(false)
		app.postHook = nil
		if env.outboxPostScheduled {
			t.Fatal("schedulePost runaway breaker failed to clear outboxPostScheduled")
		}
		// Verify future outbox notifications still schedule and deliver normally.
		delivered := 0
		app.OnSystemPreferencesChange(func(SystemPreferences) { delivered++ })
		next := defaultSystemPreferences()
		next.BoldText = true
		app.Batch(func() {
			app.applySystemPreferences(next, platform.MotionFull, true)
		})
		app.drainPost()
		if delivered != 1 {
			t.Fatalf("post-breaker delivered = %d, want 1", delivered)
		}
	})

	t.Run("sync_postHook_panic_unwind_preserves_panic_no_reentry_and_delivers_tail", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		app.postHook = func() { app.drainPost() }

		var seen []bool
		shouldPanic := true
		app.OnSystemPreferencesChange(func(p SystemPreferences) {
			seen = append(seen, p.BoldText)
			if shouldPanic {
				shouldPanic = false
				tail := p
				tail.BoldText = false
				tail.HighContrast = true
				app.applySystemPreferences(tail, platform.MotionFull, true)
				panic("cb-unwind-boom")
			}
		})
		first := defaultSystemPreferences()
		first.BoldText = true
		rec := expectPanic(t, "callback unwind panic", func() {
			app.applySystemPreferences(first, platform.MotionFull, true)
		})
		if rec != "cb-unwind-boom" {
			t.Fatalf("panic = %v, want cb-unwind-boom", rec)
		}
		// Callback must NOT have reentered during unwind.
		if !slices.Equal(seen, []bool{true}) {
			t.Fatalf("seen during unwind = %v, want [true]", seen)
		}
		// Draining post queue after unwind delivers the tail item.
		app.drainPost()
		if !slices.Equal(seen, []bool{true, false}) {
			t.Fatalf("seen after post-unwind drain = %v, want [true, false]", seen)
		}

		// Also verify a panicking postHook during unwind is caught and does not swallow original panic.
		app2 := NewApp()
		defer app2.closeApp()
		app2.postHook = func() { panic("postHook-unwind-boom") }
		armed := true
		app2.OnSystemPreferencesChange(func(p SystemPreferences) {
			if armed {
				armed = false
				tail := p
				tail.BoldText = false
				app2.applySystemPreferences(tail, platform.MotionFull, true)
				panic("orig-cb-boom")
			}
		})
		rec2 := expectPanic(t, "postHook panic on unwind", func() {
			app2.applySystemPreferences(first, platform.MotionFull, true)
		})
		if rec2 != "orig-cb-boom" {
			t.Fatalf("original panic swallowed: got %v, want orig-cb-boom", rec2)
		}
		app2.postHook = nil
		app2.drainPost()
		hookErrs := app2.errLedger.entries
		if len(hookErrs) == 0 || !strings.Contains(hookErrs[0].Error(), "postHook panic during unwind") {
			t.Fatalf("expected recorded postHook unwind error, got %v", hookErrs)
		}
	})

	t.Run("cold_first_PreferenceSources_subscribes_verifyReadOnly_const_and_cross_thread", func(t *testing.T) {
		// 1. Cold verifyReadOnly returns constReadSource without allocating sysEnv; sameOracleSource has 0 panic.
		coldApp := NewApp()
		defer coldApp.closeApp()
		var cs1, cs2 SystemPreferenceSources
		var cl1, cl2 ReadSource[Locale]
		coldApp.withPhase(phaseVerifyReadOnly, func() {
			cs1 = coldApp.PreferenceSources()
			cs2 = coldApp.PreferenceSources()
			cl1 = coldApp.LocaleSource()
			cl2 = coldApp.LocaleSource()
		})
		if coldApp.sysEnv.Load() != nil {
			t.Fatal("PreferenceSources/LocaleSource during verifyReadOnly allocated sysEnv")
		}
		if !sameOracleSource(cs1.Appearance, cs2.Appearance) ||
			!sameOracleSource(cs1.AccentColor, cs2.AccentColor) ||
			!sameOracleSource(cs1.TextScale, cs2.TextScale) {
			t.Fatal("sameOracleSource on constReadSource returned false")
		}
		if !sameOracleSource(cl1, cl2) {
			t.Fatal("sameOracleSource on constLocaleSource returned false")
		}
		if !localeEqual(cl1.Peek(), Locale{}) || !localeEqual(cl1.Get(nil), Locale{}) {
			t.Fatalf("constLocaleSource returned non-zero locale: peek=%+v get=%+v", cl1.Peek(), cl1.Get(nil))
		}
		if !localeEqual((*App)(nil).LocaleSource().Peek(), Locale{}) {
			t.Fatal("nil App LocaleSource().Peek() returned non-zero locale")
		}
		if !localeEqual((*App)(nil).SystemLocale(), Locale{}) {
			t.Fatal("nil App SystemLocale() returned non-zero locale")
		}

		// 2. Cold live PreferenceSources allocates sysEnv and creates a real reactive subscription.
		sources := coldApp.PreferenceSources()
		if coldApp.sysEnv.Load() == nil {
			t.Fatal("cold live PreferenceSources did not allocate sysEnv")
		}
		if !sameOracleSource(sources.Appearance, coldApp.PreferenceSources().Appearance) {
			t.Fatal("sameOracleSource on readOnlyState returned false")
		}
		locSrc := coldApp.LocaleSource()
		if !sameOracleSource(locSrc, coldApp.LocaleSource()) {
			t.Fatal("sameOracleSource on readOnlyLocaleSource returned false")
		}
		var observed []Appearance
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    coldApp,
			Width:  80,
			Height: 40,
			Root: Func(func(cx *Cx) Element {
				got := sources.Appearance.Get(cx)
				if !cx.app.isVerifyReadOnly() {
					observed = append(observed, got)
				}
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		defer hc.Close()
		hc.Frame()
		dark := defaultSystemPreferences()
		dark.Appearance = AppearanceDark
		coldApp.applySystemPreferences(dark, platform.MotionFull, true)
		hc.Frame()
		if !slices.Equal(observed, []Appearance{AppearanceLight, AppearanceDark}) {
			t.Fatalf("cold PreferenceSources reactive deliveries = %v, want [Light Dark]", observed)
		}

		// 3. Cross-goroutine checkUIThread panics on App env readers (active under race / ambi_dev).
		if unsafe.Sizeof(threadGuard{}) > 0 {
			cases := []struct {
				op string
				fn func()
			}{
				{"App.SystemPreferences", func() { _ = coldApp.SystemPreferences() }},
				{"App.PreferenceSources", func() { _ = coldApp.PreferenceSources() }},
				{"App.ReducedMotion", func() { _ = coldApp.ReducedMotion() }},
				{"App.SystemLocale", func() { _ = coldApp.SystemLocale() }},
				{"App.LocaleSource", func() { _ = coldApp.LocaleSource() }},
			}
			var wg sync.WaitGroup
			for _, tc := range cases {
				wg.Go(func() {
					var pv any
					func() {
						defer func() { pv = recover() }()
						tc.fn()
					}()
					want := lifecyclePhaseError{op: tc.op, phase: "non-UI thread"}
					if pv != want {
						t.Errorf("cross-thread %s panic = %#v, want %#v", tc.op, pv, want)
					}
				})
			}
			wg.Wait()
		}
	})
}
