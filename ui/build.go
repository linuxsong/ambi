package ui

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// frame is one immutable, fully built UI state of a window.
type frame struct {
	metricsOwner
	gen     uint64
	pass    uint64 // the build pass that produced the frame
	fontGen uint64 // FontSystem generation active when building the frame
	work    bool   // built and not yet committed (see frame.parent)
	// layoutGen is the main layout tree's generation after the frame's
	// Compute: its nodes' geometry derives from the layouts then (see
	// keepsPlacement).
	layoutGen uint64
	// inherited reports that the frame kept subtrees of the presented frame
	// without visiting them (see inheritIndex); committing it releases the
	// slots of the presented nodes it dropped, which windowRuntime.dropBuf
	// lists until then.
	inherited   bool
	reference   bool // the full-build verifier does not share node slots
	root        *node
	byID        nodeIndex
	scrollers   []*node             // scroll containers with OnScroll, hidden ones included
	scrollbars  *scrollbarFrame     // automatic visibility and hit samples
	sizeWatch   []*node             // elements with OnSizeChange, in document order
	modal       *node               // topmost modal scope, if any
	toasts      []*node             // toast cards (above modals, see inToast)
	hosts       []*node             // WebView host nodes in build order
	hostSpecs   []platform.HostSpec // computed HostSpecs for this frame
	webShots    []webShot           // native screenshot slots in scene paint order
	dragPreview Rect                // logical bounds of active drag preview, if any
	focus       string              // focused ID when this frame was built
	sem         *agent.Node
	ax          *platform.AXNode // accessibility tree, when the window publishes one
	semHash     uint64
	axHash      uint64 // semantic content plus bounds
	scene       *scene.Scene
	width       float32
	height      float32
	scale       float32
	textScale   float32
	fitHeight   float32
	animating   bool
	// repaintable reports that only indicators, motion and Canvas animated
	// values animate, so the next animation frame can repaint this frame
	// (see repaintFrame); repainted marks such a frame, which shares
	// everything but its scene, exits and motion table. motionAnimating
	// reports visible motion elements or exit ghosts; paintAnimating, a
	// Canvas that read a moving Animated value.
	repaintable        bool
	indicatorAnimating bool
	motionAnimating    bool
	paintAnimating     bool
	repainted          bool
	hasBuildStyleAnim  bool
	delayRepaintable   bool
	delayWakeAt        time.Time
	standardTitleBar   bool // the drawn title bar has a dedicated band above the content
	titleBarHeight     float32
	// indNodes are the indicators painted in this frame and indParts
	// their painted parts, to skip frames that would look the same.
	indNodes []*node
	indParts []indicatorPart
	exits    []*exitRec // painted Exit elements (ghosts if removed next)
	exiting  *exitFrame // ghosts and the elements returning from them
	// motion holds how the moving motion elements are painted (see
	// motionPass); hit testing and semantics use their layout.
	motion map[*node]motionFx
	// Decorations keep their pending samples with this frame. Only a
	// successful presentation makes them the source for the next sample.
	controlMotions map[string]controlMotion
	// Only bars with non-default indicators need a table entry. The build
	// record is stable when placement makes a new version of a node.
	tabIndicators map[*nodeBuild]tabIndicatorOptions
	// Only bars with OnReorder populate this side table.
	tabReorders map[*nodeBuild]*tabReorderSpec
	// Only tables with pinned columns populate this side table for placement,
	// dual-pass painting, culling, hit testing, and scroll reveal.
	tablePins  map[*nodeBuild]*tablePinLayout
	focusRings focusRingFrame
	// RadioGroup non-fatal build errors (reported to OnError on commit) and
	// per-frame OnSelect targets so reused child views invoke the latest handler.
	radioErrors  []error
	radioTarget0 frameRadioTarget
	radioTargets []frameRadioTarget
	// private reports Private nodes; semPublic caches the semantic tree
	// redacted for Agent sessions below Sensitive (see publicSem), and
	// semWindow the tree in window coordinates (see windowSem).
	private   bool
	semPublic *agent.Node
	semWindow *agent.Node
	refs      map[*Ref]*node // elements with a Ref (see ref.go)
	// Paint overrides refer directly to the last full build's nodes, never
	// to another frame. Only active transitions retain their target styles.
	paintOverrides   map[*node]Style
	paintTextColors  map[*node]paintTextColor
	textColorLayers  map[*node]textColorLayer
	rootTheme        *Theme
	themeScopes      map[*nodeBuild]*Theme
	themePool        []*Theme
	colorTargets     map[*node]Style
	movingEffects    map[*node]bool
	paintLiveSources []paintLiveSource
	paintDyn         *framePaintDyn
	sourceImages     *frameImageBindings
	vectorIcons      *frameVectorIconBindings
	colorUnsafe      bool
	// Non-fatal build errors (for example invalid menu item options) reported
	// once when the frame commits.
	reportErrs      []error
	mountedActions  map[string]*actionMeta
	verifyBuild     *verifyBuildTape
	verifyStyles    map[string][]verifyCall
	buildPostCommit []postCommitEvent
	navStacks       *navStackFrame
}

// buildContext holds low-frequency, inherited build-pass context using
// copy-on-write semantics. A nil *buildContext represents all zero-value
// defaults (no heap allocation on normal build paths).
//
// Downstream cross-layer contexts such as navCompact (ADR-070), controlSize,
// and form layout/label-width/read-only state (ADR-074) extend this struct
// instead of packing bits into viewInputFlags or bloating viewBuildInput and
// memoInput.
type buildContext struct {
	stringsVersion uint64
	formLabelWidth float32 // Form.LabelWidth (0 means default 120 px)
	toolbar        toolbarContext
	navCompact     bool        // reserved for compact rail mode
	controlSize    ControlSize // active ControlSize (ControlSizeInherit means Regular)
	formLayout     FormLayout  // active FormLayout (FormLayoutVertical by default)
	formReadOnly   bool        // active Form.ReadOnly
	theme          *Theme      // active WithTheme immutable snapshot (nil = window root)
}

// buildContextSet caches immutable root and common toolbar *buildContext
// snapshots for a strings version so steady-state frames and toolbar rebuilds
// perform zero *buildContext heap allocations.
type buildContextSet struct {
	version    uint64
	root       *buildContext
	horizontal *buildContext
	vertical   *buildContext
}

var defaultBuildContextSet = buildContextSet{
	version:    0,
	root:       nil,
	horizontal: &buildContext{toolbar: toolbarHorizontal},
	vertical:   &buildContext{toolbar: toolbarVertical},
}

func newBuildContextSet(stringsVersion uint64) *buildContextSet {
	if stringsVersion == 0 {
		return &defaultBuildContextSet
	}
	return &buildContextSet{
		version:    stringsVersion,
		root:       &buildContext{stringsVersion: stringsVersion},
		horizontal: &buildContext{stringsVersion: stringsVersion, toolbar: toolbarHorizontal},
		vertical:   &buildContext{stringsVersion: stringsVersion, toolbar: toolbarVertical},
	}
}

func (s *buildContextSet) forToolbar(tb toolbarContext) *buildContext {
	switch tb {
	case toolbarHorizontal:
		return s.horizontal
	case toolbarVertical:
		return s.vertical
	default:
		return s.root
	}
}

func (c *buildContext) toolbarContext() toolbarContext {
	if c == nil {
		return toolbarNone
	}
	return c.toolbar
}

func (c *buildContext) withToolbarForSet(tb toolbarContext, sc *buildContextSet) *buildContext {
	if c.toolbarContext() == tb {
		return c
	}
	if c == sc.root || c == sc.horizontal || c == sc.vertical {
		return sc.forToolbar(tb)
	}
	var next buildContext
	if c != nil {
		next = *c
	}
	next.toolbar = tb
	return normalizeBuildContext(next, sc)
}

func (c *buildContext) themeContext() *Theme {
	if c == nil {
		return nil
	}
	return c.theme
}

func (b *builder) withTheme(th *Theme) *buildContext {
	c := b.ctx
	if c.themeContext() == th {
		return c
	}
	sc := b.buildContextSnap()
	var next buildContext
	if c != nil {
		next = *c
	} else {
		next.stringsVersion = sc.version
	}
	next.theme = th
	return normalizeBuildContext(next, sc)
}

func (c *buildContext) equal(other *buildContext) bool {
	if c == other {
		return true
	}
	var a, b buildContext
	if c != nil {
		a = *c
	}
	if other != nil {
		b = *other
	}
	return a.stringsVersion == b.stringsVersion &&
		a.formLabelWidth == b.formLabelWidth &&
		a.toolbar == b.toolbar &&
		a.navCompact == b.navCompact &&
		a.controlSize == b.controlSize &&
		a.formLayout == b.formLayout &&
		a.formReadOnly == b.formReadOnly &&
		themesEqual(a.theme, b.theme)
}

func (a *App) buildContextSnapshot() *buildContextSet {
	if a == nil {
		return &defaultBuildContextSet
	}
	return a.stringsBuildContextSet(a.stringsVersion)
}

func (a *App) stringsBuildContextSet(sv uint64) *buildContextSet {
	if sv == 0 {
		return &defaultBuildContextSet
	}
	if a != nil && a.stringsCtx != nil && a.stringsCtx.version == sv {
		return a.stringsCtx
	}
	sc := newBuildContextSet(sv)
	if a != nil && a.stringsVersion == sv {
		a.stringsCtx = sc
	}
	return sc
}

func (w *windowRuntime) buildContextSet() *buildContextSet {
	sv := verifyPureValue(w, "builder strings version", func() uint64 { return w.app.stringsVersion })
	return w.app.stringsBuildContextSet(sv)
}

func (b *builder) toolbarContext() toolbarContext {
	return b.ctx.toolbarContext()
}

func (b *builder) withToolbar(tb toolbarContext) *buildContext {
	sc := &defaultBuildContextSet
	if b.w != nil {
		sc = b.w.app.buildContextSnapshot()
	}
	return b.ctx.withToolbarForSet(tb, sc)
}

// builder is allocated for every build pass. Its 1016 bytes plus the 8-byte
// header of large pointerful objects fill the 1024-byte size class; growing
// past that moves it to the 1152 class, 128 bytes more per frame. That is
// cheap: expect small frame benchmarks' B/op to move by that much rather than
// contorting the struct to avoid it. The same holds for frame and
// viewBuildCache, also allocated per pass.
type builder struct {
	nodes        nodeArena
	siblingNodes siblingNodeHint
	ids          map[string]*node // IDs registered by this pass (see nodeIndex)
	viewBuilds   []*viewBuildCache
	memos        []openMemo  // element memos being built (incremental_memo.go)
	memoDeps     []stateRead // their dependencies
	memoInner    []*elemMemo // the memos directly within them (elemMemo.inner)
	w            *windowRuntime
	f            *frame
	tree         *layout.Tree
	th           *Theme
	strings      *Strings
	ctx          *buildContext
	fonts        *text.FontSystem
	scale        float32
	textScale    float32
	errs         []error
	lists        []*node
	layers       []deferredLayer

	editorMeasures []pendingEditorMeasure

	// shared lists the caches whose subtrees this pass shares; sharedRoots
	// indexes them by root once place copies a subtree; scrollBuf and
	// sizeBuf collect a shared subtree's scroll containers and OnSizeChange
	// elements (see placeShared).
	shared      []*viewBuildCache
	kept        []*viewBuildCache // builds whose subtrees, the presented frame's, are kept as is (keepView)
	keptChecked int               // changed slots checkKept has seen
	// pathBuilt lists the builds rebuilt by paths; pathCopies maps the
	// presented nodes on the paths to their copies, and pathOut holds the
	// presented roots of the views rebuilt that the frame no longer has
	// (rebuildPath).
	pathBuilt      []*viewBuildCache
	pathCopies     map[*node]*node
	pathNext       map[*node]int // next child to inspect in each path copy (tree order)
	pathOut        map[*node]struct{}
	sharedRoots    map[*node][]*viewBuildCache
	lent           map[*node]struct{} // copies sharing their presented version's children (lend)
	scrollBuf      []*node
	sizeBuf        []*node
	anims          []*node // animated indicators; they request frames while visible
	colorAlpha     []colorAlphaTask
	rangeCalendars []rangeCalendarLayoutTask
	liveImageSnaps map[*node]imageLiveSnapshot

	componentOwner     View
	componentOutputID  uint64
	compDepth          int // nesting of components being built (see component.go)
	childIndex         int // declaration index of current child within its parent
	slotLogicalParent  *node
	slotLogicalIndex   int
	slotRowPrefix      string
	splicedParents     map[*node]*node
	splicedOut         map[*node]struct{}
	skipDeps           *skipDepFlags
	skipThemeDeps      *skipDepFlags
	skipMutableKeyed   *bool
	themePool          []*Theme
	presentedThemeMask uint64

	// layerBound is where layers are placed (see layerBounds), set once
	// per pass when first needed.
	layerBound                   Rect
	hasLayerBound                bool
	windowControlElements        uint8 // app-placed sides seen in verification mode
	menuBarSeen                  bool  // one window-wide MenuBar, including empty ones
	toolbarNoShrink              bool
	inToolbarItem                bool
	pendingToolbarOverflowMore   bool
	fixedTextScale               bool
	pendingToolbarMeta           *toolbarMeta
	pendingToolbarStaticOverflow []MenuItem
	activeToolbar                *toolbarMeta
	pendingToolbarOpenMS         *menuState
	toolbarWarns                 *toolbarWarnCollector
	reservedOverflowBuf          [2]string
	reservedOverflowIDs          []string
	toolbars                     []builtToolbar
	tabsBuild                    *tabsBuildState
	// relayout is set when list rows were built for a viewport or scroll
	// offset that layout then changed.
	relayout bool
	// focusMoved is set when closing a menu during the build moved focus:
	// nodes built before it have stale focus styles.
	focusMoved bool
	// restart is set when a pass that kept subtrees found one elsewhere in
	// the frame too (see collision).
	restart bool
	// A retained PaintStyle started transforming. Reprobe all bindings on
	// fresh nodes in the next pass, keeping valid Render and Build outputs.
	styleEffectRestart bool
	noNodeReuse        bool
	// redacting is set while painting a private subtree (one placeholder
	// covers it).
	redacting bool
	// groupAlpha is the product of the opacities of the compositing
	// layers around the node being painted (see paintNode). Lifted nodes
	// are painted outside those layers, so they multiply it in themselves.
	groupAlpha float32
	// transformed counts the ContentTransforms around the node being
	// painted, effected the ScaleEffects and RotationEffects: what the
	// platform draws cannot be in one.
	transformed  int
	effected     int
	layoutAnchor *node
	layerKey     layoutKey

	// ghost is the dragged element's command range and opacity, repainted
	// under the pointer as the drag preview.
	ghost struct {
		node     *node
		from, to scene.Pos
		origin   scene.Point // painted source origin in physical pixels
		opacity  float32
	}

	// Animation: the frame clock, the motion mode, whether a
	// Canvas read a moving Animated value, nodes whose style transitions
	// move, nodes with AnimateLayout/Enter/Exit, the AnimateLayoutAs keys
	// of the frame, exit ghosts by anchor ID, the layout offset of the
	// nearest gliding ancestor while painting, nodes painted last (lifted)
	// and the one being painted so.
	now           time.Time
	moving        []*node
	pendingColors []pendingColorNode
	motion        []*node
	keys          map[string]bool
	ghosts        map[string][]*exitGhost
	flip          Point
	exitDepth     int
	lifted        []liftedNode
	lifting       *node

	// Paint culling: edges of the forced paths (see markForced) and
	// painting without culling (verification, see checkCulled).
	forced    []forcedEdge
	forcedBuf [4]forcedEdge

	// Borrowed per-window scratch stacks for RadioGroup contexts (controls.go).
	radio *radioBuildScratch

	// Paint-phase reactive bindings and motion staging (animation.go, paint_binding.go).
	bindClock          paintClock
	motionStage        *motionStage
	enclosingOutput    uint64
	localCallbackGen   uint64
	dynTextColor       Color
	motionMode         platform.MotionMode
	paintMoving        bool
	uncull             bool
	localOutputFlags   uint8
	hasDynTextColor    bool
	paintNeedsRebuild  bool
	paintRebuildReason repaintFallback

	// Borrowed per-window scratch stacks for text field boundary tracking and
	// frame-end reconciliation (text_bind.go).
	fields *fieldBuildScratch

	// Frame-local accumulator for focus callbacks triggered while w.building == true.
	buildPostCommit []postCommitEvent
}

