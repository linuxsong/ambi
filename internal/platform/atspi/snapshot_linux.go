//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"image"
	"math"
	"slices"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func (r rectI32) containsInt64(x, y int64) bool {
	if r.w <= 0 || r.h <= 0 {
		return false
	}
	rx, ry := int64(r.x), int64(r.y)
	return x >= rx && y >= ry && x < rx+int64(r.w) && y < ry+int64(r.h)
}

func (r rectI32) contains(x, y int32) bool {
	return r.containsInt64(int64(x), int64(y))
}

func roundCoordInt64(v float64) int64 {
	if math.IsNaN(v) {
		return 0
	}
	r := math.Round(v)
	if r >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	if r <= float64(math.MinInt64) {
		return math.MinInt64
	}
	return int64(r)
}

type rectF struct {
	x1, y1, x2, y2 float64
}

type rectI32 struct {
	x, y, w, h int32
}

// rectWire encodes the AT-SPI2 (iiii) extents struct.
type rectWire struct {
	X, Y, W, H int32
}

func (r rectI32) wire() rectWire {
	return rectWire{X: r.x, Y: r.y, W: r.w, H: r.h}
}

func clampInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// roundRectI32 rounds both edges with math.Round so clipped and shifted boxes
// stay edge-consistent; empty, NaN, or collapsed boxes normalize to (0,0,0,0).
func roundRectI32(r rectF) rectI32 {
	if !(r.x2 > r.x1 && r.y2 > r.y1) {
		return rectI32{}
	}
	x1 := roundCoordInt64(r.x1)
	y1 := roundCoordInt64(r.y1)
	x2 := roundCoordInt64(r.x2)
	y2 := roundCoordInt64(r.y2)
	if x2 <= x1 || y2 <= y1 {
		return rectI32{}
	}
	return rectI32{
		x: clampInt32(x1),
		y: clampInt32(y1),
		w: clampInt32(x2 - x1),
		h: clampInt32(y2 - y1),
	}
}

type nodeKey struct {
	hasRawID   bool
	rawID      string
	parentID   uint64
	role       string
	occurrence int
}

type nodeEntry struct {
	id          uint64
	incarnation uint64
}

// nodeRelations stores immutable, frame-local target node IDs derived once per
// snapshot for AT-SPI2 Accessible.GetRelationSet.
type nodeRelations struct {
	labelFor       []uint64
	labelledBy     []uint64
	descriptionFor []uint64
	describedBy    []uint64
}

type relationReq struct {
	sourceID       uint64
	labelledByIDs  []string
	describedByIDs []string
	labelDerived   bool
	descDerived    bool
}

type pubNode struct {
	id                 uint64
	incarnation        uint64
	parentID           uint64
	indexInParent      int32
	children           []uint64
	ifaces             ifaceMask
	role               Role
	rawRole            string
	actionNodeID       string
	accessibleID       string
	name               string
	description        string
	states             [2]uint32
	attrs              []attrKV
	actions            []actionEntry
	value              pubValue
	table              *pubTable
	tableCell          *pubTableCell
	selection          *pubSelection
	text               *pubText
	fp                 actionFingerprint
	screenRect         rectI32
	windowRect         rectI32
	parentRect         rectI32
	parentOriginX      int64
	parentOriginY      int64
	layer              ComponentLayer
	mdiZOrder          int16
	alpha              float64
	focusable          bool
	selected           bool
	isHeaderRow        bool
	activeDescendantID uint64
	relations          *nodeRelations
}

func (n *pubNode) ensureRelations() *nodeRelations {
	if n.relations == nil {
		n.relations = &nodeRelations{}
	}
	return n.relations
}

func (n *pubNode) rectForCoord(coord uint32) rectI32 {
	switch CoordType(coord) {
	case CoordScreen:
		return n.screenRect
	case CoordWindow:
		return n.windowRect
	case CoordParent:
		return n.parentRect
	default:
		return rectI32{}
	}
}

