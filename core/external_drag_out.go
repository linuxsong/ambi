package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	errConflictDragAndExternalDrag = errors.New("core: OnDrag and ExternalDraggable cannot be combined on the same node")
	errDuplicateExternalDragDone   = errors.New("core: duplicate external drag done callback")
)

type extOutState uint8

const (
	extOutRunning extOutState = iota
	extOutCanceling
	extOutEnded
)

type externalDragOutPending struct {
	active     bool
	targetID   NodeID
	pointerID  PointerID
	typ        PointerType
	button     PointerButton
	sessionGen uint64
	startPos   Point
}

type externalDragOutSession struct {
	sourceWin    *Window
	sourceNodeID NodeID
	sourceDead   bool
	opCtx        context.Context
	cancelOp     context.CancelFunc
	ownedFiles   []FileHandle
	pendingImg   *clipboardImage
	onEnd        func(cx *Cx, chosen DropOperation)
	state        extOutState
	cbDone       atomic.Bool
}

func nodeHasExternalDragProvider(n *RenderNode) bool {
	spec := nodeExternalDnDSpec(n)
	return spec != nil && spec.dragProvider != nil
}

func isEligibleExternalDragSource(t *treeStore, n *RenderNode) bool {
	return nodeEligibleForPointer(t, n) && nodeHasExternalDragProvider(n) && !nodeHasDragHandler(n)
}

func (r *inputRouter) extDragApp() *App {
	if r == nil || r.win == nil {
		return nil
	}
	return r.win.app
}

func (r *inputRouter) invokeExternalDragProvider(
	t *treeStore,
	n *RenderNode,
	now time.Time,
	provider func(*Cx) (DataPackage, DropOperation),
) (DataPackage, DropOperation) {
	cx, depth := r.pushEventCx(t, n, now)
	defer r.popEventCx(depth)
	return provider(cx)
}

func (a *App) hasActiveExternalDragOut() bool {
	if a == nil {
		return false
	}
	if a.extDragOutStarting {
		return true
	}
	for _, s := range a.extDragOuts {
		if s != nil && s.state != extOutEnded {
			return true
		}
	}
	return false
}

func (a *App) removeExternalDragOut(target *externalDragOutSession) {
	if a == nil || target == nil {
		return
	}
	if idx := slices.Index(a.extDragOuts, target); idx >= 0 {
		a.extDragOuts = slices.Delete(a.extDragOuts, idx, idx+1)
	}
}

func (r *inputRouter) hasActiveExternalDragOutForWindow() bool {
	a := r.extDragApp()
	if a == nil {
		return false
	}
	for _, s := range a.extDragOuts {
		if s != nil && s.state == extOutRunning && !s.sourceDead && s.sourceWin == r.win {
			return true
		}
	}
	return false
}

func (r *inputRouter) isExternalDragOutFlagTarget(id NodeID) bool {
	a := r.extDragApp()
	if !id.Valid() || a == nil {
		return false
	}
	t := r.tree()
	if t == nil {
		return false
	}
	n := t.arena.resolve(id)
	if !isEligibleExternalDragSource(t, n) {
		return false
	}
	for _, s := range a.extDragOuts {
		if s != nil && s.state == extOutRunning && !s.sourceDead && s.sourceWin == r.win && s.sourceNodeID == id {
			return true
		}
	}
	return false
}

// armInnermostDragSource walks chain inner-to-outer in a single pass and arms
// either the innermost OnDrag target or the innermost ExternalDraggable source
// (first-pending-wins, blocking ancestor bubbling and Ctrl+Primary context-menu clicks).
func (r *inputRouter) armInnermostDragSource(sess *pointerSession, chain []NodeID, ev PointerEvent) {
	t := r.tree()
	if t == nil || sess == nil {
		return
	}
	for _, id := range slices.Backward(chain) {
		n := t.arena.resolve(id)
		if !nodeEligibleForPointer(t, n) {
			continue
		}
		if nodeHasDragHandler(n) {
			r.initPendingDragForTarget(sess, n.id, ev.Position)
			return
		}
		if nodeHasExternalDragProvider(n) {
			if !r.isContextMenuTrigger(ev) && !r.extOutPending.active {
				r.extOutPending = externalDragOutPending{
					active:     true,
					targetID:   n.id,
					pointerID:  ev.PointerID,
					typ:        ev.Type,
					button:     ev.Button,
					sessionGen: sess.gen,
					startPos:   ev.Position,
				}
			}
			return
		}
	}
}

