package core

import (
	"errors"
	"slices"
	"testing"
)

func TestControlledUnwindDeadHostDoesNotBlockOtherWindow(t *testing.T) {
	for _, unmount := range []bool{false, true} {
		name := "swap"
		if unmount {
			name = "unmount"
		}
		t.Run(name, func(t *testing.T) {
			app := NewApp()
			state := NewTextFieldState("a")
			other := NewTextFieldState("other")
			swapped, trip := NewState(false), true
			hc1 := newEditableTestHC(Column(
				Func(func(cx *Cx) Element {
					current := state
					if swapped.Get(cx) {
						if unmount {
							return Div()
						}
						current = other
					}
					return EditableText(EditableTextSpec{State: current}).ID("unwind-host")
				}),
				Func(func(cx *Cx) Element {
					if swapped.Get(cx) && trip {
						panic("unwind text field host")
					}
					return Div()
				}),
			), app, 240, 120, 1, LayoutDirectionLeftToRight, true)
			defer hc1.Close()
			layerPanickingFrame(t, hc1, func() { swapped.Set(true) })
			trip = false
			if _, _, live := hc1.win.pipeline.tree.hostsLiveTextFieldState(state); live {
				t.Fatal("unwound host still resolves as live")
			}

			hc2 := newEditableTestHC(
				EditableText(EditableTextSpec{State: state}).ID("live-host"),
				app, 240, 120, 1, LayoutDirectionLeftToRight, true,
			)
			defer hc2.Close()
			if got := state.findHostWindow(); got != hc2.win {
				t.Fatalf("diagnostic host = %p, want second window %p", got, hc2.win)
			}
			var appErrors []error
			app.OnError(func(err error) { appErrors = append(appErrors, err) })
			state.reportTextError(errInvalidTextOffset)
			app.flushPendingOnErrors()
			if len(hc1.win.errLedger.entries) != 0 || len(hc2.win.errLedger.entries) != 1 ||
				!errors.Is(hc2.win.errLedger.entries[0], errInvalidTextOffset) || len(appErrors) != 1 ||
				!errors.Is(appErrors[0], errInvalidTextOffset) {
				t.Fatalf("diagnostic routing: w1=%v w2=%v app=%v", hc1.win.errLedger.entries, hc2.win.errLedger.entries, appErrors)
			}
		})
	}
}

