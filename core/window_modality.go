package core

import (
	"errors"
	"slices"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

// WindowKind describes the semantic role of a window.
// Kind governs chrome, taskbar/Window-menu presence, and SetQuitOnLastWindowClosed
// accounting; it carries no cross-window modality exemption.
type WindowKind uint8

const (
	// WindowKindRegular is a standard top-level window.
	WindowKindRegular WindowKind = iota
	// WindowKindDialog is a secondary dialog window.
	WindowKindDialog
	// WindowKindUtility is a floating tool or inspector window that does not
	// block application quit when no primary windows remain.
	WindowKindUtility
)

// String returns a human-readable name for k.
func (k WindowKind) String() string {
	switch k {
	case WindowKindRegular:
		return "regular"
	case WindowKindDialog:
		return "dialog"
	case WindowKindUtility:
		return "utility"
	default:
		return "WindowKind(" + strconv.FormatUint(uint64(k), 10) + ")"
	}
}

// WindowModality describes which other windows are blocked while a window is
// open and visible.
type WindowModality uint8

const (
	// WindowModalityNone blocks no other windows.
	WindowModalityNone WindowModality = iota
	// WindowModalityWindow blocks exactly the strict ancestor chain of the
	// modal window (Parent, Parent.Parent(), ...). It never blocks itself,
	// its descendants, siblings, or cousins. Requires a non-nil Parent.
	WindowModalityWindow
	// WindowModalityApplication blocks every other window outside the
	// active application-modal window and its descendants.
	WindowModalityApplication
)

// String returns a human-readable name for m.
func (m WindowModality) String() string {
	switch m {
	case WindowModalityNone:
		return "none"
	case WindowModalityWindow:
		return "window"
	case WindowModalityApplication:
		return "application"
	default:
		return "WindowModality(" + strconv.FormatUint(uint64(m), 10) + ")"
	}
}

// Compile-time exact equality assertions: equal constants evaluate to -uint(0) == 0;
// any mismatch yields a non-zero k >= 1 whose negation -uint(k) fails compilation
// with a constant uint overflow error.
const (
	_ = -(uint(WindowKindRegular) ^ uint(platform.WindowKindRegular))
	_ = -(uint(WindowKindDialog) ^ uint(platform.WindowKindDialog))
	_ = -(uint(WindowKindUtility) ^ uint(platform.WindowKindUtility))
	_ = -(uint(WindowModalityNone) ^ uint(platform.WindowModalityNone))
	_ = -(uint(WindowModalityWindow) ^ uint(platform.WindowModalityWindow))
	_ = -(uint(WindowModalityApplication) ^ uint(platform.WindowModalityApplication))
	// Ensure 4-state platform.ModalBlockScope fits cleanly into the 2-bit mirror mask.
	_ = -uint(platform.ModalBlockNone)
	_ = -(uint(platform.ModalBlockDirectSheetHost) ^ 1)
	_ = -(uint(platform.ModalBlockDescendantNonSheet) ^ 2)
	_ = -(uint(platform.ModalBlockAppExternal) ^ 3)
)

type windowModalFlags uint16

const (
	winModalPlatScopeLo           windowModalFlags = 1 << iota // bit 0: 4-state platform ModalBlockScope low bit
	winModalPlatScopeHi                                        // bit 1: 4-state platform ModalBlockScope high bit
	winModalBlocked                                            // bit 2: local interrupt edge
	winModalHiddenByParent                                     // bit 3: hidden via parent Hide() or born under hidden parent
	winModalRequestingClose                                    // bit 4: reentrancy guard during OnCloseRequest query ONLY
	winModalClosingTree                                        // bit 5: committing subtree close guard
	winModalUnblockingForClose                                 // bit 6: exited modal graph V right before native destroy
	winModalRollbackClose                                      // bit 7: failed-open rollback propagating to subtree children
	winModalDeferredClose                                      // bit 8: parent window itself awaits closing children before closing
	winModalDeferredCloseOwnedApp                              // bit 9: deferred headless root close also owns and closes App
	winModalPendingParentHide                                  // bit 10: descendant awaiting parent-initiated hide cascade

	winModalPlatScopeMask = winModalPlatScopeLo | winModalPlatScopeHi
)

const (
	maxModalSyncSteps             = 16
	maxModalSafepointPanicRetries = 4
)

var errModalSafepointPanicLimit = errors.New("core: modal safepoint reconciliation paused after repeated panics")

// Parent returns the owning parent window of w, or nil if w is nil, closed,
// top-level, or its parent is closed. Parent is UI-thread-only.
func (w *Window) Parent() *Window {
	if w == nil {
		return nil
	}
	w.app.checkUIThread("Window.Parent")
	if w.closed {
		return nil
	}
	p := w.meta.parent
	if p == nil || p.closed {
		return nil
	}
	return p
}

// Children returns a defensive copy of the currently open direct child windows
// of w in creation order, or nil if w is nil, closed, or has no open children.
// Children is UI-thread-only.
func (w *Window) Children() []*Window {
	if w == nil {
		return nil
	}
	w.app.checkUIThread("Window.Children")
	if w.closed || w.app == nil {
		return nil
	}
	return w.directChildren()
}

// Kind returns the semantic role of w, or WindowKindRegular if w is nil or
// closed. Kind is UI-thread-only.
func (w *Window) Kind() WindowKind {
	if w == nil {
		return WindowKindRegular
	}
	w.app.checkUIThread("Window.Kind")
	if w.closed {
		return WindowKindRegular
	}
	return w.meta.kind
}

// Modal returns the configured cross-window modality of w, or
// WindowModalityNone if w is nil or closed. Modal is UI-thread-only.
func (w *Window) Modal() WindowModality {
	if w == nil {
		return WindowModalityNone
	}
	w.app.checkUIThread("Window.Modal")
	if w.closed {
		return WindowModalityNone
	}
	return w.meta.modality
}

func validateWindowCreationMeta(kind WindowKind, modal WindowModality, parent *Window) error {
	if kind > WindowKindUtility {
		return errInvalidWindowKind
	}
	if modal > WindowModalityApplication {
		return errInvalidWindowModality
	}
	if modal == WindowModalityWindow && parent == nil {
		return errWindowModalRequiresParent
	}
	return nil
}

func isValidHeadlessWindowParent(a *App, p *Window) bool {
	return p != nil && p.app == a && !p.closed && !p.isClosingForModal() && p.headless && p.plat == nil && p.host == nil
}

func (a *App) appendWindow(w *Window) {
	if a == nil || w == nil {
		return
	}
	a.windows = append(a.windows, w)
	if w.meta.modality != WindowModalityNone {
		a.modal.candidateCount++
	}
}

func (w *Window) hasLiveModalApp() bool {
	return w != nil && !w.closed && w.app != nil
}

func (w *Window) isLiveVisibleModalWindow() bool {
	return w != nil && !w.closed && !w.effectiveHidden()
}

func (w *Window) directChildren() []*Window {
	if !w.hasLiveModalApp() {
		return nil
	}
	var out []*Window
	for _, c := range w.app.windows {
		if c != nil && !c.closed && c.meta.parent == w {
			out = append(out, c)
		}
	}
	return out
}

// isActivelyClosingForModal reports whether w is closed or currently inside an
// active close stack/unblock/native-closing transition.
func (w *Window) isActivelyClosingForModal() bool {
	return w == nil || w.closed ||
		w.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 ||
		(w.host != nil && w.host.state >= realWinClosing)
}

// isClosingForModal reports whether w is already closed, committing close, or
// deferred to close once its closing descendants settle; it refuses new child
// windows, new file panels, CloseRequested queries, and modal focus capture.
// It intentionally excludes winModalRequestingClose so OnCloseRequest handlers
// may open a child confirmation modal.
func (w *Window) isClosingForModal() bool {
	return w.isActivelyClosingForModal() || w.meta.modalFlags&winModalDeferredClose != 0
}

// isExcludedFromModalGraph reports whether w has exited the modal graph V.
// It intentionally excludes winModalClosingTree so an active subtree close
// keeps modal blocking coherent until the window explicitly unblocks for close.
func (w *Window) isExcludedFromModalGraph() bool {
	return w == nil || w.closed ||
		w.meta.modalFlags&winModalUnblockingForClose != 0 ||
		(w.host != nil && w.host.state >= realWinClosing)
}

func advanceModalParentFast(fast *Window) *Window {
	if fast == nil || fast.meta.parent == nil {
		return nil
	}
	return fast.meta.parent.meta.parent
}

func (w *Window) isSelfOrAncestorClosingForModal() bool {
	slow, fast := w, w
	for slow != nil {
		if slow.isClosingForModal() {
			return true
		}
		slow = slow.meta.parent
		if fast = advanceModalParentFast(fast); fast != nil && fast == slow {
			break
		}
	}
	return false
}

func (w *Window) isDescendantOf(ancestor *Window) bool {
	if w == nil || ancestor == nil || w == ancestor {
		return false
	}
	slow, fast := w.meta.parent, w.meta.parent
	for slow != nil {
		if slow == ancestor {
			return true
		}
		slow = slow.meta.parent
		if fast = advanceModalParentFast(fast); fast != nil && fast == slow {
			return false
		}
	}
	return false
}

func (w *Window) isSelfOrDescendantOf(ancestor *Window) bool {
	return w != nil && ancestor != nil && (w == ancestor || w.isDescendantOf(ancestor))
}

// hasHiddenModalAncestor walks upward from parent through any visible
// WindowModalityWindow chain, stopping at a hidden window (true) or a visible
// non-window-modal anchor (false).
func (w *Window) hasHiddenModalAncestor() bool {
	if w == nil {
		return false
	}
	slow, fast := w.meta.parent, w.meta.parent
	for slow != nil {
		if slow.effectiveHidden() {
			return true
		}
		if slow.meta.modality != WindowModalityWindow {
			return false
		}
		slow = slow.meta.parent
		if fast = advanceModalParentFast(fast); fast != nil && fast == slow {
			return false
		}
	}
	return false
}

func (w *Window) isLiveModalParticipant() bool {
	return w != nil && !w.isExcludedFromModalGraph() && !w.effectiveHidden() && !w.hasHiddenModalAncestor()
}

func (cand *Window) isActiveWindowModalDescendantOf(w *Window) bool {
	return cand != nil && cand != w &&
		cand.meta.modality == WindowModalityWindow &&
		cand.isLiveModalParticipant() &&
		cand.isDescendantOf(w)
}

func (a *App) activeAppModal() *Window {
	if a == nil || a.modal.candidateCount == 0 {
		return nil
	}
	for _, w := range slices.Backward(a.windows) {
		if w != nil && w.meta.modality == WindowModalityApplication && w.isLiveModalParticipant() {
			return w
		}
	}
	return nil
}

func (a *App) directWindowModalChild(w *Window) *Window {
	if a == nil || w == nil || a.modal.candidateCount == 0 {
		return nil
	}
	for _, cand := range slices.Backward(a.windows) {
		if cand.isActiveWindowModalDescendantOf(w) {
			return cand
		}
	}
	return nil
}

func (a *App) advanceModalChildFast(fast *Window) *Window {
	if fast == nil {
		return nil
	}
	next := a.directWindowModalChild(fast)
	if next == nil {
		return nil
	}
	return a.directWindowModalChild(next)
}

func (a *App) topmostModalTarget(root *Window) *Window {
	slow, fast := root, root
	for {
		next := a.directWindowModalChild(slow)
		if next == nil || next == slow {
			return slow
		}
		slow = next
		if fast = a.advanceModalChildFast(fast); fast != nil && fast == slow {
			return slow
		}
	}
}

type modalBlockState struct {
	blocker           *Window // topmost active modal window blocking w (nil if file-panel-only)
	fpOwner           *Window // owning window of active file panel blocking w (nil if unowned or none)
	fpBlocked         bool    // true iff blocked by own, descendant's, or unowned file panel
	appExternalBlock  bool    // true iff blocked by an application-modal window or unowned file panel
	nonSheetDescBlock bool    // true iff blocked by any non-sheet / non-direct-sheet-chain descendant blocker
}

func (s modalBlockState) blocked() bool {
	return s.blocker != nil || s.fpBlocked
}

func (s modalBlockState) platformBlockScope() platform.ModalBlockScope {
	if !s.blocked() {
		return platform.ModalBlockNone
	}
	if s.appExternalBlock {
		return platform.ModalBlockAppExternal
	}
	if s.nonSheetDescBlock {
		return platform.ModalBlockDescendantNonSheet
	}
	return platform.ModalBlockDirectSheetHost
}

// isAnchoredInDirectNativeSheetOf reports whether src lies on a contiguous
// native-sheet modal chain (WindowModalityWindow && Kind != Utility) anchored
// directly at a child of w.
func (src *Window) isAnchoredInDirectNativeSheetOf(w *Window) bool {
	if src == nil || w == nil || src == w {
		return false
	}
	slow, fast := src, src
	for slow != nil {
		if slow.meta.modality != WindowModalityWindow || slow.meta.kind == WindowKindUtility {
			return false
		}
		if slow.meta.parent == w {
			return true
		}
		slow = slow.meta.parent
		if fast = advanceModalParentFast(fast); fast != nil && fast == slow {
			return false
		}
	}
	return false
}

func (w *Window) scanFilePanelBlock(st *modalBlockState, exclude *activeFilePanel) {
	for _, fp := range w.app.filePanels {
		if fp == nil || fp == exclude || fp.state == filePanelClosed {
			continue
		}
		p := fp.parentWin
		if p == nil {
			st.fpBlocked = true
			st.appExternalBlock = true
			continue
		}
		if p == w {
			st.fpBlocked = true
			if st.fpOwner == nil {
				st.fpOwner = p
			}
			continue
		}
		if p.isLiveModalParticipant() && p.isDescendantOf(w) {
			st.fpBlocked = true
			if st.fpOwner == nil {
				st.fpOwner = p
			}
			if !p.isAnchoredInDirectNativeSheetOf(w) {
				st.nonSheetDescBlock = true
			}
		}
	}
}

func (w *Window) modalBlockExcluding(exclude *activeFilePanel) modalBlockState {
	if w == nil || w.app == nil || w.isExcludedFromModalGraph() {
		return modalBlockState{}
	}
	a := w.app
	if a.modal.candidateCount == 0 && len(a.filePanels) == 0 {
		return modalBlockState{}
	}
	var st modalBlockState
	w.scanFilePanelBlock(&st, exclude)
	if mApp := a.activeAppModal(); mApp != nil && !w.isSelfOrDescendantOf(mApp) {
		st.blocker = a.topmostModalTarget(mApp)
		st.appExternalBlock = true
		return st
	}
	if a.modal.candidateCount == 0 {
		return st
	}
	var direct *Window
	for _, cand := range slices.Backward(a.windows) {
		if !cand.isActiveWindowModalDescendantOf(w) {
			continue
		}
		if direct == nil {
			direct = cand
		}
		if !cand.isAnchoredInDirectNativeSheetOf(w) {
			st.nonSheetDescBlock = true
		}
		if direct != nil && st.nonSheetDescBlock {
			break
		}
	}
	if direct != nil {
		st.blocker = a.topmostModalTarget(direct)
	}
	return st
}

func (w *Window) modalBlock() modalBlockState {
	return w.modalBlockExcluding(nil)
}

func (w *Window) isModalBlocked() bool {
	return w.modalBlock().blocked()
}

func (w *Window) isModalBlockedExcludingFilePanel(exclude *activeFilePanel) bool {
	return w.modalBlockExcluding(exclude).blocked()
}

func (w *Window) platModalBlockScope() platform.ModalBlockScope {
	return platform.ModalBlockScope(w.meta.modalFlags & winModalPlatScopeMask)
}

func (w *Window) setPlatModalBlockScope(scope platform.ModalBlockScope) {
	w.meta.modalFlags = (w.meta.modalFlags &^ winModalPlatScopeMask) | windowModalFlags(scope&3)
}

func shouldDeactivateHeadlessOnModalBlock(w *Window, st modalBlockState) bool {
	return w != nil && w.headless && st.blocker != nil
}

func (w *Window) applyPlatModalBlockScope(wantScope platform.ModalBlockScope) {
	prevScope := w.platModalBlockScope()
	if prevScope == wantScope {
		return
	}
	pw, permit := w.admitWindowOutbound()
	if permit != outboundNative {
		w.setPlatModalBlockScope(wantScope)
		return
	}
	if sw, ok := pw.(platform.ModalBlockScopeWindow); ok {
		w.setPlatModalBlockScope(wantScope)
		done := false
		defer func() {
			if !done && !w.closed {
				w.setPlatModalBlockScope(prevScope)
			}
		}()
		sw.SetModalBlockScope(wantScope)
		done = true
		return
	}
	if mw, ok := pw.(platform.ModalWindow); ok {
		prevBlocked := prevScope != platform.ModalBlockNone
		wantBlocked := wantScope != platform.ModalBlockNone
		w.setPlatModalBlockScope(wantScope)
		if prevBlocked == wantBlocked {
			return
		}
		done := false
		defer func() {
			if !done && !w.closed {
				w.setPlatModalBlockScope(prevScope)
			}
		}()
		mw.SetModalBlocked(wantBlocked)
		done = true
		return
	}
	w.setPlatModalBlockScope(wantScope)
}

func (a *App) hasPendingModalSafepointWork() bool {
	if a == nil || !a.canAcceptWindow() || a.modal.safepointConsecPanics >= maxModalSafepointPanicRetries {
		return false
	}
	return a.modal.reconcileDirty() ||
		a.modal.syncDirty() ||
		a.hasDeferredParentClose() ||
		(a.modal.utilityClose == utilityClosePending && a.quitOnLast)
}

func (a *App) resetModalSafepointPanicBudget() {
	if a == nil {
		return
	}
	wasPaused := a.modal.safepointConsecPanics >= maxModalSafepointPanicRetries
	a.modal.safepointConsecPanics = 0
	if wasPaused && a.hasPendingModalSafepointWork() {
		a.scheduleModalSyncSafepoint()
	}
}

func (a *App) scheduleModalSyncSafepoint() {
	if a == nil || a.modal.safepointSched() || !a.hasPendingModalSafepointWork() {
		return
	}
	a.modal.setSafepointSched(true)
	if !a.Post(func() {
		completed := false
		defer func() {
			if !completed {
				a.modal.safepointConsecPanics++
				if a.modal.safepointConsecPanics >= maxModalSafepointPanicRetries {
					a.errLedger.record(errModalSafepointPanicLimit)
				}
			} else {
				a.modal.safepointConsecPanics = 0
			}
			a.modal.setSafepointSched(false)
			if a.hasPendingModalSafepointWork() {
				a.scheduleModalSyncSafepoint()
			}
		}()
		if a.modal.reconcileDirty() && a.canAcceptWindow() {
			a.reconcileWindowsAtSafepoint()
		}
		if a.modal.syncDirty() && a.canAcceptWindow() {
			a.syncModalState()
		}
		if a.canAcceptWindow() && a.hasDeferredParentClose() {
			a.drainDeferredParentCloses()
		}
		if a.modal.utilityClose == utilityClosePending && a.canAcceptWindow() {
			a.closeRemainingUtilityWindows(true)
		}
		completed = true
	}) {
		a.modal.setSafepointSched(false)
	}
}

func (w *Window) prepareCloseLifecycleState() {
	if w == nil {
		return
	}
	w.ime.pendingActivate = false
	w.meta.modalFlags &^= winModalPendingParentHide
	w.app.resetModalSafepointPanicBudget()
}

func (w *Window) syncNativeVisibilityUnderBarrier() bool {
	if !w.needsNativeVisibilitySync() {
		return false
	}
	w.ime.nativeVisDirty = false
	w.ime.pendingActivate = false
	completed := false
	w.ime.convergeDepth++
	defer func() {
		w.ime.convergeDepth--
		if !completed {
			w.onConvergencePanic()
		}
	}()
	if w.effectiveHidden() {
		w.dispatchNativeHide()
	} else {
		w.dispatchNativeShowWithoutActivating()
	}
	completed = true
	return true
}

func (a *App) reconcileWindowsAtSafepoint() {
	if a == nil || !a.canAcceptWindow() {
		return
	}
	completed := false
	a.modal.clearReconcileDirty()
	defer func() {
		if !completed && a.canAcceptWindow() {
			a.modal.setReconcileDirty()
			a.modal.setSyncDirty()
		}
	}()
	for range maxIMELifecycleConvergeItr {
		if !a.canAcceptWindow() {
			completed = true
			return
		}
		changed := false
		for _, w := range a.postOrderWindows(a.windows) {
			if w == nil || w.closed {
				continue
			}
			if w.meta.modalFlags&winModalPendingParentHide != 0 {
				if !w.effectiveHidden() && w.hasPendingParentHideChain() {
					w.hidePendingChildAtSafepoint()
					changed = true
					continue
				}
				w.meta.modalFlags &^= winModalPendingParentHide
			}
			if !w.effectiveHidden() && w.hasReachableChildHiddenByParent() {
				w.convergeHiddenByParentSubtree()
				changed = true
			}
		}
		a.syncModalState()
		for _, w := range slices.Clone(a.windows) {
			if w == nil || w.closed {
				continue
			}
			// A non-panicking callback inside syncNativeVisibilityUnderBarrier may have
			// explicitly called w.Activate() while w.ime.convergeDepth > 0; honor it via
			// flushNativeLifecycle rather than silently clearing pendingActivate.
			if w.ime.pendingActivate {
				w.flushNativeLifecycle()
				changed = true
			} else if w.syncNativeVisibilityUnderBarrier() {
				changed = true
			} else if w.ime.nativeVisDirty {
				w.ime.nativeVisDirty = false
			}
		}
		if !changed && !a.modal.reconcileDirty() && !a.modal.syncDirty() {
			completed = true
			return
		}
		a.modal.clearReconcileDirty()
	}
	a.modal.setReconcileDirty()
	a.modal.setSyncDirty()
	completed = true
}

func (w *Window) applyLocalModalUnblock() {
	w.meta.modalFlags &^= winModalBlocked
	done := false
	defer func() {
		if !done && !w.closed {
			w.meta.modalFlags |= winModalBlocked
		}
	}()
	w.restoreAfterModalUnblock()
	done = true
}

func (w *Window) applyLocalModalBlock() {
	w.meta.modalFlags |= winModalBlocked
	done := false
	defer func() {
		if !done && !w.closed {
			w.meta.modalFlags &^= winModalBlocked
		}
	}()
	w.interruptForModalBlock()
	done = true
}

func (a *App) runModalUnblockPhase(snap []*Window) bool {
	for _, w := range snap {
		if w == nil || w.closed {
			continue
		}
		curScope := w.platModalBlockScope()
		curBlocked := w.meta.modalFlags&winModalBlocked != 0
		if curScope == platform.ModalBlockNone && !curBlocked {
			continue
		}
		if w.modalBlock().platformBlockScope() != platform.ModalBlockNone {
			continue
		}
		if curScope != platform.ModalBlockNone {
			w.applyPlatModalBlockScope(platform.ModalBlockNone)
			if a.modal.syncDirty() {
				return true
			}
		}
		if w.closed || w.meta.modalFlags&winModalBlocked == 0 {
			continue
		}
		if w.modalBlock().platformBlockScope() != platform.ModalBlockNone {
			continue
		}
		w.applyLocalModalUnblock()
		if a.modal.syncDirty() {
			return true
		}
	}
	return false
}

func (a *App) blockWindowInModalPhase(w *Window) bool {
	st := w.modalBlock()
	wantScope := st.platformBlockScope()
	if wantScope == platform.ModalBlockNone {
		return false
	}
	if wantScope != w.platModalBlockScope() {
		w.applyPlatModalBlockScope(wantScope)
		if a.modal.syncDirty() {
			return true
		}
	}
	if w.closed {
		return false
	}
	if w.meta.modalFlags&winModalBlocked == 0 {
		st = w.modalBlock()
		if !st.blocked() {
			return false
		}
		epoch := w.input.deactivateActionEpoch()
		prevEpoch := w.input.pushActionEpoch(epoch)
		defer w.input.popActionEpoch(prevEpoch)
		w.applyLocalModalBlock()
		if a.modal.syncDirty() {
			return true
		}
	}
	if w.closed || !w.active {
		return false
	}
	st = w.modalBlock()
	if shouldDeactivateHeadlessOnModalBlock(w, st) {
		w.setActive(false)
		if a.modal.syncDirty() {
			return true
		}
	}
	return false
}

func (a *App) runModalBlockPhase(snap []*Window) bool {
	for _, w := range snap {
		if w == nil || w.closed {
			continue
		}
		if a.blockWindowInModalPhase(w) {
			return true
		}
	}
	return false
}

func (a *App) syncModalState() {
	if a == nil {
		return
	}
	if a.modal.syncing() {
		a.modal.setSyncDirty()
		return
	}
	completed := false
	a.modal.setSyncing(true)
	defer func() {
		a.modal.setSyncing(false)
		if !completed {
			a.modal.setSyncDirty()
			a.scheduleModalSyncSafepoint()
		}
	}()
	for range maxModalSyncSteps {
		a.modal.clearSyncDirty()
		snap := slices.Clone(a.windows)
		if a.runModalUnblockPhase(snap) {
			continue
		}
		if a.runModalBlockPhase(snap) {
			continue
		}
		if !a.modal.syncDirty() {
			completed = true
			return
		}
	}
	a.modal.setSyncDirty()
	a.scheduleModalSyncSafepoint()
	completed = true
}

func (w *Window) interruptForModalBlock() {
	if w == nil || w.closed {
		return
	}
	w.bumpActiveEditPasteEpoch()
	w.input.extOutPending = externalDragOutPending{}
	if !w.settleIMEForModalBlock() {
		return
	}
	epoch := w.input.deactivateActionEpoch()
	prevEpoch := w.input.pushActionEpoch(epoch)
	defer w.input.popActionEpoch(prevEpoch)
	if w.input.flush.phase == flushRunning {
		w.input.retireForFlushAbort()
		w.enqueueDeactivateDismissOverlays(epoch)
		w.wakeIfPendingDeferredWork()
		return
	}
	extNeedWake := w.input.retireExternalDragNoWake(deliveryNotify, true)
	w.input.retireAll(deliveryNotify)
	w.enqueueDeactivateDismissOverlays(epoch)
	w.flushPostAndPendingAtSafeExit()
	if extNeedWake && !w.hidden && !w.closed {
		w.input.wakeIfNeeded(true)
	}
}

func (w *Window) restoreAfterModalUnblock() {
	if w == nil || w.closed || !w.isVisibleActive() {
		return
	}
	w.restoreIMESessionIfNeeded()
	w.wakeIfNeedsNextFrame()
}

func (w *Window) canRunModalBounce() bool {
	if w == nil || w.closed || w.app == nil || w.pipeline == nil || w.app.modal.bouncing() {
		return false
	}
	return w.input.isEngineIdleForInput() && !w.ime.sync.inPlatformSync && w.app.batchDepth == 0
}

func (w *Window) emitModalAttention() {
	if w == nil || w.closed {
		return
	}
	pw, permit := w.admitWindowOutbound()
	if permit != outboundNative {
		return
	}
	if mw, ok := pw.(platform.ModalWindow); ok {
		mw.ModalAttention()
	}
}

func (w *Window) focusModalBlocker(st modalBlockState) {
	if w == nil || w.app == nil {
		return
	}
	target := st.blocker
	if target == nil {
		target = st.fpOwner
	}
	if target == nil || target == w || target.closed || target.effectiveHidden() {
		return
	}
	if target.isModalBlocked() {
		target.dispatchNativeActivate()
		return
	}
	target.Activate()
}

func (w *Window) bounceModalBlock(st modalBlockState, withAttention bool) {
	if w == nil || w.closed || w.app == nil || w.app.modal.bouncing() || !st.blocked() {
		return
	}
	a := w.app
	a.modal.setBouncing(true)
	defer func() {
		a.modal.setBouncing(false)
	}()
	w.focusModalBlocker(st)
	if !withAttention {
		return
	}
	attentionWin := st.blocker
	if !attentionWin.isLiveVisibleModalWindow() {
		attentionWin = st.fpOwner
	}
	if !attentionWin.isLiveVisibleModalWindow() {
		attentionWin = w
	}
	attentionWin.emitModalAttention()
}

func (w *Window) postOrderSubtree() []*Window {
	if !w.hasLiveModalApp() {
		return nil
	}
	visited := make(map[*Window]struct{}, len(w.app.windows))
	var out []*Window
	var walk func(cur *Window)
	walk = func(cur *Window) {
		if cur == nil || cur.closed {
			return
		}
		if _, seen := visited[cur]; seen {
			return
		}
		visited[cur] = struct{}{}
		for _, c := range cur.directChildren() {
			walk(c)
		}
		out = append(out, cur)
	}
	walk(w)
	return out
}

func (a *App) postOrderWindows(wins []*Window) []*Window {
	if a == nil || len(wins) == 0 {
		return nil
	}
	snap := slices.Clone(wins)
	visited := make(map[*Window]struct{}, len(snap))
	out := make([]*Window, 0, len(snap))
	var walk func(cur *Window)
	walk = func(cur *Window) {
		if cur == nil || cur.closed {
			return
		}
		if _, seen := visited[cur]; seen {
			return
		}
		visited[cur] = struct{}{}
		for _, c := range cur.directChildren() {
			walk(c)
		}
		out = append(out, cur)
	}
	for _, w := range snap {
		walk(w)
	}
	return out
}

func (w *Window) invokeOnCloseRequest() bool {
	fn := w.meta.onCloseRequest
	if fn == nil {
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	var res bool
	w.app.runHostCallbackScope(func() {
		res = fn(w.windowEventCx())
	})
	return res
}

func queryOneCloseRequest(root, t *Window) bool {
	if t.closed {
		return true
	}
	if t != root && (t.isClosingForModal() || t.meta.modalFlags&winModalRequestingClose != 0) {
		return false
	}
	if st := t.modalBlock(); st.blocked() {
		t.bounceModalBlock(st, true)
		return false
	}
	if t.meta.onCloseRequest == nil {
		return true
	}
	if t != root {
		t.meta.modalFlags |= winModalRequestingClose
		defer func() {
			t.meta.modalFlags &^= winModalRequestingClose
		}()
	}
	if t.invokeOnCloseRequest() {
		return true
	}
	if !t.closed {
		if st := t.modalBlock(); st.blocked() {
			t.focusModalBlocker(st)
		} else {
			t.Activate()
		}
	}
	return false
}

func (w *Window) requestCloseTree() bool {
	if w == nil || w.closed || w.isClosingForModal() || w.meta.modalFlags&winModalRequestingClose != 0 {
		return false
	}
	if st := w.modalBlock(); st.blocked() {
		w.bounceModalBlock(st, true)
		return false
	}
	w.meta.modalFlags |= winModalRequestingClose
	defer func() {
		w.meta.modalFlags &^= winModalRequestingClose
	}()

	targets := w.postOrderSubtree()
	approved := make(map[*Window]struct{}, len(targets))
	for _, t := range targets {
		if !queryOneCloseRequest(w, t) {
			return false
		}
		approved[t] = struct{}{}
	}
	if w.closed || w.isClosingForModal() || w.isModalBlocked() {
		return false
	}
	for _, cur := range w.postOrderSubtree() {
		if cur == w {
			continue
		}
		if _, ok := approved[cur]; !ok || cur.isModalBlocked() {
			return false
		}
	}
	return true
}

func isLiveSubtreeDescendant(root, cand *Window) bool {
	return cand != nil && cand != root && !cand.closed
}

func (w *Window) closeChildForRollback(c *Window) {
	c.meta.modalFlags |= winModalRollbackClose
	defer func() {
		if !c.closed {
			c.meta.modalFlags &^= winModalRollbackClose
		}
	}()
	_ = callRecover(c.Close)
}

func (w *Window) hasAnyClosingDescendant() bool {
	if !w.hasLiveModalApp() {
		return false
	}
	for _, c := range w.postOrderSubtree() {
		if isLiveSubtreeDescendant(w, c) && c.isActivelyClosingForModal() {
			return true
		}
	}
	return false
}

func (w *Window) closeChildrenPostOrder(rollback bool) (hasClosingChild bool) {
	if !w.hasLiveModalApp() {
		return false
	}
	for len(w.directChildren()) > 0 {
		snap := w.postOrderSubtree()
		closedAny := false
		for _, c := range snap {
			if !isLiveSubtreeDescendant(w, c) {
				continue
			}
			if c.isActivelyClosingForModal() {
				continue
			}
			if rollback {
				w.closeChildForRollback(c)
			} else {
				c.Close()
			}
			if c.closed || c.isActivelyClosingForModal() {
				closedAny = true
			}
		}
		if !closedAny {
			break
		}
	}
	return w.hasAnyClosingDescendant()
}

func (w *Window) canContinueCloseRequest(wh *realWindowHost) bool {
	return !w.closed && wh.state == realWinOpen && !w.isModalBlocked()
}

func (w *Window) closeChildrenForCloseRequest(wh *realWindowHost) bool {
	for len(w.directChildren()) > 0 {
		if !w.canContinueCloseRequest(wh) {
			return false
		}
		snap := w.postOrderSubtree()
		closedAny := false
		for _, c := range snap {
			if !isLiveSubtreeDescendant(w, c) {
				continue
			}
			if c.isClosingForModal() || !w.canContinueCloseRequest(wh) {
				return false
			}
			c.Close()
			if c.closed || c.isActivelyClosingForModal() {
				closedAny = true
			}
			if !w.canContinueCloseRequest(wh) {
				return false
			}
		}
		if !closedAny {
			return false
		}
	}
	return w.canContinueCloseRequest(wh) && len(w.directChildren()) == 0
}

func (w *Window) canContinueHeadlessCloseRequest(hc *headlessCore) bool {
	return w != nil && !w.closed && hc != nil && !hc.closed && !w.isModalBlocked()
}

func (w *Window) closeChildrenForHeadlessCloseRequest(hc *headlessCore) bool {
	for len(w.directChildren()) > 0 {
		if !w.canContinueHeadlessCloseRequest(hc) {
			return false
		}
		snap := w.postOrderSubtree()
		closedAny := false
		for _, c := range snap {
			if !isLiveSubtreeDescendant(w, c) {
				continue
			}
			if c.isClosingForModal() || !w.canContinueHeadlessCloseRequest(hc) {
				return false
			}
			c.Close()
			if c.closed || c.isActivelyClosingForModal() {
				closedAny = true
			}
			if !w.canContinueHeadlessCloseRequest(hc) {
				return false
			}
		}
		if !closedAny {
			return false
		}
	}
	return w.canContinueHeadlessCloseRequest(hc) && len(w.directChildren()) == 0
}

func (a *App) syncModalStateForClose(rollback bool) {
	if a == nil {
		return
	}
	if rollback {
		if _ = callRecover(a.syncModalState); a.modal.syncDirty() {
			a.scheduleModalSyncSafepoint()
		}
		return
	}
	a.syncModalState()
}

func (w *Window) isLiveRealWindowForClose() bool {
	return w != nil && !w.closed && w.host != nil && w.host.state < realWinClosing
}

func (w *Window) closeRealWindowTree() {
	if !w.isLiveRealWindowForClose() {
		return
	}
	if w.meta.modalFlags&winModalClosingTree != 0 {
		return
	}
	rollback := w.meta.modalFlags&winModalRollbackClose != 0
	committed := false
	deferredByChild := false
	w.meta.modalFlags |= winModalClosingTree
	defer func() {
		w.meta.modalFlags &^= winModalClosingTree
		if !committed && w.isLiveRealWindowForClose() {
			if w.meta.modalFlags&winModalUnblockingForClose != 0 {
				w.meta.modalFlags &^= winModalUnblockingForClose
				if w.app != nil {
					w.app.modal.setSyncDirty()
					w.app.scheduleModalSyncSafepoint()
				}
			}
			if !deferredByChild {
				w.app.drainDeferredParentClosesSafe()
			}
		}
	}()
	if hasClosingChild := w.closeChildrenPostOrder(rollback); hasClosingChild && !rollback {
		w.meta.modalFlags |= winModalDeferredClose
		deferredByChild = true
		return
	}
	if !w.isLiveRealWindowForClose() {
		return
	}
	w.meta.modalFlags |= winModalUnblockingForClose
	w.app.syncModalStateForClose(rollback)
	if !w.isLiveRealWindowForClose() {
		return
	}
	if rollback {
		w.host.rollbackInProgress = true
	}
	committed = true
	w.host.requestForceClose()
}

type modalPostCloseState struct {
	wasPrimary    bool
	restoreParent *Window
}

func (w *Window) captureModalPostClose(isRollback bool) modalPostCloseState {
	if w == nil || w.closed || isRollback {
		return modalPostCloseState{}
	}
	res := modalPostCloseState{
		wasPrimary: w.meta.kind != WindowKindUtility,
	}
	if w.app == nil || !w.app.canAcceptWindow() {
		return res
	}
	if w.meta.modality != WindowModalityNone && !w.effectiveHidden() && !w.hasHiddenModalAncestor() {
		if p := w.meta.parent; p != nil &&
			!p.isSelfOrAncestorClosingForModal() &&
			!p.effectiveHidden() {
			res.restoreParent = p
		}
	}
	return res
}

func (a *App) hasDeferredParentClose() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && !w.closed && w.meta.modalFlags&winModalDeferredClose != 0 {
			return true
		}
	}
	return false
}

