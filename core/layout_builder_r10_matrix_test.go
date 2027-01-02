package core

import "testing"

// r10Host places content where its builders lose Path 1, or keep it for the
// "visible" case. off switches the host into that state.
type r10Host struct {
	name string
	// mounted reports whether content exists before off is first set.
	mounted bool
	wrap    func(cx *Cx, off bool, content func() Element) Element
	// productionOnly skips the Oracle. With or without builders, it does not model
	// the geometry a main tree keeps after a layout error.
	productionOnly bool
}

func r10Hosts() []r10Host {
	anchorRef := NewRef()
	box := func(w, h float32, hidden bool, child Element) Element {
		return Div(child).Style(r10BoxStyle(w, h, hidden))
	}
	pick := func(off bool, a, b float32) float32 {
		if off {
			return a
		}
		return b
	}
	return []r10Host{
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
				Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, off)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return box(120, 60, false, content())
				}}),
			)
		}},
		{name: "layout error", mounted: true, productionOnly: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			style := r10BoxStyle(120, 60, false)
			if off {
				style = r10BadGridStyle()
			}
			return Div(content()).Style(style)
		}},
		{name: "overlay layout error", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			style := r10BoxStyle(120, 60, false)
			if off {
				style = r10BadGridStyle()
			}
			return Column(
				Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, false)),
				Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
					return Div(content()).Style(style)
				}}),
			)
		}},
		{name: "unmounted overlay anchor", mounted: true, wrap: func(_ *Cx, off bool, content func() Element) Element {
			var anchor Element
			if !off {
				anchor = Div().Ref(anchorRef).Style(r10BoxStyle(40, 20, false))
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

// r10Source is one way a change reaches the reader. with declares whatever the
// source needs around use and hands it the matching read function.
type r10Source struct {
	name string
	with func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element
	want func(val int) float32
}

type r10PropsComp struct {
	build func(cx *Cx) Element
}

func (c *r10PropsComp) Build(cx *Cx) Element { return c.build(cx) }

func r10Sources(val *State[int]) []r10Source {
	envKey := NewEnvironmentKey(0)
	light, dark := LightTheme(), DarkTheme()
	parity := NewComputed(func(rc ReadContext) int { return val.Get(rc) % 2 })
	asWidth := func(val int) float32 { return float32(val) }
	isOdd := func(val int) bool { return val/10%2 == 1 }
	return []r10Source{
		{"state", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return use(cx, func(cx *Cx) float32 { return float32(val.Get(cx)) })
		}, asWidth},
		{"computed unchanged", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return use(cx, func(cx *Cx) float32 { return float32(20 + parity.Get(cx)) })
		}, func(int) float32 { return 20 }},
		{"props", func(cx *Cx, use func(cx *Cx, read func(cx *Cx) float32) Element) Element {
			return MountWith(val.Get(cx), func(_ *InitContext, props ReadSource[int]) *r10PropsComp {
				return &r10PropsComp{func(cx *Cx) Element {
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

func r10LB(body func(cx *Cx) Element) Element {
	return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element { return body(cx) }).
		Style(NewStyle().Width(100).Height(20).Build())
}

func r10VS(items int, build func(index int) Element) Element {
	return VirtualScroll(VirtualScrollSpec{
		Axis: ScrollAxisVertical, ItemCount: items, ItemExtent: 20,
		BuildItem: func(_ *VirtualScrollContext, index int) Element { return build(index) },
	}).Style(NewStyle().Width(100).Height(40).Build())
}

type r10Structure struct {
	name string
	make func(consume func() Element) Element
}

// r10Structures nests the consuming builder inside each topology that owns a
// reconcile or layout scope of its own.
func r10Structures() []r10Structure {
	anchorRef := NewRef()
	return []r10Structure{
		{"single", func(consume func() Element) Element { return consume() }},
		{"nested", func(consume func() Element) Element {
			return r10LB(func(*Cx) Element { return Column(consume()) })
		}},
		{"virtual scroll", func(consume func() Element) Element {
			return r10LB(func(*Cx) Element {
				return r10VS(2, func(index int) Element {
					if index == 0 {
						return consume()
					}
					return r9Func("row", func(*Cx) float32 { return 15 })
				})
			})
		}},
		{"failed boundary", func(consume func() Element) Element {
			return r10LB(func(*Cx) Element {
				return ErrorBoundary(func(*Cx) Element { panic("r10 body") }, func(error, func()) Element { return consume() })
			})
		}},
		{"clean siblings", func(consume func() Element) Element {
			return r10LB(func(*Cx) Element {
				return Column(
					Func(func(*Cx) Element {
						return r10VS(2, func(index int) Element {
							if index == 0 {
								return r10VS(1, func(int) Element { return r10LB(func(*Cx) Element { return r9Box("deep-row", 12) }) })
							}
							return r9Box("clean-row", 14)
						})
					}),
					Div(consume()).Ref(anchorRef),
					Overlay(OverlaySpec{AnchorRef: anchorRef, Placement: OverlayBelow, Content: func(*Cx) Element {
						return r10LB(func(*Cx) Element { return r9Box("clean-overlay", 16) })
					}}),
					ErrorBoundary(func(*Cx) Element { return r10LB(func(*Cx) Element { return r9Box("clean-boundary", 18) }) },
						func(error, func()) Element { return r9Box("unused", 1) }),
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
	for hostIdx := range r10Hosts() {
		for srcIdx := range r10Sources(NewState(0)) {
			for structIdx := range r10Structures() {
				for _, reader := range readers {
					off, val := NewState(false), NewState(20)
					host, src, structure := r10Hosts()[hostIdx], r10Sources(val)[srcIdx], r10Structures()[structIdx]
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
										return r10LB(func(cx *Cx) Element { return r9Box("leaf", read(cx)) })
									})
								})
							case "content":
								content = src.with(cx, func(cx *Cx, read func(cx *Cx) float32) Element {
									return place(cx, func() Element {
										return r10LB(func(*Cx) Element { return r9Func("leaf", read) })
									})
								})
							default:
								content = place(cx, func() Element {
									return r10LB(func(*Cx) Element {
										return Func(func(cx *Cx) Element {
											return src.with(cx, func(cx *Cx, read func(cx *Cx) float32) Element { return r9Func("leaf", read) })
										})
									})
								})
							}
							return Column(content).Style(NewStyle().Width(260).Height(200).Build())
						})
						hc := newLBHeadless(t, root, 260, 200, !host.productionOnly)
						r10RequireSettled(t, hc, "mount")
						set := func(label string, next int) {
							t.Helper()
							r10RunSettled(t, hc, label, func() { val.Set(next) })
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
						r10RunSettled(t, hc, "off", func() { off.Set(true) })
						set("first change while off", 40)
						set("second change while off", 50)
						r10RunSettled(t, hc, "on", func() { off.Set(false) })
						requireLeaf("on")
						set("change after on", 60)
						requireLeaf("change after on")
					})
				}
			}
		}
	}
}

// r10BadGridStyle fails layout validation, so the scope it roots is never laid out.
func r10BadGridStyle() Style {
	return NewStyle().Width(120).Height(60).Grid().GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(5))).Build()
}
