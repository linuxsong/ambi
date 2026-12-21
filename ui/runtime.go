package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/platform"
)

type viewWindowDeps uint8

const (
	viewDepWindowSize viewWindowDeps = 1 << iota
	viewDepWindowScale
	viewDepTitleBarArea
	viewDepMenuBar
)

type viewEntry struct {
	viewMetrics // empty without ambi_metrics; not last, so it takes no space
	view        View
	build       *viewBuildCache
	el          Element
	seen        uint64
	scope       string // ID scope the view is embedded under ("" for the root)
	// readDirection is the inherited direction read by Render, or Automatic.
	readDirection LayoutDirection
	direction     LayoutDirection // inherited direction of the last build that reached Render
	// windowDeps tracks window-level inputs read by Render/Build for the
	// current output (cleared before Render, replayed by skipped Memo/Observed).
	windowDeps viewWindowDeps
	dirty      bool
	committed  bool
	// calendarReading deduplicates pending today reads within one build pass.
	calendarReading bool
	readTheme       bool // true when Render read Cx.Theme
	themeSnapshot   *Theme

	pass     uint64 // build pass that last reached the view
	rendered uint64 // generation of the last Render
	// output identifies el among the window's Render outputs (see
	// elemMemo.output); unlike rendered it differs when Render runs again
	// in the same generation.
	output uint64
	comps  map[Element]builtComponent // Build results of its components (component.go)
	nodes  nodeHint                   // nodes allocated by the view's last build
}

// scrollRequest reveals an element in the next presented frame. Transient
// UI can disappear between the input that requests the scroll and that frame.
type scrollRequest struct {
	id           string
	allowMissing bool
}

// windowRuntime is the single frame authority of one window. All methods run
// on the UI thread.
type windowRuntime struct {
	metricsState
	app    *App
	handle *Window
	id     string
	title  string
	root   View

	values             windowValues
	verifyValueReaders *windowValues // working subscriptions, read-only in the full oracle
	views              map[View]*viewEntry
	states             map[string]*elemState
	tree               *layout.Tree
	layerTree          *layout.Tree

	verify                               *verifyPass
	verifyIncremental                    bool
	verifyNotify                         bool                    // AMBI_VERIFY_NOTIFY (verify_notify.go)
	debugLayout                          debugLayoutFlags        // AMBI_DEBUG_LAYOUT (debug_layout.go)
	twins                                bool                    // Render and Build outputs get twins: verifyNotify or AMBI_PROFILE_WASTED
	rechecking                           bool                    // runtime mutations are suppressed (verify_notify.go)
	recheckingDerivedReuse               bool                    // report stale derived caches during the Notify audit
	direction                            LayoutDirection         // window-level layout direction
	restyleOff                           bool                    // invalidate style readers instead of restyling
	building                             bool                    // a frame is being built
	reruns                               uint64                  // Render and Build runs again so far
	rerunning                            atomic.Uint64           // the one in progress, 0 for none: read by Handle on any goroutine
	notifyTwins                          map[any]notifyTwin      // second outputs, never built (verify_notify.go)
	notifyReported                       map[any]uint64          // reported differences: view entry or component -> view output
	notifyUnstable                       map[string]bool         // reported non-idempotent views and components
	compTwins                            map[compSlot]Element    // AMBI_PROFILE_WASTED: the last twin built at each place
	compOrders                           map[compOrder]int       // components built so far per output, scope and type
	slots                                map[layoutKey]*nodeSlot // see nodeSlot
	changed                              []*nodeSlot             // slots with a version bound by the uncommitted frame
	fresh                                []*nodeSlot             // slots created since the last commit
	dropBuf                              []*node                 // the presented nodes an inherited frame dropped (see frame.inherited)
	committedPass                        uint64                  // final build pass of the last committed frame
	layoutEnv                            layoutEnvironment
	layoutStale                          bool // a failed build may have left the layout trees inconsistent
	repaintBlocked                       bool // committed view/component holds un-reconciled dirty state after failed build
	needsFrame                           bool
	republishAX                          bool // the platform discarded its published tree
	paintOnly                            bool // all pending invalidations are audited pointer state writes
	layoutVersion                        uint64
	frameNodes                           nodeHint // nodes allocated outside views last pass
	reusedViews, rebuiltViews, keptViews int
	componentPaths, componentFallbacks   int
	pathViews                            int               // reused views rebuilt by paths (rebuildPath)
	restyledReaders, keptReaders         int               // style readers resolved again in reused builds, kept through repaints (ADR-095)
	reusedElems                          int               // subtrees reused through element memos
	keptGroups                           int               // plain scroll containers whose children kept their placement (keepChildren)
	memoDeps                             []stateRead       // builder.memoDeps buffer kept between frames
	memoInner                            []*elemMemo       // builder.memoInner buffer kept between frames
	radioScratch                         radioBuildScratch // kept between frames for RadioGroup build buffers
	fieldScratch                         fieldBuildScratch // kept between frames for text field boundary/reconciliation buffers
	outputs                              uint64            // Render outputs so far (viewEntry.output)
	sem                                  semBuilder        // kept between frames for its buffers
	anonymousWarnings                    *anonymousWarnings

	gen                                       uint64 // last consumed generation; never reused
	live                                      liveLedger
	componentSites                            map[componentSite]*componentSite // only repeated pointers with different Build contexts
	managedComponents                         map[*viewEntry]map[Element]bool
	componentChildren                         map[*viewEntry]map[uint64]map[Element]struct{}
	retiredChildren                           []componentChildren
	dynamicComponents                         map[*viewBuildCache]map[componentUse]struct{}
	newDynamicBuilds                          []*viewBuildCache
	componentCacheVisits, componentLifeVisits int
	newComponents                             []componentUse            // entries created since the last commit
	layerComponents                           map[componentUse]struct{} // outside the main build hierarchy
	skipSlots                                 map[skipSlotKey]*skipSlot
	stagedSkips                               []*skipSlot
	forEaches                                 map[forEachSlotKey]*forEachSlot
	stagedForEaches                           []*forEachSlot
	activeBuilder                             *builder
	interPass                                 *interPassRecord
	interPassScratch                          *interPassRecord
	deferredErrs                              []error
	keyedUses                                 map[keyedOwner]map[keyedKey]struct{}
	retiredKeys                               []keyedKey
	sizeReports                               []*node // OnSizeChange elements of a pass ended to report their sizes (buildFrame)
	areaIDs                                   []string
	decoIDs                                   []string
	presented                                 *frame // latest logical commit
	mountedActions                            map[string]windowAction
	calendar                                  *windowCalendar
	semRev                                    uint64
	compTx                                    *compCommitState
	compTxScratch                             *compCommitState
	frameTx                                   *frameTx
	frameTxScratch                            *frameTx
	activeStyleWatches                        []*elemState
	motionStageScratch                        *motionStage
	paintIDs                                  map[string]bool
	paintStyles                               map[string]preparedPaintStyle // callback results retained through a fallback
	verifyPaintFallback                       map[string][]verifyCall
	// Style reads (ADR-095): changes to IDs whose state styles do not feed
	// their builds, by change sequence; styleFrameSeq is the last sequence
	// the frame being built classified, into restyle. restyleOff makes the
	// frame invalidate style readers' builds instead.
	styleDirty              map[string]uint64
	styleSeq, styleFrameSeq uint64
	restyle                 map[string]restyleEntry
	dropStyleWatch          string // tests: an ID whose style read is never registered
	renders                 int
	layouts                 int    // layout computations (tests and benchmarks)
	passSeq                 uint64 // build passes, counted across frames

	keyed map[keyedKey]*keyedEntry // see KeyedState

	focus        string
	focusBefore  string            // the focus before its latest change (see commitModalFocus)
	focusWant    string            // requested focus blocked by the presented modal; retried at commit
	toolbarFocus map[string]string // last focused item ID per toolbar ID
	// tabClose is the tab closed with Delete on the focused tab bar,
	// resolved at the next commit (see commitTabClose).
	tabClose tabCloseRecord
	// modalFocus is, for each presented modal in the order they appeared,
	// the focus to return to when it closes.
	modalFocus   []modalReturn
	revealFocus  bool // keyboard focus moved: scroll the focused element into view at commit
	focusVisible bool
	composing    bool
	// preedit is the input method's composition in the focused self-drawn
	// field (shown while composing), with its caret as a byte offset.
	preedit                string
	preeditCaret           int
	compRevision           uint64
	editEpochSeq           uint64
	interact               interactionLedger
	scrollbarTimer         func() // one wake-up for the earliest idle cutoff
	scrollbarAt            time.Time
	scrollbarVisualPending bool // a visual request that has not been presented
	scrollbarVisualEpoch   uint64
	scrollbarFlashes       []scrollbarFlash
	scrollbarFlashesGen    uint64          // generation of the last frame that consumed scrollbarFlashes
	accessibleText         *fieldTextCache // allocated only on an accessibility text query
	lastTextInput          textInputSyncState
	killSeq                uint64    // monotonic sequence guarding consecutive kills in this window
	keyCapture             bool      // the platform delivers every key (SetKeyCapture)
	typed                  typeahead // letters typed to jump in the focused list or select
	onCloseRequest         func(cx *Cx) bool
	onClosed               func()
	focusAsked             string // cx.Focus target, checked at the next commit
	scrollAsk              []scrollRequest
	scrollCommands         []scrollCommand
	scrollMotions          map[string]scrollMotion
	scrollBuild            *scrollTrial
	scrollAdvancing        bool
	selectionOwner         string // full ID of the window's read-only text selection
	// refAsk holds Ref requests for the next frame (see ref.go).
	refAsk refRequests
	// paths caches rasterized Canvas paths (see canvas.go).
	paths *pathCache
	// pathDerived caches unexpanded bounds and command hashes for immutable
	// paths on this window (see path_cache.go).
	pathDerived *paint.PathDerivedCache

	width, height, scale      float32
	bufferWidth, bufferHeight int // exact protocol dimensions when supplied by the platform
	minWidth, minHeight       float32
	maxWidth, maxHeight       float32
	fixedSize                 bool
	normalWidth, normalHeight float32
	winState                  Value[WindowState]
	winActive                 Value[bool]
	restoreState              WindowState
	preFullScreenState        WindowState
	pendingInitialState       WindowState
	placement                 string
	env                       *windowEnvValues
	onGeometryChange          func(*Cx)
	onActiveChange            func(*Cx)
	geometryDirty             bool
	geometryFlushQueued       bool
	headlessReqs              []headlessStateReq
	headlessReqQueued         bool

	plat                 platform.Window // nil when headless
	surface              gpuSurface
	surfaceConfigPending bool // resize deferred until Wayland permits presentation
	closed               bool
	pending              atomic.Int32 // Handle.Go and Cx.Task work not yet applied
	imageBusy            atomic.Int32
	sourceSubscriptions  *imageSubscriptions
	iconBusy             atomic.Int32
	iconSubscriptions    *vectorIconSubscriptions
	canvasImages         canvasImageTracker
	tasks                map[taskKey]*task

	titleBar            *titleBarState
	placeWindowControls bool

	// visible replaces the VisibleArea of plat (tests).
	visible platform.VisibleArea

	// Frame clock (frameclock.go) & application frame callbacks (frame_callback.go).
	display        platform.FrameInfo // the platform's latest prediction with a Target
	frameTime      time.Time          // clock of the frame being produced, or of the last one
	frameFixed     bool               // a frame is being produced: frameTime is its clock
	frameSched     frameScheduler
	frameCallbacks frameCallbackQueue

	waiters              []*waiter
	commitPhase          uint8 // commitPhaseKind in low bits + pre-publish / depth flags
	postCommitFocusDepth uint8
	postCommit           []postCommitEvent
	animating            bool
	animOnly             bool // the pending frame only advances animations
	animBackpressured    bool // animation frame deferred because render pending slot was full
	repaint              bool // the pending frame only repaints indicators (D200)
	animViews            []View
	delayWakeTimer       func()
	delayWakeAt          time.Time
	delayWakePending     bool
	animThrottleTimer    func()
	animThrottleAt       time.Time
	lastAnimThrottleAt   time.Time
	animThrottledPending bool
	shared               map[string]*sharedLayout // AnimateLayoutAs animations by key
	released             *releasedDrag            // drag let go since the last frame

	toasts   []*toastEntry // shown toasts, oldest first
	toastSeq int

	tooltip      string // ID whose tooltip is shown
	tipCandidate string // ID under the pointer that has a tooltip
	tipGen       uint64
	tipCancel    func()
	tipSuspended bool // set only after explicit deactivation

	// dismissed holds the layers of the presented frame whose OnDismiss
	// already ran (dismissedIn), so no layer is dismissed twice before the
	// next frame removes it.
	dismissed              map[*node]bool
	dismissedIn            *frame
	popoverWarned          []popoverWarnEntry
	popoverFocus           []popoverFocusEntry
	toolbarWarned          []toolbarWarnEntry
	pendingToolbarWarn     []toolbarWarnEntry
	toolbarBuf             []builtToolbar
	openToolbarMenus       []string // opener IDs with an open overflow menu; nil when idle
	lentBuf                map[*node]struct{}
	menuByKey              bool   // a context menu is being opened by the keyboard or an Agent
	menuAfterIME           string // menu ID waiting for composition to end
	menuBarFocus           *menuBarFocus
	menuAim                menuAimRuntime
	builtinTextMenus       []string // opener IDs with an open built-in selectable text menu; nil when idle
	builtinTextMenusSynced bool     // buildPass verification clone copied builtinTextMenus

	visualGen                  uint64 // generation last accepted by the surface
	lastReceiptGen             uint64 // latest non-stale generation receipt seen on UI thread
	visualStale                bool   // committed frame needs to be drawn
	offThreadSurface           bool   // surface owned off-thread by threadedRenderExecutor
	surfaceState               windowSurfaceState
	surfaceGen                 uint64
	surfaceRetries             int
	cancelSurfaceRetry         func()
	awaitingRecoveryPresent    bool
	lastSurfaceErr             *GPUError
	syncResizePending          bool
	framePhase                 frameExecPhase          // frame execution phase owned by produceFrame
	reentrantFrameAsked        bool                    // platform Frame arrived while produceFrame was running
	inputDispatchDepth         int                     // nesting depth of synchronous raw input execution on this window
	inputHitLocked             bool                    // true after pre-hit discrete flush until outermost input completes
	deferredInputFrame         bool                    // platform RequestFrame or Frame arrived during input dispatch; flush at safe exit
	pendingModalDismiss        bool                    // modal block multi-layer dismiss deferred until safe exit / next frame
	inputExitPhase             inputExitPhase          // safe-exit convergence and FIFO replay state
	hideGeneration             uint64                  // increments whenever Hide or trayPanel.close commits hidden = true
	pendingInputs              []pendingInput          // cold FIFO of re-entrant raw inputs deferred while busy
	pendingInputContinueQueued bool                    // App.post continuation already armed for remaining FIFO items
	committingCompositionDepth int                     // nesting depth of Hide/IME synchronous CommitComposition
	nativeEditDepth            int                     // nesting depth of Preedit/ReplaceText/SelectText native edit batches
	imeCommitPending           bool                    // true between composition-clearing Preedit("", 0) and synchronous commit
	activeCancelMask           platform.PointerButtons // bitmask of pointer buttons synchronously canceled mid-dispatch
	activeDispatchAborted      bool                    // true when Hide or modal block invalidated active input dispatch
	retryPending               bool                    // legacy retry for platforms without Occlusion
	ownFrameAsked              bool                    // a visual check is coalesced into the next Frame
	discreteInputPending       bool                    // discrete input completed without a commit yet
	fullDirtySeq               uint64                  // monotonic count of non-paintOnly/non-animOnly dirty requests
	cancelOcclusionRetry       func()

	// hidden is Window.Hide (or WindowOptions.Hidden) until Activate;
	// platHidden is whether the platform has hidden the window, which
	// may lag behind (macOS leaves full screen first). Frames of a
	// platHidden window are committed but not presented.
	hidden, platHidden bool
	// detached marks App.appContext's runtime, which is no window.
	detached         bool
	waiterDrain      uint8
	settingTextInput bool

	// Native hosts (webview.go).
	hosts           map[string]*hostState
	hostOrder       []string
	lastHosts       []platform.HostSpec
	hostImages      []uint64
	nextHostImages  []uint64
	hostFrames      [2]pendingHostFrame
	pendingHostIMEs []pendingHostIME
	hostLatestGen   uint64
	hostSyncEpoch   uint64
	closedHosts     map[string]bool
	failedHosts     map[string]bool
	hostSpecHistory [][]platform.HostSpec
	syncCalls       int
	hostUnsupported bool
	trayPanel       *trayPanel
	fitPanel        fitPanelLayout
	fitPanelWant    float32
	ctx             context.Context
	cancel          context.CancelFunc

	// Window ownership hierarchy, cross-window modality, and owned file panels (ADR-069).
	parent             *windowRuntime
	children           []*windowRuntime
	verifySource       *windowRuntime // original runtime for verificationClone topology queries
	kind               WindowKind
	modality           WindowModality
	modalFilePanels    int
	filePanelSeq       int
	filePanelCancels   map[int]func()
	modalBlocked       bool
	modalGates         modalGateFlags
	modalSync          windowModalState
	hiddenByParent     bool
	closing            bool
	unblockingForClose bool
}

