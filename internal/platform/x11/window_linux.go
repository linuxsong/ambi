//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

const (
	x11MaxSize              = 32767
	netWMStateRemove        = 0
	netWMStateAdd           = 1
	x11NormalCandidateGrace = 20 * time.Millisecond
	x11FullscreenTimeout    = 200 * time.Millisecond
	x11PendingResizeTimeout = 200 * time.Millisecond
	x11WithdrawTimeout      = 180 * time.Millisecond
)

const windowEventMask = maskKeyPress | maskKeyRelease | maskButtonPress | maskButtonRelease |
	maskEnterWindow | maskLeaveWindow | maskPointerMotion | maskExposure | maskVisibilityChange | maskStructure | maskFocusChange | maskPropertyChange

const cwCursor = 1 << 14

type x11Size struct {
	w, h uint32
}

type x11MapPhase uint8

const (
	x11MapHidden x11MapPhase = iota
	x11MapWithdrawing
	x11MapMapping
	x11MapMapped
)

type x11MappingState struct {
	phase            x11MapPhase
	generation       uint64
	mapSerial        uint64
	withdrawDeadline time.Time
	wmManaged        bool                 // true once PropertyNotify(WM_STATE=Normal/Iconic) arrives in this generation
	pendingState     platform.WindowState // desired initial/remap state applied after MapNotify + wmManaged
	pendingMax       int8                 // +1/-1 SetMaximized queued before MapNotify
	pendingFS        int8                 // +1/-1 SetFullScreen queued before MapNotify
}

type x11ObservedWM struct {
	wmHidden     bool
	wmMaximized  bool
	wmFullscreen bool
	icccmIconic  bool
}

type x11StateIntent struct {
	maxDir      int8 // 1=enter, -1=exit awaiting _NET_WM_STATE
	fsDir       int8 // 1=enter, -1=exit awaiting _NET_WM_STATE
	fsRelaxed   bool
	maxDeadline time.Time
	fsDeadline  time.Time
}

type x11PendingResize struct {
	target   x11Size
	deadline time.Time
}

type x11NormalCandidate struct {
	size       x11Size
	generation uint64
	deadline   time.Time
	active     bool
}

type x11HintState struct {
	hasHints   bool
	fixed      bool
	suspendMax bool
	hasPos     bool
	minW, minH int32
	maxW, maxH int32
	x, y       int32
	winGravity int32
}

type x11PlacementState struct {
	pending      string
	saved        string
	hintActive   bool
	frameFitted  bool
	hintX, hintY int32
	lastOuter    x11Point
	hasLastOuter bool
	movePending  bool
}

var _ platform.WindowDisplay = (*window)(nil)

type window struct {
	p  *plat
	h  platform.Handler
	id uint64
	ic uintptr

	decoration    *windowDecoration // only Overlay windows with EWMH move/resize
	accessibility *windowAccessibility
	panel         *trayPanel
	title         string

	// Minimal geometry/mapping state table (D2572, 9 entries <= 15):
	// 1. mapping: phase (Hidden/Withdrawing/Mapping/Mapped), generation, mapSerial, withdrawDeadline, wmManaged, pending* intents.
	// 2. observed: WM-reported _NET_WM_STATE (wmHidden/wmMaximized/wmFullscreen) & ICCCM WM_STATE; cleared by client Hide.
	// 3. intent: directional maximize/fullscreen transitions (maxDir/fsDir/fsRelaxed/maxDeadline/fsDeadline).
	// 4. currentSize/normalGeom: physical active & WindowStateNormal sizes.
	// 5. pendingResize: active SetSize target & 200ms confirmation deadline.
	// 6. normalCandidate: 20ms debounced external resize candidate in Normal state.
	// 7. lastHints: last published WM_NORMAL_HINTS snapshot.
	// 8. hidden: client-explicit Hide or WindowOptions.Hidden withdrawal until Activate (takes precedence over observed).
	// 9. placement: opaque placement cache (pending/saved), initial WM position hints, and outer-move coalescing.
	currentSize     x11Size // physical size
	normalGeom      x11Size // physical content size in WindowStateNormal
	pendingResize   x11PendingResize
	normalCandidate x11NormalCandidate
	lastHints       x11HintState
	placement       x11PlacementState
	minWidth        float32
	minHeight       float32
	maxWidth        float32
	maxHeight       float32
	kind            platform.WindowKind
	modality        platform.WindowModality
	resizable       bool
	parent          *window
	children        []*window

	state                platform.WindowState
	mapping              x11MappingState
	observed             x11ObservedWM
	intent               x11StateIntent
	hidden               bool // withdrawn by Hide, or created with WindowOptions.Hidden, until Activate
	needsInitialCenter   bool
	modalBlocked         bool
	occlusion            x11OcclusionState
	focused              bool
	closed               bool
	destroyPending       bool
	destroyed            bool
	destroyHolds         atomic.Int32
	frameRequested       bool
	contentLost          bool // a completed Expose batch awaits frame delivery
	resizePending        bool
	displaySyncPending   bool
	lastDisplayID        string
	publishAccessibility bool
	nextFrame            time.Time     // when a requested frame may be delivered (see nextFrameDue)
	interval             time.Duration // frame interval at the display's refresh rate
	rateStale            bool          // interval must be queried again (moved, resized, CRTCs changed)
	cursor               platform.Cursor
	clicks               clickCounter
	buttons              platform.PointerButtons
	downClicks           [platform.PointerButtonCount]int // click count of the press, repeated on release
	motionTime           uint64                           // server time of the earliest MotionNotify coalesced into the next one; 0 when none

	textActive   bool
	textID       string // accessibility / legacy ID of the active text field
	textFieldKey uint64 // non-zero monotonic IME session key (D4672)
	textResetSeq uint32 // last CompositionResetSeq within session
	textInputSeq uint64 // monotonic revision incremented on every SetTextInput
	imSessionGen uint64 // monotonic IME session generation (session switch/reset, FocusOut, IC recreate/destroy)
	secure       bool   // the active field is a password field: keys bypass the input method
	icFocused    bool
	spotValid    bool   // spot has been sent to the current ic
	spot         xPoint // IME spot of the active text field (physical pixels)
	// Requests that wait for the input method's reply, issued by syncIM
	// (see there) rather than where they arise.
	focusPending, resetPending, spotPending bool
	resetDraining                           bool // XmbResetIC itself queued events from the previous field

	preedit        []rune                // on-the-spot composition (see preedit_linux.go)
	preeditCaret   int                   // in runes
	preeditDirty   bool                  // changed since last reported
	preeditFromXIM bool                  // latest dirty preedit update originated from XIM callback
	webHosts       *linuxwpe.WindowHosts // lazy WPE WebView hosts (see webview_linux.go)
	xdnd           xdndDragState
}

// NewWindow implements platform.Platform.
func (p *plat) NewWindow(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
	if h == nil {
		return nil, errors.New("x11: nil window handler")
	}
	if p.isQuitting() {
		return nil, errors.New("x11: platform has stopped")
	}
	parent, err := validateWindowCreationOptions(p, opts)
	if err != nil {
		return nil, err
	}
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight)
	lw, lh := opts.Width, opts.Height
	if !isFinitePos32(lw) {
		lw = 800
	}
	if !isFinitePos32(lh) {
		lh = 600
	}
	lw, lh = platform.ClampContentSize(lw, lh, minW, minH, maxW, maxH)
	pw, ph := physical(lw, p.scale), physical(lh, p.scale)
	initState := normalizeInitialWindowState(opts)

	x, dpy := p.x, p.dpy
	w := &window{
		p: p, h: h, currentSize: x11Size{w: pw, h: ph}, normalGeom: x11Size{w: pw, h: ph},
		minWidth: minW, minHeight: minH, maxWidth: maxW, maxHeight: maxH,
		kind: opts.Kind, modality: opts.Modal, resizable: opts.Resizable, rateStale: true,
		mapping:   x11MappingState{generation: 1, pendingState: initState},
		occlusion: x11OcclusionState{composited: p.composited},
	}
	attrs := xSetWindowAttributes{EventMask: windowEventMask, Cursor: p.cursor(platform.CursorDefault)}
	w.id = x.createWindow(dpy, p.root, 0, 0, pw, ph, 0, 0, classInputOut, 0, cwEventMask|cwCursor, &attrs)
	if w.id == 0 {
		return nil, errors.New("x11: XCreateWindow failed")
	}
	if p.xi != nil {
		p.xi.selectWindow(dpy, w.id, x.free)
	}
	protocols := p.atoms.wmDeleteWindow
	x.setWMProtocols(dpy, w.id, &protocols, 1)
	w.initXDND()
	w.setClass()
	w.SetTitle(opts.Title)
	w.initDecoration(opts)
	w.createIC()
	if parent != nil {
		w.attachToParentModel(parent)
	}
	w.applyWindowRoleHints()
	restoreStr := ""
	if _, ok := decodeX11Placement(opts.Placement); ok {
		w.placement.pending = opts.Placement
		restoreStr = opts.Placement
	}
	w.needsInitialCenter = parent != nil && restoreStr == ""
	if opts.Hidden {
		w.hidden = true
		w.occlusion.hidden = true
	}
	_, initWork, initFrame := w.applyRestorePlacementBeforeShow(restoreStr)
	if !w.hidden && w.needsInitialCenter {
		w.needsInitialCenter = false
		if posWork, ok := w.centerOverParentBeforeMap(initFrame); ok {
			initWork = posWork
		}
	}
	w.reconcileHintsWith(initWork, initFrame)
	if !w.hidden {
		w.mapping.phase = x11MapMapping
		w.mapWithSerial()
	}
	x.flush(dpy)
	p.windows[w.id] = w
	p.order = append(p.order, w)
	w.initAccessibility()
	return w, nil
}

