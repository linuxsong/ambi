package ui

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/scene"
)

// verifyPass records application callback results for one build pass. The
// reference build replays those results, never invoking application code a
// second time. Calls are keyed so map iteration order is immaterial.
type verifyPass struct {
	replaying   bool
	repaint     bool
	calls       map[string][]verifyCall
	next        map[string]int
	memo        map[string]any
	active      []*verifyCall
	events      []verifyEvent
	forEachFull map[*forEachSlot]bool
	// styleSources maps the key of each style reader in an imported tape to
	// the build holding the tape (patchStyleTapes).
	styleSources map[string]*viewBuildCache
	imageSizes   map[*ImageData]*verifyImageSizeQueue
}

type verifyImageSizeQueue struct {
	sizes [][2]int
	next  int
}

type verifyCall struct {
	value  any
	before *verifyEffects
	after  *verifyEffects
}

// verifyEvent is a recorded callback, or a marker (nested) standing for the
// tape of views[view] of the build whose tape holds it. An anchor marks a
// style reader whose state style calls, under key, follow the state rather
// than the build (watchStyle).
type verifyEvent struct {
	key    string
	call   verifyCall
	memo   bool
	nested bool
	anchor bool
	view   int
}

// A cached view carries only the callback inputs needed by the full oracle:
// its own, and markers for the views within it, whose builds carry theirs.
// A view rebuilt by paths keeps its tape (see rebuildPath).
type verifyViewTape []verifyEvent

func (w *windowRuntime) verifyViewBuild(dst **verifyViewTape) func() {
	p := w.verify
	if p == nil || p.replaying {
		return nil
	}
	start := len(p.events)
	return func() {
		var tape verifyViewTape
		for _, event := range p.events[start:] {
			// Render and component outputs already live in viewEntry.el/comps.
			// Historical calls must not shift the oracle's current ordinals.
			if strings.HasPrefix(event.key, "Render:") || strings.HasPrefix(event.key, "Component:") {
				continue
			}
			tape = append(tape, event)
		}
		*dst = &tape
	}
}

// verifyStart is where the events of a view made from now on start, or -1
// when no tape is recorded.
func (w *windowRuntime) verifyStart() int {
	if p := w.verify; p != nil && !p.replaying {
		return len(p.events)
	}
	return -1
}

// verifyNested replaces the events recorded since start, by a view just made
// within another, with a marker for views[view] of the build containing it.
func (w *windowRuntime) verifyNested(start, view int) {
	if start < 0 {
		return
	}
	p := w.verify
	p.events = append(p.events[:start], verifyEvent{nested: true, view: view})
}

// verifyViewReuse imports the tapes of a reused build and of the builds
// within it for the reference build. The events are not recorded again: a
// marker stands for them (verifyNested).
func (w *windowRuntime) verifyViewReuse(c *viewBuildCache) {
	if p := w.verify; p != nil && !p.replaying {
		p.importTape(c)
	}
}

func (p *verifyPass) importTape(c *viewBuildCache) {
	if c.verify == nil {
		panic("incremental verification: reused view has no callback tape")
	}
	for _, event := range *c.verify {
		p.importEvent(c, event)
	}
}

func (p *verifyPass) importEvent(c *viewBuildCache, event verifyEvent) {
	switch {
	case event.anchor:
		if p.styleSources == nil {
			p.styleSources = make(map[string]*viewBuildCache)
		}
		p.styleSources[event.key] = c
	case event.nested:
		p.importTape(c.views[event.view])
	case event.memo:
		p.memo[event.key] = event.call.value
	default:
		p.calls[event.key] = append(p.calls[event.key], event.call)
	}
}

func newVerifyPass() *verifyPass {
	return &verifyPass{calls: make(map[string][]verifyCall), memo: make(map[string]any)}
}

func (p *verifyPass) replay() *verifyPass {
	var imageSizes map[*ImageData]*verifyImageSizeQueue
	if len(p.imageSizes) > 0 {
		imageSizes = make(map[*ImageData]*verifyImageSizeQueue, len(p.imageSizes))
		for img, q := range p.imageSizes {
			imageSizes[img] = &verifyImageSizeQueue{sizes: q.sizes}
		}
	}
	return &verifyPass{
		replaying: true, repaint: p.repaint, calls: p.calls, next: make(map[string]int), memo: p.memo,
		forEachFull: p.forEachFull, imageSizes: imageSizes,
	}
}

func (p *verifyPass) recordImageSize(img *ImageData, w, h int) {
	if p == nil || p.replaying || img == nil {
		return
	}
	if p.imageSizes == nil {
		p.imageSizes = make(map[*ImageData]*verifyImageSizeQueue)
	}
	q := p.imageSizes[img]
	if q == nil {
		q = &verifyImageSizeQueue{}
		p.imageSizes[img] = q
	}
	q.sizes = append(q.sizes, [2]int{w, h})
}

