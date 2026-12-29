//go:build js && wasm

package web

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	frameIdle uint8 = iota
	frameScheduled
	frameDeferredHidden
)

// webInputState groups per-window pointer, pinch, key-capture, and reentry
// generation state (SSOT row 7, UI thread only).
type webInputState struct {
	pointers      webPointerState
	pinch         webPinchState
	keyCapture    bool
	syncPolicyGen uint64
	visGen        uint64
	cancelGen     uint64
}

// Window implements platform.Window, platform.BufferSizer, and
// platform.Occlusion for the single OffscreenCanvas in a Worker session.
type Window struct {
	plat    *Platform
	handler platform.Handler

	// Presentation and identity state (SSOT row 4, UI thread only).
	closed          bool
	shown           bool
	reportedFocused bool
	title           string
	cursor          platform.Cursor

	// Frame scheduling state machine (SSOT row 5, UI thread only).
	frameState         uint8
	rafTicket          uint64
	pendingResumeFrame bool
	lastFrameTarget    time.Time
	hasRAFAnchor       bool
	rafAnchorTime      time.Time
	rafAnchorTsMs      float64

	// Input and SyncPolicy state (SSOT row 3, UI thread only).
	input webInputState
	// Text input declared/effective state and key-commit ring (SSOT rows 1 & 2, UI thread only).
	text webTextState
	// Incremental accessibility mirror and activation state (SSOT rows 1 & 2, UI thread only).
	ax webAXState
}

var (
	_ platform.Window      = (*Window)(nil)
	_ platform.BufferSizer = (*Window)(nil)
	_ platform.Occlusion   = (*Window)(nil)
	_ platform.Announcer   = (*Window)(nil)
)

func (w *Window) acceptsInput() bool {
	return w != nil && !w.closed && w.shown && w.plat.latestGeom.docVisible
}

func (w *Window) canPresent() bool {
	return w.acceptsInput()
}

func (w *Window) inputStepAborted(gen uint64) bool {
	return w.closed || w.plat.quitRequested.Load() || !w.acceptsInput() || w.input.cancelGen != gen
}

func (w *Window) syncPolicyBits() uint8 {
	var bits uint8
	if w.input.keyCapture {
		bits |= SyncPolicyKeyCapture
	}
	return bits & SyncPolicyValidMask
}

func (w *Window) pushSyncPolicy(bits uint8) {
	if w.input.syncPolicyGen >= maxSafeJSInt {
		return
	}
	w.input.syncPolicyGen++
	w.plat.callHostSafe("setSyncPolicy", bits&SyncPolicyValidMask, w.input.syncPolicyGen)
}

func (w *Window) cancelActiveInput() {
	w.input.cancelGen++
	ptrs := w.input.pointers.cancelAll(time.Time{})
	pinchEnd, hasPinch := w.input.pinch.cancel(time.Time{})
	// Drain the already-detached cancellation batch unless the window closed or
	// quit was requested; re-entrant Hide() bumps cancelGen for outer batches
	// but must not truncate remaining Leave or ScrollEnd pairs.
	for i := range ptrs {
		if w.closed || w.plat.quitRequested.Load() {
			return
		}
		w.handler.Pointer(ptrs[i])
	}
	if hasPinch && !w.closed && !w.plat.quitRequested.Load() {
		w.handler.Scroll(pinchEnd)
	}
}

func (w *Window) dispatchPointerBatch(batch pointerBatch, gen uint64) bool {
	for i := range batch.n {
		if w.inputStepAborted(gen) {
			return false
		}
		w.handler.Pointer(batch.events[i])
	}
	return !w.inputStepAborted(gen)
}

func (w *Window) handlePointer(msg ControlMessage) {
	if !w.acceptsInput() {
		return
	}
	at := w.plat.inputEventTime(msg.TimestampMs)
	gen := w.input.cancelGen
	retired := w.input.pointers.retireConflictingPointer(msg, at)
	if !w.dispatchPointerBatch(retired, gen) {
		return
	}
	batch := w.input.pointers.step(msg, at, w.plat.DoubleClickInterval())
	w.dispatchPointerBatch(batch, gen)
}

