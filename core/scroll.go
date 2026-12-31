package core

import (
	"errors"
	"math"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

// ScrollAxis selects which axes a ScrollView allows scrolling along.
type ScrollAxis uint8

const (
	// ScrollAxisVertical enables vertical scrolling.
	ScrollAxisVertical ScrollAxis = iota
	// ScrollAxisHorizontal enables horizontal scrolling.
	ScrollAxisHorizontal
	// ScrollAxisBoth enables scrolling along both axes.
	ScrollAxisBoth
)

// ScrollChainBehavior controls whether scroll deltas propagate past a scroll
// container boundary to enclosing scroll containers.
type ScrollChainBehavior uint8

const (
	// ScrollChainPropagate forwards unconsumed deltas to ancestor scroll containers.
	ScrollChainPropagate ScrollChainBehavior = iota
	// ScrollChainContain consumes boundary deltas without chaining outward.
	ScrollChainContain
)

// ScrollViewSpec configures a ScrollView element.
// ScrollbarX and ScrollbarY provide per-axis fallback visibility overrides;
// explicit Style.ScrollbarVisibility declarations take precedence over spec values,
// which in turn fall back to ScrollbarVisibilityAutomatic.
type ScrollViewSpec struct {
	Axis          ScrollAxis
	Controller    *ScrollController
	Chain         ScrollChainBehavior
	ScrollbarX    ScrollbarVisibility
	ScrollbarY    ScrollbarVisibility
	StickToBottom bool
	OnScroll      func(cx *Cx, info ScrollInfo)
	Child         Element
}

// ScrollViewElement describes a dedicated dual-box scroll container.
type ScrollViewElement struct {
	spec      ScrollViewSpec
	style     styleChain
	paint     *PaintBindings
	ref       *Ref
	id        string
	scopeID   string
	key       string
	hasKey    bool
	globalKey GlobalKey
	private   bool
	disabled  bool
	focusable bool
	onWheel   WheelHandler
}

func (*ScrollViewElement) isElement() {}

func (s *ScrollViewElement) isNilElem() bool { return s == nil }

// ScrollView constructs a scroll container wrapping spec.Child.
func ScrollView(spec ScrollViewSpec) *ScrollViewElement {
	return &ScrollViewElement{spec: spec}
}

// Style appends immutable styles left-to-right onto s, skipping zero styles.
func (s *ScrollViewElement) Style(styles ...Style) *ScrollViewElement {
	if s == nil {
		return nil
	}
	for _, st := range styles {
		s.style.appendStyle(st)
	}
	return s
}

// Paint attaches dynamic paint-only bindings; an empty PaintBindings clears them.
func (s *ScrollViewElement) Paint(b PaintBindings) *ScrollViewElement {
	if s == nil {
		return nil
	}
	if b.isEmpty() {
		s.paint = nil
		return s
	}
	cp := b
	s.paint = &cp
	return s
}

// Ref binds r to the reconciled NodeID of this scroll view.
func (s *ScrollViewElement) Ref(r *Ref) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.ref = r
	return s
}

// ID sets the explicit external node ID of this scroll view.
func (s *ScrollViewElement) ID(id string) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.id = id
	return s
}

// ScopeID establishes a descendant semantic path namespace on this scroll view.
func (s *ScrollViewElement) ScopeID(scope string) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.scopeID = scope
	return s
}

// Key sets the explicit reconciliation key of this scroll view.
func (s *ScrollViewElement) Key(key string) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.key = key
	s.hasKey = true
	return s
}

// GlobalKey sets the cross-parent migration key of this scroll view.
func (s *ScrollViewElement) GlobalKey(key GlobalKey) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.globalKey = key
	return s
}

// Private marks this scroll view and its descendants as privacy-sensitive.
func (s *ScrollViewElement) Private() *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.private = true
	return s
}

// Disabled sets whether this scroll view and its descendants are explicitly disabled.
func (s *ScrollViewElement) Disabled(disabled bool) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.disabled = disabled
	return s
}

// Focusable sets whether this scroll view opts into keyboard focus.
func (s *ScrollViewElement) Focusable(v bool) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.focusable = v
	return s
}

// OnWheel sets the wheel event handler for this scroll view; passing nil clears it.
func (s *ScrollViewElement) OnWheel(fn WheelHandler) *ScrollViewElement {
	if s == nil {
		return nil
	}
	s.onWheel = fn
	return s
}

// ScrollInfo is a pointer-free (40 B) snapshot in logical pixels.
type ScrollInfo struct {
	Offset      Point
	Min         Point
	Max         Point
	Viewport    Size
	ContentSize Size
}

// AtTop reports whether the vertical offset is within 1 logical pixel of Min.Y.
func (s ScrollInfo) AtTop() bool { return s.Offset.Y <= s.Min.Y+1 }

// AtBottom reports whether the vertical offset is within 1 logical pixel of Max.Y.
func (s ScrollInfo) AtBottom() bool { return s.Offset.Y >= s.Max.Y-1 }

// CanScrollX reports whether the horizontal range is non-empty.
func (s ScrollInfo) CanScrollX() bool { return s.Max.X > s.Min.X }

// CanScrollY reports whether the vertical range is non-empty.
func (s ScrollInfo) CanScrollY() bool { return s.Max.Y > s.Min.Y }

// ScrollOptions configures programmatic scroll requests.
// Smooth degrades to an immediate next-frame jump in M1.4b-1.
type ScrollOptions struct {
	Smooth    bool
	OnSettled func(cx *Cx, completed bool)
}

// ScrollController holds an imperative handle bound 1:1 to a single scroll node.
type ScrollController struct {
	ownerTree *treeStore
	boundNode NodeID
}

// NewScrollController allocates an unbound ScrollController.
func NewScrollController() *ScrollController {
	return &ScrollController{}
}

func (c *ScrollController) bindToTree(t *treeStore, id NodeID) {
	if c != nil {
		c.ownerTree = t
		c.boundNode = id
	}
}

func (c *ScrollController) unbind() {
	if c != nil {
		c.ownerTree = nil
		c.boundNode = 0
	}
}

func (c *ScrollController) resolveLiveNode(op string) (*RenderNode, bool) {
	if c == nil {
		return nil, false
	}
	if c.ownerTree != nil && c.ownerTree.app != nil {
		c.ownerTree.app.checkUIThread(op)
	}
	t := c.ownerTree
	if t == nil || t.win == nil || t.win.closed {
		return nil, false
	}
	n := t.arena.resolve(c.boundNode)
	if n == nil || n.flags&flagDead != 0 {
		return nil, false
	}
	return n, true
}

// Attached reports whether c is bound to a live node in an open window.
func (c *ScrollController) Attached() bool {
	_, ok := c.resolveLiveNode("ScrollController.Attached")
	return ok
}

// NodeID returns the currently bound NodeID, or 0 if detached or closed.
func (c *ScrollController) NodeID() NodeID {
	n, ok := c.resolveLiveNode("ScrollController.NodeID")
	if !ok {
		return 0
	}
	return n.id
}

// Offset returns the current scroll offset in logical pixels, or zero when detached.
func (c *ScrollController) Offset() Point {
	n, ok := c.resolveLiveNode("ScrollController.Offset")
	if !ok {
		return Point{}
	}
	sc := n.scrollCold()
	if sc == nil || n.flags&flagScrollable == 0 {
		return Point{}
	}
	return sc.offset
}

// Info returns the current ScrollInfo snapshot, or zero when detached or non-scrollable.
func (c *ScrollController) Info() ScrollInfo {
	n, ok := c.resolveLiveNode("ScrollController.Info")
	if !ok {
		return ScrollInfo{}
	}
	return nodeScrollInfo(n)
}

// ScrollTo scrolls to offset (clamped to [Min, Max]) on the next frame.
func (c *ScrollController) ScrollTo(cx *Cx, offset Point, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdTo, offset: offset}, opts, "ScrollController.ScrollTo")
}

// ScrollToX scrolls the horizontal axis to x while keeping Y unchanged.
func (c *ScrollController) ScrollToX(cx *Cx, x float32, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToX, offset: Point{X: x}}, opts, "ScrollController.ScrollToX")
}

// ScrollToY scrolls the vertical axis to y while keeping X unchanged.
func (c *ScrollController) ScrollToY(cx *Cx, y float32, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToY, offset: Point{Y: y}}, opts, "ScrollController.ScrollToY")
}

// ScrollBy shifts the current offset by delta (clamped to [Min, Max]).
func (c *ScrollController) ScrollBy(cx *Cx, delta Point, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdBy, offset: delta}, opts, "ScrollController.ScrollBy")
}

// ScrollToTop scrolls to Min.Y while keeping X unchanged.
func (c *ScrollController) ScrollToTop(cx *Cx, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToTop}, opts, "ScrollController.ScrollToTop")
}

// ScrollToBottom scrolls to Max.Y while keeping X unchanged.
func (c *ScrollController) ScrollToBottom(cx *Cx, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToBottom}, opts, "ScrollController.ScrollToBottom")
}

// ScrollToNode scrolls the controlled container minimally so target becomes visible.
func (c *ScrollController) ScrollToNode(cx *Cx, target NodeID, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToNode, targetNodeID: target}, opts, "ScrollController.ScrollToNode")
}

// ScrollToIndex minimally reveals the row at index in a bound VirtualScroll container.
// For non-virtual containers, it reports errScrollToIndexUnsupported and settles false asynchronously.
func (c *ScrollController) ScrollToIndex(cx *Cx, index int, opts ScrollOptions) {
	c.enqueueCmd(cx, scrollCommand{kind: scrollCmdToIndex, index: index}, opts, "ScrollController.ScrollToIndex")
}

// FlashScrollbars validates the UI write phase and queues a transient scrollbar reveal.
func (c *ScrollController) FlashScrollbars(cx *Cx) {
	w := resolveScrollWriteWindow(cx, "ScrollController.FlashScrollbars")
	if w == nil {
		return
	}
	now := w.currentNow()
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:       scrollCmdFlash,
		ctrl:       c,
		acceptedAt: now,
	})
	w.wakeIfNeedsNextFrame()
}

// ScrollIntoView scrolls enclosing scroll containers within the same layer so
// target becomes visible.
func (cx *Cx) ScrollIntoView(target NodeID, opts ScrollOptions) {
	w := resolveScrollWriteWindow(cx, "Cx.ScrollIntoView")
	if w == nil {
		return
	}
	w.enqueueScrollIntoView(target, opts)
}

// ScrollIntoView scrolls enclosing scroll containers within the same layer so
// the node bound to r becomes visible.
func (r *Ref) ScrollIntoView(cx *Cx, opts ScrollOptions) {
	w := resolveScrollWriteWindow(cx, "Ref.ScrollIntoView")
	if w == nil {
		return
	}
	w.enqueueScrollIntoViewRef(r, opts)
}

// WheelEvent carries pointer-free (48 B, ptrdata == 0) wheel input in logical pixels.
// Positive Delta.Y scrolls downward (increasing Offset.Y); positive Delta.X scrolls rightward.
type WheelEvent struct {
	Target        NodeID
	Position      Point
	LocalPosition Point
	TargetSize    Size
	Delta         Point
	Modifiers     Modifiers
}

// WheelHandler handles a WheelEvent and returns true to stop propagation.
type WheelHandler func(cx *Cx, ev WheelEvent) bool

type wheelWrapperElement struct {
	handler WheelHandler
	child   Element
}

func (*wheelWrapperElement) isElement() {}

func (w *wheelWrapperElement) isNilElem() bool { return w == nil }

func (w *wheelWrapperElement) wrappedChild() Element {
	if w == nil {
		return nil
	}
	return w.child
}

// OnWheel attaches a transparent wheel handler around a 0/1-root child without creating a RenderNode.
func OnWheel(handler WheelHandler, child Element) Element {
	if isEmptyElement(child) {
		return emptySlotSingleton
	}
	_, hasContent, err := unwrapSingleSlot(child)
	if err == nil && !hasContent {
		return emptySlotSingleton
	}
	return &wheelWrapperElement{
		handler: handler,
		child:   child,
	}
}

var (
	errScrollToIndexUnsupported = errors.New("core: ScrollToIndex requires a virtual scroll container")
	errNoWindowForScroll        = errors.New("core: scroll operation requires a window")
)

