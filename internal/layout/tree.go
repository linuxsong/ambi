// Ported from Taffy (MIT), commit 0064bd5, src/tree/layout.rs,
// src/tree/traits.rs and src/tree/taffy_tree.rs.

package layout

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// LeafBaselines reports optional vertical baselines of a leaf node, measured
// from the top edge of its content box in logical pixels.
//
// First is the first-line baseline when HasFirst is true.
// Last and HasLast are reserved for future last-line baseline alignment and
// are not yet consumed by the layout engine.
type LeafBaselines struct {
	First    float32
	Last     float32
	HasFirst bool
	HasLast  bool
}

// Leaf measures the content of a leaf node (for example, text) and reports
// its baselines.
//
// Within one [Tree.Compute], Measure must return the same size whenever it is
// called with the same arguments: Compute reuses the result of an earlier
// call on the same node with bit-identical arguments (or canonical sizing
// queries when the leaf implements [SizingLeaf]) instead of calling Measure
// again, so it may call Measure fewer times than the layout algorithm asks.
// Results may change between Computes; call [Tree.MarkDirty] when they do.
// Baselines must likewise be stable for a given content size within a
// Compute. Baseline queries may reuse a previous answer in the same run.
type Leaf interface {
	Measure(known Size[float32], available Size[AvailableSpace]) Size[float32]
	Baselines(content Size[float32]) LeafBaselines
}

// LeafSizing describes which inputs affect a leaf's raw intrinsic size before
// known dimensions override the returned axes (ADR-097 L1).
type LeafSizing uint8

const (
	// LeafSizingGeneral means Measure may depend on any component of known
	// and available dimensions; results are reused only for bit-identical
	// arguments within a Compute.
	LeafSizingGeneral LeafSizing = iota
	// LeafSizingConstant means Measure depends only on the leaf's content:
	// it ignores available space and only replaces returned axes when the
	// corresponding known dimension is non-NaN.
	LeafSizingConstant
	// LeafSizingHeightForWidth means Measure depends only on a single width
	// query (MinContent, MaxContent, or a definite width from known.Width or
	// definite available.Width), ignores available.Height, and only replaces
	// returned axes when the corresponding known dimension is non-NaN.
	LeafSizingHeightForWidth
)

// SizingLeaf is an optional interface implemented by a [Leaf] to declare its
// [LeafSizing] mode so [Tree.Compute] can cache canonical intrinsic queries.
// Leaves that do not implement SizingLeaf default to [LeafSizingGeneral].
type SizingLeaf interface {
	Leaf
	Sizing() LeafSizing
}

// MeasureFunc adapts a size-only measurement callback to [Leaf] with no
// reported baselines.
//
// All sizes are content-box sizes (excluding padding, border and scrollbar
// gutters): known holds the dimensions that are already determined (NaN =
// unknown), available the space available to the content, and the function
// returns the size of the content. It is not called when both dimensions are
// known, and known dimensions in the result are replaced by the known
// values. A NaN result is treated as 0. A definite available space may be
// smaller than the content's minimum size (or even negative). Like
// [Leaf.Measure], the function must return the same size for the same
// arguments within one [Tree.Compute].
type MeasureFunc func(known Size[float32], available Size[AvailableSpace]) Size[float32]

// Measure returns the measured content size of the leaf.
func (f MeasureFunc) Measure(known Size[float32], available Size[AvailableSpace]) Size[float32] {
	return f(known, available)
}

// Baselines returns the zero [LeafBaselines] (no baseline reported).
func (MeasureFunc) Baselines(Size[float32]) LeafBaselines {
	return LeafBaselines{}
}

func normalizeLeaf(leaf Leaf) Leaf {
	if f, ok := leaf.(MeasureFunc); ok && f == nil {
		return nil
	}
	return leaf
}

// Options configures [Tree.Compute].
type Options struct {
	// RoundingScale enables pixel snapping: when > 0, edges are rounded to
	// multiples of 1/RoundingScale (for example the window's backing scale
	// factor) using Taffy's cumulative rounding, which never leaves gaps
	// between adjacent boxes. 0 disables rounding.
	RoundingScale float32
	// RoundingOrigin is the unrounded position of the root's containing
	// block. Use it when computing a detached subtree in viewport coordinates.
	RoundingOrigin Point[float32]
}

type physBorderUndoEntry struct {
	id   NodeID
	prev Rect[int32]
}

type unroundedUndoEntry struct {
	id            NodeID
	prev          nodeLayout64
	prevEnd       Point[float64]
	prevCollapsed bool
}

type finalUndoEntry struct {
	id   NodeID
	prev nodeLayout
}

// PhysRect holds a node's snapped viewport-relative border-box edges in
// integer physical pixels.
type PhysRect struct {
	X0, Y0, X1, Y1 int32
}

type physNodeGeom struct {
	borderBox PhysRect
	content   PhysRect
	overflow  Rect[int32]
	scrollbar Size[int32]
	scrollMax Size[float32]
}

// PhysicalGeometry is a node's committed geometry in integer physical pixels.
// All boxes are viewport-relative; overflow and scroll offsets are measured
// from the node's direction-aware scroll origin.
type PhysicalGeometry struct {
	Scale         float32
	BorderBox     PhysRect
	PaddingBox    PhysRect
	ScrollportBox PhysRect
	ContentBox    PhysRect
	Border        Rect[int32]
	Scrollbar     Size[int32]
	ContentSize   Size[int32]
	OverflowStart Point[int32]
	ScrollMin     Point[int32]
	ScrollMax     Point[int32]
}

// Layout is the computed layout of a node.
type Layout struct {
	// Order is the node's index among its parent's children.
	Order uint32
	// Location is the top-left corner of the node's border box relative to
	// its parent's border box.
	Location Point[float32]
	// Size is the size of the node's border box.
	Size Size[float32]
	// ContentSize is the extent of the node's scrollable overflow, measured
	// from the scroll origin (the top-left corner of the padding box in LTR,
	// the top-right corner in RTL). See ScrollWidth and ScrollHeight.
	ContentSize Size[float32]
	// OverflowInlineStart is the signed start of the overflow measured on
	// the same inline axis as ContentSize (negative before the origin).
	OverflowInlineStart float32
	// OverflowBlockStart is the signed start of the overflow measured on
	// the block axis (negative above the scroll origin).
	OverflowBlockStart float32
	// Border, Padding and Margin are the resolved edges (auto margins are
	// resolved; margins are never rounded).
	Border, Padding, Margin Rect[float32]
	// Scrollbar is the space reserved for scrollbars in each dimension.
	Scrollbar     Size[float32]
	physScrollMax Size[float32]
	hasPhysScroll bool
}

// ScrollWidth returns the maximum horizontal scroll offset of the node.
func (l Layout) ScrollWidth() float32 {
	if l.hasPhysScroll {
		return l.physScrollMax.Width
	}
	return f32Max(0, l.ContentSize.Width+f32Min(l.Scrollbar.Width, l.Size.Width)-l.Size.Width+l.Border.Left+l.Border.Right)
}

// ObservedConstraints holds the logical-pixel content-box bounds from the most
// recent PerformLayout pass. Tight bounds are independent of the observed
// subtree; loose maxima are soft offers which automatic minimum sizes may exceed.
// Active is false when the node has not been laid out, is hidden/collapsed, or
// had its subtree cache cleared.
type ObservedConstraints struct {
	MinWidth  float64
	MaxWidth  float64
	MinHeight float64
	MaxHeight float64
	Active    bool
}

// ScrollHeight returns the maximum vertical scroll offset of the node.
func (l Layout) ScrollHeight() float32 {
	if l.hasPhysScroll {
		return l.physScrollMax.Height
	}
	return f32Max(0, l.ContentSize.Height+f32Min(l.Scrollbar.Height, l.Size.Height)-l.Size.Height+l.Border.Top+l.Border.Bottom)
}

// nodeLayout is the rounded float32 layout projection stored in node.final.
type nodeLayout struct {
	order                  uint32
	location               Point[float32]
	size                   Size[float32]
	scrollableOverflowRect Rect[float32]
	scrollbarSize          Size[float32]
	border, padding        Rect[float32]
	margin                 Rect[float32]
}

// nodeLayout64 is the continuous float64 layout stored in node.unrounded
// (physical px when RoundingScale > 0, logical px when 0; D4681).
type nodeLayout64 struct {
	location               Point[float64]
	size                   Size[float64]
	scrollableOverflowRect Rect[float64]
	scrollbarSize          Size[float64]
	border, padding        Rect[float64]
	margin                 Rect[float64]
	order                  uint32
}

func layoutWithOrder(order uint32) nodeLayout     { return nodeLayout{order: order} }
func layoutWithOrder64(order uint32) nodeLayout64 { return nodeLayout64{order: order} }

// runMode distinguishes geometry commits from size and baseline queries.
type runMode uint8

const (
	runModePerformLayout runMode = iota
	runModeComputeSize
	runModeBaseline
	runModePerformHiddenLayout
)

func (m runMode) query() bool { return m == runModeComputeSize || m == runModeBaseline }

// sizingMode says whether the node's size styles are taken into account.
type sizingMode uint8

const (
	sizingModeContentSize sizingMode = iota
	sizingModeInherentSize
)

type requestedAxis uint8

const (
	requestedAxisHorizontal requestedAxis = iota
	requestedAxisVertical
	requestedAxisBoth
)

type absoluteAxis uint8

const (
	absoluteAxisHorizontal absoluteAxis = iota
	absoluteAxisVertical
)

func (a absoluteAxis) requested() requestedAxis {
	if a == absoluteAxisHorizontal {
		return requestedAxisHorizontal
	}
	return requestedAxisVertical
}

func (a absoluteAxis) otherAxis() absoluteAxis {
	if a == absoluteAxisHorizontal {
		return absoluteAxisVertical
	}
	return absoluteAxisHorizontal
}