func (w *Window) modalAncestorDepth() int {
	if w == nil || w.app == nil {
		return 0
	}
	depth := 0
	seen := make(map[*Window]struct{}, 4)
	for cur := w.meta.parent; cur != nil && !cur.closed; cur = cur.meta.parent {
		if _, dup := seen[cur]; dup {
			break
		}
		seen[cur] = struct{}{}
		depth++
	}
	return depth
}

func (a *App) pickNextDeferredParentClose() *Window {
	var best *Window
	bestDepth := -1
	for _, w := range a.windows {
		if w == nil || w.closed || w.meta.modalFlags&winModalDeferredClose == 0 {
			continue
		}
		if w.isActivelyClosingForModal() || w.hasAnyClosingDescendant() {
			continue
		}
		if d := w.modalAncestorDepth(); d > bestDepth {
			best = w
			bestDepth = d
		}
	}
	return best
}

func (a *App) closeDeferredParent(w *Window) {
	prevDeferred := w.meta.modalFlags & (winModalDeferredClose | winModalDeferredCloseOwnedApp)
	w.meta.modalFlags &^= winModalDeferredClose
	completed := false
	defer func() {
		if !completed && !w.closed && !w.isActivelyClosingForModal() {
			w.meta.modalFlags |= prevDeferred
		}
	}()
	w.Close()
	completed = true
}

