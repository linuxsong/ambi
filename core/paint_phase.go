package core

import (
	"errors"
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type renderBridge struct {
	buffers       [2]*scene.Scene
	scrollbarSnap [2]presentedScrollbarSnapshot
	front         int
	visualStale   bool
	hasPresented  bool
}

func newRenderBridge() renderBridge {
	return renderBridge{
		buffers:     [2]*scene.Scene{{}, {}},
		visualStale: true,
	}
}

func (rb *renderBridge) workBuffer() *scene.Scene {
	return rb.buffers[1-rb.front]
}

func (rb *renderBridge) presentedScene() *scene.Scene {
	return rb.buffers[rb.front]
}

func (rb *renderBridge) workScrollbarSnap() *presentedScrollbarSnapshot {
	return &rb.scrollbarSnap[1-rb.front]
}

func (rb *renderBridge) presentedScrollbars() *presentedScrollbarSnapshot {
	return &rb.scrollbarSnap[rb.front]
}

func (rb *renderBridge) swap() {
	rb.front = 1 - rb.front
	rb.visualStale = false
}

type framePipeline struct {
	win                            *Window
	tree                           *treeStore
	rootEl                         Element
	lifecycle                      lifecycleHub
	dirtyScrollPrev                []NodeID
	dirtyPinnedPrev                []NodeID
	pinnedRowSyncCalls             uint64
	lastPinnedSemScale             float32
	layoutScratch                  []layout.NodeID
	ovScratch                      overlayScratch
	handleIndex                    frameHandleIndex
	postLayoutScratch              postLayoutScratch
	overflowCommit                 overflowCommitScratch
	fonts                          *text.FontSystem
	render                         renderBridge
	scrollbar                      scrollbarPaintState
	canvasImages                   canvasImageTracker
	paths                          *pathCache
	pendingCheckPanic              *pendingCheckPanic
	pendingCanvasSubLog            []*nodeSubscriber
	pendingCanvasAnimLog           []NodeID
	pendingCanvasDelayLog          []canvasDelayEntry
	pendingDrawnCanvasLog          []NodeID
	drawnCanvasIDs                 map[NodeID]struct{}
	nextDrawnCanvasIDs             map[NodeID]struct{}
	pendingCanvasRecordings        []pendingCanvasRec
	committedCanvasTape            map[string]*canvasSceneRecording
	verifyCanvasAnimIDs            map[NodeID]struct{}
	verifyCanvasDelayWakes         map[NodeID]time.Time
	canvasPaintTxActive            bool
	counters                       corebridge.FrameCounters
	paintRC                        paintReadCtx
	styleScratch                   resolvedStyle
	viewWidth                      float32
	viewHeight                     float32
	viewScale                      float32
	physWidth                      int
	physHeight                     int
	now                            time.Time
	lastFrameNow                   time.Time
	hasCommittedFrame              bool
	manualClock                    bool
	verifyIncremental              bool
	oracle                         *frameOracleRun
	lastVerifyErr                  error
	firstVerifyErr                 error
	layoutScale                    float32
	lastWidth                      float32
	lastHeight                     float32
	lastScale                      float32
	lastPhysW                      int
	lastPhysH                      int
	lastPaintedFocusRing           paintedFocusRingTarget
	lastPaintedFocusRingSuppressed bool
	frameGen                       uint64
	presentedGen                   uint64
	hasEverPresented               bool
	lastPaintedSelSig              uint64
	paintPhys                      physEffectState
	verifyOnly                     bool
	producingFrame                 bool
	layoutResetInPaint             bool
	overlayUnmountedInPaint        bool
	focusWithinClearedInPaint      bool
	pendingBindingsSync            bool
	frameRecoveryRounds            uint8
	publishScratch                 framePublishScratch
	styleTx                        styleFrameTx
	overlayTx                      overlayPublishTx
	beforePublishStepHook          func(int)
}

func newFramePipeline(tree *treeStore, fonts *text.FontSystem) *framePipeline {
	if tree == nil {
		tree = newTreeStore(newInitializedApp())
	}
	if tree.layout == nil {
		tree.layout = layout.NewTree()
	}
	if fonts == nil {
		var (
			fs  *text.FontSystem
			err error
		)
		if tree.app != nil {
			fs, err = tree.app.ensureFontsWithLocale(false, fontLocaleRequest{})
		} else {
			fs, err = text.NewFontSystem(text.Options{System: false})
		}
		if err != nil {
			panic(err)
		}
		fonts = fs
	}
	p := &framePipeline{
		tree:   tree,
		fonts:  fonts,
		render: newRenderBridge(),
		scrollbar: scrollbarPaintState{
			drawableAxes:     make(map[NodeID]uint8),
			nextDrawableAxes: make(map[NodeID]uint8),
		},
	}
	tree.pipeline = p
	return p
}

func newVerifyFramePipeline(tree *treeStore, fonts *text.FontSystem) *framePipeline {
	if tree == nil {
		tree = newVerifyTreeStore(newInitializedApp())
	} else {
		tree.arena.isVerifyArena = true
	}
	p := newFramePipeline(tree, fonts)
	p.verifyOnly = true
	p.scrollbar.verifyAnimIDs = make(map[NodeID]struct{})
	p.scrollbar.verifyAutoHideTracked = make(map[NodeID]struct{})
	return p
}

func (p *framePipeline) checkWritablePhase(op string) {
	if p != nil && p.tree != nil && p.tree.app.isVerifyReadOnly() && !p.verifyOnly {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
}

func (p *framePipeline) shouldTrackPhase() bool {
	return p != nil && p.tree != nil && p.tree.app != nil && !p.verifyOnly && !p.tree.app.isVerifyReadOnly()
}

func (p *framePipeline) oracleNow() time.Time {
	if p == nil {
		return time.Time{}
	}
	if p.hasCommittedFrame {
		return p.lastFrameNow
	}
	return p.now
}

func (p *framePipeline) needsAnimationFrame() bool {
	if p == nil || p.win == nil || !p.win.animating() {
		return false
	}
	return !p.manualClock || !p.hasCommittedFrame || !p.now.Equal(p.lastFrameNow)
}

func (p *framePipeline) prepareAnimationConsumersForFrame() {
	if !p.verifyOnly {
		p.tree.flushDueDelayWakes(p.now, true)
	}
	if p.verifyOnly || !p.tree.isLiveAnimTree() || !p.tree.anim.hasAnyConsumers() {
		return
	}
	if !p.hasCommittedFrame || !p.now.Equal(p.lastFrameNow) {
		p.tree.markAnimationConsumersDirty()
	}
}

func (p *framePipeline) liveApp() *App {
	if p == nil || p.verifyOnly || p.tree == nil {
		return nil
	}
	return p.tree.app
}

func (p *framePipeline) flushLiveOverflowStateWakes() {
	if app := p.liveApp(); app != nil {
		app.flushOverflowStateWakes()
	}
}

func (p *framePipeline) liveOpenWindow() *Window {
	if p == nil || p.verifyOnly || p.win == nil || p.win.closed {
		return nil
	}
	return p.win
}

func (p *framePipeline) runSyncFrame(rootEl Element, width, height, scale float32) {
	completed := false
	var semPubBefore uint64
	if p != nil && p.tree != nil {
		semPubBefore = p.tree.sem.publishSeq
	}
	defer func() {
		if completed {
			p.flushLiveOverflowStateWakes()
			return
		}
		if p != nil && !p.verifyOnly {
			wakeOnUnwindSafe(p.win, p.liveApp(), false)
		}
	}()
	p.runSyncFrameBody(rootEl, width, height, scale)
	if w := p.liveOpenWindow(); w != nil {
		w.drainPendingInsets()
	}
	p.flushLiveOverflowStateWakes()
	if w := p.liveOpenWindow(); w != nil && p.tree != nil && p.tree.sem.publishSeq != semPubBefore {
		w.app.notifyResolveWaitersIfIdle(w)
	}
	if w := p.liveOpenWindow(); w != nil {
		w.syncIMEAfterCommit()
		if w.ime.sync.syncDirty {
			w.wakeIfNeedsNextFrame()
		}
	}
	completed = true
	if w := p.liveOpenWindow(); w != nil {
		w.drainPendingInputsAtSafeExit()
	}
	if app := p.liveApp(); app != nil {
		app.flushDirtyCursors()
	}
}

func (p *framePipeline) runSyncFrameBody(rootEl Element, width, height, scale float32) {
	if p == nil || p.tree == nil {
		p.checkWritablePhase("runSyncFrame")
		return
	}
	if !p.verifyOnly {
		checkFrameStartAllowed(p.tree.app, p, "runSyncFrame")
	} else {
		p.checkWritablePhase("runSyncFrame")
	}
	p.prepareFrameRecoveryState()
	if !p.verifyOnly && p.win != nil {
		p.win.drainPendingInsets()
		if p.win.closed {
			p.clearPinnedFrameStateOnClose()
			return
		}
	}
	if !p.verifyOnly && !p.manualClock {
		p.now = time.Now()
	}
	scale = normalizeScale(scale)
	if !p.verifyOnly && p.win == nil {
		p.viewWidth = width
		p.viewHeight = height
		p.viewScale = scale
	}
	app := p.tree.app
	batched := p.shouldTrackPhase()
	completed := false
	if batched {
		tok := app.beginBatch()
		defer func() {
			app.endBatch(completed, tok)
		}()
	}
	var gen uint64
	var prevSem semPublishSnapshot
	semSaved := false
	if !p.verifyOnly {
		p.frameGen++
		gen = p.frameGen
		p.producingFrame = true
		defer func() {
			p.finishFrameSemantics(semSaved, gen, prevSem)
			p.producingFrame = false
			if p.win != nil {
				p.win.input.clearPreFrameSnapshots()
			}
			p.flushStaleCanvasImagesAfterOracle()
		}()
	}
	p.prepareAnimationConsumersForFrame()
	var preTree *treeStore
	var oracle *frameOracleRun
	verify := p.shouldVerifyIncremental()
	if verify {
		preTree = clonePreFrameTree(p.tree)
		oracle = &frameOracleRun{tape: newVerifyBuildTape()}
		p.oracle = oracle
		defer func() { p.oracle = nil }()
	}
	hiddenDismissEnqueued := false
	th := app.Theme()
	dir := p.tree.effectiveLayoutDir()
	vpChanged := width != p.lastWidth || height != p.lastHeight || scale != p.lastScale || p.physWidth != p.lastPhysW || p.physHeight != p.lastPhysH
	hadPendingBindingsSync := p.pendingBindingsSync
	presentSt := presentRestartState{
		vpChanged:     vpChanged,
		vpChangedEver: vpChanged,
		width:         width,
		height:        height,
		scale:         scale,
		baseTheme:     th,
		baseDir:       dir,
	}
	defer func() {
		if !presentSt.ponrReached {
			p.unwindPresentFailure(&presentSt)
			return
		}
		if !hiddenDismissEnqueued {
			p.enqueueOverlayHiddenDismissEvents(&presentSt, false)
		}
		p.tree.clearMigratedPrevOps()
	}()
	p.beginStyleAnimTx()
	p.beginOverlayPublishTx()
	p.tree.beginFrameReactiveTx()
	root := p.tree.rootNode()
	if root == nil || p.tree.rootSub.needsRun(app) || root.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		if !p.verifyOnly && p.win != nil {
			p.win.input.ensurePreFrameSnapshots(p.tree, p.now, false)
			p.win.ensurePreFrameFocusSnapshot(p.tree)
		}
		baseCx := p.tree.baseCx()
		baseCx.now = p.now
		var onErr func(func(error), error)
		if batched {
			onErr = p.enqueueBoundaryError
		}
		presentSt.phase1Started = true
		st := p.tree.runRootPhase1Internal(p, rootEl, baseCx, false, onErr, p.oracle, false)
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		p.handleIndex.openFrame()
		if !p.verifyOnly {
			p.appendLifecycleFromPhase1(st)
		} else if len(st.pendingUnmount) > 0 {
			p.stageUnmountNodes(st.pendingUnmount)
			st.pendingUnmount = st.pendingUnmount[:0]
		}
		p.counters.Renders++
		presentSt.phase1Ran = true
		presentSt.hadPhase1 = true
	}
	root = p.runPresentStagesStaged(&presentSt)
	p.beforePublishStep(1)
	p.stageFinalFrameBindings(root, &presentSt)
	activeIDs := p.tree.stageIDIndexRebuild(&p.publishScratch.idScratch)
	p.beforePublishStep(2)
	activeRefs := p.tree.refs
	if p.publishScratch.refsReady {
		activeRefs = p.publishScratch.stagedRefs
	}
	p.stageSemanticsExportPhaseWithSelection(root, width, height, false, activeRefs, activeIDs, &p.publishScratch.idScratch, &p.publishScratch.semScratch, presentSt.resolvedTextSel)
	p.beforePublishStep(3)
	p.beforePublishStep(4)
	prevSem, semSaved = p.beginFrameSemantics(gen)
	// --- PONR ---
	p.commitFramePublish(root, &presentSt, true)
	if verify {
		scrollbarNow := p.now
		if p.scrollbar.hasLastPaintNow {
			scrollbarNow = p.scrollbar.lastPaintNow
		}
		err := p.verifyFrameAgainstOracleFull(rootEl, width, height, scale, p.now, scrollbarNow, preTree, oracle.tape, false, &presentSt.scrollBatch, presentSt.truncatedVSIDs, presentSt.resolvedTextSel, false, hadPendingBindingsSync)
		if err == nil {
			err = p.verifyCommittedAlias()
		}
		p.recordVerifyErr(err)
	}
	p.flushStaleCanvasImagesAfterOracle()
	if !p.verifyOnly {
		if p.win != nil {
			p.win.input.markCommittedLogicalState(p.tree.fullDirtySeq)
		}
		p.flushPostFrameReconcileDirty()
		if p.tree.isLiveAnimTree() {
			p.tree.reconcileAnimatingState(root)
			if p.win != nil {
				p.win.syncDelayWakeTimer()
			}
		}
		p.lastFrameNow = p.now
		p.hasCommittedFrame = true
		p.commitEditableFrames(false)
		p.commitIMEFrameState(false)
	}
	if !p.verifyOnly && p.win != nil {
		p.win.commitTextSelectionAfterOracle(presentSt.resolvedTextSel, presentSt.willFocusEditable)
		p.win.input.retireOnCommit(root)
		p.win.settleFocusOnCommit(root, presentSt.hadExplicitScroll, presentSt.suppressedFocusSeq)
		if root == nil && len(p.win.mountedActions) > 0 {
			p.tree.actionsDirty = true
		}
		p.win.syncMountedActions(root)
		p.win.markCursorDirtyAfterFrameCommit()
	}
	scrollChanged := false
	if !p.verifyOnly {
		scrollChanged = len(p.dirtyScrollPrev) > 0
		p.commitDirtyScrollPrev()
		p.commitDirtyPinnedPrev()
		if p.win != nil {
			p.flushReadyScrollSettlements(presentSt.frameCutoffSeq)
		}
		p.enqueueOverlayPlacedEvents()
		p.enqueueOverlayHiddenDismissEvents(&presentSt, true)
	}
	hiddenDismissEnqueued = true
	if root != nil && presentSt.mainLayoutsChanged {
		commitPrevBounds(root)
	}
	p.commitOverlayBoundsAfterOracle(root, &presentSt)
	p.commitPostLayoutPrevBoundsAfterOracle(&presentSt)
	if !p.verifyOnly {
		p.commitOverflowStates(root)
		p.commitGeometryObservers(root, &presentSt, scrollChanged)
	}
	p.tree.clearMigratedPrevOps()
	if len(p.tree.arena.pendingFree) > 0 {
		p.drainArenaPendingFree()
	}
	p.producingFrame = false
	if !p.verifyOnly {
		p.commitPresentedGen(gen)
	}
	canDrainPost := p.win == nil || p.win.input.dispatchDepth == 0
	l := &p.lifecycle
	hasCommitEffects := p.tree != nil && p.tree.hasPendingCommitEffects()
	hasDrainWork := len(l.unmountSlots) > 0 || len(l.discardSlots) > 0 || len(l.pendingOnError) > 0 || len(l.pendingMount) > 0 || hasCommitEffects || (canDrainPost && l.hasPostEvents())
	if !p.verifyOnly && hasDrainWork {
		var baseCx *Cx
		if len(l.pendingMount) > 0 || hasCommitEffects {
			baseCx = p.tree.baseCx()
			baseCx.now = p.now
		}
		p.commitAndDrain(root, baseCx, false)
	}
	completed = true
}

func viewportPhysPixels(dim, scale float32) int {
	v := math.Round(float64(dim) * float64(scale))
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	const maxPhysDim = float64(math.MaxInt32)
	if v >= maxPhysDim {
		return math.MaxInt32
	}
	return int(v)
}

func (p *framePipeline) resolvePhysSize(width, height, scale float32) (int, int) {
	if p != nil && p.physWidth > 0 && p.physHeight > 0 {
		return p.physWidth, p.physHeight
	}
	return viewportPhysPixels(width, scale), viewportPhysPixels(height, scale)
}

func (p *framePipeline) stageEmptyFrameClear(th *Theme, width, height, scale float32) bool {
	clearColor := toSceneColor(th.Background.Resolve(th))
	needClear := p.render.hasPresented ||
		p.render.visualStale ||
		width != p.lastWidth ||
		height != p.lastHeight ||
		scale != p.lastScale ||
		p.physWidth != p.lastPhysW ||
		p.physHeight != p.lastPhysH ||
		p.render.presentedScene().Clear != clearColor
	if !needClear {
		return false
	}
	physW, physH := p.resolvePhysSize(width, height, scale)
	sc := p.render.workBuffer()
	sc.Reset(physW, physH, clearColor)
	p.render.workScrollbarSnap().reset()
	sc.SetTransform(scene.Transform{Scale: scale})
	return true
}

func (p *framePipeline) publishEmptyFrameClear(th *Theme, width, height, scale float32) {
	clearColor := toSceneColor(th.Background.Resolve(th))
	needClear := p.render.hasPresented ||
		p.render.visualStale ||
		width != p.lastWidth ||
		height != p.lastHeight ||
		scale != p.lastScale ||
		p.physWidth != p.lastPhysW ||
		p.physHeight != p.lastPhysH ||
		p.render.presentedScene().Clear != clearColor
	if !needClear {
		return
	}
	p.render.swap()
	if !p.verifyOnly {
		p.scrollbar.lastPaintNow = p.now
		p.scrollbar.hasLastPaintNow = true
		if p.paths != nil {
			p.paths.endFrame()
		}
	}
	p.render.hasPresented = false
	p.counters.Paints++
	p.lastWidth, p.lastHeight, p.lastScale = width, height, scale
	p.lastPhysW, p.lastPhysH = p.physWidth, p.physHeight
}

func (p *framePipeline) clearEmptyFrame(th *Theme, width, height, scale float32) {
	p.clearEmptyCanvasState()
	if p.tree.canRecordAnimState() {
		p.tree.anim.reset()
	}
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	p.tree.clearOverlays()
	p.handleIndex.layers = p.handleIndex.layers[:0]
	if p.stageEmptyFrameClear(th, width, height, scale) {
		p.publishEmptyFrameClear(th, width, height, scale)
	}
}

type paintCanvasTxMark struct {
	subLogLen             int
	imageLogLen           int
	animLogLen            int
	delayLogLen           int
	drawnLogLen           int
	recLogLen             int
	sbCommitLogLen        int
	sbAnimLogLen          int
	sbTrackedLogLen       int
	sbAxisLen             int
	sbOccLen              int
	sbClipLen             int
	sbClipStackLen        int
	sbPaintSeq            uint32
	sbUnionHit            Rect
	sbScrollShiftStackLen int
	sbCurXF               scrollbarAffine2D
	sbEffectDepth         int
	sbRecordSnap          bool
}

func (p *framePipeline) beginCanvasPaintTx() {
	clear(p.pendingCanvasSubLog)
	p.pendingCanvasSubLog = p.pendingCanvasSubLog[:0]
	p.pendingCanvasAnimLog = p.pendingCanvasAnimLog[:0]
	p.pendingCanvasDelayLog = p.pendingCanvasDelayLog[:0]
	p.pendingDrawnCanvasLog = p.pendingDrawnCanvasLog[:0]
	clear(p.pendingCanvasRecordings)
	p.pendingCanvasRecordings = p.pendingCanvasRecordings[:0]
	clear(p.scrollbar.commitLog)
	p.scrollbar.commitLog = p.scrollbar.commitLog[:0]
	p.scrollbar.animLog = p.scrollbar.animLog[:0]
	p.scrollbar.trackedLog = p.scrollbar.trackedLog[:0]
	p.scrollbar.curXF = identityScrollbarAffine2D()
	p.scrollbar.effectDepth = 0
	p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:0]
	p.scrollbar.clipStack = p.scrollbar.clipStack[:0]
	p.scrollbar.recordSnap = false
	if !p.verifyOnly {
		p.canvasPaintTxActive = true
		p.canvasImages.begin()
		if p.paths != nil {
			p.paths.beginFrame()
		}
	}
}

