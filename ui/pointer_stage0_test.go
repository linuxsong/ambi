package ui

import (
	"fmt"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestStage0PointerBubblingAndEnterLeave(t *testing.T) {
	var trace []string
	var consumeMove bool
	var consumeDown bool
	var clicks int

	v := newView(func(cx *Cx) Element {
		record := func(name string, phase PointerPhase) {
			trace = append(trace, fmt.Sprintf("%s:%d", name, phase))
		}
		return Div().ID("root").SizeFull().Column().Padding(10).Child(
			Div().ID("outer").Size(200).Padding(20).
				OnPointerEnter(func(cx *Cx, e PointerEvent) { record("outer", e.Phase) }).
				OnPointerLeave(func(cx *Cx, e PointerEvent) { record("outer", e.Phase) }).
				OnPointerMove(func(cx *Cx, e PointerEvent) bool { record("outer", e.Phase); return false }).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool { record("outer", e.Phase); return false }).
				OnPointerUp(func(cx *Cx, e PointerEvent) bool { record("outer", e.Phase); return false }).
				Child(
					Div().ID("mid").Size(140).Padding(20).
						OnPointerEnter(func(cx *Cx, e PointerEvent) { record("mid", e.Phase) }).
						OnPointerLeave(func(cx *Cx, e PointerEvent) { record("mid", e.Phase) }).
						OnPointerMove(func(cx *Cx, e PointerEvent) bool { record("mid", e.Phase); return consumeMove }).
						OnPointerDown(func(cx *Cx, e PointerEvent) bool { record("mid", e.Phase); return consumeDown }).
						OnPointerUp(func(cx *Cx, e PointerEvent) bool { record("mid", e.Phase); return false }).
						Child(
							Div().ID("inner").Size(80).
								OnPointerEnter(func(cx *Cx, e PointerEvent) { record("inner", e.Phase) }).
								OnPointerLeave(func(cx *Cx, e PointerEvent) { record("inner", e.Phase) }).
								OnPointerMove(func(cx *Cx, e PointerEvent) bool { record("inner", e.Phase); return false }).
								OnPointerDown(func(cx *Cx, e PointerEvent) bool { record("inner", e.Phase); return false }).
								OnPointerUp(func(cx *Cx, e PointerEvent) bool { record("inner", e.Phase); return false }).
								OnClick(func(*Cx) { clicks++ }),
						),
				),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, verifyIncremental: true})
	defer h.Close()

	// Hover enters outermost-first; move returns false without triggering a render.
	r0 := h.Renders()
	trace = nil
	h.HoverAt(70, 70) // inside inner (10+20+20+.. = 50..130)
	wantEnterMove := []string{
		fmt.Sprintf("outer:%d", PointerEnter),
		fmt.Sprintf("mid:%d", PointerEnter),
		fmt.Sprintf("inner:%d", PointerEnter),
		fmt.Sprintf("inner:%d", PointerMove),
		fmt.Sprintf("mid:%d", PointerMove),
		fmt.Sprintf("outer:%d", PointerMove),
	}
	if !slices.Equal(trace, wantEnterMove) {
		t.Fatalf("enter+move trace = %v, want %v", trace, wantEnterMove)
	}
	if got := h.Renders() - r0; got != 1 { // Enter/Leave handlers invalidate owning view once
		t.Fatalf("enter renders = %d, want 1", got)
	}

	// Second move returning false triggers zero extra renders.
	r1 := h.Renders()
	trace = nil
	h.HoverAt(72, 72)
	wantMove := []string{
		fmt.Sprintf("inner:%d", PointerMove),
		fmt.Sprintf("mid:%d", PointerMove),
		fmt.Sprintf("outer:%d", PointerMove),
	}
	if !slices.Equal(trace, wantMove) {
		t.Fatalf("unconsumed move = %v, want %v", trace, wantMove)
	}
	if got := h.Renders(); got != r1 {
		t.Fatalf("unconsumed move triggered %d renders, want 0", got-r1)
	}

	// Consuming OnPointerMove in mid stops outer and triggers one render.
	consumeMove = true
	trace = nil
	h.HoverAt(74, 74)
	wantConsumedMove := []string{
		fmt.Sprintf("inner:%d", PointerMove),
		fmt.Sprintf("mid:%d", PointerMove),
	}
	if !slices.Equal(trace, wantConsumedMove) {
		t.Fatalf("consumed move = %v, want %v", trace, wantConsumedMove)
	}
	if got := h.Renders(); got != r1+1 {
		t.Fatalf("consumed move renders = %d, want %d", got, r1+1)
	}

	// Consuming OnPointerDown in mid stops outer and suppresses OnClick on inner.
	consumeDown = true
	trace = nil
	h.ClickAt(74, 74)
	if clicks != 0 {
		t.Fatalf("consumed down still triggered OnClick (%d)", clicks)
	}
	if slices.Contains(trace, fmt.Sprintf("outer:%d", PointerDown)) {
		t.Fatalf("consumed down leaked to outer: %v", trace)
	}

	// Leaving window fires OnPointerLeave innermost-first.
	trace = nil
	h.LeaveWindow()
	wantLeave := []string{
		fmt.Sprintf("inner:%d", PointerLeave),
		fmt.Sprintf("mid:%d", PointerLeave),
		fmt.Sprintf("outer:%d", PointerLeave),
	}
	if !slices.Equal(trace, wantLeave) {
		t.Fatalf("leave trace = %v, want %v", trace, wantLeave)
	}
	noErrors(t, h)
}

func TestStage0ExplicitCaptureInvariants(t *testing.T) {
	var (
		innerCaptured     bool
		outerCaptured     bool
		repeatCaptured    bool
		idleCapture       bool
		wrongIDCapture    bool
		releaseOnNextMove bool
		moveLog           []string
		capBoundaryLog    []string
		cancelLog         []string
		unmountCaptured   bool
		showCaptured      = true
		showModal         bool
	)

	v := newView(func(cx *Cx) Element {
		col := Div().ID("root").SizeFull().Row().Gap(10).Child(
			Div().ID("outer").Size(180).Padding(10).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool {
					outerCaptured = cx.CapturePointer("root/outer", e.PointerID)
					return false
				}).
				OnPointerMove(func(cx *Cx, e PointerEvent) bool {
					moveLog = append(moveLog, "outer")
					return false
				}),
			Div().ID("sibling").Size(100).
				OnPointerMove(func(cx *Cx, e PointerEvent) bool {
					moveLog = append(moveLog, "sibling")
					return false
				}),
		)
		if showCaptured {
			inner := Div().ID("cap").Size(80).
				OnPointerEnter(func(_ *Cx, e PointerEvent) {
					capBoundaryLog = append(capBoundaryLog, fmt.Sprintf("enter:%d", e.Phase))
				}).
				OnPointerLeave(func(_ *Cx, e PointerEvent) {
					capBoundaryLog = append(capBoundaryLog, fmt.Sprintf("leave:%d", e.Phase))
				}).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool {
					innerCaptured = cx.CapturePointer("root/outer/cap", e.PointerID)
					repeatCaptured = cx.CapturePointer("root/outer/cap", e.PointerID)
					wrongIDCapture = cx.CapturePointer("root/outer/cap", e.PointerID+99)
					return false
				}).
				OnPointerMove(func(cx *Cx, e PointerEvent) bool {
					idleCapture = cx.CapturePointer("root/outer", e.PointerID) // wrong owner while active
					moveLog = append(moveLog, fmt.Sprintf("cap:%g,%g", e.LocalX, e.LocalY))
					if releaseOnNextMove {
						releaseOnNextMove = false
						cx.ReleasePointerCapture("root/outer/cap", e.PointerID)
					}
					return true
				}).
				OnPointerCancel(func(cx *Cx, e PointerEvent) bool {
					cancelLog = append(cancelLog, "cap")
					return true // consumes cancel; must NOT block internal capture cleanup
				})
			// Put inside outer.
			col = Div().ID("root").SizeFull().Row().Gap(10).Child(
				Div().ID("outer").Size(180).Padding(10).
					OnPointerDown(func(cx *Cx, e PointerEvent) bool {
						outerCaptured = cx.CapturePointer("root/outer", e.PointerID)
						return false
					}).
					OnPointerMove(func(cx *Cx, e PointerEvent) bool {
						moveLog = append(moveLog, "outer")
						return false
					}).
					Child(inner),
				Div().ID("sibling").Size(100).
					OnPointerMove(func(cx *Cx, e PointerEvent) bool {
						moveLog = append(moveLog, "sibling")
						return false
					}),
			)
		}
		if showModal {
			col.Child(Dialog("dlg").Title("Block").Message("Stop"))
		}
		_ = unmountCaptured
		return col
	})

	h := NewHeadless(v, HeadlessOptions{Width: 340, Height: 240, verifyIncremental: true})
	defer h.Close()

	// Capture outside active handler fails.
	h.do(func() {
		idleCapture = h.w.capturePointer("root/outer/cap", 0)
	})
	if idleCapture {
		t.Fatal("capturePointer succeeded outside handler")
	}

	b, err := h.bounds("root/outer/cap")
	if err != nil {
		t.Fatal(err)
	}
	h.PressAt(b.X+15, b.Y+15)
	if !innerCaptured || !repeatCaptured || outerCaptured || wrongIDCapture {
		t.Fatalf("capture flags inner=%v repeat=%v outer=%v wrongID=%v", innerCaptured, repeatCaptured, outerCaptured, wrongIDCapture)
	}

	// Move directly over sibling; explicit capture routes exclusively to cap.
	// Nested node capturing and releasing must not emit spurious Leave->Enter on self/ancestors.
	sb, err := h.bounds("root/sibling")
	if err != nil {
		t.Fatal(err)
	}
	moveLog = nil
	capBoundaryLog = nil
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: sb.X + 20, Y: sb.Y + 20, Buttons: PointerButtonsPrimary})
	if idleCapture {
		t.Fatal("another node stole capture or wrong ID capture succeeded")
	}
	if len(moveLog) != 1 || !hasPrefix(moveLog[0], "cap:") {
		t.Fatalf("exclusive capture moveLog = %v, want only cap", moveLog)
	}
	if len(capBoundaryLog) != 0 {
		t.Fatalf("nested capture emitted spurious enter/leave on self: %v", capBoundaryLog)
	}

	// Release via public Cx.ReleasePointerCapture during OnPointerMove, then verify sibling receives move while cap no longer does.
	releaseOnNextMove = true
	moveLog = nil
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: sb.X + 22, Y: sb.Y + 22, Buttons: PointerButtonsPrimary})
	if len(moveLog) != 1 || !hasPrefix(moveLog[0], "cap:") {
		t.Fatalf("release move step moveLog = %v, want cap once", moveLog)
	}
	moveLog = nil
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: sb.X + 25, Y: sb.Y + 25, Buttons: PointerButtonsPrimary})
	if !slices.Contains(moveLog, "sibling") || slices.ContainsFunc(moveLog, func(s string) bool { return hasPrefix(s, "cap:") }) {
		t.Fatalf("after release moveLog = %v, want only sibling without cap:*", moveLog)
	}
	h.ReleaseAt(sb.X+25, sb.Y+25)

	// Re-capture then open a modal Dialog: must cancel and clean up capture even if OnPointerCancel returns true.
	cancelLog = nil
	h.PressAt(b.X+15, b.Y+15)
	update(h, v, func() { showModal = true })
	if !slices.Equal(cancelLog, []string{"cap"}) {
		t.Fatalf("modal open cancelLog = %v, want [cap]", cancelLog)
	}
	h.do(func() {
		if h.w.hasAnyCapture() {
			t.Fatalf("internal capture remained after consumed OnPointerCancel")
		}
	})
	update(h, v, func() { showModal = false })

	// Unmounting captured node must deliver OnPointerCancel and clear capture.
	cancelLog = nil
	h.PressAt(b.X+15, b.Y+15)
	update(h, v, func() { showCaptured = false })
	if !slices.Equal(cancelLog, []string{"cap"}) {
		t.Fatalf("unmount cancelLog = %v, want [cap]", cancelLog)
	}
	h.do(func() {
		if h.w.hasAnyCapture() {
			t.Fatalf("capture leaked after element unmount")
		}
	})
	noErrors(t, h)
}