type winSnapshot struct {
	winID          uint64
	winEpoch       uint64
	pubEpoch       uint64
	order          uint64
	rootID         uint64
	fallbackSlotID uint64
	windowActive   bool
	queue          *epochWriteQueue
	nodes          map[uint64]*pubNode
	sortedIDs      []uint64
}

type busSnapshot struct {
	connGen      uint64
	windows      map[uint64]*winSnapshot
	rootEpochs   []uint64 // Published windows (rootID != 0) ordered by registration order.
	sortedEpochs []uint64 // All live windows ordered by ascending winEpoch for Introspect.
}

func (s *busSnapshot) rootIndex(winEpoch uint64) int32 {
	for i, ep := range s.rootEpochs {
		if ep == winEpoch {
			return int32(i)
		}
	}
	return -1
}

type activeDescReq struct {
	containerNodeID uint64
	targetRawID     string
}

type buildContext struct {
	winEpoch         uint64
	winFocused       bool
	scale            float64
	hasBounds        bool
	inner            image.Rectangle
	prevKeys         map[nodeKey]nodeEntry
	nextKeys         map[nodeKey]nodeEntry
	idCounts         map[string]int
	uniquePubByRawID map[string]uint64
	seenAnon         map[anonKey]int
	nodes            map[uint64]*pubNode
	visiting         map[*platform.AXNode]struct{}
	activeRequests   []activeDescReq
	relationRequests []relationReq
	relDerivedName   map[uint64]struct{}
	focusedFieldID   string
	textTargets      []textTarget
	nextID           *atomic.Uint64
	nextIncarnate    *atomic.Uint64
}

type anonKey struct {
	parentID uint64
	role     string
}

type geoFrame struct {
	dx, dy      float32     // accumulated logical scroll offset
	hasClip     bool        // whether logical clipRect is active
	clipRect    axplan.Rect // logical content-space clip rect
	parentRawX1 float64     // true parent pubNode unclipped physical X origin (CoordParent)
	parentRawY1 float64     // true parent pubNode unclipped physical Y origin (CoordParent)
}

func normalizeScale(scale float64) float64 {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 1
	}
	return scale
}

func scanUniqueIDs(root *platform.AXNode) map[string]int {
	if root == nil || root.Role == "webview" {
		return nil
	}
	counts := make(map[string]int)
	visiting := make(map[*platform.AXNode]struct{})
	walkUniqueIDs(root, nil, 0, visiting, counts)
	return counts
}

func walkUniqueIDs(
	n *platform.AXNode,
	tp *axplan.TablePlan,
	depth int,
	visiting map[*platform.AXNode]struct{},
	counts map[string]int,
) {
	if n == nil || n.Role == "webview" || depth > maxTreeDepth {
		return
	}
	if _, seen := visiting[n]; seen {
		return
	}
	visiting[n] = struct{}{}
	defer delete(visiting, n)

	isRoot := depth == 0
	if !isRoot && isTablePassthrough(tp, n) {
		for _, child := range n.Children {
			walkUniqueIDs(child, tp, depth+1, visiting, counts)
		}
		return
	}
	if shouldFlattenGroup(n, isRoot) {
		for _, child := range n.Children {
			walkUniqueIDs(child, nil, depth+1, visiting, counts)
		}
		return
	}
	if n.ID != "" {
		counts[n.ID]++
	}
	var childTP *axplan.TablePlan
	if !isRoot {
		childTP = planTablePtr(n)
		if isRetainedTableWrapper(tp, n) {
			childTP = tp
		}
	}
	for _, child := range n.Children {
		walkUniqueIDs(child, childTP, depth+1, visiting, counts)
	}
}

