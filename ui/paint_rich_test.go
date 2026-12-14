package ui

import "testing"

func TestPaintRichGreekBySpanSize(t *testing.T) {
	for _, parentSize := range []float32{12, 120} {
		v := newView(func(*Cx) Element {
			return Div().Child(Rich(
				Span("M").FontSize(120).TextColor(red).Underline(),
				Span("x").FontSize(12).TextColor(blue).Underline().Strikethrough(),
				Span("M").FontSize(20).TextColor(red).Underline(),
			).FontSize(parentSize).ScaleEffect(0.1).EffectOrigin(0, 0))
		})
		h := headless(t, v)
		var sizes []float32
		h.do(func() {
			for _, g := range h.w.presented.scene.Glyphs {
				sizes = append(sizes, g.Key.Size)
			}
		})
		if len(sizes) != 2 || !close01(sizes[0], 12) || !close01(sizes[1], 2) {
			t.Errorf("parent size %g: glyph sizes = %v, want [12 2]", parentSize, sizes)
		}
		if qs := quads(h, red); len(qs) != 2 || qs[0].Fill.A != 1 || qs[1].Fill.A != 1 {
			t.Errorf("parent size %g: want two visible underlines, got %+v", parentSize, qs)
		}
		if qs := quads(h, blue); len(qs) != 1 || qs[0].Fill.A != 0.5 {
			t.Errorf("parent size %g: want only one bar for tiny span, got %+v", parentSize, qs)
		}
		noErrors(t, h)
	}
}
