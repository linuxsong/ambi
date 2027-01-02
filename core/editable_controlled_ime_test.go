package core

import (
	"errors"
	"fmt"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledIMEQueriesUseFrameProjection(t *testing.T) {
	type stateSnapshot struct {
		active            bool
		redacted          bool
		documentText      string
		preedit           string
		selectionStart    int
		selectionEnd      int
		markStart         int
		markEnd           int
		selectionReversed bool
		clauseCount       int
	}
	type querySnapshot struct {
		state       stateSnapshot
		stateOK     bool
		rect        corebridge.IMERectDTO
		rectOK      bool
		rangeRect   corebridge.IMERectDTO
		first       int
		last        int
		rangeOK     bool
		anchor      corebridge.IMERectDTO
		anchorOK    bool
		index       int
		expectedSel TextSelection
		expectedDoc string
		projection  controlledProjectionKind
		composing   bool
	}
	for _, tc := range []struct {
		name   string
		mode   ControlledTextMode
		action string
	}{
		{"external_text", ControlledTextExternal, "text"},
		{"strict_text", ControlledTextStrict, "text"},
		{"strict_selection_revert", ControlledTextStrict, "selection"},
		{"external_epoch", ControlledTextExternal, "epoch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewTextFieldState("abc")
			state.SetSelection(CollapsedSelection(len(state.text)))
			if tc.action == "selection" {
				state.SetSelection(CollapsedSelection(0))
			}
			control := NewState(ControlledText{Mode: tc.mode, Text: state.text})
			var hc *headlessCore
			var w *Window
			var ec *editableCold
			checking, captured := false, false
			var during querySnapshot
			query := func(end int) querySnapshot {
				var got querySnapshot
				dto, ok := hc.IMEState()
				got.stateOK = ok
				got.state = stateSnapshot{
					active:            dto.Active,
					redacted:          dto.Redacted,
					documentText:      dto.DocumentText,
					preedit:           dto.Preedit,
					selectionStart:    dto.SelectionStart,
					selectionEnd:      dto.SelectionEnd,
					markStart:         dto.MarkStart,
					markEnd:           dto.MarkEnd,
					selectionReversed: dto.SelectionReversed,
					clauseCount:       len(dto.Clauses),
				}
				got.rect, got.rectOK = hc.QueryTextRect(0, end)
				got.rangeRect, got.first, got.last, got.rangeOK = hc.QueryTextRectRange(0, end)
				got.anchor, got.anchorOK = hc.IMEAnchorRect()
				got.index = hc.QueryTextIndexAt(got.anchor.X, got.anchor.Y+got.anchor.Height/2)
				return got
			}
			hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
				return Column(
					EditableText(EditableTextSpec{
						State:      state,
						Controlled: control.Get(cx),
						OnChange: func(_ *Cx, value string) {
							if tc.action == "selection" && value == "xabc" {
								state.SetText("abc")
							}
						},
					}).ID("ed").Style(imeFieldStyle()),
					Canvas(func(*Painter) {
						if !checking || captured {
							return
						}
						captured = true
						doc := ec.frameDocView()
						during = query(len(doc.text))
						during.expectedDoc = doc.text
						during.expectedSel = doc.sel
						during.projection = ec.proj.kind
						during.composing = w.ime.comp.active
					}).Style(NewStyle().Width(10).Height(10).Build()),
				)
			}), 260, 100, withVerifyIncremental(true))
			w = hc.win
			id := focusEditableByID(t, hc, "ed")
			ec = w.pipeline.tree.arena.resolve(id).editableCold()
			if tc.action == "selection" {
				w.commitIMECompositionDirect(w.pipeline.tree, id, state, "x", nil, false, w.currentNow())
				if !ec.strictBase.active {
					t.Fatal("missing strict baseline before selection-only revert")
				}
				w.sendPreedit("ni", 2)
			} else {
				w.sendPreedit("ni", 2)
				hc.Frame()
				assertFrameOracle(t, hc, "composition before projection")
			}
			if !w.ime.comp.active {
				t.Fatal("missing active composition before projection")
			}
			oldSession := w.ime.session.id
			checking = true
			switch tc.action {
			case "text":
				control.Set(ControlledText{Mode: tc.mode, Text: "controlled"})
			case "epoch":
				control.Set(ControlledText{Mode: tc.mode, Text: "abc", Epoch: 1})
			}
			hc.Frame()
			checking = false
			if !captured || !during.composing || during.projection == controlledProjNone {
				t.Fatalf("paint callback did not observe a live projected composition: captured=%v composing=%v projection=%v",
					captured, during.composing, during.projection)
			}
			rng := during.expectedSel.Range()
			if !during.stateOK || !during.rectOK || !during.rangeOK || !during.anchorOK {
				t.Fatalf("projected queries failed: %+v", during)
			}
			if during.state.active || during.state.preedit != "" || during.state.markStart != -1 || during.state.markEnd != -1 ||
				during.state.documentText != during.expectedDoc || during.state.selectionStart != rng.Start || during.state.selectionEnd != rng.End {
				t.Fatalf("projected IME state=%+v, want doc=%q selection=%v", during.state, during.expectedDoc, rng)
			}
			after := query(len(during.expectedDoc))
			after.expectedDoc, after.expectedSel, after.projection, after.composing = during.expectedDoc, during.expectedSel, during.projection, during.composing
			if after != during {
				t.Fatalf("PONR queries changed after commit:\nduring=%+v\nafter=%+v", during, after)
			}
			if w.ime.comp.active || w.ime.session.id == oldSession || w.ime.session.id == 0 {
				t.Fatalf("controlled commit retained composition/session: comp=%v session=%d/%d", w.ime.comp.active, oldSession, w.ime.session.id)
			}
			caret, painted := findCaretQuadInBox(w.pipeline.render.presentedScene(), imeFieldGeometryForTest(hc, id))
			if !painted || caret.Bounds.X != during.anchor.X {
				t.Fatalf("painted caret=%+v (found=%v), query anchor=%+v", caret.Bounds, painted, during.anchor)
			}
			assertFrameOracle(t, hc, tc.name)
		})
	}
}