const unboundedClipCoord float32 = 1e15

var unboundedClipRect = Rect{
	X:      -unboundedClipCoord,
	Y:      -unboundedClipCoord,
	Width:  2 * unboundedClipCoord,
	Height: 2 * unboundedClipCoord,
}

type divScrollConfig struct {
	controller     *ScrollController
	onScroll       func(cx *Cx, info ScrollInfo)
	stickToBottom  bool
	chain          ScrollChainBehavior
	hasScrollChain bool
}

func (c *divScrollConfig) isEmpty() bool {
	return c == nil ||
		(c.controller == nil && c.onScroll == nil && !c.stickToBottom && !c.hasScrollChain)
}

type scrollCold struct {
	// Declarative config owned by Phase 1.
	controller    *ScrollController
	onScroll      func(cx *Cx, info ScrollInfo)
	axis          ScrollAxis
	chain         ScrollChainBehavior
	scrollbarX    ScrollbarVisibility
	scrollbarY    ScrollbarVisibility
	stickToBottom bool

	// Inner unbounded layout box handle (ScrollView only).
	contentLayoutID layout.NodeID

	// Runtime scroll state verified by Oracle (except prev* which are frame-committed).
	offset        Point
	min           Point
	max           Point
	viewport      Size
	contentSize   Size
	canScrollX    bool
	canScrollY    bool
	hasPrevMax    bool
	prevMaxY      float32
	prevOffset    Point
	prevScale     float32
	hasPrevOffset bool

	// O(1) summary cache (derived; excluded from Oracle comparison).
	cachedContentInk   Rect
	cachedContentHit   Rect
	cachedContentBelow subtreeFlags
	childrenGeomEpoch  uint64
	cachedGeomEpoch    uint64
	cachedContentValid bool

	// Scrollbar visual state committed atomically by commitScrollbarPaintTx.
	scrollbar            [2]scrollbarAxisState
	scrollbarRelease     [2]scrollbarReleasePending
	flashPending         bool
	flashAcceptedAt      time.Time
	lastPaintedOffset    Point
	hasLastPaintedOffset bool

	// Main-tree-only observation state (excluded from Oracle comparison).
	inDirtyPrev         bool
	lastDeliveredScroll ScrollInfo
	hasDeliveredScroll  bool
}

func newScrollCold() *scrollCold {
	return &scrollCold{contentLayoutID: invalidLayoutID}
}

func (sc *scrollCold) invalidateContentCache() {
	if sc == nil {
		return
	}
	sc.cachedContentValid = false
	sc.childrenGeomEpoch++
}

// shiftOffset shifts the offset by delta for future virtualized list anchoring (M1.4d).
func (sc *scrollCold) shiftOffset(delta Point) {
	if sc == nil {
		return
	}
	sc.offset = clampScrollPoint(sc.offset.Add(delta), sc.min, sc.max)
}

func (sc *scrollCold) clearRuntimeState() {
	sc.offset = Point{}
	sc.min = Point{}
	sc.max = Point{}
	sc.viewport = Size{}
	sc.contentSize = Size{}
	sc.canScrollX = false
	sc.canScrollY = false
	sc.hasPrevMax = false
	sc.prevMaxY = 0
	sc.invalidateContentCache()
}

func (sc *scrollCold) hasNonZeroRuntimeOrObservation() bool {
	return sc.offset != (Point{}) ||
		sc.min != (Point{}) ||
		sc.max != (Point{}) ||
		sc.viewport != (Size{}) ||
		sc.contentSize != (Size{}) ||
		sc.canScrollX ||
		sc.canScrollY ||
		sc.hasPrevMax ||
		sc.hasPrevOffset ||
		sc.hasDeliveredScroll
}

func (sc *scrollCold) presentedScrollShift(scale float32) Point {
	if sc == nil {
		return Point{}
	}
	return snappedScrollShift(sc.offset, scale)
}

func snappedScrollShift(offset Point, scale float32) Point {
	s := normalizeScale(scale)
	sx := float32(math.Round(float64(offset.X) * float64(s)))
	sy := float32(math.Round(float64(offset.Y) * float64(s)))
	return Point{X: sx / s, Y: sy / s}
}

func (sc *scrollCold) presentedPrevScrollShift() Point {
	if sc == nil || !sc.hasPrevOffset {
		return Point{}
	}
	s := normalizeScale(sc.prevScale)
	sx := float32(math.Round(float64(sc.prevOffset.X) * float64(s)))
	sy := float32(math.Round(float64(sc.prevOffset.Y) * float64(s)))
	return Point{X: sx / s, Y: sy / s}
}

func (sc *scrollCold) snappedPhysicalShift(scale float32) (float32, float32) {
	if sc == nil {
		return 0, 0
	}
	s := normalizeScale(scale)
	sx := float32(math.Round(float64(sc.offset.X) * float64(s)))
	sy := float32(math.Round(float64(sc.offset.Y) * float64(s)))
	return sx, sy
}

func (sc *scrollCold) snappedPrevPhysicalShiftX() float32 {
	if sc == nil || !sc.hasPrevOffset {
		return 0
	}
	s := normalizeScale(sc.prevScale)
	return float32(math.Round(float64(sc.prevOffset.X) * float64(s)))
}

func (n *RenderNode) scrollCold() *scrollCold {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.scroll
}

func (n *RenderNode) ensureScrollCold() *scrollCold {
	c := n.ensureCold()
	if c.scroll == nil {
		c.scroll = newScrollCold()
	}
	return c.scroll
}

func nodeScrollController(n *RenderNode) *ScrollController {
	if sc := n.scrollCold(); sc != nil {
		return sc.controller
	}
	return nil
}

func nodeScrollInfo(n *RenderNode) ScrollInfo {
	sc := n.scrollCold()
	if sc == nil || n.flags&flagScrollable == 0 {
		return ScrollInfo{}
	}
	return ScrollInfo{
		Offset:      sc.offset,
		Min:         sc.min,
		Max:         sc.max,
		Viewport:    sc.viewport,
		ContentSize: sc.contentSize,
	}
}

