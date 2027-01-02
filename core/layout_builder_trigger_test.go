package core

import (
	"fmt"
	"testing"
)

func TestCollapsedLayoutBuilderRebuildsWhenShown(t *testing.T) {
	runCase := func(t *testing.T, inOverlay bool) {
		t.Helper()
		anchorRef := NewRef()
		rowW := NewState(float32(220))
		hideLB := NewState(false)
		ovState := NewOverflowState()
		builds := 0

		makeOverflow := func(cx *Cx) Element {
			w := rowW.Get(cx)
			hidden := hideLB.Get(cx)
			lbStyle := NewStyle().Width(80).Height(24)
			if hidden {
				lbStyle = lbStyle.Hidden(true)
			}
			return OverflowRow(OverflowRowSpec{
				State: ovState,
				Items: []OverflowItemSpec{
					{Pinned: true, Child: Div().ID("pin").Style(NewStyle().Width(100).Height(24).Build())},
					{
						Child: LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if !IsVerifyReadOnly(cx) {
								builds++
							}
							return Div().ID("lb-child").Style(NewStyle().Width(60).Height(20).Build())
						}).ID("lb").Style(lbStyle.Build()),
					},
				},
			}).Style(NewStyle().Width(w).Height(30).Build())
		}

		var root Element
		if inOverlay {
			root = Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(60).Height(20).Build()),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content:   makeOverflow,
				}),
			).Style(NewStyle().Width(280).Height(160).Build())
		} else {
			root = Func(makeOverflow)
		}

		hc := newLBHeadless(t, root, 280, 160, true)
		if builds != 1 {
			t.Fatalf("Frame 1 builds = %d, want 1", builds)
		}
		lbNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "lb")
		if lbNode == nil || lbNode.flags&flagCollapsed != 0 {
			t.Fatalf("expected lb visible on Frame 1: %+v", lbNode)
		}
		origC := lbNode.layoutBuilderCold().lastConstraints

		// Frame 2: narrow OverflowRow so LB collapses.
		runLBFrames(t, hc, func(any) { rowW.Set(110) })
		if lbNode.flags&flagCollapsed == 0 {
			t.Fatal("expected lb collapsed on narrow OverflowRow")
		}
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked on collapsed LB: %#x", lbNode.dirty)
		}

		// Frame 3: while collapsed, toggle Hidden(true).
		runLBFrames(t, hc, func(any) { hideLB.Set(true) })
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked after Hidden(true) while collapsed: %#x", lbNode.dirty)
		}

		// Frame 4: while STILL collapsed, toggle Hidden(false) -> records lb.needsBuild=true, clears dirtyPostLayout, strict Oracle clean!
		runLBFrames(t, hc, func(any) { hideLB.Set(false) })
		if lbNode.dirty&dirtyPostLayout != 0 {
			t.Fatalf("dirtyPostLayout leaked after Hidden(false) while collapsed: %#x", lbNode.dirty)
		}
		if !lbNode.layoutBuilderCold().needsBuild {
			t.Fatal("expected lb.needsBuild=true after Hidden(true)->Hidden(false) while collapsed")
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("strict Oracle mismatch while collapsed/hidden toggling: %v", errs)
		}

		// Frame 5: widen OverflowRow back to exact original width (220) -> identical constraints must still rebuild cleanly!
		runLBFrames(t, hc, func(any) { rowW.Set(220) })
		if lbNode.flags&flagCollapsed != 0 {
			t.Fatal("expected lb uncollapsed after widening")
		}
		if lbNode.layoutBuilderCold().lastConstraints != origC {
			t.Fatalf("expected identical original constraints %+v, got %+v", origC, lbNode.layoutBuilderCold().lastConstraints)
		}
		if builds != 2 {
			t.Fatalf("expected rebuild on uncollapse after Hidden(true)->Hidden(false): builds=%d, want 2", builds)
		}
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors after widening back: %v", errs)
		}
	}

	t.Run("main_overflow_row", func(t *testing.T) { runCase(t, false) })
	t.Run("overlay_overflow_row", func(t *testing.T) { runCase(t, true) })
}

func TestVirtualRowComputedChangeIsLogicalWork(t *testing.T) {
	base := NewState(0)
	parity := NewComputed(func(rc ReadContext) int { return base.Get(rc) % 2 })
	builds := 0
	lastParity := -1
	root := Column(
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(10).Height(10).Build())
			},
		}),
		VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 30,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				val := parity.Get(vc)
				if !IsVerifyReadOnly(vc) {
					builds++
					lastParity = val
				}
				return Div().ID("vs-row").Style(NewStyle().Width(40).Height(20).Build())
			},
		}).ID("vs").Style(NewStyle().Width(100).Height(40).Build()),
	).Style(NewStyle().Width(120).Height(60).Build())

	hc := newLBHeadless(t, root, 120, 60, true)
	tree := hc.win.pipeline.tree
	if tree.rootNode().kind == kindVirtualScroll || findFirstVirtualScrollNode(tree.rootNode()) == nil {
		t.Fatal("expected a non-root VirtualScroll")
	}
	if builds != 1 || hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatalf("unexpected initial state: builds=%d", builds)
	}

	base.Set(2)
	if tree.rootNode().dirty&subDirtyPostLayout == 0 {
		t.Fatal("expected Check notification to bubble subDirtyPostLayout to root")
	}
	if hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("same-parity Check->Clean must not report logical work")
	}
	base.Set(3)
	if !hc.win.hasLogicalWorkForDiscreteFlush() {
		t.Fatal("changed parity below a non-root VirtualScroll must report logical work")
	}
	hc.Frame()
	if builds != 2 || lastParity != 1 {
		t.Fatalf("row was not rebuilt: builds=%d lastParity=%d", builds, lastParity)
	}
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

