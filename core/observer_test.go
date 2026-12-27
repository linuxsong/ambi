package core

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func newObserverTestWindow(t *testing.T, root Element, w, h float32) *headlessCore {
	t.Helper()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                w,
		Height:               h,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	return hc
}

func wrapNestedDivs(depth int, inner Element) Element {
	cur := inner
	for range depth {
		cur = Div(cur)
	}
	return cur
}

func wrapNestedScrollViews(depth int, boxStyle Style, inner Element) Element {
	cur := inner
	for range depth {
		cur = ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: cur,
		}).Style(boxStyle)
	}
	return cur
}

func assertObserverRatioNear(t *testing.T, got, want, tol float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > float64(tol) {
		t.Fatalf("ratio = %v, want %v (+/- %v)", got, want, tol)
	}
}

func TestObserverPureThemeAndDirChangeRefreshesCommittedCxWithoutEval(t *testing.T) {
	t.Parallel()

	t.Run("pureThemeRefreshBeforeUnmount", func(t *testing.T) {
		t.Parallel()

		show := NewState(true)
		var visEvents []VisibilityInfo
		var sizeEvents []Size
		var removalTheme *Theme

		// Root does not read Theme in Build so SetTheme avoids Phase 1 and Layout.
		root := Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div().Style(NewStyle().Width(200).Height(200).Build())
			}
			return Div(
				Div().
					Style(NewStyle().Width(100).Height(50).Build()).
					OnSizeChange(func(_ *Cx, sz Size) {
						sizeEvents = append(sizeEvents, sz)
					}).
					OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
						visEvents = append(visEvents, info)
						if !info.Visible {
							removalTheme = cbCx.Theme()
						}
					}),
			).Style(NewStyle().Width(200).Height(200).Build())
		})

		hc := newObserverTestWindow(t, root, 400, 300)
		if len(sizeEvents) != 1 || sizeEvents[0] != (Size{Width: 100, Height: 50}) {
			t.Fatalf("initial sizeEvents = %+v, want [{100 50}]", sizeEvents)
		}
		if len(visEvents) != 1 || !visEvents[0].Visible {
			t.Fatalf("initial visEvents = %+v, want [Visible:true]", visEvents)
		}

		// Pure App.SetTheme must NOT re-evaluate geometry or run renders/layouts, yet must refresh lastCommittedCx.
		rendersBefore := hc.Counters().Renders
		layoutsBefore := hc.Counters().Layouts
		hc.Run(func(app any) {
			app.(*App).SetTheme(DarkTheme())
		})
		if hc.Counters().Renders != rendersBefore || hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("SetTheme unexpectedly ran renders/layouts: %+v vs (%d,%d)", hc.Counters(), rendersBefore, layoutsBefore)
		}
		if len(sizeEvents) != 1 || len(visEvents) != 1 {
			t.Fatalf("SetTheme must emit 0 geometry callbacks, got size=%d vis=%d", len(sizeEvents), len(visEvents))
		}

		// Immediately unmount (without calling SetLayoutDirection) to prove refreshObserverCommittedCxOnly took effect.
		hc.Run(func(any) {
			show.Set(false)
		})
		if len(sizeEvents) != 1 {
			t.Fatalf("unmount must keep OnSizeChange silent, got %+v", sizeEvents)
		}
		if len(visEvents) != 2 || visEvents[1] != (VisibilityInfo{Visible: false, Ratio: 0}) {
			t.Fatalf("unmount visEvents = %+v, want [true, {false 0}]", visEvents)
		}
		if removalTheme == nil || *removalTheme != *DarkTheme() {
			t.Fatalf("removal cx.Theme() did not reflect updated DarkTheme")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("layoutDirRefreshBeforeUnmount", func(t *testing.T) {
		t.Parallel()

		show := NewState(true)
		var visEvents []VisibilityInfo
		var sizeEvents []Size
		var removalDir LayoutDirection

		root := Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div().Style(NewStyle().Width(200).Height(200).Build())
			}
			return Div(
				Div().
					Style(NewStyle().Width(100).Height(50).Build()).
					OnSizeChange(func(_ *Cx, sz Size) {
						sizeEvents = append(sizeEvents, sz)
					}).
					OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
						visEvents = append(visEvents, info)
						if !info.Visible {
							removalDir = cbCx.LayoutDirection()
						}
					}),
			).Style(NewStyle().Width(200).Height(200).Build())
		})

		hc := newObserverTestWindow(t, root, 400, 300)
		if len(sizeEvents) != 1 || sizeEvents[0] != (Size{Width: 100, Height: 50}) {
			t.Fatalf("initial sizeEvents = %+v, want [{100 50}]", sizeEvents)
		}
		if len(visEvents) != 1 || !visEvents[0].Visible {
			t.Fatalf("initial visEvents = %+v, want [Visible:true]", visEvents)
		}
		hc.Run(func(app any) {
			app.(*App).SetLayoutDirection(LayoutDirectionRightToLeft)
		})
		if len(sizeEvents) != 1 || len(visEvents) != 1 {
			t.Fatalf("SetLayoutDirection must emit 0 geometry callbacks, got size=%d vis=%d", len(sizeEvents), len(visEvents))
		}

		hc.Run(func(any) {
			show.Set(false)
		})
		if len(sizeEvents) != 1 {
			t.Fatalf("unmount must keep OnSizeChange silent, got %+v", sizeEvents)
		}
		if len(visEvents) != 2 || visEvents[1] != (VisibilityInfo{Visible: false, Ratio: 0}) {
			t.Fatalf("unmount visEvents = %+v, want [true, {false 0}]", visEvents)
		}
		if removalDir != LayoutDirectionRightToLeft {
			t.Fatalf("removal cx.LayoutDirection() = %v, want RTL", removalDir)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestObserverUncomparableEnvKeyMatchesLiveAndRebuilds(t *testing.T) {
	t.Parallel()

	tagsKey := NewCustomEnvironmentKey([]string(nil), slices.Equal)
	tagVer := NewState(0)
	show := NewState(true)
	targetRef := NewRef()
	var seenRemovalTags []string

	root := Func(func(cx *Cx) Element {
		var curTags []string
		if tagVer.Get(cx) < 2 {
			curTags = []string{"alpha", "beta"}
		} else {
			curTags = []string{"alpha", "gamma"}
		}
		var child Element
		if show.Get(cx) {
			child = Div().
				Ref(targetRef).
				Style(NewStyle().Width(80).Height(40).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
					if !info.Visible {
						seenRemovalTags = slices.Clone(ReadEnvironment(cbCx, tagsKey))
					}
				})
		}
		return WithEnvironment(tagsKey, curTags, Div(child).Style(NewStyle().Width(200).Height(200).Build()))
	})

	hc := newObserverTestWindow(t, root, 400, 300)
	node := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
	if node == nil || node.observerCold() == nil || node.observerCold().lastCommittedCx == nil {
		t.Fatal("expected live observer node with committed Cx")
	}
	firstCx := node.observerCold().lastCommittedCx

	// Rebuild with a fresh slice holding equal values: must reuse lastCommittedCx without panic.
	hc.Run(func(any) {
		tagVer.Set(1)
	})
	if got := node.observerCold().lastCommittedCx; got != firstCx {
		t.Fatalf("equal uncomparable env slice rebuilt committed Cx: got %p want %p", got, firstCx)
	}

	// Negative case: mutate slice contents -> must detect inequality and rebuild lastCommittedCx.
	hc.Run(func(any) {
		tagVer.Set(2)
	})
	secondCx := node.observerCold().lastCommittedCx
	if secondCx == firstCx {
		t.Fatal("changed uncomparable env slice must rebuild committed Cx")
	}

	// Unmount must observe the rebuilt env slice.
	hc.Run(func(any) {
		show.Set(false)
	})
	if !slices.Equal(seenRemovalTags, []string{"alpha", "gamma"}) {
		t.Fatalf("removal env tags = %v, want [alpha gamma]", seenRemovalTags)
	}

	// White-box fallback check: nodeEnvScope with nil equal falls back to valuesEqual.
	keyA := NewEnvironmentKey("default")
	envNode := &RenderNode{
		id: 99,
		cold: &nodeCold{
			envScopes: []nodeEnvScope{
				{scope: &envScope{keyID: keyA.id, val: "v1"}, equal: nil},
			},
		},
	}
	if !envScopeMatchesEntry(&envScope{keyID: keyA.id, val: "v1"}, envNode.cold.envScopes[0]) {
		t.Fatal("nil equal fallback must match equal comparable values")
	}
	if envScopeMatchesEntry(&envScope{keyID: keyA.id, val: "v2"}, envNode.cold.envScopes[0]) {
		t.Fatal("nil equal fallback must reject unequal values")
	}
	if envScopeMatchesEntry(nil, envNode.cold.envScopes[0]) {
		t.Fatal("nil curEnv must return false")
	}
}

