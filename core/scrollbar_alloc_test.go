//go:build !ambi_dev && !race

package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestScrollbarDragHoverAndFadeZeroAllocs(t *testing.T) {
	// 1. Steady-state scrollbar hover enter/leave + repaint = 0 allocs/op.
	ctrl := NewScrollController()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			Child:      Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
		Width:                150,
		Height:               150,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	// Warm double-buffered scenes, presented snapshots, and hover state.
	for range 3 {
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 20))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
		hc.Frame()
	}
	hoverToggle := false
	hoverAllocs := testing.AllocsPerRun(100, func() {
		hoverToggle = !hoverToggle
		if hoverToggle {
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 20))
		} else {
			hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 20, 20))
		}
		hc.Frame()
	})
	if hoverAllocs != 0 {
		t.Fatalf("scrollbar hover enter/leave steady frame allocated %v allocs/op, want 0", hoverAllocs)
	}

	// 2. Steady-state scrollbar thumb drag PointerMove + Frame = 0 allocs/op.
	hc.win.sendPointer(mouseEv(PointerDown, PointerButtonPrimary, 95, 10))
	for range 3 {
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 30))
		hc.Frame()
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, 50))
		hc.Frame()
	}
	dragToggle := false
	dragAllocs := testing.AllocsPerRun(100, func() {
		dragToggle = !dragToggle
		y := float32(30)
		if dragToggle {
			y = 50
		}
		hc.win.sendPointer(mouseEv(PointerMove, PointerButtonNone, 95, y))
		hc.Frame()
	})
	hc.win.sendPointer(mouseEv(PointerUp, PointerButtonPrimary, 95, 30))
	hc.Frame()
	if dragAllocs != 0 {
		t.Fatalf("scrollbar thumb drag steady frame allocated %v allocs/op, want 0", dragAllocs)
	}

	// 3. Steady-state auto-hide FadeOut + internalTimerScrollbar re-arming under ManualClock = 0 allocs/op.
	hcFade := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
		Width:                150,
		Height:               150,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hcFade.Close)
	longSlow := LightTheme()
	longSlow.DurationSlow = 10 * time.Second
	hcFade.win.app.SetTheme(longSlow)
	hcFade.win.app.setScrollbarAutoHide(true)
	hcFade.Frame()
	hcFade.Advance(scrollbarIdleDelay)
	// Warm FadeOut frames across both buffers.
	for range 3 {
		hcFade.win.pipeline.now = hcFade.win.pipeline.now.Add(16 * time.Millisecond)
		hcFade.Frame()
	}
	fadeAllocs := testing.AllocsPerRun(100, func() {
		hcFade.win.pipeline.now = hcFade.win.pipeline.now.Add(16 * time.Millisecond)
		hcFade.Frame()
	})
	if fadeAllocs != 0 {
		t.Fatalf("scrollbar FadeOut steady frame allocated %v allocs/op, want 0", fadeAllocs)
	}

	// 4. Steady-state auto-hide continuous scroll re-arming internalTimerScrollbar = 0 allocs/op.
	hcRearm := newHeadlessCore(corebridge.HeadlessConfig{
		Root: ScrollView(ScrollViewSpec{
			Axis:  ScrollAxisVertical,
			Child: Div().Style(NewStyle().Width(100).Height(500).Build()),
		}).Style(NewStyle().Width(100).Height(100).Build()),
		Width:                150,
		Height:               150,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hcRearm.Close)
	hcRearm.win.app.setScrollbarAutoHide(true)
	hcRearm.Frame()
	var wheelStep float32 = 20
	for range 4 {
		hcRearm.win.pipeline.now = hcRearm.win.pipeline.now.Add(16 * time.Millisecond)
		hcRearm.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: wheelStep})
		hcRearm.Frame()
		wheelStep = -wheelStep
	}
	beforeDL, hasBefore := hcRearm.win.timers.hasScrollbarIdleTimerAt()
	if !hasBefore {
		t.Fatal("expected armed internalTimerScrollbar before steady scroll re-arm bench")
	}
	rearmAllocs := testing.AllocsPerRun(100, func() {
		hcRearm.win.pipeline.now = hcRearm.win.pipeline.now.Add(16 * time.Millisecond)
		hcRearm.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: wheelStep})
		hcRearm.Frame()
		wheelStep = -wheelStep
	})
	afterDL, hasAfter := hcRearm.win.timers.hasScrollbarIdleTimerAt()
	if !hasAfter || !afterDL.After(beforeDL) {
		t.Fatalf("expected internalTimerScrollbar deadline to advance on continuous scroll: before=%v after=%v has=%v", beforeDL, afterDL, hasAfter)
	}
	if rearmAllocs != 0 {
		t.Fatalf("scrollbar auto-hide scroll timer re-arm allocated %v allocs/op, want 0", rearmAllocs)
	}
}
