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
	windowOrderingBelow           = int64(-1)
	windowLevelNormal             = int64(0) // NSNormalWindowLevel
)

type windowAttachState uint8

const (
	attachNone windowAttachState = iota
	attachChildWindow
	attachSheetActive
	attachSheetEnding
	attachSheetQueued // waiting for an active or ending sheet on the same parent
)

var (
	_ platform.ModalWindow             = (*window)(nil)
	_ platform.ModalBlockScopeWindow   = (*window)(nil)
	_ platform.NonActivatingShowWindow = (*window)(nil)
)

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
func (w *window) canAttachSheetState(parentMiniaturized, parentAttached, externalModalBlocked bool) bool {
	if w == nil || !w.usesNativeSheet() || !w.canAttachEndpointState(true, false, false) ||
		(w.attach != attachNone && w.attach != attachSheetQueued) || w.hasHiddenModalAncestor() || externalModalBlocked {
		return false
	}
	p := w.parent
	if !p.canHostNativeAttachmentsState(true, parentMiniaturized) {
		return false
	}
	return !parentAttached && !p.hasBusyChildSheet(w)
}

func (w *window) canAttachSheetNow() bool {
	if w == nil || !w.canAttachSheetState(false, false, w.isSheetAttachBlockedByExternalModal()) ||
		!w.canAttachSelfNow() || !w.parent.canHostNativeAttachments() {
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
			} else if w.attach == attachNone && (w.isSheetAttachBlockedByExternalModal() || w.parent.hasBusyNativeSheet(w)) {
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
			if c.live() {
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

func (w *window) isActiveVisibleSheet() bool {
	return !w.closed && !w.hidden && w.attach == attachSheetActive
}

func (w *window) attachSheet() {
	if !w.canAttachSheetNow() {
		return
	}
	p := w.parent
	revealNotify := w.pendingReveal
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
		if w.isActiveVisibleSheet() {
			w.pendingReveal = false
		}
	} else {
		w.pendingReveal = false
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

func (w *window) isDescendantOf(anc *window) bool {
	if w == nil || anc == nil || w == anc {
		return false
	}
	for cur, steps := w.parent, 0; cur != nil && steps < 1024; cur, steps = cur.parent, steps+1 {
		if cur == anc {
			return true
		}
	}
	return false
}

func (w *window) isSelfOrDescendantOf(anc *window) bool {
	return w != nil && anc != nil && (w == anc || w.isDescendantOf(anc))
}

func (w *window) isLiveRegularVisible() bool {
	return w != nil && !w.closed && !w.destroyed && w.panel == nil && !w.hidden
}

func (a *app) activeAppModal() *window {
	if a == nil {
		return nil
	}
	for _, w := range slices.Backward(a.windows) {
		if !w.isLiveRegularVisible() {
			continue
		}
		if w.modality == platform.WindowModalityApplication && !w.hasHiddenModalAncestor() {
			return w
		}
	}
	return nil
}

func (a *app) hasActiveWindowModalDescendant(w *window) bool {
	if a == nil || w == nil {
		return false
	}
	for _, cand := range a.windows {
		if cand == w || !cand.isLiveRegularVisible() {
			continue
		}
		if cand.modality == platform.WindowModalityWindow && !cand.hasHiddenModalAncestor() && cand.isDescendantOf(w) {
			return true
		}
	}
	return false
}

func (a *app) hasActiveDescendantFilePanel(w *window) bool {
	if a == nil || w == nil || len(a.filePanels) == 0 {
		return false
	}
	for _, cand := range a.windows {
		if cand == w || !cand.isLiveRegularVisible() || cand.nsWindow == 0 {
			continue
		}
		if a.filePanels[cand.nsWindow] != nil && !cand.hasHiddenModalAncestor() && cand.isDescendantOf(w) {
			return true
		}
	}
	return false
}

// isBlockedForNewFilePanel reports whether parent w is already blocked by
// another modal window or file panel. It allows ModalBlockDirectSheetHost when
// no competing modal child or descendant file panel exists, because core
// pre-syncs parent to DirectSheetHost right before launching this file panel.
func (w *window) isBlockedForNewFilePanel() bool {
	if w == nil || w.app == nil {
		return false
	}
	if w.modalBlockScope == platform.ModalBlockAppExternal ||
		w.modalBlockScope == platform.ModalBlockDescendantNonSheet {
		return true
	}
	return w.app.higherPriorityModalBlockerFor(w) != nil ||
		w.app.hasActiveWindowModalDescendant(w) ||
		w.app.hasActiveDescendantFilePanel(w)
}

func (a *app) higherPriorityModalBlockerFor(w *window) *window {
	if a == nil || w == nil {
		return nil
	}
	if !slices.Contains(a.windows, w) && w.modality == platform.WindowModalityApplication && !w.hidden && !w.hasHiddenModalAncestor() {
		return nil
	}
	mApp := a.activeAppModal()
	if mApp != nil && !w.isSelfOrDescendantOf(mApp) {
		return mApp
	}
	return nil
}

// isSheetAttachBlockedByExternalModal blocks native sheet attachment ONLY on
// app-level external modality (core ModalBlockAppExternal or pre-sync local
// AppModal / unowned file panel). DirectSheetHost and DescendantNonSheet never
// prevent a sheet from attaching to its own parent.
func (w *window) isSheetAttachBlockedByExternalModal() bool {
	if w == nil {
		return false
	}
	if w.modalBlockScope == platform.ModalBlockAppExternal {
		return true
	}
	if w.app != nil && (w.app.filePanels[0] != nil || w.app.higherPriorityModalBlockerFor(w) != nil) {
		return true
	}
	return false
}

func (a *app) reconcileQueuedSheets() {
	if a == nil || a.shuttingDown {
		return
	}
	for _, w := range slices.Clone(a.windows) {
		if w == nil || w.closed || w.destroyed || w.hidden ||
			!w.usesNativeSheet() || w.attach != attachSheetQueued {
			continue
		}
		if w.isSheetAttachBlockedByExternalModal() {
			continue
		}
		w.reconcileNativeAttachment()
		if w.isActiveVisibleSheet() {
			w.reconcileChildAttachments()
		}
	}
}

func (w *window) orderNonActivatingBelow(blocker *window) {
	if w == nil || w.closed || w.destroyed || w.nsWindow == 0 {
		return
	}
	if blocker != nil && !blocker.closed && !blocker.destroyed && blocker.nsWindow != 0 {
		if winNum := int64(send(blocker.nsWindow, "windowNumber")); winNum > 0 {
			send(w.nsWindow, "orderWindow:relativeTo:", windowOrderingBelow, winNum)
			return
		}
	}
	send(w.nsWindow, "orderFront:", objc.ID(0))
}

// darwinDemoteLevelForBlocker reports whether a floating window at curLevel
// must temporarily lower its level to stay beneath blockerLevel.
func darwinDemoteLevelForBlocker(curLevel, blockerLevel int64) (newLevel int64, demote bool) {
	if curLevel > blockerLevel {
		return blockerLevel, true
	}
	return curLevel, false
}

func (w *window) isLiveNativeUtilityWindow() bool {
	return w != nil && !w.closed && !w.destroyed && w.panel == nil && w.nsWindow != 0 &&
		w.kind == platform.WindowKindUtility
}

func (w *window) syncUtilityLevelForModalScope(scope platform.ModalBlockScope) {
	if !w.isLiveNativeUtilityWindow() {
		return
	}
	if scope == platform.ModalBlockAppExternal {
		blocker := w.app.higherPriorityModalBlockerFor(w)
		targetLevel := windowLevelNormal
		if blocker != nil && blocker.nsWindow != 0 {
			targetLevel = int64(send(blocker.nsWindow, "level"))
		}
		curLevel := int64(send(w.nsWindow, "level"))
		origLevel := curLevel
		if w.windowLevelDemoted {
			origLevel = int64(w.savedWindowLevel)
		}
		goal, demote := darwinDemoteLevelForBlocker(origLevel, targetLevel)
		if demote {
			if !w.windowLevelDemoted {
				w.savedWindowLevel = int32(origLevel)
				w.windowLevelDemoted = true
			}
			if curLevel != goal {
				send(w.nsWindow, "setLevel:", goal)
			}
		} else if w.windowLevelDemoted {
			if curLevel != origLevel {
				send(w.nsWindow, "setLevel:", origLevel)
			}
			w.windowLevelDemoted = false
			w.savedWindowLevel = 0
		}
		if !w.hidden && blocker != nil {
			w.orderNonActivatingBelow(blocker)
		}
		return
	}
	if w.windowLevelDemoted {
		send(w.nsWindow, "setLevel:", int64(w.savedWindowLevel))
		w.windowLevelDemoted = false
		w.savedWindowLevel = 0
	}
}

// reconcileAppModalUtilityLevels refreshes floating utility window levels
// against the live topmost AppModal (or unowned file panel) so pre-sync
// demotions recover if the blocker closes/hides before core syncs, and level
// transitions between AppModal windows of different levels (e.g. L3 <-> L0)
// adjust bidirectionally.
func (a *app) reconcileAppModalUtilityLevels() {
	if a == nil || a.shuttingDown {
		return
	}
	reconcileOne := func(w *window) {
		if !w.isLiveNativeUtilityWindow() {
			return
		}
		scope := w.modalBlockScope
		if scope != platform.ModalBlockAppExternal &&
			(a.higherPriorityModalBlockerFor(w) != nil || a.filePanels[0] != nil) {
			scope = platform.ModalBlockAppExternal
		}
		w.syncUtilityLevelForModalScope(scope)
	}
	// Reconcile the live topmost AppModal first so other utility windows observe
	// its restored level rather than a stale demoted level.
	active := a.activeAppModal()
	if active != nil {
		reconcileOne(active)
	}
	for _, w := range a.windows {
		if w == active {
			continue
		}
		reconcileOne(w)
	}
}

func (w *window) notifyAppModalVisibilityOrCloseEnded() {
	if w == nil || w.modality != platform.WindowModalityApplication || w.app == nil || w.app.shuttingDown {
		return
	}
	withPool(func() {
		w.app.reconcileAppModalUtilityLevels()
	})
	if w.app.running {
		w.app.Post(w.app.reconcileQueuedSheets)
	}
}

func (w *window) hasOwnActiveDirectNativeSheet() bool {
	if w == nil || w.nsWindow == 0 {
		return false
	}
	for _, c := range w.children {
		if c != nil && !c.closed && !c.destroyed && !c.hidden && c.usesNativeSheet() && c.attach == attachSheetActive {
			return true
		}
	}
	if w.app != nil && w.app.filePanels != nil {
		if slot := w.app.filePanels[w.nsWindow]; slot != nil &&
			slot.sheetParentID == w.nsWindow &&
			slot.state.Load() == panelStateOpen {
			return true
		}
	}
	return false
}

func (w *window) refusesKeyForModalState(scope platform.ModalBlockScope, hasOwnActiveSheet bool) bool {
	if w == nil || w.panel != nil || w.closed || w.destroyed || !w.modalBlocked {
		return false
	}
	switch scope {
	case platform.ModalBlockNone:
		return false
	case platform.ModalBlockDirectSheetHost:
		return !hasOwnActiveSheet
	case platform.ModalBlockDescendantNonSheet, platform.ModalBlockAppExternal:
		return true
	default:
		return true
	}
}

func (w *window) refusesKeyForModal() bool {
	return w.refusesKeyForModalState(w.modalBlockScope, w.hasOwnActiveDirectNativeSheet())
}

// SetModalBlocked implements platform.ModalWindow.
func (w *window) SetModalBlocked(blocked bool) {
	if blocked {
		w.SetModalBlockScope(platform.ModalBlockAppExternal)
		return
	}
	w.SetModalBlockScope(platform.ModalBlockNone)
}

// SetModalBlockScope implements platform.ModalBlockScopeWindow.
func (w *window) SetModalBlockScope(scope platform.ModalBlockScope) {
	assertMain("Window.SetModalBlockScope")
	if w.closed || w.panel != nil {
		return
	}
	blocked := scope != platform.ModalBlockNone
	prevBlocked := w.modalBlocked
	prevScope := w.modalBlockScope
	if prevBlocked == blocked && prevScope == scope {
		return
	}
	w.modalBlocked = blocked
	w.modalBlockScope = scope
	done := false
	defer func() {
		// Roll back local dedup state on callback panic so core's retry reliably
		// replays unfinished pointer-reset / level / queued-sheet side effects.
		if !done && !w.closed && w.modalBlocked == blocked && w.modalBlockScope == scope {
			w.modalBlocked = prevBlocked
			w.modalBlockScope = prevScope
		}
	}()
	if blocked && !prevBlocked {
		w.resetPointerState()
		if w.closed || w.modalBlockScope != scope {
			done = true
			return
		}
	}
	if w.nsWindow != 0 && !w.isDialogOrUtility() && prevBlocked != blocked {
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
	withPool(func() {
		w.syncUtilityLevelForModalScope(scope)
		if w.modality == platform.WindowModalityApplication && w.app != nil && !w.closed && !w.hidden {
			w.app.reconcileAppModalUtilityLevels()
		}
		// Sole authoritative AppExternal-unblock edge for queued native sheets:
		// covers AppExternal -> None, DirectSheetHost (nested sheets), and
		// DescendantNonSheet (P -> S1(Sheet) -> U(Utility, WindowModal)).
		if prevScope == platform.ModalBlockAppExternal && scope != platform.ModalBlockAppExternal &&
			!w.closed && !w.hidden && w.usesNativeSheet() {
			if w.attach == attachSheetQueued {
				w.reconcileNativeAttachment()
			}
			if w.isActiveVisibleSheet() && w.pendingReveal && w.live() {
				w.h.VisibilityChanged(true)
				if w.isActiveVisibleSheet() {
					w.pendingReveal = false
				}
			}
			if w.isActiveVisibleSheet() {
				w.reconcileChildAttachments()
			}
		}
	})
	done = true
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
