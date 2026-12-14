package ui

import "testing"

func TestLayerListMeasuresVariableRows(t *testing.T) {
	list := func(width, height float32) Element {
		return List("list", Slice(intKeys(12), rowKey), func(*Cx, rowItem, int) Element {
			return Div().Height(height)
		}).EstimatedRowHeight(20).Width(width).Height(2 * height)
	}
	width := float32(120)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Anchored(list(width, 40)).Position(0, 0),
			Anchored(Div().ID("outer").Size(20).Child(Anchored(list(160, 60)))).Position(180, 0),
		)
	})
	h := headless(t, v)
	noErrors(t, h)
	check := func(id string, width, height, wantMaxY float32) {
		t.Helper()
		first, second := mustBounds(t, h, id+"/0"), mustBounds(t, h, id+"/1")
		if first.Height != height || second.Y != first.Y+height {
			t.Fatalf("%s rows = %v, %v, want spacing %v", id, first, second, height)
		}
		var vp Size
		var maxY float32
		var built int
		h.do(func() {
			n := h.w.presented.byID.get(id)
			vp, maxY, built = h.w.states[id].viewport, n.scrollMax.Y, len(n.list.built)
		})
		// The initial window-sized estimate fits all twelve rows. Only two
		// rows and the virtual window's overscan should remain after layout.
		if vp != (Size{width, 2 * height}) || maxY != wantMaxY || built >= 12 {
			t.Fatalf("%s viewport = %v, maxY = %v, built = %d", id, vp, maxY, built)
		}
	}
	check("root/list", 120, 40, 400)
	check("root/outer/list", 160, 60, 600)

	// A width change invalidates the heights outside the five built rows.
	update(h, v, func() { width = 100 })
	check("root/list", 100, 40, 5*40+7*20-80)
	check("root/outer/list", 160, 60, 600)
	noErrors(t, h)
}

func TestAnchorRectPlacement(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	for _, tc := range []struct {
		name          string
		direction     LayoutDirection
		width, height float32
		anchor, want  Rect
	}{
		{"below", ltr, 200, 120, Rect{50, 30, 25, 12}, Rect{50, 46, 60, 20}},
		{"above", ltr, 200, 120, Rect{50, 95, 25, 12}, Rect{50, 71, 60, 20}},
		{"flip horizontal", ltr, 200, 120, Rect{170, 30, 25, 12}, Rect{135, 46, 60, 20}},
		{"right start edge", rtl, 200, 120, Rect{90, 30, 25, 12}, Rect{55, 46, 60, 20}},
		{"flip horizontal RTL", rtl, 200, 120, Rect{10, 30, 25, 12}, Rect{10, 46, 60, 20}},
		{"clamp to window", ltr, 80, 60, Rect{35, 22, 10, 15}, Rect{20, 40, 60, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(*Cx) Element {
				return Div().ID("root").Child(
					Anchored(Div().ID("layer").Width(60).Height(20)).
						Position(0, 0).AnchorRect(tc.anchor),
				)
			}), HeadlessOptions{Width: tc.width, Height: tc.height, LayoutDirection: tc.direction, verifyIncremental: true})
			defer h.Close()
			if got := mustBounds(t, h, "root/layer"); got != tc.want {
				t.Fatalf("layer bounds = %+v, want %+v", got, tc.want)
			}
			noErrors(t, h)
		})
	}
	t.Run("dismiss on declaring element", func(t *testing.T) {
		open := true
		h := headless(t, newView(func(*Cx) Element {
			trigger := Div().ID("trigger").Width(80).Height(30).Child(Text("Trigger"))
			if open {
				trigger.Child(
					Anchored(Div().ID("layer").Width(60).Height(20)).
						AnchorRect(Rect{X: 100, Y: 30, Width: 20, Height: 15}).
						OnDismiss(func(*Cx) { open = false }),
				)
			}
			return Div().ID("root").Column().Child(trigger)
		}))
		_ = mustBounds(t, h, "root/trigger/layer")
		must(t, h.Click("root/trigger"))
		if h.Find("root/trigger/layer") != nil {
			t.Fatal("press on declaring element did not dismiss the layer")
		}
		noErrors(t, h)
	})
}

