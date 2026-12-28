package core

import (
	"math"
	"slices"
)

const (
	pinnedTwoSidedMinCenterGap float64 = 80
	pinnedShadowMaxWidth       float32 = 6
	pinnedEdgeSeparatorWidth   float32 = 1
)

// PinnedRowSpec configures a partitioned sticky-X horizontal row bound to a
// same-layer ancestor horizontal scroll container.
//
// Sticky clamping semantics (D4475 / D4661 #2):
//   - Single-sided pinning (only StartCount > 0 or only EndCount > 0) sticks
//     continuously along the full row content box (rowCB) with NO 80 px viewport
//     threshold.
//   - Two-sided pinning (both StartCount > 0 and EndCount > 0) enforces strict
//     non-overlap and partition order (start <= center <= end): static zones must
//     lie strictly inside rowCB without overlap (leftStaticMaxX <= rightStaticMinX),
//     and requires leftW + rightW + 80 <= srcPadBox.Width (center safety band);
//     left clamps at min(rowMaxX, rightStaticMinX) and right clamps at
//     max(rowMinX, leftStaticMaxX) under exact physical scene-transform bounds.
//     Fill rowCB with JustifySpaceBetween or FlexGrow(1) on center content to keep
//     both zones anchored at opposite edges of a wide row.
//
// Size: exact 48 B (64-bit), ptrdata == 8 B.
type PinnedRowSpec struct {
	ScrollSource *Ref  // lazy-resolved same-layer ancestor horizontal scroll container
	StartCount   int   // leading pinned reconciled children count (<0 normalized to 0)
	EndCount     int   // trailing pinned reconciled children count (<0 normalized to 0)
	PinSurface   Color // unified ADR-130 Color backdrop for pinned zones
	PinShadow    bool  // draw edge separator + gradient shadow when scrolled
}

// PinnedRowElement describes a horizontal pinned-column row container.
// Exact 184 B (<= 192 B cap). Implements Element and nilCheckable.
// Default style: pinnedRowSpec (FlexDirection Row, default Stretch cross-axis alignment).
type PinnedRowElement struct {
	children  []Element
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	interact  *divInteract
	id        string
	scopeID   string
	key       string
	globalKey GlobalKey
	spec      PinnedRowSpec
	hasKey    bool
	private   bool
	disabled  bool
	focusable bool
}

func (*PinnedRowElement) isElement() {}

func (r *PinnedRowElement) isNilElem() bool { return r == nil }

// PinnedRow constructs a horizontal sticky-column row element preserving all
// logical child slots including nil entries.
func PinnedRow(spec PinnedRowSpec, children ...Element) *PinnedRowElement {
	return &PinnedRowElement{
		children: children,
		style:    styleChain{s0: pinnedRowSpec},
		spec:     spec,
	}
}

// Style appends immutable styles left-to-right onto r, skipping zero styles.
func (r *PinnedRowElement) Style(styles ...Style) *PinnedRowElement {
	if r == nil {
		return nil
	}
	for _, s := range styles {
		r.style.appendStyle(s)
	}
	return r
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (r *PinnedRowElement) Paint(b PaintBindings) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if b.isEmpty() {
		r.paint = nil
		return r
	}
	cp := b
	r.paint = &cp
	return r
}

// Ref binds ref to the reconciled NodeID of this row.
func (r *PinnedRowElement) Ref(ref *Ref) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.ref = ref
	return r
}

// ID sets the explicit external node ID of this row.
func (r *PinnedRowElement) ID(id string) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.id = id
	return r
}

// ScopeID establishes a descendant semantic path namespace on this row.
func (r *PinnedRowElement) ScopeID(scope string) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.scopeID = scope
	return r
}

// Key sets the explicit reconciliation key (allowing '/') of this row.
func (r *PinnedRowElement) Key(key string) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.key = key
	r.hasKey = true
	return r
}

// GlobalKey sets the cross-parent migration key of this row.
func (r *PinnedRowElement) GlobalKey(key GlobalKey) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.globalKey = key
	return r
}

// Private marks this row and its descendants as privacy-sensitive.
func (r *PinnedRowElement) Private() *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.private = true
	return r
}

// Disabled sets whether this row and its descendants are explicitly disabled.
func (r *PinnedRowElement) Disabled(disabled bool) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.disabled = disabled
	return r
}

// Child appends el to r while preserving nil and emptySlotSingleton logical slots.
func (r *PinnedRowElement) Child(el Element) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.children = append(r.children, el)
	return r
}

// Children appends children to r while preserving nil and emptySlotSingleton logical slots.
func (r *PinnedRowElement) Children(children ...Element) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.children = append(r.children, children...)
	return r
}

