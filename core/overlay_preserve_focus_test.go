package core

import (
	"testing"
)

func TestOverlayPreserveFocusSourcesAndActivationPolicy(t *testing.T) {
	outerPreserve := &RenderNode{kind: kindOverlay, cold: &nodeCold{overlay: &overlayCold{spec: overlaySnapshot{preserveFocus: true}}}}
	modal := &RenderNode{kind: kindOverlay, parentPtr: outerPreserve, cold: &nodeCold{overlay: &overlayCold{spec: overlaySnapshot{modal: true}}}}
	child := &RenderNode{parentPtr: modal, flags: flagOwnFocusExcluded}
	explicit, preserve := focusExclusionSources(child)
	if !explicit || preserve {
		t.Fatalf("modal barrier sources = explicit=%v preserve=%v, want true/false", explicit, preserve)
	}
	child.parentPtr = outerPreserve
	explicit, preserve = focusExclusionSources(child)
	if !explicit || !preserve || !nodeInPreserveFocus(child) {
		t.Fatalf("preserve sources = explicit=%v preserve=%v, want true/true", explicit, preserve)
	}
	child.flags = 0
	emptyOverlay := &RenderNode{kind: kindOverlay, parentPtr: outerPreserve}
	child.parentPtr = emptyOverlay
	explicit, preserve = focusExclusionSources(child)
	if explicit || !preserve {
		t.Fatalf("preserve-only sources = explicit=%v preserve=%v", explicit, preserve)
	}
	if explicit, preserve := focusExclusionSources(nil); explicit || preserve {
		t.Fatal("nil node returned focus exclusion sources")
	}

	app := NewApp()
	action := NewAction("corepre2b.preserve.activate", Interact)
	app.RegisterActions(action)
	actionHits, clickHits := 0, 0
	app.On(action.Handle(func(*Cx) error { actionHits++; return nil }))
	backgroundRef, preserveRef, explicitRef, dynamicRef := NewRef(), NewRef(), NewRef(), NewRef()
	position := Point{X: 160, Y: 20}
	var hc *headlessCore
	hc = newCorePre2BHeadless(t, app, Column(
		Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
		Overlay(OverlaySpec{Position: &position, PreserveFocus: true, Content: func(*Cx) Element {
			return Column(
				Div().Ref(preserveRef).Focusable(true).Action(action).Style(NewStyle().Width(60).Height(25).Build()),
				Div().Ref(explicitRef).Focusable(true).ExcludeFocus(true).Action(action).Style(NewStyle().Width(60).Height(25).Build()),
				Div().Ref(dynamicRef).Focusable(true).Action(action).OnClick(func(*Cx) {
					clickHits++
					node := hc.win.pipeline.tree.arena.resolve(dynamicRef.NodeID())
					node.flags |= flagOwnFocusExcluded | flagFocusExcluded
				}).Style(NewStyle().Width(60).Height(25).Build()),
			)
		}}),
	))
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()
	preserveNode := hc.win.pipeline.tree.arena.resolve(preserveRef.NodeID())
	explicitNode := hc.win.pipeline.tree.arena.resolve(explicitRef.NodeID())
	if preserveNode.flags&flagFocusExcluded == 0 {
		t.Fatal("PreserveFocus did not derive flagFocusExcluded")
	}
	if !nodeEligibleForActivation(hc.win.pipeline.tree, preserveNode, activationFocusAny) ||
		nodeEligibleForActivation(hc.win.pipeline.tree, preserveNode, activationFocusRequired) ||
		!nodeEligibleForActivation(hc.win.pipeline.tree, preserveNode, activationFocusRef) {
		t.Fatal("preserve-only activation policy mismatch")
	}
	if nodeEligibleForActivation(hc.win.pipeline.tree, explicitNode, activationFocusRef) {
		t.Fatal("explicit exclusion must win over PreserveFocus for Ref.Activate")
	}
	preserveRef.Activate(&Cx{app: app, win: hc.win})
	explicitRef.Activate(&Cx{app: app, win: hc.win})
	if actionHits != 1 || hc.win.focus.nodeID != backgroundRef.NodeID() {
		t.Fatalf("Ref activation hits=%d focus=%d, want 1/%d", actionHits, hc.win.focus.nodeID, backgroundRef.NodeID())
	}
	dynamicRef.Activate(&Cx{app: app, win: hc.win})
	if clickHits != 1 || actionHits != 1 {
		t.Fatalf("post-onClick explicit exclusion leaked action: clicks=%d actions=%d", clickHits, actionHits)
	}
	if err := hc.win.input.activateNodeWithError(hc.win.pipeline.tree, preserveNode); err != nil || actionHits != 2 {
		t.Fatalf("ordinary activation with error = hits=%d err=%v, want 2/nil", actionHits, err)
	}
}

