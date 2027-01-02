package core

import (
	"bytes"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

type vsPanicWriter struct{}

func vsBoxStyle(w, h float32) Style {
	return NewStyle().Width(w).Height(h).Build()
}

func findFirstVirtualScrollNode(n *RenderNode) *RenderNode {
	if n == nil || n.flags&flagDead != 0 {
		return nil
	}
	if n.kind == kindVirtualScroll {
		return n
	}
	for _, ch := range n.children {
		if found := findFirstVirtualScrollNode(ch); found != nil {
			return found
		}
	}
	return nil
}

func (vsPanicWriter) Write([]byte) (int, error) {
	panic("simulated stderr writer panic")
}

type vsTransparentRowComp struct {
	label string
}

func (c vsTransparentRowComp) Build(_ *Cx) Element {
	return Div(Text(c.label)).ID("inner").Style(NewStyle().Width(500).Height(500).Build())
}

func TestVirtualScrollConfigPaddingRTLTightBoxHiddenAndReset(t *testing.T) {
	// 1. All blocking invalid configs + non-blocking ScrollAxisBoth fallback.
	t.Run("invalid_configs_and_axis_fallback", func(t *testing.T) {
		cases := []struct {
			name    string
			spec    VirtualScrollSpec
			wantErr error
			mounted int
		}{
			{
				name: "negative_item_count",
				spec: VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  -1,
					ItemExtent: 40,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidItemCount,
				mounted: 0,
			},
			{
				name: "variable_count_exceeded",
				spec: VirtualScrollSpec{
					Axis:         ScrollAxisVertical,
					ItemCount:    maxVariableExtentItems + 1,
					ItemExtentAt: func(int) float32 { return 40 },
					BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollVariableItemCountExceeded,
				mounted: 0,
			},
			{
				name: "both_fixed_and_variable",
				spec: VirtualScrollSpec{
					Axis:         ScrollAxisVertical,
					ItemCount:    10,
					ItemExtent:   40,
					ItemExtentAt: func(int) float32 { return 40 },
					BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidExtentMode,
				mounted: 0,
			},
			{
				name: "neither_extent_source",
				spec: VirtualScrollSpec{
					Axis:      ScrollAxisVertical,
					ItemCount: 10,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidExtentMode,
				mounted: 0,
			},
			{
				name: "nan_fixed_extent",
				spec: VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: float32(math.NaN()),
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidExtentMode,
				mounted: 0,
			},
			{
				name: "inf_fixed_extent",
				spec: VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: float32(math.Inf(1)),
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidExtentMode,
				mounted: 0,
			},
			{
				name: "nil_build_item",
				spec: VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: 40,
				},
				wantErr: errVirtualScrollNilBuildItem,
				mounted: 0,
			},
			{
				name: "axis_both_falls_back_to_vertical",
				spec: VirtualScrollSpec{
					Axis:       ScrollAxisBoth,
					ItemCount:  5,
					ItemExtent: 40,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				},
				wantErr: errVirtualScrollInvalidAxis,
				mounted: 3,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Root:                 VirtualScroll(tc.spec).ID("vs").Style(vsBoxStyle(200, 120)),
					Width:                200,
					Height:               120,
					VerifyIncremental:    false,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()

				errs := hc.Errors()
				found := false
				for _, err := range errs {
					if errors.Is(err, tc.wantErr) {
						found = true
					}
				}
				if !found {
					t.Fatalf("%s: errors=%v, want %v", tc.name, errs, tc.wantErr)
				}
				vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
				if len(vsNode.virtualCold().mountedRows) != tc.mounted {
					t.Fatalf("%s: mounted=%d, want %d", tc.name, len(vsNode.virtualCold().mountedRows), tc.mounted)
				}
				// Repeated idle frame deduplicates diagnostic via diagSig.
				beforeErrs := len(errs)
				hc.Frame()
				if len(hc.Errors()) != beforeErrs {
					t.Fatalf("%s: duplicate diagnostic emitted on second frame: %d -> %d", tc.name, beforeErrs, len(hc.Errors()))
				}
			})
		}
	})

	// 2. Asymmetric Padding & Border + Transparent host row root tight-box penetration.
	t.Run("asymmetric_padding_border_and_transparent_host_tight_box", func(t *testing.T) {
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  10,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return Mount(func(*InitContext) vsTransparentRowComp {
							return vsTransparentRowComp{label: "comp0"}
						})
					}
					return Func(func(*Cx) Element {
						return Div(Text("fn" + strconv.Itoa(index))).ID("inner").
							Style(NewStyle().Width(400).Height(400).Build())
					})
				},
			}).ID("vs").Style(NewStyle().
				Width(200).Height(120).
				Border(2, RGBA(0x333333, 1)).
				PaddingTop(10).PaddingBottom(20).PaddingLeft(6).PaddingRight(14).
				Build()),
			Width:  240,
			Height: 160,
		})
		defer hc.Close()

		// Border=2 => inner padding box is 196x116 at (2,2); content cross = 196 - 6 - 14 = 176.
		// Row 0 is placed at X = 2+6 = 8, Y = 2+10 = 12, W = 176, H = 30.
		info0, err := hc.InspectPath("%i0/inner")
		if err != nil {
			t.Fatalf("InspectPath(%%i0/inner): %v", err)
		}
		want0 := corebridge.Rect{X: 8, Y: 12, Width: 176, Height: 30}
		if info0.Bounds != want0 {
			t.Fatalf("transparent Component row bounds = %+v, want %+v", info0.Bounds, want0)
		}
		info1, err := hc.InspectPath("%i1/inner")
		if err != nil {
			t.Fatalf("InspectPath(%%i1/inner): %v", err)
		}
		want1 := corebridge.Rect{X: 8, Y: 42, Width: 176, Height: 30}
		if info1.Bounds != want1 {
			t.Fatalf("transparent Func row bounds = %+v, want %+v", info1.Bounds, want1)
		}
		// Content height = 10 + 10*30 + 20 = 330, viewport = 116 => MaxY = 214.
		vsInfo, err := hc.Inspect("vs")
		if err != nil {
			t.Fatalf("Inspect(vs): %v", err)
		}
		if vsInfo.Scroll.ContentHeight != 330 || vsInfo.Scroll.MaxY != 214 || vsInfo.Scroll.ViewportHeight != 116 {
			t.Fatalf("unexpected padded scroll metrics: %+v", vsInfo.Scroll)
		}
	})

	// 3. Horizontal RTL and LTR <-> RTL hot switch.
	t.Run("horizontal_rtl_and_hot_switch", func(t *testing.T) {
		dirState := NewState(LayoutDirectionRightToLeft)
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				dir := dirState.Get(cx)
				return Div(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisHorizontal,
						ItemCount:  10,
						ItemExtent: 50,
						Overscan:   1,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div(Text("h" + strconv.Itoa(index))).ID("hrow")
						},
					}).ID("hvs").Style(NewStyle().Width(150).Height(60).PaddingLeft(10).PaddingRight(20).Build()),
				).Style(NewStyle().LayoutDirection(dir).Width(150).Height(60).Build())
			}),
			Width:  200,
			Height: 100,
		})
		defer hc.Close()

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		sc := vsNode.scrollCold()
		// Content = 10 + 500 + 20 = 530, viewport = 150 => RTL minX = -380, maxX = 0.
		if sc.min.X != -380 || sc.max.X != 0 || sc.offset.X != 0 {
			t.Fatalf("RTL scroll bounds = min=%v max=%v off=%v, want -380/0/0", sc.min.X, sc.max.X, sc.offset.X)
		}
		// Row 0 in RTL sits at right edge minus padRight (20) minus width (50).
		r0, err := hc.InspectPath("%i0/hrow")
		wantX := vsNode.bounds.X + vsNode.bounds.Width - 20 - 50
		if err != nil || r0.Bounds.X != wantX || r0.Bounds.Width != 50 {
			t.Fatalf("RTL row 0 = (%+v, %v), want X=%v W=50 (host=%+v)", r0.Bounds, err, wantX, vsNode.bounds)
		}
		// Wheel left in RTL scrolls negatively.
		hc.SendWheel(corebridge.WheelInput{PositionX: vsNode.bounds.X + 75, PositionY: 30, DeltaX: -100})
		hc.Frame()
		if sc.offset.X != -100 {
			t.Fatalf("RTL offset.X after wheel = %v, want -100", sc.offset.X)
		}
		// Hot-switch RTL -> LTR -> RTL.
		hc.Run(func(any) { dirState.Set(LayoutDirectionLeftToRight) })
		hc.Frame()
		if sc.min.X != 0 || sc.max.X != 380 {
			t.Fatalf("LTR after hot switch: min=%v max=%v, want 0/380", sc.min.X, sc.max.X)
		}
		hc.Run(func(any) { dirState.Set(LayoutDirectionRightToLeft) })
		hc.Frame()
		if sc.min.X != -380 || sc.max.X != 0 {
			t.Fatalf("RTL after second hot switch: min=%v max=%v, want -380/0", sc.min.X, sc.max.X)
		}
	})

	// 4. Shrink 5->3, empty 0, hidden/unhide (setSubtreeCollapsed), nodeSelfSummaryBounds skip, and resetLayoutIDs.
	t.Run("shrink_empty_hidden_summary_and_reset_layout_ids", func(t *testing.T) {
		countState := NewState(5)
		hiddenState := NewState(false)
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				cnt := countState.Get(cx)
				hid := hiddenState.Get(cx)
				st := NewStyle().Width(200).Height(200)
				if hid {
					st = st.Hidden(true)
				}
				return Div(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  cnt,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div(Text(strconv.Itoa(index))).ID("item")
						},
					}).ID("vs").Style(vsBoxStyle(200, 200)),
				).Style(st.Build())
			}),
			Width:  240,
			Height: 240,
		})
		defer hc.Close()

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		vc := vsNode.virtualCold()
		if len(vc.mountedRows) != 5 {
			t.Fatalf("initial mounted = %d, want 5", len(vc.mountedRows))
		}
		// Verify nodeSelfSummaryBounds returns host bounds (skipping children for VirtualScroll).
		th := hc.win.app.Theme()
		if ink, hit := hc.win.pipeline.nodeSelfSummaryBounds(vsNode, th); ink != vsNode.bounds || hit != vsNode.bounds {
			t.Fatalf("nodeSelfSummaryBounds(vsNode) = (%+v, %+v), want %+v", ink, hit, vsNode.bounds)
		}
		// Shrink 5 -> 3: zero ghost rows.
		hc.Run(func(any) { countState.Set(3) })
		hc.Frame()
		if len(vc.mountedRows) != 3 || len(vsNode.children) != 3 {
			t.Fatalf("after shrink 5->3: mounted=%d children=%d, want 3/3", len(vc.mountedRows), len(vsNode.children))
		}
		if _, err := hc.InspectPath("%i3/item"); err == nil {
			t.Fatal("ghost row 3 still present after shrink 5->3")
		}
		// Empty 3 -> 0.
		hc.Run(func(any) { countState.Set(0) })
		hc.Frame()
		if len(vc.mountedRows) != 0 || len(vsNode.children) != 0 {
			t.Fatalf("after empty: mounted=%d children=%d, want 0/0", len(vc.mountedRows), len(vsNode.children))
		}
		// Restore 4 rows, then hide ancestor -> setSubtreeCollapsed -> rows cleared.
		hc.Run(func(any) { countState.Set(4) })
		hc.Frame()
		if len(vc.mountedRows) != 4 {
			t.Fatalf("restored mounted = %d, want 4", len(vc.mountedRows))
		}
		hc.Run(func(any) { hiddenState.Set(true) })
		hc.Frame()
		if len(vc.mountedRows) != 0 || len(vsNode.children) != 0 {
			t.Fatalf("after hiding ancestor: mounted=%d children=%d, want 0/0", len(vc.mountedRows), len(vsNode.children))
		}
		// Unhide restores rows.
		hc.Run(func(any) { hiddenState.Set(false) })
		hc.Frame()
		if len(vc.mountedRows) != 4 {
			t.Fatalf("after unhide: mounted=%d, want 4", len(vc.mountedRows))
		}
		// resetLayoutTreeForRecovery invokes resetLayoutIDs, invalidating placed snapshot and marking dirtyPostLayout.
		hc.win.pipeline.resetLayoutTreeForRecovery()
		if vc.hasPlacedWindow || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("resetLayoutIDs did not invalidate placed snapshot: hasPlaced=%v dirty=%x", vc.hasPlacedWindow, vsNode.dirty)
		}
		hc.Frame()
		if !vc.hasPlacedWindow || len(vc.mountedRows) != 4 {
			t.Fatalf("after frame post-resetLayoutIDs: hasPlaced=%v mounted=%d", vc.hasPlacedWindow, len(vc.mountedRows))
		}
	})
}

