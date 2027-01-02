package widgets_test

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

// --- shared fixtures for the Field test files --------------------------------

// fieldAX returns the accessibility node with the explicit id, failing the test
// when it is missing.
func fieldAX(t *testing.T, h *dev.Headless, id string) *dev.AccessibilityNode {
	t.Helper()
	n := h.AccessibilityTree().Find(id)
	if n == nil {
		t.Fatalf("accessibility node %q not found", id)
	}
	return n
}

// fieldTargets resolves the accessibility nodes a relation list points at.
func fieldTargets(t *testing.T, h *dev.Headless, ids []string) []*dev.AccessibilityNode {
	t.Helper()
	out := make([]*dev.AccessibilityNode, 0, len(ids))
	for _, id := range ids {
		n := h.AccessibilityTree().Find(id)
		if n == nil {
			t.Fatalf("relation target %q missing from accessibility tree", id)
		}
		out = append(out, n)
	}
	return out
}

func fieldNewHeadless(root core.Element, opts ...dev.HeadlessOption) *dev.Headless {
	opts = append([]dev.HeadlessOption{dev.WithSize(480, 360), dev.WithVerifyIncremental(true)}, opts...)
	return dev.NewHeadless(root, opts...)
}

func fieldAssertOracle(t *testing.T, h *dev.Headless) {
	t.Helper()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func fieldAllLabels(n *dev.AccessibilityNode, out *[]string) {
	if n == nil {
		return
	}
	*out = append(*out, n.Label)
	for _, ch := range n.Children {
		fieldAllLabels(ch, out)
	}
}

// --- label, note, error ------------------------------------------------------

func TestFieldLabelNoteErrorLifecycleAndRequiredStar(t *testing.T) {
	t.Parallel()

	label := core.NewState("Name")
	note := core.NewState("Helper")
	errText := core.NewState("")
	required := core.NewState(false)
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field(label.Get(cx), widgets.Checkbox(false).ID("ctl").Element()).
			Note(note.Get(cx)).Error(errText.Get(cx)).Required(required.Get(cx)).Element()
	}))
	defer h.Close()

	ctl := fieldAX(t, h, "ctl")
	if len(ctl.LabelledBy) != 1 || len(ctl.DescribedBy) != 1 || ctl.Label != "Name" || ctl.Description != "Helper" {
		t.Fatalf("initial ctl = labelledBy %v describedBy %v label %q description %q", ctl.LabelledBy, ctl.DescribedBy, ctl.Label, ctl.Description)
	}
	labelID, noteID := ctl.LabelledBy[0], ctl.DescribedBy[0]
	if n := fieldTargets(t, h, ctl.LabelledBy)[0]; n.Label != "Name" {
		t.Fatalf("label node text = %q, want Name", n.Label)
	}

	// Error replaces the note in the same node and implies Invalid.
	errText.Set("Too short")
	h.Settle()
	ctl = fieldAX(t, h, "ctl")
	if !ctl.Invalid || ctl.Description != "Too short" || !slices.Equal(ctl.DescribedBy, []string{noteID}) {
		t.Fatalf("error state = invalid %v description %q describedBy %v, want same note node %q", ctl.Invalid, ctl.Description, ctl.DescribedBy, noteID)
	}
	errText.Set("")
	h.Settle()
	ctl = fieldAX(t, h, "ctl")
	if ctl.Invalid || ctl.Description != "Helper" || !slices.Equal(ctl.DescribedBy, []string{noteID}) {
		t.Fatalf("back to note = invalid %v description %q describedBy %v", ctl.Invalid, ctl.Description, ctl.DescribedBy)
	}

	// The required star is decorative: it is hidden from the semantic tree and
	// never becomes part of the label text.
	required.Set(true)
	h.Settle()
	ctl = fieldAX(t, h, "ctl")
	if !ctl.Required || ctl.Label != "Name" || !slices.Equal(ctl.LabelledBy, []string{labelID}) {
		t.Fatalf("required = %v label %q labelledBy %v", ctl.Required, ctl.Label, ctl.LabelledBy)
	}
	var all []string
	fieldAllLabels(h.AccessibilityTree(), &all)
	for _, l := range all {
		if strings.Contains(l, "*") {
			t.Fatalf("decorative star leaked into the accessibility tree: %q", l)
		}
	}

	// Both texts empty: node and relation disappear together.
	note.Set("")
	h.Settle()
	ctl = fieldAX(t, h, "ctl")
	if len(ctl.DescribedBy) != 0 || ctl.Description != "" {
		t.Fatalf("no note: describedBy %v description %q", ctl.DescribedBy, ctl.Description)
	}

	// Empty label: no label node and no relation.
	label.Set("")
	h.Settle()
	ctl = fieldAX(t, h, "ctl")
	if len(ctl.LabelledBy) != 0 || ctl.Label != "" {
		t.Fatalf("no label: labelledBy %v label %q", ctl.LabelledBy, ctl.Label)
	}
	fieldAssertOracle(t, h)

	// .Label overrides the constructor argument, including with an explicit empty value.
	h2 := fieldNewHeadless(core.Column(
		widgets.Field("A", widgets.Checkbox(false).ID("c1").Element()).Label("B").Element(),
		widgets.Field("A", widgets.Checkbox(false).ID("c2").Element()).Label("").Element(),
	))
	defer h2.Close()
	if n := fieldAX(t, h2, "c1"); n.Label != "B" {
		t.Fatalf("Label override = %q, want B", n.Label)
	}
	if n := fieldAX(t, h2, "c2"); len(n.LabelledBy) != 0 {
		t.Fatalf("explicit empty label must not bind a relation: %v", n.LabelledBy)
	}
}

