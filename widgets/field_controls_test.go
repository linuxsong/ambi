package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

// fieldStates drives a Field from external state so tests can flip each channel
// independently between frames without rebuilding the parent.
type fieldStates struct {
	readOnly *core.State[bool]
	disabled *core.State[bool]
	required *core.State[bool]
	errText  *core.State[string]
}

func newFieldStates() fieldStates {
	return fieldStates{
		readOnly: core.NewState(false),
		disabled: core.NewState(false),
		required: core.NewState(false),
		errText:  core.NewState(""),
	}
}

func (s fieldStates) field(cx *core.Cx, label string, control core.Element) *widgets.FieldElement {
	return widgets.Field(label, control).Note("note").
		ReadOnly(s.readOnly.Get(cx)).Disabled(s.disabled.Get(cx)).
		Required(s.required.Get(cx)).Error(s.errText.Get(cx))
}

func fieldAssertRelations(t *testing.T, n *dev.AccessibilityNode, labelled, described int, label string) {
	t.Helper()
	if len(n.LabelledBy) != labelled || len(n.DescribedBy) != described {
		t.Fatalf("%s: labelledBy=%v describedBy=%v, want %d/%d", label, n.LabelledBy, n.DescribedBy, labelled, described)
	}
}

// --- Checkbox and Switch -----------------------------------------------------

type toggleFixture struct {
	name string
	// build returns the control; count is incremented on every toggle request.
	build func(ref *core.Ref, id string, o toggleOptions, count *int) core.Element
}

type toggleOptions struct {
	text     string
	label    *string
	invalid  bool
	readOnly bool
	scope    bool
}

var toggleFixtures = []toggleFixture{
	{"Checkbox", func(ref *core.Ref, id string, o toggleOptions, count *int) core.Element {
		b := widgets.Checkbox(false).Ref(ref).ID(id).Text(o.text).Invalid(o.invalid).ReadOnly(o.readOnly).
			OnToggle(func(*core.Cx, bool) { *count++ })
		if o.label != nil {
			b.Label(*o.label)
		}
		if o.scope {
			b.ScopeID("s")
		}
		return b.Element()
	}},
	{"Switch", func(ref *core.Ref, id string, o toggleOptions, count *int) core.Element {
		b := widgets.Switch(false).Ref(ref).ID(id).Text(o.text).Invalid(o.invalid).ReadOnly(o.readOnly).
			OnToggle(func(*core.Cx, bool) { *count++ })
		if o.label != nil {
			b.Label(*o.label)
		}
		if o.scope {
			b.ScopeID("s")
		}
		return b.Element()
	}},
}

