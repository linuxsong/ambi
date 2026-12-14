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
	// Border, Padding and Margin are the resolved edges (auto margins are
	// resolved; margins are never rounded).
	Border, Padding, Margin Rect[float32]
	// Scrollbar is the space reserved for scrollbars in each dimension.
	Scrollbar Size[float32]
}

// ScrollWidth returns the maximum horizontal scroll offset of the node.
func (l Layout) ScrollWidth() float32 {
	return f32Max(0, l.ContentSize.Width+f32Min(l.Scrollbar.Width, l.Size.Width)-l.Size.Width+l.Border.Left+l.Border.Right)
}

// ScrollHeight returns the maximum vertical scroll offset of the node.
func (l Layout) ScrollHeight() float32 {
	return f32Max(0, l.ContentSize.Height+f32Min(l.Scrollbar.Height, l.Size.Height)-l.Size.Height+l.Border.Top+l.Border.Bottom)
}

// nodeLayout is Taffy's Layout: the unrounded or rounded layout of a node.
type nodeLayout struct {
	order                  uint32
	location               Point[float32]
	size                   Size[float32]
	scrollableOverflowRect Rect[float32]
	scrollbarSize          Size[float32]
	border, padding        Rect[float32]
	margin                 Rect[float32]
}

func layoutWithOrder(order uint32) nodeLayout { return nodeLayout{order: order} }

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
// node. (Taffy's vertical_margins_are_collapsible is block-only and always
// false here, so it is omitted.)
type layoutInput struct {
	runMode    runMode
	sizingMode sizingMode
	axis       requestedAxis
	// knownDimensions are dimensions that must be taken as fixed.
	knownDimensions Size[optF32]
	// knownDimensionsAreDefinite says whether each known dimension is
	// definite for percentage resolution and line breaking. Ignored for
	// unknown dimensions.
	knownDimensionsAreDefinite Size[bool]
	// parentSize is used for percentage resolution.
	parentSize Size[optF32]
	// availableSpace is the space available to the node's border box (the
	// parent has already subtracted the node's margins).
	availableSpace Size[AvailableSpace]
}

var hiddenLayoutInput = layoutInput{
	runMode:                    runModePerformHiddenLayout,
	knownDimensions:            sizeNone,
	knownDimensionsAreDefinite: Size[bool]{Width: true, Height: true},
	parentSize:                 sizeNone,
	availableSpace:             maxContentSize,
	sizingMode:                 sizingModeInherentSize,
	axis:                       requestedAxisBoth,
}

// layoutOutput is the result of laying out a node, returned to its parent.
// Always construct it with outputFromSizes or outputFromOuterSize, since a
// zero firstBaseline would mean Some(0).
type layoutOutput struct {
	size                   Size[float32]
	scrollableOverflowRect Rect[float32]
	firstBaseline          optF32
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

func outputFromSizes(size Size[float32], overflow Rect[float32], firstBaseline optF32) layoutOutput {
	return layoutOutput{size: size, scrollableOverflowRect: overflow, firstBaseline: firstBaseline}
}

func outputFromOuterSize(size Size[float32]) layoutOutput {
	return outputFromSizes(size, Rect[float32]{}, none)
}

var hiddenLayoutOutput = outputFromOuterSize(Size[float32]{})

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
	unrounded            nodeLayout
	final                nodeLayout
	// changed is the generation of the Compute in which the node's Layout or
	// children, or a descendant's, last changed (see ChangedSince). A
	// change between Computes counts toward the next one.
	changed uint64
	// Incremental rounding: layoutChanged marks a changed unrounded layout,
	// subtreeChanged a changed descendant, unroundedCollapsed / collapsed hold
	// toolbar overflow hiding before and after rounding, and roundOrigin is
	// the parent's cumulative position used when final was last computed.
	layoutChanged, subtreeChanged bool
	unroundedCollapsed, collapsed bool
	roundOrigin                   Point[float32]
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
	rounded   bool
	// roundAll makes the next rounding pass visit every node.
	roundAll bool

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

	computed      bool
	lastRoot      NodeID
	lastAvailable Size[AvailableSpace]
	lastScale     float32

	// generation counts completed Computes; it survives Reset, so reused
	// handles are always newer than the layouts they replace. lastUnrounded
	// is the generation of the last Compute without rounding (0 if none).
	generation, lastUnrounded uint64

	// Scratch buffers reused across containers and frames.
	tbOrderPool       [][]int
	tbKeepPool        [][]bool
	tbNodePool        [][]NodeID
	itemPool          [][]flexItem
	linePool          [][]flexLine
	oofPool           [][]oofCandidate
	gridItemPool      [][]gridItem
	gridPending       []nodeLayout // baseline-aligned boxes, scoped to a grid layout
	gridPlacementPool [][]itemPlacement
	gridTrackPool     [][]gridTrack
	gridOccupancyPool []*cellOccupancyMatrix
	gridItemIdxPool   [][]int
	gridOOFInfoPool   []*gridOOFInfo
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
	t.rounded, t.computed = false, false
}