// --- layout ------------------------------------------------------------------

func TestFieldLayoutAndLabelWidth(t *testing.T) {
	t.Parallel()

	const gap = 12
	horizontal := core.NewState(false)
	disabled := core.NewState(false)
	labelWidth := core.NewState(float32(0))
	setWidth := core.NewState(false)
	label := core.NewState("Name")
	ctlRef := core.NewRef()
	var labelRef *core.Ref
	control := core.Func(func(cx *core.Cx) core.Element {
		labelRef = widgets.ReadFieldContext(cx).LabelRef
		return widgets.Checkbox(false).Ref(ctlRef).ID("ctl").Element()
	})
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		f := widgets.Field(label.Get(cx), control).
			ID("field").Horizontal(horizontal.Get(cx)).Disabled(disabled.Get(cx))
		if setWidth.Get(cx) {
			f.LabelWidth(labelWidth.Get(cx))
		}
		return f.Element()
	}))
	t.Cleanup(h.Close)

	ctlNode := ctlRef.NodeID()
	offset := func() float32 {
		return fieldAX(t, h, "ctl").Bounds.X - fieldAX(t, h, "field").Bounds.X
	}

	root, ctl := fieldAX(t, h, "field"), fieldAX(t, h, "ctl")
	lab := fieldTargets(t, h, ctl.LabelledBy)[0]
	if ctl.Bounds.Y < lab.Bounds.Y+lab.Bounds.Height || ctl.Bounds.X != root.Bounds.X {
		t.Fatalf("vertical layout: label %+v control %+v root %+v", lab.Bounds, ctl.Bounds, root.Bounds)
	}
	labelInfo := func() dev.InspectInfo {
		t.Helper()
		ctl := fieldAX(t, h, "ctl")
		if len(ctl.LabelledBy) != 1 {
			t.Fatalf("label relations = %v, want one", ctl.LabelledBy)
		}
		target := fieldTargets(t, h, ctl.LabelledBy)[0]
		if target.Label != label.Get(nil) || labelRef == nil {
			t.Fatalf("label target = %+v, labelRef = %p", target, labelRef)
		}
		info, err := dev.InspectPath(h, "~text[0]")
		if err != nil {
			t.Fatalf("InspectPath(label): %v", err)
		}
		if info.NodeID != labelRef.NodeID() {
			t.Fatalf("label NodeID = %v, FieldContext LabelRef = %v", info.NodeID, labelRef.NodeID())
		}
		return info
	}
	labelNodeID := labelInfo().NodeID

	// Focus and node identity survive every orientation switch.
	h.Focus(ctlNode)
	h.Settle()
	horizontal.Set(true)
	h.Settle()
	if got := offset(); got != 120+gap {
		t.Fatalf("default horizontal offset = %v, want %v", got, 120+gap)
	}
	if ctlRef.NodeID() != ctlNode || h.FocusedNode() != ctlNode {
		t.Fatalf("control remounted or lost focus: node %v->%v focus %v", ctlNode, ctlRef.NodeID(), h.FocusedNode())
	}
	if got := labelInfo().NodeID; got != labelNodeID {
		t.Fatalf("label remounted after vertical->horizontal: %v -> %v", labelNodeID, got)
	}

	setWidth.Set(true)
	for _, tc := range []struct {
		px   float32
		want float32
	}{
		{200, 200},
		{0, 120},
		{-5, 120},
		{float32(math.NaN()), 120},
		{float32(math.Inf(1)), 120},
		{float32(math.Inf(-1)), 120},
	} {
		labelWidth.Set(tc.px)
		h.Settle()
		if got := offset(); got != tc.want+gap {
			t.Fatalf("LabelWidth(%v): offset = %v, want %v", tc.px, got, tc.want+gap)
		}
	}

	// Disabled opacity belongs to the single label Row in both orientations.
	disabled.Set(true)
	h.Settle()
	if got := labelInfo().Style.EffectiveOpacity; got != 0.5 {
		t.Fatalf("disabled horizontal label opacity = %v, want 0.5", got)
	}
	horizontal.Set(false)
	h.Settle()
	if info := labelInfo(); info.NodeID != labelNodeID || info.Style.EffectiveOpacity != 0.5 {
		t.Fatalf("disabled vertical label = NodeID %v opacity %v, want %v / 0.5", info.NodeID, info.Style.EffectiveOpacity, labelNodeID)
	}
	disabled.Set(false)
	horizontal.Set(true)
	h.Settle()
	h.Focus(ctlNode)
	h.Settle()
	if got := labelInfo().NodeID; got != labelNodeID {
		t.Fatalf("label remounted after horizontal->vertical->horizontal: %v -> %v", labelNodeID, got)
	}

	// An empty label keeps the empty left slot when horizontal and collapses when vertical.
	label.Set("")
	labelWidth.Set(90)
	h.Settle()
	if got := offset(); got != 90+gap {
		t.Fatalf("empty label horizontal offset = %v, want %v", got, 90+gap)
	}
	horizontal.Set(false)
	h.Settle()
	root, ctl = fieldAX(t, h, "field"), fieldAX(t, h, "ctl")
	if ctl.Bounds.Y != root.Bounds.Y || ctl.Bounds.X != root.Bounds.X {
		t.Fatalf("empty vertical label must not reserve space: root %+v control %+v", root.Bounds, ctl.Bounds)
	}
	if ctlRef.NodeID() != ctlNode || h.FocusedNode() != ctlNode {
		t.Fatalf("control remounted or lost focus after round trip: %v focus %v", ctlRef.NodeID(), h.FocusedNode())
	}
	fieldAssertOracle(t, h)

	t.Run("control slot normalization", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			control core.Element
			errs    bool
		}{
			{"nil control", nil, false},
			{"false When", core.When(false, widgets.Checkbox(false).Element()), false},
		} {
			h := fieldNewHeadless(widgets.Field("Only label", tc.control).Note("n").ID("f").Element())
			if got := len(h.Errors()) > 0; got != tc.errs {
				t.Errorf("%s: errors = %v, want error=%v", tc.name, h.Errors(), tc.errs)
			}
			if !tc.errs && h.AccessibilityTree().Find("f") == nil {
				t.Errorf("%s: field root missing", tc.name)
			}
			h.Close()
		}
	})

	t.Run("multi element control is rejected deterministically", func(t *testing.T) {
		t.Parallel()
		defer func() {
			err, ok := recover().(error)
			if !ok || !strings.Contains(err.Error(), "multi-element") {
				t.Fatalf("panic = %v, want the multi-element single-slot error", err)
			}
		}()
		h := fieldNewHeadless(widgets.Field("L", core.Fragment(widgets.Checkbox(false).Element(), widgets.Checkbox(false).Element())).Element())
		h.Close()
	})

	t.Run("control size keeps the structure", func(t *testing.T) {
		t.Parallel()
		for _, sz := range []core.ControlSize{core.ControlSizeCompact, core.ControlSizeRegular} {
			h := fieldNewHeadless(core.WithControlSize(sz, widgets.Field("L", widgets.Checkbox(false).ID("ctl").Element()).
				Horizontal(true).ID("f").Element()))
			root, ctl := fieldAX(t, h, "f"), fieldAX(t, h, "ctl")
			if got := ctl.Bounds.X - root.Bounds.X; got != 120+gap {
				t.Errorf("size %v: offset = %v, want %v", sz, got, 120+gap)
			}
			h.Close()
		}
	})
}

