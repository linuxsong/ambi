package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func dragSplitDivider(t *testing.T, h *Headless, id string, dx, dy float32) {
	t.Helper()
	p, err := h.center(id)
	if err != nil {
		t.Fatal(err)
	}
	h.Drag(p.X, p.Y, p.X+dx, p.Y+dy)
}

func checkSplitWidth(t *testing.T, h *Headless, id string, width float32) {
	t.Helper()
	if got := mustBounds(t, h, id).Width; got != width {
		t.Errorf("%s width = %g, want %g", id, got, width)
	}
}

func setDividerValue(t *testing.T, h *Headless, id, value string) {
	t.Helper()
	c, rev := agentHello(t, h, agent.CapMutate)
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: id, Op: agent.OpSetValue, Value: raw}); err != nil {
		t.Fatal(err)
	}
}

func TestSplitLayoutAndClipping(t *testing.T) {
	var minSide float32
	clicks := 0
	v := newView(func(cx *Cx) Element {
		s := Split("w",
			Pane("a", nil).Size(100).MinSize(minSide),
			Pane("b", nil).MinSize(150),
			Pane("c", Div().ID("hit").OnClick(func(cx *Cx) { clicks++ })).Size(100).MinSize(minSide),
		).SizeFull()
		if minSide > 0 {
			s.MaxWidth(300)
		}
		return Div().Column().Child(s)
	})
	h := headless(t, v)
	for _, tc := range []struct {
		id   string
		x, w float32
	}{{"a", 0, 100}, {"a-divider", 100, 6}, {"b", 106, 188}, {"b-divider", 294, 6}, {"c", 300, 100}} {
		if got, want := mustBounds(t, h, "w/"+tc.id), (Rect{tc.x, 0, tc.w, 300}); got != want {
			t.Errorf("%s bounds = %v, want %v", tc.id, got, want)
		}
	}
	h.Resize(600, 300, 1)
	checkSplitWidth(t, h, "w/a", 100)
	checkSplitWidth(t, h, "w/b", 388)
	checkSplitWidth(t, h, "w/c", 100)
	h.Resize(300, 300, 1)
	checkSplitWidth(t, h, "w/a", 69)
	checkSplitWidth(t, h, "w/b", 150)
	checkSplitWidth(t, h, "w/c", 69)

	update(h, v, func() { minSide = 90 })
	h.Resize(400, 300, 1) // The 300px split overflows into the window.
	checkSplitWidth(t, h, "w/a", 90)
	checkSplitWidth(t, h, "w/b", 150)
	if got := mustBounds(t, h, "w/c"); got.X != 252 || got.Width != 90 {
		t.Fatalf("last pane bounds = %v", got)
	}
	h.ClickAt(290, 100)
	h.ClickAt(310, 100)
	if clicks != 1 {
		t.Errorf("last pane received %d clicks, want only the click inside the split", clicks)
	}
	noErrors(t, h)
}

func TestSplitFlexWeightsAndCaps(t *testing.T) {
	capSizes := false
	v := newView(func(cx *Cx) Element {
		left, right := Pane("a", nil).Size(70).Flex(1), Pane("b", nil).Flex(3)
		if capSizes {
			left.MaxSize(0)
			right.MaxSize(150)
		}
		return Split("w", left, right)
	})
	h := headless(t, v)
	const divider = "w/a-divider"
	if n := h.Find(divider); n == nil || n.Value != "99" {
		t.Fatalf("flexible divider on first frame = %+v, want 99px", n)
	}
	h.Resize(406, 150, 1)
	checkSplitWidth(t, h, "w/a", 100)
	checkSplitWidth(t, h, "w/b", 300)
	if n := h.Find(divider); n == nil || n.Value != "100" {
		t.Errorf("flexible divider after window resize = %+v, want 100px", n)
	}
	update(h, v, func() { capSizes = true })
	checkSplitWidth(t, h, "w/a", 0)
	checkSplitWidth(t, h, "w/b", 150)
	noErrors(t, h)
}

func TestSplitSingleFractionalWeightFillsRemainingSpace(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100), Pane("b", nil).Flex(0.5))
	}))
	checkSplitWidth(t, h, "w/b", 294)
	noErrors(t, h)
}

func TestSplitRelativeWeightsFillAvailableSpace(t *testing.T) {
	for _, weight := range []float32{0.5, 1, 1000, 3e38} {
		t.Run(fmt.Sprint(weight), func(t *testing.T) {
			h := headless(t, newView(func(cx *Cx) Element {
				return Split("w", Pane("a", nil).Flex(weight).MaxSize(20), Pane("b", nil).Flex(weight))
			}))
			h.Resize(206, 150, 1)
			checkSplitWidth(t, h, "w/a", 20)
			checkSplitWidth(t, h, "w/b", 180)
			noErrors(t, h)
		})
	}
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("fixed", nil).Size(100), Pane("tiny", nil).Flex(1e-6))
	}))
	checkSplitWidth(t, h, "w/tiny", 294)
	noErrors(t, h)
}

func TestSplitWeightScaleInvariance(t *testing.T) {
	rng := rand.New(rand.NewSource(1232))
	var weights [5]float32
	var factor float32 = 1
	v := newView(func(cx *Cx) Element {
		var panes []*PaneElement
		for i, weight := range weights {
			p := Pane(fmt.Sprint(i), nil).Flex(weight * factor).OnResize(func(*Cx, float32) {})
			if i == 0 {
				p.MaxSize(12)
			}
			panes = append(panes, p)
		}
		return Split("w", panes...)
	})
	fill := func() {
		for i := range weights {
			weights[i] = float32(math.Ldexp(0.5+rng.Float64(), rng.Intn(21)-10))
		}
		factor = 1
	}
	fill()
	h := headless(t, v)
	h.Resize(569, 150, 1.5)
	for range 30 {
		update(h, v, fill)
		var original [5]Rect
		for i := range weights {
			original[i] = mustBounds(t, h, fmt.Sprint("w/", i))
		}
		power := float32(math.Ldexp(1, rng.Intn(81)-40))
		for _, k := range []float32{power, power * (0.5 + rng.Float32())} {
			update(h, v, func() { factor = k })
			for i := range weights {
				got, want := mustBounds(t, h, fmt.Sprint("w/", i)), original[i]
				tolerance := float32(1.0/1.5 + 1e-4)
				if k == power {
					tolerance = 0
				}
				if !within(got.X, want.X, tolerance) || !within(got.Width, want.Width, tolerance) {
					t.Fatalf("weights %v scaled by %g: pane %d = %v, want %v", weights, k, i, got, want)
				}
			}
		}
	}
	noErrors(t, h)
}

func TestSplitDragBelowUnitTotalKeepsApplicationWeights(t *testing.T) {
	var lastB float32
	weightC := float32(0.5)
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100),
			Pane("b", nil).Flex(0.5).OnResizeEnd(func(cx *Cx, w float32) { lastB = w }),
			Pane("c", nil).Flex(weightC).OnResize(func(cx *Cx, w float32) { weightC = w }))
	}))
	h.Resize(312, 150, 1)
	checkSplitWidth(t, h, "w/b", 100)
	checkSplitWidth(t, h, "w/c", 100)

	// The fixed pane takes 50px from b. The two weights now total 0.75.
	dragSplitDivider(t, h, "w/a-divider", 50, 0)
	checkSplitWidth(t, h, "w/a", 150)
	checkSplitWidth(t, h, "w/b", 50)
	checkSplitWidth(t, h, "w/c", 100)
	if lastB != 0.25 || weightC != 0.5 {
		t.Errorf("weights after growing a = %g, %g; want 0.25, 0.5", lastB, weightC)
	}

	// Splitting the 150px evenly reads b's remembered weight and reports c's
	// controlled weight in the same units.
	dragSplitDivider(t, h, "w/b-divider", 25, 0)
	checkSplitWidth(t, h, "w/b", 75)
	checkSplitWidth(t, h, "w/c", 75)
	if lastB != 0.375 || weightC != 0.375 {
		t.Errorf("weights after growing b = %g, %g; want 0.375, 0.375", lastB, weightC)
	}
	noErrors(t, h)
}

func TestSplitDragRoundTripPreservesWeights(t *testing.T) {
	weights := [3]float32{100, 100, 1}
	var ends [3][]float32
	v := newView(func(cx *Cx) Element {
		var panes []*PaneElement
		for i, weight := range weights {
			p := Pane(fmt.Sprint(i), nil).Flex(weight).
				OnResize(func(cx *Cx, w float32) { weights[i] = w }).
				OnResizeEnd(func(cx *Cx, w float32) { ends[i] = append(ends[i], w) })
			panes = append(panes, p)
		}
		return Split("w", panes...)
	})
	control := headless(t, v)
	control.Resize(3032, 150, 1)
	want := mustBounds(t, control, "w/2").Width
	h := headless(t, v)
	h.Resize(314, 150, 1)
	checkSplitWidth(t, h, "w/0", 150)
	checkSplitWidth(t, h, "w/1", 150)
	checkSplitWidth(t, h, "w/2", 2)
	for i := range 21 {
		delta := float32(7)
		if i == 0 {
			delta = 1
		}
		dragSplitDivider(t, h, "w/0-divider", delta, 0)
		checkSplitWidth(t, h, "w/0", 150+delta)
		dragSplitDivider(t, h, "w/0-divider", -delta, 0)
		checkSplitWidth(t, h, "w/0", 150)
		for j := range 2 {
			if len(ends[j]) != 2*(i+1) || !within(ends[j][2*i+1]/100, 1, 0.000099) {
				t.Fatalf("round trip %d, pane %d end weights = %v", i, j, ends[j])
			}
		}
	}
	if len(ends[2]) != 0 || weights[2] != 1 {
		t.Fatalf("unadjusted pane: end weights %v, current %g", ends[2], weights[2])
	}
	h.Resize(3032, 150, 1)
	checkSplitWidth(t, h, "w/2", want)
	noErrors(t, h)
}

func TestSplitFreePairStopsAtLimits(t *testing.T) {
	for _, tc := range []struct {
		name       string
		maxA, minB float32
	}{
		{"primary maximum", 160, 100},
		{"neighbor minimum", 180, 140},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := headless(t, newView(func(cx *Cx) Element {
				return Split("w", Pane("a", nil).MaxSize(tc.maxA), Pane("b", nil).MinSize(tc.minB), Pane("c", nil))
			}))
			h.Resize(462, 150, 1)
			dragSplitDivider(t, h, "w/a-divider", 10, 0)
			checkSplitWidth(t, h, "w/a", 160)
			checkSplitWidth(t, h, "w/b", 140)
			checkSplitWidth(t, h, "w/c", 150)
			noErrors(t, h)
		})
	}
}

