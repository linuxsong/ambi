//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// app implements platform.Platform. There is one per process (NSApplication
// is a singleton). Fields below mu are main-thread only.
type app struct {
	// Post queue, shared with other goroutines.
	mu             sync.Mutex
	queue          []func()
	dead           atomic.Bool
	reclaimPending atomic.Bool
	source         uintptr // CFRunLoopSourceRef woken by Post (common modes)
	reclaimSource  uintptr // CFRunLoopSourceRef woken for destruction reclaim (default mode)
	mainLoop       uintptr // CFRunLoopRef of the main thread

	nsApp           objc.ID
	delegate        objc.ID
	running         bool
	launched        bool
	shuttingDown    bool
	callbackDepth   int
	ready           func()
	shutdownHook    func()
	windows         []*window
	trays           []*tray
	pendingReleases []objc.ID

	menu menuState

	// pasteboard returns the pasteboard used by the clipboard methods. Tests
	// substitute a private named pasteboard to keep the user's clipboard.
	pasteboard func() objc.ID
	clip       clipboardState
	// pasteboardReads counts the content reads in progress; posted
	// functions and frames wait while it is nonzero (readPasteboard).
	pasteboardReads int
	// filePanels tracks the currently open NSOpenPanel / NSSavePanel keyed
	// by owning NSWindow ID (0 for application-wide unowned panels).
	filePanels map[objc.ID]*filePanelSlot
	// pendingFilePanelCancels tracks deferred file panel cancel callbacks
	// posted during normal execution so shutdown drains them after clearing queue.
	pendingFilePanelCancels []*filePanelSlot
	// webDataClears tracks in-flight ClearWebsiteData requests so every
	// non-nil done callback settles exactly once, including across shutdown.
	webDataClears map[*webDataClearRequest]struct{}

	// appearanceChanged is the WatchAppearance function.
	appearanceChanged   func()
	observingAppearance bool
	prefsChanged        func()
	observingPrefs      bool
	hasLastPref         bool
	lastPrefSnap        platform.SystemPreferencesSnapshot
	// voiceOverEnabled caches NSWorkspace.isVoiceOverEnabled on the main thread.
	voiceOverEnabled   bool
	observingVoiceOver bool
	// localeChanged is the WatchLocale function.
	localeChanged   func()
	observingLocale bool
	// displaysChanged is the WatchDisplays function.
	displaysChanged      func()
	screenObserverActive bool
	displayCache         displaySnapshot
	// enumerateDisplays replaces NSScreen enumeration in tests.
	enumerateDisplays func() ([]platform.DisplayInfo, float64, map[uint32]int)
	// scrollbarPreferenceChanged is subscribed on the main thread.
	scrollbarPreferenceChanged func()

	// appHandler receives application events (SetAppHandler).
	appHandler        platform.AppHandler
	identity          platform.AppIdentity
	activationHandler func(platform.ActivationPayload)

	// openWorkspace, revealWorkspace, trashWorkspace, and showSharePicker
	// replace the NSWorkspace calls and picker presentation in tests.
	openWorkspace   func(nsurl objc.ID, done func(error))
	revealWorkspace func(urls objc.ID)
	trashWorkspace  func(urls objc.ID, done func(error))
	showSharePicker func(picker objc.ID, rect nsRect)
	share           shareState
	outbound        platform.OutboundBarrier
	// suppressWorkspacePrompts disables NSWorkspace user prompts/activation in tests.
	suppressWorkspacePrompts bool
	renderAbandoned          atomic.Bool
	abortModalWakes          atomic.Uint32
	ffi                      *platform.FFIGuard

	appPresentationState
}

var testProhibitActivation atomic.Bool

var (
	appOnce sync.Once
	theApp  *app
	appErr  error

	// Main-thread-only maps from native objects to Go objects. Objective-C
	// objects never hold Go pointers.
	viewWindows     = map[objc.ID]*window{}
	delegateWindows = map[objc.ID]*window{}
)

var _ platform.Platform = (*app)(nil)
var _ platform.SystemPreferencesSource = (*app)(nil)
var _ platform.DisplayManager = (*app)(nil)
var _ platform.IdentityPlatform = (*app)(nil)
var _ platform.ActivationPlatform = (*app)(nil)
var _ platform.Launcher = (*app)(nil)
var _ platform.ShellFiles = (*app)(nil)
var _ platform.ShareTarget = (*app)(nil)
var _ platform.ProcessNamePlatform = (*app)(nil)
var _ platform.ApplicationMenuHost = (*app)(nil)
var _ platform.ShutdownSafety = (*app)(nil)
var _ platform.ShutdownCoordinator = (*app)(nil)
var _ platform.SingleItemPostQueue = (*app)(nil)

// SingleItemPostQueue implements platform.SingleItemPostQueue.
func (*app) SingleItemPostQueue() bool { return true }

