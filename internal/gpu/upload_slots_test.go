package gpu

import (
	"errors"
	"fmt"
	"image"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

type multiSlotTestDevice struct {
	*webgputest.Device
	maxInFlight int
}

func (d *multiSlotTestDevice) MaxInFlight() int { return d.maxInFlight }

type multiSlotZeroAllocDevice struct {
	zeroAllocRecordDevice
	maxInFlight int
}

func (d *multiSlotZeroAllocDevice) MaxInFlight() int { return d.maxInFlight }

func newStrictMultiSlotContext(tb testing.TB, k int) (*Context, *webgputest.Device) {
	tb.Helper()
	base := webgputest.New()
	base.Strict = true
	dev := &multiSlotTestDevice{Device: base, maxInFlight: k}
	c, err := NewContext(dev)
	if err != nil {
		tb.Fatalf("NewContext(k=%d): %v", k, err)
	}
	tb.Cleanup(func() {
		c.Close()
		if len(base.Violations) > 0 {
			tb.Errorf("strict device violations (k=%d): %v", k, base.Violations)
		}
	})
	return c, base
}

func buildAllResourcesScene() (*scene.Scene, *fakeRaster) {
	raster := newFakeRaster()
	raster.solid('A', 8, 12, 255)
	pixels := solidImage(8, 8, rgba(green))
	mask := coverageMask(8, 8)

	var sc scene.Scene
	sc.Reset(160, 120, black)
	sc.PushRoundedClip(scene.Rect{X: 4, Y: 4, W: 152, H: 112}, scene.UniformRadii(10))
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 8, Y: 8, W: 64, H: 48}, Radii: scene.UniformRadii(6), Blur: 6, Color: scene.Color{A: 0.5}})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 8, W: 64, H: 48}, Radii: scene.UniformRadii(6), Fill: white})
	sc.AddGlyph(scene.Glyph{Key: key('A'), X: 16, Y: 28, Color: black})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 80, Y: 10, W: 24, H: 24}, Src: pixels, Key: 1, Opacity: 1})
	sc.AddMask(scene.Mask{X: 112, Y: 10, Src: mask, Key: 2, Color: blue})
	sc.AddGradMask(scene.GradMask{
		X: 128, Y: 10, Src: mask, Key: 2,
		T0: 0, GX: 0.125, Opacity: 0.9,
		C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
	})
	// Two overlapping primitives prevent single-primitive layer elision so
	// layer pages, layerViews, and slot @group(0) bind groups are all exercised.
	sc.PushLayer(plainLayer(scene.Rect{X: 12, Y: 60, W: 120, H: 44}, 0.8))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 16, Y: 64, W: 40, H: 24}, Fill: red})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 24, Y: 68, W: 40, H: 24}, Fill: green})
	sc.PopLayer()
	sc.PopClip()
	return &sc, raster
}

func submitPreparedFrame(tb testing.TB, c *Context, d *webgputest.Device, sc *scene.Scene, raster scene.GlyphRasterizer) {
	tb.Helper()
	if err := c.prepare(sc, raster, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		tb.Fatalf("prepare: %v", err)
	}
	tex := d.CreateTexture(webgpu.TextureDescriptor{
		Label:  "test target",
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: uint32(sc.Width), Height: uint32(sc.Height), DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		tb.Fatal("CreateTexture returned 0")
	}
	defer d.ReleaseTexture(tex)
	view := d.CreateTextureView(tex)
	if view == 0 {
		tb.Fatal("CreateTextureView returned 0")
	}
	defer d.ReleaseTextureView(view)
	enc := d.CreateCommandEncoder()
	if enc == 0 {
		tb.Fatal("CreateCommandEncoder returned 0")
	}
	defer d.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
		tb.Fatalf("encode: %v", err)
	}
	if err := c.submit(enc); err != nil {
		tb.Fatalf("submit: %v", err)
	}
}

func TestUploadSlotCountNormalization(t *testing.T) {
	t.Run("plain_device_defaults_to_1", func(t *testing.T) {
		c, _ := recordingContext(t)
		if c.slotCount != 1 {
			t.Fatalf("slotCount = %d, want 1", c.slotCount)
		}
	})
	for _, tc := range []struct {
		maxInFlight int
		want        int
	}{
		{-1, 1},
		{0, 1},
		{1, 1},
		{2, 2},
		{3, 3},
		{4, 4},
		{8, maxUploadSlots},
	} {
		t.Run(fmt.Sprintf("maxInFlight=%d", tc.maxInFlight), func(t *testing.T) {
			c, _ := newStrictMultiSlotContext(t, tc.maxInFlight)
			if c.slotCount != tc.want {
				t.Fatalf("slotCount = %d, want %d", c.slotCount, tc.want)
			}
			for i := range c.slotCount {
				if c.uploadSlots[i].viewport == 0 {
					t.Fatalf("slot %d viewport was not initialized", i)
				}
			}
			for i := c.slotCount; i < maxUploadSlots; i++ {
				if c.uploadSlots[i].viewport != 0 {
					t.Fatalf("unused slot %d viewport = %d, want 0", i, c.uploadSlots[i].viewport)
				}
			}
		})
	}
}

