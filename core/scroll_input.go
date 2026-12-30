package core

import "slices"

const (
	keyScrollLineStep  float32 = 40
	keyScrollPageRatio float32 = 0.875
)

func canonicalizeWheelInput(ev WheelEvent) (WheelEvent, bool) {
	ev.Target = 0
	ev.LocalPosition = Point{}
	ev.TargetSize = Size{}
	ev.Modifiers &= modifierKnownMask
	if !isFinite(ev.Position.X) || !isFinite(ev.Position.Y) || !isFinite(ev.Delta.X) || !isFinite(ev.Delta.Y) {
		return ev, false
	}
	return ev, true
}

func (w *Window) sendWheel(ev WheelEvent) {
	if !w.canAcceptPointerOrWheelInput() {
		return
	}
	canon, ok := canonicalizeWheelInput(ev)
	if !ok {
		return
	}
	r := &w.input
	if !r.canAcceptSyncInputFor(inputKindWheel) {
		r.enqueuePendingInput(pendingInput{kind: inputKindWheel, wheel: canon})
		return
	}
	if deferred := w.dispatchWheelSync(canon); deferred {
		return
	}
	w.drainPendingInputsAtSafeExit()
}

func (w *Window) dispatchWheelSync(ev WheelEvent) (deferred bool) {
	r := &w.input
	in := pendingInput{kind: inputKindWheel, wheel: ev}
	if !w.prepareDiscreteInput(in) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		r.pushFrontPendingInput(in)
		return true
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindWheel, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	w.dispatchWheelEvent(ev)
	completed = true
	return false
}

func fillSameLayerChain(dst []NodeID, n *RenderNode) []NodeID {
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		dst = append(dst, cur.id)
	}
	slices.Reverse(dst)
	return dst
}

func (r *inputRouter) invokeNodeWheel(t *treeStore, n *RenderNode, ev WheelEvent) bool {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return false
	}
	ic := n.cold.interact
	onWheel := ic.onWheel
	wraps := ic.wrapWheels
	if onWheel == nil && len(wraps) == 0 {
		return false
	}
	bounds, valid := nodeLiveBounds(t, n)
	ev.Target = n.id
	if valid {
		ev.TargetSize = Size{Width: bounds.Width, Height: bounds.Height}
		if local, ok := windowToNodeLocal(t, n, ev.Position); ok {
			ev.LocalPosition = local
		}
	}
	consumed := false
	r.withNodeEventCx(t, n, func(cx *Cx) {
		if onWheel != nil && onWheel(cx, ev) {
			consumed = true
			return
		}
		for _, fn := range slices.Backward(wraps) {
			if r.dispatchRevoked() {
				return
			}
			if fn != nil && fn(cx, ev) {
				consumed = true
				return
			}
		}
	})
	return consumed
}