// Focusable sets whether this row opts into keyboard focus.
func (r *PinnedRowElement) Focusable(v bool) *PinnedRowElement {
	if r == nil {
		return nil
	}
	r.focusable = v
	return r
}

func (r *PinnedRowElement) ensureInteract() *divInteract {
	if r.interact == nil {
		r.interact = &divInteract{}
	}
	return r.interact
}

func (r *PinnedRowElement) pruneInteract() {
	if r.interact.isEmpty() {
		r.interact = nil
	}
}

// OnClick sets the primary click callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnClick(fn func(cx *Cx)) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onClick = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnDoubleClick sets the primary double-click callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnDoubleClick(fn func(cx *Cx)) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onDoubleClick = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnPointer sets the pointer event callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnPointer(fn PointerHandler) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onPointer = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnDrag sets the semantic drag callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnDrag(fn DragHandler) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onDrag = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnContextMenu sets the context-menu callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnContextMenu(fn ContextMenuHandler) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onContextMenu = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnKeyDown sets the key-down callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnKeyDown(fn KeyHandler) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onKeyDown = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// OnWheel sets the wheel event callback for this row; passing nil clears it.
func (r *PinnedRowElement) OnWheel(fn WheelHandler) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && r.interact == nil {
		return r
	}
	r.ensureInteract().onWheel = fn
	if fn == nil {
		r.pruneInteract()
	}
	return r
}

// On appends a valid action handler to this row in declaration order.
func (r *PinnedRowElement) On(h ActionHandler) *PinnedRowElement {
	if r == nil || !h.valid() {
		return r
	}
	di := r.ensureInteract()
	di.actionHandlers = append(di.actionHandlers, h)
	return r
}

// Action attaches a single trigger ActionCall to this row; passing nil or
// an unnamed ActionCall clears it.
func (r *PinnedRowElement) Action(call ActionCall) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if isEmptyActionCall(call) {
		if r.interact != nil {
			r.interact.actionCall = nil
			r.pruneInteract()
		}
		return r
	}
	r.ensureInteract().actionCall = call
	return r
}

func (r *PinnedRowElement) ensureObserverConfig() *divObserverConfig {
	di := r.ensureInteract()
	if di.observer == nil {
		di.observer = &divObserverConfig{}
	}
	return di.observer
}

func (r *PinnedRowElement) pruneObserverConfig() {
	if r.interact == nil {
		return
	}
	if r.interact.observer.isEmpty() {
		r.interact.observer = nil
	}
	r.pruneInteract()
}

// OnSizeChange registers a post-commit border-box size observer on r.
func (r *PinnedRowElement) OnSizeChange(fn func(cx *Cx, size Size)) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil && (r.interact == nil || r.interact.observer == nil) {
		return r
	}
	r.ensureObserverConfig().onSizeChange = fn
	if fn == nil {
		r.pruneObserverConfig()
	}
	return r
}

// OnVisibilityChange registers a post-commit viewport visibility observer on r.
func (r *PinnedRowElement) OnVisibilityChange(opts VisibilityOptions, fn func(cx *Cx, info VisibilityInfo)) *PinnedRowElement {
	if r == nil {
		return nil
	}
	if fn == nil {
		if r.interact == nil || r.interact.observer == nil {
			return r
		}
		r.interact.observer.onVisibility = nil
		r.interact.observer.visOpts = VisibilityOptions{}
		r.pruneObserverConfig()
		return r
	}
	oc := r.ensureObserverConfig()
	oc.onVisibility = fn
	oc.visOpts = opts
	return r
}

var (
	_ Element      = (*PinnedRowElement)(nil)
	_ nilCheckable = (*PinnedRowElement)(nil)
)

type pinnedRowZone uint8

const (
	pinnedZoneCenter pinnedRowZone = iota
	pinnedZoneStart
	pinnedZoneEnd
)

// pinnedRowGeom stores pure pointer-free static partition geometry derived
// during domain binding sync.
type pinnedRowGeom struct {
	startEndIdx      int
	endStartIdx      int
	overflowedCounts bool
	hasStart         bool
	hasEnd           bool
	startIsRight     bool
	startMinX        float32
	startMaxX        float32
	endMinX          float32
	endMaxX          float32
	startW           float32
	endW             float32
}

func (g pinnedRowGeom) physicalLeft() (ok bool, minX, maxX, width float32) {
	if g.startIsRight {
		return g.hasEnd, g.endMinX, g.endMaxX, g.endW
	}
	return g.hasStart, g.startMinX, g.startMaxX, g.startW
}