func (p *framePipeline) markCanvasPaintTx() paintCanvasTxMark {
	snap := p.render.workScrollbarSnap()
	return paintCanvasTxMark{
		subLogLen:             len(p.pendingCanvasSubLog),
		imageLogLen:           p.canvasImages.mark(),
		animLogLen:            len(p.pendingCanvasAnimLog),
		delayLogLen:           len(p.pendingCanvasDelayLog),
		drawnLogLen:           len(p.pendingDrawnCanvasLog),
		recLogLen:             len(p.pendingCanvasRecordings),
		sbCommitLogLen:        len(p.scrollbar.commitLog),
		sbAnimLogLen:          len(p.scrollbar.animLog),
		sbTrackedLogLen:       len(p.scrollbar.trackedLog),
		sbAxisLen:             len(snap.axes),
		sbOccLen:              len(snap.occluders),
		sbClipLen:             len(snap.clips),
		sbClipStackLen:        len(p.scrollbar.clipStack),
		sbPaintSeq:            snap.paintSeq,
		sbUnionHit:            snap.unionHit,
		sbScrollShiftStackLen: len(p.scrollbar.scrollShiftStack),
		sbCurXF:               p.scrollbar.curXF,
		sbEffectDepth:         p.scrollbar.effectDepth,
		sbRecordSnap:          p.scrollbar.recordSnap,
	}
}

