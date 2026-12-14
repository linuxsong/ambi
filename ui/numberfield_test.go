package ui

import (
	"math"
	"slices"
	"testing"
)

func TestNumberFieldStepAndRangeBounds(t *testing.T) {
	var changes []float64
	record := func(_ *Cx, v float64) { changes = append(changes, v) }
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(
			NumberField("wide", 0).Step(math.MaxFloat64).OnChange(record),
			NumberField("step", 10).Step(2).Step(math.NaN()).Step(math.Inf(1)).OnChange(record),
			NumberField("range", 7).Min(10).Max(1).OnChange(record),
		)
	}))
	h.Focus("wide")
	pressKeys(t, h, "pageup", "pagedown")
	if text, _, _ := h.FieldText("wide"); text != "0" || len(changes) != 0 {
		t.Fatalf("overflow changed text to %q, callbacks %v", text, changes)
	}
	axAction(h, "step", "increment")
	if !slices.Equal(changes, []float64{12}) {
		t.Fatalf("invalid step replaced the last finite step: %v", changes)
	}
	if n := h.Find("range"); n.Min == nil || n.Max == nil || *n.Min != 10 || *n.Max != 10 {
		t.Fatalf("inverted range: %+v", n)
	}
	h.Focus("range")
	pressKeys(t, h, "end")
	if !slices.Equal(changes, []float64{12, 10}) {
		t.Fatalf("End did not clamp to the effective minimum: %v", changes)
	}
	noErrors(t, h)
}
