package core

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/text"
)

const (
	editableEdgeScrollTimerKey uint64 = 1
	editableEdgeScrollInterval        = 16 * time.Millisecond
)

type editableSelectMode uint8

const (
	editableSelectChar editableSelectMode = iota
	editableSelectWord
	editableSelectParagraph
)

type editableClickLayoutIdentity struct {
	scale      float32
	multiLine  bool
	rtl        bool
	textAlign  Align
	obscured   bool
	fontSize   float32
	lineHeight float32
	weight     Weight
	lang       langID
	family     familyID
	effXF      scrollbarAffine2D
	env        textLayoutEnvSig
}

type editableClickRecord struct {
	pointerID    PointerID
	pointerType  PointerType
	targetID     NodeID
	state        *TextFieldState
	textRev      uint64                      // invalidates multi-click across programmatic SetText/Replace
	targetBounds Rect                        // content rect in window coords; invalidates across ancestor scroll/relayout/resize
	targetScroll Point                       // own vertical scroll offset (multi-line) or single-line visual X offset
	layout       editableClickLayoutIdentity // invalidates across mode/align/dir/font/lineHeight/DPI changes
	pos          Point
	at           time.Time
	count        int
}

type editableDragSession struct {
	active       bool
	gen          uint64 // monotonic session generation; re-checked after every callback
	pointerID    PointerID
	pointerType  PointerType
	targetID     NodeID
	state        *TextFieldState
	textRev      uint64 // TextFieldState.textRev captured at drag start; mismatch immediately stops drag
	mode         editableSelectMode
	anchorStart  int
	anchorEnd    int
	lastPos      Point
	lastMods     Modifiers
	edgeLastTick time.Time
	// The press that ended a composition keeps the preedit scroll on screen until
	// a frame publishes the next committed one.
	hasScrollXOverride bool
	scrollXOverride    float32
	// No shadow timer boolean: w.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) is the sole SSOT.
}

type editableInputState struct {
	nextDragGen uint64
	lastClick   editableClickRecord
	drag        editableDragSession
}

func isLiveEditablePointerNode(t *treeStore, n *RenderNode) bool {
	if !nodeEligibleForPointer(t, n) || n.kind != kindEditableText || n.flags&(flagRedacted|flagFocusExcluded) != 0 {
		return false
	}
	ec := n.editableCold()
	return ec != nil && ec.state != nil
}

func (r *inputRouter) findEditablePointerTarget(chain []NodeID) *RenderNode {
	t := r.tree()
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if isLiveEditablePointerNode(t, n) {
			return n
		}
	}
	return nil
}

func (r *inputRouter) editableClickGeom(t *treeStore, target *RenderNode, state *TextFieldState, overrideScrollX float32, override bool) (bounds Rect, scrollOff Point, layout editableClickLayoutIdentity) {
	_, localContentRect, _ := editablePaddingAndContentRect(target)
	bounds = shiftRectToWindowCoords(t, target, localContentRect)
	ec := target.editableCold()
	scale := normalizeScale(t.presentedScale)
	multi := ec.effectiveMultiLine()
	env := ec.resolvedSig.env
	if !ec.resolved && r.win != nil {
		env = r.win.pipeline.textLayoutEnv(ec.textScaleFixed)
	}
	layout = editableClickLayoutIdentity{
		scale:      scale,
		multiLine:  multi,
		rtl:        target.effectiveLayoutDir() == LayoutDirectionRightToLeft,
		textAlign:  ec.textAlign,
		obscured:   ec.obscured,
		fontSize:   ec.fontSize,
		lineHeight: ec.lineHeight,
		weight:     ec.weight,
		lang:       ec.lang,
		family:     ec.family,
		effXF:      nodeSameLayerAffine2D(t, target),
		env:        env,
	}
	if multi {
		if sc := target.scrollCold(); sc != nil {
			scrollOff = sc.offset
		}
		return bounds, scrollOff, layout
	}
	if para, _, scrollX := ec.singleLineHitLayout(state); para != nil {
		if override {
			scrollX = clampF32(overrideScrollX, 0, singleLineMaxScrollX(&para.Lines[0], bounds.Width, scale))
		}
		focused := target.flags&flagHasFocus != 0 && r.win.active
		scrollOff.X = singleLineOriginX(&para.Lines[0], bounds, scale, ec.textAlign, focused, scrollX) - bounds.X
	} else {
		scrollOff.X = -ec.committedScrollX
	}
	return bounds, scrollOff, layout
}