func buildWindowSnapshot(
	winID, winEpoch, pubEpoch, order uint64,
	root *platform.AXNode,
	winFocused bool,
	scale float64,
	hasBounds bool,
	inner image.Rectangle,
	prevKeys map[nodeKey]nodeEntry,
	nextID, nextIncarnate *atomic.Uint64,
) (*winSnapshot, map[nodeKey]nodeEntry, string) {
	ws, nextKeys, focusedFieldID, _, _ := buildWindowSnapshotWithText(
		winID,
		winEpoch,
		pubEpoch,
		order,
		root,
		winFocused,
		scale,
		hasBounds,
		inner,
		prevKeys,
		nextID,
		nextIncarnate,
		nil,
		nil,
		nil,
	)
	return ws, nextKeys, focusedFieldID
}

func (bc *buildContext) isUniqueID(rawID string) bool {
	return rawID != "" && bc.idCounts[rawID] == 1
}

func (bc *buildContext) allocEntry(n *platform.AXNode, parentID uint64, uniqueID bool) nodeEntry {
	var key nodeKey
	if uniqueID {
		key = nodeKey{hasRawID: true, rawID: n.ID}
	} else {
		ak := anonKey{parentID: parentID, role: n.Role}
		occ := bc.seenAnon[ak]
		bc.seenAnon[ak] = occ + 1
		key = nodeKey{parentID: parentID, role: n.Role, occurrence: occ}
	}
	if prev, ok := bc.prevKeys[key]; ok {
		bc.nextKeys[key] = prev
		return prev
	}
	entry := nodeEntry{
		id:          bc.nextID.Add(1),
		incarnation: bc.nextIncarnate.Add(1),
	}
	bc.nextKeys[key] = entry
	return entry
}

func advanceScrollerGeo(n *platform.AXNode, gf geoFrame) geoFrame {
	if !n.Scroller {
		return gf
	}
	nodeRect := axplan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H}
	childClip, childVisible, nextDX, nextDY := axplan.EnterScroller(
		nodeRect, n.ShiftX, n.ShiftY, gf.clipRect, gf.hasClip, gf.dx, gf.dy,
	)
	out := geoFrame{
		parentRawX1: gf.parentRawX1,
		parentRawY1: gf.parentRawY1,
		hasClip:     true,
	}
	if !childVisible {
		return out
	}
	out.clipRect = childClip
	out.dx = nextDX
	out.dy = nextDY
	return out
}

func (bc *buildContext) computeCoords(n *platform.AXNode, isRoot bool, gf geoFrame) (screen, window, parent rectI32, showing bool, childGeo geoFrame) {
	rawX1 := (float64(n.X) + float64(gf.dx)) * bc.scale
	rawY1 := (float64(n.Y) + float64(gf.dy)) * bc.scale
	var visWin rectF
	if gf.hasClip {
		nodeRect := axplan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H}
		visRect, vis := axplan.ClipRect(nodeRect, gf.clipRect)
		showing = vis
		if vis {
			visWin = rectF{
				x1: (float64(visRect.X) + float64(gf.dx)) * bc.scale,
				y1: (float64(visRect.Y) + float64(gf.dy)) * bc.scale,
				x2: (float64(visRect.X) + float64(visRect.W) + float64(gf.dx)) * bc.scale,
				y2: (float64(visRect.Y) + float64(visRect.H) + float64(gf.dy)) * bc.scale,
			}
		}
	} else {
		showing = true
		if isRoot && bc.hasBounds && bc.inner.Dx() > 0 && bc.inner.Dy() > 0 {
			rawX1 = 0
			rawY1 = 0
			visWin = rectF{x1: 0, y1: 0, x2: float64(bc.inner.Dx()), y2: float64(bc.inner.Dy())}
		} else {
			visWin = rectF{
				x1: rawX1,
				y1: rawY1,
				x2: (float64(n.X) + float64(n.W) + float64(gf.dx)) * bc.scale,
				y2: (float64(n.Y) + float64(n.H) + float64(gf.dy)) * bc.scale,
			}
		}
	}
	window = roundRectI32(visWin)
	if window.w > 0 && window.h > 0 {
		if bc.hasBounds {
			ox := float64(bc.inner.Min.X)
			oy := float64(bc.inner.Min.Y)
			screen = roundRectI32(rectF{x1: visWin.x1 + ox, y1: visWin.y1 + oy, x2: visWin.x2 + ox, y2: visWin.y2 + oy})
		} else {
			// ADR-039 §6.4: Wayland exposes CoordScreen equal to CoordWindow.
			screen = window
		}
		if isRoot {
			parent = screen
		} else {
			px := roundCoordInt64(gf.parentRawX1)
			py := roundCoordInt64(gf.parentRawY1)
			parent = rectI32{
				x: clampInt32(int64(window.x) - px),
				y: clampInt32(int64(window.y) - py),
				w: window.w,
				h: window.h,
			}
		}
	}
	childGeo = advanceScrollerGeo(n, geoFrame{
		dx:          gf.dx,
		dy:          gf.dy,
		hasClip:     gf.hasClip,
		clipRect:    gf.clipRect,
		parentRawX1: rawX1,
		parentRawY1: rawY1,
	})
	return screen, window, parent, showing, childGeo
}