func TestFieldTextScaleLayout(t *testing.T) {
	t.Parallel()

	horizontal := core.NewState(false)
	ctlRef := core.NewRef()
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Name", widgets.Checkbox(false).Ref(ctlRef).ID("ctl").Element()).
			ID("field").Horizontal(horizontal.Get(cx)).Element()
	}))
	defer h.Close()

	ctlNode := ctlRef.NodeID()
	beforeField := fieldAX(t, h, "field")
	beforeCtl := fieldAX(t, h, "ctl")
	beforeLabel := fieldTargets(t, h, beforeCtl.LabelledBy)[0]
	h.SetSystemPreferences(core.SystemPreferences{TextScale: 1.5})
	h.Settle()

	scaledField := fieldAX(t, h, "field")
	scaledCtl := fieldAX(t, h, "ctl")
	scaledLabel := fieldTargets(t, h, scaledCtl.LabelledBy)[0]
	if scaledLabel.Bounds.Height <= beforeLabel.Bounds.Height || scaledCtl.Bounds.Y <= beforeCtl.Bounds.Y || scaledField.Bounds.Height <= beforeField.Bounds.Height {
		t.Fatalf("TextScale did not expand vertical layout: before field=%+v label=%+v control=%+v, after field=%+v label=%+v control=%+v",
			beforeField.Bounds, beforeLabel.Bounds, beforeCtl.Bounds, scaledField.Bounds, scaledLabel.Bounds, scaledCtl.Bounds)
	}
	horizontal.Set(true)
	h.Settle()
	scaledField = fieldAX(t, h, "field")
	scaledCtl = fieldAX(t, h, "ctl")
	if got := scaledCtl.Bounds.X - scaledField.Bounds.X; got != 120+12 {
		t.Fatalf("TextScale horizontal offset = %v, want %v", got, 120+12)
	}
	if ctlRef.NodeID() != ctlNode {
		t.Fatalf("TextScale/orientation switch remounted control: %v -> %v", ctlNode, ctlRef.NodeID())
	}
	fieldAssertOracle(t, h)
}

