package core

import (
	"math"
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

	probeStartupCalls int
	probePrefsCalls   int
	probeLocCalls     int

	onWatchPrefs   func(fn func())
	onWatchLoc     func(fn func())
	onProbeStartup func()
	onProbePrefs   func()
	onProbeLoc     func()
	panicOnClose   [3]any
}

func (p *sysEnvRichPlatform) SystemPreferences() platform.SystemPreferencesSnapshot {
	p.mu.Lock()
	p.probePrefsCalls++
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
	hook := p.onWatchLoc
	p.mu.Unlock()
	if hook != nil {
		hook(fn)
	}
}

func (p *sysEnvRichPlatform) SystemLocale() platform.LocaleSnapshot {
	p.mu.Lock()
	p.probeLocCalls++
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
	detachClip      int
	detachAsync     int
	detachAct       int
	asyncCalls      int
	identityCalls   int
	actCalls        int
	lastAsyncNonNil bool
	lastActNonNil   bool
	onSetAsync      func(fn func(platform.ClipboardWriteResult))
	onDetachAsync   func()
	onWatchClip     func(fn func())
	onSetIdentity   func(id platform.AppIdentity)
	onSetAct        func(fn func(platform.ActivationPayload))
	panicOnClip     any
	panicOnAsync    any
	panicOnAct      any
}

func (p *sysEnvFullDetachPlatform) WatchClipboard(fn func()) {
	if fn == nil {
		p.detachClip++
		if p.panicOnClip != nil {
			panic(p.panicOnClip)
		}
		return
	}
	if p.onWatchClip != nil {
		p.onWatchClip(fn)
	}
}

func (p *sysEnvFullDetachPlatform) SetClipboardWriteHandler(fn func(platform.ClipboardWriteResult)) {
	if fn == nil {
		p.lastAsyncNonNil = false
		p.detachAsync++
		if p.onDetachAsync != nil {
			p.onDetachAsync()
		}
		if p.panicOnAsync != nil {
			panic(p.panicOnAsync)
		}
		return
	}
	p.asyncCalls++
	p.lastAsyncNonNil = true
	if p.onSetAsync != nil {
		p.onSetAsync(fn)
	}
}

type sysEnvIdentityOnlyPlatform struct {
	stubPlainPlatform
	onSetIdentity func(id platform.AppIdentity)
}

func (p *sysEnvIdentityOnlyPlatform) SetIdentity(id platform.AppIdentity) {
	if p.onSetIdentity != nil {
		p.onSetIdentity(id)
	}
}

func (p *sysEnvFullDetachPlatform) SetIdentity(id platform.AppIdentity) {
	p.identityCalls++
	if p.onSetIdentity != nil {
		p.onSetIdentity(id)
	}
}

func (p *sysEnvFullDetachPlatform) SetActivationHandler(fn func(platform.ActivationPayload)) {
	if fn == nil {
		p.lastActNonNil = false
		p.detachAct++
		if p.panicOnAct != nil {
			panic(p.panicOnAct)
		}
		return
	}
	p.actCalls++
	p.lastActNonNil = true
	if p.onSetAct != nil {
		p.onSetAct(fn)
	}
}