func TestCheckboxSwitchFieldIntegration(t *testing.T) {
	t.Parallel()

	for _, fx := range toggleFixtures {
		t.Run(fx.name+" field state and read only without stickiness", func(t *testing.T) {
			t.Parallel()
			st := newFieldStates()
			var toggles int
			ref := core.NewRef()
			control := fx.build(ref, "ctl", toggleOptions{scope: true}, &toggles)
			h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return st.field(cx, "Lbl", control).Element()
			}))
			defer h.Close()

			n := fieldAX(t, h, "s/ctl")
			fieldAssertRelations(t, n, 1, 1, "initial")
			if n.Invalid || n.Required || n.ReadOnly || n.Disabled {
				t.Fatalf("initial flags: %+v", n)
			}
			if err := h.Click("ctl"); err != nil || toggles != 1 {
				t.Fatalf("plain click err=%v toggles=%d", err, toggles)
			}

			st.readOnly.Set(true)
			st.required.Set(true)
			st.errText.Set("bad")
			h.Settle()
			n = fieldAX(t, h, "s/ctl")
			if !n.ReadOnly || !n.Required || !n.Invalid {
				t.Fatalf("field state not published: %+v", n)
			}
			h.Blur()
			h.Settle()
			wantDanger := core.ColorDanger.Resolve(core.LightTheme())
			box, err := dev.InspectPath(h, "s/~div[0]")
			if err != nil {
				t.Fatalf("InspectPath(s/~div[0]): %v", err)
			}
			if box.Style.BorderColor != wantDanger {
				t.Fatalf("Field.Error border = %+v, want danger %+v", box.Style.BorderColor, wantDanger)
			}
			if err := h.Click("ctl"); err != nil || toggles != 1 {
				t.Fatalf("read-only click err=%v toggles=%d, want unchanged 1", err, toggles)
			}
			h.Focus(ref.NodeID())
			h.Settle()
			if h.FocusedNode() != ref.NodeID() {
				t.Fatal("read-only control must stay focusable")
			}
			h.Press(core.KeySpace)
			if toggles != 1 {
				t.Fatalf("read-only keyboard toggle leaked: %d", toggles)
			}

			st.readOnly.Set(false)
			st.errText.Set("")
			h.Settle()
			if n = fieldAX(t, h, "s/ctl"); n.ReadOnly || n.Invalid {
				t.Fatalf("inherited state stuck after clearing: %+v", n)
			}
			if err := h.Click("ctl"); err != nil || toggles != 2 {
				t.Fatalf("click after RO true->false err=%v toggles=%d, want 2", err, toggles)
			}
			st.readOnly.Set(true)
			st.errText.Set("bad")
			h.Settle()
			if n = fieldAX(t, h, "s/ctl"); !n.ReadOnly || !n.Invalid {
				t.Fatalf("second RO/error state not published: %+v", n)
			}
			if err := h.Click("ctl"); err != nil || toggles != 2 {
				t.Fatalf("second RO click err=%v toggles=%d, want 2", err, toggles)
			}
			fieldAssertOracle(t, h)
		})

		t.Run(fx.name+" own name wins and note is always kept", func(t *testing.T) {
			t.Parallel()
			explicit, empty := "Explicit", ""
			cases := []struct {
				id string
				o  toggleOptions
			}{
				{"text", toggleOptions{text: "Own text"}},
				{"label", toggleOptions{label: &explicit}},
				{"empty", toggleOptions{label: &empty}},
			}
			var toggles int
			var kids []core.Element
			for _, c := range cases {
				kids = append(kids, widgets.Field("Field label", fx.build(core.NewRef(), c.id, c.o, &toggles)).Note("n").Element())
			}
			kids = append(kids, widgets.Field("Field label", fx.build(core.NewRef(), "unnamed", toggleOptions{}, &toggles)).Note("n").Element())
			h := fieldNewHeadless(core.Column(kids...))
			defer h.Close()
			for _, c := range cases {
				fieldAssertRelations(t, fieldAX(t, h, c.id), 0, 1, c.id)
			}
			fieldAssertRelations(t, fieldAX(t, h, "unnamed"), 1, 1, "unnamed")
		})

		t.Run(fx.name+" own state survives a plain field", func(t *testing.T) {
			t.Parallel()
			var toggles int
			h := fieldNewHeadless(widgets.Field("L", fx.build(core.NewRef(), "ctl", toggleOptions{invalid: true, readOnly: true}, &toggles)).Element())
			defer h.Close()
			if n := fieldAX(t, h, "ctl"); !n.Invalid || !n.ReadOnly || n.Required {
				t.Fatalf("own Invalid/ReadOnly must survive false field values: %+v", n)
			}
		})

		t.Run(fx.name+" disabled blocks focus and activation", func(t *testing.T) {
			t.Parallel()
			var toggles int
			ref := core.NewRef()
			h := fieldNewHeadless(widgets.Field("L", fx.build(ref, "ctl", toggleOptions{}, &toggles)).Disabled(true).Element())
			defer h.Close()
			h.Focus(ref.NodeID())
			h.Settle()
			if h.FocusedNode() == ref.NodeID() {
				t.Fatal("disabled control must refuse focus")
			}
			if err := h.Click("ctl"); err != nil || toggles != 0 {
				t.Fatalf("disabled click err=%v toggles=%d", err, toggles)
			}
			if !fieldAX(t, h, "ctl").Disabled {
				t.Fatal("disabled flag missing")
			}
		})
	}
}

