//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

const (
	xdgCapabilityWindowMenu uint8 = 1 << 0 // wm_capabilities 1
	xdgCapabilityMaximize   uint8 = 1 << 1 // wm_capabilities 2
	xdgCapabilityFullscreen uint8 = 1 << 2 // wm_capabilities 3
	xdgCapabilityMinimize   uint8 = 1 << 3 // wm_capabilities 4

	xdgTiledLeft   uint8 = 1 << 0 // state 5
	xdgTiledRight  uint8 = 1 << 1 // state 6
	xdgTiledTop    uint8 = 1 << 2 // state 7
	xdgTiledBottom uint8 = 1 << 3 // state 8

	waylandFullscreenTimeout = 200 * time.Millisecond
)

type wlConfigureState struct {
	seq         uint64
	serial      uint32
	hasSerial   bool
	hasToplevel bool
	width       int32
	height      int32
	csd         bool
	maximized   bool
	fullscreen  bool
	suspended   bool
	tiled       uint8
	boundsW     int32
	boundsH     int32
	hasBounds   bool
	caps        uint8
	hasCaps     bool
}

type wlFrameSnapshot struct {
	roleGen   uint64
	frameGen  uint64
	width     int32
	height    int32
	bufW      int
	bufH      int
	viewport  bool
	csd       bool
	barHeight int32
	valid     bool
}

type wlAckState struct {
	serial   uint32
	valid    bool
	consumed bool
}

type wlSizeLimits struct {
	minW, minH int32
	maxW, maxH int32
	hasMax     bool
	set        bool
}

type wlMaxIntent uint8

const (
	wlMaxNone wlMaxIntent = iota
	wlMaxQueuedEnter
	wlMaxQueuedExit
	wlMaxSentEnter
	wlMaxSentExit
)

type wlFSPhase uint8

const (
	wlFSIdle wlFSPhase = iota
	wlFSEnterQueued
	wlFSEnterSent
	wlFSExitQueued
	wlFSReenterQueued
	wlFSExitSent
)

type wlFSState struct {
	phase         wlFSPhase
	limitsRelaxed bool
	deadline      time.Time
}

type window struct {
	windowActivation
	p             *Platform
	handler       platform.Handler
	panel         *trayPanel
	options       platform.WindowOptions
	title         string
	textInput     platform.TextInput
	hasTextInput  bool
	textWindowRev uint64 // monotonic revision for semantic text-input changes, hide, or close (never seat enter/leave)
	accessibility *windowAccessibility
	webHosts      *linuxwpe.WindowHosts

	surface, surfaceWrapper, xdg, top, decoration, viewport, fractional uintptr
	initialSent, hasBuffer, contentLost                                 bool
	unmapSync, unmapFeedback                                            uintptr
	closed, hidden                                                      bool
	destroyPending, destroyed                                           bool
	destroyHolds                                                        atomic.Int32
	focused, publishAccessibility                                       bool
	modalBlocked                                                        bool
	titleBarRightToLeft                                                 bool
	cursor                                                              platform.Cursor
	parent                                                              *window
	children                                                            []*window
	appliedParent                                                       uintptr

	minWidth, minHeight, maxWidth, maxHeight float32
	width, height, normalWidth, normalHeight int32
	scale                                    float32
	scale120, preferred                      int32
	outputs                                  map[uintptr]bool

	// Minimal geometry/present state table (D2572, 9 entries <= 15):
	// 1. roleGen: shell role generation gating cross-role stale presents.
	// 2. staged/current/deferred: triple wlConfigureState snapshots (wire/active/unmapDeferred).
	// 3. configureSeq/settledSeq/pendingBufferSeq: configure ack & buffer consumption sequence.
	// 4. frameGen/committedFrame: present counter & last presented wlFrameSnapshot (carries frameGen).
	// 5. sentLimits/committedLimits: wire-staged (Strategy I: only mutated at inFlightPresents==0) vs surface-committed wlSizeLimits (updated via pure commit or CompletePresent frame receipts).
	// 6. maxIntent: directional maximize intent (none/queuedEnter/queuedExit/sentEnter/sentExit).
	// 7. fs: fullscreen phase (idle/enterQueued/enterSent/exitQueued/reenterQueued/exitSent), limitsRelaxed, deadline.
	// 8. acked: latest xdg_surface.ack_configure state under p.feedbackMu.
	// 9. inFlightPresents/unmapDeferred: active render presents blocking protocol writes & pacing drain.
	roleGen          uint64
	staged, current  wlConfigureState
	deferred         wlConfigureState
	configureSeq     uint64
	settledSeq       uint64
	pendingBufferSeq uint64
	frameGen         uint64
	committedFrame   wlFrameSnapshot
	sentLimits       wlSizeLimits
	committedLimits  wlSizeLimits
	maxIntent        wlMaxIntent
	fs               wlFSState
	acked            wlAckState // guarded by p.feedbackMu (UI + BeforePresent)
	inFlightPresents int
	unmapDeferred    bool

	clock            outputClock
	lastDisplayID    string
	pacing           framePacing
	callback         uintptr
	feedback         map[uintptr]bool
	feedbackDisabled bool // guarded by p.feedbackMu
	windowPresentationFeedback

	pressSeat      uintptr
	pressSerial    uint32
	retiringInput  bool
	pressPointerID int
	inputGen       uint64
	notifyGen      uint64
}

var (
	_ platform.PresentationController = (*window)(nil)
	_ platform.DeferredDestroy        = (*window)(nil)
	_ platform.GeometryWindow         = (*window)(nil)
	_ platform.WindowDisplay          = (*window)(nil)
)

func (p *Platform) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	return p.newToplevelWindow(opts, h, nil)
}

func normalizeInitialWindowState(opts platform.WindowOptions) platform.WindowState {
	switch opts.State {
	case platform.WindowStateMaximized:
		if !opts.Resizable || opts.Kind == platform.WindowKindDialog || opts.Kind == platform.WindowKindUtility {
			return platform.WindowStateNormal
		}
		return platform.WindowStateMaximized
	case platform.WindowStateFullScreen:
		if opts.Kind == platform.WindowKindDialog || opts.Kind == platform.WindowKindUtility {
			return platform.WindowStateNormal
		}
		return platform.WindowStateFullScreen
	default:
		return platform.WindowStateNormal
	}
}