func (bc *buildContext) buildNode(
	n *platform.AXNode,
	parentID uint64,
	indexInParent int32,
	gf geoFrame,
	pctx treeParentCtx,
	parentTP *axplan.TablePlan,
	depth int,
) *pubNode {
	bc.visiting[n] = struct{}{}
	defer delete(bc.visiting, n)

	isRoot := parentID == 0
	uniqueID := bc.isUniqueID(n.ID)
	entry := bc.allocEntry(n, parentID, uniqueID)
	actionNodeID := ""
	if uniqueID {
		actionNodeID = n.ID
		bc.uniquePubByRawID[n.ID] = entry.id
	}
	if bc.focusedFieldID == "" && n.Focused && uniqueID && axplan.IsTextFieldLike(n) {
		bc.focusedFieldID = n.ID
	}

	var tp *axplan.TablePlan
	if !isRoot {
		tp = planTablePtr(n)
	}
	effectiveFocused, effectiveActiveID, effectiveMulti := resolveFocusAndMulti(n, tp, depth, bc.visiting)
	if effectiveFocused && effectiveActiveID != "" {
		bc.activeRequests = append(bc.activeRequests, activeDescReq{
			containerNodeID: entry.id,
			targetRawID:     effectiveActiveID,
		})
	}

	screen, window, parent, showing, childGeo := bc.computeCoords(n, isRoot, gf)
	effectivePctx := pctx
	if pctx.inTableRow && n.Role == "row" {
		// Isolate malformed nested row -> row before mapping role, states, attrs, or fp.
		effectivePctx = treeParentCtx{live: pctx.live}
	}
	role, xmlRole := mapRole(n, isRoot, effectivePctx)
	nodeLive := resolveNodeLive(n, effectivePctx.live)
	isHeaderRow := registerTableRow(effectivePctx, n, entry.id)
	focusable := isFocusableNode(n) && uniqueID
	states := buildStates(nodeStateInput{
		node:            n,
		isRoot:          isRoot,
		winFocused:      bc.winFocused,
		showing:         showing,
		focusable:       focusable,
		focused:         effectiveFocused,
		multiselectable: effectiveMulti,
		parentCtx:       effectivePctx,
		isHeaderRow:     isHeaderRow,
	})
	actions := buildActions(n)
	val, hasValue := buildValue(n, actionNodeID)
	ifaces := ifaceAccessible | ifaceComponent
	if len(actions) > 0 {
		ifaces |= ifaceAction
	}
	if hasValue {
		ifaces |= ifaceValue
	}
	var tableBuilder *pubTable
	var headerRows map[*platform.AXNode]bool
	if tp != nil {
		tableBuilder = newPubTableBuilder(tp, effectiveMulti)
		headerRows = buildHeaderRowSet(tp)
		ifaces |= ifaceTable
	}
	tableCell := buildTableCell(effectivePctx, n, entry.id)
	if tableCell != nil {
		ifaces |= ifaceTableCell
	}
	hasText := exposesTextInterface(n)
	if hasText {
		ifaces |= ifaceText
	}
	if exposesEditableTextInterface(n) {
		ifaces |= ifaceEditableText
	}
	var fp actionFingerprint
	if actionNodeID != "" && (focusable || len(actions) > 0 || val.writable ||
		exposesSelectionInterface(role) ||
		tp != nil ||
		effectivePctx.inTable ||
		isSelectableMember(n, effectivePctx) ||
		isDirectSelectionMember(effectivePctx.rawRole, n.Role, false) ||
		ifaces.has(ifaceText) || ifaces.has(ifaceEditableText)) {
		fp = captureFingerprint(n)
	}
	layer := LayerWidget
	if isRoot {
		layer = LayerWindow
	}
	var parentOriginX, parentOriginY int64
	if !isRoot {
		parentOriginX = roundCoordInt64(gf.parentRawX1)
		parentOriginY = roundCoordInt64(gf.parentRawY1)
	}
	pn := &pubNode{
		id:            entry.id,
		incarnation:   entry.incarnation,
		parentID:      parentID,
		indexInParent: indexInParent,
		ifaces:        ifaces,
		role:          role,
		rawRole:       n.Role,
		actionNodeID:  actionNodeID,
		accessibleID:  sanitizeText(n.ID),
		name:          sanitizeText(n.Label),
		description:   sanitizeText(n.Description),
		states:        states,
		attrs:         buildAttrs(n, xmlRole, effectivePctx, nodeLive),
		actions:       actions,
		value:         val,
		table:         tableBuilder,
		tableCell:     tableCell,
		fp:            fp,
		screenRect:    screen,
		windowRect:    window,
		parentRect:    parent,
		parentOriginX: parentOriginX,
		parentOriginY: parentOriginY,
		layer:         layer,
		alpha:         1.0,
		focusable:     focusable,
		selected:      n.Selected,
		isHeaderRow:   isHeaderRow,
	}
	if hasText {
		tIn := makeTextBuildInput(bc, n, entry.id, actionNodeID, gf, window, parentOriginX, parentOriginY)
		if axplan.IsTextFieldLike(n) {
			bc.textTargets = append(bc.textTargets, textTarget{
				pubNode: pn,
				input:   tIn,
				focused: uniqueID && n.ID == bc.focusedFieldID,
			})
		} else {
			pn.text = buildSimpleTextPub(n, tIn)
		}
	}
	if n.LabelFromRelation {
		if bc.relDerivedName == nil {
			bc.relDerivedName = make(map[uint64]struct{})
		}
		bc.relDerivedName[entry.id] = struct{}{}
	}
	wantLabelRel := n.LabelFromRelation && len(n.LabelledByIDs) > 0
	wantDescRel := n.DescFromRelation && len(n.DescribedByIDs) > 0
	if wantLabelRel || wantDescRel {
		bc.relationRequests = append(bc.relationRequests, relationReq{
			sourceID:       entry.id,
			labelledByIDs:  n.LabelledByIDs,
			describedByIDs: n.DescribedByIDs,
			labelDerived:   wantLabelRel,
			descDerived:    wantDescRel,
		})
	}
	bc.nodes[entry.id] = pn
	childTP := tp
	childCtx := nextParentCtx(n, isRoot, role, entry.id, tp, headerRows, tableBuilder, effectivePctx, nodeLive)
	if !isRoot && isRetainedTableWrapper(parentTP, n) {
		childTP = parentTP
		childCtx = effectivePctx
		childCtx.live = nodeLive
	}
	bc.appendChildren(pn, n.Children, childGeo, childCtx, childTP, depth+1)
	if tableBuilder != nil {
		finalizeTable(tableBuilder)
	}
	if exposesSelectionInterface(role) {
		pn.ifaces |= ifaceSelection
		pn.selection = buildSelection(bc.nodes, pn, n.Role, effectiveMulti)
	}
	return pn
}

