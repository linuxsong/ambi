package core

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

const maxEffectFlushDepth = 32

// ReadContext tracks pure reactive dependencies without tree environment or frame time.
type ReadContext interface {
	recordRead(dep depNode)
}

// EnvironmentContext adds tree-scoped environment lookup to ReadContext.
// *computedContext intentionally does not implement EnvironmentContext.
type EnvironmentContext interface {
	ReadContext
	readEnvironment(keyID uint32) (any, bool)
}

// FrameClock adds frame-time and animation continuation tracking to ReadContext.
// *computedContext intentionally does not implement FrameClock.
type FrameClock interface {
	ReadContext
	hasAnimationClock() bool
	frameTime() time.Time
	stillMoving()
	wakeAt(time.Time)
	motionMode() platform.MotionMode
	motionEpoch() motionEpochState
}

// AnimationTime returns the current frame timestamp from fc and marks the
// active consumer as animating so the pipeline continues scheduling frames.
// Returns the zero time without marking animation active when fc is nil or
// belongs to a headless window without a manual clock.
func AnimationTime(fc FrameClock) time.Time {
	if fc == nil {
		return time.Time{}
	}
	checkReadAllowed(fc, "AnimationTime")
	if !fc.hasAnimationClock() {
		return time.Time{}
	}
	fc.stillMoving()
	return fc.frameTime()
}

// Source represents a reactive value source consumed by paint bindings and controls.
type Source[T any] interface {
	readSource(fc FrameClock) T
	// isNilSource is a source-level zero-reflection typed-nil guard (D3606).
	isNilSource() bool
}

// ReadSource represents a pure reactive value source supporting tracked Get and UI-thread Peek.
type ReadSource[T any] interface {
	Source[T]
	Get(rc ReadContext) T
	Peek() T
}

type depNode interface {
	depOwner() *App
	depValidateOwner(app *App, op string, seen map[depNode]struct{})
	depCollectApp(found **App, op string, seen *map[depNode]struct{})
	depBind(app *App, op string)
	depAssignOwner(app *App, seen map[depNode]struct{})
	depVersion() uint64
	depIsStale() bool
	depHasDrift(seen *map[depNode]struct{}, walkActive bool) bool
	depPull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext)
	depPeekVersionReadOnly(vrc *verifyReadContext) uint64
	depSubscribe(sub subscriber)
	depUnsubscribe(sub subscriber)
}

type subscriber interface {
	onInvalidate(pass *notifyPass, dirty bool)
}

type pendingReaction interface {
	subscriber
	reactionApp() *App
	reactionDisposed() bool
	reactionQueued() bool
	setReactionQueued(bool)
	markDirtyOrCheck(dirty bool)
	markCheckIfClean()
	runIfDirty(cx *Cx)
}

type framePhase uint8

const (
	phaseIdle framePhase = iota
	phaseBuild
	phaseComputed
	phaseStyle
	phasePaint
	phaseMeasure
	phaseVerifyReadOnly
	phaseDraining
	phaseDisposing
	phaseMutatingInPlace
)

func (p framePhase) String() string {
	switch p {
	case phaseIdle:
		return "idle"
	case phaseBuild:
		return "Build"
	case phaseComputed:
		return "Computed"
	case phaseStyle:
		return "Style"
	case phasePaint:
		return "Paint"
	case phaseMeasure:
		return "Measure"
	case phaseVerifyReadOnly:
		return "VerifyReadOnly"
	case phaseDraining:
		return "drainPost"
	case phaseDisposing:
		return "Disposing"
	case phaseMutatingInPlace:
		return "MutateInPlace"
	default:
		return "unknown"
	}
}

type lifecyclePhaseError struct {
	op    string
	phase string
}

func (e lifecyclePhaseError) Error() string {
	return "core: " + e.op + " is forbidden during " + e.phase
}

func (e lifecyclePhaseError) isLifecyclePhaseError() bool { return true }

func isExclusivePhase(p framePhase) bool {
	return p == phaseDisposing || p == phaseMutatingInPlace
}

func checkNotDisposing(app *App, op string) {
	if app == nil {
		return
	}
	if eff := app.effectivePhase(); isExclusivePhase(eff) {
		app.checkUIThread(op)
		panic(lifecyclePhaseError{op: op, phase: eff.String()})
	}
}

func checkReadAllowed(rc ReadContext, op string) {
	app, _, _, isNil, expired := inspectReadContext(rc)
	if expired || isTransientReadContext(rc) {
		checkTransientCtxAppSafe(app, op)
		return
	}
	if !isNil && app != nil {
		checkNotDisposing(app, op)
	}
}

func isTransientReadContext(rc ReadContext) bool {
	switch ctx := rc.(type) {
	case *VirtualScrollContext:
		return ctx != nil
	case *Cx:
		return ctx != nil && ctx.liveness != nil
	default:
		return false
	}
}

func isProducingFrame(app *App, p *framePipeline) bool {
	return (app != nil && app.hasAnyWindowProducingFrame()) || (p != nil && p.producingFrame)
}

func checkWindowRunAllowed(app *App, p *framePipeline, op string) {
	if app != nil {
		checkWriteAllowed(app, op)
	}
	if isProducingFrame(app, p) {
		panic(lifecyclePhaseError{op: op, phase: "producingFrame"})
	}
}

// frameStartBlockedPhaseCore reports the blocking phase name when starting a
// frame is forbidden by lifecycle/reentry invariants. Shared SSOT between
// checkFrameStartAllowedCore and realWindowHost.canStartFrameNow.
func frameStartBlockedPhaseCore(app *App, p *framePipeline) (string, bool) {
	if app != nil {
		if eff := app.effectivePhase(); eff == phaseDisposing || eff == phaseMutatingInPlace {
			return eff.String(), true
		}
		if app.isVerifyReadOnly() {
			return phaseVerifyReadOnly.String(), true
		}
		switch eff := app.effectivePhase(); eff {
		case phaseBuild, phaseComputed, phaseStyle, phasePaint, phaseMeasure, phaseVerifyReadOnly, phaseDisposing, phaseMutatingInPlace:
			return eff.String(), true
		default:
		}
	}
	if isProducingFrame(app, p) {
		return "producingFrame", true
	}
	if app != nil {
		if eff := app.effectivePhase(); eff != phaseIdle {
			return eff.String(), true
		}
	}
	if (app != nil && app.hasAnyWindowDrainingTimers()) || (p != nil && p.win != nil && p.win.timers.draining) {
		return phaseDraining.String(), true
	}
	if (app != nil && app.hasAnyWindowInRun()) || (p != nil && p.win != nil && p.win.async.runDepth > 0) {
		return "Window.Run", true
	}
	return "", false
}

func frameStartBlockedPhase(app *App, p *framePipeline) (string, bool) {
	if phase, blocked := frameStartBlockedPhaseCore(app, p); blocked {
		return phase, true
	}
	if app != nil && app.frameTurnDepth > 0 {
		return "frameTurn", true
	}
	return "", false
}

func checkFrameStartAllowedCore(app *App, p *framePipeline, op string) {
	if app != nil {
		app.checkUIThread(op)
	}
	if phase, blocked := frameStartBlockedPhaseCore(app, p); blocked {
		panic(lifecyclePhaseError{op: op, phase: phase})
	}
}

func checkFrameStartAllowed(app *App, p *framePipeline, op string) {
	if app != nil {
		app.checkUIThread(op)
	}
	if phase, blocked := frameStartBlockedPhase(app, p); blocked {
		panic(lifecyclePhaseError{op: op, phase: phase})
	}
}

func checkWindowStateWriteAllowed(app *App, p *framePipeline, op string) {
	if app != nil {
		checkWriteAllowed(app, op)
	}
	if p != nil && p.producingFrame {
		panic(lifecyclePhaseError{op: op, phase: "producingFrame"})
	}
}

func checkWriteAllowed(app *App, op string) {
	if app == nil {
		return
	}
	app.checkUIThread(op)
	if eff := app.effectivePhase(); eff == phaseDisposing || eff == phaseMutatingInPlace {
		panic(lifecyclePhaseError{op: op, phase: eff.String()})
	}
	if app.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
	switch eff := app.effectivePhase(); eff {
	case phaseBuild, phaseComputed, phaseStyle, phasePaint, phaseMeasure, phaseVerifyReadOnly, phaseDisposing, phaseMutatingInPlace:
		panic(lifecyclePhaseError{op: op, phase: eff.String()})
	default:
	}
}

func checkPeekAllowed(app *App, op string) {
	if app == nil {
		return
	}
	app.checkUIThread(op)
	switch eff := app.effectivePhase(); eff {
	case phaseBuild, phaseComputed, phaseDisposing, phaseMutatingInPlace:
		panic(lifecyclePhaseError{op: op, phase: eff.String()})
	default:
	}
}

func requireVerifyReadApp(vrc *verifyReadContext) *App {
	if vrc == nil || vrc.app == nil {
		panic("core: verifyReadContext requires a non-nil App")
	}
	return vrc.app
}

