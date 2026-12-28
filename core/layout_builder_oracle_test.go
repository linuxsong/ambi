package core

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
)

func countMatchingErrors(errs []error, target error) int {
	total := 0
	for _, err := range errs {
		if errors.Is(err, target) {
			total++
		}
	}
	return total
}

type lbEnvComp struct {
	state  *State[int]
	envKey EnvironmentKey[string]
	id     string
	builds *int
	last   *string
}

func (comp *lbEnvComp) Build(cx *Cx) Element {
	val := comp.state.Get(cx)
	envVal := ReadEnvironment(cx, comp.envKey)
	if !IsVerifyReadOnly(cx) {
		if comp.builds != nil {
			*comp.builds++
		}
		if comp.last != nil {
			*comp.last = fmt.Sprintf("%s:%d", envVal, val)
		}
	}
	return Div().ID(comp.id).Style(NewStyle().Width(30).Height(18).Build())
}

func TestLayoutBuilderHiddenCollapsedAndPausedPath2Oracle(t *testing.T) {
	t.Run("first-frame hidden and toggle hidden preserve hasBuilt and lastConstraints", func(t *testing.T) {
		hidden := NewState(true)
		buildCount := 0
		var lastSeen BoxConstraints
		root := Func(func(cx *Cx) Element {
			st := NewStyle().Width(180).Height(60)
			if hidden.Get(cx) {
				st = st.Hidden(true)
			}
			return LayoutBuilder(func(cx *Cx, constraints BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					buildCount++
					lastSeen = constraints
				}
				return Div().ID("hid-child").Style(NewStyle().Width(40).Height(20).Build())
			}).ID("hid-lb").Style(st.Build())
		})

		hc := newLBHeadless(t, root, 300, 120, true)
		if buildCount != 0 {
			t.Fatalf("first-frame hidden LB built %d times, want 0", buildCount)
		}
		lbNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "hid-lb")
		if lbNode.layoutBuilderCold().hasBuilt {
			t.Fatal("first-frame hidden LB must keep hasBuilt=false")
		}

		hc.Run(func(any) { hidden.Set(false) })
		hc.Frame()
		if buildCount != 1 || lastSeen.MinWidth != 180 || lastSeen.MinHeight != 60 {
			t.Fatalf("unhidden LB buildCount=%d constraints=%+v, want 1 / 180x60", buildCount, lastSeen)
		}

		hc.Run(func(any) { hidden.Set(true) })
		hc.Frame()
		if buildCount != 1 {
			t.Fatalf("re-hidden LB unexpectedly rebuilt: buildCount=%d", buildCount)
		}
		lbCold := findNodeByID(hc.win.pipeline.tree.rootNode(), "hid-lb").layoutBuilderCold()
		if !lbCold.hasBuilt || lbCold.lastConstraints != lastSeen {
			t.Fatalf("re-hidden LB lost state: hasBuilt=%v last=%+v want %+v", lbCold.hasBuilt, lbCold.lastConstraints, lastSeen)
		}
	})

	t.Run("soft-paused hidden LB with buildFn cleared to nil unmounts children and detaches handles", func(t *testing.T) {
		hidden := NewState(false)
		useNil := NewState(false)
		childRef := NewRef()
		childGK := NewGlobalKey()
		root := Func(func(cx *Cx) Element {
			st := NewStyle().Width(140).Height(50)
			if hidden.Get(cx) {
				st = st.Hidden(true)
			}
			var buildFn func(*Cx, BoxConstraints) Element
			if !useNil.Get(cx) {
				buildFn = func(*Cx, BoxConstraints) Element {
					return Div().Ref(childRef).GlobalKey(childGK).ID("nil-unmount-child").
						Style(NewStyle().Width(40).Height(20).Build())
				}
			}
			return LayoutBuilder(buildFn).ID("nil-unmount-lb").Style(st.Build())
		})

		hc := newLBHeadless(t, root, 240, 120, true)
		tree := hc.win.pipeline.tree
		if !childRef.NodeID().Valid() {
			t.Fatal("childRef must be valid before hidden nil-unmount")
		}
		lbNode := findNodeByID(tree.rootNode(), "nil-unmount-lb")
		sgk := scopedGlobalKey{hostID: lbNode.id, key: childGK}
		if !tree.globalKeys[sgk].Valid() {
			t.Fatal("childGK must be registered before hidden nil-unmount")
		}

		hc.Run(func(any) {
			hidden.Set(true)
			useNil.Set(true)
		})
		hc.Frame()

		if childRef.NodeID().Valid() {
			t.Fatal("childRef must be detached after soft-paused buildFn->nil unmount")
		}
		if _, ok := tree.globalKeys[sgk]; ok {
			t.Fatal("childGK must be removed after soft-paused buildFn->nil unmount")
		}
		if len(findNodeByID(tree.rootNode(), "nil-unmount-lb").children) != 0 {
			t.Fatal("soft-paused LB must have 0 children after buildFn->nil")
		}
	})

	t.Run("deep LB -> Div -> Div -> Comp hidden and paused Path 2 with WithEnvironment", func(t *testing.T) {
		envKey := NewEnvironmentKey("default")
		hidden := NewState(false)
		envState := NewState("v1")
		innerState := NewState(1)
		lbBuilds := 0
		compBuilds := 0
		lastObserved := ""

		root := Func(func(cx *Cx) Element {
			st := NewStyle().Width(160).Height(60)
			if hidden.Get(cx) {
				st = st.Hidden(true)
			}
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					lbBuilds++
				}
				return Func(func(cx *Cx) Element {
					return WithEnvironment(envKey, envState.Get(cx),
						Div(
							Div(
								Mount(func(*InitContext) *lbEnvComp {
									return &lbEnvComp{
										state:  innerState,
										envKey: envKey,
										id:     "deep-comp",
										builds: &compBuilds,
										last:   &lastObserved,
									}
								}),
							).Style(NewStyle().Width(80).Height(30).Build()),
						).Style(NewStyle().Width(100).Height(40).Build()),
					)
				})
			}).ID("path2-lb").Style(st.Build())
		})

		hc := newLBHeadless(t, root, 260, 120, true)
		if lbBuilds != 1 || compBuilds != 1 || lastObserved != "v1:1" {
			t.Fatalf("initial lbBuilds=%d compBuilds=%d last=%q", lbBuilds, compBuilds, lastObserved)
		}

		hc.Run(func(any) { hidden.Set(true) })
		hc.Frame()
		if lbBuilds != 1 {
			t.Fatalf("hiding LB should not rebuild LB: lbBuilds=%d", lbBuilds)
		}

		hc.Run(func(any) { innerState.Set(2) })
		hc.Frame()
		if lbBuilds != 1 || compBuilds != 2 || lastObserved != "v1:2" {
			t.Fatalf("hidden Path 2 innerState failed: lbBuilds=%d compBuilds=%d last=%q", lbBuilds, compBuilds, lastObserved)
		}

		hc.Run(func(any) { envState.Set("v2") })
		hc.Frame()
		if lbBuilds != 1 || compBuilds != 3 || lastObserved != "v2:2" {
			t.Fatalf("hidden Path 2 WithEnvironment failed: lbBuilds=%d compBuilds=%d last=%q", lbBuilds, compBuilds, lastObserved)
		}
	})

	t.Run("paused Fallback LB executes Path 2 without Path 1", func(t *testing.T) {
		failPaint := NewState(false)
		innerVal := NewState(10)
		fbLBBuilds := 0
		fbCompBuilds := 0
		var fbCompLast string
		envKey := NewEnvironmentKey("fb")

		root := Column(
			Div(
				ErrorBoundary(func(cx *Cx) Element {
					shouldFail := failPaint.Get(cx)
					return Div(
						Canvas(func(*Painter) {
							if shouldFail {
								panic("pause-fb-paint")
							}
						}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build()),
					).Style(NewStyle().Width(0).Height(0).Build())
				}, func(error, func()) Element {
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						if !IsVerifyReadOnly(cx) {
							fbLBBuilds++
						}
						return Div(
							Div(
								Mount(func(*InitContext) *lbEnvComp {
									return &lbEnvComp{
										state:  innerVal,
										envKey: envKey,
										id:     "paused-fb-comp",
										builds: &fbCompBuilds,
										last:   &fbCompLast,
									}
								}),
							),
						).Style(NewStyle().Width(40).Height(20).Build())
					}).ID("paused-fb-lb").Style(NewStyle().Flex1().Build())
				}).ID("paused-fb-eb"),
			).Style(NewStyle().Width(0).Height(0).Build()),
		).Style(NewStyle().Width(200).Height(100).Build())

		hc := newLBHeadless(t, root, 200, 100, true)
		hc.Run(func(any) { failPaint.Set(true) })
		ebNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "paused-fb-eb")
		if ebNode == nil || !ebNode.boundaryCold().fallbackLayoutPaused {
			t.Fatal("expected fallbackLayoutPaused=true at 0x0")
		}
		if fbLBBuilds != 0 {
			t.Fatalf("paused fallback LB must not run Path 1: fbLBBuilds=%d", fbLBBuilds)
		}

		hc.Frame()
		if fbLBBuilds != 0 {
			t.Fatalf("paused fallback LB rebuilt unexpectedly: fbLBBuilds=%d", fbLBBuilds)
		}

		// Also verify Path 2 inside a paused fallback whose LB already mounted deep children:
		// mount at 80x40, pause boundary, then mutate innerVal -> Path 2 updates Comp without Path 1!
		failPaint2 := NewState(false)
		innerVal2 := NewState(1)
		fbLB2Builds := 0
		fbComp2Builds := 0
		var fbComp2Last string
		root2 := Column(
			Div(
				ErrorBoundary(func(cx *Cx) Element {
					shouldFail := failPaint2.Get(cx)
					return Canvas(func(*Painter) {
						if shouldFail {
							panic("pause-fb-p2-paint")
						}
					}).Style(NewStyle().Width(80).Height(40).Build())
				}, func(error, func()) Element {
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						if !IsVerifyReadOnly(cx) {
							fbLB2Builds++
						}
						return Div(
							Div(
								Mount(func(*InitContext) *lbEnvComp {
									return &lbEnvComp{
										state:  innerVal2,
										envKey: envKey,
										id:     "paused-fb-p2-comp",
										builds: &fbComp2Builds,
										last:   &fbComp2Last,
									}
								}),
							),
						).Style(NewStyle().Width(60).Height(30).Build())
					}).ID("paused-fb-p2-lb").Style(NewStyle().Width(80).Height(40).Build())
				}).ID("paused-fb-p2-eb"),
			).Style(NewStyle().Width(80).Height(40).Build()),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc2 := newLBHeadless(t, root2, 200, 100, true)
		hc2.Run(func(any) { failPaint2.Set(true) })
		if fbLB2Builds != 1 || fbComp2Builds != 1 || fbComp2Last != "fb:1" {
			t.Fatalf("initial fb2 builds=%d comp=%d last=%q", fbLB2Builds, fbComp2Builds, fbComp2Last)
		}
		// Hide container so resetFallbackPausedInScope keeps it paused while innerVal2 updates via Path 2.
		ebNode2 := findNodeByID(hc2.win.pipeline.tree.rootNode(), "paused-fb-p2-eb")
		ebNode2.boundaryCold().fallbackLayoutPaused = true
		ebNode2.parentPtr.flags |= flagStyleHidden
		hc2.Run(func(any) { innerVal2.Set(2) })
		if fbLB2Builds != 1 || fbComp2Builds != 2 || fbComp2Last != "fb:2" {
			t.Fatalf("paused fallback Path 2 failed: lb=%d comp=%d last=%q", fbLB2Builds, fbComp2Builds, fbComp2Last)
		}
	})

	t.Run("OverflowRow direct and nested LB collapse and expand with Oracle", func(t *testing.T) {
		directBuilds := 0
		nestedBuilds := 0
		innerCount := NewState(1)
		var nestedCompSeen int
		envKey := NewEnvironmentKey("ovf")

		root := OverflowRow(OverflowRowSpec{
			Items: []OverflowItemSpec{
				{
					Pinned: true,
					Child:  Div().ID("ovf-pin").Style(NewStyle().Width(100).Height(32).Shrink(0).Build()),
				},
				{
					Priority: 2,
					Child: LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						if !IsVerifyReadOnly(cx) {
							directBuilds++
						}
						return Div().ID("ovf-direct-child").Style(NewStyle().Width(60).Height(24).Build())
					}).ID("ovf-direct-lb").Style(NewStyle().Width(80).Height(32).Shrink(0).Build()),
				},
				{
					Priority: 1,
					Child: Div(
						LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if !IsVerifyReadOnly(cx) {
								nestedBuilds++
							}
							return Div(
								Func(func(cx *Cx) Element {
									val := innerCount.Get(cx)
									_ = ReadEnvironment(cx, envKey)
									if !IsVerifyReadOnly(cx) {
										nestedCompSeen = val
									}
									return Div().ID("ovf-nested-leaf").Style(NewStyle().Width(30).Height(20).Build())
								}),
							).Style(NewStyle().Width(50).Height(24).Build())
						}).ID("ovf-nested-lb").Style(NewStyle().Width(60).Height(28).Build()),
					).Style(NewStyle().Width(80).Height(32).Shrink(0).Build()),
				},
			},
			OverflowTrigger: Div().ID("ovf-trigger").Style(NewStyle().Width(24).Height(32).Shrink(0).Build()),
		}).Style(NewStyle().Flex1().Height(40).Build())

		hc := newLBHeadless(t, root, 360, 80, true)
		if directBuilds != 1 || nestedBuilds != 1 || nestedCompSeen != 1 {
			t.Fatalf("wide initial builds direct=%d nested=%d seen=%d", directBuilds, nestedBuilds, nestedCompSeen)
		}

		hc.Resize(130, 80, 1)
		tree := hc.win.pipeline.tree
		directNode := findNodeByID(tree.rootNode(), "ovf-direct-lb")
		nestedNode := findNodeByID(tree.rootNode(), "ovf-nested-lb")
		if directNode.flags&flagCollapsed == 0 || nestedNode.flags&flagCollapsed == 0 {
			t.Fatalf("expected both LBs collapsed at width 130: direct=%v nested=%v",
				directNode.flags&flagCollapsed != 0, nestedNode.flags&flagCollapsed != 0)
		}
		if directBuilds != 1 || nestedBuilds != 1 {
			t.Fatalf("collapsed resize should not invoke buildFn: direct=%d nested=%d", directBuilds, nestedBuilds)
		}

		hc.Run(func(any) { innerCount.Set(7) })
		hc.Frame()
		if nestedBuilds != 1 || nestedCompSeen != 7 {
			t.Fatalf("collapsed nested LB should update inner Func via Path 2 only: nestedBuilds=%d seen=%d", nestedBuilds, nestedCompSeen)
		}

		hc.Resize(360, 80, 1)
		if directNode.flags&flagCollapsed != 0 || nestedNode.flags&flagCollapsed != 0 {
			t.Fatal("expected both LBs uncollapsed after expanding back to 360")
		}
	})
}

