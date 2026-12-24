//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"slices"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	styleUtilityWindow            = 1 << 4
	collectionFullScreenAuxiliary = uint64(1 << 8)
	collectionFullScreenMask      = collectionFullScreenPrimary | collectionFullScreenAuxiliary | collectionFullScreenNone
	windowOrderingAbove           = int64(1)
)

type windowAttachState uint8

const (
	attachNone windowAttachState = iota
	attachChildWindow
	attachSheetActive
	attachSheetEnding
	attachSheetQueued // waiting for an active or ending sheet on the same parent
)

var _ platform.ModalWindow = (*window)(nil)

func isNativeSheetOptions(parent *window, kind platform.WindowKind, modality platform.WindowModality) bool {
	return parent != nil && modality == platform.WindowModalityWindow && kind != platform.WindowKindUtility
}

func (w *window) usesNativeSheet() bool {
	return w != nil && w.parent != nil && w.nativeSheet
}

func (w *window) isNativeSheetClosingOrHeld() bool {
	return w != nil && w.nativeSheet && (w.attach == attachSheetActive || w.attach == attachSheetEnding || w.sheetHeld)
}

// actsAsNativeSheet reports whether w is currently governed by native sheet
// lifecycle rules, either while parented as a sheet or while unwinding an
// active AppKit sheet transaction after parent detachment.
func (w *window) actsAsNativeSheet() bool {
	return w.usesNativeSheet() || w.isNativeSheetClosingOrHeld()
}

// isUnattachedOrEndingSheet reports whether w is governed by native sheet
// lifecycle rules but is not currently presented as an active sheet on its
// parent (queued, unattached, or unwinding after parent detachment).
func (w *window) isUnattachedOrEndingSheet() bool {
	return w.actsAsNativeSheet() && (!w.usesNativeSheet() || w.attach != attachSheetActive)
}

func (w *window) isDialogOrUtility() bool {
	return w != nil && (w.kind == platform.WindowKindDialog || w.kind == platform.WindowKindUtility)
}

func validateWindowCreationOptions(a *app, opts platform.WindowOptions) (*window, error) {
	if opts.Kind > platform.WindowKindUtility {
		return nil, errors.New("darwin: invalid window kind")
	}
	if opts.Modal > platform.WindowModalityApplication {
		return nil, errors.New("darwin: invalid window modality")
	}
	var parent *window
	if opts.Parent != nil {
		pw, ok := opts.Parent.(*window)
		if !ok || pw == nil || pw.app != a || pw.closed || pw.destroyed || pw.nsWindow == 0 || pw.panel != nil {
			return nil, errors.New("darwin: invalid or closed parent window")
		}
		parent = pw
	}
	if opts.Modal == platform.WindowModalityWindow && parent == nil {
		return nil, errors.New("darwin: WindowModalityWindow requires a non-nil Parent")
	}
	return parent, nil
}

func configureKindAndMenuExclusion(nsWin objc.ID, opts platform.WindowOptions, parent *window) {
	isSheet := isNativeSheetOptions(parent, opts.Kind, opts.Modal)
	switch opts.Kind {
	case platform.WindowKindUtility:
		send(nsWin, "setFloatingPanel:", true)
		send(nsWin, "setHidesOnDeactivate:", true)
		send(nsWin, "setBecomesKeyOnlyIfNeeded:", false)
		send(nsWin, "setExcludedFromWindowsMenu:", true)
	case platform.WindowKindDialog:
		if parent != nil || isSheet {
			send(nsWin, "setExcludedFromWindowsMenu:", true)
		}
	default:
		if isSheet {
			send(nsWin, "setExcludedFromWindowsMenu:", true)
		}
	}
	if opts.Kind == platform.WindowKindDialog || opts.Kind == platform.WindowKindUtility {
		for _, btnIdx := range []uint64{1, 2} { // NSWindowMiniaturizeButton, NSWindowZoomButton
			if btn := send(nsWin, "standardWindowButton:", btnIdx); btn != 0 {
				send(btn, "setHidden:", true)
			}
		}
	}
}