func TestOverlayPreserveFocusNestedModalEndToEnd(t *testing.T) {
	app := NewApp()
	action := NewAction("corepre2b.preserve.modal.activate", Interact)
	app.RegisterActions(action)
	actionHits := 0
	app.On(action.Handle(func(*Cx) error {
		actionHits++
		return nil
	}))
	preserveRef, modalRef := NewRef(), NewRef()
	position := Point{X: 140, Y: 30}
	hc := newCorePre2BHeadless(t, app, Overlay(OverlaySpec{
		Position: &position, PreserveFocus: true,
		Content: func(*Cx) Element {
			return Div(
				Div().Ref(preserveRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{Modal: true, FocusOnOpen: true, Content: func(*Cx) Element {
					return Div().Ref(modalRef).Focusable(true).Action(action).Style(NewStyle().Width(80).Height(30).Build())
				}}),
			).ExcludeFocus(true).Style(NewStyle().Width(120).Height(60).Build())
		},
	}))
	tree := hc.win.pipeline.tree
	preserveNode := tree.arena.resolve(preserveRef.NodeID())
	modalNode := tree.arena.resolve(modalRef.NodeID())
	if preserveNode.flags&flagFocusExcluded == 0 {
		t.Fatal("outer PreserveFocus and ExcludeFocus did not exclude ordinary content")
	}
	if modalNode.flags&flagFocusExcluded != 0 {
		t.Fatal("nested Modal inherited outer focus exclusion")
	}
	if got := hc.win.focus.nodeID; got != modalRef.NodeID() {
		t.Fatalf("nested Modal FocusOnOpen = %d, want %d", got, modalRef.NodeID())
	}
	modalRef.Activate(&Cx{app: app, win: hc.win})
	if actionHits != 1 || hc.win.focus.nodeID != modalRef.NodeID() {
		t.Fatalf("nested Modal Ref.Activate hits=%d focus=%d", actionHits, hc.win.focus.nodeID)
	}
}

