package ui

import "testing"

func TestAbsolutePercentInsetsOnResize(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("grid").Child(
			Div().ID("left").Absolute().LeftPercent(100*6.0/24).TopPercent(25).WidthPercent(100*10.0/24).Height(40),
			Div().ID("right").Absolute().RightPercent(12.5).BottomPercent(20).Size(30),
		)
	}))
	for _, size := range []struct{ w, h float32 }{{480, 200}, {720, 300}} {
		h.Resize(size.w, size.h, 1)
		left := mustBounds(t, h, "grid/left")
		right := mustBounds(t, h, "grid/right")
		if !near(left.X, size.w/4) || !near(left.Y, size.h/4) || !near(left.Width, size.w*10/24) {
			t.Fatalf("grid %v: unexpected left panel %v", size, left)
		}
		if !near(right.X+right.Width, size.w*0.875) || !near(right.Y+right.Height, size.h*0.8) {
			t.Fatalf("grid %v: unexpected right panel %v", size, right)
		}
	}
	noErrors(t, h)
}