func (p *framePipeline) rewindCanvasPaintTx(m paintCanvasTxMark) {
	if m.subLogLen < len(p.pendingCanvasSubLog) {
		for i := len(p.pendingCanvasSubLog) - 1; i >= m.subLogLen; i-- {
			if sub := p.pendingCanvasSubLog[i]; sub != nil {
				sub.abortRecord()
			}
		}
		clear(p.pendingCanvasSubLog[m.subLogLen:])
		p.pendingCanvasSubLog = p.pendingCanvasSubLog[:m.subLogLen]
	}
	if !p.verifyOnly {
		p.canvasImages.rewind(m.imageLogLen)
	}
	if m.animLogLen < len(p.pendingCanvasAnimLog) {
		p.pendingCanvasAnimLog = p.pendingCanvasAnimLog[:m.animLogLen]
	}
	if m.delayLogLen < len(p.pendingCanvasDelayLog) {
		p.pendingCanvasDelayLog = p.pendingCanvasDelayLog[:m.delayLogLen]
	}
	if m.drawnLogLen < len(p.pendingDrawnCanvasLog) {
		p.pendingDrawnCanvasLog = p.pendingDrawnCanvasLog[:m.drawnLogLen]
	}
	if m.recLogLen < len(p.pendingCanvasRecordings) {
		clear(p.pendingCanvasRecordings[m.recLogLen:])
		p.pendingCanvasRecordings = p.pendingCanvasRecordings[:m.recLogLen]
	}
	if m.sbCommitLogLen < len(p.scrollbar.commitLog) {
		clear(p.scrollbar.commitLog[m.sbCommitLogLen:])
		p.scrollbar.commitLog = p.scrollbar.commitLog[:m.sbCommitLogLen]
	}
	if m.sbAnimLogLen < len(p.scrollbar.animLog) {
		p.scrollbar.animLog = p.scrollbar.animLog[:m.sbAnimLogLen]
	}
	if m.sbTrackedLogLen < len(p.scrollbar.trackedLog) {
		p.scrollbar.trackedLog = p.scrollbar.trackedLog[:m.sbTrackedLogLen]
	}
	p.rewindScrollbarSnapshotTx(m)
}

func (p *framePipeline) rollbackCanvasPaintTx() {
	p.rewindCanvasPaintTx(paintCanvasTxMark{})
	if !p.verifyOnly {
		p.canvasPaintTxActive = false
		p.canvasImages.rollback()
		if p.paths != nil {
			p.paths.rollbackFrame()
		}
	}
}

func (p *framePipeline) commitVerifyCanvasPaintTx() {
	if len(p.pendingCanvasAnimLog) == 0 {
		clear(p.verifyCanvasAnimIDs)
	} else {
		if p.verifyCanvasAnimIDs == nil {
			p.verifyCanvasAnimIDs = make(map[NodeID]struct{}, len(p.pendingCanvasAnimLog))
		} else {
			clear(p.verifyCanvasAnimIDs)
		}
		for _, id := range p.pendingCanvasAnimLog {
			p.verifyCanvasAnimIDs[id] = struct{}{}
		}
	}
	p.pendingCanvasAnimLog = p.pendingCanvasAnimLog[:0]

	if len(p.pendingCanvasDelayLog) == 0 {
		clear(p.verifyCanvasDelayWakes)
	} else {
		if p.verifyCanvasDelayWakes == nil {
			p.verifyCanvasDelayWakes = make(map[NodeID]time.Time, len(p.pendingCanvasDelayLog))
		} else {
			clear(p.verifyCanvasDelayWakes)
		}
		for _, e := range p.pendingCanvasDelayLog {
			if e.id != 0 && !e.at.IsZero() {
				p.verifyCanvasDelayWakes[e.id] = minNonZeroTime(p.verifyCanvasDelayWakes[e.id], e.at)
			}
		}
	}
	p.pendingCanvasDelayLog = p.pendingCanvasDelayLog[:0]
}

func (p *framePipeline) commitCanvasPaintTx() {
	p.commitScrollbarPaintTx()
	if p.verifyOnly {
		p.commitVerifyCanvasPaintTx()
		return
	}
	for _, sub := range p.pendingCanvasSubLog {
		if sub != nil {
			sub.commitRecord()
		}
	}
	clear(p.pendingCanvasSubLog)
	p.pendingCanvasSubLog = p.pendingCanvasSubLog[:0]

	p.canvasImages.commit(p.win)
	if p.tree != nil && p.tree.isLiveAnimTree() {
		p.tree.anim.replaceCanvasMoving(p.pendingCanvasAnimLog)
		p.tree.anim.replaceCanvasDelayWakes(p.pendingCanvasDelayLog)
	}
	p.pendingCanvasAnimLog = p.pendingCanvasAnimLog[:0]
	p.pendingCanvasDelayLog = p.pendingCanvasDelayLog[:0]
	p.commitDrawnCanvasSubs()

	if p.verifyIncremental {
		if len(p.pendingCanvasRecordings) == 0 {
			clear(p.committedCanvasTape)
			p.committedCanvasTape = nil
		} else {
			if p.committedCanvasTape == nil {
				p.committedCanvasTape = make(map[string]*canvasSceneRecording, len(p.pendingCanvasRecordings))
			} else {
				clear(p.committedCanvasTape)
			}
			for _, item := range p.pendingCanvasRecordings {
				p.committedCanvasTape[item.path] = item.rec
			}
		}
	}
	clear(p.pendingCanvasRecordings)
	p.pendingCanvasRecordings = p.pendingCanvasRecordings[:0]

	p.canvasPaintTxActive = false
	if p.paths != nil {
		p.paths.commitFrame()
	}
}

func (p *framePipeline) commitDrawnCanvasSubs() {
	if len(p.pendingDrawnCanvasLog) == 0 && len(p.drawnCanvasIDs) == 0 {
		return
	}
	if len(p.pendingDrawnCanvasLog) > 0 && p.nextDrawnCanvasIDs == nil {
		p.nextDrawnCanvasIDs = make(map[NodeID]struct{}, max(len(p.drawnCanvasIDs), len(p.pendingDrawnCanvasLog)))
	} else {
		clear(p.nextDrawnCanvasIDs)
	}
	for _, id := range p.pendingDrawnCanvasLog {
		if id != 0 {
			p.nextDrawnCanvasIDs[id] = struct{}{}
		}
	}
	if p.tree != nil {
		for id := range p.drawnCanvasIDs {
			if _, stillDrawn := p.nextDrawnCanvasIDs[id]; stillDrawn {
				continue
			}
			if n := p.tree.arena.resolve(id); n != nil && n.cold != nil && n.cold.canvas != nil && n.cold.canvas.sub != nil {
				n.cold.canvas.sub.clearDeps()
			}
		}
	}
	clear(p.drawnCanvasIDs)
	p.drawnCanvasIDs, p.nextDrawnCanvasIDs = p.nextDrawnCanvasIDs, p.drawnCanvasIDs
	p.pendingDrawnCanvasLog = p.pendingDrawnCanvasLog[:0]
}

