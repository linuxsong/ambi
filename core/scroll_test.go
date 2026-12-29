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

	assertNoVerifyErr(t, hc)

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
	hc.win.pipeline.tree.markScrollOffsetDirty(svNode)
	hc.Settle()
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

	// Nested 6 scroll containers split into independent tests:
	// (a) pure ScrollIntoView success hitting membersExtra (allMembersLiveAndScrollable);
	// (b) override on ctrls[5] hitting consumedOwnersExtra.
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
	var deepOK bool
	hcDeep.Run(func(any) {
		deepRef.ScrollIntoView(hcDeep.win.pipeline.tree.baseCx(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			deepOK = ok
		}})
	})
	hcDeep.Settle()
	if !deepOK {
		t.Fatal("deep 6-layer ScrollIntoView should settle true via membersExtra")
	}
	var deepRes []string
	hcDeep.Run(func(any) {
		cx := hcDeep.win.pipeline.tree.baseCx()
		deepRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			deepRes = append(deepRes, fmt.Sprintf("deep:%v", ok))
		}})
		ctrls[5].ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
			deepRes = append(deepRes, fmt.Sprintf("c5:%v", ok))
		}})
	})
	hcDeep.Settle()
	if !slices.Equal(deepRes, []string{"deep:false", "c5:true"}) {
		t.Fatalf("deep nested override on ctrls[5] = %v, want [deep:false c5:true]", deepRes)
	}
	assertNoVerifyErr(t, hcDeep)

	// Same-controller and same-target ScrollIntoView supersession (R2 P1-3).
	supCtrl := NewScrollController()
	supRef := NewRef()
	hcSup := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: supCtrl,
		Child: Column(
			Div().Style(NewStyle().Height(160).Width(80).Shrink(0).Build()),
			Div().Ref(supRef).Style(NewStyle().Height(30).Width(80).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(120).Height(80).Build()), 200, 120)
	var ctrlSup []string
	hcSup.Run(func(any) {
		cx := hcSup.win.pipeline.tree.baseCx()
		supCtrl.ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ctrlSup = append(ctrlSup, fmt.Sprintf("c1:%v", ok)) }})
		supCtrl.ScrollToY(cx, 50, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ctrlSup = append(ctrlSup, fmt.Sprintf("c2:%v", ok)) }})
	})
	hcSup.Settle()
	if !slices.Equal(ctrlSup, []string{"c1:false", "c2:true"}) || supCtrl.Offset().Y != 50 {
		t.Fatalf("same-ctrl supersede = %v Y=%v, want [c1:false c2:true] Y=50", ctrlSup, supCtrl.Offset().Y)
	}
	var ivSup []string
	hcSup.Run(func(any) {
		cx := hcSup.win.pipeline.tree.baseCx()
		supRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ivSup = append(ivSup, fmt.Sprintf("iv1:%v", ok)) }})
		supRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ivSup = append(ivSup, fmt.Sprintf("iv2:%v", ok)) }})
	})
	hcSup.Settle()
	if !slices.Equal(ivSup, []string{"iv1:false", "iv2:true"}) {
		t.Fatalf("same-target ScrollIntoView supersede = %v, want [iv1:false iv2:true]", ivSup)
	}
	assertNoVerifyErr(t, hcSup)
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
	o1Ref := NewRef()
	var o2Placed PlacedOverlay
	// Exact geometry (R0-P1-8):
	// Viewport.Width=320, trig width=60 initially at X=[240,300] (20px free on right < 80).
	// O1 (width=80) flips left to PanelRect=[160,240], flippedHorizontal=true.
	// O2 (width=80) inherits flip to PanelRect=[80,160], lastInheritBesideFlip=true.
	// ScrollToX(140) moves trig to X=[100,160] (160px free on right >= 80).
	// O1 unflips right to the EXACT SAME PanelRect=[160,240], flippedHorizontal=false.
	// O2's trigger did not move, so overlay_phase.go:572 (inheritBesideFlip != lastInheritBesideFlip)
	// is the sole trigger that relocates O2 to PanelRect=[240,320].
	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisHorizontal,
			Controller: mainCtrl,
			Child: Row(
				Div().Style(NewStyle().Width(240).Height(40).Shrink(0).Build()),
				Div().Ref(trigRef).Style(NewStyle().Width(60).Height(40).Shrink(0).Build()),
				Div().Style(NewStyle().Width(200).Height(40).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(320).Height(80).Build()),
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
	o1Node := hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.overlays[0])
	o2Node := hc.win.pipeline.tree.arena.resolve(hc.win.pipeline.tree.overlays[1])
	if !o1Node.overlayCold().flippedHorizontal {
		t.Fatalf("expected O1 initially flippedHorizontal=true, placed=%+v", o1Node.overlayCold().placed)
	}
	if !o2Node.overlayCold().lastInheritBesideFlip || o2Placed.PanelRect.X != 80 {
		t.Fatalf("expected O2 initially flipped to X=80, lastInherit=%v placed=%+v", o2Node.overlayCold().lastInheritBesideFlip, o2Placed)
	}
	o1PanelBefore := o1Node.overlayCold().placed.PanelRect

	hc.Run(func(any) {
		mainCtrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 140, ScrollOptions{})
	})
	hc.Settle()

	if o1Node.overlayCold().flippedHorizontal {
		t.Fatalf("expected O1 unflipped after ScrollToX(140), placed=%+v", o1Node.overlayCold().placed)
	}
	if o1Node.overlayCold().placed.PanelRect != o1PanelBefore {
		t.Fatalf("expected O1 PanelRect unchanged across flip (%+v vs %+v)", o1Node.overlayCold().placed.PanelRect, o1PanelBefore)
	}
	if o2Node.overlayCold().lastInheritBesideFlip || o2Placed.PanelRect.X != 240 {
		t.Fatalf("expected O2 unflipped to X=240 via inheritBesideFlip, lastInherit=%v placed=%+v", o2Node.overlayCold().lastInheritBesideFlip, o2Placed)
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

	// Resize(scale 1 -> 2) with fractional offset verifies snapped physical shift,
	// hit testing, LocalPosition, Cx.NodeBounds, ContextMenu, and Inspect.{Bounds, ClipRect, VisibleRect}.
	hc.Resize(300, 200, 2)
	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 180.3, ScrollOptions{})
	})
	hc.Settle()
	svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
	if svNode.scrollCold().prevScale != 2 {
		t.Fatalf("prevScale after Resize(2) = %v, want 2", svNode.scrollCold().prevScale)
	}
	// At scale 2, round(180.3 * 2) = 361 physical px -> logical shift = 180.5.
	// Target unscrolled Y=200 -> window Y=19.5.
	sc2Info, err := hc.Inspect("target")
	if err != nil {
		t.Fatal(err)
	}
	sc2Bounds := Rect{X: sc2Info.Bounds.X, Y: sc2Info.Bounds.Y, Width: sc2Info.Bounds.Width, Height: sc2Info.Bounds.Height}
	sc2Clip := Rect{X: sc2Info.ClipRect.X, Y: sc2Info.ClipRect.Y, Width: sc2Info.ClipRect.Width, Height: sc2Info.ClipRect.Height}
	sc2Vis := Rect{X: sc2Info.VisibleRect.X, Y: sc2Info.VisibleRect.Y, Width: sc2Info.VisibleRect.Width, Height: sc2Info.VisibleRect.Height}
	if sc2Info.Bounds.Y != 19.5 || sc2Info.ClipRect.Height != 100 || sc2Vis != sc2Bounds.Intersect(sc2Clip) {
		t.Fatalf("scale=2 fractional inspect mismatch: bounds=%+v clip=%+v vis=%+v", sc2Info.Bounds, sc2Info.ClipRect, sc2Info.VisibleRect)
	}
	clickedLocal = Point{}
	nodeBounds = Rect{}
	ctxAnchor = Rect{}
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 30, PositionY: 35.5})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 30, PositionY: 35.5})
	hc.Settle()
	if clickedLocal != (Point{X: 30, Y: 16}) || nodeBounds.Y != 19.5 {
		t.Fatalf("scale=2 fractional coords mismatch: local=%+v nodeBounds=%+v", clickedLocal, nodeBounds)
	}
	hc.Focus(sc2Info.NodeID)
	hc.Settle()
	hc.SendKey(corebridge.KeyInput{Key: string(KeyMenu)})
	hc.Settle()
	if ctxAnchor.Y != 19.5 {
		t.Fatalf("scale=2 ContextMenu AnchorRect.Y = %v, want 19.5", ctxAnchor.Y)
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

	// 1b. Independent reverse declaration order with main-tree ScrollView scroll + Oracle (R0-P2-6).
	mCtrlRevO := NewScrollController()
	bRefO := NewRef()
	aCtrlRevO := NewScrollController()
	var bPlacedO PlacedOverlay
	rootRevOracle := Column(
		Overlay(OverlaySpec{
			AnchorRef: bRefO,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().ID("ov-b-oracle").Style(NewStyle().Width(50).Height(20).Build())
			},
			OnPlaced: func(_ *Cx, pl PlacedOverlay) { bPlacedO = pl },
		}),
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: mCtrlRevO,
			Child: Column(
				Div().Style(NewStyle().Height(120).Width(100).Shrink(0).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: aCtrlRevO,
							Child: Column(
								Div().Style(NewStyle().Height(150).Width(80).Shrink(0).Build()),
								Div().Ref(bRefO).Style(NewStyle().Height(20).Width(80).Shrink(0).Build()),
								Div().Style(NewStyle().Height(150).Width(80).Shrink(0).Build()),
							).Style(NewStyle().Shrink(0).Build()),
						}).Style(NewStyle().Width(100).Height(80).Build())
					},
				}),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(120).Height(80).Build()),
	)
	hcRevO := newScrollOracleHeadless(t, rootRevOracle, 400, 300)
	hcRevO.Run(func(any) {
		cx := hcRevO.win.pipeline.tree.baseCx()
		mCtrlRevO.ScrollToY(cx, 30, ScrollOptions{})
		aCtrlRevO.ScrollToY(cx, 100, ScrollOptions{})
	})
	hcRevO.Settle()
	// Overlay A is fixed at (10,10); bRefO unscrolled Y=150 -> scrolled Y=50 -> window Y=60, PanelRect Y=80.
	if bPlacedO.TriggerRect.Y != 60 || bPlacedO.PanelRect.Y != 80 {
		t.Fatalf("reverse declaration oracle placed mismatch: trig=%+v panel=%+v, want trig.Y=60 panel.Y=80",
			bPlacedO.TriggerRect, bPlacedO.PanelRect)
	}
	assertNoVerifyErr(t, hcRevO)

	// 1c. Reverse declaration order with main-tree ScrollView scroll + needMainRestart (R0-P2-6).
	mCtrlRev := NewScrollController()
	bRef2 := NewRef()
	aCtrlRev := NewScrollController()
	var b2Placed PlacedOverlay
	revMainRestart := NewState(false)
	rootRevRestart := Column(
		Overlay(OverlaySpec{
			AnchorRef: bRef2,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div().ID("ov-b2").Style(NewStyle().Width(50).Height(20).Build())
			},
			OnPlaced: func(_ *Cx, pl PlacedOverlay) { b2Placed = pl },
		}),
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: mCtrlRev,
			Child: Column(
				Div().Style(NewStyle().Height(120).Width(100).Shrink(0).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return ScrollView(ScrollViewSpec{
									Axis:       ScrollAxisVertical,
									Controller: aCtrlRev,
									Child: Column(
										Div().Style(NewStyle().Height(150).Width(80).Build()),
										Div().Ref(bRef2).Style(NewStyle().Height(20).Width(80).Build()),
										Div().Style(NewStyle().Height(150).Width(80).Build()),
									),
								}).Style(NewStyle().Width(100).Height(80).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if revMainRestart.Get(rc) {
											panic("rev-ov-restart")
										}
										return RGB(0x112233)
									}),
								})
							},
							func(error, func()) Element { return Div().ID("rev-fb").Style(NewStyle().Width(40).Height(20).Build()) },
						)
					},
				}),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(120).Height(80).Build()),
	)
	hcRev2 := newHeadlessCore(corebridge.HeadlessConfig{Root: rootRevRestart, Width: 400, Height: 300, Scale: 1, ManualClock: true})
	t.Cleanup(hcRev2.Close)
	var b2Node *RenderNode
	for _, id := range hcRev2.win.pipeline.tree.overlays {
		if n := hcRev2.win.pipeline.tree.arena.resolve(id); n != nil && n.overlayCold() != nil && n.overlayCold().spec.anchorRef == bRef2 {
			b2Node = n
		}
	}
	if b2Node == nil || b2Placed.TriggerRect.Y != 160 {
		t.Fatalf("expected initial b2 overlay and trigger Y=160 before restart, node=%v placed=%+v", b2Node, b2Placed)
	}
	hcRev2.Run(func(any) {
		cx := hcRev2.win.pipeline.tree.baseCx()
		mCtrlRev.ScrollToY(cx, 30, ScrollOptions{})
		aCtrlRev.ScrollToY(cx, 100, ScrollOptions{})
		revMainRestart.Set(true)
	})
	hcRev2.Settle()
	if mCtrlRev.Offset().Y != 30 {
		t.Fatalf("main ScrollView offset lost across restart: %v", mCtrlRev.Offset().Y)
	}
	if _, err := hcRev2.Inspect("rev-fb"); err != nil {
		t.Fatalf("expected rev-fb mounted after restart: %v", err)
	}
	if b2Node.overlayCold().state == overlayActive || b2Node.overlayCold().placed != (PlacedOverlay{}) {
		t.Fatalf("expected b2 deactivated with cleared placed after fallback unmount, state=%d placed=%+v",
			b2Node.overlayCold().state, b2Node.overlayCold().placed)
	}

	// 2. Fast-path layer 0 relocates, then single-layer ovDirtyStyle propagates pendingInhMask
	// to nested layer 1 so runOverlayFastPath returns false at overlay_phase.go:643-644 (R0-P2-5 / R2 P1-3).
	npMainCtrl := NewScrollController()
	npRef := NewRef()
	hoverRef := NewRef()
	rootNP := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: npMainCtrl,
			Child: Column(
				Div().Style(NewStyle().Height(100).Width(80).Shrink(0).Build()),
				Div().Ref(npRef).Style(NewStyle().Height(20).Width(80).Shrink(0).Build()),
				Div().Style(NewStyle().Height(200).Width(80).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(100).Height(80).Build()),
		Overlay(OverlaySpec{
			AnchorRef: npRef,
			Placement: OverlayBelow,
			Content: func(*Cx) Element {
				return Div(
					Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 20},
						Content: func(*Cx) Element {
							return Div().ID("np-ov1").Style(NewStyle().Width(40).Height(20).Build())
						},
					}),
				).Ref(hoverRef).Style(
					NewStyle().Width(50).Height(20).TextColor(RGB(0x111111)).Hover(
						NewStyle().TextColor(RGB(0xff0000)).Build(),
					).Build(),
				)
			},
		}),
	)
	hcNP := newScrollOracleHeadless(t, rootNP, 400, 300)
	hoverNode := hcNP.win.pipeline.tree.arena.resolve(hoverRef.NodeID())
	hcNP.Run(func(any) {
		npMainCtrl.ScrollToY(hcNP.win.pipeline.tree.baseCx(), 40, ScrollOptions{})
		// Dirty only layer 0's style so canRunOverlayFastPath returns true; layer 0 propagates
		// pendingInhMask to nested layer 1 inside runOverlayFastPath, triggering fallback at :643-644.
		hcNP.win.input.setHoverFlag(hoverNode.id)
	})
	hcNP.Settle()
	npOv0Node := hcNP.win.pipeline.tree.arena.resolve(hcNP.win.pipeline.tree.overlays[0])
	if npOv0Node.prevBounds != npOv0Node.bounds || npOv0Node.bounds.Y != 80 {
		t.Fatalf("non-panic fallback lost layer 0 prevBounds: prev=%+v bounds=%+v", npOv0Node.prevBounds, npOv0Node.bounds)
	}
	assertNoVerifyErr(t, hcNP)

	// 3. Fast-path layer 0 relocates, layer 1 triggers panic fallback -> layer 0 prevBounds updated.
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

	// Single-row hover using real .Hover(...) + SendPointer(Move) must not invalidate O(1) summary cache (R0-P2-5).
	hoverRows := make([]Element, rowCount)
	hoverStyle := NewStyle().Height(20).Width(200).Background(RGB(0x112233)).Hover(NewStyle().Background(RGB(0x445566)).Build()).Build()
	for i := range rowCount {
		hoverRows[i] = Div().Style(hoverStyle)
	}
	hCtrl := NewScrollController()
	hcHover := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: hCtrl,
			Child:      Column(hoverRows...),
		}).Style(NewStyle().Width(200).Height(200).Build()),
		Width:                400,
		Height:               300,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hcHover.Close)
	hNode := hcHover.win.pipeline.tree.arena.resolve(hCtrl.NodeID())
	hSC := hNode.scrollCold()
	hEpochBefore := hSC.childrenGeomEpoch
	hcHover.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseMove, Type: corebridge.PointerTypeMouse, PositionX: 20, PositionY: 10})
	hcHover.Settle()
	if hSC.childrenGeomEpoch != hEpochBefore {
		t.Fatalf("real .Hover pointer move invalidated scroll summary cache epoch: %d -> %d", hEpochBefore, hSC.childrenGeomEpoch)
	}

	// Overlay scroll must not invalidate outer main scroll summary cache.
	mainNode := hc.win.pipeline.tree.arena.resolve(mainCtrl.NodeID())
	mainSC := mainNode.scrollCold()
	epochBefore := mainSC.childrenGeomEpoch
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

