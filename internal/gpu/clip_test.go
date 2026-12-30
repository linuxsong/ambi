package gpu

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestShaderClipMaskDepthMatchesScene(t *testing.T) {
	want := fmt.Sprintf("const MAX_CLIP_MASK_DEPTH: i32 = %d;", scene.MaxClipMaskDepth)
	if !strings.Contains(shaderSource, want) {
		t.Fatalf("shaderSource lacks %q", want)
	}
}

func TestShaderNearPlaneMatchesScene(t *testing.T) {
	want := "const NEAR_PLANE: f32 = " + strconv.FormatFloat(scene.NearPlane, 'f', -1, 64) + ";"
	if !strings.Contains(shaderSource, want) {
		t.Fatalf("shaderSource lacks %q", want)
	}
}

// quadClips prepares sc and returns the chain index of every quad instance
// and the chain lengths in the mask table.
func quadClips(t *testing.T, c *Context, sc *scene.Scene) []float32 {
	t.Helper()
	prepareFrame(t, c, sc, nil)
	var got []float32
	for _, q := range c.quadData {
		got = append(got, q.params[1])
	}
	return got
}

func chainLength(c *Context, idx float32) int {
	n := 0
	for i := int(idx); i >= 0; i = int(c.clipMasks[i].meta[0]) {
		n++
	}
	return n
}