func (p *Platform) newToplevelWindow(opts platform.WindowOptions, h platform.Handler, panel *trayPanel) (*window, error) {
	if p.isQuitting() {
		return nil, errors.New("wayland: NewWindow called when platform stopped")
	}
	parent, err := validateWindowCreationOptions(p, opts)
	if err != nil {
		return nil, err
	}
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight)
	cw, ch := platform.ClampContentSize(float32(max(1, int32(opts.Width))), float32(max(1, int32(opts.Height))), minW, minH, maxW, maxH)
	initW, initH := max(1, int32(cw)), max(1, int32(ch))
	opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight = minW, minH, maxW, maxH
	initCSD := panel == nil && p.decorations == 0
	initState := platform.WindowStateNormal
	if panel == nil {
		initState = normalizeInitialWindowState(opts)
	}
	w := &window{
		p: p, handler: h, panel: panel, options: opts, title: opts.Title,
		minWidth: minW, minHeight: minH, maxWidth: maxW, maxHeight: maxH,
		width: initW, height: initH, normalWidth: initW, normalHeight: initH,
		scale:   1,
		hidden:  opts.Hidden,
		staged:  wlConfigureState{csd: initCSD},
		current: wlConfigureState{csd: initCSD},
		outputs: make(map[uintptr]bool), feedback: make(map[uintptr]bool),
	}
	switch initState {
	case platform.WindowStateMaximized:
		w.maxIntent = wlMaxQueuedEnter
	case platform.WindowStateFullScreen:
		w.fs.phase = wlFSEnterQueued
	}
	w.height += int32(w.StandardTitleBarHeight())
	w.surface = p.create(p.compositor, 0, "wl_surface", 0)
	if w.surface == 0 {
		return nil, p.err
	}
	w.surfaceWrapper = p.newWrapper(w.surface)
	p.windows[w.surface] = w
	p.listen(w.surface, w.surfaceEvent)
	if !w.createRole() {
		w.destroyObjects()
		return nil, p.err
	}
	if p.fractional != 0 && p.viewporter != 0 {
		w.scale120 = 120
		w.viewport = p.create(p.viewporter, 1, "wp_viewport", 0, w.surface)
		w.fractional = p.create(p.fractional, 1, "wp_fractional_scale_v1", 0, w.surface)
		p.listen(w.fractional, func(_ uint32, a []uintptr) {
			if v := int32(a[0]); v > 0 {
				w.scale120 = v
				w.updateSize()
			}
		})
	}
	if p.err != nil {
		w.destroyObjects()
		return nil, p.err
	}
	if parent != nil {
		w.attachToParentModel(parent)
	}
	if !w.hidden {
		w.initialCommit()
	}
	w.initAccessibility()
	return w, nil
}
func (w *window) createRole() bool {
	if w.closed || w.surface == 0 {
		return false
	}
	if w.xdg != 0 && w.top != 0 {
		return true
	}
	p := w.p
	w.xdg = p.create(p.shell, 2, "xdg_surface", 0, w.surface)
	if w.xdg != 0 {
		p.listen(w.xdg, w.configure)
		w.top = p.create(w.xdg, 1, "xdg_toplevel", 0)
	}
	if w.top == 0 {
		w.detachChildrenParentOnUnmap()
		w.p.cancelWindowExports(w, false)
		w.p.releaseWindowActiveExports(w)
		w.destroyRole()
		return false
	}
	p.listen(w.top, w.toplevelEvent)
	w.roleGen++
	w.staged = wlConfigureState{csd: w.panel == nil && p.decorations == 0}
	if !w.current.maximized {
		w.current = w.staged
	} else {
		// Preserve maximized State() across Hide -> Activate remap until first configure settles.
		w.current = wlConfigureState{csd: w.staged.csd, maximized: true}
	}
	if p.decorations != 0 {
		w.decoration = p.create(p.decorations, 1, "zxdg_toplevel_decoration_v1", 0, w.top)
		p.listen(w.decoration, func(_ uint32, a []uintptr) {
			if w.ignoringRoleEvents() {
				return
			}
			if w.panel == nil {
				w.staged.csd = a[0] != 2
			}
		})
		if w.decoration != 0 {
			mode := uintptr(2) // server-side
			if w.panel != nil {
				mode = 1 // client-side without titlebar chrome
			}
			p.send(w.decoration, 1, mode)
		}
	}
	if p.err != nil {
		w.detachChildrenParentOnUnmap()
		w.p.cancelWindowExports(w, false)
		w.p.releaseWindowActiveExports(w)
		w.destroyRole()
		return false
	}
	return true
}
func (w *window) destroyRole() {
	for _, proxy := range []*uintptr{&w.decoration, &w.top, &w.xdg} {
		if *proxy != 0 {
			w.p.release(*proxy, 0)
			*proxy = 0
		}
	}
	w.initialSent = false
	w.appliedParent = 0
	initCSD := w.panel == nil && w.p.decorations == 0
	w.staged = wlConfigureState{csd: initCSD}
	w.current = wlConfigureState{csd: initCSD}
	w.deferred = wlConfigureState{}
	w.configureSeq = 0
	w.settledSeq = 0
	w.pendingBufferSeq = 0
	w.committedFrame = wlFrameSnapshot{}
	w.sentLimits = wlSizeLimits{}
	w.committedLimits = wlSizeLimits{}
	w.maxIntent = wlMaxNone
	w.fs = wlFSState{}
	w.p.feedbackMu.Lock()
	w.acked = wlAckState{}
	w.p.feedbackMu.Unlock()
}

func (w *window) hasPendingAck() bool {
	return w.current.hasSerial && w.current.seq > w.settledSeq
}

func (w *window) hasUnconsumedAck() bool {
	w.p.feedbackMu.Lock()
	unconsumed := w.acked.valid && !w.acked.consumed
	w.p.feedbackMu.Unlock()
	return unconsumed
}

func (w *window) hasAckedSerialFor(serial uint32) bool {
	w.p.feedbackMu.Lock()
	ok := w.acked.valid && w.acked.serial == serial
	w.p.feedbackMu.Unlock()
	return ok
}

func (w *window) sendAck(serial uint32, consumed bool) {
	w.p.feedbackMu.Lock()
	needAck := !w.acked.valid || w.acked.serial != serial
	if needAck {
		w.acked = wlAckState{serial: serial, valid: true, consumed: consumed}
	} else if consumed {
		w.acked.consumed = true
	}
	w.p.feedbackMu.Unlock()
	if needAck && w.xdg != 0 {
		w.p.send(w.xdg, 4, uintptr(serial))
	}
}

func (w *window) armFullscreenDeadline() {
	if w.fs.phase == wlFSEnterSent && w.fs.limitsRelaxed && !w.current.fullscreen &&
		w.pacing.configured && w.hasBuffer && !w.closed && !w.hidden {
		if w.fs.deadline.IsZero() {
			w.fs.deadline = time.Now().Add(waylandFullscreenTimeout)
		}
	}
}

func (w *window) expireFullscreenTimeout() {
	w.fs.deadline = time.Time{}
	if w.panel != nil || w.closed || w.fs.phase != wlFSEnterSent || w.current.fullscreen {
		return
	}
	// Restore ordinary size limits and end same-direction enter debouncing, while
	// keeping wlFSEnterSent so a later SetFullScreen(false) still emits unset_fullscreen.
	w.fs.limitsRelaxed = false
	w.reconcile()
}

func (w *window) currentFrameSnapshot() wlFrameSnapshot {
	bw, bh := w.BufferSize()
	return wlFrameSnapshot{
		roleGen:   w.roleGen,
		width:     w.width,
		height:    w.height,
		bufW:      bw,
		bufH:      bh,
		viewport:  w.viewport != 0,
		csd:       w.current.csd,
		barHeight: int32(w.StandardTitleBarHeight()),
		valid:     w.top != 0,
	}
}

func (w *window) committedFrameMatchesCurrent() bool {
	if !w.committedFrame.valid {
		return false
	}
	snap := w.currentFrameSnapshot()
	return w.committedFrame.roleGen == snap.roleGen &&
		w.committedFrame.width == snap.width &&
		w.committedFrame.height == snap.height &&
		w.committedFrame.bufW == snap.bufW &&
		w.committedFrame.bufH == snap.bufH &&
		w.committedFrame.viewport == snap.viewport &&
		w.committedFrame.csd == snap.csd &&
		w.committedFrame.barHeight == snap.barHeight
}

