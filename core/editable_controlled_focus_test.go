package core

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlledStrictCompositionDefersFocusSettlement(t *testing.T) {
	for _, trigger := range []string{"cx_focus", "ref_focus", "cx_blur", "modal", "nonmodal"} {
		t.Run(trigger, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			stateB := NewTextFieldState("b")
			refB := NewRef()
			refOverlay := NewRef()
			open := NewState(false)
			var changes []string
			var changeFocus []NodeID
			var editEnds []EditEndEvent
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				children := []Element{
					EditableText(EditableTextSpec{
						State:      stateA,
						Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
						OnChange: func(cx *Cx, value string) {
							changes = append(changes, value)
							changeFocus = append(changeFocus, cx.FocusedNode())
						},
						OnEditEnd: func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
					}).ID("strict-a").Style(imeFieldStyle()),
					EditableText(EditableTextSpec{State: stateB}).ID("strict-b").Ref(refB).Style(imeFieldStyle()),
				}
				if open.Get(cx) {
					children = append(children, Overlay(OverlaySpec{
						Position:    &Point{X: 220, Y: 10},
						Modal:       trigger == "modal",
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().Ref(refOverlay).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
						},
					}))
				}
				return Column(children...)
			}), 320, 160)
			w := hc.win
			idA := focusEditableByID(t, hc, "strict-a")
			w.sendPreedit("x", 1)
			if !w.ime.comp.active {
				t.Fatal("missing active strict composition")
			}
			hc.Run(func(any) {
				cx := w.pipeline.tree.baseCx()
				switch trigger {
				case "cx_focus":
					cx.Focus(refB.NodeID())
				case "ref_focus":
					refB.Focus(cx)
				case "cx_blur":
					cx.Blur()
				case "modal", "nonmodal":
					open.Set(true)
				}
			})
			if len(changes) != 1 || changes[0] != "ax" || len(changeFocus) != 1 || changeFocus[0] != idA {
				t.Fatalf("deferred OnChange = values %v focus %v, want one ax callback on A %d", changes, changeFocus, idA)
			}
			if len(editEnds) != 0 || hc.FocusedNode() != uint64(idA) || !w.focus.deferred.active {
				t.Fatalf("frame N settled focus: focus=%d deferred=%v editEnds=%v", hc.FocusedNode(), w.focus.deferred.active, editEnds)
			}
			assertFrameOracle(t, hc, "strict deferred focus frame N")

			hc.Frame()
			wantFocus := uint64(0)
			switch trigger {
			case "cx_focus", "ref_focus":
				wantFocus = uint64(refB.NodeID())
			case "modal", "nonmodal":
				wantFocus = uint64(refOverlay.NodeID())
			}
			if hc.FocusedNode() != wantFocus || w.focus.deferred.active {
				t.Fatalf("frame N+1 focus=%d deferred=%v, want %d/false", hc.FocusedNode(), w.focus.deferred.active, wantFocus)
			}
			if stateA.PeekText() != "a" || len(editEnds) != 1 || editEnds[0].Changed {
				t.Fatalf("strict reject settlement: text=%q editEnds=%v", stateA.PeekText(), editEnds)
			}
			assertFrameOracle(t, hc, "strict deferred focus frame N+1")
		})
	}
}

func TestControlledStrictDeferredFocusOutcomes(t *testing.T) {
	for _, outcome := range []string{"reject", "accept", "rewrite"} {
		for _, priorEdit := range []bool{false, true} {
			name := outcome
			if priorEdit {
				name += "/prior_edit"
			}
			t.Run(name, func(t *testing.T) {
				stateA := NewTextFieldState("a")
				stateA.SetSelection(CollapsedSelection(1))
				stateB := NewTextFieldState("b")
				control := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
				refB := NewRef()
				compositionStarted := false
				var editEnds []EditEndEvent
				hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
					return Column(
						EditableText(EditableTextSpec{
							State:      stateA,
							Controlled: control.Get(cx),
							OnChange: func(_ *Cx, value string) {
								if priorEdit && !compositionStarted {
									control.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
									return
								}
								switch outcome {
								case "accept":
									control.Set(ControlledText{Mode: ControlledTextStrict, Text: value})
								case "rewrite":
									control.Set(ControlledText{Mode: ControlledTextStrict, Text: "fixed"})
									stateA.SetText("fixed")
								}
							},
							OnEditEnd: func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
						}).ID("outcome-a").Style(imeFieldStyle()),
						EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
					)
				}), 320, 120)
				idA := focusEditableByID(t, hc, "outcome-a")
				if priorEdit {
					hc.SendText("p")
					hc.Frame()
					if stateA.PeekText() != "ap" {
						t.Fatalf("accepted prior edit = %q, want ap", stateA.PeekText())
					}
					assertFrameOracle(t, hc, "accepted prior edit")
				}
				compositionStarted = true
				hc.win.sendPreedit("x", 1)
				hc.Focus(uint64(refB.NodeID()))
				hc.Frame()
				if hc.FocusedNode() != uint64(idA) || len(editEnds) != 0 {
					t.Fatalf("frame N focus=%d editEnds=%v", hc.FocusedNode(), editEnds)
				}
				hc.Frame()
				wantText := "fixed"
				switch outcome {
				case "accept":
					wantText = "ax"
					if priorEdit {
						wantText = "apx"
					}
				case "reject":
					wantText = "a"
					if priorEdit {
						wantText = "ap"
					}
				}
				if stateA.PeekText() != wantText || hc.FocusedNode() != uint64(refB.NodeID()) {
					t.Fatalf("settled text=%q focus=%d, want %q/%d", stateA.PeekText(), hc.FocusedNode(), wantText, refB.NodeID())
				}
				wantChanged := priorEdit || outcome != "reject"
				if len(editEnds) != 1 || editEnds[0].Changed != wantChanged {
					t.Fatalf("editEnds=%v, want one Changed=%v", editEnds, wantChanged)
				}
				if !priorEdit && outcome != "reject" {
					if !stateA.Undo() || stateA.PeekText() != "a" {
						t.Fatalf("undo exposed an intermediate strict composition: text=%q", stateA.PeekText())
					}
				}
				assertFrameOracle(t, hc, "strict outcome after focus settlement")
			})
		}
	}
}