type slotHandleSnapshot struct {
	viewport    webgpu.Buffer
	quads       webgpu.Buffer
	glyphs      webgpu.Buffer
	shadows     webgpu.Buffer
	images      webgpu.Buffer
	masks       webgpu.Buffer
	gradMasks   webgpu.Buffer
	layers      webgpu.Buffer
	layerViews  webgpu.Buffer
	maskTex     webgpu.Texture
	maskTexView webgpu.TextureView
	mainGroup   webgpu.BindGroup
	slotGroup0  webgpu.BindGroup
}

func snapshotSlotHandles(s *frameUploadSlot) slotHandleSnapshot {
	var sg webgpu.BindGroup
	if len(s.slots) > 0 {
		sg = s.slots[0].group
	}
	return slotHandleSnapshot{
		viewport:    s.viewport,
		quads:       s.quads.buffer,
		glyphs:      s.glyphs.buffer,
		shadows:     s.shadows.buffer,
		images:      s.images.buffer,
		masks:       s.masks.buffer,
		gradMasks:   s.gradMasks.buffer,
		layers:      s.layers.buffer,
		layerViews:  s.layerViews.buffer,
		maskTex:     s.maskTex,
		maskTexView: s.maskTexView,
		mainGroup:   s.mainGroup,
		slotGroup0:  sg,
	}
}

func assertSnapshotAllNonZero(t *testing.T, idx int, snap slotHandleSnapshot) {
	t.Helper()
	if snap.viewport == 0 || snap.quads == 0 || snap.glyphs == 0 || snap.shadows == 0 ||
		snap.images == 0 || snap.masks == 0 || snap.gradMasks == 0 || snap.layers == 0 || snap.layerViews == 0 ||
		snap.maskTex == 0 || snap.maskTexView == 0 || snap.mainGroup == 0 || snap.slotGroup0 == 0 {
		t.Fatalf("slot %d missing handle in snapshot: %+v", idx, snap)
	}
}

func assertSnapshotsDisjoint(t *testing.T, i, j int, a, b slotHandleSnapshot) {
	t.Helper()
	if a.viewport == b.viewport || a.quads == b.quads || a.glyphs == b.glyphs ||
		a.shadows == b.shadows || a.images == b.images || a.masks == b.masks || a.gradMasks == b.gradMasks ||
		a.layers == b.layers || a.layerViews == b.layerViews ||
		a.maskTex == b.maskTex || a.maskTexView == b.maskTexView ||
		a.mainGroup == b.mainGroup || a.slotGroup0 == b.slotGroup0 {
		t.Fatalf("slots %d and %d share writable handle: a=%+v b=%+v", i, j, a, b)
	}
}

func TestUploadSlotsRotationIsolationAndBounds(t *testing.T) {
	for _, k := range []int{1, 3, 4} {
		t.Run(fmt.Sprintf("K=%d", k), func(t *testing.T) {
			c, d := newStrictMultiSlotContext(t, k)
			sc, raster := buildAllResourcesScene()

			var snaps []slotHandleSnapshot
			var sharedAtlas webgpu.Texture
			var sharedImage webgpu.Texture
			var sharedMaskPage webgpu.Texture
			var sharedLayer webgpu.Texture

			// Step through slots 0..k-1 (boundary K).
			for i := range k {
				if c.slotIdx != i {
					t.Fatalf("before frame %d: slotIdx = %d, want %d", i, c.slotIdx, i)
				}
				submitPreparedFrame(t, c, d, sc, raster)
				snap := snapshotSlotHandles(&c.uploadSlots[i])
				assertSnapshotAllNonZero(t, i, snap)
				for prev := range i {
					assertSnapshotsDisjoint(t, prev, i, snaps[prev], snap)
				}
				snaps = append(snaps, snap)
				if i == 0 {
					sharedAtlas = c.atlas.texture
					sharedImage = c.cache.entries[1].texture
					sharedMaskPage = c.maskCache.pages[0].texture
					sharedLayer = c.layerPool[0].texture
				} else if c.atlas.texture != sharedAtlas || c.cache.entries[1].texture != sharedImage ||
					c.maskCache.pages[0].texture != sharedMaskPage || c.layerPool[0].texture != sharedLayer {
					// Persistent caches must stay shared across upload slots.
					t.Fatalf("frame %d duplicated persistent cache texture across slots", i)
				}
			}

			// Boundary K+1 wraps back to slot 0 and reuses its handles.
			if c.slotIdx != 0 {
				t.Fatalf("after %d frames: slotIdx = %d, want 0", k, c.slotIdx)
			}
			for round := range 2 {
				for i := range k {
					submitPreparedFrame(t, c, d, sc, raster)
					got := snapshotSlotHandles(&c.uploadSlots[i])
					if got != snaps[i] {
						t.Fatalf("round %d slot %d handles changed: got=%+v want=%+v", round, i, got, snaps[i])
					}
				}
			}

			// Independent dynamic growth/shrink per slot: grow only slot 0's quads,
			// then drive enough idle frames for slot 0 to shrink without affecting slots 1..k-1.
			if k > 1 {
				var big scene.Scene
				big.Reset(160, 120, black)
				for range int(minInstanceBuffer/quadStride) + 1 {
					big.AddQuad(scene.Quad{Bounds: scene.Rect{W: 4, H: 4}, Fill: white})
				}
				submitPreparedFrame(t, c, d, &big, nil)
				if c.uploadSlots[0].quads.size <= minInstanceBuffer {
					t.Fatalf("slot 0 quads did not grow: size=%d", c.uploadSlots[0].quads.size)
				}
				for i := 1; i < k; i++ {
					if c.uploadSlots[i].quads.size != minInstanceBuffer {
						t.Fatalf("slot %d quads size = %d, want untouched %d", i, c.uploadSlots[i].quads.size, minInstanceBuffer)
					}
				}
				grownSize := c.uploadSlots[0].quads.size
				var empty scene.Scene
				empty.Reset(160, 120, black)
				// Advance through k-1 idle frames first so slot 0 starts its shrink window on the next cycle.
				for range (instanceShrinkFrames+1)*k - 1 {
					submitPreparedFrame(t, c, d, &empty, nil)
				}
				if c.uploadSlots[0].quads.size != grownSize/2 {
					t.Fatalf("slot 0 quads size after shrink window = %d, want %d", c.uploadSlots[0].quads.size, grownSize/2)
				}
				for i := 1; i < k; i++ {
					if c.uploadSlots[i].quads.size != minInstanceBuffer {
						t.Fatalf("slot %d quads size after shrink = %d, want %d", i, c.uploadSlots[i].quads.size, minInstanceBuffer)
					}
				}
			}
		})
	}
}