func (r *inputRouter) resolveEditableDownClicks(t *treeStore, target *RenderNode, state *TextFieldState, ev PointerEvent, rawClicks int, overrideScrollX float32, override bool) int {
	bounds, scrollOff, layout := r.editableClickGeom(t, target, state, overrideScrollX, override)
	now := r.eventNow()
	prev := r.editable.lastClick
	sameTarget := prev.count > 0 &&
		prev.pointerType == ev.Type &&
		(ev.Type == PointerTouch || prev.pointerID == ev.PointerID) &&
		prev.targetID == target.id &&
		prev.state == state &&
		prev.textRev == state.textRev &&
		prev.targetBounds == bounds &&
		prev.targetScroll == scrollOff &&
		prev.layout == layout
	clicks := 1
	if rawClicks > 1 {
		if sameTarget {
			clicks = prev.count + 1
		}
	} else if rawClicks <= 0 {
		dt := now.Sub(prev.at)
		if sameTarget && dt >= 0 && dt <= r.win.doubleClickInterval() && distSq(ev.Position, prev.pos) <= doubleClickMaxDistSq {
			clicks = prev.count + 1
		}
	}
	r.editable.lastClick = editableClickRecord{
		pointerID:    ev.PointerID,
		pointerType:  ev.Type,
		targetID:     target.id,
		state:        state,
		textRev:      state.textRev,
		targetBounds: bounds,
		targetScroll: scrollOff,
		layout:       layout,
		pos:          ev.Position,
		at:           now,
		count:        clicks,
	}
	return clicks
}

func (r *inputRouter) beginEditablePointerGesture(target *RenderNode, ev PointerEvent, rawClicks int) {
	r.beginEditablePointerGestureWithOldSel(target, ev, rawClicks, nil, false)
}

// beginEditablePointerGestureWithOldSel starts the press gesture on target.
// committedNow reports that this same press ended a composition on target's
// document and nothing has rewritten the document since.
func (r *inputRouter) beginEditablePointerGestureWithOldSel(target *RenderNode, ev PointerEvent, rawClicks int, deferred *deferredIMECommitSel, committedNow bool) {
	t := r.tree()
	ec := target.editableCold()
	state := ec.state
	// Clear regular Div lastClick so alternating card <-> editable clicks never trigger outer OnDoubleClick.
	r.lastClick = clickRecord{}

	var idx int
	var aff text.Affinity
	var ok bool
	overrideScrollX, override := r.refreshEditableHitLayout(t, target, committedNow)
	if override {
		idx, aff, ok = r.editableHitOffsetAt(t, target, ev.Position, overrideScrollX)
	} else {
		idx, aff, ok = r.editableDragHitOffset(t, target, ev.Position)
	}
	if !ok {
		r.clearEditableClickRecord()
		return
	}
	useOverrideOldSel := false
	var overrideOldSel TextSelection
	if deferred != nil && deferred.active && deferred.nodeID == target.id && deferred.state == state {
		useOverrideOldSel = true
		overrideOldSel = deferred.oldSel
		deferred.active = false
	}
	multi := ec.effectiveMultiLine()
	var mode editableSelectMode
	var anchorStart, anchorEnd int
	var nextSel TextSelection
	nextAff := aff
	if ev.Modifiers.Shift() {
		r.clearEditableClickRecord()
		mode = editableSelectChar
		anchorStart = state.sel.Anchor
		anchorEnd = state.sel.Anchor
		nextSel = TextSelection{Anchor: anchorStart, Focus: idx}
	} else {
		clicks := r.resolveEditableDownClicks(t, target, state, ev, rawClicks, overrideScrollX, override)
		mode = editableSelectMode((clicks - 1) % 3)
		if mode == editableSelectChar {
			anchorStart, anchorEnd = idx, idx
			nextSel = CollapsedSelection(idx)
		} else {
			anchorStart, anchorEnd = editableUnitRange(state.text, idx, multi, ec.obscured, mode)
			nextSel = TextSelection{Anchor: anchorStart, Focus: anchorEnd}
			nextAff = text.AffinityStrong
		}
	}

	r.stopEditableDrag()
	r.editable.nextDragGen++
	gen := r.editable.nextDragGen
	textRev := state.textRev
	r.editable.drag = editableDragSession{
		active:      true,
		gen:         gen,
		pointerID:   ev.PointerID,
		pointerType: ev.Type,
		targetID:    target.id,
		state:       state,
		textRev:     textRev,
		mode:        mode,
		anchorStart: anchorStart,
		anchorEnd:   anchorEnd,
		lastPos:     ev.Position,
		lastMods:    ev.Modifiers,

		hasScrollXOverride: override,
		scrollXOverride:    overrideScrollX,
	}
	if ev.Type != PointerTouch && r.win != nil {
		r.win.markCursorDirty()
	}
	if mode == editableSelectChar && r.win != nil && !r.win.ime.sync.lastSynced.selecting {
		r.win.markIMESyncDirty()
		r.win.wakeIfPendingDeferredWork()
	}
	completed := false
	defer func() {
		if !completed {
			r.resetEditableInteraction()
		}
	}()
	r.win.applyEditableSelectionModeWithOldSel(t, target.id, nextSel, nextAff, false, 0, true, useOverrideOldSel, overrideOldSel)
	completed = true
	_ = r.validateEditableDragAfterCallback(gen, target.id, state, textRev, false)
}

