package core

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestSemanticActionEligibilityD4469AndPlatformDowngrade(t *testing.T) {
	t.Parallel()

	var log []string
	toggleRoles := []struct {
		id   string
		role SemanticRole
	}{
		{"ro-cb", RoleCheckbox},
		{"ro-sw", RoleSwitch},
		{"ro-rad", RoleRadio},
		{"ro-micb", RoleMenuItemCheckbox},
		{"ro-mir", RoleMenuItemRadio},
	}

	expandedState := NewState(false)
	triggerExpanded := NewState(false)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  400,
		Height: 300,
		Root: Func(func(cx *Cx) Element {
			expVal := expandedState.Get(cx)
			trigExp := triggerExpanded.Get(cx)
			children := []Element{
				// 1. Disabled node blocks all 9 actions including focus and context_menu.
				WithSemantics(NewSemantics().
					Role(RoleSlider).
					Expanded(false).
					OnActivate(func(*Cx) { log = append(log, "dis-act") }).
					OnSetValue(func(*Cx, string) bool { log = append(log, "dis-set"); return true }).
					OnIncrement(func(*Cx) { log = append(log, "dis-inc") }).
					OnDecrement(func(*Cx) { log = append(log, "dis-dec") }).
					OnExpand(func(*Cx, bool) { log = append(log, "dis-exp") }).
					Build(),
					OnContextMenu(func(*Cx, ContextMenuEvent) bool { log = append(log, "dis-cm"); return true },
						Div().ID("dis").Disabled(true).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					),
				),
				// 2. ReadOnly positive control: ordinary RoleButton + ReadOnly + OnActivate MUST allow activate, focus, context_menu, expand, collapse,
				//    while blocking set_value, increment, decrement.
				WithSemantics(NewSemantics().
					Role(RoleButton).
					ReadOnly(true).
					Expanded(expVal).
					OnActivate(func(*Cx) { log = append(log, "ro-btn-act") }).
					OnSetValue(func(*Cx, string) bool { log = append(log, "ro-btn-set"); return true }).
					OnIncrement(func(*Cx) { log = append(log, "ro-btn-inc") }).
					OnDecrement(func(*Cx) { log = append(log, "ro-btn-dec") }).
					OnExpand(func(*Cx, bool) { log = append(log, "ro-btn-exp") }).
					Build(),
					OnContextMenu(func(*Cx, ContextMenuEvent) bool { log = append(log, "ro-btn-cm"); return true },
						Div().ID("ro-btn").Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					),
				),
				// 3. Busy node blocks activate/toggle/set_value/inc/dec/expand/collapse on SELF, allows focus & context_menu on SELF,
				//    and NEVER inherits to descendants.
				WithSemantics(NewSemantics().
					Role(RoleButton).
					Busy(true).
					Expanded(false).
					OnActivate(func(*Cx) { log = append(log, "busy-act") }).
					OnSetValue(func(*Cx, string) bool { log = append(log, "busy-set"); return true }).
					OnIncrement(func(*Cx) { log = append(log, "busy-inc") }).
					OnDecrement(func(*Cx) { log = append(log, "busy-dec") }).
					OnExpand(func(*Cx, bool) { log = append(log, "busy-exp") }).
					Build(),
					OnContextMenu(func(*Cx, ContextMenuEvent) bool { log = append(log, "busy-cm"); return true },
						Div().ID("busy-self").Focusable(true).Style(NewStyle().Width(80).Height(40).Build()).Children(
							WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { log = append(log, "busy-child-act") }).Build(),
								Div().ID("busy-child").Style(NewStyle().Width(30).Height(20).Build()),
							),
						),
					),
				),
				// 4. Overlay trigger button: Expanded without OnExpand falls back to activate path (ADR-004:57-58).
				WithSemantics(NewSemantics().Role(RoleButton).Expanded(trigExp).HasPopup(PopupMenu).Build(),
					Div().ID("popup-trig").OnClick(func(*Cx) {
						log = append(log, "trig-click")
						triggerExpanded.Set(!triggerExpanded.Get(nil))
					}).Style(NewStyle().Width(40).Height(20).Build()),
				),
				// 5. Normal toggle checkbox & full slider actions (OnActivate takes precedence over OnClick).
				WithSemantics(NewSemantics().Role(RoleCheckbox).OnActivate(func(*Cx) { log = append(log, "cb-onact") }).Build(),
					Div().ID("live-cb").OnClick(func(*Cx) { log = append(log, "cb-onclick-should-not-run") }),
				),
				WithSemantics(NewSemantics().
					Role(RoleSlider).
					OnSetValue(func(_ *Cx, v string) bool { log = append(log, "set:"+v); return true }).
					OnIncrement(func(*Cx) { log = append(log, "inc") }).
					OnDecrement(func(*Cx) { log = append(log, "dec") }).
					Build(),
					Div().ID("slider"),
				),
			}
			for _, tr := range toggleRoles {
				id := tr.id
				children = append(children, WithSemantics(
					NewSemantics().Role(tr.role).ReadOnly(true).OnActivate(func(*Cx) { log = append(log, id+"-ran") }).Build(),
					Div().ID(id),
				))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()

	axRoot := hc.win.pipeline.tree.ensureAXExported()
	st := hc.win.pipeline.tree.sem.tree

	// 1. Disabled blocks all 9 actions in SemNode, AXNode, and dispatch.
	disSem, _ := st.Find("dis")
	if disSem.ActionCount() != 0 {
		t.Fatalf("disabled node must expose 0 actions, got %d", disSem.ActionCount())
	}
	for _, op := range []string{"activate", "press", "toggle", "focus", "set_value", "increment", "decrement", "expand", "collapse", "context_menu"} {
		if hc.win.performSemanticAction("dis", op, "1") {
			t.Fatalf("disabled node accepted %q", op)
		}
	}

	// 2. ReadOnly ordinary RoleButton allows activate, focus, context_menu, expand, collapse and blocks set_value/inc/dec.
	roBtnSem, _ := st.Find("ro-btn")
	if !roBtnSem.HasAction("activate") || !roBtnSem.HasAction("focus") || !roBtnSem.HasAction("context_menu") ||
		!roBtnSem.HasAction("expand") || !roBtnSem.HasAction("collapse") ||
		roBtnSem.HasAction("set_value") || roBtnSem.HasAction("increment") || roBtnSem.HasAction("decrement") {
		t.Fatalf("ro-btn actions mismatch: count=%d", roBtnSem.ActionCount())
	}
	// Verify AXNode downgrade: "press" present, "context_menu" omitted.
	for _, ch := range axRoot.Children {
		if ch.ID == "ro-btn" {
			if !slices.Contains(ch.Actions, "press") || slices.Contains(ch.Actions, "context_menu") || slices.Contains(ch.Actions, "set_value") {
				t.Fatalf("ro-btn AXNode actions downgrade mismatch: %v", ch.Actions)
			}
		}
	}
	if !hc.win.performSemanticAction("ro-btn", "activate", "") ||
		!hc.win.performSemanticAction("ro-btn", "press", "") ||
		!hc.win.performSemanticAction("ro-btn", "context_menu", "") ||
		!hc.win.performSemanticAction("ro-btn", "expand", "") ||
		!hc.win.performSemanticAction("ro-btn", "collapse", "") || // already collapsed -> idempotent true without callback
		!hc.win.performSemanticAction("ro-btn", "focus", "") {
		t.Fatal("ro-btn allowed actions failed")
	}
	if hc.win.performSemanticAction("ro-btn", "set_value", "x") ||
		hc.win.performSemanticAction("ro-btn", "increment", "") ||
		hc.win.performSemanticAction("ro-btn", "decrement", "") {
		t.Fatal("ro-btn must block set_value/increment/decrement")
	}
	if !slices.Equal(log, []string{"ro-btn-act", "ro-btn-act", "ro-btn-cm", "ro-btn-exp"}) {
		t.Fatalf("ro-btn log = %v, want [ro-btn-act ro-btn-act ro-btn-cm ro-btn-exp]", log)
	}
	log = nil

	// 3. ReadOnly toggle roles must reject toggle, activate, and press (zero activate bypass).
	for _, tr := range toggleRoles {
		sn, _ := st.Find(tr.id)
		if sn.HasAction("toggle") || sn.HasAction("activate") {
			t.Fatalf("readOnly toggle role %s exposed toggle/activate", tr.id)
		}
		for _, op := range []string{"toggle", "activate", "press"} {
			if hc.win.performSemanticAction(tr.id, op, "") {
				t.Fatalf("readOnly toggle role %s accepted %q", tr.id, op)
			}
		}
	}

	// 4. Busy node self blocks mutating ops, allows focus & context_menu, and never inherits to child.
	busySem, _ := st.Find("busy-self")
	if !busySem.HasAction("focus") || !busySem.HasAction("context_menu") ||
		busySem.HasAction("activate") || busySem.HasAction("set_value") || busySem.HasAction("expand") {
		t.Fatalf("busy-self actions mismatch")
	}
	if hc.win.performSemanticAction("busy-self", "activate", "") ||
		hc.win.performSemanticAction("busy-self", "set_value", "x") ||
		hc.win.performSemanticAction("busy-self", "increment", "") ||
		hc.win.performSemanticAction("busy-self", "decrement", "") ||
		hc.win.performSemanticAction("busy-self", "expand", "") {
		t.Fatal("busy-self must reject mutating/activating actions")
	}
	if !hc.win.performSemanticAction("busy-self", "focus", "") ||
		!hc.win.performSemanticAction("busy-self", "context_menu", "") ||
		!hc.win.performSemanticAction("busy-child", "activate", "") {
		t.Fatal("busy-self focus/context_menu or non-inherited busy-child activate failed")
	}
	if !slices.Equal(log, []string{"busy-cm", "busy-child-act"}) {
		t.Fatalf("busy log = %v, want [busy-cm busy-child-act]", log)
	}
	log = nil

	// 5. Overlay trigger button without OnExpand supports expand/collapse via activate fallback + idempotency.
	if !hc.win.performSemanticAction("popup-trig", "collapse", "") || len(log) != 0 {
		t.Fatalf("already-collapsed trigger must be idempotent no-op: log=%v", log)
	}
	if !hc.win.performSemanticAction("popup-trig", "expand", "") || !slices.Equal(log, []string{"trig-click"}) {
		t.Fatalf("trigger expand fallback failed: log=%v", log)
	}
	hc.Settle()
	log = nil
	if !hc.win.performSemanticAction("popup-trig", "expand", "") || len(log) != 0 {
		t.Fatalf("already-expanded trigger must be idempotent no-op: log=%v", log)
	}
	if !hc.win.performSemanticAction("popup-trig", "collapse", "") || !slices.Equal(log, []string{"trig-click"}) {
		t.Fatalf("trigger collapse fallback failed: log=%v", log)
	}
	log = nil

	// 6. Toggle checkbox only accepts toggle (not activate), OnActivate beats OnClick; slider set_value/inc/dec.
	if hc.win.performSemanticAction("live-cb", "activate", "") {
		t.Fatal("toggle role must not accept activate")
	}
	if !hc.win.performSemanticAction("live-cb", "toggle", "") ||
		!hc.win.performSemanticAction("slider", "set_value", "42") ||
		!hc.win.performSemanticAction("slider", "increment", "") ||
		!hc.win.performSemanticAction("slider", "decrement", "") {
		t.Fatal("live-cb / slider actions failed")
	}
	if !slices.Equal(log, []string{"cb-onact", "set:42", "inc", "dec"}) {
		t.Fatalf("log = %v, want [cb-onact set:42 inc dec]", log)
	}
	if hc.win.performSemanticAction("slider", "unknown_op", "") {
		t.Fatal("unknown op must return false")
	}
}

func TestSemanticActionOverlayGating(t *testing.T) {
	t.Parallel()

	t.Run("non_modal_floating_panel_and_passthrough_outside_dismiss", func(t *testing.T) {
		t.Parallel()
		ptDismissed := false
		mainClicked := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { mainClicked++ }).Build(),
					Div().ID("main-btn").Style(NewStyle().Width(80).Height(30).Build()),
				),
				// Non-modal persistent floating panel (!modal && !dismissOnOutsideClick && !passThrough).
				Overlay(OverlaySpec{
					Position: &Point{X: 200, Y: 10},
					Content: func(*Cx) Element {
						return Div().ID("float-panel").Style(NewStyle().Width(80).Height(30).Build())
					},
				}),
				// PassThrough overlay with DismissOnOutsideClick MUST still be dismissed (not skipped).
				Overlay(OverlaySpec{
					Position:              &Point{X: 200, Y: 60},
					PassThrough:           true,
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { ptDismissed = true },
					Content: func(*Cx) Element {
						return Div().ID("pt-panel").Style(NewStyle().Width(80).Height(30).Build())
					},
				}),
			),
		})
		defer hc.Close()

		if !hc.win.performSemanticAction("main-btn", "activate", "") {
			t.Fatal("non-modal persistent panel must not block main-btn")
		}
		if mainClicked != 1 {
			t.Fatalf("mainClicked = %d, want 1", mainClicked)
		}
		if !ptDismissed {
			t.Fatal("PassThrough overlay with DismissOnOutsideClick must be dismissed")
		}
	})

	t.Run("multi_layer_ownership_consume_and_trigger_suppress", func(t *testing.T) {
		t.Parallel()
		ancOpen := NewState(true)
		ov1Open := NewState(true)
		ov2Open := NewState(true)
		ov3Open := NewState(true)
		consumeOpen := NewState(false)
		trigOvOpen := NewState(false)

		ancRef := NewRef()
		trigRef := NewRef()
		var events []string

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var ovs []Element
				if ov1Open.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-ov1"); ov1Open.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("ov1-body") },
					}))
				}
				if ancOpen.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 80, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-anc"); ancOpen.Set(false) },
						Content: func(*Cx) Element {
							return Div().ID("anc-body").Ref(ancRef).Style(NewStyle().Width(60).Height(30).Build())
						},
					}))
				}
				if ov2Open.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						AnchorRef:             ancRef,
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-ov2"); ov2Open.Set(false) },
						Content: func(*Cx) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { events = append(events, "ov2-act") }).Build(),
								Div().ID("ov2-btn").Style(NewStyle().Width(60).Height(30).Build()),
							)
						},
					}))
				}
				if ov3Open.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 200, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-ov3"); ov3Open.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("ov3-body") },
					}))
				}
				if consumeOpen.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 250, Y: 10},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-consume"); consumeOpen.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("consume-body") },
					}))
				}
				if trigOvOpen.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 250, Y: 60},
						DismissOnOutsideClick: true,
						TriggerRef:            trigRef,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-trig-ov"); trigOvOpen.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("trig-ov-body") },
					}))
				}
				return Column(
					WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).
						OnActivate(func(*Cx) { events = append(events, "trig-act") }).
						OnExpand(func(*Cx, bool) { events = append(events, "trig-exp") }).
						Build(),
						OnContextMenu(func(*Cx, ContextMenuEvent) bool { events = append(events, "trig-cm"); return true },
							Div().ID("trig-btn").Ref(trigRef).Focusable(true).Style(NewStyle().Width(60).Height(30).Build()),
						),
					),
					Fragment(ovs...),
				)
			}),
		})
		defer hc.Close()

		// 1. Target in Ov2 (anchored to Anc): dismisses Ov3 and unrelated lower Ov1, preserves Ov2 and Anc.
		if !hc.win.performSemanticAction("ov2-btn", "activate", "") {
			t.Fatal("ov2-btn activate failed")
		}
		hc.Settle()
		if !ov2Open.Get(nil) || !ancOpen.Get(nil) {
			t.Fatal("ov2 and its owner ancestor must stay open")
		}
		if ov3Open.Get(nil) || ov1Open.Get(nil) {
			t.Fatal("independent ov3 and ov1 must be dismissed")
		}
		if !slices.Contains(events, "ov2-act") {
			t.Fatalf("missing ov2-act in %v", events)
		}

		// Close anc/ov2 before testing consumeOutsideClick and suppressTrigger cleanly.
		ov2Open.Set(false)
		ancOpen.Set(false)
		hc.Settle()

		// 2. ConsumeOutsideClick swallows activate, but context_menu is exempt (overlay_interact.go:306).
		events = nil
		consumeOpen.Set(true)
		hc.Settle()
		if hc.win.performSemanticAction("trig-btn", "activate", "") {
			t.Fatal("ConsumeOutsideClick must swallow activate")
		}
		if !slices.Equal(events, []string{"dismiss-consume"}) {
			t.Fatalf("consume activate events = %v", events)
		}
		hc.Settle()

		events = nil
		consumeOpen.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("trig-btn", "context_menu", "") {
			t.Fatal("context_menu must bypass ConsumeOutsideClick")
		}
		if !slices.Equal(events, []string{"dismiss-consume", "trig-cm"}) {
			t.Fatalf("consume context_menu events = %v", events)
		}
		hc.Settle()

		// 3. DE-1: self-trigger dismiss completes activate (returns true without re-triggering trig-act),
		//    desynced expand self-heals by dismissing and returns false, and focus/context_menu still proceed.
		events = nil
		trigOvOpen.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("trig-btn", "activate", "") {
			t.Fatal("DE-1: activate dismissing self trigger overlay must complete and return true")
		}
		if !slices.Equal(events, []string{"dismiss-trig-ov"}) {
			t.Fatalf("DE-1 self-trigger activate events = %v, want [dismiss-trig-ov]", events)
		}
		hc.Settle()
		events = nil
		trigOvOpen.Set(true)
		hc.Settle()
		if hc.win.performSemanticAction("trig-btn", "expand", "") {
			t.Fatal("DE-1: desynced expand (Expanded=false while self overlay open) must dismiss and return false")
		}
		if !slices.Equal(events, []string{"dismiss-trig-ov"}) {
			t.Fatalf("DE-1 desynced expand events = %v, want [dismiss-trig-ov]", events)
		}
		hc.Settle()
		events = nil
		trigOvOpen.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("trig-btn", "focus", "") {
			t.Fatal("self-trigger overlay without ConsumeOutsideClick must allow focus")
		}
		hc.Settle()
		events = nil
		trigOvOpen.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("trig-btn", "context_menu", "") {
			t.Fatal("self-trigger overlay must allow context_menu")
		}
		if !slices.Equal(events, []string{"dismiss-trig-ov", "trig-cm"}) {
			t.Fatalf("self-trigger context_menu events = %v", events)
		}
	})
}