func clampScrollAxis(v, lo, hi float32) float32 {
	if !isFinite(v) {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampScrollPoint(pt, lo, hi Point) Point {
	return Point{
		X: clampScrollAxis(pt.X, lo.X, hi.X),
		Y: clampScrollAxis(pt.Y, lo.Y, hi.Y),
	}
}

func shiftRect(r Rect, dx, dy float32) Rect {
	if r.Empty() {
		return Rect{}
	}
	return Rect{X: r.X + dx, Y: r.Y + dy, Width: r.Width, Height: r.Height}
}

func shiftRectToWindowCoords(tree *treeStore, geom *RenderNode, r Rect) Rect {
	var scale float32 = 1
	if tree != nil {
		scale = normalizeScale(tree.presentedScale)
	}
	pinnedXDone := false
	for child, cur := geom, geom.parentPtr; cur != nil && !cur.isOverlayHost(); child, cur = cur, cur.parentPtr {
		if !pinnedXDone && isPinnedRowActive(cur) {
			r, pinnedXDone = applyPinnedWindowShiftX(tree, cur, child, scale, r)
			continue
		}
		if cur.flags&flagScrollable == 0 {
			continue
		}
		if sc := cur.scrollCold(); sc != nil {
			shift := sc.presentedScrollShift(scale)
			if !pinnedXDone {
				r.X -= shift.X
			}
			r.Y -= shift.Y
		}
	}
	return r
}

func rectToWindowCoords(tree *treeStore, n *RenderNode, r Rect) Rect {
	if n == nil || n.flags&flagHidden != 0 || r.Empty() {
		return Rect{}
	}
	return shiftRectToWindowCoords(tree, n, r).Intersect(nodeWindowClipRect(tree, n))
}

func nodeWindowBounds(tree *treeStore, n *RenderNode) (Rect, bool) {
	geom := eventGeometryNode(n)
	if geom == nil || geom.flags&flagHidden != 0 {
		return Rect{}, false
	}
	if geom.isOverlayHost() {
		return geom.bounds, true
	}
	return shiftRectToWindowCoords(tree, geom, geom.bounds), true
}

// nodePrevWindowBounds projects prevBounds using sc.hasPrevOffset only — never
// checking current-frame flagScrollable so retiring a scroll container in the
// same frame preserves pre-frame hit/retire coordinates.
func nodePrevWindowBounds(tree *treeStore, n *RenderNode) (Rect, bool) {
	geom := eventGeometryNode(n)
	if geom == nil {
		return Rect{}, false
	}
	if geom.isOverlayHost() {
		return geom.prevBounds, true
	}
	r := geom.prevBounds
	if tree != nil && len(tree.migratedPrevOps) > 0 {
		if ops, ok := tree.migratedPrevOps[geom.id]; ok {
			return applyMigratedPrevOps(r, ops, false), true
		}
	}
	pinnedXDone := false
	for child, cur := geom, geom.parentPtr; cur != nil && !cur.isOverlayHost(); child, cur = cur, cur.parentPtr {
		if !pinnedXDone && tree != nil && cur.kind == kindPinnedRow {
			r, pinnedXDone = applyPrevPinnedWindowShiftX(tree, cur, child, r)
		}
		if sc := cur.scrollCold(); sc != nil && sc.hasPrevOffset {
			shift := sc.presentedPrevScrollShift()
			if !pinnedXDone {
				r.X -= shift.X
			}
			r.Y -= shift.Y
		}
		if tree != nil && len(tree.migratedPrevOps) > 0 {
			if ops, ok := tree.migratedPrevOps[cur.id]; ok {
				r = applyMigratedPrevOps(r, ops, pinnedXDone)
				break
			}
		}
	}
	return r, true
}

func nodeWindowClipRect(tree *treeStore, n *RenderNode) Rect {
	var scale float32 = 1
	if tree != nil {
		scale = normalizeScale(tree.presentedScale)
	}
	return nodeWindowClipRectAtScale(tree, n, scale)
}

func nodeWindowClipRectAtScale(tree *treeStore, n *RenderNode, scale float32) Rect {
	geom := eventGeometryNode(n)
	if geom == nil || geom.flags&flagHidden != 0 {
		return Rect{}
	}
	if geom.isOverlayHost() {
		return geom.clipRect
	}
	s := normalizeScale(scale)
	var clip Rect
	hasClip := false
	for child, cur := geom, geom.parentPtr; cur != nil; child, cur = cur, cur.parentPtr {
		if cur.isOverlayHost() {
			if hasClip {
				return clip.Intersect(cur.clipRect)
			}
			return cur.clipRect
		}
		if isPinnedRowActive(cur) {
			var ok bool
			clip, hasClip, ok = applyPinnedAncestorClip(tree, cur, child, s, clip, hasClip)
			if !ok {
				return Rect{}
			}
		}
		if cur.flags&flagScrollable != 0 && hasClip {
			if sc := cur.scrollCold(); sc != nil {
				shift := sc.presentedScrollShift(s)
				clip.X -= shift.X
				clip.Y -= shift.Y
			}
		}
		if cur.flags&flagClips != 0 {
			padBox := nodePaddingBox(tree, cur, s)
			if hasClip {
				clip = clip.Intersect(padBox)
			} else {
				clip = padBox
				hasClip = true
			}
			if clip.Empty() {
				return Rect{}
			}
		}
		if cur.parentPtr == nil {
			if hasClip {
				return clip.Intersect(cur.clipRect)
			}
			return cur.clipRect
		}
	}
	return geom.clipRect
}

func nodeWindowVisibleRect(tree *treeStore, n *RenderNode) Rect {
	bounds, ok := nodeWindowBounds(tree, n)
	if !ok {
		return Rect{}
	}
	clip := nodeWindowClipRect(tree, n)
	return bounds.Intersect(clip)
}

type pendingScrollEvent struct {
	nodeID NodeID
	info   ScrollInfo
	fn     func(cx *Cx, info ScrollInfo)
}

type scrollCommandKind uint8

const (
	scrollCmdTo scrollCommandKind = iota + 1
	scrollCmdToX
	scrollCmdToY
	scrollCmdBy
	scrollCmdToTop
	scrollCmdToBottom
	scrollCmdToNode
	scrollCmdToIndex
	scrollCmdIntoView
	scrollCmdRevealFocus
	scrollCmdRevealEditableCaret
	scrollCmdFlash
)

type scrollCommand struct {
	kind                  scrollCommandKind
	seq                   uint64
	suppressFocusSeq      uint64
	ctrl                  *ScrollController
	targetNodeID          NodeID
	targetRef             *Ref
	offset                Point
	index                 int
	hasCallback           bool
	acceptedAt            time.Time
	hasTargetTextOffset   bool
	targetTextOffset      int
	targetTextAffinity    text.Affinity
	targetTextSoftLineEnd bool
}

type settlementOutcome uint8

const (
	settlementPending settlementOutcome = iota
	settlementTrue
	settlementFalse
)

type pendingSettlement struct {
	seq            uint64
	isIntoView     bool
	hasTargetIndex bool
	targetIndex    int
	ctrl           *ScrollController
	containerID    NodeID
	targetNodeID   NodeID
	targetRef      *Ref
	membersBuf     [4]NodeID
	membersExtra   []NodeID
	outcome        settlementOutcome
	onSettled      func(cx *Cx, completed bool)
}

func addScrollMember(buf *[4]NodeID, extra *[]NodeID, id NodeID) {
	if !id.Valid() || hasScrollMember(*buf, *extra, id) {
		return
	}
	for i := range buf {
		if buf[i] == 0 {
			buf[i] = id
			return
		}
	}
	*extra = append(*extra, id)
}

func hasScrollMember(buf [4]NodeID, extra []NodeID, id NodeID) bool {
	for i := range buf {
		if buf[i] == id {
			return true
		}
	}
	return slices.Contains(extra, id)
}

func allScrollMembersLiveAndScrollable(t *treeStore, buf [4]NodeID, extra []NodeID) bool {
	for i := range buf {
		if buf[i] == 0 {
			continue
		}
		n := t.arena.resolve(buf[i])
		if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.flags&flagScrollable == 0 {
			return false
		}
	}
	for _, id := range extra {
		n := t.arena.resolve(id)
		if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.flags&flagScrollable == 0 {
			return false
		}
	}
	return true
}

func (s *pendingSettlement) addMember(id NodeID) {
	addScrollMember(&s.membersBuf, &s.membersExtra, id)
}

func (s *pendingSettlement) clearMembers() {
	s.membersBuf = [4]NodeID{}
	s.membersExtra = nil
}

type scrollOffsetUndo struct {
	nodeID              NodeID
	offset              Point
	hasPrevPinnedTarget bool
	prevPinnedTargetIdx int
}

type scrollSettlementUndo struct {
	slotIdx        int
	hasTargetIndex bool
	targetIndex    int
	containerID    NodeID
	targetNodeID   NodeID
	outcome        settlementOutcome
	membersBuf     [4]NodeID
	membersExtra   []NodeID
}

type scrollFlashUndo struct {
	nodeID          NodeID
	flashPending    bool
	flashAcceptedAt time.Time
}

type scrollFrameUndo struct {
	offsetsBuf         [4]scrollOffsetUndo
	offsetsLen         int
	offsetsExt         []scrollOffsetUndo
	slotsBuf           [4]scrollSettlementUndo
	slotsLen           int
	slotsExt           []scrollSettlementUndo
	hasPendingFlashLen bool
	pendingFlashLen    int
	flashBuf           [4]scrollFlashUndo
	flashLen           int
	flashExt           []scrollFlashUndo
}

func (st *presentRestartState) recordScrollFlashUndo(p *framePipeline, n *RenderNode, sc *scrollCold) {
	if st == nil || p == nil || n == nil || sc == nil {
		return
	}
	u := &st.scrollUndo
	if !u.hasPendingFlashLen {
		u.hasPendingFlashLen = true
		u.pendingFlashLen = len(p.scrollbar.pendingFlashScrollIDs)
	}
	for i := range u.flashLen {
		if u.flashBuf[i].nodeID == n.id {
			return
		}
	}
	for i := range u.flashExt {
		if u.flashExt[i].nodeID == n.id {
			return
		}
	}
	entry := scrollFlashUndo{
		nodeID:          n.id,
		flashPending:    sc.flashPending,
		flashAcceptedAt: sc.flashAcceptedAt,
	}
	if u.flashLen < len(u.flashBuf) {
		u.flashBuf[u.flashLen] = entry
		u.flashLen++
		return
	}
	u.flashExt = append(u.flashExt, entry)
}

type executedExplicitScroll struct {
	isIntoView       bool
	hasTargetIndex   bool
	targetIndex      int
	ctrl             *ScrollController
	containerID      NodeID
	targetRef        *Ref
	targetNodeID     NodeID
	suppressFocusSeq uint64
	membersBuf       [4]NodeID
	membersExtra     []NodeID
}

func (st *presentRestartState) recordScrollOffsetAndPinUndo(n *RenderNode, prev Point) {
	if st == nil || n == nil || !n.id.Valid() {
		return
	}
	u := &st.scrollUndo
	for i := range u.offsetsLen {
		if u.offsetsBuf[i].nodeID == n.id {
			return
		}
	}
	for i := range u.offsetsExt {
		if u.offsetsExt[i].nodeID == n.id {
			return
		}
	}
	entry := scrollOffsetUndo{nodeID: n.id, offset: prev}
	if vc := n.virtualCold(); vc != nil {
		entry.hasPrevPinnedTarget = true
		entry.prevPinnedTargetIdx = vc.pinnedTargetIdx
	}
	if u.offsetsLen < len(u.offsetsBuf) {
		u.offsetsBuf[u.offsetsLen] = entry
		u.offsetsLen++
		return
	}
	u.offsetsExt = append(u.offsetsExt, entry)
}

func (st *presentRestartState) recordScrollSettlementUndo(win *Window, slotIdx int) {
	if st == nil || win == nil || slotIdx < 0 || slotIdx >= len(win.scroll.pendingSettlements) {
		return
	}
	u := &st.scrollUndo
	for i := range u.slotsLen {
		if u.slotsBuf[i].slotIdx == slotIdx {
			return
		}
	}
	for i := range u.slotsExt {
		if u.slotsExt[i].slotIdx == slotIdx {
			return
		}
	}
	s := &win.scroll.pendingSettlements[slotIdx]
	entry := scrollSettlementUndo{
		slotIdx:        slotIdx,
		hasTargetIndex: s.hasTargetIndex,
		targetIndex:    s.targetIndex,
		containerID:    s.containerID,
		targetNodeID:   s.targetNodeID,
		outcome:        s.outcome,
		membersBuf:     s.membersBuf,
	}
	if len(s.membersExtra) > 0 {
		entry.membersExtra = slices.Clone(s.membersExtra)
	}
	if u.slotsLen < len(u.slotsBuf) {
		u.slotsBuf[u.slotsLen] = entry
		u.slotsLen++
		return
	}
	u.slotsExt = append(u.slotsExt, entry)
}

func (st *presentRestartState) allocExecutedExplicitScroll(cmd scrollCommand) *executedExplicitScroll {
	entry := executedExplicitScroll{
		isIntoView:       cmd.kind == scrollCmdIntoView,
		ctrl:             cmd.ctrl,
		targetRef:        cmd.targetRef,
		targetNodeID:     cmd.targetNodeID,
		suppressFocusSeq: cmd.suppressFocusSeq,
	}
	if st.explicitLen < len(st.explicitBuf) {
		idx := st.explicitLen
		st.explicitBuf[idx] = entry
		st.explicitLen++
		return &st.explicitBuf[idx]
	}
	st.explicitExtra = append(st.explicitExtra, entry)
	return &st.explicitExtra[len(st.explicitExtra)-1]
}

// rollbackScrollFrameMutations restores scroll offsets and pendingSettlement slots
// mutated during an aborted frame while leaving win.scroll.commands intact for replay.
func (p *framePipeline) rollbackScrollFrameMutations(st *presentRestartState, skipOffsets []NodeID) {
	if p == nil || p.verifyOnly || p.win == nil || st == nil {
		return
	}
	u := &st.scrollUndo
	restoreSlot := func(s scrollSettlementUndo) {
		if s.slotIdx < 0 || s.slotIdx >= len(p.win.scroll.pendingSettlements) {
			return
		}
		dst := &p.win.scroll.pendingSettlements[s.slotIdx]
		dst.hasTargetIndex = s.hasTargetIndex
		dst.targetIndex = s.targetIndex
		dst.containerID = s.containerID
		dst.targetNodeID = s.targetNodeID
		dst.outcome = s.outcome
		dst.membersBuf = s.membersBuf
		dst.membersExtra = s.membersExtra
	}
	for i := range u.slotsLen {
		restoreSlot(u.slotsBuf[i])
	}
	for i := range u.slotsExt {
		restoreSlot(u.slotsExt[i])
	}
	if u.hasPendingFlashLen && u.pendingFlashLen <= len(p.scrollbar.pendingFlashScrollIDs) {
		p.scrollbar.pendingFlashScrollIDs = p.scrollbar.pendingFlashScrollIDs[:u.pendingFlashLen]
	}
	if p.tree == nil {
		return
	}
	restoreFlash := func(f scrollFlashUndo) {
		n := p.tree.arena.resolve(f.nodeID)
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if sc := n.scrollCold(); sc != nil {
			sc.flashPending = f.flashPending
			sc.flashAcceptedAt = f.flashAcceptedAt
		}
	}
	for i := range u.flashLen {
		restoreFlash(u.flashBuf[i])
	}
	for i := range u.flashExt {
		restoreFlash(u.flashExt[i])
	}
	for i := range u.offsetsLen {
		p.restoreScrollOffsetUndo(u.offsetsBuf[i], skipOffsets)
	}
	for i := range u.offsetsExt {
		p.restoreScrollOffsetUndo(u.offsetsExt[i], skipOffsets)
	}
}

func (p *framePipeline) undoScrollOffsetAndPinForNode(st *presentRestartState, id NodeID) {
	if p == nil || st == nil || !id.Valid() {
		return
	}
	u := &st.scrollUndo
	for i := range u.offsetsLen {
		if u.offsetsBuf[i].nodeID == id {
			p.restoreScrollOffsetUndo(u.offsetsBuf[i], nil)
			return
		}
	}
	for i := range u.offsetsExt {
		if u.offsetsExt[i].nodeID == id {
			p.restoreScrollOffsetUndo(u.offsetsExt[i], nil)
			return
		}
	}
}

func (p *framePipeline) restoreScrollOffsetUndo(o scrollOffsetUndo, skipOffsets []NodeID) {
	n := p.tree.arena.resolve(o.nodeID)
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	pinRestored := false
	if o.hasPrevPinnedTarget {
		if vc := n.virtualCold(); vc != nil && vc.pinnedTargetIdx != o.prevPinnedTargetIdx {
			vc.pinnedTargetIdx = o.prevPinnedTargetIdx
			pinRestored = true
		}
	}
	if slices.Contains(skipOffsets, o.nodeID) || n.flags&flagScrollable == 0 {
		if pinRestored {
			p.tree.markDirty(n, dirtyPostLayout)
		}
		return
	}
	sc := n.scrollCold()
	if sc == nil {
		if pinRestored {
			p.tree.markDirty(n, dirtyPostLayout)
		}
		return
	}
	restored := clampScrollPoint(o.offset, sc.min, sc.max)
	if !sc.canScrollX {
		restored.X = 0
	}
	if !sc.canScrollY {
		restored.Y = 0
	}
	if sc.offset == restored {
		if pinRestored {
			p.tree.markDirty(n, dirtyPostLayout)
		}
		return
	}
	sc.offset = restored
	p.tree.markScrollOffsetDirty(n)
}

type scrollWindowState struct {
	commands            []scrollCommand
	pendingSettlements  []pendingSettlement
	nextSettlementSeq   uint64
	offsetsDirty        bool
	autoHideTracked     []NodeID
	hover               scrollbarHoverState
	drag                scrollbarDragState
	preInterruptTarget  NodeID
	pendingReleaseNodes []NodeID
}

func (w *Window) hasPendingScrollWork() bool {
	if w == nil || w.closed {
		return false
	}
	if w.scroll.offsetsDirty || len(w.scroll.commands) > 0 {
		return true
	}
	return len(w.scroll.pendingSettlements) > 0
}

func (w *Window) hasPendingLogicalScrollWork() bool {
	if w == nil || w.closed {
		return false
	}
	if w.scroll.offsetsDirty {
		return true
	}
	for _, cmd := range w.scroll.commands {
		if cmd.kind != 0 && cmd.kind != scrollCmdFlash {
			return true
		}
	}
	return false
}

func isLiveIntoViewGeom(geom *RenderNode) bool {
	return geom != nil && !geom.isOverlayHost() && geom.flags&(flagDead|flagHidden) == 0
}

func (w *Window) scrollCmdAffectsContainer(t *treeStore, cmd scrollCommand, containerID NodeID) bool {
	if t == nil || !containerID.Valid() || cmd.kind == 0 || cmd.kind == scrollCmdFlash {
		return false
	}
	if cmd.kind == scrollCmdRevealEditableCaret {
		return cmd.targetNodeID == containerID
	}
	if isIntoViewCmdKind(cmd.kind) {
		var raw *RenderNode
		if cmd.targetRef != nil {
			if cmd.targetRef.ownerTree == t {
				raw = t.arena.resolve(cmd.targetRef.boundNode)
			}
		} else {
			raw = t.arena.resolve(cmd.targetNodeID)
		}
		geom := eventGeometryNode(raw)
		if !isLiveIntoViewGeom(geom) {
			return false
		}
		for cur := geom.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
			if cur.flags&flagScrollable != 0 && cur.id == containerID {
				return true
			}
		}
		return false
	}
	return cmd.ctrl != nil && cmd.ctrl.ownerTree == t && cmd.ctrl.boundNode == containerID
}

// interruptScrollForNode tombstones pending bound scroll commands targeting containerID
// (or scrolling it as an ancestor of an into-view target), settling their callbacks false
// while leaving FlashScrollbars untouched.
func (w *Window) interruptScrollForNode(t *treeStore, containerID NodeID) {
	if w == nil || w.closed || t == nil || !containerID.Valid() || len(w.scroll.commands) == 0 {
		return
	}
	interrupted := false
	for i := range w.scroll.commands {
		cmd := w.scroll.commands[i]
		if !w.scrollCmdAffectsContainer(t, cmd, containerID) {
			continue
		}
		w.scroll.commands[i].kind = 0
		interrupted = true
		if !cmd.hasCallback {
			continue
		}
		if idx := w.findPendingSettlementIdx(cmd.seq); idx >= 0 && w.scroll.pendingSettlements[idx].outcome == settlementPending {
			w.scroll.pendingSettlements[idx].outcome = settlementFalse
		}
	}
	if interrupted {
		w.wakeIfNeedsNextFrame()
	}
}

func resolveScrollWriteWindow(cx *Cx, op string) *Window {
	if cx == nil {
		return nil
	}
	if cx.app == nil {
		return nil
	}
	var p *framePipeline
	if cx.win != nil {
		p = cx.win.pipeline
	}
	checkWindowStateWriteAllowed(cx.app, p, op)
	if cx.win == nil {
		cx.app.recordAppError(errors.Join(errNoWindowForScroll, errors.New(op)))
		return nil
	}
	if cx.win.closed {
		return nil
	}
	return cx.win
}

func (w *Window) captureFocusSuppressSeq() uint64 {
	if w.focus.pending.kind == focusIntentNone {
		return 0
	}
	return w.focus.pendingSeq
}

func (w *Window) findPendingSettlementIdx(seq uint64) int {
	if seq == 0 {
		return -1
	}
	for i := range w.scroll.pendingSettlements {
		if w.scroll.pendingSettlements[i].seq == seq {
			return i
		}
	}
	return -1
}

func sameIntoViewTarget(sTarget NodeID, sRef *Ref, target NodeID, ref *Ref) bool {
	if ref != nil && sRef == ref {
		return true
	}
	return target.Valid() && sTarget == target
}

func (w *Window) reserveFailedSettlement(ctrl *ScrollController, isIntoView bool, target NodeID, ref *Ref, opts ScrollOptions) {
	w.scroll.nextSettlementSeq++
	if opts.OnSettled != nil {
		w.scroll.pendingSettlements = append(w.scroll.pendingSettlements, pendingSettlement{
			seq:          w.scroll.nextSettlementSeq,
			isIntoView:   isIntoView,
			ctrl:         ctrl,
			targetNodeID: target,
			targetRef:    ref,
			outcome:      settlementFalse,
			onSettled:    opts.OnSettled,
		})
	}
	w.wakeIfNeedsNextFrame()
}

func (c *ScrollController) enqueueCmd(cx *Cx, cmd scrollCommand, opts ScrollOptions, op string) {
	w := resolveScrollWriteWindow(cx, op)
	if w == nil {
		return
	}
	// Allow unbound controllers (ownerTree == nil) to resolve in the upcoming frame
	// so same-frame mount + Scroll* matches Ref.Focus (D054). Tree validation,
	// supersession, and focus suppression all happen once against the live frame tree.
	if c == nil || (c.ownerTree != nil && c.ownerTree != w.pipeline.tree) {
		w.reserveFailedSettlement(c, false, cmd.targetNodeID, nil, opts)
		return
	}
	w.scroll.nextSettlementSeq++
	seq := w.scroll.nextSettlementSeq
	hasCB := opts.OnSettled != nil
	if hasCB {
		w.scroll.pendingSettlements = append(w.scroll.pendingSettlements, pendingSettlement{
			seq:          seq,
			ctrl:         c,
			targetNodeID: cmd.targetNodeID,
			outcome:      settlementPending,
			onSettled:    opts.OnSettled,
		})
	}
	cmd.seq = seq
	cmd.suppressFocusSeq = w.captureFocusSuppressSeq()
	cmd.ctrl = c
	cmd.hasCallback = hasCB
	w.scroll.commands = append(w.scroll.commands, cmd)
	w.wakeIfNeedsNextFrame()
}

func (w *Window) enqueueScrollIntoView(target NodeID, opts ScrollOptions) {
	if !target.Valid() {
		w.reserveFailedSettlement(nil, true, target, nil, opts)
		return
	}
	w.scroll.nextSettlementSeq++
	seq := w.scroll.nextSettlementSeq
	hasCB := opts.OnSettled != nil
	if hasCB {
		w.scroll.pendingSettlements = append(w.scroll.pendingSettlements, pendingSettlement{
			seq:          seq,
			isIntoView:   true,
			targetNodeID: target,
			outcome:      settlementPending,
			onSettled:    opts.OnSettled,
		})
	}
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:             scrollCmdIntoView,
		seq:              seq,
		suppressFocusSeq: w.captureFocusSuppressSeq(),
		targetNodeID:     target,
		hasCallback:      hasCB,
	})
	w.wakeIfNeedsNextFrame()
}