func TestScrollViewInnerBoxContentLayoutProps(t *testing.T) {
	t.Parallel()
	// Explicit Gap, JustifyContent, and AlignItems move onto the inner content box (R0-DE-1).
	explicit := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisVertical,
		Child: Column(
			Div().ID("c1").Style(NewStyle().Width(40).Height(20).Build()),
			Div().ID("c2").Style(NewStyle().Width(40).Height(20).Build()),
		).ID("wrap"),
	}).Style(NewStyle().Width(200).Height(200).Gap(10).JustifyContent(Center).AlignItems(Center).Build())
	hcExp := newScrollOracleHeadless(t, explicit, 300, 300)
	wrapInfo, err := hcExp.Inspect("wrap")
	if err != nil {
		t.Fatal(err)
	}
	// Inner box aligns wrap (width 40, height 40) centered in 200x200.
	if wrapInfo.Bounds.X != 80 || wrapInfo.Bounds.Y != 80 {
		t.Fatalf("explicit inner box AlignItems/JustifyContent failed: wrap bounds=%+v, want X=80 Y=80", wrapInfo.Bounds)
	}
	assertNoVerifyErr(t, hcExp)

	// Unset AlignItems defaults to Stretch on the inner content box.
	stretched := ScrollView(ScrollViewSpec{
		Axis:  ScrollAxisVertical,
		Child: Div().ID("stretch-child").Style(NewStyle().Height(20).Build()),
	}).Style(NewStyle().Width(200).Height(200).Gap(10).JustifyContent(Center).Build())
	hcStr := newScrollOracleHeadless(t, stretched, 300, 300)
	chInfo, err := hcStr.Inspect("stretch-child")
	if err != nil {
		t.Fatal(err)
	}
	if chInfo.Bounds.Width != 200 || chInfo.Bounds.Y != 90 {
		t.Fatalf("default inner box AlignItemsStretch/JustifyCenter failed: bounds=%+v, want Width=200 Y=90", chInfo.Bounds)
	}
	assertNoVerifyErr(t, hcStr)
}

func TestScrollHiddenPreservesOffset(t *testing.T) {
	t.Parallel()
	hideSelf := NewState(false)
	hideParent := NewState(false)
	ctrl := NewScrollController()
	root := Func(func(cx *Cx) Element {
		parentStyle := NewStyle().Width(220).Height(120).Build()
		if hideParent.Get(cx) {
			parentStyle = NewStyle().Width(220).Height(120).Hidden(true).Build()
		}
		svStyle := NewStyle().Width(200).Height(100).Build()
		if hideSelf.Get(cx) {
			svStyle = NewStyle().Width(200).Height(100).Hidden(true).Build()
		}
		return Div(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child:      Div().Style(NewStyle().Width(180).Height(400).Build()),
			}).Style(svStyle),
		).Style(parentStyle)
	})
	hc := newScrollOracleHeadless(t, root, 300, 200)
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 120})
	hc.Settle()
	if ctrl.Offset().Y != 120 {
		t.Fatalf("initial offset.Y = %v, want 120", ctrl.Offset().Y)
	}

	// Self hidden preserves offset, prevOffset, and prevMaxY.
	hideSelf.Set(true)
	hc.Settle()
	svNode := hc.win.pipeline.tree.arena.resolve(ctrl.NodeID())
	sc := svNode.scrollCold()
	if ctrl.Offset().Y != 120 || sc.prevOffset.Y != 120 || !sc.hasPrevMax || sc.prevMaxY != 300 {
		t.Fatalf("self hidden lost scroll state: offset=%v prevOffset=%v hasPrevMax=%v prevMaxY=%v",
			sc.offset, sc.prevOffset, sc.hasPrevMax, sc.prevMaxY)
	}
	assertNoVerifyErr(t, hc)

	hideSelf.Set(false)
	hc.Settle()
	if ctrl.Offset().Y != 120 {
		t.Fatalf("offset.Y after self unhide = %v, want 120", ctrl.Offset().Y)
	}

	// Ancestor hidden preserves offset, prevOffset, and prevMaxY.
	hideParent.Set(true)
	hc.Settle()
	if ctrl.Offset().Y != 120 || sc.prevOffset.Y != 120 || !sc.hasPrevMax || sc.prevMaxY != 300 {
		t.Fatalf("ancestor hidden lost scroll state: offset=%v prevOffset=%v hasPrevMax=%v prevMaxY=%v",
			sc.offset, sc.prevOffset, sc.hasPrevMax, sc.prevMaxY)
	}
	assertNoVerifyErr(t, hc)

	hideParent.Set(false)
	hc.Settle()
	if ctrl.Offset().Y != 120 {
		t.Fatalf("offset.Y after ancestor unhide = %v, want 120", ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollRTLHorizontalRangeAndConsumers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		make func(ctrl *ScrollController, targetRef *Ref) Element
	}{
		{
			name: "ScrollView",
			make: func(ctrl *ScrollController, targetRef *Ref) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisHorizontal,
					Controller: ctrl,
					Child: Row(
						Div().ID("rtl-a").Style(NewStyle().Width(200).Height(60).Shrink(0).Build()),
						Div().ID("rtl-b").Ref(targetRef).Focusable(true).Style(NewStyle().Width(200).Height(60).Shrink(0).Build()),
					).Style(NewStyle().Shrink(0).Build()),
				}).ID("rtl-sv").Style(NewStyle().Width(200).Height(80).LayoutDirection(LayoutDirectionRightToLeft).Build())
			},
		},
		{
			name: "DivOverflowXScroll",
			make: func(ctrl *ScrollController, targetRef *Ref) Element {
				return Div(
					Row(
						Div().ID("rtl-a").Style(NewStyle().Width(200).Height(60).Shrink(0).Build()),
						Div().ID("rtl-b").Ref(targetRef).Focusable(true).Style(NewStyle().Width(200).Height(60).Shrink(0).Build()),
					).Style(NewStyle().Shrink(0).Build()),
				).ID("rtl-sv").ScrollController(ctrl).Style(
					NewStyle().Width(200).Height(80).OverflowXScroll().LayoutDirection(LayoutDirectionRightToLeft).Build(),
				)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := NewScrollController()
			targetRef := NewRef()
			hc := newScrollOracleHeadless(t, tc.make(ctrl, targetRef), 300, 120)
			info := ctrl.Info()
			if info.Max.X != 0 || info.Min.X != -200 {
				t.Fatalf("RTL scroll range = [%v, %v], want [-200, 0]", info.Min.X, info.Max.X)
			}
			// Wheel negative dx scrolls left into negative offset.X.
			// RTL root (width 200) sits right-aligned at X=[100,300] inside 300x120 viewport.
			hc.SendWheel(corebridge.WheelInput{PositionX: 150, PositionY: 30, DeltaX: -50})
			hc.Settle()
			if ctrl.Offset().X != -50 {
				t.Fatalf("RTL wheel offset.X = %v, want -50", ctrl.Offset().X)
			}
			// KeyLeft moves further negative; KeyRight returns toward 0.
			hc.Focus(uint64(targetRef.NodeID()))
			hc.Settle()
			hc.Run(func(any) {
				ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), -40, ScrollOptions{})
			})
			hc.Settle()
			hc.SendKey(corebridge.KeyInput{Key: string(KeyLeft)})
			hc.Settle()
			if ctrl.Offset().X != -40-keyScrollLineStep {
				t.Fatalf("RTL KeyLeft offset.X = %v, want %v", ctrl.Offset().X, -40-keyScrollLineStep)
			}
			hc.SendKey(corebridge.KeyInput{Key: string(KeyRight)})
			hc.Settle()
			if ctrl.Offset().X != -40 {
				t.Fatalf("RTL KeyRight offset.X = %v, want -40", ctrl.Offset().X)
			}
			// ScrollIntoView target sits on the left side of the RTL row and scrolls to Min.X == -200.
			hc.Run(func(any) {
				ctrl.ScrollToX(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{})
			})
			hc.Settle()
			var settled bool
			hc.Run(func(any) {
				targetRef.ScrollIntoView(hc.win.pipeline.tree.baseCx(), ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) { settled = ok },
				})
			})
			hc.Settle()
			if !settled || ctrl.Offset().X != -200 {
				t.Fatalf("RTL ScrollIntoView settled=%v offset.X=%v, want true/-200", settled, ctrl.Offset().X)
			}
			ins, err := hc.Inspect("rtl-sv")
			if err != nil {
				t.Fatal(err)
			}
			if ins.Scroll == nil || ins.Scroll.MinX != -200 || ins.Scroll.MaxX != 0 || ins.Scroll.OffsetX != -200 {
				t.Fatalf("RTL Inspect.Scroll = %+v, want min=-200 max=0 offset=-200", ins.Scroll)
			}
			bInfo, err := hc.Inspect("rtl-b")
			if err != nil {
				t.Fatal(err)
			}
			hit := hitTestTree(hc.win.pipeline.tree, Point{X: bInfo.Bounds.X + 10, Y: bInfo.Bounds.Y + 10})
			if hit == nil || hit.id != targetRef.NodeID() {
				t.Fatalf("RTL hitTest after scroll = %v, want rtl-b (%d)", hit, targetRef.NodeID())
			}
			assertNoVerifyErr(t, hc)
		})
	}
}