func TestLayoutBuilderOverlayFastPathHiddenRootAndFallback(t *testing.T) {
	t.Run("Overlay multi-round LB convergence increments Layouts once and fast-path fallback stays clean", func(t *testing.T) {
		anchorRef := NewRef()
		mainLBState := NewState(0)
		hoverStyle := NewStyle().Width(80).Height(30).Background(RGB(0x222222)).
			Hover(NewStyle().Background(RGB(0x5588cc)).Build()).Build()

		root := Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(60).Height(20).Build()),
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				step := mainLBState.Get(cx)
				return Div().ID("main-ov-lb-child").Style(NewStyle().Width(float32(50 + step*10)).Height(20).Build())
			}).Style(NewStyle().Width(120).Height(30).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Gap:       4,
				Content: func(*Cx) Element {
					return LayoutBuilder(func(_ *Cx, outerC BoxConstraints) Element {
						return LayoutBuilder(func(_ *Cx, innerC BoxConstraints) Element {
							return Div().ID("ov-nested-hover").Style(hoverStyle)
						}).Style(NewStyle().Width(min(outerC.MaxWidth, 120)).Height(40).Build())
					}).ID("ov-outer-lb").Style(NewStyle().Width(140).Height(50).Build())
				},
			}),
		).Style(NewStyle().Width(320).Height(240).Build())

		hc := newLBHeadless(t, root, 320, 240, true)
		pipe := hc.win.pipeline
		if _, err := hc.Inspect("ov-nested-hover"); err != nil {
			t.Fatalf("missing overlay nested LB child: %v", err)
		}

		// Trigger Overlay multi-wave relayout via viewport resize while keeping main unchanged -> single Overlay Layouts++.
		layoutsBefore := pipe.counters.Layouts
		ovNode := findFirstKind(pipe.tree.rootNode(), kindOverlay)
		ovNode.overlayCold().ovDirty |= ovDirtyLayout
		pipe.tree.markOverlaySubDirty(ovNode)
		hc.Frame()
		if gotDelta := pipe.counters.Layouts - layoutsBefore; gotDelta != 1 {
			t.Fatalf("Overlay LB layout delta = %d, want 1", gotDelta)
		}

		// Hover inside Overlay hits fast path without layout when mainPostLayoutChanged == false.
		ovInfo, err := hc.Inspect("ov-nested-hover")
		if err != nil {
			t.Fatalf("inspect ov-nested-hover: %v", err)
		}
		layoutsBeforeHover := pipe.counters.Layouts
		paintsBeforeHover := pipe.counters.Paints
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PointerID: int(MousePointerID),
			PositionX: ovInfo.Bounds.X + 10,
			PositionY: ovInfo.Bounds.Y + 10,
		})
		hc.Frame()
		if pipe.counters.Layouts != layoutsBeforeHover {
			t.Fatalf("Overlay hover unexpectedly ran layout: %d -> %d", layoutsBeforeHover, pipe.counters.Layouts)
		}
		if pipe.counters.Paints != paintsBeforeHover+1 {
			t.Fatalf("Overlay hover did not trigger fast-path paint: %d -> %d", paintsBeforeHover, pipe.counters.Paints)
		}

		// Main LB mutation sets mainPostLayoutChanged -> forces Overlay slow path cleanly.
		hc.Run(func(any) { mainLBState.Set(1) })
		hc.Frame()
		if errs := hc.Errors(); len(errs) != 0 {
			t.Fatalf("unexpected errors after main LB + overlay update: %v", errs)
		}
	})

	t.Run("Overlay LB eviction and rollbackOverlayBuild purge frame and pending ownership maps", func(t *testing.T) {
		aRef1, aRef2 := NewRef(), NewRef()
		sharedRef := NewRef()
		sharedSC := NewScrollController()
		gkOv := NewGlobalKey()
		mode := NewState(0) // 0=ov1 holds handles, 1=ov1 LB evicts & ov2 claims, 2=ov1 panics during reconcileOverlayContent & rolls back
		var caughtOvErr error

		root := Func(func(cx *Cx) Element {
			cur := mode.Get(cx)
			return Column(
				Div().Ref(aRef1).Style(NewStyle().Width(40).Height(20).Build()),
				Div().Ref(aRef2).Style(NewStyle().Width(40).Height(20).Build()),
				ErrorBoundary(func(*Cx) Element {
					return Overlay(OverlaySpec{
						AnchorRef: aRef1,
						Placement: OverlayBelow,
						Content: func(cx *Cx) Element {
							m := mode.Get(cx)
							if m == 2 {
								return Column(
									Div().Ref(sharedRef).GlobalKey(gkOv).Style(NewStyle().Width(20).Height(20).Build()),
									Func(func(*Cx) Element {
										panic("ov1-reconcile-boom")
									}),
								)
							}
							return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
								if mode.Get(cx) == 0 {
									return Column(
										Div().Ref(sharedRef).GlobalKey(gkOv).ID("ov1-holder").Style(NewStyle().Width(40).Height(20).Build()),
										ScrollView(ScrollViewSpec{
											Axis:       ScrollAxisVertical,
											Controller: sharedSC,
											Child:      Div().Style(NewStyle().Width(40).Height(120).Build()),
										}).Style(NewStyle().Width(40).Height(40).Build()),
									).Style(NewStyle().Width(60).Height(70).Build())
								}
								return Div().ID("ov1-empty").Style(NewStyle().Width(30).Height(20).Build())
							}).Style(NewStyle().Width(80).Height(80).Build())
						},
					})
				}, func(err error, _ func()) Element {
					caughtOvErr = err
					return Div().ID("ov1-fb").Style(NewStyle().Width(30).Height(20).Build())
				}),
				Overlay(OverlaySpec{
					AnchorRef: aRef2,
					Placement: OverlayBelow,
					Content: func(cx *Cx) Element {
						if cur >= 1 {
							return Column(
								Div().Ref(sharedRef).ID("ov2-holder").Style(NewStyle().Width(40).Height(20).Build()),
								ScrollView(ScrollViewSpec{
									Axis:       ScrollAxisVertical,
									Controller: sharedSC,
									Child:      Div().Style(NewStyle().Width(40).Height(120).Build()),
								}).Style(NewStyle().Width(40).Height(40).Build()),
							).Style(NewStyle().Width(60).Height(70).Build())
						}
						return Div().ID("ov2-idle").Style(NewStyle().Width(30).Height(20).Build())
					},
				}),
			).Style(NewStyle().Width(300).Height(220).Build())
		})

		hc := newLBHeadless(t, root, 300, 220, true)
		if _, err := hc.Inspect("ov1-holder"); err != nil {
			t.Fatalf("missing ov1-holder: %v", err)
		}

		hc.Run(func(any) { mode.Set(1) })
		hc.Frame()
		if _, err := hc.Inspect("ov2-holder"); err != nil {
			t.Fatalf("ov2-holder should claim evicted handles cleanly: %v", err)
		}
		ov2Node := findNodeByID(hc.win.pipeline.tree.rootNode(), "ov2-holder")
		if sharedRef.NodeID() != ov2Node.id {
			t.Fatalf("sharedRef bound to %v, want ov2-holder %v", sharedRef.NodeID(), ov2Node.id)
		}

		hc.Run(func(any) { mode.Set(2) })
		hc.Frame()
		if caughtOvErr == nil {
			t.Fatal("expected ErrorBoundary to catch ov1-reconcile-boom after rollbackOverlayBuild")
		}
		ov2NodeAfter := findNodeByID(hc.win.pipeline.tree.rootNode(), "ov2-holder")
		if ov2NodeAfter == nil || sharedRef.NodeID() != ov2NodeAfter.id {
			t.Fatalf("rollbackOverlayBuild must preserve ov2 live ownership: ref=%v ov2=%v", sharedRef.NodeID(), ov2NodeAfter)
		}
	})

	t.Run("main tree LB with nil-visRoot Overlay does not overreach", func(t *testing.T) {
		anchorRef := NewRef()
		mainBuilds := 0
		root := Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()),
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					mainBuilds++
				}
				return Div().ID("main-safe-lb").Style(NewStyle().Width(60).Height(20).Build())
			}).Style(NewStyle().Width(100).Height(30).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content:   func(*Cx) Element { return nil },
			}),
		).Style(NewStyle().Width(240).Height(160).Build())

		hc := newLBHeadless(t, root, 240, 160, true)
		if mainBuilds != 1 {
			t.Fatalf("main LB built %d times with empty overlay, want 1", mainBuilds)
		}
		if _, err := hc.Inspect("main-safe-lb"); err != nil {
			t.Fatalf("main-safe-lb missing: %v", err)
		}
	})

	t.Run("100x100 to 0x0 stale layoutID does not falsely unpause and enlarges cleanly", func(t *testing.T) {
		gk := NewGlobalKey()
		boxSize := NewState(float32(100))
		failPaint := NewState(false)
		fbLBBuilds := 0
		sibTick := NewState(0)

		root := Func(func(cx *Cx) Element {
			sz := boxSize.Get(cx)
			tick := sibTick.Get(cx)
			var holder Element
			if !failPaint.Get(cx) {
				holder = Div().GlobalKey(gk).ID("stale-gk-box").Style(NewStyle().Width(100).Height(100).Build())
			}
			return Column(
				Div().Style(NewStyle().Width(float32(20+tick)).Height(10).Build()),
				holder,
				Div(
					ErrorBoundary(func(cx *Cx) Element {
						doFail := failPaint.Get(cx)
						return Div(
							Canvas(func(*Painter) {
								if doFail {
									panic("shrink-zero-boom")
								}
							}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build()),
						).Style(NewStyle().Width(sz).Height(sz).Build())
					}, func(error, func()) Element {
						return Div(
							LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
								if !IsVerifyReadOnly(cx) {
									fbLBBuilds++
								}
								return Div().ID("recovered-lb-child").Style(NewStyle().Width(40).Height(20).Build())
							}).ID("stale-fb-lb").Style(NewStyle().Flex1().Build()),
						).GlobalKey(gk).Style(NewStyle().Flex1().Build())
					}).ID("stale-eb"),
				).Style(NewStyle().Width(sz).Height(sz).Build()),
			).Style(NewStyle().Width(240).Height(240).Build())
		})

		hc := newLBHeadless(t, root, 240, 240, true)
		// Frame 2: shrink to 0x0 and fail in Paint; fallback migrates gk (which had stale 100x100 layoutID).
		hc.Run(func(any) {
			boxSize.Set(0)
			failPaint.Set(true)
		})
		hc.Frame()
		ebNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "stale-eb")
		if !ebNode.boundaryCold().fallbackLayoutPaused {
			t.Fatal("expected fallbackLayoutPaused=true after 100x100 -> 0x0 failure")
		}
		if fbLBBuilds != 0 {
			t.Fatalf("paused fallback LB built %d times at 0x0, want 0", fbLBBuilds)
		}

		// Frame 3: keep 0x0 and trigger a main layout pass -> must NOT falsely unpause!
		hc.Run(func(any) { sibTick.Set(1) })
		hc.Frame()
		if !ebNode.boundaryCold().fallbackLayoutPaused || fbLBBuilds != 0 {
			t.Fatalf("stale 100x100 falsely cleared fallbackLayoutPaused: paused=%v builds=%d",
				ebNode.boundaryCold().fallbackLayoutPaused, fbLBBuilds)
		}

		// Frame 4: enlarge back to 120x120 -> resetFallbackPausedInScope clears pause and LB builds!
		hc.Run(func(any) { boxSize.Set(120) })
		hc.Frame()
		if ebNode.boundaryCold().fallbackLayoutPaused {
			t.Fatal("expected fallbackLayoutPaused=false after enlarging to 120x120")
		}
		if fbLBBuilds != 1 {
			t.Fatalf("expected fallback LB to build once after enlarge, got %d", fbLBBuilds)
		}
	})

	t.Run("double-nested paused Fallback unpauses outer without falsely unpausing inner", func(t *testing.T) {
		outerSize := NewState(float32(0))
		failOuter := NewState(false)
		innerLBBuilds := 0

		root := Func(func(cx *Cx) Element {
			osz := outerSize.Get(cx)
			return Column(
				Div(
					ErrorBoundary(func(cx *Cx) Element {
						doFail := failOuter.Get(cx)
						return Div(
							Canvas(func(*Painter) {
								if doFail {
									panic("outer-zero-boom")
								}
							}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build()),
						).Style(NewStyle().Width(osz).Height(osz).Build())
					}, func(error, func()) Element {
						return Column(
							LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().ID("outer-fb-lb-child").Style(NewStyle().Width(30).Height(16).Build())
							}).ID("outer-fb-lb").Style(NewStyle().Width(60).Height(20).Build()),
							Div(
								ErrorBoundary(func(*Cx) Element {
									return Div(
										Canvas(func(*Painter) {
											panic("inner-zero-boom")
										}).Style(NewStyle().Width(10).Height(10).Shrink(0).Build()),
									).Style(NewStyle().Width(0).Height(0).Build())
								}, func(error, func()) Element {
									return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
										if !IsVerifyReadOnly(cx) {
											innerLBBuilds++
										}
										return Div().ID("inner-fb-lb-child").Style(NewStyle().Width(20).Height(10).Build())
									}).ID("inner-fb-lb").Style(NewStyle().Flex1().Build())
								}).ID("inner-paused-eb"),
							).Style(NewStyle().Width(0).Height(0).Build()),
						).Style(NewStyle().Flex1().Build())
					}).ID("outer-paused-eb"),
				).Style(NewStyle().Width(osz).Height(osz).Build()),
			).Style(NewStyle().Width(240).Height(200).Build())
		})

		hc := newLBHeadless(t, root, 240, 200, true)
		hc.Run(func(any) { failOuter.Set(true) })
		hc.Frame()
		outerEB := findNodeByID(hc.win.pipeline.tree.rootNode(), "outer-paused-eb")
		if !outerEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("outer EB must be paused at 0x0")
		}

		// Enlarge outer to 120x120 -> outer unpauses & inner fails at 0x0 and becomes paused.
		hc.Run(func(any) { outerSize.Set(120) })
		hc.Frame()
		innerEB := findNodeByID(hc.win.pipeline.tree.rootNode(), "inner-paused-eb")
		if outerEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("outer EB should be unpaused at 120x120")
		}
		if innerEB == nil || !innerEB.boundaryCold().failed || !innerEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("inner EB must remain failed and paused at 0x0")
		}
		// Manually re-pause outer and trigger a frame at 120x120 -> resetFallbackPausedInScope unpauses outer & prunes inner!
		outerEB.boundaryCold().fallbackLayoutPaused = true
		hc.Resize(250, 200, 1)
		if outerEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("outer EB should unpause on positive area")
		}
		if !innerEB.boundaryCold().fallbackLayoutPaused || innerLBBuilds != 0 {
			t.Fatalf("inner EB must NOT be falsely unpaused when outer unpauses: paused=%v innerBuilds=%d",
				innerEB.boundaryCold().fallbackLayoutPaused, innerLBBuilds)
		}
	})

	t.Run("collapsed paused Fallback stays paused, retry and ResetKey reset pause, fallback Overlay restarts", func(t *testing.T) {
		// 1) Collapsed ErrorBoundary inside OverflowRow stays paused while IsCollapsed == true.
		failCol := NewState(false)
		colReset := NewState(0)
		var retryFn func()
		colRoot := Func(func(cx *Cx) Element {
			rk := colReset.Get(cx)
			return OverflowRow(OverflowRowSpec{
				Items: []OverflowItemSpec{
					{Pinned: true, Child: Div().Style(NewStyle().Width(120).Height(30).Shrink(0).Build())},
					{
						Priority: 1,
						Child: ErrorBoundary(func(cx *Cx) Element {
							doFail := failCol.Get(cx)
							return Div(
								Canvas(func(*Painter) {
									if doFail {
										panic("col-boom")
									}
								}).Style(NewStyle().Width(10).Height(10).Build()),
							).Style(NewStyle().Width(80).Height(30).Shrink(0).Build())
						}, func(_ error, retry func()) Element {
							if retryFn == nil {
								retryFn = retry
							}
							return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
								return Div().ID("col-fb-child").Style(NewStyle().Width(40).Height(20).Build())
							}).Style(NewStyle().Width(80).Height(30).Shrink(0).Build())
						}).ResetKey(rk).ID("col-eb"),
					},
				},
				OverflowTrigger: Div().Style(NewStyle().Width(24).Height(30).Shrink(0).Build()),
			}).Style(NewStyle().Flex1().Height(40).Build())
		})

		hcCol := newLBHeadless(t, colRoot, 300, 80, true)
		hcCol.Run(func(any) { failCol.Set(true) })
		hcCol.Frame()
		colEB := findNodeByID(hcCol.win.pipeline.tree.rootNode(), "col-eb")
		// Shrink OverflowRow so col-eb is collapsed, mark paused, run layout -> IsCollapsed keeps paused!
		colEB.boundaryCold().fallbackLayoutPaused = true
		hcCol.Resize(140, 80, 1)
		if !colEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("collapsed fallback must keep fallbackLayoutPaused=true")
		}
		// Retry resets fallbackLayoutPaused=false.
		hcCol.Run(func(any) {
			failCol.Set(false)
			retryFn()
		})
		hcCol.Frame()
		if colEB.boundaryCold().failed || colEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("retry() must clear failed and fallbackLayoutPaused")
		}
		// Re-fail and reset via ResetKey.
		hcCol.Resize(300, 80, 1)
		hcCol.Run(func(any) { failCol.Set(true) })
		hcCol.Frame()
		colEB.boundaryCold().fallbackLayoutPaused = true
		hcCol.Run(func(any) {
			failCol.Set(false)
			colReset.Set(1)
		})
		hcCol.Frame()
		if colEB.boundaryCold().failed || colEB.boundaryCold().fallbackLayoutPaused {
			t.Fatal("ResetKey change must clear failed and fallbackLayoutPaused")
		}

		// 2) Fallback LB building an Overlay triggers errOverlayTopologyRestart and mounts Overlay cleanly.
		anchorRef := NewRef()
		failOv := NewState(false)
		ovRoot := Column(
			Div().Ref(anchorRef).Style(NewStyle().Width(50).Height(20).Build()),
			ErrorBoundary(func(cx *Cx) Element {
				doFail := failOv.Get(cx)
				return Canvas(func(*Painter) {
					if doFail {
						panic("fb-build-overlay-boom")
					}
				}).Style(NewStyle().Width(80).Height(40).Build())
			}, func(error, func()) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Column(
						Div().ID("fb-ov-body").Style(NewStyle().Width(40).Height(20).Build()),
						Overlay(OverlaySpec{
							AnchorRef: anchorRef,
							Placement: OverlayBelow,
							Content: func(*Cx) Element {
								return Div().ID("fb-ov-panel").Style(NewStyle().Width(60).Height(24).Build())
							},
						}),
					).Style(NewStyle().Width(80).Height(40).Build())
				}).Style(NewStyle().Width(80).Height(40).Build())
			}),
		).Style(NewStyle().Width(240).Height(160).Build())

		hcOv := newLBHeadless(t, ovRoot, 240, 160, true)
		hcOv.Run(func(any) { failOv.Set(true) })
		hcOv.Frame()
		if _, err := hcOv.Inspect("fb-ov-panel"); err != nil {
			t.Fatalf("Overlay mounted by Fallback LB must survive errOverlayTopologyRestart: %v", err)
		}

		// 3) Fatal compErr inside computeFallbackLayoutWithBuilders pauses boundary and wraps double error.
		app := NewApp()
		t.Cleanup(app.closeApp)
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		fatalRoot := ErrorBoundary(
			func(*Cx) Element { return Div().ID("f-body").Style(NewStyle().Width(60).Height(40).Build()) },
			func(error, func()) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().Style(NewStyle().Width(20).Height(20).Build())
				}).Style(NewStyle().Width(60).Height(40).Build())
			},
		).ID("fatal-eb")
		pipe.runSyncFrame(fatalRoot, 100, 80, 1)
		bn := findNodeByID(tree.rootNode(), "fatal-eb")
		if err := pipe.recoverBoundaryTx(bn, errors.New("orig-err"), app.Theme(), tree.effectiveLayoutDir(), seedMainOnly, nil, nil, faultModalCaptureCtx{}); err != nil {
			t.Fatalf("recoverBoundaryTx: %v", err)
		}
		_ = pipe.runStylePhaseScoped(tree.rootNode(), bn, app.Theme(), tree.effectiveLayoutDir(), false, seedMainOnly, nil)
		// Exceed layout depth or inject layout error via invalid scale/NaN-free tree error -> test via direct layout err.
		tree.layout.SetStyle(layout.NodeID(999999), layout.DefaultStyle())
		_, _, fbErr := pipe.computeFallbackLayoutScoped(bn, Rect{Width: 60, Height: 40}, 1, seedMainOnly, nil)
		if fbErr == nil {
			t.Fatal("expected fatal compErr wrapped as double error")
		}
		if !bn.boundaryCold().fallbackLayoutPaused {
			t.Fatal("fatal compErr must set fallbackLayoutPaused=true")
		}
	})
}

