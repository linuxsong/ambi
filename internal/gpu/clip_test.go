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
			// Huge coordinates covering the finite scissor are classified full in float64 and skipped.
			{"huge", scene.ClipMask{Rect: scene.Rect{X: -3e38, Y: -3e38, W: 3.2e38, H: 3.2e38}, Radii: scene.UniformRadii(4), Parent: -1}, 1, -1},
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

func TestLargeCoordClipClassificationAndClamping(t *testing.T) {
	c, _ := recordingContext(t)
	scissor64 := scissorBox(0, 0, 64, 64)

	t.Run("fullCoverageBoxAndHugeArc", func(t *testing.T) {
		cases := []struct {
			name string
			mask scene.ClipMask
		}{
			{
				name: "hugeBoxSmallRadii",
				mask: scene.ClipMask{Rect: scene.Rect{X: -2e20, Y: -2e20, W: 4e20, H: 4e20}, Radii: scene.UniformRadii(20), Parent: -1},
			},
			{
				// TL circle center (1.4e20, 2.0e20), radius 2.5e20: hypot(1.4e20, 2.0e20) ~= 2.441e20 < 2.5e20.
				name: "insideHugeTLArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -1.1e20, Y: -0.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{2.5e20, 0, 0, 0}, Parent: -1},
			},
			{
				// TR circle center (-1.4e20, 2.0e20), radius 2.5e20.
				name: "insideHugeTRArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -3.9e20, Y: -0.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{0, 2.5e20, 0, 0}, Parent: -1},
			},
			{
				// BR circle center (-1.4e20, -2.0e20), radius 2.5e20.
				name: "insideHugeBRArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -3.9e20, Y: -4.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{0, 0, 2.5e20, 0}, Parent: -1},
			},
			{
				// BL circle center (1.4e20, -2.0e20), radius 2.5e20.
				name: "insideHugeBLArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -1.1e20, Y: -4.5e20, W: 5e20, H: 5e20}, Radii: [4]float32{0, 0, 0, 2.5e20}, Parent: -1},
			},
			{
				// Inset mask covering scissor deep inside a huge TL ellipse corner.
				name: "insideHugeTLInsetEllipse",
				mask: scene.ClipMask{
					Rect:   scene.Rect{X: -1.1e20, Y: -0.5e20, W: 5e20, H: 5e20},
					Radii:  [4]float32{2.5e20, 0, 0, 0},
					Insets: [4]float32{4, 4, 4, 4},
					Parent: -1,
				},
			},
			{
				// Inset mask covering scissor deep inside a huge BR ellipse corner.
				name: "insideHugeBRInsetEllipse",
				mask: scene.ClipMask{
					Rect:   scene.Rect{X: -3.9e20, Y: -4.5e20, W: 5e20, H: 5e20},
					Radii:  [4]float32{0, 0, 2.5e20, 0},
					Insets: [4]float32{4, 4, 4, 4},
					Parent: -1,
				},
			},
		}
		for _, tc := range cases {
			sc := scene.Scene{
				Width: 64, Height: 64, Clear: black,
				Quads:     []scene.Quad{{Bounds: scene.Rect{X: 8, Y: 8, W: 48, H: 48}, Fill: white}},
				Clips:     []scene.Clip{{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0}},
				ClipMasks: []scene.ClipMask{tc.mask},
				Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
			}
			got := quadClips(t, c, &sc)
			if len(got) != 1 || got[0] != -1 || len(c.clipMasks) != 0 {
				t.Fatalf("%s: clips=%v uploaded=%d, want [-1] and 0 uploaded", tc.name, got, len(c.clipMasks))
			}
		}
	})

	t.Run("emptyDisjointAndOutsideHugeArcs", func(t *testing.T) {
		cases := []struct {
			name string
			mask scene.ClipMask
		}{
			{
				name: "disjointFarPositive",
				mask: scene.ClipMask{Rect: scene.Rect{X: 2e20, Y: 2e20, W: 100, H: 100}, Radii: scene.UniformRadii(20), Parent: -1},
			},
			{
				name: "disjointFarNegative",
				mask: scene.ClipMask{Rect: scene.Rect{X: -2e20, Y: -2e20, W: 1e20, H: 1e20}, Radii: scene.UniformRadii(20), Parent: -1},
			},
			{
				// Scissor lies inside [0, 4e20]^2 but outside the TL r=2e20 circle (dist ~= 2.828e20 > 2e20).
				name: "outsideHugeTLArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: 0, Y: 0, W: 4e20, H: 4e20}, Radii: [4]float32{2e20, 0, 0, 0}, Parent: -1},
			},
			{
				name: "outsideHugeTRArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -4e20, Y: 0, W: 4e20, H: 4e20}, Radii: [4]float32{0, 2e20, 0, 0}, Parent: -1},
			},
			{
				name: "outsideHugeBRArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: -4e20, Y: -4e20, W: 4e20, H: 4e20}, Radii: [4]float32{0, 0, 2e20, 0}, Parent: -1},
			},
			{
				name: "outsideHugeBLArc",
				mask: scene.ClipMask{Rect: scene.Rect{X: 0, Y: -4e20, W: 4e20, H: 4e20}, Radii: [4]float32{0, 0, 0, 2e20}, Parent: -1},
			},
			{
				name: "outsideHugeInsetEllipse",
				mask: scene.ClipMask{
					Rect:   scene.Rect{X: 0, Y: 0, W: 4e20, H: 4e20},
					Radii:  [4]float32{2e20, 0, 0, 0},
					Insets: [4]float32{4, 4, 4, 4},
					Parent: -1,
				},
			},
			{
				name: "emptyLargeInsetBox",
				mask: scene.ClipMask{
					Rect:   scene.Rect{X: -2e20, Y: -2e20, W: 4e20, H: 4e20},
					Radii:  scene.UniformRadii(16),
					Insets: [4]float32{0, 2.5e20, 0, 2.5e20},
					Parent: -1,
				},
			},
			{
				// w-right > left holds, but at X=2e20 float64 bx0 and bx1 collapse to the same value.
				name: "collapsedLargeInsetBox",
				mask: scene.ClipMask{
					Rect:   scene.Rect{X: 2e20, Y: 0, W: 100, H: 100},
					Radii:  scene.UniformRadii(8),
					Insets: [4]float32{0, 10, 0, 10},
					Parent: -1,
				},
			},
		}
		for _, tc := range cases {
			sc := scene.Scene{
				Width: 64, Height: 64, Clear: black,
				Quads:     []scene.Quad{{Bounds: scene.Rect{X: 8, Y: 8, W: 48, H: 48}, Fill: white}},
				Clips:     []scene.Clip{{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0}},
				ClipMasks: []scene.ClipMask{tc.mask},
				Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 1}},
			}
			if got := quadClips(t, c, &sc); len(got) != 0 {
				t.Fatalf("%s: clips=%v, want all draws culled", tc.name, got)
			}
		}
	})

	t.Run("straightEdgeSafeBoxAndPerDrawReduction", func(t *testing.T) {
		sc := scene.Scene{
			Width: 64, Height: 64, Clear: black,
			Quads: []scene.Quad{
				{Bounds: scene.Rect{X: 2, Y: 10, W: 10, H: 20}, Fill: white},  // strictly left of x=20 -> culled
				{Bounds: scene.Rect{X: 15, Y: 10, W: 12, H: 20}, Fill: white}, // crosses x=20 -> masked
				{Bounds: scene.Rect{X: 30, Y: 10, W: 20, H: 20}, Fill: white}, // strictly right of x=20 -> full (-1)
			},
			Clips:     []scene.Clip{{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0}},
			ClipMasks: []scene.ClipMask{{Rect: scene.Rect{X: 20, Y: -2e20, W: 2e20, H: 4e20}, Radii: scene.UniformRadii(16), Parent: -1}},
			Cmds:      []scene.Cmd{{Kind: scene.CmdClip, Start: 0, End: 1}, {Kind: scene.CmdQuads, Start: 0, End: 3}},
		}
		got := quadClips(t, c, &sc)
		if len(got) != 2 || got[0] != 0 || got[1] != -1 {
			t.Fatalf("clips = %v, want [0 -1] after culling left quad", got)
		}
		if len(c.clipMasks) != 1 {
			t.Fatalf("uploaded %d masks, want 1", len(c.clipMasks))
		}
		m := c.clipMasks[0]
		if m.rect[0] != 20 || m.rect[1] != -64 || m.rect[2] != 108 || m.rect[3] != 192 {
			t.Fatalf("clamped rect = %v, want [20 -64 108 192]", m.rect)
		}
		if !hasPositive4(m.radii) {
			t.Fatalf("clamped radii = %v, want non-zero sentinel radius to keep straight edge active", m.radii)
		}
	})

	t.Run("nearCornerPreservedAndSentinelCorners", func(t *testing.T) {
		// TL small corner inside scissor, far right/bottom edges clamped.
		eTL := newClipElement(0, scene.ClipMask{
			Rect: scene.Rect{X: 20, Y: 20, W: 2e20, H: 2e20}, Radii: scene.UniformRadii(16), Parent: -1,
		}, 0, 0, scissor64)
		if !eTL.clamped || eTL.mask.rect != [4]float32{20, 20, 108, 108} || eTL.mask.radii != [4]float32{16, 0, 0, 0} {
			t.Fatalf("TL clamped = %v rect=%v radii=%v", eTL.clamped, eTL.mask.rect, eTL.mask.radii)
		}
		// Cancellation-safe right/bottom edges with layer offset dx=32, dy=32 preserve BR corner.
		eBR := newClipElement(0, scene.ClipMask{
			Rect: scene.Rect{X: -2e20, Y: -2e20, W: 2e20, H: 2e20}, Radii: scene.UniformRadii(16), Parent: -1,
		}, 32, 32, scissor64)
		if !eBR.clamped || eBR.mask.rect != [4]float32{-64, -64, 96, 96} || eBR.mask.radii != [4]float32{0, 0, 16, 0} {
			t.Fatalf("BR clamped = %v rect=%v radii=%v", eBR.clamped, eBR.mask.rect, eBR.mask.radii)
		}
		// Only right edge clamped (sentinel on TR).
		eOnlyR := newClipElement(0, scene.ClipMask{
			Rect: scene.Rect{X: 10, Y: 10, W: 2e20, H: 40}, Radii: [4]float32{0, 12, 0, 0}, Parent: -1,
		}, 0, 0, scissor64)
		if !eOnlyR.clamped || eOnlyR.mask.radii[1] <= 0 || eOnlyR.mask.rect[0] != 10 || eOnlyR.mask.rect[2] != 118 {
			t.Fatalf("only-right clamped = %v rect=%v radii=%v", eOnlyR.clamped, eOnlyR.mask.rect, eOnlyR.mask.radii)
		}
		// Only bottom edge clamped (sentinel on BR).
		eOnlyB := newClipElement(0, scene.ClipMask{
			Rect: scene.Rect{X: 10, Y: 10, W: 40, H: 2e20}, Radii: [4]float32{0, 0, 12, 0}, Parent: -1,
		}, 0, 0, scissor64)
		if !eOnlyB.clamped || eOnlyB.mask.radii[2] <= 0 || eOnlyB.mask.rect[1] != 10 || eOnlyB.mask.rect[3] != 118 {
			t.Fatalf("only-bottom clamped = %v rect=%v radii=%v", eOnlyB.clamped, eOnlyB.mask.rect, eOnlyB.mask.radii)
		}
	})

	t.Run("hugeArcCrossingScissorLeavesMaskUnclamped", func(t *testing.T) {
		// TL circle center (1.5e20, 2.0e20), radius 2.5e20: arc passes right through (0, 0).
		m := scene.ClipMask{
			Rect:  scene.Rect{X: -1e20, Y: -0.5e20, W: 5e20, H: 5e20},
			Radii: [4]float32{2.5e20, 16, 16, 16},
		}
		e := newClipElement(0, m, 0, 0, scissor64)
		if e.clamped || e.outer.empty() || e.full(scissor64) {
			t.Fatalf("crossing huge arc should stay unclamped and active: clamped=%v outer=%v full=%v", e.clamped, e.outer, e.full(scissor64))
		}
		if e.mask.radii[0] != 2.5e20 {
			t.Fatalf("huge arc radius altered: got %v, want 2.5e20", e.mask.radii[0])
		}
		// Inset huge arc crossing scissor (only partial coverage in ellipse corner).
		mIns := scene.ClipMask{
			Rect:   scene.Rect{X: -1e20, Y: -0.5e20, W: 5e20, H: 5e20},
			Radii:  [4]float32{2.5e20, 0, 0, 0},
			Insets: [4]float32{4, 4, 4, 4},
		}
		eIns := newClipElement(0, mIns, 0, 0, scissor64)
		if eIns.clamped || eIns.outer.empty() || eIns.full(scissor64) {
			t.Fatalf("crossing huge inset ellipse should stay unclamped and active: clamped=%v outer=%v full=%v", eIns.clamped, eIns.outer, eIns.full(scissor64))
		}
	})

	t.Run("hugeInsetsPullAndSquareSentinel", func(t *testing.T) {
		// Near TL ellipse preserved, far right/bottom edges clamped with insets cleared.
		eNear := newClipElement(0, scene.ClipMask{
			Rect:   scene.Rect{X: 20, Y: 20, W: 2e20, H: 2e20},
			Radii:  scene.UniformRadii(20),
			Insets: [4]float32{4, 4, 4, 4},
		}, 0, 0, scissor64)
		if !eNear.clamped || eNear.mask.rect != [4]float32{20, 20, 108, 108} ||
			eNear.mask.radii != [4]float32{20, 0, 0, 0} || eNear.mask.insets != [4]float32{4, 0, 0, 4} {
			t.Fatalf("inset near corner: clamped=%v rect=%v radii=%v insets=%v",
				eNear.clamped, eNear.mask.rect, eNear.mask.radii, eNear.mask.insets)
		}
		// Each side with a huge inset (> clipSafeCoordLimit) canceling to an interior edge inside
		// scissor (no clampL/R/T/B, square corners only): verify inner contour edges stay exact
		// and a matched sentinel inset+radius keeps the mask active.
		for _, tc := range []struct {
			name   string
			mask   scene.ClipMask
			wantBx [4]float32 // bx0, by0, bx1, by1
		}{
			{
				name: "hugeLeftInset",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: -1e7, Y: 10, W: 1e7 + 40, H: 40}, Radii: scene.UniformRadii(16),
					Insets: [4]float32{0, 20, 0, 1e7 + 10},
				},
				wantBx: [4]float32{10, 10, 20, 50},
			},
			{
				name: "hugeRightInset",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: 10, Y: 10, W: 1e7 + 40, H: 40}, Radii: scene.UniformRadii(16),
					Insets: [4]float32{0, 1e7 + 10, 0, 20},
				},
				wantBx: [4]float32{30, 10, 40, 50},
			},
			{
				name: "hugeTopInset",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: 10, Y: -1e7, W: 40, H: 1e7 + 50}, Radii: scene.UniformRadii(16),
					Insets: [4]float32{1e7 + 10, 0, 20, 0},
				},
				wantBx: [4]float32{10, 10, 50, 30},
			},
			{
				name: "hugeBottomInset",
				mask: scene.ClipMask{
					Rect: scene.Rect{X: 10, Y: 10, W: 40, H: 1e7 + 40}, Radii: scene.UniformRadii(16),
					Insets: [4]float32{20, 0, 1e7 + 10, 0},
				},
				wantBx: [4]float32{10, 30, 50, 40},
			},
		} {
			e := newClipElement(0, tc.mask, 0, 0, scissor64)
			if !e.clamped || !hasPositive4(e.mask.radii) {
				t.Fatalf("%s: clamped=%v radii=%v", tc.name, e.clamped, e.mask.radii)
			}
			gotBx0 := e.mask.rect[0] + e.mask.insets[3]
			gotBy0 := e.mask.rect[1] + e.mask.insets[0]
			gotBx1 := e.mask.rect[0] + e.mask.rect[2] - e.mask.insets[1]
			gotBy1 := e.mask.rect[1] + e.mask.rect[3] - e.mask.insets[2]
			if [4]float32{gotBx0, gotBy0, gotBx1, gotBy1} != tc.wantBx {
				t.Fatalf("%s: inner box = %v, want %v (mask %+v)", tc.name, [4]float32{gotBx0, gotBy0, gotBx1, gotBy1}, tc.wantBx, e.mask)
			}
		}
	})

	t.Run("sameMaskAcrossDifferentScissorsNoCachePoisoning", func(t *testing.T) {
		// One scene ClipMask reused under two disjoint scissors on the same layer:
		// each scissor must upload its own clamped safe box instead of reusing the first.
		sc := scene.Scene{
			Width: 128, Height: 512, Clear: black,
			Quads: []scene.Quad{
				{Bounds: scene.Rect{X: 15, Y: 10, W: 20, H: 20}, Fill: white},
				{Bounds: scene.Rect{X: 15, Y: 410, W: 20, H: 20}, Fill: white},
			},
			Clips: []scene.Clip{
				{Rect: scene.Rect{X: 0, Y: 0, W: 64, H: 64}, MaskIndex: 0},
				{Rect: scene.Rect{X: 0, Y: 400, W: 64, H: 64}, MaskIndex: 0},
			},
			ClipMasks: []scene.ClipMask{
				{Rect: scene.Rect{X: 20, Y: -2e20, W: 2e20, H: 4e20}, Radii: scene.UniformRadii(16), Parent: -1},
			},
			Cmds: []scene.Cmd{
				{Kind: scene.CmdClip, Start: 0, End: 1},
				{Kind: scene.CmdQuads, Start: 0, End: 1},
				{Kind: scene.CmdClip, Start: 1, End: 2},
				{Kind: scene.CmdQuads, Start: 1, End: 2},
			},
		}
		got := quadClips(t, c, &sc)
		if len(got) != 2 || got[0] == got[1] || got[0] < 0 || got[1] < 0 {
			t.Fatalf("clips across two scissors = %v, want two distinct non-negative mask indices", got)
		}
		m0, m1 := c.clipMasks[int(got[0])], c.clipMasks[int(got[1])]
		if m0.rect[1] != -64 || m1.rect[1] != 336 {
			t.Fatalf("clamped y0 = (%v, %v), want (-64, 336)", m0.rect[1], m1.rect[1])
		}
	})

	t.Run("emptyAndUnboundedScissorGuards", func(t *testing.T) {
		m := scene.ClipMask{Rect: scene.Rect{X: -2e20, Y: -2e20, W: 4e20, H: 4e20}, Radii: scene.UniformRadii(16), Parent: -1}
		eEmpty := newClipElement(0, m, 0, 0, clipBoxNone)
		if !eEmpty.outer.empty() {
			t.Fatalf("empty scissor outer = %v, want empty", eEmpty.outer)
		}
		eInf := newClipElement(0, m, 0, 0, clipBoxAll)
		if eInf.clamped || eInf.outer.empty() || eInf.full(scissor64) {
			t.Fatalf("unbounded scissor should stay conservative: clamped=%v outer=%v full=%v", eInf.clamped, eInf.outer, eInf.full(scissor64))
		}
		// Large circle (span > clipSafeCoordLimit, radius <= clipSafeCoordLimit) centered at (32, 32):
		// all four corner quadrants meet inside scissor so no edge can be clamped, yet full coverage is detected.
		eAllActive := newClipElement(0, scene.ClipMask{
			Rect: scene.Rect{X: -524968, Y: -524968, W: 1050000, H: 1050000}, Radii: scene.UniformRadii(525000), Parent: -1,
		}, 0, 0, scissor64)
		if eAllActive.clamped || !eAllActive.full(scissor64) {
			t.Fatalf("all-active large circle: clamped=%v full=%v, want false/true", eAllActive.clamped, eAllActive.full(scissor64))
		}
		// Switching back to the same unclamped clip hits Context.clipChains cache.
		sc := scene.Scene{
			Width: 64, Height: 64, Clear: black,
			Quads: []scene.Quad{
				{Bounds: scene.Rect{X: 0, Y: 0, W: 20, H: 20}, Fill: white},
				{Bounds: scene.Rect{X: 0, Y: 0, W: 20, H: 20}, Fill: white},
			},
			Clips: []scene.Clip{
				{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: 0},
				{Rect: scene.Rect{W: 64, H: 64}, MaskIndex: -1},
			},
			ClipMasks: []scene.ClipMask{
				{Rect: scene.Rect{W: 64, H: 64}, Radii: scene.UniformRadii(16), Parent: -1},
			},
			Cmds: []scene.Cmd{
				{Kind: scene.CmdClip, Start: 0, End: 1},
				{Kind: scene.CmdQuads, Start: 0, End: 1},
				{Kind: scene.CmdClip, Start: 1, End: 2},
				{Kind: scene.CmdClip, Start: 0, End: 1},
				{Kind: scene.CmdQuads, Start: 1, End: 2},
			},
		}
		got := quadClips(t, c, &sc)
		if len(got) != 2 || got[0] != 0 || got[1] != 0 {
			t.Fatalf("reselected unclamped clip indices = %v, want [0 0]", got)
		}
	})
}
