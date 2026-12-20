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

const (
	maxModalBurstSteps    = 16
	maxModalGateReentries = 32
)

type modalGateFlags uint8

const (
	modalGatePlatBlocked modalGateFlags = 1 << iota // last SetModalBlocked value delivered to platform
	modalGateClearKeyCap                            // deferred SetKeyCapture(false) pending for platform
	modalGateResetCursor                            // deferred SetCursor(CursorDefault) pending for platform
	modalGateStaleHost                              // deferred invalidateStaleHostFrames() pending for platform
)

type modalEffectKind uint8

const (
	modalEffectRetire modalEffectKind = iota + 1
	modalEffectSuppress
	modalEffectUnblock
	modalEffectTrayClose
)

type modalEffect struct {
	kind               modalEffectKind
	holdsTransition    bool
	planDirtyCommitted bool
	epoch              uint64
	hideGen            uint64
	closeGen           uint64
	plan               *teardownPlan
	tray               *trayPanel
	settlement         *trayCloseSettlement
}

type windowModalState struct {
	epoch uint64
	queue []modalEffect
}

type appModalSyncState struct {
	burstDepth              int
	burstSteps              int
	phaseBActive            bool
	burstCapped             bool
	burstWarned             bool
	drainPosted             bool
	postingFallback         bool
	gateDepth               uint8
	gateReentries           uint8
	pendingHeadlessActivate *windowRuntime
}

func (a *App) clearModalBurstLatch() {
	if a == nil {
		return
	}
	a.modalSync.burstCapped = false
	a.modalSync.burstWarned = false
}

type modalBurstScope struct {
	app       *App
	outermost bool
	active    bool
}

func (s *modalBurstScope) enter(a *App) {
	if a == nil || s.active {
		return
	}
	s.app = a
	s.outermost = a.modalSync.burstDepth == 0
	if s.outermost {
		a.modalSync.burstSteps = 0
		a.modalSync.gateReentries = 0
	}
	a.modalSync.burstDepth++
	s.active = true
}

func (s *modalBurstScope) exit(completed bool) {
	if !s.active || s.app == nil {
		return
	}
	a := s.app
	s.active = false
	a.modalSync.burstDepth--
	if s.outermost {
		defer func() {
			a.modalSync.burstSteps = 0
			a.modalSync.gateReentries = 0
			if !a.modalSync.drainPosted {
				a.clearModalBurstLatch()
			}
		}()
	}
	if !completed {
		a.recomputeModalCounts()
		if !a.modalSync.phaseBActive {
			a.prepareModalQueuesOnPanic()
		}
	}
}

func (plan *teardownPlan) hasModalRetirementWork() bool {
	if plan == nil {
		return false
	}
	return plan.pressPaintID != "" ||
		plan.needDirty ||
		(!plan.hoverInvalidated && len(plan.hoverLeft) > 0) ||
		plan.hasDragEnd ||
		plan.dragLeave != nil ||
		plan.hostRelease.id != "" ||
		plan.hostLeaveID != "" ||
		plan.hostCompositionID != "" ||
		plan.clearTextInput ||
		len(plan.frozenHoverLeaves) > 0
}

func (w *windowRuntime) hasLiveApp() bool {
	return w != nil && !w.closed && w.app != nil
}

func (w *windowRuntime) modalAlive(hideGen uint64) bool {
	return w != nil && !w.isClosingOrClosed() && !w.hidden && !w.frozenTrayPanel() && w.hideGeneration == hideGen
}

func (a *App) modalBurstCapped() bool {
	return a != nil && (a.modalSync.burstCapped || a.modalSync.burstWarned)
}

func (w *windowRuntime) needsModalGateSync() bool {
	if w == nil || w.closed {
		return false
	}
	return ((w.modalGates&modalGatePlatBlocked) != 0) != w.modalBlocked ||
		(w.modalGates&(modalGateClearKeyCap|modalGateResetCursor|modalGateStaleHost)) != 0
}

func (a *App) hasPendingModalGates() bool {
	if a == nil {
		return false
	}
	found := false
	a.eachRuntime(func(w *windowRuntime) {
		if !found && w.needsModalGateSync() {
			found = true
		}
	})
	return found
}

func (a *App) tryConsumeModalBurstStep() bool {
	if a == nil {
		return false
	}
	if a.modalBurstCapped() || a.modalSync.burstSteps >= maxModalBurstSteps {
		a.modalSync.burstCapped = true
		return false
	}
	a.modalSync.burstSteps++
	return true
}

func (w *windowRuntime) modalActiveBlocked(hideGen, expectedEpoch uint64) bool {
	return w.modalAlive(hideGen) && w.isModalBlocked() &&
		(expectedEpoch == 0 || w.modalSync.epoch == expectedEpoch) &&
		w.app != nil && w.app.gpuState != gpuStateFatal && !w.app.modalBurstCapped()
}

func (w *windowRuntime) canSettleTrayCloseNow() bool {
	return w != nil && !w.closed && !w.hasPendingModalSync() && !w.needsModalGateSync() &&
		(w.app == nil || (!w.app.syncingModal && !w.app.modalBurstCapped()))
}

