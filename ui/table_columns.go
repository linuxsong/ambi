package ui

import "strconv"

type tableColumnLayout[T any] struct {
	cols     []*TableColumn[T]
	sizes    []func(*DivElement)
	minTotal float32
	wrap     bool
	widthKey string
}

func (ts *tableState) previewWidthFor(b *builder, columnID string, controlled bool) (float32, bool) {
	if controlled {
		return 0, false
	}
	w, ok := ts.widths[columnID]
	// Capture can be released without a DragEnd. Only preview a pending width
	// while the same handle still owns the pointer.
	d := ts.drag
	if d.column == columnID && d.handle != "" && isActiveResizeHandle(b.w, d) {
		return d.preview, true
	}
	return w, ok
}

func isActiveResizeHandle(w *windowRuntime, d tableResize) bool {
	if d.token != 0 {
		return w.interact.activeTokenFor(d.handle) == d.token
	}
	return w.interact.isCapturedID(d.handle)
}

func resolveColumnSpecs[T any](b *builder, cols []*TableColumn[T], ts *tableState, controlledResize bool) tableColumnLayout[T] {
	layout := tableColumnLayout[T]{
		cols:  cols,
		sizes: make([]func(*DivElement), len(cols)),
	}
	var widthKey []byte
	for i, c := range cols {
		if c == nil {
			continue
		}
		w, flex, minW := c.width, c.flex, max(c.minW, 0)
		if override, ok := ts.previewWidthFor(b, c.id, controlledResize); ok {
			w, flex = override, 0
		}
		layout.wrap = layout.wrap || c.wrap
		if flex > 0 {
			layout.sizes[i] = func(d *DivElement) { d.Grow(flex).Basis(0).Shrink(0).MinWidth(minW) }
			layout.minTotal += minW
			widthKey = strconv.AppendFloat(append(widthKey, 'f'), float64(flex), 'g', -1, 32)
			widthKey = strconv.AppendFloat(append(widthKey, '/'), float64(minW), 'g', -1, 32)
		} else {
			w = max(w, minW)
			layout.sizes[i] = func(d *DivElement) { d.Width(w).Shrink(0) }
			layout.minTotal += w
			widthKey = strconv.AppendFloat(append(widthKey, 'w'), float64(w), 'g', -1, 32)
		}
	}
	if layout.wrap {
		layout.widthKey = string(widthKey)
	}
	return layout
}

func resolveResizeDragSession(w *windowRuntime, ts *tableState, handleID string, phase DragPhase) (tableResize, bool) {
	switch phase {
	case DragStart:
		return ts.drag, true
	case DragEnd:
		if up, ok := w.interact.normalUpTable(handleID); ok {
			return up, true
		}
		if ts.drag.handle != handleID || !canContinueControlGesture(w, ts.drag.token) {
			return tableResize{}, false
		}
		d := ts.drag
		ts.drag = tableResize{}
		return d, true
	default:
		if ts.drag.handle != handleID || !canContinueControlGesture(w, ts.drag.token) {
			return tableResize{}, false
		}
		return ts.drag, true
	}
}

func liveResizeHandle(f *frame, handleID string) *node {
	target := f.byID.get(handleID)
	if target == nil || target.role != RoleSeparator || target.isHidden() ||
		target.disabled || target.isBusy() || target.onDrag == nil {
		return nil
	}
	return target
}

func handleHeaderResizeDrag(cx *Cx, ts *tableState, colID, handleID string, minW float32, onResize func(*Cx, int, float32), logicalIdx int, e DragEvent) {
	d, ok := resolveResizeDragSession(cx.w, ts, handleID, e.Phase)
	if !ok {
		return
	}
	// Never report a stale column for a removed or disabled handle.
	f := cx.w.presented
	target := liveResizeHandle(f, handleID)
	if target == nil {
		return
	}
	n := f.parent(target)
	if e.Phase == DragStart {
		tok := cx.w.interact.activeTokenFor(handleID)
		ts.drag = tableResize{
			token:   tok,
			column:  colID,
			handle:  handleID,
			start:   n.localSize(cx.w.scale).Width,
			preview: ts.widths[colID],
		}
		cx.w.interact.bindTableUnlock(tok, ts)
		return
	}
	// DX is in window pixels. In RTL the handle is on the left.
	dx := e.DX / n.zoom
	if n.ts.layoutDirection == LayoutDirectionRightToLeft {
		dx = -dx
	}
	w := max(minW, d.start+dx)
	if onResize != nil {
		onResize(cx, logicalIdx, w)
		return
	}
	if !canContinueControlGesture(cx.w, d.token) {
		return
	}
	if e.Phase == DragEnd {
		ts.widths[colID] = w
	} else if ts.drag.token == d.token && ts.drag.handle == handleID {
		ts.drag.preview = w
	}
}

// resolveTableRow locates the row with key against the live table model,
// returning the live listSpec (if present) and the current non-header index.
func resolveTableRow[T any](cx *Cx, rowsID string, model ListModel[T], key string, hint int) (*listSpec, int) {
	if n := cx.w.presented.byID.get(rowsID); n != nil && n.list != nil {
		s := n.list.liveInput()
		at := s.indexOf(key, hint)
		if at < 0 || s.isHeaderRow(at) {
			return s, -1
		}
		return s, at
	}
	if model == nil {
		return nil, -1
	}
	return nil, modelIndexOf(model.Len(), model.Key, model, key, hint)
}