func TestObserverOverlayDeactivateEmitsVisFalseAndSizeSilent(t *testing.T) {
	t.Parallel()

	open := NewState(true)
	anchorX := NewState(float32(20))
	var orderLog []string
	var ovSizes []Size
	var ovVis []VisibilityInfo

	root := Func(func(cx *Cx) Element {
		isOpen := open.Get(cx)
		ax := anchorX.Get(cx)
		var contentFn func(*Cx) Element
		if isOpen {
			contentFn = func(*Cx) Element {
				return Div().
					Style(NewStyle().Width(100).Height(40).Build()).
					OnSizeChange(func(_ *Cx, sz Size) {
						ovSizes = append(ovSizes, sz)
						orderLog = append(orderLog, "ov:size")
					}).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						ovVis = append(ovVis, info)
						if info.Visible {
							orderLog = append(orderLog, "ov:vis:true")
						} else {
							orderLog = append(orderLog, "ov:vis:false")
						}
					})
			}
		}
		return Column(
			Div().
				Style(NewStyle().Width(50).Height(20).Build()).
				OnSizeChange(func(*Cx, Size) {
					orderLog = append(orderLog, "main:size")
				}),
			Overlay(OverlaySpec{
				AnchorRect: &Rect{X: ax, Y: 10, Width: 20, Height: 20},
				Placement:  OverlayBelow,
				Content:    contentFn,
			}),
		).Style(NewStyle().Width(300).Height(200).Build())
	})

	hc := newObserverTestWindow(t, root, 300, 200)
	if !slices.Equal(orderLog, []string{"main:size", "ov:size", "ov:vis:true"}) {
		t.Fatalf("cross-layer doc order = %v, want [main:size ov:size ov:vis:true]", orderLog)
	}
	if len(ovSizes) != 1 || ovSizes[0] != (Size{Width: 100, Height: 40}) {
		t.Fatalf("initial overlay size = %+v, want [{100 40}]", ovSizes)
	}

	// Relocating overlay panel out of and back into effective viewport (Right:-160 => X in [0,140]):
	// triggers real Visible true -> false -> true flips via relocation.
	ovVisOpts := VisibilityOptions{Margin: EdgeMargins{Right: -160}}
	relocRef := NewRef()
	var relocVis []VisibilityInfo
	scrollCtrl := NewScrollController()
	relocRoot := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: scrollCtrl,
			Child: Row(
				Div().Style(NewStyle().Width(20).Height(20).Shrink(0).Build()),
				Div().Ref(relocRef).Style(NewStyle().Width(40).Height(20).Shrink(0).Build()),
				Div().Style(NewStyle().Width(300).Height(20).Shrink(0).Build()),
			),
		}).Style(NewStyle().Width(300).Height(40).Build()),
		Overlay(OverlaySpec{
			AnchorRef: relocRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().
					Style(NewStyle().Width(80).Height(30).Build()).
					OnVisibilityChange(ovVisOpts, func(_ *Cx, info VisibilityInfo) {
						relocVis = append(relocVis, info)
					})
			},
		}),
	).Style(NewStyle().Width(300).Height(200).Build())
	hcReloc := newObserverTestWindow(t, relocRoot, 300, 200)
	if len(relocVis) != 1 || !relocVis[0].Visible {
		t.Fatalf("initial relocated overlay vis = %+v, want [true]", relocVis)
	}
	// Move anchor right to X=200 via white-box pure relocatedLen > 0 commit (hadPhase1==false, scrollChanged==false).
	ovHost := hcReloc.win.pipeline.tree.arena.resolve(hcReloc.win.pipeline.tree.overlays[0])
	ovLeaf := ovHost.children[0]
	ovLeaf.bounds.X = 200
	hcReloc.win.pipeline.commitGeometryObservers(
		hcReloc.win.pipeline.tree.rootNode(),
		&presentRestartState{relocatedLen: 1, width: 300, height: 200},
		false,
	)
	hcReloc.win.pipeline.drainPostEvents()
	if len(relocVis) != 2 || relocVis[1].Visible {
		t.Fatalf("pure relocatedLen > 0 moving overlay outside effective viewport must flip false, got %+v", relocVis)
	}
	ovLeaf.bounds.X = 20
	hcReloc.win.pipeline.commitGeometryObservers(
		hcReloc.win.pipeline.tree.rootNode(),
		&presentRestartState{relocatedLen: 1, width: 300, height: 200},
		false,
	)
	hcReloc.win.pipeline.drainPostEvents()
	if len(relocVis) != 3 || !relocVis[2].Visible {
		t.Fatalf("pure relocatedLen > 0 moving overlay back inside viewport must flip true, got %+v", relocVis)
	}
	// Also exercise anchorX change in the primary overlay window.
	hc.Run(func(any) {
		anchorX.Set(60)
	})
	if len(ovSizes) != 1 || len(ovVis) != 1 {
		t.Fatalf("relocation within viewport should keep size/vis unchanged: sizes=%+v vis=%+v", ovSizes, ovVis)
	}

	// Deactivate overlay -> emits Visible: false and keeps OnSizeChange silent.
	hc.Run(func(any) {
		open.Set(false)
	})
	if len(ovSizes) != 1 {
		t.Fatalf("overlay deactivation must NOT emit OnSizeChange {0,0}, got %+v", ovSizes)
	}
	if len(ovVis) != 2 || ovVis[1] != (VisibilityInfo{Visible: false, Ratio: 0}) {
		t.Fatalf("overlay deactivation vis = %+v, want [true, {false 0}]", ovVis)
	}

	// Re-activate overlay -> fresh initial size + Visible: true reports.
	hc.Run(func(any) {
		open.Set(true)
	})
	if len(ovSizes) != 2 || len(ovVis) != 3 || !ovVis[2].Visible {
		t.Fatalf("overlay reactivation got sizes=%+v vis=%+v", ovSizes, ovVis)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}

	// White-box defensive coverage for nodeInInactiveOverlay branches.
	tree := newTreeStore(NewApp())
	inactiveOv := &RenderNode{
		id:   10,
		kind: kindOverlay,
		cold: &nodeCold{overlay: &overlayCold{state: overlayInactive}},
	}
	child := &RenderNode{
		id:        11,
		kind:      kindDiv,
		parentPtr: inactiveOv,
		bounds:    Rect{X: 10, Y: 10, Width: 50, Height: 50},
		cold:      &nodeCold{observer: &observerCold{lastBounds: Rect{Width: 50, Height: 50}, lastBoundsValid: true}},
	}
	sz, shouldEval := evalNodeSizeObserver(child)
	if !shouldEval || sz != (Size{}) {
		t.Fatalf("evalNodeSizeObserver(inactiveOverlayChild) = (%+v, %v), want ({0 0}, true)", sz, shouldEval)
	}
	if got := computeNodeVisibility(tree, child, Rect{Width: 300, Height: 200}, VisibilityOptions{}); got != (VisibilityInfo{}) {
		t.Fatalf("computeNodeVisibility(inactiveOverlayChild) = %+v, want empty", got)
	}
	syncObserverBounds(tree, child, child.observerCold())
	if child.observerCold().lastBoundsValid {
		t.Fatal("syncObserverBounds(inactiveOverlayChild) must set lastBoundsValid = false")
	}
}