func (p *verifyPass) replayImageSize(img *ImageData) (int, int, bool) {
	if p == nil || !p.replaying || img == nil {
		return 0, 0, false
	}
	q := p.imageSizes[img]
	if q == nil || q.next >= len(q.sizes) {
		return 0, 0, false
	}
	sz := q.sizes[q.next]
	q.next++
	return sz[0], sz[1], true
}

func (w *windowRuntime) verifying() bool { return w.verify != nil && w.verify.replaying }

// verifyCulledChild paints a skipped subtree with its actual bindings. The
// caller rewinds the scene. Keep transition samples, wakeups and dynamic
// style outputs local, and make Derived reads use their read-only evaluator.
func (b *builder) verifyCulledChild(sc *scene.Scene, child *node, opacity float32) {
	q, f := *b, *b.f
	q.f, q.uncull, f.repainted = &f, true, true
	q.errs, q.motionStage, q.lifted = nil, &motionStage{}, nil
	f.exits, f.indParts, f.indNodes = nil, nil, nil
	if d := f.paintDyn; d != nil {
		f.paintDyn = &framePaintDyn{stateMasks: d.stateMasks, textColors: maps.Clone(d.textColors)}
	}
	wasChecking := q.w.rechecking
	q.w.rechecking = true
	defer func() { q.w.rechecking = wasChecking }()
	q.paintNode(sc, child, opacity)
	b.errs = append(b.errs, q.errs...)
}

// verifyMutation is called before a supported runtime mutation. Ordinary
// Render and row callbacks are pure, so they do not need state snapshots.
func (w *windowRuntime) verifyMutation() {
	p := w.verify
	if p == nil || p.replaying {
		return
	}
	for _, c := range p.active {
		if c.before == nil {
			c.before = captureVerifyEffects(w)
		}
	}
}

// verifyPureValue is for callbacks without a Cx, which cannot make supported
// runtime changes. User-owned side effects still happen only on the first call.
func verifyPureValue[T any](w *windowRuntime, key string, fn func() T) T {
	return verifyCallback(w, key, false, fn)
}

// verifyMemoValue replays a deterministic query without requiring the same
// number of lookups. List key remapping can stop at a different map entry,
// although both builds ask the same model for the same index.
func verifyMemoValue[T any](w *windowRuntime, key string, fn func() T) T {
	p := w.verify
	if p == nil {
		return fn()
	}
	if p.replaying {
		v, ok := p.memo[key]
		if !ok {
			panic(fmt.Sprintf("incremental verification: query %q has no recorded result", key))
		}
		if v == nil {
			var zero T
			return zero
		}
		return v.(T)
	}
	v := fn()
	p.memo[key] = v
	p.events = append(p.events, verifyEvent{key: key, call: verifyCall{value: v}, memo: true})
	return v
}

// verifyValue also records supported runtime changes made through a Cx. Only
// fields changed by the callback are replayed; layout and build state remain
// independently computed by the reference build.
func verifyValue[T any](w *windowRuntime, key string, fn func() T) T {
	return verifyCallback(w, key, true, fn)
}

func verifyCallback[T any](w *windowRuntime, key string, effects bool, fn func() T) T {
	p := w.verify
	if p == nil {
		return fn()
	}
	if p.replaying {
		i := p.next[key]
		if i >= len(p.calls[key]) {
			panic(fmt.Sprintf("incremental verification: callback %q[%d] has no recorded result", key, i))
		}
		p.next[key] = i + 1
		c := p.calls[key][i]
		if c.after != nil {
			c.after.apply(w, c.before)
		}
		// A nil interface has no dynamic type to assert.
		if c.value == nil {
			var zero T
			return zero
		}
		return c.value.(T)
	}
	c := verifyCall{}
	if effects {
		p.active = append(p.active, &c)
		defer func() { p.active = p.active[:len(p.active)-1] }()
	}
	v := fn()
	c.value = v
	if c.before != nil {
		c.after = captureVerifyEffects(w)
	}
	p.calls[key] = append(p.calls[key], c)
	p.events = append(p.events, verifyEvent{key: key, call: c})
	return v
}