type frameExecPhase uint8

const (
	frameIdle frameExecPhase = iota
	framePreCommit
	frameCommitting
	framePostCommit
)

type pendingHostFrame struct {
	gen   uint64
	epoch uint64
	end   func(bool)
}

type fitPanelLayout struct {
	enabled bool
	active  bool
	minH    float32
	maxH    float32
}

func (w *windowRuntime) syncFitPanelLayout() {
	if w.trayPanel == nil {
		w.fitPanel = fitPanelLayout{}
		return
	}
	w.fitPanel = w.trayPanel.fitLayoutSpec()
}

func newWindowRuntime(app *App, id string, opts WindowOptions, root View) *windowRuntime {
	minW, minH, maxW, maxH := platform.NormalizeSizeLimits(opts.MinWidth, opts.MinHeight, opts.MaxWidth, opts.MaxHeight)
	width, height := opts.Width, opts.Height
	if !isFinitePos32(width) {
		width = 640
	}
	if !isFinitePos32(height) {
		height = 480
	}
	if isFinitePos32(opts.Geometry.Size.Width) {
		width = opts.Geometry.Size.Width
	}
	if isFinitePos32(opts.Geometry.Size.Height) {
		height = opts.Geometry.Size.Height
	}
	width, height = platform.ClampContentSize(width, height, minW, minH, maxW, maxH)
	initState := normalizeInitialWindowState(opts)
	ctx, cancel := context.WithCancel(context.Background())
	w := &windowRuntime{
		app: app, id: id, title: opts.Title, direction: opts.LayoutDirection, root: root, onCloseRequest: opts.OnCloseRequest, onClosed: opts.OnClosed,
		views: map[View]*viewEntry{}, states: map[string]*elemState{},
		width: width, height: height, scale: 1,
		minWidth: minW, minHeight: minH, maxWidth: maxW, maxHeight: maxH, fixedSize: opts.FixedSize,
		normalWidth: width, normalHeight: height,
		restoreState: initState, preFullScreenState: WindowStateNormal,
		placement: opts.Geometry.placement, onGeometryChange: opts.OnGeometryChange, onActiveChange: opts.OnActiveChange,
		hidden: opts.Hidden, platHidden: opts.Hidden, placeWindowControls: opts.PlaceWindowControls,
		kind: opts.Kind, modality: opts.Modal,
		verifyIncremental: os.Getenv("AMBI_VERIFY_INCREMENTAL") == "1",
		verifyNotify:      os.Getenv("AMBI_VERIFY_NOTIFY") == "1",
		ctx:               ctx,
		cancel:            cancel,
	}
	if id != "" || root != nil {
		w.debugLayout = resolveDebugLayoutEnv(app)
	}
	w.twins = w.verifyNotify
	if app.plat == nil {
		w.placement = ""
		if opts.Hidden {
			w.pendingInitialState = initState
			w.restoreState = WindowStateNormal
		} else {
			w.winState.value = initState
			if initState == WindowStateMaximized {
				w.preFullScreenState = WindowStateMaximized
			}
		}
	}
	w.env = newWindowEnvValues(app)
	w.handle = &Window{rt: w}
	w.needsFrame = true
	return w
}

// state returns (creating) the element state for a full ID and marks it as
// used by the frame being built.
func (w *windowRuntime) isHovered(id string) bool {
	return id != "" && slicesHoverChainContains(w.interact.hover.chain, id)
}

func (w *windowRuntime) isPressed(id string) bool {
	return w.interact.isCapturedID(id)
}

func (w *windowRuntime) state(id string) *elemState {
	if w.rechecking {
		if st := w.states[id]; st != nil {
			return st
		}
		return &elemState{hovered: w.isHovered(id), pressed: w.isPressed(id)}
	}
	w.verifyMutation()
	st := w.states[id]
	if st == nil {
		return w.addState(id, &elemState{hovered: w.isHovered(id), pressed: w.isPressed(id)})
	}
	w.seeState(id, st)
	if w.interPass != nil {
		w.interPass.noteState(id, st)
	}
	return st
}

// newHoverState creates missing state for an ID entering the hover chain.
// It was not hovered, so only the single captured ID needs a full lookup.
func (w *windowRuntime) newHoverState(id string) *elemState {
	if w.interact.isCapturedID(id) {
		return w.state(id)
	}
	if w.rechecking {
		return &elemState{}
	}
	w.verifyMutation()
	return w.addState(id, &elemState{})
}

func (w *windowRuntime) addState(id string, st *elemState) *elemState {
	st.seen = w.gen
	w.states[id] = st
	w.live.addState(w.gen, id, st)
	if w.interPass != nil {
		w.interPass.noteState(id, st)
	}
	return st
}

// invalidate marks a view for re-render and schedules a frame.
func (w *windowRuntime) invalidate(v View) {
	if w.rechecking {
		return
	}
	w.verifyMutation()
	tracked := false
	if v != nil {
		if e := w.views[v]; e != nil {
			w.dirtyView(e)
			tracked = true
			if w.building && e.pass != w.passSeq {
				// Not reached by the frame being built, yet (a component
				// updating its child view) or within a kept subtree (see
				// restarting): it renders in this frame.
				return
			}
		}
	}
	if tracked {
		w.markDirtyPaired()
		return
	}
	w.markDirty()
}

// dirtyWindowViews marks views whose current output read Cx.WindowSize,
// Cx.WindowScale, or Cx.MeasureText dirty without scheduling a platform frame.
func (w *windowRuntime) dirtyWindowViews(sizeChanged, scaleChanged bool) {
	if w.rechecking {
		return
	}
	w.verifyMutation()
	for _, e := range w.views {
		switch {
		case sizeChanged && e.windowDeps&viewDepWindowSize != 0:
			w.dirtyViewBy(e, causeWindowSize)
		case scaleChanged && e.windowDeps&viewDepWindowScale != 0:
			w.dirtyViewBy(e, causeScale)
		}
	}
}

// invalidateWindowViews re-renders views whose current output read
// Cx.WindowSize (when the size changed), Cx.WindowScale, or Cx.MeasureText
// (when the scale changed).
func (w *windowRuntime) invalidateWindowViews(sizeChanged, scaleChanged bool) {
	for v, e := range w.views {
		switch {
		case sizeChanged && e.windowDeps&viewDepWindowSize != 0:
			w.invalidateBy(v, causeWindowSize, "")
		case scaleChanged && e.windowDeps&viewDepWindowScale != 0:
			w.invalidateBy(v, causeScale, "")
		}
	}
}

func (w *windowRuntime) frozenTrayPanel() bool {
	return w.trayPanel != nil && w.hidden
}

func (w *windowRuntime) requestPlatformFrame() {
	if w.plat != nil && !w.verifying() && !w.frozenTrayPanel() {
		if w.frameCallbacks.dispatching {
			return
		}
		if w.commitPhase&phasePrePublish != 0 {
			w.commitPhase |= phaseDeferredFrame
			return
		}
		if w.inInputDispatch() {
			w.deferredInputFrame = true
			return
		}
		if idleProbeEnabled {
			idleProbeRecordFrameRequest()
		}
		w.plat.RequestFrame()
	}
}

type inputDispatchScope struct {
	entryDepth int
	prevLocked bool
	outer      bool
	armed      bool
}

func (w *windowRuntime) inInputDispatch() bool {
	return w != nil && w.inputDispatchDepth > 0
}

func (w *windowRuntime) isInputFrameLocked() bool {
	return w != nil && w.inputDispatchDepth > 0 && w.inputHitLocked
}

func (w *windowRuntime) inProduceFrame() bool {
	return w != nil && w.framePhase != frameIdle
}

func (w *windowRuntime) inFrameBuildOrCommit() bool {
	return w != nil && (w.inProduceFrame() || w.building || w.commitPhase != phaseIdle)
}

func (w *windowRuntime) inInternalOrPreCommit() bool {
	return w != nil && (w.framePhase == framePreCommit || w.framePhase == frameCommitting || w.commitPhaseKind() == phaseInternal)
}

func (w *windowRuntime) canProduceSyncFrame() bool {
	return w != nil && !w.closed && !w.inProduceFrame() && !w.building && !w.isInputFrameLocked()
}

func (w *windowRuntime) isBusyForAgent() bool {
	return w != nil && (w.isClosingOrClosed() || w.inProduceFrame() || w.building || w.commitPhase != phaseIdle ||
		w.inInputDispatch() || w.inputExitPhase != inputExitIdle ||
		len(w.pendingInputs) > 0 || w.hasPrioritySafeExitInterrupt() ||
		(w.trayPanel != nil && w.trayPanel.transitionDepth > 0))
}

func (w *windowRuntime) deferInputOrFrame() {
	if w == nil || w.closed {
		return
	}
	if w.inInputDispatch() {
		w.deferredInputFrame = true
	} else if w.inProduceFrame() {
		w.reentrantFrameAsked = true
	} else {
		w.requestPlatformFrame()
	}
}

func (w *windowRuntime) enterInputDispatch(allowPreHitFlush bool) inputDispatchScope {
	return w.enterInputDispatchWith(allowPreHitFlush, true)
}

func (w *windowRuntime) enterIMEInputDispatch() inputDispatchScope {
	return w.enterInputDispatchWith(false, false)
}

func (w *windowRuntime) enterInputDispatchWith(allowPreHitFlush, clearIMEPending bool) inputDispatchScope {
	if w == nil {
		return inputDispatchScope{}
	}
	if clearIMEPending {
		w.imeCommitPending = false
	}
	outer := w.inputDispatchDepth == 0
	prevLocked := w.inputHitLocked
	w.inputDispatchDepth++
	if outer {
		w.inputHitLocked = !allowPreHitFlush
		w.activeDispatchAborted = false
		w.activeCancelMask = 0
	} else if !allowPreHitFlush {
		w.inputHitLocked = true
	}
	return inputDispatchScope{
		entryDepth: w.inputDispatchDepth,
		prevLocked: prevLocked,
		outer:      outer,
		armed:      true,
	}
}

func (w *windowRuntime) lockInputAfterFlush() {
	if w != nil && w.inputDispatchDepth > 0 {
		w.inputHitLocked = true
	}
}

func (w *windowRuntime) abortInputDispatch(scope inputDispatchScope) {
	if w == nil || !scope.armed || w.inputDispatchDepth < scope.entryDepth {
		return
	}
	w.inputDispatchDepth = scope.entryDepth - 1
	if scope.outer {
		w.inputHitLocked = false
		w.clearDeferredSafeExitState()
		w.app.maybeSchedulePendingDisplayRefresh()
	} else {
		w.inputHitLocked = scope.prevLocked
	}
}

func (w *windowRuntime) finishInputDispatch(scope inputDispatchScope) {
	if w == nil || !scope.armed {
		return
	}
	if w.inputDispatchDepth >= scope.entryDepth {
		w.inputDispatchDepth = scope.entryDepth - 1
	}
	if scope.outer {
		w.inputHitLocked = false
		w.activeDispatchAborted = false
		w.activeCancelMask = 0
		w.runInputSafeExit()
		if w.inputExitPhase == inputExitIdle && !w.closed && len(w.waiters) > 0 {
			w.resolveWaiters()
		}
		w.app.maybeSchedulePendingDisplayRefresh()
	} else if w.inProduceFrame() {
		w.inputHitLocked = scope.prevLocked
	}
}

func (w *windowRuntime) retainModalWorkAfterUnwind() {
	needFallback := w.retainModalQueueOnPanic()
	if !needFallback && w.app != nil {
		needFallback = w.app.hasPendingHeadlessActivationOnApp()
	}
	if needFallback && w.app != nil && !w.app.modalSync.phaseBActive {
		w.app.postDeferredModalFallback()
	}
}

func (w *windowRuntime) clearDeferredSafeExitState() {
	w.deferredInputFrame = false
	w.pendingInputContinueQueued = false
	w.activeDispatchAborted = false
	w.activeCancelMask = 0
	w.imeCommitPending = false
	w.dropPendingInputs()
	if !w.pendingModalDismiss || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || !w.isModalBlocked() {
		w.pendingModalDismiss = false
	}
	if p := w.trayPanel; p != nil {
		p.showPhase = trayShowIdle
		if !w.trayCloseReferencedByModalQueue(p.pendingClose) {
			p.pendingClose = nil
		}
	}
	w.retainModalWorkAfterUnwind()
}