func TestStage0TouchBatchAndMultiContact(t *testing.T) {
	type evRec struct {
		target  string
		phase   PointerPhase
		id      int
		primary bool
		btns    PointerButtons
	}
	var events []evRec
	var hovered []string

	record := func(target string) func(*Cx, PointerEvent) {
		return func(_ *Cx, e PointerEvent) {
			events = append(events, evRec{target, e.Phase, e.PointerID, e.Primary, e.Buttons})
		}
	}
	recordRet := func(target string) func(*Cx, PointerEvent) bool {
		return func(_ *Cx, e PointerEvent) bool {
			events = append(events, evRec{target, e.Phase, e.PointerID, e.Primary, e.Buttons})
			return false
		}
	}

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Row().Gap(10).Padding(10).Child(
			Div().ID("left").Size(120).
				HoverStyle(func(s *Style) { s.Border(2, RGB(0xff0000)) }).
				OnPointerEnter(record("left")).
				OnPointerLeave(record("left")).
				OnPointerDown(recordRet("left")).
				OnPointerMove(recordRet("left")).
				OnPointerUp(recordRet("left")).
				OnPointerCancel(recordRet("left")),
			Div().ID("right").Size(120).
				OnPointerEnter(record("right")).
				OnPointerLeave(record("right")).
				OnPointerDown(recordRet("right")).
				OnPointerMove(recordRet("right")).
				OnPointerUp(recordRet("right")).
				OnPointerCancel(recordRet("right")),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
	defer h.Close()

	lb, _ := h.bounds("root/left")
	rb, _ := h.bounds("root/right")

	// First touch becomes primary; second touch does not.
	h.TouchDown(1, lb.X+20, lb.Y+20)
	h.TouchDown(2, rb.X+20, rb.Y+20)

	// Touch must NOT populate hoverChain or hovered state.
	h.do(func() { hovered = slices.Clone(h.w.hoverChain) })
	if len(hovered) != 0 {
		t.Fatalf("touch polluted hoverChain: %v", hovered)
	}

	// Finger 1 moves outside "left"; implicit touch capture continues routing to "left".
	events = nil
	h.TouchMove(1, 280, 180)
	if len(events) != 1 || events[0] != (evRec{"left", PointerMove, 1, true, PointerButtonsPrimary}) {
		t.Fatalf("finger 1 out-of-bounds move = %+v", events)
	}

	// Lift finger 1 (Primary); finger 2 stays Primary==false, and newly pressed finger 3 is also Primary==false.
	events = nil
	h.TouchUp(1, 280, 180)
	wantLift1 := []evRec{
		{"left", PointerUp, 1, true, 0},
		{"left", PointerLeave, 1, true, 0},
	}
	if !slices.Equal(events, wantLift1) {
		t.Fatalf("finger 1 lift = %+v, want %+v", events, wantLift1)
	}

	events = nil
	h.TouchMove(2, rb.X+40, rb.Y+40)
	if len(events) != 1 || events[0].primary || events[0].id != 2 {
		t.Fatalf("finger 2 promoted or wrong id: %+v", events)
	}

	events = nil
	h.TouchDown(3, lb.X+30, lb.Y+30)
	if len(events) < 2 || events[0].primary || events[1].primary || events[0].id != 3 {
		t.Fatalf("finger 3 in active batch must not become primary: %+v", events)
	}

	// Drain all remaining touches so batch resets.
	h.TouchUp(2, rb.X+40, rb.Y+40)
	h.TouchCancel(3)

	// Touch batch must be reset; new finger 4 becomes Primary == true.
	events = nil
	h.TouchDown(4, lb.X+15, lb.Y+15)
	if len(events) < 2 || !events[0].primary || !events[1].primary || events[0].id != 4 {
		t.Fatalf("finger 4 after batch reset should be primary: %+v", events)
	}
	h.TouchUp(4, lb.X+15, lb.Y+15)
	noErrors(t, h)
}

func TestStage0ChordedButtonsAndCaptureRetention(t *testing.T) {
	type evRec struct {
		phase PointerPhase
		btn   PointerButton
		btns  PointerButtons
	}
	var got []evRec
	var clicks int
	var hasCap bool

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Child(
			Div().ID("pad").Size(150).
				OnClick(func(*Cx) { clicks++ }).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool {
					if e.Button == PointerButtonPrimary {
						cx.CapturePointer("root/pad", e.PointerID)
					}
					got = append(got, evRec{e.Phase, e.Button, e.Buttons})
					return false
				}).
				OnPointerMove(func(cx *Cx, e PointerEvent) bool {
					got = append(got, evRec{e.Phase, e.Button, e.Buttons})
					return false
				}).
				OnPointerUp(func(cx *Cx, e PointerEvent) bool {
					got = append(got, evRec{e.Phase, e.Button, e.Buttons})
					return false
				}).
				OnPointerCancel(func(cx *Cx, e PointerEvent) bool {
					got = append(got, evRec{e.Phase, e.Button, e.Buttons})
					return false
				}),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: true})
	defer h.Close()

	// Primary down + capture, then chord Secondary + Back down & up while capture persists.
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: 30, Y: 30, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: 30, Y: 30, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: 40, Y: 40, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: 40, Y: 40, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary})
	h.do(func() { hasCap = h.w.activeExplicitCapture(0) == "root/pad" })
	if !hasCap {
		t.Fatal("chorded secondary button up prematurely released primary capture")
	}

	// Releasing primary drops capture.
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: 40, Y: 40, Button: PointerButtonPrimary, Buttons: 0})
	h.do(func() { hasCap = h.w.activeExplicitCapture(0) != "" })
	if hasCap {
		t.Fatal("primary up did not release capture")
	}

	wantChord := []evRec{
		{PointerDown, PointerButtonPrimary, PointerButtonsPrimary},
		{PointerDown, PointerButtonSecondary, PointerButtonsPrimary | PointerButtonsSecondary},
		{PointerMove, PointerButtonNone, PointerButtonsPrimary | PointerButtonsSecondary},
		{PointerUp, PointerButtonSecondary, PointerButtonsPrimary},
		{PointerUp, PointerButtonPrimary, 0},
	}
	if !slices.Equal(got, wantChord) {
		t.Fatalf("chord sequence = %+v, want %+v", got, wantChord)
	}

	// Hold multiple buttons and cancel -> emits ONE merged PointerCancel(None, 0) and zero clicks.
	clicks = 0
	got = nil
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: 30, Y: 30, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: 30, Y: 30, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
	h.SendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse})
	wantMergedCancel := []evRec{
		{PointerDown, PointerButtonPrimary, PointerButtonsPrimary},
		{PointerDown, PointerButtonSecondary, PointerButtonsPrimary | PointerButtonsSecondary},
		{PointerCancel, PointerButtonNone, 0},
	}
	if !slices.Equal(got, wantMergedCancel) || clicks != 0 {
		t.Fatalf("merged cancel = %+v clicks=%d, want %+v clicks=0", got, clicks, wantMergedCancel)
	}
	noErrors(t, h)
}

func TestStage0DragSymmetryAndBuiltInControlsCancel(t *testing.T) {
	// 1. Custom OnDrag 1:1 symmetry: DragStart<->DragEnd vs DragStart<->DragCancel, plus same-ID replacement without Start.
	var dragPhases []DragPhase
	var withDragHandler = true
	dv := newView(func(cx *Cx) Element {
		box := Div().ID("box").Size(120)
		if withDragHandler {
			box.OnDrag(func(_ *Cx, e DragEvent) {
				dragPhases = append(dragPhases, e.Phase)
			})
		} else {
			box.OnClick(func(*Cx) {})
		}
		return Div().ID("root").SizeFull().Child(box)
	})
	dh := NewHeadless(dv, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer dh.Close()

	dh.Drag(20, 20, 60, 60)
	if len(dragPhases) < 2 || dragPhases[0] != DragStart || dragPhases[len(dragPhases)-1] != DragEnd || slices.Contains(dragPhases, DragCancel) {
		t.Fatalf("normal drag phases = %v, want Start..End", dragPhases)
	}

	dragPhases = nil
	dh.PressAt(20, 20)
	dh.MoveAt(50, 50)
	dh.SendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse})
	if len(dragPhases) < 2 || dragPhases[0] != DragStart || dragPhases[len(dragPhases)-1] != DragCancel || slices.Contains(dragPhases, DragEnd) {
		t.Fatalf("cancelled drag phases = %v, want Start..Cancel", dragPhases)
	}

	// Never started drag: switching handler on same ID must NOT emit stray DragEnd or DragCancel.
	dragPhases = nil
	update(dh, dv, func() { withDragHandler = false })
	dh.PressAt(20, 20)
	update(dh, dv, func() { withDragHandler = true })
	dh.SendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse})
	if len(dragPhases) != 0 {
		t.Fatalf("stray drag phases without DragStart: %v", dragPhases)
	}
	noErrors(t, dh)

	// 2. Built-in Slider, RangeSlider, Split, Table, and ColorPicker cancel semantics.
	var (
		sliderVal   float32 = 20
		sliderEnds  int
		rangeLow    float32 = 20
		rangeHigh   float32 = 80
		rangeEnds   int
		splitEnds   int
		colResizes  int
		pickerColor = RGB(0x4080c0)
		pickerEnds  int
	)
	type rowItem struct{ a, b string }
	rows := Slice([]rowItem{{"one", "two"}}, func(r rowItem) string { return r.a })

	cv := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(8).SizeFull().Child(
			Slider("sl", sliderVal, 0, 100).Width(180).
				OnChange(func(_ *Cx, val float32) { sliderVal = val }).
				OnChangeEnd(func(*Cx, float32) { sliderEnds++ }),
			RangeSlider("rsl", rangeLow, rangeHigh, 0, 100).Width(180).
				OnChange(func(_ *Cx, l, hi float32) { rangeLow, rangeHigh = l, hi }).
				OnChangeEnd(func(*Cx, float32, float32) { rangeEnds++ }),
			Split("sp",
				Pane("left", Div().SizeFull()).Size(120).MinSize(40).
					OnResizeEnd(func(*Cx, float32) { splitEnds++ }),
				Pane("right", Div().SizeFull()).MinSize(40),
			).Width(300).Height(40),
			Table("tbl", rows,
				TextCol("c1", "C1", func(r rowItem) string { return r.a }).Width(120),
				TextCol("c2", "C2", func(r rowItem) string { return r.b }),
			).Width(300).Height(80).OnColumnResize(func(*Cx, int, float32) { colResizes++ }),
			ColorPicker("cp", pickerColor).
				OnChange(func(_ *Cx, c Color) { pickerColor = c }).
				OnChangeEnd(func(*Cx, Color) { pickerEnds++ }),
		)
	})
	ch := NewHeadless(cv, HeadlessOptions{Width: 420, Height: 480, verifyIncremental: true})
	defer ch.Close()

	// Slider: live OnChange succeeds, cancel skips OnChangeEnd & keeps live value.
	sb, _ := ch.bounds("root/sl")
	ch.TouchDown(1, sb.X+30, sb.Y+sb.Height/2)
	ch.TouchMove(1, sb.X+120, sb.Y+sb.Height/2)
	liveSlider := sliderVal
	ch.TouchCancel(1)
	if sliderEnds != 0 || liveSlider == 20 || sliderVal != liveSlider {
		t.Fatalf("slider cancel: ends=%d live=%v cur=%v", sliderEnds, liveSlider, sliderVal)
	}

	// RangeSlider: live OnChange succeeds, cancel skips OnChangeEnd.
	rb, _ := ch.bounds("root/rsl/end")
	ch.TouchDown(2, rb.X+rb.Width/2, rb.Y+rb.Height/2)
	ch.TouchMove(2, rb.X-30, rb.Y+rb.Height/2)
	liveHigh := rangeHigh
	ch.TouchCancel(2)
	if rangeEnds != 0 || rangeHigh != liveHigh || liveHigh >= 80 {
		t.Fatalf("range slider cancel: ends=%d high=%v", rangeEnds, rangeHigh)
	}

	// Split: verify bounds lookup, real live drag resize, then cancel triggers DragCancel without OnResizeEnd.
	spb, err := ch.bounds("root/sp/left-divider")
	if err != nil {
		t.Fatal(err)
	}
	leftBefore, err := ch.bounds("root/sp/left")
	if err != nil {
		t.Fatal(err)
	}
	ch.TouchDown(3, spb.X+spb.Width/2, spb.Y+spb.Height/2)
	ch.TouchMove(3, spb.X+spb.Width/2+30, spb.Y+spb.Height/2)
	leftDuring, err := ch.bounds("root/sp/left")
	if err != nil {
		t.Fatal(err)
	}
	if leftDuring.Width <= leftBefore.Width+20 {
		t.Fatalf("split divider touch drag did not resize left pane before cancel: %v -> %v", leftBefore.Width, leftDuring.Width)
	}
	ch.TouchCancel(3)
	if splitEnds != 0 {
		t.Fatalf("split OnResizeEnd ran on cancel (%d)", splitEnds)
	}

	// Table column resize: drag then cancel leaves runtime clean.
	trb, err := ch.bounds("root/tbl/header/c1/resize")
	if err != nil {
		t.Fatal(err)
	}
	ch.PressAt(trb.X+trb.Width/2, trb.Y+trb.Height/2)
	ch.MoveAt(trb.X+24, trb.Y+trb.Height/2)
	if colResizes == 0 {
		t.Fatal("table column resize never moved before cancel")
	}
	ch.SendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse})

	// ColorPicker SV area: drag then cancel skips OnChangeEnd & clears capture.
	ab, err := ch.bounds("root/cp/area")
	if err != nil {
		t.Fatal(err)
	}
	ch.TouchDown(4, ab.X+10, ab.Y+10)
	ch.TouchMove(4, ab.X+60, ab.Y+40)
	ch.TouchCancel(4)
	if pickerEnds != 0 {
		t.Fatalf("color picker OnChangeEnd ran on cancel (%d)", pickerEnds)
	}
	ch.do(func() {
		if ch.w.hasAnyCapture() {
			t.Fatalf("stale capture remained after built-in control cancels")
		}
	})
	noErrors(t, ch)
}

