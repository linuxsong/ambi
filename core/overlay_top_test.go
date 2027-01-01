package core

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newCorePre2BHeadless(t *testing.T, app *App, root Element) *headlessCore {
	t.Helper()
	if app == nil {
		app = NewApp()
	}
	return newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Root:                 root,
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
}

func corePre2BClick(hc *headlessCore, at Point) {
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: at})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: at})
}

func corePre2BRunActionPaths(t *testing.T, hc *headlessCore, action *Action) {
	t.Helper()
	hc.win.sendKey(KeyEvent{Key: "x"})
	res := hc.win.agentWindow().Invoke(corebridge.AgentInvokeRequest{Action: action.Name(), GrantedCap: corebridge.AgentCapInteract})
	if res.Err != nil || !res.Executed {
		t.Fatalf("unfocused Agent Invoke = %+v, want executed without error", res)
	}
	if err := (&Cx{app: hc.app, win: hc.win}).Dispatch(action); err != nil {
		t.Fatalf("unfocused Cx.Dispatch: %v", err)
	}
}

func corePre2BDisplayTop(kind string) Element {
	spec := OverlaySpec{Layer: OverlayLayerTop}
	switch kind {
	case "preserve":
		spec.PreserveFocus = true
	case "pass through":
		spec.PassThrough = true
	}
	if kind != "empty" {
		spec.Content = func(*Cx) Element {
			return Div().Style(NewStyle().Width(50).Height(30).Build())
		}
	}
	return Overlay(spec)
}

func TestOverlayTopValidationSnapshotAndPriorityKey(t *testing.T) {
	base := snapshotOverlaySpec(OverlaySpec{})
	if base.layer != OverlayLayerDefault || base.preserveFocus {
		t.Fatalf("zero snapshot = %+v, want default layer and no focus preservation", base)
	}
	top := snapshotOverlaySpec(OverlaySpec{Layer: OverlayLayerTop})
	preserve := snapshotOverlaySpec(OverlaySpec{PreserveFocus: true})
	if overlaySpecEqual(base, top) || overlaySpecEqual(base, preserve) {
		t.Fatal("Layer and PreserveFocus must independently affect snapshot equality")
	}
	if got := makeOverlayPriorityKey(nil, 7); got != (overlayPriorityKey{}) {
		t.Fatalf("nil priority key = %+v, want zero", got)
	}
	if enclosingActiveTopOverlay(nil) != nil {
		t.Fatal("nil node resolved to a top overlay")
	}
	topCold := &overlayCold{spec: overlaySnapshot{layer: OverlayLayerTop}, ownerModalID: 1, modalRank: 4, openSeq: 9}
	topKey := makeOverlayPriorityKey(topCold, 3)
	if topKey.layer != OverlayLayerTop || topKey.modalRank != 0 || topKey.attached || topKey.openSeq != 9 || topKey.declIdx != 3 {
		t.Fatalf("top priority key = %+v", topKey)
	}
	modalKey := makeOverlayPriorityKey(&overlayCold{spec: overlaySnapshot{modal: true}, modalRank: 4, openSeq: 10}, 2)
	if !overlayPriorityKeyHigher(topKey, modalKey) || overlayPriorityKeyHigher(modalKey, topKey) {
		t.Fatal("top layer must outrank every default-layer modal")
	}

	tests := []struct {
		name       string
		spec       OverlaySpec
		wantErr    error
		wantCode   overlayRejectCode
		wantDetail uint64
	}{
		{name: "invalid layer", spec: OverlaySpec{Layer: OverlayLayer(9)}, wantErr: errOverlayInvalidLayer, wantCode: ovRejectInvalidLayer, wantDetail: 9},
		{name: "top modal", spec: OverlaySpec{Layer: OverlayLayerTop, Modal: true}, wantErr: errOverlayLayerModalConflict, wantCode: ovRejectLayerModalConflict},
		{name: "preserve focus on open", spec: OverlaySpec{PreserveFocus: true, FocusOnOpen: true}, wantErr: errOverlayPreserveFocusConflict, wantCode: ovRejectPreserveFocusConflict, wantDetail: 1},
		{name: "preserve restore focus", spec: OverlaySpec{PreserveFocus: true, RestoreFocus: true}, wantErr: errOverlayPreserveFocusConflict, wantCode: ovRejectPreserveFocusConflict, wantDetail: 2},
		{name: "preserve modal", spec: OverlaySpec{PreserveFocus: true, Modal: true}, wantErr: errOverlayPreserveFocusConflict, wantCode: ovRejectPreserveFocusConflict, wantDetail: 4},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sig, err := validateOverlaySpec(snapshotOverlaySpec(tc.spec))
			if !errors.Is(err, tc.wantErr) || sig.code != tc.wantCode || sig.detail != tc.wantDetail {
				t.Fatalf("validate = (%+v, %v), want code=%d detail=%d err=%v", sig, err, tc.wantCode, tc.wantDetail, tc.wantErr)
			}
			spec := tc.spec
			spec.Content = func(*Cx) Element { return Div().Style(NewStyle().Width(20).Height(20).Build()) }
			hc := newCorePre2BHeadless(t, nil, Overlay(spec))
			if len(hc.Errors()) != 1 || !errors.Is(hc.Errors()[0], tc.wantErr) {
				t.Fatalf("Phase 3c errors = %v, want %v", hc.Errors(), tc.wantErr)
			}
			if len(hc.win.pipeline.tree.overlays) != 0 || len(hc.win.pipeline.tree.overlayPlacedOrder) != 0 {
				t.Fatal("rejected overlay must not enter either order")
			}
		})
	}
}