func TestClipSkipPerDraw(t *testing.T) {
	c, _ := recordingContext(t)
	outer := scene.Rect{X: 10, Y: 10, W: 100, H: 100}
	var sc scene.Scene

	t.Run("interiorStraightBandsAndAABand", func(t *testing.T) {
		sc.Reset(200, 200, black)
		sc.PushRoundedClip(outer, scene.UniformRadii(20))
		for _, r := range []scene.Rect{
			{X: 40, Y: 40, W: 40, H: 40}, // core: no mask
			{X: 12, Y: 50, W: 20, H: 20}, // vertical band: grown by a pixel it stays 0.58 px inside
			{X: 11, Y: 50, W: 20, H: 20}, // reaches the anti-aliased band of the left edge
			{X: 50, Y: 88, W: 20, H: 20}, // bottom band edge at y=109: inside by 1 px minus the grow
			{X: 50, Y: 89, W: 20, H: 20}, // its pixels reach y=110.5: in the band
		} {
			sc.AddQuad(scene.Quad{Bounds: r, Fill: white})
		}
		sc.PopClip()
		got := quadClips(t, c, &sc)
		want := []bool{false, false, true, false, true}
		for i, w := range want {
			if (got[i] >= 0) != w {
				t.Fatalf("quad %d clip = %v, want masked %v (all %v)", i, got[i], w, got)
			}
		}
	})

	t.Run("cornerArcs", func(t *testing.T) {
		sc.Reset(200, 200, black)
		sc.PushRoundedClip(outer, [4]float32{40, 40, 40, 40})
		// TL circle around (50, 50) of radius 40. A box whose top-left pixel
		// center is 38 px from the center stays inside the shrunk circle; one
		// at 41 px does not.
		d := float32(38 / math.Sqrt2)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 50 - d + 1, Y: 50 - d + 1, W: 10, H: 10}, Fill: white})
		d = float32(41 / math.Sqrt2)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 50 - d + 1, Y: 50 - d + 1, W: 10, H: 10}, Fill: white})
		// The same at the bottom-right corner (circle around (70, 70)).
		d = float32(38 / math.Sqrt2)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 70 + d - 11, Y: 70 + d - 11, W: 10, H: 10}, Fill: white})
		d = float32(41 / math.Sqrt2)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 70 + d - 11, Y: 70 + d - 11, W: 10, H: 10}, Fill: white})
		sc.PopClip()
		got := quadClips(t, c, &sc)
		if got[0] != -1 || got[1] < 0 || got[2] != -1 || got[3] < 0 {
			t.Fatalf("corner clips = %v, want [-1 masked -1 masked]", got)
		}
	})

	t.Run("nestedChainKeepsOnlyPartialMasks", func(t *testing.T) {
		sc.Reset(200, 200, black)
		// Three masks on [10,110)²: TL r=40, an inset contour [14,106)² with a
		// BR ellipse, and TR r=30. The scissor is the inset's inner box.
		sc.PushRoundedClip(outer, [4]float32{40, 0, 0, 0})
		sc.PushInsetClip(scene.Rect{X: 14, Y: 14, W: 92, H: 92}, [4]float32{0, 0, 30, 0}, [4]float32{4, 4, 4, 4})
		sc.PushRoundedClip(outer, [4]float32{0, 30, 0, 0})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 16, W: 10, H: 10}, Fill: white}) // TL arc only
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 90, Y: 90, W: 10, H: 10}, Fill: white}) // BR ellipse only
		sc.AddQuad(scene.Quad{Bounds: outer, Fill: white})                                  // all three
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 50, Y: 50, W: 20, H: 20}, Fill: white}) // none
		// TR arc and the inset's top edge: its pixels at y=14.5 are within
		// the anti-aliased band, so the inset stays.
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 95, Y: 15, W: 10, H: 10}, Fill: white})
		got := quadClips(t, c, &sc)
		lengths := []int{}
		for _, g := range got {
			lengths = append(lengths, chainLength(c, g))
		}
		if fmt.Sprint(lengths) != "[1 1 3 0 2]" {
			t.Fatalf("chain lengths = %v (indexes %v), want [1 1 3 0 2]", lengths, got)
		}
		// Reduced chains share the masks they keep: the full chain reuses
		// the outer mask the first quad uploaded.
		if len(c.clipMasks) != 5 {
			t.Fatalf("mask table = %d entries, want 5: %+v", len(c.clipMasks), c.clipMasks)
		}
	})

	t.Run("insetBands", func(t *testing.T) {
		sc.Reset(200, 200, black)
		// Inner box [20,100)x[20,100) with elliptical corners (radius 16, insets 4).
		sc.PushInsetClip(scene.Rect{X: 20, Y: 20, W: 80, H: 80}, scene.UniformRadii(16), [4]float32{4, 4, 4, 4})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 23, Y: 40, W: 20, H: 20}, Fill: white}) // left band
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 21, Y: 40, W: 20, H: 20}, Fill: white}) // AA band of the left edge
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 24, W: 4, H: 4}, Fill: white})   // ellipse corner: inscribed rect only
		sc.PopClip()
		got := quadClips(t, c, &sc)
		if got[0] != -1 || got[1] < 0 || got[2] < 0 {
			t.Fatalf("inset clips = %v, want [-1 masked masked]", got)
		}
	})

	t.Run("scaleDownTransform", func(t *testing.T) {
		sc.Reset(200, 200, black)
		sc.SetTransform(scene.Transform{Scale: 0.5})
		// In target pixels the clip is (5,5)-(55,55) with radius 10; the
		// quad at (16,30) logical is (8,15) physical: 3 px from the edge,
		// a quarter of the logical 6 px, grown by a physical pixel.
		sc.PushRoundedClip(outer, scene.UniformRadii(20))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 30, W: 20, H: 20}, Fill: white})
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 13, Y: 30, W: 20, H: 20}, Fill: white})
		sc.PopClip()
		sc.SetTransform(scene.Identity)
		got := quadClips(t, c, &sc)
		if got[0] != -1 || got[1] < 0 {
			t.Fatalf("scaled clips = %v, want [-1 masked]", got)
		}
	})

	t.Run("cullOutsideMask", func(t *testing.T) {
		// A scissor larger than the mask (as hand-built scenes may have):
		// draws outside the mask's anti-aliased edge are dropped, those
		// touching it are kept.
		sc := scene.Scene{Width: 200, Height: 200, Clear: black,
			Quads: []scene.Quad{
				{Bounds: scene.Rect{X: 150, Y: 20, W: 20, H: 20}, Fill: white},
				{Bounds: scene.Rect{X: 110, Y: 20, W: 20, H: 20}, Fill: white},
				{Bounds: scene.Rect{X: 40, Y: 40, W: 20, H: 20}, Fill: white},
			},
			Clips:     []scene.Clip{{Rect: scene.Rect{W: 200, H: 200}, MaskIndex: 0}},
			ClipMasks: []scene.ClipMask{{Rect: outer, Radii: scene.UniformRadii(8), Parent: -1}},
			Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 3}},
		}
		got := quadClips(t, c, &sc)
		if len(got) != 2 || got[0] < 0 || got[1] != -1 {
			t.Fatalf("clips = %v, want the edge quad masked and the interior one unmasked", got)
		}
		if c.quadData[0].rect[0] != 110 {
			t.Fatalf("kept quad at x=%v, want 110", c.quadData[0].rect[0])
		}
		// Off the scissor, draws are dropped too.
		sc.Clips[0].Rect = scene.Rect{X: 100, W: 100, H: 200}
		if got := quadClips(t, c, &sc); len(got) != 1 || got[0] < 0 {
			t.Fatalf("clips = %v, want only the edge quad", got)
		}
	})

	t.Run("degenerateMasks", func(t *testing.T) {
		nan := float32(math.NaN())
		sc := scene.Scene{Width: 64, Height: 64, Clear: black,
			Quads: []scene.Quad{{Bounds: scene.Rect{X: 8, Y: 8, W: 8, H: 8}, Fill: white}},
			Clips: []scene.Clip{{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0}},
			Cmds:  []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
		}
		for _, tc := range []struct {
			name  string
			mask  scene.ClipMask
			quads int
			index float32
		}{
			// Radii that normalize to zero leave the shader nothing to mask.
			{"noRadii", scene.ClipMask{Rect: scene.Rect{W: 64, H: 64}, Parent: -1}, 1, -1},
			{"nonFinite", scene.ClipMask{Rect: scene.Rect{X: nan, W: 64, H: 64}, Radii: scene.UniformRadii(4), Parent: -1}, 1, -1},
			// Beyond float32 rounding bounds a mask is never full and never culled.
			{"huge", scene.ClipMask{Rect: scene.Rect{X: -3e38, Y: -3e38, W: 3.2e38, H: 3.2e38}, Radii: scene.UniformRadii(4), Parent: -1}, 1, 0},
			// Insets that leave no inner box cover nothing.
			{"emptyInset", scene.ClipMask{Rect: scene.Rect{W: 64, H: 64}, Radii: scene.UniformRadii(4), Insets: [4]float32{0, 40, 0, 30}, Parent: -1}, 0, 0},
		} {
			sc.ClipMasks = []scene.ClipMask{tc.mask}
			got := quadClips(t, c, &sc)
			if len(got) != tc.quads || len(got) > 0 && got[0] != tc.index {
				t.Fatalf("%s: clips = %v, want %d quads with index %v", tc.name, got, tc.quads, tc.index)
			}
		}
	})

	t.Run("disabled", func(t *testing.T) {
		disableClipSkip = true
		t.Cleanup(func() { disableClipSkip = false })
		sc.Reset(200, 200, black)
		sc.PushRoundedClip(outer, scene.UniformRadii(20))
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 40, Y: 40, W: 40, H: 40}, Fill: white})
		sc.PopClip()
		if got := quadClips(t, c, &sc); got[0] != 0 {
			t.Fatalf("clip with skipping disabled = %v, want the full chain", got)
		}
	})
}

