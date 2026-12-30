package core

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	maxAttachPlatformRebinds  = 16
	maxSystemOutboxDrainSteps = 32
)

type overrideMode uint8

const (
	overrideFollowSystem overrideMode = iota
	overrideForceTrue
	overrideForceFalse
)

type appPrefSources struct {
	appearance          State[Appearance]
	accentColor         State[Color]
	reducedMotion       State[bool]
	reducedTransparency State[bool]
	highContrast        State[bool]
	forcedColors        State[bool]
	boldText            State[bool]
	textScale           State[float32]
	fullKeyboardAccess  State[bool]
	screenReaderActive  State[bool]
}

func initPrefState[T comparable](st *State[T], app *App, initial T) {
	st.src = sourceCore{ownerApp: app}
	st.value = initial
	st.cmp = classifyCmpKind[T]()
}

func (ps *appPrefSources) init(app *App, prefs SystemPreferences) {
	initPrefState(&ps.appearance, app, prefs.Appearance)
	initPrefState(&ps.accentColor, app, effectiveAccentColor(prefs))
	initPrefState(&ps.reducedMotion, app, prefs.ReducedMotion)
	initPrefState(&ps.reducedTransparency, app, prefs.ReducedTransparency)
	initPrefState(&ps.highContrast, app, prefs.HighContrast)
	initPrefState(&ps.forcedColors, app, prefs.ForcedColors)
	initPrefState(&ps.boldText, app, prefs.BoldText)
	initPrefState(&ps.textScale, app, prefs.TextScale)
	initPrefState(&ps.fullKeyboardAccess, app, prefs.FullKeyboardAccess)
	initPrefState(&ps.screenReaderActive, app, prefs.ScreenReaderActive)
}

func (ps *appPrefSources) readSources() SystemPreferenceSources {
	return SystemPreferenceSources{
		Appearance:          readOnlyState[Appearance]{state: &ps.appearance},
		AccentColor:         readOnlyState[Color]{state: &ps.accentColor},
		ReducedMotion:       readOnlyState[bool]{state: &ps.reducedMotion},
		ReducedTransparency: readOnlyState[bool]{state: &ps.reducedTransparency},
		HighContrast:        readOnlyState[bool]{state: &ps.highContrast},
		ForcedColors:        readOnlyState[bool]{state: &ps.forcedColors},
		BoldText:            readOnlyState[bool]{state: &ps.boldText},
		TextScale:           readOnlyState[float32]{state: &ps.textScale},
		FullKeyboardAccess:  readOnlyState[bool]{state: &ps.fullKeyboardAccess},
		ScreenReaderActive:  readOnlyState[bool]{state: &ps.screenReaderActive},
	}
}

type readOnlyState[T comparable] struct {
	state *State[T]
}

func (s readOnlyState[T]) isNilSource() bool          { return s.state == nil }
func (readOnlyState[T]) isStableSource()              {}
func (s readOnlyState[T]) readSource(fc FrameClock) T { return s.Get(fc) }
func (s readOnlyState[T]) Get(rc ReadContext) T       { return s.state.Get(rc) }
func (s readOnlyState[T]) Peek() T                    { return s.state.Peek() }

type constReadSource[T comparable] struct {
	owner *App
	val   T
}

func (constReadSource[T]) isNilSource() bool            { return false }
func (constReadSource[T]) isStableSource()              {}
func (s constReadSource[T]) readSource(fc FrameClock) T { return s.Get(fc) }

func (s constReadSource[T]) Get(rc ReadContext) T {
	checkClosedSourceRead(s.owner, rc, "PreferenceSource.Get")
	return s.val
}

func (s constReadSource[T]) Peek() T {
	checkPeekAllowed(s.owner, "PreferenceSource.Peek")
	return s.val
}

func constSystemPreferenceSources(app *App) SystemPreferenceSources {
	return SystemPreferenceSources{
		Appearance:          constReadSource[Appearance]{owner: app, val: AppearanceLight},
		AccentColor:         constReadSource[Color]{owner: app},
		ReducedMotion:       constReadSource[bool]{owner: app},
		ReducedTransparency: constReadSource[bool]{owner: app},
		HighContrast:        constReadSource[bool]{owner: app},
		ForcedColors:        constReadSource[bool]{owner: app},
		BoldText:            constReadSource[bool]{owner: app},
		TextScale:           constReadSource[float32]{owner: app, val: defaultTextScale},
		FullKeyboardAccess:  constReadSource[bool]{owner: app, val: true},
		ScreenReaderActive:  constReadSource[bool]{owner: app},
	}
}

