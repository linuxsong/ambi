package ui

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/platform"
)

// DropOperation is a bitmask of OS drag-and-drop operations.
type DropOperation uint8

const (
	DropNone DropOperation = 0
	DropCopy DropOperation = 1 << iota
	DropMove
	DropLink
)

// ExternalDropEvent describes an external OS drag hovering over or dropped
// onto a target element.
type ExternalDropEvent struct {
	Formats             DataFormat    // formats offered by the external drag source
	Data                DataPackage   // populated in OnExternalDrop only; empty during hover
	Allowed             DropOperation // operations permitted by the source
	Operation           DropOperation // negotiated operation on OnExternalDrop; DropNone during hover
	X, Y, Width, Height float32       // target-local logical coordinates & size
	Leave               bool          // set on the final OnExternalDragOver when leaving, dropped, or canceled
}

// externalDnDSpec holds per-element external drag-in (and reserved Stage 3
// drag-out) hooks behind a single cold pointer on DivElement and nodeBuild.
type externalDnDSpec struct {
	accept        DataFormat
	onDrop        func(cx *Cx, e ExternalDropEvent) bool
	onDragOver    func(cx *Cx, e ExternalDropEvent) DropOperation
	hasDragSource bool // reserved for Stage 3 ExternalDraggable vs Draggable mutual-exclusion check
}

func (d *DivElement) ensureExtDnD() *externalDnDSpec {
	if d.extDnd == nil {
		d.extDnd = &externalDnDSpec{}
	}
	return d.extDnd
}

// OnExternalDrop makes the element a target for external OS drags carrying any
// format in accept. The innermost matching target under the pointer receives
// the drop; DragOverStyle applies while hovering. Return true to commit the
// drop (confirming e.Operation) or false to reject it (reporting DropNone to
// the OS/source). The element needs an ID.
func (d *DivElement) OnExternalDrop(accept DataFormat, fn func(cx *Cx, e ExternalDropEvent) bool) *DivElement {
	spec := d.ensureExtDnD()
	spec.accept = accept
	spec.onDrop = fn
	return d
}

// OnExternalDragOver runs while a matching external drag moves over this target
// and once more with Leave set when leaving, dropped, or canceled. Its return
// value selects the OS cursor feedback (masked by permitted operations); when
// omitted, only DropCopy is reported. File drops currently allow DropCopy only.
func (d *DivElement) OnExternalDragOver(fn func(cx *Cx, e ExternalDropEvent) DropOperation) *DivElement {
	d.ensureExtDnD().onDragOver = fn
	return d
}

func defaultDropOp(allowed DropOperation) DropOperation {
	if allowed == 0 || allowed&DropCopy != 0 {
		return DropCopy
	}
	return DropNone
}

func normalizeDropOp(op, allowed DropOperation) DropOperation {
	op &= allowed
	switch {
	case op&DropCopy != 0:
		return DropCopy
	case op&DropLink != 0:
		return DropLink
	case op&DropMove != 0:
		return DropMove
	default:
		return DropNone
	}
}

func allowedExternalOps(matched DataFormat, allowed DropOperation) DropOperation {
	if allowed == 0 {
		return DropCopy
	}
	if matched&DataFormatFiles != 0 {
		return allowed & DropCopy
	}
	return allowed
}

func (f *frame) externalDropEvent(t *node, p Point, formats DataFormat, data DataPackage, allowed, op DropOperation, leave bool) ExternalDropEvent {
	l, s := f.local(t, p), t.localSize(f.scale)
	return ExternalDropEvent{
		Formats:   formats,
		Data:      data,
		Allowed:   allowed,
		Operation: op,
		X:         l.X,
		Y:         l.Y,
		Width:     s.Width,
		Height:    s.Height,
		Leave:     leave,
	}
}

func (w *windowRuntime) externalDragBlocked() bool {
	return w == nil || w.inputRevoked() || w.presented == nil || (w.app != nil && w.app.gpuState == gpuStateFatal)
}

func (w *windowRuntime) externalDragMove(p Point, formats DataFormat, allowed DropOperation) DropOperation {
	if !w.canAcceptSyncInput() || w.isClosingOrClosed() {
		return DropNone
	}
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	op := w.externalDragMoveBody(p, formats, allowed)
	w.finishInputDispatch(scope)
	return op
}

