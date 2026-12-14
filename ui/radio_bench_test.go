package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// BenchmarkRadioGroupFrame measures a three-item radio group whose choices
// live in a reused child view: a stable frame (outer re-renders, child view
// reused), an outer selection change, and clicking another choice.
func BenchmarkRadioGroupFrame(b *testing.B) {
	ids := [3]string{"small", "medium", "large"}
	labels := [3]string{"Small", "Medium", "Large"}
	newScene := func() (*Headless, *viewFunc, *viewFunc, *int) {
		selected := 0
		onSelect := func(_ *Cx, value int) { selected = value }
		choices := newView(func(*Cx) Element {
			col := Div().Column().Gap(8)
			for i := range ids {
				col.Child(Radio(ids[i], i).Text(labels[i]))
			}
			return col
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Padding(12).Child(
				RadioGroup("size", selected).Label("Size").OnSelect(onSelect).Child(Embed(choices)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 240, ManualClock: true})
		return h, root, choices, &selected
	}

	b.Run("stable", func(b *testing.B) {
		h, root, _, _ := newScene()
		defer h.Close()
		// Warm up one reused frame before timing.
		h.do(func() {
			h.w.invalidate(root)
			h.w.produceFrame(true)
		})
		renders := h.Renders()
		var reusedBefore int
		h.do(func() { reusedBefore = h.w.reusedViews })
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				h.w.invalidate(root)
				h.w.produceFrame(true)
			})
		}
		b.StopTimer()
		var reusedAfter int
		h.do(func() { reusedAfter = h.w.reusedViews })
		if got := h.Renders() - renders; got != b.N {
			b.Fatalf("renders = %d, want %d (choices view should be reused)", got, b.N)
		}
		if reusedAfter-reusedBefore < b.N {
			b.Fatalf("reusedViews delta = %d, want >= %d", reusedAfter-reusedBefore, b.N)
		}
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
	})

	b.Run("outer-select", func(b *testing.B) {
		h, root, _, selected := newScene()
		defer h.Close()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			h.do(func() {
				*selected = (*selected + 1) % len(ids)
				h.w.invalidate(root)
				h.w.produceFrame(true)
			})
		}
		b.StopTimer()
		if n := h.Find("root/size/" + ids[*selected]); n == nil || n.Checked == nil || !*n.Checked {
			b.Fatalf("selected %d not checked: %+v", *selected, n)
		}
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
	})

	b.Run("click", func(b *testing.B) {
		h, _, _, selected := newScene()
		defer h.Close()
		var points [3]Point
		for i, id := range ids {
			p, err := h.center("root/size/" + id)
			if err != nil {
				b.Fatal(err)
			}
			points[i] = p
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			p := points[(i+1)%len(points)]
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
				h.w.produceFrame(true)
			})
		}
		b.StopTimer()
		want := b.N % len(ids)
		if *selected != want {
			b.Fatalf("selected = %d, want %d", *selected, want)
		}
		if n := h.Find("root/size/" + ids[want]); n == nil || n.Checked == nil || !*n.Checked {
			b.Fatalf("clicked %d not checked: %+v", want, n)
		}
		if errs := h.Errors(); len(errs) != 0 {
			b.Fatal(errs)
		}
	})
}