// verificationClone has separate mutable runtime state and fresh layout and
// raster caches. Presented nodes and application descriptions are immutable
// inputs. Font caches are shared: their memoization does not change a frame's
// result or advance the font frame clock.
func (w *windowRuntime) verificationClone() *windowRuntime {
	c := &windowRuntime{
		app: w.app, id: w.id, title: w.title, direction: w.direction, root: w.root,
		gen: w.gen, outputs: w.outputs, presented: w.presented, semRev: w.semRev,
		needsFrame: w.needsFrame, renders: w.renders, layouts: w.layouts,
		building: w.building, passSeq: w.passSeq,
		focus: w.focus, focusWant: w.focusWant, revealFocus: w.revealFocus,
		focusVisible: w.focusVisible, composing: w.composing,
		toolbarFocus:     maps.Clone(w.toolbarFocus),
		openToolbarMenus: slices.Clone(w.openToolbarMenus),
		tabClose:         w.tabClose,
		selectionOwner:   w.selectionOwner,
		preedit:          w.preedit, preeditCaret: w.preeditCaret,
		compRevision: w.compRevision, editEpochSeq: w.editEpochSeq,
		scrollbarVisualEpoch:   w.scrollbarVisualEpoch,
		scrollbarVisualPending: w.scrollbarVisualPending,
		scrollbarFlashes:       slices.Clone(w.scrollbarFlashes),
		lastTextInput:          w.lastTextInput, keyCapture: w.keyCapture,
		focusAsked: w.focusAsked, scrollAsk: slices.Clone(w.scrollAsk),
		scrollCommands: slices.Clone(w.scrollCommands), scrollMotions: maps.Clone(w.scrollMotions),
		scrollBuild: cloneScrollTrial(w.scrollBuild), scrollAdvancing: w.scrollAdvancing,
		refAsk: w.refAsk,
		width:  w.width, height: w.height, scale: w.scale,
		bufferWidth: w.bufferWidth, bufferHeight: w.bufferHeight,
		minWidth: w.minWidth, minHeight: w.minHeight, maxWidth: w.maxWidth, maxHeight: w.maxHeight,
		fixedSize: w.fixedSize, normalWidth: w.normalWidth, normalHeight: w.normalHeight,
		winState:     Value[WindowState]{value: w.winState.value},
		winActive:    Value[bool]{value: w.winActive.value},
		frameTime:    w.frameTime,
		frameFixed:   w.frameFixed,
		frameSched:   frameScheduler{frameWallTime: w.frameSched.frameWallTime},
		restoreState: w.restoreState, preFullScreenState: w.preFullScreenState,
		placement: w.placement,
		env:       cloneWindowEnv(w.env),
		titleBar:  cloneVerifyTitleBar(w.titleBar), placeWindowControls: w.placeWindowControls,
		plat: w.plat, closed: w.closed, visible: w.visible, hidden: w.hidden,
		animating: w.animating, animOnly: w.animOnly, repaint: w.repaint,
		paintOnly: w.paintOnly, paintIDs: maps.Clone(w.paintIDs),
		animViews: slices.Clone(w.animViews), toasts: slices.Clone(w.toasts),
		toastSeq: w.toastSeq,
		tooltip:  w.tooltip, tipCandidate: w.tipCandidate, tipGen: w.tipGen,
		dismissed: maps.Clone(w.dismissed), dismissedIn: w.dismissedIn,
		menuByKey: w.menuByKey, menuBarFocus: w.menuBarFocus, hostUnsupported: w.hostUnsupported,
		fitPanel:        w.fitPanel,
		parent:          w.parent,
		children:        slices.Clone(w.children),
		verifySource:    w,
		debugLayout:     w.debugLayout,
		kind:            w.kind,
		modality:        w.modality,
		modalFilePanels: w.modalFilePanels,
		modalBlocked:    w.modalBlocked,
		// Input dispatch ownership, pendingInputs FIFO, safe-exit state,
		// pending close settlements, and lifecycle generations are intentionally
		// omitted so verification clones start isolated with zero queued input
		// or platform frame authority.
		hosts:       make(map[string]*hostState, len(w.hosts)),
		closedHosts: maps.Clone(w.closedHosts), failedHosts: maps.Clone(w.failedHosts),
	}
	c.handle = &Window{rt: c}
	c.states = cloneVerifyStates(w.states)
	c.sizeOwners = maps.Clone(w.sizeOwners)
	c.views = cloneVerifyViews(w, w.views, w.managedComponents, w.frameTx)
	c.componentSites = maps.Clone(w.componentSites)
	c.skipSlots = cloneVerifySkipSlots(w.skipSlots, c.views, false)
	c.forEaches = cloneVerifyForEaches(w.forEaches, c.views, false)
	c.keyed = cloneVerifyKeyed(w.keyed)
	if w.released != nil {
		r := *w.released
		c.released = &r
	}
	c.shared = make(map[string]*sharedLayout, len(w.shared))
	for k, v := range w.shared {
		x := *v
		c.shared[k] = &x
	}
	for k, v := range w.hosts {
		x := *v
		x.evals = maps.Clone(v.evals)
		x.headlessCmds = slices.Clone(v.headlessCmds)
		if v.snapImg != nil {
			im := *v.snapImg
			x.snapImg = &im
		}
		if v.optMenu != nil {
			op := *v.optMenu
			x.optMenu = &op
		}
		if v.ctxMenu != nil {
			cp := *v.ctxMenu
			cp.ms = cloneMenuState(v.ctxMenu.ms)
			x.ctxMenu = &cp
		}
		c.hosts[k] = &x
	}
	c.interact = cloneVerifyInteract(w.interact, w.hosts, c.hosts)
	return c
}

func cloneVerifyTitleBar(src *titleBarState) *titleBarState {
	if src == nil {
		return nil
	}
	cp := *src
	cp.drawn[0] = slices.Clone(src.drawn[0])
	cp.drawn[1] = slices.Clone(src.drawn[1])
	return &cp
}

