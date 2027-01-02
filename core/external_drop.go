package core

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// DropOperation is a bitmask of drag-and-drop operations negotiated between
// external OS drag sources and Ambi drop targets (ADR-083, D4470).
type DropOperation uint8

const (
	DropNone DropOperation = 0
	DropCopy DropOperation = 1 << iota
	DropMove
	DropLink
)

const allDropOperations = DropCopy | DropMove | DropLink

// Compile-time lockstep guarantee between core.DropOperation and platform.DragOperation.
var (
	_ [DropNone ^ DropOperation(platform.DragNone)]struct{}
	_ [DropCopy ^ DropOperation(platform.DragCopy)]struct{}
	_ [DropMove ^ DropOperation(platform.DragMove)]struct{}
	_ [DropLink ^ DropOperation(platform.DragLink)]struct{}
)

// ExternalDropEvent describes an inbound OS drag-over, leave, or drop event
// delivered to a DivElement target.
type ExternalDropEvent struct {
	Target        NodeID        // target node identity (no mandatory .ID required)
	Formats       DataFormat    // offered formats (hover) or delivered formats (drop)
	Data          DataPackage   // populated on OnExternalDrop only; empty during hover
	Allowed       DropOperation // source-permitted operations
	Operation     DropOperation // negotiated operation on OnExternalDrop; DropNone during hover
	Position      Point         // window logical coordinates
	LocalPosition Point         // target-local logical coordinates
	TargetSize    Size          // target logical size
	Leave         bool          // true on final OnExternalDragOver when leaving, dropped, or retired
}

type externalDragState struct {
	active         bool
	targetID       NodeID
	lastPos        Point
	formats        DataFormat
	allowed        DropOperation
	matchedFormats DataFormat
	negotiatedOp   DropOperation
	dropSeq        uint64
}

func nextExternalDropSeq(prev uint64) uint64 {
	next := prev + 1
	if next == 0 {
		return 1
	}
	return next
}

func (w *Window) isLiveVisibleForExternalDrag() bool {
	return w != nil &&
		!w.closed &&
		!w.effectiveHidden() &&
		w.app != nil &&
		w.app.canAcceptWindow() &&
		w.pipeline != nil &&
		!w.app.isVerifyReadOnly() &&
		!w.isBlockedByModalFilePanel()
}

func (w *Window) externalDragRetireDelivery() retirementDelivery {
	if w == nil || w.closed || w.app == nil || !w.app.canAcceptWindow() {
		return deliverySilent
	}
	return deliveryNotify
}

func nodeEligibleForExternalDrop(t *treeStore, n *RenderNode) bool {
	return nodeEligibleForPointer(t, n)
}

func nodeExternalDnDSpec(n *RenderNode) *externalDnDSpec {
	if n == nil || n.cold == nil || n.cold.interact == nil {
		return nil
	}
	return n.cold.interact.extDnd
}

func nodeHasExternalDrop(n *RenderNode) bool {
	spec := nodeExternalDnDSpec(n)
	return spec != nil && spec.onDrop != nil
}

func nodeMatchesExternalDrop(n *RenderNode, formats DataFormat, allowed DropOperation) bool {
	spec := nodeExternalDnDSpec(n)
	if spec == nil || spec.onDrop == nil {
		return false
	}
	matched := spec.accept & formats
	return matched != 0 && constrainAllowedForFiles(allowed, matched&DataFormatFiles != 0) != DropNone
}

func findExternalDropTarget(t *treeStore, pos Point, formats DataFormat, allowed DropOperation) *RenderNode {
	if t == nil || formats == 0 || allowed&allDropOperations == DropNone {
		return nil
	}
	hit := enabledHitOrNil(hitTestTree(t, pos))
	for cur := hit; cur != nil; cur = cur.parentPtr {
		if nodeEligibleForExternalDrop(t, cur) && nodeMatchesExternalDrop(cur, formats, allowed) {
			return cur
		}
		if cur.isOverlayHost() {
			break
		}
	}
	return nil
}

func constrainAllowedForFiles(allowed DropOperation, hasFiles bool) DropOperation {
	allowed &= allDropOperations
	if hasFiles {
		allowed &= DropCopy
	}
	return allowed
}

func defaultExternalDropOp(effAllowed DropOperation) DropOperation {
	return effAllowed & DropCopy
}

func constrainExternalDropOp(op, effAllowed DropOperation) DropOperation {
	if effAllowed == DropNone {
		return DropNone
	}
	op &= effAllowed
	switch {
	case op&DropCopy != 0:
		return DropCopy
	case op&DropLink != 0:
		return DropLink
	case op&DropMove != 0:
		return DropMove
	default:
		return DropNone
	}
}