func (w *window) canPureCommitIdle() bool {
	return w.initialSent && !w.closed && !w.hidden && w.surface != 0 &&
		!w.hasPendingAck() && !w.hasUnconsumedAck() &&
		(!w.pacing.configured || w.committedFrameMatchesCurrent())
}

func (w *window) canCommitPureLimits() bool {
	return w.inFlightPresents == 0 && w.canPureCommitIdle()
}

func (w *window) canReuseCommittedBuffer() bool {
	return w.inFlightPresents == 0 && !w.hasUnconsumedAck() && w.committedFrameMatchesCurrent()
}

func (w *window) needsFullscreenLimitCommit() bool {
	return w.committedLimits != (wlSizeLimits{set: true}) || w.sentLimits != (wlSizeLimits{set: true})
}

func (w *window) hasPendingProtocolWork() bool {
	return w.initialSent && !w.closed && !w.hidden && w.top != 0 &&
		(w.desiredParentToplevel() != w.appliedParent ||
			w.desiredLimits() != w.sentLimits ||
			w.fs.phase == wlFSEnterQueued || w.fs.phase == wlFSExitQueued ||
			w.fs.phase == wlFSReenterQueued ||
			w.maxIntent == wlMaxQueuedEnter || w.maxIntent == wlMaxQueuedExit ||
			(w.sentLimits != w.committedLimits && w.canPureCommitIdle()))
}

// reconcile is the single protocol reconciler implementing Strategy I:
// protocol writes and pure limit commits happen exclusively while inFlightPresents == 0.
func (w *window) reconcile() {
	if w.closed || w.top == 0 || !w.initialSent || w.hidden || w.inFlightPresents != 0 {
		return
	}
	w.reconcileParent(true)
	if w.panel == nil {
		switch w.maxIntent {
		case wlMaxQueuedEnter:
			w.maxIntent = wlMaxSentEnter
			w.p.send(w.top, 9) // set_maximized
		case wlMaxQueuedExit:
			w.maxIntent = wlMaxSentExit
			w.p.send(w.top, 10) // unset_maximized
		}
		if w.fs.phase == wlFSExitQueued {
			w.fs = wlFSState{phase: wlFSExitSent}
			w.p.send(w.top, 12) // unset_fullscreen
		}
	}
	if w.fs.phase != wlFSEnterQueued && w.fs.phase != wlFSReenterQueued &&
		(w.sentLimits.set || w.desiredLimits() != (wlSizeLimits{set: true})) {
		w.reconcileSizeLimits(true)
	}
	if w.panel == nil && (w.fs.phase == wlFSEnterQueued || w.fs.phase == wlFSReenterQueued) {
		if !w.needsFullscreenLimitCommit() || w.canCommitPureLimits() {
			w.fs.phase = wlFSEnterSent
			w.fs.limitsRelaxed = true
			w.reconcileSizeLimits(true)
			w.p.send(w.top, 11, 0) // set_fullscreen(null)
			w.armFullscreenDeadline()
		}
	}
}

func (w *window) unmapPending() bool {
	return w.unmapSync != 0 || w.unmapFeedback != 0
}

func (w *window) maybeFinishUnmap() {
	if !w.unmapPending() && !w.hidden && !w.closed && !w.initialSent {
		w.initialCommit()
	}
}

func (w *window) ignoringRoleEvents() bool {
	return w.unmapPending() || (w.hidden && w.initialSent && !w.unmapDeferred)
}

func (w *window) initialCommit() {
	if w.xdg == 0 || w.top == 0 {
		if !w.createRole() {
			return
		}
	}
	oldBar := int32(w.StandardTitleBarHeight())
	if w.panel == nil {
		w.current.csd = w.staged.csd
		w.current.boundsW, w.current.boundsH, w.current.hasBounds = w.staged.boundsW, w.staged.boundsH, w.staged.hasBounds
		w.current.caps, w.current.hasCaps = w.staged.caps, w.staged.hasCaps
	}
	newBar := int32(w.StandardTitleBarHeight())
	w.height += newBar - oldBar
	wantFullScreen := w.panel == nil && w.fs.phase == wlFSEnterQueued && w.supportsCapability(xdgCapabilityFullscreen)
	wantMaximized := w.panel == nil && (w.maxIntent == wlMaxQueuedEnter || (w.maxIntent != wlMaxQueuedExit && w.current.maximized)) && w.supportsCapability(xdgCapabilityMaximize)
	if w.panel == nil {
		if wantFullScreen {
			w.fs = wlFSState{phase: wlFSEnterSent, limitsRelaxed: true}
		} else {
			w.fs = wlFSState{}
		}
		if wantMaximized {
			w.maxIntent = wlMaxSentEnter
		} else {
			w.maxIntent = wlMaxNone
		}
	}
	w.reconcileParent(false)
	w.reconcileSizeLimits(false)
	if w.panel == nil {
		if wantMaximized {
			w.p.send(w.top, 9) // set_maximized
		}
		if wantFullScreen {
			w.p.send(w.top, 11, 0) // set_fullscreen(null)
		}
	}
	w.initialSent = true
	w.SetTitle(w.title)
	w.setAppID()
	w.p.send(w.surface, 6) // xdg-shell initial commit must have no buffer.
	w.committedLimits = w.sentLimits
	w.reattachVisibleChildren(true)
	if newBar != oldBar && !w.closed {
		w.handler.TitleBarChanged()
		w.updateSize()
	}
}

func (w *window) setAppID() {
	if !w.closed && w.top != 0 && w.p.identity.ID != "" {
		w.p.sendString(w.top, 3, w.p.identity.ID)
	}
}

func (w *window) supportsCapability(bit uint8) bool {
	return !w.current.hasCaps || w.current.caps&bit != 0
}

func (w *window) effectiveMinLimits() (minW, minH float32) {
	if w.minWidth > 0 || w.minHeight > 0 {
		return w.minWidth, w.minHeight
	}
	return w.options.MinWidth, w.options.MinHeight
}

func (w *window) effectiveMaxLimits() (maxW, maxH float32) {
	if w.maxWidth > 0 || w.maxHeight > 0 {
		return w.maxWidth, w.maxHeight
	}
	return w.options.MaxWidth, w.options.MaxHeight
}

func (w *window) desiredLimits() wlSizeLimits {
	if w.current.fullscreen || w.fs.limitsRelaxed {
		// Lift max and fixed-size limits while full screen so the compositor
		// can cover the entire output.
		return wlSizeLimits{set: true}
	}
	if !w.options.Resizable {
		bar := int32(w.StandardTitleBarHeight())
		mw, mh := w.normalWidth, w.normalHeight+bar
		if w.panel != nil || w.normalWidth <= 0 || w.normalHeight <= 0 {
			mw, mh = w.width, w.height
		}
		return wlSizeLimits{minW: mw, minH: mh, maxW: mw, maxH: mh, hasMax: true, set: true}
	}
	optMinW, optMinH := w.effectiveMinLimits()
	optMaxW, optMaxH := w.effectiveMaxLimits()
	optMinW, optMinH, optMaxW, optMaxH = platform.NormalizeSizeLimits(optMinW, optMinH, optMaxW, optMaxH)
	bar := int32(w.StandardTitleBarHeight())
	minW, minH := int32(optMinW), int32(optMinH)
	if minH > 0 {
		minH += bar
	}
	maxW, maxH := int32(optMaxW), int32(optMaxH)
	if maxH > 0 {
		maxH += bar
	}
	if maxW > 0 && maxW < minW {
		maxW = minW
	}
	if maxH > 0 && maxH < minH {
		maxH = minH
	}
	return wlSizeLimits{
		minW: minW, minH: minH,
		maxW: maxW, maxH: maxH,
		hasMax: maxW > 0 || maxH > 0,
		set:    true,
	}
}

