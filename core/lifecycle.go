package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/text"
)

const maxPostCommitEventsPerBatch = 256

type pendingBoundaryError struct {
	fn  func(error)
	err error
}

type lifecycleHub struct {
	pendingUnmount []*RenderNode
	pendingMount   []*componentSlot
	pendingOnError []pendingBoundaryError
	postEvents     []func()
}

func (lh *lifecycleHub) resetFrame() {
	clear(lh.pendingUnmount)
	lh.pendingUnmount = lh.pendingUnmount[:0]
	clear(lh.pendingMount)
	lh.pendingMount = lh.pendingMount[:0]
	clear(lh.pendingOnError)
	lh.pendingOnError = lh.pendingOnError[:0]
}

type paintReadCtx struct {
	app        *App
	readTarget *readRecorder
	verify     *verifyReadContext
	now        time.Time
	moving     *bool
}

func (c *paintReadCtx) init(app *App, rec *readRecorder, now time.Time, moving *bool) {
	c.app = app
	c.readTarget = rec
	c.verify = nil
	c.now = now
	c.moving = moving
}

func (c *paintReadCtx) initVerify(app *App, vrc *verifyReadContext, now time.Time) {
	c.app = app
	c.readTarget = nil
	c.verify = vrc
	c.now = now
	c.moving = nil
}

func (c *paintReadCtx) recordRead(dep depNode) {
	if c == nil || c.readTarget == nil || c.verify != nil || c.app.isVerifyReadOnly() {
		return
	}
	c.readTarget.record(dep)
}

func (c *paintReadCtx) frameTime() time.Time {
	if c == nil {
		return time.Time{}
	}
	return c.now
}

func (c *paintReadCtx) stillMoving() {
	if c != nil && c.moving != nil {
		*c.moving = true
	}
}

type framePipeline struct {
	app                       *App
	win                       *Window
	tree                      *treeStore
	render                    renderBridge
	lifecycle                 lifecycleHub
	counters                  corebridge.FrameCounters
	rootSub                   *nodeSubscriber
	rootEl                    Element
	lastWidth                 float32
	lastHeight                float32
	lastScale                 float32
	now                       time.Time
	moving                    bool
	verifyIncremental         bool
	verifyMode                bool
	verifyCtx                 *verifyReadContext
	tape                      *verifyBuildTape
	lastVerifyErr             error
	keepLayoutDirtyAfterPaint bool
	paintRC                   paintReadCtx
}

func newFramePipeline(app *App, win *Window, fonts *text.FontSystem, width, height, scale float32, allowDupIDs, verifyInc bool) *framePipeline {
	tree := newTreeStore(app, fonts, scale, allowDupIDs)
	return &framePipeline{
		app:               app,
		win:               win,
		tree:              tree,
		render:            newRenderBridge(width, height, scale),
		rootSub:           newNodeSubscriber(tree, 0, subReconcile),
		verifyIncremental: verifyInc,
	}
}

func (p *framePipeline) effectiveTheme() *Theme {
	if p.win != nil && p.win.theme != nil {
		return p.win.theme
	}
	if p.app != nil {
		return p.app.Theme()
	}
	return &lightThemeBase
}

func (p *framePipeline) effectiveLayoutDir() LayoutDirection {
	if p.win != nil && p.win.layoutDir != LayoutDirectionAutomatic {
		return p.win.layoutDir
	}
	if p.app != nil {
		return p.app.LayoutDirection()
	}
	return LayoutDirectionLeftToRight
}