func resolveExternalMoveAllowed(ev platform.ExternalDragEvent) DropOperation {
	allowed := DropOperation(ev.Allowed) & allDropOperations
	if ev.AllowedSet {
		return allowed
	}
	if allowed == DropNone {
		return DropCopy
	}
	return allowed
}

func resolveExternalDropAllowed(ev platform.ExternalDragEvent, cur externalDragState) DropOperation {
	allowed := DropOperation(ev.Allowed) & allDropOperations
	if ev.AllowedSet {
		return allowed
	}
	if allowed != DropNone {
		return allowed
	}
	if cur.active {
		return cur.allowed
	}
	return DropCopy
}

// isDragOverFlagTarget is the single union predicate driving flagHasDragOver
// (bit 28). M1.4h-1 in-app drop targets extend this predicate instead of
// adding a second writer.
func (r *inputRouter) isDragOverFlagTarget(id NodeID) bool {
	return id.Valid() && r.extDrag.active && r.extDrag.targetID == id && r.extDrag.negotiatedOp != DropNone
}

// syncDragOverFlag is the sole writer of flagHasDragOver on RenderNode.flags.
func (r *inputRouter) syncDragOverFlag(id NodeID) bool {
	t := r.tree()
	if t == nil || !id.Valid() {
		return false
	}
	n := t.arena.resolve(id)
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	want := r.isDragOverFlagTarget(id)
	had := n.flags&flagHasDragOver != 0
	if want == had {
		return false
	}
	updateFlag(&n.flags, flagHasDragOver, want)
	r.win.markCursorDirty()
	if want {
		needWake := r.markInteractionScopeOrStyleDirty(t, n, true, 0)
		return needWake || (nodeEligibleForExternalDrop(t, n) && n.hasInteractiveStates())
	}
	return r.markInteractionScopeOrStyleDirty(t, n, false, flagHasDragOver)
}

func (r *inputRouter) externalDragDispatchAborted() bool {
	return r == nil ||
		r.win == nil ||
		r.win.closed ||
		r.win.effectiveHidden() ||
		r.win.hideGen != r.activeStartHideGen ||
		r.commitGen != r.activeStartCommitGen ||
		r.win.isBlockedByModalFilePanel()
}

func (r *inputRouter) buildExternalDropEventForNode(
	t *treeStore,
	n *RenderNode,
	targetID NodeID,
	formats DataFormat,
	allowed DropOperation,
	op DropOperation,
	pos Point,
	leave bool,
) ExternalDropEvent {
	ev := ExternalDropEvent{
		Target:    targetID,
		Formats:   formats,
		Allowed:   allowed,
		Operation: op,
		Position:  pos,
		Leave:     leave,
	}
	if bounds, valid := nodeLiveBounds(t, n); valid {
		ev.TargetSize = Size{Width: bounds.Width, Height: bounds.Height}
		if local, ok := windowToNodeLocal(t, n, pos); ok {
			ev.LocalPosition = local
		}
	}
	return ev
}

func (r *inputRouter) buildFrozenExternalLeaveEvent(snap frozenInteractNode, old externalDragState) ExternalDropEvent {
	ev := ExternalDropEvent{
		Target:   old.targetID,
		Formats:  old.formats,
		Allowed:  old.allowed,
		Position: old.lastPos,
		Leave:    true,
	}
	if snap.boundsValid {
		ev.TargetSize = Size{Width: snap.bounds.Width, Height: snap.bounds.Height}
		ev.LocalPosition = old.lastPos.Sub(Point{X: snap.bounds.X, Y: snap.bounds.Y})
	}
	return ev
}

func (r *inputRouter) invokeExternalDragOverGuarded(
	n *RenderNode,
	fn func(*Cx, ExternalDropEvent) DropOperation,
	ev ExternalDropEvent,
) (chosen DropOperation) {
	if fn == nil || n == nil || r == nil || r.win == nil {
		return DropNone
	}
	t := r.tree()
	if t == nil {
		return DropNone
	}
	cx, depth := r.pushEventCx(t, n, r.eventNow())
	defer r.popEventCx(depth)
	defer func() {
		if rec := recover(); rec != nil {
			chosen = DropNone
			if r.win.app != nil {
				r.win.app.recordAppError(fmt.Errorf("core: OnExternalDragOver panicked: %v", rec))
			}
		}
	}()
	return fn(cx, ev)
}