func bindOwnerApp(cur **App, target *App, op string) {
	if target == nil {
		return
	}
	if *cur == nil {
		target.checkUIThread(op)
		*cur = target
		return
	}
	if *cur != target {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	target.checkUIThread(op)
}

func checkOwnerMatch(cur, target *App, op string) {
	if cur == nil {
		return
	}
	cur.checkUIThread(op)
	if target != nil && cur != target {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
}

func phaseAllowsImmediateFlush(p framePhase) bool {
	return p == phaseIdle || p == phaseDraining
}

type appLifeState uint8

const (
	appClosed appLifeState = iota
	appAlive
	appClosing
)

type extPostState struct {
	queue      []extPostItem
	drainBatch []extPostItem
	drainHead  int
	draining   bool
}

type appCloseBarrier struct {
	finalizingWinDepth int
	pendingCloseApp    bool
	pendingPanic       any
}

// App holds isolated per-application reactive scheduling and lifecycle phase state.
type App struct {
	thread                 threadGuard //nolint:unused // read under ambi_dev or race build tags.
	phase                  framePhase
	computedDepth          int
	verifyCtx              *verifyReadContext
	notifySeq              uint64
	batchDepth             int
	flushingSelDepth       int
	postScheduled          bool
	draining               bool
	pendingOverflowWake    bool
	panicUnwindDepth       int
	inPostHook             bool
	postHook               func()
	postQueue              []func()
	pendingEffects         []pendingReaction
	pendingSel             []*selectorCore
	activeReactiveTx       *frameReactiveTx
	errLedger              errorLedger
	onError                func(error)
	pendingOnErrors        []error
	pendingOnErrorDropped  int
	inOnError              bool
	stderrOut              io.Writer
	bindings               []KeyBinding
	actions                *actionRegistry
	actionHandlers         map[string]ActionHandler
	theme                  *Theme
	layoutDir              LayoutDirection
	scrollbarAutoHide      bool
	controlSize            ControlSize
	controlSizeDep         sourceCore
	componentStyles        *ComponentStyles
	componentStylesDep     sourceCore
	windows                []*Window
	offscreenRasterFactory corebridge.OffscreenRasterizerFactory
	windowRunDepth         int
	inputDispatchDepth     int
	frameTurnDepth         int
	closeBarrier           appCloseBarrier
	pendingImageUpdates    []pendingImageUpdate
	postMu                 sync.Mutex
	lifeState              appLifeState
	closedCh               chan struct{}
	stoppingCh             chan struct{}
	extWakeCh              chan struct{}
	drainableWinCount      int
	extPosts               extPostState
	agentCfg               appAgentConfig
	agentHooks             []agentHookEntry
	agentHookCount         atomic.Int32
	frameCommitSeq         atomic.Uint64
	plat                   platform.Platform
	motion                 appMotionState
	clipboard              appClipboardState
	filePanels             []*activeFilePanel
	fileDialogStub         *headlessFileDialogStub
	extDragOuts            []*externalDragOutSession
	extDragOutStarting     bool
	host                   atomic.Pointer[realAppHost]
	fonts                  appFontState
	sysOps                 atomic.Pointer[appSystemOps]
	sysEnv                 atomic.Pointer[appSystemEnv]
	actBindGen             atomic.Uint64
	uiGID                  atomic.Uint64
	exclusivePhase         atomic.Uint32
	quitOnLast             bool
	closingFinalized       bool
}

type appFontState struct {
	sys    *text.FontSystem
	langs  []string
	system bool
}

type fontLocaleRequest struct {
	langs  []string
	strict bool
}

var (
	errMixedFontMode      = errors.New("core: cannot attach an embedded-font headless window to a system-font real-window App")
	errFontLocaleConflict = errors.New("core: headless WithLocale conflicts with App's existing shared FontSystem languages")
)

func (a *App) ensureFonts(system bool, langs []string) (*text.FontSystem, error) {
	return a.ensureFontsWithLocale(system, fontLocaleRequest{langs: langs})
}

func (a *App) ensureFontsWithLocale(system bool, req fontLocaleRequest) (*text.FontSystem, error) {
	var reqLangs []string
	if req.strict || len(req.langs) > 0 {
		reqLangs = text.CanonicalLanguages(req.langs)
	} else if a != nil {
		reqLangs = text.CanonicalLanguages(a.effectiveLocale().Languages)
	}
	if a == nil {
		return text.NewFontSystem(text.Options{
			System:    system,
			Languages: reqLangs,
		})
	}
	if !system && a.host.Load() != nil {
		return nil, errMixedFontMode
	}
	if a.fonts.sys != nil {
		if a.fonts.system != system {
			return nil, errMixedFontMode
		}
		if req.strict && !slices.Equal(a.fonts.langs, reqLangs) {
			return nil, fmt.Errorf("%w: existing=%v requested=%v", errFontLocaleConflict, a.fonts.langs, reqLangs)
		}
		return a.fonts.sys, nil
	}
	fs, err := text.NewFontSystem(text.Options{
		System:    system,
		Languages: reqLangs,
	})
	if err != nil {
		return nil, err
	}
	a.fonts = appFontState{
		sys:    fs,
		langs:  reqLangs,
		system: system,
	}
	return fs, nil
}

func (a *App) closeFontsCollectPanic() any {
	if a == nil || a.fonts.sys == nil {
		return nil
	}
	fs := a.fonts.sys
	a.fonts = appFontState{}
	return callRecover(fs.Close)
}

func (a *App) effectivePhase() framePhase {
	if a == nil {
		return phaseIdle
	}
	if isExclusivePhase(a.phase) {
		return a.phase
	}
	if a.computedDepth > 0 {
		return phaseComputed
	}
	return a.phase
}

func (a *App) checkNotDisposingFromAnyGoroutine(op string) {
	if a == nil {
		return
	}
	raw := a.exclusivePhase.Load()
	if raw == 0 {
		return
	}
	if a.isSameGoroutineAsCreator() {
		panic(lifecyclePhaseError{op: op, phase: framePhase(raw).String()})
	}
}

func (a *App) canFlushNow() bool {
	return a != nil && a.batchDepth == 0 && phaseAllowsImmediateFlush(a.effectivePhase())
}

func (a *App) canSchedulePostNow() bool {
	return a != nil && !a.postScheduled && !a.draining && a.flushingSelDepth == 0 && a.canFlushNow()
}

func (a *App) schedulePostIfReady() {
	if a.canSchedulePostNow() && a.hasPendingMicrotasks() {
		a.schedulePost(false)
	}
}

func (a *App) schedulePostOnUnwind() {
	if !a.canSchedulePostNow() || !a.hasUnwindPostWork() {
		return
	}
	a.schedulePost(true)
}

func hasPendingSelectors(app *App, sink *notifyPass) bool {
	if app != nil && (len(app.pendingSel) > 0 || app.flushingSelDepth > 0) {
		return true
	}
	return sink != nil && (sink.selCount > 0 || len(sink.selectors) > 0)
}

func (a *App) hasPendingMicrotasks() bool {
	return a != nil && (len(a.pendingSel) > 0 || len(a.pendingEffects) > 0 || len(a.postQueue) > 0)
}

func (a *App) hasPendingPostWork() bool {
	return a.hasPendingMicrotasks() || a.hasPendingOnErrors()
}

func (a *App) hasUnwindPostWork() bool {
	return a.hasPendingMicrotasks() || (a.isErrorDispatchContextIdle() && !a.inOnError && a.hasPendingOnErrors())
}

func (a *App) finishPostWork(completed bool) {
	a.finishPostWorkWithNotify(completed, true)
}

func (a *App) finishPostWorkWithNotify(completed, notifyWaiters bool) {
	if a == nil {
		return
	}
	if !completed {
		a.schedulePostOnUnwind()
		wakeOnUnwindSafe(nil, a, false)
		return
	}
	a.flushPendingOnErrors()
	a.schedulePostIfReady()
	a.flushOverflowStateWakes()
	if notifyWaiters {
		a.flushDirtyCursors()
		return
	}
	a.flushDirtyCursorsOnly()
}

func (a *App) exitDeferralScope(completed bool) {
	if a == nil || a.flushingSelDepth > 0 || !a.canFlushNow() {
		return
	}
	if !a.hasPendingPostWork() {
		if completed {
			a.flushOverflowStateWakes()
			a.flushDirtyCursors()
		} else {
			wakeOnUnwindSafe(nil, a, false)
		}
		return
	}
	if completed {
		a.flushAfterBatch()
		return
	}
	a.schedulePostOnUnwind()
	wakeOnUnwindSafe(nil, a, false)
}

func (a *App) hasPendingExternalPostOrDraining() bool {
	if a == nil {
		return false
	}
	a.postMu.Lock()
	defer a.postMu.Unlock()
	return len(a.extPosts.queue) > 0 || a.extPosts.draining
}

func (a *App) isBusyOrPending() bool {
	return a != nil && (a.phase != phaseIdle ||
		a.verifyCtx != nil ||
		a.computedDepth > 0 ||
		a.batchDepth > 0 ||
		a.flushingSelDepth > 0 ||
		a.draining ||
		len(a.pendingImageUpdates) > 0 ||
		a.hasPendingPostWork() ||
		a.hasPendingExternalPostOrDraining())
}

type appAgentConfig struct {
	maxCap       Capability
	hiddenMaxCap Capability
}

func clampCapability(c Capability) Capability {
	if c > Sensitive {
		return Sensitive
	}
	return c
}

// SetAgentCapability caps the maximum capability granted to Agent sessions
// attached to a (default: Mutate). Downgrading takes immediate effect via
// min(sess.granted, liveMax); raising later never escalates past negotiated cap.
// Out-of-range values clamp into [Read, Sensitive]. Guarded by checkWriteAllowed.
func (a *App) SetAgentCapability(maxCap Capability) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetAgentCapability")
	a.agentCfg.maxCap = clampCapability(maxCap)
}

// SetAgentHiddenWindowCapability caps the maximum capability allowed for act
// and invoke requests targeting hidden windows (default: Read). Clamps [Read, Sensitive].
func (a *App) SetAgentHiddenWindowCapability(maxCap Capability) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetAgentHiddenWindowCapability")
	a.agentCfg.hiddenMaxCap = clampCapability(maxCap)
}