func TestStage0CrossModuleInvariants(t *testing.T) {
	// Synchronous dismiss/blur opening a modal during pointerDown blocks capture, DragStart, and Host forwarding;
	// deferred OnBlur opening an in-window modal at commit emits symmetrical DragCancel and zero clicks.
	t.Run("ModalInterruptBlocksCaptureDragAndHost", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		var modal *Window
		var dragStarts, clicks int
		h := NewHeadless(newView(func(cx *Cx) Element {
			root := Div().ID("root").Row().Gap(8).SizeFull().Child(
				Div().ID("b").Focusable().Size(80).
					OnDrag(func(*Cx, DragEvent) { dragStarts++ }).
					OnClick(func(*Cx) { clicks++ }),
				WebView("wv").Size(80),
			)
			if modal == nil {
				root.Child(Anchored(Div().Size(30)).Position(260, 20).OnDismiss(func(cx *Cx) {
					modal = cx.App().OpenWindow(WindowOptions{Parent: cx.Window(), Modal: WindowModalityWindow}, emptyView())
				}))
			}
			return root
		}), HeadlessOptions{Width: 320, Height: 160, compositedHost: cw})
		defer h.Close()

		// Pressing b dismisses Anchored synchronously, blocking b's press capture and drag.
		bb, _ := h.bounds("root/b")
		h.PressAt(bb.X+10, bb.Y+10)
		h.MoveAt(bb.X+40, bb.Y+10)
		if modal == nil || !h.Blocked() {
			t.Fatal("dismiss did not open modal")
		}
		h.do(func() {
			if cap := h.w.activeCaptureID(); cap != "" || h.w.activeHostCaptureID() != "" {
				t.Fatalf("capture leaked after sync modal: cap=%q host=%q", cap, h.w.activeHostCaptureID())
			}
			modal.Close()
		})
		h.ReleaseAt(bb.X+40, bb.Y+10)
		if dragStarts != 0 || clicks != 0 || len(cw.pointers) != 0 {
			t.Fatalf("sync modal failed to block gesture: drags=%d clicks=%d hostPtrs=%d", dragStarts, clicks, len(cw.pointers))
		}
		noErrors(t, h)
	})

	t.Run("DeferredBlurModalCancelsActiveDragAndClicks", func(t *testing.T) {
		var showModal bool
		var dragPhases []DragPhase
		var clicks int
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Row().Gap(8).SizeFull().Child(
				withTextBlur(TextField("a", ""), func(cx *Cx) bool {
					showModal = true
					cx.Notify()
					return false
				}),
				Div().ID("b").Focusable().Size(80).
					OnDrag(func(_ *Cx, e DragEvent) { dragPhases = append(dragPhases, e.Phase) }).
					OnClick(func(*Cx) { clicks++ }),
			)
			if showModal {
				root.Child(Dialog("dlg").Title("Modal").Message("Blocked"))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 160})
		defer h.Close()

		h.Focus("root/a")
		bb, _ := h.bounds("root/b")
		h.PressAt(bb.X+10, bb.Y+10)
		h.MoveAt(bb.X+40, bb.Y+10)
		h.ReleaseAt(bb.X+40, bb.Y+10)
		if clicks != 0 || len(dragPhases) < 2 || dragPhases[0] != DragStart || dragPhases[len(dragPhases)-1] != DragCancel || slices.Contains(dragPhases, DragEnd) {
			t.Fatalf("deferred blur modal mismatch: clicks=%d phases=%v", clicks, dragPhases)
		}
		noErrors(t, h)
	})

	// Draining boundary freezes old geometry/phase and preserves local theme for live occluded scopes
	// while falling back safely to root theme (never leaking a replacement scope) on unmount/replacement.
	t.Run("BoundaryFreezeAndSameIDReplacement", func(t *testing.T) {
		var (
			phase        = 0 // 0=capSlot(capTheme), 1=dragSlot(dragTheme), 2=empty, 3=replaced(same ID, thirdTheme)
			showModal    = false
			customAccent = RGB(0x123456)
			dragAccent   = RGB(0x654321)
			thirdAccent  = RGB(0xabcdef)
			capThemes    []Color
			capWidths    []float32
			dragThemes   []Color
			dragWidths   []float32
			dragEvents   []DragPhase
			newClicks    int
		)
		rootTheme := LightTheme()
		capTheme := LightTheme()
		capTheme.Accent = customAccent
		dragTheme := DarkTheme()
		dragTheme.Accent = dragAccent
		thirdTheme := DarkTheme()
		thirdTheme.Accent = thirdAccent

		var slotView *viewFunc
		slotView = newView(func(cx *Cx) Element {
			return WithTheme(capTheme, func(*Cx) Element {
				return Div().ID("slot").Size(120).
					OnPointerDown(func(cx *Cx, e PointerEvent) bool {
						cx.CapturePointer("root/slot", e.PointerID)
						return false
					}).
					OnPointerCancel(func(cx *Cx, e PointerEvent) bool {
						capThemes = append(capThemes, cx.Theme().Accent)
						capWidths = append(capWidths, e.Width)
						return false
					})
			})
		})

		var v *viewFunc
		v = newView(func(cx *Cx) Element {
			root := Div().ID("root").SizeFull()
			switch phase {
			case 0:
				root.Child(Embed(slotView))
			case 1:
				root.Child(WithTheme(dragTheme, func(*Cx) Element {
					return Div().ID("slot").Size(140).
						OnDrag(func(cx *Cx, e DragEvent) {
							dragEvents = append(dragEvents, e.Phase)
							if e.Phase == DragCancel {
								dragThemes = append(dragThemes, cx.Theme().Accent)
								dragWidths = append(dragWidths, e.Width)
							}
						})
				}))
			case 3:
				root.Child(WithTheme(thirdTheme, func(*Cx) Element {
					return Div().ID("slot").Size(200).OnClick(func(*Cx) { newClicks++ })
				}))
			}
			if showModal {
				root.Child(Dialog("dlg").Title("Block").Message("Wait"))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true})
		defer h.Close()

		// Step A1: occluded live scope keeps local theme and frozen width 120 in postCommit PointerCancel.
		h.PressAt(20, 20)
		update(h, v, func() { showModal = true })
		if !slices.Equal(capThemes, []Color{customAccent}) || !slices.Equal(capWidths, []float32{120}) {
			t.Fatalf("occluded live cancel context mismatch: themes=%v widths=%v", capThemes, capWidths)
		}
		update(h, v, func() { showModal = false })
		h.ReleaseAt(20, 20)

		// Step A2: unmounting captured node uses frozen width 120 and safely falls back to root theme.
		capThemes, capWidths = nil, nil
		h.PressAt(20, 20)
		update(h, v, func() { phase = 2 })
		if !slices.Equal(capThemes, []Color{rootTheme.Accent}) || !slices.Equal(capWidths, []float32{120}) {
			t.Fatalf("unmounted capture cancel context mismatch: themes=%v widths=%v", capThemes, capWidths)
		}
		h.ReleaseAt(20, 20)

		// Step B: unmounting dragging node under dragTheme uses frozen width 140 and falls back to root theme cleanly.
		update(h, v, func() { phase = 1 })
		h.PressAt(20, 20)
		h.MoveAt(50, 20)
		update(h, v, func() { phase = 2 })
		if !slices.Equal(dragThemes, []Color{rootTheme.Accent}) || !slices.Equal(dragWidths, []float32{140}) {
			t.Fatalf("unmounted drag cancel context mismatch: themes=%v widths=%v", dragThemes, dragWidths)
		}
		if len(dragEvents) < 2 || dragEvents[len(dragEvents)-1] != DragCancel {
			t.Fatalf("unmount dragEvents = %v, want ending in DragCancel", dragEvents)
		}
		h.ReleaseAt(50, 20)

		// Step C: replace captured node in-place with same-ID node under thirdTheme -> cancel falls back to root (never leaks thirdTheme),
		// and session-scoped cleanup never clobbers a fresh active session on the replacement node.
		capThemes, capWidths = nil, nil
		update(h, v, func() { phase = 0 })
		h.TouchDown(1, 20, 20)
		var oldSess uint64
		h.do(func() {
			if ptr := h.w.findPointer(1); ptr != nil {
				oldSess = ptr.sessionID
			}
		})
		update(h, v, func() { phase = 3 })
		if !slices.Equal(capThemes, []Color{rootTheme.Accent}) || slices.Contains(capThemes, thirdAccent) {
			t.Fatalf("replace cancel theme = %v, want root %v without thirdTheme leak", capThemes, rootTheme.Accent)
		}
		h.TouchUp(1, 20, 20)
		h.TouchDown(2, 20, 20)
		h.do(func() {
			h.w.clearCaptureStateIfSession("root/slot", oldSess)
			st := h.w.states["root/slot"]
			if st == nil || !st.pressed || !h.w.hasCaptureOn("root/slot") {
				t.Fatalf("stale session cleanup clobbered live session press on same ID")
			}
		})
		h.TouchUp(2, 20, 20)
		if newClicks != 1 {
			t.Fatalf("new same-ID element click = %d, want 1", newClicks)
		}
		noErrors(t, h)
	})

	// Touch ActiveStyle toggles inside/outside without polluting hovered, Tooltip, or scrollbarHover.
	t.Run("TouchActiveExcludesHoverAndTogglesBounds", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").SizeFull().Padding(10).Column().Gap(10).Child(
				Div().ID("btn").Size(100).
					OnClick(func(*Cx) {}).
					Tooltip("Btn Tip").
					Background(RGB(0x111111)).
					HoverStyle(func(s *Style) { s.Background(RGB(0x222222)) }).
					ActiveStyle(func(s *Style) { s.Background(RGB(0x333333)) }),
				Div().ID("scroller").Size(120).OverflowYScroll().Child(Div().Height(400)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 280, verifyIncremental: true})
		defer h.Close()

		bb, _ := h.bounds("root/btn")
		checkVisual := func(wantActive bool, msg string) {
			t.Helper()
			var touchActive, hovered bool
			var hoverLen int
			var tip, sbh string
			h.do(func() {
				touchActive = h.w.touchActive("root/btn")
				if st := h.w.states["root/btn"]; st != nil {
					hovered = st.hovered
				}
				hoverLen = len(h.w.hoverChain)
				tip = h.w.tipCandidate
				sbh = h.w.scrollbarHover(h.w.presented).id
			})
			if touchActive != wantActive || hovered || hoverLen != 0 || tip != "" || sbh != "" {
				t.Fatalf("%s: touchActive=%v(want %v) hovered=%v hoverChain=%d tip=%q sbh=%q",
					msg, touchActive, wantActive, hovered, hoverLen, tip, sbh)
			}
		}

		h.TouchDown(1, bb.X+20, bb.Y+20)
		checkVisual(true, "on press inside")
		h.TouchMove(1, 230, 230)
		checkVisual(false, "dragged outside")
		h.TouchMove(1, bb.X+25, bb.Y+25)
		checkVisual(true, "dragged back inside")
		h.TouchUp(1, bb.X+25, bb.Y+25)
		checkVisual(false, "released")
		noErrors(t, h)
	})
}

func TestStage0MultiTouchControlsIsolation(t *testing.T) {
	var v1, v2 float32 = 20, 80
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(16).Padding(16).SizeFull().Child(
			Slider("s1", v1, 0, 100).Width(200).OnChange(func(_ *Cx, val float32) { v1 = val }),
			Slider("s2", v2, 0, 100).Width(200).OnChange(func(_ *Cx, val float32) { v2 = val }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
	defer h.Close()

	b1, _ := h.bounds("root/s1")
	b2, _ := h.bounds("root/s2")

	// Two fingers drag two separate sliders concurrently.
	h.TouchDown(1, b1.X+b1.Width*0.2, b1.Y+b1.Height/2)
	h.TouchDown(2, b2.X+b2.Width*0.8, b2.Y+b2.Height/2)
	h.TouchMove(2, b2.X+b2.Width*0.2, b2.Y+b2.Height/2)
	h.TouchMove(1, b1.X+b1.Width*0.9, b1.Y+b1.Height/2)
	if v1 < 75 || v2 > 35 {
		t.Fatalf("independent concurrent sliders failed: v1=%v v2=%v", v1, v2)
	}
	h.TouchUp(2, b2.X+b2.Width*0.2, b2.Y+b2.Height/2)
	h.TouchUp(1, b1.X+b1.Width*0.9, b1.Y+b1.Height/2)

	// Second finger landing on s1 while finger 3 owns s1 cannot steal built-in slider drag.
	prev1 := v1
	h.TouchDown(3, b1.X+b1.Width*0.5, b1.Y+b1.Height/2)
	afterDown3 := v1
	h.TouchDown(4, b1.X+b1.Width*0.1, b1.Y+b1.Height/2)
	if v1 != afterDown3 {
		t.Fatalf("second touch stole slider s1 ownership: moved from %v to %v", afterDown3, v1)
	}
	h.TouchMove(4, b1.X+b1.Width*0.05, b1.Y+b1.Height/2)
	if v1 != afterDown3 {
		t.Fatalf("second touch move displaced locked slider s1: moved to %v (prev=%v)", v1, prev1)
	}
	h.TouchUp(4, b1.X+b1.Width*0.05, b1.Y+b1.Height/2)
	h.TouchUp(3, b1.X+b1.Width*0.5, b1.Y+b1.Height/2)
	noErrors(t, h)
}

func TestStage0PenSideButtonsHostAndWheelPinch(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	var penEvents []PointerEvent
	var sideButtons []PointerButton
	var wheelEvents []WheelEvent
	var siblingWheels int
	var listScrolled bool
	var dragType PointerType

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Column().Gap(8).Padding(8).
			OnWheel(func(_ *Cx, e WheelEvent) bool {
				wheelEvents = append(wheelEvents, e)
				return true
			}).
			Child(
				Div().ID("pad").Height(80).WidthFull().
					HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }).
					OnPointerDown(func(_ *Cx, e PointerEvent) bool {
						if e.Type == PointerPen {
							penEvents = append(penEvents, e)
						} else if e.Button == PointerButtonBack || e.Button == PointerButtonForward {
							sideButtons = append(sideButtons, e.Button)
						}
						return false
					}).
					OnPointerMove(func(_ *Cx, e PointerEvent) bool {
						if e.Type == PointerPen {
							penEvents = append(penEvents, e)
						}
						return false
					}).
					OnPointerUp(func(_ *Cx, e PointerEvent) bool {
						if e.Type == PointerPen {
							penEvents = append(penEvents, e)
						}
						return false
					}).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragStart {
							dragType = e.Type
						}
					}),
				Div().ID("list").Height(70).WidthFull().OverflowYScroll().Child(Div().Height(300)),
				Div().ID("otherWheel").Height(30).WidthFull().OnWheel(func(*Cx, WheelEvent) bool {
					siblingWheels++
					return true
				}),
				WebView("wv").Height(80).WidthFull(),
			)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 340, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// 1. Pen hover move (no buttons) triggers hover styling, then pen press + tilt/twist/eraser arrives faithfully.
	pb, _ := h.bounds("root/pad")
	h.PenMove(7, pb.X+20, pb.Y+20, 0)
	var penHovered bool
	h.do(func() {
		if st := h.w.states["root/pad"]; st != nil {
			penHovered = st.hovered
		}
	})
	if !penHovered {
		t.Fatal("pen hover move did not apply hover state")
	}

	h.SendPointer(PointerEvent{
		Phase: PointerDown, Type: PointerPen, PointerID: 7, Primary: true,
		X: pb.X + 20, Y: pb.Y + 20,
		Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
		Pressure: 0.75, TiltX: -12, TiltY: 18, Twist: 90,
		ContactWidth: 2, ContactHeight: 3, Eraser: true,
	})
	h.SendPointer(PointerEvent{
		Phase: PointerMove, Type: PointerPen, PointerID: 7, Primary: true,
		X: pb.X + 60, Y: pb.Y + 30,
		Buttons: PointerButtonsPrimary, Pressure: 0.85, TiltX: -10, TiltY: 16, Twist: 95,
		ContactWidth: 2, ContactHeight: 3, Eraser: true,
	})
	h.PenUp(7, pb.X+60, pb.Y+30)

	if dragType != PointerPen {
		t.Fatalf("drag Type = %d, want PointerPen", dragType)
	}
	lastDown := penEvents[1] // [0] hover move, [1] down
	if lastDown.Pressure != 0.75 || lastDown.TiltX != -12 || lastDown.TiltY != 18 || lastDown.Twist != 90 ||
		lastDown.ContactWidth != 2 || lastDown.ContactHeight != 3 || !lastDown.Eraser {
		t.Fatalf("stylus attributes lost or modified: %+v", lastDown)
	}

	// 2. Side mouse buttons (Back / Forward) deliver to UI and forward to WebView host.
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: pb.X + 10, Y: pb.Y + 10, Button: PointerButtonBack, Buttons: PointerButtonsBack})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: pb.X + 10, Y: pb.Y + 10, Button: PointerButtonBack})
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: pb.X + 10, Y: pb.Y + 10, Button: PointerButtonForward, Buttons: PointerButtonsForward})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: pb.X + 10, Y: pb.Y + 10, Button: PointerButtonForward})
	if !slices.Equal(sideButtons, []PointerButton{PointerButtonBack, PointerButtonForward}) {
		t.Fatalf("sideButtons = %v, want [Back Forward]", sideButtons)
	}

	wb, err := h.bounds("root/wv")
	if err != nil {
		t.Fatal(err)
	}
	cw.pointers = nil
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 10, Y: wb.Y + 10, Button: PointerButtonBack, Buttons: PointerButtonsBack})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: wb.X + 10, Y: wb.Y + 10, Button: PointerButtonBack})
	if len(cw.pointers) != 2 || cw.pointers[0].ev.Button != platform.PointerButtonBack || cw.pointers[1].ev.Phase != platform.PointerUp {
		t.Fatalf("WebView Back forwarding = %+v", cw.pointers)
	}

	// WebView touch release must drain touchEntered/downChain, clear w.pointers and touchBatch,
	// allowing subsequent touch contact to obtain Primary == true cleanly.
	cw.pointers = nil
	h.TouchDown(5, wb.X+15, wb.Y+15)
	h.TouchMove(5, wb.X+25, wb.Y+20)
	h.TouchUp(5, wb.X+25, wb.Y+20)
	if len(cw.pointers) != 3 || cw.pointers[0].ev.Type != platform.PointerTouch ||
		cw.pointers[2].ev.Phase != platform.PointerUp || cw.pointers[2].ev.Buttons != 0 {
		t.Fatalf("WebView touch forwarding = %+v", cw.pointers)
	}
	h.do(func() {
		if len(h.w.pointers) != 0 || h.w.touchBatch.active {
			t.Fatalf("WebView touch release leaked pointer/touchBatch: ptrs=%+v batch=%+v", h.w.pointers, h.w.touchBatch)
		}
	})
	var nextTouchPrimary bool
	h.TouchDown(6, pb.X+10, pb.Y+10)
	h.do(func() {
		if p6 := h.w.findPointer(6); p6 != nil {
			nextTouchPrimary = p6.primary
		}
	})
	h.TouchUp(6, pb.X+10, pb.Y+10)
	if !nextTouchPrimary {
		t.Fatal("subsequent touch after WebView touch release did not become Primary")
	}

	// Chorded buttons on WebView cancel as single PointerCancel(None, 0) via setActive(false) / window interrupt.
	cw.pointers = nil
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 12, Y: wb.Y + 12, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 12, Y: wb.Y + 12, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
	h.SetWindowActive(false)
	h.SetWindowActive(true)
	if got := cw.pointers[2:]; len(got) != 1 || got[0].ev.Phase != platform.PointerCancel || got[0].ev.Button != platform.PointerButtonNone || got[0].ev.Buttons != 0 {
		t.Fatalf("chorded WebView cancel on deactivate = %+v, want single PointerCancel(None,0)", got)
	}

	// Orphan TouchMove without an active session must not populate hoverChain or mouse position.
	h.LeaveWindow()
	h.TouchMove(77, pb.X+20, pb.Y+20)
	h.do(func() {
		if len(h.w.hoverChain) != 0 {
			t.Fatalf("orphan TouchMove populated hoverChain: %v", h.w.hoverChain)
		}
	})

	// 3. WheelAt with Pinch bypasses scrollable child "list" and latches to root OnWheel even over another OnWheel sibling.
	lb, err := h.bounds("root/list")
	if err != nil {
		t.Fatal(err)
	}
	owb, err := h.bounds("root/otherWheel")
	if err != nil {
		t.Fatal(err)
	}
	h.WheelAt(lb.X+20, lb.Y+20, WheelEvent{Phase: WheelStart, Pinch: true, Zoom: 1, Precise: true})
	h.WheelAt(lb.X+20, lb.Y+20, WheelEvent{Phase: WheelMove, Pinch: true, Zoom: 1.5, Precise: true})
	h.WheelAt(owb.X+20, owb.Y+10, WheelEvent{Phase: WheelMove, Pinch: true, Zoom: 2.0, Precise: true}) // must stay latched to root, not hit sibling
	h.WheelAt(owb.X+20, owb.Y+10, WheelEvent{Phase: WheelEnd, Pinch: true, Zoom: 1, Precise: true})
	h.do(func() {
		if st := h.w.states["root/list"]; st != nil && st.scroll.Y != 0 {
			listScrolled = true
		}
	})
	if listScrolled || siblingWheels != 0 || len(wheelEvents) != 4 || !wheelEvents[1].Pinch || wheelEvents[1].Zoom != 1.5 || wheelEvents[2].Zoom != 2.0 {
		t.Fatalf("pinch WheelAt latch failed: listScrolled=%v siblingWheels=%d wheelEvents=%+v", listScrolled, siblingWheels, wheelEvents)
	}
	// Starting a new pinch gesture unlocks the previous latch, so sibling now receives it directly.
	h.WheelAt(owb.X+20, owb.Y+10, WheelEvent{Phase: WheelStart, Pinch: true, Zoom: 1, Precise: true})
	h.WheelAt(owb.X+20, owb.Y+10, WheelEvent{Phase: WheelMove, Pinch: true, Zoom: 1.25, Precise: true})
	h.WheelAt(owb.X+20, owb.Y+10, WheelEvent{Phase: WheelEnd, Pinch: true, Zoom: 1, Precise: true})
	if siblingWheels != 3 {
		t.Fatalf("after next gesture start siblingWheels = %d, want 3", siblingWheels)
	}
	noErrors(t, h)
}

