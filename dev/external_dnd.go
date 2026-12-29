package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func (h *Headless) externalDnDBridge() corebridge.ExternalDnDBridge {
	if h.isNil() {
		return nil
	}
	b, _ := h.handle.(corebridge.ExternalDnDBridge)
	return b
}

func unpackAllowedDropOp(method string, allowed []core.DropOperation) (mask uint8, hasAllowed bool) {
	if len(allowed) > 1 {
		panic("dev: " + method + " accepts at most one allowed DropOperation mask")
	}
	if len(allowed) == 1 {
		return uint8(allowed[0]), true
	}
	return 0, false
}

// DragExternalAt injects an inbound external drag hover event at window logical
// coordinates (x, y). Omitting allowed defaults to DropCopy (AllowedSet=false);
// supplying one value passes it verbatim with AllowedSet=true (including DropNone);
// supplying more than one value panics.
func (h *Headless) DragExternalAt(x, y float32, formats core.DataFormat, allowed ...core.DropOperation) core.DropOperation {
	mask, hasAllowed := unpackAllowedDropOp("DragExternalAt", allowed)
	b := h.externalDnDBridge()
	if b == nil {
		return core.DropNone
	}
	return core.DropOperation(b.DragExternalAt(x, y, uint16(formats), mask, hasAllowed))
}

// DropExternalAt injects an inbound external drop event at window logical
// coordinates (x, y). Omitting allowed inherits the active hover's allowed mask
// (or defaults to DropCopy if idle); supplying one value passes it verbatim with
// AllowedSet=true; supplying more than one value closes pkg.Files then panics.
// Nil or closed Headless receivers also close pkg.Files and return DropNone.
func (h *Headless) DropExternalAt(x, y float32, pkg core.DataPackage, allowed ...core.DropOperation) core.DropOperation {
	if len(allowed) > 1 {
		closeDevFilesIsolated(pkg.Files, false)
		panic("dev: DropExternalAt accepts at most one allowed DropOperation mask")
	}
	mask, hasAllowed := unpackAllowedDropOp("DropExternalAt", allowed)
	b := h.externalDnDBridge()
	if b == nil {
		closeDevFilesIsolated(pkg.Files, true)
		return core.DropNone
	}
	return core.DropOperation(b.DropExternalAt(x, y, pkg, mask, hasAllowed))
}

// LeaveExternalDrag injects an inbound external drag leave event for the window.
func (h *Headless) LeaveExternalDrag() {
	b := h.externalDnDBridge()
	if b == nil {
		return
	}
	b.LeaveExternalDrag()
}

func (h *Headless) dropFilesAtInfo(info InspectInfo, files []core.FileHandle) error {
	handedOff := false
	defer func() {
		if !handedOff {
			closeDevFilesIsolated(files, true)
		}
	}()
	pt, err := visibleTargetCenter(info)
	if err != nil {
		return err
	}
	_ = h.DragExternalAt(pt.X, pt.Y, core.DataFormatFiles, core.DropCopy)
	handedOff = true
	_ = h.DropExternalAt(pt.X, pt.Y, core.DataPackage{Files: files}, core.DropCopy)
	h.handle.SettleSync()
	return nil
}

// DropFiles hovers and drops files at the visible center of the node identified
// by id, ending with SettleSync. All passed files are closed on any early error.
func (h *Headless) DropFiles(id string, files ...core.FileHandle) error {
	if h.isNil() {
		closeDevFilesIsolated(files, true)
		return errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		closeDevFilesIsolated(files, true)
		return err
	}
	return h.dropFilesAtInfo(info, files)
}

// DropFilesPath hovers and drops files at the visible center of the node at
// canonical path, ending with SettleSync. All passed files are closed on any
// early error.
func (h *Headless) DropFilesPath(path string, files ...core.FileHandle) error {
	if h.isNil() {
		closeDevFilesIsolated(files, true)
		return errNilHeadless
	}
	info, err := InspectPath(h, path)
	if err != nil {
		closeDevFilesIsolated(files, true)
		return err
	}
	return h.dropFilesAtInfo(info, files)
}

func (h *Headless) triggerExternalDragInfo(info InspectInfo, chosen core.DropOperation) (core.DataPackage, core.DropOperation, error) {
	b := h.externalDnDBridge()
	if b == nil {
		return core.DataPackage{}, core.DropNone, core.ErrUnsupported
	}
	rawPkg, allowed, err := b.TriggerExternalDragNode(uint64(info.NodeID), uint8(chosen))
	if err != nil {
		return core.DataPackage{}, core.DropNone, err
	}
	pkg, _ := rawPkg.(core.DataPackage)
	return pkg, core.DropOperation(allowed), nil
}

// TriggerExternalDrag simulates an outbound ExternalDraggable session on the
// node identified by id. Synchronous snapshot cloning accepts only local path
// handles (Path() != "") and trusted in-memory framework handles; arbitrary
// external stream FileHandles return ErrUnsupported without invoking OpenRead().
func (h *Headless) TriggerExternalDrag(id string, chosen core.DropOperation) (core.DataPackage, core.DropOperation, error) {
	if h.isNil() {
		return core.DataPackage{}, core.DropNone, errNilHeadless
	}
	info, err := Inspect(h, id)
	if err != nil {
		return core.DataPackage{}, core.DropNone, err
	}
	return h.triggerExternalDragInfo(info, chosen)
}

// TriggerExternalDragPath simulates an outbound ExternalDraggable session on
// the node at canonical path.
func (h *Headless) TriggerExternalDragPath(path string, chosen core.DropOperation) (core.DataPackage, core.DropOperation, error) {
	if h.isNil() {
		return core.DataPackage{}, core.DropNone, errNilHeadless
	}
	info, err := InspectPath(h, path)
	if err != nil {
		return core.DataPackage{}, core.DropNone, err
	}
	return h.triggerExternalDragInfo(info, chosen)
}