func newApp() *App {
	a := &App{
		lifeState:   appAlive,
		closedCh:    make(chan struct{}),
		stoppingCh:  make(chan struct{}),
		extWakeCh:   make(chan struct{}, 1),
		controlSize: ControlSizeRegular,
		quitOnLast:  true,
		agentCfg: appAgentConfig{
			maxCap:       Mutate,
			hiddenMaxCap: Read,
		},
	}
	a.controlSizeDep.ownerApp = a
	a.componentStylesDep.ownerApp = a
	a.uiGID.Store(currentGoroutineID())
	a.bindUIThread()
	return a
}

// closeStoppingChLocked idempotently closes a.stoppingCh without mutating
// a.lifeState or a.closedCh. Callers must hold a.postMu.
func (a *App) closeStoppingChLocked() {
	select {
	case <-a.stoppingCh:
	default:
		close(a.stoppingCh)
	}
}

// enterAppClosingLocked is the sole transition point from appAlive to appClosing.
// Callers must hold a.postMu.
func (a *App) enterAppClosingLocked() {
	if a.lifeState == appAlive {
		a.lifeState = appClosing
		a.closeStoppingChLocked()
	}
}

// canAcceptExternalPostLockedWithHost reports whether a accepts external posts.
// Callers must hold a.postMu and, when h != nil, must already hold h.pumpMu
// (canonical lock order: postMu -> pumpMu).
func (a *App) canAcceptExternalPostLockedWithHost(h *realAppHost) bool {
	if a.lifeState != appAlive {
		return false
	}
	select {
	case <-a.stoppingCh:
		return false
	default:
	}
	if h != nil && !h.pumpOpen {
		return false
	}
	return true
}

// canAcceptExternalPostLocked reports whether a accepts external posts under a.postMu.
func (a *App) canAcceptExternalPostLocked() bool {
	if h := a.host.Load(); h != nil {
		h.pumpMu.Lock()
		ok := a.canAcceptExternalPostLockedWithHost(h)
		h.pumpMu.Unlock()
		return ok
	}
	return a.canAcceptExternalPostLockedWithHost(nil)
}

func newInitializedApp() *App {
	a := newApp()
	a.theme = LightTheme()
	a.layoutDir = LayoutDirectionAutomatic
	return a
}

// NewApp creates an isolated App initialized with LightTheme and
// LayoutDirectionAutomatic (following the effective Locale's language direction,
// defaulting to left-to-right).
func NewApp() *App {
	app := newInitializedApp()
	app.maybeAutoAttachAgent()
	return app
}

// attachPlatform binds or rebinds a native/mock Platform to a on the UI thread,
// cleanly detaching old AsyncClipboard/ClipboardWatcher callbacks and clearing
// any synchronous last-write cache before wiring the new backend.
func (a *App) attachPlatform(p platform.Platform) {
	if a == nil {
		return
	}
	a.checkUIThread("App.attachPlatform")
	a.attachPlatformTx(p)
}

func (a *App) currentPlatform() platform.Platform {
	if a == nil {
		return nil
	}
	a.postMu.Lock()
	p := a.plat
	a.postMu.Unlock()
	return p
}

func (a *App) setPlatformLocked(p platform.Platform) {
	if a == nil {
		return
	}
	a.postMu.Lock()
	a.plat = p
	a.postMu.Unlock()
}

func (a *App) clearPlatformIfMatches(p platform.Platform) {
	if a == nil {
		return
	}
	a.postMu.Lock()
	if a.plat == p {
		a.plat = nil
	}
	a.postMu.Unlock()
}

// Theme returns the application default Theme, falling back to LightTheme when unset.
func (a *App) Theme() *Theme {
	if a != nil {
		checkNotDisposing(a, "App.Theme")
	}
	if a == nil || a.theme == nil {
		return LightTheme()
	}
	return a.theme
}

// SetTheme updates the application default Theme after normalizing t.
// Passing a non-nil t locks a custom theme override so host preference changes
// stop auto-updating the default theme; passing nil clears the override and
// restores ThemeForPreferences(a.SystemPreferences()).
// Guarded by UI-thread and writable-phase checks.
func (a *App) SetTheme(t *Theme) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetTheme")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	var next *Theme
	if t != nil {
		if env != nil {
			env.customTheme = true
		}
		next = normalizeTheme(t)
	} else {
		if env != nil {
			env.customTheme = false
		}
		next = normalizeTheme(ThemeForPreferences(a.storedSystemPreferences()))
	}
	if a.theme != nil && *a.theme == *next {
		return
	}
	a.theme = next
	if len(a.windows) == 0 {
		return
	}
	a.Batch(func() {
		for _, w := range slices.Clone(a.windows) {
			w.onAppThemeChanged()
		}
	})
	a.wakeVisibleLiveWindows()
}

// setScrollbarAutoHide updates the application-wide scrollbar auto-hide policy
// (wired to platform preference buses in M1.6).
func (a *App) setScrollbarAutoHide(on bool) { //nolint:unused // wired to platform preference buses in M1.6
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.setScrollbarAutoHide")
	if a.scrollbarAutoHide == on {
		return
	}
	a.scrollbarAutoHide = on
	// Pass 1: pure state update across all live windows before any reentrant host callbacks.
	// render.visualStale is cleared only by renderBridge.swap(), so hidden windows retain
	// stale visual state across hide/show cycles without a shadow flag.
	for _, w := range a.windows {
		if w == nil || w.closed || w.pipeline == nil {
			continue
		}
		w.pipeline.render.visualStale = true
		if !on {
			w.timers.cancelInternalTimer(internalTimerScrollbar, scrollbarIdleTimerKey)
			w.scroll.autoHideTracked = w.scroll.autoHideTracked[:0]
		}
	}
	// Pass 2: wake visible live windows over a snapshot, re-checking liveness and visibility
	// so closing/hiding a window inside onNeedsFrame never skips siblings or wakes dead windows.
	for _, w := range slices.Clone(a.windows) {
		if w == nil || w.closed || w.hidden {
			continue
		}
		w.wakeIfNeedsNextFrame()
	}
}

func (a *App) effectiveLayoutDir() LayoutDirection {
	if a == nil {
		return LayoutDirectionLeftToRight
	}
	if a.layoutDir == LayoutDirectionLeftToRight || a.layoutDir == LayoutDirectionRightToLeft {
		return a.layoutDir
	}
	if env := a.sysEnv.Load(); env != nil && env.autoDir == LayoutDirectionRightToLeft {
		return LayoutDirectionRightToLeft
	}
	return LayoutDirectionLeftToRight
}

// LayoutDirection returns the application's effective layout direction.
// LayoutDirectionAutomatic resolves from the effective Locale's preferred
// languages (defaulting to LayoutDirectionLeftToRight).
func (a *App) LayoutDirection() LayoutDirection {
	if a != nil {
		checkNotDisposing(a, "App.LayoutDirection")
	}
	return a.effectiveLayoutDir()
}

// SetLayoutDirection updates the application default layout direction.
// LayoutDirectionAutomatic (and out-of-range values) follow the effective
// Locale's preferred language direction.
// Guarded by UI-thread and writable-phase checks.
func (a *App) SetLayoutDirection(dir LayoutDirection) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetLayoutDirection")
	if !a.canAcceptWindow() {
		return
	}
	if dir > LayoutDirectionRightToLeft {
		dir = LayoutDirectionAutomatic
	}
	prevEff := a.effectiveLayoutDir()
	if a.layoutDir == dir {
		return
	}
	a.layoutDir = dir
	if a.effectiveLayoutDir() == prevEff || len(a.windows) == 0 {
		return
	}
	a.Batch(func() {
		for _, w := range slices.Clone(a.windows) {
			w.onAppLayoutDirectionChanged()
		}
	})
	a.wakeVisibleLiveWindows()
}

func effectiveAppControlSize(size ControlSize) ControlSize {
	if size >= ControlSizeCompact && size <= ControlSizeLarge {
		return size
	}
	return ControlSizeRegular
}

func (a *App) ensureControlSizeDep() *sourceCore {
	if a == nil {
		return nil
	}
	if a.controlSizeDep.ownerApp == nil && !a.isVerifyReadOnly() {
		a.controlSizeDep.ownerApp = a
	}
	return &a.controlSizeDep
}

func (a *App) ensureComponentStylesDep() *sourceCore {
	if a == nil {
		return nil
	}
	if a.componentStylesDep.ownerApp == nil && !a.isVerifyReadOnly() {
		a.componentStylesDep.ownerApp = a
	}
	return &a.componentStylesDep
}

// ControlSize returns the application default ControlSize, falling back to ControlSizeRegular.
func (a *App) ControlSize() ControlSize {
	if a != nil {
		checkNotDisposing(a, "App.ControlSize")
	}
	if a == nil {
		return ControlSizeRegular
	}
	return effectiveAppControlSize(a.controlSize)
}