func TestScrollUncommittedControllerRebindOracle(t *testing.T) {
	t.Parallel()
	// 1. Main-tree rebind + same-frame scroll.
	bindSecond := NewState(false)
	ctrlMain := NewScrollController()
	var mainSettled bool
	rootMain := Func(func(cx *Cx) Element {
		var c1, c2 *ScrollController
		if bindSecond.Get(cx) {
			c2 = ctrlMain
		} else {
			c1 = ctrlMain
		}
		return Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c1, Child: Div().Style(NewStyle().Height(300).Build())}).ID("sv1").Style(NewStyle().Width(100).Height(80).Build()),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c2, Child: Div().Style(NewStyle().Height(300).Build())}).ID("sv2").Style(NewStyle().Width(100).Height(80).Build()),
		)
	})
	hcMain := newScrollOracleHeadless(t, rootMain, 200, 200)
	hcMain.Run(func(any) {
		bindSecond.Set(true)
		ctrlMain.ScrollToY(hcMain.win.pipeline.tree.baseCx(), 80, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { mainSettled = ok },
		})
	})
	hcMain.Settle()
	sv1Ins, _ := hcMain.Inspect("sv1")
	sv2Ins, _ := hcMain.Inspect("sv2")
	if !mainSettled || sv1Ins.Scroll.OffsetY != 0 || sv2Ins.Scroll.OffsetY != 80 {
		t.Fatalf("main rebind failed: settled=%v sv1=%+v sv2=%+v", mainSettled, sv1Ins.Scroll, sv2Ins.Scroll)
	}
	assertNoVerifyErr(t, hcMain)

	// 2. Overlay-internal rebind + same-frame scroll.
	ovBindSecond := NewState(false)
	ctrlOv := NewScrollController()
	var ovSettled bool
	rootOv := Overlay(OverlaySpec{
		Position: &Point{X: 10, Y: 10},
		Content: func(cx *Cx) Element {
			var c1, c2 *ScrollController
			if ovBindSecond.Get(cx) {
				c2 = ctrlOv
			} else {
				c1 = ctrlOv
			}
			return Column(
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c1, Child: Div().Style(NewStyle().Height(300).Build())}).ID("ov1").Style(NewStyle().Width(100).Height(80).Build()),
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c2, Child: Div().Style(NewStyle().Height(300).Build())}).ID("ov2").Style(NewStyle().Width(100).Height(80).Build()),
			)
		},
	})
	hcOv := newScrollOracleHeadless(t, rootOv, 300, 250)
	hcOv.Run(func(any) {
		ovBindSecond.Set(true)
		ctrlOv.ScrollToY(hcOv.win.pipeline.tree.baseCx(), 70, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { ovSettled = ok },
		})
	})
	hcOv.Settle()
	ov1Ins, _ := hcOv.Inspect("ov1")
	ov2Ins, _ := hcOv.Inspect("ov2")
	if !ovSettled || ov1Ins.Scroll.OffsetY != 0 || ov2Ins.Scroll.OffsetY != 70 {
		t.Fatalf("overlay rebind failed: settled=%v ov1=%+v ov2=%+v", ovSettled, ov1Ins.Scroll, ov2Ins.Scroll)
	}
	assertNoVerifyErr(t, hcOv)

	// 3. Cross-domain main -> new Overlay same-frame rebind + scroll.
	moveToOv := NewState(false)
	ctrlCross := NewScrollController()
	var crossSettled bool
	rootCross := Func(func(cx *Cx) Element {
		moved := moveToOv.Get(cx)
		var mainC, ovC *ScrollController
		if moved {
			ovC = ctrlCross
		} else {
			mainC = ctrlCross
		}
		var ov Element
		if moved {
			ov = Overlay(OverlaySpec{
				Position: &Point{X: 150, Y: 10},
				Content: func(*Cx) Element {
					return ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ovC, Child: Div().Style(NewStyle().Height(300).Build())}).ID("cross-ov").Style(NewStyle().Width(100).Height(80).Build())
				},
			})
		}
		return Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: mainC, Child: Div().Style(NewStyle().Height(300).Build())}).ID("cross-main").Style(NewStyle().Width(100).Height(80).Build()),
			ov,
		)
	})
	hcCross := newScrollOracleHeadless(t, rootCross, 300, 200)
	hcCross.Run(func(any) {
		moveToOv.Set(true)
		ctrlCross.ScrollToY(hcCross.win.pipeline.tree.baseCx(), 60, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { crossSettled = ok },
		})
	})
	hcCross.Settle()
	cmIns, _ := hcCross.Inspect("cross-main")
	coIns, _ := hcCross.Inspect("cross-ov")
	if !crossSettled || cmIns.Scroll.OffsetY != 0 || coIns.Scroll.OffsetY != 60 {
		t.Fatalf("main->overlay rebind failed: settled=%v main=%+v ov=%+v", crossSettled, cmIns.Scroll, coIns.Scroll)
	}
	assertNoVerifyErr(t, hcCross)

	// 4. Phase 2 recovery sets needLiveScrollCtrlCommit=true; resolvePendingScrollController
	// must read live tree without writing external controller state.
	rebindAndPanic := NewState(false)
	ctrlRec := NewScrollController()
	refRec := NewRef()
	var recSettled, recRefSettled bool
	rootRec := Func(func(cx *Cx) Element {
		moved := rebindAndPanic.Get(cx)
		var c1, c2 *ScrollController
		if moved {
			c2 = ctrlRec
		} else {
			c1 = ctrlRec
		}
		return Column(
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c1, Child: Div().Style(NewStyle().Height(300).Build())}).ID("rec-sv1").Style(NewStyle().Width(100).Height(80).Build()),
			ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: c2, Child: Column(
				Div().Style(NewStyle().Height(180).Width(80).Shrink(0).Build()),
				Div().Ref(refRec).Style(NewStyle().Height(20).Width(80).Shrink(0).Build()),
				Div().Style(NewStyle().Height(100).Width(80).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build())}).ID("rec-sv2").Style(NewStyle().Width(100).Height(80).Build()),
			ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
						Background: NewComputed(func(rc ReadContext) Color {
							if rebindAndPanic.Get(rc) {
								panic("rebind-phase2-boom")
							}
							return RGB(0x112233)
						}),
					})
				},
				func(error, func()) Element { return Div().ID("rec-fb").Style(NewStyle().Width(40).Height(20).Build()) },
			),
		)
	})
	hcRec := newScrollOracleHeadless(t, rootRec, 300, 260)
	hcRec.Run(func(any) {
		rebindAndPanic.Set(true)
		cx := hcRec.win.pipeline.tree.baseCx()
		ctrlRec.ScrollToY(cx, 55, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { recSettled = ok },
		})
	})
	hcRec.Settle()
	r1Ins, _ := hcRec.Inspect("rec-sv1")
	r2Ins, _ := hcRec.Inspect("rec-sv2")
	if !recSettled || r1Ins.Scroll.OffsetY != 0 || r2Ins.Scroll.OffsetY != 55 {
		t.Fatalf("Phase 2 recovery live rebind failed: settled=%v sv1=%+v sv2=%+v", recSettled, r1Ins.Scroll, r2Ins.Scroll)
	}
	// Also exercise resolvePendingRef under needLiveRefCommit=true.
	refPanic := NewState(false)
	refRec2 := NewRef()
	rootRefRec := Column(
		ScrollView(ScrollViewSpec{
			Axis: ScrollAxisVertical,
			Child: Column(
				Div().Style(NewStyle().Height(180).Width(80).Shrink(0).Build()),
				Div().Ref(refRec2).Style(NewStyle().Height(20).Width(80).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(100).Height(80).Build()),
		ErrorBoundary(
			func(*Cx) Element {
				return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
					Background: NewComputed(func(rc ReadContext) Color {
						if refPanic.Get(rc) {
							panic("ref-phase2-boom")
						}
						return RGB(0x112233)
					}),
				})
			},
			func(error, func()) Element {
				return Div().ID("ref-rec-fb").Style(NewStyle().Width(40).Height(20).Build())
			},
		),
	)
	hcRefRec := newScrollOracleHeadless(t, rootRefRec, 300, 260)
	hcRefRec.Run(func(any) {
		refPanic.Set(true)
		refRec2.ScrollIntoView(hcRefRec.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { recRefSettled = ok },
		})
	})
	hcRefRec.Settle()
	if !recRefSettled {
		t.Fatal("Phase 2 recovery ref.ScrollIntoView should settle true")
	}
	assertNoVerifyErr(t, hcRec)
	assertNoVerifyErr(t, hcRefRec)
}

func TestScrollViewZeroExtentNegativeOverflow(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisBoth,
		Controller: ctrl,
		Child: Div(
			Div().Style(NewStyle().Absolute().Left(10).Top(-30).Width(0).Height(10).Build()),
			Div().Style(NewStyle().Absolute().Left(-40).Top(10).Width(10).Height(0).Build()),
		).Style(NewStyle().Width(200).Height(200).Build()),
	}).Style(NewStyle().Width(100).Height(100).Build())
	hc := newScrollOracleHeadless(t, root, 200, 200)
	info := ctrl.Info()
	if info.Min.Y > -30 || info.Min.X > -40 {
		t.Fatalf("zero-extent negative overflow lost: info=%+v, want Min.X<=-40 Min.Y<=-30", info)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollInspectWindowClipRectMatchesVisibleRect(t *testing.T) {
	t.Parallel()
	outerCtrl := NewScrollController()
	innerCtrl := NewScrollController()
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			Div().Style(NewStyle().Height(60).Width(200).Shrink(0).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: innerCtrl,
				Child: OnWheel(func(*Cx, WheelEvent) bool { return false }, Column(
					Div().Style(NewStyle().Height(50).Width(180).Shrink(0).Build()),
					Div().ID("nested-target").Style(NewStyle().Height(40).Width(180).Shrink(0).Build()),
					Div().Style(NewStyle().Height(200).Width(180).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build())),
			}).Style(NewStyle().Width(180).Height(100).Shrink(0).Build()),
			Div().Style(NewStyle().Height(200).Width(200).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(200).Height(120).Build())

	hc := newScrollOracleHeadless(t, root, 300, 200)
	check := func(label string, wantBounds, wantClip, wantVis corebridge.Rect) {
		t.Helper()
		ins, err := hc.Inspect("nested-target")
		if err != nil {
			t.Fatal(err)
		}
		if ins.Bounds != wantBounds || ins.ClipRect != wantClip || ins.VisibleRect != wantVis {
			t.Fatalf("%s: got bounds=%+v clip=%+v vis=%+v, want bounds=%+v clip=%+v vis=%+v",
				label, ins.Bounds, ins.ClipRect, ins.VisibleRect, wantBounds, wantClip, wantVis)
		}
	}
	// Initial: target spans outer bottom edge Y=120 -> visible Y=[110,120].
	check("initial",
		corebridge.Rect{X: 0, Y: 110, Width: 180, Height: 40},
		corebridge.Rect{X: 0, Y: 60, Width: 180, Height: 60},
		corebridge.Rect{X: 0, Y: 110, Width: 180, Height: 10},
	)
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		outerCtrl.ScrollToY(cx, 30, ScrollOptions{})
		innerCtrl.ScrollToY(cx, 70, ScrollOptions{})
	})
	hc.Settle()
	// After outer Y=30, inner Y=70: inner sits at Y=[30,130] clipped by outer [0,120] -> [30,120];
	// target sits at Y=[10,50], crossing inner's top clip boundary Y=30 -> visible Y=[30,50].
	check("after-nested-scroll",
		corebridge.Rect{X: 0, Y: 10, Width: 180, Height: 40},
		corebridge.Rect{X: 0, Y: 30, Width: 180, Height: 90},
		corebridge.Rect{X: 0, Y: 30, Width: 180, Height: 20},
	)
	assertNoVerifyErr(t, hc)
}

