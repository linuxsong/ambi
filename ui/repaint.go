package ui

import (
	"fmt"
	"time"
)

const maxPaintOverrides = 64

// markPaintState is reserved for audited hovered/pressed writes. A pending
// full invalidation always wins, regardless of the order of input events.
func (w *windowRuntime) markPaintState(id string) {
	if w.rechecking {
		return
	}
	w.verifyMutation()
	if w.closed {
		return
	}
	w.metricInvalidated()
	if w.interPass != nil {
		w.interPass.notePaintFrame()
	}
	if id != "" {
		w.animOnly = false // input must be presented before idle waiters resolve
	}
	if !w.needsFrame || w.paintOnly || w.repaint {
		w.paintOnly, w.repaint = true, false
		if id != "" {
			if w.paintIDs == nil {
				w.paintIDs = make(map[string]bool)
			}
			w.paintIDs[id] = true
		}
	}
	if !w.needsFrame || (id != "" && w.animBackpressured) {
		if id != "" {
			w.animBackpressured = false
		}
		w.needsFrame = true
		if w.plat != nil {
			w.requestPlatformFrame()
		}
	}
}

// paintCompatible deliberately compares every other field, including set
// bits. Inherited text colors are resolved through immutable frame overlays.
func paintCompatible(a, b Style) bool {
	const allowed = sBg | sBorderC | sCursor | sTextColor | sUnderline
	a.set[0] &^= allowed
	b.set[0] &^= allowed
	a.bg, b.bg = Color{}, Color{}
	a.borderC, b.borderC = Color{}, Color{}
	a.textColor, b.textColor = Color{}, Color{}
	a.cursor, b.cursor = 0, 0
	a.underline, b.underline = UnderlineNone, UnderlineNone
	return a == b
}

func (w *windowRuntime) canPaintFrame() bool {
	f := w.presented
	return f != nil && !f.colorUnsafe && f.root != nil && f.root.ts.layoutDirection == w.resolvedDirection() && f.width == w.width && f.height == w.height && f.scale == w.scale && w.axMatches(f) &&
		len(f.colorTargets) <= maxPaintOverrides && len(w.animViews) == 0 && !w.autoScrolling() &&
		(w.interact.dnd == nil || !w.interact.dnd.active) && len(f.exitGhosts()) == 0 &&
		w.focusAsked == "" && w.focusWant == "" && !w.revealFocus && len(w.scrollAsk) == 0 &&
		!w.refAsk.pending() && len(w.scrollCommands) == 0 && !w.scrollAdvancing &&
		(!w.verifyIncremental || f.verifyBuild != nil)
}