func TestVirtualScrollDataVersionViewportAndRetainedSubtreeDirty(t *testing.T) {
	// 1. DataVersion == 0 rescans on parent rebuild / BuildItem change, 0 rescans on wheel;
	//    DataVersion != 0 strictly does 0 rescans on unrelated parent rebuild.
	t.Run("data_version_zero_vs_nonzero", func(t *testing.T) {
		tick := NewState(0)
		v0Scans := 0
		v1Scans := 0
		v0Builds := 0
		v1Builds := 0
		labelPrefix := "A"
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				n := tick.Get(cx)
				pfx := labelPrefix + strconv.Itoa(n)
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:        ScrollAxisVertical,
						ItemCount:   10,
						DataVersion: 0,
						ItemExtentAt: func(int) float32 {
							v0Scans++
							return 30
						},
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							v0Builds++
							return Div(Text(pfx + "-" + strconv.Itoa(index))).ID("r0")
						},
					}).ID("vs0").Style(vsBoxStyle(200, 90)),
					VirtualScroll(VirtualScrollSpec{
						Axis:        ScrollAxisVertical,
						ItemCount:   10,
						DataVersion: 7,
						ItemExtentAt: func(int) float32 {
							v1Scans++
							return 30
						},
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							v1Builds++
							return Div(Text("v7-" + strconv.Itoa(index))).ID("r1")
						},
					}).ID("vs1").Style(vsBoxStyle(200, 90)),
				)
			}),
			Width:                220,
			Height:               220,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		if v0Scans != 10 || v1Scans != 10 {
			t.Fatalf("initial scans: v0=%d v1=%d, want 10/10", v0Scans, v1Scans)
		}
		// Wheel scroll on vs0: 0 ItemExtentAt rescans even with DataVersion == 0.
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 40, DeltaY: 15})
		hc.Frame()
		if v0Scans != 10 {
			t.Fatalf("wheel scroll triggered DataVersion==0 rescan: %d", v0Scans)
		}
		// Parent rebuild with new BuildItem closure: v0 rescans & rebuilds, v1 does strictly 0 rescans.
		labelPrefix = "B"
		hc.Run(func(any) { tick.Set(1) })
		hc.Frame()
		if v0Scans != 20 {
			t.Fatalf("DataVersion==0 parent rebuild scans = %d, want 20", v0Scans)
		}
		if v1Scans != 10 {
			t.Fatalf("DataVersion!=0 parent rebuild triggered rescan: %d, want 10", v1Scans)
		}
		if v0Builds <= 3 || v1Builds <= 3 {
			t.Fatalf("expected BuildItem runs on spec update: v0=%d v1=%d", v0Builds, v1Builds)
		}
	})

	// 1b. Fixed-extent exact window geometry & sub-row zero work (runs under -race / ambi_dev too).
	t.Run("fixed_window_geometry_and_sub_row_zero_work", func(t *testing.T) {
		buildCalls := 0
		hc := newTestCore(t, VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  200,
			ItemExtent: 40,
			Overscan:   1,
			BuildItem: func(_ *VirtualScrollContext, index int) Element {
				buildCalls++
				return Div(Text("row-" + strconv.Itoa(index))).ID("r")
			},
		}).ID("vs").Style(vsBoxStyle(200, 120)), withSize(200, 120), withManualClock(false), withVerifyIncremental(false))

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if vsNode == nil {
			t.Fatal("VirtualScroll node not found")
		}
		vc := vsNode.virtualCold()
		if len(vc.mountedRows) != 4 || vc.windowStart != 0 || vc.windowEnd != 3 {
			t.Fatalf("mountedRows=%d [%d..%d], want 4 [0..3]", len(vc.mountedRows), vc.windowStart, vc.windowEnd)
		}
		if info, err := hc.Inspect("vs"); err != nil || info.Scroll.ContentHeight != 8000 || info.Scroll.MaxY != 7880 {
			t.Fatalf("Inspect(vs) = (%+v, %v), want contentH=8000 maxY=7880", info.Scroll, err)
		}
		if info, err := hc.InspectPath("%i2/r"); err != nil || info.Bounds != (corebridge.Rect{X: 0, Y: 80, Width: 200, Height: 40}) {
			t.Fatalf("InspectPath(%%i2/r) = (%+v, %v), want (0,80,200,40)", info.Bounds, err)
		}

		// Prime 5px into row 0 so the window becomes [0..4] (crossing exact 120px boundary once).
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
		hc.Frame()

		// Scroll another 5px strictly within row 0 (5px -> 10px): 0 builds, 0 Renders, 0 Layouts.
		buildsBefore := buildCalls
		cBefore := hc.Counters()
		hc.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
		hc.Frame()
		cAfter := hc.Counters()
		if buildCalls != buildsBefore || cAfter.Renders != cBefore.Renders || cAfter.Layouts != cBefore.Layouts {
			t.Fatalf("sub-row wheel scroll triggered work: builds %d->%d renders %d->%d layouts %d->%d",
				buildsBefore, buildCalls, cBefore.Renders, cAfter.Renders, cBefore.Layouts, cAfter.Layouts)
		}
	})

	// 1c. Same-instance dynamic DataVersion transition from 0 -> 7 rescans once,
	// then suppresses rescans on subsequent unrelated parent rebuilds.
	t.Run("data_version_zero_to_nonzero_hot_switch", func(t *testing.T) {
		parentTick := NewState(0)
		verState := NewState[uint64](0)
		labelPrefix := NewState("v0")
		extentCalls := 0
		varBuildCalls := 0
		hcVar := newTestCore(t, Func(func(cx *Cx) Element {
			_ = parentTick.Get(cx)
			dv := verState.Get(cx)
			pfx := labelPrefix.Get(cx)
			return VirtualScroll(VirtualScrollSpec{
				Axis:        ScrollAxisVertical,
				ItemCount:   20,
				DataVersion: dv,
				ItemExtentAt: func(_ int) float32 {
					extentCalls++
					return 30
				},
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					varBuildCalls++
					return Div(Text(pfx + "-" + strconv.Itoa(index))).ID("item")
				},
			}).ID("vsv").Style(vsBoxStyle(200, 90))
		}), withSize(200, 90), withManualClock(false), withVerifyIncremental(false))

		if extentCalls != 20 {
			t.Fatalf("initial extentCalls = %d, want 20", extentCalls)
		}
		hcVar.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 45, DeltaY: 4})
		hcVar.Frame()
		if extentCalls != 20 {
			t.Fatalf("wheel scroll caused extent rescan: %d, want 20", extentCalls)
		}
		varBuildsBefore := varBuildCalls
		hcVar.Run(func(any) { labelPrefix.Set("v1") })
		hcVar.Frame()
		if extentCalls != 40 {
			t.Fatalf("DataVersion==0 parent rebuild extentCalls = %d, want 40", extentCalls)
		}
		if varBuildCalls <= varBuildsBefore {
			t.Fatalf("DataVersion==0 parent rebuild did not re-run BuildItem: %d -> %d", varBuildsBefore, varBuildCalls)
		}
		// Switch the same container from DataVersion 0 -> 7: rescans once, then stays clean on unrelated tick.
		hcVar.Run(func(any) { verState.Set(7) })
		hcVar.Frame()
		if extentCalls != 60 {
			t.Fatalf("DataVersion=7 rebuild extentCalls = %d, want 60", extentCalls)
		}
		hcVar.Run(func(any) { parentTick.Set(1) })
		hcVar.Frame()
		if extentCalls != 60 {
			t.Fatalf("DataVersion=7 unrelated parent rebuild caused extent rescan: %d, want 60", extentCalls)
		}
	})

	// 2. Sibling projectedExtents isolation + 3rd sibling panic rollback without corrupting siblings.
	t.Run("sibling_projected_extents_isolation_and_panic_rollback", func(t *testing.T) {
		ver := NewState(uint64(1))
		boom := false
		var caught []error
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					v := ver.Get(cx)
					return Column(
						VirtualScroll(VirtualScrollSpec{
							Axis:         ScrollAxisVertical,
							ItemCount:    8,
							DataVersion:  v,
							ItemExtentAt: func(int) float32 { return float32(20 + v*10) },
							BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
						}).ID("s0").Style(vsBoxStyle(120, 60)),
						VirtualScroll(VirtualScrollSpec{
							Axis:         ScrollAxisVertical,
							ItemCount:    6,
							DataVersion:  v,
							ItemExtentAt: func(int) float32 { return float32(30 + v*5) },
							BuildItem:    func(_ *VirtualScrollContext, _ int) Element { return Div() },
						}).ID("s1").Style(vsBoxStyle(120, 60)),
						ErrorBoundary(
							func(cx *Cx) Element {
								v3 := ver.Get(cx)
								return VirtualScroll(VirtualScrollSpec{
									Axis:        ScrollAxisVertical,
									ItemCount:   4,
									DataVersion: v3,
									ItemExtentAt: func(i int) float32 {
										if boom && i == 2 {
											panic("s2 extent panic")
										}
										return 25
									},
									BuildItem: func(_ *VirtualScrollContext, _ int) Element { return Div() },
								}).ID("s2").Style(vsBoxStyle(120, 60))
							},
							func(error, func()) Element { return Div(Text("s2-fb")).ID("s2-fb") },
						).OnError(func(err error) { caught = append(caught, err) }),
					)
				},
				func(error, func()) Element { return Div(Text("root-fb")).ID("root-fb") },
			),
			Width:                160,
			Height:               220,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		boom = true
		hc.Run(func(any) { ver.Set(2) })
		hc.Frame()
		if len(caught) == 0 {
			t.Fatal("expected s2 inner ErrorBoundary to catch ItemExtentAt panic")
		}
		if _, err := hc.Inspect("s2-fb"); err != nil {
			t.Fatalf("expected s2 fallback rendered: %v", err)
		}
		// Innocent siblings s0 and s1 converged cleanly to ver=2 (s0: 8*40=320, s1: 6*40=240).
		info0, err := hc.Inspect("s0")
		if err != nil || info0.Scroll.ContentHeight != 320 {
			t.Fatalf("s0 after sibling panic = (%+v, %v), want ContentHeight=320", info0.Scroll, err)
		}
		info1, err := hc.Inspect("s1")
		if err != nil || info1.Scroll.ContentHeight != 240 {
			t.Fatalf("s1 after sibling panic = (%+v, %v), want ContentHeight=240", info1.Scroll, err)
		}
	})

	// 3. Out-of-tx stderrOut panic: window snapshot and handles are committed BEFORE flushPendingPostLayoutDiagnostics.
	t.Run("out_of_tx_stderr_panic_after_commit", func(t *testing.T) {
		var app *App
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  5,
				ItemExtent: 30,
				BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
			}).ID("vs").Style(vsBoxStyle(120, 90)),
			Width:                160,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		app = hc.win.app
		prevOnError := app.onError
		app.onError = nil
		hc.win.headless = false
		app.setStderrOut(vsPanicWriter{})
		// Trigger a non-blocking diagnostic on next frame via Axis=ScrollAxisBoth.
		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		vsNode.virtualCold().rawAxisInvalid = true
		vsNode.virtualCold().specDirty = true
		hc.liveTree().markDirty(vsNode, dirtyPostLayout)

		panicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			hc.Frame()
		}()
		app.setStderrOut(&bytes.Buffer{})
		hc.win.headless = true
		app.onError = prevOnError
		if !panicked {
			t.Fatal("expected stderrOut panic from flushPendingPostLayoutDiagnostics")
		}
		// Window snapshot and diagSig were already committed atomically before flush panicked.
		vc := vsNode.virtualCold()
		if !vc.diagSig.invalidAxis || vc.specDirty || len(vc.mountedRows) != 3 {
			t.Fatalf("commit state before flush panic incomplete: diag=%+v specDirty=%v mounted=%d",
				vc.diagSig, vc.specDirty, len(vc.mountedRows))
		}
	})

	// 4. Clean ErrorBoundary row root hits vBuildReuse (0 rebuilds on scroll).
	t.Run("clean_error_boundary_row_hits_vBuildReuse", func(t *testing.T) {
		rowBuilds := 0
		ebBuilds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  10,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					rowBuilds++
					return ErrorBoundary(
						func(*Cx) Element {
							ebBuilds++
							return Div(Text(strconv.Itoa(index))).ID("ebrow")
						},
						func(error, func()) Element { return Div() },
					)
				},
			}).ID("vs").Style(vsBoxStyle(120, 80)),
			Width:                160,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Scroll 10px to mount row 2 while rows 0 and 1 stay clean and hit vBuildReuse.
		beforeRowBuilds := rowBuilds
		beforeEBBuilds := ebBuilds
		hc.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 40, DeltaY: 10})
		hc.Frame()
		if rowBuilds != beforeRowBuilds+1 || ebBuilds != beforeEBBuilds+1 {
			t.Fatalf("clean ErrorBoundary rows rebuilt unexpectedly: rowBuilds %d->%d ebBuilds %d->%d",
				beforeRowBuilds, rowBuilds, beforeEBBuilds, ebBuilds)
		}
	})

	// 5. 257 siblings (#0..#255 clean, #256 dirty) under phase1Ran converges with zero starvation,
	//    plus 257 all-dirty converges in 2 frames, plus 512 frame Stage 2 cap, plus depth 16 truncation.
	t.Run("budgets_257_clean_plus_dirty_all_dirty_512_and_depth_16", func(t *testing.T) {
		const sibCount = 257
		dirtyLast := NewState(0)
		parentTick := NewState(0)
		lastBuilds := 0
		sibs := make([]Element, sibCount+1)
		sibs[0] = Func(func(cx *Cx) Element {
			_ = parentTick.Get(cx)
			return Div().ID("budget-shell-tick")
		})
		for i := range sibCount {
			idx := i
			sibs[i+1] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if idx == sibCount-1 {
						_ = dirtyLast.Get(vc)
						if !IsVerifyReadOnly(vc) {
							lastBuilds++
						}
					}
					return Div()
				},
			}).Style(vsBoxStyle(40, 20))
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Column(sibs...),
			Width:                100,
			Height:               200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Frame 1 committed first 256 (overflow=#256), Frame 2 converges #256.
		if lastBuilds == 0 {
			hc.Frame()
		}
		if lastBuilds == 0 {
			t.Fatal("257th all-dirty sibling did not converge on frame 2")
		}
		errs := hc.Errors()
		foundBudgetErr := false
		for _, err := range errs {
			if errors.Is(err, errVirtualScrollNestBudgetExceeded) {
				foundBudgetErr = true
			}
		}
		if !foundBudgetErr {
			t.Fatalf("expected errVirtualScrollNestBudgetExceeded on 257 all-dirty siblings, got %v", errs)
		}

		// Now trigger phase1Ran (parentTick) + #256 dirty while #0..#255 stay clean (auditOnlyContainers):
		// converges in 1 frame with 0 starvation.
		beforeLast := lastBuilds
		hc.Run(func(any) {
			hc.App().(*App).Batch(func() {
				parentTick.Set(1)
				dirtyLast.Set(1)
			})
		})
		if lastBuilds != beforeLast+1 {
			t.Fatalf("257th dirty sibling with 256 clean siblings did not converge immediately: %d -> %d", beforeLast, lastBuilds)
		}

		// Depth 16 nesting truncation emits errVirtualScrollNestBudgetExceeded and clears dirty.
		var buildNested func(d int) Element
		buildNested = func(d int) Element {
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 20,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					if d >= 17 {
						return Div()
					}
					return buildNested(d + 1)
				},
			}).Style(vsBoxStyle(40, 20))
		}
		hcDepth := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 buildNested(0),
			Width:                80,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcDepth.Close()
		depthErrs := hcDepth.Errors()
		foundDepthErr := false
		for _, err := range depthErrs {
			if errors.Is(err, errVirtualScrollNestBudgetExceeded) {
				foundDepthErr = true
			}
		}
		if !foundDepthErr {
			t.Fatalf("expected errVirtualScrollNestBudgetExceeded at depth >= 16, got %v", depthErrs)
		}

		// 512 per-frame Stage 2 cap across domains (256 main + 200 Overlay1 + 100 Overlay2 = 556 > 512).
		makeBatch := func(n int) Element {
			cols := make([]Element, n)
			for i := range cols {
				cols[i] = VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 4,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				}).Style(vsBoxStyle(10, 4))
			}
			return Column(cols...)
		}
		hc512 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				makeBatch(256),
				Overlay(OverlaySpec{
					Position: &Point{X: 12, Y: 0},
					Content:  func(*Cx) Element { return makeBatch(200) },
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 24, Y: 0},
					Content:  func(*Cx) Element { return makeBatch(100) },
				}),
			),
			Width:                60,
			Height:               1200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc512.Close()
		cap512Errs := hc512.Errors()
		found512 := false
		for _, err := range cap512Errs {
			if errors.Is(err, errVirtualScrollNestBudgetExceeded) {
				found512 = true
			}
		}
		if !found512 {
			t.Fatalf("expected 512 Stage 2 cap diagnostic, got %v", cap512Errs)
		}
		// Second frame converges Overlay2 cleanly.
		hc512.Frame()
	})

	// 5b. Retained row nested Func subtree dirty -> vBuildReconcileExisting vs Check->Clean vBuildReuse.
	t.Run("retained_row_nested_func_reconcile_existing_and_check_clean", func(t *testing.T) {
		innerState := NewState(0)
		paritySrc := NewState(1)
		parityComp := NewComputed(func(rc ReadContext) int { return paritySrc.Get(rc) % 2 })
		rowBuilds := 0
		innerBuilds := 0
		parityBuilds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					rowBuilds++
					if index == 0 {
						return Func(func(cx *Cx) Element {
							innerBuilds++
							return Div(Text(strconv.Itoa(innerState.Get(cx)))).ID("in0")
						})
					}
					return Func(func(cx *Cx) Element {
						parityBuilds++
						return Div(Text(strconv.Itoa(parityComp.Get(cx)))).ID("in1")
					})
				},
			}).ID("vs").Style(vsBoxStyle(120, 60)),
			Width:                140,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		beforeRow, beforeInner, beforeParity := rowBuilds, innerBuilds, parityBuilds
		// Mutate innerState (vBuildReconcileExisting) and paritySrc 1->3 (same parity -> Check->Clean vBuildReuse).
		hc.Run(func(any) {
			innerState.Set(1)
			paritySrc.Set(3)
		})
		hc.Frame()
		if rowBuilds != beforeRow {
			t.Fatalf("expected 0 BuildItem reruns on nested Func update, got %d -> %d", beforeRow, rowBuilds)
		}
		if innerBuilds != beforeInner+1 {
			t.Fatalf("expected nested Func vBuildReconcileExisting rerun, got %d -> %d", beforeInner, innerBuilds)
		}
		if parityBuilds != beforeParity {
			t.Fatalf("expected Check->Clean nested Func to skip rebuild, got %d -> %d", beforeParity, parityBuilds)
		}
	})

	// 6. Cross-retry nested VirtualScroll descent: C0 converges with nested N0 while C1 triggers Gate B retry.
	t.Run("pending_next_level_survives_gate_b_retry", func(t *testing.T) {
		nestedState := NewState(0)
		c1Base := NewState(0)
		c1WritableHit := false
		c1Comp := NewComputed(func(rc ReadContext) int {
			v := c1Base.Get(rc)
			if v > 0 {
				c1WritableHit = true
			}
			return v
		})
		nestedBuilds := 0
		c1Reads := 0
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 40,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 20,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								_ = nestedState.Get(vc)
								if !IsVerifyReadOnly(vc) {
									nestedBuilds++
								}
								return Div().ID("n0")
							},
						}).Style(vsBoxStyle(80, 20))
					},
				}).ID("c0").Style(vsBoxStyle(100, 40)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 40,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if !IsVerifyReadOnly(vc) {
							c1Reads++
						}
						_ = c1Comp.Get(vc)
						return Div().ID("c1row")
					},
				}).ID("c1").Style(vsBoxStyle(100, 40)),
			),
			Width:  120,
			Height: 120,
		})
		defer hc.Close()

		beforeNested := nestedBuilds
		beforeC1 := c1Reads
		// Mark C0's nested N0 dirty and mutate c1Base inside same batch so both run in same level.
		hc.Run(func(any) {
			hc.App().(*App).Batch(func() {
				nestedState.Set(1)
				c1Base.Set(1)
			})
		})
		if !c1WritableHit {
			t.Fatal("expected check-only Computed rebuild on C1")
		}
		if nestedBuilds != beforeNested+1 {
			t.Fatalf("nested N0 did not expand alongside C1 update: %d -> %d", beforeNested, nestedBuilds)
		}
		if c1Reads != beforeC1+1 {
			t.Fatalf("expected C1 computed update to rebuild C1 on Gate B retry: %d -> %d", beforeC1, c1Reads)
		}
	})
}