func TestScrollSameFrameMountControllerAndRefIntoView(t *testing.T) {
	t.Parallel()
	show := NewState(false)
	ctrl := NewScrollController()
	targetRef := NewRef()
	root := Func(func(cx *Cx) Element {
		if !show.Get(cx) {
			return Div().Style(NewStyle().Width(200).Height(100).Build())
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child: Column(
				Div().Style(NewStyle().Height(250).Width(100).Shrink(0).Build()),
				Div().Ref(targetRef).Style(NewStyle().Height(30).Width(100).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(200).Height(100).Build())
	})
	hc := newScrollOracleHeadless(t, root, 300, 200)

	// Always-unmounted controller and ref settle false.
	var unmountedCtrlOK, unmountedRefOK = true, true
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToBottom(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { unmountedCtrlOK = ok }})
		targetRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { unmountedRefOK = ok }})
	})
	hc.Settle()
	if unmountedCtrlOK || unmountedRefOK {
		t.Fatalf("unmounted ctrl/ref should settle false: ctrl=%v ref=%v", unmountedCtrlOK, unmountedRefOK)
	}
	assertNoVerifyErr(t, hc)

	// Same-frame mount + ctrl.ScrollToBottom settles true and lands at bottom.
	var mountCtrlOK bool
	hc.Run(func(any) {
		show.Set(true)
		ctrl.ScrollToBottom(hc.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { mountCtrlOK = ok },
		})
	})
	hc.Settle()
	if !mountCtrlOK || ctrl.Offset().Y != 180 {
		t.Fatalf("same-frame mount ScrollToBottom: ok=%v offset.Y=%v, want true/180", mountCtrlOK, ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)

	// Remount with fresh ref + same-frame ref.ScrollIntoView settles true and scrolls into view.
	show2 := NewState(false)
	ctrl2 := NewScrollController()
	ref2 := NewRef()
	root2 := Func(func(cx *Cx) Element {
		if !show2.Get(cx) {
			return Div().Style(NewStyle().Width(200).Height(100).Build())
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl2,
			Child: Column(
				Div().Style(NewStyle().Height(250).Width(100).Shrink(0).Build()),
				Div().Ref(ref2).Style(NewStyle().Height(30).Width(100).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(200).Height(100).Build())
	})
	hc2 := newScrollOracleHeadless(t, root2, 300, 200)
	var mountRefOK bool
	hc2.Run(func(any) {
		show2.Set(true)
		ref2.ScrollIntoView(hc2.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { mountRefOK = ok },
		})
	})
	hc2.Settle()
	if !mountRefOK || ctrl2.Offset().Y != 180 {
		t.Fatalf("same-frame mount ref.ScrollIntoView: ok=%v offset.Y=%v, want true/180", mountRefOK, ctrl2.Offset().Y)
	}
	assertNoVerifyErr(t, hc2)
}

func TestScrollToNodeRejectsCrossContainerCrossLayerAndHidden(t *testing.T) {
	t.Parallel()
	ctrl1, ctrl2 := NewScrollController(), NewScrollController()
	ownRef, otherRef, ovRef, hiddenRef := NewRef(), NewRef(), NewRef(), NewRef()
	root := Column(
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl1,
			Child: Column(
				Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build()),
				Div().Ref(ownRef).Style(NewStyle().Height(30).Width(100).Shrink(0).Build()),
				Div().Ref(hiddenRef).Style(NewStyle().Height(30).Width(100).Hidden(true).Shrink(0).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 200, Y: 10},
					Content: func(*Cx) Element {
						return Div().Ref(ovRef).Style(NewStyle().Width(60).Height(30).Build())
					},
				}),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(140).Height(80).Build()),
		ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl2,
			Child: Column(
				Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build()),
				Div().Ref(otherRef).Style(NewStyle().Height(30).Width(100).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(140).Height(80).Build()),
	)
	hc := newScrollOracleHeadless(t, root, 320, 220)

	for _, tc := range []struct {
		name string
		id   func() NodeID
	}{
		{"self-container", func() NodeID { return ctrl1.NodeID() }},
		{"cross-container", func() NodeID { return otherRef.NodeID() }},
		{"cross-overlay", func() NodeID { return ovRef.NodeID() }},
		{"hidden-target", func() NodeID { return hiddenRef.NodeID() }},
	} {
		// Pair with same-frame ScrollIntoView(ownRef) to prove rejected ScrollToNode
		// does not register consumedOwners and does not downgrade ownRef's settlement.
		hc.Run(func(any) {
			ctrl1.ScrollToY(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{})
		})
		hc.Settle()
		var ivOK bool
		badOK := true
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ownRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ivOK = ok }})
			ctrl1.ScrollToNode(cx, tc.id(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { badOK = ok }})
		})
		hc.Settle()
		if !ivOK {
			t.Fatalf("%s: rejected ScrollToNode downgraded prior ScrollIntoView", tc.name)
		}
		if badOK {
			t.Fatalf("%s: ScrollToNode unexpectedly settled true", tc.name)
		}
		// Rejecting the target must also leave offset untouched when run alone.
		beforeY := ctrl1.Offset().Y
		soloOK := true
		hc.Run(func(any) {
			ctrl1.ScrollToNode(hc.win.pipeline.tree.baseCx(), tc.id(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { soloOK = ok }})
		})
		hc.Settle()
		if soloOK || ctrl1.Offset().Y != beforeY {
			t.Fatalf("%s solo: ok=%v offset.Y=%v want false/%v", tc.name, soloOK, ctrl1.Offset().Y, beforeY)
		}
	}

	// Valid ScrollToNode with OnSettled hits verifySettlementLiveness (scroll.go:1569-1573).
	hc.Run(func(any) {
		ctrl1.ScrollToY(hc.win.pipeline.tree.baseCx(), 0, ScrollOptions{})
	})
	hc.Settle()
	var validNodeOK bool
	hc.Run(func(any) {
		ctrl1.ScrollToNode(hc.win.pipeline.tree.baseCx(), ownRef.NodeID(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { validNodeOK = ok },
		})
	})
	hc.Settle()
	if !validNodeOK || ctrl1.Offset().Y != 150 {
		t.Fatalf("valid ScrollToNode: ok=%v offset.Y=%v, want true/150", validNodeOK, ctrl1.Offset().Y)
	}

	// Nested ScrollView must also reject ScrollToNode on its own container ID (R2 P1-1).
	outerCtrl, innerCtrl := NewScrollController(), NewScrollController()
	hcNested := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			Div().Style(NewStyle().Height(100).Width(80).Shrink(0).Build()),
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: innerCtrl,
				Child:      Div().Style(NewStyle().Height(200).Width(80).Shrink(0).Build()),
			}).Style(NewStyle().Width(100).Height(80).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(120).Height(80).Build()), 200, 120)
	nestedSelfOK := true
	hcNested.Run(func(any) {
		innerCtrl.ScrollToNode(hcNested.win.pipeline.tree.baseCx(), innerCtrl.NodeID(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { nestedSelfOK = ok },
		})
	})
	hcNested.Settle()
	if nestedSelfOK || outerCtrl.Offset().Y != 0 || innerCtrl.Offset().Y != 0 {
		t.Fatalf("nested ScrollToNode(self): ok=%v outer=%+v inner=%+v, want false/0/0",
			nestedSelfOK, outerCtrl.Offset(), innerCtrl.Offset())
	}
	assertNoVerifyErr(t, hcNested)
	assertNoVerifyErr(t, hc)
}

func TestScrollRunFallbackInPaintTxDoubleErrorPrunesController(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width: 200, Height: 120, Scale: 1, ManualClock: true,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: ctrl,
					Child:      Div().Style(NewStyle().Width(80).Height(200).Build()),
				}).Style(NewStyle().Width(100).Height(80).Build())
			},
			func(error, func()) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
		),
	})
	t.Cleanup(hc.Close)
	if !ctrl.Attached() {
		t.Fatal("expected controller attached before fallback double error")
	}
	eb := findFirstKind(hc.win.pipeline.tree.rootNode(), kindErrorBoundary)
	hc.win.pipeline.tree.layout.MarkDirty(invalidLayoutID)
	tx := &presentRestartState{scale: 1}
	err := hc.win.pipeline.runFallbackInPaintTx(
		hc.win.pipeline.render.workBuffer(),
		eb,
		errors.New("paint-orig"),
		LightTheme(),
		1,
		Rect{Width: 200, Height: 120},
		1,
		Rect{Width: 200, Height: 120},
		Rect{Width: 200, Height: 120},
		tx,
	)
	if err == nil {
		t.Fatal("expected double error from runFallbackInPaintTx")
	}
	if ctrl.Attached() {
		t.Fatal("expected dead ScrollController pruned on runFallbackInPaintTx rollback")
	}
	if _, exists := hc.win.pipeline.tree.scrollControllers[ctrl]; exists {
		t.Fatal("expected scrollControllers map entry removed on rollback")
	}
}

func TestScrollDisabledBlockedAndOrthogonalContain(t *testing.T) {
	t.Parallel()
	// 1. Disabled ScrollView rejects default wheel.
	disCtrl := NewScrollController()
	hcDis := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: disCtrl,
		Child:      Div().Style(NewStyle().Width(100).Height(300).Build()),
	}).Disabled(true).Style(NewStyle().Width(150).Height(100).Build()), 200, 150)
	hcDis.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 50})
	hcDis.Settle()
	if disCtrl.Offset().Y != 0 {
		t.Fatalf("disabled ScrollView scrolled to Y=%v", disCtrl.Offset().Y)
	}
	assertNoVerifyErr(t, hcDis)

	// 2. Overlay-blocked ScrollView (nodeBlockedByOverlay true mid-dispatch) rejects default wheel.
	ovCtrl := NewScrollController()
	var ovNodeID NodeID
	var hcBlk *headlessCore
	hcBlk = newScrollOracleHeadless(t, Overlay(OverlaySpec{
		Position: &Point{X: 10, Y: 10},
		Content: func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ovCtrl,
				Child:      Div().Style(NewStyle().Width(100).Height(300).Build()),
			}).Style(NewStyle().Width(120).Height(80).Build()).OnWheel(func(*Cx, WheelEvent) bool {
				ov := hcBlk.win.pipeline.tree.arena.resolve(ovNodeID)
				if ov != nil && ov.overlayCold() != nil {
					ov.overlayCold().spec.passThrough = true
				}
				return false
			})
		},
	}), 200, 150)
	ovNodeID = hcBlk.win.pipeline.tree.overlays[0]
	hcBlk.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 40, DeltaY: 50})
	hcBlk.Settle()
	if ovCtrl.Offset().Y != 0 {
		t.Fatalf("overlay-blocked ScrollView scrolled to Y=%v", ovCtrl.Offset().Y)
	}

	// 3. Orthogonal axes: horizontal ScrollChainContain inside ScrollAxisBoth outer.
	outerCtrl := NewScrollController()
	innerCtrl := NewScrollController()
	focusRef := NewRef()
	rootOrth := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisBoth,
		Controller: outerCtrl,
		Child: Column(
			ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisHorizontal,
				Controller: innerCtrl,
				Chain:      ScrollChainContain,
				Child:      Div().Ref(focusRef).Focusable(true).Style(NewStyle().Width(400).Height(60).Shrink(0).Build()),
			}).Style(NewStyle().Width(180).Height(70).Shrink(0).Build()),
			Div().Style(NewStyle().Width(400).Height(260).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(200).Height(120).Build())
	hcOrth := newScrollOracleHeadless(t, rootOrth, 240, 160)

	// Mixed wheel: horizontal consumed & contained by inner, vertical propagates to outer.
	hcOrth.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 30, DeltaX: 50, DeltaY: 40})
	hcOrth.Settle()
	if innerCtrl.Offset().X != 50 || outerCtrl.Offset().X != 0 || outerCtrl.Offset().Y != 40 {
		t.Fatalf("orthogonal wheel mismatch: inner=%+v outer=%+v, want inner.X=50 outer=(0,40)", innerCtrl.Offset(), outerCtrl.Offset())
	}
	// Further horizontal wheel past inner max still contained (outer.X remains 0).
	// Keep PositionY inside inner's visible band after outer scrolled Y=40 (inner height 70 -> visible [0,30]).
	hcOrth.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 10, DeltaX: 500, DeltaY: 0})
	hcOrth.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 10, DeltaX: 500, DeltaY: 0})
	hcOrth.Settle()
	if !float32Equal(innerCtrl.Offset().X, innerCtrl.Info().Max.X) || outerCtrl.Offset().X != 0 {
		t.Fatalf("horizontal ScrollChainContain leaked at max: inner=%+v outer=%+v", innerCtrl.Offset(), outerCtrl.Offset())
	}
	// L5 keyboard: KeyDown propagates past horizontal inner; KeyRight is contained at inner max.
	// Reset offsets after Focus(focusRef)'s RevealFocus (focusRef is wider than inner/outer).
	hcOrth.Focus(uint64(focusRef.NodeID()))
	hcOrth.Settle()
	hcOrth.Run(func(any) {
		cx := hcOrth.win.pipeline.tree.baseCx()
		outerCtrl.ScrollTo(cx, Point{X: 0, Y: 40}, ScrollOptions{})
		innerCtrl.ScrollToX(cx, innerCtrl.Info().Max.X, ScrollOptions{})
	})
	hcOrth.Settle()
	outerYBefore := outerCtrl.Offset().Y
	hcOrth.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
	hcOrth.Settle()
	if outerCtrl.Offset().Y <= outerYBefore {
		t.Fatalf("KeyDown should propagate past horizontal inner: before=%v after=%v", outerYBefore, outerCtrl.Offset().Y)
	}
	hcOrth.SendKey(corebridge.KeyInput{Key: string(KeyRight)})
	hcOrth.Settle()
	if outerCtrl.Offset().X != 0 {
		t.Fatalf("KeyRight should be contained by horizontal ScrollChainContain: outer.X=%v", outerCtrl.Offset().X)
	}
	assertNoVerifyErr(t, hcOrth)
}

