package core

import (
	"testing"
)

// r10RequireSettled asserts that the last frame verified cleanly and left no
// work behind that would keep waking an idle window.
func r10RequireSettled(t *testing.T, hc *headlessCore, label string) {
	t.Helper()
	p := hc.win.pipeline
	if err := p.lastVerifyErr; err != nil {
		t.Fatalf("%s: oracle mismatch: %v", label, err)
	}
	if p.hasUnsettledFrameWork() {
		t.Fatalf("%s: frame left unsettled work: root.dirty=%#x", label, p.tree.rootNode().dirty&framePhaseDirtyMask)
	}
}

func r10RunSettled(t *testing.T, hc *headlessCore, label string, act func()) {
	t.Helper()
	hc.Run(func(any) { act() })
	r10RequireSettled(t, hc, label)
	hc.Frame()
	r10RequireSettled(t, hc, label+" (idle)")
}

// r10Modes runs a case with and without the Oracle, so a settling bug shows up as
// production work and not only as a verification mismatch.
var r10Modes = map[string]bool{"oracle": true, "production": false}

func r10BoxStyle(w, h float32, hidden bool) Style {
	return NewStyle().Width(w).Height(h).Hidden(hidden).Build()
}

// A LayoutBuilder whose post-layout trigger is absorbed without running any Path
// must still release the ancestor subDirtyPostLayout bits.
func TestLayoutBuilderPostLayoutDirtySettlesWithoutPath(t *testing.T) {
	for mode, verify := range r10Modes {
		t.Run("hidden builder absorbs direct state change/"+mode, func(t *testing.T) {
			hidden, val := NewState(false), NewState(1)
			root := Func(func(cx *Cx) Element {
				return Column(
					LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						return r9Box("leaf", float32(10*val.Get(cx)))
					}).ID("lb").Style(r10BoxStyle(80, 20, hidden.Get(cx))),
				).Style(NewStyle().Width(200).Height(100).Build())
			})
			hc := newLBHeadless(t, root, 200, 100, verify)
			r10RequireSettled(t, hc, "mount")
			r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })
			r10RunSettled(t, hc, "state change while hidden", func() { val.Set(3) })
			r10RunSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("shown leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}

	for mode, verify := range r10Modes {
		t.Run("visible builder resolves computed check to clean/"+mode, func(t *testing.T) {
			raw, builds := NewState(1), 0
			parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
			root := Column(
				LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					if !IsVerifyReadOnly(cx) {
						builds++
					}
					return r9Box("leaf", float32(10+parity.Get(cx)))
				}).Style(NewStyle().Width(80).Height(20).Build()),
			).Style(NewStyle().Width(200).Height(100).Build())
			hc := newLBHeadless(t, root, 200, 100, verify)
			r10RequireSettled(t, hc, "mount")
			r10RunSettled(t, hc, "same parity", func() { raw.Set(3) })
			if builds != 1 {
				t.Fatalf("unchanged Computed rebuilt the builder: builds=%d", builds)
			}
			r10RunSettled(t, hc, "flipped parity", func() { raw.Set(4) })
			if builds != 2 {
				t.Fatalf("changed Computed builds = %d, want 2", builds)
			}
		})
	}
}

// r10HiddenOverlay returns a tree whose Overlay content root can be hidden, so
// the Overlay scope has no visual root and its builders defer every Path.
func r10HiddenOverlay(hidden *State[bool], wrap func(cx *Cx, ov Element) Element, body func(cx *Cx) Element) Element {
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
					).Style(r10BoxStyle(100, 40, hidden.Get(cx)))
				},
			})),
		).Style(NewStyle().Width(240).Height(160).Build())
	})
}

func r10NoWrap(_ *Cx, ov Element) Element { return ov }

func TestLayoutBuilderHiddenOverlayAbsorbsPostLayoutTrigger(t *testing.T) {
	for mode, verify := range r10Modes {
		t.Run("hidden overlay content/"+mode, func(t *testing.T) {
			hidden, val := NewState(false), NewState(1)
			root := r10HiddenOverlay(hidden, r10NoWrap, func(cx *Cx) Element {
				return r9Box("leaf", float32(10*val.Get(cx)))
			})
			hc := newLBHeadless(t, root, 240, 160, verify)
			r10RequireSettled(t, hc, "mount")
			r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })
			r10RunSettled(t, hc, "state change while hidden", func() { val.Set(3) })
			r10RunSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != 30 {
				t.Fatalf("shown leaf = %+v, err=%v, want width 30", info.Bounds, err)
			}
		})
	}
}