// TestClipChainCapBoundaries checks the shader chain at MaxClipMaskDepth and
// one past it, and the segment layers past each multiple.
func TestClipChainCapBoundaries(t *testing.T) {
	c, _ := recordingContext(t)
	for _, depth := range []int{scene.MaxClipMaskDepth, scene.MaxClipMaskDepth + 1, 2 * scene.MaxClipMaskDepth, 2*scene.MaxClipMaskDepth + 1} {
		var sc scene.Scene
		sc.Reset(128, 128, black)
		for i := range depth {
			sc.PushRoundedClip(scene.Rect{W: 128, H: 128}, [4]float32{float32(8 + i%16), 0, 0, 0})
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 128, H: 128}, Fill: white})
		for range depth {
			sc.PopClip()
		}
		prepareFrame(t, c, &sc, nil)
		wantLayers := (depth - 1) / scene.MaxClipMaskDepth
		if len(sc.Layers) != wantLayers || len(c.layerData) != wantLayers {
			t.Fatalf("depth %d: %d scene layers, %d composites, want %d", depth, len(sc.Layers), len(c.layerData), wantLayers)
		}
		longest := 0
		for i := range c.clipMasks {
			longest = max(longest, chainLength(c, float32(i)))
		}
		if longest > scene.MaxClipMaskDepth {
			t.Fatalf("depth %d: chain of %d masks, more than %d", depth, longest, scene.MaxClipMaskDepth)
		}
		if want := min(depth, scene.MaxClipMaskDepth); chainLength(c, c.quadData[0].params[1]) != depth-wantLayers*scene.MaxClipMaskDepth || longest != want {
			t.Fatalf("depth %d: quad chain %d, longest %d, want %d and %d", depth,
				chainLength(c, c.quadData[0].params[1]), longest, depth-wantLayers*scene.MaxClipMaskDepth, want)
		}
	}
}