func TestVirtualScrollRowSubCtxLiveness7GatesAndUnbound(t *testing.T) {
	// 1. Single-row State mutation: outer tree gets 0 Renders / 0 Layouts;
	//    plus live/expired VirtualScrollContext & Cx cross-app guards + freeRowSubs 512/513 cap + anim.virtualRowSubs.
	rowStates := make([]*State[int], 515)
	for i := range rowStates {
		rowStates[i] = NewState(i)
	}
	countState := NewState(513)
	movingFlag := true
	var capturedVC *VirtualScrollContext
	var capturedCx *Cx
	var liveCrossAppPanicked bool
	var trackLiveWorked bool
	var replaceLiveWorked bool

	appB := NewApp()
	defer appB.closeApp()
	trackState := NewState(10)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			cnt := countState.Get(cx)
			return VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  cnt,
				ItemExtent: 1,
				BuildItem: func(vc *VirtualScrollContext, index int) Element {
					v := rowStates[index].Get(vc)
					if index == 0 {
						capturedVC = vc
						capturedCx = vc.Cx()
						if movingFlag {
							vc.Cx().stillMoving()
						}
						// Test Track & Replace with VirtualScrollContext (ownsVRC path).
						tr := NewReadTracker()
						tr.Track(vc, func(rc ReadContext) {
							if trackState.Get(rc) == 10 {
								trackLiveWorked = true
							}
						})
						tr.Replace(vc, func(rc ReadContext) {
							if trackState.Get(rc) == 10 {
								replaceLiveWorked = true
							}
						})
						tr.Reset()
						// Cross-app call on LIVE vc/rowCx must panic.
						if !liveCrossAppPanicked {
							appB.Batch(func() {
								defer func() {
									if r := recover(); r != nil {
										liveCrossAppPanicked = true
									}
								}()
								_ = vc.Viewport()
							})
						}
					}
					return Div(Text(strconv.Itoa(v))).ID("row")
				},
			}).ID("vs").Style(vsBoxStyle(120, 513))
		}),
		Width:                160,
		Height:               520,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	if !trackLiveWorked || !replaceLiveWorked {
		t.Fatalf("Tracker Track/Replace with live VirtualScrollContext failed: track=%v replace=%v", trackLiveWorked, replaceLiveWorked)
	}
	if !liveCrossAppPanicked {
		t.Fatal("expected live VirtualScrollContext access from appB.Batch to panic")
	}
	if len(hc.liveTree().anim.virtualRowSubs) == 0 {
		t.Fatal("expected anim.virtualRowSubs to track moving virtual row")
	}

	// Single-row State mutation: outer tree gets 0 Renders / 0 Layouts.
	movingFlag = false
	before := hc.Counters()
	hc.Run(func(any) { rowStates[0].Set(999) })
	hc.Frame()
	after := hc.Counters()
	if after.Renders != before.Renders || after.Layouts != before.Layouts {
		t.Fatalf("single-row State mutation triggered outer work: renders %d->%d layouts %d->%d",
			before.Renders, after.Renders, before.Layouts, after.Layouts)
	}
	if len(hc.liveTree().anim.virtualRowSubs) != 0 {
		t.Fatalf("expected anim.virtualRowSubs cleared once row stopped moving, got %d", len(hc.liveTree().anim.virtualRowSubs))
	}

	// Expired vc & rowCx gates under D4720 (4 centralized entries):
	// (1) Handle() returns inert handle; (2) expired Task/After are no-ops never falling back to window owner 0;
	// (3) read entries keep original app cross-app/UI-thread checks without subscribing;
	// (4) BuildItem defer marks expired before clearing readTarget=nil.
	hc.Run(func(any) {
		if capturedVC.Cx() != nil || capturedVC.Viewport() != (Size{}) || capturedVC.Scale() != 0 || capturedVC.ScrollOffset() != (Point{}) {
			t.Fatal("expired VirtualScrollContext returned non-zero values")
		}
		if ext, ok := capturedVC.ItemExtent(0); ext != 0 || ok {
			t.Fatalf("expired VirtualScrollContext.ItemExtent(0) = (%v, %v), want (0, false)", ext, ok)
		}
		if h := capturedCx.Handle(); h == nil || h.win != nil {
			t.Fatalf("expired rowCx.Handle() = %+v, want inert zero Handle", h)
		}
		if !capturedCx.isExpired() || capturedCx.readTarget != nil {
			t.Fatalf("expired rowCx must have isExpired==true and readTarget==nil, got expired=%v readTarget=%v",
				capturedCx.isExpired(), capturedCx.readTarget != nil)
		}
		capturedCx.Task("expired-task", func(TaskContext) func(*Cx) { return nil })
		th := capturedCx.After(time.Millisecond, func(*Cx) {})
		if th.win != nil || len(hc.win.async.tasks) != 0 {
			t.Fatalf("expired rowCx Task/After must be inert no-ops without falling back to window owner 0: th=%+v tasks=%d",
				th, len(hc.win.async.tasks))
		}
		// Expired VirtualScrollContext passed to Track/Replace should not panic or subscribe.
		tr := NewReadTracker()
		tr.Track(capturedVC, func(rc ReadContext) { _ = trackState.Get(rc) })
		tr.Replace(capturedVC, func(rc ReadContext) { _ = trackState.Get(rc) })
		tr.Reset()
	})

	// Cross-app call on EXPIRED vc/rowCx must still panic.
	expiredCrossPanicked := false
	appB.Batch(func() {
		defer func() {
			if r := recover(); r != nil {
				expiredCrossPanicked = true
			}
		}()
		_ = capturedVC.Viewport()
	})
	if !expiredCrossPanicked {
		t.Fatal("expected expired VirtualScrollContext access from appB.Batch to panic")
	}

	// freeRowSubs pool cap 512/513: unmount 513 rows at once -> pool capped strictly at 512.
	vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
	hc.Run(func(any) { countState.Set(0) })
	hc.Frame()
	if len(vsNode.virtualCold().freeRowSubs) != maxVirtualRowSubPool {
		t.Fatalf("freeRowSubs after unmounting 513 rows = %d, want %d", len(vsNode.virtualCold().freeRowSubs), maxVirtualRowSubPool)
	}
}

