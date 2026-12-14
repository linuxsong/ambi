package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestWheelPhaseCounts(t *testing.T) {
	p := &probe{}
	for _, phase := range []ui.WheelPhase{ui.WheelStart, ui.WheelMove, ui.WheelMove, ui.WheelEnd} {
		p.recordWheel(ui.WheelEvent{Phase: phase, X: 12, Y: 23, Precise: true})
	}
	h := ui.NewHeadless(p, ui.HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	const want = "wheels 4 at 12.0,23.0 delta 0.0,0.0 precise true phase 2 start 1 update 2 end 1"
	if n := h.Find("probe/wheels"); n == nil || n.Label != want {
		t.Fatalf("wheel status = %+v, want %q", n, want)
	}
}
