package dev_test

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessHitTest(t *testing.T) {
	t.Parallel()

	var nilHeadless *dev.Headless
	if id, ok := nilHeadless.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("nil Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}
	var zeroHeadless dev.Headless
	if id, ok := zeroHeadless.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("zero Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}

	empty := dev.NewHeadless(nil, dev.WithSize(100, 100))
	defer empty.Close()
	if id, ok := empty.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("empty Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}

	childRef := core.NewRef()
	ghostRef := core.NewRef()
	disRef := core.NewRef()
	rootRef := core.NewRef()

	root := core.Div(
		core.Div(
			core.Func(func(*core.Cx) core.Element {
				return core.Div().Ref(childRef).Style(core.NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build())
			}),
		).Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(80).OverflowHidden().Radius(20).Build()),
		core.Div().Ref(ghostRef).Style(core.NewStyle().Absolute().Left(110).Top(10).Width(40).Height(40).Opacity(0).Build()),
		core.Div().Ref(disRef).Style(core.NewStyle().Absolute().Left(110).Top(60).Width(40).Height(40).Build()).Disabled(true),
		core.Func(func(*core.Cx) core.Element { return nil }),
	).Ref(rootRef).Style(core.NewStyle().Width(200).Height(150).Build())

	h := dev.NewHeadless(root, dev.WithSize(200, 150))
	defer h.Close()

	// Rounded clip corner misses child and hits root; interior hits visual child inside Func host.
	if id, ok := h.HitTest(core.Point{X: 11, Y: 11}); !ok || id != rootRef.NodeID() {
		t.Fatalf("corner HitTest = (%d, %v), want root (%d, true)", id, ok, rootRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 50, Y: 50}); !ok || id != childRef.NodeID() {
		t.Fatalf("interior HitTest = (%d, %v), want child (%d, true)", id, ok, childRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 130, Y: 30}); !ok || id != ghostRef.NodeID() {
		t.Fatalf("opacity 0 HitTest = (%d, %v), want ghost (%d, true)", id, ok, ghostRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 130, Y: 80}); !ok || id != disRef.NodeID() {
		t.Fatalf("disabled HitTest = (%d, %v), want disabled (%d, true)", id, ok, disRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 250, Y: 50}); id != 0 || ok {
		t.Fatalf("out-of-viewport HitTest = (%d, %v), want (0, false)", id, ok)
	}
	for _, pt := range []core.Point{
		{X: float32(math.NaN()), Y: 50},
		{X: 50, Y: float32(math.NaN())},
		{X: float32(math.Inf(1)), Y: 50},
		{X: 50, Y: float32(math.Inf(-1))},
	} {
		if id, ok := h.HitTest(pt); id != 0 || ok {
			t.Fatalf("non-finite HitTest(%+v) = (%d, %v), want (0, false)", pt, id, ok)
		}
	}

	h.Close()
	if id, ok := h.HitTest(core.Point{X: 50, Y: 50}); id != 0 || ok {
		t.Fatalf("closed Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}
}

func TestHeadlessPointerDrivers(t *testing.T) {
	t.Parallel()

	// Table-driven nil, zero-value, and closed guards across all 9 methods.
	var nilHeadless *dev.Headless
	var zeroHeadless dev.Headless
	closedHeadless := dev.NewHeadless(core.Div().ID("btn"), dev.WithSize(100, 100))
	closedHeadless.Close()
	for _, tc := range []struct {
		name string
		h    *dev.Headless
	}{
		{name: "nil", h: nilHeadless},
		{name: "zero", h: &zeroHeadless},
		{name: "closed", h: closedHeadless},
	} {
		t.Run("guard_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tc.h.SendPointer(core.PointerEvent{Phase: core.PointerMove})
			tc.h.ClickAt(core.Point{X: 10, Y: 10})
			tc.h.LeaveWindow()
			tc.h.SetWindowActive(false)
			if err := tc.h.Click("btn"); err == nil {
				t.Fatalf("%s Click must return error", tc.name)
			}
			if err := tc.h.ClickPath("btn"); err == nil {
				t.Fatalf("%s ClickPath must return error", tc.name)
			}
			if err := tc.h.DoubleClick("btn"); err == nil {
				t.Fatalf("%s DoubleClick must return error", tc.name)
			}
			if err := tc.h.Hover("btn"); err == nil {
				t.Fatalf("%s Hover must return error", tc.name)
			}
			if err := tc.h.HoverPath("btn"); err == nil {
				t.Fatalf("%s HoverPath must return error", tc.name)
			}
		})
	}

	clicks := 0
	dbls := 0
	capLost := 0
	var events []core.PointerEvent
	btnRef := core.NewRef()
	root := core.Div(
		core.Div().ID("btn").Ref(btnRef).Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Build()).
			OnClick(func(*core.Cx) { clicks++ }).
			OnDoubleClick(func(*core.Cx) { dbls++ }).
			OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
				events = append(events, ev)
				if ev.Phase == core.PointerDown && ev.Type == core.PointerMouse && ev.Button == core.PointerButtonPrimary && ev.Modifiers == core.ModifierCommand {
					cx.CapturePointer(btnRef.NodeID(), ev.PointerID, func(*core.Cx) { capLost++ })
				}
				return false
			}),
		core.Div().ID("hidden").Style(core.NewStyle().Absolute().Left(10).Top(60).Width(80).Height(40).Hidden(true).Build()),
		core.Div(
			core.Div().ID("clipped").Style(core.NewStyle().Absolute().Left(200).Top(200).Width(40).Height(40).Build()),
		).Style(core.NewStyle().Absolute().Left(100).Top(10).Width(40).Height(40).OverflowHidden().Build()),
	).Style(core.NewStyle().Width(200).Height(150).Build())

	h := dev.NewHeadless(root, dev.WithSize(200, 150), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	t.Cleanup(h.Close)

	// SendPointer must not auto-run Frame().
	c0 := h.Counters()
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: 20, Y: 20}})
	if c1 := h.Counters(); c1 != c0 {
		t.Fatalf("SendPointer ran frame: %+v -> %+v", c0, c1)
	}
	// Invalid enums rejected cleanly.
	events = nil
	h.SendPointer(core.PointerEvent{Phase: core.PointerPhase(99), Type: core.PointerMouse, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerType(99), Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Button: core.PointerButton(99), Position: core.Point{X: 20, Y: 20}})
	// PointerEnter is rejected by core normalization while exercising bridge mapping.
	h.SendPointer(core.PointerEvent{Phase: core.PointerEnter, Type: core.PointerMouse, Position: core.Point{X: 20, Y: 20}})
	if len(events) != 0 {
		t.Fatalf("invalid enums delivered events: %+v", events)
	}

	// Clipped-out visible target hits visibleTargetCenter error across all 5 lookup methods without Frame().
	clippedInfo, err := dev.Inspect(h, "clipped")
	if err != nil {
		t.Fatalf("Inspect(clipped): %v", err)
	}
	if clippedInfo.Hidden || clippedInfo.VisibleRect.Width != 0 {
		t.Fatalf("expected visible-but-clipped target, got %+v", clippedInfo)
	}
	cBefore := h.Counters()
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"Click", func() error { return h.Click("clipped") }},
		{"ClickPath", func() error { return h.ClickPath(clippedInfo.Path) }},
		{"DoubleClick", func() error { return h.DoubleClick("clipped") }},
		{"Hover", func() error { return h.Hover("clipped") }},
		{"HoverPath", func() error { return h.HoverPath(clippedInfo.Path) }},
	} {
		err := tc.fn()
		if err == nil || !strings.Contains(err.Error(), "not visible") {
			t.Fatalf("%s(clipped) = %v, want error containing 'not visible'", tc.name, err)
		}
	}
	if cAfter := h.Counters(); cAfter != cBefore {
		t.Fatalf("failing target lookup ran frame: %+v -> %+v", cBefore, cAfter)
	}

	// Forward bridge coverage: Touch, Pen, all 5 buttons, all 5 Buttons bits, all 4 Modifiers.
	allBtns := core.PointerButtonsPrimary | core.PointerButtonsSecondary | core.PointerButtonsMiddle | core.PointerButtonsBack | core.PointerButtonsForward
	allMods := core.ModifierShift | core.ModifierControl | core.ModifierAlt | core.ModifierCommand
	pos := core.Point{X: 30, Y: 30}
	events = nil
	cBridge0 := h.Counters()
	buttons := []core.PointerButton{
		core.PointerButtonPrimary,
		core.PointerButtonSecondary,
		core.PointerButtonMiddle,
		core.PointerButtonBack,
		core.PointerButtonForward,
	}
	for _, b := range buttons {
		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: b, Buttons: allBtns, Modifiers: allMods, Position: pos})
	}
	var lastDown core.PointerEvent
	for _, ev := range events {
		if ev.Phase == core.PointerDown {
			lastDown = ev
		}
	}
	if lastDown.Buttons != allBtns || lastDown.Modifiers != allMods {
		t.Fatalf("bridge forward mask mismatch: buttons=%#x mods=%#x, want %#x/%#x", lastDown.Buttons, lastDown.Modifiers, allBtns, allMods)
	}
	for _, b := range buttons {
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: b, Position: pos})
	}
	events = nil
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 1, Position: pos})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 1, Position: pos})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerPen, PointerID: 2, Position: pos})
	var sawTouch, sawPen bool
	for _, ev := range events {
		if ev.Type == core.PointerTouch {
			sawTouch = true
		}
		if ev.Type == core.PointerPen {
			sawPen = true
		}
	}
	if !sawTouch || !sawPen {
		t.Fatalf("expected Touch and Pen through bridge: touch=%v pen=%v", sawTouch, sawPen)
	}
	if cBridge1 := h.Counters(); cBridge1 != cBridge0 {
		t.Fatalf("SendPointer batch ran frame: %+v -> %+v", cBridge0, cBridge1)
	}

	// Individual driver checks with isolated counters.
	info, err := dev.Inspect(h, "btn")
	if err != nil {
		t.Fatalf("Inspect(btn): %v", err)
	}
	h.LeaveWindow()
	if err := h.Hover("btn"); err != nil {
		t.Fatalf("Hover(btn): %v", err)
	}
	h.LeaveWindow()
	if err := h.HoverPath(info.Path); err != nil {
		t.Fatalf("HoverPath: %v", err)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.Click("btn"); err != nil {
		t.Fatalf("Click(btn): %v", err)
	}
	if clicks != 1 || dbls != 0 {
		t.Fatalf("Click(btn): clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.ClickPath(info.Path); err != nil {
		t.Fatalf("ClickPath: %v", err)
	}
	if clicks != 1 || dbls != 0 {
		t.Fatalf("ClickPath: clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	h.ClickAt(core.Point{X: 30, Y: 30})
	if clicks != 1 || dbls != 0 {
		t.Fatalf("ClickAt: clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.DoubleClick("btn"); err != nil {
		t.Fatalf("DoubleClick(btn): %v", err)
	}
	if clicks != 2 || dbls != 1 {
		t.Fatalf("DoubleClick(btn): clicks=%d dbls=%d, want 2/1", clicks, dbls)
	}

	// SetWindowActive(false) retires active capture synchronously without running Frame().
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Modifiers: core.ModifierCommand, Position: pos})
	cAct0 := h.Counters()
	h.SetWindowActive(false)
	if capLost != 1 {
		t.Fatalf("SetWindowActive(false) capLost = %d, want 1", capLost)
	}
	if cAct1 := h.Counters(); cAct1 != cAct0 {
		t.Fatalf("SetWindowActive(false) ran frame: %+v -> %+v", cAct0, cAct1)
	}
	h.SetWindowActive(true)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestHeadlessDragAndRightClick(t *testing.T) {
	t.Parallel()

	// Nil, zero-value, and closed guards across all 4 new methods.
	var nilHeadless *dev.Headless
	var zeroHeadless dev.Headless
	closedHeadless := dev.NewHeadless(core.Div().ID("target"), dev.WithSize(100, 100))
	closedHeadless.Close()
	for _, tc := range []struct {
		name string
		h    *dev.Headless
	}{
		{name: "nil", h: nilHeadless},
		{name: "zero", h: &zeroHeadless},
		{name: "closed", h: closedHeadless},
	} {
		t.Run("guard_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tc.h.RightClickAt(core.Point{X: 10, Y: 10})
			tc.h.Drag(core.Point{X: 10, Y: 10}, core.Point{X: 40, Y: 10}, 3)
			if err := tc.h.RightClick("target"); err == nil {
				t.Fatalf("%s RightClick must return error", tc.name)
			}
			if err := tc.h.RightClickPath("target"); err == nil {
				t.Fatalf("%s RightClickPath must return error", tc.name)
			}
		})
	}

	var dragEvents []core.DragEvent
	var menuEvents []core.ContextMenuEvent
	var ptrPhases []core.PointerPhase
	var clicks int
	var capLost int
	frameTick := core.NewState(0)
	targetRef := core.NewRef()
	root := core.Func(func(cx *core.Cx) core.Element {
		_ = frameTick.Get(cx)
		return core.Div(
			core.Div().ID("target").Ref(targetRef).
				Style(core.NewStyle().Absolute().Left(10).Top(10).Width(100).Height(60).Build()).
				OnClick(func(*core.Cx) { clicks++ }).
				OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
					ptrPhases = append(ptrPhases, ev.Phase)
					if ev.Phase == core.PointerDown && ev.Modifiers == core.ModifierCommand {
						cx.CapturePointer(targetRef.NodeID(), ev.PointerID, func(*core.Cx) { capLost++ })
					}
					return false
				}).
				OnDrag(func(_ *core.Cx, ev core.DragEvent) {
					dragEvents = append(dragEvents, ev)
					if ev.Phase == core.DragEnd {
						frameTick.Set(frameTick.Peek() + 1)
					}
				}).
				OnContextMenu(func(_ *core.Cx, ev core.ContextMenuEvent) bool {
					menuEvents = append(menuEvents, ev)
					frameTick.Set(frameTick.Peek() + 1)
					return true
				}),
			core.Div(
				core.Div().ID("clipped").Style(core.NewStyle().Absolute().Left(200).Top(200).Width(40).Height(40).Build()),
			).Style(core.NewStyle().Absolute().Left(130).Top(10).Width(40).Height(40).OverflowHidden().Build()),
		).Style(core.NewStyle().Width(200).Height(120).Build())
	})

	h := dev.NewHeadless(root, dev.WithSize(200, 120), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	t.Cleanup(h.Close)

	// Clipped targets return "not visible" without advancing frame counters.
	clippedInfo, err := dev.Inspect(h, "clipped")
	if err != nil {
		t.Fatalf("Inspect(clipped): %v", err)
	}
	c0 := h.Counters()
	if err := h.RightClick("clipped"); err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("RightClick(clipped) = %v, want 'not visible'", err)
	}
	if err := h.RightClickPath(clippedInfo.Path); err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("RightClickPath(clipped) = %v, want 'not visible'", err)
	}
	if c1 := h.Counters(); c1 != c0 {
		t.Fatalf("failing RightClick ran frame: %+v -> %+v", c0, c1)
	}

	// Drag with steps <= 0 clamps to 1 step and runs one frame.
	cDrag0 := h.Counters()
	h.Drag(core.Point{X: 20, Y: 20}, core.Point{X: 50, Y: 20}, 0)
	if len(dragEvents) != 3 || dragEvents[0].Phase != core.DragStart || dragEvents[1].Phase != core.DragMove || dragEvents[2].Phase != core.DragEnd {
		t.Fatalf("Drag(steps=0) events = %+v", dragEvents)
	}
	if cDrag1 := h.Counters(); cDrag1.Renders != cDrag0.Renders+1 {
		t.Fatalf("Drag(steps=0) renders = %d -> %d", cDrag0.Renders, cDrag1.Renders)
	}

	// Drag with steps = 5 verifies Translation and ΣDelta tolerance <= 1e-4.
	dragEvents = nil
	clicks = 0
	from := core.Point{X: 20, Y: 20}
	to := core.Point{X: 83, Y: 57}
	h.Drag(from, to, 5)
	if clicks != 0 || len(dragEvents) != 7 || dragEvents[0].Phase != core.DragStart || dragEvents[len(dragEvents)-1].Phase != core.DragEnd {
		t.Fatalf("Drag(steps=5) clicks=%d events=%+v", clicks, dragEvents)
	}
	var sumDelta core.Point
	for i, ev := range dragEvents {
		sumDelta = sumDelta.Add(ev.Delta)
		wantTrans := ev.Position.Sub(from)
		if ev.Translation != wantTrans {
			t.Fatalf("ev[%d].Translation = %+v, want %+v", i, ev.Translation, wantTrans)
		}
		if math.Abs(float64(sumDelta.X-ev.Translation.X)) > 1e-4 || math.Abs(float64(sumDelta.Y-ev.Translation.Y)) > 1e-4 {
			t.Fatalf("ev[%d] sumDelta=%+v diverges from Translation=%+v", i, sumDelta, ev.Translation)
		}
	}

	// Dead-zone Drag clicks without emitting Drag* events.
	dragEvents = nil
	clicks = 0
	h.Drag(core.Point{X: 20, Y: 20}, core.Point{X: 22, Y: 22}, 2)
	if len(dragEvents) != 0 || clicks != 1 {
		t.Fatalf("dead-zone Drag: events=%d clicks=%d, want 0/1", len(dragEvents), clicks)
	}

	// RightClick, RightClickPath, and RightClickAt deliver ContextMenuPointer with AnchorRect and swallow ghost Up.
	info, err := dev.Inspect(h, "target")
	if err != nil {
		t.Fatalf("Inspect(target): %v", err)
	}
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"RightClick", func() error { return h.RightClick("target") }},
		{"RightClickPath", func() error { return h.RightClickPath(info.Path) }},
		{"RightClickAt", func() error { h.RightClickAt(core.Point{X: 30, Y: 30}); return nil }},
	} {
		menuEvents = nil
		ptrPhases = nil
		cBefore := h.Counters()
		if err := tc.fn(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(menuEvents) != 1 || menuEvents[0].Source != core.ContextMenuPointer || menuEvents[0].AnchorNode != targetRef.NodeID() || menuEvents[0].AnchorRect != (core.Rect{X: 10, Y: 10, Width: 100, Height: 60}) {
			t.Fatalf("%s menuEvents = %+v", tc.name, menuEvents)
		}
		if slices.Contains(ptrPhases, core.PointerUp) || !slices.Contains(ptrPhases, core.PointerCancel) {
			t.Fatalf("%s ptrPhases = %v, want Cancel and no ghost Up", tc.name, ptrPhases)
		}
		if cAfter := h.Counters(); cAfter.Renders != cBefore.Renders+1 {
			t.Fatalf("%s renders = %d -> %d", tc.name, cBefore.Renders, cAfter.Renders)
		}
	}

	// M1.3a-2a R1 P2-2: SendPointer(PointerCancel) actually delivers PointerCancel, onLost, and DragCancel.
	dragEvents = nil
	ptrPhases = nil
	capLost = 0
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: 40, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID})
	if len(dragEvents) != 3 || dragEvents[2].Phase != core.DragCancel || !slices.Contains(ptrPhases, core.PointerCancel) {
		t.Fatalf("PointerCancel under active drag: drag=%+v ptr=%v", dragEvents, ptrPhases)
	}

	ptrPhases = nil
	capLost = 0
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Modifiers: core.ModifierCommand, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerCancel, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary})
	if !slices.Contains(ptrPhases, core.PointerCancel) || capLost != 1 {
		t.Fatalf("PointerCancel under active capture: ptr=%v capLost=%d", ptrPhases, capLost)
	}
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestHeadlessQueueFlushAndOverflow(t *testing.T) {
	t.Parallel()

	// 1. Same-tick SendPointer clicks flush logically without painting until Frame().
	clicks := core.NewState(0)
	var seen []int
	root := core.Func(func(cx *core.Cx) core.Element {
		v := clicks.Get(cx)
		return core.Div().ID("btn").Style(core.NewStyle().Width(100).Height(60).Build()).
			OnClick(func(*core.Cx) {
				seen = append(seen, v)
				clicks.Set(v + 1)
			})
	})
	h := dev.NewHeadless(root, dev.WithSize(160, 100), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	defer h.Close()
	c0 := h.Counters()
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	c1 := h.Counters()
	if !slices.Equal(seen, []int{0, 1}) || c1.Renders != c0.Renders+1 || c1.Paints != c0.Paints {
		t.Fatalf("same-tick clicks: seen=%v counters %+v -> %+v", seen, c0, c1)
	}
	h.Frame()
	if c2 := h.Counters(); c2.Paints != c1.Paints+1 {
		t.Fatalf("expected Frame repaint: %+v -> %+v", c1, c2)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("same-tick clicks VerifyIncremental: %v", err)
	}

	// 2. Same-tick right-click popup swallows ghost Secondary Up, then Primary hits popup.
	open := core.NewState(false)
	popupClicks := 0
	ghostUps := 0
	popupRoot := core.Func(func(cx *core.Cx) core.Element {
		var popup core.Element
		if open.Get(cx) {
			popup = core.Div().ID("popup").Style(core.NewStyle().Absolute().Left(0).Top(0).Width(100).Height(100).Build()).
				OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
					if ev.Phase == core.PointerUp && ev.Button == core.PointerButtonSecondary {
						ghostUps++
					}
					return false
				}).
				OnClick(func(*core.Cx) { popupClicks++ })
		}
		return core.Div(
			core.Div().ID("bg").Style(core.NewStyle().Width(100).Height(100).Build()).
				OnContextMenu(func(*core.Cx, core.ContextMenuEvent) bool {
					open.Set(true)
					return true
				}),
			popup,
		).Style(core.NewStyle().Width(100).Height(100).Build())
	})
	hp := dev.NewHeadless(popupRoot, dev.WithSize(100, 100), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	defer hp.Close()
	hp.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: core.Point{X: 20, Y: 20}})
	hp.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonSecondary, Position: core.Point{X: 20, Y: 20}})
	hp.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	hp.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 20, Y: 20}})
	if ghostUps != 0 || popupClicks != 1 {
		t.Fatalf("popup right-click: ghostUps=%d popupClicks=%d, want 0/1", ghostUps, popupClicks)
	}
	hp.Frame()
	if err := hp.VerifyIncremental(); err != nil {
		t.Fatalf("popup right-click VerifyIncremental: %v", err)
	}

	// 3. Callback flooding 1025 SendPointer events records overflow diagnostic preserved across Close().
	var ho *dev.Headless
	ho = dev.NewHeadless(core.Div().Style(core.NewStyle().Width(100).Height(100).Build()).
		OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
			if ev.Phase == core.PointerDown {
				for i := range 1025 {
					mod := core.ModifierNone
					if i%2 == 1 {
						mod = core.ModifierShift
					}
					ho.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Modifiers: mod, Position: core.Point{X: float32(i % 50), Y: 10}})
				}
			}
			return true
		}), dev.WithSize(100, 100), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	ho.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Position: core.Point{X: 10, Y: 10}})
	ho.Close()
	errs := ho.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "overflow") {
		t.Fatalf("closed overflow Errors() = %v, want single overflow error", errs)
	}
}

