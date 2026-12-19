package gpu

import (
	"testing"

	"github.com/linuxsong/ambi/internal/scene"
)

func TestInstanceBufferShrink(t *testing.T) {
	c, _ := recordingContext(t)
	s := c.activeSlot()
	b := &s.quads
	frames := func(count int, need uint64) {
		t.Helper()
		for range count {
			if err := b.prepareInstances(c, need); err != nil {
				t.Fatal(err)
			}
		}
	}
	frames(1, minInstanceBuffer)
	if b.size != minInstanceBuffer {
		t.Fatalf("at cap: size=%d", b.size)
	}
	frames(1, minInstanceBuffer+1)
	if b.size != 2*minInstanceBuffer {
		t.Fatalf("cap+1: size=%d", b.size)
	}
	initial, quarter := b.buffer, b.size/4
	frames(instanceShrinkFrames-1, quarter)
	frames(1, quarter+1)
	frames(instanceShrinkFrames-1, quarter)
	if b.buffer != initial {
		t.Fatal("brief dip or interrupted window replaced the buffer")
	}
	frames(1, quarter)
	if b.buffer == initial || b.size != minInstanceBuffer {
		t.Fatal("full window at one quarter did not halve capacity")
	}
	small := b.buffer
	frames(instanceShrinkFrames+1, 0)
	if b.buffer != small || b.size != minInstanceBuffer {
		t.Fatal("floor was not reused")
	}

	// Empty frames must age existing buffers without allocating new ones.
	frames(1, 4*minInstanceBuffer)
	var empty scene.Scene
	empty.Reset(16, 16, black)
	for range instanceShrinkFrames + 1 {
		prepareFrame(t, c, &empty, nil)
	}
	if b.size != 2*minInstanceBuffer || s.glyphs.buffer != 0 {
		t.Fatalf("idle sizes: quads=%d glyphs=%d", b.size, s.glyphs.size)
	}
}

func TestInstanceBufferShrinkFailureKeepsOldBuffer(t *testing.T) {
	c, d := recordingContext(t)
	b := &c.activeSlot().glyphs
	if err := b.ensure(c, 2*minInstanceBuffer); err != nil {
		t.Fatal(err)
	}
	old := b.buffer
	for range instanceShrinkFrames - 1 {
		if err := b.prepareInstances(c, 0); err != nil {
			t.Fatal(err)
		}
	}
	d.FailCreation = d.Creations + 1
	if err := b.prepareInstances(c, 0); err == nil || b.buffer != old || b.size != 2*minInstanceBuffer {
		t.Fatalf("failed shrink: buffer=%d size=%d error=%v", b.buffer, b.size, err)
	}
}

func TestQuadAnalyticCircleParams(t *testing.T) {
	c, _ := recordingContext(t)
	var sc scene.Scene
	sc.Reset(80, 80, black)
	// Giant filled circle (-6360, 2^21+30, r=2^21) -> params[0]=2, exact center.
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: -6360 - (1 << 21), Y: 30, W: 1 << 22, H: 1 << 22},
		Fill:   blue,
		Radii:  scene.UniformRadii(1 << 21),
	})
	// Uniform-border stroked circle inside an offscreen layer (non-zero t.dx/t.dy).
	// Two overlapping primitives prevent PopLayer elision so layer offset t.dx/t.dy stays active.
	sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 3, Y: 5, W: 40, H: 40}, Opacity: 0.5, Scale: 1})
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: 10, Y: 10, W: 20, H: 20},
		BorderColor: red,
		BorderWidth: 4,
		Radii:       scene.UniformRadii(10),
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 15, Y: 15, W: 10, H: 10},
		Fill:   green,
	})
	sc.PopLayer()
	// Non-uniform border, non-square rect, and sub-epsilon zero-radius tiny box stay normal quad mode.
	sc.AddBorderQuad(scene.Quad{
		Bounds:      scene.Rect{X: 0, Y: 0, W: 20, H: 20},
		BorderColor: white,
		Radii:       scene.UniformRadii(10),
	}, [4]float32{1, 2, 3, 4})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 0, Y: 0, W: 30, H: 20},
		Fill:   green,
		Radii:  scene.UniformRadii(10),
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 0, Y: 0, W: 1e-45, H: 1e-45},
		Fill:   green,
		Radii:  scene.UniformRadii(1e-45),
	})

	prepareFrame(t, c, &sc, nil)
	if len(c.quadData) != 6 {
		t.Fatalf("got %d quads, want 6", len(c.quadData))
	}
	if got := c.quadData[0].params; got[0] != 2 || got[2] != -6360 || got[3] != (1<<21)+30 {
		t.Fatalf("giant fill circle params = %v, want [2, _, -6360, %v]", got, float32((1<<21)+30))
	}
	if got := c.quadData[1].params; got[0] != 3 {
		t.Fatalf("layer stroked circle params[0] = %v, want 3", got[0])
	}
	for i := 2; i < 6; i++ {
		if c.quadData[i].params[0] >= 2 {
			t.Fatalf("non-circle/nonuniform quad[%d] got circle mode params=%v", i, c.quadData[i].params)
		}
	}
}
