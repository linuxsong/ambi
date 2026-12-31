package core

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"time"
)

// EdgeMargins specifies per-side viewport expansion (positive) or contraction
// (negative) margins in logical pixels.
// Value type: 16 B, pointer-free (ptrdata == 0).
type EdgeMargins struct {
	Top, Right, Bottom, Left float32
}

// UniformMargins returns EdgeMargins with all four sides set to v.
func UniformMargins(v float32) EdgeMargins {
	return EdgeMargins{Top: v, Right: v, Bottom: v, Left: v}
}

// VisibilityOptions configures viewport intersection observation for OnVisibilityChange.
// Value type: 20 B, pointer-free (ptrdata == 0).
// Threshold must be finite in [0, 1]; all Margin sides must be finite.
// Threshold == 1 retains a 1e-6 floating-point tolerance against 1-ULP scale/scroll rounding.
type VisibilityOptions struct {
	Threshold float32
	Margin    EdgeMargins
}

// VisibilityInfo reports the effective viewport visibility and intersection ratio in [0, 1]
// at the moment of the notification (initial observation, Visible flip, or removal cleanup).
// Value type: 8 B, pointer-free (ptrdata == 0).
type VisibilityInfo struct {
	Visible bool
	Ratio   float32
}

type divObserverConfig struct {
	onSizeChange func(cx *Cx, size Size)
	onVisibility func(cx *Cx, info VisibilityInfo)
	visOpts      VisibilityOptions
}

func (c *divObserverConfig) isEmpty() bool {
	return c == nil || (c.onSizeChange == nil && c.onVisibility == nil)
}

type visState uint8

const (
	visStateNone visState = iota
	visStateFalse
	visStateTrue
)

const (
	obsInvalidThreshold uint8 = 1 << iota
	obsInvalidMargin
)

type observerCold struct {
	// Declarative segment (symmetrically written by Phase 1 on main and ref trees; verified by Oracle).
	onSizeChange func(cx *Cx, size Size)
	onVisibility func(cx *Cx, info VisibilityInfo)
	visOpts      VisibilityOptions
	hasVis       bool
	visValid     bool

	// Main-tree-only delivery and committed-context state (excluded from Oracle).
	docOrder          uint32
	invalidVisMask    uint8
	sizeRegGen        uint64
	hasCommittedSize  bool
	lastCommittedSize Size
	visRegGen         uint64
	committedVis      visState
	notifiedVis       visState
	lastVisReport     func(cx *Cx, info VisibilityInfo)
	lastCommittedCx   *Cx
	lastCommittedComp *componentSlot
	lastBounds        Rect
	lastBoundsValid   bool
}

func (oc *observerCold) isVisActive() bool {
	return oc != nil && oc.hasVis && oc.visValid
}

func (n *RenderNode) observerCold() *observerCold {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.observer
}

type visRemovalRecord struct {
	nodeID   NodeID
	docOrder uint32
	fn       func(cx *Cx, info VisibilityInfo)
	cx       *Cx
}

type observerTreeState struct {
	// Symmetrically maintained on main and ref trees; verified by Oracle.
	active map[NodeID]struct{}

	// Main-tree-only scheduling, monotonic generations, versioning, reusable scratch, and pending removals.
	nextRegGen            uint64
	ordered               []NodeID
	orderDirty            bool
	dirty                 bool
	ancScratch            []*RenderNode
	visAncScratch         []*RenderNode
	lastCommittedThemeVer uint64
	lastCommittedDir      LayoutDirection
	pendingVisRemoved     []visRemovalRecord
}

func (o *observerTreeState) allocRegGen() uint64 {
	o.nextRegGen++
	return o.nextRegGen
}

func (o *observerTreeState) reset() {
	if o == nil {
		return
	}
	clear(o.active)
	o.active = nil
	o.nextRegGen = 0
	o.ordered = nil
	o.orderDirty = false
	o.dirty = false
	clear(o.ancScratch)
	o.ancScratch = nil
	clear(o.visAncScratch)
	o.visAncScratch = nil
	o.lastCommittedThemeVer = 0
	o.lastCommittedDir = LayoutDirectionAutomatic
	clear(o.pendingVisRemoved)
	o.pendingVisRemoved = nil
}

func (t *treeStore) canDeliverObservers() bool {
	return t != nil && !t.arena.isVerifyArena && (t.app == nil || !t.app.isVerifyReadOnly())
}

func validateVisibilityOptions(opts VisibilityOptions) uint8 {
	var mask uint8
	if !isFinite(opts.Threshold) || opts.Threshold < 0 || opts.Threshold > 1 {
		mask |= obsInvalidThreshold
	}
	if !isFinite(opts.Margin.Top) || !isFinite(opts.Margin.Right) ||
		!isFinite(opts.Margin.Bottom) || !isFinite(opts.Margin.Left) {
		mask |= obsInvalidMargin
	}
	return mask
}