func TestFieldOrientationSwitchDuringSliderDrag(t *testing.T) {
	t.Parallel()

	horizontal := core.NewState(false)
	value := core.NewState(float32(20))
	ref := core.NewRef()
	var ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Volume", widgets.Slider(value.Get(cx), 0, 100).Step(1).Ref(ref).ID("slider").
			OnChange(func(_ *core.Cx, v float32) { value.Set(v) }).
			OnChangeEnd(func(*core.Cx, float32) { ends++ }).Element()).
			Horizontal(horizontal.Get(cx)).Element()
	}))
	defer h.Close()

	nodeID := ref.NodeID()
	pointAt := func(fraction float32) core.Point {
		bounds := fieldAX(t, h, "slider").Bounds
		return core.Point{X: bounds.X + 8 + (bounds.Width-16)*fraction, Y: bounds.Y + bounds.Height/2}
	}
	send := func(phase core.PointerPhase, at core.Point) {
		t.Helper()
		h.SendPointer(core.PointerEvent{
			Phase: phase, Type: core.PointerMouse, PointerID: core.MousePointerID, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: at,
		})
		h.Settle()
	}

	send(core.PointerDown, pointAt(0.3))
	if value.Peek() != 30 {
		t.Fatalf("initial drag value = %v, want 30", value.Peek())
	}
	horizontal.Set(true)
	h.Settle()
	if ends != 0 || ref.NodeID() != nodeID {
		t.Fatalf("horizontal switch interrupted drag: ends=%d node %v -> %v", ends, nodeID, ref.NodeID())
	}
	send(core.PointerMove, pointAt(0.55))
	if value.Peek() != 55 {
		t.Fatalf("move after horizontal switch = %v, want 55", value.Peek())
	}
	horizontal.Set(false)
	h.Settle()
	if ends != 0 || ref.NodeID() != nodeID {
		t.Fatalf("vertical switch interrupted drag: ends=%d node %v -> %v", ends, nodeID, ref.NodeID())
	}
	send(core.PointerMove, pointAt(0.75))
	send(core.PointerUp, pointAt(0.75))
	if value.Peek() != 75 || ends != 1 {
		t.Fatalf("drag completion value=%v ends=%d, want 75/1", value.Peek(), ends)
	}
	fieldAssertOracle(t, h)
}

