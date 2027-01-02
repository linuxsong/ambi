package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledValidation(t *testing.T) {
	s := NewTextFieldState("old")
	build := func(mode ControlledTextMode) {
		tree := newTreeStore(NewApp())
		tree.runRoot(EditableText(EditableTextSpec{State: s, Controlled: ControlledText{Mode: mode, Text: "\xff"}}), true)
	}
	expectPanicIs(t, errInvalidControlledTextMode, func() { build(ControlledTextExternal + 1) })
	expectPanicIs(t, errInvalidUTF8Text, func() { build(ControlledTextStrict) })
	build(ControlledTextNone)
}

func TestControlledOneFrame(t *testing.T) {
	for _, limits := range []LineLimits{SingleLine(), MultiLine(1, 3)} {
		s := NewTextFieldState("")
		const initial = "a\n界"
		target := NewState(initial)
		hc := newLayerCore(t, Func(func(cx *Cx) Element {
			return EditableText(EditableTextSpec{
				State: s, LineLimits: limits, Placeholder: "empty",
				Controlled:        ControlledText{Mode: ControlledTextExternal, Text: target.Get(cx)},
				InputFilter:       func(TextEditChange) (string, TextSelection, bool) { panic("unexpected filter") },
				OnChange:          func(*Cx, string) { panic("unexpected change") },
				OnSelectionChange: func(*Cx, TextSelection) { panic("unexpected selection") },
				OnEditEnd:         func(*Cx, EditEndEvent) { panic("unexpected edit end") },
			}).ID("field")
		}), withVerifyIncremental(true))
		p := hc.pipeline()
		ec := mustLayerNode(t, hc, "field").editableCold()
		check := func(want string) {
			t.Helper()
			assertFrameOracle(t, hc, want)
			sn, found := p.tree.sem.tree.Find("field")
			if !found || sn.Value() != want || s.text != want || ec.layoutTextRev != s.textRev || ec.resolvedSig.sel != s.sel {
				t.Fatalf("want %q, sem=%q live=%q rev=%d/%d sel=%v/%v", want, sn.Value(), s.text, ec.layoutTextRev, s.textRev, ec.resolvedSig.sel, s.sel)
			}
			if p.hasFrameWork() || ec.proj.kind != controlledProjNone || ec.strictBase.active {
				t.Fatal("unsettled field after publish")
			}
			assertNoVerifyErr(t, hc)
		}
		check(initial)
		if s.PeekCanUndo() || s.sel != CollapsedSelection(len(initial)) || s.textRev != 1 {
			t.Fatalf("initial history=%d selection=%v revision=%d", len(s.undo), s.sel, s.textRev)
		}
		const next = "b\t\x01\nnew"
		var wakes int
		hc.win.setOnNeedsFrame(func() { wakes++ })
		staged := false
		p.beforePublishStepHook = func(step int) {
			if step == 4 {
				staged = true
				if s.text != initial || ec.frameDocView().text != next || ec.layoutTextRev != s.textRev+1 {
					t.Fatal("backing state or layout published at the wrong time")
				}
			}
		}
		hc.Run(func(any) { target.Set(next); wakes = 0 })
		p.beforePublishStepHook = nil
		check(next)
		if !staged || wakes != 0 || !s.PeekCanUndo() {
			t.Fatalf("staged=%v wakes=%d history=%d", staged, wakes, len(s.undo))
		}
		hc.Run(func(any) { s.SetText("draft") })
		check("draft")
		hc.Run(func(any) { target.Set("") })
		check("")
		if ec.placeholderPara == nil {
			t.Fatal("missing projected placeholder")
		}
	}
}

func TestControlledNonInteractive(t *testing.T) {
	states := []*TextFieldState{NewTextFieldState(""), NewTextFieldState(""), NewTextFieldState(""), NewTextFieldState("")}
	field := func(i int) *EditableTextElement {
		return EditableText(EditableTextSpec{State: states[i], ReadOnly: i == 0, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "content"}})
	}
	hc := newLayerCore(t, Column(field(0), field(1).Disabled(true), field(2).Style(NewStyle().Hidden(true).Build()), WithSemantics(NewSemantics().Secure(true).Build(), field(3))), withVerifyIncremental(true))
	assertFrameOracle(t, hc, "noninteractive")
	for i, s := range states {
		if s.text != "content" || s.PeekCanUndo() {
			t.Fatalf("field %d: text=%q history=%d", i, s.text, len(s.undo))
		}
	}
}

