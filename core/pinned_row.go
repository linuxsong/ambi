package core

import (
	"cmp"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

const (
	pinnedTwoSidedMinCenterGap float64 = 80
	pinnedShadowMaxWidth       float32 = 6
	pinnedEdgeSeparatorWidth   float32 = 1

	// D4670 engineering safety domain for PinnedRow sticky arithmetic.
	// Inputs or computed physical coordinates outside these bounds fail closed
	// (active = false) so float64 single-step arithmetic is exact and overflow-free.
	pinnedSafeMinScale        float32 = 1e-3
	pinnedSafeMaxScale        float32 = 1e3
	pinnedSafeMaxLogicalCoord float32 = 1 << 21 // 2,097,152 logical px
	pinnedSafeMaxPhysCoord    float32 = 1 << 22 // 4,194,304 physical px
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
	valid             bool
	hasFrozenDx       bool
	frozenDxStart     float32
	frozenDxEnd       float32
	frozenNextXFStart float32
	frozenNextXFEnd   float32
	sourceID          NodeID
	geom              pinnedRowGeom
	rowCB             Rect
	srcPadBox         Rect
	srcMinX           float32
	srcMaxX           float32
	scale             float32
	summaryMargin     float32
	ancCount          uint8
	ancInline         [4]NodeID
	ancExtra          []NodeID
}

func (pp *pinnedPrevProjection) frozenZone(zone pinnedRowZone) (dx, nextXF float32) {
	if zone == pinnedZoneStart {
		return pp.frozenDxStart, pp.frozenNextXFStart
	}
	return pp.frozenDxEnd, pp.frozenNextXFEnd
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

func (pp *pinnedPrevProjection) hasAncestor(id NodeID) bool {
	for idx := range int(pp.ancCount) {
		if pp.ancInline[idx] == id {
			return true
		}
	}
	return slices.Contains(pp.ancExtra, id)
}

func (pp *pinnedPrevProjection) matchesCurrent(tree *treeStore, row *RenderNode, sourceID NodeID, geom pinnedRowGeom, scale float32) bool {
	if !pp.valid || pp.hasFrozenDx {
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
	rowCB := rowContentBox(tree, row, scale)
	if pp.rowCB != rowCB || pp.srcPadBox != nodePaddingBox(tree, src, scale) || pp.srcMinX != sc.min.X || pp.srcMaxX != sc.max.X {
		return false
	}
	if pp.summaryMargin != pinnedSummaryUnprojectMargin(row, rowCB, scale) {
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

func isPinnedWalkSkipped(n *RenderNode) bool {
	return n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost()
}

func canFreezePinnedPrev(pr *pinnedRowCold) bool {
	return pr != nil && pr.prevProjection.valid && !pr.prevProjection.hasFrozenDx && pr.prevProjection.sourceID != 0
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
	nodePrevText, nodePrevTheme := t.applyNodeCommon(st, node, rc, elem.ref, elem.private, elem.disabled, elem.focusable, elem.interact, migrated)
	childPrevText := prevNodeEffectiveRawTextColor(t, node, nodePrevText)
	childPrevTheme := prevNodePresentedTheme(t, node, nodePrevTheme)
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
	t.syncNodeStyle(node, elem.style, elem.paint, nodePrevText, nodePrevTheme)

	oldChildren := node.children
	if len(elem.children) > 0 || len(oldChildren) > 0 {
		childCx := childCxForNode(rc.cx, node)
		newChildren := t.reconcileContainerChildren(st, node, childCx, elem.children, oldChildren, migrated || rc.parentMigrated, rc.nodePath, childPrevText, childPrevTheme)
		if !slices.Equal(oldChildren, newChildren) {
			if pr.prevProjection.valid && (pr.prevProjection.sourceID != 0 || pr.prevProjection.hasFrozenDx) {
				t.capturePinnedRowReorderedPrevOps(node, oldChildren, newChildren)
			}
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

func shouldSyncMainPinnedRows(
	pinnedCount int,
	forceStyleAndLayout, phase1Ran, mainRecovered, mainLayoutsRan, vpChanged, pendingBindingsSync, effectActiveChanged bool,
) bool {
	return pinnedCount > 0 && (forceStyleAndLayout || phase1Ran || mainRecovered || mainLayoutsRan || vpChanged || pendingBindingsSync || effectActiveChanged)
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

func (p *framePipeline) syncPinnedRowBindingsForDomain(domainOverlayID NodeID, scale float32) {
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
	p.syncPinnedRowBatch(&batch, normalizeScale(scale), false)
}

func (p *framePipeline) syncPinnedRowBindingsForSubtree(root *RenderNode, scale float32, forceEmpty bool) {
	if p == nil || p.tree == nil || root == nil || len(p.tree.pinnedRowIDs) == 0 {
		return
	}
	var inline [8]pinnedSyncEntry
	batch := pinnedSyncBatch{entries: inline[:0]}
	collectSubtreePinnedRows(root, &batch.entries)
	if len(batch.entries) == 0 {
		return
	}
	p.syncPinnedRowBatch(&batch, normalizeScale(scale), forceEmpty)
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

func (p *framePipeline) syncPinnedRowBatch(batch *pinnedSyncBatch, scale float32, forceEmpty bool) {
	batch.candByID = make(map[NodeID]NodeID, len(batch.entries))
	// Step A: evaluate every row's independent candidate binding and record unconditionally (including 0).
	for idx := range batch.entries {
		row := batch.entries[idx].row
		candSourceID, candGeom := p.evalPinnedRowCandidate(row, scale, forceEmpty)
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

func (p *framePipeline) evalPinnedRowCandidate(row *RenderNode, scale float32, forceEmpty bool) (NodeID, pinnedRowGeom) {
	if forceEmpty || !isSafePinnedScale(scale) || row == nil || row.flags&(flagDead|flagHidden|flagScrollable) != 0 {
		return 0, pinnedRowGeom{}
	}
	pr := row.pinnedRowCold()
	if pr == nil || pr.scrollSource == nil {
		return 0, pinnedRowGeom{}
	}
	src := p.frameRefNode(pr.scrollSource)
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
	if !pinnedRowValidAncestorChain(row, src) || pinnedRowHasSameLayer25D(row) {
		return 0, pinnedRowGeom{}
	}
	geom := computePinnedRowGeom(row, pr.startCount, pr.endCount, rowDir)
	if geom.overflowedCounts || (!geom.hasStart && !geom.hasEnd) {
		return 0, pinnedRowGeom{}
	}
	if !isSafePinnedLogicalBox(nodePaddingBox(p.tree, row, scale)) || !pinnedGeomFitsStrictBounds(geom, rowContentBox(p.tree, row, scale), nodePaddingBox(p.tree, src, scale)) {
		return 0, pinnedRowGeom{}
	}
	return src.id, geom
}

// pinnedRowHasSameLayer25D reports whether row or any same-layer ancestor up to
// the enclosing overlay host (covering row itself, src..row, src, and ancestors
// above src) has an active 2.5D visual effect (DE-2 = 2B fail-closed).
func pinnedRowHasSameLayer25D(row *RenderNode) bool {
	for cur := row; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if _, _, active := nodeVisualEffect(cur); active {
			return true
		}
	}
	return false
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
	if startCount >= childCount || endCount >= childCount-startCount {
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
	if isPinnedWalkSkipped(n) {
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			accumulatePinnedZoneSpan(ch, has, minX, maxX)
		}
		return
	}
	x0 := n.bounds.X
	x1 := x0 + max(0, n.bounds.Width)
	if !isFinite(x0) || !isFinite(n.bounds.Width) || !isFinite(x1) {
		*has = true
		nan := float32(math.NaN())
		*minX = nan
		*maxX = nan
		return
	}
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
	if !isSafePinnedLogicalBox(rowCB) || !isSafePinnedLogicalBox(srcPadBox) {
		return false
	}
	rowMinX := rowCB.X
	rowMaxX := rowCB.X + rowCB.Width
	hasLeft, lMin, lMax, leftW := geom.physicalLeft()
	hasRight, rMin, rMax, rightW := geom.physicalRight()
	if !hasLeft && !hasRight {
		return false
	}
	if hasLeft && (!isSafePinnedLogical(lMin) || !isSafePinnedLogical(lMax) || !isSafePinnedLogical(leftW) || !(lMin >= rowMinX && lMax <= rowMaxX)) {
		return false
	}
	if hasRight && (!isSafePinnedLogical(rMin) || !isSafePinnedLogical(rMax) || !isSafePinnedLogical(rightW) || !(rMin >= rowMinX && rMax <= rowMaxX)) {
		return false
	}
	if hasLeft && hasRight {
		if !(lMax <= rMin) {
			return false
		}
		if !(float64(leftW)+float64(rightW)+pinnedTwoSidedMinCenterGap <= float64(srcPadBox.Width)) {
			return false
		}
	}
	return true
}

func nodePaddingBox(tree *treeStore, n *RenderNode, scale float32) Rect {
	return nodeLayoutInsetBox(tree, n, false, scale)
}

func rowContentBox(tree *treeStore, row *RenderNode, scale float32) Rect {
	return nodeLayoutInsetBox(tree, row, true, scale)
}

func spanCovering(lo, hi float32) float32 {
	w := max(float32(0), hi-lo)
	if lo+w < hi {
		w = math.Nextafter32(w, float32(math.Inf(1)))
	}
	return w
}

// nodeLayoutInsetBox computes n's padding box (includePadding=false) or content
// box (includePadding=true) on the same cumulative roundf grid as internal/layout
// (ADR-137 Q5=A quantized physical borders + resolved padding), anchored to
// n.bounds and falling back to stored layout edges or style values when unavailable.
func nodeLayoutInsetBox(tree *treeStore, n *RenderNode, includePadding bool, scale float32) Rect {
	if n.flags&flagHidden != 0 {
		return Rect{}
	}
	if tree != nil && tree.layout != nil && n.layoutID != invalidLayoutID {
		if box, ok := tryLayoutAnchoredInsetBox(tree, n, includePadding, normalizeScale(scale)); ok {
			return box
		}
		l := tree.layout.Layout(n.layoutID)
		border := [4]float32{l.Border.Top, l.Border.Right, l.Border.Bottom, l.Border.Left}
		if !includePadding {
			return paddingBoxRect(n.bounds, border)
		}
		pad := [4]float32{l.Padding.Top, l.Padding.Right, l.Padding.Bottom, l.Padding.Left}
		return contentBoxRect(n.bounds, border, pad)
	}
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	border := resolvedBorderWidths(rs, dir)
	if !includePadding {
		return paddingBoxRect(n.bounds, border)
	}
	return contentBoxRect(n.bounds, border, resolvedPadding(rs, dir))
}

func tryLayoutAnchoredInsetBox(tree *treeStore, n *RenderNode, includePadding bool, s float32) (Rect, bool) {
	layoutScale, okScale := tree.layout.RoundingScale(n.layoutID)
	pb, okPB := tree.layout.PhysicalBorder(n.layoutID)
	if !okScale || !okPB || s != layoutScale {
		return Rect{}, false
	}
	if !includePadding && pb == (layout.Rect[int32]{}) {
		return n.bounds, true
	}
	pOrig, pSize, okBox := tree.layout.UnroundedPhysicalBox(n.layoutID)
	if !okBox || !isSafePinnedScale(s) || !isSafePinnedLogicalBox(n.bounds) {
		return Rect{}, false
	}
	return layoutAnchoredInsetBoxPhys(n, pOrig, pSize, pb, includePadding, s)
}

func insetEndpointsInSafePhysDomain(
	pOrig layout.Point[float64],
	pSize layout.Size[float64],
	inPhysT, inPhysR, inPhysB, inPhysL float64,
) bool {
	return isSafePinnedPhys64(inPhysT) &&
		isSafePinnedPhys64(inPhysR) &&
		isSafePinnedPhys64(inPhysB) &&
		isSafePinnedPhys64(inPhysL) &&
		isSafePinnedPhys64(pOrig.X) &&
		isSafePinnedPhys64(pOrig.X+pSize.Width) &&
		isSafePinnedPhys64(pOrig.Y) &&
		isSafePinnedPhys64(pOrig.Y+pSize.Height) &&
		isSafePinnedPhys64(pOrig.X+inPhysL) &&
		isSafePinnedPhys64(pOrig.X+pSize.Width-inPhysR) &&
		isSafePinnedPhys64(pOrig.Y+inPhysT) &&
		isSafePinnedPhys64(pOrig.Y+pSize.Height-inPhysB)
}

// layoutAnchoredInsetBox is kept for legacy core/pinned_row_test.go unit coverage;
// remove once Stage B migrates pinned_row_test callers to layoutAnchoredInsetBoxPhys.
func layoutAnchoredInsetBox(
	n *RenderNode,
	orig layout.Point[float32],
	uSize layout.Size[float32],
	pb layout.Rect[int32],
	includePadding bool,
	s float32,
) (Rect, bool) {
	s64 := float64(s)
	pOrig := layout.Point[float64]{X: float64(orig.X) * s64, Y: float64(orig.Y) * s64}
	pSize := layout.Size[float64]{Width: float64(uSize.Width) * s64, Height: float64(uSize.Height) * s64}
	return layoutAnchoredInsetBoxPhys(n, pOrig, pSize, pb, includePadding, s)
}

func layoutAnchoredInsetBoxPhys(
	n *RenderNode,
	pOrig layout.Point[float64],
	pSize layout.Size[float64],
	pb layout.Rect[int32],
	includePadding bool,
	s float32,
) (Rect, bool) {
	var pad [4]float32
	if includePadding {
		rs, _ := n.effectiveResolvedStyle()
		pad = resolvedPadding(rs, n.effectiveLayoutDir())
	}
	if pb == (layout.Rect[int32]{}) && pad == ([4]float32{}) {
		return n.bounds, true
	}
	s64 := float64(s)
	inPhysT := float64(pb.Top) + float64(pad[0])*s64
	inPhysR := float64(pb.Right) + float64(pad[1])*s64
	inPhysB := float64(pb.Bottom) + float64(pad[2])*s64
	inPhysL := float64(pb.Left) + float64(pad[3])*s64
	if !insetEndpointsInSafePhysDomain(pOrig, pSize, inPhysT, inPhysR, inPhysB, inPhysL) {
		return Rect{}, false
	}
	// Match internal/layout roundInto (float32(floor(vPhys + 0.5)) / scale)
	// directly in continuous physical float64 coordinates so fractional DPI
	// Q5=A borders + padding agree bit-for-bit on .5 thresholds.
	roundPhys := func(vPhys float64) float32 {
		return float32(math.Floor(vPhys+0.5)) / s
	}
	rOrigX := roundPhys(pOrig.X)
	rOrigY := roundPhys(pOrig.Y)
	rXL := roundPhys(pOrig.X + inPhysL)
	rXR := roundPhys(pOrig.X + pSize.Width - inPhysR)
	rYT := roundPhys(pOrig.Y + inPhysT)
	rYB := roundPhys(pOrig.Y + pSize.Height - inPhysB)
	dx := float64(n.bounds.X) - float64(rOrigX)
	dy := float64(n.bounds.Y) - float64(rOrigY)
	// Cover both float32 parent-relative accumulation (matching placeNode's
	// n.bounds + roundInto delta) and float64 reassociation-free anchoring
	// (eliminating -1 ULP shrink on right/bottom edges) without adding pixel tolerance.
	x0 := min(n.bounds.X+(rXL-rOrigX), float32(dx+float64(rXL)))
	x1 := max(n.bounds.X+(rXR-rOrigX), float32(dx+float64(rXR)))
	y0 := min(n.bounds.Y+(rYT-rOrigY), float32(dy+float64(rYT)))
	y1 := max(n.bounds.Y+(rYB-rOrigY), float32(dy+float64(rYB)))
	return Rect{
		X:      x0,
		Y:      y0,
		Width:  spanCovering(x0, x1),
		Height: spanCovering(y0, y1),
	}, true
}

func (p *framePipeline) syncSinglePinnedRow(row *RenderNode, finalSourceID NodeID, finalGeom pinnedRowGeom, scale float32) {
	pr := row.ensurePinnedRowCold()
	changed := pr.sourceID != finalSourceID || pr.geom != finalGeom
	matchesPrev := pr.prevProjection.matchesCurrent(p.tree, row, finalSourceID, finalGeom, scale)
	if !changed && matchesPrev {
		return
	}
	if !p.verifyOnly && p.styleTx.active {
		p.styleTx.recordPinnedRowBaseline(row, pr)
	}
	pr.sourceID = finalSourceID
	pr.geom = finalGeom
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
	rowCB := rowContentBox(tree, row, scale)
	pp := pinnedPrevProjection{
		valid:         true,
		sourceID:      sourceID,
		geom:          geom,
		rowCB:         rowCB,
		srcPadBox:     nodePaddingBox(tree, src, scale),
		srcMinX:       sc.min.X,
		srcMaxX:       sc.max.X,
		scale:         scale,
		summaryMargin: pinnedSummaryUnprojectMargin(row, rowCB, scale),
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
		p.tree.clearMigratedPrevOps()
	}
	p.dirtyPinnedPrev = nil
}

func isSafePinnedScale(s float32) bool {
	return isFinite(s) && s >= pinnedSafeMinScale && s <= pinnedSafeMaxScale
}

func isSafePinnedLogical(v float32) bool {
	return isFinite(v) && absFloat32(v) <= pinnedSafeMaxLogicalCoord
}

func isSafePinnedLogicalBox(r Rect) bool {
	return isSafePinnedLogical(r.X) &&
		isSafePinnedLogical(r.Y) &&
		isSafePinnedLogical(r.Width) &&
		isSafePinnedLogical(r.Height) &&
		isSafePinnedLogical(r.X+r.Width) &&
		isSafePinnedLogical(r.Y+r.Height)
}

func isSafePinnedPhys64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && math.Abs(v) <= float64(pinnedSafeMaxPhysCoord)
}

func isFiniteBox(r Rect) bool {
	return isFiniteRect(r) && isFinite(r.X+r.Width) && isFinite(r.Y+r.Height)
}

// pinnedMaxTravel computes maximum logical X travel [0, maxLeftDx] and
// [maxRightDx, 0] inside the D4670 safety domain in single-step float64.
func pinnedMaxTravel(geom pinnedRowGeom, rowCB Rect, scale float32) (maxLeftDx, maxRightDx float32) {
	s := normalizeScale(scale)
	if !isSafePinnedScale(s) || !isSafePinnedLogicalBox(rowCB) {
		return 0, 0
	}
	rowMin64 := float64(rowCB.X)
	rowMax64 := float64(rowCB.X) + float64(rowCB.Width)
	hasLeft, _, lMax, _ := geom.physicalLeft()
	hasRight, rMin, _, _ := geom.physicalRight()
	leftUpper64 := rowMax64
	rightLower64 := rowMin64
	if hasLeft && hasRight {
		leftUpper64 = min(rowMax64, float64(rMin))
		rightLower64 = max(rowMin64, float64(lMax))
	}
	if hasLeft && isSafePinnedLogical(lMax) && isSafePinnedLogical(float32(leftUpper64)) {
		maxLeftDx = float32(max(0, leftUpper64-float64(lMax)))
	}
	if hasRight && isSafePinnedLogical(rMin) && isSafePinnedLogical(float32(rightLower64)) {
		maxRightDx = float32(-max(0, float64(rMin)-rightLower64))
	}
	return maxLeftDx, maxRightDx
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

func maxFiniteAbs(cur, v float32) float32 {
	a := absFloat32(v)
	if !isFinite(a) {
		return cur
	}
	return max(cur, a)
}

func pinnedSummaryUnprojectMargin(row *RenderNode, rowCB Rect, scale float32) float32 {
	s := normalizeScale(scale)
	if !isSafePinnedScale(s) {
		return 0
	}
	maxCoord := maxFiniteAbs(0, rowCB.X)
	maxCoord = maxFiniteAbs(maxCoord, rowCB.X+rowCB.Width)
	for anc := row.parentPtr; anc != nil; anc = anc.parentPtr {
		if anc.isOverlayHost() {
			break
		}
		if anc.flags&flagScrollable == 0 {
			continue
		}
		maxCoord = maxFiniteAbs(maxCoord, anc.bounds.X)
		maxCoord = maxFiniteAbs(maxCoord, anc.bounds.X+anc.bounds.Width)
		if sc := anc.scrollCold(); sc != nil {
			maxCoord = maxFiniteAbs(maxCoord, sc.min.X)
			maxCoord = maxFiniteAbs(maxCoord, sc.max.X)
		}
	}
	maxCoord = min(maxCoord, pinnedSafeMaxLogicalCoord)
	physCoord := min(float64(maxCoord)*float64(s), float64(pinnedSafeMaxPhysCoord))
	return max(8*ulp32(maxCoord), float32(8*float64(ulp32(float32(physCoord)))/float64(s)))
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
	rowCB := rowContentBox(p.tree, n, scale)
	rowPadBox := nodePaddingBox(p.tree, n, scale)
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
	ink, hit, below = applyNodeSummaryEffect(n, ink, hit, below)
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

// pinnedChildZone finds child's partition zone via pointer lookup for cold
// paths without a loop index. Indexed traversals must call pinnedChildZoneAt.
func pinnedChildZone(row, child *RenderNode) pinnedRowZone {
	if row == nil || child == nil {
		return pinnedZoneCenter
	}
	pr := row.pinnedRowCold()
	if pr == nil {
		return pinnedZoneCenter
	}
	idx := slices.Index(row.children, child)
	if idx < 0 {
		return pinnedZoneCenter
	}
	return pinnedChildZoneAt(pr.geom, idx)
}

func isStrictAncestorOf(anc, desc *RenderNode) bool {
	if anc == nil || desc == nil {
		return false
	}
	for cur := desc.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur == anc {
			return true
		}
		if cur.isOverlayHost() {
			return false
		}
	}
	return false
}

// roundPinnedPhysTowardBase converts a safe-domain float64 physical transform
// to float32 without rounding past v away from base (single-step, loop-free).
func roundPinnedPhysTowardBase(v float64, base float32) float32 {
	f := float32(v)
	if (f > base && float64(f) > v) || (f < base && float64(f) < v) {
		return math.Nextafter32(f, base)
	}
	return f
}

// clampTwoSidedPinnedPhys64 enforces lMove + rMove <= gapPhys in single-step
// float64 arithmetic, symmetrically capping the larger displacement first.
func clampTwoSidedPinnedPhys64(lMove, rMove, gapPhys float64) (float64, float64) {
	if lMove+rMove <= gapPhys {
		return lMove, rMove
	}
	half := gapPhys / 2
	if lMove <= half {
		return lMove, max(0, gapPhys-lMove)
	}
	if rMove <= half {
		return max(0, gapPhys-rMove), rMove
	}
	return half, half
}

// pinnedRowMetrics is the single stack-allocated coordinate authority shared by
// Paint, Canvas pre-scan, Scrollbar, HitTest, WindowBounds, WindowClip, Reveal,
// Observer, and Semantics/AX.
type pinnedRowMetrics struct {
	active          bool
	geom            pinnedRowGeom
	rowCB           Rect
	rowPadBox       Rect
	srcPadBox       Rect
	scale           float32
	baseXFX         float32
	nextXFL         float32
	nextXFR         float32
	visLeft         float32
	visRight        float32
	centerClipLeft  float32
	centerClipRight float32
	leftInner       float32
	rightInner      float32
	showLeftEdge    bool
	showRightEdge   bool
}

func (m pinnedRowMetrics) zoneIsPhysicalLeft(zone pinnedRowZone) bool {
	return (zone == pinnedZoneStart) != m.geom.startIsRight
}

func (m pinnedRowMetrics) zoneNextXF(zone pinnedRowZone) float32 {
	if zone == pinnedZoneCenter {
		return m.baseXFX
	}
	if m.zoneIsPhysicalLeft(zone) {
		return m.nextXFL
	}
	return m.nextXFR
}

func (m pinnedRowMetrics) zoneLogicalDx(zone pinnedRowZone) float32 {
	if zone == pinnedZoneCenter {
		return 0
	}
	return float32((float64(m.zoneNextXF(zone)) - float64(m.baseXFX)) / float64(m.scale))
}

func (m pinnedRowMetrics) projectZoneX(zone pinnedRowZone, x float32) float32 {
	if zone == pinnedZoneCenter {
		return x
	}
	nextXF := m.zoneNextXF(zone)
	if nextXF == m.baseXFX {
		return x
	}
	s := float64(m.scale)
	return float32(((float64(x)*s + float64(nextXF)) - float64(m.baseXFX)) / s)
}

func (m pinnedRowMetrics) unprojectZonePtX(zone pinnedRowZone, ptX float32) float32 {
	if zone == pinnedZoneCenter {
		return ptX
	}
	nextXF := m.zoneNextXF(zone)
	if nextXF == m.baseXFX {
		return ptX
	}
	s := float64(m.scale)
	return float32(((float64(ptX)*s + float64(m.baseXFX)) - float64(nextXF)) / s)
}

func (m pinnedRowMetrics) projectZoneRect(zone pinnedRowZone, r Rect) Rect {
	if zone == pinnedZoneCenter || m.zoneNextXF(zone) == m.baseXFX {
		return r
	}
	x0 := m.projectZoneX(zone, r.X)
	x1 := m.projectZoneX(zone, r.X+r.Width)
	out := Rect{
		X:      x0,
		Y:      r.Y,
		Width:  max(0, x1-x0),
		Height: r.Height,
	}
	if !isFiniteBox(out) {
		return Rect{}
	}
	return out
}

func projectWindowRectX(r Rect, nextXF, scale float32) Rect {
	if nextXF == 0 {
		return r
	}
	s := float64(scale)
	x0 := float32((float64(r.X)*s + float64(nextXF)) / s)
	x1 := float32((float64(r.X+r.Width)*s + float64(nextXF)) / s)
	out := Rect{
		X:      x0,
		Y:      r.Y,
		Width:  max(0, x1-x0),
		Height: r.Height,
	}
	if !isFiniteBox(out) {
		return Rect{}
	}
	return out
}

func projectRectToScrollLocalX(r Rect, nextXF, outerBaseXFX, scale float32) Rect {
	if nextXF == 0 && outerBaseXFX == 0 {
		return r
	}
	s := float64(scale)
	x0 := float32(((float64(r.X)*s + float64(nextXF)) - float64(outerBaseXFX)) / s)
	x1 := float32(((float64(r.X+r.Width)*s + float64(nextXF)) - float64(outerBaseXFX)) / s)
	out := Rect{
		X:      x0,
		Y:      r.Y,
		Width:  max(0, x1-x0),
		Height: r.Height,
	}
	if !isFiniteBox(out) {
		return Rect{}
	}
	return out
}

func computePinnedRowMetricsFromState(
	geom pinnedRowGeom,
	rowCB, rowPadBox, srcPadBox Rect,
	snapX, scale, baseXFX float32,
) pinnedRowMetrics {
	s := normalizeScale(scale)
	if !isSafePinnedScale(s) || !isSafePinnedPhys64(float64(snapX)) || !isSafePinnedPhys64(float64(baseXFX)) {
		return pinnedRowMetrics{}
	}
	hasLeft, lMin, lMax, _ := geom.physicalLeft()
	hasRight, rMin, rMax, _ := geom.physicalRight()
	if !hasLeft && !hasRight {
		return pinnedRowMetrics{}
	}
	if !isSafePinnedLogicalBox(rowCB) || !isSafePinnedLogicalBox(rowPadBox) || !isSafePinnedLogicalBox(srcPadBox) {
		return pinnedRowMetrics{}
	}
	if hasLeft && (!isSafePinnedLogical(lMin) || !isSafePinnedLogical(lMax)) {
		return pinnedRowMetrics{}
	}
	if hasRight && (!isSafePinnedLogical(rMin) || !isSafePinnedLogical(rMax)) {
		return pinnedRowMetrics{}
	}

	s64 := float64(s)
	base64 := float64(baseXFX)
	rowMin64 := float64(rowCB.X)
	rowMax64 := float64(rowCB.X) + float64(rowCB.Width)
	leftUpper64 := rowMax64
	rightLower64 := rowMin64
	if hasLeft && hasRight {
		if float64(lMax) > float64(rMin) {
			return pinnedRowMetrics{}
		}
		leftUpper64 = min(rowMax64, float64(rMin))
		rightLower64 = max(rowMin64, float64(lMax))
	}

	visLeft64 := float64(srcPadBox.X) + float64(snapX)/s64
	visRight64 := visLeft64 + float64(srcPadBox.Width)

	var lMove, rMove float64
	if hasLeft {
		maxLeftPhys := max(0, (leftUpper64-float64(lMax))*s64)
		wantLeftPhys := (float64(srcPadBox.X)-float64(lMin))*s64 + float64(snapX)
		lMove = min(max(wantLeftPhys, 0), maxLeftPhys)
	}
	if hasRight {
		maxRightPhys := max(0, (float64(rMin)-rightLower64)*s64)
		wantRightPhys := -((float64(srcPadBox.X)+float64(srcPadBox.Width)-float64(rMax))*s64 + float64(snapX))
		rMove = min(max(wantRightPhys, 0), maxRightPhys)
	}
	if hasLeft && hasRight {
		lMove, rMove = clampTwoSidedPinnedPhys64(lMove, rMove, max(0, (float64(rMin)-float64(lMax))*s64))
	}

	nextXFL := roundPinnedPhysTowardBase(base64+lMove, baseXFX)
	nextXFR := roundPinnedPhysTowardBase(base64-rMove, baseXFX)
	if !isSafePinnedPhys64(float64(nextXFL)) || !isSafePinnedPhys64(float64(nextXFR)) {
		return pinnedRowMetrics{}
	}

	visLeft := float32(visLeft64)
	visRight := float32(visRight64)
	centerClipLeft := visLeft
	centerClipRight := visRight
	var leftInner, rightInner float32
	if hasLeft {
		lPhysIn := float64(lMax)*s64 + float64(nextXFL)
		lPhysOut := float64(lMin)*s64 + float64(nextXFL)
		if !isSafePinnedPhys64(lPhysIn) || !isSafePinnedPhys64(lPhysOut) {
			return pinnedRowMetrics{}
		}
		leftInner = float32((lPhysIn - base64) / s64)
		centerClipLeft = max(centerClipLeft, leftInner)
	}
	if hasRight {
		rPhysIn := float64(rMin)*s64 + float64(nextXFR)
		rPhysOut := float64(rMax)*s64 + float64(nextXFR)
		if !isSafePinnedPhys64(rPhysIn) || !isSafePinnedPhys64(rPhysOut) {
			return pinnedRowMetrics{}
		}
		rightInner = float32((rPhysIn - base64) / s64)
		centerClipRight = min(centerClipRight, rightInner)
	}
	showLeftEdge := hasLeft && nextXFL > baseXFX && centerClipRight > centerClipLeft && leftInner >= visLeft && leftInner <= visRight
	showRightEdge := hasRight && nextXFR < baseXFX && centerClipRight > centerClipLeft && rightInner >= visLeft && rightInner <= visRight

	return pinnedRowMetrics{
		active:          true,
		geom:            geom,
		rowCB:           rowCB,
		rowPadBox:       rowPadBox,
		srcPadBox:       srcPadBox,
		scale:           s,
		baseXFX:         baseXFX,
		nextXFL:         nextXFL,
		nextXFR:         nextXFR,
		visLeft:         visLeft,
		visRight:        visRight,
		centerClipLeft:  centerClipLeft,
		centerClipRight: centerClipRight,
		leftInner:       leftInner,
		rightInner:      rightInner,
		showLeftEdge:    showLeftEdge,
		showRightEdge:   showRightEdge,
	}
}

// pinnedRowBaseTransformX replays same-layer ancestor scroll and outer
// PinnedRow scene transforms top-down, matching Paint's sc.Transform().X bit-for-bit.
func pinnedRowBaseTransformX(tree *treeStore, row *RenderNode, scale float32) float32 {
	return pinnedRowBaseTransformXWithOverride(tree, row, scale, 0, 0)
}

func pinnedRowBaseTransformXWithOverride(tree *treeStore, row *RenderNode, scale float32, overrideSrcID NodeID, overrideOffsetX float32) float32 {
	if tree == nil || row == nil {
		return 0
	}
	return pinnedRowAncTransformX(tree, row.parentPtr, row, normalizeScale(scale), overrideSrcID, overrideOffsetX)
}

func pinnedRowAncTransformX(tree *treeStore, anc, child *RenderNode, s float32, overrideSrcID NodeID, overrideOffsetX float32) float32 {
	if anc == nil || anc.isOverlayHost() {
		return 0
	}
	xfX := pinnedRowAncTransformX(tree, anc.parentPtr, anc, s, overrideSrcID, overrideOffsetX)
	if anc.flags&flagScrollable != 0 {
		if snapX := pinnedScrollSnapX(anc, anc.scrollCold(), s, overrideSrcID, overrideOffsetX); snapX != 0 {
			return xfX - snapX
		}
		return xfX
	}
	if !isPinnedRowActive(anc) {
		return xfX
	}
	zone := pinnedChildZone(anc, child)
	if zone == pinnedZoneCenter {
		return xfX
	}
	outerM := computePinnedRowMetricsWithBaseX(tree, anc, s, xfX)
	if outerM.active {
		return outerM.zoneNextXF(zone)
	}
	return xfX
}

func pinnedScrollSnapX(n *RenderNode, sc *scrollCold, scale float32, overrideSrcID NodeID, overrideOffsetX float32) float32 {
	if sc == nil {
		return 0
	}
	offX := sc.offset.X
	if overrideSrcID != 0 && n.id == overrideSrcID {
		offX = overrideOffsetX
	}
	return float32(math.Round(float64(offX) * float64(scale)))
}

func computePinnedRowMetricsWithBaseX(tree *treeStore, row *RenderNode, scale, baseXFX float32) pinnedRowMetrics {
	if tree == nil || !isPinnedRowActive(row) {
		return pinnedRowMetrics{}
	}
	pr := row.pinnedRowCold()
	src := tree.arena.resolve(pr.sourceID)
	if src == nil || src.flags&(flagDead|flagHidden) != 0 || src.flags&flagScrollable == 0 {
		return pinnedRowMetrics{}
	}
	sc := src.scrollCold()
	if sc == nil {
		return pinnedRowMetrics{}
	}
	s := normalizeScale(scale)
	snapX, _ := sc.snappedPhysicalShift(s)
	return computePinnedRowMetricsFromState(pr.geom, rowContentBox(tree, row, s), nodePaddingBox(tree, row, s), nodePaddingBox(tree, src, s), snapX, s, baseXFX)
}

func computePinnedRowMetrics(tree *treeStore, row *RenderNode, scale float32) pinnedRowMetrics {
	if tree == nil || !isPinnedRowActive(row) {
		return pinnedRowMetrics{}
	}
	s := normalizeScale(scale)
	return computePinnedRowMetricsWithBaseX(tree, row, s, pinnedRowBaseTransformX(tree, row, s))
}

// --- Previous-frame projection, migration ops, and dead-source freeze ---

type migratedPrevOp struct {
	shiftX   float32
	shiftY   float32
	nextXF   float32
	scale    float32
	isPinned bool
}

func (t *treeStore) clearMigratedPrevOps() {
	if t == nil || len(t.migratedPrevOps) == 0 {
		return
	}
	clear(t.migratedPrevOps)
	t.migratedPrevOps = nil
}

func findDirectChildToward(anc, desc *RenderNode) *RenderNode {
	for child, cur := desc, desc.parentPtr; cur != nil; child, cur = cur, cur.parentPtr {
		if cur == anc {
			return child
		}
		if cur.isOverlayHost() {
			return nil
		}
	}
	return nil
}

func prevPinnedBaseTransformX(tree *treeStore, row *RenderNode, pp *pinnedPrevProjection) float32 {
	var xfX float32
	for idx := pp.ancestorLen() - 1; idx >= 0; idx-- {
		anc := tree.arena.resolve(pp.ancestorAt(idx))
		if anc == nil {
			continue
		}
		if anc.kind == kindPinnedRow {
			directChild := findDirectChildToward(anc, row)
			if directChild == nil {
				continue
			}
			ancPR := anc.pinnedRowCold()
			if ancPR == nil || !ancPR.prevProjection.valid {
				continue
			}
			zone := pinnedChildZoneForPrev(anc, ancPR.prevProjection.geom, directChild)
			if zone == pinnedZoneCenter {
				continue
			}
			if ancPR.prevProjection.hasFrozenDx {
				_, xfX = ancPR.prevProjection.frozenZone(zone)
				continue
			}
			outerM := computePrevPinnedMetricsWithBaseX(tree, &ancPR.prevProjection, xfX)
			if outerM.active {
				xfX = outerM.zoneNextXF(zone)
			}
			continue
		}
		if sc := anc.scrollCold(); sc != nil && sc.hasPrevOffset {
			xfX -= sc.snappedPrevPhysicalShiftX()
		}
	}
	return xfX
}

func computePrevPinnedMetricsWithBaseX(tree *treeStore, pp *pinnedPrevProjection, baseXFX float32) pinnedRowMetrics {
	if tree == nil || pp == nil || !pp.valid || pp.sourceID == 0 {
		return pinnedRowMetrics{}
	}
	src := tree.arena.resolve(pp.sourceID)
	if src == nil {
		return pinnedRowMetrics{}
	}
	sc := src.scrollCold()
	if sc == nil || !sc.hasPrevOffset {
		return pinnedRowMetrics{}
	}
	prevSnapX := sc.snappedPrevPhysicalShiftX()
	return computePinnedRowMetricsFromState(pp.geom, pp.rowCB, pp.rowCB, pp.srcPadBox, prevSnapX, pp.scale, baseXFX)
}

func pinnedChildZoneForPrev(row *RenderNode, geom pinnedRowGeom, child *RenderNode) pinnedRowZone {
	if row == nil || child == nil {
		return pinnedZoneCenter
	}
	idx := slices.Index(row.children, child)
	if idx < 0 {
		return pinnedZoneCenter
	}
	return pinnedChildZoneAt(geom, idx)
}

func prevPinnedWindowProj(tree *treeStore, row, child *RenderNode) (nextXF, scale float32, ok bool) {
	pr := row.pinnedRowCold()
	if pr == nil || !pr.prevProjection.valid {
		return 0, 0, false
	}
	pp := &pr.prevProjection
	zone := pinnedChildZoneForPrev(row, pp.geom, child)
	if zone == pinnedZoneCenter {
		return 0, 0, false
	}
	if pp.hasFrozenDx {
		dx, frozenXF := pp.frozenZone(zone)
		if dx == 0 {
			return 0, 0, false
		}
		return frozenXF, normalizeScale(pp.scale), true
	}
	if pp.sourceID == 0 {
		return 0, 0, false
	}
	baseXFX := prevPinnedBaseTransformX(tree, row, pp)
	prevM := computePrevPinnedMetricsWithBaseX(tree, pp, baseXFX)
	zoneXF := prevM.zoneNextXF(zone)
	if !prevM.active || zoneXF == prevM.baseXFX {
		return 0, 0, false
	}
	return zoneXF, prevM.scale, true
}

func applyPrevPinnedWindowShiftX(tree *treeStore, row, child *RenderNode, r Rect) (Rect, bool) {
	nextXF, scale, ok := prevPinnedWindowProj(tree, row, child)
	if !ok {
		return r, false
	}
	return projectWindowRectX(r, nextXF, scale), true
}

type pinnedFreezePending struct {
	pr          *pinnedRowCold
	dxStart     float32
	dxEnd       float32
	nextXFStart float32
	nextXFEnd   float32
}

func evalPrevPinnedFreeze(tree *treeStore, row *RenderNode, pr *pinnedRowCold) pinnedFreezePending {
	pp := &pr.prevProjection
	baseXFX := prevPinnedBaseTransformX(tree, row, pp)
	prevM := computePrevPinnedMetricsWithBaseX(tree, pp, baseXFX)
	entry := pinnedFreezePending{
		pr:          pr,
		nextXFStart: baseXFX,
		nextXFEnd:   baseXFX,
	}
	if prevM.active {
		entry.dxStart = prevM.zoneLogicalDx(pinnedZoneStart)
		entry.dxEnd = prevM.zoneLogicalDx(pinnedZoneEnd)
		entry.nextXFStart = prevM.zoneNextXF(pinnedZoneStart)
		entry.nextXFEnd = prevM.zoneNextXF(pinnedZoneEnd)
	}
	return entry
}

func commitPinnedPrevFreezes(pending []pinnedFreezePending) {
	for _, entry := range pending {
		pp := &entry.pr.prevProjection
		pp.frozenDxStart = entry.dxStart
		pp.frozenDxEnd = entry.dxEnd
		pp.frozenNextXFStart = entry.nextXFStart
		pp.frozenNextXFEnd = entry.nextXFEnd
		pp.hasFrozenDx = true
		pp.sourceID = 0
	}
}

func freezePrevProjectionForDeadSource(tree *treeStore, deadNode *RenderNode) {
	if tree == nil || deadNode == nil || len(tree.pinnedRowIDs) == 0 {
		return
	}
	var inline [8]pinnedFreezePending
	pending := inline[:0]
	for _, id := range tree.pinnedRowIDs {
		row := tree.arena.resolve(id)
		if row == nil || row == deadNode || row.flags&flagDead != 0 {
			continue
		}
		pr := row.pinnedRowCold()
		if !canFreezePinnedPrev(pr) {
			continue
		}
		pp := &pr.prevProjection
		if pp.sourceID == deadNode.id || pp.hasAncestor(deadNode.id) || isStrictAncestorOf(deadNode, row) {
			pending = append(pending, evalPrevPinnedFreeze(tree, row, pr))
		}
	}
	commitPinnedPrevFreezes(pending)
}

func (t *treeStore) freezePrevProjectionsForMigration(migratedNode *RenderNode) {
	if t == nil || migratedNode == nil || len(t.pinnedRowIDs) == 0 {
		return
	}
	domID := nodeDomainOverlayID(migratedNode)
	var inline [8]pinnedFreezePending
	pending := inline[:0]
	for _, id := range t.pinnedRowIDs {
		row := t.arena.resolve(id)
		if row == nil || row.flags&flagDead != 0 || nodeDomainOverlayID(row) != domID {
			continue
		}
		pr := row.pinnedRowCold()
		if !canFreezePinnedPrev(pr) {
			continue
		}
		pp := &pr.prevProjection
		if row == migratedNode || pp.sourceID == migratedNode.id || pp.hasAncestor(migratedNode.id) || isStrictAncestorOf(migratedNode, row) {
			pending = append(pending, evalPrevPinnedFreeze(t, row, pr))
		}
	}
	commitPinnedPrevFreezes(pending)
}

// captureMigratedPrevOps snapshots n's pre-migration previous-frame transform
// chain before n.parentPtr is overwritten, preserving an empty slice sentinel
// to block the new parent chain.
func (t *treeStore) captureMigratedPrevOps(n *RenderNode) {
	if t == nil || n == nil {
		return
	}
	t.freezePrevProjectionsForMigration(n)
	if _, exists := t.migratedPrevOps[n.id]; exists {
		return
	}
	var ops []migratedPrevOp
	for child, cur := n, n.parentPtr; cur != nil && !cur.isOverlayHost(); child, cur = cur, cur.parentPtr {
		if cur.kind == kindPinnedRow {
			if nextXF, scale, ok := prevPinnedWindowProj(t, cur, child); ok {
				ops = append(ops, migratedPrevOp{nextXF: nextXF, scale: scale, isPinned: true})
			}
		}
		if sc := cur.scrollCold(); sc != nil && sc.hasPrevOffset {
			shift := sc.presentedPrevScrollShift()
			if shift.X != 0 || shift.Y != 0 {
				ops = append(ops, migratedPrevOp{shiftX: -shift.X, shiftY: -shift.Y})
			}
		}
		if parentOps, ok := t.migratedPrevOps[cur.id]; ok {
			ops = append(ops, parentOps...)
			break
		}
	}
	if ops == nil {
		ops = []migratedPrevOp{}
	}
	if t.migratedPrevOps == nil {
		t.migratedPrevOps = make(map[NodeID][]migratedPrevOp)
	}
	t.migratedPrevOps[n.id] = ops
}

func (t *treeStore) capturePinnedRowReorderedPrevOps(row *RenderNode, oldChildren, newChildren []*RenderNode) {
	pr := row.pinnedRowCold()
	if pr == nil || !pr.prevProjection.valid {
		return
	}
	geom := pr.prevProjection.geom
	for oldIdx, oldCh := range oldChildren {
		if oldCh == nil || oldCh.flags&flagDead != 0 {
			continue
		}
		oldZone := pinnedChildZoneAt(geom, oldIdx)
		newIdx := slices.Index(newChildren, oldCh)
		if newIdx >= 0 && pinnedChildZoneAt(geom, newIdx) == oldZone {
			continue
		}
		t.captureMigratedPrevOps(oldCh)
	}
}

func applyMigratedPrevOps(r Rect, ops []migratedPrevOp, pinnedXDone bool) Rect {
	for _, op := range ops {
		if op.isPinned {
			if !pinnedXDone {
				r = projectWindowRectX(r, op.nextXF, op.scale)
				pinnedXDone = true
			}
			continue
		}
		if !pinnedXDone {
			r.X += op.shiftX
		}
		r.Y += op.shiftY
	}
	return r
}

func applyPinnedWindowShiftX(tree *treeStore, row, child *RenderNode, scale float32, r Rect) (Rect, bool) {
	zone := pinnedChildZone(row, child)
	if zone == pinnedZoneCenter {
		return r, false
	}
	m := computePinnedRowMetrics(tree, row, scale)
	if !m.active {
		return r, false
	}
	nextXF := m.zoneNextXF(zone)
	if nextXF == m.baseXFX {
		return r, false
	}
	return projectWindowRectX(r, nextXF, scale), true
}

func applyPinnedAncestorClip(tree *treeStore, row, child *RenderNode, scale float32, clip Rect, hasClip bool) (Rect, bool, bool) {
	m := computePinnedRowMetrics(tree, row, scale)
	if !m.active {
		return clip, hasClip, true
	}
	zone := pinnedChildZone(row, child)
	if zone != pinnedZoneCenter {
		if hasClip {
			clip = m.projectZoneRect(zone, clip)
		}
		return clip, hasClip, true
	}
	if m.centerClipRight <= m.centerClipLeft {
		return Rect{}, true, false
	}
	centerBand := Rect{
		X:      m.centerClipLeft,
		Y:      -unboundedClipCoord,
		Width:  m.centerClipRight - m.centerClipLeft,
		Height: 2 * unboundedClipCoord,
	}
	if hasClip {
		clip = clip.Intersect(centerBand)
		return clip, true, !clip.Empty()
	}
	return centerBand, true, true
}

func applyScrollbarAncestorPinnedShift(tree *treeStore, row, child *RenderNode, scale float32, winPB *Rect, ancPhysShiftX *float32, pinnedXDone *bool) {
	if *pinnedXDone {
		return
	}
	zone := pinnedChildZone(row, child)
	if zone == pinnedZoneCenter {
		return
	}
	m := computePinnedRowMetrics(tree, row, scale)
	if !m.active {
		return
	}
	nextXF := m.zoneNextXF(zone)
	if nextXF == m.baseXFX {
		return
	}
	*winPB = projectWindowRectX(*winPB, nextXF, scale)
	*ancPhysShiftX -= nextXF
	*pinnedXDone = true
}

// --- Paint, Backdrop, Privacy Mask, Canvas Pre-Scan & Scrollbar Seam ---

func pinnedCenterViewport(m pinnedRowMetrics, childViewport Rect) (Rect, bool) {
	if m.centerClipRight <= m.centerClipLeft {
		return Rect{}, false
	}
	centerClip := Rect{
		X:      m.centerClipLeft,
		Y:      -unboundedClipCoord,
		Width:  m.centerClipRight - m.centerClipLeft,
		Height: 2 * unboundedClipCoord,
	}
	if childViewport.Empty() {
		return centerClip, true
	}
	inter := childViewport.Intersect(centerClip)
	if inter.Empty() {
		return Rect{}, false
	}
	return inter, true
}

// pinnedTrackViewport unprojects childViewport into a pinned zone's layout space.
// Any non-finite input, out-of-domain scale/transform, or non-finite output degrades
// conservatively to Rect{} (uncropped culling sentinel in Paint/Canvas) so valid
// track children are never spuriously culled and non-finite coordinates never propagate.
func pinnedTrackViewport(m pinnedRowMetrics, zone pinnedRowZone, childViewport Rect) Rect {
	if !isFiniteBox(childViewport) {
		return Rect{}
	}
	nextXF := m.zoneNextXF(zone)
	if childViewport.Empty() || nextXF == m.baseXFX {
		return childViewport
	}
	if !isSafePinnedScale(m.scale) || !isSafePinnedPhys64(float64(m.baseXFX)) || !isSafePinnedPhys64(float64(nextXF)) {
		return Rect{}
	}
	inv := 1 / float64(m.scale)
	x0 := float32(float64(m.unprojectZonePtX(zone, childViewport.X)) - inv)
	x1 := float32(float64(m.unprojectZonePtX(zone, childViewport.X+childViewport.Width)) + inv)
	out := Rect{
		X:      x0,
		Y:      childViewport.Y,
		Width:  max(0, x1-x0),
		Height: childViewport.Height,
	}
	if !isFiniteBox(out) {
		return Rect{}
	}
	return out
}

func resolvePinnedLayerTheme(tree *treeStore, row *RenderNode, fallback *Theme) *Theme {
	layerTheme := fallback
	if tree != nil && tree.app != nil {
		if appTheme := tree.app.Theme(); appTheme != nil {
			layerTheme = appTheme
		}
	}
	for cur := row; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if ovTheme := overlayInheritedCtx(cur.overlayCold(), tree).theme; ovTheme != nil {
				layerTheme = ovTheme
			}
			break
		}
	}
	return layerTheme
}

// resolvePinnedBackdropColor resolves the guaranteed-opaque (A == 1) backdrop
// color for a PinnedRow zone without double-attenuating ancestor opacity.
func resolvePinnedBackdropColor(row *RenderNode, rowTheme, layerTheme *Theme) ResolvedColor {
	if rowTheme == nil {
		rowTheme = normalizeTheme(nil)
	}
	if layerTheme == nil {
		layerTheme = rowTheme
	}
	pr := row.pinnedRowCold()
	resolved := pr.pinSurface.Resolve(rowTheme)
	if resolved.A >= 1 {
		return ResolvedColor{R: clamp01Finite(resolved.R), G: clamp01Finite(resolved.G), B: clamp01Finite(resolved.B), A: 1}
	}
	base := resolvePinnedInheritedSurface(row, layerTheme)
	if resolved.A <= 0 {
		return base
	}
	out := blendColorOver(resolved, base)
	out.A = 1
	return out
}

func resolvePinnedInheritedSurface(row *RenderNode, layerTheme *Theme) ResolvedColor {
	acc, _ := resolvePinnedInheritedSurfaceWalk(row, layerTheme)
	if acc.A < 1 {
		acc = blendColorOver(acc, elevationBaseSurface(layerTheme))
	}
	if acc.A < 1 {
		acc = blendColorOver(acc, ResolvedColor{R: 1, G: 1, B: 1, A: 1})
	}
	acc.A = 1
	return acc
}

func resolvePinnedInheritedSurfaceWalk(node *RenderNode, layerTheme *Theme) (ResolvedColor, *Theme) {
	if node == nil || node.isOverlayHost() {
		return layerTheme.Background.Resolve(layerTheme), layerTheme
	}
	acc, curTheme := resolvePinnedInheritedSurfaceWalk(node.parentPtr, layerTheme)
	if ov := node.themeOverride(); ov != nil {
		curTheme = ov
	}
	rs, _ := node.effectiveResolvedStyle()
	if rs == nil {
		return acc, curTheme
	}
	elev := resolveElevation(rs, curTheme)
	if elev.bg.A <= 0 {
		return acc, curTheme
	}
	if elev.bg.A >= 1 || acc.A <= 0 {
		return elev.bg, curTheme
	}
	return blendColorOver(elev.bg, acc), curTheme
}

func findSingleVisibleConcreteBox(n *RenderNode, th *Theme, count *int, found **RenderNode, foundTheme **Theme) {
	if isPinnedWalkSkipped(n) {
		return
	}
	nodeTheme := th
	if ov := n.themeOverride(); ov != nil {
		nodeTheme = ov
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			findSingleVisibleConcreteBox(ch, nodeTheme, count, found, foundTheme)
			if *count > 1 {
				return
			}
		}
		return
	}
	*count++
	*found = n
	*foundTheme = nodeTheme
}

func pinnedZoneHasSingleOpaqueCover(row *RenderNode, startIdx, endIdx int, zoneMinX, zoneMaxX float32, rowPadBox Rect, rowTheme *Theme) bool {
	count := 0
	var only *RenderNode
	var onlyTheme *Theme
	for idx := startIdx; idx < endIdx; idx++ {
		findSingleVisibleConcreteBox(row.children[idx], rowTheme, &count, &only, &onlyTheme)
		if count > 1 {
			return false
		}
	}
	if count != 1 || only == nil {
		return false
	}
	const coverTol float32 = 0.01
	if only.bounds.X > zoneMinX+coverTol ||
		only.bounds.X+only.bounds.Width < zoneMaxX-coverTol ||
		only.bounds.Y > rowPadBox.Y+coverTol ||
		only.bounds.Y+only.bounds.Height < rowPadBox.Y+rowPadBox.Height-coverTol {
		return false
	}
	rs, _ := only.effectiveResolvedStyle()
	return isNodeOpaque(only, rs, onlyTheme)
}

func pinnedZoneSpan(geom pinnedRowGeom, childCount int, zone pinnedRowZone) (has bool, startIdx, endIdx int, minX, maxX float32) {
	if zone == pinnedZoneStart {
		return geom.hasStart, 0, geom.startEndIdx, geom.startMinX, geom.startMaxX
	}
	return geom.hasEnd, geom.endStartIdx, childCount, geom.endMinX, geom.endMaxX
}

func (p *framePipeline) paintPinnedRowTx(
	sc *scene.Scene,
	n *RenderNode,
	nodeTheme *Theme,
	effOpacity float32,
	childViewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
) {
	prevXF := sc.Transform()
	m := computePinnedRowMetricsWithBaseX(p.tree, n, scale, prevXF.X)
	if !m.active {
		for _, ch := range n.children {
			p.paintNodeWithPrivacyTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
		}
		return
	}
	isPrivate := !exemptPrivacy && n.flags&flagPrivate != 0
	p.paintPinnedCenterPassTx(sc, n, m, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
	p.paintPinnedTrackPassTx(sc, n, m, prevXF, pinnedZoneStart, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy, isPrivate)
	p.paintPinnedTrackPassTx(sc, n, m, prevXF, pinnedZoneEnd, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy, isPrivate)
	if n.pinnedRowCold().pinShadow {
		p.paintPinnedShadowsTx(sc, m, nodeTheme, isPrivate)
	}
}

func (p *framePipeline) paintPinnedCenterPassTx(
	sc *scene.Scene,
	n *RenderNode,
	m pinnedRowMetrics,
	nodeTheme *Theme,
	effOpacity float32,
	childViewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
) {
	centerVP, ok := pinnedCenterViewport(m, childViewport)
	if !ok {
		return
	}
	centerClip := Rect{
		X:      m.centerClipLeft,
		Y:      -unboundedClipCoord,
		Width:  m.centerClipRight - m.centerClipLeft,
		Height: 2 * unboundedClipCoord,
	}
	sc.PushClip(toSceneRect(centerClip))
	defer sc.PopClip()
	p.pushPresentedRectClip(centerClip)
	defer p.popPresentedClip()
	for idx := m.geom.startEndIdx; idx < m.geom.endStartIdx; idx++ {
		p.paintNodeWithPrivacyTx(sc, n.children[idx], nodeTheme, effOpacity, centerVP, scale, tx, exemptPrivacy)
	}
}

func (p *framePipeline) paintPinnedTrackPassTx(
	sc *scene.Scene,
	n *RenderNode,
	m pinnedRowMetrics,
	prevXF scene.Transform,
	zone pinnedRowZone,
	nodeTheme *Theme,
	effOpacity float32,
	childViewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
	isPrivate bool,
) {
	hasZone, startIdx, endIdx, zoneMinX, zoneMaxX := pinnedZoneSpan(m.geom, len(n.children), zone)
	if !hasZone {
		return
	}
	nextXF := prevXF
	nextXF.X = m.zoneNextXF(zone)
	if nextXF != prevXF {
		sc.SetTransform(nextXF)
		defer sc.SetTransform(prevXF)
	}
	prevPhys := p.paintPhys
	p.paintPhys = prevPhys.stepPinnedRow(m, zone)
	defer func() { p.paintPhys = prevPhys }()
	if dx := m.zoneLogicalDx(zone); dx != 0 {
		prevShiftLen := len(p.scrollbar.scrollShiftStack)
		prevCurXF := p.scrollbar.curXF
		p.scrollbar.scrollShiftStack = append(p.scrollbar.scrollShiftStack, Point{X: -dx, Y: 0})
		p.scrollbar.curXF = prevCurXF.translate(dx, 0)
		defer p.restoreScrollbarScrollState(prevShiftLen, prevCurXF)
	}
	backdropRect := Rect{
		X:      zoneMinX,
		Y:      m.rowPadBox.Y,
		Width:  max(0, zoneMaxX-zoneMinX),
		Height: m.rowPadBox.Height,
	}
	if !backdropRect.Empty() && !pinnedZoneHasSingleOpaqueCover(n, startIdx, endIdx, zoneMinX, zoneMaxX, m.rowPadBox, nodeTheme) {
		bg := resolvePinnedBackdropColor(n, nodeTheme, resolvePinnedLayerTheme(p.tree, n, nodeTheme))
		sc.AddQuad(scene.Quad{
			Bounds: toSceneRect(backdropRect),
			Fill:   toSceneColor(bg),
		})
		p.recordPresentedOccluder(backdropRect, [4]float32{})
		if isPrivate {
			sc.AddPrivateMask(toSceneRect(backdropRect))
		}
	}
	trackVP := pinnedTrackViewport(m, zone, childViewport)
	for idx := startIdx; idx < endIdx; idx++ {
		p.paintNodeWithPrivacyTx(sc, n.children[idx], nodeTheme, effOpacity, trackVP, scale, tx, exemptPrivacy)
	}
}

func (p *framePipeline) paintPinnedShadowsTx(sc *scene.Scene, m pinnedRowMetrics, nodeTheme *Theme, isPrivate bool) {
	if m.rowPadBox.Height <= 0 || (!m.showLeftEdge && !m.showRightEdge) {
		return
	}
	shadowW := min(pinnedShadowMaxWidth, m.centerClipRight-m.centerClipLeft)
	if shadowW <= 0 {
		return
	}
	sepCol := nodeTheme.Border.Resolve(nodeTheme)
	if sepCol.A <= 0 {
		sepCol = ResolvedColor{R: 0, G: 0, B: 0, A: 0.16}
	}
	sepW := min(pinnedEdgeSeparatorWidth, shadowW)
	if m.showLeftEdge {
		paintPinnedEdgeShadow(sc, m.leftInner, m.rowPadBox.Y, shadowW, m.rowPadBox.Height, sepW, sepCol, true, isPrivate)
	}
	if m.showRightEdge {
		paintPinnedEdgeShadow(sc, m.rightInner-shadowW, m.rowPadBox.Y, shadowW, m.rowPadBox.Height, sepW, sepCol, false, isPrivate)
	}
}

func paintPinnedEdgeShadow(sc *scene.Scene, x0, y0, shadowW, height, sepW float32, sepCol ResolvedColor, fadeRight, isPrivate bool) {
	const steps = 4
	stepW := shadowW / float32(steps)
	for step := range steps {
		alpha := float32(0.14) * float32(steps-step) / float32(steps)
		sx := x0 + float32(step)*stepW
		if !fadeRight {
			sx = x0 + shadowW - float32(step+1)*stepW
		}
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: sx, Y: y0, W: stepW, H: height},
			Fill:   toSceneColor(ResolvedColor{R: 0, G: 0, B: 0, A: alpha}),
		})
	}
	sepX := x0
	if !fadeRight {
		sepX = x0 + shadowW - sepW
	}
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: sepX, Y: y0, W: sepW, H: height},
		Fill:   toSceneColor(sepCol),
	})
	if isPrivate {
		sc.AddPrivateMask(scene.Rect{X: x0, Y: y0, W: shadowW, H: height})
	}
}

func (p *framePipeline) walkPinnedRowCanvasCheck(n *RenderNode, effOpacity float32, childViewport Rect, scale float32, phys physEffectState) bool {
	m := computePinnedRowMetricsWithBaseX(p.tree, n, scale, phys.xf.X)
	if !m.active {
		for _, ch := range n.children {
			if p.walkCanvasCheckSubtree(ch, effOpacity, childViewport, scale, phys) {
				return true
			}
		}
		return false
	}
	if centerVP, ok := pinnedCenterViewport(m, childViewport); ok {
		for idx := m.geom.startEndIdx; idx < m.geom.endStartIdx; idx++ {
			if p.walkCanvasCheckSubtree(n.children[idx], effOpacity, centerVP, scale, phys) {
				return true
			}
		}
	}
	startVP := pinnedTrackViewport(m, pinnedZoneStart, childViewport)
	startPhys := phys.stepPinnedRow(m, pinnedZoneStart)
	for idx := range m.geom.startEndIdx {
		if p.walkCanvasCheckSubtree(n.children[idx], effOpacity, startVP, scale, startPhys) {
			return true
		}
	}
	endVP := pinnedTrackViewport(m, pinnedZoneEnd, childViewport)
	endPhys := phys.stepPinnedRow(m, pinnedZoneEnd)
	for idx := m.geom.endStartIdx; idx < len(n.children); idx++ {
		if p.walkCanvasCheckSubtree(n.children[idx], effOpacity, endVP, scale, endPhys) {
			return true
		}
	}
	return false
}

func (p *framePipeline) recordZeroOpacityPinnedRowOccluders(n *RenderNode, scale float32) {
	m := computePinnedRowMetricsWithBaseX(p.tree, n, scale, p.paintPhys.xf.X)
	if !m.active {
		for _, ch := range n.children {
			p.recordZeroOpacityOccluders(ch, scale)
		}
		return
	}
	if m.centerClipRight > m.centerClipLeft {
		centerClip := Rect{
			X:      m.centerClipLeft,
			Y:      -unboundedClipCoord,
			Width:  m.centerClipRight - m.centerClipLeft,
			Height: 2 * unboundedClipCoord,
		}
		p.pushPresentedRectClip(centerClip)
		for idx := m.geom.startEndIdx; idx < m.geom.endStartIdx; idx++ {
			p.recordZeroOpacityOccluders(n.children[idx], scale)
		}
		p.popPresentedClip()
	}
	p.recordZeroOpacityPinnedTrackOccluders(n, m, pinnedZoneStart, scale)
	p.recordZeroOpacityPinnedTrackOccluders(n, m, pinnedZoneEnd, scale)
}

func (p *framePipeline) recordZeroOpacityPinnedTrackOccluders(n *RenderNode, m pinnedRowMetrics, zone pinnedRowZone, scale float32) {
	hasZone, startIdx, endIdx, _, _ := pinnedZoneSpan(m.geom, len(n.children), zone)
	if !hasZone {
		return
	}
	prevPhys := p.paintPhys
	p.paintPhys = prevPhys.stepPinnedRow(m, zone)
	defer func() { p.paintPhys = prevPhys }()
	if dx := m.zoneLogicalDx(zone); dx != 0 {
		prevShiftLen := len(p.scrollbar.scrollShiftStack)
		prevCurXF := p.scrollbar.curXF
		p.scrollbar.scrollShiftStack = append(p.scrollbar.scrollShiftStack, Point{X: -dx, Y: 0})
		p.scrollbar.curXF = prevCurXF.translate(dx, 0)
		defer p.restoreScrollbarScrollState(prevShiftLen, prevCurXF)
	}
	for idx := startIdx; idx < endIdx; idx++ {
		p.recordZeroOpacityOccluders(n.children[idx], scale)
	}
}

// --- HitTest ---

func hitTestPinnedRow(t *treeStore, row *RenderNode, pt Point, phys physEffectState) *RenderNode {
	var scale float32 = 1
	if t != nil {
		scale = normalizeScale(t.presentedScale)
	}
	m := computePinnedRowMetricsWithBaseX(t, row, scale, phys.xf.X)
	if !m.active {
		for _, ch := range slices.Backward(row.children) {
			if hit := hitTestNode(t, ch, pt, phys); hit != nil {
				return hit
			}
		}
		return nil
	}
	endPt := Point{X: m.unprojectZonePtX(pinnedZoneEnd, pt.X), Y: pt.Y}
	endPhys := phys.stepPinnedRow(m, pinnedZoneEnd)
	for idx := len(row.children) - 1; idx >= m.geom.endStartIdx; idx-- {
		if hit := hitTestNode(t, row.children[idx], endPt, endPhys); hit != nil {
			return hit
		}
	}
	startPt := Point{X: m.unprojectZonePtX(pinnedZoneStart, pt.X), Y: pt.Y}
	startPhys := phys.stepPinnedRow(m, pinnedZoneStart)
	for idx := m.geom.startEndIdx - 1; idx >= 0; idx-- {
		if hit := hitTestNode(t, row.children[idx], startPt, startPhys); hit != nil {
			return hit
		}
	}
	if pt.X >= m.centerClipLeft && pt.X < m.centerClipRight {
		for idx := m.geom.endStartIdx - 1; idx >= m.geom.startEndIdx; idx-- {
			if hit := hitTestNode(t, row.children[idx], pt, phys); hit != nil {
				return hit
			}
		}
	}
	return nil
}

// --- Fixed-Point ScrollIntoView Reveal ---

type pinnedRevealRule struct {
	sourceID NodeID
	row      *RenderNode
	zone     pinnedRowZone
}

type pinnedRevealRuleSet struct {
	inline [4]pinnedRevealRule
	count  int
	extra  []pinnedRevealRule
}

func (rs *pinnedRevealRuleSet) add(rule pinnedRevealRule) {
	if rs.count < len(rs.inline) {
		rs.inline[rs.count] = rule
		rs.count++
		return
	}
	rs.extra = append(rs.extra, rule)
}

func (rs *pinnedRevealRuleSet) findBySource(sourceID NodeID) (pinnedRevealRule, bool) {
	for idx := range rs.count {
		if rs.inline[idx].sourceID == sourceID {
			return rs.inline[idx], true
		}
	}
	for _, rule := range rs.extra {
		if rule.sourceID == sourceID {
			return rule, true
		}
	}
	return pinnedRevealRule{}, false
}

func collectPinnedRevealRules(target, stopAt *RenderNode) pinnedRevealRuleSet {
	var rules pinnedRevealRuleSet
	for child, cur := target, target.parentPtr; cur != nil && cur != stopAt && !cur.isOverlayHost(); child, cur = cur, cur.parentPtr {
		if !isPinnedRowActive(cur) {
			continue
		}
		pr := cur.pinnedRowCold()
		rules.add(pinnedRevealRule{
			sourceID: pr.sourceID,
			row:      cur,
			zone:     pinnedChildZone(cur, child),
		})
	}
	return rules
}

func pinnedRevealSafeBounds(geom pinnedRowGeom, srcPadBox Rect, zone pinnedRowZone) (safeLeft, safeRight float32) {
	safeLeft = srcPadBox.X
	safeRight = srcPadBox.X + srcPadBox.Width
	if zone != pinnedZoneCenter {
		return safeLeft, safeRight
	}
	if hasLeft, _, _, leftW := geom.physicalLeft(); hasLeft {
		safeLeft += leftW
	}
	if hasRight, _, _, rightW := geom.physicalRight(); hasRight {
		safeRight -= rightW
	}
	if safeRight < safeLeft {
		return srcPadBox.X, srcPadBox.X + srcPadBox.Width
	}
	return safeLeft, safeRight
}

func evalPinnedRevealSpan(
	tree *treeStore,
	src *RenderNode,
	rule pinnedRevealRule,
	rowCB, rowPadBox, srcPadBox, targetRect Rect,
	scale, offsetX float32,
) (screenStart, screenEnd float32) {
	s := normalizeScale(scale)
	snapX := float32(math.Round(float64(offsetX) * float64(s)))
	if rule.zone == pinnedZoneCenter {
		s0 := targetRect.X - snapX/s
		return s0, s0 + targetRect.Width
	}
	baseXFX := pinnedRowBaseTransformXWithOverride(tree, rule.row, s, src.id, offsetX)
	m := computePinnedRowMetricsFromState(rule.row.pinnedRowCold().geom, rowCB, rowPadBox, srcPadBox, snapX, s, baseXFX)
	if !m.active || m.zoneNextXF(rule.zone) == m.baseXFX {
		s0 := targetRect.X - snapX/s
		return s0, s0 + targetRect.Width
	}
	outerBaseXFX := pinnedRowBaseTransformX(tree, src, s)
	proj := projectRectToScrollLocalX(targetRect, m.zoneNextXF(rule.zone), outerBaseXFX, s)
	return proj.X, proj.X + proj.Width
}

func projectRevealTargetAcrossScrollWithOffset(
	tree *treeStore,
	scrollNode *RenderNode,
	rules *pinnedRevealRuleSet,
	targetRect Rect,
	scale float32,
	offsetX float32,
) Rect {
	s := normalizeScale(scale)
	snapX := float32(math.Round(float64(offsetX) * float64(s)))
	if rule, ok := rules.findBySource(scrollNode.id); ok && rule.zone != pinnedZoneCenter {
		if isPinnedRowActive(rule.row) {
			pr := rule.row.pinnedRowCold()
			baseXFX := pinnedRowBaseTransformXWithOverride(tree, rule.row, s, scrollNode.id, offsetX)
			mNext := computePinnedRowMetricsFromState(
				pr.geom,
				rowContentBox(tree, rule.row, s),
				nodePaddingBox(tree, rule.row, s),
				nodePaddingBox(tree, scrollNode, s),
				snapX,
				s,
				baseXFX,
			)
			if mNext.active && mNext.zoneNextXF(rule.zone) != mNext.baseXFX {
				outerBaseXFX := pinnedRowBaseTransformX(tree, scrollNode, s)
				return projectRectToScrollLocalX(targetRect, mNext.zoneNextXF(rule.zone), outerBaseXFX, s)
			}
		}
	}
	targetRect.X -= snapX / s
	return targetRect
}

func projectRevealTargetAcrossScroll(tree *treeStore, scrollNode *RenderNode, rules *pinnedRevealRuleSet, targetRect Rect, scale float32) Rect {
	return projectRevealTargetAcrossScrollWithOffset(tree, scrollNode, rules, targetRect, scale, scrollNode.scrollCold().offset.X)
}

func continuousStickyRevealX(
	geom pinnedRowGeom,
	rowCB, srcPadBox Rect,
	zone pinnedRowZone,
	scale float32,
	targetEdge, safeEdge, curX, minX, maxX float32,
	preferRightmost bool,
) float32 {
	if zone == pinnedZoneCenter {
		return clampScrollAxis(targetEdge-safeEdge, minX, maxX)
	}
	maxLeftDx, maxRightDx := pinnedMaxTravel(geom, rowCB, scale)
	isLeft := (zone == pinnedZoneStart) != geom.startIsRight
	var dMin, dMax, gPlat, xLo, xHi float64
	if isLeft {
		_, lMin, _, _ := geom.physicalLeft()
		dMin = 0
		dMax = float64(maxLeftDx)
		gPlat = float64(srcPadBox.X) - float64(lMin)
		xLo = float64(lMin) - float64(srcPadBox.X)
		xHi = xLo + dMax
	} else {
		_, _, rMax, _ := geom.physicalRight()
		dMin = float64(maxRightDx)
		dMax = 0
		gPlat = float64(srcPadBox.X) + float64(srcPadBox.Width) - float64(rMax)
		xHi = float64(rMax) - float64(srcPadBox.X) - float64(srcPadBox.Width)
		xLo = xHi + dMin
	}
	wantG := float64(safeEdge) - float64(targetEdge)
	var rawX float64
	switch {
	case wantG < gPlat:
		rawX = float64(targetEdge) + dMax - float64(safeEdge)
	case wantG > gPlat:
		rawX = float64(targetEdge) + dMin - float64(safeEdge)
	case preferRightmost:
		rawX = min(xHi, float64(curX))
	default:
		rawX = max(xLo, float64(curX))
	}
	return clampScrollAxis(float32(rawX), minX, maxX)
}

// solveStickyAxisReveal computes the minimal horizontal scroll offset revealing
// targetRect within src's safe viewport under rule, using closed-form continuous
// initialization followed by discrete Paint-identical verification and bounded
// monotonic bisection (<= 32 steps) for exact fixed-point convergence.
func solveStickyAxisReveal(
	tree *treeStore,
	src *RenderNode,
	sc *scrollCold,
	rule pinnedRevealRule,
	targetRect, srcPadBox Rect,
	scale float32,
) float32 {
	return solveStickyAxisRevealMetrics(tree, src, sc, sc.offset.X, sc.min.X, sc.max.X, rule, targetRect, srcPadBox, scale)
}

func solveStickyAxisRevealMetrics(
	tree *treeStore,
	src *RenderNode,
	sc *scrollCold,
	curX, minX, maxX float32,
	rule pinnedRevealRule,
	targetRect, srcPadBox Rect,
	scale float32,
) float32 {
	if !sc.canScrollX || maxX <= minX {
		return curX
	}
	geom := rule.row.pinnedRowCold().geom
	rowCB := rowContentBox(tree, rule.row, scale)
	rowPadBox := nodePaddingBox(tree, rule.row, scale)
	safeLeft, safeRight := pinnedRevealSafeBounds(geom, srcPadBox, rule.zone)

	curStart, curEnd := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, curX)
	if curStart < safeLeft {
		candX := continuousStickyRevealX(geom, rowCB, srcPadBox, rule.zone, scale, targetRect.X, safeLeft, curX, minX, curX, true)
		s0, e0 := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, candX)
		if s0 >= safeLeft {
			if targetRect.Width <= safeRight-safeLeft && e0 > safeRight {
				return bisectStickyRevealLeft(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, safeLeft, candX, curX)
			}
			return candX
		}
		minS0, _ := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, minX)
		if minS0 < safeLeft {
			return minX
		}
		return bisectStickyRevealLeft(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, safeLeft, minX, candX)
	}
	if curEnd > safeRight {
		candX := continuousStickyRevealX(geom, rowCB, srcPadBox, rule.zone, scale, targetRect.X+targetRect.Width, safeRight, curX, curX, maxX, false)
		s0, e0 := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, candX)
		if e0 <= safeRight {
			if targetRect.Width <= safeRight-safeLeft && s0 < safeLeft {
				return bisectStickyRevealRight(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, safeRight, curX, candX)
			}
			return candX
		}
		_, maxE := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, maxX)
		if maxE > safeRight {
			return maxX
		}
		return bisectStickyRevealRight(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, safeRight, candX, maxX)
	}
	return curX
}