func TestUploadSlotsRedrawAtlasAdvancesSlot(t *testing.T) {
	t.Run("success_rotates_slot_before_main_draw", func(t *testing.T) {
		c, d := newStrictMultiSlotContext(t, 3)
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()
		for _, id := range ids(0, 9) {
			f.solid(id, 8, 8, 255)
			if _, err := c.glyph(key(id), f); err != nil {
				t.Fatal(err)
			}
		}

		slot0GlyphsBefore := c.uploadSlots[0].glyphs.buffer
		d.Calls = nil
		sc := listScene(f, 20, 6, 7, 8)
		submitPreparedFrame(t, c, d, sc, f)

		if c.Stats().AtlasEvictions != 1 {
			t.Fatalf("AtlasEvictions = %d, want 1", c.Stats().AtlasEvictions)
		}
		if c.slotIdx != 2 {
			t.Fatalf("slotIdx after redrawAtlas + main submit = %d, want 2", c.slotIdx)
		}
		s0, s1 := &c.uploadSlots[0], &c.uploadSlots[1]
		if s0.glyphs.buffer == 0 || s0.glyphs.buffer == slot0GlyphsBefore {
			t.Fatalf("slot 0 glyphs buffer was not populated by redrawAtlas: %d", s0.glyphs.buffer)
		}
		if s1.glyphs.buffer == 0 || s1.glyphs.buffer == s0.glyphs.buffer {
			t.Fatalf("main draw did not use distinct slot 1 glyphs buffer: s0=%d s1=%d", s0.glyphs.buffer, s1.glyphs.buffer)
		}
		if s0.viewport == s1.viewport {
			t.Fatalf("slots share viewport buffer: %d", s0.viewport)
		}

		var submitBufs [2]struct {
			viewport webgpu.Buffer
			glyphs   webgpu.Buffer
		}
		submitIdx := 0
		var lastVP webgpu.Buffer
		var lastGlyph webgpu.Buffer
		for _, call := range d.Calls {
			switch call.Method {
			case "WriteBuffer":
				if call.Handle == uint64(s0.viewport) || call.Handle == uint64(s1.viewport) {
					lastVP = webgpu.Buffer(call.Handle)
				}
				if call.Handle == uint64(s0.glyphs.buffer) || call.Handle == uint64(s1.glyphs.buffer) {
					lastGlyph = webgpu.Buffer(call.Handle)
				}
			case "Submit":
				if call.Handle != 0 && submitIdx < 2 {
					submitBufs[submitIdx].viewport = lastVP
					submitBufs[submitIdx].glyphs = lastGlyph
					submitIdx++
				}
			}
		}
		if submitIdx != 2 {
			t.Fatalf("non-empty Submit count = %d, want 2 (atlas redraw + main frame)", submitIdx)
		}
		if submitBufs[0].viewport != s0.viewport || submitBufs[0].glyphs != s0.glyphs.buffer {
			t.Fatalf("atlas redraw wrote wrong slot: got (%d,%d), want slot 0 (%d,%d)",
				submitBufs[0].viewport, submitBufs[0].glyphs, s0.viewport, s0.glyphs.buffer)
		}
		if submitBufs[1].viewport != s1.viewport || submitBufs[1].glyphs != s1.glyphs.buffer {
			t.Fatalf("main frame wrote wrong slot: got (%d,%d), want slot 1 (%d,%d)",
				submitBufs[1].viewport, submitBufs[1].glyphs, s1.viewport, s1.glyphs.buffer)
		}
	})

	t.Run("failure_does_not_advance_slot", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		fd := &failAtlasCreationZeroDevice{
			Device: base,
			failAt: 1,
		}
		ms := &multiSlotFailAtlasDevice{failAtlasCreationZeroDevice: fd, maxInFlight: 3}
		c, err := NewContext(ms)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c.Close()
			if len(base.Violations) > 0 {
				t.Errorf("strict violations: %v", base.Violations)
			}
		})
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()
		f.solid(1, 8, 8, 255)
		if _, err := c.glyph(key(1), f); err != nil {
			t.Fatal(err)
		}
		e := c.atlas.entries[key(1)]
		c.glyphData = append(c.glyphData[:0], glyphInstance{
			rect: [4]float32{0, 0, float32(e.w), float32(e.h)},
			uv:   [4]float32{float32(e.x), float32(e.y), 0, 0},
		})
		fd.armed = true
		if err := c.redrawAtlas(); err == nil {
			t.Fatal("expected redrawAtlas failure")
		}
		if c.slotIdx != 0 {
			t.Fatalf("failed redrawAtlas advanced slotIdx to %d, want 0", c.slotIdx)
		}
	})

	t.Run("post_write_failure_flushes_and_retry_reuses_slot", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		fd := &failNextEncoderZeroDevice{Device: base, maxInFlight: 3}
		c, err := NewContext(fd)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			c.Close()
			if len(base.Violations) > 0 {
				t.Errorf("strict violations: %v", base.Violations)
			}
		})
		c.atlas.initial, c.atlas.max = 32, 32
		f := newFakeRaster()
		f.solid(1, 8, 8, 255)
		if _, err := c.glyph(key(1), f); err != nil {
			t.Fatal(err)
		}
		e := c.atlas.entries[key(1)]
		c.glyphData = append(c.glyphData[:0], glyphInstance{
			rect: [4]float32{0, 0, float32(e.w), float32(e.h)},
			uv:   [4]float32{float32(e.x), float32(e.y), 0, 0},
		})
		base.Calls = nil
		flushesBefore := c.Stats().WriteFlushes
		fd.failNextEncoder = true
		if err := c.redrawAtlas(); err == nil {
			t.Fatal("expected redrawAtlas post-write encoder failure")
		}
		if c.DeviceError() != nil {
			t.Fatalf("healthy post-write encoder failure faulted device: %v", c.DeviceError())
		}
		if c.slotIdx != 0 {
			t.Fatalf("post-write failed redrawAtlas advanced slotIdx to %d, want 0", c.slotIdx)
		}
		if c.Stats().WriteFlushes != flushesBefore+1 {
			t.Fatalf("WriteFlushes = %d, want %d", c.Stats().WriteFlushes, flushesBefore+1)
		}
		var sawEmptySubmit bool
		for _, call := range base.Calls {
			if call.Method == "Submit" {
				if call.Handle != 0 {
					t.Fatalf("failed redrawAtlas issued non-empty Submit(%d)", call.Handle)
				}
				sawEmptySubmit = true
			}
		}
		if !sawEmptySubmit {
			t.Fatal("expected flushWrites empty Submit(0) after healthy post-write failure")
		}
		slot0Glyphs := c.uploadSlots[0].glyphs.buffer
		slot0Viewport := c.uploadSlots[0].viewport
		if slot0Glyphs == 0 {
			t.Fatal("expected slot 0 glyphs buffer to exist after WriteBuffer")
		}

		// Retrying on the healthy device reuses slot 0 and advances to slot 1 only on success.
		base.Calls = nil
		if err := c.redrawAtlas(); err != nil {
			t.Fatalf("retry redrawAtlas failed: %v", err)
		}
		if c.slotIdx != 1 {
			t.Fatalf("retry redrawAtlas slotIdx = %d, want 1", c.slotIdx)
		}
		if c.uploadSlots[0].glyphs.buffer != slot0Glyphs || c.uploadSlots[0].viewport != slot0Viewport {
			t.Fatal("retry redrawAtlas did not reuse slot 0 buffers")
		}
	})
}