func TestControlledStrictInputFilterFocusOnOpenConverges(t *testing.T) {
	for _, settling := range []string{"frames", "settle_sync"} {
		t.Run(settling, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			open := NewState(false)
			refOverlay := NewRef()
			var editEnds []EditEndEvent
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				var overlay Element
				if open.Get(cx) {
					overlay = Overlay(OverlaySpec{
						Position:    &Point{X: 220, Y: 10},
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().Ref(refOverlay).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
						},
					})
				}
				return Column(
					EditableText(EditableTextSpec{
						State:       stateA,
						Controlled:  ControlledText{Mode: ControlledTextStrict, Text: "a"},
						InputFilter: func(TextEditChange) (string, TextSelection, bool) { return "", TextSelection{}, false },
						OnEditEnd:   func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
					}).ID("filtered-a").Style(imeFieldStyle()),
					overlay,
				)
			}), 320, 120)
			focusEditableByID(t, hc, "filtered-a")
			hc.win.sendPreedit("x", 1)
			hc.Run(func(any) { open.Set(true) })
			if settling == "frames" {
				if !hc.win.focus.deferred.active {
					t.Fatal("input filter rejection did not enter deferred settlement")
				}
				hc.Frame()
			} else {
				hc.SettleSync()
			}
			if hc.FocusedNode() != uint64(refOverlay.NodeID()) || hc.win.focus.deferred.active {
				t.Fatalf("filtered focus did not converge: focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
			}
			if stateA.PeekText() != "a" || len(editEnds) != 1 || editEnds[0].Changed {
				t.Fatalf("filtered settlement text=%q editEnds=%v", stateA.PeekText(), editEnds)
			}
			assertFrameOracle(t, hc, "filtered FocusOnOpen convergence")
		})
	}
}

func TestControlledStrictDeferredFocusRoutesImmediateInputToTarget(t *testing.T) {
	for _, input := range []string{"key", "text", "paste"} {
		t.Run(input, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			stateB := NewTextFieldState("b")
			stateB.SetSelection(CollapsedSelection(1))
			open := NewState(false)
			refOverlay := NewRef()
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				var overlay Element
				if open.Get(cx) {
					overlay = Overlay(OverlaySpec{
						Position:    &Point{X: 220, Y: 10},
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return EditableText(EditableTextSpec{State: stateB}).ID("input-b").Ref(refOverlay).Style(imeFieldStyle())
						},
					})
				}
				return Column(
					EditableText(EditableTextSpec{
						State:      stateA,
						Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					}).ID("input-a").Style(imeFieldStyle()),
					overlay,
				)
			}), 320, 120)
			focusEditableByID(t, hc, "input-a")
			hc.win.sendPreedit("x", 1)
			hc.Run(func(any) { open.Set(true) })
			if !hc.win.focus.deferred.active {
				t.Fatal("missing deferred focus window before immediate input")
			}
			switch input {
			case "key":
				hc.SendKey(corebridge.KeyInput{Key: string(KeyBackspace)})
			case "text":
				hc.SendText("z")
			case "paste":
				hc.win.dispatchPasteSync(platform.PasteData{HasText: true, Text: "z"})
			}
			hc.SettleSync()
			wantB := "bz"
			if input == "key" {
				wantB = ""
			}
			currentB, errB := hc.win.pipeline.tree.lookupByID("input-b")
			if stateA.PeekText() != "a" || stateB.PeekText() != wantB || errB != nil || hc.FocusedNode() != uint64(currentB) {
				t.Fatalf("immediate %s routed incorrectly: A=%q B=%q focus=%d currentB=%d err=%v active=%d/%p", input,
					stateA.PeekText(), stateB.PeekText(), hc.FocusedNode(), currentB, errB, hc.win.focus.activeEdit.nodeID, hc.win.focus.activeEdit.state)
			}
			assertFrameOracle(t, hc, "immediate input after deferred FocusOnOpen")
		})
	}
}

