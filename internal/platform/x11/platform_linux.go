//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
	"golang.org/x/sys/unix"
)

type atoms struct {
	wmProtocols, wmDeleteWindow, wmChangeState, wmState            uint64
	netWMName, netWMIconName, netActiveWindow                      uint64
	netWMState, netWMStateHidden                                   uint64
	netMaximizedVert, netMaximizedHorz                             uint64
	netWMStateSkipTaskbar, netWMStateSkipPager                     uint64
	netWMStateAbove, netWMStateModal                               uint64
	netWMWindowType, netWMWindowTypeDialog, netWMWindowTypeUtility uint64
	netWorkarea, netCurrentDesktop                                 uint64
	netFullscreen, netSupported, netWMSupport                      uint64
	netWMMoveResize, motifWMHints, gtkWindowMenu                   uint64
	netFrameExtents                                                uint64
	utf8String, text, textPlainUTF8, textHTML, textHTMLUTF8        uint64
	clipboard, targets, incr                                       uint64
	imagePNG, imageBMP, imageJPEG                                  uint64
	passwordHint                                                   uint64    // x-kde-passwordManagerHint
	selection                                                      uint64    // property receiving converted selections
	selectionProps                                                 [8]uint64 // rotating selection properties avoiding late-reply collisions
	xsettings, xsettingsSettings                                   uint64    // _XSETTINGS_S<screen>, _XSETTINGS_SETTINGS
	netWMCMSelection                                               uint64    // _NET_WM_CM_S<screen>
	manager                                                        uint64
	xdnd                                                           xdndAtoms
}

// XC_* cursor font glyphs indexed by platform.Cursor.
var cursorShapes = [...]uint32{
	platform.CursorDefault:  68,  // left_ptr
	platform.CursorPointer:  60,  // hand2
	platform.CursorText:     152, // xterm
	platform.CursorResizeEW: 108, // sb_h_double_arrow
	platform.CursorResizeNS: 116, // sb_v_double_arrow
	platform.CursorGrab:     58,  // hand1 (the cursor font has no open hand)
	platform.CursorGrabbing: 52,  // fleur
}

// platformLifecycle tracks monotonic shutdown progression on plat.
type platformLifecycle uint32

const (
	lifecycleActive platformLifecycle = iota
	lifecycleQuitting
	lifecycleShuttingDown
	lifecycleAbandoning
	lifecycleDead
)

type plat struct {
	x      *xlibAPI
	dpy    uintptr
	fd     int
	root   uint64
	scale  float32
	atoms  atoms
	helper uint64 // unmapped window that owns and receives selections

	// Input method (see im_linux.go).
	im          uintptr
	imPreferred bool           // im is the configured (XMODIFIERS) method, not a fallback
	imReopen    bool           // replace im at the next loop iteration
	imStyle     uint64         // XIMStyle for new input contexts (chooseIMStyle)
	imWatch     bool           // instantiate callback registered
	spot        unsafe.Pointer // C xPoint referenced by XNSpotLocation lists

	cursors          [len(cursorShapes)]uint64
	resizeCursors    [len(resizeDirections)]uint64
	windows          map[uint64]*window
	order            []*window
	held             map[uint32]string // key names by keycode while down (repeat detection, release names)
	detectableRepeat bool
	maxPropBytes     int

	// Clipboard (see clipboard_linux.go).
	clip      clipboard
	clipWaits []clipWait        // image requests waiting for encoding
	clipSends []*incrSend       // INCR transfers in progress
	selSlot   int               // active slot in atoms.selectionProps
	atomNames map[uint64]string // cached XGetAtomName results (capped)

	// XSETTINGS and Portal preferences (see xsettings_linux.go).
	composited                 bool   // _NET_WM_CM_S<screen> has an owner (refreshCompositor)
	cmOwner                    uint64 // that owner, watched for DestroyNotify
	xsettingsOwner             uint64
	titleBarSettings           linuxdesktop.TitleBarSettings
	dark                       bool
	animationsOff              bool
	xsettingsData              x11XSettings
	portalSettings             linuxdesktop.PortalSettings
	appearanceChanged          func()
	scrollbarPreference        platform.ScrollbarPreference
	scrollbarPreferenceChanged func()
	startupFontScale           float32
	prefsChanged               func()
	hasLastPref                bool
	lastPrefSnap               platform.SystemPreferencesSnapshot

	*linuxdesktop.Services
	outbound platform.OutboundBarrier
	identity platform.AppIdentity

	// Shared with Post and Quit, which may run on any goroutine.
	mu                 sync.Mutex
	wakeMu             sync.Mutex // ordered after mu; guards pipeR/pipeW/lifecycleDead for wakeWrite & shutdown
	queue              []func()
	wakePending        bool
	pipeR, pipeW       int
	lifecycle          atomic.Uint32
	renderAbandoned    atomic.Bool
	activeDestroyHolds atomic.Int32

	running         bool
	pipeReadable    bool
	guardUntil      time.Time
	iterations      uint64 // loop iterations, observed by tests
	shutdownHook    func()
	pendingDestroys []*window
	ffi             *platform.FFIGuard

	// Pointer events (xinput_linux.go); nil on the core protocol.
	xi *xInput

	// Refresh rates (randr_linux.go); rr is nil without RandR 1.3.
	rr            *randrAPI
	rrEventBase   int32
	rrMajor       int32
	rrMinor       int32
	crtcs         []crtcRate
	crtcsValid    bool
	watchDisplays func()
	displaysDirty bool

	// Selection ownership notifications (xfixes_linux.go); nil if unavailable.
	xfixes          *xFixesAPI
	xfixesEventBase int32

	// Composited WPE WebView host manager (lazy, see webview_linux.go).
	wpe *linuxwpe.Manager
}

