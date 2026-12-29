package widgets_test

import (
	"errors"
	"math"
	"math/cmplx"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type radioChildCounter struct {
	builds *int
}

func (c *radioChildCounter) Build(cx *core.Cx) core.Element {
	if !core.IsVerifyReadOnly(cx) {
		*c.builds++
	}
	return widgets.Radio("b").ID("rad-b").Text("Option B").Element()
}

type panicGoStringNaN struct {
	Tag int
	N   float64
}

func (panicGoStringNaN) GoString() string {
	panic("GoString must not be called during RadioGroup environment equality")
}

func TestRadioGroupFreshClosureValueSafetyRovingAndActions(t *testing.T) {
	t.Parallel()

	t.Run("fresh_closure_builds_plus_0_equalBinding_7_fields_roving_and_actions", func(t *testing.T) {
		t.Parallel()
		act1 := core.NewActionOf[string]("radio.choose1", core.Mutate)
		act2 := core.NewActionOf[string]("radio.choose2", core.Mutate)
		var events []string

		app := core.NewApp()
		app.On(act1.Handle(func(_ *core.Cx, v string) error {
			events = append(events, "act1:"+v)
			return nil
		}))
		app.On(act2.Handle(func(_ *core.Cx, v string) error {
			events = append(events, "act2:"+v)
			return nil
		}))

		selected := core.NewState("a")
		gen := core.NewState(1)
		hasOnSelect := core.NewState(true)
		useAct2 := core.NewState(false)
		grpDisabled := core.NewState(false)
		grpReadOnly := core.NewState(false)
		grpInvalid := core.NewState(false)
		childBuilds := 0

		grpRef := core.NewRef()
		radARef := core.NewRef()
		radBRef := core.NewRef()
		grpGK := core.NewGlobalKey()
		radGK := core.NewGlobalKey()

		circlePart := core.PartStyle{
			Checked: core.NewStyle().BorderColor(core.ColorAccent).Build(),
		}

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(320, 320),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				curGen := gen.Get(cx)
				act := act1
				if useAct2.Get(cx) {
					act = act2
				}
				rg := widgets.RadioGroup(selected.Get(cx),
					widgets.Radio("a").ID("rad-a").Text("Option A").Ref(radARef).Private().
						ScopeID("ra").Key("rak").GlobalKey(radGK).CircleStyle(circlePart).
						Paint(core.PaintBindings{}).Style(core.NewStyle().Margin(1).Build()).Element(),
					core.Mount(func(*core.InitContext) *radioChildCounter {
						return &radioChildCounter{builds: &childBuilds}
					}),
				).Child(
					widgets.Radio("c").ID("rad-c").Text("Option C").Wrap(2).Element(),
					widgets.Radio("d").ID("rad-d").Text("Disabled Opt").Disabled(true).Element(),
					widgets.Radio("e").ID("rad-e").Text("Suppressed").Label("").Element(),
				).
					ID("rg-main").
					Label("Choices").
					Action(act).
					Disabled(grpDisabled.Get(cx)).
					ReadOnly(grpReadOnly.Get(cx)).
					Invalid(grpInvalid.Get(cx)).
					Ref(grpRef).Private().ScopeID("rgs").Key("rgk").GlobalKey(grpGK).
					Paint(core.PaintBindings{}).Style(core.NewStyle().Padding(4).Build())
				if hasOnSelect.Get(cx) {
					rg.OnSelect(func(_ *core.Cx, v string) {
						events = append(events, "gen"+string(rune('0'+curGen))+":"+v)
						selected.Set(v)
					})
				}
				return core.Column(
					widgets.Button("Before").ID("btn-before").Element(),
					rg.Element(),
					widgets.Button("After").ID("btn-after").Element(),
				)
			})),
		)
		defer h.Close()
		_ = radBRef

		if childBuilds != 1 {
			t.Fatalf("initial childBuilds = %d, want 1", childBuilds)
		}
		if !grpRef.NodeID().Valid() || !radARef.NodeID().Valid() {
			t.Fatal("grpRef and radARef must bind")
		}
		// Explicit Label("") suppresses visible text on Radio.
		if eSem, _ := h.SemanticTree().Find("rgs/rad-e"); eSem.Label() != "" {
			t.Fatalf(`Radio.Label("") got %q, want ""`, eSem.Label())
		}

		// Swapping OnSelect closure (gen 1 -> 2) must keep descendant Builds+0 AND invoke latest gen2 closure!
		gen.Set(2)
		h.Frame()
		if childBuilds != 1 {
			t.Fatalf("swapping OnSelect closure rebuilt descendant: childBuilds=%d, want 1 (Builds+0)", childBuilds)
		}
		events = nil
		if err := h.ClickPath("rgs/rad-b"); err != nil {
			t.Fatalf("ClickPath(rgs/rad-b): %v", err)
		}
		if !slices.Equal(events, []string{"gen2:b", "act1:b"}) {
			t.Fatalf("fresh closure + action order = %v, want [gen2:b act1:b]", events)
		}
		if bSem, _ := h.SemanticTree().Find("rgs/rad-b"); bSem.Checked() != core.TriStateTrue {
			t.Fatalf("rad-b checked = %v, want TriStateTrue", bSem.Checked())
		}

		// RovingActive + Tab lands directly on the selected radio ("b"), then ArrowDown moves AND activates "c"!
		beforeInfo, _ := dev.Inspect(h, "btn-before")
		h.Focus(beforeInfo.NodeID)
		h.Frame()
		h.Press(core.KeyTab)
		radBInfo, _ := dev.InspectPath(h, "rgs/rad-b")
		if h.FocusedNode() != radBInfo.NodeID {
			t.Fatalf("Tab into RadioGroup focused %d, want selected rad-b %d (RovingActive)", h.FocusedNode(), radBInfo.NodeID)
		}
		events = nil
		h.Press(core.KeyDown)
		radCInfo, _ := dev.InspectPath(h, "rgs/rad-c")
		if h.FocusedNode() != radCInfo.NodeID {
			t.Fatalf("ArrowDown focused %d, want rad-c %d", h.FocusedNode(), radCInfo.NodeID)
		}
		if !slices.Equal(events, []string{"gen2:c", "act1:c"}) {
			t.Fatalf("ActivateOnMove ArrowDown events = %v, want [gen2:c act1:c]", events)
		}

		// ArrowDown from "c" skips Disabled "d" and lands on & activates "e".
		events = nil
		h.Press(core.KeyDown)
		radEInfo, _ := dev.InspectPath(h, "rgs/rad-e")
		if h.FocusedNode() != radEInfo.NodeID {
			t.Fatalf("ArrowDown past disabled rad-d focused %d, want rad-e %d", h.FocusedNode(), radEInfo.NodeID)
		}
		if !slices.Equal(events, []string{"gen2:e", "act1:e"}) {
			t.Fatalf("ArrowDown skipping disabled events = %v, want [gen2:e act1:e]", events)
		}

		// KeySpace activates an unselected focused Radio ("b").
		events = nil
		h.Focus(radBInfo.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		if !slices.Equal(events, []string{"gen2:b", "act1:b"}) {
			t.Fatalf("KeySpace on unselected rad-b events = %v, want [gen2:b act1:b]", events)
		}

		// Flip each remaining equalBinding field one by one (hasOnSelect, action, disabled, readOnly, invalid) + Oracle.
		hasOnSelect.Set(false)
		h.Frame()
		useAct2.Set(true)
		h.Frame()
		events = nil
		if err := h.ClickPath("rgs/ra/rad-a"); err != nil {
			t.Fatalf("ClickPath(rgs/ra/rad-a): %v", err)
		}
		if !slices.Equal(events, []string{"act2:a"}) {
			t.Fatalf("action2 without OnSelect events = %v, want [act2:a]", events)
		}

		grpInvalid.Set(true)
		h.Frame()
		if s, _ := h.SemanticTree().Find("rgs/ra/rad-a"); !s.Invalid() {
			t.Fatal("group Invalid(true) must propagate to Radio semantics")
		}

		grpReadOnly.Set(true)
		h.Frame()
		events = nil
		if err := h.ClickPath("rgs/rad-b"); err != nil {
			t.Fatalf("ClickPath(rgs/rad-b) in ReadOnly: %v", err)
		}
		h.Focus(radBInfo.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		h.Press(core.KeyDown)
		if h.PerformAction("rgs/rad-b", "toggle", "") || len(events) != 0 {
			t.Fatalf("ReadOnly RadioGroup leaked click/Space/Arrow/semantic activation: events=%v", events)
		}

		grpReadOnly.Set(false)
		grpDisabled.Set(true)
		h.Settle()
		if s, _ := h.SemanticTree().Find("rgs/rad-b"); !s.Disabled() {
			t.Fatal("group Disabled(true) must propagate to Radio semantics")
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("radio_content_named_and_unnamed_full_isolation_and_presentational_collect_text", func(t *testing.T) {
		t.Parallel()
		selected := core.NewState("basic")
		delHits := 0
		delNamedHits := 0

		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				return widgets.RadioGroup(selected.Get(cx),
					// Unnamed Content Radio: presentational descendants pruned, collectText still derives plain label!
					widgets.Radio("basic").ID("rad-unnamed").Content(
						core.Row(
							core.WithSemantics(core.NewSemantics().Role(core.RoleParagraph).Build(), core.Text("Basic Plan")),
							widgets.Button("Delete").ID("del").OnClick(func(*core.Cx) { delHits++ }).Element(),
						),
					).Element(),
					// Named Content Radio: explicit Label wins, descendants still 100% pruned and isolated!
					widgets.Radio("pro").ID("rad-named").Label("Pro Tier").Content(
						core.Row(
							core.Text("Pro Description"),
							widgets.Button("Remove").ID("del-named").OnClick(func(*core.Cx) { delNamedHits++ }).Element(),
						),
					).Element(),
				).OnSelect(func(_ *core.Cx, v string) { selected.Set(v) }).Element()
			}),
			dev.WithSize(320, 200),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		st := h.SemanticTree()
		// Both unnamed and named Content radios prune interactive descendants completely from SemanticTree.
		if _, ok := st.Find("del"); ok {
			t.Fatal(`Radio.Content interactive descendant "del" must be pruned from SemanticTree`)
		}
		if _, ok := st.Find("del-named"); ok {
			t.Fatal(`named Radio.Content interactive descendant "del-named" must be pruned from SemanticTree`)
		}
		if h.PerformAction("del", "activate", "") || h.PerformAction("del-named", "activate", "") {
			t.Fatal("PerformAction on pruned Radio.Content buttons must return false")
		}
		// Unnamed Content Radio still derives plain text label from presentational descendants (including RoleParagraph!).
		unnamedSem, ok := st.Find("rad-unnamed")
		if !ok || unnamedSem.ChildCount() != 0 || unnamedSem.Label() != "Basic Plan Delete" {
			t.Fatalf("unnamed Radio.Content sem mismatch: ok=%v children=%d label=%q, want %q",
				ok, unnamedSem.ChildCount(), unnamedSem.Label(), "Basic Plan Delete")
		}
		// Named Content Radio uses explicit Label and prunes descendants.
		namedSem, ok := st.Find("rad-named")
		if !ok || namedSem.ChildCount() != 0 || namedSem.Label() != "Pro Tier" {
			t.Fatalf("named Radio.Content sem mismatch: ok=%v children=%d label=%q, want %q",
				ok, namedSem.ChildCount(), namedSem.Label(), "Pro Tier")
		}

		// Focus/Tab isolation: neither "del" nor "del-named" appears in FocusOrder or accepts Focus.
		delInfo, err := dev.Inspect(h, "del")
		if err != nil {
			t.Fatalf("Inspect(del): %v", err)
		}
		delNamedInfo, err := dev.Inspect(h, "del-named")
		if err != nil {
			t.Fatalf("Inspect(del-named): %v", err)
		}
		for _, fid := range h.FocusOrder() {
			if fid == delInfo.NodeID || fid == delNamedInfo.NodeID {
				t.Fatalf("Radio.Content button %d leaked into FocusOrder", fid)
			}
		}
		h.Focus(delNamedInfo.NodeID)
		h.Frame()
		if h.FocusedNode() == delNamedInfo.NodeID {
			t.Fatal("Radio.Content button must refuse programmatic focus")
		}

		// Clicking directly on "del-named" passes through IgnorePointer to select "rad-named" and NEVER fires delNamedHits!
		h.ClickAt(delNamedInfo.Bounds.Center())
		if delNamedHits != 0 || selected.Peek() != "pro" {
			t.Fatalf("click on del-named: delNamedHits=%d selected=%q, want 0 / pro", delNamedHits, selected.Peek())
		}
		// Clicking directly on "del" selects "rad-unnamed" and NEVER fires delHits!
		h.ClickAt(delInfo.Bounds.Center())
		if delHits != 0 || selected.Peek() != "basic" {
			t.Fatalf("click on del: delHits=%d selected=%q, want 0 / basic", delHits, selected.Peek())
		}
		// ArrowDown ActivateOnMove moves between the two Radios, never focusing inner buttons.
		radUnnamedInfo, _ := dev.Inspect(h, "rad-unnamed")
		radNamedInfo, _ := dev.Inspect(h, "rad-named")
		h.Focus(radUnnamedInfo.NodeID)
		h.Frame()
		h.Press(core.KeyDown)
		if h.FocusedNode() != radNamedInfo.NodeID || selected.Peek() != "pro" || delHits != 0 || delNamedHits != 0 {
			t.Fatalf("ActivateOnMove leaked into content button: focus=%d sel=%q del=%d/%d",
				h.FocusedNode(), selected.Peek(), delHits, delNamedHits)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}

		// D103: Radio.Content(card) replaces the default circle and text completely (ChildCount==1,
		// no default MinHeight/Gap, ignores Wrap), and clearing Content(nil) restores default circle + wrapped text.
		withContent := core.NewState(true)
		longLabel := "A long custom radio label that wraps to two lines when default text rendering is active"
		hD103 := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				r := widgets.Radio("a").ID("rad-d103").ScopeID("rd103").Text(longLabel).Wrap(2)
				if withContent.Get(cx) {
					r.Content(core.Div(core.Text("Card")).ID("custom-card").Style(core.NewStyle().Width(60).Height(12).Build()))
				}
				return core.Div(
					widgets.RadioGroup("a", r.Element()).Element(),
				).Style(core.NewStyle().Column().Width(110).Build())
			}),
			dev.WithSize(160, 160),
			dev.WithVerifyIncremental(true),
		)
		defer hD103.Close()

		cardRoot, err := dev.InspectPath(hD103, "rd103/rad-d103")
		if err != nil {
			t.Fatalf("InspectPath(rd103/rad-d103) with Content: %v", err)
		}
		if cardRoot.ChildCount != 1 || cardRoot.Bounds.Height != 12 || cardRoot.Style.GapX != 0 || cardRoot.Style.GapY != 0 {
			t.Fatalf("Radio.Content did not replace default circle/layout (D103): children=%d height=%v gap=(%v,%v)",
				cardRoot.ChildCount, cardRoot.Bounds.Height, cardRoot.Style.GapX, cardRoot.Style.GapY)
		}
		if cardSem, ok := hD103.SemanticTree().Find("rd103/rad-d103"); !ok || cardSem.Label() != "Card" {
			t.Fatalf("Radio.Content semantic label = %q (ok=%v), want %q", cardSem.Label(), ok, "Card")
		}

		// Clearing Content(nil) restores default radio circle + Wrap(2) label text.
		withContent.Set(false)
		hD103.Frame()
		restoredRoot, err := dev.InspectPath(hD103, "rd103/rad-d103")
		if err != nil {
			t.Fatalf("InspectPath(rd103/rad-d103) after Content(nil): %v", err)
		}
		if restoredRoot.ChildCount != 2 || restoredRoot.Bounds.Height < 20 {
			t.Fatalf("clearing Radio.Content did not restore circle + text: children=%d height=%v",
				restoredRoot.ChildCount, restoredRoot.Bounds.Height)
		}
		restoredCircle, err := dev.InspectPath(hD103, "rd103/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rd103/~div[0]) restored circle: %v", err)
		}
		if restoredCircle.Bounds.Width != 16 || restoredCircle.Bounds.Height != 16 {
			t.Fatalf("restored radio circle bounds = %+v, want 16x16", restoredCircle.Bounds)
		}
		restoredText, err := dev.InspectPath(hD103, "rd103/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(rd103/~text[0]) restored text: %v", err)
		}
		if restoredText.Text == nil || restoredText.Text.Lines != 2 || !restoredText.Text.Truncated {
			t.Fatalf("clearing Radio.Content did not restore Wrap(2): got %+v, want Lines==2 && Truncated", restoredText.Text)
		}
		if err := hD103.VerifyIncremental(); err != nil {
			t.Fatalf("D103 Content toggle VerifyIncremental: %v", err)
		}
	})

	t.Run("nan_values_zero_selected_action_with_nan_and_error_sentinels", func(t *testing.T) {
		t.Parallel()

		// 1. float64(NaN), float32(NaN), complex64(NaN), complex128(NaN), panicGoStringNaN + Action.With(NaN):
		// IEEE-754 == yields 0 selected radios, core.NewEnvironmentKey[any] yields 0 GoString panics and 0 Oracle mismatch,
		// and clicking/activating dispatches Action.With(NaN) with real NaN payloads.
		actF64 := core.NewActionOf[float64]("radio.f64", core.Interact)
		actStruct := core.NewActionOf[panicGoStringNaN]("radio.struct", core.Interact)
		var gotF64 []float64
		var gotStruct []panicGoStringNaN
		app := core.NewApp()
		app.On(actF64.Handle(func(_ *core.Cx, v float64) error {
			gotF64 = append(gotF64, v)
			return nil
		}))
		app.On(actStruct.Handle(func(_ *core.Cx, v panicGoStringNaN) error {
			gotStruct = append(gotStruct, v)
			return nil
		}))

		selStruct := core.NewState(panicGoStringNaN{Tag: 1, N: math.NaN()})
		selF32 := core.NewState(float32(math.NaN()))
		selC64 := core.NewState(complex64(complex(float32(1), float32(math.NaN()))))
		selC128 := core.NewState(cmplx.NaN())
		tick := core.NewState(0)

		hNaN := dev.NewHeadlessApp(
			app,
			dev.WithSize(280, 260),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				_ = tick.Get(cx)
				return core.Column(
					widgets.RadioGroup(math.NaN(),
						widgets.Radio(math.NaN()).ID("f64-nan").Text("NaN").Element(),
						widgets.Radio(1.0).ID("f64-one").Text("One").Element(),
					).Action(actF64).Element(),
					widgets.RadioGroup(selStruct.Get(cx),
						widgets.Radio(panicGoStringNaN{Tag: 1, N: math.NaN()}).ID("st-nan").Text("StructNaN").Element(),
					).Action(actStruct).Element(),
					widgets.RadioGroup(selF32.Get(cx),
						widgets.Radio(float32(math.NaN())).ID("f32-nan").Text("F32NaN").Element(),
					).Element(),
					widgets.RadioGroup(selC64.Get(cx),
						widgets.Radio(complex64(complex(float32(1), float32(math.NaN())))).ID("c64-nan").Text("C64NaN").Element(),
					).Element(),
					widgets.RadioGroup(selC128.Get(cx),
						widgets.Radio(cmplx.NaN()).ID("c128-nan").Text("C128NaN").Element(),
					).Element(),
				)
			})),
		)
		defer hNaN.Close()

		for _, id := range []string{"f64-nan", "f64-one", "st-nan", "f32-nan", "c64-nan", "c128-nan"} {
			if sn, _ := hNaN.SemanticTree().Find(id); sn.Checked() != core.TriStateFalse {
				t.Fatalf("NaN radio %s unexpectedly checked: %v", id, sn.Checked())
			}
		}
		// Actively trigger Action.With(NaN) via click + keyboard Space and verify NaN payloads arrive.
		if err := hNaN.Click("f64-nan"); err != nil {
			t.Fatalf("Click(f64-nan): %v", err)
		}
		if err := hNaN.Click("st-nan"); err != nil {
			t.Fatalf("Click(st-nan): %v", err)
		}
		f64Info, err := dev.Inspect(hNaN, "f64-nan")
		if err != nil {
			t.Fatalf("Inspect(f64-nan): %v", err)
		}
		hNaN.Focus(f64Info.NodeID)
		hNaN.Frame()
		hNaN.Press(core.KeySpace)
		if len(gotF64) != 2 || !math.IsNaN(gotF64[0]) || !math.IsNaN(gotF64[1]) {
			t.Fatalf("actF64 payloads = %v, want 2 NaN invocations", gotF64)
		}
		if len(gotStruct) != 1 || gotStruct[0].Tag != 1 || !math.IsNaN(gotStruct[0].N) {
			t.Fatalf("actStruct payloads = %+v, want [{Tag:1 N:NaN}]", gotStruct)
		}

		// Trigger another frame + change panicGoStringNaN Tag (0 GoString panics, 0 Oracle mismatch).
		tick.Set(1)
		hNaN.Frame()
		if err := hNaN.VerifyIncremental(); err != nil {
			t.Fatalf("NaN VerifyIncremental frame 1: %v", err)
		}
		selStruct.Set(panicGoStringNaN{Tag: 2, N: math.NaN()})
		selF32.Set(2.0)
		selC64.Set(complex(float32(2), float32(math.NaN())))
		selC128.Set(complex(2, math.NaN()))
		hNaN.Frame()
		if err := hNaN.VerifyIncremental(); err != nil {
			t.Fatalf("NaN VerifyIncremental frame 2: %v", err)
		}

		// 2. Runtime sentinel errors via core.ErrorBoundary:
		// ErrRadioOutsideGroup, ErrRadioTypeMismatch, ErrRadioUncomparableValue (both Group and Radio).
		checkErr := func(name string, el core.Element, want error) {
			t.Helper()
			var caught error
			hErr := dev.NewHeadless(
				core.ErrorBoundary(
					func(*core.Cx) core.Element { return el },
					func(err error, _ func()) core.Element {
						caught = err
						return core.Text("fallback")
					},
				),
				dev.WithSize(160, 80),
			)
			defer hErr.Close()
			if !errors.Is(caught, want) {
				t.Fatalf("%s caught error = %v, want %v", name, caught, want)
			}
		}

		checkErr("outside_group",
			widgets.Radio("x").Text("Orphan").Element(),
			widgets.ErrRadioOutsideGroup,
		)
		checkErr("type_mismatch",
			widgets.RadioGroup("a", widgets.Radio(1).Text("IntInStringGroup").Element()).Element(),
			widgets.ErrRadioTypeMismatch,
		)
		checkErr("group_uncomparable_selected",
			widgets.RadioGroup[any]([]int{1}, widgets.Radio[any](1).Text("One").Element()).Element(),
			widgets.ErrRadioUncomparableValue,
		)
		checkErr("radio_uncomparable_value",
			widgets.RadioGroup[any](1, widgets.Radio[any]([]int{1}).Text("Slice").Element()).Element(),
			widgets.ErrRadioUncomparableValue,
		)

		// Exercise radioGroupEnvKey across none -> string -> int -> none transitions under Oracle.
		swapStage := core.NewState(0)
		hSwap := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				switch swapStage.Get(cx) {
				case 1:
					return widgets.RadioGroup("a", widgets.Radio("a").Text("A").Element()).Element()
				case 2:
					return widgets.RadioGroup(1, widgets.Radio(1).Text("1").Element()).Element()
				default:
					return core.Text("no-group")
				}
			}),
			dev.WithSize(160, 80),
			dev.WithVerifyIncremental(true),
		)
		defer hSwap.Close()
		for _, stage := range []int{1, 2, 0} {
			swapStage.Set(stage)
			hSwap.Frame()
			if err := hSwap.VerifyIncremental(); err != nil {
				t.Fatalf("group swap stage %d VerifyIncremental: %v", stage, err)
			}
		}
	})

	t.Run("radio_wrap_clears_inherited_ancestor_max_lines", func(t *testing.T) {
		t.Parallel()
		longText := "A long multi-word radio option label that must wrap across multiple lines cleanly"
		h := dev.NewHeadless(
			core.Div(
				widgets.RadioGroup("a",
					widgets.Radio("a").ID("rad-wrap-clear").ScopeID("rwc").Text(longText).Wrap().Element(),
					widgets.Radio("b").ID("rad-wrap-cap2").ScopeID("rw2").Text(longText).Wrap(2).Element(),
				).Element(),
			).Style(core.NewStyle().Column().Width(110).MaxLines(1).Build()),
			dev.WithSize(160, 260),
			dev.WithVerifyIncremental(true),
		)
		defer h.Close()

		clearInfo, err := dev.InspectPath(h, "rwc/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(rwc/~text[0]): %v", err)
		}
		if clearInfo.Text == nil || clearInfo.Text.Lines < 2 || clearInfo.Text.Truncated {
			t.Fatalf("Radio.Wrap() under ancestor MaxLines(1) got %+v, want Lines>=2 && !Truncated", clearInfo.Text)
		}
		capInfo, err := dev.InspectPath(h, "rw2/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(rw2/~text[0]): %v", err)
		}
		if capInfo.Text == nil || capInfo.Text.Lines != 2 || !capInfo.Text.Truncated {
			t.Fatalf("Radio.Wrap(2) got %+v, want Lines==2 && Truncated", capInfo.Text)
		}
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("checked_radio_reclick_and_space_do_not_redispatch_or_bubble", func(t *testing.T) {
		t.Parallel()
		actSel := core.NewActionOf[string]("radio.reclick", core.Mutate)
		var events []string
		spaceBubbled := 0
		selected := core.NewState("a")
		readOnly := core.NewState(false)

		app := core.NewApp()
		app.On(actSel.Handle(func(_ *core.Cx, v string) error {
			events = append(events, "action:"+v)
			return nil
		}))

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(260, 200),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Column(
					widgets.RadioGroup(selected.Get(cx),
						widgets.Radio("a").ID("rc-a").Text("Alpha").Element(),
						widgets.Radio("b").ID("rc-b").Text("Beta").Element(),
					).ReadOnly(readOnly.Get(cx)).
						OnSelect(func(_ *core.Cx, v string) {
							events = append(events, "select:"+v)
							selected.Set(v)
						}).
						Action(actSel).Element(),
				).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == core.KeySpace {
						spaceBubbled++
					}
					return false
				})
			})),
		)
		defer h.Close()

		// Clicking already-selected "a" fires neither OnSelect nor Action (D2381 / ADR-060 §4.8).
		if err := h.Click("rc-a"); err != nil {
			t.Fatalf("Click(rc-a): %v", err)
		}
		if len(events) != 0 {
			t.Fatalf("re-clicking already-selected Radio fired callbacks: %v", events)
		}

		// Pressing Space on focused already-selected "a" consumes Space without bubbling and fires 0 callbacks.
		aInfo, err := dev.Inspect(h, "rc-a")
		if err != nil {
			t.Fatalf("Inspect(rc-a): %v", err)
		}
		h.Focus(aInfo.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		if len(events) != 0 || spaceBubbled != 0 {
			t.Fatalf("Space on already-selected Radio: events=%v spaceBubbled=%d, want [] / 0", events, spaceBubbled)
		}

		// Control: clicking unselected "b" fires OnSelect -> Action and switches selection to "b".
		if err := h.Click("rc-b"); err != nil {
			t.Fatalf("Click(rc-b): %v", err)
		}
		if !slices.Equal(events, []string{"select:b", "action:b"}) {
			t.Fatalf("selecting unselected rc-b events = %v, want [select:b action:b]", events)
		}

		// Re-clicking newly selected "b" and pressing Space again both fire 0 callbacks without bubbling.
		events = nil
		if err := h.Click("rc-b"); err != nil {
			t.Fatalf("re-Click(rc-b): %v", err)
		}
		bInfo, err := dev.Inspect(h, "rc-b")
		if err != nil {
			t.Fatalf("Inspect(rc-b): %v", err)
		}
		h.Focus(bInfo.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		if len(events) != 0 || spaceBubbled != 0 {
			t.Fatalf("re-activating rc-b: events=%v spaceBubbled=%d, want [] / 0", events, spaceBubbled)
		}

		// ReadOnly on already-selected "b" also suppresses callbacks and Space bubbling.
		readOnly.Set(true)
		h.Frame()
		h.Press(core.KeySpace)
		if len(events) != 0 || spaceBubbled != 0 {
			t.Fatalf("ReadOnly Space on selected rc-b: events=%v spaceBubbled=%d, want [] / 0", events, spaceBubbled)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("indicator_click_textless_active_inheritance_and_checked_bubble_isolation", func(t *testing.T) {
		t.Parallel()
		actSel := core.NewActionOf[string]("radio.ind", core.Mutate)
		selected := core.NewState("b")
		var events []string
		parentClicks := 0
		spaceBubbled := 0
		enterBubbled := 0

		app := core.NewApp()
		app.On(actSel.Handle(func(_ *core.Cx, v string) error {
			events = append(events, "act:"+v)
			return nil
		}))

		h := dev.NewHeadlessApp(
			app,
			dev.WithSize(280, 240),
			dev.WithVerifyIncremental(true),
			dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
				return core.Div(
					widgets.RadioGroup(selected.Get(cx),
						widgets.Radio("a").ID("rad-nt-a").ScopeID("rnta").Label("Textless A").Element(),
						widgets.Radio("b").ID("rad-nt-b").ScopeID("rntb").Label("Textless B").Element(),
						widgets.Radio("c").ID("rad-lbl-c").ScopeID("rlc").Text("Labeled C").Element(),
					).OnSelect(func(_ *core.Cx, v string) {
						events = append(events, "sel:"+v)
						selected.Set(v)
					}).Action(actSel).Element(),
				).OnClick(func(*core.Cx) {
					parentClicks++
				}).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					switch ev.Key {
					case core.KeySpace:
						spaceBubbled++
					case core.KeyEnter:
						enterBubbled++
						return true
					}
					return false
				})
			})),
		)
		defer h.Close()

		th := core.LightTheme()

		// 1. Clicking already-selected textless Radio circle inside clickable parent Div:
		//    must NOT bubble click to parent, must NOT fire OnSelect/Action, and semantic toggle/activate are rejected.
		selCircle, err := dev.InspectPath(h, "rntb/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rntb/~div[0]): %v", err)
		}
		h.ClickAt(selCircle.Bounds.Center())
		if parentClicks != 0 || len(events) != 0 {
			t.Fatalf("clicking checked Radio inside clickable parent leaked: parentClicks=%d events=%v", parentClicks, events)
		}
		for _, op := range []string{"toggle", "activate"} {
			if h.PerformAction("rntb/rad-nt-b", op, "") {
				t.Fatalf("checked Radio accepted semantic %q", op)
			}
		}

		// Focused already-selected Radio: Space is consumed without bubbling, while Enter bubbles to enclosing Form/Div.
		selRoot, err := dev.InspectPath(h, "rntb/rad-nt-b")
		if err != nil {
			t.Fatalf("InspectPath(rntb/rad-nt-b): %v", err)
		}
		h.Focus(selRoot.NodeID)
		h.Frame()
		h.Press(core.KeySpace)
		h.Press(core.KeyEnter)
		if spaceBubbled != 0 || enterBubbled != 1 || len(events) != 0 {
			t.Fatalf("checked Radio keys: spaceBubbled=%d enterBubbled=%d events=%v, want 0/1/[]",
				spaceBubbled, enterBubbled, events)
		}

		// 2. Unselected textless Radio circle: PointerDown inherits :active background and PointerUp selects "a".
		unselCircle, err := dev.InspectPath(h, "rnta/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rnta/~div[0]): %v", err)
		}
		ptA := unselCircle.Bounds.Center()
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary,
			Position: ptA,
		})
		h.Frame()
		activeCircle, err := dev.InspectPath(h, "rnta/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rnta/~div[0]) active: %v", err)
		}
		wantActive := core.ColorSurfaceActive.Resolve(th)
		if activeCircle.Style.Background != wantActive {
			t.Fatalf("unselected Radio circle :active bg = %+v, want %+v", activeCircle.Style.Background, wantActive)
		}
		h.SendPointer(core.PointerEvent{
			Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID,
			Button:   core.PointerButtonPrimary,
			Position: ptA,
		})
		h.Frame()
		if selected.Peek() != "a" || !slices.Equal(events, []string{"sel:a", "act:a"}) || parentClicks != 0 {
			t.Fatalf("textless Radio circle click failed: sel=%q events=%v parentClicks=%d", selected.Peek(), events, parentClicks)
		}

		// 3. Labeled Radio: clicking circle center selects "c", then clicking "b" and label text of "c" selects "c" again.
		events = nil
		cCircle, err := dev.InspectPath(h, "rlc/~div[0]")
		if err != nil {
			t.Fatalf("InspectPath(rlc/~div[0]): %v", err)
		}
		h.ClickAt(cCircle.Bounds.Center())
		if selected.Peek() != "c" || !slices.Equal(events, []string{"sel:c", "act:c"}) {
			t.Fatalf("labeled Radio circle click failed: sel=%q events=%v", selected.Peek(), events)
		}
		h.ClickAt(selCircle.Bounds.Center())
		events = nil
		cText, err := dev.InspectPath(h, "rlc/~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(rlc/~text[0]): %v", err)
		}
		h.ClickAt(cText.Bounds.Center())
		if selected.Peek() != "c" || !slices.Equal(events, []string{"sel:c", "act:c"}) {
			t.Fatalf("labeled Radio label click failed: sel=%q events=%v", selected.Peek(), events)
		}

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}
