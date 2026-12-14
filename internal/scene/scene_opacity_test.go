package scene

import (
	"fmt"
	"testing"
)

func TestEnclosingLayerOpacityAfterRewind(t *testing.T) {
	var s Scene
	s.Reset(200, 200, Color{})
	s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
	mark := s.Mark()
	s.PushLayer(Layer{Opacity: 0.125, Scale: 1})
	s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
	s.PopLayer()
	s.Rewind(mark)
	s.PushLayer(Layer{Opacity: 0.75, Scale: 1})
	pos := s.Pos()
	s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
	s.PopLayer()
	after := s.Pos()
	s.PopLayer()
	if got := s.EnclosingLayerOpacity(pos, 0); got != 0.375 {
		t.Errorf("replaced layer alpha %g", got)
	}
	if got := s.EnclosingLayerOpacity(after, 0); got != 0.5 {
		t.Errorf("outer layer alpha %g", got)
	}
}

func BenchmarkEnclosingLayerOpacityBatch(b *testing.B) {
	for _, count := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var s Scene
			s.Reset(200, 200, Color{})
			s.PushLayer(Layer{Opacity: 0.5, Scale: 1})
			positions := make([]Pos, count)
			for i := range positions {
				s.PushLayer(Layer{Opacity: 0.75, Scale: 1})
				positions[i] = s.Pos()
				s.AddQuad(Quad{Bounds: Rect{0, 0, 5, 5}, Fill: Color{A: 1}})
				s.PopLayer()
			}
			s.PopLayer()
			b.ReportAllocs()
			for b.Loop() {
				for _, pos := range positions {
					if s.EnclosingLayerOpacity(pos, 1) != 0.75 {
						b.Fatal("incorrect layer opacity")
					}
				}
			}
		})
	}
}