// --- Slider ------------------------------------------------------------------

func TestSliderFieldInheritedReadOnlyAllInputChannels(t *testing.T) {
	t.Parallel()

	ro := core.NewState(true)
	errText := core.NewState("bad")
	val := core.NewState(float32(50))
	ref := core.NewRef()
	var changes, ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Volume", widgets.Slider(val.Get(cx), 0, 100).Step(1).Ref(ref).ID("sl").
			OnChange(func(_ *core.Cx, v float32) { changes++; val.Set(v) }).
			OnChangeEnd(func(*core.Cx, float32) { ends++ }).Element()).
			ReadOnly(ro.Get(cx)).Required(true).Error(errText.Get(cx)).Element()
	}))
	defer h.Close()

	n := fieldAX(t, h, "sl")
	if !n.ReadOnly || !n.Required || !n.Invalid || len(n.LabelledBy) != 1 {
		t.Fatalf("slider field state: %+v", n)
	}
	// Read-only: focusable, but no channel may change the value.
	h.Focus(ref.NodeID())
	h.Settle()
	if h.FocusedNode() != ref.NodeID() {
		t.Fatal("read-only slider must stay focusable")
	}
	h.Press(core.KeyRight)
	h.Press(core.KeyEnd)
	_ = h.Click("sl")
	h.Drag(core.Point{X: n.Bounds.X + 5, Y: n.Bounds.Y + n.Bounds.Height/2}, core.Point{X: n.Bounds.X + n.Bounds.Width - 5, Y: n.Bounds.Y + n.Bounds.Height/2}, 4)
	for _, act := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "10"}} {
		if h.PerformAction("sl", act[0], act[1]) {
			t.Fatalf("read-only slider accepted semantic %s", act[0])
		}
	}
	if changes != 0 || ends != 0 || val.Peek() != 50 {
		t.Fatalf("read-only slider changed: changes=%d ends=%d value=%v", changes, ends, val.Peek())
	}

	// Writable again: every channel works.
	ro.Set(false)
	errText.Set("")
	h.Settle()
	if n = fieldAX(t, h, "sl"); n.ReadOnly || n.Invalid {
		t.Fatalf("read-only/invalid state stuck: %+v", n)
	}
	h.Press(core.KeyRight)
	if val.Peek() != 51 {
		t.Fatalf("keyboard after RO true->false: value=%v", val.Peek())
	}
	if !h.PerformAction("sl", "increment", "") || val.Peek() != 52 {
		t.Fatalf("increment after RO true->false: value=%v", val.Peek())
	}
	if !h.PerformAction("sl", "decrement", "") || !h.PerformAction("sl", "set_value", "10") || val.Peek() != 10 {
		t.Fatalf("decrement/set_value after RO true->false: value=%v", val.Peek())
	}

	// Enabling RO in the middle of a drag ends it through the existing finish path.
	mid := core.Point{X: n.Bounds.X + n.Bounds.Width/2, Y: n.Bounds.Y + n.Bounds.Height/2}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: mid})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: mid})
	h.Settle()
	endsBefore := ends
	ro.Set(true)
	h.Settle()
	if ends != endsBefore+1 {
		t.Fatalf("RO during drag must finish the drag once: ends %d -> %d", endsBefore, ends)
	}
	changesBefore := changes
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: n.Bounds.X + 4, Y: mid.Y}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: n.Bounds.X + 4, Y: mid.Y}})
	h.Settle()
	if changes != changesBefore {
		t.Fatalf("pointer events after RO changed the value: %d -> %d", changesBefore, changes)
	}
	fieldAssertOracle(t, h)
}