func TestOverlayTopModalInteractionOrderingAndFocus(t *testing.T) {
	app := NewApp()
	topAction := NewAction("corepre2b.top.action", Interact)
	modalAction := NewAction("corepre2b.modal.action", Interact)
	app.RegisterActions(topAction, modalAction)
	topActionHits := 0
	app.On(modalAction.Handle(func(*Cx) error { return nil }))

	showTop := NewState(true)
	topRef, modalRef := NewRef(), NewRef()
	topClicks, modalDismiss, topDismiss := 0, 0, 0
	topPosition, modalPosition := Point{X: 210, Y: 30}, Point{X: 30, Y: 30}
	root := Func(func(cx *Cx) Element {
		return Column(
			Div().Focusable(true).Style(NewStyle().Width(40).Height(30).Build()),
			Overlay(OverlaySpec{
				Position: &modalPosition, Modal: true, FocusOnOpen: true, DismissOnEscape: true,
				DismissOnOutsideClick: true, ConsumeOutsideClick: true,
				OnDismiss: func(*Cx) { modalDismiss++ },
				Content: func(*Cx) Element {
					return Div().Ref(modalRef).Focusable(true).Action(modalAction).Style(NewStyle().Width(100).Height(50).Build())
				},
			}),
			When(showTop.Get(cx), Overlay(OverlaySpec{
				Position: &topPosition, Layer: OverlayLayerTop, FocusOnOpen: true, DismissOnEscape: true,
				DismissOnOutsideClick: true, ConsumeOutsideClick: true,
				OnDismiss: func(*Cx) { topDismiss++; showTop.Set(false) },
				Content: func(*Cx) Element {
					return Div().Ref(topRef).Focusable(true).Action(topAction).
						On(topAction.Handle(func(*Cx) error { topActionHits++; return nil })).
						OnClick(func(*Cx) { topClicks++ }).Style(NewStyle().Width(100).Height(50).Build())
				},
			})),
		)
	})
	hc := newCorePre2BHeadless(t, app, root)
	tree := hc.win.pipeline.tree
	if len(tree.overlays) != 2 {
		t.Fatalf("overlays = %v, want modal and top", tree.overlays)
	}
	modalHost := enclosingOverlay(tree.arena.resolve(modalRef.NodeID()))
	topHost := enclosingOverlay(tree.arena.resolve(topRef.NodeID()))
	if !slices.Equal(tree.overlays, []NodeID{modalHost.id, topHost.id}) {
		t.Fatalf("visual order = %v, want [%d %d]", tree.overlays, modalHost.id, topHost.id)
	}
	if ov := topHost.overlayCold(); ov.ownerModalID != 0 || ov.modalRank != 0 {
		t.Fatalf("top modal ownership = owner=%d rank=%d", ov.ownerModalID, ov.modalRank)
	}
	if got := hc.win.focus.nodeID; got != topRef.NodeID() {
		t.Fatalf("same-frame FocusOnOpen winner = %d, want top %d", got, topRef.NodeID())
	}
	if hit := hitTestTree(tree, corePre2BCenter(tree.arena.resolve(topRef.NodeID()))); hit == nil || !isSameLayerDescendantOrSelf(hit, topHost) {
		t.Fatalf("top hit = %v, want top subtree", hit)
	}

	var tabPlan overlayTabPlan
	buildOverlayTabPlan(tree, &tabPlan, modalHost, nil)
	if tabPlan.findIndex(topHost.id) < 0 {
		t.Fatal("top overlay missing from modal Tab plan")
	}
	if !modalScopeHasActionBindingMode(tree, modalHost, actionCallMeta(topAction), false) {
		t.Fatal("top action missing from modal interaction scope")
	}
	handled, _, err := hc.win.dispatchModalOverlayScopeMode(tree, tree.arena.resolve(topRef.NodeID()), topAction, modalHost, false)
	if !handled || err != nil || topActionHits != 1 {
		t.Fatalf("top scoped action = handled=%v hits=%d err=%v", handled, topActionHits, err)
	}

	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	if topClicks != 1 || modalDismiss != 0 {
		t.Fatalf("keyboard top activation clicks=%d modalDismiss=%d", topClicks, modalDismiss)
	}
	corePre2BClick(hc, corePre2BCenter(tree.arena.resolve(topRef.NodeID())))
	if topClicks != 2 || modalDismiss != 0 {
		t.Fatalf("pointer top activation clicks=%d modalDismiss=%d", topClicks, modalDismiss)
	}
	hc.win.input.enterAgentDispatch()
	gate := hc.win.resolveSemanticOverlayGate(tree, tree.arena.resolve(topRef.NodeID()), semActActivate, hc.win.input.nextActionEpoch())
	hc.win.finishInputDispatch(true)
	if gate != semGateProceed || modalDismiss != 0 {
		t.Fatalf("semantic top gate = %v modalDismiss=%d", gate, modalDismiss)
	}

	hc.win.sendKey(KeyEvent{Key: KeyEscape})
	hc.Frame()
	if topDismiss != 1 || modalDismiss != 0 || len(tree.overlays) != 1 {
		t.Fatalf("top Escape = topDismiss=%d modalDismiss=%d overlays=%v", topDismiss, modalDismiss, tree.overlays)
	}
	hc.win.sendKey(KeyEvent{Key: KeyEscape})
	if modalDismiss != 1 {
		t.Fatalf("modal Escape did not run after top closed: %d", modalDismiss)
	}
}

func TestOverlayTopUnfocusedModalActionOrigin(t *testing.T) {
	for _, allHandlers := range []bool{true, false} {
		t.Run(map[bool]string{true: "all handlers", false: "top handler only"}[allHandlers], func(t *testing.T) {
			app := NewApp()
			action := NewAction("corepre2b.unfocused.top", Interact)
			app.RegisterActions(action)
			if err := app.BindKeys(Key("x", action)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			topHits, modalHits, appHits := 0, 0, 0
			if allHandlers {
				app.On(action.Handle(func(*Cx) error { appHits++; return nil }))
			}
			hc := newCorePre2BHeadless(t, app, Column(
				Overlay(OverlaySpec{Modal: true, FocusOnOpen: false, Content: func(*Cx) Element {
					content := Div().Action(action).Style(NewStyle().Width(40).Height(30).Build())
					if allHandlers {
						content = content.On(action.Handle(func(*Cx) error { modalHits++; return nil }))
					}
					return content
				}}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, FocusOnOpen: false, Content: func(*Cx) Element {
					return Div().Action(action).On(action.Handle(func(*Cx) error { topHits++; return nil })).
						Style(NewStyle().Width(40).Height(30).Build())
				}}),
			))
			if hc.win.focus.nodeID != 0 {
				t.Fatalf("initial focus = %d, want zero", hc.win.focus.nodeID)
			}
			hc.win.sendKey(KeyEvent{Key: "x"})
			if topHits != 1 || modalHits != 0 || appHits != 0 {
				t.Fatalf("action hits top=%d modal=%d app=%d, want 1/0/0", topHits, modalHits, appHits)
			}
			if len(hc.Errors()) != 0 || len(app.errLedger.entries) != 0 {
				t.Fatalf("unfocused top action reported errors: headless=%v app=%v", hc.Errors(), app.errLedger.entries)
			}
		})
	}
}

func TestOverlayTopUnfocusedModalCoexistence(t *testing.T) {
	for _, kind := range []string{"preserve", "pass through", "empty"} {
		t.Run(kind, func(t *testing.T) {
			app := NewApp()
			action := NewAction("corepre2b.coexist.modal", Interact)
			app.RegisterActions(action)
			if err := app.BindKeys(Key("x", action)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			modalKeys, modalActions, appActions := 0, 0, 0
			app.On(action.Handle(func(*Cx) error { appActions++; return nil }))
			hc := newCorePre2BHeadless(t, app, Column(
				Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
					return Div().Action(action).
						On(action.Handle(func(*Cx) error { modalActions++; return nil })).
						OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
							if ev.Key != "k" {
								return false
							}
							modalKeys++
							return true
						}).
						Style(NewStyle().Width(60).Height(40).Build())
				}}),
				corePre2BDisplayTop(kind),
			))
			if hc.win.focus.nodeID != 0 {
				t.Fatalf("initial focus = %d, want zero", hc.win.focus.nodeID)
			}
			hc.win.sendKey(KeyEvent{Key: "k"})
			corePre2BRunActionPaths(t, hc, action)
			if modalKeys != 1 || modalActions != 3 || appActions != 0 {
				t.Fatalf("modal coexistence keys=%d actions=%d app=%d, want 1/3/0", modalKeys, modalActions, appActions)
			}
		})
	}

	t.Run("modal action binding falls back to parent", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.coexist.parent", Interact)
		app.RegisterActions(action)
		if err := app.BindKeys(Key("x", action)); err != nil {
			t.Fatalf("BindKeys: %v", err)
		}
		parentActions, appActions := 0, 0
		app.On(action.Handle(func(*Cx) error { appActions++; return nil }))
		hc := newCorePre2BHeadless(t, app, Div(
			Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
				return Div().Action(action).Style(NewStyle().Width(60).Height(40).Build())
			}}),
			corePre2BDisplayTop("preserve"),
		).On(action.Handle(func(*Cx) error { parentActions++; return nil })))
		corePre2BRunActionPaths(t, hc, action)
		if parentActions != 3 || appActions != 0 {
			t.Fatalf("modal parent fallback parent=%d app=%d, want 3/0", parentActions, appActions)
		}
	})
}