func TestControlledIMEProjectionPreservesExistingQueryCache(t *testing.T) {
	state := NewTextFieldState("abc")
	state.SetSelection(CollapsedSelection(len(state.text)))
	control := NewState(ControlledText{Mode: ControlledTextExternal, Text: state.text})
	var hc *headlessCore
	var w *Window
	var ec *editableCold
	checking, captured := false, false
	var cacheDuring imeQueryCache
	var projectedDoc string
	var projectedSelection TextSelection
	var projectionDuring controlledProjectionKind
	var duringRect, duringAnchor corebridge.IMERectDTO
	var duringState corebridge.IMEStateDTO
	var rectOK, anchorOK, stateOK bool
	hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{
				State:      state,
				Controlled: control.Get(cx),
			}).ID("ed").Style(imeFieldStyle()),
			Canvas(func(*Painter) {
				if !checking || captured {
					return
				}
				captured = true
				doc := ec.frameDocView()
				projectionDuring = ec.proj.kind
				projectedDoc = doc.text
				projectedSelection = doc.sel
				duringRect, rectOK = hc.QueryTextRect(0, len(doc.text))
				duringAnchor, anchorOK = hc.IMEAnchorRect()
				duringState, stateOK = hc.IMEState()
				cacheDuring = w.ime.queryCache
			}).Style(NewStyle().Width(10).Height(10).Build()),
		)
	}), 260, 100, withVerifyIncremental(true))
	w = hc.win
	id := focusEditableByID(t, hc, "ed")
	ec = w.pipeline.tree.arena.resolve(id).editableCold()
	w.sendPreedit("ni", 2)
	if _, ok := hc.QueryTextRect(0, len("abcni")); !ok || !w.ime.queryCache.valid {
		t.Fatalf("seed query did not populate cache: ok=%v valid=%v", ok, w.ime.queryCache.valid)
	}
	cacheBefore := w.ime.queryCache

	checking = true
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "controlled"})
	hc.Frame()
	checking = false
	if !captured || !rectOK || !anchorOK || !stateOK {
		t.Fatalf("projected queries failed: captured=%v rect=%v anchor=%v state=%v", captured, rectOK, anchorOK, stateOK)
	}
	if projectionDuring == controlledProjNone || projectedDoc != "controlled" || projectedSelection != CollapsedSelection(3) {
		t.Fatalf("projection=%v document=%q selection=%+v", projectionDuring, projectedDoc, projectedSelection)
	}
	if duringState.Active || duringState.DocumentText != projectedDoc || duringState.Preedit != "" ||
		duringState.SelectionStart != 3 || duringState.SelectionEnd != 3 || duringState.MarkStart != -1 || duringState.MarkEnd != -1 {
		t.Fatalf("projected IME state=%+v", duringState)
	}
	sameBreakMap := len(cacheBefore.breakMap) == len(cacheDuring.breakMap)
	if sameBreakMap && len(cacheBefore.breakMap) > 0 {
		sameBreakMap = &cacheBefore.breakMap[0] == &cacheDuring.breakMap[0]
	}
	if !cacheDuring.valid || cacheDuring.key != cacheBefore.key || cacheDuring.doc != cacheBefore.doc ||
		cacheDuring.para != cacheBefore.para || cacheDuring.blocks != cacheBefore.blocks || !sameBreakMap {
		t.Fatalf("projection replaced query cache:\nbefore=%+v\nduring=%+v", cacheBefore, cacheDuring)
	}
	afterRect, afterRectOK := hc.QueryTextRect(0, len(projectedDoc))
	afterAnchor, afterAnchorOK := hc.IMEAnchorRect()
	if !afterRectOK || !afterAnchorOK || afterRect != duringRect || afterAnchor != duringAnchor {
		t.Fatalf("projected geometry was not reused: during=(%+v %+v) after=(%+v %+v), ok=%v/%v/%v/%v",
			duringRect, duringAnchor, afterRect, afterAnchor, rectOK, anchorOK, afterRectOK, afterAnchorOK)
	}
	assertFrameOracle(t, hc, "projection preserves existing query cache")
}