func (bc *buildContext) appendChildren(
	parent *pubNode,
	children []*platform.AXNode,
	gf geoFrame,
	pctx treeParentCtx,
	tp *axplan.TablePlan,
	depth int,
) {
	if depth > maxTreeDepth || len(children) == 0 {
		return
	}
	for _, child := range children {
		if child == nil || child.Role == "webview" {
			continue
		}
		if _, seen := bc.visiting[child]; seen {
			continue
		}
		if isTablePassthrough(tp, child) {
			bc.visiting[child] = struct{}{}
			passGeo := advanceScrollerGeo(child, gf)
			passCtx := pctx
			passCtx.live = resolveNodeLive(child, pctx.live)
			bc.appendChildren(parent, child.Children, passGeo, passCtx, tp, depth+1)
			delete(bc.visiting, child)
			continue
		}
		if shouldFlattenGroup(child, false) {
			bc.visiting[child] = struct{}{}
			bc.appendChildren(parent, child.Children, gf, pctx, nil, depth+1)
			delete(bc.visiting, child)
			continue
		}
		cn := bc.buildNode(child, parent.id, int32(len(parent.children)), gf, pctx, tp, depth)
		parent.children = append(parent.children, cn.id)
	}
}

func resolveFocusAndMulti(
	n *platform.AXNode,
	tp *axplan.TablePlan,
	depth int,
	visiting map[*platform.AXNode]struct{},
) (focused bool, activeID string, multi bool) {
	focused = n.Focused
	activeID = n.ActiveDescendantID
	multi = n.Multiselectable
	if tp != nil {
		focused = tp.Focused
		activeID = tp.FocusActiveID
		if activeID == "" {
			activeID = tp.DataListActiveDescendant
		}
		multi = n.Multiselectable || tp.DataListMultiselectable
		return focused, activeID, multi
	}
	if focused && activeID == "" && !multi && (n.Role == "list" || n.Role == "tree") {
		activeID = findSingleSelectedChildID(n.Children, depth+1, visiting)
	}
	return focused, activeID, multi
}

