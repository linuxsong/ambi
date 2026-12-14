package chart

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func TestBrushReleaseOnReversedDomain(t *testing.T) {
	var got []Range
	c := XY("brush").XValues([]float64{0, 5, 10}).XDomain(10, 0).
		Padding(10, 10, 10, 10).Layers(Brush()).
		OnBrush(func(_ *ui.Cx, r Range) { got = append(got, r) })
	w, _ := headless(t, func() ui.Element { return c }, 500, 300)
	left, y := plotPoint(t, w, c, 2)
	mid, _ := plotPoint(t, w, c, 1)
	right, _ := plotPoint(t, w, c, 0)
	w.PressAt(left, y)
	w.MoveAt(mid, y)
	w.ReleaseAt(right+30, y)
	w.PressAt(right, y)
	w.ReleaseAt(mid, y)
	if !slices.Equal(got, []Range{{0, 10}, {0, 5}}) {
		t.Fatalf("released ranges %v", got)
	}
}

func TestAgentBrushFiniteStrings(t *testing.T) {
	var got []Range
	w, _ := headless(t, func() ui.Element {
		return XY("brush").OnBrush(func(_ *ui.Cx, r Range) { got = append(got, r) })
	}, 500, 300)
	ac := chartAgent(t, w)
	invoke := func(arg string) error {
		_, err := ac.Invoke(agent.InvokeParams{Action: "chart.brush", Target: "root/brush", Arg: json.RawMessage(arg)})
		return err
	}
	for _, arg := range []string{`{"from":"NaN","to":1}`, `{"from":"+Inf","to":1}`, `{"from":1,"to":"-Infinity"}`} {
		if err := invoke(arg); err == nil {
			t.Errorf("accepted %s", arg)
		}
	}
	if err := invoke(`{"from":"3.5","to":"0.25"}`); err != nil || !slices.Equal(got, []Range{{0.25, 3.5}}) {
		t.Fatalf("brush calls %v, error %v", got, err)
	}
}