func TestControlledIMEProjectionUnwindDoesNotPopulateQueryCache(t *testing.T) {
	state := NewTextFieldState("abc")
	control := NewState(ControlledText{Mode: ControlledTextExternal, Text: "abc"})
	var hc *headlessCore
	checking, captured, cacheDuring := false, false, false
	hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{State: state, Controlled: control.Get(cx)}).ID("ed").Style(imeFieldStyle()),
			Canvas(func(*Painter) {
				if !checking || captured {
					return
				}
				captured = true
				hc.IMEState()
				hc.IMEAnchorRect()
				hc.QueryTextRect(0, len("controlled"))
				hc.QueryTextRectRange(0, len("controlled"))
				hc.QueryTextIndexAt(0, 0)
				cacheDuring = hc.win.ime.queryCache.valid
			}).Style(NewStyle().Width(10).Height(10).Build()),
		)
	}), 260, 100, withVerifyIncremental(true))
	w := hc.win
	id := focusEditableByID(t, hc, "ed")
	w.sendPreedit("ni", 2)
	hc.Frame()
	ec := w.pipeline.tree.arena.resolve(id).editableCold()
	w.ime.queryCache.clear()
	p := w.pipeline
	p.beforePublishStepHook = func(step int) {
		if step == 4 {
			panic("publish")
		}
	}
	checking = true
	layerPanickingFrame(t, hc, func() {
		control.Set(ControlledText{Mode: ControlledTextExternal, Text: "controlled"})
	})
	checking = false
	p.beforePublishStepHook = nil
	if !captured || cacheDuring || w.ime.queryCache.valid {
		t.Fatalf("projected queries populated cache: captured=%v during=%v after=%v", captured, cacheDuring, w.ime.queryCache.valid)
	}
	if ec.proj != (editableFrameProjection{}) || state.text != "abc" || !w.ime.comp.active {
		t.Fatalf("unwind changed committed state: projection=%+v text=%q composing=%v", ec.proj, state.text, w.ime.comp.active)
	}
	dto, ok := hc.IMEState()
	if !ok || !dto.Active || dto.DocumentText == "controlled" {
		t.Fatalf("unwind query retained projected text: %+v ok=%v", dto, ok)
	}
	hc.Frame()
	assertFrameOracle(t, hc, "recovered controlled IME projection")
}