func (w *Window) handleScroll(msg ControlMessage) {
	if !w.acceptsInput() {
		return
	}
	at := w.plat.inputEventTime(msg.TimestampMs)
	gen := w.input.cancelGen
	if endEv, needEnd := w.input.pinch.retireIfNeeded(msg, at); needEnd {
		w.handler.Scroll(endEv)
		if w.inputStepAborted(gen) {
			return
		}
	}
	ev, ok := w.input.pinch.step(msg, at)
	if !ok || w.inputStepAborted(gen) {
		return
	}
	w.handler.Scroll(ev)
}

func deliverText(h platform.Handler, text string, at time.Time) {
	if platform.MeasureInputTime {
		platform.NoteInputTime(h, at)
		defer platform.NoteInputTime(h, time.Time{})
	}
	h.Text(text)
}

func deliverPreedit(h platform.Handler, ev platform.PreeditEvent, at time.Time) {
	if platform.MeasureInputTime {
		platform.NoteInputTime(h, at)
		defer platform.NoteInputTime(h, time.Time{})
	}
	h.Preedit(ev)
}

func deliverIMECommit(h platform.Handler, ev platform.IMECommitEvent, at time.Time) {
	if platform.MeasureInputTime {
		platform.NoteInputTime(h, at)
		defer platform.NoteInputTime(h, time.Time{})
	}
	h.IMECommit(ev)
}

func (s webTextWireSnap) toJSMap() map[string]any {
	return map[string]any{
		"active":            s.active,
		"multiline":         s.multiline,
		"sessionGen":        float64(s.sessionGen),
		"textBridgeNodeID":  float64(s.textBridgeNodeID),
		"textBridgeLinkSeq": float64(s.textBridgeLinkSeq),
		"x":                 float64(s.x),
		"y":                 float64(s.y),
		"w":                 float64(s.w),
		"h":                 float64(s.h),
		"caretX":            float64(s.caretX),
		"caretY":            float64(s.caretY),
		"caretH":            float64(s.caretH),
	}
}

func (w *Window) resolveTextBridgeNodeID(wantMode webTextMode) uint32 {
	if !w.ax.active || w.ax.needsFullReset || w.ax.pendingClear {
		return 0
	}
	if wantMode != textModeIME || w.text.fieldID == "" {
		return 0
	}
	e := w.ax.bySemanticID[w.text.fieldID]
	if e == nil || e.gen != w.ax.curGen || !e.textBridgeEligible {
		return 0
	}
	if !w.ax.isAllowedByModal(e.id) {
		return 0
	}
	return e.id
}

func (w *Window) textActive() bool {
	return w.acceptsInput() && w.plat.latestGeom.focused
}

func (w *Window) sessionStillFocused(session platform.TextInputSession, id string) bool {
	live, _ := platform.CheckTextInputSession(w.handler, session, id)
	return live
}

func (w *Window) matchesTextSession(session platform.TextInputSession, fieldID string) bool {
	if session.FieldKey != 0 {
		return w.text.session() == session
	}
	return w.text.session() == session && w.text.fieldID == fieldID
}

func (w *Window) textMsgValid(sessionGen uint64, session platform.TextInputSession, fieldID string, cancelGen uint64) bool {
	return !w.inputStepAborted(cancelGen) &&
		w.text.mode == textModeIME &&
		w.text.sessionGen == sessionGen &&
		w.matchesTextSession(session, fieldID)
}

func (w *Window) checkTextTarget(sessionGen uint64, session platform.TextInputSession, fieldID string, cancelGen uint64) bool {
	return w.textMsgValid(sessionGen, session, fieldID, cancelGen) &&
		w.sessionStillFocused(session, fieldID) &&
		w.textMsgValid(sessionGen, session, fieldID, cancelGen)
}