func (w *windowRuntime) canRunPendingModalDismiss() bool {
	return w != nil && !w.closed && w.pendingModalDismiss && !w.hasPendingModalSync() && !w.needsModalGateSync() &&
		w.canRunSafeExitStep() && !w.frozenTrayPanel() &&
		(w.app == nil || (!w.app.syncingModal && !w.app.modalBurstCapped()))
}

func (w *windowRuntime) canAcceptHeadlessActivation() bool {
	return w != nil && !w.isClosingOrClosed() && !w.hidden && !w.isModalBlocked()
}

func (w *windowRuntime) hasPendingHeadlessActivation() bool {
	if !w.hasLiveApp() || w.app.plat != nil || w.app.gpuState == gpuStateFatal {
		return false
	}
	a := w.app
	if t := a.modalSync.pendingHeadlessActivate; t.canAcceptHeadlessActivation() {
		if t == w || w.winActive.value {
			return true
		}
	}
	return (a.modalWindows > 0 || a.ownedModalFilePanels > 0) && !w.hidden && w.winActive.value && w.isModalBlocked()
}

func (a *App) hasPendingHeadlessActivationOnApp() bool {
	if a == nil || a.plat != nil || a.gpuState == gpuStateFatal {
		return false
	}
	if a.modalSync.pendingHeadlessActivate.canAcceptHeadlessActivation() {
		return true
	}
	if a.modalWindows == 0 && a.ownedModalFilePanels == 0 {
		return false
	}
	found := false
	a.eachRuntime(func(w *windowRuntime) {
		if !found && w != nil && !w.closed && !w.hidden && w.winActive.value && w.isModalBlocked() {
			found = true
		}
	})
	return found
}

func (w *windowRuntime) canDrainModalQueueAtSafeExit() bool {
	return (w.hasDrainableModalQueue() || w.hasPendingHeadlessActivation() || (w.hasLiveApp() && w.needsModalGateSync())) &&
		w.canRunSafeExitStep() &&
		!w.app.syncingModal && !w.app.modalSync.phaseBActive && !w.app.modalBurstCapped()
}

func (w *windowRuntime) canDeliverModalOutbound() bool {
	return w != nil && !w.isClosingOrClosed() && w.app != nil && w.app.gpuState != gpuStateFatal
}

func (w *windowRuntime) hasPendingModalSync() bool {
	return w != nil && len(w.modalSync.queue) > 0
}

func (w *windowRuntime) hasDrainableModalQueue() bool {
	return w.hasLiveApp() && len(w.modalSync.queue) > 0
}

func (w *windowRuntime) readyForModalPhaseB() bool {
	return w != nil && !w.closed && !w.inFrameBuildOrCommit() && len(w.modalSync.queue) > 0
}

func (w *windowRuntime) canActivateAsModalBlocker() bool {
	return w != nil && !w.closed && !w.hidden && !w.isModalBlocked() && !w.inFrameBuildOrCommit()
}

func (w *windowRuntime) enqueueModalEffect(ev modalEffect) {
	if w == nil || w.closed {
		return
	}
	if ev.kind == modalEffectSuppress || ev.kind == modalEffectUnblock {
		// Preserve FIFO causal order for Retire/TrayClose while pruning superseded
		// Suppress/Unblock entries so repeated cap bursts stay O(1) per window.
		keep := 0
		for i := range w.modalSync.queue {
			cur := w.modalSync.queue[i]
			if cur.kind == modalEffectSuppress || cur.kind == modalEffectUnblock {
				continue
			}
			w.modalSync.queue[keep] = cur
			keep++
		}
		if keep < len(w.modalSync.queue) {
			clear(w.modalSync.queue[keep:])
			w.modalSync.queue = w.modalSync.queue[:keep]
		}
	}
	w.modalSync.queue = append(w.modalSync.queue, ev)
	if w.inFrameBuildOrCommit() {
		if n := len(w.postCommit); n == 0 || w.postCommit[n-1].kind != postCommitModalStep {
			w.postCommit = append(w.postCommit, postCommitEvent{kind: postCommitModalStep})
		}
	}
}

func (w *windowRuntime) popModalEffect() (modalEffect, bool) {
	if w == nil || len(w.modalSync.queue) == 0 {
		return modalEffect{}, false
	}
	ev := w.modalSync.queue[0]
	n := len(w.modalSync.queue) - 1
	if n == 0 {
		w.modalSync.queue[0] = modalEffect{}
		w.modalSync.queue = nil
		return ev, true
	}
	copy(w.modalSync.queue, w.modalSync.queue[1:])
	w.modalSync.queue[n] = modalEffect{}
	w.modalSync.queue = w.modalSync.queue[:n]
	return ev, true
}

func (w *windowRuntime) trayCloseReferencedByModalQueue(settlement *trayCloseSettlement) bool {
	if w == nil || settlement == nil {
		return false
	}
	for i := range w.modalSync.queue {
		ev := &w.modalSync.queue[i]
		if ev.kind == modalEffectTrayClose && ev.settlement == settlement {
			return true
		}
	}
	return false
}