func (g pinnedRowGeom) physicalRight() (ok bool, minX, maxX, width float32) {
	if g.startIsRight {
		return g.hasStart, g.startMinX, g.startMaxX, g.startW
	}
	return g.hasEnd, g.endMinX, g.endMaxX, g.endW
}

// pinnedPrevProjection snapshots the committed previous-frame binding and
// same-layer scroll/pinned ancestor chain for pre-frame coordinate queries.
type pinnedPrevProjection struct {
	valid     bool
	sourceID  NodeID
	geom      pinnedRowGeom
	rowCB     Rect
	srcPadBox Rect
	srcMinX   float32
	srcMaxX   float32
	scale     float32
	ancCount  uint8
	ancInline [4]NodeID
	ancExtra  []NodeID
}

func (pp *pinnedPrevProjection) ancestorLen() int {
	return int(pp.ancCount) + len(pp.ancExtra)
}

func (pp *pinnedPrevProjection) ancestorAt(idx int) NodeID {
	if idx < int(pp.ancCount) {
		return pp.ancInline[idx]
	}
	return pp.ancExtra[idx-int(pp.ancCount)]
}

func (pp *pinnedPrevProjection) appendAncestor(id NodeID) {
	if int(pp.ancCount) < len(pp.ancInline) {
		pp.ancInline[pp.ancCount] = id
		pp.ancCount++
		return
	}
	pp.ancExtra = append(pp.ancExtra, id)
}

func (pp *pinnedPrevProjection) matchesCurrent(tree *treeStore, row *RenderNode, sourceID NodeID, geom pinnedRowGeom, scale float32) bool {
	if !pp.valid {
		return false
	}
	if sourceID == 0 || row.flags&flagHidden != 0 {
		return pp.sourceID == 0
	}
	if pp.sourceID != sourceID || pp.geom != geom || pp.scale != scale {
		return false
	}
	src := tree.arena.resolve(sourceID)
	if src == nil || src.flags&flagDead != 0 {
		return false
	}
	sc := src.scrollCold()
	if sc == nil {
		return false
	}
	if pp.rowCB != rowContentBox(row) || pp.srcPadBox != nodePaddingBox(src) || pp.srcMinX != sc.min.X || pp.srcMaxX != sc.max.X {
		return false
	}
	idx := 0
	wantLen := pp.ancestorLen()
	for anc := row.parentPtr; anc != nil; anc = anc.parentPtr {
		if anc.isOverlayHost() {
			break
		}
		if anc.flags&flagScrollable == 0 && anc.kind != kindPinnedRow {
			continue
		}
		if idx >= wantLen || pp.ancestorAt(idx) != anc.id {
			return false
		}
		idx++
	}
	return idx == wantLen
}

type pinnedRowCold struct {
	// Declarative spec owned solely by Phase 1 reconcilePinnedRow.
	scrollSource *Ref
	startCount   int
	endCount     int
	pinSurface   Color
	pinShadow    bool

	// Synced domain binding owned solely by syncPinnedRowBindings*.
	sourceID NodeID
	geom     pinnedRowGeom

	// Committed previous-frame projection owned by commitDirtyPinnedPrev.
	prevProjection pinnedPrevProjection
	inDirtyPrev    bool
}

func (n *RenderNode) ensurePinnedRowCold() *pinnedRowCold {
	c := n.ensureCold()
	if c.pinnedRow == nil {
		c.pinnedRow = &pinnedRowCold{}
	}
	return c.pinnedRow
}

func isPinnedRowActive(n *RenderNode) bool {
	if n == nil || n.kind != kindPinnedRow || n.flags&(flagDead|flagHidden) != 0 {
		return false
	}
	pr := n.pinnedRowCold()
	return pr != nil && pr.sourceID != 0
}

func pinnedChildZoneAt(g pinnedRowGeom, idx int) pinnedRowZone {
	if idx < g.startEndIdx {
		return pinnedZoneStart
	}
	if idx >= g.endStartIdx {
		return pinnedZoneEnd
	}
	return pinnedZoneCenter
}