func TestControlledProjectionRefreshInvalidatesSameRevisionLayout(t *testing.T) {
	for _, mode := range []ControlledTextMode{ControlledTextStrict, ControlledTextExternal} {
		for _, multi := range []bool{false, true} {
			name := map[ControlledTextMode]string{ControlledTextStrict: "strict", ControlledTextExternal: "external"}[mode]
			if multi {
				name += "_multiline"
			} else {
				name += "_singleline"
			}
			t.Run(name, func(t *testing.T) {
				state := NewTextFieldState("")
				controlled := ControlledText{Mode: mode, Text: "seed"}
				limits := SingleLine()
				if multi {
					limits = MultiLine(1, 4)
				}
				hc := newLayerCore(t, Func(func(*Cx) Element {
					return EditableText(EditableTextSpec{State: state, Controlled: controlled, LineLimits: limits}).
						ID("same-rev-projection").Style(NewStyle().Width(180).Height(100).Build())
				}), withVerifyIncremental(true))
				n := mustLayerNode(t, hc, "same-rev-projection")
				ec := n.editableCold()
				p := hc.pipeline()
				controlled.Text = "AAAA"
				ec.spec.Controlled = controlled
				ec.refreshControlledProjection(p.tree, n)
				env := p.textLayoutEnv(ec.textScaleFixed)
				if multi {
					ec.ensureMultiLineLayout(p.fonts, 160, 1, false, env)
				} else {
					ec.ensureSingleLineLayout(p.fonts, 1, false, env)
				}
				oldPara, oldBlocks := ec.para, ec.blocks
				if ec.layoutTextRev != ec.proj.textRev || (multi && oldBlocks == nil) || (!multi && oldPara == nil) {
					t.Fatal("failed to build the first projected layout")
				}

				controlled.Text = "BBBB"
				ec.spec.Controlled = controlled
				ec.refreshControlledProjection(p.tree, n)
				if ec.frameDocView().text != "BBBB" || ec.resolved || ec.resolvedSig != (editableResolvedSig{}) {
					t.Fatalf("second projection did not reset resolution: view=%q resolved=%v", ec.frameDocView().text, ec.resolved)
				}
				if (multi && ec.blocks != nil) || (!multi && ec.para != nil) {
					t.Fatal("same-revision projection retained its stale layout cache")
				}
				if multi {
					if got := ec.ensureMultiLineLayout(p.fonts, 160, 1, false, env).Text(); got != "BBBB" {
						t.Fatalf("rebuilt blocks = %q, want BBBB", got)
					}
				} else {
					para := ec.ensureSingleLineLayout(p.fonts, 1, false, env)
					if para == oldPara || len(para.Lines) != 1 || len(para.Lines[0].Glyphs) == 0 ||
						para.Lines[0].Glyphs[0].ID == oldPara.Lines[0].Glyphs[0].ID {
						t.Fatal("single-line layout still contains the first projection")
					}
				}
				p.runFrame()
				fieldText, _, _, fieldOK := hc.FieldText("same-rev-projection")
				semantic, found := p.tree.sem.tree.Find("same-rev-projection")
				if state.text != "BBBB" || fieldText != "BBBB" || !fieldOK || !found || semantic.Value() != "BBBB" {
					t.Fatalf("published projection: state=%q field=%q/%v semantic=%q/%v", state.text, fieldText, fieldOK, semantic.Value(), found)
				}
				p.runFrame()
				if ec.frameDocView().text != "BBBB" || ec.layoutTextRev != state.textRev {
					t.Fatal("following frame resurrected a stale layout")
				}
				assertFrameOracle(t, hc, "same-revision controlled projection")
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestControlledStrictDeferredFocusRechecksFinalIntent(t *testing.T) {
	for _, restore := range []bool{true, false} {
		name := "restore_original"
		if !restore {
			name = "move_to_third"
		}
		t.Run(name, func(t *testing.T) {
			stateA, stateB, stateC := NewTextFieldState("a"), NewTextFieldState("b"), NewTextFieldState("c")
			refB, refC := NewRef(), NewRef()
			var changes []string
			hc := newIMEHeadless(t, Column(
				EditableText(EditableTextSpec{
					State: stateA, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					OnChange: func(_ *Cx, value string) { changes = append(changes, value) },
				}).ID("recheck-a").Style(imeFieldStyle()),
				EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
				EditableText(EditableTextSpec{State: stateC}).Ref(refC).Style(imeFieldStyle()),
			), 360, 140, withVerifyIncremental(true))
			idA := focusEditableByID(t, hc, "recheck-a")
			hc.win.sendPreedit("x", 1)
			prevKind := hc.win.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
			completed := false
			defer func() {
				if !completed {
					hc.win.finishInputDispatch(false)
					hc.win.input.popInputKind(prevKind)
				}
			}()
			hc.Focus(uint64(refB.NodeID()))
			hc.Frame()
			if !hc.win.focus.deferred.active || hc.win.focus.deferred.gen != 1 {
				t.Fatal("first focus move did not enqueue a deferred settlement")
			}
			sessionBeforeDrain := hc.win.ime.session.id
			if restore {
				hc.Focus(uint64(idA))
			} else {
				hc.Focus(uint64(refC.NodeID()))
			}
			hc.win.finishInputDispatch(true)
			hc.win.input.popInputKind(prevKind)
			completed = true
			if restore {
				if !hc.win.ime.comp.active || hc.win.ime.comp.text != "x" || stateA.text != "a" ||
					hc.win.ime.session.id != sessionBeforeDrain || len(changes) != 0 || hc.win.focus.deferred.active {
					t.Fatalf("restored focus committed preedit: comp=%+v session=%d/%d changes=%v deferred=%+v",
						hc.win.ime.comp, sessionBeforeDrain, hc.win.ime.session.id, changes, hc.win.focus.deferred)
				}
			} else if len(changes) != 1 || changes[0] != "ax" || hc.win.ime.comp.active {
				t.Fatalf("third-node focus did not commit exactly once: changes=%v comp=%+v", changes, hc.win.ime.comp)
			}
			hc.Frame()
			wantFocus := uint64(refC.NodeID())
			if restore {
				wantFocus = uint64(idA)
			}
			if hc.FocusedNode() != wantFocus {
				t.Fatalf("settled focus = %d, want %d", hc.FocusedNode(), wantFocus)
			}
			assertFrameOracle(t, hc, name)
		})
	}
}

func TestControlledStrictAcceptedUndoRedoPreservesHistory(t *testing.T) {
	state := NewTextFieldState("a")
	state.commitChange("ab", CollapsedSelection(2), editMergeInsert)
	controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "ab"})
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{
			State: state, Controlled: controlled.Get(cx),
			OnChange: func(_ *Cx, value string) {
				controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
			},
		}).ID("accepted-history")
	}), withVerifyIncremental(true))
	focusEditableByID(t, hc, "accepted-history")
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: modKey()})
	hc.Frame()
	if state.text != "a" || state.PeekCanUndo() || !state.PeekCanRedo() || len(state.redo) != 1 {
		t.Fatalf("accepted undo lost redo history: text=%q undo=%d redo=%d", state.text, len(state.undo), len(state.redo))
	}
	hc.win.sendKey(KeyEvent{Key: "z", Modifiers: modKey() | ModifierShift})
	hc.Frame()
	if state.text != "ab" || len(state.undo) != 1 || len(state.redo) != 0 {
		t.Fatalf("accepted redo grew reverse history: text=%q undo=%d redo=%d", state.text, len(state.undo), len(state.redo))
	}
	assertFrameOracle(t, hc, "accepted undo redo")
}

