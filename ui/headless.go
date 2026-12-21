package ui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// HeadlessOptions configure NewHeadless.
type HeadlessOptions struct {
	// LayoutDirection is the window override, as in WindowOptions.
	LayoutDirection     LayoutDirection
	Width, Height       float32 // logical size (default 640x480)
	MinWidth, MinHeight float32 // minimum logical content size; 0 = no minimum
	MaxWidth, MaxHeight float32 // maximum logical content size; 0 = no maximum
	Geometry            WindowGeometry
	Scale               float32 // physical pixels per logical pixel (default 1)
	SystemFonts         bool    // use platform fonts instead of the bundled Go fonts
	// ManualClock freezes the frame clock; animations then advance only
	// through Advance. Without it, animations complete instantly.
	ManualClock bool
	// Title, OnGeometryChange, OnActiveChange, OnCloseRequest and OnClosed
	// are the WindowOptions fields of the same names (see RequestClose); so is Hidden.
	Title            string
	OnGeometryChange func(cx *Cx)
	OnActiveChange   func(cx *Cx)
	OnCloseRequest   func(cx *Cx) bool
	OnClosed         func()
	Hidden           bool

	// TitleBar and PlaceWindowControls are the WindowOptions fields of
	// the same names.
	TitleBar            TitleBarStyle
	PlaceWindowControls bool
	// TitleBarArea is the platform report for an overlay window. An
	// empty area simulates fallback to the standard title bar.
	TitleBarArea TitleBarArea
	// Identity sets the application identity exposed via App.Identity.
	Identity AppIdentity

	verifyIncremental bool // test-only full-rebuild oracle
	verifyNotify      bool // test-only AMBI_VERIFY_NOTIFY
	titleBar          *headlessTitleBar
	compositedHost    *headlessCompositedWindow
}

// Headless runs a window without a display or GPU: frames are built and
// "presented" immediately, so tests and Agents exercise the real input,
// layout, semantics and action paths. A Headless owns a goroutine acting as
// the UI thread; its methods are safe to call from the test goroutine.
type Headless struct {
	*headlessApp
	w *windowRuntime
}

// headlessApp is shared by the Headless values of one application's windows.
type headlessApp struct {
	app       *App
	stop      chan struct{}
	done      chan struct{}
	pumpID    atomic.Uint64
	pumpEntry atomic.Uintptr
	inPump    atomic.Bool
	idle      []chan bool // pump-owned, true if background work has also settled
	mu        sync.Mutex
	errs      []error
	close     sync.Once
}

// Windows returns a Headless for each open window, in opening order (the
// first is the one NewHeadless created). They share the application, its
// UI thread and Errors; use them for windows the app opens with
// App.OpenWindow. Closing any of them stops all.
func (h *Headless) Windows() []*Headless {
	var out []*Headless
	h.do(func() {
		for _, w := range h.app.windows {
			out = append(out, &Headless{headlessApp: h.headlessApp, w: w})
		}
	})
	return out
}

// Window returns the window handle (for code that takes a *Window).
func (h *Headless) Window() *Window { return h.w.handle }

// Active reports whether this is the active window (the last one
// activated with Window.Activate).
func (h *Headless) Active() bool {
	var a bool
	h.do(func() { a = h.w.winActive.value })
	return a
}

// Title returns the window title.
func (h *Headless) Title() string {
	var s string
	h.do(func() { s = h.w.title })
	return s
}

// Visible reports whether the window is open and not hidden (Window.Hide).
func (h *Headless) Visible() bool {
	var v bool
	h.do(func() { v = !h.w.closed && !h.w.hidden })
	return v
}

// RequestQuit asks the application to quit as Cmd-Q would (App.RequestQuit)
// and reports whether it quit; quitting closes every window.
func (h *Headless) RequestQuit() bool {
	var quit bool
	h.do(func() {
		h.app.RequestQuit()
		quit = h.app.quitting
	})
	return quit
}

// Activate delivers an inbound activation event through the application's
// activation pipeline and settles asynchronous handlers.
func (h *Headless) Activate(ev ActivationEvent) bool {
	var handled bool
	h.do(func() { handled = h.app.deliverActivation(ev) })
	h.Settle()
	return handled
}

// Notifications returns a snapshot of currently active headless notifications.
func (h *Headless) Notifications() []Notification {
	var out []Notification
	h.do(func() {
		out = slices.Clone(h.app.headlessNotifications().active)
	})
	return out
}

