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
	Orientation    RovingOrientation
	Boundary       RovingBoundary
	HomeEnd        RovingHomeEnd
	ActivateOnMove bool
	ActiveRef      *Ref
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

type rovingActiveElement struct {
	child Element
}

func (*rovingActiveElement) isElement() {}

func (r *rovingActiveElement) isNilElem() bool { return r == nil }

func (r *rovingActiveElement) wrappedChild() Element {
	if r == nil {
		return nil
	}
	return r.child
}

// RovingActive marks child as the preferred roving tab-stop slot inside its
// enclosing RovingGroup when ActiveRef is unset, without creating a RenderNode
// or allocating nodeCold. Empty single-slot subtrees return emptySlotSingleton.
func RovingActive(child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &rovingActiveElement{child: child}
}

var (
	_ Element            = (*rovingActiveElement)(nil)
	_ nilCheckable       = (*rovingActiveElement)(nil)
	_ transparentWrapper = (*rovingActiveElement)(nil)
)

type rovingExcludeElement struct {
	child Element
}

func (*rovingExcludeElement) isElement() {}

func (r *rovingExcludeElement) isNilElem() bool { return r == nil }

func (r *rovingExcludeElement) wrappedChild() Element {
	if r == nil {
		return nil
	}
	return r.child
}

// RovingExclude excludes child and its entire subtree from every enclosing
// RovingGroup without creating a RenderNode or allocating nodeCold. Empty
// single-slot subtrees return emptySlotSingleton.
func RovingExclude(child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &rovingExcludeElement{child: child}
}

var (
	_ Element            = (*rovingExcludeElement)(nil)
	_ nilCheckable       = (*rovingExcludeElement)(nil)
	_ transparentWrapper = (*rovingExcludeElement)(nil)
)

func rovingExcludedBoundary(g, cur *RenderNode) bool {
	return cur != g && cur.flags&flagRovingExcluded != 0
}

func isStrictRovingDescendant(cur, g *RenderNode) bool {
	if cur == nil || g == nil {
		return false
	}
	if cur == g {
		return true
	}
	if cur.flags&flagRovingExcluded != 0 {
		return false
	}
	for p := cur.parentPtr; p != nil && !p.isOverlayHost(); p = p.parentPtr {
		if p == g {
			return true
		}
		if p.flags&flagRovingExcluded != 0 {
			return false
		}
	}
	return false
}

func rovingScanSkipUnder(g, cur *RenderNode) bool {
	return rovingScanSkip(cur) || rovingExcludedBoundary(g, cur)
}

func rovingHasExcludedDescendant(n *RenderNode) bool {
	return n.below&subRovingExcluded != 0 || n.dirty&(dirtySummary|subDirtySummary) != 0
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
	return !nodeFocusPruned(n) &&
		!n.isOverlayHost() &&
		!nodeBlockedByOwnOverlay(n) &&
		n.cold != nil &&
		n.cold.roving != nil
}

func rovingActiveDescendantPrunable(n *RenderNode) bool {
	return n.below&subRovingActive == 0 && n.dirty&(dirtySummary|subDirtySummary) == 0
}

func nodeHasOwnRovingActive(n *RenderNode) bool {
	if rovingActiveDescendantPrunable(n) {
		return false
	}
	return subtreeHasOwnRovingActive(n.children, false)
}

func subtreeHasOwnRovingActive(children []*RenderNode, inheritedActive bool) bool {
	for _, ch := range children {
		if rovingScanSkip(ch) || ch.flags&flagRovingExcluded != 0 {
			continue
		}
		activeHere := inheritedActive || ch.flags&flagRovingActive != 0
		if !activeHere && nodeHasLiveRoving(ch) {
			continue
		}
		if activeHere && isTabStopUnblockedByModal(ch) {
			return true
		}
		if !activeHere && rovingActiveDescendantPrunable(ch) {
			continue
		}
		if subtreeHasOwnRovingActive(ch.children, activeHere) {
			return true
		}
	}
	return false
}

func isActiveRovingGroup(n *RenderNode) bool {
	if !nodeHasLiveRoving(n) {
		return false
	}
	opts := n.cold.roving.opts
	if opts.ActiveRef != nil || opts.Orientation == RovingBoth || nodeHasOwnRovingActive(n) {
		return true
	}
	if n.flags&flagRovingExcluded != 0 {
		return true
	}
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if nodeHasLiveRoving(cur) {
			return cur.cold.roving.opts.Orientation != opts.Orientation ||
				cur.cold.roving.opts.ActivateOnMove != opts.ActivateOnMove
		}
		if cur.flags&flagRovingExcluded != 0 {
			break
		}
	}
	return true
}

