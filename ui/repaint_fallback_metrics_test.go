//go:build ambi_metrics

package ui

import (
	"fmt"
	"image"
	"testing"
)

func TestRepaintFallbackMetrics(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  repaintFallback
		extra func() Element
		hover func(*Style)
		full  bool
	}{
		{name: "color", want: fallbackNone},
		{name: "TextField", want: fallbackNone, extra: func() Element {
			value := "value"
			return TextField("field", value).OnChange(func(_ *Cx, s string) { value = s })
		}},
		{name: "Image", want: fallbackNone, extra: func() Element { return Image(NewImage(image.NewRGBA(image.Rect(0, 0, 8, 8)))) }},
		{name: "Canvas", want: fallbackCanvas, extra: func() Element { return Canvas(func(*Painter) {}).Size(8) }},
		{name: "text-color", want: fallbackNone, hover: func(s *Style) { s.TextColor(RGB(0xabcdef)) }},
		{name: "font-size", want: fallbackStyle, hover: func(s *Style) { s.FontSize(24) }},
		{name: "other-invalidation", want: fallbackInvalidation, full: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newView(func(cx *Cx) Element {
				target := Div().ID("target").Size(80).HoverStyle(func(s *Style) {
					s.Background(RGB(0x445566))
					if tc.hover != nil {
						tc.hover(s)
					}
				}).Child(Text("child"))
				out := Div().ID("root").Column().Child(target)
				if tc.extra != nil {
					out.Child(tc.extra())
				}
				return out
			})
			h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			var recorder *metricsRecorder
			h.do(func() {
				recorder = h.w.enableMetrics()
				h.w.state("root/target").setHovered(true)
				h.w.markPaintState("root/target")
				if tc.full {
					h.w.markDirty()
				}
			})
			noErrors(t, h)
			m := oneFrameMetric(t, h, recorder)
			if m.Fallback != tc.want || m.ColorRepaint != (tc.want == fallbackNone) {
				t.Fatalf("fallback=%s color=%v, want %s: %+v", m.Fallback, m.ColorRepaint, tc.want, m)
			}
		})
	}
}

// An empty context menu returns focus during the build; the extra pass is
// not a list's.
func TestFocusMovedFallbackMetrics(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Button("other", "Other"),
			Div().ID("target").Height(36).Focusable().ContextMenu(func(*Cx) []MenuItem { return nil }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	defer h.Close()
	h.Focus("root/other")
	noErrors(t, h)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	must(t, h.RightClick("root/target"))
	noErrors(t, h)
	checkMenuFocus(t, h, "root/other", true)
	moved := 0
	for _, m := range drainFrameMetrics(h, recorder) {
		switch m.Fallback {
		case fallbackFocusMoved:
			moved++
			if m.BuildPasses < 2 {
				t.Fatalf("focus-moved frame built once: %+v", m)
			}
		case fallbackListViewport:
			t.Fatalf("empty menu attributed to a list viewport: %+v", m)
		}
	}
	if moved != 1 {
		t.Fatalf("focus-moved frames = %d, want 1", moved)
	}
}

func TestRepaintCumulativeCapacityFallbackMetric(t *testing.T) {
	const total = maxPaintOverrides + 1
	root := newView(func(*Cx) Element {
		d := Div().ID("root").Row()
		for i := range total {
			d.Child(Div().ID(fmt.Sprintf("d%d", i)).Size(10).Transition(0).HoverStyle(func(s *Style) {
				s.Background(RGB(0x445566))
			}))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 200, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	markHoveredRange := func(from, to int) {
		h.do(func() {
			for i := from; i < to; i++ {
				id := fmt.Sprintf("root/d%d", i)
				h.w.state(id).setHovered(true)
				h.w.markPaintState(id)
			}
		})
		noErrors(t, h)
	}

	markHoveredRange(0, 35)
	markHoveredRange(35, maxPaintOverrides)

	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	markHoveredRange(maxPaintOverrides, total)
	m := oneFrameMetric(t, h, recorder)
	if m.Fallback != fallbackCapacity || m.ColorRepaint {
		t.Fatalf("fallback=%s color=%v, want %s / false: %+v", m.Fallback, m.ColorRepaint, fallbackCapacity, m)
	}
}