type r10WidthComp struct {
	width func(cx *Cx) float32
}

func (c *r10WidthComp) Build(cx *Cx) Element { return r9Box("width-leaf", c.width(cx)) }

// r10TwicePerFrame returns a Row where the trailing builder runs Path 1 twice in
// one frame: once for its own state, once after the leading builder resizes.
func r10TwicePerFrame(lead, own *State[float32], builds *int, body func(c BoxConstraints) Element) Element {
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
			return MountWith(c.MaxWidth, func(_ *InitContext, props ReadSource[float32]) *r10WidthComp {
				return &r10WidthComp{width: func(cx *Cx) float32 { return props.Get(cx) }}
			})
		},
		"env": func(c BoxConstraints) Element {
			return WithEnvironment(envKey, c.MaxWidth, Mount(func(*InitContext) *r10WidthComp {
				return &r10WidthComp{width: func(cx *Cx) float32 { return ReadEnvironment(cx, envKey) }}
			}))
		},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			lead, own, builds := NewState(float32(20)), NewState(float32(0)), 0
			hc := newLBHeadless(t, r10TwicePerFrame(lead, own, &builds, body), 300, 40, true)
			r10RequireSettled(t, hc, "mount")
			before := builds
			r10RunSettled(t, hc, "two builds in one frame", func() { lead.Set(80); own.Set(1) })
			if got := builds - before; got != 2 {
				t.Fatalf("trailing builder ran %d times, want 2", got)
			}
			if info, err := hc.Inspect("width-leaf"); err != nil || info.Bounds.Width != 220 {
				t.Fatalf("width-leaf = %+v, err=%v, want width 220", info.Bounds, err)
			}
		})
	}
}

// r10ProviderCase changes one provider around ov; readers see want once on is set.
type r10ProviderCase struct {
	name string
	wrap func(on bool, ov Element) Element
	read func(cx *Cx) float32
	want float32
}

func r10ProviderCases() []r10ProviderCase {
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
	return []r10ProviderCase{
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
	for _, tc := range r10ProviderCases() {
		t.Run(tc.name, func(t *testing.T) {
			hidden, on := NewState(false), NewState(false)
			root := r10HiddenOverlay(hidden,
				func(cx *Cx, ov Element) Element { return tc.wrap(on.Get(cx), ov) },
				func(*Cx) Element { return r9Func("leaf", tc.read) })
			hc := newLBHeadless(t, root, 240, 160, true)
			r10RequireSettled(t, hc, "mount")
			r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })
			r10RunSettled(t, hc, "provider change while hidden", func() { on.Set(true) })
			if findNodeByID(hc.win.pipeline.tree.rootNode(), "ov-lb").layoutBuilderCold().subReconcileDirty {
				t.Fatal("hidden builder kept Path 2 pending")
			}
			r10RunSettled(t, hc, "show", func() { hidden.Set(false) })
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != tc.want {
				t.Fatalf("shown leaf = %+v, err=%v, want width %v", info.Bounds, err, tc.want)
			}
		})
	}
}

// Path 2 under a layout error can request another layout round. The error belongs to
// the frame, so it is still reported once.
func TestLayoutBuilderLayoutErrorReportedOncePerFrame(t *testing.T) {
	bad, width, builds := NewState(false), NewState[float32](20), 0
	root := Func(func(cx *Cx) Element {
		style := r10BoxStyle(200, 100, false)
		if bad.Get(cx) {
			style = r10BadGridStyle()
		}
		return Div(r9LB(&builds, func(*Cx) Element {
			return Func(func(cx *Cx) Element {
				own := width.Get(cx)
				return r10LB(func(*Cx) Element { return r9Box("leaf", own) })
			})
		})).Style(style)
	})
	hc := newLBHeadless(t, root, 240, 160, false)
	if errs := hc.Errors(); len(errs) != 0 {
		t.Fatalf("mount: errors = %v", errs)
	}
	hc.Run(func(any) { bad.Set(true); width.Set(30) })
	if errs := hc.Errors(); len(errs) != 1 {
		t.Fatalf("error and content change: errors = %v, want the layout error once", errs)
	}
}