func TestSemanticActionDE1TriStateGateMatrix(t *testing.T) {
	t.Parallel()

	t.Run("T1_to_T5_T11_T12_trigger_without_OnExpand", func(t *testing.T) {
		t.Parallel()
		expanded := NewState(true)
		selfOpen := NewState(true)
		selfConsume := NewState(false)
		selfDismissOutside := NewState(true)
		trigRef := NewRef()
		var events []string

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  360,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if selfOpen.Get(cx) {
					spec := OverlaySpec{
						Position:              &Point{X: 120, Y: 20},
						TriggerRef:            trigRef,
						DismissOnOutsideClick: selfDismissOutside.Get(cx),
						ConsumeOutsideClick:   selfConsume.Get(cx),
						Content:               func(*Cx) Element { return Div().ID("self-menu") },
					}
					if spec.DismissOnOutsideClick {
						spec.OnDismiss = func(*Cx) {
							events = append(events, "dismiss-self")
							selfOpen.Set(false)
							expanded.Set(false)
						}
					}
					ov = Overlay(spec)
				}
				return Column(
					WithSemantics(NewSemantics().Role(RoleButton).Expanded(expanded.Get(cx)).HasPopup(PopupMenu).Build(),
						Div().ID("menu-btn").Ref(trigRef).OnClick(func(*Cx) {
							events = append(events, "click-fallback")
							next := !selfOpen.Get(nil)
							selfOpen.Set(next)
							expanded.Set(next)
						}).Style(NewStyle().Width(80).Height(28).Build()),
					),
					ov,
				)
			}),
		})
		defer hc.Close()

		// T1: idempotent expand on Expanded(true) returns true with zero side effects (overlay stays open).
		if !hc.win.performSemanticAction("menu-btn", "expand", "") {
			t.Fatal("T1: idempotent expand must return true")
		}
		if len(events) != 0 || !selfOpen.Get(nil) {
			t.Fatalf("T1: idempotent expand caused side effects: events=%v open=%v", events, selfOpen.Get(nil))
		}

		// T2: collapse with ConsumeOutsideClick=false dismisses self overlay, returns true, skips fallback activate.
		if !hc.win.performSemanticAction("menu-btn", "collapse", "") || !slices.Equal(events, []string{"dismiss-self"}) {
			t.Fatalf("T2: collapse failed: events=%v", events)
		}
		hc.Settle()

		// T3: collapse with ConsumeOutsideClick=true completes and is NOT bitten by self ConsumeOutsideClick.
		events = nil
		selfConsume.Set(true)
		selfOpen.Set(true)
		expanded.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("menu-btn", "collapse", "") || !slices.Equal(events, []string{"dismiss-self"}) {
			t.Fatalf("T3: collapse with self ConsumeOutsideClick=true failed: events=%v", events)
		}
		hc.Settle()

		// T4: activate with ConsumeOutsideClick=false dismisses self overlay, returns true, skips fallback click.
		events = nil
		selfConsume.Set(false)
		selfOpen.Set(true)
		expanded.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("menu-btn", "activate", "") || !slices.Equal(events, []string{"dismiss-self"}) {
			t.Fatalf("T4: activate failed: events=%v", events)
		}
		hc.Settle()

		// T5: activate with ConsumeOutsideClick=true completes and returns true without fallback click.
		events = nil
		selfConsume.Set(true)
		selfOpen.Set(true)
		expanded.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("menu-btn", "activate", "") || !slices.Equal(events, []string{"dismiss-self"}) {
			t.Fatalf("T5: activate with self ConsumeOutsideClick=true failed: events=%v", events)
		}
		hc.Settle()

		// T11: DismissOnOutsideClick=false falls through to fallback activate and returns true.
		events = nil
		selfConsume.Set(false)
		selfDismissOutside.Set(false)
		selfOpen.Set(true)
		expanded.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("menu-btn", "collapse", "") || !slices.Equal(events, []string{"click-fallback"}) {
			t.Fatalf("T11: DismissOnOutsideClick=false collapse failed: events=%v", events)
		}
		hc.Settle()

		// T12: desynced state (Expanded=false while self DismissOnOutsideClick overlay is actually open).
		events = nil
		selfDismissOutside.Set(true)
		selfOpen.Set(true)
		expanded.Set(false)
		hc.Settle()
		// Desynced collapse hits idempotency first -> true with zero side effects.
		if !hc.win.performSemanticAction("menu-btn", "collapse", "") || len(events) != 0 || !selfOpen.Get(nil) {
			t.Fatalf("T12a: desynced collapse must be idempotent no-op: events=%v open=%v", events, selfOpen.Get(nil))
		}
		// Desynced expand dismisses self overlay to self-heal and returns false (no double-toggle flicker).
		if hc.win.performSemanticAction("menu-btn", "expand", "") || !slices.Equal(events, []string{"dismiss-self"}) {
			t.Fatalf("T12b: desynced expand failed: events=%v", events)
		}
		hc.Settle()
	})

	t.Run("T6_to_T10_explicit_OnExpand_and_unrelated_overlays", func(t *testing.T) {
		t.Parallel()
		expanded := NewState(true)
		selfOpen := NewState(true)
		otherOpen := NewState(false)
		otherConsume := NewState(false)
		trigRef := NewRef()
		var events []string

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  360,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				var ovs []Element
				if selfOpen.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 120, Y: 20},
						TriggerRef:            trigRef,
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   true,
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-self"); selfOpen.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("self-ov") },
					}))
				}
				if otherOpen.Get(cx) {
					ovs = append(ovs, Overlay(OverlaySpec{
						Position:              &Point{X: 220, Y: 20},
						DismissOnOutsideClick: true,
						ConsumeOutsideClick:   otherConsume.Get(cx),
						OnDismiss:             func(*Cx) { events = append(events, "dismiss-other"); otherOpen.Set(false) },
						Content:               func(*Cx) Element { return Div().ID("other-ov") },
					}))
				}
				return Column(
					WithSemantics(NewSemantics().Role(RoleButton).Expanded(expanded.Get(cx)).
						OnExpand(func(_ *Cx, open bool) {
							if open {
								events = append(events, "onexpand-true")
							} else {
								events = append(events, "onexpand-false")
							}
							expanded.Set(open)
							selfOpen.Set(open)
						}).Build(),
						Div().ID("exp-trig").Ref(trigRef).Style(NewStyle().Width(80).Height(28).Build()),
					),
					Fragment(ovs...),
				)
			}),
		})
		defer hc.Close()

		// T6: explicit OnExpand collapse skips self outside-dismiss; OnExpand(cx, false) owns execution exclusively.
		if !hc.win.performSemanticAction("exp-trig", "collapse", "") || !slices.Equal(events, []string{"onexpand-false"}) {
			t.Fatalf("T6: explicit OnExpand collapse failed: events=%v", events)
		}
		hc.Settle()

		// T7: explicit OnExpand collapse with unrelated non-consuming overlay dismisses unrelated overlay then runs OnExpand.
		events = nil
		expanded.Set(true)
		selfOpen.Set(true)
		otherOpen.Set(true)
		otherConsume.Set(false)
		hc.Settle()
		if !hc.win.performSemanticAction("exp-trig", "collapse", "") || !slices.Equal(events, []string{"dismiss-other", "onexpand-false"}) {
			t.Fatalf("T7: explicit OnExpand + unrelated pass-through failed: events=%v", events)
		}
		hc.Settle()

		// T8: explicit OnExpand collapse with unrelated ConsumeOutsideClick=true overlay dismisses unrelated and returns false (OnExpand skipped, self skipped).
		events = nil
		expanded.Set(true)
		selfOpen.Set(true)
		otherOpen.Set(true)
		otherConsume.Set(true)
		hc.Settle()
		if hc.win.performSemanticAction("exp-trig", "collapse", "") || !slices.Equal(events, []string{"dismiss-other"}) || !selfOpen.Get(nil) {
			t.Fatalf("T8: explicit OnExpand + unrelated consuming failed: events=%v selfOpen=%v", events, selfOpen.Get(nil))
		}
		hc.Settle()

		// T9: unrelated ConsumeOutsideClick=true overlay open + idempotent expand -> returns true without touching unrelated overlay.
		events = nil
		selfOpen.Set(false)
		expanded.Set(true)
		otherOpen.Set(true)
		otherConsume.Set(true)
		hc.Settle()
		if !hc.win.performSemanticAction("exp-trig", "expand", "") || len(events) != 0 || !otherOpen.Get(nil) {
			t.Fatalf("T9: idempotent expand must not dismiss unrelated consuming overlay: events=%v otherOpen=%v", events, otherOpen.Get(nil))
		}

		// T10: unrelated ConsumeOutsideClick=true overlay open (no self overlay) + non-idempotent collapse -> dismisses unrelated and returns false.
		if hc.win.performSemanticAction("exp-trig", "collapse", "") || !slices.Equal(events, []string{"dismiss-other"}) {
			t.Fatalf("T10: non-idempotent collapse under unrelated consuming overlay failed: events=%v", events)
		}
		hc.Settle()
	})

	t.Run("T13_to_T15_modal_priority_nested_ownership_and_dismiss_close", func(t *testing.T) {
		t.Parallel()
		modalAnchorRef := NewRef()
		showModal := NewState(true)
		subClicked := 0
		nonModalDismissed := false
		modalDismissed := false
		modalSibDismissed := false
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var modalEl, sibPopEl, subEl Element
				if showModal.Get(cx) {
					modalEl = Overlay(OverlaySpec{
						Modal:                 true,
						Scrim:                 true,
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { modalDismissed = true },
						Content: func(*Cx) Element {
							return Div().ID("modal-body").Ref(modalAnchorRef).Style(NewStyle().Width(100).Height(60).Build())
						},
					})
					// Sibling dismissible non-modal overlay owned by modal (same modal domain -> dismissed when modal-sub-btn runs).
					sibPopEl = Overlay(OverlaySpec{
						AnchorRef:             modalAnchorRef,
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { modalSibDismissed = true },
						Content: func(*Cx) Element {
							return Div().ID("modal-sib-pop").Style(NewStyle().Width(60).Height(24).Build())
						},
					})
					// Non-modal child overlay anchored inside the modal overlay (owned by modal via ownerModalID / walkOverlayAncestors).
					subEl = Overlay(OverlaySpec{
						AnchorRef: modalAnchorRef,
						Content: func(*Cx) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { subClicked++ }).Build(),
								Div().ID("modal-sub-btn").Style(NewStyle().Width(60).Height(24).Build()),
							)
						},
					})
				}
				return Column(
					WithSemantics(NewSemantics().Role(RoleButton).Expanded(true).OnExpand(func(*Cx, bool) {}).Build(),
						Div().ID("main-exp").Style(NewStyle().Width(60).Height(24).Build()),
					),
					// Main-tree non-modal dismissible overlay blocked under the active modal: must NOT be touched while modal is open.
					Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 100},
						DismissOnOutsideClick: true,
						OnDismiss:             func(*Cx) { nonModalDismissed = true },
						Content:               func(*Cx) Element { return Div().ID("non-modal").Style(NewStyle().Width(40).Height(20).Build()) },
					}),
					modalEl,
					sibPopEl,
					subEl,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// T13: modal barrier has strict priority over idempotency, clears exported actions on blocked main-tree nodes,
		// and returns false with zero side effects on underlying overlays.
		sem, _ := hc.SemanticTree().(*SemanticTree)
		if sn, ok := sem.Find("main-exp"); !ok || sn.ActionCount() != 0 {
			t.Fatalf("T13: blocked main-exp must export 0 actions while modal is active, got ok=%v count=%d", ok, sn.ActionCount())
		}
		if hc.win.performSemanticAction("main-exp", "expand", "") {
			t.Fatal("T13: modal overlay must block even idempotent expand on main tree")
		}
		if nonModalDismissed || modalDismissed || modalSibDismissed {
			t.Fatalf("T13: modal barrier must be zero-side-effect: nonModal=%v modal=%v modalSib=%v",
				nonModalDismissed, modalDismissed, modalSibDismissed)
		}

		// T14: non-modal child overlay owned by modal overlay is NOT blocked by its modal ancestor;
		// activating it dismisses sibling non-modal overlay in the same modal domain while keeping both the owning modal
		// and modal-blocked underlying main-tree overlays untouched.
		if !hc.win.performSemanticAction("modal-sub-btn", "activate", "") || subClicked != 1 {
			t.Fatalf("T14: child overlay inside modal was falsely blocked: subClicked=%d", subClicked)
		}
		if modalDismissed {
			t.Fatal("T14: activating owned child overlay must NOT dismiss its owning modal")
		}
		if nonModalDismissed {
			t.Fatal("T14: modal-blocked underlying non-modal overlay must NOT be dismissed while modal is active")
		}
		if !modalSibDismissed {
			t.Fatal("T14: sibling dismissible overlay in the same modal domain must be dismissed")
		}

		// Closing modal invalidates main-tree semantic cache and restores exported actions with Oracle parity.
		showModal.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		sem, _ = hc.SemanticTree().(*SemanticTree)
		if sn, ok := sem.Find("main-exp"); !ok || sn.ActionCount() == 0 {
			t.Fatalf("T14: closing modal must restore main-exp semantic actions, got ok=%v count=%d", ok, sn.ActionCount())
		}

		// T15: OnDismiss closing the window revokes dispatch cleanly and returns false.
		var hcClose *headlessCore
		btnRan := false
		hcClose = newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { btnRan = true }).Build(),
					Div().ID("target-after-close"),
				),
				Overlay(OverlaySpec{
					Position:              &Point{X: 100, Y: 10},
					DismissOnOutsideClick: true,
					OnDismiss:             func(*Cx) { hcClose.Close() },
					Content:               func(*Cx) Element { return Div().ID("closing-ov") },
				}),
			),
		})
		defer hcClose.Close()
		if hcClose.win.performSemanticAction("target-after-close", "activate", "") || btnRan {
			t.Fatalf("T15: OnDismiss closing window must revoke dispatch and return false: btnRan=%v", btnRan)
		}
	})
}