func (t *treeStore) reconcilePinnedRow(st *phase1State, elem *PinnedRowElement, rc reconcileContext) *RenderNode {
	node, migrated := t.matchCandidate(st, &rc, kindPinnedRow, nil, nil)
	created := node == nil
	if created {
		node = st.allocNode(kindPinnedRow)
	}
	t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, elem.interact, migrated)
	t.syncDivObserverConfig(node, elem.interact)

	startCount := max(elem.spec.StartCount, 0)
	endCount := max(elem.spec.EndCount, 0)
	pr := node.ensurePinnedRowCold()
	specChanged := pr.scrollSource != elem.spec.ScrollSource ||
		pr.startCount != startCount ||
		pr.endCount != endCount ||
		pr.pinSurface != elem.spec.PinSurface ||
		pr.pinShadow != elem.spec.PinShadow
	pr.scrollSource = elem.spec.ScrollSource
	pr.startCount = startCount
	pr.endCount = endCount
	pr.pinSurface = elem.spec.PinSurface
	pr.pinShadow = elem.spec.PinShadow

	if created {
		t.markDirty(node, dirtyStyle|dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else if specChanged {
		t.markDirty(node, dirtyLayout|dirtyPaint|dirtySummary|dirtySemantics)
	}
	t.syncNodeStyle(node, elem.style, elem.paint)

	oldChildren := node.children
	if len(elem.children) > 0 || len(oldChildren) > 0 {
		childCx := childCxForNode(rc.cx, node)
		newChildren := t.reconcileContainerChildren(st, node, childCx, elem.children, oldChildren, migrated || rc.parentMigrated, rc.nodePath)
		if !slices.Equal(oldChildren, newChildren) {
			t.markDirty(node, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		}
		node.children = newChildren
	} else if node.cold != nil && len(node.cold.eachMap) > 0 {
		clear(node.cold.eachMap)
		node.cold.eachMap = nil
	}
	node.dirty &^= dirtyReconcile | subDirtyReconcile
	return node
}

func shouldSyncMainPinnedRows(pinnedCount int, forceStyleAndLayout, phase1Ran, mainRecovered, mainLayoutsRan, vpChanged bool) bool {
	return pinnedCount > 0 && (forceStyleAndLayout || phase1Ran || mainRecovered || mainLayoutsRan || vpChanged)
}

type pinnedSyncEntry struct {
	row          *RenderNode
	candSourceID NodeID
	candGeom     pinnedRowGeom
}

type pinnedSyncBatch struct {
	entries  []pinnedSyncEntry
	candByID map[NodeID]NodeID
}

func (p *framePipeline) syncPinnedRowBindingsForDomain(st *presentRestartState, s *overlayScratch, domainOverlayID NodeID, scale float32) {
	if p == nil || p.tree == nil {
		return
	}
	p.pinnedRowSyncCalls++
	if len(p.tree.pinnedRowIDs) == 0 {
		return
	}
	var inline [8]pinnedSyncEntry
	batch := pinnedSyncBatch{entries: inline[:0]}
	for _, id := range p.tree.pinnedRowIDs {
		row := p.tree.arena.resolve(id)
		if row == nil || row.flags&flagDead != 0 || row.kind != kindPinnedRow {
			continue
		}
		if nodeDomainOverlayID(row) != domainOverlayID {
			continue
		}
		batch.entries = append(batch.entries, pinnedSyncEntry{row: row})
	}
	if len(batch.entries) == 0 {
		return
	}
	p.syncPinnedRowBatch(&batch, st, s, normalizeScale(scale), false)
}

func (p *framePipeline) syncPinnedRowBindingsForSubtree(root *RenderNode, st *presentRestartState, scale float32, forceEmpty bool) {
	if p == nil || p.tree == nil || root == nil || len(p.tree.pinnedRowIDs) == 0 {
		return
	}
	var inline [8]pinnedSyncEntry
	batch := pinnedSyncBatch{entries: inline[:0]}
	collectSubtreePinnedRows(root, &batch.entries)
	if len(batch.entries) == 0 {
		return
	}
	p.syncPinnedRowBatch(&batch, st, nil, normalizeScale(scale), forceEmpty)
}

func collectSubtreePinnedRows(n *RenderNode, out *[]pinnedSyncEntry) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	if n.kind == kindPinnedRow {
		*out = append(*out, pinnedSyncEntry{row: n})
	}
	for _, ch := range n.children {
		collectSubtreePinnedRows(ch, out)
	}
}

func (p *framePipeline) syncPinnedRowBatch(batch *pinnedSyncBatch, st *presentRestartState, s *overlayScratch, scale float32, forceEmpty bool) {
	batch.candByID = make(map[NodeID]NodeID, len(batch.entries))
	// Step A: evaluate every row's independent candidate binding and record unconditionally (including 0).
	for idx := range batch.entries {
		row := batch.entries[idx].row
		candSourceID, candGeom := p.evalPinnedRowCandidate(row, st, s, forceEmpty)
		batch.entries[idx].candSourceID = candSourceID
		batch.entries[idx].candGeom = candGeom
		batch.candByID[row.id] = candSourceID
	}
	// Step B: resolve same-source nested suppression (outermost wins, order-independent).
	for idx := range batch.entries {
		entry := &batch.entries[idx]
		finalSourceID := entry.candSourceID
		finalGeom := entry.candGeom
		if finalSourceID != 0 && p.hasSameSourcePinnedAncestor(entry.row, finalSourceID, batch.candByID) {
			finalSourceID = 0
			finalGeom = pinnedRowGeom{}
		}
		p.syncSinglePinnedRow(entry.row, finalSourceID, finalGeom, scale)
	}
}

func (p *framePipeline) hasSameSourcePinnedAncestor(row *RenderNode, sourceID NodeID, candByID map[NodeID]NodeID) bool {
	src := p.tree.arena.resolve(sourceID)
	for anc := row.parentPtr; anc != nil && anc != src; anc = anc.parentPtr {
		if anc.isOverlayHost() {
			break
		}
		if anc.kind != kindPinnedRow {
			continue
		}
		ancSrc, inBatch := candByID[anc.id]
		if !inBatch {
			if ancPR := anc.pinnedRowCold(); ancPR != nil {
				ancSrc = ancPR.sourceID
			}
		}
		if ancSrc == sourceID {
			return true
		}
	}
	return false
}

func (p *framePipeline) evalPinnedRowCandidate(row *RenderNode, st *presentRestartState, s *overlayScratch, forceEmpty bool) (NodeID, pinnedRowGeom) {
	if forceEmpty || row == nil || row.flags&(flagDead|flagHidden|flagScrollable) != 0 {
		return 0, pinnedRowGeom{}
	}
	pr := row.pinnedRowCold()
	if pr == nil || pr.scrollSource == nil {
		return 0, pinnedRowGeom{}
	}
	srcID := p.resolvePendingRef(pr.scrollSource, st, s)
	if srcID == 0 {
		return 0, pinnedRowGeom{}
	}
	src := p.tree.arena.resolve(srcID)
	if src == nil || src == row || src.flags&(flagDead|flagHidden) != 0 || src.flags&flagScrollable == 0 {
		return 0, pinnedRowGeom{}
	}
	if nodeDomainOverlayID(src) != nodeDomainOverlayID(row) {
		return 0, pinnedRowGeom{}
	}
	sc := src.scrollCold()
	if sc == nil || !sc.canScrollX || !(sc.max.X-sc.min.X > 0.001) {
		return 0, pinnedRowGeom{}
	}
	rs, _ := row.effectiveResolvedStyle()
	rowDir := rowEffectiveDirection(rs)
	if (rowDir != dirRow && rowDir != dirRowReverse) || (rs != nil && rs.set[0]&sWrap != 0 && rs.wrap) {
		return 0, pinnedRowGeom{}
	}
	if !pinnedRowValidAncestorChain(row, src) {
		return 0, pinnedRowGeom{}
	}
	geom := computePinnedRowGeom(row, pr.startCount, pr.endCount, rowDir)
	if geom.overflowedCounts || (!geom.hasStart && !geom.hasEnd) {
		return 0, pinnedRowGeom{}
	}
	if !pinnedGeomFitsStrictBounds(geom, rowContentBox(row), nodePaddingBox(src)) {
		return 0, pinnedRowGeom{}
	}
	return src.id, geom
}

func pinnedRowValidAncestorChain(row, src *RenderNode) bool {
	for cur := row.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur == src {
			return true
		}
		if cur.isOverlayHost() {
			return false
		}
		if cur.flags&flagScrollable != 0 {
			if midSC := cur.scrollCold(); midSC != nil && midSC.canScrollX {
				return false
			}
		}
	}
	return false
}