func (w *window) setClass() {
	name := filepath.Base(os.Args[0])
	if name == "" || name == "." || name == "/" {
		name = "ambi"
	}
	class := w.p.identity.ID
	if class == "" {
		r, size := utf8.DecodeRuneInString(name)
		class = string(unicode.ToUpper(r)) + name[size:]
	}
	data := []byte(name + "\x00" + class + "\x00")
	w.p.x.changeProperty(w.p.dpy, w.id, xaWMClass, xaString, 8, propModeReplace, &data[0], int32(len(data)))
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

func (w *window) isMapped() bool { return w.mapping.phase == x11MapMapped }

func (w *window) mapWithSerial() {
	if w.p.x.nextRequest != nil {
		w.mapping.mapSerial = w.p.x.nextRequest(w.p.dpy)
	} else {
		w.mapping.mapSerial = 0
	}
	w.p.x.mapWindow(w.p.dpy, w.id)
}

func (w *window) staleMapEvent(ev *xEvent) bool {
	s := ev.any().Serial
	return s != 0 && w.mapping.mapSerial != 0 && s < w.mapping.mapSerial
}

func (w *window) stateTransitionActive() bool {
	return w.intent.fsRelaxed || !w.intent.fsDeadline.IsZero() || !w.intent.maxDeadline.IsZero()
}

func (w *window) queueMappingIntent(slot *int8, enable bool) bool {
	if w.isMapped() && (w.mapping.wmManaged || !w.p.supportsEWMHState()) {
		return false
	}
	if w.mapping.phase != x11MapHidden {
		*slot = -1
		if enable {
			*slot = 1
		}
	}
	return true
}

func (w *window) nextTimeout(now time.Time) time.Time {
	var due time.Time
	for _, t := range [...]time.Time{
		w.mapping.withdrawDeadline,
		w.normalCandidate.deadline,
		w.pendingResize.deadline,
		w.intent.maxDeadline,
		w.intent.fsDeadline,
	} {
		if !t.IsZero() && (due.IsZero() || t.Before(due)) {
			due = t
		}
	}
	_ = now
	return due
}

func (w *window) expireTimeouts(now time.Time) {
	if w.mapping.phase == x11MapWithdrawing && !w.mapping.withdrawDeadline.IsZero() && !now.Before(w.mapping.withdrawDeadline) {
		w.completeWithdraw()
	}
	if !w.intent.maxDeadline.IsZero() && !now.Before(w.intent.maxDeadline) {
		w.intent.maxDeadline = time.Time{}
	}
	if !w.intent.fsDeadline.IsZero() && !now.Before(w.intent.fsDeadline) {
		w.expireFullscreenTimeout()
	}
	if w.pendingResize.target != (x11Size{}) && !now.Before(w.pendingResize.deadline) {
		w.expirePendingResize()
	}
	if w.normalCandidate.active && !now.Before(w.normalCandidate.deadline) {
		w.tryCommitNormalCandidate(true)
	}
}

func (w *window) expireFullscreenTimeout() {
	w.intent.fsDeadline = time.Time{}
	if w.panel != nil || w.closed {
		return
	}
	// Restore ordinary/fixed size hints and end same-direction enter debouncing
	// while keeping fsDir so SetFullScreen(!fs) still emits _NET_WM_STATE_REMOVE/ADD.
	if w.intent.fsRelaxed && !w.observed.wmFullscreen {
		w.intent.fsRelaxed = false
		w.reconcileHints()
	}
}

func (w *window) expirePendingResize() {
	if w.pendingResize.target == (x11Size{}) {
		return
	}
	w.pendingResize = x11PendingResize{}
	if w.panel != nil || w.closed || w.hidden || !w.isMapped() {
		return
	}
	if w.state == platform.WindowStateNormal && !w.stateTransitionActive() && w.currentSize != (x11Size{}) && w.currentSize != w.normalGeom {
		w.normalGeom = w.currentSize
		w.reconcileHints()
		lw, lh, s := w.Size()
		w.h.Resized(lw, lh, s)
		return
	}
	w.reconcileHints()
}

func (w *window) tryCommitNormalCandidate(refreshWM bool) {
	if !w.normalCandidate.active {
		return
	}
	cand := w.normalCandidate
	w.normalCandidate = x11NormalCandidate{}
	if w.panel != nil || w.closed || w.hidden || !w.isMapped() || cand.generation != w.mapping.generation {
		return
	}
	if refreshWM {
		w.refreshWMState()
		w.refreshICCCMState(false, false)
	}
	if w.state != platform.WindowStateNormal || w.stateTransitionActive() || w.pendingResize.target != (x11Size{}) {
		return
	}
	if w.normalGeom != cand.size {
		w.normalGeom = cand.size
		w.reconcileHints()
		w.refreshPlacement(false)
		lw, lh, s := w.Size()
		w.h.Resized(lw, lh, s)
	} else {
		w.refreshPlacement(false)
	}
}

func (w *window) prepareStateTransition() {
	if w.panel != nil || w.closed || w.hidden {
		return
	}
	w.refreshWMState()
	w.refreshICCCMState(false, false)
	if w.normalCandidate.active {
		w.tryCommitNormalCandidate(false)
	}
}

func (w *window) desiredHints(work x11Rect, frame platform.FrameInsets) x11HintState {
	if w.panel != nil {
		return x11HintState{}
	}
	var out x11HintState
	suspendMax := w.observed.wmFullscreen || w.intent.fsRelaxed
	if !w.resizable && !suspendMax {
		sz := w.normalGeom
		if w.pendingResize.target != (x11Size{}) {
			sz = w.pendingResize.target
		} else if sz.w == 0 || sz.h == 0 {
			sz = w.currentSize
		}
		pw, ph := int32(sz.w), int32(sz.h)
		out = x11HintState{
			hasHints:   pw > 0 || ph > 0,
			fixed:      true,
			suspendMax: false,
			minW:       pw, minH: ph, maxW: pw, maxH: ph,
		}
	} else {
		var minW, minH, maxW, maxH int32
		if w.minWidth > 0 || w.minHeight > 0 {
			minW = int32(physical(w.minWidth, w.p.scale))
			minH = int32(physical(w.minHeight, w.p.scale))
		}
		if !suspendMax && (w.maxWidth > 0 || w.maxHeight > 0) {
			if w.maxWidth > 0 {
				maxW = int32(physical(w.maxWidth, w.p.scale))
				if (minW > 0 || minH > 0) && maxW < minW {
					maxW = minW
				}
			} else {
				maxW = x11MaxSize
			}
			if w.maxHeight > 0 {
				maxH = int32(physical(w.maxHeight, w.p.scale))
				if (minW > 0 || minH > 0) && maxH < minH {
					maxH = minH
				}
			} else {
				maxH = x11MaxSize
			}
		}
		out = x11HintState{
			hasHints:   minW > 0 || minH > 0 || maxW > 0 || maxH > 0,
			fixed:      false,
			suspendMax: suspendMax,
			minW:       minW, minH: minH, maxW: maxW, maxH: maxH,
		}
	}
	if out.minW > 0 || out.minH > 0 {
		if work.empty() {
			work = w.effectiveWorkArea()
		}
		if !work.empty() {
			out.minW, out.minH, out.maxW, out.maxH = x11ClampHintsToWorkArea(
				out.minW, out.minH, out.maxW, out.maxH, work, frame, out.fixed,
			)
			out.hasHints = out.minW > 0 || out.minH > 0 || out.maxW > 0 || out.maxH > 0
		}
	}
	if w.placement.hintActive {
		out.hasPos = true
		out.x = w.placement.hintX
		out.y = w.placement.hintY
		out.winGravity = x11NorthWestGrav
		out.hasHints = true
	}
	return out
}

func (w *window) effectiveWorkArea() x11Rect {
	displays := w.p.queryDisplays()
	if len(displays) == 0 {
		return x11Rect{}
	}
	if w.hidden && w.placement.pending != "" {
		if s, ok := decodeX11Placement(w.placement.pending); ok {
			if idx := x11MatchDisplayIndex(s, displays); idx >= 0 {
				return displays[idx].work
			}
		}
	}
	var ox, oy int32
	var hasOrigin bool
	if w.placement.hintActive {
		ox, oy, hasOrigin = w.placement.hintX, w.placement.hintY, true
	} else if w.isMapped() {
		var p x11Point
		p, hasOrigin = w.outerOrigin()
		ox, oy = p.x, p.y
	}
	var probe x11Rect
	if hasOrigin {
		ext, _ := w.frameExtents()
		probe = x11Rect{x: ox, y: oy, width: int32(w.currentSize.w) + int32(ext.Left+ext.Right), height: int32(w.currentSize.h) + int32(ext.Top+ext.Bottom)}
	}
	return displays[x11PickBestDisplayIndex(probe, displays)].work
}

// reconcileHints idempotently publishes WM_NORMAL_HINTS derived from limits,
// Resizable fixed sizing, fullscreen relaxation, and initial placement hints.
func (w *window) reconcileHints() {
	ext, _ := w.frameExtents()
	w.reconcileHintsWith(x11Rect{}, ext)
}

func (w *window) reconcileHintsWith(work x11Rect, frame platform.FrameInsets) {
	if w.closed || w.panel != nil {
		return
	}
	want := w.desiredHints(work, frame)
	if want == w.lastHints {
		return
	}
	var hints xSizeHints
	if want.minW > 0 || want.minH > 0 {
		hints.Flags |= pMinSize
		hints.MinWidth, hints.MinHeight = want.minW, want.minH
	}
	if want.maxW > 0 || want.maxH > 0 {
		hints.Flags |= pMaxSize
		hints.MaxWidth, hints.MaxHeight = want.maxW, want.maxH
	}
	if want.hasPos {
		hints.Flags |= usPosition | pPosition | pWinGravity
		hints.X, hints.Y = want.x, want.y
		hints.WinGravity = want.winGravity
	}
	if hints.Flags != 0 || w.lastHints.hasHints {
		w.p.x.setWMNormalHints(w.p.dpy, w.id, &hints)
	}
	w.lastHints = want
}

// createIC creates the window's XIM input context and adds the events the
// input method needs to the window's mask. The context is focused, and gets
// the IME spot, while the window is focused and a text field is active
// (SetTextInput); a recreated context (reopenIM) picks both up again.
func (w *window) createIC() {
	p := w.p
	w.imSessionGen++
	w.icFocused, w.spotValid = false, false
	w.clearPreedit()
	if p.im == 0 {
		return
	}
	p.imCall("create context", func() {
		if p.imStyle&ximPreeditCallbacks != 0 {
			if w.ic = w.createOnTheSpotIC(); w.ic == 0 {
				p.imStyle = ximPreeditNothing | ximStatusNothing
			}
		}
		if w.ic == 0 {
			w.ic = p.x.createIC(p.im,
				cPtr(xnInputStyle), ximPreeditNothing|ximStatusNothing,
				cPtr(xnClientWindow), uintptr(w.id),
				cPtr(xnFocusWindow), uintptr(w.id), 0, 0, 0)
		}
	})
	if w.ic == 0 {
		imTrace("ic window=%d: create failed", w.id)
		return
	}
	imTrace("ic window=%d style=%s", w.id, styleName(p.imStyle))
	filter := new(uint64) // C long; heap-allocated because C writes through it
	p.imCall("create context", func() {
		if p.x.getICValues(w.ic, cPtr(xnFilterEvents), filter, 0) == 0 {
			p.x.selectInput(p.dpy, w.id, windowEventMask|int64(*filter))
		}
		p.x.unsetICFocus(w.ic)
	})
	w.spotPending = w.textActive
	w.updateICFocus()
}

// destroyIC releases the window's input context.
func (w *window) destroyIC() {
	w.imSessionGen++
	if w.ic != 0 {
		if !w.p.skipNativeCleanup() && w.p.x != nil && w.p.x.destroyIC != nil {
			w.p.imCall("destroy context", func() { w.p.x.destroyIC(w.ic) })
		}
		w.ic = 0
	}
	w.icFocused, w.spotValid = false, false
	w.focusPending, w.resetPending, w.spotPending = false, false, false
	w.resetDraining = false
	w.clearPreedit()
}

// Target implements platform.Window.
func (w *window) Target() platform.SurfaceTarget {
	if w.closed {
		return platform.SurfaceTarget{}
	}
	return platform.SurfaceTarget{Kind: platform.SurfaceXlib, XDisplay: w.p.dpy, XWindow: w.id}
}

// Size implements platform.Window.
func (w *window) Size() (width, height, scale float32) {
	s := w.p.scale
	return float32(w.currentSize.w) / s, float32(w.currentSize.h) / s, s
}

// SetTitle implements platform.Window: _NET_WM_NAME in UTF-8 plus the
// legacy WM_NAME (STRING when ASCII, UTF8_STRING otherwise).
func (w *window) SetTitle(title string) {
	if w.closed {
		return
	}
	p := w.p
	data := []byte(title)
	legacy := p.atoms.utf8String
	if isASCII(title) {
		legacy = xaString
	}
	for _, prop := range []struct{ name, typ uint64 }{
		{p.atoms.netWMName, p.atoms.utf8String},
		{p.atoms.netWMIconName, p.atoms.utf8String},
		{xaWMName, legacy},
		{xaWMIconName, legacy},
	} {
		p.x.changeProperty(p.dpy, w.id, prop.name, prop.typ, 8, propModeReplace, bytePtr(data), int32(len(data)))
	}
	p.x.flush(p.dpy)
	if w.title != title {
		w.title = title
		if state := w.accessibility; state != nil && state.root != nil {
			w.SetAccessibility(state.root)
			w.RequestFrame()
		}
	}
}

var _ platform.Occlusion = (*window)(nil)
var _ platform.GeometryWindow = (*window)(nil)

// SetSize implements platform.GeometryWindow.
func (w *window) SetSize(width, height float32) {
	if w.closed || w.panel != nil || w.state != platform.WindowStateNormal {
		return
	}
	if !isFinitePos32(width) || !isFinitePos32(height) {
		return
	}
	cw, ch := platform.ClampContentSize(width, height, w.minWidth, w.minHeight, w.maxWidth, w.maxHeight)
	if cw <= 0 || ch <= 0 {
		return
	}
	sz := x11Size{w: physical(cw, w.p.scale), h: physical(ch, w.p.scale)}
	if w.hidden {
		if sz == w.currentSize && sz == w.normalGeom {
			return
		}
		w.pendingResize = x11PendingResize{}
		w.normalCandidate = x11NormalCandidate{}
		w.normalGeom = sz
		w.currentSize = sz
		w.reconcileHints()
		w.p.x.resizeWindow(w.p.dpy, w.id, sz.w, sz.h)
		w.p.x.flush(w.p.dpy)
		lw, lh, s := w.Size()
		w.h.Resized(lw, lh, s)
		return
	}
	if (w.pendingResize.target == (x11Size{}) && sz == w.currentSize && sz == w.normalGeom) || w.pendingResize.target == sz {
		return
	}
	w.normalCandidate = x11NormalCandidate{}
	w.pendingResize = x11PendingResize{target: sz, deadline: time.Now().Add(x11PendingResizeTimeout)}
	w.reconcileHints()
	w.p.x.resizeWindow(w.p.dpy, w.id, sz.w, sz.h)
	w.p.x.flush(w.p.dpy)
}

// NormalSize implements platform.GeometryWindow.
func (w *window) NormalSize() (width, height float32) {
	return w.logical(int32(w.normalGeom.w)), w.logical(int32(w.normalGeom.h))
}

// State implements platform.GeometryWindow.
func (w *window) State() platform.WindowState {
	if w.panel != nil {
		return platform.WindowStateNormal
	}
	return w.state
}

// SetMaximized implements platform.GeometryWindow.
func (w *window) SetMaximized(maximized bool) {
	if w.closed || w.hidden || w.panel != nil || w.state == platform.WindowStateMinimized {
		return
	}
	if maximized && (w.modalBlocked || !w.resizable || w.kind == platform.WindowKindDialog || w.kind == platform.WindowKindUtility) {
		return
	}
	if w.queueMappingIntent(&w.mapping.pendingMax, maximized) {
		return
	}
	w.prepareStateTransition()
	if maximized {
		if (w.observed.wmMaximized && w.intent.maxDir >= 0) ||
			(!w.observed.wmMaximized && w.intent.maxDir > 0 && !w.intent.maxDeadline.IsZero()) {
			return
		}
		w.intent.maxDir = 1
		if w.observed.wmMaximized {
			w.intent.maxDeadline = time.Time{}
		} else {
			w.intent.maxDeadline = time.Now().Add(x11FullscreenTimeout)
		}
	} else {
		if (!w.observed.wmMaximized && w.intent.maxDir <= 0) ||
			(w.observed.wmMaximized && w.intent.maxDir < 0 && !w.intent.maxDeadline.IsZero()) {
			return
		}
		w.intent.maxDir = -1
		if w.observed.wmMaximized {
			w.intent.maxDeadline = time.Now().Add(x11FullscreenTimeout)
		} else {
			w.intent.maxDeadline = time.Time{}
		}
	}
	atoms := &w.p.atoms
	action := int64(netWMStateRemove)
	if maximized {
		action = netWMStateAdd
	}
	const sourceApplication = 1
	w.sendWindowManagerMessage(atoms.netWMState, [5]int64{
		action, int64(atoms.netMaximizedVert), int64(atoms.netMaximizedHorz), sourceApplication,
	})
}

// SetFullScreen implements platform.GeometryWindow.
func (w *window) SetFullScreen(fullScreen bool) {
	if w.closed || w.hidden || w.panel != nil || w.state == platform.WindowStateMinimized {
		return
	}
	if fullScreen && (w.modalBlocked || w.kind == platform.WindowKindDialog || w.kind == platform.WindowKindUtility) {
		return
	}
	if w.queueMappingIntent(&w.mapping.pendingFS, fullScreen) {
		return
	}
	w.prepareStateTransition()
	if fullScreen {
		if (w.observed.wmFullscreen && w.intent.fsDir >= 0) ||
			(!w.observed.wmFullscreen && w.intent.fsDir > 0 && (w.intent.fsRelaxed || !w.intent.fsDeadline.IsZero())) {
			return
		}
		w.intent.fsDir = 1
		if w.p.supportsFullscreen() {
			w.intent.fsRelaxed = true
			w.intent.fsDeadline = time.Now().Add(x11FullscreenTimeout)
			w.reconcileHints()
		} else if !w.observed.wmFullscreen {
			w.intent.fsDeadline = time.Now().Add(x11FullscreenTimeout)
		}
	} else {
		if (!w.observed.wmFullscreen && w.intent.fsDir <= 0) ||
			(w.observed.wmFullscreen && w.intent.fsDir < 0 && !w.intent.fsDeadline.IsZero()) {
			if !w.observed.wmFullscreen && (w.intent.fsRelaxed || !w.intent.fsDeadline.IsZero()) {
				w.intent.fsRelaxed = false
				w.intent.fsDeadline = time.Time{}
				w.reconcileHints()
			}
			return
		}
		w.intent.fsDir = -1
		w.intent.fsRelaxed = false
		if w.observed.wmFullscreen {
			w.intent.fsDeadline = time.Now().Add(x11FullscreenTimeout)
		} else {
			w.intent.fsDeadline = time.Time{}
			w.reconcileHints()
		}
	}
	atoms := &w.p.atoms
	action := int64(netWMStateRemove)
	if fullScreen {
		action = netWMStateAdd
	}
	const sourceApplication = 1
	w.sendWindowManagerMessage(atoms.netWMState, [5]int64{
		action, int64(atoms.netFullscreen), 0, sourceApplication,
	})
}

// Placement implements platform.GeometryWindow.
func (w *window) Placement() string {
	if w.panel != nil {
		return ""
	}
	return w.placement.saved
}

func (w *window) frameExtents() (platform.FrameInsets, bool) {
	if w.decoration != nil || w.p.atoms.netFrameExtents == 0 {
		return platform.FrameInsets{}, false
	}
	extents := w.p.property32(w.id, w.p.atoms.netFrameExtents, xaCardinal)
	if len(extents) != 4 {
		return platform.FrameInsets{}, false
	}
	clamp := func(v uint64) float32 {
		if v > x11MaxFrameExtent {
			return x11MaxFrameExtent
		}
		return float32(v)
	}
	return platform.FrameInsets{
		Left: clamp(extents[0]), Right: clamp(extents[1]),
		Top: clamp(extents[2]), Bottom: clamp(extents[3]),
	}, true
}

func (w *window) outerOrigin() (x11Point, bool) {
	if w.p == nil || w.p.x == nil || w.p.x.translateCoordinates == nil {
		return x11Point{}, false
	}
	var cx, cy int32
	var child uint64
	if w.p.x.translateCoordinates(w.p.dpy, w.id, w.p.root, 0, 0, &cx, &cy, &child) == 0 {
		return x11Point{}, false
	}
	ext, _ := w.frameExtents()
	return x11Point{x: cx - int32(ext.Left), y: cy - int32(ext.Top)}, true
}

func (w *window) applyRestorePlacementBeforeShow(placementStr string) (bool, x11Rect, platform.FrameInsets) {
	displays := w.p.queryDisplays()
	var livePtr *platform.FrameInsets
	if liveExt, ok := w.frameExtents(); ok {
		livePtr = &liveExt
	}
	lw, lh := w.NormalSize()
	plan := x11ResolveRestorePlacement(
		placementStr, lw, lh,
		w.minWidth, w.minHeight, w.maxWidth, w.maxHeight,
		w.decoration != nil, w.p.scale, displays, livePtr,
	)
	target := x11Size{w: plan.physW, h: plan.physH}
	sizeChanged := target != w.currentSize || target != w.normalGeom
	if sizeChanged {
		w.normalGeom, w.currentSize = target, target
	}
	if !w.hidden && plan.hasPosition {
		w.placement.hintActive = true
		w.placement.hintX, w.placement.hintY = plan.outerX, plan.outerY
		if sizeChanged {
			w.p.x.moveResizeWindow(w.p.dpy, w.id, plan.outerX, plan.outerY, target.w, target.h)
		} else {
			w.p.x.moveWindow(w.p.dpy, w.id, plan.outerX, plan.outerY)
		}
		return sizeChanged, plan.targetWork, plan.frame
	}
	if !w.hidden {
		w.placement.hintActive = false
	}
	if sizeChanged {
		w.p.x.resizeWindow(w.p.dpy, w.id, target.w, target.h)
	}
	return sizeChanged, plan.targetWork, plan.frame
}

func (w *window) savePlacement(outerX, outerY int32, sz x11Size, ext platform.FrameInsets, displays []x11Display) {
	if len(displays) == 0 || sz.w == 0 || sz.h == 0 {
		w.placement.saved = ""
		return
	}
	outerRect := x11Rect{
		x: outerX, y: outerY,
		width: int32(sz.w) + int32(ext.Left+ext.Right), height: int32(sz.h) + int32(ext.Top+ext.Bottom),
	}
	d := displays[x11PickBestDisplayIndex(outerRect, displays)]
	if d.bounds.empty() {
		w.placement.saved = ""
		return
	}
	w.placement.saved = encodeX11Placement(x11SavedPlacement{
		x:       outerX,
		y:       outerY,
		w:       sz.w,
		h:       sz.h,
		frame:   ext,
		output:  d.name,
		monitor: d.bounds,
		scale:   w.p.scale,
	})
}

func (w *window) isActiveNormal() bool {
	return !w.closed && !w.hidden && w.panel == nil &&
		w.state == platform.WindowStateNormal && !w.stateTransitionActive() &&
		!w.observed.wmMaximized && !w.observed.wmFullscreen && !w.observed.wmHidden && !w.observed.icccmIconic
}

func (w *window) refreshPlacement(emitMoved bool) {
	if !w.isActiveNormal() || !w.isMapped() {
		return
	}
	outer, ok := w.outerOrigin()
	if !ok {
		return
	}
	moved := w.placement.hasLastOuter && outer != w.placement.lastOuter
	w.placement.lastOuter = outer
	w.placement.hasLastOuter = true

	if w.pendingResize.target == (x11Size{}) && !w.normalCandidate.active {
		sz := w.normalGeom
		if sz.w == 0 || sz.h == 0 {
			sz = w.currentSize
		}
		ext, _ := w.frameExtents()
		w.savePlacement(outer.x, outer.y, sz, ext, w.p.queryDisplays())
	}
	if emitMoved && moved {
		w.h.Moved()
	}
}

// refreshCompositor re-reads the EWMH compositor selection
// (_NET_WM_CM_S<screen>) and updates every window's occlusion state. It runs
// at startup and when an XFixes selection notification, a MANAGER message or
// the owner's DestroyNotify reports a change; without XFixes, a compositor
// that releases the selection while its window lives is noticed only when
// another compositor announces itself (GTK behaves the same).
func (p *plat) refreshCompositor() {
	if p.x == nil || p.x.getSelectionOwner == nil || p.dpy == 0 || p.atoms.netWMCMSelection == 0 {
		return
	}
	owner := p.x.getSelectionOwner(p.dpy, p.atoms.netWMCMSelection)
	if owner != 0 && owner != p.cmOwner && owner != p.root && p.x.selectInput != nil {
		// Watch the owner for DestroyNotify without dropping events this
		// client already selected on it (it may also own _XSETTINGS_S<n>).
		mask := int64(maskStructure)
		if p.x.getWindowAttributes != nil {
			var attrs xWindowAttributes
			if p.x.getWindowAttributes(p.dpy, owner, &attrs) != 0 {
				mask |= attrs.YourEventMask
			}
		}
		if owner == p.xsettingsOwner {
			mask |= maskPropertyChange
		} else if _, ownWin := p.windows[owner]; ownWin {
			mask |= windowEventMask
		}
		p.x.selectInput(p.dpy, owner, mask)
	}
	p.cmOwner = owner
	p.composited = owner != 0
	for _, w := range p.windows {
		if w == nil || w.closed {
			continue
		}
		wasOccluded := w.occlusion.occluded()
		w.occlusion.composited = p.composited
		w.noteOcclusionTransition(wasOccluded)
	}
}

// Occluded implements platform.Occlusion.
func (w *window) Occluded() bool {
	return w.occlusion.occluded()
}

func (w *window) noteOcclusionTransition(wasOccluded bool) {
	if w.closed || w.hidden || wasOccluded == w.Occluded() {
		return
	}
	if wasOccluded {
		w.RequestFrame()
		return
	}
	// A queued render may be the only update to the drawable. Invalidate
	// it now so the UI revokes the render permit before the next present.
	w.deliverFrame(platform.FrameInfo{ContentLost: true})
}

// RequestFrame implements platform.Window.
func (w *window) RequestFrame() {
	if w.closed || (w.panel != nil && w.hidden) || w.frameRequested {
		return
	}
	// An expired tick while idle is not scheduling latency. Keep a pending
	// request's original deadline even if dispatch falls behind (D1723).
	if now := time.Now(); !w.nextFrame.IsZero() && w.nextFrame.Before(now) {
		w.nextFrame = now
	}
	w.frameRequested = true
}

// SetCursor implements platform.Window.
func (w *window) SetCursor(c platform.Cursor) {
	if w.closed || c == w.cursor {
		return
	}
	w.cursor = c
	if w.decoration == nil || w.decoration.resizeEdge == 0 {
		w.defineCursor(w.p.cursor(c))
	}
}

// SetTextInput implements platform.Window. It places the IME spot below the
// caret (or, unknown, the bottom-left of the field), focuses the input
// context and drops the composition when the field changes. Password
// fields (Secure) keep the input method out: the context is unfocused and
// key events are neither filtered by it nor decoded through it, so the
// input method never sees the keystrokes and shows no preedit or
// candidates. The reset and the spot are sent by syncIM.
func (w *window) textSession() platform.TextInputSession {
	return platform.NewTextInputSession(w.textFieldKey, w.textID)
}

func (w *window) SetTextInput(ti *platform.TextInput) {
	if w.closed {
		return
	}
	w.textInputSeq++
	seq := w.textInputSeq
	prevSession := w.textSession()
	prevID := w.textID
	id, fieldKey, secure, resetSeq := "", uint64(0), false, uint32(0)
	if ti != nil {
		id, fieldKey, secure, resetSeq = ti.ID, ti.FieldKey, ti.Secure, ti.CompositionResetSeq
	}
	switch x11IMResetKindFor(prevSession, w.secure, w.textResetSeq, ti) {
	case x11IMResetSessionChanged:
		// Drop a composition in progress so it cannot commit into the
		// next field. When the previous session is already reported inactive
		// by TextInputSessionHandler/TextInputFocusHandler, drop silently to
		// avoid echoing Preedit("") into the newly focused field.
		imTrace("reset window=%d field=%q->%q key=%d->%d secure=%v resetSeq=%d->%d",
			w.id, w.textID, id, w.textFieldKey, fieldKey, secure, w.textResetSeq, resetSeq)
		live, checked := platform.CheckTextInputSession(w.h, prevSession, prevID)
		if w.closed || w.textInputSeq != seq {
			return
		}
		w.imSessionGen++
		w.resetPending = w.ic != 0
		if checked && !live {
			w.clearPreeditSilent()
		} else {
			w.clearPreedit()
		}
	case x11IMResetSameSession:
		// Same-session CompositionResetSeq resets XIC silently without echoing
		// Preedit("") back into Handler (P1-2).
		imTrace("reset-same-session window=%d key=%d resetSeq=%d->%d",
			w.id, fieldKey, w.textResetSeq, resetSeq)
		w.imSessionGen++
		w.resetPending = w.ic != 0
		w.clearPreeditSilent()
	case x11IMResetNone:
	}
	w.textActive = ti != nil
	w.textID, w.textFieldKey, w.secure, w.textResetSeq = id, fieldKey, secure, resetSeq
	switch {
	case ti != nil && ti.CaretH > 0:
		w.setSpot(ti.CaretX, ti.CaretY+ti.CaretH)
	case ti != nil:
		w.setSpot(ti.X, ti.Y+ti.H)
	}
	w.updateICFocus()
}

func clampInt16(v float32) int16 {
	switch {
	case v > 32767:
		return 32767
	case v < -32768:
		return -32768
	}
	return int16(v)
}

func (w *window) setSpot(x, y float32) {
	pt := xPoint{clampInt16(x * w.p.scale), clampInt16(y * w.p.scale)}
	if w.spotValid && pt == w.spot {
		return
	}
	w.spot = pt
	w.spotPending = true
}

// syncIM sends the window's pending input context requests, which all
// wait for a reply: focus, the reset after a field change (its returned
// text is discarded) and the spot. The event loop calls it only when Xlib's
// event queue is empty. Input methods in synchronous mode (fcitx5) flag
// commits and forwarded keys synchronous, and Xlib acknowledges them only
// when the event it queued for them passes XFilterEvent; a server waiting
// for that may not answer a request made meanwhile, which would then block
// the UI thread. For the same reason the spot waits for the next empty
// queue when the reset queued events.
func (w *window) syncIM() {
	p := w.p
	w.resetDraining = false // Called only after draining Xlib's queue.
	if w.focusPending {
		w.applyICFocus()
	}
	if w.resetPending {
		if w.ic != 0 {
			p.imCall("reset", func() {
				if s := p.x.mbResetIC(w.ic); s != nil {
					p.x.free(s)
				}
			})
			if p.x.eventsQueued(p.dpy, queuedAlready) > 0 {
				w.resetDraining = true
				w.resetPending = false
				return
			}
		}
		w.resetPending = false
	}
	if w.spotPending {
		w.applySpot()
	}
}

// applySpot sends w.spot (physical pixels relative to the window) to the
// input context.
func (w *window) applySpot() {
	p := w.p
	w.spotPending = false
	if w.ic == 0 || p.spot == nil {
		return
	}
	w.spotValid = true
	*(*xPoint)(p.spot) = w.spot
	imTrace("spot window=%d x=%d y=%d", w.id, w.spot.X, w.spot.Y)
	list := p.x.vaCreateNestedList(0, cPtr(xnSpotLocation), uintptr(p.spot), 0, 0, 0, 0, 0, 0, 0)
	if list == nil {
		return
	}
	// Input methods that ignore the spot for this style report failure;
	// that is harmless.
	p.imCall("spot", func() { p.x.setICValues(w.ic, cPtr(xnPreeditAttributes), list, 0) })
	p.x.free(list)
}

// updateICFocus schedules focusing or unfocusing the input context
// (syncIM): it is focused while the window is and a text field other than
// a password field is active.
func (w *window) updateICFocus() { w.focusPending = true }

func (w *window) applyICFocus() {
	w.focusPending = false
	if w.ic == 0 {
		return
	}
	want := w.focused && w.textActive && !w.secure
	if want == w.icFocused {
		return
	}
	w.icFocused = want
	imTrace("focus window=%d ic=%v", w.id, want)
	// Both wait for a reply (Xlib asks for the filter events first).
	w.p.imCall("focus", func() {
		if want {
			w.p.x.setICFocus(w.ic)
		} else {
			w.p.x.unsetICFocus(w.ic)
		}
	})
}

// CommitsCompositionOnBlur implements platform.Window: leaving a field
// discards its composition (D047).
func (w *window) CommitsCompositionOnBlur() bool { return false }

// SetKeyCapture implements platform.Window: X11 has no native menu
// shortcuts, so every key the window manager lets through arrives anyway.
func (w *window) SetKeyCapture(bool) {}

func (w *window) completeWithdraw() {
	if w.mapping.phase != x11MapWithdrawing {
		return
	}
	w.mapping.withdrawDeadline = time.Time{}
	w.mapping.phase = x11MapHidden
	if !w.hidden && !w.closed {
		w.finishActivateMap()
	}
}

func resolveX11Placement(pending, saved string) (raw string, parsed x11SavedPlacement, ok bool) {
	if pending != "" {
		if p, valid := decodeX11Placement(pending); valid {
			return pending, p, true
		}
	}
	if saved != "" {
		if p, valid := decodeX11Placement(saved); valid {
			return saved, p, true
		}
	}
	return "", x11SavedPlacement{}, false
}

func (w *window) finishActivateMap() {
	if w.panel != nil || w.closed || w.hidden || w.mapping.phase != x11MapHidden {
		return
	}
	p, gen := w.p, w.mapping.generation
	w.applyWindowRoleHints()
	restoreStr, _, _ := resolveX11Placement(w.placement.pending, w.placement.saved)
	sizeChanged, work, frame := w.applyRestorePlacementBeforeShow(restoreStr)
	if w.needsInitialCenter {
		w.needsInitialCenter = false
		if restoreStr == "" {
			if posWork, ok := w.centerOverParentBeforeMap(frame); ok {
				work = posWork
			}
		}
	}
	if w.mapping.pendingState == platform.WindowStateMaximized && w.currentSize != w.normalGeom {
		w.pendingResize = x11PendingResize{}
		p.x.resizeWindow(p.dpy, w.id, w.normalGeom.w, w.normalGeom.h)
	}
	w.reconcileHintsWith(work, frame)
	if sizeChanged {
		lw, lh, s := w.Size()
		w.h.Resized(lw, lh, s)
	}
	if w.closed || w.hidden || w.mapping.generation != gen || w.mapping.phase != x11MapHidden {
		return
	}
	w.mapping.phase = x11MapMapping
	w.mapWithSerial()
	p.x.raiseWindow(p.dpy, w.id)
	w.sendWindowManagerMessage(p.atoms.netActiveWindow, [5]int64{1}) // source: application
	w.fallbackFocusIfUnmanaged()
}

// Activate implements platform.Window: it maps the window, which shows a
// hidden (withdrawn) one and returns an iconic one to NormalState (ICCCM
// 4.1.4), raises it and asks the window manager to activate it (EWMH
// _NET_ACTIVE_WINDOW).
func (w *window) Activate() {
	if w.panel != nil {
		w.panel.ShowAtTray(nil)
		return
	}
	if w.closed {
		return
	}
	p := w.p
	if w.hidden {
		w.mapping.generation++
		w.mapping.wmManaged = false
		w.mapping.pendingMax = 0
		w.mapping.pendingFS = 0
		w.hidden = false
		w.occlusion.hidden = false
		wasOccluded := w.Occluded()
		if w.mapping.phase != x11MapWithdrawing {
			w.finishActivateMap()
		}
		if !w.closed {
			if !w.hidden {
				w.h.VisibilityChanged(true)
			}
			w.noteOcclusionTransition(wasOccluded)
		}
		return
	}
	if w.mapping.phase == x11MapWithdrawing {
		return
	}
	p.x.mapWindow(p.dpy, w.id)
	p.x.raiseWindow(p.dpy, w.id)
	w.sendWindowManagerMessage(p.atoms.netActiveWindow, [5]int64{1}) // source: application
	w.fallbackFocusIfUnmanaged()
}

// Minimize requests ICCCM IconicState (the same message as XIconifyWindow).
func (w *window) Minimize() {
	if w.closed || w.hidden || !w.isMapped() ||
		w.modalBlocked || w.modality != platform.WindowModalityNone ||
		w.kind == platform.WindowKindDialog || w.kind == platform.WindowKindUtility {
		return
	}
	w.prepareStateTransition()
	w.sendWindowManagerMessage(w.p.atoms.wmChangeState, [5]int64{icccmIconicState})
}

// ToggleMaximize flips maximized state via SetMaximized using the directional intent.
func (w *window) ToggleMaximize() {
	if w.closed || w.hidden || !w.isMapped() || w.modalBlocked || !w.resizable ||
		w.kind == platform.WindowKindDialog || w.kind == platform.WindowKindUtility {
		return
	}
	w.prepareStateTransition()
	if w.state == platform.WindowStateMinimized || w.state == platform.WindowStateFullScreen {
		return
	}
	target := !w.observed.wmMaximized
	if !w.intent.maxDeadline.IsZero() && w.intent.maxDir != 0 {
		target = w.intent.maxDir < 0
	}
	w.SetMaximized(target)
}

func (w *window) sendWindowManagerMessage(message uint64, data [5]int64) {
	p := w.p
	var ev xEvent
	m := eventAs[xClientMessageEvent](&ev)
	m.Type = evClientMessage
	m.Display, m.Window = p.dpy, w.id
	m.MessageType, m.Format = message, 32
	m.Data = data
	const substructureMask = 1<<19 | 1<<20 // SubstructureNotify | SubstructureRedirect
	p.x.sendEvent(p.dpy, p.root, 0, substructureMask, &ev)
	p.x.flush(p.dpy)
}

// Hide implements platform.Window: it withdraws the window (ICCCM 4.1.4:
// XWithdrawWindow unmaps it and sends the synthetic UnmapNotify that makes
// the window manager forget it instead of iconifying it). The server unmaps
// at once, so VisibilityChanged(false) is reported right away; losing the
// focus is reported by the server's FocusOut. Frames are still delivered.
func (w *window) Hide() {
	if w.panel != nil {
		w.panel.HidePanel()
		return
	}
	if w.closed || w.hidden {
		return
	}
	p := w.p
	if w.state == platform.WindowStateNormal && !w.stateTransitionActive() {
		w.refreshPlacement(false)
	}
	w.placement.hintActive = false
	w.placement.frameFitted = false
	w.placement.movePending = false
	w.placement.hasLastOuter = false
	wasFullScreen := w.state == platform.WindowStateFullScreen || w.observed.wmFullscreen
	preserveMax := !wasFullScreen && (w.state == platform.WindowStateMaximized || w.observed.wmMaximized ||
		w.intent.maxDir > 0 || w.mapping.pendingState == platform.WindowStateMaximized)
	nextPending := platform.WindowStateNormal
	if preserveMax {
		nextPending = platform.WindowStateMaximized
	}
	prevPhase := w.mapping.phase
	awaitWithdraw := w.mapping.wmManaged || w.mapping.phase == x11MapWithdrawing || p.supportsEWMHState()
	w.hidden = true
	w.clearAccessibilityAnnouncements()
	w.mapping.generation++
	gen := w.mapping.generation
	if awaitWithdraw {
		w.mapping.phase = x11MapWithdrawing
		w.mapping.withdrawDeadline = time.Now().Add(x11WithdrawTimeout)
	} else {
		w.mapping.phase = x11MapHidden
		w.mapping.withdrawDeadline = time.Time{}
	}
	w.mapping.wmManaged = false
	w.mapping.pendingState = nextPending
	w.mapping.pendingMax = 0
	w.mapping.pendingFS = 0
	w.occlusion.hidden = true
	w.occlusion.wmHidden = false
	w.occlusion.iconic = false
	w.observed = x11ObservedWM{}
	w.intent = x11StateIntent{}
	w.pendingResize = x11PendingResize{}
	w.normalCandidate = x11NormalCandidate{}
	w.leaveExternalDrag()
	if w.closed || !w.hidden || w.mapping.generation != gen || p.ffiTripped() {
		return
	}
	w.resetPointerButtons()
	if p.xi != nil {
		p.xi.endWindowGestures(w)
	}
	if w.closed || !w.hidden || w.mapping.generation != gen || p.ffiTripped() {
		return
	}
	p.x.withdrawWindow(p.dpy, w.id, p.x.defaultScreen(p.dpy))
	if !awaitWithdraw && w.hidden && p.x != nil && p.atoms.wmState != 0 &&
		(prevPhase == x11MapMapping || prevPhase == x11MapMapped) {
		if st := p.property32(w.id, p.atoms.wmState, p.atoms.wmState); len(st) >= 1 && (st[0] == 1 || st[0] == icccmIconicState) {
			w.mapping.phase = x11MapWithdrawing
			w.mapping.withdrawDeadline = time.Now().Add(x11WithdrawTimeout)
		}
	}
	if wasFullScreen {
		p.x.deleteProperty(p.dpy, w.id, p.atoms.netWMState)
		w.reconcileHints()
		if w.currentSize != w.normalGeom {
			p.x.resizeWindow(p.dpy, w.id, w.normalGeom.w, w.normalGeom.h)
			w.currentSize = w.normalGeom
		}
	} else {
		w.reconcileHints()
	}
	p.x.flush(p.dpy)
	w.syncAccessibilityFocus()
	if wasFullScreen {
		if d := w.decoration; d != nil && (d.maximized || d.fullscreen) {
			d.maximized, d.fullscreen = false, false
			w.updateDecorationControls()
			w.h.TitleBarChanged()
		}
		if w.state != platform.WindowStateNormal {
			w.state = platform.WindowStateNormal
			w.h.StateChanged()
		}
		lw, lh, s := w.Size()
		w.h.Resized(lw, lh, s)
	} else if w.state == platform.WindowStateMinimized {
		next := nextPending
		if next != w.state {
			w.state = next
			w.h.StateChanged()
		}
	}
	w.h.VisibilityChanged(false)
}

// retire removes the window from dispatch and releases its input context.
func (w *window) retire() {
	p := w.p
	w.closed = true
	if w.panel != nil {
		relinkPanel(nil, w.panel)
	}
	delete(p.windows, w.id)
	p.order = slices.DeleteFunc(p.order, func(o *window) bool { return o == w })
	w.detachTreeOnClose()
	w.leaveExternalDrag()
	w.mapping.pendingMax = 0
	w.mapping.pendingFS = 0
	w.mapping.pendingState = platform.WindowStateNormal
	w.intent = x11StateIntent{}
	w.normalCandidate = x11NormalCandidate{}
	w.placement.hintActive = false
	w.placement.frameFitted = false
	w.placement.movePending = false
	w.placement.hasLastOuter = false
	if p.xi != nil {
		p.xi.endWindowGestures(w)
	}
	w.closeWebHosts()
	if w.accessibility != nil {
		w.publishAccessibility = false
		w.accessibility.adapter.Close()
		w.accessibility = nil
	}
	w.destroyIC()
}

var _ platform.DeferredDestroy = (*window)(nil)

// Close implements platform.Window. The window is unmapped and retired,
// Handler.Closed runs (releasing any GPU surface), and only then the X
// window is destroyed (once any DeferredDestroy holds are released).
func (w *window) Close() {
	if w.closed || w.p.ffiTripped() {
		return
	}
	p := w.p
	w.retire()
	if p.ffiTripped() {
		return
	}
	if !p.skipNativeCleanup() {
		p.x.unmapWindow(p.dpy, w.id)
		p.x.flush(p.dpy)
	}
	if p.ffiTripped() {
		return
	}
	w.h.Closed()
	w.destroyPending = true
	p.trackPendingDestroy(w)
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
	p := w.p
	if !p.renderAbandoned.Load() && !p.isAbandoning() && !p.ffiTripped() &&
		p.isShuttingDown() && p.activeDestroyHolds.Load() > 0 {
		// Keep w queued in pendingDestroys while sibling holds are still active
		// so shutdown's final FlushPendingDestroys can destroy it once all holds clear.
		return
	}
	w.destroyed = true
	p.untrackPendingDestroy(w)
	if !w.closed {
		w.retire()
	} else {
		delete(p.windows, w.id)
		p.order = slices.DeleteFunc(p.order, func(o *window) bool { return o == w })
	}
	if p.skipNativeCleanup() {
		return
	}
	p.x.destroyWindow(p.dpy, w.id)
	p.x.flush(p.dpy)
}

func (w *window) logical(v int32) float32 { return float32(v) / w.p.scale }

func (w *window) fitOversizedNormalToFrame() {
	if w.placement.frameFitted || !w.isMapped() || !w.isActiveNormal() || w.decoration != nil || w.placement.hintActive ||
		w.mapping.pendingState != platform.WindowStateNormal || w.mapping.pendingMax > 0 || w.mapping.pendingFS > 0 ||
		w.pendingResize.target != (x11Size{}) || w.normalCandidate.active {
		return
	}
	ext, ok := w.frameExtents()
	if !ok || ext == (platform.FrameInsets{}) {
		return
	}
	work := w.effectiveWorkArea()
	availW, availH := work.width-int32(ext.Left+ext.Right), work.height-int32(ext.Top+ext.Bottom)
	if work.empty() || availW <= 0 || availH <= 0 {
		return
	}
	w.placement.frameFitted = true
	base := w.normalGeom
	if base.w == 0 || base.h == 0 {
		base = w.currentSize
	}
	target := x11Size{w: min(base.w, uint32(availW)), h: min(base.h, uint32(availH))}
	if target == base {
		return
	}
	w.currentSize, w.normalGeom = target, target
	w.reconcileHintsWith(work, ext)
	w.p.x.resizeWindow(w.p.dpy, w.id, target.w, target.h)
	w.p.x.flush(w.p.dpy)
	lw, lh, s := w.Size()
	w.h.Resized(lw, lh, s)
}

// resetPointerButtons clears the held button mask, click tracking, and primary
// decoration drag flag, returning the mask that was held before the reset.
func (w *window) resetPointerButtons() platform.PointerButtons {
	held := w.buttons
	w.buttons = 0
	w.downClicks = [platform.PointerButtonCount]int{}
	w.clicks.reset()
	if d := w.decoration; d != nil {
		d.primaryHeld = false
	}
	return held
}

func (w *window) handle(ev *xEvent) {
	p := w.p
	switch ev.any().Type {
	case evKeyPress:
		w.keyPress(ev)
	case evKeyRelease:
		w.keyRelease(ev)
	case evButtonPress, evButtonRelease:
		w.button(eventAs[xButtonEvent](ev))
	case evMotionNotify:
		e := eventAs[xMotionEvent](ev)
		if w.nextIsMotion() {
			// Coalesce: only the latest queued position matters, but the
			// input latency starts at the earliest coalesced event (D1168).
			if platform.MeasureInputTime && w.motionTime == 0 {
				w.motionTime = e.Time
			}
			return
		}
		at := e.Time
		if platform.MeasureInputTime && w.motionTime != 0 {
			at, w.motionTime = w.motionTime, 0
		}
		w.pointerMove(e.X, e.Y, e.State, inputTime(at))
	case evEnterNotify:
		e := eventAs[xCrossingEvent](ev)
		if p.xi != nil && e.Detail != notifyInferior && e.Mode == notifyNormal {
			p.xi.resetAxes()
		}
		w.pointerMove(e.X, e.Y, e.State, inputTime(e.Time))
	case evLeaveNotify:
		e := eventAs[xCrossingEvent](ev)
		if e.Detail != notifyInferior {
			w.setResizeCursor(0)
			x, y := w.logical(e.X), w.logical(e.Y)
			mods := modifiersFromState(e.State)
			at := inputTime(e.Time)
			if e.Mode == notifyGrab && w.resetPointerButtons() != 0 {
				w.h.Pointer(platform.PointerEvent{
					Phase:   platform.PointerCancel,
					Type:    platform.PointerMouse,
					Primary: true,
					X:       x,
					Y:       y,
					Button:  platform.PointerButtonNone,
					Buttons: 0,
					Mods:    mods,
					Time:    at,
				})
				if w.closed {
					return
				}
			}
			w.h.Pointer(platform.PointerEvent{
				Phase:   platform.PointerLeave,
				Type:    platform.PointerMouse,
				Primary: true,
				X:       x,
				Y:       y,
				Buttons: w.buttons,
				Mods:    mods,
				Time:    at,
			})
		}
	case evFocusIn, evFocusOut:
		w.focusChange(eventAs[xFocusChangeEvent](ev))
	case evExpose:
		if eventAs[xExposeEvent](ev).Count == 0 && (w.panel == nil || !w.hidden) {
			w.contentLost = true
			w.RequestFrame()
		}
	case evConfigureNotify:
		e := eventAs[xConfigureEvent](ev)
		if e.Window == w.id {
			w.rateStale = true // possibly moved to another display
			w.placement.movePending = true
			w.accessibilityGeometryChanged()
		}
		if e.Window == w.id && e.Width > 0 && e.Height > 0 {
			sz := x11Size{w: uint32(e.Width), h: uint32(e.Height)}
			if sz != w.currentSize || sz == w.pendingResize.target {
				w.currentSize = sz
				w.resizePending = true
			}
		}
	case evMapNotify:
		if w.hidden || w.mapping.phase == x11MapWithdrawing || w.staleMapEvent(ev) {
			return
		}
		wasOccluded := w.occlusion.occluded()
		w.mapping.phase = x11MapMapped
		w.occlusion.everMapped = true
		w.occlusion.mapped = true
		w.occlusion.visibilityObscured = false
		w.placement.pending = ""
		w.placement.hintActive = false
		w.refreshWMStateForMap()
		w.refreshICCCMStateForMap()
		if w.closed {
			return
		}
		w.fitOversizedNormalToFrame()
		if w.closed {
			return
		}
		w.reconcileHints()
		w.refreshPlacement(false)
		if w.isLiveRegularWindow() {
			w.displaySyncPending = true
		}
		w.maybeFlushPendingMappingState()
		if w.closed {
			return
		}
		w.accessibilityGeometryChanged()
		w.syncAccessibilityFocus()
		w.noteOcclusionTransition(wasOccluded)
	case evUnmapNotify:
		if w.staleMapEvent(ev) {
			return
		}
		wasOccluded := w.occlusion.occluded()
		if w.mapping.phase == x11MapMapped {
			w.mapping.phase = x11MapHidden
		}
		w.occlusion.mapped = false
		w.resetPointerButtons()
		if d := w.decoration; d != nil {
			d.moveResize = false
		}
		w.setResizeCursor(0)
		if p.xi != nil {
			p.xi.endWindowGestures(w)
		}
		if w.closed || p.ffiTripped() {
			return
		}
		w.syncAccessibilityFocus()
		w.noteOcclusionTransition(wasOccluded)
	case evVisibilityNotify:
		wasOccluded := w.occlusion.occluded()
		w.occlusion.visibilityObscured = eventAs[xVisibilityEvent](ev).State == visibilityFullyObscured
		w.noteOcclusionTransition(wasOccluded)
	case evPropertyNotify:
		e := eventAs[xPropertyEvent](ev)
		atom := e.Atom
		if atom == p.atoms.netFrameExtents {
			if w.isMapped() {
				w.fitOversizedNormalToFrame()
				if w.closed {
					return
				}
			}
			w.reconcileHints()
			w.accessibilityGeometryChanged()
			w.refreshPlacement(false)
		}
		if atom == p.atoms.netWMState && !w.staleMapEvent(ev) {
			w.refreshWMState()
		}
		if atom == p.atoms.wmState && !w.staleMapEvent(ev) {
			w.refreshICCCMState(true, e.State == 1)
			w.maybeFlushPendingMappingState()
		}
	case evClientMessage:
		e := eventAs[xClientMessageEvent](ev)
		if w.handleXDND(e) {
			return
		}
		if e.MessageType == p.atoms.wmProtocols && e.Format == 32 && uint64(e.Data[0]) == p.atoms.wmDeleteWindow {
			if w.h.CloseRequested() {
				w.Close()
			}
		}
	case evDestroyNotify:
		// Destroyed by someone else; Close never gets here because it
		// retires the window first.
		if eventAs[xDestroyWindowEvent](ev).Window == w.id {
			w.destroyed = true
			p.untrackPendingDestroy(w)
			w.retire()
			w.h.Closed()
		}
	}
}

func (w *window) nextIsMotion() bool {
	p := w.p
	if p.x.eventsQueued(p.dpy, queuedAlready) == 0 {
		return false
	}
	var next xEvent
	p.x.peekEvent(p.dpy, &next)
	a := next.any()
	return a.Type == evMotionNotify && a.Window == w.id
}

func (w *window) focusChange(e *xFocusChangeEvent) {
	// Key releases may have gone elsewhere meanwhile (to a grabbing client,
	// or nowhere when a window closed by a key press never got its
	// FocusOut), so which keys are held is unknown after any focus event.
	clear(w.p.held)
	if e.Mode == notifyGrab || e.Mode == notifyUngrab {
		return // transient keyboard grabs (menus, WM key bindings)
	}
	focused := e.Type == evFocusIn
	if focused == w.focused {
		return
	}
	w.focused = focused
	if !focused {
		w.imSessionGen++
	}
	w.syncAccessibilityFocus()
	w.updateICFocus()
	if w.panel != nil && !focused {
		loss := w.panel.prepareFocusLoss(w.panel.classifyDeactivateSuppress())
		w.h.FocusChanged(false)
		loss.commit()
		return
	}
	w.h.FocusChanged(focused)
}

func (w *window) button(e *xButtonEvent) {
	x, y := w.logical(e.X), w.logical(e.Y)
	mods := modifiersFromState(e.State)
	down := e.Type == evButtonPress
	if b, ok := pointerButton(e.Button); ok {
		if w.decoration != nil && w.decorationButton(e, x, y) {
			return
		}
		bit, okMask := b.Mask()
		idx, okIdx := b.Index()
		if !okMask || !okIdx {
			return
		}
		pe := platform.PointerEvent{
			Phase:   platform.PointerUp,
			Type:    platform.PointerMouse,
			Primary: true,
			X:       x,
			Y:       y,
			Button:  b,
			Mods:    mods,
			Time:    inputTime(e.Time),
		}
		if down {
			pe.Phase = platform.PointerDown
			w.buttons |= bit
			w.downClicks[idx] = w.clicks.press(b, uint32(e.Time), x, y, w.p.DoubleClickInterval())
		} else {
			w.buttons &^= bit
		}
		pe.Buttons = w.buttons
		pe.Clicks = max(w.downClicks[idx], 1)
		w.h.Pointer(pe)
		return
	}
	if dx, dy, ok := scrollDelta(e.Button); ok && down {
		w.h.Scroll(platform.ScrollEvent{X: x, Y: y, DX: dx, DY: dy, Mods: mods, Time: inputTime(e.Time)})
	}
}

// lookup decodes a KeyPress: the produced text (through the input context
// when available) and the effective keysym. In a password field real keys
// are decoded with the keyboard layout only; commits from the input method
// (keycode 0) still go through the context, which consumes them.
func (w *window) lookup(ev *xEvent) (string, uint32) {
	p := w.p
	var buf [64]byte
	var sym uint64
	if w.ic != 0 && (!w.secure || eventAs[xKeyEvent](ev).Keycode == 0) {
		var status int32
		n := p.x.utf8LookupString(w.ic, ev, &buf[0], int32(len(buf)), &sym, &status)
		text := buf[:]
		if status == bufferOverflow {
			if n <= 0 {
				return "", 0
			}
			text = make([]byte, int(n)+1)
			n = p.x.utf8LookupString(w.ic, ev, &text[0], int32(len(text)), &sym, &status)
		}
		switch status {
		case lookupChars:
			if n <= 0 || int(n) > len(text) {
				return "", 0
			}
			return string(text[:n]), 0
		case lookupBoth:
			if n <= 0 || int(n) > len(text) {
				return "", uint32(sym)
			}
			return string(text[:n]), uint32(sym)
		case lookupKeySym:
			return "", uint32(sym)
		}
		return "", 0
	}
	n := p.x.lookupString(ev, &buf[0], int32(len(buf)), &sym, 0)
	if r := keysymRune(uint32(sym)); n > 0 && r != 0 && !isControlRune(rune(buf[0])) {
		return string(r), uint32(sym)
	}
	return "", uint32(sym)
}

func (p *plat) baseKeysym(e *xKeyEvent) uint32 {
	// XkbGroupForCoreState: use the layout at event time, even if another
	// layout has since become active. Level zero keeps shortcuts unshifted.
	group := int32(e.State >> 13 & 3)
	return uint32(p.x.keycodeToKeysym(p.dpy, uint8(e.Keycode), group, 0))
}

func (w *window) imCommitEligible() bool {
	return !w.closed && w.focused && w.textActive && !w.secure && !w.resetPending && !w.resetDraining
}

func (w *window) acceptsIMCommit() bool {
	if !w.imCommitEligible() {
		return false
	}
	gen := w.imSessionGen
	live, _ := platform.CheckTextInputSession(w.h, w.textSession(), w.textID)
	return live && w.imSessionGen == gen && w.imCommitEligible()
}

func (w *window) keyPress(ev *xEvent) {
	p := w.p
	e := eventAs[xKeyEvent](ev)
	text, sym := w.lookup(ev)
	text = sanitizeText(text)
	if e.Keycode == 0 {
		// Text committed by the input method arrives as a synthetic key
		// press without a keycode.
		// Always consume the XIM event through lookup, even while an
		// asynchronous reset is draining the previous field's commits.
		if !w.acceptsIMCommit() {
			imTrace("commit window=%d dropped (inactive or stale field)", w.id)
			return
		}
		if text != "" {
			imTrace("commit window=%d text=%q", w.id, text)
			// A commit ends the composition atomically without sending a
			// separate Preedit("") first (D4672). ibus-x11 does not clear
			// preedit after committing, so clear local state before IMECommit.
			if len(w.preedit) > 0 || w.preeditDirty {
				w.clearPreeditSilent()
			}
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, inputTime(e.Time))
			}
			w.h.IMECommit(x11IMECommitEvent(text))
			if platform.MeasureInputTime {
				platform.NoteInputTime(w.h, time.Time{})
			}
		}
		return
	}
	base := p.baseKeysym(e)
	if isModifierKeysym(base) || isModifierKeysym(sym) {
		return
	}
	name := keyName(base, sym)
	if name == "" {
		name = nameFromText(text)
	}
	if name == "" && text == "" {
		return
	}
	_, repeat := p.held[e.Keycode]
	p.held[e.Keycode] = name
	mods := modifiersFromState(e.State)
	if w.secure {
		imTrace("key window=%d key=<secure>", w.id)
	} else {
		imTrace("key window=%d key=%q text=%q", w.id, name, text)
	}
	at := inputTime(e.Time)
	key := platform.KeyEvent{
		Down: true, Key: name, Text: text, Mods: mods, Repeat: repeat, Time: at,
		TextInputCandidate: text != "" && mods&(platform.ModCtrl|platform.ModAlt|platform.ModCmd) == 0,
	}
	consumed := w.h.Key(key)
	if !consumed && !w.closed && key.TextInputCandidate {
		if platform.MeasureInputTime {
			platform.NoteInputTime(w.h, at)
		}
		w.h.Text(text)
		if platform.MeasureInputTime {
			platform.NoteInputTime(w.h, time.Time{})
		}
	}
}