type failNextEncoderZeroDevice struct {
	*webgputest.Device
	maxInFlight     int
	failNextEncoder bool
}

func (d *failNextEncoderZeroDevice) MaxInFlight() int { return d.maxInFlight }

func (d *failNextEncoderZeroDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	if d.failNextEncoder {
		d.failNextEncoder = false
		return 0
	}
	return d.Device.CreateCommandEncoder()
}

type multiSlotFailAtlasDevice struct {
	*failAtlasCreationZeroDevice
	maxInFlight int
}

func (d *multiSlotFailAtlasDevice) MaxInFlight() int { return d.maxInFlight }

func TestUploadSlotsNonSubmitsDoNotAdvanceSlot(t *testing.T) {
	c, d := newStrictMultiSlotContext(t, 3)

	// 1. resizeAtlas (CopyTextureToTexture only) must not advance slotIdx.
	c.atlas.initial, c.atlas.max = 32, 64
	if err := c.resizeAtlas(32); err != nil {
		t.Fatal(err)
	}
	if err := c.resizeAtlas(64); err != nil {
		t.Fatal(err)
	}
	if c.slotIdx != 0 {
		t.Fatalf("resizeAtlas advanced slotIdx to %d, want 0", c.slotIdx)
	}

	// 2. prepare failure must not advance slotIdx.
	if err := c.prepare(nil, nil, 16, 16, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
		t.Fatal("expected prepare(nil) error")
	}
	if c.slotIdx != 0 {
		t.Fatalf("failed prepare advanced slotIdx to %d, want 0", c.slotIdx)
	}

	// 3. RenderImage invalid/empty scenes must not advance slotIdx.
	for _, sc := range []*scene.Scene{nil, {Width: 0, Height: 1}} {
		if _, err := c.RenderImage(sc, nil); err == nil {
			t.Fatalf("expected RenderImage(%v) error", sc)
		}
		if c.slotIdx != 0 {
			t.Fatalf("RenderImage(%v) advanced slotIdx to %d, want 0", sc, c.slotIdx)
		}
	}

	// 4. ErrSkipped / ErrOccluded frames calling flushWrites() (Submit(0)) must not advance slotIdx.
	s := recordingSurface(t, c, 64, 64)
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
	for _, status := range []webgpu.SurfaceStatus{webgpu.SurfaceStatusTimeout, webgpu.SurfaceStatusOccluded} {
		d.Acquisitions = []webgputest.Acquisition{{Status: status}}
		err := s.Render(&sc, nil)
		if status == webgpu.SurfaceStatusOccluded && !errors.Is(err, ErrOccluded) {
			t.Fatalf("occluded Render err = %v, want ErrOccluded", err)
		}
		if status == webgpu.SurfaceStatusTimeout && !errors.Is(err, ErrSkipped) {
			t.Fatalf("timeout Render err = %v, want ErrSkipped", err)
		}
		if c.slotIdx != 0 {
			t.Fatalf("skipped/occluded frame (status=%d) advanced slotIdx to %d, want 0", status, c.slotIdx)
		}
	}
	if c.Stats().WriteFlushes == 0 {
		t.Fatalf("expected WriteFlushes > 0 for skipped/occluded frames")
	}

	// 5. Surface.Render revoked before submit must not advance slotIdx.
	d.Acquisitions = nil
	s.SetNextValidator(func() bool { return false })
	if err := s.Render(&sc, nil); !errors.Is(err, ErrRevoked) {
		t.Fatalf("pre-submit revoked Render err = %v, want ErrRevoked", err)
	}
	if c.slotIdx != 0 {
		t.Fatalf("pre-submit ErrRevoked advanced slotIdx to %d, want 0", c.slotIdx)
	}

	// 6. First real Surface.Render submit advances slotIdx from 0 to 1.
	if err := s.Render(&sc, nil); err != nil {
		t.Fatalf("healthy Render: %v", err)
	}
	if c.slotIdx != 1 {
		t.Fatalf("healthy Render slotIdx = %d, want 1", c.slotIdx)
	}

	// 7. Surface.Render revoked after submit (before Present) must have advanced slotIdx.
	checks := 0
	s.SetNextValidator(func() bool {
		checks++
		return checks < 3
	})
	if err := s.Render(&sc, nil); !errors.Is(err, ErrRevoked) {
		t.Fatalf("post-submit revoked Render err = %v, want ErrRevoked", err)
	}
	if checks != 3 || c.slotIdx != 2 {
		t.Fatalf("post-submit ErrRevoked checks=%d slotIdx=%d, want 3 and 2", checks, c.slotIdx)
	}

	// 8. RenderImage readback failure occurs after submit succeeds, so slotIdx advances.
	c.setDeviceForTest(readbackErrorDevice{Device: d, err: errors.New("map failed")})
	_, err := c.RenderImage(&sc, nil)
	c.setDeviceForTest(d)
	if err == nil {
		t.Fatal("expected RenderImage readback failure")
	}
	if c.slotIdx != 0 {
		t.Fatalf("post-submit readback failure slotIdx = %d, want 0 (wrapped from 2)", c.slotIdx)
	}

	t.Run("submit_failure_does_not_advance_slot", func(t *testing.T) {
		fc, fd := newStrictMultiSlotContext(t, 3)
		var frame scene.Scene
		frame.Reset(32, 32, black)
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 8, H: 8}, Fill: white})
		if err := fc.prepare(&frame, nil, 32, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatal(err)
		}
		enc := fd.CreateCommandEncoder()
		defer fd.ReleaseCommandEncoder(enc)
		fd.InjectFault(errors.New("pre-submit fault"))
		if err := fc.submit(enc); err == nil {
			t.Fatal("expected submit failure on faulted device")
		}
		if fc.slotIdx != 0 {
			t.Fatalf("failed submit advanced slotIdx to %d, want 0", fc.slotIdx)
		}
	})
}