func TestLayoutBuilderDiscreteInputCursorAndMigration(t *testing.T) {
	t.Run("main and overlay Check->Clean via resolvePostLayoutLogicalWork and cursor masks", func(t *testing.T) {
		mainRaw := NewState(0)
		mainParity := NewComputed(func(rc ReadContext) int { return mainRaw.Get(rc) % 2 })
		ovRaw := NewState(0)
		ovParity := NewComputed(func(rc ReadContext) int { return ovRaw.Get(rc) % 2 })
		anchorRef := NewRef()

		root := Row(
			Div().Ref(anchorRef).Style(NewStyle().Width(50).Height(20).Build()),
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				p := mainParity.Get(cx)
				cur := CursorDefault
				if p == 1 {
					cur = CursorPointer
				}
				return Div().ID("main-cur-box").Style(NewStyle().Width(80).Height(30).Cursor(cur).Build())
			}).ID("main-check-lb").Style(NewStyle().Width(100).Height(40).Build()),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Gap:       4,
				Content: func(*Cx) Element {
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						p := ovParity.Get(cx)
						cur := CursorDefault
						if p == 1 {
							cur = CursorText
						}
						return Div().ID("ov-cur-box").Style(NewStyle().Width(80).Height(30).Cursor(cur).Build())
					}).ID("ov-check-lb").Style(NewStyle().Width(100).Height(40).Build())
				},
			}),
		).Style(NewStyle().Gap(80).Width(300).Height(200).Build())

		hc := newLBHeadless(t, root, 300, 200, true)
		pipe := hc.win.pipeline

		// Main Check -> Clean: mutate in phaseIdle without flushing frame so we observe pre-flush dirty masks & Check->Clean!
		mainRaw.Set(2)
		if !pipe.hasUncommittedStructureOrThemeForCursor() {
			t.Fatal("expected cursorMainDirtyMask to see dirtyPostLayout/subDirtyPostLayout before flush")
		}
		if hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("main Check->Clean must return false from hasLogicalWorkForDiscreteFlush")
		}

		// Main real change: parity 0 -> 1 -> returns true and updates cursor after frame!
		mainRaw.Set(3)
		if !hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("main real parity change must return true from hasLogicalWorkForDiscreteFlush")
		}
		hc.Frame()
		mainBoxInfo, err := hc.Inspect("main-cur-box")
		if err != nil {
			t.Fatalf("inspect main-cur-box: %v", err)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PointerID: int(MousePointerID),
			PositionX: mainBoxInfo.Bounds.X + 10,
			PositionY: mainBoxInfo.Bounds.Y + 10,
		})
		hc.Frame()
		if hc.win.cursor.committed != CursorPointer {
			t.Fatalf("main LB cursor = %v, want CursorPointer", hc.win.cursor.committed)
		}

		// Overlay Check -> Clean: ovParity stays 0 -> returns false and clears ovDirtyPostLayout!
		ovRaw.Set(4)
		if !pipe.hasActiveOverlayCursorDirty() {
			t.Fatal("expected cursorOvDirtyMask to see ovDirtyPostLayout before flush")
		}
		if hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("overlay Check->Clean must return false from hasLogicalWorkForDiscreteFlush")
		}

		// Overlay real change: ovParity 0 -> 1 -> returns true and updates cursor after frame!
		ovRaw.Set(5)
		if !hc.win.hasLogicalWorkForDiscreteFlush() {
			t.Fatal("overlay real parity change must return true from hasLogicalWorkForDiscreteFlush")
		}
		hc.Frame()
		ovBoxInfo, err := hc.Inspect("ov-cur-box")
		if err != nil {
			t.Fatalf("inspect ov-cur-box: %v", err)
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PointerID: int(MousePointerID),
			PositionX: ovBoxInfo.Bounds.X + 10,
			PositionY: ovBoxInfo.Bounds.Y + 10,
		})
		hc.Frame()
		if hc.win.cursor.committed != CursorText {
			t.Fatalf("overlay LB cursor = %v, want CursorText", hc.win.cursor.committed)
		}

		// Verify resolveCheckOnlyDirtySubtree returns false on kindLayoutBuilder and true on dirtyReconcile.
		lbNode := findNodeByID(pipe.tree.rootNode(), "main-check-lb")
		if resolveCheckOnlyDirtySubtree(pipe.tree, lbNode) {
			t.Fatal("resolveCheckOnlyDirtySubtree must return false for kindLayoutBuilder")
		}
		boxNode := findNodeByID(pipe.tree.rootNode(), "main-cur-box")
		boxNode.dirty |= dirtyReconcile
		if !resolveCheckOnlyDirtySubtree(pipe.tree, boxNode) {
			t.Fatal("resolveCheckOnlyDirtySubtree must return true when dirtyReconcile is set")
		}
		boxNode.dirty &^= dirtyReconcile
	})

	t.Run("WithEnvironment, WithTheme, and keyed Div cross-parent migration drive LB rebuild via dirtyPostLayout", func(t *testing.T) {
		envKey := NewEnvironmentKey("init")
		envState := NewState("alpha")
		darkMode := NewState(false)
		migrateToRight := NewState(false)
		divGK := NewGlobalKey()
		var sawEnv string
		var sawDark bool
		builds := 0

		makeLB := func() Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				eVal := ReadEnvironment(cx, envKey)
				isDark := cx.Theme().Surface == DarkTheme().Surface
				if !IsVerifyReadOnly(cx) {
					builds++
					sawEnv = eVal
					sawDark = isDark
				}
				return Div().ID("env-lb-child").Style(NewStyle().Width(50).Height(20).Build())
			}).Key("stable-lb").Style(NewStyle().Width(90).Height(30).Build())
		}

		root := Func(func(cx *Cx) Element {
			th := LightTheme()
			if darkMode.Get(cx) {
				th = DarkTheme()
			}
			movedDiv := Div(makeLB()).GlobalKey(divGK).Key("migrated-div").Style(NewStyle().Width(100).Height(40).Build())
			leftSlot := Element(nil)
			rightSlot := Element(nil)
			if migrateToRight.Get(cx) {
				rightSlot = WithEnvironment(envKey, "right-env", movedDiv)
			} else {
				leftSlot = movedDiv
			}
			return WithTheme(th,
				WithEnvironment(envKey, envState.Get(cx),
					Row(
						Div(leftSlot).Key("left-host").Style(NewStyle().Width(120).Height(50).Build()),
						Div(rightSlot).Key("right-host").Style(NewStyle().Width(120).Height(50).Build()),
					).Style(NewStyle().Width(260).Height(60).Build()),
				),
			)
		})

		hc := newLBHeadless(t, root, 260, 100, true)
		if builds != 1 || sawEnv != "alpha" || sawDark {
			t.Fatalf("initial env/theme builds=%d env=%q dark=%v", builds, sawEnv, sawDark)
		}

		// Environment change routes through invalidateSubtreeSubscriber -> dirtyPostLayout.
		hc.Run(func(any) { envState.Set("beta") })
		hc.Frame()
		if builds != 2 || sawEnv != "beta" {
			t.Fatalf("WithEnvironment failed to rebuild LB: builds=%d env=%q", builds, sawEnv)
		}

		// Theme override routes through invalidateSubtreeSubscriber -> dirtyPostLayout.
		hc.Run(func(any) { darkMode.Set(true) })
		hc.Frame()
		if builds != 3 || !sawDark {
			t.Fatalf("WithTheme failed to rebuild LB: builds=%d dark=%v", builds, sawDark)
		}

		// Keyed Div cross-parent migration carries LB into right-host under new WithEnvironment.
		hc.Run(func(any) { migrateToRight.Set(true) })
		hc.Frame()
		if sawEnv != "right-env" {
			t.Fatalf("migrated keyed Div LB env = %q, want right-env", sawEnv)
		}
	})
}

