package core

import (
	"reflect"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/text"
)

const invalidLayoutID = layout.NodeID(^uint32(0))

type dirtyFlags uint16

const (
	dirtyReconcile      dirtyFlags = 1 << iota // Phase 1: reconcile subtree
	subDirtyReconcile                          // Phase 1: descendant needs reconcile
	dirtyStyle                                 // Phase 2: recompute style and inherited context
	subDirtyStyle                              // Phase 2: descendant needs style
	dirtyLayout                                // Phase 3: relayout subtree
	subDirtyLayout                             // Phase 3: descendant needs layout
	dirtyPaint                                 // Phase 4a: repaint node
	subDirtyPaint                              // Phase 4a: descendant needs paint
	dirtySemantics                             // Phase 4b: rebuild semantics export
	dirtySummary                               // Phase 3d: recompute subtree summary
	subDirtySummary                            // Phase 3d: descendant needs summary
	subDirtyOverlay                            // Phase 3c: descendant overlay has pending work
	subDirtySemantics                          // Phase 4b: descendant needs semantics export
	subDirtyCanvasCheck                        // Phase 4a: descendant Canvas check-only invalidation
	dirtyPostLayout                            // Phase 3b: post-layout deferred reconcile (VirtualScroll)
	subDirtyPostLayout                         // Phase 3b: descendant needs post-layout deferred reconcile
)

type inheritedDirtyMask uint16

const (
	inhTheme inheritedDirtyMask = 1 << iota
	inhTextStyle
	inhTextColor
	inhDisabled
	inhHidden
	inhPrivate
	_ // tombstone: retired inhControlSize bit (preserves inhLayoutDir/inhFallback bit positions)
	inhLayoutDir
	inhFallback
	inhInteraction   // bit 9: InteractionScope effective interaction state changed
	inhFocusExcluded // bit 10: effective flagFocusExcluded changed
)

const inhAll = inhTheme | inhTextStyle | inhTextColor | inhDisabled | inhHidden | inhPrivate | inhLayoutDir | inhFallback | inhInteraction | inhFocusExcluded

const (
	arenaFlagDirShift = 0
	arenaFlagDirMask  = uint16(0x3)
	arenaFlagInhShift = 4
	arenaFlagInhMask  = uint16(0x0fff)
)

type subtreeFlags uint8

const (
	subHasPrivate subtreeFlags = 1 << iota
	subHasOpaque
	subHasFocus
	subRovingActive      // bit 3: subtree (self or descendants) contains at least one live flagRovingActive node
	subHasSelectionScope // bit 4: subtree (self or descendants) contains at least one live SelectionScope or Selectable text
	subRovingExcluded    // bit 5: subtree (self or descendants) contains at least one live flagRovingExcluded node
)

type nodeKind uint8

const (
	kindDiv nodeKind = iota
	kindText
	kindComponent
	kindFunc
	kindErrorBoundary
	kindOverlay
	kindEditableText
	kindScrollView
	kindCanvas
	kindOverflowRow
	kindTextLink
	kindPinnedRow
	kindVirtualScroll
	kindLayoutBuilder
)

func kindTagName(k nodeKind) string {
	switch k {
	case kindDiv:
		return "div"
	case kindText:
		return "text"
	case kindEditableText:
		return "editable-text"
	case kindComponent:
		return "component"
	case kindFunc:
		return "func"
	case kindErrorBoundary:
		return "error-boundary"
	case kindOverlay:
		return "overlay"
	case kindScrollView:
		return "scroll-view"
	case kindCanvas:
		return "canvas"
	case kindOverflowRow:
		return "overflow-row"
	case kindTextLink:
		return "link"
	case kindPinnedRow:
		return "pinned-row"
	case kindVirtualScroll:
		return "virtual-scroll"
	case kindLayoutBuilder:
		return "layout-builder"
	default:
		return "node"
	}
}

type nodeFlags uint64