func (w *Window) enqueueScrollIntoViewRef(r *Ref, opts ScrollOptions) {
	if r == nil || (r.ownerTree != nil && r.ownerTree != w.pipeline.tree) {
		w.reserveFailedSettlement(nil, true, 0, r, opts)
		return
	}
	var bound NodeID
	if r.ownerTree == w.pipeline.tree {
		bound = r.boundNode
	}
	w.scroll.nextSettlementSeq++
	seq := w.scroll.nextSettlementSeq
	hasCB := opts.OnSettled != nil
	if hasCB {
		w.scroll.pendingSettlements = append(w.scroll.pendingSettlements, pendingSettlement{
			seq:          seq,
			isIntoView:   true,
			targetNodeID: bound,
			targetRef:    r,
			outcome:      settlementPending,
			onSettled:    opts.OnSettled,
		})
	}
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:             scrollCmdIntoView,
		seq:              seq,
		suppressFocusSeq: w.captureFocusSuppressSeq(),
		targetNodeID:     bound,
		targetRef:        r,
		hasCallback:      hasCB,
	})
	w.wakeIfNeedsNextFrame()
}

// enqueueRevealFocus enqueues an implicit focus reveal without reserving a
// settlement slot or setting hadExplicitScroll.
func (w *Window) enqueueRevealFocus(target NodeID) {
	if w == nil || w.closed || !target.Valid() {
		return
	}
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:         scrollCmdRevealFocus,
		targetNodeID: target,
	})
	w.wakeIfNeedsNextFrame()
}

func (w *Window) enqueueRevealTextSelectionFocusRect(nodeID NodeID, offset int, affinity text.Affinity, softLineEnd bool) {
	if w == nil || w.closed || !nodeID.Valid() {
		return
	}
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:                  scrollCmdRevealFocus,
		targetNodeID:          nodeID,
		hasTargetTextOffset:   true,
		targetTextOffset:      offset,
		targetTextAffinity:    affinity,
		targetTextSoftLineEnd: softLineEnd,
	})
	w.wakeIfNeedsNextFrame()
}

// enqueueRevealEditableCaret queues a post-layout caret reveal for target
// without reserving a settlement slot or setting hadExplicitScroll.
func (w *Window) enqueueRevealEditableCaret(target NodeID) {
	if w == nil || w.closed || !target.Valid() {
		return
	}
	w.scroll.commands = append(w.scroll.commands, scrollCommand{
		kind:         scrollCmdRevealEditableCaret,
		targetNodeID: target,
	})
	w.wakeIfNeedsNextFrame()
}

// cancelPendingEditableReveal tombstones queued caret reveal commands for
// target in place so rawCount stays aligned with the frozen batch prefix.
func (w *Window) cancelPendingEditableReveal(target NodeID) {
	if w == nil || !target.Valid() {
		return
	}
	for i := range w.scroll.commands {
		c := &w.scroll.commands[i]
		if c.kind == scrollCmdRevealEditableCaret && c.targetNodeID == target {
			c.kind = 0
		}
	}
}

type editableRevealRoundTx struct {
	touched []int              // batch indices marked consumed by L582 processEditableCaretReveals in this round
	offsets []scrollOffsetUndo // pre-L582 offsets mutated by executeEditableCaretReveal in this round
}

func (tx *editableRevealRoundTx) reset() {
	tx.touched = tx.touched[:0]
	tx.offsets = tx.offsets[:0]
}

type scrollCmdBatch struct {
	cmds          []scrollCommand
	consumed      []bool
	droppedReveal []bool
	cutoff        uint64
	rawCount      int
}

func (b *scrollCmdBatch) markDroppedReveal(idx int) {
	if len(b.droppedReveal) < len(b.cmds) {
		b.droppedReveal = make([]bool, len(b.cmds))
	}
	b.droppedReveal[idx] = true
}

func (b *scrollCmdBatch) empty() bool {
	return b == nil || len(b.cmds) == 0
}

func (b *scrollCmdBatch) hasUnconsumed() bool {
	if b == nil || len(b.cmds) == 0 {
		return false
	}
	for i := range b.cmds {
		if !b.consumed[i] && b.cmds[i].kind != 0 && b.cmds[i].kind != scrollCmdRevealEditableCaret {
			return true
		}
	}
	return false
}

func (b *scrollCmdBatch) cloneForOracle() scrollCmdBatch {
	if len(b.cmds) == 0 {
		return scrollCmdBatch{}
	}
	return scrollCmdBatch{
		cmds:     slices.Clone(b.cmds),
		consumed: make([]bool, len(b.cmds)),
		cutoff:   b.cutoff,
		rawCount: b.rawCount,
	}
}

type scrollConsumedOwner struct {
	svNodeID NodeID
	slotIdx  int
}

func (st *presentRestartState) demoteConsumedSlot(win *Window, prev int) {
	if prev >= 0 && win != nil && prev < len(win.scroll.pendingSettlements) {
		if win.scroll.pendingSettlements[prev].outcome == settlementTrue {
			st.recordScrollSettlementUndo(win, prev)
			win.scroll.pendingSettlements[prev].outcome = settlementFalse
		}
	}
}