func TestOverlayPreserveFocusPointerDownTwoPhaseAndDynamic(t *testing.T) {
	for _, tc := range []struct {
		name          string
		initial       bool
		final         bool
		wantPreserved bool
		deadFinal     bool
	}{
		{name: "initial false final true", initial: false, final: true, wantPreserved: true},
		{name: "initial true final false", initial: true, final: false, wantPreserved: true},
		{name: "both false control", initial: false, final: false, wantPreserved: false},
		{name: "dead final leaf", initial: false, final: true, wantPreserved: true, deadFinal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backgroundRef, targetRef := NewRef(), NewRef()
			position := Point{X: 160, Y: 30}
			var hc *headlessCore
			hc = newCorePre2BHeadless(t, nil, Column(
				Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
				Overlay(OverlaySpec{Position: &position, PreserveFocus: tc.initial, Content: func(*Cx) Element {
					return Div(
						Div().Ref(targetRef).Focusable(true).OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown {
								host := enclosingOverlay(hc.win.pipeline.tree.arena.resolve(targetRef.NodeID()))
								host.overlayCold().spec.preserveFocus = tc.final
								if tc.deadFinal {
									hc.win.pipeline.tree.arena.resolve(targetRef.NodeID()).flags |= flagDead
								}
							}
							return false
						}).Style(NewStyle().Width(70).Height(30).Build()),
					).Style(NewStyle().Width(70).Height(30).Build())
				}}),
			))
			hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
			hc.Frame()
			// Flush any verified pre-mutation frame error under AMBI_VERIFY_INCREMENTAL=1
			// before disabling oracle checks for the white-box mutation below.
			assertLastVerifyClean(t, hc)
			if tc.initial != tc.final || tc.deadFinal {
				// Subsequent OnPointer white-box mutates overlayCold.spec.preserveFocus
				// (and optionally flagDead) in place without changing Element declarations.
				hc.win.pipeline.verifyIncremental = false
			}
			seq := hc.win.focus.pendingSeq
			at := corePre2BCenter(hc.win.pipeline.tree.arena.resolve(targetRef.NodeID()))
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: at})
			if tc.wantPreserved {
				if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
					t.Fatalf("preserve Down pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
				}
				if got := hitTestTree(hc.win.pipeline.tree, at); got == nil || enclosingOverlay(got) == nil {
					t.Fatalf("preserve Down hit = %v, want surviving overlay content", got)
				}
				hc.Frame()
				if hc.win.focus.nodeID != backgroundRef.NodeID() {
					t.Fatalf("focus after preserve frame = %d, want %d", hc.win.focus.nodeID, backgroundRef.NodeID())
				}
			} else if hc.win.focus.pending.nodeID != targetRef.NodeID() {
				t.Fatalf("ordinary Down pending focus = %d, want %d", hc.win.focus.pending.nodeID, targetRef.NodeID())
			}
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: at})
		})
	}

	t.Run("blank and disabled targets do not clear focus", func(t *testing.T) {
		backgroundRef := NewRef()
		position := Point{X: 160, Y: 30}
		hc := newCorePre2BHeadless(t, nil, Column(
			Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			Overlay(OverlaySpec{Position: &position, PreserveFocus: true, Content: func(*Cx) Element {
				return Div().Disabled(true).Style(NewStyle().Width(70).Height(30).Build())
			}}),
		))
		hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
		hc.Frame()
		seq := hc.win.focus.pendingSeq
		at := Point{X: 180, Y: 40}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: at})
		if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
			t.Fatalf("disabled preserve Down pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
		}
		hc.Frame()
		if hc.win.focus.nodeID != backgroundRef.NodeID() {
			t.Fatalf("disabled preserve target cleared focus to %d", hc.win.focus.nodeID)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: at})
	})

	t.Run("captured preserve target", func(t *testing.T) {
		backgroundRef, outsideRef, targetRef := NewRef(), NewRef(), NewRef()
		position := Point{X: 160, Y: 30}
		var hc *headlessCore
		hc = newCorePre2BHeadless(t, nil, Column(
			Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			Div().Ref(outsideRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
			Overlay(OverlaySpec{Position: &position, PreserveFocus: true, DismissOnOutsideClick: true, OnDismiss: func(*Cx) {
				idx := hc.win.input.findSessionIdx(MousePointerID, PointerMouse)
				if idx >= 0 {
					hc.win.input.clearSessionCapture(&hc.win.input.pointers[idx], captureClearExplicitRelease)
				}
			}, Content: func(*Cx) Element {
				return Div().Ref(targetRef).Focusable(true).Style(NewStyle().Width(70).Height(30).Build())
			}}),
		))
		hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
		hc.Frame()
		at := corePre2BCenter(hc.win.pipeline.tree.arena.resolve(targetRef.NodeID()))
		corePre2BClick(hc, at)
		idx := hc.win.input.findSessionIdx(MousePointerID, PointerMouse)
		if idx < 0 {
			t.Fatal("missing pointer session")
		}
		hc.win.input.pointers[idx].capture = pointerCapture{kind: captureExplicit, targetID: targetRef.NodeID(), owningBtn: PointerButtonPrimary, gen: 1}
		seq := hc.win.focus.pendingSeq
		outsideAt := corePre2BCenter(hc.win.pipeline.tree.arena.resolve(outsideRef.NodeID()))
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: outsideAt})
		if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
			t.Fatalf("captured preserve Down pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
		}
		hc.Frame()
		if hc.win.focus.nodeID != backgroundRef.NodeID() {
			t.Fatalf("captured preserve Down focus = %d, want background %d", hc.win.focus.nodeID, backgroundRef.NodeID())
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: outsideAt})
	})

	t.Run("dynamic enable evicts and disable does not auto focus", func(t *testing.T) {
		preserve := NewState(false)
		innerRef := NewRef()
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Overlay(OverlaySpec{PreserveFocus: preserve.Get(cx), Content: func(*Cx) Element {
				return Div().Ref(innerRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
			}})
		}))
		hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: innerRef.NodeID()})
		hc.Frame()
		preserve.Set(true)
		hc.Frame()
		if hc.win.focus.nodeID == innerRef.NodeID() {
			t.Fatal("enabling PreserveFocus did not evict existing focus")
		}
		preserve.Set(false)
		hc.Frame()
		if hc.win.focus.nodeID == innerRef.NodeID() {
			t.Fatal("disabling PreserveFocus unexpectedly restored focus automatically")
		}
	})
}