// ClickNotification simulates the user clicking a headless notification body.
func (h *Headless) ClickNotification(id string) {
	h.TriggerNotificationAction(id, "", "")
}

// TriggerNotificationAction simulates the user clicking an action button (or
// submitting an inline reply) on a headless notification.
func (h *Headless) TriggerNotificationAction(id, actionID, inputText string) {
	h.do(func() {
		st := h.app.headlessNotifications()
		st.active = slices.DeleteFunc(st.active, func(n Notification) bool { return n.ID == id })
		h.app.deliverActivation(ActivationEvent{
			Kind: ActivationNotification,
			Notification: &NotificationResponse{
				ID:        id,
				ActionID:  actionID,
				InputText: inputText,
			},
		})
	})
	h.Settle()
}

// DismissNotificationEvent simulates the user dismissing a headless notification.
func (h *Headless) DismissNotificationEvent(id string) {
	h.do(func() {
		st := h.app.headlessNotifications()
		st.active = slices.DeleteFunc(st.active, func(n Notification) bool { return n.ID == id })
		h.app.deliverActivation(ActivationEvent{
			Kind: ActivationNotification,
			Notification: &NotificationResponse{
				ID:        id,
				Dismissed: true,
			},
		})
	})
	h.Settle()
}

// SetPermissionStatus configures the current status returned by PermissionStatus
// in headless mode.
func (h *Headless) SetPermissionStatus(kind PermissionKind, status PermissionStatus) {
	h.do(func() {
		h.app.headlessNotifications().permStatus[kind] = status
	})
}

// SetPermissionRequestResult configures the status returned and stored when
// RequestPermission is invoked in headless mode.
func (h *Headless) SetPermissionRequestResult(kind PermissionKind, status PermissionStatus) {
	h.do(func() {
		h.app.headlessNotifications().permRequest[kind] = status
	})
}

// PermissionSettingsOpened returns a snapshot of PermissionKinds passed to
// OpenPermissionSettings in headless mode.
func (h *Headless) PermissionSettingsOpened() []PermissionKind {
	var out []PermissionKind
	h.do(func() {
		out = slices.Clone(h.app.headlessNotifications().settingsOpen)
	})
	return out
}

// Announcements returns a snapshot of imperative announcements recorded for
// this headless window by Cx.Announce or Window.Announce.
func (h *Headless) Announcements() []Announcement {
	if h == nil || h.w == nil || h.app == nil {
		return nil
	}
	res := make(chan []Announcement, 1)
	h.do(func() {
		res <- slices.Clone(h.app.headlessAnnouncements[h.w])
	})
	select {
	case out := <-res:
		return out
	default:
		return nil
	}
}

// ClearAnnouncements clears recorded imperative announcements for this
// headless window.
func (h *Headless) ClearAnnouncements() {
	if h == nil || h.w == nil || h.app == nil {
		return
	}
	h.do(func() {
		delete(h.app.headlessAnnouncements, h.w)
	})
}

// NewHeadless creates a headless window showing root and builds its first frame.
func NewHeadless(root View, opts HeadlessOptions) *Headless {
	fonts, err := text.NewFontSystem(text.Options{System: opts.SystemFonts})
	if err != nil {
		panic(err)
	}
	h := &Headless{headlessApp: &headlessApp{
		app:  newApp(nil, fonts),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}}
	h.app.name = "headless"
	h.app.identity = opts.Identity
	if opts.Identity.Name != "" {
		h.app.name = opts.Identity.Name
	}
	h.app.setupDone = true
	h.app.instantHeadless = !opts.ManualClock
	h.app.locale = headlessLocale.clone()
	h.app.autoDirection = directionForLanguages(h.app.locale.Languages)
	if opts.ManualClock {
		t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		h.app.clock = &t
	}
	h.app.onError = func(err error) {
		h.mu.Lock()
		h.errs = append(h.errs, err)
		h.mu.Unlock()
	}
	h.w = h.app.openHeadless(WindowOptions{
		LayoutDirection: opts.LayoutDirection, Title: opts.Title,
		Width: opts.Width, Height: opts.Height,
		MinWidth: opts.MinWidth, MinHeight: opts.MinHeight,
		MaxWidth: opts.MaxWidth, MaxHeight: opts.MaxHeight,
		Geometry:         opts.Geometry,
		OnGeometryChange: opts.OnGeometryChange, OnActiveChange: opts.OnActiveChange,
		OnCloseRequest: opts.OnCloseRequest, OnClosed: opts.OnClosed, Hidden: opts.Hidden,
		TitleBar: opts.TitleBar, PlaceWindowControls: opts.PlaceWindowControls,
	}, root)
	if opts.TitleBar == TitleBarOverlay {
		titleBar := opts.titleBar
		if titleBar == nil {
			titleBar = &headlessTitleBar{}
		}
		titleBar.area = platform.TitleBarArea(opts.TitleBarArea)
		h.w.setTitleBar(titleBar)
	}
	h.w.verifyIncremental = h.w.verifyIncremental || opts.verifyIncremental
	h.w.verifyNotify = h.w.verifyNotify || opts.verifyNotify
	h.w.twins = h.w.twins || h.w.verifyNotify
	if opts.Scale > 0 {
		h.w.scale = opts.Scale
	}
	if opts.compositedHost != nil {
		opts.compositedHost.width, opts.compositedHost.height, opts.compositedHost.scale = h.w.width, h.w.height, h.w.scale
		h.w.plat = opts.compositedHost
	}
	go h.pump()
	h.Settle()
	return h
}