// radioBuildScratch holds reusable build-pass stacks for RadioGroup contexts
// and seen values on windowRuntime, keeping builder compact when a frame has
// no radio groups and avoiding per-frame slice allocations on steady frames.
type radioBuildScratch struct {
	groups     []radioGroupCtx
	seen       []radioItemElement
	viewSeenAt []int
}

func (s *radioBuildScratch) reset() {
	clear(s.groups)
	clear(s.seen)
	s.groups = s.groups[:0]
	s.seen = s.seen[:0]
	s.viewSeenAt = s.viewSeenAt[:0]
}

func (b *builder) radioScratch() *radioBuildScratch {
	if b.radio == nil {
		b.radio = &b.w.radioScratch
	}
	return b.radio
}

func (f *frame) addRadioTarget(nb *nodeBuild, t radioSelectTarget) {
	if nb == nil || t == nil {
		return
	}
	entry := frameRadioTarget{build: nb, target: t}
	if f.radioTarget0.build == nil {
		f.radioTarget0 = entry
		return
	}
	f.radioTargets = append(f.radioTargets, entry)
}

func (f *frame) radioTarget(nb *nodeBuild) radioSelectTarget {
	if f.radioTarget0.build == nb {
		return f.radioTarget0.target
	}
	for i := range f.radioTargets {
		if f.radioTargets[i].build == nb {
			return f.radioTargets[i].target
		}
	}
	return nil
}

func (b *builder) addRadioError(err error) {
	b.f.radioErrors = append(b.f.radioErrors, err)
	for _, c := range b.viewBuilds {
		r := c.ensureRadio()
		r.errs = append(r.errs, err)
	}
}

func (b *builder) recordRadioTarget(nb *nodeBuild, t radioSelectTarget) {
	if nb == nil || t == nil {
		return
	}
	b.f.addRadioTarget(nb, t)
	if n := len(b.viewBuilds); n != 0 {
		c := b.viewBuilds[n-1]
		entry := frameRadioTarget{build: nb, target: t}
		if c.radioTarget.build == nil {
			c.radioTarget = entry
		} else {
			r := c.ensureRadio()
			r.targetsExtra = append(r.targetsExtra, entry)
		}
		b.markBuildFlag(viewBuildHasRadioTargets)
	}
}

func (f *frame) addMountedAction(meta *actionMeta) error {
	if meta == nil {
		return nil
	}
	if f.mountedActions == nil {
		f.mountedActions = make(map[string]*actionMeta)
	}
	existing := f.mountedActions[meta.name]
	if existing == nil {
		f.mountedActions[meta.name] = meta
		return nil
	}
	if existing == meta {
		return nil
	}
	f.mountedActions[meta.name] = conflictedActionMeta
	return fmt.Errorf("ui: conflicting definitions for action %q", meta.name)
}

func (b *builder) mountActionCall(call ActionCall) {
	b.mountActionMeta(actionMetaOfCall(call))
}

func (b *builder) mountActionHandler(h ActionHandler) {
	b.mountActionMeta(h.meta)
}

func (b *builder) mountActionMeta(meta *actionMeta) {
	if meta == nil {
		return
	}
	if err := b.f.addMountedAction(meta); err != nil {
		b.f.reportErrs = append(b.f.reportErrs, err)
	}
	if n := len(b.viewBuilds); n != 0 {
		c := b.viewBuilds[n-1]
		if !slices.Contains(c.mountedActions, meta) {
			c.mountedActions = append(c.mountedActions, meta)
		}
		b.markBuildFlag(viewBuildHasMountedActions)
	}
}

func (b *builder) mountMenuItems(items []MenuItem, depth int) {
	for i := range items {
		it := &items[i]
		if it.Separator || it.section {
			continue
		}
		if it.group != nil {
			for j := range it.group.options {
				b.mountActionCall(it.group.options[j].item.Action)
			}
			continue
		}
		if it.Items != nil && depth+1 < maxMenuDepth {
			if len(it.Items) > 0 {
				b.mountMenuItems(it.Items, depth+1)
			}
			continue
		}
		b.mountActionCall(it.Action)
	}
}

func (b *builder) restoreMountedActions(c *viewBuildCache, skip []int) bool {
	if !c.hasFlag(viewBuildHasMountedActions) {
		return false
	}
	restored := b.collectRestoredMountedActions(c, skip)
	if restored {
		b.markBuildFlag(viewBuildHasMountedActions)
	}
	return restored
}

func (b *builder) collectRestoredMountedActions(c *viewBuildCache, skip []int) bool {
	restored := false
	for _, meta := range c.mountedActions {
		if err := b.f.addMountedAction(meta); err != nil {
			b.f.reportErrs = append(b.f.reportErrs, err)
		}
		restored = true
	}
	for j, d := range c.views {
		if d.hasFlag(viewBuildHasMountedActions) && !slices.Contains(skip, j) {
			if b.collectRestoredMountedActions(d, nil) {
				restored = true
			}
		}
	}
	return restored
}

func (b *builder) restoreRadioTargets(c *viewBuildCache, skip []int) {
	if !c.hasFlag(viewBuildHasRadioTargets) {
		return
	}
	if c.radioTarget.build != nil {
		b.f.addRadioTarget(c.radioTarget.build, c.radioTarget.target)
	}
	if c.radio != nil {
		for _, entry := range c.radio.targetsExtra {
			b.f.addRadioTarget(entry.build, entry.target)
		}
	}
	for j, d := range c.views {
		if d.hasFlag(viewBuildHasRadioTargets) && !slices.Contains(skip, j) {
			b.restoreRadioTargets(d, nil)
		}
	}
	b.markBuildFlag(viewBuildHasRadioTargets)
}

// liftedNode is a node painted after the whole tree, with the opacity of
// its ancestors.
type liftedNode struct {
	n               *node
	opacity         float32
	shift           Point // maps n's space to the window (frame.window)
	dynTextColor    Color
	hasDynTextColor bool
	th              *Theme
}

func joinID(scope, id string) string {
	if scope == "" {
		return id
	}
	return scope + "/" + id
}

// maxBuildPasses bounds the layout passes of one frame. Lists build their
// rows for the viewport and scroll offset of the previous pass, so a pass
// that changes them is repeated; so is one in which an OnSizeChange element
// changed size, after its callback.
const maxBuildPasses = 3

// passResult is how a build pass ended.
type passResult uint8

const (
	passDone passResult = iota // a frame or an error
	// passRelayout: list rows were built for a stale viewport or scroll
	// offset, or an OnSizeChange element changed size (buildFrame reports
	// the sizes before the next pass).
	passRelayout
	// passScrollRestore removes a superseded provisional offset before the
	// final frame can be presented, even when the layout budget is used up.
	passScrollRestore
	// passRestart: a subtree the pass kept, as the presented frame has it,
	// changed or is elsewhere in the frame too. The frame is built again
	// without keeping: only the first pass after a commit keeps (ADR-016
	// §6.1, 2.3d).
	passRestart
	// passStyleRestart retries with fresh nodes, independently of layout
	// and kept-subtree restarts.
	passStyleRestart
	// passFitResize: a FitContent tray panel's natural content height changed
	// from the window height and triggered a synchronous resize before
	// placement and painting.
	passFitResize
)

func (r passResult) String() string {
	switch r {
	case passDone:
		return "passDone"
	case passRelayout:
		return "passRelayout"
	case passScrollRestore:
		return "passScrollRestore"
	case passRestart:
		return "passRestart"
	case passStyleRestart:
		return "passStyleRestart"
	case passFitResize:
		return "passFitResize"
	default:
		return fmt.Sprintf("passResult(%d)", r)
	}
}

func formatPassResultMismatch(res, again passResult) error {
	if res == passRelayout || again == passRelayout {
		return fmt.Errorf("ui: incremental verification: window.relayout: %v != %v (%s != %s)",
			res == passRelayout, again == passRelayout, res, again)
	}
	return fmt.Errorf("ui: incremental verification: pass result %s != %s", res, again)
}

// A rejected frame must be reported even if an element failed with an
// error that would be silent when returned by an action.
type frameBuildError struct{ error }

func (e frameBuildError) Unwrap() error { return e.error }

// buildFrame renders invalidated views and produces a new frame. The
// presented frame's observable data does not change: the new versions bound
// to slots are published only when the frame is committed.
type outputScope struct {
	peak  uint64
	local uint64
	flags uint8
}

const (
	outputFresh uint8 = 1 << iota
	outputListRow
)

type localOutputStamp struct {
	pass  uint64
	local uint64
}

func (b *builder) outputScope() outputScope {
	return outputScope{peak: b.enclosingOutput, local: b.localCallbackGen, flags: b.localOutputFlags}
}

func (b *builder) restoreOutputScope(prev outputScope) {
	b.enclosingOutput, b.localCallbackGen, b.localOutputFlags = prev.peak, prev.local, prev.flags
}

func (b *builder) enterCached(out uint64) outputScope {
	prev := b.outputScope()
	if out > b.enclosingOutput {
		b.enclosingOutput = out
	}
	b.localCallbackGen, b.localOutputFlags = 0, 0
	return prev
}

func (b *builder) enterLocal(extraFlags uint8, kind, scope string) outputScope {
	return b.enterLocalSub(extraFlags, kind, scope, "")
}

func (b *builder) enterLocalSub(extraFlags uint8, kind, scope, sub string) outputScope {
	prev := b.outputScope()
	var gen uint64
	fresh := false
	w := b.w
	if w != nil && w.verifying() {
		stamp := verifyPureValue(w, localOutputVerifyKey(kind, scope, sub), func() localOutputStamp {
			return localOutputStamp{}
		})
		gen = stamp.local
		fresh = !w.verify.repaint && stamp.pass == w.passSeq
	} else {
		if w != nil {
			w.outputs++
			gen = w.outputs
			if w.verify != nil {
				verifyPureValue(w, localOutputVerifyKey(kind, scope, sub), func() localOutputStamp {
					return localOutputStamp{pass: w.passSeq, local: gen}
				})
			}
		}
		fresh = true
	}
	if gen > b.enclosingOutput {
		b.enclosingOutput = gen
	}
	b.localCallbackGen = gen
	flags := (b.localOutputFlags & outputListRow) | extraFlags
	if fresh {
		flags |= outputFresh
	}
	b.localOutputFlags = flags
	return prev
}

func localOutputVerifyKey(kind, scope, sub string) string {
	if sub == "" {
		return "LocalOutput:" + kind + ":" + scope
	}
	return "LocalOutput:" + kind + ":" + scope + ":" + sub
}

func (b *builder) freshLocalOutput() bool {
	return b.localCallbackGen != 0 && b.localOutputFlags&outputFresh != 0
}

func (b *builder) freshListRow() bool {
	return b.localOutputFlags&(outputFresh|outputListRow) == outputFresh|outputListRow
}

func (b *builder) parentOutput(owner View, e *viewEntry) uint64 {
	if b.componentOwner == owner && b.componentOutputID != 0 {
		return b.componentOutputID
	}
	if e != nil {
		return e.output
	}
	return 0
}

func (b *builder) outputPeak(owner View) uint64 {
	peak := b.enclosingOutput
	if b.localCallbackGen > peak {
		peak = b.localCallbackGen
	}
	if b.componentOutputID > peak {
		peak = b.componentOutputID
	}
	if len(b.viewBuilds) != 0 {
		if out := b.output(); out > peak {
			peak = out
		}
	}
	if owner != nil && b.w != nil {
		if e := b.w.views[owner]; e != nil && e.output > peak {
			peak = e.output
		}
	}
	return peak
}

func (b *builder) elementOutput() uint64 {
	if b.localCallbackGen != 0 {
		return b.localCallbackGen
	}
	return b.outputPeak(nil)
}

func (b *builder) snapshotOutput() outputScope {
	return outputScope{
		peak:  b.outputPeak(nil),
		local: b.localCallbackGen,
		flags: b.localOutputFlags,
	}
}

func (b *builder) restoreDeclaredOutput(decl outputScope) outputScope {
	prev := b.outputScope()
	if decl.peak > b.enclosingOutput {
		b.enclosingOutput = decl.peak
	}
	b.localCallbackGen, b.localOutputFlags = decl.local, decl.flags
	return prev
}

func (w *windowRuntime) buildFrame() (*frame, error) {
	return w.buildFrameWithFallback(fallbackNone)
}

func (b *windowRuntime) buildFrameWithFallback(fallback repaintFallback) (f *frame, err error) {
	w := b
	w.nextGen() // consumed even if the build fails
	w.restyleOff = false
	var pendingMotion *motionStage
	var buildPostCommit []postCommitEvent
	var ip *interPassRecord
	tx := w.acquireFrameTx()
	w.frameTx = tx
	defer func() {
		w.frameTx = nil
		if !tx.commitPending {
			tx.reset()
		}
		w.interPass = nil
		if ip != nil {
			ip.reset()
		}
		if w.motionStageScratch != nil {
			w.motionStageScratch.reset(false, false)
		}
	}()
	func() {
		defer func() {
			if r := recover(); r != nil {
				w.interPass = nil
				f, err = nil, fmt.Errorf("ui: panic while building frame: %v", r)
			}
		}()
		restarted, restoredScroll := false, false
		styleEffectRestarted, noNodeReuse := false, fallback == fallbackStyle
		for pass := 0; pass < maxBuildPasses; {
			var res passResult
			w.discardVersions()
			w.syncFitPanelLayout()
			f, res, err, buildPostCommit, pendingMotion = w.buildPassWithPending(pass == maxBuildPasses-1, noNodeReuse, buildPostCommit)
			noNodeReuse = false
			sized := w.sizeReports
			w.sizeReports = nil
			if err != nil || res == passDone || w.closed {
				break
			}
			if res == passStyleRestart {
				if styleEffectRestarted {
					err = fmt.Errorf("ui: PaintStyle transform did not stabilize after rebuilding nodes")
					break
				}
				if frameMetricsEnabled {
					w.metricCount(metricRestarts, 1)
				}
				styleEffectRestarted, noNodeReuse = true, true
				continue
			}
			if res == passFitResize {
				if w.trayPanel != nil {
					if ip == nil {
						ip = w.acquireInterPass()
					}
					w.interPass = ip
					ip.suppressExternal = true
					w.trayPanel.handleFitResize(w.fitPanelWant)
					ip.suppressExternal = false
					w.interPass = nil
				}
				if w.closed {
					break
				}
				pass++
				continue
			}
			if res == passScrollRestore {
				if restoredScroll {
					err = fmt.Errorf("ui: layout did not stabilize while resolving scroll requests")
					break
				}
				restoredScroll = true
				continue
			}
			if res == passRestart && !restarted {
				// A restart does not use up a layout pass.
				if frameMetricsEnabled {
					w.metricCount(metricRestarts, 1)
				}
				restarted = true
				continue
			}
			if sized != nil {
				// The next pass renders the views the callbacks invalidate:
				// they need no frame of their own.
				needs := w.needsFrame
				if ip == nil {
					ip = w.acquireInterPass()
				}
				w.interPass = ip
				w.reportSizes(sized)
				w.interPass = nil
				if w.closed {
					w.needsFrame = false
					break
				}
				w.needsFrame = needs
			}
			pass++
		}
	}()
	if w.closed {
		w.rollbackFailedFullBuild(ip, true)
		return nil, nil
	}
	if err == nil && f == nil {
		err = fmt.Errorf("ui: build passes exhausted without producing a frame")
	}
	if err != nil {
		err = frameBuildError{err}
		w.rollbackFailedFullBuild(ip, false)
		return nil, err
	}
	f.gen = w.gen
	tx.commitGen = f.gen
	if len(buildPostCommit) > 0 {
		f.buildPostCommit = buildPostCommit
	}
	if pendingMotion != nil {
		pendingMotion.apply(w)
		pendingMotion.reset(false, false)
	}
	w.finishSuccessInterPass(ip)
	if w.verifyIncremental {
		w.warnAnonymousChanges(f)
	}
	tx.focus.clearAddedDismiss()
	tx.commitPending = true
	return f, nil
}