func TestVirtualScrollIdentityScopeAntiSpoofAndFiveHandles(t *testing.T) {
	// 1. %i / %k / %t anti-spoof + duplicate ItemKey fallback to vRowTempIdx.
	t.Run("anti_spoof_and_duplicate_key_fallback", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  4,
				ItemExtent: 30,
				ItemKey: func(index int) string {
					switch index {
					case 0:
						return "%i0"
					case 1:
						return "%t1"
					case 2, 3:
						return "dup"
					default:
						return ""
					}
				},
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					return Div(Text(strconv.Itoa(index))).ID("r")
				},
			}).ID("vs").Style(vsBoxStyle(120, 120)),
			Width:                160,
			Height:               160,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()
		errs := hc.Errors()

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		rows := vsNode.virtualCold().mountedRows
		if len(rows) != 4 {
			t.Fatalf("mountedRows=%d, want 4", len(rows))
		}
		if rows[0].rowKind != vRowKey || rows[1].rowKind != vRowKey || rows[2].rowKind != vRowKey || rows[3].rowKind != vRowTempIdx {
			t.Fatalf("unexpected rowKinds: %d,%d,%d,%d", rows[0].rowKind, rows[1].rowKind, rows[2].rowKind, rows[3].rowKind)
		}
		// Distinct canonical paths despite spoofed prefixes.
		if _, err := hc.InspectPath("%k" + EscapePathSegment("%i0") + "/r"); err != nil {
			t.Fatalf("InspectPath spoofed %%i0 failed: %v", err)
		}
		if _, err := hc.InspectPath("%k" + EscapePathSegment("%t1") + "/r"); err != nil {
			t.Fatalf("InspectPath spoofed %%t1 failed: %v", err)
		}
		if _, err := hc.InspectPath("%t3/r"); err != nil {
			t.Fatalf("InspectPath duplicate fallback %%t3 failed: %v", err)
		}
		foundDup := false
		for _, err := range errs {
			if errors.Is(err, errVirtualScrollDuplicateItemKey) {
				foundDup = true
			}
		}
		if !foundDup {
			t.Fatalf("expected errVirtualScrollDuplicateItemKey, got %v", errs)
		}
	})

	// 2. Shell vs clean VirtualScroll live row GlobalKey isolation + ErrorBoundary rollback preserves live VS key.
	t.Run("shell_vs_clean_vs_global_key_and_shell_rollback", func(t *testing.T) {
		gk := NewGlobalKey()
		shellSteal := NewState(false)
		var shellErrs []error
		var vsErrs []error
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(cx *Cx) Element {
						if shellSteal.Get(cx) {
							return Div().GlobalKey(gk).ID("shell-thief")
						}
						return Div().ID("shell-ok")
					},
					func(error, func()) Element { return Div().ID("shell-fb") },
				).OnError(func(err error) { shellErrs = append(shellErrs, err) }),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  2,
							ItemExtent: 30,
							BuildItem: func(_ *VirtualScrollContext, index int) Element {
								if index == 0 {
									return Div().GlobalKey(gk).ID("vs-owner")
								}
								return Div().ID("vs-other")
							},
						}).ID("vs").Style(vsBoxStyle(120, 60))
					},
					func(error, func()) Element { return Div().ID("vs-fb") },
				).OnError(func(err error) { vsErrs = append(vsErrs, err) }),
			),
			Width:  160,
			Height: 160,
		})
		defer hc.Close()

		vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		if _, ok := hc.liveTree().globalKeys[scopedGlobalKey{hostID: vsNode.id, key: gk}]; !ok {
			t.Fatal("expected GlobalKey registered under VirtualScroll hostID")
		}
		// Shell emits same GlobalKey -> Shell succeeds in Phase 1, Phase 3b full audit catches collision on VS.
		hc.Run(func(any) { shellSteal.Set(true) })
		if len(shellErrs) != 0 {
			t.Fatalf("expected shell unaffected when VS collides in Phase 3b, got shellErrs=%v", shellErrs)
		}
		if len(vsErrs) != 1 || !errors.Is(vsErrs[0], errDuplicateGlobalKey) {
			t.Fatalf("expected exactly 1 errDuplicateGlobalKey on VS boundary, got vsErrs=%v", vsErrs)
		}
		if _, err := hc.Inspect("shell-thief"); err != nil {
			t.Fatalf("expected shell-thief live: %v", err)
		}
		if _, err := hc.Inspect("vs-fb"); err != nil {
			t.Fatalf("expected vs-fb fallback rendered: %v", err)
		}
		// Restore shell to clean state -> VirtualScroll recovers cleanly.
		hc.Run(func(any) { shellSteal.Set(false) })
		if _, err := hc.Inspect("shell-ok"); err != nil {
			t.Fatalf("expected shell-ok restored: %v", err)
		}
	})

	// 3. Non-full-audit scroll frame: untouched clean VS holds 4 handles (Ref, TextFieldState, ScrollController, OverflowState),
	//    active sibling collides -> 100% detected via authoritative handle table import.
	t.Run("non_full_audit_four_handle_import_collision", func(t *testing.T) {
		sharedRef := NewRef()
		sharedText := NewTextFieldState("hi")
		sharedCtrl := NewScrollController()
		sharedOvf := NewOverflowState()
		collideKind := NewState(0)
		ebReset := NewState(0)
		var caught []error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				rk := ebReset.Get(cx)
				return Column(
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 40,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Column(
								Div().Ref(sharedRef).Style(vsBoxStyle(20, 10)),
								EditableText(EditableTextSpec{State: sharedText}).Style(vsBoxStyle(20, 10)),
								ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: sharedCtrl, Child: Div()}).Style(vsBoxStyle(20, 10)),
								OverflowRow(OverflowRowSpec{State: sharedOvf}).Style(vsBoxStyle(20, 10)),
							)
						},
					}).ID("clean-vs").Style(vsBoxStyle(120, 40)),
					ErrorBoundary(
						func(*Cx) Element {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 40,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									switch collideKind.Get(vc) {
									case 1:
										return Div().Ref(sharedRef)
									case 2:
										return EditableText(EditableTextSpec{State: sharedText})
									case 3:
										return ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: sharedCtrl, Child: Div()})
									case 4:
										return OverflowRow(OverflowRowSpec{State: sharedOvf})
									default:
										return Div()
									}
								},
							}).ID("active-vs").Style(vsBoxStyle(120, 40))
						},
						func(error, func()) Element { return Div().ID("active-fb") },
					).ResetKey(rk).OnError(func(err error) { caught = append(caught, err) }),
				)
			}),
			Width:                160,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		for kind := 1; kind <= 4; kind++ {
			before := len(caught)
			hc.Run(func(any) { collideKind.Set(kind) })
			hc.Frame()
			if len(caught) == before {
				t.Fatalf("handle kind %d collision against untouched clean VS was not detected", kind)
			}
			// Reset back to clean state for next handle check.
			hc.Run(func(any) {
				collideKind.Set(0)
				ebReset.Set(kind)
			})
			hc.Frame()
		}
	})

	// 4. Gate A per-container immediate attribution: C0 surviving nested holds Ref R, C1 (in ErrorBoundary) declares R -> C1 blamed, C0 survives.
	t.Run("gate_a_per_container_attribution", func(t *testing.T) {
		sharedRef := NewRef()
		c0Tick := NewState(0)
		c1Claim := NewState(false)
		var c0Errs, c1Errs []error
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  2,
							ItemExtent: 30,
							BuildItem: func(vc *VirtualScrollContext, index int) Element {
								if index == 0 {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(_ *VirtualScrollContext, _ int) Element {
											return Div().Ref(sharedRef).ID("nested-owner")
										},
									}).Style(vsBoxStyle(80, 20))
								}
								_ = c0Tick.Get(vc)
								return Div().ID("c0-row1")
							},
						}).ID("c0").Style(vsBoxStyle(100, 60))
					},
					func(error, func()) Element { return Div().ID("c0-fb") },
				).OnError(func(err error) { c0Errs = append(c0Errs, err) }),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 30,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								if c1Claim.Get(vc) {
									return Div().Ref(sharedRef).ID("c1-thief")
								}
								return Div().ID("c1-ok")
							},
						}).ID("c1").Style(vsBoxStyle(100, 30))
					},
					func(error, func()) Element { return Div().ID("c1-fb") },
				).OnError(func(err error) { c1Errs = append(c1Errs, err) }),
			),
			Width:                140,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		hc.Run(func(any) {
			c0Tick.Set(1)
			c1Claim.Set(true)
		})
		hc.Frame()
		if len(c1Errs) == 0 {
			t.Fatal("expected C1 ErrorBoundary to catch Ref collision with C0 surviving nested row")
		}
		if len(c0Errs) != 0 {
			t.Fatalf("innocent C0 was blamed for C1 collision: %v", c0Errs)
		}
		if _, err := hc.Inspect("c1-fb"); err != nil {
			t.Fatalf("expected C1 fallback rendered: %v", err)
		}
	})

	// 5. Stage 2 rollback sweepDeadUndoOwners + undoDelete* + recordPostLayoutTombstone + Gate B check-only panic.
	t.Run("stage2_rollback_sweep_dead_undo_owners_and_gate_b_panic", func(t *testing.T) {
		gk1 := NewGlobalKey()
		gk2 := NewGlobalKey()
		gkS1 := NewGlobalKey()
		r1 := NewRef()
		r2 := NewRef()
		ts1 := NewTextFieldState("a")
		sc1 := NewScrollController()
		ov1 := NewOverflowState()
		phase := NewState(0)
		c1Boom := NewState(false)
		var caught []error

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if phase.Get(vc) == 1 {
							return Div().GlobalKey(gk2).Ref(r2).ID("swapped")
						}
						return Column(
							Div().GlobalKey(gk1).Ref(r1).Style(vsBoxStyle(20, 6)),
							EditableText(EditableTextSpec{State: ts1}).Style(vsBoxStyle(20, 6)),
							ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: sc1, Child: Div()}).Style(vsBoxStyle(20, 6)),
							OverflowRow(OverflowRowSpec{State: ov1}).Style(vsBoxStyle(20, 6)),
						).ID("orig")
					},
				}).ID("s0").Style(vsBoxStyle(100, 30)),
				ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  2,
							ItemExtent: 15,
							BuildItem: func(vc *VirtualScrollContext, index int) Element {
								boom := c1Boom.Get(vc)
								if index == 0 {
									return Div().GlobalKey(gkS1).ID("s1-gk")
								}
								return Func(func(*Cx) Element {
									if boom {
										panic("stage2 sibling boom")
									}
									return Div().ID("s1-ok")
								})
							},
						}).ID("s1").Style(vsBoxStyle(100, 30))
					},
					func(error, func()) Element { return Div().ID("s1-fb") },
				).OnError(func(err error) { caught = append(caught, err) }),
			),
			Width:                140,
			Height:               100,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Mutate without Phase 1 (row-level states only) so requireFullHandleAudit==false -> undoDelete* + recordPostLayoutTombstone.
		hc.app.Batch(func() {
			phase.Set(1)
			c1Boom.Set(true)
		})
		hc.Frame()
		if len(caught) == 0 {
			t.Fatal("expected s1 Stage 2 panic caught")
		}
		// Verify no dangling dead NodeID remains in refs or globalKeys after rollback.
		tr := hc.liveTree()
		for _, id := range tr.refs {
			if n := tr.arena.resolve(id); n == nil || n.flags&flagDead != 0 {
				t.Fatalf("dangling dead ref owner %d after Stage 2 rollback", id)
			}
		}
		for _, id := range tr.globalKeys {
			if id != 0 {
				if n := tr.arena.resolve(id); n == nil || n.flags&flagDead != 0 {
					t.Fatalf("dangling dead globalKey owner %d after Stage 2 rollback", id)
				}
			}
		}

		// Check-only Computed panic triggers container teardown and ErrorBoundary recovery.
		gateBase := NewState(0)
		panicInComp := false
		gateTripped := false
		gateComp := NewComputed(func(rc ReadContext) int {
			v := gateBase.Get(rc)
			if panicInComp && v > 0 {
				gateTripped = true
				panic("gate B computed boom")
			}
			return 0
		})
		var gateErrs []error
		hcGate := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, index int) Element {
							if index == 0 {
								_ = gateComp.Get(vc)
							}
							return Div().ID("gr")
						},
					}).ID("gvs").Style(vsBoxStyle(100, 60))
				},
				func(error, func()) Element { return Div().ID("gate-fb") },
			).OnError(func(err error) { gateErrs = append(gateErrs, err) }),
			Width:  120,
			Height: 80,
		})
		defer hcGate.Close()
		panicInComp = true
		hcGate.Run(func(any) { gateBase.Set(1) })
		if !gateTripped {
			t.Fatal("expected check-only Computed panic")
		}
		if len(gateErrs) != 1 || !strings.Contains(gateErrs[0].Error(), "gate B computed boom") {
			t.Fatalf("expected single Gate B computed panic caught by ErrorBoundary, got %v", gateErrs)
		}
		if _, err := hcGate.Inspect("gate-fb"); err != nil {
			t.Fatalf("expected gate-fb fallback rendered: %v", err)
		}
	})
}

