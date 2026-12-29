package core

import (
	"fmt"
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
	sets         []*platform.TextInput
	commitOnBlur bool
	onSet        func(*platform.TextInput)
	onCommit     func()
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

func (s *spyIMESink) CommitsCompositionOnBlur() bool { return s.commitOnBlur }

type spyIMECommitSink struct {
	spyIMESink
}

func (s *spyIMECommitSink) CommitComposition() {
	if s.onCommit != nil {
		s.onCommit()
	}
}

// imePlanHandler adapts *Window to platform.Handler + TextInputFocusHandler for
// direct axplan.TargetIsComposing verification.
type imePlanHandler struct {
	platform.Handler
	w *Window
}

func (h imePlanHandler) TextInputFocused(id string) bool { return h.w.imeTextInputFocused(id) }
func (h imePlanHandler) TextState() (platform.TextState, bool) {
	return h.w.imeTextState()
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

func TestIMESyncAfterCommitOutsideBatchAndSkipPaintSilent(t *testing.T) {
	st := NewTextFieldState("hello")
	st2 := NewTextFieldState("other")
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed1").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: st2, LineLimits: SingleLine()}).ID("ed2").Style(NewStyle().Width(200).Height(32).Build()),
	), 320, 200)

	var seenBatchDepth []int
	var reenterAction func()
	sink := &spyIMESink{
		commitOnBlur: true,
		onSet: func(*platform.TextInput) {
			seenBatchDepth = append(seenBatchDepth, hc.app.batchDepth)
			if reenterAction != nil {
				fn := reenterAction
				reenterAction = nil
				fn()
			}
		},
	}
	hc.win.setIMECaptureHook(sink)
	nid1 := focusEditableByID(t, hc, "ed1")

	if len(sink.sets) == 0 || sink.sets[len(sink.sets)-1] == nil || sink.sets[len(sink.sets)-1].ID != "ed1" {
		t.Fatalf("expected outbound SetTextInput for ed1, got %+v", sink.sets)
	}
	for i, d := range seenBatchDepth {
		if d != 0 {
			t.Fatalf("SetTextInput call %d ran inside batchDepth=%d, want 0", i, d)
		}
	}

	// Verify runSyncFrame exit (paint_phase.go:207) also syncs outside batchDepth.
	beforeCount := len(sink.sets)
	st.SetText("hello2")
	hc.win.pipeline.runSyncFrame(hc.win.pipeline.rootEl, 320, 200, 1)
	if len(sink.sets) != beforeCount+1 || sink.sets[len(sink.sets)-1].Text != "hello2" {
		t.Fatalf("runSyncFrame did not sync SetTextInput: count %d->%d", beforeCount, len(sink.sets))
	}
	if seenBatchDepth[len(seenBatchDepth)-1] != 0 {
		t.Fatalf("runSyncFrame SetTextInput ran inside batchDepth=%d", seenBatchDepth[len(seenBatchDepth)-1])
	}

	// skipPaint frame (via prepareDiscreteInput) must emit 0 SetTextInput calls.
	beforeSkip := len(sink.sets)
	hc.win.pipeline.tree.markDirty(hc.win.pipeline.tree.arena.resolve(nid1), dirtyStyle)
	hc.win.app.Batch(func() {
		hc.win.pipeline.executeFramePipeline(hc.win.app, true)
	})
	if len(sink.sets) != beforeSkip {
		t.Fatalf("skipPaint emitted %d SetTextInput calls, want 0", len(sink.sets)-beforeSkip)
	}
	hc.SettleSync()

	// inPlatformSync drops empty Preedit echo and queues non-empty reentrant IME input
	// (Preedit, Text, ReplaceText, SelectText) for same-turn drain.
	reenterAction = func() {
		hc.win.sendPreedit("", 0)   // empty echo dropped
		hc.win.sendPreedit("ni", 2) // non-empty queued with 5-field identity
		hc.win.sendText("你")        // queued behind preedit with matching epoch
	}
	st.SetSelection(CollapsedSelection(len(st.PeekText())))
	hc.SettleSync()
	if got := st.PeekText(); got != "hello2你" {
		t.Fatalf("reentrant queued IME input not drained in same turn: got %q, want %q", got, "hello2你")
	}
	reenterAction = func() {
		hc.win.sendReplaceText(0, 6, "hi")
		hc.win.sendSelectText(0, 2)
	}
	st.SetSelection(CollapsedSelection(len(st.PeekText())))
	hc.SettleSync()
	if got := st.PeekText(); got != "hi你" || st.PeekSelection() != (TextSelection{Anchor: 0, Focus: 2}) {
		t.Fatalf("reentrant queued ReplaceText/SelectText mismatch: text=%q sel=%+v", got, st.PeekSelection())
	}

	// Stale pendingIMEInput must be discarded across focus change and programmatic reset (epoch mismatch).
	hc.win.enqueuePendingIMEInput(imeOpPreedit, "stale1", 6, 6, 0, 0, nil)
	st.SetText("reset") // bumps appChangeSeq & epoch if composing; change focusSeq too
	focusEditableByID(t, hc, "ed2")
	if st2.PeekText() != "other" || hc.win.ime.comp.active {
		t.Fatalf("stale pendingIMEInput leaked across focus change: st2=%q active=%v", st2.PeekText(), hc.win.ime.comp.active)
	}

	// Epoch mismatch on same focused field also drops queued pendingIMEInput.
	focusEditableByID(t, hc, "ed1")
	hc.win.sendPreedit("abc", 3)
	hc.win.enqueuePendingIMEInput(imeOpPreedit, "stale2", 6, 6, 0, 0, nil)
	st.SetText("reset2") // discards comp & bumps epoch!
	hc.SettleSync()
	if hc.win.ime.comp.active || st.PeekText() != "reset2" {
		t.Fatalf("stale pendingIMEInput resurrected broken composition: active=%v text=%q", hc.win.ime.comp.active, st.PeekText())
	}

	// Becoming invisible clears platform TextInput(nil) and syncDirty.
	beforeHide := len(sink.sets)
	hc.win.hide()
	if len(sink.sets) <= beforeHide || sink.sets[len(sink.sets)-1] != nil {
		t.Fatalf("hide() must emit SetTextInput(nil), got %+v", sink.sets[beforeHide:])
	}
	if hc.win.ime.sync.syncDirty {
		t.Fatal("syncDirty must be cleared after emitting SetTextInput(nil)")
	}
	hc.win.show()
	hc.SettleSync()
	if sink.sets[len(sink.sets)-1] == nil || sink.sets[len(sink.sets)-1].ID != "ed1" {
		t.Fatalf("show() + SettleSync must re-publish ed1, got %+v", sink.sets[len(sink.sets)-1])
	}
}