func cloneVerifyHostPtr(id string, src *hostState, origHosts, clonedHosts map[string]*hostState) *hostState {
	if src == nil {
		return nil
	}
	if origHosts[id] == src && clonedHosts[id] != nil {
		return clonedHosts[id]
	}
	x := *src
	x.evals = nil
	x.headlessCmds = nil
	return &x
}

func cloneVerifyInteract(src interactionLedger, origHosts, clonedHosts map[string]*hostState) interactionLedger {
	out := src
	out.primary.gesture.unlock = gestureUnlock{}
	out.textClick.stop = nil
	out.inputCtx = discreteInputCtx{}
	out.hover = hoverOwnership{
		chain: slices.Clone(src.hover.chain),
	}
	if src.dnd != nil {
		d := *src.dnd
		if src.dnd.preview != nil {
			p := *src.dnd.preview
			d.preview = &p
		}
		out.dnd = &d
	}
	out.host.hoverSt = cloneVerifyHostPtr(src.host.hoverID, src.host.hoverSt, origHosts, clonedHosts)
	out.host.captureSt = cloneVerifyHostPtr(src.host.captureID, src.host.captureSt, origHosts, clonedHosts)
	out.host.retainedSt = cloneVerifyHostPtr(src.host.retainedID, src.host.retainedSt, origHosts, clonedHosts)
	return out
}

func (w *windowRuntime) verificationRepaintClone() (*windowRuntime, error) {
	c := w.verificationClone()
	if w.presented == nil {
		return c, nil
	}
	if w.presented.root != nil {
		c.direction = w.presented.root.ts.layoutDirection
	}
	base := w.presented.verifyBuild
	if base == nil || base.views == nil {
		return c, nil
	}
	c.views = cloneVerifyViews(w, base.views, nil, nil)
	for view, cur := range w.views {
		if cur == nil {
			continue
		}
		se := c.views[view]
		if se == nil {
			continue
		}
		if cur.dirty {
			se.dirty = true
		}
		for comp, cr := range cur.comps {
			if sr, ok := se.comps[comp]; ok && cr.dirty {
				sr.dirty = true
				se.comps[comp] = sr
			}
		}
	}
	c.componentSites = nil
	var initErr error
	for _, se := range c.views {
		if se == nil {
			continue
		}
		for comp, r := range se.comps {
			if site, ok := comp.(*componentSite); ok {
				if c.componentSites == nil {
					c.componentSites = make(map[componentSite]*componentSite)
				}
				c.componentSites[*site] = site
			}
			if slot, ok := comp.(*skipSlot); ok && initErr == nil {
				origK := slot.slotKey
				origK.owner = w.views[se.view]
				if w.skipSlots[origK] != slot {
					initErr = fmt.Errorf("ui: incremental verification: repaint missing committed skip slot %q", r.scope)
				}
			}
			if fs, ok := comp.(*forEachSlot); ok && initErr == nil {
				origK := fs.slotKey
				origK.owner = w.views[se.view]
				if w.forEaches[origK] != fs {
					initErr = fmt.Errorf("ui: incremental verification: repaint missing committed ForEach slot %q", r.scope)
				}
			}
		}
	}
	c.skipSlots = cloneVerifySkipSlots(w.skipSlots, c.views, true)
	c.forEaches = cloneVerifyForEaches(w.forEaches, c.views, true)
	return c, initErr
}

func cloneVerifyStates(src map[string]*elemState) map[string]*elemState {
	out := make(map[string]*elemState, len(src))
	for k, v := range src {
		out[k] = cloneVerifyState(v)
	}
	return out
}

func verifyScrollTrial(got, want *scrollTrial) error {
	if got == nil && want == nil {
		return nil
	}
	if got == nil || want == nil || got.consumed != want.consumed ||
		got.advancing != want.advancing || got.retrying != want.retrying ||
		!slices.EqualFunc(got.complete, want.complete, sameScrollSettlement) ||
		!slices.EqualFunc(got.errors, want.errors, func(a, b error) bool { return a.Error() == b.Error() }) {
		return fmt.Errorf("ui: incremental verification: accepted scroll requests or settlements differ")
	}
	if len(got.motions) != len(want.motions) {
		return fmt.Errorf("ui: incremental verification: scroll channel count %d != %d", len(got.motions), len(want.motions))
	}
	for id, a := range got.motions {
		b, ok := want.motions[id]
		if !ok {
			return fmt.Errorf("ui: incremental verification: missing scroll channel %q", id)
		}
		if !sameScrollSettlement(a.settled, b.settled) {
			return fmt.Errorf("ui: incremental verification: scroll settlement for %q differs", id)
		}
		// A full rebuild deliberately has its own slots. Frame and index
		// comparison already checks their logical identity.
		a.slot, a.leaf, a.settled = nil, nil, nil
		b.slot, b.leaf, b.settled = nil, nil, nil
		if a != b {
			return fmt.Errorf("ui: incremental verification: scroll channel %q: %+v != %+v", id, a, b)
		}
	}
	return nil
}