func visibilityOptionsEqual(a, b VisibilityOptions) bool {
	return float32Equal(a.Threshold, b.Threshold) &&
		float32Equal(a.Margin.Top, b.Margin.Top) &&
		float32Equal(a.Margin.Right, b.Margin.Right) &&
		float32Equal(a.Margin.Bottom, b.Margin.Bottom) &&
		float32Equal(a.Margin.Left, b.Margin.Left)
}

func reportObserverInvalidDiag(t *treeStore, mask uint8) {
	if mask == 0 || !t.canDeliverObservers() {
		return
	}
	emit := func(err error) {
		if t.win != nil {
			t.win.reportWindowError(err)
			return
		}
		if t.app != nil {
			t.app.recordAppError(err)
		}
	}
	if mask&obsInvalidThreshold != 0 {
		emit(fmt.Errorf("core: OnVisibilityChange Threshold must be finite in [0, 1]: %w", ErrInvalidInput))
	}
	if mask&obsInvalidMargin != 0 {
		emit(fmt.Errorf("core: OnVisibilityChange Margin edges must be finite: %w", ErrInvalidInput))
	}
}

func freezeObserverRemovalCx(t *treeStore, n *RenderNode, oc *observerCold) *Cx {
	offline := &offlineNodeCtx{
		targetID:    n.id,
		bounds:      oc.lastBounds,
		boundsValid: oc.lastBoundsValid,
	}
	if oc.lastCommittedCx != nil {
		cp := *oc.lastCommittedCx
		cp.scope = nil
		cp.readTarget = nil
		cp.offline = offline
		return &cp
	}
	base := t.baseCx()
	base.scope = nil
	base.readTarget = nil
	base.offline = offline
	return base
}

func (t *treeStore) recordPendingVisRemoval(n *RenderNode, oc *observerCold) {
	if !t.canDeliverObservers() || n == nil || oc == nil {
		return
	}
	if t.win != nil && t.win.closed {
		return
	}
	if oc.notifiedVis != visStateTrue || oc.lastVisReport == nil {
		return
	}
	t.observers.pendingVisRemoved = append(t.observers.pendingVisRemoved, visRemovalRecord{
		nodeID:   n.id,
		docOrder: oc.docOrder,
		fn:       oc.lastVisReport,
		cx:       freezeObserverRemovalCx(t, n, oc),
	})
}

// retireNodeObserver is the single retirement transaction shared by markNodeDead,
// pruneOrphanObservers, and full observer removal in syncDivObserverConfig.
func retireNodeObserver(t *treeStore, n *RenderNode) {
	if t == nil || n == nil || n.cold == nil || n.cold.observer == nil {
		return
	}
	oc := n.cold.observer
	if t.canDeliverObservers() {
		t.recordPendingVisRemoval(n, oc)
		oc.sizeRegGen = t.observers.allocRegGen()
		oc.visRegGen = t.observers.allocRegGen()
		t.observers.orderDirty = true
		t.observers.dirty = true
	}
	if len(t.observers.active) > 0 {
		delete(t.observers.active, n.id)
	}
	n.cold.observer = nil
}

func (t *treeStore) syncDivObserverConfig(n *RenderNode, di *divInteract) {
	if n == nil {
		return
	}
	var cfg *divObserverConfig
	if di != nil {
		cfg = di.observer
	}
	hasSize := cfg != nil && cfg.onSizeChange != nil
	hasVis := cfg != nil && cfg.onVisibility != nil
	if !hasSize && !hasVis {
		if n.cold == nil || n.cold.observer == nil {
			return
		}
		retireNodeObserver(t, n)
		return
	}

	c := n.ensureCold()
	oc := c.observer
	created := oc == nil
	if created {
		oc = &observerCold{}
		c.observer = oc
	}

	deliver := t.canDeliverObservers()
	wasHasSize := oc.onSizeChange != nil
	wasVisActive := oc.isVisActive()
	wasInActive := wasHasSize || wasVisActive
	prevVisOpts := oc.visOpts

	var visOpts VisibilityOptions
	var invalidMask uint8
	visValid := false
	var nextOnVis func(cx *Cx, info VisibilityInfo)
	if hasVis {
		visOpts = cfg.visOpts
		invalidMask = validateVisibilityOptions(visOpts)
		visValid = invalidMask == 0
		if visValid {
			nextOnVis = cfg.onVisibility
		}
	}
	nowVisActive := hasVis && visValid
	nowInActive := hasSize || nowVisActive

	if deliver {
		syncObserverInvalidDiag(t, oc, hasVis, visValid, invalidMask)
		if wasVisActive && !nowVisActive {
			t.recordPendingVisRemoval(n, oc)
		}
	}

	if hasSize {
		oc.onSizeChange = cfg.onSizeChange
	} else {
		oc.onSizeChange = nil
	}
	oc.onVisibility = nextOnVis
	oc.visOpts = visOpts
	oc.hasVis = hasVis
	oc.visValid = visValid

	if nowInActive {
		if t.observers.active == nil {
			t.observers.active = make(map[NodeID]struct{})
		}
		t.observers.active[n.id] = struct{}{}
	} else if len(t.observers.active) > 0 {
		delete(t.observers.active, n.id)
	}

	if !deliver {
		return
	}
	t.syncObserverDeliveryGenerations(oc, created, wasHasSize, hasSize, wasVisActive, nowVisActive, wasInActive, nowInActive, prevVisOpts, visOpts)
}

