package ui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

func TestVisibilityHotStructSizesAndMemoExclusion(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(nodeBuild{}); got != 872 {
			t.Fatalf("unsafe.Sizeof(nodeBuild{}) = %d, want 872", got)
		}
		if got := unsafe.Sizeof(DivElement{}); got != 992 {
			t.Fatalf("unsafe.Sizeof(DivElement{}) = %d, want 992", got)
		}
		if got := unsafe.Sizeof(semAttrs{}); got != 192 {
			t.Fatalf("unsafe.Sizeof(semAttrs{}) = %d, want 192", got)
		}
		if !frameMetricsEnabled {
			if got := unsafe.Sizeof(node{}); got != 232 {
				t.Fatalf("unsafe.Sizeof(node{}) = %d, want 232", got)
			}
			if got := unsafe.Sizeof(elemState{}); got != 160 {
				t.Fatalf("unsafe.Sizeof(elemState{}) = %d, want 160", got)
			}
		}
	}

	d := Div().ID("box").OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {})
	if memoDiv(d) {
		t.Fatal("memoDiv accepted a DivElement with OnVisibilityChange")
	}
	d.OnVisibilityChange(VisibilityOptions{}, nil)
	if d.observer != nil {
		t.Fatal("clearing sole OnVisibilityChange left non-nil observer")
	}
	if !memoDiv(d) {
		t.Fatal("memoDiv rejected a DivElement after clearing OnVisibilityChange")
	}

	// Visibility-only observers must never enter the synchronous sizeWatch list,
	// including through plainScroller keepChildren reuse.
	scrollTick := 0
	var events []VisibilityInfo
	v := newView(func(cx *Cx) Element {
		return Div().ID("scroller").Width(200).Height(100).OverflowYScroll().Column().Child(
			Div().ID("watched").Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				events = append(events, info)
			}),
			Div().ID("spacer").Height(400).Shrink(0),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	h.do(func() {
		if len(h.w.presented.sizeWatch) != 0 {
			t.Fatalf("sizeWatch contains %d visibility-only elements, want 0", len(h.w.presented.sizeWatch))
		}
		if h.w.presented.root.sub&subWatch == 0 {
			t.Fatal("root summary missing subWatch flag")
		}
		h.w.state("scroller").setScrollY(10)
		h.w.markDirty()
		scrollTick++
	})
	h.do(func() {
		h.w.produceFrame(true)
		if len(h.w.presented.sizeWatch) != 0 {
			t.Fatalf("sizeWatch after scroll (%d) contains %d elements, want 0", scrollTick, len(h.w.presented.sizeWatch))
		}
	})
	noErrors(t, h)
	if !slices.Equal(events, []VisibilityInfo{{Visible: true, Ratio: 1}}) {
		t.Fatalf("events = %v, want single initial visible", events)
	}
}

func TestVisibilityAndSizeChangeCoexist(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		for _, order := range []string{"sizeThenVis", "visThenSize"} {
			t.Run(order, func(t *testing.T) {
				var sizes []Size
				var vis []VisibilityInfo
				boxH := float32(40)
				topGap := float32(0)
				v := newView(func(cx *Cx) Element {
					box := Div().ID("box").Width(100).Height(boxH).Shrink(0)
					onSize := func(_ *Cx, s Size) { sizes = append(sizes, s) }
					onVis := func(_ *Cx, info VisibilityInfo) { vis = append(vis, info) }
					if order == "sizeThenVis" {
						box.OnSizeChange(onSize).OnVisibilityChange(VisibilityOptions{}, onVis)
					} else {
						box.OnVisibilityChange(VisibilityOptions{}, onVis).OnSizeChange(onSize)
					}
					return Div().ID("root").Column().Child(
						Div().ID("gap").Height(topGap).Shrink(0),
						box,
					)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: verify})
				t.Cleanup(h.Close)
				noErrors(t, h)

				if !slices.Equal(sizes, []Size{{100, 40}}) || !slices.Equal(vis, []VisibilityInfo{{Visible: true, Ratio: 1}}) {
					t.Fatalf("initial sizes=%v vis=%v", sizes, vis)
				}
				h.do(func() {
					if len(h.w.presented.sizeWatch) != 1 {
						t.Fatalf("sizeWatch len = %d, want 1", len(h.w.presented.sizeWatch))
					}
				})

				update(h, v, func() { boxH = 60 })
				noErrors(t, h)
				if !slices.Equal(sizes, []Size{{100, 40}, {100, 60}}) || len(vis) != 1 {
					t.Fatalf("after resize sizes=%v vis=%v", sizes, vis)
				}

				update(h, v, func() { topGap = 150 })
				noErrors(t, h)
				if len(sizes) != 2 || !slices.Equal(vis, []VisibilityInfo{{Visible: true, Ratio: 1}, {Visible: false, Ratio: 0}}) {
					t.Fatalf("after move offscreen sizes=%v vis=%v", sizes, vis)
				}
			})
		}
	})

	d := Div().ID("both").
		OnSizeChange(func(*Cx, Size) {}).
		OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {})
	d.OnVisibilityChange(VisibilityOptions{}, nil)
	if !d.observer.hasSize() || d.observer.hasVis() {
		t.Fatalf("clearing vis disturbed size observer: size=%v vis=%v", d.observer.hasSize(), d.observer.hasVis())
	}
	d.OnSizeChange(nil)
	if d.observer != nil {
		t.Fatal("clearing remaining size observer left non-nil observer")
	}

	d2 := Div().ID("both2").
		OnSizeChange(func(*Cx, Size) {}).
		OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {})
	d2.OnSizeChange(nil)
	if d2.observer.hasSize() || !d2.observer.hasVis() {
		t.Fatalf("clearing size disturbed vis observer: size=%v vis=%v", d2.observer.hasSize(), d2.observer.hasVis())
	}
}

