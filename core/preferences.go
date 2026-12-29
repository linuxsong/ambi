package core

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultTextScale    float32 = 1.0
	minAllowedTextScale float32 = 0.5
	maxAllowedTextScale float32 = 4.0

	defaultDragThreshold float32 = 4.0
	minDragThreshold     float32 = 1.0
	maxDragThreshold     float32 = 64.0

	defaultCaretBlinkInterval = 530 * time.Millisecond
	minCaretBlinkInterval     = 100 * time.Millisecond
	maxCaretBlinkInterval     = 5 * time.Second
)

// Appearance identifies the host light or dark color scheme preference.
type Appearance uint8

const (
	// AppearanceLight indicates a light system appearance.
	AppearanceLight Appearance = iota
	// AppearanceDark indicates a dark system appearance.
	AppearanceDark
)

// SystemPreferences holds the normalized snapshot of host system preferences
// and accessibility settings read by the UI runtime.
type SystemPreferences struct {
	Appearance          Appearance
	AccentColor         Color // opaque literal sRGB when HasAccentColor; zero Color{} otherwise
	HasAccentColor      bool
	ReducedMotion       bool // raw OS preference (effective value via App/Cx.ReducedMotion)
	ReducedTransparency bool
	HighContrast        bool
	ForcedColors        bool
	BoldText            bool
	TextScale           float32       // raw OS font scale (> 0, clamped [0.5, 4.0]; 1.0 default)
	DoubleClickInterval time.Duration // [100ms, 2s]; default 500ms
	DragThreshold       float32       // [1, 64] logical px; default 4
	CaretBlinkInterval  time.Duration // 0 = steady; positive clamped [100ms, 5s]; default 530ms
	FullKeyboardAccess  bool          // raw OS setting (defaults to true when unknown / headless)
	ScreenReaderActive  bool
}

// SystemPreferenceSources exposes read-only reactive ReadSource handles for
// each observable system preference field.
type SystemPreferenceSources struct {
	Appearance          ReadSource[Appearance]
	AccentColor         ReadSource[Color] // zero Color{} when HasAccentColor is false
	ReducedMotion       ReadSource[bool]  // effective value (OS + override)
	ReducedTransparency ReadSource[bool]
	HighContrast        ReadSource[bool]
	ForcedColors        ReadSource[bool]
	BoldText            ReadSource[bool]
	TextScale           ReadSource[float32] // effective logical-coordinate scale E/B after SetTextScaleRange and startup baseline (D4675)
	FullKeyboardAccess  ReadSource[bool]    // effective value (OS + override)
	ScreenReaderActive  ReadSource[bool]
}

func defaultSystemPreferences() SystemPreferences {
	return SystemPreferences{
		Appearance:          AppearanceLight,
		TextScale:           defaultTextScale,
		DoubleClickInterval: platform.DefaultDoubleClickInterval,
		DragThreshold:       defaultDragThreshold,
		CaretBlinkInterval:  defaultCaretBlinkInterval,
		FullKeyboardAccess:  true,
	}
}

