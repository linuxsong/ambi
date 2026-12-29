package core

import (
	"runtime"
	"slices"

	"github.com/linuxsong/ambi/internal/text"
)

// --- Unit selection helpers (UAX #29 word & paragraph) ---

func wordBoundsAtOffset(s string, off int) (start, end int) {
	if len(s) == 0 {
		return 0, 0
	}
	off = max(0, min(off, len(s)))
	if off == len(s) {
		off = text.PrevGrapheme(s, off)
	}
	ws, we, _ := text.WordAround(s, off)
	return ws, we
}

func paragraphBoundsAtOffset(s string, off int) (start, end int) {
	if len(s) == 0 {
		return 0, 0
	}
	off = max(0, min(off, len(s)))
	start = off
	for start > 0 && s[start-1] != '\n' {
		start--
	}
	end = off
	for end < len(s) && s[end] != '\n' {
		end++
	}
	return start, end
}

func selectionUnitBounds(n *RenderNode, off int, unit readOnlySelectUnit) (start, end int) {
	if n == nil || n.cold == nil || n.cold.text == nil {
		return 0, 0
	}
	s := n.cold.text.content
	switch unit {
	case roSelectWord:
		return wordBoundsAtOffset(s, off)
	case roSelectParagraph:
		return paragraphBoundsAtOffset(s, off)
	default:
		off = max(0, min(off, len(s)))
		return off, off
	}
}

func compareParticipantOrder(parts []*RenderNode, aID NodeID, aOff int, bID NodeID, bOff int) int {
	ai := findParticipantIndex(parts, aID)
	bi := findParticipantIndex(parts, bID)
	if ai != bi {
		if ai < bi {
			return -1
		}
		return 1
	}
	if aOff < bOff {
		return -1
	}
	if aOff > bOff {
		return 1
	}
	return 0
}

func (w *Window) applyReadOnlySelectionEndpoints(scopeRoot *RenderNode, anchor, focus readOnlySelectionPoint) {
	w.applyReadOnlySelectionEndpointsWithAffinity(scopeRoot, anchor, focus, text.AffinityStrong, false)
}

func (w *Window) applyReadOnlySelectionEndpointsWithAffinity(
	scopeRoot *RenderNode,
	anchor, focus readOnlySelectionPoint,
	aff text.Affinity,
	softLineEnd bool,
) {
	if w == nil || w.pipeline == nil || w.pipeline.tree == nil || scopeRoot == nil {
		return
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	aIdx := findParticipantIndex(parts, anchor.nodeID)
	fIdx := findParticipantIndex(parts, focus.nodeID)
	if aIdx < 0 || fIdx < 0 {
		w.clearTextSelection()
		return
	}
	if !selectionRangeHasSourceBytes(parts, aIdx, anchor.offset, fIdx, focus.offset) {
		w.textSel.resetActive()
		w.pipeline.render.visualStale = true
		w.wakeIfNeedsNextFrame()
		return
	}
	loIdx, hiIdx := min(aIdx, fIdx), max(aIdx, fIdx)
	midIDs, midHash := computeStrictMidMeta(parts, loIdx, hiIdx)
	w.textSel.active = true
	w.textSel.scopeID = scopeRoot.id
	w.textSel.anchor = anchor
	w.textSel.focus = focus
	w.textSel.focusAffinity = aff
	w.textSel.focusSoftLineEnd = softLineEnd
	w.textSel.strictMidIDs = midIDs
	w.textSel.strictMidHash = midHash
	w.textSel.hasGoalX = false
	w.textSel.goalXPx = 0
	w.pipeline.render.visualStale = true
	w.wakeIfNeedsNextFrame()
}

func (w *Window) hasLiveSelectionTree() bool {
	return w != nil && !w.closed && w.pipeline != nil && w.pipeline.tree != nil
}

func (w *Window) updateReadOnlySelectionDragAt(winPos Point) {
	if !w.hasLiveSelectionTree() {
		return
	}
	d := &w.textSel.drag
	if !d.active || d.stale {
		return
	}
	d.lastWinPos = winPos
	scopeRoot := w.pipeline.tree.arena.resolve(d.scopeID)
	if !isValidSelectionScopeRoot(w.pipeline.tree, scopeRoot) {
		d.stale = true
		w.clearTextSelection()
		return
	}
	hit := w.pipeline.hitTestScopeParticipants(scopeRoot, winPos)
	if !hit.found {
		return
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if d.unit == roSelectChar {
		focus := makeReadOnlySelectionPoint(hit.node, hit.offset)
		w.applyReadOnlySelectionEndpointsWithAffinity(scopeRoot, d.anchorUnitStart, focus, hit.affinity, hit.softLineEnd)
		return
	}
	uStart, uEnd := selectionUnitBounds(hit.node, hit.offset, d.unit)
	cmpStart := compareParticipantOrder(parts, hit.node.id, uStart, d.anchorUnitStart.nodeID, d.anchorUnitStart.offset)
	cmpEnd := compareParticipantOrder(parts, hit.node.id, uEnd, d.anchorUnitEnd.nodeID, d.anchorUnitEnd.offset)
	if cmpStart < 0 {
		focus := makeReadOnlySelectionPoint(hit.node, uStart)
		w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitEnd, focus)
		return
	}
	if cmpEnd > 0 {
		focus := makeReadOnlySelectionPoint(hit.node, uEnd)
		w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitStart, focus)
		return
	}
	w.applyReadOnlySelectionEndpoints(scopeRoot, d.anchorUnitStart, d.anchorUnitEnd)
}