// buildPass builds the frame once. It reports relayout instead of a frame
// when list rows were built for a stale viewport or scroll offset, focus
// moved during the build, or an OnSizeChange element changed size, unless
// final is set. Even the final layout pass may need a restart for a
// stale kept subtree or a newly discovered PaintStyle transform.
func (w *windowRuntime) buildPass(final bool) (f *frame, res passResult, err error) {
	f, res, err, _, _ = w.buildPassWithPending(final, false, nil)
	return
}

func (w *windowRuntime) buildPassWithPending(final, noNodeReuse bool, buildPostCommit []postCommitEvent) (f *frame, res passResult, err error, pending []postCommitEvent, pendingMotion *motionStage) {
	// Refresh before both the real build and its verification clone. A size
	// callback between passes can also change the window direction.
	if w.titleBar != nil && w.syncTitleBarDirection() {
		w.refreshTitleBar()
	}
	w.classifyRestyle(final)
	if !w.verifyIncremental || w.verify != nil {
		return w.buildPassUncheckedWithPending(final, noNodeReuse, buildPostCommit)
	}
	shadow := w.verificationClone()
	defer shadow.discardPaths()
	shadow.builtinTextMenus = slices.Clone(w.builtinTextMenus)
	shadow.builtinTextMenusSynced = true
	w.verify = newVerifyPass()
	defer func() { w.verify = nil }()
	f, res, err, pending, pendingMotion = w.buildPassUncheckedWithPending(final, noNodeReuse, buildPostCommit)
	if w.closed || err != nil || res == passRestart || res == passStyleRestart {
		return
	}
	// Every result replayed below needs the reused readers' tapes patched,
	// including a relayout or fit resize that returns before applyRestyle.
	w.patchStyleTapes(w.presented)
	shadow.verifyValueReaders = &w.values
	shadow.verify = w.verify.replay()
	rebuilt, again, rebuildErr := shadow.buildPassUnchecked(final)
	if rebuildErr != nil {
		return nil, passDone, fmt.Errorf("ui: incremental verification: full rebuild: %w", rebuildErr), nil, nil
	}
	if again != res {
		return nil, passDone, formatPassResultMismatch(res, again), nil, nil
	}
	if res == passFitResize && w.fitPanelWant != shadow.fitPanelWant {
		return nil, passDone, fmt.Errorf("ui: incremental verification: tray fitHeight %v != %v",
			w.fitPanelWant, shadow.fitPanelWant), nil, nil
	}
	if err = compareFrames(f, rebuilt); err != nil {
		return nil, passDone, err, nil, nil
	}
	if f == nil {
		return
	}
	if err = verifyScrollTrial(w.scrollBuild, shadow.scrollBuild); err != nil {
		return nil, passDone, err, nil, nil
	}
	if err = verifyFrameIndex(f); err != nil {
		return nil, passDone, err, nil, nil
	}
	if err = verifySummaries(f); err != nil {
		return nil, passDone, err, nil, nil
	}
	w.saveVerifyBuild(f)
	return
}

// buildPassUnchecked also serves as the oracle: a shadow runtime has fresh
// layout trees and replays application callbacks without calling them again.
func (w *windowRuntime) buildPassUnchecked(final bool) (f *frame, res passResult, err error) {
	f, res, err, _, _ = w.buildPassUncheckedWithPending(final, false, nil)
	return
}

func (w *windowRuntime) buildPassUncheckedWithPending(final, noNodeReuse bool, buildPostCommit []postCommitEvent) (f *frame, res passResult, err error, pending []postCommitEvent, pendingMotion *motionStage) {
	domain := w.app.valueDomain()
	defer domain.restore(domain.enter(valueAppFrame))
	var b *builder
	defer func() {
		if r := recover(); r != nil {
			if b != nil {
				// The builds being made are never installed: the views
				// reused within them drop them (see linkOuter).
				for _, c := range b.viewBuilds {
					w.staleView(c)
				}
				if len(b.memos) != 0 {
					// The open memos' entries were not cleared from the
					// pooled buffers: drop them with what they retain.
					w.memoDeps, w.memoInner = nil, nil
				}
			}
			f, res, err = nil, passDone, fmt.Errorf("ui: panic while building frame: %v", r)
		}
		if b != nil && (err != nil || res != passDone) {
			// The outputs of the builds rebuilt by paths are copies the
			// frame never presents: no later pass can keep them.
			for _, c := range b.pathBuilt {
				w.staleView(c)
			}
		}
	}()
	if w.verifyValueReaders != nil {
		for _, r := range w.verifyValueReaders.rows {
			r.checkVersions()
		}
	}
	w.beginValueGroup(w.values.rows)
	if frameMetricsEnabled {
		w.metricCount(metricBuildPasses, 1)
	}
	// Views reached later in this pass render in it (see invalidate).
	w.passSeq++
	if tx := w.activeFrameTx(); tx != nil {
		tx.passCount++
	}
	w.building = true
	defer func() {
		w.building = false
		if b != nil {
			b.buildPostCommit = nil
			if b.radio != nil {
				b.radio.reset()
			}
			if b.fields != nil {
				b.fields.reset()
			}
			if len(b.toolbars) != 0 {
				clear(b.toolbars)
			}
			w.toolbarBuf = b.toolbars[:0]
			if b.lent != nil {
				clear(b.lent)
				w.lentBuf = b.lent
			}
		}
	}()
	var fontGen uint64
	if w.app.fonts != nil {
		fontGen = w.app.fonts.Generation()
	}
	w.prepareLayout()
	textScale := w.app.effectiveLayoutTextScale()
	ids := map[string]*node{}
	rootCtx := w.buildContextSet().root
	stage := w.acquireMotionStage(true, true)
	b = &builder{
		w: w, tree: w.tree,
		strings: verifyPureValue(w, "builder strings", func() *Strings { return w.app.resolvedStrings() }),
		ctx:     rootCtx,
		fonts:   w.app.fonts, scale: w.scale, textScale: textScale,
		f: &frame{byID: nodeIndex{base: ids}, width: w.width, height: w.height, scale: w.scale, textScale: textScale, focus: w.focus, reference: w.verifying(),
			pass: w.passSeq, fontGen: fontGen, work: true},
		ids: ids,
		now: verifyPureValue(w, "frame clock", w.now), motionMode: verifyPureValue(w, "motion mode", w.app.animationMode),
		nodes:           newNodeArena(w.frameNodes),
		toolbars:        w.toolbarBuf[:0],
		motionStage:     stage,
		buildPostCommit: buildPostCommit,
		noNodeReuse:     noNodeReuse,
	}
	th := verifyPureValue(w, "root theme", func() *Theme { return b.resolveRootTheme(w.app.theme) })
	b.th = th
	b.f.rootTheme = th
	w.activeBuilder = b
	defer func() { w.activeBuilder = nil }()
	if frameMetricsEnabled {
		b.f.metricBind(w)
	}
	direction := w.resolvedDirection()
	rootEl := w.renderView(w.root, "", direction, th)
	ts := textStyle{color: th.Text, size: th.FontSize, weight: Regular, family: th.FontFamily.id, lang: w.app.lang, layoutDirection: direction}

	// The window node fills the window; the root element grows to fill it.
	win := b.newNode(nodeBuild{kind: kindDiv, owner: w.root, checked: -1, role: RoleWindow}, nil)
	b.slotOf(win)
	win.style.Column().AlignItems(Stretch).Background(th.Background)
	win.ts = ts
	child := b.buildWindowContent(win, rootEl, ts)
	if child != nil {
		win.children = []*node{child}
	}
	// A pass to be built again reports no error: one built without keeping
	// finds those that remain.
	fail := func(err error) (*frame, passResult, error, []postCommitEvent, *motionStage) {
		if b.restarting() {
			return nil, passRestart, nil, b.buildPostCommit, nil
		}
		return nil, passDone, err, b.buildPostCommit, nil
	}
	if b.restarting() {
		return nil, passRestart, nil, b.buildPostCommit, nil
	}
	if len(b.errs) > 0 {
		return nil, passDone, b.errs[0], b.buildPostCommit, nil
	}
	var kids []layout.NodeID
	if child != nil {
		kids = append(kids, child.lid)
	}
	ls := toLayoutStyle(&win.style, win.ts.layoutDirection)
	ls.Size = layout.Size[layout.Dimension]{Width: layout.Length(w.width), Height: layout.Length(w.height)}
	avail := layout.Size[layout.AvailableSpace]{Width: layout.Definite(w.width), Height: layout.Definite(w.height)}
	if w.fitPanel.active {
		ls.Size.Height = layout.Auto()
		ls.MinSize.Height = layout.Length(w.fitPanel.minH)
		ls.MaxSize.Height = layout.Length(w.fitPanel.maxH)
		avail.Height = layout.MaxContent()
	}
	win.lid = b.layoutNode(win, ls, nil, kids...)
	w.layouts++
	if frameMetricsEnabled {
		w.metricCount(metricComputes, 1)
	}
	if !b.checkKept() {
		return nil, passRestart, nil, b.buildPostCommit, nil
	}
	if frameMetricsEnabled {
		w.metricLap(phaseBuild)
	}
	b.prepareToolbarsForLayout(0, b.layers)
	if err := b.computeLayout(win.lid, avail); err != nil {
		return fail(err)
	}
	if w.fitPanel.active {
		targetH := snapTrayPanelFitHeight(w.tree.Layout(win.lid).Size.Height, w.fitPanel.minH, w.fitPanel.maxH)
		b.f.fitHeight = targetH
		if !final && absDiff(targetH, w.height) > trayPanelFitHeightEpsilon {
			w.fitPanelWant = targetH
			return nil, passFitResize, nil, b.buildPostCommit, nil
		}
	}
	b.f.layoutGen = w.tree.Generation()
	b.f.root = win
	b.f.titleBarHeight = w.titleBar.height()
	full := Rect{0, 0, w.width, w.height}
	b.placeNode(win, Point{}, 1, full, false)
	b.flushTabReveals()
	// place binds only copies of nodes the pass has, the shared ones: none
	// is another version of a kept node.
	b.keptChecked = len(w.changed)
	for _, l := range b.lists {
		if l.isHidden() {
			continue // keep the viewport of the last visible layout
		}
		st := w.states[l.id]
		b.measureRows(l)
		vp := l.viewport(b.scale)
		// Even half a logical pixel can cross a fixed-column threshold on HiDPI.
		if st != nil && (absDiff(st.viewport.Height, vp.Height) > 0.5 || absDiff(st.viewport.Width, vp.Width) > 0.5 ||
			l.list.grid != nil && st.viewport != vp) {
			st.setViewport(vp)
			b.relayout = true
		}
	}
	b.measureRangeCalendars(final)
	b.measureFormLayouts(final)
	b.measureTabsOverflow(final)
	if frameMetricsEnabled {
		w.metricLap(phaseLayout)
	}
	if b.relayout || b.focusMoved {
		if frameMetricsEnabled {
			if b.relayout {
				w.metricFallback(fallbackListViewport)
			} else {
				w.metricFallback(fallbackFocusMoved)
			}
		}
		if !final && len(w.scrollCommands) == 0 && len(w.scrollMotions) == 0 {
			return nil, passRelayout, nil, b.buildPostCommit, nil
		}
		// Out of passes (for example lists nested in rows keep appearing):
		// present this frame and build the remaining rows in the next one.
		if final && b.relayout {
			w.markDirty()
		} else if final {
			w.markFocusDirty()
		}
	}
	if err := b.buildLayers(win, final); err != nil {
		return fail(err)
	}
	if err := b.buildWebDialogs(); err != nil {
		return fail(err)
	}
	if err := b.buildWindowControlLayer(win); err != nil {
		return fail(err)
	}
	if err := b.buildToasts(win); err != nil {
		return fail(err)
	}
	if (len(b.kept) != 0 || len(b.pathBuilt) != 0) && b.checkKept() {
		b.inheritIndex(w.presented)
	}
	b.checkWindowControls()
	if len(b.errs) > 0 { // duplicates found by place and the kept subtrees' checks
		return fail(b.errs[0])
	}
	b.applyRestyle()
	if b.restarting() {
		return nil, passRestart, nil, b.buildPostCommit, nil
	}
	if res := b.resolveScrolls(final); res != passDone {
		return nil, res, nil, b.buildPostCommit, nil
	}
	if b.relayout || b.focusMoved {
		if !final {
			return nil, passRelayout, nil, b.buildPostCommit, nil
		}
		if b.relayout {
			w.markDirty()
		} else {
			w.markFocusDirty()
		}
	}
	if !final && w.sizeChanged(b.f.sizeWatch) {
		// Report the sizes before painting and build again (OnSizeChange).
		// The last pass is shown as is and reports after its commit.
		w.sizeReports = b.f.sizeWatch
		return nil, passRelayout, nil, b.buildPostCommit, nil
	}
	if frameMetricsEnabled {
		w.metricLap(phaseBuild)
	}
	b.resolveColorAlphaImages()
	b.f.summarize(win, b.summaryStates())
	b.f.indexSummaries(win)
	b.syncPaintLiveSources()
	b.motionPass() // finds the motion elements by their summaries
	for _, n := range b.anims {
		if n.isHidden() {
			continue
		}
		if g := b.f.window(n); !g.rect(n.bounds).Intersect(g.clip).Empty() {
			b.f.animating = true
			b.f.indicatorAnimating = true
		}
	}
	w.frameNodes = b.nodes.hint()
	if d := w.interact.dnd; d.isActiveInternal() {
		if src := b.f.byID.get(d.src); src != nil && !src.isHidden() {
			origin := d.previewOrigin(w.interact.pointerPos)
			b.f.dragPreview = Rect{origin.X, origin.Y, src.bounds.Width, src.bounds.Height}
		}
	}
	if len(b.f.hosts) > 0 {
		b.f.hostSpecs = computeHostSpecs(b.f, b.w.hostIsComposited(platform.HostWebView), b.w.isModalBlocked())
	}
	if frameMetricsEnabled {
		w.metricLap(phaseSummarize)
	}
	b.syncFieldEdits()
	b.paint()
	if frameMetricsEnabled {
		w.metricLap(phasePaint)
	}
	if b.styleEffectRestart {
		return nil, passStyleRestart, nil, b.buildPostCommit, nil
	}
	if len(b.errs) > 0 { // reported while painting (Canvas, ContentTransform contents)
		return fail(b.errs[0])
	}
	b.f.paintAnimating = b.paintMoving
	b.f.animating = b.f.animating || b.paintMoving
	// A color transition out of view rules out repainting too: a repaint
	// keeps every node's sampled colors, and the D222 color frame that would
	// advance it needs canPaintFrame, which a visible Canvas rules out (D1463).
	b.f.hasBuildStyleAnim = len(b.f.colorTargets) != 0 || len(b.moving) != 0 || len(b.pendingColors) != 0
	b.f.repaintable = b.f.animating && !b.f.hasBuildStyleAnim && b.f.motionRepaintable()
	b.f.delayRepaintable = !b.f.delayWakeAt.IsZero() && !b.f.hasBuildStyleAnim && b.f.motionRepaintable()
	if b.restarting() {
		return nil, passRestart, nil, b.buildPostCommit, nil
	}
	if len(b.f.hosts) > 0 && b.f.hasHostVisibilityOverrides() {
		b.f.hostSpecs = computeHostSpecs(b.f, b.w.hostIsComposited(platform.HostWebView), b.w.isModalBlocked())
	}
	w.sem.ax = w.publishesAX()
	w.sem.states = b.summaryStates()
	e := w.sem.build(b.f, w.focus)
	b.f.sem, b.f.ax, b.f.semHash, b.f.axHash = e.n, e.p, e.sem, e.ax
	b.finalizeThemePool()
	if frameMetricsEnabled {
		w.metricLap(phaseSemantics)
	}
	pendingMotion = nil
	if !b.w.verifying() {
		pendingMotion = b.motionStage
	}
	return b.f, passDone, nil, b.buildPostCommit, pendingMotion
}