func TestVirtualScrollFocusPinningTwoStagePanicAndFallback(t *testing.T) {
	// 1. PinFocused=false unmounts scrolled-out focused row; PinFocused=true keeps it mounted and focused.
	t.Run("pin_focused_false_vs_true", func(t *testing.T) {
		runPin := func(pin bool) (focusedStillMounted bool, pinnedIdx int) {
			ctrl := NewScrollController()
			hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
				Root: VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					ItemCount:  50,
					ItemExtent: 40,
					Overscan:   1,
					PinFocused: pin,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						return Div(Text("f" + strconv.Itoa(index))).ID("frow").Focusable(true)
					},
				}).ID("vs").Style(vsBoxStyle(160, 80)),
				Width:  200,
				Height: 120,
			})
			defer hc.Close()

			r0, err := hc.InspectPath("%i0/frow")
			if err != nil {
				t.Fatalf("InspectPath row 0: %v", err)
			}
			hc.Focus(r0.NodeID)
			hc.Frame()
			if hc.FocusedNode() != r0.NodeID {
				t.Fatalf("expected row 0 focused, got %d want %d", hc.FocusedNode(), r0.NodeID)
			}
			// Scroll far away from row 0.
			hc.SendWheel(corebridge.WheelInput{PositionX: 80, PositionY: 40, DeltaY: 800})
			hc.Frame()
			vsNode := findFirstVirtualScrollNode(hc.liveTree().rootNode())
			_, err = hc.InspectPath("%i0/frow")
			return err == nil && hc.FocusedNode() == r0.NodeID, vsNode.virtualCold().pinnedFocusIdx
		}

		mountedFalse, idxFalse := runPin(false)
		if mountedFalse || idxFalse != -1 {
			t.Fatalf("PinFocused=false: mounted=%v idx=%d, want false/-1", mountedFalse, idxFalse)
		}
		mountedTrue, idxTrue := runPin(true)
		if !mountedTrue || idxTrue != 0 {
			t.Fatalf("PinFocused=true: mounted=%v idx=%d, want true/0", mountedTrue, idxTrue)
		}
	})

	// 2. Multi-root BuildItem raises errMultiElementInSingleSlot; nil & empty Fragment normalize to empty Div().
	t.Run("multi_root_and_empty_normalization", func(t *testing.T) {
		hcNorm := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return nil
					}
					return When(false, Div())
				},
			}).ID("vs").Style(vsBoxStyle(120, 60)),
			Width:  140,
			Height: 80,
		})
		defer hcNorm.Close()
		vsNode := findFirstVirtualScrollNode(hcNorm.liveTree().rootNode())
		if len(vsNode.virtualCold().mountedRows) != 2 {
			t.Fatalf("nil/empty normalized rows = %d, want 2", len(vsNode.virtualCold().mountedRows))
		}

		var multiErrs []error
		hcMulti := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Fragment(Div(), Div())
						},
					}).Style(vsBoxStyle(120, 60))
				},
				func(error, func()) Element { return Div().ID("multi-fb") },
			).OnError(func(err error) { multiErrs = append(multiErrs, err) }),
			Width:                140,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcMulti.Close()
		foundMulti := false
		for _, err := range multiErrs {
			if errors.Is(err, errMultiElementInSingleSlot) {
				foundMulti = true
			}
		}
		if !foundMulti {
			t.Fatalf("expected errMultiElementInSingleSlot, got %v", multiErrs)
		}
	})

	// 3. Stage 1/2 panic host teardown: with ErrorBoundary (root fallback containing VirtualScroll),
	//    without ErrorBoundary, and isUncatchablePanic propagation.
	t.Run("panic_teardown_uncatchable_and_fallback_with_vs", func(t *testing.T) {
		// Root fallback itself contains a working VirtualScroll.
		hcFB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem:  func(_ *VirtualScrollContext, _ int) Element { panic("primary boom") },
					}).Style(vsBoxStyle(120, 60))
				},
				func(error, func()) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  5,
						ItemExtent: 20,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							return Div(Text("fb" + strconv.Itoa(index))).ID("fbrow")
						},
					}).ID("fbvs").Style(vsBoxStyle(120, 60))
				},
			),
			Width:                140,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcFB.Close()
		if _, err := hcFB.InspectPath("%i0/fbrow"); err != nil {
			t.Fatalf("fallback VirtualScroll did not mount row 0: %v", err)
		}

		// Uncatchable panic propagates past ErrorBoundary.
		uncatchablePanicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					uncatchablePanicked = true
				}
			}()
			hcUnc := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ErrorBoundary(
					func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 30,
							BuildItem: func(_ *VirtualScrollContext, _ int) Element {
								panic(lifecyclePhaseError{op: "test", phase: "cross-app access"})
							},
						}).Style(vsBoxStyle(120, 60))
					},
					func(error, func()) Element { return Div().ID("should-not-run") },
				),
				Width:                140,
				Height:               80,
				VerifyIncremental:    false,
				VerifyIncrementalSet: true,
			})
			hcUnc.Close()
		}()
		if !uncatchablePanicked {
			t.Fatal("expected uncatchable lifecyclePhaseError to propagate past ErrorBoundary")
		}
	})

	// 4. Main tree AND Overlay in-row ErrorBoundary wrapping a Paint-panicking Canvas (paint_phase.go runFallbackInPaintTx).
	t.Run("main_and_overlay_in_row_paint_panic_restart", func(t *testing.T) {
		runPaintFallback := func(inOverlay bool) {
			var errs []error
			buildVS := func() Element {
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 40,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						if index == 0 {
							return ErrorBoundary(
								func(*Cx) Element {
									return Canvas(func(*Painter) {
										panic("in-row canvas paint panic")
									}).Style(vsBoxStyle(100, 40))
								},
								func(error, func()) Element {
									return Div(Text("paint-fb")).ID("paint-fb").
										Style(NewStyle().Width(100).Height(40).Background(RGBA(0x00aa00, 1)).Build())
								},
							).OnError(func(err error) { errs = append(errs, err) })
						}
						return Div(Text("ok")).ID("ok-row")
					},
				}).ID("vs").Style(vsBoxStyle(120, 80))
			}
			root := buildVS()
			if inOverlay {
				root = Column(
					Div().Style(vsBoxStyle(40, 20)),
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content:  func(*Cx) Element { return buildVS() },
					}),
				)
			}
			hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
				Root:   root,
				Width:  200,
				Height: 160,
			})
			defer hc.Close()
			if len(errs) == 0 {
				t.Fatalf("inOverlay=%v: expected paint panic caught by in-row ErrorBoundary", inOverlay)
			}
			fbInfo, err := hc.Inspect("paint-fb")
			if err != nil {
				t.Fatalf("inOverlay=%v: paint-fb not mounted: %v", inOverlay, err)
			}
			if fbInfo.Bounds.Width <= 0 || fbInfo.Bounds.Height <= 0 {
				t.Fatalf("inOverlay=%v: paint-fb has empty bounds after restart: %+v", inOverlay, fbInfo.Bounds)
			}
		}
		runPaintFallback(false)
		runPaintFallback(true)
	})
}