// reconcileTextInput updates the effective text-input state, bumps sessionGen
// when required, resolves any read-only AX link peek, handles link overflow
// terminal clear before emitting setTextInput, and only then emits a single
// idempotent Preedit("") clear if a session change ended an active composition.
func (w *Window) reconcileTextInput(emitPreeditClear, isFieldSwitch, metaChanged bool, prevSession platform.TextInputSession, prevFieldID string) {
	w.reconcileTextInputWithForce(emitPreeditClear, isFieldSwitch, metaChanged, prevSession, prevFieldID, false)
}

// repushActiveTextInput idempotently resends the active IME snapshot with the
// latest AX link without bumping sessionGen or emitting a synthetic preedit clear.
func (w *Window) repushActiveTextInput() {
	if w.closed || w.plat.quitRequested.Load() || !w.textActive() {
		return
	}
	w.reconcileTextInputWithForce(false, false, false, w.text.session(), w.text.fieldID, true)
}

func (w *Window) reconcileTextInputWithForce(
	emitPreeditClear, isFieldSwitch, metaChanged bool,
	prevSession platform.TextInputSession,
	prevFieldID string,
	forceSend bool,
) {
	cancelGen := w.input.cancelGen
	sessionChanged, prevComposing, snap, shouldSend, linkOverflow := w.text.applyTransitionWithLink(
		w.textActive(),
		metaChanged,
		func(wantMode webTextMode) (uint32, uint64, bool) {
			return w.ax.peekTextBridgeLink(w.resolveTextBridgeNodeID(wantMode))
		},
		forceSend,
	)
	nextGen, nextMode, nextSession, nextFieldID := w.text.sessionGen, w.text.mode, w.text.session(), w.text.fieldID
	if linkOverflow {
		w.deactivateAXTerminal()
	}
	if shouldSend {
		if !linkOverflow {
			w.ax.commitTextBridgeLink(snap.textBridgeNodeID, snap.textBridgeLinkSeq)
		}
		w.plat.callHostSafe("setTextInput", snap.toJSMap())
	}
	if !sessionChanged || !emitPreeditClear || !prevComposing {
		return
	}
	if isFieldSwitch && !w.sessionStillFocused(prevSession, prevFieldID) {
		return
	}
	if w.closed || w.plat.quitRequested.Load() || w.input.cancelGen != cancelGen ||
		w.text.sessionGen != nextGen || w.text.mode != nextMode ||
		!w.matchesTextSession(nextSession, nextFieldID) {
		return
	}
	w.handler.Preedit(platform.PreeditEvent{})
}

func (w *Window) acceptsTextSession(sessionGen uint64) bool {
	return w.acceptsInput() && w.text.mode == textModeIME && w.text.sessionGen == sessionGen
}

func (w *Window) handleTextPreedit(msg ControlMessage) {
	if !w.acceptsTextSession(msg.TextSessionGen) {
		return
	}
	if msg.TextData == "" && !w.text.composing {
		return
	}
	session := w.text.session()
	fieldID := w.text.fieldID
	cancelGen := w.input.cancelGen
	if !w.checkTextTarget(msg.TextSessionGen, session, fieldID, cancelGen) {
		return
	}
	at := w.plat.inputEventTime(msg.TimestampMs)
	ev := platform.PreeditEvent{Text: msg.TextData}
	if msg.TextData != "" {
		caret := utf16OffsetToUTF8(msg.TextData, msg.TextCaretU16)
		w.text.composing = true
		w.text.preedit = msg.TextData
		w.text.preeditCaret = caret
		ev.SelStart, ev.SelEnd, ev.HasSelection = caret, caret, true
	} else {
		w.text.resetComposition()
	}
	deliverPreedit(w.handler, ev, at)
}