func (w *windowRuntime) abortInputSafeExit() {
	if w == nil || w.inputExitPhase == inputExitIdle {
		return
	}
	w.inputExitPhase = inputExitIdle
	w.clearDeferredSafeExitState()
}

func (w *windowRuntime) finishInputSafeExit() {
	w.inputExitPhase = inputExitIdle
	if !w.closed && len(w.waiters) > 0 {
		w.resolveWaiters()
	}
}

func (w *windowRuntime) needsDelayedFrameRequest() bool {
	if w == nil {
		return false
	}
	hasDerived := w.app != nil && w.app.values != nil && w.app.values.hasPendingDerived()
	return w.needsFrame || w.visualStale || w.animating || len(w.animViews) > 0 || hasDerived || (!w.platHidden && !w.occluded() && w.frameCallbacks.hasAny())
}

func (w *windowRuntime) hasPendingSafeExitWork() bool {
	if w == nil {
		return false
	}
	return w.deferredInputFrame || len(w.pendingInputs) > 0 || w.hasPrioritySafeExitInterrupt()
}

func (w *windowRuntime) drainPendingTrayCloses() {
	if w == nil || w.trayPanel == nil {
		return
	}
	if p := w.trayPanel; p != nil && p.pendingClose != nil {
		p.withTransition(func() {
			for range 8 {
				p := w.trayPanel
				if p == nil || p.pendingClose == nil {
					break
				}
				settlement := p.pendingClose
				p.pendingClose = nil
				if !w.closed && w.trayPanelClosingGen(settlement.closeGen) {
					w.resetForTrayPanelCloseWith(settlement.closeGen, settlement.plan)
					if p.pendingClose == nil && p.showPhase != trayShowPendingOpen && w.trayPanelClosingGen(settlement.closeGen) {
						w.freezeTrayPanelScheduling()
					}
				}
			}
			if p := w.trayPanel; p != nil && p.pendingClose != nil && (w.closed || !w.trayPanelClosingGen(p.pendingClose.closeGen)) {
				p.pendingClose = nil
			}
		})
	}
}

func (w *windowRuntime) runInputSafeExit() bool {
	if w == nil || w.inProduceFrame() || w.building || w.commitPhase != phaseIdle ||
		w.inputExitPhase != inputExitIdle || !w.hasPendingSafeExitWork() {
		return false
	}
	w.inputExitPhase = inputExitSafeExit
	defer w.abortInputSafeExit()
	ran := w.runInputSafeExitBody()
	w.finishInputSafeExit()
	return ran
}

func (w *windowRuntime) runInputSafeExitBody() bool {
	var scope modalBurstScope
	if w.app != nil {
		scope.enter(w.app)
	}
	completed := false
	defer func() {
		scope.exit(completed)
	}()
	enteredCapped := w.app.modalBurstCapped()
	shouldStop := func() bool {
		return w.app.modalBurstCapped() && (!enteredCapped || w.hasPrioritySafeExitInterrupt())
	}

	ran := w.drainPrioritySafeExitInterrupts()
	if shouldStop() {
		completed = true
		return ran
	}
	if w.drainPendingInputsAtSafeExit(shouldStop) {
		ran = true
	}
	if shouldStop() {
		completed = true
		return ran
	}
	if !w.pendingInputContinueQueued && w.inputExitPhase != inputExitReplaying {
		if w.drainPrioritySafeExitInterrupts() {
			ran = true
		}
		if shouldStop() {
			completed = true
			return ran
		}
	}
	w.activeDispatchAborted = false
	w.activeCancelMask = 0
	if w.deferredInputFrame {
		w.deferredInputFrame = false
		ran = true
		if !w.closed && !w.frozenTrayPanel() && w.needsDelayedFrameRequest() {
			w.requestPlatformFrame()
		}
	}
	completed = true
	return ran
}

// markDirty schedules a new frame without re-rendering any view.
func (w *windowRuntime) markDirty() {
	if w.markDirtyNoFrameWith(false) && w.plat != nil {
		w.requestPlatformFrame()
	}
}

// markDirtyPaired schedules a new frame paired with a tracked dirty view,
// component, row set, or internal relayout so an inter-pass record preserves
// failure replay without triggering an extra frame once the next pass consumes
// the tracked invalidation.
func (w *windowRuntime) markDirtyPaired() {
	if w.markDirtyNoFrameWith(true) && w.plat != nil {
		w.requestPlatformFrame()
	}
}

func (w *windowRuntime) markDirtyNoFrame() bool {
	return w.markDirtyNoFrameWith(false)
}

func (w *windowRuntime) markDirtyNoFrameWith(paired bool) bool {
	if w.rechecking {
		return false
	}
	w.verifyMutation()
	w.paintOnly, w.paintIDs = false, nil
	w.animOnly, w.repaint = false, false
	if w.closed {
		return false
	}
	w.fullDirtySeq++
	w.metricInvalidated()
	if w.interPass != nil {
		if paired {
			w.interPass.notePairedMarkDirty()
		} else {
			w.interPass.noteMarkDirty()
		}
	}
	if !w.needsFrame || w.animBackpressured {
		w.animBackpressured = false
		w.needsFrame = true
		return true
	}
	return false
}

var errSkipped = errors.New("ui: frame not presented")

// errOccluded reports that visibility prevented a committed frame from drawing.
var errOccluded = errors.New("ui: window occluded")

type discreteInputMarks struct {
	dirty   uint64
	derived uint64
}

func (w *windowRuntime) derivedEnqueueSeq() uint64 {
	if w.app != nil && w.app.values != nil {
		return w.app.values.pendingSeq
	}
	return 0
}

func (w *windowRuntime) discreteFlushSnapshot() discreteInputMarks {
	return discreteInputMarks{
		dirty:   w.fullDirtySeq,
		derived: w.derivedEnqueueSeq(),
	}
}

func (w *windowRuntime) markDiscreteInput(before discreteInputMarks) {
	if (w.fullDirtySeq != before.dirty || w.derivedEnqueueSeq() != before.derived) && w.hasPendingDiscreteFlush() {
		w.discreteInputPending = true
	}
}

// prepareDiscreteInput flushes any stale logical state left by an earlier
// discrete input and verifies the window remains open with a presented frame.
func (w *windowRuntime) prepareDiscreteInput() (discreteInputMarks, bool) {
	marks, _, ok := w.preparePointerDiscreteInput()
	return marks, ok
}

func (w *windowRuntime) preparePointerDiscreteInput() (discreteInputMarks, discreteFlushScope, bool) {
	if w.presented == nil || w.isClosingOrClosed() {
		return discreteInputMarks{}, discreteFlushScope{}, false
	}
	var flushScope discreteFlushScope
	if w.discreteInputPending && w.hasPendingDiscreteFlush() &&
		!w.inProduceFrame() && !w.building && !w.isInputFrameLocked() &&
		!w.frozenTrayPanel() && !w.composing {
		flushScope = w.captureDiscreteFlushScope()
		prevFlush := w.interact.setInFlush(true)
		func() {
			defer w.interact.setInFlush(prevFlush)
			w.flushDiscreteInput()
		}()
	}
	if w.presented == nil || w.isClosingOrClosed() || w.hidden || w.frozenTrayPanel() || w.activeDispatchAborted {
		return discreteInputMarks{}, flushScope, false
	}
	return w.discreteFlushSnapshot(), flushScope, true
}

func (w *windowRuntime) hasPendingDiscreteFlush() bool {
	return (w.needsFrame && !w.paintOnly && !w.animOnly) || (w.app != nil && w.app.values.hasPendingDerived())
}

// flushDiscreteInput builds and commits pending state left by a previous
// discrete input event before dispatching the next discrete input event within
// the same frame (ADR-092). It publishes w.presented with visualStale intact
// and skips GPU executor submission.
func (w *windowRuntime) flushDiscreteInput() {
	if !w.discreteInputPending || !w.hasPendingDiscreteFlush() {
		return
	}
	if w.inProduceFrame() || w.building || w.isInputFrameLocked() || w.isClosingOrClosed() || w.frozenTrayPanel() || w.composing {
		return
	}
	if frameMetricsEnabled {
		saved := w.metricSuspendInput()
		defer w.metricResumeInput(saved)
	}
	w.produceFrame(false)
	if !w.hasPendingDiscreteFlush() {
		w.discreteInputPending = false
	}
}

// produceFrame commits a successful build before running the inline executor.
func (w *windowRuntime) produceFrame(submit bool) {
	if idleProbeEnabled {
		idleProbeRecordProduceFrame()
	}
	if w.framePhase != frameIdle {
		w.reentrantFrameAsked = true
		return
	}
	if w.isInputFrameLocked() {
		if !w.closed {
			w.deferredInputFrame = true
		}
		return
	}
	outerActive := w.commitPhase != phaseIdle
	outerQueueLen := 0
	outerHostIMELen := 0
	if outerActive {
		outerQueueLen = len(w.postCommit)
		outerHostIMELen = len(w.pendingHostIMEs)
	}
	w.framePhase = framePreCommit
	defer w.abortProduceFrame(outerActive, outerQueueLen, outerHostIMELen)
	w.produceFrameBody(submit, outerActive, outerQueueLen)
	w.finishProduceFrame(outerActive)
}

func (w *windowRuntime) abortProduceFrame(outerActive bool, outerQueueLen, outerHostIMELen int) {
	if w.framePhase == frameIdle {
		return
	}
	w.framePhase = frameIdle
	w.reentrantFrameAsked = false
	// Preserve outer safe-exit inputs and pending tray state when a nested
	// produceFrame inside an active drain batch unwinds, truncating only any
	// tail entries appended by the unwinding inner frame.
	if outerActive {
		if len(w.postCommit) > outerQueueLen {
			w.clearRemainingPostCommitBusy(outerQueueLen)
			clear(w.postCommit[outerQueueLen:])
			w.postCommit = w.postCommit[:outerQueueLen]
		}
		if len(w.pendingHostIMEs) > outerHostIMELen {
			clear(w.pendingHostIMEs[outerHostIMELen:])
			w.pendingHostIMEs = w.pendingHostIMEs[:outerHostIMELen]
		}
		return
	}
	w.clearPendingHostIMEs()
	w.discardQueuedPostCommit()
	if !w.inInputDispatch() {
		w.clearDeferredSafeExitState()
	} else {
		if p := w.trayPanel; p != nil && !w.trayCloseReferencedByModalQueue(p.pendingClose) {
			p.pendingClose = nil
		}
		w.retainModalWorkAfterUnwind()
	}
	w.app.maybeSchedulePendingDisplayRefresh()
}

func (w *windowRuntime) finishProduceFrame(outerActive bool) {
	w.framePhase = frameIdle
	if w.reentrantFrameAsked {
		w.reentrantFrameAsked = false
		if !w.inInputDispatch() && len(w.pendingInputs) == 0 && !w.hasPrioritySafeExitInterrupt() {
			if !w.closed && !w.frozenTrayPanel() && w.needsDelayedFrameRequest() {
				w.requestPlatformFrame()
			}
		} else if !w.closed {
			w.deferredInputFrame = true
		}
	}
	if outerActive {
		return
	}
	// Guarantee len(w.postCommit) == 0 on normal top-level produceFrame exit.
	w.settleFrameExitEffects()
	if w.closed {
		if len(w.waiters) > 0 {
			w.resolveWaiters()
		}
		w.app.maybeSchedulePendingDisplayRefresh()
		return
	}
	if !w.inInputDispatch() && w.commitPhase == phaseIdle && !w.building {
		if w.hasPendingSafeExitWork() {
			w.runInputSafeExit()
		} else if len(w.waiters) > 0 {
			w.resolveWaiters()
		}
	}
	w.app.maybeSchedulePendingDisplayRefresh()
}

func (w *windowRuntime) settleFrameExitEffects() {
	for range maxHostIMEFlushPasses {
		if w.closed {
			w.clearPendingHostIMEs()
			w.discardQueuedPostCommit()
			return
		}
		if len(w.pendingHostIMEs) == 0 && (w.commitPhase != phaseIdle || w.building || len(w.postCommit) == 0) {
			return
		}
		w.flushPendingHostIMEs()
		if w.closed {
			w.clearPendingHostIMEs()
			w.discardQueuedPostCommit()
			return
		}
		if w.commitPhase == phaseIdle && !w.building && len(w.postCommit) > 0 {
			w.drainPostCommit()
		}
	}
	if w.closed {
		w.clearPendingHostIMEs()
		w.discardQueuedPostCommit()
	}
}

func (w *windowRuntime) finishNonCommitFrameExit(outerActive bool) {
	if w.framePhase == framePreCommit {
		w.framePhase = framePostCommit
	}
	if outerActive {
		if w.closed {
			w.clearPendingHostIMEs()
		} else if w.commitPhaseKind() != phaseInternal {
			w.flushPendingHostIMEs()
		}
		return
	}
	w.settleFrameExitEffects()
}

func (w *windowRuntime) finishFailedFrame(err error, paintIDs map[string]bool, wasDiscretePending, outerActive bool) {
	w.imageFrameFailed()
	w.iconFrameFailed()
	if _, fullBuild := errors.AsType[frameBuildError](err); !fullBuild {
		w.resetPathDerivedCache()
	}
	w.rollbackValueReads()
	if !w.closed && !w.repaintBlocked && len(paintIDs) > 0 && (!w.needsFrame || w.paintOnly || w.repaint) {
		if w.paintIDs == nil {
			w.paintIDs = paintIDs
		} else {
			for id := range paintIDs {
				w.paintIDs[id] = true
			}
		}
	}
	deferred := w.takeDeferredErrs()
	if !w.closed {
		w.enqueuePostCommitErrors(deferred...)
		w.enqueuePostCommitError(err)
	}
	w.finishNonCommitFrameExit(outerActive)
	if !w.closed && wasDiscretePending && w.hasPendingDiscreteFlush() {
		w.discreteInputPending = true
	}
	if w.presented != nil && w.visualStale && !w.closed && !w.platHidden && w.hasRenderSurface() {
		w.requestVisualFrame()
	}
}

func (w *windowRuntime) clearIdleIMEPending() {
	if !w.inInputDispatch() && w.nativeEditDepth == 0 && w.committingCompositionDepth == 0 {
		w.imeCommitPending = false
	}
}

