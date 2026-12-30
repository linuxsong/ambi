package core

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
	"github.com/linuxsong/ambi/internal/text"
)

type spyIMESink struct {
	sets  []*platform.TextInput
	onSet func(*platform.TextInput)
}

func (s *spyIMESink) SetTextInput(ti *platform.TextInput) {
	var cp *platform.TextInput
	if ti != nil {
		v := *ti
		cp = &v
	}
	s.sets = append(s.sets, cp)
	if s.onSet != nil {
		s.onSet(cp)
	}
}

type spyIMECommitSink struct {
	spyIMESink
	commitSessions []uint64
	onCommit       func(session uint64)
}

func (s *spyIMECommitSink) CommitComposition(session uint64) {
	s.commitSessions = append(s.commitSessions, session)
	if s.onCommit != nil {
		s.onCommit(session)
	}
}

var _ platform.CompositionController = (*spyIMECommitSink)(nil)

// imePlanHandler adapts *Window to platform.Handler + TextInputFocusHandler +
// TextInputSessionReader + TextInputSessionRangeReader for direct protocol verification.
type imePlanHandler struct {
	platform.Handler
	w *Window
}

func (h imePlanHandler) TextInputFocused(id string) bool { return h.w.imeTextInputFocused(id) }
func (h imePlanHandler) TextState() (platform.TextState, bool) {
	return h.w.imeTextState()
}
func (h imePlanHandler) TextStateFor(session uint64) (platform.TextState, bool) {
	return h.w.imeTextStateFor(session)
}
func (h imePlanHandler) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	return h.w.imeTextRectFor(session, start, end)
}
func (h imePlanHandler) TextIndexAtFor(session uint64, x, y float32) int {
	return h.w.imeTextIndexAtFor(session, x, y)
}
func (h imePlanHandler) TextRectRangeFor(session uint64, start, end int) (platform.Rect, int, int, bool) {
	return h.w.imeTextRectRangeFor(session, start, end)
}

func newIMEHeadless(t *testing.T, root Element, w, h float32) *headlessCore {
	t.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	return hc
}

func focusEditableByID(t *testing.T, hc *headlessCore, id string) NodeID {
	t.Helper()
	nid, err := hc.win.pipeline.tree.lookupByID(id)
	if err != nil {
		t.Fatalf("lookupByID(%q): %v", id, err)
	}
	hc.Focus(uint64(nid))
	hc.SettleSync()
	return nid
}

func TestIMESyncAfterCommitOutsideBatchAndQueuedDE1Replay(t *testing.T) {
	st := NewTextFieldState("hello")
	st2 := NewTextFieldState("other")
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed1").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: st2, LineLimits: SingleLine()}).ID("ed2").Style(NewStyle().Width(200).Height(32).Build()),
	), 320, 200)

	var seenBatchDepth []int
	var reenterAction func(session uint64)
	sink := &spyIMECommitSink{}
	sink.onSet = func(ti *platform.TextInput) {
		seenBatchDepth = append(seenBatchDepth, hc.app.batchDepth)
		if reenterAction != nil && ti != nil {
			fn := reenterAction
			reenterAction = nil
			fn(ti.Session)
		}
	}
	hc.win.setIMECaptureHook(sink)
	nid1 := focusEditableByID(t, hc, "ed1")

	if len(sink.sets) == 0 || sink.sets[len(sink.sets)-1] == nil || sink.sets[len(sink.sets)-1].ID != "ed1" || sink.sets[len(sink.sets)-1].Session == 0 {
		t.Fatalf("expected outbound SetTextInput for ed1 with non-zero Session, got %+v", sink.sets)
	}
	sess1 := sink.sets[len(sink.sets)-1].Session
	for i, d := range seenBatchDepth {
		if d != 0 {
			t.Fatalf("SetTextInput call %d ran inside batchDepth=%d, want 0", i, d)
		}
	}

	// Verify runSyncFrame exit also syncs outside batchDepth and reports TextChangeExternal.
	beforeCount := len(sink.sets)
	st.SetText("hello2")
	hc.win.pipeline.runSyncFrame(hc.win.pipeline.rootEl, 320, 200, 1)
	if len(sink.sets) != beforeCount+1 || sink.sets[len(sink.sets)-1].Text != "hello2" ||
		sink.sets[len(sink.sets)-1].Session != sess1 || sink.sets[len(sink.sets)-1].ChangeCause != platform.TextChangeExternal {
		t.Fatalf("runSyncFrame SetTextInput mismatch: %+v", sink.sets[len(sink.sets)-1])
	}
	if seenBatchDepth[len(seenBatchDepth)-1] != 0 {
		t.Fatalf("runSyncFrame SetTextInput ran inside batchDepth=%d", seenBatchDepth[len(seenBatchDepth)-1])
	}

	// skipPaint frame must emit 0 SetTextInput calls.
	beforeSkip := len(sink.sets)
	hc.win.pipeline.tree.markDirty(hc.win.pipeline.tree.arena.resolve(nid1), dirtyStyle)
	hc.win.app.Batch(func() {
		hc.win.pipeline.executeFramePipeline(hc.win.app, true)
	})
	if len(sink.sets) != beforeSkip {
		t.Fatalf("skipPaint emitted %d SetTextInput calls, want 0", len(sink.sets)-beforeSkip)
	}
	hc.SettleSync()

	// DE-1: Same-stream queued IME inputs during inPlatformSync (Preedit("") -> IMECommit -> Preedit)
	// MUST replay cleanly in order without killing the follow-up event!
	reenterAction = func(sess uint64) {
		hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess, Text: ""}) // empty echo dropped during inPlatformSync
		hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess, Text: "ni", SelStart: 2, SelEnd: 2, HasSelection: true})
		hc.win.sendIMECommit(platform.IMECommitEvent{Session: sess, FromComposition: true, Text: "你"})
		hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess, Text: "hao", SelStart: 0, SelEnd: 3, HasSelection: true})
	}
	st.SetSelection(CollapsedSelection(len(st.PeekText())))
	hc.SettleSync()
	if got := st.PeekText(); got != "hello2你" {
		t.Fatalf("DE-1 queued IMECommit not replayed: got %q, want %q", got, "hello2你")
	}
	if !hc.win.ime.comp.active || hc.win.ime.comp.text != "hao" {
		t.Fatalf("DE-1 follow-up Preedit after queued IMECommit was killed: active=%v text=%q", hc.win.ime.comp.active, hc.win.ime.comp.text)
	}

	// Also verify queued Preedit("") -> IMECommit("A") when canAcceptSyncInput is false
	// (e.g. pending postEvent) replays cleanly in order without killing the follow-up commit.
	hc.win.pipeline.enqueuePostEvent(func() {})
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess1, Text: ""})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: sess1, FromComposition: false, Text: "A"})
	hc.SettleSync()
	if got := st.PeekText(); got != "hello2你A" || hc.win.ime.comp.active {
		t.Fatalf("DE-1 queued Preedit(\"\")->IMECommit failed: text=%q active=%v", got, hc.win.ime.comp.active)
	}

	// Reentrant ReplaceText + SelectText replay in same turn and report TextChangeIME.
	reenterAction = func(uint64) {
		hc.win.sendReplaceText(0, 6, "hi")
		hc.win.sendSelectText(0, 2)
	}
	st.SetSelection(CollapsedSelection(0)) // actual selection change triggers outbound SetTextInput
	hc.SettleSync()
	if got := st.PeekText(); got != "hi你A" || st.PeekSelection() != (TextSelection{Anchor: 0, Focus: 2}) {
		t.Fatalf("reentrant queued ReplaceText/SelectText mismatch: text=%q sel=%+v", got, st.PeekSelection())
	}
	if last := sink.sets[len(sink.sets)-1]; last == nil || last.ChangeCause != platform.TextChangeIME {
		t.Fatalf("expected TextChangeIME after ReplaceText/SelectText, got %+v", last)
	}

	// Stale pendingIMEInput must be discarded across focus change and external programmatic mutation.
	hc.win.enqueuePendingIMEInput(pendingIMEInput{
		op:      imeOpPreedit,
		session: sess1,
		preedit: platform.PreeditEvent{Session: sess1, Text: "stale1", SelStart: 6, SelEnd: 6, HasSelection: true},
	})
	focusEditableByID(t, hc, "ed2")
	if st2.PeekText() != "other" || hc.win.ime.comp.active {
		t.Fatalf("stale pendingIMEInput leaked across focus change: st2=%q active=%v", st2.PeekText(), hc.win.ime.comp.active)
	}

	// External mutation invalidates queued IME input on the same focused field via externalInvalidation.
	focusEditableByID(t, hc, "ed1")
	sessBack := hc.win.ime.session.id
	hc.win.sendPreedit("abc", 3)
	hc.win.enqueuePendingIMEInput(pendingIMEInput{
		op:      imeOpPreedit,
		session: sessBack,
		preedit: platform.PreeditEvent{Session: sessBack, Text: "stale2", SelStart: 6, SelEnd: 6, HasSelection: true},
	})
	st.SetText("reset2")
	hc.SettleSync()
	if hc.win.ime.comp.active || st.PeekText() != "reset2" {
		t.Fatalf("stale pendingIMEInput resurrected broken composition: active=%v text=%q", hc.win.ime.comp.active, st.PeekText())
	}

	// Becoming invisible clears Session to 0 and emits SetTextInput(nil); show() allocates a new Session.
	sessBeforeHide := hc.win.ime.session.id
	beforeHide := len(sink.sets)
	hc.win.hide()
	if len(sink.sets) <= beforeHide || sink.sets[len(sink.sets)-1] != nil {
		t.Fatalf("hide() must emit SetTextInput(nil), got %+v", sink.sets[beforeHide:])
	}
	if hc.win.ime.session.id != 0 || hc.win.ime.sync.syncDirty {
		t.Fatalf("hide() must clear session & syncDirty: session=%d dirty=%v", hc.win.ime.session.id, hc.win.ime.sync.syncDirty)
	}
	hc.win.show()
	hc.SettleSync()
	afterShow := sink.sets[len(sink.sets)-1]
	if afterShow == nil || afterShow.ID != "ed1" || afterShow.Session == 0 || afterShow.Session == sessBeforeHide {
		t.Fatalf("show() + SettleSync must allocate new Session: before=%d after=%+v", sessBeforeHide, afterShow)
	}
}