func sameScrollSettlement(a, b *scrollSettlement) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.gen == b.gen && a.order == b.order && a.owner == b.owner && a.target == b.target
}

func cloneMenuStack(src *menuStack) *menuStack {
	if src == nil {
		return nil
	}
	s := *src
	s.levels = slices.Clone(src.levels)
	return &s
}

func cloneMenuState(src *menuState) *menuState {
	if src == nil {
		return nil
	}
	m := *src
	if m.at != nil {
		p := *m.at
		m.at = &p
	}
	if m.anchor != nil {
		r := *m.anchor
		m.anchor = &r
	}
	if m.keyAt != nil {
		p := *m.keyAt
		m.keyAt = &p
	}
	if m.opening != nil {
		o := *m.opening
		m.opening = &o
	}
	m.stack = cloneMenuStack(src.stack)
	return &m
}

func cloneTableState(src *tableState) *tableState {
	if src == nil {
		return nil
	}
	t := *src
	t.widths = maps.Clone(src.widths)
	t.order = slices.Clone(src.order)
	t.hidden = maps.Clone(src.hidden)
	t.pins = maps.Clone(src.pins)
	return &t
}

func cloneVerifyState(v *elemState) *elemState {
	if v == nil {
		return nil
	}
	x := *v
	x.reader, x.readers = nil, nil // a clone notifies no build
	x.styleWatch = nil             // nor the real window's style dirty set
	x.readFields, x.lastField = 0, 0
	x.scroller = nil // caches of the frame's nodes, which a clone does not share
	x.area = nil     // deterministic multi-line layout cache (ADR-094)
	if v.edit != nil {
		e := *v.edit
		e.undo, e.redo = cloneEditSteps(e.undo), cloneEditSteps(e.redo)
		e.lines = v.edit.lines.clone()
		e.pending = v.edit.pending.clone()
		// Completion items are replaced, never edited by the frame builder.
		x.edit = &e
	}
	if v.deco != nil {
		d := *v.deco
		d.raw = slices.Clone(d.raw)
		d.segs = slices.Clone(d.segs)
		x.deco = &d
	}
	if v.anim != nil {
		a := *v.anim
		x.anim = &a
	}
	if v.menu != nil {
		x.menu = cloneMenuState(v.menu)
	}
	if v.table != nil {
		x.table = cloneTableState(v.table)
	}
	if v.rows != nil {
		r := *v.rows
		r.byKey = maps.Clone(r.byKey)
		r.h, r.top = slices.Clone(r.h), slices.Clone(r.top)
		x.rows = &r
	}
	switch c := v.comp.(type) {
	case *sliderDragState:
		s := *c
		x.comp = &s
	case *listCursor:
		s := *c
		x.comp = &s
	case *gridState:
		s := *c
		x.comp = &s
	case *tabsState:
		s := *c
		x.comp = &s
	case *splitState:
		s := *c
		s.panes = maps.Clone(c.panes)
		x.comp = &s
	case *navStackState:
		x.comp = cloneNavStackState(c)
	case *numberState:
		s := *c
		x.comp = &s
	case *selectState:
		s := *c
		s.opaque = c.opaque.clone()
		s.sections = c.sections.clone()
		x.comp = &s
	case *comboState:
		s := *c
		x.comp = &s
	case *colorPickerState:
		s := *c
		if c.svImg != nil {
			im := *c.svImg
			s.svImg = &im
		}
		if c.alphaImg != nil {
			im := *c.alphaImg
			s.alphaImg = &im
		}
		x.comp = &s
	}
	return &x
}

func snapshotVerifyViews(src map[View]*viewEntry) map[View]*viewEntry {
	out := make(map[View]*viewEntry, len(src))
	for k, v := range src {
		if v == nil {
			out[k] = nil
			continue
		}
		x := *v
		x.build = nil
		if v.comps != nil {
			x.comps = maps.Clone(v.comps)
			for ck, r := range x.comps {
				if r.build != nil {
					r.build = nil
					x.comps[ck] = r
				}
			}
		}
		out[k] = &x
	}
	return out
}

func cloneVerifyViews(w *windowRuntime, src map[View]*viewEntry, managed map[*viewEntry]map[Element]bool, tx *frameTx) map[View]*viewEntry {
	out := make(map[View]*viewEntry, len(src))
	for k, v := range src {
		x := *v
		if tx != nil && v.comps != nil && len(tx.retiredOutputs) != 0 {
			x.comps = make(map[Element]builtComponent, len(v.comps))
			mg := managed[v]
			for ck, r := range v.comps {
				if !mg[ck] && tx.isRetiredOutput(w, v, r.parentOutput) {
					continue
				}
				x.comps[ck] = r
			}
		} else {
			x.comps = maps.Clone(v.comps)
		}
		out[k] = &x
	}
	return out
}