func clampDuration(val, minVal, maxVal time.Duration) time.Duration {
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func clampPreferenceFloat(val, minVal, maxVal float32) float32 {
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func normalizeSystemPreferences(p SystemPreferences) SystemPreferences {
	if p.Appearance != AppearanceDark {
		p.Appearance = AppearanceLight
	}
	if p.HasAccentColor {
		if p.AccentColor.IsSemantic() {
			p.HasAccentColor = false
			p.AccentColor = Color{}
		} else if resolved := p.AccentColor.Resolve(nil); !(resolved.A > 0) {
			p.HasAccentColor = false
			p.AccentColor = Color{}
		} else {
			p.AccentColor = ResolvedColor{R: resolved.R, G: resolved.G, B: resolved.B, A: 1}.Color()
		}
	} else {
		p.AccentColor = Color{}
	}
	if !isFinite(p.TextScale) || p.TextScale <= 0 {
		p.TextScale = defaultTextScale
	} else {
		p.TextScale = clampPreferenceFloat(p.TextScale, minAllowedTextScale, maxAllowedTextScale)
	}
	p.DoubleClickInterval = platform.ClampDoubleClickInterval(p.DoubleClickInterval)
	if !isFinite(p.DragThreshold) || p.DragThreshold <= 0 {
		p.DragThreshold = defaultDragThreshold
	} else {
		p.DragThreshold = clampPreferenceFloat(p.DragThreshold, minDragThreshold, maxDragThreshold)
	}
	if p.CaretBlinkInterval <= 0 {
		p.CaretBlinkInterval = 0
	} else {
		p.CaretBlinkInterval = clampDuration(p.CaretBlinkInterval, minCaretBlinkInterval, maxCaretBlinkInterval)
	}
	return p
}

func snapshotToPreferences(snap platform.SystemPreferencesSnapshot) SystemPreferences {
	appearance := AppearanceLight
	if snap.Dark {
		appearance = AppearanceDark
	}
	caret := snap.CaretBlinkInterval
	if caret < 0 {
		caret = defaultCaretBlinkInterval
	}
	fka := true
	if snap.HasFullKeyboard {
		fka = snap.FullKeyboardAccess
	}
	accent := ResolvedColor{
		R: snap.AccentRGBA[0],
		G: snap.AccentRGBA[1],
		B: snap.AccentRGBA[2],
		A: snap.AccentRGBA[3],
	}.Color()
	return normalizeSystemPreferences(SystemPreferences{
		Appearance:          appearance,
		AccentColor:         accent,
		HasAccentColor:      snap.HasAccent,
		ReducedMotion:       normalizeMotionMode(snap.MotionMode) != platform.MotionFull,
		ReducedTransparency: snap.ReducedTransparency,
		HighContrast:        snap.HighContrast,
		ForcedColors:        snap.ForcedColors,
		BoldText:            snap.BoldText,
		TextScale:           snap.TextScale,
		DoubleClickInterval: snap.DoubleClickInterval,
		DragThreshold:       snap.DragThreshold,
		CaretBlinkInterval:  caret,
		FullKeyboardAccess:  fka,
		ScreenReaderActive:  snap.ScreenReaderActive,
	})
}

func readStartupTextScaleFactor(plat platform.Platform) float32 {
	if baseSrc, ok := plat.(platform.TextScaleBaselineSource); ok {
		if scale := baseSrc.StartupTextScaleFactor(); isFinite(scale) && scale > 0 {
			return scale
		}
	}
	return defaultTextScale
}

func readPlatformPreferencesAndMotion(plat platform.Platform) (SystemPreferences, platform.MotionMode) {
	if plat == nil {
		return defaultSystemPreferences(), platform.MotionFull
	}
	if src, ok := plat.(platform.SystemPreferencesSource); ok {
		snap := src.SystemPreferences()
		return snapshotToPreferences(snap), normalizeMotionMode(snap.MotionMode)
	}
	prefs := defaultSystemPreferences()
	if plat.DarkAppearance() {
		prefs.Appearance = AppearanceDark
	}
	mode := normalizeMotionMode(plat.MotionMode(false))
	prefs.ReducedMotion = mode != platform.MotionFull
	prefs.DoubleClickInterval = plat.DoubleClickInterval()
	return normalizeSystemPreferences(prefs), mode
}

func readPlatformForcedMotionMode(plat platform.Platform) platform.MotionMode {
	if plat == nil {
		return 0
	}
	if mode := normalizeMotionMode(plat.MotionMode(true)); mode != platform.MotionFull {
		return mode
	}
	return platform.MotionWithoutMovement
}

func readPlatformPreferences(plat platform.Platform) SystemPreferences {
	prefs, _ := readPlatformPreferencesAndMotion(plat)
	return prefs
}

func effectiveAccentColor(prefs SystemPreferences) Color {
	if prefs.HasAccentColor {
		return prefs.AccentColor
	}
	return Color{}
}

func (a *App) storedSystemPreferences() SystemPreferences {
	if a == nil {
		return defaultSystemPreferences()
	}
	env := a.sysEnv.Load()
	if env == nil {
		return defaultSystemPreferences()
	}
	return env.sysPrefs
}

func (a *App) effectiveReducedMotion() bool {
	if a == nil {
		return false
	}
	env := a.sysEnv.Load()
	if env == nil {
		return false
	}
	switch env.motionPref {
	case overrideForceTrue:
		return true
	case overrideForceFalse:
		return false
	default:
		return env.sysPrefs.ReducedMotion
	}
}

func desiredMotionModeFromEnv(env *appSystemEnv) platform.MotionMode {
	if env == nil {
		return platform.MotionFull
	}
	switch env.motionPref {
	case overrideForceFalse:
		return platform.MotionFull
	case overrideForceTrue:
		if mode := normalizeMotionMode(env.sysForcedMotionMode); mode != platform.MotionFull {
			return mode
		}
		return platform.MotionWithoutMovement
	default:
		return normalizeMotionMode(env.sysMotionMode)
	}
}

func (a *App) effectiveFullKeyboardAccess() bool {
	if a == nil {
		return true
	}
	env := a.sysEnv.Load()
	if env == nil {
		return true
	}
	switch env.fkaPref {
	case overrideForceTrue:
		return true
	case overrideForceFalse:
		return false
	default:
		return env.sysPrefs.FullKeyboardAccess
	}
}

func (a *App) effectiveTextScale() float32 {
	if a == nil {
		return defaultTextScale
	}
	env := a.sysEnv.Load()
	if env == nil {
		return defaultTextScale
	}
	return clampPreferenceFloat(env.sysPrefs.TextScale, env.textScaleMin, env.textScaleMax)
}

func (a *App) startupTextScaleFactor() float32 {
	if a == nil {
		return defaultTextScale
	}
	env := a.sysEnv.Load()
	if env == nil || !isFinite(env.startupTextScale) || env.startupTextScale <= 0 {
		return defaultTextScale
	}
	return env.startupTextScale
}

func (a *App) layoutTextScale() float32 {
	eff := a.effectiveTextScale()
	base := a.startupTextScaleFactor()
	if base == defaultTextScale {
		return eff
	}
	if scaled := eff / base; isFinite(scaled) && scaled > 0 {
		return scaled
	}
	return defaultTextScale
}

func (a *App) effectiveBoldText() bool {
	return a.storedSystemPreferences().BoldText
}

func (a *App) dragThreshold() float32 {
	prefs := a.storedSystemPreferences()
	if !isFinite(prefs.DragThreshold) || prefs.DragThreshold <= 0 {
		return defaultDragThreshold
	}
	return clampPreferenceFloat(prefs.DragThreshold, minDragThreshold, maxDragThreshold)
}

func (a *App) doubleClickInterval() time.Duration {
	return platform.ClampDoubleClickInterval(a.storedSystemPreferences().DoubleClickInterval)
}

type windowDragThresholdSource interface {
	DragThreshold() float32
}

func (w *Window) dragThresholdSq() float64 {
	if w == nil {
		dist := float64(defaultDragThreshold)
		return dist * dist
	}
	if src, ok := w.plat.(windowDragThresholdSource); ok {
		if val := src.DragThreshold(); isFinite(val) && val > 0 {
			dist := float64(clampPreferenceFloat(val, minDragThreshold, maxDragThreshold))
			return dist * dist
		}
	}
	threshold := defaultDragThreshold
	if w.app != nil {
		threshold = w.app.dragThreshold()
	}
	dist := float64(threshold)
	return dist * dist
}

func (w *Window) doubleClickInterval() time.Duration {
	if w == nil {
		return platform.DefaultDoubleClickInterval
	}
	return w.app.doubleClickInterval()
}

func (a *App) syncPrefSourcesInBatch(s *appSystemEnv) {
	prefs := s.sysPrefs
	s.prefSources.appearance.Set(prefs.Appearance)
	s.prefSources.accentColor.Set(effectiveAccentColor(prefs))
	s.prefSources.reducedMotion.Set(a.effectiveReducedMotion())
	s.prefSources.reducedTransparency.Set(prefs.ReducedTransparency)
	s.prefSources.highContrast.Set(prefs.HighContrast)
	s.prefSources.forcedColors.Set(prefs.ForcedColors)
	s.prefSources.boldText.Set(prefs.BoldText)
	s.prefSources.textScale.Set(a.layoutTextScale())
	s.prefSources.fullKeyboardAccess.Set(a.effectiveFullKeyboardAccess())
	s.prefSources.screenReaderActive.Set(prefs.ScreenReaderActive)
}

func (a *App) syncDefaultThemeInBatch(prefs SystemPreferences) {
	nextTheme := normalizeTheme(ThemeForPreferences(prefs))
	if a.theme != nil && *a.theme == *nextTheme {
		return
	}
	a.theme = nextTheme
	for _, win := range slices.Clone(a.windows) {
		win.onAppThemeChanged()
	}
}

func (a *App) onPlatformPreferencesChanged(p platform.Platform, epoch uint64) {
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

func (a *App) applySystemPreferences(next SystemPreferences, notify bool) {
	a.applySystemPreferencesWithMotion(next, motionModeForReducedBool(next.ReducedMotion), 0, false, notify)
}

func (a *App) applySystemPreferencesWithMotion(
	next SystemPreferences,
	nextMotionMode platform.MotionMode,
	nextForcedMode platform.MotionMode,
	updateForcedMode bool,
	notify bool,
) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.applySystemPreferences")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	next = normalizeSystemPreferences(next)
	nextMotionMode = normalizeMotionMode(nextMotionMode)
	prevPrefs := env.sysPrefs
	prevLayoutScale := a.layoutTextScale()
	prevBold := env.sysPrefs.BoldText

	env.sysPrefs = next
	env.sysMotionMode = nextMotionMode
	if updateForcedMode {
		env.sysForcedMotionMode = normalizeMotionMode(nextForcedMode)
	}
	env.prefsSeeded = true

	normalReturn := false
	defer func() {
		if normalReturn {
			return
		}
		orig := recover()
		cleanupPanic := a.finishSystemOutboxOnUnwindCollectPanic(env)
		if finalPanic := mergePanic(orig, cleanupPanic); finalPanic != nil {
			panic(finalPanic)
		}
	}()
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
		a.applyMotionMode(desiredMotionModeFromEnv(env), false)
		if !env.customTheme {
			a.syncDefaultThemeInBatch(next)
		}
		if a.layoutTextScale() != prevLayoutScale || env.sysPrefs.BoldText != prevBold {
			a.invalidateWindowsTextLayoutForPreferencesDirty()
		}
		if notify && next != prevPrefs {
			env.prefNotifyDirty = true
		}
	})
	if a.canAcceptWindow() {
		a.wakeVisibleLiveWindows()
	}
	normalReturn = true
	if a.canAcceptWindow() {
		a.flushOrScheduleSystemOutboxes()
	}
}

