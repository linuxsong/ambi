//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.ModalWindow = (*window)(nil)

func validateWindowCreationOptions(p *plat, opts platform.WindowOptions) (*window, error) {
	if opts.Kind > platform.WindowKindUtility {
		return nil, errors.New("x11: invalid window kind")
	}
	if opts.Modal > platform.WindowModalityApplication {
		return nil, errors.New("x11: invalid window modality")
	}
	var parent *window
	if opts.Parent != nil {
		pw, ok := opts.Parent.(*window)
		if !ok || pw == nil || pw.p != p || pw.closed || pw.destroyed || pw.id == 0 || pw.panel != nil {
			return nil, errors.New("x11: invalid or closed parent window")
		}
		parent = pw
	}
	if opts.Modal == platform.WindowModalityWindow && parent == nil {
		return nil, errors.New("x11: WindowModalityWindow requires a non-nil Parent")
	}
	return parent, nil
}

func (w *window) attachToParentModel(parent *window) {
	w.parent = parent
	if parent != nil && !slices.Contains(parent.children, w) {
		parent.children = append(parent.children, w)
	}
}

func (w *window) detachTreeOnClose() {
	if w.parent != nil {
		w.parent.children = slices.DeleteFunc(w.parent.children, func(c *window) bool { return c == w })
		w.parent = nil
	}
	if len(w.children) == 0 {
		return
	}
	p := w.p
	skipNative := p == nil || p.x == nil || p.x.deleteProperty == nil || p.skipNativeCleanup()
	for _, child := range w.children {
		if child == nil {
			continue
		}
		child.parent = nil
		if !skipNative && !child.closed && !child.destroyed && child.id != 0 {
			p.x.deleteProperty(p.dpy, child.id, xaWMTransientFor)
		}
	}
	w.children = nil
}

func (w *window) applyWindowRoleHints() {
	if w.closed || w.destroyed || w.panel != nil || w.id == 0 {
		return
	}
	p := w.p
	if p == nil || p.x == nil {
		return
	}
	if w.parent != nil && !w.parent.closed && !w.parent.destroyed && w.parent.id != 0 && p.x.setTransientForHint != nil {
		p.x.setTransientForHint(p.dpy, w.id, w.parent.id)
	}
	if p.atoms.netWMWindowType != 0 && p.x.changeProperty != nil {
		var wtype uint64
		switch w.kind {
		case platform.WindowKindDialog:
			wtype = p.atoms.netWMWindowTypeDialog
		case platform.WindowKindUtility:
			wtype = p.atoms.netWMWindowTypeUtility
		}
		if wtype != 0 {
			p.x.changeProperty(p.dpy, w.id, p.atoms.netWMWindowType, xaAtom,
				32, propModeReplace, (*byte)(unsafe.Pointer(&wtype)), 1)
		}
	}
	states := w.desiredStaticWMStates()
	if len(states) > 0 && p.atoms.netWMState != 0 && p.x.changeProperty != nil {
		p.x.changeProperty(p.dpy, w.id, p.atoms.netWMState, xaAtom,
			32, propModeReplace, (*byte)(unsafe.Pointer(&states[0])), int32(len(states)))
	}
}

func (w *window) desiredStaticWMStates() []uint64 {
	atoms := &w.p.atoms
	var states []uint64
	if w.modality != platform.WindowModalityNone && atoms.netWMStateModal != 0 {
		states = append(states, atoms.netWMStateModal)
	}
	switch w.kind {
	case platform.WindowKindUtility:
		if atoms.netWMStateSkipTaskbar != 0 {
			states = append(states, atoms.netWMStateSkipTaskbar)
		}
		if atoms.netWMStateSkipPager != 0 {
			states = append(states, atoms.netWMStateSkipPager)
		}
	case platform.WindowKindDialog:
		if w.parent != nil && atoms.netWMStateSkipTaskbar != 0 {
			states = append(states, atoms.netWMStateSkipTaskbar)
		}
	}
	return states
}

func (w *window) canAnchorChildCenter() bool {
	return !w.closed && !w.destroyed && !w.hidden && w.panel == nil &&
		w.state != platform.WindowStateMinimized && !w.observed.wmHidden && !w.observed.icccmIconic &&
		w.currentSize.w > 0 && w.currentSize.h > 0
}

