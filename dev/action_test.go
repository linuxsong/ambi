package dev_test

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

var (
	_ func(*dev.Headless) []dev.ActionInfo             = (*dev.Headless).Actions
	_ func(*dev.Headless, string, string, string) bool = (*dev.Headless).PerformAction
)

func TestHeadlessActionsAndPerformAction(t *testing.T) {
	// 1. Reflection structure lock on exported dev.ActionInfo.
	rt := reflect.TypeFor[dev.ActionInfo]()
	if rt.Kind() != reflect.Struct || rt.NumField() != 3 {
		t.Fatalf("dev.ActionInfo struct mismatch: kind=%v numField=%d", rt.Kind(), rt.NumField())
	}
	wantFields := []struct {
		name string
		typ  reflect.Type
	}{
		{"Name", reflect.TypeFor[string]()},
		{"Capability", reflect.TypeFor[core.Capability]()},
		{"HasArg", reflect.TypeFor[bool]()},
	}
	for i, wf := range wantFields {
		f := rt.Field(i)
		if f.Name != wf.name || f.Type != wf.typ || !f.IsExported() {
			t.Fatalf("dev.ActionInfo field %d = (%q, %v, exported=%v), want (%q, %v, true)",
				i, f.Name, f.Type, f.IsExported(), wf.name, wf.typ)
		}
	}

	// 2. Nil, zero-value, empty-catalog, and closed receiver guards.
	var nilH *dev.Headless
	if nilH.Actions() != nil || nilH.PerformAction("a", "activate", "") {
		t.Fatal("nil Headless Actions/PerformAction must return nil/false")
	}
	zeroH := &dev.Headless{}
	if zeroH.Actions() != nil || zeroH.PerformAction("a", "activate", "") {
		t.Fatal("zero Headless Actions/PerformAction must return nil/false")
	}

	emptyH := dev.NewHeadless(core.Div().ID("empty"))
	if got := emptyH.Actions(); got != nil {
		t.Fatalf("empty Headless.Actions() = %+v, want nil", got)
	}
	emptyH.Close()
	if emptyH.Actions() != nil || emptyH.PerformAction("empty", "activate", "") {
		t.Fatal("closed Headless Actions/PerformAction must return nil/false")
	}

	// 3. Actions(): all 4 sources, all 4 capabilities (plus out-of-range clamping),
	// HasArg, lexicographic order, independent snapshot copy, and unmount cleanup.
	actRegRead := core.NewAction("z.reg.read", core.Read)
	actRegUnknown := core.NewAction("y.reg.unknown", core.Capability(99))
	actAppOnInteract := core.NewActionOf[int]("m.app.interact", core.Interact)
	actKeyMutate := core.NewAction("k.key.mutate", core.Mutate)
	actDivAction := core.NewAction("d.div.action", core.Interact)
	actDivOn := core.NewActionOf[string]("e.div.on", core.Mutate)
	actWrappedOn := core.NewAction("f.wrap.on", core.Read)
	actDeclaredSens := core.NewActionOf[bool]("a.decl.sensitive", core.Sensitive)

	app := core.NewApp()
	app.RegisterActions(actRegRead, actRegUnknown)
	app.On(actAppOnInteract.Handle(func(*core.Cx, int) error { return nil }))
	app.BindKeys(core.Key("ctrl-k", actKeyMutate))

	showDynamic := core.NewState(true)
	boxStyle := core.NewStyle().Width(120).Height(32).Build()

	h := dev.NewHeadlessApp(app, dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
		if !showDynamic.Get(cx) {
			return core.Div().ID("only-root").Style(boxStyle)
		}
		return core.Column(
			core.Div().ID("act-div").Style(boxStyle).Action(actDivAction),
			core.Div().ID("on-div").Style(boxStyle).On(actDivOn.Handle(func(*core.Cx, string) error { return nil })),
			core.OnAction(actWrappedOn.Handle(func(*core.Cx) error { return nil }),
				core.Div().ID("wrap-div").Style(boxStyle),
			),
			core.Div().ID("decl-div").Style(boxStyle).DeclareAction(actDeclaredSens),
		)
	})))
	defer h.Close()

	wantAll := []dev.ActionInfo{
		{Name: "a.decl.sensitive", Capability: core.Sensitive, HasArg: true},
		{Name: "d.div.action", Capability: core.Interact, HasArg: false},
		{Name: "e.div.on", Capability: core.Mutate, HasArg: true},
		{Name: "f.wrap.on", Capability: core.Read, HasArg: false},
		{Name: "k.key.mutate", Capability: core.Mutate, HasArg: false},
		{Name: "m.app.interact", Capability: core.Interact, HasArg: true},
		{Name: "y.reg.unknown", Capability: core.Sensitive, HasArg: false},
		{Name: "z.reg.read", Capability: core.Read, HasArg: false},
	}
	gotAll := h.Actions()
	if !reflect.DeepEqual(gotAll, wantAll) {
		t.Fatalf("Actions() =\n%+v\nwant:\n%+v", gotAll, wantAll)
	}

	// Mutating the returned slice must not affect subsequent Actions() calls.
	gotAll[0].Name = "mutated"
	gotAll[0].Capability = core.Read
	gotAll[0].HasArg = false
	if gotAgain := h.Actions(); !reflect.DeepEqual(gotAgain, wantAll) {
		t.Fatalf("Actions() not independent snapshot after mutation: %+v", gotAgain)
	}

	// Unmounting the dynamic subtree removes mounted actions while preserving app-level sources.
	h.Run(func(*core.App) { showDynamic.Set(false) })
	h.Frame()
	wantAppOnly := []dev.ActionInfo{
		{Name: "k.key.mutate", Capability: core.Mutate, HasArg: false},
		{Name: "m.app.interact", Capability: core.Interact, HasArg: true},
		{Name: "y.reg.unknown", Capability: core.Sensitive, HasArg: false},
		{Name: "z.reg.read", Capability: core.Read, HasArg: false},
	}
	if gotAppOnly := h.Actions(); !reflect.DeepEqual(gotAppOnly, wantAppOnly) {
		t.Fatalf("Actions() after unmount =\n%+v\nwant:\n%+v", gotAppOnly, wantAppOnly)
	}

	// 4. PerformAction(): all 9 semantic ops (+ press alias) and rejection matrix.
	var (
		activateCount int
		toggleCount   int
		setValGot     string
		incCount      int
		decCount      int
		expanded      = core.NewState(false)
		expandCalls   []bool
		ctxMenuCount  int
		modalOpen     = core.NewState(false)
		inBuildOK     = true
		checkInBuild  = core.NewState(false)
	)
	var hSem *dev.Headless

	semRoot := core.Func(func(cx *core.Cx) core.Element {
		if checkInBuild.Get(cx) && hSem != nil {
			inBuildOK = hSem.PerformAction("btn", "activate", "")
		}
		isExp := expanded.Get(cx)
		isModal := modalOpen.Get(cx)
		var ovContent func(*core.Cx) core.Element
		if isModal {
			ovContent = func(*core.Cx) core.Element {
				return core.Div().ID("modal-body").Style(boxStyle).Focusable(true)
			}
		}
		return core.Column(
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).Label("Btn").Build(),
				core.Div().ID("btn").Style(boxStyle).Focusable(true).
					OnClick(func(*core.Cx) { activateCount++ }),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleCheckbox).Label("Chk").Checked(core.TriStateFalse).Build(),
				core.Div().ID("chk").Style(boxStyle).Focusable(true).
					OnClick(func(*core.Cx) { toggleCount++ }),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).Label("Foc").Build(),
				core.Div().ID("foc").Style(boxStyle).Focusable(true),
			),
			core.WithSemantics(
				core.NewSemantics().
					Role(core.RoleSlider).
					Label("Slider").
					OnSetValue(func(_ *core.Cx, v string) bool { setValGot = v; return true }).
					OnIncrement(func(*core.Cx) { incCount++ }).
					OnDecrement(func(*core.Cx) { decCount++ }).
					Build(),
				core.Div().ID("slider").Style(boxStyle).Focusable(true),
			),
			core.WithSemantics(
				core.NewSemantics().
					Role(core.RoleButton).
					Label("Disclosure").
					Expanded(isExp).
					OnExpand(func(_ *core.Cx, next bool) {
						expandCalls = append(expandCalls, next)
						expanded.Set(next)
					}).
					Build(),
				core.Div().ID("disc").Style(boxStyle).Focusable(true),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).Label("Ctx").Build(),
				core.OnContextMenu(func(*core.Cx, core.ContextMenuEvent) bool {
					ctxMenuCount++
					return true
				}, core.Div().ID("ctx").Style(boxStyle).Focusable(true)),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).Label("Blocked").Build(),
				core.Div().ID("blocked").Style(boxStyle).Focusable(true).
					BlockActivation(true).
					OnClick(func(*core.Cx) { activateCount += 100 }),
			),
			core.WithSemantics(
				core.NewSemantics().Role(core.RoleButton).Label("NoFocus").Build(),
				core.Div().ID("no-focus").Style(boxStyle).Focusable(true).
					ExcludeFocus(true),
			),
			core.Overlay(core.OverlaySpec{
				Modal:   true,
				Content: ovContent,
			}),
		)
	})

	hSem = dev.NewHeadless(semRoot)
	defer hSem.Close()

	if !hSem.PerformAction("btn", "activate", "") || activateCount != 1 {
		t.Fatalf("activate failed: count=%d", activateCount)
	}
	if !hSem.PerformAction("btn", "press", "") || activateCount != 2 {
		t.Fatalf("press alias failed: count=%d", activateCount)
	}
	if !hSem.PerformAction("chk", "toggle", "") || toggleCount != 1 {
		t.Fatalf("toggle failed: count=%d", toggleCount)
	}
	focInfo, err := dev.Inspect(hSem, "foc")
	if err != nil {
		t.Fatalf("Inspect(foc): %v", err)
	}
	if !hSem.PerformAction("foc", "focus", "") {
		t.Fatal("focus PerformAction returned false")
	}
	hSem.Frame()
	if hSem.FocusedNode() != focInfo.NodeID {
		t.Fatalf("FocusedNode() = %d, want %d", hSem.FocusedNode(), focInfo.NodeID)
	}
	if !hSem.PerformAction("slider", "set_value", "75") || setValGot != "75" {
		t.Fatalf("set_value failed: got=%q", setValGot)
	}
	if !hSem.PerformAction("slider", "increment", "") || incCount != 1 {
		t.Fatalf("increment failed: count=%d", incCount)
	}
	if !hSem.PerformAction("slider", "decrement", "") || decCount != 1 {
		t.Fatalf("decrement failed: count=%d", decCount)
	}
	if !hSem.PerformAction("disc", "expand", "") {
		t.Fatal("expand returned false")
	}
	hSem.Frame()
	if !hSem.PerformAction("disc", "collapse", "") {
		t.Fatal("collapse returned false")
	}
	hSem.Frame()
	if !reflect.DeepEqual(expandCalls, []bool{true, false}) {
		t.Fatalf("expand/collapse calls = %v, want [true false]", expandCalls)
	}
	if !hSem.PerformAction("ctx", "context_menu", "") || ctxMenuCount != 1 {
		t.Fatalf("context_menu failed: count=%d", ctxMenuCount)
	}

	// Rejection paths: unknown op, empty/missing id, BlockActivation, ExcludeFocus,
	// inactive window, active modal overlay, and protected Build phase.
	if hSem.PerformAction("btn", "unknown_op", "") {
		t.Fatal("unknown op must return false")
	}
	if hSem.PerformAction("", "activate", "") || hSem.PerformAction("missing", "activate", "") {
		t.Fatal("empty/missing id must return false")
	}
	if hSem.PerformAction("blocked", "activate", "") || activateCount != 2 {
		t.Fatalf("BlockActivation node must reject activate: count=%d", activateCount)
	}
	if hSem.PerformAction("no-focus", "focus", "") {
		t.Fatal("ExcludeFocus node must reject focus")
	}
	hSem.SetWindowActive(false)
	if hSem.PerformAction("btn", "activate", "") || activateCount != 2 {
		t.Fatal("inactive window must reject PerformAction")
	}
	hSem.SetWindowActive(true)

	hSem.Run(func(*core.App) { modalOpen.Set(true) })
	hSem.Frame()
	if hSem.PerformAction("btn", "activate", "") || activateCount != 2 {
		t.Fatal("background node must be rejected while modal overlay is active")
	}
	hSem.Run(func(*core.App) { modalOpen.Set(false) })
	hSem.Frame()

	// Protected Build phase: PerformAction must return false immediately (enqueues pending input).
	hSem.Run(func(*core.App) { checkInBuild.Set(true) })
	hSem.Frame()
	if inBuildOK {
		t.Fatal("PerformAction during protected Build phase must return false")
	}
}