func TestControlledStrictCallbacks(t *testing.T) {
	for _, action := range []string{"clear", "rewrite", "set-base", "move", "paste", "multiple"} {
		t.Run(action, func(t *testing.T) { checkStrictCallback(t, action) })
	}
}

func checkStrictCallback(t *testing.T, action string) {
	t.Helper()
	s := NewTextFieldState("a")
	target := NewState("ab")
	s.commitChange("ab", CollapsedSelection(2), editMergeInsert)
	changes := 0
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{
			State: s, Controlled: ControlledText{Mode: ControlledTextStrict, Text: target.Get(cx)},
			OnChange: func(*Cx, string) {
				changes++
				switch action {
				case "clear":
					s.ClearHistory()
				case "rewrite":
					target.Set("fixed")
					s.SetText("fixed")
				case "set-base":
					s.SetText("ab")
				case "move":
					s.SetSelection(CollapsedSelection(0))
				}
			},
		}).ID("field")
	}), withVerifyIncremental(true))
	id := focusEditableByID(t, hc, "field")
	ec := hc.liveTree().arena.resolve(id).editableCold()
	w := hc.win
	if action == "paste" {
		w.dispatchPasteSync(platform.PasteData{HasText: true, Text: strings.Repeat("z", 65*1024)})
		if len(s.undo) != 0 || s.historyClearRev != 0 {
			t.Fatalf("expected internal budget eviction: undo=%d redo=%d clearRev=%d textLen=%d", len(s.undo), len(s.redo), s.historyClearRev, len(s.text))
		}
	} else {
		hc.SendText("x")
	}
	if action == "multiple" {
		func() {
			prevKind := w.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
			completed := false
			defer func() {
				w.finishInputDispatch(completed)
				w.input.popInputKind(prevKind)
			}()
			w.applyEditableInsert(hc.liveTree(), id, "y", editMergeInsert)
			completed = true
		}()
		if ec.strictBase.baseText != "ab" || s.text != "abxy" || changes != 2 {
			t.Fatalf("lost the first baseline: base=%q text=%q changes=%d", ec.strictBase.baseText, s.text, changes)
		}
	} else if changes != 1 {
		t.Fatalf("edits=%d", changes)
	}
	if !ec.strictBase.active || !w.focus.activeEdit.editedSinceFocus {
		t.Fatal("missing strict edit")
	}
	if action == "set-base" && (ec.strictBase.baseLastMerge != editMergeInsert || ec.strictBase.postCoalesceBreakRev == s.coalesceBreakRev) {
		t.Fatal("callback merge barrier not captured")
	}
	rev := s.textRev
	hc.Frame()
	assertFrameOracle(t, hc, action)
	if ec.strictBase.active || w.focus.activeEdit.editedSinceFocus != (action == "rewrite") {
		t.Fatal("incorrect focus or baseline after publish")
	}
	switch action {
	case "clear":
		if s.PeekCanUndo() || s.PeekCanRedo() || s.text != "ab" {
			t.Fatal("clear resurrected history")
		}
	case "rewrite":
		if s.text != "fixed" || s.textRev != rev || !s.Undo() || s.text != "ab" || !s.Undo() || s.text != "a" {
			t.Fatal("rewrite retained an unpublished intermediate state")
		}
	default:
		if action == "set-base" && s.lastMerge != editMergeNone {
			t.Fatal("merge crossed a callback")
		}
		if action == "move" && s.sel != CollapsedSelection(0) {
			t.Fatal("selection moved after edit was lost")
		}
		if s.text != "ab" || !s.Undo() || s.text != "a" {
			t.Fatal("rejected edit lost visible undo history")
		}
	}
}