func (st *presentRestartState) recordConsumedScrollOwner(svNodeID NodeID, slotIdx int, win *Window) {
	if !svNodeID.Valid() {
		return
	}
	for i := range st.consumedOwnersLen {
		if st.consumedOwnersBuf[i].svNodeID == svNodeID {
			st.demoteConsumedSlot(win, st.consumedOwnersBuf[i].slotIdx)
			st.consumedOwnersBuf[i].slotIdx = slotIdx
			return
		}
	}
	for i := range st.consumedOwnersExtra {
		if st.consumedOwnersExtra[i].svNodeID == svNodeID {
			st.demoteConsumedSlot(win, st.consumedOwnersExtra[i].slotIdx)
			st.consumedOwnersExtra[i].slotIdx = slotIdx
			return
		}
	}
	entry := scrollConsumedOwner{svNodeID: svNodeID, slotIdx: slotIdx}
	if st.consumedOwnersLen < len(st.consumedOwnersBuf) {
		st.consumedOwnersBuf[st.consumedOwnersLen] = entry
		st.consumedOwnersLen++
		return
	}
	st.consumedOwnersExtra = append(st.consumedOwnersExtra, entry)
}

func (p *framePipeline) freezeScrollBatchForFrame(st *presentRestartState) {
	if p.verifyOnly {
		return
	}
	if p.win == nil {
		st.scrollBatch = scrollCmdBatch{}
		return
	}
	st.frameCutoffSeq = p.win.scroll.nextSettlementSeq
	raw := p.win.scroll.commands
	if len(raw) == 0 {
		st.scrollBatch = scrollCmdBatch{}
		return
	}
	var cmds []scrollCommand
	for _, cmd := range raw {
		if cmd.kind != 0 {
			cmds = append(cmds, cmd)
		}
	}
	st.scrollBatch = scrollCmdBatch{
		cmds:     cmds,
		consumed: make([]bool, len(cmds)),
		cutoff:   st.frameCutoffSeq,
		rawCount: len(raw),
	}
}

func (p *framePipeline) resolveScrollCmdNode(id NodeID) *RenderNode {
	if !id.Valid() || p.tree == nil {
		return nil
	}
	if p.tree.arena.isVerifyArena {
		rid, ok := p.tree.verifyMainToRef[id]
		if !ok {
			return nil
		}
		id = rid
	}
	return p.tree.arena.resolve(id)
}

func (p *framePipeline) resolveScrollCmdTarget(cmd scrollCommand) *RenderNode {
	if cmd.targetRef != nil {
		return p.frameRefNode(cmd.targetRef)
	}
	return p.resolveScrollCmdNode(cmd.targetNodeID)
}

type resolvedScrollCmd struct {
	cmd         scrollCommand
	batchIdx    int
	slotIdx     int
	node        *RenderNode
	target      *RenderNode
	toIndexPos  Point
	toIndexBase Point
	toIndexZero bool
}

func isIntoViewCmdKind(k scrollCommandKind) bool {
	return k == scrollCmdIntoView || k == scrollCmdRevealFocus
}

func isGeometryScrollCmdKind(k scrollCommandKind) bool {
	return isIntoViewCmdKind(k) || k == scrollCmdToNode
}

// hasPullableScrollCmd reports whether n has at least one unconsumed controller
// command eligible for pull-on-visit during DFS (D4724 #4): completely
// independent of dirty flags, requiring no unconsumed geometry command ahead
// of n's controller command and no pending geometry command targeting n itself.
func (p *framePipeline) hasPullableScrollCmd(st *presentRestartState, n *RenderNode) bool {
	if st == nil || st.scrollBatch.empty() || n == nil || n.flags&flagDead != 0 {
		return false
	}
	hasCtrl := false
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret || cmd.kind == scrollCmdFlash {
			continue
		}
		if isGeometryScrollCmdKind(cmd.kind) {
			if !hasCtrl {
				return false
			}
			if cmd.kind == scrollCmdToNode {
				if p.frameScrollNode(cmd.ctrl) == n || isSameLayerScrollDescendant(n, p.resolveScrollCmdNode(cmd.targetNodeID)) {
					return false
				}
			} else if cmd.targetRef != nil {
				if isSameLayerScrollDescendant(n, p.frameRefNodeWithin(n, cmd.targetRef)) {
					return false
				}
			} else if isSameLayerScrollDescendant(n, p.resolveScrollCmdNode(cmd.targetNodeID)) {
				return false
			}
			continue
		}
		if p.frameScrollNode(cmd.ctrl) == n {
			hasCtrl = true
		}
	}
	return hasCtrl
}

type scrollRoute uint8

const (
	scrollRouteUnresolved scrollRoute = iota
	scrollRouteOtherLayer
	scrollRouteTruncated
	scrollRouteExecutable
)

// routeScrollCmd classifies cmd for one layer. The FIFO drain and the
// command-round limit share it, so both always agree on what is executable.
func (p *framePipeline) routeScrollCmd(st *presentRestartState, cmd scrollCommand, layerID NodeID) (*RenderNode, scrollRoute) {
	if cmd.kind == 0 || cmd.kind == scrollCmdRevealEditableCaret {
		return nil, scrollRouteUnresolved
	}
	var n *RenderNode
	if isIntoViewCmdKind(cmd.kind) {
		n = p.resolveScrollCmdTarget(cmd)
	} else {
		n = p.frameScrollNode(cmd.ctrl)
	}
	switch {
	case n == nil:
		return nil, scrollRouteUnresolved
	case enclosingOverlayID(n) != layerID:
		return n, scrollRouteOtherLayer
	case isTruncatedVirtualScrollCmd(st, n, cmd.kind):
		return n, scrollRouteTruncated
	default:
		return n, scrollRouteExecutable
	}
}

func computeVirtualScrollToIndexPhysicalOffset(
	vc *virtualScrollCold,
	sc *scrollCold,
	proj *virtualProjectedMetrics,
	baseOffset Point,
	index int,
) (Point, bool, bool) {
	if vc == nil || sc == nil || proj == nil {
		return Point{}, false, false
	}
	logicalOff := logicalScrollOffset(baseOffset, sc.canScrollX, sc.canScrollY, proj.rtlHoriz)
	targetLogical, isZeroExtent, ok := computeVirtualScrollToIndexOffset64(
		vc,
		proj.extentsPtr,
		logicalOff,
		proj.maxLogical,
		proj.vpMain,
		proj.placed.padMainStart,
		proj.originMain,
		proj.rtlHoriz,
		index,
	)
	if !ok {
		return Point{}, false, false
	}
	phys, ok := physicalScrollOffset(targetLogical, sc.canScrollX, sc.canScrollY, proj.rtlHoriz)
	if !ok {
		return Point{}, false, false
	}
	return clampScrollPoint(phys, proj.min, proj.max), isZeroExtent, true
}

func (p *framePipeline) validateScrollToIndexCmd(
	cmd scrollCommand,
	domNode *RenderNode,
	proj *virtualProjectedMetrics,
) (Point, bool, bool) {
	if domNode.kind != kindVirtualScroll {
		p.reportOverlayError(errScrollToIndexUnsupported)
		return Point{}, false, false
	}
	if domNode.flags&(flagDead|flagHidden) != 0 || domNode.flags&flagScrollable == 0 {
		return Point{}, false, false
	}
	sc := domNode.scrollCold()
	vc := domNode.virtualCold()
	if sc == nil || vc == nil || proj == nil || proj.val.blockingErr != nil || proj.placed.hostHidden {
		return Point{}, false, false
	}
	return computeVirtualScrollToIndexPhysicalOffset(vc, sc, proj, proj.projOffset, cmd.index)
}

func (p *framePipeline) validateScrollCmd(
	cmd scrollCommand,
	domNode *RenderNode,
	proj *virtualProjectedMetrics,
) (entry resolvedScrollCmd, ok bool) {
	if isIntoViewCmdKind(cmd.kind) {
		geom := eventGeometryNode(domNode)
		if geom == nil || geom.isOverlayHost() || geom.flags&(flagDead|flagHidden) != 0 {
			return resolvedScrollCmd{}, false
		}
		return resolvedScrollCmd{cmd: cmd, node: geom}, true
	}
	if domNode == nil || domNode.flags&flagDead != 0 {
		return resolvedScrollCmd{}, false
	}
	if cmd.kind == scrollCmdToNode {
		rawTarget := p.resolveScrollCmdNode(cmd.targetNodeID)
		targetGeom, same := isSameLayerScrollTarget(domNode, rawTarget)
		if !same {
			return resolvedScrollCmd{}, false
		}
		return resolvedScrollCmd{cmd: cmd, node: domNode, target: targetGeom}, true
	}
	if cmd.kind == scrollCmdToIndex {
		phys, isZero, valid := p.validateScrollToIndexCmd(cmd, domNode, proj)
		if !valid {
			return resolvedScrollCmd{}, false
		}
		return resolvedScrollCmd{cmd: cmd, node: domNode, toIndexPos: phys, toIndexBase: proj.projOffset, toIndexZero: isZero}, true
	}
	return resolvedScrollCmd{cmd: cmd, node: domNode}, true
}

func (p *framePipeline) supersedeScrollSurvivor(st *presentRestartState, survivors []resolvedScrollCmd, next resolvedScrollCmd) {
	if next.cmd.kind == scrollCmdRevealFocus || next.cmd.kind == scrollCmdFlash {
		return
	}
	nextIsIntoView := next.cmd.kind == scrollCmdIntoView
	for i := range survivors {
		prev := &survivors[i]
		if prev.cmd.kind == 0 || prev.cmd.kind == scrollCmdRevealFocus || prev.cmd.kind == scrollCmdFlash {
			continue
		}
		prevIsIntoView := prev.cmd.kind == scrollCmdIntoView
		if nextIsIntoView != prevIsIntoView {
			continue
		}
		var dup bool
		if nextIsIntoView {
			dup = sameIntoViewTarget(prev.node.id, prev.cmd.targetRef, next.node.id, next.cmd.targetRef)
		} else {
			dup = prev.cmd.ctrl == next.cmd.ctrl || prev.node.id == next.node.id
		}
		if dup {
			p.setSettlementOutcome(st, prev.slotIdx, settlementFalse)
			prev.cmd.kind = 0
		}
	}
}

type fifoProjCache struct {
	buf   [4]virtualProjectedMetrics
	count int
	extra []virtualProjectedMetrics
}

func (c *fifoProjCache) releaseAll() {
	for i := range c.count {
		c.buf[i].releaseOwnedExtents()
	}
	for i := range c.extra {
		c.extra[i].releaseOwnedExtents()
	}
}

func (c *fifoProjCache) find(id NodeID) *virtualProjectedMetrics {
	for i := range c.count {
		if c.buf[i].node != nil && c.buf[i].node.id == id {
			if c.buf[i].ownsProjectedExtents {
				c.buf[i].extentsPtr = &c.buf[i].projectedExtents
			}
			return &c.buf[i]
		}
	}
	for i := range c.extra {
		if c.extra[i].node != nil && c.extra[i].node.id == id {
			if c.extra[i].ownsProjectedExtents {
				c.extra[i].extentsPtr = &c.extra[i].projectedExtents
			}
			return &c.extra[i]
		}
	}
	return nil
}

func (c *fifoProjCache) add(proj virtualProjectedMetrics) *virtualProjectedMetrics {
	if c.count < len(c.buf) {
		idx := c.count
		c.buf[idx] = proj
		c.count++
		if c.buf[idx].ownsProjectedExtents {
			c.buf[idx].extentsPtr = &c.buf[idx].projectedExtents
		}
		return &c.buf[idx]
	}
	c.extra = append(c.extra, proj)
	p := &c.extra[len(c.extra)-1]
	if p.ownsProjectedExtents {
		p.extentsPtr = &p.projectedExtents
	}
	return p
}

func (p *framePipeline) projectVirtualScrollForFIFO(n *RenderNode, scale float32, out *virtualProjectedMetrics) bool {
	var caught any
	func() {
		tok, entered := enterBuildPhaseIfLive(p.tree.app, "VirtualScroll.PhaseA")
		completed := false
		defer func() {
			if entered {
				tok.leave(completed)
			}
			if r := recover(); r != nil {
				caught = r
			}
		}()
		p.projectVirtualScrollMetrics(n, scale, out)
		completed = true
	}()
	if caught != nil {
		out.releaseOwnedExtents()
		if isUncatchablePanic(caught) {
			panic(caught)
		}
		return false
	}
	return true
}