func makeWaveChain(depth, endDepth int, leafW float32) Element {
	return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
		if depth >= endDepth {
			return Div().Style(NewStyle().Width(leafW).Height(20).Build())
		}
		return makeWaveChain(depth+1, endDepth, leafW)
	}).Style(NewStyle().Height(20).Shrink(0).Build())
}

func buildWave17ScopeRoot(c4Built *int, c4State *State[int], c4Width *State[float32]) Element {
	return Row(
		makeWaveChain(1, 7, 20),
		LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
			if constraints.MinWidth >= 390 {
				return Div().Style(NewStyle().Width(10).Height(20).Build())
			}
			return Row(
				makeWaveChain(2, 7, 20),
				LayoutBuilder(func(_ *Cx, innerC BoxConstraints) Element {
					if innerC.MinWidth >= 370 {
						return Div().Style(NewStyle().Width(10).Height(20).Build())
					}
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						w := float32(60)
						if c4Width != nil {
							w = c4Width.Get(cx)
						}
						return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
							if c4State != nil {
								_ = c4State.Get(cx)
							}
							if !IsVerifyReadOnly(cx) && c4Built != nil {
								*c4Built++
							}
							return Div().ID("wave17-c4-leaf").Style(NewStyle().Width(20).Height(20).Build())
						}).ID("wave17-c4").Style(NewStyle().Width(w).Height(20).Build())
					}).Style(NewStyle().Width(80).Height(20).Build())
				}).Style(NewStyle().Flex1().Height(20).Build()),
			).Style(NewStyle().Width(constraints.MinWidth).Height(20).Build())
		}).Style(NewStyle().Flex1().Height(20).Build()),
	).Style(NewStyle().Width(400).Height(40).Build())
}