func syncObserverInvalidDiag(t *treeStore, oc *observerCold, hasVis, visValid bool, invalidMask uint8) {
	if !hasVis || visValid {
		oc.invalidVisMask = 0
		return
	}
	newBits := invalidMask &^ oc.invalidVisMask
	oc.invalidVisMask = invalidMask
	if newBits != 0 {
		reportObserverInvalidDiag(t, newBits)
	}
}

func (t *treeStore) syncObserverDeliveryGenerations(
	oc *observerCold,
	created bool,
	wasHasSize, hasSize bool,
	wasVisActive, nowVisActive bool,
	wasInActive, nowInActive bool,
	prevVisOpts, visOpts VisibilityOptions,
) {
	if wasHasSize != hasSize {
		oc.sizeRegGen = t.observers.allocRegGen()
		oc.hasCommittedSize = false
		oc.lastCommittedSize = Size{}
		t.observers.dirty = true
	}
	if wasVisActive != nowVisActive {
		oc.visRegGen = t.observers.allocRegGen()
		oc.committedVis = visStateNone
		oc.notifiedVis = visStateNone
		oc.lastVisReport = nil
		t.observers.dirty = true
	} else if nowVisActive && !visibilityOptionsEqual(prevVisOpts, visOpts) {
		t.observers.dirty = true
	}
	if wasInActive != nowInActive || created {
		t.observers.orderDirty = true
		t.observers.dirty = true
	}
}

func (t *treeStore) retireUnreachableObserverID(id NodeID) {
	if n := t.arena.resolveRaw(id); n != nil && n.cold != nil && n.cold.observer != nil {
		retireNodeObserver(t, n)
		return
	}
	delete(t.observers.active, id)
	if t.canDeliverObservers() {
		t.observers.orderDirty = true
		t.observers.dirty = true
	}
}

// pruneOrphanObservers retires active observers whose nodes became unreachable
// from the live tree during an aborted/panicking frame before finalizeDetached ran.
func (t *treeStore) pruneOrphanObservers() {
	if t == nil || len(t.observers.active) == 0 {
		return
	}
	root := t.rootNode()
	if root == nil {
		for id := range t.observers.active {
			t.retireUnreachableObserverID(id)
		}
		return
	}
	reachable := make(map[NodeID]struct{})
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		reachable[n.id] = struct{}{}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(root)
	for id := range t.observers.active {
		if _, ok := reachable[id]; ok {
			continue
		}
		t.retireUnreachableObserverID(id)
	}
}

type observerEventKind uint8

const (
	obsEventSize observerEventKind = iota + 1
	obsEventVisibility
	obsEventVisRemoval
)

type observerEvent struct {
	kind      observerEventKind
	nodeID    NodeID
	regGen    uint64
	size      Size
	vis       VisibilityInfo
	removalFn func(cx *Cx, info VisibilityInfo)
	cx        *Cx
	ownerComp *componentSlot
	now       time.Time
}

type observerEventQueue struct {
	events    []observerEvent
	head      int
	scratchCx Cx
}

func (q *observerEventQueue) hasPending() bool {
	return q != nil && q.head < len(q.events)
}

func (q *observerEventQueue) enqueue(ev observerEvent) {
	q.events = append(q.events, ev)
}

func (q *observerEventQueue) clearScratchCx() {
	q.scratchCx = Cx{}
}

func (q *observerEventQueue) compact() {
	if q == nil || q.head == 0 {
		return
	}
	rem := copy(q.events, q.events[q.head:])
	clear(q.events[rem:])
	q.events = q.events[:rem]
	q.head = 0
}

func (q *observerEventQueue) clearAll() {
	if q == nil {
		return
	}
	clear(q.events)
	q.events = nil
	q.head = 0
	q.scratchCx = Cx{}
}

func (t *treeStore) ensureObserverOrder(root *RenderNode) {
	ordered := t.observers.ordered[:0]
	var seq uint32
	var walkLayer func(n *RenderNode)
	walkLayer = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
			return
		}
		if _, ok := t.observers.active[n.id]; ok {
			if n.cold != nil && n.cold.observer != nil {
				seq++
				n.cold.observer.docOrder = seq
				ordered = append(ordered, n.id)
			}
		}
		for _, ch := range n.children {
			walkLayer(ch)
		}
	}
	if root != nil && !root.isOverlayHost() {
		walkLayer(root)
	}
	for _, ovID := range t.overlays {
		ovNode := t.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		for _, ch := range ovNode.children {
			if ch != nil && !ch.isOverlayHost() {
				walkLayer(ch)
			}
		}
	}
	t.observers.ordered = ordered
	t.observers.orderDirty = false
}