func (r *inputRouter) clearExternalDragOutPendingForButton(id PointerID, typ PointerType, btn PointerButton) {
	if !r.extOutPending.active {
		return
	}
	if r.extOutPending.pointerID != id || r.extOutPending.typ != typ {
		return
	}
	if btn == PointerButtonNone || r.extOutPending.button == btn {
		r.extOutPending = externalDragOutPending{}
	}
}

func (r *inputRouter) advanceExternalDragOutOnMove(ev PointerEvent, pointerHandled bool) {
	if !r.extOutPending.active || r.dispatchRevoked() || r.extDragApp() == nil {
		return
	}
	if ev.PointerID != r.extOutPending.pointerID || ev.Type != r.extOutPending.typ {
		return
	}
	sessIdx := r.findSessionIdx(ev.PointerID, ev.Type)
	if sessIdx < 0 {
		r.extOutPending = externalDragOutPending{}
		return
	}
	ps := &r.pointers[sessIdx]
	if ps.gen != r.extOutPending.sessionGen || !ps.downButtons.Has(r.extOutPending.button) {
		r.extOutPending = externalDragOutPending{}
		return
	}
	if ps.drag.state != dragIdle || pointerHandled || ps.capture.targetID.Valid() {
		return
	}
	if distSq(r.extOutPending.startPos, ev.Position) < defaultDragThresholdSq {
		return
	}
	pending := r.extOutPending
	r.extOutPending = externalDragOutPending{}
	r.startExternalDragOutFromNode(pending.targetID, pending.pointerID, pending.typ, pending.sessionGen, pending.button)
}

func (r *inputRouter) clearExternalDragOutPressSlot(pointerID PointerID, typ PointerType, sessionGen uint64, button PointerButton) {
	if sessIdx := r.findSessionIdx(pointerID, typ); sessIdx >= 0 {
		ps := &r.pointers[sessIdx]
		if btnIdx, valid := buttonIndex(button); valid && ps.gen == sessionGen {
			press := &ps.presses[btnIdx]
			oldPressTarget := press.targetID
			press.active = false
			press.targetID = 0
			press.startPos = Point{}
			press.clicks = 0
			press.clickEligible = false
			if oldPressTarget.Valid() {
				r.syncInteractionFlags(oldPressTarget)
			}
		}
	}
}

func buildPlatformClipboardDataFromPrepared(a *App, prep preparedDataPackage) (platform.ClipboardData, *clipboardImage, error) {
	paths, _, err := extractPlatformFilePaths(prep.files)
	if err != nil {
		return platform.ClipboardData{}, nil, err
	}
	var pendingImg *clipboardImage
	if prep.image != nil {
		pendingImg = encodeClipboardImage(a, prep.image)
	}
	cd := platform.ClipboardData{
		Text:      prep.text,
		HasText:   prep.hasText,
		HTML:      prep.html,
		Image:     pendingImg,
		URLs:      prep.urls,
		Files:     paths,
		Custom:    prep.custom,
		Sensitive: prep.sensitive,
	}
	return cd, pendingImg, nil
}

func (r *inputRouter) isExternalDragOutStartLive(srcID NodeID) bool {
	w := r.win
	a := w.app
	if !a.canAcceptWindow() || !w.canAcceptPointerOrWheelInput() || r.dispatchRevoked() {
		return false
	}
	t := r.tree()
	return t != nil && isEligibleExternalDragSource(t, t.arena.resolve(srcID))
}