func TestOverlayTopUnfocusedLIFOAndRevocation(t *testing.T) {
	for _, mode := range []string{"top2", "top1", "modal"} {
		t.Run(mode, func(t *testing.T) {
			app := NewApp()
			action := NewAction("corepre2b.lifo", Interact)
			app.RegisterActions(action)
			if err := app.BindKeys(Key("x", action)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			var keys, actions []string
			keyHandler := func(name string) KeyHandler {
				return func(_ *Cx, ev KeyEvent) bool {
					if ev.Key != "k" {
						return false
					}
					keys = append(keys, name)
					return true
				}
			}
			actionHandler := func(name string) ActionHandler {
				return action.Handle(func(*Cx) error { actions = append(actions, name); return nil })
			}
			top1 := Div().Style(NewStyle().Width(50).Height(30).Build())
			top2 := Div().Style(NewStyle().Width(50).Height(30).Build())
			if mode != "modal" {
				top1 = top1.OnKeyDown(keyHandler("top1")).On(actionHandler("top1"))
			}
			if mode == "top2" {
				top2 = top2.OnKeyDown(keyHandler("top2")).On(actionHandler("top2"))
			}
			hc := newCorePre2BHeadless(t, app, Column(
				Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
					return Div().Action(action).OnKeyDown(keyHandler("modal")).On(actionHandler("modal")).
						Style(NewStyle().Width(60).Height(40).Build())
				}}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element { return top1 }}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element { return top2 }}),
			))
			hc.win.sendKey(KeyEvent{Key: "k"})
			corePre2BRunActionPaths(t, hc, action)
			if !slices.Equal(keys, []string{mode}) || !slices.Equal(actions, []string{mode, mode, mode}) {
				t.Fatalf("LIFO keys=%v actions=%v, want %q and three %q actions", keys, actions, mode, mode)
			}
		})
	}

	t.Run("revoked top stops lower scopes", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.lifo.revoked", Interact)
		app.RegisterActions(action)
		rebuild := NewState(false)
		var trace []string
		var hc *headlessCore
		hc = newCorePre2BHeadless(t, app, Func(func(cx *Cx) Element {
			_ = rebuild.Get(cx)
			return Column(
				Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
					return Div().OnKeyDown(func(*Cx, KeyEvent) bool { trace = append(trace, "modal"); return true })
				}}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
					return Div().OnKeyDown(func(*Cx, KeyEvent) bool { trace = append(trace, "top1"); return true })
				}}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
					return Div().OnKeyDown(func(*Cx, KeyEvent) bool {
						trace = append(trace, "top2")
						rebuild.Set(true)
						hc.Frame()
						return false
					})
				}}),
			)
		}))
		hc.win.sendKey(KeyEvent{Key: "k"})
		if !slices.Equal(trace, []string{"top2"}) {
			t.Fatalf("revoked L3 trace = %v, want [top2]", trace)
		}
		var revokedL3 bool
		var directErr error
		hc.win.withAgentDispatchScope(func(uint64) {
			rebuild.Set(false)
			hc.Frame()
			revokedL3 = hc.win.dispatchKeyL3BubbleUnfocused(hc.win.pipeline.tree, KeyEvent{Key: "k"})
			directErr = hc.win.dispatchDirectUnfocused(action)
		})
		if revokedL3 || !errors.Is(directErr, context.Canceled) {
			t.Fatalf("pre-revoked unfocused dispatch handled=%v err=%v, want false/context.Canceled", revokedL3, directErr)
		}
	})

	t.Run("higher top disables lower top during L3", func(t *testing.T) {
		top1Ref := NewRef()
		var trace []string
		var hc *headlessCore
		hc = newCorePre2BHeadless(t, nil, Column(
			Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
				return Div().OnKeyDown(func(*Cx, KeyEvent) bool { trace = append(trace, "modal"); return true })
			}}),
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return Div().Ref(top1Ref).OnKeyDown(func(*Cx, KeyEvent) bool { trace = append(trace, "top1"); return true })
			}}),
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return Div().OnKeyDown(func(*Cx, KeyEvent) bool {
					trace = append(trace, "top2")
					top1 := enclosingOverlay(hc.win.pipeline.tree.arena.resolve(top1Ref.NodeID()))
					top1.flags |= flagDisabled
					return false
				})
			}}),
		))
		hc.win.sendKey(KeyEvent{Key: "k"})
		if !slices.Equal(trace, []string{"top2", "modal"}) {
			t.Fatalf("dynamic noninteractive Top trace = %v, want [top2 modal]", trace)
		}
	})
}

func TestOverlayTopFocusedScopeBoundary(t *testing.T) {
	app := NewApp()
	action := NewAction("corepre2b.focused.top", Interact)
	app.RegisterActions(action)
	if err := app.BindKeys(Key("x", action)); err != nil {
		t.Fatalf("BindKeys: %v", err)
	}
	var trace []string
	top2Ref := NewRef()
	scoped := func(name string) *DivElement {
		return Div().Action(action).
			OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
				if ev.Key == "k" {
					trace = append(trace, name+" key")
					return true
				}
				return false
			}).
			On(action.Handle(func(*Cx) error { trace = append(trace, name+" action"); return nil }))
	}
	top1, modal := scoped("top1"), scoped("modal")
	hc := newCorePre2BHeadless(t, app, Column(
		Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element { return modal }}),
		Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element { return top1 }}),
		Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
			return Div().Ref(top2Ref).Focusable(true).Style(NewStyle().Width(50).Height(30).Build())
		}}),
	))
	hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: top2Ref.NodeID()})
	hc.Frame()
	if hc.win.focus.nodeID != top2Ref.NodeID() {
		t.Fatalf("focused Top2 = %d, want %d", hc.win.focus.nodeID, top2Ref.NodeID())
	}
	tree := hc.win.pipeline.tree
	if hc.win.dispatchKeyL3Bubble(tree, top2Ref.NodeID(), hc.win.focus.pendingSeq, nil, KeyEvent{Key: "k"}) {
		t.Fatal("focused empty chain unexpectedly handled L3")
	}
	var invalidChainHandled, revokedChainHandled bool
	hc.win.withAgentDispatchScope(func(uint64) {
		invalidChainHandled = hc.win.dispatchKeyL3BubbleChain(tree, []NodeID{NodeID(999999)}, nil, 0, KeyEvent{Key: "k"})
		hc.win.input.commitGen++
		revokedChainHandled = hc.win.dispatchKeyL3BubbleChain(tree, []NodeID{NodeID(999999)}, nil, 0, KeyEvent{Key: "k"})
	})
	if invalidChainHandled || revokedChainHandled {
		t.Fatalf("invalid/revoked chain handled = %v/%v, want false/false", invalidChainHandled, revokedChainHandled)
	}
	hc.win.sendKey(KeyEvent{Key: "k"})
	hc.win.sendKey(KeyEvent{Key: "x"})
	res := hc.win.agentWindow().Invoke(corebridge.AgentInvokeRequest{Action: action.Name(), GrantedCap: corebridge.AgentCapInteract})
	if res.Err == nil || res.Executed {
		t.Fatalf("focused Top2 Agent Invoke = %+v, want unhandled", res)
	}
	if len(trace) != 0 {
		t.Fatalf("focused Top2 escaped its scope: %v", trace)
	}
}