type appSystemEnv struct {
	sysPrefs            SystemPreferences
	sysMotionMode       platform.MotionMode
	sysForcedMotionMode platform.MotionMode
	startupTextScale    float32
	motionPref          overrideMode
	fkaPref             overrideMode
	textScaleMin        float32
	textScaleMax        float32
	customTheme         bool

	prefSources appPrefSources

	sysLocale      Locale
	localeOverride *Locale
	localeSource   CustomState[Locale]
	localeSeeded   bool
	autoDir        LayoutDirection

	attachEpoch       uint64
	attaching         bool
	pendingRebind     bool
	pendingRebindPlat platform.Platform
	installedServices attachServiceMask
	prefsSeeded       bool

	onSysPrefs          func(SystemPreferences)
	onLocale            func(Locale)
	prefNotifyDirty     bool
	localeNotifyDirty   bool
	drainingOutbox      bool
	outboxPostScheduled bool
}

func newAppSystemEnv(app *App) *appSystemEnv {
	prefs := defaultSystemPreferences()
	env := &appSystemEnv{
		sysPrefs:         prefs,
		startupTextScale: defaultTextScale,
		textScaleMin:     minAllowedTextScale,
		textScaleMax:     maxAllowedTextScale,
		autoDir:          LayoutDirectionLeftToRight,
		localeSource: CustomState[Locale]{
			src:   sourceCore{ownerApp: app},
			equal: localeEqual,
		},
	}
	env.prefSources.init(app, prefs)
	return env
}

func (s *appSystemEnv) hasDirtyOutbox() bool {
	return s != nil && (s.prefNotifyDirty || s.localeNotifyDirty)
}

func (s *appSystemEnv) readyToDrainOutbox() bool {
	return s != nil && !s.drainingOutbox && s.hasDirtyOutbox()
}

func (s *appSystemEnv) clearDirtyOutboxes() {
	s.prefNotifyDirty = false
	s.localeNotifyDirty = false
}

func (a *App) ensureSysEnv() *appSystemEnv {
	if a == nil {
		return nil
	}
	if env := a.sysEnv.Load(); env != nil {
		return env
	}
	a.postMu.Lock()
	defer a.postMu.Unlock()
	if env := a.sysEnv.Load(); env != nil {
		return env
	}
	if a.lifeState != appAlive {
		return nil
	}
	env := newAppSystemEnv(a)
	a.sysEnv.Store(env)
	return env
}

func isVisibleLiveWindow(win *Window) bool {
	return win != nil && !win.closed && !win.hidden
}

func (a *App) wakeVisibleLiveWindows() {
	if a == nil || len(a.windows) == 0 {
		return
	}
	for _, win := range slices.Clone(a.windows) {
		if !a.canAcceptWindow() {
			break
		}
		if !isVisibleLiveWindow(win) {
			continue
		}
		win.wakeIfNeedsNextFrame()
	}
}

func (a *App) wakeVisibleLiveWindowsCollectUncatchable() any {
	if a == nil || !a.canAcceptWindow() || len(a.windows) == 0 {
		return nil
	}
	var uncatchable any
	for _, win := range slices.Clone(a.windows) {
		if !a.canAcceptWindow() {
			break
		}
		if !isVisibleLiveWindow(win) {
			continue
		}
		if r := callRecover(win.wakeIfNeedsNextFrame); isUncatchablePanic(r) {
			uncatchable = mergePanic(uncatchable, r)
		}
	}
	return uncatchable
}

func (a *App) isAttachAborted(s *appSystemEnv, p platform.Platform) bool {
	return !ffiOutboundAllowed() || !a.canAcceptWindow() || s.pendingRebind || a.currentPlatform() != p
}

func (a *App) canRunPlatformCallbackNow(s *appSystemEnv) bool {
	return a.effectivePhase() == phaseIdle &&
		!a.isVerifyReadOnly() &&
		!a.isEngineBusyForSideEffects() &&
		(s == nil || !s.attaching)
}

func (a *App) isCurrentPlatformToken(p platform.Platform, epoch uint64) bool {
	if a == nil || p == nil || !a.canAdmitHostOutbound() || !a.canAcceptWindow() || a.currentPlatform() != p {
		return false
	}
	env := a.sysEnv.Load()
	return env != nil && env.attachEpoch == epoch
}

func (a *App) wrapPlatformCallback(p platform.Platform, epoch uint64, fn func(platform.Platform, uint64)) func() {
	return func() {
		if !a.canAcceptWindow() || !a.canAdmitHostOutbound() {
			return
		}
		run := func() {
			if !a.isCurrentPlatformToken(p, epoch) {
				return
			}
			fn(p, epoch)
		}
		if !a.isSameGoroutineAsCreator() {
			a.postExternal(run)
			return
		}
		if !a.canRunPlatformCallbackNow(a.sysEnv.Load()) {
			a.postExternal(run)
			return
		}
		run()
	}
}

