package ui

// TextClickEvent describes an activation of selectable text.
type TextClickEvent struct {
	// Pointer reports whether the text was activated by a pointer click.
	Pointer bool
	// X and Y give the press location in logical window coordinates. For
	// keyboard, Agent and accessibility activation they are Anchor's center.
	X, Y float32
	// Anchor is the clicked line's glyph range and line box height in
	// window coordinates, or the first visible line for other activations.
	Anchor Rect
}

// OnClick runs fn on activation of the selectable text. A pointer click
// waits for the platform's double-click interval. Dragging selects text,
// and a double click selects a word. Enter, Space, Agent and accessibility
// activation run fn immediately. The text needs Selectable and an ID.
// An explicit Cursor takes precedence over the default pointing hand. The
// owning view re-renders after the callback. With Menu, the menu opens
// instead and OnClick is not called.
func (t *TextElement) OnClick(fn func(cx *Cx, e TextClickEvent)) *TextElement {
	t.onClick = fn
	return t
}

// Menu opens the text's primary menu below the activated line. A pointer
// click waits for the double-click interval; Enter, Space, Agent activation
// with Interact, and accessibility open the menu immediately. items is
// called while the menu is shown; Menu takes precedence over OnClick.
// The text needs Selectable and an ID. The menu's ID is "<text>/menu".
// Activating the text again closes the menu, and closing returns focus to
// the text. Rich links and an ancestor's context menu remain available.
func (t *TextElement) Menu(items func(cx *Cx) []MenuItem) *TextElement {
	t.menu = nil
	if items != nil {
		t.menu = &menuSpec{items: items}
	}
	return t
}

func (t *TextElement) hasClick() bool { return t.onClick != nil || t.menu != nil }

func (b *builder) buildTextMenu(n *node, spec *menuSpec) {
	b.noViewReuse()
	st := b.state(n.id)
	menuID := joinID(n.id, "menu")
	if st.menu != nil && st.menu.builtinText {
		if st.menu.open {
			b.closeBuiltMenu(st.menu, menuID)
		} else {
			b.w.untrackBuiltinTextMenu(n.id)
		}
		st.menu = nil
	}
	if st.menu == nil {
		st.menu = &menuState{active: -1, sub: -1}
	}
	ms := st.menu
	n.expanded, n.selectRow = 1, true // opening a menu needs Interact
	if !ms.open {
		return
	}
	if n.isHidden() || n.disabled {
		b.closeBuiltMenu(ms, menuID)
		return
	}
	items := verifyValue(b.w, "menu:"+n.id, func() []MenuItem { return spec.items(b.buildNodeContext(n)) })
	items = expandMenuItems(items, menuID, menuExpandPopup, true, func(err error) {
		b.f.reportErrs = append(b.f.reportErrs, err)
	})
	if len(items) == 0 {
		b.closeBuiltMenu(ms, menuID)
		return
	}
	n.expanded = 2
	b.addMenuLayer(n, ms, items)
}

type pendingTextClick struct {
	token     gestureToken
	id, text  string
	owner     View
	editEpoch uint64
	event     TextClickEvent
	stop      func()
}

func (n *node) hasTextClick() bool {
	return n.attrs != nil && n.attrs.textSource != nil && n.attrs.textSource.hasClick()
}

func (n *node) hasTextMenu() bool {
	return n.attrs != nil && n.attrs.textSource != nil && n.attrs.textSource.menu != nil
}

func (w *windowRuntime) cancelTextClick() {
	w.cancelTextClickInternal()
}

func (w *windowRuntime) textClickTarget(f *frame) *node {
	if f == nil {
		return nil
	}
	click := w.interact.textClick
	n := f.byID.get(click.id)
	if n == nil || n.isHidden() || n.disabled || w.focus != n.id || f.blocked(n) ||
		n.owner != click.owner || n.text != click.text || !n.hasTextClick() {
		return nil
	}
	if click.editEpoch != 0 {
		if sel := w.retainedTextSelection(n); sel == nil || sel.epoch != click.editEpoch || sel.hasSelection() {
			return nil
		}
	}
	return n
}

