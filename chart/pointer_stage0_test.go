package chart

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func TestChartTouchAndCancelReset(t *testing.T) {
	ts := times(t0, time.Minute, 5)
	c := Line("lat", S("p50", []float64{10, 20, 30, 40, 50})).XTime(ts).Add(Tooltip())
	w, _ := headless(t, func() ui.Element { return c }, 420, 240)

	x2, y := plotPoint(t, w, c, 2)
	x3, _ := plotPoint(t, w, c, 3)

	// Touch scrubbing moves crosshair/tooltip and TouchCancel delivers OnPointerLeave to clear it.
	w.TouchDown(1, x2, y)
	w.TouchMove(1, x3, y)
	if !c.view.hovering || c.view.hoverIdx != 3 || w.Find("root/lat/plot/tip") == nil {
		t.Fatalf("touch move XY chart: hovering=%v idx=%d tip=%v", c.view.hovering, c.view.hoverIdx, w.Find("root/lat/plot/tip") != nil)
	}
	w.TouchCancel(1)
	if c.view.hovering || w.Find("root/lat/plot/tip") != nil {
		t.Fatalf("touch cancel XY chart did not clear hover: hovering=%v tip=%v", c.view.hovering, w.Find("root/lat/plot/tip") != nil)
	}

	// Brush drag cancelled by TouchCancel resets v.drag without committing OnBrush.
	var brushCommits int
	bc := Line("brush", S("p50", []float64{10, 20, 30, 40, 50})).XTime(ts).
		OnBrush(func(*ui.Cx, Range) { brushCommits++ })
	bw, _ := headless(t, func() ui.Element { return bc }, 420, 240)
	bx1, by := plotPoint(t, bw, bc, 1)
	bx4, _ := plotPoint(t, bw, bc, 4)
	bw.TouchDown(2, bx1, by)
	bw.TouchMove(2, bx4, by)
	if bc.view.drag != dragActive {
		t.Fatalf("brush drag state = %v, want dragActive", bc.view.drag)
	}
	bw.TouchCancel(2)
	if bc.view.drag != dragNone || brushCommits != 0 {
		t.Fatalf("touch cancel brush did not reset cleanly: drag=%v commits=%d", bc.view.drag, brushCommits)
	}

	// Pie chart touch move + cancel symmetrically resets slice hover state and tooltip.
	pie := Pie("share", Slice("a", 60), Slice("b", 40))
	pw, _ := headless(t, func() ui.Element { return pie }, 360, 260)
	piePlot := pw.Find("root/share/plot")
	if piePlot == nil {
		t.Fatal("missing pie plot node")
	}
	g := pie.view.geom
	px := piePlot.Bounds[0] + g.cx + (g.inner+g.outer)/2
	py := piePlot.Bounds[1] + g.cy

	pw.TouchDown(3, px, py)
	pw.TouchMove(3, px+2, py+2)
	if !pie.view.hovering || pw.Find("root/share/plot/tip") == nil {
		t.Fatalf("touch move pie chart: hovering=%v tip=%v", pie.view.hovering, pw.Find("root/share/plot/tip") != nil)
	}
	pw.TouchCancel(3)
	if pie.view.hovering || pw.Find("root/share/plot/tip") != nil {
		t.Fatalf("touch cancel pie chart did not clear hover: hovering=%v tip=%v", pie.view.hovering, pw.Find("root/share/plot/tip") != nil)
	}
}
