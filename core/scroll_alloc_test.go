//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestScroll30kZeroAllocs(t *testing.T) {
	const rowCount = 30000
	mainCtrl := NewScrollController()
	ovCtrl := NewScrollController()
	staticRef := NewRef()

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

	hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: 20})
	hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 50, DeltaY: 20})
	hc.Settle()

	before := hc.Counters()
	var step float32 = 20
	allocs := testing.AllocsPerRun(10, func() {
		hc.SendWheel(corebridge.WheelInput{PositionX: 50, PositionY: 50, DeltaY: step})
		hc.SendWheel(corebridge.WheelInput{PositionX: 250, PositionY: 50, DeltaY: step})
		hc.Frame()
		step = -step
	})
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("30k scroll triggered Renders: %d -> %d", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("30k scroll triggered Layouts (incl. overlays): %d -> %d", before.Layouts, after.Layouts)
	}
	if allocs != 0 {
		t.Fatalf("30k scroll allocs/op = %v, want 0", allocs)
	}
}