func (w *windowRuntime) clearModalQueue() {
	if w == nil || len(w.modalSync.queue) == 0 {
		return
	}
	var heldTrays []*trayPanel
	for i := range w.modalSync.queue {
		ev := &w.modalSync.queue[i]
		if ev.kind == modalEffectTrayClose && ev.tray != nil {
			if ev.settlement != nil && ev.tray.pendingClose == ev.settlement {
				ev.tray.pendingClose = nil
			}
			if ev.holdsTransition {
				heldTrays = append(heldTrays, ev.tray)
			}
		}
	}
	clear(w.modalSync.queue)
	w.modalSync.queue = nil
	for _, p := range heldTrays {
		p.endTransition(false)
	}
}

func (w *windowRuntime) retainModalQueueOnPanic() bool {
	if w == nil {
		return false
	}
	if w.closed {
		w.modalGates = 0
		w.clearModalQueue()
		return false
	}
	hasWork := w.pendingModalDismiss || w.needsModalGateSync()
	if len(w.modalSync.queue) > 0 {
		hasWork = true
		for i := range w.modalSync.queue {
			ev := &w.modalSync.queue[i]
			if ev.kind == modalEffectRetire && !ev.planDirtyCommitted && ev.plan != nil && !w.isClosingOrClosed() {
				w.commitModalDirtyOnly(ev.plan)
				ev.planDirtyCommitted = true
			}
		}
	}
	return hasWork
}

func (a *App) activateHeadlessRuntime(target *windowRuntime) {
	if a == nil || target == nil || target.isClosingOrClosed() || target.hidden {
		return
	}
	old := a.activeRuntime()
	if a.modalBurstCapped() || target.inFrameBuildOrCommit() || (old != nil && old != target && old.inFrameBuildOrCommit()) {
		a.modalSync.pendingHeadlessActivate = target
		return
	}
	a.modalSync.pendingHeadlessActivate = nil
	a.activateRuntime(target)
}

func (a *App) liveModalRuntimes() []*windowRuntime {
	var runtimes []*windowRuntime
	a.eachRuntime(func(w *windowRuntime) {
		if !w.closed {
			runtimes = append(runtimes, w)
		}
	})
	return runtimes
}

// postDeferredModalFallback schedules a single deduplicated asynchronous drain
// via Platform.Post (which contracts FIFO execution on a subsequent event-loop
// turn). The postingFallback guard only protects against misbehaving synchronous
// test stubs so they cannot recurse or leave the burst latch permanently locked.
func (a *App) postDeferredModalFallback() {
	if a == nil || a.modalSync.drainPosted || a.modalSync.postingFallback || a.closingOrFatal() {
		return
	}
	a.modalSync.postingFallback = true
	defer func() {
		a.modalSync.postingFallback = false
	}()
	a.modalSync.drainPosted = true
	posted := false
	defer func() {
		if !posted {
			a.modalSync.drainPosted = false
		}
	}()
	if a.tryPost(a.drainDeferredModalWork) {
		posted = true
	}
}

func (a *App) prepareModalQueuesOnPanic() {
	if a == nil {
		return
	}
	needFallback := a.hasPendingHeadlessActivationOnApp()
	a.eachRuntime(func(w *windowRuntime) {
		if w.retainModalQueueOnPanic() {
			needFallback = true
		}
	})
	if needFallback {
		a.postDeferredModalFallback()
	}
}

// syncModalState separates pure-memory atomic modal transitions (Phase A),
// platform hardware gate delivery (Phase B-0), and higher-level re-entrant
// callbacks/outbound effects (Phase B). Phase A runs under a.syncingModal with
// zero platform outbound calls and zero user callbacks; Phase B-0 flushes
// hardware gates before any Phase B effect runs in strict tray -> window ->
// headless activation order.
func (a *App) syncModalState() {
	if a == nil || a.syncingModal {
		return
	}

	var scope modalBurstScope
	scope.enter(a)
	capped := !a.tryConsumeModalBurstStep()
	ownsPhaseB := !a.modalSync.phaseBActive
	if ownsPhaseB {
		a.modalSync.phaseBActive = true
	}

	completed := false
	defer func() {
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
		}
		scope.exit(completed)
	}()

	a.runModalPhaseA()
	a.syncModalPlatformGates()

	if capped || a.modalBurstCapped() {
		a.modalSync.burstCapped = true
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
			ownsPhaseB = false
			a.handleModalBurstCap()
		}
		completed = true
		return
	}
	if !ownsPhaseB {
		completed = true
		return
	}

	a.runModalPhaseB()
	a.syncModalPlatformGates()
	cappedAfterB := a.modalBurstCapped()
	a.modalSync.phaseBActive = false
	ownsPhaseB = false
	if cappedAfterB {
		a.handleModalBurstCap()
		completed = true
		return
	}
	a.settleModalPostPhaseB()
	completed = true
}

func (a *App) runModalPhaseA() {
	a.syncingModal = true
	defer func() {
		a.syncingModal = false
	}()
	a.recomputeModalCounts()
	if a.activeAppModal() != nil {
		a.freezeOpenTraysPhaseA()
	}
	a.applyModalTransitionsPhaseA()
}