func TestIMEEmptyFieldPlaceholderAndMultiLineBlocksCloneD3021(t *testing.T) {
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
	if nSL.cold.editable.placeholderPara != nil {
		t.Fatal("placeholderPara must be hidden (nil) during active preedit (editable_text.go:506)")
	}
	if nSL.cold.editable.preedit == nil || nSL.cold.editable.preedit.doc != "ni" {
		t.Fatalf("expected active preedit layout for \"ni\", got %+v", nSL.cold.editable.preedit)
	}
	if err := hcSingle.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch during empty-field preedit: %v", err)
	}
	hcSingle.win.sendPreedit("", 0)
	hcSingle.Frame()
	if nSL.cold.editable.placeholderPara == nil || nSL.cold.editable.preedit != nil {
		t.Fatal("exiting preedit on empty field must restore placeholderPara and clear preedit")
	}
	if err := hcSingle.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch after exiting empty-field preedit: %v", err)
	}

	// 2. Multi-line MaxRows(8) D3021 committed-only Measure, Blocks.Clone isolation,
	//    internal scroll metrics updated before processScrollCommandsForDomain, and
	//    no scrollCmdRevealEditableCaret enqueued by pure Preedit.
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
		t.Fatal("pure multi-line Preedit must NOT trigger hasLogicalWorkForDiscreteFlush (no scrollCmdRevealEditableCaret)")
	}
	hcMulti.Frame()
	if nML.bounds.Height != baseBounds.Height {
		t.Fatalf("D3021 violation: multi-line outer height changed during preedit: %v -> %v", baseBounds.Height, nML.bounds.Height)
	}
	if nML.cold.editable.blocks != baseBlocksPtr || baseBlocksPtr.Text() != baseBlocksText {
		t.Fatal("committed ec.blocks was mutated during multi-line preedit")
	}
	if nML.cold.editable.preedit == nil || nML.cold.editable.preedit.blocks == nil {
		t.Fatal("multi-line ec.preedit.blocks not built")
	}
	if ctrl.Info().Max.Y <= 0 {
		t.Fatalf("multi-line preedit did not expand internal scrollable range: info=%+v", ctrl.Info())
	}
	// Scroll inside preedit height: must clamp against preedit blocks (not shorter committed blocks).
	targetY := ctrl.Info().Max.Y
	scrollCtrlTo(hcMulti, ctrl, Point{Y: targetY})
	if ctrl.Offset().Y < targetY-1 {
		t.Fatalf("ScrollTo inside multi-line preedit clamped prematurely: off=%v want~=%v max=%v", ctrl.Offset().Y, targetY, ctrl.Info().Max.Y)
	}
	if err := hcMulti.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch during multi-line preedit: %v", err)
	}

	// Incremental preedit update in same paragraph reuses ec.preedit.blocks without touching ec.blocks.
	hcMulti.win.sendPreedit(longPreedit+"more", len(longPreedit)+4)
	hcMulti.Frame()
	if baseBlocksPtr.Text() != baseBlocksText {
		t.Fatal("committed ec.blocks polluted on incremental preedit update")
	}
	if err := hcMulti.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch on incremental multi-line preedit: %v", err)
	}

	// Cancel preedit -> instant restore with zero reshape of committed ec.blocks.
	reshapedBefore, _ := baseBlocksPtr.Counts()
	hcMulti.win.sendPreedit("", 0)
	hcMulti.Frame()
	reshapedAfter, _ := baseBlocksPtr.Counts()
	if reshapedAfter != reshapedBefore {
		t.Fatalf("canceling preedit reshaped committed ec.blocks: %d -> %d", reshapedBefore, reshapedAfter)
	}
	if nML.cold.editable.preedit != nil {
		t.Fatal("ec.preedit must be nil after canceling preedit")
	}

	// 3. Multi-line empty field + Placeholder with Preedit & caret reveal.
	stEmptyML := NewTextFieldState("")
	hcEmptyML := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:       stEmptyML,
		LineLimits:  MultiLine(2, 4),
		Placeholder: "Empty multi placeholder",
	}).ID("empty_ml").Style(NewStyle().Width(140).Build()), 220, 200)
	nidEML := focusEditableByID(t, hcEmptyML, "empty_ml")
	nEML := hcEmptyML.win.pipeline.tree.arena.resolve(nidEML)
	hcEmptyML.win.sendPreedit("first\nsecond\nthird\nfourth\nfifth", len("first\nsecond\nthird\nfourth\nfifth"))
	hcEmptyML.win.enqueueRevealEditableCaret(nidEML)
	hcEmptyML.Frame()
	if nEML.cold.editable.placeholderPara != nil {
		t.Fatal("multi-line placeholderPara must be hidden during preedit")
	}
	if err := hcEmptyML.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch on empty multi-line preedit + reveal: %v", err)
	}

	// 4. Overlay-hosted multi-line editable resolves preedit & scroll metrics in Overlay domain.
	stOv := NewTextFieldState("ov0\nov1")
	ovCtrl := NewScrollController()
	hcOv := newIMEHeadless(t, Column(
		Div().Style(NewStyle().Width(200).Height(40).Build()),
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return EditableText(EditableTextSpec{
					State:            stOv,
					LineLimits:       MultiLine(2, 3),
					ScrollController: ovCtrl,
				}).ID("ov_ml").Style(NewStyle().Width(140).Build())
			},
		}),
	), 260, 220)
	nidOv := focusEditableByID(t, hcOv, "ov_ml")
	hcOv.win.sendPreedit(strings.Repeat("overlay preedit ", 14), len(strings.Repeat("overlay preedit ", 14)))
	hcOv.Frame()
	if ovCtrl.Info().Max.Y <= 0 {
		t.Fatalf("overlay multi-line preedit did not expand scroll range: info=%+v", ovCtrl.Info())
	}
	if !hcOv.win.isIMEComposingNode(nidOv) {
		t.Fatal("overlay multi-line node must be composing")
	}
	if err := hcOv.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch on overlay multi-line preedit: %v", err)
	}
}

