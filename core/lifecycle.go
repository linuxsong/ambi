package core

import (
	"slices"
	"time"
)

const maxPostCommitEventsPerBatch = 256

// framePhaseDirtyMask excludes dirtySemantics because idIndex staleness is
// tracked solely by treeStore.ids.dirty.
const framePhaseDirtyMask = dirtyReconcile | subDirtyReconcile |
	dirtyStyle | subDirtyStyle |
	dirtyLayout | subDirtyLayout |
	dirtyPaint | subDirtyPaint |
	dirtySummary | subDirtySummary

type lifecycleHub struct {
	pendingUnmount []*RenderNode
	pendingMount   []NodeID
	postEvents     []func()
}

func (p *framePipeline) enqueuePostEvent(fn func()) {
	if p == nil || fn == nil {
		return
	}
	p.lifecycle.postEvents = append(p.lifecycle.postEvents, fn)
}

func (p *framePipeline) viewportChanged() bool {
	return p.viewWidth != p.lastWidth || p.viewHeight != p.lastHeight || normalizeScale(p.viewScale) != p.lastScale
}

func (p *framePipeline) hasFrameWork() bool {
	if p == nil || p.tree == nil {
		return false
	}
	if p.tree.rootSub.needsRun(p.tree.app) || p.tree.ids.dirty || p.render.visualStale || p.viewportChanged() {
		return true
	}
	root := p.tree.rootNode()
	return root != nil && (root.dirty&framePhaseDirtyMask != 0 || root.inhDirtyMask() != 0)
}

func (p *framePipeline) runFrame() {
	p.checkWritablePhase("runFrame")
	if p == nil || p.tree == nil {
		return
	}
	app := p.tree.app
	if !p.manualClock {
		p.now = time.Now()
	}
	needFrame := p.hasFrameWork()
	hasPostEvents := len(p.lifecycle.postEvents) > 0
	if !needFrame && !hasPostEvents {
		return
	}
	app.Batch(func() {
		if !needFrame {
			app.withPhase(phaseDraining, p.drainPostEvents)
			return
		}
		p.executeFramePipeline(app)
	})
	if p.win != nil && p.win.drainAppWork() {
		app.notifyResolveWaiters(p.win)
	}
}

func (p *framePipeline) executeFramePipeline(app *App) {
	baseCx := p.tree.baseCx()
	baseCx.now = p.now
	layoutsBefore := p.counters.Layouts
	vpChanged := p.viewportChanged()
	scale := normalizeScale(p.viewScale)

	root := p.tree.rootNode()
	if p.tree.rootSub.needsRun(app) || (root != nil && root.dirty&(dirtyReconcile|subDirtyReconcile) != 0) {
		p.tree.nodeErrors = p.tree.nodeErrors[:0]
		st := p.tree.runRootPhase1(p.rootEl, baseCx, false)
		p.appendLifecycleFromPhase1(st)
		p.counters.Renders++
		root = p.tree.rootNode()
	}
	if root != nil {
		if vpChanged {
			p.render.visualStale = true
		}
		p.runStylePhase(root, baseCx.theme, baseCx.layoutDir, false)
		p.runLayoutPhase(root, p.viewWidth, p.viewHeight, scale, false)
		viewport := Rect{Width: p.viewWidth, Height: p.viewHeight}
		p.runSummaryPhase(root, baseCx.theme, viewport, false)
		p.runPaintPhase(root, baseCx.theme, p.viewWidth, p.viewHeight, scale)
	} else {
		p.clearEmptyFrame(baseCx.theme, p.viewWidth, p.viewHeight, scale)
	}
	if p.tree.ids.dirty {
		p.tree.ids.rebuild(root, p.tree.allowDuplicateIDs)
	}
	p.commitAndDrain(root, baseCx, p.counters.Layouts != layoutsBefore)
}

func (p *framePipeline) appendLifecycleFromPhase1(st *phase1State) {
	if st == nil {
		return
	}
	if len(st.pendingUnmount) > 0 {
		p.lifecycle.pendingUnmount = append(p.lifecycle.pendingUnmount, st.pendingUnmount...)
		st.pendingUnmount = st.pendingUnmount[:0]
	}
	for _, n := range st.pendingMount {
		if n != nil && n.flags&flagDead == 0 && n.id != 0 {
			p.lifecycle.pendingMount = append(p.lifecycle.pendingMount, n.id)
		}
	}
	st.pendingMount = st.pendingMount[:0]
}

func (p *framePipeline) commitAndDrain(root *RenderNode, baseCx *Cx, layoutsChanged bool) {
	unmount := p.lifecycle.pendingUnmount
	p.lifecycle.pendingUnmount = nil
	mount := p.lifecycle.pendingMount
	p.lifecycle.pendingMount = nil

	var unmountSlots, discardSlots []*componentSlot
	for _, u := range unmount {
		if u == nil || u.flags&flagDead != 0 {
			continue
		}
		if u.cold != nil && u.cold.comp != nil {
			if u.flags&flagMounted != 0 {
				unmountSlots = append(unmountSlots, u.cold.comp)
			} else {
				discardSlots = append(discardSlots, u.cold.comp)
			}
		}
		markNodeDead(p.tree, u)
	}
	p.tree.arena.drainPendingFree(nil)

	if root != nil && layoutsChanged {
		commitPrevBounds(root)
	}

	hasDrainWork := len(discardSlots) > 0 || len(unmountSlots) > 0 || len(mount) > 0 || len(p.lifecycle.postEvents) > 0
	if !hasDrainWork {
		return
	}
	p.tree.app.withPhase(phaseDraining, func() {
		for _, slot := range discardSlots {
			slot.discard()
		}
		runComponentUnmounts(unmountSlots)
		for _, id := range mount {
			if p.win != nil && p.win.closed {
				return
			}
			n := p.tree.arena.resolve(id)
			if n == nil || n.cold == nil || n.cold.comp == nil {
				continue
			}
			nodeCx := p.tree.buildNodeCx(n, baseCx)
			n.flags |= flagMounted
			n.cold.comp.commitMount(nodeCx)
		}
		p.drainPostEvents()
	})
}

func (p *framePipeline) drainPostEvents() {
	if p == nil || len(p.lifecycle.postEvents) == 0 {
		return
	}
	q := p.lifecycle.postEvents
	count := min(len(q), maxPostCommitEventsPerBatch)
	batch := slices.Clone(q[:count])
	rem := copy(q, q[count:])
	clear(q[rem:])
	p.lifecycle.postEvents = q[:rem]

	idx := 0
	completed := false
	defer func() {
		if completed || idx+1 >= len(batch) || (p.win != nil && p.win.closed) {
			return
		}
		tail := batch[idx+1:]
		merged := make([]func(), len(tail)+len(p.lifecycle.postEvents))
		n := copy(merged, tail)
		copy(merged[n:], p.lifecycle.postEvents)
		p.lifecycle.postEvents = merged
	}()

	for idx = range batch {
		if p.win != nil && p.win.closed {
			completed = true
			return
		}
		fn := batch[idx]
		batch[idx] = nil
		if fn != nil {
			fn()
		}
	}
	completed = true
}

func callSlotUnmount(slot *componentSlot) (panicVal any) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
		}
	}()
	slot.commitUnmount()
	return nil
}

func runComponentUnmounts(slots []*componentSlot) {
	var firstPanic any
	hasPanic := false
	for _, slot := range slots {
		if slot == nil {
			continue
		}
		if pv := callSlotUnmount(slot); pv != nil && !hasPanic {
			firstPanic = pv
			hasPanic = true
		}
	}
	if hasPanic {
		panic(firstPanic)
	}
}