func rovingTabOwner(cur *RenderNode) *RenderNode {
	var owner *RenderNode
	for ; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			owner = cur
		}
		if cur.flags&flagRovingExcluded != 0 {
			break
		}
	}
	return owner
}

func rovingRestoreOwner(cur *RenderNode) *RenderNode {
	if cur == nil {
		return nil
	}
	if owner := rovingTabOwner(cur); owner != nil {
		return owner
	}
	for p := cur.parentPtr; p != nil && !p.isOverlayHost(); p = p.parentPtr {
		if isActiveRovingGroup(p) {
			if owner := rovingTabOwner(p); owner != nil {
				return owner
			}
			return p
		}
	}
	return nil
}

func recordRovingFocus(t *treeStore, focusedID NodeID) {
	if t == nil || !focusedID.Valid() {
		return
	}
	focused := t.arena.resolve(focusedID)
	if !isTabStop(t, focused) {
		return
	}
	for cur := focused; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			cur.cold.roving.lastFocused = focusedID
		}
		if cur.flags&flagRovingExcluded != 0 {
			break
		}
	}
}

func rovingScanSkip(n *RenderNode) bool {
	return nodeFocusPruned(n) || n.isOverlayHost()
}

func firstRovingActiveSlot(t *treeStore, g, cur *RenderNode, inheritedActive bool, resolveRef func(*Ref) NodeID) *RenderNode {
	if rovingScanSkipUnder(g, cur) {
		return nil
	}
	// Never treat an outer RovingActive(g) annotation as an inner slot anchor for g itself.
	ownActive := cur != g && cur.flags&flagRovingActive != 0
	activeHere := inheritedActive || ownActive
	if cur != g && isActiveRovingGroup(cur) {
		// Strict encapsulation: delegate to an independent active subgroup ONLY when
		// g itself (or an enclosing wrapper inside g) explicitly marked cur with
		// RovingActive(cur). A subgroup's internal RovingActive(child) belongs strictly
		// to that subgroup and never hijacks g's lastFocused or g's own RovingActive.
		if activeHere {
			return rovingStopWithLookup(t, cur, resolveRef)
		}
		return nil
	}
	if activeHere && isTabStop(t, cur) {
		return cur
	}
	if !activeHere && rovingActiveDescendantPrunable(cur) {
		return nil
	}
	for _, ch := range cur.children {
		if slot := firstRovingActiveSlot(t, g, ch, activeHere, resolveRef); slot != nil {
			return slot
		}
	}
	return nil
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
	if rovingScanSkipUnder(g, cur) {
		return nil
	}
	if cur != g && isActiveRovingGroup(cur) {
		return rovingStopWithLookup(t, cur, resolveRef)
	}
	if isTabStop(t, cur) {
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
	if rovingScanSkipUnder(g, cur) {
		return nil
	}
	if cur != g && isActiveRovingGroup(cur) {
		return rovingStopForFKAWithLookup(t, cur, resolveRef)
	}
	if isTabStop(t, cur) && isNodeFKAExempt(cur) {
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
	if !isStrictRovingDescendant(node, g) || node == g {
		return nil
	}
	for cur := node.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if rovingExcludedBoundary(g, cur) {
			return nil
		}
		if isTabStop(t, cur) && isNodeFKAExempt(cur) {
			return cur
		}
		if cur == g {
			break
		}
	}
	return nil
}

func directActiveSubRovingGroup(g, node *RenderNode) *RenderNode {
	if !isStrictRovingDescendant(node, g) {
		return nil
	}
	var directSub *RenderNode
	for cur := node; cur != nil && cur != g; cur = cur.parentPtr {
		if rovingExcludedBoundary(g, cur) {
			return nil
		}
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
			if target := t.arena.resolve(id); target != nil && isStrictRovingDescendant(target, g) && isTabStop(t, target) {
				return target
			}
		}
	}
	if activeSlot := firstRovingActiveSlot(t, g, g, false, resolveRef); activeSlot != nil {
		return activeSlot
	}
	if cand := t.arena.resolve(rc.lastFocused); cand != nil && isStrictRovingDescendant(cand, g) {
		if directSub := directActiveSubRovingGroup(g, cand); directSub != nil {
			if stop := rovingStopWithLookup(t, directSub, resolveRef); stop != nil {
				return stop
			}
		} else if isTabStop(t, cand) {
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

type rovingSlotHit struct {
	node         *RenderNode
	fromSubGroup bool
}

type rovingArrowScan struct {
	focused     *RenderNode
	first       rovingSlotHit
	prev        rovingSlotHit
	after       rovingSlotHit
	last        rovingSlotHit
	matchedSlot rovingSlotHit
	matched     bool
}

func (st *rovingArrowScan) visit(slot, subGroup *RenderNode) {
	hit := rovingSlotHit{node: slot, fromSubGroup: subGroup != nil}
	if st.first.node == nil {
		st.first = hit
	}
	if st.matched && st.after.node == nil {
		st.after = hit
	}
	if slot == st.focused || (subGroup != nil && isStrictRovingDescendant(st.focused, subGroup)) {
		st.matched = true
		st.matchedSlot = hit
		st.prev = st.last
	}
	st.last = hit
}

func scanRovingArrow(t *treeStore, g, cur *RenderNode, st *rovingArrowScan) {
	if rovingScanSkipUnder(g, cur) {
		return
	}
	if cur != g && isActiveRovingGroup(cur) {
		if stop := rovingStop(t, cur); stop != nil {
			st.visit(stop, cur)
		}
		return
	}
	if isTabStop(t, cur) {
		st.visit(cur, nil)
	}
	for _, ch := range cur.children {
		scanRovingArrow(t, g, ch, st)
	}
}

func pickRovingTarget(st rovingArrowScan, cmd rovingCommand, boundary RovingBoundary) rovingSlotHit {
	switch cmd {
	case rovingCmdFirst:
		return st.first
	case rovingCmdLast:
		return st.last
	case rovingCmdNext:
		if st.after.node != nil {
			return st.after
		}
		if boundary == RovingWrap {
			return st.first
		}
		return st.last
	case rovingCmdPrev:
		if st.prev.node != nil {
			return st.prev
		}
		if boundary == RovingWrap {
			return st.last
		}
		return st.first
	default:
		return rovingSlotHit{}
	}
}

func rovingDirectOwner(n *RenderNode) *RenderNode {
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			return cur
		}
		if cur.flags&flagRovingExcluded != 0 {
			break
		}
	}
	return nil
}

func resolvePendingRovingActivateTarget(t *treeStore, groupID, targetID NodeID) *RenderNode {
	if t == nil || !groupID.Valid() || !targetID.Valid() {
		return nil
	}
	groupNode := t.arena.resolve(groupID)
	if !isActiveRovingGroup(groupNode) || !groupNode.cold.roving.opts.ActivateOnMove {
		return nil
	}
	targetNode := t.arena.resolve(targetID)
	if targetNode == nil || rovingDirectOwner(targetNode) != groupNode {
		return nil
	}
	if !nodeEligibleForKeyInput(t, targetNode) || nodeActivationBlocked(targetNode) || !keyActivatable(t, targetNode) {
		return nil
	}
	return targetNode
}

func (w *Window) runPendingRovingActivate(groupID, targetID NodeID, expectedSeq, expectedGen uint64) {
	if w == nil || w.closed || !w.isVisibleActive() || w.pipeline == nil || w.pipeline.tree == nil {
		return
	}
	if w.focus.nodeID != targetID ||
		w.focus.pending.kind != focusIntentNone ||
		w.focus.pendingSeq != expectedSeq ||
		w.focus.pendingRovingActivate.gen != expectedGen {
		return
	}
	t := w.pipeline.tree
	target := resolvePendingRovingActivateTarget(t, groupID, targetID)
	if target == nil {
		return
	}
	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	r := &w.input
	prevKind := r.enterInputDispatchWithKind(inputKindKey, 0, PointerMouse, 0, PointerButtonNone)
	completed := false
	defer func() {
		w.finishInputDispatch(completed)
		r.popInputKind(prevKind)
	}()
	epoch := r.nextActionEpoch()
	prevEpoch := r.pushActionEpoch(epoch)
	defer r.popActionEpoch(prevEpoch)
	suppress := r.dismissOverlaysForActivation(t, target, epoch)
	if r.dispatchRevoked() ||
		suppress ||
		w.focus.pendingSeq != expectedSeq ||
		w.focus.pendingRovingActivate.gen != expectedGen ||
		w.focus.nodeID != targetID {
		completed = true
		return
	}
	target = resolvePendingRovingActivateTarget(t, groupID, targetID)
	if target == nil {
		completed = true
		return
	}
	r.activateNodeCore(t, target, true)
	completed = true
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
	// If an earlier key in the same pre-frame batch queued a pending focus or
	// ActivateOnMove transaction, cancel it so returning to the current slot wins.
	if next.node == st.matchedSlot.node {
		if w.focus.pending.kind != focusIntentNone || w.focus.pendingRovingActivate.active {
			w.focus.pending = pendingFocusIntent{}
			w.focus.pendingSeq++
			w.focus.pendingRovingActivate.invalidate()
		}
		return true
	}
	seqBefore := w.focus.pendingSeq
	w.requestFocusNode(next.node.id)
	if opts.ActivateOnMove && !next.fromSubGroup && w.focus.pendingSeq != seqBefore {
		w.focus.pendingRovingActivate.active = true
		w.focus.pendingRovingActivate.expectedSeq = w.focus.pendingSeq
		w.focus.pendingRovingActivate.groupID = g.id
		w.focus.pendingRovingActivate.targetID = next.node.id
	}
	return true
}

type rovingSlotCollector struct {
	focused       *RenderNode
	items         []NodeID
	lostSlot      NodeID
	lostInsertIdx int
	fka           bool
}

func recordLostRovingAnchor(t *treeStore, g *RenderNode, sc *rovingSlotCollector) {
	if !sc.fka {
		if anc := exemptRovingAncestor(t, g, sc.focused); anc != nil {
			sc.lostSlot = anc.id
			return
		}
	}
	if sc.lostInsertIdx < 0 {
		sc.lostInsertIdx = len(sc.items)
	}
}

func scanRovingSlots(t *treeStore, g, cur *RenderNode, sc *rovingSlotCollector, resolveRef func(*Ref) NodeID) {
	if rovingScanSkipUnder(g, cur) {
		return
	}
	if cur != g && isActiveRovingGroup(cur) {
		if stop := effectiveRovingStopWithLookup(t, cur, resolveRef); stop != nil {
			sc.items = append(sc.items, stop.id)
			if stop == sc.focused || (sc.focused != nil && isStrictRovingDescendant(sc.focused, cur)) {
				sc.lostSlot = stop.id
			}
		} else if sc.focused != nil && isStrictRovingDescendant(sc.focused, cur) {
			recordLostRovingAnchor(t, g, sc)
		}
		return
	}
	if isTabStop(t, cur) {
		if sc.fka || isNodeFKAExempt(cur) {
			sc.items = append(sc.items, cur.id)
			if cur == sc.focused {
				sc.lostSlot = cur.id
			}
		} else if cur == sc.focused {
			recordLostRovingAnchor(t, g, sc)
		}
	} else if cur == sc.focused {
		recordLostRovingAnchor(t, g, sc)
	}
	for _, ch := range cur.children {
		scanRovingSlots(t, g, ch, sc, resolveRef)
	}
}

func collectRovingSlotIDs(t *treeStore, g, cur *RenderNode, dst []NodeID, resolveRef func(*Ref) NodeID) []NodeID {
	sc := rovingSlotCollector{items: dst, lostInsertIdx: -1, fka: isFullKeyboardAccessEnabled(t)}
	scanRovingSlots(t, g, cur, &sc, resolveRef)
	return sc.items
}

func capturePreFrameRovingScopes(t *treeStore, focused *RenderNode, dst []prevRovingScope) []prevRovingScope {
	for cur := focused; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if isActiveRovingGroup(cur) {
			sc := rovingSlotCollector{focused: focused, lostInsertIdx: -1, fka: isFullKeyboardAccessEnabled(t)}
			scanRovingSlots(t, cur, cur, &sc, nil)
			dst = append(dst, prevRovingScope{
				groupID:       cur.id,
				items:         sc.items,
				lostSlot:      sc.lostSlot,
				lostInsertIdx: sc.lostInsertIdx,
			})
		}
		if cur.flags&flagRovingExcluded != 0 {
			break
		}
	}
	return dst
}

var (
	_ Element            = (*rovingGroupElement)(nil)
	_ nilCheckable       = (*rovingGroupElement)(nil)
	_ transparentWrapper = (*rovingGroupElement)(nil)
)