func TestSplitWeightSampleAfterFailedFrame(t *testing.T) {
	invalid := false
	v := newView(func(cx *Cx) Element {
		root := Div().Child(Split("w", Pane("a", nil), Pane("b", nil).Flex(3)).SizeFull())
		if invalid {
			root.Child(Div().ID("w"))
		}
		return root
	})
	h := headless(t, v)
	p := splitPane{fullID: "w/a"}
	check := func(want float32) {
		t.Helper()
		h.do(func() {
			s, exact, ok := p.sample(h.w, false)
			if !ok || s.pixels != 99 || exact != want {
				t.Errorf("sample = %g, exact %g, ok %t; want 99, %g, true", s.pixels, exact, ok, want)
			}
		})
	}
	check(98.5)
	update(h, v, func() { invalid = true })
	if len(h.Errors()) == 0 {
		t.Fatal("duplicate ID should reject the new frame")
	}
	check(99)
}

func TestSplitMixedPairHonorsExactBounds(t *testing.T) {
	for _, tc := range []struct {
		scale, width, fixed, delta, limit float32
	}{
		{0.25, 314, 102, 99, 202},
		{1.25, 215, 40.5, 81.2, 121.75},
	} {
		t.Run(fmt.Sprint(tc.scale), func(t *testing.T) {
			size, weight := tc.fixed, float32(1)
			h := headless(t, newView(func(cx *Cx) Element {
				return Split("w",
					Pane("fixed", nil).Size(size).OnResize(func(cx *Cx, px float32) { size = px }),
					Pane("a", nil).Flex(weight).OnResize(func(cx *Cx, w float32) { weight = w }),
					Pane("b", nil))
			}))
			h.Resize(tc.width, 150, tc.scale)
			third := mustBounds(t, h, "w/b")
			dragSplitDivider(t, h, "w/fixed-divider", tc.delta, 0)
			if size != tc.limit || weight != 0 {
				t.Fatalf("fixed size %g, flexible weight %g; want %g and 0", size, weight, tc.limit)
			}
			checkSplitWidth(t, h, "w/a", 0)
			if got := mustBounds(t, h, "w/b"); got != third {
				t.Errorf("third pane moved: %v -> %v", third, got)
			}
			noErrors(t, h)
		})
	}
}

func TestSplitFlexiblePairHonorsExactBoundsAtLowScale(t *testing.T) {
	weights := [2]float32{102, 100}
	v := newView(func(cx *Cx) Element {
		return Split("w",
			Pane("a", nil).Flex(weights[0]).OnResize(func(cx *Cx, w float32) { weights[0] = w }),
			Pane("b", nil).Flex(weights[1]).OnResize(func(cx *Cx, w float32) { weights[1] = w }),
			Pane("c", nil).Flex(100))
	})
	h := headless(t, v)
	h.Resize(314, 150, 0.25)
	third := mustBounds(t, h, "w/c")
	dragSplitDivider(t, h, "w/a-divider", 99, 0)
	if weights != [2]float32{201, 1} {
		t.Errorf("before reaching the limit: weights = %v, want [201 1]", weights)
	}
	update(h, v, func() { weights = [2]float32{102, 100} })
	setDividerValue(t, h, "w/a-divider", "212")
	if weights != [2]float32{202, 0} {
		t.Errorf("after reaching the limit: weights = %v, want [202 0]", weights)
	}
	if got := mustBounds(t, h, "w/c"); !within(got.X, third.X, 4) || !within(got.Width, third.Width, 4) {
		t.Errorf("third pane moved by more than one device pixel: %v -> %v", third, got)
	}
	noErrors(t, h)
}

func TestSplitMixedPairUsesAllFreePanes(t *testing.T) {
	weight := float32(100)
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("fixed", nil).Size(100),
			Pane("large", nil).Flex(weight).OnResize(func(cx *Cx, w float32) { weight = w }),
			Pane("small", nil))
	}))
	h.Resize(264, 150, 1)
	checkSplitWidth(t, h, "w/large", 150)
	checkSplitWidth(t, h, "w/small", 2)
	dragSplitDivider(t, h, "w/fixed-divider", 10, 0)
	checkSplitWidth(t, h, "w/large", 140)
	checkSplitWidth(t, h, "w/small", 2)
	if !within(weight, 100-10*101.0/152, 1e-4) {
		t.Errorf("large weight = %g, want the free panes' joint conversion ratio", weight)
	}
	noErrors(t, h)
}

func TestSplitDragFromClampedSizeUsesOutsideFlex(t *testing.T) {
	t.Run("fixed and flexible", func(t *testing.T) {
		weightB := float32(1)
		h := headless(t, newView(func(cx *Cx) Element {
			return Split("w", Pane("a", nil).Size(120),
				Pane("b", nil).MinSize(100).Flex(weightB).OnResize(func(cx *Cx, w float32) { weightB = w }),
				Pane("c", nil))
		}))
		h.Resize(282, 150, 1)
		checkSplitWidth(t, h, "w/a", 120)
		checkSplitWidth(t, h, "w/b", 100)
		checkSplitWidth(t, h, "w/c", 50)
		dragSplitDivider(t, h, "w/a-divider", -20, 0)
		checkSplitWidth(t, h, "w/a", 100)
		checkSplitWidth(t, h, "w/b", 120)
		checkSplitWidth(t, h, "w/c", 50)
		if !within(weightB, 120.0/50, 1e-6) {
			t.Errorf("weight of b = %g, want 120px at c's 50px per unit", weightB)
		}
		noErrors(t, h)
	})
	t.Run("two flexible neighbors", func(t *testing.T) {
		h := headless(t, newView(func(cx *Cx) Element {
			return Split("w", Pane("a", nil).MinSize(100), Pane("b", nil), Pane("c", nil))
		}))
		h.Resize(162, 150, 1)
		checkSplitWidth(t, h, "w/a", 100)
		checkSplitWidth(t, h, "w/b", 25)
		checkSplitWidth(t, h, "w/c", 25)
		dragSplitDivider(t, h, "w/a-divider", 20, 0)
		checkSplitWidth(t, h, "w/a", 120)
		checkSplitWidth(t, h, "w/b", 5)
		checkSplitWidth(t, h, "w/c", 25)
		dragSplitDivider(t, h, "w/a-divider", -20, 0)
		checkSplitWidth(t, h, "w/a", 100)
		checkSplitWidth(t, h, "w/b", 25)
		checkSplitWidth(t, h, "w/c", 25)
		noErrors(t, h)
	})
}

func TestSplitMixedPairWithoutFreePanesUsesPartnerRatio(t *testing.T) {
	weight := float32(1)
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("fixed", nil).Size(100),
			Pane("a", nil).MinSize(100).Flex(weight).OnResize(func(cx *Cx, w float32) { weight = w }),
			Pane("b", nil).MaxSize(60))
	}))
	h.Resize(272, 150, 1)
	checkSplitWidth(t, h, "w/a", 100)
	checkSplitWidth(t, h, "w/b", 60)
	dragSplitDivider(t, h, "w/fixed-divider", -20, 0)
	if !within(weight, 1.2, 1e-6) {
		t.Fatalf("a weight = %g, want 120 / 100 from the participating flexible pane", weight)
	}
	checkSplitWidth(t, h, "w/a", 120)
	checkSplitWidth(t, h, "w/b", 60)
	noErrors(t, h)
}

func TestSplitDragSamplesFreePartnerWhenOtherPanesAreClamped(t *testing.T) {
	weights := [2]float32{1, 1}
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w",
			Pane("a", nil).Flex(weights[0]).MinSize(100).OnResize(func(cx *Cx, w float32) { weights[0] = w }),
			Pane("b", nil).Flex(weights[1]).OnResize(func(cx *Cx, w float32) { weights[1] = w }),
			Pane("c", nil).MaxSize(20.25)) // The clamped width rounds down to 20 on screen.
	}))
	h.Resize(182, 150, 1)
	checkSplitWidth(t, h, "w/a", 100)
	checkSplitWidth(t, h, "w/b", 50)
	checkSplitWidth(t, h, "w/c", 20)
	dragSplitDivider(t, h, "w/a-divider", 20, 0)
	checkSplitWidth(t, h, "w/a", 120)
	checkSplitWidth(t, h, "w/b", 30)
	checkSplitWidth(t, h, "w/c", 20)
	if !within(weights[0], 120.0/49.75, 1e-6) || !within(weights[1], 29.75/49.75, 1e-6) {
		t.Errorf("weights = %v, want 120 and 29.75 pixels at b's original 49.75 pixels per unit", weights)
	}
	noErrors(t, h)
}

func TestSplitAdjacentDragReports(t *testing.T) {
	// The final column is outside the adjusted pair in the three-pane cases.
	for _, tc := range []struct {
		name    string
		fixed   []bool
		initial []float32
		delta   float32
		changes []float32 // -1 means the callback must not run
		widths  []float32
	}{
		{"fixed and sole flex", []bool{true, false}, []float32{100, 1}, 20, []float32{120, -1}, []float32{120, 274}},
		{"fixed and flex", []bool{true, false, false}, []float32{100, 1, 1}, 20, []float32{120, 124.0 / 144, -1}, []float32{120, 124, 144}},
		{"flex and fixed", []bool{false, true, false}, []float32{1, 100, 1}, -20, []float32{124.0 / 144, 120, -1}, []float32{124, 120, 144}},
		{"fixed and fixed", []bool{true, true, false}, []float32{100, 80, 1}, 20, []float32{120, 60, -1}, []float32{120, 60, 208}},
		{"flex and flex", []bool{false, false, false}, []float32{1, 2, 1}, 24, []float32{121.0 / 97, 170.0 / 97, -1}, []float32{121, 170, 97}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := slices.Clone(tc.initial)
			changes := make([][]float32, len(values))
			ends := make([][]float32, len(values))
			v := newView(func(cx *Cx) Element {
				var panes []*PaneElement
				for i, value := range values {
					p := Pane(fmt.Sprint(i), nil)
					if tc.fixed[i] {
						p.Flex(2).Size(value)
					} else {
						p.Flex(value)
					}
					p.OnResize(func(cx *Cx, v float32) {
						changes[i] = append(changes[i], v)
						values[i] = v
					}).OnResizeEnd(func(cx *Cx, v float32) { ends[i] = append(ends[i], v) })
					panes = append(panes, p)
				}
				return Split("w", panes...)
			})
			h := headless(t, v)
			dragSplitDivider(t, h, "w/0-divider", tc.delta, 0)
			for i, want := range tc.changes {
				checkSplitWidth(t, h, fmt.Sprint("w/", i), tc.widths[i])
				if want < 0 {
					if len(changes[i]) != 0 || len(ends[i]) != 0 {
						t.Errorf("pane %d unexpectedly reported %v, ends %v", i, changes[i], ends[i])
					}
					continue
				}
				if len(changes[i]) == 0 || !within(values[i], want, 1e-5) || len(ends[i]) != 1 || !within(ends[i][0], want, 1e-5) {
					t.Errorf("pane %d reported %v, ends %v, want final value %g", i, changes[i], ends[i], want)
				}
			}
			noErrors(t, h)
		})
	}
}