func (r *inputRouter) startExternalDragOutFromNode(srcID NodeID, pointerID PointerID, typ PointerType, sessionGen uint64, button PointerButton) {
	w := r.win
	a := w.app
	t := r.tree()
	n := t.arena.resolve(srcID)
	if !isEligibleExternalDragSource(t, n) {
		return
	}
	if a.hasActiveExternalDragOut() {
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return
	}
	dragSrc, ok := plat.(platform.ExternalDragSource)
	if !ok {
		return
	}

	spec := n.cold.interact.extDnd
	provider := spec.dragProvider
	onEnd := spec.dragOnEnd

	a.extDragOutStarting = true
	defer func() { a.extDragOutStarting = false }()

	pkg, allowed := r.invokeExternalDragProvider(t, n, r.eventNow(), provider)

	ownedFiles := dedupFileHandles(pkg.Files)
	filesHandedOff := false
	defer func() {
		if !filesHandedOff {
			closeFilesIgnoredErr(ownedFiles)
		}
	}()

	if !r.isExternalDragOutStartLive(srcID) {
		return
	}
	allowed &= allDropOperations
	if allowed == DropNone || pkg.IsEmpty() {
		return
	}
	prep, err := prepareDataPackage(pkg)
	if !r.isExternalDragOutStartLive(srcID) {
		return
	}
	if err != nil {
		w.reportWindowError(err)
		return
	}
	platData, pendingImg, err := buildPlatformClipboardDataFromPrepared(a, prep)
	if err != nil {
		w.reportWindowError(err)
		return
	}

	opCtx, cancelOp := context.WithCancel(context.Background())
	sess := &externalDragOutSession{
		sourceWin:    w,
		sourceNodeID: srcID,
		opCtx:        opCtx,
		cancelOp:     cancelOp,
		ownedFiles:   ownedFiles,
		pendingImg:   pendingImg,
		onEnd:        onEnd,
		state:        extOutRunning,
	}
	r.clearExternalDragOutPressSlot(pointerID, typ, sessionGen, button)
	a.extDragOuts = append(a.extDragOuts, sess)
	filesHandedOff = true
	r.syncInteractionFlags(srcID)

	// Transactional rollback guard: if StartExternalDrag fails or panics,
	// unregister only sess, clear flagHasDragging, cancel opCtx, and release
	// pendingImg and ownedFiles without calling onEnd.
	committed := false
	defer func() {
		if committed {
			return
		}
		sess.state = extOutEnded
		sess.cbDone.Store(true)
		a.removeExternalDragOut(sess)
		_ = callRecover(func() { r.syncInteractionFlags(srcID) })
		_ = callRecover(sess.cancelOp)
		_ = callRecover(func() { a.cancelClipboardImageOnUI(sess.pendingImg) })
		_ = callRecover(func() { closeFilesIgnoredErr(sess.ownedFiles) })
		sess.pendingImg = nil
		sess.ownedFiles = nil
		sess.onEnd = nil
	}()

	platNow, platPermit := a.acquirePlatformOutbound()
	pw, winPermit := w.acquireWindowOutbound()
	if platPermit != outboundNative || winPermit == outboundAborted || platNow != plat {
		return
	}
	startErr := dragSrc.StartExternalDrag(
		sess.opCtx,
		pw,
		platData,
		platform.DragOperation(allowed),
		func(chosen platform.DragOperation) {
			a.onExternalDragOutDone(sess, DropOperation(chosen)&allDropOperations)
		},
	)
	if !ffiOutboundAllowed() {
		return
	}
	if startErr != nil {
		w.reportWindowError(startErr)
		return
	}
	committed = true
}

func (a *App) onExternalDragOutDone(sess *externalDragOutSession, chosen DropOperation) {
	if a == nil || sess == nil {
		return
	}
	if !sess.cbDone.CompareAndSwap(false, true) {
		a.postExternal(func() {
			a.recordAppError(errDuplicateExternalDragDone)
		})
		if sess.sourceWin != nil && !sess.sourceWin.async.closedAtomic.Load() {
			sess.sourceWin.wakeOnNeedsFrame()
		}
		return
	}
	a.postExternal(func() {
		a.onExternalDragOutDoneOnUI(sess, chosen)
	})
	if sess.sourceWin != nil && !sess.sourceWin.async.closedAtomic.Load() {
		sess.sourceWin.wakeOnNeedsFrame()
	}
}