func (w *Window) handleTextCommit(msg ControlMessage) {
	if !w.acceptsTextSession(msg.TextSessionGen) {
		return
	}
	session := w.text.session()
	fieldID := w.text.fieldID
	cancelGen := w.input.cancelGen
	if !w.checkTextTarget(msg.TextSessionGen, session, fieldID, cancelGen) {
		return
	}
	if w.text.consumeSuppressedKey(msg.OriginKeySeq) {
		return
	}
	at := w.plat.inputEventTime(msg.TimestampMs)
	wasComposing := w.text.composing
	if wasComposing {
		w.text.resetComposition()
	}
	sanitized := sanitizeCommitText(msg.TextData, w.text.multiline)
	if sanitized == "" {
		if wasComposing {
			deliverPreedit(w.handler, platform.PreeditEvent{}, at)
		}
		return
	}
	if wasComposing || msg.TextFromComposition {
		deliverIMECommit(w.handler, platform.IMECommitEvent{Text: sanitized}, at)
		return
	}
	deliverText(w.handler, sanitized, at)
}

func (w *Window) handleKey(msg ControlMessage) {
	if !w.acceptsInput() {
		return
	}
	at := w.plat.inputEventTime(msg.TimestampMs)
	ev, ok := translateKey(msg, at)
	if !ok {
		return
	}
	gen := w.input.cancelGen
	bridgeMatchedBefore := msg.KeyTextBridgeActive &&
		w.text.mode == textModeIME &&
		msg.KeySessionGen == w.text.sessionGen
	consumed := w.handler.Key(ev)
	stillSameSession := bridgeMatchedBefore &&
		w.text.mode == textModeIME &&
		w.text.sessionGen == msg.KeySessionGen
	if consumed {
		if stillSameSession {
			w.text.recordSuppressedKey(msg.KeySeq)
		}
		return
	}
	if stillSameSession {
		w.text.consumeSuppressedKey(msg.KeySeq)
		return
	}
	if bridgeMatchedBefore || w.inputStepAborted(gen) || !ev.TextInputCandidate {
		return
	}
	deliverText(w.handler, ev.Text, at)
}

func (w *Window) handlePaste(msg webPasteMsg) {
	if !w.acceptsInput() || !w.plat.latestGeom.focused {
		return
	}
	gen := w.input.cancelGen
	mode := w.text.mode
	session := w.text.session()
	fieldID := w.text.fieldID
	ok := w.plat.clip.acceptPasteTarget(
		msg,
		mode,
		w.text.sessionGen,
		w.text.composing,
		fieldID,
		w.input.syncPolicyGen,
		func(id string) bool { return w.sessionStillFocused(session, id) },
		func() bool {
			return !w.inputStepAborted(gen) &&
				w.plat.latestGeom.focused &&
				w.text.mode == mode &&
				(mode != textModeIME || (w.text.sessionGen == msg.sessionGen && !w.text.composing)) &&
				w.matchesTextSession(session, fieldID) &&
				msg.policyGen == w.input.syncPolicyGen
		},
	)
	if !ok {
		return
	}
	pd, valid := validatePasteMsg(msg)
	if !valid {
		return
	}
	if ph, hasPaste := w.handler.(platform.PasteHandler); hasPaste {
		ph.Paste(pd)
	}
}

func (w *Window) scheduleRAF() {
	w.frameState = frameScheduled
	w.rafTicket++
	w.plat.callHostSafe("requestRAF", w.rafTicket)
}

func (w *Window) syncFocus() {
	if w.closed {
		return
	}
	want := w.shown && w.plat.latestGeom.focused
	if want == w.reportedFocused {
		return
	}
	w.reportedFocused = want
	w.handler.FocusChanged(want)
}

func (w *Window) resolveFrameTarget(tsMs float64, now time.Time, reset bool) time.Time {
	if math.IsNaN(tsMs) || math.IsInf(tsMs, 0) || tsMs <= 0 {
		if reset {
			w.hasRAFAnchor = false
		}
		return w.clampFrameTarget(now, reset)
	}
	if !w.hasRAFAnchor || reset {
		w.reanchorRAF(now, tsMs)
	}
	deltaMs := tsMs - w.rafAnchorTsMs
	if math.IsNaN(deltaMs) || math.IsInf(deltaMs, 0) || math.Abs(deltaMs) > 1e12 {
		w.reanchorRAF(now, tsMs)
		return w.clampFrameTarget(now, reset)
	}
	target := w.rafAnchorTime.Add(time.Duration(deltaMs * float64(time.Millisecond)))
	return w.clampFrameTarget(target, reset)
}