func TestVisibilityComputeMath(t *testing.T) {
	clip := Rect{X: 0, Y: 0, Width: 200, Height: 100}
	nan32 := float32(math.NaN())
	tests := []struct {
		name       string
		elem       Rect
		staticClip Rect
		rootClip   Rect
		viewports  []Rect
		opts       VisibilityOptions
		want       VisibilityInfo
	}{
		{"fullyInside", Rect{20, 20, 50, 40}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{true, 1}},
		{"halfVisibleThresholdZero", Rect{0, 80, 100, 40}, contentClip, clip, nil, VisibilityOptions{Threshold: 0}, VisibilityInfo{true, 0.5}},
		{"halfVisibleThresholdHalf", Rect{0, 80, 100, 40}, contentClip, clip, nil, VisibilityOptions{Threshold: 0.5}, VisibilityInfo{true, 0.5}},
		{"belowThreshold", Rect{0, 81, 100, 40}, contentClip, clip, nil, VisibilityOptions{Threshold: 0.5}, VisibilityInfo{false, 0.475}},
		{"disjointEdge", Rect{0, 100, 100, 40}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{false, 0}},
		{"bottomExpandPreload", Rect{0, 150, 100, 40}, contentClip, clip, nil, VisibilityOptions{Margin: EdgeMargins{Bottom: 100}}, VisibilityInfo{true, 1}},
		{"uniformExpand", Rect{-30, -30, 20, 20}, contentClip, clip, nil, VisibilityOptions{Margin: UniformMargins(40)}, VisibilityInfo{true, 1}},
		{"negativeShrinkHides", Rect{0, 0, 50, 20}, contentClip, clip, nil, VisibilityOptions{Margin: EdgeMargins{Top: -30}}, VisibilityInfo{false, 0}},
		{"negativeShrinkToEmpty", Rect{50, 20, 50, 20}, contentClip, clip, nil, VisibilityOptions{Margin: UniformMargins(-60)}, VisibilityInfo{false, 0}},
		{"emptyClipNotRevivedByMargin", Rect{10, 10, 50, 50}, contentClip, Rect{0, 0, 0, 0}, nil, VisibilityOptions{Margin: UniformMargins(200)}, VisibilityInfo{false, 0}},
		{"staticClipNotRevivedByMargin", Rect{0, 150, 200, 50}, Rect{0, 0, 200, 100}, Rect{0, 0, 400, 400}, nil, VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, VisibilityInfo{false, 0}},
		{"staticClipIgnoresNegativeMargin", Rect{350, 250, 100, 80}, Rect{350, 250, 100, 80}, Rect{0, 0, 800, 600}, nil, VisibilityOptions{Margin: UniformMargins(-60)}, VisibilityInfo{true, 1}},
		{"staticClipPartialRatioUsesFullElemArea", Rect{0, 50, 200, 100}, Rect{0, 0, 200, 100}, Rect{0, 0, 400, 400}, nil, VisibilityOptions{}, VisibilityInfo{true, 0.5}},
		{"sentinelClampedByStaticClip", Rect{0, 50, 200, 0}, Rect{100, 0, 100, 100}, Rect{0, 0, 50, 100}, nil, VisibilityOptions{}, VisibilityInfo{false, 0}},
		{"nonFiniteElem", Rect{nan32, 0, 50, 50}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{false, 0}},
		{"largeFiniteMarginNoNaN", Rect{500, 500, 50, 50}, contentClip, clip, nil, VisibilityOptions{Margin: UniformMargins(math.MaxFloat32)}, VisibilityInfo{true, 1}},
		{"thresholdOneExact", Rect{0, 0, 200, 100}, contentClip, clip, nil, VisibilityOptions{Threshold: 1}, VisibilityInfo{true, 1}},
		{"thresholdOneRoundingTol", Rect{0, 0, 200, 100.00001}, contentClip, clip, nil, VisibilityOptions{Threshold: 1}, VisibilityInfo{true, 1}},
		{"thresholdOneShortByOnePx", Rect{0, 0, 200, 101}, contentClip, clip, nil, VisibilityOptions{Threshold: 1}, VisibilityInfo{false, 100.0 / 101.0}},
		{"sentinelInside", Rect{10, 10, 100, 0}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{true, 1}},
		{"sentinelOnBottomEdge", Rect{10, 100, 100, 0}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{true, 1}},
		{"sentinelOutside", Rect{10, 100.5, 100, 0}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{false, 0}},
		{"sentinelThresholdPositive", Rect{10, 10, 100, 0}, contentClip, clip, nil, VisibilityOptions{Threshold: 0.1}, VisibilityInfo{false, 0}},
		{"pointSentinelOnCorner", Rect{200, 100, 0, 0}, contentClip, clip, nil, VisibilityOptions{}, VisibilityInfo{true, 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := computeVisibility(tc.elem, tc.staticClip, tc.rootClip, tc.viewports, tc.opts)
			if math.IsNaN(float64(got.Ratio)) || math.IsInf(float64(got.Ratio), 0) {
				t.Fatalf("non-finite Ratio: %+v", got)
			}
			if got.Visible != tc.want.Visible || math.Abs(float64(got.Ratio-tc.want.Ratio)) > 1e-4 {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestVisibilityNestedScrollersAndKeepChildren(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		t.Helper()
		var events []VisibilityInfo
		var keptBefore, keptAfter int
		v := newView(func(cx *Cx) Element {
			return Div().ID("outer").Width(200).Height(120).OverflowYScroll().Column().Child(
				Div().ID("topPad").Height(20).Shrink(0),
				Div().ID("inner").Width(200).Height(100).OverflowYScroll().Column().Shrink(0).Child(
					Div().ID("innerTop").Height(180).Shrink(0),
					Div().ID("target").Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{Threshold: 0.5}, func(_ *Cx, info VisibilityInfo) {
						events = append(events, info)
					}),
					Div().ID("innerBottom").Height(200).Shrink(0),
				),
				Div().ID("outerBottom").Height(300).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: verify})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if !slices.Equal(events, []VisibilityInfo{{Visible: false, Ratio: 0}}) {
			t.Fatalf("initial events = %v, want [false]", events)
		}

		// Scroll inner so target is completely visible inside inner and outer.
		h.do(func() {
			keptBefore = h.w.keptGroups
			h.w.state("outer/inner").setScrollY(120)
			h.w.markDirty()
			h.w.produceFrame(true)
			keptAfter = h.w.keptGroups
		})
		noErrors(t, h)
		if keptAfter <= keptBefore {
			t.Fatalf("expected inner plainScroller keepChildren fast path, keptGroups %d -> %d", keptBefore, keptAfter)
		}
		if len(events) != 2 || !events[1].Visible || events[1].Ratio < 0.5 {
			t.Fatalf("after inner scroll events = %v, want flip to visible", events)
		}

		// Scroll outer so inner (and target) leaves outer viewport.
		h.do(func() {
			h.w.state("outer").setScrollY(200)
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		noErrors(t, h)
		if len(events) != 3 || events[2] != (VisibilityInfo{Visible: false, Ratio: 0}) {
			t.Fatalf("after outer scroll events = %v, want flip to hidden", events)
		}
	})
}

func TestVisibilityListAndContentTransform(t *testing.T) {
	items := make([]string, 30)
	for i := range items {
		items[i] = fmt.Sprintf("row-%d", i)
	}
	model := Slice(items, func(s string) string { return s })
	row0Events := []VisibilityInfo{}
	v := newView(func(cx *Cx) Element {
		return List("list", model, func(_ *Cx, item string, index int) Element {
			d := Div().ID(item).Height(40)
			if index == 0 {
				d.OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					row0Events = append(row0Events, info)
				})
			}
			return d
		}).RowHeight(40).Height(120)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if !slices.Equal(row0Events, []VisibilityInfo{{Visible: true, Ratio: 1}}) {
		t.Fatalf("initial row0Events = %v, want [visible]", row0Events)
	}
	h.do(func() {
		h.w.state("list").setScrollY(600)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if !slices.Equal(row0Events, []VisibilityInfo{{Visible: true, Ratio: 1}, {Visible: false, Ratio: 0}}) {
		t.Fatalf("after scrolling row 0 out, row0Events = %v", row0Events)
	}
	h.do(func() {
		h.w.state("list").setScrollY(0)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if len(row0Events) != 3 || !row0Events[2].Visible {
		t.Fatalf("after scrolling row 0 back, row0Events = %v", row0Events)
	}

	// ContentTransform shifts and scales child into/out of clipped container.
	tx := Transform{Scale: 2, X: 0, Y: 0}
	var tfEvents []VisibilityInfo
	tfView := newView(func(cx *Cx) Element {
		return Div().ID("clip").Width(100).Height(100).OverflowHidden().ContentTransform(tx).Child(
			Div().ID("zoomed").Width(40).Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{Threshold: 0.5}, func(_ *Cx, info VisibilityInfo) {
				tfEvents = append(tfEvents, info)
			}),
		)
	})
	h2 := NewHeadless(tfView, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	t.Cleanup(h2.Close)
	noErrors(t, h2)
	if !slices.Equal(tfEvents, []VisibilityInfo{{Visible: true, Ratio: 1}}) {
		t.Fatalf("initial tfEvents = %v", tfEvents)
	}
	// Scale=2 makes zoomed 80x80; shifting X=61 leaves 39x80 inside 100x100 clip (ratio 0.4875 < 0.5).
	update(h2, tfView, func() { tx = Transform{Scale: 2, X: 61, Y: 0} })
	noErrors(t, h2)
	if len(tfEvents) != 2 || tfEvents[1].Visible {
		t.Fatalf("after pan out tfEvents = %v, want hidden", tfEvents)
	}
	// Shifting X=40 leaves 60x80 inside 100x100 clip (ratio 0.75 >= 0.5).
	update(h2, tfView, func() { tx = Transform{Scale: 2, X: 40, Y: 0} })
	noErrors(t, h2)
	if len(tfEvents) != 3 || !tfEvents[2].Visible || math.Abs(float64(tfEvents[2].Ratio-0.75)) > 1e-4 {
		t.Fatalf("after pan in tfEvents = %v, want visible ratio 0.75", tfEvents)
	}
}

func TestVisibilityValidationErrors(t *testing.T) {
	nan32 := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	cases := []struct {
		name string
		el   func() Element
		want string
	}{
		{"missingID", func() Element { return Div().OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {}) }, "needs an ID"},
		{"negativeThreshold", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Threshold: -0.01}, func(*Cx, VisibilityInfo) {})
		}, "threshold"},
		{"overThreshold", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Threshold: 1.01}, func(*Cx, VisibilityInfo) {})
		}, "threshold"},
		{"nanThreshold", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Threshold: nan32}, func(*Cx, VisibilityInfo) {})
		}, "threshold"},
		{"infThreshold", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Threshold: posInf}, func(*Cx, VisibilityInfo) {})
		}, "threshold"},
		{"nanMarginTop", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Top: nan32}}, func(*Cx, VisibilityInfo) {})
		}, "margin"},
		{"posInfMarginRight", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Right: posInf}}, func(*Cx, VisibilityInfo) {})
		}, "margin"},
		{"negInfMarginBottom", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: negInf}}, func(*Cx, VisibilityInfo) {})
		}, "margin"},
		{"nanMarginLeft", func() Element {
			return Div().ID("x").OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Left: nan32}}, func(*Cx, VisibilityInfo) {})
		}, "margin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(*Cx) Element { return Div().Child(tc.el()) })
			h := headless(t, v)
			errs := h.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("errors = %v, want substring %q", errs, tc.want)
			}
		})
	}
}