// SetControlSize updates the application default ControlSize.
// ControlSizeInherit and out-of-range values normalize to ControlSizeRegular.
// Guarded by UI-thread and writable-phase checks.
func (a *App) SetControlSize(size ControlSize) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetControlSize")
	next := effectiveAppControlSize(size)
	if effectiveAppControlSize(a.controlSize) == next {
		return
	}
	a.controlSize = next
	dep := a.ensureControlSizeDep()
	a.Batch(func() {
		dep.notifyChanged()
	})
	for _, w := range slices.Clone(a.windows) {
		w.wakeIfNeedsNextFrame()
	}
}

// ComponentStyles returns the application default ComponentStyles handle, or nil when unset.
func (a *App) ComponentStyles() *ComponentStyles {
	if a != nil {
		checkNotDisposing(a, "App.ComponentStyles")
	}
	if a == nil {
		return nil
	}
	return normalizeComponentStyles(a.componentStyles)
}

// SetComponentStyles updates the application default ComponentStyles handle.
// All-zero handles normalize to nil; semantic equality across all 58 leaf Style slots
// suppresses redundant notifications. Guarded by UI-thread and writable-phase checks.
func (a *App) SetComponentStyles(styles *ComponentStyles) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetComponentStyles")
	next := normalizeComponentStyles(styles)
	if componentStylesEqual(a.componentStyles, next) {
		return
	}
	a.componentStyles = next
	dep := a.ensureComponentStylesDep()
	a.Batch(func() {
		dep.notifyChanged()
	})
	for _, w := range slices.Clone(a.windows) {
		w.wakeIfNeedsNextFrame()
	}
}

func (a *App) isVerifyReadOnly() bool {
	return a != nil && (a.phase == phaseVerifyReadOnly || a.verifyCtx != nil)
}

func (a *App) verifyCtxForReadOnly() *verifyReadContext {
	if a == nil {
		return nil
	}
	if a.verifyCtx != nil {
		return a.verifyCtx
	}
	return &verifyReadContext{app: a}
}

type phaseToken struct {
	app           *App
	activeTok     activeUIAppToken
	entered       framePhase
	prevPhase     framePhase
	prevVRC       *verifyReadContext
	prevExclusive uint32
}

func (a *App) enterPhase(p framePhase) phaseToken {
	return a.enterPhaseOp(p, "App.enterPhase")
}

func (a *App) enterPhaseOp(p framePhase, op string) phaseToken {
	if a == nil {
		return phaseToken{}
	}
	if p == phaseVerifyReadOnly && a.effectivePhase() == phaseComputed && !a.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
	tok := phaseToken{
		app:           a,
		activeTok:     pushActiveUIApp(a),
		entered:       p,
		prevPhase:     a.phase,
		prevVRC:       a.verifyCtx,
		prevExclusive: a.exclusivePhase.Load(),
	}
	a.phase = p
	if isExclusivePhase(p) {
		a.exclusivePhase.Store(uint32(p))
	} else {
		a.exclusivePhase.Store(0)
	}
	if p == phaseVerifyReadOnly && a.verifyCtx == nil {
		a.verifyCtx = &verifyReadContext{app: a}
	}
	return tok
}

func (tok phaseToken) leave(completed bool) {
	app := tok.app
	if app == nil {
		return
	}
	defer popActiveUIApp(tok.activeTok)
	app.phase = tok.prevPhase
	app.verifyCtx = tok.prevVRC
	app.exclusivePhase.Store(tok.prevExclusive)
	if !isExclusivePhase(tok.entered) {
		app.flushPendingImageUpdatesIfWritable()
		app.exitDeferralScope(completed)
	}
}

// withPhase enters p for the duration of fn. Entering phaseVerifyReadOnly inside an
// active writable Computed callback is forbidden to prevent mid-evaluation read-only inversion.
func (a *App) withPhase(p framePhase, fn func()) {
	if a == nil {
		fn()
		return
	}
	tok := a.enterPhaseOp(p, "App.withPhase")
	completed := false
	defer func() {
		tok.leave(completed)
	}()
	fn()
	completed = true
}

// withVerifyReadOnly executes fn strictly in phaseVerifyReadOnly bound to vrc
// without flushing selectors or scheduling post work on exit.
func (a *App) withVerifyReadOnly(vrc *verifyReadContext, fn func()) {
	if a == nil {
		fn()
		return
	}
	if a.effectivePhase() == phaseComputed && !a.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: "App.withVerifyReadOnly", phase: phaseVerifyReadOnly.String()})
	}
	targetVRC := vrc
	if targetVRC != nil {
		if targetVRC.app != nil {
			checkOwnerMatch(targetVRC.app, a, "App.withVerifyReadOnly")
		} else {
			targetVRC.app = a
		}
	} else if a.verifyCtx != nil {
		targetVRC = a.verifyCtx
	} else {
		targetVRC = &verifyReadContext{app: a}
	}
	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)
	prevPhase := a.phase
	prevVRC := a.verifyCtx
	a.phase = phaseVerifyReadOnly
	a.verifyCtx = targetVRC
	completed := false
	defer func() {
		a.phase = prevPhase
		a.verifyCtx = prevVRC
		a.flushPendingImageUpdatesIfWritable()
		if h := a.host.Load(); h != nil {
			if completed {
				h.maybeEnqueueUIPumpAtSafepoint()
			} else {
				h.maybeEnqueueUIPumpAtSafepointSafe()
			}
		}
	}()
	fn()
	completed = true
}

func (a *App) beginBatch() activeUIAppToken {
	if a == nil {
		return activeUIAppToken{}
	}
	a.checkUIThread("App.Batch")
	tok := pushActiveUIApp(a)
	a.batchDepth++
	return tok
}

func (a *App) endBatch(completed bool, tok activeUIAppToken) {
	if a == nil {
		return
	}
	defer popActiveUIApp(tok)
	a.batchDepth--
	a.exitDeferralScope(completed)
}

// Batch defers reactive selector reconciliations and Effect microtask scheduling
// until the outermost Batch on a returns. Batch is reentrant and panic-safe.
func (a *App) Batch(fn func()) {
	if a != nil {
		checkNotDisposing(a, "App.Batch")
	}
	if fn == nil {
		return
	}
	if a == nil {
		fn()
		return
	}
	tok := a.beginBatch()
	completed := false
	defer func() {
		a.endBatch(completed, tok)
	}()
	fn()
	completed = true
}

func (a *App) flushAfterBatch() {
	if len(a.pendingSel) == 0 {
		a.finishPostWork(true)
		return
	}
	pass := newNotifyPass(a)
	pass.selectors = a.pendingSel
	a.pendingSel = nil
	completed := false
	defer func() {
		pass.finalizeWithoutSchedule()
		a.finishPostWork(completed)
	}()
	pass.flushSelectors()
	completed = true
}

// flushPendingSelectorsOnly reconciles and notifies pending Selectors without
// triggering drainEffects or scheduling post work. Used inside commit Effect
// batches to materialize real Layer 1 UI barriers before deciding subsequent
// Effects without stalling background Effects that have no UI subscribers.
func (a *App) flushPendingSelectorsOnly() {
	if a == nil || len(a.pendingSel) == 0 {
		return
	}
	pass := newNotifyPass(a)
	pass.selectors = a.pendingSel
	a.pendingSel = nil
	defer func() {
		pass.finalizeWithoutSchedule()
	}()
	pass.flushSelectors()
}

func (a *App) enqueueReaction(r pendingReaction) {
	if r == nil || r.reactionDisposed() {
		return
	}
	if eff, ok := r.(*effectNode); ok {
		a.enqueueEffectNode(eff)
		return
	}
	if res, ok := r.(*resourceSourceSub); ok && a.activeReactiveTx != nil {
		a.activeReactiveTx.recordResourceSub(res)
	}
	if r.reactionQueued() {
		return
	}
	r.setReactionQueued(true)
	a.pendingEffects = append(a.pendingEffects, r)
}

func (a *App) parkEffectForCommitBarrier(tree *treeStore, eff *effectNode) {
	tree.parkCommitEffect(eff)
	if tree.drainingCommitEffects {
		eff.deferToNextCommit = true
	}
	a.pendingOverflowWake = true
	if tree.win != nil && !tree.win.closed && !tree.drainingCommitEffects {
		tree.win.wakeIfNeedsNextFrame()
	}
}

func (a *App) enqueueEffectNode(eff *effectNode) {
	tree := eff.ownerTree()
	if tree != nil && tree.isInFrameMutation() {
		tree.enqueueFrameCandidateEffect(eff, eff.state == computedDirty)
		return
	}
	if tx := a.activeTx(); tx != nil {
		tx.recordEffectState(eff)
	}
	if tree != nil && tree.hasPendingCommitOrPostBarrier() {
		a.parkEffectForCommitBarrier(tree, eff)
		return
	}
	if eff.queueKind == effQueueNone {
		eff.queueKind = effQueueApp
		a.pendingEffects = append(a.pendingEffects, eff)
	}
}

func (a *App) invokePostHook() {
	a.postScheduled = true
	a.inPostHook = true
	completed := false
	defer func() {
		a.inPostHook = false
		if !completed {
			orig := recover()
			a.postScheduled = false
			wakePanic := a.wakeWindowsWithPendingSideEffectsCollectUncatchable()
			if merged := mergePanic(orig, wakePanic); merged != nil {
				panic(merged)
			}
		}
	}()
	a.postHook()
	completed = true
}