// restarting reports that the pass is to be built again without keeping
// subtrees (passRestart): a kept subtree is elsewhere in the frame too
// (collision), or a kept build or one rebuilt by paths is outdated by a
// change during this pass, so the presented frame's nodes it has are not its
// output; a Ref request made during the pass needs every Ref attached. Only
// these count: a build this pass made and that went stale shows its new
// output, and the next frame builds it again (ADR-016 §6.1, 2.3d).
func (b *builder) restarting() bool {
	if b.restart {
		return true
	}
	if len(b.kept) == 0 && len(b.pathBuilt) == 0 {
		return false
	}
	if b.w.refAsk.pending() {
		return true
	}
	for _, c := range b.kept {
		if b.outdated(c) {
			return true
		}
	}
	for _, c := range b.pathBuilt {
		if b.outdated(c) {
			return true
		}
	}
	return false
}

// outdated reports that c, kept or rebuilt by paths, went stale during the
// pass, or lists a build within it that the pass did not make or rebuild. One
// the pass made that went stale after shows its new output.
func (b *builder) outdated(c *viewBuildCache) bool {
	if c.stale {
		return true
	}
	for _, d := range c.inner {
		if d.used != b.w.passSeq {
			return true
		}
	}
	return false
}

// repaintFrame paints the presented frame again at the current frame clock
// for an animation frame that only advances indicators and motion (D200,
// D1065): no view is rendered and nothing is built or laid out. The new
// frame shares nodes, semantics and hit regions with the presented one;
// motion is sampled again into its own table.
func (w *windowRuntime) repaintFrame(fallback *repaintFallback) (f *frame, accepted bool, err error) {
	domain := w.app.valueDomain()
	defer domain.restore(domain.enter(valueAppFrame))
	verification := w.beginVerifyRepaint()
	defer verification.close()
	defer func() {
		if !accepted {
			verification.fallback()
		}
	}()
	defer func() {
		if r := recover(); r != nil {
			if !accepted {
				w.nextGen() // panics still consume a generation
			}
			f, accepted, err = nil, true, fmt.Errorf("ui: panic while painting frame: %v", r)
		}
	}()
	p := w.presented
	rf := *p
	rf.repainted, rf.exits, rf.exiting, rf.navStacks = true, nil, nil, nil
	rf.indNodes, rf.indParts = nil, nil // painted again
	rf.delayWakeAt = time.Time{}
	rf.hasBuildStyleAnim = false
	rf.delayRepaintable = false
	rf.movingEffects = nil
	if p.paintDyn != nil && len(p.paintDyn.stateMasks) != 0 {
		rf.paintDyn = &framePaintDyn{stateMasks: p.paintDyn.stateMasks}
	} else {
		rf.paintDyn = nil
	}
	rootCtx := w.buildContextSet().root
	_ = verifyPureValue(w, "builder theme", func() *Theme { return w.app.theme })
	b := &builder{
		w: w, tree: w.tree, fonts: w.app.fonts, scale: w.scale, textScale: p.textScale, f: &rf,
		th:      p.effectiveRootTheme(w.app.theme),
		strings: verifyPureValue(w, "builder strings", func() *Strings { return w.app.resolvedStrings() }),
		ctx:     rootCtx,
		now:     verifyPureValue(w, "frame clock", w.now), motionMode: verifyPureValue(w, "motion mode", w.app.animationMode),
	}
	verifyPureValue(w, "root theme", func() *Theme { return p.effectiveRootTheme(w.app.theme) })
	stage := w.acquireMotionStage(false, false)
	defer stage.reset(false, false)
	b.motionStage = stage
	if len(p.motion) != 0 || len(p.exitGhosts()) != 0 {
		// The presented frame's table is shared: sample into a new one.
		// Its exits are still in byID, so no ghost starts.
		rf.motion, rf.motionAnimating = nil, false
		b.sampleMotion(p, false)
		b.updateGhosts(p, false)
	}
	b.paint()
	if len(b.errs) > 0 { // reported while painting (Canvas, ContentTransform contents, PaintStyle)
		w.nextGen()
		accepted = true
		return nil, true, b.errs[0]
	}
	if b.paintNeedsRebuild {
		b.rollbackRepaint(fallback)
		return nil, false, nil
	}
	rf.gen = w.gen + 1
	// Recomputed every frame: a Canvas or paint-binding animation that ended stops frames.
	rf.paintAnimating = b.paintMoving
	rf.animating = p.indicatorAnimating || rf.motionAnimating || rf.paintAnimating
	rf.repaintable = rf.animating && rf.motionRepaintable()
	rf.delayRepaintable = !rf.delayWakeAt.IsZero() && rf.motionRepaintable()
	if w.closed {
		w.nextGen()
		accepted = true
		return nil, true, nil
	}
	if err := verification.finish(&rf); err != nil {
		w.nextGen()
		accepted = true
		return nil, true, err
	}
	if w.closed {
		w.nextGen()
		accepted = true
		return nil, true, nil
	}
	w.nextGen()
	rf.gen = w.gen
	accepted = true
	b.motionStage.apply(w)
	return &rf, true, nil
}

func absDiff(a, b float32) float32 {
	if a > b {
		return a - b
	}
	return b - a
}

// renderView returns the view's element tree, calling Render only when the
// view is invalidated or new.
func (w *windowRuntime) renderView(v View, scope string, direction LayoutDirection, th *Theme) Element {
	if w.verifyValueReaders != nil {
		w.checkValueVersions(valueReaderKey{view: v, phase: valueRender})
	}
	e := w.views[v]
	if e == nil {
		e = &viewEntry{view: v, dirty: true}
		w.views[v] = e
		if tx := w.activeFrameTx(); tx != nil {
			tx.noteAddedView(e)
		}
	}
	w.seeView(e)
	prevScope := e.scope
	if e.scope != scope || e.direction != direction {
		if tx := w.activeFrameTx(); tx != nil {
			tx.saveView(e)
		}
	}
	e.scope, e.pass, e.direction = scope, w.passSeq, direction
	if e.readDirection != LayoutDirectionAutomatic && e.readDirection != direction {
		w.dirtyViewBy(e, causeDirection)
	}
	if e.readFlags&viewReadTheme != 0 && !themesEqual(e.themeSnapshot, th) {
		w.dirtyViewBy(e, causeTheme)
	}
	if e.el != nil && e.readFlags&viewReadScope != 0 && prevScope != scope {
		w.dirtyViewBy(e, causeScope)
	}
	if e.dirty || e.el == nil {
		if tx := w.activeFrameTx(); tx != nil {
			tx.saveView(e)
		}
		if w.verifying() && w.verify.repaint && e.dirty {
			panic(fmt.Sprintf("incremental verification: repaint skipped invalidated view %q", scope))
		}
		var run metricsRun
		if frameMetricsEnabled {
			run = w.metricRenderStart(e)
		}
		w.forgetKeyedUses(v, nil)
		e.dirty = false // before Render, so a Notify from Render is kept
		e.windowDeps = 0
		done := false
		defer func() {
			if !done {
				w.dirtyViewBy(e, causeRetry) // Render panicked: render again at the next frame
			}
		}()
		e.el = verifyValue(w, "Render:"+scope, func() Element {
			cx := &Cx{w: w, view: v, trackDeps: true, direction: direction, th: th, valuePhase: valueRender}
			w.beginValueReads(valueReaderKey{view: v, phase: valueRender})
			el := v.Render(cx)
			e.readDirection = LayoutDirectionAutomatic
			if cx.readDirection {
				e.readDirection = direction
			}
			e.readFlags = cx.readFlags
			e.themeSnapshot = th
			return el
		})
		if frameMetricsEnabled {
			run = run.stop()
		}
		e.rendered = w.gen
		w.resetComponentOutput(e)
		w.outputs++
		e.output = w.outputs
		w.dropViewBuild(e) // Render can run again during this generation's relayout.
		done = true
		w.renders++
		wasted := false
		if w.twins {
			wasted = w.twinView(e)
		}
		if frameMetricsEnabled {
			w.metricRenderEnd(e, run, wasted)
		}
	}
	return e.el
}

func (b *builder) errorf(format string, args ...any) {
	b.errs = append(b.errs, fmt.Errorf("ui: "+format, args...))
}

func (b *builder) build(el Element, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	if tsEl, ok := el.(*themeScopeEl); ok && tsEl.theme == nil {
		return b.buildThemeScope(tsEl, parent, owner, scope, ts, disabled)
	}
	if !b.inToolbarItem && parent != nil && parent.toolbarOverflow != 0 {
		if el == nil {
			return nil
		}
		if _, isFE := el.(forEachElement); !isFE {
			return b.buildToolbarItemNode(el, parent, owner, scope, ts, disabled)
		}
	}
	if prevCtx, pushed := b.pushElementControlSize(el, parent); pushed {
		defer b.popElementControlSize(prevCtx)
	}
	switch e := el.(type) {
	case nil:
		return nil
	case *embedEl:
		return b.buildView(e.view, parent, scope, ts, disabled)
	case *themeScopeEl:
		return b.buildThemeScope(e, parent, owner, scope, ts, disabled)
	case *AnchoredElement:
		b.noViewReuse()
		if parent != nil && !parent.isHidden() {
			b.deferLayer(deferredLayer{el: e, anchor: parent, owner: owner, scope: scope, ts: ts, disabled: disabled})
		}
		return nil
	case *DialogElement:
		b.noViewReuse()
		if canDeferLayer(parent, &e.style) { // a hidden dialog or hidden ancestor keeps it closed
			// Not disabled or form-locked with the element it is declared in: it is
			// not part of that form, and a disabled modal would trap the user.
			prevFixedTS, prevCtx := b.fixedTextScale, b.ctx
			fixedTS := ts.fixedTextScale
			if e.style.set[1]&sTextScaleFixed != 0 {
				fixedTS = e.style.textScaleFixed
			}
			b.fixedTextScale = fixedTS
			b.ctx = b.withoutFormContext()
			layerEl := e.layer(b, scope)
			b.deferLayer(deferredLayer{el: layerEl, anchor: parent, owner: owner, scope: scope, ts: ts})
			b.fixedTextScale, b.ctx = prevFixedTS, prevCtx
		}
		return nil
	case *PopoverElement:
		b.noViewReuse()
		if canDeferLayer(parent, &e.style) { // a hidden popover or hidden ancestor keeps it closed
			prevFixedTS := b.fixedTextScale
			b.fixedTextScale = ts.fixedTextScale
			layerEl := e.layer(b, parent)
			b.fixedTextScale = prevFixedTS
			b.deferLayer(deferredLayer{el: layerEl, anchor: parent, owner: owner, scope: scope, ts: ts, disabled: disabled})
		}
		return nil
	case *SheetElement:
		b.noViewReuse()
		if e.open && canDeferLayer(parent, &e.style) {
			prevFixedTS, prevCtx := b.fixedTextScale, b.ctx
			b.fixedTextScale = ts.fixedTextScale
			b.ctx = b.withoutFormContext()
			layerEl := e.layer(b, parent, ts)
			b.deferLayer(deferredLayer{el: layerEl, anchor: parent, owner: owner, scope: scope, ts: ts})
			b.fixedTextScale, b.ctx = prevFixedTS, prevCtx
		}
		return nil
	case selectLowerable:
		return b.buildSelect(e, parent, owner, scope, ts, disabled)
	case *CheckboxElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		m := b.controlMetrics(&e.style)
		var wrapBoxH float32
		if e.wrap && e.text != "" {
			wrapBoxH = m.checkboxSize
			if e.isSwitch {
				wrapBoxH = m.switchHeight
			}
		}
		lowered := e.lowerWithMetrics(b.th, m, b.formReadOnly())
		b.fixedTextScale = prevFixedTS
		n := b.buildContainerWrapped(lowered, parent, owner, scope, ts, disabled, false, wrapBoxH)
		if e.isSwitch && n != nil && len(n.children) != 0 {
			n.children[0].decoration = decorationSwitchTrack
		}
		return n
	case *TabsElement:
		return b.buildTabs(e, parent, owner, scope, ts, disabled)
	case scopedElement:
		return b.build(e.el, parent, owner, e.scope, ts, disabled)
	case *FieldElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		d := e.lowerField(b, scope)
		b.fixedTextScale = prevFixedTS
		if d != nil {
			return b.buildDiv(d, parent, owner, scope, ts, disabled)
		}
		return nil
	case *FormElement:
		return b.buildForm(e, parent, owner, scope, ts, disabled)
	case *GroupBoxElement:
		return b.buildDiv(e.lowerGroupBox(b), parent, owner, scope, ts, disabled)
	case *CardElement:
		if d := e.lowerCard(b); d != nil {
			return b.buildDiv(d, parent, owner, scope, ts, disabled)
		}
		return nil
	case *DisclosureElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		d := e.lowerDisclosure(b)
		b.fixedTextScale = prevFixedTS
		return b.buildDiv(d, parent, owner, scope, ts, disabled)
	case *SliderElement:
		return b.buildDiv(e.lowerSlider(b, scope), parent, owner, scope, ts, disabled)
	case *RangeSliderElement:
		if d := e.lowerRange(b, scope); d != nil {
			return b.buildDiv(d, parent, owner, scope, ts, disabled)
		}
		return nil
	case windowControlsEl:
		return b.buildPlacedWindowControls(e, parent, owner, ts)
	case captionIcon:
		return b.buildCaptionIcon(e, parent, owner, ts)
	case menuBarEl:
		return b.buildMenuBar(parent, owner, ts, disabled)
	case *DivElement:
		if e.id != "" && b.memoReady() {
			return b.buildMemo(e, parent, owner, scope, ts, disabled)
		}
		return b.buildDiv(e, parent, owner, scope, ts, disabled)
	case *TextElement:
		if e.sem != nil && e.sem.textBind != nil {
			return b.buildComponent(e.sem.textBind, parent, owner, scope, ts, disabled)
		}
		return b.buildText(e, parent, owner, scope, ts, disabled)
	case forEachElement:
		b.errorf("ForEach must be a direct child of a container element (such as Div)")
		return nil
	case *resolvedTextEl:
		return b.buildTextWith(e.el, e.text, parent, owner, scope, ts, disabled)
	case *resolvedFieldEl:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		n := b.buildResolvedField(e, parent, owner, scope, ts, disabled)
		b.fixedTextScale = prevFixedTS
		return n
	case boundTextField:
		if n, handled := b.buildBoundTextField(e, parent, owner, scope, ts, disabled); handled {
			return n
		}
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		lowered := e.lowerResolved(b, scope, e.initialText(), nil)
		b.fixedTextScale = prevFixedTS
		return b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	case *ImageElement:
		return b.buildImage(e, parent, owner, scope, ts, disabled)
	case *IconElement:
		return b.buildIcon(e, parent, owner, scope, ts, disabled)
	case *WebViewElement:
		b.noViewReuse()
		return b.buildWebView(e, parent, owner, scope, ts, disabled)
	case contextLowerable:
		return b.buildContextLowerable(e, parent, owner, scope, ts, disabled)
	case navStackLowerable:
		return e.buildNavigationStack(b, parent, owner, scope, ts, disabled)
	case frameLowerable:
		return b.buildFrameLowerable(e, parent, owner, scope, ts, disabled)
	case *ToolbarElement:
		return e.buildToolbar(b, parent, owner, scope, ts, disabled)
	case *ToolbarItemElement:
		if e.child == nil {
			return nil
		}
		if b.toolbarContext() != toolbarNone {
			_, isDiv := isToolbarDivider(e.child)
			if _, isBtn := e.child.(*ButtonElement); !isBtn && !isDiv && !isToolbarSpacer(e.child) {
				prevNoShrink := b.toolbarNoShrink
				b.toolbarNoShrink = true
				n := b.build(e.child, parent, owner, scope, ts, disabled)
				b.toolbarNoShrink = prevNoShrink
				return n
			}
		}
		return b.build(e.child, parent, owner, scope, ts, disabled)
	case *ButtonElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		n := b.buildDiv(e.lowerButtonMetrics(b.th, b.toolbarContext() != toolbarNone, b.controlMetrics(&e.style)), parent, owner, scope, ts, disabled)
		b.fixedTextScale = prevFixedTS
		if e.loading && (e.contentElement() != nil || e.icon == nil) && n != nil && len(n.children) != 0 {
			n.children[len(n.children)-1].decoration = decorationButtonSpinner
		}
		return n
	case *InfoBarElement:
		return b.buildDiv(e.lowerInfoBar(b.th, b.appStrings()), parent, owner, scope, ts, disabled)
	case *SegmentedElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		lowered := e.lowerSegmentedMetrics(b.th, disabled, b.formReadOnly(), b.controlMetrics(&e.style))
		b.fixedTextScale = prevFixedTS
		return b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	case lowerable:
		return b.buildDiv(e.lower(b.th), parent, owner, scope, ts, disabled)
	case radioGroupElement:
		return e.buildRadioGroup(b, parent, owner, scope, ts, disabled)
	case radioItemElement:
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		d, wrapBoxH := e.lowerRadio(b, scope)
		b.fixedTextScale = prevFixedTS
		return b.buildContainerWrapped(d, parent, owner, scope, ts, disabled, false, wrapBoxH)
	case listLowerable:
		b.noViewReuse()
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		lowered := e.lowerList(b, scope)
		b.fixedTextScale = prevFixedTS
		return b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	case tableLowerable:
		b.noViewReuse()
		prevFixedTS := b.fixedTextScale
		b.fixedTextScale = ts.fixedTextScale
		lowered := e.lowerTable(b, scope)
		b.fixedTextScale = prevFixedTS
		return b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	case skipElement:
		return b.buildSkipElement(e, parent, owner, scope, ts, disabled)
	case componentElement:
		if _, observed := e.(observedMarker); observed {
			return b.buildObservedComponent(e, parent, owner, scope, ts, disabled)
		}
		return b.buildComponent(e, parent, owner, scope, ts, disabled)
	case *failEl:
		if e.err != nil {
			b.errs = append(b.errs, e.err)
		}
		return nil
	}
	b.errorf("unknown element type %T", el)
	return nil
}