func TestAnchoredPopoverAnchorRectBeside(t *testing.T) {
	r := Rect{X: 130, Y: 70, Width: 25, Height: 30}
	for _, tc := range []struct {
		name string
		dir  LayoutDirection
		x    float32
	}{
		{"LTR", LayoutDirectionLeftToRight, 159},
		{"RTL", LayoutDirectionRightToLeft, 66},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layer := func(id string) *AnchoredElement { return Anchored(Div().ID(id).Width(60).Height(20)) }
			pop := func(id string) *PopoverElement {
				return Popover(id).Label(id).Padding(0).Border(0, Transparent).Content(Div().Width(60).Height(20))
			}
			h := headless(t, newView(func(*Cx) Element {
				return Div().LayoutDirection(tc.dir).Child(
					layer("a").AnchorRect(r).Beside(),
					layer("b").Beside().AnchorRect(r),
					pop("c").AnchorRect(r).Beside(),
					pop("d").Beside().AnchorRect(r),
				)
			}))
			noErrors(t, h)
			for _, id := range []string{"a", "b", "c", "d"} {
				if got, want := mustBounds(t, h, id), (Rect{tc.x, 66, 60, 20}); got != want {
					t.Errorf("%s bounds = %v, want %v", id, got, want)
				}
			}
		})
	}
}

func TestPositionFlipsHorizontally(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	for _, tc := range []struct {
		name string
		dir  LayoutDirection
	}{{"LTR", ltr}, {"RTL", rtl}} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(*Cx) Element {
				return Div().ID("root").Child(
					Anchored(Div().ID("flip").Width(60).Height(20)).
						AnchorRect(Rect{X: 30, Y: 30, Width: 20, Height: 20}).Position(190, 20),
					Anchored(Div().ID("clamp").Width(120).Height(20)).Position(100, 65),
					Anchored(Div().ID("cover").Width(200).Height(120)).Position(0, 0),
				)
			}), HeadlessOptions{Width: 200, Height: 120, LayoutDirection: tc.dir, verifyIncremental: true})
			defer h.Close()
			for _, check := range []struct {
				id   string
				want Rect
			}{
				{"flip", Rect{130, 20, 60, 20}},
				{"clamp", Rect{80, 65, 120, 20}},
				{"cover", Rect{0, 0, 200, 120}},
			} {
				if got := mustBounds(t, h, "root/"+check.id); got != check.want {
					t.Errorf("%s bounds = %+v, want %+v", check.id, got, check.want)
				}
			}
			noErrors(t, h)
		})
	}
}

func TestAnchorTriggerPosition(t *testing.T) {
	for _, mode := range []string{"attached", "unattached", "no dismiss"} {
		t.Run(mode, func(t *testing.T) {
			var trigger Ref
			open := false
			clicks := 0
			h := textClickHeadless(t, newView(func(*Cx) Element {
				opener := Div().ID("opener").Size(46).Child(Text("Open").ID("label")).
					OnClick(func(*Cx) { open = true; clicks++ })
				if mode != "unattached" {
					opener.Ref(&trigger)
				}
				root := Div().Child(opener)
				if open {
					a := Anchored(Text("Card").ID("card")).Position(100, 80).Trigger(&trigger)
					if mode != "no dismiss" {
						a.OnDismiss(func(*Cx) { open = false })
					}
					root.Child(a)
				}
				return root
			}))
			must(t, h.Click("opener/label"))
			must(t, h.Click("opener/label"))
			wantOpen := mode != "attached"
			wantClicks := 1
			if wantOpen {
				wantClicks = 2
			}
			if open != wantOpen || clicks != wantClicks {
				t.Fatalf("opened %v, click count %d, want %v and %d", open, clicks, wantOpen, wantClicks)
			}
			noErrors(t, h)
		})
	}
}

func TestAnchorTriggerSuppressesLink(t *testing.T) {
	var trigger Ref
	open, clicks := true, 0
	h := textClickHeadless(t, newView(func(*Cx) Element {
		root := Div().Column().AlignItems(Start).Child(
			Rich(Span("Documentation").Link(func(*Cx) { clicks++ })).ID("text").Selectable().Ref(&trigger))
		if open {
			root.Child(Anchored(Text("Card").ID("card")).Position(120, 80).Trigger(&trigger).
				OnDismiss(func(*Cx) { open = false }))
		}
		return root
	}))
	must(t, h.Click("text/link0"))
	if open || clicks != 0 {
		t.Fatalf("press on link left popup open %v and activated link %d times", open, clicks)
	}
	must(t, h.Click("text/link0"))
	if clicks != 1 {
		t.Fatalf("next press activated link %d times, want 1", clicks)
	}
}