func TestIMELifePhaseHideDeactivateReentryNoDeadlock(t *testing.T) {
	// 1. hide() -> CommitComposition() sends "你" -> OnChange calls show() -> hide canceled!
	st := NewTextFieldState("a")
	var onChangeSeenVisible bool
	var hc *headlessCore
	hc = newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		LineLimits: SingleLine(),
		OnChange: func(_ *Cx, _ string) {
			onChangeSeenVisible = hc.win.isVisibleActive()
			hc.win.show()
		},
	}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)

	commitSink := &spyIMECommitSink{}
	commitSink.commitOnBlur = true
	commitSink.onCommit = func() {
		// Recursive hide() inside CommitComposition must not deadlock or lose cancel.
		hc.win.hide()
		hc.win.sendText("你")
	}
	hc.win.setIMECaptureHook(commitSink)
	focusEditableByID(t, hc, "ed")

	hc.win.sendPreedit("ni", 2)
	hc.Frame()
	hc.win.hide()
	if onChangeSeenVisible {
		t.Fatal("isVisibleActive() must report false while inside hide() commit callback")
	}
	if hc.win.hidden {
		t.Fatal("show() inside hide() CommitComposition callback must cancel hide")
	}
	if st.PeekText() != "a你" {
		t.Fatalf("text after CommitComposition = %q, want %q", st.PeekText(), "a你")
	}
	if hc.win.ime.comp.active || hc.win.ime.lifeDepth != 0 {
		t.Fatalf("post-hide cancel state invalid: active=%v lifeDepth=%d", hc.win.ime.comp.active, hc.win.ime.lifeDepth)
	}

	// 2. setActive(false) -> CommitComposition() commits -> callback calls setActive(true) -> deactivate canceled!
	st2 := NewTextFieldState("b")
	var onChangeActiveSeen bool
	var hc2 *headlessCore
	hc2 = newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st2,
		LineLimits: SingleLine(),
		OnChange: func(_ *Cx, _ string) {
			onChangeActiveSeen = hc2.win.isVisibleActive()
			hc2.win.setActive(true)
		},
	}).ID("ed2").Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	commitSink2 := &spyIMECommitSink{}
	commitSink2.commitOnBlur = true
	commitSink2.onCommit = func() {
		hc2.win.sendText("好")
	}
	hc2.win.setIMECaptureHook(commitSink2)
	focusEditableByID(t, hc2, "ed2")
	hc2.win.sendPreedit("hao", 3)
	hc2.Frame()
	hc2.win.setActive(false)
	if onChangeActiveSeen {
		t.Fatal("isVisibleActive() must report false while inside setActive(false) commit callback")
	}
	if !hc2.win.active {
		t.Fatal("setActive(true) inside deactivate callback must cancel deactivation")
	}
	if st2.PeekText() != "b好" {
		t.Fatalf("text after deactivate CommitComposition = %q, want %q", st2.PeekText(), "b好")
	}

	// 3. CommitsCompositionOnBlur == false discards composition on hide/deactivate.
	hc2.win.setCommitCompositionOnBlur(false)
	hc2.win.sendPreedit("discard", 7)
	hc2.Frame()
	hc2.win.setActive(false)
	if hc2.win.active || hc2.win.ime.comp.active || st2.PeekText() != "b好" {
		t.Fatalf("discard-on-blur failed: active=%v comp=%v text=%q", hc2.win.active, hc2.win.ime.comp.active, st2.PeekText())
	}

	// 4. Busy hide/deactivate clears memory comp and sets syncDirty without outbound SetTextInput(nil).
	hc2.win.setActive(true)
	hc2.SettleSync()
	hc2.win.sendPreedit("busy", 4)
	hc2.Frame()
	setsBefore := len(commitSink2.sets)
	hc2.win.pipeline.producingFrame = true
	hc2.win.ime.desiredHidden = true
	hc2.win.ime.desiredActive = hc2.win.active
	hc2.win.settleIMEForExit(func() bool { return true })
	hc2.win.syncIMEOnInactiveExit()
	hc2.win.pipeline.producingFrame = false
	if hc2.win.ime.comp.active {
		t.Fatal("busy exit must clear in-memory composition")
	}
	if len(commitSink2.sets) != setsBefore {
		t.Fatalf("busy exit emitted outbound SetTextInput: %d -> %d", setsBefore, len(commitSink2.sets))
	}
	if !hc2.win.ime.sync.syncDirty {
		t.Fatal("busy exit must mark syncDirty=true")
	}
}

