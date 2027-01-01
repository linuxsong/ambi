package widgets

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func fieldReadOnlyWhiteboxRoot(ro *core.State[bool], control core.Element, roCx **core.Cx) core.Element {
	return core.Func(func(cx *core.Cx) core.Element {
		probe := core.Func(func(cx *core.Cx) core.Element {
			*roCx = cx
			return nil
		})
		return Field("L", core.Column(control, probe)).ReadOnly(ro.Get(cx)).Element()
	})
}

func TestSliderInheritedReadOnlyWhiteboxGuardsAndEffect(t *testing.T) {
	ro := core.NewState(false)
	var changes, ends int
	props := sliderProps{
		value: 50, min: 0, max: 100, step: 1,
		onChange:    func(*core.Cx, float32) { changes++ },
		onChangeEnd: func(*core.Cx, float32) { ends++ },
		common:      commonConfig{ident: elemIdentity{id: "slider"}},
	}
	var comp *sliderComp
	control := core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[sliderProps]) *sliderComp {
		comp = newSliderComp(ic, src)
		return comp
	})
	var roCx *core.Cx
	h := dev.NewHeadless(fieldReadOnlyWhiteboxRoot(ro, control, &roCx),
		dev.WithSize(480, 360), dev.WithVerifyIncremental(true))
	defer h.Close()
	if comp == nil || roCx == nil {
		t.Fatal("slider component or inherited context was not initialized")
	}

	h.Focus(comp.rootRef.NodeID())
	h.Settle()
	writableCx := roCx
	h.Press(core.KeyRight)
	if changes != 1 {
		t.Fatalf("writable registered key handler changes = %d, want 1", changes)
	}

	ro.Set(true)
	h.Settle()
	if comp.handleKeyDown(roCx, core.KeyEvent{Key: core.KeyRight}) {
		t.Fatal("inherited read-only key guard accepted an edit")
	}
	if comp.handlePointer(roCx, core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary,
	}, defaultSliderKnobSize) {
		t.Fatal("inherited read-only pointer guard accepted a new drag")
	}
	comp.commitStep(roCx, 1, false)
	comp.commitDiscrete(roCx, 10)
	h.Press(core.KeyRight)
	for _, action := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "10"}} {
		if h.PerformAction("slider", action[0], action[1]) {
			t.Fatalf("inherited read-only semantic action %q succeeded", action[0])
		}
	}
	if changes != 1 {
		t.Fatalf("read-only guards changed value: changes = %d, want 1", changes)
	}

	endsBefore := ends
	comp.drag = pointerDragSession{active: true, pointerID: core.MousePointerID, pointerType: core.PointerMouse}
	comp.dragValue = 50
	if !comp.handlePointer(roCx, core.PointerEvent{
		Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID,
	}, defaultSliderKnobSize) || comp.drag.active || ends != endsBefore+1 {
		t.Fatalf("read-only pointer cancellation failed: active=%v ends %d -> %d", comp.drag.active, endsBefore, ends)
	}

	ro.Set(false)
	h.Settle()
	comp.drag.active = true
	comp.dragValue = 50
	endsBefore = ends
	ro.Set(true)
	h.Settle()
	if comp.drag.active || ends != endsBefore+1 {
		t.Fatalf("Effect did not finish inherited read-only drag: active=%v ends %d -> %d", comp.drag.active, endsBefore, ends)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}

	handlerComp := &sliderComp{props: comp.props, rootRef: core.NewRef()}
	h2 := dev.NewHeadless(Field("L", handlerComp.Build(writableCx)).ReadOnly(true).Element(),
		dev.WithSize(480, 360), dev.WithVerifyIncremental(true))
	defer h2.Close()
	h2.Focus(handlerComp.rootRef.NodeID())
	h2.Settle()
	changesBefore := changes
	h2.Press(core.KeyRight)
	h2.PerformAction("slider", "increment", "")
	h2.PerformAction("slider", "decrement", "")
	if h2.PerformAction("slider", "set_value", "10") {
		t.Fatal("registered slider set_value accepted inherited read-only")
	}
	if changes != changesBefore {
		t.Fatalf("registered slider handlers edited under inherited read-only: %d -> %d", changesBefore, changes)
	}
}