func TestSplitDragBoundsAndRounding(t *testing.T) {
	var ends []float32
	v := newView(func(cx *Cx) Element {
		return Split("w",
			Pane("a", nil).Size(100).MinSize(50).MaxSize(130).OnResizeEnd(func(cx *Cx, px float32) { ends = append(ends, px) }),
			Pane("b", nil).Size(80).MinSize(60).MaxSize(90),
			Pane("c", nil),
		)
	})
	h := headless(t, v)
	dragSplitDivider(t, h, "w/a-divider", 100, 0)  // b reaches its minimum first.
	dragSplitDivider(t, h, "w/a-divider", -100, 0) // b reaches its maximum first.
	dragSplitDivider(t, h, "w/a-divider", 7.6, 0)
	dragSplitDivider(t, h, "w/b-divider", 100, 0) // b reaches its own maximum.
	if !slices.Equal(ends, []float32{120, 90, 98}) {
		t.Fatalf("first pane ends = %v", ends)
	}
	checkSplitWidth(t, h, "w/a", 98)
	checkSplitWidth(t, h, "w/b", 90)
	checkSplitWidth(t, h, "w/c", 200)
	noErrors(t, h)
}

func TestSplitDragFromZeroFlex(t *testing.T) {
	var weight float32
	v := newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100),
			Pane("b", nil).OnResize(func(cx *Cx, v float32) { weight = v }),
			Pane("c", nil).MinSize(288))
	})
	h := headless(t, v)
	checkSplitWidth(t, h, "w/b", 0)
	checkSplitWidth(t, h, "w/c", 288)
	dragSplitDivider(t, h, "w/a-divider", -20, 0)
	if !within(weight, 20*2.0/288, 1e-6) {
		t.Fatalf("weight from zero pixels = %g, want 20 × 2 / 288", weight)
	}
	noErrors(t, h)
}

func TestSplitControlledFlexCanReopenFromZero(t *testing.T) {
	weights := [2]float32{1, 1}
	var saved [2]float32
	visible := true
	v := newView(func(cx *Cx) Element {
		if !visible {
			return Div()
		}
		panes := []*PaneElement{Pane("a", nil), Pane("b", nil)}
		for i, p := range panes {
			p.Flex(weights[i]).
				OnResize(func(cx *Cx, w float32) { weights[i] = w }).
				OnResizeEnd(func(cx *Cx, w float32) { saved[i] = w })
		}
		return Split("w", panes...)
	})
	h := headless(t, v)
	const divider = "w/a-divider"
	dragSplitDivider(t, h, divider, -197, 0)
	if saved != [2]float32{0, 2} {
		t.Fatalf("saved weights = %v, want [0 2]", saved)
	}
	update(h, v, func() { visible = false })
	update(h, v, func() { visible, weights = true, saved })
	checkSplitWidth(t, h, "w/a", 0)
	noErrors(t, h)

	h = headless(t, v)
	checkSplitWidth(t, h, "w/a", 0)
	checkSplitWidth(t, h, "w/b", 394)
	dragSplitDivider(t, h, divider, 30, 0)
	if !within(weights[0], 30.0/197, 1e-6) || !within(weights[1], 364.0/197, 1e-6) {
		t.Errorf("weights after reopening = %v", weights)
	}
	checkSplitWidth(t, h, "w/a", 30)
	checkSplitWidth(t, h, "w/b", 364)
	noErrors(t, h)
}

func TestSplitKeepsLastPositiveWeight(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		t.Run(fmt.Sprint("controlled=", controlled), func(t *testing.T) {
			side := float32(100)
			weights := [2]float32{1, 1}
			v := newView(func(cx *Cx) Element {
				fixed := Pane("side", nil).Size(side)
				panes := []*PaneElement{Pane("a", nil), Pane("b", nil)}
				if controlled {
					fixed.OnResize(func(cx *Cx, px float32) { side = px })
				}
				for i, p := range panes {
					p.Flex(weights[i]).OnResizeEnd(func(cx *Cx, w float32) { weights[i] = w })
					if controlled {
						p.OnResize(func(cx *Cx, w float32) { weights[i] = w })
					}
				}
				return Split("w", fixed, panes[0], panes[1])
			})
			h := headless(t, v)
			dragSplitDivider(t, h, "w/a-divider", 144, 0)
			dragSplitDivider(t, h, "w/side-divider", 288, 0)
			checkSplitWidth(t, h, "w/a", 0)
			checkSplitWidth(t, h, "w/b", 0)
			if weights != [2]float32{2, 0} {
				t.Fatalf("weights with no free space = %v, want [2 0]", weights)
			}
			if controlled {
				update(h, v, func() { side -= 100 })
			} else {
				dragSplitDivider(t, h, "w/side-divider", -100, 0)
			}
			checkSplitWidth(t, h, "w/a", 100)
			checkSplitWidth(t, h, "w/b", 0)
			noErrors(t, h)
		})
	}
}

func TestSplitMixedLastPositiveWeight(t *testing.T) {
	for _, action := range []string{"home", "end", "drag"} {
		for _, reply := range []string{"reject", "accept", "explicit-zero"} {
			t.Run(action+"/"+reply, func(t *testing.T) {
				var weight, proposed float32
				v := newView(func(*Cx) Element {
					free := Pane("free", nil).Flex(1)
					controlled := Pane("controlled", nil).Flex(weight).OnResize(func(_ *Cx, value float32) {
						proposed = value
						if reply == "accept" {
							weight = value
						}
					})
					if reply == "explicit-zero" && proposed == 1 {
						free.Flex(0).OnResize(func(*Cx, float32) {})
					}
					if action == "end" {
						return Split("w", controlled, free)
					}
					return Split("w", free, controlled)
				})
				h := headless(t, v)
				lastPositive := float32(1)
				switch action {
				case "drag":
					// The last positive weight before the endpoint differs
					// from both the initial value and the gesture start.
					p, err := h.center("w/free-divider")
					if err != nil {
						t.Fatal(err)
					}
					h.PressAt(p.X, p.Y)
					h.MoveAt(p.X-197, p.Y)
					h.MoveAt(p.X-394, p.Y)
					h.ReleaseAt(p.X-394, p.Y)
					lastPositive = 0.5
				case "home", "end":
					divider := "w/free-divider"
					if action == "end" {
						divider = "w/controlled-divider"
					}
					h.Focus(divider)
					pressKeys(t, h, action)
				}
				if proposed != 1 {
					t.Fatalf("proposed controlled weight = %g, want 1", proposed)
				}
				if reply == "explicit-zero" {
					if !strings.Contains(fmt.Sprint(h.Errors()), "needs at least one positive flexible weight") {
						t.Fatalf("explicit zero weights: errors = %v", h.Errors())
					}
					return
				}
				noErrors(t, h)
				if reply == "accept" {
					checkSplitWidth(t, h, "w/free", 0)
					checkSplitWidth(t, h, "w/controlled", 394)
				} else {
					checkSplitWidth(t, h, "w/free", 394)
					checkSplitWidth(t, h, "w/controlled", 0)
					update(h, v, func() { weight = lastPositive })
					checkSplitWidth(t, h, "w/free", 197)
				}
				checkSplitIdle(t, h)
				noErrors(t, h)
			})
		}
	}
}

func TestSplitKeepsWeightWithoutFlexibleSpace(t *testing.T) {
	var changes, ends []float32
	v := newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(388),
			Pane("b", nil).Flex(2).
				OnResize(func(cx *Cx, x float32) { changes = append(changes, x) }).
				OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }),
			Pane("c", nil))
	})
	h := headless(t, v)
	checkSplitWidth(t, h, "w/b", 0)
	checkSplitWidth(t, h, "w/c", 0)
	dragSplitDivider(t, h, "w/a-divider", -30, 0)
	if len(changes) != 0 || !slices.Equal(ends, []float32{2}) {
		t.Errorf("weight without a pixel ratio: changes %v, ends %v", changes, ends)
	}
	checkSplitWidth(t, h, "w/a", 358)
	checkSplitWidth(t, h, "w/b", 20)
	checkSplitWidth(t, h, "w/c", 10)
	noErrors(t, h)
}

func TestSplitUncontrolledMemory(t *testing.T) {
	showC, flexA, showSplit := true, false, true
	v := newView(func(cx *Cx) Element {
		if !showSplit {
			return Div()
		}
		a := Pane("a", nil).Size(100)
		if flexA {
			a.Flex(1)
		}
		panes := []*PaneElement{a, Pane("b", nil)}
		if showC {
			panes = append(panes, Pane("c", nil).Size(100))
		}
		return Split("w", panes...)
	})
	h := headless(t, v)
	dragSplitDivider(t, h, "w/a-divider", 10, 0)
	dragSplitDivider(t, h, "w/b-divider", -20, 0)
	update(h, v, func() { showC = false })
	checkSplitWidth(t, h, "w/a", 110)
	update(h, v, func() { showC = true })
	checkSplitWidth(t, h, "w/c", 120)
	update(h, v, func() { flexA = true })
	checkSplitWidth(t, h, "w/a", 134)
	update(h, v, func() { flexA = false })
	checkSplitWidth(t, h, "w/a", 100)
	update(h, v, func() { showSplit = false })
	update(h, v, func() { showSplit = true })
	checkSplitWidth(t, h, "w/c", 100)
	noErrors(t, h)
}

func TestSplitControlledEventsBeforeRender(t *testing.T) {
	var changes, ends []float32
	v := newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100).
			OnResize(func(cx *Cx, x float32) { changes = append(changes, x) }).
			OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }),
			Pane("b", nil))
	})
	h := headless(t, v)
	h.Focus("w/a-divider")
	h.do(func() {
		key := platform.KeyEvent{Down: true, Key: "right"}
		h.w.key(key)
		h.w.key(key)
	})
	checkSplitWidth(t, h, "w/a", 100) // The application did not write back.
	if want := []float32{110, 110}; !slices.Equal(changes, want) || !slices.Equal(ends, want) {
		t.Errorf("changes %v, ends %v, want %v", changes, ends, want)
	}
	pressKeys(t, h, "left")
	if !slices.Equal(changes, []float32{110, 110, 90}) {
		t.Errorf("key after render: changes %v", changes)
	}
	noErrors(t, h)
}

func TestSplitResizeEndEvents(t *testing.T) {
	var ends []float32
	show := true
	v := newView(func(cx *Cx) Element {
		if !show {
			return Div()
		}
		return Split("w", Pane("a", nil).Size(100).MinSize(80).MaxSize(130).
			OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }), Pane("b", nil))
	})
	h := headless(t, v)
	const id = "w/a-divider"
	dragSplitDivider(t, h, id, 12, 0)
	h.PressAt(115, 20)
	h.ReleaseAt(115, 20)
	h.Focus(id)
	pressKeys(t, h, "right", "end", "end", "up", "x")
	setDividerValue(t, h, id, "12")
	axAction(h, id, "increment")
	h.Resize(480, 300, 1)
	if want := []float32{112, 112, 122, 130, 130, 80, 90}; !slices.Equal(ends, want) {
		t.Fatalf("end values = %v, want %v", ends, want)
	}

	ends = nil
	h.PressAt(93, 20)
	h.MoveAt(108, 20)
	if len(ends) != 0 {
		t.Fatalf("end before release: %v", ends)
	}
	update(h, v, func() { show = false })
	h.ReleaseAt(108, 20)
	if !slices.Equal(ends, []float32{105}) {
		t.Errorf("cancelled drag ends = %v", ends)
	}
	noErrors(t, h)
}