func (p *sysEnvRichPlatform) StartupTextScaleFactor() float32 {
	p.mu.Lock()
	p.probeStartupCalls++
	hook := p.onProbeStartup
	scale := p.startupScale
	p.mu.Unlock()
	if hook != nil {
		hook()
	}
	return scale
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
		wantRatio := float32(2.0 / 1.5)
		if got := app.layoutTextScale(); got != wantRatio {
			t.Fatalf("layoutTextScale = %v, want %v", got, wantRatio)
		}
		if got := app.SystemPreferences().TextScale; got != 2.0 {
			t.Fatalf("SystemPreferences().TextScale = %v, want raw OS 2.0 (D4675)", got)
		}
		if got := app.PreferenceSources().TextScale.Peek(); got != wantRatio {
			t.Fatalf("PreferenceSources().TextScale = %v, want E/B %v (D4675)", got, wantRatio)
		}
		offCx := &Cx{app: app, offline: &offlineNodeCtx{}}
		if got := offCx.TextScale(); got != wantRatio {
			t.Fatalf("offline Cx.TextScale() = %v, want E/B %v (D4675)", got, wantRatio)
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
		// Legacy basic platform fallback with DarkAppearance() == true.
		basicDark := &sysEnvBasicPlatform{
			dark:        true,
			motion:      platform.MotionFull,
			doubleClick: 500 * time.Millisecond,
		}
		app.attachPlatform(basicDark)
		if gotDark := app.SystemPreferences(); gotDark.Appearance != AppearanceDark || gotDark.ReducedMotion {
			t.Fatalf("basic dark fallback mismatch: %+v", gotDark)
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

	t.Run("probe_panic_cleanup_and_stale_or_worker_callback_filtering", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		good := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: false, TextScale: 1.0}}
		app.attachPlatform(good)
		staleGoodCb := good.prefsWatcher

		bad := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		var badDeferredCb func()
		bad.onWatchPrefs = func(fn func()) {
			badDeferredCb = fn
			fn() // queued via postExternal with bad's pre-cleanup epoch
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
		if env.attaching || env.installedServices != 0 || app.plat != nil || bad.detachPrefs != 1 || bad.detachApp != 0 || bad.detachLoc != 1 {
			t.Fatalf("unidirectional probe panic cleanup failed: attaching=%v services=%v plat=%p badDetach=%d/%d/%d",
				env.attaching, env.installedServices, app.plat, bad.detachPrefs, bad.detachApp, bad.detachLoc)
		}
		// Deferred callback from bad (stale platform/epoch) and staleGoodCb (detached old platform) must be ignored.
		bad.onProbePrefs = nil
		good.mu.Lock()
		good.snap.Dark = true
		good.mu.Unlock()
		app.drainExternalPosts()
		staleGoodCb()
		if badDeferredCb != nil {
			badDeferredCb()
		}
		app.drainExternalPosts()
		if app.SystemPreferences().Appearance != AppearanceLight {
			t.Fatalf("stale callback mutated preferences: %+v", app.SystemPreferences())
		}
		// Reattaching good cleanly resumes live watcher updates.
		app.attachPlatform(good)
		good.mu.Lock()
		good.snap.Dark = false
		good.mu.Unlock()
		good.firePrefsWatcher()
		app.drainExternalPosts()
		if app.SystemPreferences().Appearance != AppearanceLight {
			t.Fatalf("reattached good watcher did not update preferences: %+v", app.SystemPreferences())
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
		if platPanic.detachPrefs != 1 || platPanic.detachApp != 0 || platPanic.detachLoc != 1 {
			t.Fatalf("expected installed watchers independently detached without unused WatchAppearance: prefs=%d app=%d loc=%d",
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
		hotApp.applySystemPreferences(defaultSystemPreferences(), true)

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
			app1.applySystemPreferences(pDark, true)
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
		genBefore := hc2.win.pipeline.fonts.Generation()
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
		if hc2.win.pipeline.fonts.Generation() <= genBefore {
			t.Fatalf("shared fonts not synced before Batch-exit panic: gen=%d <= %d", hc2.win.pipeline.fonts.Generation(), genBefore)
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

	t.Run("U_P1_2_R_P1_2_startup_scale_abort_panic_invalidation_6_service_detach_and_cleanup", func(t *testing.T) {
		// 1. Cap-16 rebind abort unidirectionally tears down to clean unbound state (a.plat == nil,
		// zero leaked services, startupTextScale == 1.0, layoutTextScale == 2.0, invalidated geometry, passing Oracle).
		appCap := NewApp()
		defer appCap.closeApp()
		unsubCap := appCap.OnClipboardChange(func(DataFormat) {})
		defer unsubCap()
		var capLiveScale float32
		hcCap := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appCap,
			Width:  260,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					capLiveScale = cx.TextScale()
				}
				return Text("Startup baseline text").ID("cap-txt").Style(NewStyle().FontSize(16).Build())
			}),
		})
		defer hcCap.Close()
		pStart := &sysEnvFullDetachPlatform{}
		pStart.snap = platform.SystemPreferencesSnapshot{TextScale: 2.0}
		pStart.startupScale = 2.0
		pStart.locSnap = platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"}
		appCap.attachPlatform(pStart)
		hcCap.Frame()
		if err := hcCap.VerifyIncremental(); err != nil {
			t.Fatalf("initial startup baseline VerifyIncremental: %v", err)
		}
		if capLiveScale != 1.0 || appCap.PreferenceSources().TextScale.Peek() != 1.0 {
			t.Fatalf("initial cap live/source TextScale = %v/%v, want 1.0/1.0", capLiveScale, appCap.PreferenceSources().TextScale.Peek())
		}
		hBefore := findNodeByID(hcCap.win.pipeline.tree.rootNode(), "cap-txt").bounds.Height
		loopPlat := &sysEnvFullDetachPlatform{}
		loopPlat.snap = platform.SystemPreferencesSnapshot{TextScale: 2.0}
		loopPlat.onWatchPrefs = func(func()) {
			appCap.attachPlatform(loopPlat)
		}
		appCap.attachPlatform(loopPlat)
		if appCap.plat != nil {
			t.Fatalf("cap-16 abort did not clear a.plat: got %p, want nil", appCap.plat)
		}
		if got := appCap.startupTextScaleFactor(); got != 1.0 {
			t.Fatalf("cap-16 abort startupTextScaleFactor = %v, want 1.0", got)
		}
		if got := appCap.layoutTextScale(); got != 2.0 {
			t.Fatalf("cap-16 abort layoutTextScale = %v, want 2.0", got)
		}
		if got := appCap.PreferenceSources().TextScale.Peek(); got != 2.0 {
			t.Fatalf("cap-16 abort PreferenceSources().TextScale = %v, want 2.0 (D4675)", got)
		}
		wantLoopDetaches := maxAttachPlatformRebinds + 1
		if loopPlat.lastAsyncNonNil || loopPlat.lastActNonNil ||
			loopPlat.detachAsync != wantLoopDetaches || loopPlat.detachClip != wantLoopDetaches ||
			loopPlat.detachAct != wantLoopDetaches || loopPlat.detachPrefs != wantLoopDetaches ||
			loopPlat.detachApp != 0 || loopPlat.detachLoc != 0 {
			t.Fatalf("cap-16 abort leaked or over-detached loopPlat services: asyncNonNil=%v actNonNil=%v detach=%d/%d/%d/%d/%d/%d want %d",
				loopPlat.lastAsyncNonNil, loopPlat.lastActNonNil,
				loopPlat.detachAsync, loopPlat.detachClip, loopPlat.detachAct,
				loopPlat.detachPrefs, loopPlat.detachApp, loopPlat.detachLoc, wantLoopDetaches)
		}
		hcCap.Frame()
		if err := hcCap.VerifyIncremental(); err != nil {
			t.Fatalf("cap-16 abort VerifyIncremental: %v", err)
		}
		if capLiveScale != 2.0 {
			t.Fatalf("cap-16 abort live Cx.TextScale() subscriber = %v, want 2.0 (D4675)", capLiveScale)
		}
		hAfter := findNodeByID(hcCap.win.pipeline.tree.rootNode(), "cap-txt").bounds.Height
		if !(hAfter > hBefore*1.5) {
			t.Fatalf("cap-16 abort did not invalidate reset startupTextScale layout: before=%v after=%v", hBefore, hAfter)
		}
		// Detached pStart watcher must be ignored.
		pStart.mu.Lock()
		pStart.snap.Dark = true
		pStart.mu.Unlock()
		pStart.firePrefsWatcher()
		appCap.drainPost()
		if appCap.SystemPreferences().Appearance != AppearanceLight {
			t.Fatalf("detached pStart watcher mutated preferences after cap-16 abort: %+v", appCap.SystemPreferences())
		}

		// 2. Probe-panic unidirectional cleanup with TextScale=2, StartupTextScaleFactor=2 resets to clean unbound state,
		// invalidates text layout, refreshes PreferenceSources().TextScale & live Cx.TextScale() subscribers, wakes live window on unwind, passes Oracle, and ignores stale P1 callbacks.
		appProbe := NewApp()
		defer appProbe.closeApp()
		var probeLiveScale float32
		hcProbe := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appProbe,
			Width:  260,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					probeLiveScale = cx.TextScale()
				}
				return Text("Startup panic text").ID("probe-txt").Style(NewStyle().FontSize(16).Build())
			}),
		})
		defer hcProbe.Close()
		p1 := &sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
			startupScale: 2.0,
			locSnap:      platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
		}
		appProbe.attachPlatform(p1)
		hcProbe.Frame()
		if probeLiveScale != 1.0 || appProbe.PreferenceSources().TextScale.Peek() != 1.0 {
			t.Fatalf("initial probe live/source TextScale = %v/%v, want 1.0/1.0", probeLiveScale, appProbe.PreferenceSources().TextScale.Peek())
		}
		probeWakes := 0
		hcProbe.win.setOnNeedsFrame(func() { probeWakes++ })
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
		if appProbe.plat != nil {
			t.Fatalf("probe panic did not leave clean unbound state: got %p, want nil", appProbe.plat)
		}
		if got := appProbe.startupTextScaleFactor(); got != 1.0 {
			t.Fatalf("probe panic startupTextScaleFactor = %v, want 1.0", got)
		}
		if got := appProbe.layoutTextScale(); got != 2.0 {
			t.Fatalf("probe panic layoutTextScale = %v, want 2.0", got)
		}
		if got := appProbe.PreferenceSources().TextScale.Peek(); got != 2.0 {
			t.Fatalf("probe panic PreferenceSources().TextScale = %v, want 2.0 (D4675)", got)
		}
		if badProbe.detachPrefs != 1 || badProbe.detachApp != 0 || badProbe.detachLoc != 1 {
			t.Fatalf("badProbe watchers detach mismatch: %d/%d/%d, want 1/0/1", badProbe.detachPrefs, badProbe.detachApp, badProbe.detachLoc)
		}
		if probeWakes == 0 {
			t.Fatal("probe panic unwind did not wake visible window after startupTextScale invalidation")
		}
		hcProbe.Frame()
		if err := hcProbe.VerifyIncremental(); err != nil {
			t.Fatalf("probe-panic recovery VerifyIncremental: %v", err)
		}
		if probeLiveScale != 2.0 {
			t.Fatalf("probe panic live Cx.TextScale() subscriber = %v, want 2.0 (D4675)", probeLiveScale)
		}
		hProbeAfter := findNodeByID(hcProbe.win.pipeline.tree.rootNode(), "probe-txt").bounds.Height
		if !(hProbeAfter > hProbeBefore*1.5) {
			t.Fatalf("probe-panic cleanup did not invalidate text geometry: before=%v after=%v", hProbeBefore, hProbeAfter)
		}
		p1.mu.Lock()
		p1.snap.Dark = true
		p1.mu.Unlock()
		p1.firePrefsWatcher()
		appProbe.drainPost()
		if appProbe.SystemPreferences().Appearance != AppearanceLight {
			t.Fatalf("detached P1 prefs watcher mutated preferences after probe panic: %+v", appProbe.SystemPreferences())
		}

		// 3. detachOldPlatform detaches ONLY installed services/watchers (no WatchClipboard(nil) when unsubscribed;
		// WatchClipboard(nil) detached once when subscribed even if WatchSystemPreferences(nil) and Clipboard panic),
		// leaves unmounted new platform untouched, and leaves clean a.plat == nil.
		appDet := NewApp()
		defer appDet.closeApp()
		oldFull := &sysEnvFullDetachPlatform{}
		oldFull.snap = platform.SystemPreferencesSnapshot{Dark: false, TextScale: 2.0}
		oldFull.startupScale = 2.0
		oldFull.panicOnClose = [3]any{"old-prefs-boom", nil, nil}
		appDet.attachPlatform(oldFull)
		unmountedNext := &sysEnvFullDetachPlatform{}
		unmountedNext.snap = platform.SystemPreferencesSnapshot{Dark: true}
		pv = expectPanic(t, "detachOldPlatform unsubscribed installed services panic", func() {
			appDet.attachPlatform(unmountedNext)
		})
		if pv != "old-prefs-boom" {
			t.Fatalf("detachOldPlatform panic = %v, want old-prefs-boom", pv)
		}
		if oldFull.detachPrefs != 1 || oldFull.detachApp != 0 || oldFull.detachLoc != 1 ||
			oldFull.detachClip != 0 || oldFull.detachAsync != 1 || oldFull.detachAct != 1 {
			t.Fatalf("detachOldPlatform unsubscribed sink counts mismatch: prefs=%d app=%d loc=%d clip=%d async=%d act=%d",
				oldFull.detachPrefs, oldFull.detachApp, oldFull.detachLoc,
				oldFull.detachClip, oldFull.detachAsync, oldFull.detachAct)
		}
		if appDet.plat != nil || appDet.startupTextScaleFactor() != 1.0 || appDet.layoutTextScale() != 2.0 {
			t.Fatalf("detachOldPlatform panic did not clear binding state: plat=%p scale=%v layout=%v",
				appDet.plat, appDet.startupTextScaleFactor(), appDet.layoutTextScale())
		}
		if unmountedNext.asyncCalls != 0 || unmountedNext.actCalls != 0 || unmountedNext.watchPrefsCalls != 0 || unmountedNext.detachPrefs != 0 {
			t.Fatalf("unmounted new platform was touched during detachOldPlatform panic: async=%d act=%d watch=%d detach=%d",
				unmountedNext.asyncCalls, unmountedNext.actCalls, unmountedNext.watchPrefsCalls, unmountedNext.detachPrefs)
		}

		// Symmetric subscribed case: OnClipboardChange subscribed -> WatchClipboard(nil) detached once alongside other sinks.
		appDetSub := NewApp()
		defer appDetSub.closeApp()
		unsubDet := appDetSub.OnClipboardChange(func(DataFormat) {})
		defer unsubDet()
		oldSub := &sysEnvFullDetachPlatform{
			panicOnClip: "old-clip-boom",
		}
		oldSub.snap = platform.SystemPreferencesSnapshot{Dark: false}
		oldSub.panicOnClose = [3]any{"old-sub-prefs-boom", nil, nil}
		appDetSub.attachPlatform(oldSub)
		pv = expectPanic(t, "detachOldPlatform subscribed services panic", func() {
			appDetSub.attachPlatform(&sysEnvFullDetachPlatform{})
		})
		if pv != "old-sub-prefs-boom" {
			t.Fatalf("detachOldPlatform subscribed panic = %v, want old-sub-prefs-boom", pv)
		}
		if oldSub.detachPrefs != 1 || oldSub.detachApp != 0 || oldSub.detachLoc != 1 ||
			oldSub.detachClip != 1 || oldSub.detachAsync != 1 || oldSub.detachAct != 1 {
			t.Fatalf("detachOldPlatform subscribed sink counts mismatch: prefs=%d app=%d loc=%d clip=%d async=%d act=%d",
				oldSub.detachPrefs, oldSub.detachApp, oldSub.detachLoc,
				oldSub.detachClip, oldSub.detachAsync, oldSub.detachAct)
		}

		// 4. Uncommitted cleanup preserves original probe panic when detach also panics,
		// AND propagates abort-triggered detach panic while clearing pendingRebind.
		appRb := NewApp()
		defer appRb.closeApp()
		bothPanic := &sysEnvRichPlatform{
			panicOnClose: [3]any{"rb-detach-boom", nil, nil},
			onProbePrefs: func() { panic("rb-orig-boom") },
		}
		pv = expectPanic(t, "cleanup preserves original panic", func() {
			appRb.attachPlatform(bothPanic)
		})
		if pv != "rb-orig-boom" {
			t.Fatalf("cleanup panic = %v, want rb-orig-boom", pv)
		}
		if bothPanic.detachPrefs != 1 || bothPanic.detachApp != 0 || bothPanic.detachLoc != 1 {
			t.Fatalf("cleanup did not detach installed watchers cleanly: %d/%d/%d, want 1/0/1",
				bothPanic.detachPrefs, bothPanic.detachApp, bothPanic.detachLoc)
		}

		nextTarget := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		abortDetachPanic := &sysEnvRichPlatform{
			panicOnClose: [3]any{"abort-rollback-boom", nil, nil},
		}
		abortDetachPanic.onWatchPrefs = func(func()) {
			appRb.attachPlatform(nextTarget)
		}
		pv = expectPanic(t, "abort-triggered detach panic propagates", func() {
			appRb.attachPlatform(abortDetachPanic)
		})
		if pv != "abort-rollback-boom" {
			t.Fatalf("abort detach panic = %v, want abort-rollback-boom", pv)
		}
		if env := appRb.sysEnv.Load(); env.pendingRebind || env.pendingRebindPlat != nil || env.installedServices != 0 || appRb.plat != nil {
			t.Fatalf("abort detach panic left stale state: pending=%v services=%v plat=%p", env.pendingRebind, env.installedServices, appRb.plat)
		}
		appRb.attachPlatform(nextTarget)
		if appRb.SystemPreferences().Appearance != AppearanceDark {
			t.Fatalf("subsequent attachPlatform after detach panic failed: %+v", appRb.SystemPreferences())
		}
	})

	t.Run("U_P1_1_outbound_isAttachAborted_guards_and_post_close_detach", func(t *testing.T) {
		// (a1) Reentrant closeApp inside SetClipboardWriteHandler detaches nil and skips remaining services/watchers.
		appCloseClip := NewApp()
		appCloseClip.ensureSysOps().identity = AppIdentity{ID: "com.ambi.clip", Name: "Clip", Version: "1.0"}
		pCloseClip := &sysEnvFullDetachPlatform{
			onSetAsync: func(func(platform.ClipboardWriteResult)) {
				appCloseClip.closeApp()
			},
		}
		appCloseClip.attachPlatform(pCloseClip)
		if pCloseClip.lastAsyncNonNil || pCloseClip.detachAsync != 2 || pCloseClip.detachAct != 0 || pCloseClip.identityCalls != 0 || pCloseClip.actCalls != 0 || pCloseClip.watchPrefsCalls != 0 {
			t.Fatalf("closeApp inside SetClipboardWriteHandler leaked/continued: lastNonNil=%v detachAsync=%d detachAct=%d id=%d act=%d prefs=%d",
				pCloseClip.lastAsyncNonNil, pCloseClip.detachAsync, pCloseClip.detachAct, pCloseClip.identityCalls, pCloseClip.actCalls, pCloseClip.watchPrefsCalls)
		}

		// (a2) Reentrant attachPlatform(p2) inside SetClipboardWriteHandler aborts before clipboard watcher/identity/activation.
		appRebindClip := NewApp()
		defer appRebindClip.closeApp()
		appRebindClip.ensureSysOps().identity = AppIdentity{ID: "com.ambi.clip2", Name: "Clip2", Version: "1.0"}
		pClipTarget := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		pRebindClip := &sysEnvFullDetachPlatform{
			onSetAsync: func(func(platform.ClipboardWriteResult)) {
				appRebindClip.attachPlatform(pClipTarget)
			},
		}
		appRebindClip.attachPlatform(pRebindClip)
		if appRebindClip.plat != pClipTarget || pRebindClip.identityCalls != 0 || pRebindClip.actCalls != 0 || pRebindClip.watchPrefsCalls != 0 {
			t.Fatalf("rebind inside SetClipboardWriteHandler continued on stale plat: plat=%p id=%d act=%d prefs=%d",
				appRebindClip.plat, pRebindClip.identityCalls, pRebindClip.actCalls, pRebindClip.watchPrefsCalls)
		}

		// (a3) Reentrant closeApp inside SetIdentity skips SetActivationHandler and WatchSystemPreferences.
		appCloseID := NewApp()
		appCloseID.ensureSysOps().identity = AppIdentity{ID: "com.ambi.id", Name: "ID", Version: "1.0"}
		pCloseID := &sysEnvFullDetachPlatform{
			onSetIdentity: func(platform.AppIdentity) {
				appCloseID.closeApp()
			},
		}
		appCloseID.attachPlatform(pCloseID)
		if pCloseID.identityCalls != 1 || pCloseID.actCalls != 0 || pCloseID.detachAct != 0 || pCloseID.detachAsync != 1 || pCloseID.watchPrefsCalls != 0 {
			t.Fatalf("closeApp inside SetIdentity did not guard uninstalled ActivationPlatform: id=%d act=%d detachAct=%d detachAsync=%d prefs=%d",
				pCloseID.identityCalls, pCloseID.actCalls, pCloseID.detachAct, pCloseID.detachAsync, pCloseID.watchPrefsCalls)
		}

		// (b) Reentrant closeApp inside SetActivationHandler immediately detaches nil and skips system watchers.
		appCloseAct := NewApp()
		appCloseAct.ensureSysOps().identity = AppIdentity{ID: "com.ambi.act", Name: "Act", Version: "1.0"}
		pCloseAct := &sysEnvFullDetachPlatform{
			onSetAct: func(func(platform.ActivationPayload)) {
				appCloseAct.closeApp()
			},
		}
		appCloseAct.attachPlatform(pCloseAct)
		if pCloseAct.lastActNonNil || pCloseAct.detachAct != 2 || pCloseAct.detachAsync != 1 || pCloseAct.watchPrefsCalls != 0 {
			t.Fatalf("closeApp inside SetActivationHandler detach mismatch: lastNonNil=%v detachAct=%d detachAsync=%d prefs=%d",
				pCloseAct.lastActNonNil, pCloseAct.detachAct, pCloseAct.detachAsync, pCloseAct.watchPrefsCalls)
		}

		// (b2) P1-2: closeApp when WatchClipboard(nil) panics must still detach SetClipboardWriteHandler(nil) and merge panics.
		appClipCloseBoom := NewApp()
		unsubClipClose := appClipCloseBoom.OnClipboardChange(func(DataFormat) {})
		defer unsubClipClose()
		pClipCloseBoom := &sysEnvFullDetachPlatform{
			panicOnClip: "close-watch-clip-boom",
		}
		appClipCloseBoom.attachPlatform(pClipCloseBoom)
		pvClipClose := expectPanic(t, "closeApp WatchClipboard(nil) panic still detaches AsyncClipboard", func() {
			appClipCloseBoom.closeApp()
		})
		if pvClipClose != "close-watch-clip-boom" {
			t.Fatalf("closeApp panic = %v, want close-watch-clip-boom", pvClipClose)
		}
		if pClipCloseBoom.detachClip != 1 || pClipCloseBoom.detachAsync != 1 || pClipCloseBoom.lastAsyncNonNil || pClipCloseBoom.detachAct != 1 {
			t.Fatalf("closeApp WatchClipboard panic leaked AsyncClipboard/Activation: clip=%d async=%d asyncNonNil=%v act=%d",
				pClipCloseBoom.detachClip, pClipCloseBoom.detachAsync, pClipCloseBoom.lastAsyncNonNil, pClipCloseBoom.detachAct)
		}

		// Symmetric uncatchable upgrade: WatchClipboard(nil) catchable panic + SetClipboardWriteHandler(nil) uncatchable panic.
		appClipUnc := NewApp()
		unsubClipUnc := appClipUnc.OnClipboardChange(func(DataFormat) {})
		defer unsubClipUnc()
		errAsyncUnc := lifecyclePhaseError{op: "close-async-clip-uncatchable", phase: "test"}
		pClipUnc := &sysEnvFullDetachPlatform{
			panicOnClip:  "close-watch-clip-catchable",
			panicOnAsync: errAsyncUnc,
		}
		appClipUnc.attachPlatform(pClipUnc)
		pvClipUnc := expectPanic(t, "closeApp WatchClipboard catchable + AsyncClipboard uncatchable", func() {
			appClipUnc.closeApp()
		})
		if pvClipUnc != errAsyncUnc || pClipUnc.detachClip != 1 || pClipUnc.detachAsync != 1 {
			t.Fatalf("closeApp clipboard panic merge mismatch: pv=%#v clip=%d async=%d", pvClipUnc, pClipUnc.detachClip, pClipUnc.detachAsync)
		}

		// (c) Reentrant attachPlatform(p2) and closeApp() inside StartupTextScaleFactor / SystemPreferences / SystemLocale.
		for _, mode := range []string{"rebind", "close"} {
			for _, stage := range []string{"startup", "prefs", "locale"} {
				app := NewApp()
				p2 := &sysEnvRichPlatform{
					snap:    platform.SystemPreferencesSnapshot{Dark: true, TextScale: 1.5},
					locSnap: platform.LocaleSnapshot{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"},
				}
				p1 := &sysEnvRichPlatform{
					startupScale: 2.0,
					snap:         platform.SystemPreferencesSnapshot{Dark: false, TextScale: 2.0},
					locSnap:      platform.LocaleSnapshot{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"},
				}
				trigger := func() {
					if mode == "rebind" {
						app.attachPlatform(p2)
					} else {
						app.closeApp()
					}
				}
				switch stage {
				case "startup":
					p1.onProbeStartup = trigger
				case "prefs":
					p1.onProbePrefs = trigger
				case "locale":
					p1.onProbeLoc = trigger
				}
				app.attachPlatform(p1)
				if p1.detachPrefs != 1 || p1.detachApp != 0 || p1.detachLoc != 1 {
					t.Fatalf("%s/%s: uncommitted p1 watchers detach mismatch: %d/%d/%d, want 1/0/1",
						mode, stage, p1.detachPrefs, p1.detachApp, p1.detachLoc)
				}
				switch stage {
				case "startup":
					if p1.probePrefsCalls != 0 || p1.probeLocCalls != 0 {
						t.Fatalf("%s/startup probed stale platform further: prefs=%d loc=%d", mode, p1.probePrefsCalls, p1.probeLocCalls)
					}
				case "prefs":
					if p1.probeLocCalls != 0 {
						t.Fatalf("%s/prefs probed stale locale: loc=%d", mode, p1.probeLocCalls)
					}
				}
				if mode == "rebind" {
					if app.plat != p2 || app.SystemPreferences().Appearance != AppearanceDark || app.SystemLocale().RegionalFormat != "ja-JP" {
						t.Fatalf("rebind/%s did not commit p2 cleanly: plat=%p prefs=%+v loc=%+v",
							stage, app.plat, app.SystemPreferences(), app.SystemLocale())
					}
					app.closeApp()
				} else if app.canAcceptWindow() || app.plat != nil {
					t.Fatalf("close/%s app remained open or plat non-nil: alive=%v plat=%p", stage, app.canAcceptWindow(), app.plat)
				}
			}
		}
	})

	t.Run("R3_PlanA_unidirectional_cleanup_sinks_cap_closing_and_unwind", func(t *testing.T) {
		// 1. Preserved R3_P1_1 case 1: p1 reenters p2 and then panics -> p1 detached by exact installed sinks,
		// pending p2 discarded, clean unbound a.plat == nil.
		app1 := NewApp()
		defer app1.closeApp()
		old1 := &sysEnvFullDetachPlatform{}
		old1.snap = platform.SystemPreferencesSnapshot{Dark: false, TextScale: 2.0}
		old1.startupScale = 2.0
		app1.attachPlatform(old1)

		p2Never := &sysEnvFullDetachPlatform{}
		p2Never.snap = platform.SystemPreferencesSnapshot{Dark: true}
		p1Boom := &sysEnvFullDetachPlatform{}
		p1Boom.onWatchPrefs = func(func()) {
			app1.attachPlatform(p2Never)
			panic("p1-reenter-then-boom")
		}
		pv := expectPanic(t, "p1 reenter p2 then panic", func() {
			app1.attachPlatform(p1Boom)
		})
		if pv != "p1-reenter-then-boom" {
			t.Fatalf("panic = %v, want p1-reenter-then-boom", pv)
		}
		if app1.plat != nil || app1.startupTextScaleFactor() != 1.0 || app1.layoutTextScale() != 2.0 {
			t.Fatalf("p1 reenter+panic did not clear state: plat=%p scale=%v layout=%v",
				app1.plat, app1.startupTextScaleFactor(), app1.layoutTextScale())
		}
		if p1Boom.lastAsyncNonNil || p1Boom.lastActNonNil || p1Boom.detachAsync != 1 || p1Boom.detachAct != 1 ||
			p1Boom.detachPrefs != 1 || p1Boom.detachApp != 0 || p1Boom.detachLoc != 0 {
			t.Fatalf("p1Boom exact sink detach mismatch: asyncNonNil=%v actNonNil=%v detach=%d/%d/%d/%d/%d",
				p1Boom.lastAsyncNonNil, p1Boom.lastActNonNil, p1Boom.detachAsync, p1Boom.detachAct,
				p1Boom.detachPrefs, p1Boom.detachApp, p1Boom.detachLoc)
		}
		if p2Never.asyncCalls != 0 || p2Never.watchPrefsCalls != 0 || app1.sysEnv.Load().pendingRebind {
			t.Fatalf("pending p2 was consulted on panic: async=%d watch=%d pending=%v",
				p2Never.asyncCalls, p2Never.watchPrefsCalls, app1.sysEnv.Load().pendingRebind)
		}

		// 2. Preserved R3_P1_1 case 3a: p2 detach hook reenters p3 during panic unwind -> pending p3 cleared, a.plat == nil.
		app3 := NewApp()
		defer app3.closeApp()
		old3 := &sysEnvFullDetachPlatform{}
		old3.snap = platform.SystemPreferencesSnapshot{Dark: false}
		app3.attachPlatform(old3)
		p3Panic := &sysEnvFullDetachPlatform{}
		p3Panic.snap = platform.SystemPreferencesSnapshot{Dark: true}
		p2DetachReenter := &sysEnvFullDetachPlatform{}
		p2DetachReenter.onProbePrefs = func() {
			panic("p2-detach-hook-boom")
		}
		p2DetachReenter.onDetachAsync = func() {
			app3.attachPlatform(p3Panic)
		}
		pv = expectPanic(t, "p2 detach hook reenter p3 on panic", func() {
			app3.attachPlatform(p2DetachReenter)
		})
		if pv != "p2-detach-hook-boom" {
			t.Fatalf("panic = %v, want p2-detach-hook-boom", pv)
		}
		if app3.plat != nil || p3Panic.asyncCalls != 0 || app3.sysEnv.Load().pendingRebind {
			t.Fatalf("panic detach-hook reenter left dirty state: plat=%p p3Async=%d pending=%v",
				app3.plat, p3Panic.asyncCalls, app3.sysEnv.Load().pendingRebind)
		}

		// 3. Preserved R3_P1_1 case 3b: non-panic abort detach hook reenters p3 -> latest-wins switches to p3 and skips p2.
		p2Skipped := &sysEnvFullDetachPlatform{}
		p3Win := &sysEnvFullDetachPlatform{}
		p3Win.snap = platform.SystemPreferencesSnapshot{Dark: true}
		p1DetachWin := &sysEnvFullDetachPlatform{}
		p1DetachWin.onWatchPrefs = func(func()) {
			app3.attachPlatform(p2Skipped)
		}
		p1DetachWin.onDetachAsync = func() {
			app3.attachPlatform(p3Win)
		}
		app3.attachPlatform(p1DetachWin)
		if app3.plat != p3Win || p2Skipped.asyncCalls != 0 || app3.SystemPreferences().Appearance != AppearanceDark {
			t.Fatalf("non-panic detach-hook reenter did not commit p3: plat=%p p2Async=%d prefs=%+v",
				app3.plat, p2Skipped.asyncCalls, app3.SystemPreferences())
		}
		// Verify R-P1-2: p1DetachWin aborted inside WatchSystemPreferences never touched WatchAppearance/WatchLocale.
		if p1DetachWin.detachPrefs != 1 || p1DetachWin.detachApp != 0 || p1DetachWin.detachLoc != 0 {
			t.Fatalf("p1DetachWin over-detached uninstalled watchers: prefs=%d app=%d loc=%d",
				p1DetachWin.detachPrefs, p1DetachWin.detachApp, p1DetachWin.detachLoc)
		}

		// 4. Preserved R3_P1_1 case 5: identity-only platform aborting in SetIdentity (installed mask == 0) switches cleanly.
		app5 := NewApp()
		defer app5.closeApp()
		app5.ensureSysOps().identity = AppIdentity{ID: "com.ambi.idonly", Name: "IDOnly", Version: "1.0"}
		pTarget5 := &sysEnvRichPlatform{snap: platform.SystemPreferencesSnapshot{Dark: true}}
		idOnly := &sysEnvIdentityOnlyPlatform{
			onSetIdentity: func(platform.AppIdentity) {
				app5.attachPlatform(pTarget5)
			},
		}
		app5.attachPlatform(idOnly)
		if app5.plat != pTarget5 || app5.SystemPreferences().Appearance != AppearanceDark {
			t.Fatalf("identity-only abort did not switch to pTarget5: plat=%p prefs=%+v", app5.plat, app5.SystemPreferences())
		}

		// 5. R-P2-1: reentrant attachPlatform(nil) during detachOldPlatform (while a.plat == nil && env.attaching)
		// must NOT hit cold fast-path no-op and must cancel mounting pNext.
		appNilReenter := NewApp()
		defer appNilReenter.closeApp()
		oldNil := &sysEnvFullDetachPlatform{}
		oldNil.snap = platform.SystemPreferencesSnapshot{Dark: false}
		appNilReenter.attachPlatform(oldNil)
		oldNil.onDetachAsync = func() {
			appNilReenter.attachPlatform(nil)
		}
		pBlocked := &sysEnvFullDetachPlatform{}
		pBlocked.snap = platform.SystemPreferencesSnapshot{Dark: true}
		appNilReenter.attachPlatform(pBlocked)
		if appNilReenter.plat != nil || pBlocked.asyncCalls != 0 || pBlocked.watchPrefsCalls != 0 {
			t.Fatalf("reentrant attachPlatform(nil) during detachOldPlatform was dropped: plat=%p async=%d watch=%d",
				appNilReenter.plat, pBlocked.asyncCalls, pBlocked.watchPrefsCalls)
		}

		// 6. N-P1-1: WatchClipboard triggers closeApp() then panics (bypassing ensureClipboardWatcherAttached self-detach)
		// -> inFlightHook cleans WatchClipboard(nil) and clears a.plat == nil with zero leak.
		appClipPanic := NewApp()
		unsubClipPanic := appClipPanic.OnClipboardChange(func(DataFormat) {})
		defer unsubClipPanic()
		pClipPanic := &sysEnvFullDetachPlatform{
			onWatchClip: func(func()) {
				appClipPanic.closeApp()
				panic("watch-clip-after-close-boom")
			},
		}
		pv = expectPanic(t, "WatchClipboard closeApp then panic", func() {
			appClipPanic.attachPlatform(pClipPanic)
		})
		if pv != "watch-clip-after-close-boom" {
			t.Fatalf("panic = %v, want watch-clip-after-close-boom", pv)
		}
		if appClipPanic.plat != nil || pClipPanic.detachClip != 2 {
			t.Fatalf("WatchClipboard closeApp+panic detachClip mismatch: plat=%p detachClip=%d, want nil/2",
				appClipPanic.plat, pClipPanic.detachClip)
		}

		// 7. N-P1-2: 17th committed platform triggers rebind from Batch Effect -> hits cap-16 breaker with a.plat != nil:
		// (a) normal detach cleans a.plat == nil and records cap error; (b) detach panic propagates without swallowing.
		runCommittedCap16 := func(detachPanic any) (*App, *sysEnvFullDetachPlatform, []error) {
			appCapCommit := NewApp()
			appCapCommit.postHook = appCapCommit.drainPost
			var errs []error
			appCapCommit.OnError(func(err error) { errs = append(errs, err) })
			plats := make([]*sysEnvFullDetachPlatform, maxAttachPlatformRebinds+2)
			for i := range plats {
				plats[i] = &sysEnvFullDetachPlatform{}
				plats[i].snap = platform.SystemPreferencesSnapshot{Dark: i%2 == 0}
			}
			if detachPanic != nil {
				plats[maxAttachPlatformRebinds].panicOnClose = [3]any{detachPanic, nil, nil}
			}
			armed := false
			step := 0
			eff := Effect(&Cx{app: appCapCommit, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
				_ = appCapCommit.PreferenceSources().Appearance.Get(cx)
				if armed && step < len(plats)-1 {
					step++
					appCapCommit.attachPlatform(plats[step])
				}
				return nil
			})
			t.Cleanup(eff.Dispose)
			appCapCommit.drainPost()
			armed = true
			if detachPanic != nil {
				got := expectPanic(t, "cap-16 committed detach panic", func() {
					appCapCommit.attachPlatform(plats[0])
				})
				if got != detachPanic {
					t.Fatalf("cap-16 detach panic = %v, want %v", got, detachPanic)
				}
			} else {
				appCapCommit.attachPlatform(plats[0])
			}
			return appCapCommit, plats[maxAttachPlatformRebinds], errs
		}

		appCapOK, lastOK, errsOK := runCommittedCap16(nil)
		defer appCapOK.closeApp()
		if appCapOK.plat != nil || appCapOK.sysEnv.Load().installedServices != 0 || lastOK.detachPrefs != 1 || lastOK.detachApp != 0 || lastOK.detachClip != 0 || len(errsOK) != 1 {
			t.Fatalf("committed cap-16 normal detach mismatch: plat=%p services=%v detach=%d/%d/%d errs=%v",
				appCapOK.plat, appCapOK.sysEnv.Load().installedServices, lastOK.detachPrefs, lastOK.detachApp, lastOK.detachClip, errsOK)
		}
		appCapBoom, lastBoom, errsBoom := runCommittedCap16("cap-detach-boom")
		defer appCapBoom.closeApp()
		if appCapBoom.plat != nil || appCapBoom.sysEnv.Load().attaching || lastBoom.detachPrefs != 1 || len(errsBoom) != 0 {
			t.Fatalf("committed cap-16 panic detach mismatch: plat=%p attaching=%v detach=%d errs=%v",
				appCapBoom.plat, appCapBoom.sysEnv.Load().attaching, lastBoom.detachPrefs, errsBoom)
		}

		// 8. plan-v3 (a): deferred appClosing (finalizingWinDepth > 0) during attachPlatformOnce ->
		// a.isAlive() branch immediately detaches exact installed sinks and clears a.plat == nil,
		// so subsequent drainPendingCloseAppAfterFinalize runs finishCloseApp with zero double-detach.
		appClosingTest := NewApp()
		unsubClosing := appClosingTest.OnClipboardChange(func(DataFormat) {})
		defer unsubClosing()
		pClosing := &sysEnvFullDetachPlatform{}
		pClosing.onWatchPrefs = func(func()) {
			appClosingTest.closeApp()
		}
		appClosingTest.closeBarrier.finalizingWinDepth = 1
		appClosingTest.attachPlatform(pClosing)
		if appClosingTest.plat != nil || !appClosingTest.isAlive() || appClosingTest.canAcceptWindow() ||
			pClosing.detachAsync != 1 || pClosing.detachClip != 1 || pClosing.detachAct != 1 ||
			pClosing.detachPrefs != 1 || pClosing.detachApp != 0 || pClosing.detachLoc != 0 {
			t.Fatalf("deferred appClosing detach mismatch: plat=%p alive=%v accept=%v detach=%d/%d/%d/%d/%d/%d",
				appClosingTest.plat, appClosingTest.isAlive(), appClosingTest.canAcceptWindow(),
				pClosing.detachAsync, pClosing.detachClip, pClosing.detachAct,
				pClosing.detachPrefs, pClosing.detachApp, pClosing.detachLoc)
		}
		appClosingTest.closeBarrier.finalizingWinDepth = 0
		if p := appClosingTest.drainPendingCloseAppAfterFinalize(); p != nil {
			t.Fatalf("drainPendingCloseAppAfterFinalize unexpected panic: %v", p)
		}
		if appClosingTest.isAlive() || pClosing.detachAsync != 1 || pClosing.detachClip != 1 ||
			pClosing.detachAct != 1 || pClosing.detachPrefs != 1 || pClosing.detachApp != 0 || pClosing.detachLoc != 0 {
			t.Fatalf("finishCloseApp double-detached after appClosing cleanup: alive=%v detach=%d/%d/%d/%d/%d/%d",
				appClosingTest.isAlive(), pClosing.detachAsync, pClosing.detachClip, pClosing.detachAct,
				pClosing.detachPrefs, pClosing.detachApp, pClosing.detachLoc)
		}

		// 9. plan-v3 (b): sysEnvBasicPlatform WatchAppearance triggers closeApp() then panics ->
		// inFlightHook detaches attachSvcWatchAppear with zero leak.
		appBasicPanic := NewApp()
		pBasicPanic := &sysEnvBasicPlatform{}
		pBasicPanic.onWatchApp = func(func()) {
			appBasicPanic.closeApp()
			panic("basic-watch-appear-boom")
		}
		pv = expectPanic(t, "basic WatchAppearance closeApp then panic", func() {
			appBasicPanic.attachPlatform(pBasicPanic)
		})
		if pv != "basic-watch-appear-boom" {
			t.Fatalf("panic = %v, want basic-watch-appear-boom", pv)
		}
		if appBasicPanic.plat != nil || pBasicPanic.appWatcher != nil || pBasicPanic.detachCalls != 2 {
			t.Fatalf("basic WatchAppearance closeApp+panic detach mismatch: plat=%p watcher=%v detach=%d, want nil/false/2",
				appBasicPanic.plat, pBasicPanic.appWatcher != nil, pBasicPanic.detachCalls)
		}
	})

	t.Run("R3_P2_2_installSystemWatchers_post_close_detach_all_three_paths", func(t *testing.T) {
		// 1. SystemPreferencesSource.WatchSystemPreferences triggers closeApp -> symmetric nil detach, skips WatchLocale.
		appPref := NewApp()
		pPref := &sysEnvRichPlatform{}
		pPref.onWatchPrefs = func(func()) {
			appPref.closeApp()
		}
		appPref.attachPlatform(pPref)
		if appPref.plat != nil || pPref.prefsWatcher != nil || pPref.detachPrefs != 2 || pPref.detachApp != 0 || pPref.watchLocCalls != 0 {
			t.Fatalf("WatchSystemPreferences closeApp detach mismatch: plat=%p watcher=%v detach=%d/%d watchLoc=%d",
				appPref.plat, pPref.prefsWatcher != nil, pPref.detachPrefs, pPref.detachApp, pPref.watchLocCalls)
		}

		// 2. Basic Platform.WatchAppearance triggers closeApp -> symmetric nil detach.
		appBasic := NewApp()
		pBasic := &sysEnvBasicPlatform{}
		pBasic.onWatchApp = func(func()) {
			appBasic.closeApp()
		}
		appBasic.attachPlatform(pBasic)
		if appBasic.plat != nil || pBasic.appWatcher != nil || pBasic.detachCalls != 2 {
			t.Fatalf("WatchAppearance closeApp detach mismatch: plat=%p watcher=%v detach=%d",
				appBasic.plat, pBasic.appWatcher != nil, pBasic.detachCalls)
		}

		// 3. LocaleWatcher.WatchLocale triggers closeApp -> symmetric nil detach without double-detaching prefs.
		appLoc := NewApp()
		pLoc := &sysEnvRichPlatform{}
		pLoc.onWatchLoc = func(func()) {
			appLoc.closeApp()
		}
		appLoc.attachPlatform(pLoc)
		if appLoc.plat != nil || pLoc.localeWatcher != nil || pLoc.detachLoc != 2 || pLoc.detachPrefs != 1 || pLoc.detachApp != 0 {
			t.Fatalf("WatchLocale closeApp detach mismatch: plat=%p watcher=%v detach=%d/%d/%d",
				appLoc.plat, pLoc.localeWatcher != nil, pLoc.detachPrefs, pLoc.detachApp, pLoc.detachLoc)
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
			app.applySystemPreferences(dark, true)
			app.applySystemPreferences(light, true)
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
					app.applySystemPreferences(next, true)
				}
			})
			start := defaultSystemPreferences()
			start.Appearance = AppearanceDark
			app.applySystemPreferences(start, true)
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

		// P1-4: Independent per-stream breakers in the same Batch.
		// Case A: runaway preference callback hits pref breaker while locale callback still delivers exactly once.
		appPrefRunaway := NewApp()
		defer appPrefRunaway.closeApp()
		var prefRunawayErrs []error
		appPrefRunaway.OnError(func(err error) { prefRunawayErrs = append(prefRunawayErrs, err) })
		prefCallsA := 0
		locCallsA := 0
		appPrefRunaway.OnSystemPreferencesChange(func(p SystemPreferences) {
			prefCallsA++
			if prefCallsA < 33 {
				next := p
				if next.Appearance == AppearanceLight {
					next.Appearance = AppearanceDark
				} else {
					next.Appearance = AppearanceLight
				}
				appPrefRunaway.applySystemPreferences(next, true)
			}
		})
		appPrefRunaway.OnSystemLocaleChange(func(Locale) { locCallsA++ })
		appPrefRunaway.Batch(func() {
			dark := defaultSystemPreferences()
			dark.Appearance = AppearanceDark
			appPrefRunaway.applySystemPreferences(dark, true)
			appPrefRunaway.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
		})
		appPrefRunaway.drainPost()
		if prefCallsA != 32 || locCallsA != 1 || len(prefRunawayErrs) != 1 || !strings.Contains(prefRunawayErrs[0].Error(), "system preferences notification loop exceeded 32 steps") {
			t.Fatalf("runaway prefs isolated locale failed: pref=%d loc=%d errs=%v", prefCallsA, locCallsA, prefRunawayErrs)
		}

		// Case B: symmetric runaway locale callback hits locale breaker while preference callback still delivers exactly once.
		appLocRunaway := NewApp()
		defer appLocRunaway.closeApp()
		var locRunawayErrs []error
		appLocRunaway.OnError(func(err error) { locRunawayErrs = append(locRunawayErrs, err) })
		prefCallsB := 0
		locCallsB := 0
		appLocRunaway.OnSystemPreferencesChange(func(SystemPreferences) { prefCallsB++ })
		appLocRunaway.OnSystemLocaleChange(func(l Locale) {
			locCallsB++
			if locCallsB < 33 {
				if l.RegionalFormat == "fr-FR" {
					appLocRunaway.applySystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"})
				} else {
					appLocRunaway.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
				}
			}
		})
		appLocRunaway.Batch(func() {
			dark := defaultSystemPreferences()
			dark.Appearance = AppearanceDark
			appLocRunaway.applySystemPreferences(dark, true)
			appLocRunaway.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
		})
		appLocRunaway.drainPost()
		if locCallsB != 32 || prefCallsB != 1 || len(locRunawayErrs) != 1 || !strings.Contains(locRunawayErrs[0].Error(), "system locale notification loop exceeded 32 steps") {
			t.Fatalf("runaway locale isolated prefs failed: loc=%d pref=%d errs=%v", locCallsB, prefCallsB, locRunawayErrs)
		}

		// R3 P1-3: OnError re-dirtying the tripped pref/locale stream must terminate cleanly via tripped latch.
		appPrefReDirty := NewApp()
		defer appPrefReDirty.closeApp()
		prefReDirtyErrs := 0
		prefReDirtyCalls := 0
		locAfterPrefTrip := 0
		appPrefReDirty.OnError(func(err error) {
			prefReDirtyErrs++
			// Re-dirty the tripped pref stream AND dirty the independent locale stream.
			flipped := appPrefReDirty.SystemPreferences()
			if flipped.Appearance == AppearanceLight {
				flipped.Appearance = AppearanceDark
			} else {
				flipped.Appearance = AppearanceLight
			}
			appPrefReDirty.applySystemPreferences(flipped, true)
			appPrefReDirty.applySystemLocale(Locale{Languages: []string{"es-ES"}, RegionalFormat: "es-ES"})
		})
		appPrefReDirty.OnSystemPreferencesChange(func(p SystemPreferences) {
			prefReDirtyCalls++
			next := p
			if next.Appearance == AppearanceLight {
				next.Appearance = AppearanceDark
			} else {
				next.Appearance = AppearanceLight
			}
			appPrefReDirty.applySystemPreferences(next, true)
		})
		appPrefReDirty.OnSystemLocaleChange(func(Locale) { locAfterPrefTrip++ })
		startPref := defaultSystemPreferences()
		startPref.Appearance = AppearanceDark
		appPrefReDirty.applySystemPreferences(startPref, true)
		appPrefReDirty.drainPost()
		if prefReDirtyCalls != maxSystemOutboxDrainSteps || prefReDirtyErrs != 1 || locAfterPrefTrip != 1 || appPrefReDirty.sysEnv.Load().prefNotifyDirty {
			t.Fatalf("pref OnError re-dirty did not latch cleanly: prefCalls=%d errs=%d locCalls=%d dirty=%v",
				prefReDirtyCalls, prefReDirtyErrs, locAfterPrefTrip, appPrefReDirty.sysEnv.Load().prefNotifyDirty)
		}

		appLocReDirty := NewApp()
		defer appLocReDirty.closeApp()
		locReDirtyErrs := 0
		locReDirtyCalls := 0
		appLocReDirty.OnError(func(err error) {
			locReDirtyErrs++
			if appLocReDirty.SystemLocale().RegionalFormat == "fr-FR" {
				appLocReDirty.applySystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"})
			} else {
				appLocReDirty.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
			}
		})
		appLocReDirty.OnSystemLocaleChange(func(l Locale) {
			locReDirtyCalls++
			if l.RegionalFormat == "fr-FR" {
				appLocReDirty.applySystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"})
			} else {
				appLocReDirty.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
			}
		})
		appLocReDirty.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
		appLocReDirty.drainPost()
		if locReDirtyCalls != maxSystemOutboxDrainSteps || locReDirtyErrs != 1 || appLocReDirty.sysEnv.Load().localeNotifyDirty {
			t.Fatalf("locale OnError re-dirty did not latch cleanly: locCalls=%d errs=%d dirty=%v",
				locReDirtyCalls, locReDirtyErrs, appLocReDirty.sysEnv.Load().localeNotifyDirty)
		}

		// Plan-A N-P1-2: OnError re-dirties tripped stream, dirties independent stream, then panics ->
		// defer clears tripped stream dirty flag while preserving and scheduling independent stream delivery.
		appPanicTripPref := NewApp()
		defer appPanicTripPref.closeApp()
		prefTripCalls := 0
		locSurviveCalls := 0
		appPanicTripPref.OnError(func(error) {
			flipped := appPanicTripPref.SystemPreferences()
			if flipped.Appearance == AppearanceLight {
				flipped.Appearance = AppearanceDark
			} else {
				flipped.Appearance = AppearanceLight
			}
			appPanicTripPref.applySystemPreferences(flipped, true)
			appPanicTripPref.applySystemLocale(Locale{Languages: []string{"it-IT"}, RegionalFormat: "it-IT"})
			panic("pref-onerror-trip-boom")
		})
		appPanicTripPref.OnSystemPreferencesChange(func(p SystemPreferences) {
			prefTripCalls++
			next := p
			if next.Appearance == AppearanceLight {
				next.Appearance = AppearanceDark
			} else {
				next.Appearance = AppearanceLight
			}
			appPanicTripPref.applySystemPreferences(next, true)
		})
		appPanicTripPref.OnSystemLocaleChange(func(Locale) { locSurviveCalls++ })
		startTrip := defaultSystemPreferences()
		startTrip.Appearance = AppearanceDark
		pvTrip := expectPanic(t, "pref OnError re-dirty then panic", func() {
			appPanicTripPref.applySystemPreferences(startTrip, true)
		})
		if pvTrip != "pref-onerror-trip-boom" {
			t.Fatalf("panic = %v, want pref-onerror-trip-boom", pvTrip)
		}
		if appPanicTripPref.sysEnv.Load().prefNotifyDirty {
			t.Fatal("tripped prefNotifyDirty remained true after OnError panic unwind")
		}
		appPanicTripPref.drainPost()
		if prefTripCalls != maxSystemOutboxDrainSteps || locSurviveCalls != 1 {
			t.Fatalf("post-unwind independent locale delivery mismatch: pref=%d loc=%d", prefTripCalls, locSurviveCalls)
		}

		// Symmetric locale OnError re-dirty then panic.
		appPanicTripLoc := NewApp()
		defer appPanicTripLoc.closeApp()
		locTripCalls := 0
		appPanicTripLoc.OnError(func(error) {
			if appPanicTripLoc.SystemLocale().RegionalFormat == "fr-FR" {
				appPanicTripLoc.applySystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"})
			} else {
				appPanicTripLoc.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
			}
			panic("locale-onerror-trip-boom")
		})
		appPanicTripLoc.OnSystemLocaleChange(func(l Locale) {
			locTripCalls++
			if l.RegionalFormat == "fr-FR" {
				appPanicTripLoc.applySystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"})
			} else {
				appPanicTripLoc.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
			}
		})
		pvTripLoc := expectPanic(t, "locale OnError re-dirty then panic", func() {
			appPanicTripLoc.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
		})
		if pvTripLoc != "locale-onerror-trip-boom" {
			t.Fatalf("panic = %v, want locale-onerror-trip-boom", pvTripLoc)
		}
		if locTripCalls != maxSystemOutboxDrainSteps || appPanicTripLoc.sysEnv.Load().localeNotifyDirty {
			t.Fatalf("tripped localeNotifyDirty remained dirty after OnError panic: calls=%d dirty=%v",
				locTripCalls, appPanicTripLoc.sysEnv.Load().localeNotifyDirty)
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
			app.applySystemPreferences(next, true)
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
				app.applySystemPreferences(tail, true)
				panic("cb-unwind-boom")
			}
		})
		first := defaultSystemPreferences()
		first.BoldText = true
		rec := expectPanic(t, "callback unwind panic", func() {
			app.applySystemPreferences(first, true)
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
				app2.applySystemPreferences(tail, true)
				panic("orig-cb-boom")
			}
		})
		rec2 := expectPanic(t, "postHook panic on unwind", func() {
			app2.applySystemPreferences(first, true)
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

		// R3 P2-2: drainSystemOutboxes panic unwind wakes live windows with pending side effects.
		app3 := NewApp()
		defer app3.closeApp()
		hc3 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app3,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		defer hc3.Close()
		hc3.Frame()
		sideEffectWakes := 0
		hc3.win.setOnNeedsFrame(func() { sideEffectWakes++ })
		armed3 := true
		app3.OnSystemPreferencesChange(func(p SystemPreferences) {
			if armed3 {
				armed3 = false
				tail := p
				tail.BoldText = false
				app3.applySystemPreferences(tail, true)
				hc3.win.cursor.dirty = true
				panic("outbox-side-effect-wake-boom")
			}
		})
		rec3 := expectPanic(t, "drainSystemOutboxes unwind wakes pending side effects", func() {
			app3.applySystemPreferences(first, true)
		})
		if rec3 != "outbox-side-effect-wake-boom" {
			t.Fatalf("panic = %v, want outbox-side-effect-wake-boom", rec3)
		}
		if sideEffectWakes == 0 {
			t.Fatal("drainSystemOutboxes unwind did not wake window with pending side effects")
		}

		// Plan-A N-P2-1/N-P2-2/R-P2-2: Unwind wake behavior, wakeVisibleLiveWindows panic preserving outbox,
		// multi-window uncatchable aggregation, in-flight uncatchable precedence, hidden/closed skip, and applySystemLocale unwind.
		// (a) Text dirty with notify=false wakes visible window on unwind while hidden window and pure Div are skipped.
		appTextWake := NewApp()
		defer appTextWake.closeApp()
		appTextWake.postHook = appTextWake.drainPost
		hcVisText := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appTextWake,
			Width:  160,
			Height: 80,
			Root:   Text("Scale text").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcVisText.Close()
		hcHidText := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appTextWake,
			Width:  160,
			Height: 80,
			Root:   Text("Hidden text").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcHidText.Close()
		hcVisText.Frame()
		hcHidText.Frame()
		hcHidText.win.hidden = true
		visWakes, hidWakes := 0, 0
		hcVisText.win.setOnNeedsFrame(func() { visWakes++ })
		hcHidText.win.setOnNeedsFrame(func() { hidWakes++ })
		boomOnce := true
		effText := Effect(&Cx{app: appTextWake, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if appTextWake.PreferenceSources().TextScale.Get(cx) > 1.5 && boomOnce {
				boomOnce = false
				panic("text-scale-unwind-boom")
			}
			return nil
		})
		defer effText.Dispose()
		appTextWake.drainPost()
		scaled := defaultSystemPreferences()
		scaled.TextScale = 2.0
		pvScaled := expectPanic(t, "applySystemPreferences notify=false unwind wake", func() {
			appTextWake.applySystemPreferences(scaled, false)
		})
		if pvScaled != "text-scale-unwind-boom" {
			t.Fatalf("panic = %v, want text-scale-unwind-boom", pvScaled)
		}
		if visWakes == 0 || hidWakes != 0 {
			t.Fatalf("unwind wake mismatch: vis=%d (>0) hid=%d (0)", visWakes, hidWakes)
		}

		// Pure Div (no text invalidation, no reactive read): unwind wakes 0 times.
		appDiv := NewApp()
		defer appDiv.closeApp()
		appDiv.postHook = appDiv.drainPost
		hcDiv := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appDiv,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		defer hcDiv.Close()
		hcDiv.Frame()
		divWakes := 0
		hcDiv.win.setOnNeedsFrame(func() { divWakes++ })
		divBoom := true
		effDiv := Effect(&Cx{app: appDiv, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if appDiv.PreferenceSources().TextScale.Get(cx) > 1.5 && divBoom {
				divBoom = false
				panic("div-unwind-boom")
			}
			return nil
		})
		defer effDiv.Dispose()
		appDiv.drainPost()
		expectPanic(t, "pure Div unwind 0 wakes", func() {
			appDiv.applySystemPreferences(scaled, false)
		})
		if divWakes != 0 {
			t.Fatalf("pure Div got %d unexpected wakes on unwind", divWakes)
		}

		// (b) wakeVisibleLiveWindows() panicking in applySystemPreferences and applySystemLocale preserves dirty outbox.
		appWakePref := NewApp()
		defer appWakePref.closeApp()
		hcWP := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appWakePref,
			Width:  120,
			Height: 60,
			Root:   Text("WakePref").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcWP.Close()
		hcWP.Frame()
		wakePrefDelivered := 0
		appWakePref.OnSystemPreferencesChange(func(SystemPreferences) { wakePrefDelivered++ })
		wpArmed := true
		hcWP.win.setOnNeedsFrame(func() {
			if wpArmed {
				wpArmed = false
				panic("pref-wake-boom")
			}
		})
		pvWP := expectPanic(t, "applySystemPreferences wakeVisibleLiveWindows panic preserves outbox", func() {
			appWakePref.applySystemPreferences(scaled, true)
		})
		if pvWP != "pref-wake-boom" {
			t.Fatalf("panic = %v, want pref-wake-boom", pvWP)
		}
		appWakePref.drainPost()
		if wakePrefDelivered != 1 {
			t.Fatalf("dirty pref outbox dropped when wakeVisibleLiveWindows panicked: delivered=%d", wakePrefDelivered)
		}

		appWakeLoc := NewApp()
		defer appWakeLoc.closeApp()
		hcWL := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appWakeLoc,
			Width:  120,
			Height: 60,
			Root:   Text("WakeLoc").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcWL.Close()
		hcWL.Frame()
		wakeLocDelivered := 0
		appWakeLoc.OnSystemLocaleChange(func(Locale) { wakeLocDelivered++ })
		wlArmed := true
		hcWL.win.setOnNeedsFrame(func() {
			if wlArmed {
				wlArmed = false
				panic("loc-wake-boom")
			}
		})
		pvWL := expectPanic(t, "applySystemLocale wakeVisibleLiveWindows panic preserves outbox", func() {
			appWakeLoc.applySystemLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
		})
		if pvWL != "loc-wake-boom" {
			t.Fatalf("panic = %v, want loc-wake-boom", pvWL)
		}
		appWakeLoc.drainPost()
		if wakeLocDelivered != 1 {
			t.Fatalf("dirty locale outbox dropped when wakeVisibleLiveWindows panicked: delivered=%d", wakeLocDelivered)
		}

		// (c) Dual visible windows uncatchable aggregation visits BOTH windows and preserves first uncatchable,
		// AND in-flight uncatchable A is never overwritten by wake uncatchable B.
		appUnc := NewApp()
		defer appUnc.closeApp()
		appUnc.postHook = appUnc.drainPost
		hcU1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appUnc,
			Width:  120,
			Height: 60,
			Root:   Text("U1").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcU1.Close()
		hcU2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appUnc,
			Width:  120,
			Height: 60,
			Root:   Text("U2").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcU2.Close()
		hcU1.Frame()
		hcU2.Frame()
		u1Called, u2Called := 0, 0
		errU1 := lifecyclePhaseError{op: "wake-u1", phase: "test"}
		errU2 := lifecyclePhaseError{op: "wake-u2", phase: "test"}
		errInFlight := lifecyclePhaseError{op: "in-flight", phase: "test"}
		hcU1.win.setOnNeedsFrame(func() {
			u1Called++
			panic(errU1)
		})
		hcU2.win.setOnNeedsFrame(func() {
			u2Called++
			panic(errU2)
		})
		// First case: catchable Effect panic triggers unwind -> both windows visited, uncatchable errU1 upgrades catchable panic.
		uncMode := 1
		effUnc := Effect(&Cx{app: appUnc, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			ts := appUnc.PreferenceSources().TextScale.Get(cx)
			if uncMode == 1 && ts == 2.0 {
				uncMode = 2
				panic("catchable-effect-boom")
			}
			if uncMode == 2 && ts == 2.5 {
				uncMode = 0
				panic(errInFlight)
			}
			return nil
		})
		defer effUnc.Dispose()
		appUnc.drainPost()
		pvU := expectPanic(t, "dual window uncatchable aggregation", func() {
			appUnc.applySystemPreferences(scaled, false)
		})
		if pvU != errU1 || u1Called != 1 || u2Called != 1 {
			t.Fatalf("dual window uncatchable aggregation mismatch: pv=%#v u1=%d u2=%d", pvU, u1Called, u2Called)
		}
		// Second case: in-flight uncatchable A must NOT be overwritten by wake uncatchable B.
		u1Called, u2Called = 0, 0
		scaled25 := defaultSystemPreferences()
		scaled25.TextScale = 2.5
		pvInFlight := expectPanic(t, "in-flight uncatchable preserved over wake uncatchable", func() {
			appUnc.applySystemPreferences(scaled25, false)
		})
		if pvInFlight != errInFlight || u1Called != 1 || u2Called != 1 {
			t.Fatalf("in-flight uncatchable overwritten: pv=%#v u1=%d u2=%d", pvInFlight, u1Called, u2Called)
		}

		// (d) First window wake closing App breaks loop before waking second window.
		appBreak := NewApp()
		appBreak.postHook = appBreak.drainPost
		hcB1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appBreak,
			Width:  120,
			Height: 60,
			Root:   Text("B1").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcB1.Close()
		hcB2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appBreak,
			Width:  120,
			Height: 60,
			Root:   Text("B2").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcB2.Close()
		hcB1.Frame()
		hcB2.Frame()
		b2Wakes := 0
		hcB1.win.setOnNeedsFrame(func() { appBreak.closeApp() })
		hcB2.win.setOnNeedsFrame(func() { b2Wakes++ })
		breakArmed := true
		effBreak := Effect(&Cx{app: appBreak, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if appBreak.PreferenceSources().TextScale.Get(cx) > 1.5 && breakArmed {
				breakArmed = false
				panic("break-on-close-boom")
			}
			return nil
		})
		defer effBreak.Dispose()
		appBreak.drainPost()
		pvBreak := expectPanic(t, "wake loop breaks on closeApp", func() {
			appBreak.applySystemPreferences(scaled, false)
		})
		if pvBreak != "break-on-close-boom" || b2Wakes != 0 {
			t.Fatalf("wake loop did not break after closeApp: pv=%v b2Wakes=%d", pvBreak, b2Wakes)
		}

		// (e) P2-2: normal wakeVisibleLiveWindows breaks when first window wake closes App (skips second window).
		appNormBreak := NewApp()
		hcNB1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appNormBreak,
			Width:  120,
			Height: 60,
			Root:   Text("NB1").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcNB1.Close()
		hcNB2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appNormBreak,
			Width:  120,
			Height: 60,
			Root:   Text("NB2").Style(NewStyle().FontSize(16).Build()),
		})
		defer hcNB2.Close()
		hcNB1.Frame()
		hcNB2.Frame()
		nb2Wakes := 0
		hcNB1.win.setOnNeedsFrame(func() { appNormBreak.closeApp() })
		hcNB2.win.setOnNeedsFrame(func() { nb2Wakes++ })
		appNormBreak.applySystemPreferences(scaled, false)
		if appNormBreak.canAcceptWindow() || nb2Wakes != 0 {
			t.Fatalf("normal wakeVisibleLiveWindows did not stop after closeApp: alive=%v nb2Wakes=%d",
				appNormBreak.canAcceptWindow(), nb2Wakes)
		}

		// (f) P1-1: drainSystemOutboxes unwind on cursor.dirty windows (visible & hidden) upgrades catchable panic
		// to uncatchable lifecyclePhaseError via wakeWindowsWithPendingSideEffectsCollectUncatchable + mergePanic.
		for _, hidden := range []bool{false, true} {
			appCurUnc := NewApp()
			hcCur := newTestHeadless(t, corebridge.HeadlessConfig{
				App:    appCurUnc,
				Width:  100,
				Height: 60,
				Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
			})
			hcCur.Frame()
			hcCur.win.hidden = hidden
			errCur := lifecyclePhaseError{op: "outbox-cursor-wake", phase: "test"}
			hcCur.win.setOnNeedsFrame(func() { panic(errCur) })
			armedCur := true
			appCurUnc.OnSystemPreferencesChange(func(p SystemPreferences) {
				if armedCur {
					armedCur = false
					tail := p
					tail.BoldText = false
					appCurUnc.applySystemPreferences(tail, true)
					hcCur.win.cursor.dirty = true
					panic("catchable-outbox-cb")
				}
			})
			pvCur := expectPanic(t, "drainSystemOutboxes cursor.dirty uncatchable upgrade", func() {
				appCurUnc.applySystemPreferences(first, true)
			})
			if pvCur != errCur {
				t.Fatalf("hidden=%v: got panic %#v, want %#v", hidden, pvCur, errCur)
			}
			hcCur.Close()
			appCurUnc.closeApp()
		}

		// (g) P1-1: finishSystemOutboxOnUnwindCollectPanic upgrades catchable panic via hidden cursor.dirty window.
		appFinCur := NewApp()
		defer appFinCur.closeApp()
		appFinCur.postHook = appFinCur.drainPost
		hcFinHid := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appFinCur,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		defer hcFinHid.Close()
		hcFinHid.Frame()
		hcFinHid.win.hidden = true
		errFinCur := lifecyclePhaseError{op: "finish-outbox-cursor-hid", phase: "test"}
		hcFinHid.win.setOnNeedsFrame(func() { panic(errFinCur) })
		finArmed := true
		effFin := Effect(&Cx{app: appFinCur, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if appFinCur.PreferenceSources().BoldText.Get(cx) && finArmed {
				finArmed = false
				hcFinHid.win.cursor.dirty = true
				panic("catchable-finish-batch")
			}
			return nil
		})
		defer effFin.Dispose()
		appFinCur.drainPost()
		pvFin := expectPanic(t, "finishSystemOutboxOnUnwindCollectPanic hidden cursor.dirty uncatchable upgrade", func() {
			appFinCur.applySystemPreferences(first, true)
		})
		if pvFin != errFinCur {
			t.Fatalf("finishSystemOutboxOnUnwindCollectPanic panic = %#v, want %#v", pvFin, errFinCur)
		}

		// (h) P1-1 & P2-1: wakeOtherWindowsWithPendingSideEffectsCollectUncatchable stops when first cursor.dirty wake
		// closes App AND never wakes sibling windows during appClosing.
		appCurClose := NewApp()
		hcCC1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appCurClose,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		defer hcCC1.Close()
		hcCC2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appCurClose,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		defer hcCC2.Close()
		hcCC1.Frame()
		hcCC2.Frame()
		cc2Wakes := 0
		hcCC1.win.setOnNeedsFrame(func() { appCurClose.closeApp() })
		hcCC2.win.setOnNeedsFrame(func() { cc2Wakes++ })
		hcCC1.win.cursor.dirty = true
		hcCC2.win.cursor.dirty = true
		if got := appCurClose.wakeWindowsWithPendingSideEffectsCollectUncatchable(); got != nil || cc2Wakes != 0 {
			t.Fatalf("cursor wake did not stop during/after closeApp: got=%v cc2Wakes=%d", got, cc2Wakes)
		}

		// Explicit deferred appClosing state: wakeWindowsWithPendingSideEffectsCollectUncatchable returns nil with 0 wakes.
		appClosingCur := NewApp()
		hcClC := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    appClosingCur,
			Width:  100,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
		})
		hcClC.Frame()
		closingWakes := 0
		hcClC.win.setOnNeedsFrame(func() { closingWakes++ })
		hcClC.win.cursor.dirty = true
		appClosingCur.closeBarrier.finalizingWinDepth = 1
		appClosingCur.closeApp()
		if got := appClosingCur.wakeWindowsWithPendingSideEffectsCollectUncatchable(); got != nil || closingWakes != 0 {
			t.Fatalf("appClosing woke sibling window unexpectedly: got=%v wakes=%d", got, closingWakes)
		}
		appClosingCur.closeBarrier.finalizingWinDepth = 0
		_ = appClosingCur.drainPendingCloseAppAfterFinalize()

		// (j) P1-1: invokePostHook catchable panic + cursor.dirty window uncatchable panic upgrades via mergePanic
		// (both normal schedulePost(false) and unwinding schedulePost(true)), and preserves uncatchable postHook orig.
		errInvokeWake := lifecyclePhaseError{op: "invoke-posthook-wake-uncatchable", phase: "test"}
		errInvokeOrig := lifecyclePhaseError{op: "invoke-posthook-orig-uncatchable", phase: "test"}
		for _, tc := range []struct {
			name      string
			unwinding bool
			hookPanic any
			wantPanic any
		}{
			{"normal_catchable_upgraded", false, "posthook-catchable", errInvokeWake},
			{"unwind_catchable_upgraded", true, "posthook-unwind-catchable", errInvokeWake},
			{"normal_uncatchable_preserved", false, errInvokeOrig, errInvokeOrig},
		} {
			appInv := NewApp()
			hcInv := newTestHeadless(t, corebridge.HeadlessConfig{
				App:    appInv,
				Width:  100,
				Height: 60,
				Root:   Div().Style(NewStyle().Width(100).Height(60).Build()),
			})
			hcInv.Frame()
			hcInv.win.cursor.dirty = true
			hcInv.win.setOnNeedsFrame(func() { panic(errInvokeWake) })
			appInv.postHook = func() { panic(tc.hookPanic) }
			pvInv := expectPanic(t, tc.name, func() {
				appInv.schedulePost(tc.unwinding)
			})
			if pvInv != tc.wantPanic {
				t.Fatalf("%s: panic = %#v, want %#v", tc.name, pvInv, tc.wantPanic)
			}
			appInv.postHook = nil
			hcInv.Close()
			appInv.closeApp()
		}

		// (i) P1-1: drainSystemOutboxes postHook throws uncatchable lifecyclePhaseError ->
		// upgrades catchable orig AND preserves uncatchable orig.
		errPostUnc := lifecyclePhaseError{op: "drain-posthook-uncatchable", phase: "test"}
		errOrigUnc := lifecyclePhaseError{op: "drain-orig-uncatchable", phase: "test"}
		for _, tc := range []struct {
			name      string
			origPanic any
			wantPanic any
		}{
			{"catchable_orig_upgraded", "catchable-orig", errPostUnc},
			{"uncatchable_orig_preserved", errOrigUnc, errOrigUnc},
		} {
			appPH := NewApp()
			appPH.postHook = func() { panic(errPostUnc) }
			armedPH := true
			appPH.OnSystemPreferencesChange(func(p SystemPreferences) {
				if armedPH {
					armedPH = false
					tail := p
					tail.BoldText = false
					appPH.applySystemPreferences(tail, true)
					panic(tc.origPanic)
				}
			})
			pvPH := expectPanic(t, tc.name, func() {
				appPH.applySystemPreferences(first, true)
			})
			if pvPH != tc.wantPanic {
				t.Fatalf("%s: panic = %#v, want %#v", tc.name, pvPH, tc.wantPanic)
			}
			appPH.postHook = nil
			appPH.closeApp()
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
		var paintLoc Locale
		var paintConstColor Color
		var paintConstLoc Locale
		derivedColor := NewComputed(func(rc ReadContext) Color {
			if locSrc.Get(rc).RegionalFormat == "fr-FR" {
				return RGB(0x224466)
			}
			return RGB(0x112233)
		})
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    coldApp,
			Width:  80,
			Height: 40,
			Root: Func(func(cx *Cx) Element {
				got := sources.Appearance.Get(cx)
				if !cx.app.isVerifyReadOnly() {
					observed = append(observed, got)
				}
				return Div().Style(NewStyle().Width(80).Height(40).Build()).Paint(PaintBindings{
					Background:  sources.AccentColor,
					TextColor:   derivedColor,
					ScaleEffect: cx.win.ScaleSource(),
					Style: func(at FrameClock, pb *PaintStyleBuilder) {
						paintLoc = locSrc.readSource(at)
						paintConstColor = cs1.AccentColor.readSource(at)
						paintConstLoc = cl1.readSource(at)
					},
				})
			}),
		})
		defer hc.Close()
		hc.Frame()
		dark := defaultSystemPreferences()
		dark.Appearance = AppearanceDark
		dark.HasAccentColor = true
		dark.AccentColor = RGB(0x335577)
		coldApp.applySystemPreferences(dark, true)
		coldApp.applySystemLocale(Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"})
		hc.Frame()
		if !slices.Equal(observed, []Appearance{AppearanceLight, AppearanceDark}) {
			t.Fatalf("cold PreferenceSources reactive deliveries = %v, want [Light Dark]", observed)
		}
		if paintLoc.RegionalFormat != "fr-FR" || paintConstColor != (Color{}) || !localeEqual(paintConstLoc, Locale{}) {
			t.Fatalf("FrameClock readSource bindings mismatch: loc=%+v constColor=%+v constLoc=%+v",
				paintLoc, paintConstColor, paintConstLoc)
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

func TestAppCloseSeamSysEnvClipboardFilePanelAndExternalDragOut(t *testing.T) {
	run := func(dragPanic any, wantPanic any) {
		t.Helper()
		app := NewApp()
		unsub := app.OnClipboardChange(func(DataFormat) {})
		defer unsub()
		plat := &sysEnvFullDetachPlatform{
			panicOnClip: "seam-clip-boom",
		}
		app.attachPlatform(plat)

		panelCanceled := false
		dragCanceled := false
		app.filePanels = append(app.filePanels, &activeFilePanel{
			app:         app,
			cancelPanel: func() { panelCanceled = true },
		})
		app.extDragOuts = append(app.extDragOuts, &externalDragOutSession{
			cancelOp: func() {
				dragCanceled = true
				if dragPanic != nil {
					panic(dragPanic)
				}
			},
		})

		got := expectPanic(t, "M1.6c-2 x M1.6c-3a finishCloseApp seam", func() {
			app.closeApp()
		})
		if got != wantPanic {
			t.Fatalf("closeApp panic = %#v, want %#v", got, wantPanic)
		}
		if plat.detachAct != 1 || plat.detachPrefs != 1 || plat.detachApp != 0 ||
			plat.detachLoc != 1 || plat.detachClip != 1 || plat.detachAsync != 1 {
			t.Fatalf("closeApp platform detach mismatch: act=%d prefs=%d app=%d loc=%d clip=%d async=%d",
				plat.detachAct, plat.detachPrefs, plat.detachApp, plat.detachLoc, plat.detachClip, plat.detachAsync)
		}
		if !panelCanceled || !dragCanceled || len(app.filePanels) != 0 || len(app.extDragOuts) != 0 ||
			app.sysEnv.Load().installedServices != 0 {
			t.Fatalf("closeApp seam cleanup incomplete: panel=%v drag=%v panels=%d drags=%d services=%v",
				panelCanceled, dragCanceled, len(app.filePanels), len(app.extDragOuts), app.sysEnv.Load().installedServices)
		}
	}

	run(nil, "seam-clip-boom")
	errDragUnc := lifecyclePhaseError{op: "seam-ext-drag-uncatchable", phase: "test"}
	run(errDragUnc, errDragUnc)
}

func TestD4675NonUnitStartupBaselineTextScaleContract(t *testing.T) {
	// 1. StartupTextScaleFactor = 1.5 with OS TextScale = 2.0:
	//    SystemPreferences().TextScale keeps raw OS 2.0, while PreferenceSources().TextScale,
	//    live Cx.TextScale(), and offline Cx.TextScale() all return E/B = 2.0/1.5.
	t.Run("ratio_1_5_baseline_live_offline_and_range_clamp", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		plat := &sysEnvRichPlatform{
			startupScale: 1.5,
			snap: platform.SystemPreferencesSnapshot{
				TextScale:          2.0,
				HasFullKeyboard:    true,
				FullKeyboardAccess: true,
			},
		}
		app.attachPlatform(plat)

		var liveScale float32
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                300,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					liveScale = cx.TextScale()
				}
				return Text("Scale").ID("d4675-15-txt").Style(NewStyle().FontSize(15).Build())
			}),
		})
		defer hc.Close()

		want := float32(2.0 / 1.5)
		offCx := &Cx{app: app, offline: &offlineNodeCtx{}}
		if app.SystemPreferences().TextScale != 2.0 {
			t.Fatalf("SystemPreferences().TextScale = %v, want raw OS 2.0", app.SystemPreferences().TextScale)
		}
		if !approxF32(app.PreferenceSources().TextScale.Peek(), want, 1e-5) ||
			!approxF32(liveScale, want, 1e-5) ||
			!approxF32(offCx.TextScale(), want, 1e-5) {
			t.Fatalf("E/B mismatch: source=%v live=%v offline=%v, want %v",
				app.PreferenceSources().TextScale.Peek(), liveScale, offCx.TextScale(), want)
		}
		if info, err := hc.Inspect("d4675-15-txt"); err != nil || !approxF32(info.Text.FontSize, 15*want, 1e-3) {
			t.Fatalf("Inspect FontSize = %+v err=%v, want %v", info.Text, err, 15*want)
		}

		// SetTextScaleRange(0.5, 1.8) clamps E to 1.8 -> E/B = 1.8/1.5 = 1.2.
		app.SetTextScaleRange(0.5, 1.8)
		hc.Frame()
		wantClamped := float32(1.8 / 1.5)
		if app.SystemPreferences().TextScale != 2.0 {
			t.Fatalf("after SetTextScaleRange raw SystemPreferences().TextScale = %v, want 2.0", app.SystemPreferences().TextScale)
		}
		if !approxF32(app.PreferenceSources().TextScale.Peek(), wantClamped, 1e-5) ||
			!approxF32(liveScale, wantClamped, 1e-5) ||
			!approxF32(offCx.TextScale(), wantClamped, 1e-5) {
			t.Fatalf("clamped E/B mismatch: source=%v live=%v offline=%v, want %v",
				app.PreferenceSources().TextScale.Peek(), liveScale, offCx.TextScale(), wantClamped)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("clamped VerifyIncremental: %v", err)
		}
	})

	// 2. StartupTextScaleFactor = 1.25 end-to-end parity with control MinHeight = round(30 * max(1, cx.TextScale())):
	//    - Initial OS TextScale = 1.25 -> logical scale 1.0 (no double scaling: MinHeight=30, FontSize=14);
	//    - Dynamic OS TextScale = 1.50 -> logical scale 1.2 (MinHeight=36, FontSize=16.8);
	//    - SetTextScaleRange(1.0, 1.375) -> logical scale 1.1 (MinHeight=33, FontSize=15.4);
	//    - attachPlatform(nil) unbind resets baseline to 1.0 -> live subscriber refreshes to 1.375 (MinHeight=41, FontSize=19.25).
	t.Run("gnome_1_25_baseline_control_and_text_parity_plus_unbind", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		app.SetTheme(LightTheme())
		plat := &sysEnvRichPlatform{
			startupScale: 1.25,
			snap: platform.SystemPreferencesSnapshot{
				TextScale:          1.25,
				HasFullKeyboard:    true,
				FullKeyboardAccess: true,
			},
		}
		app.attachPlatform(plat)

		var liveScale float32
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                320,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				ts := cx.TextScale()
				if !cx.app.isVerifyReadOnly() {
					liveScale = ts
				}
				geomScale := float32(1)
				if ts > 1 && isFinite(ts) {
					geomScale = ts
				}
				minH := float32(math.Round(float64(30 * geomScale)))
				return Div(
					Text("Regular").ID("d4675-txt").Style(NewStyle().FontSize(14).Build()),
				).ID("d4675-ctrl").Style(NewStyle().Row().AlignItems(Center).MinHeight(minH).Build())
			}),
		})
		defer hc.Close()

		assertState := func(stage string, wantRaw, wantEff, wantMinH, wantFont float32) {
			t.Helper()
			if !approxF32(app.SystemPreferences().TextScale, wantRaw, 1e-5) {
				t.Fatalf("%s raw SystemPreferences().TextScale = %v, want %v", stage, app.SystemPreferences().TextScale, wantRaw)
			}
			if !approxF32(app.PreferenceSources().TextScale.Peek(), wantEff, 1e-5) || !approxF32(liveScale, wantEff, 1e-5) {
				t.Fatalf("%s effective TextScale source=%v live=%v, want %v", stage, app.PreferenceSources().TextScale.Peek(), liveScale, wantEff)
			}
			ctrlInfo, err := hc.Inspect("d4675-ctrl")
			if err != nil || !approxF32(ctrlInfo.Bounds.Height, wantMinH, 1e-3) {
				t.Fatalf("%s ctrl height = %+v err=%v, want %v", stage, ctrlInfo.Bounds, err, wantMinH)
			}
			txtInfo, err := hc.Inspect("d4675-txt")
			if err != nil || txtInfo.Text == nil || !approxF32(txtInfo.Text.FontSize, wantFont, 1e-3) {
				t.Fatalf("%s txt FontSize = %+v err=%v, want %v", stage, txtInfo.Text, err, wantFont)
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("%s VerifyIncremental: %v", stage, err)
			}
		}

		// Startup 1.25 / 1.25 = 1.0 (no double scaling).
		assertState("startup_1_25", 1.25, 1.0, 30, 14)

		// Dynamic OS bump to 1.50 -> 1.50 / 1.25 = 1.2.
		plat.mu.Lock()
		plat.snap.TextScale = 1.50
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		hc.Frame()
		assertState("dynamic_1_50", 1.50, 1.2, 36, 16.8)

		// Range clamp to [1.0, 1.375] -> 1.375 / 1.25 = 1.1.
		app.SetTextScaleRange(1.0, 1.375)
		hc.Frame()
		assertState("clamped_1_375", 1.50, 1.1, 33, 15.4)

		// Unbind platform (attachPlatform(nil)): startupTextScale resets to 1.0,
		// so E/B becomes 1.375 / 1.0 = 1.375 and live Cx.TextScale() subscribers refresh immediately.
		app.attachPlatform(nil)
		hc.Frame()
		assertState("unbind_nil", 1.50, 1.375, 41, 19.25)
	})

	// 3. P1-1: Probe-panic unwind parks Selector/Effect via beginBatch/endBatch(false)
	//    (never runs user callbacks during unwind, still invalidates text layout,
	//    and records catchable panicking postHook errors without swallowing original panic).
	t.Run("unwind_isolates_selector_effect_and_panicking_post_hook", func(t *testing.T) {
		// (a) Selector + sync postHook=drainPost Effect under probe-panic unwind.
		app := NewApp()
		defer app.closeApp()
		app.postHook = app.drainPost

		selRuns := 0
		var selLast float32
		sel := NewSelector(func(rc ReadContext) float32 {
			v := app.PreferenceSources().TextScale.Get(rc)
			if !app.isVerifyReadOnly() {
				selRuns++
				selLast = v
			}
			return v
		})
		effRuns := 0
		var effLast float32
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                260,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Mount(func(ic *InitContext) *d4675ScaleObserverComp {
				Effect(ic, func(cx *Cx) func() {
					effRuns++
					effLast = cx.TextScale()
					return nil
				})
				return &d4675ScaleObserverComp{sel: sel}
			}),
		})
		defer hc.Close()

		p1 := &sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
			startupScale: 2.0,
		}
		app.attachPlatform(p1)
		hc.Frame()
		hBefore := findNodeByID(hc.win.pipeline.tree.rootNode(), "d4675-obs-txt").bounds.Height
		selRunsBefore := selRuns
		effRunsBefore := effRuns

		badProbe := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{TextScale: 2.0},
			onProbePrefs: func() {
				panic("unwind-selector-boom")
			},
		}
		pv := expectPanic(t, "probe panic unwind with selector and sync postHook", func() {
			app.attachPlatform(badProbe)
		})
		if pv != "unwind-selector-boom" {
			t.Fatalf("panic = %v, want unwind-selector-boom", pv)
		}
		// User Selector and Effect callbacks MUST NOT have run during unwind.
		if selRuns != selRunsBefore || effRuns != effRunsBefore {
			t.Fatalf("user callbacks ran during unwind: sel=%d->%d eff=%d->%d",
				selRunsBefore, selRuns, effRunsBefore, effRuns)
		}
		if app.startupTextScaleFactor() != 1.0 || app.layoutTextScale() != 2.0 ||
			app.PreferenceSources().TextScale.Peek() != 2.0 {
			t.Fatalf("unwind state mismatch: baseline=%v layout=%v source=%v",
				app.startupTextScaleFactor(), app.layoutTextScale(), app.PreferenceSources().TextScale.Peek())
		}
		// Text layout invalidation happened before endBatch(false) and takes effect on next Frame.
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("post-unwind Frame VerifyIncremental: %v", err)
		}
		hAfter := findNodeByID(hc.win.pipeline.tree.rootNode(), "d4675-obs-txt").bounds.Height
		if !(hAfter > hBefore*1.5) {
			t.Fatalf("unwind skipped text layout invalidation: before=%v after=%v", hBefore, hAfter)
		}
		// Subsequent drainPost delivers parked Selector & Effect callbacks cleanly.
		app.drainPost()
		if selLast != 2.0 || effLast != 2.0 || effRuns <= effRunsBefore {
			t.Fatalf("post-unwind drain did not deliver updated scale: selLast=%v effLast=%v effRuns=%d->%d",
				selLast, effLast, effRunsBefore, effRuns)
		}

		// (b) Panicking postHook during unwind: caught into errLedger, original panic preserved, text invalidated.
		app2 := NewApp()
		defer app2.closeApp()
		sel2 := NewSelector(func(rc ReadContext) float32 {
			return app2.PreferenceSources().TextScale.Get(rc)
		})
		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app2,
			Width:                260,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Mount(func(ic *InitContext) *d4675ScaleObserverComp {
				Effect(ic, func(cx *Cx) func() {
					_ = cx.TextScale()
					return nil
				})
				return &d4675ScaleObserverComp{sel: sel2}
			}),
		})
		defer hc2.Close()
		app2.attachPlatform(&sysEnvRichPlatform{
			snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
			startupScale: 2.0,
		})
		hc2.Frame()
		h2Before := findNodeByID(hc2.win.pipeline.tree.rootNode(), "d4675-obs-txt").bounds.Height
		app2.postHook = func() { panic("d4675-posthook-unwind-boom") }
		pv2 := expectPanic(t, "probe panic with panicking postHook", func() {
			app2.attachPlatform(&sysEnvRichPlatform{
				snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
				onProbePrefs: func() { panic("d4675-probe-orig-boom") },
			})
		})
		app2.postHook = nil
		if pv2 != "d4675-probe-orig-boom" {
			t.Fatalf("original panic swallowed by postHook: got %v, want d4675-probe-orig-boom", pv2)
		}
		foundHookErr := false
		for _, err := range app2.errLedger.entries {
			if strings.Contains(err.Error(), "postHook panic during unwind: d4675-posthook-unwind-boom") {
				foundHookErr = true
				break
			}
		}
		if !foundHookErr {
			t.Fatalf("expected recorded postHook unwind error in errLedger, got %v", app2.errLedger.entries)
		}
		hc2.Frame()
		if err := hc2.VerifyIncremental(); err != nil {
			t.Fatalf("panicking postHook recovery VerifyIncremental: %v", err)
		}
		h2After := findNodeByID(hc2.win.pipeline.tree.rootNode(), "d4675-obs-txt").bounds.Height
		if !(h2After > h2Before*1.5) {
			t.Fatalf("panicking postHook unwind skipped text invalidation: before=%v after=%v", h2Before, h2After)
		}
	})

	// 4. P1-1 normal tail batch convergence: capExceeded OnError and attachPlatform(nil)
	//    observe already-converged TextScale source, motion mode, and text invalidation.
	t.Run("cap_exceeded_onerror_and_unbind_see_converged_state", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                260,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Text("Converge").ID("cap-conv-txt").Style(NewStyle().FontSize(16).Build()),
		})
		defer hc.Close()
		pStart := &sysEnvFullDetachPlatform{}
		pStart.snap = platform.SystemPreferencesSnapshot{
			TextScale:  2.0,
			MotionMode: platform.MotionWithoutMovement,
		}
		pStart.startupScale = 2.0
		app.attachPlatform(pStart)
		hc.Frame()
		if !app.ReducedMotion() || app.PreferenceSources().TextScale.Peek() != 1.0 {
			t.Fatalf("initial cap convergence setup mismatch: reduced=%v scale=%v",
				app.ReducedMotion(), app.PreferenceSources().TextScale.Peek())
		}

		onErrCalls := 0
		var errScale, errLayout float32
		var errDirty bool
		app.OnError(func(error) {
			onErrCalls++
			errScale = app.PreferenceSources().TextScale.Peek()
			errLayout = app.layoutTextScale()
			txtNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "cap-conv-txt")
			errDirty = txtNode != nil && txtNode.dirty&dirtyLayout != 0
		})
		loopPlat := &sysEnvFullDetachPlatform{}
		loopPlat.snap = platform.SystemPreferencesSnapshot{TextScale: 2.0}
		loopPlat.onWatchPrefs = func(func()) {
			app.attachPlatform(loopPlat)
		}
		app.attachPlatform(loopPlat)
		if onErrCalls != 1 || errScale != 2.0 || errLayout != 2.0 || !errDirty {
			t.Fatalf("capExceeded OnError observed unconverged state: calls=%d scale=%v layout=%v dirty=%v",
				onErrCalls, errScale, errLayout, errDirty)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("capExceeded VerifyIncremental: %v", err)
		}

		// Re-attach pStart then unbind via attachPlatform(nil): source, motion mode, and text invalidation all converge.
		app.attachPlatform(pStart)
		hc.Frame()
		hBound := findNodeByID(hc.win.pipeline.tree.rootNode(), "cap-conv-txt").bounds.Height
		app.attachPlatform(nil)
		if app.PreferenceSources().TextScale.Peek() != app.layoutTextScale() || app.layoutTextScale() != 2.0 {
			t.Fatalf("attachPlatform(nil) unconverged TextScale: source=%v layout=%v",
				app.PreferenceSources().TextScale.Peek(), app.layoutTextScale())
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("attachPlatform(nil) VerifyIncremental: %v", err)
		}
		hUnbound := findNodeByID(hc.win.pipeline.tree.rootNode(), "cap-conv-txt").bounds.Height
		if !(hUnbound > hBound*1.5) {
			t.Fatalf("attachPlatform(nil) did not invalidate text: before=%v after=%v", hBound, hUnbound)
		}
	})

	// 5. P1-2: closeApp() during attachPlatform transition from p1(B=2.0, E=2.0) to p2
	//    must preserve frozen startupTextScale=2.0 so PreferenceSources().TextScale and
	//    offline Cx.TextScale() both stay 1.0 (never torn to 2.0).
	t.Run("close_during_attach_preserves_frozen_baseline_parity", func(t *testing.T) {
		runCase := func(name string, setup func(app *App, p1, p2 *sysEnvRichPlatform), expectPanicVal any) {
			t.Helper()
			t.Run(name, func(t *testing.T) {
				app := NewApp()
				p1 := &sysEnvRichPlatform{
					snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
					startupScale: 2.0,
				}
				app.attachPlatform(p1)
				if app.PreferenceSources().TextScale.Peek() != 1.0 {
					t.Fatalf("p1 setup source = %v, want 1.0", app.PreferenceSources().TextScale.Peek())
				}
				p2 := &sysEnvRichPlatform{
					snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
					startupScale: 1.0,
				}
				setup(app, p1, p2)
				if expectPanicVal != nil {
					got := expectPanic(t, name, func() { app.attachPlatform(p2) })
					if got != expectPanicVal {
						t.Fatalf("panic = %v, want %v", got, expectPanicVal)
					}
				} else {
					app.attachPlatform(p2)
				}
				if app.isAlive() {
					t.Fatalf("%s did not close app", name)
				}
				offCx := &Cx{app: app, offline: &offlineNodeCtx{}}
				gotSource := app.PreferenceSources().TextScale.Peek()
				gotOffline := offCx.TextScale()
				if gotSource != 1.0 || gotOffline != 1.0 {
					t.Fatalf("%s tore frozen TextScale after closeApp: source=%v offline=%v (baseline=%v), want 1.0/1.0",
						name, gotSource, gotOffline, app.startupTextScaleFactor())
				}
			})
		}

		runCase("close_in_watch_install", func(app *App, _, p2 *sysEnvRichPlatform) {
			p2.onWatchPrefs = func(func()) { app.closeApp() }
		}, nil)
		runCase("close_in_probe_return", func(app *App, _, p2 *sysEnvRichPlatform) {
			p2.onProbePrefs = func() { app.closeApp() }
		}, nil)
		runCase("close_in_probe_panic", func(app *App, _, p2 *sysEnvRichPlatform) {
			p2.onProbePrefs = func() {
				app.closeApp()
				panic("close-then-panic")
			}
		}, "close-then-panic")
		t.Run("close_in_detach_old", func(t *testing.T) {
			app := NewApp()
			p1 := &detachClosePlatform{
				onDetachPrefs: func() { app.closeApp() },
			}
			p1.snap = platform.SystemPreferencesSnapshot{TextScale: 2.0}
			p1.startupScale = 2.0
			app.attachPlatform(p1)
			if app.PreferenceSources().TextScale.Peek() != 1.0 {
				t.Fatalf("p1 setup source = %v, want 1.0", app.PreferenceSources().TextScale.Peek())
			}
			p2 := &sysEnvRichPlatform{
				snap:         platform.SystemPreferencesSnapshot{TextScale: 2.0},
				startupScale: 1.0,
			}
			app.attachPlatform(p2)
			if app.isAlive() {
				t.Fatal("close_in_detach_old did not close app")
			}
			offCx := &Cx{app: app, offline: &offlineNodeCtx{}}
			if gotSource, gotOffline := app.PreferenceSources().TextScale.Peek(), offCx.TextScale(); gotSource != 1.0 || gotOffline != 1.0 {
				t.Fatalf("close_in_detach_old tore frozen TextScale: source=%v offline=%v (baseline=%v), want 1.0/1.0",
					gotSource, gotOffline, app.startupTextScaleFactor())
			}
		})
	})
}

type detachClosePlatform struct {
	sysEnvRichPlatform
	onDetachPrefs func()
}

func (p *detachClosePlatform) WatchSystemPreferences(fn func()) {
	if fn == nil && p.onDetachPrefs != nil {
		p.onDetachPrefs()
	}
	p.sysEnvRichPlatform.WatchSystemPreferences(fn)
}

type d4675ScaleObserverComp struct {
	sel *Selector[float32]
}

func (c *d4675ScaleObserverComp) Build(cx *Cx) Element {
	_ = c.sel.Is(cx, 2.0)
	return Text("Observed").ID("d4675-obs-txt").Style(NewStyle().FontSize(16).Build())
}