func rowEffectiveDirection(rs *resolvedStyle) flexDirection {
	if rs != nil && rs.set[0]&sDirection != 0 {
		return rs.direction
	}
	return dirRow
}

func computePinnedRowGeom(row *RenderNode, startCount, endCount int, rowDir flexDirection) pinnedRowGeom {
	childCount := len(row.children)
	if startCount == 0 && endCount == 0 {
		return pinnedRowGeom{}
	}
	if startCount > childCount || endCount > childCount-startCount {
		return pinnedRowGeom{overflowedCounts: true}
	}
	startEndIdx := startCount
	endStartIdx := childCount - endCount
	startIsRight := (row.effectiveLayoutDir() == LayoutDirectionRightToLeft) != (rowDir == dirRowReverse)
	geom := pinnedRowGeom{
		startEndIdx:  startEndIdx,
		endStartIdx:  endStartIdx,
		startIsRight: startIsRight,
	}
	for idx := range startEndIdx {
		accumulatePinnedZoneSpan(row.children[idx], &geom.hasStart, &geom.startMinX, &geom.startMaxX)
	}
	for idx := endStartIdx; idx < childCount; idx++ {
		accumulatePinnedZoneSpan(row.children[idx], &geom.hasEnd, &geom.endMinX, &geom.endMaxX)
	}
	if geom.hasStart {
		geom.startW = max(0, geom.startMaxX-geom.startMinX)
	}
	if geom.hasEnd {
		geom.endW = max(0, geom.endMaxX-geom.endMinX)
	}
	return geom
}

