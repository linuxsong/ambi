//go:build windows

package win32

import (
	"errors"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

var _ platform.ModalWindow = (*window)(nil)

func validateWindowParent(p *plat, parent platform.Window) (*window, error) {
	if parent == nil {
		return nil, nil
	}
	pw, ok := parent.(*window)
	if !ok || pw == nil || pw.p != p || pw.closed || pw.destroyed || pw.hwnd == 0 || pw.panel != nil {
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
	if w == nil || w.closed || w.destroyed || w.panel != nil || w.modalBlocked == blocked {
		return
	}
	w.modalBlocked = blocked
	w.syncModalEnabled()
}

func (w *window) syncModalEnabled() {
	if w == nil || w.closed || w.destroyed || w.hwnd == 0 || w.panel != nil {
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
	if w == nil || w.closed || w.destroyed {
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

func (w *window) deepestVisibleWindowModalChild(depth int) *window {
	if w == nil || depth >= 1024 {
		return nil
	}
	for i := len(w.children) - 1; i >= 0; i-- {
		c := w.children[i]
		if c == nil || c == w || c.closed || c.destroyed || c.hidden || c.modality != platform.WindowModalityWindow {
			continue
		}
		if leaf := c.deepestVisibleWindowModalChild(depth + 1); leaf != nil {
			return leaf
		}
		return c
	}
	return nil
}

func (w *window) modalBounceTarget() *window {
	if w == nil || w.p == nil {
		return nil
	}
	for i := len(w.p.order) - 1; i >= 0; i-- {
		c := w.p.order[i]
		if c == nil || c.closed || c.destroyed || c.hidden || c.modality != platform.WindowModalityApplication {
			continue
		}
		if leaf := c.deepestVisibleWindowModalChild(0); leaf != nil && !leaf.modalBlocked {
			return leaf
		}
		if !c.modalBlocked {
			return c
		}
	}
	return w.deepestVisibleWindowModalChild(0)
}

func (w *window) bounceModalClick() {
	if w == nil || w.closed || w.destroyed || !w.modalBlocked {
		return
	}
	if w.p != nil && w.p.dialog != 0 {
		return
	}
	target := w.modalBounceTarget()
	if target == nil || target.closed || target.destroyed || target.hidden {
		w.ModalAttention()
		return
	}
	target.Activate()
	if !target.closed && !target.destroyed && !target.hidden {
		target.ModalAttention()
	}
}

func (w *window) restoreMinimizedModalAncestors() {
	if w == nil || w.restoringAncestors || w.modality != platform.WindowModalityWindow {
		return
	}
	w.restoringAncestors = true
	defer func() { w.restoringAncestors = false }()

	var chain []*window
	for p, steps := w.parent, 0; p != nil && steps < 1024; p, steps = p.parent, steps+1 {
		if !p.closed && !p.destroyed {
			chain = append(chain, p)
		}
		if p.modality != platform.WindowModalityWindow {
			break
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		anc := chain[i]
		if anc.closed || anc.destroyed || anc.hidden || anc.hwnd == 0 {
			continue
		}
		if call(procIsIconic, anc.hwnd) != 0 {
			call(procShowWindow, anc.hwnd, swRestore)
			if anc.geomPhase.isFullScreen() && !anc.closed && !anc.hidden {
				anc.syncFullScreenBounds()
			}
		}
	}
}

// restoreOwnerFocusBeforeHide transfers active/foreground ownership back to an
// enabled, visible parent window before Close hides the child HWND so Windows
// does not demote the parent behind unrelated windows in the meantime.
func (w *window) restoreOwnerFocusBeforeHide(parent *window) {
	if w == nil || w.p == nil || parent == nil || w.hwnd == 0 {
		return
	}
	if w.p.shuttingDown || w.p.quit.Load() {
		return
	}
	if parent.closed || parent.destroyed || parent.hidden || parent.hwnd == 0 || parent.panel != nil {
		return
	}
	if call(procIsWindowVisible, parent.hwnd) == 0 || call(procIsIconic, parent.hwnd) != 0 || call(procIsWindowEnabled, parent.hwnd) == 0 {
		return
	}
	fg := call(procGetForegroundWindow)
	act := call(procGetActiveWindow)
	if fg != w.hwnd && act != w.hwnd && !w.focused {
		return
	}
	call(procSetActiveWindow, parent.hwnd)
	call(procSetForegroundWindow, parent.hwnd)
}

func (w *window) parentCenterMonitorAndAnchor() (win32Display, rect, bool, bool) {
	p := w.parent
	if p == nil || p.closed || p.destroyed || p.hwnd == 0 {
		return win32Display{}, rect{}, false, false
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
		dpi = p.dpi
	}
	if dpi == 0 {
		dpi = w.dpi
	}
	if dpi == 0 {
		dpi = 96
	}
	mon := win32Display{
		device:  windows.UTF16ToString(mi.device[:]),
		primary: mi.flags&monitorInfoFPrimary != 0,
		bounds:  mi.monitor,
		work:    mi.work,
		dpi:     dpi,
	}
	var anchor rect
	var hasAnchor bool
	if call(procIsWindowVisible, p.hwnd) != 0 && call(procIsIconic, p.hwnd) == 0 {
		var pr rect
		if call(procGetWindowRect, p.hwnd, uintptr(unsafe.Pointer(&pr))) != 0 && pr.width() > 0 && pr.height() > 0 {
			anchor, hasAnchor = pr, true
		}
	} else if !p.hidden {
		wp := windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))}
		if call(procGetWindowPlacement, p.hwnd, uintptr(unsafe.Pointer(&wp))) != 0 &&
			wp.normalPosition.width() > 0 && wp.normalPosition.height() > 0 {
			anchor = win32WorkspaceToScreen(wp.normalPosition, mon.bounds, mon.work)
			hasAnchor = true
		}
	}
	return mon, anchor, hasAnchor, true
}