func (w *windowRuntime) produceFrameBody(submit, outerActive bool, outerQueueLen int) {
	w.clearIdleIMEPending()
	w.flushGeometryChange()
	var signal time.Time
	if frameMetricsEnabled && submit {
		signal = w.metricsState.takeFrameSignal()
	}
	w.stabilizeDerived()
	w.metricDerivedSettled()
	var ownFrame bool
	if submit {
		ownFrame = w.takeVisualFrameRequest()
	}
	if !w.hasPendingDiscreteFlush() {
		w.discreteInputPending = false
	}
	if !w.needsFrame || w.closed || (!submit && (w.paintOnly || w.animOnly)) {
		w.finishNonCommitFrameExit(outerActive)
		if frameMetricsEnabled {
			w.clearDerivedMetrics()
		}
		return
	}
	if submit && w.animOnly && w.presented != nil && w.hasRenderSurface() && !w.platHidden && w.app.executor.pendingFull(w) {
		w.animBackpressured = true
		w.finishNonCommitFrameExit(outerActive)
		if frameMetricsEnabled {
			w.clearDerivedMetrics()
		}
		return
	}
	w.animBackpressured = false
	defer w.rollbackValueReads() // no pending reads after a successful commit
	defer w.rollbackSkipSlots()
	defer w.rollbackForEaches()
	fixedClock := !w.frameFixed
	if fixedClock {
		w.beginFrameClock()
	}
	defer w.endFrameClockIf(fixedClock)
	if frameMetricsEnabled {
		w.metricFrameStart(!submit)
		if d := w.app.values; d != nil {
			d.setDerivedMetricsWindow(w)
			defer d.setDerivedMetricsWindow(nil)
		}
	}
	w.needsFrame = false
	wasDiscretePending := w.discreteInputPending
	w.discreteInputPending = false
	paintOnly, paintIDs := w.paintOnly, w.paintIDs
	w.paintOnly, w.paintIDs = false, nil
	defer func() {
		w.paintStyles, w.verifyPaintFallback = nil, nil
		clear(w.restyle)
	}()
	var f *frame
	var err error
	accepted := false
	valueRepaint := w.values.repaint
	w.values.repaint = false
	delayWake := w.delayWakePending
	w.delayWakePending = false
	var fallback repaintFallback
	if w.repaintBlocked {
		paintOnly = false
		paintIDs = nil
		w.repaint = false
	}
	if paintOnly {
		f, accepted, err = w.tryPaintFrame(paintIDs, &fallback)
	}
	if accepted {
		if frameMetricsEnabled {
			w.metricColorRepaint()
			w.metricLap(phasePaint)
		}
		w.repaint = false
	} else if p := w.presented; w.repaint && len(w.styleDirty) == 0 && p.repaintSafe() && p.width == w.width && p.height == w.height && p.scale == w.scale && w.axMatches(p) && (!w.verifyIncremental || p.verifyBuild != nil) && w.paintLiveSourcesUnchanged(p) {
		w.repaint = false
		if !valueRepaint && !delayWake && !p.motionAnimating && !p.paintAnimating && !w.scrollbarVisualPending && !w.indicatorsChanged(p) && (!w.visualStale || w.platHidden || w.occluded()) {
			// The picture would not change: wait for the next refresh
			// without painting or presenting (D202). A stale frame that
			// could be presented now was never shown, so repaint it (D601).
			w.scheduleAnimation(p)
			w.finishNonCommitFrameExit(outerActive)
			if frameMetricsEnabled {
				w.metricFrameEnd()
			}
			return
		}
		var repainted bool
		f, repainted, err = w.repaintFrame(&fallback)
		if repainted {
			if frameMetricsEnabled {
				w.metricLap(phasePaint)
			}
		} else {
			w.autoScroll()
			w.sampleScrolls()
			defer w.rollbackScrolls()
			f, err = w.buildFrameWithFallback(fallback)
			if frameMetricsEnabled {
				w.metricLap(phaseOther)
			}
		}
	} else {
		w.repaint = false
		w.autoScroll()
		w.sampleScrolls()
		defer w.rollbackScrolls()
		f, err = w.buildFrameWithFallback(fallback)
		if frameMetricsEnabled {
			w.metricLap(phaseOther)
		}
	}
	if w.app.fonts != nil {
		w.app.fonts.NextFrame()
	}
	if err != nil {
		w.finishFailedFrame(err, paintIDs, wasDiscretePending, outerActive)
		if frameMetricsEnabled {
			w.metricFrameEnd()
		}
		return
	}
	if w.closed || f == nil {
		if w.framePhase == framePreCommit {
			w.framePhase = framePostCommit
		}
		w.takeDeferredErrs()
		if w.closed {
			w.clearPendingHostIMEs()
		} else if w.commitPhaseKind() != phaseInternal {
			w.flushPendingHostIMEs()
		}
		if !outerActive {
			w.discardQueuedPostCommit()
		}
		if frameMetricsEnabled {
			w.metricFrameEnd()
		}
		return
	}
	if frameMetricsEnabled {
		w.metricFrameOutput(f)
	}
	first := w.presented == nil
	if w.hasRenderSurface() {
		w.visualStale = true
	}
	w.commitWithOuterLen(f, outerQueueLen)
	w.submitPresentedFrame(f, submit, first, ownFrame, signal, frameMetricsEnabled)
	if !w.closed && w.twins && !f.repainted {
		w.pruneTwins()
		if w.verifyNotify {
			w.verifyNotifyReuse(f)
		}
	}
	w.finishNonCommitFrameExit(outerActive)
}

func (w *windowRuntime) canSubmitFrame(f *frame, first bool) bool {
	if !w.hasRenderSurface() || w.presented != f || w.closed || w.platHidden {
		return false
	}
	if w.occluded() {
		w.app.executor.revokeWindow(w)
		// The first covered frame has no previously armed wake signal.
		if first {
			w.startOcclusionRetries()
		}
		return false
	}
	return true
}

func (w *windowRuntime) submitPresentedFrame(f *frame, submit, first, ownFrame bool, signal time.Time, measure bool) {
	async := w.app.executor.deferConfigure()
	ready := submit && w.canSubmitFrame(f, first)
	if ready && async {
		w.consumeScrollbarFlashes(f)
		// Re-check visibility/surface/generation after OnError reentrancy.
		ready = w.canSubmitFrame(f, first)
	}
	if frameMetricsEnabled && measure {
		w.metricLap(phaseCommit)
		if ready {
			w.metricConsumeCommittedInput()
		}
		w.metricFrameHandoff()
	}
	if !ready {
		if frameMetricsEnabled && measure {
			w.metricFrameEnd()
		}
		return
	}
	var timing *gpu.RenderTiming
	sub := w.submission(f)
	sub.setFlag(submitOwnFrame, ownFrame)
	sub.signal = signal
	if frameMetricsEnabled && measure {
		if async {
			sub.metrics.applyAsyncPrepare(w.metricPrepareAsyncSubmit())
		} else {
			timing = w.metricRenderTiming()
		}
	}
	if w.trayPanel == nil {
		w.frameSched.noteSubmitSeq(sub.submitSeq)
		if sub.trackFeedback() {
			w.frameSched.recordSubmit(sub.submitSeq, f.gen, sub.target, w.wallNow(), w.display.Interval, sub.syncResize())
		}
	}
	accepted := w.app.executor.submit(sub, timing)
	if !accepted && w.trayPanel == nil && sub.trackFeedback() {
		w.frameSched.cancelSubmit(sub.submitSeq)
	}
	if frameMetricsEnabled && measure {
		if !accepted {
			w.metricSubmissionRejected()
		}
		w.metricFrameEnd()
	}
	if accepted && sub.syncResize() && async {
		w.app.executor.waitSyncResize(w, f.gen, w.syncResizeTimeout())
	}
}

// recoverGPU replaces a failed device: every window's surface is closed and
// recreated on a fresh device, then redrawn. Attempts are rate limited so a
// broken driver cannot spin (ADR-056 §4.5).
func (a *App) recoverGPU() {
	a.recoverGPUWithCause(nil)
}

// shutdown closes the window runtimes and releases surfaces and the device
// after the event loop ends.
func (a *App) shutdown() {
	if a.inShutdown {
		return
	}
	a.inShutdown = true
	a.stopDisplayWatching()
	a.pendingActivations.clear()
	a.stopImages()
	a.stopIcons()
	a.stopCalendarMidnight()
	for _, t := range slices.Clone(a.trays) {
		t.closeInternal()
	}
	var closedViaPlat []*windowRuntime
	var leftoverWindows []*windowRuntime
	for len(a.windows) > 0 {
		progressed := false
		for _, w := range a.postOrderWindows(a.windows) {
			if w == nil || w.closed {
				a.windows = slices.DeleteFunc(a.windows, func(item *windowRuntime) bool { return item == w || item == nil })
				progressed = true
				continue
			}
			progressed = true
			if w.plat != nil {
				if !w.closing && w.handle != nil {
					w.closeTree()
				} else {
					w.plat.Close()
				}
				if w.closed {
					closedViaPlat = append(closedViaPlat, w)
					a.windows = slices.DeleteFunc(a.windows, func(item *windowRuntime) bool { return item == w })
					continue
				}
			}
			a.windows = slices.DeleteFunc(a.windows, func(item *windowRuntime) bool { return item == w })
			leftoverWindows = append(leftoverWindows, w)
			w.unblockingForClose = true
			w.closing = true
			w.retireAllInternal(retireClose)
			w.cancelOwnedFilePanels()
			w.cancelTasks(nil)
			w.cancelContext()
			w.closed = true
			w.resetPathDerivedCache()
			w.discardPaths()
			w.clearFrameCallbacks()
			w.dropRefs()
			w.app.removeWindowActions(w)
			w.detachFromParent()
			clear(w.children)
			w.children = nil
			w.closeValues()
			w.stopDelayWakeTimer()
			w.stopOccludedAnimTimer()
			w.stopOcclusionRetries()
			w.stopSurfaceRetry()
			if a.executor != nil {
				a.executor.closeWindow(w, nil)
			} else if w.surface != nil {
				w.surface.Close()
				w.surface = nil
			}
			w.dropPendingInputs()
			w.clearPendingHostIMEs()
			w.discardQueuedPostCommit()
			w.modalGates = 0
			w.clearModalQueue()
			w.drainWaiters(false, true)
			if w.onClosed != nil {
				w.onClosed()
			}
		}
		if !progressed {
			break
		}
	}
	a.modalWindows = 0
	a.ownedModalFilePanels = 0
	a.unownedModalFilePanels = 0
	a.syncingModal = false
	a.modalSync = appModalSyncState{}
	a.reconcileAnimatedWakes()
	a.clearSettled()
	a.drainAgentSessions()
	if a.executor != nil {
		a.executor.shutdown(nil)
	}
	if a.allExecutorsStopped() {
		clearOffThread := func(w *windowRuntime) {
			w.offThreadSurface = false
			if owner, ok := w.plat.(platform.OffThreadSurfaceOwner); ok {
				owner.SetOffThreadSurface(false)
			}
		}
		for _, w := range closedViaPlat {
			clearOffThread(w)
		}
		for _, w := range leftoverWindows {
			clearOffThread(w)
		}
	} else {
		if ss, ok := a.plat.(platform.ShutdownSafety); ok {
			ss.MarkRenderThreadAbandoned()
		}
	}
	a.flushPlatformDestroys()
	if frameMetricsEnabled {
		for _, w := range leftoverWindows {
			w.metricCloseWindow()
		}
		a.finishProfile()
	}
	a.closingTrayPanels = nil
	a.resetInlineGPUForShutdown()
	a.releaseOffscreen()
	a.headlessAnnouncements = nil
	if a.fonts != nil && a.allExecutorsStopped() {
		a.fonts.Close()
		a.fonts = nil
	}
}

func (w *windowRuntime) hasRenderSurface() bool {
	return w.surface != nil || (w.offThreadSurface && w.app != nil && w.app.executor != nil && w.app.executor.deferConfigure())
}

const (
	defaultSyncResizeTimeout = 16 * time.Millisecond
	maxSyncResizeTimeout     = 50 * time.Millisecond
	boundedWindowStopTimeout = 250 * time.Millisecond
)

func (w *windowRuntime) syncResizeTimeout() time.Duration {
	if w.display.Interval > 0 && w.display.Interval <= maxSyncResizeTimeout {
		return w.display.Interval
	}
	return defaultSyncResizeTimeout
}

// presentedNode looks up an element by its full ID in the last presented frame.
func (w *windowRuntime) presentedNode(id string) *node {
	if w.presented == nil {
		return nil
	}
	return w.presented.byID.get(id)
}

// presentedUnroundedSize returns the border box of a presented node before
// device-pixel rounding. Overlay trees have no generation tied to the presented
// frame. A stale tree (including after a failed build), a replaced layout slot,
// or a generation mismatch likewise makes its unrounded size unavailable.
func (w *windowRuntime) presentedUnroundedSize(n *node) (Size, bool) {
	if !w.hasPresentedLayout(n) {
		return Size{}, false
	}
	return Size(w.tree.UnroundedSize(n.lid)), true
}

func (w *windowRuntime) hasPresentedLayout(n *node) bool {
	return !w.layoutStale && n.slot != nil && n.slot.tree == w.tree &&
		n.slot.lid == n.lid && w.tree.Generation() == w.presented.layoutGen
}

// reportCommitErrors reports non-nil errors to App.OnError outside commits or
// queues them for post-commit drain while an internal commit phase is active.
func (w *windowRuntime) reportCommitErrors(errs ...error) bool {
	if w.commitPhaseKind() == phaseInternal {
		w.enqueuePostCommitErrors(errs...)
		return true
	}
	for _, err := range errs {
		if err == nil {
			continue
		}
		w.app.reportError(err)
		if w.closed {
			return false
		}
	}
	return true
}

type commitBatchFrame struct {
	prevPhase       uint8
	prevDepth       uint8
	prevFramePhase  frameExecPhase
	outerHostIMELen int
	saved           []postCommitEvent
}

type commitBoundaryState struct {
	actionErrs  []error
	settlements []*scrollSettlement
	hostPlan    hostCommitPlan
}

func (w *windowRuntime) pushCommitBatch(outerQueueLen int) commitBatchFrame {
	saved := commitBatchFrame{
		prevPhase:       w.commitPhase,
		prevDepth:       w.postCommitFocusDepth,
		prevFramePhase:  w.framePhase,
		outerHostIMELen: len(w.pendingHostIMEs),
	}
	if saved.prevPhase != phaseIdle {
		if outerQueueLen < 0 {
			outerQueueLen = 0
		}
		if outerQueueLen < len(w.postCommit) {
			// Move entries appended during this nested frame's inter-pass phase
			// into the inner commit batch so inner effects drain strictly before
			// remaining outer entries.
			tail := slices.Clone(w.postCommit[outerQueueLen:])
			clear(w.postCommit[outerQueueLen:])
			saved.saved = w.postCommit[:outerQueueLen]
			w.postCommit = tail
		} else {
			saved.saved = w.postCommit
			w.postCommit = nil
		}
		w.postCommitFocusDepth = 0
	}
	w.commitPhase = phaseInternal
	if saved.prevFramePhase == framePreCommit {
		w.framePhase = frameCommitting
	}
	return saved
}

func (w *windowRuntime) restoreCommitBatch(saved commitBatchFrame) {
	if saved.prevPhase == phaseIdle {
		return
	}
	clear(w.postCommit)
	w.postCommit = saved.saved
	w.commitPhase = saved.prevPhase
	w.postCommitFocusDepth = saved.prevDepth
}