func accumulatePinnedZoneSpan(n *RenderNode, has *bool, minX, maxX *float32) {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			accumulatePinnedZoneSpan(ch, has, minX, maxX)
		}
		return
	}
	x0 := n.bounds.X
	x1 := n.bounds.X + max(0, n.bounds.Width)
	if !*has {
		*has = true
		*minX = x0
		*maxX = x1
		return
	}
	if x0 < *minX {
		*minX = x0
	}
	if x1 > *maxX {
		*maxX = x1
	}
}

func pinnedGeomFitsStrictBounds(geom pinnedRowGeom, rowCB, srcPadBox Rect) bool {
	rowMinX := rowCB.X
	rowMaxX := rowCB.X + rowCB.Width
	hasLeft, lMin, lMax, leftW := geom.physicalLeft()
	hasRight, rMin, rMax, rightW := geom.physicalRight()
	if !hasLeft && !hasRight {
		return false
	}
	if hasLeft && (lMin < rowMinX || lMax > rowMaxX) {
		return false
	}
	if hasRight && (rMin < rowMinX || rMax > rowMaxX) {
		return false
	}
	if hasLeft && hasRight {
		if lMax > rMin {
			return false
		}
		if float64(leftW)+float64(rightW)+pinnedTwoSidedMinCenterGap > float64(srcPadBox.Width) {
			return false
		}
	}
	return true
}

func nodePaddingBox(n *RenderNode) Rect {
	rs, _ := n.effectiveResolvedStyle()
	border := resolvedBorderWidths(rs, n.effectiveLayoutDir())
	return paddingBoxRect(n.bounds, border)
}

func rowContentBox(row *RenderNode) Rect {
	rs, _ := row.effectiveResolvedStyle()
	dir := row.effectiveLayoutDir()
	border := resolvedBorderWidths(rs, dir)
	pad := resolvedPadding(rs, dir)
	return contentBoxRect(row.bounds, border, pad)
}

func (p *framePipeline) syncSinglePinnedRow(row *RenderNode, finalSourceID NodeID, finalGeom pinnedRowGeom, scale float32) {
	pr := row.ensurePinnedRowCold()
	changed := pr.sourceID != finalSourceID || pr.geom != finalGeom
	pr.sourceID = finalSourceID
	pr.geom = finalGeom
	matchesPrev := pr.prevProjection.matchesCurrent(p.tree, row, finalSourceID, finalGeom, scale)
	if !changed && matchesPrev {
		return
	}
	if row.flags&flagHidden == 0 {
		p.tree.markDirty(row, dirtySummary|dirtyPaint|dirtySemantics)
		p.tree.observers.dirty = true
	}
	p.markPinnedPrevDirty(row)
}

func snapshotPinnedPrevProjection(tree *treeStore, row *RenderNode, sourceID NodeID, geom pinnedRowGeom, scale float32) pinnedPrevProjection {
	if sourceID == 0 || row == nil || row.flags&(flagDead|flagHidden) != 0 {
		return pinnedPrevProjection{valid: true}
	}
	src := tree.arena.resolve(sourceID)
	if src == nil || src.flags&flagDead != 0 {
		return pinnedPrevProjection{valid: true}
	}
	sc := src.scrollCold()
	if sc == nil {
		return pinnedPrevProjection{valid: true}
	}
	pp := pinnedPrevProjection{
		valid:     true,
		sourceID:  sourceID,
		geom:      geom,
		rowCB:     rowContentBox(row),
		srcPadBox: nodePaddingBox(src),
		srcMinX:   sc.min.X,
		srcMaxX:   sc.max.X,
		scale:     scale,
	}
	for anc := row.parentPtr; anc != nil; anc = anc.parentPtr {
		if anc.isOverlayHost() {
			break
		}
		if anc.flags&flagScrollable != 0 || anc.kind == kindPinnedRow {
			pp.appendAncestor(anc.id)
		}
	}
	return pp
}

func (p *framePipeline) markPinnedPrevDirty(row *RenderNode) {
	if p == nil || p.verifyOnly || row == nil || row.flags&flagDead != 0 {
		return
	}
	pr := row.pinnedRowCold()
	if pr == nil || pr.inDirtyPrev {
		return
	}
	pr.inDirtyPrev = true
	p.dirtyPinnedPrev = append(p.dirtyPinnedPrev, row.id)
}