type changingFrameStep struct {
	name string
	act  func()
	want map[string]float32
}

type changingFrameScenario struct {
	name     string
	root     Element
	lbBuilds *int
	steps    []changingFrameStep
}

func runChangingFrameScenario(t *testing.T, sc changingFrameScenario) {
	t.Helper()
	hc := newLBHeadless(t, sc.root, 240, 160, true)
	if err := hc.win.pipeline.lastVerifyErr; err != nil {
		t.Fatalf("mount frame oracle mismatch: %v", err)
	}
	if *sc.lbBuilds != 1 {
		t.Fatalf("mount LayoutBuilder builds = %d, want 1", *sc.lbBuilds)
	}
	for _, st := range sc.steps {
		runChangingFrame(t, hc, st.name, st.act)
		for id, want := range st.want {
			info, err := hc.Inspect(id)
			if err != nil {
				t.Fatalf("%s: inspect %q: %v", st.name, id, err)
			}
			if info.Bounds.Width != want {
				t.Fatalf("%s: %q width = %v, want %v", st.name, id, info.Bounds.Width, want)
			}
		}
	}
	// Every step is a descendant-only update: the builder body must never re-run.
	if *sc.lbBuilds != 1 {
		t.Fatalf("LayoutBuilder builds = %d, want 1 (Path 2 only)", *sc.lbBuilds)
	}
}