func TestOverlayTopUnfocusedSemanticDisabledAccumulation(t *testing.T) {
	for _, fallback := range []string{"top1", "modal"} {
		t.Run("skip disabled top2 to "+fallback, func(t *testing.T) {
			app := NewApp()
			action := NewAction("corepre2b.sem.fallback", Interact)
			app.RegisterActions(action)
			top2Actions, fallbackActions := 0, 0
			top1 := Div().Style(NewStyle().Width(50).Height(30).Build())
			modal := Div().Style(NewStyle().Width(60).Height(40).Build())
			if fallback == "top1" {
				top1 = top1.On(action.Handle(func(*Cx) error { fallbackActions++; return nil }))
			} else {
				modal = modal.On(action.Handle(func(*Cx) error { fallbackActions++; return nil }))
			}
			hc := newCorePre2BHeadless(t, app, Column(
				Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element { return modal }}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element { return top1 }}),
				Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
					return WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
						Div().On(action.Handle(func(*Cx) error { top2Actions++; return nil })))
				}}),
			))
			res := hc.win.agentWindow().Invoke(corebridge.AgentInvokeRequest{Action: action.Name(), GrantedCap: corebridge.AgentCapInteract})
			if res.Err != nil || !res.Executed || top2Actions != 0 || fallbackActions != 1 {
				t.Fatalf("semantic fallback res=%+v top2=%d fallback=%d", res, top2Actions, fallbackActions)
			}
		})
	}

	t.Run("disabled top preserves semantic error and nil modal origin", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.sem.error", Interact)
		app.RegisterActions(action)
		top2Actions := 0
		modalRef := NewRef()
		hc := newCorePre2BHeadless(t, app, Column(
			Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
				return Div().Ref(modalRef).Action(action).Style(NewStyle().Width(60).Height(40).Build())
			}}),
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
					Div().On(action.Handle(func(*Cx) error { top2Actions++; return nil })))
			}}),
		))
		tree := hc.win.pipeline.tree
		modal := activeModalNode(tree)
		handled, err := hc.win.dispatchIndirectInScopeMode(0, action, modal, true)
		if handled || !errors.Is(err, errSemDisabledAction) || top2Actions != 0 {
			t.Fatalf("semantic accumulation handled=%v err=%v top2=%d", handled, err, top2Actions)
		}
		res := hc.win.agentWindow().Invoke(corebridge.AgentInvokeRequest{Action: action.Name(), GrantedCap: corebridge.AgentCapInteract})
		if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
			t.Fatalf("semantic accumulation Agent Invoke = %+v, want disabled", res)
		}
		modalContent := tree.arena.resolve(modalRef.NodeID())
		modal.flags |= flagDisabled
		modalContent.flags |= flagDisabled
		handled, blocked, err := hc.win.dispatchModalOverlayScopeMode(tree, nil, action, modal, true)
		if handled || !blocked || err != nil {
			t.Fatalf("nil modal origin handled=%v blocked=%v err=%v, want false/true/nil", handled, blocked, err)
		}
		handled, blocked, err = hc.win.dispatchModalOverlayScopeMode(tree, &RenderNode{}, action, modal, true)
		modal.flags &^= flagDisabled
		modalContent.flags &^= flagDisabled
		if handled || blocked || err != nil {
			t.Fatalf("outside nil modal origin handled=%v blocked=%v err=%v, want false/false/nil", handled, blocked, err)
		}
	})

	t.Run("no modal action binding stays modal blocked", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.sem.modal.blocked", Interact)
		app.RegisterActions(action)
		hc := newCorePre2BHeadless(t, app, Column(
			Overlay(OverlaySpec{Modal: true, Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(60).Height(40).Build())
			}}),
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
					Div().On(action.Handle(func(*Cx) error { return nil })))
			}}),
		))
		handled, err := hc.win.dispatchIndirectInScopeMode(0, action, activeModalNode(hc.win.pipeline.tree), true)
		if handled || !errors.Is(err, errModalBlockedAction) {
			t.Fatalf("modal-blocked accumulation handled=%v err=%v", handled, err)
		}
	})
}