func TestIMEEmptyFieldPlaceholderOverlayFirstFrameP0AndMultiLineD3021(t *testing.T) {
	// 1. Single-line empty field + Placeholder: enter & exit composition.
	stSingle := NewTextFieldState("")
	hcSingle := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:       stSingle,
		LineLimits:  SingleLine(),
		Placeholder: "Type here...",
	}).ID("empty_sl").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	nidSL := focusEditableByID(t, hcSingle, "empty_sl")
	nSL := hcSingle.win.pipeline.tree.arena.resolve(nidSL)
	if nSL.cold.editable.placeholderPara == nil {
		t.Fatal("empty single-line field must build placeholderPara before composition")
	}
	hcSingle.win.sendPreedit("ni", 2)
	hcSingle.Frame()
	if nSL.cold.editable.placeholderPara != nil || nSL.cold.editable.preedit == nil || nSL.cold.editable.preedit.doc != "ni" {
		t.Fatalf("empty-field preedit mismatch: placeholder=%v preedit=%+v", nSL.cold.editable.placeholderPara, nSL.cold.editable.preedit)
	}
	if err := hcSingle.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch during empty-field preedit: %v", err)
	}
	hcSingle.win.sendPreedit("", 0)
	hcSingle.Frame()
	if nSL.cold.editable.placeholderPara == nil || nSL.cold.editable.preedit != nil {
		t.Fatal("exiting preedit on empty field must restore placeholderPara and clear preedit")
	}

	// 2. P0-1 regression: newly opened Overlay (ov.state was overlayInactive on first frame!)
	//    must resolve both single-line and multi-line EditableText on the very first frame.
	ovOpen := NewState(false)
	stOvSL := NewTextFieldState("first frame single")
	stOvML := NewTextFieldState("l0\nl1\nl2\nl3\nl4\nl5")
	ovMLCtrl := NewScrollController()
	hcP0 := newIMEHeadless(t, Func(func(cx *Cx) Element {
		children := []Element{Div().Style(NewStyle().Width(240).Height(40).Build())}
		if ovOpen.Get(cx) {
			children = append(children, Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Column(
						EditableText(EditableTextSpec{
							State:      stOvSL,
							LineLimits: SingleLine(),
						}).ID("ov_first_sl").Style(NewStyle().Width(180).Height(28).Build()),
						EditableText(EditableTextSpec{
							State:            stOvML,
							LineLimits:       MultiLine(2, 3),
							ScrollController: ovMLCtrl,
						}).ID("ov_first_ml").Style(NewStyle().Width(160).Build()),
					)
				},
			}))
		}
		return Column(children...)
	}), 280, 260)
	hcP0.Frame()
	ovOpen.Set(true)
	hcP0.Frame() // single frame immediately after opening overlay!
	nidOvSL, err := hcP0.win.pipeline.tree.lookupByID("ov_first_sl")
	if err != nil {
		t.Fatal(err)
	}
	nidOvML, err := hcP0.win.pipeline.tree.lookupByID("ov_first_ml")
	if err != nil {
		t.Fatal(err)
	}
	nOvSL := hcP0.win.pipeline.tree.arena.resolve(nidOvSL)
	nOvML := hcP0.win.pipeline.tree.arena.resolve(nidOvML)
	if !nOvSL.cold.editable.resolved || nOvSL.cold.editable.para == nil {
		t.Fatalf("P0-1: first-frame overlay single-line editable not resolved: resolved=%v para=%v", nOvSL.cold.editable.resolved, nOvSL.cold.editable.para)
	}
	if !nOvML.cold.editable.resolved || nOvML.cold.editable.blocks == nil || ovMLCtrl.Info().Max.Y <= 0 {
		t.Fatalf("P0-1: first-frame overlay multi-line editable not resolved: resolved=%v blocks=%v maxY=%v", nOvML.cold.editable.resolved, nOvML.cold.editable.blocks, ovMLCtrl.Info().Max.Y)
	}
	if err := hcP0.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch on first-frame overlay editable: %v", err)
	}

	// 3. Multi-line MaxRows D3021 committed-only Measure, Blocks.Clone isolation & scroll metrics.
	var sb strings.Builder
	for i := range 3 {
		fmt.Fprintf(&sb, "base line %d\n", i)
	}
	baseText := sb.String()
	stMulti := NewTextFieldState(baseText)
	ctrl := NewScrollController()
	hcMulti := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:            stMulti,
		LineLimits:       MultiLine(2, 4),
		Placeholder:      "Empty multi",
		ScrollController: ctrl,
	}).ID("ed_ml").Style(NewStyle().Width(160).Build()), 240, 240)
	nidML := focusEditableByID(t, hcMulti, "ed_ml")
	nML := hcMulti.win.pipeline.tree.arena.resolve(nidML)
	baseBounds := nML.bounds
	baseBlocksPtr := nML.cold.editable.blocks
	baseBlocksText := baseBlocksPtr.Text()

	longPreedit := strings.Repeat("preedit wrapped content ", 18)
	hcMulti.win.sendPreedit(longPreedit, len(longPreedit))
	if hcMulti.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("pure multi-line Preedit must NOT trigger hasLogicalWorkForDiscreteFlush")
	}
	hcMulti.Frame()
	if nML.bounds.Height != baseBounds.Height {
		t.Fatalf("D3021 violation: multi-line outer height changed during preedit: %v -> %v", baseBounds.Height, nML.bounds.Height)
	}
	if nML.cold.editable.blocks != baseBlocksPtr || baseBlocksPtr.Text() != baseBlocksText {
		t.Fatal("committed ec.blocks was mutated during multi-line preedit")
	}
	targetY := ctrl.Info().Max.Y
	scrollCtrlTo(hcMulti, ctrl, Point{Y: targetY})
	if ctrl.Offset().Y < targetY-1 {
		t.Fatalf("ScrollTo inside multi-line preedit clamped prematurely: off=%v want~=%v", ctrl.Offset().Y, targetY)
	}
	if err := hcMulti.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch during multi-line preedit: %v", err)
	}
	// Cancel preedit restores committed blocks with 0 reshapes.
	reshapedBefore, _ := baseBlocksPtr.Counts()
	hcMulti.win.sendPreedit("", 0)
	hcMulti.Frame()
	reshapedAfter, _ := baseBlocksPtr.Counts()
	if reshapedAfter != reshapedBefore || nML.cold.editable.preedit != nil {
		t.Fatalf("canceling preedit reshaped committed blocks or left preedit: %d->%d", reshapedBefore, reshapedAfter)
	}
}

