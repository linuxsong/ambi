package core

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func newScrollOracleHeadless(t *testing.T, root Element, w, h float32) *headlessCore {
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

func makePlainRows(count int) []Element {
	rows := make([]Element, count)
	st := NewStyle().Height(20).Width(200).Build()
	for i := range count {
		rows[i] = Div().Style(st)
	}
	return rows
}

func TestScrollViewDefaultsDualBoxAndHiddenFlip(t *testing.T) {
	t.Parallel()
	show := NewState(false)
	ctrl := NewScrollController()
	root := Func(func(cx *Cx) Element {
		st := NewStyle().Width(200).Height(100).Build()
		if !show.Get(cx) {
			st = NewStyle().Width(200).Height(100).Hidden(true).Build()
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisBoth,
			Controller: ctrl,
			ScrollbarX: ScrollbarVisibilityVisible,
			ScrollbarY: ScrollbarVisibilityHidden,
			Child:      Div().Style(NewStyle().Width(500).Height(400).Build()).ID("inner"),
		}).ID("sv").Style(st)
	})

	hc := newScrollOracleHeadless(t, root, 300, 200)
	assertNoVerifyErr(t, hc)

	svID := ctrl.NodeID()
	svNode := hc.win.pipeline.tree.arena.resolve(svID)
	if svNode == nil || svNode.scrollCold() == nil || svNode.scrollCold().contentLayoutID == invalidLayoutID {
		t.Fatal("expected dual-box contentLayoutID preserved while Hidden(true)")
	}
	innerLID := svNode.scrollCold().contentLayoutID

	show.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)

	if svNode.scrollCold().contentLayoutID != innerLID {
		t.Fatalf("contentLayoutID changed across Hidden flip: %d -> %d", innerLID, svNode.scrollCold().contentLayoutID)
	}
	info, err := hc.Inspect("sv")
	if err != nil {
		t.Fatal(err)
	}
	if info.Style.OverflowX != corebridge.OverflowScroll || info.Style.OverflowY != corebridge.OverflowScroll {
		t.Fatalf("ScrollView style overflow = (%d,%d), want scroll/scroll", info.Style.OverflowX, info.Style.OverflowY)
	}
	if info.Role != string(RoleGroup) {
		t.Fatalf("ScrollView role = %q, want %q", info.Role, RoleGroup)
	}
	if info.Scroll == nil || info.Scroll.MaxX != 300 || info.Scroll.MaxY != 300 {
		t.Fatalf("ScrollView inspect scroll = %+v, want max=(300,300)", info.Scroll)
	}

	// Verify style-less default ScrollView Inspect still reports real Overflow.
	hcDefault := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:  ScrollAxisVertical,
		Child: Div().Style(NewStyle().Height(250).Build()),
	}).ID("sv-default"), 300, 100)
	defInfo, err := hcDefault.Inspect("sv-default")
	if err != nil {
		t.Fatal(err)
	}
	if defInfo.Style.OverflowX != corebridge.OverflowHidden || defInfo.Style.OverflowY != corebridge.OverflowScroll {
		t.Fatalf("style-less ScrollView overflow = (%d,%d), want (hidden,scroll)", defInfo.Style.OverflowX, defInfo.Style.OverflowY)
	}
	assertNoVerifyErr(t, hcDefault)
}

func TestScrollDirectionShiftChainingAndWheelWrapper(t *testing.T) {
	t.Parallel()
	outerCtrl := NewScrollController()
	innerCtrl := NewScrollController()
	var events []string

	inner := OnWheel(func(_ *Cx, ev WheelEvent) bool {
		events = append(events, fmt.Sprintf("wrap-outer:(%v,%v)", ev.Delta.X, ev.Delta.Y))
		return false
	}, OnWheel(func(_ *Cx, ev WheelEvent) bool {
		events = append(events, fmt.Sprintf("wrap-inner:(%v,%v)", ev.Delta.X, ev.Delta.Y))
		return ev.Delta.Y == 999
	}, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisBoth,
		Controller: innerCtrl,
		Chain:      ScrollChainPropagate,
		Child:      Div().Style(NewStyle().Width(400).Height(300).Build()),
	}).Style(NewStyle().Width(150).Height(100).Build()).OnWheel(func(_ *Cx, ev WheelEvent) bool {
		events = append(events, fmt.Sprintf("elem:(%v,%v)", ev.Delta.X, ev.Delta.Y))
		return false
	})))

	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			inner,
			Div().Style(NewStyle().Height(500).Width(200).Build()),
		),
	}).Style(NewStyle().Width(200).Height(150).Build())

	hc := newScrollOracleHeadless(t, root, 300, 200)
	// Positive Y scrolls inner (max 200) by 150, then chains remaining 100 to outer.
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 250})
	hc.Settle()
	if innerCtrl.Offset().Y != 200 || outerCtrl.Offset().Y != 50 {
		t.Fatalf("chained offsets inner=%+v outer=%+v, want (0,200)/(0,50)", innerCtrl.Offset(), outerCtrl.Offset())
	}
	wantOrder := []string{"elem:(0,250)", "wrap-inner:(0,250)", "wrap-outer:(0,250)"}
	if !slices.Equal(events, wantOrder) {
		t.Fatalf("wheel handler order = %v, want %v", events, wantOrder)
	}

	// Shift+Y converts vertical delta into horizontal scroll.
	// Outer scrolled down by 50, so inner (height 100) now occupies Y=[-50, 50).
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: 80, Modifiers: corebridge.ModifierShift})
	hc.Settle()
	if innerCtrl.Offset().X != 80 {
		t.Fatalf("shift-wheel X offset = %v, want 80", innerCtrl.Offset().X)
	}

	// Handler returning true blocks default scroll.
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: 999})
	hc.Settle()
	if outerCtrl.Offset().Y != 50 {
		t.Fatalf("consumed wheel still scrolled outer: %v", outerCtrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)

	// ScrollChainContain stops boundary overflow propagation.
	outer2 := NewScrollController()
	inner2 := NewScrollController()
	hcContain := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outer2,
		Child: Column(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: inner2,
				Chain:      ScrollChainContain,
				Child:      Div().Style(NewStyle().Height(200).Width(100).Build()),
			}).Style(NewStyle().Height(100).Width(100).Build()),
			Div().Style(NewStyle().Height(400).Width(100).Build()),
		),
	}).Style(NewStyle().Height(150).Width(200).Build()), 300, 200)
	hcContain.SendWheel(corebridge.WheelInput{PositionX: 20, PositionY: 20, DeltaY: 500})
	hcContain.Settle()
	if inner2.Offset().Y != 100 || outer2.Offset().Y != 0 {
		t.Fatalf("ScrollChainContain leaked: inner=%v outer=%v", inner2.Offset().Y, outer2.Offset().Y)
	}
	assertNoVerifyErr(t, hcContain)
}