func (w *windowRuntime) externalDragMoveBody(p Point, formats DataFormat, allowed DropOperation) DropOperation {
	if w.externalDragBlocked() {
		w.externalDragLeaveBody()
		return DropNone
	}
	if w.interact.dnd != nil && !w.interact.dnd.external {
		w.cancelDrag()
		if w.externalDragBlocked() {
			return DropNone
		}
	}
	if w.interact.dnd == nil {
		w.interact.dnd = &dndState{external: true, active: true, last: Point{X: -1e9, Y: -1e9}}
		w.hideTooltip()
	}
	d := w.interact.dnd
	w.interact.pointerPos = p
	moved := p != d.last
	enteredFormats := formats != d.extFormats || allowed != d.extAllowed
	d.last = p
	d.extFormats = formats
	d.extAllowed = allowed
	op, scrollY, scrollX := w.externalDragHover(d, moved || enteredFormats)
	if w.interact.dnd == d && !w.externalDragBlocked() {
		w.updateAutoScroll(d, scrollY, scrollX, p)
		if d.scroll != "" || d.scrollX != "" {
			w.markDirty()
		}
	}
	return op
}

func (w *windowRuntime) externalDragHover(d *dndState, changed bool) (DropOperation, *node, *node) {
	f, p := w.presented, d.last
	formats, allowed := d.extFormats, d.extAllowed
	var over string
	var scrollY, scrollX *node
	hit := f.hitTest(p)
	for n := hit; n != nil; n = f.parent(n) {
		if n.disabled || f.blocked(n) {
			continue
		}
		if over == "" && n.id != "" && n.extDnd != nil && n.extDnd.onDrop != nil {
			if matched := n.extDnd.accept & formats; matched != 0 && allowedExternalOps(matched, allowed) != DropNone {
				over = n.id
			}
		}
		if scrollY == nil && n.scrollable && n.scrollSpanY() > 0 {
			scrollY = n
		}
		if scrollX == nil && n.scrollable && n.scrollSpanX() > 0 {
			scrollX = n
		}
	}
	entered := over != d.over
	w.setDragOver(over)
	if w.externalDragBlocked() || w.interact.dnd != d {
		w.externalDragLeaveBody()
		return DropNone, nil, nil
	}
	f = w.presented

	op := DropNone
	if t := f.byID.get(over); t != nil && t.extDnd != nil && t.extDnd.onDrop != nil {
		effAllowed := allowedExternalOps(t.extDnd.accept&formats, allowed)
		if effAllowed == DropNone {
			d.extOp = DropNone
		} else if t.extDnd.onDragOver != nil {
			if changed || entered || w.autoScrolling() || d.extMarks != w.discreteFlushSnapshot() {
				raw := t.extDnd.onDragOver(w.nodeContext(t), f.externalDropEvent(t, p, formats, DataPackage{}, allowed, DropNone, false))
				op = normalizeDropOp(raw, effAllowed)
				d.extOp = op
				w.afterHandler(t.owner, causeEvent, t.id)
				// Ignore the hover's own implicit notification, but renegotiate
				// after subsequent updates even if their frames already committed.
				d.extMarks = w.discreteFlushSnapshot()
				if w.externalDragBlocked() || w.interact.dnd != d {
					w.externalDragLeaveBody()
					return DropNone, nil, nil
				}
			} else {
				op = d.extOp
			}
		} else {
			op = defaultDropOp(effAllowed)
			d.extOp = op
		}
	} else {
		d.extOp = DropNone
	}

	return op, scrollY, scrollX
}

func (w *windowRuntime) externalDragLeave() {
	if w == nil || w.isClosingOrClosed() {
		if w != nil {
			w.externalDragLeaveBody()
		}
		return
	}
	if !w.canAcceptSyncInput() {
		w.abortBusyExternalDragForSafeLeave()
		return
	}
	scope := w.enterInputDispatch(false)
	defer w.abortInputDispatch(scope)
	w.externalDragLeaveBody()
	w.finishInputDispatch(scope)
}

func (w *windowRuntime) externalDragLeaveBody() {
	if w.interact.dnd != nil && w.interact.dnd.external {
		w.cancelDrag()
	}
}

func (w *windowRuntime) externalDragDrop(p Point, formats DataFormat, allowed DropOperation, pkg DataPackage) DropOperation {
	if !w.canAcceptSyncInput() || w.isClosingOrClosed() {
		defer func() { _ = pkg.Close() }()
		if w != nil {
			w.abortBusyExternalDragForSafeLeave()
		}
		return DropNone
	}
	scope := w.enterInputDispatch(true)
	defer w.abortInputDispatch(scope)
	op := w.externalDragDropBody(p, formats, allowed, pkg)
	w.finishInputDispatch(scope)
	return op
}