// MarkRenderThreadAbandoned implements platform.ShutdownSafety.
func (a *app) MarkRenderThreadAbandoned() {
	a.renderAbandoned.Store(true)
}

// ProcessName implements platform.ProcessNamePlatform using NSProcessInfo.
func (a *app) ProcessName() string {
	var name string
	withPool(func() {
		name = goString(send(send(class("NSProcessInfo"), "processInfo"), "processName"))
	})
	return name
}

// New returns the process-wide AppKit platform. It must be called on the
// main thread (the goroutine running main, which this package locks to the
// main OS thread in init). Repeated calls return the same instance.
func New() (platform.Platform, error) {
	if err := loadRuntime(); err != nil {
		return nil, err
	}
	if !isMainThread() {
		return nil, errors.New("darwin: New must be called on the main thread")
	}
	appOnce.Do(func() {
		theApp, appErr = newApp()
		if appErr == nil {
			theApp.initVoiceOverObserver()
		}
	})
	if appErr != nil {
		return nil, appErr
	}
	return theApp, nil
}

func newApp() (*app, error) {
	if err := registerClasses(); err != nil {
		return nil, err
	}
	a := &app{mainLoop: cfRunLoopGetMain()}
	a.initPresentationFeedback()
	a.pasteboard = func() objc.ID { return send(class("NSPasteboard"), "generalPasteboard") }
	ctx := cfRunLoopSourceContext{Perform: runLoopPerformCallback}
	a.source = cfRunLoopSourceCreate(0, 0, &ctx)
	if a.source == 0 {
		return nil, errors.New("darwin: CFRunLoopSourceCreate failed")
	}
	// Common modes include the default, modal-panel and event-tracking
	// (live resize, menu tracking) modes, so Post keeps working inside
	// AppKit's nested loops.
	cfRunLoopAddSource(a.mainLoop, a.source, kCFRunLoopCommonModes)
	reclaimCtx := cfRunLoopSourceContext{Perform: reclaimRunLoopPerformCallback}
	a.reclaimSource = cfRunLoopSourceCreate(0, 0, &reclaimCtx)
	if a.reclaimSource == 0 {
		return nil, errors.New("darwin: CFRunLoopSourceCreate reclaim failed")
	}
	// Default mode only: deferred window/tray releases run outside nested
	// menu-tracking, modal, and live-resize loops.
	cfRunLoopAddSource(a.mainLoop, a.reclaimSource, kCFRunLoopDefaultMode)
	withPool(func() {
		a.nsApp = send(class("NSApplication"), "sharedApplication")
		policy := int64(0) // NSApplicationActivationPolicyRegular
		if testProhibitActivation.Load() {
			policy = 2 // NSApplicationActivationPolicyProhibited
		}
		send(a.nsApp, "setActivationPolicy:", policy)
		a.delegate = send(objc.ID(clsAppDelegate), "new")
		send(a.nsApp, "setDelegate:", a.delegate)
		send(class("NSWindow"), "setAllowsAutomaticWindowTabbing:", false)
		a.observeMenuTracking()
		a.observeDisplayChanges()
		a.installMenus(nil, nil)
		a.startRunLoopTrace()
	})
	return a, nil
}

// SetShutdownHook registers a callback run once after the native event loop
// stops and before platform teardown discards the Post queue.
func (a *app) SetShutdownHook(fn func()) {
	assertMain("SetShutdownHook")
	a.shutdownHook = fn
}

// Run runs [NSApp run] until Quit. ready runs once AppKit finished launching.
func (a *app) Run(ready func()) error {
	assertMain("Run")
	if a.running {
		return errors.New("darwin: Run is already active")
	}
	a.shuttingDown = false
	a.invalidateDisplayCache()
	a.abortModalWakes.Store(0)
	a.prepareOutboundForRun()
	a.running = true
	g := platform.NewFFIGuard(a.abortFromFFI)
	a.ffi = g
	platform.BeginActiveFFIGuard(g)
	normalExit := false
	defer func() {
		a.running = false
		if g.Tripped() {
			a.minimalTeardownOnFatal()
			g.RethrowIfFatal()
			return
		}
		if !normalExit {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			a.minimalTeardownOnFatal()
			if g.Tripped() {
				g.RethrowIfFatal()
			}
			return
		}
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		if g.Tripped() {
			g.RethrowIfFatal()
		}
	}()
	if a.launched {
		// A second Run does not finish launching again; deliver ready from
		// the loop instead.
		if ready != nil {
			a.Post(ready)
		}
	} else {
		a.ready = ready
	}
	withPool(func() {
		center := send(send(class("NSWorkspace"), "sharedWorkspace"), "notificationCenter")
		name := nsString("NSWorkspaceActiveSpaceDidChangeNotification")
		send(center, "addObserver:selector:name:object:", a.delegate, sel("activeSpaceDidChange:"), name, objc.ID(0))
		send(a.nsApp, "run")
		if !g.Tripped() {
			send(center, "removeObserver:name:object:", a.delegate, name, objc.ID(0))
		}
	})
	if g.Tripped() {
		return nil
	}
	a.running = false
	var tripped bool
	withPool(func() {
		if hook := a.shutdownHook; hook != nil {
			a.shutdownHook = nil
			hook()
			if g.Tripped() {
				tripped = true
				return
			}
		}
		a.shutdown()
		if g.Tripped() {
			tripped = true
		}
	})
	if tripped {
		return nil
	}
	a.flushClipboard()
	if g.Tripped() {
		return nil
	}
	a.finishPresentationFeedback()
	if g.Tripped() {
		return nil
	}
	a.stopRunLoopTrace()
	if g.Tripped() {
		return nil
	}
	a.stopRunWatches(g)
	if g.Tripped() {
		return nil
	}
	normalExit = true
	return nil
}