func bisectStickyRevealLeft(
	tree *treeStore,
	src *RenderNode,
	rule pinnedRevealRule,
	rowCB, rowPadBox, srcPadBox, targetRect Rect,
	scale, safeLeft, lo, hi float32,
) float32 {
	for range 32 {
		mid := float32((float64(lo) + float64(hi)) * 0.5)
		if mid == lo || mid == hi {
			break
		}
		ms0, _ := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, mid)
		if ms0 >= safeLeft {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo
}

func bisectStickyRevealRight(
	tree *treeStore,
	src *RenderNode,
	rule pinnedRevealRule,
	rowCB, rowPadBox, srcPadBox, targetRect Rect,
	scale, safeRight, lo, hi float32,
) float32 {
	for range 32 {
		mid := float32((float64(lo) + float64(hi)) * 0.5)
		if mid == lo || mid == hi {
			break
		}
		_, me := evalPinnedRevealSpan(tree, src, rule, rowCB, rowPadBox, srcPadBox, targetRect, scale, mid)
		if me <= safeRight {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi
}

// --- Visibility Observer Occluder Set & 2D Scanline Union ---

type pinnedOccluderSet struct {
	inline [4]rect64
	count  int
	extra  []rect64
}

func (s *pinnedOccluderSet) len() int {
	return s.count + len(s.extra)
}

func (s *pinnedOccluderSet) at(idx int) rect64 {
	if idx < s.count {
		return s.inline[idx]
	}
	return s.extra[idx-s.count]
}

func (s *pinnedOccluderSet) add(r rect64) {
	if !(r.x1 > r.x0 && r.y1 > r.y0) {
		return
	}
	if s.count < len(s.inline) {
		s.inline[s.count] = r
		s.count++
		return
	}
	s.extra = append(s.extra, r)
}

func addPinnedCenterOccluders(occs *pinnedOccluderSet, m pinnedRowMetrics) {
	s64 := float64(m.scale)
	srcWinLeft := float64(m.visLeft) + float64(m.baseXFX)/s64
	srcWinRight := float64(m.visRight) + float64(m.baseXFX)/s64
	if hasLeft, lMin, lMax, _ := m.geom.physicalLeft(); hasLeft {
		x0 := min((float64(lMin)*s64+float64(m.nextXFL))/s64, srcWinLeft)
		x1 := (float64(lMax)*s64 + float64(m.nextXFL)) / s64
		occs.add(rect64{
			x0: x0,
			y0: -float64(unboundedClipCoord),
			x1: x1,
			y1: float64(unboundedClipCoord),
		})
	}
	if hasRight, rMin, rMax, _ := m.geom.physicalRight(); hasRight {
		x0 := (float64(rMin)*s64 + float64(m.nextXFR)) / s64
		x1 := max((float64(rMax)*s64+float64(m.nextXFR))/s64, srcWinRight)
		occs.add(rect64{
			x0: x0,
			y0: -float64(unboundedClipCoord),
			x1: x1,
			y1: float64(unboundedClipCoord),
		})
	}
}

func applyObserverPinnedAncestor(
	t *treeStore,
	row, directChild *RenderNode,
	scale float32,
	occs *pinnedOccluderSet,
	hasPinnedX *bool,
	pinnedXF, innerShiftX *float32,
) {
	m := computePinnedRowMetrics(t, row, scale)
	if !m.active {
		return
	}
	zone := pinnedChildZone(row, directChild)
	if zone == pinnedZoneCenter {
		addPinnedCenterOccluders(occs, m)
		return
	}
	nextXF := m.zoneNextXF(zone)
	if nextXF != m.baseXFX {
		*hasPinnedX = true
		*pinnedXF = nextXF
		*innerShiftX = 0
	}
}

func observerRectInWindow(r Rect, shift Point, hasPinnedX bool, pinnedXF, innerShiftX, scale float32) Rect {
	if !hasPinnedX {
		return Rect{X: r.X - shift.X, Y: r.Y - shift.Y, Width: r.Width, Height: r.Height}
	}
	return projectWindowRectX(Rect{X: r.X - innerShiftX, Y: r.Y - shift.Y, Width: r.Width, Height: r.Height}, pinnedXF, scale)
}

type interval64 struct {
	lo, hi float64
}

func intervalCovered(lo, hi float64, segs []interval64) bool {
	if len(segs) == 0 {
		return false
	}
	slices.SortFunc(segs, func(a, b interval64) int {
		return cmp.Compare(a.lo, b.lo)
	})
	cur := lo
	for _, seg := range segs {
		if seg.hi <= cur {
			continue
		}
		if seg.lo > cur {
			return false
		}
		cur = max(cur, seg.hi)
		if cur >= hi {
			return true
		}
	}
	return cur >= hi
}

func sentinelSurvivesOccluders(inter rect64, occs *pinnedOccluderSet) bool {
	wZero := inter.x1 == inter.x0
	hZero := inter.y1 == inter.y0
	if wZero && hZero {
		for idx := range occs.len() {
			o := occs.at(idx)
			if inter.x0 >= o.x0 && inter.x0 < o.x1 && inter.y0 >= o.y0 && inter.y0 < o.y1 {
				return false
			}
		}
		return true
	}
	var segsBuf [8]interval64
	segs := segsBuf[:0]
	if wZero {
		for idx := range occs.len() {
			o := occs.at(idx)
			if inter.x0 >= o.x0 && inter.x0 < o.x1 && o.y1 > inter.y0 && o.y0 < inter.y1 {
				segs = append(segs, interval64{lo: max(o.y0, inter.y0), hi: min(o.y1, inter.y1)})
			}
		}
		return !intervalCovered(inter.y0, inter.y1, segs)
	}
	for idx := range occs.len() {
		o := occs.at(idx)
		if inter.y0 >= o.y0 && inter.y0 < o.y1 && o.x1 > inter.x0 && o.x0 < inter.x1 {
			segs = append(segs, interval64{lo: max(o.x0, inter.x0), hi: min(o.x1, inter.x1)})
		}
	}
	return !intervalCovered(inter.x0, inter.x1, segs)
}

func occludedUnionArea(inter rect64, occs *pinnedOccluderSet) float64 {
	var clippedBuf [8]rect64
	clipped := clippedBuf[:0]
	var xsBuf [16]float64
	xs := xsBuf[:0]
	for idx := range occs.len() {
		o := occs.at(idx)
		c, ok := intersectRect64(inter, o, false)
		if !ok {
			continue
		}
		clipped = append(clipped, c)
		xs = append(xs, c.x0, c.x1)
	}
	if len(clipped) == 0 {
		return 0
	}
	slices.Sort(xs)
	var ysBuf [8]interval64
	var total float64
	for i := 0; i+1 < len(xs); i++ {
		x0, x1 := xs[i], xs[i+1]
		if !(x1 > x0) {
			continue
		}
		ys := ysBuf[:0]
		for _, c := range clipped {
			if c.x0 <= x0 && c.x1 >= x1 {
				ys = append(ys, interval64{lo: c.y0, hi: c.y1})
			}
		}
		if len(ys) == 0 {
			continue
		}
		total += (x1 - x0) * mergedIntervalLength(ys)
	}
	return total
}

func mergedIntervalLength(segs []interval64) float64 {
	slices.SortFunc(segs, func(a, b interval64) int {
		return cmp.Compare(a.lo, b.lo)
	})
	curLo, curHi := segs[0].lo, segs[0].hi
	var sum float64
	for _, seg := range segs[1:] {
		if seg.lo > curHi {
			sum += curHi - curLo
			curLo, curHi = seg.lo, seg.hi
		} else if seg.hi > curHi {
			curHi = seg.hi
		}
	}
	return sum + (curHi - curLo)
}

func finalizeVisibilityWithOccluders(
	elem64 rect64,
	elemArea float64,
	isSentinel bool,
	hasStaticClip bool,
	staticClip rect64,
	eff rect64,
	threshold float32,
	occs *pinnedOccluderSet,
) VisibilityInfo {
	if occs.len() == 0 {
		return finalizeVisibilityIntersection(elem64, elemArea, isSentinel, hasStaticClip, staticClip, eff, threshold)
	}
	cur := elem64
	if hasStaticClip {
		var ok bool
		cur, ok = intersectRect64(cur, staticClip, isSentinel)
		if !ok {
			return VisibilityInfo{}
		}
	}
	inter, ok := intersectRect64(cur, eff, isSentinel)
	if !ok {
		return VisibilityInfo{}
	}
	if isSentinel {
		if !sentinelSurvivesOccluders(inter, occs) {
			return VisibilityInfo{}
		}
		return VisibilityInfo{Visible: true, Ratio: 1}
	}
	interArea := (inter.x1 - inter.x0) * (inter.y1 - inter.y0)
	visArea := interArea - occludedUnionArea(inter, occs)
	if !(visArea > 0) || !isFinite64(visArea) {
		return VisibilityInfo{}
	}
	rawRatio := min(max(visArea/elemArea, 0), 1)
	ratio := float32(rawRatio)
	if threshold == 0 {
		return VisibilityInfo{Visible: true, Ratio: ratio}
	}
	if threshold >= 1 {
		return VisibilityInfo{Visible: rawRatio+fullThresholdTolerance >= 1, Ratio: ratio}
	}
	return VisibilityInfo{Visible: ratio >= threshold, Ratio: ratio}
}

// --- A11y / Semantics Sticky Coordinate Projection (D4663 #S11) ---

func pinnedRowWindowShift(tree *treeStore, row *RenderNode, anc semAncCtx) (shiftX, shiftY float32) {
	if anc.hasPinnedProj {
		return anc.pinnedShiftX, anc.pinnedShiftY
	}
	var scale float32 = 1
	if tree != nil {
		scale = normalizeScale(tree.presentedScale)
	}
	for cur := row.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable == 0 {
			continue
		}
		if sc := cur.scrollCold(); sc != nil {
			sh := sc.presentedScrollShift(scale)
			shiftX -= sh.X
			shiftY -= sh.Y
		}
	}
	return normFiniteZero(shiftX), normFiniteZero(shiftY)
}

func semNodeProjectedBounds(tree *treeStore, n *RenderNode, anc semAncCtx) Rect {
	if !anc.hasPinnedProj && n.kind != kindPinnedRow {
		return n.bounds
	}
	return shiftRectToWindowCoords(tree, n, n.bounds)
}

func (p *framePipeline) stagePinnedSemanticsDirtyForScroll(scratch *semExportScratch) (dirty bool, nextScale float32, hasScale bool) {
	if p == nil || p.verifyOnly || p.tree == nil || len(p.tree.pinnedRowIDs) == 0 {
		return false, 0, false
	}
	scale := normalizeScale(p.tree.presentedScale)
	scaleChanged := p.lastPinnedSemScale != 0 && p.lastPinnedSemScale != scale
	if scaleChanged || p.tree.sem.pinnedScrollPending {
		for _, id := range p.tree.pinnedRowIDs {
			row := p.tree.arena.resolve(id)
			if row != nil && row.flags&(flagDead|flagHidden) == 0 && row.kind == kindPinnedRow {
				stagePinnedSubtreeSemanticsDirty(scratch, p.tree, row)
				dirty = true
			}
		}
		return dirty, scale, true
	}
	if len(p.dirtyScrollPrev) == 0 {
		return false, scale, true
	}
	for _, scrollID := range p.dirtyScrollPrev {
		scrollNode := p.tree.arena.resolve(scrollID)
		if scrollNode == nil || scrollNode.flags&flagDead != 0 {
			continue
		}
		if stagePinnedScrollSemDirty(scratch, p.tree, scrollNode) {
			dirty = true
		}
	}
	return dirty, scale, true
}

func stagePinnedScrollSemDirty(scratch *semExportScratch, t *treeStore, scrollNode *RenderNode) bool {
	marked := false
	for _, rowID := range t.pinnedRowIDs {
		row := t.arena.resolve(rowID)
		if row == nil || row.flags&(flagDead|flagHidden) != 0 || row.kind != kindPinnedRow {
			continue
		}
		if scrollNode == row || isStrictAncestorOf(scrollNode, row) {
			scratch.recordAnonDirtyNode(t, row)
			marked = true
		} else if isStrictAncestorOf(row, scrollNode) {
			scratch.recordAnonDirtyNode(t, scrollNode)
			marked = true
		}
	}
	return marked
}

func stagePinnedSubtreeSemanticsDirty(scratch *semExportScratch, t *treeStore, n *RenderNode) {
	if isPinnedWalkSkipped(n) {
		return
	}
	scratch.recordAnonDirtyNode(t, n)
	for _, ch := range n.children {
		stagePinnedSubtreeSemanticsDirty(scratch, t, ch)
	}
}