func (w *window) reconcileSizeLimits(commit bool) {
	if w.top == 0 || w.closed || w.inFlightPresents != 0 {
		return
	}
	want := w.desiredLimits()
	sent := w.sentLimits
	if sent.hasMax && want.hasMax && ((sent.maxW > 0 && want.minW > sent.maxW) || (sent.maxH > 0 && want.minH > sent.maxH)) {
		w.p.send(w.top, 7, 0, 0)
		sent.maxW, sent.maxH, sent.hasMax = 0, 0, false
	}
	if !sent.set || want.minW != sent.minW || want.minH != sent.minH {
		w.p.send(w.top, 8, uintptr(want.minW), uintptr(want.minH))
	}
	if (want.hasMax || sent.hasMax) && (!sent.set || want.maxW != sent.maxW || want.maxH != sent.maxH || want.hasMax != sent.hasMax) {
		w.p.send(w.top, 7, uintptr(want.maxW), uintptr(want.maxH))
	}
	if want != sent {
		w.committedLimits = wlSizeLimits{}
	}
	w.sentLimits = want
	if commit && w.sentLimits != w.committedLimits && w.canCommitPureLimits() {
		w.p.send(w.surface, 6)
		w.committedLimits = w.sentLimits
	}
}
func (w *window) surfaceEvent(op uint32, a []uintptr) {
	if w.closed {
		return
	}
	switch op {
	case 0:
		if w.p.outputs[a[0]] != nil {
			w.outputs[a[0]] = true
			w.outputChanged()
		}
	case 1:
		w.outputLeft(a[0])
	case 2:
		if v := int32(a[0]); w.fractional == 0 && v > 0 {
			w.preferred = v
			w.updateSize()
		}
	}
}
func (w *window) outputLeft(proxy uintptr) {
	if w.closed {
		return
	}
	if w.outputs[proxy] {
		delete(w.outputs, proxy)
		w.outputChanged()
	}
}
func (w *window) outputClockChanged() {
	if w.closed {
		return
	}
	w.clock.changeOutputs(w.outputs, w.p.outputs)
	w.updateSize()
}

func (w *window) outputChanged() {
	if w.closed {
		return
	}
	w.outputClockChanged()
	notify := !w.p.displayDirty || w.p.watchDisplays == nil
	w.refreshDisplayOwnership(notify)
}

// DisplayID implements platform.WindowDisplay.
func (w *window) DisplayID() string {
	if w == nil || w.closed || w.panel != nil {
		return ""
	}
	return w.lastDisplayID
}

func (w *window) refreshDisplayOwnership(notify bool) {
	if w == nil || w.closed || w.panel != nil || w.p == nil {
		return
	}
	var entries []wlOutputEntry
	for proxy := range w.outputs {
		if o := w.p.outputs[proxy]; o != nil {
			entries = append(entries, o.entry)
		}
	}
	nextID := wlSelectOutputDisplayID(entries, w.lastDisplayID)
	if nextID == w.lastDisplayID {
		return
	}
	w.lastDisplayID = nextID
	if !notify {
		return
	}
	if dh, ok := w.handler.(platform.DisplayHandler); ok {
		dh.DisplayChanged(nextID)
	}
}

func (w *window) toplevelEvent(op uint32, a []uintptr) {
	if w.closed || (w.ignoringRoleEvents() && op != 1) {
		return
	}
	type wlArray struct {
		size, alloc uintptr
		data        *uint32
	}
	switch op {
	case 0:
		w.staged.hasToplevel = true
		w.staged.width, w.staged.height = int32(a[0]), int32(a[1])
		arr := (*wlArray)(address(a[2]))
		w.staged.maximized, w.staged.fullscreen, w.staged.suspended = false, false, false
		w.staged.tiled = 0
		for _, state := range unsafe.Slice(arr.data, arr.size/4) {
			switch state {
			case 1:
				w.staged.maximized = true
			case 2:
				w.staged.fullscreen = true
			case 5:
				w.staged.tiled |= xdgTiledLeft
			case 6:
				w.staged.tiled |= xdgTiledRight
			case 7:
				w.staged.tiled |= xdgTiledTop
			case 8:
				w.staged.tiled |= xdgTiledBottom
			case 9:
				w.staged.suspended = true
			}
		}
	case 1:
		if w.handler.CloseRequested() {
			w.Close()
		}
	case 2:
		w.staged.boundsW, w.staged.boundsH = int32(a[0]), int32(a[1])
		w.staged.hasBounds = true
	case 3:
		arr := (*wlArray)(address(a[0]))
		var caps uint8
		for _, capVal := range unsafe.Slice(arr.data, arr.size/4) {
			if capVal >= 1 && capVal <= 4 {
				caps |= 1 << (capVal - 1)
			}
		}
		w.staged.caps = caps
		w.staged.hasCaps = true
	}
}

func (w *window) configure(_ uint32, a []uintptr) {
	// Mesa may make an intervening commit while retiring the old swapchain.
	// Acknowledge a resize only with the matching geometry and new buffer.
	if w.closed || w.ignoringRoleEvents() {
		return
	}
	snap := w.staged
	snap.serial = uint32(a[0])
	snap.hasSerial = true
	w.staged.width, w.staged.height = 0, 0
	w.staged.hasToplevel = false
	if w.hidden {
		if w.unmapDeferred {
			if !snap.hasToplevel && w.deferred.hasToplevel {
				w.deferred.serial, w.deferred.hasSerial = snap.serial, true
				w.deferred.csd = snap.csd
				w.deferred.boundsW, w.deferred.boundsH, w.deferred.hasBounds = snap.boundsW, snap.boundsH, snap.hasBounds
				w.deferred.caps, w.deferred.hasCaps = snap.caps, snap.hasCaps
				return
			}
			if w.deferred.hasSerial && w.deferred.maximized == snap.maximized && w.deferred.fullscreen == snap.fullscreen {
				if snap.width == 0 && w.deferred.width > 0 {
					snap.width = w.deferred.width
				}
				if snap.height == 0 && w.deferred.height > 0 {
					snap.height = w.deferred.height
				}
			}
			w.deferred = snap
		}
		return
	}
	w.applyConfigure(snap)
}

type configureNotifyPlan struct {
	gen                uint64
	chromeChanged      bool
	stateChanged       bool
	scaleChanged       bool
	scale              float32
	width, height      int32
	revokePresentation bool
}

func (w *window) applyManagedConfigureSize(snap wlConfigureState, oldBar, newBar int32) {
	w.height += newBar - oldBar
	if snap.width > 0 {
		w.width = snap.width
	}
	if snap.height > 0 {
		w.height = snap.height
	}
}