func (a *App) openHeadless(opts WindowOptions, root View) *windowRuntime {
	a.nextWin++
	w := newWindowRuntime(a, fmt.Sprintf("w%d", a.nextWin), opts, root)
	a.windows = append(a.windows, w)
	return w
}

// Callbacks may synchronously close windows or open new ones. Visit the
// windows and tray panels live at the start of the pass, in opening order.
func (h *Headless) eachLiveRuntime(fn func(*windowRuntime)) {
	if len(h.app.windows) == 1 && !h.app.hasLiveTrayPanel() {
		// The pointer alone is the snapshot, even if fn replaces the window.
		w := h.app.windows[0]
		if !w.closed {
			fn(w)
		}
		return
	}
	var windows []*windowRuntime
	h.app.eachRuntime(func(w *windowRuntime) { windows = append(windows, w) })
	for _, w := range windows {
		if !w.closed {
			fn(w)
		}
	}
}

const headlessIdleReuseCap = 16

// doubleClickInterval uses the native platform's current setting, falling back
// to DefaultDoubleClickInterval when unavailable or non-positive.
// pump is the headless UI thread.
func (h *Headless) pump() {
	gid := currentGoroutineID()
	h.pumpID.Store(gid)
	if h.app != nil {
		prevUI := h.app.uiGoroutine.Swap(gid)
		defer h.app.leaveUIThread(prevUI)
	}
	var pc [1]uintptr
	if runtime.Callers(1, pc[:]) == 1 {
		fr, _ := runtime.CallersFrames(pc[:]).Next()
		h.pumpEntry.Store(fr.Entry)
	}
	// Close h.done last (outermost LIFO defer) so external Close() callers wait
	// until all teardown defers (agent sessions, fonts, offscreen, executor) finish.
	defer func() {
		if h.done != nil {
			close(h.done)
		}
	}()
	// Reject late posts and drop unreachable queued callbacks only after
	// h.stop closes so every concurrent h.do() unblocks on <-h.stop.
	defer func() {
		if h.app != nil {
			h.app.mu.Lock()
			h.app.pumpClosed = true
			clear(h.app.queue)
			h.app.queue = nil
			clear(h.app.drainQueue)
			h.app.drainQueue = nil
			h.app.mu.Unlock()
			h.app.modalSync = appModalSyncState{}
		}
	}()
	// Always close h.stop on exit so callers blocked in do() never deadlock if
	// fn calls runtime.Goexit (e.g. t.Fatal) or panics.
	defer h.signalStop()
	defer h.app.closeAgentSessions()
	// Defers run in App.shutdown order: images, icons, calendar, executor, values, offscreen, fonts.
	defer func() {
		if h.app != nil && h.app.fonts != nil && h.app.allExecutorsStopped() {
			h.app.fonts.Close()
			h.app.fonts = nil
		}
	}()
	defer h.app.releaseOffscreen()
	defer func() {
		h.eachLiveRuntime(func(w *windowRuntime) {
			w.retireAllInternal(retireClose)
			w.cancelOwnedFilePanels()
			w.clearToasts()
			w.cancelTasks(nil)
			w.cancelContext()
			w.closed = true
			w.visStates = nil
			w.resetPathDerivedCache()
			w.discardPaths()
			w.clearFrameCallbacks()
			w.dropRefs()
			w.closeValues()
			w.stopDelayWakeTimer()
			w.stopOccludedAnimTimer()
			w.animThrottledPending = false
			w.stopScrollbarTimer()
			w.scrollCommands, w.scrollMotions = nil, nil
			w.scrollbarFlashes = nil
			w.stopOcclusionRetries()
			w.stopSurfaceRetry()
			w.stopFeedbackExpireTimer()
			if frameMetricsEnabled {
				w.metricCloseWindow()
			}
			w.dropPendingInputs()
			w.clearPendingHostIMEs()
			w.discardQueuedPostCommit()
			w.modalGates = 0
			w.clearModalQueue()
			if h.app.modalSync.pendingHeadlessActivate == w {
				h.app.modalSync.pendingHeadlessActivate = nil
			}
			w.clearWaiters()
		})
		h.app.clearSettled()
		h.app.reconcileAnimatedWakes()
		h.app.stopAfterTimers()
	}()
	defer func() {
		if h.app.executor != nil {
			h.app.executor.shutdown(nil)
		}
	}()
	defer h.app.stopCalendarMidnight()
	defer h.app.stopIcons()
	defer h.app.stopImages()
	// Keep inPump true across all teardown defers so a callback run during
	// teardown that calls h.Close() cannot self-deadlock on <-h.done.
	defer h.inPump.Store(true)
	for {
		select {
		case <-h.stop:
			return
		case <-h.app.wake:
		}
		h.inPump.Store(true)
		for {
			h.app.mu.Lock()
			budget := len(h.app.queue) + len(h.app.drainQueue)
			h.app.mu.Unlock()
			for range budget {
				select {
				case <-h.stop:
					return
				default:
				}
				fn, ok := h.app.popPosted()
				if !ok {
					break
				}
				fn()
			}
			select {
			case <-h.stop:
				return
			default:
			}
			busy := h.pumpRuntimePass()
			h.app.mu.Lock()
			empty := len(h.app.queue) == 0 && len(h.app.drainQueue) == 0
			h.app.mu.Unlock()
			if h.app.modalBurstCapped() {
				if !empty {
					h.app.wakePump()
				}
				break
			}
			if !busy && empty {
				break
			}
		}
		h.eachLiveRuntime(func(w *windowRuntime) {
			w.resolveWaiters()
		})
		// Frames and their posts can open windows and start tasks. Sample
		// the current set on the UI thread, after their updates have run.
		settled := !h.app.modalBurstCapped() && !h.app.modalSync.drainPosted
		h.app.eachRuntime(func(w *windowRuntime) {
			if !w.closed && (w.busyTasks() != 0 || w.waiterGated() || w.hasPendingSafeExitWork() || !w.waitersReady(false) || !w.frozenTrayPanel() && !w.stable()) {
				settled = false
			}
		})
		h.app.mu.Lock()
		settled = settled && len(h.app.queue) == 0 && len(h.app.drainQueue) == 0
		h.app.mu.Unlock()
		h.inPump.Store(false)
		for _, c := range h.idle {
			c <- settled
		}
		if cap(h.idle) > headlessIdleReuseCap {
			h.idle = nil
		} else {
			clear(h.idle)
			h.idle = h.idle[:0]
		}
	}
}