func (a *App) onExternalDragOutDoneOnUI(sess *externalDragOutSession, chosen DropOperation) {
	if a == nil || sess == nil || sess.state == extOutEnded {
		return
	}
	prevState := sess.state
	sourceDead := sess.sourceDead
	win := sess.sourceWin
	srcID := sess.sourceNodeID
	ownedFiles := sess.ownedFiles
	pendingImg := sess.pendingImg
	onEnd := sess.onEnd

	sess.state = extOutEnded
	sess.ownedFiles = nil
	sess.pendingImg = nil
	sess.onEnd = nil
	a.removeExternalDragOut(sess)
	if sess.cancelOp != nil {
		sess.cancelOp()
	}
	a.cancelClipboardImageOnUI(pendingImg)
	var wakePanic any
	if win != nil && !win.closed {
		wakePanic = callRecover(func() {
			win.input.syncInteractionFlags(srcID)
			win.wakeOnNeedsFrame()
		})
	}

	closePanic := callRecover(func() {
		closeFilesIgnoredErr(ownedFiles)
	})
	var endPanic any
	if a.canAcceptWindow() && a.admitUserCallback() && prevState == extOutRunning && !sourceDead && onEnd != nil && win != nil && !win.closed {
		if t := win.input.tree(); t != nil {
			if n := t.arena.resolve(srcID); n != nil && n.flags&flagDead == 0 {
				endPanic = callRecover(func() {
					cx, depth := win.input.pushEventCx(t, n, win.currentNow())
					defer win.input.popEventCx(depth)
					onEnd(cx, chosen)
				})
			}
		}
	}
	if finalPanic := mergePanic(wakePanic, mergePanic(closePanic, endPanic)); finalPanic != nil {
		panic(finalPanic)
	}
}

func (r *inputRouter) retireExternalDragOutOnCommit(batch retireBatch, t *treeStore) retireBatch {
	if r.extOutPending.active {
		n := t.arena.resolve(r.extOutPending.targetID)
		if !isEligibleExternalDragSource(t, n) {
			r.extOutPending = externalDragOutPending{}
		}
	}
	a := r.extDragApp()
	if a == nil {
		return batch
	}
	for _, s := range a.extDragOuts {
		if s != nil && s.state == extOutRunning && !s.sourceDead && s.sourceWin == r.win {
			batch.flags = appendUniqueID(batch.flags, s.sourceNodeID)
		}
	}
	return batch
}

func (w *Window) onNodeDeadExternalDragOut(deadID NodeID) {
	if w == nil || !deadID.Valid() {
		return
	}
	if w.input.extOutPending.active && w.input.extOutPending.targetID == deadID {
		w.input.extOutPending = externalDragOutPending{}
	}
	if w.app == nil || len(w.app.extDragOuts) == 0 {
		return
	}
	for _, s := range w.app.extDragOuts {
		if s != nil && s.state != extOutEnded && s.sourceWin == w && s.sourceNodeID == deadID {
			s.sourceDead = true
		}
	}
}

func (w *Window) cancelExternalDragOutsOnWindowClose() {
	if w == nil || w.app == nil || len(w.app.extDragOuts) == 0 {
		return
	}
	for _, s := range slices.Clone(w.app.extDragOuts) {
		if s == nil || s.state == extOutEnded || s.sourceWin != w {
			continue
		}
		s.sourceDead = true
		if s.state == extOutRunning {
			s.state = extOutCanceling
		}
		w.input.syncInteractionFlags(s.sourceNodeID)
		if s.cancelOp != nil {
			s.cancelOp()
		}
	}
}

