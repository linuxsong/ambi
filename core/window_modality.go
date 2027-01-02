package core

import (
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

type windowModalFlags uint8

const (
	winModalPlatScopeLo        windowModalFlags = 1 << iota // bit 0: 4-state platform ModalBlockScope low bit
	winModalPlatScopeHi                                     // bit 1: 4-state platform ModalBlockScope high bit
	winModalBlocked                                         // bit 2: local interrupt edge
	winModalHiddenByParent                                  // bit 3: hidden via parent Hide() or born under hidden parent
	winModalRequestingClose                                 // bit 4: reentrancy guard during OnCloseRequest query ONLY
	winModalClosingTree                                     // bit 5: committing subtree close guard
	winModalUnblockingForClose                              // bit 6: exited modal graph V right before native destroy
)

const maxModalTreeDepth = 1024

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
		a.modalCandidateCount++
	}
}

func (w *Window) directChildren() []*Window {
	if w == nil || w.closed || w.app == nil {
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

// isClosingForModal reports whether w is already closed or committing close,
// refusing new child windows, new file panels, and modal focus capture.
// It intentionally excludes winModalRequestingClose so OnCloseRequest handlers
// may open a child confirmation modal.
func (w *Window) isClosingForModal() bool {
	return w == nil || w.closed ||
		w.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 ||
		(w.host != nil && w.host.state >= realWinClosing)
}

// isExcludedFromModalGraph reports whether w has exited the modal graph V.
// It intentionally excludes winModalClosingTree so an active subtree close
// keeps modal blocking coherent until the window explicitly unblocks for close.
func (w *Window) isExcludedFromModalGraph() bool {
	return w == nil || w.closed ||
		w.meta.modalFlags&winModalUnblockingForClose != 0 ||
		(w.host != nil && w.host.state >= realWinClosing)
}

func (w *Window) isDescendantOf(ancestor *Window) bool {
	if w == nil || ancestor == nil || w == ancestor {
		return false
	}
	for cur, steps := w.meta.parent, 0; cur != nil && steps < maxModalTreeDepth; cur, steps = cur.meta.parent, steps+1 {
		if cur == ancestor {
			return true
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
	for p, steps := w.meta.parent, 0; p != nil && steps < maxModalTreeDepth; p, steps = p.meta.parent, steps+1 {
		if p.effectiveHidden() {
			return true
		}
		if p.meta.modality != WindowModalityWindow {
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
	if a == nil || a.modalCandidateCount == 0 {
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
	if a == nil || w == nil || a.modalCandidateCount == 0 {
		return nil
	}
	for _, cand := range slices.Backward(a.windows) {
		if cand.isActiveWindowModalDescendantOf(w) {
			return cand
		}
	}
	return nil
}

func (a *App) topmostModalTarget(root *Window) *Window {
	cur := root
	for range maxModalTreeDepth {
		next := a.directWindowModalChild(cur)
		if next == nil || next == cur {
			return cur
		}
		cur = next
	}
	return cur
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
	for cur, steps := src, 0; cur != nil && steps < maxModalTreeDepth; cur, steps = cur.meta.parent, steps+1 {
		if cur.meta.modality != WindowModalityWindow || cur.meta.kind == WindowKindUtility {
			return false
		}
		if cur.meta.parent == w {
			return true
		}
	}
	return false
}

func (w *Window) scanFilePanelBlock(st *modalBlockState) {
	for _, fp := range w.app.filePanels {
		if fp == nil || fp.state == filePanelClosed {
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

func (w *Window) modalBlock() modalBlockState {
	if w == nil || w.app == nil || w.isExcludedFromModalGraph() {
		return modalBlockState{}
	}
	a := w.app
	if a.modalCandidateCount == 0 && len(a.filePanels) == 0 {
		return modalBlockState{}
	}
	var st modalBlockState
	w.scanFilePanelBlock(&st)
	if mApp := a.activeAppModal(); mApp != nil && !w.isSelfOrDescendantOf(mApp) {
		st.blocker = a.topmostModalTarget(mApp)
		st.appExternalBlock = true
		return st
	}
	if a.modalCandidateCount == 0 {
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

func (w *Window) isModalBlocked() bool {
	return w.modalBlock().blocked()
}