func changingFrameScenarios() []changingFrameScenario {
	var out []changingFrameScenario
	add := func(name string, mk func(builds *int) (Element, []changingFrameStep)) {
		builds := new(int)
		root, steps := mk(builds)
		out = append(out, changingFrameScenario{name: name, root: Column(root).Style(NewStyle().Width(240).Height(160).Build()), lbBuilds: builds, steps: steps})
	}
	col := func(children ...Element) Element {
		return Column(children...).Style(NewStyle().Width(200).Height(100).Build())
	}

	add("func_dirty_and_clean_sibling", func(b *int) (Element, []changingFrameStep) {
		s1, s2 := NewState(float32(20)), NewState(float32(20))
		lb := countingLB(b, func(*Cx) Element {
			return col(
				lbTestFunc("f1", func(cx *Cx) float32 { return s1.Get(cx) }),
				lbTestFunc("f2", func(cx *Cx) float32 { return s2.Get(cx) }),
			)
		})
		return lb, []changingFrameStep{
			{"f1 dirty", func() { s1.Set(40) }, map[string]float32{"f1": 40, "f2": 20}},
			{"f2 dirty", func() { s2.Set(50) }, map[string]float32{"f1": 40, "f2": 50}},
			{"both dirty", func() { s1.Set(21); s2.Set(22) }, map[string]float32{"f1": 21, "f2": 22}},
		}
	})

	add("component_dirty_and_clean_sibling", func(b *int) (Element, []changingFrameStep) {
		s1, s2 := NewState(float32(20)), NewState(float32(20))
		lb := countingLB(b, func(*Cx) Element {
			return col(
				lbTestMount("c1", func(rc ReadContext) float32 { return s1.Get(rc) }),
				lbTestMount("c2", func(rc ReadContext) float32 { return s2.Get(rc) }),
			)
		})
		return lb, []changingFrameStep{
			{"c1 dirty", func() { s1.Set(30) }, map[string]float32{"c1": 30, "c2": 20}},
			{"c2 dirty", func() { s2.Set(35) }, map[string]float32{"c1": 30, "c2": 35}},
		}
	})

	add("component_and_func_check_clean_and_check_dirty", func(b *int) (Element, []changingFrameStep) {
		src := NewState(0)
		big := NewComputed(func(rc ReadContext) bool { return src.Get(rc) >= 10 })
		pick := func(rc ReadContext) float32 {
			if big.Get(rc) {
				return 40
			}
			return 20
		}
		lb := countingLB(b, func(*Cx) Element {
			return col(
				lbTestMount("cc", pick),
				lbTestFunc("cf", func(cx *Cx) float32 { return pick(cx) }),
			)
		})
		return lb, []changingFrameStep{
			{"check->clean (stays small)", func() { src.Set(5) }, map[string]float32{"cc": 20, "cf": 20}},
			{"check->dirty (becomes big)", func() { src.Set(20) }, map[string]float32{"cc": 40, "cf": 40}},
			{"check->clean (stays big)", func() { src.Set(30) }, map[string]float32{"cc": 40, "cf": 40}},
			{"check->dirty (small again)", func() { src.Set(2) }, map[string]float32{"cc": 20, "cf": 20}},
		}
	})

	add("error_boundary_body_and_fallback", func(b *int) (Element, []changingFrameStep) {
		bodyW, innerW := NewState(float32(20)), NewState(float32(20))
		fail, fbW := NewState(false), NewState(float32(20))
		healthy := ErrorBoundary(func(cx *Cx) Element {
			return Column(
				lbTestBox("b-body", bodyW.Get(cx)),
				lbTestFunc("b-inner", func(cx *Cx) float32 { return innerW.Get(cx) }),
			)
		}, func(error, func()) Element { return lbTestBox("b-unused", 1) })
		failing := ErrorBoundary(func(cx *Cx) Element {
			if fail.Get(cx) {
				panic("r9 boom")
			}
			return lbTestBox("x-ok", 20)
		}, func(error, func()) Element {
			return lbTestFunc("x-fb", func(cx *Cx) float32 { return fbW.Get(cx) })
		})
		lb := countingLB(b, func(*Cx) Element { return col(healthy, failing) })
		return lb, []changingFrameStep{
			{"boundary body dirty", func() { bodyW.Set(40) }, map[string]float32{"b-body": 40, "b-inner": 20}},
			{"boundary descendant dirty only", func() { innerW.Set(45) }, map[string]float32{"b-body": 40, "b-inner": 45}},
			{"boundary enters fallback in Path 2", func() { fail.Set(true) }, map[string]float32{"x-fb": 20}},
			{"fallback descendant dirty only", func() { fbW.Set(33) }, map[string]float32{"x-fb": 33}},
		}
	})

	add("nested_layout_builder_and_container_chain", func(b *int) (Element, []changingFrameStep) {
		so, si, sd := NewState(float32(20)), NewState(float32(20)), NewState(float32(20))
		innerBuilds := 0
		lb := countingLB(b, func(*Cx) Element {
			return col(
				lbTestFunc("fo", func(cx *Cx) float32 { return so.Get(cx) }),
				Column(Row(Column(lbTestFunc("deep", func(cx *Cx) float32 { return sd.Get(cx) })))).Style(NewStyle().Width(100).Height(30).Build()),
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						innerBuilds++
					}
					return Column(lbTestFunc("fi", func(cx *Cx) float32 { return si.Get(cx) })).Style(NewStyle().Width(100).Height(20).Build())
				}).ID("inner-lb").Style(NewStyle().Width(100).Height(20).Build()),
			)
		})
		return lb, []changingFrameStep{
			{"inner LB descendant dirty", func() { si.Set(40) }, map[string]float32{"fi": 40, "fo": 20, "deep": 20}},
			{"outer LB descendant dirty", func() { so.Set(35) }, map[string]float32{"fi": 40, "fo": 35, "deep": 20}},
			{"deep container chain dirty", func() { sd.Set(44) }, map[string]float32{"deep": 44}},
			{"outer and inner dirty together", func() { so.Set(21); si.Set(22); sd.Set(23) }, map[string]float32{"fo": 21, "fi": 22, "deep": 23}},
		}
	})

	add("environment_change_and_removal_below_retained_provider", func(b *int) (Element, []changingFrameStep) {
		key := NewEnvironmentKey[float32](20)
		envVal, envOn, own := NewState(float32(30)), NewState(true), NewState(float32(0))
		lb := countingLB(b, func(*Cx) Element {
			return col(Func(func(cx *Cx) Element {
				inner := Column(
					lbTestFunc("e1", func(cx *Cx) float32 { return ReadEnvironment(cx, key) }),
					lbTestFunc("e2", func(cx *Cx) float32 { return ReadEnvironment(cx, key) + own.Get(cx) }),
				)
				if envOn.Get(cx) {
					return WithEnvironment(key, envVal.Get(cx), inner)
				}
				return inner
			}))
		})
		return lb, []changingFrameStep{
			{"consumer dirty, env from retained scope", func() { own.Set(5) }, map[string]float32{"e1": 30, "e2": 35}},
			{"env value change", func() { envVal.Set(40) }, map[string]float32{"e1": 40, "e2": 45}},
			{"env removal", func() { envOn.Set(false) }, map[string]float32{"e1": 20, "e2": 25}},
			{"env restored", func() { envOn.Set(true) }, map[string]float32{"e1": 40, "e2": 45}},
		}
	})

	add("theme_change_and_removal_below_retained_provider", func(b *int) (Element, []changingFrameStep) {
		dark := DarkTheme()
		pick := func(cx *Cx) float32 {
			if cx.Theme().Background == dark.Background {
				return 40
			}
			return 20
		}
		themed, themeOn, own := NewState(false), NewState(true), NewState(float32(0))
		lb := countingLB(b, func(*Cx) Element {
			return col(Func(func(cx *Cx) Element {
				inner := Column(
					lbTestFunc("t1", pick),
					lbTestFunc("t2", func(cx *Cx) float32 { return pick(cx) + own.Get(cx) }),
				)
				if themeOn.Get(cx) && themed.Get(cx) {
					return WithTheme(dark, inner)
				}
				return inner
			}))
		})
		return lb, []changingFrameStep{
			{"consumer dirty under light", func() { own.Set(3) }, map[string]float32{"t1": 20, "t2": 23}},
			{"theme override applied", func() { themed.Set(true) }, map[string]float32{"t1": 40, "t2": 43}},
			{"consumer dirty under retained dark scope", func() { own.Set(7) }, map[string]float32{"t1": 40, "t2": 47}},
			{"theme override removed", func() { themeOn.Set(false) }, map[string]float32{"t1": 20, "t2": 27}},
		}
	})

	add("text_and_scroll_descendants", func(b *int) (Element, []changingFrameStep) {
		label, w := NewState("short"), NewState(float32(20))
		lb := countingLB(b, func(*Cx) Element {
			return col(
				Func(func(cx *Cx) Element {
					return Text(label.Get(cx)).ID("txt").Style(NewStyle().Height(16).Build())
				}),
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Child: Div().Style(NewStyle().Width(20).Height(200).Build())}).ID("sv").Style(NewStyle().Width(60).Height(30).Build()),
				lbTestFunc("tw", func(cx *Cx) float32 { return w.Get(cx) }),
			)
		})
		return lb, []changingFrameStep{
			{"text content change", func() { label.Set("a much longer label") }, nil},
			{"sibling only next to scroll", func() { w.Set(44) }, map[string]float32{"tw": 44, "sv": 60}},
			{"text and sibling together", func() { label.Set("x"); w.Set(22) }, map[string]float32{"tw": 22}},
		}
	})

	return out
}