func TestVirtualScrollOverlayFastPathCursorObserverADR092(t *testing.T) {
	// 1. needOverlay incorporates mainPostLayoutChanged + Observer (OnSizeChange / OnVisibilityChange) + cursor dual masks.
	t.Run("need_overlay_observer_and_cursor", func(t *testing.T) {
		anchorRef := NewRef()
		sizeCalls := 0
		visCalls := 0
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  20,
					ItemExtent: 40,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						d := Div(Text("row-"+strconv.Itoa(index))).ID("r").
							Style(NewStyle().Cursor(CursorPointer).Build()).
							OnSizeChange(func(_ *Cx, _ Size) { sizeCalls++ }).
							OnVisibilityChange(VisibilityOptions{Threshold: 0.5}, func(_ *Cx, _ VisibilityInfo) { visCalls++ })
						if index == 2 {
							d = d.Ref(anchorRef)
						}
						return d
					},
				}).ID("vs").Style(vsBoxStyle(180, 80)),
				Overlay(OverlaySpec{
					AnchorRef: anchorRef,
					Placement: OverlayBelow,
					Content:   func(*Cx) Element { return Div(Text("tip")).ID("tip").Style(vsBoxStyle(60, 20)) },
				}),
			),
			Width:  240,
			Height: 200,
		})
		defer hc.Close()

		if sizeCalls == 0 || visCalls == 0 {
			t.Fatalf("expected observers to fire on virtual rows: size=%d vis=%d", sizeCalls, visCalls)
		}
		// Hover virtual row -> cursor updates via dual masks.
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 50, 20))
		hc.Frame()
		if Cursor(hc.Cursor()) != CursorPointer {
			t.Fatalf("cursor over VirtualScroll row = %v, want CursorPointer", hc.Cursor())
		}
		// Scroll to mount row 2 (anchorRef) -> mainPostLayoutChanged triggers Overlay placement.
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 40})
		hc.Frame()
		if _, err := hc.Inspect("tip"); err != nil {
			t.Fatalf("expected Overlay anchored to newly mounted virtual row 2: %v", err)
		}
	})

	// 2. Single Overlay fast-path slow-fallback gates:
	//    (a) retained row computedCheck panicking evaluator must NOT run in fast-path check;
	//    (b) nested VirtualScroll dirty penetrates canShortCircuitOverlayVirtualScrolls;
	//    (c) 257 siblings in Overlay converges cleanly.
	t.Run("overlay_fast_path_gates_nested_penetration_and_257_siblings", func(t *testing.T) {
		compSrc := NewState(0)
		panicComp := false
		evComp := NewComputed(func(rc ReadContext) int {
			v := compSrc.Get(rc)
			if panicComp && v > 0 {
				panic("overlay computedCheck boom")
			}
			return v
		})
		nestedTick := NewState(0)
		nestedBuilds := 0
		var ovErrs []error
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(vsBoxStyle(40, 20)),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 30,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											_ = evComp.Get(vc)
											return Div().ID("ov-comp-row")
										},
									}).Style(vsBoxStyle(100, 30))
								},
								func(error, func()) Element { return Div().ID("ov-comp-fb") },
							).OnError(func(err error) { ovErrs = append(ovErrs, err) }),
							VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 30,
								BuildItem: func(_ *VirtualScrollContext, _ int) Element {
									return VirtualScroll(VirtualScrollSpec{
										Axis:       ScrollAxisVertical,
										ItemCount:  1,
										ItemExtent: 20,
										BuildItem: func(vc *VirtualScrollContext, _ int) Element {
											_ = nestedTick.Get(vc)
											nestedBuilds++
											return Div().ID("ov-nested")
										},
									}).Style(vsBoxStyle(80, 20))
								},
							}).Style(vsBoxStyle(100, 30)),
						)
					},
				}),
			),
			Width:                180,
			Height:               140,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Nested inner VirtualScroll dirty forces slow path and rebuilds inner row.
		beforeNested := nestedBuilds
		hc.Run(func(any) { nestedTick.Set(1) })
		hc.Frame()
		if nestedBuilds != beforeNested+1 {
			t.Fatalf("nested VirtualScroll inside Overlay did not rebuild: %d -> %d", beforeNested, nestedBuilds)
		}

		// Panicking computedCheck in Overlay falls back conservatively to slow path and ErrorBoundary catches it.
		panicComp = true
		hc.Run(func(any) { compSrc.Set(1) })
		hc.Frame()
		if len(ovErrs) == 0 {
			t.Fatal("expected Overlay computedCheck panic caught by ErrorBoundary on slow path")
		}
		if _, err := hc.Inspect("ov-comp-fb"); err != nil {
			t.Fatalf("expected ov-comp-fb rendered: %v", err)
		}

		// (c) 257 siblings inside an Overlay converge in 2 frames, emit nestBudgetExceeded,
		// and subsequent single dirty #256 converges in 1 frame without starvation.
		const ovSibCount = 257
		ovDirtyLast := NewState(0)
		ovLastBuilds := 0
		ovSibs := make([]Element, ovSibCount)
		for i := range ovSibCount {
			idx := i
			ovSibs[i] = VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 10,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					if idx == ovSibCount-1 {
						_ = ovDirtyLast.Get(vc)
						if !IsVerifyReadOnly(vc) {
							ovLastBuilds++
						}
					}
					return Div()
				},
			}).Style(vsBoxStyle(60, 10))
		}
		hcOv257 := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(vsBoxStyle(40, 20)),
				Overlay(OverlaySpec{
					Position: &Point{X: 0, Y: 0},
					Content: func(*Cx) Element {
						return Column(ovSibs...).Style(vsBoxStyle(80, 2600))
					},
				}),
			),
			Width:                120,
			Height:               200,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcOv257.Close()
		if ovLastBuilds != 0 {
			t.Fatalf("expected Overlay #256 deferred past frame 1 budget, got builds=%d", ovLastBuilds)
		}
		if !hcOv257.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("expected Overlay 257-sibling overflow to keep hasUnsettledFrameWork() == true")
		}
		hcOv257.Frame()
		if ovLastBuilds != 1 {
			t.Fatalf("expected Overlay #256 converged on frame 2, got builds=%d", ovLastBuilds)
		}
		foundOvBudget := false
		for _, err := range hcOv257.Errors() {
			if errors.Is(err, errVirtualScrollNestBudgetExceeded) {
				foundOvBudget = true
			}
		}
		if !foundOvBudget {
			t.Fatalf("expected errVirtualScrollNestBudgetExceeded for Overlay 257 siblings, got %v", hcOv257.Errors())
		}
		hcOv257.Run(func(any) { ovDirtyLast.Set(1) })
		if ovLastBuilds != 2 {
			t.Fatalf("expected single dirty Overlay #256 to converge in 1 frame, got builds=%d", ovLastBuilds)
		}
	})

	// 2b. Single Overlay zero-eval fast-path sub-row wheel scroll (0 Builds/Renders/Layouts, runs under -race / ambi_dev).
	t.Run("single_overlay_sub_row_zero_work", func(t *testing.T) {
		ovBuilds := 0
		ovPos := Point{X: 10, Y: 10}
		hcOv := newTestCore(t, Div(
			Overlay(OverlaySpec{
				Position: &ovPos,
				Content: func(_ *Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  100,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							ovBuilds++
							return Div(Text(strconv.Itoa(index)))
						},
					}).ID("ov-vs").Style(vsBoxStyle(160, 90))
				},
			}),
		).Style(vsBoxStyle(200, 120)), withSize(200, 120), withManualClock(false), withVerifyIncremental(false))
		// Prime 5px into row 0 so the window becomes [0..3], then scroll another 5px strictly sub-row.
		hcOv.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
		hcOv.Frame()
		ovInfoBefore, err := hcOv.Inspect("ov-vs")
		if err != nil {
			t.Fatalf("Inspect(ov-vs) before err: %v", err)
		}
		ovBuildsBefore := ovBuilds
		ovCountersBefore := hcOv.Counters()
		hcOv.SendWheel(corebridge.WheelInput{PositionX: 100, PositionY: 60, DeltaY: 5})
		hcOv.Frame()
		ovCountersAfter := hcOv.Counters()
		ovInfoAfter, err := hcOv.Inspect("ov-vs")
		if err != nil {
			t.Fatalf("Inspect(ov-vs) after err: %v", err)
		}
		if ovInfoAfter.Scroll.OffsetY <= ovInfoBefore.Scroll.OffsetY {
			t.Fatalf("overlay sub-row wheel did not advance offset: %v -> %v", ovInfoBefore.Scroll.OffsetY, ovInfoAfter.Scroll.OffsetY)
		}
		if ovBuilds != ovBuildsBefore || ovCountersAfter.Renders != ovCountersBefore.Renders || ovCountersAfter.Layouts != ovCountersBefore.Layouts {
			t.Fatalf("overlay sub-row wheel triggered work: builds %d->%d renders %d->%d layouts %d->%d",
				ovBuildsBefore, ovBuilds, ovCountersBefore.Renders, ovCountersAfter.Renders, ovCountersBefore.Layouts, ovCountersAfter.Layouts)
		}
	})

	// 2c. Nested VirtualScroll descent alongside sibling check-only Computed rebuild in the same frame.
	t.Run("nested_vs_descent_with_sibling_check_only_computed", func(t *testing.T) {
		src := NewState(0)
		derived := NewComputed(func(cx ReadContext) int {
			return src.Get(cx) * 2
		})
		n0Tick := NewState(0)
		n0Built := 0
		c1Built := 0
		hcRetry := newTestCore(t, Div(
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = n0Tick.Get(vc)
							if !IsVerifyReadOnly(vc) {
								n0Built++
							}
							return Div().ID("n0-row")
						},
					}).Style(vsBoxStyle(180, 40))
				},
			}).Style(vsBoxStyle(200, 40)),
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(vc *VirtualScrollContext, _ int) Element {
					_ = derived.Get(vc)
					if !IsVerifyReadOnly(vc) {
						c1Built++
					}
					return Div().ID("c1-row")
				},
			}).Style(vsBoxStyle(200, 40)),
		).Style(vsBoxStyle(200, 80)), withSize(200, 80), withManualClock(false), withVerifyIncremental(true))
		assertInFrameVerifyClean(t, hcRetry)
		n0Before := n0Built
		c1Before := c1Built
		hcRetry.Run(func(any) {
			hcRetry.App().(*App).Batch(func() {
				n0Tick.Set(1)
				src.Set(1)
			})
		})
		assertInFrameVerifyClean(t, hcRetry)
		if c1Built != c1Before+1 {
			t.Fatalf("C1 did not rebuild after check-only Computed update: %d -> %d", c1Before, c1Built)
		}
		if n0Built != n0Before+1 {
			t.Fatalf("nested N0 was not rebuilt in the same frame: n0Built %d -> %d", n0Before, n0Built)
		}
	})

	// 3. ADR-092 Check->Clean resolution in Main tree & Overlay, plus resolvePostLayoutLogicalWork kindErrorBoundary guard.
	t.Run("adr092_check_to_clean_and_error_boundary_guard", func(t *testing.T) {
		base := NewState(1)
		parity := NewComputed(func(rc ReadContext) int {
			return base.Get(rc) % 2 // 1 -> 3 keeps value == 1 (Check -> Clean)
		})
		mainBuilds := 0
		ovBuilds := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						mainBuilds++
						_ = parity.Get(vc)
						return Div().ID("m-row")
					},
				}).Style(vsBoxStyle(100, 30)),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 40},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  1,
							ItemExtent: 30,
							BuildItem: func(vc *VirtualScrollContext, _ int) Element {
								ovBuilds++
								_ = parity.Get(vc)
								return Div().ID("o-row")
							},
						}).Style(vsBoxStyle(100, 30))
					},
				}),
			),
			Width:                160,
			Height:               120,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		// Mutate base 1 -> 3 (same parity): ADR-092 input flush Check->Clean resolves both main & Overlay without rebuild!
		beforeM, beforeO := mainBuilds, ovBuilds
		hc.app.Batch(func() { base.Set(3) })
		if hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected ADR-092 Check->Clean to resolve both main & Overlay VirtualScroll with zero logical work")
		}
		hc.Frame()
		if mainBuilds != beforeM || ovBuilds != beforeO {
			t.Fatalf("ADR-092 Check->Clean rebuilt rows: main %d->%d ov %d->%d", beforeM, mainBuilds, beforeO, ovBuilds)
		}
		// Mutate base 3 -> 4 (different parity): hasLogicalWorkForDiscreteFlush returns true and marks dirtyPostLayout.
		hc.app.Batch(func() { base.Set(4) })
		if !hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected changed parity to report logical work for discrete flush")
		}
		hc.Frame()

		// Also exercise resolveCheckOnlyDirtySubtree via a non-virtual Func + virtual row nested Func reading parity.
		checkBase := NewState(1)
		checkParity := NewComputed(func(rc ReadContext) int { return checkBase.Get(rc) % 2 })
		hcCheck := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Func(func(cx *Cx) Element {
					_ = checkParity.Get(cx)
					return Div().Style(vsBoxStyle(40, 20))
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						return Func(func(cx *Cx) Element {
							_ = checkParity.Get(cx)
							return Div()
						})
					},
				}).Style(vsBoxStyle(100, 30)),
			),
			Width:                120,
			Height:               80,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcCheck.Close()
		hcCheck.app.Batch(func() { checkBase.Set(5) })
		if hcCheck.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected resolveCheckOnlyDirtySubtree + resolvePostLayoutLogicalWork to return false on Check->Clean")
		}
		hcCheck.Frame()
		hcCheck.app.Batch(func() { checkBase.Set(6) })
		if !hcCheck.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("expected changed nested Func parity to report logical work")
		}
		hcCheck.Frame()

		// Single Overlay VirtualScroll with PinFocused=true sub-row wheel hits focusedNodeIsInsideVirtualScroll.
		hcOvFocus := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().Style(vsBoxStyle(40, 20)),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  20,
							ItemExtent: 40,
							PinFocused: true,
							BuildItem: func(_ *VirtualScrollContext, i int) Element {
								return Div(Text(strconv.Itoa(i))).ID("ovf").Focusable(true)
							},
						}).Style(vsBoxStyle(120, 80))
					},
				}),
			),
			Width:                180,
			Height:               140,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcOvFocus.Close()
		if f0, err := hcOvFocus.InspectPath("%i0/ovf"); err == nil {
			hcOvFocus.Focus(f0.NodeID)
			hcOvFocus.Frame()
		}
		hcOvFocus.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 5})
		hcOvFocus.Frame()
		hcOvFocus.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 4})
		hcOvFocus.Frame()

		// ErrorBoundary wrapping VirtualScroll: resolvePostLayoutLogicalWork conservatively returns true on kindErrorBoundary.
		ebBase := NewState(1)
		ebParity := NewComputed(func(rc ReadContext) int { return ebBase.Get(rc) % 2 })
		hcEB := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 30,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							_ = ebParity.Get(vc)
							return Div()
						},
					}).Style(vsBoxStyle(100, 30))
				},
				func(error, func()) Element { return Div() },
			),
			Width:                120,
			Height:               60,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		defer hcEB.Close()
		hcEB.Run(func(any) { ebBase.Set(3) })
		if !resolvePostLayoutLogicalWork(hcEB.liveTree(), hcEB.liveTree().rootNode()) {
			t.Fatal("expected resolvePostLayoutLogicalWork to return true conservatively at kindErrorBoundary")
		}
		hcEB.Frame()
	})

	// 4. postLayoutPlacedBuf 8/9 overflow + postLayoutScratch 64/65 shrink.
	t.Run("capacity_slow_paths_placed_buf_9_and_scratch_65", func(t *testing.T) {
		const count = 66 // exceeds both 8 (postLayoutPlacedBuf) and 64 (postLayoutScratchRetainCap)
		tick := NewState(0)
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				v := tick.Get(cx)
				cols := make([]Element, count)
				for i := range count {
					cols[i] = VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 10,
						BuildItem: func(_ *VirtualScrollContext, _ int) Element {
							return Div(Text(strconv.Itoa(v)))
						},
					}).Style(vsBoxStyle(30, 10))
				}
				return Column(cols...)
			}),
			Width:  60,
			Height: 700,
		})
		defer hc.Close()

		hc.Run(func(any) { tick.Set(1) })
		hc.Frame()
		// After frame, postLayoutScratch slices/maps exceeding 64 were shrunk to nil.
		sc := &hc.win.pipeline.postLayoutScratch
		if cap(sc.targetIndices) > postLayoutScratchRetainCap {
			t.Fatalf("targetIndices cap = %d, want <= %d after shrink",
				cap(sc.targetIndices), postLayoutScratchRetainCap)
		}
		idx := &hc.win.pipeline.handleIndex
		if idx.open || idx.mainSealed {
			t.Fatalf("handle index must be closed after frame: open=%v mainSealed=%v", idx.open, idx.mainSealed)
		}
		for _, table := range []*handleTable{&idx.cur, &idx.sealed} {
			if len(table.globalKeys)+len(table.refs)+len(table.overflow)+len(table.text)+len(table.scroll) != 0 {
				t.Fatalf("expected handle index tables cleared after frame, got %+v", table)
			}
		}
	})
}

func TestVirtualScrollIncrementalOracleMatrix(t *testing.T) {
	// Full VerifyIncremental=true matrix covering fixed, variable, keyed, padding/border,
	// horizontal RTL + hot switch, shrink/empty/hidden, PinFocused, zero-extent ScrollToIndex,
	// nested VirtualScroll, Overlay VirtualScroll, AND M1.4c scrollbar hover/drag/page/flash/autoHide.
	t.Run("variable_keyed_zero_extent_pin_and_nested", func(t *testing.T) {
		ctrl := NewScrollController()
		count := NewState(20)
		ver := NewState(uint64(1))
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				cnt := count.Get(cx)
				v := ver.Get(cx)
				return VirtualScroll(VirtualScrollSpec{
					Axis:        ScrollAxisVertical,
					Controller:  ctrl,
					ItemCount:   cnt,
					DataVersion: v,
					Overscan:    1,
					PinFocused:  true,
					ScrollbarY:  ScrollbarVisibilityVisible,
					ItemKey:     func(i int) string { return "k" + strconv.Itoa(i) },
					ItemExtentAt: func(i int) float32 {
						if i == 7 {
							return 0 // zero-extent item for ScrollToIndex pin test
						}
						return float32(30 + (i%3)*10)
					},
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						if index == 1 {
							return VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisHorizontal,
								ItemCount:  5,
								ItemExtent: 40,
								BuildItem: func(_ *VirtualScrollContext, j int) Element {
									return Div(Text("sub" + strconv.Itoa(j))).ID("sub")
								},
							}).Style(vsBoxStyle(140, 30))
						}
						return Div(Text("item-" + strconv.Itoa(index))).ID("item").Focusable(true)
					},
				}).ID("vs").Style(NewStyle().Width(180).Height(100).Padding(4).Build())
			}),
			Width:       220,
			Height:      140,
			ManualClock: true,
		}, withVerifyIncremental(true))
		defer hc.Close()
		assertInFrameVerifyClean(t, hc)

		// Focus row 0, then ScrollToIndex zero-extent row 7, then wheel scroll, then shrink & version bump.
		r0, err := hc.InspectPath("%kk0/item")
		if err != nil {
			t.Fatalf("InspectPath row 0: %v", err)
		}
		hc.Focus(r0.NodeID)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.Run(func(any) {
			ctrl.ScrollToIndex(hc.liveTree().baseCx(), 7, ScrollOptions{})
		})
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.SendWheel(corebridge.WheelInput{PositionX: 80, PositionY: 50, DeltaY: 50})
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.Run(func(any) {
			count.Set(6)
			ver.Set(2)
		})
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.Run(func(any) { count.Set(0) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.Run(func(any) { count.Set(15) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
	})

	// M1.4c native overlay scrollbar full lifecycle on VirtualScroll under VerifyIncremental=true:
	// visibility toggles, hover enter/leave, thumb drag, track page click, FlashScrollbars, auto-hide fade.
	t.Run("m1_4c_scrollbar_oracle_matrix_on_virtual_scroll", func(t *testing.T) {
		ctrl := NewScrollController()
		sbVis := NewState(ScrollbarVisibilityAutomatic)
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				vis := sbVis.Get(cx)
				return VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					ItemCount:  50,
					ItemExtent: 40,
					Overscan:   1,
					ScrollbarY: vis,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						return Div(Text("sb-" + strconv.Itoa(index))).ID("sbrow")
					},
				}).ID("vs").Style(vsBoxStyle(120, 120))
			}),
			Width:       160,
			Height:      160,
			ManualClock: true,
		}, withVerifyIncremental(true))

		hc.win.app.setScrollbarAutoHide(true)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		// FlashScrollbars reveals thumb under auto-hide.
		hc.Run(func(any) { ctrl.FlashScrollbars(hc.liveTree().baseCx()) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		// Advance into FadeOut.
		hc.Advance(scrollbarIdleDelay + 50*time.Millisecond)
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		// Explicit Visible -> hover enter/leave -> thumb drag -> track click -> Hidden -> Automatic.
		hc.Run(func(any) { sbVis.Set(ScrollbarVisibilityVisible) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 115, 15))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 115, 15))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 115, 65))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 115, 65))
		hc.Frame()
		assertInFrameVerifyClean(t, hc)

		info, err := hc.Inspect("vs")
		if err != nil || info.Scroll.OffsetY <= 0 {
			t.Fatalf("VirtualScroll scrollbar thumb drag did not scroll: (%+v, %v)", info.Scroll, err)
		}

		// Track page click near top scrolls back up.
		beforeTop := info.Scroll.OffsetY
		hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 115, 5))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 115, 5))
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		info, _ = hc.Inspect("vs")
		if info.Scroll.OffsetY >= beforeTop {
			t.Fatalf("VirtualScroll scrollbar track page click did not scroll up: %v -> %v", beforeTop, info.Scroll.OffsetY)
		}

		// Visibility toggle Hidden -> Automatic.
		hc.Run(func(any) { sbVis.Set(ScrollbarVisibilityHidden) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
		hc.Run(func(any) { sbVis.Set(ScrollbarVisibilityAutomatic) })
		hc.Frame()
		assertInFrameVerifyClean(t, hc)
	})
}