func (a *App) freezeSingleTrayPhaseA(p *trayPanel) {
	if p == nil || p.destroyed || !p.open || p.rt == nil || p.rt.closed {
		return
	}
	p.beginTransition()
	handedOff := false
	var settlement *trayCloseSettlement
	defer func() {
		if handedOff {
			return
		}
		if settlement != nil && p.pendingClose == settlement {
			p.pendingClose = nil
		}
		p.endTransition(false)
	}()
	gen, s, ok := p.freezeForClosePhaseA()
	settlement = s
	if !ok || p.rt == nil || p.rt.closed {
		return
	}
	p.rt.modalSync.epoch++
	p.rt.enqueueModalEffect(modalEffect{
		kind:            modalEffectTrayClose,
		holdsTransition: true,
		epoch:           p.rt.modalSync.epoch,
		closeGen:        gen,
		tray:            p,
		settlement:      settlement,
	})
	handedOff = true
}

func (a *App) freezeOpenTraysPhaseA() {
	for _, t := range a.trays {
		if t == nil || t.closed || t.panel == nil || t.panel.destroyed {
			continue
		}
		p := t.panel
		if !p.open && p.showPhase == trayShowPendingOpen {
			p.showPhase = trayShowIdle
			if p.pendingClose != nil && p.rt != nil && !p.rt.closed {
				p.rt.deferredInputFrame = true
			}
			continue
		}
		if !p.open {
			continue
		}
		a.freezeSingleTrayPhaseA(p)
	}
}

func (a *App) applyModalTransitionsPhaseA() {
	a.eachRuntime(func(w *windowRuntime) {
		if w.closed {
			return
		}
		nowBlocked := w.isModalBlocked()
		if nowBlocked == w.modalBlocked {
			return
		}
		if nowBlocked {
			w.retireForModalPhaseA()
		}
		w.commitModalTransitionPhaseA(nowBlocked)
	})
}

func (w *windowRuntime) retireForModalPhaseA() {
	if w == nil || w.closed {
		return
	}
	w.revokeActiveInputForModal()
	if w.hidden || !w.canDeliverModalOutbound() {
		return
	}
	plan := w.retireModalStage1()
	if !plan.hasModalRetirementWork() {
		return
	}
	copied := plan
	w.enqueueModalEffect(modalEffect{
		kind:    modalEffectRetire,
		hideGen: w.hideGeneration,
		plan:    &copied,
	})
}

func (w *windowRuntime) markHostFramesStalePhaseA() {
	if w == nil || !w.hasPendingHostFrames() {
		return
	}
	w.hostSyncEpoch++
	w.modalGates |= modalGateStaleHost
}

func (w *windowRuntime) commitModalTransitionPhaseA(nowBlocked bool) {
	w.modalBlocked = nowBlocked
	if !w.canDeliverModalOutbound() {
		return
	}
	w.modalSync.epoch++
	epoch := w.modalSync.epoch
	w.markHostFramesStalePhaseA()
	if !nowBlocked {
		if w.modalGates&modalGateClearKeyCap != 0 {
			w.keyCapture = true
		}
		w.modalGates &^= modalGateClearKeyCap | modalGateResetCursor
		w.enqueueModalEffect(modalEffect{
			kind:  modalEffectUnblock,
			epoch: epoch,
		})
		return
	}
	if w.keyCapture {
		w.keyCapture = false
		w.modalGates |= modalGateClearKeyCap
	}
	if !w.hidden {
		w.modalGates |= modalGateResetCursor
	}
	w.enqueueModalEffect(modalEffect{
		kind:    modalEffectSuppress,
		epoch:   epoch,
		hideGen: w.hideGeneration,
	})
}

func (a *App) modalGateCapped() bool {
	return a != nil && a.modalSync.gateReentries > maxModalGateReentries
}

func (w *windowRuntime) modalGateFlushStopped() bool {
	return w == nil || w.closed || w.app.modalGateCapped()
}

// syncModalPlatformGates flushes pending platform hardware gates (SetModalBlocked,
// stale host frame invalidation, SetKeyCapture(false), and CursorDefault) outside
// a.syncingModal before any Phase B user callbacks or higher-level outbound calls.
func (a *App) syncModalPlatformGates() bool {
	if a == nil || !a.hasPendingModalGates() {
		return false
	}
	if a.modalGateCapped() {
		return false
	}
	if a.modalSync.gateDepth > 0 {
		if a.modalSync.gateReentries >= maxModalGateReentries {
			a.modalSync.gateReentries = maxModalGateReentries + 1
			a.modalSync.burstCapped = true
			return false
		}
		a.modalSync.gateReentries++
	}
	a.modalSync.gateDepth++
	defer func() {
		a.modalSync.gateDepth--
	}()

	ranAny := false
	for {
		if a.modalGateCapped() {
			return ranAny
		}
		progressed := false
		for _, w := range a.liveModalRuntimes() {
			if a.modalGateCapped() {
				return ranAny || progressed
			}
			if !w.needsModalGateSync() {
				continue
			}
			if w.flushWindowModalGates() {
				progressed = true
			}
		}
		if progressed {
			ranAny = true
			continue
		}
		return ranAny
	}
}