func checkSplitDividerBackground(t *testing.T, h *Headless, id, step string, want Color) {
	t.Helper()
	var got Color
	var found bool
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(id)
		if n == nil {
			return
		}
		found = true
		s, ok := f.colorTargets[n]
		if !ok {
			s, ok = f.paintOverrides[n]
			if !ok {
				s = n.style
			}
		}
		got = s.bg
	})
	if !found {
		t.Fatalf("%s: missing divider %q", step, id)
	}
	if got != want {
		t.Errorf("%s: %s background = %v, want %v", step, id, got, want)
	}
}

func TestSplitDividerDragFeedback(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100).MaxSize(125), Pane("b", nil), Pane("c", nil))
	}))
	const id = "w/a-divider"
	th := h.w.app.theme
	p := mustBounds(t, h, id).Center()
	h.HoverAt(p.X, p.Y)
	checkSplitDividerBackground(t, h, id, "hover before press", th.SurfaceHover)
	h.PressAt(p.X, p.Y)
	checkSplitDividerBackground(t, h, id, "press", th.Selection)
	for _, step := range []struct {
		offset, width float32
	}{{10, 110}, {20, 120}, {40, 125}, {25, 125}} {
		h.MoveAt(p.X+step.offset, p.Y)
		checkSplitWidth(t, h, "w/a", step.width)
		checkSplitDividerBackground(t, h, id, fmt.Sprintf("drag offset %g", step.offset), th.Selection)
		checkSplitDividerBackground(t, h, "w/b-divider", "other divider during drag", Transparent)
	}
	p = mustBounds(t, h, id).Center()
	h.ReleaseAt(p.X, p.Y)
	checkSplitDividerBackground(t, h, id, "release over divider", th.SurfaceHover)
	h.HoverAt(20, p.Y)
	checkSplitDividerBackground(t, h, id, "pointer leaves divider after release", Transparent)
	if got := h.Focused(); got != id {
		t.Errorf("focus after pointer leaves = %q, want %q", got, id)
	}
	checkSplitWidth(t, h, "w/a", 125)
	noErrors(t, h)
}

func TestSplitDividerCancelledDragFeedback(t *testing.T) {
	show := true
	var ends []float32
	v := newView(func(cx *Cx) Element {
		panes := []*PaneElement{Pane("b", nil), Pane("c", nil)}
		if show {
			a := Pane("a", nil).Size(100).OnResizeEnd(func(_ *Cx, width float32) {
				ends = append(ends, width)
			})
			panes = append([]*PaneElement{a}, panes...)
		}
		return Split("w", panes...)
	})
	h := headless(t, v)
	const id = "w/a-divider"
	p := mustBounds(t, h, id).Center()
	h.PressAt(p.X, p.Y)
	h.MoveAt(p.X+15, p.Y)
	checkSplitDividerBackground(t, h, id, "before cancellation", h.w.app.theme.Selection)

	update(h, v, func() { show = false }) // Remove the captured divider while keeping the Split mounted.
	update(h, v, func() { show = true })
	if !slices.Equal(ends, []float32{115}) {
		t.Errorf("cancelled drag ends = %v, want [115]", ends)
	}
	checkSplitWidth(t, h, "w/a", 115)
	checkSplitDividerBackground(t, h, id, "restored with pointer over divider", h.w.app.theme.SurfaceHover)
	h.HoverAt(20, p.Y)
	checkSplitDividerBackground(t, h, id, "restored with pointer away", Transparent)
	noErrors(t, h)
}

func TestSplitDividerFocusRing(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		vertical  bool
		zoom      float32
	}{
		{name: "horizontal", key: "right", zoom: 1},
		{name: "vertical zoomed", key: "down", vertical: true, zoom: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := headless(t, newView(func(cx *Cx) Element {
				th := cx.Theme()
				s := Split("w", Pane("a", Div().Background(th.Surface)).Size(60), Pane("b", Div().Background(th.Background)))
				if tc.vertical {
					return Div().Column().SizeFull().OverflowHidden().ContentTransform(Transform{Scale: tc.zoom}).
						Child(s.Vertical().Width(180).Height(140))
				}
				return s
			}))
			const id = "w/a-divider"
			pressKeys(t, h, "tab")
			if got := h.Focused(); got != id {
				t.Errorf("Tab focused %q, want %q", got, id)
			}
			checkSplitDividerBackground(t, h, id, "keyboard focus", Transparent)
			h.do(func() {
				f := h.w.presented
				if got := f.focusRings.shown.focus; got != id {
					t.Errorf("shown focus ring = %q, want %q", got, id)
				}
				physical := func(r Rect) scene.Rect {
					return scene.Rect{X: r.X * f.scale, Y: r.Y * f.scale, W: r.Width * f.scale, H: r.Height * f.scale}
				}
				divider := physical(f.byID.get(id).bounds)
				followingPane := physical(f.byID.get("w/b").bounds)
				focusColor := toSceneColor(h.w.app.theme.Focus, 1)
				ringIndex := slices.IndexFunc(f.scene.Quads, func(q scene.Quad) bool {
					return q.BorderColor == focusColor && q.BorderWidth > 0
				})
				if ringIndex < 0 {
					t.Error("no focus ring painted")
					return
				}
				ring := f.scene.Quads[ringIndex]
				inset := tc.zoom * f.scale
				if ring.Bounds != divider.Inset(inset) || ring.BorderWidth != inset || ring.Radii != ([4]float32{}) {
					t.Errorf("focus ring = %+v, want bounds %v, stroke %g, square corners", ring, divider.Inset(inset), inset)
				}
				paintedFollowingPane := false
				for _, q := range f.scene.Quads[ringIndex+1:] {
					if q.Fill.A == 1 {
						paintedFollowingPane = paintedFollowingPane || q.Bounds == followingPane
						if !q.Bounds.Intersect(ring.Bounds).Empty() {
							t.Errorf("later opaque quad %v overlaps focus ring %v", q.Bounds, ring.Bounds)
						}
					}
				}
				if !paintedFollowingPane {
					t.Error("the following pane did not paint an opaque quad after the focus ring")
				}
			})

			pressKeys(t, h, tc.key)
			bounds := mustBounds(t, h, "w/a")
			size := splitAxis(Size{Width: bounds.Width, Height: bounds.Height}, tc.vertical)
			if want := (60 + 10) * tc.zoom; size != want {
				t.Errorf("pane size after %s = %g, want %g", tc.key, size, want)
			}

			p := bounds.Center()
			h.ClickAt(p.X, p.Y) // Move focus away before acquiring it again with the pointer.
			p = mustBounds(t, h, id).Center()
			h.ClickAt(p.X, p.Y)
			if got := h.Focused(); got != id {
				t.Errorf("pointer focused %q, want %q", got, id)
			}
			h.do(func() {
				f := h.w.presented
				if got := f.focusRings.shown.focus; got != "" {
					t.Errorf("pointer focus showed a ring on %q", got)
				}
			})
			noErrors(t, h)
		})
	}
}

func TestSplitStationaryReleaseAtDeviceScale(t *testing.T) {
	var changes, ends []float32
	v := newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100.5).
			OnResize(func(cx *Cx, x float32) { changes = append(changes, x) }).
			OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }),
			Pane("b", nil))
	})
	h := headless(t, v)
	h.Resize(400, 300, 2)
	checkSplitWidth(t, h, "w/a", 100.5)
	p := mustBounds(t, h, "w/a-divider").Center()
	h.PressAt(p.X, p.Y)
	h.ReleaseAt(p.X, p.Y)
	if len(changes) != 0 || !slices.Equal(ends, []float32{100.5}) {
		t.Errorf("stationary release: change %v, end %v", changes, ends)
	}
	noErrors(t, h)
}

func TestSplitReplacingDragNeighborEndsOriginalGesture(t *testing.T) {
	insert := false
	var originalEnds, insertedEnds []float32
	v := newView(func(cx *Cx) Element {
		panes := []*PaneElement{Pane("left", nil).Size(60), Pane("center", nil)}
		if insert {
			panes = append(panes, Pane("extra", nil).Size(20).
				OnResizeEnd(func(cx *Cx, value float32) { insertedEnds = append(insertedEnds, value) }))
		}
		panes = append(panes, Pane("right", nil).Size(100).
			OnResizeEnd(func(cx *Cx, value float32) { originalEnds = append(originalEnds, value) }))
		return Split("w", panes...)
	})
	h := headless(t, v)
	p := mustBounds(t, h, "w/center-divider").Center()
	h.PressAt(p.X, p.Y)
	h.MoveAt(p.X-10, p.Y)
	checkSplitWidth(t, h, "w/right", 110)
	update(h, v, func() { insert = true }) // The captured ID now separates center and extra.
	h.MoveAt(p.X-30, p.Y)
	h.ReleaseAt(p.X-30, p.Y)
	if !slices.Equal(originalEnds, []float32{110}) || len(insertedEnds) != 0 {
		t.Errorf("end values: original right %v, inserted neighbor %v", originalEnds, insertedEnds)
	}
	checkSplitWidth(t, h, "w/right", 110)
	checkSplitWidth(t, h, "w/extra", 20)
	noErrors(t, h)
}

func TestSplitEveryCollapsiblePaneHasADivider(t *testing.T) {
	var layout string
	v := newView(func(cx *Cx) Element {
		panes := make([]*PaneElement, len(layout))
		for i := range layout {
			id := fmt.Sprint(i)
			p := Pane(id, nil).Label(id)
			if layout[i] != 'F' {
				p.Size(40)
			}
			if layout[i] == 'C' {
				p.Collapsible()
			}
			panes[i] = p
		}
		return Split("w", panes...)
	})
	layout = "FF"
	h := headless(t, v)
	var visit func(string)
	visit = func(sequence string) {
		if len(sequence) >= 2 && strings.Contains(sequence, "F") {
			update(h, v, func() { layout = sequence })
			labels := make([]string, len(sequence)-1)
			for i := range labels {
				n := h.Find(fmt.Sprintf("w/%d-divider", i))
				if n == nil {
					t.Fatalf("%s: missing divider %d", sequence, i)
				}
				labels[i] = n.Label
			}
			for i := range sequence {
				if sequence[i] == 'C' && !slices.Contains(labels, fmt.Sprintf("Resize %d", i)) {
					t.Fatalf("%s: pane %d has no divider in %v", sequence, i, labels)
				}
			}
		}
		if len(sequence) < 5 {
			for _, kind := range "FSC" { // Flexible, fixed size, collapsible fixed size.
				visit(sequence + string(kind))
			}
		}
	}
	visit("")
	noErrors(t, h)
}