func (a *app) ffiTripped() bool {
	return a != nil && a.ffi != nil && a.ffi.Tripped()
}

func (a *app) stopRunWatches(g *platform.FFIGuard) {
	a.WatchScrollbarPreference(nil)
	if g.Tripped() {
		return
	}
	a.WatchSystemPreferences(nil)
	if g.Tripped() {
		return
	}
	a.WatchDisplays(nil)
}

func (a *app) trackWindow(w *window) {
	if a == nil || w == nil || w.destroyed || slices.Contains(a.windows, w) {
		return
	}
	a.windows = append(a.windows, w)
}

func (a *app) untrackWindow(w *window) {
	if a == nil || w == nil || len(a.windows) == 0 {
		return
	}
	a.windows = slices.DeleteFunc(a.windows, func(o *window) bool { return o == w })
}

func (a *app) trackTray(t *tray) {
	if a == nil || t == nil || t.closed || slices.Contains(a.trays, t) {
		return
	}
	a.trays = append(a.trays, t)
}

func (a *app) untrackTray(t *tray) {
	if a == nil || t == nil || len(a.trays) == 0 {
		return
	}
	a.trays = slices.DeleteFunc(a.trays, func(o *tray) bool { return o == t })
}

func (a *app) enterCallback() {
	if a != nil {
		a.callbackDepth++
	}
}

func (a *app) leaveCallback() {
	if a == nil || a.callbackDepth == 0 {
		return
	}
	a.callbackDepth--
	if a.callbackDepth == 0 && a.running && a.pasteboardReads == 0 && a.hasPendingReclaim() {
		a.wakeReclaim()
	}
}

func (a *app) hasPendingReclaim() bool {
	return a.reclaimPending.Load() || len(a.pendingReleases) > 0
}

func (a *app) scheduleReclaim() {
	if a == nil {
		return
	}
	a.reclaimPending.Store(true)
	a.wakeReclaim()
}

func (a *app) wakeReclaim() {
	if a == nil || a.dead.Load() {
		return
	}
	a.mu.Lock()
	dead := a.dead.Load()
	src, loop := a.reclaimSource, a.mainLoop
	a.mu.Unlock()
	if dead || src == 0 || loop == 0 {
		return
	}
	cfRunLoopSourceSignal(src)
	cfRunLoopWakeUp(loop)
}

func (a *app) drainReclaimSafepoint() {
	if a == nil || a.dead.Load() || a.pasteboardReads > 0 || (a.running && a.callbackDepth > 0) {
		return
	}
	a.reclaimPendingDestroys()
}

func (a *app) scheduleRelease(ids ...objc.ID) {
	if a == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if id != 0 {
			a.pendingReleases = append(a.pendingReleases, id)
		}
	}
	a.scheduleReclaim()
}

func (a *app) reclaimPendingDestroys() {
	if a == nil || a.ffiTripped() || (a.running && a.callbackDepth > 0) {
		return
	}
	a.reclaimPending.Store(false)
	for _, w := range slices.Clone(a.windows) {
		if a.ffiTripped() {
			return
		}
		if w != nil && w.destroyPending && !w.destroyed && w.destroyHolds.Load() == 0 {
			w.finalize()
		}
	}
	if a.ffiTripped() {
		return
	}
	if len(a.pendingReleases) > 0 {
		rels := a.pendingReleases
		a.pendingReleases = nil
		withPool(func() {
			for _, id := range rels {
				if id != 0 {
					send(id, "release")
					if a.ffiTripped() {
						return
					}
				}
			}
		})
	}
	a.invalidateDisplayCache()
}

// FlushPendingDestroys synchronously finalizes closed windows and tray objects
// after the native run loop has stopped. During an active loop, reclamation is
// deferred to the top-level run-loop safepoint (callbackDepth == 0).
func (a *app) FlushPendingDestroys() {
	assertMain("FlushPendingDestroys")
	if a.running {
		return
	}
	a.reclaimPendingDestroys()
}