func TestIMESettleFocusOnCommitDirectAndProgrammaticFocusQ2B(t *testing.T) {
	// 1. Blur with CommitsCompositionOnBlur==true + truncating InputFilter:
	//    exact callback order InputFilter -> OnChange -> OnSelectionChange -> OnEditEnd(Changed:true), count == 1.
	st1 := NewTextFieldState("hi")
	st2 := NewTextFieldState("")
	ref2 := NewRef()
	var order []string
	var editEnds []EditEndEvent

	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      st1,
			LineLimits: SingleLine(),
			InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
				order = append(order, "filter")
				// Truncate inserted composition to max 4 bytes.
				if len(ch.NewText) > 4 {
					trunc := ch.NewText[:4]
					return trunc, CollapsedSelection(len(trunc)), true
				}
				return ch.NewText, ch.NewSelection, true
			},
			OnChange: func(_ *Cx, val string) {
				order = append(order, "change:"+val)
			},
			OnSelectionChange: func(_ *Cx, sel TextSelection) {
				order = append(order, fmt.Sprintf("sel:%d", sel.Focus))
			},
			OnEditEnd: func(_ *Cx, ev EditEndEvent) {
				order = append(order, fmt.Sprintf("editEnd:%v", ev.Changed))
				editEnds = append(editEnds, ev)
			},
		}).ID("f1").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{
			State:      st2,
			LineLimits: SingleLine(),
		}).ID("f2").Ref(ref2).Style(NewStyle().Width(200).Height(32).Build()),
	), 260, 140)

	focusEditableByID(t, hc, "f1")
	hc.win.sendPreedit("world", 5)
	hc.Frame()

	// Programmatic focus move (D4669 Q2=B) settles composition then moves focus.
	nid2, _ := hc.win.pipeline.tree.lookupByID("f2")
	hc.Focus(uint64(nid2))
	hc.SettleSync()

	wantOrder := []string{"filter", "change:hiwo", "sel:4", "editEnd:true"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("callback order = %v, want %v", order, wantOrder)
	}
	if len(editEnds) != 1 || !editEnds[0].Changed {
		t.Fatalf("OnEditEnd count/Changed mismatch: %+v", editEnds)
	}
	if hc.FocusedNode() != uint64(nid2) {
		t.Fatalf("focus did not move to f2: got %d want %d", hc.FocusedNode(), nid2)
	}

	// 2. Rejected InputFilter on blur still fires OnEditEnd exactly once with Changed=false.
	stRej := NewTextFieldState("x")
	var rejEnds []EditEndEvent
	hcRej := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stRej,
			LineLimits: SingleLine(),
			InputFilter: func(TextEditChange) (string, TextSelection, bool) {
				return "", TextSelection{}, false
			},
			OnEditEnd: func(_ *Cx, ev EditEndEvent) {
				rejEnds = append(rejEnds, ev)
			},
		}).ID("rej").Style(NewStyle().Width(200).Height(32).Build()),
		Div().Focusable(true).ID("btn").Style(NewStyle().Width(100).Height(30).Build()),
	), 260, 120)
	focusEditableByID(t, hcRej, "rej")
	hcRej.win.sendPreedit("blocked", 7)
	hcRej.Frame()
	hcRej.Blur()
	hcRej.SettleSync()
	if len(rejEnds) != 1 || rejEnds[0].Changed {
		t.Fatalf("rejected filter OnEditEnd = %+v, want single Changed=false", rejEnds)
	}

	// 3. handleDown samples seqBefore BEFORE finishComposition so programmatic Focus inside OnChange wins.
	stA := NewTextFieldState("a")
	stB := NewTextFieldState("b")
	stC := NewTextFieldState("c")
	refC := NewRef()
	hcPtr := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stA,
			LineLimits: SingleLine(),
			OnChange: func(cx *Cx, _ string) {
				refC.Focus(cx)
			},
		}).ID("pa").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: stB, LineLimits: SingleLine()}).ID("pb").Style(NewStyle().Width(200).Height(32).Build()),
		EditableText(EditableTextSpec{State: stC, LineLimits: SingleLine()}).ID("pc").Ref(refC).Style(NewStyle().Width(200).Height(32).Build()),
	), 260, 180)
	focusEditableByID(t, hcPtr, "pa")
	hcPtr.win.sendPreedit("Z", 1)
	hcPtr.Frame()
	nidB, _ := hcPtr.win.pipeline.tree.lookupByID("pb")
	nidC, _ := hcPtr.win.pipeline.tree.lookupByID("pc")
	bNode := hcPtr.win.pipeline.tree.arena.resolve(nidB)
	clickPt := Point{X: bNode.bounds.X + 10, Y: bNode.bounds.Y + 10}
	hcPtr.win.sendPointer(PointerEvent{
		Phase:     PointerDown,
		Type:      PointerMouse,
		PointerID: MousePointerID,
		Primary:   true,
		Button:    PointerButtonPrimary,
		Buttons:   PointerButtonsPrimary,
		Position:  clickPt,
	})
	hcPtr.SettleSync()
	if hcPtr.FocusedNode() != uint64(nidC) {
		t.Fatalf("programmatic Focus in finishComposition OnChange was overwritten by pointer focus: got %d want %d (pb=%d)", hcPtr.FocusedNode(), nidC, nidB)
	}
}