func (h *Headless) pumpRuntimePass() bool {
	if h.app.modalBurstCapped() {
		return false
	}
	var scope modalBurstScope
	scope.enter(h.app)
	completed := false
	defer func() {
		scope.exit(completed)
	}()
	busy := false
	h.eachLiveRuntime(func(w *windowRuntime) {
		if h.app.modalBurstCapped() {
			return
		}
		if !w.inInputDispatch() && !w.inFrameBuildOrCommit() && w.hasPendingSafeExitWork() {
			if w.runInputSafeExit() {
				busy = true
			}
			if w.closed || h.app.modalBurstCapped() {
				return
			}
		}
		if !w.frozenTrayPanel() && w.canProduceSyncFrame() && ((w.needsFrame && !w.animBackpressured) || w.app.values.hasPendingDerived()) {
			w.produceFrame(true)
			busy = true
		}
	})
	completed = true
	return busy
}

// do runs fn on the UI thread and waits until the window is idle again.
// After Close it returns without running fn.
func (h *Headless) do(fn func()) {
	select {
	case <-h.stop:
		return
	default:
	}
	done := make(chan bool, 1)
	var run sync.Once
	h.app.post(func() {
		run.Do(func() {
			if fn != nil {
				fn()
			}
			h.idle = append(h.idle, done)
		})
	})
	select {
	case <-done:
	case <-h.stop:
		// Claim a queued call without running it, or wait for an already
		// running callback (including its defers) to finish writing results.
		run.Do(func() {})
	}
}

