package core

import "testing"

func TestLayoutBuilderContentDoesNotMoveItsConstraints(t *testing.T) {
	contentWidth := NewState(float32(0))
	builds := 0
	var offers []float32
	root := Row(
		LayoutBuilder(func(cx *Cx, constraints BoxConstraints) Element {
			width := contentWidth.Get(cx)
			if !IsVerifyReadOnly(cx) {
				builds++
				offers = append(offers, constraints.MaxWidth)
				if constraints.MinWidth != 400 || constraints.MaxWidth != 400 {
					t.Fatalf("constraints = [%v..%v], want tight 400", constraints.MinWidth, constraints.MaxWidth)
				}
			}
			return Div().Style(NewStyle().Width(width).Height(20).Build())
		}).Style(NewStyle().Flex1().Height(20).Build()),
	).Style(NewStyle().Width(400).Height(40).Build())

	hc := newLBHeadless(t, root, 400, 40, true)
	if builds > 2 {
		t.Fatalf("initial builds = %d, want <= 2", builds)
	}
	for _, width := range []float32{500, 300, 500} {
		before := builds
		runLBFrames(t, hc, func(any) { contentWidth.Set(width) })
		if delta := builds - before; delta > 2 {
			t.Fatalf("content %v rebuilt %d times, want <= 2", width, delta)
		}
		if countMatchingErrors(t, hc.Errors(), errLayoutBuilderCycle) != 0 {
			t.Fatalf("content %v triggered a constraint cycle: %v", width, hc.Errors())
		}
	}
	if len(offers) == 0 {
		t.Fatal("builder did not execute")
	}
}