func TestControlledCompositionFocusDoesNotDeferOutsideStrictCommitOnBlur(t *testing.T) {
	for _, mode := range []string{"none", "external", "commit_on_blur_false", "read_only", "secure"} {
		t.Run(mode, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			stateB := NewTextFieldState("b")
			refB := NewRef()
			spec := EditableTextSpec{State: stateA}
			switch mode {
			case "none":
				spec.Controlled = ControlledText{Mode: ControlledTextNone, Text: "a"}
			case "external":
				spec.Controlled = ControlledText{Mode: ControlledTextExternal, Text: "a"}
			case "commit_on_blur_false", "read_only", "secure":
				spec.Controlled = ControlledText{Mode: ControlledTextStrict, Text: "a"}
				spec.ReadOnly = mode == "read_only"
			}
			hc := newIMEHeadless(t, Func(func(*Cx) Element {
				var field Element = EditableText(spec).ID("mode-a").Style(imeFieldStyle())
				if mode == "secure" {
					field = WithSemantics(NewSemantics().Secure(true).Build(), field)
				}
				return Column(field, EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()))
			}), 320, 120)
			if mode == "commit_on_blur_false" {
				hc.SetCommitCompositionOnBlur(false)
			}
			focusEditableByID(t, hc, "mode-a")
			hc.win.sendPreedit("x", 1)
			hc.Focus(uint64(refB.NodeID()))
			hc.Frame()
			if hc.win.focus.deferred.active || hc.FocusedNode() != uint64(refB.NodeID()) {
				t.Fatalf("%s unexpectedly deferred: focus=%d deferred=%v", mode, hc.FocusedNode(), hc.win.focus.deferred.active)
			}
			wantA := "a"
			if mode == "none" || mode == "external" {
				wantA = "ax"
			}
			if stateA.PeekText() != wantA {
				t.Fatalf("%s settled text to %q, want %q", mode, stateA.PeekText(), wantA)
			}
			assertFrameOracle(t, hc, "non-deferred focus mode")
		})
	}
}

func TestControlledStrictDeferredFocusOnChangeReentrancy(t *testing.T) {
	for _, action := range []string{"focus_c", "focus_a", "blur"} {
		t.Run(action, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			stateB := NewTextFieldState("b")
			stateC := NewTextFieldState("c")
			refB := NewRef()
			refC := NewRef()
			var idA NodeID
			var editEnds []EditEndEvent
			hc := newIMEHeadless(t, Column(
				EditableText(EditableTextSpec{
					State:      stateA,
					Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					OnChange: func(cx *Cx, _ string) {
						switch action {
						case "focus_c":
							refC.Focus(cx)
						case "focus_a":
							cx.Focus(idA)
						case "blur":
							cx.Blur()
						}
					},
					OnEditEnd: func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
				}).ID("reenter-a").Style(imeFieldStyle()),
				EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
				EditableText(EditableTextSpec{State: stateC}).Ref(refC).Style(imeFieldStyle()),
			), 320, 160)
			idA = focusEditableByID(t, hc, "reenter-a")
			hc.win.sendPreedit("x", 1)
			hc.Focus(uint64(refB.NodeID()))
			hc.Frame()
			if hc.FocusedNode() != uint64(idA) || !hc.win.focus.deferred.active {
				t.Fatalf("reentrant frame N focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
			}
			assertFrameOracle(t, hc, "reentrant OnChange frame N")
			hc.Frame()
			wantFocus := uint64(0)
			switch action {
			case "focus_c":
				wantFocus = uint64(refC.NodeID())
			case "focus_a":
				wantFocus = uint64(idA)
			}
			if hc.FocusedNode() != wantFocus || hc.win.focus.deferred.active {
				t.Fatalf("reentrant focus=%d deferred=%v, want %d/false", hc.FocusedNode(), hc.win.focus.deferred.active, wantFocus)
			}
			wantEnds := 1
			if action == "focus_a" {
				wantEnds = 0
			}
			if len(editEnds) != wantEnds {
				t.Fatalf("reentrant editEnds=%v, want %d", editEnds, wantEnds)
			}
			assertFrameOracle(t, hc, "reentrant OnChange settled")
		})
	}
}