// Settle waits up to headlessTimeout (10s in default builds) for updates,
// frames, Handle.Go and Cx.Task work, image sources and clipboard images.
// A timeout is recorded in Errors.
func (h *Headless) Settle() {
	// Do not block in do: continuously posted work or new frames can
	// prevent the pump from reaching its idle notification altogether.
	timeout := time.NewTimer(headlessTimeout)
	defer timeout.Stop()
	done := make(chan bool, 1)
	for {
		h.app.post(func() { h.idle = append(h.idle, done) })
		select {
		case <-h.stop:
			return
		case <-timeout.C:
			h.mu.Lock()
			h.errs = append(h.errs, fmt.Errorf("ui: Settle: frames or background work still pending after %v", headlessTimeout))
			h.mu.Unlock()
			return
		case settled := <-done:
			if settled {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func (h *Headless) signalStop() { h.close.Do(func() { close(h.stop) }) }

const headlessCallerStackCap = 64

func (h *Headless) callerInPump() bool {
	if id := h.pumpID.Load(); id != 0 {
		if caller := currentGoroutineID(); caller != 0 {
			return caller == id
		}
	}
	entry := h.pumpEntry.Load()
	if entry == 0 {
		return false
	}
	var buf [headlessCallerStackCap]uintptr
	pcs := buf[:]
	for {
		n := runtime.Callers(1, pcs)
		if n < len(pcs) {
			pcs = pcs[:n]
			break
		}
		pcs = make([]uintptr, len(pcs)*2)
	}
	frames := runtime.CallersFrames(pcs)
	for {
		fr, more := frames.Next()
		if fr.Entry == entry {
			return true
		}
		if !more {
			return false
		}
	}
}

// Close stops the UI goroutine and waits for its teardown to complete when
// called from outside the UI goroutine. It is safe to call more than once;
// other methods do nothing after it.
func (h *Headless) Close() {
	h.signalStop()
	if h.done == nil {
		return
	}
	select {
	case <-h.done:
		return
	default:
	}
	if h.inPump.Load() && h.callerInPump() {
		return
	}
	<-h.done
}

// App returns the headless application (for BindKeys, On, SetTheme...).
// Call its methods from Run, as they must run on the UI thread.
func (h *Headless) App() *App { return h.app }

// Run executes fn on the UI thread and settles.
func (h *Headless) Run(fn func(app *App)) { h.do(func() { fn(h.app) }) }

// Errors returns errors reported by handlers and frame builds so far.
func (h *Headless) Errors() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]error(nil), h.errs...)
}

// Tree returns the presented semantic tree. It is read-only: later trees
// share its unchanged subtrees.
func (h *Headless) Tree() *SemNode {
	var t *SemNode
	h.do(func() {
		if h.w.presented != nil {
			t = h.w.presented.windowSem()
		}
	})
	return t
}

// Find returns the presented semantic node with the full ID, or nil.
func (h *Headless) Find(id string) *SemNode { return h.Tree().Find(id) }

// Rev returns the semantic revision of the presented frame.
func (h *Headless) Rev() uint64 {
	var r uint64
	h.do(func() { r = h.w.semRev })
	return r
}

// Focused returns the full ID of the focused element.
func (h *Headless) Focused() string {
	var f string
	h.do(func() { f = h.w.focus })
	return f
}

// PathRasterizations returns how many Painter path images and coverage
// tiles have been rasterized so far (cache misses), for tests asserting
// that frames which redraw the same geometry, such as hover frames of a
// chart, reuse the cached pixels.
func (h *Headless) PathRasterizations() int {
	var n int
	h.do(func() {
		if h.w.paths != nil {
			n = h.w.paths.rasters
		}
	})
	return n
}

// Renders returns how many times views have been rendered (for caching tests).
func (h *Headless) Renders() int {
	var n int
	h.do(func() { n = h.w.renders })
	return n
}

func (h *Headless) center(id string) (Point, error) {
	var p Point
	var err error
	h.do(func() {
		f := h.w.presented
		if f == nil {
			err = fmt.Errorf("no presented frame")
			return
		}
		n := f.byID.get(id)
		if n == nil {
			err = errors.New(f.noElement(id))
			return
		}
		g := f.window(n)
		vis := g.rect(n.bounds).Intersect(g.clip)
		if vis.Empty() {
			err = fmt.Errorf("element %q is not visible", id)
			return
		}
		p = vis.Center()
		if hit := f.hitTest(p); hit == nil || !f.contains(n, hit) {
			err = fmt.Errorf("element %q is covered at %v", id, p)
		}
	})
	return p, err
}

// Click moves the pointer to the center of the element and clicks it, going
// through hit testing like a real click.
func (h *Headless) Click(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.ClickAt(p.X, p.Y)
	return nil
}

// Hidden windows still commit logical frames. Suppress new moves without
// dropping releases and leaves needed to clean up an existing gesture.
func (h *Headless) sendPointer(e platform.PointerEvent) {
	h.do(func() {
		if e.Phase == platform.PointerMove && h.w.hidden {
			return
		}
		h.w.pointer(e)
	})
}

// ClickAt clicks at a window position.
func (h *Headless) ClickAt(x, y float32) {
	h.sendPointer(platform.PointerEvent{Phase: platform.PointerMove, X: x, Y: y})
	h.sendPointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: x, Y: y, Clicks: 1})
	h.sendPointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: x, Y: y, Clicks: 1})
}