func TestScrollInvalidCommandsDoNotSupersedeOrSuppressFocus(t *testing.T) {
	t.Parallel()
	otherCtrl := NewScrollController()
	otherRef := NewRef()
	hcOther := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: otherCtrl,
		Child:      Div().Ref(otherRef).Style(NewStyle().Width(80).Height(200).Build()),
	}).Style(NewStyle().Width(100).Height(100).Build()), 120, 120)
	_ = hcOther

	ctrl := NewScrollController()
	unboundCtrl := NewScrollController()
	unboundRef := NewRef()
	r1, r2, hiddenRef := NewRef(), NewRef(), NewRef()
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child: Column(
			Div().Ref(r1).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
			Div().Ref(hiddenRef).Style(NewStyle().Height(20).Width(100).Hidden(true).Shrink(0).Build()),
			Div().Style(NewStyle().Height(300).Width(100).Shrink(0).Build()),
			Div().Ref(r2).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(200).Height(100).Build())
	hc := newScrollOracleHeadless(t, root, 240, 140)
	hc.Focus(uint64(r1.NodeID()))
	hc.Settle()

	var ok1 bool
	hidRefOK := true
	results := make([]bool, 11)
	for i := range results {
		results[i] = true
	}
	deadID := NodeID(0xdeadbeef)
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		ctrl.ScrollToY(cx, 120, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ok1 = ok }})
		r2.Focus(cx)
		// Bound ScrollToNode invalid/dead/hidden/self/cross-tree targets must not supersede ok1 or suppress r2 focus.
		ctrl.ScrollToNode(cx, 0, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[0] = ok }})
		ctrl.ScrollToNode(cx, deadID, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[1] = ok }})
		ctrl.ScrollToNode(cx, hiddenRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[2] = ok }})
		ctrl.ScrollToNode(cx, ctrl.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[3] = ok }})
		ctrl.ScrollToNode(cx, otherRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[4] = ok }})
		// ScrollToIndex, cross-tree, nil, and unmounted ctrl/Ref must not supersede ok1 or suppress r2 focus.
		ctrl.ScrollToIndex(cx, 0, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[5] = ok }})
		otherCtrl.ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[6] = ok }})
		(*ScrollController)(nil).ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[7] = ok }})
		unboundCtrl.ScrollToY(cx, 10, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[8] = ok }})
		unboundRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[9] = ok }})
		// Hidden ScrollIntoView (both ID and Ref) must also stay side-effect free.
		cx.ScrollIntoView(hiddenRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { results[10] = ok }})
		hiddenRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { hidRefOK = ok }})
		if !hidRefOK {
			t.Error("hiddenRef.ScrollIntoView fired synchronously")
		}
	})
	hc.Settle()
	if !ok1 {
		t.Fatal("valid ScrollToY was superseded by invalid commands")
	}
	if hidRefOK {
		t.Fatal("hiddenRef.ScrollIntoView unexpectedly settled true")
	}
	for i, got := range results {
		if got {
			t.Fatalf("invalid command [%d] unexpectedly settled true", i)
		}
	}
	// Focus(r2) issued after valid ScrollToY must NOT be suppressed by trailing invalid commands.
	if ctrl.Offset().Y < 280 {
		t.Fatalf("RevealFocus for r2 was falsely suppressed by invalid commands: offset.Y=%v", ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollWheelCallbackQueueAndPostEventDefer(t *testing.T) {
	t.Parallel()
	ctrl := NewScrollController()
	var hc *headlessCore
	hc = newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child: Div().Style(NewStyle().Width(120).Height(300).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				// Sending wheel inside an event callback hits !canAcceptSyncInput queue path (scroll_input.go:31-33).
				hc.SendWheel(corebridge.WheelInput{PositionX: 40, PositionY: 40, DeltaY: 50})
			}
			return true
		}),
	}).Style(NewStyle().Width(150).Height(100).Build()), 200, 140)
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 40, PositionY: 40})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 40, PositionY: 40})
	hc.Settle()
	if ctrl.Offset().Y != 50 {
		t.Fatalf("wheel queued inside pointer callback offset.Y = %v, want 50", ctrl.Offset().Y)
	}

	// Non-empty postEvents queue must defer dispatchWheelSync (scroll_input.go:47-49).
	var postRan bool
	hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
		postRan = true
	})
	deferred := hc.win.dispatchWheelSync(WheelEvent{Position: Point{X: 40, Y: 40}, Delta: Point{Y: 30}})
	if !deferred {
		t.Fatal("expected dispatchWheelSync to defer when lifecycle.hasPostEvents() is true")
	}
	if ctrl.Offset().Y != 50 {
		t.Fatalf("deferred wheel mutated offset prematurely: Y=%v", ctrl.Offset().Y)
	}
	hc.Settle()
	if !postRan || ctrl.Offset().Y != 80 {
		t.Fatalf("after Settle: postRan=%v offset.Y=%v, want true/80", postRan, ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollNestedCacheInvalidationAndShrinkClamp(t *testing.T) {
	t.Parallel()
	topCtrl, outerCtrl, innerCtrl := NewScrollController(), NewScrollController(), NewScrollController()
	tall := NewState(true)
	root := Func(func(cx *Cx) Element {
		h := float32(300)
		if !tall.Get(cx) {
			h = 150
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: topCtrl,
			Child: Column(
				ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: outerCtrl,
					Child: Column(
						ScrollView(ScrollViewSpec{
							Axis:       ScrollAxisVertical,
							Controller: innerCtrl,
							Child:      Div().Style(NewStyle().Width(100).Height(h).Build()),
						}).Style(NewStyle().Width(140).Height(100).Shrink(0).Build()),
						Div().Style(NewStyle().Width(140).Height(200).Shrink(0).Build()),
					).Style(NewStyle().Shrink(0).Build()),
				}).Style(NewStyle().Width(160).Height(120).Shrink(0).Build()),
				Div().Style(NewStyle().Width(160).Height(200).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(200).Height(150).Build())
	})
	hc := newScrollOracleHeadless(t, root, 260, 220)
	topNode := hc.win.pipeline.tree.arena.resolve(topCtrl.NodeID())
	outerNode := hc.win.pipeline.tree.arena.resolve(outerCtrl.NodeID())
	topSC := topNode.scrollCold()
	outerSC := outerNode.scrollCold()
	if !topSC.cachedContentValid || !outerSC.cachedContentValid {
		t.Fatal("expected top and outer scroll summary caches valid after initial settle")
	}
	// Pre-set subDirtySummary|subDirtyPaint on outer so missing==0 on middle ancestor;
	// markScrollOffsetDirty must still walk through to invalidate top's cache (R2 P2-1).
	topEpochBefore := topSC.childrenGeomEpoch
	outerEpochBefore := outerSC.childrenGeomEpoch
	outerNode.dirty |= subDirtySummary | subDirtyPaint
	hc.win.pipeline.tree.markScrollOffsetDirty(hc.win.pipeline.tree.arena.resolve(innerCtrl.NodeID()))
	if outerSC.cachedContentValid || outerSC.childrenGeomEpoch == outerEpochBefore {
		t.Fatalf("markScrollOffsetDirty did not invalidate middle cache: valid=%v epoch %d->%d",
			outerSC.cachedContentValid, outerEpochBefore, outerSC.childrenGeomEpoch)
	}
	if topSC.cachedContentValid || topSC.childrenGeomEpoch == topEpochBefore {
		t.Fatalf("markScrollOffsetDirty stopped early before invalidating top cache: valid=%v epoch %d->%d",
			topSC.cachedContentValid, topEpochBefore, topSC.childrenGeomEpoch)
	}
	hc.Settle()

	// Shrinking content clamps inner offset.Y from 180 -> 50 and triggers markScrollOffsetDirty (R0-P2-2).
	hc.Run(func(any) {
		innerCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 180, ScrollOptions{})
	})
	hc.Settle()
	seqBefore := hc.win.pipeline.tree.fullDirtySeq
	tall.Set(false)
	hc.Settle()
	if innerCtrl.Offset().Y != 50 {
		t.Fatalf("shrink clamp offset.Y = %v, want 50", innerCtrl.Offset().Y)
	}
	if hc.win.pipeline.tree.fullDirtySeq <= seqBefore {
		t.Fatalf("shrink clamp did not bump fullDirtySeq: %d -> %d", seqBefore, hc.win.pipeline.tree.fullDirtySeq)
	}
	assertNoVerifyErr(t, hc)
}

func TestCompareMappedNodeIDRejectsZeroFoldAndDeadNodes(t *testing.T) {
	t.Parallel()
	app := NewApp()
	mainTree := newTreeStore(app)
	refTree := newVerifyTreeStore(app)
	mLive := mainTree.arena.alloc()
	mDead := mainTree.arena.alloc()
	mDeadID := mDead.id
	mainTree.arena.markDead(mDead)
	rLive := refTree.arena.alloc()
	rOther := refTree.arena.alloc()
	rDead := refTree.arena.alloc()
	rDeadID := rDead.id
	refTree.arena.markDead(rDead)

	m := map[NodeID]NodeID{
		mLive.id: rLive.id,
		mDeadID:  rLive.id,
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, 0, 0, m); err != nil {
		t.Fatalf("(0,0) unexpected error: %v", err)
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, 0, rLive.id, m); err == nil {
		t.Fatal("(0,rLive) must fail")
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, mLive.id, 0, m); err == nil {
		t.Fatal("(mLive,0) must not fold to zero")
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, mLive.id, rLive.id, m); err != nil {
		t.Fatalf("(mLive,rLive) unexpected error: %v", err)
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, mLive.id, rOther.id, m); err == nil {
		t.Fatal("(mLive,rOther) must fail")
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, mDeadID, rLive.id, m); err == nil {
		t.Fatal("(mDead,rLive) must reject dead main node")
	}
	if err := compareMappedNodeID("p overlayCold anchorHostOverlay", mainTree, refTree, mLive.id, rDeadID, m); err == nil {
		t.Fatal("(mLive,rDead) must reject dead ref node")
	}
}

func TestScrollR3SingleConvergenceSemantics(t *testing.T) {
	t.Parallel()

	t.Run("SameFrameUnhideScrollAndSuppress", func(t *testing.T) {
		t.Parallel()
		show := NewState(false)
		ctrl := NewScrollController()
		focusRef, midRef := NewRef(), NewRef()
		root := Func(func(cx *Cx) Element {
			midStyle := NewStyle().Height(40).Width(100).Shrink(0)
			if !show.Get(cx) {
				midStyle = midStyle.Hidden(true)
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Div().Style(NewStyle().Height(120).Width(100).Shrink(0).Build()),
					Div().Ref(midRef).Style(midStyle.Build()),
					Div().Style(NewStyle().Height(220).Width(100).Shrink(0).Build()),
					Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc := newScrollOracleHeadless(t, root, 240, 140)
		var ivOK bool
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			focusRef.Focus(cx)
			midRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ivOK = ok }})
			show.Set(true)
		})
		hc.Settle()
		if !ivOK || ctrl.Offset().Y != 60 {
			t.Fatalf("same-frame unhide ScrollIntoView: ok=%v Y=%v, want true/60", ivOK, ctrl.Offset().Y)
		}
		assertNoVerifyErr(t, hc)

		// Also verify bound ScrollToNode targeting a node unhidden in the same frame.
		show2 := NewState(false)
		ctrl2 := NewScrollController()
		f2, t2 := NewRef(), NewRef()
		root2 := Func(func(cx *Cx) Element {
			st := NewStyle().Height(40).Width(100).Shrink(0)
			if !show2.Get(cx) {
				st = st.Hidden(true)
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl2,
				Child: Column(
					Div().Style(NewStyle().Height(120).Width(100).Shrink(0).Build()),
					Div().Ref(t2).Style(st.Build()),
					Div().Style(NewStyle().Height(220).Width(100).Shrink(0).Build()),
					Div().Ref(f2).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc2 := newScrollOracleHeadless(t, root2, 240, 140)
		var toNodeOK bool
		hc2.Run(func(any) {
			cx := hc2.win.pipeline.tree.baseCx()
			f2.Focus(cx)
			ctrl2.ScrollToNode(cx, t2.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { toNodeOK = ok }})
			show2.Set(true)
		})
		hc2.Settle()
		if !toNodeOK || ctrl2.Offset().Y != 60 {
			t.Fatalf("same-frame unhide ScrollToNode: ok=%v Y=%v, want true/60", toNodeOK, ctrl2.Offset().Y)
		}
		assertNoVerifyErr(t, hc2)
	})

	t.Run("SameFrameGlobalKeyMigration", func(t *testing.T) {
		t.Parallel()
		moved := NewState(false)
		ctrl1, ctrl2 := NewScrollController(), NewScrollController()
		gk := NewGlobalKey()
		targetRef, focusRef := NewRef(), NewRef()
		root := Func(func(cx *Cx) Element {
			item := Div().GlobalKey(gk).Ref(targetRef).Style(NewStyle().Height(40).Width(100).Shrink(0).Build())
			var c1Child, c2Child Element
			if moved.Get(cx) {
				c1Child = Column(
					Div().Style(NewStyle().Height(120).Width(100).Shrink(0).Build()),
					item,
					Div().Style(NewStyle().Height(220).Width(100).Shrink(0).Build()),
					Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build())
				c2Child = Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build())
			} else {
				c1Child = Column(
					Div().Style(NewStyle().Height(380).Width(100).Shrink(0).Build()),
					Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build())
				c2Child = item
			}
			return Column(
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl1, Child: c1Child}).Style(NewStyle().Width(200).Height(100).Build()),
				ScrollView(ScrollViewSpec{Axis: ScrollAxisVertical, Controller: ctrl2, Child: c2Child}).Style(NewStyle().Width(200).Height(80).Build()),
			)
		})
		hc := newScrollOracleHeadless(t, root, 240, 220)
		var migOK bool
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			focusRef.Focus(cx)
			ctrl1.ScrollToNode(cx, targetRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { migOK = ok }})
			moved.Set(true)
		})
		hc.Settle()
		if !migOK || ctrl1.Offset().Y != 60 {
			t.Fatalf("GlobalKey migration ScrollToNode: ok=%v Y=%v, want true/60", migOK, ctrl1.Offset().Y)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("SameFrameRefRebind", func(t *testing.T) {
		t.Parallel()
		bindBottom := NewState(false)
		ctrl := NewScrollController()
		targetRef, focusRef := NewRef(), NewRef()
		root := Func(func(cx *Cx) Element {
			var topR, botR *Ref
			if bindBottom.Get(cx) {
				botR = targetRef
			} else {
				topR = targetRef
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Div().Ref(topR).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
					Div().Style(NewStyle().Height(140).Width(100).Shrink(0).Build()),
					Div().Ref(botR).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
					Div().Style(NewStyle().Height(160).Width(100).Shrink(0).Build()),
					Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc := newScrollOracleHeadless(t, root, 240, 140)
		var rebindOK bool
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			focusRef.Focus(cx)
			targetRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { rebindOK = ok }})
			bindBottom.Set(true)
		})
		hc.Settle()
		if !rebindOK || ctrl.Offset().Y != 120 {
			t.Fatalf("same-frame Ref rebind ScrollIntoView: ok=%v Y=%v, want true/120", rebindOK, ctrl.Offset().Y)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("VisibleAtEnqueueHiddenThisFrameZeroSideEffect", func(t *testing.T) {
		t.Parallel()
		hide := NewState(false)
		ctrl := NewScrollController()
		r1, r2, targetRef := NewRef(), NewRef(), NewRef()
		root := Func(func(cx *Cx) Element {
			tStyle := NewStyle().Height(40).Width(100).Shrink(0)
			if hide.Get(cx) {
				tStyle = tStyle.Hidden(true)
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Div().Ref(r1).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
					Div().Ref(targetRef).Style(tStyle.Build()),
					Div().Style(NewStyle().Height(260).Width(100).Shrink(0).Build()),
					Div().Ref(r2).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc := newScrollOracleHeadless(t, root, 240, 140)
		hc.Focus(uint64(r1.NodeID()))
		hc.Settle()

		var validOK bool
		hideIVOK, hideNodeOK := true, true
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			ctrl.ScrollToY(cx, 120, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { validOK = ok }})
			r2.Focus(cx)
			targetRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { hideIVOK = ok }})
			ctrl.ScrollToNode(cx, targetRef.NodeID(), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { hideNodeOK = ok }})
			hide.Set(true)
		})
		hc.Settle()
		if !validOK || hideIVOK || hideNodeOK {
			t.Fatalf("same-frame hide outcomes: valid=%v hideIV=%v hideNode=%v, want true/false/false", validOK, hideIVOK, hideNodeOK)
		}
		if ctrl.Offset().Y != 240 {
			t.Fatalf("same-frame hidden command suppressed r2 RevealFocus: Y=%v, want 240 (40+260+40-100)", ctrl.Offset().Y)
		}
		assertNoVerifyErr(t, hc)
	})

	t.Run("UnboundSameFrameMountSupersedeAndSuppress", func(t *testing.T) {
		t.Parallel()
		mounted := NewState(false)
		mountCtrl := NewScrollController()
		mountRef, focusRef := NewRef(), NewRef()
		root := Func(func(cx *Cx) Element {
			if !mounted.Get(cx) {
				return Div().Style(NewStyle().Width(200).Height(100).Build())
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: mountCtrl,
				Child: Column(
					Div().Style(NewStyle().Height(140).Width(100).Shrink(0).Build()),
					Div().Ref(mountRef).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
					Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build()),
					Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc := newScrollOracleHeadless(t, root, 240, 140)
		var cb1, cb2 bool
		cb1 = true
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			focusRef.Focus(cx)
			mountCtrl.ScrollToY(cx, 50, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { cb1 = ok }})
			mountCtrl.ScrollToY(cx, 90, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { cb2 = ok }})
			mounted.Set(true)
		})
		hc.Settle()
		if cb1 || !cb2 || mountCtrl.Offset().Y != 90 {
			t.Fatalf("unbound ctrl mount supersede/suppress: cb1=%v cb2=%v Y=%v, want false/true/90", cb1, cb2, mountCtrl.Offset().Y)
		}
		assertNoVerifyErr(t, hc)

		mounted2 := NewState(false)
		ctrl2 := NewScrollController()
		ref2, f2 := NewRef(), NewRef()
		root2 := Func(func(cx *Cx) Element {
			if !mounted2.Get(cx) {
				return Div().Style(NewStyle().Width(200).Height(100).Build())
			}
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl2,
				Child: Column(
					Div().Style(NewStyle().Height(140).Width(100).Shrink(0).Build()),
					Div().Ref(ref2).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
					Div().Style(NewStyle().Height(200).Width(100).Shrink(0).Build()),
					Div().Ref(f2).Focusable(true).Style(NewStyle().Height(40).Width(100).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(200).Height(100).Build())
		})
		hc2 := newScrollOracleHeadless(t, root2, 240, 140)
		rcb1 := true
		var rcb2 bool
		hc2.Run(func(any) {
			cx := hc2.win.pipeline.tree.baseCx()
			f2.Focus(cx)
			ref2.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { rcb1 = ok }})
			ref2.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { rcb2 = ok }})
			mounted2.Set(true)
		})
		hc2.Settle()
		if rcb1 || !rcb2 || ctrl2.Offset().Y != 80 {
			t.Fatalf("unbound ref mount supersede/suppress: rcb1=%v rcb2=%v Y=%v, want false/true/80", rcb1, rcb2, ctrl2.Offset().Y)
		}
		assertNoVerifyErr(t, hc2)
	})
}

