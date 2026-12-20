package ui

// ScrollOptions controls a programmatic scroll. Its zero value positions
// the container immediately.
type ScrollOptions struct {
	// Smooth animates to the target when movement is enabled.
	Smooth bool
	// OnSettled runs once on the UI thread, after a frame that reaches
	// the target is committed. Interrupted or invalid requests do not call it.
	OnSettled func(cx *Cx)
}

type scrollCommandKind uint8

const (
	scrollCommandOffset scrollCommandKind = iota
	scrollCommandReveal
	scrollCommandIndex
	scrollCommandCaret // reveal a multi-line field's insertion point (ADR-047)
)

// scrollCommand orders ID and Ref requests together. A Ref is resolved
// against the accepting frame, so it may be attached by the same update.
type scrollCommand struct {
	id          string
	ref         *Ref
	owner       View
	options     ScrollOptions
	kind        scrollCommandKind
	y           float32
	index       int
	rowKey      string // known before OnSelect, resolved against the accepting list
	keyboard    bool
	center      bool        // center the caret line in the viewport instead of minimal reveal
	interrupted []*nodeSlot // receiving containers, checked against the accepting frame
	caretSlot   *nodeSlot   // a caret request belongs to this field instance and its edited text
	caretValue  string
}

func (cx *Cx) requestScroll(command scrollCommand) {
	w := cx.w
	if w.rechecking {
		return
	}
	w.verifyMutation()
	command.owner = cx.view
	w.scrollCommands = append(w.scrollCommands, command)
	w.markDirty()
}

// requestAreaCaret asks the next frame to reveal the insertion point of the
// focused multi-line field n after an edit or a caret move. The request is
// ordered with ScrollTo and Ref.ScrollTo, resolved after placement, and
// dropped when the field instance or its edited text changes first. A
// nonzero pageDelta also scrolls by that much (logical px) from the
// field's pending keyboard target, as PageUp and PageDown do.
func (w *windowRuntime) requestAreaCaret(n *node, ed *editState, pageDelta float32) {
	if !n.multilineField() || n.disabled || w.focus != n.id || ed == nil {
		return
	}
	target := float32(0)
	if pageDelta != 0 {
		base, _ := w.keyboardScrollTarget(n)
		target = base.Y + pageDelta
	}
	w.scrollCommands = append(w.scrollCommands, scrollCommand{id: n.id, kind: scrollCommandCaret,
		caretSlot: n.slot, caretValue: ed.text, keyboard: pageDelta != 0, y: target})
	w.markDirty()
}

// requestAreaCaretCenter asks the next frame to center the insertion point
// of multi-line field n vertically in its viewport.
func (w *windowRuntime) requestAreaCaretCenter(n *node, ed *editState) {
	if !n.multilineField() || n.disabled || w.focus != n.id || ed == nil {
		return
	}
	w.scrollCommands = append(w.scrollCommands, scrollCommand{id: n.id, kind: scrollCommandCaret,
		caretSlot: n.slot, caretValue: ed.text, center: true})
	w.markDirty()
}

// ScrollInfo describes a scroll container's position in logical pixels.
type ScrollInfo struct {
	// Y is the vertical offset, between MinY and MaxY. MinY is negative
	// only for ColumnReverse containers, whose start (offset 0) shows the
	// end of their content.
	Y, MinY, MaxY float32
	// X is the physical horizontal offset, between MinX and MaxX. A row
	// starts at 0 and scrolls toward negative X in right-to-left layout.
	X, MinX, MaxX float32
	// Viewport is the visible size (the padding box).
	ViewportWidth, ViewportHeight float32
}

// AtBottom reports whether the end of the content is visible (within 1px).
func (s ScrollInfo) AtBottom() bool { return s.Y >= s.MaxY-1 }

// OnScroll runs fn after a frame in which the container's offset, range or
// viewport changed (also for the first frame): scrolling by wheel,
// scrollbar, keys or code, and content growing. Use it, for example, to
// show a "new messages" button while not AtBottom. The element must be a
// scroll container (OverflowYScroll) with an ID.
func (d *DivElement) OnScroll(fn func(cx *Cx, s ScrollInfo)) *DivElement { d.onScroll = fn; return d }

// StickToBottom starts a scroll container at the bottom and keeps it there
// while its content grows, as long as it was at the bottom before (chat
// logs, consoles). Scrolling up detaches it; scrolling back to the bottom
// re-attaches.
func (d *DivElement) StickToBottom() *DivElement { d.stickBottom = true; return d }