func (p *framePipeline) clearEmptyCanvasState() {
	if p == nil {
		return
	}
	p.clearEmptyScrollbarState()
	p.pendingCheckPanic = nil
	if p.verifyOnly {
		clear(p.verifyCanvasAnimIDs)
		clear(p.verifyCanvasDelayWakes)
		p.pendingCanvasAnimLog = p.pendingCanvasAnimLog[:0]
		p.pendingCanvasDelayLog = p.pendingCanvasDelayLog[:0]
		return
	}
	p.rollbackCanvasPaintTx()
	if p.tree != nil {
		for id := range p.drawnCanvasIDs {
			if n := p.tree.arena.resolve(id); n != nil && n.cold != nil && n.cold.canvas != nil && n.cold.canvas.sub != nil {
				n.cold.canvas.sub.clearDeps()
			}
		}
		if p.tree.isLiveAnimTree() {
			p.tree.anim.replaceCanvasMoving(nil)
			p.tree.anim.replaceCanvasDelayWakes(nil)
		}
	}
	clear(p.drawnCanvasIDs)
	clear(p.nextDrawnCanvasIDs)
	p.drawnCanvasIDs = nil
	p.nextDrawnCanvasIDs = nil
	p.canvasImages.clearAll(p.win)
	clear(p.committedCanvasTape)
	p.committedCanvasTape = nil
	clear(p.pendingCanvasRecordings)
	p.pendingCanvasRecordings = p.pendingCanvasRecordings[:0]
}

func (p *framePipeline) flushStaleCanvasImagesAfterOracle() {
	if p == nil || p.verifyOnly || p.tree == nil {
		return
	}
	p.canvasImages.flushStale(p.tree, p.win)
}

func (p *framePipeline) hasOverlaySubPaintDirty() bool {
	if p == nil || p.tree == nil || len(p.tree.overlays) == 0 {
		return false
	}
	for _, ovID := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if ov := ovNode.overlayCold(); ov != nil && ov.state == overlayActive && ov.ovDirty&ovDirtySubPaint != 0 {
			return true
		}
	}
	return false
}

func (p *framePipeline) runCanvasCheckOnlyPreScan(root *RenderNode, viewport Rect, scale float32) bool {
	app := p.tree.app
	trackPhase := p.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phasePaint
	}
	completed := false
	defer func() {
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(completed)
		}
	}()
	needsPaint := p.resolveCanvasCheckSubsTx(root, viewport, scale)
	completed = true
	return needsPaint
}

func (p *framePipeline) resolveCanvasCheckSubsTx(root *RenderNode, viewport Rect, scale float32) bool {
	initPhys := newPhysEffectState(viewport, scale)
	if root != nil && root.dirty&subDirtyCanvasCheck != 0 {
		if p.walkCanvasCheckSubtree(root, 1, viewport, scale, initPhys) {
			return true
		}
	}
	for _, ovID := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&(flagDead|flagHidden) != 0 {
			continue
		}
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive || ov.ovDirty&ovDirtySubPaint == 0 {
			continue
		}
		for _, ch := range ovNode.children {
			if p.walkCanvasCheckSubtree(ch, 1, viewport, scale, initPhys) {
				return true
			}
		}
	}
	return false
}

func (p *framePipeline) childViewportForCanvasCheck(n *RenderNode, viewport Rect, scale float32) (Rect, bool) {
	childViewport := viewport
	if n.flags&flagClips != 0 {
		rs, _ := n.effectiveResolvedStyle()
		borderW := resolvedBorderWidths(rs, n.effectiveLayoutDir())
		inner := paddingBoxRect(n.bounds, borderW)
		visInner := inner
		if !viewport.Empty() {
			visInner = inner.Intersect(viewport)
		}
		if visInner.Empty() {
			return Rect{}, true
		}
		childViewport = visInner
	}
	if n.flags&flagScrollable != 0 {
		if scCold := n.scrollCold(); scCold != nil {
			snapX, snapY := scCold.snappedPhysicalShift(scale)
			if snapX != 0 || snapY != 0 {
				inv := 1 / normalizeScale(scale)
				childViewport = Rect{
					X:      childViewport.X + snapX*inv - inv,
					Y:      childViewport.Y + snapY*inv - inv,
					Width:  childViewport.Width + 2*inv,
					Height: childViewport.Height + 2*inv,
				}
			}
		}
	}
	return childViewport, false
}

func (p *framePipeline) walkCanvasCheckSubtree(n *RenderNode, parentOpacity float32, viewport Rect, scale float32, phys physEffectState) bool {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() || n.dirty&subDirtyCanvasCheck == 0 {
		return false
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			if p.walkCanvasCheckSubtree(ch, parentOpacity, viewport, scale, phys) {
				return true
			}
		}
		return false
	}
	effOpacity := parentOpacity * n.opacity
	if effOpacity <= 0 {
		return false
	}
	if !viewport.Empty() && !n.inkBounds.Empty() && n.inkBounds.Intersect(viewport).Empty() {
		return false
	}
	localViewport := viewport
	es, er, effActive := nodeVisualEffect(n)
	nextPhys, _, ok := phys.stepNode(n, p.paintWantScaleLayer(n))
	if !ok || (effActive && n.inkBounds.Empty()) {
		return false
	}
	if effActive {
		localViewport = unmapRectByEffect(n, es, er, viewport)
	}
	if n.kind == kindCanvas {
		return p.checkSingleCanvasSub(n)
	}
	if len(n.children) == 0 {
		return false
	}
	childViewport, skipChildren := p.childViewportForCanvasCheck(n, localViewport, scale)
	if skipChildren {
		return false
	}
	childPhys, ok := nextPhys.stepScroll(n)
	if !ok {
		return false
	}
	if isPinnedRowActive(n) {
		return p.walkPinnedRowCanvasCheck(n, effOpacity, childViewport, scale, childPhys)
	}
	for _, ch := range n.children {
		if p.walkCanvasCheckSubtree(ch, effOpacity, childViewport, scale, childPhys) {
			return true
		}
	}
	return false
}

func (p *framePipeline) checkSingleCanvasSub(n *RenderNode) bool {
	if !canvasWouldPaint(n) || !canvasVisibleInClip(n) {
		return false
	}
	cc := n.cold.canvas
	if cc.sub == nil || cc.sub.state == computedClean {
		return false
	}
	if cc.sub.state == computedDirty {
		return true
	}
	needs, pep := checkCanvasSubNeedsRun(n.id, cc.sub, p.tree.app)
	if pep != nil {
		p.pendingCheckPanic = &pendingCheckPanic{nodeID: n.id, err: pep.err}
		return true
	}
	return needs
}

func checkCanvasSubNeedsRun(nodeID NodeID, sub *nodeSubscriber, app *App) (needs bool, pep *phaseErrorPanic) {
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	return callPaintSubNeedsRun(nodeID, sub, app), nil
}

func (p *framePipeline) clearAllCanvasCheckDirty(root *RenderNode) {
	clearCanvasCheckDirty(root)
	for _, ovID := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if ov := ovNode.overlayCold(); ov != nil {
			ov.ovDirty &^= ovDirtySubPaint
		}
		for _, ch := range ovNode.children {
			clearCanvasCheckDirty(ch)
		}
	}
}

func clearCanvasCheckDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	n.dirty &^= subDirtyCanvasCheck
	for _, ch := range n.children {
		clearCanvasCheckDirty(ch)
	}
}

func (p *framePipeline) runPaintPhase(root *RenderNode, th *Theme, width, height, scale float32) {
	_ = p.runPaintPhaseTx(root, th, width, height, scale, nil)
}

func (p *framePipeline) runPaintPhaseTx(root *RenderNode, th *Theme, width, height, scale float32, tx *presentRestartState) (restarted bool) {
	p.checkWritablePhase("runPaintPhase")
	if root == nil {
		return false
	}
	p.layoutResetInPaint = false
	p.overlayUnmountedInPaint = false
	p.focusWithinClearedInPaint = false
	p.pendingCheckPanic = nil
	hasDefinitePaint := root.dirty&(dirtyPaint|subDirtyPaint) != 0 || p.render.visualStale || p.tree.editableNeedsResolve || p.tree.imeNeedsResolve
	hasCheckOnly := root.dirty&subDirtyCanvasCheck != 0 || p.hasOverlaySubPaintDirty()
	if !hasDefinitePaint && !hasCheckOnly {
		return false
	}
	scale = normalizeScale(scale)
	viewport := Rect{Width: width, Height: height}
	if !hasDefinitePaint && hasCheckOnly {
		if !p.runCanvasCheckOnlyPreScan(root, viewport, scale) {
			p.clearAllCanvasCheckDirty(root)
			return false
		}
	}
	physW, physH := p.resolvePhysSize(width, height, scale)
	sc := p.render.workBuffer()
	clearColor := toSceneColor(th.Background.Resolve(th))
	sc.Reset(physW, physH, clearColor)
	p.render.workScrollbarSnap().reset()
	sc.SetTransform(scene.Transform{Scale: scale})
	app := p.tree.app
	swapped := false
	trackPhase := p.shouldTrackPhase()
	var prevPhase framePhase
	if trackPhase {
		prevPhase = app.phase
		app.phase = phasePaint
	}
	defer func() {
		r := recover()
		p.pendingCheckPanic = nil
		if !swapped {
			p.render.visualStale = true
			p.rollbackCanvasPaintTx()
		}
		if trackPhase {
			app.phase = prevPhase
			app.exitDeferralScope(swapped)
		}
		if r != nil {
			if isOverlayTopologyRestart(r) {
				restarted = true
				return
			}
			panic(r)
		}
	}()
	if p.oracle != nil && p.oracle.tape != nil && !p.oracle.tape.replayOnly {
		p.oracle.tape.canvasDidPaint = true
	}
	p.beginCanvasPaintTx()
	// Clear paint dirty flags before walking so Phase 4a recovery re-marks survive.
	clearPaintDirty(root)
	for _, ovID := range p.tree.overlays {
		clearOverlayPaintDirty(p.tree.arena.resolve(ovID))
	}
	p.scrollbar.recordSnap = activeModalNode(p.tree) == nil
	p.scrollbar.curXF = identityScrollbarAffine2D()
	p.scrollbar.effectDepth = 0
	p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:0]
	p.scrollbar.clipStack = p.scrollbar.clipStack[:0]
	p.paintPhys = newPhysEffectState(viewport, scale)
	p.paintNodeTx(sc, root, th, 1, viewport, scale, tx)
	scrimHostID := topScrimHostID(p.tree)
	escapeModal, escapeCloseBtn := activeFaultEscapeCloseNode(p.tree)
	for _, ovID := range p.tree.overlays {
		ovNode := p.tree.arena.resolve(ovID)
		if ovID == scrimHostID && ovNode != nil {
			p.paintModalScrim(sc, ovNode.overlayCold(), th, viewport)
		}
		var skipClose *RenderNode
		if ovNode == escapeModal {
			skipClose = escapeCloseBtn
		}
		if p.paintOverlayLayerTx(sc, ovNode, th, viewport, scale, tx, skipClose) {
			return true
		}
	}
	if escapeCloseBtn != nil {
		p.paintFaultEscapeCloseChromeTx(sc, escapeModal, escapeCloseBtn, th, viewport, scale, tx)
	}
	if tx != nil {
		tx.publishStage = publishStagePaintStaged
		swapped = true
		return false
	}
	p.render.swap()
	if !p.verifyOnly {
		p.scrollbar.lastPaintNow = p.now
		p.scrollbar.hasLastPaintNow = true
	}
	p.commitCanvasPaintTx()
	p.render.hasPresented = true
	p.counters.Paints++
	swapped = true
	return false
}