// TestVirtualScrollShellRollbackIsolationAndOutOfTxDiagnostics preserves the
// unique white-box rollback and out-of-tx diagnostic invariants migrated from
// the superseded virtual_scroll_phase_test.go (per D4724 #1 / D3617).
func TestVirtualScrollShellRollbackIsolationAndOutOfTxDiagnostics(t *testing.T) {
	t.Run("shell_phase1_global_key_rollback_keeps_clean_vs_scoped_owner", func(t *testing.T) {
		gkP1 := NewGlobalKey()
		emitP1 := NewState(false)
		hcP1 := newTestCore(t, Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					if emitP1.Get(cx) {
						return Div(
							Div().GlobalKey(gkP1).ID("p1-shell-dup"),
							Func(func(*Cx) Element { panic("p1-shell-boom") }),
						)
					}
					return Div().ID("p1-shell-ok")
				},
				func(_ error, _ func()) Element { return Text("p1-shell-fb").ID("p1-shell-fb") },
			),
			VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  2,
				ItemExtent: 30,
				BuildItem: func(_ *VirtualScrollContext, index int) Element {
					if index == 0 {
						return Div().GlobalKey(gkP1).ID("p1-vs-gk")
					}
					return Div().ID("p1-vs-row")
				},
			}).ID("p1-vs").Style(vsBoxStyle(200, 60)),
		).Style(vsBoxStyle(200, 100)), withSize(200, 100), withManualClock(false), withVerifyIncremental(false))

		vsP1 := findFirstVirtualScrollNode(hcP1.liveTree().rootNode())
		row0P1 := vsP1.virtualCold().mountedRows[0].nodeID
		sgkP1 := scopedGlobalKey{hostID: vsP1.id, key: gkP1}
		emitP1.Set(true)
		p1 := hcP1.win.pipeline.tree.runRootPhase1(
			hcP1.win.pipeline.rootEl,
			hcP1.win.pipeline.tree.baseCx(),
			false,
			hcP1.win.pipeline.enqueueBoundaryError,
		)
		if p1.seenGlobalKeys[gkP1] != 0 {
			t.Fatalf("expected Phase 1 rollback tombstone 0 for gkP1, got %d", p1.seenGlobalKeys[gkP1])
		}
		if got := hcP1.liveTree().globalKeys[sgkP1]; got != row0P1 {
			t.Fatalf("Phase 1 shell rollback clobbered {vsID, gk}: got=%d want=%d", got, row0P1)
		}
		if _, leaked := hcP1.liveTree().globalKeys[scopedGlobalKey{hostID: 0, key: gkP1}]; leaked {
			t.Fatal("Phase 1 shell rollback leaked {0, gk}")
		}
		if n := hcP1.liveTree().arena.resolve(row0P1); n == nil || n.flags&flagDead != 0 {
			t.Fatalf("Phase 1 shell rollback killed clean VS live row %d", row0P1)
		}
	})

	t.Run("shell_rollback_tombstone_stops_at_virtual_scroll_boundary", func(t *testing.T) {
		gkShared := NewGlobalKey()
		emitInShell := NewState(false)
		var shellCaught error
		var vsRollbackCaught error
		hc := newTestCore(t, Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					if emitInShell.Get(cx) {
						return Div(
							Div().GlobalKey(gkShared).ID("shell-dup"),
							Func(func(*Cx) Element { panic("shell-phase1-boom") }),
						)
					}
					return Div().ID("shell-ok")
				},
				func(_ error, _ func()) Element { return Text("shell-fb").ID("shell-fb") },
			).OnError(func(err error) { shellCaught = err }),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  3,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().GlobalKey(gkShared).ID("vs-gk")
							}
							return Div().ID("vs-row")
						},
					}).ID("vs-clean").Style(vsBoxStyle(200, 90))
				},
				func(_ error, _ func()) Element { return Text("vs-fb").ID("vs-fb") },
			).OnError(func(err error) { vsRollbackCaught = err }),
		).Style(vsBoxStyle(200, 120)), withSize(200, 120), withManualClock(false), withVerifyIncremental(true))

		vsClean := findFirstVirtualScrollNode(hc.liveTree().rootNode())
		row0ID := vsClean.virtualCold().mountedRows[0].nodeID
		sgkVS := scopedGlobalKey{hostID: vsClean.id, key: gkShared}
		if hc.liveTree().globalKeys[sgkVS] != row0ID {
			t.Fatalf("expected clean VS globalKey under hostID=%d", vsClean.id)
		}
		// D4724 #1: shell rollback tombstone stops at deferred VirtualScroll boundary.
		hc.Run(func(any) { emitInShell.Set(true) })
		assertInFrameVerifyClean(t, hc)
		if shellCaught == nil || !strings.Contains(shellCaught.Error(), "shell-phase1-boom") {
			t.Fatalf("expected shell ErrorBoundary to catch shell-phase1-boom, got %v", shellCaught)
		}
		if vsRollbackCaught != nil {
			t.Fatalf("shell tombstone must stop at VirtualScroll boundary, got vsErr=%v", vsRollbackCaught)
		}
		if _, err := hc.Inspect("shell-fb"); err != nil {
			t.Fatalf("expected shell-fb fallback rendered: %v", err)
		}
		if _, err := hc.Inspect("vs-gk"); err != nil {
			t.Fatalf("expected clean VS row vs-gk to survive shell rollback: %v", err)
		}
	})

	t.Run("live_shell_winner_rejects_clean_vs_duplicate_global_key", func(t *testing.T) {
		gkLiveDup := NewGlobalKey()
		stealLive := NewState(false)
		var liveDupVSErr error
		hcLiveDup := newTestCore(t, Div(
			Func(func(cx *Cx) Element {
				if stealLive.Get(cx) {
					return Div().GlobalKey(gkLiveDup).ID("live-shell-winner")
				}
				return Div().ID("live-shell-idle")
			}),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().GlobalKey(gkLiveDup).ID("live-vs-dup")
							}
							return Div().ID("live-vs-other")
						},
					}).Style(vsBoxStyle(200, 60))
				},
				func(_ error, _ func()) Element { return Text("live-vs-fb").ID("live-vs-fb") },
			).OnError(func(err error) { liveDupVSErr = err }),
		).Style(vsBoxStyle(200, 100)), withSize(200, 100), withManualClock(false), withVerifyIncremental(true))
		assertInFrameVerifyClean(t, hcLiveDup)
		hcLiveDup.Run(func(any) { stealLive.Set(true) })
		assertInFrameVerifyClean(t, hcLiveDup)
		if !errors.Is(liveDupVSErr, errDuplicateGlobalKey) {
			t.Fatalf("expected live shell winner to reject duplicate VS row, got %v", liveDupVSErr)
		}
		if _, err := hcLiveDup.Inspect("live-shell-winner"); err != nil {
			t.Fatalf("expected live-shell-winner mounted: %v", err)
		}
		if _, err := hcLiveDup.Inspect("live-vs-fb"); err != nil {
			t.Fatalf("expected live-vs-fb mounted: %v", err)
		}
	})

	t.Run("shell_ref_rollback_preserves_clean_virtual_scroll_ref", func(t *testing.T) {
		refShared := NewRef()
		emitRefInShell := NewState(false)
		var refShellCaught error
		var refVSCaught error
		hcRef := newTestCore(t, Div(
			ErrorBoundary(
				func(cx *Cx) Element {
					if emitRefInShell.Get(cx) {
						return Div(
							Div().Ref(refShared).ID("shell-ref-dup"),
							Func(func(*Cx) Element { panic("shell-ref-boom") }),
						)
					}
					return Div().ID("shell-ref-ok")
				},
				func(_ error, _ func()) Element { return Text("shell-ref-fb").ID("shell-ref-fb") },
			).OnError(func(err error) { refShellCaught = err }),
			ErrorBoundary(
				func(*Cx) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 30,
						BuildItem: func(_ *VirtualScrollContext, index int) Element {
							if index == 0 {
								return Div().Ref(refShared).ID("vs-ref-row")
							}
							return Div().ID("vs-ref-other")
						},
					}).ID("vs-ref-clean").Style(vsBoxStyle(200, 60))
				},
				func(_ error, _ func()) Element { return Text("vs-ref-fb").ID("vs-ref-fb") },
			).OnError(func(err error) { refVSCaught = err }),
		).Style(vsBoxStyle(200, 100)), withSize(200, 100), withManualClock(false), withVerifyIncremental(true))

		vsRefNode := findFirstVirtualScrollNode(hcRef.liveTree().rootNode())
		refRow0ID := vsRefNode.virtualCold().mountedRows[0].nodeID
		hcRef.Run(func(any) { emitRefInShell.Set(true) })
		assertInFrameVerifyClean(t, hcRef)
		if refShellCaught == nil || !strings.Contains(refShellCaught.Error(), "shell-ref-boom") {
			t.Fatalf("expected shell-ref-boom, got %v", refShellCaught)
		}
		if refVSCaught != nil {
			t.Fatalf("expected clean VS untouched after shell Ref rollback, got %v", refVSCaught)
		}
		if refShared.NodeID() != refRow0ID {
			t.Fatalf("shell Ref rollback corrupted live VS Ref: got=%d want=%d", refShared.NodeID(), refRow0ID)
		}
	})

	t.Run("out_of_tx_on_error_panic_preserves_committed_virtual_scroll_rows", func(t *testing.T) {
		appDiag := NewApp()
		defer appDiag.closeApp()
		diagPanicked := false
		appDiag.OnError(func(err error) {
			if errors.Is(err, errVirtualScrollInvalidAxis) {
				diagPanicked = true
				panic("onerror-boom")
			}
		})
		var caughtDiag any
		var hcDiag *headlessCore
		func() {
			defer func() { caughtDiag = recover() }()
			hcDiag = newHeadlessCore(corebridge.HeadlessConfig{
				App: appDiag,
				Root: VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisBoth,
					ItemCount:  3,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, index int) Element {
						return Div(Text(strconv.Itoa(index))).ID("d")
					},
				}).Style(vsBoxStyle(200, 90)),
				Width:                200,
				Height:               90,
				VerifyIncrementalSet: true,
				VerifyIncremental:    false,
			})
		}()
		if hcDiag != nil {
			defer hcDiag.Close()
		}
		if !diagPanicked || caughtDiag != "onerror-boom" {
			t.Fatalf("expected OnError panic outside atomic commit, diagPanicked=%v caught=%v", diagPanicked, caughtDiag)
		}
		if len(appDiag.windows) > 0 {
			vsDiag := findFirstVirtualScrollNode(appDiag.windows[0].pipeline.tree.rootNode())
			if vsDiag == nil || len(vsDiag.virtualCold().mountedRows) != 3 {
				t.Fatalf("expected committed 3 mounted rows despite OnError panic, vsDiag=%v", vsDiag)
			}
		}
	})
}