// SystemPreferences returns the latest normalized host system preferences.
// UI-thread-only; returns default preferences when a is nil.
func (a *App) SystemPreferences() SystemPreferences {
	if a != nil {
		a.checkUIThread("App.SystemPreferences")
		checkNotDisposing(a, "App.SystemPreferences")
	}
	return a.storedSystemPreferences()
}

// OnSystemPreferencesChange sets a UI-thread callback invoked when any field
// of App.SystemPreferences changes. Passing nil removes the callback.
func (a *App) OnSystemPreferencesChange(fn func(SystemPreferences)) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.OnSystemPreferencesChange")
	if !a.canAcceptWindow() {
		return
	}
	if fn == nil && a.sysEnv.Load() == nil {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	env.onSysPrefs = fn
}

func (a *App) preferenceSourcesForRead() SystemPreferenceSources {
	if a == nil {
		return constSystemPreferenceSources(nil)
	}
	env := a.sysEnv.Load()
	if env == nil {
		if a.isVerifyReadOnly() || !a.canAcceptWindow() {
			return constSystemPreferenceSources(a)
		}
		env = a.ensureSysEnv()
		if env == nil {
			return constSystemPreferenceSources(a)
		}
	}
	return env.prefSources.readSources()
}

// PreferenceSources returns read-only reactive sources for observable system preferences.
// UI-thread-only.
func (a *App) PreferenceSources() SystemPreferenceSources {
	if a != nil {
		a.checkUIThread("App.PreferenceSources")
		checkNotDisposing(a, "App.PreferenceSources")
	}
	return a.preferenceSourcesForRead()
}