func TestIMELifePhaseExitScopeAndBatchIsolationP1(t *testing.T) {
	// 1. P1-1: hide() -> CompositionController.CommitComposition(session) sends atomic IMECommit
	//    -> OnChange calls show() AND enqueues a postEvent -> postEvent MUST drain on exit!
	st := NewTextFieldState("a")
	var onChangeSeenVisible bool
	postRan := 0
	var hc *headlessCore
	hc = newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		LineLimits: SingleLine(),
		OnChange: func(_ *Cx, _ string) {
			onChangeSeenVisible = hc.win.isVisibleActive()
			hc.win.pipeline.enqueuePostEvent(func() { postRan++ })
			hc.win.show()
		},
	}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)

	commitSink := &spyIMECommitSink{}
	commitSink.onCommit = func(sess uint64) {
		hc.win.hide() // recursive hide must not deadlock
		hc.win.sendIMECommit(platform.IMECommitEvent{
			Session:         sess,
			FromComposition: true,
			Text:            "你",
		})
	}
	hc.win.setIMECaptureHook(commitSink)
	focusEditableByID(t, hc, "ed")
	sess1 := hc.win.ime.session.id

	hc.win.sendPreedit("ni", 2)
	hc.Frame()
	hc.win.hide()
	if onChangeSeenVisible {
		t.Fatal("isVisibleActive() must report false inside hide() commit callback")
	}
	if hc.win.hidden || st.PeekText() != "a你" || hc.win.ime.comp.active || hc.win.ime.lifeDepth != 0 {
		t.Fatalf("post-hide cancel state invalid: hidden=%v text=%q active=%v lifeDepth=%d",
			hc.win.hidden, st.PeekText(), hc.win.ime.comp.active, hc.win.ime.lifeDepth)
	}
	if len(commitSink.commitSessions) != 1 || commitSink.commitSessions[0] != sess1 {
		t.Fatalf("CommitComposition sessions = %+v, want [%d]", commitSink.commitSessions, sess1)
	}
	if postRan != 1 {
		t.Fatalf("P1-1: postEvent enqueued during canceled hide() stayed stranded: postRan=%d, want 1", postRan)
	}

	// 2. setActive(false) -> CommitComposition sends Preedit("") + IMECommit -> OnChange cancels deactivate.
	st2 := NewTextFieldState("b")
	var hc2 *headlessCore
	hc2 = newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st2,
		LineLimits: SingleLine(),
		OnChange: func(_ *Cx, _ string) {
			hc2.win.setActive(true)
		},
	}).ID("ed2").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	commitSink2 := &spyIMECommitSink{}
	commitSink2.onCommit = func(sess uint64) {
		hc2.win.sendPreeditEvent(platform.PreeditEvent{Session: sess, Text: ""})
		hc2.win.sendIMECommit(platform.IMECommitEvent{Session: sess, FromComposition: true, Text: "好"})
	}
	hc2.win.setIMECaptureHook(commitSink2)
	focusEditableByID(t, hc2, "ed2")
	hc2.win.sendPreedit("hao", 3)
	hc2.Frame()
	hc2.win.setActive(false)
	if !hc2.win.active || st2.PeekText() != "b好" {
		t.Fatalf("deactivate CommitComposition cancel failed: active=%v text=%q", hc2.win.active, st2.PeekText())
	}

	// 3. Sink without CompositionController (Wayland/X11/Web) defaults commitsCompositionOnBlur == false.
	stWay := NewTextFieldState("w")
	hcWay := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      stWay,
		LineLimits: SingleLine(),
	}).ID("way").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	waySink := &spyIMESink{} // does NOT implement platform.CompositionController
	hcWay.win.setIMECaptureHook(waySink)
	focusEditableByID(t, hcWay, "way")
	if hcWay.win.commitsCompositionOnBlur() {
		t.Fatal("sink without CompositionController must default commitsCompositionOnBlur=false")
	}
	hcWay.win.sendPreedit("discard", 7)
	hcWay.Frame()
	hcWay.win.setActive(false)
	if hcWay.win.active || hcWay.win.ime.comp.active || stWay.PeekText() != "w" {
		t.Fatalf("non-controller sink must discard on blur: active=%v comp=%v text=%q", hcWay.win.active, hcWay.win.ime.comp.active, stWay.PeekText())
	}

	// 4. Codex P1-1: App.Batch around hide() and Close() must emit ZERO outbound CommitComposition or SetTextInput!
	stBatch := NewTextFieldState("batch")
	hcBatch := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 EditableText(EditableTextSpec{State: stBatch, LineLimits: SingleLine()}).ID("b_ed").Style(NewStyle().Width(200).Height(32).Build()),
		Width:                260,
		Height:               100,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	batchSink := &spyIMECommitSink{}
	var closeBatchDepths []int
	batchSink.onSet = func(*platform.TextInput) {
		closeBatchDepths = append(closeBatchDepths, hcBatch.app.batchDepth)
	}
	hcBatch.win.setIMECaptureHook(batchSink)
	focusEditableByID(t, hcBatch, "b_ed")
	hcBatch.win.sendPreedit("inbatch", 7)
	hcBatch.Frame()

	setsBeforeBatch := len(batchSink.sets)
	commitsBeforeBatch := len(batchSink.commitSessions)
	hcBatch.app.Batch(func() {
		hcBatch.win.hide()
		hcBatch.Close()
	})
	if len(batchSink.sets) != setsBeforeBatch {
		t.Fatalf("P1-1: App.Batch hide()/Close() escaped SetTextInput: %d -> %d", setsBeforeBatch, len(batchSink.sets))
	}
	if len(batchSink.commitSessions) != commitsBeforeBatch {
		t.Fatalf("P1-1: App.Batch hide() escaped CommitComposition: %d -> %d", commitsBeforeBatch, len(batchSink.commitSessions))
	}
	for i, d := range closeBatchDepths {
		if d != 0 {
			t.Fatalf("SetTextInput call %d ran inside batchDepth=%d", i, d)
		}
	}

	// 5. Normal Close() outside App.Batch emits SetTextInput(nil) strictly at batchDepth == 0.
	stClose := NewTextFieldState("ok")
	hcClose := newHeadlessCore(corebridge.HeadlessConfig{
		Root:        EditableText(EditableTextSpec{State: stClose, LineLimits: SingleLine()}).ID("c_ed").Style(NewStyle().Width(200).Height(32).Build()),
		Width:       260,
		Height:      100,
		Scale:       1,
		ManualClock: true,
	})
	closeSink := &spyIMESink{}
	closeDepth := -1
	closeSink.onSet = func(ti *platform.TextInput) {
		if ti == nil {
			closeDepth = hcClose.app.batchDepth
		}
	}
	hcClose.win.setIMECaptureHook(closeSink)
	focusEditableByID(t, hcClose, "c_ed")
	hcClose.Close()
	if closeDepth != 0 {
		t.Fatalf("normal Close() SetTextInput(nil) batchDepth = %d, want 0", closeDepth)
	}
}