func TestObserverRegGenAntiABAAndSmoothRebuildNoReset(t *testing.T) {
	t.Parallel()

	mode := NewState("init")
	rebuildTick := NewState(0)
	targetRef := NewRef()
	var sizeCalls []string
	var visCalls []string

	root := Func(func(cx *Cx) Element {
		m := mode.Get(cx)
		tick := rebuildTick.Get(cx)
		div := Div().Ref(targetRef).Style(NewStyle().Width(100).Height(50).Build())
		switch m {
		case "init":
			tag := "v1"
			if tick > 0 {
				tag = "v2"
			}
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, tag+":"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{Threshold: 0}, func(_ *Cx, info VisibilityInfo) {
				visCalls = append(visCalls, tag+":"+visTag(info))
			})
		case "changeOpts":
			// Smooth legal opts update (Threshold 0 -> 0.5): must NOT bump visRegGen or re-fire while staying Visible: true.
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, "opts:"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{Threshold: 0.5}, func(_ *Cx, info VisibilityInfo) {
				visCalls = append(visCalls, "opts:"+visTag(info))
			})
		case "invalidThreshold":
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, "inv:"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{Threshold: 1.5}, func(_ *Cx, info VisibilityInfo) {
				visCalls = append(visCalls, "inv:"+visTag(info))
			})
		case "invalidBoth":
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, "inv2:"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{
				Threshold: float32(math.NaN()),
				Margin:    EdgeMargins{Top: float32(math.Inf(1))},
			}, func(_ *Cx, info VisibilityInfo) {
				visCalls = append(visCalls, "inv2:"+visTag(info))
			})
		case "invalidMarginOnly":
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, "invM:"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{
				Threshold: 0.5,
				Margin:    EdgeMargins{Top: float32(math.Inf(1))},
			}, func(_ *Cx, info VisibilityInfo) {
				visCalls = append(visCalls, "invM:"+visTag(info))
			})
		case "clearVisOnly":
			// Passing fn == nil ignores invalid opts (no error) and keeps OnSizeChange intact.
			div.OnSizeChange(func(_ *Cx, sz Size) {
				sizeCalls = append(sizeCalls, "keepSize:"+sizeTag(sz))
			}).OnVisibilityChange(VisibilityOptions{Threshold: -99, Margin: UniformMargins(float32(math.NaN()))}, nil)
		case "clearAll":
			div.OnSizeChange(nil).OnVisibilityChange(VisibilityOptions{}, nil)
		}
		return Div(div).Style(NewStyle().Width(200).Height(200).Build())
	})

	hc := newObserverTestWindow(t, root, 400, 300)
	node := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
	oc := node.observerCold()
	genSize0, genVis0 := oc.sizeRegGen, oc.visRegGen
	if len(sizeCalls) != 1 || len(visCalls) != 1 {
		t.Fatalf("initial calls size=%v vis=%v", sizeCalls, visCalls)
	}

	// Smooth per-frame rebuild replacing closures: zero gen bumps, zero duplicate initial fires.
	hc.Run(func(any) { rebuildTick.Set(1) })
	if oc.sizeRegGen != genSize0 || oc.visRegGen != genVis0 {
		t.Fatalf("smooth rebuild bumped regGen: (%d,%d) -> (%d,%d)", genSize0, genVis0, oc.sizeRegGen, oc.visRegGen)
	}
	if len(sizeCalls) != 1 || len(visCalls) != 1 {
		t.Fatalf("smooth rebuild caused duplicate callbacks: size=%v vis=%v", sizeCalls, visCalls)
	}

	// Smooth legal opts update: no visRegGen bump, no duplicate true callback.
	hc.Run(func(any) { mode.Set("changeOpts") })
	if oc.visRegGen != genVis0 {
		t.Fatalf("smooth opts update bumped visRegGen: %d -> %d", genVis0, oc.visRegGen)
	}
	if len(visCalls) != 1 {
		t.Fatalf("smooth opts update caused duplicate vis callback: %v", visCalls)
	}

	// Invalid opts: emits ErrInvalidInput once (deduped), retires active vis with Visible: false, leaves OnSizeChange untouched.
	hc.Run(func(any) { mode.Set("invalidThreshold") })
	errs1 := countInvalidInputErrors(hc.Errors())
	if errs1 != 1 {
		t.Fatalf("invalidThreshold ErrInvalidInput count = %d, want 1 (%v)", errs1, hc.Errors())
	}
	if len(visCalls) != 2 || visCalls[1] != "opts:false" {
		t.Fatalf("invalidThreshold retirement visCalls = %v, want [..., opts:false]", visCalls)
	}
	if oc.sizeRegGen != genSize0 {
		t.Fatalf("invalid vis opts must not reset sizeRegGen")
	}
	genAfterReject := oc.visRegGen
	if genAfterReject <= genVis0 {
		t.Fatalf("visRegGen must advance on rejection: %d <= %d", genAfterReject, genVis0)
	}

	// Repeat same invalid threshold + add invalid margin: threshold deduped, only new margin bit reported.
	hc.Run(func(any) { mode.Set("invalidBoth") })
	errs2 := countInvalidInputErrors(hc.Errors())
	if errs2 != 2 {
		t.Fatalf("invalidBoth should report only the new margin bit, total ErrInvalidInput = %d, want 2", errs2)
	}

	// Fix Threshold while keeping invalid Margin -> invalidVisMask shrinks to obsInvalidMargin (0 new errors).
	hc.Run(func(any) { mode.Set("invalidMarginOnly") })
	if got := countInvalidInputErrors(hc.Errors()); got != errs2 {
		t.Fatalf("invalidMarginOnly should stay deduped for margin, got %d want %d", got, errs2)
	}
	// Break Threshold again while Margin stays invalid -> must report Threshold again!
	hc.Run(func(any) { mode.Set("invalidBoth") })
	errs2b := countInvalidInputErrors(hc.Errors())
	if errs2b != errs2+1 {
		t.Fatalf("re-invalidating fixed Threshold field must report again: got %d want %d", errs2b, errs2+1)
	}

	// Restore valid opts -> invalidVisMask cleared, fresh visRegGen, fresh initial true.
	hc.Run(func(any) { mode.Set("init") })
	genRestored := oc.visRegGen
	if genRestored <= genAfterReject {
		t.Fatalf("restored visRegGen must increase monotonically: %d <= %d", genRestored, genAfterReject)
	}
	if oc.invalidVisMask != 0 {
		t.Fatalf("restoring valid opts must clear invalidVisMask, got %d", oc.invalidVisMask)
	}
	if len(visCalls) != 3 || visCalls[2] != "v2:true" {
		t.Fatalf("restored valid opts visCalls = %v", visCalls)
	}

	// Invalid again after recovery -> must report ErrInvalidInput again!
	hc.Run(func(any) { mode.Set("invalidThreshold") })
	errs3 := countInvalidInputErrors(hc.Errors())
	if errs3 != errs2b+1 {
		t.Fatalf("invalid after valid recovery must report again: got %d want %d", errs3, errs2b+1)
	}

	// Recover valid, then clearVisOnly with invalid opts + nil fn -> no new error, emits false, keeps size intact.
	hc.Run(func(any) { mode.Set("init") })
	hc.Run(func(any) { mode.Set("clearVisOnly") })
	if got := countInvalidInputErrors(hc.Errors()); got != errs3 {
		t.Fatalf("OnVisibilityChange(invalidOpts, nil) must not report error: %d != %d", got, errs3)
	}
	if oc.sizeRegGen != genSize0 {
		t.Fatalf("clearing vis only must not alter sizeRegGen")
	}

	// Full cold release + re-registration anti-ABA: old queued event with stale regGen is dropped.
	staleSizeGen := oc.sizeRegGen
	hc.Run(func(any) { mode.Set("clearAll") })
	if node.observerCold() != nil {
		t.Fatal("clearAll must release node.cold.observer to nil")
	}
	hc.Run(func(any) { mode.Set("init") })
	newOc := node.observerCold()
	if newOc == nil || newOc.sizeRegGen <= staleSizeGen {
		t.Fatalf("re-registration after cold release must get strictly larger sizeRegGen (anti-ABA): new=%v old=%d", newOc, staleSizeGen)
	}
	// Inject a stale queued event using staleSizeGen and verify drainObserverEvents drops it.
	beforeDrop := len(sizeCalls)
	hc.win.pipeline.lifecycle.observerEvents.enqueue(observerEvent{
		kind:   obsEventSize,
		nodeID: node.id,
		regGen: staleSizeGen,
		size:   Size{Width: 999, Height: 999},
		cx:     newOc.lastCommittedCx,
		now:    hc.win.pipeline.now,
	})
	hc.Frame()
	if len(sizeCalls) != beforeDrop {
		t.Fatalf("stale regGen event was not dropped: sizeCalls=%v", sizeCalls)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func sizeTag(sz Size) string {
	if sz.Width == 100 && sz.Height == 50 {
		return "100x50"
	}
	return "other"
}

func visTag(info VisibilityInfo) string {
	if info.Visible {
		return "true"
	}
	return "false"
}

func countInvalidInputErrors(errs []error) int {
	n := 0
	for _, err := range errs {
		if errors.Is(err, ErrInvalidInput) {
			n++
		}
	}
	return n
}

func TestObserverOrphanPruneInvalidatesQueuedAndPersistedUnmountWakesAfterPanic(t *testing.T) {
	t.Parallel()

	t.Run("orphanPruneAfterPhase1PanicWakesAndPreservesBoundsAndFreshNow", func(t *testing.T) {
		t.Parallel()

		showTarget := NewState(true)
		boom := NewState(false)
		targetRef := NewRef()
		var targetNodeID NodeID
		var removalFired int
		var removalTime time.Time
		var removalBounds Rect
		var removalBoundsOK bool

		root := Func(func(cx *Cx) Element {
			// Two sibling subtrees: first child reconciles and removes targetRef,
			// second child panics before finalizeDetached runs.
			var first Element
			if showTarget.Get(cx) {
				first = Div(
					Div().
						Ref(targetRef).
						Style(NewStyle().Width(80).Height(40).Build()).
						OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
							if !info.Visible {
								removalFired++
								removalTime = cbCx.frameTime()
								removalBounds, removalBoundsOK = cbCx.NodeBounds(targetNodeID)
							}
						}),
				).Style(NewStyle().Width(100).Height(50).Build())
			} else {
				first = Div().Style(NewStyle().Width(100).Height(50).Build())
			}
			var second Element
			if boom.Get(cx) {
				second = Func(func(*Cx) Element { panic("intentional phase1 sibling panic") })
			}
			return Column(first, second).Style(NewStyle().Width(200).Height(200).Build())
		})

		hc := newObserverTestWindow(t, root, 400, 300)
		targetNodeID = targetRef.NodeID()
		if !targetNodeID.Valid() {
			t.Fatal("expected valid targetNodeID")
		}
		woke := 0
		hc.win.setOnNeedsFrame(func() { woke++ })

		// Frame 2 at t1: replace target in first child and panic in second child.
		hc.win.pipeline.now = time.Unix(10, 0).UTC()
		showTarget.Set(false)
		boom.Set(true)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught == nil {
			t.Fatal("expected panic from sibling build")
		}
		if woke == 0 {
			t.Fatal("persisted pendingVisRemoved on unwind must trigger wakeIfPendingDeferredWork")
		}
		if len(hc.win.pipeline.tree.observers.pendingVisRemoved) != 1 {
			t.Fatalf("pendingVisRemoved len = %d, want 1", len(hc.win.pipeline.tree.observers.pendingVisRemoved))
		}
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("VerifyIncremental with pendingVisRemoved = %v, want %v", err, errVerifyIncrementalPendingWork)
		}

		// Frame 3 at t2: stop panicking and Settle -> must flush removal carrying t2 and pre-removal bounds.
		t2 := time.Unix(25, 0).UTC()
		hc.win.pipeline.now = t2
		boom.Set(false)
		hc.Settle()

		if removalFired != 1 {
			t.Fatalf("removalFired = %d, want 1", removalFired)
		}
		if !removalTime.Equal(t2) {
			t.Fatalf("removal cx.frameTime() = %v, want commit frame now %v", removalTime, t2)
		}
		if !removalBoundsOK || removalBounds != (Rect{X: 0, Y: 0, Width: 80, Height: 40}) {
			t.Fatalf("removal cx.NodeBounds = (%+v, %v), want ({0 0 80 40}, true)", removalBounds, removalBoundsOK)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after settle failed: %v", err)
		}
	})

	t.Run("batch256TruncationOrphanInvalidatesQueuedLiveEvent", func(t *testing.T) {
		t.Parallel()

		const total = 270
		dropLast := NewState(false)
		boom := NewState(false)
		fired := make([]int, total)

		root := Func(func(cx *Cx) Element {
			drop := dropLast.Get(cx)
			count := total
			if drop {
				count = total - 1
			}
			rows := make([]Element, count)
			for i := range count {
				idx := i
				rows[i] = Div().
					Key(string(rune('A'+(i%26)))+"-"+string(rune('0'+(i/26)))).
					Style(NewStyle().Width(10).Height(1).Build()).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						if info.Visible {
							fired[idx]++
						}
					})
			}
			var second Element
			if boom.Get(cx) {
				second = Func(func(*Cx) Element { panic("panic after truncating row 269") })
			}
			return Column(Column(rows...), second).Style(NewStyle().Width(200).Height(400).Build())
		})

		hc := newObserverTestWindow(t, root, 400, 400)
		// Initial Frame() drains at most 256 events; item 269 is still queued and not yet notified!
		if fired[total-1] != 0 {
			t.Fatalf("item %d should still be queued behind 256 budget, fired=%d", total-1, fired[total-1])
		}

		// Drop item 269 in first subtree, then panic in second subtree so pruneOrphanObservers retires it.
		dropLast.Set(true)
		boom.Set(true)
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()

		// Recover and Settle: queued live event for pruned orphan item 269 must be dropped (fired == 0).
		boom.Set(false)
		hc.Settle()
		if fired[total-1] != 0 {
			t.Fatalf("pruned orphan item %d must not fire stale queued live event, fired=%d", total-1, fired[total-1])
		}
		if fired[total-2] != 1 {
			t.Fatalf("surviving item %d must still drain after truncation, fired=%d", total-2, fired[total-2])
		}
	})

	t.Run("paintFallbackRollbackPrunesOrphanObservers", func(t *testing.T) {
		t.Parallel()

		failPaint := NewState(false)
		root := ErrorBoundary(
			func(cx *Cx) Element {
				trigger := failPaint.Get(cx)
				return Div(
					ErrorBoundary(
						func(*Cx) Element {
							return Canvas(func(*Painter) {
								if trigger {
									panic("inner paint boom")
								}
							}).Style(NewStyle().Width(50).Height(50).Build())
						},
						func(error, func()) Element {
							// Fallback mounts an observed Div, then panics during paint inside fallback,
							// triggering runFallbackInPaintTx rollback -> pruneOrphanObservers().
							return Column(
								Div().
									Style(NewStyle().Width(40).Height(20).Build()).
									OnSizeChange(func(*Cx, Size) {}),
								Canvas(func(*Painter) {
									panic("fallback paint double boom")
								}).Style(NewStyle().Width(40).Height(20).Build()),
							)
						},
					),
				).Style(NewStyle().Width(100).Height(100).Build())
			},
			func(error, func()) Element {
				return Div().Style(NewStyle().Width(100).Height(100).Build())
			},
		)

		hc := newObserverTestWindow(t, root, 200, 200)
		hc.Run(func(any) {
			failPaint.Set(true)
		})
		if got := len(hc.win.pipeline.tree.observers.active); got != 0 {
			t.Fatalf("after fallback paint rollback, active observers = %d, want 0", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestObserverPersistedRemovalPrecedesReRegistrationTrue(t *testing.T) {
	t.Parallel()

	gk := NewGlobalKey()
	show := NewState(true)
	boom := NewState(false)
	var seq []bool

	root := Func(func(cx *Cx) Element {
		var first Element
		if show.Get(cx) {
			first = Div(
				Div().
					GlobalKey(gk).
					Style(NewStyle().Width(60).Height(30).Build()).
					OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
						seq = append(seq, info.Visible)
					}),
			).Style(NewStyle().Width(100).Height(50).Build())
		} else {
			first = Div().Style(NewStyle().Width(100).Height(50).Build())
		}
		var second Element
		if boom.Get(cx) {
			second = Func(func(*Cx) Element { panic("boom after detaching GlobalKey observer") })
		}
		return Column(first, second).Style(NewStyle().Width(200).Height(200).Build())
	})

	// Escaping Phase 1 panic intentionally leaves the detached GlobalKey node
	// outside the reachable tree until revival, so disable per-frame Oracle
	// during the escaping panic frame and verify post-settle state via VerifyIncremental().
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	if !slices.Equal(seq, []bool{true}) {
		t.Fatalf("initial seq = %v, want [true]", seq)
	}

	// Frame 2: detach gk node then panic -> pruneOrphanObservers retires it and persists false.
	show.Set(false)
	boom.Set(true)
	func() {
		defer func() { _ = recover() }()
		hc.Frame()
	}()

	// Frame 3: stop panicking AND revive the same GlobalKey node -> persisted false MUST precede new live true!
	boom.Set(false)
	show.Set(true)
	hc.Settle()

	if !slices.Equal(seq, []bool{true, false, true}) {
		t.Fatalf("causal order seq = %v, want [true false true]", seq)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestObserverOverflowRowCollapsedPausesSizeChangeAndHidesVisibility(t *testing.T) {
	t.Parallel()

	itemWidth := NewState(float32(80))
	styleHide := NewState(false)
	var sizes []Size
	var vis []VisibilityInfo

	root := Func(func(cx *Cx) Element {
		w := itemWidth.Get(cx)
		hidden := styleHide.Get(cx)
		return OverflowRow(OverflowRowSpec{
			Items: []OverflowItemSpec{
				{
					Kind:     OverflowItemNormal,
					Priority: 10,
					Child:    Div().Style(NewStyle().Width(80).Height(24).Shrink(0).Build()),
				},
				{
					Kind:     OverflowItemNormal,
					Priority: 1,
					Child: Div().
						Style(NewStyle().Width(w).Height(24).Shrink(0).Hidden(hidden).Build()).
						OnSizeChange(func(_ *Cx, sz Size) {
							sizes = append(sizes, sz)
						}).
						OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
							vis = append(vis, info)
						}),
				},
			},
			OverflowTrigger: Div().Style(NewStyle().Width(20).Height(24).Shrink(0).Build()),
		}).Style(NewStyle().WidthFull().Height(40).Build())
	})

	hc := newObserverTestWindow(t, root, 220, 100)
	if !slices.Equal(sizes, []Size{{Width: 80, Height: 24}}) {
		t.Fatalf("initial sizes = %+v, want [{80 24}]", sizes)
	}
	if len(vis) != 1 || !vis[0].Visible {
		t.Fatalf("initial vis = %+v, want [true]", vis)
	}

	// Narrow window to collapse priority-1 item (pure flagCollapsed, flagStyleHidden == 0).
	hc.Resize(120, 100, 1)
	if len(sizes) != 1 {
		t.Fatalf("pure collapse must PAUSE OnSizeChange (no {0,0}), got %+v", sizes)
	}
	if len(vis) != 2 || vis[1] != (VisibilityInfo{Visible: false, Ratio: 0}) {
		t.Fatalf("pure collapse must emit Visible: false, got %+v", vis)
	}

	// Expand back with the SAME width (80): OnSizeChange must stay silent (0 new callbacks).
	hc.Resize(220, 100, 1)
	if len(sizes) != 1 {
		t.Fatalf("uncollapse with same size must emit 0 OnSizeChange, got %+v", sizes)
	}
	if len(vis) != 3 || !vis[2].Visible {
		t.Fatalf("uncollapse must emit Visible: true, got %+v", vis)
	}

	// Collapse again, change width to 96, then uncollapse -> OnSizeChange fires once with {96, 24}.
	hc.Resize(120, 100, 1)
	hc.Run(func(any) { itemWidth.Set(96) })
	if len(sizes) != 1 {
		t.Fatalf("width change while collapsed must stay paused, got %+v", sizes)
	}
	hc.Resize(240, 100, 1)
	if !slices.Equal(sizes, []Size{{Width: 80, Height: 24}, {Width: 96, Height: 24}}) {
		t.Fatalf("uncollapse with new width sizes = %+v, want [{80 24} {96 24}]", sizes)
	}

	// Contrast: style Hidden(true) (flagStyleHidden != 0) MUST emit Size{0,0} and Visible: false.
	hc.Run(func(any) { styleHide.Set(true) })
	if len(sizes) != 3 || sizes[2] != (Size{Width: 0, Height: 0}) {
		t.Fatalf("Hidden(true) must emit Size{0,0}, got %+v", sizes)
	}
	if vis[len(vis)-1].Visible {
		t.Fatalf("Hidden(true) must emit Visible: false, got %+v", vis)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestObserverStaticClipSeparateFromMarginAndZeroAreaSentinelAndSlowPaths(t *testing.T) {
	t.Parallel()

	t.Run("staticClipShiftedByScrollAndIndependentOfMargin", func(t *testing.T) {
		t.Parallel()

		ctrl := NewScrollController()
		var clippedVis []VisibilityInfo
		var shiftedCardVis []VisibilityInfo
		var halfClippedVis []VisibilityInfo

		root := ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Column(
				// Card 1: OverflowHidden box (height 50); second child sits at local Y=60..100 (clipped out!).
				// Even with huge Margin{Bottom: 500}, static clip MUST NOT be expanded by Margin.
				Div(
					Column(
						Div().Style(NewStyle().Width(100).Height(60).Shrink(0).Build()),
						Div().
							Style(NewStyle().Width(100).Height(40).Shrink(0).Build()).
							OnVisibilityChange(VisibilityOptions{
								Threshold: 0,
								Margin:    EdgeMargins{Bottom: 500},
							}, func(_ *Cx, info VisibilityInfo) {
								clippedVis = append(clippedVis, info)
							}),
					),
				).Style(NewStyle().Width(100).Height(50).OverflowHidden().Shrink(0).Build()),

				// Card 2: nested OverflowHidden boxes (height 60 -> height 40) containing an 80px child:
				// exercises multi-layer accumulateStaticClip intersection while denominator stays original elemArea (0.5).
				Div(
					Div(
						Div().
							Style(NewStyle().Width(100).Height(80).Shrink(0).Build()).
							OnVisibilityChange(VisibilityOptions{Threshold: 0}, func(_ *Cx, info VisibilityInfo) {
								halfClippedVis = append(halfClippedVis, info)
							}),
					).Style(NewStyle().Width(100).Height(40).OverflowHidden().Shrink(0).Build()),
				).Style(NewStyle().Width(100).Height(60).OverflowHidden().Shrink(0).Build()),

				// Spacer pushes Card 3 below viewport (Y=250..300 while ScrollView viewport is Y=0..150).
				Div().Style(NewStyle().Width(100).Height(160).Shrink(0).Build()),

				// Card 3: OverflowHidden card inside scroll area; scrolling shifts its static clip into viewport.
				Div(
					Div().
						Style(NewStyle().Width(100).Height(40).Shrink(0).Build()).
						OnVisibilityChange(VisibilityOptions{Threshold: 0}, func(_ *Cx, info VisibilityInfo) {
							shiftedCardVis = append(shiftedCardVis, info)
						}),
				).Style(NewStyle().Width(100).Height(50).OverflowHidden().Shrink(0).Build()),
			),
		}).Style(NewStyle().Width(200).Height(150).Build())

		hc := newObserverTestWindow(t, root, 200, 150)
		if len(clippedVis) != 1 || clippedVis[0].Visible {
			t.Fatalf("static-clipped child must remain invisible despite Margin{Bottom:500}: %+v", clippedVis)
		}
		if len(halfClippedVis) != 1 || !halfClippedVis[0].Visible {
			t.Fatalf("half-clipped child must be visible: %+v", halfClippedVis)
		}
		assertObserverRatioNear(t, halfClippedVis[0].Ratio, 0.5, 1e-4)
		if len(shiftedCardVis) != 1 || shiftedCardVis[0].Visible {
			t.Fatalf("Card 3 below scroll viewport must start invisible: %+v", shiftedCardVis)
		}

		// Scroll down by 200px: Card 3 static clip shifts into Y=50..100 -> becomes visible!
		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 200, ScrollOptions{})
		})
		hc.Settle()
		if len(shiftedCardVis) != 2 || !shiftedCardVis[1].Visible {
			t.Fatalf("Card 3 must become visible after scroll shifts staticClip: %+v", shiftedCardVis)
		}
		assertObserverRatioNear(t, shiftedCardVis[1].Ratio, 1.0, 1e-4)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("zeroAreaSentinelsAndThresholdBounds", func(t *testing.T) {
		t.Parallel()

		// Pure geometry table tests covering 0-area sentinels, closed-interval boundary,
		// positive-area open-interval edge touch, Threshold==1 1e-6 tolerance, and empty layerRootClip.
		vp := Rect{X: 0, Y: 0, Width: 100, Height: 100}
		cases := []struct {
			name          string
			elem          Rect
			hasStaticClip bool
			staticClip    Rect
			rootClip      Rect
			opts          VisibilityOptions
			wantVis       bool
			wantRatio     float32
		}{
			{
				name:      "heightZeroSentinelInside",
				elem:      Rect{X: 10, Y: 50, Width: 80, Height: 0},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0},
				wantVis:   true,
				wantRatio: 1,
			},
			{
				name:      "heightZeroSentinelOnExactBottomEdgeClosed",
				elem:      Rect{X: 10, Y: 100, Width: 80, Height: 0},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0},
				wantVis:   true,
				wantRatio: 1,
			},
			{
				name:      "widthZeroSentinelOutside",
				elem:      Rect{X: 101, Y: 10, Width: 0, Height: 50},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0},
				wantVis:   false,
				wantRatio: 0,
			},
			{
				name:      "sentinelWithNonZeroThresholdAlwaysFalse",
				elem:      Rect{X: 10, Y: 50, Width: 80, Height: 0},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0.01},
				wantVis:   false,
				wantRatio: 0,
			},
			{
				name:          "sentinelWithStaticClipClosedBoundary",
				elem:          Rect{X: 10, Y: 40, Width: 50, Height: 0},
				hasStaticClip: true,
				staticClip:    Rect{X: 0, Y: 0, Width: 100, Height: 40},
				rootClip:      vp,
				opts:          VisibilityOptions{Threshold: 0},
				wantVis:       true,
				wantRatio:     1,
			},
			{
				name:          "sentinelClippedOutByStaticClip",
				elem:          Rect{X: 10, Y: 41, Width: 50, Height: 0},
				hasStaticClip: true,
				staticClip:    Rect{X: 0, Y: 0, Width: 100, Height: 40},
				rootClip:      vp,
				opts:          VisibilityOptions{Threshold: 0, Margin: UniformMargins(50)},
				wantVis:       false,
				wantRatio:     0,
			},
			{
				name:      "positiveAreaEdgeTouchIsNotVisible",
				elem:      Rect{X: 0, Y: 100, Width: 50, Height: 50},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0},
				wantVis:   false,
				wantRatio: 0,
			},
			{
				name:      "thresholdOneToleranceAcceptsOneUlpRounding",
				elem:      Rect{X: 0, Y: 0, Width: 100, Height: 100.00005},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 1},
				wantVis:   true,
				wantRatio: 1,
			},
			{
				name:      "thresholdOneRejectsClearlyPartial",
				elem:      Rect{X: 0, Y: 0, Width: 100, Height: 101},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 1},
				wantVis:   false,
				wantRatio: 100.0 / 101.0,
			},
			{
				name:      "negativeMarginShrinksViewport",
				elem:      Rect{X: 0, Y: 0, Width: 10, Height: 10},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0, Margin: UniformMargins(-20)},
				wantVis:   false,
				wantRatio: 0,
			},
			{
				name:      "negativeMarginCollapsesViewport",
				elem:      Rect{X: 40, Y: 40, Width: 20, Height: 20},
				rootClip:  vp,
				opts:      VisibilityOptions{Threshold: 0, Margin: UniformMargins(-60)},
				wantVis:   false,
				wantRatio: 0,
			},
			{
				name:      "emptyLayerRootClipAlwaysFalse",
				elem:      Rect{X: 0, Y: 0, Width: 10, Height: 10},
				rootClip:  Rect{},
				opts:      VisibilityOptions{Threshold: 0, Margin: UniformMargins(50)},
				wantVis:   false,
				wantRatio: 0,
			},
		}
		for _, tc := range cases {
			got := computeVisibilityRect(tc.elem, tc.hasStaticClip, tc.staticClip, tc.rootClip, tc.opts)
			if got.Visible != tc.wantVis {
				t.Errorf("%s: Visible = %v, want %v (got=%+v)", tc.name, got.Visible, tc.wantVis, got)
			}
			if math.Abs(float64(got.Ratio-tc.wantRatio)) > 1e-4 {
				t.Errorf("%s: Ratio = %v, want %v", tc.name, got.Ratio, tc.wantRatio)
			}
		}
	})

	t.Run("ancestor17SlowPathAndScroll9SlowPathBoundaryAndCrossFrameReuse", func(t *testing.T) {
		t.Parallel()

		// Test exact cap (16 anc, 8 scroll) and cap+1 (17 anc, 9 scroll) plus cross-frame reuse.
		ancDepth := NewState(16)
		scrollDepth := NewState(8)
		var ancVis []VisibilityInfo
		var scrollVis []VisibilityInfo

		boxStyle := NewStyle().Width(100).Height(100).Build()
		root := Func(func(cx *Cx) Element {
			ad := ancDepth.Get(cx)
			sd := scrollDepth.Get(cx)
			ancLeaf := Div().
				Style(NewStyle().Width(20).Height(20).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					ancVis = append(ancVis, info)
				})
			scrollLeaf := Div().
				Style(NewStyle().Width(20).Height(20).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					scrollVis = append(scrollVis, info)
				})
			return Column(
				wrapNestedDivs(ad, ancLeaf),
				wrapNestedScrollViews(sd, boxStyle, scrollLeaf),
			).Style(NewStyle().Width(200).Height(250).Build())
		})

		hc := newObserverTestWindow(t, root, 200, 250)
		if len(ancVis) != 1 || !ancVis[0].Visible {
			t.Fatalf("depth 16 ancVis = %+v, want [true]", ancVis)
		}
		if len(scrollVis) != 1 || !scrollVis[0].Visible {
			t.Fatalf("depth 8 scrollVis = %+v, want [true]", scrollVis)
		}

		// Step to cap+1 (17 ancestors, 9 nested scroll views) -> hits both heap slow paths!
		// Changing depth unmounts the old leaf (false) and mounts a fresh leaf (true): +2 events each step.
		steps := [][2]int{{17, 9}, {18, 10}, {4, 2}, {17, 9}}
		for i, step := range steps {
			prevAncLen := len(ancVis)
			prevScrollLen := len(scrollVis)
			hc.Run(func(any) {
				ancDepth.Set(step[0])
				scrollDepth.Set(step[1])
			})
			if len(ancVis) != prevAncLen+2 || ancVis[prevAncLen].Visible || !ancVis[prevAncLen+1].Visible {
				t.Fatalf("step %d (anc=%d): expected [false, true] delta, got %+v", i, step[0], ancVis[prevAncLen:])
			}
			if len(scrollVis) != prevScrollLen+2 || scrollVis[prevScrollLen].Visible || !scrollVis[prevScrollLen+1].Visible {
				t.Fatalf("step %d (scroll=%d): expected [false, true] delta, got %+v", i, step[1], scrollVis[prevScrollLen:])
			}
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestObserverNestedScrollViewportOutsideOuterNotResurrectedByMargin(t *testing.T) {
	t.Parallel()

	outerCtrl := NewScrollController()
	var vis []VisibilityInfo

	// Outer ScrollView viewport: Y=[0, 100].
	// Spacer pushes Inner ScrollView to Y=[150, 250] (completely outside outer unexpanded viewport!).
	// Target inside Inner ScrollView sits at local Y=120..150 (within Inner's Bottom:200 Margin once Inner is visible).
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			Div().Style(NewStyle().Width(160).Height(150).Shrink(0).Build()),
			ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: Column(
					Div().Style(NewStyle().Width(140).Height(120).Shrink(0).Build()),
					Div().
						Style(NewStyle().Width(140).Height(30).Shrink(0).Build()).
						OnVisibilityChange(VisibilityOptions{
							Threshold: 0,
							Margin:    EdgeMargins{Bottom: 200},
						}, func(_ *Cx, info VisibilityInfo) {
							vis = append(vis, info)
						}),
				),
			}).Style(NewStyle().Width(160).Height(100).Shrink(0).Build()),
		),
	}).Style(NewStyle().Width(200).Height(100).Build())

	hc := newObserverTestWindow(t, root, 200, 100)
	if len(vis) != 1 || vis[0] != (VisibilityInfo{Visible: false, Ratio: 0}) {
		t.Fatalf("inner scroll viewport clipped out by outer must NOT be resurrected by Margin: %+v", vis)
	}

	// Scroll outer down by 120px so inner scroll viewport enters Y=[30, 100] of outer viewport;
	// now inner is live in outer rawVp AND target (at Y=150..180) is within Margin{Bottom:200} of both!
	hc.Run(func(any) {
		outerCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
	})
	hc.Settle()
	if len(vis) != 2 || !vis[1].Visible {
		t.Fatalf("once inner scroll viewport enters outer rawVp, Margin preload should fire Visible: true: %+v", vis)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

type observerScopeComp struct {
	sawSizeScope       *bool
	sawVisLiveScope    *bool
	sawVisRemovalScope *bool
}

func (c *observerScopeComp) Build(*Cx) Element {
	return Div().
		Style(NewStyle().Width(60).Height(30).Build()).
		OnSizeChange(func(cx *Cx, _ Size) {
			if c.sawSizeScope != nil {
				*c.sawSizeScope = cx.scope != nil
			}
		}).
		OnVisibilityChange(VisibilityOptions{}, func(cx *Cx, info VisibilityInfo) {
			if info.Visible {
				if c.sawVisLiveScope != nil {
					*c.sawVisLiveScope = cx.scope != nil
				}
				return
			}
			if c.sawVisRemovalScope != nil {
				*c.sawVisRemovalScope = cx.scope != nil
			}
		})
}

func TestObserverCloseSilencePanicRetentionAndSyncFrameSymmetry(t *testing.T) {
	t.Parallel()

	t.Run("windowCloseSilencesRemoval", func(t *testing.T) {
		t.Parallel()

		var vis []VisibilityInfo
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div().
				Style(NewStyle().Width(50).Height(50).Build()).
				OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					vis = append(vis, info)
				}),
			Width:                200,
			Height:               200,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		if len(vis) != 1 || !vis[0].Visible {
			t.Fatalf("initial vis = %+v, want [true]", vis)
		}
		hc.Close()
		if len(vis) != 1 {
			t.Fatalf("Window.Close must NOT emit removal Visible: false, got %+v", vis)
		}
	})

	t.Run("callbackPanicKeepsRemainingQueueAndNoReplay", func(t *testing.T) {
		t.Parallel()

		firstCalls := 0
		secondCalls := 0
		woke := 0
		root := Column(
			Div().Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(func(*Cx, Size) {
				firstCalls++
				if firstCalls == 1 {
					panic("observer callback boom")
				}
			}),
			Div().Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(func(*Cx, Size) {
				secondCalls++
			}),
		).Style(NewStyle().Width(200).Height(200).Build())

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Div(),
			Width:                200,
			Height:               200,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hc.Close)
		hc.win.setOnNeedsFrame(func() { woke++ })

		hc.win.pipeline.rootEl = root
		hc.win.pipeline.tree.rootSub.state = computedDirty
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught == nil {
			t.Fatal("expected observer callback panic to propagate")
		}
		if firstCalls != 1 || secondCalls != 0 {
			t.Fatalf("after panic: first=%d second=%d, want 1, 0", firstCalls, secondCalls)
		}
		if woke == 0 {
			t.Fatal("remaining queued observer events after panic must wake host")
		}

		// Next turn drains remaining second callback without replaying first.
		hc.Frame()
		if firstCalls != 1 || secondCalls != 1 {
			t.Fatalf("after drain: first=%d second=%d, want 1, 1", firstCalls, secondCalls)
		}
	})

	t.Run("componentScopeAndRunSyncFrameSymmetry", func(t *testing.T) {
		t.Parallel()

		sawSizeScope := false
		sawVisLiveScope := false
		sawVisRemovalScope := true
		app := NewApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		t0 := time.Unix(100, 0).UTC()
		t1 := time.Unix(200, 0).UTC()
		pipe.manualClock = true
		pipe.now = t0

		var visTimes []time.Time
		var visEvents []VisibilityInfo
		show := NewState(true)
		root := Func(func(cx *Cx) Element {
			var compEl Element
			var tail Element
			if show.Get(cx) {
				compEl = Mount(func(*InitContext) *observerScopeComp {
					return &observerScopeComp{
						sawSizeScope:       &sawSizeScope,
						sawVisLiveScope:    &sawVisLiveScope,
						sawVisRemovalScope: &sawVisRemovalScope,
					}
				})
				tail = Div().
					Style(NewStyle().Width(50).Height(50).Build()).
					OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
						visEvents = append(visEvents, info)
						visTimes = append(visTimes, cbCx.frameTime())
					})
			}
			return Column(compEl, tail).Style(NewStyle().Width(200).Height(200).Build())
		})

		pipe.runSyncFrame(root, 200, 200, 1)
		if !sawSizeScope {
			t.Fatal("live OnSizeChange inside Component must receive non-nil component Scope")
		}
		if !sawVisLiveScope {
			t.Fatal("live OnVisibilityChange inside Component must receive non-nil component Scope")
		}
		if len(visEvents) != 1 || !visEvents[0].Visible || !visTimes[0].Equal(t0) {
			t.Fatalf("runSyncFrame initial vis = %+v times=%v", visEvents, visTimes)
		}

		pipe.now = t1
		show.Set(false)
		pipe.runSyncFrame(root, 200, 200, 1)
		if sawVisRemovalScope {
			t.Fatal("removal OnVisibilityChange must receive nil Scope")
		}
		if len(visEvents) != 2 || visEvents[1].Visible || !visTimes[1].Equal(t1) {
			t.Fatalf("runSyncFrame removal vis = %+v times=%v", visEvents, visTimes)
		}

		// White-box: poisoned inner componentSlot falls back to surviving outer componentSlot.
		outerNode := tree.arena.alloc()
		outerNode.kind = kindComponent
		outerSlot := &componentSlot{ownerTree: tree, ownerNodeID: outerNode.id}
		outerNode.ensureCold().comp = outerSlot
		innerNode := tree.arena.alloc()
		innerNode.kind = kindComponent
		innerNode.parentPtr = outerNode
		innerSlot := &componentSlot{ownerTree: tree, ownerNodeID: innerNode.id, unmounted: true}
		innerNode.ensureCold().comp = innerSlot
		leafNode := tree.arena.alloc()
		leafNode.kind = kindDiv
		leafNode.parentPtr = innerNode
		leafOc := &observerCold{}
		leafNode.ensureCold().observer = leafOc
		syncObserverCommittedCx(tree, leafNode, leafOc)
		if leafOc.lastCommittedComp != outerSlot {
			t.Fatalf("poisoned inner componentSlot must fall back to outerSlot: got %p want %p", leafOc.lastCommittedComp, outerSlot)
		}

		// White-box: verify arena (refTree) must never write nextRegGen, pendingVisRemoved, or app errors.
		refApp := NewApp()
		refTree := newVerifyTreeStore(refApp)
		refNode := refTree.arena.alloc()
		refNode.kind = kindDiv
		refTree.root = refNode.id
		refTree.syncDivObserverConfig(refNode, &divInteract{
			observer: &divObserverConfig{
				onSizeChange: func(*Cx, Size) {},
				onVisibility: func(*Cx, VisibilityInfo) {},
				visOpts:      VisibilityOptions{Threshold: 0},
			},
		})
		// Inject invalid opts on refTree -> must NOT record app error or bump nextRegGen.
		refTree.syncDivObserverConfig(refNode, &divInteract{
			observer: &divObserverConfig{
				onVisibility: func(*Cx, VisibilityInfo) {},
				visOpts:      VisibilityOptions{Threshold: 2},
			},
		})
		// Re-register valid, force notifiedVis = true, then retire and prune on refTree.
		refTree.syncDivObserverConfig(refNode, &divInteract{
			observer: &divObserverConfig{
				onVisibility: func(*Cx, VisibilityInfo) {},
				visOpts:      VisibilityOptions{Threshold: 0},
			},
		})
		refNode.observerCold().notifiedVis = visStateTrue
		refNode.observerCold().lastVisReport = func(*Cx, VisibilityInfo) {}
		refTree.root = 0
		refTree.pruneOrphanObservers()
		if refTree.observers.nextRegGen != 0 {
			t.Fatalf("refTree mutated nextRegGen = %d, want 0", refTree.observers.nextRegGen)
		}
		if len(refTree.observers.pendingVisRemoved) != 0 {
			t.Fatalf("refTree mutated pendingVisRemoved len = %d, want 0", len(refTree.observers.pendingVisRemoved))
		}
		if len(refApp.errLedger.entries) != 0 {
			t.Fatalf("refTree emitted app errors: %v", refApp.errLedger.entries)
		}
	})

	t.Run("midDrainCloseMultiRemovalOrderWithThemeAndNilGuards", func(t *testing.T) {
		t.Parallel()

		// Nil receiver and chained clear guards.
		var nilDiv *DivElement
		if nilDiv.OnSizeChange(func(*Cx, Size) {}) != nil {
			t.Fatal("nil DivElement.OnSizeChange must return nil")
		}
		if nilDiv.OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {}) != nil {
			t.Fatal("nil DivElement.OnVisibilityChange must return nil")
		}
		if d := Div().OnSizeChange(func(*Cx, Size) {}).OnSizeChange(nil); d.interact != nil {
			t.Fatal("clearing sole OnSizeChange must prune interact to nil")
		}

		// Multi-node simultaneous removal order + WithTheme scope override.
		show := NewState(true)
		var removalOrder []string
		var sawDarkOverride bool
		orderRoot := Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div().Style(NewStyle().Width(200).Height(200).Build())
			}
			return WithTheme(DarkTheme(), Column(
				Div().Style(NewStyle().Width(40).Height(20).Build()).OnVisibilityChange(VisibilityOptions{}, func(cbCx *Cx, info VisibilityInfo) {
					if !info.Visible {
						removalOrder = append(removalOrder, "first")
						sawDarkOverride = *cbCx.Theme() == *DarkTheme()
					}
				}),
				Div().Style(NewStyle().Width(40).Height(20).Build()).OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
					if !info.Visible {
						removalOrder = append(removalOrder, "second")
					}
				}),
			).Style(NewStyle().Width(200).Height(200).Build()))
		})
		hcOrder := newObserverTestWindow(t, orderRoot, 200, 200)
		hcOrder.Run(func(any) { show.Set(false) })
		if !slices.Equal(removalOrder, []string{"first", "second"}) {
			t.Fatalf("multi-removal doc order = %v, want [first second]", removalOrder)
		}
		if !sawDarkOverride {
			t.Fatal("WithTheme override was not preserved in removal Cx")
		}

		// Closing window mid-drain must halt remaining observer callbacks and clear queue.
		var hcClose *headlessCore
		secondFired := false
		closeRoot := Column(
			Div().Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(func(*Cx, Size) {
				if hcClose != nil {
					hcClose.Close()
				}
			}),
			Div().Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(func(*Cx, Size) {
				secondFired = true
			}),
		).Style(NewStyle().Width(200).Height(200).Build())
		hcClose = newHeadlessCore(corebridge.HeadlessConfig{
			Root:                 Div(),
			Width:                200,
			Height:               200,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
		})
		t.Cleanup(hcClose.Close)
		hcClose.win.pipeline.rootEl = closeRoot
		hcClose.win.pipeline.tree.rootSub.state = computedDirty
		hcClose.Frame()
		if secondFired {
			t.Fatal("closing window during observer drain must prevent subsequent callbacks")
		}
	})
}