func TestPreparePrecheckAndHealthyFlush(t *testing.T) {
	t.Run("limitsCheckedBeforeAnyWrite", func(t *testing.T) {
		limit := maxInstanceBufferSize
		maxInstanceBufferSize = 16384
		t.Cleanup(func() { maxInstanceBufferSize = limit })
		c, d := recordingContext(t)
		var sc scene.Scene
		sc.Reset(512, 512, black)
		sc.PushRoundedClip(scene.Rect{W: 512, H: 512}, scene.UniformRadii(12))
		for range 200 { // 200 * 96 B > 16384
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
		}
		sc.PopClip()
		d.Calls = nil
		if err := c.prepare(&sc, nil, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil || !strings.Contains(err.Error(), "buffer limit") {
			t.Fatalf("prepare = %v, want a buffer limit error", err)
		}
		for _, call := range d.Calls {
			switch call.Method {
			case "WriteTexture", "WriteBuffer", "CreateBuffer", "Submit":
				t.Fatalf("%s during a rejected frame", call.Method)
			}
		}
		if c.fault() != nil {
			t.Fatalf("rejected frame faulted the device: %v", c.fault())
		}
	})

	t.Run("faultedBufferHandleReleased", func(t *testing.T) {
		c, d := recordingContext(t)
		var sc scene.Scene
		sc.Reset(64, 64, black)
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
		prepareFrame(t, c, &sc, nil)
		old, oldSize := c.activeSlot().quads.buffer, c.activeSlot().quads.size
		for range int(minInstanceBuffer/quadStride) + 1 {
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
		}
		d.Calls = nil
		d.FailCreation = d.Creations + 1
		if err := c.prepare(&sc, nil, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
			t.Fatal("prepare succeeded with a faulted buffer creation")
		}
		var created uint64
		released := false
		for _, call := range d.Calls {
			switch call.Method {
			case "CreateBuffer":
				created = call.Handle
			case "ReleaseBuffer":
				released = released || call.Handle == created
			case "WriteBuffer":
				t.Fatalf("WriteBuffer %d after a faulted creation", call.Handle)
			}
		}
		if created == 0 || !released || c.activeSlot().quads.buffer != old || c.activeSlot().quads.size != oldSize {
			t.Fatalf("created %d released %v; buffer %d/%d, want the old %d/%d kept", created, released, c.activeSlot().quads.buffer, c.activeSlot().quads.size, old, oldSize)
		}
	})

	t.Run("queuedTextureWritesFlushedOnHealthyFailure", func(t *testing.T) {
		limit := maxInstanceBufferSize
		maxInstanceBufferSize = 8192
		t.Cleanup(func() { maxInstanceBufferSize = limit })
		c, _ := recordingContext(t)
		var sc scene.Scene
		sc.Reset(512, 512, black)
		sc.AddMask(scene.Mask{Src: coverageMask(4, 4), Key: 101, Color: white})
		for range 120 {
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
		}
		flushes := c.Stats().WriteFlushes
		if err := c.prepare(&sc, nil, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
			t.Fatal("prepare succeeded over the buffer limit")
		}
		if c.Stats().WriteFlushes != flushes+1 {
			t.Fatalf("WriteFlushes = %d, want %d after the queued mask upload", c.Stats().WriteFlushes, flushes+1)
		}
	})
}

type zeroTextureDevice struct {
	*webgputest.Device
	zeroLabel string
}

func (d *zeroTextureDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	if desc.Label == d.zeroLabel {
		return 0
	}
	return d.Device.CreateTexture(desc)
}

func TestOffscreenFailureFlushesWrites(t *testing.T) {
	d := webgputest.New()
	d.Strict = true
	hook := &zeroTextureDevice{Device: d}
	c, err := NewContext(hook)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		if len(d.Violations) > 0 {
			t.Errorf("device contract violations: %v", d.Violations)
		}
	})
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.PushRoundedClip(scene.Rect{W: 64, H: 64}, scene.UniformRadii(12))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 64, H: 64}, Fill: white})
	sc.PopClip()
	hook.zeroLabel = "offscreen"
	flushes := c.Stats().WriteFlushes
	if _, err := c.RenderImage(&sc, nil); err == nil {
		t.Fatal("RenderImage succeeded without a texture")
	}
	if c.fault() != nil || c.Stats().WriteFlushes != flushes+1 {
		t.Fatalf("fault %v, WriteFlushes %d, want a healthy flush", c.fault(), c.Stats().WriteFlushes-flushes)
	}
}