func TestLayoutBuilderDepthRoundsScopeBudgetFreezeAndOracle(t *testing.T) {
	t.Run("nesting depth 8 passes and depth 9 blocks, freezes, and unfreezes when lifted", func(t *testing.T) {
		builtAt := make([]int, 9)
		liftDepth9 := NewState(false)
		gk9 := NewGlobalKey()
		d9Builds := 0

		makeNode9 := func() Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					d9Builds++
				}
				return Div().ID("d9-leaf").Style(NewStyle().Width(20).Height(20).Build())
			}).GlobalKey(gk9).ID("d9-lb").Style(NewStyle().Width(80).Height(30).Build())
		}

		var buildNested func(cur int) Element
		buildNested = func(cur int) Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				if !IsVerifyReadOnly(cx) {
					builtAt[cur-1]++
				}
				if cur == 8 {
					if liftDepth9.Get(cx) {
						return Div().Style(NewStyle().Width(20).Height(20).Build())
					}
					return makeNode9()
				}
				return buildNested(cur + 1)
			}).Style(NewStyle().Width(100).Height(40).Build())
		}

		root := Func(func(cx *Cx) Element {
			if liftDepth9.Get(cx) {
				return Column(
					makeNode9(),
				).Style(NewStyle().Width(200).Height(100).Build())
			}
			return buildNested(1)
		})

		hc := newLBHeadless(t, root, 200, 100, true)
		for idx := range 8 {
			if builtAt[idx] != 1 {
				t.Fatalf("depth %d built %d times, want 1", idx+1, builtAt[idx])
			}
		}
		if d9Builds != 0 {
			t.Fatalf("depth 9 must be blocked: d9Builds=%d", d9Builds)
		}
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderMaxDepthExceeded); cnt != 1 {
			t.Fatalf("max-depth error count = %d, want 1 (errs=%v)", cnt, hc.Errors())
		}
		d9Node := findNodeByID(hc.win.pipeline.tree.rootNode(), "d9-lb")
		if d9Node.layoutBuilderCold().lastFrameBlocked != lbDiagMaxDepth {
			t.Fatalf("d9 lastFrameBlocked = %v, want lbDiagMaxDepth", d9Node.layoutBuilderCold().lastFrameBlocked)
		}

		// Unchanged frame stays frozen with zero duplicate error.
		hc.Frame()
		if d9Builds != 0 || countMatchingErrors(hc.Errors(), errLayoutBuilderMaxDepthExceeded) != 1 {
			t.Fatalf("frozen depth 9 should not rebuild or re-report: builds=%d errs=%v", d9Builds, hc.Errors())
		}

		// Lift depth 9 up to depth 1 -> unfreezes and builds!
		hc.Run(func(any) { liftDepth9.Set(true) })
		hc.Frame()
		if d9Builds != 1 {
			t.Fatalf("lifted d9 builds = %d, want 1", d9Builds)
		}
	})

	t.Run("2 rounds pass and 3rd round blocks with lbDiagCycle, freezes, and unfreezes on state change", func(t *testing.T) {
		pingStep := NewState(0)
		lbBCalls := 0
		var observedWidths []float32
		cycleRoot := Row(
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
					return Div().Style(NewStyle().Width(80).Height(30).Build())
				}).Style(NewStyle().MinWidth(30).Height(30).Build())
			}).ID("cycle-driver").Style(NewStyle().Shrink(0).Height(30).Build()),
			LayoutBuilder(func(cx *Cx, constraints BoxConstraints) Element {
				settled := pingStep.Get(cx) > 0
				if !IsVerifyReadOnly(cx) {
					lbBCalls++
					observedWidths = append(observedWidths, constraints.MinWidth)
				}
				if settled {
					return Div().ID("cycle-b-done").Style(NewStyle().Width(50).Height(30).Build())
				}
				return Div().ID("cycle-b-live").Style(NewStyle().Width(20).Height(30).Build())
			}).ID("cycle-b").Style(NewStyle().Flex1().Height(30).Build()),
		).Style(NewStyle().Width(300).Height(60).Build())

		hc := newLBHeadless(t, cycleRoot, 300, 60, true)
		if lbBCalls != 2 {
			t.Fatalf("cycle-b should execute 2 rounds before 3rd-round block: calls=%d widths=%v", lbBCalls, observedWidths)
		}
		if len(observedWidths) != 2 || observedWidths[0] != 300 || observedWidths[1] != 270 {
			t.Fatalf("unexpected cycle-b observed widths: %v", observedWidths)
		}
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderCycle); cnt < 1 {
			t.Fatalf("cycle error count = %d, want >= 1 (errs=%v)", cnt, hc.Errors())
		}
		lbBNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "cycle-b")
		if lbBNode.layoutBuilderCold().lastFrameBlocked != lbDiagCycle {
			t.Fatalf("cycle-b lastFrameBlocked = %v, want lbDiagCycle", lbBNode.layoutBuilderCold().lastFrameBlocked)
		}

		// Next frame unchanged -> stays frozen (inheritedFreeze), 0 new builds, 0 duplicate errors.
		errsBefore := countMatchingErrors(hc.Errors(), errLayoutBuilderCycle)
		hc.Frame()
		if lbBCalls != 2 || countMatchingErrors(hc.Errors(), errLayoutBuilderCycle) != errsBefore {
			t.Fatalf("frozen cycle-b rebuilt or re-reported: calls=%d errs=%v", lbBCalls, hc.Errors())
		}

		// State update unfreezes cleanly.
		hc.Run(func(any) { pingStep.Set(1) })
		hc.Frame()
		if lbBCalls != 3 {
			t.Fatalf("unfrozen cycle-b calls = %d, want 3", lbBCalls)
		}
		if lbBNode.layoutBuilderCold().lastFrameBlocked != lbDiagNone {
			t.Fatalf("expected cycle-b unfrozen after state change, got %v", lbBNode.layoutBuilderCold().lastFrameBlocked)
		}
		if _, err := hc.Inspect("cycle-b-done"); err != nil {
			t.Fatalf("expected cycle-b-done after unfreeze: %v", err)
		}
	})

	t.Run("wave-17 pre-check 0-mutation writes lbDiagScopeLimit, freezes across frames, and unfreezes", func(t *testing.T) {
		c4Built := 0
		c4State := NewState(0)
		c4Width := NewState(float32(60))
		root := buildWave17ScopeRoot(&c4Built, c4State, c4Width)

		hc := newLBHeadless(t, root, 420, 100, true)
		if c4Built != 0 {
			t.Fatalf("wave-17 pre-check must NOT invoke C4 buildFn (0 mutation): got %d", c4Built)
		}
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderIterationLimit); cnt != 1 {
			t.Fatalf("iteration limit error count = %d, want 1 (errs=%v)", cnt, hc.Errors())
		}
		c4Node := findNodeByID(hc.win.pipeline.tree.rootNode(), "wave17-c4")
		if c4Node == nil {
			t.Fatal("missing wave17-c4 node")
		}
		if c4Node.layoutBuilderCold().lastFrameBlocked != lbDiagScopeLimit {
			t.Fatalf("wave17-c4 lastFrameBlocked = %v, want lbDiagScopeLimit", c4Node.layoutBuilderCold().lastFrameBlocked)
		}
		if len(c4Node.children) != 0 {
			t.Fatalf("wave-17 pre-check mutated children: len=%d", len(c4Node.children))
		}

		// Next unchanged frame stays frozen with zero duplicate errors.
		hc.Frame()
		if c4Built != 0 || countMatchingErrors(hc.Errors(), errLayoutBuilderIterationLimit) != 1 {
			t.Fatalf("frozen wave17-c4 should stay frozen: built=%d errs=%v", c4Built, hc.Errors())
		}

		// Constraint change (via parent c4Width update) unfreezes C4 cleanly!
		hc.Run(func(any) { c4Width.Set(70) })
		hc.Frame()
		if c4Built != 1 {
			t.Fatalf("unfrozen wave17-c4 built %d times, want 1", c4Built)
		}
		if c4Node.layoutBuilderCold().lastFrameBlocked != lbDiagNone {
			t.Fatalf("expected wave17-c4 unfrozen, got %v", c4Node.layoutBuilderCold().lastFrameBlocked)
		}
		if _, err := hc.Inspect("wave17-c4-leaf"); err != nil {
			t.Fatalf("missing wave17-c4-leaf after unfreeze: %v", err)
		}
	})

	t.Run("chained recoveredRetry and wave-17 Path 2 unsettled cutoff + orthogonal Compute recovery bound", func(t *testing.T) {
		// 1) 16 feedback waves + Path 2 mutation on wave 17 hits runLayoutBuilderScopeLoop >= 16 unsettled cutoff!
		c4Built := 0
		c4State := NewState(0)
		innerDirty := NewState(0)
		// Mount a healthy sibling LB whose inner child mutates on frame 2 while another 16 waves run,
		// OR directly verify that a Compute Leaf.Measure recovery is orthogonal to the 16-iter scope budget.
		app := NewApp()
		t.Cleanup(app.closeApp)
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		var measureBoomOnce bool
		rootOrth := Column(
			ErrorBoundary(func(*Cx) Element {
				return Text("probe-measure").ID("orth-measure-leaf").Style(NewStyle().Width(60).Height(20).Build())
			}, func(error, func()) Element {
				return Div().ID("orth-fb").Style(NewStyle().Width(60).Height(20).Build())
			}),
			buildWave17ScopeRoot(&c4Built, c4State, nil),
		).Style(NewStyle().Width(420).Height(120).Build())
		tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if !measureBoomOnce {
				n := tree.arena.resolve(id)
				if n != nil && n.cold != nil && n.cold.explicitID == "orth-measure-leaf" {
					measureBoomOnce = true
					panic("orthogonal-measure-panic")
				}
			}
			return layout.Size[float32]{}, false
		}
		pipe.runSyncFrame(rootOrth, 420, 120, 1)
		tree.leafMeasureHook = nil
		if !measureBoomOnce {
			t.Fatal("expected orthogonal measure panic to trigger")
		}
		if findNodeByID(tree.rootNode(), "orth-fb") == nil {
			t.Fatal("expected ErrorBoundary fallback after Compute recovery")
		}
		c4Orth := findNodeByID(tree.rootNode(), "wave17-c4")
		if c4Orth == nil || c4Orth.layoutBuilderCold().lastFrameBlocked != lbDiagScopeLimit {
			t.Fatalf("scope must still receive full 16 feedback iters orthogonal to Compute recovery: c4=%v", c4Orth)
		}

		// 2) Chained recoveredRetry inside Phase 3b stops cleanly within ErrorBoundary recovery cap.
		_ = innerDirty
		retryTrigger := NewState(false)
		var caughtOuter error
		retryRoot := ErrorBoundary(func(cx *Cx) Element {
			doFail := retryTrigger.Get(cx)
			return ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					if doFail {
						panic("lb-chain-1")
					}
					return Div().ID("chain-ok").Style(NewStyle().Width(40).Height(20).Build())
				}).Style(NewStyle().Width(80).Height(30).Build())
			}, func(error, func()) Element {
				return LayoutBuilder(func(*Cx, BoxConstraints) Element {
					panic("lb-chain-2")
				}).Style(NewStyle().Width(80).Height(30).Build())
			})
		}, func(err error, _ func()) Element {
			caughtOuter = err
			return Div().ID("chain-outer-fb").Style(NewStyle().Width(40).Height(20).Build())
		})
		hcRetry := newLBHeadless(t, retryRoot, 200, 100, true)
		hcRetry.Run(func(any) { retryTrigger.Set(true) })
		hcRetry.Frame()
		if caughtOuter == nil {
			t.Fatal("outer ErrorBoundary must catch chained LB recoveredRetry failure")
		}
		if _, err := hcRetry.Inspect("chain-outer-fb"); err != nil {
			t.Fatalf("missing chain-outer-fb: %v", err)
		}

		// 3) Wave-17 unsettled Path 2 mutation hits runLayoutBuilderScopeLoop >= 16 branch directly.
		path2State := NewState(0)
		c4Built2 := 0
		c4State2 := NewState(0)
		p2Root := Column(
			buildWave17ScopeRoot(&c4Built2, c4State2, nil),
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Func(func(cx *Cx) Element {
					v := path2State.Get(cx)
					return Div().ID("p2-tail").Style(NewStyle().Width(float32(20 + v*5)).Height(16).Build())
				})
			}).ID("p2-tail-lb").Style(NewStyle().Width(80).Height(24).Build()),
		).Style(NewStyle().Width(420).Height(120).Build())
		hcP2 := newLBHeadless(t, p2Root, 420, 120, false)
		// Drive a frame where lbScopeIters reaches 16 AND p2-tail-lb has subReconcileDirty at wave 17.
		pipeP2 := hcP2.win.pipeline
		p2LB := findNodeByID(pipeP2.tree.rootNode(), "p2-tail-lb")
		tx := presentRestartState{
			width:        420,
			height:       120,
			scale:        1,
			baseTheme:    pipeP2.tree.app.Theme(),
			baseDir:      pipeP2.tree.effectiveLayoutDir(),
			lbScopeIters: map[NodeID]uint8{0: maxLayoutBuilderScopeIters},
		}
		hcP2.Run(func(any) { path2State.Set(1) })
		p2LB.layoutBuilderCold().subReconcileDirty = true
		pipeP2.runMainLayoutWithBuildersTx(pipeP2.tree.rootNode(), 420, 120, 1, &tx)
		if p2LB.dirty&dirtyLayout == 0 {
			t.Fatal("expected unsettled wave-17 Path 2 mutation to retain dirtyLayout")
		}
	})

	t.Run("same InnerLB wave 1 needsRun=true then wave 2 needsRun=false temporal Oracle + Computed depPull panic", func(t *testing.T) {
		innerState := NewState(0)
		var innerSeen []int
		// Wave 1: innerLB runs with subNeedsRun=true (innerState changed 0->1) AND outputs width 80 (was 20),
		// which resizes outer sibling LB causing a Wave 2 where innerLB is visited again with subNeedsRun=false!
		root := Row(
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				val := innerState.Get(cx)
				if !IsVerifyReadOnly(cx) {
					innerSeen = append(innerSeen, val)
				}
				w := float32(20)
				if val > 0 {
					w = 80
				}
				return Div().ID("inner-seq-leaf").Style(NewStyle().Width(w).Height(20).Build())
			}).ID("inner-seq-lb").Style(NewStyle().Height(20).Shrink(0).Build()),
			LayoutBuilder(func(_ *Cx, constraints BoxConstraints) Element {
				return Div().ID("outer-seq-sib").Style(NewStyle().Width(constraints.MinWidth).Height(20).Build())
			}).Style(NewStyle().Flex1().Height(20).Build()),
		).Style(NewStyle().Width(300).Height(40).Build())

		hc := newLBHeadless(t, root, 300, 40, true)
		hc.Run(func(any) { innerState.Set(1) })
		hc.Frame()
		if len(innerSeen) != 2 || innerSeen[1] != 1 {
			t.Fatalf("unexpected innerSeen=%v, want [0 1]", innerSeen)
		}

		// Subscribed Computed depPull panic caught via nodeBuildSubNeedsRunSafe -> routed into ErrorBoundary!
		boomTrig := NewState(0)
		boomComp := NewComputed(func(rc ReadContext) int {
			val := boomTrig.Get(rc)
			if val > 0 {
				panic("lb-computed-deppull-boom")
			}
			return val
		})
		var caughtDepPull error
		depRoot := ErrorBoundary(func(*Cx) Element {
			return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				_ = boomComp.Get(cx)
				return Div().ID("dep-ok").Style(NewStyle().Width(40).Height(20).Build())
			}).Style(NewStyle().Width(80).Height(30).Build())
		}, func(err error, _ func()) Element {
			caughtDepPull = err
			return Div().ID("dep-fb").Style(NewStyle().Width(40).Height(20).Build())
		})
		hcDep := newLBHeadless(t, depRoot, 200, 100, true)
		hcDep.Run(func(any) { boomTrig.Set(1) })
		hcDep.Frame()
		if caughtDepPull == nil {
			t.Fatal("expected Computed depPull panic inside LB to be caught by ErrorBoundary")
		}
		if _, err := hcDep.Inspect("dep-fb"); err != nil {
			t.Fatalf("missing dep-fb: %v", err)
		}
	})

	t.Run("17+ Overlays frameEpoch deduplication reports once, silences consecutive, and re-reports after recovery", func(t *testing.T) {
		const numOverlays = 18
		anchorRef := NewRef()
		c4State := NewState(0)
		trigger17 := NewState(true)
		c4Built := 0

		children := make([]Element, 0, numOverlays+1)
		children = append(children, Div().Ref(anchorRef).Style(NewStyle().Width(40).Height(20).Build()))
		for idx := range numOverlays {
			isLast := idx == numOverlays-1
			children = append(children, Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Placement: OverlayBelow,
				Content: func(cx *Cx) Element {
					if !isLast {
						return Div().Style(NewStyle().Width(10).Height(10).Build())
					}
					if !trigger17.Get(cx) {
						return Div().ID("ov18-clean").Style(NewStyle().Width(20).Height(20).Build())
					}
					return buildWave17ScopeRoot(&c4Built, c4State, nil)
				},
			}))
		}
		root := Column(children...).Style(NewStyle().Width(440).Height(120).Build())
		hc := newLBHeadless(t, root, 440, 120, false)
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderIterationLimit); cnt != 1 {
			t.Fatalf("18th overlay initial limit error count = %d, want 1", cnt)
		}
		// Consecutive frame hitting limit again must stay silent (frameEpoch == prev + 1).
		pipe := hc.win.pipeline
		lastOv := pipe.tree.arena.resolve(pipe.tree.overlays[len(pipe.tree.overlays)-1])
		lastOv.overlayCold().ovDirty |= ovDirtyContent
		pipe.tree.markOverlaySubDirty(lastOv)
		hc.Frame()
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderIterationLimit); cnt != 1 {
			t.Fatalf("consecutive limit frame should be deduplicated: count=%d", cnt)
		}
		// Recover for 1 frame (clean epoch gap), then hit again -> must re-report!
		hc.Run(func(any) { trigger17.Set(false) })
		hc.Frame()
		hc.Run(func(any) { trigger17.Set(true) })
		hc.Frame()
		if cnt := countMatchingErrors(hc.Errors(), errLayoutBuilderIterationLimit); cnt != 2 {
			t.Fatalf("expected re-report after recovery gap: count=%d, want 2", cnt)
		}
	})
}