type cleanOverlayObserverComp struct {
	builds *int
	onSize func(*Cx, Size)
	onVis  func(*Cx, VisibilityInfo)
}

func (c *cleanOverlayObserverComp) Build(*Cx) Element {
	*c.builds++
	return Div().
		Style(NewStyle().Width(80).Height(30).Build()).
		OnSizeChange(c.onSize).
		OnVisibilityChange(VisibilityOptions{}, c.onVis)
}

func TestObserverOverlayPrePublishPanicPreservesCleanChildObservers(t *testing.T) {
	t.Parallel()

	openA := NewState(false)
	openB := NewState(false)
	compBuilds := 0
	var sizes []Size
	var vis []VisibilityInfo

	root := Func(func(cx *Cx) Element {
		var contentA func(*Cx) Element
		if openA.Get(cx) {
			contentA = func(*Cx) Element {
				return Mount(func(*InitContext) *cleanOverlayObserverComp {
					return &cleanOverlayObserverComp{
						builds: &compBuilds,
						onSize: func(_ *Cx, sz Size) { sizes = append(sizes, sz) },
						onVis:  func(_ *Cx, info VisibilityInfo) { vis = append(vis, info) },
					}
				})
			}
		}
		var contentB func(*Cx) Element
		if openB.Get(cx) {
			contentB = func(*Cx) Element {
				panic("uncaught OverlayB content panic before publishOverlayOrder")
			}
		}
		return Column(
			Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content:  contentA,
			}),
			Overlay(OverlaySpec{
				Position: &Point{X: 120, Y: 10},
				Content:  contentB,
			}),
		).Style(NewStyle().Width(300).Height(200).Build())
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                300,
		Height:               200,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	// Frame 1: open OverlayA (builds clean Component child, still pre-publish) AND panic in OverlayB.
	openA.Set(true)
	openB.Set(true)
	var caught any
	func() {
		defer func() { caught = recover() }()
		hc.Frame()
	}()
	if caught == nil {
		t.Fatal("expected uncaught panic from OverlayB")
	}
	if compBuilds != 1 {
		t.Fatalf("OverlayA clean Component builds = %d after Frame 1, want 1", compBuilds)
	}

	// Frame 2: stop OverlayB panic and settle. OverlayA reuses its clean Component without rebuilding,
	// so pruneOrphanObservers MUST have preserved its observer!
	openB.Set(false)
	hc.Settle()

	if compBuilds != 1 {
		t.Fatalf("clean Component inside OverlayA unexpectedly rebuilt: builds = %d, want 1", compBuilds)
	}
	if !slices.Equal(sizes, []Size{{Width: 80, Height: 30}}) {
		t.Fatalf("OverlayA clean child OnSizeChange = %+v, want [{80 30}]", sizes)
	}
	if len(vis) != 1 || !vis[0].Visible {
		t.Fatalf("OverlayA clean child OnVisibilityChange = %+v, want [Visible:true]", vis)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after pre-publish panic recovery failed: %v", err)
	}
}

