package core

import (
	"reflect"

	"github.com/linuxsong/ambi/internal/layout"
)

const invalidLayoutID = layout.NodeID(^uint32(0))

type dirtyFlags uint16

const (
	dirtyReconcile    dirtyFlags = 1 << iota // Phase 1: reconcile subtree
	subDirtyReconcile                        // Phase 1: descendant needs reconcile
	dirtyStyle                               // Phase 2: recompute style & inherited context
	subDirtyStyle                            // Phase 2: descendant needs style
	dirtyLayout                              // Phase 3: relayout via internal/layout (implies summary)
	subDirtyLayout                           // Phase 3: descendant needs layout
	dirtyPaint                               // Phase 4a: trigger frame paint
	subDirtyPaint                            // Phase 4a: descendant needs paint
	dirtySemantics                           // Phase 4b: rebuild ID index / semantics export
	subDirtySemantics                        // Phase 4b: descendant needs semantics export
	dirtySummary                             // Phase 3d: recompute clipRect / inkBounds / hitExtent
	subDirtySummary                          // Phase 3d: descendant needs summary
)

type inheritedDirtyMask uint8

const (
	inhTheme inheritedDirtyMask = 1 << iota
	inhTextStyle
	inhTextColor
	inhDisabled
	inhHidden
	inhPrivate
	inhControlSize
	inhEnv
)

type subtreeFlags uint8

const (
	subHasErrorBoundary subtreeFlags = 1 << iota
	subHasPrivate
	subHasOpaque
)

type nodeFlags uint32

const (
	flagMounted nodeFlags = 1 << iota
	flagHidden
	flagOwnHidden
	flagDisabled
	flagOwnDisabled
	flagPrivate
	flagOwnPrivate
	flagOpaque
	flagClips
	flagErrorBoundary
	flagTightBox
	flagDead
	flagRedacted
	flagHasHover
	flagHasFocus
	flagHasActive
	flagInErrorFallback
)

const (
	arenaFlagDirShift     = 0
	arenaFlagPrevDirShift = 2
	arenaFlagDirMask      = 0x3
	arenaFlagInhShift     = 8
	arenaFlagInhMask      = 0xff
)

// RenderNode is the UI-thread single-owner retained node laid out with all
// pointer words packed inside the first 32 bytes (Go GC ptrdata == 32 B).
type RenderNode struct {
	// === Pointer prefix block (all pointers inside first 32 B) ===
	parentPtr     *RenderNode
	cold          *nodeCold
	declaredStyle Style
	children      []*RenderNode

	// === Pure value-only hot block (zero pointers) ===
	id          NodeID
	layoutID    layout.NodeID
	flags       nodeFlags
	prevFlags   nodeFlags
	dirty       dirtyFlags
	kind        nodeKind
	sub         subtreeFlags
	below       subtreeFlags
	arenaFlags  uint16
	opacity     float32
	prevOpacity float32
	zoom        float32
	bounds      Rect
	clipRect    Rect
	inkBounds   Rect
	hitExtent   Rect
	prevBounds  Rect
	contentSize Size
}

func (n *RenderNode) isTransparentHost() bool {
	return n.kind == kindComponent || n.kind == kindFunc || n.kind == kindErrorBoundary
}

func (n *RenderNode) effectiveLayoutDir() LayoutDirection {
	return LayoutDirection((n.arenaFlags >> arenaFlagDirShift) & arenaFlagDirMask)
}

func (n *RenderNode) setEffectiveLayoutDir(dir LayoutDirection) {
	n.arenaFlags = (n.arenaFlags &^ (arenaFlagDirMask << arenaFlagDirShift)) |
		((uint16(dir) & arenaFlagDirMask) << arenaFlagDirShift)
}

func (n *RenderNode) setPrevLayoutDir(dir LayoutDirection) {
	n.arenaFlags = (n.arenaFlags &^ (arenaFlagDirMask << arenaFlagPrevDirShift)) |
		((uint16(dir) & arenaFlagDirMask) << arenaFlagPrevDirShift)
}