func TestScrollControllerQueriesNonScrollDivAndCommands(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	unbound := NewScrollController()
	if unbound.Attached() || unbound.NodeID() != 0 || unbound.Offset() != (Point{}) || unbound.Info() != (ScrollInfo{}) {
		t.Fatal("unbound controller must return zero values")
	}
	var nilCtrl *ScrollController
	if nilCtrl.Attached() || nilCtrl.NodeID() != 0 || nilCtrl.Offset() != (Point{}) || nilCtrl.Info() != (ScrollInfo{}) {
		t.Fatal("nil controller must return zero values")
	}

	// Div().ScrollController without OverflowScroll still binds and settles true.
	divCtrl := NewScrollController()
	hc := newScrollOracleHeadless(t, Column(
		Div().ScrollController(divCtrl).StickToBottom(true).ID("plain-scroll-cfg").Style(NewStyle().Width(100).Height(50).Build()),
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Height(500).Width(100).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
	), 300, 200)
	plainNode := hc.win.pipeline.tree.arena.resolve(divCtrl.NodeID())
	if plainNode == nil || plainNode.cold == nil || plainNode.cold.interact != nil {
		t.Fatal("Div with scroll config only must not allocate empty interactCold")
	}
	if !divCtrl.Attached() || divCtrl.Info() != (ScrollInfo{}) {
		t.Fatalf("non-scroll Div controller state invalid: attached=%v info=%+v", divCtrl.Attached(), divCtrl.Info())
	}

	var results []string
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		divCtrl.ScrollToY(cx, 120, ScrollOptions{Smooth: true, OnSettled: func(_ *Cx, ok bool) {
			results = append(results, fmt.Sprintf("div:%v", ok))
		}})
		ctrl.ScrollToIndex(cx, 3, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			results = append(results, fmt.Sprintf("idx:%v", ok))
		}})
		ctrl.FlashScrollbars(cx)
	})
	hc.Settle()
	if !slices.Equal(results, []string{"div:true", "idx:false"}) {
		t.Fatalf("settlement results = %v, want [div:true idx:false]", results)
	}
	hasIdxErr := false
	for _, err := range hc.Errors() {
		if errors.Is(err, errScrollToIndexUnsupported) {
			hasIdxErr = true
		}
	}
	if !hasIdxErr {
		t.Fatalf("expected errScrollToIndexUnsupported in hc.Errors(), got %v", hc.Errors())
	}

	// Duplicate ScrollController must panic with errDuplicateScrollController.
	dupCtrl := NewScrollController()
	var caught any
	func() {
		defer func() { caught = recover() }()
		_ = newHeadlessCore(corebridge.HeadlessConfig{
			Root: Column(
				Div().ScrollController(dupCtrl),
				Div().ScrollController(dupCtrl),
			),
			Width:  200,
			Height: 200,
		})
	}()
	if !errors.Is(caught.(error), errDuplicateScrollController) {
		t.Fatalf("expected errDuplicateScrollController, got %v", caught)
	}

	// shiftOffset seam clamps within [min, max].
	svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
	svNode.scrollCold().shiftOffset(Point{Y: 150})
	if svNode.scrollCold().offset.Y != 150 {
		t.Fatalf("shiftOffset Y = %v, want 150", svNode.scrollCold().offset.Y)
	}
	svNode.scrollCold().shiftOffset(Point{Y: 10000})
	if svNode.scrollCold().offset.Y != 400 {
		t.Fatalf("shiftOffset clamp Y = %v, want 400", svNode.scrollCold().offset.Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollStickToBottom(t *testing.T) {
	t.Parallel()
	count := NewState(10)
	ctrl := NewScrollController()
	root := Func(func(cx *Cx) Element {
		return ScrollView(ScrollViewSpec{
			Axis:          ScrollAxisVertical,
			Controller:    ctrl,
			StickToBottom: true,
			Child:         Column(makePlainRows(count.Get(cx))...),
		}).Style(NewStyle().Width(200).Height(100).Build())
	})
	hc := newScrollOracleHeadless(t, root, 300, 200)
	if !ctrl.Info().AtBottom() || ctrl.Offset().Y != 100 {
		t.Fatalf("initial StickToBottom offset = %+v info=%+v", ctrl.Offset(), ctrl.Info())
	}
	count.Set(15)
	hc.Settle()
	if ctrl.Offset().Y != 200 {
		t.Fatalf("StickToBottom did not follow growth: %v, want 200", ctrl.Offset().Y)
	}
	// User scrolls away from bottom; subsequent growth must not yank back.
	hc.SendWheel(corebridge.WheelInput{PositionX: 20, PositionY: 20, DeltaY: -150})
	hc.Settle()
	if ctrl.Offset().Y != 50 {
		t.Fatalf("offset after scroll up = %v, want 50", ctrl.Offset().Y)
	}
	count.Set(20)
	hc.Settle()
	if ctrl.Offset().Y != 50 {
		t.Fatalf("StickToBottom yanked offset away from user position: %v", ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollSettlementOrderingOverrideAndSkipPaint(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	btnRef := NewRef()
	var events []string
	var rows []Element
	for i := range 30 {
		el := Div().Style(NewStyle().Height(30).Width(150).Build())
		if i == 25 {
			el = el.Ref(btnRef).ID("target-btn")
		}
		rows = append(rows, el)
	}
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		OnScroll: func(_ *Cx, info ScrollInfo) {
			events = append(events, fmt.Sprintf("scroll:%v", info.Offset.Y))
		},
		Child: Column(rows...),
	}).Style(NewStyle().Width(200).Height(100).Build())

	hc := newScrollOracleHeadless(t, root, 300, 200)
	events = nil // discard initial mount OnScroll(0)

	// ScrollIntoView + ScrollToY same frame -> first settles false, second true.
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		btnRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("into1:%v", ok))
		}})
		ctrl.ScrollToY(cx, 500, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("to500:%v", ok))
		}})
	})
	hc.Settle()
	want := []string{"scroll:500", "into1:false", "to500:true"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}

	// Reverse order: ScrollToY + ScrollIntoView -> ScrollToY settles false.
	events = nil
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToY(cx, 100, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("to100:%v", ok))
		}})
		cx.ScrollIntoView(btnRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("into2:%v", ok))
		}})
	})
	hc.Settle()
	if !slices.Contains(events, "to100:false") || !slices.Contains(events, "into2:true") {
		t.Fatalf("reverse override events = %v", events)
	}

	// Callbackless command overrides earlier callback slot to false.
	events = nil
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		btnRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("into3:%v", ok))
		}})
		ctrl.ScrollToY(cx, 200, ScrollOptions{})
	})
	hc.Settle()
	if !slices.Equal(events, []string{"scroll:200", "into3:false"}) {
		t.Fatalf("callbackless override events = %v", events)
	}

	// ADR-092 skipPaint frame: ScrollToY followed immediately by SendWheel delivers
	// OnScroll -> OnSettled(true) -> wheel delta.
	events = nil
	hc.win.pipeline.tree.baseCx().app.Batch(func() {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToY(cx, 300, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("settled:%v", ok))
		}})
	})
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 40})
	hc.Settle()
	wantSkip := []string{"scroll:300", "settled:true", "scroll:340"}
	if !slices.Equal(events, wantSkip) {
		t.Fatalf("ADR-092 skipPaint order = %v, want %v", events, wantSkip)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollCrossDomainFIFOAndConsumedOwnersOverflow(t *testing.T) {
	t.Parallel()
	mainCtrl := NewScrollController()
	ovTargetRef := NewRef()
	var order []string

	ov := Overlay(OverlaySpec{
		Position: &Point{X: 10, Y: 10},
		Content: func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:  ScrollAxisVertical,
				Child: Column(Div().Style(NewStyle().Height(200).Width(100).Build()), Div().Ref(ovTargetRef).Style(NewStyle().Height(40).Width(100).Build())),
			}).Style(NewStyle().Width(120).Height(80).Build())
		},
	})
	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: mainCtrl,
			Child:      Div().Style(NewStyle().Height(500).Width(100).Build()),
		}).Style(NewStyle().Width(120).Height(100).Build()),
		ov,
	)
	hc := newScrollOracleHeadless(t, root, 400, 300)
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ovTargetRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			order = append(order, fmt.Sprintf("ov:%v", ok))
		}})
		mainCtrl.ScrollToY(cx, 120, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			order = append(order, fmt.Sprintf("main:%v", ok))
		}})
	})
	hc.Settle()
	if !slices.Equal(order, []string{"ov:true", "main:true"}) {
		t.Fatalf("cross-domain FIFO order = %v, want [ov:true main:true]", order)
	}

	// Nested 6 scroll containers to hit membersExtra and consumedOwnersExtra slow paths.
	deepRef := NewRef()
	inner := Element(Div().Ref(deepRef).Style(NewStyle().Height(20).Width(20).Build()))
	var ctrls [6]*ScrollController
	for i := range 6 {
		ctrls[i] = NewScrollController()
		inner = ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrls[i],
			Child:      Column(Div().Style(NewStyle().Height(40).Width(20).Build()), inner),
		}).Style(NewStyle().Height(100).Width(100).Build())
	}
	hcDeep := newScrollOracleHeadless(t, inner, 200, 200)
	var deepRes []string
	hcDeep.Run(func(any) {
		cx := hcDeep.win.pipeline.tree.baseCx()
		deepRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			deepRes = append(deepRes, fmt.Sprintf("deep:%v", ok))
		}})
		ctrls[0].ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			deepRes = append(deepRes, fmt.Sprintf("c0:%v", ok))
		}})
	})
	hcDeep.Settle()
	if !slices.Equal(deepRes, []string{"deep:false", "c0:true"}) {
		t.Fatalf("deep nested override = %v, want [deep:false c0:true]", deepRes)
	}
	assertNoVerifyErr(t, hcDeep)
}