func (w *windowRuntime) flushWindowModalGates() bool {
	if w.modalGateFlushStopped() {
		return false
	}
	progressed := false
	platBlocked := (w.modalGates & modalGatePlatBlocked) != 0
	if platBlocked != w.modalBlocked {
		want := w.modalBlocked
		if want {
			w.modalGates |= modalGatePlatBlocked
		} else {
			w.modalGates &^= modalGatePlatBlocked
		}
		progressed = true
		if mw, ok := w.plat.(platform.ModalWindow); ok {
			mw.SetModalBlocked(want)
		}
		if w.modalGateFlushStopped() {
			return true
		}
	}
	if w.modalGates&modalGateStaleHost != 0 {
		w.modalGates &^= modalGateStaleHost
		progressed = true
		w.invalidateStaleHostFrames()
		if w.modalGateFlushStopped() {
			return true
		}
	}
	if w.modalGates&modalGateClearKeyCap != 0 {
		w.modalGates &^= modalGateClearKeyCap
		progressed = true
		if !w.keyCapture && !w.isModalBlocked() && w.keyRecorder() != nil {
			w.keyCapture = true
		} else if !w.keyCapture && w.plat != nil {
			w.plat.SetKeyCapture(false)
		}
		if w.modalGateFlushStopped() {
			return true
		}
	}
	if w.modalGates&modalGateResetCursor != 0 {
		w.modalGates &^= modalGateResetCursor
		progressed = true
		if w.plat != nil && w.canDeliverModalOutbound() && !w.hidden && w.isModalBlocked() {
			w.plat.SetCursor(platform.CursorDefault)
		}
	}
	return progressed
}

func (a *App) runModalPhaseB() bool {
	ranAny := false
	for {
		if a.modalBurstCapped() || !a.stepModalPhaseB() {
			return ranAny
		}
		ranAny = true
	}
}

func (a *App) stepModalPhaseB() bool {
	if w := a.nextReadyTrayModalWindow(); w != nil {
		if ev, ok := w.popModalEffect(); ok {
			w.executeModalEffect(ev)
			return true
		}
	}
	if w := a.nextReadyRegularModalWindow(); w != nil {
		if ev, ok := w.popModalEffect(); ok {
			w.executeModalEffect(ev)
			return true
		}
	}
	return a.stepHeadlessModalActivation()
}

func (a *App) nextReadyTrayModalWindow() *windowRuntime {
	for _, t := range a.trays {
		if t == nil || t.panel == nil {
			continue
		}
		if w := t.panel.rt; w.readyForModalPhaseB() {
			return w
		}
	}
	return nil
}

func (a *App) nextReadyRegularModalWindow() *windowRuntime {
	for _, w := range a.windows {
		if w.readyForModalPhaseB() {
			return w
		}
	}
	return nil
}

func (a *App) stepPendingHeadlessActivation() (handled, stop bool) {
	t := a.modalSync.pendingHeadlessActivate
	if t == nil {
		return false, false
	}
	if !t.canAcceptHeadlessActivation() {
		a.modalSync.pendingHeadlessActivate = nil
		return false, false
	}
	old := a.activeRuntime()
	if t.inFrameBuildOrCommit() || (old != nil && old != t && old.inFrameBuildOrCommit()) {
		return false, true
	}
	if !a.tryConsumeModalBurstStep() {
		return false, true
	}
	a.modalSync.pendingHeadlessActivate = nil
	a.activateRuntime(t)
	return true, false
}

func (a *App) stepHeadlessModalActivation() bool {
	if a.plat != nil || a.gpuState == gpuStateFatal {
		return false
	}
	if handled, stop := a.stepPendingHeadlessActivation(); handled || stop {
		return handled
	}
	if a.modalWindows == 0 && a.ownedModalFilePanels == 0 {
		return false
	}
	for _, w := range a.liveModalRuntimes() {
		if w.closed || w.hidden || !w.winActive.value {
			continue
		}
		blocker, ownFP := w.modalBlock()
		if (blocker == nil && !ownFP) || w.inFrameBuildOrCommit() {
			continue
		}
		if blocker.canActivateAsModalBlocker() {
			if !a.tryConsumeModalBurstStep() {
				return false
			}
			a.activateRuntime(blocker)
			return true
		}
		if blocker != nil && !blocker.closed && !blocker.hidden && !blocker.isModalBlocked() && blocker.inFrameBuildOrCommit() {
			a.modalSync.pendingHeadlessActivate = blocker
			return false
		}
		if !a.tryConsumeModalBurstStep() {
			return false
		}
		w.setActive(false)
		return true
	}
	return false
}

func (w *windowRuntime) executeModalEffect(ev modalEffect) {
	if ev.kind == modalEffectTrayClose && ev.holdsTransition && ev.tray != nil {
		completed := false
		defer func() {
			ev.tray.endTransition(completed)
		}()
		if !w.hasLiveApp() {
			return
		}
		ev.tray.finishClosePhaseB(ev.closeGen, ev.settlement)
		completed = true
		return
	}
	if !w.hasLiveApp() {
		return
	}
	switch ev.kind {
	case modalEffectRetire:
		if w.app.gpuState == gpuStateFatal {
			return
		}
		w.finishModalRetirement(ev.plan, ev.hideGen, ev.planDirtyCommitted)
	case modalEffectSuppress:
		w.executeModalSuppress(ev)
	case modalEffectUnblock:
		if w.canDeliverModalOutbound() && w.modalSync.epoch == ev.epoch && !w.isModalBlocked() {
			w.restoreAfterModalUnblock(ev.epoch)
		}
	case modalEffectTrayClose:
		if ev.tray != nil {
			ev.tray.finishClosePhaseB(ev.closeGen, ev.settlement)
		}
	}
}