func (w *windowRuntime) externalDragDropBody(p Point, formats DataFormat, allowed DropOperation, pkg DataPackage) DropOperation {
	closePkg := true
	defer func() {
		if closePkg {
			_ = pkg.Close()
		}
	}()
	marks, ok := w.prepareDiscreteInput()
	w.lockInputAfterFlush()
	if !ok {
		w.externalDragLeaveBody()
		return DropNone
	}
	defer w.markDiscreteInput(marks)
	if w.externalDragBlocked() {
		w.externalDragLeaveBody()
		return DropNone
	}
	actualFormats := pkg.Formats()
	if actualFormats == 0 {
		actualFormats = formats
	}
	op := w.externalDragMoveBody(p, actualFormats, allowed)
	if w.externalDragBlocked() {
		w.externalDragLeaveBody()
		return DropNone
	}
	extDnd := w.interact.dnd
	var target *node
	if extDnd != nil && extDnd.external {
		target = w.presented.byID.get(extDnd.over)
	}
	if op == DropNone || target == nil || target.extDnd == nil || target.extDnd.onDrop == nil {
		w.externalDragLeaveBody()
		return DropNone
	}
	filtered := pkg.only(target.extDnd.accept)
	if len(filtered.Custom) > 0 {
		filtered.Custom = cloneNonEmptyCustomMap(filtered.Custom)
	}
	if err := validateReadableDataPackage(filtered); err != nil || filtered.IsEmpty() || (len(filtered.Files) > 0 && op != DropCopy) {
		w.externalDragLeaveBody()
		return DropNone
	}
	if len(pkg.Files) > 0 && target.extDnd.accept&DataFormatFiles == 0 {
		closePkg = false
		_ = pkg.Close()
	}
	w.externalDragLeaveBody()
	if w.externalDragBlocked() || target.isHidden() || target.disabled || target.isBusy() || w.presented.blocked(target) {
		return DropNone
	}
	closePkg = false
	accepted := target.extDnd.onDrop(w.nodeContext(target), w.presented.externalDropEvent(target, p, actualFormats, filtered, allowed, op, false))
	w.afterHandler(target.owner, causeEvent, target.id)
	if !accepted {
		return DropNone
	}
	return op
}

func clipboardDataToPackage(d platform.ClipboardData) DataPackage {
	pkg := dataPackageFromClipboard(d, ^DataFormat(0))
	pkg.Sensitive = d.Sensitive
	if len(d.ImageBytes) > 0 && d.ImageType != "" {
		if img, err := decodeClipboardImage(d.ImageBytes, d.ImageType); err == nil {
			pkg.Image = img
		}
	}
	return pkg
}

// DragExternalAt simulates an external OS drag moving to (x, y) in logical
// window coordinates, returning the negotiated DropOperation.
func (h *Headless) DragExternalAt(x, y float32, formats DataFormat, allowed DropOperation) DropOperation {
	var op DropOperation
	h.do(func() {
		op = h.w.externalDragMove(Point{X: x, Y: y}, formats, allowed)
	})
	return op
}

// DropExternalAt simulates dropping pkg onto (x, y) in logical window
// coordinates, returning the chosen DropOperation (DropNone if rejected).
func (h *Headless) DropExternalAt(x, y float32, pkg DataPackage) DropOperation {
	var op DropOperation
	h.do(func() {
		allowed := DropCopy
		if h.w.interact.dnd != nil && h.w.interact.dnd.external && h.w.interact.dnd.extAllowed != 0 {
			allowed = h.w.interact.dnd.extAllowed
		}
		op = h.w.externalDragDrop(Point{X: x, Y: y}, pkg.Formats(), allowed, pkg)
	})
	return op
}

// LeaveExternalDrag simulates an active external OS drag leaving the window.
func (h *Headless) LeaveExternalDrag() {
	h.do(func() {
		h.w.externalDragLeave()
	})
}

// DropFiles simulates dropping files onto the center of the element with the
// given ID.
func (h *Headless) DropFiles(id string, files ...FileHandle) error {
	if len(files) == 0 {
		return errors.New("ui: DropFiles requires at least one FileHandle")
	}
	p, err := h.center(id)
	if err != nil {
		return err
	}
	h.DragExternalAt(p.X, p.Y, DataFormatFiles, DropCopy)
	if op := h.DropExternalAt(p.X, p.Y, FilesPackage(files...)); op == DropNone {
		return fmt.Errorf("ui: element %q rejected dropped files", id)
	}
	return nil
}