var _ platform.ShutdownSafety = (*plat)(nil)
var _ platform.ShutdownCoordinator = (*plat)(nil)
var _ platform.FatalMessageBox = (*plat)(nil)
var _ platform.DisplayManager = (*plat)(nil)

// MarkRenderThreadAbandoned implements platform.ShutdownSafety.
func (p *plat) MarkRenderThreadAbandoned() {
	p.renderAbandoned.Store(true)
}

// SetShutdownHook implements platform.ShutdownCoordinator.
func (p *plat) SetShutdownHook(fn func()) {
	p.shutdownHook = fn
}

// FlushPendingDestroys implements platform.ShutdownCoordinator.
// While the event loop is running, it defers reclamation to the next top-level
// posted safepoint instead of destroying windows synchronously inside an active
// callback stack.
func (p *plat) FlushPendingDestroys() {
	if p == nil || p.isDead() {
		return
	}
	if p.running {
		if len(p.pendingDestroys) > 0 {
			p.Post(p.flushPendingDestroys)
		}
		return
	}
	p.flushPendingDestroys()
}

func (p *plat) flushPendingDestroys() {
	if p == nil || p.ffiTripped() || p.isDead() {
		return
	}
	for _, w := range slices.Clone(p.pendingDestroys) {
		if p.ffiTripped() {
			return
		}
		if w != nil {
			w.finishDestroy()
		}
	}
}

func (p *plat) trackPendingDestroy(w *window) {
	if p == nil || w == nil || w.destroyed || slices.Contains(p.pendingDestroys, w) {
		return
	}
	p.pendingDestroys = append(p.pendingDestroys, w)
}

func (p *plat) untrackPendingDestroy(w *window) {
	if p == nil || w == nil || len(p.pendingDestroys) == 0 {
		return
	}
	p.pendingDestroys = slices.DeleteFunc(p.pendingDestroys, func(o *window) bool { return o == w })
}

// New opens the X display named by $DISPLAY. The returned platform must be
// driven by Run; Run closes the display when it returns.
func New() (platform.Platform, error) {
	return newPlatform(loadXInput)
}

func newPlatform(loadXI func() *xiAPI) (platform.Platform, error) {
	x, err := loadXlib()
	if err != nil {
		return nil, err
	}
	dpy := x.openDisplay(0)
	if dpy == 0 {
		return nil, fmt.Errorf("x11: cannot open display %q", os.Getenv("DISPLAY"))
	}
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		x.closeDisplay(dpy)
		return nil, fmt.Errorf("x11: wake pipe: %w", err)
	}
	p := &plat{
		x: x, dpy: dpy, pipeR: fds[0], pipeW: fds[1],
		windows: make(map[uint64]*window),
		held:    make(map[uint32]string),
	}
	p.Services = linuxdesktop.New("x11", p.Post)
	p.Services.ResolveParentWindow = p.resolvePortalParentWindow
	p.fd = int(x.connectionNumber(dpy))
	screen := x.defaultScreen(dpy)
	p.root = x.rootWindow(dpy, screen)
	resScale, resDPI, hasResDPI := scaleAndDPIFromResources(x.resourceManagerString(dpy))
	p.scale = resScale
	p.startupFontScale = 1
	p.internAtoms(screen)
	attrs := xSetWindowAttributes{EventMask: maskPropertyChange}
	p.helper = x.createWindow(dpy, p.root, -10, -10, 1, 1, 0, 0, classInputOnly, 0, cwEventMask, &attrs)
	var supported int32
	p.detectableRepeat = x.detectableAutoRepeat(dpy, 1, &supported) != 0 && supported != 0
	words := x.extendedMaxRequestSize(dpy)
	if words == 0 {
		words = x.maxRequestSize(dpy)
	}
	p.maxPropBytes = int(words)*4 - 1024
	p.startIM()
	p.watchXSettings(resDPI, hasResDPI)
	p.initXFixes()
	p.refreshCompositor()
	p.initRandR()
	p.initXInput(loadXI())
	p.Services.WatchATSPI(func(bool) { p.notifyPrefsChanged() })
	p.Services.StartPortal(p.applyPortalSettings)
	x.flush(dpy)
	return p, nil
}