func TestControlledIMEModeTransitionMatrix(t *testing.T) {
	for _, transition := range []string{"controlled_to_none", "none_to_controlled", "external_to_strict", "strict_to_external", "state_swap"} {
		for _, projection := range []bool{false, true} {
			for _, composing := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/projection=%v/composing=%v", transition, projection, composing), func(t *testing.T) {
					fromMode := ControlledTextExternal
					switch transition {
					case "none_to_controlled":
						fromMode = ControlledTextNone
					case "strict_to_external":
						fromMode = ControlledTextStrict
					}
					state := NewTextFieldState("abc")
					nextState := NewTextFieldState("abc")
					if projection {
						nextState.SetText("draft")
					}
					control := NewState(ControlledText{Mode: fromMode, Text: "abc"})
					swapped := NewState(false)
					hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
						current := state
						if transition == "state_swap" && swapped.Get(cx) {
							current = nextState
						}
						return EditableText(EditableTextSpec{State: current, Controlled: control.Get(cx)}).ID("ed").Style(imeFieldStyle())
					}), 260, 80, withVerifyIncremental(true))
					w := hc.win
					id := focusEditableByID(t, hc, "ed")
					ec := w.pipeline.tree.arena.resolve(id).editableCold()
					if composing {
						w.sendPreedit("ni", 2)
						hc.Frame()
						assertFrameOracle(t, hc, "composition before transition")
					}
					oldSession := w.ime.session.id
					var projAtPublish editableFrameProjection
					reached := false
					w.pipeline.beforePublishStepHook = func(step int) {
						if step == 4 {
							reached = true
							projAtPublish = ec.proj
						}
					}
					nextControl := control.Peek()
					switch transition {
					case "controlled_to_none":
						nextControl = ControlledText{Mode: ControlledTextNone}
						if projection {
							nextControl.Text = "ignored"
						}
					case "none_to_controlled":
						nextControl = ControlledText{Mode: ControlledTextExternal, Text: "abc"}
						if projection {
							nextControl.Text = "changed"
						}
					case "external_to_strict":
						nextControl = ControlledText{Mode: ControlledTextStrict, Text: "abc"}
						if projection {
							nextControl.Text = "changed"
						}
					case "strict_to_external":
						nextControl = ControlledText{Mode: ControlledTextExternal, Text: "abc"}
						if projection {
							nextControl.Text = "changed"
						}
					case "state_swap":
						swapped.Set(true)
					}
					if transition != "state_swap" {
						control.Set(nextControl)
					}
					hc.Frame()
					w.pipeline.beforePublishStepHook = nil
					wantProjection := projection && transition != "controlled_to_none"
					if !reached || (projAtPublish.kind != controlledProjNone) != wantProjection {
						t.Fatalf("projection at publish=%+v reached=%v, want projection=%v", projAtPublish, reached, wantProjection)
					}
					wantComposing := composing && !wantProjection && transition != "state_swap"
					if w.ime.comp.active != wantComposing {
						t.Fatalf("composition after transition=%v, want %v", w.ime.comp.active, wantComposing)
					}
					wantSessionChange := transition == "state_swap" || (composing && wantProjection)
					if (w.ime.session.id != oldSession) != wantSessionChange || w.ime.session.id == 0 {
						t.Fatalf("session after transition=%d old=%d, want change=%v", w.ime.session.id, oldSession, wantSessionChange)
					}
					wantState := state
					if transition == "state_swap" {
						wantState = nextState
					}
					if ec.state != wantState || w.ime.session.statePtr != wantState {
						t.Fatalf("state binding=%p/%p, want %p", ec.state, w.ime.session.statePtr, wantState)
					}
					wantText := "abc"
					if wantProjection && transition != "state_swap" {
						wantText = "changed"
					}
					if wantState.text != wantText {
						t.Fatalf("text after transition=%q, want %q", wantState.text, wantText)
					}
					dto, ok := hc.IMEState()
					if !ok || dto.Active != wantComposing || (wantComposing && dto.Preedit != "ni") {
						t.Fatalf("IME state after transition=%+v ok=%v", dto, ok)
					}
					assertFrameOracle(t, hc, transition)
				})
			}
		}
	}
}