type attachServiceMask uint8

const (
	attachSvcAsyncClip attachServiceMask = 1 << iota
	attachSvcClipWatch
	attachSvcActivation
	attachSvcWatchPrefs
	attachSvcWatchAppear
	attachSvcWatchLocale
	attachSvcAllWatchers = attachSvcWatchPrefs | attachSvcWatchAppear | attachSvcWatchLocale
)

// detachPlatformMaskCollectPanic is a canonical teardown primitive: it runs
// even while realAppHost is stopping during normal Quit, and checks
// ffiOutboundAllowed before each individual native detach step.
func detachPlatformMaskCollectPanic(p platform.Platform, mask attachServiceMask) any {
	if p == nil || mask == 0 || !ffiOutboundAllowed() {
		return nil
	}
	var merged any
	if mask&attachSvcWatchPrefs != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		if src, ok := p.(platform.SystemPreferencesSource); ok {
			merged = mergePanic(merged, callRecover(func() {
				src.WatchSystemPreferences(nil)
			}))
		}
	}
	if mask&attachSvcWatchAppear != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		merged = mergePanic(merged, callRecover(func() {
			p.WatchAppearance(nil)
		}))
	}
	if mask&attachSvcWatchLocale != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		if lw, ok := p.(platform.LocaleWatcher); ok {
			merged = mergePanic(merged, callRecover(func() {
				lw.WatchLocale(nil)
			}))
		}
	}
	if mask&attachSvcClipWatch != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		if cw, ok := p.(platform.ClipboardWatcher); ok {
			merged = mergePanic(merged, callRecover(func() {
				cw.WatchClipboard(nil)
			}))
		}
	}
	if mask&attachSvcAsyncClip != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		if ac, ok := p.(platform.AsyncClipboard); ok {
			merged = mergePanic(merged, callRecover(func() {
				ac.SetClipboardWriteHandler(nil)
			}))
		}
	}
	if mask&attachSvcActivation != 0 {
		if !ffiOutboundAllowed() {
			return merged
		}
		if ap, ok := p.(platform.ActivationPlatform); ok {
			merged = mergePanic(merged, callRecover(func() {
				ap.SetActivationHandler(nil)
			}))
		}
	}
	return merged
}

func (a *App) detachOldPlatform(old platform.Platform, mask attachServiceMask) {
	if merged := detachPlatformMaskCollectPanic(old, mask); merged != nil {
		panic(merged)
	}
}

func (a *App) installedPlatformDetachMask(s *appSystemEnv) attachServiceMask {
	mask := s.installedServices
	if a.clipboard.watcherAttached {
		mask |= attachSvcClipWatch
	}
	return mask
}

func (a *App) clearPlatformBindingState(s *appSystemEnv) {
	s.installedServices = 0
	s.attachEpoch++
	s.sysForcedMotionMode = 0
	a.actBindGen.Add(1)
	a.clipboard.clearLast()
	a.clipboard.watcherAttached = false
	a.setPlatformLocked(nil)
}

func (a *App) attachPlatformServices(
	s *appSystemEnv,
	p platform.Platform,
	inFlightHook *attachServiceMask,
) bool {
	if !ffiOutboundAllowed() {
		return false
	}
	if ac, ok := p.(platform.AsyncClipboard); ok {
		s.installedServices |= attachSvcAsyncClip
		*inFlightHook = attachSvcAsyncClip
		ac.SetClipboardWriteHandler(func(res platform.ClipboardWriteResult) {
			if !a.canAdmitHostOutbound() {
				return
			}
			a.onAsyncClipboardWriteResult(res)
		})
		if a.isAttachAborted(s, p) {
			return false
		}
		*inFlightHook = 0
	}
	if !ffiOutboundAllowed() {
		return false
	}
	if _, ok := p.(platform.ClipboardWatcher); ok && len(a.clipboard.changeSubs) > 0 {
		*inFlightHook = attachSvcClipWatch
		a.ensureClipboardWatcherAttached()
		*inFlightHook = 0
		if a.isAttachAborted(s, p) {
			return false
		}
	}
	if !ffiOutboundAllowed() {
		return false
	}
	if ip, ok := p.(platform.IdentityPlatform); ok {
		if id := a.Identity(); id != (AppIdentity{}) {
			ip.SetIdentity(platform.AppIdentity{
				ID:      id.ID,
				Name:    id.Name,
				Version: id.Version,
			})
			if a.isAttachAborted(s, p) {
				return false
			}
		}
	}
	if !ffiOutboundAllowed() {
		return false
	}
	if ap, ok := p.(platform.ActivationPlatform); ok {
		s.installedServices |= attachSvcActivation
		*inFlightHook = attachSvcActivation
		gen := a.actBindGen.Add(1)
		ap.SetActivationHandler(func(payload platform.ActivationPayload) {
			a.enqueuePlatformActivation(gen, payload)
		})
		if a.isAttachAborted(s, p) {
			return false
		}
		*inFlightHook = 0
	}
	return true
}