func (w *window) attachToParentModel(parent *window) {
	if parent == nil || parent == w {
		return
	}
	w.parent = parent
	parent.children = append(parent.children, w)
}

func (w *window) detachChildWindowFromParent() {
	if w == nil || w.attach != attachChildWindow {
		return
	}
	if w.parent != nil && w.parent.nsWindow != 0 && w.nsWindow != 0 {
		send(w.parent.nsWindow, "removeChildWindow:", w.nsWindow)
	}
	w.attach = attachNone
}

func (w *window) canAttachEndpointState(hasNSWindow, isMiniaturized, requireHost bool) bool {
	if w == nil || w.panel != nil || w.closed || w.destroyed || w.hidden || !hasNSWindow || w.isFullScreenTransition() || isMiniaturized {
		return false
	}
	if requireHost && w.isUnattachedOrEndingSheet() {
		return false
	}
	return true
}

// canHostNativeAttachmentsState evaluates pure-Go host eligibility without
// issuing ObjC queries or requiring w.ready (so NewWindow can attach early).
func (w *window) canHostNativeAttachmentsState(hasNSWindow, isMiniaturized bool) bool {
	return w.canAttachEndpointState(hasNSWindow, isMiniaturized, true)
}

// canHostNativeAttachments short-circuits pure-Go state before checking
// AppKit's isMiniaturized. It avoids w.live() so NewWindow can reconcile
// attachments before enabling handler callbacks.
func (w *window) canHostNativeAttachments() bool {
	if !w.canHostNativeAttachmentsState(w != nil && w.nsWindow != 0, false) {
		return false
	}
	return !sendBool(w.nsWindow, "isMiniaturized")
}

func (w *window) canAttachSelfNow() bool {
	if !w.canAttachEndpointState(w != nil && w.nsWindow != 0, false, false) {
		return false
	}
	return !sendBool(w.nsWindow, "isMiniaturized")
}

func (w *window) canAttachChildNow() bool {
	if w == nil || w.actsAsNativeSheet() || !w.canAttachSelfNow() {
		return false
	}
	return w.parent.canHostNativeAttachments()
}

// hasHiddenModalAncestor mirrors ui.windowRuntime.hasHiddenModalAncestor: walks
// upward from parent through any visible WindowModalityWindow sheet chain,
// stopping cleanly at a hidden window (true) or a visible non-sheet anchor
// (non-modal or WindowModalityApplication, false).
func (w *window) hasHiddenModalAncestor() bool {
	if w == nil {
		return false
	}
	for p, steps := w.parent, 0; p != nil && steps < 1024; p, steps = p.parent, steps+1 {
		if p.hidden {
			return true
		}
		if p.modality != platform.WindowModalityWindow {
			return false
		}
	}
	return false
}

func (p *window) hasBusyChildSheet(except *window) bool {
	if p == nil {
		return false
	}
	for _, c := range p.children {
		if c != nil && c != except && (c.attach == attachSheetActive || c.attach == attachSheetEnding) {
			return true
		}
	}
	return false
}

func (p *window) hasBusyNativeSheet(except *window) bool {
	if p == nil {
		return false
	}
	if p.nsWindow != 0 {
		if attached := send(p.nsWindow, "attachedSheet"); attached != 0 && (except == nil || attached != except.nsWindow) {
			return true
		}
	}
	return p.hasBusyChildSheet(except)
}

// canAttachSheetState evaluates the pure-Go preconditions for attaching w as a
// native sheet, separated from ObjC queries so unit tests can exercise both
// blocking and unblocked branches without synthetic NSWindow pointers.
func (w *window) canAttachSheetState(parentMiniaturized, parentAttached bool) bool {
	if w == nil || !w.usesNativeSheet() || !w.canAttachEndpointState(true, false, false) ||
		(w.attach != attachNone && w.attach != attachSheetQueued) || w.hasHiddenModalAncestor() {
		return false
	}
	p := w.parent
	if !p.canHostNativeAttachmentsState(true, parentMiniaturized) {
		return false
	}
	return !parentAttached && !p.hasBusyChildSheet(w)
}