// tryPaintFrame shares immutable full-build data, with bounded per-frame
// overlays. Classification and transition sampling are transactional: a
// fallback consumes evaluated callbacks but never a half-advanced animation.
func (w *windowRuntime) tryPaintFrame(ids map[string]bool, fallback *repaintFallback) (f *frame, accepted bool, err error) {
	domain := w.app.valueDomain()
	defer domain.restore(domain.enter(valueAppFrame))
	if !w.canPaintFrame() {
		if frameMetricsEnabled {
			w.metricPaintBlocked()
		}
		return nil, false, nil
	}
	// Style-dirty readers are resolved with the IDs the input marked.
	ids = w.unionStyleDirty(w.presented, ids)
	styleSeq := w.styleSeq
	if len(ids) > maxPaintOverrides {
		if frameMetricsEnabled {
			w.metricFallback(fallbackCapacity)
		}
		return nil, false, nil
	}
	var verification *repaintVerification
	defer func() {
		if r := recover(); r != nil {
			if !accepted {
				w.nextGen() // classification failures also consume a generation
			}
			f, accepted, err = nil, true, fmt.Errorf("ui: panic while painting state frame: %v", r)
			w.paintStyles, w.verifyPaintFallback = nil, nil
		}
		if verification != nil {
			if !accepted {
				verification.fallback()
			}
			verification.close()
		}
	}()
	verification = w.beginVerifyRepaint()
	p := w.presented
	rf := *p
	rf.repainted, rf.exits = true, nil
	rf.indNodes, rf.indParts = nil, nil
	rf.delayWakeAt = time.Time{}
	rf.hasBuildStyleAnim = false
	rf.delayRepaintable = false
	rf.movingEffects = nil
	if p.paintDyn != nil && len(p.paintDyn.stateMasks) != 0 {
		masks := make(map[*node]uint64, len(p.paintDyn.stateMasks))
		for k, v := range p.paintDyn.stateMasks {
			masks[k] = v
		}
		rf.paintDyn = &framePaintDyn{stateMasks: masks}
	} else {
		rf.paintDyn = nil
	}
	rf.paintOverrides = make(map[*node]Style, len(p.paintOverrides)+len(ids))
	for n, s := range p.paintOverrides {
		rf.paintOverrides[n] = s
	}
	targets := make(map[*node]Style, len(p.colorTargets)+len(ids))
	for n, s := range p.colorTargets {
		targets[n] = s
	}
	rootCtx := w.buildContextSet().root
	_ = verifyPureValue(w, "builder theme", func() *Theme { return w.app.theme })
	stage := w.acquireMotionStage(false, false)
	defer stage.reset(false, false)
	b := &builder{
		w: w, tree: w.tree, f: &rf, fonts: w.app.fonts, scale: w.scale, textScale: p.textScale,
		th:      p.effectiveRootTheme(w.app.theme),
		strings: verifyPureValue(w, "builder strings", func() *Strings { return w.app.resolvedStrings() }),
		ctx:     rootCtx,
		now:     verifyPureValue(w, "frame clock", w.now), motionMode: verifyPureValue(w, "motion mode", w.app.animationMode),
		motionStage: stage,
	}
	verifyPureValue(w, "root theme", func() *Theme { return p.effectiveRootTheme(w.app.theme) })
	for id := range ids {
		n := p.byID.get(id)
		if n == nil || n.sourceDiv == nil && !n.memoBuilt() && n.textStyleSource() == nil || n.private || p.blocked(n) {
			if frameMetricsEnabled {
				w.metricFallback(fallbackUnsupported)
			}
			return nil, false, nil
		}
		verification.style(id)
		// A fallback may lay out the same declaration repeatedly, or Render
		// a new declaration under the same ID before this frame finishes.
		prepared := preparedPaintStyle{
			source: n.nodeBuild, outputs: w.outputs,
			theme: p.effectiveTheme(n, b.th), state: w.verifyStyleState(n),
		}
		if d := n.sourceDiv; d != nil {
			prepared.base = d.style
		} else if e := n.textStyleSource(); e != nil {
			prepared.base = e.style
		}
		s, stateMask, explicitHeight := b.stateStyleFull(p, n, w.states[id])
		if w.paintStyles == nil {
			w.paintStyles = make(map[string]preparedPaintStyle)
		}
		// Keep physical declarations intact for full-build fallback.
		prepared.style, prepared.stateMask, prepared.explicitHeight = s, stateMask, explicitHeight
		w.paintStyles[id] = prepared
		if n.styleReads&styleReadNoShrink != 0 {
			applyNoShrink(&s)
		}
		if n.sourceDiv != nil || n.textStyleSource() != nil {
			parent := p.parent(n).ts.layoutDirection
			s.resolveEdges(s.layoutDirection.resolve(parent), parent)
			applySingleLineControlHeight(b, n.sourceDiv, &s, n.ts, explicitHeight)
		}
		if !paintCompatible(n.style, s) {
			if frameMetricsEnabled {
				w.metricStyleFallback(n.style, s)
			}
			return nil, false, nil
		}
		if n.hasPaintBindings() {
			rf.setPaintStateMask(n, stateMask)
		}
		targets[n] = s
	}
	// State callbacks may change a binding through a captured pointer. Check
	// after evaluating them, but before committing animation state; fallback
	// then consumes their prepared styles and recorded callback values once.
	if !w.paintLiveSourcesUnchanged(p) {
		return nil, false, nil
	}
	rf.colorTargets = make(map[*node]Style)
	rf.animating = p.indicatorAnimating
	for n, target := range targets {
		if !paintCompatible(n.style, target) {
			if frameMetricsEnabled {
				w.metricStyleFallback(n.style, target)
			}
			return nil, false, nil
		}
		if n.hasPaintBindings() && n.kind != kindText && n.id != "" && target.set[0]&sTransition != 0 && target.transition > 0 {
			if target == n.style {
				delete(rf.paintOverrides, n)
			} else {
				rf.paintOverrides[n] = target
			}
			continue
		}
		st := w.states[n.id]
		if st == nil {
			if frameMetricsEnabled {
				w.metricFallback(fallbackUnsupported)
			}
			return nil, false, nil
		}
		s := target
		opacity, moving, wakeAt := float32(-1), false, time.Time{}
		if n.kind != kindText && s.set[0]&sTransition != 0 && s.transition > 0 {
			targetBg, targetBgSet := s.bg, s.set[0]&(sBg|sDefaultBg) != 0
			if s.set[1]&sElevation != 0 {
				hasDynBg := false
				if pb := n.paintBindings(); pb != nil {
					stateMask := rf.paintStateMask(n)
					hasDynBg = (pb.bg != nil && stateMask&sBg == 0) || len(pb.styles) > 0
				}
				elev := resolveElevation(&s, p.effectiveTheme(n, b.th), hasDynBg)
				targetBg, targetBgSet = elev.bg, elev.bgSet
			}
			opacity, moving, _, wakeAt = b.stageStyleTransition(&s, st, targetBg, targetBgSet)
		}
		pending := !moving && !wakeAt.IsZero()
		if n.fading || opacity >= 0 || !paintCompatible(n.style, s) {
			if frameMetricsEnabled {
				w.metricStyleFallback(n.style, s)
			}
			return nil, false, nil
		}
		if s == n.style {
			delete(rf.paintOverrides, n)
			if !moving && !pending {
				delete(targets, n) // the built style still describes this node
			}
		} else {
			rf.paintOverrides[n] = s
		}
		if moving || pending {
			rf.colorTargets[n] = target
			if moving {
				if !rf.animating && rf.onScreen(n) {
					rf.animating = true
				}
			} else if rf.onScreen(n) {
				b.noteDelayWake(wakeAt)
			}
		}
	}
	if len(rf.paintOverrides) > maxPaintOverrides || len(rf.colorTargets) > maxPaintOverrides {
		if frameMetricsEnabled {
			w.metricFallback(fallbackCapacity)
		}
		return nil, false, nil
	}
	if !w.prepareTextColors(p, &rf) {
		return nil, false, nil
	}
	b.paint()
	if len(b.errs) != 0 {
		w.nextGen()
		accepted = true
		w.paintStyles, w.verifyPaintFallback = nil, nil
		return nil, true, b.errs[0]
	}
	if b.paintNeedsRebuild {
		b.rollbackRepaint(fallback)
		return nil, false, nil
	}
	rf.gen = w.gen + 1
	rf.paintAnimating = b.paintMoving
	rf.animating = rf.animating || rf.paintAnimating
	rf.hasBuildStyleAnim = len(rf.colorTargets) != 0
	rf.repaintable = rf.animating && !rf.hasBuildStyleAnim && rf.motionRepaintable()
	rf.delayRepaintable = !rf.delayWakeAt.IsZero() && !rf.hasBuildStyleAnim && rf.motionRepaintable()
	if w.closed {
		w.nextGen()
		accepted = true
		w.paintStyles, w.verifyPaintFallback = nil, nil
		return nil, true, nil
	}
	if err := verification.finish(&rf); err != nil {
		w.nextGen()
		accepted = true
		w.paintStyles, w.verifyPaintFallback = nil, nil
		return nil, true, err
	}
	if w.closed {
		w.nextGen()
		accepted = true
		w.paintStyles, w.verifyPaintFallback = nil, nil
		return nil, true, nil
	}
	w.nextGen()
	rf.gen = w.gen
	accepted = true
	w.paintStyles, w.verifyPaintFallback = nil, nil
	stage.apply(w)
	w.pruneStyleDirty(styleSeq)
	w.keepReaderBuilds(p, &rf, targets)
	w.invalidateRepaintBuilds(p, targets)
	return &rf, true, nil
}