const (
	flagMounted            nodeFlags = 1 << iota // committed at least once
	flagOwnPrivate                               // node explicitly sets Private()
	flagDead                                     // unmounted; awaiting end-of-frame arena recycle
	flagPrivate                                  // effective private (own or inherited)
	flagHidden                                   // effective hidden (flagStyleHidden | flagCollapsed)
	flagOwnHidden                                // node explicitly sets Hidden(true)
	flagDisabled                                 // effective disabled (own or inherited)
	flagOwnDisabled                              // node explicitly sets disabled
	flagOpaque                                   // opaque background fast-cull hint
	flagClips                                    // clips descendants to bounds
	flagHasHover                                 // pointer currently hovers this node
	flagHasFocus                                 // node currently holds focus
	flagHasActive                                // node currently pressed/active
	flagRedacted                                 // effective PII redaction inside an error fallback
	flagInErrorFallback                          // node is inside a failed ErrorBoundary fallback
	flagFocusable                                // node explicitly opts into keyboard focus
	flagScrollable                               // node is an active scroll container
	flagStyleHidden                              // effective style-driven hidden (own or inherited, Phase 2 SSOT)
	flagCollapsed                                // effective overflow-collapsed hidden (Phase 3a SSOT)
	flagHasDragging                              // bit 19: node is the active in-app drag target (D4470 #4)
	flagStylePresented                           // bit 20: node has been visually presented at least once
	flagIgnorePointer                            // bit 21: skips pointer hit-testing for this node and its subtree (core.IgnorePointer)
	flagRovingActive                             // bit 22: marks preferred roving tab-stop slot when ActiveRef is unset (core.RovingActive)
	flagInteractionScope                         // bit 23: publishes this node's effective interaction flags to descendants
	flagInheritInteraction                       // bit 24: merges enclosing InteractionScope flags into dynamic state style
	flagBlockActivation                          // bit 25: stops click/key/semantic activation without blocking focus/hover/context-menu
	flagOwnFocusExcluded                         // bit 26: node explicitly excludes itself and descendants from focus
	flagFocusExcluded                            // bit 27: effective focus exclusion (own or inherited, Phase 2 SSOT)
	// bit 28 is flagHasDragOver (D4473); bits 29..31 are M1.5-rich-1b read-only text selection flags; bit 32 is flagHasFocusWithin (D4726 Q8); bit 33 is flagRovingExcluded (D4729).
)

// flagHasDragOver marks a node currently highlighted as an active drag-over
// target (shared across M1.6c-2 external drop and future M1.4h-1 in-app drop;
// sole declaration site, written exclusively via inputRouter.syncDragOverFlag).
const flagHasDragOver nodeFlags = 1 << 28

// Explicit bit constants (no iota) for M1.5-rich-1b read-only text selection flags.
const (
	flagSelectableText    nodeFlags = 1 << 29 // TextElement.Selectable()
	flagSelectionScope    nodeFlags = 1 << 30 // SelectionScope host
	flagSelectionExcluded nodeFlags = 1 << 31 // SelectionExcluded barrier
	flagHasFocusWithin    nodeFlags = 1 << 32 // self or non-overlay descendant currently holds focus (D4726 Q8)
	flagRovingExcluded    nodeFlags = 1 << 33 // excludes self and descendants from enclosing RovingGroups (core.RovingExclude, D4729)
)

func isFocusEligibleNode(n *RenderNode) bool {
	return n != nil && n.flags&(flagSelectionScope|flagSelectableText) != 0
}

const summaryAffectingFlags = flagOpaque | flagPrivate | flagHidden | flagClips | flagScrollable | flagSelectableText | flagSelectionScope

// RenderNode is the mutable retained UI tree node owned exclusively by the UI thread.
// All pointer fields live in the first 32 bytes so Go GC ptrdata stays <= 32 B.
type RenderNode struct {
	// Pointer prefix block (all pointers inside first 32 B; children Len/Cap are scalars).
	parentPtr     *RenderNode
	cold          *nodeCold
	declaredStyle Style
	children      []*RenderNode

	// Value-only hot block (zero pointers).
	id          NodeID
	flags       nodeFlags
	layoutID    layout.NodeID
	dirty       dirtyFlags
	kind        nodeKind
	sub         subtreeFlags
	below       subtreeFlags
	arenaFlags  uint16
	opacity     float32
	bounds      Rect
	clipRect    Rect
	inkBounds   Rect
	hitExtent   Rect
	prevBounds  Rect
	contentSize Size
}

type nodeEnvScope struct {
	scope *envScope
	equal func(a, b any) bool
}

type animChannelKind uint8

const (
	animChBg animChannelKind = iota
	animChBorder
	animChText
	animChOpacity
	animChScale
	animChRotation
	animChannelCount
)

type nodeAnimCold struct {
	channels          [animChannelCount]animChannel
	styleAllMotionVer uint64
	styleMovementVer  uint64
	targetResolved    resolvedStyle
	targetRawText     Color
	targetOpacity     float32
	targetHasRawText  bool
	hasTarget         bool
}

type themeScopeCold struct {
	override          *Theme
	presentedOverride *Theme
	dep               *sourceCore
}

type dynamicStyleCold struct {
	resolved         resolvedStyle
	hasResolved      bool
	hasEffOverride   bool
	effScale         float32
	effRotation      float32
	lastRawTextColor Color
	hasRawTextColor  bool
	lastStateFlags   nodeFlags
	paintSub         *nodeSubscriber
}

type textWidthMode uint8

const (
	textWidthDefinite textWidthMode = iota
	textWidthMinContent
	textWidthMaxContent
)