func TestLayoutBuilderPath2MatchesOracleInChangingFrame(t *testing.T) {
	for _, sc := range changingFrameScenarios() {
		t.Run(sc.name, func(t *testing.T) { runChangingFrameScenario(t, sc) })
	}
}

// TestLayoutBuilderPath1WithRetainedDirtyDescendant changes the builder's
// constraints and a retained descendant in the same frame (Path 1 + dirty
// retained Func) and through the nested-root path (LayoutBuilder rebuilt from
// the parent).
func TestLayoutBuilderPath1WithRetainedDirtyDescendant(t *testing.T) {
	w, s := NewState(float32(150)), NewState(float32(20))
	builds := 0
	root := Func(func(cx *Cx) Element {
		return Column(
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					builds++
				}
				return Column(lbTestFunc("f", func(cx *Cx) float32 { return s.Get(cx) })).Style(NewStyle().Width(100).Height(20).Build())
			}).ID("lb").Style(NewStyle().Width(w.Get(cx)).Height(40).Build()),
		).Style(NewStyle().Width(240).Height(160).Build())
	})
	hc := newLBHeadless(t, root, 240, 160, true)
	runChangingFrame(t, hc, "width and descendant", func() { w.Set(200); s.Set(40) })
	runChangingFrame(t, hc, "descendant only", func() { s.Set(44) })
	if info, err := hc.Inspect("f"); err != nil || info.Bounds.Width != 44 {
		t.Fatalf("f = %+v err=%v, want width 44", info, err)
	}
}

// A LayoutBuilder whose post-layout trigger is absorbed without running any Path
// must still release the ancestor subDirtyPostLayout bits.
func TestLayoutBuilderPostLayoutDirtySettlesWithoutPath(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run("hidden builder absorbs direct state change/"+mode, func(t *testing.T) {
			hidden, val := NewState(false), NewState(1)
			root := Func(func(cx *Cx) Element {
				return Column(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						return lbTestBox("leaf", float32(10*val.Get(cx)))
					}).ID("lb").Style(fixedBoxStyle(80, 20, hidden.Get(cx))),
				).Style(NewStyle().Width(200).Height(100).Build())
			})
			hc := newLBHeadless(t, root, 200, 100, verify)
			requireSettled(t, hc, "mount")
			runSettled(t, hc, "hide", func() { hidden.Set(true) })
			runSettled(t, hc, "state change while hidden", func() { val.Set(3) })
			runSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("shown leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}

	for mode, verify := range verifyModes {
		t.Run("visible builder resolves computed check to clean/"+mode, func(t *testing.T) {
			raw, builds := NewState(1), 0
			parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
			root := Column(
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						builds++
					}
					return lbTestBox("leaf", float32(10+parity.Get(cx)))
				}).Style(NewStyle().Width(80).Height(20).Build()),
			).Style(NewStyle().Width(200).Height(100).Build())
			hc := newLBHeadless(t, root, 200, 100, verify)
			requireSettled(t, hc, "mount")
			runSettled(t, hc, "same parity", func() { raw.Set(3) })
			if builds != 1 {
				t.Fatalf("unchanged Computed rebuilt the builder: builds=%d", builds)
			}
			runSettled(t, hc, "flipped parity", func() { raw.Set(4) })
			if builds != 2 {
				t.Fatalf("changed Computed builds = %d, want 2", builds)
			}
		})
	}
}

// hiddenOverlayRoot returns a tree whose Overlay content root can be hidden, so
// the Overlay scope has no visual root and its builders defer every Path.
func hiddenOverlayRoot(hidden *State[bool], wrap func(cx *Cx, ov Element) Element, body func(cx *Cx) Element) Element {
	anchorRef := NewRef()
	return Func(func(cx *Cx) Element {
		return Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
			wrap(cx, Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(cx *Cx) Element {
					return Div(
						LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							return body(cx)
						}).ID("ov-lb").Style(NewStyle().Width(80).Height(20).Build()),
					).Style(fixedBoxStyle(100, 40, hidden.Get(cx)))
				},
			})),
		).Style(NewStyle().Width(240).Height(160).Build())
	})
}

func overlayAsIs(_ *Cx, ov Element) Element { return ov }