func canDeferLayer(parent *node, s *Style) bool {
	return parent != nil && !parent.isHidden() && !(s.set[0]&sDisplay != 0 && s.hidden)
}

func (b *builder) buildSelect(e selectLowerable, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	b.noViewReuse()
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	lowered, value := e.lowerSelect(b, owner, scope, ts.layoutDirection, disabled)
	b.fixedTextScale = prevFixedTS
	n := b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	if n != nil {
		n.value = value
	}
	return n
}

func (b *builder) buildContextLowerable(e contextLowerable, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	b.noViewReuse()
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	rcBefore := len(b.rangeCalendars)
	lowered := e.lowerControl(b, owner, scope, ts.layoutDirection, disabled)
	b.fixedTextScale = prevFixedTS
	rcAdded := len(b.rangeCalendars) > rcBefore
	n := b.buildDiv(lowered, parent, owner, scope, ts, disabled)
	if n != nil && rcAdded {
		b.rangeCalendars[rcBefore].node = n
		b.rangeCalendars[rcBefore].parent = parent
	}
	return n
}

func (b *builder) buildFrameLowerable(e frameLowerable, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	b.noViewReuse()
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	d, animates := e.lowerFrame(b, scope)
	b.fixedTextScale = prevFixedTS
	n := b.buildDiv(d, parent, owner, scope, ts, disabled)
	if animates && n != nil {
		b.anims = append(b.anims, n)
	}
	return n
}

func (b *builder) registerID(n *node, scope, id string) bool {
	if id == "" {
		if b.layoutAnchor != nil && n.up == b.layoutAnchor.slot {
			b.bindKey(n, b.layerKey)
		}
		return true
	}
	if strings.Contains(id, "/") {
		b.errorf("element ID %q contains '/': IDs are path segments (use a List key or ID without slashes)", id)
		return false
	}
	n.id = joinID(scope, id)
	if !n.toolbarOverflowMore {
		if tbScope, ok := b.reservedOverflowScope(n.id); ok {
			b.reservedOverflowError(n.id, tbScope)
			return false
		}
	}
	if existing, dup := b.ids[n.id]; dup {
		b.duplicateIDError(existing, n, n.id)
		return false
	}
	b.ids[n.id] = n
	return true
}

// register registers n's ID and clears any prior style watch for elements that
// do not invoke registerStyleRead.
func (b *builder) register(n *node, scope, id string) bool {
	if !b.registerID(n, scope, id) {
		return false
	}
	if n.id != "" {
		b.w.markStyleWatchPendingClear(n.id)
	}
	return true
}

// registerStyleCapable registers n's ID for elements guaranteed to invoke
// registerStyleRead before construction completes.
func (b *builder) registerStyleCapable(n *node, scope, id string) bool {
	return b.registerID(n, scope, id)
}

// buildStateFields describes the element state consumed by buildDiv before
// resolving overflow. Input handlers are stored on the node and run during
// dispatch. Scroll and size callbacks run after layout, outside this build.
// StickToBottom follows the content in placement (scrollGeometry), so it
// adds no read (ADR-096).
func (d *DivElement) buildStateFields(disabled bool) stateFields {
	if d.tf != nil || d.list != nil || d.menu != nil || d.sel != nil || d.slider != nil ||
		d.ind != nil || d.canvas != nil {
		return stateAll
	}
	var fields stateFields
	// Match resolveDivStyle: active requires both press and hover.
	if !disabled {
		if len(d.defStates.hover) != 0 || len(d.st.hover) != 0 {
			fields |= stateHover
		}
		if len(d.defStates.active) != 0 || len(d.st.active) != 0 {
			fields |= stateHover | statePress
		}
	}
	if len(d.defStates.focus) != 0 || len(d.st.focus) != 0 {
		fields |= stateFocus
	}
	if len(d.st.dragging) != 0 {
		fields |= stateDragging
	}
	if len(d.st.dragOver) != 0 {
		fields |= stateDragOver
	}
	if d.tooltip != "" {
		fields |= stateTooltip
	}
	return fields
}

type resolvedContainerStyle struct {
	st             *elemState
	style          Style
	stateMask      uint64
	readsScroll    bool
	styleReads     stateFields // state style fields left out of the build's read (watchStyle)
	hoverStyle     bool
	pressStyle     bool
	explicitHeight bool
}

// resolveContainerStyle resolves d's style. With watch, paint-level state
// styles may be left out of the build's read, for the caller to register as
// a style read once the style is final (ADR-095).
func (b *builder) resolveContainerStyle(d *DivElement, parent *node, id string, disabled, watch bool) resolvedContainerStyle {
	var st *elemState
	var readsScroll bool
	var styleReads stateFields
	var hoverStyle, pressStyle bool
	if id != "" {
		fields := d.buildStateFields(disabled)
		if !disabled {
			pressStyle = len(d.defStates.active) != 0 || len(d.st.active) != 0
			hoverStyle = pressStyle || len(d.defStates.hover) != 0 || len(d.st.hover) != 0
		}
		switch {
		case d.list == nil && (d.style.overflowX == overflowScroll || d.style.overflowY == overflowScroll):
			st = b.scrollerState(id, fields)
			readsScroll = true
		case fields == stateAll:
			st = b.state(id)
			readsScroll = true
		case watch && fields&stateStyleFields != 0 && (d.sem == nil || d.sem.paint == nil) && b.canWatchStyle():
			styleReads = fields & stateStyleFields
			st = b.readState(id, fields&^stateStyleFields)
		default:
			st = b.readState(id, fields)
		}
		if stateStyleAuditEnabled {
			b.auditDivStateStyles(d, parent, disabled, fields == stateAll)
		}
	}
	s, stateMask, explicitHeight := b.divStyleWithMaskFor(d, parent, id, disabled, st)
	return resolvedContainerStyle{
		st: st, style: s, stateMask: stateMask, readsScroll: readsScroll,
		styleReads: styleReads, hoverStyle: hoverStyle, pressStyle: pressStyle,
		explicitHeight: explicitHeight,
	}
}

func (b *builder) buildDiv(d *DivElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	return b.buildContainer(d, parent, owner, scope, ts, disabled, false, nil)
}

func (b *builder) consumeToolbarNoShrink(s *Style) {
	if !b.toolbarNoShrink {
		return
	}
	b.toolbarNoShrink = false
	if s != nil {
		applyNoShrink(s)
	}
}

func (b *builder) buildContainer(d *DivElement, parent *node, owner View, scope string, ts textStyle, disabled, imageAlternative bool, preResolved ...*resolvedContainerStyle) *node {
	return b.buildContainerWrapped(d, parent, owner, scope, ts, disabled, imageAlternative, 0, preResolved...)
}

func wrapAlignMarginTop(fonts *text.FontSystem, scale, textScale float32, ts textStyle, boxH float32) (boxTop, textTop float32) {
	if !(scale > 0) {
		scale = 1
	}
	st, opt := textOptionsWithScale(scale, textScale, ts, 0)
	_, lh := effectiveLineHeight(fonts, st, opt.LineHeight)
	diff := lh/scale - boxH
	if diff > 0 {
		return diff / 2, 0
	}
	if diff < 0 {
		return 0, -diff / 2
	}
	return 0, 0
}