func (a *App) schedulePost(unwinding bool) {
	if a == nil || a.draining || !a.canFlushNow() {
		return
	}
	if a.inPostHook {
		return
	}
	if a.postHook == nil {
		a.postScheduled = true
		return
	}
	if unwinding {
		a.panicUnwindDepth++
		defer func() {
			r := recover()
			a.panicUnwindDepth--
			if a.panicUnwindDepth == 0 {
				if h := a.host.Load(); h != nil {
					h.maybeEnqueueUIPumpAtSafepointSafe()
				}
			}
			if r != nil {
				if isUncatchablePanic(r) {
					panic(r)
				}
				hookErr := fmt.Errorf("core: postHook panic during unwind: %v", r)
				a.errLedger.record(hookErr)
				if !a.hasHeadlessWindow() {
					_, _ = fmt.Fprintln(a.stderrWriter(), "ambi:", hookErr)
				}
			}
		}()
		a.invokePostHook()
		return
	}
	completedLoop := false
	for range maxEffectFlushDepth {
		if a.postHook == nil {
			a.postScheduled = true
			completedLoop = true
			break
		}
		a.invokePostHook()
		if !a.canSchedulePostNow() || !a.hasPendingMicrotasks() {
			completedLoop = true
			break
		}
	}
	if completedLoop {
		a.flushDirtyCursors()
		return
	}
	// Clear runaway microtask queues after trampoline cap so follow-up work can self-recover.
	a.clearPendingEffectsAndSelectors()
	clear(a.postQueue)
	a.postQueue = a.postQueue[:0]
	if env := a.sysEnv.Load(); env != nil {
		env.outboxPostScheduled = false
	}
	termErr := fmt.Errorf("core: effect flush depth exceeded %d", maxEffectFlushDepth)
	a.errLedger.record(termErr)
	if !a.hasHeadlessWindow() {
		_, _ = fmt.Fprintln(a.stderrWriter(), "ambi:", termErr)
	}
	a.flushDirtyCursors()
}

func (a *App) post(fn func()) bool {
	if a == nil || fn == nil {
		return false
	}
	a.postQueue = append(a.postQueue, fn)
	a.schedulePostIfReady()
	return true
}

func (a *App) drainPost() {
	if a == nil || a.draining {
		return
	}
	a.checkUIThread("drainPost")
	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)
	hadPostWork := a.hasPendingPostWork() || a.postScheduled
	a.postScheduled = false
	if a.panicUnwindDepth > 0 {
		return
	}
	runDrain := func() {
		prevPhase := a.phase
		a.phase = phaseDraining
		a.draining = true
		completed := false
		defer func() {
			a.phase = prevPhase
			a.draining = false
			if !completed {
				a.schedulePostOnUnwind()
				wakeOnUnwindSafe(nil, a, false)
			}
		}()
		a.drainPostQueue()
		a.drainPendingEffects()
		completed = true
	}
	runDrain()
	a.finishPostWorkWithNotify(true, hadPostWork)
}

func (a *App) runPostBatch(batch []func()) {
	idx := 0
	completed := false
	defer func() {
		if completed || idx+1 >= len(batch) {
			return
		}
		rem := make([]func(), len(batch)-(idx+1)+len(a.postQueue))
		n := copy(rem, batch[idx+1:])
		copy(rem[n:], a.postQueue)
		a.postQueue = rem
	}()
	for idx = range batch {
		batch[idx]()
	}
	completed = true
}

func (a *App) drainPostQueue() {
	for len(a.postQueue) > 0 {
		batch := a.postQueue
		a.postQueue = nil
		a.runPostBatch(batch)
	}
}

func (a *App) runEffectBatch(batch []pendingReaction, cx *Cx) {
	idx := 0
	completed := false
	defer func() {
		if completed || idx+1 >= len(batch) {
			return
		}
		rem := make([]pendingReaction, 0, len(batch)-(idx+1)+len(a.pendingEffects))
		for _, r := range batch[idx+1:] {
			if r == nil || r.reactionDisposed() {
				if r != nil {
					r.setReactionQueued(false)
				}
				continue
			}
			if eff, ok := r.(*effectNode); ok {
				if eff.queueKind == effQueueApp {
					rem = append(rem, eff)
				}
				continue
			}
			r.setReactionQueued(true)
			rem = append(rem, r)
		}
		rem = append(rem, a.pendingEffects...)
		a.pendingEffects = rem
	}()
	for idx = range batch {
		r := batch[idx]
		if r == nil {
			continue
		}
		if eff, ok := r.(*effectNode); ok {
			if !eff.isLiveInQueue(effQueueApp) {
				continue
			}
			if tree := eff.ownerTree(); tree != nil && tree.hasPendingCommitOrPostBarrier() {
				a.parkEffectForCommitBarrier(tree, eff)
				continue
			}
			eff.queueKind = effQueueNone
			eff.runIfDirty(cx)
			continue
		}
		if r.reactionDisposed() {
			r.setReactionQueued(false)
			continue
		}
		r.setReactionQueued(false)
		r.runIfDirty(cx)
	}
	completed = true
}

func (a *App) clearPendingEffectsAndSelectors() {
	if len(a.pendingEffects) > 0 {
		for _, r := range a.pendingEffects {
			if r != nil {
				r.setReactionQueued(false)
			}
		}
		clear(a.pendingEffects)
		a.pendingEffects = a.pendingEffects[:0]
	}
	if len(a.pendingSel) > 0 {
		markSeen := make(map[subscriber]struct{})
		for _, sel := range a.pendingSel {
			sel.queued = false
			sel.markSubsCheckOnly(markSeen)
		}
		clear(a.pendingSel)
		a.pendingSel = a.pendingSel[:0]
	}
}

func (a *App) drainPendingEffects() {
	depth := 0
	for len(a.pendingEffects) > 0 || len(a.pendingSel) > 0 {
		if depth >= maxEffectFlushDepth {
			a.clearPendingEffectsAndSelectors()
			// Clear runaway queues before dispatching OnError so a panicking handler cannot wedge queued flags.
			a.recordAppError(fmt.Errorf("core: effect flush depth exceeded %d", maxEffectFlushDepth))
			break
		}
		if len(a.pendingSel) > 0 {
			a.flushAfterBatch()
		}
		if len(a.pendingEffects) == 0 {
			continue
		}
		batch := a.pendingEffects
		a.pendingEffects = nil
		cx := newCx(a)
		a.runEffectBatch(batch, cx)
		depth++
		if len(a.postQueue) > 0 {
			a.drainPostQueue()
		}
	}
}

type envScope struct {
	parent *envScope
	keyID  uint32
	val    any
	dep    *sourceCore
}

// Cx carries per-frame read, environment, animation clock, and lifecycle scope access.
type Cx struct {
	app            *App
	win            *Window
	tree           *treeStore
	offline        *offlineNodeCtx
	env            *envScope
	theme          *Theme
	themeDep       *sourceCore
	layoutDirDep   *sourceCore
	defaultEnvDeps map[uint32]*sourceCore
	now            time.Time
	scope          Scope
	readTarget     *readRecorder
	liveness       *ctxLiveness
	nodeID         NodeID
	layoutDir      LayoutDirection
}

func newCx(app *App) *Cx {
	return &Cx{app: app}
}