func (w *windowRuntime) executeModalSuppress(ev modalEffect) {
	if w.modalGates&modalGateStaleHost != 0 {
		w.modalGates &^= modalGateStaleHost
		w.invalidateStaleHostFrames()
	}
	if !w.canDeliverModalOutbound() || w.modalSync.epoch != ev.epoch || !w.isModalBlocked() {
		return
	}
	if w.hidden {
		w.syncHiddenBlockedHosts()
		return
	}
	if !w.suppressWindowForModal(w.hideGeneration, ev.epoch) &&
		w.canDeliverModalOutbound() && w.modalSync.epoch == ev.epoch && w.isModalBlocked() && w.hidden {
		w.syncHiddenBlockedHosts()
	}
}

func (w *windowRuntime) syncHiddenBlockedHosts() {
	w.syncHostsForModalState(true, false)
	if !w.isClosingOrClosed() && w.presented != nil && len(w.lastHosts) > 0 {
		w.markDirtyNoFrame()
	}
}

func (w *windowRuntime) dispatchPostCommitModalStep() {
	if !w.hasDrainableModalQueue() || w.app.syncingModal {
		return
	}
	a := w.app
	ownsPhaseB := !a.modalSync.phaseBActive
	if ownsPhaseB {
		a.modalSync.phaseBActive = true
	}
	completed := false
	defer func() {
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
		}
		if !completed {
			a.recomputeModalCounts()
			if !a.modalSync.phaseBActive {
				a.prepareModalQueuesOnPanic()
			}
		}
	}()
	a.syncModalPlatformGates()
	if a.modalBurstCapped() {
		a.modalSync.burstCapped = true
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
			ownsPhaseB = false
			a.handleModalBurstCap()
		}
		completed = true
		return
	}
	for !w.closed && len(w.modalSync.queue) > 0 && !a.modalBurstCapped() {
		if tw := a.nextReadyTrayModalWindow(); tw != nil {
			if ev, ok := tw.popModalEffect(); ok {
				tw.executeModalEffect(ev)
				continue
			}
		}
		ev, ok := w.popModalEffect()
		if !ok {
			break
		}
		w.executeModalEffect(ev)
	}
	a.syncModalPlatformGates()
	if a.modalBurstCapped() {
		a.modalSync.burstCapped = true
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
			ownsPhaseB = false
			a.handleModalBurstCap()
		}
		completed = true
		return
	}
	if ownsPhaseB {
		a.runModalPhaseB()
		a.syncModalPlatformGates()
		cappedAfterB := a.modalBurstCapped()
		a.modalSync.phaseBActive = false
		ownsPhaseB = false
		if cappedAfterB {
			a.handleModalBurstCap()
		} else {
			a.settleModalPostPhaseB()
		}
	}
	completed = true
}

func (w *windowRuntime) drainModalQueueAtSafeExit() bool {
	if !w.hasLiveApp() || (!w.hasDrainableModalQueue() && !w.hasPendingHeadlessActivation() && !w.needsModalGateSync()) {
		return false
	}
	a := w.app
	if a.syncingModal || a.modalSync.phaseBActive {
		return false
	}
	var scope modalBurstScope
	scope.enter(a)
	capped := a.modalBurstCapped()
	ownsPhaseB := true
	a.modalSync.phaseBActive = true
	completed := false
	defer func() {
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
		}
		scope.exit(completed)
	}()
	ranGates := a.syncModalPlatformGates()
	if capped || a.modalBurstCapped() {
		a.modalSync.phaseBActive = false
		ownsPhaseB = false
		a.handleModalBurstCap()
		completed = true
		return ranGates
	}
	ran := a.runModalPhaseB() || ranGates
	if a.syncModalPlatformGates() {
		ran = true
	}
	cappedAfterB := a.modalBurstCapped()
	a.modalSync.phaseBActive = false
	ownsPhaseB = false
	if cappedAfterB {
		a.handleModalBurstCap()
		completed = true
		return ran
	}
	a.settleModalPostPhaseB()
	completed = true
	return ran
}

func (a *App) handleModalBurstCap() {
	a.modalSync.burstCapped = true
	a.scheduleModalFallbackConvergence()
	if !a.modalSync.burstWarned {
		a.modalSync.burstWarned = true
		a.reportError(fmt.Errorf("ui: modal state sync exceeded %d steps in one burst; deferring remaining convergence", maxModalBurstSteps))
	}
}

func (a *App) scheduleModalFallbackConvergence() {
	a.eachRuntime(func(w *windowRuntime) {
		if w == nil || w.isClosingOrClosed() {
			return
		}
		if w.isModalBlocked() && !w.hidden && !w.frozenTrayPanel() {
			w.pendingModalDismiss = true
			if w.presented != nil {
				w.markDirty()
			}
			return
		}
		if len(w.modalSync.queue) > 0 && w.presented != nil {
			w.markDirtyNoFrame()
		}
	})
	a.postDeferredModalFallback()
}

