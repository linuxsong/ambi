//go:build !ambi_dev && !race

package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestScroll30kZeroAllocs(t *testing.T) {
	const rowCount = 30000
	root, _ := newScrollTreeWithOverlays(rowCount)
	hc := newTestCore(t, root, withSize(640, 480), withVerifyIncremental(false))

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