func (r *inputRouter) invokeExternalDragLeaveSync(old externalDragState) {
	t := r.tree()
	if t == nil || !old.targetID.Valid() {
		return
	}
	n := t.arena.resolve(old.targetID)
	spec := nodeExternalDnDSpec(n)
	if n == nil || n.flags&flagDead != 0 || spec == nil || spec.onDragOver == nil {
		return
	}
	leaveEv := r.buildExternalDropEventForNode(t, n, old.targetID, old.formats, old.allowed, DropNone, old.lastPos, true)
	_ = r.invokeExternalDragOverGuarded(n, spec.onDragOver, leaveEv)
}

func (r *inputRouter) leaveCurrentExternalDragTargetSync() {
	if r == nil || !r.extDrag.active {
		return
	}
	old := r.extDrag
	r.extDrag = externalDragState{dropSeq: nextExternalDropSeq(old.dropSeq)}
	r.syncDragOverFlag(old.targetID)
	r.invokeExternalDragLeaveSync(old)
}

func (r *inputRouter) enqueueExternalDragLeave(old externalDragState, livePref bool) bool {
	if r == nil || r.win == nil || r.win.pipeline == nil || !old.targetID.Valid() {
		return false
	}
	if _, hasPre := r.lookupPreFrameSnapshot(old.targetID); hasPre || r.win.pipeline.producingFrame {
		livePref = false
	}
	snap := r.resolveFrozenForRetire(r.tree(), old.targetID, r.eventNow())
	if snap.onExtDragOver == nil {
		return false
	}
	w := r.win
	w.pipeline.enqueuePostEvent(func() {
		if w.closed {
			return
		}
		w.input.deliverDeferredExternalLeave(snap, old, livePref)
	})
	return true
}

func (r *inputRouter) deliverDeferredExternalLeave(snap frozenInteractNode, old externalDragState, livePref bool) {
	if r == nil || r.win == nil || r.win.closed {
		return
	}
	if livePref {
		t := r.tree()
		if t != nil {
			if n := t.arena.resolve(old.targetID); nodeEligibleForExternalDrop(t, n) {
				if spec := nodeExternalDnDSpec(n); spec != nil && spec.onDragOver != nil {
					ev := r.buildExternalDropEventForNode(t, n, old.targetID, old.formats, old.allowed, DropNone, old.lastPos, true)
					_ = r.invokeExternalDragOverGuarded(n, spec.onDragOver, ev)
					return
				}
			}
		}
	}
	if snap.onExtDragOver == nil || snap.offlineCx == nil {
		return
	}
	ev := r.buildFrozenExternalLeaveEvent(snap, old)
	if rec := callRecover(func() {
		_ = snap.onExtDragOver(snap.offlineCx, ev)
	}); rec != nil && r.win.app != nil {
		r.win.app.recordAppError(fmt.Errorf("core: deferred OnExternalDragOver(Leave) panicked: %v", rec))
	}
}

// retireExternalDragNoWake performs pure state retirement for inbound external
// drag without synchronously invoking user callbacks. When deliveryNotify is
// requested, any final Leave: true callback is enqueued to postEvents via
// frozen pre-frame snapshots. dropSeq monotonically advances and never resets to 0.
func (r *inputRouter) retireExternalDragNoWake(delivery retirementDelivery, livePref bool) bool {
	if r == nil || !r.extDrag.active {
		return false
	}
	old := r.extDrag
	r.extDrag = externalDragState{dropSeq: nextExternalDropSeq(old.dropSeq)}
	needWake := r.syncDragOverFlag(old.targetID)
	if delivery == deliveryNotify && old.targetID.Valid() {
		if r.enqueueExternalDragLeave(old, livePref) {
			needWake = true
		}
	}
	return needWake
}

func (r *inputRouter) retireExternalDrag(delivery retirementDelivery) {
	needWake := r.retireExternalDragNoWake(delivery, true)
	r.wakeIfNeeded(needWake)
}