func (a *App) drainDeferredParentCloses() {
	if a == nil || !a.canAcceptWindow() {
		return
	}
	for a.canAcceptWindow() {
		w := a.pickNextDeferredParentClose()
		if w == nil {
			return
		}
		a.closeDeferredParent(w)
	}
}

func (a *App) drainDeferredParentClosesSafe() {
	if a == nil || !a.canAcceptWindow() || !a.hasDeferredParentClose() {
		return
	}
	_ = callRecover(a.drainDeferredParentCloses)
	if a.canAcceptWindow() && a.hasDeferredParentClose() {
		a.scheduleModalSyncSafepoint()
	}
}

func (w *Window) clearModalTopologyOnClose() {
	if w == nil {
		return
	}
	w.meta.parent = nil
	w.meta.modalFlags = 0
	if w.app == nil {
		return
	}
	for _, c := range w.app.windows {
		if c != nil && c.meta.parent == w {
			c.meta.parent = nil
		}
	}
}

func (a *App) hasPrimaryWindow() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && !w.closed && w.meta.kind != WindowKindUtility {
			return true
		}
	}
	return false
}

func (a *App) hasOpenUtilityWindow() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && !w.closed && w.meta.kind == WindowKindUtility {
			return true
		}
	}
	return false
}

func (a *App) schedulePendingUtilityCloseIfNeeded(wasPrimary, isRollback bool) {
	if a == nil || !wasPrimary || isRollback || !a.quitOnLast || !a.canAcceptWindow() || a.hasPrimaryWindow() || !a.hasOpenUtilityWindow() {
		return
	}
	if a.modal.utilityClose == utilityCloseIdle {
		a.modal.utilityClose = utilityClosePending
	}
	a.scheduleModalSyncSafepoint()
}