// layoutInput holds the constraints passed by a parent when laying out a
// node in the solver's continuous float64 domain. (Taffy's
// vertical_margins_are_collapsible is block-only and always false here, so it
// is omitted.)
type layoutInput struct {
	runMode    runMode
	sizingMode sizingMode
	axis       requestedAxis
	// knownDimensions are dimensions that must be taken as fixed.
	knownDimensions Size[optF64]
	// knownDimensionsAreDefinite says whether each known dimension is
	// definite for percentage resolution and line breaking. Ignored for
	// unknown dimensions.
	knownDimensionsAreDefinite Size[bool]
	// parentSize is used for percentage resolution.
	parentSize Size[optF64]
	// availableSpace is the space available to the node's border box (the
	// parent has already subtracted the node's margins).
	availableSpace Size[availableSpace64]
}

var hiddenLayoutInput = layoutInput{
	runMode:                    runModePerformHiddenLayout,
	knownDimensions:            sizeNone,
	knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
	parentSize:                 sizeNone,
	availableSpace:             maxContentSize64,
	sizingMode:                 sizingModeInherentSize,
	axis:                       requestedAxisBoth,
}

// layoutOutput is the result of laying out a node, returned to its parent.
// Always construct it with outputFromSizes or outputFromOuterSize, since a
// zero firstBaseline would mean Some(0).
type layoutOutput struct {
	size                   Size[float64]
	scrollableOverflowRect Rect[float64]
	firstBaseline          optF64
	// oofCandidates are the out-of-flow children waiting for the
	// out-of-flow positioning pass (only set by container PerformLayout runs).
	oofCandidates []oofCandidate
	// oofPositioningArea is the area against which the insets of
	// out-of-flow children resolve (valid if hasOOFPositioningArea).
	oofPositioningArea    oofPositioningArea
	hasOOFPositioningArea bool
	// gridInfo carries resolved grid tracks for out-of-flow children (owned by
	// gridOOFInfoPool until consumed by computeOOFLayout).
	gridInfo *gridOOFInfo
}

func outputFromSizes(size Size[float64], overflow Rect[float64], firstBaseline optF64) layoutOutput {
	return layoutOutput{size: size, scrollableOverflowRect: overflow, firstBaseline: firstBaseline}
}

func outputFromOuterSize(size Size[float64]) layoutOutput {
	return outputFromSizes(size, Rect[float64]{}, none)
}

var hiddenLayoutOutput = outputFromOuterSize(Size[float64]{})

type node struct {
	style     Style
	leaf      Leaf
	children  []NodeID
	parent    NodeID
	hasParent bool
	alive     bool
	// pending marks a changed node whose parent's caches are checked by
	// the next Compute (see revalidate).
	pending bool
	// parentSizeDeps caches whether this node's own style resolves percentages
	// against parentSize.Width / parentSize.Height (packed in padding byte; ADR-097 L3a).
	parentSizeDeps uint8
	childMark      uint64 // duplicate detection without a temporary map
	// cacheGen identifies the current contents of cache: it changes
	// whenever the cache is cleared. evictedGen is the parent's cacheGen
	// when this node last dropped a cache entry for a different question.
	// A wrapped-around match only disables a cutoff.
	cacheGen, evictedGen uint32
	cache                cache
	unrounded            nodeLayout64
	final                nodeLayout
	// roundScale is the RoundingScale used for final (> 0 when rounded; 0 means
	// unrounded). Placed right after final (92 B + 4 B = 96 B, 8-aligned) so
	// unsafe.Sizeof(node{}) stays at 1472 B on 64-bit platforms (D4681).
	roundScale float32
	// changed is the generation of the Compute in which the node's Layout or
	// children, or a descendant's, last changed (see ChangedSince). A
	// change between Computes counts toward the next one.
	changed uint64
	// Incremental rounding: layoutChanged marks a changed unrounded layout,
	// subtreeChanged a changed descendant, unroundedCollapsed / collapsed hold
	// toolbar overflow hiding before and after rounding, roundRTL is the
	// direction the physical geometry was last committed with (so readers never
	// see a live, uncommitted Style.Direction), and roundOrigin is the parent's
	// cumulative physical position used when final was last computed.
	layoutChanged, subtreeChanged bool
	unroundedCollapsed, collapsed bool
	roundRTL                      bool
	roundOrigin                   Point[float64]
}

type rootCacheState struct {
	root      NodeID
	available Size[AvailableSpace]
	scale     float32
}

type nodeErrSet struct {
	style        error
	styleFromSet bool
	toolbar      error
	children     error
}

func (e nodeErrSet) first() error {
	if e.style != nil {
		return e.style
	}
	if e.toolbar != nil {
		return e.toolbar
	}
	return e.children
}

func (e nodeErrSet) empty() bool {
	return e.style == nil && e.toolbar == nil && e.children == nil
}

// Tree is a flexbox layout tree with stable node handles and persistent
// measurement caches. A mutation invalidates the changed node; the next
// Compute recomputes its ancestors only as far as their results depend on the
// change. Reset removes all nodes while retaining capacity for a full rebuild.
// A Tree is not safe for concurrent use.
type Tree struct {
	nodes     []node
	free      []NodeID
	live      int
	leafCount int
	childSeq  uint64
	cacheSeq  uint32
	err       error
	nodeErrs  map[NodeID]nodeErrSet
	// roundAll is transient for a single Compute (cleared on exit): it forces
	// the rounding pass of that Compute to visit every node under root.
	roundAll bool
	// activeRoundingScale is transient for a single Compute (cleared on exit):
	// when > 0, resolveBorder quantizes borders before layout (ADR-137 Q5=A).
	activeRoundingScale float32
	// physGeoms holds each node's committed integer physical geometry for the
	// latest rounded Compute, indexed by NodeID. Stored out-of-line to keep
	// unsafe.Sizeof(node{}) at 1472 B (D4681).
	physGeoms []physNodeGeom
	// physBorders holds each node's quantized integer physical border widths
	// indexed by NodeID, avoiding float32 round-trip truncation at
	// non-power-of-two scales (ADR-137 Q5=A).
	physBorders []Rect[int32]
	// physEnds holds each node's border-box end edges (right, bottom) relative
	// to its parent's border box, indexed by NodeID. Like the start edges in
	// unrounded.location they are canonical values: location + size may differ
	// in the last bits from an edge shared with a sibling or the parent.
	// Written only with unrounded, and only when RoundingScale > 0.
	physEnds []Point[float64]
	// physBorderUndo, unroundedUndo, and finalUndo record modified entries for
	// the current Compute so a panic rolls them back in O(dirty) without
	// copying tables. unroundedUndoGen deduplicates snapshots via undoEpoch.
	physBorderUndo   []physBorderUndoEntry
	unroundedUndo    []unroundedUndoEntry
	finalUndo        []finalUndoEntry
	unroundedUndoGen []uint64
	undoEpoch        uint64

	// Changed nodes awaiting revalidation, and per-depth work lists.
	pending []NodeID
	byDepth [][]NodeID

	// The current Compute's Leaf.Measure results (see recallMeasure).
	// lastMeasured holds index+1 of each node's latest record in measured,
	// 0 if none; both are emptied when a Compute starts.
	measured     []leafMeasure
	lastMeasured []uint32
	baselines    *baselineQueries // allocated on the first baseline query

	// layoutWrites counts the runs of computeChildLayout that wrote stored
	// layouts: full layouts that missed the cache, and hidden layouts.
	layoutWrites uint64
	// stats counts runs per node in ambi_metrics builds (stats_on.go) and is
	// empty otherwise.
	stats treeStats
	// check verifies cache hits and leaf purity in ambi_layoutcheck builds
	// (check_on.go) and is empty otherwise (ADR-097).
	check treeCheck

	// Cached layout state per top-level root (!hasParent). Linear scan keeps
	// steady-state frames allocation-free for typical root counts.
	roots []rootCacheState

	// generation counts completed Computes; it survives Reset, so reused
	// handles are always newer than the layouts they replace.
	generation uint64

	// Scratch buffers reused across containers and frames.
	tbOrderPool       [][]int
	tbKeepPool        [][]bool
	tbNodePool        [][]NodeID
	itemPool          [][]flexItem
	linePool          [][]flexLine
	oofPool           [][]oofCandidate
	gridItemPool      [][]gridItem
	gridPending       []nodeLayout64 // baseline-aligned boxes, scoped to a grid layout
	gridPlacementPool [][]itemPlacement
	gridTrackPool     [][]gridTrack
	gridOccupancyPool []*cellOccupancyMatrix
	gridItemIdxPool   [][]int
	gridOOFInfoPool   []*gridOOFInfo

	// Lazy feed-forward constraint observation ledgers (zero cost when empty).
	observedConstraints map[NodeID]ObservedConstraints
	observedSubtree     map[NodeID]int
	observedFeedForward map[NodeID]feedForwardCtx
	curFeedForward      feedForwardCtx
}

// NewTree returns an empty tree.
func NewTree() *Tree { return &Tree{} }

// Reset removes all nodes, keeping allocated memory for reuse.
func (t *Tree) Reset() {
	t.resetMeasures()
	t.gridPending = t.gridPending[:0]
	if t.baselines != nil {
		t.baselines.memo.reset()
		t.baselines.deps.reset()
	}
	for i := range t.nodes {
		children := t.nodes[i].children[:0]
		t.nodes[i] = node{children: children}
	}
	t.nodes = t.nodes[:0]
	t.free = t.free[:0]
	t.pending = t.pending[:0]
	for i := range t.byDepth {
		t.byDepth[i] = t.byDepth[i][:0]
	}
	t.live, t.leafCount, t.childSeq = 0, 0, 0
	t.err = nil
	if len(t.nodeErrs) > 0 {
		clear(t.nodeErrs)
	}
	if len(t.observedConstraints) > 0 {
		clear(t.observedConstraints)
	}
	if len(t.observedSubtree) > 0 {
		clear(t.observedSubtree)
	}
	if len(t.observedFeedForward) > 0 {
		clear(t.observedFeedForward)
	}
	t.curFeedForward = feedForwardCtx{}
	t.roots = t.roots[:0]
	t.roundAll = false
	t.activeRoundingScale = 0
	t.physGeoms = t.physGeoms[:0]
	t.physBorders = t.physBorders[:0]
	t.physEnds = t.physEnds[:0]
	t.physBorderUndo = t.physBorderUndo[:0]
	t.unroundedUndo = t.unroundedUndo[:0]
	t.finalUndo = t.finalUndo[:0]
	t.unroundedUndoGen = t.unroundedUndoGen[:0]
}