func (p *framePipeline) paintModalScrim(sc *scene.Scene, ov *overlayCold, baseTheme *Theme, viewport Rect) {
	if ov == nil || viewport.Empty() {
		return
	}
	ovTheme := overlayInheritedCtx(ov, p.tree).theme
	if ovTheme == nil {
		ovTheme = baseTheme
	}
	if ovTheme == nil {
		return
	}
	col := ovTheme.Scrim.Resolve(ovTheme)
	if col.A <= 0 {
		return
	}
	sc.AddQuad(scene.Quad{
		Bounds: toSceneRect(viewport),
		Fill:   toSceneColor(col),
	})
}

func (p *framePipeline) paintFaultEscapeCloseChromeTx(
	sc *scene.Scene,
	escapeModal *RenderNode,
	closeBtn *RenderNode,
	baseTheme *Theme,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
) {
	if escapeModal == nil || closeBtn == nil || closeBtn.flags&(flagDead|flagHidden) != 0 {
		return
	}
	escTheme := overlayInheritedCtx(escapeModal.overlayCold(), p.tree).theme
	if escTheme == nil {
		escTheme = baseTheme
	}
	p.scrollbar.recordSnap = !nodeBlockedByOverlay(p.tree, escapeModal)
	p.scrollbar.curXF = identityScrollbarAffine2D()
	p.scrollbar.effectDepth = 0
	p.scrollbar.scrollShiftStack = p.scrollbar.scrollShiftStack[:0]
	p.scrollbar.clipStack = p.scrollbar.clipStack[:0]
	p.paintPhys = newPhysEffectState(viewport, scale)
	m := sc.Mark()
	txMark := p.markCanvasPaintTx()
	done := false
	defer func() {
		if !done {
			sc.Rewind(m)
			p.rewindCanvasPaintTx(txMark)
		}
	}()
	p.paintNodeWithPrivacyTx(sc, closeBtn, escTheme, 1, viewport, scale, tx, true)
	sc.ReleaseMark(m)
	done = true
}

func (p *framePipeline) paintNodeTx(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32, tx *presentRestartState) {
	p.paintNodeWithPrivacyTx(sc, n, th, parentOpacity, viewport, scale, tx, false)
}

func (p *framePipeline) paintNodeWithPrivacyTx(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32, tx *presentRestartState, exemptPrivacy bool) {
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden != 0 || n.isOverlayHost() {
		return
	}
	// Resolve nodeTheme before transparent-host recursion so WithTheme(dark, Mount(...))
	// and WithTheme(dark, Func(...)) pass the overridden theme to descendants.
	nodeTheme := th
	if ov := n.themeOverride(); ov != nil {
		nodeTheme = ov
	}
	if n.kind == kindErrorBoundary {
		p.paintErrorBoundaryTx(sc, n, nodeTheme, parentOpacity, viewport, scale, tx, exemptPrivacy)
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.paintNodeWithPrivacyTx(sc, ch, nodeTheme, parentOpacity, viewport, scale, tx, exemptPrivacy)
		}
		p.paintTransparentHostFocusRing(sc, n, nodeTheme, parentOpacity, viewport, tx, exemptPrivacy)
		return
	}
	effOpacity := parentOpacity * n.opacity
	if effOpacity <= 0 {
		p.recordZeroOpacityOccludersIfNeeded(n, scale)
		return
	}
	if !viewport.Empty() && !n.inkBounds.Empty() && n.inkBounds.Intersect(viewport).Empty() {
		return
	}
	if n.kind == kindTextLink {
		p.recordTextLinkOccluders(n)
		p.paintTextLinkFocusRings(sc, n, nodeTheme, tx)
		return
	}
	es, er, effActive := nodeVisualEffect(n)
	prevPhys := p.paintPhys
	nextPhys, usedLayer, okPhys := prevPhys.stepNode(n, p.paintWantScaleLayer(n))
	if !okPhys || (effActive && n.inkBounds.Empty()) {
		return
	}
	p.paintPhys = nextPhys
	defer func() { p.paintPhys = prevPhys }()
	needEffectLayer := usedLayer
	var prevXF, staticXF scene.Transform
	useStaticScale := effActive && !usedLayer
	if useStaticScale {
		prevXF = sc.Transform()
		staticXF = prevXF.ScaleAbout(es, toScenePoint(effectOriginPoint(n)))
	}
	prevCurXF := p.scrollbar.curXF
	prevEffectDepth := p.scrollbar.effectDepth
	if effActive {
		p.scrollbar.curXF = prevCurXF.concatEffect(effectOriginPoint(n), es, er)
		p.scrollbar.effectDepth = prevEffectDepth + 1
	}
	isPrivate := !exemptPrivacy && n.flags&flagPrivate != 0
	enteredPrivate := isPrivate && sc.PrivateDepth() == 0
	if enteredPrivate {
		sc.BeginPrivate()
	}
	localViewport := viewport
	if effActive {
		localViewport = unmapRectByEffect(n, es, er, viewport)
	}
	pushedLayer := false
	if needEffectLayer {
		sc.PushLayer(scene.Layer{
			Opacity:  n.opacity,
			Scale:    es,
			Rotation: er,
			Origin:   toScenePoint(effectOriginPoint(n)),
		})
		pushedLayer = true
	} else if n.opacity < 1 {
		// Always pass Scale: 1 and empty Bounds so PopLayer shrinks tightly
		// around drawn ink including overflowing shadows and clipped content.
		sc.PushLayer(scene.Layer{Opacity: n.opacity, Scale: 1})
		pushedLayer = true
	}
	if useStaticScale {
		sc.SetTransform(staticXF)
	}
	if p.tree.beforePaintNode != nil {
		p.tree.beforePaintNode(sc, n)
	}
	rs, isResolved := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	radii := resolvedRadii(rs, dir)
	borderW := resolvedBorderWidths(rs, dir)
	if rs != nil || (n.flags&flagRedacted != 0 && !n.bounds.Empty()) {
		p.paintNodeBox(sc, n, rs, isResolved, nodeTheme, borderW, radii, scale, isPrivate)
	}
	p.recordVisualNodeOccluder(n, radii)
	if n.kind == kindCanvas {
		p.paintCanvasNode(sc, n, nodeTheme, localViewport, scale)
		if isPrivate && canvasWouldPaint(n) {
			sc.AddPrivateMask(toSceneRect(n.bounds))
		}
	}
	pushedClip := false
	childViewport := localViewport
	skipChildren := false
	if n.flags&flagClips != 0 {
		inner := paddingBoxRect(n.bounds, borderW)
		if inner.Empty() || !hasPositiveRadius(radii) {
			sc.PushClip(toSceneRect(inner))
		} else if borderW == ([4]float32{}) {
			sc.PushRoundedClip(toSceneRect(inner), radii)
		} else {
			sc.PushInsetClip(toSceneRect(inner), radii, borderW)
		}
		p.pushPresentedClipForNode(n, borderW, radii)
		pushedClip = true
		visInner := inner
		if !localViewport.Empty() {
			visInner = inner.Intersect(localViewport)
		}
		if visInner.Empty() {
			skipChildren = true
		} else {
			childViewport = visInner
		}
	}
	privateRich := isPrivate && isPrivateRichText(n)
	var richPaintExtent Rect
	switch n.kind {
	case kindText:
		richPaintExtent = p.paintTextNodeWithSelection(sc, n, nodeTheme, scale, tx)
	case kindEditableText:
		p.paintEditableTextNode(sc, n, scale)
	default:
	}
	if !skipChildren && len(n.children) > 0 {
		p.paintNodeChildrenTx(sc, n, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
	}
	if privateRich {
		p.emitPrivateRichRedactForNode(sc, n, nodeTheme, richPaintExtent, tx)
	}
	if !skipChildren && isPaintedFocusRingTarget(tx, n, true) {
		baseRect := paddingBoxRect(n.bounds, borderW)
		baseRadii := insetBorderFocusRingRadii(n.bounds, borderW, radii)
		paintInsetFocusRing(sc, baseRect, baseRadii, nodeTheme, isPrivate)
	}
	if !skipChildren && n.flags&flagScrollable != 0 {
		p.paintNodeScrollbars(sc, n, rs, nodeTheme, scale, isPrivate)
	}
	if pushedClip {
		p.popPresentedClip()
		sc.PopClip()
	}
	if isPaintedFocusRingTarget(tx, n, false) {
		paintInsetFocusRing(sc, n.bounds, radii, nodeTheme, isPrivate)
	}
	if focusRingVisibleFor(p.tree, p.focusNodeID(), p.committedRingVisible(tx), n, nodeTheme) {
		ringBounds := toSceneRect(expandRect(n.bounds, focusRingWidth))
		ringRadii := expandRadii(radii, focusRingWidth)
		sc.AddQuad(scene.Quad{
			Bounds:      ringBounds,
			BorderColor: toSceneColor(nodeTheme.Focus.Resolve(nodeTheme)),
			BorderWidth: focusRingWidth,
			Radii:       ringRadii,
		})
		if isPrivate {
			sc.AddPrivateRoundedMask(ringBounds, ringRadii)
		}
	}
	if useStaticScale {
		sc.SetTransform(prevXF)
	}
	if pushedLayer {
		sc.PopLayer()
	}
	if enteredPrivate {
		sc.EndPrivate()
	}
	if effActive {
		p.scrollbar.curXF = prevCurXF
		p.scrollbar.effectDepth = prevEffectDepth
	}
}