func (w *Window) reanchorRAF(now time.Time, tsMs float64) {
	w.hasRAFAnchor = true
	w.rafAnchorTime = now
	w.rafAnchorTsMs = tsMs
}

func (w *Window) clampFrameTarget(target time.Time, reset bool) time.Time {
	if !reset && !w.lastFrameTarget.IsZero() && target.Before(w.lastFrameTarget) {
		return w.lastFrameTarget
	}
	return target
}

// Target returns the single browser OffscreenCanvas surface target.
func (w *Window) Target() platform.SurfaceTarget {
	return platform.SurfaceTarget{
		Kind:     platform.SurfaceCanvas,
		CanvasID: DefaultCanvasID,
	}
}

// Size returns the latest logical content size and scale factor.
func (w *Window) Size() (width, height, scale float32) {
	g := w.plat.latestGeom
	return g.width, g.height, g.scale
}

// BufferSize returns the latest drawable size in physical pixels in [1, 16384].
func (w *Window) BufferSize() (width, height int) {
	g := w.plat.latestGeom
	return g.physW, g.physH
}

// Occluded reports whether the browser document is currently hidden/suspended
// for an open window. It is orthogonal to Hide/Activate.
func (w *Window) Occluded() bool {
	return !w.closed && !w.plat.latestGeom.docVisible
}

// SetTitle updates the browser document title.
func (w *Window) SetTitle(title string) {
	if w.closed || w.title == title {
		return
	}
	w.title = title
	w.plat.callHostSafe("setTitle", title)
}

// RequestFrame schedules one Handler.Frame callback on the next Worker rAF
// when presentable, or defers until the window becomes presentable again.
func (w *Window) RequestFrame() {
	if w.closed {
		return
	}
	if w.canPresent() {
		if w.frameState == frameIdle {
			w.scheduleRAF()
		}
		return
	}
	if w.frameState == frameIdle {
		w.frameState = frameDeferredHidden
	}
}

// SetCursor updates the CSS cursor style on the main-thread canvas.
func (w *Window) SetCursor(c platform.Cursor) {
	if w.closed || w.cursor == c {
		return
	}
	w.cursor = c
	w.plat.callHostSafe("setCursor", CursorCSS(c))
}

// SetTextInput updates the declared focused self-drawn field metadata without
// retaining document text or selection offsets, then reconciles the effective
// TextBridge mode and session generation on the main thread.
func (w *Window) SetTextInput(in *platform.TextInput) {
	if w.closed {
		return
	}
	res := w.text.setDeclared(in)
	w.reconcileTextInputWithForce(!res.resetChanged, res.fieldSwitch, res.metaChanged, res.prevSession, res.prevFieldID, res.axLinkDirty)
}

// CommitsCompositionOnBlur reports false because the stateless TextBridge
// clears active preedit rather than committing on blur.
func (w *Window) CommitsCompositionOnBlur() bool { return false }

// SetKeyCapture persistently records the sticky key-capture intent and pushes
// the unidirectional SyncPolicy bitmask to the main thread with a monotonic
// generation. Blur, Hide, and document occlusion never clear this intent.
func (w *Window) SetKeyCapture(on bool) {
	if w.closed || w.input.keyCapture == on {
		return
	}
	w.input.keyCapture = on
	w.pushSyncPolicy(w.syncPolicyBits())
}

// PublishesAccessibility reports whether the user or assistive technology has
// activated accessibility projection for this live window.
func (w *Window) PublishesAccessibility() bool {
	return w != nil && !w.closed && w.ax.active && !w.plat.quitRequested.Load() && !w.plat.fatalShown.Load()
}