func TestControlledStrictHistoryMutationOutcomes(t *testing.T) {
	for _, outcome := range []string{"reject", "undo_then_insert", "parent_rewrite"} {
		t.Run(outcome, func(t *testing.T) {
			state := NewTextFieldState("a")
			state.commitChange("ab", CollapsedSelection(2), editMergeInsert)
			baseUndo := slices.Clone(state.undo)
			controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "ab"})
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State: state, Controlled: controlled.Get(cx),
					OnChange: func(_ *Cx, value string) {
						switch outcome {
						case "undo_then_insert":
							controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
						case "parent_rewrite":
							controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: "z"})
						}
					},
				}).ID("history-outcome")
			}), withVerifyIncremental(true))
			focusEditableByID(t, hc, "history-outcome")
			n := mustLayerNode(t, hc, "history-outcome")
			ec := n.editableCold()
			if outcome == "undo_then_insert" {
				prevKind := hc.win.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
				hc.win.applyEditableUndoRedo(hc.liveTree(), n, ec, false)
				if ec.strictBase.baseText != "ab" || !ec.strictBase.historyOnly {
					t.Fatalf("undo baseline before insert = %+v", ec.strictBase)
				}
				hc.win.applyEditableInsert(hc.liveTree(), n.id, "x", editMergeInsert)
				if ec.strictBase.baseText != "ab" || ec.strictBase.historyOnly {
					t.Fatalf("mixed baseline after insert = %+v", ec.strictBase)
				}
				hc.win.finishInputDispatch(true)
				hc.win.input.popInputKind(prevKind)
			} else {
				hc.win.sendKey(KeyEvent{Key: "z", Modifiers: modKey()})
			}
			hc.Frame()
			switch outcome {
			case "reject":
				if state.text != "ab" || !slices.Equal(state.undo, baseUndo) || len(state.redo) != 0 {
					t.Fatalf("rejected undo did not restore baseline: text=%q undo=%v redo=%d", state.text, state.undo, len(state.redo))
				}
			case "undo_then_insert":
				if state.text != "ax" || len(state.undo) != 2 || len(state.redo) != 0 ||
					state.undo[1].oldBytes.String() != "b" || state.undo[1].newBytes.String() != "x" {
					t.Fatalf("undo plus insert was not one base-to-final step: text=%q undo=%v", state.text, state.undo)
				}
			case "parent_rewrite":
				if state.text != "z" || len(state.undo) != 2 || len(state.redo) != 0 ||
					state.undo[1].oldBytes.String() != "ab" || state.undo[1].newBytes.String() != "z" {
					t.Fatalf("parent rewrite was not one base-to-final step: text=%q undo=%v", state.text, state.undo)
				}
			}
			assertFrameOracle(t, hc, outcome)
		})
	}
}