func TestScrollR3P2Regressions(t *testing.T) {
	t.Parallel()

	// R2 P2-1: OnWheel wrapper around Overlay(...) must be cleared on the overlay host node.
	var called bool
	hcOv := newScrollOracleHeadless(t, OnWheel(func(*Cx, WheelEvent) bool {
		called = true
		return true
	}, Overlay(OverlaySpec{
		Position: &Point{X: 10, Y: 10},
		Content: func(*Cx) Element {
			return Div().Style(NewStyle().Width(40).Height(20).Build())
		},
	})), 200, 120)
	ovNode := hcOv.win.pipeline.tree.arena.resolve(hcOv.win.pipeline.tree.overlays[0])
	if ovNode.cold != nil && ovNode.cold.interact != nil && len(ovNode.cold.interact.wrapWheels) > 0 {
		t.Fatalf("overlay host retained wheelHandlers: %d", len(ovNode.cold.interact.wrapWheels))
	}
	if called {
		t.Fatal("overlay wrapper wheel handler fired unexpectedly")
	}
	assertNoVerifyErr(t, hcOv)

	// R2 P2-2: unknown ScrollAxis enum defaults to vertical scrolling (canY = axis != Horizontal).
	axCtrl := NewScrollController()
	hcAx := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxis(99),
		Controller: axCtrl,
		Child:      Div().Style(NewStyle().Width(300).Height(300).Build()),
	}).Style(NewStyle().Width(100).Height(100).Build()), 200, 200)
	axSC := hcAx.win.pipeline.tree.arena.resolve(axCtrl.NodeID()).scrollCold()
	if axSC.canScrollX || !axSC.canScrollY {
		t.Fatalf("default ScrollAxis(99): canX=%v canY=%v, want false/true", axSC.canScrollX, axSC.canScrollY)
	}
	assertNoVerifyErr(t, hcAx)

	// R2 P2-3: markDirty invalidates higher same-domain scroll ancestor even when middle ancestor has missing==0.
	topCtrl, midCtrl, innerCtrl := NewScrollController(), NewScrollController(), NewScrollController()
	leafRef := NewRef()
	hcNest := newScrollOracleHeadless(t, ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: topCtrl,
		Child: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: midCtrl,
			Child: ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: innerCtrl,
				Child:      Div().Ref(leafRef).Style(NewStyle().Width(80).Height(200).Build()),
			}).Style(NewStyle().Width(100).Height(100).Build()),
		}).Style(NewStyle().Width(120).Height(120).Build()),
	}).Style(NewStyle().Width(140).Height(140).Build()), 200, 200)
	topNode := hcNest.win.pipeline.tree.arena.resolve(topCtrl.NodeID())
	midNode := hcNest.win.pipeline.tree.arena.resolve(midCtrl.NodeID())
	leafNode := hcNest.win.pipeline.tree.arena.resolve(leafRef.NodeID())
	topSC := topNode.scrollCold()
	if !topSC.cachedContentValid {
		t.Fatal("expected top cache valid after initial settle")
	}
	topEpochBefore := topSC.childrenGeomEpoch
	midNode.dirty |= subDirtyBubbleMask(dirtyLayout)
	hcNest.win.pipeline.tree.markDirty(leafNode, dirtyLayout)
	if topSC.cachedContentValid || topSC.childrenGeomEpoch == topEpochBefore {
		t.Fatalf("markDirty stopped early before invalidating top cache: valid=%v epoch %d->%d",
			topSC.cachedContentValid, topEpochBefore, topSC.childrenGeomEpoch)
	}
}

func TestScrollAbortedFrameReplayAppliesScrollByOnce(t *testing.T) {
	t.Parallel()
	// Variant A: ScrollBy(+30) after committed ScrollToY(50) with one-shot beforePaintNode panic.
	ctrl := NewScrollController()
	var onScrollVals []float32
	settled := []bool{}
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			OnScroll: func(_ *Cx, info ScrollInfo) {
				onScrollVals = append(onScrollVals, info.Offset.Y)
			},
			Child: Div().ID("abort-inner").Style(NewStyle().Width(100).Height(400).Build()),
		}).Style(NewStyle().Width(120).Height(100).Build()),
		Width: 200, Height: 140, Scale: 1, ManualClock: true,
	})
	t.Cleanup(hc.Close)

	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 50, ScrollOptions{})
	})
	hc.Settle()
	if ctrl.Offset().Y != 50 {
		t.Fatalf("initial offset.Y = %v, want 50", ctrl.Offset().Y)
	}
	onScrollVals = nil

	tripped := false
	hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if !tripped && n.cold != nil && n.cold.explicitID == "abort-inner" {
			tripped = true
			panic("paint-abort-once")
		}
	}
	var caught any
	func() {
		defer func() { caught = recover() }()
		hc.Run(func(any) {
			ctrl.ScrollBy(hc.win.pipeline.tree.baseCx(), Point{Y: 30}, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { settled = append(settled, ok) },
			})
		})
	}()
	if caught == nil || !tripped {
		t.Fatalf("expected one-shot paint panic, caught=%v tripped=%v", caught, tripped)
	}
	if ctrl.Offset().Y != 50 {
		t.Fatalf("aborted frame did not roll back offset.Y: got %v, want 50", ctrl.Offset().Y)
	}
	hc.Settle()
	if ctrl.Offset().Y != 80 {
		t.Fatalf("replayed ScrollBy offset.Y = %v, want 80", ctrl.Offset().Y)
	}
	if slices.Contains(onScrollVals, 110) || !slices.Equal(onScrollVals, []float32{80}) {
		t.Fatalf("OnScroll observed wrong sequence: %v, want [80]", onScrollVals)
	}
	if !slices.Equal(settled, []bool{true}) {
		t.Fatalf("OnSettled = %v, want [true]", settled)
	}

	// Variant B: ScrollIntoView aborted frame keeps members clean and preserves Focus suppression causality.
	ctrl2 := NewScrollController()
	midRef, focusRef := NewRef(), NewRef()
	var ivSettled []bool
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl2,
			Child: Column(
				Div().Style(NewStyle().Height(120).Width(80).Shrink(0).Build()),
				Div().ID("abort-mid").Ref(midRef).Style(NewStyle().Height(40).Width(80).Shrink(0).Build()),
				Div().Style(NewStyle().Height(220).Width(80).Shrink(0).Build()),
				Div().Ref(focusRef).Focusable(true).Style(NewStyle().Height(40).Width(80).Shrink(0).Build()),
			).Style(NewStyle().Shrink(0).Build()),
		}).Style(NewStyle().Width(120).Height(100).Build()),
		Width: 200, Height: 140, Scale: 1, ManualClock: true,
	})
	t.Cleanup(hc2.Close)

	tripped2 := false
	hc2.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if !tripped2 && n.cold != nil && n.cold.explicitID == "abort-mid" {
			tripped2 = true
			panic("paint-abort-iv")
		}
	}
	var caught2 any
	func() {
		defer func() { caught2 = recover() }()
		hc2.Run(func(any) {
			cx := hc2.win.pipeline.tree.baseCx()
			focusRef.Focus(cx)
			midRef.ScrollIntoView(cx, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { ivSettled = append(ivSettled, ok) },
			})
		})
	}()
	if caught2 == nil || !tripped2 {
		t.Fatalf("expected ScrollIntoView abort panic, caught=%v tripped=%v", caught2, tripped2)
	}
	if ctrl2.Offset().Y != 0 {
		t.Fatalf("aborted ScrollIntoView did not roll back offset.Y: got %v", ctrl2.Offset().Y)
	}
	if len(hc2.win.scroll.pendingSettlements) != 1 || hc2.win.scroll.pendingSettlements[0].outcome != settlementPending {
		t.Fatalf("aborted ScrollIntoView did not restore settlement slot: %+v", hc2.win.scroll.pendingSettlements)
	}
	hc2.Settle()
	if ctrl2.Offset().Y != 60 {
		t.Fatalf("replayed ScrollIntoView lost suppression or double-scrolled: Y=%v, want 60", ctrl2.Offset().Y)
	}
	if !slices.Equal(ivSettled, []bool{true}) {
		t.Fatalf("ScrollIntoView OnSettled = %v, want [true]", ivSettled)
	}
}