func (p *axPatch) toJSMap() map[string]any {
	upserts := make([]any, len(p.upserts))
	for i := range p.upserts {
		u := &p.upserts[i]
		attrs := make(map[string]any, len(u.attrs))
		for k, v := range u.attrs {
			attrs[k] = v
		}
		upserts[i] = map[string]any{
			"id":             float64(u.id),
			"parentID":       float64(u.parentID),
			"tag":            u.tag,
			"role":           u.role,
			"text":           u.text,
			"scroller":       u.scroller,
			"actionEpoch":    float64(u.actionEpoch),
			"winX":           float64(u.winX),
			"winY":           float64(u.winY),
			"w":              float64(u.w),
			"h":              float64(u.h),
			"focusable":      u.focusable,
			"disabled":       u.disabled,
			"isModal":        u.isModal,
			"useRangeInput":  u.useRangeInput,
			"rangeMin":       u.rangeMin,
			"rangeMax":       u.rangeMax,
			"rangeValue":     u.rangeValue,
			"attrs":          attrs,
			"childIDs":       uint32SliceToAny(u.childIDs),
			"ownsIDs":        uint32SliceToAny(u.ownsIDs),
			"controlsIDs":    uint32SliceToAny(u.controlsIDs),
			"activeDescID":   float64(u.activeDescID),
			"labelledByIDs":  uint32SliceToAny(u.labelledByIDs),
			"describedByIDs": uint32SliceToAny(u.describedByIDs),
		}
	}
	return map[string]any{
		"patchSeq":          float64(p.patchSeq),
		"fullReset":         p.fullReset,
		"focusNodeID":       float64(p.focusNodeID),
		"modalNodeID":       float64(p.modalNodeID),
		"textBridgeNodeID":  float64(p.textBridgeNodeID),
		"textBridgeLinkSeq": float64(p.textBridgeLinkSeq),
		"upserts":           upserts,
		"removes":           uint32SliceToAny(p.removes),
	}
}

func uint32SliceToAny(ids []uint32) []any {
	if len(ids) == 0 {
		return []any{}
	}
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = float64(id)
	}
	return out
}

// SetAccessibility updates the retained semantic root and emits an incremental
// ARIA patch when the window is active and presentable.
func (w *Window) SetAccessibility(root *platform.AXNode) {
	if !w.PublishesAccessibility() {
		return
	}
	if !w.ax.stageRoot(root, w.canPresent()) {
		return
	}
	w.flushAX(false)
}

// Announce dispatches an imperative live-region announcement when accessibility
// projection is active and the window is presentable.
func (w *Window) Announce(message string, assertive bool) platform.AnnounceResult {
	if message == "" || !w.PublishesAccessibility() || !w.canPresent() {
		return platform.AnnounceNoListener
	}
	clipped := truncateUTF8Bytes(message, MaxAXValueBytes)
	if clipped == "" {
		return platform.AnnounceNoListener
	}
	w.plat.callHostSafe("axAnnounce", clipped, assertive)
	return platform.AnnounceDelivered
}

func (w *Window) emitAXClear() {
	w.emitAXClearMode(false)
}

func (w *Window) emitAXClearTerminal() {
	w.emitAXClearMode(true)
}

func (w *Window) deactivateAXTerminal() {
	w.ax.clearTree()
	w.ax.active = false
	w.emitAXClearTerminal()
}

func (w *Window) emitAXClearMode(terminal bool) {
	if terminal {
		seq, ok := w.ax.terminalPatchSeq()
		w.ax.needsFullReset = true
		if !ok {
			return
		}
		linkSeq := w.ax.commitTerminalTextBridgeLink()
		w.plat.callHostSafe("axClear", float64(seq), float64(linkSeq))
		return
	}
	seq, okSeq := w.ax.nextPatchSeq()
	linkSeq, okLink := w.ax.advanceTextBridgeLink(0)
	if !okSeq || !okLink {
		w.deactivateAXTerminal()
		return
	}
	w.ax.needsFullReset = true
	w.plat.callHostSafe("axClear", float64(seq), float64(linkSeq))
}