// Only a fallback discovered during paint affects the next build pass.
// Classification failures still use the ordinary incremental path.
func (b *builder) rollbackRepaint(fallback *repaintFallback) {
	*fallback = b.paintRebuildReason
	if frameMetricsEnabled && b.paintRebuildReason != fallbackNone {
		b.w.metricFallback(b.paintRebuildReason)
	}
	b.w.rollbackValueReads()
}

func (w *windowRuntime) invalidateRepaintBuilds(f *frame, targets map[*node]Style) {
	// Resolve component targets before dropping any of their owners' builds.
	var owners [maxPaintOverrides]*viewEntry
	drop := owners[:0]
	for n := range targets {
		e := w.views[n.owner]
		if e == nil || e.build == nil {
			continue
		}
		if e.build.valueBoundaries == 0 {
			w.dropViewBuild(e)
			continue
		}
		if c := e.build.componentBuildAt(f, n); c != nil {
			// Keep the stale build linked so the next full frame can rebuild
			// just the path to it. The application's Build output stays valid.
			w.staleView(c)
		} else {
			drop = append(drop, e)
		}
	}
	for _, e := range drop {
		w.dropViewBuild(e)
	}
}

// componentBuildAt finds the innermost component construction containing n.
// A nested view owns its own nodes, so only follow this owner's components.
func (c *viewBuildCache) componentBuildAt(f *frame, n *node) *viewBuildCache {
	for _, child := range c.views {
		if _, isFE := child.component.(*forEachSlot); isFE && child.view == n.owner {
			if inner := child.componentBuildAt(f, n); inner != nil {
				return inner
			}
			continue
		}
		if child.component != nil && child.view == n.owner && child.root != nil && f.contains(child.root, n) {
			if inner := child.componentBuildAt(f, n); inner != nil {
				return inner
			}
			return child
		}
	}
	return nil
}