func TestScrollOverlayHostRejectedAndUnshiftedCoords(t *testing.T) {
	t.Parallel()
	mainCtrl := NewScrollController()
	var gotBounds Rect
	var gotOK bool
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: mainCtrl,
		Child: Column(
			Div().Style(NewStyle().Height(500).Width(100).Shrink(0).Build()),
			WithID("ov-host", Overlay(OverlaySpec{
				Position: &Point{X: 120, Y: 30},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(40).Build())
				},
			})),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(100).Height(120).Build())
	hc := newScrollOracleHeadless(t, root, 300, 200)
	ovID := hc.win.pipeline.tree.overlays[0]

	// 1. ScrollIntoView(ovHostID) must be rejected without scrolling main tree.
	ivOK := true
	hc.Run(func(any) {
		hc.win.pipeline.tree.baseCx().ScrollIntoView(ovID, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { ivOK = ok },
		})
	})
	hc.Settle()
	if ivOK || mainCtrl.Offset().Y != 0 {
		t.Fatalf("ScrollIntoView(ovHost): ok=%v mainY=%v, want false/0", ivOK, mainCtrl.Offset().Y)
	}

	// 2. Scroll main tree to Y=200; overlay host coords must remain unshifted and unclipped.
	hc.Run(func(any) {
		mainCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 200, ScrollOptions{})
	})
	hc.Settle()
	ovNode := hc.win.pipeline.tree.arena.resolve(ovID)
	gotBounds, gotOK = hc.win.pipeline.tree.baseCx().NodeBounds(ovID)
	want := Rect{X: 120, Y: 30, Width: 60, Height: 40}
	if !gotOK || gotBounds != want {
		t.Fatalf("Cx.NodeBounds(ov-host) = (%+v, %v), want (%+v, true)", gotBounds, gotOK, want)
	}
	prevBounds, prevOK := nodePrevWindowBounds(hc.win.pipeline.tree, ovNode)
	if !prevOK || prevBounds != ovNode.prevBounds {
		t.Fatalf("nodePrevWindowBounds(ov-host) = (%+v, %v), want (%+v, true)", prevBounds, prevOK, ovNode.prevBounds)
	}
	ins, err := hc.Inspect("ov-host")
	if err != nil {
		t.Fatal(err)
	}
	wantBR := corebridge.Rect{X: 120, Y: 30, Width: 60, Height: 40}
	if ins.Bounds != wantBR || ins.VisibleRect != wantBR {
		t.Fatalf("Inspect(ov-host) bounds=%+v clip=%+v vis=%+v, want bounds/vis=%+v",
			ins.Bounds, ins.ClipRect, ins.VisibleRect, wantBR)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollPointerDownOpensFocusOnOpenOverlayWithExplicitScroll(t *testing.T) {
	t.Parallel()
	open := NewState(false)
	ovCtrl := NewScrollController()
	otherRef, btnRef, ovTopRef := NewRef(), NewRef(), NewRef()
	root := Column(
		Div().Ref(otherRef).Focusable(true).Style(NewStyle().Width(80).Height(30).Build()),
		Div().ID("open-btn").Ref(btnRef).Style(NewStyle().Width(80).Height(30).Build()).OnPointer(func(cx *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerDown {
				open.Set(true)
				ovCtrl.ScrollToY(cx, 200, ScrollOptions{})
			}
			// Leave PointerDown unconsumed so Step 1 resolves pointer focus intent != ovTopBtn.
			return false
		}),
		Func(func(cx *Cx) Element {
			if !open.Get(cx) {
				return nil
			}
			return Overlay(OverlaySpec{
				Position:    &Point{X: 150, Y: 10},
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: ovCtrl,
						Child: Column(
							Div().Ref(ovTopRef).Focusable(true).Style(NewStyle().Height(30).Width(80).Shrink(0).Build()),
							Div().Style(NewStyle().Height(350).Width(80).Shrink(0).Build()),
						).Style(NewStyle().Shrink(0).Build()),
					}).Style(NewStyle().Width(100).Height(100).Build())
				},
			})
		}),
	)
	hc := newScrollOracleHeadless(t, root, 320, 200)
	hc.Focus(uint64(otherRef.NodeID()))
	hc.Settle()

	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 20, PositionY: 45})
	hc.SendPointer(corebridge.PointerInput{Phase: corebridge.PointerPhaseUp, Type: corebridge.PointerTypeMouse, Button: corebridge.PointerButtonPrimary, PositionX: 20, PositionY: 45})
	hc.Settle()

	if hc.FocusedNode() != uint64(ovTopRef.NodeID()) {
		t.Fatalf("expected FocusOnOpen to move focus to ovTopRef (%d), got %d", ovTopRef.NodeID(), hc.FocusedNode())
	}
	if ovCtrl.Offset().Y != 200 {
		t.Fatalf("FocusOnOpen RevealFocus overrode explicit ovCtrl.ScrollToY(200): Y=%v", ovCtrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollPhase4aUnmountClearsSuppressionAndRestartDeliversFallback(t *testing.T) {
	t.Parallel()
	// 1. Phase 4a ErrorBoundary unmounts inner scroll container whose command already ran;
	// settlement must be false and stale hadExplicitScroll must NOT suppress outer recoverLostFocus.
	outerCtrl, innerCtrl := NewScrollController(), NewScrollController()
	f1, focusRef2 := NewRef(), NewRef()
	trip := NewState(false)
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: outerCtrl,
		Child: Column(
			ErrorBoundary(
				func(*Cx) Element {
					return ScrollView(ScrollViewSpec{
						Axis:       ScrollAxisVertical,
						Controller: innerCtrl,
						Child: Column(
							Div().Ref(f1).Focusable(true).Style(NewStyle().Height(30).Width(80).Shrink(0).Build()),
							Div().ID("inner-boom").Style(NewStyle().Height(200).Width(80).Shrink(0).Build()),
						).Style(NewStyle().Shrink(0).Build()),
					}).Style(NewStyle().Width(100).Height(80).Build())
				},
				func(error, func()) Element {
					return Div().ID("inner-fb").Style(NewStyle().Width(80).Height(20).Build())
				},
			),
			Div().Style(NewStyle().Height(220).Width(80).Shrink(0).Build()),
			Div().Ref(focusRef2).Focusable(true).Style(NewStyle().Height(40).Width(80).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(140).Height(100).Build())
	hc := newHeadlessCore(corebridge.HeadlessConfig{Root: root, Width: 240, Height: 160, Scale: 1, ManualClock: true})
	t.Cleanup(hc.Close)
	hc.Focus(uint64(f1.NodeID()))
	hc.Settle()

	hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if trip.Get(hc.win.pipeline.tree.baseCx()) && n.cold != nil && n.cold.explicitID == "inner-boom" {
			panic("phase4a-unmount-inner")
		}
	}
	innerOK := true
	hc.Run(func(any) {
		trip.Set(true)
		innerCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 50, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { innerOK = ok },
		})
	})
	hc.Settle()
	if innerOK {
		t.Fatal("unmounted inner scroll command unexpectedly settled true")
	}
	if hc.FocusedNode() != uint64(focusRef2.NodeID()) {
		t.Fatalf("expected recoverLostFocus to focus focusRef2 (%d), got %d", focusRef2.NodeID(), hc.FocusedNode())
	}
	if outerCtrl.Offset().Y == 0 {
		t.Fatal("stale hadExplicitScroll from unmounted inner container suppressed outer RevealFocus")
	}

	// 2. errOverlayTopologyRestart mounts fallback fbCtrl/fbRef inside ErrorBoundary;
	// commands targeting fallback must NOT be prematurely killed mid-restart loop.
	fbCtrl := NewScrollController()
	fbRef := NewRef()
	ovTrip := NewState(false)
	rootRestart := ErrorBoundary(
		func(*Cx) Element {
			return Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(*Cx) Element {
					return Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{
						Background: NewComputed(func(rc ReadContext) Color {
							if ovTrip.Get(rc) {
								panic("ov-topo-restart")
							}
							return RGB(0x223344)
						}),
					})
				},
			})
		},
		func(error, func()) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: fbCtrl,
				Child: Column(
					Div().Style(NewStyle().Height(150).Width(80).Shrink(0).Build()),
					Div().Ref(fbRef).Style(NewStyle().Height(30).Width(80).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(100).Height(80).Build())
		},
	)
	hcOv := newHeadlessCore(corebridge.HeadlessConfig{Root: rootRestart, Width: 240, Height: 160, Scale: 1, ManualClock: true})
	t.Cleanup(hcOv.Close)
	var fbOK, fbRefOK bool
	hcOv.Run(func(any) {
		cx := hcOv.win.pipeline.tree.baseCx()
		ovTrip.Set(true)
		fbCtrl.ScrollToY(cx, 60, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { fbOK = ok }})
		fbRef.ScrollIntoView(cx, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { fbRefOK = ok }})
	})
	hcOv.Settle()
	// Both commands survived errOverlayTopologyRestart into the fallback main tree:
	// fbCtrl.ScrollToY ran first (60), then fbRef.ScrollIntoView scrolled to 100 and superseded fbCtrl.
	if fbOK || !fbRefOK || fbCtrl.Offset().Y != 100 {
		t.Fatalf("fallback commands after restart: fbOK=%v fbRefOK=%v Y=%v, want false/true/100", fbOK, fbRefOK, fbCtrl.Offset().Y)
	}
	// Also verify standalone fallback ScrollToY settles true without being killed mid-restart.
	fbCtrl2 := NewScrollController()
	ovTrip2 := NewState(false)
	hcOv2 := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if ovTrip2.Get(rc) {
									panic("ov-topo-restart-2")
								}
								return RGB(0x223344)
							}),
						})
					},
				})
			},
			func(error, func()) Element {
				return ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisVertical,
					Controller: fbCtrl2,
					Child:      Div().Style(NewStyle().Height(200).Width(80).Build()),
				}).Style(NewStyle().Width(100).Height(80).Build())
			},
		),
		Width: 240, Height: 160, Scale: 1, ManualClock: true,
	})
	t.Cleanup(hcOv2.Close)
	var fb2OK bool
	hcOv2.Run(func(any) {
		ovTrip2.Set(true)
		fbCtrl2.ScrollToY(hcOv2.win.pipeline.tree.baseCx(), 60, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { fb2OK = ok },
		})
	})
	hcOv2.Settle()
	if !fb2OK || fbCtrl2.Offset().Y != 60 {
		t.Fatalf("standalone fallback ScrollToY after restart: ok=%v Y=%v, want true/60", fb2OK, fbCtrl2.Offset().Y)
	}

	// 3. Inline [4] vs overflow 5 explicit scroll commands in a single frame.
	var cs [5]*ScrollController
	var items []Element
	for i := range 5 {
		cs[i] = NewScrollController()
		items = append(items, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: cs[i],
			Child:      Div().Style(NewStyle().Width(60).Height(200).Build()),
		}).Style(NewStyle().Width(60).Height(40).Build()))
	}
	hc5 := newScrollOracleHeadless(t, Column(items...), 200, 260)
	var okCount int
	hc5.Run(func(any) {
		cx := hc5.win.pipeline.tree.baseCx()
		for i := range 4 {
			cs[i].ScrollToY(cx, 20, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
				if ok {
					okCount++
				}
			}})
		}
	})
	hc5.Settle()
	if okCount != 4 {
		t.Fatalf("4 inline explicit commands okCount = %d, want 4", okCount)
	}
	okCount = 0
	hc5.Run(func(any) {
		cx := hc5.win.pipeline.tree.baseCx()
		for i := range 5 {
			cs[i].ScrollToY(cx, 40, ScrollOptions{OnSettled: func(_ *Cx, ok bool) {
				if ok {
					okCount++
				}
			}})
		}
	})
	hc5.Settle()
	if okCount != 5 {
		t.Fatalf("5 overflow explicit commands okCount = %d, want 5", okCount)
	}
	assertNoVerifyErr(t, hc5)
}