func TestValidateSceneClipMaskChains(t *testing.T) {
	chain := func(n int) []scene.ClipMask {
		masks := make([]scene.ClipMask, n)
		for i := range masks {
			masks[i] = scene.ClipMask{Rect: scene.Rect{W: 8, H: 8}, Radii: scene.UniformRadii(2), Parent: int32(i - 1)}
		}
		return masks
	}
	for _, tc := range []struct {
		name  string
		masks []scene.ClipMask
		head  int32
		ok    bool
	}{
		{"atCap", chain(scene.MaxClipMaskDepth), scene.MaxClipMaskDepth - 1, true},
		{"overCap", chain(scene.MaxClipMaskDepth + 1), scene.MaxClipMaskDepth, false},
		{"forwardParent", []scene.ClipMask{{Parent: 0}}, 0, false},
		{"headOutOfRange", chain(2), 2, false},
	} {
		sc := &scene.Scene{Width: 8, Height: 8, ClipMasks: tc.masks,
			Clips: []scene.Clip{{Rect: scene.Rect{W: 8, H: 8}, MaskIndex: tc.head}},
			Cmds:  []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}},
		}
		if err := validateScene(sc); (err == nil) != tc.ok {
			t.Errorf("%s: validateScene = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

func TestClipCullEmptyScissorAndComposite(t *testing.T) {
	c, _ := recordingContext(t)
	mask := []scene.ClipMask{{Rect: scene.Rect{W: 40, H: 40}, Radii: scene.UniformRadii(6), Parent: -1}}
	// An empty scissor under a mask drops the draws.
	sc := scene.Scene{Width: 200, Height: 200, Clear: black, ClipMasks: mask,
		Quads: []scene.Quad{{Bounds: scene.Rect{W: 40, H: 40}, Fill: white}},
		Clips: []scene.Clip{{Rect: scene.Rect{X: 10, Y: 10}, MaskIndex: 0}},
		Cmds:  []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
	}
	if got := quadClips(t, c, &sc); len(got) != 0 {
		t.Fatalf("quads under an empty scissor = %v, want none", got)
	}
	// A layer composited outside its parent's scissor is not composited.
	sc = scene.Scene{Width: 200, Height: 200, Clear: black, ClipMasks: mask,
		Quads:  []scene.Quad{{Bounds: scene.Rect{X: 100, Y: 100, W: 20, H: 20}, Fill: white}},
		Layers: []scene.Layer{plainLayer(scene.Rect{X: 100, Y: 100, W: 20, H: 20}, 1)},
		Clips:  []scene.Clip{{Rect: scene.Rect{W: 40, H: 40}, MaskIndex: 0}, {Rect: scene.Rect{X: 100, Y: 100, W: 20, H: 20}, MaskIndex: -1}},
		Cmds: []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdLayer, Start: 0, End: 1},
			{Kind: scene.CmdClip, Start: 1, End: 2}, {Kind: scene.CmdQuads, Start: 0, End: 1}, {Kind: scene.CmdLayerEnd, Start: 0, End: 1}},
	}
	prepareFrame(t, c, &sc, nil)
	if len(c.quadData) != 1 || len(c.layerData) != 0 {
		t.Fatalf("quads %d composites %d, want the page drawn and not composited", len(c.quadData), len(c.layerData))
	}
}