func TestIMESettleFocusDisabledPrunePasteAndSingleSelectionCallbackP1(t *testing.T) {
	// 1. P1-3: Disabling or hiding a composing field prunes focus and MUST discard (not commit) composition.
	for _, tc := range []struct {
		name string
		hide bool
	}{
		{name: "disabled", hide: false},
		{name: "hidden", hide: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState("base")
			blocked := NewState(false)
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				stBuilder := NewStyle().Width(200).Height(32)
				if blocked.Get(cx) && tc.hide {
					stBuilder = stBuilder.Hidden(true)
				}
				ed := EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).
					ID("ed").Style(stBuilder.Build())
				if blocked.Get(cx) && !tc.hide {
					ed = ed.Disabled(true)
				}
				return ed
			}), 260, 100)
			focusEditableByID(t, hc, "ed")
			hc.win.sendPreedit("uncommitted", 11)
			hc.Frame()
			blocked.Set(true)
			hc.SettleSync()
			if st.PeekText() != "base" || hc.win.ime.comp.active {
				t.Fatalf("P1-3 %s field committed composition on prune: text=%q active=%v", tc.name, st.PeekText(), hc.win.ime.comp.active)
			}
		})
	}

	// 2. P1-4: deliverPaste and async paste during active composition clear comp, rotate Session, and insert paste text.
	stPaste := NewTextFieldState("ab")
	hcPaste := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      stPaste,
		LineLimits: SingleLine(),
	}).ID("p_ed").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	pSink := &spyIMECommitSink{}
	hcPaste.win.setIMECaptureHook(pSink)
	focusEditableByID(t, hcPaste, "p_ed")
	sessBeforePaste := hcPaste.win.ime.session.id
	hcPaste.win.sendPreedit("comp", 4)
	hcPaste.Frame()
	hcPaste.win.deliverPaste(platform.PasteData{Text: "CLIP", HasText: true})
	hcPaste.SettleSync()
	if hcPaste.win.ime.comp.active || stPaste.PeekText() != "abCLIP" {
		t.Fatalf("P1-4 deliverPaste failed: active=%v text=%q", hcPaste.win.ime.comp.active, stPaste.PeekText())
	}
	if hcPaste.win.ime.session.id == sessBeforePaste || hcPaste.win.ime.session.id == 0 {
		t.Fatalf("P1-4 deliverPaste must rotate Session: %d -> %d", sessBeforePaste, hcPaste.win.ime.session.id)
	}
	if last := pSink.sets[len(pSink.sets)-1]; last == nil || last.ChangeCause != platform.TextChangeExternal {
		t.Fatalf("P1-4 deliverPaste ChangeCause = %+v, want TextChangeExternal", last)
	}

	// 3. P1-5: Programmatic Focus(other) followed immediately by sendText during composition
	//    must settle focus via prepareDiscreteInput and write to other, never the old field!
	stOld := NewTextFieldState("old")
	stNew := NewTextFieldState("new")
	hcP15 := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: stOld, LineLimits: SingleLine()}).ID("old_ed").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: stNew, LineLimits: SingleLine()}).ID("new_ed").Style(NewStyle().Width(200).Height(32).Build()),
	), 260, 140)
	focusEditableByID(t, hcP15, "old_ed")
	hcP15.win.sendPreedit("zh", 2)
	hcP15.Frame()
	nidNew, _ := hcP15.win.pipeline.tree.lookupByID("new_ed")
	hcP15.Focus(uint64(nidNew)) // pending focus intent, not settled yet!
	hcP15.win.sendText("X")     // hardware sendText must settle focus first!
	hcP15.SettleSync()
	if stNew.PeekText() != "newX" {
		t.Fatalf("P1-5: sendText after pending Focus(other) missed new field: old=%q new=%q", stOld.PeekText(), stNew.PeekText())
	}
	if strings.Contains(stOld.PeekText(), "X") {
		t.Fatalf("P1-5: sendText leaked into old field: old=%q", stOld.PeekText())
	}

	// 4. Codex P1-2: Clicking inside the SAME composing field must emit OnSelectionChange AT MOST ONCE;
	//    clicking a DIFFERENT field flushes old field's OnSelectionChange BEFORE blur/OnEditEnd.
	stSame := NewTextFieldState("hello world")
	stOther := NewTextFieldState("other")
	var sameSels []TextSelection
	var crossOrder []string
	hcClick := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stSame,
			LineLimits: SingleLine(),
			OnChange: func(_ *Cx, val string) {
				crossOrder = append(crossOrder, "change:"+val)
			},
			OnSelectionChange: func(_ *Cx, sel TextSelection) {
				sameSels = append(sameSels, sel)
				crossOrder = append(crossOrder, fmt.Sprintf("sel:%d", sel.Focus))
			},
			OnEditEnd: func(_ *Cx, ev EditEndEvent) {
				crossOrder = append(crossOrder, fmt.Sprintf("editEnd:%v", ev.Changed))
			},
		}).ID("same").Style(NewStyle().Width(240).Height(32).Build()),
		EditableText(EditableTextSpec{
			State:      stOther,
			LineLimits: SingleLine(),
		}).ID("other").Style(NewStyle().Width(240).Height(32).Build()),
	), 280, 140)
	nidSame := focusEditableByID(t, hcClick, "same")
	nidOther, _ := hcClick.win.pipeline.tree.lookupByID("other")
	hcClick.win.sendPreedit("!", 1)
	hcClick.Frame()
	sameSels = nil
	crossOrder = nil

	// Click near the left edge of the SAME field (offset 0, far from end of "hello world!").
	sameNode := hcClick.win.pipeline.tree.arena.resolve(nidSame)
	hcClick.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
		Position: Point{X: sameNode.bounds.X + 2, Y: sameNode.bounds.Y + 12},
	})
	hcClick.win.sendPointer(PointerEvent{
		Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary,
		Position: Point{X: sameNode.bounds.X + 2, Y: sameNode.bounds.Y + 12},
	})
	hcClick.SettleSync()
	if stSame.PeekText() != "hello world!" {
		t.Fatalf("same-field click did not commit preedit: %q", stSame.PeekText())
	}
	if len(sameSels) != 1 {
		t.Fatalf("P1-2: same-field click fired OnSelectionChange %d times (%+v), want 1", len(sameSels), sameSels)
	}
	if sameSels[0].Focus >= len(stSame.PeekText()) {
		t.Fatalf("P1-2: same-field click selection = %+v, want clicked offset near start", sameSels[0])
	}

	// Click DIFFERENT field: OnChange -> OnSelectionChange -> OnEditEnd strictly in order.
	hcClick.win.sendPreedit("?", 1)
	hcClick.Frame()
	crossOrder = nil
	otherNode := hcClick.win.pipeline.tree.arena.resolve(nidOther)
	hcClick.win.sendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
		Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
		Position: Point{X: otherNode.bounds.X + 8, Y: otherNode.bounds.Y + 12},
	})
	hcClick.SettleSync()
	wantCross := []string{"change:?hello world!", "sel:1", "editEnd:true"}
	if strings.Join(crossOrder, ",") != strings.Join(wantCross, ",") {
		t.Fatalf("P1-2 cross-field click order = %v, want %v", crossOrder, wantCross)
	}
}

func TestIMESessionProtocolAndChangeCauseMatrix(t *testing.T) {
	// 1. Anonymous fields (ID=="") switching focus allocate distinct non-zero Sessions with 0 nil jitter (P1-2).
	stA1 := NewTextFieldState("a1")
	stA2 := NewTextFieldState("a2")
	hcAnon := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: stA1, LineLimits: SingleLine()}).Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: stA2, LineLimits: SingleLine()}).Style(NewStyle().Width(200).Height(32).Build()),
	), 260, 120)
	anonSink := &spyIMECommitSink{}
	hcAnon.win.setIMECaptureHook(anonSink)
	root := hcAnon.win.pipeline.tree.rootNode()
	n1, n2 := root.children[0], root.children[1]
	hcAnon.Focus(uint64(n1.id))
	hcAnon.SettleSync()
	s1 := anonSink.sets[len(anonSink.sets)-1]
	beforeSwitch := len(anonSink.sets)
	hcAnon.Focus(uint64(n2.id))
	hcAnon.SettleSync()
	s2 := anonSink.sets[len(anonSink.sets)-1]
	if s1 == nil || s2 == nil || s1.ID != "" || s2.ID != "" || s1.Session == 0 || s2.Session == 0 || s1.Session == s2.Session {
		t.Fatalf("P1-2 anonymous switch sessions wrong: s1=%+v s2=%+v", s1, s2)
	}
	for i := beforeSwitch; i < len(anonSink.sets); i++ {
		if anonSink.sets[i] == nil {
			t.Fatalf("unexpected nil jitter on anonymous switch at %d", i)
		}
	}

	// 2. Dynamic AX ID change on same node keeps Session & composition alive (D4676 §1);
	//    swapping TextFieldState or flipping Multiline rotates Session with 0 nil jitter (D4679 §4 / Codex P2-1).
	idSig := NewState("field-a")
	stSwap1 := NewTextFieldState("one")
	stSwap2 := NewTextFieldState("two")
	useSecond := NewState(false)
	useMulti := NewState(false)
	hcDyn := newIMEHeadless(t, Func(func(cx *Cx) Element {
		st := stSwap1
		if useSecond.Get(cx) {
			st = stSwap2
		}
		limits := SingleLine()
		if useMulti.Get(cx) {
			limits = MultiLine(2, 4)
		}
		return EditableText(EditableTextSpec{
			State:      st,
			LineLimits: limits,
		}).ID(idSig.Get(cx)).Key("same-node").Style(NewStyle().Width(200).Height(32).Build())
	}), 260, 140)
	dynSink := &spyIMECommitSink{}
	hcDyn.win.setIMECaptureHook(dynSink)
	focusEditableByID(t, hcDyn, "field-a")
	sessA := dynSink.sets[len(dynSink.sets)-1].Session

	hcDyn.win.sendPreedit("nihao", 5)
	hcDyn.Frame()
	idSig.Set("field-b")
	hcDyn.SettleSync()
	if !hcDyn.win.ime.comp.active || hcDyn.win.ime.comp.text != "nihao" {
		t.Fatal("D4676: changing AX ID within same Session must NOT discard composition")
	}
	if last := dynSink.sets[len(dynSink.sets)-1]; last == nil || last.ID != "field-b" || last.Session != sessA {
		t.Fatalf("D4676: changing AX ID must preserve Session %d, got %+v", sessA, last)
	}

	// Cancel comp, then swap TextFieldState without comp -> new Session, 0 nil jitter (P2-1).
	hcDyn.win.sendPreedit("", 0)
	hcDyn.Frame()
	beforeSwap := len(dynSink.sets)
	useSecond.Set(true)
	hcDyn.SettleSync()
	for i := beforeSwap; i < len(dynSink.sets); i++ {
		if dynSink.sets[i] == nil {
			t.Fatalf("P2-1: state swap emitted nil reset jitter at %d", i)
		}
	}
	sessB := dynSink.sets[len(dynSink.sets)-1].Session
	if sessB == 0 || sessB == sessA {
		t.Fatalf("state swap must rotate Session: %d -> %d", sessA, sessB)
	}

	// Flipping Multiline rotates Session and discards active composition (D4679 §4).
	hcDyn.win.sendPreedit("ml", 2)
	hcDyn.Frame()
	useMulti.Set(true)
	hcDyn.SettleSync()
	sessC := dynSink.sets[len(dynSink.sets)-1].Session
	if hcDyn.win.ime.comp.active || sessC == 0 || sessC == sessB {
		t.Fatalf("D4679 §4 Multiline flip must discard comp and rotate Session: active=%v %d->%d", hcDyn.win.ime.comp.active, sessB, sessC)
	}

	// 3. Programmatic mutations: no-op without comp keeps Session; Edit(nil) & SetText(same) with comp rotate Session (P2-2).
	sessBeforeNoop := hcDyn.win.ime.session.id
	stSwap2.SetText("two")
	stSwap2.SetSelection(stSwap2.PeekSelection())
	stSwap2.Edit(nil)
	hcDyn.SettleSync()
	if hcDyn.win.ime.session.id != sessBeforeNoop {
		t.Fatalf("non-composing no-op mutated Session: %d -> %d", sessBeforeNoop, hcDyn.win.ime.session.id)
	}
	hcDyn.win.sendPreedit("breaking", 8)
	hcDyn.Frame()
	stSwap2.Edit(nil) // P2-2: Edit(nil) breaks active composition and rotates Session!
	hcDyn.SettleSync()
	if hcDyn.win.ime.comp.active || hcDyn.win.ime.session.id == sessBeforeNoop {
		t.Fatalf("P2-2: Edit(nil) must break active composition & rotate Session: active=%v %d->%d",
			hcDyn.win.ime.comp.active, sessBeforeNoop, hcDyn.win.ime.session.id)
	}

	// 4. Keyboard Mod+Z / Mod+Shift+Z keeps Session & reports TextChangeExternal.
	sessKey := hcDyn.win.ime.session.id
	hcDyn.win.sendText("X")
	hcDyn.SettleSync()
	mod := modKeyForOS(runtime.GOOS)
	hcDyn.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	hcDyn.SettleSync()
	if stSwap2.PeekText() != "two" || hcDyn.win.ime.session.id != sessKey {
		t.Fatalf("Mod+Z undo mismatch: text=%q sess=%d/%d", stSwap2.PeekText(), hcDyn.win.ime.session.id, sessKey)
	}
	if last := dynSink.sets[len(dynSink.sets)-1]; last == nil || last.ChangeCause != platform.TextChangeExternal {
		t.Fatalf("Mod+Z ChangeCause = %+v, want TextChangeExternal", last)
	}
	hcDyn.win.sendKey(KeyEvent{Key: "z", Modifiers: mod | ModifierShift})
	hcDyn.SettleSync()
	if stSwap2.PeekText() != "twoX" {
		t.Fatalf("Mod+Shift+Z redo mismatch: text=%q", stSwap2.PeekText())
	}
}