func TestSliderFieldInheritedReadOnlyBeforeSettle(t *testing.T) {
	t.Parallel()

	ro := core.NewState(false)
	val := core.NewState(float32(50))
	ref := core.NewRef()
	var changes, ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Volume", widgets.Slider(val.Get(cx), 0, 100).Step(1).Ref(ref).ID("sl-before-settle").
			OnChange(func(_ *core.Cx, v float32) { changes++; val.Set(v) }).
			OnChangeEnd(func(*core.Cx, float32) { ends++ }).Element()).
			ReadOnly(ro.Get(cx)).Element()
	}))
	defer h.Close()

	h.Focus(ref.NodeID())
	h.Settle()
	ro.Set(true)
	h.Press(core.KeyRight)
	for _, act := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "10"}} {
		if h.PerformAction("sl-before-settle", act[0], act[1]) {
			t.Fatalf("same-frame read-only slider accepted semantic %s", act[0])
		}
	}
	n := fieldAX(t, h, "sl-before-settle")
	pt := core.Point{X: n.Bounds.X + n.Bounds.Width/2, Y: n.Bounds.Y + n.Bounds.Height/2}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	if changes != 0 || ends != 0 || val.Peek() != 50 {
		t.Fatalf("same-frame read-only slider changed: changes=%d ends=%d value=%v", changes, ends, val.Peek())
	}
	h.Settle()
	fieldAssertOracle(t, h)

	ro.Set(false)
	h.Settle()
	n = fieldAX(t, h, "sl-before-settle")
	pt = core.Point{X: n.Bounds.X + n.Bounds.Width/2, Y: n.Bounds.Y + n.Bounds.Height/2}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: pt})
	h.Settle()
	changesBefore, endsBefore := changes, ends
	ro.Set(true)
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	if changes != changesBefore || ends != endsBefore+1 {
		t.Fatalf("same-frame read-only drag cancel: changes %d -> %d, ends %d -> %d", changesBefore, changes, endsBefore, ends)
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: n.Bounds.X + n.Bounds.Width - 4, Y: pt.Y}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: n.Bounds.X + n.Bounds.Width - 4, Y: pt.Y}})
	h.Settle()
	if changes != changesBefore || ends != endsBefore+1 {
		t.Fatalf("cancelled slider drag leaked: changes %d -> %d, ends %d -> %d", changesBefore, changes, endsBefore, ends)
	}
	fieldAssertOracle(t, h)
}

// --- RadioGroup ---------------------------------------------------------------

