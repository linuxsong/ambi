package ui

import (
	"errors"
	"fmt"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

// WindowKind describes the semantic role of a window.
type WindowKind uint8

const (
	// WindowKindRegular is a standard top-level application window.
	WindowKindRegular WindowKind = iota
	// WindowKindDialog is a secondary dialog window (no maximize button by default).
	WindowKindDialog
	// WindowKindUtility is a floating tool or inspector panel. It skips the
	// taskbar and does not by itself keep the application running under
	// SetQuitOnLastWindowClosed.
	WindowKindUtility
)

// String returns "regular", "dialog" or "utility".
func (k WindowKind) String() string {
	switch k {
	case WindowKindRegular:
		return "regular"
	case WindowKindDialog:
		return "dialog"
	case WindowKindUtility:
		return "utility"
	default:
		return fmt.Sprintf("WindowKind(%d)", uint8(k))
	}
}

func (k WindowKind) valid() bool {
	return k <= WindowKindUtility
}

// WindowModality describes which other windows are blocked while a window is
// open and visible.
type WindowModality uint8

const (
	// WindowModalityNone blocks no other windows.
	WindowModalityNone WindowModality = iota
	// WindowModalityWindow blocks the window's Parent and all of its ancestors.
	WindowModalityWindow
	// WindowModalityApplication blocks every other window in the application
	// (including tray popup panels), except this window and its descendants.
	WindowModalityApplication
)

// String returns "none", "window" or "application".
func (m WindowModality) String() string {
	switch m {
	case WindowModalityNone:
		return "none"
	case WindowModalityWindow:
		return "window"
	case WindowModalityApplication:
		return "application"
	default:
		return fmt.Sprintf("WindowModality(%d)", uint8(m))
	}
}

func (m WindowModality) valid() bool {
	return m <= WindowModalityApplication
}

// Parent returns the owning parent window, or nil for top-level or closed windows.
func (w *Window) Parent() *Window {
	if w == nil || w.rt == nil || w.rt.closed || w.rt.parent == nil || w.rt.parent.closed {
		return nil
	}
	return w.rt.parent.handle
}

// Children returns the currently open direct child windows in opening order.
func (w *Window) Children() []*Window {
	if w == nil || w.rt == nil || w.rt.closed || len(w.rt.children) == 0 {
		return nil
	}
	out := make([]*Window, 0, len(w.rt.children))
	for _, c := range w.rt.children {
		if c != nil && !c.closed && c.handle != nil {
			out = append(out, c.handle)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Kind returns the window's semantic role.
func (w *Window) Kind() WindowKind {
	if w == nil || w.rt == nil {
		return WindowKindRegular
	}
	return w.rt.kind
}

// Modal returns the window's configured cross-window modality.
func (w *Window) Modal() WindowModality {
	if w == nil || w.rt == nil {
		return WindowModalityNone
	}
	return w.rt.modality
}

// Blocked reports whether this window is currently blocked by an active modal
// window or an owned modal file panel.
func (h *Headless) Blocked() bool {
	var blocked bool
	h.do(func() {
		blocked = h.w.isModalBlocked()
	})
	return blocked
}

// validateParent checks that parent is nil or an open ordinary window of a.
// Validation runs before any platform-specific fallback (including Headless,
// mobile, and Web) so invalid parents never silently degrade.
func (a *App) validateParent(parent *Window) (*windowRuntime, error) {
	if parent == nil {
		return nil, nil
	}
	if parent.rt == nil || parent.rt.detached || parent.rt.trayPanel != nil {
		return nil, errors.New("ui: invalid parent window")
	}
	if parent.rt.app != a {
		return nil, errors.New("ui: parent window belongs to a different App")
	}
	if parent.rt.isClosingOrClosed() {
		return nil, errors.New("ui: parent window is closing or closed")
	}
	return parent.rt, nil
}

func (a *App) validateWindowOptions(opts WindowOptions) (*windowRuntime, error) {
	if !opts.Kind.valid() {
		return nil, fmt.Errorf("ui: invalid window kind %d", opts.Kind)
	}
	if !opts.Modal.valid() {
		return nil, fmt.Errorf("ui: invalid window modality %d", opts.Modal)
	}
	parentRT, err := a.validateParent(opts.Parent)
	if err != nil {
		return nil, err
	}
	if opts.Modal == WindowModalityWindow && parentRT == nil {
		return nil, errors.New("ui: WindowModalityWindow requires a non-nil Parent")
	}
	return parentRT, nil
}

func (a *App) newClosedWindow(opts WindowOptions) *Window {
	if !opts.Kind.valid() {
		opts.Kind = WindowKindRegular
	}
	if !opts.Modal.valid() {
		opts.Modal = WindowModalityNone
	}
	w := newWindowRuntime(a, "", opts, nil)
	w.closed = true
	w.cancelContext()
	w.closeValues()
	return w.handle
}

func (w *windowRuntime) attachToParent(p *windowRuntime) {
	if p == nil || p == w || p.isDescendantOf(w) {
		return
	}
	w.parent = p
	p.children = append(p.children, w)
}

func (w *windowRuntime) detachFromParent() {
	p := w.parent
	if p == nil {
		return
	}
	w.parent = nil
	for i, c := range p.children {
		if c == w {
			p.children = slices.Delete(p.children, i, i+1)
			break
		}
	}
}

func (w *windowRuntime) isDescendantOf(anc *windowRuntime) bool {
	if w == nil || anc == nil || w == anc {
		return false
	}
	// Bounded walk guards against theoretical cycles even though Parent is
	// fixed at creation time.
	for cur, steps := w.parent, 0; cur != nil && steps < 1024; cur, steps = cur.parent, steps+1 {
		if cur == anc {
			return true
		}
	}
	return false
}

func (w *windowRuntime) isSelfOrDescendantOf(anc *windowRuntime) bool {
	return w != nil && anc != nil && (w == anc || w.isDescendantOf(anc))
}

func (w *windowRuntime) selfOrModalAncestorHidden() bool {
	for cur, steps := w, 0; cur != nil && steps < 1024; cur, steps = cur.parent, steps+1 {
		if cur.hidden {
			return true
		}
		if cur.modality != WindowModalityWindow {
			return false
		}
	}
	return false
}

func (w *windowRuntime) hasHiddenModalAncestor() bool {
	if w == nil {
		return false
	}
	return w.parent.selfOrModalAncestorHidden()
}

// isClosingOrClosed reports whether w has closed or has already committed to
// closing (so it no longer blocks ancestors or owns modal focus).
func (w *windowRuntime) isClosingOrClosed() bool {
	return w == nil || w.closed || w.closing || w.unblockingForClose
}

// isActiveModal reports whether w is currently acting as an open, visible modal
// window (and not already committed to closing).
func (w *windowRuntime) isActiveModal() bool {
	return !w.isClosingOrClosed() && !w.hidden && w.modality != WindowModalityNone &&
		!(w.modality == WindowModalityWindow && w.hasHiddenModalAncestor())
}

// canMaximize reports whether w is permitted to enter WindowStateMaximized.
func (w *windowRuntime) canMaximize() bool {
	return w != nil && !w.fixedSize && w.kind != WindowKindDialog && w.kind != WindowKindUtility
}

// activeAppModal returns the most recently opened active application-modal
// window, or nil if none is active.
func (a *App) activeAppModal() *windowRuntime {
	if a == nil || a.modalWindows == 0 {
		return nil
	}
	for i := len(a.windows) - 1; i >= 0; i-- {
		w := a.windows[i]
		if !w.isClosingOrClosed() && !w.hidden && w.modality == WindowModalityApplication {
			return w
		}
	}
	return nil
}

// directModalBlocker returns the most recently opened active window that blocks
// w through window-level modality (a descendant with WindowModalityWindow or a
// descendant owning an active native file panel).
func (w *windowRuntime) directModalBlocker() *windowRuntime {
	if w == nil || w.closed || w.app == nil {
		return nil
	}
	a := w.app
	if a.modalWindows == 0 && a.ownedModalFilePanels == 0 {
		return nil
	}
	for i := len(a.windows) - 1; i >= 0; i-- {
		cand := a.windows[i]
		if cand == w || cand.isClosingOrClosed() {
			continue
		}
		isWindowModal := !cand.hidden && cand.modality == WindowModalityWindow && !cand.hasHiddenModalAncestor()
		isFilePanel := !cand.hidden && cand.modalFilePanels > 0 && !(cand.modality == WindowModalityWindow && cand.hasHiddenModalAncestor())
		if !isWindowModal && !isFilePanel {
			continue
		}
		if cand.isDescendantOf(w) {
			return cand
		}
	}
	return nil
}

// topmostModalTarget follows nested modal descendants starting from root until
// reaching the topmost unblocked modal leaf.
func (a *App) topmostModalTarget(root *windowRuntime) *windowRuntime {
	cur := root
	for range 1024 {
		next := cur.directModalBlocker()
		if next == nil || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

// modalBlock returns the topmost modal window currently blocking w, or
// ownFilePanel == true when w is blocked directly by an owned file panel on w
// itself (with no modal descendant above it).
//
// In the common case with no active modal windows and no owned file panels,
// this is an O(1) zero-allocation check on two integer counters.
func (w *windowRuntime) modalBlock() (blocker *windowRuntime, ownFilePanel bool) {
	if w == nil || w.closed || w.detached || w.app == nil {
		return nil, false
	}
	if w.verifySource != nil {
		return w.verifySource.modalBlock()
	}
	a := w.app
	if a.modalWindows == 0 && a.ownedModalFilePanels == 0 {
		return nil, false
	}
	if appModal := a.activeAppModal(); appModal != nil {
		if !w.isSelfOrDescendantOf(appModal) {
			return a.topmostModalTarget(appModal), false
		}
	}
	if b := w.directModalBlocker(); b != nil {
		return a.topmostModalTarget(b), false
	}
	if w.modalFilePanels > 0 {
		return nil, true
	}
	return nil, false
}

func (w *windowRuntime) isModalBlocked() bool {
	b, fp := w.modalBlock()
	return b != nil || fp
}

func (w *windowRuntime) modalBlockedMessage(blocker *windowRuntime, ownFilePanel bool) string {
	if blocker != nil {
		return fmt.Sprintf("window %s is blocked by modal window %s", w.id, blocker.id)
	}
	if ownFilePanel {
		return fmt.Sprintf("window %s is blocked by a modal file panel", w.id)
	}
	return fmt.Sprintf("window %s is blocked by a modal dialog", w.id)
}

// syncModalState recomputes modal counters, closes open tray panels while an
// application-modal window is active, and drives modal-block transitions
// (enterVisibleModalBlock, native SetModalBlocked, host restoration) on every
// window whose blocked state changed.
func (a *App) syncModalState() {
	if a == nil {
		return
	}
	if a.syncingModal {
		a.syncModalAgain = true
		a.recomputeModalCounts()
		return
	}
	a.syncingModal = true
	completed := false
	defer func() {
		a.syncingModal = false
		a.syncModalAgain = false
		if !completed {
			a.recomputeModalCounts()
			clear(a.pendingPlatformHides)
			a.pendingPlatformHides = nil
		}
	}()

	converged := false
	var replay map[*windowRuntime]bool
	for range 16 {
		a.syncModalAgain = false
		pendingReplay := replay
		replay = nil

		a.recomputeModalCounts()

		type modalRevoked struct {
			w       *windowRuntime
			plan    teardownPlan
			hideGen uint64
			done    bool
		}
		var revoked []modalRevoked
		revokeStage1 := func(w *windowRuntime) {
			if w == nil || w.closed {
				return
			}
			if idx := slices.IndexFunc(revoked, func(r modalRevoked) bool { return r.w == w }); idx >= 0 {
				if !revoked[idx].done {
					w.revokeActiveInputForModal()
				}
				return
			}
			w.revokeActiveInputForModal()
			if a.activeAppModal() != nil && w.trayPanel != nil && (w.trayPanel.open || w.trayPanel.showPhase == trayShowPendingOpen) {
				return
			}
			if w.hidden || w.isClosingOrClosed() || a.gpuState == gpuStateFatal {
				return
			}
			revoked = append(revoked, modalRevoked{w: w, plan: w.retireModalStage1(), hideGen: w.hideGeneration})
		}

		// Stage 1: in-memory pre-freeze across windows entering modal-blocked state
		// (or pending ABA replay) before any re-entrant Tray/platform/handler outbound.
		a.eachRuntime(func(w *windowRuntime) {
			if !w.closed && w.isModalBlocked() && (!w.modalBlocked || pendingReplay[w]) {
				revokeStage1(w)
			}
		})

		// Stage 2a: close open/pending-open tray panels when app-modal is active,
		// and fill in Stage 1 for any newly blocked runtimes.
		if a.activeAppModal() != nil {
			for _, t := range slices.Clone(a.trays) {
				if a.activeAppModal() == nil {
					break
				}
				if t != nil && !t.closed && t.panel != nil && (t.panel.open || t.panel.showPhase == trayShowPendingOpen) {
					t.panel.close()
				}
			}
		}

		var runtimes []*windowRuntime
		a.eachRuntime(func(w *windowRuntime) {
			if !w.closed {
				runtimes = append(runtimes, w)
			}
		})
		for _, w := range runtimes {
			if !w.closed && !w.modalBlocked && w.isModalBlocked() {
				revokeStage1(w)
			}
		}

		// Stage 2b: commit real blocked-state transitions 1:1 with platform,
		// and record stack-local ABA replays without ever resetting w.modalBlocked.
		for _, w := range runtimes {
			if w.closed {
				continue
			}
			nowBlocked := w.isModalBlocked()
			replaying := pendingReplay[w] && w.modalBlocked && nowBlocked
			if nowBlocked == w.modalBlocked && !replaying {
				continue
			}
			if !replaying {
				w.modalBlocked = nowBlocked
				if mw, ok := w.plat.(platform.ModalWindow); ok {
					mw.SetModalBlocked(nowBlocked)
				}
			}
			if w.isClosingOrClosed() || a.gpuState == gpuStateFatal {
				continue
			}
			if !nowBlocked {
				if idx := slices.IndexFunc(revoked, func(r modalRevoked) bool { return r.w == w && !r.done }); idx >= 0 {
					revoked[idx].done = true
					w.finishModalRetirement(&revoked[idx].plan, revoked[idx].hideGen)
				}
				if !w.isClosingOrClosed() && !w.isModalBlocked() && a.gpuState != gpuStateFatal {
					w.restoreAfterModalUnblock()
				}
				continue
			}
			if w.hidden {
				w.syncHostsForModalState(true, false)
				if !w.isClosingOrClosed() && w.presented != nil && len(w.lastHosts) > 0 {
					w.markDirtyNoFrame()
				}
				continue
			}
			var plan teardownPlan
			hideGen := w.hideGeneration
			if idx := slices.IndexFunc(revoked, func(r modalRevoked) bool { return r.w == w && !r.done }); idx >= 0 {
				revoked[idx].done = true
				if revoked[idx].hideGen == hideGen {
					plan = revoked[idx].plan
				} else {
					w.commitModalDirtyOnly(&revoked[idx].plan)
					w.revokeActiveInputForModal()
					plan = w.retireModalStage1()
				}
			} else {
				w.revokeActiveInputForModal()
				plan = w.retireModalStage1()
			}
			if !w.enterVisibleModalBlock(&plan, hideGen) && !w.isClosingOrClosed() && w.isModalBlocked() {
				if w.hidden {
					if a.gpuState != gpuStateFatal {
						w.syncHostsForModalState(true, false)
						if !w.isClosingOrClosed() && w.presented != nil && len(w.lastHosts) > 0 {
							w.markDirtyNoFrame()
						}
					}
				} else if w.hideGeneration != hideGen {
					if replay == nil {
						replay = make(map[*windowRuntime]bool)
					}
					replay[w] = true
					a.syncModalAgain = true
				}
			}
		}

		// Stage 2c: finish retirement for transient modal cycles whose windows
		// unblocked before Stage 2b reached them.
		if a.gpuState != gpuStateFatal {
			for i := range revoked {
				if r := &revoked[i]; !r.done && !r.w.isClosingOrClosed() {
					r.done = true
					r.w.finishModalRetirement(&r.plan, r.hideGen)
				}
			}
		}

		// In Headless mode, never leave a modal-blocked window marked active.
		if a.plat == nil && a.gpuState != gpuStateFatal && (a.modalWindows > 0 || a.ownedModalFilePanels > 0) {
			for _, w := range runtimes {
				if w.closed || w.hidden || !w.winActive.value {
					continue
				}
				blocker, ownFP := w.modalBlock()
				if blocker != nil && !blocker.closed && !blocker.hidden && !blocker.isModalBlocked() {
					a.activateRuntime(blocker)
					break
				}
				if blocker != nil || ownFP {
					w.setActive(false)
				}
			}
		}

		if !a.syncModalAgain && len(replay) == 0 {
			converged = true
			break
		}
	}
	if !converged {
		a.finalizeModalUnblocks()
	}
	completed = true
	a.syncingModal = false
	a.syncModalAgain = false
	a.drainPendingPlatformHides()
}

func (a *App) recomputeModalCounts() {
	modalCount := 0
	ownedFileCount := 0
	for _, w := range a.windows {
		if w.isClosingOrClosed() {
			continue
		}
		if !w.hidden && w.modality != WindowModalityNone && (w.modality != WindowModalityWindow || !w.hasHiddenModalAncestor()) {
			modalCount++
		}
		if w.modalFilePanels > 0 {
			ownedFileCount += w.modalFilePanels
		}
	}
	a.modalWindows = modalCount
	a.ownedModalFilePanels = ownedFileCount
}

func (a *App) finalizeModalUnblocks() {
	for {
		a.recomputeModalCounts()
		var runtimes []*windowRuntime
		a.eachRuntime(func(w *windowRuntime) {
			if !w.closed {
				runtimes = append(runtimes, w)
			}
		})
		progressed := false
		for _, w := range runtimes {
			if w.closed || !w.modalBlocked {
				continue
			}
			a.recomputeModalCounts()
			if w.isModalBlocked() {
				continue
			}
			progressed = true
			w.modalBlocked = false
			if mw, ok := w.plat.(platform.ModalWindow); ok {
				mw.SetModalBlocked(false)
			}
			a.recomputeModalCounts()
			if !w.isClosingOrClosed() && !w.isModalBlocked() && a.gpuState != gpuStateFatal {
				w.restoreAfterModalUnblock()
			}
		}
		if !progressed {
			break
		}
	}
	a.recomputeModalCounts()
}

func (a *App) drainPendingPlatformHides() {
	for len(a.pendingPlatformHides) > 0 {
		batch := a.pendingPlatformHides
		a.pendingPlatformHides = nil
		for i, item := range batch {
			batch[i] = pendingHideWindow{}
			item.rt.finishHidePlatform(item.hideGen)
		}
	}
}

func (w *windowRuntime) retireModalStage1() teardownPlan {
	plan := w.retireAllInternal(retireModalBlock)
	w.typed = typeahead{}
	w.retireTooltipInternal(&plan)
	return plan
}

func (w *windowRuntime) commitModalDirtyOnly(plan *teardownPlan) {
	if w == nil || w.closed || plan == nil {
		return
	}
	dirty := plan.needDirty || plan.pressPaintID != "" || (!plan.hoverInvalidated && len(plan.hoverLeft) > 0)
	plan.needDirty = false
	plan.pressPaintID = ""
	plan.hoverInvalidated = true
	if dirty {
		w.markDirtyNoFrame()
	}
}

func (w *windowRuntime) finishModalRetirement(plan *teardownPlan, hideGen uint64) bool {
	alive := func() bool {
		return !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && w.hideGeneration == hideGen
	}
	abort := func() bool {
		if !w.isClosingOrClosed() {
			w.commitModalDirtyOnly(plan)
		}
		return false
	}
	if w == nil || plan == nil || !alive() {
		return abort()
	}
	hadClearTextInput := plan.clearTextInput
	w.deliverTeardownHostIMEAndTextInputWhile(plan, alive)
	if !alive() {
		return abort()
	}
	if hadClearTextInput && !w.isModalBlocked() && w.plat != nil && w.presented != nil {
		w.syncTextInput(w.presented)
		if !alive() {
			return abort()
		}
	}
	rel := plan.hostRelease
	plan.hostRelease = hostReleasePlan{}
	w.deliverHostReleasePlanWhile(rel, alive)
	if !alive() {
		return abort()
	}
	w.deliverHostLeavePlanWhile(plan, 0, alive)
	if !alive() {
		return abort()
	}
	w.applyTeardownPaintOnly(plan)
	if !alive() {
		return abort()
	}
	if plan.dragLeave != nil {
		leave := plan.dragLeave
		plan.dragLeave = nil
		w.dispatchFrozenDragLeave(leave)
		if !alive() {
			return abort()
		}
	}
	if plan.hasDragEnd {
		end := plan.dragEnd
		plan.hasDragEnd = false
		plan.dragEnd = frozenDragEnd{}
		w.dispatchFrozenDragEndWhile(end, alive)
		if !alive() {
			return abort()
		}
	}
	if len(plan.frozenHoverLeaves) > 0 {
		leaves := plan.frozenHoverLeaves
		plan.frozenHoverLeaves = nil
		w.dispatchFrozenHoverLeavesWhile(leaves, true, alive)
		if !alive() {
			return abort()
		}
	}
	return true
}

func (w *windowRuntime) convergeModalLayersAndHosts(hideGen uint64, flushInitial bool) bool {
	alive := func() bool {
		return !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && w.hideGeneration == hideGen
	}
	activeBlocked := func() bool {
		return alive() && w.isModalBlocked() && w.app.gpuState != gpuStateFatal
	}
	if !activeBlocked() {
		return alive()
	}
	if flushInitial && w.presented != nil && (w.needsFrame || w.app.values.hasPendingDerived()) {
		if !w.canProduceSyncFrame() {
			w.pendingModalDismiss = true
			w.deferInputOrFrame()
			return true
		}
		w.produceFrame(true)
		if !activeBlocked() {
			return alive()
		}
	}
	for range 8 {
		if !activeBlocked() {
			break
		}
		if !w.dismissAllLayersWhile(activeBlocked) {
			break
		}
		if !activeBlocked() {
			break
		}
		if w.presented != nil {
			if !w.canProduceSyncFrame() {
				w.pendingModalDismiss = true
				w.deferInputOrFrame()
				if flushInitial {
					return true
				}
				break
			}
			w.produceFrame(true)
		}
	}
	if activeBlocked() {
		w.syncHostsForModalState(true, false)
		if activeBlocked() && w.presented != nil && len(w.lastHosts) > 0 {
			w.markDirty()
		}
	}
	return alive()
}

func (w *windowRuntime) suppressWindowForModal(hideGen uint64) bool {
	alive := func() bool {
		return !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && w.hideGeneration == hideGen
	}
	activeBlocked := func() bool {
		return alive() && w.isModalBlocked() && w.app.gpuState != gpuStateFatal
	}
	if !activeBlocked() {
		return alive()
	}
	if w.plat != nil {
		w.plat.SetCursor(platform.CursorDefault)
		if !activeBlocked() {
			return alive()
		}
	}
	w.leaveMenuBar()
	if !activeBlocked() {
		return alive()
	}
	w.closeFocusedCompletion()
	if !activeBlocked() {
		return alive()
	}
	w.cancelAllWebPopupsWhile(activeBlocked)
	if !activeBlocked() {
		return alive()
	}
	if activeBlocked() && w.plat != nil && w.keyCapture {
		w.keyCapture = false
		w.plat.SetKeyCapture(false)
		if !activeBlocked() {
			return alive()
		}
	}
	w.leaveDateSegment(w.focusedNode(), "")
	if !activeBlocked() {
		return alive()
	}
	return w.convergeModalLayersAndHosts(hideGen, false)
}

func (w *windowRuntime) enterVisibleModalBlock(plan *teardownPlan, hideGen uint64) bool {
	if !w.finishModalRetirement(plan, hideGen) {
		return false
	}
	return w.suppressWindowForModal(hideGen)
}

// convergeModalDismiss completes layer dismissal and frame convergence after a
// modal block interrupted an active input dispatch or frame production.
func (w *windowRuntime) convergeModalDismiss() {
	if w == nil {
		return
	}
	w.pendingModalDismiss = false
	if w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || !w.isModalBlocked() || w.app.gpuState == gpuStateFatal {
		return
	}
	w.convergeModalLayersAndHosts(w.hideGeneration, true)
}

// restoreAfterModalUnblock re-enables native hosts and resynchronizes IME /
// key-capture state immediately when w stops being modal-blocked.
func (w *windowRuntime) restoreAfterModalUnblock() {
	if w == nil || w.isClosingOrClosed() || w.isModalBlocked() {
		return
	}
	w.pendingModalDismiss = false
	w.syncHostsForModalState(false, false)
	if w.isClosingOrClosed() || w.isModalBlocked() {
		return
	}
	if w.hidden {
		if w.presented != nil && len(w.lastHosts) > 0 {
			w.markDirtyNoFrame()
		}
		return
	}
	if w.plat != nil && w.presented != nil {
		w.syncTextInput(w.presented)
		w.syncKeyCapture()
	}
	if w.presented != nil && len(w.lastHosts) > 0 {
		w.markDirty()
	}
}

// bounceModalBlock alerts the user and brings the topmost modal blocker to the
// foreground when a blocked window receives a primary press or close request.
func (w *windowRuntime) bounceModalBlock(blocker *windowRuntime, ownFilePanel bool) {
	if w == nil || w.closed {
		return
	}
	if mw, ok := w.plat.(platform.ModalWindow); ok {
		mw.ModalAttention()
	}
	if blocker != nil && !blocker.closed && !blocker.hidden && blocker.handle != nil {
		blocker.handle.Activate()
	}
}

// postOrderSubtree returns the open windows in w's subtree in post-order
// (deepest descendants first, w last).
func (w *windowRuntime) postOrderSubtree() []*windowRuntime {
	var out []*windowRuntime
	visited := make(map[*windowRuntime]bool)
	var walk func(cur *windowRuntime)
	walk = func(cur *windowRuntime) {
		if cur == nil || cur.closed || visited[cur] {
			return
		}
		visited[cur] = true
		for _, c := range slices.Clone(cur.children) {
			walk(c)
		}
		out = append(out, cur)
	}
	walk(w)
	return out
}

// postOrderWindows orders ws so every child precedes its parent.
func (a *App) postOrderWindows(ws []*windowRuntime) []*windowRuntime {
	if len(ws) <= 1 {
		return slices.Clone(ws)
	}
	inSet := make(map[*windowRuntime]bool, len(ws))
	for _, w := range ws {
		inSet[w] = true
	}
	visited := make(map[*windowRuntime]bool, len(ws))
	out := make([]*windowRuntime, 0, len(ws))
	var walk func(cur *windowRuntime)
	walk = func(cur *windowRuntime) {
		if cur == nil || visited[cur] || !inSet[cur] {
			return
		}
		visited[cur] = true
		for _, c := range slices.Clone(cur.children) {
			walk(c)
		}
		out = append(out, cur)
	}
	for _, w := range ws {
		if w.parent == nil || !inSet[w.parent] {
			walk(w)
		}
	}
	for _, w := range ws {
		walk(w)
	}
	return out
}

// requestCloseTree runs user-initiated close handling for w:
//   - blocked windows reject close and activate their topmost modal blocker;
//   - unblocked windows ask OnCloseRequest from leaves to root (Avalonia model),
//     aborting and activating the first refusing window;
//   - once all approve, children close in post-order before returning true for w.
func (w *windowRuntime) requestCloseTree() bool {
	if w.isClosingOrClosed() {
		return false
	}
	if p := w.trayPanel; p != nil {
		// A window-manager close hides the panel. Tray teardown and forced
		// native destruction still release the runtime through Closed.
		if p.rt == w {
			p.close()
		}
		return false
	}
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		w.bounceModalBlock(blocker, byFP)
		return false
	}
	order := w.postOrderSubtree()
	for _, cur := range order {
		if cur.closed {
			continue
		}
		if cur.onCloseRequest != nil {
			ok := cur.onCloseRequest(&Cx{w: cur, view: cur.root})
			cur.afterHandler(cur.root, causeWindow, "close")
			if !ok {
				if !cur.closed && !cur.hidden && (cur != w || len(order) > 1) && cur.handle != nil {
					cur.handle.Activate()
				}
				return false
			}
			if w.closed {
				return false
			}
		}
	}
	// Callbacks may have attached or removed children, or opened a modal
	// outside this tree. Approval applies only to the original subtree.
	if blocker, byFP := w.modalBlock(); blocker != nil || byFP {
		w.bounceModalBlock(blocker, byFP)
		return false
	}
	if !slices.Equal(order, w.postOrderSubtree()) {
		return false
	}
	// Commit the whole tree before any OnClosed callback can attach a child
	// to a still-live sibling. Keep Close available to the native close path.
	for _, cur := range order {
		cur.unblockingForClose = true
	}
	w.closeChildrenPostOrder()
	w.app.syncModalState()
	return !w.closed
}

// closeChildrenPostOrder closes all open descendants of w without asking
// OnCloseRequest, deepest children first.
func (w *windowRuntime) closeChildrenPostOrder() {
	for range 64 {
		if len(w.children) == 0 {
			return
		}
		kids := slices.Clone(w.children)
		progressed := false
		for _, c := range kids {
			if c == nil || c.closed {
				continue
			}
			progressed = true
			c.closeTree()
		}
		if !progressed {
			return
		}
	}
}

// closeTree programmatically closes w's descendants in post-order and then w.
func (w *windowRuntime) closeTree() {
	if w == nil || w.closed || w.closing {
		return
	}
	w.closing = true
	w.closeChildrenPostOrder()
	// Re-sync modal state before destroying w's native window so blocked
	// ancestors receive SetModalBlocked(false) before w disappears.
	w.app.syncModalState()
	if w.closed {
		return
	}
	if w.plat != nil {
		w.plat.Close()
		return
	}
	w.closeRuntime()
}

type pendingHideWindow struct {
	rt      *windowRuntime
	hideGen uint64
}

func (w *windowRuntime) stillPendingHide(hideGen uint64) bool {
	return w != nil && !w.isClosingOrClosed() && w.hidden && w.hideGeneration == hideGen
}

func (w *windowRuntime) stillEnteringHide(cascaded bool, beforeGen uint64) bool {
	return !w.isClosingOrClosed() && !w.hidden && w.hideGeneration == beforeGen && (!cascaded || w.hiddenByParent)
}

func (w *windowRuntime) settleCompositionBeforeHide(cascaded bool) bool {
	if !w.composing {
		return true
	}
	beforeGen := w.hideGeneration
	if cc, ok := w.plat.(interface{ CommitComposition() }); ok {
		w.runCommitComposition(cc)
		if !w.stillEnteringHide(cascaded, beforeGen) {
			return false
		}
	}
	w.leavePreedit("")
	return w.stillEnteringHide(cascaded, beforeGen)
}

func (w *windowRuntime) prepareHideSelf() (uint64, bool) {
	if w == nil || w.isClosingOrClosed() || w.hidden {
		return 0, false
	}
	if !w.settleCompositionBeforeHide(w.hiddenByParent) {
		return 0, false
	}
	w.hidden = true
	w.pendingModalDismiss = false
	w.invalidatePendingInputsForHide()
	hideGen := w.hideGeneration
	plan := w.retireAllInternal(retireHide)
	if w.producingFrame || w.commitPhaseKind() == phaseInternal {
		// Defer hide leaves to the enclosing frame exit or commit boundary 3
		// so inter-pass callbacks never re-enter user handlers synchronously.
		w.applyTeardownPaintOnly(&plan)
		w.enqueueTeardownLeaves(&plan, leaveSourceHide, hideGen)
	} else {
		w.applyTeardownPaintAndDirty(&plan)
		if !w.stillPendingHide(hideGen) {
			return 0, false
		}
		for _, lv := range plan.frozenHoverLeaves {
			if lv.onLeave == nil {
				continue
			}
			lv.onLeave(w.targetContextDir(lv.owner, lv.dir, lv.th))
			if !w.isClosingOrClosed() {
				w.afterHandler(lv.owner, causeEvent, lv.id)
			}
			if !w.stillPendingHide(hideGen) {
				return 0, false
			}
		}
	}
	w.pauseSurfaceRetry()
	if len(w.hostOrder) > 0 {
		w.cancelAllWebPopupsWhile(func() bool { return w.stillPendingHide(hideGen) })
		if !w.stillPendingHide(hideGen) {
			return 0, false
		}
	}
	if w.hasWebCards() {
		w.markDirty() // built-in WebView dialogs close (ADR-014 section 3.2)
	}
	if !w.stillPendingHide(hideGen) {
		return 0, false
	}
	return hideGen, true
}

func (w *windowRuntime) prepareHideSubtree(pending []pendingHideWindow) []pendingHideWindow {
	hideGen, ok := w.prepareHideSelf()
	if !ok {
		return pending
	}
	pending = append(pending, pendingHideWindow{rt: w, hideGen: hideGen})
	if len(w.children) == 0 {
		return pending
	}
	for _, c := range slices.Clone(w.children) {
		if !w.stillPendingHide(hideGen) {
			return pending
		}
		if c == nil || c.isClosingOrClosed() || c.hidden {
			continue
		}
		c.hiddenByParent = true
		pending = c.prepareHideSubtree(pending)
	}
	return pending
}

func (w *windowRuntime) finishHidePlatform(hideGen uint64) {
	if !w.stillPendingHide(hideGen) {
		return
	}
	if w.plat != nil {
		w.plat.Hide()
		return
	}
	w.headlessReqs = nil
	if w.winState.value == WindowStateFullScreen {
		w.applyWindowState(WindowStateNormal)
		if !w.stillPendingHide(hideGen) {
			return
		}
	}
	w.platHidden = true
	w.pauseFrameCallbacks()
	w.stopScrollbarTimer()
	w.stopDelayWakeTimer()
	w.stopOccludedAnimTimer()
	w.animThrottledPending = false
	w.app.reconcileAnimatedWakes()
	w.setActive(false)
}

func (w *windowRuntime) showSelfWithoutFocus() {
	if w == nil || w.closed || !w.hidden {
		return
	}
	w.hidden = false
	w.interact.clearHostRetained()
	w.interact.primary.downButtons = 0
	if w.modalBlocked && w.isModalBlocked() && !w.isClosingOrClosed() && !w.frozenTrayPanel() && w.app.gpuState != gpuStateFatal {
		hideGen := w.hideGeneration
		w.revokeActiveInputForModal()
		plan := w.retireModalStage1()
		if !w.enterVisibleModalBlock(&plan, hideGen) || w.closed || w.hidden {
			return
		}
	}
	if w.hasWebCards() {
		w.markDirty() // show alerts of WebViews answered while hidden
	}
	if w.plat != nil {
		w.plat.Activate()
		w.resumeSurfaceRetry()
		if !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && !w.isModalBlocked() && w.presented != nil {
			w.syncTextInput(w.presented)
			w.syncKeyCapture()
		}
		return
	}
	w.platHidden = false
	w.headlessReqs = nil
	w.resumeScrollbars()
	w.resumeDelayWake()
	w.app.reconcileAnimatedWakes()
	w.resumeFrameCallbacks()
	w.resumeSurfaceRetry()
	if w.closed {
		return
	}
	if w.pendingInitialState != WindowStateNormal {
		next := w.pendingInitialState
		w.pendingInitialState = WindowStateNormal
		w.applyWindowState(next)
	} else if w.winState.value == WindowStateMinimized {
		w.applyWindowState(normalizeRestorableState(w.restoreState))
	}
}

func (w *windowRuntime) restoreChildrenHiddenByParent() bool {
	if w == nil || w.closed || w.hidden {
		return false
	}
	restored := false
	for _, c := range slices.Clone(w.children) {
		if w.closed || w.hidden {
			return restored
		}
		if c == nil || c.closed {
			continue
		}
		if !c.hiddenByParent {
			// A visible child may hold deeper modal grandchildren that were
			// deferred while a shared ancestor was hidden.
			if !c.hidden && c.restoreChildrenHiddenByParent() {
				restored = true
			}
			continue
		}
		if c.modality == WindowModalityWindow && c.hasHiddenModalAncestor() {
			continue
		}
		c.hiddenByParent = false
		c.showSelfWithoutFocus()
		if c.closed || c.hidden {
			if w.closed || w.hidden {
				return restored
			}
			continue
		}
		c.restoreChildrenHiddenByParent()
		if w.closed || w.hidden {
			return restored
		}
		if !c.closed && !c.hidden {
			restored = true
		}
	}
	return restored
}

// hasPrimaryWindow reports whether at least one non-Utility window remains open.
func (a *App) hasPrimaryWindow() bool {
	for _, w := range a.windows {
		if !w.closed && w.kind != WindowKindUtility {
			return true
		}
	}
	return false
}

// closeRemainingUtilityWindows closes any surviving Utility windows in
// post-order when the last Regular/Dialog window closes under quitOnLast.
func (a *App) closeRemainingUtilityWindows() {
	if a.closingUtilities {
		return
	}
	a.closingUtilities = true
	defer func() { a.closingUtilities = false }()
	for range 64 {
		var utils []*windowRuntime
		for _, w := range a.windows {
			if !w.closed && w.kind == WindowKindUtility {
				utils = append(utils, w)
			}
		}
		if len(utils) == 0 {
			return
		}
		ordered := a.postOrderWindows(utils)
		for _, w := range ordered {
			if !w.closed {
				w.closeTree()
			}
		}
	}
}

// isAppDispatchBlocked reports whether global menu / tray dispatch must not
// fall back to App-level handlers because an application-modal window is active
// or open windows exist and all of them are modal-blocked.
func (a *App) isAppDispatchBlocked() bool {
	if a == nil {
		return false
	}
	if a.activeAppModal() != nil {
		return true
	}
	if len(a.windows) == 0 {
		return false
	}
	return a.dispatchWindow() == nil
}

func (w *windowRuntime) registerFilePanelCancel(cancel func()) int {
	w.filePanelSeq++
	id := w.filePanelSeq
	if w.filePanelCancels == nil {
		w.filePanelCancels = make(map[int]func())
	}
	w.filePanelCancels[id] = cancel
	return id
}

func (w *windowRuntime) unregisterFilePanelCancel(id int) {
	if w != nil && w.filePanelCancels != nil {
		delete(w.filePanelCancels, id)
	}
}

func (w *windowRuntime) cancelOwnedFilePanels() {
	if w == nil || len(w.filePanelCancels) == 0 {
		return
	}
	cancels := make([]func(), 0, len(w.filePanelCancels))
	for _, fn := range w.filePanelCancels {
		cancels = append(cancels, fn)
	}
	clear(w.filePanelCancels)
	w.filePanelCancels = nil
	for _, fn := range cancels {
		fn()
	}
}