func TestIMEAtomicCommitPreeditBatchAndSessionReader(t *testing.T) {
	st := NewTextFieldState("hello 世界!")
	st.SetSelection(CollapsedSelection(len("hello 世")))
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		LineLimits: SingleLine(),
	}).ID("ed").Style(NewStyle().Width(260).Height(32).Build()), 320, 120)
	sink := &spyIMECommitSink{}
	hc.win.setIMECaptureHook(sink)
	focusEditableByID(t, hc, "ed")
	sess := hc.win.ime.session.id

	// 1. Wrong/zero session Preedit, IMECommit, IMESelect, IMEBatchEdit are all silently rejected.
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: 0, Text: "bad"})
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess + 999, Text: "bad"})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: 0, Text: "bad"})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: sess + 999, Text: "bad"})
	hc.win.sendIMESelect(platform.IMESelectEvent{Session: sess + 999, Start: 0, End: 2})
	if hc.win.ime.comp.active || st.PeekText() != "hello 世界!" {
		t.Fatalf("wrong/zero session mutated state: active=%v text=%q", hc.win.ime.comp.active, st.PeekText())
	}

	// 2. PreeditEvent with HasSelection=false hides composition caret (Wayland -1,-1) and
	//    HasReplaceRange on initial entry aligns selection base (Darwin reconversion).
	hc.win.sendPreeditEvent(platform.PreeditEvent{
		Session:         sess,
		Text:            "世界",
		HasSelection:    false,
		HasReplaceRange: true,
		ReplaceStart:    len("hello "),
		ReplaceEnd:      len("hello 世界"),
	})
	hc.Frame()
	if !hc.win.ime.comp.active || hc.win.ime.comp.hasSelection || st.PeekSelection() != (TextSelection{Anchor: len("hello "), Focus: len("hello 世界")}) {
		t.Fatalf("PreeditEvent HasSelection/HasReplaceRange wrong: comp=%+v sel=%+v", hc.win.ime.comp, st.PeekSelection())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch for HasSelection=false preedit: %v", err)
	}
	// Cancel reconversion preedit and reset selection.
	hc.win.sendPreeditEvent(platform.PreeditEvent{Session: sess, Text: ""})
	hc.Frame()

	// 3. IMECommit with DeleteBefore/DeleteAfter (including mid-UTF-8 byte counts -> rune-aligned!) + HasNextPreedit.
	st.SetSelection(CollapsedSelection(len("hello 世")))
	hc.win.sendIMECommit(platform.IMECommitEvent{
		Session:        sess,
		DeleteBefore:   1, // mid-byte inside '世' -> aligns back to start of '世'
		DeleteAfter:    1, // mid-byte inside '界' -> aligns forward to end of '界'
		Text:           "earth",
		HasNextPreedit: true,
		NextPreedit: platform.PreeditEvent{
			Session:      sess,
			Text:         "!",
			SelStart:     0,
			SelEnd:       1,
			HasSelection: true,
		},
	})
	hc.SettleSync()
	if st.PeekText() != "hello earth!" || !hc.win.ime.comp.active || hc.win.ime.comp.text != "!" {
		t.Fatalf("IMECommit DeleteBefore/DeleteAfter+NextPreedit wrong: text=%q active=%v preedit=%q",
			st.PeekText(), hc.win.ime.comp.active, hc.win.ime.comp.text)
	}

	// 4. IMECommit with HasReplaceRange replaces committed range atomically.
	hc.win.sendIMECommit(platform.IMECommitEvent{
		Session:         sess,
		FromComposition: true,
		HasReplaceRange: true,
		ReplaceStart:    0,
		ReplaceEnd:      5,
		Text:            "hi",
	})
	hc.SettleSync()
	if st.PeekText() != "hi earth!" || hc.win.ime.comp.active {
		t.Fatalf("IMECommit HasReplaceRange wrong: text=%q active=%v", st.PeekText(), hc.win.ime.comp.active)
	}

	// 5. IMEBatchEdit atomic rejection on bad step (session mismatch / unknown kind / invalid UTF-8 / negative delete).
	hc.win.sendIMEBatchEdit(platform.IMEBatchEditEvent{
		Session: sess,
		Ops: []platform.IMEBatchOp{
			{Kind: platform.IMEBatchOpCommit, Commit: platform.IMECommitEvent{Session: sess, Text: "SHOULD_NOT_APPLY"}},
			{Kind: platform.IMEBatchOpSelect, Select: platform.IMESelectEvent{Session: sess + 1, Start: 0, End: 1}},
		},
	})
	hc.win.sendIMEBatchEdit(platform.IMEBatchEditEvent{
		Session: sess,
		Ops: []platform.IMEBatchOp{
			{Kind: platform.IMEBatchOpCommit, Commit: platform.IMECommitEvent{Session: sess, Text: "SHOULD_NOT_APPLY"}},
			{Kind: platform.IMEBatchOpPreedit, Preedit: platform.PreeditEvent{Session: sess, Text: string([]byte{0xff})}},
		},
	})
	hc.win.sendIMEBatchEdit(platform.IMEBatchEditEvent{
		Session: sess,
		Ops: []platform.IMEBatchOp{
			{Kind: platform.IMEBatchOpCommit, Commit: platform.IMECommitEvent{Session: sess, DeleteBefore: -1, Text: "NO"}},
		},
	})
	if st.PeekText() != "hi earth!" {
		t.Fatalf("invalid IMEBatchEdit partially mutated text: %q", st.PeekText())
	}

	// Valid IMEBatchEdit applies Select -> Commit -> Preedit atomically,
	// and queued IMESelect + IMEBatchEdit (while postEvent pending) clone and replay cleanly.
	hc.win.sendIMESelect(platform.IMESelectEvent{Session: sess, Start: 0, End: 2})
	if st.PeekSelection() != (TextSelection{Anchor: 0, Focus: 2}) {
		t.Fatalf("sync IMESelect mismatch: %+v", st.PeekSelection())
	}
	hc.win.pipeline.enqueuePostEvent(func() {})
	hc.win.sendIMESelect(platform.IMESelectEvent{Session: sess, Start: 0, End: 2})
	batchClauses := []platform.PreeditClause{{Start: 0, End: 1, Style: platform.PreeditClauseSelected}}
	batchEv := platform.IMEBatchEditEvent{
		Session: sess,
		Ops: []platform.IMEBatchOp{
			{Kind: platform.IMEBatchOpSelect, Select: platform.IMESelectEvent{Session: sess, Start: 0, End: 2}},
			{Kind: platform.IMEBatchOpCommit, Commit: platform.IMECommitEvent{
				Session:        sess,
				Text:           "yo",
				HasNextPreedit: true,
				NextPreedit: platform.PreeditEvent{
					Session:      sess,
					Text:         "!",
					SelStart:     0,
					SelEnd:       1,
					HasSelection: true,
					Clauses:      batchClauses,
				},
			}},
			{Kind: platform.IMEBatchOpPreedit, Preedit: platform.PreeditEvent{
				Session:      sess,
				Text:         "~",
				SelStart:     1,
				SelEnd:       1,
				HasSelection: true,
				Clauses:      batchClauses,
			}},
		},
	}
	hc.win.sendIMEBatchEdit(batchEv)
	batchClauses[0].Start = 99 // mutating caller slice must not affect queued batch
	hc.SettleSync()
	if st.PeekText() != "yo earth!" || !hc.win.ime.comp.active || hc.win.ime.comp.text != "~" {
		t.Fatalf("queued IMEBatchEdit mismatch: text=%q active=%v preedit=%q", st.PeekText(), hc.win.ime.comp.active, hc.win.ime.comp.text)
	}
	// Direct sync IMEBatchEdit also succeeds when idle.
	hc.win.sendIMEBatchEdit(platform.IMEBatchEditEvent{
		Session: sess,
		Ops: []platform.IMEBatchOp{
			{Kind: platform.IMEBatchOpPreedit, Preedit: platform.PreeditEvent{Session: sess, Text: "~", SelStart: 1, SelEnd: 1, HasSelection: true}},
		},
	})
	hc.Frame()

	// 6. TextInputSessionReader & TextInputSessionRangeReader strict fail-closed verification.
	h := imePlanHandler{w: hc.win}
	if _, ok := platform.QueryTextState(h, 0); ok {
		t.Fatal("QueryTextState(0) must fail closed")
	}
	if _, ok := platform.QueryTextState(h, sess+1); ok {
		t.Fatal("QueryTextState(wrong) must fail closed")
	}
	ts, ok := platform.QueryTextState(h, sess)
	if !ok || ts.Text != "yo~ earth!" || ts.MarkStart != 2 || ts.MarkEnd != 3 {
		t.Fatalf("QueryTextState(sess) = (%+v, %v)", ts, ok)
	}
	if _, _, _, _, ok := platform.QueryTextRect(h, sess+1, 0, 2); ok {
		t.Fatal("QueryTextRect(wrong) must fail closed")
	}
	x, y, rw, rh, ok := platform.QueryTextRect(h, sess, 0, 2)
	if !ok || rw <= 0 || rh <= 0 {
		t.Fatalf("QueryTextRect(sess) = (%v,%v,%v,%v,%v)", x, y, rw, rh, ok)
	}
	if _, _, _, ok := platform.QueryTextRectRange(h, sess+1, 0, 2); ok {
		t.Fatal("QueryTextRectRange(wrong) must fail closed")
	}
	if box, f, l, ok := platform.QueryTextRectRange(h, sess, 0, 2); !ok || f != 0 || l != 2 || box.W <= 0 {
		t.Fatalf("QueryTextRectRange(sess) = (%+v,%d,%d,%v)", box, f, l, ok)
	}
	if idx := platform.QueryTextIndexAt(h, sess+1, x+1, y+1); idx != -1 {
		t.Fatalf("QueryTextIndexAt(wrong) = %d, want -1", idx)
	}
	if idx := platform.QueryTextIndexAt(h, sess, x+1, y+1); idx < 0 {
		t.Fatalf("QueryTextIndexAt(sess) = %d, want >= 0", idx)
	}

	// 7. allocIMESession fail-closed at math.MaxUint64 without wrapping.
	saved := nextIMESession.Swap(math.MaxUint64)
	defer nextIMESession.Store(saved)
	if got := allocIMESession(); got != 0 {
		t.Fatalf("allocIMESession at MaxUint64 = %d, want 0 (fail-closed)", got)
	}
}

