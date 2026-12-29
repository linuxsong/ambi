package core

// RovingOrientation selects which arrow-key axes navigate items inside a RovingGroup.
type RovingOrientation uint8

const (
	// RovingHorizontal navigates with Left/Right (mirrored in RTL).
	RovingHorizontal RovingOrientation = iota
	// RovingVertical navigates with Up/Down.
	RovingVertical
	// RovingBoth navigates with Left/Right (mirrored in RTL) and Up/Down.
	RovingBoth
)

// RovingBoundary selects edge behavior when roving past the first or last item.
type RovingBoundary uint8

const (
	// RovingWrap wraps from the last item to the first and vice versa.
	RovingWrap RovingBoundary = iota
	// RovingStop stops at the boundary item while still consuming the matching arrow key.
	RovingStop
)

// RovingHomeEnd controls whether Home and End jump to the first and last item.
type RovingHomeEnd uint8

const (
	// RovingHomeEndEnabled handles unmodified Home/End inside the group.
	RovingHomeEndEnabled RovingHomeEnd = iota
	// RovingHomeEndDisabled leaves Home/End unhandled to bubble to enclosing scopes.
	RovingHomeEndDisabled
)

// RovingOptions configures a RovingGroup transparent focus wrapper.
type RovingOptions struct {
	Orientation RovingOrientation
	Boundary    RovingBoundary
	HomeEnd     RovingHomeEnd
	ActiveRef   *Ref
}

type rovingCold struct {
	opts        RovingOptions
	lastFocused NodeID
}

type rovingGroupElement struct {
	opts  RovingOptions
	child Element
}

func (*rovingGroupElement) isElement() {}

func (r *rovingGroupElement) isNilElem() bool { return r == nil }

func (r *rovingGroupElement) wrappedChild() Element {
	if r == nil {
		return nil
	}
	return r.child
}

func normalizeRovingOptions(opts RovingOptions) RovingOptions {
	if opts.Orientation > RovingBoth {
		opts.Orientation = RovingHorizontal
	}
	if opts.Boundary > RovingStop {
		opts.Boundary = RovingWrap
	}
	if opts.HomeEnd > RovingHomeEndDisabled {
		opts.HomeEnd = RovingHomeEndEnabled
	}
	return opts
}

// RovingGroup wraps child as a roving-tabindex focus group without creating an extra layout box.
// Valid empty single-slot subtrees return emptySlotSingleton with zero allocation;
// multi-element control flow is rejected during reconciliation via reconcileSingleRoot.
func RovingGroup(opts RovingOptions, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &rovingGroupElement{
		opts:  normalizeRovingOptions(opts),
		child: child,
	}
}

func syncNodeRoving(c *nodeCold, meta elemMeta) {
	if !meta.hasRoving {
		c.roving = nil
		return
	}
	if c.roving == nil {
		c.roving = &rovingCold{opts: meta.roving}
		return
	}
	// Update options in place so remembered lastFocused survives option-only changes.
	c.roving.opts = meta.roving
}

func nodeHasLiveRoving(n *RenderNode) bool {
	return n != nil &&
		!n.isOverlayHost() &&
		n.flags&(flagDead|flagHidden|flagDisabled) == 0 &&
		!nodeBlockedByOwnOverlay(n) &&
		n.cold != nil &&
		n.cold.roving != nil
}

func isActiveRovingGroup(n *RenderNode) bool {
	if !nodeHasLiveRoving(n) {
		return false
	}
	opts := n.cold.roving.opts
	if opts.ActiveRef != nil || opts.Orientation == RovingBoth {
		return true
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if !nodeHasLiveRoving(cur) {
			continue
		}
		return cur.cold.roving.opts.Orientation != opts.Orientation
	}
	return true
}

func rovingTabOwner(cur *RenderNode) *RenderNode {
	var owner *RenderNode
	for ; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			owner = cur
		}
	}
	return owner
}

func recordRovingFocus(t *treeStore, focusedID NodeID) {
	if t == nil || !focusedID.Valid() {
		return
	}
	for cur := t.arena.resolve(focusedID); cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			cur.cold.roving.lastFocused = focusedID
		}
	}
}

func rovingScanSkip(n *RenderNode) bool {
	return n == nil || n.flags&(flagDead|flagHidden|flagDisabled) != 0 || n.isOverlayHost()
}

func lookupTreeRef(t *treeStore, r *Ref, resolveRef func(*Ref) NodeID) NodeID {
	if resolveRef != nil {
		return resolveRef(r)
	}
	return t.refs[r]
}

func firstRovingSlot(t *treeStore, g, cur *RenderNode) *RenderNode {
	return firstRovingSlotWithLookup(t, g, cur, nil)
}

func firstRovingSlotWithLookup(t *treeStore, g, cur *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if rovingScanSkip(cur) {
		return nil
	}
	if cur != g && isActiveRovingGroup(cur) {
		return rovingStopWithLookup(t, cur, resolveRef)
	}
	if canReceiveFocus(t, cur) {
		return cur
	}
	for _, ch := range cur.children {
		if slot := firstRovingSlotWithLookup(t, g, ch, resolveRef); slot != nil {
			return slot
		}
	}
	return nil
}