func (w *windowRuntime) abortCommitBatch(saved commitBatchFrame) {
	deferred := w.commitPhase&phaseDeferredFrame != 0
	w.clearRemainingPostCommitBusy(0)
	clear(w.postCommit)
	if saved.prevPhase != phaseIdle {
		if len(w.pendingHostIMEs) > saved.outerHostIMELen {
			clear(w.pendingHostIMEs[saved.outerHostIMELen:])
			w.pendingHostIMEs = w.pendingHostIMEs[:saved.outerHostIMELen]
		}
		w.postCommit = saved.saved
		w.commitPhase = saved.prevPhase
		w.postCommitFocusDepth = saved.prevDepth
	} else {
		w.clearPendingHostIMEs()
		w.postCommitFocusDepth = 0
		if cap(w.postCommit) > postQueueShrinkCap {
			w.postCommit = nil
		} else {
			w.postCommit = w.postCommit[:0]
		}
		w.commitPhase = phaseIdle
	}
	w.framePhase = saved.prevFramePhase
	if deferred && !w.closed {
		if w.commitPhase&phasePrePublish != 0 {
			w.commitPhase |= phaseDeferredFrame
		} else {
			w.needsFrame = false
		}
	}
	if saved.prevPhase == phaseIdle {
		w.app.maybeSchedulePendingDisplayRefresh()
	}
}

// commit publishes f as the logical state read by input and observers.
func (w *windowRuntime) commit(f *frame) {
	w.commitWithOuterLen(f, len(w.postCommit))
}

func (w *windowRuntime) commitWithOuterLen(f *frame, outerQueueLen int) {
	saved := w.pushCommitBatch(outerQueueLen)
	finished := false
	defer func() {
		if !finished {
			w.abortCommitBatch(saved)
		}
	}()

	if !w.hasPendingDiscreteFlush() {
		w.discreteInputPending = false
	}
	prev := w.presented
	w.presented = f
	if frameMetricsEnabled {
		w.metricFrameCommit(f)
	}
	var actionErrs []error
	if !f.repainted {
		actionErrs = w.app.syncWindowActions(w, f.mountedActions)
	}
	if w.interact.textClick.id != "" && w.textClickTarget(f) == nil {
		w.cancelTextClick()
	}
	w.commitScrollbars(f)
	w.armDelayWakeTimer()
	if f.repainted {
		w.commitRepaintFrame(f)
	} else {
		st := w.commitBoundary1Internal(prev, f, actionErrs)
		w.commitBoundary2PublishAndOutbound(prev, f, st)
	}
	if saved.prevFramePhase == framePreCommit {
		w.framePhase = framePostCommit
	}
	w.setCommitPhase(phaseDraining)
	if w.closed {
		w.clearPendingHostIMEs()
	} else {
		w.flushPendingHostIMEs()
	}
	// [Boundary 3: Side-effect drain -> anti-oscillation -> phaseIdle -> resolveWaiters]
	w.drainPostCommit()
	w.restoreCommitBatch(saved)
	finished = true
	w.finishCommittedFrame(f, saved.prevPhase)
}

func (w *windowRuntime) commitRepaintFrame(f *frame) {
	w.commitValueReads()
	// Repainted logical publication point: never call publishVersions(f).
	if !w.hasRenderSurface() {
		w.presentScrollbars(f)
	}
	// Nodes, layout and semantics are the previous frame's: nothing
	// else to publish (and element states stay as they were seen),
	// except the text input so IME/AX track any updated caret or state.
	if w.interact.pointerIn && !w.closed {
		w.updateHover(f, w.interact.pointerPos)
	}
	if !w.closed && w.plat != nil {
		w.syncTextInput(f)
	}
	if !w.closed {
		w.scheduleAnimation(f)
	}
}

func (w *windowRuntime) mergeBuildPostCommit(prev, f *frame) {
	if len(f.buildPostCommit) == 0 {
		return
	}
	for i := range f.buildPostCommit {
		ev := &f.buildPostCommit[i]
		if ev.kind == postCommitFocusDismiss && w.dismissedIn == prev && w.dismissed[ev.layer] {
			continue
		}
		w.postCommit = append(w.postCommit, *ev)
	}
	clear(f.buildPostCommit)
	f.buildPostCommit = nil
}

func (w *windowRuntime) commitBoundary1Internal(prev, f *frame, actionErrs []error) commitBoundaryState {
	// [Boundary 1: Internal reconciliation (zero callbacks, zero outbound, zero Ref.ID publication)]
	w.commitPhase |= phasePrePublish
	w.mergeBuildPostCommit(prev, f)
	w.reconcileCommitScrollbar(prev, f)
	if prev == nil || prev.semHash != f.semHash {
		w.semRev++
	}
	w.reconcileCandidateFocusSideEffects(prev, f)
	st := commitBoundaryState{
		actionErrs:  actionErrs,
		settlements: w.commitScrolls(),
	}
	startFocus := focusState{w.focus, w.focusBefore, w.focusVisible}
	w.commitForEaches()
	// Snapshot transient capture state before commitLiveness prunes unloaded
	// nodes so a cancelled DragEnd still sees the last requested drag values.
	var cancelState *elemState
	capID := w.captureID()
	if capID != "" && f.byID.get(capID) == nil {
		cancelState = w.states[capID]
	}
	w.reconcileStyleWatches(f, cancelState)
	w.snapshotNavStacksBeforeLiveness(prev, f, startFocus)
	w.commitLiveness(f)
	w.commitAreas(f)
	w.commitDecos(f)
	w.commitCalendarReads(f.pass)
	w.reconcileCommitSelection(f)
	w.commitValueReads()
	w.commitSkipSlots()
	w.enqueuePostCommitErrors(f.reportErrs...)
	w.enqueuePostCommitErrors(st.actionErrs...)
	w.enqueuePostCommitErrors(f.radioErrors...)
	w.enqueuePostCommitErrors(w.takeDeferredErrs()...)
	w.commitPopoverWarnings(f)
	w.commitToolbarWarnings()
	w.reconcileCommitRequests(prev, f)
	w.reconcileCommitHostTransient(f)
	w.reconcileCommitFocusAndModal(prev, f, startFocus)
	var leaveID string
	var leaveSt *hostState
	if hh := w.interact.host.hoverID; hh != "" && w.compositedHostForwarder(f.byID.get(hh)) == nil {
		leaveID, leaveSt = w.takeHostHoverLeave()
	}
	st.hostPlan = w.prepareHostsInternal(f)
	if leaveID != "" && leaveSt != nil {
		st.hostPlan.leaves = append(st.hostPlan.leaves, pendingHostLeave{id: leaveID, st: leaveSt})
	}
	f.hostSpecs = st.hostPlan.specs

	// [Boundary 1.2: Read-only captures relying on prev parent chains (before publishVersions)]
	w.reconcileCommitMiddleAndCapture(prev, f, cancelState)
	w.notifyScroll(prev, f)
	// Sizes the last build pass could not report before painting.
	w.reportSizesTo(f.sizeWatch, true)
	return st
}

func (w *windowRuntime) reconcileCommitScrollbar(prev, f *frame) {
	// A thumb grab is relative to the old physical track.
	if w.interact.scroll.id == "" {
		return
	}
	old, next := prev.byID.get(w.interact.scroll.id), f.byID.get(w.interact.scroll.id)
	if old == nil || next == nil || next.isHidden() || next.isBusy() ||
		(next.multilineField() && next.disabled) || f.blocked(next) ||
		old.ts.layoutDirection != next.ts.layoutDirection ||
		w.scrollbarDrag(f).id != w.interact.scroll.id {
		w.interact.scroll = scrollbarDragState{}
	}
}

func (w *windowRuntime) reconcileCommitSelection(f *frame) {
	id := w.selectionOwner
	if id == "" {
		return
	}
	n := f.byID.get(id)
	if n == nil || !n.selectable || w.retainedTextSelection(n) == nil {
		w.setSelectionOwner("")
	}
}

func (w *windowRuntime) reconcileCommitRequests(prev, f *frame) {
	if id := w.focusAsked; id != "" {
		w.focusAsked = ""
		switch n := f.byID.get(id); {
		case n == nil:
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus: %s", f.noElement(id)))
		case !n.focusable || n.isHidden() || n.disabled:
			w.enqueuePostCommitError(fmt.Errorf("ui: Focus: %q cannot take focus (not focusable, hidden or disabled)", id))
		}
	}
	w.commitRefFocus(prev, f)
	if requests := w.scrollAsk; len(requests) > 0 {
		w.scrollAsk = nil
		for _, request := range requests {
			if n := f.byID.get(request.id); n != nil {
				w.scrollIntoView(n)
			} else if !request.allowMissing {
				w.enqueuePostCommitError(fmt.Errorf("ui: ScrollIntoView: %s", f.noElement(request.id)))
			}
		}
	}
	if id := w.focusWant; id != "" {
		// The handler that asked for it may have closed the modal.
		w.focusWant = ""
		if n := f.byID.get(id); n != nil && !f.blocked(n) {
			w.setFocus(id, true)
		}
	}
	if w.revealFocus {
		w.revealFocus = false
		if n := f.byID.get(w.focus); n != nil {
			w.scrollIntoView(n)
		}
	}
}

func (w *windowRuntime) reconcileCommitHostTransient(f *frame) {
	if hc := w.interact.host.captureID; hc != "" && w.compositedHostForwarder(f.byID.get(hc)) == nil {
		w.interact.clearHostCapture()
	}
	for i, id := range w.interact.host.scrollLatch {
		if id == "" {
			continue
		}
		// prepareHostsInternal replaces the instance on a config change.
		n, st := f.byID.get(id), w.hosts[id]
		if w.compositedHostForwarder(n) == nil || st == nil || st.cfg != n.wv.config() {
			w.interact.host.scrollLatch[i] = ""
		}
	}
}

func (w *windowRuntime) reconcileCommitFocusAndModal(prev, f *frame, startFocus focusState) {
	if r := w.tabClose; r.tabsID != "" {
		w.tabClose = tabCloseRecord{}
		w.commitTabClose(prev, f, r)
	}
	w.commitNavStackFocus(f, startFocus)
	w.reconcileFocusedNode(prev, f)
	w.closeGoneToolbarOverflowMenus(f)
	if w.menuAfterIME != "" {
		w.commitMenuFocusAfterIME()
	}
	// Focus stays trapped in a modal. The focus ring is shown only when the
	// modal first appears, not when a click on blank space re-focuses it.
	w.commitPopoverFocus(prev, f, startFocus)
	newModal := f.modal != nil && (prev == nil || prev.modal == nil || prev.modal.id != f.modal.id)
	// Revealing a parent again must not replace its original return target.
	push := newModal && !slices.ContainsFunc(w.modalFocus, func(r modalReturn) bool { return r.modal == f.modal.id })
	w.commitModalFocus(f, push, startFocus)
	w.pruneModalFocusStack(f)
	w.trapModalFocus(f, newModal)
	w.focusWebDialogs(f)
	w.focusWebPopups(f)
	if w.focus != "" {
		w.recordToolbarFocus(f, w.focus)
	}
	w.pruneToolbarFocus(f)
}

func (w *windowRuntime) reconcileFocusedNode(prev, f *frame) {
	if w.focus == "" {
		return
	}
	n := f.byID.get(w.focus)
	if n == nil || n.disabled || n.isHidden() || !n.focusable {
		w.endHostComposition(w.focus)
		next := w.lostCollectionFocus(prev, f)
		if next == "" {
			next = w.lostToolbarFocus(prev, f, w.focus)
		}
		w.setFocusID(next)
		w.clearComposition()
		w.markDirty()
		return
	}
	if n.list != nil && n.list.grid != nil && n.list.grid.state.editing {
		// F2 requested a cell which needed to scroll into the published frame.
		n.list.grid.state.editing = false
		if cell := f.byID.get(n.list.grid.focusID); cell != nil {
			w.enterGridCell(cell)
		}
	}
	if cur := f.byID.get(w.focus); cur != nil && !w.composing {
		w.relocateClippedToolbarFocus(f, cur)
	}
}

func (w *windowRuntime) pruneModalFocusStack(f *frame) {
	// A covered modal may disappear before the top one. Pass its return
	// target through to the next modal if that one would return into it.
	for i := 0; i+1 < len(w.modalFocus); {
		r := w.modalFocus[i]
		if m := f.byID.get(r.modal); m != nil && m.modal && !m.isHidden() {
			i++
			continue
		}
		if next := &w.modalFocus[i+1]; next.focus == "" || onOrIn(next.focus, r.modal) {
			next.focus, next.visible = r.focus, r.visible
		}
		w.modalFocus = slices.Delete(w.modalFocus, i, i+1)
	}
}

func (w *windowRuntime) pickModalFocusTarget(f *frame) string {
	// A Dialog's buttons take focus only when nothing else in it does.
	next, def, first := "", "", ""
	f.eachFocusWith(w.toolbarFocus, func(n *node) bool {
		if n.dialogButton == dialogExplicitFocus {
			return true
		}
		if first == "" {
			first = n.id
		}
		switch n.dialogButton {
		case 0:
			next = n.id
			return false
		case 2:
			if def == "" {
				def = n.id
			}
		}
		return true
	})
	if next != "" {
		return next
	}
	if def != "" {
		return def
	}
	return first
}

func (w *windowRuntime) trapModalFocus(f *frame, newModal bool) {
	if f.modal == nil || (w.focus != "" && !f.blocked(f.byID.get(w.focus))) {
		return
	}
	next := w.pickModalFocusTarget(f)
	// Only a change needs a frame: a modal without focusable elements
	// would otherwise request frames forever.
	if next == w.focus {
		return
	}
	w.endHostComposition(w.focus)
	w.clearComposition()
	w.setFocusID(next)
	w.focusVisible = next != "" && newModal
	w.markDirty()
}

func (w *windowRuntime) reconcileCommitMiddleAndCapture(prev, f *frame, cancelState *elemState) {
	if w.interact.middlePress != "" {
		if n := f.byID.get(w.interact.middlePress); n == nil || n.disabled || n.isHidden() || n.isBusy() || n.onMiddle == nil {
			w.interact.middlePress = ""
		}
	}
	capID := w.captureID()
	if capID == "" {
		return
	}
	var old *node
	if prev != nil {
		old = prev.byID.get(capID)
	}
	nextNode := f.byID.get(capID)
	invalid := nextNode == nil || nextNode.disabled || nextNode.isHidden() || nextNode.isBusy() ||
		f.blocked(nextNode) || (old != nil && sliderDragKind(old) != sliderDragKind(nextNode))
	if !invalid {
		if nextNode.onDrag == nil {
			if st := w.states[capID]; st != nil {
				st.clearSliderDrag()
			}
		}
		return
	}
	// The press is cancelled: no release will reach the element.
	frozen, hasFrozen, needDirty, pressPaintID := w.retireCommitInvalidatedCaptureInternal(prev, nextNode, cancelState)
	if pressPaintID != "" {
		w.markPaintState(pressPaintID)
	}
	if needDirty {
		w.markDirty()
	}
	if hasFrozen {
		fc := frozen
		w.postCommit = append(w.postCommit, postCommitEvent{
			kind:   postCommitDragEnd,
			id:     capID,
			frozen: &fc,
		})
		return
	}
	w.clearCaptureState(capID)
}