func virtualScrollNestDepth(n *RenderNode) int {
	depth := 0
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.kind == kindVirtualScroll {
			depth++
		}
	}
	return depth
}

func isTruncatedVirtualScrollCmd(st *presentRestartState, domNode *RenderNode, kind scrollCommandKind) bool {
	if kind == scrollCmdFlash || isIntoViewCmdKind(kind) || domNode.kind != kindVirtualScroll {
		return false
	}
	if virtualScrollNestDepth(domNode) >= maxVirtualScrollNestDepth {
		return true
	}
	if st.truncatedVSIDs == nil {
		return false
	}
	_, truncated := st.truncatedVSIDs[domNode.id]
	return truncated
}

func (p *framePipeline) resolveFIFOScrollToIndexProj(
	st *presentRestartState,
	domNode *RenderNode,
	scale float32,
	cache *fifoProjCache,
	skipped *map[NodeID]struct{},
) (proj *virtualProjectedMetrics, skip bool, needNextDFS bool) {
	if st.truncatedVSIDs != nil {
		if _, truncated := st.truncatedVSIDs[domNode.id]; truncated {
			return nil, true, false
		}
	}
	if virtualScrollNestDepth(domNode) >= maxVirtualScrollNestDepth {
		return nil, true, false
	}
	if cached := cache.find(domNode.id); cached != nil {
		return cached, false, false
	}
	var fresh virtualProjectedMetrics
	if !p.projectVirtualScrollForFIFO(domNode, scale, &fresh) {
		if *skipped == nil {
			*skipped = make(map[NodeID]struct{}, 2)
		}
		(*skipped)[domNode.id] = struct{}{}
		markPostLayoutSubDirtyPath(domNode, nil)
		return nil, true, true
	}
	return cache.add(fresh), false, false
}

func (p *framePipeline) supersedeEarlierEditableReveals(st *presentRestartState, beforeIdx int, targetNode *RenderNode) {
	for j := range beforeIdx {
		if st.scrollBatch.consumed[j] {
			continue
		}
		cmd := st.scrollBatch.cmds[j]
		if cmd.kind != scrollCmdRevealEditableCaret {
			continue
		}
		if p.resolveScrollCmdNode(cmd.targetNodeID) == targetNode {
			st.scrollBatch.consumed[j] = true
			st.scrollBatch.markDroppedReveal(j)
		}
	}
}

func (p *framePipeline) processScrollCommandsForDomain(
	st *presentRestartState,
	domainOverlayID NodeID,
	pull *virtualProjectedMetrics,
) (cmdProgressed bool) {
	if st == nil || st.scrollBatch.empty() {
		return false
	}
	var fifoProjs fifoProjCache
	defer fifoProjs.releaseAll()
	var skippedNodes map[NodeID]struct{}
	scale := normalizeScale(p.tree.presentedScale)

	// Step 1: validate every eligible command against the live frame tree and
	// apply same-source supersession only among valid survivors.
	var buf [8]resolvedScrollCmd
	survivors := buf[:0]
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		cmd := st.scrollBatch.cmds[i]
		domNode, route := p.routeScrollCmd(st, cmd, domainOverlayID)
		if pull != nil {
			if domNode != pull.node || cmd.kind == scrollCmdFlash || isGeometryScrollCmdKind(cmd.kind) {
				continue
			}
			st.scrollBatch.consumed[i] = true
			slotIdx := p.scrollSettlementSlot(cmd)
			entry, ok := p.validateScrollCmd(cmd, pull.node, pull)
			if !ok || scrollResolvedCmdBlockedByScrollbarTakeover(p.activeScrollbarDrag(), p.activePreInterruptTarget(), cmd, entry.node) {
				p.setSettlementOutcome(st, slotIdx, settlementFalse)
				continue
			}
			entry.batchIdx = i
			entry.slotIdx = slotIdx
			p.supersedeScrollSurvivor(st, survivors, entry)
			survivors = append(survivors, entry)
			continue
		}
		if route != scrollRouteExecutable {
			continue
		}
		if skippedNodes != nil && cmd.kind != scrollCmdFlash && !isIntoViewCmdKind(cmd.kind) {
			if _, skip := skippedNodes[domNode.id]; skip {
				continue
			}
		}
		var cmdProj *virtualProjectedMetrics
		if cmd.kind == scrollCmdToIndex && domNode.kind == kindVirtualScroll {
			var skip, needDFS bool
			cmdProj, skip, needDFS = p.resolveFIFOScrollToIndexProj(st, domNode, scale, &fifoProjs, &skippedNodes)
			if needDFS {
				cmdProgressed = true
			}
			if skip {
				continue
			}
		}
		st.scrollBatch.consumed[i] = true
		slotIdx := p.scrollSettlementSlot(cmd)
		entry, ok := p.validateScrollCmd(cmd, domNode, cmdProj)
		if !ok || scrollResolvedCmdBlockedByScrollbarTakeover(p.activeScrollbarDrag(), p.activePreInterruptTarget(), cmd, entry.node) {
			p.setSettlementOutcome(st, slotIdx, settlementFalse)
			continue
		}
		entry.batchIdx = i
		entry.slotIdx = slotIdx
		p.supersedeScrollSurvivor(st, survivors, entry)
		survivors = append(survivors, entry)
	}
	// Step 2: execute surviving valid commands in original FIFO order.
	for i := range survivors {
		entry := survivors[i]
		if entry.cmd.kind == 0 {
			continue
		}
		if entry.cmd.kind == scrollCmdFlash {
			p.executeFlashScrollbarsCommand(st, entry.cmd, entry.node)
			continue
		}
		var rec *executedExplicitScroll
		if !p.verifyOnly && p.win != nil && entry.cmd.kind != scrollCmdRevealFocus {
			rec = st.allocExecutedExplicitScroll(entry.cmd)
		}
		if isIntoViewCmdKind(entry.cmd.kind) {
			if p.executeIntoViewCommand(st, rec, entry.cmd, entry.node, entry.slotIdx, &fifoProjs) {
				cmdProgressed = true
			}
			continue
		}
		p.supersedeEarlierEditableReveals(st, entry.batchIdx, entry.node)
		execProj := pull
		if execProj == nil && entry.cmd.kind == scrollCmdToIndex {
			execProj = fifoProjs.find(entry.node.id)
		}
		if p.executeControllerCommand(st, rec, entry, execProj) {
			cmdProgressed = true
		}
	}
	return cmdProgressed
}

func (p *framePipeline) hasLaterPendingEditableReveal(b *scrollCmdBatch, afterIdx int, target *RenderNode) bool {
	for k := afterIdx + 1; k < len(b.cmds); k++ {
		if !b.consumed[k] && b.cmds[k].kind == scrollCmdRevealEditableCaret && p.resolveScrollCmdNode(b.cmds[k].targetNodeID) == target {
			return true
		}
	}
	return false
}

func (p *framePipeline) predictSettledFocus(root *RenderNode, st *presentRestartState) NodeID {
	w := p.win
	var stackBuf [maxActiveOverlays]overlayFocusEntry
	workStack := append(stackBuf[:0], w.focus.overlayStack...)
	_, curFocus, _, _, _ := w.computeFocusSettlement(p.tree, root, w.focus.pending, workStack, p.frameRefID, true)
	return curFocus
}

func (p *framePipeline) settleOverlayEditableReveal(st *presentRestartState, n *RenderNode) bool {
	ovNode := enclosingOverlay(n)
	if ovNode == nil || ovNode.overlayCold() == nil {
		return false
	}
	ov := ovNode.overlayCold()
	p.summarizeOverlayLayer(ovNode, st.baseTheme, Rect{Width: st.width, Height: st.height}, false)
	if ov.ovDirty&ovDirtyPaint != 0 {
		p.render.visualStale = true
	}
	keepDirty := ovDirtySemantics | ovDirtySubPaint
	if overlayHasPendingPostLayout(ovNode) {
		keepDirty |= ovDirtyPostLayout
	}
	ov.ovDirty &= keepDirty
	return true
}

func markOverlayRevealDirty(t *treeStore, n *RenderNode) {
	ovNode := enclosingOverlay(n)
	if ovNode == nil {
		return
	}
	if ov := ovNode.overlayCold(); ov != nil {
		ov.ovDirty |= ovDirtySummary | ovDirtyPaint
	}
	t.markOverlaySubDirty(ovNode)
}

func (p *framePipeline) processEditableCaretReveals(root *RenderNode, st *presentRestartState) {
	st.revealTx.reset()
	if st.scrollBatch.empty() {
		return
	}
	hasPending := false
	for i := range st.scrollBatch.cmds {
		if !st.scrollBatch.consumed[i] && st.scrollBatch.cmds[i].kind == scrollCmdRevealEditableCaret {
			hasPending = true
			break
		}
	}
	if !hasPending {
		return
	}
	computedFocus := false
	var settledFocusID NodeID
	needClearOverlaySub := false
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] || st.scrollBatch.cmds[i].kind != scrollCmdRevealEditableCaret {
			continue
		}
		st.scrollBatch.consumed[i] = true
		st.revealTx.touched = append(st.revealTx.touched, i)
		n := p.resolveScrollCmdNode(st.scrollBatch.cmds[i].targetNodeID)
		if n == nil || !editableMultiLineScrollEligible(n) || n.flags&(flagDead|flagHidden|flagScrollable) != flagScrollable {
			st.scrollBatch.markDroppedReveal(i)
			continue
		}
		if scrollResolvedCmdBlockedByScrollbarTakeover(p.activeScrollbarDrag(), p.activePreInterruptTarget(), st.scrollBatch.cmds[i], n) {
			st.scrollBatch.markDroppedReveal(i)
			continue
		}
		if p.hasLaterPendingEditableReveal(&st.scrollBatch, i, n) {
			st.scrollBatch.markDroppedReveal(i)
			continue
		}
		if !p.verifyOnly && p.win != nil {
			if !computedFocus {
				computedFocus = true
				if !p.win.closed {
					settledFocusID = p.predictSettledFocus(root, st)
				}
			}
			if settledFocusID != n.id {
				st.scrollBatch.markDroppedReveal(i)
				continue
			}
		}
		if p.executeEditableCaretReveal(st, n) && p.settleOverlayEditableReveal(st, n) {
			needClearOverlaySub = true
		}
	}
	if needClearOverlaySub {
		clearOverlaySubDirty(root)
		p.restorePendingOverlayPostLayoutSubDirty()
	}
}

func (p *framePipeline) rollbackEditableCaretRevealRound(st *presentRestartState) {
	if len(st.revealTx.touched) == 0 && len(st.revealTx.offsets) == 0 {
		return
	}
	for _, idx := range st.revealTx.touched {
		st.scrollBatch.consumed[idx] = false
		if idx < len(st.scrollBatch.droppedReveal) {
			st.scrollBatch.droppedReveal[idx] = false
		}
	}
	for _, o := range st.revealTx.offsets {
		n := p.tree.arena.resolve(o.nodeID)
		sc := n.scrollCold()
		if n == nil || n.flags&flagDead != 0 || n.flags&flagScrollable == 0 || sc == nil {
			continue
		}
		restored := clampScrollPoint(Point{X: 0, Y: o.offset.Y}, sc.min, sc.max)
		if sc.offset != restored {
			sc.offset = restored
			p.tree.markScrollOffsetDirty(n)
			p.markScrollPrevDirty(n)
			markOverlayRevealDirty(p.tree, n)
		}
	}
	st.revealTx.reset()
}

func (p *framePipeline) finalizeDroppedEditableReveals(st *presentRestartState) {
	for i, dropped := range st.scrollBatch.droppedReveal {
		if dropped {
			st.scrollBatch.cmds[i].kind = 0
		}
	}
}