// Lock order: a.mu -> a.outbound.mu (leaf lock).
func (a *app) prepareOutboundForRun() {
	a.mu.Lock()
	if a.dead.Swap(false) {
		a.outbound.Reset()
	}
	a.mu.Unlock()
}

func (a *app) drainOutboundOnShutdown() {
	a.enterCallback()
	defer a.leaveCallback()
	a.outbound.DrainOnShutdown(a.ffiTripped)
}

func (a *app) shutdown() {
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	a.shuttingDown = true
	// Lock order: a.mu -> a.outbound.mu (leaf lock).
	a.mu.Lock()
	a.outbound.BeginShutdown()
	a.mu.Unlock()
	a.cancelAllFilePanels()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	a.cancelAllWebDataClears()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	a.cancelAllShareSessions()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	for _, t := range slices.Clone(a.trays) {
		if t != nil {
			t.Close()
			if a.ffiTripped() {
				a.minimalTeardownOnFatal()
				return
			}
		}
	}
	for len(a.windows) > 0 {
		progressed := false
		snap := slices.Clone(a.windows)
		for i := len(snap) - 1; i >= 0; i-- {
			w := snap[i]
			if w != nil && !w.closed {
				progressed = true
				w.Close()
				if a.ffiTripped() {
					a.minimalTeardownOnFatal()
					return
				}
			}
		}
		if !progressed {
			break
		}
	}
	for _, w := range slices.Clone(a.windows) {
		if w != nil {
			w.releaseSheetHold()
			if a.ffiTripped() {
				a.minimalTeardownOnFatal()
				return
			}
		}
	}
	a.FlushPendingDestroys()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	a.drainOutboundOnShutdown()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	// Lock order: a.mu -> a.outbound.mu (leaf lock).
	a.mu.Lock()
	a.dead.Store(true)
	q := a.queue
	a.queue = nil
	a.outbound.MarkDead()
	a.mu.Unlock()
	clear(q)
	a.drainPendingFilePanelCancels()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	a.share.completionsPosted = false
	a.drainShareCompletions()
	if a.ffiTripped() {
		a.minimalTeardownOnFatal()
		return
	}
	if len(a.pendingReleases) > 0 {
		rels := a.pendingReleases
		a.pendingReleases = nil
		withPool(func() {
			for _, id := range rels {
				if id != 0 {
					send(id, "release")
					if a.ffiTripped() {
						return
					}
				}
			}
		})
	}
	a.invalidateDisplayCache()
}

func (a *app) wakeOccludedWindows() {
	if !a.running {
		return
	}
	// A native callback can close a window while scheduling the wakeup.
	for _, w := range slices.Collect(maps.Values(delegateWindows)) {
		w.wakeForOcclusion()
	}
}

func (a *app) cancelPointerStreams() {
	if !a.running || a.shuttingDown {
		return
	}
	for _, w := range slices.Collect(maps.Values(delegateWindows)) {
		w.cancelPointerStream()
	}
}

// Quit stops the event loop; Run returns afterwards. Safe from any goroutine.
// Lock order: a.mu -> a.outbound.mu (leaf lock).
func (a *app) Quit() {
	a.mu.Lock()
	if a.dead.Load() || a.outbound.IsShuttingDown() {
		a.mu.Unlock()
		return
	}
	a.outbound.BeginQuit()
	wasEmpty := a.postLocked(func() {
		send(a.nsApp, "stop:", objc.ID(0))
		// -stop: is only noticed after the next event is dispatched.
		send(a.nsApp, "postEvent:atStart:", applicationDefinedEvent(), true)
	})
	a.mu.Unlock()
	if wasEmpty {
		a.wake()
	}
}

func (a *app) postLocked(fn func()) bool {
	wasEmpty := len(a.queue) == 0
	a.queue = append(a.queue, fn)
	return wasEmpty
}

// Post appends fn to the queue and wakes the main run loop through a
// CFRunLoopSource (a native wakeup; nothing polls). Safe from any goroutine.
func (a *app) Post(fn func()) {
	if fn == nil {
		return
	}
	a.mu.Lock()
	if a.dead.Load() {
		a.mu.Unlock()
		return
	}
	wasEmpty := a.postLocked(fn)
	a.mu.Unlock()
	if wasEmpty {
		a.wake()
	}
}

func (a *app) wake() {
	if a.source == 0 || a.mainLoop == 0 {
		return
	}
	cfRunLoopSourceSignal(a.source)
	cfRunLoopWakeUp(a.mainLoop)
}

// drainPosted runs queued functions in FIFO order on the main thread. It pops
// one function at a time so that a nested run loop (for example a modal
// panel) entered by a posted function keeps FIFO order, and it runs at most
// the functions queued when it started so self-reposting work cannot starve
// native event handling.
func (a *app) drainPosted() {
	if a.pasteboardReads > 0 || a.dead.Load() {
		return // readPasteboard wakes the loop when the read ends
	}
	withPool(func() { a.drainPostedBatch(a.wake) })
}