// Len returns the number of live nodes in the tree. IDs need not be dense
// after Remove; removing a node does not change any other live node's ID.
func (t *Tree) Len() int { return t.live }

// NewNode adds a node with the given style and children and returns its ID.
// The children must already exist and must not have a parent yet. To move
// existing children, create an empty node and call SetChildren. Invalid input
// is reported by the next Compute and remains an error until Reset.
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
		t.setErr(fmt.Errorf("layout: node %d: %w", id, err))
	}
	t.setChildren(id, children, false)
	return id
}

// SetStyle replaces a node's style, invalidating it only if the value changed.
// The parent reads its children's styles directly, so it is recomputed too.
func (t *Tree) SetStyle(id NodeID, style Style) {
	n := t.mutableNode(id)
	if n == nil || n.style == style {
		return
	}
	if err := style.validate(); err != nil {
		t.setErr(fmt.Errorf("layout: node %d: %w", id, err))
		return
	}
	n.style = style
	n.parentSizeDeps = computeParentSizeDeps(&style)
	t.clearCache(id)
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
		t.SetStyle(id, style)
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
		t.setErr(fmt.Errorf("layout: node %d: invalid ToolbarItemKind %d", id, kind))
		return
	}
	if n.style.ToolbarItemKind == kind && n.style.ToolbarPriority == priority {
		return
	}
	n.style.ToolbarItemKind = kind
	n.style.ToolbarPriority = priority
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
	if n == nil || slices.Equal(n.children, children) {
		return
	}
	t.childSeq++
	for _, c := range children {
		if !t.valid(c) {
			t.setErr(fmt.Errorf("layout: node %d: child %d does not exist", id, c))
			return
		}
		cn := &t.nodes[c]
		if cn.childMark == t.childSeq {
			t.setErr(fmt.Errorf("layout: node %d: duplicate child %d", id, c))
			return
		}
		cn.childMark = t.childSeq
		if !reparent && cn.hasParent {
			t.setErr(fmt.Errorf("layout: node %d: child %d already has a parent", id, c))
			return
		}
		for p := id; ; p = t.nodes[p].parent {
			if p == c {
				t.setErr(fmt.Errorf("layout: node %d: child %d would create a cycle", id, c))
				return
			}
			if !t.nodes[p].hasParent {
				break
			}
		}
	}
	t.markPending(id)
	t.markChanged(id)
	for _, c := range n.children {
		t.clearParent(c)
	}
	for _, c := range children {
		t.detach(c)
		t.nodes[c].parent, t.nodes[c].hasParent = id, true
		t.markLayoutChanged(c)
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
	t.pending = t.pending[:0]
	t.roundAll = true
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
	if t.baselines != nil {
		t.baselines.memo.release(t.baselines.memo.take(id))
	}
	for _, c := range n.children {
		t.clearParent(c)
	}
	children := n.children[:0]
	*n = node{children: children}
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
	t.nodes[id].hasParent = false
	if t.baselines != nil {
		t.dropBaselineEdge(id, false)
	}
}

func (t *Tree) valid(id NodeID) bool { return int(id) < len(t.nodes) && t.nodes[id].alive }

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

