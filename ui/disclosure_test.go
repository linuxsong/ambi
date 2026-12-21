package ui

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

func TestDisclosureToggleAndControlled(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		expanded := false
		var calls []bool
		apply := true
		unrelated := 0

		child := newView(func(cx *Cx) Element {
			return Disclosure("details", "More details", expanded).
				OnToggle(func(cx *Cx, next bool) {
					calls = append(calls, next)
					if apply {
						expanded = next
					}
				}).
				Content(Text("Body").ID("body"))
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(8).
				Child(Text("count").ID("count"), Embed(child))
		})
		h := headless(t, root)

		// Click toggles from false -> true.
		must(t, h.Click("root/details/title"))
		if !expanded || !slices.Equal(calls, []bool{true}) {
			t.Fatalf("after click: expanded=%v calls=%v", expanded, calls)
		}

		// Enter toggles from true -> false.
		h.Focus("root/details/title")
		pressKeys(t, h, "enter")
		if expanded || !slices.Equal(calls, []bool{true, false}) {
			t.Fatalf("after enter: expanded=%v calls=%v", expanded, calls)
		}

		// Space toggles from false -> true.
		pressKeys(t, h, "space")
		if !expanded || !slices.Equal(calls, []bool{true, false, true}) {
			t.Fatalf("after space: expanded=%v calls=%v", expanded, calls)
		}

		// Controlled: when the view does not update expanded, the state stays unchanged.
		apply = false
		must(t, h.Click("root/details/title"))
		pressKeys(t, h, "enter")
		pressKeys(t, h, "space")
		if !expanded || !slices.Equal(calls, []bool{true, false, true, false, false, false}) {
			t.Fatalf("controlled: expanded=%v calls=%v", expanded, calls)
		}
		if n := h.Find("root/details/title"); n == nil || n.Expanded == nil || !*n.Expanded {
			t.Fatalf("title semantic state changed without app update: %+v", n)
		}

		// A view containing a Disclosure must still be eligible for view reuse.
		rendersBefore := h.Renders()
		update(h, root, func() { unrelated++ })
		if got := h.Renders(); got != rendersBefore+1 {
			t.Fatalf("expected only root to render on unrelated update, renders %d -> %d (unrelated=%d)", rendersBefore, got, unrelated)
		}
		h.do(func() {
			if e := h.w.views[child]; e == nil || e.build == nil {
				t.Fatalf("disclosure view did not retain reusable build: %+v", e)
			}
		})
		noErrors(t, h)
	})
}

func TestDisclosureContentSlot(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		expanded := false
		mode := "first"
		v := newView(func(cx *Cx) Element {
			d := Disclosure("sec", "Section", expanded).
				OnToggle(func(cx *Cx, next bool) { expanded = next })
			switch mode {
			case "first":
				d.Content(Text("First").ID("a")).Content(Div().ID("b").Child(Text("Second").ID("inner")))
			case "nil":
				d.Content(Text("First").ID("a")).Content(nil)
			case "typed-nil":
				var empty *DivElement
				d.Content(Text("First").ID("a")).Content(empty)
			}
			return Div().ID("root").Column().Child(d)
		})
		h := headless(t, v)

		// Collapsed: content is absent from both node tree and semantic tree.
		if presentedNode(h, "root/sec/content") != nil || presentedNode(h, "root/sec/content/b") != nil {
			t.Fatal("collapsed content lowered into node tree")
		}
		if h.Find("root/sec/content") != nil || h.Find("root/sec/content/b/inner") != nil {
			t.Fatal("collapsed content exposed in semantic tree")
		}

		// Expanded: only the replacing Content appears under <id>/content.
		update(h, v, func() { expanded = true })
		if presentedNode(h, "root/sec/content") == nil || presentedNode(h, "root/sec/content/b/inner") == nil {
			t.Fatal("expanded content missing from node tree")
		}
		if presentedNode(h, "root/sec/content/a") != nil {
			t.Fatal("previous Content was not replaced")
		}
		if h.Find("root/sec/content/b/inner") == nil {
			t.Fatal("expanded content missing from semantic tree")
		}

		// Passing nil or typed nil clears Content.
		for _, m := range []string{"nil", "typed-nil"} {
			update(h, v, func() { mode = m })
			if presentedNode(h, "root/sec/content") != nil || h.Find("root/sec/content/a") != nil {
				t.Fatalf("%s did not clear content", m)
			}
		}
		noErrors(t, h)
	})
}