// Replacing an actively dragged OnDrag node with an OnClick-only node at the same ID
// must fire DragCancel and clear press ownership/touch chain so lifting does not click the new node.
func TestStage0DragReplacedByClickCancelsPressAndPreventsClick(t *testing.T) {
	for _, useTouch := range []bool{false, true} {
		name := "Mouse"
		if useTouch {
			name = "Touch"
		}
		t.Run(name, func(t *testing.T) {
			var asClick bool
			var dragPhases []DragPhase
			var cancels, leaves, clicks int

			v := newView(func(cx *Cx) Element {
				slot := Div().ID("slot").Size(120)
				if !asClick {
					slot.OnDrag(func(_ *Cx, e DragEvent) {
						dragPhases = append(dragPhases, e.Phase)
					}).OnPointerCancel(func(*Cx, PointerEvent) bool {
						cancels++
						return false
					}).OnPointerLeave(func(*Cx, PointerEvent) {
						leaves++
					})
				} else {
					slot.OnClick(func(*Cx) {
						clicks++
					})
				}
				return Div().ID("root").SizeFull().Child(slot)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
			defer h.Close()

			if useTouch {
				h.TouchDown(1, 30, 30)
				h.TouchMove(1, 60, 30)
			} else {
				h.PressAt(30, 30)
				h.MoveAt(60, 30)
			}
			update(h, v, func() { asClick = true })
			if useTouch {
				h.TouchUp(1, 60, 30)
			} else {
				h.ReleaseAt(60, 30)
			}
			if !slices.Equal(dragPhases, []DragPhase{DragStart, DragMove, DragCancel}) {
				t.Fatalf("dragPhases = %v, want [Start Move Cancel]", dragPhases)
			}
			if cancels != 1 || clicks != 0 {
				t.Fatalf("cancels=%d clicks=%d, want 1 and 0", cancels, clicks)
			}
			if useTouch && leaves != 1 {
				t.Fatalf("touch leaves = %d, want 1", leaves)
			}
			h.do(func() {
				if h.w.hasAnyCapture() || len(h.w.pointers) != 0 {
					t.Fatalf("stale captures/pointers remained: ptrs=%+v", h.w.pointers)
				}
			})
			noErrors(t, h)
		})
	}
}

// Window deactivation, Hide(), and Close() terminate active pointers cleanly
// without calling Split.OnResizeEnd; single-pointer title-bar grab isolates concurrent fingers.
func TestStage0WindowFocusHideCloseCancelActivePointers(t *testing.T) {
	runInterrupt := func(t *testing.T, mode string) {
		var splitEnds, dragCancels, ptrCancels, touchLeaves, clicks int
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").SizeFull().Column().Gap(8).Padding(8).Child(
				Div().ID("box").Size(100).
					OnClick(func(*Cx) { clicks++ }).
					OnPointerCancel(func(*Cx, PointerEvent) bool { ptrCancels++; return false }).
					OnPointerLeave(func(*Cx, PointerEvent) { touchLeaves++ }).
					OnDrag(func(_ *Cx, e DragEvent) {
						if e.Phase == DragCancel {
							dragCancels++
						}
					}),
				Split("sp",
					Pane("left", Div().SizeFull()).Size(100).MinSize(40).
						OnResizeEnd(func(*Cx, float32) { splitEnds++ }),
					Pane("right", Div().SizeFull()).MinSize(40),
				).Width(240).Height(40),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true})
		defer h.Close()

		bb, _ := h.bounds("root/box")
		spb, err := h.bounds("root/sp/left-divider")
		if err != nil {
			t.Fatal(err)
		}
		h.TouchDown(1, bb.X+10, bb.Y+10)
		h.TouchMove(1, bb.X+40, bb.Y+10)
		h.TouchDown(2, spb.X+spb.Width/2, spb.Y+spb.Height/2)
		h.TouchMove(2, spb.X+spb.Width/2+25, spb.Y+spb.Height/2)

		switch mode {
		case "deactivate":
			h.SetWindowActive(false)
			h.TouchUp(1, bb.X+40, bb.Y+10)
			h.TouchUp(2, spb.X+spb.Width/2+25, spb.Y+spb.Height/2)
		case "hide":
			h.Run(func(*App) { h.Window().Hide() })
			h.TouchUp(1, bb.X+40, bb.Y+10)
			h.TouchUp(2, spb.X+spb.Width/2+25, spb.Y+spb.Height/2)
		case "close":
			h.Run(func(*App) { h.Window().Close() })
		}

		if ptrCancels != 1 || dragCancels != 1 || touchLeaves != 1 || splitEnds != 0 || clicks != 0 {
			t.Fatalf("%s: ptrCancels=%d dragCancels=%d leaves=%d splitEnds=%d clicks=%d",
				mode, ptrCancels, dragCancels, touchLeaves, splitEnds, clicks)
		}
		if mode != "close" {
			h.do(func() {
				if len(h.w.pointers) != 0 || h.w.touchBatch.active {
					t.Fatalf("%s leaked pointers=%+v batch=%+v", mode, h.w.pointers, h.w.touchBatch)
				}
			})
			noErrors(t, h)
		}
	}

	t.Run("Deactivate", func(t *testing.T) { runInterrupt(t, "deactivate") })
	t.Run("Hide", func(t *testing.T) { runInterrupt(t, "hide") })
	t.Run("Close", func(t *testing.T) { runInterrupt(t, "close") })

	// Title-bar move initiated by pointer 1 must not cancel pointer 2 dragging a control.
	t.Run("TitleBarMoveIsolatesOtherPointers", func(t *testing.T) {
		tb := &headlessTitleBar{}
		var dragPhases []DragPhase
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(
				Div().ID("bar").Height(32).MovesWindow(),
				Div().ID("pad").Height(100).OnDrag(func(_ *Cx, e DragEvent) { dragPhases = append(dragPhases, e.Phase) }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{
			Width: 300, Height: 200,
			TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32}, titleBar: tb,
		})
		defer h.Close()

		h.TouchDown(2, 50, 60)
		h.TouchMove(2, 70, 60)
		h.TouchDown(1, 50, 10)
		h.TouchMove(1, 90, 10) // triggers BeginMove for pointer 1 only
		if tb.moves != 1 {
			t.Fatalf("BeginMove not triggered (%d)", tb.moves)
		}
		h.TouchUp(2, 70, 60)
		if !slices.Equal(dragPhases, []DragPhase{DragStart, DragMove, DragEnd}) {
			t.Fatalf("other pointer drag disrupted by titleBar move: %v", dragPhases)
		}
		h.do(func() {
			if p1 := h.w.findPointer(1); p1 != nil {
				t.Fatalf("handed-off title-bar pointer 1 leaked: %+v", *p1)
			}
		})
		noErrors(t, h)
	})
}

// Concurrent touches on two dividers of the same Split isolate ownership and never cross-commit OnResizeEnd.
func TestStage0SplitMultiTouchLocksSingleDivider(t *testing.T) {
	var leftEnds, midEnds []float32
	v := newView(func(*Cx) Element {
		return Div().ID("root").SizeFull().Padding(10).Child(
			Split("sp",
				Pane("a", Div().SizeFull()).Size(100).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { leftEnds = append(leftEnds, px) }),
				Pane("b", Div().SizeFull()).Size(100).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { midEnds = append(midEnds, px) }),
				Pane("c", Div().SizeFull()).MinSize(40),
			).Width(360).Height(60),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, verifyIncremental: true})
	defer h.Close()

	da, err := h.bounds("root/sp/a-divider")
	if err != nil {
		t.Fatal(err)
	}
	db, err := h.bounds("root/sp/b-divider")
	if err != nil {
		t.Fatal(err)
	}
	// Pointer 1 starts dragging divider a; pointer 2 tries to hijack divider b on same Split.
	h.TouchDown(1, da.X+da.Width/2, da.Y+da.Height/2)
	h.TouchDown(2, db.X+db.Width/2, db.Y+db.Height/2)
	h.TouchMove(2, db.X+db.Width/2+40, db.Y+db.Height/2)
	h.TouchMove(1, da.X+da.Width/2+20, da.Y+da.Height/2)
	// Lift pointer 2 first: divider b never owned h.state.drag so it must NOT commit OnResizeEnd.
	h.TouchUp(2, db.X+db.Width/2+40, db.Y+db.Height/2)
	if len(leftEnds) != 0 || len(midEnds) != 0 {
		t.Fatalf("second divider prematurely committed OnResizeEnd: left=%v mid=%v", leftEnds, midEnds)
	}
	h.TouchUp(1, da.X+da.Width/2+20, da.Y+da.Height/2)
	if len(leftEnds) != 1 || leftEnds[0] != 120 || len(midEnds) != 1 || midEnds[0] != 80 {
		t.Fatalf("divider a release committed left=%v mid=%v, want [120] [80]", leftEnds, midEnds)
	}
	noErrors(t, h)
}