// Clipboard returns the (headless) clipboard text.
func (h *Headless) Clipboard() string {
	var s string
	h.do(func() { s, _ = h.app.readClipboard() })
	return s
}

// ClipboardData returns what another program pasting now would get from the
// (headless) clipboard: the text, HTML, URLs, files, custom payloads, decoded
// image (once encoding ends), and whether it was marked Sensitive.
func (h *Headless) ClipboardData() (DataPackage, error) {
	var m memClipboard
	h.do(func() { m = *h.app.memClipboard() })
	pkg := DataPackage{
		Text:      m.text,
		HTML:      m.html,
		URLs:      slices.Clone(m.urls),
		Files:     slices.Clone(m.files),
		Custom:    cloneCustomMap(m.custom),
		Sensitive: m.sensitive,
	}
	data := m.png
	if m.image != nil {
		data = m.image.PNG()
	}
	if data == nil {
		return pkg, nil
	}
	img, err := decodeClipboardImage(data, "image/png")
	pkg.Image = img
	return pkg, err
}

// SetClipboardData puts pkg on the (headless) clipboard as another program
// copying it would: the app no longer owns the clipboard, and its reads
// decode pkg.Image from PNG.
func (h *Headless) SetClipboardData(pkg DataPackage) error {
	if err := validateDataPackage(pkg); err != nil {
		return err
	}
	var data []byte
	if pkg.Image != nil {
		var buf bytes.Buffer
		if err := encodePackagePNG(&buf, pkg.Image); err != nil {
			return err
		}
		data = buf.Bytes()
	}
	urls := slices.Clone(pkg.URLs)
	files := slices.Clone(pkg.Files)
	custom := cloneCustomMap(pkg.Custom)
	h.do(func() {
		m := h.app.memClipboard()
		m.replace()
		m.text, m.hasText = pkg.Text, pkg.Text != ""
		m.html = pkg.HTML
		m.png, m.sensitive = data, pkg.Sensitive
		m.urls, m.files, m.custom = urls, files, custom
	})
	return nil
}

// DoubleClick clicks the element twice in quick succession.
func (h *Headless) DoubleClick(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.ClickAt(p.X, p.Y)
	for _, phase := range []platform.PointerPhase{platform.PointerDown, platform.PointerUp} {
		h.sendPointer(platform.PointerEvent{Phase: phase, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 2})
	}
	return nil
}

// RightClick right-clicks the element's center (opening its OnContextMenu).
func (h *Headless) RightClick(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	for _, phase := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
		h.sendPointer(platform.PointerEvent{Phase: phase, X: p.X, Y: p.Y, Clicks: 1, Button: pointerButtonForPhase(phase, platform.PointerButtonSecondary)})
	}
	return nil
}