// retireExternalDragOnCommit reconciles active external drag hover after a
// frame commit across 4 states (dead/ineligible, accept shrink to empty,
// accept shrink/expansion & Copy-only invalidation, onDragOver change) without
// ever synchronously invoking user callbacks during producingFrame.
func (r *inputRouter) retireExternalDragOnCommit(t *treeStore, _ time.Time) bool {
	if !r.extDrag.active {
		return false
	}
	n := t.arena.resolve(r.extDrag.targetID)
	if !nodeEligibleForExternalDrop(t, n) || !nodeHasExternalDrop(n) {
		return r.retireExternalDragNoWake(deliveryNotify, false)
	}
	spec := n.cold.interact.extDnd
	newMatched := r.extDrag.formats & spec.accept
	if newMatched == 0 {
		return r.retireExternalDragNoWake(deliveryNotify, false)
	}
	newEffAllowed := constrainAllowedForFiles(r.extDrag.allowed, newMatched&DataFormatFiles != 0)
	if newEffAllowed == DropNone {
		return r.retireExternalDragNoWake(deliveryNotify, false)
	}
	old := r.extDrag
	preSnap, hadSnap := r.lookupPreFrameSnapshot(old.targetID)
	removedDragOver := spec.onDragOver == nil && hadSnap && preSnap.onExtDragOver != nil
	if newMatched != r.extDrag.matchedFormats {
		r.extDrag.matchedFormats = newMatched
		if spec.onDragOver == nil {
			r.extDrag.negotiatedOp = defaultExternalDropOp(newEffAllowed)
		} else {
			r.extDrag.negotiatedOp = constrainExternalDropOp(r.extDrag.negotiatedOp, newEffAllowed)
		}
	} else if removedDragOver {
		r.extDrag.negotiatedOp = defaultExternalDropOp(newEffAllowed)
	}
	needWake := r.syncDragOverFlag(r.extDrag.targetID)
	if removedDragOver && r.enqueueExternalDragLeave(old, false) {
		needWake = true
	}
	return needWake
}

func (r *inputRouter) abortAllInAppDrags() {
	r.resetEditableInteraction()
	r.clearActiveReadOnlySelectionCapture()
	r.cancelActiveScrollbarDrag(r.tree())
	r.extOutPending = externalDragOutPending{}
	for i := range r.pointers {
		clearSessionPendingReadOnlyLinkForButton(&r.pointers[i], PointerButtonNone)
		if r.pointers[i].drag.state != dragIdle {
			r.abortExistingDrag(&r.pointers[i])
		}
	}
}

func (r *inputRouter) isExternalDragHoverStillLive(seq uint64, targetID NodeID, formats DataFormat, allowed DropOperation) bool {
	if r.externalDragDispatchAborted() || !r.win.isLiveVisibleForExternalDrag() {
		return false
	}
	if !r.extDrag.active || r.extDrag.dropSeq != seq || r.extDrag.targetID != targetID {
		return false
	}
	t := r.tree()
	n := t.arena.resolve(targetID)
	return nodeEligibleForExternalDrop(t, n) && nodeMatchesExternalDrop(n, formats, allowed)
}

func callRecoverCloseFileToken(a *App, tok *inboundOwnership[[]FileHandle]) {
	if tok == nil {
		return
	}
	if rec := callRecover(func() {
		tok.releaseWith(closeFilesIgnoredErr)
	}); rec != nil && a != nil {
		a.recordAppError(fmt.Errorf("core: external drop file close panicked: %v", rec))
	}
}

func callRecoverCloseDataPackageToken(a *App, tok *inboundOwnership[DataPackage]) {
	if tok == nil {
		return
	}
	if rec := callRecover(func() {
		tok.releaseWith(closeDataPackageIgnoredErr)
	}); rec != nil && a != nil {
		a.recordAppError(fmt.Errorf("core: external drop package close panicked: %v", rec))
	}
}

func streamTokenHasNonNilFiles(tok *inboundOwnership[[]FileHandle]) bool {
	if tok == nil {
		return false
	}
	raw, ok := tok.peekCopy(cloneFileSliceShallow)
	return ok && len(raw) > 0
}

func validateStreamTokenPaths(a *App, tok *inboundOwnership[[]FileHandle]) ([]string, bool) {
	if tok == nil {
		return nil, true
	}
	raw, _ := tok.peekCopy(cloneFileSliceShallow)
	out := make([]string, len(raw))
	valid := true
	if rec := callRecover(func() {
		for i, h := range raw {
			p := h.Path()
			if p == "" {
				continue
			}
			if strings.IndexByte(p, 0) >= 0 {
				valid = false
				return
			}
			out[i] = filepath.Clean(p)
		}
	}); rec != nil {
		if a != nil {
			a.recordAppError(fmt.Errorf("core: external drop file Path panicked: %v", rec))
		}
		return nil, false
	}
	if !valid {
		return nil, false
	}
	return out, true
}

func buildDropPathHandles(paths []string) ([]FileHandle, []string, bool) {
	if len(paths) == 0 {
		return nil, nil, true
	}
	out := make([]FileHandle, 0, len(paths))
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		clean, ok := validateInboundFilePath(raw, false)
		if !ok {
			closeFilesIgnoredErr(out)
			return nil, nil, false
		}
		out = append(out, LocalFile(clean))
		cleaned = append(cleaned, clean)
	}
	return out, cleaned, true
}