func TestFieldOrientationSwitchDuringRangeSliderDrag(t *testing.T) {
	t.Parallel()

	horizontal := core.NewState(false)
	low, high := core.NewState(float32(20)), core.NewState(float32(80))
	ref := core.NewRef()
	var ends int
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		return widgets.Field("Range", widgets.RangeSlider(low.Get(cx), high.Get(cx), 0, 100).Step(1).Ref(ref).ID("range").
			OnChange(func(_ *core.Cx, lo, hi float32) { low.Set(lo); high.Set(hi) }).
			OnChangeEnd(func(*core.Cx, float32, float32) { ends++ }).Element()).
			Horizontal(horizontal.Get(cx)).Element()
	}))
	defer h.Close()

	nodeID := ref.NodeID()
	pointAt := func(fraction float32) core.Point {
		bounds := fieldAX(t, h, "range").Bounds
		return core.Point{X: bounds.X + 8 + (bounds.Width-16)*fraction, Y: bounds.Y + bounds.Height/2}
	}
	send := func(phase core.PointerPhase, at core.Point) {
		t.Helper()
		h.SendPointer(core.PointerEvent{
			Phase: phase, Type: core.PointerMouse, PointerID: core.MousePointerID, Primary: true,
			Button: core.PointerButtonPrimary, Buttons: core.PointerButtonsPrimary, Position: at,
		})
		h.Settle()
	}

	send(core.PointerDown, pointAt(0.2))
	send(core.PointerMove, pointAt(0.35))
	if low.Peek() != 35 || high.Peek() != 80 {
		t.Fatalf("initial drag range = [%v,%v], want [35,80]", low.Peek(), high.Peek())
	}
	horizontal.Set(true)
	h.Settle()
	if ends != 0 || ref.NodeID() != nodeID {
		t.Fatalf("horizontal switch interrupted range drag: ends=%d node %v -> %v", ends, nodeID, ref.NodeID())
	}
	send(core.PointerMove, pointAt(0.5))
	if low.Peek() != 50 || high.Peek() != 80 {
		t.Fatalf("move after horizontal switch = [%v,%v], want [50,80]", low.Peek(), high.Peek())
	}
	horizontal.Set(false)
	h.Settle()
	if ends != 0 || ref.NodeID() != nodeID {
		t.Fatalf("vertical switch interrupted range drag: ends=%d node %v -> %v", ends, nodeID, ref.NodeID())
	}
	send(core.PointerMove, pointAt(0.65))
	send(core.PointerUp, pointAt(0.65))
	if low.Peek() != 65 || high.Peek() != 80 || ends != 1 {
		t.Fatalf("range drag completion = [%v,%v] ends=%d, want [65,80]/1", low.Peek(), high.Peek(), ends)
	}
	fieldAssertOracle(t, h)
}