func TestIMESecureZeroPlaintextDarwinIMECommitAndL0Guard(t *testing.T) {
	secFlag := NewState(true)
	st := NewTextFieldState("s3cret")
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		return WithSemantics(
			NewSemantics().Secure(secFlag.Get(cx)).Build(),
			EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
			}).ID("pwd").Style(NewStyle().Width(200).Height(32).Build()),
		)
	}), 260, 100)

	sink := &spyIMECommitSink{}
	hc.win.setIMECaptureHook(sink)
	nid := focusEditableByID(t, hc, "pwd")

	last := sink.sets[len(sink.sets)-1]
	if last == nil || !last.Secure || last.Session == 0 || last.TextRev != 0 || last.Text != "" || last.SelStart != 0 || last.SelEnd != 0 || last.CaretH != 0 {
		t.Fatalf("Secure SetTextInput mismatch: %+v", last)
	}
	secSess := last.Session
	if platform.ActiveIMESession(last) != 0 {
		t.Fatal("platform.ActiveIMESession must return 0 for Secure TextInput")
	}

	// TextState sets MarkStart=-1, MarkEnd=-1 so axplan.TargetIsComposing is false.
	ts, ok := hc.win.imeTextState()
	if !ok || ts.Text != "" || ts.MarkStart != -1 || ts.MarkEnd != -1 {
		t.Fatalf("Secure TextState = (%+v, %v)", ts, ok)
	}
	if axplan.TargetIsComposing("pwd", imePlanHandler{w: hc.win}, "pwd") {
		t.Fatal("axplan.TargetIsComposing must be false for Secure field")
	}

	// Preedit, composition/replace/delete IMECommit, ReplaceText, SelectText, geometry queries all refused.
	hc.win.sendPreedit("leak", 4)
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: secSess, FromComposition: true, Text: "X"})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: secSess, DeleteBefore: 1, Text: "X"})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: secSess, HasReplaceRange: true, ReplaceStart: 0, ReplaceEnd: 1, Text: "X"})
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: secSess, Text: "X", HasNextPreedit: true, NextPreedit: platform.PreeditEvent{Session: secSess, Text: "a"}})
	hc.win.sendReplaceText(0, 1, "X")
	hc.win.sendSelectText(0, 3)
	if hc.win.ime.comp.active || st.PeekText() != "s3cret" {
		t.Fatalf("Secure field mutated by disallowed IME ops: comp=%v text=%q", hc.win.ime.comp.active, st.PeekText())
	}
	if _, _, _, _, ok := hc.win.imeTextRectFor(secSess, 0, 3); ok {
		t.Fatal("Secure TextRectFor must return ok=false")
	}
	if _, _, _, ok := hc.win.imeTextRectRangeFor(secSess, 0, 3); ok {
		t.Fatal("Secure TextRectRangeFor must return ok=false")
	}
	if idx := hc.win.imeTextIndexAtFor(secSess, 20, 10); idx != -1 {
		t.Fatalf("Secure TextIndexAtFor = %d, want -1", idx)
	}
	anchor, aok := hc.win.imeAnchorRect()
	if !aok || anchor.Width != last.W || anchor.Height != last.H {
		t.Fatalf("Secure IMEAnchorRect = (%+v, %v)", anchor, aok)
	}
	if txt, _, _, fok := hc.FieldText("pwd"); fok || txt != "" {
		t.Fatalf("Secure FieldText leaked: (%q, %v)", txt, fok)
	}
	info, err := hc.Inspect("pwd")
	if err != nil || info.Text == nil || !info.Text.Redacted || info.Text.Content != "" {
		t.Fatalf("Secure Inspect leaked: err=%v text=%+v", err, info.Text)
	}

	// Darwin password typing hard contract: non-composing plain IMECommit succeeds on Secure field!
	hc.win.sendIMECommit(platform.IMECommitEvent{Session: secSess, FromComposition: false, Text: "!"})
	hc.SettleSync()
	if st.PeekText() != "s3cret!" {
		t.Fatalf("Darwin Secure plain IMECommit failed: got %q, want %q", st.PeekText(), "s3cret!")
	}
	if last := sink.sets[len(sink.sets)-1]; last.TextRev != 0 || last.Text != "" || last.ChangeCause != platform.TextChangeNone {
		t.Fatalf("Secure SetTextInput leaked side channel after typing: %+v", last)
	}

	// Dynamic Secure toggle false -> composing -> true rotates Session and discards composition.
	secFlag.Set(false)
	hc.SettleSync()
	sessPlain := hc.win.ime.session.id
	if sessPlain == 0 || sessPlain == secSess {
		t.Fatalf("toggling Secure=false must allocate new Session: %d -> %d", secSess, sessPlain)
	}
	hc.win.sendPreedit("abc", 3)
	hc.Frame()
	if !hc.win.isIMEComposingNode(nid) {
		t.Fatal("expected composing after Secure=false")
	}
	secFlag.Set(true)
	hc.SettleSync()
	if hc.win.ime.comp.active || hc.win.ime.session.id == sessPlain || hc.win.ime.session.id == 0 {
		t.Fatalf("toggling Secure=true must discard comp & rotate Session: active=%v %d->%d",
			hc.win.ime.comp.active, sessPlain, hc.win.ime.session.id)
	}

	// L0 guard blocks L1/L1.5/L5 Tab while composing, but never blocks :200 fault-modal Escape preempt.
	stK := NewTextFieldState("abc")
	keyDownCalls := 0
	hcKey := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: stK, LineLimits: SingleLine()}).ID("k1").OnKeyDown(func(*Cx, KeyEvent) bool {
			keyDownCalls++
			return true
		}).Style(NewStyle().Width(200).Height(32).Build()),
		Div().Focusable(true).ID("k2").Style(NewStyle().Width(100).Height(30).Build()),
	), 260, 120)
	nidK1 := focusEditableByID(t, hcKey, "k1")
	hcKey.win.sendPreedit("composing", 9)
	hcKey.Frame()
	hcKey.win.sendKey(KeyEvent{Key: KeyTab})
	hcKey.win.sendKey(KeyEvent{Key: KeyBackspace})
	hcKey.SettleSync()
	if keyDownCalls != 0 || hcKey.FocusedNode() != uint64(nidK1) || stK.PeekText() != "abc" {
		t.Fatalf("L0 guard failed: keyDown=%d focus=%d text=%q", keyDownCalls, hcKey.FocusedNode(), stK.PeekText())
	}

	modalOpen := NewState(true)
	dismissed := 0
	hcFault := newIMEHeadless(t, Func(func(cx *Cx) Element {
		if !modalOpen.Get(cx) {
			return Div().Style(NewStyle().Width(200).Height(100).Build())
		}
		return Overlay(OverlaySpec{
			Modal: true,
			OnDismiss: func(*Cx) {
				dismissed++
				modalOpen.Set(false)
			},
			Content: func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { panic("modal boom") },
					func(error, func()) Element {
						return EditableText(EditableTextSpec{
							State:      NewTextFieldState(""),
							LineLimits: SingleLine(),
						}).ID("fault_ed").Style(NewStyle().Width(180).Height(32).Build())
					},
				)
			},
		})
	}), 280, 200)
	nidFault := focusEditableByID(t, hcFault, "fault_ed")
	hcFault.win.sendPreedit("stuck", 5)
	hcFault.Frame()
	if !hcFault.win.isIMEComposingNode(nidFault) {
		t.Fatal("expected fault modal editable to be composing")
	}
	hcFault.win.sendKey(KeyEvent{Key: KeyEscape})
	hcFault.SettleSync()
	if dismissed != 1 || hcFault.ModalActive() {
		t.Fatalf("L0 must not block fault-modal Escape preempt: dismissed=%d modal=%v", dismissed, hcFault.ModalActive())
	}
}