// Len returns the number of live nodes in the tree. IDs need not be dense
// after Remove; removing a node does not change any other live node's ID.
func (t *Tree) Len() int { return t.live }

// NewNode adds a node with the given style and children and returns its ID.
// The children must already exist and must not have a parent yet. To move
// existing children, create an empty node and call SetChildren. Invalid input
// is reported by the next Compute of the affected root and remains an error on
// that node until corrected (by SetStyle, SetToolbarItem, or SetChildren),
// removed by Remove, or cleared by Reset.
func (t *Tree) NewNode(style Style, children ...NodeID) NodeID {
	var id NodeID
	if len(t.free) > 0 {
		id = t.free[len(t.free)-1]
		t.free = t.free[:len(t.free)-1]
	} else {
		id = NodeID(len(t.nodes))
		if len(t.nodes) < cap(t.nodes) {
			t.nodes = t.nodes[:len(t.nodes)+1]
		} else {
			t.nodes = append(t.nodes, node{})
		}
	}
	kids := t.nodes[id].children[:0]
	t.cacheSeq++
	t.nodes[id] = node{
		style:          style,
		children:       kids,
		alive:          true,
		parentSizeDeps: computeParentSizeDeps(&style),
		cacheGen:       t.cacheSeq,
		layoutChanged:  true,
		changed:        t.generation + 1,
	}
	t.live++
	if err := style.validate(); err != nil {
		t.setNodeErrStyle(id, fmt.Errorf("layout: node %d: %w", id, err), false)
	}
	t.setChildren(id, children, false)
	return id
}

// SetStyle replaces a node's style, invalidating it only if the value changed.
// The parent reads its children's styles directly, so it is recomputed too.
func (t *Tree) SetStyle(id NodeID, style Style) {
	t.setStyle(id, style, true)
}

func (t *Tree) setStyle(id NodeID, style Style, clearToolbar bool) {
	n := t.mutableNode(id)
	if n == nil {
		return
	}
	if n.style == style {
		t.clearStyleErrIfValid(id, style, clearToolbar)
		return
	}
	if err := style.validate(); err != nil {
		t.setNodeErrStyle(id, fmt.Errorf("layout: node %d: %w", id, err), true)
		return
	}
	t.clearNodeErr(id, true, clearToolbar, false)
	directionChanged := style.Direction != n.style.Direction
	n.style = style
	n.parentSizeDeps = computeParentSizeDeps(&style)
	t.clearCache(id)
	if directionChanged {
		// Direction mirrors the physical boxes even when the unrounded layout
		// stays bit for bit the same, so the next rounding pass must commit it.
		t.markLayoutChanged(id)
	}
	if n.hasParent {
		t.markPending(n.parent)
	} else {
		t.markPending(id)
	}
}

// SetToolbarItemStyle preserves the overflow policy managed by SetToolbarItem.
func (t *Tree) SetToolbarItemStyle(id NodeID, style Style) {
	if n := t.mutableNode(id); n != nil {
		style.ToolbarItemKind, style.ToolbarPriority = n.style.ToolbarItemKind, n.style.ToolbarPriority
		t.setStyle(id, style, false)
	}
}

// SetToolbarItem updates id's ToolbarItemKind and ToolbarPriority in place,
// invalidating only when either field actually changes.
func (t *Tree) SetToolbarItem(id NodeID, kind ToolbarItemKind, priority int32) {
	n := t.mutableNode(id)
	if n == nil {
		return
	}
	if !kind.valid() {
		t.setNodeErrToolbar(id, fmt.Errorf("layout: node %d: invalid ToolbarItemKind %d", id, kind))
		return
	}
	if n.style.ToolbarItemKind == kind && n.style.ToolbarPriority == priority {
		t.clearNodeErr(id, false, true, false)
		return
	}
	wasInvalidKind := !n.style.ToolbarItemKind.valid()
	n.style.ToolbarItemKind = kind
	n.style.ToolbarPriority = priority
	t.refreshStyleErrAfterToolbarFix(id, n, wasInvalidKind)
	t.clearCache(id)
	if n.hasParent {
		t.markPending(n.parent)
	} else {
		t.markPending(id)
	}
}

// SetChildren replaces the ordered children. A child that belonged to another
// parent is detached from that parent; both ancestor paths are invalidated.
// Removed children remain live and become roots. Duplicate children and cycles
// are rejected before any links change. An unchanged list does not invalidate.
func (t *Tree) SetChildren(id NodeID, children ...NodeID) {
	t.setChildren(id, children, true)
}

func (t *Tree) setChildren(id NodeID, children []NodeID, reparent bool) {
	n := t.mutableNode(id)
	if n == nil {
		return
	}
	if slices.Equal(n.children, children) {
		t.clearNodeErr(id, false, false, true)
		return
	}
	t.childSeq++
	for _, c := range children {
		if !t.valid(c) {
			t.setNodeErrChildren(id, fmt.Errorf("layout: node %d: child %d does not exist", id, c))
			return
		}
		cn := &t.nodes[c]
		if cn.childMark == t.childSeq {
			t.setNodeErrChildren(id, fmt.Errorf("layout: node %d: duplicate child %d", id, c))
			return
		}
		cn.childMark = t.childSeq
		if !reparent && cn.hasParent {
			t.setNodeErrChildren(id, fmt.Errorf("layout: node %d: child %d already has a parent", id, c))
			return
		}
		for p := id; ; p = t.nodes[p].parent {
			if p == c {
				t.setNodeErrChildren(id, fmt.Errorf("layout: node %d: child %d would create a cycle", id, c))
				return
			}
			if !t.nodes[p].hasParent {
				break
			}
		}
	}
	t.clearNodeErr(id, false, false, true)
	t.markPending(id)
	t.markChanged(id)
	// Reparenting across roots may cross RoundingScale boundaries (Q5=A), so
	// drop cached answers computed under the source root before detaching.
	newTop := t.topRoot(id)
	for _, c := range children {
		if t.topRoot(c) != newTop {
			t.clearSubtreeCaches(c)
		}
	}
	for _, c := range n.children {
		t.clearParent(c)
	}
	for _, c := range children {
		t.detach(c)
		t.dropRootState(c)
		t.nodes[c].parent, t.nodes[c].hasParent = id, true
		t.markLayoutChanged(c)
		if len(t.observedConstraints) > 0 {
			if cnt := t.observedSubtree[c]; cnt > 0 {
				t.adjustObservedAncestors(id, cnt)
			}
		}
	}
	n.children = append(n.children[:0], children...)
}

// SetLeaf replaces a leaf's measurement and baseline provider. Swapping one
// non-nil Leaf for another preserves caches so a caller can refresh a leaf
// wrapper without losing its measurements; call MarkDirty when its inputs
// changed. Changing between nil and non-nil always invalidates the node.
func (t *Tree) SetLeaf(id NodeID, leaf Leaf) {
	n := t.mutableNode(id)
	if n == nil {
		return
	}
	leaf = normalizeLeaf(leaf)
	hadLeaf := n.leaf != nil
	hasLeaf := leaf != nil
	n.leaf = leaf
	if hadLeaf != hasLeaf {
		if hasLeaf {
			t.leafCount++
		} else {
			t.leafCount--
		}
		t.markPending(id)
	}
}

// MarkDirty records that a node's content (its measured content or children)
// changed. The next Compute lays the node out again and recomputes each
// ancestor only if the answers it got from its changed child differ.
func (t *Tree) MarkDirty(id NodeID) {
	if t.mutableNode(id) == nil {
		return
	}
	t.markPending(id)
}

func (t *Tree) markPending(id NodeID) {
	if n := &t.nodes[id]; !n.pending {
		n.pending = true
		t.pending = append(t.pending, id)
	}
}

// clearCache empties a node's cache and starts a new cache generation.
func (t *Tree) clearCache(id NodeID) {
	n := &t.nodes[id]
	if t.baselines != nil && len(t.baselines.deps.entries) != 0 {
		t.dropBaselineChildren(id, false)
	}
	n.cache.clear()
	t.cacheSeq++
	n.cacheGen = t.cacheSeq
}

func (t *Tree) clearCachePath(id NodeID) {
	for ; ; id = t.nodes[id].parent {
		t.clearCache(id)
		if !t.nodes[id].hasParent {
			return
		}
	}
}

// InvalidateAll clears every measurement and layout cache without removing
// nodes. It is useful when external measurement inputs such as fonts changed.
func (t *Tree) InvalidateAll() {
	if t.baselines != nil {
		t.baselines.deps.reset()
		t.baselines.memo.reset()
	}
	for i := range t.nodes {
		t.clearCache(NodeID(i))
		t.nodes[i].pending = false
	}
	if len(t.observedFeedForward) > 0 {
		clear(t.observedFeedForward)
	}
	if len(t.observedConstraints) > 0 {
		for id, obs := range t.observedConstraints {
			obs.Active = false
			t.observedConstraints[id] = obs
		}
	}
	t.pending = t.pending[:0]
	t.roots = t.roots[:0]
}