func themesEqual(a, b *Theme) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func envScopeMatchesEntry(curEnv *envScope, es nodeEnvScope) bool {
	if curEnv == nil || curEnv.keyID != es.scope.keyID {
		return false
	}
	if es.equal != nil {
		return es.equal(curEnv.val, es.scope.val)
	}
	return valuesEqual(curEnv.val, es.scope.val)
}

func observerCxMatchesLive(
	t *treeStore,
	oc *observerCold,
	anc []*RenderNode,
	wantTheme *Theme,
	wantDir LayoutDirection,
	wantComp *componentSlot,
) bool {
	cx := oc.lastCommittedCx
	if cx == nil {
		return false
	}
	if cx.app != treeApp(t) || cx.win != treeWin(t) || cx.tree != t || cx.layoutDir != wantDir {
		return false
	}
	if oc.lastCommittedComp != wantComp || !themesEqual(cx.theme, wantTheme) {
		return false
	}
	curEnv := cx.env
	for _, cur := range anc {
		if cur.cold == nil || len(cur.cold.envScopes) == 0 {
			continue
		}
		for _, es := range slices.Backward(cur.cold.envScopes) {
			if es.scope == nil {
				continue
			}
			if !envScopeMatchesEntry(curEnv, es) {
				return false
			}
			curEnv = curEnv.parent
		}
	}
	return curEnv == nil
}

func buildObserverEnvChain(anc []*RenderNode) *envScope {
	var envHead *envScope
	for _, cur := range slices.Backward(anc) {
		if cur.cold == nil {
			continue
		}
		for _, es := range cur.cold.envScopes {
			if es.scope == nil {
				continue
			}
			envHead = &envScope{
				parent: envHead,
				keyID:  es.scope.keyID,
				val:    es.scope.val,
			}
		}
	}
	return envHead
}

func resolveObserverTargetContext(t *treeStore, n *RenderNode, anc []*RenderNode) (th *Theme, dir LayoutDirection, comp *componentSlot) {
	for _, cur := range anc {
		if th == nil {
			if ov := cur.themeOverride(); ov != nil {
				th = ov
			}
		}
		if comp == nil && cur.kind == kindComponent && cur.flags&flagDead == 0 && cur.cold != nil && cur.cold.comp.isAliveForTree(t) {
			comp = cur.cold.comp
		}
	}
	if th == nil {
		if app := treeApp(t); app != nil {
			th = app.Theme()
		} else {
			th = LightTheme()
		}
	}
	dir = n.effectiveLayoutDir()
	if dir == LayoutDirectionAutomatic {
		dir = t.effectiveLayoutDir()
	}
	return th, dir, comp
}

// syncObserverCommittedCx verifies oc.lastCommittedCx against the live ancestor
// chain using t.observers.ancScratch (0 allocations at any nesting depth when unchanged)
// and rebuilds the snapshot only when context actually changed.
func syncObserverCommittedCx(t *treeStore, n *RenderNode, oc *observerCold) {
	if t == nil || n == nil || oc == nil {
		return
	}
	anc := t.observers.ancScratch[:0]
	for cur := n; cur != nil; cur = cur.parentPtr {
		anc = append(anc, cur)
	}
	wantTheme, wantDir, wantComp := resolveObserverTargetContext(t, n, anc)
	if !observerCxMatchesLive(t, oc, anc, wantTheme, wantDir, wantComp) {
		oc.lastCommittedCx = &Cx{
			app:       treeApp(t),
			win:       treeWin(t),
			tree:      t,
			env:       buildObserverEnvChain(anc),
			theme:     wantTheme,
			layoutDir: wantDir,
			nodeID:    n.id,
		}
		oc.lastCommittedComp = wantComp
	}
	clear(anc)
	t.observers.ancScratch = anc[:0]
}

func syncObserverBounds(t *treeStore, n *RenderNode, oc *observerCold) {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || nodeInInactiveOverlay(n) {
		oc.lastBounds = Rect{}
		oc.lastBoundsValid = false
		return
	}
	b, ok := nodeWindowBounds(t, n)
	oc.lastBounds = b
	oc.lastBoundsValid = ok
}

func evalNodeSizeObserver(n *RenderNode) (size Size, shouldEval bool) {
	if n == nil {
		return Size{}, false
	}
	if n.flags&(flagDead|flagStyleHidden) != 0 || nodeInInactiveOverlay(n) {
		return Size{}, true
	}
	if n.flags&flagCollapsed != 0 {
		// Pure overflow collapse pauses OnSizeChange without emitting {0, 0}.
		return Size{}, false
	}
	w := normalizeZeroFloat32(n.bounds.Width)
	h := normalizeZeroFloat32(n.bounds.Height)
	if !isFinite(w) || w < 0 {
		w = 0
	}
	if !isFinite(h) || h < 0 {
		h = 0
	}
	return Size{Width: w, Height: h}, true
}