func (p *framePipeline) paintNodeChildrenTx(sc *scene.Scene, n *RenderNode, nodeTheme *Theme, effOpacity float32, childViewport Rect, scale float32, tx *presentRestartState, exemptPrivacy bool) {
	if isPinnedRowActive(n) {
		p.paintPinnedRowTx(sc, n, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
		return
	}
	var scCold *scrollCold
	if n.flags&flagScrollable != 0 {
		scCold = n.scrollCold()
	}
	if scCold == nil {
		for _, ch := range n.children {
			p.paintNodeWithPrivacyTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
		}
		return
	}
	prevPhys := p.paintPhys
	nextPhys, ok := prevPhys.stepScroll(n)
	if !ok {
		return
	}
	p.paintPhys = nextPhys
	defer func() { p.paintPhys = prevPhys }()
	prevShiftLen := len(p.scrollbar.scrollShiftStack)
	prevCurXF := p.scrollbar.curXF
	sh := scCold.presentedScrollShift(scale)
	p.scrollbar.scrollShiftStack = append(p.scrollbar.scrollShiftStack, sh)
	p.scrollbar.curXF = prevCurXF.translate(-sh.X, -sh.Y)
	defer p.restoreScrollbarScrollState(prevShiftLen, prevCurXF)
	snapX, snapY := scCold.snappedPhysicalShift(scale)
	if snapX != 0 || snapY != 0 {
		normScale := normalizeScale(scale)
		inv := 1 / normScale
		prevXF := sc.Transform()
		nextXF, ok := stepSceneScrollTransform(prevXF, snapX, snapY, normScale)
		if !ok {
			return
		}
		sc.SetTransform(nextXF)
		defer sc.SetTransform(prevXF)
		childViewport = Rect{
			X:      childViewport.X + snapX*inv - inv,
			Y:      childViewport.Y + snapY*inv - inv,
			Width:  childViewport.Width + 2*inv,
			Height: childViewport.Height + 2*inv,
		}
	}
	for _, ch := range n.children {
		p.paintNodeWithPrivacyTx(sc, ch, nodeTheme, effOpacity, childViewport, scale, tx, exemptPrivacy)
	}
}

func (p *framePipeline) paintErrorBoundaryTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
) {
	origBounds := n.bounds
	origClip := n.clipRect
	m := sc.Mark()
	txMark := p.markCanvasPaintTx()
	panicVal := p.paintBoundaryChildrenSafeTx(sc, n, th, parentOpacity, viewport, scale, tx, exemptPrivacy)
	if panicVal == nil {
		p.paintTransparentHostFocusRing(sc, n, th, parentOpacity, viewport, tx, exemptPrivacy)
		sc.ReleaseMark(m)
		return
	}
	sc.Rewind(m)
	p.rewindCanvasPaintTx(txMark)
	if isOverlayTopologyRestart(panicVal) || isUncatchablePanic(panicVal) {
		panic(panicVal)
	}
	err := recoveredToError(panicVal)
	if b := n.boundaryCold(); b != nil && b.failed {
		panic(wrapBoundaryDoubleError(b.err, err))
	}
	if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
		panic(err)
	}
	p.frameRecoveryRounds++
	if fbErr := p.runFallbackInPaintTx(sc, n, err, th, parentOpacity, viewport, scale, origBounds, origClip, tx); fbErr != nil {
		panic(fbErr)
	}
	p.paintTransparentHostFocusRing(sc, n, th, parentOpacity, viewport, tx, exemptPrivacy)
}

func isPaintedFocusRingTarget(tx *presentRestartState, n *RenderNode, isRoot bool) bool {
	return tx != nil && tx.resolvedFocusRing.target == (paintedFocusRingTarget{nodeID: n.id, isRoot: isRoot})
}

func insetBorderFocusRingRadii(bounds Rect, borderW, radii [4]float32) [4]float32 {
	norm := scene.NormalizeRadii(toSceneRect(bounds), radii)
	return [4]float32{
		max(0, norm[0]-max(borderW[3], borderW[0])),
		max(0, norm[1]-max(borderW[1], borderW[0])),
		max(0, norm[2]-max(borderW[1], borderW[2])),
		max(0, norm[3]-max(borderW[3], borderW[2])),
	}
}

func paintInsetFocusRing(sc *scene.Scene, baseRect Rect, baseRadii [4]float32, nodeTheme *Theme, isPrivate bool) {
	d := min(baseRect.Width, baseRect.Height)
	inset := min(float32(1), d/4)
	bw := min(focusRingWidth, d/2-inset)
	if nodeTheme == nil || baseRect.Empty() || d <= 0 || bw <= 0 {
		return
	}
	focusColor := nodeTheme.Focus.Resolve(nodeTheme)
	if focusColor.A <= 0 {
		return
	}
	ringRect := insetRect(baseRect, inset)
	norm := scene.NormalizeRadii(toSceneRect(baseRect), baseRadii)
	var ringRadii [4]float32
	for i := range ringRadii {
		ringRadii[i] = max(0, norm[i]-inset)
	}
	sc.AddQuad(scene.Quad{
		Bounds:      toSceneRect(ringRect),
		BorderColor: toSceneColor(focusColor),
		BorderWidth: bw,
		Radii:       ringRadii,
	})
	if isPrivate {
		sc.AddPrivateRoundedMask(toSceneRect(ringRect), ringRadii)
	}
}

func (p *framePipeline) paintTransparentHostFocusRing(
	sc *scene.Scene,
	n *RenderNode,
	nodeTheme *Theme,
	parentOpacity float32,
	viewport Rect,
	tx *presentRestartState,
	exemptPrivacy bool,
) {
	if parentOpacity <= 0 || !focusRingActiveFor(p.tree, p.focusNodeID(), p.committedRingVisible(tx), n, nodeTheme) {
		return
	}
	u := nodeVisualUnionBounds(n)
	if u.Empty() {
		return
	}
	ringLogical := expandRect(u, focusRingWidth)
	if !viewport.Empty() && ringLogical.Intersect(viewport).Empty() {
		return
	}
	isPrivate := !exemptPrivacy && n.flags&flagPrivate != 0
	enteredPrivate := isPrivate && sc.PrivateDepth() == 0
	if enteredPrivate {
		sc.BeginPrivate()
	}
	ringBounds := toSceneRect(ringLogical)
	ringRadii := [4]float32{}
	sc.AddQuad(scene.Quad{
		Bounds:      ringBounds,
		BorderColor: toSceneColor(nodeTheme.Focus.Resolve(nodeTheme)),
		BorderWidth: focusRingWidth,
		Radii:       ringRadii,
	})
	if isPrivate {
		sc.AddPrivateRoundedMask(ringBounds, ringRadii)
	}
	if enteredPrivate {
		sc.EndPrivate()
	}
}

func (p *framePipeline) paintBoundaryChildrenTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
) {
	for _, ch := range n.children {
		p.paintNodeWithPrivacyTx(sc, ch, th, parentOpacity, viewport, scale, tx, exemptPrivacy)
	}
}

func (p *framePipeline) paintBoundaryChildrenSafeTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	tx *presentRestartState,
	exemptPrivacy bool,
) (panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	p.paintBoundaryChildrenTx(sc, n, th, parentOpacity, viewport, scale, tx, exemptPrivacy)
	return nil
}

func (p *framePipeline) paintFallbackSubtreeTx(
	sc *scene.Scene,
	n *RenderNode,
	th *Theme,
	parentOpacity float32,
	clip Rect,
	scale float32,
	pushClip bool,
	clipRect Rect,
	tx *presentRestartState,
) (fbErr error) {
	m2 := sc.Mark()
	txMark2 := p.markCanvasPaintTx()
	defer func() {
		if r := recover(); r != nil {
			sc.Rewind(m2)
			p.rewindCanvasPaintTx(txMark2)
			if isUncatchablePanic(r) {
				panic(r)
			}
			if isOverlayTopologyRestart(r) {
				fbErr = errOverlayTopologyRestart
				return
			}
			fbErr = wrapBoundaryDoubleError(n.boundaryCold().err, recoveredToError(r))
		}
	}()
	if pushClip {
		sc.PushClip(toSceneRect(clipRect))
		p.pushPresentedRectClip(clipRect)
	}
	p.paintBoundaryChildrenTx(sc, n, th, parentOpacity, clip, scale, tx, false)
	if pushClip {
		p.popPresentedClip()
		sc.PopClip()
	}
	sc.ReleaseMark(m2)
	return nil
}