func TestLayoutBuilderHiddenOverlayAbsorbsPostLayoutTrigger(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run("hidden overlay content/"+mode, func(t *testing.T) {
			hidden, val := NewState(false), NewState(1)
			root := hiddenOverlayRoot(hidden, overlayAsIs, func(cx *Cx) Element {
				return lbTestBox("leaf", float32(10*val.Get(cx)))
			})
			hc := newLBHeadless(t, root, 240, 160, verify)
			requireSettled(t, hc, "mount")
			runSettled(t, hc, "hide", func() { hidden.Set(true) })
			runSettled(t, hc, "state change while hidden", func() { val.Set(3) })
			runSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("shown leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

type widthComp struct {
	width func(cx *Cx) float32
}

func (c *widthComp) Build(cx *Cx) Element { return lbTestBox("width-leaf", c.width(cx)) }

// twicePerFrameRoot returns a Row where the trailing builder runs Path 1 twice in
// one frame: once for its own state, once after the leading builder resizes.
func twicePerFrameRoot(lead, own *State[float32], builds *int, body func(c BoxConstraints) Element) Element {
	return Row(
		LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			return Div().Style(NewStyle().Width(lead.Get(cx)).Height(20).Build())
		}).Style(NewStyle().Height(20).Shrink(0).Build()),
		LayoutBuilder(func(cx *Cx, c BoxConstraints) Element {
			if !IsVerifyReadOnly(cx) {
				*builds++
			}
			_ = own.Get(cx)
			return body(c)
		}).Style(NewStyle().Flex1().MinWidth(0).Height(20).Build()),
	).Style(NewStyle().Width(300).Height(40).Build())
}

func TestLayoutBuilderPath1TwicePerFrameReplaysComponents(t *testing.T) {
	envKey := NewEnvironmentKey[float32](0)
	cases := map[string]func(c BoxConstraints) Element{
		"props": func(c BoxConstraints) Element {
			return MountWith(c.MaxWidth, func(_ *InitContext, props ReadSource[float32]) *widthComp {
				return &widthComp{width: func(cx *Cx) float32 { return props.Get(cx) }}
			})
		},
		"env": func(c BoxConstraints) Element {
			return WithEnvironment(envKey, c.MaxWidth, Mount(func(*InitContext) *widthComp {
				return &widthComp{width: func(cx *Cx) float32 { return ReadEnvironment(cx, envKey) }}
			}))
		},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			lead, own, builds := NewState(float32(20)), NewState(float32(0)), 0
			hc := newLBHeadless(t, twicePerFrameRoot(lead, own, &builds, body), 300, 40, true)
			requireSettled(t, hc, "mount")
			before := builds
			runSettled(t, hc, "two builds in one frame", func() { lead.Set(80); own.Set(1) })
			if got := builds - before; got != 2 {
				t.Fatalf("trailing builder ran %d times, want 2", got)
			}
			if info, err := hc.Inspect("width-leaf"); err != nil || info.Bounds.Width != 220 {
				t.Fatalf("width-leaf = %+v, err=%v, want width 220", info.Bounds, err)
			}
		})
	}
}

// providerCase changes one provider around ov; readers see want once on is set.
type providerCase struct {
	name string
	wrap func(on bool, ov Element) Element
	read func(cx *Cx) float32
	want float32
}

func providerCases() []providerCase {
	envKey := NewEnvironmentKey[float32](10)
	dark := DarkTheme()
	styles := NewComponentStyles(ComponentStylesOptions{DialogCard: NewStyle().Width(1).Build()})
	readEnv := func(cx *Cx) float32 { return ReadEnvironment(cx, envKey) }
	pick := func(on bool, width float32) float32 {
		if on {
			return width
		}
		return 20
	}
	readTheme := func(cx *Cx) float32 { return pick(cx.Theme().Background == dark.Background, 40) }
	return []providerCase{
		{"env value", func(on bool, ov Element) Element { return WithEnvironment(envKey, pick(on, 30), ov) }, readEnv, 30},
		{"env added", func(on bool, ov Element) Element {
			if on {
				return WithEnvironment(envKey, 30, ov)
			}
			return ov
		}, readEnv, 30},
		{"env removed", func(on bool, ov Element) Element {
			if on {
				return ov
			}
			return WithEnvironment(envKey, 30, ov)
		}, readEnv, 10},
		{"env shadowed", func(on bool, ov Element) Element {
			if on {
				ov = WithEnvironment(envKey, 35, ov)
			}
			return WithEnvironment(envKey, 20, Div(ov))
		}, readEnv, 35},
		{"theme added", func(on bool, ov Element) Element {
			if on {
				return WithTheme(dark, ov)
			}
			return ov
		}, readTheme, 40},
		{"theme value", func(on bool, ov Element) Element {
			if on {
				return WithTheme(dark, ov)
			}
			return WithTheme(LightTheme(), ov)
		}, readTheme, 40},
		{"control size added", func(on bool, ov Element) Element {
			if on {
				return WithControlSize(ControlSizeLarge, ov)
			}
			return ov
		}, func(cx *Cx) float32 { return pick(cx.ControlSize() == ControlSizeLarge, 40) }, 40},
		{"component styles added", func(on bool, ov Element) Element {
			if on {
				return WithComponentStyles(styles, ov)
			}
			return ov
		}, func(cx *Cx) float32 { return pick(cx.ComponentStyles() != nil, 40) }, 40},
	}
}