func (a *App) closeRemainingUtilityWindows(wasPrimary bool) {
	if a == nil || !wasPrimary || a.modal.utilityClose == utilityCloseRunning || !a.canAcceptWindow() {
		return
	}
	if !a.quitOnLast || a.hasPrimaryWindow() {
		a.modal.utilityClose = utilityCloseIdle
		return
	}
	a.modal.utilityClose = utilityCloseRunning
	completed := false
	defer func() {
		if completed || !a.quitOnLast || !a.canAcceptWindow() || a.hasPrimaryWindow() || !a.hasOpenUtilityWindow() {
			a.modal.utilityClose = utilityCloseIdle
			return
		}
		// Interrupted by a utility OnClosed/OnUnmount panic while other utilities
		// remain and no primary window was reopened: stay pending so a safepoint
		// resumes closing the remaining utilities.
		a.modal.utilityClose = utilityClosePending
		a.scheduleModalSyncSafepoint()
	}()
	for !a.hasPrimaryWindow() && a.quitOnLast && a.canAcceptWindow() {
		closedAny := false
		for _, u := range a.postOrderWindows(a.windows) {
			if u == nil || u.closed || u.meta.kind != WindowKindUtility || u.isClosingForModal() {
				continue
			}
			if a.hasPrimaryWindow() || !a.quitOnLast || !a.canAcceptWindow() {
				completed = true
				return
			}
			u.Close()
			if u.closed || u.isActivelyClosingForModal() {
				closedAny = true
			}
		}
		if !closedAny {
			completed = true
			return
		}
	}
	completed = true
}