func TestSemanticActionFIFOAndIdentityPreservation(t *testing.T) {
	t.Parallel()

	t.Run("queue_fifo_and_pushFront_on_postEvents", func(t *testing.T) {
		t.Parallel()
		var order []string
		openOv := NewState(false)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if openOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 80},
						OnPlaced: func(*Cx, PlacedOverlay) {
							order = append(order, "post-placed")
						},
						Content: func(*Cx) Element { return Div().ID("ov") },
					})
				}
				return Column(
					WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
						order = append(order, "sem1")
					}).Build(), OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
						if ev.Key == KeyName("a") {
							order = append(order, "key2")
							return true
						}
						return false
					}, Div().ID("btn1").Focusable(true).Style(NewStyle().Width(60).Height(30).Build()))),
					ov,
				)
			}),
		})
		defer hc.Close()

		// Focus btn1 so KeyName("a") routes to it.
		hc.Focus(uint64(hc.win.pipeline.tree.ids.semNodeByID["btn1"]))
		hc.Settle()

		// 1. Entry !canAcceptSyncInput enqueues at tail behind existing queued key input (FIFO).
		hc.win.pipeline.enqueuePostEvent(func() { order = append(order, "pre-post") })
		hc.win.sendKey(KeyEvent{Key: KeyName("a")})
		if hc.win.performSemanticAction("btn1", "activate", "") {
			t.Fatal("deferred performSemanticAction must return false")
		}
		hc.Settle()
		if !slices.Equal(order, []string{"pre-post", "key2", "sem1"}) {
			t.Fatalf("tail FIFO violated: %v, want [pre-post key2 sem1]", order)
		}

		// 2. dispatchSemanticSync encountering postEvents after prepareDiscreteInput uses pushFrontPendingInput
		//    to preserve [Sem1, Key2] order. Schedule an app post callback that enqueues a window postEvent
		//    during Sem1's prepareDiscreteInput drainAppWork() so hasPostEvents() is true on return.
		order = nil
		hc.win.pipeline.enqueuePostEvent(func() { order = append(order, "gate-post") })
		if hc.win.performSemanticAction("missing-while-deferred", "activate", "") {
			t.Fatal("deferred unknown ID must return false without enqueuing")
		}
		hc.Settle()

		order = nil
		hc.app.post(func() {
			hc.win.pipeline.enqueuePostEvent(func() {
				order = append(order, "post-during-flush")
			})
		})
		if hc.win.performSemanticAction("btn1", "activate", "") {
			t.Fatal("Sem1 deferred by postEvents in prepareDiscreteInput must return false")
		}
		// Queue Key2 behind Sem1 (which was pushed back to front); Sem1 must run BEFORE Key2.
		hc.win.sendKey(KeyEvent{Key: KeyName("a")})
		hc.Settle()
		if !slices.Equal(order, []string{"post-during-flush", "sem1", "key2"}) {
			t.Fatalf("pushFront FIFO violated for [Sem1, Key2]: %v", order)
		}
		// Keep openOv exercised for OnPlaced interaction as well.
		openOv.Set(true)
		hc.Settle()
		if hc.win.performSemanticAction("nonexistent-sync", "activate", "") {
			t.Fatal("sync unknown ID must return false")
		}
	})

	t.Run("three_state_target_identity_on_sync_and_deferred_remount", func(t *testing.T) {
		t.Parallel()
		gen := NewState(1)
		showNew := NewState(false)
		hitsA, hitsB, hitsNew := 0, 0, 0

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				g := gen.Get(cx)
				var btn Element
				if g == 1 {
					btn = Keyed("k1", WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { hitsA++ }).Build(),
						Div().ID("submit").Style(NewStyle().Width(60).Height(30).Build()),
					))
				} else {
					btn = Keyed("k2", WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { hitsB++ }).Build(),
						Div().ID("submit").Style(NewStyle().Width(60).Height(30).Build()),
					))
				}
				var late Element
				if showNew.Get(cx) {
					late = WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { hitsNew++ }).Build(),
						Div().ID("late-btn").Style(NewStyle().Width(60).Height(30).Build()),
					)
				}
				return Column(btn, late)
			}),
		})
		defer hc.Close()

		// 1. Sync action when ids.dirty == true reads committed sem.tree.byID, then prepareDiscreteInput
		//    remounts same ID "submit" from A -> B and state 2/3 rejects without overwriting targetID.
		hc.win.pipeline.tree.ids.dirty = true
		gen.Set(2) // pending state change, not yet settled; committed tree still has Node A for "submit"
		if hc.win.performSemanticAction("submit", "activate", "") {
			t.Fatal("sync action must reject remounted same-ID node during prepareDiscreteInput")
		}
		if hitsA != 0 || hitsB != 0 {
			t.Fatalf("remounted node must not fire: hitsA=%d hitsB=%d", hitsA, hitsB)
		}
		hc.Settle()

		// 2. Sync action for brand-new pending node ("late-btn" absent before flush, state 1) resolves & executes.
		showNew.Set(true)
		if !hc.win.performSemanticAction("late-btn", "activate", "") || hitsNew != 1 {
			t.Fatalf("state-1 pending node resolution failed: hitsNew=%d", hitsNew)
		}
		hc.Settle()

		// 3. Deferred action queued for B, then pre-drain postEvent remounts back to A -> rejected on drain.
		hc.win.pipeline.enqueuePostEvent(func() { gen.Set(1) })
		if hc.win.performSemanticAction("submit", "activate", "") {
			t.Fatal("expected deferred return false")
		}
		hc.Settle()
		if hitsA != 0 || hitsB != 0 {
			t.Fatalf("deferred action misrouted after same-ID remount: hitsA=%d hitsB=%d", hitsA, hitsB)
		}
	})

	t.Run("reentrancy_close_panic_and_inactive_window", func(t *testing.T) {
		t.Parallel()
		var seq []string
		panicNow := false
		closeNow := false
		var hc *headlessCore
		hc = newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Column(
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					seq = append(seq, "outer-begin")
					if hc.win.performSemanticAction("btn2", "activate", "") {
						t.Error("reentrant performSemanticAction must defer and return false")
					}
					seq = append(seq, "outer-end")
					if panicNow {
						panic("action-boom")
					}
					if closeNow {
						hc.Close()
					}
				}).Build(), Div().ID("btn1")),
				WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) {
					seq = append(seq, "inner-btn2")
				}).Build(), Div().ID("btn2")),
			),
		})
		defer hc.Close()

		// Reentrant performSemanticAction defers to queue tail and drains cleanly at safe exit.
		if !hc.win.performSemanticAction("btn1", "activate", "") {
			t.Fatal("outer btn1 activate failed")
		}
		if !slices.Equal(seq, []string{"outer-begin", "outer-end", "inner-btn2"}) {
			t.Fatalf("reentrant order = %v, want [outer-begin outer-end inner-btn2]", seq)
		}

		// Inactive / hidden window rejects performSemanticAction immediately.
		hc.SetWindowActive(false)
		if hc.win.performSemanticAction("btn2", "activate", "") {
			t.Fatal("inactive window must reject semantic action")
		}
		hc.SetWindowActive(true)
		hc.win.hide()
		if hc.win.performSemanticAction("btn2", "activate", "") {
			t.Fatal("hidden window must reject semantic action")
		}
		hc.win.show()

		// Callback panic unwinds cleanly without wedging dispatchDepth.
		seq = nil
		panicNow = true
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("expected action panic")
				}
			}()
			_ = hc.win.performSemanticAction("btn1", "activate", "")
		}()
		panicNow = false
		if hc.win.input.dispatchDepth != 0 {
			t.Fatalf("dispatchDepth wedged after panic: %d", hc.win.input.dispatchDepth)
		}
		hc.Settle()

		// Callback closing window discards queued reentrant actions safely.
		seq = nil
		closeNow = true
		_ = hc.win.performSemanticAction("btn1", "activate", "")
		if slices.Contains(seq, "inner-btn2") {
			t.Fatalf("closed window must not execute deferred btn2: %v", seq)
		}
	})
}