func TestVisibilityZeroAreaSentinels(t *testing.T) {
	var hEvents, wEvents, threshEvents []VisibilityInfo
	v := newView(func(cx *Cx) Element {
		return Div().ID("scroller").Width(200).Height(100).OverflowYScroll().Column().Child(
			Div().ID("top").Height(120).Shrink(0),
			Div().ID("hSentinel").Width(200).Height(0).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				hEvents = append(hEvents, info)
			}),
			Div().ID("wSentinel").Width(0).Height(20).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				wEvents = append(wEvents, info)
			}),
			Div().ID("tSentinel").Width(200).Height(0).Shrink(0).OnVisibilityChange(VisibilityOptions{Threshold: 0.2}, func(_ *Cx, info VisibilityInfo) {
				threshEvents = append(threshEvents, info)
			}),
			Div().ID("bot").Height(200).Shrink(0),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if !slices.Equal(hEvents, []VisibilityInfo{{false, 0}}) || !slices.Equal(wEvents, []VisibilityInfo{{false, 0}}) || !slices.Equal(threshEvents, []VisibilityInfo{{false, 0}}) {
		t.Fatalf("initial h=%v w=%v t=%v", hEvents, wEvents, threshEvents)
	}
	// Scroll exactly 20px so y=120 lands on the bottom edge y=100 of the viewport.
	h.do(func() {
		h.w.state("scroller").setScrollY(20)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if !slices.Equal(hEvents, []VisibilityInfo{{false, 0}, {true, 1}}) {
		t.Fatalf("hEvents at viewport edge = %v, want flip to {true, 1}", hEvents)
	}
	if !slices.Equal(wEvents, []VisibilityInfo{{false, 0}, {true, 1}}) {
		t.Fatalf("wEvents at viewport edge = %v, want flip to {true, 1}", wEvents)
	}
	if !slices.Equal(threshEvents, []VisibilityInfo{{false, 0}}) {
		t.Fatalf("sentinel with Threshold>0 fired visible: %v", threshEvents)
	}
}

func TestVisibilityUnmountDynamicRemoveAndWindowClose(t *testing.T) {
	mountVis, mountHid, attach := true, true, true
	var visEvents, hidEvents, dynEvents []VisibilityInfo
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column()
		if mountVis {
			root.Child(Div().ID("vis").Width(50).Height(20).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				visEvents = append(visEvents, info)
			}))
		}
		if mountHid {
			root.Child(Div().ID("hid").Width(50).Height(20).Shrink(0).Hidden(true).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				hidEvents = append(hidEvents, info)
			}))
		}
		dyn := Div().ID("dyn").Width(50).Height(20).Shrink(0)
		if attach {
			dyn.OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				dynEvents = append(dynEvents, info)
			})
		}
		root.Child(dyn)
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	closed := false
	defer func() {
		if !closed {
			h.Close()
		}
	}()
	noErrors(t, h)
	if !slices.Equal(visEvents, []VisibilityInfo{{true, 1}}) ||
		!slices.Equal(hidEvents, []VisibilityInfo{{false, 0}}) ||
		!slices.Equal(dynEvents, []VisibilityInfo{{true, 1}}) {
		t.Fatalf("initial vis=%v hid=%v dyn=%v", visEvents, hidEvents, dynEvents)
	}

	// Unmount previously visible element (emits false) and previously hidden element (silent).
	update(h, v, func() { mountVis = false; mountHid = false })
	noErrors(t, h)
	if !slices.Equal(visEvents, []VisibilityInfo{{true, 1}, {false, 0}}) {
		t.Fatalf("visEvents after unmount = %v, want false cleanup", visEvents)
	}
	if !slices.Equal(hidEvents, []VisibilityInfo{{false, 0}}) {
		t.Fatalf("hidEvents after unmount = %v, want no extra callback", hidEvents)
	}

	// Dynamically remove OnVisibilityChange from a live node: emits false and clears visStates.
	update(h, v, func() { attach = false })
	noErrors(t, h)
	if !slices.Equal(dynEvents, []VisibilityInfo{{true, 1}, {false, 0}}) {
		t.Fatalf("dynEvents after removing observer = %v, want false cleanup", dynEvents)
	}
	h.do(func() {
		if len(h.w.visStates) != 0 || h.w.visStates != nil {
			t.Fatalf("visStates after removing all observers = %v, want nil", h.w.visStates)
		}
	})

	// Re-mount visible element, then close window: must stay silent and clear visStates.
	update(h, v, func() { mountVis = true })
	noErrors(t, h)
	if len(visEvents) != 3 || !visEvents[2].Visible {
		t.Fatalf("visEvents after remount = %v, want visible", visEvents)
	}
	h.Close()
	closed = true
	if len(visEvents) != 3 {
		t.Fatalf("window close emitted visibility callback: %v", visEvents)
	}
	if h.w.visStates != nil {
		t.Fatalf("window close leaked visStates: %v", h.w.visStates)
	}
}