func (a *App) restoreModalFocusAfterClose(restoreParent *Window) {
	if a == nil || !a.canAcceptWindow() || restoreParent == nil {
		return
	}
	if restoreParent.closed || restoreParent.isSelfOrAncestorClosingForModal() || restoreParent.effectiveHidden() {
		return
	}
	if restoreParent.isModalBlocked() {
		return
	}
	restoreParent.Activate()
}

func (w *Window) collectVisibleSubtreePostOrder() []*Window {
	if !w.hasLiveModalApp() {
		return nil
	}
	visited := make(map[*Window]struct{}, len(w.app.windows))
	visited[w] = struct{}{}
	var out []*Window
	var walk func(parent *Window)
	walk = func(parent *Window) {
		for _, c := range parent.directChildren() {
			if c == nil || c.closed || c.effectiveHidden() {
				continue
			}
			if _, seen := visited[c]; seen {
				continue
			}
			visited[c] = struct{}{}
			walk(c)
			out = append(out, c)
		}
	}
	walk(w)
	return out
}

func (a *App) hasAnyPendingParentHide() bool {
	if a == nil {
		return false
	}
	for _, w := range a.windows {
		if w != nil && !w.closed && w.meta.modalFlags&winModalPendingParentHide != 0 {
			return true
		}
	}
	return false
}