func TestControlledStrictDeferredFocusOnChangeIdentityTransitions(t *testing.T) {
	for _, action := range []string{"unmount", "state_swap", "controlled_none"} {
		t.Run(action, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			nextState := NewTextFieldState("next")
			stateB := NewTextFieldState("b")
			refB := NewRef()
			mounted := NewState(true)
			swapped := NewState(false)
			controlled := NewState(ControlledText{Mode: ControlledTextStrict, Text: "a"})
			var oldEnds []EditEndEvent
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				var field Element
				if mounted.Get(cx) {
					current := stateA
					if swapped.Get(cx) {
						current = nextState
					}
					onEditEnd := func(_ *Cx, ev EditEndEvent) { oldEnds = append(oldEnds, ev) }
					field = EditableText(EditableTextSpec{
						State:      current,
						Controlled: controlled.Get(cx),
						OnChange: func(*Cx, string) {
							switch action {
							case "unmount":
								mounted.Set(false)
							case "state_swap":
								swapped.Set(true)
							case "controlled_none":
								controlled.Set(ControlledText{Mode: ControlledTextNone})
							}
						},
						OnEditEnd: onEditEnd,
					}).ID("identity-a").Style(imeFieldStyle())
				}
				return Column(field, EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()))
			}), 320, 120)
			focusEditableByID(t, hc, "identity-a")
			hc.win.sendPreedit("x", 1)
			hc.Focus(uint64(refB.NodeID()))
			hc.Frame()
			hc.Frame()
			if hc.FocusedNode() != uint64(refB.NodeID()) || hc.win.focus.deferred.active {
				t.Fatalf("identity transition focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
			}
			switch action {
			case "unmount":
				if len(oldEnds) != 0 {
					t.Fatalf("unmount fired OnEditEnd: old=%v", oldEnds)
				}
			default:
				if len(oldEnds) != 1 || !oldEnds[0].Changed {
					t.Fatalf("identity OnEditEnd old=%v", oldEnds)
				}
			}
			if action == "state_swap" && hc.win.focus.activeEdit.state == nextState {
				t.Fatal("next state unexpectedly retained active edit session after focus moved")
			}
			if action == "controlled_none" && stateA.PeekText() != "ax" {
				t.Fatalf("ControlledTextNone transition text=%q, want ax", stateA.PeekText())
			}
			assertFrameOracle(t, hc, "OnChange identity transition")
		})
	}
}

func TestControlledStrictDeferredFocusOnChangeClosesOverlay(t *testing.T) {
	stateA := NewTextFieldState("a")
	stateB := NewTextFieldState("b")
	refB := NewRef()
	open := NewState(true)
	var editEnds []EditEndEvent
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		var overlay Element
		if open.Get(cx) {
			overlay = Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 70},
				Content: func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      stateA,
						Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
						OnChange:   func(*Cx, string) { open.Set(false) },
						OnEditEnd:  func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
					}).ID("close-overlay-a").Style(imeFieldStyle())
				},
			})
		}
		return Column(EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()), overlay)
	}), 320, 140)
	idA := focusEditableByID(t, hc, "close-overlay-a")
	hc.win.sendPreedit("x", 1)
	hc.Focus(uint64(refB.NodeID()))
	hc.Frame()
	if hc.FocusedNode() != uint64(idA) || !hc.win.focus.deferred.active {
		t.Fatalf("overlay close reentrancy settled too early: focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
	}
	assertFrameOracle(t, hc, "OnChange closes overlay frame N")
	hc.Frame()
	if hc.FocusedNode() != uint64(refB.NodeID()) || hc.win.focus.deferred.active || len(editEnds) != 0 {
		t.Fatalf("overlay close reentrancy: focus=%d deferred=%v editEnds=%v", hc.FocusedNode(), hc.win.focus.deferred.active, editEnds)
	}
	assertFrameOracle(t, hc, "OnChange closes overlay settled")
}

func TestControlledStrictDeferredFocusRejectsNewPreedit(t *testing.T) {
	stateA := NewTextFieldState("a")
	stateB := NewTextFieldState("b")
	refB := NewRef()
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stateA,
			Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
		}).ID("preedit-a").Style(imeFieldStyle()),
		EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
	), 320, 120)
	idA := focusEditableByID(t, hc, "preedit-a")
	hc.win.sendPreedit("x", 1)
	hc.Focus(uint64(refB.NodeID()))
	hc.Frame()
	rev := hc.win.ime.comp.rev
	if !hc.win.hasPendingFocusLeaving(idA) {
		t.Fatal("deferred focus was not visible to inbound IME admission")
	}
	hc.win.sendPreedit("y", 1)
	if hc.win.ime.comp.active || hc.win.ime.comp.rev != rev || !hc.win.focus.deferred.active {
		t.Fatalf("new preedit restarted composition: comp=%+v deferred=%v", hc.win.ime.comp, hc.win.focus.deferred.active)
	}
	hc.Frame()
	if hc.FocusedNode() != uint64(refB.NodeID()) || hc.win.focus.deferred.active {
		t.Fatalf("new preedit prevented convergence: focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
	}
	assertFrameOracle(t, hc, "rejected preedit in deferred focus window")
}