func (p *plat) internAtoms(screen int32) {
	in := func(name string) uint64 { return p.x.internAtom(p.dpy, name, 0) }
	p.atoms = atoms{
		wmProtocols:            in("WM_PROTOCOLS"),
		wmDeleteWindow:         in("WM_DELETE_WINDOW"),
		wmChangeState:          in("WM_CHANGE_STATE"),
		wmState:                in("WM_STATE"),
		netWMName:              in("_NET_WM_NAME"),
		netActiveWindow:        in("_NET_ACTIVE_WINDOW"),
		netWMIconName:          in("_NET_WM_ICON_NAME"),
		netWMState:             in("_NET_WM_STATE"),
		netWMStateHidden:       in("_NET_WM_STATE_HIDDEN"),
		netWMStateSkipTaskbar:  in("_NET_WM_STATE_SKIP_TASKBAR"),
		netWMStateSkipPager:    in("_NET_WM_STATE_SKIP_PAGER"),
		netWMStateAbove:        in("_NET_WM_STATE_ABOVE"),
		netWMStateModal:        in("_NET_WM_STATE_MODAL"),
		netWMWindowType:        in("_NET_WM_WINDOW_TYPE"),
		netWMWindowTypeDialog:  in("_NET_WM_WINDOW_TYPE_DIALOG"),
		netWMWindowTypeUtility: in("_NET_WM_WINDOW_TYPE_UTILITY"),
		netWorkarea:            in("_NET_WORKAREA"),
		netCurrentDesktop:      in("_NET_CURRENT_DESKTOP"),
		netFullscreen:          in("_NET_WM_STATE_FULLSCREEN"),
		netSupported:           in("_NET_SUPPORTED"),
		netWMSupport:           in("_NET_SUPPORTING_WM_CHECK"),
		netWMMoveResize:        in("_NET_WM_MOVERESIZE"),
		motifWMHints:           in("_MOTIF_WM_HINTS"),
		gtkWindowMenu:          in("_GTK_SHOW_WINDOW_MENU"),
		netFrameExtents:        in("_NET_FRAME_EXTENTS"),
		netMaximizedVert:       in("_NET_WM_STATE_MAXIMIZED_VERT"),
		netMaximizedHorz:       in("_NET_WM_STATE_MAXIMIZED_HORZ"),
		utf8String:             in("UTF8_STRING"),
		text:                   in("TEXT"),
		textPlainUTF8:          in("text/plain;charset=utf-8"),
		textHTML:               in("text/html"),
		textHTMLUTF8:           in("text/html;charset=utf-8"),
		clipboard:              in("CLIPBOARD"),
		targets:                in("TARGETS"),
		incr:                   in("INCR"),
		imagePNG:               in("image/png"),
		imageBMP:               in("image/bmp"),
		imageJPEG:              in("image/jpeg"),
		passwordHint:           in("x-kde-passwordManagerHint"),
		selection:              in("_AMBI_SELECTION"),
		xsettings:              in(fmt.Sprintf("_XSETTINGS_S%d", screen)),
		xsettingsSettings:      in("_XSETTINGS_SETTINGS"),
		netWMCMSelection:       in(fmt.Sprintf("_NET_WM_CM_S%d", screen)),
		manager:                in("MANAGER"),
		xdnd: xdndAtoms{
			xdndAware:         in("XdndAware"),
			xdndSelection:     in("XdndSelection"),
			xdndEnter:         in("XdndEnter"),
			xdndPosition:      in("XdndPosition"),
			xdndLeave:         in("XdndLeave"),
			xdndDrop:          in("XdndDrop"),
			xdndStatus:        in("XdndStatus"),
			xdndFinished:      in("XdndFinished"),
			xdndActionCopy:    in("XdndActionCopy"),
			xdndActionMove:    in("XdndActionMove"),
			xdndActionLink:    in("XdndActionLink"),
			xdndActionAsk:     in("XdndActionAsk"),
			xdndActionPrivate: in("XdndActionPrivate"),
			xdndTypeList:      in("XdndTypeList"),
			textURIList:       in("text/uri-list"),
			gnomeCopiedFiles:  in("x-special/gnome-copied-files"),
			utf8String:        in("UTF8_STRING"),
			textPlainUTF8:     in("text/plain;charset=utf-8"),
			textPlain:         in("text/plain"),
			textHTML:          in("text/html"),
			textHTMLUTF8:      in("text/html;charset=utf-8"),
			imagePNG:          in("image/png"),
			imageBMP:          in("image/bmp"),
			imageJPEG:         in("image/jpeg"),
		},
	}
	p.atoms.selectionProps[0] = p.atoms.selection
	for i := 1; i < len(p.atoms.selectionProps); i++ {
		p.atoms.selectionProps[i] = in(fmt.Sprintf("_AMBI_SELECTION_%d", i))
	}
}

// Run implements platform.Platform.
func (p *plat) Run(ready func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if p.running || p.isDead() {
		return errors.New("x11: Run called more than once")
	}
	p.running = true
	g := platform.NewFFIGuard(p.abortFromFFI)
	p.ffi = g
	platform.BeginActiveFFIGuard(g)
	stopSIGTERM := p.handleSIGTERM()
	// Runs after shutdown: a SIGTERM during it belongs to the same quit.
	defer stopSIGTERM()
	defer func() {
		p.running = false
		if g.Tripped() {
			p.minimalTeardownOnFatal()
			g.RethrowIfFatal()
			return
		}
		p.shutdown()
		if g.Tripped() {
			p.minimalTeardownOnFatal()
			g.RethrowIfFatal()
			return
		}
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		if g.Tripped() {
			g.RethrowIfFatal()
		}
	}()
	if ready != nil {
		ready()
	}
	for !p.isQuitting() && !g.Tripped() {
		p.iterate()
	}
	if g.Tripped() {
		return nil
	}
	p.running = false
	if hook := p.shutdownHook; hook != nil {
		p.shutdownHook = nil
		hook()
		if g.Tripped() {
			return nil
		}
	}
	return nil
}