func (r *inputRouter) isEditableDragPointer(id PointerID, typ PointerType) bool {
	d := &r.editable.drag
	return d.active && d.pointerID == id && d.pointerType == typ
}

func (r *inputRouter) validateEditableDragAfterCallback(
	gen uint64, targetID NodeID, state *TextFieldState, textRev uint64, requireVisibleActive bool,
) *RenderNode {
	d := &r.editable.drag
	if !d.active || d.gen != gen {
		return nil // already stopped or replaced by a newer drag session; never kill replacement
	}
	live := r.resolveLiveEditableForDrag(r.tree(), d)
	if live == nil || (requireVisibleActive && !r.win.canAcceptPointerOrWheelInput()) || r.dispatchRevoked() ||
		d.targetID != targetID || d.state != state || state.textRev != textRev {
		r.stopEditableDrag()
		return nil
	}
	return live
}

func (r *inputRouter) updateEditableDragOnMove(ev PointerEvent) {
	t := r.tree()
	d := &r.editable.drag
	n := r.resolveLiveEditableForDrag(t, d)
	if n == nil {
		r.stopEditableDrag()
		return
	}
	if r.editable.lastClick.count > 0 && distSq(ev.Position, r.editable.lastClick.pos) > doubleClickMaxDistSq {
		r.clearEditableClickRecord()
	}
	d.lastPos = ev.Position
	d.lastMods = ev.Modifiers
	r.win.cancelPendingEditableReveal(n.id)

	gen, targetID, state, textRev := d.gen, d.targetID, d.state, d.textRev
	mode, anchorStart, anchorEnd := d.mode, d.anchorStart, d.anchorEnd
	ec := n.editableCold()
	multi, obscured := ec.effectiveMultiLine(), ec.obscured

	if idx, aff, ok := r.editableDragHitOffset(t, n, ev.Position); ok {
		unitStart, unitEnd := editableUnitRange(state.text, idx, multi, obscured, mode)
		nextSel := computeEditableDragSelection(mode, anchorStart, anchorEnd, idx, unitStart, unitEnd)
		if nextSel != state.sel {
			r.clearEditableClickRecord()
		}
		nextAff := aff
		if mode != editableSelectChar {
			nextAff = text.AffinityStrong
		}
		r.win.applyEditableSelectionMode(t, targetID, nextSel, nextAff, false, 0, false)
	}
	live := r.validateEditableDragAfterCallback(gen, targetID, state, textRev, false)
	if live == nil {
		return
	}
	r.syncEditableEdgeScrollTimer(live, ev.Position)
}