func (t *Tree) canReuse(root NodeID, available Size[AvailableSpace], opts Options) bool {
	return t.computed && root == t.lastRoot && availSizeBitEq(available, t.lastAvailable) && f32BitEq(opts.RoundingScale, t.lastScale)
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
	if n == nil || t.err != nil || n.style.Display == DisplayNone || !t.canReuse(root, available, opts) {
		return false
	}
	cached := t.hasCachedAnswer(id)
	if len(t.pending) == 0 && !cached {
		return false
	}
	if soleInput && len(t.pending) == 0 && n.cache.finalLayoutEntry.ok {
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
// root, available space and rounding scale. Call MarkDirty when a measurement
// callback's external inputs change.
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
	// Before revalidate: it asks changed nodes their cached questions again,
	// and an answer recalled from the previous Compute would hide the change.
	// The records revalidate makes are then reused by the layout below.
	t.forgetMeasures()
	if t.baselines != nil {
		t.baselines.memo.reset()
	}
	if !t.canReuse(root, available, opts) {
		t.InvalidateAll()
	} else {
		t.revalidate(root)
	}
	t.computed, t.lastRoot, t.lastAvailable, t.lastScale = true, root, available, opts.RoundingScale
	t.computeRootLayout(root, available)
	t.rounded = opts.RoundingScale > 0
	if t.rounded {
		t.roundLayout(root, opts.RoundingScale, opts.RoundingOrigin)
	}
	t.generation++
	if !t.rounded {
		t.lastUnrounded = t.generation
	}
	return nil
}

// Generation reports how many Computes have completed.
func (t *Tree) Generation() uint64 { return t.generation }

// ChangedSince reports whether the Layout of id or of a node in its subtree,
// or the subtree's structure, may differ from right after the Compute that
// completed generation gen. It may report a change that did not happen, never
// the reverse. Unknown nodes report true.
//
// Rounding compares each layout it recomputes with the previous one, so the
// report is exact for rounded Computes. Unrounded layouts are not tracked:
// any span that includes an unrounded Compute reports true.
func (t *Tree) ChangedSince(id NodeID, gen uint64) bool {
	return !t.valid(id) || gen <= t.lastUnrounded || gen > t.generation || t.nodes[id].changed > gen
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

// UnroundedSize returns the border-box size before device-pixel rounding,
// or the zero size for an unknown ID.
func (t *Tree) UnroundedSize(id NodeID) Size[float32] {
	if !t.valid(id) {
		return Size[float32]{}
	}
	return t.nodes[id].unrounded.size
}

// UnroundedOrigin returns the viewport-relative origin used to round id's
// edges. It is available only after a rounded Compute.
func (t *Tree) UnroundedOrigin(id NodeID) (Point[float32], bool) {
	if !t.rounded || !t.valid(id) {
		return Point[float32]{}, false
	}
	n := &t.nodes[id]
	return Point[float32]{
		X: n.roundOrigin.X + n.unrounded.location.X,
		Y: n.roundOrigin.Y + n.unrounded.location.Y,
	}, true
}

// Layout returns the computed layout of a node (the zero Layout for an
// unknown ID).
func (t *Tree) Layout(id NodeID) Layout {
	if !t.valid(id) {
		return Layout{}
	}
	l := &t.nodes[id].unrounded
	if t.rounded {
		l = &t.nodes[id].final
	}
	return Layout{
		Order:               l.order,
		Location:            l.location,
		Size:                l.size,
		ContentSize:         Size[float32]{Width: l.scrollableOverflowRect.Right, Height: l.scrollableOverflowRect.Bottom},
		OverflowInlineStart: l.scrollableOverflowRect.Left,
		Border:              l.border,
		Padding:             l.padding,
		Margin:              l.margin,
		Scrollbar:           l.scrollbarSize,
	}
}

// Collapsed reports whether id was collapsed by an enclosing ToolbarOverflow
// flex container in the most recent Compute. Unknown nodes report false.
func (t *Tree) Collapsed(id NodeID) bool {
	if !t.valid(id) {
		return false
	}
	if t.rounded {
		return t.nodes[id].collapsed
	}
	return t.nodes[id].unroundedCollapsed
}

func (t *Tree) childIDs(id NodeID) []NodeID {
	return t.nodes[id].children
}

func (t *Tree) setUnroundedLayout(id NodeID, l nodeLayout) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	if t.roundAll {
		// The next rounding pass visits every node anyway.
		n.unrounded = l
		return
	}
	if nodeLayoutBitEq(n.unrounded, l) {
		return
	}
	n.unrounded = l
	t.markLayoutChanged(id)
}

func (t *Tree) setUnroundedCollapsed(id NodeID, collapsed bool) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	if t.roundAll {
		n.unroundedCollapsed = collapsed
		return
	}
	if n.unroundedCollapsed == collapsed {
		return
	}
	n.unroundedCollapsed = collapsed
	t.markLayoutChanged(id)
}