func (p *framePipeline) executeEditableCaretReveal(st *presentRestartState, n *RenderNode) (offsetChanged bool) {
	ec := n.editableCold()
	sc := n.scrollCold()
	scale := normalizeScale(p.tree.presentedScale)
	padBox, contentRect, pad := editablePaddingAndContentRect(n)
	comp := p.activeIMEView(n)
	preeditActive := comp.active && ec.preedit != nil && ec.preedit.blocks != nil
	var caretTop, caretBottom float32
	if ec.state.text == "" && !preeditActive {
		caretTop = 0
		caretBottom = ec.logicalLineHeight(p.fonts, scale, n.effectiveLayoutDir() == LayoutDirectionRightToLeft, p.textLayoutEnv(ec.textScaleFixed))
	} else {
		var blocks *text.Blocks
		var caretOff int
		var caretAff text.Affinity
		if preeditActive {
			blocks = ec.preedit.blocks
			caretOff, caretAff = imeCaretAnchorView(ec.state, comp)
		} else {
			placedPx := editableWrapWidthPx(contentRect.Width, scale)
			rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
			blocks = ec.ensureMultiLineLayout(p.fonts, placedPx, scale, rtl, p.textLayoutEnv(ec.textScaleFixed))
			caretOff, caretAff = ec.state.sel.Focus, ec.state.affinity
		}
		if blocks == nil {
			return false
		}
		topPx, hPx := blocks.CaretLine(caretOff, caretAff)
		caretTop = topPx / scale
		caretBottom = (topPx + hPx) / scale
	}
	nextY := computeEditableCaretRevealY(
		caretTop, caretBottom,
		pad[0], pad[2],
		sc.contentSize.Height,
		sc.offset.Y,
		padBox.Height,
		sc.min.Y, sc.max.Y,
	)
	prev := sc.offset
	next := Point{X: 0, Y: nextY}
	if next == prev {
		return false
	}
	if !p.verifyOnly && p.win != nil {
		st.recordScrollOffsetAndPinUndo(n, prev)
	}
	st.revealTx.offsets = append(st.revealTx.offsets, scrollOffsetUndo{nodeID: n.id, offset: prev})
	sc.offset = next
	p.tree.markScrollOffsetDirty(n)
	p.markScrollPrevDirty(n)
	return true
}

func computeEditableCaretRevealY(
	caretTop, caretBottom, padTop, padBottom, contentH, curY, viewportH, minY, maxY float32,
) float32 {
	if viewportH <= 0 || maxY <= minY {
		return clampScrollAxis(curY, minY, maxY)
	}
	nextY := curY
	paddedTop := max(float32(0), caretTop)
	paddedBot := min(contentH, padTop+caretBottom+padBottom)
	if paddedBot-paddedTop <= viewportH {
		if paddedTop < curY {
			nextY = paddedTop
		} else if paddedBot > curY+viewportH {
			nextY = paddedBot - viewportH
		}
	} else {
		rawTop := padTop + caretTop
		rawBot := padTop + caretBottom
		if rawBot-rawTop <= viewportH {
			if rawTop < curY {
				nextY = rawTop
			} else if rawBot > curY+viewportH {
				nextY = rawBot - viewportH
			}
		} else {
			// Ultra-short viewport: top-align monotonically so caret never oscillates.
			nextY = rawTop
		}
	}
	return clampScrollAxis(nextY, minY, maxY)
}

func nodeLiveScrollable(n *RenderNode) bool {
	return n != nil && n.flags&flagDead == 0 && n.flags&flagScrollable != 0
}

func (p *framePipeline) executeFlashScrollbarsCommand(st *presentRestartState, cmd scrollCommand, n *RenderNode) {
	if !nodeLiveScrollable(n) {
		return
	}
	sc := n.scrollCold()
	if sc == nil {
		return
	}
	if !p.verifyOnly && p.win != nil {
		st.recordScrollFlashUndo(p, n, sc)
	}
	if !sc.flashPending || cmd.acceptedAt.After(sc.flashAcceptedAt) {
		sc.flashAcceptedAt = cmd.acceptedAt
	}
	sc.flashPending = true
	if !slices.Contains(p.scrollbar.pendingFlashScrollIDs, n.id) {
		p.scrollbar.pendingFlashScrollIDs = append(p.scrollbar.pendingFlashScrollIDs, n.id)
	}
	p.tree.markDirty(n, dirtyPaint)
}

func (p *framePipeline) processRemainingScrollCommands(st *presentRestartState) {
	if st == nil || st.scrollBatch.empty() {
		return
	}
	for i := range st.scrollBatch.cmds {
		if st.scrollBatch.consumed[i] {
			continue
		}
		st.scrollBatch.consumed[i] = true
		slotIdx := p.scrollSettlementSlot(st.scrollBatch.cmds[i])
		p.setSettlementOutcome(st, slotIdx, settlementFalse)
	}
}

func (p *framePipeline) scrollSettlementSlot(cmd scrollCommand) int {
	if p.verifyOnly || p.win == nil || !cmd.hasCallback {
		return -1
	}
	return p.win.findPendingSettlementIdx(cmd.seq)
}

func isSameLayerScrollDescendant(container, target *RenderNode) bool {
	if container == nil || target == nil || target == container || target.isOverlayHost() || target.flags&flagDead != 0 {
		return false
	}
	for cur := target.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur == container {
			return true
		}
		if cur.isOverlayHost() {
			return false
		}
	}
	return false
}

func isSameLayerScrollTarget(container, target *RenderNode) (*RenderNode, bool) {
	geom := eventGeometryNode(target)
	if geom == nil || geom == container || geom.isOverlayHost() || geom.flags&(flagDead|flagHidden) != 0 {
		return nil, false
	}
	for cur := geom.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur == container {
			return geom, true
		}
		if cur.isOverlayHost() {
			return nil, false
		}
	}
	return nil, false
}

func (p *framePipeline) hasLiveSettlementSlot(slotIdx int) bool {
	return !p.verifyOnly && p.win != nil && slotIdx >= 0
}

func (p *framePipeline) commitScrollCommandMutation(
	st *presentRestartState,
	n *RenderNode,
	sc *scrollCold,
	prevLive Point,
	next Point,
	nextPin int,
) bool {
	vc := n.virtualCold()
	pinChanged := vc != nil && vc.pinnedTargetIdx != nextPin
	if next == prevLive && !pinChanged {
		return false
	}
	if !p.verifyOnly && p.win != nil {
		st.recordScrollOffsetAndPinUndo(n, prevLive)
	}
	if pinChanged {
		vc.pinnedTargetIdx = nextPin
	}
	if next != prevLive {
		sc.offset = next
		p.tree.markScrollOffsetDirty(n)
		p.markScrollPrevDirty(n)
		return true
	}
	p.tree.markDirty(n, dirtyPostLayout)
	return true
}

func preservedZeroExtentPinForTarget(cur, target *RenderNode) int {
	if cur == nil || cur.kind != kindVirtualScroll || target == nil {
		return -1
	}
	vc := cur.virtualCold()
	if vc == nil {
		return -1
	}
	var rowRoot *RenderNode
	for n := target; n != nil && !n.isOverlayHost(); n = n.parentPtr {
		if n.parentPtr == cur {
			rowRoot = n
			break
		}
	}
	if rowRoot == nil || rowRoot.cold == nil {
		return -1
	}
	rowIdx := rowRoot.cold.virtualRowIdx
	if rowIdx < 0 || rowIdx >= vc.itemCount {
		return -1
	}
	var extentsPtr *blockedExtentIndex
	if vc.extentsValid {
		extentsPtr = &vc.extents
	}
	if canonicalExtent(vc, extentsPtr, rowIdx) != 0 {
		return -1
	}
	return rowIdx
}

func (p *framePipeline) executeControllerCommand(
	st *presentRestartState,
	rec *executedExplicitScroll,
	entry resolvedScrollCmd,
	proj *virtualProjectedMetrics,
) bool {
	cmd := entry.cmd
	n := entry.node
	targetGeom := entry.target
	slotIdx := entry.slotIdx
	isToIndex := cmd.kind == scrollCmdToIndex
	if rec != nil {
		rec.containerID = n.id
		if isToIndex {
			rec.hasTargetIndex = true
			rec.targetIndex = cmd.index
		}
	}
	if p.hasLiveSettlementSlot(slotIdx) {
		st.recordScrollSettlementUndo(p.win, slotIdx)
		p.win.scroll.pendingSettlements[slotIdx].containerID = n.id
		if isToIndex {
			p.win.scroll.pendingSettlements[slotIdx].hasTargetIndex = true
			p.win.scroll.pendingSettlements[slotIdx].targetIndex = cmd.index
		}
	}
	st.recordConsumedScrollOwner(n.id, slotIdx, p.winIfLive())
	p.setSettlementOutcome(st, slotIdx, settlementTrue)

	sc := n.scrollCold()
	if sc == nil || n.flags&flagScrollable == 0 {
		return false
	}
	prevLive := sc.offset
	baseOffset, minOff, maxOff := sc.offset, sc.min, sc.max
	if proj != nil {
		baseOffset, minOff, maxOff = proj.projOffset, proj.min, proj.max
	}
	var next Point
	nextPin := -1
	switch cmd.kind {
	case scrollCmdTo:
		next = cmd.offset
	case scrollCmdToX:
		next = Point{X: cmd.offset.X, Y: baseOffset.Y}
	case scrollCmdToY:
		next = Point{X: baseOffset.X, Y: cmd.offset.Y}
	case scrollCmdBy:
		next = baseOffset.Add(cmd.offset)
	case scrollCmdToTop:
		next = Point{X: baseOffset.X, Y: minOff.Y}
	case scrollCmdToBottom:
		next = Point{X: baseOffset.X, Y: maxOff.Y}
	case scrollCmdToNode:
		next = computeScrollIntoNodeOffset(p.tree, n, sc, targetGeom, baseOffset, minOff, maxOff)
		nextPin = preservedZeroExtentPinForTarget(n, targetGeom)
	case scrollCmdToIndex:
		next = entry.toIndexPos
		if proj != nil && proj.projOffset != entry.toIndexBase {
			if phys, _, ok := computeVirtualScrollToIndexPhysicalOffset(n.virtualCold(), sc, proj, proj.projOffset, cmd.index); ok {
				next = phys
			}
		}
		if entry.toIndexZero {
			nextPin = cmd.index
		}
	default:
		return false
	}
	next = clampScrollPoint(next, minOff, maxOff)
	if !sc.canScrollX {
		next.X = 0
	}
	if !sc.canScrollY {
		next.Y = 0
	}
	if proj != nil {
		proj.projOffset = next
	}
	return p.commitScrollCommandMutation(st, n, sc, prevLive, next, nextPin)
}

func (p *framePipeline) executeIntoViewCommand(
	st *presentRestartState,
	rec *executedExplicitScroll,
	cmd scrollCommand,
	target *RenderNode,
	slotIdx int,
	projCache *fifoProjCache,
) bool {
	if rec != nil {
		rec.targetNodeID = target.id
	}
	if p.hasLiveSettlementSlot(slotIdx) {
		st.recordScrollSettlementUndo(p.win, slotIdx)
		p.win.scroll.pendingSettlements[slotIdx].targetNodeID = target.id
	}
	scale := normalizeScale(p.tree.presentedScale)
	rules := collectPinnedRevealRules(target, nil)
	targetRect := target.bounds
	if cmd.hasTargetTextOffset && target.kind == kindText {
		if r, ok := p.textOffsetLineRectInContentCoords(target, cmd.targetTextOffset, cmd.targetTextAffinity, cmd.targetTextSoftLineEnd, scale); ok {
			targetRect = r
		}
	}
	anyMember := false
	progressed := false
	for cur := target.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		sc := cur.scrollCold()
		if cur.flags&flagScrollable == 0 || sc == nil {
			continue
		}
		anyMember = true
		if rec != nil {
			addScrollMember(&rec.membersBuf, &rec.membersExtra, cur.id)
		}
		if p.hasLiveSettlementSlot(slotIdx) {
			st.recordScrollSettlementUndo(p.win, slotIdx)
			p.win.scroll.pendingSettlements[slotIdx].addMember(cur.id)
		}
		st.recordConsumedScrollOwner(cur.id, slotIdx, p.winIfLive())
		padBox := nodePaddingBox(p.tree, cur, scale)
		prevLive := sc.offset
		baseOffset, minOff, maxOff := sc.offset, sc.min, sc.max
		prevShift := snappedScrollShift(baseOffset, scale)
		viewRect := Rect{
			X:      padBox.X + prevShift.X,
			Y:      padBox.Y + prevShift.Y,
			Width:  padBox.Width,
			Height: padBox.Height,
		}
		next := computeMinimalRevealOffset(sc, baseOffset, minOff, maxOff, targetRect, viewRect)
		if rule, ok := rules.findBySource(cur.id); ok {
			next.X = solveStickyAxisRevealMetrics(p.tree, cur, sc, baseOffset.X, minOff.X, maxOff.X, rule, targetRect, padBox, scale)
		}
		nextPin := preservedZeroExtentPinForTarget(cur, target)
		if p.commitScrollCommandMutation(st, cur, sc, prevLive, next, nextPin) {
			progressed = true
		}
		if projCache != nil {
			if cp := projCache.find(cur.id); cp != nil {
				cp.projOffset = next
			}
		}
		targetRect = projectRevealTargetAcrossScroll(p.tree, cur, &rules, targetRect, scale)
		nextShift := snappedScrollShift(next, scale)
		targetRect.Y -= nextShift.Y
	}
	if !anyMember && cmd.kind == scrollCmdIntoView {
		// Target is live inside a non-scrollable chain: nothing to scroll, still completes cleanly.
		p.setSettlementOutcome(st, slotIdx, settlementTrue)
		return false
	}
	p.setSettlementOutcome(st, slotIdx, settlementTrue)
	return progressed
}