func TestIMEProgrammaticMutationQ3AAndAppChangesNoJitter(t *testing.T) {
	// Unmounted TextFieldState is a safe no-op.
	unmounted := NewTextFieldState("solo")
	unmounted.SetText("solo")
	unmounted.onProgrammaticMutation()

	st := NewTextFieldState("hello")
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		LineLimits: SingleLine(),
		OnChange: func(_ *Cx, val string) {
			// In-place formatting without composition must NOT trigger nil -> ti jitter.
			if strings.HasSuffix(val, "!") {
				st.Replace(TextRange{Start: len(val) - 1, End: len(val)}, "?")
			}
		},
	}).ID("ed").Style(NewStyle().Width(220).Height(32).Build()), 280, 100)

	sink := &spyIMESink{commitOnBlur: true}
	hc.win.setIMECaptureHook(sink)
	focusEditableByID(t, hc, "ed")

	// 1. No-op programmatic writes with NO composition unconditionally increment AppChanges with ZERO nil -> ti jitter.
	seq0 := sink.sets[len(sink.sets)-1].AppChanges
	calls0 := len(sink.sets)
	st.SetText("hello")
	hc.SettleSync()
	st.SetSelection(st.PeekSelection())
	hc.SettleSync()
	_ = st.Undo() // empty stack no-op still increments AppChanges
	hc.SettleSync()
	_ = st.Redo() // empty stack no-op still increments AppChanges
	hc.SettleSync()
	st.Edit(func(*TextEditBuffer) {})
	hc.SettleSync()

	gotSeq := sink.sets[len(sink.sets)-1].AppChanges
	if gotSeq != seq0+5 {
		t.Fatalf("no-op programmatic mutations AppChanges = %d, want %d", gotSeq, seq0+5)
	}
	for i := calls0; i < len(sink.sets); i++ {
		if sink.sets[i] == nil {
			t.Fatalf("unexpected nil reset jitter at call %d during non-composing programmatic no-op", i)
		}
	}

	// 2. Breaking an active composition via SetText (even no-op SetText(same)) discards comp & emits precise nil -> ti.
	hc.win.sendPreedit("ping", 4)
	hc.Frame()
	beforeBreak := len(sink.sets)
	seqBeforeBreak := hc.win.ime.appChangeSeq
	st.SetText("hello") // no-op text, breaks active composition
	hc.SettleSync()
	if hc.win.ime.comp.active {
		t.Fatal("SetText must discard active composition")
	}
	if hc.win.ime.appChangeSeq != seqBeforeBreak+1 {
		t.Fatalf("appChangeSeq = %d, want %d", hc.win.ime.appChangeSeq, seqBeforeBreak+1)
	}
	added := sink.sets[beforeBreak:]
	if len(added) < 2 || added[0] != nil || added[1] == nil || added[1].AppChanges != seqBeforeBreak+1 {
		t.Fatalf("breaking composition must emit precise nil -> ti, got %+v", added)
	}

	// 3. Keyboard Mod+Z / Mod+Shift+Z uses undoInternal/redoInternal and does NOT increment AppChanges.
	hc.win.sendText("X")
	hc.SettleSync()
	seqBeforeKeyUndo := hc.win.ime.appChangeSeq
	mod := modKeyForOS(runtime.GOOS)
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod})
	hc.SettleSync()
	if st.PeekText() != "hello" {
		t.Fatalf("keyboard Mod+Z did not undo: %q", st.PeekText())
	}
	if hc.win.ime.appChangeSeq != seqBeforeKeyUndo {
		t.Fatalf("keyboard undo incremented AppChanges: %d -> %d", seqBeforeKeyUndo, hc.win.ime.appChangeSeq)
	}
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: mod | ModifierShift})
	hc.SettleSync()
	if st.PeekText() != "helloX" {
		t.Fatalf("keyboard Mod+Shift+Z did not redo: %q", st.PeekText())
	}
	if hc.win.ime.appChangeSeq != seqBeforeKeyUndo {
		t.Fatalf("keyboard redo incremented AppChanges: %d -> %d", seqBeforeKeyUndo, hc.win.ime.appChangeSeq)
	}

	// 4. Non-composing OnChange formatting emits ZERO nil jitter.
	beforeFmt := len(sink.sets)
	hc.win.sendText("!")
	hc.SettleSync()
	if st.PeekText() != "helloX?" {
		t.Fatalf("OnChange formatting failed: %q", st.PeekText())
	}
	for i := beforeFmt; i < len(sink.sets); i++ {
		if sink.sets[i] == nil {
			t.Fatalf("unexpected nil reset jitter at call %d during non-composing OnChange formatting", i)
		}
	}
}