func (a *App) abortAllExternalDragOutsOnAppClose() any {
	if a == nil || len(a.extDragOuts) == 0 {
		return nil
	}
	var merged any
	sessions := a.extDragOuts
	a.extDragOuts = nil
	for _, s := range sessions {
		if s == nil || s.state == extOutEnded {
			continue
		}
		ownedFiles := s.ownedFiles
		pendingImg := s.pendingImg
		s.state = extOutEnded
		s.sourceDead = true
		s.ownedFiles = nil
		s.pendingImg = nil
		s.onEnd = nil
		if s.cancelOp != nil {
			merged = mergePanic(merged, callRecover(s.cancelOp))
		}
		merged = mergePanic(merged, callRecover(func() {
			a.cancelClipboardImageOnUI(pendingImg)
		}))
		merged = mergePanic(merged, callRecover(func() {
			closeFilesIgnoredErr(ownedFiles)
		}))
	}
	return merged
}

// --- Non-blocking Headless TriggerExternalDragNode (ExternalDnDBridge) ---

func (w *Window) isLiveForHeadlessExternalDragOut() bool {
	return w != nil &&
		!w.closed &&
		!w.hidden &&
		w.app != nil &&
		w.app.canAcceptWindow() &&
		w.pipeline != nil &&
		!w.app.isVerifyReadOnly() &&
		!w.isBlockedByModalFilePanel()
}

func closeFilesReverseIsolated(files []FileHandle) {
	if len(files) == 0 {
		return
	}
	rev := make([]FileHandle, len(files))
	for i, h := range files {
		rev[len(files)-1-i] = h
	}
	closeFilesIgnoredErr(rev)
}

// buildNonBlockingHeadlessDragSnapshot clones prep synchronously for headless
// TriggerExternalDrag. It accepts ONLY local-path handles (Path() != "") and
// trusted framework *memFileHandle instances (within MaxDataPackageBytes),
// rejecting any arbitrary/potentially blocking external FileHandle with
// ErrUnsupported without ever invoking OpenRead() on the UI thread.
func buildNonBlockingHeadlessDragSnapshot(prep preparedDataPackage) (DataPackage, error) {
	var snapFiles []FileHandle
	if len(prep.files) > 0 {
		snapFiles = make([]FileHandle, 0, len(prep.files))
		virtualTotal := 0
		committed := false
		defer func() {
			if !committed {
				closeFilesReverseIsolated(snapFiles)
			}
		}()
		for _, spec := range prep.files {
			if spec.path != "" {
				snapFiles = append(snapFiles, LocalFile(spec.path))
				continue
			}
			mf, ok := spec.handle.(*memFileHandle)
			if !ok {
				return DataPackage{}, fmt.Errorf("%w: headless TriggerExternalDrag does not synchronously read arbitrary stream FileHandles", ErrUnsupported)
			}
			if mf.closed.Load() {
				return DataPackage{}, fs.ErrClosed
			}
			if len(mf.data) > platform.MaxDataPackageBytes-virtualTotal {
				return DataPackage{}, ErrDataTooLarge
			}
			virtualTotal += len(mf.data)
			snapFiles = append(snapFiles, &memFileHandle{
				name:     mf.name,
				mimeType: mf.mimeType,
				data:     slices.Clone(mf.data),
			})
		}
		committed = true
	}
	return DataPackage{
		Text:      prep.text,
		hasText:   prep.hasText,
		HTML:      prep.html,
		Image:     cloneClipboardImage(prep.image),
		URLs:      slices.Clone(prep.urls),
		Files:     snapFiles,
		Custom:    cloneNonEmptyCustomMap(prep.custom),
		Sensitive: prep.sensitive,
	}, nil
}

func (w *Window) isHeadlessExternalDragOutStartLive(srcID NodeID, hideGenBefore, commitGenBefore uint64) bool {
	if !w.isLiveForHeadlessExternalDragOut() || w.hideGen != hideGenBefore || w.input.commitGen != commitGenBefore {
		return false
	}
	t := w.input.tree()
	return t != nil && isEligibleExternalDragSource(t, t.arena.resolve(srcID))
}