func (p *framePipeline) commitDirtyPinnedPrev() {
	if p == nil || p.verifyOnly || p.tree == nil || len(p.dirtyPinnedPrev) == 0 {
		return
	}
	list := p.dirtyPinnedPrev
	p.dirtyPinnedPrev = list[:0]
	scale := normalizeScale(p.tree.presentedScale)
	for _, id := range list {
		row := p.tree.arena.resolve(id)
		if row == nil || row.flags&flagDead != 0 {
			continue
		}
		pr := row.pinnedRowCold()
		if pr == nil {
			continue
		}
		pr.inDirtyPrev = false
		pr.prevProjection = snapshotPinnedPrevProjection(p.tree, row, pr.sourceID, pr.geom, scale)
	}
}

func (p *framePipeline) clearPinnedFrameStateOnClose() {
	if p == nil {
		return
	}
	if p.tree != nil {
		for _, id := range p.dirtyPinnedPrev {
			row := p.tree.arena.resolve(id)
			if row == nil {
				continue
			}
			if pr := row.pinnedRowCold(); pr != nil {
				pr.inDirtyPrev = false
			}
		}
	}
	p.dirtyPinnedPrev = nil
}

// pinnedZonePhysicalBounds computes epsilon-free physical pixel displacement
// bounds [0, physHiLeft] and [physLoRight, 0] backed off under float32 so
// lMax + physHiLeft/s <= leftUpper and rMin + physLoRight/s >= rightLower.
func pinnedZonePhysicalBounds(geom pinnedRowGeom, rowCB Rect, scale float32) (physHiLeft, physLoRight float32) {
	s := normalizeScale(scale)
	rowMinX := rowCB.X
	rowMaxX := rowCB.X + rowCB.Width
	hasLeft, _, lMax, _ := geom.physicalLeft()
	hasRight, rMin, _, _ := geom.physicalRight()
	leftUpper := rowMaxX
	rightLower := rowMinX
	if hasLeft && hasRight {
		leftUpper = min(rowMaxX, rMin)
		rightLower = max(rowMinX, lMax)
	}
	if hasLeft {
		rawHi := max(0, float64(leftUpper)-float64(lMax)) * float64(s)
		if hasRight {
			gapPx := max(0, float64(rMin)-float64(lMax)) * float64(s)
			rawHi = min(rawHi, gapPx)
		}
		hi := float32(rawHi)
		if math.IsInf(float64(hi), 0) {
			hi = math.MaxFloat32
		}
		for hi > 0 && (math.IsInf(float64(hi/s), 0) || lMax+hi/s > leftUpper) {
			hi = math.Nextafter32(hi, 0)
		}
		physHiLeft = max(0, hi)
	}
	if hasRight {
		rawLo := -max(0, float64(rMin)-float64(rightLower)) * float64(s)
		if hasLeft {
			negGapPx := -max(0, float64(rMin)-float64(lMax)) * float64(s)
			rawLo = max(rawLo, negGapPx)
		}
		lo := float32(rawLo)
		if math.IsInf(float64(lo), 0) {
			lo = -math.MaxFloat32
		}
		for lo < 0 && (math.IsInf(float64(lo/s), 0) || rMin+lo/s < rightLower) {
			lo = math.Nextafter32(lo, 0)
		}
		physLoRight = min(0, lo)
	}
	return physHiLeft, physLoRight
}

func pinnedMaxTravel(geom pinnedRowGeom, rowCB Rect, scale float32) (maxLeftDx, maxRightDx float32) {
	s := normalizeScale(scale)
	physHiLeft, physLoRight := pinnedZonePhysicalBounds(geom, rowCB, s)
	return physHiLeft / s, physLoRight / s
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func ulp32(v float32) float32 {
	v = absFloat32(v)
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0
	}
	next := math.Nextafter32(v, float32(math.Inf(1)))
	if math.IsInf(float64(next), 0) {
		return 0
	}
	return next - v
}

func pinnedSummaryUnprojectMargin(row *RenderNode, rowCB Rect, scale float32) float32 {
	s := normalizeScale(scale)
	maxCoord := max(absFloat32(rowCB.X), absFloat32(rowCB.X+rowCB.Width))
	for anc := row.parentPtr; anc != nil; anc = anc.parentPtr {
		if anc.isOverlayHost() {
			break
		}
		if anc.flags&flagScrollable == 0 {
			continue
		}
		maxCoord = max(maxCoord, absFloat32(anc.bounds.X), absFloat32(anc.bounds.X+anc.bounds.Width))
		if sc := anc.scrollCold(); sc != nil {
			maxCoord = max(maxCoord, absFloat32(sc.min.X), absFloat32(sc.max.X))
		}
	}
	physCoord := maxCoord * s
	if math.IsInf(float64(physCoord), 0) {
		physCoord = math.MaxFloat32 / 8
	}
	return max(8*ulp32(maxCoord), 8*ulp32(physCoord)/s)
}