// A provider can change above a builder in a hidden Overlay. Path 2 must still run
// in that frame, or the reconcile work is published again after every frame.
func TestLayoutBuilderHiddenOverlayPath2UnderChangingProvider(t *testing.T) {
	for _, tc := range providerCases() {
		t.Run(tc.name, func(t *testing.T) {
			hidden, on := NewState(false), NewState(false)
			root := hiddenOverlayRoot(hidden,
				func(cx *Cx, ov Element) Element { return tc.wrap(on.Get(cx), ov) },
				func(*Cx) Element { return lbTestFunc("leaf", tc.read) })
			hc := newLBHeadless(t, root, 240, 160, true)
			requireSettled(t, hc, "mount")
			runSettled(t, hc, "hide", func() { hidden.Set(true) })
			runSettled(t, hc, "provider change while hidden", func() { on.Set(true) })
			if findNodeByID(hc.win.pipeline.tree.rootNode(), "ov-lb").layoutBuilderCold().subReconcileDirty {
				t.Fatal("hidden builder kept Path 2 pending")
			}
			runSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != tc.want {
				t.Fatalf("shown leaf = %+v, err=%v, want width %v", info.Bounds, err, tc.want)
			}
		})
	}
}

// Path 2 of an outer builder mounts, moves and unmounts an inner one, including in
// the same frame as the inner builder's own change.
func TestLayoutBuilderPath2RestructuresInnerBuilder(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run("mount move unmount/"+mode, func(t *testing.T) {
			hidden, slot, width, builds := NewState(false), NewState(0), NewState[float32](20), 0
			innerKey := NewGlobalKey()
			root := Func(func(cx *Cx) Element {
				return Column(Div(countingLB(&builds, func(*Cx) Element {
					return Func(func(cx *Cx) Element {
						at := func(want int) Element {
							if slot.Get(cx) != want {
								return nil
							}
							return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return lbTestBox("inner-leaf", width.Get(cx)) }).
								GlobalKey(innerKey).Style(NewStyle().Width(100).Height(20).Build())
						}
						return Column(Div(at(1)), Div(at(2)))
					})
				})).Style(fixedBoxStyle(200, 100, hidden.Get(cx)))).Style(NewStyle().Width(240).Height(160).Build())
			})
			hc := newLBHeadless(t, root, 240, 160, verify)
			requireSettled(t, hc, "mount")
			want := func(label string, width float32) {
				t.Helper()
				info, err := hc.Inspect("inner-leaf")
				if width == 0 {
					if err == nil {
						t.Fatalf("%s: inner builder is still mounted", label)
					}
					return
				}
				if err != nil || info.Bounds.Width != width {
					t.Fatalf("%s: inner-leaf = %+v, err=%v, want width %v", label, info.Bounds, err, width)
				}
			}
			runSettled(t, hc, "mount inner", func() { slot.Set(1) })
			want("mount inner", 20)
			runSettled(t, hc, "move and change inner", func() { slot.Set(2); width.Set(30) })
			want("move and change inner", 30)
			runSettled(t, hc, "unmount inner", func() { slot.Set(0) })
			want("unmount inner", 0)
			runSettled(t, hc, "hide", func() { hidden.Set(true) })
			runSettled(t, hc, "mount inner while hidden", func() { slot.Set(1); width.Set(40) })
			runSettled(t, hc, "move inner while hidden", func() { slot.Set(2) })
			runSettled(t, hc, "show", func() { hidden.Set(false) })
			want("show", 40)
			if builds != 2 {
				t.Fatalf("outer builder ran %d times, want 2 (mount and show)", builds)
			}
		})
	}
}

// triggerHost places content where its builders lose Path 1, or keep it for the
// "visible" case. off switches the host into that state.
type triggerHost struct {
	name string
	// mounted reports whether content exists before off is first set.
	mounted bool
	wrap    func(cx *Cx, off bool, content func() Element) Element
	// productionOnly skips the Oracle. With or without builders, it does not model
	// the geometry a main tree keeps after a layout error.
	productionOnly bool
}

func triggerHosts() []triggerHost {
	anchorRef := NewRef()
	box := func(w, h float32, hidden bool, child Element) Element {
		return Div(child).Style(fixedBoxStyle(w, h, hidden))
	}
	pick := func(off bool, a, b float32) float32 {
		if off {
			return a
		}
		return b
	}
	return []triggerHost{
		{name: "visible", mounted: true, wrap: func(_ *Cx, _ bool, content func() Element) Element { return box(120, 60, false, content()) }},
		{name: "hidden", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element { return box(120, 60, off, content()) }},
		{name: "collapsed", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return OverflowRow(OverflowRowSpec{
				Items: []OverflowItemSpec{
					{Pinned: true, Child: Div().Style(NewStyle().Width(100).Height(20).Shrink(0).Build())},
					{Priority: 1, Child: Div(content()).Style(NewStyle().Width(120).Height(60).Shrink(0).Build())},
				},
				OverflowTrigger: Div().Style(NewStyle().Width(20).Height(20).Shrink(0).Build()),
			}).Style(NewStyle().Width(pick(off, 130, 240)).Height(60).Build())
		}},
		{name: "zero size fallback", mounted: false, wrap: func(_ *Cx, off bool, content func() Element) Element {
			side := pick(off, 0, 120)
			return box(side, side, false, ErrorBoundary(func(*Cx) Element {
				return Div(Canvas(func(*Painter) {
					if off {
						panic("r10 paint")
					}
				}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build())).Style(NewStyle().Width(side).Height(side).Build())
			}, func(error, func()) Element { return content() }))
		}},
		{name: "hidden row", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 2, ItemExtent: 60,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return box(120, 60, off && index == 0, content())
				},
			}).Style(NewStyle().Width(120).Height(60).Build())
		}},
		{name: "hidden inside row", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis: ScrollAxisVertical, ItemCount: 1, ItemExtent: 60,
				BuildItem: func(*VirtualScrollContext, int) Element { return Div(box(120, 60, off, content())) },
			}).Style(NewStyle().Width(120).Height(60).Build())
		}},
		{name: "hidden overlay", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return box(120, 60, off, content())
				}}),
			)
		}},
		{name: "hidden overlay host", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
				box(40, 20, off, Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return box(120, 60, false, content())
				}})),
			)
		}},
		{name: "hidden overlay anchor", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, off)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return box(120, 60, false, content())
				}}),
			)
		}},
		{name: "layout error", mounted: true, productionOnly: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			style := fixedBoxStyle(120, 60, false)
			if off {
				style = invalidGridStyle()
			}
			return Div(content()).Style(style)
		}},
		{name: "overlay layout error", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			style := fixedBoxStyle(120, 60, false)
			if off {
				style = invalidGridStyle()
			}
			return Column(
				Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return Div(content()).Style(style)
				}}),
			)
		}},
		{name: "unmounted overlay anchor", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			var anchor Element
			if !off {
				anchor = Div().Ref(anchorRef).Style(fixedBoxStyle(40, 20, false))
			}
			return Column(
				Div(anchor),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return box(120, 60, false, content())
				}}),
			)
		}},
	}
}