func (cx *Cx) effectiveApp() *App {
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

func (cx *Cx) isExpired() bool {
	return cx != nil && cx.liveness != nil && !cx.liveness.live.Load()
}

// Theme returns the active Theme for cx, subscribing to its scope theme dependency when tracked.
func (cx *Cx) Theme() *Theme {
	if cx == nil {
		return LightTheme()
	}
	checkReadAllowed(cx, "Cx.Theme")
	if cx.readTarget != nil && !cx.app.isVerifyReadOnly() {
		cx.readTarget.readScope = true
	}
	if cx.themeDep != nil {
		cx.recordRead(cx.themeDep)
	}
	if cx.theme != nil {
		return cx.theme
	}
	if cx.app != nil {
		return cx.app.Theme()
	}
	return LightTheme()
}

// LayoutDirection returns the active layout direction for cx, subscribing when tracked.
func (cx *Cx) LayoutDirection() LayoutDirection {
	if cx == nil {
		return LayoutDirectionLeftToRight
	}
	checkReadAllowed(cx, "Cx.LayoutDirection")
	if cx.readTarget != nil && !cx.app.isVerifyReadOnly() {
		cx.readTarget.readScope = true
	}
	if cx.layoutDirDep != nil {
		cx.recordRead(cx.layoutDirDep)
	}
	if cx.layoutDir != LayoutDirectionAutomatic {
		return cx.layoutDir
	}
	if cx.app != nil {
		return cx.app.LayoutDirection()
	}
	return LayoutDirectionLeftToRight
}

func (cx *Cx) withScope(scope Scope) *Cx {
	if cx == nil {
		return &Cx{scope: scope}
	}
	cp := *cx
	cp.scope = scope
	return &cp
}

func (cx *Cx) withEnv(keyID uint32, val any, dep *sourceCore) *Cx {
	if cx == nil {
		return &Cx{env: &envScope{keyID: keyID, val: val, dep: dep}}
	}
	cp := *cx
	cp.env = &envScope{parent: cx.env, keyID: keyID, val: val, dep: dep}
	return &cp
}

func (cx *Cx) recordRead(dep depNode) {
	if cx == nil || cx.isExpired() || cx.readTarget == nil {
		return
	}
	if cx.app.isVerifyReadOnly() && !cx.readTarget.verifyShadow {
		return
	}
	cx.readTarget.record(dep)
}

func (cx *Cx) hasEnvScopeNoTrack(keyID uint32) bool {
	if cx == nil || cx.isExpired() {
		return false
	}
	for s := cx.env; s != nil; s = s.parent {
		if s.keyID == keyID {
			return true
		}
	}
	return false
}

func (cx *Cx) recordDefaultEnvDep(keyID uint32) {
	if cx == nil || cx.isExpired() || keyID == 0 || cx.defaultEnvDeps == nil || cx.readTarget == nil {
		return
	}
	if cx.app.isVerifyReadOnly() && !cx.readTarget.verifyShadow {
		return
	}
	dep := cx.defaultEnvDeps[keyID]
	if dep == nil {
		dep = &sourceCore{ownerApp: cx.app}
		cx.defaultEnvDeps[keyID] = dep
	}
	cx.recordRead(dep)
}

func (cx *Cx) lookupEnvScope(keyID uint32, op string) (any, bool) {
	if cx == nil {
		return nil, false
	}
	checkReadAllowed(cx, op)
	if cx.readTarget != nil && !cx.app.isVerifyReadOnly() {
		cx.readTarget.readScope = true
	}
	for s := cx.env; s != nil; s = s.parent {
		if s.keyID == keyID {
			if s.dep != nil {
				cx.recordRead(s.dep)
			}
			return s.val, true
		}
	}
	return nil, false
}

// ControlSize returns the effective ControlSize for cx, subscribing to the active
// local scope or application default dependency when tracked.
func (cx *Cx) ControlSize() ControlSize {
	if cx == nil {
		return ControlSizeRegular
	}
	if val, ok := cx.lookupEnvScope(controlSizeEnvKey.id, "Cx.ControlSize"); ok {
		if cs, ok := val.(ControlSize); ok && cs >= ControlSizeCompact && cs <= ControlSizeLarge {
			return cs
		}
	}
	if cx.app != nil {
		cx.recordRead(cx.app.ensureControlSizeDep())
		return effectiveAppControlSize(cx.app.controlSize)
	}
	return ControlSizeRegular
}

// ComponentStyles returns the effective ComponentStyles for cx by merging enclosing
// WithComponentStyles scopes (stopping at the nearest WithComponentStylesReplace)
// over App.ComponentStyles. Returns nil when no non-zero overrides are active.
func (cx *Cx) ComponentStyles() *ComponentStyles {
	if cx == nil {
		return nil
	}
	checkReadAllowed(cx, "Cx.ComponentStyles")
	if cx.readTarget != nil && !cx.app.isVerifyReadOnly() {
		cx.readTarget.readScope = true
	}
	var buf componentStylesLayerBuf
	replaced := false
	for s := cx.env; s != nil; s = s.parent {
		if s.keyID != componentStylesEnvKey.id {
			continue
		}
		if s.dep != nil {
			cx.recordRead(s.dep)
		}
		if sv, ok := s.val.(componentStylesScopeVal); ok {
			buf.push(normalizeComponentStyles(sv.styles))
			if sv.replace {
				replaced = true
				break
			}
		}
	}
	if !replaced && cx.app != nil {
		cx.recordRead(cx.app.ensureComponentStylesDep())
		buf.push(normalizeComponentStyles(cx.app.componentStyles))
	}
	layers := buf.slice()
	switch len(layers) {
	case 0:
		return nil
	case 1:
		return layers[0]
	default:
		var merged ComponentStylesOptions
		for _, cs := range slices.Backward(layers) {
			mergeComponentStylesOptions(&merged, &cs.opts)
		}
		return NewComponentStyles(merged)
	}
}

func (cx *Cx) readEnvironment(keyID uint32) (any, bool) {
	if cx == nil {
		return nil, false
	}
	if val, ok := cx.lookupEnvScope(keyID, "ReadEnvironment"); ok {
		return val, true
	}
	cx.recordDefaultEnvDep(keyID)
	return nil, false
}

func (cx *Cx) hasAnimationClock() bool {
	if cx == nil {
		return false
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		return !cx.tree.verifyNoAnimClock
	}
	return windowHasAnimationClock(cx.win)
}

func (cx *Cx) frameTime() time.Time {
	if cx == nil {
		return time.Time{}
	}
	return cx.now
}

func (cx *Cx) canRecordAnimClock() bool {
	if cx == nil || cx.isExpired() || cx.readTarget == nil {
		return false
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		return true
	}
	if cx.app != nil {
		return !cx.app.isVerifyReadOnly()
	}
	return !isActiveUIAppVerifyReadOnly()
}

func (cx *Cx) stillMoving() {
	if !cx.canRecordAnimClock() {
		return
	}
	cx.readTarget.stillMoving = true
}

func (cx *Cx) wakeAt(at time.Time) {
	if !cx.canRecordAnimClock() {
		return
	}
	cx.readTarget.recordWakeAt(at)
}

func (cx *Cx) motionMode() platform.MotionMode {
	if cx == nil {
		return platform.MotionFull
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		return cx.tree.verifyMotionMode
	}
	return effectiveMotionMode(cx.app, cx.win)
}

func (cx *Cx) motionEpoch() motionEpochState {
	if cx == nil {
		return motionEpochState{}
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		return cx.tree.verifyMotionEpoch
	}
	return effectiveMotionEpoch(cx.app)
}

func (cx *Cx) registerScopeResource(r scopedLifecycle) {
	if cx == nil {
		panic("core: nil Cx cannot register scoped resource")
	}
	if cx.scope == nil {
		panic("core: Cx has no active component scope")
	}
	cx.scope.registerScopeResource(r)
}

// Batch defers reactive selector reconciliations and Effect microtask scheduling
// until the outermost Batch on cx's owning App returns.
func (cx *Cx) Batch(fn func()) {
	if cx != nil && cx.app != nil {
		checkNotDisposing(cx.app, "Cx.Batch")
	}
	if fn == nil {
		return
	}
	if cx == nil || cx.app == nil {
		fn()
		return
	}
	cx.app.Batch(fn)
}

// NodeBounds returns the layout bounds of the live node identified by id in
// window logical coordinates. Transparent hosts (Component, Func, ErrorBoundary)
// project to their first visual descendant. Calling NodeBounds outside idle or
// post-drain phases (or during VerifyReadOnly) panics with lifecyclePhaseError.
func (cx *Cx) NodeBounds(id NodeID) (Rect, bool) {
	if cx == nil {
		return Rect{}, false
	}
	if cx.app != nil {
		cx.app.checkUIThread("NodeBounds")
		if cx.app.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: "NodeBounds", phase: phaseVerifyReadOnly.String()})
		}
		if eff := cx.app.effectivePhase(); !phaseAllowsImmediateFlush(eff) {
			panic(lifecyclePhaseError{op: "NodeBounds", phase: eff.String()})
		}
	}
	if cx.win != nil && cx.win.closed {
		return Rect{}, false
	}
	if !id.Valid() {
		return Rect{}, false
	}
	if cx.offline != nil && id == cx.offline.targetID {
		if !cx.offline.boundsValid {
			return Rect{}, false
		}
		return cx.offline.bounds, true
	}
	if cx.tree == nil {
		return Rect{}, false
	}
	n := cx.tree.arena.resolve(id)
	if n == nil || n.flags&flagHidden != 0 || nodeInInactiveOverlay(n) {
		return Rect{}, false
	}
	geom := eventGeometryNode(n)
	if geom == nil || geom.flags&flagHidden != 0 || nodeInInactiveOverlay(geom) {
		return Rect{}, false
	}
	return nodeWindowBounds(cx.tree, geom)
}