// Remove detaches a node and releases its handle for reuse. Its children remain
// live, without a parent. A removed ID is invalid until a new node reuses it.
func (t *Tree) Remove(id NodeID) {
	n := t.mutableNode(id)
	if n == nil {
		return
	}
	if n.leaf != nil {
		t.leafCount--
	}
	t.detach(id)
	t.dropRootState(id)
	delete(t.nodeErrs, id)
	if t.baselines != nil {
		t.baselines.memo.release(t.baselines.memo.take(id))
	}
	if len(t.observedConstraints) > 0 {
		delete(t.observedConstraints, id)
		delete(t.observedSubtree, id)
		delete(t.observedFeedForward, id)
	}
	for _, c := range n.children {
		t.clearParent(c)
	}
	children := n.children[:0]
	*n = node{children: children}
	if int(id) < len(t.physGeoms) {
		t.physGeoms[id] = physNodeGeom{}
	}
	if int(id) < len(t.physBorders) {
		t.physBorders[id] = Rect[int32]{}
	}
	if int(id) < len(t.physEnds) {
		t.physEnds[id] = Point[float64]{}
	}
	if int(id) < len(t.unroundedUndoGen) {
		t.unroundedUndoGen[id] = 0
	}
	t.free = append(t.free, id)
	t.live--
}

func (t *Tree) detach(id NodeID) {
	n := &t.nodes[id]
	if !n.hasParent {
		return
	}
	parent := n.parent
	t.markPending(parent)
	t.markChanged(parent)
	p := &t.nodes[parent]
	i := slices.Index(p.children, id)
	p.children = slices.Delete(p.children, i, i+1)
	t.clearParent(id)
}

func (t *Tree) clearParent(id NodeID) {
	if len(t.observedConstraints) > 0 && t.nodes[id].hasParent {
		if cnt := t.observedSubtree[id]; cnt > 0 {
			t.adjustObservedAncestors(t.nodes[id].parent, -cnt)
		}
	}
	t.nodes[id].hasParent = false
	if t.baselines != nil {
		t.dropBaselineEdge(id, false)
	}
}

func (t *Tree) valid(id NodeID) bool { return uint64(id) < uint64(len(t.nodes)) && t.nodes[id].alive }

// ObserveConstraints enables or disables feed-forward constraint observation
// for id. It is idempotent and ignores invalid node handles.
func (t *Tree) ObserveConstraints(id NodeID, enable bool) {
	if !t.valid(id) {
		return
	}
	if enable {
		if _, ok := t.observedConstraints[id]; ok {
			return
		}
		if t.observedConstraints == nil {
			t.observedConstraints = make(map[NodeID]ObservedConstraints)
		}
		t.observedConstraints[id] = ObservedConstraints{}
		t.adjustObservedAncestors(id, 1)
		return
	}
	if _, ok := t.observedConstraints[id]; !ok {
		return
	}
	delete(t.observedConstraints, id)
	t.adjustObservedAncestors(id, -1)
}

// ObservedConstraints returns the latest observed constraints for id, or an
// inactive zero value if id is invalid or not observed.
func (t *Tree) ObservedConstraints(id NodeID) ObservedConstraints {
	if !t.valid(id) || len(t.observedConstraints) == 0 {
		return ObservedConstraints{}
	}
	return t.observedConstraints[id]
}

func (t *Tree) hasObservedInSubtree(id NodeID) bool {
	return len(t.observedConstraints) > 0 && t.observedSubtree[id] > 0
}

func (t *Tree) adjustObservedAncestors(id NodeID, delta int) {
	if delta == 0 {
		return
	}
	if delta > 0 && t.observedSubtree == nil {
		t.observedSubtree = make(map[NodeID]int)
	}
	for cur := id; ; cur = t.nodes[cur].parent {
		next := t.observedSubtree[cur] + delta
		if next <= 0 {
			delete(t.observedSubtree, cur)
		} else {
			t.observedSubtree[cur] = next
		}
		delete(t.observedFeedForward, cur)
		if !t.nodes[cur].hasParent {
			break
		}
	}
}

func (t *Tree) mutableNode(id NodeID) *node {
	if !t.valid(id) {
		t.setErr(fmt.Errorf("layout: node %d does not exist", id))
		return nil
	}
	return &t.nodes[id]
}

// NewLeaf adds a childless node whose content size and baselines are provided
// by leaf (which may be nil for an empty leaf) and returns its ID.
func (t *Tree) NewLeaf(style Style, leaf Leaf) NodeID {
	id := t.NewNode(style)
	leaf = normalizeLeaf(leaf)
	t.nodes[id].leaf = leaf
	if leaf != nil {
		t.leafCount++
	}
	return id
}

func (t *Tree) setErr(err error) {
	if t.err == nil {
		t.err = err
	}
}

func (t *Tree) setNodeErrStyle(id NodeID, err error, fromSet bool) {
	if t.nodeErrs == nil {
		t.nodeErrs = make(map[NodeID]nodeErrSet)
	}
	e := t.nodeErrs[id]
	e.style = err
	e.styleFromSet = fromSet
	t.nodeErrs[id] = e
}

func (t *Tree) setNodeErrToolbar(id NodeID, err error) {
	if t.nodeErrs == nil {
		t.nodeErrs = make(map[NodeID]nodeErrSet)
	}
	e := t.nodeErrs[id]
	e.toolbar = err
	t.nodeErrs[id] = e
}

func (t *Tree) setNodeErrChildren(id NodeID, err error) {
	if t.nodeErrs == nil {
		t.nodeErrs = make(map[NodeID]nodeErrSet)
	}
	e := t.nodeErrs[id]
	e.children = err
	t.nodeErrs[id] = e
}

func (t *Tree) clearNodeErr(id NodeID, clearStyle, clearToolbar, clearChildren bool) {
	if len(t.nodeErrs) == 0 {
		return
	}
	e, ok := t.nodeErrs[id]
	if !ok {
		return
	}
	if clearStyle {
		e.style = nil
		e.styleFromSet = false
	}
	if clearToolbar {
		e.toolbar = nil
	}
	if clearChildren {
		e.children = nil
	}
	if e.empty() {
		delete(t.nodeErrs, id)
		return
	}
	t.nodeErrs[id] = e
}

func (t *Tree) clearStyleErrIfValid(id NodeID, style Style, clearToolbar bool) {
	if len(t.nodeErrs) == 0 {
		return
	}
	e, ok := t.nodeErrs[id]
	if !ok || (e.style == nil && (!clearToolbar || e.toolbar == nil)) {
		return
	}
	if err := style.validate(); err != nil {
		t.setNodeErrStyle(id, fmt.Errorf("layout: node %d: %w", id, err), false)
		return
	}
	t.clearNodeErr(id, true, clearToolbar, false)
}

func (t *Tree) refreshStyleErrAfterToolbarFix(id NodeID, n *node, wasInvalidKind bool) {
	if len(t.nodeErrs) == 0 {
		return
	}
	e, ok := t.nodeErrs[id]
	if !ok {
		return
	}
	if wasInvalidKind && e.style != nil && !e.styleFromSet {
		if err := n.style.validate(); err != nil {
			e.style = fmt.Errorf("layout: node %d: %w", id, err)
		} else {
			e.style = nil
			e.styleFromSet = false
		}
	}
	e.toolbar = nil
	if e.empty() {
		delete(t.nodeErrs, id)
		return
	}
	t.nodeErrs[id] = e
}

func (t *Tree) topRoot(id NodeID) NodeID {
	for t.nodes[id].hasParent {
		id = t.nodes[id].parent
	}
	return id
}

func (t *Tree) hasNodeErrUnderRoot(root NodeID) bool {
	if len(t.nodeErrs) == 0 {
		return false
	}
	for id := range t.nodeErrs {
		if !t.valid(id) {
			continue
		}
		for p := id; ; p = t.nodes[p].parent {
			if p == root {
				return true
			}
			if !t.nodes[p].hasParent {
				break
			}
		}
	}
	return false
}