func cloneVerifySkipSlots(src map[skipSlotKey]*skipSlot, views map[View]*viewEntry, dropOrphans bool) map[skipSlotKey]*skipSlot {
	if len(src) == 0 {
		return nil
	}
	out := make(map[skipSlotKey]*skipSlot, len(src))
	for k, s := range src {
		if k.owner != nil {
			k.owner = views[k.owner.view]
		}
		if dropOrphans && k.owner == nil {
			continue
		}
		out[k] = s
	}
	return out
}

func cloneVerifyForEaches(src map[forEachSlotKey]*forEachSlot, views map[View]*viewEntry, dropOrphans bool) map[forEachSlotKey]*forEachSlot {
	if len(src) == 0 {
		return nil
	}
	out := make(map[forEachSlotKey]*forEachSlot, len(src))
	for k, s := range src {
		if k.owner != nil {
			k.owner = views[k.owner.view]
		}
		if dropOrphans && k.owner == nil {
			continue
		}
		if s == nil {
			out[k] = nil
			continue
		}
		sc := *s
		sc.slotKey = k
		sc.stagedAdded = nil
		sc.stagedRemoved = nil
		sc.stagedDirtyRows = nil
		sc.stagedBuiltNodes = nil
		sc.stagedCachedViews = nil
		clonedEntries := make(map[*forEachRowEntry]*forEachRowEntry, len(s.committedRows)+len(s.stagedRows))
		sc.committedRows, sc.committedByKey = cloneVerifyForEachRows(s.committedRows, s.committedByKey, &sc, clonedEntries)
		sc.stagedRows, sc.stagedByKey = cloneVerifyForEachRows(s.stagedRows, s.stagedByKey, &sc, clonedEntries)
		out[k] = &sc
	}
	return out
}

func cloneVerifyForEachRows(rows []*forEachRowEntry, byKey map[string]*forEachRowEntry, slotCopy *forEachSlot, cloned map[*forEachRowEntry]*forEachRowEntry) ([]*forEachRowEntry, map[string]*forEachRowEntry) {
	cloneEntry := func(orig *forEachRowEntry) *forEachRowEntry {
		if orig == nil {
			return nil
		}
		if cp := cloned[orig]; cp != nil {
			return cp
		}
		x := *orig
		x.slot = slotCopy
		cloned[orig] = &x
		return &x
	}
	var outRows []*forEachRowEntry
	if rows != nil {
		outRows = make([]*forEachRowEntry, len(rows))
		for i, orig := range rows {
			outRows[i] = cloneEntry(orig)
		}
	}
	var outByKey map[string]*forEachRowEntry
	if byKey != nil {
		outByKey = make(map[string]*forEachRowEntry, len(byKey))
		for k, orig := range byKey {
			outByKey[k] = cloneEntry(orig)
		}
	}
	return outRows, outByKey
}

func cloneVerifyKeyed(src map[keyedKey]*keyedEntry) map[keyedKey]*keyedEntry {
	out := make(map[keyedKey]*keyedEntry, len(src))
	for k, v := range src {
		x := *v
		out[k] = &x
	}
	return out
}

// verifyEffects captures supported Cx mutations, not layout caches. It is only
// allocated in verification mode and only around callbacks that receive a Cx.
type verifyEffects struct {
	states                               map[string]*elemState
	views                                map[View]bool
	keyed                                map[keyedKey]*keyedEntry
	focus, focusWant, focusAsked         string
	focusVisible, revealFocus, composing bool
	menuBarFocus                         *menuBarFocus
	tabClose                             tabCloseRecord
	preedit                              string
	preeditCaret                         int
	compRevision, editEpochSeq           uint64
	needsFrame, animOnly, repaint        bool
	paintOnly                            bool
	paintIDs                             map[string]bool
	scrollAsk                            []scrollRequest
	scrollCommands                       []scrollCommand
	scrollbarVisualEpoch                 uint64
	scrollbarVisualPending               bool
	scrollbarFlashes                     []scrollbarFlash
	refAsk                               refRequests
	animViews                            []View
	toasts                               []*toastEntry
	toastSeq                             int
	sizeOwners                           map[string]View
}

func captureVerifyEffects(w *windowRuntime) *verifyEffects {
	return &verifyEffects{
		states: cloneVerifyStates(w.states), sizeOwners: maps.Clone(w.sizeOwners), views: verifyViewDirty(w.views), keyed: cloneVerifyKeyed(w.keyed),
		focus: w.focus, focusWant: w.focusWant, focusAsked: w.focusAsked,
		focusVisible: w.focusVisible, revealFocus: w.revealFocus, composing: w.composing,
		menuBarFocus: w.menuBarFocus, tabClose: w.tabClose,
		preedit: w.preedit, preeditCaret: w.preeditCaret,
		compRevision: w.compRevision, editEpochSeq: w.editEpochSeq,
		needsFrame: w.needsFrame, animOnly: w.animOnly, repaint: w.repaint,
		paintOnly: w.paintOnly, paintIDs: maps.Clone(w.paintIDs),
		scrollAsk: slices.Clone(w.scrollAsk), scrollCommands: slices.Clone(w.scrollCommands), refAsk: w.refAsk,
		scrollbarVisualEpoch: w.scrollbarVisualEpoch, scrollbarVisualPending: w.scrollbarVisualPending,
		scrollbarFlashes: slices.Clone(w.scrollbarFlashes),
		animViews:        slices.Clone(w.animViews), toasts: slices.Clone(w.toasts), toastSeq: w.toastSeq,
	}
}