func (p *plat) ffiTripped() bool {
	return p != nil && p.ffi != nil && p.ffi.Tripped()
}

func (p *plat) abortFromFFI() {
	p.advanceLifecycle(lifecycleQuitting)
	p.outbound.Abort()
	p.wakeWrite()
}

func (p *plat) minimalTeardownOnFatal() {
	p.running = false
	p.advanceLifecycle(lifecycleAbandoning)
	p.outbound.Abort()
	p.mu.Lock()
	p.wakeMu.Lock()
	p.advanceLifecycle(lifecycleDead)
	p.queue = nil
	p.wakeMu.Unlock()
	p.mu.Unlock()
}

// handleSIGTERM makes the first SIGTERM end the application on the UI
// thread (terminate). Notification stops at once, so a later SIGTERM gets
// the default action (unless the program handles SIGTERM itself) and kills
// a process that hangs while quitting. The returned function stops the
// handling and waits for its goroutine.
func (p *plat) handleSIGTERM() (stop func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-sig:
			signal.Stop(sig)
			p.Post(p.terminate) // dropped after shutdown
		case <-done:
		}
	}()
	return func() {
		signal.Stop(sig)
		close(done)
		<-exited
	}
}

// terminate ends the application for SIGTERM: AppHandler.Terminate, which
// finishes the application's work, then Quit, as the system ends the
// application whatever the handler does.
func (p *plat) terminate() {
	if p.AppHandler != nil {
		p.AppHandler.Terminate()
	}
	p.Quit()
}

// iterate runs posted functions, dispatches queued X events, delivers due
// frames and then blocks until the connection or the wake pipe is readable
// or the next frame is due.
func (p *plat) iterate() {
	p.iterations++
	p.runPosted()
	if p.isQuitting() || p.ffiTripped() {
		return
	}
	p.pumpEvents()
	if p.isQuitting() || p.ffiTripped() {
		return
	}
	now := time.Now()
	for _, w := range slices.Clone(p.order) {
		if !w.closed {
			w.expireTimeouts(now)
			if p.ffiTripped() {
				return
			}
		}
	}
	if p.xi != nil && !p.xi.gesture.deadline.IsZero() && !now.Before(p.xi.gesture.deadline) {
		p.xi.gesture.end()
		if p.isQuitting() || p.ffiTripped() {
			return
		}
	}
	if p.imReopen {
		p.reopenIM()
		if p.ffiTripped() {
			return
		}
	}
	p.syncIM()
	if p.ffiTripped() {
		return
	}
	if now := time.Now(); p.frameDue(now) {
		p.deliverFrames(now)
		if p.isQuitting() || p.ffiTripped() {
			return
		}
		p.syncIM() // what the frames changed, unless events arrived meanwhile
		if p.ffiTripped() {
			return
		}
	}
	// Compositions changed inside Xlib calls made by handlers (XmbResetIC).
	p.deliverPreedit()
	if p.ffiTripped() {
		return
	}
	// XPending also flushes requests issued by handlers.
	if p.x.pending(p.dpy) > 0 || p.hasPosted() {
		return
	}
	now = time.Now()
	next, wanted := p.nextFrame()
	d := loopTimeout(now, wanted, next, p.guardUntil)
	if t := p.expireIncr(now); t >= 0 && (d < 0 || t < d) {
		d = t
	}
	if p.xi != nil && !p.xi.gesture.deadline.IsZero() {
		if t := max(p.xi.gesture.deadline.Sub(now), 0); d < 0 || t < d {
			d = t
		}
	}
	for _, w := range p.order {
		if w.closed {
			continue
		}
		if due := w.nextTimeout(now); !due.IsZero() {
			if t := max(due.Sub(now), 0); d < 0 || t < d {
				d = t
			}
		}
	}
	p.wait(d)
}

func (p *plat) pumpEvents() {
	var ev xEvent
	// Drain Xlib's queue, not just the events counted up front: the input
	// method puts events back into it while they are filtered, and those
	// must pass XFilterEvent before the next blocking input method request
	// (see syncIM). Handlers may remove queued events (clipboard waits), so
	// the queue is checked before every XNextEvent.
	p.x.pending(p.dpy)
	for !p.isQuitting() && !p.ffiTripped() && p.x.eventsQueued(p.dpy, queuedAlready) > 0 {
		p.x.nextEvent(p.dpy, &ev)
		p.dispatch(&ev)
		if p.ffiTripped() {
			return
		}
	}
	if p.ffiTripped() {
		return
	}
	// Interactive resizes produce bursts of ConfigureNotify; report the
	// final size once per batch.
	now := time.Now()
	for _, w := range slices.Clone(p.order) {
		if w.closed {
			continue
		}
		if w.resizePending && (w.panel == nil || !w.hidden) {
			w.resizePending = false
			if w.panel == nil && !w.hidden && w.isMapped() {
				if w.state == platform.WindowStateNormal {
					w.refreshWMState()
				}
				switch {
				case w.state != platform.WindowStateNormal || w.stateTransitionActive():
					w.normalCandidate = x11NormalCandidate{}
				case w.pendingResize.target != (x11Size{}) && w.currentSize == w.pendingResize.target:
					w.pendingResize = x11PendingResize{}
					w.normalCandidate = x11NormalCandidate{}
					w.normalGeom = w.currentSize
					w.reconcileHints()
				case w.pendingResize.target == (x11Size{}) && !w.stateTransitionActive():
					w.normalCandidate = x11NormalCandidate{
						size:       w.currentSize,
						generation: w.mapping.generation,
						deadline:   now.Add(x11NormalCandidateGrace),
						active:     true,
					}
				}
			}
			if w.panel == nil && !w.hidden && w.isMapped() && w.state == platform.WindowStateNormal &&
				!w.stateTransitionActive() && w.pendingResize.target == (x11Size{}) && !w.normalCandidate.active {
				w.refreshPlacement(false)
			}
			lw, lh, s := w.Size()
			w.h.Resized(lw, lh, s)
			if p.ffiTripped() {
				return
			}
		}
		movePending := w.placement.movePending
		syncDisplay := w.displaySyncPending
		if (movePending || syncDisplay) && w.isLiveRegularWindow() && !w.hidden && w.isMapped() {
			w.placement.movePending = false
			w.displaySyncPending = false
			if movePending {
				w.refreshPlacement(true)
			}
			if !p.displaysDirty {
				w.refreshDisplayOwnership(p.Displays(), true)
			}
		}
		w.maybeFlushPendingMappingState()
	}
	p.flushDisplayChanges()
}