func TestOverlayTopUnfocusedWithoutModal(t *testing.T) {
	t.Run("interactive top wins", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.no.modal.top", Interact)
		app.RegisterActions(action)
		if err := app.BindKeys(Key("x", action)); err != nil {
			t.Fatalf("BindKeys: %v", err)
		}
		topKeys, topActions, rootActions := 0, 0, 0
		hc := newCorePre2BHeadless(t, app, Div(
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return Div().OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					if ev.Key != "k" {
						return false
					}
					topKeys++
					return true
				}).
					On(action.Handle(func(*Cx) error { topActions++; return nil }))
			}}),
		).On(action.Handle(func(*Cx) error { rootActions++; return nil })))
		hc.win.sendKey(KeyEvent{Key: "k"})
		corePre2BRunActionPaths(t, hc, action)
		if topKeys != 1 || topActions != 3 || rootActions != 0 {
			t.Fatalf("interactive top keys=%d actions=%d root=%d, want 1/3/0", topKeys, topActions, rootActions)
		}
		tree := hc.win.pipeline.tree
		var topBuf [maxActiveOverlays]NodeID
		tops := collectInteractiveTopOverlaysLIFO(tree, &topBuf)
		if len(tops) != 1 {
			t.Fatalf("interactive top count = %d, want 1", len(tops))
		}
		content := firstVisibleOverlayContentNode(tree.arena.resolve(tops[0]))
		content.flags |= flagDisabled
		var hostSkippedHandled bool
		hc.win.withAgentDispatchScope(func(uint64) {
			hostSkippedHandled = hc.win.dispatchKeyL3BubbleUnfocused(tree, KeyEvent{Key: "k"})
		})
		content.flags &^= flagDisabled
		if hostSkippedHandled {
			t.Fatal("overlay host origin unexpectedly handled L3")
		}
	})

	for _, kind := range []string{"preserve", "pass through", "empty"} {
		t.Run("display top falls back to document "+kind, func(t *testing.T) {
			app := NewApp()
			action := NewAction("corepre2b.no.modal.document", Interact)
			app.RegisterActions(action)
			if err := app.BindKeys(Key("x", action)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			rootKeys, rootActions, appActions := 0, 0, 0
			app.On(action.Handle(func(*Cx) error { appActions++; return nil }))
			hc := newCorePre2BHeadless(t, app, Div(
				corePre2BDisplayTop(kind),
			).OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
				if ev.Key != "k" {
					return false
				}
				rootKeys++
				return true
			}).
				On(action.Handle(func(*Cx) error { rootActions++; return nil })))
			hc.win.sendKey(KeyEvent{Key: "k"})
			corePre2BRunActionPaths(t, hc, action)
			if rootKeys != 1 || rootActions != 3 || appActions != 0 {
				t.Fatalf("document fallback keys=%d root=%d app=%d, want 1/3/0", rootKeys, rootActions, appActions)
			}
		})
	}

	t.Run("document chain falls back to app", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.no.modal.app", Interact)
		app.RegisterActions(action)
		if err := app.BindKeys(Key("x", action)); err != nil {
			t.Fatalf("BindKeys: %v", err)
		}
		appActions := 0
		app.On(action.Handle(func(*Cx) error { appActions++; return nil }))
		hc := newCorePre2BHeadless(t, app, Div(corePre2BDisplayTop("preserve")))
		corePre2BRunActionPaths(t, hc, action)
		if appActions != 3 {
			t.Fatalf("app fallback actions = %d, want 3", appActions)
		}
	})

	t.Run("semantic disabled top without fallback", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.no.modal.sem", Interact)
		app.RegisterActions(action)
		hc := newCorePre2BHeadless(t, app, Div(
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
					Div().On(action.Handle(func(*Cx) error { return nil })))
			}}),
		))
		handled, err := hc.win.dispatchIndirectInScopeMode(0, action, nil, true)
		if handled || !errors.Is(err, errSemDisabledAction) {
			t.Fatalf("nil-modal semantic accumulation handled=%v err=%v", handled, err)
		}
	})

	t.Run("origin and direct guards", func(t *testing.T) {
		if unfocusedDocRootOrigin(nil) != nil {
			t.Fatal("nil document tree returned an origin")
		}
		var topBuf [maxActiveOverlays]NodeID
		if tops := collectInteractiveTopOverlaysLIFO(nil, &topBuf); len(tops) != 0 {
			t.Fatalf("nil tree Top count = %d, want 0", len(tops))
		}
		app := NewApp()
		action := NewAction("corepre2b.no.modal.guards", Interact)
		app.RegisterActions(action)
		hc := newCorePre2BHeadless(t, app, Div())
		if err := hc.win.dispatchDirectUnfocused(nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid direct unfocused error = %v, want ErrInvalidInput", err)
		}
		if handled, err := hc.win.dispatchIndirectInScopeMode(0, nil, nil, true); handled || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("invalid indirect unfocused = %v/%v, want false/ErrInvalidInput", handled, err)
		}
		if err := (&Window{}).dispatchDirectUnfocused(action); err == nil {
			t.Fatal("unready direct unfocused dispatch unexpectedly succeeded")
		}
		if handled, err := (&Window{}).dispatchIndirectInScopeMode(0, action, nil, true); handled || err == nil {
			t.Fatalf("unready indirect unfocused = %v/%v, want false/error", handled, err)
		}
		if err := hc.win.dispatchDirectUnfocused(action); err == nil {
			t.Fatal("unhandled direct unfocused dispatch unexpectedly succeeded")
		}
		root := hc.win.pipeline.tree.rootNode()
		root.flags |= flagHidden
		if unfocusedDocRootOrigin(hc.win.pipeline.tree) != nil {
			t.Fatal("hidden document root returned an origin")
		}
		var nilOriginHandled, revokedHandled, revokedFromHandled bool
		var revokedErr, revokedFromErr error
		hc.win.withAgentDispatchScope(func(uint64) {
			nilOriginHandled = hc.win.dispatchKeyL3BubbleUnfocused(hc.win.pipeline.tree, KeyEvent{Key: "k"})
		})
		root.flags &^= flagHidden
		hc.win.withAgentDispatchScope(func(uint64) {
			hc.win.input.commitGen++
			revokedHandled, revokedErr = hc.win.dispatchIndirectInScopeMode(0, action, nil, true)
			revokedFromHandled, revokedFromErr = hc.win.dispatchIndirectInScopeMode(root.id, action, nil, true)
		})
		if nilOriginHandled || revokedHandled || revokedErr != nil || revokedFromHandled || revokedFromErr != nil {
			t.Fatalf("origin/revoked guards handled=%v/%v/%v err=%v/%v, want all false and nil errors", nilOriginHandled, revokedHandled, revokedFromHandled, revokedErr, revokedFromErr)
		}
	})

	t.Run("focused document bypasses unfocused top", func(t *testing.T) {
		app := NewApp()
		action := NewAction("corepre2b.no.modal.focused", Interact)
		app.RegisterActions(action)
		if err := app.BindKeys(Key("x", action)); err != nil {
			t.Fatalf("BindKeys: %v", err)
		}
		docRef := NewRef()
		topKeys, topActions, docKeys, docActions := 0, 0, 0, 0
		hc := newCorePre2BHeadless(t, app, Div(
			Div().Ref(docRef).Focusable(true).
				OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					if ev.Key != "k" {
						return false
					}
					docKeys++
					return true
				}).
				On(action.Handle(func(*Cx) error { docActions++; return nil })),
			Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return Div().OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					if ev.Key != "k" {
						return false
					}
					topKeys++
					return true
				}).
					On(action.Handle(func(*Cx) error { topActions++; return nil }))
			}}),
		))
		hc.win.setPendingFocus(pendingFocusIntent{kind: focusIntentNode, source: focusSourceProgrammatic, nodeID: docRef.NodeID()})
		hc.Frame()
		hc.win.sendKey(KeyEvent{Key: "k"})
		hc.win.sendKey(KeyEvent{Key: "x"})
		res := hc.win.agentWindow().Invoke(corebridge.AgentInvokeRequest{Action: action.Name(), GrantedCap: corebridge.AgentCapInteract})
		if res.Err != nil || !res.Executed {
			t.Fatalf("focused document Agent Invoke = %+v", res)
		}
		if topKeys != 0 || topActions != 0 || docKeys != 1 || docActions != 2 {
			t.Fatalf("focused document top=%d/%d doc=%d/%d, want 0/0 and 1/2", topKeys, topActions, docKeys, docActions)
		}
	})
}

func TestOverlayTopOutsideClickDoesNotAbsorbModalDismiss(t *testing.T) {
	showModal, showTop := NewState(true), NewState(true)
	modalRef, topRef := NewRef(), NewRef()
	modalPosition, topPosition := Point{X: 30, Y: 30}, Point{X: 220, Y: 30}
	modalDismiss, topDismiss := 0, 0
	hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
		return Column(
			When(showModal.Get(cx), Overlay(OverlaySpec{
				Position: &modalPosition, Modal: true, DismissOnOutsideClick: true, ConsumeOutsideClick: true,
				OnDismiss: func(*Cx) { modalDismiss++; showModal.Set(false) },
				Content: func(*Cx) Element {
					return Div().Ref(modalRef).Style(NewStyle().Width(100).Height(50).Build())
				},
			})),
			When(showTop.Get(cx), Overlay(OverlaySpec{
				Position: &topPosition, Layer: OverlayLayerTop, DismissOnOutsideClick: true, ConsumeOutsideClick: true,
				OnDismiss: func(*Cx) { topDismiss++; showTop.Set(false) },
				Content: func(*Cx) Element {
					return Div().Ref(topRef).Style(NewStyle().Width(100).Height(50).Build())
				},
			})),
		)
	}))
	tree := hc.win.pipeline.tree
	modalHost := enclosingOverlay(tree.arena.resolve(modalRef.NodeID()))
	topHost := enclosingOverlay(tree.arena.resolve(topRef.NodeID()))
	outside := Point{X: 380, Y: 280}
	ev := PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: outside}
	plan := hc.win.input.planOutsideClickDismiss(tree, ev, 0, hc.win.input.nextActionEpoch())
	if !plan.consumedOutside || !slices.Equal(plan.targets[:plan.count], []NodeID{topHost.id, modalHost.id}) {
		t.Fatalf("outside dismiss plan = targets %v consumed=%v, want [%d %d] consumed", plan.targets[:plan.count], plan.consumedOutside, topHost.id, modalHost.id)
	}
	corePre2BClick(hc, outside)
	hc.Frame()
	if topDismiss != 1 || modalDismiss != 1 || len(tree.overlays) != 0 {
		t.Fatalf("outside dismiss top=%d modal=%d overlays=%v, want 1/1/empty", topDismiss, modalDismiss, tree.overlays)
	}
}