func TestSemanticActionAndCrossLineModalConvergence(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(80).Height(28).Build()

	t.Run("stacked_modals_actions_and_semantic_blocking", func(t *testing.T) {
		t.Parallel()
		showM2 := NewState(true)
		m1Clicks, m2Clicks := 0, 0
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var m2 Element
				if showM2.Get(cx) {
					m2 = Overlay(OverlaySpec{
						Modal:               true,
						Scrim:               true,
						ConsumeOutsideClick: true,
						Content: func(*Cx) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { m2Clicks++ }).Build(),
								Div().ID("m2-btn").Style(plain),
							)
						},
					})
				}
				return Column(
					Overlay(OverlaySpec{
						Modal:               true,
						Scrim:               true,
						ConsumeOutsideClick: true,
						Content: func(*Cx) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { m1Clicks++ }).Build(),
								Div().ID("m1-btn").Style(plain),
							)
						},
					}),
					m2,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// While M2 is topmost, M1 is blocked both in SemanticTree/AXTree export and performSemanticAction.
		sem, _ := hc.SemanticTree().(*SemanticTree)
		if m1, ok := sem.Find("m1-btn"); !ok || m1.ActionCount() != 0 {
			t.Fatalf("lower modal m1-btn must export 0 actions under M2, got ok=%v count=%d", ok, m1.ActionCount())
		}
		if m2, ok := sem.Find("m2-btn"); !ok || !m2.HasAction("activate") {
			t.Fatalf("top modal m2-btn must export activate, got ok=%v count=%d", ok, m2.ActionCount())
		}
		if hc.win.performSemanticAction("m1-btn", "activate", "") || m1Clicks != 0 {
			t.Fatalf("lower modal m1-btn must be blocked by M2: m1Clicks=%d", m1Clicks)
		}
		if !hc.win.performSemanticAction("m2-btn", "activate", "") || m2Clicks != 1 {
			t.Fatalf("top modal m2-btn must activate cleanly: m2Clicks=%d", m2Clicks)
		}

		// Dismissing M2 restores M1 exported actions and semantic activation with Oracle parity.
		showM2.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		sem, _ = hc.SemanticTree().(*SemanticTree)
		if m1, ok := sem.Find("m1-btn"); !ok || !m1.HasAction("activate") {
			t.Fatalf("M1 m1-btn must restore activate after M2 closes, got ok=%v count=%d", ok, m1.ActionCount())
		}
		if !hc.win.performSemanticAction("m1-btn", "activate", "") || m1Clicks != 1 {
			t.Fatalf("M1 m1-btn must activate after M2 closes: m1Clicks=%d", m1Clicks)
		}
	})

	t.Run("fault_modal_escape_close_semantic_activate_bypasses_attached_consume_popover", func(t *testing.T) {
		t.Parallel()
		fbAnchor := NewRef()
		popDismissed := false
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { panic("sem-fault-boom") },
							func(error, func()) Element {
								// Unfocusable fallback mounts shell-managed Close button AND anchors a ConsumeOutsideClick child popover.
								return Div().Ref(fbAnchor).Style(plain).ID("fault-fb-body")
							},
						)
					},
				}),
				Overlay(OverlaySpec{
					AnchorRef:             fbAnchor,
					DismissOnOutsideClick: true,
					ConsumeOutsideClick:   true,
					OnDismiss:             func(*Cx) { popDismissed = true },
					Content:               func(*Cx) Element { return Div().Style(plain).ID("fault-child-pop") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		if !hc.ModalActive() {
			t.Fatal("expected active Topology A fault modal")
		}
		tree := hc.win.pipeline.tree
		_, closeBtn := activeFaultEscapeCloseNode(tree)
		if closeBtn == nil {
			t.Fatal("expected shell-managed fault Close button")
		}
		// Verify shell-managed fault Close button is exported in SemanticTree with activate+focus actions.
		sem, _ := hc.SemanticTree().(*SemanticTree)
		var foundClose SemNode
		var findByNodeID func(sn SemNode)
		findByNodeID = func(sn SemNode) {
			if foundClose.Valid() || !sn.Valid() {
				return
			}
			if sn.NodeID() == closeBtn.id {
				foundClose = sn
				return
			}
			for i := range sn.ChildCount() {
				findByNodeID(sn.Child(i))
			}
		}
		findByNodeID(sem.Root())
		if !foundClose.Valid() || !foundClose.HasAction("activate") || !foundClose.HasAction("focus") {
			t.Fatalf("fault Close button must export activate+focus in SemanticTree, got valid=%v actions=%d",
				foundClose.Valid(), foundClose.ActionCount())
		}
		// Dispatch semantic activate targeting closeBtn: must hit resolveSemanticOverlayGate's escapeCloseBtn
		// fast-path, bypass attached ConsumeOutsideClick popover, and trigger fault modal escape!
		r := &hc.win.input
		r.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		epoch := r.nextActionEpoch()
		prevEpoch := r.pushActionEpoch(epoch)
		activated := hc.win.dispatchSemanticAction(closeBtn.id, semActActivate, "", epoch)
		r.popActionEpoch(prevEpoch)
		r.leaveInputDispatch()
		if !activated {
			t.Fatal("semantic activate on fault Close button must succeed")
		}
		if popDismissed {
			t.Fatal("escapeCloseBtn fast path must bypass attached popover outside-dismiss")
		}
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if hc.ModalActive() {
			t.Fatal("fault modal must dismiss to Forced after semantic Close activation")
		}
	})

	t.Run("cross_line_modal_blocks_editable_text_and_scroll_wheel", func(t *testing.T) {
		t.Parallel()
		showModal := NewState(false)
		bgEdit := NewTextFieldState("init")
		modalEdit := NewTextFieldState("m")
		bgScroll := NewScrollController()
		tall := NewStyle().Width(160).Height(400).Build()
		viewStyle := NewStyle().Width(180).Height(80).Build()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Func(func(cx *Cx) Element {
				var modalEl Element
				if showModal.Get(cx) {
					modalEl = Overlay(OverlaySpec{
						Modal:               true,
						Scrim:               true,
						ConsumeOutsideClick: true,
						FocusOnOpen:         true,
						Content: func(*Cx) Element {
							return EditableText(EditableTextSpec{State: modalEdit}).ID("modal-ed").Style(plain)
						},
					})
				}
				return Column(
					EditableText(EditableTextSpec{State: bgEdit}).ID("bg-ed").Style(plain),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: bgScroll,
						Child:      Div().Style(tall),
					}).ID("bg-scroll").Style(viewStyle),
					modalEl,
				)
			}),
		})
		assertNoVerifyErr(t, hc)

		// Focus background EditableText before modal opens.
		bgEdInfo, err := hc.Inspect("bg-ed")
		if err != nil {
			t.Fatal(err)
		}
		hc.Focus(bgEdInfo.NodeID)
		hc.Settle()
		hc.SendText("1")
		hc.Settle()
		if bgEdit.PeekText() != "init1" {
			t.Fatalf("expected bgEdit updated before modal, got %q", bgEdit.PeekText())
		}

		// Open modal: FocusOnOpen moves focus into modal-ed, bg-ed is blocked, and bg-scroll rejects wheel.
		showModal.Set(true)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		hc.SendText("2")
		hc.Settle()
		if bgEdit.PeekText() != "init1" || modalEdit.PeekText() != "m2" {
			t.Fatalf("modal must redirect text input: bg=%q modal=%q", bgEdit.PeekText(), modalEdit.PeekText())
		}
		scInfo, err := hc.Inspect("bg-scroll")
		if err != nil {
			t.Fatal(err)
		}
		hc.SendWheel(corebridge.WheelInput{
			PositionX: scInfo.Bounds.X + 10,
			PositionY: scInfo.Bounds.Y + 10,
			DeltaY:    60,
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if off := bgScroll.Offset(); off.Y != 0 {
			t.Fatalf("modal must block background ScrollView wheel, got offset=%+v", off)
		}

		// Close modal and verify background scroll resumes cleanly with Oracle parity.
		showModal.Set(false)
		hc.Settle()
		assertNoVerifyErr(t, hc)
		hc.SendWheel(corebridge.WheelInput{
			PositionX: scInfo.Bounds.X + 10,
			PositionY: scInfo.Bounds.Y + 10,
			DeltaY:    60,
		})
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if off := bgScroll.Offset(); off.Y <= 0 {
			t.Fatalf("background ScrollView must scroll after modal closes, got offset=%+v", off)
		}
	})
}