func (r *inputRouter) stopEditableDrag() {
	wasActive := r.editable.drag.active
	prevType := r.editable.drag.pointerType
	wasCharDrag := wasActive && r.editable.drag.mode == editableSelectChar
	r.disarmEditableEdgeScrollTimer()
	r.editable.drag = editableDragSession{}
	if wasActive && prevType != PointerTouch && r.win != nil {
		r.win.markCursorDirty()
	}
	if wasCharDrag && r.win != nil && r.win.ime.sync.lastSynced.selecting {
		r.win.markIMESyncDirty()
		r.win.wakeIfPendingDeferredWork()
	}
}

func (r *inputRouter) disarmEditableEdgeScrollTimer() {
	if r.win != nil {
		r.win.timers.cancelInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey)
	}
	r.editable.drag.edgeLastTick = time.Time{}
}

func (r *inputRouter) clearEditableClickRecord() {
	r.editable.lastClick = editableClickRecord{}
}

func (r *inputRouter) resetEditableInteraction() {
	r.stopEditableDrag()
	r.clearEditableClickRecord()
}

func (r *inputRouter) invalidateEditablePointerForNode(nodeID NodeID) {
	if r == nil || !nodeID.Valid() {
		return
	}
	if r.editable.lastClick.targetID == nodeID {
		r.clearEditableClickRecord()
	}
	if r.editable.drag.active && r.editable.drag.targetID == nodeID {
		r.stopEditableDrag()
	}
}

func (r *inputRouter) retireEditableOnCommit(t *treeStore) {
	if r.editable.lastClick.targetID.Valid() {
		var n *RenderNode
		if t != nil {
			n = t.arena.resolve(r.editable.lastClick.targetID)
		}
		if !isLiveEditablePointerNode(t, n) || n.editableCold().state != r.editable.lastClick.state {
			r.clearEditableClickRecord()
		}
	}
	if !r.editable.drag.active {
		return
	}
	n := r.resolveLiveEditableForDrag(t, &r.editable.drag)
	if n == nil {
		r.stopEditableDrag()
		return
	}
	r.editable.drag.hasScrollXOverride = false
	// If the live editable switched to single-line, lost scrollability, or was
	// clipped completely out of view, keep drag selection alive while immediately
	// disarming edge auto-scroll.
	if !n.editableCold().effectiveMultiLine() {
		r.disarmEditableEdgeScrollTimer()
		if r.editable.drag.mode == editableSelectParagraph {
			r.editable.drag.anchorStart = 0
			r.editable.drag.anchorEnd = len(n.editableCold().state.text)
		}
		return
	}
	if _, _, ok := r.editableScrollablePadBox(t, n); !ok {
		r.disarmEditableEdgeScrollTimer()
	}
}

func (r *inputRouter) resolveLiveEditableForDrag(t *treeStore, d *editableDragSession) *RenderNode {
	if t == nil || !d.active {
		return nil
	}
	n := t.arena.resolve(d.targetID)
	if !isLiveEditablePointerNode(t, n) {
		return nil
	}
	ec := n.editableCold()
	if ec.state != d.state || ec.state.textRev != d.textRev {
		return nil
	}
	return n
}

func (r *inputRouter) editableDragHitOffset(t *treeStore, n *RenderNode, winPos Point) (int, text.Affinity, bool) {
	ec := n.editableCold()
	if !ec.effectiveMultiLine() {
		if d := &r.editable.drag; d.hasScrollXOverride && d.targetID == n.id {
			return r.editableHitOffsetAt(t, n, winPos, d.scrollXOverride)
		}
		return r.editableHitOffset(t, n, winPos)
	}
	hitPos, isLocal, ok := editablePointerPos(t, n, winPos)
	if !ok {
		return 0, text.AffinityStrong, false
	}
	visPadBox, topClipped, bottomClipped, ok := editableVisiblePadBox(t, n)
	if !ok {
		return 0, text.AffinityStrong, false
	}
	sc := n.scrollCold()
	if hitPos.Y < visPadBox.Y && (editableEdgeCanScrollFurther(sc, -1) || topClipped) {
		hitPos.Y = visPadBox.Y
	} else if visBottom := visPadBox.Y + visPadBox.Height; hitPos.Y >= visBottom && (editableEdgeCanScrollFurther(sc, 1) || bottomClipped) {
		scale := normalizeScale(t.presentedScale)
		hitPos.Y = visBottom - min(1/scale, visPadBox.Height/2)
	}
	return r.editableHitOffsetInSpace(t, n, hitPos, isLocal, 0)
}