func (a *App) installSystemWatchers(
	s *appSystemEnv,
	p platform.Platform,
	epoch uint64,
	inFlightHook *attachServiceMask,
) bool {
	if !ffiOutboundAllowed() {
		return false
	}
	if src, ok := p.(platform.SystemPreferencesSource); ok {
		s.installedServices |= attachSvcWatchPrefs
		*inFlightHook = attachSvcWatchPrefs
		src.WatchSystemPreferences(a.wrapPlatformCallback(p, epoch, a.onPlatformPreferencesChanged))
	} else {
		s.installedServices |= attachSvcWatchAppear
		*inFlightHook = attachSvcWatchAppear
		p.WatchAppearance(a.wrapPlatformCallback(p, epoch, a.onPlatformPreferencesChanged))
	}
	if a.isAttachAborted(s, p) {
		return false
	}
	*inFlightHook = 0
	if !ffiOutboundAllowed() {
		return false
	}
	if lw, ok := p.(platform.LocaleWatcher); ok {
		s.installedServices |= attachSvcWatchLocale
		*inFlightHook = attachSvcWatchLocale
		lw.WatchLocale(a.wrapPlatformCallback(p, epoch, a.onPlatformLocaleChanged))
		if a.isAttachAborted(s, p) {
			return false
		}
		*inFlightHook = 0
	}
	return true
}

func (a *App) prepareAttachTextLayoutInvalidation(env *appSystemEnv, prevLayoutScale *float32, prevBold *bool) (float32, bool) {
	if a.currentPlatform() == nil {
		env.startupTextScale = defaultTextScale
	}
	nextLayoutScale := a.layoutTextScale()
	if nextLayoutScale != *prevLayoutScale || env.sysPrefs.BoldText != *prevBold {
		a.invalidateWindowsTextLayoutForPreferencesDirty()
		*prevLayoutScale = nextLayoutScale
		*prevBold = env.sysPrefs.BoldText
	}
	return nextLayoutScale, env.prefSources.textScale.value != nextLayoutScale
}

func (a *App) syncAttachTextLayoutInvalidationInBatch(env *appSystemEnv, prevLayoutScale *float32, prevBold *bool) {
	if nextLayoutScale, needSet := a.prepareAttachTextLayoutInvalidation(env, prevLayoutScale, prevBold); needSet {
		env.prefSources.textScale.Set(nextLayoutScale)
	}
}

func (a *App) syncAttachTextLayoutInvalidationOnUnwind(env *appSystemEnv, prevLayoutScale *float32, prevBold *bool) {
	if !a.canAcceptWindow() {
		return
	}
	if nextLayoutScale, needSet := a.prepareAttachTextLayoutInvalidation(env, prevLayoutScale, prevBold); needSet {
		tok := a.beginBatch()
		defer a.endBatch(false, tok)
		env.prefSources.textScale.Set(nextLayoutScale)
	}
}

func (a *App) syncAttachMotionMode(env *appSystemEnv) {
	if !a.isAlive() {
		return
	}
	a.applyMotionMode(desiredMotionModeFromEnv(env), false)
}

func (a *App) finishSystemOutboxOnUnwindCollectPanic(env *appSystemEnv) any {
	if !a.canAcceptWindow() {
		return nil
	}
	var merged any
	if env.hasDirtyOutbox() {
		merged = mergePanic(merged, a.enqueueSystemOutboxPostOnUnwindCollectPanic(env))
	}
	return mergePanic(merged, a.wakeVisibleLiveWindowsCollectUncatchable())
}