func TestControlledIMEFilterResults(t *testing.T) {
	st := NewTextFieldState("abc")
	var changes, selections int
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		Controlled: ControlledText{Mode: ControlledTextStrict, Text: st.text},
		InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
			switch ch.Inserted {
			case "panic":
				panic("filter")
			case "invalid":
				return "\xff", ch.NewSelection, true
			case "reject":
				return "", TextSelection{}, false
			default:
				return ch.OldText, CollapsedSelection(1), true
			}
		},
		OnChange:          func(*Cx, string) { changes++ },
		OnSelectionChange: func(*Cx, TextSelection) { selections++ },
	}).ID("ed").Style(imeFieldStyle()), 260, 80)
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	tree := w.pipeline.tree
	ec := tree.arena.resolve(id).editableCold()
	commit := func(value string) {
		w.commitIMECompositionDirect(tree, id, st, value, nil, false, w.currentNow())
	}
	if got := expectPanic(t, "InputFilter", func() { commit("panic") }); got != "filter" || ec.strictBase.active {
		t.Fatalf("filter panic=%v active=%v", got, ec.strictBase.active)
	}
	commit("invalid")
	commit("reject")
	if errs := w.errLedger.entries; len(errs) != 1 || !errors.Is(errs[0], errInvalidUTF8Text) {
		t.Fatalf("IME filter errors=%v", errs)
	}
	if ec.strictBase.active || changes != 0 || selections != 0 || st.sel.Focus != 3 {
		t.Fatal("rejected composition changed the field")
	}
	commit("select")
	if ec.strictBase.active || changes != 0 || selections != 1 || st.sel != CollapsedSelection(1) || st.text != "abc" {
		t.Fatalf("selection-only composition: active=%v changes=%d selections=%d sel=%v text=%q", ec.strictBase.active, changes, selections, st.sel, st.text)
	}
	assertSettledOracle(t, hc, "selection-only IME filter")
}

func TestControlledIMESelectionOnlyRevert(t *testing.T) {
	st := NewTextFieldState("abc")
	st.SetSelection(CollapsedSelection(0))
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{
		State:      st,
		Controlled: ControlledText{Mode: ControlledTextStrict, Text: st.text},
		OnChange: func(_ *Cx, value string) {
			if value == "xabc" {
				st.SetText("abc")
			}
		},
	}).ID("ed").Style(imeFieldStyle()), 260, 80, withVerifyIncremental(true))
	hc.app.attachPlatform(&stubRichPlatform{holdRead: true})
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	p := w.pipeline
	n := p.tree.arena.resolve(id)
	w.commitIMECompositionDirect(p.tree, id, st, "x", nil, false, w.currentNow())
	if !n.editableCold().strictBase.active || st.text != "abc" || st.sel != CollapsedSelection(1) {
		t.Fatalf("before revert: active=%v text=%q sel=%v", n.editableCold().strictBase.active, st.text, st.sel)
	}
	w.handleEditablePaste(n, n.editableCold())
	if len(w.async.pasteQueue) != 1 || w.async.pending.Load() != 1 {
		t.Fatal("missing pending paste")
	}
	before := w.captureIMEIdentity(id)
	pasteRev, textRev := st.pasteEditRev, st.textRev
	in := pendingIMEInput{
		op: imeOpCommit, session: before.session, statePtr: st, identity: before, focusSeq: w.focus.pendingSeq,
		commit: platform.IMECommitEvent{Session: before.session, Text: "y"},
	}
	hc.Frame()
	assertFrameOracle(t, hc, "selection-only revert")
	if st.sel != CollapsedSelection(0) || st.textRev != textRev || st.pasteEditRev != pasteRev+1 {
		t.Fatalf("after revert: sel=%v textRev=%d pasteRev=%d", st.sel, st.textRev, st.pasteEditRev)
	}
	if len(w.async.pasteQueue) != 0 || w.async.pending.Load() != 0 {
		t.Fatal("selection-only revert retained a stale async paste")
	}
	if w.ime.editSeq != before.editSeq+1 || w.matchesIMEIdentity(before, true) || !w.matchesPendingIMEIdentity(&in) {
		t.Fatalf("IME identity before=%+v after=%+v", before, w.captureIMEIdentity(id))
	}
	if w.dispatchPendingIMEInput(&in) || st.text != "yabc" {
		t.Fatalf("caret-relative commit was not replayed at the restored caret: %q", st.text)
	}
}