func (w *window) applyNormalConfigureSize(snap wlConfigureState, wasManaged bool, newBar int32) {
	if wasManaged && snap.hasToplevel && snap.width == 0 && w.normalWidth > 0 {
		w.width = w.normalWidth
	} else if snap.width > 0 {
		w.width = snap.width
	}
	if wasManaged && snap.hasToplevel && snap.height == 0 && w.normalHeight > 0 {
		w.height = w.normalHeight + newBar
	} else if snap.height > 0 {
		w.height = snap.height
	}
	if snap.hasToplevel && snap.width == 0 && w.current.hasBounds && w.current.boundsW > 0 && w.width > w.current.boundsW {
		minSurfW := int32(1)
		if !w.options.Resizable && w.normalWidth > 0 {
			minSurfW = w.normalWidth
		} else if w.minWidth > 0 {
			minSurfW = int32(w.minWidth)
		}
		w.width = max(minSurfW, w.current.boundsW)
	}
	if snap.hasToplevel && snap.height == 0 && w.current.hasBounds && w.current.boundsH > 0 && w.height > w.current.boundsH {
		minSurfH := int32(1) + newBar
		if !w.options.Resizable && w.normalHeight > 0 {
			minSurfH = w.normalHeight + newBar
		} else if w.minHeight > 0 {
			minSurfH = int32(w.minHeight) + newBar
		}
		w.height = max(minSurfH, w.current.boundsH)
	}
	w.normalWidth = max(1, w.width)
	w.normalHeight = max(1, w.height-newBar)
}

func (w *window) updateGeometryFromConfigure(snap, prev wlConfigureState, prevW, prevH, oldBar, newBar int32) {
	if w.panel != nil {
		if snap.width > 0 {
			w.width = snap.width
		}
		if snap.height > 0 {
			w.height = snap.height
		} else {
			w.height += newBar - oldBar
		}
		return
	}
	wasManaged := prev.maximized || prev.fullscreen || prev.tiled != 0
	nowManaged := w.current.maximized || w.current.fullscreen || w.current.tiled != 0
	if !wasManaged && nowManaged {
		w.normalWidth = max(1, prevW)
		w.normalHeight = max(1, prevH-oldBar)
	}
	if nowManaged {
		w.applyManagedConfigureSize(snap, oldBar, newBar)
		return
	}
	if !wasManaged || !snap.hasToplevel || snap.height != 0 || w.normalHeight <= 0 {
		if snap.height == 0 {
			w.height += newBar - oldBar
		}
	}
	w.applyNormalConfigureSize(snap, wasManaged, newBar)
}

func (w *window) commitConfigureState(snap wlConfigureState) configureNotifyPlan {
	if w.panel != nil {
		snap.csd = false
		snap.maximized = false
		snap.fullscreen = false
		snap.tiled = 0
	}
	wasConfigured := w.pacing.configured
	w.configureSeq++
	snap.seq = w.configureSeq

	prev := w.current
	prevW, prevH := w.width, w.height
	wasState := w.State()
	oldBar := int32(w.StandardTitleBarHeight())
	w.current = snap
	newBar := int32(w.StandardTitleBarHeight())
	chromeChanged := w.panel == nil && (prev.csd != w.current.csd || prev.maximized != w.current.maximized || prev.fullscreen != w.current.fullscreen)

	if (w.maxIntent == wlMaxSentEnter && w.current.maximized) || (w.maxIntent == wlMaxSentExit && !w.current.maximized) {
		w.maxIntent = wlMaxNone
	}
	if w.current.fullscreen {
		if w.fs.phase != wlFSExitSent && w.fs.phase != wlFSExitQueued && w.fs.phase != wlFSReenterQueued {
			w.fs = wlFSState{phase: wlFSIdle}
		}
	} else if w.fs.phase == wlFSExitSent {
		w.fs = wlFSState{phase: wlFSIdle}
	}

	w.updateGeometryFromConfigure(snap, prev, prevW, prevH, oldBar, newBar)

	scale := w.computeScale()
	scaleChanged := scale != w.scale
	w.scale = scale

	wasAllowed := w.pacing.allowed()
	w.pacing.configure(time.Now(), w.current.suspended)
	if w.inFlightPresents == 0 {
		w.reconcileSizeLimits(false)
	}
	switch {
	case !wasConfigured:
		if w.xdg != 0 {
			w.sendAck(snap.serial, false)
		}
		w.settledSeq = w.configureSeq
	case w.canReuseCommittedBuffer():
		w.sendAck(snap.serial, true)
		w.p.send(w.surface, 6)
		w.committedLimits = w.sentLimits
		w.settledSeq = w.configureSeq
		w.pendingBufferSeq = 0
	default:
		if !w.committedFrameMatchesCurrent() {
			w.pendingBufferSeq = w.configureSeq
		}
	}
	w.reconcile()
	w.notifyGen++
	return configureNotifyPlan{
		gen:                w.notifyGen,
		chromeChanged:      chromeChanged,
		stateChanged:       w.State() != wasState,
		scaleChanged:       scaleChanged,
		scale:              scale,
		width:              w.width,
		height:             w.height,
		revokePresentation: wasAllowed && !w.pacing.allowed(),
	}
}

func (w *window) dispatchConfigureNotifications(plan configureNotifyPlan) {
	stillLive := func() bool {
		return !w.closed && !w.hidden && w.notifyGen == plan.gen
	}
	if !stillLive() {
		return
	}
	if plan.chromeChanged {
		w.handler.TitleBarChanged()
		if !stillLive() {
			return
		}
	}
	if plan.stateChanged {
		w.handler.StateChanged()
		if !stillLive() {
			return
		}
	}
	if plan.scaleChanged && w.webHosts != nil {
		w.webHosts.SyncScale(plan.scale)
		if !stillLive() {
			return
		}
	}
	w.handler.Resized(float32(plan.width), float32(plan.height), plan.scale)
	if !stillLive() {
		return
	}
	if plan.revokePresentation {
		w.revokePresentation()
	}
}

func (w *window) applyConfigure(snap wlConfigureState) {
	plan := w.commitConfigureState(snap)
	w.dispatchConfigureNotifications(plan)
}

func (w *window) computeScale() float32 {
	if w.scale120 > 0 {
		return float32(w.scale120) / 120
	}
	var version uint32
	if w.p != nil && w.p.client != nil && w.p.client.version != nil {
		version = w.p.client.version(w.surface)
	}
	if version >= 6 {
		return float32(max(1, w.preferred))
	}
	scale := float32(1)
	if version >= 3 {
		for proxy := range w.outputs {
			if o := w.p.outputs[proxy]; o != nil {
				scale = max(scale, float32(o.scale))
			}
		}
	}
	return scale
}

func (w *window) updateSize() {
	if w.closed {
		return
	}
	scale := w.computeScale()
	oldScale := w.scale
	w.scale = scale
	if scale != oldScale {
		w.notifyGen++
		if w.webHosts != nil {
			w.webHosts.SyncScale(scale)
		}
	}
	w.handler.Resized(float32(w.width), float32(w.height), scale)
}
func (w *window) Size() (float32, float32, float32) {
	return float32(w.width), float32(w.height), w.scale
}

// BufferSize rounds half away from zero, using the protocol numerator
// directly so an exact half pixel survives conversion to the UI scale.
func (w *window) BufferSize() (int, int) {
	n := int64(w.scale120)
	if n == 0 {
		n = int64(w.scale) * 120
	}
	return int((int64(w.width)*n + 60) / 120), int((int64(w.height)*n + 60) / 120)
}
func (w *window) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{
		Kind:           platform.SurfaceWayland,
		WaylandDisplay: w.p.display,
		WaylandSurface: w.surface,
		Binder:         w.targetBinder(),
	}
}
func (w *window) SetTitle(title string) {
	changed := w.title != title
	w.title = title
	if !w.closed {
		if w.top != 0 {
			w.p.sendString(w.top, 2, title)
		}
		if changed {
			if state := w.accessibility; state != nil && state.root != nil {
				w.SetAccessibility(state.root)
				w.RequestFrame()
			}
		}
	}
}
func (w *window) Hide() {
	if w.panel != nil {
		w.panel.HidePanel()
		return
	}
	w.hideSurface()
}