func pinnedSummarySweepX(r Rect, dx, margin float32) Rect {
	if r.Empty() {
		return Rect{}
	}
	swept := r.Union(shiftRect(r, dx, 0))
	return Rect{
		X:      swept.X - margin,
		Y:      swept.Y,
		Width:  swept.Width + 2*margin,
		Height: swept.Height,
	}
}

func (p *framePipeline) aggregatePinnedRowSummary(n *RenderNode, nodeTheme *Theme, childClip Rect) {
	ink, hit := p.nodeSelfSummaryBounds(n, nodeTheme)
	pr := n.pinnedRowCold()
	geom := pr.geom
	var scale float32 = 1
	if p.tree != nil {
		scale = normalizeScale(p.tree.presentedScale)
	}
	rowCB := rowContentBox(n)
	rowPadBox := nodePaddingBox(n)
	maxLeftDx, maxRightDx := pinnedMaxTravel(geom, rowCB, scale)
	margin := pinnedSummaryUnprojectMargin(n, rowCB, scale)
	clips := n.flags&flagClips != 0

	var below subtreeFlags
	for idx, ch := range n.children {
		if ch == nil || ch.flags&(flagDead|flagHidden) != 0 || ch.isOverlayHost() {
			continue
		}
		below |= ch.sub
		chInk := ch.inkBounds
		chHit := ch.hitExtent
		zone := pinnedChildZoneAt(geom, idx)
		if zone != pinnedZoneCenter {
			isPhysLeft := (zone == pinnedZoneStart) != geom.startIsRight
			dx := maxRightDx
			if isPhysLeft {
				dx = maxLeftDx
			}
			chInk = pinnedSummarySweepX(chInk, dx, margin)
			chHit = pinnedSummarySweepX(chHit, dx, margin)
		}
		if clips {
			ink = ink.Union(chInk.Intersect(childClip))
			hit = hit.Union(chHit.Intersect(childClip))
		} else {
			ink = ink.Union(chInk)
			hit = hit.Union(chHit)
		}
	}

	if rowPadBox.Height > 0 {
		ink = unionPinnedDecorSummary(ink, geom, rowPadBox, pr.pinShadow, maxLeftDx, maxRightDx, margin, clips, childClip)
	}
	p.storeNodeSummary(n, ink, hit, below)
}

func unionPinnedDecorSummary(
	ink Rect,
	geom pinnedRowGeom,
	rowPadBox Rect,
	pinShadow bool,
	maxLeftDx, maxRightDx, margin float32,
	clips bool,
	childClip Rect,
) Rect {
	hasLeft, lMin, lMax, _ := geom.physicalLeft()
	hasRight, rMin, rMax, _ := geom.physicalRight()
	addInk := func(r Rect) {
		if clips {
			ink = ink.Union(r.Intersect(childClip))
		} else {
			ink = ink.Union(r)
		}
	}
	if hasLeft {
		backdrop := Rect{
			X:      lMin - margin,
			Y:      rowPadBox.Y,
			Width:  (lMax - lMin) + maxLeftDx + 2*margin,
			Height: rowPadBox.Height,
		}
		addInk(backdrop)
		if pinShadow {
			shadowEnv := Rect{
				X:      lMax - pinnedEdgeSeparatorWidth - margin,
				Y:      rowPadBox.Y,
				Width:  maxLeftDx + pinnedEdgeSeparatorWidth + pinnedShadowMaxWidth + 2*margin,
				Height: rowPadBox.Height,
			}
			addInk(shadowEnv)
		}
	}
	if hasRight {
		backdrop := Rect{
			X:      rMin + maxRightDx - margin,
			Y:      rowPadBox.Y,
			Width:  (rMax - rMin) - maxRightDx + 2*margin,
			Height: rowPadBox.Height,
		}
		addInk(backdrop)
		if pinShadow {
			shadowEnv := Rect{
				X:      rMin + maxRightDx - pinnedShadowMaxWidth - margin,
				Y:      rowPadBox.Y,
				Width:  -maxRightDx + pinnedEdgeSeparatorWidth + pinnedShadowMaxWidth + 2*margin,
				Height: rowPadBox.Height,
			}
			addInk(shadowEnv)
		}
	}
	return ink
}