func TestRangeSliderInheritedReadOnlyWhiteboxGuardsAndEffect(t *testing.T) {
	ro := core.NewState(false)
	var changes, ends int
	props := rangeSliderProps{
		start: 20, end: 80, min: 0, max: 100, step: 1,
		onChange:    func(*core.Cx, float32, float32) { changes++ },
		onChangeEnd: func(*core.Cx, float32, float32) { ends++ },
		common:      commonConfig{ident: elemIdentity{id: "range"}},
	}
	var comp *rangeSliderComp
	control := core.MountWith(props, func(ic *core.InitContext, src core.ReadSource[rangeSliderProps]) *rangeSliderComp {
		comp = newRangeSliderComp(ic, src)
		return comp
	})
	var roCx *core.Cx
	h := dev.NewHeadless(fieldReadOnlyWhiteboxRoot(ro, control, &roCx),
		dev.WithSize(480, 360), dev.WithVerifyIncremental(true))
	defer h.Close()
	if comp == nil || roCx == nil {
		t.Fatal("range component or inherited context was not initialized")
	}

	h.Focus(comp.thumbRefs[0].NodeID())
	h.Settle()
	h.Press(core.KeyRight)
	if changes != 1 {
		t.Fatalf("writable registered key handler changes = %d, want 1", changes)
	}

	ro.Set(true)
	h.Settle()
	h.Press(core.KeyRight)
	for _, id := range []string{"range-start", "range-end"} {
		for _, action := range [][2]string{{"increment", ""}, {"decrement", ""}, {"set_value", "40"}} {
			if h.PerformAction(id, action[0], action[1]) {
				t.Fatalf("inherited read-only %s semantic action %q succeeded", id, action[0])
			}
		}
	}
	if comp.handlePointer(roCx, core.PointerEvent{
		Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID,
		Primary: true, Button: core.PointerButtonPrimary,
	}, defaultSliderKnobSize) {
		t.Fatal("inherited read-only pointer guard accepted a new drag")
	}
	comp.commitThumbStep(roCx, 0, 1, false)
	comp.commitThumbDiscrete(roCx, 1, 40)
	if changes != 1 {
		t.Fatalf("read-only guards changed range: changes = %d, want 1", changes)
	}

	endsBefore := ends
	comp.drag = pointerDragSession{active: true, pointerID: core.MousePointerID, pointerType: core.PointerMouse}
	comp.dragValues = [2]float32{20, 80}
	if !comp.handlePointer(roCx, core.PointerEvent{
		Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID,
	}, defaultSliderKnobSize) || comp.drag.active || ends != endsBefore+1 {
		t.Fatalf("read-only pointer cancellation failed: active=%v ends %d -> %d", comp.drag.active, endsBefore, ends)
	}

	ro.Set(false)
	h.Settle()
	comp.drag.active = true
	comp.dragValues = [2]float32{20, 80}
	endsBefore = ends
	ro.Set(true)
	h.Settle()
	if comp.drag.active || ends != endsBefore+1 {
		t.Fatalf("Effect did not finish inherited read-only drag: active=%v ends %d -> %d", comp.drag.active, endsBefore, ends)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}

	handlerComp := &rangeSliderComp{
		props:     comp.props,
		thumbRefs: [2]*core.Ref{core.NewRef(), core.NewRef()},
	}
	handlerProps := props
	thumb := handlerComp.buildThumb(0, &handlerProps, [2]float32{20, 80}, 0, 100, 0,
		defaultSliderKnobSize, "Start", core.ColorBorderStrong)
	h2 := dev.NewHeadless(Field("L", thumb).ReadOnly(true).Element(),
		dev.WithSize(480, 360), dev.WithVerifyIncremental(true))
	defer h2.Close()
	h2.Focus(handlerComp.thumbRefs[0].NodeID())
	h2.Settle()
	changesBefore := changes
	h2.Press(core.KeyRight)
	h2.PerformAction("range-start", "increment", "")
	h2.PerformAction("range-start", "decrement", "")
	if h2.PerformAction("range-start", "set_value", "40") {
		t.Fatal("registered thumb set_value accepted inherited read-only")
	}
	if changes != changesBefore {
		t.Fatalf("registered thumb handlers edited under inherited read-only: %d -> %d", changesBefore, changes)
	}
}