func (a *App) attachPlatformTx(p platform.Platform) {
	if !ffiOutboundAllowed() {
		return
	}
	if env := a.sysEnv.Load(); a.currentPlatform() == nil && p == nil && (env == nil || !env.attaching) {
		return
	}
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	if env.attaching {
		env.pendingRebind = true
		env.pendingRebindPlat = p
		return
	}
	prevLayoutScale := a.layoutTextScale()
	prevBold := env.sysPrefs.BoldText
	normalReturn := false
	capExceeded := false
	defer func() {
		if normalReturn {
			return
		}
		orig := recover()
		if !a.admitUserCallback() {
			if orig != nil {
				panic(orig)
			}
			return
		}
		invalPanic := callRecover(func() {
			a.syncAttachTextLayoutInvalidationOnUnwind(env, &prevLayoutScale, &prevBold)
		})
		motionPanic := callRecover(func() {
			a.syncAttachMotionMode(env)
		})
		cleanupPanic := a.finishSystemOutboxOnUnwindCollectPanic(env)
		if finalPanic := mergePanic(mergePanic(mergePanic(orig, invalPanic), motionPanic), cleanupPanic); finalPanic != nil {
			panic(finalPanic)
		}
	}()
	func() {
		env.attaching = true
		defer func() {
			env.attaching = false
			env.pendingRebind = false
			env.pendingRebindPlat = nil
		}()
		a.attachPlatformOnce(env, p, &prevLayoutScale, &prevBold)
		for rebinds := 0; env.pendingRebind && a.canAcceptWindow() && ffiOutboundAllowed(); rebinds++ {
			if rebinds >= maxAttachPlatformRebinds {
				env.pendingRebind = false
				env.pendingRebindPlat = nil
				if old := a.currentPlatform(); old != nil && a.canAcceptWindow() {
					oldMask := a.installedPlatformDetachMask(env)
					a.clearPlatformBindingState(env)
					a.detachOldPlatform(old, oldMask)
				}
				capExceeded = true
				return
			}
			next := env.pendingRebindPlat
			env.pendingRebind = false
			env.pendingRebindPlat = nil
			a.attachPlatformOnce(env, next, &prevLayoutScale, &prevBold)
		}
	}()
	if !a.admitUserCallback() {
		normalReturn = true
		return
	}
	if a.canAcceptWindow() {
		a.Batch(func() {
			a.syncAttachTextLayoutInvalidationInBatch(env, &prevLayoutScale, &prevBold)
			a.syncAttachMotionMode(env)
			if capExceeded {
				a.recordAppError(fmt.Errorf("core: platform rebind loop exceeded %d steps", maxAttachPlatformRebinds))
			}
		})
	}
	if a.canAcceptWindow() && a.admitUserCallback() {
		a.wakeVisibleLiveWindows()
	}
	normalReturn = true
	if a.canAcceptWindow() && a.admitUserCallback() {
		a.flushOrScheduleSystemOutboxes()
	}
}

func (a *App) attachPlatformOnce(
	s *appSystemEnv,
	p platform.Platform,
	prevLayoutScale *float32,
	prevBold *bool,
) {
	oldPlat, oldMask := a.currentPlatform(), a.installedPlatformDetachMask(s)
	a.clearPlatformBindingState(s)
	a.detachOldPlatform(oldPlat, oldMask)
	if !ffiOutboundAllowed() || !a.canAcceptWindow() || s.pendingRebind || p == nil {
		return
	}

	a.setPlatformLocked(p)
	var inFlightHook attachServiceMask
	committed := false
	defer func() {
		if committed {
			return
		}
		orig := recover()
		var detachMask attachServiceMask
		if a.isAlive() && a.currentPlatform() == p {
			detachMask = a.installedPlatformDetachMask(s)
			a.clearPlatformBindingState(s)
		} else if !a.isAlive() {
			a.clearPlatformIfMatches(p)
			detachMask = inFlightHook
		}
		rbPanic := detachPlatformMaskCollectPanic(p, detachMask)
		if merged := mergePanic(orig, rbPanic); merged != nil {
			panic(merged)
		}
	}()

	if !a.attachPlatformServices(s, p, &inFlightHook) {
		return
	}
	if !a.installSystemWatchers(s, p, s.attachEpoch, &inFlightHook) {
		return
	}

	nextBaseline := readStartupTextScaleFactor(p)
	if a.isAttachAborted(s, p) {
		return
	}
	nextPrefs, nextMotionMode := readPlatformPreferencesAndMotion(p)
	if a.isAttachAborted(s, p) {
		return
	}
	nextForcedMode := readPlatformForcedMotionMode(p)
	if a.isAttachAborted(s, p) {
		return
	}
	nextLocale := readPlatformLocale(p)
	if a.isAttachAborted(s, p) {
		return
	}

	committed = true
	prevPrefs := s.sysPrefs
	wasPrefsSeeded := s.prefsSeeded
	prevLocale := s.sysLocale
	wasLocaleSeeded := s.localeSeeded
	prevEffLangs := a.effectiveLocale().Languages
	s.startupTextScale = nextBaseline
	s.sysPrefs = nextPrefs
	s.sysMotionMode = nextMotionMode
	s.sysForcedMotionMode = nextForcedMode
	s.prefsSeeded = true
	s.sysLocale = normalizeLocale(nextLocale)
	s.localeSeeded = true

	a.Batch(func() {
		a.syncPrefSourcesInBatch(s)
		a.applyMotionMode(desiredMotionModeFromEnv(s), false)
		if !s.customTheme {
			a.syncDefaultThemeInBatch(nextPrefs)
		}
		a.syncEffectiveLocaleAndFontsInBatch(s, prevEffLangs)
		a.syncAttachTextLayoutInvalidationInBatch(s, prevLayoutScale, prevBold)
		if wasPrefsSeeded && nextPrefs != prevPrefs {
			s.prefNotifyDirty = true
		}
		if wasLocaleSeeded && !localeEqual(s.sysLocale, prevLocale) {
			s.localeNotifyDirty = true
		}
	})
}