func (w *Window) dispatchWheelEvent(ev WheelEvent) {
	r := &w.input
	t := r.tree()
	if t == nil || r.dispatchRevoked() {
		return
	}
	hit := hitTestTree(t, ev.Position)
	if hit == nil {
		return
	}
	var buf [nodeChainStackCap]NodeID
	chain := fillSameLayerChain(buf[:0], hit)
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if !nodeEligibleForPointer(t, n) {
			continue
		}
		if r.invokeNodeWheel(t, n, ev) || r.dispatchRevoked() {
			return
		}
	}
	delta := ev.Delta
	if ev.Modifiers.Shift() && delta.X == 0 && delta.Y != 0 {
		delta.X, delta.Y = delta.Y, 0
	}
	if delta.X == 0 && delta.Y == 0 {
		return
	}
	rem := delta
	scrolled := false
	for _, id := range slices.Backward(chain) {
		if r.dispatchRevoked() {
			return
		}
		n := t.arena.resolve(id)
		if n == nil || n.flags&(flagDead|flagHidden|flagDisabled) != 0 || n.flags&flagScrollable == 0 || nodeBlockedByOverlay(t, n) {
			continue
		}
		sc := n.scrollCold()
		if sc == nil {
			continue
		}
		prev := sc.offset
		next := prev
		if sc.canScrollX && rem.X != 0 {
			next.X = clampScrollAxis(prev.X+rem.X, sc.min.X, sc.max.X)
			rem.X -= next.X - prev.X
		}
		if sc.canScrollY && rem.Y != 0 {
			if n.kind == kindEditableText {
				w.cancelPendingEditableReveal(n.id)
			}
			next.Y = clampScrollAxis(prev.Y+rem.Y, sc.min.Y, sc.max.Y)
			rem.Y -= next.Y - prev.Y
		}
		if next != prev {
			scrolled = true
			sc.offset = next
			clearVirtualScrollPinnedTarget(n)
			t.markScrollOffsetDirty(n)
			w.pipeline.markScrollPrevDirty(n)
			w.scroll.offsetsDirty = true
			w.wakeIfNeedsNextFrame()
		}
		if sc.chain == ScrollChainContain {
			if sc.canScrollX {
				rem.X = 0
			}
			if sc.canScrollY {
				rem.Y = 0
			}
			if rem.X == 0 && rem.Y == 0 {
				break
			}
			continue
		}
		if rem.X == 0 && rem.Y == 0 {
			break
		}
	}
	if scrolled && !r.dispatchRevoked() && w.textSel.drag.active && !w.textSel.drag.stale {
		w.updateReadOnlySelectionDragAt(w.textSel.drag.lastWinPos)
	}
}

func keyScrollTargetOffset(key KeyName, sc *scrollCold) (Point, bool) {
	prev := sc.offset
	pageY := max(float32(1), sc.viewport.Height*keyScrollPageRatio)
	switch key {
	case KeyUp:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: clampScrollAxis(prev.Y-keyScrollLineStep, sc.min.Y, sc.max.Y)}, true
	case KeyDown:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: clampScrollAxis(prev.Y+keyScrollLineStep, sc.min.Y, sc.max.Y)}, true
	case KeyLeft:
		if !sc.canScrollX {
			return prev, false
		}
		return Point{X: clampScrollAxis(prev.X-keyScrollLineStep, sc.min.X, sc.max.X), Y: prev.Y}, true
	case KeyRight:
		if !sc.canScrollX {
			return prev, false
		}
		return Point{X: clampScrollAxis(prev.X+keyScrollLineStep, sc.min.X, sc.max.X), Y: prev.Y}, true
	case KeyPageUp:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: clampScrollAxis(prev.Y-pageY, sc.min.Y, sc.max.Y)}, true
	case KeyPageDown:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: clampScrollAxis(prev.Y+pageY, sc.min.Y, sc.max.Y)}, true
	case KeyHome:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: sc.min.Y}, true
	case KeyEnd:
		if !sc.canScrollY {
			return prev, false
		}
		return Point{X: prev.X, Y: sc.max.Y}, true
	default:
		return prev, false
	}
}

func isScrollKey(key KeyName) bool {
	switch key {
	case KeyUp, KeyDown, KeyLeft, KeyRight, KeyPageUp, KeyPageDown, KeyHome, KeyEnd:
		return true
	default:
		return false
	}
}

func (w *Window) dispatchKeyL5Scroll(t *treeStore, focusedID NodeID, ev KeyEvent) bool {
	if ev.Modifiers != ModifierNone || focusedID == 0 || !isScrollKey(ev.Key) {
		return false
	}
	fn := w.input.resolveLiveKeyTarget(focusedID)
	if fn == nil || fn.kind == kindEditableText {
		return false
	}
	for cur := fn; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable == 0 {
			continue
		}
		sc := cur.scrollCold()
		if sc == nil {
			continue
		}
		next, ok := keyScrollTargetOffset(ev.Key, sc)
		if ok && next != sc.offset {
			sc.offset = next
			clearVirtualScrollPinnedTarget(cur)
			t.markScrollOffsetDirty(cur)
			w.pipeline.markScrollPrevDirty(cur)
			w.scroll.offsetsDirty = true
			w.wakeIfNeedsNextFrame()
			return true
		}
		if ok && sc.chain == ScrollChainContain {
			return true
		}
	}
	return false
}
