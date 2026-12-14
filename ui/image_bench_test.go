package ui

import (
	"image"
	"runtime"
	"testing"
)

func BenchmarkImageFrame(b *testing.B) {
	for _, name := range []string{"Retained", "Update"} {
		b.Run(name, func(b *testing.B) {
			pixels := [2]*image.RGBA{
				image.NewRGBA(image.Rect(0, 0, 180, 150)),
				image.NewRGBA(image.Rect(0, 0, 180, 150)),
			}
			data := NewImage(pixels[0])
			v := newView(func(*Cx) Element {
				return Div().Column().Child(Image(data).ID("picture"), Image(data).ID("duplicate"))
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 360})
			defer h.Close()
			b.ReportAllocs()
			runtime.GC()
			for i := 0; b.Loop(); i++ {
				h.do(func() {
					if name == "Update" {
						data.Update(pixels[i%2])
					}
					h.w.markDirty()
					h.w.produceFrame(true)
				})
			}
		})
	}
}