func (a *app) drainPostedBatch(wake func()) {
	a.mu.Lock()
	budget := len(a.queue)
	// Take the first item under the same lock as the snapshot. A concurrent
	// Post after the last pop will signal the empty-to-nonempty transition.
	for i := 0; i < budget && len(a.queue) != 0 && !a.dead.Load() && !a.ffiTripped(); i++ {
		fn := a.queue[0]
		a.queue[0] = nil
		a.queue = a.queue[1:]
		if len(a.queue) == 0 {
			a.queue = nil
		}
		a.mu.Unlock()
		// The source was consumed on entry. Leave a signal for a nested
		// tracking loop before the first callback can enter one.
		if i == 0 && budget > 1 {
			wake()
		}
		fn()
		a.mu.Lock()
	}
	pending := len(a.queue) != 0 && !a.dead.Load() && !a.ffiTripped()
	a.mu.Unlock()
	if pending {
		wake()
	}
}

var testRunLoopApp atomic.Pointer[app]

const maxAbortModalWakes = 4

func (a *app) abortFromFFI() {
	if a == nil {
		return
	}
	a.outbound.Abort()
	if !isMainThread() || a.nsApp == 0 {
		a.wake()
		return
	}
	a.unwindOnMainForFatal()
}

func (a *app) unwindOnMainForFatal() {
	if a == nil || a.nsApp == 0 || !isMainThread() {
		return
	}
	withPool(func() {
		if menu := send(a.nsApp, "mainMenu"); menu != 0 {
			send(menu, "cancelTrackingWithoutAnimation")
		}
		for _, t := range a.trays {
			if t != nil && t.menu != 0 {
				send(t.menu, "cancelTrackingWithoutAnimation")
			}
		}
		if send(a.nsApp, "modalWindow") != 0 && a.abortModalWakes.Add(1) <= maxAbortModalWakes {
			send(a.nsApp, "stopModal")
			send(a.nsApp, "postEvent:atStart:", applicationDefinedEvent(), true)
			a.wake()
			return
		}
		send(a.nsApp, "stop:", objc.ID(0))
		send(a.nsApp, "postEvent:atStart:", applicationDefinedEvent(), true)
	})
}

func (a *app) minimalTeardownOnFatal() {
	a.outbound.Abort()
	a.pendingFilePanelCancels = nil
	clear(a.filePanels)
	a.filePanels = nil
	a.running = false
	a.dead.Store(true)
	a.invalidateDisplayCache()
}

// runLoopPerformCallback is the CFRunLoopSource perform function, created
// once per process.
var runLoopPerformCallback = purego.NewCallback(func(info uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	a := testRunLoopApp.Load()
	if a == nil {
		a = theApp
	}
	if platform.ActiveFFITripped() {
		if a != nil {
			a.unwindOnMainForFatal()
		}
		return
	}
	if a != nil {
		a.drainPosted()
	}
})