// hasPendingParentHideChain reports whether w has an unbroken chain of visible
// winModalPendingParentHide ancestors reaching a hidden ancestor. Any closed
// ancestor or visible ancestor without winModalPendingParentHide acts as an
// escape firewall and terminates the chain.
func (w *Window) hasPendingParentHideChain() bool {
	if w == nil || w.closed {
		return false
	}
	slow, fast := w.meta.parent, w.meta.parent
	for slow != nil {
		if slow.closed {
			return false
		}
		if slow.effectiveHidden() {
			return true
		}
		if slow.meta.modalFlags&winModalPendingParentHide == 0 {
			return false
		}
		slow = slow.meta.parent
		if fast = advanceModalParentFast(fast); fast != nil && fast == slow {
			break
		}
	}
	return false
}

func (w *Window) isPendingParentHideTarget() bool {
	return w != nil && !w.closed && !w.effectiveHidden() &&
		w.meta.modalFlags&winModalPendingParentHide != 0 &&
		w.hasPendingParentHideChain()
}

func (w *Window) clearPendingParentHideVisibleSubtree() {
	if w == nil {
		return
	}
	w.meta.modalFlags &^= winModalPendingParentHide
	if w.closed || w.app == nil || !w.app.hasAnyPendingParentHide() {
		return
	}
	visited := make(map[*Window]struct{}, len(w.app.windows))
	visited[w] = struct{}{}
	var walk func(parent *Window)
	walk = func(parent *Window) {
		for _, c := range parent.directChildren() {
			if c == nil || c.closed || c.effectiveHidden() {
				continue
			}
			if _, seen := visited[c]; seen {
				continue
			}
			visited[c] = struct{}{}
			c.meta.modalFlags &^= winModalPendingParentHide
			walk(c)
		}
	}
	walk(w)
}

