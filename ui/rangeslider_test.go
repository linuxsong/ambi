package ui

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

type rangeView struct {
	low, high float32
	disabled  bool
	vertical  bool
	changes   int
	ends      [][2]float32
}

func (v *rangeView) Render(cx *Cx) Element {
	s := RangeSlider("price", v.low, v.high, 0, 100).Step(1).Label("Price").Disabled(v.disabled).
		OnChange(func(cx *Cx, start, end float32) { v.low, v.high = start, end; v.changes++ }).
		OnChangeEnd(func(cx *Cx, start, end float32) { v.ends = append(v.ends, [2]float32{start, end}) })
	if v.vertical {
		s.Vertical().Height(216)
	} else {
		s.Width(216)
	}
	return Div().ID("root").Padding(10).Child(s)
}

// rangeAt returns the window point of value in the range slider of rangeView:
// its 200px track maps 0..100 from x 8 (half a knob) inside it.
func rangeAt(h *Headless, value float32) (x, y float32) {
	n := h.Find("root/price")
	return n.Bounds[0] + sliderKnob/2 + value*2, n.Bounds[1] + n.Bounds[3]/2
}

// rangeAtVertical is rangeAt for a vertical range slider: from y 8 above
// its bottom.
func rangeAtVertical(h *Headless, value float32) (x, y float32) {
	b := h.Find("root/price").Bounds
	return b[0] + b[2]/2, b[1] + b[3] - sliderKnob/2 - value*2
}

func TestRangeSliderSemantics(t *testing.T) {
	h := headless(t, &rangeView{low: 20, high: 60})
	noErrors(t, h)
	g := h.Find("root/price")
	if g.Role != "group" || g.Label != "Price" || len(g.Children) != 2 {
		t.Fatalf("group %+v", g)
	}
	for i, want := range []struct{ id, label, value string }{
		{"root/price/start", "Price start", "20"},
		{"root/price/end", "Price end", "60"},
	} {
		n := g.Children[i]
		if n.ID != want.id || n.Role != "slider" || n.Label != want.label || n.Value != want.value ||
			!strings.Contains(strings.Join(n.Actions, " "), agent.OpSetValue) {
			t.Fatalf("thumb %d: %+v", i, n)
		}
	}
	// Knobs are centered where the pointer maps to their values, and
	// overlap when the values meet.
	for _, values := range [][2]float32{{20, 60}, {0, 100}, {35, 35}, {100, 100}} {
		v := &rangeView{low: values[0], high: values[1]}
		h := headless(t, v)
		for i, id := range []string{"root/price/start", "root/price/end"} {
			b := h.Find(id).Bounds
			if x, _ := rangeAt(h, values[i]); b[0]+b[2]/2 != x {
				t.Fatalf("%v: %s centered at %v, want %v", values, id, b[0]+b[2]/2, x)
			}
		}
	}
	// Each thumb is a Tab stop, start first.
	h.Focus("root/price/start")
	if err := h.Press("tab"); err != nil || h.Focused() != "root/price/end" {
		t.Fatalf("tab from start: %v, focus %q", err, h.Focused())
	}

	// Swapped values are shown in order; thumb labels can be replaced.
	v := newView(func(cx *Cx) Element {
		return RangeSlider("r", 70, 30, 0, 100).ThumbLabels("From", "")
	})
	h = headless(t, v)
	if s, e := h.Find("r/start"), h.Find("r/end"); s.Value != "30" || e.Value != "70" || s.Label != "From" || e.Label != "End" {
		t.Fatalf("swapped: %+v %+v", s, e)
	}

	h = headless(t, newView(func(cx *Cx) Element { return Div().ID("box").Child(RangeSlider("", 0, 1, 0, 1)) }))
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), `RangeSlider under "box" needs an ID`) {
		t.Fatalf("missing ID: %v", errs)
	}
}