func (a *App) closeSystemEnvOnClose() {
	env := a.sysEnv.Load()
	if env == nil {
		return
	}
	env.attachEpoch++
	watchMask := env.installedServices & attachSvcAllWatchers
	env.installedServices &^= attachSvcAllWatchers
	env.pendingRebind = false
	env.pendingRebindPlat = nil
	env.onSysPrefs = nil
	env.onLocale = nil
	env.clearDirtyOutboxes()
	env.outboxPostScheduled = false
	// Canonical teardown: runs even while realAppHost is stopping during normal
	// Quit, and fails closed only when the process FFI fatal latch is tripped.
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return
	}
	if merged := detachPlatformMaskCollectPanic(plat, watchMask); merged != nil {
		panic(merged)
	}
}

func (a *App) canDrainSystemOutboxNow() bool {
	return a != nil && a.canFlushNow() && a.flushingSelDepth == 0 && !a.isVerifyReadOnly()
}

func (a *App) queueSystemOutboxPostEntry(s *appSystemEnv) {
	if !s.outboxPostScheduled {
		s.outboxPostScheduled = true
		a.postQueue = append(a.postQueue, a.runScheduledSystemOutboxes)
	}
}

func (a *App) enqueueSystemOutboxPost(s *appSystemEnv) {
	a.queueSystemOutboxPostEntry(s)
	a.schedulePostIfReady()
}

func (a *App) enqueueSystemOutboxPostOnUnwindCollectPanic(s *appSystemEnv) any {
	a.queueSystemOutboxPostEntry(s)
	schedPanic := callRecover(a.schedulePostOnUnwind)
	wakePanic := a.wakeWindowsWithPendingSideEffectsCollectUncatchable()
	return mergePanic(schedPanic, wakePanic)
}

func (a *App) runScheduledSystemOutboxes() {
	if env := a.sysEnv.Load(); env != nil {
		env.outboxPostScheduled = false
	}
	a.drainSystemOutboxes()
}

func (a *App) flushOrScheduleSystemOutboxes() {
	if a == nil {
		return
	}
	env := a.sysEnv.Load()
	if !env.readyToDrainOutbox() {
		return
	}
	if !a.canAcceptWindow() {
		return
	}
	if !a.canDrainSystemOutboxNow() {
		a.enqueueSystemOutboxPost(env)
		return
	}
	a.drainSystemOutboxes()
}

func (a *App) drainPrefOutbox(env *appSystemEnv, steps *int, tripped *bool) {
	for a.canAcceptWindow() && a.canAdmitHostOutbound() && !*tripped && env.prefNotifyDirty {
		if *steps >= maxSystemOutboxDrainSteps {
			*tripped = true
			env.prefNotifyDirty = false
			a.recordAppError(fmt.Errorf("core: system preferences notification loop exceeded %d steps", maxSystemOutboxDrainSteps))
			return
		}
		env.prefNotifyDirty = false
		if cb := env.onSysPrefs; cb != nil {
			*steps++
			snap := env.sysPrefs
			a.runHostCallbackScope(func() {
				cb(snap)
			})
		}
	}
}

func (a *App) drainLocaleOutbox(env *appSystemEnv, steps *int, tripped *bool) {
	for a.canAcceptWindow() && a.canAdmitHostOutbound() && !*tripped && env.localeNotifyDirty {
		if *steps >= maxSystemOutboxDrainSteps {
			*tripped = true
			env.localeNotifyDirty = false
			a.recordAppError(fmt.Errorf("core: system locale notification loop exceeded %d steps", maxSystemOutboxDrainSteps))
			return
		}
		env.localeNotifyDirty = false
		if cb := env.onLocale; cb != nil {
			*steps++
			snap := env.sysLocale.clone()
			a.runHostCallbackScope(func() {
				cb(snap)
			})
		}
	}
}