func TestNodeActivationBlockedSemanticAndOverlayParity(t *testing.T) {
	t.Parallel()

	onActCalls := 0
	onClickCalls := 0
	onExpandCalls := 0
	ovDismissed := 0
	blkRef := NewRef()
	expNoCbRef := NewRef()
	expWithCbRef := NewRef()
	radioRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  240,
		Height: 200,
		Root: Column(
			WithSemantics(NewSemantics().Role(RoleButton).OnActivate(func(*Cx) { onActCalls++ }).Build(),
				Div().ID("blk-btn").Ref(blkRef).BlockActivation(true).Style(NewStyle().Width(60).Height(30).Build()).
					OnClick(func(*Cx) { onClickCalls++ })),
			WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).Build(),
				Div().ID("exp-no-cb").Ref(expNoCbRef).BlockActivation(true).Style(NewStyle().Width(60).Height(30).Build()).
					OnClick(func(*Cx) { onClickCalls++ })),
			WithSemantics(NewSemantics().Role(RoleButton).Expanded(false).OnExpand(func(*Cx, bool) { onExpandCalls++ }).Build(),
				Div().ID("exp-with-cb").Ref(expWithCbRef).BlockActivation(true).Style(NewStyle().Width(60).Height(30).Build())),
			WithSemantics(NewSemantics().Role(RoleRadio).Checked(TriStateTrue).Build(),
				Div().ID("checked-rad").Ref(radioRef).Style(NewStyle().Width(60).Height(30).Build()).
					OnClick(func(*Cx) { onClickCalls++ })),
			Overlay(OverlaySpec{
				Position:              &Point{X: 140, Y: 10},
				DismissOnOutsideClick: true,
				OnDismiss:             func(*Cx) { ovDismissed++ },
				Content:               func(*Cx) Element { return Div().ID("ov").Style(NewStyle().Width(40).Height(40).Build()) },
			}),
		),
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	blkNode := tree.arena.resolve(blkRef.NodeID())
	expNoCbNode := tree.arena.resolve(expNoCbRef.NodeID())
	expWithCbNode := tree.arena.resolve(expWithCbRef.NodeID())
	radioNode := tree.arena.resolve(radioRef.NodeID())

	// semanticActionAllowed reuses nodeActivationBlocked for activate/toggle and respects BlockActivation on expand.
	if semanticActionAllowed(tree, blkNode, semActActivate) || semanticActionAllowed(tree, blkNode, semActToggle) {
		t.Fatal("semanticActionAllowed must reject activate/toggle on BlockActivation node")
	}
	if semanticActionAllowed(tree, radioNode, semActActivate) || semanticActionAllowed(tree, radioNode, semActToggle) {
		t.Fatal("semanticActionAllowed must reject activate/toggle on checked RoleRadio")
	}
	if semanticActionAllowed(tree, expNoCbNode, semActExpand) || semanticActionAllowed(tree, expNoCbNode, semActCollapse) {
		t.Fatal("BlockActivation without explicit OnExpand must reject expand/collapse")
	}
	if !semanticActionAllowed(tree, expWithCbNode, semActExpand) {
		t.Fatal("BlockActivation with explicit OnExpand must allow expand")
	}

	// performSemanticAction on blocked node returns false and does NOT dismiss external overlay.
	if hc.win.performSemanticAction("blk-btn", "activate", "") {
		t.Fatal("performSemanticAction(activate) on blocked node must return false")
	}
	if hc.win.performSemanticAction("checked-rad", "toggle", "") {
		t.Fatal("performSemanticAction(toggle) on checked radio must return false")
	}
	if ovDismissed != 0 {
		t.Fatalf("rejected semantic action unexpectedly dismissed external overlay: %d", ovDismissed)
	}
	if !hc.win.performSemanticAction("exp-with-cb", "expand", "") || onExpandCalls != 1 {
		t.Fatalf("explicit OnExpand on BlockActivation node failed: calls=%d", onExpandCalls)
	}

	// Defense-in-depth D3612 direct white-box call to invokeSemanticActivate on blocked node.
	hc.win.invokeSemanticActivate(tree, blkNode)
	if onActCalls != 0 || onClickCalls != 0 {
		t.Fatalf("invokeSemanticActivate defense-in-depth leaked callbacks: onAct=%d onClick=%d", onActCalls, onClickCalls)
	}
}