func (a *App) drainDeferredModalWork() {
	if a == nil {
		return
	}
	a.modalSync.drainPosted = false
	if a.closingOrFatal() {
		a.clearModalBurstLatch()
		return
	}
	if a.syncingModal || a.modalSync.gateDepth > 0 || a.modalSync.phaseBActive || a.modalSync.burstDepth > 0 || a.modalSync.postingFallback {
		if !a.modalSync.postingFallback {
			a.postDeferredModalFallback()
		}
		return
	}
	a.clearModalBurstLatch()
	var scope modalBurstScope
	scope.enter(a)
	completed := false
	defer func() {
		scope.exit(completed)
	}()

	a.syncModalState()
	if a.modalBurstCapped() {
		completed = true
		return
	}
	for _, w := range a.liveModalRuntimes() {
		if a.modalBurstCapped() {
			break
		}
		if w.canRunPendingModalDismiss() && !w.inInputDispatch() {
			w.pendingModalDismiss = false
			w.convergeModalDismiss()
		}
	}
	if !a.modalBurstCapped() {
		a.settleModalPostPhaseB()
	}
	completed = true
}

func (w *windowRuntime) shouldSettleAfterModalPhaseB() bool {
	if !w.hasPendingSafeExitWork() {
		return false
	}
	if !w.frozenTrayPanel() {
		return true
	}
	return w.deferredInputFrame || len(w.pendingInputs) > 0 || w.hasPendingModalSync() || w.needsModalGateSync() || w.hasPendingHeadlessActivation()
}