func (w *windowRuntime) commitBoundary2PublishAndOutbound(prev, f *frame, st commitBoundaryState) {
	// [Boundary 2: Observable logical publication point]
	// Until here f and prev each resolve their own parents.
	w.publishVersions(f)
	w.repaintBlocked = false
	w.commitCompTx(f)
	if t := f.verifyBuild; t != nil {
		t.views = snapshotVerifyViews(w.views)
	}
	w.publishRefIDs(prev, f)
	deferred := w.commitPhase&phaseDeferredFrame != 0
	w.commitPhase &^= phasePrePublish | phaseDeferredFrame
	if !w.hasRenderSurface() {
		w.presentScrollbars(f)
	}
	for _, group := range st.settlements {
		w.app.enqueueSettled(settledEntry{
			w:      w,
			target: group.target,
			owner:  group.owner,
			fn:     group.fn,
		})
	}
	w.commitOutboundMirrors(prev, f, st, deferred)
}

func (w *windowRuntime) commitOutboundMirrors(prev, f *frame, st commitBoundaryState, deferred bool) {
	// Outbound platform mirrors and host synchronization (post-publication).
	if deferred && !w.closed {
		w.requestPlatformFrame()
		if w.closed {
			return
		}
	}
	if w.plat != nil {
		// A newly attached bridge or a new publication generation needs the
		// whole tree even when the frame did not change it.
		if f.ax != nil && (prev == nil || prev.ax == nil || prev.axHash != f.axHash || w.republishAX) {
			w.plat.SetAccessibility(f.ax)
			w.republishAX = false
			if w.closed {
				return
			}
		}
		w.syncTextInput(f)
		if w.closed {
			return
		}
		w.syncKeyCapture()
		if w.closed {
			return
		}
	}
	if !w.visualStale && !w.platHidden {
		w.syncTitleBarControls()
		if w.closed {
			return
		}
	}
	w.scheduleAnimation(f)
	if w.closed {
		return
	}
	if w.hosts != nil || st.hostPlan.hasWork() || len(w.lastHosts) > 0 || len(w.pendingHostIMEs) > 0 {
		w.executeHostCommitPlan(f, st.hostPlan)
		if w.closed {
			return
		}
	}
	if w.presented != f {
		return
	}
	w.refreshHoverAfterCommit(f)
	if w.closed {
		return
	}
	w.commitSourceImages(f, prev)
	w.commitVectorIcons(f, prev)
}

func (w *windowRuntime) refreshHoverAfterCommit(f *frame) {
	// Content may have moved under a still pointer (scrolling, layout):
	// refresh hover so styles, cursor and tooltips follow. A press keeps
	// its hover but still updates the cursor, so an ActiveStyle cursor
	// (CursorGrabbing) shows before the pointer moves.
	if !w.interact.pointerIn || w.interact.scroll.id != "" {
		return
	}
	if w.captureID() == "" && !w.interact.hasActiveHostCapture() {
		w.updateHover(f, w.interact.pointerPos)
		return
	}
	hit := f.hitTest(w.interact.pointerPos)
	if hc := w.interact.host.captureID; hc != "" {
		if cn := f.byID.get(hc); cn != nil && w.compositedHostForwarder(cn) != nil {
			hit = cn
		}
	}
	w.updateCursor(f, hit)
}

func (w *windowRuntime) finishCommittedFrame(f *frame, prevPhase uint8) {
	if w.trayPanel != nil {
		w.trayPanel.noteCommittedFitHeight(f)
	}
	if prevPhase != phaseIdle {
		return
	}
	w.app.maybeSchedulePendingDisplayRefresh()
	if !w.inInputDispatch() && !w.inProduceFrame() && !w.building && !w.closed && w.hasPendingSafeExitWork() {
		w.runInputSafeExit()
		return
	}
	w.resolveWaitersAtFrameExit()
	// Drain any effects enqueued by waiter callbacks while framePhase is still
	// framePostCommit so postCommit is empty before GPU submission proceeds.
	w.settleFrameExitEffects()
}

type textInputSyncState struct {
	active       bool
	id           string
	x, y, w, h   float32
	caretX       float32
	caretY       float32
	caretH       float32
	multiline    bool
	secure       bool
	selecting    bool
	hasEdit      bool
	editEpoch    uint64
	textRevision uint64
	selStart     int
	selEnd       int
	compRevision uint64
	fallbackText string // only used when ed == nil
}

func (w *windowRuntime) nextEditEpoch() uint64 {
	w.editEpochSeq++
	return w.editEpochSeq
}

func (w *windowRuntime) clearComposition() {
	w.imeCommitPending = false
	if w.composing || w.preedit != "" || w.preeditCaret != 0 {
		w.composing, w.preedit, w.preeditCaret = false, "", 0
		w.compRevision++
	}
}

func (w *windowRuntime) setPlatTextInput(ti *platform.TextInput) {
	if w == nil || w.plat == nil {
		return
	}
	prev := w.settingTextInput
	w.settingTextInput = true
	defer func() { w.settingTextInput = prev }()
	w.plat.SetTextInput(ti)
}

func (w *windowRuntime) syncTextInput(f *frame) {
	var next textInputSyncState
	var textStr string
	// A modal-blocked window, frozen tray panel, or read-only field gets no input method.
	if w.isModalBlocked() || w.frozenTrayPanel() {
		if next != w.lastTextInput {
			w.lastTextInput = next
			w.setPlatTextInput(nil)
		}
		return
	}
	if n := f.byID.get(w.focus); n != nil && n.kind == kindTextField && !n.tf.readOnly {
		g := f.window(n)
		cb, caret := g.rect(n.fieldBox()), g.rect(n.caret)
		next = textInputSyncState{
			active:       true,
			id:           n.id,
			x:            cb.X,
			y:            cb.Y,
			w:            cb.Width,
			h:            cb.Height,
			caretX:       caret.X,
			caretY:       caret.Y,
			caretH:       caret.Height,
			multiline:    n.tf.multiline,
			secure:       n.tf.secure,
			compRevision: w.compRevision,
		}
		if ed := w.fieldEdit(n); ed != nil {
			next.hasEdit = true
			next.editEpoch = ed.epoch
			next.textRevision = ed.textRevision
			next.selStart, next.selEnd = ed.selRange()
			// A press selecting words or paragraphs tells each one as
			// it goes, like NSTextView (D1361).
			next.selecting = w.selectingCharacters(n.id)
			textStr = ed.text
		} else {
			textStr = n.value
			next.fallbackText = textStr
		}
	} else if n != nil && w.compositedHostForwarder(n) != nil {
		if st := w.hosts[n.id]; st != nil && st.textInput.Active {
			r := n.wv.spec.Rect
			caret := st.textInput.Caret
			caretH := caret.H
			if caretH <= 0 {
				caretH = max(1, min(r.H, 16))
			}
			next = textInputSyncState{
				active:       true,
				id:           n.id,
				x:            r.X,
				y:            r.Y,
				w:            r.W,
				h:            r.H,
				caretX:       r.X + caret.X,
				caretY:       r.Y + caret.Y,
				caretH:       caretH,
				multiline:    st.textInput.Multiline,
				secure:       st.textInput.Secure,
				compRevision: w.compRevision,
			}
		}
	}
	if next == w.lastTextInput {
		return
	}
	w.lastTextInput = next
	if !next.active {
		w.setPlatTextInput(nil)
		return
	}
	w.setPlatTextInput(&platform.TextInput{
		ID:        next.id,
		X:         next.x,
		Y:         next.y,
		W:         next.w,
		H:         next.h,
		Text:      textStr,
		CaretX:    next.caretX,
		CaretY:    next.caretY,
		CaretH:    next.caretH,
		Multiline: next.multiline,
		Secure:    next.secure,
		SelStart:  next.selStart,
		SelEnd:    next.selEnd,
		Selecting: next.selecting,
	})
}

// selectingCharacters reports a held press extending the selection by character.
func (w *windowRuntime) selectingCharacters(id string) bool {
	return w.interact.isCapturedID(id) && !w.interact.matchesSelectUnit(id)
}

// endSelecting follows the pointer letting go of id: if the platform was
// told it is still selecting in that field (TextInput.Selecting), the next
// frame is a full one, whose syncTextInput tells it the selection is made:
// letting go changes only paint state, and repainted frames still check
// text input when dirty.
func (w *windowRuntime) endSelecting(id string) {
	if w.endSelectingInternal(id) {
		w.markDirty()
	}
}

// fieldEdit returns the editing state of a text field, synchronized with
// the controlled prop carried by n (or numberState for NumberField).
func (w *windowRuntime) fieldEdit(n *node) *editState {
	if n == nil || n.id == "" {
		return nil
	}
	st := w.states[n.id]
	if st == nil {
		return nil
	}
	if st.edit == nil {
		cur := n.value
		var epoch uint64
		if n.tf != nil {
			epoch = n.tf.propEpoch
			if n.tf.number != nil && n.tf.number.state != nil {
				cur = n.tf.number.state.text
			}
		}
		st.edit = &editState{
			text:          cur,
			lastProp:      cur,
			lastPropEpoch: epoch,
			caret:         len(cur),
			anchor:        len(cur),
			epoch:         w.nextEditEpoch(),
			textRevision:  1,
		}
		return st.edit
	}
	w.syncEditWithNode(n, st.edit)
	return st.edit
}

// Window is a handle to an open window.
type Window struct{ rt *windowRuntime }

// ID returns the window's identifier used by the Agent protocol.
func (w *Window) ID() string { return w.rt.id }

// SetTitle changes the window title.
func (w *Window) SetTitle(title string) {
	if w == nil || w.rt == nil || w.rt.closed {
		return
	}
	w.rt.title = title
	if t := w.rt.titleBar; t != nil && t.standardHeight > 0 {
		w.rt.markDirty()
	}
	if w.rt.plat != nil {
		w.rt.plat.SetTitle(title)
	}
}

// Activate shows the window if it is hidden, restores it if it is
// minimized, brings it to the front and gives it keyboard focus (for
// example to show an already open Settings window again, or the main
// window from the tray). Window managers may only flash it.
//
// If the window is currently blocked by an active modal window, Activate
// redirects focus to the topmost blocking modal window instead.
func (w *Window) Activate() {
	if w == nil || w.rt == nil || w.rt.closed {
		return
	}
	rt := w.rt
	// Check existing modal blocks before unhiding so an already-blocked hidden
	// window cannot become visible when Activate is called.
	if blocker, ownFP := rt.modalBlock(); blocker != nil || ownFP {
		if blocker != nil && blocker != rt && !blocker.closed && !blocker.hidden && blocker.handle != nil {
			blocker.handle.Activate()
			return
		}
		if ownFP {
			if mw, ok := rt.plat.(platform.ModalWindow); ok {
				mw.ModalAttention()
			}
			return
		}
	}
	if rt.modality == WindowModalityWindow && rt.hasHiddenModalAncestor() {
		if rt.hidden {
			rt.hiddenByParent = true
		}
		return
	}
	wasHidden := rt.hidden
	rt.hiddenByParent = false
	var restoredChildren bool
	if wasHidden {
		rt.showSelfWithoutFocus()
		if !rt.closed && !rt.hidden {
			restoredChildren = rt.restoreChildrenHiddenByParent()
		}
		rt.app.syncModalState()
	}
	if rt.closed || rt.hidden || rt.app.gpuState == gpuStateFatal {
		return
	}
	// Re-check after restoring hidden children: unhiding a modal child blocks rt.
	if blocker, ownFP := rt.modalBlock(); blocker != nil || ownFP {
		if blocker != nil && blocker != rt && !blocker.closed && !blocker.hidden && blocker.handle != nil {
			blocker.handle.Activate()
			return
		}
		if ownFP {
			if mw, ok := rt.plat.(platform.ModalWindow); ok {
				mw.ModalAttention()
			}
			return
		}
	}
	if rt.hasWebCards() {
		rt.markDirty() // show alerts of WebViews answered while hidden
	}
	if rt.plat != nil {
		if (!wasHidden || restoredChildren) && !rt.closed && !rt.hidden {
			rt.plat.Activate()
		}
		return
	}
	rt.platHidden = false
	rt.headlessReqs = nil
	rt.resumeScrollbars()
	rt.resumeDelayWake()
	rt.app.reconcileAnimatedWakes()
	rt.resumeSurfaceRetry()
	if rt.closed {
		return
	}
	if rt.winState.value == WindowStateMinimized {
		rt.applyWindowState(normalizeRestorableState(rt.restoreState))
	}
	rt.app.activateHeadlessRuntime(rt)
}

// Hide hides the window without closing it: its views, state and tasks
// stay, frames are still built for Agents (nothing is drawn) and it still
// counts as open (SetQuitOnLastWindowClosed). Activate shows it again. On
// macOS a window in full screen leaves it first.
//
// Visible child windows (including modal subtrees) are hidden along with the
// parent and restored when the parent is activated again.
func (w *Window) Hide() {
	if w == nil || w.rt == nil || w.rt.isClosingOrClosed() {
		return
	}
	rt := w.rt
	rt.hiddenByParent = false
	if rt.hidden {
		return
	}
	// Pre-order logical hide, then unblock external ancestors before native
	// hiding, then pre-order platform or headless hide completion.
	var buf [4]pendingHideWindow
	pending := rt.prepareHideSubtree(buf[:0])
	rt.app.syncModalState()
	for _, item := range pending {
		item.rt.finishHidePlatform(item.hideGen)
	}
}

// setActive updates the selection palette, WindowActive subscribers and
// OnActiveChange callback when the window activation changes.
func (w *windowRuntime) setActive(active bool) {
	if w.closed || w.rechecking {
		return
	}
	w.tipSuspended = !active
	if !active {
		w.imeCommitPending = false
		w.scheduleTooltip("")
		plan := w.retireAllInternal(retireDeactivate)
		w.applyTeardownPaintOnly(&plan)
	}
	if w.winActive.value == active {
		return
	}
	w.winActive.setWithCause(active, causeWindowActive)
	if active {
		w.app.refreshCalendarZone()
	} else {
		w.leaveDateSegment(w.focusedNode(), "")
	}
	if w.selectionOwner != "" || w.hasDrawnWindowControls() {
		w.markDirty()
	}
	if w.onActiveChange != nil {
		w.onActiveChange(&Cx{w: w, view: w.root})
		w.afterHandler(w.root, causeWindow, "active")
	}
}

// Visible reports whether the window is open and not hidden (Hide,
// WindowOptions.Hidden). A minimized or covered window is visible.
func (w *Window) Visible() bool { return !w.rt.closed && !w.rt.hidden }