// CapturePointer requests explicit pointer capture for pointerID on target
// during an active PointerDown or PointerMove dispatch. It returns the zero
// handle if window, phase, dispatch, button, ownership, or target guards reject
// the request. Calling CapturePointer during forbidden frame phases or while
// producing a frame panics with lifecyclePhaseError.
func (cx *Cx) CapturePointer(target NodeID, pointerID PointerID, onLost func(*Cx)) CaptureHandle {
	if cx == nil {
		return CaptureHandle{}
	}
	if cx.app == nil {
		return CaptureHandle{}
	}
	var p *framePipeline
	if cx.win != nil {
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(cx.app, p, "Cx.CapturePointer")
	if cx.win == nil {
		return CaptureHandle{}
	}
	return cx.win.capturePointer(target, pointerID, onLost)
}

// ReleasePointer releases the explicit pointer capture identified by h.
// Stale, cross-window, or mismatched handles are ignored. Calling
// ReleasePointer during forbidden frame phases or while producing a frame
// panics with lifecyclePhaseError.
func (cx *Cx) ReleasePointer(h CaptureHandle) {
	if cx == nil {
		return
	}
	if !h.Valid() {
		return
	}
	app := cx.app
	var p *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(app, p, "Cx.ReleasePointer")
	if cx.win == nil {
		return
	}
	cx.win.releasePointer(h)
}

// paintReadCtx is the read-only FrameClock passed to PaintBindings callbacks.
type paintReadCtx struct {
	app            *App
	theme          *Theme
	readTarget     *readRecorder
	now            time.Time
	motionModeVal  platform.MotionMode
	motionEpochVal motionEpochState
	verifyArena    bool
	noAnimClock    bool
}

func (c *paintReadCtx) canRecordAnimClock() bool {
	if c == nil || c.readTarget == nil {
		return false
	}
	if c.verifyArena {
		return true
	}
	if c.app != nil {
		return !c.app.isVerifyReadOnly()
	}
	return !isActiveUIAppVerifyReadOnly()
}

func (c *paintReadCtx) recordRead(dep depNode) {
	if c == nil || c.readTarget == nil || c.verifyArena {
		return
	}
	if c.app != nil && c.app.isVerifyReadOnly() {
		return
	}
	if c.app == nil && isActiveUIAppVerifyReadOnly() {
		return
	}
	c.readTarget.record(dep)
}

func (c *paintReadCtx) hasAnimationClock() bool {
	return c != nil && !c.noAnimClock
}

func (c *paintReadCtx) frameTime() time.Time {
	if c == nil {
		return time.Time{}
	}
	return c.now
}

func (c *paintReadCtx) stillMoving() {
	if !c.canRecordAnimClock() {
		return
	}
	c.readTarget.stillMoving = true
}

func (c *paintReadCtx) wakeAt(at time.Time) {
	if !c.canRecordAnimClock() {
		return
	}
	c.readTarget.recordWakeAt(at)
}

func (c *paintReadCtx) motionMode() platform.MotionMode {
	if c == nil {
		return platform.MotionFull
	}
	if c.verifyArena || c.motionModeVal != 0 {
		return c.motionModeVal
	}
	return effectiveMotionMode(c.app, nil)
}

func (c *paintReadCtx) motionEpoch() motionEpochState {
	if c == nil {
		return motionEpochState{}
	}
	if c.verifyArena || c.motionEpochVal != (motionEpochState{}) {
		return c.motionEpochVal
	}
	return effectiveMotionEpoch(c.app)
}

// verifyReadContext runs reactive reads strictly read-only without mutating caches
// or registering subscriptions.
type verifyReadContext struct {
	app               *App
	env               *envScope
	now               time.Time
	motionModeVal     platform.MotionMode
	motionEpochVal    motionEpochState
	hasMotionSnapshot bool
	noAnimClock       bool
	checks            map[depNode]any
	propsOverrides    map[any]any
}

func (v *verifyReadContext) recordRead(depNode) {}

func (v *verifyReadContext) readEnvironment(keyID uint32) (any, bool) {
	if v == nil {
		return nil, false
	}
	for s := v.env; s != nil; s = s.parent {
		if s.keyID == keyID {
			return s.val, true
		}
	}
	return nil, false
}

func (v *verifyReadContext) hasAnimationClock() bool {
	return v != nil && !v.noAnimClock
}

func (v *verifyReadContext) frameTime() time.Time {
	if v == nil {
		return time.Time{}
	}
	return v.now
}

func (v *verifyReadContext) stillMoving() {}

func (v *verifyReadContext) wakeAt(time.Time) {}

func (v *verifyReadContext) motionMode() platform.MotionMode {
	if v == nil {
		return platform.MotionFull
	}
	if v.hasMotionSnapshot {
		return v.motionModeVal
	}
	return effectiveMotionMode(v.app, nil)
}

func (v *verifyReadContext) motionEpoch() motionEpochState {
	if v == nil {
		return motionEpochState{}
	}
	if v.hasMotionSnapshot {
		return v.motionEpochVal
	}
	return effectiveMotionEpoch(v.app)
}

// readRecorder deduplicates reactive dependencies collected during one evaluation.
type readRecorder struct {
	reads        []depRecord
	index        map[depNode]int
	readScope    bool
	stillMoving  bool
	verifyShadow bool
	delayWakeAt  time.Time
}

func (r *readRecorder) recordWakeAt(at time.Time) {
	if r == nil || at.IsZero() {
		return
	}
	r.delayWakeAt = minNonZeroTime(r.delayWakeAt, at)
}

type depRecord struct {
	dep     depNode
	version uint64
}

const linearDepCap = 8

func (r *readRecorder) record(dep depNode) {
	if dep == nil {
		return
	}
	r.recordWithVersion(dep, dep.depVersion())
}

func (r *readRecorder) recordWithVersion(dep depNode, version uint64) {
	if dep == nil {
		return
	}
	if r.index != nil {
		if _, ok := r.index[dep]; ok {
			return
		}
		r.index[dep] = len(r.reads)
		r.reads = append(r.reads, depRecord{dep: dep, version: version})
		return
	}
	for i := range r.reads {
		if r.reads[i].dep == dep {
			return
		}
	}
	if len(r.reads) >= linearDepCap {
		r.index = make(map[depNode]int, linearDepCap*2)
		for i, rec := range r.reads {
			r.index[rec.dep] = i
		}
		r.index[dep] = len(r.reads)
	}
	r.reads = append(r.reads, depRecord{dep: dep, version: version})
}

func verifyShadowRecorder(rc ReadContext) *readRecorder {
	var cx *Cx
	switch ctx := rc.(type) {
	case *Cx:
		cx = ctx
	case *VirtualScrollContext:
		if ctx != nil && ctx.live() {
			cx = ctx.cx
		}
	}
	if cx == nil || cx.isExpired() || cx.readTarget == nil || !cx.readTarget.verifyShadow {
		return nil
	}
	return cx.readTarget
}

// computedContext implements ONLY ReadContext so Computed and ReadTracker callbacks
// cannot read tree-scoped EnvironmentContext or FrameClock at compile time.
// It solely owns App.computedDepth and read-only verifyCtx push/pop guards.
type computedContext struct {
	app          *App
	expectedApp  *App
	capturedApp  *App
	parent       *computedContext
	guardApp     *App
	activeAppTok activeUIAppToken
	prevVRC      *verifyReadContext
	readOnly     bool
	pushedVerify bool
	verifyCtx    *verifyReadContext
	sink         *notifyPass
	peekOp       string
	recorder     readRecorder
}

func (c *computedContext) effectiveApp() *App {
	if c == nil {
		return nil
	}
	if c.app != nil {
		return c.app
	}
	return c.capturedApp
}

func (c *computedContext) isReadOnly() bool {
	for cur := c; cur != nil; cur = cur.parent {
		if cur.readOnly {
			return true
		}
	}
	return false
}

func (c *computedContext) activeVerifyCtx() *verifyReadContext {
	for cur := c; cur != nil; cur = cur.parent {
		if cur.verifyCtx != nil {
			return cur.verifyCtx
		}
	}
	return nil
}

func (c *computedContext) constraintApp() *App {
	for cur := c; cur != nil; cur = cur.parent {
		if eff := cur.effectiveApp(); eff != nil {
			return eff
		}
		if cur.expectedApp != nil {
			return cur.expectedApp
		}
	}
	return nil
}

func (c *computedContext) attachGuard(target *App) {
	if c == nil || target == nil || c.guardApp != nil {
		return
	}
	c.guardApp = target
	c.activeAppTok = pushActiveUIApp(target)
	target.computedDepth++
	if c.isReadOnly() {
		if vrc := c.activeVerifyCtx(); vrc != nil && target.verifyCtx != vrc {
			c.prevVRC = target.verifyCtx
			target.verifyCtx = vrc
			c.pushedVerify = true
		}
	}
}

func (c *computedContext) popActiveApp() {
	if c == nil || !c.activeAppTok.pushed {
		return
	}
	tok := c.activeAppTok
	c.activeAppTok = activeUIAppToken{}
	popActiveUIApp(tok)
}

func (c *computedContext) begin(initialGuardApp *App) {
	if initialGuardApp != nil {
		c.attachGuard(initialGuardApp)
	}
}

func (c *computedContext) captureApp(target *App, op string) {
	if c == nil || target == nil {
		return
	}
	target.checkUIThread(op)
	if !c.isReadOnly() && target.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
	if cur := c.effectiveApp(); cur != nil {
		checkOwnerMatch(cur, target, op)
		return
	}
	checkOwnerMatch(c.constraintApp(), target, op)
	if c.parent != nil {
		c.parent.captureApp(target, op)
		c.peekOp = ""
	} else if c.peekOp != "" {
		checkPeekAllowed(target, c.peekOp)
		c.peekOp = ""
	}
	c.capturedApp = target
	if c.isReadOnly() && c.verifyCtx == nil {
		if active := c.activeVerifyCtx(); active != nil {
			c.verifyCtx = active
		} else {
			c.verifyCtx = target.verifyCtxForReadOnly()
		}
	}
	c.attachGuard(target)
}

func (c *computedContext) releaseGuard() *App {
	if c == nil || c.guardApp == nil {
		return nil
	}
	target := c.guardApp
	c.guardApp = nil
	if c.pushedVerify {
		target.verifyCtx = c.prevVRC
		c.prevVRC = nil
		c.pushedVerify = false
	}
	target.computedDepth--
	target.flushPendingImageUpdatesIfWritable()
	return target
}

func (c *computedContext) finish(completed bool) {
	target := c.releaseGuard()
	if !c.isReadOnly() {
		target.exitDeferralScope(completed)
	}
}

func (c *computedContext) recordRead(dep depNode) {
	if c == nil || c.isReadOnly() {
		return
	}
	c.recorder.record(dep)
}

func captureNodeApp(cc *computedContext, ownerApp *App, deps []depRecord, op string) {
	if ownerApp != nil {
		cc.captureApp(ownerApp, op)
	} else if len(deps) > 0 {
		if foundApp := collectGraphApp(deps, op); foundApp != nil {
			cc.captureApp(foundApp, op)
		}
	}
}

// IsVerifyReadOnly reports whether rc is executing in a side-effect-free read-only
// verification scope. Because VerifyReadOnly is strictly entry-established, this value
// remains constant throughout any Computed or ReadTracker callback.
func IsVerifyReadOnly(rc ReadContext) bool {
	_, vrc, _, _, _ := inspectReadContext(rc)
	return vrc != nil
}

func checkWritableComputedContext(rc ReadContext, op string) {
	cc, ok := rc.(*computedContext)
	if !ok || cc == nil || cc.isReadOnly() {
		return
	}
	if cApp := cc.constraintApp(); cApp != nil {
		cApp.checkUIThread(op)
		if cApp.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
		}
	}
}