func TestSemanticDisabledActionMatrixAndOnSetValueReceipt(t *testing.T) {
	t.Parallel()

	var log []string
	var hc *headlessCore
	revokeOnSet := false
	setAccept := true
	semDisRef, semDisNFRef, receiptRef, filteredRef := NewRef(), NewRef(), NewRef(), NewRef()

	hc = newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  320,
		Height: 240,
		Root: Column(
			WithSemantics(
				NewSemantics().
					Role(RoleSlider).
					Disabled(true).
					Expanded(false).
					Selected(false).
					OnActivate(func(*Cx) { log = append(log, "act") }).
					OnSetValue(func(*Cx, string) bool { log = append(log, "set"); return true }).
					OnIncrement(func(*Cx) { log = append(log, "inc") }).
					OnDecrement(func(*Cx) { log = append(log, "dec") }).
					OnExpand(func(*Cx, bool) { log = append(log, "exp") }).
					OnSelect(func(*Cx, bool) { log = append(log, "sel") }).
					Build(),
				OnContextMenu(func(*Cx, ContextMenuEvent) bool { log = append(log, "cm"); return true },
					Div().ID("sem-dis").Ref(semDisRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
				),
			),
			WithSemantics(
				NewSemantics().
					Role(RoleButton).
					Disabled(true).
					OnActivate(func(*Cx) { log = append(log, "nf-act") }).
					Build(),
				Div().ID("sem-dis-nf").Ref(semDisNFRef).Style(NewStyle().Width(60).Height(20).Build()),
			),
			WithSemantics(
				NewSemantics().
					Role(RoleTextField).
					OnSetValue(func(_ *Cx, v string) bool {
						log = append(log, "val:"+v)
						if revokeOnSet {
							hc.win.hide()
							return false
						}
						return setAccept
					}).
					Build(),
				Div().ID("receipt").Ref(receiptRef).Style(NewStyle().Width(60).Height(20).Build()),
			),
			EditableText(EditableTextSpec{
				State: NewTextFieldState("abc"),
				InputFilter: func(ch TextEditChange) (string, TextSelection, bool) {
					if ch.Inserted == "!" {
						return "", TextSelection{}, false
					}
					return ch.NewText, ch.NewSelection, true
				},
			}).ID("filtered").Ref(filteredRef),
		),
	})
	defer hc.Close()

	// All non-focus actions on semantic-disabled node must return semActionDisabled
	// (including idempotent expand/collapse/select/deselect).
	blockedOps := []semActionMask{
		semActActivate, semActToggle, semActSetValue, semActIncrement, semActDecrement,
		semActExpand, semActCollapse, semActContextMenu, semActSelect, semActDeselect,
	}
	for _, op := range blockedOps {
		if st := runSemAction(hc.win, semDisRef.NodeID(), op, "10"); st != semActionDisabled {
			t.Fatalf("sem-dis op %#x status = %v, want semActionDisabled", op, st)
		}
	}
	if len(log) != 0 {
		t.Fatalf("sem-dis leaked callbacks: %v", log)
	}
	// Focus is allowed on focusable sem-disabled node and rejected on non-focusable one.
	if st := runSemAction(hc.win, semDisRef.NodeID(), semActFocus, ""); st != semActionOK {
		t.Fatalf("sem-dis focus status = %v, want semActionOK", st)
	}
	if st := runSemAction(hc.win, semDisNFRef.NodeID(), semActFocus, ""); st != semActionNotSupported {
		t.Fatalf("sem-dis-nf focus status = %v, want semActionNotSupported", st)
	}

	// OnSetValue -> bool branches: true => OK, false => InvalidValue, false+revoked => Revoked.
	setAccept = true
	if st := runSemAction(hc.win, receiptRef.NodeID(), semActSetValue, "ok"); st != semActionOK {
		t.Fatalf("OnSetValue(true) status = %v, want semActionOK", st)
	}
	setAccept = false
	if st := runSemAction(hc.win, receiptRef.NodeID(), semActSetValue, "bad"); st != semActionInvalidValue {
		t.Fatalf("OnSetValue(false) status = %v, want semActionInvalidValue", st)
	}
	if hc.win.performSemanticAction("receipt", "set_value", "bad") {
		t.Fatal("performSemanticAction must return false when OnSetValue returns false")
	}
	revokeOnSet = true
	if st := runSemAction(hc.win, receiptRef.NodeID(), semActSetValue, "revoke"); st != semActionRevoked {
		t.Fatalf("OnSetValue(false+revoked) status = %v, want semActionRevoked", st)
	}
	hc.win.show()

	// EditableText InputFilter rejection stays mapped to semActionFilterReject.
	if st := runSemAction(hc.win, filteredRef.NodeID(), semActSetValue, "!"); st != semActionFilterReject {
		t.Fatalf("EditableText InputFilter reject status = %v, want semActionFilterReject", st)
	}
}