func TestControlledStrictDeferredFocusUsesLatestOnEditEnd(t *testing.T) {
	stateA := NewTextFieldState("a")
	stateB := NewTextFieldState("b")
	refB := NewRef()
	useNewCallback := NewState(false)
	var oldEnds, newEnds []EditEndEvent
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		onEditEnd := func(_ *Cx, ev EditEndEvent) { oldEnds = append(oldEnds, ev) }
		if useNewCallback.Get(cx) {
			onEditEnd = func(_ *Cx, ev EditEndEvent) { newEnds = append(newEnds, ev) }
		}
		return Column(
			EditableText(EditableTextSpec{
				State:      stateA,
				Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
				OnEditEnd:  onEditEnd,
			}).ID("callback-a").Style(imeFieldStyle()),
			EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
		)
	}), 320, 120)
	focusEditableByID(t, hc, "callback-a")
	hc.win.sendPreedit("x", 1)
	hc.Run(func(any) {
		useNewCallback.Set(true)
		hc.Focus(uint64(refB.NodeID()))
	})
	hc.Frame()
	if len(oldEnds) != 0 || len(newEnds) != 1 || newEnds[0].Changed {
		t.Fatalf("latest OnEditEnd was not used: old=%v new=%v", oldEnds, newEnds)
	}
	assertFrameOracle(t, hc, "latest OnEditEnd callback")
}

func TestControlledStrictDeferredFocusPreservesNestedOverlayRestore(t *testing.T) {
	stateA := NewTextFieldState("a")
	openO1 := NewState(false)
	openO2 := NewState(false)
	mainTrigger := NewRef()
	o1Trigger := NewRef()
	var editEnds []EditEndEvent
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		var o1, o2 Element
		if openO1.Get(cx) {
			o1 = Overlay(OverlaySpec{
				Position:     &Point{X: 10, Y: 70},
				TriggerRef:   mainTrigger,
				FocusOnOpen:  true,
				RestoreFocus: true,
				Content: func(*Cx) Element {
					return Div().Ref(o1Trigger).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
				},
			})
		}
		if openO2.Get(cx) {
			o2 = Overlay(OverlaySpec{
				Position:     &Point{X: 100, Y: 70},
				TriggerRef:   o1Trigger,
				FocusOnOpen:  true,
				RestoreFocus: true,
				Content: func(*Cx) Element {
					return EditableText(EditableTextSpec{
						State:      stateA,
						Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
						OnEditEnd:  func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
					}).ID("overlay-a").Style(imeFieldStyle())
				},
			})
		}
		return Column(
			Div().Ref(mainTrigger).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
			o1,
			o2,
		)
	}), 360, 180)
	openO1.Set(true)
	hc.SettleSync()
	openO2.Set(true)
	hc.SettleSync()
	idA, err := hc.win.pipeline.tree.lookupByID("overlay-a")
	if err != nil || hc.FocusedNode() != uint64(idA) {
		t.Fatalf("nested overlay editable not focused: id=%d focus=%d err=%v", idA, hc.FocusedNode(), err)
	}
	hc.win.sendPreedit("x", 1)
	hc.Run(func(any) { openO1.Set(false) })
	if hc.FocusedNode() != uint64(idA) || !hc.win.focus.deferred.active {
		t.Fatalf("O1 close settled too early: focus=%d deferred=%v", hc.FocusedNode(), hc.win.focus.deferred.active)
	}
	for i, entry := range hc.win.focus.overlayStack {
		if entry.overlayID == 0 {
			t.Fatalf("deferred overlay stack entry %d was cleared: %+v", i, hc.win.focus.overlayStack)
		}
	}
	assertFrameOracle(t, hc, "O1 close with O2 alive frame N")
	hc.Frame()
	if hc.FocusedNode() != uint64(mainTrigger.NodeID()) || hc.win.focus.deferred.active {
		t.Fatalf("O1 restore focus=%d deferred=%v, want trigger %d", hc.FocusedNode(), hc.win.focus.deferred.active, mainTrigger.NodeID())
	}
	if len(editEnds) != 1 || editEnds[0].Changed || stateA.PeekText() != "a" {
		t.Fatalf("nested overlay settlement text=%q editEnds=%v", stateA.PeekText(), editEnds)
	}
	assertFrameOracle(t, hc, "O1 close with O2 alive frame N+1")
}