func TestRadioGroupFieldIntegration(t *testing.T) {
	t.Parallel()

	st := newFieldStates()
	sel := core.NewState("a")
	raRef, rbRef := core.NewRef(), core.NewRef()
	var innerToggles int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return st.field(cx, "Choice", widgets.RadioGroup(sel.Get(cx),
			widgets.Radio("a").Text("A").Ref(raRef).ID("ra").Element(),
			widgets.Radio("b").Text("B").Ref(rbRef).ID("rb").Element(),
			core.Div(widgets.Checkbox(false).ID("inner-cb").Text("inner").OnToggle(func(*core.Cx, bool) { innerToggles++ }).Element()),
		).ID("rg").OnSelect(func(_ *core.Cx, v string) { sel.Set(v) }).Element()).Element()
	}))
	defer h.Close()

	group := fieldAX(t, h, "rg")
	fieldAssertRelations(t, group, 1, 1, "group")
	for _, id := range []string{"ra", "rb", "inner-cb"} {
		fieldAssertRelations(t, fieldAX(t, h, id), 0, 0, id)
		if fieldAX(t, h, id).Required {
			t.Fatalf("%s must not receive Required", id)
		}
	}

	st.required.Set(true)
	st.errText.Set("pick one")
	st.readOnly.Set(true)
	h.Settle()
	group = fieldAX(t, h, "rg")
	if !group.Required || !group.Invalid || !group.ReadOnly {
		t.Fatalf("group field state: %+v", group)
	}
	for _, id := range []string{"ra", "rb", "inner-cb"} {
		n := fieldAX(t, h, id)
		fieldAssertRelations(t, n, 0, 0, id)
		if n.Required || !n.ReadOnly {
			t.Fatalf("%s: required=%v readOnly=%v, want false/true", id, n.Required, n.ReadOnly)
		}
	}
	if fieldAX(t, h, "inner-cb").Invalid {
		t.Fatal("custom child must not inherit the field's Invalid")
	}

	// Read-only keeps the roving stop focusable but blocks selection and toggling.
	h.Press(core.KeyTab)
	if h.FocusedNode() != raRef.NodeID() {
		t.Fatalf("roving stop = %v, want selected radio %v", h.FocusedNode(), raRef.NodeID())
	}
	_ = h.Click("rb")
	_ = h.Click("inner-cb")
	if sel.Peek() != "a" || innerToggles != 0 {
		t.Fatalf("read-only group changed: selected=%q innerToggles=%d", sel.Peek(), innerToggles)
	}
	st.readOnly.Set(false)
	h.Settle()
	_ = h.Click("rb")
	_ = h.Click("inner-cb")
	if sel.Peek() != "b" || innerToggles != 1 {
		t.Fatalf("writable group: selected=%q innerToggles=%d", sel.Peek(), innerToggles)
	}

	// Disabled flows through the node tree to every option and custom child.
	st.disabled.Set(true)
	h.Settle()
	for _, id := range []string{"ra", "rb", "inner-cb"} {
		if !fieldAX(t, h, id).Disabled {
			t.Fatalf("%s must be disabled", id)
		}
	}
	_ = h.Click("ra")
	if sel.Peek() != "b" {
		t.Fatalf("disabled group selected %q", sel.Peek())
	}
	fieldAssertOracle(t, h)
}

// --- RangeSlider --------------------------------------------------------------

