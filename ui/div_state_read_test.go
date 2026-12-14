package ui

import "testing"

func TestDivBuildStateFields(t *testing.T) {
	style := func(s *Style) { s.Background(RGB(0x123456)) }
	defaults := func(s stateStyles) *DivElement { return &DivElement{defStates: s} }
	for _, tc := range []struct {
		name     string
		div      *DivElement
		disabled bool
		want     stateFields
	}{
		{"plain", Div(), false, 0},
		{"hover", Div().HoverStyle(style), false, stateHover},
		{"active", Div().ActiveStyle(style), false, stateHover | statePress},
		{"focus", Div().FocusStyle(style), false, stateFocus},
		{"default hover", defaults(stateStyles{hover: []func(*Style){style}}), false, stateHover},
		{"default active", defaults(stateStyles{active: []func(*Style){style}}), false, stateHover | statePress},
		{"default focus", defaults(stateStyles{focus: []func(*Style){style}}), false, stateFocus},
		{"disabled", Div().DisabledStyle(style).HoverStyle(style).ActiveStyle(style).FocusStyle(style), true, stateFocus},
		{"drag states", Div().DraggingStyle(style).DragOverStyle(style), false, stateDragging | stateDragOver},
		{"tooltip", &DivElement{tooltip: "detail"}, false, stateTooltip},
		{"event handlers", Div().OnClick(func(*Cx) {}).OnPointerMove(func(*Cx, PointerEvent) bool { return false }).OnScroll(func(*Cx, ScrollInfo) {}), false, 0},
		{"list", &DivElement{list: &listSpec{}}, false, stateAll},
		{"editor", &DivElement{tf: &textFieldSpec{}}, false, stateAll},
		{"popup menu", &DivElement{menu: &menuSpec{}}, false, stateAll},
		{"select", &DivElement{sel: &selectSpec{}}, false, stateAll},
		{"range slider", &DivElement{slider: &sliderSpec{}}, false, stateAll},
		{"canvas", &DivElement{canvas: func(*Painter) {}}, false, stateAll},
		{"stick to bottom", &DivElement{stickBottom: true}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.div.buildStateFields(tc.disabled); got != tc.want {
				t.Errorf("state fields %#x, want %#x", got, tc.want)
			}
		})
	}
}

func TestDivBuildStateReadsResolvedScroll(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		for _, source := range []string{"defaults", "hover"} {
			t.Run(source, func(t *testing.T) {
				root := newView(func(*Cx) Element {
					d := Div().ID("scroller").Column().Child(Div().Height(400).Shrink(0))
					if source == "defaults" {
						d.defaults = (&Style{}).OverflowYScroll()
					} else {
						d.HoverStyle(func(s *Style) { s.OverflowYScroll() })
					}
					return d
				})
				h := NewHeadless(root, HeadlessOptions{Width: 100, Height: 100, verifyIncremental: verify})
				defer h.Close()
				if source == "hover" {
					h.do(func() {
						if h.w.presented.byID.get("scroller").scrollable {
							t.Error("scroller active before hover")
						}
						h.w.state("scroller").setHovered(true)
						h.w.markDirty()
					})
				}
				h.do(func() {
					n := h.w.presented.byID.get("scroller")
					if !n.scrollable || n.scrollMax.Y < 20 {
						t.Errorf("resolved overflow did not make a scrollable viewport: range %v", n.scrollMax)
					}
				})
				h.do(func() {
					build := h.w.views[root].build
					// The placement that wrote the viewport and range must not
					// have invalidated the build (D3660).
					if build == nil || build.stale {
						t.Error("resolved scroller has no reusable build after its first placement")
						return
					}
					var fields stateFields
					for _, r := range build.reads {
						if r.id == "scroller" {
							fields |= r.fields
						}
					}
					// Viewport, range and offset are placed, not built (D3500, D3660).
					if geometry := stateViewport | stateRangeEnd; fields&geometry != 0 {
						t.Errorf("resolved scroller read its geometry as a build input: fields %#x", fields)
					}
					if fields&stateScroll != 0 {
						t.Errorf("resolved scroller read its offset as a build input: fields %#x", fields)
					}
					h.w.state("scroller").setScrollY(20)
					if build.stale {
						t.Error("scrolling a resolved scroller invalidated its build")
					}
					h.w.markDirty()
				})
				h.do(func() {
					if y := h.w.presented.byID.get("scroller").scroll.Y; y != 20 {
						t.Errorf("presented scroll offset %v, want 20", y)
					}
					if h.w.views[root].build == nil || h.w.views[root].build.stale {
						t.Error("resolved scroller has no reusable build after scrolling")
					}
				})
				noErrors(t, h)
			})
		}
	})
}