// --- Pointer arbitration & cursor participation ---

type readOnlyDownProbe struct {
	won       bool
	isLink    bool
	blankHit  bool
	scopeID   NodeID
	linkID    NodeID
	textID    NodeID
	clickKey  NodeID
	scopeNode *RenderNode
}

func (r *inputRouter) probeReadOnlySelectionDown(chain []NodeID) readOnlyDownProbe {
	t := r.tree()
	if t == nil || len(chain) == 0 || !treeHasSelectionScope(t) {
		return readOnlyDownProbe{}
	}
	leaf := t.arena.resolve(chain[len(chain)-1])
	if leaf == nil {
		return readOnlyDownProbe{}
	}
	if leaf.kind == kindTextLink {
		scope := enclosingSelectionScopeRoot(t, leaf)
		if scope == nil {
			return readOnlyDownProbe{}
		}
		return readOnlyDownProbe{
			won:       true,
			isLink:    true,
			scopeID:   scope.id,
			linkID:    leaf.id,
			textID:    leaf.parentPtr.id,
			clickKey:  leaf.id,
			scopeNode: scope,
		}
	}
	if leaf.kind == kindText {
		scope := enclosingSelectionScopeRoot(t, leaf)
		if scope == nil {
			return readOnlyDownProbe{}
		}
		return readOnlyDownProbe{
			won:       true,
			scopeID:   scope.id,
			textID:    leaf.id,
			clickKey:  scope.id,
			scopeNode: scope,
		}
	}
	// Check whether the click landed on blank background inside a SelectionScope.
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if n == nil || n.isOverlayHost() {
			break
		}
		if n.flags&flagSelectionScope != 0 {
			if isValidSelectionScopeRoot(t, n) {
				return readOnlyDownProbe{
					blankHit:  true,
					scopeID:   n.id,
					clickKey:  n.id,
					scopeNode: n,
				}
			}
			return readOnlyDownProbe{}
		}
		if n.flags&flagSelectionExcluded != 0 || n.kind == kindEditableText || n.kind == kindCanvas || nodeHasSelectionBlockingInteraction(n) {
			return readOnlyDownProbe{}
		}
	}
	return readOnlyDownProbe{}
}