func decodeDropImage(filtered platform.ClipboardData) image.Image {
	if len(filtered.ImageBytes) > 0 {
		if img, err := decodeClipboardImage(filtered.ImageBytes, filtered.ImageType); err == nil {
			return img
		}
		return nil
	}
	if filtered.Image == nil {
		return nil
	}
	var rawImg image.Image
	if rec := callRecover(func() {
		rawImg = filtered.Image.Image()
	}); rec != nil || rawImg == nil {
		return nil
	}
	if img, err := validateAndClonePackageImage(rawImg); err == nil {
		return img
	}
	return nil
}

func buildDropBasePackage(filtered platform.ClipboardData, accept DataFormat) DataPackage {
	var pkg DataPackage
	pkg.Sensitive = filtered.Sensitive
	if accept&DataFormatText != 0 && (filtered.HasText || filtered.Text != "") {
		pkg.Text = filtered.Text
		pkg.hasText = true
	}
	if accept&DataFormatHTML != 0 {
		pkg.HTML = filtered.HTML
	}
	if accept&DataFormatURLs != 0 && len(filtered.URLs) > 0 {
		pkg.URLs = slices.Clone(filtered.URLs)
	}
	if accept&DataFormatCustom != 0 && len(filtered.Custom) > 0 {
		pkg.Custom = cloneNonEmptyCustomMap(filtered.Custom)
	}
	if accept&DataFormatImage != 0 {
		pkg.Image = decodeDropImage(filtered)
	}
	return pkg
}

// consumeAndPartitionDropFiles atomically consumes streamTr (making the caller's
// streamTr defer a guaranteed no-op), merges pathHandles, partitions by accept
// with cleaned-path deduplication, immediately closes pruned handles under
// panic isolation, and returns the sole active DataPackage ownership token.
func consumeAndPartitionDropFiles(
	a *App,
	streamTr *inboundOwnership[[]FileHandle],
	streamClean []string,
	basePkg DataPackage,
	pathHandles []FileHandle,
	pathClean []string,
	accept DataFormat,
) *inboundOwnership[DataPackage] {
	var streamHandles []FileHandle
	if streamTr != nil {
		streamHandles, _ = streamTr.consumeActive()
	}
	var cachedClean []string
	if len(streamHandles) > 0 || len(pathHandles) > 0 {
		merged := make([]FileHandle, 0, len(streamHandles)+len(pathHandles))
		merged = append(merged, streamHandles...)
		merged = append(merged, pathHandles...)
		basePkg.Files = merged
		if accept&DataFormatFiles != 0 {
			cachedClean = make([]string, 0, len(merged))
			cachedClean = append(cachedClean, streamClean...)
			cachedClean = append(cachedClean, pathClean...)
		}
	}
	rawTok := newInboundOwnership(basePkg)
	var seenPaths map[string]struct{}
	idx := 0
	keepFile := func(_ FileHandle) bool {
		clean := cachedClean[idx]
		idx++
		if clean == "" {
			return true
		}
		if seenPaths == nil {
			seenPaths = make(map[string]struct{}, len(basePkg.Files))
		}
		if _, dup := seenPaths[clean]; dup {
			return false
		}
		seenPaths[clean] = struct{}{}
		return true
	}
	delivered, pruned, _ := partitionDataPackage(rawTok, accept, keepFile)
	if len(pruned) > 0 {
		if rec := callRecover(func() {
			closeFilesIgnoredErr(pruned)
		}); rec != nil && a != nil {
			a.recordAppError(fmt.Errorf("core: external drop pruned file close panicked: %v", rec))
		}
	}
	return delivered
}

// invokeExternalDropGuarded runs onDrop at the platform protocol boundary.
// Returning true commits user ownership on pkgTr and reports finalOp.
// Returning false or panicking closes pkgTr under panic isolation, reports any
// panic via App.OnError, and deterministically returns DropNone.
func (r *inputRouter) invokeExternalDropGuarded(
	n *RenderNode,
	onDrop func(*Cx, ExternalDropEvent) bool,
	pkgTr *inboundOwnership[DataPackage],
	finalOp DropOperation,
	ev ExternalDropEvent,
) DropOperation {
	t := r.tree()
	if t == nil || n == nil || onDrop == nil {
		return DropNone
	}
	var accepted bool
	cbPanic := callRecover(func() {
		cx, depth := r.pushEventCx(t, n, r.eventNow())
		defer r.popEventCx(depth)
		accepted = onDrop(cx, ev)
	})
	if cbPanic == nil && accepted {
		pkgTr.commitUserOwned()
		return finalOp
	}
	closePanic := callRecover(func() {
		pkgTr.releaseWith(closeDataPackageIgnoredErr)
	})
	if cbPanic != nil && r.win != nil && r.win.app != nil {
		r.win.app.recordAppError(fmt.Errorf("core: OnExternalDrop panicked: %v", cbPanic))
	}
	if closePanic != nil && r.win != nil && r.win.app != nil {
		r.win.app.recordAppError(fmt.Errorf("core: OnExternalDrop handle close panicked: %v", closePanic))
	}
	return DropNone
}