func TestRangeSliderPointer(t *testing.T) {
	v := &rangeView{low: 20, high: 60}
	h := headless(t, v)

	// A press on the track moves the nearest thumb there and focuses it.
	x, y := rangeAt(h, 10)
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if v.low != 10 || v.high != 60 || h.Focused() != "root/price/start" {
		t.Fatalf("track press: %v-%v focus %q", v.low, v.high, h.Focused())
	}
	x, y = rangeAt(h, 70)
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if v.low != 10 || v.high != 70 || h.Focused() != "root/price/end" {
		t.Fatalf("track press near end: %v-%v focus %q", v.low, v.high, h.Focused())
	}

	// A dragged thumb stops at the other one.
	x0, _ := rangeAt(h, 10)
	x1, _ := rangeAt(h, 90)
	h.Drag(x0, y, x1, y)
	if v.low != 70 || v.high != 70 {
		t.Fatalf("start dragged past end: %v-%v", v.low, v.high)
	}

	// On thumbs that meet, the first move picks: right drags the end.
	x0, _ = rangeAt(h, 70)
	x1, _ = rangeAt(h, 85)
	h.Drag(x0, y, x1, y)
	if v.low != 70 || v.high != 85 || h.Focused() != "root/price/end" {
		t.Fatalf("right from met thumbs: %v-%v focus %q", v.low, v.high, h.Focused())
	}
	v.low, v.high = 50, 50
	h.Focus("")
	h.do(func() { h.w.invalidate(v) })
	x0, _ = rangeAt(h, 50)
	x1, _ = rangeAt(h, 30)
	h.Drag(x0, y, x1, y)
	if v.low != 30 || v.high != 50 || h.Focused() != "root/price/start" {
		t.Fatalf("left from met thumbs: %v-%v focus %q", v.low, v.high, h.Focused())
	}
	// A press on met thumbs that does not move changes nothing.
	v.low, v.high, v.changes = 50, 50, 0
	h.do(func() { h.w.invalidate(v) })
	x, _ = rangeAt(h, 50)
	h.PressAt(x+3, y)
	h.ReleaseAt(x+3, y)
	if v.changes != 0 {
		t.Fatalf("still press on met thumbs changed the range to %v-%v", v.low, v.high)
	}
	// Off their knob, the side picks.
	x, _ = rangeAt(h, 40)
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if v.low != 40 || v.high != 50 {
		t.Fatalf("press left of met thumbs: %v-%v", v.low, v.high)
	}

	v.disabled, v.changes = true, 0
	h.do(func() { h.w.invalidate(v) })
	x0, _ = rangeAt(h, 40)
	x1, _ = rangeAt(h, 0)
	h.Drag(x0, y, x1, y)
	if v.changes != 0 || !h.Find("root/price/start").Disabled {
		t.Fatalf("disabled range slider changed to %v-%v", v.low, v.high)
	}
}

func TestRangeSliderKeysAndAgent(t *testing.T) {
	v := &rangeView{low: 20, high: 60}
	h := headless(t, v)
	press := func(keys ...string) {
		t.Helper()
		for _, k := range keys {
			if err := h.Press(k); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Home and End stop at the other thumb.
	h.Focus("root/price/start")
	press("right", "pageup", "end")
	if v.low != 60 || v.high != 60 {
		t.Fatalf("start keys: %v-%v", v.low, v.high)
	}
	press("home", "right")
	h.Focus("root/price/end")
	press("home", "pagedown", "left")
	if v.low != 1 || v.high != 1 {
		t.Fatalf("end keys: %v-%v", v.low, v.high)
	}
	press("end")
	if v.low != 1 || v.high != 100 {
		t.Fatalf("end to max: %v-%v", v.low, v.high)
	}

	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	set := func(id, value string) error {
		obs, err := c.Observe(agent.ObserveParams{})
		if err != nil {
			t.Fatal(err)
		}
		val, _ := json.Marshal(value)
		_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: id, Op: agent.OpSetValue, Value: val})
		return err
	}
	if err := set("root/price/start", "42.4"); err != nil || v.low != 42 || h.Find("root/price/start").Value != "42" {
		t.Fatalf("set start: %v, %v-%v", err, v.low, v.high)
	}
	if err := set("root/price/end", "10"); err != nil || v.low != 42 || v.high != 42 {
		t.Fatalf("end set below start: %v, %v-%v", err, v.low, v.high)
	}
	if err := set("root/price/end", "NaN"); agent.ErrorCode(err) != agent.ErrBadRequest {
		t.Fatalf("set NaN: %v", err)
	}
}

func TestRangeSliderExtremeRange(t *testing.T) {
	const limit float32 = 3e38
	low, high := -limit/2, limit/2
	var changes, ends [][2]float32
	h := headless(t, newView(func(*Cx) Element {
		return Div().Child(RangeSlider("wide", low, high, -limit, limit).
			Step(limit / 2).Step(float32(math.NaN())).Width(216).
			OnChange(func(_ *Cx, a, b float32) {
				low, high = a, b
				changes = append(changes, [2]float32{a, b})
			}).
			OnChangeEnd(func(_ *Cx, a, b float32) { ends = append(ends, [2]float32{a, b}) }))
	}))
	b := h.Find("wide").Bounds
	if end := h.Find("wide/end").Bounds; end[0]-b[0] != 150 {
		t.Fatalf("end thumb bounds %v on track %v", end, b)
	}
	x, y := b[0]+sliderKnob/2+110, b[1]+b[3]/2
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if h.Focused() != "wide/end" {
		t.Fatalf("nearest thumb focus = %q", h.Focused())
	}
	axAction(h, "wide/end", "increment")
	pressKeys(t, h, "right")
	want := [][2]float32{{-limit / 2, 0}, {-limit / 2, limit / 2}, {-limit / 2, limit}}
	if !slices.Equal(changes, want) || !slices.Equal(ends, want) {
		t.Fatalf("changes %v, ends %v, want %v", changes, ends, want)
	}
	noErrors(t, h)
}