func TestOverlayPreserveFocusExternalEditableDoesNotStart(t *testing.T) {
	backgroundRef, editRef := NewRef(), NewRef()
	state := NewTextFieldState("editable")
	position := Point{X: 160, Y: 30}
	var hc *headlessCore
	hc = newCorePre2BHeadless(t, nil, Column(
		Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
		Overlay(OverlaySpec{Position: &position, PreserveFocus: true, Content: func(*Cx) Element {
			return Div(EditableText(EditableTextSpec{State: state}).Ref(editRef).Style(NewStyle().Width(100).Height(30).Build())).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						host := enclosingOverlay(hc.win.pipeline.tree.arena.resolve(editRef.NodeID()))
						host.overlayCold().spec.preserveFocus = false
						hc.win.pipeline.tree.arena.resolve(editRef.NodeID()).flags &^= flagFocusExcluded
					}
					return false
				})
		}}),
	))
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()
	// Flush any verified pre-mutation frame error under AMBI_VERIFY_INCREMENTAL=1
	// before disabling oracle checks for the white-box mutation below.
	assertLastVerifyClean(t, hc)
	// Subsequent OnPointer white-box mutates overlayCold.spec.preserveFocus and
	// flagFocusExcluded in place to exercise mid-dispatch divergence.
	hc.win.pipeline.verifyIncremental = false
	editNode := hc.win.pipeline.tree.arena.resolve(editRef.NodeID())
	at := corePre2BCenter(editNode)
	seq := hc.win.focus.pendingSeq
	lastClick := hc.win.input.editable.lastClick
	selection := state.PeekSelection()
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: at})
	if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
		t.Fatalf("preserve editable Down pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
	}
	if hc.win.input.editable.drag.active || hc.win.input.editable.lastClick != lastClick || state.PeekSelection() != selection {
		t.Fatalf("preserve editable mutated input: drag=%v lastClick=%+v selection=%+v", hc.win.input.editable.drag.active, hc.win.input.editable.lastClick, state.PeekSelection())
	}
	if hc.win.focus.nodeID != backgroundRef.NodeID() || hc.win.focus.activeEdit.nodeID != 0 {
		t.Fatalf("preserve editable Down focus=%d activeEdit=%d", hc.win.focus.nodeID, hc.win.focus.activeEdit.nodeID)
	}
	hc.Frame()
	if hc.win.focus.nodeID != backgroundRef.NodeID() {
		t.Fatalf("preserve editable frame focus=%d, want %d", hc.win.focus.nodeID, backgroundRef.NodeID())
	}
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: at})
}