func TestLayoutBuilderProtectionRollbackScrollFocusAndScratchCap(t *testing.T) {
	t.Run("out-of-phase write, Peek, and reentrant runFrame penetrate ErrorBoundary; multi-element caught", func(t *testing.T) {
		for _, mode := range []string{"write", "peek", "reentrant"} {
			t.Run(mode, func(t *testing.T) {
				st := NewState(1)
				var hcRef *headlessCore
				boundaryCaught := false
				root := ErrorBoundary(func(*Cx) Element {
					return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
						_ = st.Get(cx)
						switch mode {
						case "write":
							st.Set(2)
						case "peek":
							_ = st.Peek()
						case "reentrant":
							if hcRef != nil {
								hcRef.win.pipeline.runFrame()
							}
						}
						return Div().Style(NewStyle().Width(20).Height(20).Build())
					}).Style(NewStyle().Width(60).Height(30).Build())
				}, func(error, func()) Element {
					boundaryCaught = true
					return Div().Style(NewStyle().Width(20).Height(20).Build())
				})

				var caught any
				func() {
					defer func() { caught = recover() }()
					if mode == "reentrant" {
						trigger := NewState(false)
						rootRe := ErrorBoundary(func(*Cx) Element {
							return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
								if trigger.Get(cx) {
									hcRef.win.pipeline.runFrame()
								}
								return Div().Style(NewStyle().Width(20).Height(20).Build())
							}).Style(NewStyle().Width(60).Height(30).Build())
						}, func(error, func()) Element {
							boundaryCaught = true
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						})
						hcRef = newLBHeadless(t, rootRe, 120, 80, false)
						hcRef.Run(func(any) { trigger.Set(true) })
						hcRef.Frame()
						return
					}
					_ = newLBHeadless(t, root, 120, 80, false)
				}()
				if caught == nil {
					t.Fatalf("mode %s expected uncatchable lifecyclePhaseError panic", mode)
				}
				if _, ok := caught.(lifecyclePhaseError); !ok {
					t.Fatalf("mode %s panic = %T (%v), want lifecyclePhaseError", mode, caught, caught)
				}
				if boundaryCaught {
					t.Fatalf("mode %s ErrorBoundary must NOT swallow lifecyclePhaseError", mode)
				}
			})
		}

		var multiErr error
		multiRoot := ErrorBoundary(func(*Cx) Element {
			return LayoutBuilder(func(*Cx, BoxConstraints) Element {
				return Fragment(
					Div().Style(NewStyle().Width(10).Height(10).Build()),
					Div().Style(NewStyle().Width(10).Height(10).Build()),
				)
			}).Style(NewStyle().Width(60).Height(30).Build())
		}, func(err error, _ func()) Element {
			multiErr = err
			return Div().ID("multi-fb").Style(NewStyle().Width(20).Height(20).Build())
		})
		hcMulti := newLBHeadless(t, multiRoot, 120, 80, true)
		if !errors.Is(multiErr, errMultiElementInSingleSlot) {
			t.Fatalf("multi-element err = %v, want errMultiElementInSingleSlot", multiErr)
		}
		if _, err := hcMulti.Inspect("multi-fb"); err != nil {
			t.Fatalf("missing multi-fb: %v", err)
		}
	})

	t.Run("sibling panic isolates healthy sibling and dynamic StyleFunc phaseErrorPanic rolls back pre-commit with zero 5-table pollution", func(t *testing.T) {
		extGK := NewGlobalKey()
		extRef := NewRef()
		extSC := NewScrollController()
		extTF := NewTextFieldState("ext")
		extOS := NewOverflowState()

		lbGK := NewGlobalKey()
		lbRef := NewRef()
		lbSC := NewScrollController()
		lbTF := NewTextFieldState("lb")
		lbOS := NewOverflowState()

		boomStyle := NewState(false)
		innerBoom := NewState(false)
		var outerStyleErr error
		var innerStyleErr error

		root := Column(
			// Healthy sibling holding all 5 ownership tables externally.
			LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
				return Row(
					Div().GlobalKey(extGK).Ref(extRef).ID("healthy-sib").Style(NewStyle().Width(30).Height(20).Build()),
					EditableText(EditableTextSpec{State: extTF}).Style(NewStyle().Width(40).Height(20).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: extSC,
						Child:      Div().Style(NewStyle().Width(30).Height(80).Build()),
					}).Style(NewStyle().Width(30).Height(20).Build()),
					OverflowRow(OverflowRowSpec{
						State: extOS,
						Items: []OverflowItemSpec{{Pinned: true, Child: Div().Style(NewStyle().Width(20).Height(20).Build())}},
					}).Style(NewStyle().Width(30).Height(20).Build()),
				).Style(NewStyle().Width(180).Height(24).Build())
			}).Style(NewStyle().Width(180).Height(24).Build()),
			// Failing LB whose dynamic PaintBindings.Style panics BEFORE commitVerifiedOwnership!
			ErrorBoundary(func(*Cx) Element {
				return LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
					doBoom := boomStyle.Get(cx)
					if !doBoom {
						return Div().ID("style-ok").Style(NewStyle().Width(40).Height(20).Build())
					}
					return Row(
						Div().GlobalKey(lbGK).Ref(lbRef).ID("rolled-back-child").
							Style(NewStyle().Width(30).Height(20).Build()).
							Paint(PaintBindings{
								Style: func(_ FrameClock, _ *PaintStyleBuilder) {
									panic("dynamic-style-func-boom")
								},
							}),
						EditableText(EditableTextSpec{State: lbTF}).Style(NewStyle().Width(40).Height(20).Build()),
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: lbSC,
							Child:      Div().Style(NewStyle().Width(30).Height(80).Build()),
						}).Style(NewStyle().Width(30).Height(20).Build()),
						OverflowRow(OverflowRowSpec{
							State: lbOS,
							Items: []OverflowItemSpec{{Pinned: true, Child: Div().Style(NewStyle().Width(20).Height(20).Build())}},
						}).Style(NewStyle().Width(30).Height(20).Build()),
					).Style(NewStyle().Width(160).Height(24).Build())
				}).ID("style-boom-lb").Style(NewStyle().Width(180).Height(30).Build())
			}, func(err error, _ func()) Element {
				outerStyleErr = err
				return Div().ID("style-boom-fb").Style(NewStyle().Width(40).Height(20).Build())
			}),
			// Inner ErrorBoundary inside LB catching PaintBindings.Style panic via resolveLBChildrenWithInnerRecovery.
			LayoutBuilder(func(cx *Cx, _ BoxConstraints) Element {
				doInner := innerBoom.Get(cx)
				return ErrorBoundary(func(*Cx) Element {
					pb := PaintBindings{}
					if doInner {
						pb.Style = func(_ FrameClock, _ *PaintStyleBuilder) {
							panic("inner-style-boom")
						}
					}
					return Div().ID("inner-style-ok").Style(NewStyle().Width(40).Height(20).Build()).Paint(pb)
				}, func(err error, _ func()) Element {
					innerStyleErr = err
					return Div().ID("inner-style-fb").Style(NewStyle().Width(40).Height(20).Build())
				})
			}).Style(NewStyle().Width(120).Height(30).Build()),
		).Style(NewStyle().Width(240).Height(160).Build())

		hc := newLBHeadless(t, root, 240, 160, true)
		tree := hc.win.pipeline.tree
		healthyNode := findNodeByID(tree.rootNode(), "healthy-sib")
		extHostID := nodeGlobalKeyHostID(healthyNode)

		hc.Run(func(any) {
			boomStyle.Set(true)
			innerBoom.Set(true)
		})
		hc.Frame()

		if outerStyleErr == nil {
			t.Fatal("expected outer ErrorBoundary to catch dynamic StyleFunc panic")
		}
		if innerStyleErr == nil {
			t.Fatal("expected inner ErrorBoundary inside LB to catch dynamic StyleFunc panic")
		}
		if _, err := hc.Inspect("healthy-sib"); err != nil {
			t.Fatalf("healthy sibling must stay alive: %v", err)
		}
		if _, err := hc.Inspect("style-boom-fb"); err != nil {
			t.Fatalf("missing style-boom-fb: %v", err)
		}
		if _, err := hc.Inspect("inner-style-fb"); err != nil {
			t.Fatalf("missing inner-style-fb: %v", err)
		}
		// Zero pollution across all 5 tables for rolled-back LB child AND intact external sibling ownership!
		if tree.globalKeys[scopedGlobalKey{hostID: extHostID, key: extGK}] != healthyNode.id {
			t.Fatal("external sibling GlobalKey corrupted")
		}
		if extRef.NodeID() != healthyNode.id || !tree.scrollControllers[extSC].Valid() ||
			!tree.textFieldHosts[extTF].nodeID.Valid() || !tree.overflowStates[extOS].Valid() {
			t.Fatal("external sibling ownership handles corrupted")
		}
		if lbRef.NodeID().Valid() || tree.scrollControllers[lbSC].Valid() ||
			tree.textFieldHosts[lbTF].nodeID.Valid() || tree.overflowStates[lbOS].Valid() {
			t.Fatal("rolled-back LB child leaked ownership into live tables")
		}
		for sgk := range tree.globalKeys {
			if sgk.key == lbGK {
				t.Fatalf("rolled-back LB GlobalKey leaked into tree.globalKeys: %+v", sgk)
			}
		}
	})

	t.Run("ScrollView state preserved, focused unmount PreChangeSnapshot, and FrameClock continuation", func(t *testing.T) {
		sc := NewScrollController()
		focusRef := NewRef()
		keepFocusRef := NewRef()
		moving := true
		var sawTimes []int64

		root := Column(
			Div().Ref(keepFocusRef).Focusable(true).ID("keep-focus").Style(NewStyle().Width(60).Height(20).Build()),
			LayoutBuilder(func(cx *Cx, constraints BoxConstraints) Element {
				if moving {
					cx.stillMoving()
				}
				ms := cx.frameTime().UnixMilli()
				if !IsVerifyReadOnly(cx) {
					sawTimes = append(sawTimes, ms)
				}
				var focusItem Element
				if constraints.MaxWidth >= 260 {
					focusItem = Div().Ref(focusRef).Focusable(true).ID("ephemeral-focus").Style(NewStyle().Width(60).Height(20).Build())
				}
				return Column(
					focusItem,
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: sc,
						Child:      Div().Style(NewStyle().Width(100).Height(400).Build()),
					}).Key("keep-sv").Style(NewStyle().Width(120).Height(60).Build()),
				).Style(NewStyle().Width(constraints.MaxWidth).Height(90).Build())
			}).Style(NewStyle().Flex1().Build()),
		).Style(NewStyle().Flex1().Build())

		hc := newLBHeadless(t, root, 320, 140, true)
		if !hc.Animating() {
			t.Fatal("LB calling cx.stillMoving() must report Animating() == true")
		}
		hc.Advance(16 * time.Millisecond)
		if len(sawTimes) < 2 || sawTimes[len(sawTimes)-1] != 16 {
			t.Fatalf("FrameClock continuation failed for subPostLayout: sawTimes=%v", sawTimes)
		}
		moving = false
		hc.Advance(16 * time.Millisecond)
		if hc.Animating() {
			t.Fatal("Animating() must turn false after LB stops calling stillMoving()")
		}

		// Scroll to Y=80 and focus ephemeral-focus.
		hc.win.Run(func(cx *Cx) {
			sc.ScrollToY(cx, 80, ScrollOptions{})
		})
		hc.Frame()
		if got := sc.Offset().Y; got != 80 {
			t.Fatalf("scroll offset = %v, want 80", got)
		}
		ephemeralID := focusRef.NodeID()
		hc.Focus(uint64(ephemeralID))
		hc.Frame()
		if hc.FocusedNode() != uint64(ephemeralID) {
			t.Fatalf("focused node = %v, want %v", hc.FocusedNode(), ephemeralID)
		}

		// Pure resize unmounts ephemeral-focus while keeping ScrollView offset=80 and safely handling PreChangeSnapshot!
		hc.Resize(200, 140, 1)
		if got := sc.Offset().Y; got != 80 {
			t.Fatalf("scroll offset lost across LB resize: got %v, want 80", got)
		}
		if hc.FocusedNode() != uint64(keepFocusRef.NodeID()) {
			t.Fatalf("expected PreChangeSnapshot focus recovery to keep-focus (%v), got %v", keepFocusRef.NodeID(), hc.FocusedNode())
		}
	})

	t.Run("lbScratch retains at cap=64 and drops at cap=65 slow path", func(t *testing.T) {
		makeWaveAndOwnershipRoot := func(count int) Element {
			items := make([]Element, 0, count*2)
			for idx := range count {
				gk := NewGlobalKey()
				ref := NewRef()
				sc := NewScrollController()
				tf := NewTextFieldState(fmt.Sprintf("t%d", idx))
				os := NewOverflowState()
				items = append(items,
					Div().GlobalKey(gk).Ref(ref).Style(NewStyle().Width(4).Height(4).Build()),
					EditableText(EditableTextSpec{State: tf}).Style(NewStyle().Width(4).Height(4).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: sc,
						Child:      Div().Style(NewStyle().Width(4).Height(10).Build()),
					}).Style(NewStyle().Width(4).Height(4).Build()),
					OverflowRow(OverflowRowSpec{
						State: os,
						Items: []OverflowItemSpec{{Pinned: true, Child: Div().Style(NewStyle().Width(4).Height(4).Build())}},
					}).Style(NewStyle().Width(4).Height(4).Build()),
					LayoutBuilder(func(_ *Cx, _ BoxConstraints) Element {
						return Div().Style(NewStyle().Width(4).Height(4).Build())
					}).Style(NewStyle().Width(4).Height(4).Build()),
				)
			}
			return Column(items...).Style(NewStyle().Width(200).Height(2000).Build())
		}

		hc32 := newLBHeadless(t, makeWaveAndOwnershipRoot(32), 200, 2000, false)
		sc32 := &hc32.win.pipeline.lbScratch
		if sc32.wave == nil || cap(sc32.wave) > lbScratchRetainCap {
			t.Fatalf("count=32 should retain wave slice (non-nil, cap<=64): nil=%v cap=%d", sc32.wave == nil, cap(sc32.wave))
		}

		hc64 := newLBHeadless(t, makeWaveAndOwnershipRoot(64), 200, 2000, false)
		sc64 := &hc64.win.pipeline.lbScratch
		if sc64.extGKs == nil || sc64.extRefs == nil || sc64.extOverflowStates == nil ||
			sc64.extTextStates == nil || sc64.extScrollControllers == nil || sc64.waveSet == nil {
			t.Fatal("len=64 should retain all scratch maps")
		}

		hc65 := newLBHeadless(t, makeWaveAndOwnershipRoot(65), 200, 2000, false)
		sc65 := &hc65.win.pipeline.lbScratch
		if sc65.wave != nil {
			t.Fatalf("cap=65 must drop wave slice to nil: cap=%d", cap(sc65.wave))
		}
		if sc65.waveSet != nil || sc65.extGKs != nil || sc65.extRefs != nil ||
			sc65.extOverflowStates != nil || sc65.extTextStates != nil || sc65.extScrollControllers != nil {
			t.Fatal("cap=65 slow path must drop all scratch maps to nil")
		}
	})
}