func (r *inputRouter) redirectDefaultPointerFocusToScope(scopeID NodeID, seqBefore uint64) {
	if r == nil || r.win == nil || !scopeID.Valid() {
		return
	}
	t := r.tree()
	if t == nil || !canReceiveFocus(t, t.arena.resolve(scopeID)) {
		return
	}
	f := &r.win.focus
	// Only override if no programmatic focus ran before or during pointer down,
	// or if applyDefaultPointerFocus just queued a pointer focus on a descendant.
	if f.pendingSeq == seqBefore {
		if f.nodeID == scopeID && !f.focusVisible {
			return
		}
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeID, visible: false})
		return
	}
	if f.pending.source == focusSourcePointer && f.pending.kind == focusIntentNode && f.pending.nodeID != scopeID {
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeID, visible: false})
	}
}

func (r *inputRouter) beginReadOnlySelectionCapture(
	sess *pointerSession,
	btnIdx int,
	ev PointerEvent,
	ro readOnlyDownProbe,
	seqBefore uint64,
) {
	// Only one pointer owns window-level read-only selection drag at a time.
	// A rejected second primary pointer cancels its own downNotified obligations,
	// suppresses its matching PointerUp to preserve PointerDown->PointerCancel
	// terminal semantics, and returns without redirecting focus away from the
	// active drag's scope.
	if r.win.textSel.drag.active {
		r.cancelDownNotifiedForReadOnlyCapture(sess, btnIdx, ev.Button, ev.Position)
		if mask, ok := ev.Button.Mask(); ok {
			sess.secondary.suppressedUpButtons |= mask
		}
		return
	}
	r.redirectDefaultPointerFocusToScope(ro.scopeID, seqBefore)
	r.cancelDownNotifiedForReadOnlyCapture(sess, btnIdx, ev.Button, ev.Position)
	if sess.drag.state == dragPending {
		sess.drag = pointerDrag{}
	}
	r.nextCaptureGen++
	gen := r.nextCaptureGen
	sess.capture = pointerCapture{
		kind:      captureReadOnlySelection,
		targetID:  ro.scopeID,
		owningBtn: ev.Button,
		gen:       gen,
	}
	r.win.markCursorDirty()
	if r.win.scroll.hover.matchesPointer(sess.id, sess.typ) {
		r.clearScrollbarHover(r.tree(), true)
	}

	hit := r.win.pipeline.hitTestScopeParticipants(ro.scopeNode, ev.Position)
	unit := roSelectChar
	if !ev.Modifiers.Shift() {
		switch {
		case ev.Clicks >= 3:
			unit = roSelectParagraph
		case ev.Clicks == 2:
			unit = roSelectWord
		default:
			unit = roSelectChar
		}
	}
	drag := readOnlySelectionDrag{
		active:      true,
		gen:         gen,
		pointerID:   sess.id,
		pointerType: sess.typ,
		scopeID:     ro.scopeID,
		unit:        unit,
		lastWinPos:  ev.Position,
		clickKey:    ro.clickKey,
		clicks:      ev.Clicks,
		startPos:    ev.Position,
	}
	if !hit.found {
		r.win.textSel.drag = drag
		return
	}
	if ev.Modifiers.Shift() && r.win.textSel.active && r.win.textSel.scopeID == ro.scopeID {
		drag.unit = roSelectChar
		drag.anchorUnitStart = r.win.textSel.anchor
		drag.anchorUnitEnd = r.win.textSel.anchor
		r.win.textSel.drag = drag
		focus := makeReadOnlySelectionPoint(hit.node, hit.offset)
		r.win.applyReadOnlySelectionEndpointsWithAffinity(ro.scopeNode, drag.anchorUnitStart, focus, hit.affinity, hit.softLineEnd)
		return
	}
	uStart, uEnd := selectionUnitBounds(hit.node, hit.offset, unit)
	drag.anchorUnitStart = makeReadOnlySelectionPoint(hit.node, uStart)
	drag.anchorUnitEnd = makeReadOnlySelectionPoint(hit.node, uEnd)
	r.win.textSel.drag = drag
	r.win.applyReadOnlySelectionEndpoints(ro.scopeNode, drag.anchorUnitStart, drag.anchorUnitEnd)
}