func TestVisibilityHiddenCollapsedOpacityLayerAndPureRepaint(t *testing.T) {
	ancestorHidden := false
	tbW := float32(300)
	var paintColor Value[Color]
	paintColor.Set(RGB(0x112233))
	var hiddenEvents, collapsedEvents, opacityEvents, layerEvents []VisibilityInfo
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("wrap").Hidden(ancestorHidden).Child(
				Div().ID("child").Width(40).Height(20).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					hiddenEvents = append(hiddenEvents, info)
				}),
			),
			Toolbar("tb").Width(tbW).Child(
				ToolbarItem(Button("pin", "Pin").Width(48)).Pin(),
				ToolbarItem(
					Div().ID("tbItem").Width(120).Height(24).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						collapsedEvents = append(collapsedEvents, info)
					}),
				).Priority(ToolbarPriorityLow).Overflow(MenuItem{ID: "m_item", Title: "Item"}),
			),
			Div().ID("ghost").Width(40).Height(20).Shrink(0).Opacity(0).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					opacityEvents = append(opacityEvents, info)
				}),
			Div().ID("pulse").Width(40).Height(20).Shrink(0).
				PaintStyle(func(at FrameClock, s *Style) { s.Background(paintColor.Get(at)) }),
			Div().ID("hoverBtn").Width(60).Height(20).Shrink(0).Background(RGB(0x223344)).
				HoverStyle(func(s *Style) { s.Background(RGB(0x446688)) }),
			Div().ID("scroller").Width(200).Height(60).OverflowYScroll().Column().Child(
				Div().ID("anchor").Height(20).Shrink(0).Child(
					Anchored(
						Div().ID("floating").Width(40).Height(20).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
							layerEvents = append(layerEvents, info)
						}),
					),
				),
				Div().ID("pad").Height(300).Shrink(0),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 260, ManualClock: true, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)

	if !slices.Equal(hiddenEvents, []VisibilityInfo{{true, 1}}) ||
		!slices.Equal(collapsedEvents, []VisibilityInfo{{true, 1}}) ||
		!slices.Equal(opacityEvents, []VisibilityInfo{{true, 1}}) ||
		!slices.Equal(layerEvents, []VisibilityInfo{{true, 1}}) {
		t.Fatalf("initial hidden=%v collapsed=%v opacity=%v layer=%v", hiddenEvents, collapsedEvents, opacityEvents, layerEvents)
	}

	update(h, v, func() { ancestorHidden = true; tbW = 88 })
	noErrors(t, h)
	if !slices.Equal(hiddenEvents, []VisibilityInfo{{true, 1}, {false, 0}}) {
		t.Fatalf("ancestor Hidden(true) hiddenEvents = %v", hiddenEvents)
	}
	if !slices.Equal(collapsedEvents, []VisibilityInfo{{true, 1}, {false, 0}}) {
		t.Fatalf("toolbar collapse collapsedEvents = %v", collapsedEvents)
	}

	// Scrolling the anchor's plainScroller must not apply its viewport clip/shift
	// to the window-space Anchored layer.
	h.do(func() {
		h.w.state("root/scroller").setScrollY(200)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if len(layerEvents) != 1 {
		t.Fatalf("anchored layer visibility affected by anchor scroll: %v", layerEvents)
	}

	// Real hover color-only repaint (tryPaintFrame) must skip reconcileVisibility.
	var beforeGen uint64
	var beforeRenders int
	h.do(func() {
		beforeGen = h.w.presented.gen
		beforeRenders = h.w.renders
		h.w.visStates["root/ghost"].visible = false // sentinel
	})
	if err := h.Hover("root/hoverBtn"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		if !h.w.presented.repainted || h.w.presented.gen != beforeGen+1 || h.w.renders != beforeRenders {
			t.Fatalf("hover did not run pure repaint: repainted=%v gen=%d->%d renders=%d->%d",
				h.w.presented.repainted, beforeGen, h.w.presented.gen, beforeRenders, h.w.renders)
		}
		if h.w.visStates["root/ghost"].visible {
			t.Fatal("hover pure repaint frame ran reconcileVisibility")
		}
		beforeGen = h.w.presented.gen
		beforeRenders = h.w.renders
		paintColor.Set(RGB(0x557799))
		var fb repaintFallback
		rf, ok, err := h.w.repaintFrame(&fb)
		if err != nil || !ok || rf == nil {
			t.Fatalf("PaintStyle repaintFrame failed: ok=%v err=%v", ok, err)
		}
		h.w.commit(rf)
		if !h.w.presented.repainted || h.w.presented.gen != beforeGen+1 || h.w.renders != beforeRenders {
			t.Fatalf("PaintStyle update did not run pure repaint: repainted=%v gen=%d->%d renders=%d->%d",
				h.w.presented.repainted, beforeGen, h.w.presented.gen, beforeRenders, h.w.renders)
		}
		if h.w.visStates["root/ghost"].visible {
			t.Fatal("PaintStyle pure repaint frame ran reconcileVisibility")
		}
		h.w.visStates["root/ghost"].visible = true
	})
	if len(opacityEvents) != 1 {
		t.Fatalf("pure repaint emitted unexpected visibility callbacks: %v", opacityEvents)
	}
	noErrors(t, h)
}