type textCold struct {
	content        string
	fontSize       float32
	lineHeight     float32
	weight         Weight
	color          ResolvedColor
	underline      UnderlineStyle
	textAlign      Align
	maxLines       int
	truncate       bool
	overflowWrap   OverflowWrap
	lang           langID
	family         familyID
	para           *text.Paragraph
	leaf           *textLeaf
	lastWidthMode  textWidthMode
	layoutW        float32
	lastScale      float32
	lastMaxWidth   float32
	lastWrap       bool
	lastBreakWords bool
	lastRTL        bool
	redacted       bool
	textScaleFixed bool
	lastEnv        textLayoutEnvSig
	rich           *richTextCold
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
	hasSlotIndex    bool
	flowPath        uint64
	key             string
	hasKey          bool
	globalKey       GlobalKey
	explicitID      string
	scopeIDs        []string
	inEachRow       bool
	eachRowKey      string
	eachRowScopePos int
	virtualRowKind  uint8
	virtualRowIdx   int
	virtualRowKey   string
	ref             *Ref

	// Style extensions.
	styleChain    styleChain
	paintBindings *PaintBindings
	dynStyle      *dynamicStyleCold
	anim          *nodeAnimCold

	// Text payload.
	text     *textCold
	textLink *textLinkCold
	editable *editableCold

	// Canvas payload (nil for non-canvas nodes).
	canvas *canvasCold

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

	// ErrorBoundary runtime state.
	boundary *errorBoundaryCold

	// Overlay host runtime state (nil for non-overlay nodes).
	overlay *overlayCold

	// Reconciled interaction callbacks and transparent wrapper chains.
	interact *interactCold

	// Roving tabindex focus group state (nil for non-roving nodes).
	roving *rovingCold

	// Explicit semantic declarations and deduplicated diagnostic state.
	semantics *semanticsCold

	// Scroll container config, runtime state, and O(1) summary cache.
	scroll *scrollCold

	// VirtualScroll container config, extent index, and post-layout window state.
	virtual *virtualScrollCold

	// OverflowRow layout metadata and frame-local collapsed snapshot (nil for non-overflow rows).
	overflow *overflowCold

	// Geometry and viewport visibility observer declarations and delivery state (nil when unobserved).
	observer *observerCold

	// PinnedRow sticky-column spec, synced binding, and committed previous-frame projection.
	pinnedRow *pinnedRowCold

	// LayoutBuilder post-layout constraint builder state (nil for non-LayoutBuilder nodes).
	layoutBuilder *layoutBuilderCold
}

func (n *RenderNode) layoutBuilderCold() *layoutBuilderCold {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.layoutBuilder
}

func (n *RenderNode) isLayoutBuilder() bool {
	return n != nil && n.kind == kindLayoutBuilder
}

func (n *RenderNode) ensureCold() *nodeCold {
	if n.cold == nil {
		n.cold = &nodeCold{}
	}
	return n.cold
}

func (n *RenderNode) logicalSlotIndex(physicalIndex int) int32 {
	if n != nil && n.cold != nil && n.cold.hasSlotIndex {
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

func (n *RenderNode) themeOverride() *Theme {
	if n != nil && n.cold != nil && n.cold.theme != nil && n.cold.theme.override != nil {
		return n.cold.theme.override
	}
	return nil
}

func (n *RenderNode) effectiveLayoutDir() LayoutDirection {
	if n == nil {
		return LayoutDirectionLeftToRight
	}
	if LayoutDirection(n.arenaFlags&arenaFlagDirMask) == LayoutDirectionRightToLeft {
		return LayoutDirectionRightToLeft
	}
	return LayoutDirectionLeftToRight
}

func (n *RenderNode) setEffectiveLayoutDir(dir LayoutDirection) {
	if dir != LayoutDirectionRightToLeft {
		dir = LayoutDirectionLeftToRight
	}
	n.arenaFlags = (n.arenaFlags &^ arenaFlagDirMask) | (uint16(dir) & arenaFlagDirMask)
}

func (n *RenderNode) inhDirtyMask() inheritedDirtyMask {
	return inheritedDirtyMask((n.arenaFlags >> arenaFlagInhShift) & arenaFlagInhMask)
}

func (n *RenderNode) addInhDirtyMask(m inheritedDirtyMask) {
	if n == nil || m == 0 {
		return
	}
	n.setInhDirtyMask(n.inhDirtyMask() | m)
}

func (n *RenderNode) setInhDirtyMask(m inheritedDirtyMask) {
	bits := (uint16(m) & arenaFlagInhMask) << arenaFlagInhShift
	n.arenaFlags = (n.arenaFlags &^ (arenaFlagInhMask << arenaFlagInhShift)) | bits
}

func (n *RenderNode) isTransparentHost() bool {
	return n.kind == kindComponent || n.kind == kindFunc || n.kind == kindErrorBoundary
}

func (n *RenderNode) isOverlayHost() bool {
	return n != nil && n.kind == kindOverlay
}

func (n *RenderNode) isDeferredReconcileHost() bool {
	return n != nil && (n.kind == kindOverlay || n.kind == kindVirtualScroll || n.kind == kindLayoutBuilder)
}

func (n *RenderNode) isLayerBoundaryHost() bool {
	return n != nil && (n.kind == kindOverlay || n.kind == kindVirtualScroll)
}

func (n *RenderNode) skipMainLayer() bool {
	return n == nil || n.flags&flagDead != 0 || n.isOverlayHost()
}

func nodeBuildSubNeedsRun(n *RenderNode, app *App) bool {
	return n != nil && n.cold != nil && n.cold.buildSub != nil && n.cold.buildSub.needsRun(app)
}

func nodeBuildSubNeedsRunSafe(n *RenderNode, app *App) (needs bool) {
	if n == nil || n.cold == nil || n.cold.buildSub == nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			needs = true
		}
	}()
	return n.cold.buildSub.needsRun(app)
}