func (t *Tree) subtreeErr(id NodeID) error {
	if e, ok := t.nodeErrs[id]; ok {
		if err := e.first(); err != nil {
			return err
		}
	}
	for _, c := range t.nodes[id].children {
		if err := t.subtreeErr(c); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tree) rootStateIndex(root NodeID) int {
	for i := range t.roots {
		if t.roots[i].root == root {
			return i
		}
	}
	return -1
}

func (t *Tree) dropRootState(root NodeID) {
	i := t.rootStateIndex(root)
	if i < 0 {
		return
	}
	last := len(t.roots) - 1
	t.roots[i] = t.roots[last]
	t.roots = t.roots[:last]
}

func (t *Tree) upsertRootState(root NodeID, available Size[AvailableSpace], scale float32) {
	st := rootCacheState{root: root, available: available, scale: scale}
	if i := t.rootStateIndex(root); i >= 0 {
		t.roots[i] = st
		return
	}
	t.roots = append(t.roots, st)
}

func (t *Tree) canReuse(root NodeID, available Size[AvailableSpace], opts Options) bool {
	if !t.valid(root) || t.nodes[root].hasParent {
		return false
	}
	i := t.rootStateIndex(root)
	if i < 0 {
		return false
	}
	st := t.roots[i]
	return availSizeBitEq(available, st.available) && f32BitEq(opts.RoundingScale, st.scale)
}

func (t *Tree) hasPendingUnderRoot(root NodeID) bool {
	for _, id := range t.pending {
		if t.valid(id) && t.nodes[id].pending && t.topRoot(id) == root {
			return true
		}
	}
	return false
}

func (t *Tree) invalidateSubtree(root NodeID) {
	t.clearSubtreeCaches(root)
	if t.baselines != nil && len(t.baselines.deps.entries) != 0 {
		t.dropBaselineEdge(root, false)
	}
	t.compactPending()
}

func (t *Tree) clearSubtreeCaches(id NodeID) {
	t.clearCache(id)
	t.nodes[id].pending = false
	if len(t.observedConstraints) > 0 {
		delete(t.observedFeedForward, id)
		if obs, ok := t.observedConstraints[id]; ok {
			obs.Active = false
			t.observedConstraints[id] = obs
		}
	}
	for _, c := range t.nodes[id].children {
		t.clearSubtreeCaches(c)
	}
}

func (t *Tree) compactPending() {
	keep := t.pending[:0]
	for _, id := range t.pending {
		if t.valid(id) && t.nodes[id].pending {
			t.nodes[id].pending = false
			keep = append(keep, id)
		}
	}
	for _, id := range keep {
		t.nodes[id].pending = true
	}
	t.pending = keep
}

func (t *Tree) markSubtreeLayoutChanged(id NodeID) {
	n := &t.nodes[id]
	n.layoutChanged = true
	for _, c := range n.children {
		t.markSubtreeLayoutChanged(c)
	}
}

func (t *Tree) markSubtreeUnrounded(id NodeID, all bool) {
	n := &t.nodes[id]
	if !all && n.roundScale == 0 && !n.layoutChanged && !n.subtreeChanged {
		return
	}
	n.roundScale = 0
	n.layoutChanged = false
	n.subtreeChanged = false
	for _, c := range n.children {
		t.markSubtreeUnrounded(c, all)
	}
}

// A parent may still depend on a baseline-only answer or on an answer
// evicted during its current cache generation.
func (t *Tree) hasCachedAnswer(id NodeID) bool {
	n := &t.nodes[id]
	if n.cache.nonEmpty {
		return true
	}
	if t.baselines != nil && t.baselines.deps.has(id) {
		return true
	}
	return n.hasParent && n.evictedGen == t.nodes[n.parent].cacheGen
}

// PrepareLeafReuse reports whether to check a leaf's external inputs before
// Compute. When the leaf may disappear from the toolbar partition, retire
// the path instead: even an intermediate parent's replay could measure it
// before the new partition is known. Sibling caches stay valid. soleInput
// means that no other external input can change the partition.
func (t *Tree) PrepareLeafReuse(id, root NodeID, available Size[AvailableSpace], opts Options, soleInput bool) bool {
	n := t.mutableNode(id)
	if n == nil || t.err != nil || n.style.Display == DisplayNone || !t.canReuse(root, available, opts) || t.hasNodeErrUnderRoot(root) {
		return false
	}
	if t.topRoot(id) != root {
		return false
	}
	cached := t.hasCachedAnswer(id)
	hasPending := t.hasPendingUnderRoot(root)
	if !hasPending && !cached {
		return false
	}
	if soleInput && !hasPending && n.cache.finalLayoutEntry.ok {
		return true
	}
	for p := n; p.hasParent; p = &t.nodes[p.parent] {
		parent := &t.nodes[p.parent]
		if parent.style.Display == DisplayNone {
			return false
		}
		if parent.style.ToolbarOverflow && p.style.ToolbarItemKind != ToolbarItemFixed {
			t.clearCachePath(id)
			return false
		}
	}
	return !n.pending && cached
}

// Compute lays out the subtree rooted at root within the available space.
// It returns an error only for invalid input (invalid style values or tree
// structure); layout itself never fails. Caches survive calls with the same
// root, available space and rounding scale, independently per top-level root.
// Input errors on nodes outside root's subtree do not affect Compute. Call
// MarkDirty when a measurement callback's external inputs change.
func (t *Tree) Compute(root NodeID, available Size[AvailableSpace], opts Options) error {
	if t.err != nil {
		return t.err
	}
	if !t.valid(root) {
		return fmt.Errorf("layout: root %d does not exist", root)
	}
	if err := available.Width.validate(); err != nil {
		return fmt.Errorf("layout: available width: %w", err)
	}
	if err := available.Height.validate(); err != nil {
		return fmt.Errorf("layout: available height: %w", err)
	}
	scale := float64(opts.RoundingScale)
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale < 0 {
		return errors.New("layout: RoundingScale must be finite and non-negative")
	}
	if opts.RoundingScale > 0 && math.IsInf(float64(float32(1.0/scale)), 0) {
		return errors.New("layout: RoundingScale is too small to invert in float32")
	}
	if !isFinite(opts.RoundingOrigin.X) || !isFinite(opts.RoundingOrigin.Y) {
		return errors.New("layout: RoundingOrigin must be finite")
	}
	if t.hasNodeErrUnderRoot(root) {
		return t.subtreeErr(root)
	}
	// Before revalidate: it asks changed nodes their cached questions again,
	// and an answer recalled from the previous Compute would hide the change.
	// The records revalidate makes are then reused by the layout below.
	t.forgetMeasures()
	if t.baselines != nil {
		t.baselines.memo.reset()
	}

	t.activeRoundingScale = opts.RoundingScale
	t.physBorderUndo = t.physBorderUndo[:0]
	t.unroundedUndo = t.unroundedUndo[:0]
	t.finalUndo = t.finalUndo[:0]
	if !t.checkActive() {
		t.undoEpoch++
		if t.undoEpoch == 0 {
			clear(t.unroundedUndoGen)
			t.undoEpoch = 1
		}
		t.unroundedUndoGen = ensureSliceLen(t.unroundedUndoGen, len(t.nodes))
	}
	if opts.RoundingScale > 0 {
		t.physGeoms = ensureSliceLen(t.physGeoms, len(t.nodes))
		t.physBorders = ensureSliceLen(t.physBorders, len(t.nodes))
		t.physEnds = ensureSliceLen(t.physEnds, len(t.nodes))
	}

	completed := false
	defer func() {
		wasRoundAll := t.roundAll
		t.roundAll = false
		t.activeRoundingScale = 0
		t.curFeedForward = feedForwardCtx{}
		if completed {
			t.physBorderUndo = t.physBorderUndo[:0]
			t.unroundedUndo = t.unroundedUndo[:0]
			t.finalUndo = t.finalUndo[:0]
			return
		}
		for _, u := range slices.Backward(t.physBorderUndo) {
			if int(u.id) < len(t.physBorders) {
				t.physBorders[u.id] = u.prev
			}
		}
		t.physBorderUndo = t.physBorderUndo[:0]
		for i := len(t.unroundedUndo) - 1; i >= 0; i-- {
			u := &t.unroundedUndo[i]
			if int(u.id) < len(t.nodes) {
				n := &t.nodes[u.id]
				n.unrounded = u.prev
				n.unroundedCollapsed = u.prevCollapsed
			}
			if int(u.id) < len(t.physEnds) {
				t.physEnds[u.id] = u.prevEnd
			}
		}
		t.unroundedUndo = t.unroundedUndo[:0]
		for i := len(t.finalUndo) - 1; i >= 0; i-- {
			u := &t.finalUndo[i]
			if int(u.id) < len(t.nodes) {
				t.nodes[u.id].final = u.prev
			}
		}
		t.finalUndo = t.finalUndo[:0]
		t.dropRootState(root)
		for d := range t.byDepth {
			for _, id := range t.byDepth[d] {
				if t.valid(id) {
					t.nodes[id].pending = false
				}
			}
			t.byDepth[d] = t.byDepth[d][:0]
		}
		if t.valid(root) {
			t.invalidateSubtree(root)
			if wasRoundAll {
				t.markSubtreeLayoutChanged(root)
			}
		}
	}()

	hasParent := t.nodes[root].hasParent
	var all bool
	if hasParent {
		// Backward-compatible partial subtree Compute (e.g. ErrorBoundary):
		// detach cached state from the enclosing root and run a full pass for root.
		top := t.topRoot(root)
		t.clearCachePath(t.nodes[root].parent)
		t.dropRootState(top)
		t.markLayoutChanged(root)
		t.markChanged(t.nodes[root].parent)
		t.invalidateSubtree(root)
		all = true
		t.roundAll = true
	} else if t.canReuse(root, available, opts) {
		t.revalidate(root)
		all = false
		t.roundAll = false
	} else {
		t.dropRootState(root)
		t.invalidateSubtree(root)
		all = true
		t.roundAll = true
	}

	t.computeRootLayout(root, availSizeFromPublic(available, t.effScale()))
	if opts.RoundingScale > 0 {
		t.roundLayout(root, opts.RoundingScale, opts.RoundingOrigin)
		for _, u := range t.physBorderUndo {
			if t.valid(u.id) && int(u.id) < len(t.physBorders) && t.physBorders[u.id] != u.prev {
				t.markChanged(u.id)
			}
		}
	} else {
		t.markSubtreeUnrounded(root, all)
	}
	if !hasParent {
		t.upsertRootState(root, available, opts.RoundingScale)
	}
	t.generation++
	completed = true
	return nil
}

// Generation reports how many Computes have completed.
func (t *Tree) Generation() uint64 { return t.generation }

// ChangedSince reports whether the Layout or physical geometry of id or of a
// node in its subtree, or the subtree's structure, may differ from right
// after the Compute that completed generation gen. It may report a change
// that did not happen, never the reverse. Unknown nodes report true.
//
// Rounding compares each layout and physical geometry it recomputes with the
// previous one, so the report is exact for rounded Computes. Unrounded layouts
// are not tracked: any node whose latest layout is unrounded reports true
// until a rounded Compute completes for it.
func (t *Tree) ChangedSince(id NodeID, gen uint64) bool {
	if !t.valid(id) || gen > t.generation {
		return true
	}
	n := &t.nodes[id]
	return n.roundScale <= 0 || n.changed > gen
}

// markChanged records that id's Layout or children changed in the Compute in
// progress (or the next one), and so did its ancestors' subtrees. A marked
// node's ancestors are always marked, so the walk stops at the first marked
// one. (Rounding marks parents after their children, when it returns.)
func (t *Tree) markChanged(id NodeID) {
	g := t.generation + 1
	for {
		n := &t.nodes[id]
		if n.changed == g {
			return
		}
		n.changed = g
		if !n.hasParent {
			return
		}
		id = n.parent
	}
}

func (t *Tree) effScale() float64 {
	if t.activeRoundingScale > 0 {
		return float64(t.activeRoundingScale)
	}
	return 1
}

// UnroundedSize returns the border-box size before device-pixel rounding,
// or the zero size for an unknown ID.
func (t *Tree) UnroundedSize(id NodeID) Size[float32] {
	if !t.valid(id) {
		return Size[float32]{}
	}
	n := &t.nodes[id]
	if n.roundScale > 0 {
		s := float64(n.roundScale)
		return Size[float32]{
			Width:  float32(n.unrounded.size.Width / s),
			Height: float32(n.unrounded.size.Height / s),
		}
	}
	return Size[float32]{
		Width:  float32(n.unrounded.size.Width),
		Height: float32(n.unrounded.size.Height),
	}
}

// UnroundedOrigin returns the viewport-relative origin used to round id's
// edges. It is available only when id's latest layout was rounded.
func (t *Tree) UnroundedOrigin(id NodeID) (Point[float32], bool) {
	if !t.valid(id) {
		return Point[float32]{}, false
	}
	n := &t.nodes[id]
	if n.roundScale <= 0 {
		return Point[float32]{}, false
	}
	s := float64(n.roundScale)
	return Point[float32]{
		X: float32((n.roundOrigin.X + n.unrounded.location.X) / s),
		Y: float32((n.roundOrigin.Y + n.unrounded.location.Y) / s),
	}, true
}

// UnroundedPhysicalBox returns id's cumulative viewport-relative origin and
// unrounded border-box size in continuous physical float64 pixels. It returns
// (zero, zero, false) when id is invalid or was not rounded.
func (t *Tree) UnroundedPhysicalBox(id NodeID) (origin Point[float64], size Size[float64], ok bool) {
	if !t.valid(id) {
		return Point[float64]{}, Size[float64]{}, false
	}
	n := &t.nodes[id]
	if n.roundScale <= 0 {
		return Point[float64]{}, Size[float64]{}, false
	}
	return Point[float64]{
		X: n.roundOrigin.X + n.unrounded.location.X,
		Y: n.roundOrigin.Y + n.unrounded.location.Y,
	}, n.unrounded.size, true
}

// PhysicalRect returns id's snapped viewport-relative border-box edges in
// integer physical pixels. It is available only when id's latest layout was
// rounded.
func (t *Tree) PhysicalRect(id NodeID) (PhysRect, bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 || int(id) >= len(t.physGeoms) {
		return PhysRect{}, false
	}
	return t.physGeoms[id].borderBox, true
}

// PhysicalGeometry returns id's committed integer physical geometry. It is
// available only when id's latest layout was rounded.
func (t *Tree) PhysicalGeometry(id NodeID) (PhysicalGeometry, bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 || int(id) >= len(t.physGeoms) || int(id) >= len(t.physBorders) {
		return PhysicalGeometry{}, false
	}
	n := &t.nodes[id]
	geom := &t.physGeoms[id]
	border := t.physBorders[id]
	// The committed direction, not the live style: a SetStyle before the next
	// Compute must not change what was committed.
	rtl := n.roundRTL
	padding, scrollport := physicalInnerBoxes(geom.borderBox, border, geom.scrollbar, rtl)
	scrollportSpan := Size[int64]{
		Width:  int64(physicalAxisSpan(scrollport.X0, scrollport.X1)),
		Height: int64(physicalAxisSpan(scrollport.Y0, scrollport.Y1)),
	}
	return PhysicalGeometry{
		Scale:         n.roundScale,
		BorderBox:     geom.borderBox,
		PaddingBox:    padding,
		ScrollportBox: scrollport,
		ContentBox:    geom.content,
		Border:        border,
		Scrollbar:     geom.scrollbar,
		ContentSize:   Size[int32]{Width: geom.overflow.Right, Height: geom.overflow.Bottom},
		OverflowStart: Point[int32]{X: geom.overflow.Left, Y: geom.overflow.Top},
		ScrollMin:     Point[int32]{X: min(geom.overflow.Left, 0), Y: min(geom.overflow.Top, 0)},
		ScrollMax: Point[int32]{
			X: physicalScrollMax(geom.overflow.Right, scrollportSpan.Width),
			Y: physicalScrollMax(geom.overflow.Bottom, scrollportSpan.Height),
		},
	}, true
}

// physicalInnerBoxes derives a node's quantized padding and scrollport boxes
// from its committed border box, border widths, and scrollbar gutters.
func physicalInnerBoxes(borderBox PhysRect, border Rect[int32], scrollbar Size[int32], rtl bool) (padding, scrollport PhysRect) {
	padding = clampPhysicalBox(insetPhysicalBox(borderBox, border), rtl)
	scrollport = insetPhysicalScrollport(padding, scrollbar, rtl)
	return padding, scrollport
}

func insetPhysicalBox(box PhysRect, inset Rect[int32]) PhysRect {
	return PhysRect{
		X0: min(max(addPhysicalCoord(box.X0, inset.Left), box.X0), box.X1),
		Y0: min(max(addPhysicalCoord(box.Y0, inset.Top), box.Y0), box.Y1),
		X1: min(max(subPhysicalCoord(box.X1, inset.Right), box.X0), box.X1),
		Y1: min(max(subPhysicalCoord(box.Y1, inset.Bottom), box.Y0), box.Y1),
	}
}

func insetPhysicalScrollport(box PhysRect, scrollbar Size[int32], rtl bool) PhysRect {
	box.Y1 = min(max(subPhysicalCoord(box.Y1, scrollbar.Height), box.Y0), box.Y1)
	if rtl {
		box.X0 = min(max(addPhysicalCoord(box.X0, scrollbar.Width), box.X0), box.X1)
	} else {
		box.X1 = min(max(subPhysicalCoord(box.X1, scrollbar.Width), box.X0), box.X1)
	}
	return box
}

func clampPhysicalBox(box PhysRect, rtl bool) PhysRect {
	if box.Y1 < box.Y0 {
		box.Y1 = box.Y0
	}
	if rtl && box.X0 > box.X1 {
		box.X0 = box.X1
	} else if !rtl && box.X1 < box.X0 {
		box.X1 = box.X0
	}
	return box
}

func addPhysicalCoord(a, b int32) int32 { return clampPhysicalInt64(int64(a) + int64(b)) }
func subPhysicalCoord(a, b int32) int32 { return clampPhysicalInt64(int64(a) - int64(b)) }

func clampPhysicalInt64(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

func physicalScrollMax(contentEnd int32, scrollportSpan int64) int32 {
	distance := int64(contentEnd) - scrollportSpan
	if distance <= 0 {
		return 0
	}
	return clampPhysicalInt64(distance)
}

// PhysicalBorder returns id's quantized border widths in integer physical
// pixels. It is available only when id's latest layout was rounded.
func (t *Tree) PhysicalBorder(id NodeID) (Rect[int32], bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 || int(id) >= len(t.physBorders) {
		return Rect[int32]{}, false
	}
	return t.physBorders[id], true
}

// RoundingScale returns the rounding scale recorded by id's latest rounded
// Compute. It returns (0, false) when id is invalid or was not rounded.
func (t *Tree) RoundingScale(id NodeID) (float32, bool) {
	if !t.valid(id) || t.nodes[id].roundScale <= 0 {
		return 0, false
	}
	return t.nodes[id].roundScale, true
}

func (t *Tree) setPhysBorder(id NodeID, border Rect[int32]) {
	t.checkGeometryWrite()
	if t.activeRoundingScale <= 0 {
		return
	}
	if int(id) >= len(t.physBorders) {
		t.physBorders = ensureSliceLen(t.physBorders, len(t.nodes))
	}
	prev := t.physBorders[id]
	if prev == border {
		return
	}
	if !t.checkActive() {
		t.physBorderUndo = append(t.physBorderUndo, physBorderUndoEntry{id: id, prev: prev})
	}
	t.physBorders[id] = border
}

// Layout returns the computed layout of a node (the zero Layout for an
// unknown ID).
func (t *Tree) Layout(id NodeID) Layout {
	if !t.valid(id) {
		return Layout{}
	}
	n := &t.nodes[id]
	if n.roundScale > 0 {
		l := &n.final
		result := Layout{
			Order:               l.order,
			Location:            l.location,
			Size:                l.size,
			ContentSize:         Size[float32]{Width: l.scrollableOverflowRect.Right, Height: l.scrollableOverflowRect.Bottom},
			OverflowInlineStart: l.scrollableOverflowRect.Left,
			OverflowBlockStart:  l.scrollableOverflowRect.Top,
			Border:              l.border,
			Padding:             l.padding,
			Margin:              l.margin,
			Scrollbar:           l.scrollbarSize,
		}
		if *l != (nodeLayout{}) && int(id) < len(t.physGeoms) {
			result.hasPhysScroll = true
			result.physScrollMax = t.physGeoms[id].scrollMax
		}
		return result
	}
	u := &n.unrounded
	return Layout{
		Order:               u.order,
		Location:            Point[float32]{X: float32(u.location.X), Y: float32(u.location.Y)},
		Size:                Size[float32]{Width: float32(u.size.Width), Height: float32(u.size.Height)},
		ContentSize:         Size[float32]{Width: float32(u.scrollableOverflowRect.Right), Height: float32(u.scrollableOverflowRect.Bottom)},
		OverflowInlineStart: float32(u.scrollableOverflowRect.Left),
		OverflowBlockStart:  float32(u.scrollableOverflowRect.Top),
		Border: Rect[float32]{
			Left:   float32(u.border.Left),
			Right:  float32(u.border.Right),
			Top:    float32(u.border.Top),
			Bottom: float32(u.border.Bottom),
		},
		Padding: Rect[float32]{
			Left:   float32(u.padding.Left),
			Right:  float32(u.padding.Right),
			Top:    float32(u.padding.Top),
			Bottom: float32(u.padding.Bottom),
		},
		Margin: Rect[float32]{
			Left:   float32(u.margin.Left),
			Right:  float32(u.margin.Right),
			Top:    float32(u.margin.Top),
			Bottom: float32(u.margin.Bottom),
		},
		Scrollbar: Size[float32]{Width: float32(u.scrollbarSize.Width), Height: float32(u.scrollbarSize.Height)},
	}
}

// HasPendingInSubtree reports whether any node whose top-level root is root
// currently has a pending dirty mark in this layout tree.
func (t *Tree) HasPendingInSubtree(root NodeID) bool {
	if !t.valid(root) || len(t.pending) == 0 {
		return false
	}
	for _, id := range t.pending {
		if t.valid(id) && t.nodes[id].pending && t.topRoot(id) == root {
			return true
		}
	}
	return false
}

// Collapsed reports whether id was collapsed by an enclosing ToolbarOverflow
// flex container in its most recent Compute. Unknown nodes report false.
func (t *Tree) Collapsed(id NodeID) bool {
	if !t.valid(id) {
		return false
	}
	if t.nodes[id].roundScale > 0 {
		return t.nodes[id].collapsed
	}
	return t.nodes[id].unroundedCollapsed
}

func (t *Tree) childIDs(id NodeID) []NodeID {
	return t.nodes[id].children
}

func (t *Tree) recordUnroundedUndo(id NodeID, n *node) {
	if t.checkActive() {
		return
	}
	if int(id) >= len(t.unroundedUndoGen) {
		t.unroundedUndoGen = ensureSliceLen(t.unroundedUndoGen, len(t.nodes))
	}
	if t.unroundedUndoGen[id] == t.undoEpoch {
		return
	}
	t.unroundedUndoGen[id] = t.undoEpoch
	t.unroundedUndo = append(t.unroundedUndo, unroundedUndoEntry{
		id:            id,
		prev:          n.unrounded,
		prevEnd:       t.physEnd(id),
		prevCollapsed: n.unroundedCollapsed,
	})
}

func (t *Tree) resetFinalToHidden(id NodeID, n *node) {
	if hidden := layoutWithOrder(0); !nodeLayoutBitEq(&n.final, &hidden) {
		if !t.checkActive() {
			t.finalUndo = append(t.finalUndo, finalUndoEntry{id: id, prev: n.final})
		}
		n.final = hidden
		t.markChanged(id)
	}
}

// physEnd returns id's stored end edges, or zero if it has none.
func (t *Tree) physEnd(id NodeID) Point[float64] {
	if int(id) >= len(t.physEnds) {
		return Point[float64]{}
	}
	return t.physEnds[id]
}

// setUnroundedLayout is the only writer of a node's unrounded layout and end
// edges, so a commit or rollback never sees one without the other.
func (t *Tree) setUnroundedLayout(id NodeID, l *nodeLayout64, end Point[float64]) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	rounded := t.activeRoundingScale > 0
	if rounded && int(id) >= len(t.physEnds) {
		t.physEnds = ensureSliceLen(t.physEnds, len(t.nodes))
	}
	if nodeLayout64BitEq(&n.unrounded, l) && (!rounded || point64BitEq(t.physEnds[id], end)) {
		return
	}
	t.recordUnroundedUndo(id, n)
	n.unrounded = *l
	if rounded {
		t.physEnds[id] = end
	}
	if !t.roundAll {
		t.markLayoutChanged(id)
	}
}

func (t *Tree) setUnroundedCollapsed(id NodeID, collapsed bool) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	if n.unroundedCollapsed == collapsed {
		return
	}
	t.recordUnroundedUndo(id, n)
	n.unroundedCollapsed = collapsed
	if !t.roundAll {
		t.markLayoutChanged(id)
	}
}