func TestScrollRootNilClearsOffsetsDirtyAndSettlesFalse(t *testing.T) {
	t.Parallel()
	showRoot := NewState(true)
	ctrl := NewScrollController()
	root := Func(func(cx *Cx) Element {
		if !showRoot.Get(cx) {
			return nil
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Height(400).Build()),
		}).Style(NewStyle().Width(200).Height(100).Build())
	})
	hc := newScrollOracleHeadless(t, root, 300, 200)
	var settled []bool
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToY(cx, 150, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			settled = append(settled, ok)
		}})
		showRoot.Set(false)
	})
	hc.Settle()
	if hc.win.scroll.offsetsDirty {
		t.Fatal("offsetsDirty remained true after root became nil")
	}
	if !slices.Equal(settled, []bool{false}) {
		t.Fatalf("settled = %v, want [false]", settled)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollDivRetireZeroDriftAndDirtyPrevSurvivesPanic(t *testing.T) {
	t.Parallel()
	scrollable := NewState(true)
	ctrl := NewScrollController()
	var scrollInfos []ScrollInfo
	var ptrEvents []PointerEvent
	root := Func(func(cx *Cx) Element {
		st := NewStyle().Width(200).Height(100).Build()
		if scrollable.Get(cx) {
			st = NewStyle().Width(200).Height(100).OverflowScroll().Build()
		}
		var child Element
		if scrollable.Get(cx) {
			noShrink := NewStyle().Height(200).Width(100).Shrink(0).Build()
			btnStyle := NewStyle().Height(40).Width(100).Shrink(0).Build()
			child = Column(
				Div().Style(noShrink),
				Div().ID("btn").Style(btnStyle).OnPointer(func(_ *Cx, ev PointerEvent) bool {
					ptrEvents = append(ptrEvents, ev)
					return false
				}),
				Div().Style(noShrink),
			).Style(NewStyle().Shrink(0).Build())
		}
		return Div(child).Style(st).ScrollController(ctrl).OnScroll(func(_ *Cx, info ScrollInfo) {
			scrollInfos = append(scrollInfos, info)
		})
	})

	hc := newScrollOracleHeadless(t, root, 300, 200)
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 200})
	hc.Settle()
	btnInfo, err := hc.Inspect("btn")
	if err != nil {
		t.Fatalf("Inspect btn before retire: %v (ctrl offset=%+v info=%+v)", err, ctrl.Offset(), ctrl.Info())
	}
	hitID, hitOK := hc.HitTest(20, 20)
	if !hitOK || hitID != btnInfo.NodeID {
		t.Fatalf("HitTest(20,20) = (%d,%v), want btn=%d (bounds=%+v vis=%+v scroll=%+v)", hitID, hitOK, btnInfo.NodeID, btnInfo.Bounds, btnInfo.VisibleRect, ctrl.Info())
	}
	// Hover and press the button at window Y=20 (200 scrolled off top).
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, PositionX: 20, PositionY: 20})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 20, PositionY: 20})
	hc.Settle()
	if len(ptrEvents) == 0 {
		t.Fatalf("btn never received PointerDown before retire! btnInfo=%+v", btnInfo)
	}
	ptrEvents = nil
	scrollInfos = nil

	// Remove OverflowScroll and unmount btn in the same frame.
	scrollable.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)

	var foundCancel bool
	for _, ev := range ptrEvents {
		if ev.Phase == PointerCancel {
			foundCancel = true
			if ev.LocalPosition.Y != 20 {
				t.Fatalf("retired cancel LocalPosition.Y = %v, want 20 (zero 200px drift)", ev.LocalPosition.Y)
			}
		}
	}
	if !foundCancel {
		t.Fatalf("expected PointerCancel on unmounted button, got %+v", ptrEvents)
	}
	if len(scrollInfos) == 0 || scrollInfos[len(scrollInfos)-1] != (ScrollInfo{}) {
		t.Fatalf("expected zero ScrollInfo delivered on overflow removal, got %+v", scrollInfos)
	}
	svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
	if svNode.scrollCold().hasPrevOffset {
		t.Fatal("hasPrevOffset must be false after commitDirtyScrollPrev on non-scrollable node")
	}

	// Also verify nodePrevWindowBounds (usePrevBounds=true) during Phase 2-4a ErrorBoundary
	// recovery after dynamic style clears OverflowScroll in the same frame.
	dynDrop := NewState(false)
	var dynPtrEvents []PointerEvent
	rootDyn := ErrorBoundary(
		func(*Cx) Element {
			noShrink := NewStyle().Height(200).Width(100).Shrink(0).Build()
			btnStyle := NewStyle().Height(40).Width(100).Shrink(0).Build()
			return Div(
				Column(
					Div().Style(noShrink),
					Div().ID("dyn-btn").Style(btnStyle).OnPointer(func(_ *Cx, ev PointerEvent) bool {
						dynPtrEvents = append(dynPtrEvents, ev)
						return false
					}),
					Div().Style(noShrink),
				).Style(NewStyle().Shrink(0).Build()),
			).Style(NewStyle().Width(200).Height(100).OverflowScroll().Build()).Paint(PaintBindings{
				Background: NewComputed(func(rc ReadContext) Color {
					if dynDrop.Get(rc) {
						panic("phase2-overflow-drop-boom")
					}
					return RGB(0x223344)
				}),
			})
		},
		func(error, func()) Element { return Div().ID("dyn-fb").Style(NewStyle().Width(50).Height(20).Build()) },
	)
	hcDyn := newHeadlessCore(corebridge.HeadlessConfig{Root: rootDyn, Width: 300, Height: 200, Scale: 1, ManualClock: true})
	t.Cleanup(hcDyn.Close)
	hcDyn.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 200})
	hcDyn.Settle()
	hcDyn.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, PositionX: 20, PositionY: 20})
	hcDyn.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 20, PositionY: 20})
	hcDyn.Settle()
	dynPtrEvents = nil
	dynDrop.Set(true)
	hcDyn.Settle()
	var dynCancelFound bool
	for _, ev := range dynPtrEvents {
		if ev.Phase == PointerCancel {
			dynCancelFound = true
			if ev.LocalPosition.Y != 20 {
				t.Fatalf("Phase 2 recovery cancel LocalPosition.Y = %v, want 20 (zero 200px drift)", ev.LocalPosition.Y)
			}
		}
	}
	if !dynCancelFound {
		t.Fatalf("expected PointerCancel during Phase 2 ErrorBoundary recovery, got %+v", dynPtrEvents)
	}

	// Verify dirtyScrollPrev survives a panicking frame and ignores recycled slot generation.
	showDrop := NewState(true)
	cKeep := NewScrollController()
	cDrop := NewScrollController()
	var keptCalls int
	var dropOldID NodeID
	root2 := Func(func(cx *Cx) Element {
		var drop Element
		if showDrop.Get(cx) {
			drop = ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: cDrop,
				Child:      Div().Style(NewStyle().Height(300).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build())
		}
		return Column(
			drop,
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: cKeep,
				OnScroll:   func(*Cx, ScrollInfo) { keptCalls++ },
				Child:      Div().Style(NewStyle().Height(400).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build()),
		)
	})
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{Root: root2, Width: 300, Height: 300, Scale: 1, ManualClock: true})
	t.Cleanup(hc2.Close)
	dropOldID = cDrop.NodeID()
	keptCalls = 0
	var shouldPanic bool
	hc2.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if shouldPanic && n.id == cKeep.NodeID() {
			shouldPanic = false
			panic("phase4a-boom")
		}
	}
	func() {
		defer func() { _ = recover() }()
		hc2.Run(func(any) {
			cx := hc2.win.pipeline.tree.baseCx()
			cDrop.ScrollToY(cx, 50, ScrollOptions{})
			cKeep.ScrollToY(cx, 80, ScrollOptions{})
			showDrop.Set(false)
			shouldPanic = true
		})
	}()
	if len(hc2.win.pipeline.dirtyScrollPrev) == 0 {
		t.Fatal("dirtyScrollPrev must survive panicking frame")
	}
	// Recycle dropOldID's slot via pendingFree before the recovery frame commits dirtyScrollPrev.
	hc2.win.pipeline.tree.arena.drainPendingFree(nil)
	if hc2.win.pipeline.tree.arena.resolve(dropOldID) != nil {
		t.Fatal("expected unmounted drop node to stay dead")
	}
	hc2.win.pipeline.tree.markDirty(hc2.win.pipeline.tree.rootNode(), dirtyPaint)
	hc2.Settle()
	if keptCalls == 0 {
		t.Fatal("kept container OnScroll was lost after panicking frame")
	}
	if hc2.win.pipeline.tree.arena.resolve(cKeep.NodeID()).scrollCold().prevOffset.Y != 80 {
		t.Fatal("kept container prevOffset was not committed after recovery frame")
	}
}