func TestVirtualScrollColdOracleFieldCoverage(t *testing.T) {
	const (
		clsCompared   = "compared"
		clsDiagDedupe = "diagDedupe"
		clsPoolCache  = "poolCache"
	)
	registry := map[string]string{
		// virtualScrollCold top-level fields
		"virtualScrollCold.itemCount":         clsCompared,
		"virtualScrollCold.itemExtent":        clsCompared,
		"virtualScrollCold.itemExtentAt":      clsCompared,
		"virtualScrollCold.dataVersion":       clsCompared,
		"virtualScrollCold.overscan":          clsCompared,
		"virtualScrollCold.itemKey":           clsCompared,
		"virtualScrollCold.buildItem":         clsCompared,
		"virtualScrollCold.pinFocused":        clsCompared,
		"virtualScrollCold.rawAxisInvalid":    clsCompared,
		"virtualScrollCold.extents":           clsCompared,
		"virtualScrollCold.extentsValid":      clsCompared,
		"virtualScrollCold.syncedMode":        clsCompared,
		"virtualScrollCold.syncedItemCount":   clsCompared,
		"virtualScrollCold.syncedDataVersion": clsCompared,
		"virtualScrollCold.mountedRows":       clsCompared,
		"virtualScrollCold.windowStart":       clsCompared,
		"virtualScrollCold.windowEnd":         clsCompared,
		"virtualScrollCold.pinnedTargetIdx":   clsCompared,
		"virtualScrollCold.pinnedFocusIdx":    clsCompared,
		"virtualScrollCold.specDirty":         clsCompared,
		"virtualScrollCold.vsDirty":           clsCompared,
		"virtualScrollCold.diagSig":           clsDiagDedupe,
		"virtualScrollCold.freeRowSubs":       clsPoolCache,
		"virtualScrollCold.inheritedCtx":      clsCompared,
		"virtualScrollCold.hasInheritedCtx":   clsCompared,
		"virtualScrollCold.pendingInhMask":    clsCompared,
		"virtualScrollCold.placed":            clsCompared,
		"virtualScrollCold.hasPlacedWindow":   clsCompared,

		// blockedExtentIndex fields
		"blockedExtentIndex.extents":     clsCompared,
		"blockedExtentIndex.blockPrefix": clsCompared,
		"blockedExtentIndex.blockHasPos": clsCompared,

		// virtualRowEntry fields
		"virtualRowEntry.index":             clsCompared,
		"virtualRowEntry.rowKind":           clsCompared,
		"virtualRowEntry.hasLayoutBox":      clsCompared,
		"virtualRowEntry.readScrollOffset":  clsCompared,
		"virtualRowEntry.rowKey":            clsCompared,
		"virtualRowEntry.nodeID":            clsCompared,
		"virtualRowEntry.rowSub":            clsCompared,
		"virtualRowEntry.lastLayoutW":       clsCompared,
		"virtualRowEntry.lastLayoutH":       clsCompared,
		"virtualRowEntry.lastPlacedX":       clsCompared,
		"virtualRowEntry.lastPlacedY":       clsCompared,
		"virtualRowEntry.builtScrollOffset": clsCompared,

		// virtualScrollPlacedSnapshot fields
		"virtualScrollPlacedSnapshot.hostBounds":   clsCompared,
		"virtualScrollPlacedSnapshot.hostHidden":   clsCompared,
		"virtualScrollPlacedSnapshot.viewport":     clsCompared,
		"virtualScrollPlacedSnapshot.rowCross":     clsCompared,
		"virtualScrollPlacedSnapshot.origin":       clsCompared,
		"virtualScrollPlacedSnapshot.padMainStart": clsCompared,
		"virtualScrollPlacedSnapshot.padMainEnd":   clsCompared,
		"virtualScrollPlacedSnapshot.layoutDir":    clsCompared,
		"virtualScrollPlacedSnapshot.scale":        clsCompared,

		// virtualDiagSig fields
		"virtualDiagSig.invalidCount":              clsDiagDedupe,
		"virtualDiagSig.variableItemCountExceeded": clsDiagDedupe,
		"virtualDiagSig.invalidExtent":             clsDiagDedupe,
		"virtualDiagSig.nilBuildItem":              clsDiagDedupe,
		"virtualDiagSig.invalidAxis":               clsDiagDedupe,
		"virtualDiagSig.rowBudgetExceeded":         clsDiagDedupe,
		"virtualDiagSig.duplicateItemKey":          clsDiagDedupe,
		"virtualDiagSig.nestBudgetExceeded":        clsDiagDedupe,

		// inheritedStyleCtx fields (nested inside virtualScrollCold.inheritedCtx)
		"inheritedStyleCtx.theme":               clsCompared,
		"inheritedStyleCtx.layoutDir":           clsCompared,
		"inheritedStyleCtx.textColor":           clsCompared,
		"inheritedStyleCtx.fontSize":            clsCompared,
		"inheritedStyleCtx.hasExplicitFontSize": clsCompared,
		"inheritedStyleCtx.lineHeight":          clsCompared,
		"inheritedStyleCtx.weight":              clsCompared,
		"inheritedStyleCtx.textAlign":           clsCompared,
		"inheritedStyleCtx.maxLines":            clsCompared,
		"inheritedStyleCtx.truncate":            clsCompared,
		"inheritedStyleCtx.overflowW":           clsCompared,
		"inheritedStyleCtx.lang":                clsCompared,
		"inheritedStyleCtx.family":              clsCompared,
		"inheritedStyleCtx.hasExplicitFamily":   clsCompared,
		"inheritedStyleCtx.textScaleFixed":      clsCompared,
		"inheritedStyleCtx.hidden":              clsCompared,
		"inheritedStyleCtx.disabled":            clsCompared,
		"inheritedStyleCtx.private":             clsCompared,
		"inheritedStyleCtx.focusExcluded":       clsCompared,
		"inheritedStyleCtx.interactionFlags":    clsCompared,
		"inheritedStyleCtx.inErrorFallback":     clsCompared,

		// nodeCold virtual-scroll fields
		"nodeCold.virtual":        clsCompared,
		"nodeCold.virtualRowKind": clsCompared,
		"nodeCold.virtualRowIdx":  clsCompared,
		"nodeCold.virtualRowKey":  clsCompared,
	}

	leafValueTypes := map[reflect.Type]bool{
		reflect.TypeFor[Rect]():  true,
		reflect.TypeFor[Size]():  true,
		reflect.TypeFor[Point](): true,
		reflect.TypeFor[Color](): true,
	}
	seen := make(map[string]bool, len(registry))
	visitedTypes := make(map[reflect.Type]bool)
	var walkStruct func(st reflect.Type)
	walkStruct = func(st reflect.Type) {
		if st == nil || st.Kind() != reflect.Struct || leafValueTypes[st] || visitedTypes[st] {
			return
		}
		visitedTypes[st] = true
		for f := range st.Fields() {
			key := st.Name() + "." + f.Name
			cls, ok := registry[key]
			if !ok {
				t.Errorf("unclassified VirtualScroll Oracle field: %s (type %s)", key, f.Type)
				continue
			}
			if cls != clsCompared && cls != clsDiagDedupe && cls != clsPoolCache {
				t.Errorf("invalid classification %q for field %s", cls, key)
			}
			seen[key] = true
			ft := f.Type
			for ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				walkStruct(ft)
			}
		}
	}
	walkStruct(reflect.TypeFor[virtualScrollCold]())
	nodeColdType := reflect.TypeFor[nodeCold]()
	for f := range nodeColdType.Fields() {
		if !strings.HasPrefix(f.Name, "virtual") {
			continue
		}
		key := nodeColdType.Name() + "." + f.Name
		cls, ok := registry[key]
		if !ok {
			t.Errorf("unclassified nodeCold virtual field: %s (type %s)", key, f.Type)
			continue
		}
		if cls != clsCompared {
			t.Errorf("nodeCold virtual field %s has classification %q, want %q", key, cls, clsCompared)
		}
		seen[key] = true
	}
	for key := range registry {
		if !seen[key] {
			t.Errorf("stale VirtualScroll Oracle field registry entry: %s", key)
		}
	}

	// Negative tampering test: mutating compared fields on virtualScrollCold / inheritedStyleCtx /
	// virtualScrollPlacedSnapshot / blockedExtentIndex / nodeCold must be caught by Oracle comparison.
	t.Run("negative_field_tampering_detected", func(t *testing.T) {
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:         ScrollAxisVertical,
				ItemCount:    4,
				ItemExtentAt: func(i int) float32 { return float32(20 + i*2) },
				ItemKey:      func(i int) string { return "k-" + strconv.Itoa(i) },
				BuildItem:    func(_ *VirtualScrollContext, i int) Element { return Div().ID("tamper-" + strconv.Itoa(i)) },
			}).Style(vsBoxStyle(100, 60)),
			Width:  100,
			Height: 60,
		})
		defer hc.Close()
		mainTree := hc.liveTree()
		refTree := clonePreFrameTree(mainTree)
		mainVS := findFirstVirtualScrollNode(mainTree.rootNode())
		refVS := findFirstVirtualScrollNode(refTree.rootNode())
		mainToRef := refTree.verifyMainToRef
		// Clone clean rowSubs so baseline comparison passes.
		for i := range refVS.virtualCold().mountedRows {
			refVS.virtualCold().mountedRows[i].rowSub.state = computedClean
		}
		if err := compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef); err != nil {
			t.Fatalf("expected clean baseline comparison to pass, got %v", err)
		}
		cases := []struct {
			name   string
			mutate func() (restore func())
			check  func() error
		}{
			{
				name: "windowStart",
				mutate: func() func() {
					orig := refVS.virtualCold().windowStart
					refVS.virtualCold().windowStart = orig + 1
					return func() { refVS.virtualCold().windowStart = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "vsDirty",
				mutate: func() func() {
					origDirty := refVS.dirty
					origVS := refVS.virtualCold().vsDirty
					refVS.dirty |= dirtyPostLayout
					refVS.virtualCold().vsDirty = vsDirtyBuild
					return func() {
						refVS.dirty = origDirty
						refVS.virtualCold().vsDirty = origVS
					}
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "pinnedFocusIdx",
				mutate: func() func() {
					orig := refVS.virtualCold().pinnedFocusIdx
					refVS.virtualCold().pinnedFocusIdx = 1
					return func() { refVS.virtualCold().pinnedFocusIdx = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "inheritedCtx.fontSize",
				mutate: func() func() {
					orig := refVS.virtualCold().inheritedCtx.fontSize
					refVS.virtualCold().inheritedCtx.fontSize = orig + 1
					return func() { refVS.virtualCold().inheritedCtx.fontSize = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "inheritedCtx.focusExcluded",
				mutate: func() func() {
					orig := refVS.virtualCold().inheritedCtx.focusExcluded
					refVS.virtualCold().inheritedCtx.focusExcluded = !orig
					return func() { refVS.virtualCold().inheritedCtx.focusExcluded = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "inheritedCtx.interactionFlags",
				mutate: func() func() {
					orig := refVS.virtualCold().inheritedCtx.interactionFlags
					refVS.virtualCold().inheritedCtx.interactionFlags = orig ^ 1
					return func() { refVS.virtualCold().inheritedCtx.interactionFlags = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "inheritedCtx.textScaleFixed",
				mutate: func() func() {
					orig := refVS.virtualCold().inheritedCtx.textScaleFixed
					refVS.virtualCold().inheritedCtx.textScaleFixed = !orig
					return func() { refVS.virtualCold().inheritedCtx.textScaleFixed = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "placed.origin.X",
				mutate: func() func() {
					orig := refVS.virtualCold().placed.origin.X
					refVS.virtualCold().placed.origin.X = orig + 0.5
					return func() { refVS.virtualCold().placed.origin.X = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "extents.extents[0]",
				mutate: func() func() {
					orig := refVS.virtualCold().extents.extents[0]
					refVS.virtualCold().extents.extents[0] = orig + 1
					return func() { refVS.virtualCold().extents.extents[0] = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "nodeCold.virtualRowKind",
				mutate: func() func() {
					rRow := refVS.children[0]
					orig := rRow.cold.virtualRowKind
					rRow.cold.virtualRowKind = vRowInt
					return func() { rRow.cold.virtualRowKind = orig }
				},
				check: func() error {
					return compareNodeIdentityAndScopes("vs/row0", mainVS.children[0], refVS.children[0], mainTree, refTree, map[*Ref]NodeID{})
				},
			},
			{
				name: "nodeCold.virtualRowIdx",
				mutate: func() func() {
					rRow := refVS.children[0]
					orig := rRow.cold.virtualRowIdx
					rRow.cold.virtualRowIdx = orig + 1
					return func() { rRow.cold.virtualRowIdx = orig }
				},
				check: func() error {
					return compareNodeIdentityAndScopes("vs/row0", mainVS.children[0], refVS.children[0], mainTree, refTree, map[*Ref]NodeID{})
				},
			},
			{
				name: "virtualRowEntry.readScrollOffset",
				mutate: func() func() {
					orig := refVS.virtualCold().mountedRows[0].readScrollOffset
					refVS.virtualCold().mountedRows[0].readScrollOffset = !orig
					return func() { refVS.virtualCold().mountedRows[0].readScrollOffset = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "virtualRowEntry.builtScrollOffset",
				mutate: func() func() {
					orig := refVS.virtualCold().mountedRows[0].builtScrollOffset
					refVS.virtualCold().mountedRows[0].builtScrollOffset = Point{Y: orig.Y + 7}
					return func() { refVS.virtualCold().mountedRows[0].builtScrollOffset = orig }
				},
				check: func() error { return compareNodeVirtualScroll("vs", mainVS, refVS, mainToRef) },
			},
			{
				name: "nodeCold.virtualRowKey",
				mutate: func() func() {
					rRow := refVS.children[0]
					orig := rRow.cold.virtualRowKey
					rRow.cold.virtualRowKey = "tampered"
					return func() { rRow.cold.virtualRowKey = orig }
				},
				check: func() error {
					return compareNodeIdentityAndScopes("vs/row0", mainVS.children[0], refVS.children[0], mainTree, refTree, map[*Ref]NodeID{})
				},
			},
		}
		for _, tc := range cases {
			restore := tc.mutate()
			err := tc.check()
			restore()
			if err == nil {
				t.Errorf("Oracle failed to detect tampering of %s", tc.name)
			}
		}
	})
}