func (p *plat) dispatch(ev *xEvent) {
	if ev.any().Type == evGeneric {
		p.dispatchXInput(ev)
		return
	}
	if p.bypassIM(ev) {
		if w := p.windows[ev.any().Window]; w != nil {
			w.handle(ev)
		}
		return
	}
	var consumed bool
	if w := p.windows[ev.any().Window]; w != nil {
		w.withIMEOp(w.textSession, w.textTargetRev, w.currentIMEOpMute(), func() {
			consumed = p.x.filterEvent(ev, 0) != 0
		})
	} else {
		consumed = p.x.filterEvent(ev, 0) != 0
	}
	if p.ffiTripped() {
		return
	}
	p.deliverPreedit() // preedit callbacks run inside XFilterEvent
	if consumed {
		return // consumed by the input method
	}
	a := ev.any()
	switch a.Type {
	case evSelectionRequest:
		p.serveSelection(eventAs[xSelectionRequestEvent](ev))
		return
	case evSelectionClear:
		e := eventAs[xSelectionClearEvent](ev)
		// WriteClipboard acquires with CurrentTime, so this clear may predate
		// a newer acquisition; only the server knows the current owner.
		if e.Window == p.helper && e.Selection == p.atoms.clipboard &&
			p.x.getSelectionOwner(p.dpy, p.atoms.clipboard) != p.helper {
			p.dropClipboard()
		}
		return
	case evPropertyNotify:
		pe := eventAs[xPropertyEvent](ev)
		if p.rootPropertyEvent(pe) || p.incrEvent(pe) {
			return
		}
	case evMappingNotify:
		p.x.refreshKeyboardMapping(ev)
		return
	}
	if p.xsettingsEvent(ev) || p.randrEvent(ev) || p.xfixesEvent(ev) {
		return
	}
	if w := p.windows[a.Window]; w != nil {
		w.handle(ev)
	}
}

// syncIM sends pending input method requests (window.syncIM) while Xlib's
// event queue is empty.
func (p *plat) syncIM() {
	for _, w := range p.order {
		if p.ffiTripped() {
			return
		}
		if p.x.eventsQueued(p.dpy, queuedAlready) > 0 {
			return // the next iteration drains the queue first
		}
		if !w.closed {
			w.syncIM()
			if p.ffiTripped() {
				return
			}
		}
	}
}

// bypassIM reports whether ev is a key event for a window whose active text
// field is a password field: it must not reach the input method (which
// would see the keystrokes, compose them and show candidates), so it skips
// XFilterEvent. Commits from the input method (keycode 0) still pass
// through the filter, which Xlib uses to track them.
func (p *plat) bypassIM(ev *xEvent) bool {
	a := ev.any()
	if a.Type != evKeyPress && a.Type != evKeyRelease || eventAs[xKeyEvent](ev).Keycode == 0 {
		return false
	}
	w := p.windows[a.Window]
	return w != nil && w.secure && w.textActive
}

// nextFrame returns when the earliest requested frame is due, and whether
// any window requested one.
func (p *plat) nextFrame() (next time.Time, wanted bool) {
	for _, w := range p.order {
		if w.frameRequested && !w.closed && (w.panel == nil || !w.hidden) && (!wanted || w.nextFrame.Before(next)) {
			next, wanted = w.nextFrame, true
		}
	}
	return next, wanted
}

func (p *plat) frameDue(now time.Time) bool {
	next, wanted := p.nextFrame()
	return wanted && !now.Before(next)
}

// deliverFrames delivers the requested frames that are due. Each window
// keeps its own cadence at its display's refresh rate (D1083); a frame's
// Target is the next tick of that cadence.
func (p *plat) deliverFrames(now time.Time) {
	for _, w := range slices.Clone(p.order) {
		if !w.frameRequested || w.closed || (w.panel != nil && w.hidden) || now.Before(w.nextFrame) {
			continue
		}
		if w.rateStale {
			w.interval, w.rateStale = p.frameIntervalOf(w), false
		}
		w.frameRequested = false
		info := platform.FrameInfo{Interval: w.interval, ContentLost: w.contentLost}
		if platform.MeasureFrameSignal {
			info.Signal = w.nextFrame
		}
		w.nextFrame = nextFrameDue(w.nextFrame, now, w.interval)
		p.guardUntil = guardAfterFrame(now, p.guardUntil, w.hidden || w.Occluded())
		info.Target = w.nextFrame
		w.contentLost = false
		w.deliverFrame(info)
		if p.ffiTripped() {
			return
		}
	}
}