func corePre2BCenter(n *RenderNode) Point {
	return Point{X: n.bounds.X + n.bounds.Width/2, Y: n.bounds.Y + n.bounds.Height/2}
}

func TestOverlayTopNestedDefaultAndDynamicOwnership(t *testing.T) {
	layer := NewState(OverlayLayerTop)
	modalPosition := Point{X: 20, Y: 20}
	topRef, defaultRef := NewRef(), NewRef()
	hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
		_ = layer.Get(cx)
		return Overlay(OverlaySpec{
			Position: &modalPosition, Modal: true,
			Content: func(*Cx) Element {
				return Div(
					Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
					Overlay(OverlaySpec{
						Layer: layer.Get(cx),
						Content: func(*Cx) Element {
							return Div(
								Div().Ref(defaultRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build()),
								Overlay(OverlaySpec{Content: func(*Cx) Element {
									return Div().Style(NewStyle().Width(20).Height(20).Build())
								}}),
							).Style(NewStyle().Width(60).Height(40).Build())
						},
					}),
				).Style(NewStyle().Width(100).Height(80).Build())
			},
		})
	}))
	tree := hc.win.pipeline.tree
	if len(tree.overlays) != 3 {
		t.Fatalf("overlays = %v, want modal, switching overlay, nested default", tree.overlays)
	}
	switchHost := enclosingOverlay(tree.arena.resolve(defaultRef.NodeID()))
	if switchHost.overlayCold().ownerModalID != 0 || switchHost.overlayCold().modalRank != 0 {
		t.Fatal("top overlay acquired modal ownership")
	}
	var defaultChild *RenderNode
	for _, id := range tree.overlays {
		node := tree.arena.resolve(id)
		if node != switchHost && node.overlayCold() != nil && !node.overlayCold().spec.modal {
			defaultChild = node
		}
	}
	if defaultChild == nil || enclosingActiveTopOverlay(defaultChild) != nil {
		t.Fatal("nested default overlay must not inherit top band")
	}
	if defaultChild.overlayCold().ownerModalID != activeModalNode(tree).id || nodeBlockedByModalOverlay(tree, defaultChild) {
		t.Fatal("default child whose dependency closure contains the modal must remain in modal scope")
	}

	layer.Set(OverlayLayerDefault)
	hc.Frame()
	modalHost := activeModalNode(tree)
	if switchHost.overlayCold().ownerModalID != modalHost.id || switchHost.overlayCold().modalRank == 0 {
		t.Fatal("Top to Default did not restore modal ownership in the same frame")
	}
	layer.Set(OverlayLayerTop)
	hc.Frame()
	if switchHost.overlayCold().ownerModalID != 0 || switchHost.overlayCold().modalRank != 0 {
		t.Fatal("Default to Top did not clear modal ownership in the same frame")
	}

	unownedRef := NewRef()
	otherModalPosition, otherTopPosition := Point{X: 20, Y: 20}, Point{X: 200, Y: 20}
	unownedHC := newCorePre2BHeadless(t, nil, Column(
		Overlay(OverlaySpec{Position: &otherModalPosition, Modal: true, Content: func(*Cx) Element {
			return Div().Style(NewStyle().Width(60).Height(40).Build())
		}}),
		Overlay(OverlaySpec{Position: &otherTopPosition, Layer: OverlayLayerTop, Content: func(*Cx) Element {
			return Overlay(OverlaySpec{Content: func(*Cx) Element {
				return Div().Ref(unownedRef).Focusable(true).Style(NewStyle().Width(40).Height(30).Build())
			}})
		}}),
	))
	unownedNode := unownedHC.win.pipeline.tree.arena.resolve(unownedRef.NodeID())
	if enclosingActiveTopOverlay(unownedNode) != nil || !nodeBlockedByModalOverlay(unownedHC.win.pipeline.tree, unownedNode) {
		t.Fatal("unowned default nested in an independent top must remain blocked by active modal")
	}
}

func TestOverlayTopExistingTopDoesNotBlockModalFocusOnOpen(t *testing.T) {
	for _, sameFrame := range []bool{false, true} {
		t.Run(map[bool]string{false: "existing top", true: "same frame"}[sameFrame], func(t *testing.T) {
			showModal := NewState(sameFrame)
			topRef, modalRef := NewRef(), NewRef()
			root := Func(func(cx *Cx) Element {
				return Column(
					Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
						return Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
					}}),
					When(showModal.Get(cx), Overlay(OverlaySpec{Modal: true, FocusOnOpen: true, Content: func(*Cx) Element {
						return Div().Ref(modalRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
					}})),
				)
			})
			hc := newCorePre2BHeadless(t, nil, root)
			if !sameFrame {
				showModal.Set(true)
				hc.Frame()
			}
			if got := hc.win.focus.nodeID; got != modalRef.NodeID() {
				t.Fatalf("modal FocusOnOpen = %d, want %d", got, modalRef.NodeID())
			}
			tree := hc.win.pipeline.tree
			topHost := enclosingOverlay(tree.arena.resolve(topRef.NodeID()))
			modalHost := enclosingOverlay(tree.arena.resolve(modalRef.NodeID()))
			if !slices.Equal(tree.overlays, []NodeID{modalHost.id, topHost.id}) {
				t.Fatalf("visual order = %v, want modal before top [%d %d]", tree.overlays, modalHost.id, topHost.id)
			}
		})
	}

	t.Run("focused existing top", func(t *testing.T) {
		showModal := NewState(false)
		topRef, modalRef := NewRef(), NewRef()
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Column(
				Overlay(OverlaySpec{Layer: OverlayLayerTop, FocusOnOpen: true, Content: func(*Cx) Element {
					return Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
				}}),
				When(showModal.Get(cx), Overlay(OverlaySpec{Modal: true, FocusOnOpen: true, Content: func(*Cx) Element {
					return Div().Ref(modalRef).Focusable(true).Style(NewStyle().Width(30).Height(20).Build())
				}})),
			)
		}))
		if got := hc.win.focus.nodeID; got != topRef.NodeID() {
			t.Fatalf("initial top focus = %d, want %d", got, topRef.NodeID())
		}
		showModal.Set(true)
		hc.Frame()
		if got := hc.win.focus.nodeID; got != modalRef.NodeID() {
			t.Fatalf("modal FocusOnOpen with focused existing top = %d, want %d", got, modalRef.NodeID())
		}
	})
}