const (
	obsAncStackCap         = 16
	fullThresholdTolerance = 1e-6
)

type rect64 struct {
	x0, y0, x1, y1 float64
}

func isFinite64(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func toRect64(r Rect) (rect64, bool) {
	x0 := float64(r.X)
	y0 := float64(r.Y)
	w := float64(r.Width)
	h := float64(r.Height)
	if !isFinite64(x0) || !isFinite64(y0) || !isFinite64(w) || !isFinite64(h) || w < 0 || h < 0 {
		return rect64{}, false
	}
	x1 := x0 + w
	y1 := y0 + h
	if !isFinite64(x1) || !isFinite64(y1) {
		return rect64{}, false
	}
	return rect64{x0: x0, y0: y0, x1: x1, y1: y1}, true
}

func intersectRect64(a, b rect64, closed bool) (rect64, bool) {
	x0 := max(a.x0, b.x0)
	y0 := max(a.y0, b.y0)
	x1 := min(a.x1, b.x1)
	y1 := min(a.y1, b.y1)
	if closed {
		if x1 < x0 || y1 < y0 {
			return rect64{}, false
		}
		return rect64{x0: x0, y0: y0, x1: x1, y1: y1}, true
	}
	if !(x1 > x0 && y1 > y0) {
		return rect64{}, false
	}
	return rect64{x0: x0, y0: y0, x1: x1, y1: y1}, true
}

func expandRect64(r rect64, m EdgeMargins, closed bool) (rect64, bool) {
	out := rect64{
		x0: r.x0 - float64(m.Left),
		y0: r.y0 - float64(m.Top),
		x1: r.x1 + float64(m.Right),
		y1: r.y1 + float64(m.Bottom),
	}
	if !isFinite64(out.x0) || !isFinite64(out.y0) || !isFinite64(out.x1) || !isFinite64(out.y1) {
		return rect64{}, false
	}
	if closed {
		if out.x1 < out.x0 || out.y1 < out.y0 {
			return rect64{}, false
		}
		return out, true
	}
	if !(out.x1 > out.x0 && out.y1 > out.y0) {
		return rect64{}, false
	}
	return out, true
}

func finalizeVisibilityIntersection(
	elem64 rect64,
	elemArea float64,
	isSentinel bool,
	hasStaticClip bool,
	staticClip rect64,
	eff rect64,
	threshold float32,
) VisibilityInfo {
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
		return VisibilityInfo{Visible: true, Ratio: 1}
	}
	return finalizePositiveAreaVisibility(inter, elemArea, threshold)
}

func computeVisibilityRect(
	elem Rect,
	hasStaticClip bool,
	staticClip Rect,
	layerRootClip Rect,
	opts VisibilityOptions,
) VisibilityInfo {
	if layerRootClip.Empty() {
		return VisibilityInfo{}
	}
	elem64, ok := toRect64(elem)
	if !ok {
		return VisibilityInfo{}
	}
	root64, ok := toRect64(layerRootClip)
	if !ok {
		return VisibilityInfo{}
	}
	elemArea := (elem64.x1 - elem64.x0) * (elem64.y1 - elem64.y0)
	if !isFinite64(elemArea) {
		return VisibilityInfo{}
	}
	isSentinel := elemArea == 0
	if isSentinel && opts.Threshold != 0 {
		return VisibilityInfo{}
	}
	var sc64 rect64
	if hasStaticClip {
		sc64, ok = toRect64(staticClip)
		if !ok {
			return VisibilityInfo{}
		}
	}
	eff, ok := expandRect64(root64, opts.Margin, isSentinel)
	if !ok {
		return VisibilityInfo{}
	}
	return finalizeVisibilityIntersection(elem64, elemArea, isSentinel, hasStaticClip, sc64, eff, opts.Threshold)
}

func finalizePositiveAreaVisibility(inter rect64, elemArea float64, threshold float32) VisibilityInfo {
	interArea := (inter.x1 - inter.x0) * (inter.y1 - inter.y0)
	if !(interArea > 0) || !isFinite64(interArea) {
		return VisibilityInfo{}
	}
	rawRatio := min(max(interArea/elemArea, 0), 1)
	ratio := float32(rawRatio)
	if threshold == 0 {
		return VisibilityInfo{Visible: true, Ratio: ratio}
	}
	if threshold >= 1 {
		return VisibilityInfo{Visible: rawRatio+fullThresholdTolerance >= 1, Ratio: ratio}
	}
	return VisibilityInfo{Visible: ratio >= threshold, Ratio: ratio}
}