func findSingleSelectedChildID(children []*platform.AXNode, depth int, visiting map[*platform.AXNode]struct{}) string {
	selectedCount := 0
	singleID := ""
	var walk func(nodes []*platform.AXNode, d int)
	walk = func(nodes []*platform.AXNode, d int) {
		if d > maxTreeDepth || selectedCount > 1 {
			return
		}
		for _, c := range nodes {
			if c == nil || c.Role == "webview" {
				continue
			}
			if _, seen := visiting[c]; seen {
				continue
			}
			if shouldFlattenGroup(c, false) {
				visiting[c] = struct{}{}
				walk(c.Children, d+1)
				delete(visiting, c)
				continue
			}
			if c.Selected && c.ID != "" {
				selectedCount++
				singleID = c.ID
				if selectedCount > 1 {
					return
				}
			}
		}
	}
	walk(children, depth)
	if selectedCount == 1 {
		return singleID
	}
	return ""
}

func (bc *buildContext) projectActiveDescendants() {
	focusedBit := StateBitmask(StateFocused)
	managesBit := StateBitmask(StateManagesDescendants)
	for _, req := range bc.activeRequests {
		if !bc.isUniqueID(req.targetRawID) {
			continue
		}
		targetID, ok := bc.uniquePubByRawID[req.targetRawID]
		if !ok || targetID == req.containerNodeID {
			continue
		}
		container := bc.nodes[req.containerNodeID]
		target := bc.nodes[targetID]
		if container == nil || target == nil {
			continue
		}
		container.states[0] &^= focusedBit[0]
		container.states[1] &^= focusedBit[1]
		container.states[0] |= managesBit[0]
		container.states[1] |= managesBit[1]
		container.activeDescendantID = targetID
		target.states[0] |= focusedBit[0]
		target.states[1] |= focusedBit[1]
	}
	// Resolve relations after the full node graph and active-descendant states
	// are built so forward and backward references resolve in a single pass.
	bc.resolveRelations()
}