// computeCollapsedChildLayout hides a child collapsed by a flex toolbar.
// Unlike hiddenLayoutInput via computeChildLayout, it keeps id itself marked
// collapsed while dropping final layouts and keeping valid size caches.
func (t *Tree) computeCollapsedChildLayout(id NodeID) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	t.layoutWrites++
	t.resetFinalToHidden(id, n)
	t.setUnroundedCollapsed(id, true)
	t.computeHiddenLayout(id)
}

// markLayoutChanged makes the next rounding pass visit id and its ancestors.
// A marked node's ancestors are always marked, so the walk stops at the
// first marked one.
func (t *Tree) markLayoutChanged(id NodeID) {
	n := &t.nodes[id]
	n.layoutChanged = true
	for n.hasParent {
		n = &t.nodes[n.parent]
		if n.subtreeChanged {
			return
		}
		n.subtreeChanged = true
	}
}

// computeChildLayout lays out a node, dispatching on its display mode and
// whether it has children, and caches the result.
func (t *Tree) computeChildLayout(id NodeID, inputs layoutInput) layoutOutput {
	n := &t.nodes[id]
	if layoutCheckEnabled && inputs.runMode.query() {
		t.beginQuery()
		defer t.endQuery()
	}
	// Hidden layout must reset stored geometry even when its constraints did
	// not change: the parent may have assigned an order before this call.
	// A cached zero-size result would leave that assignment in place.
	if inputs.runMode == runModePerformHiddenLayout || n.style.Display == DisplayNone {
		if inputs.runMode.query() {
			return hiddenLayoutOutput
		}
		t.checkGeometryWrite()
		t.layoutWrites++
		t.resetFinalToHidden(id, n)
		t.setUnroundedCollapsed(id, false)
		return t.computeHiddenLayout(id)
	}
	if inputs.runMode == runModePerformLayout {
		t.setUnroundedCollapsed(id, false)
	}

	rawParentSize := inputs.parentSize
	if !t.forceRawParentSize() {
		if n.parentSizeDeps&parentSizeDepWidth == 0 {
			inputs.parentSize.Width = none
		}
		if n.parentSizeDeps&parentSizeDepHeight == 0 {
			inputs.parentSize.Height = none
		}
	}

	ffChanged := false
	if inputs.runMode == runModePerformLayout && t.hasObservedInSubtree(id) && !t.checkActive() {
		prev, hasPrev := t.observedFeedForward[id]
		if !hasPrev || prev != t.curFeedForward {
			ffChanged = true
			if n.cache.validEntries != 0 && n.hasParent {
				n.evictedGen = t.nodes[n.parent].cacheGen
			}
			t.clearCache(id)
			if t.observedFeedForward == nil {
				t.observedFeedForward = make(map[NodeID]feedForwardCtx)
			}
			t.observedFeedForward[id] = t.curFeedForward
		}
	}

	var cached layoutOutput
	var hit bool
	if inputs.runMode == runModeBaseline {
		if t.baselines == nil {
			t.baselines = new(baselineQueries)
		}
		if e := t.baselines.memo.find(id, &inputs); e != nil {
			t.recordBaselineDependency(id, &inputs, e)
			cached, hit = outputFromSizes(e.size, Rect[float64]{}, e.first), true
		}
	} else if !ffChanged {
		cached, hit = n.cache.get(&inputs)
		if hit {
			t.verifyCacheHit(id, &inputs, cached)
		}
	}
	if hit {
		t.verifyParentSizeNorm(id, &inputs, rawParentSize, cached)
		t.noteLayout(id, inputs.runMode, true)
		return cached
	}
	t.noteLayout(id, inputs.runMode, false)

	writes := t.layoutWrites
	var out layoutOutput
	switch {
	case len(n.children) == 0:
		out = t.computeLeafLayout(id, n, inputs)
	case n.style.Display == DisplayGrid:
		out = t.computeGridLayout(id, inputs)
	default:
		out = t.computeFlexboxLayout(id, inputs)
	}

	var evicted bool
	if inputs.runMode == runModeBaseline {
		e := baselineEntry{input: packInput(&inputs), size: out.size, first: out.firstBaseline}
		if !t.disableBaselineMemo() {
			t.baselines.memo.add(id, len(t.nodes), e)
		}
		t.recordBaselineDependency(id, &inputs, &e)
		out = outputFromSizes(e.size, Rect[float64]{}, e.first)
	} else {
		if inputs.runMode == runModePerformLayout {
			t.computeOOFLayout(id, &out)
			t.layoutWrites++
		}
		evicted = n.cache.store(&inputs, out)
	}
	// D114: keep the final-entry guard for both kinds of query even
	// though layoutcheck rejects a stray write at its source.
	if inputs.runMode.query() && t.layoutWrites != writes && n.cache.dropFinalLayout() {
		evicted = true
	}
	if evicted {
		if n.hasParent {
			n.evictedGen = t.nodes[n.parent].cacheGen
		}
		if t.baselines != nil {
			t.dropBaselineChildren(id, true)
		}
	}
	t.verifyParentSizeNorm(id, &inputs, rawParentSize, out)
	if inputs.runMode == runModePerformLayout && len(t.observedConstraints) > 0 && !t.checkActive() {
		if _, ok := t.observedConstraints[id]; ok {
			t.recordObservedConstraints(id, n, inputs)
		}
	}
	return out
}