// refreshEditableHitLayout lays out the current document when the press that is
// about to be hit-tested first committed a composition whose text no presented
// layout shows: an InputFilter rewrote it, or its preedit never reached a frame.
// When that commit is this same press (committedNow), it also returns the preedit
// scroll still on screen, which the single-line gesture keeps hit-testing with;
// the committed scroll itself stays owned by commitEditableFrames.
func (r *inputRouter) refreshEditableHitLayout(t *treeStore, n *RenderNode, committedNow bool) (overrideScrollX float32, override bool) {
	ec := n.editableCold()
	state, preedit, pipe := ec.state, ec.preedit, r.win.pipeline
	if ec.layoutTextRev == state.textRev || (preedit != nil && preedit.doc == state.text) {
		return 0, false
	}
	scale := normalizeScale(t.presentedScale)
	rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
	env := pipe.textLayoutEnv(ec.textScaleFixed)
	if ec.effectiveMultiLine() {
		_, contentRect, _ := editablePaddingAndContentRect(n)
		ec.ensureMultiLineLayout(pipe.fonts, editableWrapWidthPx(contentRect.Width, scale), scale, rtl, env)
		return 0, false
	}
	if ec.ensureSingleLineLayout(pipe.fonts, scale, rtl, env) == nil || !committedNow || preedit == nil {
		return 0, false
	}
	return preedit.committedScrollX, true
}

func (r *inputRouter) editableHitOffset(t *treeStore, n *RenderNode, winPos Point) (int, text.Affinity, bool) {
	ec := n.editableCold()
	_, _, scrollX := ec.singleLineHitLayout(ec.state)
	return r.editableHitOffsetAt(t, n, winPos, scrollX)
}

// editableHitOffsetAt hit-tests winPos with a single-line field scrolled to
// scrollX, clamped to the line it hit-tests: a document that shrank since the
// last frame must not push the whole line out of the field.
func (r *inputRouter) editableHitOffsetAt(t *treeStore, n *RenderNode, winPos Point, scrollX float32) (int, text.Affinity, bool) {
	pos, isLocal, ok := editablePointerPos(t, n, winPos)
	if !ok {
		return 0, text.AffinityStrong, false
	}
	return r.editableHitOffsetInSpace(t, n, pos, isLocal, scrollX)
}

func (r *inputRouter) editableHitOffsetInSpace(t *treeStore, n *RenderNode, pos Point, isLocal bool, scrollX float32) (int, text.Affinity, bool) {
	var dx, dy float32
	if isLocal {
		if n.flags&flagHidden != 0 {
			return 0, text.AffinityStrong, false
		}
	} else {
		winBounds, ok := nodeWindowBounds(t, n)
		if !ok {
			return 0, text.AffinityStrong, false
		}
		dx = winBounds.X - n.bounds.X
		dy = winBounds.Y - n.bounds.Y
	}
	ec := n.editableCold()
	state := ec.state
	if state.text == "" {
		return 0, text.AffinityStrong, true
	}
	localPadBox, localContentRect, pad := editablePaddingAndContentRect(n)
	contentX := localContentRect.X + dx
	contentY := localContentRect.Y + dy
	padBoxY := localPadBox.Y + dy
	scale := normalizeScale(t.presentedScale)

	if ec.effectiveMultiLine() {
		blocks := ec.blocks
		if !ec.hasFreshBlocks() {
			if ec.preedit == nil || ec.preedit.blocks == nil || ec.preedit.doc != state.text {
				return snapToGraphemeBoundary(state.text, state.sel.Focus), state.affinity, true
			}
			blocks = ec.preedit.blocks
		}
		var scrollY float32
		if sc := n.scrollCold(); sc != nil {
			scrollY = sc.presentedScrollShift(scale).Y
		}
		textOriginY := padBoxY + pad[0] - scrollY
		shiftFn := ec.lineShiftFunc(max(localContentRect.Width, 0), scale)
		idx, aff := blocks.IndexAt((pos.X-contentX)*scale, (pos.Y-textOriginY)*scale, shiftFn)
		return idx, aff, true
	}
	para, breakMap, _ := ec.singleLineHitLayout(state)
	if para == nil {
		return snapToGraphemeBoundary(state.text, state.sel.Focus), state.affinity, true
	}
	line := &para.Lines[0]
	winContentRect := Rect{
		X:      contentX,
		Y:      contentY,
		Width:  localContentRect.Width,
		Height: localContentRect.Height,
	}
	focused := n.flags&flagHasFocus != 0 && r.win.active
	scrollX = clampF32(scrollX, 0, singleLineMaxScrollX(line, localContentRect.Width, scale))
	originX := singleLineOriginX(line, winContentRect, scale, ec.textAlign, focused, scrollX)
	projIdx, aff := line.IndexAtX((pos.X - originX) * scale)
	return projToOrigOffset(projIdx, breakMap), aff, true
}