func (p *framePipeline) runFallbackInPaintTx(
	sc *scene.Scene,
	n *RenderNode,
	err error,
	th *Theme,
	parentOpacity float32,
	viewport Rect,
	scale float32,
	origBounds Rect,
	origClip Rect,
	tx *presentRestartState,
) error {
	wasCollapsed := n.flags&flagCollapsed != 0
	hadFocusWithin := n.flags&(flagHasFocus|flagHasFocusWithin) != 0
	focusRingRestart := false
	if tx != nil && tx.resolvedFocusRing.target.nodeID.Valid() {
		targetID := tx.resolvedFocusRing.target.nodeID
		target := p.tree.arena.resolve(targetID)
		focusRingRestart = targetID == n.id || isDescendantOrSelf(target, n)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if tx != nil && len(n.children) > 0 && enclosingOverlay(n) != nil {
			recordAndRemapPurgedSubtree(n.children, n, nil, nil, nil, &tx.purgedRefHosts, &tx.purgedNodeHosts)
		}
		tx.purgeBuiltOverlaysInSubtree(n.children)
		p.stageSubtreeUnmount(n.children)
		n.children = nil
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadNodeTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		p.tree.pruneOrphanObservers()
		if vp := visualParent(n); vp != nil {
			p.syncVisualParentChildren(vp)
		}
		p.syncFocusWithinChainIfNeeded()
		if hadFocusWithin && n.flags&(flagHasFocus|flagHasFocusWithin) == 0 {
			p.focusWithinClearedInPaint = true
		}
	}()
	appTheme := p.tree.app.Theme()
	dir := p.tree.effectiveLayoutDir()
	hadOverlay := subtreeContainsOverlay(n)
	hadDeferredHost := hadOverlay || subtreeContainsDeferredReconcileHost(n)
	hadHandles := subtreeHasAnyHandle(n.children)
	// Overlays, VirtualScroll rows, PinnedRows, queued scroll commands and
	// ActiveDescendant focus rings resolve handles before Paint, so a handle change needs another pass.
	hasHandleConsumers := tx != nil && (len(p.tree.overlayHostIDs) > 0 || len(p.tree.virtualScrollIDs) > 0 ||
		len(p.tree.pinnedRowIDs) > 0 || tx.scrollBatch.hasUnconsumed() || tx.resolvedFocusRing.watchesHandles)
	if hadDeferredHost || (hasHandleConsumers && hadHandles) {
		p.overlayUnmountedInPaint = true
	}
	inVirtualRow := p.tree != nil && enclosingVirtualScrollInDomain(n) != nil
	if fbErr := p.recoverBoundaryTx(n, err, appTheme, dir, tx, nil); fbErr != nil {
		if hadFocusWithin && n.flags&(flagHasFocus|flagHasFocusWithin) == 0 {
			p.focusWithinClearedInPaint = true
		}
		return fbErr
	}
	ov := enclosingOverlay(n)
	if !inVirtualRow {
		if ov != nil {
			if styleErr := p.runOverlayStylePhaseScoped(ov, n, overlayInheritedCtx(ov.overlayCold(), p.tree), tx, false); styleErr != nil {
				return styleErr
			}
		} else if styleErr := p.runStylePhaseScoped(p.tree.rootNode(), n, appTheme, dir, false, tx); styleErr != nil {
			return styleErr
		}
	}
	vp := visualParent(n)
	topologyRestart := focusRingRestart || hadDeferredHost || p.overlayUnmountedInPaint || subtreeContainsDeferredReconcileHost(n) || inVirtualRow ||
		(hasHandleConsumers && subtreeHasAnyHandle(n.children))
	activeSelRestart := tx != nil && tx.resolvedTextSel != nil && tx.resolvedTextSel.active
	modalOrOvRootRestart := ov != nil && (vp == nil || ov.overlayCold().spec.modal)
	pinnedRestart := vp != nil && vp.kind == kindPinnedRow
	focusWithinRestart := p.focusWithinClearedInPaint || (hadFocusWithin && n.flags&(flagHasFocus|flagHasFocusWithin) == 0)
	if topologyRestart || activeSelRestart || modalOrOvRootRestart || pinnedRestart || focusWithinRestart {
		flags := dirtyLayout | dirtyPaint | dirtySummary
		if inVirtualRow {
			flags |= dirtyStyle
		}
		p.tree.markDirty(n, flags)
		if pinnedRestart {
			p.tree.markDirty(vp, dirtyLayout|dirtyPaint|dirtySummary|dirtySemantics)
		}
		if modalOrOvRootRestart || (ov != nil && focusWithinRestart) {
			if ovCold := ov.overlayCold(); ovCold != nil {
				ovCold.ovDirty |= ovDirtySpec | ovDirtyStyle | ovDirtyLayout | ovDirtySummary | ovDirtyPaint
			}
			p.tree.markOverlaySubDirty(ov)
		}
		p.render.visualStale = true
		committed = true
		return errOverlayTopologyRestart
	}
	isWindowVisualRoot := vp == nil
	targetRect := origBounds
	if isWindowVisualRoot {
		targetRect = viewport
	}
	fbLID, didReset, layoutErr := p.computeFallbackLayoutScoped(n, targetRect, scale, tx)
	if layoutErr != nil {
		return layoutErr
	}
	// Sealed layers keep their handles: a fallback handle that is already owned
	// restarts the frame so the layer walk makes the later claimant lose (#H1).
	if didReset || p.layoutResetInPaint || (tx != nil && !p.absorbPaintFallback(n)) {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
		p.render.visualStale = true
		committed = true
		return errOverlayTopologyRestart
	}
	if isWindowVisualRoot {
		windowRootEmpty := fbLID == invalidLayoutID || viewport.Empty()
		if windowRootEmpty {
			p.syncNodeCollapsed(n, false)
			for _, ch := range n.children {
				p.setSubtreeCollapsed(ch, false)
			}
			n.bounds = Rect{}
			n.contentSize = Size{}
		} else {
			p.placeNode(n, 0, 0, scale, false)
		}
		for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
			cur.bounds = n.bounds
		}
		p.syncPinnedRowBindingsForSubtree(n, scale, windowRootEmpty)
		p.summarizeNode(p.tree.rootNode(), appTheme, viewport, false)
		clearWindowRootFallbackDirty(n)
		p.counters.Layouts++
		p.resolveEditableInSubtree(n, scale)
		if fbLID != invalidLayoutID && !viewport.Empty() {
			if fbErr := p.paintFallbackSubtreeTx(sc, n, th, parentOpacity, viewport, scale, false, Rect{}, tx); fbErr != nil {
				if errors.Is(fbErr, errOverlayTopologyRestart) {
					p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
					p.render.visualStale = true
					committed = true
				}
				return fbErr
			}
		}
		committed = true
		return nil
	}
	if targetRect.Width > 0 && targetRect.Height > 0 && fbLID != invalidLayoutID {
		p.placeNode(n, targetRect.X, targetRect.Y, scale, wasCollapsed)
		p.syncVisualParentChildren(vp)
		p.syncPinnedRowBindingsForSubtree(n, scale, false)
		fbClip := origClip.Intersect(targetRect)
		p.summarizeNode(n, th, fbClip, true)
		p.resolveEditableInSubtree(n, scale)
		if !fbClip.Empty() {
			if fbErr := p.paintFallbackSubtreeTx(sc, n, th, parentOpacity, fbClip, scale, true, targetRect, tx); fbErr != nil {
				if errors.Is(fbErr, errOverlayTopologyRestart) {
					p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
					p.render.visualStale = true
					committed = true
				}
				return fbErr
			}
		}
	} else {
		p.syncNodeCollapsed(n, wasCollapsed)
		for _, ch := range n.children {
			p.setSubtreeCollapsed(ch, wasCollapsed)
		}
		n.bounds = Rect{}
		n.contentSize = Size{}
		n.inkBounds = Rect{}
		n.clipRect = Rect{}
		n.hitExtent = Rect{}
		p.syncVisualParentChildren(vp)
		p.syncPinnedRowBindingsForSubtree(n, scale, true)
		p.resolveEditableInSubtree(n, scale)
	}
	if ov != nil {
		for cur := n.parentPtr; cur != nil && cur != ov; cur = cur.parentPtr {
			if sc := cur.scrollCold(); sc != nil {
				sc.invalidateContentCache()
			}
			p.aggregateNodeSummary(cur, nodeEffectiveTheme(cur, appTheme), nodeEffectiveChildClip(cur, cur.clipRect))
		}
		p.aggregateNodeSummary(ov, nodeEffectiveTheme(ov, appTheme), ov.clipRect)
	}
	p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
	committed = true
	return nil
}

func clearWindowRootFallbackDirty(n *RenderNode) {
	if n == nil {
		return
	}
	clearLayoutDirty(n)
	clearPaintDirty(n)
	const mask = dirtyLayout | subDirtyLayout | dirtyPaint | subDirtyPaint | subDirtyCanvasCheck
	for cur := n.parentPtr; cur != nil; cur = cur.parentPtr {
		cur.dirty &^= mask
	}
}

func shadowMaskExtentRect(bounds Rect, sh BoxShadow, scale float32) (Rect, bool) {
	shifted := Rect{
		X:      bounds.X + sh.Offset.X,
		Y:      bounds.Y + sh.Offset.Y,
		Width:  bounds.Width,
		Height: bounds.Height,
	}
	if toSceneRect(shifted).Inset(-sh.Spread).Empty() {
		return Rect{}, false
	}
	const minShadowSigma = 0.2
	sigma := max(sh.Blur*0.5, minShadowSigma/normalizeScale(scale))
	expand := sh.Spread + 3*sigma
	return expandRect(shifted, expand), true
}

func emitPrivateShadowMask(sc *scene.Scene, bounds Rect, sh BoxShadow, scale float32) {
	if shRect, ok := shadowMaskExtentRect(bounds, sh, scale); ok {
		sc.AddPrivateMask(toSceneRect(shRect))
	}
}

func (p *framePipeline) paintNodeBox(sc *scene.Scene, n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme, borderW [4]float32, radii [4]float32, scale float32, isPrivate bool) {
	elev := resolveElevation(rs, th)
	if elev.shadowSet {
		sh := elev.shadow
		sc.AddShadow(scene.Shadow{
			Bounds: toSceneRect(Rect{
				X:      n.bounds.X + sh.Offset.X,
				Y:      n.bounds.Y + sh.Offset.Y,
				Width:  n.bounds.Width,
				Height: n.bounds.Height,
			}),
			Radii:  radii,
			Blur:   sh.Blur,
			Spread: sh.Spread,
			Color:  toSceneColor(elev.shadowColor),
		})
		if isPrivate {
			emitPrivateShadowMask(sc, n.bounds, sh, scale)
		}
	}
	bg := elev.bg
	rawHasBorder := borderW[0] > 0 || borderW[1] > 0 || borderW[2] > 0 || borderW[3] > 0
	var borderC ResolvedColor
	if rawHasBorder && rs != nil {
		if isResolved {
			borderC = rs.borderC
		} else {
			borderC = rs.resolveBorderColor(th)
		}
	}
	hasBorder := rawHasBorder && borderC.A > 0
	useInnerBorder := !hasBorder && elev.innerBorderW > 0
	redacted := n.flags&flagRedacted != 0 && !n.bounds.Empty()
	if bg.A <= 0 && !hasBorder && !useInnerBorder && !redacted {
		return
	}
	q := scene.Quad{
		Bounds: toSceneRect(n.bounds),
		Fill:   toSceneColor(bg),
		Radii:  radii,
		Redact: redacted,
	}
	if !hasBorder {
		if useInnerBorder {
			ib := elev.innerBorder
			if elev.precompositeHighlight {
				ib = blendColorOver(ib, bg)
			}
			q.BorderColor = toSceneColor(ib)
			q.BorderWidth = elev.innerBorderW
		}
		sc.AddQuad(q)
	} else {
		q.BorderColor = toSceneColor(borderC)
		if allEqual4(borderW) {
			q.BorderWidth = borderW[0]
			sc.AddQuad(q)
		} else {
			sc.AddBorderQuad(q, borderW)
		}
	}
	if isPrivate {
		sc.AddPrivateRoundedMask(toSceneRect(n.bounds), radii)
	}
}