func TestObserverOverlayLocalRebuildReordersDocOrder(t *testing.T) {
	t.Parallel()

	// All three states are read ONLY inside Overlay.Content so the main tree never runs Phase 1.
	orderRev := NewState(false)
	widthState := NewState(float32(50))
	showItems := NewState(true)

	var sizeOrder []string
	var removalOrder []string

	makeItem := func(key string, w float32) Element {
		return Div().
			Key(key).
			Style(NewStyle().Width(w).Height(20).Build()).
			OnSizeChange(func(*Cx, Size) {
				sizeOrder = append(sizeOrder, key)
			}).
			OnVisibilityChange(VisibilityOptions{}, func(_ *Cx, info VisibilityInfo) {
				if !info.Visible {
					removalOrder = append(removalOrder, key)
				}
			})
	}

	root := Column(
		Div().Style(NewStyle().Width(100).Height(20).Build()),
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(cx *Cx) Element {
				if !showItems.Get(cx) {
					return Div().Style(NewStyle().Width(120).Height(60).Build())
				}
				w := widthState.Get(cx)
				if orderRev.Get(cx) {
					return Column(makeItem("B", w), makeItem("A", w)).Style(NewStyle().Width(120).Height(60).Build())
				}
				return Column(makeItem("A", w), makeItem("B", w)).Style(NewStyle().Width(120).Height(60).Build())
			},
		}),
	).Style(NewStyle().Width(300).Height(200).Build())

	hc := newObserverTestWindow(t, root, 300, 200)
	if !slices.Equal(sizeOrder, []string{"A", "B"}) {
		t.Fatalf("initial overlay sizeOrder = %v, want [A B]", sizeOrder)
	}

	// Reorder [A, B] -> [B, A] and resize solely inside Overlay.Content (main tree Renders MUST stay unchanged).
	sizeOrder = sizeOrder[:0]
	rendersBefore := hc.Counters().Renders
	hc.Run(func(any) {
		orderRev.Set(true)
		widthState.Set(80)
	})
	if hc.Counters().Renders != rendersBefore {
		t.Fatalf("overlay-local rebuild unexpectedly bumped main tree Renders: %d -> %d", rendersBefore, hc.Counters().Renders)
	}
	if !slices.Equal(sizeOrder, []string{"B", "A"}) {
		t.Fatalf("reordered overlay sizeOrder = %v, want [B A]", sizeOrder)
	}

	// Simultaneously unmount both observers solely via overlay-local rebuild -> removal order must follow [B, A].
	hc.Run(func(any) {
		showItems.Set(false)
	})
	if hc.Counters().Renders != rendersBefore {
		t.Fatalf("overlay-local unmount unexpectedly bumped main tree Renders: %d -> %d", rendersBefore, hc.Counters().Renders)
	}
	if !slices.Equal(removalOrder, []string{"B", "A"}) {
		t.Fatalf("reordered overlay removalOrder = %v, want [B A]", removalOrder)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestObserverInPlacePaintFallbackReevaluatesAndReorders(t *testing.T) {
	t.Parallel()

	gkA := NewGlobalKey()
	gkB := NewGlobalKey()
	// boomPaint is read ONLY inside Canvas paint so flipping it triggers a pure Phase 4a repaint
	// with zero Phase 1 / Phase 3a runs; ErrorBoundary recovers in-place inside runFallbackInPaintTx
	// without restarting the present loop (p.frameRecoveryRounds > 0, hadPhase1 == false).
	boomPaint := NewState(false)
	var sizeOrder []string
	var sizesByKey = make(map[string]Size)

	recordSize := func(name string) func(*Cx, Size) {
		return func(_ *Cx, sz Size) {
			sizeOrder = append(sizeOrder, name)
			sizesByKey[name] = sz
		}
	}

	root := Div(
		ErrorBoundary(
			func(*Cx) Element {
				return Column(
					Canvas(func(p *Painter) {
						if boomPaint.Get(p) {
							panic("in-place paint boom")
						}
					}).Style(NewStyle().Width(20).Height(10).Build()),
					Div().GlobalKey(gkA).Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(recordSize("A")),
					Div().GlobalKey(gkB).Style(NewStyle().Width(40).Height(20).Build()).OnSizeChange(recordSize("B")),
				).Style(NewStyle().Width(120).Height(80).Build())
			},
			func(error, func()) Element {
				return Column(
					Div().GlobalKey(gkB).Style(NewStyle().Width(60).Height(20).Build()).OnSizeChange(recordSize("B")),
					Div().GlobalKey(gkA).Style(NewStyle().Width(60).Height(20).Build()).OnSizeChange(recordSize("A")),
				).Style(NewStyle().Width(120).Height(80).Build())
			},
		),
	).Style(NewStyle().Width(120).Height(80).Build())

	hc := newObserverTestWindow(t, root, 200, 200)
	if !slices.Equal(sizeOrder, []string{"A", "B"}) {
		t.Fatalf("initial order = %v, want [A B]", sizeOrder)
	}

	sizeOrder = sizeOrder[:0]
	rendersBefore := hc.Counters().Renders
	layoutsBefore := hc.Counters().Layouts
	hc.Run(func(any) {
		boomPaint.Set(true)
	})
	if hc.Counters().Renders != rendersBefore {
		t.Fatalf("in-place paint fallback unexpectedly ran main Phase 1: Renders %d -> %d", rendersBefore, hc.Counters().Renders)
	}
	if hc.Counters().Layouts != layoutsBefore {
		t.Fatalf("in-place paint fallback unexpectedly restarted main Phase 3a layout: Layouts %d -> %d", layoutsBefore, hc.Counters().Layouts)
	}
	if !slices.Equal(sizeOrder, []string{"B", "A"}) {
		t.Fatalf("in-place paint fallback sizeOrder = %v, want [B A]", sizeOrder)
	}
	if sizesByKey["B"] != (Size{Width: 60, Height: 20}) || sizesByKey["A"] != (Size{Width: 60, Height: 20}) {
		t.Fatalf("in-place paint fallback sizes = %+v, want B/A={60 20}", sizesByKey)
	}

	// Settle any deferred layout dirty flag left by runFallbackInPaintTx, then verify Oracle.
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after in-place paint fallback failed: %v", err)
	}
}