// ReducedMotion returns the effective reduced-motion preference combining the
// host setting and any active SetReducedMotionOverride. UI-thread-only.
func (a *App) ReducedMotion() bool {
	if a != nil {
		a.checkUIThread("App.ReducedMotion")
		checkNotDisposing(a, "App.ReducedMotion")
	}
	return a.effectiveReducedMotion()
}

// SetReducedMotionOverride forces reduced or full motion for this application
// until ClearReducedMotionOverride is called.
func (a *App) SetReducedMotionOverride(reduced bool) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetReducedMotionOverride")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	nextMode := overrideForceFalse
	if reduced {
		nextMode = overrideForceTrue
	}
	if env.motionPref == nextMode {
		return
	}
	prevEff := a.effectiveReducedMotion()
	prevMotion := a.motion.mode
	env.motionPref = nextMode
	nextMotion := desiredMotionModeFromEnv(env)
	if a.effectiveReducedMotion() == prevEff && nextMotion == prevMotion {
		return
	}
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
		a.applyMotionMode(nextMotion, false)
	})
	a.wakeVisibleLiveWindows()
}

// ClearReducedMotionOverride removes any application reduced-motion override
// and resumes following the host system preference.
func (a *App) ClearReducedMotionOverride() {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.ClearReducedMotionOverride")
	if !a.canAcceptWindow() {
		return
	}
	env := a.sysEnv.Load()
	if env == nil || env.motionPref == overrideFollowSystem {
		return
	}
	prevEff := a.effectiveReducedMotion()
	prevMotion := a.motion.mode
	env.motionPref = overrideFollowSystem
	nextMotion := desiredMotionModeFromEnv(env)
	if a.effectiveReducedMotion() == prevEff && nextMotion == prevMotion {
		return
	}
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
		a.applyMotionMode(nextMotion, false)
	})
	a.wakeVisibleLiveWindows()
}