func (w *window) acceptsVisibleInput() bool {
	return w != nil && !w.closed && !w.hidden && !w.retiringInput
}

func (w *window) stillHiding(hideGen uint64) bool {
	return !w.closed && w.hidden && w.inputGen == hideGen
}

func (w *window) exitFullscreenForHide(hideGen uint64) bool {
	if w.panel != nil {
		return w.stillHiding(hideGen)
	}
	if w.fs.phase == wlFSEnterQueued {
		w.fs = wlFSState{}
		if w.inFlightPresents == 0 && w.top != 0 {
			w.reconcileSizeLimits(false)
		}
		return w.stillHiding(hideGen)
	}
	if !(w.current.fullscreen || w.fs.phase == wlFSEnterSent || w.fs.phase == wlFSReenterQueued) {
		return w.stillHiding(hideGen)
	}
	wasMax := w.current.maximized || w.maxIntent == wlMaxSentEnter || w.maxIntent == wlMaxQueuedExit
	alreadySentExit := w.fs.phase == wlFSExitSent
	oldState := w.State()
	oldBar := int32(w.StandardTitleBarHeight())
	w.current.fullscreen = false
	w.current.maximized = false
	w.fs = wlFSState{}
	w.maxIntent = wlMaxNone
	if w.inFlightPresents > 0 {
		w.fs.phase = wlFSExitQueued
		if alreadySentExit {
			w.fs.phase = wlFSExitSent
		}
		if wasMax {
			w.maxIntent = wlMaxQueuedExit
		}
	} else if w.top != 0 {
		if !alreadySentExit {
			w.p.send(w.top, 12) // unset_fullscreen
		}
		if wasMax {
			w.p.send(w.top, 10) // unset_maximized
		}
		w.reconcileSizeLimits(false)
	}
	newBar := int32(w.StandardTitleBarHeight())
	if w.normalWidth > 0 && w.normalHeight > 0 {
		w.width = w.normalWidth
		w.height = w.normalHeight + newBar
	} else {
		w.height += newBar - oldBar
	}
	if oldBar != newBar {
		w.handler.TitleBarChanged()
		if !w.stillHiding(hideGen) {
			return false
		}
	}
	if w.State() != oldState {
		w.handler.StateChanged()
		if !w.stillHiding(hideGen) {
			return false
		}
	}
	w.updateSize()
	return w.stillHiding(hideGen)
}

func (w *window) hideSurface() {
	if w.hidden || w.closed {
		return
	}
	// Mark hidden up front so synchronous teardown callbacks (such as IME Preedit)
	// cannot re-enter hideSurface or re-enable text input on the hiding surface.
	w.hidden = true
	w.inputGen++
	w.notifyGen++
	hideGen := w.inputGen
	if w.p != nil {
		w.p.input.retireWindow(w, retireHide)
	} else {
		w.pressSeat, w.pressPointerID, w.pressSerial = 0, 0, 0
	}
	if !w.stillHiding(hideGen) || !w.exitFullscreenForHide(hideGen) {
		return
	}
	if w.accessibility != nil {
		w.accessibility.adapter.ClearAnnouncements()
	}
	w.syncAccessibilityFocus()
	w.cancelActivation()
	if !w.stillHiding(hideGen) {
		return
	}
	if w.inFlightPresents > 0 {
		w.unmapDeferred = true
	} else {
		w.performUnmap()
	}
	if !w.stillHiding(hideGen) {
		return
	}
	w.clock.resetPrediction()
	if w.handler != nil {
		w.handler.VisibilityChanged(false)
	}
}

func (w *window) performUnmap() {
	// Explicit unmapping is a lifecycle operation, independent of visual
	// scheduling. xdg-shell requires a NULL attachment to unmap a toplevel,
	// and tearing down the shell role ensures compositors (e.g. Weston) issue
	// a fresh xdg_surface.configure when the surface is remapped.
	if w.hasBuffer || w.initialSent {
		keepMax := !w.closed && (w.current.maximized || w.maxIntent == wlMaxSentEnter || w.maxIntent == wlMaxQueuedEnter)
		var trackFeedback bool
		if w.hasBuffer {
			if w.unmapFeedback != 0 {
				w.p.destroy(w.unmapFeedback)
				w.unmapFeedback = 0
			}
			w.p.send(w.surface, 1, 0, 0, 0)
			// Under wp_fifo_v1 + wp_commit_timing_v1 (e.g. Mesa 26.2 + Weston 16),
			// a trailing WSI wait_barrier commit can hold this NULL-buffer attach
			// in the compositor's per-surface transaction queue beyond wl_display.sync.
			// Attaching a wp_presentation_feedback to the NULL commit and immediately
			// superseding it with a bare commit after destroyRole ensures we receive
			// a terminal discarded/presented event only after the NULL attach applies.
			if w.p.presentation != 0 {
				if fb := w.p.create(w.p.presentation, 1, "wp_presentation_feedback", w.surface, 0); fb != 0 {
					w.unmapFeedback = fb
					trackFeedback = true
					w.p.listen(fb, func(op uint32, _ []uintptr) {
						if op != 1 && op != 2 {
							return
						}
						if w.unmapFeedback == fb {
							w.unmapFeedback = 0
						}
						w.p.destroy(fb)
						w.maybeFinishUnmap()
					})
				}
			}
			w.p.send(w.surface, 6)
			w.hasBuffer = false
			w.contentLost = true
		}
		w.detachChildrenParentOnUnmap()
		w.p.cancelWindowExports(w, false)
		w.p.releaseWindowActiveExports(w)
		w.destroyRole()
		if trackFeedback {
			w.p.send(w.surface, 6)
		}
		if keepMax {
			w.current.maximized = true
			w.maxIntent = wlMaxQueuedEnter
		}
		w.pacing.unmap()
		w.cancelFeedback()
		if w.unmapSync != 0 {
			w.p.destroy(w.unmapSync)
			w.unmapSync = 0
		}
		// All configures queued before the unmap belong to the old mapping.
		// Wait for the server to process it (and drain any queued NULL attach)
		// before creating the new role.
		sync := w.p.create(w.p.display, 0, "wl_callback", 0)
		w.unmapSync = sync
		w.p.listen(sync, func(_ uint32, _ []uintptr) {
			if w.unmapSync == sync {
				w.unmapSync = 0
			}
			w.p.destroy(sync)
			w.maybeFinishUnmap()
		})
	}
	if w.fs.phase == wlFSExitQueued || w.fs.phase == wlFSReenterQueued || w.fs.phase == wlFSExitSent {
		w.fs = wlFSState{}
	}
	if w.maxIntent == wlMaxQueuedExit {
		w.maxIntent = wlMaxNone
	}
}

func (w *window) Activate() {
	if w.panel != nil {
		w.panel.ShowAtTray(nil)
		return
	}
	w.activateSurface()
}