func TestVisibilityCallbackMutatesStateNextFrame(t *testing.T) {
	label := "pending"
	var seen Value[bool]
	v := newView(func(cx *Cx) Element {
		flag := seen.Get(cx)
		return Div().ID("root").Column().Child(
			Text(fmt.Sprintf("%s:%v", label, flag)).ID("status"),
			Div().ID("card").Width(80).Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				if info.Visible && label == "pending" {
					label = "shown"
					seen.Set(true)
				}
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	h.Settle()
	h.do(func() {
		if n := h.w.presented.byID.get("root/status"); n == nil || n.text != "shown:true" {
			t.Fatalf("status text = %q, want shown:true", n.text)
		}
	})
}

func TestVisibilitySteadyScrollZeroAllocs(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("outer").Width(200).Height(200).OverflowYScroll().Column().Child(
			Div().ID("inner").Width(200).Height(180).OverflowYScroll().Column().Shrink(0).Child(
				Div().ID("visibleCard").Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {}),
				Div().ID("spacer").Height(500).Shrink(0),
				Div().ID("hiddenCard").Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {}),
			),
			Div().ID("outerSpacer").Height(300).Shrink(0),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)

	var allocs float64
	h.do(func() {
		f := h.w.presented
		if f == nil || len(h.w.visStates) != 2 {
			t.Fatalf("unexpected setup state: frame=%v visStates=%d", f != nil, len(h.w.visStates))
		}
		// Ensure steady-state small scroll shifts never allocate inside reconcileVisibility.
		scrollNode := f.byID.get("outer/inner")
		step := 0
		allocs = testing.AllocsPerRun(50, func() {
			scrollNode.scroll.Y = float32(step % 5)
			step++
			h.w.reconcileVisibility(f)
			if len(h.w.postCommit) != 0 {
				t.Fatalf("unexpected postCommit callback during steady scroll: %v", h.w.postCommit)
			}
		})
	})
	if allocs != 0 {
		t.Fatalf("steady-state reconcileVisibility allocs = %v, want 0", allocs)
	}
}

func TestVisibilityMarginAndStaticClipSeparation(t *testing.T) {
	t.Run("preloadThroughRoundedOverflowHiddenCardAndNestedHScroll", func(t *testing.T) {
		var cardEvents, hVisibleEvents, hOffRightEvents []VisibilityInfo
		v := newView(func(cx *Cx) Element {
			return Div().ID("scroller").Width(400).Height(300).OverflowYScroll().Column().Child(
				Div().ID("topSpacer").Height(350).Shrink(0),
				Div().ID("card").Height(100).OverflowHidden().Radius(8).Shrink(0).Child(
					Div().ID("chart").Width(400).Height(100).Shrink(0).
						OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, func(_ *Cx, info VisibilityInfo) {
							cardEvents = append(cardEvents, info)
						}),
				),
				Div().ID("hscroll").Width(400).Height(100).OverflowXScroll().Row().Shrink(0).Child(
					Div().ID("hItemIn").Width(200).Height(100).Shrink(0).
						OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, func(_ *Cx, info VisibilityInfo) {
							hVisibleEvents = append(hVisibleEvents, info)
						}),
					Div().ID("hSpacer").Width(300).Height(100).Shrink(0),
					Div().ID("hItemOffRight").Width(100).Height(100).Shrink(0).
						OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, func(_ *Cx, info VisibilityInfo) {
							hOffRightEvents = append(hOffRightEvents, info)
						}),
				),
				Div().ID("bottomSpacer").Height(300).Shrink(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if !slices.Equal(cardEvents, []VisibilityInfo{{true, 1}}) {
			t.Fatalf("card chart preload failed: %v", cardEvents)
		}
		if !slices.Equal(hVisibleEvents, []VisibilityInfo{{true, 1}}) {
			t.Fatalf("nested hscroll preload failed: %v", hVisibleEvents)
		}
		if !slices.Equal(hOffRightEvents, []VisibilityInfo{{false, 0}}) {
			t.Fatalf("off-right hscroll item wrongly preloaded by bottom margin: %v", hOffRightEvents)
		}
	})

	t.Run("staticClipDeadNotRevivedAndCenterSmallCardNotKilled", func(t *testing.T) {
		var deadEvents, centerEvents []VisibilityInfo
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("clipBox").Width(200).Height(100).OverflowHidden().Column().Shrink(0).Child(
					Div().ID("pad").Height(150).Shrink(0),
					Div().ID("dead").Width(200).Height(50).Shrink(0).
						OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, func(_ *Cx, info VisibilityInfo) {
							deadEvents = append(deadEvents, info)
						}),
				),
				Div().ID("centerRow").PaddingTop(150).PaddingLeft(350).Shrink(0).Child(
					Div().ID("smallCard").Width(100).Height(80).OverflowHidden().Shrink(0).Child(
						Div().ID("badge").Width(100).Height(80).Shrink(0).
							OnVisibilityChange(VisibilityOptions{Margin: UniformMargins(-60)}, func(_ *Cx, info VisibilityInfo) {
								centerEvents = append(centerEvents, info)
							}),
					),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600, verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if !slices.Equal(deadEvents, []VisibilityInfo{{false, 0}}) {
			t.Fatalf("permanently clipped child revived by positive margin: %v", deadEvents)
		}
		if !slices.Equal(centerEvents, []VisibilityInfo{{true, 1}}) {
			t.Fatalf("small center OverflowHidden card killed by negative margin: %v", centerEvents)
		}
	})

	t.Run("tablePinnedColumnClipsCenterCells", func(t *testing.T) {
		type rowItem struct{ id string }
		model := Slice([]rowItem{{id: "r0"}}, func(r rowItem) string { return r.id })
		var midEvents []VisibilityInfo
		v := newView(func(cx *Cx) Element {
			return Table("tbl", model,
				Col("start", "Start", func(_ *Cx, _ rowItem, _ int) Element { return Text("S") }).Width(80).Pin(ColumnPinStart),
				Col("midA", "MidA", func(_ *Cx, _ rowItem, _ int) Element { return Text("A") }).Width(120),
				Col("midB", "MidB", func(_ *Cx, _ rowItem, _ int) Element {
					return Div().ID("cellB").Width(120).Height(28).
						OnVisibilityChange(VisibilityOptions{Margin: UniformMargins(20)}, func(_ *Cx, info VisibilityInfo) {
							midEvents = append(midEvents, info)
						})
				}).Width(120),
				Col("end", "End", func(_ *Cx, _ rowItem, _ int) Element { return Text("E") }).Width(80).Pin(ColumnPinEnd),
			).Width(280).Height(120)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 280, Height: 120, verifyIncremental: true})
		t.Cleanup(h.Close)
		noErrors(t, h)
		if !slices.Equal(midEvents, []VisibilityInfo{{false, 0}}) {
			t.Fatalf("center cell under pinned column initially = %v, want hidden", midEvents)
		}
		h.do(func() {
			h.w.state("tbl").setScrollX(120)
			h.w.markDirty()
			h.w.produceFrame(true)
		})
		noErrors(t, h)
		if len(midEvents) != 2 || !midEvents[1].Visible {
			t.Fatalf("center cell after horizontal scroll = %v, want visible", midEvents)
		}
	})

	t.Run("nestedScrollerInlineCap8AndSlowPath9", func(t *testing.T) {
		for _, depth := range []int{8, 9} {
			t.Run(fmt.Sprintf("depth=%d", depth), func(t *testing.T) {
				var events []VisibilityInfo
				buildChain := func(leaf Element) Element {
					cur := leaf
					for i := depth - 1; i >= 0; i-- {
						cur = Div().ID(fmt.Sprintf("s%d", i)).
							Width(200).Height(120).OverflowYScroll().Column().Shrink(0).
							Child(cur, Div().ID(fmt.Sprintf("sp%d", i)).Height(400).Shrink(0))
					}
					return cur
				}
				v := newView(func(cx *Cx) Element {
					return buildChain(Div().ID("leaf").Height(40).Shrink(0).
						OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
							events = append(events, info)
						}))
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
				t.Cleanup(h.Close)
				noErrors(t, h)
				if !slices.Equal(events, []VisibilityInfo{{true, 1}}) {
					t.Fatalf("depth %d initial events = %v, want visible", depth, events)
				}
				if depth == 8 {
					var allocs float64
					h.do(func() {
						f := h.w.presented
						sc := f.byID.get("s0")
						step := 0
						allocs = testing.AllocsPerRun(50, func() {
							sc.scroll.Y = float32(step % 5)
							step++
							h.w.reconcileVisibility(f)
						})
					})
					if allocs != 0 {
						t.Fatalf("depth=8 inline cap allocs = %v, want 0", allocs)
					}
				}
				h.do(func() {
					h.w.state("s0").setScrollY(100)
					h.w.markDirty()
					h.w.produceFrame(true)
				})
				noErrors(t, h)
				if !slices.Equal(events, []VisibilityInfo{{true, 1}, {false, 0}}) {
					t.Fatalf("depth %d after scroll events = %v, want flip to hidden", depth, events)
				}
			})
		}
	})
}

func TestVisibilityDocumentOrderAndOwnerSlotReplacement(t *testing.T) {
	for round := range 5 {
		mounted := true
		var order []string
		ids := []string{"a", "b", "c", "d"}
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column()
			if mounted {
				for _, id := range ids {
					name := id
					root.Child(Div().ID(name).Width(40).Height(20).Shrink(0).
						OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
							if !info.Visible {
								order = append(order, name)
							}
						}))
				}
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
		update(h, v, func() { mounted = false })
		noErrors(t, h)
		h.Close()
		if !slices.Equal(order, ids) {
			t.Fatalf("round %d unmount order = %v, want %v", round, order, ids)
		}
	}

	// Same ID changing owner View unmounts previous owner before reporting new owner.
	var log []string
	viewA := newView(func(*Cx) Element {
		return Div().ID("shared").Width(60).Height(30).
			OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				log = append(log, fmt.Sprintf("A:%v", info.Visible))
			})
	})
	viewB := newView(func(*Cx) Element {
		return Div().ID("shared").Width(60).Height(30).
			OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				log = append(log, fmt.Sprintf("B:%v", info.Visible))
			})
	})
	useB := false
	root := newView(func(*Cx) Element {
		if useB {
			return Embed(viewB)
		}
		return Embed(viewA)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	update(h, root, func() { useB = true })
	noErrors(t, h)
	if !slices.Equal(log, []string{"A:true", "A:false", "B:true"}) {
		t.Fatalf("owner replacement log = %v, want [A:true A:false B:true]", log)
	}

	// Replacing nodeSlot for the same ID and owner also retires old state before initial report.
	var slotLog []string
	h.do(func() {
		f := h.w.presented
		n := f.byID.get("shared")
		oldSlot := &nodeSlot{}
		newSlot := &nodeSlot{}
		h.w.visStates = map[string]*visState{
			"shared": {
				owner:   n.owner,
				slot:    oldSlot,
				report:  func(_ *Cx, info VisibilityInfo) { slotLog = append(slotLog, fmt.Sprintf("old:%v", info.Visible)) },
				visible: true,
			},
		}
		seen := 0
		var seq uint32
		prevSlot := n.slot
		n.slot = newSlot
		h.w.recordVisibility(n, &visibilityObserver{
			report: func(_ *Cx, info VisibilityInfo) { slotLog = append(slotLog, fmt.Sprintf("new:%v", info.Visible)) },
		}, VisibilityInfo{Visible: true, Ratio: 1}, h.w.nodeTheme(n), 99, &seen, &seq)
		n.slot = prevSlot
		h.w.drainPostCommit()
		h.w.visStates = nil
	})
	if !slices.Equal(slotLog, []string{"old:false", "new:true"}) {
		t.Fatalf("slot replacement log = %v, want [old:false new:true]", slotLog)
	}
}

func TestVisibilityWithThemeRTLAndZeroAllocs(t *testing.T) {
	custom := LightTheme()
	custom.Accent = RGB(0x11aa55)
	var gotAccent Color
	var gotDir LayoutDirection
	v := newView(func(cx *Cx) Element {
		return Div().ID("scroller").Width(200).Height(120).OverflowYScroll().Column().
			LayoutDirection(LayoutDirectionRightToLeft).
			Child(WithTheme(custom, func(*Cx) Element {
				col := Div().ID("themed").Column()
				for i := range 16 {
					idx := i
					if idx == 4 {
						// Keep items cleanly away from the y=120 viewport edge during small scrolls.
						col.Child(Div().ID("gap").Height(200).Shrink(0))
					}
					col.Child(Div().ID(fmt.Sprintf("item%d", idx)).Height(20).Shrink(0).
						OnVisibilityChange(VisibilityOptions{}, func(cx *Cx, _ VisibilityInfo) {
							if idx == 0 {
								gotAccent = cx.Theme().Accent
								gotDir = cx.LayoutDirection()
							}
						}))
				}
				return col
			}))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if gotAccent != custom.Accent || gotDir != LayoutDirectionRightToLeft {
		t.Fatalf("callback cx got accent=%v dir=%v, want %v %v", gotAccent, gotDir, custom.Accent, LayoutDirectionRightToLeft)
	}
	var allocs float64
	h.do(func() {
		f := h.w.presented
		sc := f.byID.get("scroller")
		step := 0
		allocs = testing.AllocsPerRun(50, func() {
			sc.scroll.Y = float32(step % 3)
			step++
			h.w.reconcileVisibility(f)
			if len(h.w.postCommit) != 0 {
				t.Fatalf("unexpected callback during themed steady scroll")
			}
		})
	})
	if allocs != 0 {
		t.Fatalf("WithTheme steady-state reconcileVisibility allocs = %v, want 0", allocs)
	}
}

func TestVisibilityRollbackCloseAbortResizeAndWheel(t *testing.T) {
	// Failed build rollback must not disturb existing visStates or emit false unmount.
	badMargin := false
	var rollbackEvents []VisibilityInfo
	rv := newView(func(*Cx) Element {
		opts := VisibilityOptions{}
		if badMargin {
			opts.Margin = EdgeMargins{Top: float32(math.NaN())}
		}
		return Div().ID("item").Width(60).Height(30).OnVisibilityChange(opts, func(_ *Cx, info VisibilityInfo) {
			rollbackEvents = append(rollbackEvents, info)
		})
	})
	h := NewHeadless(rv, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	update(h, rv, func() { badMargin = true })
	if len(h.Errors()) == 0 {
		t.Fatal("expected invalid margin build error")
	}
	if !slices.Equal(rollbackEvents, []VisibilityInfo{{true, 1}}) {
		t.Fatalf("failed build corrupted visibility state: %v", rollbackEvents)
	}
	update(h, rv, func() { badMargin = false })
	if !slices.Equal(rollbackEvents, []VisibilityInfo{{true, 1}}) {
		t.Fatalf("recovering from failed build emitted spurious callback: %v", rollbackEvents)
	}

	// Closing the window inside an earlier visibility callback aborts subsequent ones in the batch.
	showPair := false
	firstCalled, secondCalled := false, false
	var hc *Headless
	cv := newView(func(*Cx) Element {
		root := Div().ID("root").Column()
		if showPair {
			root.Child(
				Div().ID("first").Width(40).Height(20).OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {
					firstCalled = true
					hc.Window().Close()
				}),
				Div().ID("second").Width(40).Height(20).OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {
					secondCalled = true
				}),
			)
		}
		return root
	})
	hc = NewHeadless(cv, HeadlessOptions{Width: 200, Height: 120, verifyIncremental: true})
	defer hc.Close()
	update(hc, cv, func() { showPair = true })
	if !firstCalled {
		t.Fatal("first visibility callback did not run to close the window")
	}
	if secondCalled {
		t.Fatal("second visibility callback ran after first closed the window")
	}

	// Window resize flips visibility offscreen and back.
	var resizeEvents []VisibilityInfo
	resV := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("top").Height(150).Shrink(0),
			Div().ID("low").Width(80).Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				resizeEvents = append(resizeEvents, info)
			}),
		)
	})
	hr := NewHeadless(resV, HeadlessOptions{Width: 200, Height: 220, verifyIncremental: true})
	t.Cleanup(hr.Close)
	noErrors(t, hr)
	hr.Resize(200, 100, 1)
	noErrors(t, hr)
	hr.Resize(200, 220, 1)
	noErrors(t, hr)
	if !slices.Equal(resizeEvents, []VisibilityInfo{{true, 1}, {false, 0}, {true, 1}}) {
		t.Fatalf("resizeEvents = %v, want [true false true]", resizeEvents)
	}

	// Real wheel scroll via Headless.Scroll flips visibility.
	var wheelEvents []VisibilityInfo
	wv := newView(func(*Cx) Element {
		return Div().ID("scroller").Width(200).Height(100).OverflowYScroll().Column().Child(
			Div().ID("pad").Height(180).Shrink(0),
			Div().ID("target").Height(40).Shrink(0).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				wheelEvents = append(wheelEvents, info)
			}),
			Div().ID("tail").Height(200).Shrink(0),
		)
	})
	hw := NewHeadless(wv, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	t.Cleanup(hw.Close)
	noErrors(t, hw)
	if err := hw.Scroll("scroller", 150); err != nil {
		t.Fatal(err)
	}
	hw.Settle()
	noErrors(t, hw)
	if !slices.Equal(wheelEvents, []VisibilityInfo{{false, 0}, {true, 1}}) {
		t.Fatalf("wheelEvents = %v, want [false true]", wheelEvents)
	}
}