// ScrollTo positions the scroll container or multi-line text field
// (TextArea, Editor) with the given full ID. The next frame accepts the
// request and clamps y to the current range; use math.Inf(1) for the
// bottom and math.Inf(-1) for the top.
func (cx *Cx) ScrollTo(id string, y float32, opts ScrollOptions) {
	cx.requestScroll(scrollCommand{id: id, kind: scrollCommandOffset, y: y, options: opts})
}

func (n *node) scrollInfo(scale float32) ScrollInfo {
	vp := n.viewport(scale)
	return ScrollInfo{
		Y: n.scroll.Y, MinY: n.scrollMin.Y, MaxY: n.scrollMax.Y,
		X: n.scroll.X, MinX: n.scrollMin.X, MaxX: n.scrollMax.X,
		ViewportWidth: vp.Width, ViewportHeight: vp.Height,
	}
}

// scrollDelta compares placed offsets with the preceding presented frame.
// An absent or replaced container has no prior offset to compare.
func (f *frame) scrollDelta(prev *frame, n *node) (Point, *node) {
	if prev == nil {
		return Point{}, nil
	}
	old := prev.byID.get(n.id)
	if old == nil || !old.scrollable || old.slot != n.slot && !f.reference {
		return Point{}, nil
	}
	return Point{n.scroll.X - old.scroll.X, n.scroll.Y - old.scroll.Y}, old
}

// notifyScroll runs (or queues during commit) each OnScroll handler once for
// the final placed frame.
func (w *windowRuntime) notifyScroll(prev, f *frame) {
	w.notifyDragScroll(prev, f)
	deferNotify := w.commitPhase != phaseIdle
	for _, n := range f.scrollers {
		delta, old := f.scrollDelta(prev, n)
		if old != nil && old.onScroll != nil && delta == (Point{}) &&
			n.scrollMin == old.scrollMin && n.scrollMax == old.scrollMax &&
			n.viewport(f.scale) == old.viewport(prev.scale) {
			continue
		}
		info := n.scrollInfo(f.scale)
		if deferNotify {
			w.postCommit = append(w.postCommit, postCommitEvent{
				kind:     postCommitScroll,
				id:       n.id,
				owner:    n.owner,
				dir:      n.ts.layoutDirection,
				th:       w.nodeTheme(n),
				scroll:   info,
				onScroll: n.onScroll,
			})
			continue
		}
		n.onScroll(w.nodeContext(n), info)
		w.afterHandler(n.owner, causeEvent, n.id)
	}
}

// interruptScroll hands the container to direct input at the position the
// user last saw. Later events in the same frame retain their input offsets.
func (w *windowRuntime) interruptScroll(n *node, st *elemState) {
	if w.cancelScroll(n.id) {
		st.setScroll(n.scroll)
	}
}

// scrollPage is how far PageUp and PageDown scroll n, in logical px: 0.9
// of its viewport (as GTK), so a line of context stays in view.
func (w *windowRuntime) scrollPage(n *node) float32 {
	return max(40, n.viewport(w.scale).Height*0.9)
}

// keyScroll scrolls the scroll container around n for navigation keys no
// element handled; it reports whether it scrolled.
func (w *windowRuntime) keyScroll(n *node, key KeyName) bool {
	for p := n; p != nil && !w.presented.blocked(p); p = w.presented.parent(p) {
		// A multi-line field handles its own navigation keys (areaKey).
		if !p.scrollable || p.multilineField() || p.scrollSpanY() <= 0 {
			continue
		}
		base, keyboard := w.keyboardScrollTarget(p)
		y := base.Y
		switch key {
		case "up":
			y -= 40
		case "down":
			y += 40
		case "pageup":
			y -= w.scrollPage(p)
		case "pagedown":
			y += w.scrollPage(p)
		case "home":
			y = p.scrollMin.Y
		case "end":
			y = p.scrollMax.Y
		default:
			return false
		}
		y = clampf(y, p.scrollMin.Y, p.scrollMax.Y)
		if !keyboard {
			w.interruptScroll(p, w.state(p.id))
		} else if y == base.Y {
			// Keep the pending keyboard destination while bubbling, but
			// interrupt programmatic requests queued by the key handler.
			w.cancelQueuedScroll(p.id, true)
		}
		if y == base.Y {
			continue // at its end: an outer container may still move
		}
		base.Y = y
		w.keyboardScroll(p, base)
		return true
	}
	return false
}