func (a *App) drainSystemOutboxes() {
	if a == nil || !a.canAdmitHostOutbound() {
		return
	}
	env := a.sysEnv.Load()
	if !env.readyToDrainOutbox() {
		return
	}
	env.drainingOutbox = true
	normalReturn := false
	prefSteps := 0
	localeSteps := 0
	prefTripped := false
	localeTripped := false
	defer func() {
		orig := recover()
		if prefTripped {
			env.prefNotifyDirty = false
		}
		if localeTripped {
			env.localeNotifyDirty = false
		}
		env.drainingOutbox = false
		var postPanic any
		if !normalReturn && a.canAcceptWindow() && a.canAdmitHostOutbound() && env.hasDirtyOutbox() {
			postPanic = a.enqueueSystemOutboxPostOnUnwindCollectPanic(env)
		}
		if merged := mergePanic(orig, postPanic); merged != nil {
			panic(merged)
		}
	}()
	for a.canAcceptWindow() && a.canAdmitHostOutbound() && ((!prefTripped && env.prefNotifyDirty) || (!localeTripped && env.localeNotifyDirty)) {
		a.drainPrefOutbox(env, &prefSteps, &prefTripped)
		a.drainLocaleOutbox(env, &localeSteps, &localeTripped)
	}
	normalReturn = true
}

// ---------------------------------------------------------------------------
// Per-call FFI-gated native preference and locale readers (kept inside
// whitelisted system_env.go so preferences.go and locale.go stay 0-FFI).
// ---------------------------------------------------------------------------

func readStartupTextScaleFactor(plat platform.Platform) float32 {
	if plat == nil || !ffiOutboundAllowed() {
		return defaultTextScale
	}
	if baseSrc, ok := plat.(platform.TextScaleBaselineSource); ok {
		if scale := baseSrc.StartupTextScaleFactor(); ffiOutboundAllowed() && isFinite(scale) && scale > 0 {
			return scale
		}
	}
	return defaultTextScale
}

func readPlatformPreferencesAndMotion(plat platform.Platform) (SystemPreferences, platform.MotionMode) {
	if plat == nil || !ffiOutboundAllowed() {
		return defaultSystemPreferences(), platform.MotionFull
	}
	if src, ok := plat.(platform.SystemPreferencesSource); ok {
		snap := src.SystemPreferences()
		if !ffiOutboundAllowed() {
			return defaultSystemPreferences(), platform.MotionFull
		}
		return snapshotToPreferences(snap), normalizeMotionMode(snap.MotionMode)
	}
	prefs := defaultSystemPreferences()
	if !ffiOutboundAllowed() {
		return defaultSystemPreferences(), platform.MotionFull
	}
	if plat.DarkAppearance() {
		prefs.Appearance = AppearanceDark
	}
	if !ffiOutboundAllowed() {
		return defaultSystemPreferences(), platform.MotionFull
	}
	mode := normalizeMotionMode(plat.MotionMode(false))
	prefs.ReducedMotion = mode != platform.MotionFull
	if !ffiOutboundAllowed() {
		return defaultSystemPreferences(), platform.MotionFull
	}
	prefs.DoubleClickInterval = plat.DoubleClickInterval()
	if !ffiOutboundAllowed() {
		return defaultSystemPreferences(), platform.MotionFull
	}
	return normalizeSystemPreferences(prefs), mode
}

func readPlatformForcedMotionMode(plat platform.Platform) platform.MotionMode {
	if plat == nil || !ffiOutboundAllowed() {
		return 0
	}
	mode := normalizeMotionMode(plat.MotionMode(true))
	if !ffiOutboundAllowed() {
		return 0
	}
	if mode != platform.MotionFull {
		return mode
	}
	return platform.MotionWithoutMovement
}

func readPlatformPreferences(plat platform.Platform) SystemPreferences {
	prefs, _ := readPlatformPreferencesAndMotion(plat)
	return prefs
}

func (a *App) onPlatformPreferencesChanged(p platform.Platform, epoch uint64) {
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	nextPrefs, nextMode := readPlatformPreferencesAndMotion(p)
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	nextForcedMode := readPlatformForcedMotionMode(p)
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	a.applySystemPreferencesWithMotion(nextPrefs, nextMode, nextForcedMode, true, true)
}