func TestCheckMaskTextureCapacity(t *testing.T) {
	c, _ := recordingContext(t)
	limit := maxImageSize * clipMasksPerRow
	masks := make([]clipMaskGPU, limit+1)
	c.clipMasks = masks[:limit]
	if err := c.checkMaskTexture(); err != nil {
		t.Fatalf("%d masks: %v", limit, err)
	}
	c.clipMasks = masks
	if err := c.checkMaskTexture(); err == nil {
		t.Fatalf("%d masks accepted", limit+1)
	}
	c.clipMasks = nil
}

// A mark taken inside a segment layer that closes empty stays valid: the
// frame rewound to it and finished normally passes validation.
func TestPrepareRewindIntoClosedEmptySegment(t *testing.T) {
	c, _ := recordingContext(t)
	var sc scene.Scene
	sc.Reset(200, 200, black)
	for range scene.MaxClipMaskDepth + 1 {
		sc.PushRoundedClip(scene.Rect{W: 200, H: 200}, scene.UniformRadii(8))
	}
	m := sc.Mark()
	sc.PopClip()
	sc.Rewind(m)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 40, H: 40}, Fill: white})
	for range scene.MaxClipMaskDepth + 1 {
		sc.PopClip()
	}
	prepareFrame(t, c, &sc, nil)
	if len(c.layerData) != 1 || len(c.quadData) != 1 {
		t.Fatalf("composites %d quads %d, want the segment with its quad", len(c.layerData), len(c.quadData))
	}
	// Closed empty and not rewound, the segment is kept and draws nothing.
	sc.Reset(200, 200, black)
	for range scene.MaxClipMaskDepth + 1 {
		sc.PushRoundedClip(scene.Rect{W: 200, H: 200}, scene.UniformRadii(8))
	}
	for range scene.MaxClipMaskDepth + 1 {
		sc.PopClip()
	}
	prepareFrame(t, c, &sc, nil)
	if len(sc.Layers) != 1 || len(c.layerData) != 0 || len(c.pages) != 0 {
		t.Fatalf("scene layers %d, composites %d, pages %d: want one hidden segment", len(sc.Layers), len(c.layerData), len(c.pages))
	}
}