func (w *window) deliverFrame(info platform.FrameInfo) {
	w.h.Frame(info)
	if w.PublishesAccessibility() {
		w.syncAccessibilityBounds()
		w.accessibility.adapter.Update()
	}
}

type pollFd struct {
	fd              int32
	events, revents int16
}

const pollIn = 0x1

// poll waits for fds with ppoll(2), whose nanosecond timeout (negative: no
// limit) keeps frame pacing exact; poll(2) would round to milliseconds.
func poll(fds []pollFd, timeout time.Duration) {
	var ts *syscall.Timespec
	if timeout >= 0 {
		t := syscall.NsecToTimespec(int64(timeout))
		ts = &t
	}
	// EINTR and errors simply end the wait; the loop re-evaluates its state.
	syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&fds[0])), uintptr(len(fds)), uintptr(unsafe.Pointer(ts)), 0, 0, 0)
}

func (p *plat) wait(d time.Duration) {
	if p.wpe != nil && p.wpe.Active() {
		fds := [2]unix.PollFd{
			{Fd: int32(p.fd), Events: unix.POLLIN},
			{Fd: int32(p.pipeR), Events: unix.POLLIN},
		}
		_, err := p.wpe.PrepareAndPoll(fds[:], d)
		if err == nil || err == unix.EINTR {
			p.wpe.CheckAndDispatch()
			if p.ffiTripped() {
				return
			}
		}
		p.pipeReadable = fds[1].Revents != 0
		return
	}
	fds := [2]pollFd{{fd: int32(p.fd), events: pollIn}, {fd: int32(p.pipeR), events: pollIn}}
	poll(fds[:], d)
	p.pipeReadable = fds[1].revents != 0
}

// waitConnection blocks until the X connection is readable, a short slice
// passes or the deadline expires (false). Used by nested clipboard waits,
// which must not run posted functions.
func (p *plat) waitConnection(deadline time.Time) bool {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false
	}
	fds := [1]pollFd{{fd: int32(p.fd), events: pollIn}}
	poll(fds[:], min(remaining, presentGuardSlice))
	return true
}

func (p *plat) runPosted() {
	p.mu.Lock()
	drain := (p.pipeReadable || p.wakePending) && p.pipeR >= 0 && p.pipeW >= 0 && p.pipeR != p.pipeW
	p.pipeReadable = false
	if drain {
		var buf [64]byte
		for {
			if n, err := syscall.Read(p.pipeR, buf[:]); n <= 0 || err != nil {
				break
			}
		}
	}
	q := p.queue
	p.queue, p.wakePending = nil, false
	p.mu.Unlock()
	for _, fn := range q {
		fn()
		if p.ffiTripped() {
			return
		}
	}
}

func (p *plat) hasPosted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue) > 0
}

func (p *plat) lifecycleState() platformLifecycle {
	if p == nil {
		return lifecycleDead
	}
	return platformLifecycle(p.lifecycle.Load())
}

func (p *plat) advanceLifecycle(target platformLifecycle) {
	if p == nil {
		return
	}
	for {
		cur := p.lifecycle.Load()
		if cur >= uint32(target) {
			return
		}
		if p.lifecycle.CompareAndSwap(cur, uint32(target)) {
			return
		}
	}
}

func (p *plat) isQuitting() bool {
	return p.lifecycleState() >= lifecycleQuitting
}

func (p *plat) isShuttingDown() bool {
	return p.lifecycleState() >= lifecycleShuttingDown
}

func (p *plat) isAbandoning() bool {
	return p.lifecycleState() >= lifecycleAbandoning
}

func (p *plat) isDead() bool {
	return p.lifecycleState() >= lifecycleDead
}

// wakeLocked writes one byte to the self-pipe; p.mu must be held. A full
// pipe already guarantees a wakeup, so EAGAIN is ignored.
func (p *plat) wakeLocked() {
	p.wakeWrite()
}

// wakeWrite holds only wakeMu (never p.mu), ordered after p.mu when both are
// acquired, so abortFromFFI can wake the loop without risking deadlock or
// writing to a closed or zero-value fd.
func (p *plat) wakeWrite() {
	p.wakeMu.Lock()
	defer p.wakeMu.Unlock()
	if p.isDead() || p.pipeW < 0 || p.pipeR == p.pipeW {
		return
	}
	b := [1]byte{1}
	syscall.Write(p.pipeW, b[:])
}

// Post implements platform.Platform. Safe from any goroutine; functions
// posted after Run returned are dropped.
func (p *plat) Post(fn func()) {
	if fn == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.isDead() {
		return
	}
	p.queue = append(p.queue, fn)
	if !p.wakePending {
		p.wakePending = true
		p.wakeLocked()
	}
}

// Quit implements platform.Platform. Safe from any goroutine.
func (p *plat) Quit() {
	p.advanceLifecycle(lifecycleQuitting)
	p.outbound.BeginQuit()
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.isDead() {
		p.wakeLocked()
	}
}