func rovingStop(t *treeStore, g *RenderNode) *RenderNode {
	return rovingStopWithLookup(t, g, nil)
}

func firstRovingSlotForFKAWithLookup(t *treeStore, g, cur *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if rovingScanSkip(cur) {
		return nil
	}
	if cur != g && isActiveRovingGroup(cur) {
		return rovingStopForFKAWithLookup(t, cur, resolveRef)
	}
	if canReceiveFocus(t, cur) && isNodeFKAExempt(cur) {
		return cur
	}
	for _, ch := range cur.children {
		if slot := firstRovingSlotForFKAWithLookup(t, g, ch, resolveRef); slot != nil {
			return slot
		}
	}
	return nil
}

func exemptRovingAncestor(t *treeStore, g, node *RenderNode) *RenderNode {
	if node == g {
		return nil
	}
	for cur := node.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if canReceiveFocus(t, cur) && isNodeFKAExempt(cur) {
			return cur
		}
		if cur == g {
			break
		}
	}
	return nil
}

func directActiveSubRovingGroup(g, node *RenderNode) *RenderNode {
	var directSub *RenderNode
	for cur := node; cur != nil && cur != g; cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			directSub = cur
		}
	}
	return directSub
}

func rovingStopForFKAWithLookup(t *treeStore, g *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	stop := rovingStopWithLookup(t, g, resolveRef)
	if stop == nil {
		return nil
	}
	if isNodeFKAExempt(stop) {
		return stop
	}
	if anc := exemptRovingAncestor(t, g, stop); anc != nil {
		return anc
	}
	if directSub := directActiveSubRovingGroup(g, stop); directSub != nil {
		if subStop := rovingStopForFKAWithLookup(t, directSub, resolveRef); subStop != nil {
			return subStop
		}
	}
	return firstRovingSlotForFKAWithLookup(t, g, g, resolveRef)
}

func rovingStopForFKA(t *treeStore, g *RenderNode) *RenderNode {
	return rovingStopForFKAWithLookup(t, g, nil)
}

func effectiveRovingStopWithLookup(t *treeStore, g *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if isFullKeyboardAccessEnabled(t) {
		return rovingStopWithLookup(t, g, resolveRef)
	}
	return rovingStopForFKAWithLookup(t, g, resolveRef)
}

func rovingStopWithLookup(t *treeStore, g *RenderNode, resolveRef func(*Ref) NodeID) *RenderNode {
	if t == nil || !nodeHasLiveRoving(g) {
		return nil
	}
	rc := g.cold.roving
	if ref := rc.opts.ActiveRef; ref != nil {
		// Read refs via lookupTreeRef to avoid ActiveRef.NodeID() lifecycle checks and cross-window leaks.
		if id := lookupTreeRef(t, ref, resolveRef); id.Valid() {
			if target := t.arena.resolve(id); target != nil && isSameLayerDescendantOrSelf(target, g) && canReceiveFocus(t, target) {
				return target
			}
		}
	}
	if cand := t.arena.resolve(rc.lastFocused); cand != nil && isSameLayerDescendantOrSelf(cand, g) {
		if directSub := directActiveSubRovingGroup(g, cand); directSub != nil {
			if stop := rovingStopWithLookup(t, directSub, resolveRef); stop != nil {
				return stop
			}
		} else if canReceiveFocus(t, cand) {
			return cand
		}
	}
	if resolveRef == nil {
		return firstRovingSlot(t, g, g)
	}
	return firstRovingSlotWithLookup(t, g, g, resolveRef)
}

type rovingCommand uint8

const (
	rovingCmdNone rovingCommand = iota
	rovingCmdPrev
	rovingCmdNext
	rovingCmdFirst
	rovingCmdLast
)

func resolveRovingCommand(opts RovingOptions, dir LayoutDirection, ev KeyEvent) rovingCommand {
	if ev.Modifiers != ModifierNone {
		return rovingCmdNone
	}
	if ev.Key == KeyHome && opts.HomeEnd == RovingHomeEndEnabled {
		return rovingCmdFirst
	}
	if ev.Key == KeyEnd && opts.HomeEnd == RovingHomeEndEnabled {
		return rovingCmdLast
	}
	if opts.Orientation == RovingHorizontal || opts.Orientation == RovingBoth {
		rtl := dir == LayoutDirectionRightToLeft
		if ev.Key == KeyLeft {
			if rtl {
				return rovingCmdNext
			}
			return rovingCmdPrev
		}
		if ev.Key == KeyRight {
			if rtl {
				return rovingCmdPrev
			}
			return rovingCmdNext
		}
	}
	if opts.Orientation == RovingVertical || opts.Orientation == RovingBoth {
		if ev.Key == KeyUp {
			return rovingCmdPrev
		}
		if ev.Key == KeyDown {
			return rovingCmdNext
		}
	}
	return rovingCmdNone
}

type rovingArrowScan struct {
	focused     *RenderNode
	first       *RenderNode
	prev        *RenderNode
	after       *RenderNode
	last        *RenderNode
	matchedSlot *RenderNode
	matched     bool
}

