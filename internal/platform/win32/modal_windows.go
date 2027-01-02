//go:build windows

package win32

import (
	"errors"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var (
	_ platform.ModalWindow             = (*window)(nil)
	_ platform.NonActivatingShowWindow = (*window)(nil)
)

func (w *window) isLive() bool {
	return w != nil && !w.closed && !w.destroyed
}

func (w *window) isLiveVisible() bool {
	return w.isLive() && !w.hidden
}

func (w *window) isLiveRegular() bool {
	return w.isLive() && w.panel == nil
}

func validateWindowParent(p *plat, parent platform.Window) (*window, error) {
	if parent == nil {
		return nil, nil
	}
	pw, ok := parent.(*window)
	if !ok || !pw.isLiveRegular() || pw.p != p || pw.hwnd == 0 {
		return nil, errors.New("win32: invalid or closed parent window")
	}
	return pw, nil
}

func validateWindowCreationOptions(p *plat, opts platform.WindowOptions) (*window, error) {
	if opts.Kind > platform.WindowKindUtility {
		return nil, errors.New("win32: invalid window kind")
	}
	if opts.Modal > platform.WindowModalityApplication {
		return nil, errors.New("win32: invalid window modality")
	}
	parent, err := validateWindowParent(p, opts.Parent)
	if err != nil {
		return nil, err
	}
	if opts.Modal == platform.WindowModalityWindow && parent == nil {
		return nil, errors.New("win32: WindowModalityWindow requires a non-nil Parent")
	}
	return parent, nil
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

func (w *window) attachToParentModel(parent *window) {
	if w == nil || parent == nil || parent == w || parent.isDescendantOf(w) {
		return
	}
	w.parent = parent
	parent.children = append(parent.children, w)
}

func (w *window) detachTreeOnClose() {
	if w == nil {
		return
	}
	for _, c := range slices.Clone(w.children) {
		if c != nil && c.parent == w {
			c.parent = nil
		}
	}
	clear(w.children)
	w.children = nil

	if p := w.parent; p != nil {
		w.parent = nil
		p.children = slices.DeleteFunc(p.children, func(c *window) bool { return c == w })
		if p.destroyPending && !p.destroyed && !p.destroying && p.p != nil && !p.p.shuttingDown {
			p.p.scheduleDestroyFlush()
		}
	}
}

func (w *window) hasClosingChildPendingDestroy() bool {
	return w.hasClosingChildPendingDestroyDepth(0)
}

func (w *window) hasClosingChildPendingDestroyDepth(depth int) bool {
	if w == nil || depth >= 1024 {
		return false
	}
	for _, c := range w.children {
		if c == nil || c == w {
			continue
		}
		if (c.closed && !c.destroyed) || c.destroyHolds.Load() != 0 || c.hasClosingChildPendingDestroyDepth(depth+1) {
			return true
		}
	}
	return false
}

// postOrderWin32Windows orders windows with children before parents so callers
// such as shutdown can close descendants cleanly without relying on Win32's
// native owner cascade destroying an unclosed or GPU-held child out of order.
func postOrderWin32Windows(order []*window) []*window {
	if len(order) <= 1 {
		return slices.Clone(order)
	}
	out := make([]*window, 0, len(order))
	visited := make(map[*window]uint8, len(order)) // 1=visiting, 2=done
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

// SetModalBlocked implements platform.ModalWindow.
func (w *window) SetModalBlocked(blocked bool) {
	if !w.isLiveRegular() || w.modalBlocked == blocked {
		return
	}
	prevBlocked := w.modalBlocked
	w.modalBlocked = blocked
	done := false
	defer func() {
		// Roll back local dedup state on callback panic so core's retry reliably
		// replays unfinished pointer-cancel / EnableWindow / deferred-state effects.
		if !done && w.isLiveRegular() && w.modalBlocked == blocked {
			w.modalBlocked = prevBlocked
		}
	}()
	if blocked {
		w.cancelAllPointers(false)
		if !w.isLiveRegular() || !w.modalBlocked {
			done = true
			return
		}
		if w.p != nil && w.p.menuWindow == w {
			call(procEndMenu)
		}
	}
	w.syncModalEnabled()
	w.syncAccessibilityWindowState()
	if !blocked && w.isLiveVisible() && !w.effectiveModalBlocked() &&
		w.hasPendingInitialState() && w.p != nil {
		w.p.Post(w.applyPendingInitialStateIfSafe)
	}
	done = true
}

func (w *window) hasPendingInitialState() bool {
	return w != nil && (w.geomPhase == win32PhasePendingMaximized || w.geomPhase == win32PhasePendingFullScreen)
}

func (w *window) canApplyPendingInitialStateNow() bool {
	return !w.effectiveModalBlocked() && (w.p == nil || w.p.higherPriorityModalBlockerFor(w) == nil)
}

func (w *window) applyPendingInitialStateIfSafe() {
	if !w.isLiveVisible() || w.hwnd == 0 || !w.canApplyPendingInitialStateNow() || !w.hasPendingInitialState() {
		return
	}
	isFg := call(procGetForegroundWindow) == w.hwnd
	iconic := call(procIsIconic, w.hwnd) != 0
	if !win32ShouldApplyDeferredInitialState(w.geomPhase, isFg, w.canMaximize(), iconic, w.inSizeMove) {
		return
	}
	w.applyPendingInitialState()
	if w.isLiveVisible() {
		w.refreshPlacement()
	}
}

func (w *window) effectiveModalBlocked() bool {
	return w.modalBlocked || w.ownsDialogOwner()
}

func (w *window) syncModalEnabled() {
	if !w.isLiveRegular() || w.hwnd == 0 {
		return
	}
	// While COM IModalWindow.Show owns an active file dialog on w.hwnd, it
	// manages owner enablement itself and restores enabled+foreground state before
	// destroying its dialog HWND; modifying EnableWindow underneath it breaks that.
	if w.p != nil && w.p.dialog != 0 && w.p.dialogOwner == w.hwnd {
		return
	}
	wantEnabled := !w.modalBlocked
	currentlyEnabled := call(procIsWindowEnabled, w.hwnd) != 0
	if currentlyEnabled == wantEnabled {
		return
	}
	var enable uintptr
	if wantEnabled {
		enable = 1
	}
	call(procEnableWindow, w.hwnd, enable)
}

// ModalAttention implements platform.ModalWindow.
func (w *window) ModalAttention() {
	if !w.isLive() {
		return
	}
	call(procMessageBeep, mbOK)
	if w.hidden || w.hwnd == 0 || call(procIsWindowVisible, w.hwnd) == 0 {
		return
	}
	fi := flashWInfo{
		size:  uint32(unsafe.Sizeof(flashWInfo{})),
		hwnd:  w.hwnd,
		flags: flashwCaption,
		count: 2,
	}
	call(procFlashWindowEx, uintptr(unsafe.Pointer(&fi)))
}

// ownsDialogOwner reports whether w or one of its descendants owns the active
// native COM file dialog.
func (w *window) ownsDialogOwner() bool {
	if w == nil || w.p == nil || w.p.dialog == 0 || w.p.dialogOwner == 0 {
		return false
	}
	if w.p.dialogOwner == w.hwnd {
		return true
	}
	owner := w.p.windows[w.p.dialogOwner]
	if owner == nil {
		owner = w.p.pendingDestroyWindow(w.p.dialogOwner)
	}
	return owner != nil && owner.isDescendantOf(w)
}

func (p *plat) activeAppModal(exclude *window) *window {
	if p == nil {
		return nil
	}
	for _, c := range slices.Backward(p.order) {
		if c != exclude && c.isLiveVisible() && c.modality == platform.WindowModalityApplication && !c.hasHiddenModalAncestor() {
			return c
		}
	}
	return nil
}

func (p *plat) higherPriorityModalBlockerFor(w *window) *window {
	if p == nil || w == nil {
		return nil
	}
	mApp := p.activeAppModal(nil)
	if mApp != nil && !w.isSelfOrDescendantOf(mApp) {
		return p.topmostModalTarget(mApp, w)
	}
	return nil
}

func (w *window) directModalBlocker(exclude *window) *window {
	if w == nil || w.p == nil {
		return nil
	}
	for _, cand := range slices.Backward(w.p.order) {
		if cand == w || cand == exclude || !cand.isLiveVisible() {
			continue
		}
		if cand.modality != platform.WindowModalityWindow || cand.hasHiddenModalAncestor() {
			continue
		}
		if cand.isDescendantOf(w) {
			return cand
		}
	}
	return nil
}

func (p *plat) topmostModalTarget(root, exclude *window) *window {
	cur := root
	for range 1024 {
		next := cur.directModalBlocker(exclude)
		if next == nil || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func (w *window) modalBounceTargetExcluding(exclude *window) *window {
	if w == nil || w.p == nil {
		return nil
	}
	if appModal := w.p.activeAppModal(exclude); appModal != nil && !w.isSelfOrDescendantOf(appModal) {
		return w.p.topmostModalTarget(appModal, exclude)
	}
	if b := w.directModalBlocker(exclude); b != nil {
		return w.p.topmostModalTarget(b, exclude)
	}
	return nil
}

func (w *window) modalBounceTarget() *window {
	return w.modalBounceTargetExcluding(nil)
}

func (w *window) bounceModalClick() {
	if !w.isLive() || !w.modalBlocked || w.ownsDialogOwner() {
		return
	}
	target := w.modalBounceTarget()
	if !target.isLiveVisible() {
		w.ModalAttention()
		return
	}
	target.Activate()
	if target.isLiveVisible() {
		target.ModalAttention()
	}
}

// restoreMinimizedOwners walks up the owner chain and restores any visible
// minimized ancestor from top down, without revealing programmatically hidden
// windows.
func (w *window) restoreMinimizedOwners() {
	if w == nil || w.restoringAncestors || w.parent == nil {
		return
	}
	w.restoringAncestors = true
	defer func() { w.restoringAncestors = false }()

	var chain []*window
	for p, steps := w.parent, 0; p != nil && steps < 1024; p, steps = p.parent, steps+1 {
		if p.isLive() {
			chain = append(chain, p)
		}
	}
	for _, anc := range slices.Backward(chain) {
		if !anc.isLiveVisible() || anc.hwnd == 0 {
			continue
		}
		if call(procIsIconic, anc.hwnd) != 0 {
			call(procShowWindow, anc.hwnd, swRestore)
			if anc.geomPhase.isFullScreen() && anc.isLiveVisible() {
				anc.syncFullScreenBounds()
			}
		}
	}
}

func (w *window) canReceiveOwnerFocus() bool {
	return w.isLiveVisible() && w.hwnd != 0 && w.panel == nil &&
		call(procIsWindowVisible, w.hwnd) != 0 &&
		call(procIsIconic, w.hwnd) == 0 &&
		call(procIsWindowEnabled, w.hwnd) != 0
}

func (w *window) ownerFocusHandoffTarget(parent *window) *window {
	if parent == nil {
		return nil
	}
	if parent.isLiveVisible() && parent.hwnd != 0 && call(procIsWindowEnabled, parent.hwnd) == 0 {
		if sibling := parent.modalBounceTargetExcluding(w); sibling != nil && sibling != w && sibling.canReceiveOwnerFocus() {
			return sibling
		}
	}
	for anc, steps := parent, 0; anc != nil && steps < 1024; anc, steps = anc.parent, steps+1 {
		if anc != w && anc.canReceiveOwnerFocus() {
			return anc
		}
	}
	return nil
}

// restoreOwnerFocusBeforeHide transfers active/foreground ownership back to an
// enabled, visible sibling modal or ancestor before Close or Hide hides the
// child HWND so Windows does not demote the application behind unrelated
// windows in the meantime.
func (w *window) restoreOwnerFocusBeforeHide(parent *window) {
	if w == nil || w.p == nil || parent == nil || w.hwnd == 0 {
		return
	}
	if w.p.shuttingDown || w.p.quit.Load() {
		return
	}
	fg := call(procGetForegroundWindow)
	act := call(procGetActiveWindow)
	if fg != w.hwnd && act != w.hwnd && !w.focused {
		return
	}
	target := w.ownerFocusHandoffTarget(parent)
	if target == nil {
		return
	}
	call(procSetActiveWindow, target.hwnd)
	if target.isLiveVisible() && target.hwnd != 0 && call(procGetForegroundWindow) != target.hwnd {
		call(procSetForegroundWindow, target.hwnd)
	}
}

func (w *window) parentCenterMonitorAndAnchor(displays []win32Display) (win32Display, rect, bool, bool) {
	p := w.parent
	if !p.isLive() || p.hwnd == 0 {
		return win32Display{}, rect{}, false, false
	}
	fallbackDPI := p.dpi
	if fallbackDPI == 0 {
		fallbackDPI = w.dpi
	}
	if fallbackDPI == 0 {
		fallbackDPI = 96
	}
	visibleUnminimized := call(procIsWindowVisible, p.hwnd) != 0 && call(procIsIconic, p.hwnd) == 0
	if !visibleUnminimized && !p.hidden {
		wp := windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))}
		if call(procGetWindowPlacement, p.hwnd, uintptr(unsafe.Pointer(&wp))) != 0 {
			if len(displays) == 0 {
				displays = queryWin32Displays()
			}
			if mon, anchor, ok := win32ParentPlacementTarget(wp.normalPosition, displays, fallbackDPI); ok {
				return mon, anchor, true, true
			}
		}
	}
	hmon := call(procMonitorFromWindow, p.hwnd, monitorNearest)
	if hmon == 0 {
		return win32Display{}, rect{}, false, false
	}
	mi := monitorInfoExW{size: uint32(unsafe.Sizeof(monitorInfoExW{}))}
	if call(procGetMonitorInfoW, hmon, uintptr(unsafe.Pointer(&mi))) == 0 {
		return win32Display{}, rect{}, false, false
	}
	dpi := monitorEffectiveDPI(hmon)
	if dpi == 0 {
		dpi = fallbackDPI
	}
	mon := win32Display{
		device:  windows.UTF16ToString(mi.device[:]),
		primary: mi.flags&monitorInfoFPrimary != 0,
		bounds:  mi.monitor,
		work:    mi.work,
		dpi:     dpi,
	}
	if visibleUnminimized {
		var pr rect
		if call(procGetWindowRect, p.hwnd, uintptr(unsafe.Pointer(&pr))) != 0 && pr.width() > 0 && pr.height() > 0 {
			return mon, pr, true, true
		}
	}
	return mon, rect{}, false, true
}