func (r *inputRouter) promotePendingReadOnlyLink(sess *pointerSession, ev PointerEvent) bool {
	if sess == nil || !sess.pendingReadOnlyLink.active {
		return false
	}
	pl := sess.pendingReadOnlyLink
	sess.pendingReadOnlyLink = pendingReadOnlyLink{}
	mask, ok := pl.owningBtn.Mask()
	if !ok || sess.downButtons&mask == 0 || r.win.textSel.drag.active {
		return false
	}
	t := r.tree()
	if t == nil {
		return false
	}
	scopeNode := t.arena.resolve(pl.scopeID)
	if !isValidSelectionScopeRoot(t, scopeNode) {
		return false
	}
	btnIdx, validBtn := buttonIndex(pl.owningBtn)
	if validBtn {
		press := &sess.presses[btnIdx]
		oldTarget := press.targetID
		press.active = false
		press.targetID = 0
		press.clickKey = 0
		press.startPos = Point{}
		press.clicks = 0
		press.clickEligible = false
		if oldTarget.Valid() {
			r.syncInteractionFlags(oldTarget)
		}
	}
	r.cancelAndSuppressButtonsForLinkPromotion(sess, pl.owningBtn, ev.Position)
	sess.secondary.clearAllPending()
	if sess.drag.state == dragPending {
		sess.drag = pointerDrag{}
	}
	if canReceiveFocus(t, scopeNode) {
		r.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourcePointer, nodeID: scopeNode.id, visible: false})
	}
	r.nextCaptureGen++
	gen := r.nextCaptureGen
	sess.capture = pointerCapture{
		kind:      captureReadOnlySelection,
		targetID:  pl.scopeID,
		owningBtn: pl.owningBtn,
		gen:       gen,
	}
	r.win.markCursorDirty()
	if r.win.scroll.hover.matchesPointer(sess.id, sess.typ) {
		r.clearScrollbarHover(t, true)
	}
	hit := r.win.pipeline.hitTestScopeParticipants(scopeNode, pl.startPos)
	if !hit.found {
		hit = r.win.pipeline.hitTestScopeParticipants(scopeNode, ev.Position)
	}
	var anchorPt readOnlySelectionPoint
	if hit.found {
		anchorPt = makeReadOnlySelectionPoint(hit.node, hit.offset)
	}
	r.win.textSel.drag = readOnlySelectionDrag{
		active:           true,
		gen:              gen,
		pointerID:        sess.id,
		pointerType:      sess.typ,
		scopeID:          pl.scopeID,
		unit:             roSelectChar,
		anchorUnitStart:  anchorPt,
		anchorUnitEnd:    anchorPt,
		lastWinPos:       ev.Position,
		crossedThreshold: true,
		clickKey:         pl.linkID,
		clicks:           pl.clicks,
		startPos:         pl.startPos,
	}
	if hit.found {
		r.win.updateReadOnlySelectionDragAt(ev.Position)
	}
	return true
}

func (r *inputRouter) cancelAndSuppressButtonsForLinkPromotion(sess *pointerSession, owningBtn PointerButton, pos Point) {
	for b := range sess.presses {
		btn := PointerButtonPrimary + PointerButton(b)
		r.cancelDownNotifiedForReadOnlyCapture(sess, b, btn, pos)
		if btn == owningBtn {
			continue
		}
		r.clearPressSlot(sess, b)
		if mask, ok := btn.Mask(); ok && sess.downButtons&mask != 0 {
			sess.secondary.suppressedUpButtons |= mask
		}
	}
}