func TestDisclosureSemanticsAgentAndAX(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		expanded := false
		toggles := 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Disclosure("info", "Details", expanded).
					OnToggle(func(cx *Cx, next bool) {
						expanded = next
						toggles++
					}).
					Content(Text("Hidden note").ID("note")),
			)
		})
		h := headless(t, v)

		titleSem := h.Find("root/info/title")
		if titleSem == nil || titleSem.Role != string(RoleButton) || titleSem.Label != "Details" ||
			titleSem.Expanded == nil || *titleSem.Expanded || titleSem.HasPopup != "" || len(titleSem.Children) != 0 {
			t.Fatalf("unexpected title semantics: %+v", titleSem)
		}
		if !slices.Contains(titleSem.Actions, agent.OpActivate) ||
			!slices.Contains(titleSem.Actions, agent.OpExpand) ||
			!slices.Contains(titleSem.Actions, agent.OpCollapse) {
			t.Fatalf("unexpected title actions: %v", titleSem.Actions)
		}
		axTitle := findAX(presentAX(t, h), "root/info/title")
		if axTitle == nil || axTitle.Role != string(RoleButton) || axTitle.Label != "Details" ||
			axTitle.Expanded == nil || *axTitle.Expanded ||
			!slices.Contains(axTitle.Actions, "expand") || !slices.Contains(axTitle.Actions, "collapse") {
			t.Fatalf("unexpected AX title node: %+v", axTitle)
		}

		// Non-tree expandable nodes activate on expand/collapse, so CapInteract is rejected.
		c, rev := agentHello(t, h, agent.CapInteract)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/info/title", Op: agent.OpExpand}); agent.ErrorCode(err) != agent.ErrDenied {
			t.Fatalf("OpExpand with CapInteract = %v, want ErrDenied", err)
		}

		c, rev = agentHello(t, h, agent.CapMutate)
		for _, op := range []string{agent.OpExpand, agent.OpExpand, agent.OpCollapse, agent.OpCollapse} {
			if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/info/title", Op: op}); err != nil {
				t.Fatalf("Agent %s: %v", op, err)
			}
			rev = h.Rev()
		}
		if expanded || toggles != 2 {
			t.Fatalf("after Agent expand/collapse: expanded=%v toggles=%d", expanded, toggles)
		}

		// AccessKit expand and collapse skip no-op transitions and dispatch on state change.
		axAction(h, "root/info/title", "collapse")
		if expanded || toggles != 2 {
			t.Fatalf("no-op AX collapse dispatched: expanded=%v toggles=%d", expanded, toggles)
		}
		axAction(h, "root/info/title", "expand")
		if !expanded || toggles != 3 || h.Find("root/info/content/note") == nil {
			t.Fatalf("AX expand failed: expanded=%v toggles=%d", expanded, toggles)
		}
		axAction(h, "root/info/title", "expand")
		if toggles != 3 {
			t.Fatalf("no-op AX expand dispatched: toggles=%d", toggles)
		}
		axAction(h, "root/info/title", "collapse")
		if expanded || toggles != 4 || h.Find("root/info/content/note") != nil {
			t.Fatalf("AX collapse failed: expanded=%v toggles=%d", expanded, toggles)
		}
		noErrors(t, h)
	})
}