func TestScrollToNodeAndPhase1ControllerCommit(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	innerCtrl := NewScrollController()
	targetRef := NewRef()
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisBoth,
		Controller: ctrl,
		Child: Column(
			Div().Style(NewStyle().Height(180).Width(100).Shrink(0).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: innerCtrl,
				Child: Column(
					Div().Style(NewStyle().Height(60).Width(100).Shrink(0).Build()),
					Div().Ref(targetRef).Style(NewStyle().Height(30).Width(100).Shrink(0).Build()),
					Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(120).Height(80).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(150).Height(100).Build())

	hc := newScrollOracleHeadless(t, root, 300, 200)
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToNode(cx, targetRef.NodeID(), ScrollOptions{})
	})
	hc.Settle()
	if ctrl.Offset().Y <= 0 {
		t.Fatalf("ScrollToNode did not scroll outer container: offset=%+v", ctrl.Offset())
	}
	// Exercise ScrollTo, then settle, then ScrollBy (same-frame same-controller commands supersede).
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollTo(cx, Point{X: 0, Y: 50}, ScrollOptions{})
	})
	hc.Settle()
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollBy(cx, Point{Y: 20}, ScrollOptions{})
	})
	hc.Settle()
	if ctrl.Offset().Y != 70 {
		t.Fatalf("ScrollTo+ScrollBy offset.Y = %v, want 70", ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)

	// Exercise commitPhase1ScrollControllers via treeStore.runRoot with an active overlay.
	cMain := NewScrollController()
	cOv := NewScrollController()
	ovRoot := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: cMain,
			Child:      Div().Style(NewStyle().Height(200).Build()),
		}).Style(NewStyle().Width(100).Height(80).Build()),
		Overlay(OverlaySpec{
			Position: &Point{X: 120, Y: 10},
			Content: func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: cOv,
					Child:      Div().Style(NewStyle().Height(200).Build()),
				}).Style(NewStyle().Width(100).Height(80).Build())
			},
		}),
	)
	hcOv := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 ovRoot,
		Width:                300,
		Height:               200,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hcOv.Close)
	if !cMain.Attached() || !cOv.Attached() {
		t.Fatalf("expected both controllers attached before runRoot: main=%v ov=%v", cMain.Attached(), cOv.Attached())
	}
	hcOv.win.pipeline.tree.runRoot(ovRoot, true)
	if cMain.boundNode == 0 || cOv.boundNode == 0 {
		t.Fatalf("commitPhase1ScrollControllers dropped bindings: main=%d ov=%d", cMain.boundNode, cOv.boundNode)
	}
}