func TestUploadSlotsMaskTexLazyCreateAndScopedInvalidation(t *testing.T) {
	c, d := newStrictMultiSlotContext(t, 3)

	// Lazy creation: all slots start without maskTex or maskTexView.
	for i := range c.slotCount {
		if c.uploadSlots[i].maskTex != 0 || c.uploadSlots[i].maskTexView != 0 {
			t.Fatalf("slot %d eagerly created maskTex=%d view=%d", i, c.uploadSlots[i].maskTex, c.uploadSlots[i].maskTexView)
		}
	}

	sc, raster := buildAllResourcesScene()

	// Frame 0 initializes only slot 0.
	submitPreparedFrame(t, c, d, sc, raster)
	if c.uploadSlots[0].maskTexView == 0 {
		t.Fatal("slot 0 maskTexView not created after frame 0")
	}
	if c.uploadSlots[1].maskTexView != 0 || c.uploadSlots[2].maskTexView != 0 {
		t.Fatalf("unexpected eager maskTex creation on idle slots: s1=%d s2=%d",
			c.uploadSlots[1].maskTexView, c.uploadSlots[2].maskTexView)
	}

	// Frame 1 initializes only slot 1; slot 2 stays lazy.
	submitPreparedFrame(t, c, d, sc, raster)
	if c.uploadSlots[1].maskTexView == 0 || c.uploadSlots[2].maskTexView != 0 {
		t.Fatalf("expected only slots 0..1 initialized: s1=%d s2=%d",
			c.uploadSlots[1].maskTexView, c.uploadSlots[2].maskTexView)
	}

	// Frame 2 initializes slot 2 with base height=1.
	submitPreparedFrame(t, c, d, sc, raster)
	snap0Before := snapshotSlotHandles(&c.uploadSlots[0])
	snap1Before := snapshotSlotHandles(&c.uploadSlots[1])
	snap2Before := snapshotSlotHandles(&c.uploadSlots[2])
	gen0, gen1, gen2 := c.uploadSlots[0].maskTexGen, c.uploadSlots[1].maskTexGen, c.uploadSlots[2].maskTexGen

	// Advance onto slot 1 (submit frame 3 on slot 0 first so slotIdx == 1).
	submitPreparedFrame(t, c, d, sc, raster)
	if c.slotIdx != 1 {
		t.Fatalf("expected slotIdx == 1 before mask growth, got %d", c.slotIdx)
	}

	// Trigger maskTex growth exclusively on slot 1.
	var bigClip scene.Scene
	bigClip.Reset(256, 256, black)
	bigClip.PushLayer(plainLayer(scene.Rect{W: 120, H: 120}, 0.8))
	for i := range clipMasksPerRow + 2 {
		x := float32(i % 10 * 10)
		bigClip.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
		bigClip.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
		bigClip.PopClip()
	}
	bigClip.PopLayer()

	d.Calls = nil
	submitPreparedFrame(t, c, d, &bigClip, nil)

	if c.uploadSlots[1].maskTexHeight < 2 || c.uploadSlots[1].maskTexGen != gen1+1 {
		t.Fatalf("slot 1 maskTex did not grow: h=%d gen=%d/%d",
			c.uploadSlots[1].maskTexHeight, c.uploadSlots[1].maskTexGen, gen1+1)
	}
	// Slots 0 and 2 must remain completely intact with zero bind group or texture releases.
	if got := snapshotSlotHandles(&c.uploadSlots[0]); got != snap0Before || c.uploadSlots[0].maskTexGen != gen0 {
		t.Fatalf("slot 1 mask growth altered slot 0: got=%+v want=%+v gen=%d/%d",
			got, snap0Before, c.uploadSlots[0].maskTexGen, gen0)
	}
	if got := snapshotSlotHandles(&c.uploadSlots[2]); got != snap2Before || c.uploadSlots[2].maskTexGen != gen2 {
		t.Fatalf("slot 1 mask growth altered slot 2: got=%+v want=%+v gen=%d/%d",
			got, snap2Before, c.uploadSlots[2].maskTexGen, gen2)
	}
	protected := map[uint64]bool{
		uint64(snap0Before.maskTex): true, uint64(snap0Before.maskTexView): true,
		uint64(snap0Before.mainGroup): true, uint64(snap0Before.slotGroup0): true,
		uint64(snap2Before.maskTex): true, uint64(snap2Before.maskTexView): true,
		uint64(snap2Before.mainGroup): true, uint64(snap2Before.slotGroup0): true,
	}
	released := map[uint64]bool{}
	for _, call := range d.Calls {
		switch call.Method {
		case "ReleaseBindGroup", "ReleaseTexture", "ReleaseTextureView":
			if protected[call.Handle] {
				t.Fatalf("slot 1 mask growth released protected in-flight handle %d via %s", call.Handle, call.Method)
			}
			released[call.Handle] = true
		}
	}
	for _, old := range []uint64{uint64(snap1Before.maskTex), uint64(snap1Before.maskTexView), uint64(snap1Before.mainGroup), uint64(snap1Before.slotGroup0)} {
		if !released[old] {
			t.Fatalf("slot 1 replaced handle %d was not released", old)
		}
	}
}