func TestControlledStrictSameFrameEditsPreserveMergeBarrier(t *testing.T) {
	for _, tc := range []struct {
		name    string
		barrier bool
		ime     bool
	}{
		{name: "text_barrier", barrier: true},
		{name: "text_no_barrier"},
		{name: "ime_no_barrier", ime: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewTextFieldState("")
			s.commitChange("a", CollapsedSelection(1), editMergeInsert)
			changes := 0
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{
				State:      s,
				Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
				OnChange: func(*Cx, string) {
					changes++
					if tc.barrier && changes == 1 {
						s.SetSelection(s.sel)
					}
				},
			}).ID("merge-barrier").Style(imeFieldStyle()), 160, 60)
			id := focusEditableByID(t, hc, "merge-barrier")
			ec := hc.liveTree().arena.resolve(id).editableCold()
			if tc.ime {
				hc.win.commitIMECompositionDirect(hc.liveTree(), id, s, "x", nil, false, hc.win.currentNow())
				hc.win.commitIMECompositionDirect(hc.liveTree(), id, s, "y", nil, false, hc.win.currentNow())
			} else {
				hc.SendText("x")
				func() {
					prevKind := hc.win.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
					completed := false
					defer func() {
						hc.win.finishInputDispatch(completed)
						hc.win.input.popInputKind(prevKind)
					}()
					hc.win.applyEditableInsert(hc.liveTree(), id, "y", editMergeInsert)
					completed = true
				}()
			}
			if s.text != "axy" || changes != 2 || !ec.strictBase.active {
				t.Fatalf("same-frame edits: text=%q changes=%d baseline=%+v", s.text, changes, ec.strictBase)
			}
			barrier := ec.strictBase.postCoalesceBreakRev != s.coalesceBreakRev
			if barrier != tc.barrier {
				t.Fatalf("merge barrier retained=%v, want %v (post=%d current=%d)",
					barrier, tc.barrier, ec.strictBase.postCoalesceBreakRev, s.coalesceBreakRev)
			}
			hc.Frame()
			if s.text != "a" {
				t.Fatalf("strict rejection text=%q, want a", s.text)
			}
			wantMerge := editMergeInsert
			wantUndo := ""
			if tc.barrier {
				wantMerge = editMergeNone
				wantUndo = "a"
			}
			if s.lastMerge != wantMerge {
				t.Fatalf("post-rejection merge=%v, want %v", s.lastMerge, wantMerge)
			}
			s.commitChange("az", CollapsedSelection(2), editMergeInsert)
			if !s.Undo() || s.text != wantUndo {
				t.Fatalf("undo after rejection returned %q, want %q", s.text, wantUndo)
			}
		})
	}
}

func TestControlledStrictClearRejectedSelection(t *testing.T) {
	for _, action := range []string{"reject", "move", "rewrite"} {
		t.Run(action, func(t *testing.T) {
			s := NewTextFieldState("a")
			s.SetSelection(CollapsedSelection(0))
			control := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
			changes := 0
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State:      s,
					Controlled: control.Get(cx),
					OnChange: func(*Cx, string) {
						changes++
						s.ClearHistory()
						switch action {
						case "move":
							s.SetSelection(CollapsedSelection(len(s.text)))
						case "rewrite":
							control.Set(ControlledText{Mode: ControlledTextStrict, Text: "fixed"})
							s.SetText("fixed")
						}
					},
				}).ID("clear-selection")
			}), withVerifyIncremental(true))
			focusEditableByID(t, hc, "clear-selection")
			hc.SendText("x")
			if changes != 1 {
				t.Fatalf("OnChange calls=%d, want one", changes)
			}
			hc.Frame()
			wantText := "a"
			wantSel := CollapsedSelection(0)
			if action != "reject" {
				wantSel = CollapsedSelection(1)
			}
			if action == "rewrite" {
				wantText = "fixed"
			}
			if s.text != wantText || s.sel != wantSel || s.PeekCanUndo() || s.PeekCanRedo() {
				t.Fatalf("clear projection: text=%q sel=%v undo=%v redo=%v, want %q/%v/empty",
					s.text, s.sel, s.PeekCanUndo(), s.PeekCanRedo(), wantText, wantSel)
			}
			assertFrameOracle(t, hc, "StrictClear "+action)
		})
	}
}