func (p *plat) skipNativeCleanup() bool {
	return p != nil && (p.renderAbandoned.Load() || p.isAbandoning() || p.ffiTripped() ||
		(p.isShuttingDown() && p.activeDestroyHolds.Load() > 0))
}

// postOrderX11Windows orders windows with children before parents so shutdown
// tears down descendants before their owners.
func postOrderX11Windows(order []*window) []*window {
	if len(order) <= 1 {
		return slices.Clone(order)
	}
	out := make([]*window, 0, len(order))
	visited := make(map[*window]uint8, len(order))
	var visit func(w *window, depth int)
	visit = func(w *window, depth int) {
		if w == nil || depth >= 1024 || visited[w] != 0 {
			return
		}
		visited[w] = 1
		for _, c := range w.children {
			visit(c, depth+1)
		}
		visited[w] = 2
		out = append(out, w)
	}
	for _, w := range order {
		visit(w, 0)
	}
	return out
}

func (p *plat) releaseNativeResources() {
	x := p.x
	for _, c := range p.cursors {
		if c != 0 {
			x.freeCursor(p.dpy, c)
		}
	}
	for _, c := range p.resizeCursors {
		if c != 0 {
			x.freeCursor(p.dpy, c)
		}
	}
	if p.helper != 0 {
		x.destroyWindow(p.dpy, p.helper)
	}
	p.stopIM()
	if p.dpy != 0 {
		x.closeDisplay(p.dpy)
	}
}