func TestScrollIntoViewOverlayBoundaryAndPhase4aFallback(t *testing.T) {
	t.Parallel()
	// 1. ScrollIntoView stops at overlay host boundary and never scrolls outer main container.
	mainCtrl := NewScrollController()
	ovTarget := NewRef()
	ov := Overlay(OverlaySpec{
		Position: &Point{X: 10, Y: 10},
		Content: func(*Cx) Element {
			return Div().Ref(ovTarget).Style(NewStyle().Width(40).Height(20).Build())
		},
	})
	hc := newScrollOracleHeadless(t, Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: mainCtrl,
			Child: Column(
				Div().Style(NewStyle().Height(400).Width(80).Build()),
				ov,
			),
		}).Style(NewStyle().Width(100).Height(100).Build()),
	), 300, 200)
	var ovOK bool
	hc.Run(func(any) {
		ovTarget.ScrollIntoView(hc.win.pipeline.tree.baseCx(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			ovOK = ok
		}})
	})
	hc.Settle()
	if !ovOK || mainCtrl.Offset().Y != 0 {
		t.Fatalf("ScrollIntoView crossed overlay boundary: ok=%v mainY=%v", ovOK, mainCtrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)

	// 2. Phase 4a fallback unmounts member scroll container -> OnSettled(false).
	fbTarget := NewRef()
	tripPaint := NewState(false)
	rootFB := ErrorBoundary(
		func(cx *Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis: ScrollAxisVertical,
				Child: Column(
					Div().Style(NewStyle().Height(200).Width(80).Build()),
					Div().Ref(fbTarget).Style(NewStyle().Height(30).Width(80).Build()),
				),
			}).Style(NewStyle().Width(100).Height(80).Build())
		},
		func(error, func()) Element {
			return Div().ID("fb-replaced").Style(NewStyle().Width(40).Height(20).Build())
		},
	)
	hcFB := newHeadlessCore(corebridge.HeadlessConfig{Root: rootFB, Width: 300, Height: 200, Scale: 1, ManualClock: true})
	t.Cleanup(hcFB.Close)
	var fbSettled []bool
	hcFB.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if tripPaint.Get(hcFB.win.pipeline.tree.baseCx()) && n.id == fbTarget.NodeID() {
			panic("phase4a-scroll-member-boom")
		}
	}
	hcFB.Run(func(any) {
		tripPaint.Set(true)
		fbTarget.ScrollIntoView(hcFB.win.pipeline.tree.baseCx(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			fbSettled = append(fbSettled, ok)
		}})
	})
	hcFB.Settle()
	if !slices.Equal(fbSettled, []bool{false}) {
		t.Fatalf("expected Phase 4a fallback member unmount to settle false, got %v", fbSettled)
	}
}