func TestSplitTrailingCollapsiblePanes(t *testing.T) {
	for _, action := range []string{"enter", "left", "increment", "drag", "set_value"} {
		t.Run(action, func(t *testing.T) {
			var ends []float32
			h := headless(t, newView(func(cx *Cx) Element {
				return Split("w", Pane("main", nil),
					Pane("b", nil).Size(180).MinSize(40).Label("B").Collapsible(),
					Pane("c", nil).Size(120).MinSize(80).Label("C").Collapsible().Collapsed(true).
						OnResizeEnd(func(cx *Cx, size float32) { ends = append(ends, size) }))
			}))
			const divider = "w/b-divider"
			n := h.Find(divider)
			if n == nil || n.Label != "Resize C" || n.Value != "0" || n.Min == nil || *n.Min != 0 {
				t.Fatalf("collapsed C: %+v", n)
			}
			if n := h.Find("w/main-divider"); n == nil || n.Label != "Resize B" {
				t.Fatalf("divider for B: %+v", n)
			}
			h.Focus(divider)
			want := float32(120)
			switch action {
			case "enter", "left":
				pressKeys(t, h, action)
			case "increment":
				axAction(h, divider, action)
			case "drag":
				dragSplitDivider(t, h, divider, -90, 0)
				want = 90
			case "set_value":
				setDividerValue(t, h, divider, "90")
				want = 90
			}
			checkSplitWidth(t, h, "w/c", want)
			if want == 120 && len(ends) != 0 {
				t.Fatalf("restoring C with %s reported resize ends %v", action, ends)
			}
			if n := h.Find(divider); n.Min == nil || *n.Min != 0 || n.Value != fmt.Sprint(want) {
				t.Fatalf("open C: %+v", n)
			}
			pressKeys(t, h, "home", "right")
			checkSplitWidth(t, h, "w/c", 80) // Decreasing at the minimum keeps it open.
			noErrors(t, h)
		})
	}
}

func TestSplitLeadingCollapsiblePanesVertical(t *testing.T) {
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("b", nil).Size(120).MinSize(80).Label("B").Collapsible().Collapsed(true),
			Pane("c", nil).Size(130).Label("C").Collapsible(), Pane("main", nil)).Vertical()
	}))
	const divider = "w/b-divider"
	if b, c := h.Find(divider), h.Find("w/c-divider"); b == nil || c == nil || b.Label != "Resize B" || c.Label != "Resize C" {
		t.Fatalf("leading vertical dividers: %+v and %+v", b, c)
	}
	h.Focus(divider)
	pressKeys(t, h, "down")
	if got := mustBounds(t, h, "w/b").Height; got != 120 {
		t.Errorf("down reopened B to %v, want 120", got)
	}
	noErrors(t, h)
}

func TestSplitTrailingPrimary(t *testing.T) {
	for _, vertical := range []bool{false, true} {
		t.Run(fmt.Sprint("vertical=", vertical), func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				s := Split("w", Pane("a", nil).Size(50), Pane("b", nil).MinSize(120),
					Pane("c", nil).Size(80).MinSize(40).MaxSize(160).Label("Panel"))
				if vertical {
					s.Vertical()
				}
				return s
			})
			h := headless(t, v)
			const divider = "w/b-divider"
			check := func(want float32) {
				t.Helper()
				b := mustBounds(t, h, "w/c")
				size := b.Width
				if vertical {
					size = b.Height
				}
				if size != want {
					t.Fatalf("trailing pane size = %g, want %g", size, want)
				}
			}
			less, more, hi := "right", "left", float32(160)
			if vertical {
				less, more, hi = "down", "up", 118 // 300 - 50 - 12 - 120
				if got := mustBounds(t, h, divider); got != (Rect{0, 214, 400, 6}) {
					t.Fatalf("bottom divider bounds = %v", got)
				}
				dragSplitDivider(t, h, divider, 0, -12)
			} else {
				dragSplitDivider(t, h, divider, -12, 0)
			}
			check(92)
			h.Focus(divider)
			pressKeys(t, h, more)
			check(102)
			pressKeys(t, h, less)
			check(92)
			axAction(h, divider, "increment")
			check(102)
			axAction(h, divider, "decrement")
			check(92)
			pressKeys(t, h, "home")
			check(40)
			pressKeys(t, h, "end")
			check(hi)
			noErrors(t, h)
		})
	}
}

func TestSplitZoomDrag(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Column().SizeFull().OverflowHidden().ContentTransform(Transform{Scale: 2}).
			Child(Split("w", Pane("a", nil).Size(60), Pane("b", nil)).Width(180).Height(100))
	})
	h := headless(t, v)
	dragSplitDivider(t, h, "w/a-divider", 20, 0)
	checkSplitWidth(t, h, "w/a", 140)
	if n := h.Find("w/a-divider"); n == nil || n.Value != "70" {
		t.Errorf("divider after zoomed drag: %+v", n)
	}
	noErrors(t, h)
}

func TestSplitPaneSemanticsAndIdentity(t *testing.T) {
	insert := false
	v := newView(func(cx *Cx) Element {
		panes := []*PaneElement{
			Pane("a", Button("open", "Open")).Size(70), Pane("b", nil),
			Pane("c", nil).Size(100).MinSize(40).MaxSize(180).Label("Details"),
		}
		if insert {
			panes = append([]*PaneElement{Pane("extra", nil).Size(20)}, panes...)
		}
		return Split("w", panes...)
	})
	h := headless(t, v)
	const id = "w/b-divider"
	if n := h.Find("w/c"); n == nil || n.Role != "group" || n.Label != "Details" {
		t.Fatalf("labeled pane = %+v", n)
	}
	if n := h.Find(id); n == nil || n.Role != "separator" || n.Label != "Resize Details" ||
		n.Value != "100" || n.Min == nil || *n.Min != 40 || n.Max != nil {
		t.Fatalf("labeled divider = %+v", n)
	}
	if n := h.Find("w/a-divider"); n == nil || n.Label != "" {
		t.Fatalf("unlabeled divider = %+v", n)
	}
	if h.Find("w/a") != nil || h.Find("w/b") != nil || h.Find("w/a/open") == nil {
		t.Fatal("unlabeled pane should expose its content directly")
	}
	h.Focus(id)
	if err := h.Hover(id); err != nil {
		t.Fatal(err)
	}
	update(h, v, func() { insert = true }) // The fixed trailing pane keeps the divider under the pointer.
	var hovered bool
	h.do(func() { hovered = h.w.states[id] != nil && h.w.states[id].hovered })
	if h.Focused() != id || !hovered {
		t.Errorf("after insertion: focus %q, hovered %v", h.Focused(), hovered)
	}
	noErrors(t, h)
}

func TestSplitNestedAxes(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Split("workbench",
			Pane("left", nil).Size(60),
			Pane("center", Split("stack", Pane("editor", nil), Pane("panel", nil).Size(70)).Vertical()),
			Pane("right", nil).Size(80))
	})
	h := headless(t, v)
	const center = "workbench/center"
	const panel = center + "/stack/panel"
	dragSplitDivider(t, h, "workbench/left-divider", 20, 0)
	if got := mustBounds(t, h, panel); got != (Rect{86, 230, 228, 70}) {
		t.Fatalf("inner panel after outer drag = %v", got)
	}
	dragSplitDivider(t, h, center+"/stack/editor-divider", 0, -30)
	if got := mustBounds(t, h, panel); got != (Rect{86, 200, 228, 100}) {
		t.Errorf("inner panel after inner drag = %v", got)
	}
	checkSplitWidth(t, h, "workbench/left", 80)
	checkSplitWidth(t, h, "workbench/right", 80)
	noErrors(t, h)
}

func TestSplitBuildErrors(t *testing.T) {
	good := func() *PaneElement { return Pane("good", nil) }
	for _, tc := range []struct {
		name, want string
		split      *SplitElement
	}{
		{"split ID", "ID", Split("", good(), Pane("x", nil))},
		{"too few panes", "two", Split("w", good())},
		{"nil pane", "nil", Split("w", good(), nil)},
		{"empty pane ID", "ID", Split("w", good(), Pane("", nil))},
		{"duplicate pane ID", "duplicate", Split("w", good(), good())},
		{"divider suffix", "-divider", Split("w", good(), Pane("other-divider", nil))},
		{"all weights zero", "positive", Split("w", good().Flex(0), Pane("other", nil).Flex(0))},
		{"no flex", "flex", Split("w", good().Size(10), Pane("other", nil).Size(20))},
		{"inverted limits", "MinSize", Split("w", good().MinSize(20).MaxSize(10), Pane("other", nil))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkSplitError(t, tc.split, tc.want)
		})
	}
	for _, setter := range []struct {
		name string
		set  func(*PaneElement, float32) *PaneElement
	}{
		{"Size", (*PaneElement).Size}, {"MinSize", (*PaneElement).MinSize},
		{"MaxSize", (*PaneElement).MaxSize}, {"Flex", (*PaneElement).Flex},
	} {
		values := []float32{-1, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))}
		for _, val := range values {
			t.Run(fmt.Sprint(setter.name, "/", val), func(t *testing.T) {
				checkSplitError(t, Split("w", setter.set(good(), val), Pane("other", nil)), setter.name)
			})
		}
	}
	// Both nil interfaces and typed nil content are empty panes, like Div.Child.
	var empty *DivElement
	h := headless(t, newView(func(cx *Cx) Element { return Split("w", Pane("a", empty), Pane("b", nil)) }))
	noErrors(t, h)
}

func checkSplitError(t *testing.T, s *SplitElement, want string) {
	t.Helper()
	h := headless(t, newView(func(cx *Cx) Element { return Div().ID("root").Child(s) }))
	scope := "root"
	if s.id != "" {
		scope += "/" + s.id
	}
	for _, err := range h.Errors() {
		if strings.Contains(err.Error(), scope) && strings.Contains(strings.ToLower(err.Error()), strings.ToLower(want)) {
			return
		}
	}
	t.Errorf("errors %v, want Split path %q and %q", h.Errors(), scope, want)
}