// deliverExternalDrag is the single core entry point for OS external drag-and-drop
// events (Move, Leave, Drop).
func (w *Window) deliverExternalDrag(ev platform.ExternalDragEvent) platform.DragOperation {
	if w == nil || w.app == nil {
		if len(ev.FileHandles) > 0 {
			_ = callRecover(func() { closeFilesIgnoredErr(adaptFileHandles(ev.FileHandles)) })
		}
		return platform.DragNone
	}
	var streamTr *inboundOwnership[[]FileHandle]
	if len(ev.FileHandles) > 0 {
		streamTr = newInboundOwnership(dedupFileHandles(adaptFileHandles(ev.FileHandles)))
		defer callRecoverCloseFileToken(w.app, streamTr)
	}
	r := &w.input

	if ev.Kind == platform.ExternalDragLeave {
		r.retireExternalDrag(w.externalDragRetireDelivery())
		if !w.isEngineBusyForSideEffects() && w.app.effectivePhase() == phaseIdle {
			w.flushPostEventsIfSafe()
			w.app.flushDirtyCursors()
		} else {
			r.wakeIfNeeded(true)
		}
		return platform.DragNone
	}

	if w.isEngineBusyForSideEffects() || !w.isLiveVisibleForExternalDrag() {
		if ev.Kind == platform.ExternalDragDrop {
			r.retireExternalDrag(w.externalDragRetireDelivery())
		} else if !w.isLiveVisibleForExternalDrag() {
			r.retireExternalDrag(w.externalDragRetireDelivery())
		}
		return platform.DragNone
	}

	if ev.Kind == platform.ExternalDragDrop {
		return w.deliverExternalDrop(ev, streamTr)
	}
	return w.deliverExternalMove(ev)
}

func (w *Window) beginExternalDragDispatch() bool {
	if !w.prepareLogicalFlush(pendingInput{kind: inputKindNone}, false) {
		return false
	}
	if w.pipeline.lifecycle.hasPostEvents() {
		w.flushPostEventsIfSafe()
		if w.isEngineBusyForSideEffects() || !w.isLiveVisibleForExternalDrag() {
			return false
		}
		if !w.prepareLogicalFlush(pendingInput{kind: inputKindNone}, false) {
			return false
		}
		w.flushPostEventsIfSafe()
	}
	if w.isEngineBusyForSideEffects() || !w.isLiveVisibleForExternalDrag() {
		return false
	}
	r := &w.input
	r.enterInputDispatch(0, PointerMouse, PointerMove, PointerButtonNone)
	r.abortAllInAppDrags()
	return true
}

func (w *Window) abortExternalDragDispatch() {
	r := &w.input
	r.retireExternalDrag(w.externalDragRetireDelivery())
	if !w.isEngineBusyForSideEffects() && w.app.effectivePhase() == phaseIdle {
		w.flushPostEventsIfSafe()
		w.app.flushDirtyCursors()
	}
}

func (w *Window) deliverExternalMove(ev platform.ExternalDragEvent) platform.DragOperation {
	if !w.beginExternalDragDispatch() {
		w.abortExternalDragDispatch()
		return platform.DragNone
	}
	completed := false
	defer func() { w.finishInputDispatch(completed) }()
	r := &w.input
	pos := Point{X: ev.X, Y: ev.Y}
	formats := DataFormat(ev.Formats)
	allowed := resolveExternalMoveAllowed(ev)
	target := findExternalDropTarget(r.tree(), pos, formats, allowed)
	if target == nil {
		r.leaveCurrentExternalDragTargetSync()
		completed = true
		return platform.DragNone
	}
	targetID := target.id
	if r.extDrag.active && r.extDrag.targetID != targetID {
		r.leaveCurrentExternalDragTargetSync()
		if r.externalDragDispatchAborted() || !w.isLiveVisibleForExternalDrag() {
			completed = true
			return platform.DragNone
		}
		target = r.tree().arena.resolve(targetID)
		if !nodeEligibleForExternalDrop(r.tree(), target) || !nodeMatchesExternalDrop(target, formats, allowed) {
			completed = true
			return platform.DragNone
		}
	}
	matched := formats & target.cold.interact.extDnd.accept
	effAllowed := constrainAllowedForFiles(allowed, matched&DataFormatFiles != 0)

	if !r.extDrag.active || r.extDrag.targetID != targetID {
		r.extDrag = externalDragState{
			active:         true,
			targetID:       targetID,
			lastPos:        pos,
			formats:        formats,
			allowed:        allowed,
			matchedFormats: matched,
			negotiatedOp:   DropNone,
			dropSeq:        nextExternalDropSeq(r.extDrag.dropSeq),
		}
	} else {
		r.extDrag.lastPos = pos
		r.extDrag.formats = formats
		r.extDrag.allowed = allowed
		r.extDrag.matchedFormats = matched
	}
	seq := r.extDrag.dropSeq

	var proposedOp DropOperation
	if onDragOver := target.cold.interact.extDnd.onDragOver; onDragOver != nil {
		overEv := r.buildExternalDropEventForNode(r.tree(), target, targetID, formats, allowed, DropNone, pos, false)
		rawOp := r.invokeExternalDragOverGuarded(target, onDragOver, overEv)
		if !r.isExternalDragHoverStillLive(seq, targetID, formats, allowed) {
			if r.extDrag.active && r.extDrag.dropSeq == seq {
				r.retireExternalDrag(w.externalDragRetireDelivery())
			}
			completed = true
			return platform.DragNone
		}
		proposedOp = constrainExternalDropOp(rawOp, effAllowed)
	} else {
		proposedOp = defaultExternalDropOp(effAllowed)
	}

	r.extDrag.negotiatedOp = proposedOp
	r.syncDragOverFlag(targetID)
	completed = true
	return platform.DragOperation(proposedOp)
}