// Lifting primary contact ID 1 and re-pressing ID 1 while contact 2 stays active must NOT re-promote ID 1 to Primary.
func TestStage0TouchBatchReusePrimaryIDAfterLift(t *testing.T) {
	var primaries []string
	v := newView(func(*Cx) Element {
		return Div().ID("root").SizeFull().Child(
			Div().ID("pad").SizeFull().
				OnPointerDown(func(_ *Cx, e PointerEvent) bool {
					primaries = append(primaries, fmt.Sprintf("%d:%v", e.PointerID, e.Primary))
					return false
				}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200})
	defer h.Close()

	h.TouchDown(1, 20, 20)
	h.TouchDown(2, 60, 20)
	h.TouchUp(1, 20, 20)
	h.TouchDown(1, 30, 30) // Reused ID 1 within same active batch!
	h.TouchUp(1, 30, 30)
	h.TouchUp(2, 60, 20)
	h.TouchDown(1, 40, 40) // Batch reset; now ID 1 becomes Primary again.
	h.TouchUp(1, 40, 40)

	want := []string{"1:true", "2:false", "1:false", "1:true"}
	if !slices.Equal(primaries, want) {
		t.Fatalf("primary sequence = %v, want %v", primaries, want)
	}
	noErrors(t, h)
}

// Touch DnD preview and Leave events track touch coordinates (not stale mouse pointerPos)
// and emit OnDragOver(Leave=true) without OnDrop when interrupted by TouchCancel.
func TestStage0TouchDnDPreviewDropPositionAndCancelDragLeave(t *testing.T) {
	var overPts []Point
	var leavePts []Point
	var drops int

	v := newView(func(*Cx) Element {
		return Div().ID("root").SizeFull().Column().Gap(10).Padding(10).Child(
			Div().ID("src").Size(80).Draggable("payload"),
			Div().ID("dst").Size(120).OnDragOver(func(_ *Cx, e DropEvent) {
				if e.Leave {
					leavePts = append(leavePts, Point{e.X, e.Y})
				} else {
					overPts = append(overPts, Point{e.X, e.Y})
				}
			}).OnDrop(func(*Cx, DropEvent) { drops++ }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
	defer h.Close()

	// Park mouse far away at (5, 5).
	h.HoverAt(5, 5)
	sb, _ := h.bounds("root/src")
	db, _ := h.bounds("root/dst")
	tx, ty := db.X+40, db.Y+50

	h.TouchDown(1, sb.X+20, sb.Y+20)
	h.TouchMove(1, tx, ty)
	var previewOrigin Point
	h.do(func() {
		previewOrigin = Point{h.w.presented.dragPreview.X, h.w.presented.dragPreview.Y}
	})
	// Expected preview origin = touch point (tx, ty) minus initial grab offset (20, 20), NOT mouse (5, 5).
	if previewOrigin.X != tx-20 || previewOrigin.Y != ty-20 {
		t.Fatalf("touch DnD preview origin = %v, want (%v, %v)", previewOrigin, tx-20, ty-20)
	}
	h.TouchCancel(1)

	wantLocal := Point{tx - db.X, ty - db.Y}
	if drops != 0 || len(overPts) == 0 || len(leavePts) != 1 || leavePts[0] != wantLocal {
		t.Fatalf("touch DnD cancel: drops=%d over=%v leave=%v want leave at %v",
			drops, overPts, leavePts, wantLocal)
	}
	noErrors(t, h)
}

func TestStage0HideCancelsInternalTouchDnDAndHostCapture(t *testing.T) {
	t.Run("InternalTouchDnD", func(t *testing.T) {
		var overs, leaves, drops int
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Column().Gap(10).Padding(10).Child(
				Div().ID("src").Size(80).Draggable("payload"),
				Div().ID("dst").Size(120).
					OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							leaves++
						} else {
							overs++
						}
					}).
					OnDrop(func(*Cx, DropEvent) { drops++ }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
		defer h.Close()

		sb, _ := h.bounds("root/src")
		db, _ := h.bounds("root/dst")
		h.TouchDown(1, sb.X+20, sb.Y+20)
		h.TouchMove(1, db.X+40, db.Y+40)
		h.do(func() {
			if h.w.dnd == nil || !h.w.dnd.active || h.w.dnd.over != "root/dst" {
				t.Fatalf("expected active touch DnD over dst, dnd=%+v", h.w.dnd)
			}
		})

		h.Run(func(*App) { h.Window().Hide() })
		h.do(func() {
			st := h.w.states["root/src"]
			dstSt := h.w.states["root/dst"]
			if h.w.dnd != nil || len(h.w.pointers) != 0 || h.w.touchBatch.active ||
				(st != nil && st.dragging) || (dstSt != nil && dstSt.dragOver) {
				t.Fatalf("hide leaked DnD/pointer state: dnd=%+v ptrs=%+v batch=%+v src=%+v dst=%+v",
					h.w.dnd, h.w.pointers, h.w.touchBatch, st, dstSt)
			}
		})
		if overs == 0 || leaves != 1 || drops != 0 {
			t.Fatalf("hide DnD callbacks: overs=%d leaves=%d drops=%d, want >0, 1, 0", overs, leaves, drops)
		}

		// Re-show and ensure a new touch DnD gesture completes cleanly.
		h.TouchUp(1, db.X+40, db.Y+40)
		h.Run(func(*App) { h.Window().Activate() })
		h.TouchDown(2, sb.X+20, sb.Y+20)
		h.TouchMove(2, db.X+40, db.Y+40)
		h.TouchUp(2, db.X+40, db.Y+40)
		if drops != 1 {
			t.Fatalf("fresh touch DnD after Hide+Activate drops=%d, want 1", drops)
		}
		noErrors(t, h)
	})

	t.Run("CompositedHostCapture", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		var padPrimary bool
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Column().Gap(8).Padding(8).Child(
				WebView("wv").WidthFull().Height(100),
				Div().ID("pad").WidthFull().Height(80).OnPointerDown(func(_ *Cx, e PointerEvent) bool {
					padPrimary = e.Primary
					return false
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true, compositedHost: cw})
		defer h.Close()

		wb, _ := h.bounds("root/wv")
		pb, _ := h.bounds("root/pad")
		h.TouchDown(1, wb.X+20, wb.Y+20)
		cw.pointers = nil

		h.Run(func(*App) { h.Window().Hide() })
		if len(cw.pointers) != 1 || cw.pointers[0].id != "root/wv" ||
			cw.pointers[0].ev.Phase != platform.PointerCancel ||
			cw.pointers[0].ev.Button != platform.PointerButtonNone ||
			cw.pointers[0].ev.Buttons != 0 {
			t.Fatalf("hide host cancel = %+v", cw.pointers)
		}
		h.do(func() {
			if len(h.w.pointers) != 0 || h.w.touchBatch.active {
				t.Fatalf("hide leaked host pointer/batch: ptrs=%+v batch=%+v", h.w.pointers, h.w.touchBatch)
			}
		})

		h.TouchUp(1, wb.X+20, wb.Y+20)
		h.Run(func(*App) { h.Window().Activate() })
		h.TouchDown(2, pb.X+15, pb.Y+15)
		h.TouchUp(2, pb.X+15, pb.Y+15)
		if !padPrimary {
			t.Fatal("next touch after Hide+Activate did not become Primary")
		}
		noErrors(t, h)
	})
}

func TestStage0HideOnPointerCancelReactivateStillDeliversSplitDragCancel(t *testing.T) {
	var ptrCancels int
	var aEnds, bEnds []float32
	v := newView(func(*Cx) Element {
		return Div().ID("root").SizeFull().Column().Gap(10).Padding(10).Child(
			Div().ID("box").Width(100).Height(40).
				OnPointerDown(func(_ *Cx, e PointerEvent) bool { return e.Button == PointerButtonPrimary }).
				OnPointerCancel(func(cx *Cx, _ PointerEvent) bool {
					ptrCancels++
					cx.Window().Activate()
					return true
				}),
			Split("sp",
				Pane("a", Div().SizeFull()).Size(80).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { aEnds = append(aEnds, px) }),
				Pane("b", Div().SizeFull()).Size(80).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { bEnds = append(bEnds, px) }),
				Pane("c", Div().SizeFull()).MinSize(40),
			).Width(300).Height(60),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, verifyIncremental: true})
	defer h.Close()

	bb, _ := h.bounds("root/box")
	divA, err := h.bounds("root/sp/a-divider")
	if err != nil {
		t.Fatal(err)
	}
	divB, err := h.bounds("root/sp/b-divider")
	if err != nil {
		t.Fatal(err)
	}

	h.TouchDown(1, bb.X+10, bb.Y+10)
	h.TouchDown(2, divA.X+divA.Width/2, divA.Y+divA.Height/2)
	h.TouchMove(2, divA.X+divA.Width/2+25, divA.Y+divA.Height/2)

	h.Run(func(*App) { h.Window().Hide() })
	var stillHidden bool
	h.do(func() {
		stillHidden = h.w.hidden
		if len(h.w.pointers) != 0 || h.w.touchBatch.active {
			t.Fatalf("hide leaked pointers=%+v batch=%+v", h.w.pointers, h.w.touchBatch)
		}
	})
	if ptrCancels != 1 || stillHidden || len(aEnds) != 0 {
		t.Fatalf("ptrCancels=%d hidden=%v aEnds=%v", ptrCancels, stillHidden, aEnds)
	}

	h.TouchUp(1, bb.X+10, bb.Y+10)
	h.TouchUp(2, divA.X+divA.Width/2+25, divA.Y+divA.Height/2)

	// Re-read divider B bounds and verify dragging B is NOT locked by divider A.
	divB, _ = h.bounds("root/sp/b-divider")
	h.TouchDown(3, divB.X+divB.Width/2, divB.Y+divB.Height/2)
	h.TouchMove(3, divB.X+divB.Width/2-20, divB.Y+divB.Height/2)
	h.TouchUp(3, divB.X+divB.Width/2-20, divB.Y+divB.Height/2)
	if len(bEnds) != 1 {
		t.Fatalf("second split divider locked after Hide+Activate: bEnds=%v", bEnds)
	}
	noErrors(t, h)
}

func TestStage0TitleBarMultiTouchReleaseResetsTouchBatch(t *testing.T) {
	tb := &headlessTitleBar{}
	var primaries []string
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			Div().ID("bar").Height(32).MovesWindow(),
			Div().ID("pad").SizeFull().OnPointerDown(func(_ *Cx, e PointerEvent) bool {
				primaries = append(primaries, fmt.Sprintf("%d:%v", e.PointerID, e.Primary))
				return false
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{
		Width: 300, Height: 200, verifyIncremental: true,
		TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32}, titleBar: tb,
	})
	defer h.Close()

	h.TouchDown(1, 50, 10) // titlebar
	h.TouchDown(2, 50, 80) // content -> clears moveArmed
	h.TouchMove(1, 55, 10) // move slightly within threshold
	h.TouchUp(1, 55, 10)   // lift titlebar contact 1
	h.TouchUp(2, 50, 80)   // lift content contact 2
	h.do(func() {
		if len(h.w.pointers) != 0 || h.w.touchBatch.active {
			t.Fatalf("titlebar multi-touch release leaked pointer/batch: ptrs=%+v batch=%+v", h.w.pointers, h.w.touchBatch)
		}
	})
	h.TouchDown(3, 50, 80)
	h.TouchUp(3, 50, 80)

	want := []string{"2:false", "3:true"}
	if !slices.Equal(primaries, want) {
		t.Fatalf("primaries = %v, want %v", primaries, want)
	}
	noErrors(t, h)
}

func TestStage0PendingFullFrameFlushPreservesFirstTouchPrimary(t *testing.T) {
	step := 0
	builds := 0
	builtStep := 0
	var armedDuringFlush bool
	var rt *windowRuntime
	var seen []string
	v := newView(func(*Cx) Element {
		builds++
		builtStep = step
		if rt != nil && builds == 2 {
			armedDuringFlush = rt.touchBatch.active
		}
		return Div().ID("root").SizeFull().
			Child(
				Div().ID("pad").Focusable().SizeFull().
					OnKeyDown(func(_ *Cx, e KeyEvent) bool {
						if e.Key == KeyF5 {
							step = 1
							return true
						}
						return false
					}).
					OnPointerDown(func(_ *Cx, e PointerEvent) bool {
						seen = append(seen, fmt.Sprintf("builds=%d:built=%d:%d:%v", builds, builtStep, e.PointerID, e.Primary))
						return false
					}),
			)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()
	rt = h.w

	h.Focus("root/pad")
	h.do(func() {
		w := h.w
		w.key(platform.KeyEvent{Down: true, Key: "f5"})
		w.invalidate(w.root)

		if !w.discreteInputPending || !w.hasPendingDiscreteFlush() {
			t.Fatal("expected pending discrete full-frame flush")
		}

		before := w.presented.gen
		w.pointer(platform.PointerEvent{
			Phase:     platform.PointerDown,
			Type:      platform.PointerTouch,
			PointerID: 1,
			Button:    platform.PointerButtonPrimary,
			Buttons:   platform.PointerButtonsPrimary,
			X:         30,
			Y:         30,
			Clicks:    1,
			Pressure:  0.5,
		})

		if armedDuringFlush {
			t.Fatal("touchBatch became active before prepareDiscreteInput finished flushing")
		}
		if w.presented.gen == before || builtStep != 1 {
			t.Fatal("first touch did not flush pending frame")
		}
		p := w.findPointer(1)
		if p == nil || !p.primary || !w.touchBatch.active {
			t.Fatal("first touch lost primary identity")
		}
	})

	h.TouchDown(2, 60, 30)
	h.TouchUp(1, 30, 30)
	h.TouchUp(2, 60, 30)

	want := []string{"builds=2:built=1:1:true", "builds=2:built=1:2:false"}
	if !slices.Equal(seen, want) {
		t.Fatalf("touch sequence after pending flush = %v, want %v", seen, want)
	}
	noErrors(t, h)
}

func TestStage0ModalDialogOverlayCancelsCompositedWebViewCapture(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	showDialog := false
	v := newView(func(*Cx) Element {
		root := Div().ID("root").SizeFull().Padding(10).Child(
			WebView("wv").Width(240).Height(140),
		)
		if showDialog {
			root.Child(Dialog("dlg").Title("Modal").Confirm("OK", func(*Cx) { showDialog = false }))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 260, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	wb, _ := h.bounds("root/wv")
	h.HoverAt(wb.X+20, wb.Y+20)
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 20, Y: wb.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	cw.pointers = nil

	showDialog = true
	h.nextFrame()

	var gotCancel, gotLeave bool
	cancelIdx, leaveIdx := -1, -1
	for i, p := range cw.pointers {
		if p.id != "root/wv" {
			continue
		}
		if p.ev.Phase == platform.PointerCancel && p.ev.Button == platform.PointerButtonNone && p.ev.Buttons == 0 && !gotCancel {
			gotCancel, cancelIdx = true, i
		}
		if p.ev.Phase == platform.PointerLeave && !gotLeave {
			gotLeave, leaveIdx = true, i
		}
	}
	if !gotCancel || !gotLeave || cancelIdx > leaveIdx {
		t.Fatalf("modal overlay composited WebView events = %+v, want PointerCancel(None,0) before PointerLeave", cw.pointers)
	}
	h.do(func() {
		if ptr := h.w.findPointer(0); ptr != nil && (ptr.hostCaptureID != "" || ptr.hostButtons != 0) {
			t.Fatalf("modal overlay left stale host capture: %+v", *ptr)
		}
	})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: wb.X + 20, Y: wb.Y + 20, Button: PointerButtonPrimary})
	noErrors(t, h)
}

func TestStage0ExplicitCaptureChordedDownSkipsHoverHitAndTooltip(t *testing.T) {
	var aEnters, aLeaves, aDowns, bEnters, bLeaves, bDowns int
	v := newView(func(*Cx) Element {
		return Div().ID("root").SizeFull().Row().Gap(10).Padding(10).Child(
			Div().ID("a").Size(90).
				OnPointerEnter(func(*Cx, PointerEvent) { aEnters++ }).
				OnPointerLeave(func(*Cx, PointerEvent) { aLeaves++ }).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool {
					aDowns++
					if e.Button == PointerButtonPrimary {
						cx.CapturePointer("root/a", e.PointerID)
					}
					return true
				}),
			Div().ID("b").Size(90).Tooltip("b tip").
				OnPointerEnter(func(*Cx, PointerEvent) { bEnters++ }).
				OnPointerLeave(func(*Cx, PointerEvent) { bLeaves++ }).
				OnPointerDown(func(*Cx, PointerEvent) bool { bDowns++; return true }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
	defer h.Close()

	ab, _ := h.bounds("root/a")
	bb, _ := h.bounds("root/b")

	h.HoverAt(ab.X+20, ab.Y+20)
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: ab.X + 20, Y: ab.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})

	var tipCandidate, tooltip string
	var hoverChain []string
	h.do(func() {
		tipCandidate = h.w.tipCandidate
		tooltip = h.w.tooltip
		hoverChain = slices.Clone(h.w.hoverChain)
	})
	if aEnters != 1 || aLeaves != 0 || aDowns != 2 || bEnters != 0 || bLeaves != 0 || bDowns != 0 {
		t.Fatalf("unexpected hover/down counts: a=(%d,%d,%d) b=(%d,%d,%d)",
			aEnters, aLeaves, aDowns, bEnters, bLeaves, bDowns)
	}
	if tipCandidate == "root/b" || tooltip == "root/b" || len(hoverChain) == 0 || hoverChain[0] != "root/a" {
		t.Fatalf("chorded down shifted hover/tooltip: tipCandidate=%q tooltip=%q hoverChain=%v",
			tipCandidate, tooltip, hoverChain)
	}

	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonPrimary})
	noErrors(t, h)
}

type stage0PlatHookWindow struct {
	*headlessCompositedWindow
	hideCalls     int
	activateCalls int
	onHide        func()
	onActivate    func()
	onHostPointer func(id string, ev platform.PointerEvent)
}

func (w *stage0PlatHookWindow) Hide() {
	w.hideCalls++
	w.headlessCompositedWindow.Hide()
	if w.onHide != nil {
		w.onHide()
	}
}

func (w *stage0PlatHookWindow) Activate() {
	w.activateCalls++
	w.headlessCompositedWindow.Activate()
	if w.onActivate != nil {
		w.onActivate()
	}
}

func (w *stage0PlatHookWindow) HostPointer(id string, ev platform.PointerEvent) bool {
	res := w.headlessCompositedWindow.HostPointer(id, ev)
	if w.onHostPointer != nil {
		w.onHostPointer(id, ev)
	}
	return res
}

func TestStage0DeactivateReentrantLifecycleTransitions(t *testing.T) {
	setup := func(t *testing.T, action string, alreadyInactive bool) (*Headless, *[]bool, *int, *[]float32, *[]float32) {
		t.Helper()
		var ptrCancels int
		var aEnds, bEnds []float32
		var activeLog []bool
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Column().Gap(10).Padding(10).Child(
				Div().ID("box").Width(100).Height(40).
					OnPointerDown(func(_ *Cx, e PointerEvent) bool { return e.Button == PointerButtonPrimary }).
					OnPointerCancel(func(cx *Cx, _ PointerEvent) bool {
						ptrCancels++
						switch action {
						case "reactivate":
							cx.Window().Activate()
						case "hide":
							cx.Window().Hide()
						case "close":
							cx.Window().Close()
						case "repeat":
							cx.Window().Activate()
							cx.w.setActive(false)
						case "blur_reactivate":
							cx.Window().Activate()
							if cx.w.titleBar != nil {
								cx.w.titleBar.moveArmed = true
							}
						}
						return true
					}),
				Split("sp",
					Pane("a", Div().SizeFull()).Size(80).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { aEnds = append(aEnds, px) }),
					Pane("b", Div().SizeFull()).Size(80).MinSize(40).OnResizeEnd(func(_ *Cx, px float32) { bEnds = append(bEnds, px) }),
					Pane("c", Div().SizeFull()).MinSize(40),
				).Width(300).Height(60),
			)
		})
		tb := &headlessTitleBar{}
		h := NewHeadless(v, HeadlessOptions{
			Width: 360, Height: 200, verifyIncremental: true,
			TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32}, titleBar: tb,
		})
		t.Cleanup(h.Close)
		h.do(func() {
			h.w.onActiveChange = func(*Cx) {
				activeLog = append(activeLog, h.w.winActive.value)
			}
			if alreadyInactive {
				h.w.setActive(false)
				activeLog = nil
			}
		})

		bb, _ := h.bounds("root/box")
		divA, err := h.bounds("root/sp/a-divider")
		if err != nil {
			t.Fatal(err)
		}
		h.TouchDown(1, bb.X+10, bb.Y+10)
		h.TouchDown(2, divA.X+divA.Width/2, divA.Y+divA.Height/2)
		h.TouchMove(2, divA.X+divA.Width/2+25, divA.Y+divA.Height/2)
		return h, &activeLog, &ptrCancels, &aEnds, &bEnds
	}

	dragDividerB := func(t *testing.T, h *Headless) {
		t.Helper()
		divB, err := h.bounds("root/sp/b-divider")
		if err != nil {
			t.Fatal(err)
		}
		h.TouchDown(3, divB.X+divB.Width/2, divB.Y+divB.Height/2)
		h.TouchMove(3, divB.X+divB.Width/2-20, divB.Y+divB.Height/2)
		h.TouchUp(3, divB.X+divB.Width/2-20, divB.Y+divB.Height/2)
	}

	t.Run("Reactivate", func(t *testing.T) {
		for _, alreadyInactive := range []bool{false, true} {
			name := "fromActive"
			if alreadyInactive {
				name = "alreadyInactive"
			}
			t.Run(name, func(t *testing.T) {
				h, activeLog, ptrCancels, aEnds, bEnds := setup(t, "reactivate", alreadyInactive)
				h.SetWindowActive(false)
				h.do(func() {
					if !h.w.winActive.value || h.w.hidden || len(h.w.pointers) != 0 || h.w.touchBatch.active {
						t.Fatalf("unexpected state after reactivate: active=%v hidden=%v ptrs=%+v batch=%+v",
							h.w.winActive.value, h.w.hidden, h.w.pointers, h.w.touchBatch)
					}
				})
				if *ptrCancels != 1 || len(*aEnds) != 0 {
					t.Fatalf("cancels=%d aEnds=%v, want 1 and empty", *ptrCancels, *aEnds)
				}
				if !alreadyInactive && !slices.Equal(*activeLog, []bool{true}) {
					t.Fatalf("stale outer activeLog emitted: %v, want [true]", *activeLog)
				}
				h.TouchUp(1, 0, 0)
				h.TouchUp(2, 0, 0)
				dragDividerB(t, h)
				if len(*bEnds) != 1 {
					t.Fatalf("Split B locked after deactivate+reactivate: bEnds=%v", *bEnds)
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("Hide", func(t *testing.T) {
		h, _, ptrCancels, aEnds, bEnds := setup(t, "hide", false)
		h.SetWindowActive(false)
		h.do(func() {
			if !h.w.hidden || h.w.winActive.value || len(h.w.pointers) != 0 || h.w.touchBatch.active {
				t.Fatalf("unexpected state after deactivate+hide: hidden=%v active=%v ptrs=%+v",
					h.w.hidden, h.w.winActive.value, h.w.pointers)
			}
		})
		if *ptrCancels != 1 || len(*aEnds) != 0 {
			t.Fatalf("cancels=%d aEnds=%v", *ptrCancels, *aEnds)
		}
		h.TouchUp(1, 0, 0)
		h.TouchUp(2, 0, 0)
		h.Run(func(*App) { h.Window().Activate() })
		dragDividerB(t, h)
		if len(*bEnds) != 1 {
			t.Fatalf("Split B locked after deactivate+hide: bEnds=%v", *bEnds)
		}
		noErrors(t, h)
	})

	t.Run("Close", func(t *testing.T) {
		h, activeLog, ptrCancels, aEnds, _ := setup(t, "close", false)
		h.SetWindowActive(false)
		h.do(func() {
			if !h.w.closed {
				t.Fatal("expected window to remain closed")
			}
		})
		if *ptrCancels != 1 || len(*aEnds) != 0 || len(*activeLog) != 0 {
			t.Fatalf("cancels=%d aEnds=%v activeLog=%v, want 1, [], []", *ptrCancels, *aEnds, *activeLog)
		}
	})

	t.Run("RepeatDeactivate", func(t *testing.T) {
		h, activeLog, ptrCancels, aEnds, bEnds := setup(t, "repeat", false)
		h.SetWindowActive(false)
		h.do(func() {
			if h.w.winActive.value || len(h.w.pointers) != 0 || h.w.touchBatch.active {
				t.Fatalf("unexpected state after false->true->false: active=%v ptrs=%+v", h.w.winActive.value, h.w.pointers)
			}
		})
		if *ptrCancels != 1 || len(*aEnds) != 0 || !slices.Equal(*activeLog, []bool{true, false}) {
			t.Fatalf("cancels=%d aEnds=%v activeLog=%v, want 1, [], [true false]", *ptrCancels, *aEnds, *activeLog)
		}
		h.TouchUp(1, 0, 0)
		h.TouchUp(2, 0, 0)
		dragDividerB(t, h)
		if len(*bEnds) != 1 {
			t.Fatalf("Split B locked after repeat deactivate: bEnds=%v", *bEnds)
		}
		noErrors(t, h)
	})

	t.Run("PlatformBlurReactivatePreservesTitleBarArm", func(t *testing.T) {
		h, _, ptrCancels, _, bEnds := setup(t, "blur_reactivate", false)
		var armed bool
		h.do(func() {
			(*platformHandler)(h.w).FocusChanged(false)
			if h.w.titleBar != nil {
				armed = h.w.titleBar.moveArmed
			}
		})
		if *ptrCancels != 1 || !armed {
			t.Fatalf("blur reactivation cleared new titlebar arm: cancels=%d armed=%v", *ptrCancels, armed)
		}
		h.do(func() {
			if h.w.titleBar != nil {
				h.w.titleBar.moveArmed = false
			}
		})
		h.TouchUp(1, 0, 0)
		h.TouchUp(2, 0, 0)
		dragDividerB(t, h)
		if len(*bEnds) != 1 {
			t.Fatalf("Split B locked after blur reactivation: bEnds=%v", *bEnds)
		}
		noErrors(t, h)
	})
}

func TestStage0HideReactivateSurfaceRetryAndPopupGuards(t *testing.T) {
	runEntry := func(t *testing.T, mode string) {
		cw := newHeadlessCompositedWindow()
		hw := &stage0PlatHookWindow{headlessCompositedWindow: cw}
		var bEnds []float32
		var dndLeaves, retryCancelled int
		var reactivateABA bool

		v := newView(func(*Cx) Element {
			dst := Div().ID("dst").Width(100).Height(60).
				OnDragOver(func(cx *Cx, e DropEvent) {
					if e.Leave && mode == "InternalDnDLeave" {
						dndLeaves++
						cx.Window().Activate()
						if reactivateABA {
							cx.Window().Hide()
						}
					}
				}).
				OnDrop(func(*Cx, DropEvent) {})
			ext := Div().ID("ext").Width(100).Height(60).
				OnExternalDragOver(func(cx *Cx, e ExternalDropEvent) DropOperation {
					if e.Leave && mode == "ExternalDnDLeave" {
						dndLeaves++
						cx.Window().Activate()
						return DropNone
					}
					return DropCopy
				}).
				OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true })
			return Div().ID("root").SizeFull().Column().Gap(8).Padding(8).Child(
				Div().ID("src").Width(60).Height(40).Draggable("item"),
				dst,
				ext,
				WebView("wv").Width(180).Height(50),
				Split("sp",
					Pane("a", Div().SizeFull()).Size(70).MinSize(30),
					Pane("b", Div().SizeFull()).Size(70).MinSize(30).OnResizeEnd(func(_ *Cx, px float32) { bEnds = append(bEnds, px) }),
					Pane("c", Div().SizeFull()).MinSize(30),
				).Width(240).Height(40),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 340, verifyIncremental: true, compositedHost: cw})
		defer h.Close()

		hw.onHostPointer = func(id string, ev platform.PointerEvent) {
			if mode == "HostPointerCancel" && ev.Phase == platform.PointerCancel {
				h.Window().Activate()
			}
		}
		h.do(func() {
			h.w.plat = hw
			h.w.surfaceState = surfaceRecovering
			h.w.cancelSurfaceRetry = func() { retryCancelled++ }
		})
		defer h.do(func() { h.w.plat = nil })

		sb, _ := h.bounds("root/src")
		db, _ := h.bounds("root/dst")
		eb, _ := h.bounds("root/ext")
		wb, _ := h.bounds("root/wv")
		divA, err := h.bounds("root/sp/a-divider")
		if err != nil {
			t.Fatal(err)
		}

		// Always hold an active Split A drag via touch pointer 2 alongside the primary entry gesture.
		h.TouchDown(2, divA.X+divA.Width/2, divA.Y+divA.Height/2)
		h.TouchMove(2, divA.X+divA.Width/2+20, divA.Y+divA.Height/2)

		switch mode {
		case "InternalDnDLeave":
			h.TouchDown(1, sb.X+15, sb.Y+15)
			h.TouchMove(1, db.X+20, db.Y+20)
		case "ExternalDnDLeave":
			h.do(func() {
				h.w.externalDragMove(Point{X: eb.X + 20, Y: eb.Y + 20}, DataFormatText, DropCopy)
			})
		case "HostPointerCancel":
			h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 20, Y: wb.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
		case "ActivateToHideABA":
			mode = "InternalDnDLeave"
			reactivateABA = true
			h.TouchDown(1, sb.X+15, sb.Y+15)
			h.TouchMove(1, db.X+20, db.Y+20)
		}

		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:  platform.WebViewEventOptionMenu,
			ReqID: 77,
			OptionMenu: &platform.WebViewOptionMenu{
				Anchor: platform.Rect{X: 120, Y: 10, W: 40, H: 20},
				Items:  []platform.WebViewOptionItem{{Label: "Opt"}},
			},
		})
		h.do(func() { cw.commands = nil })
		h.Run(func(*App) { h.Window().Hide() })

		var timerIntact, hiddenNow bool
		h.do(func() {
			hiddenNow = h.w.hidden
			timerIntact = h.w.cancelSurfaceRetry != nil
			if h.w.dnd != nil || h.w.activeHostCaptureID() != "" || len(h.w.pointers) != 0 {
				t.Fatalf("leaked state after %s: dnd=%+v host=%q ptrs=%+v",
					mode, h.w.dnd, h.w.activeHostCaptureID(), h.w.pointers)
			}
		})
		if reactivateABA {
			if !hiddenNow || hw.hideCalls != 1 || retryCancelled != 1 {
				t.Fatalf("ABA hideCalls=%d hidden=%v retryCancelled=%d, want 1, true, 1",
					hw.hideCalls, hiddenNow, retryCancelled)
			}
			return
		}
		if hiddenNow || retryCancelled != 0 || !timerIntact || hw.hideCalls != 0 || len(cw.commands["root/wv"]) != 0 {
			t.Fatalf("%s violated hide guards: hidden=%v retryCancelled=%d timer=%v hideCalls=%d cmds=%+v",
				mode, hiddenNow, retryCancelled, timerIntact, hw.hideCalls, cw.commands["root/wv"])
		}
		if mode == "InternalDnDLeave" || mode == "ExternalDnDLeave" {
			if dndLeaves != 1 {
				t.Fatalf("%s dndLeaves = %d, want 1", mode, dndLeaves)
			}
		}

		h.TouchUp(1, 0, 0)
		h.TouchUp(2, 0, 0)
		divB, _ := h.bounds("root/sp/b-divider")
		h.TouchDown(3, divB.X+divB.Width/2, divB.Y+divB.Height/2)
		h.TouchMove(3, divB.X+divB.Width/2-18, divB.Y+divB.Height/2)
		h.TouchUp(3, divB.X+divB.Width/2-18, divB.Y+divB.Height/2)
		if len(bEnds) != 1 {
			t.Fatalf("%s left Split locked: bEnds=%v", mode, bEnds)
		}
		noErrors(t, h)
	}

	for _, mode := range []string{"InternalDnDLeave", "ExternalDnDLeave", "HostPointerCancel", "ActivateToHideABA"} {
		t.Run(mode, func(t *testing.T) { runEntry(t, mode) })
	}
}

func TestStage0InFrameSizeChangeHideTwoPhaseInterrupt(t *testing.T) {
	assertOutOfFrame := func(t *testing.T, w *windowRuntime, label string) {
		t.Helper()
		if w.producingFrame || w.building || w.commitPhase != phaseIdle {
			t.Fatalf("%s ran in invalid phase: producing=%v building=%v commitPhase=%#x",
				label, w.producingFrame, w.building, w.commitPhase)
		}
	}

	t.Run("InternalDnDOverTarget", func(t *testing.T) {
		var hideOnResize bool
		var leaves, drops int
		var h *Headless
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Column().Gap(10).Padding(10).
				OnSizeChange(func(cx *Cx, _ Size) {
					if hideOnResize {
						hideOnResize = false
						cx.Window().Hide()
					}
				}).
				Child(
					Div().ID("src").Size(80).Draggable("item"),
					Div().ID("dst").Size(120).
						OnDragOver(func(_ *Cx, e DropEvent) {
							if e.Leave {
								assertOutOfFrame(t, h.w, "InternalDnDLeave")
								leaves++
							}
						}).
						OnDrop(func(*Cx, DropEvent) { drops++ }),
				)
		})
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true})
		defer h.Close()

		sb, _ := h.bounds("root/src")
		db, _ := h.bounds("root/dst")
		h.TouchDown(1, sb.X+15, sb.Y+15)
		h.TouchMove(1, db.X+30, db.Y+30)

		hideOnResize = true
		h.Resize(340, 320, 1)
		h.do(func() {
			if !h.w.hidden || h.w.dnd != nil || len(h.w.pointers) != 0 {
				t.Fatalf("incomplete in-frame internal DnD hide: hidden=%v dnd=%+v ptrs=%+v", h.w.hidden, h.w.dnd, h.w.pointers)
			}
		})
		if leaves != 1 || drops != 0 {
			t.Fatalf("leaves=%d drops=%d, want 1 and 0", leaves, drops)
		}
		noErrors(t, h)
	})

	t.Run("ExternalDnDOverTarget", func(t *testing.T) {
		var hideOnResize bool
		var extLeaves int
		var h *Headless
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().
				OnSizeChange(func(cx *Cx, _ Size) {
					if hideOnResize {
						hideOnResize = false
						cx.Window().Hide()
					}
				}).
				Child(
					Div().ID("ext").Size(150).
						OnExternalDragOver(func(_ *Cx, e ExternalDropEvent) DropOperation {
							if e.Leave {
								assertOutOfFrame(t, h.w, "ExternalDnDLeave")
								extLeaves++
								return DropNone
							}
							return DropCopy
						}).
						OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool { return true }),
				)
		})
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true})
		defer h.Close()

		eb, _ := h.bounds("root/ext")
		h.do(func() {
			h.w.externalDragMove(Point{X: eb.X + 20, Y: eb.Y + 20}, DataFormatText, DropCopy)
		})
		hideOnResize = true
		h.Resize(340, 260, 1)
		h.do(func() {
			if !h.w.hidden || h.w.dnd != nil {
				t.Fatalf("incomplete in-frame external DnD hide: hidden=%v dnd=%+v", h.w.hidden, h.w.dnd)
			}
		})
		if extLeaves != 1 {
			t.Fatalf("extLeaves = %d, want 1", extLeaves)
		}
		noErrors(t, h)
	})

	t.Run("WebViewCaptureAndDeferredCardPopupCheck", func(t *testing.T) {
		for _, reactivateOnCancel := range []bool{false, true} {
			name := "StayHidden"
			if reactivateOnCancel {
				name = "ReactivateDefersPopupClosure"
			}
			t.Run(name, func(t *testing.T) {
				cw := newHeadlessCompositedWindow()
				hw := &stage0PlatHookWindow{headlessCompositedWindow: cw}
				var hideOnResize bool
				var hostCancels int
				var h *Headless
				v := newView(func(*Cx) Element {
					return Div().ID("root").SizeFull().
						OnSizeChange(func(cx *Cx, _ Size) {
							if hideOnResize {
								hideOnResize = false
								cx.Window().Hide()
							}
						}).
						Child(WebView("wv").Width(200).Height(120))
				})
				h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 240, verifyIncremental: true, compositedHost: cw})
				defer h.Close()
				hw.onHostPointer = func(_ string, ev platform.PointerEvent) {
					if ev.Phase == platform.PointerCancel {
						assertOutOfFrame(t, h.w, "InFrameHostCancel")
						if ev.Button == platform.PointerButtonNone && ev.Buttons == 0 {
							hostCancels++
						}
						if reactivateOnCancel {
							h.Window().Activate()
						}
					}
				}
				h.do(func() { h.w.plat = hw })
				defer h.do(func() { h.w.plat = nil })

				wb, _ := h.bounds("root/wv")
				h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: wb.X + 20, Y: wb.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
				h.emitHostEvent("root/wv", platform.WebViewEvent{
					Kind:  platform.WebViewEventOptionMenu,
					ReqID: 55,
					OptionMenu: &platform.WebViewOptionMenu{
						Anchor: platform.Rect{X: 120, Y: 10, W: 40, H: 20},
						Items:  []platform.WebViewOptionItem{{Label: "Opt"}},
					},
				})
				cw.pointers = nil
				cw.commands = nil

				hideOnResize = true
				h.do(func() {
					hw.width, hw.height = 340, 260
					(*platformHandler)(h.w).Resized(340, 260, 1)
					(*platformHandler)(h.w).Frame(platform.FrameInfo{})
				})

				var hasMenu bool
				h.do(func() {
					if st := h.w.hosts["root/wv"]; st != nil {
						hasMenu = st.optMenu != nil
					}
					if h.w.activeHostCaptureID() != "" {
						t.Fatalf("stale hostCaptureID %q remained", h.w.activeHostCaptureID())
					}
				})
				if hostCancels != 1 {
					t.Fatalf("hostCancels = %d, want 1", hostCancels)
				}
				if reactivateOnCancel && (!hasMenu || hw.hideCalls != 0 || len(cw.commands["root/wv"]) != 0) {
					t.Fatalf("reactivate in host cancel wrongly cancelled popup/hid: hasMenu=%v hideCalls=%d cmds=%+v",
						hasMenu, hw.hideCalls, cw.commands["root/wv"])
				}
				if !reactivateOnCancel && (hasMenu || hw.hideCalls != 1 || len(cw.commands["root/wv"]) != 1) {
					t.Fatalf("hidden frame exit failed to close popup/hide: hasMenu=%v hideCalls=%d cmds=%+v",
						hasMenu, hw.hideCalls, cw.commands["root/wv"])
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("SplitDrag", func(t *testing.T) {
		var hideOnResize bool
		var aEnds, bEnds []float32
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().
				OnSizeChange(func(cx *Cx, _ Size) {
					if hideOnResize {
						hideOnResize = false
						cx.Window().Hide()
					}
				}).
				Child(
					Split("sp",
						Pane("a", Div().SizeFull()).Size(80).MinSize(30).OnResizeEnd(func(_ *Cx, px float32) { aEnds = append(aEnds, px) }),
						Pane("b", Div().SizeFull()).Size(80).MinSize(30).OnResizeEnd(func(_ *Cx, px float32) { bEnds = append(bEnds, px) }),
						Pane("c", Div().SizeFull()).MinSize(30),
					).Width(300).Height(80),
				)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
		defer h.Close()

		divA, _ := h.bounds("root/sp/a-divider")
		h.TouchDown(1, divA.X+divA.Width/2, divA.Y+divA.Height/2)
		h.TouchMove(1, divA.X+divA.Width/2+20, divA.Y+divA.Height/2)

		hideOnResize = true
		h.Resize(340, 220, 1)
		if len(aEnds) != 0 {
			t.Fatalf("in-frame Split cancel unexpectedly called OnResizeEnd: %v", aEnds)
		}
		h.TouchUp(1, 0, 0)
		h.Run(func(*App) { h.Window().Activate() })

		divB, _ := h.bounds("root/sp/b-divider")
		h.TouchDown(2, divB.X+divB.Width/2, divB.Y+divB.Height/2)
		h.TouchMove(2, divB.X+divB.Width/2-18, divB.Y+divB.Height/2)
		h.TouchUp(2, divB.X+divB.Width/2-18, divB.Y+divB.Height/2)
		if len(bEnds) != 1 {
			t.Fatalf("Split B locked after in-frame Hide: bEnds=%v", bEnds)
		}
		noErrors(t, h)
	})

	t.Run("OnSizeChangeHideThenNextLayoutFail", func(t *testing.T) {
		var hideOnResize, breakBuild bool
		var leaves, errs int
		var h *Headless
		v := newView(func(*Cx) Element {
			if breakBuild {
				return Div().ID("root").Child(Div().ID("dup"), Div().ID("dup"))
			}
			return Div().ID("root").SizeFull().Column().
				OnSizeChange(func(cx *Cx, _ Size) {
					if hideOnResize {
						hideOnResize = false
						breakBuild = true
						cx.Window().Hide()
						cx.Notify()
					}
				}).
				Child(
					Div().ID("src").Size(80).Draggable("item"),
					Div().ID("dst").Size(100).OnDragOver(func(_ *Cx, e DropEvent) {
						if e.Leave {
							assertOutOfFrame(t, h.w, "FailExitDnDLeave")
							leaves++
						}
					}).OnDrop(func(*Cx, DropEvent) {}),
				)
		})
		h = NewHeadless(v, HeadlessOptions{Width: 300, Height: 260})
		defer h.Close()
		h.do(func() {
			h.app.OnError(func(error) { errs++ })
		})

		sb, _ := h.bounds("root/src")
		db, _ := h.bounds("root/dst")
		h.TouchDown(1, sb.X+15, sb.Y+15)
		h.TouchMove(1, db.X+25, db.Y+25)

		hideOnResize = true
		h.Resize(330, 280, 1)
		h.do(func() {
			if errs == 0 || !h.w.hidden || !h.w.platHidden || h.w.dnd != nil || len(h.w.pointers) != 0 {
				t.Fatalf("failed-layout exit dropped hide batch: errs=%d hidden=%v platHidden=%v dnd=%+v ptrs=%+v",
					errs, h.w.hidden, h.w.platHidden, h.w.dnd, h.w.pointers)
			}
		})
		if leaves != 1 {
			t.Fatalf("leaves = %d, want 1", leaves)
		}
	})

	t.Run("FlushAbortSplitDrag", func(t *testing.T) {
		for _, commitPruned := range []bool{false, true} {
			name := "ActiveSplitPointer"
			if commitPruned {
				name = "CommitPrunedSplit"
			}
			t.Run(name, func(t *testing.T) {
				step := 0
				disableSplit := false
				errs := 0
				ptrCancels := 0
				var aEnds, bEnds []float32
				v := newView(func(*Cx) Element {
					col := Div().ID("root").SizeFull().Column().
						OnKeyDown(func(_ *Cx, e KeyEvent) bool {
							if e.Key == KeyF5 {
								step = 1
								return true
							}
							return false
						}).
						OnPointerCancel(func(*Cx, PointerEvent) bool {
							ptrCancels++
							return false
						})
					if step == 1 {
						return col.Child(Div().ID("dup"), Div().ID("dup"))
					}
					sp := Split("sp",
						Pane("a", Div().SizeFull()).Size(80).MinSize(30).OnResizeEnd(func(_ *Cx, px float32) { aEnds = append(aEnds, px) }),
						Pane("b", Div().SizeFull()).Size(80).MinSize(30).OnResizeEnd(func(_ *Cx, px float32) { bEnds = append(bEnds, px) }),
						Pane("c", Div().SizeFull()).MinSize(30),
					).Width(300).Height(80)
					return col.Child(Div().ID("wrap").Disabled(disableSplit).Child(sp))
				})
				h := headless(t, v)

				var divAPt, divBPt Point
				h.do(func() {
					h.app.OnError(func(error) {
						errs++
						h.Window().Hide()
					})
					divAPt = elementCenter(t, h.w, "root/wrap/sp/a-divider")
					divBPt = elementCenter(t, h.w, "root/wrap/sp/b-divider")

					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Type: platform.PointerTouch, PointerID: 1, X: divAPt.X, Y: divAPt.Y, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Clicks: 1})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, Type: platform.PointerTouch, PointerID: 1, X: divAPt.X + 20, Y: divAPt.Y, Buttons: platform.PointerButtonsPrimary})
					if commitPruned {
						disableSplit = true
						h.w.focusAsked = "missing-focus-target"
						h.w.invalidate(v)
						h.w.discreteInputPending = true
					} else {
						sendDiscreteKey(h.w, "f5", 0, false)
						h.w.invalidate(v)
					}
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Type: platform.PointerTouch, PointerID: 1, X: divAPt.X + 20, Y: divAPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				})
				if errs == 0 {
					t.Fatal("expected build/commit error during flush abort")
				}
				if ptrCancels != 0 || len(aEnds) != 0 {
					t.Fatalf("flush abort leaked callbacks: cancels=%d aEnds=%v", ptrCancels, aEnds)
				}

				h.do(func() {
					step = 0
					disableSplit = false
					h.Window().Activate()
					h.w.invalidate(v)
					h.w.produceFrame(true)
					divBPt = elementCenter(t, h.w, "root/wrap/sp/b-divider")
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Type: platform.PointerTouch, PointerID: 2, X: divBPt.X, Y: divBPt.Y, Button: platform.PointerButtonPrimary, Buttons: platform.PointerButtonsPrimary, Clicks: 1})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, Type: platform.PointerTouch, PointerID: 2, X: divBPt.X - 18, Y: divBPt.Y, Buttons: platform.PointerButtonsPrimary})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Type: platform.PointerTouch, PointerID: 2, X: divBPt.X - 18, Y: divBPt.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
				})
				if len(bEnds) != 1 {
					t.Fatalf("Split B remained locked after flush-abort silent reset: bEnds=%v", bEnds)
				}
				noErrors(t, h)
			})
		}
	})
}