func TestRangeSliderFieldInheritedReadOnlyMidDrag(t *testing.T) {
	t.Parallel()

	ro := core.NewState(true)
	errText := core.NewState("bad")
	lo, hi := core.NewState(float32(20)), core.NewState(float32(80))
	var changes, ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Range", widgets.RangeSlider(lo.Get(cx), hi.Get(cx), 0, 100).Step(1).ID("rs").
			OnChange(func(_ *core.Cx, s, e float32) { changes++; lo.Set(s); hi.Set(e) }).
			OnChangeEnd(func(*core.Cx, float32, float32) { ends++ }).Element()).
			Note("n").ReadOnly(ro.Get(cx)).Required(true).Error(errText.Get(cx)).Element()
	}))
	defer h.Close()

	root := fieldAX(t, h, "rs")
	fieldAssertRelations(t, root, 1, 1, "root")
	if !root.Required || !root.ReadOnly || !root.Invalid {
		t.Fatalf("root state: %+v", root)
	}
	for _, id := range []string{"rs-start", "rs-end"} {
		n := fieldAX(t, h, id)
		fieldAssertRelations(t, n, 0, 0, id)
		if n.Required || n.Label == "" || !n.ReadOnly || !n.Invalid {
			t.Fatalf("%s: required=%v label=%q readOnly=%v invalid=%v", id, n.Required, n.Label, n.ReadOnly, n.Invalid)
		}
	}

	// Read-only: focus via Tab works, every write channel is inert.
	h.Press(core.KeyTab)
	h.Press(core.KeyRight)
	_ = h.Click("rs")
	for _, id := range []string{"rs-start", "rs-end"} {
		for _, act := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "40"}} {
			if h.PerformAction(id, act[0], act[1]) {
				t.Fatalf("read-only %s accepted %s", id, act[0])
			}
		}
	}
	if changes != 0 || lo.Peek() != 20 || hi.Peek() != 80 {
		t.Fatalf("read-only range changed: changes=%d [%v,%v]", changes, lo.Peek(), hi.Peek())
	}

	ro.Set(false)
	errText.Set("")
	h.Settle()
	root = fieldAX(t, h, "rs")
	if root.ReadOnly || root.Invalid {
		t.Fatalf("range root state stuck after clearing: %+v", root)
	}
	for _, id := range []string{"rs-start", "rs-end"} {
		if n := fieldAX(t, h, id); n.ReadOnly || n.Invalid {
			t.Fatalf("%s state stuck after clearing: %+v", id, n)
		}
	}
	h.Press(core.KeyTab)
	h.Press(core.KeyRight)
	if changes == 0 {
		t.Fatal("keyboard must work after RO true->false")
	}
	if !h.PerformAction("rs-start", "increment", "") || !h.PerformAction("rs-end", "decrement", "") || !h.PerformAction("rs-start", "set_value", "10") {
		t.Fatal("semantic actions must work after RO true->false")
	}

	// RO in the middle of a drag terminates it through the existing finish path.
	root = fieldAX(t, h, "rs")
	y := root.Bounds.Y + root.Bounds.Height/2
	from := core.Point{X: root.Bounds.X + root.Bounds.Width*0.1, Y: y}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: from})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: from})
	h.Settle()
	endsBefore := ends
	ro.Set(true)
	h.Settle()
	if ends != endsBefore+1 {
		t.Fatalf("RO during drag must finish the drag once: ends %d -> %d", endsBefore, ends)
	}
	changesBefore := changes
	to := core.Point{X: root.Bounds.X + root.Bounds.Width*0.5, Y: y}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: to})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: to})
	h.Settle()
	if changes != changesBefore {
		t.Fatalf("pointer events after RO changed the range: %d -> %d", changesBefore, changes)
	}
	fieldAssertOracle(t, h)
}

func TestRangeSliderFieldInheritedReadOnlyBeforeSettle(t *testing.T) {
	t.Parallel()

	ro := core.NewState(false)
	lo, hi := core.NewState(float32(20)), core.NewState(float32(80))
	var changes, ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Range", widgets.RangeSlider(lo.Get(cx), hi.Get(cx), 0, 100).Step(1).ID("rs-before-settle").
			OnChange(func(_ *core.Cx, s, e float32) { changes++; lo.Set(s); hi.Set(e) }).
			OnChangeEnd(func(*core.Cx, float32, float32) { ends++ }).Element()).
			ReadOnly(ro.Get(cx)).Element()
	}))
	defer h.Close()

	h.Press(core.KeyTab)
	h.Settle()
	ro.Set(true)
	h.Press(core.KeyRight)
	for _, id := range []string{"rs-before-settle-start", "rs-before-settle-end"} {
		for _, act := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "40"}} {
			if h.PerformAction(id, act[0], act[1]) {
				t.Fatalf("same-frame read-only %s accepted %s", id, act[0])
			}
		}
	}
	n := fieldAX(t, h, "rs-before-settle")
	pt := core.Point{X: n.Bounds.X + n.Bounds.Width/2, Y: n.Bounds.Y + n.Bounds.Height/2}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	if changes != 0 || ends != 0 || lo.Peek() != 20 || hi.Peek() != 80 {
		t.Fatalf("same-frame read-only range changed: changes=%d ends=%d range=[%v,%v]", changes, ends, lo.Peek(), hi.Peek())
	}
	h.Settle()
	fieldAssertOracle(t, h)

	ro.Set(false)
	h.Settle()
	n = fieldAX(t, h, "rs-before-settle")
	pt = core.Point{X: n.Bounds.X + n.Bounds.Width*0.1, Y: n.Bounds.Y + n.Bounds.Height/2}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Primary: true, Position: pt})
	h.Settle()
	changesBefore, endsBefore := changes, ends
	ro.Set(true)
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: pt})
	if changes != changesBefore || ends != endsBefore+1 {
		t.Fatalf("same-frame read-only range drag cancel: changes %d -> %d, ends %d -> %d", changesBefore, changes, endsBefore, ends)
	}
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: n.Bounds.X + n.Bounds.Width*0.9, Y: pt.Y}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: n.Bounds.X + n.Bounds.Width*0.9, Y: pt.Y}})
	h.Settle()
	if changes != changesBefore || ends != endsBefore+1 {
		t.Fatalf("cancelled range drag leaked: changes %d -> %d, ends %d -> %d", changesBefore, changes, endsBefore, ends)
	}
	fieldAssertOracle(t, h)
}