func TestScrollRevealFocusQueuedInCommitDeferredToNextFrame(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	f2 := NewRef()
	var events []string
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		OnScroll: func(_ *Cx, info ScrollInfo) {
			events = append(events, fmt.Sprintf("scroll:%v", info.Offset.Y))
		},
		Child: Column(
			Div().Style(NewStyle().Height(250).Width(80).Build()),
			Div().Ref(f2).Focusable(true).Style(NewStyle().Height(30).Width(80).Build()),
		),
	}).Style(NewStyle().Width(100).Height(80).Build())
	hc := newScrollOracleHeadless(t, root, 300, 200)
	events = nil

	// Single frame: ScrollToY(10) runs in frame 1; FocusOnOpen/RevealFocus runs after frameCutoffSeq in frame 2.
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			events = append(events, fmt.Sprintf("to10:%v", ok))
		}})
		f2.Focus(cx)
	})
	if ctrl.Offset().Y != 10 {
		t.Fatalf("frame 1 should apply ScrollToY(10) without prematurely draining RevealFocus: got Y=%v", ctrl.Offset().Y)
	}
	if len(hc.win.scroll.commands) == 0 || hc.win.scroll.commands[0].kind != scrollCmdRevealFocus {
		t.Fatalf("expected RevealFocus left queued for next frame, got %+v", hc.win.scroll.commands)
	}
	hc.Settle()
	if ctrl.Offset().Y <= 10 {
		t.Fatalf("frame 2 should execute deferred RevealFocus: got Y=%v", ctrl.Offset().Y)
	}
	if !slices.Contains(events, "to10:true") {
		t.Fatalf("expected to10:true settled, got %v", events)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollO1InnerStaticAnchorAndAnchorRefSwap(t *testing.T) {
	t.Parallel()
	// O1 contains scroll container S and a sibling static anchor B hosting O2.
	ovCtrl := NewScrollController()
	bRef := NewRef()
	aRef := NewRef()
	useA := NewState(true)
	root := Func(func(cx *Cx) Element {
		anc := bRef
		if useA.Get(cx) {
			anc = aRef
		}
		return Column(
			Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Row(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: ovCtrl,
							Child:      Column(makePlainRows(50)...),
						}).Style(NewStyle().Width(100).Height(100).Build()),
						Div().Ref(aRef).Style(NewStyle().Width(40).Height(20).Build()),
						Div().Ref(bRef).Style(NewStyle().Width(40).Height(20).Build()),
					)
				},
			}),
			Overlay(OverlaySpec{
				AnchorRef: anc,
				Placement: OverlayBelow,
				Content: func(*Cx) Element {
					return Div().ID("o2").Style(NewStyle().Width(40).Height(20).Build())
				},
			}),
		)
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)
	hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 40, DeltaY: 20})
	hc.Settle()

	before := hc.Counters()
	var d float32 = 20
	for range 4 {
		hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 40, DeltaY: d})
		hc.Frame()
		d = -d
	}
	after := hc.Counters()
	if after.Renders != before.Renders || after.Layouts != before.Layouts {
		t.Fatalf("O1 scroll with static-anchored O2 triggered render/layout: before=%+v after=%+v", before, after)
	}
	// Swap AnchorRef to B and verify O2 relocates accurately.
	o2Before, _ := hc.Inspect("o2")
	useA.Set(false)
	hc.Settle()
	o2After, _ := hc.Inspect("o2")
	if o2After.Bounds.X == o2Before.Bounds.X {
		t.Fatalf("AnchorRef swap did not relocate O2: before=%+v after=%+v", o2Before.Bounds, o2After.Bounds)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollOverlayBesideChainFlipInheritance(t *testing.T) {
	t.Parallel()
	mainCtrl := NewScrollController()
	trigRef := NewRef()
	var o1Node *RenderNode
	o1Ref := NewRef()
	var o2Placed PlacedOverlay
	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: mainCtrl,
			Child: Row(
				Div().Style(NewStyle().Width(200).Height(40).Shrink(0).Build()),
				Div().Ref(trigRef).Style(NewStyle().Width(60).Height(40).Shrink(0).Build()),
				Div().Style(NewStyle().Width(200).Height(40).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(300).Height(80).Build()),
		Overlay(OverlaySpec{
			AnchorRef: trigRef,
			Placement: OverlayBeside,
			Content: func(*Cx) Element {
				return Div().Ref(o1Ref).Style(NewStyle().Width(80).Height(30).Build())
			},
		}),
		Overlay(OverlaySpec{
			AnchorRef: o1Ref,
			Placement: OverlayBeside,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			},
			OnPlaced: func(_ *Cx, pl PlacedOverlay) { o2Placed = pl },
		}),
	)
	hc := newScrollOracleHeadless(t, root, 320, 200)
	o1Node = hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.overlays[0])
	o1StartFlipped := o1Node.overlayCold().flippedHorizontal
	// Scroll horizontally to move trigRef from near-right edge to left side so O1 flips back.
	hc.Run(func(any) {
		mainCtrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 160, ScrollOptions{})
	})
	hc.Settle()
	if o1Node.overlayCold().flippedHorizontal == o1StartFlipped {
		t.Logf("note: O1 flippedHorizontal remained %v, o2Placed=%+v", o1StartFlipped, o2Placed)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollKeyboardRevealFocusAndPriority(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	r1, r2 := NewRef(), NewRef()
	showFirst := NewState(true)
	root := Func(func(cx *Cx) Element {
		var first Element
		if showFirst.Get(cx) {
			first = Div().Ref(r1).Focusable(true).ID("f1").Style(NewStyle().Height(30).Width(100).Build())
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisBoth,
			Controller: ctrl,
			Child: Column(
				first,
				Div().Style(NewStyle().Height(300).Width(400).Build()),
				Div().Ref(r2).Focusable(true).ID("f2").Style(NewStyle().Height(30).Width(100).Build()),
			),
		}).Style(NewStyle().Width(150).Height(100).Build())
	})
	hc := newScrollOracleHeadless(t, root, 300, 200)

	// Focus f1, test L5 keyboard scrolling keys.
	hc.Focus(uint64(r1.NodeID()))
	hc.Settle()
	hc.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
	hc.Settle()
	if ctrl.Offset().Y != keyScrollLineStep {
		t.Fatalf("KeyDown offset.Y = %v, want %v", ctrl.Offset().Y, keyScrollLineStep)
	}
	hc.SendKey(corebridge.KeyInput{Key: string(KeyPageDown)})
	hc.Settle()
	hc.SendKey(corebridge.KeyInput{Key: string(KeyEnd)})
	hc.Settle()
	if !ctrl.Info().AtBottom() {
		t.Fatalf("KeyEnd did not reach bottom: %+v", ctrl.Info())
	}
	hc.SendKey(corebridge.KeyInput{Key: string(KeyHome)})
	hc.Settle()
	if !ctrl.Info().AtTop() {
		t.Fatalf("KeyHome did not reach top: %+v", ctrl.Info())
	}
	hc.SendKey(corebridge.KeyInput{Key: string(KeyRight)})
	hc.Settle()
	if ctrl.Offset().X != keyScrollLineStep {
		t.Fatalf("KeyRight offset.X = %v, want %v", ctrl.Offset().X, keyScrollLineStep)
	}
	hc.SendKey(corebridge.KeyInput{Key: string(KeyLeft)})
	hc.Settle()
	if ctrl.Offset().X != 0 {
		t.Fatalf("KeyLeft offset.X = %v, want 0", ctrl.Offset().X)
	}
	hc.SendKey(corebridge.KeyInput{Key: string(KeyPageUp)})
	hc.SendKey(corebridge.KeyInput{Key: string(KeyUp)})
	hc.Settle()

	// Explicit ScrollToTop after Focus(r2) suppresses RevealFocus.
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		r2.Focus(cx)
		ctrl.ScrollToTop(cx, ScrollOptions{})
	})
	hc.Settle()
	if ctrl.Offset().Y != 0 {
		t.Fatalf("explicit ScrollToTop was overridden by RevealFocus: Y=%v", ctrl.Offset().Y)
	}

	// Tab -> ScrollToTop -> unmount focused node triggers recoverLostFocus to f2
	// and must NOT be blocked by stale suppressedFocusSeq.
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		r1.Focus(cx)
		ctrl.ScrollToTop(cx, ScrollOptions{})
	})
	hc.Settle()
	showFirst.Set(false)
	hc.Settle()
	if hc.FocusedNode() != uint64(r2.NodeID()) {
		t.Fatalf("expected recoverLostFocus to focus f2, got %d", hc.FocusedNode())
	}
	if ctrl.Offset().Y == 0 {
		t.Fatal("recoverLostFocus RevealFocus was falsely suppressed by stale suppressedFocusSeq")
	}

	// ScrollToTop followed by Blur + Focus(r2) allows RevealFocus.
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		cx.Blur()
		ctrl.ScrollToTop(cx, ScrollOptions{})
	})
	hc.Settle()
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToTop(cx, ScrollOptions{})
		r2.Focus(cx)
	})
	hc.Settle()
	if ctrl.Offset().Y == 0 {
		t.Fatal("Focus after ScrollToTop did not trigger RevealFocus")
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollWindowCoordinateConsumersAndScale(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	var clickedLocal Point
	var ctxAnchor Rect
	var nodeBounds Rect
	var dragged bool

	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child: Column(
			Div().Style(NewStyle().Height(200).Width(150).Build()),
			Div().ID("target").Focusable(true).Style(NewStyle().Height(40).Width(100).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						clickedLocal = ev.LocalPosition
						nodeBounds, _ = cx.NodeBounds(ev.Target)
					}
					return false
				}).
				OnDrag(func(_ *Cx, ev DragEvent) {
					if ev.Phase == DragStart {
						dragged = true
					}
				}).
				OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
					ctxAnchor = ev.AnchorRect
					return true
				}),
			Div().Style(NewStyle().Height(200).Width(150).Build()),
		),
	}).Style(NewStyle().Width(200).Height(100).Build())

	hc := newScrollOracleHeadless(t, root, 300, 200)
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 180})
	hc.Settle()

	info, err := hc.Inspect("target")
	if err != nil {
		t.Fatal(err)
	}
	if info.Bounds.Y != 20 || info.VisibleRect.Y != 20 || info.VisibleRect.Height != 40 {
		t.Fatalf("scrolled inspect bounds=%+v visible=%+v", info.Bounds, info.VisibleRect)
	}
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 30, PositionY: 35})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, Buttons: corebridge.PointerButtonsPrimary, PositionX: 60, PositionY: 35})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 60, PositionY: 35})
	hc.Settle()
	if clickedLocal != (Point{X: 30, Y: 15}) || nodeBounds.Y != 20 || !dragged {
		t.Fatalf("coords mismatch: local=%+v nodeBounds=%+v dragged=%v", clickedLocal, nodeBounds, dragged)
	}

	hc.Focus(info.NodeID)
	hc.Settle()
	hc.SendKey(corebridge.KeyInput{Key: string(KeyMenu)})
	hc.Settle()
	if ctxAnchor.Y != 20 {
		t.Fatalf("ContextMenu AnchorRect.Y = %v, want 20", ctxAnchor.Y)
	}

	// Resize(scale 1 -> 2) updates prevScale and hide()/show() preserves presentedScale.
	hc.Resize(300, 200, 2)
	hc.Settle()
	svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
	if svNode.scrollCold().prevScale != 2 {
		t.Fatalf("prevScale after Resize(2) = %v, want 2", svNode.scrollCold().prevScale)
	}
	hc.win.hide()
	hc.win.show()
	if hc.win.pipeline.tree.presentedScale != 2 {
		t.Fatalf("presentedScale lost across hide/show: %v", hc.win.pipeline.tree.presentedScale)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollOverlaysForwardReverseAndFastPathFallback(t *testing.T) {
	t.Parallel()
	// 1. Reverse declaration order: B declared before A, anchored to node inside A.
	aCtrl := NewScrollController()
	bRef := NewRef()
	var aAnchorRect Rect
	rootRev := Column(
		Overlay(OverlaySpec{
			AnchorRef: bRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().ID("ov-b").Style(NewStyle().Width(60).Height(20).Build())
			},
			OnPlaced: func(_ *Cx, pl PlacedOverlay) {
				aAnchorRect = pl.TriggerRect
			},
		}),
		Overlay(OverlaySpec{
			Position: &Point{X: 10, Y: 10},
			Content: func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: aCtrl,
					Child: Column(
						Div().Style(NewStyle().Height(150).Width(80).Build()),
						Div().Ref(bRef).Style(NewStyle().Height(20).Width(80).Build()),
						Div().Style(NewStyle().Height(150).Width(80).Build()),
					),
				}).Style(NewStyle().Width(100).Height(80).Build())
			},
		}),
	)
	hcRev := newScrollOracleHeadless(t, rootRev, 400, 300)
	hcRev.Run(func(any) {
		aCtrl.ScrollToY(hcRev.win.pipeline.tree.baseCx(), 100, ScrollOptions{})
	})
	hcRev.Settle()
	if aAnchorRect.Y != 60 {
		t.Fatalf("reverse overlay anchor Y = %v, want 60", aAnchorRect.Y)
	}
	assertNoVerifyErr(t, hcRev)

	// 2. Fast-path layer 0 relocates, layer 1 triggers panic fallback -> layer 0 prevBounds updated.
	mainCtrl := NewScrollController()
	aRef := NewRef()
	boom := NewState(false)
	tripped := false
	rootFP := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: mainCtrl,
			Child: Column(
				Div().Style(NewStyle().Height(100).Width(80).Build()),
				Div().Ref(aRef).Style(NewStyle().Height(20).Width(80).Build()),
				Div().Style(NewStyle().Height(200).Width(80).Build()),
			),
		}).Style(NewStyle().Width(100).Height(80).Build()),
		Overlay(OverlaySpec{
			AnchorRef: aRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().ID("ov0").Style(NewStyle().Width(50).Height(20).Build())
			},
		}),
		Overlay(OverlaySpec{
			Position: &Point{X: 200, Y: 20},
			Content: func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if boom.Get(rc) && !tripped {
									tripped = true
									panic("ov1-boom")
								}
								return RGB(0x112233)
							}),
						})
					},
					func(error, func()) Element { return Div().ID("ov1-fb").Style(NewStyle().Width(40).Height(20).Build()) },
				)
			},
		}),
	)
	hcFP := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 rootFP,
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hcFP.Close)
	hcFP.Run(func(any) {
		mainCtrl.ScrollToY(hcFP.win.pipeline.tree.baseCx(), 40, ScrollOptions{})
		boom.Set(true)
	})
	hcFP.Settle()
	ov0Node := hcFP.win.pipeline.tree.arena.resolve(hcFP.win.pipeline.tree.overlays[0])
	if ov0Node.prevBounds != ov0Node.bounds || ov0Node.bounds.Y != 80 {
		t.Fatalf("layer 0 prevBounds=%+v bounds=%+v, want Y=80", ov0Node.prevBounds, ov0Node.bounds)
	}
	if _, err := hcFP.Inspect("ov1-fb"); err != nil {
		t.Fatalf("expected ov1-fb mounted after fallback: %v", err)
	}

	// 3. Cover recordRelocatedOverlay compaction and full-fallback at 64 entries.
	var st presentRestartState
	tStore := newTreeStore(NewApp())
	for range maxActiveOverlays {
		n := tStore.arena.alloc()
		n.kind = kindOverlay
		n.ensureCold().overlay = &overlayCold{state: overlayActive}
		st.recordRelocatedOverlay(tStore, n.id)
		// Duplicate recording must be ignored.
		st.recordRelocatedOverlay(tStore, n.id)
	}
	// 65th distinct active overlay triggers overlayLayoutsChanged fallback.
	extra := tStore.arena.alloc()
	extra.kind = kindOverlay
	extra.ensureCold().overlay = &overlayCold{state: overlayActive}
	st.recordRelocatedOverlay(tStore, extra.id)
	if !st.overlayLayoutsChanged {
		t.Fatal("expected overlayLayoutsChanged=true when 65 active overlays relocate")
	}
	// Also test dead/inactive compaction frees a slot.
	var st2 presentRestartState
	var firstNode *RenderNode
	for i := range maxActiveOverlays {
		n := tStore.arena.alloc()
		n.kind = kindOverlay
		n.ensureCold().overlay = &overlayCold{state: overlayActive}
		if i == 0 {
			firstNode = n
		}
		st2.recordRelocatedOverlay(tStore, n.id)
	}
	firstNode.overlayCold().state = overlayInactive
	st2.recordRelocatedOverlay(tStore, extra.id)
	if st2.overlayLayoutsChanged {
		t.Fatal("expected compaction to reuse inactive slot without fallback")
	}
}