func (a *App) settleModalPostPhaseB() {
	if a == nil || a.closingOrFatal() {
		return
	}
	for _, w := range a.liveModalRuntimes() {
		if a.modalBurstCapped() {
			return
		}
		if w == nil || w.closed || w.inInputDispatch() || w.inFrameBuildOrCommit() {
			continue
		}
		if w.shouldSettleAfterModalPhaseB() {
			w.runInputSafeExit()
		} else if len(w.waiters) > 0 {
			w.resolveWaiters()
		}
	}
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

func (w *windowRuntime) finishModalRetirement(plan *teardownPlan, hideGen uint64, dirtyCommitted bool) bool {
	alive := func() bool {
		return w.modalAlive(hideGen)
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
	if dirtyCommitted && w.needsFrame && !w.hidden && !w.frozenTrayPanel() {
		w.requestPlatformFrame()
		if !alive() {
			return abort()
		}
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

func (w *windowRuntime) dismissModalLayersCascade(activeBlocked func() bool, flushInitial bool) (dismissedAny, earlyReturn bool) {
	for range 8 {
		if !activeBlocked() {
			break
		}
		if !w.dismissAllLayersWhile(activeBlocked) {
			break
		}
		dismissedAny = true
		if !activeBlocked() {
			break
		}
		if w.presented != nil {
			if !w.canProduceSyncFrame() {
				w.pendingModalDismiss = true
				w.deferInputOrFrame()
				return dismissedAny, flushInitial
			}
			w.produceFrame(true)
		}
	}
	return dismissedAny, false
}

func (w *windowRuntime) convergeModalLayersAndHosts(hideGen, expectedEpoch uint64, flushInitial bool) bool {
	alive := func() bool {
		return w.modalAlive(hideGen)
	}
	activeBlocked := func() bool {
		return w.modalActiveBlocked(hideGen, expectedEpoch)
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
	dismissedAny, earlyReturn := w.dismissModalLayersCascade(activeBlocked, flushInitial)
	if earlyReturn {
		return true
	}
	// When no layers exist on the current presented frame yet, a pending dirty
	// frame or derived recomputation may reveal one. Flush synchronously only
	// when a full rebuild/derived flush is pending outside input/frame locks;
	// otherwise defer to safe exit.
	if !flushInitial && !dismissedAny && activeBlocked() && w.presented != nil &&
		(w.needsFrame || w.app.values.hasPendingDerived()) {
		if w.canProduceSyncFrame() && w.commitPhase == phaseIdle && !w.inInputDispatch() {
			if w.hasPendingDiscreteFlush() {
				w.produceFrame(true)
				if activeBlocked() {
					w.dismissModalLayersCascade(activeBlocked, false)
				}
			}
		} else {
			w.pendingModalDismiss = true
			w.deferInputOrFrame()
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

func (w *windowRuntime) suppressWindowForModal(hideGen, expectedEpoch uint64) bool {
	alive := func() bool {
		return w.modalAlive(hideGen)
	}
	activeBlocked := func() bool {
		return w.modalActiveBlocked(hideGen, expectedEpoch)
	}
	if !activeBlocked() {
		return alive()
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
	if w.plat != nil && w.keyCapture {
		w.keyCapture = false
		w.modalGates &^= modalGateClearKeyCap
		w.plat.SetKeyCapture(false)
		if !activeBlocked() {
			return alive()
		}
	}
	w.leaveDateSegment(w.focusedNode(), "")
	if !activeBlocked() {
		return alive()
	}
	return w.convergeModalLayersAndHosts(hideGen, expectedEpoch, false)
}

// convergeModalDismiss completes layer dismissal and frame convergence after a
// modal block interrupted an active input dispatch or frame production.
func (w *windowRuntime) convergeModalDismiss() {
	if w == nil || (w.app != nil && (w.app.syncingModal || w.app.modalBurstCapped())) {
		return
	}
	w.pendingModalDismiss = false
	if w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || !w.isModalBlocked() || w.app.gpuState == gpuStateFatal {
		return
	}
	var scope modalBurstScope
	scope.enter(w.app)
	completed := false
	defer func() {
		scope.exit(completed)
	}()
	w.convergeModalLayersAndHosts(w.hideGeneration, w.modalSync.epoch, true)
	completed = true
}

// restoreAfterModalUnblock re-enables native hosts and resynchronizes IME /
// key-capture state immediately when w stops being modal-blocked.
func (w *windowRuntime) restoreAfterModalUnblock(expectedEpoch uint64) {
	if w.modalGates&modalGateStaleHost != 0 {
		w.modalGates &^= modalGateStaleHost
		w.invalidateStaleHostFrames()
	}
	stillUnblocked := func() bool {
		return w != nil && !w.isClosingOrClosed() && !w.isModalBlocked() &&
			(expectedEpoch == 0 || w.modalSync.epoch == expectedEpoch)
	}
	if !stillUnblocked() {
		return
	}
	w.pendingModalDismiss = false
	w.syncHostsForModalState(false, false)
	if !stillUnblocked() {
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
		if !stillUnblocked() || w.hidden {
			return
		}
		w.syncKeyCapture()
		if !stillUnblocked() || w.hidden {
			return
		}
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
	if w.app != nil && w.app.modalSync.pendingHeadlessActivate == w {
		w.app.modalSync.pendingHeadlessActivate = nil
	}
	w.pendingModalDismiss = false
	w.invalidatePendingInputsForHide()
	hideGen := w.hideGeneration
	plan := w.retireAllInternal(retireHide)
	if w.inInternalOrPreCommit() {
		// Defer hide leaves to the enclosing frame exit or commit boundary 3
		// so inter-pass callbacks never re-enter user handlers synchronously.
		w.applyTeardownPaintOnly(&plan)
		w.enqueueTeardownLeaves(&plan, leaveSourceHide)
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

func (w *windowRuntime) suppressNewlyShownModalWindow() bool {
	w.retireForModalPhaseA()
	w.modalSync.epoch++
	epoch := w.modalSync.epoch
	w.markHostFramesStalePhaseA()
	if w.keyCapture {
		w.keyCapture = false
		w.modalGates |= modalGateClearKeyCap
	}
	if !w.hidden {
		w.modalGates |= modalGateResetCursor
	}
	if !w.canDeliverModalOutbound() || w.hidden {
		return false
	}
	w.enqueueModalEffect(modalEffect{
		kind:    modalEffectSuppress,
		epoch:   epoch,
		hideGen: w.hideGeneration,
	})
	a := w.app
	if a.syncingModal || w.inFrameBuildOrCommit() {
		return !w.closed && !w.hidden
	}
	return a.drainModalWindowForShow(w)
}

func (a *App) drainModalWindowForShow(w *windowRuntime) bool {
	var scope modalBurstScope
	scope.enter(a)
	capped := !a.tryConsumeModalBurstStep()
	ownsPhaseB := !a.modalSync.phaseBActive
	if ownsPhaseB {
		a.modalSync.phaseBActive = true
	}
	completed := false
	defer func() {
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
		}
		scope.exit(completed)
	}()

	a.syncModalPlatformGates()
	if capped || a.modalBurstCapped() {
		a.modalSync.burstCapped = true
		if ownsPhaseB {
			a.modalSync.phaseBActive = false
			ownsPhaseB = false
			a.handleModalBurstCap()
		}
		completed = true
		return !w.closed && !w.hidden
	}
	if ownsPhaseB {
		a.runModalPhaseB()
		a.syncModalPlatformGates()
		cappedAfterB := a.modalBurstCapped()
		a.modalSync.phaseBActive = false
		ownsPhaseB = false
		if cappedAfterB {
			a.handleModalBurstCap()
		} else {
			a.settleModalPostPhaseB()
		}
		completed = true
		return !w.closed && !w.hidden
	}
	// Outer Phase B is active; drain ready trays first and then w's own FIFO
	// head so newly shown blocked windows suppress before platform Activate.
	for !w.closed && !w.hidden && !w.inFrameBuildOrCommit() && len(w.modalSync.queue) > 0 {
		if a.modalBurstCapped() {
			a.modalSync.burstCapped = true
			break
		}
		if tw := a.nextReadyTrayModalWindow(); tw != nil {
			if ev, ok := tw.popModalEffect(); ok {
				tw.executeModalEffect(ev)
				continue
			}
		}
		ev, ok := w.popModalEffect()
		if !ok {
			break
		}
		w.executeModalEffect(ev)
	}
	a.syncModalPlatformGates()
	if a.modalBurstCapped() {
		a.modalSync.burstCapped = true
	}
	completed = true
	return !w.closed && !w.hidden
}

func (w *windowRuntime) showSelfWithoutFocus() {
	if w == nil || w.closed || !w.hidden {
		return
	}
	w.hidden = false
	w.interact.clearHostRetained()
	w.interact.primary.downButtons = 0
	if w.modalBlocked && w.isModalBlocked() && w.canDeliverModalOutbound() && !w.frozenTrayPanel() {
		if !w.suppressNewlyShownModalWindow() || w.closed || w.hidden {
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