func TestControlledIMEExternal(t *testing.T) {
	st, other := NewTextFieldState("abc"), NewTextFieldState("other")
	control := NewState(ControlledText{Mode: ControlledTextExternal, Text: st.text})
	sibling := NewState(ControlledText{Mode: ControlledTextExternal, Text: other.text})
	style := imeFieldStyle()
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		return Column(
			EditableText(EditableTextSpec{State: st, Controlled: control.Get(cx)}).ID("ed").Style(style),
			EditableText(EditableTextSpec{State: other, Controlled: sibling.Get(cx)}).ID("other").Style(style),
		)
	}), 260, 100, withVerifyIncremental(true))
	w := hc.win
	sink := &spyIMESink{}
	w.setIMECaptureHook(sink)
	id := focusEditableByID(t, hc, "ed")
	ec := w.pipeline.tree.arena.resolve(id).editableCold()
	if !ec.controlledTracked || ec.lastControlled != control.Peek() {
		t.Fatal("equal-text mount did not track the initial epoch")
	}
	compose := func() uint64 {
		t.Helper()
		w.sendPreedit("ni", 2)
		hc.Frame()
		assertFrameOracle(t, hc, "preedit")
		if !w.ime.comp.active || ec.preedit == nil || w.ime.session.id == 0 {
			t.Fatal("expected live and rendered composition")
		}
		return w.ime.session.id
	}
	before := w.captureIMEIdentity(id)
	w.syncIMEAfterControlledCommit(w.pipeline.tree, id, st, false, false, false, false)
	if w.captureIMEIdentity(id) != before || w.ime.sync.syncDirty {
		t.Fatal("unchanged document invalidated IME")
	}
	session := compose()
	before = w.captureIMEIdentity(id)
	sibling.Set(ControlledText{Mode: ControlledTextExternal, Text: "updated", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "sibling update")
	if other.text != "updated" || w.captureIMEIdentity(id) != before || !w.ime.comp.active || ec.preedit == nil {
		t.Fatal("sibling update disturbed the composing field")
	}
	rev, sel := st.textRev, st.sel
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "abc", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "epoch reset")
	if w.ime.comp.active || ec.preedit != nil || w.ime.session.id == session || w.ime.session.id == 0 {
		t.Fatal("epoch reset retained composition or session")
	}
	if st.textRev != rev || st.sel != sel || len(st.undo) != 0 || st.text != "abc" {
		t.Fatal("epoch reset changed the document")
	}
	session = w.ime.session.id
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 1})
	hc.Frame()
	assertFrameOracle(t, hc, "non-composing update")
	last := sink.sets[len(sink.sets)-1]
	if last == nil || last.Text != "changed" || last.ChangeCause != platform.TextChangeExternal || last.Session != session {
		t.Fatalf("D4676 non-composing update: %+v, want session %d", last, session)
	}
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 2})
	hc.Frame()
	assertFrameOracle(t, hc, "epoch reset without preedit")
	if w.ime.session.id == session || w.ime.session.id == 0 {
		t.Fatal("epoch reset did not replace the idle session")
	}
	control.Set(ControlledText{Mode: ControlledTextExternal, Text: "changed", Epoch: 1})
	hc.Frame()
	session = compose()
	control.Set(ControlledText{})
	hc.Frame()
	assertFrameOracle(t, hc, "leave controlled mode")
	if ec.controlledTracked || ec.lastControlled != (ControlledText{}) || !w.ime.comp.active || ec.preedit == nil || w.ime.session.id != session {
		t.Fatal("leaving controlled mode lost preedit or retained the snapshot")
	}
}

func TestControlledIMEMovedState(t *testing.T) {
	st, other := NewTextFieldState("abc"), NewTextFieldState("other")
	move := NewState(false)
	style := imeFieldStyle()
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		a, b := st, other
		if move.Get(cx) {
			a, b = other, st
		}
		return Column(
			EditableText(EditableTextSpec{State: a}).ID("ed").Style(style),
			EditableText(EditableTextSpec{
				State: b, Controlled: ControlledText{Mode: ControlledTextExternal, Text: "other"},
			}).ID("next").Style(style),
		)
	}), 260, 100, withVerifyIncremental(true))
	id := focusEditableByID(t, hc, "ed")
	w := hc.win
	w.sendPreedit("ni", 2)
	hc.SettleSync()
	if !w.ime.comp.active {
		t.Fatal("missing composition before state move")
	}
	move.Set(true)
	hc.Frame()
	assertFrameOracle(t, hc, "moved composing state")
	prev := w.pipeline.tree.arena.resolve(id)
	if w.ime.comp.active || st.text != "other" || prev.dirty&dirtyPaint == 0 {
		t.Fatalf("composition=%v moved text=%q previous host dirty=%v", w.ime.comp.active, st.text, prev.dirty)
	}
	assertSettledOracle(t, hc, "moved composing state")
}