func TestIMEQueryCacheGuardsScrollFallbackAndD3612Branches(t *testing.T) {
	// 1. Single-line CRLF + clauses inline/heap cap (4/5/<=4) + P2-1 preedit committedScrollX in queryCache.
	stSL := NewTextFieldState("a\r\nb")
	stSL.SetSelection(CollapsedSelection(len("a\r\nb")))
	hcSL := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      stSL,
		LineLimits: SingleLine(),
	}).ID("sl").Style(NewStyle().Width(120).Height(32).Build()), 200, 100)
	nidSL := focusEditableByID(t, hcSL, "sl")
	nSL := hcSL.win.pipeline.tree.arena.resolve(nidSL)

	srcClauses := []platform.PreeditClause{
		{Start: 6, End: 8, Style: platform.PreeditClauseRaw},
		{Start: 0, End: 3, Style: platform.PreeditClauseSelected},
		{Start: 0, End: 0, Style: platform.PreeditClauseRaw},
		{Start: 1, End: 2, Style: platform.PreeditClauseRaw},
		{Start: 2, End: 5, Style: platform.PreeditClauseConverted},
		{Start: 5, End: 6, Style: platform.PreeditClauseRaw},
		{Start: 8, End: 9, Style: platform.PreeditClauseRaw},
	}
	hcSL.win.sendPreeditWithClauses("123456789", 0, 3, srcClauses)
	srcClauses[0].Start = 99
	if got := hcSL.win.ime.comp.clauses(); len(got) != 5 || hcSL.win.ime.comp.heapClauses == nil || got[1].Start != 3 || got[1].End != 5 {
		t.Fatalf("5-clause normalization/heap fallback wrong: %+v heap=%v", got, hcSL.win.ime.comp.heapClauses)
	}
	hcSL.win.sendPreeditWithClauses("1234", 1, 3, []platform.PreeditClause{{Start: 3, End: 1}})
	if len(hcSL.win.ime.comp.clauses()) != 0 {
		t.Fatalf("all-invalid clauses must normalize to 0, got %+v", hcSL.win.ime.comp.clauses())
	}
	hcSL.Frame()

	// P2-1: Long single-line preedit scrolls horizontally; buildQueryLayoutFromCache must use ec.preedit.committedScrollX.
	longP := strings.Repeat("W", 40)
	hcSL.win.sendPreedit(longP, len(longP))
	hcSL.Frame()
	if nSL.cold.editable.preedit == nil || nSL.cold.editable.preedit.committedScrollX <= 0 {
		t.Fatalf("expected positive preedit committedScrollX, got %+v", nSL.cold.editable.preedit)
	}
	// Mutate preedit text without running Frame so query hits queryCache and uses preedit.committedScrollX.
	hcSL.win.sendPreedit(longP+"!", len(longP)+1)
	if box, _, _, ok := hcSL.win.imeTextRectRange(len("a\r\nb")+len(longP), len("a\r\nb")+len(longP)+1); !ok || box.W <= 0 {
		t.Fatalf("P2-1 preedit queryCache rect failed: (%+v, %v)", box, ok)
	}

	// P2-4 & P2-5: Table-driven canWriteIMEQueryCache guard matrix covering all forbidden states!
	guardCases := []struct {
		name  string
		setup func() func()
	}{
		{"producingFrame", func() func() {
			hcSL.win.pipeline.producingFrame = true
			return func() { hcSL.win.pipeline.producingFrame = false }
		}},
		{"verifyOnly", func() func() {
			hcSL.win.pipeline.verifyOnly = true
			return func() { hcSL.win.pipeline.verifyOnly = false }
		}},
		{"isVerifyReadOnly", func() func() {
			prev := hcSL.app.phase
			hcSL.app.phase = phaseVerifyReadOnly
			return func() { hcSL.app.phase = prev }
		}},
		{"inPlatformSync", func() func() {
			hcSL.win.ime.sync.inPlatformSync = true
			return func() { hcSL.win.ime.sync.inPlatformSync = false }
		}},
		{"batchDepth", func() func() {
			hcSL.app.batchDepth++
			return func() { hcSL.app.batchDepth-- }
		}},
		{"hidden", func() func() {
			hcSL.win.hidden = true
			return func() { hcSL.win.hidden = false }
		}},
		{"inactive", func() func() {
			hcSL.win.active = false
			return func() { hcSL.win.active = true }
		}},
	}
	for _, tc := range guardCases {
		t.Run("queryCacheGuard/"+tc.name, func(t *testing.T) {
			hcSL.win.ime.queryCache.clear()
			restore := tc.setup()
			defer restore()
			if hcSL.win.canWriteIMEQueryCache() {
				t.Fatalf("canWriteIMEQueryCache must be false under %s", tc.name)
			}
			_, _, _, _ = hcSL.win.imeTextRectRange(0, 4)
			if hcSL.win.ime.queryCache.valid {
				t.Fatalf("query wrote queryCache under %s", tc.name)
			}
		})
	}
	// Hidden/inactive liveIMEQueryNode & session queries must fail closed (P2-4).
	hcSL.win.hidden = true
	if _, ok := hcSL.win.imeTextState(); ok {
		t.Fatal("P2-4: hidden window imeTextState must return ok=false")
	}
	if _, ok := hcSL.win.imeTextStateFor(hcSL.win.ime.session.id); ok {
		t.Fatal("P2-4: hidden window imeTextStateFor must return ok=false")
	}
	hcSL.win.hidden = false

	// Fallback from 5 clauses back to <= 4 releases heapClauses.
	hcSL.win.sendPreeditWithClauses("abcd", 0, 2, []platform.PreeditClause{
		{Start: 0, End: 1, Style: platform.PreeditClauseRaw},
		{Start: 1, End: 2, Style: platform.PreeditClauseSelected},
		{Start: 2, End: 3, Style: platform.PreeditClauseConverted},
		{Start: 3, End: 4, Style: platform.PreeditClauseRaw},
	})
	if hcSL.win.ime.comp.heapClauses != nil || len(hcSL.win.ime.comp.clauses()) != 4 {
		t.Fatalf("fallback to <=4 clauses must release heapClauses")
	}
	hcSL.Frame()

	// P2-3: Hit fallbackMainTreeIMELayout for single-line (with & without preedit) and multi-line (with & without preedit).
	ecSL := nSL.cold.editable
	envSL := hcSL.win.pipeline.textLayoutEnv(ecSL.textScaleFixed)
	if ql, ok := hcSL.win.fallbackMainTreeIMELayout(ecSL, stSL, &hcSL.win.ime.comp, 1, false, false, envSL); !ok || ql.para == nil {
		t.Fatalf("fallbackMainTreeIMELayout(single+preedit) = (%+v, %v)", ql, ok)
	}
	if ql, ok := hcSL.win.fallbackMainTreeIMELayout(ecSL, stSL, nil, 1, false, false, envSL); !ok || ql.para == nil {
		t.Fatalf("fallbackMainTreeIMELayout(single) = (%+v, %v)", ql, ok)
	}

	// 2. Multi-line soft-wrapped + hard line breaks: hit nextMultiLineBreakEnd (soft line, next para, doc end)
	//    and fallbackMainTreeIMELayout (multi + preedit / multi committed).
	outerCtrl := NewScrollController()
	stML := NewTextFieldState(strings.Repeat("wrap ", 10) + "\ncd\nef")
	stML.SetSelection(CollapsedSelection(0))
	hcML := newIMEHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			EditableText(EditableTextSpec{
				State:      stML,
				LineLimits: MultiLine(4, 8),
			}).ID("ml").Style(NewStyle().Width(120).Build()),
			Div().Style(NewStyle().Width(120).Height(300).Build()),
		),
	}).Style(NewStyle().Width(160).Height(150).Build()), 220, 200)
	nidML := focusEditableByID(t, hcML, "ml")
	nML := hcML.win.pipeline.tree.arena.resolve(nidML)
	hcML.win.sendPreeditWithClauses("XY", 0, 2, nil)
	hcML.Frame()

	ecML := nML.cold.editable
	envML := hcML.win.pipeline.textLayoutEnv(ecML.textScaleFixed)
	if ql, ok := hcML.win.fallbackMainTreeIMELayout(ecML, stML, &hcML.win.ime.comp, 1, false, true, envML); !ok || ql.blocks == nil {
		t.Fatalf("fallbackMainTreeIMELayout(multi+preedit) = (%+v, %v)", ql, ok)
	}
	if ql, ok := hcML.win.fallbackMainTreeIMELayout(ecML, stML, nil, 1, false, true, envML); !ok || ql.blocks == nil {
		t.Fatalf("fallbackMainTreeIMELayout(multi) = (%+v, %v)", ql, ok)
	}
	// Hit nextMultiLineBreakEnd soft-wrap branch directly as well as paragraph-break and doc-end branches.
	p0, p0Start, _ := ecML.preedit.blocks.Paragraph(0)
	if len(p0.Lines) < 2 {
		t.Fatalf("expected wrapped first paragraph, got %d lines", len(p0.Lines))
	}
	if got := nextMultiLineBreakEnd(ecML.preedit.blocks, 0, 0, p0, p0Start, len(ecML.preedit.doc)); got != p0Start+p0.Lines[1].Start {
		t.Fatalf("nextMultiLineBreakEnd(soft wrap) = %d, want %d", got, p0Start+p0.Lines[1].Start)
	}
	lastParaIdx := ecML.preedit.blocks.Paragraphs() - 1
	pLast, pLastStart, _ := ecML.preedit.blocks.Paragraph(lastParaIdx)
	if got := nextMultiLineBreakEnd(ecML.preedit.blocks, lastParaIdx, len(pLast.Lines)-1, pLast, pLastStart, len(ecML.preedit.doc)); got != len(ecML.preedit.doc) {
		t.Fatalf("nextMultiLineBreakEnd(doc end) = %d, want %d", got, len(ecML.preedit.doc))
	}

	// Walk full multi-line document via TextRectRange without stalling.
	stDoc, _ := hcML.win.imeTextState()
	pos := 0
	for steps := 0; pos < len(stDoc.Text); steps++ {
		if steps > 32 {
			t.Fatalf("multi-line TextRectRange did not converge within 32 steps")
		}
		_, first, last, rok := hcML.win.imeTextRectRange(pos, len(stDoc.Text))
		if !rok || first != pos || last <= pos {
			t.Fatalf("multi-line TextRectRange stalled at pos=%d: (%d,%d,%v)", pos, first, last, rok)
		}
		pos = last
	}

	// Ancestor scroll updates window-coordinate projection live.
	rBefore, _, _, _ := hcML.win.imeTextRectRange(0, 2)
	scrollCtrlTo(hcML, outerCtrl, Point{Y: 20})
	rAfter, _, _, _ := hcML.win.imeTextRectRange(0, 2)
	if rAfter.Y >= rBefore.Y-15 {
		t.Fatalf("ancestor scroll did not shift TextRectRange Y: %v -> %v", rBefore.Y, rAfter.Y)
	}
	if hit := hcML.win.imeTextIndexAt(rAfter.X+2, rAfter.Y+2); hit < 0 || hit > len(stDoc.Text) {
		t.Fatalf("TextIndexAt = %d, want in [0,%d]", hit, len(stDoc.Text))
	}
	if hit := hcML.win.imeTextIndexAt(-10, -10); hit != -1 {
		t.Fatalf("TextIndexAt outside = %d, want -1", hit)
	}
}