func (w *Window) collectPendingParentHideSubtreePostOrder() []*Window {
	if w == nil || w.closed || w.app == nil {
		return nil
	}
	visited := make(map[*Window]struct{}, len(w.app.windows))
	visited[w] = struct{}{}
	var out []*Window
	var walk func(parent *Window)
	walk = func(parent *Window) {
		for _, c := range parent.directChildren() {
			if c == nil || c.closed || c.effectiveHidden() ||
				c.meta.modalFlags&winModalPendingParentHide == 0 {
				continue
			}
			if _, seen := visited[c]; seen {
				continue
			}
			visited[c] = struct{}{}
			walk(c)
			out = append(out, c)
		}
	}
	walk(w)
	return out
}

func (w *Window) hasPendingParentHideSubtree() bool {
	if w == nil || w.closed || w.app == nil || !w.effectiveHidden() {
		return false
	}
	for _, c := range w.app.windows {
		if c.isPendingParentHideTarget() && c.isDescendantOf(w) {
			return true
		}
	}
	return false
}

func (w *Window) markVisibleSubtreePendingParentHide() []*Window {
	snap := w.collectVisibleSubtreePostOrder()
	for _, c := range snap {
		c.meta.modalFlags |= winModalPendingParentHide
	}
	return snap
}

func (c *Window) hideChildByParent() {
	c.ime.nativeVisDirty = true
	c.ime.pendingActivate = false
	completed := false
	c.ime.convergeDepth++
	defer func() {
		c.ime.convergeDepth--
		if c.closed || c.effectiveHidden() {
			c.meta.modalFlags &^= winModalPendingParentHide
		} else {
			c.meta.modalFlags &^= winModalHiddenByParent
			if !c.hasPendingParentHideChain() {
				c.meta.modalFlags &^= winModalPendingParentHide
			}
		}
		if completed {
			c.flushNativeLifecycle()
		} else {
			c.onConvergencePanic()
		}
	}()
	c.hide()
	if !c.closed && c.effectiveHidden() && c.app != nil &&
		(c.meta.modality != WindowModalityNone || c.app.hasActiveFilePanelForParent(c)) {
		c.app.syncModalState()
	}
	completed = true
}