func (n *RenderNode) inhDirtyMask() inheritedDirtyMask {
	return inheritedDirtyMask((n.arenaFlags >> arenaFlagInhShift) & arenaFlagInhMask)
}

func (n *RenderNode) setInhDirtyMask(mask inheritedDirtyMask) {
	n.arenaFlags = (n.arenaFlags &^ (arenaFlagInhMask << arenaFlagInhShift)) |
		(uint16(mask) << arenaFlagInhShift)
}

func (n *RenderNode) addInhDirtyMask(mask inheritedDirtyMask) {
	n.setInhDirtyMask(n.inhDirtyMask() | mask)
}

func (n *RenderNode) ensureCold() *nodeCold {
	if n.cold == nil {
		n.cold = &nodeCold{slotIndex: -1}
	}
	return n.cold
}

func (n *RenderNode) explicitID() string {
	if n == nil || n.cold == nil {
		return ""
	}
	return n.cold.explicitID
}

func (n *RenderNode) scopeID() string {
	if n == nil || n.cold == nil {
		return ""
	}
	return n.cold.scopeID
}

func (n *RenderNode) explicitKey() string {
	if n == nil || n.cold == nil {
		return ""
	}
	return n.cold.key
}

func (n *RenderNode) globalKey() GlobalKey {
	if n == nil || n.cold == nil {
		return GlobalKey{}
	}
	return n.cold.globalKey
}

func (n *RenderNode) flowPath() uint64 {
	if n == nil || n.cold == nil {
		return 0
	}
	return n.cold.flowPath
}

func (n *RenderNode) logicalSlotIndex(childIdx int) int32 {
	if n != nil && n.cold != nil && n.cold.slotIndex >= 0 {
		return n.cold.slotIndex
	}
	return int32(childIdx)
}

func (n *RenderNode) hasStaticStyleOnly() bool {
	if n == nil || n.cold == nil || n.cold.style == nil {
		return true
	}
	sc := n.cold.style
	return sc.resolved == nil
}

func (n *RenderNode) effectiveResolvedStyle() (*resolvedStyle, bool) {
	if n == nil {
		return nil, false
	}
	if n.cold != nil && n.cold.style != nil && n.cold.style.resolved != nil {
		return n.cold.style.resolved, true
	}
	if n.declaredStyle.spec != nil {
		return &n.declaredStyle.spec.core, false
	}
	return nil, false
}

func (n *RenderNode) styleNeedsCold(chain styleChain, paint *PaintBindings) bool {
	if n.flags&(flagHasHover|flagHasFocus|flagHasActive|flagDisabled) != 0 {
		return true
	}
	if paint != nil && !paint.isEmpty() {
		return true
	}
	if chain.s1 != nil || chain.more != nil {
		return true
	}
	if chain.s0 != nil && chain.s0.states != nil {
		return true
	}
	if chain.s0 != nil && chain.s0.core.set[0]&(sTransition|sLayoutAnim|sEnter|sExit) != 0 {
		return true
	}
	return false
}

type styleCold struct {
	chain    styleChain
	resolved *resolvedStyle
	bindings *PaintBindings
}

type envScopeEntry struct {
	keyID uint32
	scope *envScope
	equal func(a, b any) bool
}

type themeScopeEntry struct {
	hasTheme bool
	value    Theme
	themePtr *Theme
}

type eachSlotKey struct {
	slotIndex int32
	flowPath  uint64
}

type eachState struct {
	entries     []eachEntry
	indexByKey  map[string]int
	lastListVer uint64
	hasListVer  bool
	seenInFrame bool
	isReactive  bool
}

type eachEntry struct {
	key  string
	node *RenderNode
}