func TestSplitDragCollapseUndoesBothPanes(t *testing.T) {
	size, weight := float32(100), float32(1)
	var ends [2][]float32
	collapsed := false
	var toggles []bool
	v := newView(func(cx *Cx) Element {
		return Split("w",
			Pane("a", nil).Size(size).MinSize(60).Collapsible().Collapsed(collapsed).
				OnCollapse(func(cx *Cx, value bool) { toggles = append(toggles, value); collapsed = value }).
				OnResize(func(cx *Cx, px float32) { size = px }).
				OnResizeEnd(func(cx *Cx, px float32) { ends[0] = append(ends[0], px) }),
			Pane("b", nil).Flex(weight).
				OnResize(func(cx *Cx, share float32) { weight = share }).
				OnResizeEnd(func(cx *Cx, share float32) { ends[1] = append(ends[1], share) }),
			Pane("c", nil))
	})
	h := headless(t, v)
	const id = "w/a-divider"
	h.PressAt(103, 50)
	h.MoveAt(73, 50)
	if size != 70 || !within(weight, 174.0/144, 1e-6) || collapsed {
		t.Fatalf("before snap: size %g, weight %g, collapsed %v", size, weight, collapsed)
	}
	h.MoveAt(33, 50) // At exactly half of MinSize the pane is still open.
	if size != 60 || !within(weight, 184.0/144, 1e-6) || collapsed {
		t.Fatalf("at threshold: size %g, weight %g, collapsed %v", size, weight, collapsed)
	}
	h.MoveAt(32, 50)
	checkSplitWidth(t, h, "w/a", 0)
	checkSplitWidth(t, h, "w/b", 194)
	checkSplitWidth(t, h, "w/c", 194)
	if n := h.Find(id); n == nil || n.Value != "0" || n.Bounds[2] != 6 {
		t.Fatalf("collapsed divider = %+v", n)
	}
	if size != 100 || weight != 1 || !collapsed || len(ends[0])+len(ends[1]) != 0 {
		t.Fatalf("snapped: saved size %g, weight %g, collapsed %v, ends %v", size, weight, collapsed, ends)
	}
	h.ReleaseAt(32, 50)
	if !slices.Equal(ends[0], []float32{100}) || !slices.Equal(ends[1], []float32{1}) {
		t.Fatalf("ends after snap %v", ends)
	}

	// Pull from the collapsed edge, through the threshold, up to 70px.
	h.PressAt(3, 50)
	h.MoveAt(28, 50)
	checkSplitWidth(t, h, "w/a", 0)
	h.MoveAt(34, 50)
	checkSplitWidth(t, h, "w/a", 60)
	h.MoveAt(73, 50)
	h.ReleaseAt(73, 50)
	checkSplitWidth(t, h, "w/a", 70)
	checkSplitWidth(t, h, "w/b", 124)
	checkSplitWidth(t, h, "w/c", 194)
	if !slices.Equal(toggles, []bool{true, false}) || !slices.Equal(ends[0], []float32{100, 70}) || len(ends[1]) != 2 || !within(ends[1][1], 124.0/194, 1e-6) {
		t.Errorf("after reopening: toggles %v, ends %v", toggles, ends)
	}
	noErrors(t, h)
}

func TestSplitDragAcrossSnapThresholdAndBack(t *testing.T) {
	var ends []float32
	v := newView(func(cx *Cx) Element {
		return Split("w", Pane("a", nil).Size(100).MinSize(60).Collapsible().
			OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }), Pane("b", nil))
	})
	h := headless(t, v)
	h.PressAt(103, 50)
	h.MoveAt(20, 50)
	checkSplitWidth(t, h, "w/a", 0)
	h.MoveAt(64, 50)
	checkSplitWidth(t, h, "w/a", 61)
	h.MoveAt(32, 50)
	h.ReleaseAt(32, 50)
	checkSplitWidth(t, h, "w/a", 0)
	if !slices.Equal(ends, []float32{100}) {
		t.Errorf("crossing the threshold repeatedly in one drag: ends %v", ends)
	}
	h.Focus("w/a-divider")
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/a", 100)
	noErrors(t, h)
}

func TestSplitControlledCollapseBeforeRender(t *testing.T) {
	collapsed, accept := false, true
	var requests []bool
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("side", nil).Size(100).MinSize(40).Collapsible().Collapsed(collapsed).
			OnCollapse(func(cx *Cx, value bool) {
				requests = append(requests, value)
				if accept {
					collapsed = value
				}
			}), Pane("rest", nil))
	}))
	h.Focus("w/side-divider")
	for _, next := range []KeyName{KeyEnter, KeyRight} {
		h.do(func() {
			requests = nil
			h.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnter)})
			h.w.key(platform.KeyEvent{Down: true, Key: string(next)})
		})
		if !slices.Equal(requests, []bool{true, false}) {
			t.Fatalf("Enter followed by %s: requests %v", next, requests)
		}
		checkSplitWidth(t, h, "w/side", 100)
	}

	h.do(func() { accept, requests = false, nil })
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/side", 100)
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/side", 100)
	if !slices.Equal(requests, []bool{true, true}) {
		t.Errorf("rejected requests across frames: %v", requests)
	}
	noErrors(t, h)
}

func TestSplitCollapsedBoundaryKeys(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		t.Run(fmt.Sprintf("controlled=%t", controlled), func(t *testing.T) {
			collapsed := true
			var ends []float32
			var requests []bool
			h := headless(t, newView(func(cx *Cx) Element {
				side := Pane("side", nil).Size(100).MinSize(40).MaxSize(180).
					Collapsible().Collapsed(collapsed).
					OnResizeEnd(func(cx *Cx, size float32) { ends = append(ends, size) })
				if controlled {
					side.OnCollapse(func(cx *Cx, value bool) {
						requests = append(requests, value)
						collapsed = value
					})
				}
				return Split("w", Pane("main", nil), side)
			}))
			h.Focus("w/main-divider")
			// The primary pane follows the divider, so Right decreases its size.
			pressKeys(t, h, "home", "right")
			checkSplitWidth(t, h, "w/side", 0)
			if !slices.Equal(ends, []float32{100, 100}) || len(requests) != 0 {
				t.Fatalf("Home and Right while collapsed: resize ends %v, collapse requests %v", ends, requests)
			}
			pressKeys(t, h, "end")
			checkSplitWidth(t, h, "w/side", 100)
			if !slices.Equal(ends, []float32{100, 100}) || (controlled && !slices.Equal(requests, []bool{false})) {
				t.Fatalf("first End: resize ends %v, collapse requests %v", ends, requests)
			}
			pressKeys(t, h, "end")
			checkSplitWidth(t, h, "w/side", 180)
			if !slices.Equal(ends, []float32{100, 100, 180}) || (controlled && !slices.Equal(requests, []bool{false})) {
				t.Errorf("second End: resize ends %v, collapse requests %v", ends, requests)
			}
			noErrors(t, h)
		})
	}
}

func TestSplitReopenThenEndConservesPair(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		for _, first := range []KeyName{KeyEnter, KeyEnd} {
			for _, sameFrame := range []bool{false, true} {
				t.Run(fmt.Sprintf("controlled=%t/%s/same-frame=%t", controlled, first, sameFrame), func(t *testing.T) {
					collapsed := true
					var minimum float32
					if first == KeyEnter {
						minimum = 40
					}
					var ends []float32
					h := headless(t, newView(func(cx *Cx) Element {
						side := Pane("side", nil).Size(100).MinSize(40).Collapsible().Collapsed(collapsed).
							OnResizeEnd(func(cx *Cx, px float32) { ends = append(ends, px) })
						if controlled {
							side.OnCollapse(func(cx *Cx, value bool) { collapsed = value })
						}
						return Split("w", Pane("main", nil).MinSize(minimum), side)
					}))
					h.Focus("w/main-divider")
					if sameFrame {
						h.do(func() {
							h.w.key(platform.KeyEvent{Down: true, Key: string(first)})
							h.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnd)})
						})
					} else {
						pressKeys(t, h, string(first), "end")
					}
					limit := 394 - minimum
					if !slices.Equal(ends, []float32{limit}) {
						t.Fatalf("resize ends %v, want [%g]", ends, limit)
					}
					checkSplitWidth(t, h, "w/side", limit)
					noErrors(t, h)
				})
			}
		}
	}
}

type splitRowEvent struct {
	pane, kind string
	value      float32
}

type splitRowResult struct {
	events []splitRowEvent
	sizes  [3]float32
}

type splitRowCase struct {
	name                                  string
	values, minimums                      [3]float32
	fixed                                 [3]bool
	closed, vertical, styled, wideContent bool
	inputs                                []func(*testing.T, *Headless)
	want                                  *splitRowResult
}

func splitRowKey(id string, key KeyName) func(*testing.T, *Headless) {
	return func(t *testing.T, h *Headless) {
		h.w.setFocus(id, true)
		if !h.w.key(platform.KeyEvent{Down: true, Key: string(key)}) {
			t.Errorf("%s did not handle %s", id, key)
		}
	}
}

func splitRowAgentValue(id, value string) func(*testing.T, *Headless) {
	return func(t *testing.T, h *Headless) {
		session := agentSession{app: h.app, granted: Mutate, hello: true}
		_, err := session.act(h.w, agent.ActParams{
			Rev: h.w.semRev, Target: id, Op: agent.OpSetValue, Value: []byte(fmt.Sprintf("%q", value)),
		})
		if err != nil {
			t.Errorf("Agent set_value: %v", err)
		}
	}
}

func checkSplitRowInputs(t *testing.T, tc splitRowCase) {
	t.Helper()
	for _, controlled := range []bool{false, true} {
		t.Run(fmt.Sprintf("controlled=%t", controlled), func(t *testing.T) {
			run := func(t *testing.T, sameFrame bool) splitRowResult {
				var result splitRowResult
				values, closed := tc.values, tc.closed
				h := headless(t, newView(func(cx *Cx) Element {
					panes := make([]*PaneElement, len(values))
					for i, id := range []string{"a", "b", "c"} {
						var content Element
						if tc.wideContent && i == 0 {
							content = Div().Width(600).MinWidth(600)
						}
						p := Pane(id, content).MinSize(tc.minimums[i]).
							OnResizeEnd(func(_ *Cx, value float32) {
								result.events = append(result.events, splitRowEvent{id, "end", value})
							})
						if tc.fixed[i] {
							p.Size(values[i])
						} else {
							p.Flex(values[i])
						}
						if i == 2 {
							p.Collapsible().Collapsed(closed)
							if controlled {
								p.OnCollapse(func(_ *Cx, value bool) {
									closed = value
									var state float32
									if closed {
										state = 1
									}
									result.events = append(result.events, splitRowEvent{id, "collapse", state})
								})
							}
						}
						if controlled {
							p.OnResize(func(_ *Cx, value float32) {
								values[i] = value
								result.events = append(result.events, splitRowEvent{id, "resize", value})
							})
						}
						panes[i] = p
					}
					split := Split("w", panes...)
					if tc.vertical {
						return split.Vertical()
					}
					if tc.styled {
						return Div().Column().Padding(0.4).Child(
							split.Grow(1).Padding(0.8).Gap(1.2).BorderWidth(0.6))
					}
					return split
				}))
				if tc.vertical || tc.styled {
					h.Resize(400, 400, 1.25)
				}
				if sameFrame {
					h.do(func() {
						for _, input := range tc.inputs {
							input(t, h)
						}
					})
				} else {
					for _, input := range tc.inputs {
						h.do(func() { input(t, h) })
					}
				}
				checkSplitIdle(t, h)
				noErrors(t, h)
				for i, id := range []string{"w/a", "w/b", "w/c"} {
					b := mustBounds(t, h, id)
					result.sizes[i] = splitAxis(Size{b.Width, b.Height}, tc.vertical)
				}
				return result
			}
			separate, same := run(t, false), run(t, true)
			if tc.want != nil {
				var wantEvents []splitRowEvent
				for _, e := range tc.want.events {
					if controlled || e.kind == "end" {
						wantEvents = append(wantEvents, e)
					}
				}
				if separate.sizes != tc.want.sizes || !slices.Equal(separate.events, wantEvents) {
					t.Errorf("separate frames = %+v, want sizes %v and events %v", separate, tc.want.sizes, wantEvents)
				}
			}
			if same.sizes != separate.sizes || !slices.Equal(same.events, separate.events) {
				t.Errorf("one frame = %+v, separate frames = %+v", same, separate)
			}
		})
	}
}