func (w *window) activateSurface() {
	if w.hidden && !w.closed {
		w.hidden = false
		w.inputGen++
		w.notifyGen++
		showGen := w.inputGen
		canceledDeferredUnmap := w.unmapDeferred
		w.unmapDeferred = false
		w.syncAccessibilityFocus()
		if !w.initialSent && !w.unmapPending() {
			w.deferred = wlConfigureState{}
			w.initialCommit()
		} else if w.deferred.hasSerial && !w.unmapPending() {
			snap := w.deferred
			w.deferred = wlConfigureState{}
			w.applyConfigure(snap)
		}
		if canceledDeferredUnmap && !w.closed && !w.hidden && w.initialSent && !w.unmapPending() {
			w.reattachVisibleChildren(false)
		}
		if !w.closed && !w.hidden && w.inputGen == showGen && w.handler != nil {
			w.handler.VisibilityChanged(true)
		}
		if w.acceptsVisibleInput() {
			w.applyCursorForSeats()
			w.syncTextInputForSeats()
		}
	}
	w.requestActivation()
}

func (w *window) Minimize() {
	if !w.hidden && !w.closed && !w.modalBlocked && w.options.Modal == platform.WindowModalityNone &&
		w.options.Kind != platform.WindowKindDialog && w.options.Kind != platform.WindowKindUtility &&
		w.top != 0 && w.supportsCapability(xdgCapabilityMinimize) {
		w.p.send(w.top, 13)
	}
}

func (w *window) ToggleMaximize() {
	if w.hidden || w.closed || w.modalBlocked || !w.options.Resizable ||
		w.options.Kind == platform.WindowKindDialog || w.options.Kind == platform.WindowKindUtility ||
		w.current.fullscreen || w.top == 0 || !w.supportsCapability(xdgCapabilityMaximize) {
		return
	}
	target := !w.current.maximized
	if w.maxIntent == wlMaxSentEnter {
		target = false
	} else if w.maxIntent == wlMaxSentExit {
		target = true
	}
	w.SetMaximized(target)
}

// SetSize implements platform.GeometryWindow.
func (w *window) SetSize(width, height float32) {
	if w.closed || w.panel != nil || w.State() != platform.WindowStateNormal || w.current.tiled != 0 {
		return
	}
	cw, ch := platform.ClampContentSize(width, height, w.minWidth, w.minHeight, w.maxWidth, w.maxHeight)
	if cw <= 0 || ch <= 0 {
		return
	}
	bar := int32(w.StandardTitleBarHeight())
	nw, nh := max(1, int32(cw)), max(1, int32(ch))
	if w.current.hasBounds && w.current.boundsW > 0 && nw > w.current.boundsW {
		nw = max(max(1, int32(w.minWidth)), w.current.boundsW)
	}
	if w.current.hasBounds && w.current.boundsH > 0 && nh+bar > w.current.boundsH {
		availH := max(1, w.current.boundsH-bar)
		nh = max(max(1, int32(w.minHeight)), availH)
	}
	surfW, surfH := nw, nh+bar
	if surfW == w.width && surfH == w.height && nw == w.normalWidth && nh == w.normalHeight {
		return
	}
	w.normalWidth, w.normalHeight = nw, nh
	w.width, w.height = surfW, surfH
	w.notifyGen++
	w.reconcile()
	w.updateSize()
	if !w.hidden && !w.closed {
		w.RequestFrame()
	}
}

// NormalSize implements platform.GeometryWindow.
func (w *window) NormalSize() (width, height float32) {
	return float32(w.normalWidth), float32(w.normalHeight)
}

// State implements platform.GeometryWindow. Wayland never reports WindowStateMinimized.
func (w *window) State() platform.WindowState {
	if w.panel != nil {
		return platform.WindowStateNormal
	}
	if w.current.fullscreen {
		return platform.WindowStateFullScreen
	}
	if w.current.maximized {
		return platform.WindowStateMaximized
	}
	return platform.WindowStateNormal
}

// SetMaximized implements platform.GeometryWindow.
func (w *window) SetMaximized(maximized bool) {
	if w.closed || w.hidden || w.panel != nil {
		return
	}
	if maximized && (w.modalBlocked || !w.options.Resizable || w.options.Kind == platform.WindowKindDialog || w.options.Kind == platform.WindowKindUtility) {
		return
	}
	if !w.supportsCapability(xdgCapabilityMaximize) {
		return
	}
	if maximized {
		if (w.current.maximized && w.maxIntent != wlMaxSentExit && w.maxIntent != wlMaxQueuedExit) ||
			(!w.current.maximized && (w.maxIntent == wlMaxSentEnter || w.maxIntent == wlMaxQueuedEnter)) {
			return
		}
		w.maxIntent = wlMaxQueuedEnter
	} else {
		if w.initialSent && ((!w.current.maximized && w.maxIntent != wlMaxSentEnter && w.maxIntent != wlMaxQueuedEnter) ||
			(w.current.maximized && (w.maxIntent == wlMaxSentExit || w.maxIntent == wlMaxQueuedExit))) {
			return
		}
		w.maxIntent = wlMaxQueuedExit
	}
	w.reconcile()
}

// SetFullScreen implements platform.GeometryWindow.
func (w *window) SetFullScreen(fullScreen bool) {
	if w.closed || w.hidden || w.panel != nil {
		return
	}
	if fullScreen && (w.modalBlocked || w.options.Kind == platform.WindowKindDialog || w.options.Kind == platform.WindowKindUtility) {
		return
	}
	if !w.supportsCapability(xdgCapabilityFullscreen) {
		return
	}
	if fullScreen {
		if w.fs.phase == wlFSEnterQueued || w.fs.phase == wlFSReenterQueued ||
			(w.fs.phase == wlFSEnterSent && w.fs.limitsRelaxed) {
			return
		}
		next := wlFSEnterQueued
		if w.current.fullscreen {
			if w.fs.phase == wlFSExitQueued {
				next = wlFSIdle
			} else if w.fs.phase != wlFSExitSent {
				return
			}
		} else if w.fs.phase == wlFSExitQueued {
			next = wlFSReenterQueued
		}
		w.fs = wlFSState{phase: next}
		w.reconcile()
		if w.inFlightPresents == 0 && (w.fs.phase == wlFSEnterQueued || w.fs.phase == wlFSReenterQueued) {
			w.RequestFrame()
		}
		return
	}
	if !w.initialSent {
		w.fs = wlFSState{}
		return
	}
	if w.fs.phase == wlFSEnterQueued {
		w.fs = wlFSState{}
		w.reconcile()
		return
	}
	if w.fs.phase == wlFSReenterQueued || w.current.fullscreen || w.fs.phase == wlFSEnterSent {
		if w.fs.phase == wlFSExitSent || w.fs.phase == wlFSExitQueued {
			return
		}
		w.fs = wlFSState{phase: wlFSExitQueued}
		w.reconcile()
		return
	}
	if w.fs.limitsRelaxed || !w.fs.deadline.IsZero() {
		w.fs.limitsRelaxed = false
		w.fs.deadline = time.Time{}
		w.reconcile()
	}
}