func editableWordRangeAt(s string, idx int) (start, end int) {
	if s == "" {
		return 0, 0
	}
	idx = snapToGraphemeBoundary(s, idx)
	if a, b, isWord := text.WordAround(s, idx); isWord {
		return a, b
	}
	if idx == len(s) {
		idx = text.PrevGrapheme(s, idx)
	}
	a, b, _ := text.WordAt(s, idx)
	return a, b
}

func editableUnitRange(s string, idx int, multi, obscured bool, mode editableSelectMode) (start, end int) {
	switch mode {
	case editableSelectWord:
		if obscured {
			return 0, len(s)
		}
		return editableWordRangeAt(s, idx)
	case editableSelectParagraph:
		if !multi {
			return 0, len(s)
		}
		return text.ParagraphAround(s, idx)
	default:
		return idx, idx
	}
}

func computeEditableDragSelection(mode editableSelectMode, anchorStart, anchorEnd, curIdx, unitStart, unitEnd int) TextSelection {
	if mode == editableSelectChar {
		return TextSelection{Anchor: anchorStart, Focus: curIdx}
	}
	if unitStart < anchorStart {
		return TextSelection{Anchor: anchorEnd, Focus: unitStart}
	}
	if unitEnd > anchorEnd {
		return TextSelection{Anchor: anchorStart, Focus: unitEnd}
	}
	return TextSelection{Anchor: anchorStart, Focus: anchorEnd}
}

func editableEdgeScrollDirection(padBox Rect, pointerY float32) (dir int, dist float32) {
	if pointerY < padBox.Y {
		return -1, padBox.Y - pointerY
	}
	bottom := padBox.Y + padBox.Height
	if pointerY >= bottom {
		return 1, pointerY - bottom
	}
	return 0, 0
}

func editableEdgeCanScrollFurther(sc *scrollCold, dir int) bool {
	if sc == nil || !sc.canScrollY {
		return false
	}
	if dir < 0 {
		return sc.offset.Y > sc.min.Y
	}
	if dir > 0 {
		return sc.offset.Y < sc.max.Y
	}
	return false
}

// editableEdgeScrollVelocity maps distance outside the vertical viewport edge
// to a linear ramp in [120, 900] logical px/s over 120 px.
func editableEdgeScrollVelocity(dist float32) float32 {
	if dist < 0 || !isFinite(dist) {
		return 0
	}
	t := min(dist/120, 1)
	return 120 + t*(900-120)
}

func nodeChainHas25D(n *RenderNode) bool {
	for cur := n; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if _, _, effActive := nodeVisualEffect(cur); effActive {
			return true
		}
	}
	return false
}

func computeNodeSameLayerAffine2D(t *treeStore, chain []*RenderNode, scale float32) scrollbarAffine2D {
	s := normalizeScale(scale)
	var baseXFX float32
	xf := identityScrollbarAffine2D()
	for i, cur := range slices.Backward(chain) {
		if es, er, effActive := nodeVisualEffect(cur); effActive {
			xf = xf.concatEffect(effectOriginPoint(cur), es, er)
		}
		if i == 0 {
			continue
		}
		if isPinnedRowActive(cur) {
			if m := computePinnedRowMetricsWithBaseX(t, cur, s, baseXFX); m.active {
				zone := pinnedChildZone(cur, chain[i-1])
				xf = xf.translate(m.zoneLogicalDx(zone), 0)
				baseXFX = m.zoneNextXF(zone)
			}
			continue
		}
		if cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				sh := sc.presentedScrollShift(s)
				xf = xf.translate(-sh.X, -sh.Y)
				snapX, _ := sc.snappedPhysicalShift(s)
				baseXFX -= snapX
			}
		}
	}
	return xf
}