// --- overlay and clear -------------------------------------------------------

func TestFieldOverlayAndClear(t *testing.T) {
	t.Parallel()

	inherited := &fieldProbeRec{}
	cleared := &fieldProbeRec{}
	overlay := func(rec *fieldProbeRec, clearCtx bool) core.Element {
		ov := core.Overlay(core.OverlaySpec{
			Position: &core.Point{X: 50, Y: 50},
			Content: func(*core.Cx) core.Element {
				return core.Func(func(cx *core.Cx) core.Element {
					rec.ctx = widgets.ReadFieldContext(cx)
					rec.buildRO = widgets.InheritedReadOnly(cx)
					return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
				})
			},
		})
		if clearCtx {
			return widgets.ClearFieldContext(ov)
		}
		return ov
	}
	h := fieldNewHeadless(widgets.Field("Outer", core.Div(
		overlay(inherited, false),
		overlay(cleared, true),
	)).Error("outer error").Required(true).ReadOnly(true).Element())
	defer h.Close()

	if !inherited.ctx.Invalid || !inherited.ctx.Required || inherited.ctx.LabelRef == nil || inherited.ctx.NoteRef == nil || !inherited.buildRO {
		t.Fatalf("overlay content must inherit the declaring Field environment: %+v ro=%v", inherited.ctx, inherited.buildRO)
	}
	if cleared.ctx != (widgets.FieldContext{}) {
		t.Fatalf("cleared overlay content context = %+v, want zero", cleared.ctx)
	}
	if !cleared.buildRO {
		t.Fatal("ClearFieldContext must keep read-only in overlay content")
	}
	fieldAssertOracle(t, h)
}

// --- disabled ----------------------------------------------------------------

func TestFieldDisabledPhysicalAndModalBoundary(t *testing.T) {
	t.Parallel()

	var plain, modal, nonModal int
	showModal := core.NewState(true)
	ctlRef := core.NewRef()
	h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		overlays := []core.Element{
			core.Overlay(core.OverlaySpec{
				Position: &core.Point{X: 240, Y: 40},
				Content: func(*core.Cx) core.Element {
					return widgets.Checkbox(false).ID("nonmodal-cb").Text("n").OnToggle(func(*core.Cx, bool) { nonModal++ }).Element()
				},
			}),
		}
		if showModal.Get(cx) {
			overlays = append(overlays, core.Overlay(core.OverlaySpec{
				Modal:               true,
				ConsumeOutsideClick: true,
				Position:            &core.Point{X: 240, Y: 200},
				Content: func(*core.Cx) core.Element {
					return widgets.Checkbox(false).ID("modal-cb").Text("m").OnToggle(func(*core.Cx, bool) { modal++ }).Element()
				},
			}))
		}
		return widgets.Field("Disabled", core.Div(append(overlays,
			widgets.Checkbox(false).Ref(ctlRef).ID("plain-cb").Text("p").OnToggle(func(*core.Cx, bool) { plain++ }).Element())...)).
			Disabled(true).Element()
	}))
	defer h.Close()

	// The modal layer is independent of the disabled ancestor; click it first
	// because an active modal blocks the rest of the window.
	if err := h.Click("modal-cb"); err != nil {
		t.Fatalf("Click modal-cb: %v", err)
	}
	if modal != 1 {
		t.Fatalf("modal content must stay enabled, toggles = %d", modal)
	}
	showModal.Set(false)
	h.Settle()

	if err := h.Click("plain-cb"); err != nil {
		t.Fatalf("Click plain-cb: %v", err)
	}
	if err := h.Click("nonmodal-cb"); err != nil {
		t.Fatalf("Click nonmodal-cb: %v", err)
	}
	if plain != 0 || nonModal != 0 {
		t.Fatalf("disabled field must block pointer input: plain=%d nonModal=%d", plain, nonModal)
	}
	h.Focus(ctlRef.NodeID())
	h.Settle()
	if h.FocusedNode() == ctlRef.NodeID() {
		t.Fatal("disabled field must refuse focus")
	}
	h.Press(core.KeySpace)
	if plain != 0 {
		t.Fatal("disabled field must block keyboard activation")
	}
	for _, id := range []string{"plain-cb", "nonmodal-cb"} {
		if !fieldAX(t, h, id).Disabled {
			t.Fatalf("%s must be disabled through the node tree", id)
		}
	}
	fieldAssertOracle(t, h)
}