func TestControlledStrictPublicMutationsCaptureBaseline(t *testing.T) {
	for _, action := range []string{"set_text", "replace", "edit"} {
		t.Run(action, func(t *testing.T) {
			state := NewTextFieldState("")
			state.commitChange("a", CollapsedSelection(1), editMergeInsert)
			controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State: state, Controlled: controlled.Get(cx),
					OnChange: func(_ *Cx, value string) {
						controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
					},
				}).ID("public-mutation")
			}), withVerifyIncremental(true))
			focusEditableByID(t, hc, "public-mutation")
			ec := mustLayerNode(t, hc, "public-mutation").editableCold()
			switch action {
			case "set_text":
				state.SetText("x")
			case "replace":
				state.Replace(TextRange{Start: 0, End: 1}, "x")
			case "edit":
				state.Edit(func(buf *TextEditBuffer) { buf.Replace(TextRange{Start: 0, End: 1}, "x") })
			}
			if state.text != "x" || !ec.strictBase.active || ec.strictBase.baseText != "a" || len(ec.strictBase.baseUndo) != 1 {
				t.Fatalf("public mutation missed frame baseline: text=%q strict=%+v", state.text, ec.strictBase)
			}
			hc.Frame()
			if state.text != "a" || len(state.undo) != 1 || len(state.redo) != 0 {
				t.Fatalf("rejected public mutation polluted history: text=%q undo=%d redo=%d", state.text, len(state.undo), len(state.redo))
			}
			hc.win.sendKey(KeyEvent{Key: "z", Modifiers: modKey()})
			hc.Frame()
			if state.text != "" || state.PeekCanUndo() || !state.PeekCanRedo() {
				t.Fatalf("undo after public rejection failed: text=%q undo=%d redo=%d", state.text, len(state.undo), len(state.redo))
			}
			assertFrameOracle(t, hc, action)
		})
	}
}

func TestControlledStrictPublicUndoRedoOutcomes(t *testing.T) {
	state := NewTextFieldState("")
	state.commitChange("a", CollapsedSelection(1), editMergeInsert)
	controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{State: state, Controlled: controlled.Get(cx)}).ID("public-history")
	}), withVerifyIncremental(true))
	accept := func() {
		controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: state.text})
		hc.Frame()
	}
	if !state.Undo() {
		t.Fatal("public Undo returned false")
	}
	accept()
	if state.text != "" || !state.PeekCanRedo() {
		t.Fatalf("accepted public undo lost redo: text=%q redo=%d", state.text, len(state.redo))
	}
	if !state.Redo() {
		t.Fatal("public Redo returned false")
	}
	accept()
	if state.text != "a" || len(state.undo) != 1 || len(state.redo) != 0 {
		t.Fatalf("accepted public redo polluted history: text=%q undo=%d redo=%d", state.text, len(state.undo), len(state.redo))
	}
	baseUndo := slices.Clone(state.undo)
	if !state.Undo() {
		t.Fatal("second public Undo returned false")
	}
	hc.Frame()
	if state.text != "a" || !slices.Equal(state.undo, baseUndo) || len(state.redo) != 0 {
		t.Fatalf("rejected public undo did not restore history: text=%q undo=%v redo=%d", state.text, state.undo, len(state.redo))
	}
	assertFrameOracle(t, hc, "public undo redo outcomes")
}