func verifyAssign[T comparable](dst *T, before, after T) {
	if before != after {
		*dst = after
	}
}

func (a *verifyEffects) apply(w *windowRuntime, before *verifyEffects) {
	for k, v := range a.states {
		if verifyStatesEqual(before.states[k], v) {
			continue
		}
		if old := w.states[k]; old != nil && before.states[k] != nil {
			applyVerifyState(old, before.states[k], v)
		} else {
			w.states[k] = cloneVerifyState(v)
		}
	}
	for k := range before.states {
		if _, ok := a.states[k]; !ok {
			delete(w.states, k)
			delete(w.sizeOwners, k)
		}
	}
	for k, owner := range a.sizeOwners {
		if before.sizeOwners[k] == owner {
			continue
		}
		if w.sizeOwners == nil {
			w.sizeOwners = map[string]View{}
		}
		w.sizeOwners[k] = owner
	}
	for k := range before.sizeOwners {
		if _, ok := a.sizeOwners[k]; !ok {
			delete(w.sizeOwners, k)
		}
	}
	for k, dirty := range a.views {
		if old, ok := before.views[k]; ok && old == dirty {
			continue
		}
		if e := w.views[k]; e != nil {
			e.dirty = dirty
		}
	}
	for k, v := range a.keyed {
		if reflect.DeepEqual(before.keyed[k], v) {
			continue
		}
		x := *v
		if old := w.keyed[k]; old != nil {
			*old = x
		} else {
			w.keyed[k] = &x
		}
	}
	for k := range before.keyed {
		if _, ok := a.keyed[k]; !ok {
			delete(w.keyed, k)
		}
	}
	verifyAssign(&w.focus, before.focus, a.focus)
	verifyAssign(&w.focusWant, before.focusWant, a.focusWant)
	verifyAssign(&w.focusAsked, before.focusAsked, a.focusAsked)
	verifyAssign(&w.focusVisible, before.focusVisible, a.focusVisible)
	verifyAssign(&w.menuBarFocus, before.menuBarFocus, a.menuBarFocus)
	verifyAssign(&w.tabClose, before.tabClose, a.tabClose)
	verifyAssign(&w.revealFocus, before.revealFocus, a.revealFocus)
	verifyAssign(&w.composing, before.composing, a.composing)
	verifyAssign(&w.preedit, before.preedit, a.preedit)
	verifyAssign(&w.preeditCaret, before.preeditCaret, a.preeditCaret)
	w.compRevision += a.compRevision - before.compRevision
	w.editEpochSeq += a.editEpochSeq - before.editEpochSeq
	verifyAssign(&w.needsFrame, before.needsFrame, a.needsFrame)
	verifyAssign(&w.animOnly, before.animOnly, a.animOnly)
	verifyAssign(&w.repaint, before.repaint, a.repaint)
	verifyAssign(&w.paintOnly, before.paintOnly, a.paintOnly)
	if !maps.Equal(before.paintIDs, a.paintIDs) {
		w.paintIDs = maps.Clone(a.paintIDs)
	}
	verifyAssign(&w.toastSeq, before.toastSeq, a.toastSeq)
	if !slices.Equal(before.scrollAsk, a.scrollAsk) {
		w.scrollAsk = slices.Clone(a.scrollAsk)
	}
	if first := len(before.scrollCommands); len(a.scrollCommands) > first {
		w.scrollCommands = append(w.scrollCommands, a.scrollCommands[first:]...)
	}
	w.scrollbarVisualEpoch += a.scrollbarVisualEpoch - before.scrollbarVisualEpoch
	verifyAssign(&w.scrollbarVisualPending, before.scrollbarVisualPending, a.scrollbarVisualPending)
	if first := len(before.scrollbarFlashes); len(a.scrollbarFlashes) > first {
		w.scrollbarFlashes = append(w.scrollbarFlashes, a.scrollbarFlashes[first:]...)
	}
	verifyAssign(&w.refAsk, before.refAsk, a.refAsk)
	if !slices.Equal(before.animViews, a.animViews) {
		w.animViews = slices.Clone(a.animViews)
	}
	if !slices.Equal(before.toasts, a.toasts) {
		w.toasts = slices.Clone(a.toasts)
	}
}

// View descriptions and component caches are builder-owned. Cx callbacks may
// invalidate a view, but must not make the reference adopt those caches.
func verifyViewDirty(src map[View]*viewEntry) map[View]bool {
	out := make(map[View]bool, len(src))
	for k, v := range src {
		out[k] = v.dirty
	}
	return out
}