// computeCollapsedChildLayout hides a child collapsed by a flex toolbar.
// Unlike hiddenLayoutInput via computeChildLayout, it keeps id itself marked
// collapsed while dropping final layouts and keeping valid size caches.
func (t *Tree) computeCollapsedChildLayout(id NodeID) {
	t.checkGeometryWrite()
	n := &t.nodes[id]
	t.layoutWrites++
	if hidden := layoutWithOrder(0); !nodeLayoutBitEq(n.final, hidden) {
		n.final = hidden
		t.markChanged(id)
	}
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
		if hidden := layoutWithOrder(0); !nodeLayoutBitEq(n.final, hidden) {
			n.final = hidden
			t.markChanged(id)
		}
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

	var cached layoutOutput
	var hit bool
	if inputs.runMode == runModeBaseline {
		if t.baselines == nil {
			t.baselines = new(baselineQueries)
		}
		if e := t.baselines.memo.find(id, &inputs); e != nil {
			t.recordBaselineDependency(id, &inputs, e)
			cached, hit = outputFromSizes(e.size, Rect[float32]{}, e.first), true
		}
	} else {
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
		out = outputFromSizes(e.size, Rect[float32]{}, e.first)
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
// (for SizingLeaf implementations) or exact arguments (see recallMeasure).
func (t *Tree) measureLeaf(id NodeID, n *node, known Size[optF32], available Size[AvailableSpace]) Size[float32] {
	if n.leaf == nil {
		return Size[float32]{}
	}
	if known.Width.isSome() && known.Height.isSome() {
		return Size[float32]{Width: float32(known.Width), Height: float32(known.Height)}
	}
	knownF := Size[float32]{Width: float32(known.Width), Height: float32(known.Height)}
	if t.checkActive() {
		r := n.leaf.Measure(knownF, available)
		t.verifyLeafMeasurePurity(n, knownF, available, r)
		return applyLeafKnownAndSanitize(r, known)
	}
	sizing := leafSizingOf(n.leaf)
	if sizing == LeafSizingGeneral {
		key := newMeasureKey(knownF, available)
		if r, ok := t.recallMeasure(id, key); ok {
			t.verifyLeafMeasureHit(n, knownF, available, r, known, false)
			return r
		}
		r := n.leaf.Measure(knownF, available)
		t.verifyLeafMeasurePurity(n, knownF, available, r)
		r = applyLeafKnownAndSanitize(r, known)
		t.recordMeasure(id, key, r)
		return r
	}
	key, normAvail := canonicalLeafQuery(sizing, known, available)
	if raw, ok := t.recallMeasure(id, key); ok {
		out := applyLeafKnownAndSanitize(raw, known)
		t.verifyLeafMeasureHit(n, knownF, available, out, known, true)
		return out
	}
	normKnown := Size[float32]{Width: nan32, Height: nan32}
	raw := n.leaf.Measure(normKnown, normAvail)
	t.verifyLeafMeasurePurity(n, normKnown, normAvail, raw)
	out := applyLeafKnownAndSanitize(raw, known)
	t.verifyCanonicalLeafMiss(n, knownF, available, normKnown, normAvail, out, known)
	t.recordMeasure(id, key, raw)
	return out
}

// measureChildSize computes the size of a node in one axis.
func (t *Tree) measureChildSize(id NodeID, known Size[optF32], parentSize Size[optF32], available Size[AvailableSpace], sizing sizingMode, axis absoluteAxis) float32 {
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
func (t *Tree) measureChildSizeBoth(id NodeID, known Size[optF32], parentSize Size[optF32], available Size[AvailableSpace], sizing sizingMode) Size[float32] {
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
func (t *Tree) layoutChild(mode runMode, id NodeID, known Size[optF32], parentSize Size[optF32], available Size[AvailableSpace], sizing sizingMode) layoutOutput {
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