func hidePendingDescendantTreeWithGuard(stillHidden func() bool, root *Window) {
	for range maxIMELifecycleConvergeItr {
		if !stillHidden() || !root.isPendingParentHideTarget() {
			return
		}
		pending := root.collectPendingParentHideSubtreePostOrder()
		if len(pending) == 0 {
			root.meta.modalFlags |= winModalHiddenByParent
			root.hideChildByParent()
			return
		}
		for _, d := range pending {
			if !stillHidden() {
				return
			}
			if !d.isPendingParentHideTarget() {
				continue
			}
			hidePendingDescendantTreeWithGuard(stillHidden, d)
		}
	}
}

func (w *Window) hidePendingChildAtSafepoint() {
	hidePendingDescendantTreeWithGuard(w.hasPendingParentHideChain, w)
}

func (w *Window) drainPendingParentHideSubtree() {
	if !w.hasLiveModalApp() || !w.effectiveHidden() {
		return
	}
	stillHidden := func() bool { return !w.closed && w.effectiveHidden() }
	for _, c := range w.app.postOrderWindows(w.app.windows) {
		if !stillHidden() {
			return
		}
		if !c.isPendingParentHideTarget() || !c.isDescendantOf(w) {
			continue
		}
		hidePendingDescendantTreeWithGuard(stillHidden, c)
	}
}

func (w *Window) hideSubtreeByParent() {
	snap := w.markVisibleSubtreePendingParentHide()
	if len(snap) == 0 {
		return
	}
	defer func() {
		if w.closed || !w.effectiveHidden() {
			w.clearPendingParentHideVisibleSubtree()
		}
	}()
	stillHidden := func() bool { return !w.closed && w.effectiveHidden() }
	for _, c := range snap {
		if !stillHidden() {
			return
		}
		if !c.isPendingParentHideTarget() {
			continue
		}
		hidePendingDescendantTreeWithGuard(stillHidden, c)
	}
}

func (w *Window) hasReachableChildHiddenByParent() bool {
	if !w.isLiveVisibleModalWindow() || w.app == nil {
		return false
	}
	visited := make(map[*Window]struct{}, len(w.app.windows))
	visited[w] = struct{}{}
	var walk func(parent *Window) bool
	walk = func(parent *Window) bool {
		for _, c := range parent.directChildren() {
			if c == nil || c.closed {
				continue
			}
			if _, seen := visited[c]; seen {
				continue
			}
			visited[c] = struct{}{}
			if c.effectiveHidden() {
				if c.meta.modalFlags&winModalHiddenByParent != 0 {
					return true
				}
				continue
			}
			if walk(c) {
				return true
			}
		}
		return false
	}
	return walk(w)
}

func (c *Window) showChildHiddenByParent() {
	completed := false
	c.ime.convergeDepth++
	defer func() {
		c.ime.convergeDepth--
		if !completed {
			c.onConvergencePanic()
			return
		}
		if c.ime.convergeDepth == 0 {
			if c.closed || c.effectiveHidden() || c.ime.pendingActivate {
				c.flushNativeLifecycle()
			} else {
				c.ime.nativeVisDirty = false
			}
		}
	}()
	c.meta.modalFlags &^= winModalHiddenByParent
	c.show()
	completed = true
}

func (w *Window) showSubtreeHiddenByParent(restored *[]*Window, seen map[*Window]struct{}) {
	if !w.isLiveVisibleModalWindow() {
		return
	}
	for _, c := range w.directChildren() {
		if w.closed || w.effectiveHidden() {
			return
		}
		if c == nil || c.closed {
			continue
		}
		if c.effectiveHidden() {
			if c.meta.modalFlags&winModalHiddenByParent == 0 {
				continue
			}
			c.showChildHiddenByParent()
			if c.closed || c.effectiveHidden() {
				continue
			}
			if _, dup := seen[c]; !dup {
				seen[c] = struct{}{}
				*restored = append(*restored, c)
			}
		}
		if w.closed || w.effectiveHidden() {
			return
		}
		c.showSubtreeHiddenByParent(restored, seen)
	}
}

func (w *Window) convergeHiddenByParentSubtree() []*Window {
	if !w.isLiveVisibleModalWindow() {
		return nil
	}
	var restored []*Window
	seen := make(map[*Window]struct{})
	for range maxIMELifecycleConvergeItr {
		if w.closed || w.effectiveHidden() {
			break
		}
		before := len(restored)
		w.showSubtreeHiddenByParent(&restored, seen)
		if w.app != nil {
			w.app.syncModalState()
		}
		if w.closed || w.effectiveHidden() || !w.hasReachableChildHiddenByParent() {
			break
		}
		if len(restored) == before {
			break
		}
	}
	return restored
}

func shouldPresentRestoredChild(c *Window, cur modalBlockState) bool {
	return c.isLiveVisibleModalWindow() && !(cur.blocked() && c == cur.blocker)
}

func (w *Window) presentActivatedSubtree(needRevealSelf bool, restored []*Window) {
	if !w.isLiveVisibleModalWindow() {
		return
	}
	revealSelfIfBlocked := func(st modalBlockState) bool {
		if !st.blocked() || !needRevealSelf {
			return true
		}
		needRevealSelf = false
		w.dispatchNativeShowWithoutActivating()
		return !w.closed && !w.effectiveHidden()
	}
	if !revealSelfIfBlocked(w.modalBlock()) {
		return
	}
	for _, c := range restored {
		if w.closed || w.effectiveHidden() {
			return
		}
		cur := w.modalBlock()
		if !revealSelfIfBlocked(cur) {
			return
		}
		cur = w.modalBlock()
		if !shouldPresentRestoredChild(c, cur) {
			continue
		}
		if c.needsNativeVisibilitySync() {
			c.dispatchNativeShowWithoutActivating()
		}
	}
	if w.closed || w.effectiveHidden() {
		return
	}
	cur := w.modalBlock()
	if cur.blocked() {
		if !revealSelfIfBlocked(cur) {
			return
		}
		cur = w.modalBlock()
		if cur.blocked() {
			w.focusModalBlocker(cur)
			return
		}
	}
	_, permit := w.admitWindowOutbound()
	switch permit {
	case outboundNative:
		w.dispatchNativeActivate()
	case outboundHeadless:
		if !w.isHiddenTarget() {
			w.setActive(true)
		}
	case outboundDenied:
	}
}

func (w *Window) presentRestoredSubtreeOnly(restored []*Window) {
	if !w.isLiveVisibleModalWindow() {
		return
	}
	for _, c := range restored {
		if w.closed || w.effectiveHidden() {
			return
		}
		cur := w.modalBlock()
		if !shouldPresentRestoredChild(c, cur) {
			continue
		}
		if c.needsNativeVisibilitySync() {
			c.dispatchNativeShowWithoutActivating()
		}
	}
	if w.closed || w.effectiveHidden() {
		return
	}
	if cur := w.modalBlock(); cur.blocked() && cur.blocker != nil && slices.Contains(restored, cur.blocker) {
		w.focusModalBlocker(cur)
	}
}