// Announce speaks message through the system's assistive technology without
// mutating the semantic tree, advancing semRev or requesting a frame. Valid
// politeness levels are LivePolite and LiveAssertive; empty messages, LiveOff
// and closed, hidden or detached windows are no-ops. Announce must be called
// on the UI thread from an event handler, action handler or App.Post callback;
// calling it during Render or Build reports a build error and discards the
// announcement.
func (w *Window) Announce(message string, politeness LiveRegion) {
	if w == nil || w.rt == nil {
		return
	}
	w.rt.announce(message, politeness)
}

func (w *windowRuntime) announce(message string, politeness LiveRegion) {
	// Mute verification reruns and incremental replay clones across the whole
	// App before checking caller build state or target window eligibility.
	if w.rechecking || w.verifying() || w.app != nil && w.app.values != nil && w.app.values.phase == valueAppCheck {
		return
	}
	building, b := w.building || w.activeBuilder != nil, w.activeBuilder
	if w.app != nil {
		var rechecking, verifying bool
		w.app.eachRuntime(func(win *windowRuntime) {
			if win.rechecking || win.verifying() {
				rechecking = true
				return
			}
			if win.building || win.activeBuilder != nil {
				building = true
				if b == nil {
					b = win.activeBuilder
				}
			}
			verifying = verifying || win.verify != nil
		})
		if rechecking || (!building && verifying && w.app.values != nil && w.app.values.phase == valueAppFrame) {
			return
		}
	}
	if building {
		if b != nil {
			b.errorf("Announce cannot be called while building a frame")
		} else if w.app != nil {
			w.app.reportError(errors.New("ui: Announce cannot be called while building a frame"))
		}
		return
	}
	if w.detached || w.closed || w.hidden || message == "" || (politeness != LivePolite && politeness != LiveAssertive) {
		return
	}
	if w.plat != nil {
		if announcer, ok := w.plat.(platform.Announcer); ok {
			announcer.Announce(message, politeness == LiveAssertive)
			return
		}
		if w.app != nil && w.app.plat != nil {
			return
		}
	}
	if w.app != nil && w.app.plat == nil {
		if w.app.headlessAnnouncements == nil {
			w.app.headlessAnnouncements = make(map[*windowRuntime][]Announcement)
		}
		w.app.headlessAnnouncements[w] = append(w.app.headlessAnnouncements[w], Announcement{
			Message:    message,
			Politeness: politeness,
		})
	}
}

// Context returns a context canceled automatically when this window closes.
func (w *Window) Context() context.Context {
	if w == nil || w.rt == nil || w.rt.detached || w.rt.closed {
		return canceledContext
	}
	return w.rt.ctx
}

// Close closes the window without asking OnCloseRequest. Any descendant child
// windows are closed first in post-order.
func (w *Window) Close() {
	if w == nil || w.rt == nil {
		return
	}
	if !w.rt.app.checkCanMutateLifecycle("Window.Close") {
		return
	}
	if w.rt.closed {
		return
	}
	w.rt.closeTree()
}

func (w *windowRuntime) cancelContext() {
	w.scheduleTooltip("")
	if w.cancel != nil {
		w.cancel()
	}
}

func (w *windowRuntime) closeRuntime() {
	if w.closed {
		return
	}
	parent := w.parent
	wasModal := w.modality != WindowModalityNone && !w.hidden
	parentClosing := parent != nil && parent.isClosingOrClosed()
	w.unblockingForClose = true
	// If closed directly by the platform (e.g. external destruction), ensure
	// descendants are still torn down in post-order before this parent finishes.
	if len(w.children) > 0 {
		w.closeChildrenPostOrder()
	}
	w.cancelOwnedFilePanels()
	finalState := w.winState.value
	if gw, ok := w.plat.(platform.GeometryWindow); ok {
		w.syncGeometryFromPlatform()
		if st := WindowState(gw.State()); st <= WindowStateMinimized && st != finalState {
			if st == WindowStateMinimized {
				w.restoreState = normalizeRestorableState(finalState)
			} else {
				w.restoreState = normalizeRestorableState(st)
			}
			finalState = st
		}
	}
	w.geometryDirty = false
	w.headlessReqs = nil
	w.dropPendingInputs()
	w.pendingInputContinueQueued = false
	w.imeCommitPending = false
	w.activeCancelMask = 0
	w.activeDispatchAborted = false
	if p := w.trayPanel; p != nil {
		p.showPhase = trayShowIdle
		p.pendingClose = nil
	}
	plan := w.retireAllInternal(retireClose)
	if plan.dragLeave != nil {
		leave := plan.dragLeave
		plan.dragLeave = nil
		w.dispatchFrozenDragLeave(leave)
	}
	if len(w.lastHosts) > 0 {
		w.syncHosts(nil)
	}
	if w.app.executor == nil || !w.app.executor.deferConfigure() {
		w.releaseHostImages(w.hostImages)
	}
	w.clearHostFrames()
	w.clearPendingHostIMEs()
	w.discardQueuedPostCommit()
	w.modalGates = 0
	w.clearModalQueue()
	if w.app != nil && w.app.modalSync.pendingHeadlessActivate == w {
		w.app.modalSync.pendingHeadlessActivate = nil
	}
	w.pendingModalDismiss = false
	w.hostImages, w.nextHostImages = nil, nil
	w.hosts = nil
	w.hostOrder = nil
	w.dropSourceImages()
	w.dropVectorIcons()
	w.cancelTasks(nil)
	w.cancelContext()
	w.closed = true
	w.resetPathDerivedCache()
	w.discardPaths()
	w.clearFrameCallbacks()
	w.detachFromParent()
	clear(w.children)
	w.children = nil
	w.closeValues()
	w.app.cancelWindowMotionSettlers(w)
	w.app.reconcileAnimatedWakes()
	w.stopDelayWakeTimer()
	w.delayWakePending = false
	w.stopOccludedAnimTimer()
	w.animThrottledPending = false
	if finalState != w.winState.value {
		w.winState.setWithCause(finalState, causeWindowState)
	}
	if w.winActive.value {
		w.winActive.setWithCause(false, causeWindowActive)
	}
	w.stopScrollbarTimer()
	w.scrollCommands, w.scrollMotions = nil, nil
	w.scrollbarFlashes = nil
	clear(w.builtinTextMenus)
	w.builtinTextMenus = nil
	w.stopOcclusionRetries()
	w.stopSurfaceRetry()
	w.keyed, w.keyedUses, w.retiredKeys = nil, nil, nil
	w.layerComponents, w.newComponents, w.componentSites = nil, nil, nil
	w.clearStagedCandidatesOnClose()
	w.skipSlots, w.stagedSkips = nil, nil
	w.forEaches, w.stagedForEaches = nil, nil
	w.managedComponents, w.componentChildren, w.retiredChildren, w.dynamicComponents, w.newDynamicBuilds = nil, nil, nil, nil, nil
	w.interPass, w.deferredErrs, w.compTx, w.frameTx = nil, nil, nil, nil
	w.motionStageScratch, w.interPassScratch, w.compTxScratch, w.frameTxScratch = nil, nil, nil, nil
	w.activeStyleWatches = nil
	w.dropRefs()
	if w.app == nil || w.app.allExecutorsStopped() {
		if owner, ok := w.plat.(platform.OffThreadSurfaceOwner); ok {
			owner.SetOffThreadSurface(false)
		}
		w.offThreadSurface = false
	}
	var releaseDestroy func()
	if dd, ok := w.plat.(platform.DeferredDestroy); ok {
		releaseDestroy = dd.HoldDestroy()
	}
	if w.app.executor != nil {
		if w.app.executor.deferConfigure() && releaseDestroy == nil {
			if !w.app.executor.stopWindowBounded(w, boundedWindowStopTimeout) {
				if ss, ok := w.app.plat.(platform.ShutdownSafety); ok {
					ss.MarkRenderThreadAbandoned()
				}
			}
		} else {
			w.app.executor.closeWindow(w, releaseDestroy)
		}
	} else {
		if w.surface != nil {
			w.surface.Close()
			w.surface = nil
		}
		if releaseDestroy != nil {
			releaseDestroy()
		}
	}
	w.stopFeedbackExpireTimer()
	if frameMetricsEnabled && (w.app.executor == nil || !w.app.executor.deferConfigure() || releaseDestroy == nil) {
		w.metricCloseWindow()
	}
	w.drainWaiters(false, true)
	var notifyClosedTrayPanel *trayPanel
	if p := w.trayPanel; p != nil && p.rt == w {
		p.rt = nil
		p.plat = nil
		if p.open {
			p.open = false
			notifyClosedTrayPanel = p
		}
	}
	if w.trayPanel != nil {
		w.app.untrackClosingTrayPanel(w)
	}
	w.app.windowClosed(w)
	if w.onClosed != nil {
		w.onClosed()
	}
	if wasModal && parent != nil && !parentClosing && !w.app.quitting && w.app.gpuState != gpuStateFatal &&
		!parent.closed && !parent.hidden && !parent.isClosingOrClosed() && !parent.isModalBlocked() && parent.handle != nil {
		parent.handle.Activate()
	}
	if notifyClosedTrayPanel != nil && notifyClosedTrayPanel.opts.OnOpenChange != nil {
		notifyClosedTrayPanel.opts.OnOpenChange(false)
		if !w.app.quitting && w.app.gpuState != gpuStateFatal {
			w.app.invalidateRoots()
		}
	}
}

// publishesAX reports whether frames carry an accessibility tree: the
// platform publishes one (D117).
func (w *windowRuntime) publishesAX() bool {
	return w.plat != nil && w.plat.PublishesAccessibility()
}

// axMatches reports whether f has an accessibility tree exactly when frames
// need one. A frame painted again shares f's semantics, so it cannot be
// painted from a frame built for another platform.
func (w *windowRuntime) windowLogicalSize() Size {
	height := w.height
	if w.titleBar != nil {
		height = max(0, height-w.titleBar.standardHeight)
	}
	return Size{Width: w.width, Height: height}
}

func (w *windowRuntime) axMatches(f *frame) bool { return (f.ax != nil) == w.publishesAX() }

type interPassRecord struct {
	dirtyViews         map[*viewEntry]struct{}
	dirtyComponents    map[componentUse]struct{}
	dirtyRowViews      map[*viewEntry]struct{}
	dirtyRowComps      map[componentUse]struct{}
	states             map[string]*elemState
	needsFrame         bool
	externalNeedsFrame bool
	suppressExternal   bool
	repaintOnly        bool
}

func (p *interPassRecord) noteDirtyView(e *viewEntry) {
	if e == nil {
		return
	}
	if p.dirtyViews == nil {
		p.dirtyViews = make(map[*viewEntry]struct{})
	}
	p.dirtyViews[e] = struct{}{}
	p.needsFrame = true
}

func (p *interPassRecord) noteDirtyComponent(e *viewEntry, comp Element) {
	if e == nil || comp == nil {
		return
	}
	if p.dirtyComponents == nil {
		p.dirtyComponents = make(map[componentUse]struct{})
	}
	p.dirtyComponents[componentUse{e, comp}] = struct{}{}
	p.needsFrame = true
}

func (p *interPassRecord) noteDirtyRowView(e *viewEntry) {
	if e == nil {
		return
	}
	if p.dirtyRowViews == nil {
		p.dirtyRowViews = make(map[*viewEntry]struct{})
	}
	p.dirtyRowViews[e] = struct{}{}
	p.needsFrame = true
}

func (p *interPassRecord) noteDirtyRowComp(e *viewEntry, comp Element) {
	if e == nil || comp == nil {
		return
	}
	if p.dirtyRowComps == nil {
		p.dirtyRowComps = make(map[componentUse]struct{})
	}
	p.dirtyRowComps[componentUse{e, comp}] = struct{}{}
	p.needsFrame = true
}

func (p *interPassRecord) noteState(id string, st *elemState) {
	if st == nil {
		return
	}
	if p.states == nil {
		p.states = make(map[string]*elemState)
	}
	p.states[id] = st
}

func (p *interPassRecord) noteMarkDirty() {
	p.needsFrame = true
	if !p.suppressExternal {
		p.externalNeedsFrame = true
	}
	p.repaintOnly = false
}

func (p *interPassRecord) notePairedMarkDirty() {
	p.needsFrame = true
	p.repaintOnly = false
}

func (p *interPassRecord) notePaintFrame() {
	if !p.needsFrame {
		p.repaintOnly = true
	}
	p.needsFrame = true
}

func (p *interPassRecord) reset() {
	if p == nil {
		return
	}
	clear(p.dirtyViews)
	clear(p.dirtyComponents)
	clear(p.dirtyRowViews)
	clear(p.dirtyRowComps)
	clear(p.states)
	p.needsFrame = false
	p.externalNeedsFrame = false
	p.suppressExternal = false
	p.repaintOnly = false
}

func (w *windowRuntime) acquireInterPass() *interPassRecord {
	p := w.interPassScratch
	if p == nil {
		p = &interPassRecord{}
		w.interPassScratch = p
	}
	p.reset()
	return p
}

func (w *windowRuntime) acquireMotionStage(pruneShared, consumeRelease bool) *motionStage {
	s := w.motionStageScratch
	if s == nil {
		s = &motionStage{}
		w.motionStageScratch = s
	}
	s.reset(pruneShared, consumeRelease)
	return s
}

func (w *windowRuntime) deferError(err error) {
	if err != nil {
		w.deferredErrs = append(w.deferredErrs, err)
	}
}

func (w *windowRuntime) takeDeferredErrs() []error {
	if len(w.deferredErrs) == 0 {
		return nil
	}
	out := w.deferredErrs
	w.deferredErrs = nil
	return out
}

func (w *windowRuntime) resetBuildCaches() {
	for _, group := range w.dynamicComponents {
		for use := range group {
			w.newComponents = append(w.newComponents, use)
		}
	}
	if len(w.dynamicComponents) != 0 {
		clear(w.dynamicComponents)
	}
	if len(w.newDynamicBuilds) != 0 {
		clear(w.newDynamicBuilds)
		w.newDynamicBuilds = w.newDynamicBuilds[:0]
	}
	w.live = liveLedger{gen: w.live.gen, overflow: true}

	for _, e := range w.views {
		w.clearViewBuild(e)
		for c, r := range e.comps {
			if r.build != nil {
				w.staleView(r.build)
				r.build = nil
				e.comps[c] = r
			}
		}
	}
	w.clearCommittedSlotCaches()
	for _, st := range w.states {
		st.scroller = nil
		st.staleReaders()
	}
	for _, s := range w.fresh {
		if s.cur == nil && s.alt == nil && w.slots[s.key] == s {
			w.releaseSlot(s)
		}
	}
	clear(w.fresh)
	w.fresh = w.fresh[:0]
	if cap(w.dropBuf) > 0 {
		clear(w.dropBuf[:cap(w.dropBuf)])
		w.dropBuf = w.dropBuf[:0]
	}
	if cap(w.memoDeps) > 0 {
		clear(w.memoDeps[:cap(w.memoDeps)])
		w.memoDeps = w.memoDeps[:0]
	}
	if cap(w.memoInner) > 0 {
		clear(w.memoInner[:cap(w.memoInner)])
		w.memoInner = w.memoInner[:0]
	}
	w.resetPathDerivedCache()
}

