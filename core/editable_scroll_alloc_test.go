//go:build !ambi_dev && !race

package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestEditableMultiLineScrollZeroAllocs(t *testing.T) {
	const lineCount = 5000
	var b strings.Builder
	b.Grow(lineCount * 16)
	for i := range lineCount {
		fmt.Fprintf(&b, "line %04d text\n", i)
	}
	st := NewTextFieldState(b.String())
	ctrl := NewScrollController()

	root := EditableText(EditableTextSpec{
		State:            st,
		LineLimits:       MultiLine(4, 10),
		ScrollController: ctrl,
	}).ID("ed5k").Style(NewStyle().Width(240).Height(200).Padding(4).Build())

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 root,
		Width:                320,
		Height:               260,
		Scale:                1,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	t.Cleanup(hc.Close)

	edID, err := hc.win.pipeline.tree.lookupByID("ed5k")
	if err != nil {
		t.Fatal(err)
	}
	hc.Focus(uint64(edID))
	// Non-collapsed selection across multiple visible lines plus active focused caret.
	st.SetSelection(TextSelection{Anchor: 20, Focus: 80})
	hc.Settle()

	if info := ctrl.Info(); !info.CanScrollY() || info.Max.Y <= 1000 {
		t.Fatalf("5k editable expected large vertical scroll range, got %+v", info)
	}

	// Warm up steady-state wheel scroll path before measuring allocations.
	hc.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 60, DeltaY: 40})
	hc.Settle()
	hc.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 60, DeltaY: -20})
	hc.Settle()

	before := hc.Counters()
	startOffset := ctrl.Offset().Y
	var step float32 = 30
	allocs := testing.AllocsPerRun(10, func() {
		hc.SendWheel(corebridge.WheelInput{PositionX: 60, PositionY: 60, DeltaY: step})
		hc.Frame()
		step = -step
	})
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("5k editable scroll triggered Renders: %d -> %d", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("5k editable scroll triggered Layouts: %d -> %d", before.Layouts, after.Layouts)
	}
	if allocs != 0 {
		t.Fatalf("5k editable scroll allocs/op = %v, want 0", allocs)
	}
	// AllocsPerRun runs 1 warmup + 10 measured iterations (11 total = odd),
	// so the final offset lands one step (+30) from startOffset.
	if ctrl.Offset().Y != startOffset+30 {
		t.Fatalf("unexpected steady-state scroll offset: got %v, want %v", ctrl.Offset().Y, startOffset+30)
	}
}