func TestObserverStreamingStaticClipAndScrollNestingSemantics(t *testing.T) {
	t.Parallel()

	t.Run("outerStaticClipKillsOffscreenInnerScrollViewPositiveAndSentinelAndTangent", func(t *testing.T) {
		t.Parallel()

		// Outer OverflowHidden [0,0,200,200] clips inner horizontal ScrollView placed at
		// X=200 (exact tangent edge) and X=250 (strictly offscreen), scrolled right with
		// positive Margin{Left: 200}. Neither positive-area nor 0-area sentinel targets
		// may resurrect through the clipped-out inner scroll viewport.
		for _, innerX := range []float32{200, 250} {
			ctrl := NewScrollController()
			var posVis []VisibilityInfo
			var sentinelVis []VisibilityInfo

			root := Div(
				Row(
					Div().Style(NewStyle().Width(innerX).Height(200).Shrink(0).Build()),
					ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisHorizontal,
						Controller: ctrl,
						Child: Row(
							Div().Style(NewStyle().Width(100).Height(200).Shrink(0).Build()),
							Div().
								Style(NewStyle().Width(40).Height(40).Shrink(0).Build()).
								OnVisibilityChange(VisibilityOptions{
									Threshold: 0,
									Margin:    EdgeMargins{Left: 200},
								}, func(_ *Cx, info VisibilityInfo) {
									posVis = append(posVis, info)
								}),
							Div().
								Style(NewStyle().Width(0).Height(40).Shrink(0).Build()).
								OnVisibilityChange(VisibilityOptions{
									Threshold: 0,
									Margin:    EdgeMargins{Left: 200},
								}, func(_ *Cx, info VisibilityInfo) {
									sentinelVis = append(sentinelVis, info)
								}),
							Div().Style(NewStyle().Width(400).Height(200).Shrink(0).Build()),
						),
					}).Style(NewStyle().Width(200).Height(200).Shrink(0).Build()),
				),
			).Style(NewStyle().Width(200).Height(200).OverflowHidden().Build())

			hc := newObserverTestWindow(t, root, 500, 300)
			// Scroll inner ScrollView so target shifts leftward toward X=200 / X=180 in window coords.
			hc.Run(func(any) {
				ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{})
			})
			hc.Settle()

			for i, info := range posVis {
				if info.Visible || info.Ratio != 0 {
					t.Fatalf("innerX=%v positive target resurrected at [%d]: %+v", innerX, i, info)
				}
			}
			for i, info := range sentinelVis {
				if info.Visible || info.Ratio != 0 {
					t.Fatalf("innerX=%v zero-area sentinel resurrected at [%d]: %+v", innerX, i, info)
				}
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("innerX=%v VerifyIncremental failed: %v", innerX, err)
			}
		}
	})

	t.Run("outerStaticClipPartiallyClipsInnerScrollViewPositiveAndNegativeMargin", func(t *testing.T) {
		t.Parallel()

		// Outer OverflowHidden [0,0,200,200] partially clips inner horizontal ScrollView [150,0,250,200],
		// leaving physical visible scroll opening [150,200] (width 50).
		// 1) Positive Margin{Left: 30} preloads target shifted to X=130..145 (inside outer clip [0,200],
		//    left of visible opening [150,200] by 5px).
		// 2) Negative Margin{Right: -30} shrinks visible opening [150,200] to [150,170]:
		//    target at X=175..195 must be false, while target at X=155..165 must be true.
		ctrl := NewScrollController()
		var preloadVis []VisibilityInfo
		var shrinkOutVis []VisibilityInfo
		var shrinkInVis []VisibilityInfo

		root := Div(
			Row(
				Div().Style(NewStyle().Width(150).Height(200).Shrink(0).Build()),
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: Row(
						// Initially at local X=0..15 (window X=150..165); after ScrollToX(20) shifts to X=130..145.
						Div().
							Style(NewStyle().Width(15).Height(40).Shrink(0).Build()).
							OnVisibilityChange(VisibilityOptions{
								Threshold: 0,
								Margin:    EdgeMargins{Left: 30},
							}, func(_ *Cx, info VisibilityInfo) {
								preloadVis = append(preloadVis, info)
							}),
						// Initially at local X=15..25 (window X=165..175); after ScrollToX(10) shifts to X=155..165 (inside [150,170]).
						Div().
							Style(NewStyle().Width(10).Height(40).Shrink(0).Build()).
							OnVisibilityChange(VisibilityOptions{
								Threshold: 0,
								Margin:    EdgeMargins{Right: -30},
							}, func(_ *Cx, info VisibilityInfo) {
								shrinkInVis = append(shrinkInVis, info)
							}),
						// Initially at local X=25..45 (window X=175..195): outside [150,170] even though inside [150,200]!
						Div().
							Style(NewStyle().Width(20).Height(40).Shrink(0).Build()).
							OnVisibilityChange(VisibilityOptions{
								Threshold: 0,
								Margin:    EdgeMargins{Right: -30},
							}, func(_ *Cx, info VisibilityInfo) {
								shrinkOutVis = append(shrinkOutVis, info)
							}),
						Div().Style(NewStyle().Width(400).Height(200).Shrink(0).Build()),
					),
				}).Style(NewStyle().Width(250).Height(200).Shrink(0).Build()),
			),
		).Style(NewStyle().Width(200).Height(200).OverflowHidden().Build())

		hc := newObserverTestWindow(t, root, 500, 300)
		if len(preloadVis) != 1 || !preloadVis[0].Visible {
			t.Fatalf("initial preloadVis = %+v, want [true]", preloadVis)
		}
		if len(shrinkInVis) != 1 || !shrinkInVis[0].Visible {
			t.Fatalf("initial shrinkInVis (X=165..175 intersects [150,170]) = %+v, want [true]", shrinkInVis)
		}
		if len(shrinkOutVis) != 1 || shrinkOutVis[0].Visible {
			t.Fatalf("shrinkOutVis at X=175..195 must be false under visible opening [150,200] shrunk Right:-30 to [150,170], got %+v", shrinkOutVis)
		}

		// Scroll right by 20px: preload target shifts to X=130..145 (left of [150,200], still within Margin{Left:30} & outer clip [0,200]).
		// Meanwhile shrinkOut target shifts to X=155..175 -> enters [150,170] and flips true!
		hc.Run(func(any) {
			ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 20, ScrollOptions{})
		})
		hc.Settle()
		if len(preloadVis) != 1 || !preloadVis[0].Visible {
			t.Fatalf("preload target at X=130..145 must stay Visible: true under Margin{Left:30}, got %+v", preloadVis)
		}
		if len(shrinkOutVis) != 2 || !shrinkOutVis[1].Visible {
			t.Fatalf("shrinkOut target shifted to X=155..175 must flip Visible: true, got %+v", shrinkOutVis)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("staticClipCardInsideScrollViewKeepsPositiveMarginPreload", func(t *testing.T) {
		t.Parallel()

		// ScrollView [0,0,200,100] contains an OverflowHidden card at Y=140..190 (below viewport,
		// within Margin{Bottom: 80} preload range [0,180]). Inner staticClip must NOT truncate rawVp.
		var cardChildVis []VisibilityInfo
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisVertical,
			Child: Column(
				Div().Style(NewStyle().Width(180).Height(140).Shrink(0).Build()),
				Div(
					Div().
						Style(NewStyle().Width(100).Height(30).Shrink(0).Build()).
						OnVisibilityChange(VisibilityOptions{
							Threshold: 0,
							Margin:    EdgeMargins{Bottom: 80},
						}, func(_ *Cx, info VisibilityInfo) {
							cardChildVis = append(cardChildVis, info)
						}),
				).Style(NewStyle().Width(120).Height(50).OverflowHidden().Shrink(0).Build()),
				Div().Style(NewStyle().Width(180).Height(200).Shrink(0).Build()),
			),
		}).Style(NewStyle().Width(200).Height(100).Build())

		hc := newObserverTestWindow(t, root, 200, 100)
		if len(cardChildVis) != 1 || !cardChildVis[0].Visible {
			t.Fatalf("OverflowHidden card inside ScrollView must keep Margin{Bottom:80} preload, got %+v", cardChildVis)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("nestedScrollViewsNegativeMarginDoesNotDoubleShrink", func(t *testing.T) {
		t.Parallel()

		// Two nested ScrollViews both at [0,0,200,200] with negative Margin Left:-20, Right:-20.
		// Effective visible X band must be [20, 180], NOT double-shrunk to [40, 160].
		var inside25Vis []VisibilityInfo
		var outside5Vis []VisibilityInfo
		opts := VisibilityOptions{
			Threshold: 0,
			Margin:    EdgeMargins{Left: -20, Right: -20},
		}
		root := ScrollView(ScrollViewSpec{
			Axis: ScrollAxisBoth,
			Child: ScrollView(ScrollViewSpec{
				Axis: ScrollAxisBoth,
				Child: Row(
					Div().Style(NewStyle().Width(5).Height(40).Shrink(0).Build()),
					// X=[5, 15]: outside [20, 180] -> false.
					Div().
						Style(NewStyle().Width(10).Height(40).Shrink(0).Build()).
						OnVisibilityChange(opts, func(_ *Cx, info VisibilityInfo) {
							outside5Vis = append(outside5Vis, info)
						}),
					Div().Style(NewStyle().Width(10).Height(40).Shrink(0).Build()),
					// X=[25, 35]: inside [20, 180] (would be false if double-shrunk to [40, 160]!).
					Div().
						Style(NewStyle().Width(10).Height(40).Shrink(0).Build()).
						OnVisibilityChange(opts, func(_ *Cx, info VisibilityInfo) {
							inside25Vis = append(inside25Vis, info)
						}),
					Div().Style(NewStyle().Width(300).Height(300).Shrink(0).Build()),
				),
			}).Style(NewStyle().Width(200).Height(200).Shrink(0).Build()),
		}).Style(NewStyle().Width(200).Height(200).Build())

		hc := newObserverTestWindow(t, root, 200, 200)
		if len(outside5Vis) != 1 || outside5Vis[0].Visible {
			t.Fatalf("X=[5,15] must be invisible under Left:-20, got %+v", outside5Vis)
		}
		if len(inside25Vis) != 1 || !inside25Vis[0].Visible {
			t.Fatalf("X=[25,35] must stay visible (no double-shrink to [40,160]), got %+v", inside25Vis)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("zeroWidthScrollAndZeroWidthStaticClipAndEmptyViewportDefensiveBranches", func(t *testing.T) {
		t.Parallel()

		tree := newTreeStore(NewApp())
		viewport := Rect{Width: 200, Height: 200}

		// 1) Empty layerRootClip pre-check.
		leaf := &RenderNode{id: 1, kind: kindDiv, bounds: Rect{Width: 20, Height: 20}}
		if got := computeNodeVisibility(tree, leaf, Rect{}, VisibilityOptions{}); got != (VisibilityInfo{}) {
			t.Fatalf("empty viewport must return empty VisibilityInfo, got %+v", got)
		}

		// 2) Sentinel with Threshold > 0 pre-check in streaming path.
		sentinel := &RenderNode{id: 2, kind: kindDiv, bounds: Rect{X: 10, Y: 10, Width: 0, Height: 20}}
		if got := computeNodeVisibility(tree, sentinel, viewport, VisibilityOptions{Threshold: 0.25}); got != (VisibilityInfo{}) {
			t.Fatalf("sentinel with Threshold>0 must return empty, got %+v", got)
		}

		// 3) Negative Margin collapsing root viewport in streaming path.
		if got := computeNodeVisibility(tree, leaf, viewport, VisibilityOptions{Margin: UniformMargins(-150)}); got != (VisibilityInfo{}) {
			t.Fatalf("collapsed root viewport must return empty, got %+v", got)
		}

		// 4) Zero-width ScrollView ancestor (vp.Empty()).
		zeroScroll := &RenderNode{id: 3, kind: kindScrollView, flags: flagScrollable | flagClips, bounds: Rect{Width: 0, Height: 100}}
		leafInZeroScroll := &RenderNode{id: 4, kind: kindDiv, parentPtr: zeroScroll, bounds: Rect{Width: 20, Height: 20}}
		if got := computeNodeVisibility(tree, leafInZeroScroll, viewport, VisibilityOptions{Margin: UniformMargins(50)}); got != (VisibilityInfo{}) {
			t.Fatalf("zero-width scroll viewport must return empty, got %+v", got)
		}

		// 5) Zero-width static clip ancestor (scRect.Empty()).
		zeroClip := &RenderNode{id: 5, kind: kindDiv, flags: flagClips, bounds: Rect{Width: 0, Height: 100}}
		leafInZeroClip := &RenderNode{id: 6, kind: kindDiv, parentPtr: zeroClip, bounds: Rect{Width: 20, Height: 20}}
		if got := computeNodeVisibility(tree, leafInZeroClip, viewport, VisibilityOptions{Margin: UniformMargins(50)}); got != (VisibilityInfo{}) {
			t.Fatalf("zero-width static clip must return empty, got %+v", got)
		}

		// 6) Disjoint nested static clips (accumulateStaticClip64 returns false).
		outerClip := &RenderNode{id: 7, kind: kindDiv, flags: flagClips, bounds: Rect{X: 0, Y: 0, Width: 50, Height: 50}}
		innerClip := &RenderNode{id: 8, kind: kindDiv, parentPtr: outerClip, flags: flagClips, bounds: Rect{X: 100, Y: 0, Width: 50, Height: 50}}
		leafInDisjointClips := &RenderNode{id: 9, kind: kindDiv, parentPtr: innerClip, bounds: Rect{X: 110, Y: 10, Width: 10, Height: 10}}
		if got := computeNodeVisibility(tree, leafInDisjointClips, viewport, VisibilityOptions{Margin: UniformMargins(100)}); got != (VisibilityInfo{}) {
			t.Fatalf("disjoint static clips must return empty, got %+v", got)
		}

		// 7) Hidden ancestor inside streaming loop.
		hiddenAnc := &RenderNode{id: 10, kind: kindDiv, flags: flagHidden | flagStyleHidden, bounds: Rect{Width: 100, Height: 100}}
		leafInHidden := &RenderNode{id: 11, kind: kindDiv, parentPtr: hiddenAnc, bounds: Rect{Width: 20, Height: 20}}
		if got := computeNodeVisibility(tree, leafInHidden, viewport, VisibilityOptions{}); got != (VisibilityInfo{}) {
			t.Fatalf("hidden ancestor must return empty, got %+v", got)
		}

		// 8) Negative Margin collapsing inner scroll viewport in advanceScrollViewport64.
		smallScroll := &RenderNode{id: 12, kind: kindScrollView, flags: flagScrollable | flagClips, bounds: Rect{X: 10, Y: 10, Width: 30, Height: 30}}
		leafInSmallScroll := &RenderNode{id: 13, kind: kindDiv, parentPtr: smallScroll, bounds: Rect{X: 15, Y: 15, Width: 10, Height: 10}}
		if got := computeNodeVisibility(tree, leafInSmallScroll, viewport, VisibilityOptions{Margin: UniformMargins(-20)}); got != (VisibilityInfo{}) {
			t.Fatalf("collapsed inner scroll viewport must return empty, got %+v", got)
		}
	})
}