func (w *windowRuntime) beginTextClick(n *node, p Point, tok gestureToken) {
	var epoch uint64
	if sel := w.retainedTextSelection(n); sel != nil {
		epoch = sel.epoch
	}
	w.interact.textClickGen++
	w.interact.textClick = pendingTextClick{
		token:     tok,
		id:        n.id,
		text:      n.text,
		owner:     n.owner,
		editEpoch: epoch,
		event:     TextClickEvent{Pointer: true, X: p.X, Y: p.Y, Anchor: w.textClickAnchor(n, &p)},
	}
}

func (w *windowRuntime) releaseTextClick(f *frame, id string, hit *node, p Point, tok gestureToken) {
	click := w.interact.textClick
	if click.id != id || click.stop != nil || (click.token != 0 && click.token != tok) || w.inputRevoked() {
		return
	}
	n := w.textClickTarget(f)
	if n == nil || !f.contains(n, hit) || w.beyondDragThreshold(Point{click.event.X, click.event.Y}, p) ||
		w.textSelection(n).hasSelection() {
		w.cancelTextClick()
		return
	}
	delay := w.app.doubleClickInterval()
	gen := w.interact.textClickGen
	hideGen := w.hideGeneration
	w.interact.textClick.stop = w.app.after(delay, func() {
		if w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.isModalBlocked() ||
			gen != w.interact.textClickGen || hideGen != w.hideGeneration {
			return
		}
		n := w.textClickTarget(w.presented)
		w.cancelTextClick()
		if n != nil {
			w.runTextClick(n, click.event)
		}
	})
}

func (w *windowRuntime) runTextClick(n *node, e TextClickEvent) {
	source := n.attrs.textSource
	if source.menu != nil {
		ms := w.states[n.id].menu
		if ms.open {
			w.closeMenu(ms, joinID(n.id, "menu"))
		} else {
			ms.anchor = &e.Anchor
			w.openMenu(n.id, ms, nil, !e.Pointer)
		}
	} else {
		source.onClick(w.nodeContext(n), e)
	}
	w.afterHandler(n.owner, causeEvent, n.id)
}

// textClickAnchor returns line geometry in window coordinates. Presses in
// vertical padding use the nearest outer line, as text selection does.
func (w *windowRuntime) textClickAnchor(n *node, p *Point) Rect {
	g := w.presented.window(n)
	return g.rect(w.textClickLine(n, p, g))
}

// textClickLine is textClickAnchor in n's space; p is in window coordinates.
func (w *windowRuntime) textClickLine(n *node, p *Point, g windowGeom) Rect {
	box := n.contentBox()
	clip := g.clip.translate(Point{-g.shift.X, -g.shift.Y})
	if n.para == nil || len(n.para.Lines) == 0 {
		return n.bounds.Intersect(clip)
	}
	pixel := n.zoom / w.scale
	rect := func(i int) Rect {
		l := &n.para.Lines[i]
		x := lineOffset(n, box.Width/pixel, l.Width, l.RightToLeft)
		return Rect{box.X + (x+l.GlyphLeft)*pixel, box.Y + l.Top()*pixel,
			(l.GlyphRight - l.GlyphLeft) * pixel, l.Height * pixel}
	}
	if p != nil {
		i := n.para.LineAt((g.unmap(*p).Y - box.Y) / pixel)
		return rect(max(0, min(i, len(n.para.Lines)-1)))
	}
	for i := range n.para.Lines {
		r := rect(i)
		probe := r
		probe.Width = max(probe.Width, 1/w.scale)
		if !probe.Intersect(clip).Empty() {
			return r
		}
	}
	return n.bounds.Intersect(clip)
}