// Placement implements platform.GeometryWindow (always empty on Wayland).
func (w *window) Placement() string { return "" }
func (w *window) retire() {
	p := w.p
	w.closed = true
	w.inputGen++
	w.notifyGen++
	w.unmapDeferred = false
	w.fs.deadline = time.Time{}
	w.pacing = framePacing{}
	if w.panel != nil {
		relinkPanel(nil, w.panel)
	}
	if p != nil {
		delete(p.windows, w.surface)
		for _, proxy := range [8]uintptr{
			w.surface,
			w.fractional,
			w.xdg,
			w.top,
			w.decoration,
			w.activationRequest,
			w.unmapFeedback,
			w.unmapSync,
		} {
			p.unlisten(proxy)
		}
		p.feedbackMu.Lock()
		w.feedbackDisabled = true
		p.unlistenFeedbackLocked(w.callback)
		for fb := range w.feedback {
			p.unlistenFeedbackLocked(fb)
		}
		p.feedbackMu.Unlock()
	}
	w.detachTreeOnClose()
	if p != nil {
		p.cancelWindowExports(w, true)
		p.releaseWindowActiveExports(w)
	}
	w.closeWebHosts()
	w.closeAccessibility()
	w.cancelActivation()
	if p != nil {
		p.input.windowClosed(w)
	}
}

func (w *window) Close() {
	if w.closed || w.p.ffiTripped() {
		return
	}
	w.retire()
	if w.p.ffiTripped() {
		return
	}
	w.handler.Closed()
	w.destroyPending = true
	w.p.trackPendingDestroy(w)
	w.finishDestroy()
}

// HoldDestroy implements platform.DeferredDestroy. Must be called on the UI
// thread; the returned release function may be called from any goroutine.
func (w *window) HoldDestroy() func() {
	if w.destroyed || w.p.isShuttingDown() || w.p.renderAbandoned.Load() || w.p.ffiTripped() {
		return nil
	}
	w.destroyHolds.Add(1)
	w.p.activeDestroyHolds.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			zero := w.destroyHolds.Add(-1) == 0
			w.p.activeDestroyHolds.Add(-1)
			if zero {
				w.p.Post(w.finishDestroy)
			}
		})
	}
}

func (w *window) finishDestroy() {
	if w.destroyed || !w.destroyPending || w.destroyHolds.Load() != 0 {
		return
	}
	if !w.p.renderAbandoned.Load() && !w.p.isAbandoning() && !w.p.ffiTripped() &&
		w.p.isShuttingDown() && w.p.activeDestroyHolds.Load() > 0 {
		// Keep w queued in pendingDestroys while sibling holds are still active
		// so shutdown's final FlushPendingDestroys can still destroy its native
		// surface and wrapper once activeDestroyHolds reaches zero.
		return
	}
	w.destroyed = true
	w.p.untrackPendingDestroy(w)
	delete(w.p.windows, w.surface)
	if w.p.skipNativeCleanup() {
		return
	}
	w.destroyObjects()
}
func (w *window) clearWindowFeedbackLocked() {
	for f := range w.feedback {
		w.p.destroyFeedbackLocked(f)
		delete(w.feedback, f)
	}
}

func (w *window) cancelFeedback() {
	w.p.feedbackMu.Lock()
	defer w.p.feedbackMu.Unlock()
	w.p.destroyFeedbackLocked(w.callback)
	w.callback = 0
	w.clearWindowFeedbackLocked()
}
func (w *window) destroyObjects() {
	delete(w.p.windows, w.surface)
	if w.unmapSync != 0 {
		w.p.destroy(w.unmapSync)
		w.unmapSync = 0
	}
	if w.unmapFeedback != 0 {
		w.p.destroy(w.unmapFeedback)
		w.unmapFeedback = 0
	}
	w.cancelFeedback()
	w.p.destroyWrapper(w.surfaceWrapper)
	w.surfaceWrapper = 0
	w.destroyRole()
	for _, proxy := range []*uintptr{&w.fractional, &w.viewport, &w.surface} {
		if *proxy != 0 {
			w.p.release(*proxy, 0)
			*proxy = 0
		}
	}
}
func (*window) SetKeyCapture(bool) {}

func (w *window) StandardTitleBarHeight() float32 {
	if w.panel == nil && w.current.csd && !w.current.fullscreen {
		return platform.LinuxTitleBarStandardHeight
	}
	return 0
}
func (*window) TitleBarArea() platform.TitleBarArea { return platform.TitleBarArea{} }

func (w *window) SetTitleBarDirection(rightToLeft bool) {
	w.titleBarRightToLeft = rightToLeft
}

func (w *window) DrawnControls() (left, right []platform.WindowControl, style platform.WindowControlStyle) {
	if w.panel == nil && w.current.csd && !w.current.fullscreen {
		left, right = w.p.settings.TitleBar.Controls(w.options.Resizable, w.titleBarRightToLeft)
		left = linuxdesktop.FilterControlsForWindow(left, w.options.Kind, w.options.Modal)
		right = linuxdesktop.FilterControlsForWindow(right, w.options.Kind, w.options.Modal)
	}
	return left, right, platform.WindowControlStyleGNOME
}
func (w *window) Maximized() bool { return w.State() == platform.WindowStateMaximized }
func (*window) NativeControlBounds() (platform.Rect, platform.Rect) {
	return platform.Rect{}, platform.Rect{}
}
func (*window) PlaceControls(platform.Rect, platform.Rect) {}
func (w *window) BeginMove() {
	if !w.modalBlocked && w.pressSeat != 0 && w.top != 0 {
		w.p.send(w.top, 5, w.pressSeat, uintptr(w.pressSerial))
	}
}
func (w *window) TitleBarGesture(g platform.TitleBarGesture, x, y float32) {
	if w.modalBlocked {
		return
	}
	switch w.p.settings.TitleBar.Action(g) {
	case linuxdesktop.TitleBarActionToggleMaximize:
		w.ToggleMaximize()
	case linuxdesktop.TitleBarActionMinimize:
		w.Minimize()
	case linuxdesktop.TitleBarActionMenu:
		if w.pressSeat != 0 && w.top != 0 && w.supportsCapability(xdgCapabilityWindowMenu) {
			w.p.send(w.top, 4, w.pressSeat, uintptr(w.pressSerial), uintptr(int32(x)), uintptr(int32(y)))
		}
	}
}
func (w *window) pointerChrome(seat uintptr, serial uint32, e platform.PointerEvent, region platform.WindowRegion) bool {
	isRelease := e.Phase == platform.PointerUp || e.Phase == platform.PointerLeave || e.Phase == platform.PointerCancel
	if isRelease || w.modalBlocked {
		if seat == w.pressSeat && e.PointerID == w.pressPointerID {
			w.pressSeat, w.pressSerial, w.pressPointerID = 0, 0, 0
		}
		return false
	}
	if w.panel != nil || !w.current.csd || e.Phase != platform.PointerDown {
		return false
	}
	if w.pressSeat != 0 && (w.pressSeat != seat || w.pressPointerID != e.PointerID) {
		return false
	}
	w.pressSeat, w.pressSerial, w.pressPointerID = seat, serial, e.PointerID
	if e.Button != platform.PointerButtonPrimary || (region != platform.WindowRegionClient && region != platform.WindowRegionMove) {
		return false
	}
	edge := w.resizeEdgeAt(e.X, e.Y)
	if edge == linuxdesktop.ResizeEdgeNone {
		return false
	}
	if w.top != 0 {
		w.p.send(w.top, 6, seat, uintptr(serial), uintptr(edge))
	}
	w.pressSeat, w.pressSerial, w.pressPointerID = 0, 0, 0
	return true
}