func TestControlledStrictDeferredFocusPostEventBudgetEnqueuesOnce(t *testing.T) {
	stateA := NewTextFieldState("a")
	stateB := NewTextFieldState("b")
	refB := NewRef()
	var changes []string
	var editEnds []EditEndEvent
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{
			State:      stateA,
			Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
			OnChange:   func(_ *Cx, value string) { changes = append(changes, value) },
			OnEditEnd:  func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
		}).ID("budget-a").Style(imeFieldStyle()),
		EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
	), 320, 120)
	focusEditableByID(t, hc, "budget-a")
	hc.win.sendPreedit("x", 1)
	hc.Focus(uint64(refB.NodeID()))
	for range maxPostCommitEventsPerBatch {
		hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {})
	}
	root := hc.win.pipeline.tree.rootNode()
	if !hc.win.deferFocusForStrictComposition(root, false, 0) {
		t.Fatal("strict composition did not defer focus")
	}
	if !hc.win.deferFocusForStrictComposition(root, false, 0) {
		t.Fatal("strict composition did not keep focus deferred")
	}
	if got := len(hc.win.pipeline.lifecycle.postEvents); got != maxPostCommitEventsPerBatch+1 {
		t.Fatalf("deferred completion was enqueued more than once: len=%d", got)
	}
	hc.win.pipeline.drainPostEvents()
	if len(changes) != 0 || !hc.win.focus.deferred.active || !hc.win.pipeline.lifecycle.hasPostEvents() {
		t.Fatalf("post budget did not leave completion queued: changes=%v deferred=%v posts=%v",
			changes, hc.win.focus.deferred.active, hc.win.pipeline.lifecycle.hasPostEvents())
	}
	if !hc.win.deferFocusForStrictComposition(root, false, 0) {
		t.Fatal("pending strict composition stopped deferring focus")
	}
	hc.win.pipeline.drainPostEvents()
	if len(changes) != 1 || changes[0] != "ax" {
		t.Fatalf("deferred completion ran %v, want one ax callback", changes)
	}
	hc.SettleSync()
	if len(changes) != 1 || len(editEnds) != 1 || editEnds[0].Changed || hc.FocusedNode() != uint64(refB.NodeID()) {
		t.Fatalf("post budget duplicated settlement: changes=%v editEnds=%v focus=%d", changes, editEnds, hc.FocusedNode())
	}
	assertFrameOracle(t, hc, "post budget deferred settlement")
}

func TestControlledStrictDeferredFocusSurvivesRenderUnwind(t *testing.T) {
	stateA := NewTextFieldState("a")
	ctrl := NewScrollController()
	refB := NewRef()
	armed := false
	var editEnds []EditEndEvent
	hc := newIMEHeadless(t, Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Column(
				EditableText(EditableTextSpec{
					State:      stateA,
					Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					OnEditEnd:  func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
				}).ID("unwind-a").Style(imeFieldStyle()),
				Div().Style(NewStyle().Width(180).Height(180).Build()),
				Div().Ref(refB).Focusable(true).Style(NewStyle().Width(180).Height(30).Build()),
			),
		}).Style(NewStyle().Width(200).Height(100).Build()),
		Func(func(*Cx) Element {
			if armed {
				panic("strict focus unwind")
			}
			return nil
		}),
	), 320, 120)
	idA := focusEditableByID(t, hc, "unwind-a")
	hc.win.sendPreedit("x", 1)
	hc.Run(func(any) {
		hc.Focus(uint64(refB.NodeID()))
		ctrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{Y: 20}, ScrollOptions{})
	})
	if !hc.win.focus.deferred.active || !hc.win.focus.deferred.hadExplicitScroll || ctrl.Offset().Y != 20 {
		t.Fatalf("unwind setup lost scroll facts: deferred=%+v offset=%v", hc.win.focus.deferred, ctrl.Offset().Y)
	}
	assertFrameOracle(t, hc, "render unwind frame N")
	armed = true
	layerPanickingFrame(t, hc, func() {})
	armed = false
	if hc.FocusedNode() != uint64(idA) || !hc.win.focus.deferred.active || !hc.win.focus.deferred.hadExplicitScroll || len(editEnds) != 0 {
		t.Fatalf("unwind consumed deferred focus: focus=%d deferred=%+v editEnds=%v", hc.FocusedNode(), hc.win.focus.deferred, editEnds)
	}
	hc.Frame()
	if hc.FocusedNode() != uint64(refB.NodeID()) || hc.win.focus.deferred.active || len(editEnds) != 1 || editEnds[0].Changed || ctrl.Offset().Y != 20 {
		t.Fatalf("recovery did not settle focus: focus=%d deferred=%v editEnds=%v offset=%v", hc.FocusedNode(), hc.win.focus.deferred.active, editEnds, ctrl.Offset().Y)
	}
	assertFrameOracle(t, hc, "render unwind recovery")
}