func TestControlledStrictRejectedSelectionTracksExplicitMoves(t *testing.T) {
	state := NewTextFieldState("abc")
	state.SetSelection(CollapsedSelection(0))
	hc := newLayerCore(t, EditableText(EditableTextSpec{
		State: state, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "abc"},
	}).ID("explicit-selection"), withVerifyIncremental(true))
	focusEditableByID(t, hc, "explicit-selection")
	ec := mustLayerNode(t, hc, "explicit-selection").editableCold()
	hc.SendText("x")
	if state.text != "xabc" || ec.strictBase.postEditSel != CollapsedSelection(1) {
		t.Fatalf("setup edit: text=%q post selection=%+v", state.text, ec.strictBase.postEditSel)
	}
	postRev := ec.strictBase.postSelMutationRev
	state.SetSelection(CollapsedSelection(0))
	state.SetSelection(CollapsedSelection(1))
	if state.selMutationRev != postRev+2 {
		t.Fatalf("selection revision = %d, want %d", state.selMutationRev, postRev+2)
	}
	hc.Frame()
	if state.text != "abc" || state.sel != CollapsedSelection(1) {
		t.Fatalf("rejection restored stale base selection: text=%q selection=%+v", state.text, state.sel)
	}
	assertFrameOracle(t, hc, "explicit rejected selection")
}

func TestControlledProjectionRetractionInvalidatesLayout(t *testing.T) {
	for _, multi := range []bool{false, true} {
		name := "singleline"
		if multi {
			name = "multiline"
		}
		t.Run(name, func(t *testing.T) {
			state := NewTextFieldState("seed")
			controlled := ControlledText{Mode: ControlledTextStrict, Text: "seed"}
			limits := SingleLine()
			if multi {
				limits = MultiLine(1, 4)
			}
			hc := newLayerCore(t, Func(func(*Cx) Element {
				return EditableText(EditableTextSpec{State: state, Controlled: controlled, LineLimits: limits}).
					ID("retracted-projection").Style(NewStyle().Width(180).Height(100).Build())
			}), withVerifyIncremental(true))
			n := mustLayerNode(t, hc, "retracted-projection")
			ec, p := n.editableCold(), hc.pipeline()
			ec.spec.Controlled.Text = "AAAA"
			ec.refreshControlledProjection(p.tree, n)
			env := p.textLayoutEnv(ec.textScaleFixed)
			if multi {
				ec.ensureMultiLineLayout(p.fonts, 160, 1, false, env)
			} else {
				ec.ensureSingleLineLayout(p.fonts, 1, false, env)
			}
			ec.resolved = true

			ec.spec.Controlled = controlled
			ec.refreshControlledProjection(p.tree, n)
			if ec.proj != (editableFrameProjection{}) || ec.frameDocView().text != "seed" {
				t.Fatalf("projection was not retracted: %+v", ec.proj)
			}
			if ec.para != nil || ec.blocks != nil || ec.resolved || n.dirty&dirtyLayout == 0 {
				t.Fatalf("retraction kept stale caches: para=%v blocks=%v resolved=%v dirty=%v", ec.para != nil, ec.blocks != nil, ec.resolved, n.dirty)
			}
			p.runFrame()
			if ec.frameDocView().text != "seed" || ec.layoutTextRev != state.textRev {
				t.Fatal("following frame kept the retracted layout")
			}
			assertFrameOracle(t, hc, "retracted controlled projection")
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestControlledStrictRepeatedUndoRedoInOneFramePreservesHistory(t *testing.T) {
	state := NewTextFieldState("a")
	state.commitChange("ab", CollapsedSelection(2), editMergeNone)
	state.commitChange("abc", CollapsedSelection(3), editMergeNone)
	controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "abc"})
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{
			State: state, Controlled: controlled.Get(cx),
			OnChange: func(_ *Cx, value string) {
				controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
			},
		}).ID("repeated-history")
	}), withVerifyIncremental(true))
	focusEditableByID(t, hc, "repeated-history")
	ec := mustLayerNode(t, hc, "repeated-history").editableCold()
	for _, tc := range []struct {
		redo        bool
		text        string
		undo, redoN int
	}{{false, "a", 0, 2}, {true, "abc", 2, 0}} {
		prevKind := hc.win.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
		for range 2 {
			hc.win.applyEditableUndoRedo(hc.liveTree(), mustLayerNode(t, hc, "repeated-history"), ec, tc.redo)
		}
		hc.win.finishInputDispatch(true)
		hc.win.input.popInputKind(prevKind)
		hc.Frame()
		if state.text != tc.text || len(state.undo) != tc.undo || len(state.redo) != tc.redoN {
			t.Fatalf("redo=%v: text=%q undo=%d redo=%d", tc.redo, state.text, len(state.undo), len(state.redo))
		}
	}
	assertFrameOracle(t, hc, "repeated undo redo")
}