func (w *window) keyRelease(ev *xEvent) {
	p := w.p
	e := eventAs[xKeyEvent](ev)
	if !p.detectableRepeat && w.isAutoRepeat(e) {
		return
	}
	name := p.held[e.Keycode]
	delete(p.held, e.Keycode)
	if name == "" {
		// Unpaired release (e.g. focus changed while the key was down).
		var buf [16]byte
		var ks uint64
		p.x.lookupString(ev, &buf[0], int32(len(buf)), &ks, 0)
		base, sym := p.baseKeysym(e), uint32(ks)
		if isModifierKeysym(base) || isModifierKeysym(sym) {
			return
		}
		name = keyName(base, sym)
	}
	if name != "" {
		w.h.Key(platform.KeyEvent{Down: false, Key: name, Mods: modifiersFromState(e.State), Time: inputTime(e.Time)})
	}
}

// isAutoRepeat detects the release half of a server auto-repeat pair when
// detectable auto-repeat is unavailable: a press of the same key with the
// same timestamp is already queued.
func (w *window) isAutoRepeat(e *xKeyEvent) bool {
	p := w.p
	if p.x.eventsQueued(p.dpy, queuedAfterRead) == 0 {
		// The server generates the repeat press together with this release;
		// a round trip makes sure it has reached our queue before deciding.
		p.x.sync(p.dpy, 0)
		if p.x.eventsQueued(p.dpy, queuedAfterRead) == 0 {
			return false
		}
	}
	var next xEvent
	p.x.peekEvent(p.dpy, &next)
	n := eventAs[xKeyEvent](&next)
	return n.Type == evKeyPress && n.Window == e.Window && n.Keycode == e.Keycode && n.Time-e.Time < 2
}
