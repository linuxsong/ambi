//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"image"
	"math"
	"slices"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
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

func intersectRectF(a, b rectF) rectF {
	out := rectF{
		x1: max(a.x1, b.x1),
		y1: max(a.y1, b.y1),
		x2: min(a.x2, b.x2),
		y2: min(a.y2, b.y2),
	}
	if out.x2 <= out.x1 || out.y2 <= out.y1 {
		return rectF{}
	}
	return out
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

type pubNode struct {
	id            uint64
	incarnation   uint64
	parentID      uint64
	indexInParent int32
	children      []uint64
	role          Role
	rawRole       string
	actionNodeID  string
	accessibleID  string
	name          string
	description   string
	states        [2]uint32
	screenRect    rectI32
	windowRect    rectI32
	parentRect    rectI32
	parentOriginX int64
	parentOriginY int64
	layer         ComponentLayer
	mdiZOrder     int16
	alpha         float64
	focusable     bool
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
	winID     uint64
	winEpoch  uint64
	pubEpoch  uint64
	order     uint64
	rootID    uint64
	queue     *epochWriteQueue
	nodes     map[uint64]*pubNode
	sortedIDs []uint64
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

type buildContext struct {
	winEpoch      uint64
	winFocused    bool
	scale         float64
	hasBounds     bool
	inner         image.Rectangle
	prevKeys      map[nodeKey]nodeEntry
	nextKeys      map[nodeKey]nodeEntry
	seenRawID     map[string]int
	seenAnon      map[anonKey]int
	nodes         map[uint64]*pubNode
	nextID        *atomic.Uint64
	nextIncarnate *atomic.Uint64
}

type anonKey struct {
	parentID uint64
	role     string
}

type geoFrame struct {
	shiftX      float64
	shiftY      float64
	parentRawX1 float64
	parentRawY1 float64
	hasClip     bool
	clipRect    rectF
}

func normalizeScale(scale float64) float64 {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 1
	}
	return scale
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
) (*winSnapshot, map[nodeKey]nodeEntry) {
	if root == nil || root.Role == "webview" {
		return &winSnapshot{
			winID:    winID,
			winEpoch: winEpoch,
			pubEpoch: pubEpoch,
			order:    order,
		}, make(map[nodeKey]nodeEntry)
	}
	bc := &buildContext{
		winEpoch:      winEpoch,
		winFocused:    winFocused,
		scale:         normalizeScale(scale),
		hasBounds:     hasBounds,
		inner:         inner,
		prevKeys:      prevKeys,
		nextKeys:      make(map[nodeKey]nodeEntry),
		seenRawID:     make(map[string]int),
		seenAnon:      make(map[anonKey]int),
		nodes:         make(map[uint64]*pubNode),
		nextID:        nextID,
		nextIncarnate: nextIncarnate,
	}
	rootNode := bc.buildNode(root, 0, 0, geoFrame{})
	sortedIDs := make([]uint64, 0, len(bc.nodes))
	for id := range bc.nodes {
		sortedIDs = append(sortedIDs, id)
	}
	slices.Sort(sortedIDs)
	return &winSnapshot{
		winID:     winID,
		winEpoch:  winEpoch,
		pubEpoch:  pubEpoch,
		order:     order,
		rootID:    rootNode.id,
		nodes:     bc.nodes,
		sortedIDs: sortedIDs,
	}, bc.nextKeys
}

func (bc *buildContext) allocEntry(n *platform.AXNode, parentID uint64) nodeEntry {
	var key nodeKey
	if n.ID != "" {
		occ := bc.seenRawID[n.ID]
		bc.seenRawID[n.ID] = occ + 1
		key = nodeKey{hasRawID: true, rawID: n.ID, occurrence: occ}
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

func (bc *buildContext) computeCoords(n *platform.AXNode, isRoot bool, gf geoFrame) (screen, window, parent rectI32, childGeo geoFrame) {
	wx1 := float64(n.X) + gf.shiftX
	wy1 := float64(n.Y) + gf.shiftY
	rawWin := rectF{
		x1: wx1 * bc.scale,
		y1: wy1 * bc.scale,
		x2: (wx1 + float64(n.W)) * bc.scale,
		y2: (wy1 + float64(n.H)) * bc.scale,
	}
	if isRoot && bc.hasBounds && bc.inner.Dx() > 0 && bc.inner.Dy() > 0 {
		rawWin = rectF{x1: 0, y1: 0, x2: float64(bc.inner.Dx()), y2: float64(bc.inner.Dy())}
	}
	visWin := rawWin
	if gf.hasClip {
		visWin = intersectRectF(rawWin, gf.clipRect)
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
	childGeo = geoFrame{
		shiftX:      gf.shiftX,
		shiftY:      gf.shiftY,
		parentRawX1: rawWin.x1,
		parentRawY1: rawWin.y1,
		hasClip:     gf.hasClip,
		clipRect:    gf.clipRect,
	}
	if n.Scroller {
		childGeo.shiftX += float64(n.ShiftX)
		childGeo.shiftY += float64(n.ShiftY)
		if gf.hasClip {
			childGeo.clipRect = intersectRectF(gf.clipRect, rawWin)
		} else {
			childGeo.clipRect = rawWin
		}
		childGeo.hasClip = true
	}
	return screen, window, parent, childGeo
}

func (bc *buildContext) buildNode(n *platform.AXNode, parentID uint64, indexInParent int32, gf geoFrame) *pubNode {
	entry := bc.allocEntry(n, parentID)
	isRoot := parentID == 0
	screen, window, parent, childGeo := bc.computeCoords(n, isRoot, gf)
	role := skeletonRole(n)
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
		role:          role,
		rawRole:       n.Role,
		actionNodeID:  n.ID,
		accessibleID:  sanitizeText(n.ID),
		name:          sanitizeText(n.Label),
		description:   sanitizeText(n.Description),
		states:        skeletonStates(n, isRoot, bc.winFocused),
		screenRect:    screen,
		windowRect:    window,
		parentRect:    parent,
		parentOriginX: parentOriginX,
		parentOriginY: parentOriginY,
		layer:         layer,
		alpha:         1.0,
		focusable:     isFocusableNode(n),
	}
	bc.nodes[entry.id] = pn
	if len(n.Children) == 0 {
		return pn
	}
	pn.children = make([]uint64, 0, len(n.Children))
	for _, child := range n.Children {
		if child == nil || child.Role == "webview" {
			continue
		}
		cn := bc.buildNode(child, entry.id, int32(len(pn.children)), childGeo)
		pn.children = append(pn.children, cn.id)
	}
	return pn
}

func skeletonRole(n *platform.AXNode) Role {
	switch n.Role {
	case "window":
		return RoleFrame
	case "button":
		if n.Checked >= 0 {
			return RoleToggleButton
		}
		return RoleButton
	case "checkbox":
		return RoleCheckBox
	case "radio":
		return RoleRadioButton
	case "textfield", "searchbox":
		if n.Secure {
			return RolePasswordText
		}
		return RoleEntry
	case "statictext", "text":
		return RoleLabel
	case "scrollarea":
		return RoleScrollPane
	case "list":
		return RoleList
	case "listbox":
		return RoleListBox
	case "option", "listitem":
		return RoleListItem
	case "row":
		return RoleTableRow
	default:
		return RolePanel
	}
}

func roleName(r Role) string {
	switch r {
	case RoleApplication:
		return "application"
	case RoleFrame:
		return "frame"
	case RoleButton:
		return "push button"
	case RoleToggleButton:
		return "toggle button"
	case RoleCheckBox:
		return "check box"
	case RoleRadioButton:
		return "radio button"
	case RoleEntry:
		return "entry"
	case RolePasswordText:
		return "password text"
	case RoleLabel:
		return "label"
	case RoleScrollPane:
		return "scroll pane"
	case RoleList:
		return "list"
	case RoleListBox:
		return "list box"
	case RoleListItem:
		return "list item"
	case RoleTableRow:
		return "table row"
	case RolePanel:
		return "panel"
	default:
		return "unknown"
	}
}

func skeletonStates(n *platform.AXNode, isRoot, winFocused bool) [2]uint32 {
	var states []State
	states = append(states, StateVisible, StateShowing)
	if !n.Disabled {
		states = append(states, StateEnabled, StateSensitive)
	}
	if isRoot && winFocused {
		states = append(states, StateActive)
	}
	if isFocusableNode(n) {
		states = append(states, StateFocusable)
	}
	if n.Focused {
		states = append(states, StateFocused)
	}
	switch n.Checked {
	case 1:
		states = append(states, StateChecked)
	case 2:
		states = append(states, StateIndeterminate)
	}
	if n.Selected {
		states = append(states, StateSelected)
	}
	return StateBitmask(states...)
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
