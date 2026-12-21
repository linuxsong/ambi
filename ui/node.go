package ui

import (
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type nodeKind uint8

const (
	kindDiv nodeKind = iota
	kindText
	kindTextField
	kindImage
	kindIcon
	kindWebView
	kindCaptionIcon
)

// node is one element instance (version) of a built frame. Input handling
// reads nodes from the presented frame. A reused view's subtree is shared by
// consecutive frames (D106) unchanged: its parent link names the parent's
// slot, which each frame resolves to its own version (frame.parent). It keeps
// its geometry; place copies the subtree when that moves.
type node struct {
	metricsOwner
	*nodeBuild
	up        *nodeSlot // the parent's slot; nil for the window node
	slot      *nodeSlot // nil until bound (see slotOf), and for rich text links
	children  []*node
	lid       layout.NodeID
	labelText bool         // set by the enclosing control after its children are built
	sub       subtreeFlags // n's subtree, see summarize
	below     subtreeFlags // n's descendants only (sub without n's own)
	order     uint8        // how the children's inks are ordered (orderY, orderX), see summarize
	sem       *semOut      // semantic output, see semBuilder.out
	// born is the build pass that allocated the node (see reborn): a node
	// from an earlier pass is shared with the presented frame.
	born uint64
	nodeFrame
}

// nodeBuild is initialized by build and immutable after the frame is complete.
// Reused frames share this data, but allocate their own node and nodeFrame arrays.
// It must not reference a node: that would retain a historical frame's parents.
type nodeBuild struct {
	kind  nodeKind
	id    string // full ID ("" when unnamed)
	scope string // full ID scope for children
	owner View   // view whose Render produced the element

	style Style
	ts    textStyle // text style used by this node's own text
	ref   *Ref
	// sourceDiv is the immutable description used to resolve state styles.
	// It is nil for a Div built in an element memo (memoBuilt), whose style
	// depends on no element state (see stateStyle).
	sourceDiv *DivElement
	// memo is set on the root of an element memo (incremental_memo.go).
	memo *elemMemo

	onClick       func(cx *Cx)
	action        ActionCall
	handlers      []ActionHandler
	onKeyDown     func(cx *Cx, e KeyEvent) bool
	recordKeys    func(cx *Cx, k Keystroke)
	onDrag        func(cx *Cx, e DragEvent)
	onDrop        func(cx *Cx, e DropEvent)
	onDragOver    func(cx *Cx, e DropEvent)
	onDoubleClick func(cx *Cx)
	onScroll      func(cx *Cx, s ScrollInfo)
	onSizeChange  *sizeObserver
	selectRow     bool
	stickBottom   bool
	scrollable    bool
	draggable     bool
	expanded      int8
	movesWindow   bool
	windowControl platform.WindowControl // nonzero for a caption button
	controlGroup  windowControlsEl       // nonzero for a window control group
	slider        *sliderSpec
	dragData      any
	extDnd        *externalDnDSpec
	toggle        func(cx *Cx) // checkbox
	focusable     bool
	menuOpener    menuOpenerKind
	selectable    bool // static text that can be selected and copied
	modal         bool
	disabled      bool
	hidden        bool // display: none here or on an ancestor; not painted, hit or focused
	selected      bool
	// dialogButton marks a Dialog's buttons: 1 a button, 2 the one a
	// modal focuses first when nothing else in it takes focus.
	dialogButton int8
	role         Role
	value        string
	label        string
	hasLabel     bool
	checked      int8 // -1 not checkable, 0 unchecked, 1 checked, 2 mixed
	decoration   controlDecoration
	// private is set on Private elements and everything built under them
	// (anchored layers included): Agents below Sensitive get no text.
	private bool
	// presentational children are not semantic nodes (radio content).
	presentational bool
	// buildFlags stores per-node build and pointer-visual subscription flags
	// in place of memoBuilt at zero net size growth (ADR-095, D3569).
	buildFlags nodeBuildFlags
	focusesRow bool // this table cell delegates semantic focus to its row
	// styleReads are the state fields only this node's style consumes; they
	// are not build reads (ADR-095 §5.1, see state_style.go).
	styleReads uint8
	attrs      *semAttrs // the element's (shared with it)

	text        string
	spans       []TextSpan // rich text runs
	tf          *textFieldSpec
	list        *listSpec
	sel         *selectSpec
	img         *ImageData
	fit         ObjectFit
	sourceImage bool
	imageScale  float32
	// linkSpan is the span index of a link node (role RoleLink, a child of
	// its rich text node); hits are its rectangles, one per line.
	linkSpan  int
	icon      uint32
	iconFlags uint8
	// toolbarOverflow marks a Toolbar with dynamic layout-time overflow:
	// 1 enables single-line collapsing; 2 also keeps the overflow trigger visible.
	toolbarOverflow     uint8
	toolbarOverflowMore bool // framework-synthesized <toolbar>/overflow More button

	layer         *AnchoredElement // set on the root node of an anchored layer
	tooltip       string
	onContextMenu func(cx *Cx, x, y float32)
	onMiddle      func(cx *Cx)
	fillChild     bool

	transform      Transform // ContentTransform (zero: none)
	canvas         func(p *Painter)
	onPointerMove  func(cx *Cx, e PointerEvent)
	onPointerLeave func(cx *Cx)
	onWheel        func(cx *Cx, e WheelEvent) bool
	ind            *indicator   // animated indicator drawn by paint (progress.go)
	wv             *webViewNode // native WebView host state (webview.go)
}

// nodeFrame contains results computed for one frame. A node shared with a
// later frame keeps its geometry and caches; place copies it when they no
// longer hold (placeShared).
type nodeFrame struct {
	para *text.Paragraph
	hits []Rect
	// caret is the painted caret of a focused self-drawn text field
	// (logical px; zero when not painted), for the IME candidate window.
	caret Rect
	// Geometry in logical window coordinates (scroll offsets and the
	// ancestors' ContentTransforms applied).
	bounds Rect
	// zoom is the product of the ancestors' ContentTransform scales (1
	// outside any): the factor from n's layout units to bounds. Style
	// lengths (borders, radii, text) are drawn and hit multiplied by it.
	zoom      float32
	clip      Rect      // visible region after ancestor clipping
	extent    hitExtent // where the subtree's nodes can be hit (see summarize)
	ink       hitExtent // where painting the subtree can add primitives (see summarize)
	scroll    Point     // current offset (scroll containers)
	scrollMax Point
	// scrollMin is negative when content overflows above or left of the
	// padding box (column-reverse logs anchored at the bottom).
	scrollMin   Point
	contentSize Size

	// fading marks a node whose opacity transition moves; fade is the
	// sampled opacity, multiplied into the subtree's painting.
	// collapsed marks a node hidden by a ToolbarOverflow layout collapse.
	fading    bool
	collapsed bool
	fade      float32
	// paraWrapW records the exact logical wrap width passed to b.paragraph
	// when para was built, so sub-pixel wrap-threshold shifts invalidate para.
	paraWrapW float32
}

const (
	iconFlagMirrored uint8 = 1 << 0 // RTL horizontal mirroring active for this icon node
	iconFlagOriginal uint8 = 1 << 1 // IconRenderingOriginal (reserved for stage 3)
	iconFlagCustom   uint8 = 1 << 2 // custom SVG/Path cache handle rather than built-in IconName
)

const (
	customIconHandleBit uint32 = 1 << 29 // distinct high bit for custom vector icon handles
	customIconSeqMask   uint32 = customIconHandleBit - 1
)

func (n *nodeBuild) builtInIcon() IconName {
	if n.kind == kindIcon && n.iconFlags&iconFlagCustom == 0 {
		return IconName(n.icon)
	}
	return 0
}

// nodeBuildFlags packs per-node immutable build, pointer-visual, dynamic-style,
// and drag-ignore flags. Keep every flag in this iota block so bits never
// collide across files.
type nodeBuildFlags uint8

const (
	// nodeMemoBuilt marks a Div built in an element memo (D107, D119).
	nodeMemoBuilt nodeBuildFlags = 1 << iota
	// nodeHoverStyle marks a presented node whose hover state repaints or styles it.
	nodeHoverStyle
	// nodeHoverFullFrame marks a presented node whose hover state needs a full frame.
	nodeHoverFullFrame
	// nodePressStyle marks a presented node whose press state repaints or styles it.
	nodePressStyle
	// nodeStyleProbed records that dynamic PaintStyle effect probing ran on this build.
	// Shared builds and placement copies retain this immutable flag.
	nodeStyleProbed
	// nodeStyleEffect marks a dynamic PaintStyle that transforms geometry.
	nodeStyleEffect
	// nodeDragIgnore prevents presses on a subtree from arming an ancestor drag.
	nodeDragIgnore
	// nodeBuiltInPointer marks internal pointer-move/leave handlers that manage
	// their own redraws without triggering owner-view afterHandler invalidation.
	nodeBuiltInPointer
)

func (n *node) memoBuilt() bool {
	return n != nil && n.nodeBuild != nil && n.buildFlags&nodeMemoBuilt != 0
}
func (n *node) hoverStyle() bool {
	return n != nil && n.nodeBuild != nil && n.buildFlags&nodeHoverStyle != 0
}
func (n *node) hoverFullFrame() bool {
	return n != nil && n.nodeBuild != nil && n.buildFlags&nodeHoverFullFrame != 0
}
func (n *node) pressStyle() bool {
	return n != nil && n.nodeBuild != nil && n.buildFlags&nodePressStyle != 0
}
func (n *node) dragIgnore() bool {
	return n != nil && n.nodeBuild != nil && n.buildFlags&nodeDragIgnore != 0
}

// activatable reports whether a click or Enter activates the node. A text
// field's action is its submit action: Enter runs it, clicks only place
// the caret.
func (n *node) activatable() bool {
	return n.kind != kindTextField && (n.onClick != nil || n.action != nil || n.toggle != nil)
}

// isHidden reports whether n is hidden by style or collapsed by toolbar overflow.
func (n *node) isHidden() bool {
	return n.hidden || n.collapsed
}

// keyActivatable reports whether Enter and Space run the node's own
// activation (a control, or text with OnClick). Containers that bind these
// keys (a list's current row, a dialog's confirm button) leave them to it,
// as the focused control's default action wins in mainstream toolkits.
func (n *node) keyActivatable() bool {
	return !n.disabled && !n.isBusy() && n.kind != kindTextField && (n.activatable() || n.hasTextClick())
}

// isBusy reports whether semantic busy state is set (such as Button.Loading),
// keeping focusability while suppressing user activation.
func (n *node) isBusy() bool {
	return n.attrs != nil && n.attrs.busy
}

// collectionItem returns the owning collection and model index of an item.
func (n *node) collectionItem() (*listSpec, int) {
	if a := n.attrs; a != nil && a.row {
		return a.collection, a.index
	}
	return nil, -1
}

func (n *node) gridCell() bool {
	l, _ := n.collectionItem()
	return l != nil && l.grid != nil
}

func (n *node) radioFlags() uint8 {
	if n == nil || n.attrs == nil {
		return 0
	}
	return n.attrs.radioFlags
}

func (n *node) radioUngrouped() bool { return n.radioFlags()&radioFlagUngrouped != 0 }
func (n *node) radioDuplicate() bool { return n.radioFlags()&radioFlagDuplicate != 0 }
func (n *node) radioExcluded() bool {
	return n.radioFlags()&(radioFlagUngrouped|radioFlagDuplicate) != 0
}

// semanticFocusable reports the Agent/AX focus action. A virtual collection
// item can accept this action without becoming an independent Tab stop.
func (n *node) semanticFocusable() bool {
	if n.focusable || n.focusesRow {
		return true
	}
	l, _ := n.collectionItem()
	return l != nil && !l.popupMode && (l.grid != nil || l.selectable || l.activate != nil)
}

// pressable reports the Agent/AX default action. A gridcell without
// selection or opening, or one marked unavailable, still receives pointer
// clicks to move focus.
func (n *node) pressable() bool {
	if n.isBusy() || (n.attrs != nil && n.attrs.unavailable) {
		return false
	}
	if l, _ := n.collectionItem(); l != nil {
		return l.selectable || l.activate != nil
	}
	return n.activatable() || n.hasTextClick()
}

func (n *node) opensCollectionItem() bool {
	l, _ := n.collectionItem()
	return l != nil && l.activate != nil
}

// expandable reports whether expand and collapse change the node's
// Expanded state: a tree row's through its tree (D1045), another node's
// by activating it.
func (n *node) expandable() bool {
	if n.expanded == 0 || n.isBusy() {
		return false
	}
	if a := n.attrs; a != nil && a.row {
		return a.expandable
	}
	return n.activatable() || n.hasTextClick()
}

// interactive reports whether the node reacts to pointer input itself.
func (n *node) interactive() bool {
	return n.activatable() || n.focusable || n.kind == kindTextField || n.kind == kindWebView || n.scrollable || n.onDrag != nil
}

// multilineField reports whether n is a TextArea or Editor: a text field
// that is also a vertical scroll container (ADR-047).
func (n *node) multilineField() bool {
	return n.kind == kindTextField && n.tf != nil && n.tf.multiline
}

// scrollSpanY is the vertical scroll range.
func (n *node) scrollSpanY() float32 { return n.scrollMax.Y - n.scrollMin.Y }

// clampScroll limits a scroll offset to the node's range.
func (n *node) clampScroll(p Point) Point {
	return Point{clampf(p.X, n.scrollMin.X, n.scrollMax.X), clampf(p.Y, n.scrollMin.Y, n.scrollMax.Y)}
}

// scrollSpanX is the horizontal scroll range.
func (n *node) scrollSpanX() float32 { return n.scrollMax.X - n.scrollMin.X }

// scrollbarSize is the width of a scrollbar track (the thumb is thinner).
const scrollbarSize = 10

// scrollbar returns the vertical track at the logical end edge of the
// visible part of the container, so it stays reachable when an ancestor
// clips the container horizontally (Table). The track keeps the full
// padding-box height: a vertical clip hides part of it, like any content,
// rather than moving or resizing the thumb. vis is n's visible region, in
// its own space: with the plain scroll containers above it, it is not n.clip
// (frame.visible, ADR-096).
func (n *node) scrollbar(vis Rect) (track Rect, ok bool) {
	if !n.scrollable || n.scrollSpanY() <= 0 || n.style.scrollbarVisibilityAt(scrollbarVertical) == ScrollbarVisibilityHidden {
		return Rect{}, false
	}
	pb := n.paddingBox()
	size := scrollbarSize * n.zoom
	if n.ts.layoutDirection == LayoutDirectionRightToLeft {
		left := max(pb.X, vis.X)
		if left+size > pb.X+pb.Width {
			return Rect{}, false
		}
		return Rect{left, pb.Y, size, pb.Height}, true
	}
	right := min(pb.X+pb.Width, vis.X+vis.Width)
	if right-size < pb.X {
		return Rect{}, false
	}
	return Rect{right - size, pb.Y, size, pb.Height}, true
}

// thumb returns the scrollbar thumb rectangle within the track.
func (n *node) thumb(vis Rect) Rect {
	track, _ := n.scrollbar(vis)
	view := n.paddingBox().Height
	h := min(track.Height, max(24*n.zoom, track.Height*view/(view+n.zoom*n.scrollSpanY())))
	y := track.Y + (track.Height-h)*((n.scroll.Y-n.scrollMin.Y)/n.scrollSpanY())
	return Rect{track.X, y, track.Width, h}
}

// hScrollbar returns the track along the visible bottom edge, reserving the
// vertical track's corner when it has a track. vis is as for scrollbar.
func (n *node) hScrollbar(vis Rect) (track Rect, ok bool) {
	if !n.scrollable || n.scrollSpanX() <= 0 || n.style.scrollbarVisibilityAt(scrollbarHorizontal) == ScrollbarVisibilityHidden {
		return Rect{}, false
	}
	vertical := vis
	vis = n.paddingBox().Intersect(vis)
	size := scrollbarSize * n.zoom
	if _, ok := n.scrollbar(vertical); ok {
		vis.Width -= size
		if n.ts.layoutDirection == LayoutDirectionRightToLeft {
			vis.X += size
		}
	}
	if vis.Width < 2*size || vis.Height < 2*size {
		return Rect{}, false
	}
	return Rect{vis.X, vis.Y + vis.Height - size, vis.Width, size}, true
}

// hThumb returns the horizontal scrollbar thumb within its track.
func (n *node) hThumb(vis Rect) Rect {
	track, _ := n.hScrollbar(vis)
	view := n.paddingBox().Width
	w := min(track.Width, max(24*n.zoom, track.Width*view/(view+n.zoom*n.scrollSpanX())))
	x := track.X + (track.Width-w)*((n.scroll.X-n.scrollMin.X)/n.scrollSpanX())
	return Rect{x, track.Y, w, track.Height}
}

// contentInsets are the border plus padding on each side, in layout units.
func (n *node) contentInsets() (l, t, r, b float32) {
	s := &n.style
	return s.borderW[3] + s.padding[3], s.borderW[0] + s.padding[0], s.borderW[1] + s.padding[1], s.borderW[2] + s.padding[2]
}

// contentBox returns the bounds minus border and padding.
func (n *node) contentBox() Rect {
	l, t, r, b := n.contentInsets()
	k := n.zoom
	return Rect{n.bounds.X + k*l, n.bounds.Y + k*t, max(0, n.bounds.Width-k*l-k*r), max(0, n.bounds.Height-k*t-k*b)}
}

// layoutContent is the content box's size in layout units.
func (n *node) layoutContent(scale float32) Size {
	l, t, r, b := n.contentInsets()
	s := n.localSize(scale)
	return Size{max(0, s.Width-l-r), max(0, s.Height-t-b)}
}

// paddingBox returns the bounds minus the four resolved border widths.
func (n *node) paddingBox() Rect {
	w, k := n.style.borderW, n.zoom
	return Rect{n.bounds.X + k*w[3], n.bounds.Y + k*w[0],
		max(0, n.bounds.Width-k*(w[3]+w[1])), max(0, n.bounds.Height-k*(w[0]+w[2]))}
}

// elemState is per-element state kept across frames, keyed by full ID.
//
// open and tipTimer lead their group to share padding with sizeSeen. Keep
// element states out of the node size class so that row root nodes can
// allocate next to each other (see newMemoArena and D155). Reorder only
// within a group (ADR-009 §2.9).
type elemState struct {
	hovered    bool
	pressed    bool
	dragging   bool        // Draggable element being dragged
	thumb      uint8       // RangeSlider: the thumb its pointer drag moves (rangeThumb*)
	lastMaxY   float32     // range end of the last layout (StickToBottom)
	dragOver   bool        // drop target under a drag
	lastField  uint8       // one-based field index of the latest version
	readFields stateFields // fields consumed by the primary reader
	scroll     Point
	viewport   Size // last laid-out viewport size (scroll containers, lists)
	size       Size // last size passed to OnSizeChange, once sizeSeen
	sizeSeen   bool

	open     bool // select: the option list is shown
	tipTimer bool // tooltip delay is running
	edit     *editState
	deco     *decoCache // Editor: resolved decorations
	anim     *transitions
	seen     uint64 // generation of the last frame containing the ID
	// ver counts changes of the fields above that builds read (viewState);
	// reader and readers are the view builds to notify of them
	// (incremental_notify.go).
	ver     uint64
	reader  *viewBuildCache
	readers *stateReaders
	// styleWatch reports changes of the fields only state styles consume
	// to the window's style dirty set (state_style.go). Nil until a node
	// registers a style read.
	styleWatch *styleWatch

	table *tableState // Table: resized column widths
	comp  any         // component state (tabs, split panes, list cursors)
	menu  *menuState  // popup menu opened from this element
	rows  *rowHeights // list with EstimatedRowHeight: measured row heights
	// scroller holds a plain scroll container's caches (ADR-096); nil
	// until one is stored.
	scroller *scrollerCache
	// area holds a multi-line field's incremental paragraph layout
	// cache (ADR-094); nil until one is stored.
	area *areaLayoutCache
}

// sliderDragState records the active pointer drag's last requested values for
// Slider ([0]) and RangeSlider ([0..1]), stored in elemState.comp during a drag.
type sliderDragState struct {
	token       gestureToken
	values      [2]float32
	rangeSlider bool
	onEndSingle func(*Cx, float32)
	onEndRange  func(*Cx, float32, float32)
}

// clearSliderDrag clears any active slider drag state stored in comp without
// disturbing component state owned by other element types.
func (st *elemState) clearSliderDrag() {
	if _, ok := st.comp.(*sliderDragState); ok {
		st.comp = nil
	}
	st.thumb = rangeThumbNone
}

// scrollerCache holds a plain scroll container's caches (ADR-096): its
// children summary and its children's semantic output. They share one
// allocation, made the first time either is stored, so that the states of
// other elements stay in their size class (D3592).
type scrollerCache struct {
	summary childSummary
	sem     semKids
}

// scrollerCache returns st's scroll container caches, allocating them the
// first time.
func (st *elemState) scrollerCache() *scrollerCache {
	if st.scroller == nil {
		st.scroller = &scrollerCache{}
	}
	return st.scroller
}

// areaCache returns st's multi-line text layout cache, allocating it the
// first time.
func (st *elemState) areaCache() *areaLayoutCache {
	if st.area == nil {
		st.area = &areaLayoutCache{}
	}
	return st.area
}