func TestIMEM25EditorSeamSymbols(t *testing.T) {
	// Compile-time & behavioral contract check for M2.5-editor's 3 Pre-Flight symbols.
	checkSeam := func(
		func(*TextFieldState),
		func(*Window, platform.PreeditEvent),
		func(*TextFieldState, *imeComposition) (int, text.Affinity),
	) {
	}
	checkSeam(
		(*TextFieldState).onProgrammaticMutation,
		(*Window).dispatchPreeditEvent,
		imeCaretAnchor,
	)
	st := NewTextFieldState("hello")
	st.SetSelection(TextSelection{Anchor: 1, Focus: 4})
	if off, aff := imeCaretAnchor(st, nil); off != 4 || aff != text.AffinityStrong {
		t.Fatalf("imeCaretAnchor(non-composing) = (%d, %v), want (4, Strong)", off, aff)
	}
	comp := &imeComposition{active: true, text: "abc", selStart: 1, selEnd: 2}
	if off, aff := imeCaretAnchor(st, comp); off != 3 || aff != text.AffinityStrong {
		t.Fatalf("imeCaretAnchor(composing) = (%d, %v), want (3, Strong)", off, aff)
	}
	if off, aff := imeCaretAnchor(nil, nil); off != 0 || aff != text.AffinityStrong {
		t.Fatalf("imeCaretAnchor(nil) = (%d, %v), want (0, Strong)", off, aff)
	}
	_ = time.Second
}