func TestDisclosureIconAndRTL(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir, _, _ := controlDirection(rtl)
			expanded := false
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Disclosure("panel", "Panel", expanded).
						OnToggle(func(cx *Cx, next bool) { expanded = next }).
						Content(Text("Body").ID("body")),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()

			checkIcon := func(wantIcon IconName, wantMirrored bool) {
				t.Helper()
				h.do(func() {
					title := h.w.presented.byID.get("root/panel/title")
					if title == nil || len(title.children) != 2 {
						t.Fatalf("unexpected title node: %+v", title)
					}
					iconNode, textNode := title.children[0], title.children[1]
					if iconNode.kind != kindIcon || textNode.kind != kindText {
						t.Fatalf("unexpected title children: %v, %v", iconNode.kind, textNode.kind)
					}
					if text.Icon(iconNode.builtInIcon()) != iconInfos[wantIcon].shape || (iconNode.iconFlags&iconFlagMirrored != 0) != wantMirrored {
						t.Fatalf("icon = %v mirrored=%v, want %v mirrored=%v", iconNode.builtInIcon(), iconNode.iconFlags&iconFlagMirrored != 0, wantIcon, wantMirrored)
					}
					if rtl && iconNode.bounds.X <= textNode.bounds.X {
						t.Fatalf("RTL icon should sit at the right of text: icon=%v text=%v", iconNode.bounds, textNode.bounds)
					}
					if !rtl && iconNode.bounds.X >= textNode.bounds.X {
						t.Fatalf("LTR icon should sit at the left of text: icon=%v text=%v", iconNode.bounds, textNode.bounds)
					}
				})
			}

			checkIcon(IconChevronForward, rtl)
			must(t, h.Click("root/panel/title"))
			checkIcon(IconChevronDown, false)
			noErrors(t, h)
		})
	}
}