func (w *Window) flushAX(forceFull bool) {
	if forceFull {
		w.ax.needsFullReset = true
	}
	patch, send, overflow := w.ax.sync(w.ax.root)
	if overflow {
		w.deactivateAXTerminal()
		return
	}
	wantID := w.resolveTextBridgeNodeID(w.text.mode)
	if !send {
		if wantID == w.ax.lastSentTextLinkNodeID {
			return
		}
		seq, okSeq := w.ax.nextPatchSeq()
		linkSeq, okLink := w.ax.advanceTextBridgeLink(wantID)
		if !okSeq || !okLink {
			w.deactivateAXTerminal()
			return
		}
		patch = axPatch{
			patchSeq:          seq,
			fullReset:         false,
			focusNodeID:       w.ax.focusNodeID,
			modalNodeID:       w.ax.modalNodeID,
			textBridgeNodeID:  wantID,
			textBridgeLinkSeq: linkSeq,
		}
		w.plat.callHostSafe("axApplyPatch", patch.toJSMap())
		return
	}
	linkSeq, okLink := w.ax.advanceTextBridgeLink(wantID)
	if !okLink {
		w.deactivateAXTerminal()
		return
	}
	patch.textBridgeNodeID = wantID
	patch.textBridgeLinkSeq = linkSeq
	w.plat.callHostSafe("axApplyPatch", patch.toJSMap())
}

func (w *Window) flushAXResetIfPresentable() {
	if !w.PublishesAccessibility() || !w.canPresent() {
		return
	}
	if w.ax.consumePendingClear() {
		w.emitAXClear()
		return
	}
	if w.ax.needsFullReset && w.ax.root != nil {
		w.flushAX(true)
	}
}

func (w *Window) handleAXActivate(msg ControlMessage) {
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if w == nil || w.closed || w.plat.quitRequested.Load() || w.plat.fatalShown.Load() {
		return
	}
	if msg.AXActive {
		if !w.ax.beginActivate() {
			w.flushAXResetIfPresentable()
			return
		}
		if notifier, ok := w.handler.(interface{ AccessibilityPublicationChanged() }); ok {
			notifier.AccessibilityPublicationChanged()
		}
		w.ax.finishActivate()
		w.flushAXResetIfPresentable()
		return
	}
	if !w.ax.active {
		return
	}
	w.emitAXClear()
	w.ax.deactivate()
	if notifier, ok := w.handler.(interface{ AccessibilityPublicationChanged() }); ok {
		notifier.AccessibilityPublicationChanged()
	}
}

func (w *Window) acceptsAXInput() bool {
	return w.acceptsInput() && w.PublishesAccessibility()
}

func (w *Window) handleAXAction(msg ControlMessage) {
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if !w.acceptsAXInput() {
		return
	}
	targetID, action, ok := w.ax.resolveAction(msg.AXNodeID, msg.AXActionEpoch, msg.AXActionCode)
	if !ok {
		return
	}
	w.handler.AXAction(targetID, action)
}

func (w *Window) handleAXSetValue(msg ControlMessage) {
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if !w.acceptsAXInput() {
		return
	}
	semanticID, ok := w.ax.resolveSetValueStatic(msg.AXNodeID, msg.AXActionEpoch, msg.AXValue)
	if !ok {
		return
	}
	knownFocusedFieldID := ""
	workerComposing := false
	if w.text.mode == textModeIME {
		knownFocusedFieldID = w.text.fieldID
		workerComposing = w.text.composing
	}
	if isAXTextComposing(semanticID, w.handler, knownFocusedFieldID, workerComposing) {
		return
	}
	// Re-validate window, node, epoch, and modal scope after potentially reentrant handler callbacks.
	if !w.acceptsAXInput() {
		return
	}
	recheckedID, ok := w.ax.resolveSetValueStatic(msg.AXNodeID, msg.AXActionEpoch, msg.AXValue)
	if !ok || recheckedID != semanticID {
		return
	}
	if vh, hasVH := w.handler.(platform.AXValueHandler); hasVH {
		vh.AXSetValue(semanticID, msg.AXValue)
	}
}