type chainStepComp struct {
	state *core.State[int]
	next  int
}

func (*chainStepComp) Build(*core.Cx) core.Element {
	return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
}

func (c *chainStepComp) OnMount(*core.Cx) {
	c.state.Set(c.next)
}

func TestHeadlessPointerHighLevelGesturesSettleMultiRound(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		trigger func(h *dev.Headless, path string) error
	}{
		{name: "ClickAt", trigger: func(h *dev.Headless, _ string) error { h.ClickAt(core.Point{X: 30, Y: 30}); return nil }},
		{name: "RightClickAt", trigger: func(h *dev.Headless, _ string) error { h.RightClickAt(core.Point{X: 30, Y: 30}); return nil }},
		{name: "Drag", trigger: func(h *dev.Headless, _ string) error {
			h.Drag(core.Point{X: 20, Y: 20}, core.Point{X: 60, Y: 20}, 2)
			return nil
		}},
		{name: "DoubleClick", trigger: func(h *dev.Headless, _ string) error { return h.DoubleClick("tgt") }},
		{name: "Hover", trigger: func(h *dev.Headless, _ string) error { return h.Hover("tgt") }},
		{name: "HoverPath", trigger: func(h *dev.Headless, path string) error { return h.HoverPath(path) }},
		{name: "LeaveWindow", trigger: func(h *dev.Headless, _ string) error { h.LeaveWindow(); return nil }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stage := core.NewState(0)
			armed := tc.name != "LeaveWindow"
			startChain := func() {
				if armed && stage.Peek() == 0 {
					stage.Set(1)
				}
			}
			root := core.Func(func(cx *core.Cx) core.Element {
				s := stage.Get(cx)
				var step core.Element
				switch s {
				case 1:
					step = core.Keyed("s1", core.Mount(func(*core.InitContext) *chainStepComp { return &chainStepComp{state: stage, next: 2} }))
				case 2:
					step = core.Keyed("s2", core.Mount(func(*core.InitContext) *chainStepComp { return &chainStepComp{state: stage, next: 3} }))
				}
				return core.Div(
					core.Div().ID("tgt").
						Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(50).Build()).
						OnClick(func(*core.Cx) { startChain() }).
						OnDoubleClick(func(*core.Cx) { startChain() }).
						OnContextMenu(func(*core.Cx, core.ContextMenuEvent) bool { startChain(); return true }).
						OnDrag(func(_ *core.Cx, ev core.DragEvent) {
							if ev.Phase == core.DragEnd {
								startChain()
							}
						}).
						OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
							if ev.Phase == core.PointerMove && (tc.name == "Hover" || tc.name == "HoverPath") {
								startChain()
							}
							if ev.Phase == core.PointerLeave && tc.name == "LeaveWindow" {
								startChain()
							}
							return false
						}),
					step,
				).Style(core.NewStyle().Width(120).Height(80).Build())
			})
			h := dev.NewHeadless(root, dev.WithSize(120, 80), dev.WithManualClock())
			defer h.Close()
			info, err := dev.Inspect(h, "tgt")
			if err != nil {
				t.Fatalf("Inspect(tgt): %v", err)
			}
			if tc.name == "LeaveWindow" {
				if err := h.Hover("tgt"); err != nil {
					t.Fatalf("prep Hover: %v", err)
				}
				armed = true
				h.LeaveWindow()
			} else if err := tc.trigger(h, info.Path); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got := stage.Peek(); got != 3 {
				t.Fatalf("%s did not fully settle multi-round chain: stage=%d, want 3", tc.name, got)
			}
			cAfter := h.Counters()
			h.Settle()
			if h.Counters() != cAfter {
				t.Fatalf("%s left unsettled work: %+v -> %+v", tc.name, cAfter, h.Counters())
			}
		})
	}
}