func (b *builder) buildContainerWrapped(d *DivElement, parent *node, owner View, scope string, ts textStyle, disabled, imageAlternative bool, wrapBoxH float32, preResolved ...*resolvedContainerStyle) *node {
	var pre *resolvedContainerStyle
	if len(preResolved) > 0 {
		pre = preResolved[0]
	}
	noShrink := b.toolbarNoShrink
	b.toolbarNoShrink = false
	tbMeta := b.pendingToolbarMeta
	b.pendingToolbarMeta = nil
	staticOverflow := b.pendingToolbarStaticOverflow
	b.pendingToolbarStaticOverflow = nil
	isMore := b.pendingToolbarOverflowMore
	b.pendingToolbarOverflowMore = false
	if d.tf != nil || d.list != nil || d.menu != nil {
		b.noViewReuse()
	}
	// A memo's nodes keep no element (D119): memo.el is the description.
	src, inMemo := d, len(b.memos) != 0
	if inMemo {
		src = nil
	}
	var buildFlags nodeBuildFlags
	if inMemo {
		buildFlags |= nodeMemoBuilt
	}
	if d.flags&divDragIgnore != 0 {
		buildFlags |= nodeDragIgnore
	}
	n := b.newNode(nodeBuild{kind: kindDiv, owner: owner, checked: -1, sourceDiv: src, buildFlags: buildFlags, sourceImage: imageAlternative, toolbarOverflowMore: isMore}, parent)
	if !b.registerStyleCapable(n, scope, d.id) || !b.attachRef(n, d.ref, scope) {
		return nil
	}
	b.setPrivate(n, d.private)
	n.scope = scope
	if n.id != "" {
		n.scope = n.id
	}
	if tbMeta != nil {
		n.toolbarOverflow = 1
		if tbMeta.alwaysShowMore {
			n.toolbarOverflow = 2
		}
		tbMeta.tbNode = n
		tbMeta.tbSlot = b.slotOf(n)
		tbMeta.disabled = disabled || d.disabled
	}
	n.disabled = disabled || d.disabled
	if n.attrs = d.sem; n.attrs != nil {
		n.value = n.attrs.value
	}
	var res resolvedContainerStyle
	if pre != nil {
		res = *pre
	} else {
		res = b.resolveContainerStyle(d, b.f.parent(n), n.id, n.disabled, true)
	}
	if n.id != "" && !n.disabled {
		if d.flags&divHoverFullFrame != 0 {
			n.buildFlags |= nodeHoverFullFrame
		}
		if res.hoverStyle {
			n.buildFlags |= nodeHoverStyle
		}
		if res.pressStyle {
			n.buildFlags |= nodePressStyle
		}
	}
	st, s, stateMask, readsScroll := res.st, res.style, res.stateMask, res.readsScroll
	if noShrink {
		applyNoShrink(&s)
	}
	s.resolveEdges(s.layoutDirection.resolve(ts.layoutDirection), ts.layoutDirection)
	if d != nil && d.flags&divSingleLineTextControl != 0 {
		applySingleLineControlHeight(b, d, &s, ts.inherit(&s, b.th), res.explicitHeight)
	}
	n.hidden = s.hidden || (parent != nil && parent.hidden)
	if n.hasPaintBindings() {
		n.copyAttrsWithPaintStateMask(stateMask)
	}
	if n.hidden {
		b.resetStyleTransitions(st)
		b.prepareBuildStyle(n, &s, st, false)
		n.style = s
		n.ts = ts.inherit(&n.style, b.th)
	} else {
		animOpacity, moving, effectMoving, wakeAt, target, hasTarget := b.prepareBuildStyle(n, &s, st, true)
		n.style = s
		n.ts = ts.inherit(&n.style, b.th)
		if animOpacity >= 0 {
			n.fading, n.fade = true, animOpacity
		}
		if effectMoving {
			if b.f.movingEffects == nil {
				b.f.movingEffects = make(map[*node]bool)
			}
			b.f.movingEffects[n] = true
		}
		if hasTarget {
			b.noViewReuse()
			if moving {
				b.moving = append(b.moving, n)
			} else {
				b.pendingColors = append(b.pendingColors, pendingColorNode{n: n, wakeAt: wakeAt})
			}
			if b.f.colorTargets == nil {
				b.f.colorTargets = make(map[*node]Style)
			}
			b.f.colorTargets[n] = target
		}
	}
	b.registerStyleRead(n, st, res.styleReads, noShrink)
	b.trackMotion(n)
	if prevCtx, pushed := b.applyContainerControlSize(parent, &n.style); pushed {
		defer func() { b.ctx = prevCtx }()
	}

	n.onClick, n.action, n.handlers, n.onKeyDown, n.toggle = d.onClick, d.action, d.handlers, d.onKeyDown, d.toggle
	n.recordKeys = d.recordKeys
	n.onDrag, n.onDrop, n.onDragOver, n.dragData = d.onDrag, d.onDrop, d.onDragOver, d.dragData
	n.draggable, n.movesWindow = d.flags&divDragSource != 0, d.flags&divMovesWindow != 0
	if d.extDnd != nil {
		if n.draggable && d.extDnd.hasDragSource {
			b.errorf("%s cannot combine Draggable and ExternalDraggable", where(scope, d))
			return nil
		}
		n.extDnd = d.extDnd
	}
	if n.slider = d.slider; n.slider != nil {
		n.value = formatValue(n.slider.value)
	}
	n.sel, n.tooltip, n.onContextMenu = d.sel, d.tooltip, d.onContext
	n.onDoubleClick, n.expanded, n.selectRow = d.onDoubleClick, d.expanded, d.selectRow
	n.focusesRow = d.focusesRow
	n.onScroll, n.observer, n.stickBottom = d.onScroll, d.observer, d.stickBottom
	n.onMiddle, n.fillChild = d.onMiddle, d.fillChild
	n.canvas, n.onPointerMove, n.onPointerLeave, n.onWheel = d.canvas, d.onPointerMove, d.onPointerLeave, d.onWheel
	n.ind = d.ind
	if n.transform = d.transform; n.transform != (Transform{}) && !n.transform.valid() {
		b.errorf("%s has ContentTransform %+v: Scale must be > 0 and all fields finite", where(scope, d), n.transform)
		return nil
	}
	n.focusable, n.selected, n.modal, n.dialogButton = d.focusable, d.selected, d.modal, d.dialogButton
	n.presentational = d.presentational
	n.role, n.label, n.hasLabel = d.role, d.label, d.hasLabel
	if n.modal && n.role == RoleNone {
		n.role = RoleDialog
	}
	if d.checkState > 0 {
		n.checked = d.checkState - 1
	}
	// Multi-line fields scroll their text vertically (ADR-047).
	n.scrollable = d.tf != nil && d.tf.multiline || s.overflowX == overflowScroll || s.overflowY == overflowScroll
	if n.scrollable {
		if n.id == "" {
			b.errorf("scroll container %s needs an ID (use .ID(...))", where(scope, d))
			return nil
		}
		if n.transform != (Transform{}) {
			b.errorf("scroll container %s cannot have a ContentTransform (put it on an element inside)", where(scope, d))
			return nil
		}
		if n.role == RoleNone {
			n.role = RoleScrollArea
		}
		if !n.hidden {
			// Defaults or a state style can turn a Div into a scroller.
			if !readsScroll {
				b.scrollerState(n.id, 0)
			}
			// Only a starting value: place writes the current offset, also
			// into a kept build's copy (D3500).
			n.scroll = st.scroll
		}
	}
	if lvl := d.headingLevel(); lvl != 0 {
		if lvl > 6 {
			b.errorf("%s has invalid HeadingLevel (> 6); want 1..6 or <= 0 to clear", where(scope, d))
			return nil
		}
		switch n.role {
		case RoleNone:
			n.role = RoleHeading
		case RoleHeading:
		default:
			b.errorf("%s combines HeadingLevel(%d) with non-heading role %q", where(scope, d), lvl, n.role)
			return nil
		}
	}
	if (n.activatable() || n.onDrag != nil || n.onDrop != nil || n.draggable || n.extDnd != nil || n.onDoubleClick != nil || d.tf != nil ||
		n.onPointerMove != nil || n.onPointerLeave != nil || n.onWheel != nil || n.observer.active()) && n.id == "" {
		b.errorf("interactive element %s needs an ID (use .ID(...))", where(scope, d))
		return nil
	}
	if n.observer.hasVis() {
		if err := n.observer.vis.opts.validate(); err != nil {
			b.errorf("%s has invalid OnVisibilityChange options: %s", where(scope, d), err)
			return nil
		}
	}
	if !n.hidden {
		for _, h := range d.handlers {
			b.mountActionHandler(h)
		}
	}

	if d.tf != nil {
		n.kind = kindTextField
		n.tf = d.tf
		if d.tf.multiline && !n.ts.overflowWrapSet {
			n.ts.overflowWrap = OverflowWrapAnywhere
		}
		n.value = d.tf.value
		s := b.fieldScratch()
		if isSingleOwnerBoundary(s.boundaries, n.owner) {
			n.tf.boundaries = nil
		} else {
			n.tf.boundaries = s.snapshotBoundaries()
		}
		n.tf.dynamicValue = n.tf.dynamicValue || s.inDynamicLower || b.localCallbackGen != 0
		n.tf.propEpoch = b.fieldPropEpoch(n.tf.dynamicValue)
		s.fieldNodes = append(s.fieldNodes, n)
		if n.role == RoleSearchBox {
			b.layoutSearchField(n)
		} else {
			n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), b.fieldLeaf(n))
		}
		b.completionLayer(n, owner)
		b.comboLayer(n, owner)
		if !b.buildMenu(n, fieldMenu, owner) {
			return nil
		}
		if !n.hidden && n.action != nil {
			b.mountActionCall(n.action)
		}
		return n
	}

	if d.list != nil {
		n.list = d.list
		d.list.id = n.id
		b.lists = append(b.lists, n)
		content := b.buildListContent(n, st, owner, n.ts)
		n.children = []*node{content}
	} else {
		prevActiveTB := b.activeToolbar
		prevInTBItem := b.inToolbarItem
		b.activeToolbar = tbMeta
		b.inToolbarItem = false
		if wrapBoxH > 0 && len(d.children) >= 2 && n.style.alignItems == Start &&
			(n.style.direction == dirRow || n.style.direction == dirRowReverse) {
			boxTop, textTop := wrapAlignMarginTop(b.fonts, b.scale, b.effectiveTextScale(), n.ts, wrapBoxH)
			if boxTop > 0 {
				if boxDiv, ok := d.children[0].(*DivElement); ok {
					boxDiv.MarginTop(boxTop)
				}
			}
			if textTop > 0 {
				if labelText, ok := d.children[1].(*TextElement); ok {
					labelText.MarginTop(textTop)
				}
			}
		}
		hasForEach := false
		for _, c := range d.children {
			if _, ok := c.(forEachElement); ok {
				hasForEach = true
				break
			}
		}
		prevChildIndex := b.childIndex
		reservedOverflowStart := len(b.reservedOverflowIDs)
		if tbMeta != nil || len(staticOverflow) > 0 {
			if b.reservedOverflowIDs == nil {
				b.reservedOverflowIDs = b.reservedOverflowBuf[:0]
			}
			b.reservedOverflowIDs = append(b.reservedOverflowIDs, joinID(n.scope, "overflow"))
		}
		var localPrev outputScope
		hasLocal := d.flags&divLocalChildren != 0
		if hasLocal {
			localPrev = b.enterLocal(0, "local", n.scope)
		}
		if !hasForEach {
			for i, c := range d.children {
				b.childIndex = i
				if cn := b.build(c, n, owner, n.scope, n.ts, n.disabled); cn != nil {
					n.children = append(n.children, cn)
				}
			}
		} else {
			if n.id == "" && n.slot == nil {
				b.bindNew(n)
			}
			prevLogicalParent, prevLogicalIndex, prevRowPrefix := b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix
			b.slotLogicalParent = n
			for i, c := range d.children {
				b.childIndex = i
				if fe, ok := c.(forEachElement); ok {
					b.buildForEachChild(fe, n, owner, n.scope, n.ts, n.disabled, i)
				} else {
					b.slotLogicalIndex = i
					b.slotRowPrefix = ""
					if cn := b.build(c, n, owner, n.scope, n.ts, n.disabled); cn != nil {
						n.children = append(n.children, cn)
					}
				}
			}
			b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix = prevLogicalParent, prevLogicalIndex, prevRowPrefix
		}
		if hasLocal {
			b.restoreOutputScope(localPrev)
		}
		b.reservedOverflowIDs = b.reservedOverflowIDs[:reservedOverflowStart]
		b.childIndex = prevChildIndex
		b.activeToolbar = prevActiveTB
		b.inToolbarItem = prevInTBItem
		if tbMeta != nil {
			b.appendToolbarOverflowButton(n, owner, n.scope, n.ts, n.disabled, tbMeta.moreLabel)
		} else if len(staticOverflow) > 0 {
			b.appendStaticToolbarOverflowButton(n, owner, n.scope, n.ts, n.disabled, staticOverflow)
		}
	}
	if isLabelTextControlRole(n.role) {
		markLabelText(n)
	}
	if (d.preset == divPresetSectionHeader || d.preset == divPresetListSectionHeader || d.preset == divPresetMenuSectionHeader) &&
		len(n.children) > 0 && n.children[0].kind == kindText && n.children[0].id == "" {
		n.children[0].labelText = true
	}
	if n.presentational {
		if c := inputDescendant(n); c != nil {
			b.errorf("%s contains %s, which takes input; put it outside", where(scope, d), describeNode(c))
			return nil
		}
	}
	if d.menu != nil && !b.buildMenu(n, d.menu, owner) {
		return nil
	}
	if !n.hidden && n.action != nil {
		if _, barMirror := n.action.(menuBarActionCall); !barMirror {
			b.mountActionCall(n.action)
		}
	}
	if !n.isHidden() && n.id != "" && n.tooltip != "" && b.w.tooltip == n.id {
		b.noViewReuse()
		th := b.th
		body := Div().PaddingX(8).PaddingY(4).Radius(th.RadiusSmall).Background(th.Text).MaxWidth(320).
			TextColor(th.Background).TextRole(TextRoleCaption).Child(Text(n.tooltip)).
			Enter(Fade).EnterTiming(Timing{Duration: th.durationFast(), Easing: th.EasingEnter}).
			Exit(Fade).ExitTiming(Timing{Duration: th.durationFast(), Easing: th.EasingExit})
		body.attrs().exposure = semanticChildrenOnly
		tip := Anchored(body)
		tip.passThrough, tip.popup = true, true
		tip.motionID = "tooltip"
		b.deferFrameworkLayer(deferredLayer{el: tip, anchor: n, owner: owner, scope: n.scope, ts: n.ts})
	}
	kids := make([]layout.NodeID, len(n.children))
	for i, c := range n.children {
		kids[i] = c.lid
	}
	ls := toLayoutStyle(&n.style, n.ts.layoutDirection)
	if n.toolbarOverflow != 0 {
		ls.ToolbarOverflow = true
		ls.ToolbarAlwaysShowOverflow = n.toolbarOverflow == 2
	}
	n.lid = b.layoutNode(n, ls, nil, kids...)
	if n.hasPaintBindings() {
		b.slotOf(n)
	}
	return n
}

// setPrivate marks n private when its element is Private (own) or its
// parent node is private.
func (b *builder) setPrivate(n *node, own bool) {
	if p := b.f.parent(n); own || p != nil && p.private {
		n.private = true
		b.markPrivate()
	}
}

// isLabelTextControlRole reports whether role marks descendant text as its label
// rather than independent static text nodes.
func isLabelTextControlRole(role Role) bool {
	switch role {
	case RoleButton, RoleCheckbox, RoleSwitch, RoleRadio, RoleComboBox, RoleCell, RoleGridCell, RoleColumnHeader, RoleTab,
		RoleMenuItem, RoleMenuItemCheckbox, RoleMenuItemRadio:
		return true
	default:
		return false
	}
}

func markLabelText(n *node) {
	for _, c := range n.children {
		// A shared view's input includes labelText: its text is marked.
		if c.kind == kindText && !c.labelText {
			c.labelText = true
		}
		markLabelText(c)
	}
}

// inputDescendant returns a descendant of n that takes input of its own.
func inputDescendant(n *node) *node {
	for _, c := range n.children {
		if c.interactive() || c.draggable || c.onDrop != nil || c.onDragOver != nil || c.extDnd != nil ||
			c.onDoubleClick != nil || c.onContextMenu != nil || c.onMiddle != nil ||
			c.onWheel != nil || c.onPointerMove != nil || c.onPointerLeave != nil || c.onKeyDown != nil {
			return c
		}
		if d := inputDescendant(c); d != nil {
			return d
		}
	}
	return nil
}

// describeNode names a node for error messages.
func describeNode(n *node) string {
	switch {
	case n.id != "":
		return fmt.Sprintf("%q", n.id)
	case n.role != RoleNone:
		return string(n.role)
	}
	return "an element"
}

func (b *builder) buildListContent(n *node, st *elemState, owner View, ts textStyle) *node {
	b.saveOwnedScroll(n.id, st)
	spec := n.list
	if w := b.w; w.verify != nil {
		// The spec outlives the pass: capturing b or n would retain the
		// builder's shared nodes and, through them, every earlier frame.
		key, prefix := spec.key, "List key:"+n.id+":"
		spec.key = func(i int) string {
			return verifyMemoValue(w, prefix+strconv.Itoa(i), func() string { return key(i) })
		}
	}
	vp := st.viewport.Height
	if vp <= 0 {
		vp = b.w.height
	}
	// Rows inherit visibility through this synthetic parent.
	content := b.newNode(nodeBuild{kind: kindDiv, owner: owner, scope: n.scope, checked: -1, private: n.private, hidden: n.hidden}, n)
	content.ts = n.ts
	if spec.grid == nil {
		b.buildListRows(n, content, st, owner, ts, vp)
	} else {
		prevDyn := b.setDynamicLower(true)
		defer b.setDynamicLower(prevDyn)
		b.buildGridRows(n, content, st, owner, ts, vp)
	}
	kids := make([]layout.NodeID, len(content.children))
	for i, c := range content.children {
		kids[i] = c.lid
	}
	content.lid = b.layoutNode(content, toLayoutStyle(&content.style, content.ts.layoutDirection), nil, kids...)
	return content
}

func (b *builder) buildListRows(n, content *node, st *elemState, owner View, ts textStyle, vp float32) {
	prevDyn := b.setDynamicLower(true)
	defer b.setDynamicLower(prevDyn)
	spec := n.list
	fl := listFlowOf(n)
	spec.reverse = fl.reverse
	if spec.est > 0 {
		// On whole physical pixels, like measured rows, so that row
		// offsets (and the rounding of row heights) do not drift.
		spec.est = max(1, float32(math.Round(float64(spec.est*b.scale)))) / b.scale
		if st.rows == nil {
			st.rows = &rowHeights{}
		}
		spec.rows = st.rows
		spec.rows.sync(spec)
		if n.stickBottom && st.scroll.Y >= st.lastMaxY-1 && !b.ownsScroll(n.id) {
			spec.rows.anchor = rowAnchor{} // stuck to the end instead
		}
		if delta := spec.rows.keepAnchor(st, fl); delta != 0 {
			b.shiftScrollAnchor(n.id, delta)
		}
	} else if st.rows != nil {
		// Back to uniform rows (a table's wrapping turned off): keep the
		// first visible row in place.
		old := st.scroll.Y
		y := fl.scroll(st.rows.uniformOffset(fl.offset(old), spec.rowH))
		st.setScrollY(y)
		b.shiftScrollAnchor(n.id, y-old)
		st.rows = nil
	}
	// Row offsets of the viewport (see listFlow).
	f := fl.offset(st.scroll.Y)
	content.style.Height(spec.rowTop(spec.n)).Shrink(0)
	top, bottom := spec.rowAt(f), spec.rowAt(f+vp)
	spec.page = int(vp / spec.rowH)
	if spec.rows != nil {
		spec.page = bottom - top
	}
	first, last := virtualRowWindow(top, bottom, spec.n)
	if spec.multi != nil {
		spec.cursorRow = -1
	}
	isHeader := spec.isHeader
	itemIdx := 0
	optionCount := -1
	if n.role == RoleListBox {
		optionCount = spec.n
	}
	if isHeader != nil {
		totalItems, startIdx := b.syncSectionCounts(spec, min(first, spec.n))
		itemIdx = startIdx
		spec.itemCount = totalItems
		if n.role == RoleListBox {
			optionCount = totalItems
		}
	}
	cx := b.buildNodeContext(n)
	b.rowValueContext(cx)
	pinned := b.focusedCollectionRow(n, spec)
	pinnedBefore := pinned >= 0 && pinned < first && pinned < spec.n
	if pinnedBefore {
		b.buildListRow(n, content, owner, ts, fl, cx, spec, pinned, -1, optionCount, true)
	}
	for i := first; i <= last; i++ {
		setIdx := -1
		if isHeader != nil && !isHeader(i) {
			setIdx = itemIdx
			itemIdx++
		}
		b.buildListRow(n, content, owner, ts, fl, cx, spec, i, setIdx, optionCount, false)
	}
	if !pinnedBefore && pinned >= 0 && pinned > last && pinned < spec.n {
		b.buildListRow(n, content, owner, ts, fl, cx, spec, pinned, -1, optionCount, true)
	}
}

// syncSectionCounts computes total non-header items and the starting ordinal
// at beforeEnd, caching prefix counts when spec provides a popup sectionCache.
func (b *builder) syncSectionCounts(spec *listSpec, beforeEnd int) (totalItems, startIdx int) {
	if pm, ok := spec.model.(precomputedSectionModel); ok {
		if total, prefix := pm.sectionCounts(); len(prefix) == spec.n+1 {
			return total, int(prefix[beforeEnd])
		}
	}
	if spec.popup != nil && spec.popup.sectionCache != nil {
		cache := spec.popup.sectionCache
		var notifier *ModelNotifier
		if om, ok := spec.model.(observableListModel); ok {
			notifier = om.modelNotifier()
		}
		if cache.matches(spec.popup.cacheOwner, spec.n, notifier) {
			return cache.itemCount, int(cache.prefix[beforeEnd])
		}
		if cap(cache.prefix) < spec.n+1 {
			cache.prefix = make([]int32, spec.n+1)
		} else {
			cache.prefix = cache.prefix[:spec.n+1]
		}
		count := 0
		for i := range spec.n {
			cache.prefix[i] = int32(count)
			if !spec.isHeader(i) {
				count++
			}
		}
		cache.prefix[spec.n] = int32(count)
		cache.itemCount = count
		cache.n = spec.n
		cache.owner = spec.popup.cacheOwner
		cache.notifier = notifier
		if notifier != nil {
			cache.structVer = notifier.structVer
			cache.keyChangeVer = notifier.keyChangeVer
		} else {
			cache.structVer, cache.keyChangeVer = 0, 0
		}
		cache.valid = true
		return count, int(cache.prefix[beforeEnd])
	}
	for i := range spec.n {
		if !spec.isHeader(i) {
			totalItems++
			if i < beforeEnd {
				startIdx++
			}
		}
	}
	return totalItems, startIdx
}