func TestControlledStrictDeferredFocusScrollSuppression(t *testing.T) {
	for _, action := range []string{"focus_then_scroll", "scroll_then_focus", "focus_then_scroll_change_c", "passive_overlay_then_scroll"} {
		t.Run(action, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			ctrl := NewScrollController()
			refB := NewRef()
			refC := NewRef()
			refOverlay := NewRef()
			open := NewState(false)
			spacer := func(height float32) Element {
				return Div().Style(NewStyle().Width(180).Height(height).Build())
			}
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				var overlay Element
				if open.Get(cx) {
					overlay = Overlay(OverlaySpec{
						Position:    &Point{X: 230, Y: 10},
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().Ref(refOverlay).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
						},
					})
				}
				return Column(
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ctrl,
						Child: Column(
							EditableText(EditableTextSpec{
								State:      stateA,
								Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
								OnChange: func(cx *Cx, _ string) {
									if action == "focus_then_scroll_change_c" {
										refC.Focus(cx)
									}
								},
							}).ID("scroll-a").Style(imeFieldStyle()),
							spacer(180),
							Div().Ref(refB).Focusable(true).Style(NewStyle().Width(180).Height(30).Build()),
							spacer(180),
							Div().Ref(refC).Focusable(true).Style(NewStyle().Width(180).Height(30).Build()),
						),
					}).Style(NewStyle().Width(200).Height(100).Build()),
					overlay,
				)
			}), 340, 160)
			focusEditableByID(t, hc, "scroll-a")
			hc.win.sendPreedit("x", 1)
			hc.Run(func(any) {
				cx := hc.win.pipeline.tree.baseCx()
				switch action {
				case "focus_then_scroll", "focus_then_scroll_change_c":
					hc.Focus(uint64(refB.NodeID()))
					ctrl.ScrollTo(cx, Point{Y: 20}, ScrollOptions{})
				case "scroll_then_focus":
					ctrl.ScrollTo(cx, Point{Y: 20}, ScrollOptions{})
					hc.Focus(uint64(refB.NodeID()))
				case "passive_overlay_then_scroll":
					open.Set(true)
					ctrl.ScrollTo(cx, Point{Y: 20}, ScrollOptions{})
				}
			})
			if !hc.win.focus.deferred.active || !hc.win.focus.deferred.hadExplicitScroll {
				t.Fatalf("scroll fact was not retained: deferred=%+v", hc.win.focus.deferred)
			}
			assertFrameOracle(t, hc, "deferred scroll frame N")
			hc.Frame()
			hc.SettleSync()
			wantFocus := refB.NodeID()
			switch action {
			case "focus_then_scroll_change_c":
				wantFocus = refC.NodeID()
			case "passive_overlay_then_scroll":
				wantFocus = hc.win.pipeline.tree.refs[refOverlay]
			}
			if hc.FocusedNode() != uint64(wantFocus) {
				t.Fatalf("scroll scenario focus=%d, want %d", hc.FocusedNode(), wantFocus)
			}
			wantReveal := action == "scroll_then_focus" || action == "focus_then_scroll_change_c"
			if wantReveal && ctrl.Offset().Y <= 20 {
				t.Fatalf("focus reveal was suppressed: offset=%v", ctrl.Offset().Y)
			}
			if !wantReveal && ctrl.Offset().Y != 20 {
				t.Fatalf("explicit scroll was overwritten by reveal: offset=%v", ctrl.Offset().Y)
			}
			assertFrameOracle(t, hc, "deferred scroll settled")
		})
	}
}

func TestControlledStrictDeferredFocusRovingActivateOnMoveRunsOnce(t *testing.T) {
	stateA := NewTextFieldState("a")
	refA := NewRef()
	refB := NewRef()
	activated := 0
	hc := newIMEHeadless(t, RovingGroup(
		RovingOptions{Orientation: RovingHorizontal, ActivateOnMove: true},
		Row(
			EditableText(EditableTextSpec{
				State:      stateA,
				Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
			}).ID("roving-a").Ref(refA).Style(imeFieldStyle()),
			Div().Ref(refB).Focusable(true).Style(NewStyle().Width(40).Height(30).Build()).
				OnClick(func(*Cx) { activated++ }),
		),
	), 320, 100)
	idA := focusEditableByID(t, hc, "roving-a")
	hc.win.sendPreedit("x", 1)
	tree := hc.win.pipeline.tree
	nodeA := tree.arena.resolve(idA)
	if !hc.win.handleRovingGroupKey(tree, rovingDirectOwner(nodeA), nodeA, KeyEvent{Key: KeyRight}) {
		t.Fatal("roving group did not handle Right")
	}
	if hc.win.focus.pending.kind == focusIntentNone || !hc.win.focus.pendingRovingActivate.active {
		t.Fatalf("Right did not queue roving focus activation: pending=%+v activate=%+v",
			hc.win.focus.pending, hc.win.focus.pendingRovingActivate)
	}
	hc.Frame()
	if hc.FocusedNode() != uint64(idA) || !hc.win.focus.deferred.active || activated != 0 {
		t.Fatalf("roving settled too early: focus=%d deferred=%v activated=%d", hc.FocusedNode(), hc.win.focus.deferred.active, activated)
	}
	assertFrameOracle(t, hc, "roving deferred frame N")
	hc.Frame()
	hc.SettleSync()
	if hc.FocusedNode() != uint64(refB.NodeID()) || activated != 1 {
		t.Fatalf("roving activation after deferred focus: focus=%d activated=%d", hc.FocusedNode(), activated)
	}
	assertFrameOracle(t, hc, "roving deferred activation settled")
}