func TestControlledUnwind(t *testing.T) {
	for _, kind := range []string{"new", "swap", "overlay", "epoch"} {
		t.Run(kind, func(t *testing.T) { checkControlledUnwind(t, kind) })
	}
}

func TestControlledUnwindBeforePublishPreservesSnapshots(t *testing.T) {
	for _, mode := range []ControlledTextMode{ControlledTextStrict, ControlledTextExternal} {
		t.Run(map[ControlledTextMode]string{ControlledTextStrict: "strict", ControlledTextExternal: "external"}[mode], func(t *testing.T) {
			state := NewTextFieldState("a")
			control := NewState(ControlledText{Mode: mode, Text: "a"})
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{State: state, Controlled: control.Get(cx)}).ID("field")
			}), withVerifyIncremental(true))
			id := focusEditableByID(t, hc, "field")
			ec := hc.liveTree().arena.resolve(id).editableCold()
			if mode == ControlledTextStrict {
				hc.SendText("x")
			} else {
				control.Set(ControlledText{Mode: mode, Text: "b", Epoch: 1})
			}
			oldControlledState := ec.controlledState
			oldLastControlled := ec.lastControlled
			oldStrictBase := ec.strictBase
			oldStrictBase.baseUndo = slices.Clone(oldStrictBase.baseUndo)
			oldStrictBase.baseRedo = slices.Clone(oldStrictBase.baseRedo)

			p := hc.pipeline()
			reached := false
			p.beforePublishStepHook = func(step int) {
				if step == 4 {
					reached = true
					panic("publish")
				}
			}
			layerPanickingFrame(t, hc, func() {})
			p.beforePublishStepHook = nil
			if !reached {
				t.Fatal("frame did not reach the pre-publish projection")
			}
			if ec.controlledState != oldControlledState || ec.lastControlled != oldLastControlled ||
				!strictFrameBaselineEqual(&ec.strictBase, &oldStrictBase) {
				t.Fatalf("unwind changed controlled snapshots: state=%p/%p last=%+v/%+v strict=%+v/%+v",
					ec.controlledState, oldControlledState, ec.lastControlled, oldLastControlled, ec.strictBase, oldStrictBase)
			}
			if ec.proj != (editableFrameProjection{}) {
				t.Fatalf("unwind retained projection: %+v", ec.proj)
			}
			if mode == ControlledTextStrict && (state.text != "ax" || !ec.strictBase.active) {
				t.Fatalf("strict unwind lost its edit or baseline: text=%q strict=%+v", state.text, ec.strictBase)
			}
			if mode == ControlledTextExternal && state.text != "a" {
				t.Fatalf("external unwind published %q", state.text)
			}
			hc.Frame()
			assertFrameOracle(t, hc, "recovered pre-publish unwind")
		})
	}
}