func (p *framePipeline) winIfLive() *Window {
	if p.verifyOnly {
		return nil
	}
	return p.win
}

func (p *framePipeline) setSettlementOutcome(st *presentRestartState, slotIdx int, out settlementOutcome) {
	if p.verifyOnly || p.win == nil || slotIdx < 0 || slotIdx >= len(p.win.scroll.pendingSettlements) {
		return
	}
	st.recordScrollSettlementUndo(p.win, slotIdx)
	p.win.scroll.pendingSettlements[slotIdx].outcome = out
}

func computeScrollIntoNodeOffset(
	tree *treeStore,
	container *RenderNode,
	sc *scrollCold,
	target *RenderNode,
	baseOffset Point,
	minOff Point,
	maxOff Point,
) Point {
	scale := normalizeScale(tree.presentedScale)
	rules := collectPinnedRevealRules(target, container)
	padBox := nodePaddingBox(tree, container, scale)
	curShift := snappedScrollShift(baseOffset, scale)
	// Compute target rect in container's unscrolled content space.
	targetRect := target.bounds
	for cur := target.parentPtr; cur != nil && cur != container && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable != 0 {
			if csc := cur.scrollCold(); csc != nil {
				curBase := csc.offset
				sh := snappedScrollShift(curBase, scale)
				if rule, ok := rules.findBySource(cur.id); ok && rule.zone != pinnedZoneCenter {
					targetRect = projectRevealTargetAcrossScrollWithOffset(tree, cur, &rules, targetRect, scale, curBase.X)
				} else {
					targetRect.X -= sh.X
				}
				targetRect.Y -= sh.Y
			}
		}
	}
	viewRect := Rect{
		X:      padBox.X + curShift.X,
		Y:      padBox.Y + curShift.Y,
		Width:  padBox.Width,
		Height: padBox.Height,
	}
	next := computeMinimalRevealOffset(sc, baseOffset, minOff, maxOff, targetRect, viewRect)
	if rule, ok := rules.findBySource(container.id); ok {
		next.X = solveStickyAxisRevealMetrics(tree, container, sc, baseOffset.X, minOff.X, maxOff.X, rule, targetRect, padBox, scale)
	}
	return next
}

func computeMinimalRevealOffset(sc *scrollCold, baseOffset, minOff, maxOff Point, target, view Rect) Point {
	next := baseOffset
	if sc.canScrollX && maxOff.X > minOff.X {
		next.X += axisRevealDelta(target.X, target.X+target.Width, view.X, view.X+view.Width)
		next.X = clampScrollAxis(next.X, minOff.X, maxOff.X)
	}
	if sc.canScrollY && maxOff.Y > minOff.Y {
		next.Y += axisRevealDelta(target.Y, target.Y+target.Height, view.Y, view.Y+view.Height)
		next.Y = clampScrollAxis(next.Y, minOff.Y, maxOff.Y)
	}
	return next
}

func axisRevealDelta(tStart, tEnd, vStart, vEnd float32) float32 {
	if tStart < vStart {
		return tStart - vStart
	}
	if tEnd > vEnd {
		return tEnd - vEnd
	}
	return 0
}

func (p *framePipeline) finalizeScrollBatchBeforeOracle(st *presentRestartState) {
	if p == nil || p.verifyOnly || p.win == nil || st == nil {
		return
	}
	if n := st.scrollBatch.rawCount; n > 0 {
		cmds := p.win.scroll.commands
		if n >= len(cmds) {
			clear(cmds)
			p.win.scroll.commands = cmds[:0]
		} else {
			rem := copy(cmds, cmds[n:])
			clear(cmds[rem:])
			p.win.scroll.commands = cmds[:rem]
		}
	}
	p.win.scroll.offsetsDirty = false
	for i := range p.win.scroll.pendingSettlements {
		s := &p.win.scroll.pendingSettlements[i]
		if s.seq <= st.frameCutoffSeq && s.outcome == settlementPending {
			s.outcome = settlementFalse
		}
	}
	st.scrollUndo = scrollFrameUndo{}
}

func (p *framePipeline) markScrollPrevDirty(n *RenderNode) {
	if p == nil || p.verifyOnly || n == nil || n.flags&flagDead != 0 {
		return
	}
	sc := n.scrollCold()
	if sc == nil || sc.inDirtyPrev {
		return
	}
	sc.inDirtyPrev = true
	p.dirtyScrollPrev = append(p.dirtyScrollPrev, n.id)
}

// commitDirtyScrollPrev commits prevOffset/prevScale/hasPrevOffset in O(k) and
// queues value-slot OnScroll callbacks. It runs after Oracle, retireOnCommit,
// and settleFocusOnCommit, and before drainPendingFree.
func (p *framePipeline) commitDirtyScrollPrev() {
	if p == nil || p.verifyOnly || p.tree == nil || len(p.dirtyScrollPrev) == 0 {
		return
	}
	list := p.dirtyScrollPrev
	p.dirtyScrollPrev = list[:0]
	for _, id := range list {
		n := p.tree.arena.resolve(id)
		if n == nil {
			continue
		}
		sc := n.scrollCold()
		if sc == nil {
			continue
		}
		sc.inDirtyPrev = false
		var info ScrollInfo
		if n.flags&flagScrollable == 0 {
			sc.prevOffset = Point{}
			sc.prevScale = 0
			sc.hasPrevOffset = false
		} else {
			sc.prevOffset = sc.offset
			sc.prevScale = p.tree.presentedScale
			sc.hasPrevOffset = true
			info = nodeScrollInfo(n)
		}
		if p.win == nil {
			continue
		}
		if !sc.hasDeliveredScroll || sc.lastDeliveredScroll != info {
			sc.lastDeliveredScroll = info
			sc.hasDeliveredScroll = true
			if sc.onScroll != nil {
				p.lifecycle.pendingScrollEvents = append(p.lifecycle.pendingScrollEvents, pendingScrollEvent{
					nodeID: n.id,
					info:   info,
					fn:     sc.onScroll,
				})
			}
		}
	}
	clear(list)
}

// flushReadyScrollSettlements promotes the contiguous ready prefix with
// seq <= cutoff into postEvents in strict FIFO seq order.
func (p *framePipeline) flushReadyScrollSettlements(cutoff uint64) {
	if p == nil || p.verifyOnly || p.win == nil || len(p.win.scroll.pendingSettlements) == 0 {
		return
	}
	list := p.win.scroll.pendingSettlements
	flushCount := 0
	for flushCount < len(list) {
		s := &list[flushCount]
		if s.seq > cutoff || s.outcome == settlementPending {
			break
		}
		completed := s.outcome == settlementTrue && p.verifySettlementLiveness(s)
		cb := s.onSettled
		targetID := s.containerID
		if s.isIntoView {
			targetID = s.targetNodeID
		}
		s.clearMembers()
		flushCount++
		if cb == nil {
			continue
		}
		t := p.tree
		win := p.win
		now := p.now
		p.enqueuePostEvent(func() {
			if win.closed {
				return
			}
			var cx Cx
			var envBuf [eventEnvStackCap]envScope
			if n := t.arena.resolve(targetID); n != nil && n.flags&flagDead == 0 {
				populateNodeCx(&cx, &envBuf, t, n, now)
			} else {
				cx = *t.baseCx()
				cx.now = now
			}
			cb(&cx, completed)
		})
	}
	if flushCount == 0 {
		return
	}
	rem := copy(list, list[flushCount:])
	clear(list[rem:])
	p.win.scroll.pendingSettlements = list[:rem]
}

func (p *framePipeline) isScrollRecordLive(
	isIntoView bool,
	hasTargetIndex bool,
	targetIndex int,
	ctrl *ScrollController,
	containerID NodeID,
	targetRef *Ref,
	targetNodeID NodeID,
	membersBuf [4]NodeID,
	membersExtra []NodeID,
) bool {
	t := p.tree
	if t == nil {
		return false
	}
	if isIntoView {
		var raw *RenderNode
		if targetRef != nil {
			if targetRef.ownerTree != t {
				return false
			}
			raw = t.arena.resolve(targetRef.boundNode)
		} else {
			raw = t.arena.resolve(targetNodeID)
		}
		target := eventGeometryNode(raw)
		if target == nil || target.isOverlayHost() || target.flags&(flagDead|flagHidden) != 0 {
			return false
		}
		if targetNodeID.Valid() && target.id != targetNodeID {
			return false
		}
		return allScrollMembersLiveAndScrollable(t, membersBuf, membersExtra)
	}
	if ctrl == nil || ctrl.ownerTree != t || ctrl.boundNode != containerID {
		return false
	}
	container := t.arena.resolve(containerID)
	if container == nil {
		return false
	}
	if targetNodeID.Valid() {
		if _, ok := isSameLayerScrollTarget(container, t.arena.resolve(targetNodeID)); !ok {
			return false
		}
	}
	if hasTargetIndex {
		if container.kind != kindVirtualScroll || container.flags&(flagDead|flagHidden) != 0 {
			return false
		}
		vc := container.virtualCold()
		if vc == nil || !vc.hasMountedRow(targetIndex) {
			return false
		}
	}
	return true
}

func (p *framePipeline) verifySettlementLiveness(s *pendingSettlement) bool {
	return p.isScrollRecordLive(s.isIntoView, s.hasTargetIndex, s.targetIndex, s.ctrl, s.containerID, s.targetRef, s.targetNodeID, s.membersBuf, s.membersExtra)
}

func (p *framePipeline) resolveFinalScrollFocusSuppression(st *presentRestartState) {
	st.hadExplicitScroll = false
	st.suppressedFocusSeq = 0
	apply := func(rec *executedExplicitScroll) {
		if !p.isScrollRecordLive(rec.isIntoView, rec.hasTargetIndex, rec.targetIndex, rec.ctrl, rec.containerID, rec.targetRef, rec.targetNodeID, rec.membersBuf, rec.membersExtra) {
			return
		}
		st.hadExplicitScroll = true
		if rec.suppressFocusSeq > st.suppressedFocusSeq {
			st.suppressedFocusSeq = rec.suppressFocusSeq
		}
	}
	for i := range st.explicitLen {
		apply(&st.explicitBuf[i])
	}
	for i := range st.explicitExtra {
		apply(&st.explicitExtra[i])
	}
}

func (p *framePipeline) drainPendingScrollEvents(drained *int) {
	l := &p.lifecycle
	for *drained < maxPostCommitEventsPerBatch && l.scrollHead < len(l.pendingScrollEvents) {
		if p.win != nil && p.win.closed {
			return
		}
		ev := l.pendingScrollEvents[l.scrollHead]
		l.pendingScrollEvents[l.scrollHead] = pendingScrollEvent{}
		l.scrollHead++
		if ev.fn == nil {
			continue
		}
		n := p.tree.arena.resolve(ev.nodeID)
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		var cx Cx
		var envBuf [eventEnvStackCap]envScope
		populateNodeCx(&cx, &envBuf, p.tree, n, p.now)
		ev.fn(&cx, ev.info)
		*drained++
	}
}