func unionGlyphInkBounds(fonts *text.FontSystem, glyphs []text.Glyph, originX, baseY, invScale float32, ink Rect) (Rect, bool) {
	if fonts == nil {
		return ink, false
	}
	hit := false
	for _, g := range glyphs {
		x0, y0, x1, y1, ok := fonts.GlyphInkBounds(scene.GlyphKey{
			Face:  g.Face,
			Glyph: g.ID,
			Size:  g.Size,
		})
		if !ok {
			continue
		}
		gr := Rect{
			X:      originX + (g.X+float32(x0))*invScale,
			Y:      baseY + (g.Y+float32(y0))*invScale,
			Width:  float32(x1-x0) * invScale,
			Height: float32(y1-y0) * invScale,
		}
		ink = ink.Union(gr)
		hit = true
	}
	return ink, hit
}

func accumulatePrivateLineInk(
	fonts *text.FontSystem,
	line *text.Line,
	originX, contentY, baseY, lineW, invScale, fontSize float32,
	underline UnderlineStyle,
	ink Rect,
) Rect {
	if len(line.Glyphs) > 0 {
		var hitGlyphBounds bool
		ink, hitGlyphBounds = unionGlyphInkBounds(fonts, line.Glyphs, originX, baseY, invScale, ink)
		topY := contentY + (line.Baseline-line.Ascent)*invScale
		botY := contentY + (line.Baseline+line.Descent)*invScale
		minX := originX + min(line.InkLeft, line.GlyphLeft)*invScale
		maxX := originX + max(line.InkRight, line.GlyphRight, line.Width)*invScale
		if !hitGlyphBounds {
			minX = min(minX, originX)
			maxX = max(maxX, originX+max(lineW, 0))
		}
		ink = ink.Union(Rect{X: minX, Y: topY, Width: max(maxX-minX, 0), Height: max(botY-topY, 0)})
	}
	if underline != UnderlineNone && lineW > 0 {
		uy, uthick := textUnderlineSpan(baseY, fontSize)
		ink = ink.Union(Rect{X: originX, Y: uy, Width: lineW, Height: uthick})
	}
	return ink
}

func resolveReadOnlySelectionColor(th *Theme, paintActive bool) ResolvedColor {
	if th == nil {
		th = &lightThemeBase
	}
	if !paintActive && th.SelectionInactive != (Color{}) {
		return th.SelectionInactive.Resolve(th)
	}
	return th.Selection.Resolve(th)
}

func paintReadOnlyTextSelectionHighlight(sc *scene.Scene, n *RenderNode, scale float32, th *Theme, tx *presentRestartState) {
	if tx == nil || tx.resolvedTextSel == nil {
		return
	}
	sa, sb, paintActive, ok := tx.resolvedTextSel.rangeForNode(n.id)
	if !ok {
		return
	}
	selCol := toSceneColor(resolveReadOnlySelectionColor(th, paintActive))
	if selCol.A <= 0 {
		return
	}
	var rectBuf [8]Rect
	rects := textSelectionLineRectsInContentCoords(n, sa, sb, scale, rectBuf[:0])
	for _, r := range rects {
		if r.Empty() {
			continue
		}
		sc.AddQuad(scene.Quad{
			Bounds: toSceneRect(r),
			Fill:   selCol,
		})
	}
}

func (p *framePipeline) paintTextNode(sc *scene.Scene, n *RenderNode, scale float32) Rect {
	return p.paintTextNodeWithSelection(sc, n, nil, scale, nil)
}

func (p *framePipeline) paintTextNodeWithSelection(sc *scene.Scene, n *RenderNode, nodeTheme *Theme, scale float32, tx *presentRestartState) Rect {
	if n.cold == nil || n.cold.text == nil {
		return Rect{}
	}
	tc := n.cold.text
	if tc.redacted {
		return Rect{}
	}
	scale = normalizeScale(scale)
	contentX, contentY, availW := textContentBox(n)
	if tc.para == nil {
		p.layoutTextForWidth(n, availW, scale)
	}
	if tc.para == nil {
		return Rect{}
	}
	if tc.rich != nil && len(tc.rich.spans) > 0 {
		return p.paintRichTextNodeWithSelection(sc, n, tc, nodeTheme, scale, contentX, contentY, availW, tx)
	}
	// Paint selection highlight before the col.A <= 0 early exit so transparent
	// selectable text still shows selection while never expanding private textInk.
	paintReadOnlyTextSelectionHighlight(sc, n, scale, nodeTheme, tx)
	col := toSceneColor(tc.color)
	if col.A <= 0 {
		return Rect{}
	}
	invScale := 1 / scale
	isPrivate := n.flags&flagPrivate != 0 && sc.PrivateDepth() > 0
	var textInk Rect
	for i := range tc.para.Lines {
		line := &tc.para.Lines[i]
		lineW := line.Width * invScale
		originX := contentX + alignedLineOffsetX(availW, lineW, tc.textAlign, line.RightToLeft)
		baseY := contentY + line.Baseline*invScale
		if len(line.Glyphs) > 0 {
			buf := sc.GlyphBufferN(len(line.Glyphs))
			for _, g := range line.Glyphs {
				buf = append(buf, scene.Glyph{
					Key: scene.GlyphKey{
						Face:  g.Face,
						Glyph: g.ID,
						Size:  g.Size * invScale,
					},
					X:     originX + g.X*invScale,
					Y:     baseY + g.Y*invScale,
					Color: col,
				})
			}
			sc.AddGlyphs(buf)
		}
		effFontSize := effectiveNodeFontSize(tc.fontSize, tc.lastEnv)
		var ulRect Rect
		if tc.underline == UnderlineWavy && lineW > 0 {
			ulRect = p.paintWavyUnderline(sc, originX, originX, originX+lineW, baseY, tc.fontSize, tc.lastEnv.effectiveTextScale, scale, col)
		} else if tc.underline != UnderlineNone && lineW > 0 {
			paintTextUnderline(sc, originX, baseY, lineW, effFontSize, tc.underline, col)
		}
		if isPrivate {
			textInk = accumulatePrivateLineInk(p.fonts, line, originX, contentY, baseY, lineW, invScale, effFontSize, tc.underline, textInk)
			textInk = textInk.Union(ulRect)
		}
	}
	if isPrivate && !textInk.Empty() {
		sc.AddPrivateMask(toSceneRect(n.bounds.Union(textInk)))
	}
	return Rect{}
}

func alignedLineOffsetX(availW, lineW float32, align Align, rtl bool) float32 {
	rem := availW - lineW
	switch align {
	case Center:
		return rem * 0.5
	case End:
		if rtl {
			return 0
		}
		return rem
	default:
		if rtl {
			return rem
		}
		return 0
	}
}

func textUnderlineSpan(baseY, fontSize float32) (y, thickness float32) {
	if fontSize <= 0 || !isFinite(fontSize) {
		fontSize = defaultFontSize
	}
	thickness = max(1, fontSize/14)
	y = baseY + max(1.5, fontSize*0.12)
	return y, thickness
}

func paintTextUnderline(sc *scene.Scene, x, baseY, width, fontSize float32, style UnderlineStyle, col scene.Color) {
	y, thickness := textUnderlineSpan(baseY, fontSize)
	switch style {
	case UnderlineSolid:
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: x, Y: y, W: width, H: thickness},
			Fill:   col,
		})
	case UnderlineDotted:
		step := thickness * 2.5
		for dx := float32(0); dx < width; dx += step {
			segW := min(thickness, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineDashed:
		dash := thickness * 4
		gap := thickness * 2
		for dx := float32(0); dx < width; dx += dash + gap {
			segW := min(dash, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineNone:
	default:
	}
}

func clearPaintDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	n.dirty &^= dirtyPaint | subDirtyPaint | subDirtyCanvasCheck
	for _, ch := range n.children {
		clearPaintDirty(ch)
	}
}

func resolvedRadii(rs *resolvedStyle, dir LayoutDirection) [4]float32 {
	if rs == nil {
		return [4]float32{}
	}
	r := rs.radii
	if rs.set[1]&sRadiusLogical == 0 {
		return r
	}
	lr := rs.paintRareValues().radiiLogical
	rtl := dir == LayoutDirectionRightToLeft
	if rs.set[1]&sRadiusTopStart != 0 {
		if rtl {
			r[1] = lr[0]
		} else {
			r[0] = lr[0]
		}
	}
	if rs.set[1]&sRadiusTopEnd != 0 {
		if rtl {
			r[0] = lr[1]
		} else {
			r[1] = lr[1]
		}
	}
	if rs.set[1]&sRadiusBottomEnd != 0 {
		if rtl {
			r[3] = lr[2]
		} else {
			r[2] = lr[2]
		}
	}
	if rs.set[1]&sRadiusBottomStart != 0 {
		if rtl {
			r[2] = lr[3]
		} else {
			r[3] = lr[3]
		}
	}
	return r
}

func hasPositiveRadius(r [4]float32) bool {
	return r[0] > 0 || r[1] > 0 || r[2] > 0 || r[3] > 0
}

func allEqual4(a [4]float32) bool {
	return a[0] == a[1] && a[1] == a[2] && a[2] == a[3]
}

func toSceneColor(c ResolvedColor) scene.Color {
	return scene.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

func toSceneRect(r Rect) scene.Rect {
	return scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}

func fromSceneRect(r scene.Rect) Rect {
	return Rect{X: r.X, Y: r.Y, Width: r.W, Height: r.H}
}