func TestScrollDomainCap8And9OverflowAndMembersExtraUnmount(t *testing.T) {
	t.Parallel()
	// 1. cap=8 and cap+1=9 valid mixed commands in a single domain, including supersession
	// after slice growth and Oracle verification (R4 P2-1).
	var cs [9]*ScrollController
	var items []Element
	for i := range 9 {
		cs[i] = NewScrollController()
		items = append(items, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: cs[i],
			Child:      Div().Style(NewStyle().Width(40).Height(200).Build()),
		}).Style(NewStyle().Width(40).Height(25).Build()))
	}
	hc := newScrollOracleHeadless(t, Column(items...), 200, 260)
	var got8 [8]bool
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		for i := range 8 {
			idx := i
			cs[i].ScrollToY(cx, float32(10+i), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { got8[idx] = ok }})
		}
	})
	hc.Settle()
	for i, ok := range got8 {
		if !ok {
			t.Fatalf("cap=8 cmd[%d] failed", i)
		}
	}
	var firstSuperseded = true
	var ninthOK bool
	var gotMid [7]bool
	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		cs[0].ScrollToY(cx, 20, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { firstSuperseded = ok }})
		for i := 1; i < 8; i++ {
			idx := i - 1
			cs[i].ScrollToY(cx, float32(30+i), ScrollOptions{OnSettled: func(_ *Cx, ok bool) { gotMid[idx] = ok }})
		}
		// 9th command triggers buf [8] heap growth and supersedes cs[0].
		cs[0].ScrollToY(cx, 77, ScrollOptions{OnSettled: func(_ *Cx, ok bool) { ninthOK = ok }})
	})
	hc.Settle()
	if firstSuperseded || !ninthOK || cs[0].Offset().Y != 77 {
		t.Fatalf("cap+1=9 supersession failed: first=%v ninth=%v Y=%v", firstSuperseded, ninthOK, cs[0].Offset().Y)
	}
	for i, ok := range gotMid {
		if !ok {
			t.Fatalf("cap+1=9 mid[%d] failed", i)
		}
	}
	assertNoVerifyErr(t, hc)

	// 2. 6-layer nested scroll view: outer member (in membersExtra) loses flagScrollable
	// in Phase 4a while deep6-leaf and inner 5 layers stay live -> hits allScrollMembersLiveAndScrollable
	// membersExtra return false (core/scroll.go:802-803) and settles false (R4 P2-1).
	deepRef2 := NewRef()
	var inner2 Element = Div().ID("deep6-leaf2").Ref(deepRef2).Style(NewStyle().Height(20).Width(20).Build())
	var ctrls2 [6]*ScrollController
	for i := range 6 {
		ctrls2[i] = NewScrollController()
		inner2 = ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrls2[i],
			Child:      Column(Div().Style(NewStyle().Height(40).Width(20).Build()), inner2),
		}).Style(NewStyle().Height(100).Width(100).Build())
	}
	hc6b := newHeadlessCore(corebridge.HeadlessConfig{Root: inner2, Width: 200, Height: 200, Scale: 1, ManualClock: true})
	t.Cleanup(hc6b.Close)
	outerNode := hc6b.win.pipeline.tree.arena.resolve(ctrls2[5].NodeID())
	hc6b.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "deep6-leaf2" {
			outerNode.flags &^= flagScrollable
		}
	}
	deepOK2 := true
	hc6b.Run(func(any) {
		deepRef2.ScrollIntoView(hc6b.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { deepOK2 = ok },
		})
	})
	hc6b.Settle()
	if deepOK2 {
		t.Fatal("expected deep 6-layer ScrollIntoView to settle false when outer membersExtra container loses flagScrollable")
	}
}

func TestScrollPhase4aRefRebindRejectsSettlement(t *testing.T) {
	t.Parallel()
	// R4 P2-2: Phase 4a fallback rebinds the same *Ref to a different NodeID -> OnSettled(false).
	sharedRef := NewRef()
	ctrl := NewScrollController()
	trip := NewState(false)
	root := ErrorBoundary(
		func(*Cx) Element {
			return ScrollView(ScrollViewSpec{
				Axis:       ScrollAxisVertical,
				Controller: ctrl,
				Child: Column(
					Div().Style(NewStyle().Height(120).Width(80).Shrink(0).Build()),
					Div().ID("rebind-a").Ref(sharedRef).Style(NewStyle().Height(30).Width(80).Shrink(0).Build()),
				).Style(NewStyle().Shrink(0).Build()),
			}).Style(NewStyle().Width(100).Height(80).Build())
		},
		func(error, func()) Element {
			return Div().ID("rebind-b").Ref(sharedRef).Style(NewStyle().Width(80).Height(30).Build())
		},
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{Root: root, Width: 200, Height: 140, Scale: 1, ManualClock: true})
	t.Cleanup(hc.Close)
	oldID := sharedRef.NodeID()
	hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if trip.Get(hc.win.pipeline.tree.baseCx()) && n.cold != nil && n.cold.explicitID == "rebind-a" {
			panic("phase4a-ref-rebind")
		}
	}
	rebindOK := true
	hc.Run(func(any) {
		trip.Set(true)
		sharedRef.ScrollIntoView(hc.win.pipeline.tree.baseCx(), ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { rebindOK = ok },
		})
	})
	hc.Settle()
	if sharedRef.NodeID() == oldID || !sharedRef.NodeID().Valid() {
		t.Fatalf("expected sharedRef rebound to new node: old=%d new=%d", oldID, sharedRef.NodeID())
	}
	if rebindOK {
		t.Fatal("expected OnSettled(false) when Phase 4a fallback rebound *Ref to a new node ID")
	}
}

func TestScrollIntoViewTransparentHostNodeID(t *testing.T) {
	t.Parallel()
	// R5 P1-1: ScrollIntoView by transparent host NodeID (targetRef == nil) records
	// the unwrapped geometry node ID so verifySettlementLiveness matches and settles true.
	ctrl := NewScrollController()
	var funcHost *RenderNode
	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child: Column(
			Div().Style(NewStyle().Height(120).Width(80).Shrink(0).Build()),
			Func(func(*Cx) Element {
				return Div().ID("trans-geom").Style(NewStyle().Height(40).Width(80).Shrink(0).Build())
			}),
			Div().Style(NewStyle().Height(200).Width(80).Shrink(0).Build()),
		).Style(NewStyle().Shrink(0).Build()),
	}).Style(NewStyle().Width(120).Height(100).Build())
	hc := newScrollOracleHeadless(t, root, 200, 140)
	funcHost = findFirstKind(hc.win.pipeline.tree.rootNode(), kindFunc)
	if funcHost == nil {
		t.Fatal("expected kindFunc transparent host node")
	}
	var settled bool
	hc.Run(func(any) {
		hc.win.pipeline.tree.baseCx().ScrollIntoView(funcHost.id, ScrollOptions{
			OnSettled: func(_ *Cx, ok bool) { settled = ok },
		})
	})
	hc.Settle()
	if !settled || ctrl.Offset().Y != 60 {
		t.Fatalf("ScrollIntoView(transparentHostID): settled=%v Y=%v, want true/60", settled, ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)
}

func TestScrollRollbackClampsToShrunkRangeAndNonScrollable(t *testing.T) {
	t.Parallel()
	// R5 P1-2: A. End-to-end range shrink + same-frame paint abort stays within [Min, Max] with Oracle green.
	ctrl := NewScrollController()
	tall := NewState(true)
	root := Func(func(cx *Cx) Element {
		h := float32(400)
		if !tall.Get(cx) {
			h = 160
		}
		return ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().ID("r5-shrink-inner").Style(NewStyle().Width(100).Height(h).Build()),
		}).Style(NewStyle().Width(120).Height(100).Build())
	})
	hc := newScrollOracleHeadless(t, root, 200, 140)
	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 150, ScrollOptions{})
	})
	hc.Settle()
	if ctrl.Offset().Y != 150 {
		t.Fatalf("initial offset.Y = %v, want 150", ctrl.Offset().Y)
	}

	tripped := false
	hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if !tripped && n.cold != nil && n.cold.explicitID == "r5-shrink-inner" {
			tripped = true
			panic("r5-shrink-abort")
		}
	}
	var caught any
	var settled bool
	func() {
		defer func() { caught = recover() }()
		hc.Run(func(any) {
			tall.Set(false)
			ctrl.ScrollBy(hc.win.pipeline.tree.baseCx(), Point{Y: 10}, ScrollOptions{
				OnSettled: func(_ *Cx, ok bool) { settled = ok },
			})
		})
	}()
	if caught == nil || !tripped {
		t.Fatalf("expected shrink abort panic, caught=%v tripped=%v", caught, tripped)
	}
	info := ctrl.Info()
	if ctrl.Offset().Y < info.Min.Y || ctrl.Offset().Y > info.Max.Y || ctrl.Offset().Y != 60 {
		t.Fatalf("rolled-back offset %+v out of [%+v, %+v], want Y=60", ctrl.Offset(), info.Min, info.Max)
	}
	hc.Settle()
	if !settled || ctrl.Offset().Y != 60 {
		t.Fatalf("after settle: settled=%v Y=%v, want true/60", settled, ctrl.Offset().Y)
	}
	assertNoVerifyErr(t, hc)

	// B. Direct single-axis collapse (!canScrollX, !canScrollY), shrunk max, and non-scrollable abort.
	for _, tc := range []struct {
		name   string
		mutate func(n *RenderNode)
		want   Point
	}{
		{
			name: "clamp-max-and-drop-x",
			mutate: func(n *RenderNode) {
				sc := n.scrollCold()
				sc.max = Point{X: 0, Y: 60}
				sc.canScrollX = false
			},
			want: Point{X: 0, Y: 60},
		},
		{
			name: "drop-y",
			mutate: func(n *RenderNode) {
				sc := n.scrollCold()
				sc.max = Point{X: 50, Y: 0}
				sc.canScrollY = false
			},
			want: Point{X: 50, Y: 0},
		},
		{
			name: "non-scrollable",
			mutate: func(n *RenderNode) {
				n.flags &^= flagScrollable
				n.scrollCold().offset = Point{}
			},
			want: Point{X: 0, Y: 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := NewScrollController()
			h := newHeadlessCore(corebridge.HeadlessConfig{
				Root: ScrollView(ScrollViewSpec{
					Axis:       ScrollAxisBoth,
					Controller: c,
					Child:      Div().ID("r5-axis-inner").Style(NewStyle().Width(300).Height(300).Build()),
				}).Style(NewStyle().Width(100).Height(100).Build()),
				Width: 160, Height: 160, Scale: 1, ManualClock: true,
			})
			t.Cleanup(h.Close)
			h.Run(func(any) {
				c.ScrollTo(h.win.pipeline.tree.baseCx(), Point{X: 100, Y: 100}, ScrollOptions{})
			})
			h.Settle()
			svNode := h.win.pipeline.tree.arena.resolve(c.NodeID())
			once := false
			h.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
				if !once && n.cold != nil && n.cold.explicitID == "r5-axis-inner" {
					once = true
					tc.mutate(svNode)
					panic("r5-axis-abort")
				}
			}
			var pan any
			func() {
				defer func() { pan = recover() }()
				h.Run(func(any) {
					c.ScrollBy(h.win.pipeline.tree.baseCx(), Point{X: 10, Y: 10}, ScrollOptions{})
				})
			}()
			if pan == nil || !once {
				t.Fatalf("%s: expected abort panic", tc.name)
			}
			if got := svNode.scrollCold().offset; got != tc.want {
				t.Fatalf("%s: restored offset = %+v, want %+v", tc.name, got, tc.want)
			}
		})
	}
}

func TestScrollRollbackUndoOverflowExt(t *testing.T) {
	t.Parallel()
	// R5 P2-1: 6 scroll containers exceed inline [4] undo buffers (offsetsExt + slotsExt).
	const count = 6
	var ctrls [count]*ScrollController
	var items []Element
	for i := range count {
		ctrls[i] = NewScrollController()
		id := fmt.Sprintf("r5-undo-%d", i)
		items = append(items, ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrls[i],
			Child:      Div().ID(id).Style(NewStyle().Width(40).Height(200).Build()),
		}).Style(NewStyle().Width(40).Height(30).Build()))
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(items...), Width: 120, Height: 240, Scale: 1, ManualClock: true,
	})
	t.Cleanup(hc.Close)

	hc.Run(func(any) {
		cx := hc.win.pipeline.tree.baseCx()
		for i := range count {
			ctrls[i].ScrollToY(cx, 50, ScrollOptions{})
		}
	})
	hc.Settle()

	tripped := false
	hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if !tripped && n.cold != nil && n.cold.explicitID == "r5-undo-5" {
			tripped = true
			panic("r5-undo-ext-abort")
		}
	}
	var settled [count][]bool
	var caught any
	func() {
		defer func() { caught = recover() }()
		hc.Run(func(any) {
			cx := hc.win.pipeline.tree.baseCx()
			for i := range count {
				idx := i
				ctrls[i].ScrollBy(cx, Point{Y: 25}, ScrollOptions{
					OnSettled: func(_ *Cx, ok bool) { settled[idx] = append(settled[idx], ok) },
				})
			}
		})
	}()
	if caught == nil || !tripped {
		t.Fatalf("expected undo overflow abort panic, caught=%v tripped=%v", caught, tripped)
	}
	for i := range count {
		if ctrls[i].Offset().Y != 50 {
			t.Fatalf("ctrl[%d] offset.Y = %v after rollback, want 50", i, ctrls[i].Offset().Y)
		}
		if hc.win.scroll.pendingSettlements[i].outcome != settlementPending {
			t.Fatalf("slot[%d] outcome = %d after rollback, want pending", i, hc.win.scroll.pendingSettlements[i].outcome)
		}
	}
	hc.Settle()
	for i := range count {
		if ctrls[i].Offset().Y != 75 {
			t.Fatalf("ctrl[%d] offset.Y = %v after replay, want 75", i, ctrls[i].Offset().Y)
		}
		if !slices.Equal(settled[i], []bool{true}) {
			t.Fatalf("settled[%d] = %v, want [true]", i, settled[i])
		}
	}
}