func TestIMEFieldIDChangeClearsCompAndL0AfterFaultModal(t *testing.T) {
	// 1. Anonymous editable: imeFieldID == AXNode.ID == "".
	stAnon := NewTextFieldState("anon")
	hcAnon := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      stAnon,
		LineLimits: SingleLine(),
	}).Style(NewStyle().Width(200).Height(32).Build()), 260, 100)
	root := hcAnon.win.pipeline.tree.rootNode()
	if got := imeFieldID(hcAnon.win.pipeline.tree, root); got != "" {
		t.Fatalf("anonymous editable imeFieldID = %q, want \"\"", got)
	}
	// Dirty ids index must never read stale semIDByNode.
	hcAnon.win.pipeline.tree.ids.semIDByNode[root.id] = "stale-id"
	hcAnon.win.pipeline.tree.ids.dirty = true
	if got := imeFieldID(hcAnon.win.pipeline.tree, root); got != "" {
		t.Fatalf("dirty idIndex must not return stale semIDByNode, got %q", got)
	}
	hcAnon.win.pipeline.tree.ids.dirty = false

	// 2. Same node whose explicit ID changes clears active comp atomically during syncIMEAfterCommit.
	idSig := NewState("field-a")
	stID := NewTextFieldState("hello")
	hcID := newIMEHeadless(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{
			State:      stID,
			LineLimits: SingleLine(),
		}).ID(idSig.Get(cx)).Key("same-node").Style(NewStyle().Width(200).Height(32).Build())
	}), 260, 100)
	sink := &spyIMESink{commitOnBlur: true}
	hcID.win.setIMECaptureHook(sink)
	focusEditableByID(t, hcID, "field-a")
	hcID.win.sendPreedit("nihao", 5)
	hcID.Frame()
	if !hcID.win.ime.comp.active {
		t.Fatal("expected active composition before ID change")
	}
	idSig.Set("field-b")
	hcID.SettleSync()
	if hcID.win.ime.comp.active {
		t.Fatal("same-node FieldID change must atomically clear Window.ime.comp")
	}
	last := sink.sets[len(sink.sets)-1]
	if last == nil || last.ID != "field-b" {
		t.Fatalf("expected re-published SetTextInput with ID=field-b, got %+v", last)
	}

	// 3. L0 guard at key_dispatch.go:206 blocks L1/L1.5/L5 Tab while composing,
	//    but does NOT block :200 fault-modal Escape preempt.
	stK := NewTextFieldState("abc")
	keyDownCalls := 0
	hcKey := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stK,
			LineLimits: SingleLine(),
		}).ID("k1").OnKeyDown(func(*Cx, KeyEvent) bool {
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
	if keyDownCalls != 0 {
		t.Fatalf("L0 failed to block L1 OnKeyDown during composition: calls=%d", keyDownCalls)
	}
	if hcKey.FocusedNode() != uint64(nidK1) || stK.PeekText() != "abc" {
		t.Fatalf("L0 failed to block L1.5/L5 during composition: focus=%d text=%q", hcKey.FocusedNode(), stK.PeekText())
	}

	// Fault-modal Escape preempt (:200) runs BEFORE L0 (:206) so users can still escape a faulted modal while composing.
	modalOpen := NewState(true)
	dismissed := 0
	stFault := NewTextFieldState("")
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
							State:      stFault,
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
		t.Fatalf("L0 must not block :200 fault-modal Escape preempt: dismissed=%d modalActive=%v", dismissed, hcFault.ModalActive())
	}
}