var reclaimRunLoopPerformCallback = purego.NewCallback(func(info uintptr) {
	defer func() {
		if r := recover(); r != nil {
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return
	}
	if a := testRunLoopApp.Load(); a != nil {
		a.drainReclaimSafepoint()
		return
	}
	if a := theApp; a != nil {
		a.drainReclaimSafepoint()
	}
})

func (a *app) didFinishLaunching() {
	a.launched = true
	activateApp(a.nsApp)
	if r := a.ready; r != nil {
		a.ready = nil
		r()
	}
}

// SetAppHandler implements platform.Platform.
func (a *app) SetAppHandler(h platform.AppHandler) {
	assertMain("SetAppHandler")
	a.appHandler = h
}

// SetIdentity implements platform.IdentityPlatform.
func (a *app) SetIdentity(id platform.AppIdentity) {
	assertMain("SetIdentity")
	a.identity = id
}

// SetActivationHandler implements platform.ActivationPlatform.
func (a *app) SetActivationHandler(fn func(platform.ActivationPayload)) {
	assertMain("SetActivationHandler")
	a.activationHandler = fn
	if fn != nil {
		installNotificationDelegateAtLaunch()
	}
}

// HasBundleIdentity reports whether the process runs inside a macOS .app
// bundle with an Info.plist CFBundleIdentifier.
func HasBundleIdentity() bool {
	if err := loadRuntime(); err != nil {
		return false
	}
	bundle := send(class("NSBundle"), "mainBundle")
	if bundle == 0 {
		return false
	}
	return send(bundle, "bundleIdentifier") != 0
}

func activateApp(nsApp objc.ID) {
	if testProhibitActivation.Load() {
		return
	}
	send(nsApp, "activateIgnoringOtherApps:", true)
}

// systemTermination reports whether the pending terminate request comes from
// logout, restart or shutdown: those quit Apple events carry a reason
// attribute (keyReason, 'why?'); a user quit has none.
func systemTermination() bool {
	ev := send(send(class("NSAppleEventManager"), "sharedAppleEventManager"), "currentAppleEvent")
	if ev == 0 {
		return false
	}
	const keyReason = uint32('w')<<24 | uint32('h')<<16 | uint32('y')<<8 | uint32('?')
	return send(ev, "attributeDescriptorForKeyword:", keyReason) != 0
}

// MotionMode implements platform.Platform from the "Reduce motion" setting.
func (a *app) MotionMode(forceReduction bool) platform.MotionMode {
	assertMain("MotionMode")
	if forceReduction || sendBool(send(class("NSWorkspace"), "sharedWorkspace"), "accessibilityDisplayShouldReduceMotion") {
		return platform.MotionWithoutMovement
	}
	return platform.MotionFull
}

const (
	panelStateOpen      int32 = 0
	panelStateCanceling int32 = 1
	panelStateDone      int32 = 2
)

type filePanelSlot struct {
	panel         objc.ID
	state         atomic.Int32
	deferCancel   atomic.Bool
	cancel        func(deferCallback bool)
	deliverCancel func()
}

func (a *app) activeFilePanel(parentID objc.ID) objc.ID {
	if a == nil || a.filePanels == nil {
		return 0
	}
	if slot := a.filePanels[parentID]; slot != nil {
		return slot.panel
	}
	return 0
}

func (a *app) hasConflictingFilePanel(ownerID objc.ID) bool {
	if a == nil || len(a.filePanels) == 0 {
		return false
	}
	if ownerID == 0 || a.filePanels[0] != nil {
		return true
	}
	return a.filePanels[ownerID] != nil
}

func (a *app) trackPendingFilePanelCancel(slot *filePanelSlot) {
	if a == nil || slot == nil || slices.Contains(a.pendingFilePanelCancels, slot) {
		return
	}
	a.pendingFilePanelCancels = append(a.pendingFilePanelCancels, slot)
}

func (a *app) flushPendingFilePanelCancel(slot *filePanelSlot) {
	if a == nil || slot == nil {
		return
	}
	if idx := slices.Index(a.pendingFilePanelCancels, slot); idx >= 0 {
		a.pendingFilePanelCancels = slices.Delete(a.pendingFilePanelCancels, idx, idx+1)
	}
	if slot.deliverCancel != nil {
		slot.deliverCancel()
	}
}

func (a *app) drainPendingFilePanelCancels() {
	if a == nil || len(a.pendingFilePanelCancels) == 0 {
		return
	}
	a.enterCallback()
	defer a.leaveCallback()
	for len(a.pendingFilePanelCancels) > 0 {
		if a.ffiTripped() {
			return
		}
		slot := a.pendingFilePanelCancels[0]
		a.pendingFilePanelCancels[0] = nil
		a.pendingFilePanelCancels = a.pendingFilePanelCancels[1:]
		if len(a.pendingFilePanelCancels) == 0 {
			a.pendingFilePanelCancels = nil
		}
		if slot != nil && slot.deliverCancel != nil {
			slot.deliverCancel()
		}
	}
}

func (a *app) resolveFilePanelParent(parent platform.Window) (ownerID, sheetParentID objc.ID, err error) {
	if parent == nil {
		return 0, 0, nil
	}
	pw, ok := parent.(*window)
	if !ok || pw == nil || pw.app != a || pw.closed || pw.destroyed || pw.nsWindow == 0 || pw.panel != nil {
		return 0, 0, errors.New("darwin: invalid or closed parent window")
	}
	if pw.hidden || pw.isUnattachedOrEndingSheet() {
		return pw.nsWindow, 0, nil
	}
	return pw.nsWindow, pw.nsWindow, nil
}

func (a *app) cancelFilePanelForWindow(w *window) {
	if a == nil || w == nil || w.nsWindow == 0 || len(a.filePanels) == 0 {
		return
	}
	if slot := a.filePanels[w.nsWindow]; slot != nil && slot.cancel != nil {
		slot.cancel(true)
	}
}

func (a *app) cancelAllFilePanels() {
	if a == nil || len(a.filePanels) == 0 {
		return
	}
	a.enterCallback()
	defer a.leaveCallback()
	for _, slot := range maps.Clone(a.filePanels) {
		if a.ffiTripped() {
			return
		}
		if slot != nil && slot.cancel != nil {
			slot.cancel(false)
		}
	}
}

func (a *app) beginNativeFilePanel(
	ctx context.Context,
	parent platform.Window,
	appearance platform.WindowAppearance,
	createPanel func() objc.ID,
	unavailableErr error,
	onOK func(panel objc.ID, response int64),
	onCancel func(),
	onErr func(error),
) {
	var doneOnce sync.Once
	deliverOK := func(panel objc.ID, response int64) {
		if onOK != nil {
			doneOnce.Do(func() { onOK(panel, response) })
		}
	}
	deliverCancel := func() {
		if onCancel != nil {
			doneOnce.Do(onCancel)
		}
	}
	deliverErr := func(err error) {
		if onErr != nil {
			doneOnce.Do(func() { onErr(err) })
		}
	}

	if a.shuttingDown || !a.running {
		deliverCancel()
		return
	}
	if ctx != nil && ctx.Err() != nil {
		a.Post(deliverCancel)
		return
	}
	ownerID, sheetParentID, err := a.resolveFilePanelParent(parent)
	if err != nil {
		a.Post(func() { deliverErr(err) })
		return
	}
	if a.hasConflictingFilePanel(ownerID) {
		a.Post(func() { deliverErr(errFilePanelShown) })
		return
	}
	withPool(func() {
		panel := createPanel()
		if panel == 0 {
			a.Post(func() { deliverErr(unavailableErr) })
			return
		}
		send(panel, "retain")
		var releaseOnce sync.Once
		if a.filePanels == nil {
			a.filePanels = make(map[objc.ID]*filePanelSlot)
		}
		slot := &filePanelSlot{panel: panel, deliverCancel: deliverCancel}
		a.filePanels[ownerID] = slot

		var stopAfter func() bool
		cancelNow := func(deferCallback bool) {
			if deferCallback {
				slot.deferCancel.Store(true)
			}
			if slot.state.CompareAndSwap(panelStateOpen, panelStateCanceling) {
				if stopAfter != nil {
					stopAfter()
				}
				withPool(func() {
					send(panel, "cancel:", objc.ID(0))
					if a.ffiTripped() {
						return
					}
					if sheetParentID != 0 && slot.state.Load() == panelStateCanceling && send(panel, "sheetParent") == sheetParentID {
						send(sheetParentID, "endSheet:", panel)
					}
				})
			}
			if a.ffiTripped() {
				return
			}
			if (!a.running || a.shuttingDown) && slot.state.CompareAndSwap(panelStateCanceling, panelStateDone) {
				if a.filePanels != nil && a.filePanels[ownerID] == slot {
					delete(a.filePanels, ownerID)
				}
				deliverCancel()
			}
		}
		slot.cancel = cancelNow
		if ctx != nil && ctx.Done() != nil {
			stopAfter = context.AfterFunc(ctx, func() {
				a.Post(func() { cancelNow(false) })
			})
		}

		// The panel copies the block; the Go closure lives in purego's block
		// table until AppKit releases it.
		block := newGuardedBlock(func(_ objc.Block, response int64) {
			a.enterCallback()
			defer a.leaveCallback()
			if stopAfter != nil {
				stopAfter()
			}
			if a.filePanels != nil && a.filePanels[ownerID] == slot {
				delete(a.filePanels, ownerID)
			}
			// AppKit may still use the panel after the handler returns;
			// drop our reference when the current pool drains.
			releaseOnce.Do(func() {
				send(panel, "autorelease")
			})
			if sheetParentID != 0 && a.running && !a.shuttingDown {
				a.Post(func() {
					for _, w := range a.windows {
						if w != nil && w.nsWindow == sheetParentID && !w.closed && !w.destroyed && !w.hidden && !w.isFullScreenTransition() {
							w.reconcileChildAttachments()
							break
						}
					}
				})
			}
			if runCancel, runOK := resolveFilePanelCompletionState(ctx, &slot.state); runCancel {
				if slot.deferCancel.Load() && a.running && !a.shuttingDown {
					a.trackPendingFilePanelCancel(slot)
					a.Post(func() { a.flushPendingFilePanelCancel(slot) })
				} else {
					deliverCancel()
				}
				return
			} else if !runOK {
				return
			}
			deliverOK(panel, response)
		})
		setWindowAppearance(panel, appearance)
		if sheetParentID != 0 {
			send(panel, "beginSheetModalForWindow:completionHandler:", sheetParentID, block)
		} else {
			send(panel, "beginWithCompletionHandler:", block)
		}
		block.Release()
	})
}

func resolveFilePanelCompletionState(ctx context.Context, state *atomic.Int32) (runCancel, runOK bool) {
	prev := state.Swap(panelStateDone)
	if prev == panelStateDone {
		return false, false
	}
	if prev == panelStateCanceling || (ctx != nil && ctx.Err() != nil) {
		return true, false
	}
	return false, true
}

// OpenFiles shows a non-blocking NSOpenPanel; done runs on the UI thread.
func (a *app) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func(paths []string, err error)) {
	assertMain("OpenFiles")
	a.beginNativeFilePanel(
		ctx,
		opts.Parent,
		opts.Appearance,
		func() objc.ID {
			panel := send(class("NSOpenPanel"), "openPanel")
			if panel == 0 {
				return 0
			}
			send(panel, "setCanChooseFiles:", !opts.Directories)
			send(panel, "setCanChooseDirectories:", opts.Directories)
			send(panel, "setAllowsMultipleSelection:", opts.Multiple)
			send(panel, "setResolvesAliases:", true)
			if opts.Title != "" {
				send(panel, "setTitle:", nsString(opts.Title))
				send(panel, "setMessage:", nsString(opts.Title))
			}
			if len(opts.AllowedSuffixes) > 0 && !opts.Directories {
				setAllowedSuffixes(panel, opts.AllowedSuffixes)
			}
			return panel
		},
		errors.New("darwin: NSOpenPanel unavailable"),
		func(panel objc.ID, response int64) {
			var paths []string
			if response == 1 { // NSModalResponseOK
				urls := send(panel, "URLs")
				n := int(send(urls, "count"))
				for i := 0; i < n; i++ {
					if p := goString(send(send(urls, "objectAtIndex:", uint64(i)), "path")); p != "" {
						paths = append(paths, p)
					}
				}
			}
			if done != nil {
				done(paths, nil)
			}
		},
		func() {
			if done != nil {
				done(nil, platform.ErrCanceled)
			}
		},
		func(err error) {
			if done != nil {
				done(nil, err)
			}
		},
	)
}