func computeNodeVisibility(t *treeStore, n *RenderNode, viewport Rect, opts VisibilityOptions) VisibilityInfo {
	// Step 1: dead or hidden target is immediately invisible.
	if n == nil || n.flags&(flagDead|flagHidden) != 0 {
		return VisibilityInfo{}
	}

	// Step 2: walk same-layer ancestors up to nil or an overlay host.
	var ancBuf [obsAncStackCap]*RenderNode
	ancLen := 0
	var ancOverflow []*RenderNode
	layerRootClip := viewport
	hiddenOverlay := false

	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		if cur.isOverlayHost() {
			if cur.flags&(flagDead|flagHidden) != 0 || nodeInInactiveOverlay(cur) {
				hiddenOverlay = true
			}
			layerRootClip = viewport
			break
		}
		if ancLen < len(ancBuf) {
			ancBuf[ancLen] = cur
			ancLen++
			continue
		}
		if ancOverflow == nil {
			ancOverflow = t.observers.visAncScratch[:0]
			ancOverflow = append(ancOverflow, ancBuf[:]...)
		}
		ancOverflow = append(ancOverflow, cur)
	}

	var anc []*RenderNode
	if ancOverflow != nil {
		anc = ancOverflow
	} else {
		anc = ancBuf[:ancLen]
	}

	var result VisibilityInfo
	if !hiddenOverlay {
		result = computeNodeVisibilityFromAncestors(t, n, anc, layerRootClip, opts)
	}
	if ancOverflow != nil {
		clear(ancOverflow)
		t.observers.visAncScratch = ancOverflow[:0]
	}
	return result
}

func observerPaddingBoxInWindow(t *treeStore, a *RenderNode, shift Point, hasPinnedX bool, pinnedXF, innerShiftX, scale float32) Rect {
	pb := nodePaddingBox(t, a, scale)
	if pb.Empty() {
		return Rect{}
	}
	return observerRectInWindow(pb, shift, hasPinnedX, pinnedXF, innerShiftX, scale)
}

func accumulateStaticClip64(staticClip *rect64, hasStaticClip *bool, sc64 rect64) bool {
	if !*hasStaticClip {
		*staticClip = sc64
		*hasStaticClip = true
		return true
	}
	next, ok := intersectRect64(*staticClip, sc64, false)
	if !ok {
		return false
	}
	*staticClip = next
	return true
}

func advanceScrollViewport64(
	rawVp *rect64,
	eff *rect64,
	vp64 rect64,
	hasStaticClip bool,
	staticClip rect64,
	margin EdgeMargins,
	isSentinel bool,
) bool {
	// Container physical survival is always strict positive area (closed=false),
	// even for zero-area sentinels, preventing resurrection across tangent static clips.
	nextRaw, ok := intersectRect64(*rawVp, vp64, false)
	if !ok {
		return false
	}
	if hasStaticClip {
		nextRaw, ok = intersectRect64(nextRaw, staticClip, false)
		if !ok {
			return false
		}
	}
	// Expand/contract Margin from the unexpanded surviving viewport nextRaw so
	// negative Margin shrinks against the visible scroll opening without double-shrinking.
	expVp, ok := expandRect64(nextRaw, margin, isSentinel)
	if !ok {
		return false
	}
	nextEff, ok := intersectRect64(*eff, expVp, isSentinel)
	if !ok {
		return false
	}
	*rawVp = nextRaw
	*eff = nextEff
	return true
}