func applyDatePreferences(plat platform.Platform, l Locale) Locale {
	if plat == nil || !ffiOutboundAllowed() {
		return l
	}
	reader, ok := plat.(platform.LocaleDatePreferences)
	if !ok {
		return l
	}
	dp := reader.DatePreferences()
	if !ffiOutboundAllowed() {
		return l
	}
	l.FirstWeekday = nil
	if dp.FirstWeekday != nil {
		wd := *dp.FirstWeekday
		l.FirstWeekday = &wd
	}
	l.HourCycle = HourCycleDefault
	switch dp.HourCycle {
	case 12:
		l.HourCycle = HourCycle12
	case 24:
		l.HourCycle = HourCycle24
	}
	return l
}

func applyNumberPreferences(plat platform.Platform, l Locale) Locale {
	if plat == nil || !ffiOutboundAllowed() {
		return l
	}
	reader, ok := plat.(platform.LocaleNumberPreferences)
	if !ok {
		return l
	}
	np := reader.NumberPreferences()
	if !ffiOutboundAllowed() {
		return l
	}
	l.DecimalSeparator = np.DecimalSeparator
	l.GroupingSeparator = np.GroupingSeparator
	l.numberGrouping = np.Grouping
	l.sourceRegionalFormat = l.RegionalFormat
	l.hasNumberSource = true
	return l
}

func readPlatformLocale(plat platform.Platform) Locale {
	if !ffiOutboundAllowed() {
		return Locale{}
	}
	var l Locale
	if src, ok := plat.(platform.LocaleSource); ok {
		snap := src.SystemLocale()
		if !ffiOutboundAllowed() {
			return Locale{}
		}
		l = Locale{
			Languages:      slices.Clone(snap.Languages),
			RegionalFormat: snap.RegionalFormat,
		}
	} else {
		l = readSystemLocale()
	}
	if !ffiOutboundAllowed() {
		return Locale{}
	}
	l = applyDatePreferences(plat, l)
	if !ffiOutboundAllowed() {
		return Locale{}
	}
	return normalizeLocale(applyNumberPreferences(plat, l))
}

func (a *App) readPlatformLocaleChangeForOS(p platform.Platform, goos string) Locale {
	if !ffiOutboundAllowed() {
		return Locale{}
	}
	if _, hasSource := p.(platform.LocaleSource); hasSource || goos != "linux" {
		return readPlatformLocale(p)
	}
	l := applyDatePreferences(p, a.storedSystemLocale().clone())
	if !ffiOutboundAllowed() {
		return Locale{}
	}
	return normalizeLocale(applyNumberPreferences(p, l))
}

func (a *App) onPlatformLocaleChanged(p platform.Platform, epoch uint64) {
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	next := a.readPlatformLocaleChangeForOS(p, runtime.GOOS)
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	a.applySystemLocale(next)
}

func (a *App) invalidateWindowsTextLayoutForPreferencesDirty() {
	if a == nil || len(a.windows) == 0 {
		return
	}
	for _, win := range a.windows {
		if win != nil {
			win.invalidateTextLayoutForPreferencesDirty()
		}
	}
}

func markTextNodeDirtyForEnv(tree *treeStore, node *RenderNode, includeSemantics bool) bool {
	if node.kind != kindText && node.kind != kindEditableText {
		return false
	}
	if node.layoutID != invalidLayoutID && tree.layout != nil {
		tree.layout.MarkDirty(node.layoutID)
	}
	flags := dirtyLayout | dirtyPaint | dirtySummary
	if includeSemantics {
		flags |= dirtySemantics
	}
	if node.kind == kindEditableText {
		tree.editableNeedsResolve = true
	}
	tree.markDirty(node, flags)
	return true
}

func walkLayerTextNodesForEnv(tree *treeStore, node *RenderNode, includeSemantics bool) bool {
	if node == nil || node.skipMainLayer() {
		return false
	}
	hit := markTextNodeDirtyForEnv(tree, node, includeSemantics)
	for _, child := range node.children {
		if walkLayerTextNodesForEnv(tree, child, includeSemantics) {
			hit = true
		}
	}
	return hit
}

func (w *Window) invalidateTextLayoutForPreferencesDirty() {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	tree := w.pipeline.tree
	hit := walkLayerTextNodesForEnv(tree, tree.rootNode(), true)
	for _, ovID := range tree.overlays {
		ovNode := tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		includeSem := ovNode.flags&flagHidden == 0
		for _, child := range ovNode.children {
			if walkLayerTextNodesForEnv(tree, child, includeSem) {
				hit = true
			}
		}
	}
	if hit {
		w.pipeline.render.visualStale = true
	}
}