func (w *window) canAttachSheetNow() bool {
	if w == nil || !w.canAttachSheetState(false, false) || !w.canAttachSelfNow() || !w.parent.canHostNativeAttachments() {
		return false
	}
	attached := send(w.parent.nsWindow, "attachedSheet")
	return attached == 0 || attached == w.nsWindow
}

// findModalChainAncestor walks upward along w.parent (bounded against cycles)
// and stops immediately after inspecting the first non-sheet host anchor so
// lookups never cross outside w's current window-modal sheet chain. Closed or
// handleless windows are skipped cleanly.
func (w *window) findModalChainAncestor(match func(*window) bool) *window {
	if w == nil || match == nil {
		return nil
	}
	for p, steps := w.parent, 0; p != nil && steps < 1024; p, steps = p.parent, steps+1 {
		if !p.closed && !p.destroyed && p.nsWindow != 0 && match(p) {
			return p
		}
		if !p.usesNativeSheet() {
			return nil
		}
	}
	return nil
}

func (w *window) miniaturizedSheetHostAncestor() *window {
	return w.findModalChainAncestor(func(p *window) bool {
		return sendBool(p.nsWindow, "isMiniaturized")
	})
}

func deepestAttachedSheet(root objc.ID) objc.ID {
	cur := root
	for range 1024 {
		if cur == 0 {
			return 0
		}
		next := send(cur, "attachedSheet")
		if next == 0 || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func (w *window) activeSheetFocusTarget() objc.ID {
	if w == nil || w.nsWindow == 0 {
		return 0
	}
	var root objc.ID
	if w.attach == attachSheetActive {
		root = w.nsWindow
	} else {
		var attached objc.ID
		w.findModalChainAncestor(func(p *window) bool {
			if s := send(p.nsWindow, "attachedSheet"); s != 0 {
				attached = s
				return true
			}
			return false
		})
		root = attached
	}
	return deepestAttachedSheet(root)
}

func (w *window) focusDeepestAttachedSheet() {
	if w.closed || w.destroyed || w.hidden || w.nsWindow == 0 {
		return
	}
	if target := deepestAttachedSheet(send(w.nsWindow, "attachedSheet")); target != 0 {
		send(target, "makeKeyAndOrderFront:", objc.ID(0))
	}
}

func (w *window) reconcileAttachmentTree() {
	w.reconcileNativeAttachment()
	w.reconcileChildAttachments()
}

func (w *window) reconcileNativeAttachment() {
	if w == nil || w.panel != nil {
		return
	}
	if w.parent == nil {
		if w.attach == attachChildWindow {
			w.attach = attachNone
		} else {
			w.planOwnSheetDetach(nil)
		}
		return
	}
	if w.usesNativeSheet() {
		if !w.canAttachSelfNow() || w.hasHiddenModalAncestor() || !w.parent.canHostNativeAttachments() {
			if w.attach == attachSheetActive {
				w.endSheet()
			} else if w.attach == attachSheetQueued && (w.closed || w.hidden || w.destroyed || w.nsWindow == 0) {
				w.planOwnSheetDetach(w.parent)
			}
			return
		}
		if w.attach == attachNone || w.attach == attachSheetQueued {
			if w.canAttachSheetNow() {
				w.attachSheet()
			} else if w.attach == attachNone && w.parent.hasBusyNativeSheet(w) {
				w.attach = attachSheetQueued
			}
		}
		return
	}
	if w.canAttachChildNow() {
		if w.attach == attachNone {
			send(w.parent.nsWindow, "addChildWindow:ordered:", w.nsWindow, windowOrderingAbove)
			w.attach = attachChildWindow
		}
	} else {
		w.detachChildWindowFromParent()
	}
}

func (w *window) reconcileChildAttachments() {
	if w == nil || len(w.children) == 0 {
		return
	}
	for _, c := range slices.Clone(w.children) {
		if c == nil || c.closed {
			continue
		}
		c.reconcileNativeAttachment()
		if !c.closed && !c.hidden {
			c.reconcileChildAttachments()
		}
	}
}

func (w *window) detachNativeAttachmentsForTransition() (nativeEnding bool) {
	w.detachChildAttachmentsForHideOrTransition()
	w.detachChildWindowFromParent()
	if !w.actsAsNativeSheet() {
		return false
	}
	if op, ending := w.planOwnSheetDetach(w.parent); ending {
		send(op.parentNS, "endSheet:", op.childNS)
		return true
	}
	return false
}

func (w *window) detachChildAttachmentsForHideOrTransition() {
	w.detachChildAttachmentsVisited(nil)
}

func (w *window) detachChildAttachmentsVisited(visited map[*window]struct{}) {
	if w == nil || len(w.children) == 0 {
		return
	}
	if visited == nil {
		visited = make(map[*window]struct{}, len(w.children)+1)
	}
	if _, seen := visited[w]; seen {
		return
	}
	visited[w] = struct{}{}
	for _, c := range slices.Clone(w.children) {
		if c == nil {
			continue
		}
		c.detachChildAttachmentsVisited(visited)
		if c.attach == attachChildWindow {
			c.detachChildWindowFromParent()
		} else if c.attach == attachSheetActive {
			c.endSheet()
		}
	}
}

type detachOp struct {
	parentNS, childNS objc.ID
	isSheet           bool
}

func canSendNativeEndSheet(parent, sheet *window) bool {
	return parent != nil && !parent.destroyed && parent.nsWindow != 0 &&
		sheet != nil && !sheet.destroyed && sheet.nsWindow != 0
}

// planOwnSheetDetach is the sole transition primitive for unwinding w's own
// sheet attachment. attachSheetEnding is entered only when a live native peer
// exists to receive endSheet:, and an already-ending sheet stays untouched so
// only onSheetEnded or app.shutdown can finish it.
func (w *window) planOwnSheetDetach(parent *window) (op detachOp, nativeEnding bool) {
	if w == nil {
		return detachOp{}, false
	}
	switch w.attach {
	case attachSheetActive:
		if canSendNativeEndSheet(parent, w) {
			w.attach = attachSheetEnding
			return detachOp{parentNS: parent.nsWindow, childNS: w.nsWindow, isSheet: true}, true
		}
		// Without a live native peer, endSheet: cannot run and no completion
		// callback will fire; reset straight to attachNone and release hold.
		w.attach = attachNone
		w.releaseSheetHold()
		return detachOp{}, false
	case attachSheetQueued:
		w.attach = attachNone
		return detachOp{}, false
	default:
		return detachOp{}, false
	}
}

// collectDescendantSheetDetachesVisited updates descendant attachment state and
// collects bottom-up native detach operations along contiguous sheet links. It
// detaches direct modeless children on an active sheet without recursing past
// them into independent modeless subtrees.
func (w *window) collectDescendantSheetDetachesVisited(visited map[*window]struct{}, ops *[]detachOp) {
	if w == nil || len(w.children) == 0 {
		return
	}
	if _, seen := visited[w]; seen {
		return
	}
	visited[w] = struct{}{}
	for _, c := range slices.Clone(w.children) {
		if c == nil {
			continue
		}
		if !c.nativeSheet {
			if c.attach == attachChildWindow {
				*ops = append(*ops, detachOp{parentNS: w.nsWindow, childNS: c.nsWindow, isSheet: false})
				c.attach = attachNone
			}
			continue
		}
		c.collectDescendantSheetDetachesVisited(visited, ops)
		if op, nativeEnding := c.planOwnSheetDetach(w); nativeEnding {
			*ops = append(*ops, op)
		}
	}
}

func (w *window) recordDirectDetach(parent, child *window, ops *[]detachOp) {
	if child.attach == attachChildWindow {
		var parentNS objc.ID
		if parent != nil {
			parentNS = parent.nsWindow
		}
		*ops = append(*ops, detachOp{parentNS: parentNS, childNS: child.nsWindow, isSheet: false})
		child.attach = attachNone
		return
	}
	if op, nativeEnding := child.planOwnSheetDetach(parent); nativeEnding {
		*ops = append(*ops, op)
	}
}

func (w *window) canPostHideNotify() bool {
	return w.live() && w.hidden && w.app != nil && !w.app.shuttingDown && !w.app.dead.Load()
}

func (w *window) detachTreeOnClose() {
	if w == nil {
		return
	}
	// Phase 1: pure state transition and bottom-up op collection with zero
	// AppKit outbound calls.
	w.pendingReveal = false
	w.pendingHideNotify = false
	children := w.children
	w.children = nil

	var visited map[*window]struct{}
	if len(children) > 0 {
		visited = make(map[*window]struct{}, len(children)+1)
		visited[w] = struct{}{}
	}
	var ops []detachOp
	var detachedSheets []*window
	for _, c := range children {
		if c == nil {
			continue
		}
		wasSheet := c.usesNativeSheet()
		hadPendingReveal := c.pendingReveal
		c.pendingReveal = false
		c.parent = nil
		if wasSheet && !c.closed && !c.hidden {
			c.hidden = true
			c.linkFiring = false
			c.cancelFrameTimer()
			c.resetPointerState()
			if c.ready && !hadPendingReveal && c.app != nil && !c.app.shuttingDown && !c.app.dead.Load() {
				c.pendingHideNotify = true
			}
			detachedSheets = append(detachedSheets, c)
		}
		if wasSheet {
			c.collectDescendantSheetDetachesVisited(visited, &ops)
		}
		w.recordDirectDetach(w, c, &ops)
	}
	clear(children)
	if p := w.parent; p != nil {
		for i, c := range p.children {
			if c == w {
				p.children = slices.Delete(p.children, i, i+1)
				break
			}
		}
		w.parent = nil
		w.recordDirectDetach(p, w, &ops)
	}

	// Phase 2: execute bottom-up AppKit detaches, then finalize post-state
	// occlusion, frame scheduling, and deferred visibility notifications.
	for _, op := range ops {
		if op.parentNS == 0 || op.childNS == 0 {
			continue
		}
		if op.isSheet {
			send(op.parentNS, "endSheet:", op.childNS)
		} else {
			send(op.parentNS, "removeChildWindow:", op.childNS)
		}
	}
	for _, c := range detachedSheets {
		if c.hidden {
			c.syncOcclusion()
			if c.live() && c.hidden && c.frameRequested && !c.inFrame {
				c.scheduleFrame()
			}
		}
		if !c.pendingHideNotify {
			continue
		}
		if !c.canPostHideNotify() {
			c.pendingHideNotify = false
			continue
		}
		child := c
		child.app.Post(func() {
			if !child.pendingHideNotify {
				return
			}
			child.pendingHideNotify = false
			if child.canPostHideNotify() {
				child.h.VisibilityChanged(false)
			}
		})
	}
}

func (w *window) attachSheet() {
	if !w.canAttachSheetNow() {
		return
	}
	p := w.parent
	revealNotify := w.pendingReveal
	w.pendingReveal = false
	if !w.sheetHeld {
		w.destroyHolds.Add(1)
		w.sheetHeld = true
	}
	w.attach = attachSheetActive
	w.applySizeLimits()
	block := newGuardedBlock(func(_ objc.Block, _ int64) {
		if w.app != nil {
			w.app.enterCallback()
			defer w.app.leaveCallback()
		}
		w.onSheetEnded(p)
	})
	send(p.nsWindow, "beginSheet:completionHandler:", w.nsWindow, block)
	block.Release()
	w.syncOcclusion()
	if revealNotify && w.live() && !w.hidden {
		w.h.VisibilityChanged(true)
	}
	if !w.closed && !w.hidden {
		w.reconcileChildAttachments()
	}
}

func (w *window) endSheet() {
	if w == nil {
		return
	}
	if op, nativeEnding := w.planOwnSheetDetach(w.parent); nativeEnding {
		send(op.parentNS, "endSheet:", op.childNS)
	}
}

func (w *window) onSheetEnded(p *window) {
	if w.attach == attachSheetActive || w.attach == attachSheetEnding {
		w.attach = attachNone
	}
	if w.closed || w.destroyed {
		if !w.destroyed && w.nsWindow != 0 {
			withPool(func() { send(w.nsWindow, "close") })
		}
		w.releaseSheetHold()
	} else {
		w.releaseSheetHold()
		if !w.hidden && w.canAttachSheetNow() {
			w.attachSheet()
		} else {
			w.syncOcclusion()
			if !w.usesNativeSheet() && w.pendingReveal {
				if a := w.app; a != nil && !a.shuttingDown && !a.dead.Load() {
					a.Post(func() {
						if a.shuttingDown || a.dead.Load() {
							w.pendingReveal = false
							return
						}
						if w.live() && !w.usesNativeSheet() && !w.isNativeSheetClosingOrHeld() && w.pendingReveal {
							w.pendingReveal = false
							w.Activate()
						}
					})
				} else {
					w.pendingReveal = false
				}
			}
		}
	}
	if p != nil && !p.closed && !p.destroyed && !p.hidden && p.app != nil && p.app.running && !p.app.shuttingDown {
		p.app.Post(func() {
			if !p.closed && !p.destroyed && !p.hidden && !p.isFullScreenTransition() {
				p.reconcileChildAttachments()
			}
		})
	}
}

func (w *window) releaseSheetHold() {
	if w == nil || !w.sheetHeld {
		return
	}
	w.sheetHeld = false
	if w.destroyHolds.Add(-1) == 0 && w.destroyPending && w.app != nil {
		w.app.scheduleReclaim()
	}
}

func (w *window) parentCenterTargetFrame(childSize nsSize) (nsRect, bool) {
	if w.parent == nil || w.parent.closed || w.parent.destroyed || w.parent.nsWindow == 0 || w.usesNativeSheet() {
		return nsRect{}, false
	}
	parentFrame := msgRect(w.parent.nsWindow, sel("frame"))
	screen := send(w.parent.nsWindow, "screen")
	if screen == 0 {
		screen = send(w.nsWindow, "screen")
	}
	if screen == 0 {
		screen = send(class("NSScreen"), "mainScreen")
	}
	var workArea nsRect
	if screen != 0 {
		workArea = msgRect(screen, sel("visibleFrame"))
	}
	return macCenterFrameOverParent(parentFrame, childSize, workArea), true
}

// SetModalBlocked implements platform.ModalWindow.
func (w *window) SetModalBlocked(blocked bool) {
	assertMain("Window.SetModalBlocked")
	if w.closed || w.panel != nil || w.modalBlocked == blocked {
		return
	}
	w.modalBlocked = blocked
	if blocked {
		w.resetPointerState()
	}
	if w.nsWindow == 0 || w.isDialogOrUtility() {
		return
	}
	withPool(func() {
		for _, btnIdx := range []uint64{1, 2} { // NSWindowMiniaturizeButton, NSWindowZoomButton
			if btn := send(w.nsWindow, "standardWindowButton:", btnIdx); btn != 0 {
				enable := !blocked
				if btnIdx == 2 && !w.canMaximize() && !w.canFullScreen() {
					enable = false
				}
				send(btn, "setEnabled:", enable)
			}
		}
	})
}

// ModalAttention implements platform.ModalWindow.
func (w *window) ModalAttention() {
	assertMain("Window.ModalAttention")
	if w.closed {
		return
	}
	if nsBeep != nil {
		nsBeep()
	}
}