func (w *windowRuntime) replayInterPass(ip *interPassRecord) {
	if ip == nil {
		return
	}
	for id, st := range ip.states {
		if w.states[id] == nil && st != nil {
			w.states[id] = st
		}
	}
	hadInvalidation := ip.needsFrame
	for e := range ip.dirtyViews {
		if w.views[e.view] == e {
			w.dirtyView(e)
			hadInvalidation = true
		}
	}
	for use := range ip.dirtyComponents {
		if e := use.owner; e != nil && w.views[e.view] == e {
			w.dirtyComponentSource(e.view, use.component, "", causeEvent)
			hadInvalidation = true
		}
	}
	for e := range ip.dirtyRowViews {
		if w.views[e.view] == e {
			hadInvalidation = true
		}
	}
	for use := range ip.dirtyRowComps {
		if e := use.owner; e != nil && w.views[e.view] == e {
			if _, ok := e.comps[use.component]; ok {
				hadInvalidation = true
			}
		}
	}
	if hadInvalidation {
		w.markDirty()
	}
}

type compTxEntry struct {
	outer  *viewBuildCache
	output uint64
}

type compCommitState struct {
	pending      map[componentUse]compTxEntry
	overwritten  map[componentUse]compTxEntry
	trackedOuter map[componentUse]compTxEntry
	cleared      map[componentUse]struct{}
}

func isSpecialCompSlot(c Element) bool {
	switch c.(type) {
	case *skipSlot, *forEachSlot, *forEachRowComp:
		return true
	default:
		return false
	}
}

func (w *windowRuntime) ensureCompTx() *compCommitState {
	if w.compTx == nil {
		tx := w.compTxScratch
		if tx == nil {
			tx = &compCommitState{}
			w.compTxScratch = tx
		}
		tx.reset()
		w.compTx = tx
	}
	return w.compTx
}

func (tx *compCommitState) reset() {
	clear(tx.pending)
	clear(tx.overwritten)
	clear(tx.trackedOuter)
	clear(tx.cleared)
}

func (w *windowRuntime) resetCompTx() {
	if w.compTx != nil {
		w.compTx.reset()
		w.compTx = nil
	}
}

func (w *windowRuntime) clearStagedCandidatesOnClose() {
	for _, s := range w.stagedForEaches {
		if s == nil {
			continue
		}
		e := s.slotKey.owner
		validOwner := e != nil && w.views[e.view] == e
		for _, row := range s.stagedAdded {
			if row == nil {
				continue
			}
			if validOwner && (!s.committedValid || s.stagedFresh || s.committedByKey[row.key] != row) {
				delete(e.comps, row.comp)
			}
			row.clearStaged()
		}
		for _, row := range s.stagedRows {
			if row != nil {
				row.clearStaged()
			}
		}
		for _, row := range s.committedRows {
			if row != nil {
				row.clearStaged()
			}
		}
		if !s.committedValid || s.stagedFresh {
			delete(w.forEaches, s.slotKey)
			if validOwner {
				delete(e.comps, s)
			}
		} else if validOwner {
			for _, row := range s.committedRows {
				if row == nil {
					continue
				}
				if row.committedBuilt.output != 0 {
					restored := row.committedBuilt
					restored.build = nil
					e.comps[row.comp] = restored
				} else {
					delete(e.comps, row.comp)
				}
			}
			if s.hasSavedBuilt {
				restored := s.savedBuilt
				restored.build = nil
				e.comps[s] = restored
			} else if s.committedBuilt.output != 0 {
				restored := s.committedBuilt
				restored.build = nil
				e.comps[s] = restored
			} else {
				delete(e.comps, s)
			}
		}
		s.clearStaged()
	}
	w.stagedForEaches = nil
	for _, s := range w.stagedSkips {
		if s == nil {
			continue
		}
		e := s.slotKey.owner
		validOwner := e != nil && w.views[e.view] == e
		if !s.committedValid || s.stagedFresh {
			delete(w.skipSlots, s.slotKey)
			if validOwner {
				delete(e.comps, s)
			}
		} else {
			s.active = s.committedEl
			if validOwner {
				if s.committedComp.output != 0 {
					restored := s.committedComp
					restored.build = nil
					e.comps[s] = restored
				} else {
					delete(e.comps, s)
				}
			}
		}
		s.clearStaged()
	}
	w.stagedSkips = nil
}

func (w *windowRuntime) clearCommittedSlotCaches() {
	for _, s := range w.forEaches {
		if s == nil {
			continue
		}
		if s.committedBuilt.build != nil {
			w.staleView(s.committedBuilt.build)
			s.committedBuilt.build = nil
		}
		for _, row := range s.committedRows {
			if row == nil {
				continue
			}
			if row.committedCache != nil {
				w.staleView(row.committedCache)
				row.committedCache = nil
			}
			if row.committedBuilt.build != nil {
				w.staleView(row.committedBuilt.build)
				row.committedBuilt.build = nil
			}
			row.committedNode = nil
			row.stagedNode = nil
			row.stagedCache = nil
		}
	}
	for _, s := range w.skipSlots {
		if s == nil {
			continue
		}
		if s.committedComp.build != nil {
			w.staleView(s.committedComp.build)
			s.committedComp.build = nil
		}
	}
}

func (w *windowRuntime) clearComponentLifecycleOnClose() {
	w.clearStagedCandidatesOnClose()
	w.clearCommittedSlotCaches()
	for _, s := range w.forEaches {
		if s != nil {
			s.savedBuilt.build = nil
		}
	}
	for _, s := range w.skipSlots {
		if s != nil {
			s.committedTwin = nil
		}
	}
	w.resetCompTx()
	w.newComponents = nil
	w.dynamicComponents = nil
	w.newDynamicBuilds = nil
	w.managedComponents = nil
	w.componentChildren = nil
	w.retiredChildren = nil
	w.layerComponents = nil
	w.componentSites = nil
	w.forEaches = nil
	w.stagedForEaches = nil
	w.skipSlots = nil
	w.stagedSkips = nil
	w.notifyTwins = nil
	w.notifyReported = nil
	w.notifyUnstable = nil
	w.compTwins = nil
	w.compOrders = nil
	w.motionStageScratch = nil
	w.interPassScratch = nil
	w.compTxScratch = nil
	w.frameTx = nil
	w.frameTxScratch = nil
	w.activeStyleWatches = nil
}

func (w *windowRuntime) isCompCleared(e *viewEntry, c Element) bool {
	tx := w.compTx
	if tx == nil || len(tx.cleared) == 0 {
		return false
	}
	_, ok := tx.cleared[componentUse{e, c}]
	return ok
}

func (w *windowRuntime) recordCompCleared(e *viewEntry, c Element) {
	tx := w.ensureCompTx()
	if tx.cleared == nil {
		tx.cleared = make(map[componentUse]struct{})
	}
	tx.cleared[componentUse{e, c}] = struct{}{}
}

func (w *windowRuntime) recordCompPending(e *viewEntry, c Element, entry compTxEntry) {
	tx := w.ensureCompTx()
	use := componentUse{e, c}
	if tx.pending == nil {
		tx.pending = make(map[componentUse]compTxEntry)
	}
	tx.pending[use] = entry
	delete(tx.overwritten, use)
	delete(tx.trackedOuter, use)
}

func (w *windowRuntime) recordCompOverwritten(e *viewEntry, c Element, entry compTxEntry) {
	tx := w.ensureCompTx()
	use := componentUse{e, c}
	if tx.overwritten == nil {
		tx.overwritten = make(map[componentUse]compTxEntry)
	}
	tx.overwritten[use] = entry
	delete(tx.pending, use)
	delete(tx.trackedOuter, use)
}

func (w *windowRuntime) recordCompTrackedOuter(e *viewEntry, c Element, entry compTxEntry) {
	tx := w.ensureCompTx()
	if tx.trackedOuter == nil {
		tx.trackedOuter = make(map[componentUse]compTxEntry)
	}
	tx.trackedOuter[componentUse{e, c}] = entry
}

func (w *windowRuntime) compTxKeptInFinalPass(use componentUse, output uint64) bool {
	tx := w.compTx
	if tx == nil {
		return false
	}
	for _, m := range [...]map[componentUse]compTxEntry{tx.pending, tx.overwritten, tx.trackedOuter} {
		if entry, ok := m[use]; ok && entry.output == output && entry.outer != nil && entry.outer.used == w.passSeq {
			return true
		}
	}
	return false
}

func (w *windowRuntime) compTxReachedFinal(r builtComponent, entry compTxEntry, pass uint64) bool {
	return r.seenPass == pass || (entry.outer != nil && entry.outer.used == pass)
}

func (w *windowRuntime) settleCompTx(entries map[componentUse]compTxEntry, pass uint64) {
	for use, entry := range entries {
		e := use.owner
		if e == nil || !e.committed || w.views[e.view] != e {
			continue
		}
		r, ok := e.comps[use.component]
		if !ok || r.output != entry.output {
			continue
		}
		if w.compTxReachedFinal(r, entry, pass) {
			r.committed = true
			r.overwritten = false
		} else {
			r.committed = false
			r.overwritten = false
		}
		e.comps[use.component] = r
	}
}

func (w *windowRuntime) commitCompTx(f *frame) {
	tx := w.compTx
	if tx == nil || f == nil {
		return
	}
	pass := f.pass
	w.settleCompTx(tx.pending, pass)
	w.settleCompTx(tx.overwritten, pass)

	var activeDyn map[componentUse]struct{}
	if len(w.dynamicComponents) != 0 && (len(tx.trackedOuter) != 0 || len(tx.pending) != 0 || len(tx.overwritten) != 0) {
		activeDyn = make(map[componentUse]struct{})
		for outer, group := range w.dynamicComponents {
			if outer == nil || !outer.current(w) {
				continue
			}
			for use := range group {
				activeDyn[use] = struct{}{}
			}
		}
	}
	resetTracked := func(entries map[componentUse]compTxEntry) {
		for use, entry := range entries {
			e := use.owner
			if e == nil || !e.committed || w.views[e.view] != e {
				continue
			}
			r, ok := e.comps[use.component]
			if !ok || !r.tracked || r.output != entry.output {
				continue
			}
			if w.isManagedComponent(e, use.component) {
				continue
			}
			if _, ok := activeDyn[use]; ok {
				continue
			}
			r.tracked = false
			e.comps[use.component] = r
		}
	}
	resetTracked(tx.trackedOuter)
	resetTracked(tx.pending)
	resetTracked(tx.overwritten)
	w.resetCompTx()
}

func (w *windowRuntime) dirtyOverwrittenComponents() {
	tx := w.compTx
	if tx == nil || len(tx.overwritten) == 0 {
		return
	}
	for use, entry := range tx.overwritten {
		e, c := use.owner, use.component
		if e == nil || !e.committed || w.views[e.view] != e {
			continue
		}
		r, ok := e.comps[c]
		if !ok || r.output != entry.output {
			continue
		}
		if !r.dirty {
			r.dirty = true
			e.comps[c] = r
		}
	}
}

func (w *windowRuntime) rollbackFailedFullBuild(ip *interPassRecord, discardErrs bool) {
	w.discardVersions()
	w.rollbackScrolls()
	w.rollbackSkipSlots()
	w.rollbackForEaches()
	w.rollbackValueReads()
	if !w.closed {
		w.restoreCandidateFocus(w.frameTx)
	}
	if w.frameTx != nil {
		w.frameTx.reset()
		w.frameTx = nil
	}
	w.layoutStale = true
	w.discardEditorMeasurements()
	w.resetLayoutTrees()
	w.nextGen()
	w.resetBuildCaches()
	if w.closed {
		w.needsFrame = false
		w.clearComponentLifecycleOnClose()
		if discardErrs {
			w.takeDeferredErrs()
		}
		return
	}
	if len(w.newComponents) != 0 {
		seen := make(map[componentUse]struct{}, len(w.newComponents))
		dst := w.newComponents[:0]
		for _, use := range w.newComponents {
			if use.owner == nil || w.views[use.owner.view] != use.owner {
				continue
			}
			if _, ok := use.owner.comps[use.component]; !ok {
				continue
			}
			if _, dup := seen[use]; dup {
				continue
			}
			seen[use] = struct{}{}
			dst = append(dst, use)
		}
		clear(w.newComponents[len(dst):])
		w.newComponents = dst
	}
	if tx := w.compTx; tx != nil {
		tx.trackedOuter = nil
		for use, entry := range tx.pending {
			if use.owner == nil || w.views[use.owner.view] != use.owner {
				delete(tx.pending, use)
				continue
			}
			if r, ok := use.owner.comps[use.component]; !ok || r.output != entry.output {
				delete(tx.pending, use)
				continue
			}
			entry.outer = nil
			tx.pending[use] = entry
		}
		for use, entry := range tx.overwritten {
			entry.outer = nil
			tx.overwritten[use] = entry
		}
	}
	if discardErrs {
		w.takeDeferredErrs()
		return
	}
	if w.presented != nil {
		w.dirtyOverwrittenComponents()
		w.repaintBlocked = w.repaintBlocked || w.hasBlockingDirty()
	}
	w.replayInterPass(ip)
}

func (w *windowRuntime) hasUnconsumedInterPassDirty(ip *interPassRecord) bool {
	for e := range ip.dirtyViews {
		if w.views[e.view] == e && e.dirty {
			return true
		}
	}
	for e := range ip.dirtyRowViews {
		if w.views[e.view] == e && (e.dirty || (e.build != nil && e.build.stale)) {
			return true
		}
	}
	for use := range ip.dirtyComponents {
		if e := use.owner; e != nil && w.views[e.view] == e && e.comps[use.component].dirty {
			return true
		}
	}
	for use := range ip.dirtyRowComps {
		e := use.owner
		if e == nil || w.views[e.view] != e {
			continue
		}
		if r, ok := e.comps[use.component]; ok && (r.dirty || (r.build != nil && r.build.stale)) {
			return true
		}
	}
	return false
}

func (w *windowRuntime) finishSuccessInterPass(ip *interPassRecord) {
	if w.closed || ip == nil {
		return
	}
	if w.hasUnconsumedInterPassDirty(ip) || ip.externalNeedsFrame {
		w.markDirty()
		return
	}
	if w.app.values.hasPendingDerived() {
		w.requestDerivedFrame()
		return
	}
	if !w.needsFrame {
		w.paintOnly, w.paintIDs = false, nil
		w.repaint, w.values.repaint = false, false
	}
}