func computeNodeVisibilityFromAncestors(
	t *treeStore,
	n *RenderNode,
	anc []*RenderNode,
	layerRootClip Rect,
	opts VisibilityOptions,
) VisibilityInfo {
	// O(1) pre-check on layerRootClip and target finite non-negative size (translation preserves width/height).
	if layerRootClip.Empty() {
		return VisibilityInfo{}
	}
	root64, ok := toRect64(layerRootClip)
	if !ok {
		return VisibilityInfo{}
	}
	elemW := float64(n.bounds.Width)
	elemH := float64(n.bounds.Height)
	if !isFinite64(elemW) || !isFinite64(elemH) || elemW < 0 || elemH < 0 {
		return VisibilityInfo{}
	}
	elemArea := elemW * elemH
	if !isFinite64(elemArea) {
		return VisibilityInfo{}
	}
	isSentinel := elemArea == 0
	if isSentinel && opts.Threshold != 0 {
		return VisibilityInfo{}
	}

	rawVp := root64
	eff, ok := expandRect64(root64, opts.Margin, isSentinel)
	if !ok {
		return VisibilityInfo{}
	}
	hasStaticClip := false
	var staticClip rect64
	var shift Point
	hasPinnedX := false
	var pinnedXF, innerShiftX float32
	var occluders pinnedOccluderSet
	scale := normalizeScale(t.presentedScale)

	// Single outer-to-inner streaming pass preserving exact nesting order of static clips and scroll viewports.
	for i, a := range slices.Backward(anc) {
		if a.flags&(flagDead|flagHidden) != 0 {
			return VisibilityInfo{}
		}
		if a.flags&flagScrollable != 0 {
			vp := observerPaddingBoxInWindow(t, a, shift, hasPinnedX, pinnedXF, innerShiftX, scale)
			if vp.Empty() {
				return VisibilityInfo{}
			}
			vp64, vpOK := toRect64(vp)
			if !vpOK || !advanceScrollViewport64(&rawVp, &eff, vp64, hasStaticClip, staticClip, opts.Margin, isSentinel) {
				return VisibilityInfo{}
			}
			if sc := a.scrollCold(); sc != nil {
				d := sc.presentedScrollShift(scale)
				if hasPinnedX {
					innerShiftX += d.X
				} else {
					shift.X += d.X
				}
				shift.Y += d.Y
			}
			continue
		}
		if a.flags&flagClips != 0 {
			scRect := observerPaddingBoxInWindow(t, a, shift, hasPinnedX, pinnedXF, innerShiftX, scale)
			if scRect.Empty() {
				return VisibilityInfo{}
			}
			sc64, scOK := toRect64(scRect)
			if !scOK || !accumulateStaticClip64(&staticClip, &hasStaticClip, sc64) {
				return VisibilityInfo{}
			}
		}
		if isPinnedRowActive(a) {
			directChild := n
			if i > 0 {
				directChild = anc[i-1]
			}
			applyObserverPinnedAncestor(t, a, directChild, scale, &occluders, &hasPinnedX, &pinnedXF, &innerShiftX)
		}
	}

	// Project target rect preserving zero-area sentinel coordinates.
	elem64, ok := toRect64(observerRectInWindow(n.bounds, shift, hasPinnedX, pinnedXF, innerShiftX, scale))
	if !ok {
		return VisibilityInfo{}
	}
	return finalizeVisibilityWithOccluders(elem64, elemArea, isSentinel, hasStaticClip, staticClip, eff, opts.Threshold, &occluders)
}

func (p *framePipeline) promotePendingVisRemovals() bool {
	obs := &p.tree.observers
	if len(obs.pendingVisRemoved) == 0 {
		return false
	}
	if len(obs.pendingVisRemoved) > 1 {
		slices.SortFunc(obs.pendingVisRemoved, func(a, b visRemovalRecord) int {
			if c := cmp.Compare(a.docOrder, b.docOrder); c != 0 {
				return c
			}
			return cmp.Compare(a.nodeID, b.nodeID)
		})
	}
	for i := range obs.pendingVisRemoved {
		rec := obs.pendingVisRemoved[i]
		p.lifecycle.observerEvents.enqueue(observerEvent{
			kind:      obsEventVisRemoval,
			nodeID:    rec.nodeID,
			removalFn: rec.fn,
			cx:        rec.cx,
			now:       p.now,
		})
	}
	clear(obs.pendingVisRemoved)
	obs.pendingVisRemoved = obs.pendingVisRemoved[:0]
	return true
}

func (p *framePipeline) commitGeometryObservers(root *RenderNode, st *presentRestartState, scrollChanged bool) {
	if p == nil || p.verifyOnly || p.tree == nil || !p.tree.canDeliverObservers() {
		return
	}
	t := p.tree
	obs := &t.observers

	// Promote persisted removals strictly BEFORE live events of this frame.
	hadRemoved := p.promotePendingVisRemovals()

	var themeVer uint64
	if t.themeDep != nil {
		themeVer = t.themeDep.depVersion()
	}
	dir := t.effectiveLayoutDir()
	themeVerChanged := themeVer != obs.lastCommittedThemeVer
	dirChanged := dir != obs.lastCommittedDir

	if p.frameRecoveryRounds > 0 || (st != nil && (st.hadPhase1 || st.hadOverlayReconcile || st.hadPostLayoutReconcile || st.overlayOrderPublished || len(st.deactivatedOverlays) > 0)) {
		obs.orderDirty = true
	}

	if len(obs.active) == 0 {
		obs.ordered = obs.ordered[:0]
		obs.orderDirty = false
		obs.dirty = false
		obs.lastCommittedThemeVer = themeVer
		obs.lastCommittedDir = dir
		return
	}

	needEval := obs.dirty ||
		obs.orderDirty ||
		hadRemoved ||
		scrollChanged ||
		p.frameRecoveryRounds > 0 ||
		(st != nil && (st.hadPhase1 ||
			st.hadOverlayReconcile ||
			st.hadPostLayoutReconcile ||
			st.overlayOrderPublished ||
			st.mainLayoutsChanged ||
			st.overlayLayoutsChanged ||
			st.mainPostLayoutChanged ||
			st.postLayoutPlacedLen > 0 ||
			st.relocatedLen > 0 ||
			len(st.deactivatedOverlays) > 0 ||
			st.vpChangedEver))

	if needEval {
		if obs.orderDirty {
			t.ensureObserverOrder(root)
		}
		obs.dirty = false
		var viewport Rect
		if st != nil {
			viewport = Rect{Width: st.width, Height: st.height}
		} else {
			viewport = Rect{Width: p.viewWidth, Height: p.viewHeight}
		}
		p.evalOrderedObservers(viewport)
	} else if themeVerChanged || dirChanged {
		p.refreshObserverCommittedCxOnly()
	}

	obs.lastCommittedThemeVer = themeVer
	obs.lastCommittedDir = dir
}