func TestStage0CrossWebViewChordedHostCapture(t *testing.T) {
	buttonMaskFor := func(b PointerButton) PointerButtons {
		switch b {
		case PointerButtonPrimary:
			return PointerButtonsPrimary
		case PointerButtonSecondary:
			return PointerButtonsSecondary
		case PointerButtonMiddle:
			return PointerButtonsMiddle
		case PointerButtonBack:
			return PointerButtonsBack
		case PointerButtonForward:
			return PointerButtonsForward
		default:
			return 0
		}
	}

	makeSideBySide := func(t *testing.T, menuOnB bool) (*Headless, *headlessCompositedWindow, *bool, *int) {
		cw := newHeadlessCompositedWindow()
		showA := true
		scriptA := "window.__v=1;"
		showModal := false
		ctxMenus := 0
		v := newView(func(*Cx) Element {
			root := Div().ID("root").SizeFull().Padding(10).
				OnContextMenu(func(*Cx, float32, float32) { ctxMenus++ })
			row := Div().ID("row").Row().Gap(12)
			if showA {
				row.Child(WebView("wvA").Script(scriptA).Width(140).Height(120))
			}
			if menuOnB {
				row.Child(Div().ID("panelB").Width(140).Height(120).Focusable().OnContextMenu(func(*Cx, float32, float32) { ctxMenus++ }))
			} else {
				row.Child(WebView("wvB").Width(140).Height(120))
			}
			root.Child(row)
			if showModal {
				root.Child(Dialog("dlg").Title("Modal").Confirm("OK", func(*Cx) { showModal = false }))
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, verifyIncremental: true, compositedHost: cw})
		t.Cleanup(h.Close)
		_ = showA
		_ = scriptA
		_ = showModal
		return h, cw, &showModal, &ctxMenus
	}

	chordPairs := []struct {
		name             string
		first, second    PointerButton
		releaseFirstLast bool
	}{
		{"PrimaryThenSecondary_RevRel", PointerButtonPrimary, PointerButtonSecondary, true},
		{"PrimaryThenSecondary_FwdRel", PointerButtonPrimary, PointerButtonSecondary, false},
		{"PrimaryThenMiddle_RevRel", PointerButtonPrimary, PointerButtonMiddle, true},
		{"PrimaryThenMiddle_FwdRel", PointerButtonPrimary, PointerButtonMiddle, false},
		{"PrimaryThenBack_RevRel", PointerButtonPrimary, PointerButtonBack, true},
		{"PrimaryThenForward_FwdRel", PointerButtonPrimary, PointerButtonForward, false},
		{"SecondaryThenPrimary_RevRel", PointerButtonSecondary, PointerButtonPrimary, true},
		{"SecondaryThenPrimary_FwdRel", PointerButtonSecondary, PointerButtonPrimary, false},
		{"MiddleThenPrimary_RevRel", PointerButtonMiddle, PointerButtonPrimary, true},
		{"BackThenPrimary_FwdRel", PointerButtonBack, PointerButtonPrimary, false},
		{"ForwardThenPrimary_RevRel", PointerButtonForward, PointerButtonPrimary, true},
	}

	for _, tc := range chordPairs {
		t.Run(tc.name, func(t *testing.T) {
			h, cw, _, ctxMenus := makeSideBySide(t, false)
			specA, okA := h.hostSpec("root/row/wvA")
			specB, okB := h.hostSpec("root/row/wvB")
			if !okA || !okB {
				t.Fatalf("missing host specs: %v %v", okA, okB)
			}
			pA := Point{X: specA.Rect.X + 30, Y: specA.Rect.Y + 40}
			pB := Point{X: specB.Rect.X + 45, Y: specB.Rect.Y + 55}
			m1, m2 := buttonMaskFor(tc.first), buttonMaskFor(tc.second)

			h.HoverAt(pA.X, pA.Y)
			cw.pointers = nil

			// 1. First Down on A.
			h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: pA.X, Y: pA.Y, Button: tc.first, Buttons: m1})
			h.do(func() {
				p := h.w.findPointer(0)
				if p == nil || p.hostCaptureID != "root/row/wvA" || p.hostButtons != m1 {
					t.Fatalf("after first Down: ptr=%+v", p)
				}
			})

			// 2. Move onto B -> routed to A with A-local coords.
			h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: pB.X, Y: pB.Y, Buttons: m1})

			// 3. Chorded second Down over B + duplicate same-button Down over B.
			h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: pB.X, Y: pB.Y, Button: tc.second, Buttons: m1 | m2})
			h.do(func() {
				p := h.w.findPointer(0)
				if p == nil || p.hostCaptureID != "root/row/wvA" || p.hostButtons != (m1|m2) {
					t.Fatalf("after second Down: ptr=%+v", p)
				}
			})
			beforeDup := len(cw.pointers)
			h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: pB.X, Y: pB.Y, Button: tc.second, Buttons: m1 | m2})
			if len(cw.pointers) != beforeDup {
				t.Fatalf("duplicate same button emitted extra Down: %+v", cw.pointers[beforeDup:])
			}

			// 4. Release buttons in configured order.
			rel1, rel2 := tc.second, tc.first
			if !tc.releaseFirstLast {
				rel1, rel2 = tc.first, tc.second
			}
			h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: pB.X, Y: pB.Y, Button: rel1, Buttons: (m1 | m2) &^ buttonMaskFor(rel1)})
			h.do(func() {
				p := h.w.findPointer(0)
				if p == nil || p.hostCaptureID != "root/row/wvA" || p.hostButtons != buttonMaskFor(rel2) {
					t.Fatalf("after first release: ptr=%+v want remaining=%v", p, rel2)
				}
			})
			h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: pB.X, Y: pB.Y, Button: rel2})
			h.do(func() {
				if p := h.w.findPointer(0); p != nil {
					t.Fatalf("after last release pointer remained: %+v", *p)
				}
			})

			// Verify zero events to wvB, exact A-local coords, and ending A.Leave.
			for _, hp := range cw.pointers {
				if hp.id != "root/row/wvA" {
					t.Fatalf("wvB/other host unexpectedly received %+v", hp)
				}
			}
			wantLocalMove := Point{X: pB.X - specA.Rect.X, Y: pB.Y - specA.Rect.Y}
			if len(cw.pointers) != 6 ||
				cw.pointers[0].ev.Phase != platform.PointerDown || cw.pointers[0].ev.Button != platform.PointerButton(tc.first) || cw.pointers[0].ev.X != 30 || cw.pointers[0].ev.Y != 40 ||
				cw.pointers[1].ev.Phase != platform.PointerMove || cw.pointers[1].ev.X != wantLocalMove.X || cw.pointers[1].ev.Y != wantLocalMove.Y ||
				cw.pointers[2].ev.Phase != platform.PointerDown || cw.pointers[2].ev.Button != platform.PointerButton(tc.second) || cw.pointers[2].ev.X != wantLocalMove.X || cw.pointers[2].ev.Y != wantLocalMove.Y ||
				cw.pointers[3].ev.Phase != platform.PointerUp || cw.pointers[3].ev.Button != platform.PointerButton(rel1) ||
				cw.pointers[4].ev.Phase != platform.PointerUp || cw.pointers[4].ev.Button != platform.PointerButton(rel2) ||
				cw.pointers[5].ev.Phase != platform.PointerLeave {
				t.Fatalf("event sequence mismatch: %+v", cw.pointers)
			}
			if *ctxMenus != 0 || h.Focused() == "root/row/wvB" {
				t.Fatalf("side effects occurred: ctxMenus=%d focused=%q", *ctxMenus, h.Focused())
			}
			noErrors(t, h)
		})
	}

	t.Run("TargetBIsMenuAndFocusable", func(t *testing.T) {
		h, cw, _, ctxMenus := makeSideBySide(t, true)
		specA, _ := h.hostSpec("root/row/wvA")
		bb, _ := h.bounds("root/row/panelB")
		h.HoverAt(specA.Rect.X+20, specA.Rect.Y+20)
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specA.Rect.X + 20, Y: specA.Rect.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
		cw.pointers = nil

		h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Buttons: PointerButtonsPrimary})
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
		if *ctxMenus != 0 || h.Focused() == "root/row/panelB" {
			t.Fatalf("menu/focus stole chorded Down: ctxMenus=%d focused=%q", *ctxMenus, h.Focused())
		}
		if len(cw.pointers) != 2 || cw.pointers[1].ev.Phase != platform.PointerDown || cw.pointers[1].ev.Button != platform.PointerButtonSecondary {
			t.Fatalf("chorded Down over UI menu not forwarded to wvA: %+v", cw.pointers)
		}
		h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary})
		h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonPrimary})
		noErrors(t, h)
	})

	t.Run("HostACoveredByModalDuringCapture", func(t *testing.T) {
		h, cw, showModal, _ := makeSideBySide(t, false)
		specA, _ := h.hostSpec("root/row/wvA")
		specB, _ := h.hostSpec("root/row/wvB")
		h.HoverAt(specA.Rect.X+20, specA.Rect.Y+20)
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specA.Rect.X + 20, Y: specA.Rect.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
		h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Buttons: PointerButtonsPrimary})
		cw.pointers = nil

		*showModal = true
		h.nextFrame()

		cancelIdx, leaveIdx := -1, -1
		for i, hp := range cw.pointers {
			if hp.id != "root/row/wvA" {
				continue
			}
			if hp.ev.Phase == platform.PointerCancel && hp.ev.Button == platform.PointerButtonNone && hp.ev.Buttons == 0 && cancelIdx < 0 {
				cancelIdx = i
			}
			if hp.ev.Phase == platform.PointerLeave && leaveIdx < 0 {
				leaveIdx = i
			}
		}
		if cancelIdx < 0 || leaveIdx < 0 || cancelIdx > leaveIdx {
			t.Fatalf("modal cover sequence = %+v, want A.Cancel(None,0) before A.Leave", cw.pointers)
		}
		h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Button: PointerButtonPrimary})
		noErrors(t, h)
	})

	t.Run("HostADisappearsOrReplacedSameID", func(t *testing.T) {
		for _, replace := range []bool{false, true} {
			name := "Disappears"
			if replace {
				name = "ReplacedSameID"
			}
			t.Run(name, func(t *testing.T) {
				cw := newHeadlessCompositedWindow()
				showA := true
				scriptA := "window.__v=1;"
				v := newView(func(*Cx) Element {
					row := Div().ID("row").Row().Gap(10)
					if showA {
						row.Child(WebView("wvA").Script(scriptA).Width(140).Height(120))
					}
					row.Child(WebView("wvB").Width(140).Height(120))
					return Div().ID("root").SizeFull().Padding(10).Child(row)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, verifyIncremental: true, compositedHost: cw})
				defer h.Close()

				specA, _ := h.hostSpec("root/row/wvA")
				specB, _ := h.hostSpec("root/row/wvB")
				h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specA.Rect.X + 20, Y: specA.Rect.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
				cw.pointers = nil

				if replace {
					scriptA = "window.__v=2;"
				} else {
					showA = false
				}
				h.nextFrame()
				if replace {
					// Same-ID replacement drops old host capture without forwarding Cancel/Leave to the new instance.
					for _, hp := range cw.pointers {
						if hp.id == "root/row/wvA" {
							t.Fatalf("new wvA instance received old instance event: %+v", hp)
						}
					}
				} else {
					if len(cw.pointers) == 0 || cw.pointers[0].id != "root/row/wvA" || cw.pointers[0].ev.Phase != platform.PointerCancel {
						t.Fatalf("absent wvA expected cancel before cleanup, got %+v", cw.pointers)
					}
				}
				cw.pointers = nil
				specB, _ = h.hostSpec("root/row/wvB")
				h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
				if len(cw.pointers) != 1 || cw.pointers[0].id != "root/row/wvB" || cw.pointers[0].ev.Phase != platform.PointerDown {
					t.Fatalf("after old host invalidation expected fresh arbitration onto wvB, got %+v", cw.pointers)
				}
				h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary})
				h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Button: PointerButtonPrimary})
				noErrors(t, h)
			})
		}
	})

	t.Run("WindowLeaveDuringCaptureDefersHostLeave", func(t *testing.T) {
		h, cw, _, _ := makeSideBySide(t, false)
		specA, _ := h.hostSpec("root/row/wvA")
		h.HoverAt(specA.Rect.X+20, specA.Rect.Y+20)
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specA.Rect.X + 20, Y: specA.Rect.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
		cw.pointers = nil

		h.LeaveWindow()
		if len(cw.pointers) != 0 {
			t.Fatalf("window Leave sent premature HostLeave while capture held: %+v", cw.pointers)
		}

		// Releasing outside the window delivers Up followed by Leave cleanly.
		h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: -20, Y: -20, Button: PointerButtonPrimary})
		if len(cw.pointers) != 2 || cw.pointers[0].ev.Phase != platform.PointerUp || cw.pointers[1].ev.Phase != platform.PointerLeave {
			t.Fatalf("post-window-leave release sequence = %+v, want [Up Leave]", cw.pointers)
		}
		noErrors(t, h)
	})

	t.Run("HostCallbackReentersHide", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		hw := &stage0PlatHookWindow{headlessCompositedWindow: cw}
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Padding(10).Row().Gap(10).Child(
				WebView("wvA").Width(140).Height(120),
				WebView("wvB").Width(140).Height(120),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 200, verifyIncremental: true, compositedHost: cw})
		defer h.Close()

		cancels := 0
		hw.onHostPointer = func(id string, ev platform.PointerEvent) {
			if ev.Phase == platform.PointerDown && ev.Button == platform.PointerButtonSecondary {
				h.Window().Hide()
			}
			if ev.Phase == platform.PointerCancel {
				cancels++
			}
		}
		h.do(func() { h.w.plat = hw })
		defer h.do(func() { h.w.plat = nil })

		specA, _ := h.hostSpec("root/wvA")
		specB, _ := h.hostSpec("root/wvB")
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specA.Rect.X + 20, Y: specA.Rect.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
		cw.pointers = nil
		h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: specB.Rect.X + 20, Y: specB.Rect.Y + 20, Button: PointerButtonSecondary, Buttons: PointerButtonsPrimary | PointerButtonsSecondary})
		if cancels != 1 {
			t.Fatalf("reentrant Hide from host callback cancels = %d, want 1", cancels)
		}
		h.do(func() {
			if len(h.w.pointers) != 0 || h.w.activeHostCaptureID() != "" {
				t.Fatalf("stale state remained: ptrs=%+v host=%q", h.w.pointers, h.w.activeHostCaptureID())
			}
		})
		noErrors(t, h)
	})
}