// triggerSource is one way a change reaches the reader. with declares whatever the
// source needs around use and hands it the matching read function.
type triggerSource struct {
	name string
	with func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element
	want func(val int) float32
}

type triggerPropsComp struct {
	build func(cx *Cx) Element
}

func (c *triggerPropsComp) Build(cx *Cx) Element { return c.build(cx) }

func triggerSources(val *State[int]) []triggerSource {
	envKey := NewEnvironmentKey(0)
	light, dark := LightTheme(), DarkTheme()
	parity := NewComputed(func(rc ReadContext) int { return val.Get(rc) % 2 })
	asWidth := func(val int) float32 { return float32(val) }
	isOdd := func(val int) bool { return val/10%2 == 1 }
	return []triggerSource{
		{"state", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return use(cx, func(cx *Cx) float32 { return float32(val.Get(cx)) })
		}, asWidth},
		{"computed unchanged", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return use(cx, func(cx *Cx) float32 { return float32(20 + parity.Get(cx)) })
		}, func(int) float32 { return 20 }},
		{"props", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return MountWith(val.Get(cx), func(_ *InitContext, props ReadSource[int]) *triggerPropsComp {
				return &triggerPropsComp{func(cx *Cx) Element {
					return use(cx, func(cx *Cx) float32 { return float32(props.Get(cx)) })
				}}
			})
		}, asWidth},
		{"env", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return WithEnvironment(envKey, val.Get(cx), use(cx, func(cx *Cx) float32 { return float32(ReadEnvironment(cx, envKey)) }))
		}, asWidth},
		{"theme", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			th := light
			if isOdd(val.Get(cx)) {
				th = dark
			}
			return WithTheme(th, use(cx, func(cx *Cx) float32 {
				if cx.Theme().Background == dark.Background {
					return 40
				}
				return 20
			}))
		}, func(val int) float32 {
			if isOdd(val) {
				return 40
			}
			return 20
		}},
	}
}

type triggerStructure struct {
	name string
	make func(consume func() Element) Element
}

// triggerStructures nests the consuming builder inside each topology that owns a
// reconcile or layout scope of its own.
func triggerStructures() []triggerStructure {
	anchorRef := NewRef()
	return []triggerStructure{
		{"single", func(consume func() Element) Element { return consume() }},
		{"nested", func(consume func() Element) Element {
			return plainLB(func(*Cx) Element { return Column(consume()) })
		}},
		{"virtual scroll", func(consume func() Element) Element {
			return plainLB(func(*Cx) Element {
				return lbTestRows(2, func(index int) Element {
					if index == 0 {
						return consume()
					}
					return lbTestFunc("row", func(*Cx) float32 { return 15 })
				})
			})
		}},
		{"failed boundary", func(consume func() Element) Element {
			return plainLB(func(*Cx) Element {
				return ErrorBoundary(func(*Cx) Element { panic("r10 body") }, func(error, func()) Element { return consume() })
			})
		}},
		{"clean siblings", func(consume func() Element) Element {
			return plainLB(func(*Cx) Element {
				return Column(
					Func(func(*Cx) Element {
						return lbTestRows(2, func(index int) Element {
							if index == 0 {
								return lbTestRows(1, func(int) Element { return plainLB(func(*Cx) Element { return lbTestBox("deep-row", 12) }) })
							}
							return lbTestBox("clean-row", 14)
						})
					}),
					Div(consume()).Ref(anchorRef),
					Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
						return plainLB(func(*Cx) Element { return lbTestBox("clean-overlay", 16) })
					}}),
					ErrorBoundary(func(*Cx) Element { return plainLB(func(*Cx) Element { return lbTestBox("clean-boundary", 18) }) },
						func(error, func()) Element { return lbTestBox("unused", 1) }),
				)
			})
		}},
	}
}