func TestUploadSlotsInitAndResizeFailureRollback(t *testing.T) {
	modes := []struct {
		name       string
		zeroReturn bool
		injectErr  bool
	}{
		{"nonzero_with_fault", false, true},
		{"zero_with_fault", true, true},
		{"zero_without_fault", true, false},
	}
	for _, mode := range modes {
		t.Run("init/"+mode.name, func(t *testing.T) {
			for failStep := 1; failStep <= 4; failStep++ {
				base := webgputest.New()
				base.Strict = true
				fd := &failAtlasCreationZeroDevice{
					Device:    base,
					injectErr: mode.injectErr,
					failAt:    failStep,
					armed:     mode.zeroReturn,
				}
				var dev webgpu.RenderDevice
				if mode.zeroReturn {
					dev = &multiSlotFailAtlasDevice{failAtlasCreationZeroDevice: fd, maxInFlight: 4}
				} else {
					base.FailCreation = failStep
					dev = &multiSlotTestDevice{Device: base, maxInFlight: 4}
				}
				c, err := newContext(dev, nil, NewAbandonedQuota())
				if err == nil || c != nil {
					if c != nil {
						c.Close()
					}
					t.Fatalf("failStep=%d: expected init failure, got (%v, %v)", failStep, c, err)
				}
				if len(base.Violations) > 0 {
					t.Fatalf("failStep=%d: strict violations after init rollback: %v", failStep, base.Violations)
				}
			}
		})
	}

	for _, tc := range []struct {
		name        string
		offset      int
		wantCreate  string
		wantRelease string
	}{
		{name: "CreateTextureFails", offset: 1, wantCreate: "CreateTexture", wantRelease: "ReleaseTexture"},
		{name: "CreateTextureViewFails", offset: 2, wantCreate: "CreateTextureView", wantRelease: "ReleaseTextureView"},
	} {
		t.Run("resize_failure_preserves_other_slots/"+tc.name, func(t *testing.T) {
			c, d := newStrictMultiSlotContext(t, 3)
			sc, raster := buildAllResourcesScene()
			for range 3 {
				submitPreparedFrame(t, c, d, sc, raster)
			}
			// Advance to slot 1.
			submitPreparedFrame(t, c, d, sc, raster)
			snap0 := snapshotSlotHandles(&c.uploadSlots[0])
			snap1 := snapshotSlotHandles(&c.uploadSlots[1])
			snap2 := snapshotSlotHandles(&c.uploadSlots[2])

			var big scene.Scene
			big.Reset(256, 256, black)
			for range clipMasksPerRow + 2 {
				x := float32(10)
				big.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
				big.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
				big.PopClip()
			}
			d.Calls = nil
			d.FailCreation = d.Creations + tc.offset
			if err := c.prepare(&big, nil, big.Width, big.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil {
				t.Fatal("expected prepare failure on maskTex growth fault")
			}
			if snapshotSlotHandles(&c.uploadSlots[0]) != snap0 ||
				snapshotSlotHandles(&c.uploadSlots[1]) != snap1 ||
				snapshotSlotHandles(&c.uploadSlots[2]) != snap2 {
				t.Fatalf("failed resize altered slot handles")
			}
			var faultedHandle, tempTex uint64
			releasedFaulted, releasedTempTex := false, false
			for _, call := range d.Calls {
				if call.Method == "CreateTexture" && call.Handle != 0 {
					tempTex = call.Handle
				}
				if call.Method == tc.wantCreate && call.Handle != 0 {
					faultedHandle = call.Handle
				}
				if faultedHandle != 0 && call.Method == tc.wantRelease && call.Handle == faultedHandle {
					releasedFaulted = true
				}
				if tempTex != 0 && call.Method == "ReleaseTexture" && call.Handle == tempTex {
					releasedTempTex = true
				}
			}
			if faultedHandle == 0 || !releasedFaulted {
				t.Fatalf("expected faulted %s handle (%d) to be immediately released via %s",
					tc.wantCreate, faultedHandle, tc.wantRelease)
			}
			if tc.offset == 2 && (tempTex == 0 || !releasedTempTex) {
				t.Fatalf("expected temporary texture (%d) to be released when CreateTextureView faults", tempTex)
			}
		})
	}
}

func TestUploadSlotsZeroAllocsSteadyState(t *testing.T) {
	base := webgputest.New()
	base.Strict = true
	base.DiscardCalls = true
	d := &multiSlotZeroAllocDevice{
		zeroAllocRecordDevice{Device: base},
		3,
	}
	c, err := newContext(d, nil, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	if c.slotCount != 3 {
		t.Fatalf("slotCount = %d, want 3", c.slotCount)
	}
	t.Cleanup(func() {
		c.Close()
		if len(base.Violations) > 0 {
			t.Errorf("device violations: %v", base.Violations)
		}
	})

	view := webgpu.TextureView(1)
	assertZeroFullFrame := func(name string, sc *scene.Scene, r scene.GlyphRasterizer) {
		t.Helper()
		for range max(4, c.slotCount) {
			if err := c.prepare(sc, r, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatal(err)
			}
			enc := c.draw.CreateCommandEncoder()
			if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
				t.Fatal(err)
			}
			if err := c.submit(enc); err != nil {
				t.Fatal(err)
			}
			c.draw.ReleaseCommandEncoder(enc)
		}
		if allocs := testing.AllocsPerRun(60, func() {
			if err := c.prepare(sc, r, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
				t.Fatal(err)
			}
			enc := c.draw.CreateCommandEncoder()
			if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
				t.Fatal(err)
			}
			if err := c.submit(enc); err != nil {
				t.Fatal(err)
			}
			c.draw.ReleaseCommandEncoder(enc)
		}); allocs != 0 {
			t.Fatalf("steady-state multi-slot K=3 full frame (%s) allocs = %v, want 0", name, allocs)
		}
	}

	scLayered, fLayered := buildMotionLikeScene(true)
	assertZeroFullFrame("compaction+layers", scLayered, fLayered)

	var scFlat scene.Scene
	scFlat.Reset(400, 400, black)
	for i := range 40 {
		scFlat.AddQuad(scene.Quad{Bounds: scene.Rect{X: float32(i%8) * 40, Y: float32(i/8) * 40, W: 20, H: 20}, Fill: white})
	}
	assertZeroFullFrame("zero-copy", &scFlat, nil)

	img := solidImage(4, 4, rgba(red))
	mask := image.NewAlpha(image.Rect(0, 0, 4, 4))
	mask.Pix[0] = 255
	var mixed scene.Scene
	mixed.Reset(256, 256, black)
	mixed.AddImage(scene.Image{Bounds: scene.Rect{X: 10, Y: 10, W: 16, H: 16}, Src: img, Key: 1, Opacity: 1})
	mixed.AddMask(scene.Mask{X: 40, Y: 10, Src: mask, Key: 2, Color: white})
	mixed.AddGradMask(scene.GradMask{
		X: 50, Y: 10, Src: mask, Key: 2,
		T0: 0, GX: 0.25, Opacity: 0.8,
		C0: scene.Color{R: 1, A: 1}, C1: scene.Color{B: 1, A: 1},
	})
	mixed.AddQuad(scene.Quad{Bounds: scene.Rect{X: 70, Y: 10, W: 16, H: 16}, Fill: white})
	assertZeroFullFrame("mixed-materials", &mixed, nil)
}