func checkControlledUnwind(t *testing.T, kind string) {
	t.Helper()
	before, after := NewTextFieldState("original"), NewTextFieldState("")
	change := NewState(false)
	if kind == "epoch" {
		after = before
	}
	field := func(cx *Cx) Element {
		if !change.Get(cx) {
			if kind == "new" || kind == "overlay" {
				return Div()
			}
			return EditableText(EditableTextSpec{State: before, Controlled: ControlledText{Mode: ControlledTextExternal, Text: "original"}}).ID("field")
		}
		target := "published"
		if kind == "epoch" {
			target = "original"
		}
		return EditableText(EditableTextSpec{State: after, Controlled: ControlledText{Mode: ControlledTextExternal, Text: target, Epoch: 1}}).ID("field")
	}
	first := Func(field)
	if kind == "overlay" {
		first = Overlay(OverlaySpec{Position: &Point{}, Content: field})
	}
	phase1 := kind == "new" || kind == "swap"
	trip := true
	hc := newLayerCore(t, Column(first, Func(func(cx *Cx) Element {
		if change.Get(cx) && phase1 && trip {
			panic("phase one")
		}
		return Div()
	})), withVerifyIncremental(true))
	p := hc.pipeline()
	oldEntry := p.tree.textFieldHosts[before]
	if !phase1 {
		p.beforePublishStepHook = func(step int) {
			if step == 4 {
				panic("publish")
			}
		}
	}
	layerPanickingFrame(t, hc, func() { change.Set(true) })
	p.beforePublishStepHook = nil
	trip = false
	if !p.pendingBindingsSync || before.text != "original" || (before != after && after.text != "") || p.tree.textFieldHosts[before] != oldEntry {
		t.Fatal("failed frame published state or changed subscriptions")
	}
	var found bool
	p.tree.walkLiveEditables(func(ec *editableCold, _ *treeStore, _ *RenderNode) {
		if ec.state == after {
			found = true
			if ec.proj.kind != controlledProjNone || ec.resolved || ec.para != nil {
				t.Fatal("stale projection after unwind")
			}
		}
	})
	if !found {
		t.Fatal("interrupted frame never reached the editable")
	}
	hc.Frame()
	assertLayerFrameOK(t, hc, "recovered")
	n := mustLayerNode(t, hc, "field")
	if p.pendingBindingsSync || p.tree.textFieldHosts[after].nodeID != n.id || after.textDep.src.subs.len() != 1 || after.selDep.src.subs.len() != 1 {
		t.Fatal("recovered host did not subscribe exactly once")
	}
	if before != after && (after.text != "published" || before.textDep.src.subs.len() != 0 || before.selDep.src.subs.len() != 0) {
		t.Fatal("recovery did not commit the new state and detach the previous state")
	}
	assertNoVerifyErr(t, hc)
}

func TestControlledUnwindStateSwapRestoresStrictBaseline(t *testing.T) {
	state, next := NewTextFieldState("a"), NewTextFieldState("")
	swapped := NewState(false)
	trip := true
	hc := newLayerCore(t, Column(
		Func(func(cx *Cx) Element {
			current := state
			if swapped.Get(cx) {
				current = next
			}
			return EditableText(EditableTextSpec{
				State: current, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
			}).ID("field")
		}),
		Func(func(cx *Cx) Element {
			if swapped.Get(cx) && trip {
				panic("phase one")
			}
			return Div()
		}),
	), withVerifyIncremental(true))
	id := focusEditableByID(t, hc, "field")
	w := hc.win
	editedBefore := w.focus.activeEdit.editedSinceFocus
	hc.SendText("x")
	if state.text != "ax" || !w.focus.activeEdit.editedSinceFocus {
		t.Fatal("missing strict edit before unwind")
	}
	layerPanickingFrame(t, hc, func() { swapped.Set(true) })
	trip = false
	ec := hc.pipeline().tree.arena.resolve(id).editableCold()
	if ec.controlledState != state || !ec.strictBase.active || ec.strictBase.state != state {
		t.Fatalf("unwind state=%p/%p controlled=%p/%p tracked=%v strict=%+v", ec.state, state, ec.controlledState, state, ec.controlledTracked, ec.strictBase)
	}
	var proj editableFrameProjection
	p := hc.pipeline()
	p.beforePublishStepHook = func(step int) {
		if step == 4 {
			proj = ec.proj
		}
	}
	swapped.Set(false)
	hc.Frame()
	p.beforePublishStepHook = nil
	if ec.state != state || proj.kind != controlledProjStrictRevert || state.text != "a" || state.PeekCanUndo() ||
		w.focus.activeEdit.editedSinceFocus != editedBefore {
		t.Fatalf("recovery projection=%v text=%q undo=%v edited=%v/%v", proj.kind, state.text, state.PeekCanUndo(), w.focus.activeEdit.editedSinceFocus, editedBefore)
	}
	assertFrameOracle(t, hc, "strict state-swap unwind")
}