func (bc *buildContext) resolveRelations() {
	if len(bc.relationRequests) == 0 {
		return
	}
	lookup := func(rawID string) (axplan.RelationTarget, bool) {
		pubID, ok := bc.uniquePubByRawID[rawID]
		if !ok {
			return axplan.RelationTarget{}, false
		}
		tn := bc.nodes[pubID]
		_, derived := bc.relDerivedName[pubID]
		return axplan.RelationTarget{
			ID:                pubID,
			Name:              tn.name,
			LabelFromRelation: derived,
		}, true
	}
	parentOf := func(nodeID uint64) (uint64, bool) {
		return bc.nodes[nodeID].parentID, true
	}
	for _, req := range bc.relationRequests {
		src := bc.nodes[req.sourceID]
		bc.applyRelationKind(src, req.labelledByIDs, src.name, req.labelDerived, false, lookup, parentOf)
		bc.applyRelationKind(src, req.describedByIDs, src.description, req.descDerived, true, lookup, parentOf)
	}
}

func (bc *buildContext) applyRelationKind(
	src *pubNode,
	rawIDs []string,
	expected string,
	derived bool,
	isDescription bool,
	lookup func(string) (axplan.RelationTarget, bool),
	parentOf func(uint64) (uint64, bool),
) {
	targets, ok := axplan.ResolveRelationTargets(axplan.RelationRequest{
		SourceID: src.id,
		RawIDs:   rawIDs,
		Expected: expected,
		Derived:  derived,
		IDCounts: bc.idCounts,
		Lookup:   lookup,
		ParentOf: parentOf,
	})
	if !ok {
		return
	}
	srcRel := src.ensureRelations()
	if isDescription {
		srcRel.describedBy = targets
	} else {
		srcRel.labelledBy = targets
	}
	for _, targetID := range targets {
		tgtRel := bc.nodes[targetID].ensureRelations()
		if isDescription {
			tgtRel.descriptionFor = append(tgtRel.descriptionFor, src.id)
		} else {
			tgtRel.labelFor = append(tgtRel.labelFor, src.id)
		}
	}
}

func isFocusableNode(n *platform.AXNode) bool {
	if n == nil || n.Disabled || n.ID == "" {
		return false
	}
	return slices.Contains(n.Actions, "focus")
}

// hitTestChildren implements AT-SPI2 Component.GetAccessibleAtPoint: it searches
// only descendants in reverse draw order and never returns the caller node.
func hitTestChildren(win *winSnapshot, node *pubNode, x, y int32, coord uint32) uint64 {
	if win == nil || node == nil || len(node.children) == 0 {
		return 0
	}
	sharedCoord := CoordType(coord)
	px, py := int64(x), int64(y)
	if sharedCoord == CoordParent {
		if node.parentID == 0 {
			sharedCoord = CoordScreen
		} else {
			sharedCoord = CoordWindow
			px += node.parentOriginX
			py += node.parentOriginY
		}
	}
	return hitTestDescendants(win, node.children, px, py, sharedCoord)
}

func hitTestDescendants(win *winSnapshot, children []uint64, px, py int64, coord CoordType) uint64 {
	for _, cid := range slices.Backward(children) {
		child := win.nodes[cid]
		if child == nil {
			continue
		}
		if hit := hitTestDescendants(win, child.children, px, py, coord); hit != 0 {
			return hit
		}
		if child.rectForCoord(uint32(coord)).containsInt64(px, py) {
			return child.id
		}
	}
	return 0
}