func (r *inputRouter) hasMultiClickTarget(t *treeStore, n *RenderNode) bool {
	if nodeClickPressStillActive(t, n) {
		return true
	}
	if t == nil || n == nil {
		return false
	}
	if isValidSelectionScopeRoot(t, n) {
		return true
	}
	return n.kind == kindTextLink && nodeEligibleForPointer(t, n)
}

func nodeParticipatesInReadOnlySelection(t *treeStore, n *RenderNode) bool {
	if t == nil || n == nil || n.kind != kindText || !treeHasSelectionScope(t) {
		return false
	}
	return enclosingSelectionScopeRoot(t, n) != nil
}

// --- Keyboard L16 read-only selection navigation, Mod+A, and Mod+C ---

func (w *Window) dispatchKeyL16ReadOnlySelection(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent) bool {
	return w.dispatchKeyL16ReadOnlySelectionForOS(t, focusedID, focusSeqBefore, ev, runtime.GOOS)
}

func (w *Window) dispatchKeyL16ReadOnlySelectionForOS(t *treeStore, focusedID NodeID, focusSeqBefore uint64, ev KeyEvent, goos string) bool {
	if w.input.dispatchRevoked() || w.focus.pendingSeq != focusSeqBefore {
		return false
	}
	focused := w.input.resolveLiveKeyTarget(focusedID)
	scopeRoot := resolveSelectionScopeForFocus(t, focused)
	if scopeRoot == nil {
		return false
	}
	mod := modKeyForOS(goos)
	word := wordModForOS(goos)

	if ev.Modifiers == mod {
		switch ev.Key {
		case "a", "A":
			if !ev.Repeat {
				w.selectAllInScope(scopeRoot)
			}
			return true
		case "c", "C":
			if !w.textSel.active || w.textSel.scopeID != scopeRoot.id {
				return false
			}
			if !ev.Repeat {
				w.executeReadOnlyCopy()
			}
			return true
		default:
			return false
		}
	}
	if ev.Modifiers&ModifierShift == 0 {
		return false
	}
	return w.handleReadOnlySelectionExtendKey(scopeRoot, ev, mod, word, goos)
}