func TestStage0PaintOnlyRepaintPreservesExplicitHoverAndTooltip(t *testing.T) {
	var aEnters, aLeaves, bEnters, bLeaves int
	var paintVal Value[Color]
	paintVal.Set(RGB(0x202020))

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").SizeFull().Row().Gap(10).Padding(10).Child(
			Div().ID("a").Size(90).
				BackgroundFrom(&paintVal).
				OnPointerEnter(func(*Cx, PointerEvent) { aEnters++ }).
				OnPointerLeave(func(*Cx, PointerEvent) { aLeaves++ }).
				OnPointerDown(func(cx *Cx, e PointerEvent) bool {
					if e.Button == PointerButtonPrimary {
						cx.CapturePointer("root/a", e.PointerID)
					}
					return true
				}),
			Div().ID("b").Size(90).Tooltip("b tip").
				OnPointerEnter(func(*Cx, PointerEvent) { bEnters++ }).
				OnPointerLeave(func(*Cx, PointerEvent) { bLeaves++ }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
	defer h.Close()

	ab, _ := h.bounds("root/a")
	bb, _ := h.bounds("root/b")

	h.HoverAt(ab.X+20, ab.Y+20)
	h.SendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, X: ab.X + 20, Y: ab.Y + 20, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary})
	h.SendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Buttons: PointerButtonsPrimary})

	var repainted bool
	var tipCandidate string
	var hoverChain []string
	h.do(func() {
		paintVal.Set(RGB(0x404040))
		h.w.produceFrame(true)
		repainted = h.w.presented != nil && h.w.presented.repainted
		tipCandidate = h.w.tipCandidate
		hoverChain = slices.Clone(h.w.hoverChain)
	})
	if !repainted {
		t.Fatal("expected presented.repainted == true on BackgroundFrom color change")
	}
	if aEnters != 1 || aLeaves != 0 || bEnters != 0 || bLeaves != 0 ||
		tipCandidate == "root/b" || len(hoverChain) == 0 || hoverChain[0] != "root/a" {
		t.Fatalf("paint-only repaint disrupted explicit hover: a=(%d,%d) b=(%d,%d) tip=%q chain=%v",
			aEnters, aLeaves, bEnters, bLeaves, tipCandidate, hoverChain)
	}
	h.SendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, X: bb.X + 20, Y: bb.Y + 20, Button: PointerButtonPrimary})
	noErrors(t, h)
}