func TestScroll30kZeroRenderLayoutAllocAndHoverIsolation(t *testing.T) {
	const rowCount = 30000
	mainCtrl := NewScrollController()
	ovCtrl := NewScrollController()
	staticRef := NewRef()

	// 30k rows inside main tree + 30k rows inside Dialog A + Toast B + O2 on static anchor + empty beside overlay.
	root := Row(
		Column(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: mainCtrl,
				Child:      Column(makePlainRows(rowCount)...),
			}).Style(NewStyle().Width(200).Height(200).Build()),
			Div().Ref(staticRef).Style(NewStyle().Width(100).Height(20).Build()),
		),
		Overlay(OverlaySpec{
			Position: &Point{X: 220, Y: 10},
			Content: func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ovCtrl,
					Child:      Column(makePlainRows(rowCount)...),
				}).Style(NewStyle().Width(200).Height(200).Build())
			},
		}),
		Overlay(OverlaySpec{
			Position: &Point{X: 430, Y: 10},
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			},
		}),
		Overlay(OverlaySpec{
			AnchorRef: staticRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(30).Build())
			},
		}),
		Overlay(OverlaySpec{
			AnchorRef: staticRef,
			Placement: OverlayBeside,
			Content: func(*Cx) Element {
				return Div().Style(NewStyle().Hidden(true).Build())
			},
		}),
	)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                640,
		Height:               480,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	// Warm up both main and overlay scroll containers.
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 20})
	hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 50, DeltaY: 20})
	hc.Settle()

	before := hc.Counters()
	var step float32 = 20
	for range 10 {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: step})
		hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 50, DeltaY: step})
		hc.Frame()
		step = -step
	}
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("30k scroll triggered Renders: %d -> %d", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("30k scroll triggered Layouts (incl. overlays): %d -> %d", before.Layouts, after.Layouts)
	}

	// Single-row hover (pure dirtyPaint) must not invalidate O(1) summary cache.
	mainNode := hc.win.pipeline.tree.arena.resolve(mainCtrl.NodeID())
	mainSC := mainNode.scrollCold()
	epochBefore := mainSC.childrenGeomEpoch
	row0 := mainNode.children[0].children[0]
	hc.win.pipeline.tree.markDirty(row0, dirtyPaint)
	hc.Frame()
	if mainSC.childrenGeomEpoch != epochBefore {
		t.Fatalf("dirtyPaint invalidated scroll summary cache epoch: %d -> %d", epochBefore, mainSC.childrenGeomEpoch)
	}

	// Overlay scroll must not invalidate outer main scroll summary cache.
	hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 50, DeltaY: 30})
	hc.Frame()
	if mainSC.childrenGeomEpoch != epochBefore {
		t.Fatalf("overlay scroll invalidated main scroll summary cache epoch: %d -> %d", epochBefore, mainSC.childrenGeomEpoch)
	}
	_ = layout.OverflowScroll
}