// SetFullKeyboardAccessOverride forces whether Tab reaches non-input controls
// until ClearFullKeyboardAccessOverride is called.
func (a *App) SetFullKeyboardAccessOverride(enabled bool) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetFullKeyboardAccessOverride")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	nextMode := overrideForceFalse
	if enabled {
		nextMode = overrideForceTrue
	}
	if env.fkaPref == nextMode {
		return
	}
	prevEff := a.effectiveFullKeyboardAccess()
	env.fkaPref = nextMode
	if a.effectiveFullKeyboardAccess() == prevEff {
		return
	}
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
	})
	a.wakeVisibleLiveWindows()
}

// ClearFullKeyboardAccessOverride removes any application FullKeyboardAccess
// override and resumes following the host system preference.
func (a *App) ClearFullKeyboardAccessOverride() {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.ClearFullKeyboardAccessOverride")
	if !a.canAcceptWindow() {
		return
	}
	env := a.sysEnv.Load()
	if env == nil || env.fkaPref == overrideFollowSystem {
		return
	}
	prevEff := a.effectiveFullKeyboardAccess()
	env.fkaPref = overrideFollowSystem
	if a.effectiveFullKeyboardAccess() == prevEff {
		return
	}
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
	})
	a.wakeVisibleLiveWindows()
}