func TestSplitCollapsePredictsWholeRow(t *testing.T) {
	cEnter := splitRowKey("w/b-divider", KeyEnter)
	cEnd := splitRowKey("w/b-divider", KeyEnd)
	bLarger := splitRowKey("w/a-divider", KeyLeft)
	for _, tc := range []splitRowCase{
		{
			name: "restore then maximize", values: [3]float32{1, 100, 100},
			fixed: [3]bool{false, true, true}, closed: true,
			inputs: []func(*testing.T, *Headless){cEnter, cEnd},
			want: &splitRowResult{sizes: [3]float32{188, 0, 200}, events: []splitRowEvent{
				{"c", "collapse", 0}, {"c", "resize", 200}, {"b", "resize", 0}, {"c", "end", 200}, {"b", "end", 0},
			}},
		},
		{
			name: "neighbor minimum", values: [3]float32{1, 100, 100},
			fixed: [3]bool{false, true, true}, closed: true, minimums: [3]float32{0, 60, 0},
			inputs: []func(*testing.T, *Headless){cEnter, cEnd},
			want: &splitRowResult{sizes: [3]float32{188, 60, 140}, events: []splitRowEvent{
				{"c", "collapse", 0}, {"c", "resize", 140}, {"b", "resize", 60}, {"c", "end", 140}, {"b", "end", 60},
			}},
		},
		{
			name: "collapse then resize on another divider", values: [3]float32{1, 100, 100},
			fixed:  [3]bool{false, true, true},
			inputs: []func(*testing.T, *Headless){cEnter, bLarger},
			want: &splitRowResult{sizes: [3]float32{278, 110, 0}, events: []splitRowEvent{
				{"c", "collapse", 1}, {"b", "resize", 110}, {"b", "end", 110},
			}},
		},
		{
			name: "scaled styled split with wide content", values: [3]float32{1, 1, 220.5},
			fixed: [3]bool{false, false, true}, closed: true, styled: true, wideContent: true,
			inputs: []func(*testing.T, *Headless){cEnd, splitRowKey("w/b-divider", KeyRight), splitRowKey("w/b-divider", KeyRight)},
		},
		{
			name: "vertical accessibility and agent", values: [3]float32{1, 1, 220.5},
			fixed: [3]bool{false, false, true}, closed: true, vertical: true,
			inputs: func() []func(*testing.T, *Headless) {
				var genAfterAX uint64
				return []func(*testing.T, *Headless){
					func(_ *testing.T, h *Headless) {
						(*platformHandler)(h.w).AXAction("w/b-divider", "increment")
						genAfterAX = h.w.gen
					},
					func(t *testing.T, h *Headless) {
						session := agentSession{app: h.app, granted: Mutate, hello: true}
						params := agent.ActParams{
							Rev: h.w.semRev, Target: "w/b-divider", Op: agent.OpSetValue, Value: []byte(`"210"`),
						}
						if h.w.gen == genAfterAX {
							_, err := session.act(h.w, params)
							if err == nil || err.Code != agent.ErrStale {
								t.Fatalf("Agent set_value with pre-flush rev = %v, want ErrStale", err)
							}
							params.Rev = h.w.semRev
						}
						if _, err := session.act(h.w, params); err != nil {
							t.Errorf("Agent set_value: %v", err)
						}
					},
				}
			}(),
		},
		{
			name: "agent restores and resizes before key", values: [3]float32{1, 1, 220},
			fixed: [3]bool{false, false, true}, closed: true, minimums: [3]float32{0, 0, 60},
			inputs: []func(*testing.T, *Headless){splitRowAgentValue("w/b-divider", "150"), splitRowKey("w/b-divider", KeyRight)},
		},
		{
			name: "drag snap then resize on another divider", values: [3]float32{1, 100, 100},
			fixed: [3]bool{false, true, true}, minimums: [3]float32{0, 0, 60},
			inputs: []func(*testing.T, *Headless){
				func(t *testing.T, h *Headless) {
					n := h.w.presentedNode("w/b-divider")
					if n == nil {
						t.Error("no divider to drag")
						return
					}
					x, y := n.bounds.X+n.bounds.Width/2, n.bounds.Y+50
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: x, Y: y, Clicks: 1, Button: platform.PointerButtonPrimary})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: x + 85, Y: y, Clicks: 1})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: x + 85, Y: y, Clicks: 1, Button: platform.PointerButtonPrimary})
				},
				bLarger,
			},
			want: &splitRowResult{sizes: [3]float32{278, 110, 0}, events: []splitRowEvent{
				{"c", "collapse", 1}, {"c", "end", 100}, {"b", "end", 100}, {"b", "resize", 110}, {"b", "end", 110},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSplitRowInputs(t, tc) })
	}
}

func TestSplitReopenPredictsWholeRow(t *testing.T) {
	for _, tc := range []struct {
		next KeyName
		want splitRowResult
	}{
		{KeyRight, splitRowResult{sizes: [3]float32{84, 94, 210}, events: []splitRowEvent{
			{"c", "collapse", 0}, {"c", "resize", 210}, {"b", "resize", 94.0 / 84.0}, {"c", "end", 210}, {"b", "end", 94.0 / 84.0},
		}}},
		{KeyEnd, splitRowResult{sizes: [3]float32{84, 0, 304}, events: []splitRowEvent{
			{"c", "collapse", 0}, {"c", "resize", 304}, {"b", "resize", 0}, {"c", "end", 304}, {"b", "end", 0},
		}}},
	} {
		t.Run(string(tc.next), func(t *testing.T) {
			checkSplitRowInputs(t, splitRowCase{
				values: [3]float32{1, 1, 220}, fixed: [3]bool{false, false, true}, closed: true,
				inputs: []func(*testing.T, *Headless){splitRowKey("w/b-divider", KeyEnd), splitRowKey("w/b-divider", tc.next)},
				want:   &tc.want,
			})
		})
	}
}

func TestSplitRepeatedResizePredictsWholeRow(t *testing.T) {
	aLarger := splitRowKey("w/a-divider", KeyRight)
	bLarger := splitRowKey("w/a-divider", KeyLeft)
	cLarger := splitRowKey("w/b-divider", KeyLeft)
	for _, tc := range []splitRowCase{
		{
			name: "flexible pair on device pixels", values: [3]float32{1, 1, 120.5},
			fixed: [3]bool{false, false, true}, closed: true, styled: true,
			inputs: []func(*testing.T, *Headless){aLarger, aLarger, aLarger},
		},
		{
			name: "fixed pane to the exact limit", values: [3]float32{1, 100, 100},
			fixed: [3]bool{false, true, true}, closed: true, styled: true,
			inputs: []func(*testing.T, *Headless){bLarger, splitRowKey("w/a-divider", KeyEnd)},
		},
		{
			name: "across dividers", values: [3]float32{1, 1, 120.5},
			fixed: [3]bool{false, false, true}, styled: true,
			inputs: []func(*testing.T, *Headless){aLarger, cLarger, aLarger},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSplitRowInputs(t, tc) })
	}
}

func TestSplitDragSnapThenKeysBeforeRender(t *testing.T) {
	var ends []float32
	h := headless(t, newView(func(cx *Cx) Element {
		return Split("w", Pane("side", nil).Size(100).MinSize(60).Collapsible().
			OnResizeEnd(func(cx *Cx, px float32) { ends = append(ends, px) }), Pane("main", nil))
	}))
	h.PressAt(103, 50)
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 20, Y: 50, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 20, Y: 50, Clicks: 1, Button: platform.PointerButtonPrimary})
		h.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnter)})
		h.w.key(platform.KeyEvent{Down: true, Key: string(KeyEnd)})
	})
	if !slices.Equal(ends, []float32{100, 394}) {
		t.Fatalf("drag and End reported %v, want [100 394]", ends)
	}
	checkSplitWidth(t, h, "w/side", 394)
	noErrors(t, h)
}

func TestSplitControlledCollapseAndTrailingFixedPrimary(t *testing.T) {
	collapsed, accept := false, false
	var toggles []bool
	var ends, changes []float32
	v := newView(func(cx *Cx) Element {
		return Split("w",
			Pane("rest", nil),
			Pane("left", nil).Size(90).Label("Navigation"),
			Pane("right", nil).Size(80).MinSize(40).Label("Inspector").Collapsible().Collapsed(collapsed).
				OnCollapse(func(cx *Cx, value bool) {
					toggles = append(toggles, value)
					if accept {
						collapsed = value
					}
				}).
				OnResize(func(cx *Cx, x float32) { changes = append(changes, x) }).
				OnResizeEnd(func(cx *Cx, x float32) { ends = append(ends, x) }))
	})
	h := headless(t, v)
	const divider = "w/left-divider"
	if n := h.Find(divider); n == nil || n.Label != "Resize Inspector" || n.Value != "80" {
		t.Fatalf("only the trailing fixed pane is collapsible: divider %+v", n)
	}
	h.Focus(divider)
	pressKeys(t, h, "enter")
	if !slices.Equal(toggles, []bool{true}) {
		t.Fatalf("controlled collapse requests %v", toggles)
	}
	checkSplitWidth(t, h, "w/right", 80) // The application declined the request.
	update(h, v, func() { collapsed, accept = true, true })
	checkSplitWidth(t, h, "w/right", 0)
	update(h, v, func() {})
	if !slices.Equal(toggles, []bool{true}) {
		t.Fatalf("an application collapse should be silent: toggles %v", toggles)
	}
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/right", 80)
	if collapsed || !slices.Equal(toggles, []bool{true, false}) || len(ends) != 0 || len(changes) != 0 {
		t.Fatalf("after Enter and application change: collapsed %v, toggles %v, changes %v, ends %v", collapsed, toggles, changes, ends)
	}
	update(h, v, func() { collapsed, accept = true, false })
	axAction(h, divider, "increment")
	checkSplitWidth(t, h, "w/right", 0) // The application can decline an increase too.
	update(h, v, func() { accept = true })
	pressKeys(t, h, "left")
	checkSplitWidth(t, h, "w/right", 80)
	if !slices.Equal(toggles, []bool{true, false, false, false}) || len(ends) != 0 || len(changes) != 0 {
		t.Fatalf("reopening with increment and left: toggles %v, changes %v, ends %v", toggles, changes, ends)
	}
	pressKeys(t, h, "home")
	if collapsed || !slices.Equal(ends, []float32{40}) || !slices.Equal(changes, []float32{40}) {
		t.Fatalf("Home: collapsed %v, changes %v, ends %v", collapsed, changes, ends)
	}
	noErrors(t, h)
}