// --- SegmentedControl ---------------------------------------------------------

func TestSegmentedFieldIntegration(t *testing.T) {
	t.Parallel()

	for _, multi := range []bool{false, true} {
		name := "single"
		if multi {
			name = "multi"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := newFieldStates()
			picked := core.NewState("a")
			active := core.NewState(",a,")
			var selects int
			iconRec := &fieldProbeRec{}
			icon := core.Func(func(cx *core.Cx) core.Element {
				iconRec.ctx = widgets.ReadFieldContext(cx)
				iconRec.buildRO = widgets.InheritedReadOnly(cx)
				return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
			})
			seg := widgets.SegmentedControl(picked.Peek()).ID("seg").Add(
				widgets.Segment("a", "A").ID("seg-a").Icon(icon),
				widgets.Segment("b", "B").ID("seg-b"),
			)
			if multi {
				seg = widgets.SegmentedControl("").ID("seg").SelectedKeys([]string{"a"}).Add(
					widgets.Segment("a", "A").ID("seg-a").Icon(icon),
					widgets.Segment("b", "B").ID("seg-b"),
				).OnToggle(func(*core.Cx, string, bool) { selects++; active.Set(",b,") })
			} else {
				seg.OnSelect(func(_ *core.Cx, k string) { selects++; picked.Set(k) })
			}
			control := seg.Element()
			h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
				return st.field(cx, "View", control).Element()
			}))
			defer h.Close()

			root := fieldAX(t, h, "seg")
			wantRole := core.RoleRadioGroup
			if multi {
				wantRole = core.RoleGroup
			}
			if root.Role != wantRole {
				t.Fatalf("root role = %v, want %v", root.Role, wantRole)
			}
			fieldAssertRelations(t, root, 1, 1, "root")
			for _, id := range []string{"seg-a", "seg-b"} {
				n := fieldAX(t, h, id)
				fieldAssertRelations(t, n, 0, 0, id)
				if n.Required || n.Invalid {
					t.Fatalf("%s must not receive Required/Invalid: %+v", id, n)
				}
			}
			if iconRec.ctx != (widgets.FieldContext{}) {
				t.Fatalf("custom icon context = %+v, want zero (root clears once)", iconRec.ctx)
			}

			st.required.Set(true)
			st.errText.Set("bad")
			st.readOnly.Set(true)
			h.Settle()
			root = fieldAX(t, h, "seg")
			if !root.Required || !root.Invalid || !root.ReadOnly {
				t.Fatalf("root state: %+v", root)
			}
			for _, id := range []string{"seg-a", "seg-b"} {
				if n := fieldAX(t, h, id); n.Invalid || n.Required || !n.ReadOnly {
					t.Fatalf("%s: %+v, want only inherited ReadOnly", id, n)
				}
			}
			if !iconRec.buildRO || iconRec.ctx != (widgets.FieldContext{}) {
				t.Fatalf("icon: ro=%v ctx=%+v", iconRec.buildRO, iconRec.ctx)
			}

			_ = h.Click("seg-b")
			if selects != 0 {
				t.Fatalf("read-only segmented control selected %d times", selects)
			}
			st.readOnly.Set(false)
			st.errText.Set("")
			h.Settle()
			if n := fieldAX(t, h, "seg-b"); n.ReadOnly {
				t.Fatal("inherited read-only stuck on segment")
			}
			if n := fieldAX(t, h, "seg"); n.ReadOnly || n.Invalid {
				t.Fatalf("inherited state stuck after clearing: %+v", n)
			}
			_ = h.Click("seg-b")
			if selects != 1 {
				t.Fatalf("writable segmented control selects = %d, want 1 (no RO stickiness)", selects)
			}
			st.readOnly.Set(true)
			st.errText.Set("bad")
			h.Settle()
			if n := fieldAX(t, h, "seg"); !n.ReadOnly || !n.Invalid {
				t.Fatalf("second RO/error root state: %+v", n)
			}
			_ = h.Click("seg-b")
			if selects != 1 {
				t.Fatalf("second RO segmented control selected %d times, want 1", selects)
			}

			st.disabled.Set(true)
			h.Settle()
			_ = h.Click("seg-a")
			if selects != 1 {
				t.Fatalf("disabled segmented control selected: %d", selects)
			}
			fieldAssertOracle(t, h)
		})
	}
}