func (p *framePipeline) evalOrderedObservers(viewport Rect) {
	t := p.tree
	for _, id := range t.observers.ordered {
		n := t.arena.resolve(id)
		oc := n.observerCold()
		if oc == nil {
			continue
		}
		syncObserverCommittedCx(t, n, oc)
		syncObserverBounds(t, n, oc)
		if oc.onSizeChange != nil {
			if sz, ok := evalNodeSizeObserver(n); ok && (!oc.hasCommittedSize || oc.lastCommittedSize != sz) {
				oc.hasCommittedSize = true
				oc.lastCommittedSize = sz
				p.lifecycle.observerEvents.enqueue(observerEvent{
					kind:      obsEventSize,
					nodeID:    n.id,
					regGen:    oc.sizeRegGen,
					size:      sz,
					cx:        oc.lastCommittedCx,
					ownerComp: oc.lastCommittedComp,
					now:       p.now,
				})
			}
		}
		if oc.isVisActive() && oc.onVisibility != nil {
			oc.lastVisReport = oc.onVisibility
			info := computeNodeVisibility(t, n, viewport, oc.visOpts)
			nextState := visStateFalse
			if info.Visible {
				nextState = visStateTrue
			}
			if oc.committedVis != nextState {
				oc.committedVis = nextState
				p.lifecycle.observerEvents.enqueue(observerEvent{
					kind:      obsEventVisibility,
					nodeID:    n.id,
					regGen:    oc.visRegGen,
					vis:       info,
					cx:        oc.lastCommittedCx,
					ownerComp: oc.lastCommittedComp,
					now:       p.now,
				})
			}
		}
	}
}

func (p *framePipeline) refreshObserverCommittedCxOnly() {
	t := p.tree
	for _, id := range t.observers.ordered {
		n := t.arena.resolve(id)
		oc := n.observerCold()
		if oc == nil {
			continue
		}
		if oc.isVisActive() {
			syncObserverCommittedCx(t, n, oc)
		}
	}
}

func (p *framePipeline) drainObserverEvents(drained *int) {
	q := &p.lifecycle.observerEvents
	if !q.hasPending() {
		return
	}
	defer q.clearScratchCx()
	for *drained < maxPostCommitEventsPerBatch && q.head < len(q.events) {
		if p.win != nil && p.win.closed {
			return
		}
		ev := q.events[q.head]
		q.events[q.head] = observerEvent{}
		q.head++
		if p.dispatchSingleObserverEvent(q, ev) {
			*drained++
		}
	}
}

func (p *framePipeline) dispatchSingleObserverEvent(q *observerEventQueue, ev observerEvent) bool {
	if ev.cx == nil {
		return false
	}
	switch ev.kind {
	case obsEventVisRemoval:
		if ev.removalFn == nil {
			return false
		}
		q.scratchCx = *ev.cx
		q.scratchCx.scope = nil
		q.scratchCx.now = ev.now
		ev.removalFn(&q.scratchCx, VisibilityInfo{})
		q.scratchCx = Cx{}
		return true
	case obsEventSize:
		n := p.tree.arena.resolve(ev.nodeID)
		oc := n.observerCold()
		if oc == nil || oc.sizeRegGen != ev.regGen || oc.onSizeChange == nil {
			return false
		}
		var scope Scope
		if ev.ownerComp.isAliveForTree(p.tree) {
			scope = ev.ownerComp
		}
		q.scratchCx = *ev.cx
		q.scratchCx.scope = scope
		q.scratchCx.now = ev.now
		oc.onSizeChange(&q.scratchCx, ev.size)
		q.scratchCx = Cx{}
		return true
	case obsEventVisibility:
		n := p.tree.arena.resolve(ev.nodeID)
		oc := n.observerCold()
		if oc == nil || oc.visRegGen != ev.regGen || !oc.isVisActive() || oc.onVisibility == nil {
			return false
		}
		// Consume-Before-Notify: update notifiedVis before invoking user callback.
		if ev.vis.Visible {
			oc.notifiedVis = visStateTrue
		} else {
			oc.notifiedVis = visStateFalse
		}
		var scope Scope
		if ev.ownerComp.isAliveForTree(p.tree) {
			scope = ev.ownerComp
		}
		q.scratchCx = *ev.cx
		q.scratchCx.scope = scope
		q.scratchCx.now = ev.now
		oc.onVisibility(&q.scratchCx, ev.vis)
		q.scratchCx = Cx{}
		return true
	default:
		return false
	}
}