func TestControlledStrictNetZeroHistoryInOneFramePreservesHistory(t *testing.T) {
	for _, public := range []bool{false, true} {
		name := "keyboard"
		if public {
			name = "public"
		}
		t.Run(name, func(t *testing.T) {
			state := NewTextFieldState("a")
			state.SetSelection(CollapsedSelection(0))
			state.commitChange("ab", CollapsedSelection(2), editMergeNone)
			state.commitChange("a", CollapsedSelection(1), editMergeNone)
			controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
			accept := true
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{
					State: state, Controlled: controlled.Get(cx),
					OnChange: func(_ *Cx, value string) {
						if accept {
							controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
						}
					},
				}).ID("net-zero-history")
			}), withVerifyIncremental(true))
			focusEditableByID(t, hc, "net-zero-history")
			ec := mustLayerNode(t, hc, "net-zero-history").editableCold()
			b := &ec.strictBase
			for _, tc := range []struct {
				name        string
				startSel    int
				redos       []bool
				reject      bool
				wantSel     int
				undo, redoN int
			}{
				{name: "two_undos", startSel: 1, redos: []bool{false, false}, wantSel: 0, undo: 0, redoN: 2},
				{name: "two_redos", startSel: 0, redos: []bool{true, true}, wantSel: 1, undo: 2, redoN: 0},
				{name: "undo_then_redo", startSel: 0, redos: []bool{false, true}, wantSel: 1, undo: 2, redoN: 0},
				{name: "rejected_undo", startSel: 0, redos: []bool{false}, reject: true, wantSel: 0, undo: 2, redoN: 0},
			} {
				accept = !tc.reject
				state.SetSelection(CollapsedSelection(tc.startSel))
				hc.Frame()
				prevKind := hc.win.input.enterInputDispatchWithKind(inputKindText, 0, PointerMouse, 0, PointerButtonNone)
				for step, redo := range tc.redos {
					switch {
					case public && redo:
						state.Redo()
					case public:
						state.Undo()
					default:
						hc.win.applyEditableUndoRedo(hc.liveTree(), mustLayerNode(t, hc, "net-zero-history"), ec, redo)
					}
					if !b.active || b.baseText != "a" || !b.historyOnly || (step == 0 && state.text != "ab") {
						t.Errorf("%s step %d left the frame baseline: text=%q strict=%+v", tc.name, step, state.text, b)
					}
				}
				hc.win.finishInputDispatch(true)
				hc.win.input.popInputKind(prevKind)
				hc.Frame()
				if state.text != "a" || state.sel != CollapsedSelection(tc.wantSel) ||
					len(state.undo) != tc.undo || len(state.redo) != tc.redoN {
					t.Fatalf("%s: text=%q selection=%+v undo=%d redo=%d, want a/%d/%d/%d", tc.name,
						state.text, state.sel, len(state.undo), len(state.redo), tc.wantSel, tc.undo, tc.redoN)
				}
				assertFrameOracle(t, hc, tc.name)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestControlledStrictPublicHistoryInsideActiveBaseline(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		name := "pure_undo"
		if mixed {
			name = "set_text_between_undos"
		}
		t.Run(name, func(t *testing.T) {
			state := NewTextFieldState("a")
			state.commitChange("ab", CollapsedSelection(2), editMergeNone)
			state.commitChange("abc", CollapsedSelection(3), editMergeNone)
			controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "abc"})
			hc := newLayerCore(t, Func(func(cx *Cx) Element {
				return EditableText(EditableTextSpec{State: state, Controlled: controlled.Get(cx)}).ID("public-active-history")
			}), withVerifyIncremental(true))
			state.Undo()
			wantText, wantUndo, wantRedo := "a", 0, 2
			if mixed {
				state.SetText("zz")
				wantText, wantUndo, wantRedo = "ab", 3, 0
			}
			state.Undo()
			controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: state.text})
			hc.Frame()
			if state.text != wantText || len(state.undo) != wantUndo || len(state.redo) != wantRedo {
				t.Fatalf("accepted history: text=%q undo=%d redo=%d, want %q/%d/%d",
					state.text, len(state.undo), len(state.redo), wantText, wantUndo, wantRedo)
			}
			assertFrameOracle(t, hc, name)
		})
	}
}