func TestDisclosureMotionAndReducedMotion(t *testing.T) {
	expanded := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Padding(8).Child(
			Disclosure("card", "Card", expanded).
				OnToggle(func(cx *Cx, next bool) { expanded = next }).
				Content(Div().ID("box").Width(100).Height(40).Background(red)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	th := LightTheme()
	th.DurationFast, th.EasingEnter, th.EasingExit = 80*time.Millisecond, Linear, Linear
	h.Run(func(a *App) { a.SetTheme(th) })

	// Expand triggers Enter(Fade).
	must(t, h.Click("root/card/title"))
	h.Advance(40 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !h.Animating() {
		t.Fatalf("enter midpoint: quad %+v, animating=%v", q, h.Animating())
	}
	h.Advance(40 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 1) || h.Animating() {
		t.Fatalf("enter settled: quad %+v, animating=%v", q, h.Animating())
	}

	// Collapse leaves a fading ghost while immediately removing semantics.
	must(t, h.Click("root/card/title"))
	if h.Find("root/card/content") != nil || h.Find("root/card/content/box") != nil {
		t.Fatal("collapsed content remained in semantics during exit ghost")
	}
	h.Advance(40 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !h.Animating() {
		t.Fatalf("exit ghost midpoint: quad %+v, animating=%v", q, h.Animating())
	}

	// Re-expanding mid-exit continues seamlessly from the ghost's current opacity.
	must(t, h.Click("root/card/title"))
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) {
		t.Fatalf("re-expand jumped from ghost alpha: %+v", q)
	}
	h.Advance(80 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 1) || h.Animating() {
		t.Fatalf("re-expand did not settle: quad %+v, animating=%v", q, h.Animating())
	}

	// Finish a full exit and verify the ghost clears.
	must(t, h.Click("root/card/title"))
	h.Advance(80 * time.Millisecond)
	if len(quads(h, red)) != 0 || h.Animating() {
		t.Fatalf("exit ghost did not clear: quads=%d animating=%v", len(quads(h, red)), h.Animating())
	}

	// MotionWithoutMovement (macOS/iOS reduced motion) preserves fades.
	setTestMotionMode(h, platform.MotionWithoutMovement)
	must(t, h.Click("root/card/title"))
	h.Advance(40 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !h.Animating() {
		t.Fatalf("MotionWithoutMovement enter fade: quad %+v, animating=%v", q, h.Animating())
	}
	h.Advance(40 * time.Millisecond)
	must(t, h.Click("root/card/title"))
	h.Advance(40 * time.Millisecond)
	if q := quadOf(t, h, red); !close01(q.Fill.A, 0.5) || !h.Animating() {
		t.Fatalf("MotionWithoutMovement exit fade: quad %+v, animating=%v", q, h.Animating())
	}
	h.Advance(40 * time.Millisecond)

	// MotionInstant completes immediately with no ghost.
	setTestMotionMode(h, platform.MotionInstant)
	must(t, h.Click("root/card/title"))
	if q := quadOf(t, h, red); !close01(q.Fill.A, 1) || h.Animating() {
		t.Fatalf("MotionInstant enter did not finish immediately: quad %+v, animating=%v", q, h.Animating())
	}
	must(t, h.Click("root/card/title"))
	if len(quads(h, red)) != 0 || h.Animating() {
		t.Fatalf("MotionInstant exit left ghost: quads=%d animating=%v", len(quads(h, red)), h.Animating())
	}
	noErrors(t, h)
}

func TestDisclosureDisabledAndNoOnToggle(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		expanded, disabled := true, true
		toggles, innerClicks := 0, 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Disclosure("dis", "Locked", expanded).
					Disabled(disabled).
					OnToggle(func(cx *Cx, next bool) {
						toggles++
						expanded = next
					}).
					Content(Button("inner", "Inner").OnClick(func(cx *Cx) { innerClicks++ })),
				Disclosure("readonly", "Static", false).
					Content(Text("Hidden").ID("h")),
			)
		})
		h := headless(t, v)

		// Disabled disclosure: expanded content is still shown, both header and inner content are disabled.
		title := h.Find("root/dis/title")
		inner := h.Find("root/dis/content/inner")
		if title == nil || !title.Disabled || inner == nil || !inner.Disabled {
			t.Fatalf("disabled states: title=%+v inner=%+v", title, inner)
		}
		if slices.Contains(title.Actions, agent.OpExpand) || slices.Contains(title.Actions, agent.OpCollapse) {
			t.Fatalf("disabled disclosure still exposes expand/collapse actions: %v", title.Actions)
		}
		h.do(func() {
			for _, n := range h.w.presented.focusOrder() {
				if n.id == "root/dis/title" || n.id == "root/dis/content/inner" {
					t.Errorf("disabled element %s appeared in focusOrder", n.id)
				}
			}
		})
		must(t, h.Click("root/dis/title"))
		must(t, h.Click("root/dis/content/inner"))
		if toggles != 0 || innerClicks != 0 || !expanded {
			t.Fatalf("disabled click ran handlers: toggles=%d innerClicks=%d expanded=%v", toggles, innerClicks, expanded)
		}
		c, rev := agentHello(t, h, agent.CapMutate)
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/dis/title", Op: agent.OpCollapse}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("Agent OpCollapse on disabled = %v, want ErrDisabled", err)
		}
		if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/dis/content/inner", Op: agent.OpActivate}); agent.ErrorCode(err) != agent.ErrDisabled {
			t.Fatalf("Agent OpActivate on disabled inner = %v, want ErrDisabled", err)
		}

		// Disclosure without OnToggle: visible and focusable, but click/Enter/Space/Agent do nothing.
		ro := h.Find("root/readonly/title")
		if ro == nil || ro.Disabled || ro.Expanded == nil || *ro.Expanded {
			t.Fatalf("no-OnToggle title semantics: %+v", ro)
		}
		if slices.Contains(ro.Actions, agent.OpExpand) || slices.Contains(ro.Actions, agent.OpCollapse) {
			t.Fatalf("no-OnToggle disclosure should not expose expand/collapse: %v", ro.Actions)
		}
		must(t, h.Click("root/readonly/title"))
		if h.Focused() != "root/readonly/title" {
			t.Fatalf("focused = %q, want root/readonly/title", h.Focused())
		}
		pressKeys(t, h, "enter", "space")
		if ro2 := h.Find("root/readonly/title"); ro2.Expanded == nil || *ro2.Expanded {
			t.Fatalf("no-OnToggle disclosure changed state: %+v", ro2)
		}
		if _, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: "root/readonly/title", Op: agent.OpExpand}); agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("Agent OpExpand without OnToggle = %v, want ErrBadRequest", err)
		}
		noErrors(t, h)
	})
}