func normalizeTextScaleRange(minScale, maxScale float32) (lo, hi float32, ok bool) {
	if !isFinite(minScale) || !isFinite(maxScale) {
		return 0, 0, false
	}
	if minScale <= 0 && maxScale <= 0 {
		return minAllowedTextScale, maxAllowedTextScale, true
	}
	if minScale == 0 && maxScale > 0 {
		return minAllowedTextScale, clampPreferenceFloat(maxScale, minAllowedTextScale, maxAllowedTextScale), true
	}
	if minScale > 0 && maxScale == 0 {
		return clampPreferenceFloat(minScale, minAllowedTextScale, maxAllowedTextScale), maxAllowedTextScale, true
	}
	if minScale < 0 || maxScale < 0 || minScale > maxScale {
		return 0, 0, false
	}
	return clampPreferenceFloat(minScale, minAllowedTextScale, maxAllowedTextScale),
		clampPreferenceFloat(maxScale, minAllowedTextScale, maxAllowedTextScale),
		true
}

// SetTextScaleRange clamps the effective system text scale E applied to layout
// and exposed by Cx.TextScale / PreferenceSources().TextScale. Clamping is
// applied to E before dividing by platform StartupTextScaleFactor B, with no
// second clamp on the resulting E/B ratio (D4675).
// Passing minScale <= 0 && maxScale <= 0 restores [0.5, 4.0]; passing 0 on one
// side keeps the default bound on that side. Negative one-sided bounds,
// inverted bounds (minScale > maxScale), or non-finite values are no-ops.
func (a *App) SetTextScaleRange(minScale, maxScale float32) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetTextScaleRange")
	if !a.canAcceptWindow() {
		return
	}
	lo, hi, ok := normalizeTextScaleRange(minScale, maxScale)
	if !ok {
		return
	}
	if a.sysEnv.Load() == nil && lo == minAllowedTextScale && hi == maxAllowedTextScale {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	if env.textScaleMin == lo && env.textScaleMax == hi {
		return
	}
	prevEff := a.effectiveTextScale()
	prevLayout := a.layoutTextScale()
	env.textScaleMin = lo
	env.textScaleMax = hi
	if a.effectiveTextScale() == prevEff && a.layoutTextScale() == prevLayout {
		return
	}
	a.Batch(func() {
		a.syncPrefSourcesInBatch(env)
		if a.layoutTextScale() != prevLayout {
			a.invalidateWindowsTextLayoutForPreferencesDirty()
		}
	})
	a.wakeVisibleLiveWindows()
}

func (cx *Cx) envApp() *App {
	if cx == nil {
		return nil
	}
	if cx.app != nil {
		return cx.app
	}
	if cx.win != nil {
		return cx.win.app
	}
	return nil
}

func (cx *Cx) prepareEnvRead(op string) (app *App, offline bool) {
	if cx.guardExpired(op) {
		return nil, false
	}
	app = cx.envApp()
	if app == nil {
		return nil, false
	}
	app.checkUIThread(op)
	checkReadAllowed(cx, op)
	checkNotDisposing(app, op)
	return app, cx.offline != nil
}

// Appearance returns the host light/dark preference and subscribes cx when live.
func (cx *Cx) Appearance() Appearance {
	app, offline := cx.prepareEnvRead("Cx.Appearance")
	if app == nil {
		return AppearanceLight
	}
	if offline {
		return app.storedSystemPreferences().Appearance
	}
	return app.preferenceSourcesForRead().Appearance.Get(cx)
}