// r10ScopeLimitRoot returns content whose 16th wave runs Path 2 for the builder
// "capped" on the frame that sets epoch. That Path 2 calls wrap with on=true around
// the inner builder "deep", and the scope limit then stops the frame.
func r10ScopeLimitRoot(epoch *State[int], wrap func(on bool, deep Element) Element, leaf func() Element) Element {
	switchKey := NewEnvironmentKey(false)
	slotStyle := NewStyle().MinWidth(20).Height(20).Shrink(0).Build()
	fixed := NewStyle().Width(80).Height(20).Build()
	capped := func() Element {
		return LayoutBuilder(func(*Cx, BoxConstraints) Element {
			return Func(func(cx *Cx) Element {
				return wrap(ReadEnvironment(cx, switchKey), LayoutBuilder(func(*Cx, BoxConstraints) Element { return leaf() }).ID("deep").Style(fixed))
			})
		}).ID("capped").Style(fixed)
	}
	return Row(
		Div(LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
			if epoch.Get(cx) == 0 {
				return Div()
			}
			return makeWaveChain(2, 7, 30)
		}).Style(NewStyle().Height(20).Shrink(0).Build())).Style(slotStyle),
		LayoutBuilder(func(_ *Cx, outer BoxConstraints) Element {
			chainSlot := Div().Style(slotStyle)
			if outer.MaxWidth < 375 {
				chainSlot = Div(makeWaveChain(2, 7, 30)).Style(slotStyle)
			}
			return Row(
				chainSlot,
				LayoutBuilder(func(_ *Cx, inner BoxConstraints) Element {
					return LayoutBuilder(func(*Cx, BoxConstraints) Element {
						return WithEnvironment(switchKey, inner.MaxWidth < 335, capped())
					}).Style(fixed)
				}).Style(NewStyle().Flex1().Height(20).Build()),
			).Style(NewStyle().Width(360).Height(20).Build())
		}).Style(NewStyle().Flex1().Height(20).Build()),
	).Style(NewStyle().Width(400).Height(40).Build())
}

// r10RequireScopeLimitDeferral checks that the frame hit the limit and left Path 2
// pending on "deep", which is the state these cases exist for.
func r10RequireScopeLimitDeferral(t *testing.T, hc *headlessCore) {
	t.Helper()
	if got := countMatchingErrors(t, hc.Errors(), errLayoutBuilderIterationLimit); got != 1 {
		t.Fatalf("iteration-limit errors = %d, want 1 (errs=%v)", got, hc.Errors())
	}
	if !findNodeByID(hc.win.pipeline.tree.rootNode(), "deep").layoutBuilderCold().subReconcileDirty {
		t.Fatal("the scope limit left no Path 2 pending")
	}
}

// The scope limit can stop a frame right after Path 2 changed a provider above a
// deeper builder. That builder keeps its Path 2 pending, and the reference tree must
// derive the same pending work from its own provider subscriptions.
func TestLayoutBuilderScopeLimitDefersPath2UnderChangedProvider(t *testing.T) {
	for _, tc := range r10ProviderCases() {
		t.Run(tc.name, func(t *testing.T) {
			epoch := NewState(0)
			root := r10ScopeLimitRoot(epoch, tc.wrap, func() Element {
				readers := []Element{r9Func("leaf", tc.read)}
				for range inlineSubCap {
					readers = append(readers, r9Func("", tc.read))
				}
				return Column(readers...)
			})
			hc := newLBHeadless(t, root, 400, 40, true)
			r10RequireSettled(t, hc, "mount")
			hc.Run(func(any) { epoch.Set(1) })
			if err := hc.win.pipeline.lastVerifyErr; err != nil {
				t.Fatalf("scope-limit frame: oracle mismatch: %v", err)
			}
			r10RequireScopeLimitDeferral(t, hc)
			hc.Frame()
			r10RequireSettled(t, hc, "frame after the limit")
			if info, err := hc.Inspect("leaf"); err != nil || info.Bounds.Width != tc.want {
				t.Fatalf("leaf = %+v, err=%v, want width %v", info.Bounds, err, tc.want)
			}
		})
	}
}