func (hc *headlessCore) TriggerExternalDragNode(nodeID uint64, chosen uint8) (any, uint8, error) {
	if hc.isExternalDnDClosed() {
		return DataPackage{}, 0, errHeadlessClosed
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.TriggerExternalDrag")
	w := hc.win
	a := hc.app
	if !w.isLiveForHeadlessExternalDragOut() {
		if w.isBlockedByModalFilePanel() {
			return DataPackage{}, 0, ErrUnavailable
		}
		return DataPackage{}, 0, ErrCanceled
	}
	if a.hasActiveExternalDragOut() {
		return DataPackage{}, 0, ErrUnavailable
	}
	srcID := NodeID(nodeID)
	t := w.input.tree()
	n := t.arena.resolve(srcID)
	if !isEligibleExternalDragSource(t, n) {
		return DataPackage{}, 0, fmt.Errorf("%w: target node is not an eligible ExternalDraggable source", ErrInvalidInput)
	}

	spec := n.cold.interact.extDnd
	provider := spec.dragProvider
	onEnd := spec.dragOnEnd
	hideGenBefore := w.hideGen
	commitGenBefore := w.input.commitGen

	a.extDragOutStarting = true
	startingHeld := true
	defer func() {
		if startingHeld {
			a.extDragOutStarting = false
		}
	}()

	pkg, allowed := w.input.invokeExternalDragProvider(t, n, w.currentNow(), provider)

	ownedFiles := dedupFileHandles(pkg.Files)
	ownedClosed := false
	defer func() {
		if !ownedClosed {
			closeFilesIgnoredErr(ownedFiles)
		}
	}()

	if !w.isHeadlessExternalDragOutStartLive(srcID, hideGenBefore, commitGenBefore) {
		return DataPackage{}, 0, ErrCanceled
	}
	allowed &= allDropOperations
	if allowed == DropNone || pkg.IsEmpty() {
		return DataPackage{}, 0, nil
	}
	prep, err := prepareDataPackage(pkg)
	if !w.isHeadlessExternalDragOutStartLive(srcID, hideGenBefore, commitGenBefore) {
		return DataPackage{}, 0, ErrCanceled
	}
	if err != nil {
		return DataPackage{}, 0, err
	}
	snapPkg, err := buildNonBlockingHeadlessDragSnapshot(prep)
	if err != nil {
		return DataPackage{}, 0, err
	}
	snapReturned := false
	defer func() {
		if !snapReturned {
			closeFilesIgnoredErr(snapPkg.Files)
		}
	}()

	// Push transient extOutRunning session to exercise single-writer flagHasDragging,
	// then unwind session, clear flag, close provider's original files, and invoke onEnd.
	sess := &externalDragOutSession{
		sourceWin:    w,
		sourceNodeID: srcID,
		state:        extOutRunning,
	}
	a.extDragOuts = append(a.extDragOuts, sess)
	w.input.syncInteractionFlags(srcID)

	sess.state = extOutEnded
	a.removeExternalDragOut(sess)
	w.input.syncInteractionFlags(srcID)
	a.extDragOutStarting = false
	startingHeld = false

	ownedClosed = true
	closePanic := callRecover(func() {
		closeFilesIgnoredErr(ownedFiles)
	})
	finalChosen := constrainExternalDropOp(DropOperation(chosen)&allDropOperations, allowed)
	var endPanic any
	if onEnd != nil && !w.closed && a.canAcceptWindow() {
		if curTree := w.input.tree(); curTree != nil {
			if curNode := curTree.arena.resolve(srcID); curNode != nil && curNode.flags&flagDead == 0 {
				endPanic = callRecover(func() {
					endCx, endDepth := w.input.pushEventCx(curTree, curNode, w.currentNow())
					defer w.input.popEventCx(endDepth)
					onEnd(endCx, finalChosen)
				})
			}
		}
	}
	if finalPanic := mergePanic(closePanic, endPanic); finalPanic != nil {
		panic(finalPanic)
	}
	hc.SettleSync()
	snapReturned = true
	return snapPkg, uint8(allowed), nil
}