func (p *framePipeline) runFrame(forceReconcile bool) {
	p.moving = false
	p.keepLayoutDirtyAfterPaint = false
	root := p.tree.rootNode()
	needReconcile := forceReconcile || root == nil || p.rootSub.needsRun(p.app) || root.dirty&(dirtyReconcile|subDirtyReconcile) != 0
	needStyle := needReconcile || (root != nil && (root.dirty&(dirtyStyle|subDirtyStyle) != 0 || root.inhDirtyMask() != 0))
	needLayout := needReconcile || (root != nil && root.dirty&(dirtyLayout|subDirtyLayout) != 0) ||
		p.render.width != p.lastWidth || p.render.height != p.lastHeight || p.render.scale != p.lastScale
	needPaint := needReconcile || p.render.visualStale || (root != nil && root.dirty&(dirtyPaint|subDirtyPaint) != 0)
	if !needReconcile && !needStyle && !needLayout && !needPaint {
		return
	}

	var preSnap *preFrameOracleState
	if p.verifyIncremental {
		preSnap = p.capturePreFrameOracle()
		p.tape = newVerifyBuildTape()
	} else {
		p.tape = nil
	}

	p.lifecycle.resetFrame()
	if needReconcile {
		p.tree.nodeErrors = p.tree.nodeErrors[:0]
		p.app.withPhase(phaseBuild, func() {
			st := newPhase1State(p.tree, p.tape, p.rootSub)
			baseCx := &Cx{
				app:            p.app,
				theme:          p.effectiveTheme(),
				themeDep:       p.tree.themeDep,
				layoutDir:      p.effectiveLayoutDir(),
				window:         p.win,
				defaultEnvDeps: p.tree.defaultEnvDeps,
				now:            p.now,
			}
			root = st.runRoot(p.rootEl, baseCx, false)
			for _, n := range st.pendingUnmount {
				p.markSubtreeDead(n)
			}
			p.lifecycle.pendingUnmount = append(p.lifecycle.pendingUnmount, st.pendingUnmount...)
			p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, st.pendingMount...)
		})
		p.counters.Renders++
	}
	if root != nil && (needReconcile || needStyle || root.dirty&(dirtyStyle|subDirtyStyle) != 0 || root.inhDirtyMask() != 0) {
		p.app.withPhase(phaseStyle, func() {
			p.runStylePhase(root, p.effectiveTheme(), p.effectiveLayoutDir(), false)
		})
	}
	if root != nil && (needLayout || root.dirty&(dirtyLayout|subDirtyLayout) != 0) {
		p.app.withPhase(phaseMeasure, func() {
			p.runLayoutPhase(root, p.render.width, p.render.height, p.render.scale, false)
		})
		root = p.tree.rootNode()
	}
	if root != nil && (needPaint || root.dirty&(dirtySummary|subDirtySummary) != 0) {
		p.runSummaryPhase(root, Rect{Width: p.render.width, Height: p.render.height}, false)
	}
	if root != nil && (needPaint || p.render.visualStale || root.dirty&(dirtyPaint|subDirtyPaint) != 0) {
		p.app.withPhase(phasePaint, func() {
			p.runPaintPhase(root, p.effectiveTheme())
		})
	}
	if p.tree.ids.dirty || (root != nil && root.dirty&(dirtySemantics|subDirtySemantics) != 0) {
		p.tree.rebuildIDIndex()
		p.clearSemanticsDirty(root)
	}
	if p.verifyIncremental && preSnap != nil {
		p.lastVerifyErr = p.verifyFrameAgainstOracle(preSnap)
		p.tape = nil
	}
	p.commitAndDrain(root)
}

func (p *framePipeline) markSubtreeDead(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	for _, ch := range n.children {
		p.markSubtreeDead(ch)
	}
	p.tree.detachLayoutSubtree(n)
	p.tree.arena.markDead(n)
}

func (p *framePipeline) clearSemanticsDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty &^= dirtySemantics | subDirtySemantics
	for _, ch := range n.children {
		p.clearSemanticsDirty(ch)
	}
}