func nodeSameLayerAffine2D(t *treeStore, target *RenderNode) scrollbarAffine2D {
	var chainBuf [nodeChainStackCap]*RenderNode
	chain, has25D := appendSameLayerChain(chainBuf[:0], target)
	if !has25D {
		return scrollbarAffine2D{}
	}
	return computeNodeSameLayerAffine2D(t, chain, t.presentedScale)
}

func editablePointerPos(t *treeStore, n *RenderNode, winPos Point) (Point, bool, bool) {
	if nodeChainHas25D(n) {
		localPos, ok := windowToNodeHitPoint(t, n, winPos)
		if !ok {
			return Point{}, true, false
		}
		return localPos, true, true
	}
	return winPos, false, true
}

// editableVisiblePadBox returns the editable node's visible padding box
// intersected with all ancestor/root/overlay clips (in node-local hit space
// under active 2.5D transforms, or window space otherwise), along with whether
// the top or bottom edge is strictly clipped by that clip rect.
func editableVisiblePadBox(t *treeStore, n *RenderNode) (visPadBox Rect, topClipped, bottomClipped, ok bool) {
	if t == nil || n == nil || n.flags&flagHidden != 0 {
		return Rect{}, false, false, false
	}
	localPadBox, _, _ := editablePaddingAndContentRect(n)
	if localPadBox.Empty() {
		return Rect{}, false, false, false
	}
	var chainBuf [nodeChainStackCap]*RenderNode
	if chain, has25D := appendSameLayerChain(chainBuf[:0], n); has25D {
		clip, okClip := computeNodeLocalClip25D(t, chain, normalizeScale(t.presentedScale), nodeHasLiveMovingScale)
		if !okClip {
			return Rect{}, false, false, false
		}
		vis := localPadBox.Intersect(clip)
		if vis.Empty() {
			return Rect{}, false, false, false
		}
		topClipped = clip.Y > localPadBox.Y
		bottomClipped = clip.Y+clip.Height < localPadBox.Y+localPadBox.Height
		return vis, topClipped, bottomClipped, true
	}
	winPadBox := shiftRectToWindowCoords(t, n, localPadBox)
	clip := nodeWindowClipRect(t, n)
	vis := winPadBox.Intersect(clip)
	if vis.Empty() || !isFiniteRect(vis) || !isFiniteRect(winPadBox) || !isFiniteRect(clip) {
		return Rect{}, false, false, false
	}
	topClipped = clip.Y > winPadBox.Y
	bottomClipped = clip.Y+clip.Height < winPadBox.Y+winPadBox.Height
	return vis, topClipped, bottomClipped, true
}

func (r *inputRouter) editableScrollablePadBox(t *treeStore, n *RenderNode) (Rect, *scrollCold, bool) {
	visPadBox, _, _, ok := editableVisiblePadBox(t, n)
	if !ok || n.flags&flagScrollable == 0 {
		return Rect{}, nil, false
	}
	if r != nil && r.win != nil && r.win.scroll.drag.active() && r.win.scroll.drag.target.nodeID == n.id {
		return Rect{}, nil, false
	}
	sc := n.scrollCold()
	if sc == nil || !sc.canScrollY {
		return Rect{}, nil, false
	}
	return visPadBox, sc, true
}

func (r *inputRouter) syncEditableEdgeScrollTimer(n *RenderNode, winPos Point) {
	r.syncEditableEdgeScrollTimerAt(n, winPos, r.eventNow())
}

func (r *inputRouter) editableEdgeScrollContext(t *treeStore, n *RenderNode, winPos Point) (*scrollCold, int, float32, bool) {
	pos, _, ok := editablePointerPos(t, n, winPos)
	if !ok {
		return nil, 0, 0, false
	}
	padBox, sc, ok := r.editableScrollablePadBox(t, n)
	if !ok {
		return nil, 0, 0, false
	}
	dir, dist := editableEdgeScrollDirection(padBox, pos.Y)
	if dir == 0 || !editableEdgeCanScrollFurther(sc, dir) {
		return nil, 0, 0, false
	}
	return sc, dir, dist, true
}