const (
	parentSizeDepWidth uint8 = 1 << iota
	parentSizeDepHeight
)

// computeParentSizeDeps reports which parentSize axes a node's own style can
// resolve percentages against (ADR-097 L3a). Padding and border resolve
// against parentSize.Width on all four edges; size/min/max resolve per axis.
func computeParentSizeDeps(style *Style) uint8 {
	var deps uint8
	if style.Size.Width.Kind == DimPercent ||
		style.MinSize.Width.Kind == DimPercent ||
		style.MaxSize.Width.Kind == DimPercent ||
		style.Padding.Left.Kind == DimPercent ||
		style.Padding.Right.Kind == DimPercent ||
		style.Padding.Top.Kind == DimPercent ||
		style.Padding.Bottom.Kind == DimPercent ||
		style.Border.Left.Kind == DimPercent ||
		style.Border.Right.Kind == DimPercent ||
		style.Border.Top.Kind == DimPercent ||
		style.Border.Bottom.Kind == DimPercent {
		deps |= parentSizeDepWidth
	}
	if style.Size.Height.Kind == DimPercent ||
		style.MinSize.Height.Kind == DimPercent ||
		style.MaxSize.Height.Kind == DimPercent {
		deps |= parentSizeDepHeight
	}
	return deps
}

// measureLeaf calls the node's leaf Measure method, or returns the result of
// an earlier call in this Compute matching either the canonical sizing query
// (for SizingLeaf implementations) or exact logical float32 arguments (see
// recallMeasure). High-precision float64 known overrides are re-applied after
// cache lookup so two float64 values that project to the same float32 never
// pollute each other.
func (t *Tree) measureLeaf(id NodeID, n *node, known Size[optF64], available Size[availableSpace64]) Size[float64] {
	if n.leaf == nil {
		return Size[float64]{}
	}
	if known.Width.isSome() && known.Height.isSome() {
		return Size[float64]{Width: float64(known.Width), Height: float64(known.Height)}
	}
	effScale := t.effScale()
	knownF := Size[float32]{
		Width:  float32(float64(known.Width) / effScale),
		Height: float32(float64(known.Height) / effScale),
	}
	availF := Size[AvailableSpace]{
		Width:  availSpaceToPublic(available.Width, effScale),
		Height: availSpaceToPublic(available.Height, effScale),
	}
	if t.checkActive() {
		r := n.leaf.Measure(knownF, availF)
		t.verifyLeafMeasurePurity(n, knownF, availF, r)
		return applyLeafKnownAndSanitize64(r, known, effScale)
	}
	sizing := leafSizingOf(n.leaf)
	if sizing == LeafSizingGeneral {
		key := newMeasureKey(knownF, availF)
		if raw, ok := t.recallMeasure(id, key); ok {
			out := applyLeafKnownAndSanitize64(raw, known, effScale)
			t.verifyLeafMeasureHit(n, knownF, availF, out, known, effScale, false)
			return out
		}
		raw := n.leaf.Measure(knownF, availF)
		t.verifyLeafMeasurePurity(n, knownF, availF, raw)
		t.recordMeasure(id, key, raw)
		return applyLeafKnownAndSanitize64(raw, known, effScale)
	}
	key, normAvail := canonicalLeafQuery(sizing, known, available, effScale)
	if raw, ok := t.recallMeasure(id, key); ok {
		out := applyLeafKnownAndSanitize64(raw, known, effScale)
		t.verifyLeafMeasureHit(n, knownF, availF, out, known, effScale, true)
		return out
	}
	normKnown := Size[float32]{Width: nan32, Height: nan32}
	raw := n.leaf.Measure(normKnown, normAvail)
	t.verifyLeafMeasurePurity(n, normKnown, normAvail, raw)
	out := applyLeafKnownAndSanitize64(raw, known, effScale)
	t.verifyCanonicalLeafMiss(n, knownF, availF, normKnown, normAvail, out, known, effScale)
	t.recordMeasure(id, key, raw)
	return out
}

