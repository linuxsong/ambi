//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func findAnyVirtualScrollNode(t *treeStore) *RenderNode {
	if t == nil {
		return nil
	}
	if n := findFirstVirtualScrollNode(t.rootNode()); n != nil {
		return n
	}
	for _, id := range t.overlays {
		if n := findFirstVirtualScrollNode(t.arena.resolve(id)); n != nil {
			return n
		}
	}
	return nil
}

func TestVirtualScroll30kSubRowZeroAllocs(t *testing.T) {
	const rowCount = 30000

	assertSubRowZeroAllocs := func(t *testing.T, name string, hc *headlessCore, wheelX, wheelY float32, builds *int, extents *int) {
		t.Helper()
		vsNode := findAnyVirtualScrollNode(hc.liveTree())
		if vsNode == nil || vsNode.scrollCold() == nil || vsNode.virtualCold() == nil {
			t.Fatalf("%s: VirtualScroll node missing", name)
		}
		sc := vsNode.scrollCold()
		vc := vsNode.virtualCold()
		// Prime off exact row boundary and warm double-buffered scenes.
		hc.SendWheel(corebridge.WheelInput{PositionX: wheelX, PositionY: wheelY, DeltaY: 6})
		hc.Frame()
		for range 3 {
			hc.SendWheel(corebridge.WheelInput{PositionX: wheelX, PositionY: wheelY, DeltaY: 4})
			hc.Frame()
			hc.SendWheel(corebridge.WheelInput{PositionX: wheelX, PositionY: wheelY, DeltaY: -4})
			hc.Frame()
		}

		before := hc.Counters()
		buildsBefore := *builds
		extentsBefore := 0
		if extents != nil {
			extentsBefore = *extents
		}
		minY := sc.offset.Y
		maxY := sc.offset.Y
		var step float32 = 4
		allocs := testing.AllocsPerRun(50, func() {
			hc.SendWheel(corebridge.WheelInput{PositionX: wheelX, PositionY: wheelY, DeltaY: step})
			hc.Frame()
			if y := sc.offset.Y; y < minY {
				minY = y
			} else if y > maxY {
				maxY = y
			}
			step = -step
		})
		after := hc.Counters()
		if maxY <= minY {
			t.Fatalf("%s did not observe live sub-row scroll movement: minY=%v maxY=%v", name, minY, maxY)
		}
		if after.Paints <= before.Paints {
			t.Fatalf("%s did not repaint on sub-row scroll: paints %d -> %d", name, before.Paints, after.Paints)
		}
		if len(vc.mountedRows) == 0 {
			t.Fatalf("%s has no mounted rows during steady sub-row scroll", name)
		}
		if after.Renders != before.Renders {
			t.Fatalf("%s triggered Renders: %d -> %d", name, before.Renders, after.Renders)
		}
		if after.Layouts != before.Layouts {
			t.Fatalf("%s triggered Layouts: %d -> %d", name, before.Layouts, after.Layouts)
		}
		if *builds != buildsBefore {
			t.Fatalf("%s triggered BuildItem: %d -> %d", name, buildsBefore, *builds)
		}
		if extents != nil && *extents != extentsBefore {
			t.Fatalf("%s triggered ItemExtentAt: %d -> %d", name, extentsBefore, *extents)
		}
		if allocs != 0 {
			t.Fatalf("%s allocs/op = %v, want 0", name, allocs)
		}
	}

	t.Run("main_fixed_30k", func(t *testing.T) {
		builds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  rowCount,
				ItemExtent: 40,
				Overscan:   2,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					builds++
					return Div()
				},
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		assertSubRowZeroAllocs(t, "main fixed 30k", hc, 100, 100, &builds, nil)
	})

	t.Run("main_variable_30k", func(t *testing.T) {
		builds := 0
		extents := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:        ScrollAxisVertical,
				ItemCount:   rowCount,
				DataVersion: 1,
				Overscan:    2,
				ItemExtentAt: func(index int) float32 {
					extents++
					return float32(36 + (index%3)*8)
				},
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					builds++
					return Div()
				},
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		assertSubRowZeroAllocs(t, "main variable 30k", hc, 100, 100, &builds, &extents)
	})

	t.Run("single_overlay_fixed_30k", func(t *testing.T) {
		builds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(NewStyle().Width(100).Height(40).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 20},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  rowCount,
							ItemExtent: 40,
							Overscan:   2,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								builds++
								return Div()
							},
						}).Style(NewStyle().Width(200).Height(200).Build())
					},
				}),
			),
			Width:                320,
			Height:               280,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		assertSubRowZeroAllocs(t, "single overlay fixed 30k", hc, 100, 100, &builds, nil)
	})

	t.Run("single_overlay_variable_30k", func(t *testing.T) {
		builds := 0
		extents := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(NewStyle().Width(100).Height(40).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 20},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:        ScrollAxisVertical,
							ItemCount:   rowCount,
							DataVersion: 1,
							Overscan:    2,
							ItemExtentAt: func(index int) float32 {
								extents++
								return float32(36 + (index%3)*8)
							},
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								builds++
								return Div()
							},
						}).Style(NewStyle().Width(200).Height(200).Build())
					},
				}),
			),
			Width:                320,
			Height:               280,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		assertSubRowZeroAllocs(t, "single overlay variable 30k", hc, 100, 100, &builds, &extents)
	})

	t.Run("main_scrollbar_drag_subrow_zero_allocs", func(t *testing.T) {
		builds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  5,
				ItemExtent: 200,
				Overscan:   1,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					builds++
					return Div()
				},
			}).Style(NewStyle().Width(100).Height(200).ScrollbarVisibilityY(ScrollbarVisibilityVisible).Build()),
			Width:                150,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)

		vsNode := findAnyVirtualScrollNode(hc.liveTree())
		if vsNode == nil || vsNode.scrollCold() == nil || vsNode.virtualCold() == nil {
			t.Fatal("scrollbar drag VirtualScroll node missing")
		}
		sc := vsNode.scrollCold()
		vc := vsNode.virtualCold()

		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
		for range 3 {
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 16))
			hc.Frame()
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 22))
			hc.Frame()
		}
		before := hc.Counters()
		buildsBefore := builds
		minY := sc.offset.Y
		maxY := sc.offset.Y
		toggle := false
		allocs := testing.AllocsPerRun(50, func() {
			toggle = !toggle
			y := float32(16)
			if toggle {
				y = 22
			}
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, y))
			hc.Frame()
			if off := sc.offset.Y; off < minY {
				minY = off
			} else if off > maxY {
				maxY = off
			}
		})
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 16))
		hc.Frame()
		after := hc.Counters()
		if maxY <= minY {
			t.Fatalf("sub-row scrollbar drag did not observe live scroll movement: minY=%v maxY=%v", minY, maxY)
		}
		if after.Paints <= before.Paints {
			t.Fatalf("sub-row scrollbar drag did not repaint: paints %d -> %d", before.Paints, after.Paints)
		}
		if len(vc.mountedRows) == 0 {
			t.Fatal("sub-row scrollbar drag has no mounted rows")
		}
		if after.Renders != before.Renders || after.Layouts != before.Layouts || builds != buildsBefore {
			t.Fatalf("sub-row scrollbar drag triggered rebuild: renders %d->%d layouts %d->%d builds %d->%d",
				before.Renders, after.Renders, before.Layouts, after.Layouts, buildsBefore, builds)
		}
		if allocs != 0 {
			t.Fatalf("sub-row VirtualScroll scrollbar drag allocs/op = %v, want 0", allocs)
		}
	})
}