var errFilePanelShown = fmt.Errorf("darwin: a file panel is already shown: %w", platform.ErrUnavailable)

// SaveFile shows an NSSavePanel without blocking. The panel confirms
// replacing an existing file and, with suffixes, appends the first one to
// a name without one.
func (a *app) SaveFile(ctx context.Context, opts platform.SaveOptions, done func(path string, err error)) {
	assertMain("SaveFile")
	a.beginNativeFilePanel(
		ctx,
		opts.Parent,
		opts.Appearance,
		func() objc.ID {
			panel := send(class("NSSavePanel"), "savePanel")
			if panel == 0 {
				return 0
			}
			send(panel, "setCanCreateDirectories:", true)
			if opts.Title != "" {
				send(panel, "setTitle:", nsString(opts.Title))
				send(panel, "setMessage:", nsString(opts.Title))
			}
			if opts.Directory != "" {
				send(panel, "setDirectoryURL:", send(class("NSURL"), "fileURLWithPath:isDirectory:", nsString(opts.Directory), true))
			}
			if len(opts.AllowedSuffixes) > 0 {
				setAllowedSuffixes(panel, opts.AllowedSuffixes)
			}
			// After the allowed types, which may change the name's extension.
			if opts.Name != "" {
				send(panel, "setNameFieldStringValue:", nsString(opts.Name))
			}
			return panel
		},
		errors.New("darwin: NSSavePanel unavailable"),
		func(panel objc.ID, response int64) {
			path := ""
			if response == 1 { // NSModalResponseOK
				path = goString(send(send(panel, "URL"), "path"))
			}
			if done != nil {
				done(path, nil)
			}
		},
		func() {
			if done != nil {
				done("", platform.ErrCanceled)
			}
		},
		func(err error) {
			if done != nil {
				done("", err)
			}
		},
	)
}