func TestControlledStrictDeferredFocusInvalidRefReportsOnce(t *testing.T) {
	stateA := NewTextFieldState("a")
	open := NewState(false)
	invalidRef := NewRef()
	refOverlay := NewRef()
	hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
		var overlay Element
		if open.Get(cx) {
			overlay = Overlay(OverlaySpec{
				Position:    &Point{X: 220, Y: 10},
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return Div().Ref(refOverlay).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
				},
			})
		}
		return Column(
			EditableText(EditableTextSpec{
				State:      stateA,
				Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
			}).ID("invalid-ref-a").Style(imeFieldStyle()),
			overlay,
		)
	}), 320, 120)
	focusEditableByID(t, hc, "invalid-ref-a")
	hc.win.sendPreedit("x", 1)
	hc.Run(func(any) {
		invalidRef.Focus(hc.win.pipeline.tree.baseCx())
		open.Set(true)
	})
	if !hc.win.focus.deferred.active {
		t.Fatal("invalid Ref plus FocusOnOpen did not defer")
	}
	hc.Frame()
	invalidErrors := 0
	for _, err := range hc.Errors() {
		if errors.Is(err, errInvalidFocusTarget) {
			invalidErrors++
		}
	}
	if invalidErrors != 1 {
		t.Fatalf("invalid Ref errors=%d, want exactly one: %v", invalidErrors, hc.Errors())
	}
	assertFrameOracle(t, hc, "invalid Ref dry-run settlement")
}

func TestControlledStrictDeferredFocusEarlierExitPostEvent(t *testing.T) {
	for _, exit := range []string{"hide", "deactivate", "close"} {
		t.Run(exit, func(t *testing.T) {
			stateA := NewTextFieldState("a")
			stateB := NewTextFieldState("b")
			refB := NewRef()
			changes := 0
			var editEnds []EditEndEvent
			hc := newIMEHeadless(t, Column(
				EditableText(EditableTextSpec{
					State:      stateA,
					Controlled: ControlledText{Mode: ControlledTextStrict, Text: "a"},
					OnChange:   func(*Cx, string) { changes++ },
					OnEditEnd:  func(_ *Cx, ev EditEndEvent) { editEnds = append(editEnds, ev) },
				}).ID("exit-a").Style(imeFieldStyle()),
				EditableText(EditableTextSpec{State: stateB}).Ref(refB).Style(imeFieldStyle()),
			), 320, 120)
			focusEditableByID(t, hc, "exit-a")
			hc.win.sendPreedit("x", 1)
			hc.Focus(uint64(refB.NodeID()))
			hc.win.pipeline.enqueuePostEvent(func() {
				switch exit {
				case "hide":
					hc.win.Hide()
				case "deactivate":
					hc.win.setActive(false)
				case "close":
					hc.win.Close()
				}
			})
			if !hc.win.deferFocusForStrictComposition(hc.win.pipeline.tree.rootNode(), false, 0) {
				t.Fatal("strict composition did not defer before exit")
			}
			hc.win.pipeline.drainPostEvents()
			changesAfterExit := changes
			endsAfterExit := len(editEnds)
			for range 4 {
				hc.win.pipeline.drainPostEvents()
			}
			if changes != changesAfterExit || len(editEnds) != endsAfterExit || changes > 1 || len(editEnds) > 1 {
				t.Fatalf("exit duplicated callbacks: changes=%d->%d editEnds=%v", changesAfterExit, changes, editEnds)
			}
			switch exit {
			case "hide":
				if !hc.win.effectiveHidden() {
					t.Fatal("hide did not take effect")
				}
			case "deactivate":
				if hc.win.active {
					t.Fatal("deactivate did not take effect")
				}
			case "close":
				if !hc.win.closed {
					t.Fatal("close did not take effect")
				}
			}
			assertFrameOracle(t, hc, "earlier exit postEvent")
		})
	}
}