func TestIMESecureZeroPlaintextAndRedactedProjectionQ7A(t *testing.T) {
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

	sink := &spyIMESink{commitOnBlur: true}
	hc.win.setIMECaptureHook(sink)
	nid := focusEditableByID(t, hc, "pwd")

	last := sink.sets[len(sink.sets)-1]
	if last == nil || !last.Secure || last.Text != "" || last.SelStart != 0 || last.SelEnd != 0 || last.CaretH != 0 {
		t.Fatalf("Secure SetTextInput leaked plaintext or geometry: %+v", last)
	}

	// TextState must set MarkStart=-1, MarkEnd=-1 so axplan.TargetIsComposing returns false!
	ts, ok := hc.win.imeTextState()
	if !ok || ts.Text != "" || ts.MarkStart != -1 || ts.MarkEnd != -1 {
		t.Fatalf("Secure TextState = (%+v, %v), want empty with MarkStart/MarkEnd=-1", ts, ok)
	}
	if axplan.TargetIsComposing("pwd", imePlanHandler{w: hc.win}, "pwd") {
		t.Fatal("axplan.TargetIsComposing must be false for Secure field (MarkStart=-1)")
	}

	// Preedit, ReplaceText, SelectText, TextRect, TextRectRange, TextIndexAt all refuse plaintext.
	hc.win.sendPreedit("leak", 4)
	hc.win.sendReplaceText(0, 1, "X")
	hc.win.sendSelectText(0, 3)
	if hc.win.ime.comp.active || st.PeekText() != "s3cret" || st.PeekSelection() != CollapsedSelection(len("s3cret")) {
		t.Fatalf("Secure field mutated by IME ops: comp=%v text=%q sel=%+v", hc.win.ime.comp.active, st.PeekText(), st.PeekSelection())
	}
	if _, _, _, _, ok := hc.win.imeTextRect(0, 3); ok {
		t.Fatal("Secure TextRect must return ok=false")
	}
	if _, _, _, ok := hc.win.imeTextRectRange(0, 3); ok {
		t.Fatal("Secure TextRectRange must return ok=false")
	}
	if idx := hc.win.imeTextIndexAt(20, 10); idx != -1 {
		t.Fatalf("Secure TextIndexAt = %d, want -1", idx)
	}
	anchor, aok := hc.win.imeAnchorRect()
	if !aok || anchor.Width != last.W || anchor.Height != last.H {
		t.Fatalf("Secure IMEAnchorRect = (%+v, %v), want field box (%v x %v)", anchor, aok, last.W, last.H)
	}

	// FieldText and buildInspectEditableText must both redact Secure fields.
	if txt, _, _, fok := hc.FieldText("pwd"); fok || txt != "" {
		t.Fatalf("Secure FieldText leaked: (%q, %v)", txt, fok)
	}
	info, err := hc.Inspect("pwd")
	if err != nil || info.Text == nil || !info.Text.Redacted || info.Text.Content != "" {
		t.Fatalf("Secure Inspect leaked: err=%v text=%+v", err, info.Text)
	}
	dto, dok := hc.IMEState()
	if !dok || !dto.Redacted || dto.Active || dto.DocumentText != "" || dto.Preedit != "" || dto.MarkStart != -1 || dto.MarkEnd != -1 || dto.Clauses != nil {
		t.Fatalf("Secure IMEStateDTO leaked: %+v ok=%v", dto, dok)
	}

	// Plain typing still works on Secure fields.
	hc.win.sendText("!")
	hc.SettleSync()
	if st.PeekText() != "s3cret!" {
		t.Fatalf("plain Text input must still work on Secure field: got %q", st.PeekText())
	}

	// Dynamic toggle non-Secure -> composing -> Secure clears composition & bumps epoch.
	secFlag.Set(false)
	hc.SettleSync()
	hc.win.sendPreedit("abc", 3)
	hc.Frame()
	if !hc.win.isIMEComposingNode(nid) {
		t.Fatal("expected composing after Secure=false")
	}
	epochBefore := hc.win.ime.comp.epoch
	secFlag.Set(true)
	hc.SettleSync()
	if hc.win.ime.comp.active || hc.win.ime.comp.epoch <= epochBefore {
		t.Fatalf("toggling Secure=true must discard comp & bump epoch: active=%v epoch %d->%d", hc.win.ime.comp.active, epochBefore, hc.win.ime.comp.epoch)
	}
}