// --- dynamic tree -------------------------------------------------------------

func TestFieldDynamicTreeOracleAndHotStructures(t *testing.T) {
	t.Parallel()

	st := newFieldStates()
	horizontal := core.NewState(false)
	order := core.NewState("abc")
	mounted := core.NewState(true)
	refs := map[string]*core.Ref{}
	for _, k := range []string{"a", "b", "c"} {
		refs[k] = core.NewRef()
	}
	val, lo, hi := core.NewState(float32(30)), core.NewState(float32(10)), core.NewState(float32(60))
	sel := core.NewState("x")
	builders := map[string]func(*core.Cx, string) core.Element{
		"a": func(cx *core.Cx, id string) core.Element {
			return widgets.Checkbox(false).ID(id).Element()
		},
		"b": func(cx *core.Cx, id string) core.Element {
			return widgets.Slider(val.Get(cx), 0, 100).ID(id).OnChange(func(_ *core.Cx, v float32) { val.Set(v) }).Element()
		},
		"c": func(cx *core.Cx, id string) core.Element {
			return widgets.RadioGroup(sel.Get(cx), widgets.Radio("x").Text("X").Element(), widgets.Radio("y").Text("Y").Element()).
				ID(id).OnSelect(func(_ *core.Cx, v string) { sel.Set(v) }).Element()
		},
	}
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		var kids []core.Element
		for _, r := range order.Get(cx) {
			k := string(r)
			if k == "c" && !mounted.Get(cx) {
				continue
			}
			kids = append(kids, st.field(cx, "Label "+k, builders[k](cx, "ctl-"+k)).
				Horizontal(horizontal.Get(cx)).Key(k).Ref(refs[k]).Element())
		}
		kids = append(kids, widgets.Field("Range", widgets.RangeSlider(lo.Get(cx), hi.Get(cx), 0, 100).ID("ctl-r").Element()).
			ReadOnly(st.readOnly.Get(cx)).Element())
		return core.Column(kids...)
	}))
	defer h.Close()
	fieldAssertOracle(t, h)

	steps := []func(){
		func() { st.errText.Set("bad") },
		func() { st.disabled.Set(true) },
		func() { st.readOnly.Set(true) },
		func() { st.required.Set(true) },
		func() { horizontal.Set(true) },
		func() { order.Set("cab") },
		func() { mounted.Set(false) },
		func() { order.Set("bac") },
		func() { mounted.Set(true) },
		func() { st.disabled.Set(false); st.readOnly.Set(false) },
		func() { st.errText.Set(""); st.required.Set(false); horizontal.Set(false) },
	}
	for i, step := range steps {
		step()
		h.Settle()
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("step %d: VerifyIncremental: %v", i, err)
		}
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}