func (r *inputRouter) syncEditableEdgeScrollTimerAt(n *RenderNode, winPos Point, now time.Time) {
	if _, _, _, ok := r.editableEdgeScrollContext(r.tree(), n, winPos); !ok {
		r.disarmEditableEdgeScrollTimer()
		return
	}
	// Queue SSOT anti-starvation (Subtraction 2): only arm when absent from queue;
	// high-frequency moves update lastPos without pushing back the 16ms fire deadline.
	if !r.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
		r.armEditableEdgeScrollTimer(n.id, now)
	}
}

func (r *inputRouter) rearmEditableEdgeScrollAfterDiscard(now time.Time) {
	if live := r.resolveLiveEditableForDrag(r.tree(), &r.editable.drag); live != nil {
		r.syncEditableEdgeScrollTimerAt(live, r.editable.drag.lastPos, now)
	} else {
		r.stopEditableDrag()
	}
}

func (r *inputRouter) armEditableEdgeScrollTimer(targetID NodeID, now time.Time) {
	r.editable.drag.edgeLastTick = now
	r.win.timers.scheduleInternalTimer(
		r.win,
		internalTimerEdgeScroll,
		editableEdgeScrollTimerKey,
		now.Add(editableEdgeScrollInterval),
		targetID,
		(*Window).onEditableEdgeScrollTick,
	)
}

func (w *Window) onEditableEdgeScrollTick() {
	r := &w.input
	if !w.canAcceptPointerOrWheelInput() {
		r.stopEditableDrag()
		return
	}
	t := r.tree()
	d := &r.editable.drag
	n := r.resolveLiveEditableForDrag(t, d)
	if n == nil {
		r.stopEditableDrag()
		return
	}
	sc, dir, dist, ok := r.editableEdgeScrollContext(t, n, d.lastPos)
	if !ok {
		r.disarmEditableEdgeScrollTimer()
		return
	}

	now := w.currentNow()
	dt := editableEdgeScrollInterval
	if !d.edgeLastTick.IsZero() {
		if elapsed := now.Sub(d.edgeLastTick); elapsed > 0 {
			dt = min(elapsed, 100*time.Millisecond)
		}
	}
	d.edgeLastTick = now
	step := editableEdgeScrollVelocity(dist) * float32(dt.Seconds()) * float32(dir)
	w.cancelPendingEditableReveal(n.id)
	nextY := clampScrollAxis(sc.offset.Y+step, sc.min.Y, sc.max.Y)
	if nextY != sc.offset.Y {
		sc.offset.Y = nextY
		t.markScrollOffsetDirty(n)
		w.pipeline.markScrollPrevDirty(n)
		w.scroll.offsetsDirty = true
	}

	gen, targetID, state, textRev := d.gen, d.targetID, d.state, d.textRev
	mode, anchorStart, anchorEnd := d.mode, d.anchorStart, d.anchorEnd
	lastPos := d.lastPos
	ec := n.editableCold()
	multi, obscured := ec.effectiveMultiLine(), ec.obscured

	tok := pushActiveUIApp(w.app)
	defer popActiveUIApp(tok)
	prevKind := r.enterInputDispatchWithKind(inputKindPointer, d.pointerID, d.pointerType, PointerMove, PointerButtonNone)
	completed := false
	defer func() {
		r.leaveInputDispatch()
		r.popInputKind(prevKind)
		if !completed {
			r.resetEditableInteraction()
		}
		w.wakeIfNeedsNextFrame()
	}()

	if idx, aff, hitOK := r.editableDragHitOffset(t, n, lastPos); hitOK {
		unitStart, unitEnd := editableUnitRange(state.text, idx, multi, obscured, mode)
		nextSel := computeEditableDragSelection(mode, anchorStart, anchorEnd, idx, unitStart, unitEnd)
		nextAff := aff
		if mode != editableSelectChar {
			nextAff = text.AffinityStrong
		}
		w.applyEditableSelectionMode(t, targetID, nextSel, nextAff, false, 0, false)
	}
	completed = true

	live := r.validateEditableDragAfterCallback(gen, targetID, state, textRev, true)
	if live == nil {
		return
	}
	r.syncEditableEdgeScrollTimer(live, r.editable.drag.lastPos)
}