func TestIMEQueryCacheReadOnlyAndFirstVisualSpanCapSlowPath(t *testing.T) {
	// 1. Single-line with CRLF breakMap + clauses inline/heap cap (0, 4, 5, fallback <= 4) + out-of-order overlap normalization.
	stSL := NewTextFieldState("a\r\nb")
	stSL.SetSelection(CollapsedSelection(len("a\r\nb")))
	hcSL := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      stSL,
		LineLimits: SingleLine(),
	}).ID("sl").Style(NewStyle().Width(260).Height(32).Build()), 320, 120)
	focusEditableByID(t, hcSL, "sl")

	// Idle inter-frame query populates queryCache after Preedit without needing a frame first.
	srcClauses := []imeClause{
		{start: 6, end: 8, style: imeClauseRaw},
		{start: 0, end: 3, style: imeClauseSelected},
		{start: 0, end: 0, style: imeClauseRaw},       // empty clause dropped
		{start: 1, end: 2, style: imeClauseRaw},       // fully covered by [0,3) -> dropped
		{start: 2, end: 5, style: imeClauseConverted}, // overlaps previous -> clamped to [3, 5)
		{start: 5, end: 6, style: imeClauseRaw},
		{start: 8, end: 9, style: imeClauseRaw}, // 5th clause -> heapClauses!
	}
	hcSL.win.sendPreeditWithClauses("123456789", 0, 3, srcClauses)
	// Mutating caller slice must not affect stored clauses.
	srcClauses[0].start = 99
	if got := hcSL.win.ime.comp.clauses(); len(got) != 5 || hcSL.win.ime.comp.heapClauses == nil || got[1].start != 3 || got[1].end != 5 {
		t.Fatalf("5-clause normalization/heap fallback wrong: %+v heap=%v", got, hcSL.win.ime.comp.heapClauses)
	}
	// All-invalid clauses produce empty clause list; selStart < selEnd highlights without clauses.
	hcSL.win.sendPreeditWithClauses("1234", 1, 3, []imeClause{{start: 3, end: 1}})
	if len(hcSL.win.ime.comp.clauses()) != 0 {
		t.Fatalf("all-invalid clauses must normalize to 0, got %+v", hcSL.win.ime.comp.clauses())
	}
	hcSL.Frame()
	// Restore 5-clause preedit for cache and fallback assertions below.
	hcSL.win.sendPreeditWithClauses("123456789", 0, 3, []imeClause{
		{start: 0, end: 3, style: imeClauseSelected},
		{start: 3, end: 5, style: imeClauseConverted},
		{start: 5, end: 6, style: imeClauseRaw},
		{start: 6, end: 8, style: imeClauseRaw},
		{start: 8, end: 9, style: imeClauseRaw},
	})

	// Read-only guard: while producingFrame / verifyOnly / inPlatformSync, query must NOT write queryCache.
	hcSL.win.ime.queryCache.clear()
	hcSL.win.pipeline.producingFrame = true
	if hcSL.win.canWriteIMEQueryCache() {
		t.Fatal("canWriteIMEQueryCache must be false during producingFrame")
	}
	_, _, _, _ = hcSL.win.imeTextRectRange(0, 4)
	if hcSL.win.ime.queryCache.valid {
		t.Fatal("query wrote queryCache while producingFrame==true")
	}
	hcSL.win.pipeline.producingFrame = false

	// Idle query populates queryCache and maps CRLF [0, 4) accurately.
	box, f, l, ok := hcSL.win.imeTextRectRange(0, 4)
	if !ok || f != 0 || l != 4 || box.W <= 0 {
		t.Fatalf("CRLF single-line TextRectRange(0,4) = (%+v, %d, %d, %v)", box, f, l, ok)
	}
	if !hcSL.win.ime.queryCache.valid {
		t.Fatal("expected idle inter-frame query to populate queryCache")
	}
	// Querying across CRLF [1, 3) maps accurately.
	_, f2, l2, ok2 := hcSL.win.imeTextRectRange(1, 3)
	if !ok2 || f2 != 1 || l2 != 3 {
		t.Fatalf("CRLF TextRectRange(1,3) = (%d, %d, %v), want (1, 3, true)", f2, l2, ok2)
	}

	// Fallback from 5 clauses back to <= 4 frees heapClauses.
	hcSL.win.sendPreeditWithClauses("abcd", 0, 2, []imeClause{
		{start: 0, end: 1, style: imeClauseRaw},
		{start: 1, end: 2, style: imeClauseSelected},
		{start: 2, end: 3, style: imeClauseConverted},
		{start: 3, end: 4, style: imeClauseRaw},
	})
	if hcSL.win.ime.comp.heapClauses != nil || len(hcSL.win.ime.comp.clauses()) != 4 {
		t.Fatalf("fallback to <=4 clauses must release heapClauses: len=%d heap=%v", len(hcSL.win.ime.comp.clauses()), hcSL.win.ime.comp.heapClauses)
	}
	hcSL.Frame()
	if err := hcSL.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch with 4 clauses: %v", err)
	}

	// 2. Multi-line hard line breaks: TextRectRange advances across '\n' without looping,
	//    and ancestor ScrollView scroll updates projected coordinates live with no stale outer geometry.
	outerCtrl := NewScrollController()
	stML := NewTextFieldState("ab\ncd\nef")
	stML.SetSelection(CollapsedSelection(0))
	hcML := newIMEHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			EditableText(EditableTextSpec{
				State:      stML,
				LineLimits: MultiLine(4, 6),
			}).ID("ml").Style(NewStyle().Width(200).Build()),
			Div().Style(NewStyle().Width(200).Height(300).Build()),
		),
	}).Style(NewStyle().Width(220).Height(150).Build()), 260, 200)
	focusEditableByID(t, hcML, "ml")
	hcML.win.sendPreeditWithClauses("XY", 0, 2, nil)
	hcML.Frame()

	// Walk full composed document "XYab\ncd\nef" via TextRectRange: must strictly progress to len(doc).
	stDoc, _ := hcML.win.imeTextState()
	pos := 0
	steps := 0
	for pos < len(stDoc.Text) {
		_, first, last, rok := hcML.win.imeTextRectRange(pos, len(stDoc.Text))
		if !rok || first != pos || last <= pos {
			t.Fatalf("multi-line TextRectRange stalled at pos=%d: first=%d last=%d ok=%v", pos, first, last, rok)
		}
		pos = last
		steps++
		if steps > 16 {
			t.Fatalf("multi-line TextRectRange did not converge within 16 steps")
		}
	}
	if steps < 4 {
		t.Fatalf("expected multi-line breaks to split ranges (got %d steps)", steps)
	}

	// Scroll outer ScrollView and check live window-coordinate projection (queryCache stores local layout only).
	rBefore, _, _, _ := hcML.win.imeTextRectRange(0, 2)
	scrollCtrlTo(hcML, outerCtrl, Point{Y: 20})
	rAfter, _, _, _ := hcML.win.imeTextRectRange(0, 2)
	if rAfter.Y >= rBefore.Y-15 {
		t.Fatalf("ancestor scroll did not shift TextRectRange Y: before=%v after=%v", rBefore.Y, rAfter.Y)
	}
	// Hit-test inside the field hits valid document index; outside returns -1.
	if hit := hcML.win.imeTextIndexAt(rAfter.X+2, rAfter.Y+2); hit < 0 || hit > len(stDoc.Text) {
		t.Fatalf("TextIndexAt inside field = %d, want in [0,%d]", hit, len(stDoc.Text))
	}
	if hit := hcML.win.imeTextIndexAt(-10, -10); hit != -1 {
		t.Fatalf("TextIndexAt outside field = %d, want -1", hit)
	}

	// Verify ReplaceText and SelectText in non-composing state.
	hcML.win.sendPreedit("", 0)
	hcML.Frame()
	hcML.win.sendReplaceText(0, 2, "ZZ")
	hcML.win.sendSelectText(0, 2)
	if stML.PeekText() != "ZZ\ncd\nef" || stML.PeekSelection() != (TextSelection{Anchor: 0, Focus: 2}) {
		t.Fatalf("ReplaceText/SelectText mismatch: text=%q sel=%+v", stML.PeekText(), stML.PeekSelection())
	}
	hcML.SettleSync()
	if err := hcML.VerifyIncremental(); err != nil {
		t.Fatalf("Oracle mismatch after ReplaceText/SelectText: %v", err)
	}
}

func TestIMEM25EditorSeamSymbols(t *testing.T) {
	// Compile-time & behavioral contract check for M2.5-editor's 3 Pre-Flight symbols.
	checkSeam := func(
		func(*TextFieldState),
		func(*Window, string, int, int, []imeClause),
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