func TestOverlayPreserveFocusReadOnlySelectionAndLinkPromotion(t *testing.T) {
	backgroundRef := NewRef()
	position := Point{X: 160, Y: 20}
	linkHits := 0
	hc := newCorePre2BHeadless(t, nil, Column(
		Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
		Overlay(OverlaySpec{Position: &position, PreserveFocus: true, Content: func(*Cx) Element {
			return SelectionScope(Column(
				Rich(Span("Link").Link(func(*Cx) { linkHits++ })).ID("preserve-link-line").Style(NewStyle().Width(120).Height(24).Build()),
				Text("plain text").ID("preserve-plain-text").Style(NewStyle().Width(120).Height(24).Build()),
			).ID("preserve-selection-scope").Focusable(true))
		}}),
	))
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()
	plain := roLookupNode(t, hc, "preserve-plain-text")
	plainAt := corePre2BCenter(plain)
	seq := hc.win.focus.pendingSeq
	roSendMouseDown(hc, plainAt, ModifierNone, 1)
	sess := roFindMouseSession(hc)
	if sess == nil || !sess.capture.isReadOnlySelection() || !hc.win.textSel.drag.active {
		t.Fatal("preserve read-only Down did not install selection capture")
	}
	if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
		t.Fatalf("preserve read-only Down pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
	}
	hc.Frame()
	if hc.win.focus.nodeID != backgroundRef.NodeID() {
		t.Fatalf("read-only capture moved focus to %d", hc.win.focus.nodeID)
	}
	roSendMouseUp(hc, plainAt)

	scope := roLookupNode(t, hc, "preserve-selection-scope")
	hc.win.textSel.drag = readOnlySelectionDrag{}
	fakeSession := &pointerSession{id: 900, typ: PointerMouse, primary: true}
	emptyScope := &RenderNode{id: scope.id, kind: kindDiv}
	seq = hc.win.focus.pendingSeq
	hc.win.input.beginReadOnlySelectionCapture(fakeSession, 0, PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: 900, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 1000, Y: 1000}}, readOnlyDownProbe{scopeID: scope.id, scopeNode: emptyScope}, seq, true)
	if hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
		t.Fatalf("rejected preserve selection pendingSeq=%d (want %d) pending=%+v", hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
	}
	hc.Frame()
	if hc.win.focus.nodeID != backgroundRef.NodeID() {
		t.Fatal("rejected preserve selection gesture redirected focus")
	}
	// Flush any verified pre-mutation frame error under AMBI_VERIFY_INCREMENTAL=1
	// before disabling oracle checks for the white-box mutation below.
	assertLastVerifyClean(t, hc)
	// Remaining steps white-box mutate overlayCold.spec.preserveFocus and
	// scope.flags in place without updating Element declarations.
	hc.win.pipeline.verifyIncremental = false
	enclosingOverlay(scope).overlayCold().spec.preserveFocus = false
	scope.flags &^= flagFocusExcluded
	seq = hc.win.focus.pendingSeq
	hc.win.input.beginReadOnlySelectionCapture(fakeSession, 0, PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: 900, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 1000, Y: 1000}}, readOnlyDownProbe{scopeID: scope.id, scopeNode: emptyScope}, seq, false)
	if hc.win.focus.pending.nodeID != scope.id {
		t.Fatal("ordinary rejected selection gesture did not retain existing focus redirect")
	}
	enclosingOverlay(scope).overlayCold().spec.preserveFocus = true
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()

	line := roLookupNode(t, hc, "preserve-link-line")
	at := Point{X: line.bounds.X + 8, Y: line.bounds.Y + 10}
	roSendMouseDown(hc, at, ModifierNone, 1)
	sess = roFindMouseSession(hc)
	if sess == nil || !sess.pendingReadOnlyLink.active || !sess.pendingReadOnlyLink.preserveFocus {
		t.Fatal("link Down did not freeze preserve policy")
	}
	seq = hc.win.focus.pendingSeq
	scope.flags &^= flagFocusExcluded
	enclosingOverlay(scope).overlayCold().spec.preserveFocus = false
	if !canReceiveFocus(hc.win.pipeline.tree, scope) || !sess.pendingReadOnlyLink.preserveFocus {
		t.Fatal("link promotion did not retain frozen preserve policy with a focusable scope")
	}
	roSendMouseMove(hc, Point{X: at.X + 16, Y: at.Y}, PointerButtonsPrimary)
	if !hc.win.textSel.drag.active || hc.win.focus.pendingSeq != seq || hc.win.focus.pending.kind != focusIntentNone {
		t.Fatalf("link promotion drag=%v pendingSeq=%d (want %d) pending=%+v", hc.win.textSel.drag.active, hc.win.focus.pendingSeq, seq, hc.win.focus.pending)
	}
	hc.Frame()
	if hc.win.focus.nodeID != backgroundRef.NodeID() {
		t.Fatalf("link promotion moved focus to %d", hc.win.focus.nodeID)
	}
	roSendMouseUp(hc, Point{X: at.X + 16, Y: at.Y})
	if sess.pendingReadOnlyLink.active || sess.pendingReadOnlyLink.preserveFocus {
		t.Fatal("link policy survived gesture completion")
	}
	if linkHits != 0 {
		t.Fatal("drag promotion unexpectedly activated link")
	}

	hc.win.textSel.drag = readOnlySelectionDrag{}
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: backgroundRef.NodeID()})
	hc.Frame()
	enclosingOverlay(scope).overlayCold().spec.preserveFocus = false
	scope.flags &^= flagFocusExcluded
	seq = hc.win.focus.pendingSeq
	hc.win.input.beginReadOnlySelectionCapture(fakeSession, 0, PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: 900, Primary: true, Button: PointerButtonPrimary, Position: corePre2BCenter(plain)}, readOnlyDownProbe{scopeID: scope.id, scopeNode: scope}, seq, false)
	if hc.win.focus.pending.nodeID != scope.id || !fakeSession.capture.isReadOnlySelection() {
		t.Fatalf("ordinary successful selection redirect pending=%d capture=%+v", hc.win.focus.pending.nodeID, fakeSession.capture)
	}
}