func TestDisclosureRenderedPixels(t *testing.T) {
	toRGB := func(c Color) [3]uint8 {
		return [3]uint8{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5)}
	}
	blendOver := func(fg, bg Color) [3]uint8 {
		a := fg.A
		return [3]uint8{
			uint8((fg.R*a+bg.R*(1-a))*255 + 0.5),
			uint8((fg.G*a+bg.G*(1-a))*255 + 0.5),
			uint8((fg.B*a+bg.B*(1-a))*255 + 0.5),
		}
	}
	maxDiff := func(a, b [3]uint8) int {
		best := 0
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > best {
				best = d
			}
		}
		return best
	}
	closeRGB := func(a, b [3]uint8, tol int) bool {
		return maxDiff(a, b) <= tol
	}

	type inkGrid struct {
		w, h int
		data []int
	}
	mirrorH := func(g inkGrid) inkGrid {
		out := inkGrid{w: g.w, h: g.h, data: make([]int, len(g.data))}
		for y := range g.h {
			for x := range g.w {
				out.data[y*g.w+(g.w-1-x)] = g.data[y*g.w+x]
			}
		}
		return out
	}
	bestShiftDiff := func(a, b inkGrid) (float64, int) {
		total := 0
		for _, v := range a.data {
			total += v
		}
		for _, v := range b.data {
			total += v
		}
		if total == 0 {
			return 1, 0
		}
		best := math.MaxInt
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				diff := 0
				maxW := max(a.w, b.w)
				maxH := max(a.h, b.h)
				for y := -2; y < maxH+2; y++ {
					for x := -2; x < maxW+2; x++ {
						va, vb := 0, 0
						if x >= 0 && x < a.w && y >= 0 && y < a.h {
							va = a.data[y*a.w+x]
						}
						bx, by := x-dx, y-dy
						if bx >= 0 && bx < b.w && by >= 0 && by < b.h {
							vb = b.data[by*b.w+bx]
						}
						d := va - vb
						if d < 0 {
							d = -d
						}
						diff += d
					}
				}
				if diff < best {
					best = diff
				}
			}
		}
		return float64(best) / float64(total), best
	}

	const scale = 2.0
	for _, tc := range []struct {
		name     string
		theme    *Theme
		darkMode bool
	}{
		{"light", LightTheme(), false},
		{"dark", DarkTheme(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(8).Padding(12).Width(380).Background(th.Background).Child(
					Disclosure("ltr-closed", "More details", false).OnToggle(func(*Cx, bool) {}),
					Disclosure("ltr-open", "More details", true).OnToggle(func(*Cx, bool) {}).
						Content(Div().ID("body").Row().Child(Text("Expanded body"))),
					Disclosure("rtl-closed", "More details", false).LayoutDirection(LayoutDirectionRightToLeft).
						OnToggle(func(*Cx, bool) {}),
					Disclosure("rtl-open", "More details", true).LayoutDirection(LayoutDirectionRightToLeft).
						OnToggle(func(*Cx, bool) {}).
						Content(Div().ID("body").Row().Child(Text("Expanded body"))),
					Disclosure("ltr-disabled", "Disabled item", false).Disabled(true),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 380, Scale: scale, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			if tc.darkMode {
				h.Run(func(a *App) { a.SetTheme(th) })
				h.Advance(time.Second)
			}
			noErrors(t, h)

			snap := func() ([3]uint8, func(px, py int) [3]uint8, func(lx, ly float32) [3]uint8) {
				t.Helper()
				img, err := h.Screenshot()
				if errors.Is(err, ErrNoRenderer) {
					t.Skip(err)
				}
				if err != nil {
					t.Fatal(err)
				}
				atPhys := func(px, py int) [3]uint8 {
					c := img.RGBAAt(px, py)
					return [3]uint8{c.R, c.G, c.B}
				}
				return toRGB(th.Background), atPhys, func(lx, ly float32) [3]uint8 {
					return atPhys(int(math.Round(float64(lx)*scale)), int(math.Round(float64(ly)*scale)))
				}
			}

			bgWant, atPhys, _ := snap()

			extractInkGrid := func(b Rect) (inkGrid, int, int) {
				x0 := int(math.Floor(float64(b.X) * scale))
				y0 := int(math.Floor(float64(b.Y) * scale))
				x1 := int(math.Ceil(float64(b.X+b.Width) * scale))
				y1 := int(math.Ceil(float64(b.Y+b.Height) * scale))
				minX, minY, maxX, maxY := x1, y1, x0-1, y0-1
				hits, peak := 0, 0
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						d := maxDiff(atPhys(x, y), bgWant)
						if d > peak {
							peak = d
						}
						if d >= 20 {
							hits++
							minX = min(minX, x)
							minY = min(minY, y)
							maxX = max(maxX, x)
							maxY = max(maxY, y)
						}
					}
				}
				if maxX < minX || maxY < minY {
					return inkGrid{}, hits, peak
				}
				g := inkGrid{w: maxX - minX + 1, h: maxY - minY + 1, data: make([]int, (maxX-minX+1)*(maxY-minY+1))}
				for y := minY; y <= maxY; y++ {
					for x := minX; x <= maxX; x++ {
						d := maxDiff(atPhys(x, y), bgWant)
						if d >= 10 {
							g.data[(y-minY)*g.w+(x-minX)] = d
						}
					}
				}
				return g, hits, peak
			}
			halfInk := func(b Rect) (left, right int) {
				x0 := int(math.Floor(float64(b.X) * scale))
				y0 := int(math.Floor(float64(b.Y) * scale))
				x1 := int(math.Ceil(float64(b.X+b.Width) * scale))
				y1 := int(math.Ceil(float64(b.Y+b.Height) * scale))
				midX := (x0 + x1) / 2
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if maxDiff(atPhys(x, y), bgWant) >= 20 {
							if x < midX {
								left++
							} else {
								right++
							}
						}
					}
				}
				return left, right
			}

			grids := map[string]inkGrid{}
			peaks := map[string]int{}
			for _, sp := range []struct {
				id  string
				rtl bool
			}{
				{"ltr-closed", false},
				{"ltr-open", false},
				{"rtl-closed", true},
				{"rtl-open", true},
			} {
				title := presentedNode(h, "root/"+sp.id+"/title")
				iconNode, textNode := title.children[0], title.children[1]
				if !sp.rtl && iconNode.bounds.X+iconNode.bounds.Width >= textNode.bounds.X {
					t.Errorf("%s LTR icon %v should sit to the left of text %v", sp.id, iconNode.bounds, textNode.bounds)
				}
				if sp.rtl && textNode.bounds.X+textNode.bounds.Width >= iconNode.bounds.X {
					t.Errorf("%s RTL text %v should sit to the left of icon %v", sp.id, textNode.bounds, iconNode.bounds)
				}
				grid, iconHits, iconPeak := extractInkGrid(iconNode.bounds)
				if iconHits < 12 {
					t.Errorf("%s icon rendered only %d ink pixels in %v (want >= 12)", sp.id, iconHits, iconNode.bounds)
				}
				_, textHits, textPeak := extractInkGrid(textNode.bounds)
				if textHits < 25 {
					t.Errorf("%s text rendered only %d ink pixels in %v (want >= 25)", sp.id, textHits, textNode.bounds)
				}
				left, right := halfInk(title.bounds)
				if !sp.rtl && (left == 0 || left <= right*3) {
					t.Errorf("%s LTR title ink left=%d right=%d, want left > right*3", sp.id, left, right)
				}
				if sp.rtl && (right == 0 || right <= left*3) {
					t.Errorf("%s RTL title ink left=%d right=%d, want right > left*3", sp.id, left, right)
				}
				grids[sp.id] = grid
				peaks[sp.id] = max(iconPeak, textPeak)
			}

			// Pixel-level proof that RTL mirrors the collapsed chevron horizontally.
			ltrSelfMirror, _ := bestShiftDiff(grids["ltr-closed"], mirrorH(grids["ltr-closed"]))
			if ltrSelfMirror < 0.25 {
				t.Errorf("LTR collapsed chevron unexpectedly symmetric: self-mirror diff = %.3f", ltrSelfMirror)
			}
			closedDirect, _ := bestShiftDiff(grids["ltr-closed"], grids["rtl-closed"])
			closedMirrored, _ := bestShiftDiff(mirrorH(grids["ltr-closed"]), grids["rtl-closed"])
			if closedMirrored >= closedDirect*0.45 || closedMirrored > 0.20 {
				t.Errorf("RTL collapsed chevron not horizontally mirrored: mirroredDiff=%.3f directDiff=%.3f", closedMirrored, closedDirect)
			}
			openDirect, _ := bestShiftDiff(grids["ltr-open"], grids["rtl-open"])
			openVsClosed, _ := bestShiftDiff(grids["ltr-open"], grids["ltr-closed"])
			if openDirect > 0.20 || openVsClosed < 0.25 {
				t.Errorf("open chevron mismatch: ltr-vs-rtl=%.3f open-vs-closed=%.3f", openDirect, openVsClosed)
			}

			// Expanded body ink and alignment.
			for _, sp := range []struct {
				id  string
				rtl bool
			}{
				{"ltr-open", false},
				{"rtl-open", true},
			} {
				body := presentedNode(h, "root/"+sp.id+"/content/body")
				_, bodyHits, _ := extractInkGrid(body.bounds)
				if bodyHits < 20 {
					t.Errorf("%s expanded body rendered only %d ink pixels", sp.id, bodyHits)
				}
				left, right := halfInk(body.bounds)
				if !sp.rtl && (left == 0 || left <= right*3) {
					t.Errorf("%s LTR body ink left=%d right=%d, want left > right*3", sp.id, left, right)
				}
				if sp.rtl && (right == 0 || right <= left*3) {
					t.Errorf("%s RTL body ink left=%d right=%d, want right > left*3", sp.id, left, right)
				}
			}

			// Disabled disclosure renders with noticeably lower contrast (0.5 opacity).
			disTitle := presentedNode(h, "root/ltr-disabled/title")
			_, _, disIconPeak := extractInkGrid(disTitle.children[0].bounds)
			_, _, disTextPeak := extractInkGrid(disTitle.children[1].bounds)
			disPeak := max(disIconPeak, disTextPeak)
			if disPeak == 0 || disPeak > int(float64(peaks["ltr-closed"])*0.70) {
				t.Errorf("disabled peak contrast = %d, want < 0.70 * enabled peak %d", disPeak, peaks["ltr-closed"])
			}

			// Hover fills the title background with SurfaceHover after transition settles.
			must(t, h.Hover("root/ltr-closed/title"))
			h.Advance(time.Second)
			_, _, atLogHover := snap()
			ltrTitle := presentedNode(h, "root/ltr-closed/title")
			hoverGot := atLogHover(ltrTitle.bounds.X+ltrTitle.bounds.Width-12, ltrTitle.bounds.Y+ltrTitle.bounds.Height/2)
			hoverWant := blendOver(th.SurfaceHover, th.Background)
			if !closeRGB(hoverGot, hoverWant, 4) {
				t.Errorf("hover pixel = %v, want %v (surfaceHover=%+v bg=%+v)", hoverGot, hoverWant, th.SurfaceHover, th.Background)
			}

			// Keyboard focus draws the focus ring along the outside edge of the title box.
			h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 1, Y: 1}) })
			h.Focus("root/ltr-closed/title")
			h.Advance(time.Second)
			_, atPhysFocus, atLogFocus := snap()
			idleGot := atLogFocus(ltrTitle.bounds.X+ltrTitle.bounds.Width-12, ltrTitle.bounds.Y+ltrTitle.bounds.Height/2)
			if !closeRGB(idleGot, bgWant, 3) {
				t.Errorf("title pixel after hover exit = %v, want background %v", idleGot, bgWant)
			}
			fx0 := int(math.Floor(float64(ltrTitle.bounds.X-3) * scale))
			fx1 := int(math.Ceil(float64(ltrTitle.bounds.X+ltrTitle.bounds.Width+3) * scale))
			topY0 := int(math.Floor(float64(ltrTitle.bounds.Y-3) * scale))
			topY1 := int(math.Ceil(float64(ltrTitle.bounds.Y) * scale))
			focusWant := blendOver(th.Focus, th.Background)
			ringHits := 0
			for y := max(0, topY0); y < topY1; y++ {
				for x := max(0, fx0); x < fx1; x++ {
					px := atPhysFocus(x, y)
					if maxDiff(px, bgWant) >= 20 && maxDiff(px, focusWant) <= 30 {
						ringHits++
					}
				}
			}
			if ringHits < 40 {
				t.Errorf("focus ring rendered only %d matching pixels along top border (want >= 40, focusWant=%v)", ringHits, focusWant)
			}
		})
	}
}