// AccentColor returns the normalized host accent color and whether one is set,
// subscribing cx when live.
func (cx *Cx) AccentColor() (Color, bool) {
	app, offline := cx.prepareEnvRead("Cx.AccentColor")
	if app == nil {
		return Color{}, false
	}
	if offline {
		prefs := app.storedSystemPreferences()
		return effectiveAccentColor(prefs), prefs.HasAccentColor
	}
	col := app.preferenceSourcesForRead().AccentColor.Get(cx)
	return col, col.a > 0
}

// ReducedMotion returns the effective reduced-motion preference and subscribes cx when live.
func (cx *Cx) ReducedMotion() bool {
	app, offline := cx.prepareEnvRead("Cx.ReducedMotion")
	if app == nil {
		return false
	}
	if offline {
		return app.effectiveReducedMotion()
	}
	return app.preferenceSourcesForRead().ReducedMotion.Get(cx)
}

// ReducedTransparency returns the host reduced-transparency preference and subscribes cx when live.
func (cx *Cx) ReducedTransparency() bool {
	app, offline := cx.prepareEnvRead("Cx.ReducedTransparency")
	if app == nil {
		return false
	}
	if offline {
		return app.storedSystemPreferences().ReducedTransparency
	}
	return app.preferenceSourcesForRead().ReducedTransparency.Get(cx)
}

// HighContrast returns the host high-contrast preference and subscribes cx when live.
func (cx *Cx) HighContrast() bool {
	app, offline := cx.prepareEnvRead("Cx.HighContrast")
	if app == nil {
		return false
	}
	if offline {
		return app.storedSystemPreferences().HighContrast
	}
	return app.preferenceSourcesForRead().HighContrast.Get(cx)
}

// ForcedColors returns whether the host forces a restricted color palette and subscribes cx when live.
func (cx *Cx) ForcedColors() bool {
	app, offline := cx.prepareEnvRead("Cx.ForcedColors")
	if app == nil {
		return false
	}
	if offline {
		return app.storedSystemPreferences().ForcedColors
	}
	return app.preferenceSourcesForRead().ForcedColors.Get(cx)
}

// BoldText returns the host bold-text accessibility setting and subscribes cx when live.
func (cx *Cx) BoldText() bool {
	app, offline := cx.prepareEnvRead("Cx.BoldText")
	if app == nil {
		return false
	}
	if offline {
		return app.effectiveBoldText()
	}
	return app.preferenceSourcesForRead().BoldText.Get(cx)
}

// TextScale returns the effective user text scaling factor relative to the
// window's logical coordinate system (E/B after App.SetTextScaleRange and
// platform startup baseline compensation, D4675) and subscribes cx when live.
// Use App.SystemPreferences().TextScale to inspect the raw OS reading.
func (cx *Cx) TextScale() float32 {
	app, offline := cx.prepareEnvRead("Cx.TextScale")
	if app == nil {
		return defaultTextScale
	}
	if offline {
		return app.layoutTextScale()
	}
	return app.preferenceSourcesForRead().TextScale.Get(cx)
}

// FullKeyboardAccess returns the effective FullKeyboardAccess setting and subscribes cx when live.
func (cx *Cx) FullKeyboardAccess() bool {
	app, offline := cx.prepareEnvRead("Cx.FullKeyboardAccess")
	if app == nil {
		return true
	}
	if offline {
		return app.effectiveFullKeyboardAccess()
	}
	return app.preferenceSourcesForRead().FullKeyboardAccess.Get(cx)
}

// ScreenReaderActive returns whether a host screen reader or assistive client
// is active and subscribes cx when live.
func (cx *Cx) ScreenReaderActive() bool {
	app, offline := cx.prepareEnvRead("Cx.ScreenReaderActive")
	if app == nil {
		return false
	}
	if offline {
		return app.storedSystemPreferences().ScreenReaderActive
	}
	return app.preferenceSourcesForRead().ScreenReaderActive.Get(cx)
}