// --- identity ----------------------------------------------------------------

func TestFieldIdentityFreezeNilAndKeyedMigration(t *testing.T) {
	t.Parallel()

	// Every chain method is nil-safe and Element() of a nil builder is nil.
	var nilField *widgets.FieldElement
	chained := nilField.Label("x").Note("n").Error("e").Required(true).Invalid(true).Disabled(true).ReadOnly(true).
		Horizontal(true).LabelWidth(10).Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("i").
		ScopeID("s").Key("k").GlobalKey(core.GlobalKey{})
	if chained != nil || chained.Element() != nil || nilField.Element() != nil {
		t.Fatal("nil FieldElement chain must stay nil")
	}

	// Builder changes after Element() do not affect the frozen element.
	rootRef := core.NewRef()
	b := widgets.Field("Frozen", widgets.Checkbox(false).ID("frozen-cb").Element()).
		Note("before").ID("frozen").Ref(rootRef).Private().ScopeID("scope").GlobalKey(core.NewGlobalKey())
	el := b.Element()
	b.Label("Changed").Note("after").Error("boom").Required(true).Disabled(true)
	h := fieldNewHeadless(el)
	defer h.Close()
	ctl := fieldAX(t, h, "scope/frozen-cb")
	if ctl.Label != "Frozen" || ctl.Description != "before" || ctl.Invalid || ctl.Required || ctl.Disabled {
		t.Fatalf("frozen element changed: %+v", ctl)
	}
	if !rootRef.NodeID().Valid() {
		t.Fatal("Field.Ref must bind the outer container")
	}
	fieldAX(t, h, "scope/frozen")

	// Invalid without error text, plus style and paint pass-through.
	h3 := fieldNewHeadless(widgets.Field("L", widgets.Checkbox(false).ID("inv-cb").Element()).Invalid(true).
		Style(core.NewStyle().Margin(2).Build()).Paint(core.PaintBindings{}).Element())
	defer h3.Close()
	if n := fieldAX(t, h3, "inv-cb"); !n.Invalid || len(n.DescribedBy) != 0 {
		t.Fatalf("Invalid(true) without error text: %+v", n)
	}

	// Keyed reorder keeps instances (and therefore relation targets) stable.
	order := core.NewState("ab")
	refs := map[string]*core.Ref{"a": core.NewRef(), "b": core.NewRef()}
	ctlRefs := map[string]*core.Ref{"a": core.NewRef(), "b": core.NewRef()}
	show := core.NewState(true)
	h2 := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
		var kids []core.Element
		for _, r := range order.Get(cx) {
			k := string(r)
			if k == "b" && !show.Get(cx) {
				continue
			}
			kids = append(kids, widgets.Field("Label "+k, widgets.Checkbox(false).Ref(ctlRefs[k]).ID("cb-"+k).Element()).
				Key(k).Ref(refs[k]).Element())
		}
		return core.Column(kids...)
	}))
	defer h2.Close()
	before := map[string]core.NodeID{"a": ctlRefs["a"].NodeID(), "b": ctlRefs["b"].NodeID()}
	order.Set("ba")
	h2.Settle()
	for _, k := range []string{"a", "b"} {
		if ctlRefs[k].NodeID() != before[k] {
			t.Fatalf("control %s remounted on keyed reorder", k)
		}
		n := fieldAX(t, h2, "cb-"+k)
		if n.Label != "Label "+k || len(n.LabelledBy) != 1 {
			t.Fatalf("control %s after reorder: label %q labelledBy %v", k, n.Label, n.LabelledBy)
		}
	}
	show.Set(false)
	h2.Settle()
	if refs["b"].NodeID().Valid() {
		t.Fatal("unmounted Field container must unbind its Ref")
	}
	fieldAssertOracle(t, h2)
}