func (w *window) parentCenterAnchor() (x11Rect, bool) {
	parent := w.parent
	if parent == nil || !parent.canAnchorChildCenter() {
		return x11Rect{}, false
	}
	var po x11Point
	if parent.isMapped() {
		var ok bool
		po, ok = parent.outerOrigin()
		if !ok {
			return x11Rect{}, false
		}
	} else if parent.mapping.phase == x11MapMapping && parent.placement.hintActive {
		po = x11Point{x: parent.placement.hintX, y: parent.placement.hintY}
	} else {
		return x11Rect{}, false
	}
	pExt, ok := parent.frameExtents()
	if !ok && parent.decoration == nil && parent.placement.saved != "" {
		if saved, valid := decodeX11Placement(parent.placement.saved); valid {
			pExt = saved.frame
		}
	}
	return x11Rect{
		x:      po.x,
		y:      po.y,
		width:  int32(parent.currentSize.w) + int32(pExt.Left+pExt.Right),
		height: int32(parent.currentSize.h) + int32(pExt.Top+pExt.Bottom),
	}, true
}

func (w *window) centerOverParentBeforeMap(frame platform.FrameInsets) (x11Rect, bool) {
	if w.p == nil || w.p.x == nil {
		return x11Rect{}, false
	}
	parentOuter, ok := w.parentCenterAnchor()
	if !ok {
		return x11Rect{}, false
	}
	displays := w.p.queryDisplays()
	var work x11Rect
	if len(displays) > 0 {
		work = displays[x11PickBestDisplayIndex(parentOuter, displays)].work
	}
	outerW := w.currentSize.w + uint32(frame.Left+frame.Right)
	outerH := w.currentSize.h + uint32(frame.Top+frame.Bottom)
	pos := x11CenterFrameOverParent(parentOuter, work, outerW, outerH)
	if pos.x >= -32768 && pos.x <= 32767 && pos.y >= -32768 && pos.y <= 32767 {
		w.placement.hintActive = true
		w.placement.hintX, w.placement.hintY = pos.x, pos.y
		if w.p.x.moveWindow != nil {
			w.p.x.moveWindow(w.p.dpy, w.id, pos.x, pos.y)
		}
	}
	return work, true
}

func (w *window) fallbackFocusIfUnmanaged() {
	p := w.p
	if p == nil || p.x == nil || p.x.setInputFocus == nil || p.x.getWindowAttributes == nil ||
		p.x.queryTree == nil || p.x.getWindowProperty == nil || p.atoms.netWMSupport == 0 {
		return
	}
	if len(p.windowManagerSupport()) != 0 {
		return
	}
	var attrs xWindowAttributes
	if p.x.getWindowAttributes(p.dpy, w.id, &attrs) != 0 && attrs.MapState == isViewableState {
		p.x.setInputFocus(p.dpy, w.id, revertToPointerRoot, xCurrentTime)
		if p.x.flush != nil {
			p.x.flush(p.dpy)
		}
	}
}

// SetModalBlocked implements platform.ModalWindow.
func (w *window) SetModalBlocked(blocked bool) {
	if w.closed || w.panel != nil || w.modalBlocked == blocked {
		return
	}
	w.modalBlocked = blocked
	if blocked {
		w.resetPointerButtons()
		if d := w.decoration; d != nil {
			if d.moveResize {
				d.moveResize = false
				w.sendWindowManagerMessage(w.p.atoms.netWMMoveResize, [5]int64{
					0, 0, moveResizeCancel, 0, moveResizeApplication,
				})
			}
			w.setResizeCursor(0)
		}
		if w.p != nil && w.p.xi != nil && !w.p.ffiTripped() {
			w.p.xi.endWindowGestures(w)
		}
	}
}

// ModalAttention implements platform.ModalWindow.
func (w *window) ModalAttention() {
	if w.closed || w.p == nil || w.p.x == nil || w.p.x.bell == nil {
		return
	}
	w.p.x.bell(w.p.dpy, 0)
	if w.p.x.flush != nil {
		w.p.x.flush(w.p.dpy)
	}
}