type nodeCold struct {
	explicitID string
	scopeID    string
	key        string
	eachScope  string
	globalKey  GlobalKey
	ref        *Ref
	flowPath   uint64
	slotIndex  int32 // -1 means equal to physical child index
	isEachRow  bool

	comp      *componentSlot
	compType  reflect.Type
	buildFn   func(cx *Cx) Element
	buildSub  *nodeSubscriber
	paintSub  *nodeSubscriber
	style     *styleCold
	text      *textCold
	boundary  *errorBoundaryCold
	envScopes []envScopeEntry
	theme     *themeScopeEntry
	eachMap   map[eachSlotKey]*eachState
	inSlot    int32 // last matched parent slot index for fast checks
}

type subKind uint8

const (
	subReconcile subKind = iota
	subPaint
)

type nodeSubscriber struct {
	tree      *treeStore
	id        NodeID
	kind      subKind
	state     computedState
	deps      []depRecord
	nextReads readRecorder
}

func newNodeSubscriber(tree *treeStore, id NodeID, kind subKind) *nodeSubscriber {
	return &nodeSubscriber{
		tree: tree,
		id:   id,
		kind: kind,
	}
}

func (s *nodeSubscriber) onInvalidate(_ *notifyPass, dirty bool) {
	if s == nil || s.tree == nil {
		return
	}
	n := s.tree.resolve(s.id)
	if n == nil {
		return
	}
	if dirty {
		s.state = computedDirty
	} else if s.state == computedClean {
		s.state = computedCheck
	}
	switch s.kind {
	case subReconcile:
		s.tree.markDirty(n, dirtyReconcile)
	case subPaint:
		s.tree.markDirty(n, dirtyStyle)
	default:
	}
}

func (s *nodeSubscriber) clearDeps() {
	if s == nil {
		return
	}
	for _, rec := range s.deps {
		rec.dep.depUnsubscribe(s)
	}
	clear(s.deps)
	s.deps = s.deps[:0]
	s.state = computedClean
}

func (s *nodeSubscriber) beginRecord() *readRecorder {
	s.nextReads.reads = s.nextReads.reads[:0]
	clear(s.nextReads.index)
	return &s.nextReads
}

func (s *nodeSubscriber) commitRecord() {
	next := s.nextReads.reads
	if sameDepSet(s.deps, next) {
		for i := range next {
			s.deps[i].version = next[i].version
		}
		s.state = computedClean
		return
	}
	for _, oldRec := range s.deps {
		if !containsDep(next, oldRec.dep) {
			oldRec.dep.depUnsubscribe(s)
		}
	}
	for _, newRec := range next {
		if !containsDep(s.deps, newRec.dep) {
			newRec.dep.depSubscribe(s)
		}
	}
	if cap(s.deps) < len(next) {
		s.deps = make([]depRecord, len(next))
	} else {
		clear(s.deps)
		s.deps = s.deps[:len(next)]
	}
	copy(s.deps, next)
	s.state = computedClean
}

func (s *nodeSubscriber) needsRun(app *App) bool {
	if s == nil {
		return true
	}
	switch s.state {
	case computedClean:
		return false
	case computedDirty:
		return true
	case computedCheck:
		var localSink notifyPass
		changed := false
		completed := false
		defer func() {
			if localSink.hasPending() {
				localSink.finishOnExit(completed)
			}
		}()
		for _, rec := range s.deps {
			rec.dep.depPull(&localSink, "", app, nil)
			if rec.dep.depVersion() != rec.version {
				changed = true
				break
			}
		}
		completed = true
		if !changed {
			s.state = computedClean
		}
		return changed
	default:
		return true
	}
}

func sameDepSet(a, b []depRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].dep != b[i].dep {
			return false
		}
	}
	return true
}

func isDescendantOrSelf(candidate, ancestor *RenderNode) bool {
	for cur := candidate; cur != nil; cur = cur.parentPtr {
		if cur == ancestor {
			return true
		}
	}
	return false
}