func TestControlledUnwindAttachedHostStillBlocksOtherWindow(t *testing.T) {
	app := NewApp()
	state := NewTextFieldState("a")
	failing, trip := NewState(false), true
	hc1 := newEditableTestHC(Column(
		EditableText(EditableTextSpec{State: state}).ID("attached-host"),
		Func(func(cx *Cx) Element {
			if failing.Get(cx) && trip {
				panic("unwind unrelated sibling")
			}
			return Div()
		}),
	), app, 240, 120, 1, LayoutDirectionLeftToRight, true)
	defer hc1.Close()
	layerPanickingFrame(t, hc1, func() { failing.Set(true) })
	trip = false
	hc2 := newEditableTestHC(Div(), app, 240, 120, 1, LayoutDirectionLeftToRight, true)
	defer hc2.Close()
	if !hc1.pipeline().pendingBindingsSync || state.findHostWindow() != hc1.win ||
		!hc2.pipeline().tree.textFieldStateOwnerConflict(state) {
		t.Fatal("unwind released a host that is still attached")
	}
	hc1.Frame()
	if state.findHostWindow() != hc1.win {
		t.Fatal("recovered frame lost its attached host")
	}
}

func TestControlledLiveHostLookupMisses(t *testing.T) {
	state, other := NewTextFieldState("a"), NewTextFieldState("b")
	current := NewState(state)
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{State: current.Get(cx)}).ID("lookup-host")
	}))
	if state.findHostWindow() != hc.win {
		t.Fatal("mounted state has no host")
	}
	current.Set(other)
	hc.Frame()
	if state.ownerApp == nil || state.findHostWindow() != nil {
		t.Fatalf("detached state still has a host: owner=%p", state.ownerApp)
	}
	var missing *treeStore
	if _, _, live := missing.hostsLiveTextFieldState(state); live {
		t.Fatal("nil tree reported a live host")
	}
}

func TestControlledStrictPublicNoOpUndoKeepsBaselineInactive(t *testing.T) {
	state := NewTextFieldState("a")
	hc := newLayerCore(t, EditableText(EditableTextSpec{
		State: state, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
	}).ID("noop-undo"))
	if state.Undo() || mustLayerNode(t, hc, "noop-undo").editableCold().strictBase.active {
		t.Fatal("no-op undo activated a strict baseline")
	}
}