// MiddleClick middle-clicks the element's center (closing a tab).
func (h *Headless) MiddleClick(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	for _, phase := range []platform.PointerPhase{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
		h.sendPointer(platform.PointerEvent{Phase: phase, X: p.X, Y: p.Y, Clicks: 1, Button: pointerButtonForPhase(phase, platform.PointerButtonMiddle)})
	}
	return nil
}

// Hover moves the pointer over the element.
func (h *Headless) Hover(id string) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.sendPointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
	return nil
}

// Scroll scrolls at the element's center by dy logical pixels.
func (h *Headless) Scroll(id string, dy float32) error {
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.do(func() {
		if !h.w.hidden {
			h.w.scrollEvent(platform.ScrollEvent{X: p.X, Y: p.Y, DY: dy, Precise: true})
		}
	})
	return nil
}

// Type sends committed text to the focused element, as typing or an IME
// commit would.
func (h *Headless) Type(s string) { h.do(func() { h.w.textInput(s) }) }

// Dispatch dispatches an action from the focused element (or the root), as
// a key binding or menu item would, and returns the handler's error.
func (h *Headless) Dispatch(call ActionCall) error {
	var err error
	h.do(func() { err = h.w.dispatchMenuItem(call) })
	return err
}

// Shift changes the text, leaving the key name unshifted (as in ParseKeystroke).
var headlessShifted = map[KeyName]string{
	"1": "!", "2": "@", "3": "#", "4": "$", "5": "%", "6": "^", "7": "&", "8": "*", "9": "(", "0": ")",
	"-": "_", "=": "+", "[": "{", "]": "}", "\\": "|", ";": ":", "'": "\"", ",": "<", ".": ">", "/": "?", "`": "~",
}

// Press sends a key press such as "enter", "tab", "shift-tab" or "mod-a"
// (see ParseKeystroke). Shifted digits and punctuation use the US layout.
func (h *Headless) Press(keys string) error {
	k, err := ParseKeystroke(keys)
	if err != nil {
		return err
	}
	textOut := ""
	if k.Key == KeySpace && k.Mods&^ModShift == 0 {
		textOut = " "
	} else if _, named := namedKeys[k.Key]; !named && k.Mods&^ModShift == 0 {
		textOut = string(k.Key)
		if k.Mods&ModShift != 0 {
			if shifted, ok := headlessShifted[k.Key]; ok {
				textOut = shifted
			} else {
				textOut = strings.ToUpper(textOut)
			}
		}
	}
	h.do(func() {
		key := platform.KeyEvent{
			Down: true, Key: string(k.Key), Text: textOut, Mods: platform.Modifiers(k.Mods),
			TextInputCandidate: textOut != "",
		}
		if !h.w.key(key) && key.TextInputCandidate {
			h.w.textInput(textOut)
		}
	})
	return nil
}

// Advance moves the manual clock forward, runs the framework timers that
// became due (toasts hiding) and renders the next animation frame (see
// HeadlessOptions.ManualClock). Negative durations are reported in Errors
// and leave the clock and timers unchanged.
func (h *Headless) Advance(d time.Duration) {
	h.do(func() {
		h.advanceLocked(d)
	})
}

func (h *Headless) advanceLocked(d time.Duration) {
	if d < 0 {
		h.app.reportError(fmt.Errorf("ui: Headless.Advance: negative duration %v", d))
		return
	}
	if h.app.clock == nil {
		return
	}
	*h.app.clock = h.app.clock.Add(max(0, d))
	h.runDueTimers()
	var batchBuf [4]frameCallbackBatch
	batches := batchBuf[:0]
	h.eachLiveRuntime(func(w *windowRuntime) {
		if w.frameCallbacks.hasAny() {
			if batch, ok := w.prepareFrameCallbacks(); ok {
				batches = append(batches, batch)
			}
		}
	})
	next := 0
	defer func() {
		for ; next < len(batches); next++ {
			batches[next].finish(false, true, false, 0)
		}
	}()
	for i := range batches {
		next = i + 1
		batches[i].run(false)
	}
	h.eachLiveRuntime(func(w *windowRuntime) {
		if !w.frozenTrayPanel() && (w.animating || w.scrollbarVisualPending) {
			w.stepAnimation()
		}
	})
}