func (n *RenderNode) overlayCold() *overlayCold {
	if n == nil || n.kind != kindOverlay || n.cold == nil {
		return nil
	}
	return n.cold.overlay
}

func (n *RenderNode) overflowCold() *overflowCold {
	if n == nil || n.kind != kindOverflowRow || n.cold == nil {
		return nil
	}
	return n.cold.overflow
}

func (n *RenderNode) pinnedRowCold() *pinnedRowCold {
	if n == nil || n.kind != kindPinnedRow || n.cold == nil {
		return nil
	}
	return n.cold.pinnedRow
}

func (n *RenderNode) boundaryCold() *errorBoundaryCold {
	if n == nil || n.kind != kindErrorBoundary || n.cold == nil {
		return nil
	}
	return n.cold.boundary
}

func (n *RenderNode) virtualCold() *virtualScrollCold {
	if n == nil || n.kind != kindVirtualScroll || n.cold == nil {
		return nil
	}
	return n.cold.virtual
}

func (n *RenderNode) ensureVirtualCold() *virtualScrollCold {
	c := n.ensureCold()
	if c.virtual == nil {
		c.virtual = newVirtualScrollCold()
	}
	return c.virtual
}

func styleSpecIsStaticOnly(spec *styleSpec) bool {
	if spec == nil {
		return true
	}
	if spec.states != nil {
		return false
	}
	return spec.core.set[0]&sTransition == 0 || spec.core.transition <= 0
}

func chainIsStaticOnly(chain styleChain, paint *PaintBindings) bool {
	if paint != nil || chain.s1 != nil || chain.more != nil {
		return false
	}
	return styleSpecIsStaticOnly(chain.s0)
}

func (n *RenderNode) hasStaticStyleOnly() bool {
	if n.declaredStyle.spec != nil && !styleSpecIsStaticOnly(n.declaredStyle.spec) {
		return false
	}
	if n.cold == nil {
		return true
	}
	return chainIsStaticOnly(n.cold.styleChain, n.cold.paintBindings)
}

func (n *RenderNode) hasInteractiveStates() bool {
	if n == nil {
		return false
	}
	if n.declaredStyle.spec != nil && n.declaredStyle.spec.states != nil {
		return true
	}
	if n.cold == nil {
		return false
	}
	c := &n.cold.styleChain
	if c.s0 != nil && c.s0.states != nil {
		return true
	}
	if c.s1 != nil && c.s1.states != nil {
		return true
	}
	if c.more != nil {
		for _, sp := range *c.more {
			if sp != nil && sp.states != nil {
				return true
			}
		}
	}
	return false
}

func (n *RenderNode) ensureDynStyle() *dynamicStyleCold {
	c := n.ensureCold()
	if c.dynStyle == nil {
		c.dynStyle = &dynamicStyleCold{}
	}
	return c.dynStyle
}

func (n *RenderNode) hasResolvedDynStyle() bool {
	return n != nil && n.cold != nil && n.cold.dynStyle != nil && n.cold.dynStyle.hasResolved
}

func (n *RenderNode) paintSubscriber() *nodeSubscriber {
	if n != nil && n.cold != nil && n.cold.dynStyle != nil {
		return n.cold.dynStyle.paintSub
	}
	return nil
}

func (n *RenderNode) effectiveResolvedStyle() (rs *resolvedStyle, isResolved bool) {
	if n == nil {
		return nil, false
	}
	if n.hasResolvedDynStyle() {
		return &n.cold.dynStyle.resolved, true
	}
	if n.declaredStyle.spec != nil {
		return &n.declaredStyle.spec.core, false
	}
	if n.cold != nil && n.cold.styleChain.s0 != nil {
		return &n.cold.styleChain.s0.core, false
	}
	return nil, false
}