func verifyStatesEqual(a, b *elemState) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	x.reader, y.reader = nil, nil
	x.readers, y.readers = nil, nil
	x.styleWatch, y.styleWatch = nil, nil
	x.readFields, y.readFields = 0, 0
	x.lastField, y.lastField = 0, 0
	x.edit, y.edit = nil, nil
	x.deco, y.deco = nil, nil
	x.anim, y.anim = nil, nil
	x.menu, y.menu = nil, nil
	x.table, y.table = nil, nil
	x.rows, y.rows = nil, nil
	x.comp, y.comp = nil, nil
	x.scroller, y.scroller = nil, nil // caches (verifySummaries and the reference semantic tree check what they give)
	x.area, y.area = nil, nil         // deterministic multi-line layout cache (ADR-094)
	if x != y {
		return false
	}
	return verifyEditsEqual(a.edit, b.edit) && reflect.DeepEqual(a.deco, b.deco) &&
		reflect.DeepEqual(a.anim, b.anim) && reflect.DeepEqual(a.menu, b.menu) &&
		reflect.DeepEqual(a.table, b.table) && reflect.DeepEqual(a.rows, b.rows) &&
		verifyCompEqual(a.comp, b.comp)
}

func verifyCompEqual(a, b any) bool {
	sa, okA := a.(*selectState)
	sb, okB := b.(*selectState)
	if !okA && !okB {
		return reflect.DeepEqual(a, b)
	}
	if !okA || !okB {
		return false
	}
	if sa == nil || sb == nil {
		return sa == sb
	}
	return sa.query == sb.query &&
		sa.activeKey == sb.activeKey &&
		sa.snapshot == sb.snapshot &&
		sa.snapshotNotifier == sb.snapshotNotifier &&
		sa.snapshotStruct == sb.snapshotStruct &&
		sa.snapshotKeyVer == sb.snapshotKeyVer &&
		sa.snapshotLen == sb.snapshotLen &&
		sa.snapshotQuery == sb.snapshotQuery &&
		sa.snapshotOwner == sb.snapshotOwner &&
		sa.opaque.equal(sb.opaque) &&
		sa.sections.equal(sb.sections)
}

func verifyEditsEqual(a, b *editState) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, y := *a, *b
	// Completion items are immutable snapshots and can contain Info functions;
	// DeepEqual would call unchanged function-bearing values unequal.
	x.cmp.items, y.cmp.items = nil, nil
	return reflect.DeepEqual(x, y) && len(a.cmp.items) == len(b.cmp.items) && //nolint:govet // deepequalerrors: verifies editState snapshot equality across frames
		reflect.ValueOf(a.cmp.items).Pointer() == reflect.ValueOf(b.cmp.items).Pointer()
}

// Preserve independently calculated fields when a callback changes one state
// field (for example ScrollTo changes scroll but not row-height measurements).
func applyVerifyState(dst, before, after *elemState) {
	verifyAssign(&dst.hovered, before.hovered, after.hovered)
	verifyAssign(&dst.pressed, before.pressed, after.pressed)
	verifyAssign(&dst.dragging, before.dragging, after.dragging)
	verifyAssign(&dst.lastMaxY, before.lastMaxY, after.lastMaxY)
	verifyAssign(&dst.dragOver, before.dragOver, after.dragOver)
	verifyAssign(&dst.scroll, before.scroll, after.scroll)
	verifyAssign(&dst.viewport, before.viewport, after.viewport)
	verifyAssign(&dst.open, before.open, after.open)
	verifyAssign(&dst.tipTimer, before.tipTimer, after.tipTimer)
	verifyAssign(&dst.seen, before.seen, after.seen)
	x := cloneVerifyState(after)
	if !verifyEditsEqual(before.edit, after.edit) {
		if dst.edit != nil && x.edit != nil {
			*dst.edit = *x.edit
		} else {
			dst.edit = x.edit
		}
	}
	if !reflect.DeepEqual(before.deco, after.deco) {
		if dst.deco != nil && x.deco != nil {
			*dst.deco = *x.deco
		} else {
			dst.deco = x.deco
		}
	}
	if !reflect.DeepEqual(before.anim, after.anim) {
		if dst.anim != nil && x.anim != nil {
			*dst.anim = *x.anim
		} else {
			dst.anim = x.anim
		}
	}
	if !reflect.DeepEqual(before.menu, after.menu) {
		if dst.menu != nil && x.menu != nil {
			*dst.menu = *x.menu
		} else {
			dst.menu = x.menu
		}
	}
	if !reflect.DeepEqual(before.table, after.table) {
		if dst.table != nil && x.table != nil {
			*dst.table = *cloneTableState(x.table)
		} else {
			dst.table = cloneTableState(x.table)
		}
	}
	if !reflect.DeepEqual(before.rows, after.rows) {
		if dst.rows != nil && x.rows != nil {
			*dst.rows = *x.rows
		} else {
			dst.rows = x.rows
		}
	}
	if !verifyCompEqual(before.comp, after.comp) {
		dst.comp = x.comp
	}
}