func (p *framePipeline) commitAndDrain(root *RenderNode) {
	unmountRoots := p.lifecycle.pendingUnmount
	p.lifecycle.pendingUnmount = nil
	mounts := p.lifecycle.pendingMount
	p.lifecycle.pendingMount = nil
	p.collectPendingBoundaryErrors(root)
	errCallbacks := p.lifecycle.pendingOnError
	p.lifecycle.pendingOnError = nil

	var unmountSlots []*componentSlot
	var discardSlots []*componentSlot
	for _, u := range unmountRoots {
		collectSubtreeSlotsPostOrder(u, &unmountSlots, &discardSlots)
	}
	p.tree.arena.drainPendingFree(func(n *RenderNode) {
		p.tree.clearNodeRefs(n)
		if n.layoutID != invalidLayoutID {
			p.tree.layout.Remove(n.layoutID)
			n.layoutID = invalidLayoutID
		}
	})
	p.refreshPrevValues(root)
	p.drainPostCommit(unmountSlots, discardSlots, mounts, errCallbacks)
}

func collectSubtreeSlotsPostOrder(n *RenderNode, unmountSlots, discardSlots *[]*componentSlot) {
	if n == nil {
		return
	}
	for _, ch := range n.children {
		collectSubtreeSlotsPostOrder(ch, unmountSlots, discardSlots)
	}
	if n.cold == nil || n.cold.comp == nil {
		return
	}
	if n.flags&flagMounted != 0 {
		*unmountSlots = append(*unmountSlots, n.cold.comp)
		n.flags &^= flagMounted
		return
	}
	*discardSlots = append(*discardSlots, n.cold.comp)
}

func (p *framePipeline) collectPendingBoundaryErrors(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.cold != nil && n.cold.boundary != nil {
		b := n.cold.boundary
		if b.failed && !b.errReported {
			b.errReported = true
			if b.onError != nil {
				p.lifecycle.pendingOnError = append(p.lifecycle.pendingOnError, pendingBoundaryError{
					fn:  b.onError,
					err: b.err,
				})
			}
		}
	}
	for _, ch := range n.children {
		p.collectPendingBoundaryErrors(ch)
	}
}

func (p *framePipeline) refreshPrevValues(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.prevBounds = n.bounds
	n.prevFlags = n.flags
	n.prevOpacity = n.opacity
	n.setPrevLayoutDir(n.effectiveLayoutDir())
	for _, ch := range n.children {
		p.refreshPrevValues(ch)
	}
}

func (p *framePipeline) drainPostCommit(unmountSlots, discardSlots, mounts []*componentSlot, errCallbacks []pendingBoundaryError) {
	p.app.withPhase(phaseDraining, func() {
		for _, slot := range discardSlots {
			slot.discard()
		}
		for _, slot := range unmountSlots {
			slot.commitUnmount()
		}
		mountCx := &Cx{
			app:            p.app,
			theme:          p.effectiveTheme(),
			themeDep:       p.tree.themeDep,
			layoutDir:      p.effectiveLayoutDir(),
			window:         p.win,
			defaultEnvDeps: p.tree.defaultEnvDeps,
			now:            p.now,
		}
		for _, slot := range mounts {
			slot.commitMount(mountCx)
		}
		p.markMountedComponents(p.tree.rootNode())
		for _, cb := range errCallbacks {
			cb.fn(cb.err)
		}
		p.drainPostEvents()
	})
	p.app.drainExternalPosts()
	p.app.drainPost()
}

func (p *framePipeline) markMountedComponents(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.cold != nil && n.cold.comp != nil && n.cold.comp.mounted {
		n.flags |= flagMounted
	}
	for _, ch := range n.children {
		p.markMountedComponents(ch)
	}
}

func (p *framePipeline) drainPostEvents() {
	processed := 0
	for len(p.lifecycle.postEvents) > 0 && processed < maxPostCommitEventsPerBatch {
		ev := p.lifecycle.postEvents[0]
		p.lifecycle.postEvents[0] = nil
		p.lifecycle.postEvents = p.lifecycle.postEvents[1:]
		if ev != nil {
			ev()
		}
		processed++
	}
	if len(p.lifecycle.postEvents) == 0 {
		p.lifecycle.postEvents = p.lifecycle.postEvents[:0]
	}
}