func (w *Window) deliverExternalDrop(
	ev platform.ExternalDragEvent,
	streamTr *inboundOwnership[[]FileHandle],
) platform.DragOperation {
	r := &w.input
	if !w.beginExternalDragDispatch() {
		w.abortExternalDragDispatch()
		return platform.DragNone
	}
	completed := false
	defer func() { w.finishInputDispatch(completed) }()
	dropRetired := false
	defer func() {
		if !dropRetired {
			r.retireExternalDrag(w.externalDragRetireDelivery())
		}
	}()

	pos := Point{X: ev.X, Y: ev.Y}
	actualFormats := DataFormat(platform.ClipboardDataFormats(ev.Data))
	if streamTokenHasNonNilFiles(streamTr) {
		actualFormats |= DataFormatFiles
	}
	allowed := resolveExternalDropAllowed(ev, r.extDrag)
	matchAllowed := allowed
	if ev.ConfirmedOp != platform.DragNone {
		matchAllowed &= DropOperation(ev.ConfirmedOp)
	}
	target := findExternalDropTarget(r.tree(), pos, actualFormats, matchAllowed)
	if target == nil {
		completed = true
		return platform.DragNone
	}
	targetID := target.id
	if r.extDrag.active && r.extDrag.targetID != targetID {
		r.leaveCurrentExternalDragTargetSync()
		if r.externalDragDispatchAborted() || !w.isLiveVisibleForExternalDrag() {
			completed = true
			return platform.DragNone
		}
		target = r.tree().arena.resolve(targetID)
		if !nodeEligibleForExternalDrop(r.tree(), target) || !nodeMatchesExternalDrop(target, actualFormats, matchAllowed) {
			completed = true
			return platform.DragNone
		}
	}

	seqBefore := r.extDrag.dropSeq
	accept := target.cold.interact.extDnd.accept
	if err := platform.ValidateReadableClipboardDataForFormats(ev.Data, platform.ClipboardFormat(accept)); err != nil {
		completed = true
		return platform.DragNone
	}
	filtered := platform.FilterClipboardData(ev.Data, platform.ClipboardFormat(accept))
	basePkg := buildDropBasePackage(filtered, accept)

	var pathHandles []FileHandle
	var pathClean []string
	var streamClean []string
	pathHandlesHandedOff := false
	defer func() {
		if !pathHandlesHandedOff && len(pathHandles) > 0 {
			_ = callRecover(func() { closeFilesIgnoredErr(pathHandles) })
		}
	}()
	if accept&DataFormatFiles != 0 {
		var pathOK bool
		pathHandles, pathClean, pathOK = buildDropPathHandles(filtered.Files)
		if !pathOK {
			completed = true
			return platform.DragNone
		}
		var streamOK bool
		streamClean, streamOK = validateStreamTokenPaths(w.app, streamTr)
		if !streamOK {
			completed = true
			return platform.DragNone
		}
	}
	if r.externalDragDispatchAborted() || !w.isLiveVisibleForExternalDrag() || r.extDrag.dropSeq != seqBefore {
		completed = true
		return platform.DragNone
	}

	pathHandlesHandedOff = true
	pkgTr := consumeAndPartitionDropFiles(w.app, streamTr, streamClean, basePkg, pathHandles, pathClean, accept)
	defer callRecoverCloseDataPackageToken(w.app, pkgTr)

	pkg, pkgOK := pkgTr.peekCopy(cloneDataPackageShell)
	if !pkgOK || pkg.IsEmpty() {
		completed = true
		return platform.DragNone
	}
	effAllowed := constrainAllowedForFiles(matchAllowed, len(pkg.Files) > 0)
	var finalOp DropOperation
	if r.extDrag.active && r.extDrag.targetID == targetID {
		finalOp = constrainExternalDropOp(r.extDrag.negotiatedOp, effAllowed)
	} else {
		finalOp = defaultExternalDropOp(effAllowed)
	}
	if finalOp == DropNone {
		completed = true
		return platform.DragNone
	}

	// Emit current target's final Leave: true and re-verify target liveness before onDrop.
	dropRetired = true
	r.leaveCurrentExternalDragTargetSync()
	if r.externalDragDispatchAborted() || !w.isLiveVisibleForExternalDrag() {
		completed = true
		return platform.DragNone
	}
	liveTarget := r.tree().arena.resolve(targetID)
	if !nodeEligibleForExternalDrop(r.tree(), liveTarget) || !nodeHasExternalDrop(liveTarget) {
		completed = true
		return platform.DragNone
	}

	dropEv := r.buildExternalDropEventForNode(r.tree(), liveTarget, targetID, pkg.Formats(), allowed, finalOp, pos, false)
	dropEv.Data = pkg
	chosen := r.invokeExternalDropGuarded(liveTarget, liveTarget.cold.interact.extDnd.onDrop, pkgTr, finalOp, dropEv)
	completed = true
	return platform.DragOperation(chosen)
}