func (w *Window) selectAllInScope(scopeRoot *RenderNode) {
	if w == nil || w.pipeline == nil || scopeRoot == nil {
		return
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	firstIdx := firstNonEmptySelectionParticipant(parts)
	lastIdx := nextNonEmptySelectionParticipant(parts, len(parts), -1)
	if firstIdx < 0 || lastIdx < 0 {
		w.clearTextSelection()
		return
	}
	first := parts[firstIdx]
	last := parts[lastIdx]
	anchor := makeReadOnlySelectionPoint(first, 0)
	focus := makeReadOnlySelectionPoint(last, len(last.cold.text.content))
	w.applyReadOnlySelectionEndpointsWithAffinity(scopeRoot, anchor, focus, text.AffinityBefore, false)
}

func (w *Window) executeReadOnlyCopy() {
	if w == nil || w.closed || w.app == nil || w.pipeline == nil || w.textSel.copyInFlight {
		return
	}
	w.textSel.copyInFlight = true
	defer func() {
		w.textSel.copyInFlight = false
	}()
	res := w.pipeline.resolveIdleMainTextSelection()
	if !res.active || res.plainText == "" {
		return
	}
	pkg := TextPackage(res.plainText)
	pkg.Sensitive = res.hasPrivate
	if err := w.app.writeClipboardInternal(pkg); err != nil {
		w.reportWindowError(err)
	}
}

type roKeyMoveKind uint8

const (
	roKeyMoveNone roKeyMoveKind = iota
	roKeyMoveCharLeft
	roKeyMoveCharRight
	roKeyMoveWordLeft
	roKeyMoveWordRight
	roKeyMoveLineStart
	roKeyMoveLineEnd
	roKeyMoveDocStart
	roKeyMoveDocEnd
	roKeyMoveLineUp
	roKeyMoveLineDown
)

func classifyReadOnlyExtendKey(ev KeyEvent, mod, word Modifiers, goos string) roKeyMoveKind {
	nonShift := ev.Modifiers &^ ModifierShift
	switch nonShift {
	case ModifierNone:
		switch ev.Key {
		case KeyLeft:
			return roKeyMoveCharLeft
		case KeyRight:
			return roKeyMoveCharRight
		case KeyUp:
			return roKeyMoveLineUp
		case KeyDown:
			return roKeyMoveLineDown
		case KeyHome:
			return roKeyMoveLineStart
		case KeyEnd:
			return roKeyMoveLineEnd
		default:
			return roKeyMoveNone
		}
	case word:
		switch ev.Key {
		case KeyLeft:
			return roKeyMoveWordLeft
		case KeyRight:
			return roKeyMoveWordRight
		case KeyHome:
			if word == mod {
				return roKeyMoveDocStart
			}
		case KeyEnd:
			if word == mod {
				return roKeyMoveDocEnd
			}
		default:
		}
		return roKeyMoveNone
	case mod:
		switch ev.Key {
		case KeyHome:
			return roKeyMoveDocStart
		case KeyEnd:
			return roKeyMoveDocEnd
		case KeyLeft:
			if goos == "darwin" {
				return roKeyMoveLineStart
			}
		case KeyRight:
			if goos == "darwin" {
				return roKeyMoveLineEnd
			}
		case KeyUp:
			if goos == "darwin" {
				return roKeyMoveDocStart
			}
		case KeyDown:
			if goos == "darwin" {
				return roKeyMoveDocEnd
			}
		default:
		}
		return roKeyMoveNone
	default:
		return roKeyMoveNone
	}
}

func (w *Window) handleReadOnlySelectionExtendKey(scopeRoot *RenderNode, ev KeyEvent, mod, word Modifiers, goos string) bool {
	move := classifyReadOnlyExtendKey(ev, mod, word, goos)
	if move == roKeyMoveNone {
		return false
	}
	parts := w.pipeline.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		return true
	}

	var anchor readOnlySelectionPoint
	var focusIdx int
	var focusOff int
	focusAff := text.AffinityStrong
	focusSoftEnd := false
	if w.textSel.active && w.textSel.scopeID == scopeRoot.id {
		anchor = w.textSel.anchor
		focusIdx = findParticipantIndex(parts, w.textSel.focus.nodeID)
		focusOff = w.textSel.focus.offset
		focusAff = w.textSel.focusAffinity
		focusSoftEnd = w.textSel.focusSoftLineEnd
	}
	if !anchor.nodeID.Valid() || focusIdx < 0 {
		firstIdx := firstNonEmptySelectionParticipant(parts)
		if firstIdx < 0 {
			return true
		}
		anchor = makeReadOnlySelectionPoint(parts[firstIdx], 0)
		focusIdx = firstIdx
		focusOff = 0
		focusAff = text.AffinityStrong
		focusSoftEnd = false
	}

	keepGoal := false
	goalX := w.textSel.goalXPx
	nextIdx, aff, nextSoftEnd := focusIdx, text.AffinityStrong, false
	var nextOff int
	switch move {
	case roKeyMoveCharLeft:
		nextIdx, nextOff = stepReadOnlyChar(parts, focusIdx, focusOff, -1)
	case roKeyMoveCharRight:
		nextIdx, nextOff = stepReadOnlyChar(parts, focusIdx, focusOff, 1)
	case roKeyMoveWordLeft:
		nextIdx, nextOff = stepReadOnlyWord(parts, focusIdx, focusOff, -1)
	case roKeyMoveWordRight:
		nextIdx, nextOff = stepReadOnlyWord(parts, focusIdx, focusOff, 1)
	case roKeyMoveLineStart:
		nextOff, aff, nextSoftEnd = w.pipeline.readOnlyLineEdge(parts[focusIdx], focusOff, focusAff, focusSoftEnd, false)
	case roKeyMoveLineEnd:
		nextOff, aff, nextSoftEnd = w.pipeline.readOnlyLineEdge(parts[focusIdx], focusOff, focusAff, focusSoftEnd, true)
	case roKeyMoveDocStart:
		if firstIdx := firstNonEmptySelectionParticipant(parts); firstIdx >= 0 {
			nextIdx, nextOff = firstIdx, 0
		}
	case roKeyMoveDocEnd:
		if lastIdx := nextNonEmptySelectionParticipant(parts, len(parts), -1); lastIdx >= 0 {
			nextIdx = lastIdx
			nextOff = len(parts[lastIdx].cold.text.content)
			aff = text.AffinityBefore
		}
	case roKeyMoveLineUp, roKeyMoveLineDown:
		keepGoal = true
		if !w.textSel.hasGoalX {
			goalX = w.pipeline.readOnlyCaretWindowX(parts[focusIdx], focusOff, focusAff, focusSoftEnd)
		}
		dir := 1
		if move == roKeyMoveLineUp {
			dir = -1
		}
		nextIdx, nextOff, aff, nextSoftEnd = w.pipeline.stepReadOnlyVerticalLine(parts, focusIdx, focusOff, focusAff, focusSoftEnd, goalX, dir)
	default:
		return false
	}

	nextFocus := makeReadOnlySelectionPoint(parts[nextIdx], nextOff)
	w.applyReadOnlySelectionEndpointsWithAffinity(scopeRoot, anchor, nextFocus, aff, nextSoftEnd)
	if keepGoal && w.textSel.active {
		w.textSel.hasGoalX = true
		w.textSel.goalXPx = goalX
	}
	w.enqueueRevealTextSelectionFocusRect(nextFocus.nodeID, nextFocus.offset, aff, nextSoftEnd)
	return true
}