func TestControlledIMEStateSwapClearsSameNodeComposition(t *testing.T) {
	for _, projection := range []bool{true, false} {
		name := "equal"
		if projection {
			name = "sync"
		}
		t.Run(name, func(t *testing.T) {
			state := NewTextFieldState("a")
			nextText := "controlled"
			if projection {
				nextText = "draft"
			}
			next := NewTextFieldState(nextText)
			swapped := NewState(false)
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				current, text := state, "a"
				if swapped.Get(cx) {
					current, text = next, "controlled"
				}
				return EditableText(EditableTextSpec{
					State: current, Controlled: ControlledText{Mode: ControlledTextExternal, Text: text},
				}).ID("ed").Style(imeFieldStyle())
			}), 260, 80, withVerifyIncremental(true))
			w := hc.win
			id := focusEditableByID(t, hc, "ed")
			w.sendPreedit("ni", 2)
			hc.Frame()
			oldSession := w.ime.session.id
			if !w.ime.comp.active || oldSession == 0 {
				t.Fatal("missing composition before state swap")
			}
			swapped.Set(true)
			hc.Frame()
			assertFrameOracle(t, hc, "same-node controlled state swap")
			n := w.pipeline.tree.arena.resolve(id)
			if n == nil || n.editableCold().state != next || next.text != "controlled" {
				t.Fatal("state swap did not commit on the original node")
			}
			newSession := w.ime.session.id
			if w.ime.comp.active || newSession == 0 || newSession == oldSession || w.ime.session.statePtr != next {
				t.Fatalf("composition=%v session=%d/%d state=%p/%p", w.ime.comp.active, oldSession, newSession, state, w.ime.session.statePtr)
			}
			hc.SendText("x")
			if w.ime.session.id != newSession {
				t.Fatalf("plain text rotated the new session: %d -> %d", newSession, w.ime.session.id)
			}
		})
	}
}

func TestControlledIMEDeferredSync(t *testing.T) {
	for _, mode := range []string{"batch", "platform", "skipPaint"} {
		t.Run(mode, func(t *testing.T) {
			st := NewTextFieldState("abc")
			target := NewState("abc")
			style := imeFieldStyle()
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State:      st,
					Controlled: ControlledText{Mode: ControlledTextExternal, Text: target.Get(cx)},
				}).ID("ed").Style(style)
			}), 260, 80, withVerifyIncremental(true))
			w := hc.win
			p := w.pipeline
			sink := &spyIMESink{}
			w.setIMECaptureHook(sink)
			id := focusEditableByID(t, hc, "ed")
			w.sendPreedit("ni", 2)
			hc.SettleSync()
			session, calls := w.ime.session.id, len(sink.sets)
			target.Set("changed")
			wakes := 0
			w.setOnNeedsFrame(func() {
				if p.producingFrame {
					t.Error("controlled commit woke host inside frame")
				}
				wakes++
			})
			run := func() { p.runSyncFrame(p.rootEl, 260, 80, 1) }
			switch mode {
			case "batch":
				hc.app.Batch(run)
			case "platform":
				w.ime.sync.inPlatformSync = true
				run()
				w.ime.sync.inPlatformSync = false
			case "skipPaint":
				hc.app.Batch(func() { p.executeFramePipeline(hc.app, true) })
			}
			assertFrameOracle(t, hc, mode)
			if st.text != "changed" || w.ime.comp.active || w.ime.session.id == session || w.ime.session.id == 0 {
				t.Fatal("controlled update did not invalidate composition")
			}
			if !w.ime.sync.syncDirty || len(sink.sets) != calls {
				t.Fatalf("sync dirty=%v calls=%d want deferred sync", w.ime.sync.syncDirty, len(sink.sets)-calls)
			}
			n := p.tree.arena.resolve(id)
			if mode == "skipPaint" && n.dirty&dirtyPaint == 0 {
				t.Fatal("skipped frame did not preserve paint invalidation")
			}
			if mode != "skipPaint" && wakes == 0 {
				t.Fatal("deferred platform sync did not wake the host")
			}
			assertSettledOracle(t, hc, mode)
			if w.ime.sync.syncDirty || len(sink.sets) != calls+1 || sink.sets[calls].Text != st.text {
				t.Fatal("deferred platform sync did not publish the controlled text once")
			}
		})
	}
}