func readSourceDep(rc ReadContext, dep depNode, op string) {
	owner := dep.depOwner()
	checkReadAllowed(rc, op)
	checkNotDisposing(owner, op)
	app, vrc, track, isNil, expired := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(owner, op)
		return
	}
	if expired {
		checkOwnerMatch(owner, app, op)
		return
	}
	if vrc != nil {
		_ = checkGraphOwner(owner, nil, app, op)
		if rec := verifyShadowRecorder(rc); rec != nil {
			rec.recordWithVersion(dep, dep.depPeekVersionReadOnly(vrc))
		}
		return
	}
	checkWritableComputedContext(rc, op)
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if owner != nil {
			cc.captureApp(owner, op)
		}
		if !cc.isReadOnly() {
			cc.recordRead(dep)
		}
		return
	}
	if track && app != nil {
		dep.depBind(app, op)
	} else {
		checkOwnerMatch(owner, app, op)
		if owner != nil && owner.isVerifyReadOnly() {
			return
		}
	}
	if track {
		rc.recordRead(dep)
	}
}

func activeUIAppIfVerifyReadOnly() *App {
	gid := currentGoroutineID()
	if gid == 0 {
		return nil
	}
	if act, found := currentActiveUIApp(gid); found && act != nil && act.isVerifyReadOnly() {
		return act
	}
	return nil
}

func isActiveUIAppVerifyReadOnly() bool {
	return activeUIAppIfVerifyReadOnly() != nil
}

func inspectBoundAppReadContext(app *App) (*App, *verifyReadContext, bool, bool, bool) {
	if app == nil {
		if act := activeUIAppIfVerifyReadOnly(); act != nil {
			vrc := act.verifyCtxForReadOnly()
			return act, vrc, false, false, false
		}
		return nil, nil, true, false, false
	}
	if app.isVerifyReadOnly() {
		vrc := app.verifyCtxForReadOnly()
		return app, vrc, false, false, false
	}
	return app, nil, true, false, false
}

func inspectExpiredAppReadContext(app *App) (*App, *verifyReadContext, bool, bool, bool) {
	if app == nil {
		if act := activeUIAppIfVerifyReadOnly(); act != nil {
			vrc := act.verifyCtxForReadOnly()
			return act, vrc, false, false, true
		}
		return nil, nil, false, false, true
	}
	if app.isVerifyReadOnly() {
		vrc := app.verifyCtxForReadOnly()
		return app, vrc, false, false, true
	}
	return app, nil, false, false, true
}

func resolveExpiredAppVRC(nodeApp *App) *verifyReadContext {
	if nodeApp == nil {
		return nil
	}
	if nodeApp.isVerifyReadOnly() {
		return nodeApp.verifyCtxForReadOnly()
	}
	return &verifyReadContext{app: nodeApp}
}

func inspectReadContext(rc ReadContext) (app *App, vrc *verifyReadContext, track, isNil, expired bool) {
	switch ctx := rc.(type) {
	case nil:
		return nil, nil, false, true, false
	case *verifyReadContext:
		if ctx == nil {
			return nil, nil, false, true, false
		}
		return requireVerifyReadApp(ctx), ctx, false, false, false
	case *computedContext:
		if ctx == nil {
			return nil, nil, false, true, false
		}
		if ctx.isReadOnly() {
			activeVRC := ctx.activeVerifyCtx()
			return requireVerifyReadApp(activeVRC), activeVRC, false, false, false
		}
		return ctx.effectiveApp(), nil, true, false, false
	case *Cx:
		if ctx == nil {
			return nil, nil, false, true, false
		}
		if ctx.isExpired() {
			return inspectExpiredAppReadContext(ctx.effectiveApp())
		}
		return inspectBoundAppReadContext(ctx.app)
	case *VirtualScrollContext:
		if ctx == nil {
			return nil, nil, false, true, false
		}
		if !ctx.live() {
			return inspectExpiredAppReadContext(ctx.app)
		}
		return inspectBoundAppReadContext(ctx.app)
	case *paintReadCtx:
		if ctx == nil {
			return nil, nil, false, true, false
		}
		return inspectBoundAppReadContext(ctx.app)
	case *Painter:
		if ctx == nil || !ctx.live() {
			return nil, nil, false, true, false
		}
		return inspectBoundAppReadContext(ctx.app)
	default:
		return nil, nil, true, false, false
	}
}

// EnvironmentKey identifies a typed value propagated down the element tree.
type EnvironmentKey[T any] struct {
	id         uint32
	defaultVal T
	cmp        cmpKind
	equal      func(a, b T) bool
}

var nextEnvKeyID atomic.Uint32

// NewEnvironmentKey creates a unique EnvironmentKey using 5-tier safe equality for T.
func NewEnvironmentKey[T comparable](defaultVal T) EnvironmentKey[T] {
	cmp := classifyCmpKind[T]()
	return EnvironmentKey[T]{
		id:         nextEnvKeyID.Add(1),
		defaultVal: defaultVal,
		cmp:        cmp,
		equal: func(a, b T) bool {
			return equalWithKind(cmp, a, b)
		},
	}
}

// NewCustomEnvironmentKey creates a unique EnvironmentKey with a caller-supplied equality predicate.
func NewCustomEnvironmentKey[T any](defaultVal T, equal func(a, b T) bool) EnvironmentKey[T] {
	if equal == nil {
		panic("core: NewCustomEnvironmentKey requires a non-nil equal function")
	}
	return EnvironmentKey[T]{
		id:         nextEnvKeyID.Add(1),
		defaultVal: defaultVal,
		equal:      equal,
	}
}

type envElement struct {
	keyID uint32
	val   any
	equal func(a, b any) bool
	child Element
}

func (*envElement) isElement() {}

func (e *envElement) isNilElem() bool { return e == nil }

func (e *envElement) wrappedChild() Element {
	if e == nil {
		return nil
	}
	return e.child
}

func isNilInterfaceType[T any]() bool {
	var zero T
	return any(zero) == nil
}

func decodeEnvValue[T any](v any, isIface bool) (T, bool) {
	var zero T
	if v == nil {
		if isIface {
			return zero, true
		}
		return zero, false
	}
	typed, ok := v.(T)
	return typed, ok
}

// WithEnvironment overrides key for descendants of child without creating a RenderNode.
// Panics if key is the zero EnvironmentKey. Returns emptySlotSingleton if child is empty.
func WithEnvironment[T any](key EnvironmentKey[T], val T, child Element) Element {
	if key.id == 0 {
		panic("core: WithEnvironment requires a key created by NewEnvironmentKey or NewCustomEnvironmentKey")
	}
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	eq := key.equal
	isIface := isNilInterfaceType[T]()
	return &envElement{
		keyID: key.id,
		val:   val,
		equal: func(a, b any) bool {
			va, okA := decodeEnvValue[T](a, isIface)
			vb, okB := decodeEnvValue[T](b, isIface)
			if !okA || !okB {
				return false
			}
			return eq(va, vb)
		},
		child: child,
	}
}

// ReadEnvironment reads key from ec, subscribing ec when supported.
// Panics if key is the zero EnvironmentKey. Returns key's default when ec is nil or unset.
func ReadEnvironment[T any](ec EnvironmentContext, key EnvironmentKey[T]) T {
	if key.id == 0 {
		panic("core: ReadEnvironment requires a key created by NewEnvironmentKey or NewCustomEnvironmentKey")
	}
	if ec == nil {
		return key.defaultVal
	}
	val, ok := ec.readEnvironment(key.id)
	if !ok {
		return key.defaultVal
	}
	typed, ok := decodeEnvValue[T](val, isNilInterfaceType[T]())
	if !ok {
		return key.defaultVal
	}
	return typed
}

var (
	_ ReadContext        = (*Cx)(nil)
	_ EnvironmentContext = (*Cx)(nil)
	_ FrameClock         = (*Cx)(nil)
	_ Scope              = (*Cx)(nil)
	_ ReadContext        = (*paintReadCtx)(nil)
	_ FrameClock         = (*paintReadCtx)(nil)
	_ ReadContext        = (*computedContext)(nil)
	_ ReadContext        = (*verifyReadContext)(nil)
	_ EnvironmentContext = (*verifyReadContext)(nil)
	_ FrameClock         = (*verifyReadContext)(nil)
)