func firstNonEmptySelectionParticipant(parts []*RenderNode) int {
	for i, p := range parts {
		if len(p.cold.text.content) > 0 {
			return i
		}
	}
	return -1
}

func nextNonEmptySelectionParticipant(parts []*RenderNode, from, dir int) int {
	for i := from + dir; i >= 0 && i < len(parts); i += dir {
		if len(parts[i].cold.text.content) > 0 {
			return i
		}
	}
	return -1
}

func stepReadOnlyChar(parts []*RenderNode, idx, off, dir int) (int, int) {
	s := parts[idx].cold.text.content
	off = max(0, min(off, len(s)))
	if dir < 0 {
		if off > 0 {
			return idx, text.PrevGrapheme(s, off)
		}
		if prevIdx := nextNonEmptySelectionParticipant(parts, idx, -1); prevIdx >= 0 {
			prev := parts[prevIdx].cold.text.content
			return prevIdx, len(prev)
		}
		return idx, 0
	}
	if off < len(s) {
		return idx, text.NextGrapheme(s, off)
	}
	if nextIdx := nextNonEmptySelectionParticipant(parts, idx, 1); nextIdx >= 0 {
		return nextIdx, 0
	}
	return idx, len(s)
}

func stepReadOnlyWord(parts []*RenderNode, idx, off, dir int) (int, int) {
	s := parts[idx].cold.text.content
	off = max(0, min(off, len(s)))
	if dir < 0 {
		if off > 0 {
			return idx, text.PrevWordStart(s, off)
		}
		if prevIdx := nextNonEmptySelectionParticipant(parts, idx, -1); prevIdx >= 0 {
			prev := parts[prevIdx].cold.text.content
			return prevIdx, text.PrevWordStart(prev, len(prev))
		}
		return idx, 0
	}
	if off < len(s) {
		return idx, text.NextWordEnd(s, off)
	}
	if nextIdx := nextNonEmptySelectionParticipant(parts, idx, 1); nextIdx >= 0 {
		next := parts[nextIdx].cold.text.content
		return nextIdx, text.NextWordEnd(next, 0)
	}
	return idx, len(s)
}