// measureChildSize computes the size of a node in one axis.
func (t *Tree) measureChildSize(id NodeID, known Size[optF64], parentSize Size[optF64], available Size[availableSpace64], sizing sizingMode, axis absoluteAxis) float64 {
	return t.computeChildLayout(id, layoutInput{
		knownDimensions:            known,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 parentSize,
		availableSpace:             available,
		sizingMode:                 sizing,
		axis:                       axis.requested(),
		runMode:                    runModeComputeSize,
	}).size.getAbs(axis)
}

// measureChildSizeBoth computes the size of a node in both axes.
func (t *Tree) measureChildSizeBoth(id NodeID, known Size[optF64], parentSize Size[optF64], available Size[availableSpace64], sizing sizingMode) Size[float64] {
	return t.computeChildLayout(id, layoutInput{
		knownDimensions:            known,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 parentSize,
		availableSpace:             available,
		sizingMode:                 sizing,
		axis:                       requestedAxisBoth,
		runMode:                    runModeComputeSize,
	}).size
}

// layoutChild requests both axes with definite known dimensions.
func (t *Tree) layoutChild(mode runMode, id NodeID, known Size[optF64], parentSize Size[optF64], available Size[availableSpace64], sizing sizingMode) layoutOutput {
	return t.computeChildLayout(id, layoutInput{
		knownDimensions:            known,
		knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
		parentSize:                 parentSize,
		availableSpace:             available,
		sizingMode:                 sizing,
		axis:                       requestedAxisBoth,
		runMode:                    mode,
	})
}

// Scratch buffer pools. Containers nest, so each invocation takes its own
// buffer and returns it when done.

func (t *Tree) getToolbarOrder(n int) []int {
	p := t.tbOrderPool
	if len(p) > 0 {
		s := p[len(p)-1]
		t.tbOrderPool = p[:len(p)-1]
		if cap(s) >= n {
			return s[:n]
		}
	}
	return make([]int, n)
}

func (t *Tree) putToolbarOrder(s []int) {
	if s != nil {
		t.tbOrderPool = append(t.tbOrderPool, s[:0])
	}
}

func (t *Tree) getToolbarKeep(n int) []bool {
	p := t.tbKeepPool
	if len(p) > 0 {
		s := p[len(p)-1]
		t.tbKeepPool = p[:len(p)-1]
		if cap(s) >= n {
			s = s[:n]
			clear(s)
			return s
		}
	}
	return make([]bool, n)
}

func (t *Tree) putToolbarKeep(s []bool) {
	if s != nil {
		t.tbKeepPool = append(t.tbKeepPool, s[:0])
	}
}

func (t *Tree) getToolbarNodes() []NodeID {
	p := t.tbNodePool
	if len(p) > 0 {
		s := p[len(p)-1]
		t.tbNodePool = p[:len(p)-1]
		return s[:0]
	}
	return make([]NodeID, 0, 8)
}

func (t *Tree) putToolbarNodes(s []NodeID) {
	t.tbNodePool = append(t.tbNodePool, s[:0])
}

func (t *Tree) getItems() []flexItem {
	if n := len(t.itemPool); n > 0 {
		s := t.itemPool[n-1]
		t.itemPool = t.itemPool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putItems(s []flexItem) {
	if cap(s) > 0 {
		t.itemPool = append(t.itemPool, s[:0])
	}
}

func (t *Tree) getLines() []flexLine {
	if n := len(t.linePool); n > 0 {
		s := t.linePool[n-1]
		t.linePool = t.linePool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putLines(s []flexLine) {
	if cap(s) > 0 {
		clear(s[:cap(s)]) // drop references to item buffers
		t.linePool = append(t.linePool, s[:0])
	}
}

func (t *Tree) getCandidates() []oofCandidate {
	if n := len(t.oofPool); n > 0 {
		s := t.oofPool[n-1]
		t.oofPool = t.oofPool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putCandidates(s []oofCandidate) {
	if cap(s) > 0 {
		t.oofPool = append(t.oofPool, s[:0])
	}
}

func (t *Tree) getGridItems() []gridItem {
	if n := len(t.gridItemPool); n > 0 {
		s := t.gridItemPool[n-1]
		t.gridItemPool = t.gridItemPool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putGridItems(s []gridItem) {
	if cap(s) > 0 {
		t.gridItemPool = append(t.gridItemPool, s[:0])
	}
}

func (t *Tree) getGridPlacements() []itemPlacement {
	if n := len(t.gridPlacementPool); n > 0 {
		s := t.gridPlacementPool[n-1]
		t.gridPlacementPool = t.gridPlacementPool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putGridPlacements(s []itemPlacement) {
	if cap(s) > 0 {
		t.gridPlacementPool = append(t.gridPlacementPool, s[:0])
	}
}

func (t *Tree) getGridTracks() []gridTrack {
	if n := len(t.gridTrackPool); n > 0 {
		s := t.gridTrackPool[n-1]
		t.gridTrackPool = t.gridTrackPool[:n-1]
		return s[:0]
	}
	return nil
}

func (t *Tree) putGridTracks(s []gridTrack) {
	if cap(s) > 0 {
		t.gridTrackPool = append(t.gridTrackPool, s[:0])
	}
}

func (t *Tree) getGridOccupancy() *cellOccupancyMatrix {
	if n := len(t.gridOccupancyPool); n > 0 {
		m := t.gridOccupancyPool[n-1]
		t.gridOccupancyPool = t.gridOccupancyPool[:n-1]
		return m
	}
	return &cellOccupancyMatrix{}
}

func (t *Tree) putGridOccupancy(m *cellOccupancyMatrix) {
	if m != nil {
		t.gridOccupancyPool = append(t.gridOccupancyPool, m)
	}
}

func (t *Tree) getGridItemIdxs(n int) []int {
	if m := len(t.gridItemIdxPool); m > 0 {
		s := t.gridItemIdxPool[m-1]
		t.gridItemIdxPool = t.gridItemIdxPool[:m-1]
		if cap(s) >= n {
			return s[:n]
		}
	}
	return make([]int, n)
}

func (t *Tree) putGridItemIdxs(s []int) {
	if cap(s) > 0 {
		t.gridItemIdxPool = append(t.gridItemIdxPool, s[:0])
	}
}

func (t *Tree) getGridOOFInfo() *gridOOFInfo {
	if n := len(t.gridOOFInfoPool); n > 0 {
		info := t.gridOOFInfoPool[n-1]
		t.gridOOFInfoPool = t.gridOOFInfoPool[:n-1]
		return info
	}
	return &gridOOFInfo{}
}

func (t *Tree) putGridOOFInfo(info *gridOOFInfo) {
	if info != nil {
		t.gridOOFInfoPool = append(t.gridOOFInfoPool, info)
	}
}