func TestControlledUnwindStateSwapRestoresExternalEpoch(t *testing.T) {
	state, next := NewTextFieldState("original"), NewTextFieldState("")
	swapped := NewState(false)
	epoch := NewState(uint64(0))
	trip := true
	hc := newLayerCore(t, Column(
		Func(func(cx *Cx) Element {
			current := state
			if swapped.Get(cx) {
				current = next
			}
			return EditableText(EditableTextSpec{
				State: current,
				Controlled: ControlledText{
					Mode: ControlledTextExternal, Text: "original", Epoch: epoch.Get(cx),
				},
			}).ID("field").Style(imeFieldStyle())
		}),
		Func(func(cx *Cx) Element {
			if swapped.Get(cx) && trip {
				panic("phase one")
			}
			return Div()
		}),
	), withVerifyIncremental(true))
	id := focusEditableByID(t, hc, "field")
	w := hc.win
	w.sendPreedit("ni", 2)
	hc.Frame()
	oldSession := w.ime.session.id
	if !w.ime.comp.active || oldSession == 0 {
		t.Fatal("missing composition before unwind")
	}
	layerPanickingFrame(t, hc, func() {
		epoch.Set(1)
		swapped.Set(true)
	})
	trip = false
	ec := hc.pipeline().tree.arena.resolve(id).editableCold()
	if ec.controlledState != state || ec.lastControlled.Epoch != 0 || !w.ime.comp.active {
		t.Fatalf("unwind state=%p/%p controlled=%p/%p last=%+v composition=%+v", ec.state, state, ec.controlledState, state, ec.lastControlled, w.ime.comp)
	}
	var proj editableFrameProjection
	p := hc.pipeline()
	p.beforePublishStepHook = func(step int) {
		if step == 4 {
			proj = ec.proj
		}
	}
	swapped.Set(false)
	hc.Frame()
	p.beforePublishStepHook = nil
	if ec.state != state || proj.kind != controlledProjEpochReset || !proj.epochChanged || w.ime.comp.active ||
		w.ime.session.id == oldSession || w.ime.session.id == 0 || state.text != "original" {
		t.Fatalf("recovery projection=%+v composition=%v session=%d/%d text=%q", proj, w.ime.comp.active, oldSession, w.ime.session.id, state.text)
	}
	assertFrameOracle(t, hc, "external epoch state-swap unwind")
}

func TestControlledSuccessfulStateSwapDropsOldSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode ControlledTextMode
	}{{"none", ControlledTextNone}, {"strict", ControlledTextStrict}, {"external", ControlledTextExternal}} {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			state, next := NewTextFieldState("a"), NewTextFieldState("next")
			swapped := NewState(false)
			control := NewState(ControlledText{Mode: mode, Text: "a"})
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				current := state
				if swapped.Get(cx) {
					current = next
				}
				return EditableText(EditableTextSpec{State: current, Controlled: control.Get(cx)}).ID("field")
			}), withVerifyIncremental(true))
			id := focusEditableByID(t, hc, "field")
			hc.SendText("x")
			swapped.Set(true)
			hc.Frame()
			ec := hc.pipeline().tree.arena.resolve(id).editableCold()
			wantControlledState := next
			if mode == ControlledTextNone {
				wantControlledState = nil
			}
			if ec.controlledState != wantControlledState || ec.strictBase.active {
				t.Fatal("successful swap retained the previous controlled snapshot")
			}
			var proj editableFrameProjection
			p := hc.pipeline()
			p.beforePublishStepHook = func(step int) {
				if step == 4 {
					proj = ec.proj
				}
			}
			swapped.Set(false)
			hc.Frame()
			p.beforePublishStepHook = nil
			wantText, wantKind := "a", controlledProjSync
			if mode == ControlledTextNone {
				wantText, wantKind = "ax", controlledProjNone
			}
			if proj.kind != wantKind || state.text != wantText || ec.strictBase.active {
				t.Fatalf("mode=%d projection=%v text=%q strictBase=%v", mode, proj.kind, state.text, ec.strictBase.active)
			}
			assertFrameOracle(t, hc, "successful state swap")
		})
	}
}
