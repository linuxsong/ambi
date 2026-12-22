package core

import "reflect"

type dirtyFlags uint16

const (
	dirtyReconcile    dirtyFlags = 1 << iota // Phase 1: reconcile subtree
	subDirtyReconcile                        // Phase 1: descendant needs reconcile
	dirtyStyle                               // Phase 2: recompute style and inherited context
	dirtyLayout                              // Phase 3: relayout subtree
	dirtyPaint                               // Phase 4a: repaint node
	dirtySemantics                           // Phase 4b: rebuild semantics export
	dirtySummary                             // Phase 3d: recompute subtree summary
)

type nodeKind uint8

const (
	kindDiv nodeKind = iota
	kindText
	kindComponent
	kindFunc
)

func kindTagName(k nodeKind) string {
	switch k {
	case kindDiv:
		return "div"
	case kindText:
		return "text"
	case kindComponent:
		return "component"
	case kindFunc:
		return "func"
	default:
		return "node"
	}
}

type nodeFlags uint32

const (
	flagMounted    nodeFlags = 1 << iota // committed at least once
	flagOwnPrivate                       // node explicitly sets Private()
	flagDead                             // unmounted; awaiting end-of-frame arena recycle
)

// RenderNode is the mutable retained UI tree node owned exclusively by the UI thread.
// All pointer fields live in the first 32 bytes so Go GC ptrdata stays <= 32 B.
type RenderNode struct {
	// Pointer prefix block (all pointers inside first 32 B; children Len/Cap are scalars).
	parentPtr     *RenderNode
	cold          *nodeCold
	declaredStyle Style
	children      []*RenderNode

	// Value-only hot block (zero pointers).
	id    NodeID
	flags nodeFlags
	dirty dirtyFlags
	kind  nodeKind
}

type nodeEnvScope struct {
	scope *envScope
	equal func(a, b any) bool
}

type themeScopeCold struct {
	override *Theme
	dep      *sourceCore
}

type textCold struct {
	content string
}

type eachSlotKey struct {
	flowPath  uint64
	slotIndex int32
}

type eachState struct {
	rows map[string]NodeID
}

type nodeCold struct {
	// Identity and logical slot coordinates.
	slotIndex       int32
	flowPath        uint64
	key             string
	hasKey          bool
	globalKey       GlobalKey
	explicitID      string
	scopeIDs        []string
	inEachRow       bool
	eachRowKey      string
	eachRowScopePos int
	ref             *Ref

	// Style extensions.
	styleChain    styleChain
	paintBindings *PaintBindings

	// Text payload.
	text *textCold

	// Component / Func payload.
	comp      *componentSlot
	compType  reflect.Type
	propsType reflect.Type
	buildFn   func(*Cx) Element
	buildSub  *nodeSubscriber

	// Environment and theme scopes.
	envScopes []nodeEnvScope
	theme     *themeScopeCold

	// Keyed Each / EachList row mapping (key -> live NodeID).
	eachMap map[eachSlotKey]*eachState
}

func (n *RenderNode) ensureCold() *nodeCold {
	if n.cold == nil {
		n.cold = &nodeCold{}
	}
	return n.cold
}

func (n *RenderNode) logicalSlotIndex(physicalIndex int) int32 {
	if n != nil && n.cold != nil {
		return n.cold.slotIndex
	}
	return int32(physicalIndex)
}

func (n *RenderNode) nodeFlowPath() uint64 {
	if n == nil || n.cold == nil {
		return 0
	}
	return n.cold.flowPath
}

func (n *RenderNode) nodeKey() (string, bool) {
	if n == nil || n.cold == nil {
		return "", false
	}
	return n.cold.key, n.cold.hasKey
}

func (n *RenderNode) globalKey() GlobalKey {
	if n == nil || n.cold == nil {
		return GlobalKey{}
	}
	return n.cold.globalKey
}

func (n *RenderNode) hasPaintBindings() bool {
	return n != nil && n.cold != nil && n.cold.paintBindings != nil
}