// Losing pending work below a deferred builder must fail on the frame that lost it,
// whether the descendant's own bit or the builder's claim on it went missing.
func TestOracleCatchesLostWorkBelowDeferredLayoutBuilder(t *testing.T) {
	cases := []struct {
		name, want string
		lose       func(deep, reader *RenderNode)
	}{
		{"descendant bit cleared", "dirty main=", func(_, reader *RenderNode) { reader.dirty &^= dirtyReconcile }},
		{"builder claim cleared", "its LayoutBuilder does not own", func(deep, _ *RenderNode) { deep.layoutBuilderCold().subReconcileDirty = false }},
	}
	tcProvider := r10ProviderCases()[0]
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			epoch := NewState(0)
			hc := newLBHeadless(t, r10ScopeLimitRoot(epoch, tcProvider.wrap, func() Element { return r9Func("leaf", tcProvider.read) }), 400, 40, true)
			pipe := hc.win.pipeline
			pipe.beforePublishStepHook = func(step int) {
				if step != 4 {
					return
				}
				r10RequireScopeLimitDeferral(t, hc)
				reader := findNodeByID(pipe.tree.rootNode(), "leaf").parentPtr
				if reader.dirty&dirtyReconcile == 0 {
					t.Fatal("the deferred reader has no pending bit to lose")
				}
				tc.lose(findNodeByID(pipe.tree.rootNode(), "deep"), reader)
			}
			hc.Run(func(any) { epoch.Set(1) })
			pipe.beforePublishStepHook = nil
			mustOracleMismatch(t, tc.name, pipe.lastVerifyErr, tc.want)
		})
	}
}

// Path 2 of an outer builder mounts, moves and unmounts an inner one, including in
// the same frame as the inner builder's own change.
func TestLayoutBuilderPath2RestructuresInnerBuilder(t *testing.T) {
	for mode, verify := range r10Modes {
		t.Run("mount move unmount/"+mode, func(t *testing.T) {
			hidden, slot, width, builds := NewState(false), NewState(0), NewState[float32](20), 0
			innerKey := NewGlobalKey()
			root := Func(func(cx *Cx) Element {
				return Column(Div(r9LB(&builds, func(*Cx) Element {
					return Func(func(cx *Cx) Element {
						at := func(want int) Element {
							if slot.Get(cx) != want {
								return nil
							}
							return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return r9Box("inner-leaf", width.Get(cx)) }).
								GlobalKey(innerKey).Style(NewStyle().Width(100).Height(20).Build())
						}
						return Column(Div(at(1)), Div(at(2)))
					})
				})).Style(r10BoxStyle(200, 100, hidden.Get(cx)))).Style(NewStyle().Width(240).Height(160).Build())
			})
			hc := newLBHeadless(t, root, 240, 160, verify)
			r10RequireSettled(t, hc, "mount")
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
			r10RunSettled(t, hc, "mount inner", func() { slot.Set(1) })
			want("mount inner", 20)
			r10RunSettled(t, hc, "move and change inner", func() { slot.Set(2); width.Set(30) })
			want("move and change inner", 30)
			r10RunSettled(t, hc, "unmount inner", func() { slot.Set(0) })
			want("unmount inner", 0)
			r10RunSettled(t, hc, "hide", func() { hidden.Set(true) })
			r10RunSettled(t, hc, "mount inner while hidden", func() { slot.Set(1); width.Set(40) })
			r10RunSettled(t, hc, "move inner while hidden", func() { slot.Set(2) })
			r10RunSettled(t, hc, "show", func() { hidden.Set(false) })
			want("show", 40)
			if builds != 2 {
				t.Fatalf("outer builder ran %d times, want 2 (mount and show)", builds)
			}
		})
	}
}

// The Oracle replays Path 2 on its own copy of retained content, so the callbacks
// left on the main tree must come from the main build.
func TestOracleRetainedLBKeepsMainExternalDropSpec(t *testing.T) {
	val, fromReplay := NewState(1), false
	builds := 0
	root := r9LB(&builds, func(*Cx) Element {
		return Func(func(cx *Cx) Element {
			_ = val.Get(cx)
			replay := IsVerifyReadOnly(cx)
			return r9Box("drop", 20).(*DivElement).OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
				fromReplay = replay
				return true
			})
		})
	})
	hc := newLBHeadless(t, root, 240, 160, true)
	r10RequireSettled(t, hc, "mount")
	r10RunSettled(t, hc, "Path 2 rebuild", func() { val.Set(2) })
	findNodeByID(hc.win.pipeline.tree.rootNode(), "drop").cold.interact.extDnd.onDrop(nil, ExternalDropEvent{})
	if fromReplay {
		t.Fatal("the reference tree replaced the main tree's drop handler")
	}
}