var valueActionOps = []semActionMask{semActSetValue, semActIncrement, semActDecrement}

// valueActionFixture is a stepper-shaped tree: a container whose value actions
// wrap the field being edited, next to a field that carries the actions itself.
type valueActionFixture struct {
	hc          *headlessCore
	state       *TextFieldState
	direct      *TextFieldState
	popup       *TextFieldState
	popupOpen   *State[bool]
	popupSpec   OverlaySpec
	config      *State[string]
	actions     []string
	dismissed   int
	onDismissed func()
}

func newValueActionFixture(t *testing.T, popup OverlaySpec) *valueActionFixture {
	t.Helper()
	fx := &valueActionFixture{
		state: NewTextFieldState("10"), direct: NewTextFieldState("20"), popup: NewTextFieldState("30"),
		popupOpen: NewState(false), popupSpec: popup,
		config: NewState(""),
	}
	record := func(name string) func(*Cx) {
		return func(*Cx) { fx.actions = append(fx.actions, name) }
	}
	withActions := func(name string) *SemanticsBuilder {
		return NewSemantics().Role(RoleSlider).
			OnSetValue(func(*Cx, string) bool { record(name + ".set")(nil); return true }).
			OnIncrement(record(name + ".inc")).
			OnDecrement(record(name + ".dec"))
	}
	stepper := func(config string) *SemanticsBuilder {
		builder := withActions("stepper")
		switch config {
		case "disabled":
			return builder.Disabled(true)
		case "busy":
			return builder.Busy(true)
		case "read-only":
			return builder.ReadOnly(true)
		case "no-callbacks":
			return builder.OnSetValue(nil).OnIncrement(nil).OnDecrement(nil)
		}
		return builder
	}
	fx.popupSpec.Content = func(*Cx) Element {
		return EditableText(EditableTextSpec{State: fx.popup}).ID("popup").Style(imeFieldStyle())
	}
	fx.popupSpec.Position = &Point{X: 10, Y: 120}
	if popup.DismissOnOutsideClick {
		fx.popupSpec.OnDismiss = func(*Cx) {
			fx.dismissed++
			fx.popupOpen.Set(false)
			if fx.onDismissed != nil {
				fx.onDismissed()
			}
		}
	}
	fx.hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
		children := []Element{EditableText(EditableTextSpec{State: fx.state}).ID("field").Style(imeFieldStyle())}
		if fx.popupOpen.Get(cx) {
			children = append(children, Overlay(fx.popupSpec))
		}
		return Column(
			WithSemantics(stepper(fx.config.Get(cx)).Build(), Div(children...).ID("stepper")),
			WithSemantics(withActions("direct").Build(),
				EditableText(EditableTextSpec{State: fx.direct}).ID("direct").Style(imeFieldStyle())),
		)
	}), 260, 240)
	return fx
}

func (fx *valueActionFixture) compose(t *testing.T, id string) {
	t.Helper()
	focusEditableByID(t, fx.hc, id)
	fx.hc.win.sendPreedit("ni", 2)
	fx.hc.SettleSync()
	if !fx.hc.win.ime.comp.active {
		t.Fatalf("composition did not start in %s", id)
	}
}

func (fx *valueActionFixture) run(t *testing.T, id string, op semActionMask, want semanticActionStatus) {
	t.Helper()
	if got := runSemAction(fx.hc.win, mustLayerNode(t, fx.hc, id).id, op, "99"); got != want {
		t.Fatalf("%s op %d = %v, want %v", id, op, got, want)
	}
}