// --- Headless ExternalDnDBridge inbound methods ---

func (hc *headlessCore) isExternalDnDClosed() bool {
	return hc == nil || hc.isClosed() || hc.win == nil || hc.win.closed
}

func (hc *headlessCore) DragExternalAt(x, y float32, formats uint16, allowed uint8, hasAllowed bool) uint8 {
	if hc.isExternalDnDClosed() {
		return uint8(DropNone)
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.DragExternalAt")
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:       platform.ExternalDragMove,
		X:          x,
		Y:          y,
		Formats:    platform.ClipboardFormat(formats),
		Allowed:    platform.DragOperation(allowed),
		AllowedSet: hasAllowed,
	})
	return uint8(op)
}

func (hc *headlessCore) LeaveExternalDrag() {
	if hc.isExternalDnDClosed() {
		return
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.LeaveExternalDrag")
	hc.win.deliverExternalDrag(platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
}

func encodeHeadlessDropPNG(img DataPackage) ([]byte, string) {
	if img.Image == nil {
		return nil, ""
	}
	cloned, err := validateAndClonePackageImage(img.Image)
	if err != nil {
		return []byte("invalid-png"), "image/png"
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, cloned)
	return buf.Bytes(), "image/png"
}

func (hc *headlessCore) DropExternalAt(x, y float32, pkg any, allowed uint8, hasAllowed bool) uint8 {
	dp, _ := pkg.(DataPackage)
	handedOff := false
	defer func() {
		if !handedOff {
			closeFilesIgnoredErr(dp.Files)
		}
	}()
	if hc.isExternalDnDClosed() {
		return uint8(DropNone)
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.DropExternalAt")
	imgBytes, imgType := encodeHeadlessDropPNG(dp)
	cd := platform.ClipboardData{
		Text:       dp.Text,
		HasText:    dp.hasText || dp.Text != "",
		HTML:       dp.HTML,
		ImageBytes: imgBytes,
		ImageType:  imgType,
		URLs:       slices.Clone(dp.URLs),
		Custom:     platform.CloneCustomMap(dp.Custom),
		Sensitive:  dp.Sensitive,
	}
	var platFiles []platform.FileHandle
	if len(dp.Files) > 0 {
		platFiles = make([]platform.FileHandle, len(dp.Files))
		for i, h := range dp.Files {
			platFiles[i] = h
		}
	}
	formats := platform.ClipboardDataFormats(cd)
	if hasNonNilFile(dp.Files) {
		formats |= platform.ClipboardFiles
	}
	handedOff = true
	op := hc.win.deliverExternalDrag(platform.ExternalDragEvent{
		Kind:        platform.ExternalDragDrop,
		X:           x,
		Y:           y,
		Formats:     formats,
		Allowed:     platform.DragOperation(allowed),
		AllowedSet:  hasAllowed,
		Data:        cd,
		FileHandles: platFiles,
	})
	return uint8(op)
}