func TestOverlayTopFocusCandidateSkipsNilOverlayEntry(t *testing.T) {
	backgroundRef := NewRef()
	hc := newCorePre2BHeadless(t, nil, Column(
		Div().Ref(backgroundRef).Focusable(true).Style(NewStyle().Width(40).Height(30).Build()),
		Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
			return Div().Focusable(true).Style(NewStyle().Width(40).Height(30).Build())
		}}),
	))
	tree := hc.win.pipeline.tree
	backgroundID := backgroundRef.NodeID()
	tree.overlays = append(tree.overlays, backgroundID)
	stack := []overlayFocusEntry{{overlayID: backgroundID}}
	prune := overlayStackPruneResult{}
	const sentinelFocus = NodeID(77)
	_, nextFocus, _ := enterNewOverlaysOnCommitPlan(tree, false, &hc.win.focus.snap, stack, &prune, false, false, sentinelFocus, false, 0, false, nil)
	if nextFocus != sentinelFocus {
		t.Fatalf("skipped top/nil candidates changed focus to %d", nextFocus)
	}
}

func TestOverlayTopFaultModalEscapeClosePreemptsTop(t *testing.T) {
	for _, useClick := range []bool{false, true} {
		t.Run(map[bool]string{false: "escape", true: "close click"}[useClick], func(t *testing.T) {
			topRef := NewRef()
			modalPosition, topPosition := Point{X: 30, Y: 30}, Point{X: 260, Y: 210}
			faultDismiss, topDismiss := 0, 0
			hc := newCorePre2BHeadless(t, nil, Column(
				Overlay(OverlaySpec{
					Position: &modalPosition, Modal: true,
					OnDismiss: func(*Cx) { faultDismiss++ },
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { panic("core pre 2b fault") },
							func(error, func()) Element { return Div().Style(NewStyle().Width(100).Height(40).Build()) },
						)
					},
				}),
				Overlay(OverlaySpec{
					Position: &topPosition, Layer: OverlayLayerTop, FocusOnOpen: true, DismissOnEscape: true,
					OnDismiss: func(*Cx) { topDismiss++ },
					Content: func(*Cx) Element {
						return Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(80).Height(40).Build())
					},
				}),
			))
			tree := hc.win.pipeline.tree
			modalHost := activeModalNode(tree)
			if modalHost == nil || !modalHost.overlayCold().faultActive {
				t.Fatal("expected active fault modal")
			}
			if got := hc.win.focus.nodeID; got != topRef.NodeID() {
				t.Fatalf("initial focus = %d, want top %d", got, topRef.NodeID())
			}
			_, closeBtn := activeFaultEscapeCloseNode(tree)
			if closeBtn == nil || closeBtn.bounds.Empty() {
				t.Fatal("fault close button was not drawn")
			}
			if hit := hitTestTree(tree, corePre2BCenter(closeBtn)); hit == nil || !isSameLayerDescendantOrSelf(hit, closeBtn) {
				t.Fatal("fault close button is not hit-testable above the top overlay")
			}
			if useClick {
				corePre2BClick(hc, corePre2BCenter(closeBtn))
			} else {
				hc.win.sendKey(KeyEvent{Key: KeyEscape})
			}
			if faultDismiss != 1 || topDismiss != 0 {
				t.Fatalf("fault escape dismissals fault=%d top=%d, want 1/0", faultDismiss, topDismiss)
			}
		})
	}
}

func TestOverlayPlacedOrderFastPathAliasAndFailureRecovery(t *testing.T) {
	topRef := NewRef()
	topPosition := Point{X: 100, Y: 40}
	hc := newCorePre2BHeadless(t, nil, Overlay(OverlaySpec{
		Position: &topPosition, Layer: OverlayLayerTop,
		Content: func(*Cx) Element {
			return Div(
				Div().Ref(topRef).Style(NewStyle().Width(100).Height(30).Build()),
				Overlay(OverlaySpec{AnchorRef: topRef, Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(20).Build())
				}}),
			).Style(NewStyle().Width(100).Height(30).Build())
		},
	}))
	pipe := hc.win.pipeline
	tree := pipe.tree
	if len(tree.overlayPlacedOrder) != 2 || len(tree.overlays) != 2 {
		t.Fatalf("placed=%v visual=%v", tree.overlayPlacedOrder, tree.overlays)
	}
	parent := enclosingOverlay(tree.arena.resolve(topRef.NodeID()))
	child := NodeID(0)
	for _, id := range tree.overlayPlacedOrder {
		if id != parent.id {
			child = id
		}
	}
	if !slices.Equal(tree.overlayPlacedOrder, []NodeID{parent.id, child}) ||
		!slices.Equal(tree.overlays, []NodeID{child, parent.id}) {
		t.Fatalf("orders placed=%v visual=%v, want parent-first placement and child-first visual", tree.overlayPlacedOrder, tree.overlays)
	}
	if err := validateOverlayPlacedOrder(tree); err != nil {
		t.Fatalf("placed order invariant: %v", err)
	}
	ctx := &overlayRunCtx{
		baseTheme: hc.app.Theme(), baseDir: LayoutDirectionLeftToRight,
		width: 400, height: 300, scale: 1, physW: 400, physH: 300,
		viewport: Rect{Width: 400, Height: 300},
	}
	st := &presentRestartState{baseTheme: ctx.baseTheme, baseDir: ctx.baseDir, width: 400, height: 300, scale: 1}
	if !pipe.canRunOverlayFastPath(tree.rootNode(), ctx, st) {
		t.Fatal("parent-first placed order did not qualify for fast path")
	}
	if ok, _, fastPanic := pipe.runOverlayFastPath(tree.rootNode(), ctx, st); !ok || fastPanic != nil {
		t.Fatalf("fast path = ok=%v panic=%v", ok, fastPanic)
	}
	if err := pipe.verifyCommittedAlias(); err != nil {
		t.Fatalf("placed-order alias rebuild: %v", err)
	}
	pipe.handleIndex.layers = pipe.handleIndex.layers[:0]
	pipe.unwindPresentFailure(nil)
	if !slices.Equal(pipe.handleIndex.layers, tree.overlayPlacedOrder) {
		t.Fatalf("unwind layers = %v, want %v", pipe.handleIndex.layers, tree.overlayPlacedOrder)
	}
	hc.Frame()

	ov := parent.overlayCold()
	frozen := snapshotOverlayPriorityKey(nil, tree, parent, ov)
	ov.beginHiddenDismiss(frozen)
	ov.spec.layer = OverlayLayerDefault
	if ov.hiddenDismissKey != frozen {
		t.Fatal("Layer mutation rewrote frozen hidden-dismiss priority")
	}

	tree.removeOverlayID(child)
	if slices.Contains(tree.overlayPlacedOrder, child) || slices.Contains(tree.overlays, child) {
		t.Fatal("removeOverlayID did not remove child from both orders")
	}
}