// shutdown kills open file choosers, removes the status items, closes the
// remaining windows in child-before-parent order (each calls Handler.Closed
// before its X window is destroyed), flushes released deferred destroys,
// finishes clipboard transfers, then releases native resources and package-level
// callback registrations.
func (p *plat) shutdown() {
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.running = false
	p.advanceLifecycle(lifecycleShuttingDown)
	p.outbound.BeginShutdown()
	p.WatchDisplays(nil)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	if p.Services != nil {
		p.Services.Close()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	for len(p.order) > 0 {
		progressed := false
		for _, w := range postOrderX11Windows(p.order) {
			if w != nil && !w.closed {
				progressed = true
				w.Close()
				if p.ffiTripped() {
					p.minimalTeardownOnFatal()
					return
				}
			}
		}
		if !progressed {
			break
		}
	}
	p.FlushPendingDestroys()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	if p.wpe != nil {
		p.wpe.Close()
		p.wpe = nil
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	}
	p.finishClipboard()
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.outbound.DrainOnShutdown(p.ffiTripped)
	if p.ffiTripped() {
		p.minimalTeardownOnFatal()
		return
	}
	p.outbound.MarkDead()
	if p.xi != nil {
		p.xi.gesture = xiScrollGesture{}
		p.xi.pinch = xiPinch{}
		p.xi.touch = xiTouchState{}
		p.xi.devices = nil
		p.xi = nil
	}
	p.scrollbarPreferenceChanged = nil
	// Terminal native-cleanup decision point: crossing this with skipNativeCleanup
	// true permanently latches lifecycleAbandoning so late hold releases never flip
	// back to native destruction.
	skipNativeCleanup := p.skipNativeCleanup()
	if skipNativeCleanup {
		p.advanceLifecycle(lifecycleAbandoning)
	}
	if !skipNativeCleanup {
		p.FlushPendingDestroys()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
		p.releaseNativeResources()
		if p.ffiTripped() {
			p.minimalTeardownOnFatal()
			return
		}
	} else {
		p.forgetIMPlatform()
	}
	p.pendingDestroys = nil
	p.shutdownHook = nil
	p.mu.Lock()
	p.wakeMu.Lock()
	p.advanceLifecycle(lifecycleDead)
	p.queue = nil
	if p.pipeR >= 0 {
		syscall.Close(p.pipeR)
	}
	if p.pipeW >= 0 && p.pipeW != p.pipeR {
		syscall.Close(p.pipeW)
	}
	p.pipeR, p.pipeW = -1, -1
	p.wakeMu.Unlock()
	p.mu.Unlock()
}

func (p *plat) cursor(c platform.Cursor) uint64 {
	if int(c) >= len(cursorShapes) {
		c = platform.CursorDefault
	}
	if p.cursors[c] == 0 {
		p.cursors[c] = p.x.createFontCursor(p.dpy, cursorShapes[c])
	}
	return p.cursors[c]
}

// SetMenus implements platform.Platform; X11 has no application menu bar.
func (p *plat) SetMenus([]platform.Menu, func(string)) {}

const maxAtomNameCache = 1024

func (p *plat) cacheAtomName(atom uint64, name string) {
	if p.atomNames == nil {
		p.atomNames = make(map[uint64]string)
	}
	if _, exists := p.atomNames[atom]; !exists && len(p.atomNames) >= maxAtomNameCache {
		p.atomNames = make(map[uint64]string)
	}
	p.atomNames[atom] = name
}

func (p *plat) currentSelectionProp() uint64 {
	prop := p.atoms.selectionProps[p.selSlot%len(p.atoms.selectionProps)]
	if prop != 0 {
		return prop
	}
	return p.atoms.selection
}

func (p *plat) rotateSelectionProp() {
	p.selSlot = (p.selSlot + 1) % len(p.atoms.selectionProps)
}

// atomName returns the symbolic name of atom using XGetAtomName, cached per plat.
func (p *plat) atomName(atom uint64) string {
	if atom == 0 || p.x == nil || p.x.getAtomName == nil {
		return ""
	}
	if p.atomNames != nil {
		if name, ok := p.atomNames[atom]; ok {
			return name
		}
	}
	ptr := p.x.getAtomName(p.dpy, atom)
	if ptr == nil {
		return ""
	}
	defer p.x.free(ptr)
	const maxAtomLen = 4096
	raw := unsafe.Slice((*byte)(ptr), maxAtomLen)
	n := 0
	for n < len(raw) && raw[n] != 0 {
		n++
	}
	name := string(raw[:n])
	p.cacheAtomName(atom, name)
	return name
}

// getProperty reads (and optionally deletes) a whole property. ok is false
// when the property does not exist.
func (p *plat) getProperty(w, prop uint64, del bool) (data []byte, typ uint64, ok bool) {
	data, typ, ok, _ = p.getPropertyLimited(w, prop, del, -1)
	return data, typ, ok
}

// getPropertyLimited reads (and optionally deletes) a property while bounding
// non-INCR payloads to maxBytes without copying oversized data.
func (p *plat) getPropertyLimited(w, prop uint64, del bool, maxBytes int) (data []byte, typ uint64, ok, tooLarge bool) {
	data, typ, _, ok, tooLarge = p.getPropertyBounded(w, prop, del, maxBytes, true)
	return data, typ, ok, tooLarge
}

// getPropertyLimitedWithFormat behaves like getPropertyLimited while also returning
// the X11 property format (8, 16, or 32) and preserving oversized properties when del is true.
func (p *plat) getPropertyLimitedWithFormat(w, prop uint64, del bool, maxBytes int) (data []byte, typ uint64, format int32, ok, tooLarge bool) {
	return p.getPropertyBounded(w, prop, del, maxBytes, true)
}

func (p *plat) getPropertyBounded(w, prop uint64, del bool, maxBytes int, allowIncrHeader bool) (data []byte, typ uint64, format int32, ok, tooLarge bool) {
	var nitems, after uint64
	var ptr *byte
	// When bounded by maxBytes >= 0, probe with del=false first so oversized
	// properties or INCR chunks are not blindly deleted/acknowledged.
	d := int32(0)
	if del && maxBytes < 0 {
		d = 1
	}
	longLen := int64(0x1fffffff)
	if maxBytes >= 0 {
		longLen = int64((maxBytes+7)/4 + 2)
	}
	if p.x.getWindowProperty(p.dpy, w, prop, 0, longLen, d, anyPropertyType, &typ, &format, &nitems, &after, &ptr) != 0 {
		return nil, 0, 0, false, false
	}
	if ptr != nil {
		defer p.x.free(unsafe.Pointer(ptr))
	}
	if typ == 0 {
		return nil, 0, 0, false, false
	}
	// Xlib returns format-32 items as C longs.
	size := int(nitems)
	switch format {
	case 16:
		size *= 2
	case 32:
		size *= 8
	}
	if maxBytes >= 0 && (!allowIncrHeader || typ != p.atoms.incr) && (size > maxBytes || after > 0) {
		return nil, typ, format, true, true
	}
	if ptr != nil && size > 0 {
		data = append([]byte(nil), unsafe.Slice(ptr, size)...)
	}
	if del && maxBytes >= 0 {
		p.x.deleteProperty(p.dpy, w, prop)
	}
	return data, typ, format, true, false
}

var zeroByte byte

func bytePtr(b []byte) *byte {
	if len(b) == 0 {
		return &zeroByte
	}
	return &b[0]
}

// SetIdentity implements platform.IdentityPlatform by storing the application
// identity and refreshing WM_CLASS on open windows.
func (p *plat) SetIdentity(id platform.AppIdentity) {
	p.identity = id
	if p.Services != nil {
		p.Services.SetIdentity(id)
	}
	for _, w := range p.windows {
		w.setClass()
	}
}

var _ platform.IdentityPlatform = (*plat)(nil)
var _ platform.NotificationPlatform = (*plat)(nil)
var _ platform.PermissionPlatform = (*plat)(nil)
var _ platform.ActivationPlatform = (*plat)(nil)
var _ platform.Launcher = (*plat)(nil)
var _ platform.ShellFiles = (*plat)(nil)
var _ platform.ShareTarget = (*plat)(nil)

func (p *plat) resolvePortalParentWindow(ctx context.Context, parent platform.Window, done func(linuxdesktop.ParentWindowResult, error)) {
	if done == nil {
		return
	}
	if parent == nil {
		done(linuxdesktop.ParentWindowResult{}, nil)
		return
	}
	w, ok := parent.(*window)
	if !ok || w == nil || w.p != p || w.closed || w.destroyed || w.id == 0 || w.panel != nil {
		done(linuxdesktop.ParentWindowResult{}, errors.New("x11: invalid or closed parent window"))
		return
	}
	if p.isQuitting() || (ctx != nil && ctx.Err() != nil) {
		done(linuxdesktop.ParentWindowResult{}, platform.ErrCanceled)
		return
	}
	if w.hidden {
		done(linuxdesktop.ParentWindowResult{}, nil)
		return
	}
	done(linuxdesktop.ParentWindowResult{
		PortalID:    linuxdesktop.FormatX11ParentWindow(w.id),
		AttachX11ID: w.id,
	}, nil)
}