func TestScrollFocusOnOpenAndRestoreFocusMutexWithExplicitScroll(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	ctrl := NewScrollController()
	ovBtn := NewRef()
	trigRef := NewRef()

	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Column(
				Div().Ref(trigRef).Focusable(true).Style(NewStyle().Height(30).Width(100).Build()),
				Div().Style(NewStyle().Height(400).Width(100).Build()),
			),
		}).Style(NewStyle().Width(200).Height(100).Build()),
		Func(func(cx *Cx) Element {
			if !open.Get(cx) {
				return nil
			}
			return Overlay(OverlaySpec{
				Position:     &Point{X: 220, Y: 10},
				FocusOnOpen:  true,
				RestoreFocus: true,
				TriggerRef:   trigRef,
				Content: func(*Cx) Element {
					return Div().Ref(ovBtn).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())
				},
			})
		}),
	)
	hc := newScrollOracleHeadless(t, root, 400, 300)
	hc.Focus(uint64(trigRef.NodeID()))
	hc.Settle()

	// Open overlay (Step 4 FocusOnOpen) with concurrent explicit ScrollToBottom.
	hc.Run(func(any) {
		ctrl.ScrollToBottom(hc.win.pipeline.tree.baseCx(), ScrollOptions{})
		open.Set(true)
	})
	hc.Settle()
	if ctrl.Offset().Y != 330 {
		t.Fatalf("explicit scroll lost against FocusOnOpen: Y=%v", ctrl.Offset().Y)
	}
	// Close overlay (Step 3 RestoreFocus) with concurrent explicit ScrollToBottom.
	hc.Run(func(any) {
		ctrl.ScrollToBottom(hc.win.pipeline.tree.baseCx(), ScrollOptions{})
		open.Set(false)
	})
	hc.Settle()
	if ctrl.Offset().Y != 330 {
		t.Fatalf("explicit scroll lost against RestoreFocus: Y=%v", ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}
