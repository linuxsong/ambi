package core

import (
	"fmt"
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
	sysPrefs         SystemPreferences
	startupTextScale float32
	motionPref       overrideMode
	fkaPref          overrideMode
	textScaleMin     float32
	textScaleMax     float32
	customTheme      bool

	prefSources appPrefSources

	sysLocale      Locale
	localeOverride *Locale
	localeSource   CustomState[Locale]
	localeSeeded   bool
	autoDir        LayoutDirection

	attachEpoch       uint64
	attachingDepth    int
	pendingRebind     bool
	pendingRebindPlat platform.Platform
	watchersInstalled bool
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

func (a *App) wakeVisibleLiveWindows() {
	if a == nil || len(a.windows) == 0 {
		return
	}
	for _, win := range slices.Clone(a.windows) {
		if win == nil || win.closed || win.hidden {
			continue
		}
		win.wakeIfNeedsNextFrame()
	}
}

func (a *App) isAttachAborted(s *appSystemEnv, p platform.Platform) bool {
	return !a.canAcceptWindow() || s.pendingRebind || a.plat != p
}

func (a *App) canRunPlatformCallbackNow(s *appSystemEnv) bool {
	return a.effectivePhase() == phaseIdle &&
		!a.isVerifyReadOnly() &&
		!a.isEngineBusyForSideEffects() &&
		(s == nil || s.attachingDepth == 0)
}

func (a *App) isCurrentPlatformToken(p platform.Platform, epoch uint64) bool {
	if a == nil || p == nil || !a.canAcceptWindow() || a.plat != p {
		return false
	}
	env := a.sysEnv.Load()
	return env != nil && env.attachEpoch == epoch
}

func (a *App) wrapPlatformCallback(p platform.Platform, epoch uint64, fn func(platform.Platform, uint64)) func() {
	return func() {
		if !a.canAcceptWindow() {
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

func detachSystemWatchersCollectPanic(p platform.Platform) any {
	if p == nil {
		return nil
	}
	var merged any
	if src, ok := p.(platform.SystemPreferencesSource); ok {
		merged = mergePanic(merged, callRecover(func() {
			src.WatchSystemPreferences(nil)
		}))
	}
	merged = mergePanic(merged, callRecover(func() {
		p.WatchAppearance(nil)
	}))
	if lw, ok := p.(platform.LocaleWatcher); ok {
		merged = mergePanic(merged, callRecover(func() {
			lw.WatchLocale(nil)
		}))
	}
	return merged
}

type attachServiceMask uint8

const (
	attachSvcAsyncClip attachServiceMask = 1 << iota
	attachSvcClipWatch
	attachSvcActivation
	attachSvcSysWatchers
	attachSvcAllServices = attachSvcAsyncClip | attachSvcClipWatch | attachSvcActivation
)

func detachPlatformMaskCollectPanic(p platform.Platform, mask attachServiceMask) any {
	if p == nil || mask == 0 {
		return nil
	}
	var merged any
	if mask&attachSvcSysWatchers != 0 {
		merged = mergePanic(merged, detachSystemWatchersCollectPanic(p))
	}
	if cw, ok := p.(platform.ClipboardWatcher); ok && mask&attachSvcClipWatch != 0 {
		merged = mergePanic(merged, callRecover(func() {
			cw.WatchClipboard(nil)
		}))
	}
	if ac, ok := p.(platform.AsyncClipboard); ok && mask&attachSvcAsyncClip != 0 {
		merged = mergePanic(merged, callRecover(func() {
			ac.SetClipboardWriteHandler(nil)
		}))
	}
	if ap, ok := p.(platform.ActivationPlatform); ok && mask&attachSvcActivation != 0 {
		merged = mergePanic(merged, callRecover(func() {
			ap.SetActivationHandler(nil)
		}))
	}
	return merged
}

func detachPlatformCollectPanic(p platform.Platform, detachSysWatchers bool) any {
	mask := attachSvcAllServices
	if detachSysWatchers {
		mask |= attachSvcSysWatchers
	}
	return detachPlatformMaskCollectPanic(p, mask)
}

func (a *App) detachOldPlatform(old platform.Platform, detachSysWatchers bool) {
	if merged := detachPlatformCollectPanic(old, detachSysWatchers); merged != nil {
		panic(merged)
	}
}

type attachPlatformSnapshot struct {
	oldPlat          platform.Platform
	oldHadSysWatcher bool
	oldStartupScale  float32
}

func (a *App) attachPlatformServices(s *appSystemEnv, p platform.Platform, installed *attachServiceMask) bool {
	if ac, ok := p.(platform.AsyncClipboard); ok {
		*installed |= attachSvcAsyncClip
		ac.SetClipboardWriteHandler(a.onAsyncClipboardWriteResult)
		if !a.canAcceptWindow() {
			ac.SetClipboardWriteHandler(nil)
			return false
		}
		if a.isAttachAborted(s, p) {
			return false
		}
	}
	if _, ok := p.(platform.ClipboardWatcher); ok && len(a.clipboard.changeSubs) > 0 {
		*installed |= attachSvcClipWatch
	}
	a.ensureClipboardWatcherAttached()
	if a.isAttachAborted(s, p) {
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
	if ap, ok := p.(platform.ActivationPlatform); ok {
		*installed |= attachSvcActivation
		gen := a.actBindGen.Add(1)
		ap.SetActivationHandler(func(payload platform.ActivationPayload) {
			a.enqueuePlatformActivation(gen, payload)
		})
		if !a.canAcceptWindow() {
			ap.SetActivationHandler(nil)
			return false
		}
	}
	return !a.isAttachAborted(s, p)
}

func (a *App) detachUncommittedPlatformCollectPanic(
	s *appSystemEnv,
	p platform.Platform,
	installed attachServiceMask,
) any {
	if !a.canAcceptWindow() || a.plat != p {
		return nil
	}
	if s.watchersInstalled {
		installed |= attachSvcSysWatchers
	}
	if a.clipboard.watcherAttached {
		installed |= attachSvcClipWatch
	}
	s.watchersInstalled = false
	s.attachEpoch++
	s.startupTextScale = defaultTextScale
	a.actBindGen.Add(1)
	a.clipboard.clearLast()
	a.clipboard.watcherAttached = false
	a.plat = nil
	return detachPlatformMaskCollectPanic(p, installed)
}

func (a *App) restoreOldPlatformCollectPanic(s *appSystemEnv, snap attachPlatformSnapshot) any {
	s.startupTextScale = snap.oldStartupScale
	if snap.oldPlat == nil {
		a.plat = nil
		return nil
	}
	s.attachingDepth++
	defer func() {
		s.attachingDepth--
		s.pendingRebind = false
		s.pendingRebindPlat = nil
	}()
	a.plat = snap.oldPlat
	var merged any
	var installed attachServiceMask
	servicesOK := false
	merged = mergePanic(merged, callRecover(func() {
		servicesOK = a.attachPlatformServices(s, snap.oldPlat, &installed)
	}))
	if !servicesOK {
		return mergePanic(merged, a.detachUncommittedPlatformCollectPanic(s, snap.oldPlat, installed))
	}
	if !snap.oldHadSysWatcher {
		return merged
	}
	s.attachEpoch++
	epoch := s.attachEpoch
	s.watchersInstalled = true
	merged = mergePanic(merged, callRecover(func() {
		a.installSystemWatchers(s, snap.oldPlat, epoch)
	}))
	if !a.canAcceptWindow() || a.plat != snap.oldPlat || !s.watchersInstalled {
		return merged
	}
	if merged != nil || a.isAttachAborted(s, snap.oldPlat) {
		s.watchersInstalled = false
		s.attachEpoch++
		merged = mergePanic(merged, detachSystemWatchersCollectPanic(snap.oldPlat))
	}
	return merged
}

func (a *App) installSystemWatchers(s *appSystemEnv, p platform.Platform, epoch uint64) {
	if src, ok := p.(platform.SystemPreferencesSource); ok {
		src.WatchSystemPreferences(a.wrapPlatformCallback(p, epoch, a.onPlatformPreferencesChanged))
		if !a.canAcceptWindow() {
			src.WatchSystemPreferences(nil)
			return
		}
	} else {
		p.WatchAppearance(a.wrapPlatformCallback(p, epoch, a.onPlatformPreferencesChanged))
		if !a.canAcceptWindow() {
			p.WatchAppearance(nil)
			return
		}
	}
	if a.isAttachAborted(s, p) {
		return
	}
	if lw, ok := p.(platform.LocaleWatcher); ok {
		lw.WatchLocale(a.wrapPlatformCallback(p, epoch, a.onPlatformLocaleChanged))
		if !a.canAcceptWindow() {
			lw.WatchLocale(nil)
		}
	}
}

func (a *App) syncAttachTextLayoutInvalidation(env *appSystemEnv, prevLayoutScale *float32, prevBold *bool) {
	if !a.canAcceptWindow() {
		return
	}
	if a.layoutTextScale() != *prevLayoutScale || env.sysPrefs.BoldText != *prevBold {
		a.invalidateWindowsTextLayoutForPreferencesDirty()
		*prevLayoutScale = a.layoutTextScale()
		*prevBold = env.sysPrefs.BoldText
	}
}

func (a *App) finishSystemOutboxOnUnwind(env *appSystemEnv, normalReturn *bool) {
	if *normalReturn || !a.canAcceptWindow() || !env.hasDirtyOutbox() {
		return
	}
	a.enqueueSystemOutboxPost(env, true)
}

func (a *App) runAttachPlatformLoop(
	env *appSystemEnv,
	p platform.Platform,
	committedSnap *attachPlatformSnapshot,
	prevLayoutScale *float32,
	prevBold *bool,
) (capExceeded bool) {
	defer func() {
		orig := recover()
		if (orig != nil || capExceeded) && a.plat == nil && a.canAcceptWindow() {
			env.pendingRebind = false
			env.pendingRebindPlat = nil
			rbPanic := a.restoreOldPlatformCollectPanic(env, *committedSnap)
			if merged := mergePanic(orig, rbPanic); merged != nil {
				panic(merged)
			}
			return
		}
		if orig != nil {
			panic(orig)
		}
	}()
	a.attachPlatformOnce(env, p, committedSnap, prevLayoutScale, prevBold)
	for rebinds := 0; env.pendingRebind && a.canAcceptWindow(); rebinds++ {
		if rebinds >= maxAttachPlatformRebinds {
			env.pendingRebind = false
			env.pendingRebindPlat = nil
			capExceeded = true
			return true
		}
		next := env.pendingRebindPlat
		env.pendingRebind = false
		env.pendingRebindPlat = nil
		a.attachPlatformOnce(env, next, committedSnap, prevLayoutScale, prevBold)
	}
	return false
}

func (a *App) attachPlatformTx(p platform.Platform) {
	if a.plat == nil && p == nil {
		return
	}
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	if env.attachingDepth > 0 {
		env.pendingRebind = true
		env.pendingRebindPlat = p
		return
	}
	committedSnap := attachPlatformSnapshot{
		oldPlat:          a.plat,
		oldHadSysWatcher: env.watchersInstalled,
		oldStartupScale:  env.startupTextScale,
	}
	prevLayoutScale := a.layoutTextScale()
	prevBold := env.sysPrefs.BoldText
	normalReturn := false
	defer func() {
		a.syncAttachTextLayoutInvalidation(env, &prevLayoutScale, &prevBold)
		a.finishSystemOutboxOnUnwind(env, &normalReturn)
	}()
	capExceeded := a.runAttachPlatformLoop(env, p, &committedSnap, &prevLayoutScale, &prevBold)
	if capExceeded {
		a.recordAppError(fmt.Errorf("core: platform rebind loop exceeded %d steps", maxAttachPlatformRebinds))
	}
	normalReturn = true
	a.syncAttachTextLayoutInvalidation(env, &prevLayoutScale, &prevBold)
	if a.canAcceptWindow() {
		a.wakeVisibleLiveWindows()
		a.flushOrScheduleSystemOutboxes()
	}
}

func (a *App) attachPlatformOnce(
	s *appSystemEnv,
	p platform.Platform,
	committedSnap *attachPlatformSnapshot,
	prevLayoutScale *float32,
	prevBold *bool,
) {
	s.attachingDepth++
	normalExit := false
	defer func() {
		s.attachingDepth--
		if !normalExit {
			s.pendingRebind = false
			s.pendingRebindPlat = nil
		}
	}()

	oldPlat := a.plat
	oldHadWatchers := s.watchersInstalled
	s.attachEpoch++
	s.watchersInstalled = false
	s.startupTextScale = defaultTextScale
	a.actBindGen.Add(1)
	a.clipboard.clearLast()
	a.clipboard.watcherAttached = false
	a.plat = nil
	a.detachOldPlatform(oldPlat, oldHadWatchers)
	if !a.canAcceptWindow() || s.pendingRebind {
		normalExit = true
		return
	}
	if p == nil {
		*committedSnap = attachPlatformSnapshot{
			oldPlat:          nil,
			oldHadSysWatcher: false,
			oldStartupScale:  defaultTextScale,
		}
		normalExit = true
		return
	}

	a.plat = p
	var installed attachServiceMask
	committed := false
	defer func() {
		if committed {
			return
		}
		orig := recover()
		rbPanic := a.detachUncommittedPlatformCollectPanic(s, p, installed)
		if merged := mergePanic(orig, rbPanic); merged != nil {
			normalExit = false
			panic(merged)
		}
	}()

	if !a.attachPlatformServices(s, p, &installed) {
		normalExit = true
		return
	}

	epoch := s.attachEpoch
	s.watchersInstalled = true
	installed |= attachSvcSysWatchers
	a.installSystemWatchers(s, p, epoch)
	if a.isAttachAborted(s, p) {
		normalExit = true
		return
	}

	nextBaseline := readStartupTextScaleFactor(p)
	if a.isAttachAborted(s, p) {
		normalExit = true
		return
	}
	nextPrefs := readPlatformPreferences(p)
	if a.isAttachAborted(s, p) {
		normalExit = true
		return
	}
	nextLocale := readPlatformLocale(p)
	if a.isAttachAborted(s, p) {
		normalExit = true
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
	s.prefsSeeded = true
	s.sysLocale = normalizeLocale(nextLocale)
	s.localeSeeded = true
	*committedSnap = attachPlatformSnapshot{
		oldPlat:          p,
		oldHadSysWatcher: s.watchersInstalled,
		oldStartupScale:  nextBaseline,
	}

	a.Batch(func() {
		a.syncPrefSourcesInBatch(s)
		if !s.customTheme {
			a.syncDefaultThemeInBatch(nextPrefs)
		}
		a.syncEffectiveLocaleAndFontsInBatch(s, prevEffLangs)
		a.syncAttachTextLayoutInvalidation(s, prevLayoutScale, prevBold)
		if wasPrefsSeeded && nextPrefs != prevPrefs {
			s.prefNotifyDirty = true
		}
		if wasLocaleSeeded && !localeEqual(s.sysLocale, prevLocale) {
			s.localeNotifyDirty = true
		}
	})
	normalExit = true
}

func (a *App) closeSystemEnvOnClose() {
	env := a.sysEnv.Load()
	plat := a.plat
	var merged any
	if env != nil {
		env.attachEpoch++
		hadWatchers := env.watchersInstalled
		env.watchersInstalled = false
		env.pendingRebind = false
		env.pendingRebindPlat = nil
		env.onSysPrefs = nil
		env.onLocale = nil
		env.clearDirtyOutboxes()
		env.outboxPostScheduled = false
		if hadWatchers && plat != nil {
			merged = detachSystemWatchersCollectPanic(plat)
		}
	} else if plat != nil {
		merged = detachSystemWatchersCollectPanic(plat)
	}
	if merged != nil {
		panic(merged)
	}
}

func (a *App) canDrainSystemOutboxNow() bool {
	return a != nil && a.canFlushNow() && a.flushingSelDepth == 0 && !a.isVerifyReadOnly()
}

func (a *App) enqueueSystemOutboxPost(s *appSystemEnv, unwinding bool) {
	if !s.outboxPostScheduled {
		s.outboxPostScheduled = true
		a.postQueue = append(a.postQueue, a.runScheduledSystemOutboxes)
	}
	if unwinding {
		a.schedulePostOnUnwind()
		a.wakeWindowsWithPendingSideEffectsSafe()
		return
	}
	a.schedulePostIfReady()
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
		a.enqueueSystemOutboxPost(env, false)
		return
	}
	a.drainSystemOutboxes()
}

func (a *App) drainPrefOutbox(env *appSystemEnv, steps *int, tripped *bool) {
	for a.canAcceptWindow() && !*tripped && env.prefNotifyDirty {
		if *steps >= maxSystemOutboxDrainSteps {
			*tripped = true
			env.prefNotifyDirty = false
			a.recordAppError(fmt.Errorf("core: system preferences notification loop exceeded %d steps", maxSystemOutboxDrainSteps))
			env.prefNotifyDirty = false
			return
		}
		env.prefNotifyDirty = false
		if cb := env.onSysPrefs; cb != nil {
			*steps++
			snap := env.sysPrefs
			cb(snap)
		}
	}
}

func (a *App) drainLocaleOutbox(env *appSystemEnv, steps *int, tripped *bool) {
	for a.canAcceptWindow() && !*tripped && env.localeNotifyDirty {
		if *steps >= maxSystemOutboxDrainSteps {
			*tripped = true
			env.localeNotifyDirty = false
			a.recordAppError(fmt.Errorf("core: system locale notification loop exceeded %d steps", maxSystemOutboxDrainSteps))
			env.localeNotifyDirty = false
			return
		}
		env.localeNotifyDirty = false
		if cb := env.onLocale; cb != nil {
			*steps++
			snap := env.sysLocale.clone()
			cb(snap)
		}
	}
}

func (a *App) drainSystemOutboxes() {
	if a == nil {
		return
	}
	env := a.sysEnv.Load()
	if !env.readyToDrainOutbox() {
		return
	}
	env.drainingOutbox = true
	normalReturn := false
	defer func() {
		env.drainingOutbox = false
		if a.canAcceptWindow() && env.hasDirtyOutbox() {
			a.enqueueSystemOutboxPost(env, !normalReturn)
		}
	}()
	prefSteps := 0
	localeSteps := 0
	prefTripped := false
	localeTripped := false
	for a.canAcceptWindow() && ((!prefTripped && env.prefNotifyDirty) || (!localeTripped && env.localeNotifyDirty)) {
		a.drainPrefOutbox(env, &prefSteps, &prefTripped)
		a.drainLocaleOutbox(env, &localeSteps, &localeTripped)
	}
	normalReturn = true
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