func TestVisibilityNestedMarginGhosts(t *testing.T) {
	// Pure geometric checks guarding against unexpanded inner viewports being
	// revived or double-expanded across outer viewport boundaries.
	cases := []struct {
		name     string
		elem     Rect
		rootClip Rect
		vps      []Rect
		opts     VisibilityOptions
		want     VisibilityInfo
	}{
		{
			name:     "scrolledAboveOuterWithBottomPreload",
			elem:     Rect{0, -180, 100, 40},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, -200, 400, 100}},
			opts:     VisibilityOptions{Margin: EdgeMargins{Bottom: 400}},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "uniformMarginDoesNotDoubleExpandAcrossGap",
			elem:     Rect{0, 610, 100, 40},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, 600, 400, 100}},
			opts:     VisibilityOptions{Margin: UniformMargins(200)},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "mixedNegativeTopExclusionBandBlocksInnerRevival",
			elem:     Rect{0, 10, 100, 30},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, 0, 400, 50}},
			opts:     VisibilityOptions{Margin: EdgeMargins{Top: -50, Bottom: 400}},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "emptyInnerViewportRejected",
			elem:     Rect{0, 10, 100, 30},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, 10, 400, 0}},
			opts:     VisibilityOptions{Margin: UniformMargins(100)},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "innerViewportShrunkEmptyByNegativeMargin",
			elem:     Rect{10, 10, 40, 20},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, 0, 200, 80}},
			opts:     VisibilityOptions{Margin: UniformMargins(-50)},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "outerAndInnerExpandedIntersectionBecomesEmpty",
			elem:     Rect{0, 10, 100, 20},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, -50, 400, 100}},
			opts:     VisibilityOptions{Margin: EdgeMargins{Bottom: -60}},
			want:     VisibilityInfo{false, 0},
		},
		{
			name:     "validNestedPreloadInsideExpandedOuterStillFires",
			elem:     Rect{0, 360, 100, 40},
			rootClip: Rect{0, 0, 400, 300},
			vps:      []Rect{{0, 350, 400, 100}},
			opts:     VisibilityOptions{Margin: EdgeMargins{Bottom: 400}},
			want:     VisibilityInfo{true, 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeVisibility(tc.elem, contentClip, tc.rootClip, tc.vps, tc.opts)
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	// End-to-end scroll check: inner scroller scrolled above outer viewport
	// must stay hidden even with a large Bottom preload margin.
	var targetEvents []VisibilityInfo
	v := newView(func(*Cx) Element {
		return Div().ID("outer").Width(400).Height(300).OverflowYScroll().Column().Child(
			Div().ID("inner").Width(400).Height(100).OverflowYScroll().Column().Shrink(0).Child(
				Div().ID("target").Height(40).Shrink(0).
					OnVisibilityChange(VisibilityOptions{Margin: EdgeMargins{Bottom: 400}}, func(_ *Cx, info VisibilityInfo) {
						targetEvents = append(targetEvents, info)
					}),
				Div().ID("innerPad").Height(200).Shrink(0),
			),
			Div().ID("outerPad").Height(600).Shrink(0),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	h.do(func() {
		h.w.state("outer").setScrollY(200)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if !slices.Equal(targetEvents, []VisibilityInfo{{true, 1}, {false, 0}}) {
		t.Fatalf("targetEvents after scrolling inner above outer = %v, want [true false]", targetEvents)
	}
}

func TestVisibilityOverflowSiblingBranchesAndThemedLayer(t *testing.T) {
	custom := LightTheme()
	custom.Accent = RGB(0x2288dd)
	var branchA, branchB, branchC, layerEvents []VisibilityInfo
	var layerAccent Color

	buildChain := func(leaf Element) Element {
		cur := leaf
		for i := 7; i >= 0; i-- {
			cur = Div().ID(fmt.Sprintf("s%d", i)).
				Width(200).Height(120).OverflowYScroll().Column().Shrink(0).
				Child(cur, Div().ID(fmt.Sprintf("sp%d", i)).Height(400).Shrink(0))
		}
		return cur
	}
	v := newView(func(*Cx) Element {
		siblingContainer := Div().ID("siblings").Column().Shrink(0).Child(
			// branchA appends into vpOverflow[0]; branchB and branchC overwrite vpOverflow[0].
			Div().ID("branchA").Width(200).Height(40).OverflowYScroll().Column().Shrink(0).Child(
				Div().ID("leafA").Height(30).Shrink(0).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						branchA = append(branchA, info)
					}),
			),
			Div().ID("gap").Height(150).Shrink(0),
			Div().ID("branchB").Width(200).Height(40).OverflowYScroll().Column().Shrink(0).Child(
				Div().ID("leafB").Height(30).Shrink(0).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						branchB = append(branchB, info)
					}),
			),
			Div().ID("branchC").Width(200).Height(40).OverflowYScroll().Column().Shrink(0).Child(
				Div().ID("leafC").Height(30).Shrink(0).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						branchC = append(branchC, info)
					}),
			),
		)
		return Div().ID("root").Column().Child(
			buildChain(siblingContainer),
			WithTheme(custom, func(*Cx) Element {
				return Div().ID("themeAnchor").Width(60).Height(20).Shrink(0).Child(
					Anchored(
						Div().ID("themedPopup").Width(80).Height(30).
							OnVisibilityChange(VisibilityOptions{}, func(cx *Cx, info VisibilityInfo) {
								layerAccent = cx.Theme().Accent
								layerEvents = append(layerEvents, info)
							}),
					),
				)
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	t.Cleanup(h.Close)
	noErrors(t, h)
	if !slices.Equal(branchA, []VisibilityInfo{{true, 1}}) ||
		!slices.Equal(branchB, []VisibilityInfo{{false, 0}}) ||
		!slices.Equal(branchC, []VisibilityInfo{{false, 0}}) {
		t.Fatalf("overflow sibling branches got A=%v B=%v C=%v, want [true] [false] [false]", branchA, branchB, branchC)
	}
	if !slices.Equal(layerEvents, []VisibilityInfo{{true, 1}}) || layerAccent != custom.Accent {
		t.Fatalf("themed anchored layer got events=%v accent=%v, want [true] %v", layerEvents, layerAccent, custom.Accent)
	}
	// Make branchC scroll into view while branchB stays out, confirming overwrite leaves no stale entry.
	h.do(func() {
		h.w.state("root/s0/s1/s2/s3/s4/s5/s6/s7/siblings/branchC").setScrollY(0)
		h.w.state("root/s0/s1/s2/s3/s4/s5/s6/s7").setScrollY(120)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	noErrors(t, h)
	if !slices.Equal(branchA, []VisibilityInfo{{true, 1}, {false, 0}}) ||
		!slices.Equal(branchB, []VisibilityInfo{{false, 0}, {true, 1}}) ||
		len(branchC) != 2 || branchC[0] != (VisibilityInfo{false, 0}) ||
		!branchC[1].Visible || math.Abs(float64(branchC[1].Ratio-float32(1.0/3.0))) > 1e-4 {
		t.Fatalf("after scroll overflow sibling branches got A=%v B=%v C=%v", branchA, branchB, branchC)
	}
}