func TestVirtualScroll30kSteadyScrollBounded(t *testing.T) {
	const rowCount = 30000
	runBounded := func(t *testing.T, name string, spec VirtualScrollSpec) {
		t.Helper()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 VirtualScroll(spec).ID("vs").Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if vsNode == nil {
			t.Fatalf("%s: VirtualScroll node missing", name)
		}
		vc := vsNode.virtualCold()
		maxMounted := 0
		maxLive := 0
		for range 100 {
			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: 55})
			hc.Frame()
			if len(vc.mountedRows) > maxMounted {
				maxMounted = len(vc.mountedRows)
			}
			live := countLiveNodes(hc.liveTree().rootNode())
			if live > maxLive {
				maxLive = live
			}
			if len(vc.freeRowSubs) > maxVirtualRowSubPool {
				t.Fatalf("%s: freeRowSubs=%d exceeded cap %d", name, len(vc.freeRowSubs), maxVirtualRowSubPool)
			}
		}
		if maxMounted > 16 {
			t.Fatalf("%s: maxMounted=%d, want <= 16", name, maxMounted)
		}
		if maxLive > 40 {
			t.Fatalf("%s: maxLive=%d, want <= 40", name, maxLive)
		}
	}

	runBounded(t, "fixed_30k", VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  rowCount,
		ItemExtent: 40,
		Overscan:   2,
		BuildItem: func(_ *VirtualScrollContext, _ int) Element {
			return Div()
		},
	})
	runBounded(t, "variable_30k", VirtualScrollSpec{
		Axis:        ScrollAxisVertical,
		ItemCount:   rowCount,
		DataVersion: 1,
		Overscan:    2,
		ItemExtentAt: func(index int) float32 {
			return float32(32 + (index%4)*8)
		},
		BuildItem: func(_ *VirtualScrollContext, _ int) Element {
			return Div()
		},
	})
}

func countLiveNodes(n *RenderNode) int {
	if n == nil || n.flags&flagDead != 0 {
		return 0
	}
	total := 1
	for _, ch := range n.children {
		total += countLiveNodes(ch)
	}
	return total
}

func BenchmarkVirtualScroll30kScroll(b *testing.B) {
	const rowCount = 30000

	b.Run("SubRowFixed", func(b *testing.B) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  rowCount,
				ItemExtent: 40,
				Overscan:   2,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		b.Cleanup(hc.Close)
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: 6})
		hc.Frame()
		var step float32 = 4
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: step})
			hc.Frame()
			step = -step
		}
	})

	b.Run("SubRowVariable", func(b *testing.B) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:         ScrollAxisVertical,
				ItemCount:    rowCount,
				DataVersion:  1,
				Overscan:     2,
				ItemExtentAt: func(index int) float32 { return float32(36 + (index%3)*8) },
				BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		b.Cleanup(hc.Close)
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: 6})
		hc.Frame()
		var step float32 = 4
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: step})
			hc.Frame()
			step = -step
		}
	})

	b.Run("CrossRowFixed", func(b *testing.B) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  rowCount,
				ItemExtent: 40,
				Overscan:   2,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Width:                240,
			Height:               240,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		b.Cleanup(hc.Close)
		var step float32 = 40
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			if i%500 == 499 {
				step = -step
			}
			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: step})
			hc.Frame()
		}
	})

	b.Run("OverlaySubRowFixed", func(b *testing.B) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(NewStyle().Width(100).Height(40).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 20},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  rowCount,
							ItemExtent: 40,
							Overscan:   2,
							BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
						}).Style(NewStyle().Width(200).Height(200).Build())
					},
				}),
			),
			Width:                320,
			Height:               280,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		b.Cleanup(hc.Close)
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: 6})
		hc.Frame()
		var step float32 = 4
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 100, DeltaY: step})
			hc.Frame()
			step = -step
		}
	})
}