func TestStage0TouchTitleBarDragPreservesMouseHoverAndTooltip(t *testing.T) {
	tb := &headlessTitleBar{}
	var aEnters, aLeaves int
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().SizeFull().Child(
			Div().ID("bar").Height(32).MovesWindow(),
			Div().ID("a").Width(120).Height(80).Tooltip("A tooltip").
				OnPointerEnter(func(*Cx, PointerEvent) { aEnters++ }).
				OnPointerLeave(func(*Cx, PointerEvent) { aLeaves++ }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{
		Width: 300, Height: 200, ManualClock: true, verifyIncremental: true,
		TitleBar: TitleBarOverlay, TitleBarArea: TitleBarArea{Height: 32}, titleBar: tb,
	})
	defer h.Close()

	ab, _ := h.bounds("root/a")
	mousePt := Point{X: ab.X + 25, Y: ab.Y + 25}
	h.HoverAt(mousePt.X, mousePt.Y)

	var beforeChain []string
	var beforeSnap pointerSnapshot
	var beforePos Point
	var beforeTip string
	var hadCancel bool
	h.do(func() {
		beforeChain = slices.Clone(h.w.hoverChain)
		beforeSnap = h.w.hoverSnap
		beforePos = h.w.pointerPos
		beforeTip = h.w.tipCandidate
		hadCancel = h.w.tipCancel != nil
	})
	if len(beforeChain) == 0 || beforeChain[0] != "root/a" || beforeTip != "root/a" || !hadCancel {
		t.Fatalf("mouse hover/tooltip precondition failed: chain=%v tip=%q cancel=%v", beforeChain, beforeTip, hadCancel)
	}

	h.TouchDown(1, 50, 10)
	h.TouchMove(1, 90, 10)
	if tb.moves != 1 {
		t.Fatalf("tb.moves = %d, want 1", tb.moves)
	}

	var afterChain []string
	var afterSnap pointerSnapshot
	var afterPos Point
	var afterTip string
	var stillCancel bool
	h.do(func() {
		afterChain = slices.Clone(h.w.hoverChain)
		afterSnap = h.w.hoverSnap
		afterPos = h.w.pointerPos
		afterTip = h.w.tipCandidate
		stillCancel = h.w.tipCancel != nil
	})
	if !slices.Equal(afterChain, beforeChain) || afterPos != beforePos ||
		afterSnap != beforeSnap || afterTip != beforeTip || !stillCancel ||
		aEnters != 1 || aLeaves != 0 {
		t.Fatalf("touch title-bar drag polluted mouse hover/tooltip: chain=%v pos=%v->%v tip=%q->%q timer=%v enters=%d leaves=%d",
			afterChain, beforePos, afterPos, beforeTip, afterTip, stillCancel, aEnters, aLeaves)
	}

	h.Advance(tooltipDelay)
	h.do(func() {
		if h.w.tooltip != "root/a" {
			t.Fatalf("mouse tooltip cancelled by touch title-bar drag: tooltip=%q", h.w.tooltip)
		}
	})
	h.TouchUp(1, 90, 10)
	noErrors(t, h)
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}