func TestRangeSliderOffGridThumbLimits(t *testing.T) {
	// A step larger than the range still allows both absolute endpoints.
	sp := sliderSpec{min: 2, max: 10, step: 20}
	if sp.snap(10) != 10 || sp.snap(2) != 2 {
		t.Fatal("large step made an endpoint unreachable")
	}
	base := [2]float32{5, 7}
	for _, tc := range []struct {
		thumb   int
		v, want float32
	}{
		{0, 7, 7}, // end is between grid points 6 and 9
		{1, 5, 5}, // start is between grid points 3 and 6
		{1, 6, 6}, // the grid remains anchored at the global minimum
	} {
		if got := snapRangeValue(tc.v, tc.thumb, base, 0, 10, 3); got != tc.want {
			t.Errorf("thumb %d at %g: got %g, want %g", tc.thumb, tc.v, got, tc.want)
		}
	}
}

func TestRangeSliderChangeEnd(t *testing.T) {
	v := &rangeView{low: 20, high: 60}
	h := headless(t, v)
	// A drag ends once, with the final range.
	x0, y := rangeAt(h, 20)
	x1, _ := rangeAt(h, 45)
	h.Drag(x0, y, x1, y)
	if v.low != 45 || v.changes < 2 || !slices.Equal(v.ends, [][2]float32{{45, 60}}) {
		t.Fatalf("drag: %v-%v, %d changes, ends %v", v.low, v.high, v.changes, v.ends)
	}
	// Keys and assistive steps end changes too; a step stops at the other
	// thumb as its arrow key does.
	v.ends = nil
	h.Focus("root/price/end")
	pressKeys(t, h, "left")
	axAction(h, "root/price/end", "decrement")
	h.Focus("root/price/start")
	pressKeys(t, h, "end")
	axAction(h, "root/price/start", "increment")
	want := [][2]float32{{45, 59}, {45, 58}, {58, 58}, {58, 58}}
	if !slices.Equal(v.ends, want) {
		t.Fatalf("keys and steps: ends %v, want %v", v.ends, want)
	}
}

func TestRangeSliderVertical(t *testing.T) {
	// Knobs are centered where the pointer maps to their values, from
	// the bottom, and overlap when the values meet.
	for _, values := range [][2]float32{{20, 60}, {0, 100}, {35, 35}, {100, 100}} {
		h := headless(t, &rangeView{low: values[0], high: values[1], vertical: true})
		if b := h.Find("root/price").Bounds; b[2] != 20 || b[3] != 216 {
			t.Fatalf("bounds %v", b)
		}
		for i, id := range []string{"root/price/start", "root/price/end"} {
			b := h.Find(id).Bounds
			if x, y := rangeAtVertical(h, values[i]); b[0]+b[2]/2 != x || b[1]+b[3]/2 != y {
				t.Fatalf("%v: %s centered at %v,%v, want %v,%v", values, id, b[0]+b[2]/2, b[1]+b[3]/2, x, y)
			}
		}
	}

	v := &rangeView{low: 20, high: 60, vertical: true}
	h := headless(t, v)
	// The start, below, is first in Tab order.
	h.Focus("root/price/start")
	if err := h.Press("tab"); err != nil || h.Focused() != "root/price/end" {
		t.Fatalf("tab from start: %v, focus %q", err, h.Focused())
	}
	// A press moves the nearest thumb.
	x, y := rangeAtVertical(h, 10)
	h.PressAt(x, y)
	h.ReleaseAt(x, y)
	if v.low != 10 || v.high != 60 || h.Focused() != "root/price/start" {
		t.Fatalf("press: %v-%v focus %q", v.low, v.high, h.Focused())
	}
	// On thumbs that meet, a move down drags the start, up the end.
	for _, c := range []struct {
		to        float32
		low, high float32
		focus     string
	}{{30, 30, 50, "root/price/start"}, {70, 50, 70, "root/price/end"}} {
		v.low, v.high = 50, 50
		h.Focus("")
		h.do(func() { h.w.invalidate(v) })
		_, y0 := rangeAtVertical(h, 50)
		_, y1 := rangeAtVertical(h, c.to)
		h.Drag(x, y0, x, y1)
		if v.low != c.low || v.high != c.high || h.Focused() != c.focus {
			t.Fatalf("met thumbs to %v: %v-%v focus %q", c.to, v.low, v.high, h.Focused())
		}
	}
	// Up increases, as does an assistive increment.
	pressKeys(t, h, "up")
	axAction(h, "root/price/end", "increment")
	if v.high != 72 {
		t.Fatalf("up and increment: %v", v.high)
	}
}