func setAllowedSuffixes(panel objc.ID, suffixes []string) {
	types := send(class("NSMutableArray"), "array")
	for _, s := range suffixes {
		ext := s
		for len(ext) > 0 && ext[0] == '.' {
			ext = ext[1:]
		}
		if ext == "" {
			continue
		}
		if hasUTType {
			if t := send(class("UTType"), "typeWithFilenameExtension:", nsString(ext)); t != 0 {
				send(types, "addObject:", t)
			}
		} else {
			send(types, "addObject:", nsString(ext))
		}
	}
	if send(types, "count") == 0 {
		return
	}
	if hasUTType {
		send(panel, "setAllowedContentTypes:", types)
	} else {
		send(panel, "setAllowedFileTypes:", types)
	}
}

// NewWindow creates and shows a window.
func (a *app) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	assertMain("NewWindow")
	if h == nil {
		return nil, errors.New("darwin: NewWindow requires a handler")
	}
	if a.shuttingDown {
		return nil, errors.New("darwin: NewWindow called during shutdown")
	}
	var w *window
	var err error
	withPool(func() { w, err = newWindow(a, opts, h) })
	if err != nil {
		return nil, err
	}
	return w, nil
}

// DoubleClickInterval returns the interval used by this platform's click counter,
// clamped to [100ms, 2s] and falling back to DefaultDoubleClickInterval if non-positive.
func (*app) DoubleClickInterval() time.Duration {
	d := time.Duration(msgF64(class("NSEvent"), sel("doubleClickInterval")) * float64(time.Second))
	return platform.ClampDoubleClickInterval(d)
}
