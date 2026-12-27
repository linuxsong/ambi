package core

import "fmt"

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
	visVpScratch          []Rect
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
	o.visVpScratch = nil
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
	oc.invalidVisMask |= newBits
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
		if n.isOverlayHost() {
			ov := n.overlayCold()
			if ov == nil || ov.state != overlayActive {
				return
			}
		}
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