func BenchmarkRenderBatchedGridWebGPUTestMultiSlot(b *testing.B) {
	for _, tc := range []struct {
		name      string
		layered   bool
		unbatched bool
	}{
		{"K=3/batched_layered", true, false},
		{"K=3/unbatched_layered", true, true},
		{"K=3/batched_flat", false, false},
		{"K=3/unbatched_flat", false, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			prevBatch := disableBatching
			disableBatching = tc.unbatched
			defer func() { disableBatching = prevBatch }()

			base := webgputest.New()
			base.Strict = true
			base.DiscardCalls = true
			d := &multiSlotZeroAllocDevice{
				zeroAllocRecordDevice{Device: base},
				3,
			}
			c, err := newContext(d, nil, NewAbandonedQuota())
			if err != nil {
				b.Fatal(err)
			}
			if c.slotCount != 3 {
				b.Fatalf("slotCount = %d, want 3", c.slotCount)
			}
			b.Cleanup(func() {
				c.Close()
				if len(base.Violations) > 0 {
					b.Errorf("device violations: %v", base.Violations)
				}
			})

			sc, f := buildMotionLikeScene(tc.layered)
			view := webgpu.TextureView(1)
			draw := func() {
				if err := c.prepare(sc, f, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
					b.Fatal(err)
				}
				enc := c.draw.CreateCommandEncoder()
				if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
					b.Fatal(err)
				}
				if err := c.submit(enc); err != nil {
					b.Fatal(err)
				}
				c.draw.ReleaseCommandEncoder(enc)
			}
			for range max(4, c.slotCount) {
				draw()
			}
			before := c.Stats()
			beforeCalls := d.callCount
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				draw()
			}
			b.StopTimer()
			after := c.Stats()
			b.ReportMetric(float64(after.Draws-before.Draws)/float64(b.N), "draws/op")
			b.ReportMetric(float64(d.callCount-beforeCalls)/float64(b.N), "calls/op")
		})
	}
}