func TestControlledStrictAcceptedUndoWithEpochChangeKeepsRedo(t *testing.T) {
	state := NewTextFieldState("")
	state.commitChange("a", CollapsedSelection(1), editMergeInsert)
	controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
	hc := newLayerCore(t, Func(func(cx *Cx) Element {
		return EditableText(EditableTextSpec{State: state, Controlled: controlled.Get(cx)}).ID("epoch-undo")
	}), withVerifyIncremental(true))
	state.Undo()
	controlled.Set(ControlledText{Mode: ControlledTextStrict, Text: "", Epoch: 1})
	hc.Frame()
	ec := mustLayerNode(t, hc, "epoch-undo").editableCold()
	if state.text != "" || len(state.redo) != 1 || ec.lastControlled.Epoch != 1 {
		t.Fatalf("epoch undo: text=%q redo=%d epoch=%d", state.text, len(state.redo), ec.lastControlled.Epoch)
	}
	assertFrameOracle(t, hc, "accepted undo with epoch change")
}

func TestControlledStrictRejectedPublicUndosRestoreBaseSelection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
		setText  bool
		want     TextSelection
	}{
		{name: "consecutive_undos", want: CollapsedSelection(3)},
		{name: "explicit_selection_then_undo", explicit: true, want: CollapsedSelection(1)},
		{name: "explicit_selection_then_set_text", explicit: true, setText: true, want: CollapsedSelection(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := NewTextFieldState("a")
			state.SetSelection(CollapsedSelection(1))
			state.commitChange("ab", CollapsedSelection(2), editMergeNone)
			state.commitChange("abc", CollapsedSelection(3), editMergeNone)
			baseUndo := slices.Clone(state.undo)
			hc := newLayerCore(t, EditableText(EditableTextSpec{
				State: state, Controlled: ControlledText{Mode: ControlledTextStrict, Text: "abc"},
			}).ID("rejected-public-undos"), withVerifyIncremental(true))
			b := &mustLayerNode(t, hc, "rejected-public-undos").editableCold().strictBase
			state.Undo()
			postRev := b.postSelMutationRev
			if tc.explicit {
				state.SetSelection(CollapsedSelection(0))
			}
			if tc.setText {
				state.SetText("zz")
			} else {
				state.Undo()
			}
			// Undo itself moves the caret to its history entry; SetText keeps the explicit one.
			if !b.active || b.baseSel != CollapsedSelection(3) || b.postSelMutationRev != postRev ||
				(tc.explicit && state.sel != tc.want) {
				t.Fatalf("before rejection: selection=%+v strict=%+v", state.sel, b)
			}
			hc.Frame()
			if state.text != "abc" || state.sel != tc.want || !slices.Equal(state.undo, baseUndo) || len(state.redo) != 0 {
				t.Fatalf("rejected: text=%q selection=%+v want=%+v undo=%d redo=%d",
					state.text, state.sel, tc.want, len(state.undo), len(state.redo))
			}
			assertFrameOracle(t, hc, tc.name)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestControlledOracleComparesStrictHistoryFields(t *testing.T) {
	state := NewTextFieldState("a")
	src := &RenderNode{cold: &nodeCold{editable: &editableCold{
		state: state,
		strictBase: strictFrameBaseline{
			active: true, state: state, historyOnly: true, historyPostRev: 7, postSelMutationRev: 9,
		},
	}}}
	for _, tc := range []struct {
		name   string
		mutate func(*strictFrameBaseline)
	}{
		{"historyOnly", func(b *strictFrameBaseline) { b.historyOnly = false }},
		{"historyPostRev", func(b *strictFrameBaseline) { b.historyPostRev++ }},
		{"postSelMutationRev", func(b *strictFrameBaseline) { b.postSelMutationRev++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := &RenderNode{}
			clonePreFrameCold(&treeStore{}, src, ref)
			if err := compareNodeEditable("strict", src, ref); err != nil {
				t.Fatalf("cloned baseline differs: %v", err)
			}
			tc.mutate(&ref.cold.editable.strictBase)
			if err := compareNodeEditable("strict", src, ref); err == nil {
				t.Fatal("oracle missed a strict baseline mismatch")
			}
		})
	}
}