func TestSemanticValueActionsBlockedByComposition(t *testing.T) {
	for _, tc := range []struct{ focus, target, other string }{
		{"field", "stepper", "direct"},
		{"direct", "direct", "stepper"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			fx := newValueActionFixture(t, OverlaySpec{})
			state := fx.state
			if tc.focus == "direct" {
				state = fx.direct
			}
			focusEditableByID(t, fx.hc, tc.focus)
			fx.hc.win.sendText("5")
			fx.compose(t, tc.focus)
			w := fx.hc.win
			docText, sel, rev := state.PeekText(), state.PeekSelection(), state.textRev
			comp, session := w.ime.comp.rev, w.ime.session.id
			for _, op := range valueActionOps {
				fx.run(t, tc.target, op, semActionBlockedByComposition)
			}
			fx.hc.SettleSync()
			if len(fx.actions) != 0 || state.PeekText() != docText || state.PeekSelection() != sel || state.textRev != rev || !state.PeekCanUndo() {
				t.Fatalf("blocked actions changed the field: actions=%v text=%q sel=%+v", fx.actions, state.PeekText(), state.PeekSelection())
			}
			if !w.ime.comp.active || w.ime.comp.text != "ni" || w.ime.comp.rev != comp || w.ime.session.id != session {
				t.Fatalf("blocked actions changed the composition: %+v session=%d->%d", w.ime.comp, session, w.ime.session.id)
			}
			for _, op := range valueActionOps {
				fx.run(t, tc.other, op, semActionOK)
			}
			w.sendPreedit("", 0)
			for _, op := range valueActionOps {
				fx.run(t, tc.target, op, semActionOK)
			}
			want := []string{tc.other + ".set", tc.other + ".inc", tc.other + ".dec", tc.target + ".set", tc.target + ".inc", tc.target + ".dec"}
			if !slices.Equal(fx.actions, want) {
				t.Fatalf("actions = %v, want %v", fx.actions, want)
			}
			assertSettledOracle(t, fx.hc, "after composition")
		})
	}
}

func TestSemanticValueActionsIgnoreOverlayComposition(t *testing.T) {
	fx := newValueActionFixture(t, OverlaySpec{})
	fx.popupOpen.Set(true)
	fx.hc.Settle()
	fx.compose(t, "popup")
	for _, op := range valueActionOps {
		fx.run(t, "stepper", op, semActionOK)
		if !fx.hc.win.ime.comp.active {
			t.Fatal("the action ended the popup composition")
		}
	}
	fx.run(t, "popup", semActSetValue, semActionBlockedByComposition)
	if fx.popup.PeekText() != "30" || len(fx.actions) != len(valueActionOps) {
		t.Fatalf("popup text=%q actions=%v", fx.popup.PeekText(), fx.actions)
	}
}

func TestSemanticValueActionCompositionPriority(t *testing.T) {
	fx := newValueActionFixture(t, OverlaySpec{DismissOnOutsideClick: true, ConsumeOutsideClick: true})
	fx.compose(t, "field")
	for _, tc := range []struct {
		config string
		want   semanticActionStatus
	}{
		{"disabled", semActionDisabled},
		{"busy", semActionDisabled},
		{"read-only", semActionNotSupported},
		{"no-callbacks", semActionNotSupported},
		{"", semActionBlockedByComposition},
	} {
		fx.config.Set(tc.config)
		fx.hc.SettleSync()
		for _, op := range valueActionOps {
			fx.run(t, "stepper", op, tc.want)
		}
	}

	fx.popupOpen.Set(true)
	fx.hc.SettleSync()
	if !fx.hc.win.ime.comp.active {
		t.Fatal("opening the popup ended the composition")
	}
	for _, op := range valueActionOps {
		fx.run(t, "stepper", op, semActionBlockedByComposition)
	}
	if fx.dismissed != 0 || !fx.popupOpen.Get(nil) {
		t.Fatalf("a blocked action dismissed the popup %d times", fx.dismissed)
	}
	fx.hc.win.sendPreedit("", 0)
	fx.run(t, "stepper", semActIncrement, semActionBlockedByOverlay)
	if fx.dismissed != 1 || len(fx.actions) != 0 {
		t.Fatalf("idle action: dismissed=%d actions=%v", fx.dismissed, fx.actions)
	}

	modal := newValueActionFixture(t, OverlaySpec{Modal: true})
	modal.compose(t, "field")
	tree := modal.hc.win.pipeline.tree
	modal.popupOpen.Set(true)
	modal.config.Set("disabled")
	modal.hc.SettleSync()
	modal.run(t, "stepper", semActSetValue, semActionBlockedByOverlay)
	field, stepper := mustLayerNode(t, modal.hc, "field"), mustLayerNode(t, modal.hc, "stepper")
	if !nodeBlockedByOverlay(tree, field) || !nodeBlockedByOverlay(tree, stepper) {
		t.Fatal("the modal popup must block the fields below it")
	}
}

func TestSemanticValueActionRechecksCompositionAfterDismiss(t *testing.T) {
	for _, op := range valueActionOps {
		fx := newValueActionFixture(t, OverlaySpec{DismissOnOutsideClick: true})
		focusEditableByID(t, fx.hc, "field")
		fx.popupOpen.Set(true)
		fx.hc.SettleSync()
		w := fx.hc.win
		fx.onDismissed = func() {
			w.dispatchPreeditEvent(platform.PreeditEvent{Session: w.ime.session.id, Text: "ni", SelStart: 2, SelEnd: 2, HasSelection: true})
		}
		fx.run(t, "stepper", op, semActionBlockedByComposition)
		if fx.dismissed != 1 || !w.ime.comp.active || len(fx.actions) != 0 || fx.state.PeekText() != "10" {
			t.Fatalf("op %d: dismissed=%d composing=%v actions=%v text=%q", op, fx.dismissed, w.ime.comp.active, fx.actions, fx.state.PeekText())
		}
	}
}

func TestSemanticCompositionPredicate(t *testing.T) {
	fx := newValueActionFixture(t, OverlaySpec{})
	fx.popupOpen.Set(true)
	fx.hc.Settle()
	w, tree := fx.hc.win, fx.hc.win.pipeline.tree
	nodes := map[string]*RenderNode{}
	for _, id := range []string{"field", "stepper", "direct", "popup"} {
		nodes[id] = mustLayerNode(t, fx.hc, id)
	}
	if w.isSemanticActionBlockedByComposition(tree, nodes["field"], semActSetValue) {
		t.Fatal("blocked without a composition")
	}
	fx.compose(t, "field")
	for _, tc := range []struct {
		name   string
		tree   *treeStore
		target *RenderNode
		op     semActionMask
		want   bool
	}{
		{"unrelated op", tree, nodes["field"], semActFocus, false},
		{"nil tree", nil, nodes["field"], semActSetValue, false},
		{"nil target", tree, nil, semActSetValue, false},
		{"composing node", tree, nodes["field"], semActSetValue, true},
		{"container", tree, nodes["stepper"], semActIncrement, true},
		{"unrelated node", tree, nodes["direct"], semActDecrement, false},
	} {
		if got := w.isSemanticActionBlockedByComposition(tc.tree, tc.target, tc.op); got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
	savedID := w.ime.comp.nodeID
	w.ime.comp.nodeID = NodeID(999999)
	if w.isSemanticActionBlockedByComposition(tree, nodes["stepper"], semActSetValue) {
		t.Error("a stale composition node blocked the action")
	}
	w.ime.comp.nodeID = savedID
	w.sendPreedit("", 0)
	fx.compose(t, "popup")
	if w.isSemanticActionBlockedByComposition(tree, nodes["stepper"], semActSetValue) {
		t.Error("a composition in another layer blocked the action")
	}
	if !w.isSemanticActionBlockedByComposition(tree, nodes["popup"], semActSetValue) {
		t.Error("the composing popup field was not blocked")
	}
}

func TestPointerStepSettlesCompositionByPolicy(t *testing.T) {
	for _, commit := range []bool{true, false} {
		t.Run(fmt.Sprintf("commit=%v", commit), func(t *testing.T) {
			state := NewTextFieldState("1")
			var seen []string
			step := func(*Cx) { seen = append(seen, state.PeekText()) }
			hc := newIMEHeadless(t, WithSemantics(NewSemantics().Role(RoleSlider).OnIncrement(step).Build(),
				Column(
					EditableText(EditableTextSpec{State: state}).ID("field").Style(imeFieldStyle()),
					Div().ID("plus").OnClick(step).Style(NewStyle().Width(20).Height(20).Build()),
				).ID("stepper")), 260, 120)
			hc.SetCommitCompositionOnBlur(commit)
			focusEditableByID(t, hc, "field")
			state.SetSelection(CollapsedSelection(1))
			hc.win.sendPreedit("2", 1)
			hc.SettleSync()
			if got := runSemAction(hc.win, mustLayerNode(t, hc, "stepper").id, semActIncrement, ""); got != semActionBlockedByComposition || len(seen) != 0 {
				t.Fatalf("semantic step while composing = %v, callbacks=%v", got, seen)
			}
			bounds := mustLayerNode(t, hc, "plus").bounds
			sendMouseClick(hc.win, Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2})
			hc.SettleSync()
			want := "1"
			if commit {
				want = "12"
			}
			if !slices.Equal(seen, []string{want}) || state.PeekText() != want || hc.win.ime.comp.active {
				t.Fatalf("pointer step saw %v, text=%q composing=%v, want %q", seen, state.PeekText(), hc.win.ime.comp.active, want)
			}
		})
	}
}