func (st *rovingArrowScan) visit(slot, subGroup *RenderNode) {
	if st.first == nil {
		st.first = slot
	}
	if st.matched && st.after == nil {
		st.after = slot
	}
	if slot == st.focused || (subGroup != nil && isSameLayerDescendantOrSelf(st.focused, subGroup)) {
		st.matched = true
		st.matchedSlot = slot
		st.prev = st.last
	}
	st.last = slot
}

func scanRovingArrow(t *treeStore, g, cur *RenderNode, st *rovingArrowScan) {
	if rovingScanSkip(cur) {
		return
	}
	if cur != g && isActiveRovingGroup(cur) {
		if stop := rovingStop(t, cur); stop != nil {
			st.visit(stop, cur)
		}
		return
	}
	if canReceiveFocus(t, cur) {
		st.visit(cur, nil)
	}
	for _, ch := range cur.children {
		scanRovingArrow(t, g, ch, st)
	}
}

func pickRovingTarget(st rovingArrowScan, cmd rovingCommand, boundary RovingBoundary) *RenderNode {
	switch cmd {
	case rovingCmdFirst:
		return st.first
	case rovingCmdLast:
		return st.last
	case rovingCmdNext:
		if st.after != nil {
			return st.after
		}
		if boundary == RovingWrap {
			return st.first
		}
		return st.last
	case rovingCmdPrev:
		if st.prev != nil {
			return st.prev
		}
		if boundary == RovingWrap {
			return st.last
		}
		return st.first
	default:
		return nil
	}
}

func (w *Window) handleRovingGroupKey(t *treeStore, g, from *RenderNode, ev KeyEvent) bool {
	if !isActiveRovingGroup(g) || from == nil {
		return false
	}
	opts := g.cold.roving.opts
	cmd := resolveRovingCommand(opts, g.effectiveLayoutDir(), ev)
	if cmd == rovingCmdNone {
		return false
	}
	st := rovingArrowScan{focused: from}
	scanRovingArrow(t, g, g, &st)
	if !st.matched {
		return false
	}
	next := pickRovingTarget(st, cmd, opts.Boundary)
	// Consume in place without calling requestFocusNode so focusVisible is preserved
	// and nested subgroups whose focus differs from ActiveRef are never pulled back.
	if next == st.matchedSlot {
		return true
	}
	w.requestFocusNode(next.id)
	return true
}

type rovingSlotCollector struct {
	focused  *RenderNode
	items    []NodeID
	lostSlot NodeID
	fka      bool
}

func recordFKALostSlot(t *treeStore, g *RenderNode, sc *rovingSlotCollector) {
	if anc := exemptRovingAncestor(t, g, sc.focused); anc != nil {
		sc.lostSlot = anc.id
		return
	}
	sc.items = append(sc.items, sc.focused.id)
	sc.lostSlot = sc.focused.id
}

func scanRovingSlots(t *treeStore, g, cur *RenderNode, sc *rovingSlotCollector, resolveRef func(*Ref) NodeID) {
	if rovingScanSkip(cur) {
		return
	}
	if cur != g && isActiveRovingGroup(cur) {
		if stop := effectiveRovingStopWithLookup(t, cur, resolveRef); stop != nil {
			sc.items = append(sc.items, stop.id)
			if stop == sc.focused || (sc.focused != nil && isSameLayerDescendantOrSelf(sc.focused, cur)) {
				sc.lostSlot = stop.id
			}
		} else if !sc.fka && sc.focused != nil && isSameLayerDescendantOrSelf(sc.focused, cur) {
			recordFKALostSlot(t, g, sc)
		}
		return
	}
	if canReceiveFocus(t, cur) {
		if sc.fka || isNodeFKAExempt(cur) {
			sc.items = append(sc.items, cur.id)
			if cur == sc.focused {
				sc.lostSlot = cur.id
			}
		} else if cur == sc.focused {
			recordFKALostSlot(t, g, sc)
		}
	}
	for _, ch := range cur.children {
		scanRovingSlots(t, g, ch, sc, resolveRef)
	}
}

func collectRovingSlotIDs(t *treeStore, g, cur *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	sc := rovingSlotCollector{items: dst, fka: isFullKeyboardAccessEnabled(t)}
	scanRovingSlots(t, g, cur, &sc, resolveRef)
	return sc.items
}

func capturePreFrameRovingScopes(t *treeStore, focused *RenderNode, dst []prevRovingScope) []prevRovingScope {
	for cur := focused; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if !isActiveRovingGroup(cur) {
			continue
		}
		sc := rovingSlotCollector{focused: focused, fka: isFullKeyboardAccessEnabled(t)}
		scanRovingSlots(t, cur, cur, &sc, nil)
		dst = append(dst, prevRovingScope{
			groupID:  cur.id,
			items:    sc.items,
			lostSlot: sc.lostSlot,
		})
	}
	return dst
}

var (
	_ Element            = (*rovingGroupElement)(nil)
	_ nilCheckable       = (*rovingGroupElement)(nil)
	_ transparentWrapper = (*rovingGroupElement)(nil)
)
