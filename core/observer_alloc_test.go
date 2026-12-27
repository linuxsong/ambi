//go:build !ambi_dev && !race

package core

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestObserverSteadyScroll30kZeroAllocs(t *testing.T) {
	const rowCount = 30000
	ctrl := NewScrollController()
	rows := makePlainRows(rowCount)
	// Attach steady observers (top always visible, far bottom always hidden) that do not cross threshold during oscillation.
	rows[0] = Div().
		Style(NewStyle().Width(180).Height(20).Shrink(0).Build()).
		OnSizeChange(func(*Cx, Size) {}).
		OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {})
	rows[rowCount-1] = Div().
		Style(NewStyle().Width(180).Height(20).Shrink(0).Build()).
		OnVisibilityChange(VisibilityOptions{}, func(*Cx, VisibilityInfo) {})

	root := ScrollView(ScrollViewSpec{
		Axis:       ScrollAxisVertical,
		Controller: ctrl,
		Child:      Column(rows...),
	}).Style(NewStyle().Width(200).Height(200).Build())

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

	// Warm initial wheel + frame path.
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 2})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: -2})
	hc.Frame()

	before := hc.Counters()
	var step float32 = 2
	allocs := testing.AllocsPerRun(10, func() {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: step})
		hc.Frame()
		step = -step
	})
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("30k observer steady scroll triggered Renders: %d -> %d", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("30k observer steady scroll triggered Layouts: %d -> %d", before.Layouts, after.Layouts)
	}
	if allocs != 0 {
		t.Fatalf("30k observer steady scroll allocs/op = %v, want 0", allocs)
	}
}

func TestObserverLiveFlipFrameZeroAllocsAndFreshNow(t *testing.T) {
	// Place a 17-ancestor-deep observer below the initial viewport inside a ScrollView
	// so SendWheel hitting the shallow spacer triggers a full live flip frame
	// (computeNodeVisibility 17-anc scratch + observerCxMatchesLive ancScratch +
	// enqueue + closure-free commitAndDrain + drainObserverEvents) with 0 allocs/op.
	flips := 0
	var lastVis bool
	var lastNow time.Time

	deepTarget := wrapNestedDivs(16, Div().
		Style(NewStyle().Width(100).Height(40).Shrink(0).Build()).
		OnVisibilityChange(VisibilityOptions{Threshold: 0}, func(cx *Cx, info VisibilityInfo) {
			flips++
			lastVis = info.Visible
			lastNow = cx.frameTime()
		}))

	root := ScrollView(ScrollViewSpec{
		Axis: ScrollAxisVertical,
		Child: Column(
			Div().Style(NewStyle().Width(180).Height(150).Shrink(0).Build()),
			deepTarget,
			Div().Style(NewStyle().Width(180).Height(200).Shrink(0).Build()),
		),
	}).Style(NewStyle().Width(200).Height(100).Build())

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                200,
		Height:               100,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	// Verify fresh frameTime on consecutive manual-clock flips (t0 -> t1).
	t0 := time.Unix(1000, 0).UTC()
	hc.win.pipeline.now = t0
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: 100})
	hc.Frame()
	if !lastVis || !lastNow.Equal(t0) {
		t.Fatalf("flip 1 got vis=%v now=%v, want true @ %v", lastVis, lastNow, t0)
	}

	t1 := time.Unix(2000, 0).UTC()
	hc.win.pipeline.now = t1
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: -100})
	hc.Frame()
	if lastVis || !lastNow.Equal(t1) {
		t.Fatalf("flip 2 got vis=%v now=%v, want false @ %v", lastVis, lastNow, t1)
	}

	// Warm both scene double-buffers and scratch slices on full flip frames.
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: 100})
	hc.Frame()
	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: -100})
	hc.Frame()

	flipsBefore := flips
	var delta float32 = 100
	allocs := testing.AllocsPerRun(20, func() {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: delta})
		hc.Frame()
		delta = -delta
	})
	if flips != flipsBefore+21 {
		t.Fatalf("expected 21 real flips (1 warmup + 20 runs) during AllocsPerRun, got %d", flips-flipsBefore)
	}
	if allocs != 0 {
		t.Fatalf("17-level deep live flip frame allocs/op = %v, want 0", allocs)
	}
}

func TestObserverUncomparableEnvKeyMatchesLiveZeroAlloc(t *testing.T) {
	tagsKey := NewCustomEnvironmentKey([]string(nil), slices.Equal)
	sliceVal := []string{"k1", "k2", "k3"}
	flips := 0

	deepTarget := wrapNestedDivs(16, Div().
		Style(NewStyle().Width(100).Height(40).Shrink(0).Build()).
		OnVisibilityChange(VisibilityOptions{Threshold: 0}, func(cx *Cx, _ VisibilityInfo) {
			if got := ReadEnvironment(cx, tagsKey); len(got) != 3 {
				panic("unexpected env tags length")
			}
			flips++
		}))

	root := WithEnvironment(tagsKey, sliceVal, ScrollView(ScrollViewSpec{
		Axis: ScrollAxisVertical,
		Child: Column(
			Div().Style(NewStyle().Width(180).Height(150).Shrink(0).Build()),
			deepTarget,
			Div().Style(NewStyle().Width(180).Height(200).Shrink(0).Build()),
		),
	}).Style(NewStyle().Width(200).Height(100).Build()))

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                200,
		Height:               100,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	// Warm flip cycle and scratch buffers.
	for range 2 {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: 100})
		hc.Frame()
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: -100})
		hc.Frame()
	}

	flipsBefore := flips
	var delta float32 = 100
	allocs := testing.AllocsPerRun(20, func() {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 20, DeltaY: delta})
		hc.Frame()
		delta = -delta
	})
	if flips != flipsBefore+21 {
		t.Fatalf("expected 21 flips (1 warmup + 20 runs) with custom env key, got %d", flips-flipsBefore)
	}
	if allocs != 0 {
		t.Fatalf("uncomparable env key 17-deep live flip allocs/op = %v, want 0", allocs)
	}
}