func TestSplitApplicationCollapseIsSilentAfterRetry(t *testing.T) {
	var collapsed, invalid bool
	var notifications []bool
	v := newView(func(cx *Cx) Element {
		d := Div().Column().Child(Split("w",
			Pane("a", nil).Size(100).Collapsible().Collapsed(collapsed).
				OnCollapse(func(cx *Cx, value bool) { notifications = append(notifications, value) }),
			Pane("b", nil)).Height(100))
		if invalid {
			d.Child(Div().ID("other"), Div().ID("other"))
		}
		return d
	})
	h := headless(t, v)
	update(h, v, func() { collapsed, invalid = true, true })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate element ID") {
		t.Fatalf("invalid frame errors = %v", errs)
	}
	checkSplitWidth(t, h, "w/a", 100)
	if len(notifications) != 0 {
		t.Fatalf("failed frame notified %v", notifications)
	}
	update(h, v, func() { invalid = false })
	checkSplitWidth(t, h, "w/a", 0)
	update(h, v, func() {})
	if len(notifications) != 0 {
		t.Errorf("notifications after committing the retry = %v", notifications)
	}
}

func TestSplitUncontrolledCollapseAndAgent(t *testing.T) {
	showPanel, flexPanel := true, false
	v := newView(func(cx *Cx) Element {
		panes := []*PaneElement{Pane("left", nil).Size(50), Pane("main", nil)}
		if showPanel {
			panel := Pane("panel", nil)
			if !flexPanel {
				panel.Size(100).MinSize(60).Collapsible().Collapsed(true)
			}
			panes = append(panes, panel)
		}
		return Split("w", panes...)
	})
	h := headless(t, v)
	const divider = "w/main-divider"
	checkSplitWidth(t, h, "w/panel", 0)
	dragSplitDivider(t, h, divider, -80, 0)
	update(h, v, func() { showPanel = false })
	update(h, v, func() { showPanel = true })
	checkSplitWidth(t, h, "w/panel", 80) // Remembers the open panel even after a frame without it.
	setDividerValue(t, h, divider, "29")
	checkSplitWidth(t, h, "w/panel", 0)
	h.Focus(divider)
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/panel", 80) // The snap kept the remembered size.
	update(h, v, func() { flexPanel = true })
	update(h, v, func() { flexPanel = false })
	checkSplitWidth(t, h, "w/panel", 0) // A change of sizing kind discarded the panel's memory.
	h.Focus(divider)
	pressKeys(t, h, "enter")
	checkSplitWidth(t, h, "w/panel", 100)
	noErrors(t, h)
}

func TestSplitCollapsedContentRetainsEditAndScroll(t *testing.T) {
	text := ""
	clicks := 0
	v := newView(func(cx *Cx) Element {
		content := Div().Column().Child(
			TextField("query", text).OnChange(func(_ *Cx, s string) { text = s }).Height(30).Shrink(0),
			Div().ID("scroll").Column().Grow(1).Basis(0).OverflowYScroll().
				Child(Div().ID("rows").Height(900).Shrink(0)))
		return Split("w", Pane("sidebar", content).Size(160).MinSize(60).Collapsible(),
			Pane("main", Div().ID("hit").OnClick(func(cx *Cx) { clicks++ })))
	})
	h := headless(t, v)
	const field, scroll, divider = "w/sidebar/query", "w/sidebar/scroll", "w/sidebar-divider"
	h.Focus(field)
	h.Type("draft")
	pressKeys(t, h, "shift-left", "shift-left")
	if err := h.Scroll(scroll, 75); err != nil {
		t.Fatal(err)
	}
	y := mustBounds(t, h, scroll+"/rows").Y
	if y != 30-75 {
		t.Fatalf("scroll before collapse: rows at %g", y)
	}
	h.Focus(divider)
	before, caret, anchor := h.FieldText(field)
	if before != "draft" || caret == anchor {
		t.Fatalf("edit state before collapse = %q, %d, %d", before, caret, anchor)
	}
	pressKeys(t, h, "enter")
	if h.Find(field) != nil || h.Find(scroll) != nil {
		t.Fatal("a collapsed descendant remained in the semantic tree")
	}
	h.ClickAt(30, 15)
	if clicks != 1 || h.Focused() == field {
		t.Errorf("click over collapsed field: main clicks = %d, focus %q", clicks, h.Focused())
	}
	h.Focus(divider)
	pressKeys(t, h, "enter")
	if got, c, a := h.FieldText(field); got != before || c != caret || a != anchor {
		t.Errorf("edit state after expansion = %q, %d, %d; want %q, %d, %d", got, c, a, before, caret, anchor)
	}
	if got := mustBounds(t, h, scroll+"/rows").Y; got != y {
		t.Errorf("scroll after expansion: rows at %g, want %g", got, y)
	}
	noErrors(t, h)
}

func TestSplitHiddenListAndReusableScrollerClampOnExpansion(t *testing.T) {
	height := float32(400)
	var logInfo, listInfo ScrollInfo
	log := newView(func(cx *Cx) Element {
		return Div().ID("log").Column().Height(100).Shrink(0).OverflowYScroll().
			OnScroll(func(cx *Cx, info ScrollInfo) { logInfo = info }).
			Child(Div().Height(height).Shrink(0))
	})
	items := make([]int, 40)
	for i := range items {
		items[i] = i
	}
	v := newView(func(cx *Cx) Element {
		rows := List("list", Slice(items, func(i int) string { return fmt.Sprint(i) }),
			func(cx *Cx, item, index int) Element { return Text(fmt.Sprint(item)) }).Height(100).Shrink(0).RowHeight(20).
			OnScroll(func(cx *Cx, info ScrollInfo) { listInfo = info })
		return Split("w", Pane("panel", Div().Column().Child(Embed(log), rows)).Size(160).Collapsible(), Pane("rest", nil))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	t.Cleanup(h.Close)
	const divider, scroller, list = "w/panel-divider", "w/panel/log", "w/panel/list"
	checkOffsets := func(logY, listY float32) {
		t.Helper()
		var actual [2]float32
		h.do(func() { actual = [2]float32{h.w.states[scroller].scroll.Y, h.w.states[list].scroll.Y} })
		if actual != [2]float32{logY, listY} {
			t.Fatalf("scroll offsets (log, list) = %v, want [%g %g]", actual, logY, listY)
		}
	}
	if err := h.Scroll(scroller, 180); err != nil {
		t.Fatal(err)
	}
	if err := h.Scroll(list, 300); err != nil {
		t.Fatal(err)
	}
	checkOffsets(180, 300)
	h.Focus(divider)
	pressKeys(t, h, "enter")
	if logInfo != (ScrollInfo{}) || listInfo != (ScrollInfo{}) {
		t.Errorf("hidden geometry: log %+v, list %+v, want zero extents and offsets", logInfo, listInfo)
	}
	update(h, log, func() { height = 150 })
	var reused int
	h.do(func() { reused = h.w.reusedViews })
	update(h, v, func() { items = items[:8] })
	h.do(func() {
		if h.w.reusedViews == reused {
			t.Error("the hidden embedded scroll view was never reused")
		}
	})
	checkOffsets(180, 300)
	pressKeys(t, h, "enter")
	checkOffsets(50, 60) // 150px of log and eight 20px rows, each in a 100px viewport.
	if b := mustBounds(t, h, list+"/7"); b.Y+b.Height != 200 {
		t.Errorf("last visible row after expansion = %v", b)
	}
	noErrors(t, h)
}

func TestSplitCollapseBuildErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		pane *PaneElement
	}{
		{"collapsible flex", Pane("a", nil).Collapsible()},
		{"collapsed without collapsible", Pane("a", nil).Size(80).Collapsed(false)},
		{"callback without collapsible", Pane("a", nil).Size(80).OnCollapse(func(cx *Cx, value bool) {})},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSplitError(t, Split("w", tc.pane, Pane("b", nil)), "Collapsible") })
	}
}

func checkSplitIdle(t *testing.T, h *Headless) {
	t.Helper()
	h.Settle()
	h.do(func() {
		w := h.w
		if w.needsFrame {
			t.Error("settled split still needs a frame")
		}
		before := w.passSeq
		w.produceFrame(true)
		if w.passSeq != before {
			t.Errorf("idle frame ran %d build passes", w.passSeq-before)
		}
	})
}

// Geometry updates must not re-render the application a second time to publish
// a divider value. The embedded view also exercises cached parent output.
func TestSplitAdjustmentRenderCount(t *testing.T) {
	const divider = "w/a-divider"
	var renders int
	side := float32(100)
	reject := false
	content := newView(func(cx *Cx) Element {
		renders++
		return Split("w", Pane("a", nil).Size(side).OnResize(func(_ *Cx, px float32) {
			if !reject {
				side = px
			}
		}), Pane("b", nil))
	})
	h := headless(t, newView(func(*Cx) Element { return Embed(content) }))
	check := func(action string, run func(), maxRenders int, value string) {
		t.Helper()
		before := renders
		run()
		if count := renders - before; count > maxRenders {
			t.Errorf("%s rendered %d times, want at most %d", action, count, maxRenders)
		}
		if n := h.Find(divider); n == nil || n.Value != value {
			t.Fatalf("%s divider = %+v, want %s", action, n, value)
		}
	}
	check("initial", func() {}, 0, "100")
	check("press", func() { h.PressAt(103, 40) }, 1, "100")
	check("move first", func() { h.MoveAt(113, 40) }, 1, "110")
	checkSplitIdle(t, h)
	check("move again", func() { h.MoveAt(123, 40) }, 1, "120")
	check("release", func() { h.ReleaseAt(123, 40) }, 1, "120")
	check("key", func() { pressKeys(t, h, "right") }, 1, "130")
	check("Agent", func() { setDividerValue(t, h, divider, "160") }, 1, "160")
	check("fixed resize", func() { h.Resize(600, 320, 1) }, 0, "160")
	h.do(func() { reject = true })
	check("rejected", func() { pressKeys(t, h, "right") }, 1, "160")
	checkSplitIdle(t, h)
	noErrors(t, h)
}

func TestSplitFlexResizeRenderCount(t *testing.T) {
	var renders int
	h := headless(t, newView(func(*Cx) Element {
		renders++
		return Split("w", Pane("a", nil), Pane("b", nil))
	}))
	before := renders
	h.Resize(500, 320, 1)
	if count := renders - before; count != 0 {
		t.Errorf("resize rendered %d times, want 0", count)
	}
	if n := h.Find("w/a-divider"); n == nil || n.Value != "247" {
		t.Fatalf("resized divider = %+v, want 247", n)
	}
	checkSplitIdle(t, h)
	noErrors(t, h)
}