// Like App.runTimers, take one timer at a time in deadline order so
// callbacks can cancel or schedule other timers. The manual clock cannot
// bound a callback that continually schedules itself at the same instant.
func (h *Headless) runDueTimers() {
	a := h.app
	deadline := time.Now().Add(headlessTimeout)
	for len(a.timers) != 0 {
		next := slices.MinFunc(a.timers, func(x, y *appTimer) int { return x.at.Compare(y.at) })
		if next.at.After(*a.clock) {
			return
		}
		select {
		case <-h.stop:
			return
		default:
		}
		if !time.Now().Before(deadline) {
			h.mu.Lock()
			h.errs = append(h.errs, errors.New("ui: Advance: timers still due after 10s"))
			h.mu.Unlock()
			return
		}
		i := slices.Index(a.timers, next)
		a.timers = slices.Delete(a.timers, i, i+1)
		fn := next.fn
		next.fn = nil
		if idleProbeEnabled {
			idleProbeRecordTimerWakeup()
		}
		fn()
	}
}

// Animating reports whether the window is actively driving continuous animation
// frames. It returns false while waiting on a one-shot timer (such as an
// animation Delay or the scrollbar auto-hide idle wait); use Animated.Animating
// to query whether an Animated value is still pending or moving.
func (h *Headless) Animating() bool {
	var a bool
	h.do(func() { a = h.w.animating })
	return a
}

// Focus focuses the element with the full ID.
func (h *Headless) Focus(id string) { h.do(func() { h.w.setFocus(id, true) }) }

// Resize changes the window size (logical pixels) and scale.
func (h *Headless) Resize(width, height, scale float32) {
	h.do(func() {
		(*platformHandler)(h.w).Resized(width, height, scale)
	})
}

// SetWindowState simulates the user or window manager changing the window's
// presentation state (such as clicking the zoom button or Win+Up). Hidden or
// closed windows ignore the call.
func (h *Headless) SetWindowState(state WindowState) {
	h.do(func() {
		if h.w.closed || h.w.hidden || state > WindowStateMinimized {
			return
		}
		h.w.headlessReqs = nil
		h.w.applyWindowState(state)
	})
}

// SetWindowActive simulates a system focus change for the window: true makes
// this window active and deactivates any other active window or tray panel in
// the same application; false deactivates only this window (simulating the
// application moving to the background).
func (h *Headless) SetWindowActive(active bool) {
	h.do(func() {
		if h.w.isClosingOrClosed() {
			return
		}
		if !active {
			if h.app.modalSync.pendingHeadlessActivate == h.w {
				h.app.modalSync.pendingHeadlessActivate = nil
			}
			(*platformHandler)(h.w).FocusChanged(false)
			return
		}
		if h.w.hidden {
			return
		}
		if blocker, ownFP := h.w.modalBlock(); blocker != nil || ownFP {
			if blocker != nil && !blocker.closed && !blocker.hidden && blocker.handle != nil {
				blocker.handle.Activate()
			} else if ownFP {
				if mw, ok := h.w.plat.(platform.ModalWindow); ok {
					mw.ModalAttention()
				}
			}
			return
		}
		h.app.activateHeadlessRuntime(h.w)
	})
}

// Agent returns a client connected to an in-process Agent v2 session.
func (h *Headless) Agent() *agent.Client {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	h.app.serveAgent(sr, sw)
	return agent.NewClient(cr, cw)
}

// FieldText returns the editor state of a text field: text, caret and
// selection anchor byte offsets (for tests).
func (h *Headless) FieldText(id string) (text string, caret, anchor int) {
	h.do(func() {
		if st := h.w.states[id]; st != nil && st.edit != nil {
			text, caret, anchor = st.edit.text, st.edit.caret, st.edit.anchor
		}
	})
	return
}

// rt exposes the runtime to tests in this package.
func (h *Headless) rt() *windowRuntime { return h.w }

// RequestClose asks to close the window as its close button would; it
// reports whether the window closed (WindowOptions.OnCloseRequest may
// refuse).
func (h *Headless) RequestClose() bool {
	closed := false
	h.do(func() {
		if h.w.closed {
			return
		}
		if (*platformHandler)(h.w).CloseRequested() {
			h.w.closeRuntime()
			closed = true
		} else if h.w.closed {
			closed = true
		}
	})
	return closed
}