func TestOverlayPreserveFocusRovingActivationPolicy(t *testing.T) {
	t.Run("ordinary target", func(t *testing.T) {
		targetRef := NewRef()
		clicks := 0
		hc := newCorePre2BHeadless(t, nil, RovingGroup(RovingOptions{ActivateOnMove: true},
			Div().Ref(targetRef).Focusable(true).OnClick(func(*Cx) { clicks++ }).Style(NewStyle().Width(60).Height(30).Build()),
		))
		hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: targetRef.NodeID()})
		hc.Frame()
		target := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
		group := rovingDirectOwner(target)
		if group == nil {
			t.Fatal("missing roving owner")
		}
		hc.win.runPendingRovingActivate(group.id, target.id, hc.win.focus.pendingSeq, hc.win.focus.pendingRovingActivate.gen)
		if clicks != 1 {
			t.Fatalf("roving activation clicks = %d, want 1", clicks)
		}
	})

	t.Run("preserve focus excluded target", func(t *testing.T) {
		targetRef := NewRef()
		clicks := 0
		hc := newCorePre2BHeadless(t, nil, Overlay(OverlaySpec{PreserveFocus: true, Content: func(*Cx) Element {
			return RovingGroup(RovingOptions{ActivateOnMove: true},
				Div().Ref(targetRef).Focusable(true).OnClick(func(*Cx) { clicks++ }).Style(NewStyle().Width(60).Height(30).Build()),
			)
		}}))
		target := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
		if target == nil {
			t.Fatalf("missing PreserveFocus target for ref %d", targetRef.NodeID())
		}
		var group *RenderNode
		for cur := target; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
			if cur.cold != nil && cur.cold.roving != nil {
				group = cur
				break
			}
		}
		if group == nil {
			t.Fatalf("missing roving owner for target %d flags=%#x parent=%v", target.id, target.flags, target.parentPtr)
		}
		if !nodeEligibleForActivation(hc.win.pipeline.tree, target, activationFocusAny) ||
			nodeEligibleForActivation(hc.win.pipeline.tree, target, activationFocusRequired) {
			t.Fatal("PreserveFocus target activation policy mismatch")
		}
		hc.win.focus.nodeID = target.id
		hc.win.runPendingRovingActivate(group.id, target.id, hc.win.focus.pendingSeq, hc.win.focus.pendingRovingActivate.gen)
		if clicks != 0 {
			t.Fatalf("PreserveFocus roving activation clicks = %d, want 0", clicks)
		}
		hc.win.input.activateNodeCore(hc.win.pipeline.tree, target, activationFocusRequired)
		if clicks != 0 {
			t.Fatalf("activationFocusRequired clicks = %d, want 0", clicks)
		}
		hc.win.input.activateNodeCore(hc.win.pipeline.tree, target, activationFocusAny)
		if clicks != 1 {
			t.Fatalf("activationFocusAny control clicks = %d, want 1", clicks)
		}
	})
}

func TestOverlayPreserveFocusIMECompositionSettles(t *testing.T) {
	state := NewTextFieldState("")
	position := Point{X: 200, Y: 30}
	hc := newCorePre2BHeadless(t, nil, Column(
		EditableText(EditableTextSpec{State: state}).ID("preserve-ime-editor").Style(NewStyle().Width(140).Height(30).Build()),
		Overlay(OverlaySpec{Position: &position, PreserveFocus: true, Content: func(*Cx) Element {
			return Div().Focusable(true).Style(NewStyle().Width(70).Height(30).Build())
		}}),
	))
	editorID := focusEditableByID(t, hc, "preserve-ime-editor")
	hc.win.sendPreedit("ni", 2)
	hc.Frame()
	if !hc.win.ime.comp.active {
		t.Fatal("preedit did not start composition")
	}
	corePre2BClick(hc, Point{X: 220, Y: 40})
	hc.SettleSync()
	if hc.win.ime.comp.active || state.PeekText() != "ni" {
		t.Fatalf("preserve click composition = active=%v text=%q", hc.win.ime.comp.active, state.PeekText())
	}
	if hc.win.focus.nodeID != editorID {
		t.Fatalf("preserve IME click moved focus to %d, want %d", hc.win.focus.nodeID, editorID)
	}
}