// TestLayoutBuilderTriggerMatrix changes every kind of input while a builder is
// visible and while it cannot run Path 1. Every frame must match the Oracle and
// settle completely, and the builder must show the latest value once it returns.
func TestLayoutBuilderTriggerMatrix(t *testing.T) {
	readers := []string{"builder", "content", "provider inside"}
	for hostIdx := range triggerHosts() {
		for srcIdx := range triggerSources(NewState(0)) {
			for structIdx := range triggerStructures() {
				for _, reader := range readers {
					off, val := NewState(false), NewState(20)
					host, src, structure := triggerHosts()[hostIdx], triggerSources(val)[srcIdx], triggerStructures()[structIdx]
					t.Run(host.name+"/"+src.name+"/"+structure.name+"/"+reader, func(t *testing.T) {
						root := Func(func(cx *Cx) Element {
							place := func(cx *Cx, consume func() Element) Element {
								return host.wrap(cx, off.Get(cx), func() Element { return structure.make(consume) })
							}
							var content Element
							switch reader {
							case "builder":
								content = src.with(cx, func(cx *Cx, read func(cx *Cx) float32) Element {
									return place(cx, func() Element {
										return plainLB(func(cx *Cx) Element { return lbTestBox("leaf", read(cx)) })
									})
								})
							case "content":
								content = src.with(cx, func(cx *Cx, read func(cx *Cx) float32) Element {
									return place(cx, func() Element {
										return plainLB(func(*Cx) Element { return lbTestFunc("leaf", read) })
									})
								})
							default:
								content = place(cx, func() Element {
									return plainLB(func(*Cx) Element {
										return Func(func(cx *Cx) Element {
											return src.with(cx, func(cx *Cx, read func(cx *Cx) float32) Element { return lbTestFunc("leaf", read) })
										})
									})
								})
							}
							return Column(content).Style(NewStyle().Width(260).Height(200).Build())
						})
						hc := newLBHeadless(t, root, 260, 200, !host.productionOnly)
						requireSettled(t, hc, "mount")
						set := func(label string, next int) {
							t.Helper()
							runSettled(t, hc, label, func() { val.Set(next) })
						}
						requireLeaf := func(label string) {
							t.Helper()
							want := src.want(val.Peek())
							if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != want {
								t.Fatalf("%s: leaf = %+v, err=%v, want width %v", label, info.Bounds, err, want)
							}
						}
						if host.mounted {
							requireLeaf("mount")
							set("change before off", 30)
							requireLeaf("change before off")
						}
						runSettled(t, hc, "off", func() { off.Set(true) })
						set("first change while off", 40)
						set("second change while off", 50)
						runSettled(t, hc, "on", func() { off.Set(false) })
						requireLeaf("on")
						set("change after on", 60)
						requireLeaf("change after on")
					})
				}
			}
		}
	}
}

// A builder whose build function goes away unmounts its content in the same frame, also
// while it is hidden and has nothing else to do.
func TestLayoutBuilderWithoutBuildFunctionUnmountsContent(t *testing.T) {
	hosts := map[string]func(content func() Element) Element{
		"main":        func(content func() Element) Element { return content() },
		"virtual row": func(content func() Element) Element { return lbTestRows(1, func(int) Element { return content() }) },
	}
	for hostName, host := range hosts {
		for _, hidden := range []bool{false, true} {
			for mode, verify := range verifyModes {
				t.Run(fmt.Sprintf("%s/hidden %v/%s", hostName, hidden, mode), func(t *testing.T) {
					gone, unmounts := NewState(false), 0
					hc := newLBHeadless(t, host(func() Element {
						return Func(func(cx *Cx) Element {
							build := func(*Cx, BoxConstraints) Element {
								return Mount(func(*InitContext) *mountHookComp {
									return &mountHookComp{onUnmount: func() { unmounts++ }}
								})
							}
							if gone.Get(cx) {
								build = nil
							}
							return Div(LayoutBuilder(build).ID("lb").Style(fixedBoxStyle(50, 10, gone.Get(cx) && hidden)))
						})
					}), 200, 100, verify)
					hc.Run(func(any) { gone.Set(true) })
					requireSettled(t, hc, "without a build function")
					if lb := findNodeByID(hc.win.pipeline.tree.rootNode(), "lb"); len(lb.children) != 0 || unmounts != 1 {
						t.Fatalf("children = %d, unmounts = %d, want 0 and 1", len(lb.children), unmounts)
					}
				})
			}
		}
	}
}

// A hidden builder at the root of the window has nothing above it that reports its work.
// Losing the build function must still unmount its content, also if only paint changes
// along with it.
func TestHiddenLayoutBuilderAtWindowRootUnmountsContent(t *testing.T) {
	for mode, verify := range verifyModes {
		t.Run(mode, func(t *testing.T) {
			unmounts := 0
			build := func(*Cx, BoxConstraints) Element {
				return Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{onUnmount: func() { unmounts++ }}
				})
			}
			root := func(build func(*Cx, BoxConstraints) Element, hidden bool, background Color) Element {
				return LayoutBuilder(build).
					Style(NewStyle().Width(50).Height(10).Hidden(hidden).Background(background).Build())
			}
			hc := newLBHeadless(t, root(build, false, RGB(0x222222)), 200, 100, verify, withNoAutoVerifyAssert())
			replace := func(label string, next Element) {
				pipe := hc.win.pipeline
				pipe.rootEl = next
				pipe.tree.rootSub.state = computedDirty
				hc.Frame()
				requireSettled(t, hc, label)
			}
			replace("hide", root(build, true, RGB(0x222222)))
			replace("without a build function", root(nil, true, RGB(0x5588cc)))
			if unmounts != 1 {
				t.Fatalf("unmounts = %d, want 1", unmounts)
			}
		})
	}
}