// SyncHosts is a no-op in stage 1B-2.
func (w *Window) SyncHosts([]platform.HostSpec) {}

// HostCommand returns platform.ErrUnsupported in stage 1B-2.
func (w *Window) HostCommand(string, any) error { return platform.ErrUnsupported }

// HostSnapshot returns a zero HostImage in stage 1B-2.
func (w *Window) HostSnapshot(string) platform.HostImage { return platform.HostImage{} }

// Activate shows a hidden window, focuses the canvas, schedules a frame only
// when deferred work or a resume frame is pending while docVisible, and reports
// VisibilityChanged(true) followed by focus synchronization.
func (w *Window) Activate() {
	if w.closed {
		return
	}
	w.input.visGen++
	if w.shown {
		w.plat.callHostSafe("focus")
		return
	}
	w.shown = true
	needFrame := w.plat.latestGeom.docVisible && (w.frameState == frameDeferredHidden || w.pendingResumeFrame)
	w.plat.callHostSafe("setVisible", true)
	w.plat.callHostSafe("focus")
	if needFrame && w.frameState != frameScheduled {
		w.scheduleRAF()
	}
	w.handler.VisibilityChanged(true)
	if !w.closed {
		w.syncFocus()
	}
	if !w.closed && w.shown {
		w.reconcileTextInput(false, false, false, w.text.session(), w.text.fieldID)
	}
	if !w.closed && w.shown {
		w.flushAXResetIfPresentable()
	}
}

// Hide cancels active pointers and pinch gestures, then hides the canvas
// without mutating Occluded() or sticky keyCapture intent, cancels any
// scheduled rAF, and reports VisibilityChanged(false) followed by focus sync.
func (w *Window) Hide() {
	if w.closed || !w.shown {
		return
	}
	w.input.visGen++
	gen := w.input.visGen
	w.cancelActiveInput()
	if w.closed || !w.shown || w.input.visGen != gen {
		return
	}
	w.shown = false
	w.reconcileTextInput(true, false, false, w.text.session(), w.text.fieldID)
	if w.closed || w.shown || w.input.visGen != gen {
		return
	}
	if w.frameState == frameScheduled {
		w.rafTicket++
		w.frameState = frameDeferredHidden
		w.plat.callHostSafe("cancelRAF")
	}
	w.plat.callHostSafe("setVisible", false)
	if w.ax.active {
		w.ax.stageReset()
		w.emitAXClear()
	}
	w.plat.files.cancelRelayForWindow(w)
	w.handler.VisibilityChanged(false)
	if !w.closed {
		w.syncFocus()
	}
}

// Minimize is a no-op on Web.
func (w *Window) Minimize() {}

// ToggleMaximize is a no-op in stage 1B-2.
func (w *Window) ToggleMaximize() {}

// Close marks the window closed, resets input state without emitting Cancel or
// ScrollEnd, clears sticky keyCapture on the main thread, cancels pending rAF,
// hides the canvas, clears the active window slot, and calls Handler.Closed once.
func (w *Window) Close() {
	if w.closed {
		return
	}
	w.closed = true
	w.plat.files.cancelRelayForWindow(w)
	w.input.visGen++
	w.input.cancelGen++
	w.input.pointers.reset()
	w.input.pinch.reset()
	w.input.keyCapture = false
	w.pushSyncPolicy(0)
	res := w.text.setDeclared(nil)
	w.reconcileTextInput(false, false, res.metaChanged, res.prevSession, res.prevFieldID)
	w.pendingResumeFrame = false
	w.frameState = frameIdle
	w.rafTicket++
	w.plat.callHostSafe("cancelRAF")
	w.plat.callHostSafe("setVisible", false)
	if w.ax.active {
		w.emitAXClearTerminal()
		w.ax = webAXState{}
	}
	if w.plat.win == w {
		w.plat.win = nil
	}
	w.handler.Closed()
}