func TestOverlayPlacedOrderArbitratesTopDefaultHandleConflicts(t *testing.T) {
	for _, topFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "default placed first", true: "top placed first"}[topFirst], func(t *testing.T) {
			sharedRef := NewRef()
			sharedKey := NewGlobalKey()
			defaultOverlay := Overlay(OverlaySpec{Content: func(*Cx) Element {
				return layerGuard("default-fallback", Div().ID("default-owner").Ref(sharedRef).GlobalKey(sharedKey).
					Style(NewStyle().Width(40).Height(30).Build()))
			}})
			topOverlay := Overlay(OverlaySpec{Layer: OverlayLayerTop, Content: func(*Cx) Element {
				return layerGuard("top-fallback", Div().ID("top-owner").Ref(sharedRef).GlobalKey(sharedKey).
					Style(NewStyle().Width(40).Height(30).Build()))
			}})
			root := Column(defaultOverlay, topOverlay)
			winner, loser := "default", "top"
			if topFirst {
				root = Column(topOverlay, defaultOverlay)
				winner, loser = loser, winner
			}
			hc := newCorePre2BHeadless(t, nil, root)
			tree := hc.win.pipeline.tree
			winnerID, err := tree.lookupByID(winner + "-owner")
			if err != nil {
				t.Fatalf("winner %q is not mounted: %v", winner, err)
			}
			if _, err := tree.lookupByID(loser + "-owner"); err == nil {
				t.Fatalf("loser %q retained a conflicting owner", loser)
			}
			if _, err := tree.lookupByID(loser + "-fallback"); err != nil {
				t.Fatalf("loser %q did not mount its fallback: %v", loser, err)
			}
			scopedKey := scopedGlobalKey{hostID: nodeDeferredHostID(tree.arena.resolve(winnerID)), key: sharedKey}
			if sharedRef.NodeID() != winnerID || tree.refs[sharedRef] != winnerID || len(tree.globalKeys) != 1 || tree.globalKeys[scopedKey] != winnerID {
				t.Fatalf("handle winners ref=%d committedRef=%d globalKeys=%v, want %d at %+v", sharedRef.NodeID(), tree.refs[sharedRef], tree.globalKeys, winnerID, scopedKey)
			}
			if err := validateOverlayPlacedOrder(tree); err != nil {
				t.Fatalf("placed order invariant: %v", err)
			}
			if err := hc.win.pipeline.verifyCommittedAlias(); err != nil {
				t.Fatalf("committed handle alias: %v", err)
			}
		})
	}
}

func TestOverlayPlacedOrderEmptyRootAndIndependentRemoval(t *testing.T) {
	mounted := NewState(true)
	hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
		if !mounted.Get(cx) {
			return nil
		}
		return Overlay(OverlaySpec{Content: func(*Cx) Element {
			return Div().Style(NewStyle().Width(20).Height(20).Build())
		}})
	}))
	tree := hc.win.pipeline.tree
	mounted.Set(false)
	hc.Frame()
	if len(tree.overlays) != 0 || len(tree.overlayPlacedOrder) != 0 || len(hc.win.pipeline.handleIndex.layers) != 0 {
		t.Fatalf("empty root left visual=%v placed=%v layers=%v", tree.overlays, tree.overlayPlacedOrder, hc.win.pipeline.handleIndex.layers)
	}
	pipe := hc.win.pipeline
	pipe.handleIndex.layers = append(pipe.handleIndex.layers[:0], 1)
	pipe.commitEmptyRootPublish(&presentRestartState{skipPaint: true, baseTheme: hc.app.Theme(), baseDir: LayoutDirectionLeftToRight, width: 400, height: 300, scale: 1})
	if len(pipe.handleIndex.layers) != 0 {
		t.Fatal("commitEmptyRootPublish retained handle layers")
	}
	pipe.handleIndex.layers = append(pipe.handleIndex.layers[:0], 1)
	pipe.clearEmptyFrame(hc.app.Theme(), 400, 300, 1)
	if len(pipe.handleIndex.layers) != 0 {
		t.Fatal("clearEmptyFrame retained handle layers")
	}

	manual := &treeStore{overlays: []NodeID{1}, overlayPlacedOrder: []NodeID{2}}
	manual.removeOverlayID(2)
	if !slices.Equal(manual.overlays, []NodeID{1}) || len(manual.overlayPlacedOrder) != 0 {
		t.Fatalf("independent placed removal failed: visual=%v placed=%v", manual.overlays, manual.overlayPlacedOrder)
	}
	manual.removeOverlayID(1)
	if len(manual.overlays) != 0 {
		t.Fatal("independent visual removal failed")
	}
}

func TestOverlayPlacedOrderPrePONRFailureIncludesNewLayer(t *testing.T) {
	showSecond := NewState(false)
	hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
		return Column(
			Overlay(OverlaySpec{Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(30).Height(20).Build())
			}}),
			When(showSecond.Get(cx), Overlay(OverlaySpec{Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(30).Height(20).Build())
			}})),
		)
	}))
	pipe := hc.win.pipeline
	oldLayer := pipe.tree.overlayPlacedOrder[0]
	showSecond.Set(true)
	pipe.beforePublishStepHook = func(step int) {
		if step == 2 {
			panic("core pre 2b pre-PONR failure")
		}
	}
	layerPanickingFrame(t, hc, func() { hc.Frame() })
	pipe.beforePublishStepHook = nil
	newLayer := NodeID(0)
	for _, id := range pipe.tree.overlayPlacedOrder {
		if id != oldLayer {
			newLayer = id
		}
	}
	wantLayers := []NodeID{oldLayer, newLayer}
	if newLayer == 0 || !slices.Equal(pipe.tree.overlayPlacedOrder, wantLayers) || !slices.Equal(pipe.handleIndex.layers, wantLayers) {
		t.Fatalf("pre-PONR unwind placed=%v layers=%v, want %v", pipe.tree.overlayPlacedOrder, pipe.handleIndex.layers, wantLayers)
	}
	if err := validateOverlayPlacedOrder(pipe.tree); err != nil {
		t.Fatalf("pre-PONR placed order invariant: %v", err)
	}
	hc.Frame()
	if len(pipe.tree.overlays) != 2 || !slices.Equal(pipe.tree.overlayPlacedOrder, wantLayers) || !slices.Equal(pipe.handleIndex.layers, wantLayers) {
		t.Fatalf("recovery visual=%v placed=%v layers=%v, want %v", pipe.tree.overlays, pipe.tree.overlayPlacedOrder, pipe.handleIndex.layers, wantLayers)
	}
	if err := validateOverlayPlacedOrder(pipe.tree); err != nil {
		t.Fatalf("recovery placed order invariant: %v", err)
	}
}

func TestOverlayTopFocusLossFollowsExistingModalClosureRule(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		t.Run(map[bool]string{false: "closure excludes modal", true: "closure contains modal"}[embedded], func(t *testing.T) {
			showTop := NewState(true)
			modalRef, topRef := NewRef(), NewRef()
			hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
				_ = showTop.Get(cx)
				modal := Overlay(OverlaySpec{Modal: true, FocusOnOpen: true, Content: func(*Cx) Element {
					if embedded {
						return Column(
							Div().Ref(modalRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build()),
							When(showTop.Get(cx), Overlay(OverlaySpec{Layer: OverlayLayerTop, FocusOnOpen: true, Content: func(*Cx) Element {
								return Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
							}})),
						)
					}
					return Div().Ref(modalRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
				}})
				if embedded {
					return modal
				}
				return Column(
					modal,
					When(showTop.Get(cx), Overlay(OverlaySpec{Layer: OverlayLayerTop, FocusOnOpen: true, Content: func(*Cx) Element {
						return Div().Ref(topRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())
					}})),
				)
			}))
			if hc.win.focus.nodeID != topRef.NodeID() {
				t.Fatalf("initial focus = %d, want top %d", hc.win.focus.nodeID, topRef.NodeID())
			}
			showTop.Set(false)
			hc.Frame()
			want := NodeID(0)
			if embedded {
				want = modalRef.NodeID()
			}
			if hc.win.focus.nodeID != want {
				t.Fatalf("focus after top close = %d, want %d", hc.win.focus.nodeID, want)
			}
		})
	}
}
