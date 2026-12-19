package ui

import (
	"fmt"
	"testing"
)

func TestControlDefaultMinimums(t *testing.T) {
	type styledControl interface {
		Element
		styleRef() *Style
	}
	var value string
	controls := []struct {
		name                string
		make                func(string) styledControl
		minWidth, minHeight float32
	}{
		{"tabs", func(id string) styledControl { return Tabs(id, "a").Tab("a", "One") }, 0, 32},
		{"radio", func(id string) styledControl { return Radio(id, id) }, 0, 20},
		{"checkbox", func(id string) styledControl { return Checkbox(id, false) }, 0, 20},
		{"switch", func(id string) styledControl { return Checkbox(id, false).Switch() }, 0, 20},
		{"slider", func(id string) styledControl { return Slider(id, 0, 0, 1) }, 60, 0},
		{"vertical-slider", func(id string) styledControl { return Slider(id, 0, 0, 1).Vertical() }, 0, 60},
		{"range-slider", func(id string) styledControl { return RangeSlider(id, 0, 1, 0, 1) }, 60, 0},
		{"vertical-range-slider", func(id string) styledControl { return RangeSlider(id, 0, 1, 0, 1).Vertical() }, 0, 60},
		{"progress", func(id string) styledControl { return ProgressBar(0.5).ID(id) }, 40, 0},
		{"text-field", func(id string) styledControl {
			return TextField(id, value).OnChange(func(_ *Cx, s string) { value = s })
		}, 40, 0},
		{"text-area", func(id string) styledControl {
			return TextArea(id, value).OnChange(func(_ *Cx, s string) { value = s })
		}, 60, 0},
		{"select", func(id string) styledControl { return SelectStrings(id, []string{"One"}).SelectedKey("One") }, 80, 0},
	}
	type sizing struct {
		name                string
		apply               func(*Style)
		explicitMin, maxMin float32
		dropMin             bool
	}
	cases := [][]sizing{
		{
			{name: "default"},
			{name: "minimum", apply: func(s *Style) { s.MinWidth(10) }, explicitMin: 10},
			{name: "width", apply: func(s *Style) { s.Width(12) }, dropMin: true},
			{name: "width-above-minimum", apply: func(s *Style) { s.Width(12).MinWidth(10) }, explicitMin: 10},
			{name: "width-below-minimum", apply: func(s *Style) { s.Width(8).MinWidth(10) }, explicitMin: 10},
			{name: "maximum", apply: func(s *Style) { s.MaxWidth(12) }, maxMin: 12},
			{name: "percent", apply: func(s *Style) { s.WidthPercent(10) }, dropMin: true},
			{name: "full", apply: func(s *Style) { s.WidthFull() }, dropMin: true},
			{name: "size", apply: func(s *Style) { s.Size(12) }, dropMin: true},
		},
		{
			{name: "default"},
			{name: "minimum", apply: func(s *Style) { s.MinHeight(10) }, explicitMin: 10},
			{name: "height", apply: func(s *Style) { s.Height(12) }, dropMin: true},
			{name: "height-above-minimum", apply: func(s *Style) { s.Height(12).MinHeight(10) }, explicitMin: 10},
			{name: "height-below-minimum", apply: func(s *Style) { s.Height(8).MinHeight(10) }, explicitMin: 10},
			{name: "maximum", apply: func(s *Style) { s.MaxHeight(12) }, maxMin: 12},
			{name: "percent", apply: func(s *Style) { s.HeightPercent(10) }, dropMin: true},
			{name: "full", apply: func(s *Style) { s.HeightFull() }, dropMin: true},
			{name: "size", apply: func(s *Style) { s.Size(12) }, dropMin: true},
		},
	}
	v := newView(func(*Cx) Element {
		panel := Div().Column().AlignItems(Start)
		for _, control := range controls {
			var group *RadioGroupElement[string]
			if control.name == "radio" {
				group = RadioGroup("", "").Column().AlignItems(Start)
				panel.Child(group)
			}
			for axis, groupCases := range cases {
				for _, tc := range groupCases {
					id := fmt.Sprintf("%s-%d-%s", control.name, axis, tc.name)
					el := control.make(id)
					if tc.apply != nil {
						tc.apply(el.styleRef())
					}
					if group != nil {
						group.Child(el)
					} else {
						panel.Child(el)
					}
				}
			}
		}
		return panel
	})
	h := headless(t, v)
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		for _, control := range controls {
			for axis, group := range cases {
				for _, tc := range group {
					id := fmt.Sprintf("%s-%d-%s", control.name, axis, tc.name)
					n := f.byID.get(id)
					def, got, bit := control.minWidth, n.style.minW.v, sMinW
					if axis == 1 {
						def, got, bit = control.minHeight, n.style.minH.v, sMinH
					}
					want := def
					switch {
					case tc.dropMin:
						want = 0
					case tc.explicitMin > 0:
						want = tc.explicitMin
					case tc.maxMin > 0:
						want = min(want, tc.maxMin)
					}
					if got != want || (n.style.set[0]&bit != 0) != (want > 0) {
						t.Errorf("%s minimum = %g (set=%t), want %g", id, got, n.style.set[0]&bit != 0, want)
					}
				}
			}
		}
	})
}

func TestControlMinimumLayout(t *testing.T) {
	v := newView(func(*Cx) Element {
		radio := func(id string) *RadioElement[string] { return Radio(id, id) }
		return Div().Column().Child(
			RadioGroup("", "").Row().Gap(0).Height(17).Shrink(0).AlignItems(Stretch).Child(
				radio("default"), radio("no-minimum").MinHeight(0), radio("max").MaxHeight(17),
				radio("fixed").Height(17), radio("fixed-below-minimum").Height(16).MinHeight(18),
				radio("fixed-above-minimum").Height(19).MinHeight(18), radio("state").HoverStyle(func(s *Style) { s.Height(17) }),
			),
		)
	})
	h := headless(t, v)
	for id, want := range map[string]float32{
		"default": 20, "no-minimum": 17, "max": 17, "fixed": 17,
		"fixed-below-minimum": 18, "fixed-above-minimum": 19, "state": 20,
	} {
		if got := presentedNode(h, id).bounds.Height; got != want {
			t.Errorf("%s height = %g, want %g", id, got, want)
		}
	}
	must(t, h.Hover("state"))
	if got := presentedNode(h, "state"); got.style.height.v != 17 || got.bounds.Height != 20 {
		t.Errorf("state height overrode default minimum: style=%g, bounds=%v", got.style.height.v, got.bounds)
	}
	noErrors(t, h)
}