// focusedCollectionRow returns the row index holding the window's focused
// control inside this collection, or the highlighted active row of an owned
// popup listbox, or -1 when focus is absent or elsewhere.
func (b *builder) focusedCollectionRow(n *node, spec *listSpec) int {
	focus := b.w.focus
	if focus == "" || n.id == "" {
		return -1
	}
	if activeRow, explicit := spec.activeDescendantRow(); explicit {
		if ownerID := spec.popupOwnerID(); ownerID != "" && focus == ownerID && activeRow >= 0 && activeRow < spec.n {
			return activeRow
		}
		return -1
	}
	if len(focus) <= len(n.id)+1 ||
		focus[len(n.id)] != '/' || !strings.HasPrefix(focus, n.id) {
		return -1
	}
	rest := focus[len(n.id)+1:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	if rest == "" {
		return -1
	}
	hint := -1
	if prev := b.w.presented; prev != nil {
		if row := prev.byID.get(focus[:len(n.id)+1+len(rest)]); row != nil && row.attrs != nil {
			hint = row.attrs.index
		}
	}
	return spec.indexOf(spec.keyFromRowID(rest), hint)
}

func (b *builder) buildListRow(n, content *node, owner View, ts textStyle, fl listFlow, cx *Cx, spec *listSpec, i, setIdx, optionCount int, pinned bool) {
	key := spec.key(i)
	rowID := spec.rowNodeID(i, key)
	prevScope := b.enterLocalSub(outputListRow, "list", n.id, rowID)
	defer b.restoreOutputScope(prevScope)
	el := verifyValue(b.w, "List row:"+n.id+":"+rowID, func() Element { return spec.row(cx, i) })
	header := spec.isHeader != nil && spec.isHeader(i)
	rowDisabled := !header && spec.isRowDisabled(i)
	var row *DivElement
	if header {
		row = buildListHeaderRow(rowID, i, el)
	} else {
		row = b.buildListItemRow(n, rowID, key, i, setIdx, optionCount, rowDisabled, spec, el)
	}
	if fl.reverse {
		row.Bottom(spec.rowTop(i))
	} else {
		row.Top(spec.rowTop(i))
	}
	if pinned {
		// Clip offscreen pinned row so overflowing children cannot hit-test the viewport.
		row.OverflowHidden()
	}
	if d, ok := el.(*DivElement); ok && d.id == "" {
		// Motion set on the row's element animates the row, which
		// carries the key.
		m := d.style.motionOnly()
		row.style.apply(&m)
	}
	if spec.rows == nil {
		row.Height(spec.rowH)
	}
	if rn := b.build(row, content, owner, n.scope, ts, n.disabled || rowDisabled); rn != nil {
		content.children = append(content.children, rn)
		if spec.rows != nil {
			spec.built = append(spec.built, builtRow{i: i, c: len(content.children) - 1, key: key})
		}
	}
}

func buildListHeaderRow(rowID string, i int, el Element) *DivElement {
	row := Div().ID(rowID).Column().Absolute().Left(0).Right(0).JustifyContent(Center)
	if d, ok := el.(*DivElement); ok && (d.preset == divPresetSectionHeader || d.id == "" && (d.role == RoleHeading || d.role == RoleNone && d.headingLevel() > 0)) {
		inner := *d
		if inner.preset == divPresetSectionHeader {
			inner.preset = divPresetListSectionHeader
		}
		if inner.id == "" && !inner.modal && (inner.role == RoleHeading || inner.role == RoleNone) {
			copyListHeaderSemantics(row, &inner)
		} else if inner.id != "" {
			row.Role(RoleHeading)
		}
		row.Child(&inner)
	} else {
		row.Role(RoleHeading).Child(el)
	}
	row.attrs().index = i
	return row
}

func copyListHeaderSemantics(row, inner *DivElement) {
	row.Role(RoleHeading)
	row.presentational = inner.presentational
	row.private = inner.private
	row.disabled = inner.disabled
	if inner.style.set[0]&sDisplay != 0 && inner.style.hidden {
		row.Hidden(true)
	}
	if inner.style.set[0]&sOpacity != 0 && inner.style.opacity <= 0 {
		row.Opacity(0)
	}
	if inner.sem != nil && inner.sem.exposure == semanticHidden {
		row.attrs().exposure = semanticHidden
	}
	if inner.hasLabel {
		row.Label(inner.label)
	}
	if inner.sem != nil && (inner.sem.headingLevel != 0 || inner.sem.live != semanticLiveUnset || inner.sem.liveAtomic) {
		own := inner.ownAttrs()
		dst := row.attrs()
		if own.headingLevel != 0 {
			dst.headingLevel = own.headingLevel
			own.headingLevel = 0
		}
		if own.live != semanticLiveUnset {
			dst.live = own.live
			own.live = semanticLiveUnset
		}
		if own.liveAtomic {
			dst.liveAtomic = true
			own.liveAtomic = false
		}
	}
	inner.role = RoleNone
}

func (b *builder) buildListItemRow(n *node, rowID, key string, i, setIdx, optionCount int, rowDisabled bool, spec *listSpec, el Element) *DivElement {
	rowRole := RoleRow
	if n.role == RoleListBox {
		rowRole = RoleOption
	}
	row := Div().ID(rowID).Column().Absolute().Left(0).Right(0).Role(rowRole).Child(el)
	if spec.popup != nil && spec.popup.rowLabel != nil {
		row.Label(spec.popup.rowLabel(i))
	}
	if d, ok := el.(*DivElement); ok && d.presentational {
		// Keep presentational content outside the semantic tree while letting
		// row.Label supply the option's accessible name.
		row.presentational = true
	}
	selected := i == spec.selected
	if m := spec.multi; m != nil {
		selected = m.s.Has(key)
		if key == m.s.cursor {
			spec.cursorRow, m.hint = i, i
		}
	}
	customStyle := spec.popup != nil && spec.popup.customRowStyle
	if spec.selectable || spec.selected >= 0 {
		row.Selected(selected)
		if selected && !customStyle {
			row.Background(b.th.Selection)
		}
	}
	if rowDisabled {
		row.disabled = true
	}
	a := row.attrs()
	a.row, a.index, a.selectable, a.multi = true, i, spec.selectable, spec.multi != nil
	if spec.isHeader != nil {
		if setIdx < 0 {
			setIdx = spec.itemIndex(i)
		}
		a.hasSetIndex, a.setIndex = true, setIdx
	}
	if optionCount >= 0 {
		a.hasSetCount, a.setCount = true, optionCount
	}
	if spec.selectable || spec.activate != nil || spec.tree != nil && spec.tree.expand != nil {
		a.collection = spec // an inert row can be shared across frames
	}
	if t := spec.tree; t != nil {
		applyTreeRowSemantics(row, a, t, i)
	}
	if rowDisabled {
		return row
	}
	if spec.selectable || spec.activate != nil {
		if spec.selectable {
			highlighted := customStyle && spec.popup.hasActiveRow && i == spec.popup.activeRow
			if highlighted {
				row.Background(b.th.SurfaceHover)
			} else if customStyle || !selected {
				hoverBg := b.th.SurfaceHover
				row.HoverStyle(func(s *Style) { s.Background(hoverBg) })
			}
		}
		row.selectRow = spec.selectable
		row.OnClick(func(cx *Cx) {
			if !spec.popupMode {
				cx.Focus(spec.id)
			}
			s := spec.liveInput()
			at := s.indexOf(key, i)
			if !s.isSelectableRow(at) {
				return
			}
			if s.popup != nil && s.popup.onSelect != nil {
				s.commitRowSelect(cx, at, true)
				return
			}
			s.click(cx, at)
		})
	}
	attachListRowDoubleClick(row, spec, key, i)
	return row
}

func (b *builder) buildText(e *TextElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	return b.buildTextWith(e, e.text, parent, owner, scope, ts, disabled)
}

func (b *builder) buildTextWith(e *TextElement, text string, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	n := b.newNode(nodeBuild{kind: kindText, owner: owner, checked: -1, text: text, spans: e.spans, disabled: disabled}, parent)
	if !b.registerStyleCapable(n, scope, e.id) || !b.attachRef(n, e.ref, scope) {
		return nil
	}
	b.setPrivate(n, e.private)
	hasStyles := n.id != "" && !noStateStyles(&e.st)
	if e.hasClick() && !e.selectable {
		b.errorf("clickable text %q under %q needs .Selectable()", text, scope)
		return nil
	}
	if e.selectable {
		if n.id == "" {
			b.errorf("selectable text %q under %q needs an ID (use .ID(...))", text, scope)
			return nil
		}
		n.selectable, n.focusable = true, true
	}
	if e.sem != nil {
		if e.hasClick() || hasStyles {
			c := *e.sem
			c.textSource = e
			c.textBind = nil
			n.attrs = &c
		} else if e.sem.textBind != nil {
			if hasNonTextBindSem(e.sem) {
				c := *e.sem
				c.textBind = nil
				n.attrs = &c
			}
		} else {
			n.attrs = e.sem
		}
	} else if e.hasClick() || hasStyles {
		n.attrs = &semAttrs{textSource: e}
	}
	n.style = e.style
	var st *elemState
	var stateMask uint64
	var styleReads stateFields
	if hasStyles {
		fields := textStyleFields(e, n.disabled)
		if n.id != "" && !n.disabled {
			if fields&stateHover != 0 {
				n.buildFlags |= nodeHoverStyle
			}
			if fields&statePress != 0 {
				n.buildFlags |= nodePressStyle
			}
		}
		if n.id != "" && fields&stateStyleFields != 0 && (e.sem == nil || e.sem.paint == nil) && b.canWatchStyle() {
			styleReads = fields & stateStyleFields
			fields &^= stateStyleFields
		}
		st = b.readState(n.id, fields)
		n.style, stateMask = b.resolveTextStyleWithMask(e, n, st)
		if stateStyleAuditEnabled && n.id != "" {
			b.auditTextStateStyles(e, n.disabled)
		}
	} else if n.selectable {
		st = b.readState(n.id, 0)
		e.setDefaultTextCursor(&n.style)
	}
	if e.menu == nil && st != nil && st.menu != nil && (!st.menu.builtinText || !st.menu.open) {
		if st.menu.open {
			b.closeBuiltMenu(st.menu, joinID(n.id, "menu"))
		} else if st.menu.builtinText {
			b.w.untrackBuiltinTextMenu(n.id)
		}
		st.menu = nil
	}
	if n.hasPaintBindings() && stateMask != 0 {
		n.copyAttrsWithPaintStateMask(stateMask)
	}
	n.hidden = n.style.hidden || (parent != nil && parent.hidden)
	n.ts = ts.inherit(&n.style, b.th)
	noShrink := b.toolbarNoShrink
	b.consumeToolbarNoShrink(&n.style)
	n.style.resolveEdges(n.ts.layoutDirection, ts.layoutDirection)
	b.prepareBuildStyle(n, &n.style, st, false)
	n.role, n.label, n.hasLabel = e.role, e.label, e.hasLabel
	if n.id != "" {
		b.registerStyleRead(n, st, styleReads, noShrink)
	}
	b.trackMotion(n)
	if !b.buildLinks(n, e.spans) {
		return nil
	}
	n.lid = b.layoutNode(n, toLayoutStyle(&n.style, n.ts.layoutDirection), b.textLeaf(n))
	if n.hasPaintBindings() {
		b.slotOf(n)
	}
	if e.menu != nil {
		b.buildTextMenu(n, e.menu)
	}
	return n
}

func (b *builder) effectiveTextScale() float32 {
	if b != nil && b.textScale > 0 {
		return b.textScale
	}
	if b != nil && b.w != nil && b.w.app != nil {
		return b.w.app.effectiveLayoutTextScale()
	}
	return defaultTextScale
}

func (b *builder) scaledFontSize(ts textStyle) float32 {
	return ts.size * b.scale * ts.effectiveScale(b.effectiveTextScale())
}

func (b *builder) controlTextScale(s *Style) float32 {
	fixed := false
	if b != nil {
		fixed = b.fixedTextScale
	}
	if s != nil && s.set[1]&sTextScaleFixed != 0 {
		fixed = s.textScaleFixed
	}
	if fixed {
		return 1
	}
	return b.effectiveTextScale()
}

func (b *builder) controlHeightScale(s *Style) float32 {
	return max(1, b.controlTextScale(s))
}

// textOptions converts a node's text style into text package parameters for
// a logical maximum width (<= 0: unbounded).
func (b *builder) textOptions(ts textStyle, maxW float32) (text.Style, text.LayoutOptions) {
	return textOptionsWithScale(b.scale, b.effectiveTextScale(), ts, maxW)
}

func textOptions(scale float32, ts textStyle, maxW float32) (text.Style, text.LayoutOptions) {
	return textOptionsWithScale(scale, 1, ts, maxW)
}

func textOptionsWithScale(scale, textScale float32, ts textStyle, maxW float32) (text.Style, text.LayoutOptions) {
	return textOptionsForWithScale(scale, textScale, ts, maxW, false)
}

func textOptionsFor(scale float32, ts textStyle, maxW float32, minContent bool) (text.Style, text.LayoutOptions) {
	return textOptionsForWithScale(scale, 1, ts, maxW, minContent)
}

func textOptionsForWithScale(scale, textScale float32, ts textStyle, maxW float32, minContent bool) (text.Style, text.LayoutOptions) {
	effScale := ts.effectiveScale(textScale)
	st := text.Style{Size: ts.size * scale * effScale, Weight: text.Weight(ts.weight), Scale: scale, Lang: ts.lang.String(),
		Family: ts.family.String(), FallbackRightToLeft: ts.layoutDirection == LayoutDirectionRightToLeft}
	breakWords := ts.overflowWrap != OverflowWrapNormal
	if minContent && ts.overflowWrap == OverflowWrapBreakWord {
		breakWords = false
	}
	opt := text.LayoutOptions{Wrap: !ts.truncate, BreakWords: breakWords}
	if maxW > 0 {
		opt.MaxWidth = maxW * scale
	}
	if ts.truncate {
		opt.MaxLines, opt.Ellipsis = 1, true
	} else if ts.maxLines > 0 && !minContent {
		// The min-content width comes from the whole content (ADR-059 §4.5).
		opt.MaxLines, opt.Ellipsis = ts.maxLines, true
	}
	if ts.lineHeight > 0 {
		opt.LineHeight = ts.lineHeight * ts.size * scale * effScale
	}
	return st, opt
}

func nan(v float32) bool { return v != v }

// textLeaf measures and reports baselines for a text node using only immutable
// build data so a layout slot kept across frames never retains a builder or node.
type textLeaf struct {
	fonts     *text.FontSystem
	runs      *[]text.Run
	n         *nodeBuild
	scale     float32
	textScale float32
}

func (b *builder) textLeaf(n *node) layout.Leaf {
	l := &textLeaf{fonts: b.fonts, n: n.nodeBuild, scale: b.scale, textScale: b.effectiveTextScale()}
	if len(n.spans) > 0 {
		runs := richRunsWithScale(n.spans, n.ts, l.scale, l.textScale)
		l.runs = &runs
	}
	return l
}

func (l *textLeaf) paragraph(st text.Style, opt text.LayoutOptions) *text.Paragraph {
	if l.runs != nil {
		return l.fonts.LayoutRuns(l.n.text, *l.runs, st, opt)
	}
	return l.fonts.Layout(l.n.text, st, opt)
}

func (l *textLeaf) Sizing() layout.LeafSizing {
	return layout.LeafSizingHeightForWidth
}

func (l *textLeaf) Measure(known layout.Size[float32], avail layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	var maxW float32
	minContent := false
	switch {
	case !nan(known.Width):
		maxW = max(known.Width, 1/l.scale)
	case avail.Width.Kind == layout.AvailableDefinite:
		maxW = max(avail.Width.Value, 1/l.scale)
	case avail.Width.Kind == layout.AvailableMinContent:
		// Measure the widest word or grapheme, or the truncation mark.
		maxW = 1 / l.scale
		minContent = true
	}
	st, opt := textOptionsForWithScale(l.scale, l.textScale, l.n.ts, maxW, minContent)
	p := l.paragraph(st, opt)
	w, h := textBoxSize(p, opt, l.scale)
	if minContent && l.n.ts.maxLines > 0 && !l.n.ts.truncate {
		// The height at that width still honors MaxLines.
		st, opt = textOptionsWithScale(l.scale, l.textScale, l.n.ts, w)
		_, h = textBoxSize(l.paragraph(st, opt), opt, l.scale)
	}
	if !nan(known.Width) {
		w = known.Width
	}
	if !nan(known.Height) {
		h = known.Height
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func (l *textLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	if l.runs != nil {
		st, opt := textOptionsWithScale(l.scale, l.textScale, l.n.ts, max(content.Width, 1/l.scale))
		p := l.paragraph(st, opt)
		return layout.LeafBaselines{First: p.Baseline / l.scale, HasFirst: true}
	}
	st, opt := textOptionsWithScale(l.scale, l.textScale, l.n.ts, 0)
	return layout.LeafBaselines{First: strutBaseline(l.fonts, l.scale, st, opt.LineHeight), HasFirst: true}
}

func effectiveLineHeight(fonts *text.FontSystem, st text.Style, lineHeight float32) (text.Metrics, float32) {
	m := fonts.Metrics(st)
	lh := m.LineHeight
	if lineHeight > 0 && !math.IsInf(float64(lineHeight), 0) {
		lh = lineHeight
	}
	return m, lh
}

func strutBaselineFromMetrics(m text.Metrics, lineHeight, scale float32) float32 {
	if !(scale > 0) {
		scale = 1
	}
	return ((lineHeight-(m.Ascent+m.Descent))/2 + m.Ascent) / scale
}

func strutBaseline(fonts *text.FontSystem, scale float32, st text.Style, lineHeight float32) float32 {
	m, lh := effectiveLineHeight(fonts, st, lineHeight)
	return strutBaselineFromMetrics(m, lh, scale)
}

// textBoxSize is the logical size a text node needs for paragraph p laid
// out with opt.
func textBoxSize(p *text.Paragraph, opt text.LayoutOptions, scale float32) (w, h float32) {
	// Round up to whole physical pixels plus one pixel of slack so that
	// pixel snapping of the final layout can never make the box narrower
	// than the measured text (which would re-wrap or truncate it).
	pw := float32(math.Ceil(float64(p.Width))) + 1
	if opt.MaxWidth > 0 && pw > opt.MaxWidth {
		pw = max(p.Width, opt.MaxWidth)
	}
	w = pw / scale
	if w*scale < p.Width {
		w = math.Nextafter32(w, float32(math.Inf(1)))
	}
	return w, p.Height / scale
}

type fieldLeaf struct {
	fonts            *text.FontSystem
	ts               textStyle
	multiline        bool
	rows             int
	editor           *editorRowMeasurement
	scale, textScale float32
}

// Revalidation can replay the visible frame's measurements before an
// ancestor's hidden layout runs. Gate both the leaf and its signature.
func (n *node) needsEditorRowMeasurement() bool {
	tf := n.tf
	return !n.hidden && tf.multiline && tf.maxRows > max(1, tf.rows) && n.style.height.kind != lenPx
}

func (b *builder) fieldLeaf(n *node) layout.Leaf {
	l := &fieldLeaf{fonts: b.fonts, ts: n.ts, multiline: n.tf.multiline, rows: n.tf.rows, scale: b.scale, textScale: b.effectiveTextScale()}
	if n.needsEditorRowMeasurement() {
		ed := &editorRowMeasurement{value: b.w.resolvedFieldText(n), maxRows: n.tf.maxRows}
		if ed.value != "" {
			ed.cache, ed.edit = b.areaLayoutCache(n), b.areaEdit(n)
			if n.tf.editor != nil && n.tf.editor.decorations != nil {
				w, id, fn := b.w, n.id, n.tf.editor.decorations
				ed.decorations = func(value string) []Decoration {
					return w.decorationsFor(id, value, fn)
				}
			}
		}
		l.editor = ed
	}
	return l
}

func (l *fieldLeaf) Sizing() layout.LeafSizing {
	if l.editor != nil {
		return layout.LeafSizingGeneral
	}
	return layout.LeafSizingConstant
}

// applySingleLineControlHeight lifts a single-line control's definite default
// height when its resolved typography and vertical chrome exceed ControlHeight
// and neither the caller nor active state styles specified a height.
func applySingleLineControlHeight(b *builder, d *DivElement, s *Style, ts textStyle, explicitHeight bool) {
	if b == nil || b.fonts == nil || d == nil || d.flags&divSingleLineTextControl == 0 || explicitHeight || s.height.kind != lenPx {
		return
	}
	scale := b.scale
	if !(scale > 0) {
		scale = 1
	}
	st, opt := textOptionsWithScale(scale, b.effectiveTextScale(), ts, 0)
	lineH := b.fonts.Metrics(st).LineHeight
	if !(d.tf != nil && !d.tf.multiline || d.flags&divSingleLineInnerBorder != 0) {
		_, effLH := effectiveLineHeight(b.fonts, st, opt.LineHeight)
		lineH = max(lineH, effLH)
	}
	chrome := s.padding[0] + s.padding[2] + s.borderW[0] + s.borderW[2]
	if d.flags&divSingleLineInnerBorder != 0 {
		chrome += 2
	}
	needed := float32(math.Ceil(float64(lineH+chrome*scale))) / scale
	if needed > s.height.v {
		s.height.v = needed
	}
}

func (l *fieldLeaf) Measure(known layout.Size[float32], avail layout.Size[layout.AvailableSpace]) layout.Size[float32] {
	st, opt := textOptionsWithScale(l.scale, l.textScale, l.ts, 0)
	var w, h float32
	if l.multiline {
		_, lh := effectiveLineHeight(l.fonts, st, opt.LineHeight)
		w = 240
		rows := max(1, l.rows)
		if l.editor != nil && nan(known.Height) {
			rows = l.editorRows(rows, known, avail, w)
		}
		h = float32(rows) * lh / l.scale
	} else {
		w, h = 160, l.fonts.Metrics(st).LineHeight/l.scale
	}
	if !nan(known.Width) {
		w = known.Width
	}
	if !nan(known.Height) {
		h = known.Height
	}
	return layout.Size[float32]{Width: w, Height: h}
}

func (l *fieldLeaf) Baselines(content layout.Size[float32]) layout.LeafBaselines {
	ts := l.ts
	if !l.multiline {
		// Single-line fields ignore lineHeight in fieldLayout and center the
		// single line box vertically inside the content box.
		ts.lineHeight = 0
		st, _ := textOptionsWithScale(l.scale, l.textScale, ts, 0)
		m := l.fonts.Metrics(st)
		first := (content.Height-m.LineHeight/l.scale)/2 + strutBaselineFromMetrics(m, m.LineHeight, l.scale)
		return layout.LeafBaselines{First: first, HasFirst: true}
	}
	// Multi-line TextArea and Editor paint top-aligned via areaLayout; their
	// static layout baseline is the first line, unscrolled.
	st, opt := textOptionsWithScale(l.scale, l.textScale, ts, 0)
	return layout.LeafBaselines{First: strutBaseline(l.fonts, l.scale, st, opt.LineHeight), HasFirst: true}
}

// editorRows returns how many lines (between lo and hi) an Editor that grows
// with its content shows at its measured width (fallback when unknown).
func (l *fieldLeaf) editorRows(lo int, known layout.Size[float32], avail layout.Size[layout.AvailableSpace], fallback float32) int {
	width := fallback
	switch {
	case !nan(known.Width):
		width = known.Width
	case avail.Width.Kind == layout.AvailableDefinite:
		width = avail.Width.Value
	}
	if l.editor.value == "" {
		return lo
	}
	return max(lo, min(l.editor.maxRows, l.areaEditorRows(width)))
}

// place computes window-space geometry from layout results: n is laid
// out from origin at zoom, the scale of its ancestors' ContentTransforms.
func (b *builder) place(n *node, origin Point, zoom float32, clip Rect) {
	b.placeNode(n, origin, zoom, clip, false)
}

func (b *builder) placeNode(n *node, origin Point, zoom float32, clip Rect, collapsed bool) {
	b.placeNodeWithPin(n, origin, zoom, clip, collapsed, nil)
}

func (b *builder) placeNodeWithPin(n *node, origin Point, zoom float32, clip Rect, collapsed bool, pinCtx *tablePinContext) {
	if frameMetricsEnabled {
		b.w.metricCount(metricPlaced, 1)
	}
	collapsed = collapsed || b.tree.Collapsed(n.lid)
	n.collapsed = collapsed
	hidden := n.isHidden()
	l := b.tree.Layout(n.lid)
	var oldSize Size
	if n.para != nil {
		oldSize = n.localSize(b.scale)
	}
	n.bounds, n.zoom = placedBounds(origin, zoom, l), zoom
	n.clip = clip
	childClip := n.childClip(clip)
	if n.scrollable && hidden {
		n.contentSize, n.scrollMax, n.scrollMin, n.scroll = Size{}, Point{}, Point{}, Point{}
		if n.style.overflowX == overflowScroll {
			// Hidden boxes have no layout, but their offset outlives this frame.
			if st := b.state(n.id); st.scroll.X != 0 && b.resetHorizontalScroll(n) {
				b.w.saveScroll(n.id, st)
				st.setScrollX(0)
			}
		}
	}
	if n.scrollable && !hidden {
		st := b.state(n.id)
		b.saveOwnedScroll(n.id, st)
		built := st.scroll.Y
		scrollIn, lastMaxY := st.scroll, st.lastMaxY
		navRestore := false
		if want, ok := b.f.navScrollRestore(n.id); ok && !b.ownsScroll(n.id) {
			scrollIn, lastMaxY = want.scroll, want.lastMaxY
			navRestore = true
		}
		g := b.scrollGeometry(n, l, scrollIn, lastMaxY)
		if navRestore {
			b.w.saveScroll(n.id, st)
		}
		n.contentSize, n.scrollMax, n.scrollMin = g.content, g.max, g.min
		if st.scroll.X != 0 && b.resetHorizontalScroll(n) {
			b.w.saveScroll(n.id, st)
		}
		st.setLastMaxY(g.max.Y)
		st.setScroll(g.scroll)
		if n.list != nil && absDiff(built, st.scroll.Y) > 0.5 {
			b.relayout = true // rows were built for the unclamped offset
		}
		n.scroll = st.scroll
		if n.list == nil {
			st.setViewport(n.viewport(b.scale))
		}
	}
	if !collapsed && n.observer.hasSize() {
		b.f.sizeWatch = append(b.f.sizeWatch, n)
	}
	if n.kind == kindText {
		wrapW := b.textWrapWidth(n)
		// A copied shared node keeps its paragraph only while both its
		// rounded size and exact wrap width hold.
		if n.para != nil && (n.localSize(b.scale) != oldSize || (!hidden && wrapW != n.paraWrapW)) {
			n.para = nil
		}
		// Summaries bound the painted glyphs (ownInk).
		if n.para == nil && !hidden {
			b.setNodeParagraph(n, wrapW)
		}
		// Link children are not in the layout tree: they cover their text.
		if len(n.children) > 0 {
			b.placeLinks(n, childClip, hidden)
		}
		return
	}
	co, cz := n.childOrigin(b.scale)
	childPin := b.enterTablePinContext(n, pinCtx)
	if b.placeTablePinRow(n, co, cz, childClip, collapsed, childPin) {
		return
	}
	if !n.plainScroller() || !b.keepChildren(n, co, cz, childPin) {
		b.placeChildren(n, co, cz, childClip, collapsed, childPin)
	}
}

// scrollGeometry is a scroll container's placement for its layout l and its
// state's offset and last bottom.
type scrollGeometry struct {
	content          Size
	max, min, scroll Point
}

func (b *builder) scrollGeometry(n *node, l layout.Layout, scroll Point, lastMaxY float32) scrollGeometry {
	g := scrollGeometry{content: Size{l.ContentSize.Width, l.ContentSize.Height}}
	if n.multilineField() {
		// Its text is its content: a multi-line field scrolls it vertically
		// in its padding box (ADR-047).
		g.content.Height = b.areaContentHeight(n)
		g.max.Y = max(0, g.content.Height-n.viewport(b.scale).Height)
		g.scroll.Y = clampf(scroll.Y, 0, g.max.Y)
		return g
	}
	// Layout measures inline overflow from the logical start, while public
	// offsets and child locations use the physical window axes.
	horizontal := n.style.overflowX == overflowScroll
	rtl := n.ts.layoutDirection == LayoutDirectionRightToLeft
	if horizontal {
		if rtl {
			g.min.X, g.max.X = -l.ScrollWidth(), -l.OverflowInlineStart
		} else {
			g.min.X, g.max.X = l.OverflowInlineStart, l.ScrollWidth()
		}
		if scroll.X != 0 && b.resetHorizontalScroll(n) {
			scroll.X = 0
		}
	}
	if n.style.overflowY == overflowScroll {
		g.max.Y = l.ScrollHeight()
	}
	reverseY := n.style.overflowY == overflowScroll && n.style.direction == dirColumnReverse
	if horizontal || reverseY {
		if old := b.keptOverflow(n); old != nil {
			g.min, g.max = old.scrollMin, old.scrollMax
		} else {
			for _, c := range n.children {
				if c.hidden || b.tree.Collapsed(c.lid) {
					continue
				}
				cl := b.tree.Layout(c.lid)
				// Reverse rows and absolute children can also overflow before
				// the logical origin, outside the kernel's forward extent.
				if horizontal {
					padding := l.Padding
					if c.style.absolute {
						// Absolute insets already use the padding box.
						padding.Left, padding.Right = 0, 0
					}
					if rtl {
						right := cl.Location.X + cl.Size.Width + cl.Margin.Right
						g.max.X = max(g.max.X, right-l.Size.Width+l.Border.Right+padding.Right)
					} else {
						g.min.X = min(g.min.X, cl.Location.X-cl.Margin.Left-l.Border.Left-padding.Left)
					}
				}
				if reverseY {
					g.min.Y = min(g.min.Y, cl.Location.Y-cl.Margin.Top-l.Border.Top-l.Padding.Top)
				}
			}
		}
	}
	if n.stickBottom && !b.ownsScroll(n.id) && scroll.Y >= lastMaxY-1 {
		// Still at the old bottom (nothing scrolled it up since):
		// follow the content as it grows.
		scroll.Y = g.max.Y
	}
	g.scroll = Point{clampf(scroll.X, g.min.X, g.max.X), clampf(scroll.Y, g.min.Y, g.max.Y)}
	return g
}

func clampf(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

var _ = math.Inf

// where describes an element for error messages: its role or label and the
// ID scope it appears in.
func where(scope string, d *DivElement) string {
	what := "Div"
	switch {
	case d.role != RoleNone && d.label != "":
		what = fmt.Sprintf("%s %q", d.role, d.label)
	case d.role != RoleNone:
		what = string(d.role)
	case d.label != "":
		what = fmt.Sprintf("%q", d.label)
	}
	if scope == "" {
		return what + " at the root"
	}
	return fmt.Sprintf("%s under %q", what, scope)
}

// noElement describes a missing element ID, suggesting IDs with the same
// last segment: IDs are scoped by every named ancestor, which is easy to
// get wrong.
func (f *frame) noElement(id string) string {
	msg := fmt.Sprintf("no element %q", id)
	last := id[strings.LastIndexByte(id, '/')+1:]
	if last == "" {
		return msg
	}
	var near []string
	f.byID.each(func(full string, n *node) {
		if !n.isHidden() && (full == last || strings.HasSuffix(full, "/"+last)) {
			near = append(near, full)
		}
	})
	if len(near) == 0 {
		return msg
	}
	sort.Strings(near)
	if len(near) > 3 {
		near = near[:3]
	}
	for i, s := range near {
		near[i] = strconv.Quote(s)
	}
	return msg + " (did you mean " + strings.Join(near, " or ") + "?)"
}
