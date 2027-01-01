package gpu

import (
	"encoding/binary"
	"errors"
	"image"
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

// Each page samples the same image and mask; the outer page also samples the
// inner page. @group(0) (viewport + clip mask table) is cached per pass slot,
// @group(1) (sampled image/mask/layer textures) is cached per texture, and
// subsequent frames with unchanged textures create and release no bind groups.
func TestDeviceLayerFrameBindings(t *testing.T) {
	c, d := recordingContext(t)
	d.Calls = nil
	s := recordingSurface(t, c, 400, 400)
	var frame scene.Scene
	frame.Reset(400, 400, black)
	pixels := image.NewRGBA(image.Rect(0, 0, 4, 4))
	coverage := image.NewAlpha(image.Rect(0, 0, 4, 4))
	content := func() {
		frame.AddImage(scene.Image{Key: 1, Src: pixels, Bounds: scene.Rect{W: 16, H: 16}, Opacity: 1})
		frame.AddMask(scene.Mask{Key: 2, Src: coverage, Color: white})
	}
	frame.PushLayer(plainLayer(scene.Rect{W: 300, H: 300}, 0.8))
	// PopLayer crops to drawn content; keep the two page viewports distinct.
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 300, H: 300}, Fill: white})
	content()
	frame.PushLayer(plainLayer(scene.Rect{W: 20, H: 20}, 0.7))
	content()
	frame.PopLayer()
	frame.PopLayer()

	type group0Key struct {
		buffer webgpu.Buffer
		offset uint64
	}
	group0 := map[group0Key][]uint64{}
	group0Of := map[uint64]group0Key{}
	group1 := map[webgpu.TextureView]uint64{}
	for iteration := range 3 {
		if iteration > 0 {
			d.Calls = nil
		}
		if err := s.Render(&frame, nil); err != nil {
			t.Fatal(err)
		}
		var created0, created1, released int
		// BeginRenderPass order is deepest first, then outer, then main.
		var passes []uint64
		type passGroup struct {
			pass  uint64
			index uint64
		}
		used := map[passGroup][]uint64{}
		wroteSlots := false
		for _, call := range d.Calls {
			switch call.Method {
			case "WriteBuffer":
				if call.Handle != uint64(c.activeSlot().layerViews.buffer) {
					continue
				}
				if len(call.Data) != 2*layerSlotSize {
					t.Fatalf("viewport write size %d", len(call.Data))
				}
				for i, want := range []float32{512, 256} {
					start := i * layerSlotSize
					for _, axis := range []int{0, 4} {
						got := math.Float32frombits(binary.LittleEndian.Uint32(call.Data[start+axis:]))
						if got != want {
							t.Fatalf("viewport slot %d = %f, want %f", i, got, want)
						}
					}
				}
				wroteSlots = true
			case "CreateBindGroup":
				g := call.Descriptor.(webgpu.BindGroupDescriptor)
				if g.EntryCount >= 1 && g.Entries[0].Buffer != 0 {
					if g.EntryCount != 2 || g.Entries[1].TextureView != c.activeSlot().maskTexView {
						t.Fatalf("frame %d: @group(0) entries = %+v, want buffer + maskTexView %d", iteration, g.Entries[:g.EntryCount], c.activeSlot().maskTexView)
					}
					k := group0Key{buffer: g.Entries[0].Buffer, offset: g.Entries[0].Offset}
					group0[k] = append(group0[k], call.Handle)
					group0Of[call.Handle] = k
					created0++
					continue
				}
				if g.EntryCount >= 1 && g.Entries[0].TextureView != 0 {
					group1[g.Entries[0].TextureView] = call.Handle
					created1++
				}
			case "ReleaseBindGroup":
				released++
			case "BeginRenderPass":
				passes = append(passes, call.Handle)
			case "SetBindGroup":
				pg := passGroup{pass: call.Handle, index: call.Arguments[0]}
				used[pg] = append(used[pg], call.Arguments[1])
			}
		}
		if !wroteSlots || len(passes) != 3 {
			t.Fatalf("frame %d: viewport write %v, passes %v", iteration, wroteSlots, passes)
		}
		if iteration == 0 {
			if created0 != 3 || created1 != 4 || released != 0 {
				t.Fatalf("frame 0: created0=%d created1=%d released=%d, want 3/4/0", created0, created1, released)
			}
			for _, off := range []uint64{0, layerSlotSize} {
				if got := len(group0[group0Key{c.activeSlot().layerViews.buffer, off}]); got != 1 {
					t.Fatalf("layer slot offset %d created %d groups, want 1", off, got)
				}
			}
			if got := len(group0[group0Key{c.activeSlot().viewport, 0}]); got != 1 {
				t.Fatalf("main viewport created %d groups, want 1", got)
			}
		} else if created0 != 0 || created1 != 0 || released != 0 {
			t.Fatalf("frame %d: created0=%d created1=%d released=%d, want 0/0/0", iteration, created0, created1, released)
		}
		for page := range 2 {
			pass := passes[1-page]
			slotKey := group0Key{c.activeSlot().layerViews.buffer, uint64(page) * layerSlotSize}
			bound0 := used[passGroup{pass: pass, index: 0}]
			if len(bound0) != 1 {
				t.Fatalf("frame %d page %d bound @group(0) %d times, want 1", iteration, page, len(bound0))
			}
			if group0Of[bound0[0]] != slotKey {
				t.Fatalf("frame %d page %d bound @group(0) %d with %+v, want %+v", iteration, page, bound0[0], group0Of[bound0[0]], slotKey)
			}
			views := []webgpu.TextureView{c.cache.entries[1].view, c.maskCache.entries[2].page.view}
			if page == 0 {
				views = append(views, c.pages[1].tex.view)
			}
			bound1 := used[passGroup{pass: pass, index: 1}]
			for _, view := range views {
				handle := group1[view]
				if handle == 0 || !slices.Contains(bound1, handle) {
					t.Fatalf("frame %d page %d never bound view %d at @group(1)", iteration, page, view)
				}
			}
		}
		mainPass := passes[2]
		bound0 := used[passGroup{pass: mainPass, index: 0}]
		if len(bound0) != 1 || group0Of[bound0[0]] != (group0Key{c.activeSlot().viewport, 0}) {
			t.Fatalf("frame %d main pass @group(0) = %v, want single main viewport binding", iteration, bound0)
		}
		if h := group1[c.pages[0].tex.view]; h == 0 || !slices.Contains(used[passGroup{pass: mainPass, index: 1}], h) {
			t.Fatalf("frame %d main pass never bound outer page view %d", iteration, c.pages[0].tex.view)
		}
	}
}

// Growing the clip mask table replaces the active slot's maskTexView and bumps maskTexGen,
// which must release and rebuild cached @group(0) bind groups while keeping
// @group(1) texture bind groups intact.
func TestDeviceClipMaskGrowthRebindsGroup0(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 400, 400)
	pixels := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var frame scene.Scene
	frame.Reset(400, 400, black)
	frame.PushLayer(plainLayer(scene.Rect{W: 100, H: 100}, 0.8))
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
	frame.AddImage(scene.Image{Key: 1, Src: pixels, Bounds: scene.Rect{W: 16, H: 16}, Opacity: 1})
	frame.PopLayer()
	if err := s.Render(&frame, nil); err != nil {
		t.Fatal(err)
	}
	oldView := c.activeSlot().maskTexView
	var oldGroup0 []uint64
	var oldGroup1 []uint64
	for _, call := range d.Calls {
		if call.Method != "CreateBindGroup" {
			continue
		}
		g := call.Descriptor.(webgpu.BindGroupDescriptor)
		if g.EntryCount >= 1 && g.Entries[0].Buffer != 0 {
			oldGroup0 = append(oldGroup0, call.Handle)
		} else if g.EntryCount >= 1 && g.Entries[0].TextureView != 0 {
			oldGroup1 = append(oldGroup1, call.Handle)
		}
	}
	if len(oldGroup0) != 2 {
		t.Fatalf("initial @group(0) count = %d, want 2 (1 slot + 1 main)", len(oldGroup0))
	}

	d.Calls = nil
	frame.Reset(400, 400, black)
	for i := range clipMasksPerRow + 2 {
		x := float32(i % 10 * 10)
		frame.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
		frame.PopClip()
	}
	frame.PushLayer(plainLayer(scene.Rect{W: 100, H: 100}, 0.8))
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 16, H: 16}, Fill: white})
	frame.AddImage(scene.Image{Key: 1, Src: pixels, Bounds: scene.Rect{W: 16, H: 16}, Opacity: 1})
	frame.PopLayer()
	if err := s.Render(&frame, nil); err != nil {
		t.Fatal(err)
	}
	if c.activeSlot().maskTexView == oldView {
		t.Fatalf("maskTexView did not grow across >%d masks", clipMasksPerRow)
	}
	released := map[uint64]bool{}
	var newGroup0, newGroup1 int
	for _, call := range d.Calls {
		switch call.Method {
		case "ReleaseBindGroup":
			released[call.Handle] = true
		case "CreateBindGroup":
			g := call.Descriptor.(webgpu.BindGroupDescriptor)
			if g.EntryCount >= 1 && g.Entries[0].Buffer != 0 {
				if g.Entries[1].TextureView != c.activeSlot().maskTexView {
					t.Fatalf("new @group(0) bound view %d, want %d", g.Entries[1].TextureView, c.activeSlot().maskTexView)
				}
				newGroup0++
			} else if g.EntryCount >= 1 && g.Entries[0].TextureView != 0 {
				newGroup1++
			}
		}
	}
	for _, h := range oldGroup0 {
		if !released[h] {
			t.Fatalf("stale @group(0) %d was not released after maskTexView resize", h)
		}
	}
	for _, h := range oldGroup1 {
		if released[h] {
			t.Fatalf("reused @group(1) %d was unexpectedly released", h)
		}
	}
	if newGroup0 != 2 || newGroup1 != 0 {
		t.Fatalf("post-growth created @group(0)=%d @group(1)=%d, want 2/0", newGroup0, newGroup1)
	}
}

type failMaskTexDevice struct {
	*webgputest.Device
	failCreateTexture     bool
	failCreateTextureView bool
}

func (f *failMaskTexDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	if f.failCreateTexture && desc.Label == "clip masks" {
		f.InjectFault(errors.New("injected clip mask texture failure"))
		return 0
	}
	return f.Device.CreateTexture(desc)
}

func (f *failMaskTexDevice) CreateTextureView(tex webgpu.Texture) webgpu.TextureView {
	if f.failCreateTextureView {
		f.InjectFault(errors.New("injected clip mask view failure"))
		return 0
	}
	return f.Device.CreateTextureView(tex)
}

// Verifies P2-1: when clip mask storage grows, main and all slot bind groups
// (including idle high-index slots across all pipeline formats) are eagerly
// invalidated and released, plus c.pageGroups cleared; on CreateTexture or
// CreateTextureView failure old resources and bindings remain intact.
func TestDeviceClipMaskGrowthInvalidatesAllFormatsAndIdleSlots(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 400, 400)

	// Frame 1: create two layer depths on surface format (creating slots 1 and 2).
	var frame scene.Scene
	frame.Reset(400, 400, black)
	frame.PushLayer(plainLayer(scene.Rect{W: 200, H: 200}, 0.9))
	frame.PushLayer(plainLayer(scene.Rect{W: 100, H: 100}, 0.8))
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 40, H: 40}, Fill: white})
	frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 30, H: 30}, Fill: white})
	frame.PopLayer()
	frame.PopLayer()
	if err := s.Render(&frame, nil); err != nil {
		t.Fatal(err)
	}

	// Populate a second pipeline format (RGBA8Unorm) and ensure main + 2 slots
	// remain shared on Context.
	altFmt := webgpu.TextureFormatRGBA8Unorm
	if s.format == altFmt {
		altFmt = webgpu.TextureFormatBGRA8Unorm
	}
	if _, err := c.pipelines(altFmt); err != nil {
		t.Fatal(err)
	}
	if _, err := c.mainGroup0(); err != nil {
		t.Fatal(err)
	}
	for pass := uint16(1); pass <= 2; pass++ {
		if _, err := c.slotGroup0(pass); err != nil {
			t.Fatal(err)
		}
	}

	var tracked []webgpu.BindGroup
	slot := c.activeSlot()
	tracked = append(tracked, slot.mainGroup)
	for _, sl := range slot.slots {
		tracked = append(tracked, sl.group)
	}
	if len(tracked) != 3 {
		t.Fatalf("tracked @group(0) count = %d, want 3 (1 shared main + 2 shared slots)", len(tracked))
	}

	// Frame 2: only run prepare() with >clipMasksPerRow masks (NO layers used, NO encode()).
	// prepareMaskTexture must still immediately release shared main + all slots + pageGroups.
	d.Calls = nil
	frame.Reset(400, 400, black)
	for i := range clipMasksPerRow + 2 {
		x := float32(i % 10 * 10)
		frame.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
		frame.PopClip()
	}
	prepareFrame(t, c, &frame, nil)

	if len(c.pageGroups) != 0 {
		t.Fatalf("c.pageGroups not cleared on maskTex growth: len=%d", len(c.pageGroups))
	}
	if slot.mainGroup == tracked[0] || slot.mainGen != slot.maskTexGen || len(slot.slots) != 0 {
		t.Fatalf("Context retained stale main/slots after resize: main=%d (old %d) gen=%d/%d slots=%d",
			slot.mainGroup, tracked[0], slot.mainGen, slot.maskTexGen, len(slot.slots))
	}
	released := map[uint64]bool{}
	for _, call := range d.Calls {
		if call.Method == "ReleaseBindGroup" {
			released[call.Handle] = true
		}
	}
	for _, g := range tracked {
		if !released[uint64(g)] {
			t.Fatalf("bind group %d was not eagerly released on maskTex resize", g)
		}
	}
}

func TestDeviceClipMaskGrowthFailurePreservesOldBindings(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failTex  bool
		failView bool
	}{
		{name: "CreateTextureFails", failTex: true},
		{name: "CreateTextureViewFails", failView: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := webgputest.New()
			base.Strict = true
			fd := &failMaskTexDevice{Device: base}
			c, err := NewContext(fd)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				c.Close()
				if len(base.Violations) > 0 {
					t.Errorf("device contract violations: %v", base.Violations)
				}
			})
			s := recordingSurface(t, c, 300, 300)

			var frame scene.Scene
			frame.Reset(300, 300, black)
			frame.PushLayer(plainLayer(scene.Rect{W: 100, H: 100}, 0.8))
			frame.AddQuad(scene.Quad{Bounds: scene.Rect{W: 20, H: 20}, Fill: white})
			frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 4, W: 16, H: 16}, Fill: white})
			frame.PopLayer()
			if err := s.Render(&frame, nil); err != nil {
				t.Fatal(err)
			}

			slot := c.activeSlot()
			oldTex := slot.maskTex
			oldView := slot.maskTexView
			oldH := slot.maskTexHeight
			oldGen := slot.maskTexGen
			oldMain := slot.mainGroup
			oldSlotCount := len(slot.slots)

			base.Calls = nil
			fd.failCreateTexture = tc.failTex
			fd.failCreateTextureView = tc.failView

			frame.Reset(300, 300, black)
			for i := range clipMasksPerRow + 2 {
				x := float32(i % 10 * 10)
				frame.PushRoundedClip(scene.Rect{X: x, Y: 0, W: 20, H: 20}, [4]float32{4, 4, 4, 4})
				frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
				frame.PopClip()
			}
			if err := c.prepare(&frame, nil, 300, 300, s.format, webgpu.SurfaceColorSpaceSRGB); err == nil {
				t.Fatal("expected prepare error on injected clip mask failure")
			}

			if slot.maskTex != oldTex || slot.maskTexView != oldView || slot.maskTexHeight != oldH || slot.maskTexGen != oldGen {
				t.Fatalf("failed resize corrupted old maskTex state: got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
					slot.maskTex, slot.maskTexView, slot.maskTexHeight, slot.maskTexGen, oldTex, oldView, oldH, oldGen)
			}
			if slot.mainGroup != oldMain || len(slot.slots) != oldSlotCount {
				t.Fatalf("failed resize dropped existing bind groups: main=%d/%d slots=%d/%d",
					slot.mainGroup, oldMain, len(slot.slots), oldSlotCount)
			}
			for _, call := range base.Calls {
				if call.Method == "ReleaseBindGroup" {
					t.Fatalf("failed resize unexpectedly released bind group %d", call.Handle)
				}
				if call.Method == "ReleaseTextureView" && call.Handle == uint64(oldView) {
					t.Fatalf("failed resize unexpectedly released old maskTexView %d", oldView)
				}
				if call.Method == "ReleaseTexture" && call.Handle == uint64(oldTex) {
					t.Fatalf("failed resize unexpectedly released old maskTex %d", oldTex)
				}
			}
		})
	}
}

func TestDeviceClipMaskGrowthFaultHandleReleasedAndPreservesOldBindings(t *testing.T) {
	for _, tc := range []struct {
		name        string
		offset      int
		wantCreate  string
		wantRelease string
	}{
		{name: "CreateTextureFaultReturnsNonZeroHandle", offset: 1, wantCreate: "CreateTexture", wantRelease: "ReleaseTexture"},
		{name: "CreateTextureViewFaultReturnsNonZeroHandle", offset: 2, wantCreate: "CreateTextureView", wantRelease: "ReleaseTextureView"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := webgputest.New()
			d.Strict = true
			c, err := NewContext(d)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				c.Close()
				if len(d.Violations) > 0 {
					t.Errorf("device contract violations: %v", d.Violations)
				}
			})
			s := recordingSurface(t, c, 300, 300)

			// Frame 1: pre-size quad buffer for clipMasksPerRow+2 quads (without growing maskTex),
			// plus two offscreen layers to populate the active slot's slots[0..1].
			var frame scene.Scene
			frame.Reset(300, 300, black)
			frame.PushLayer(plainLayer(scene.Rect{W: 100, H: 100}, 0.8))
			frame.PushLayer(plainLayer(scene.Rect{W: 50, H: 50}, 0.7))
			for i := range clipMasksPerRow + 2 {
				x := float32(i % 10 * 10)
				frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: x, Y: 0, W: 20, H: 20}, Fill: white})
			}
			frame.PopLayer()
			frame.PopLayer()
			if err := s.Render(&frame, nil); err != nil {
				t.Fatal(err)
			}

			slot := c.activeSlot()
			oldTex := slot.maskTex
			oldView := slot.maskTexView
			oldH := slot.maskTexHeight
			oldGen := slot.maskTexGen
			oldMain := slot.mainGroup
			oldSlotCount := len(slot.slots)

			d.Calls = nil
			d.FailCreation = d.Creations + tc.offset

			frame.Reset(300, 300, black)
			for i := range clipMasksPerRow + 2 {
				r := [4]float32{2 + float32(i%16)*0.25, 2 + float32(i/16)*0.25, 2, 2}
				frame.PushRoundedClip(scene.Rect{X: 0, Y: 0, W: 300, H: 300}, r)
				frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 0, Y: 0, W: 40, H: 40}, Fill: white})
				frame.PopClip()
			}
			if err := c.prepare(&frame, nil, 300, 300, s.format, webgpu.SurfaceColorSpaceSRGB); err == nil {
				t.Fatal("expected prepare error when FailCreation injects Fault with non-zero handle")
			}

			if slot.maskTex != oldTex || slot.maskTexView != oldView || slot.maskTexHeight != oldH || slot.maskTexGen != oldGen {
				t.Fatalf("faulted resize corrupted old maskTex state: got (%d,%d,%d,%d) want (%d,%d,%d,%d)",
					slot.maskTex, slot.maskTexView, slot.maskTexHeight, slot.maskTexGen, oldTex, oldView, oldH, oldGen)
			}
			if slot.mainGroup != oldMain || len(slot.slots) != oldSlotCount {
				t.Fatalf("faulted resize dropped old bindings: main=%d/%d slots=%d/%d",
					slot.mainGroup, oldMain, len(slot.slots), oldSlotCount)
			}

			var faultedHandle uint64
			releasedFaulted := false
			for _, call := range d.Calls {
				if call.Method == tc.wantCreate && call.Handle != 0 {
					faultedHandle = call.Handle
				}
				if faultedHandle != 0 && call.Method == tc.wantRelease && call.Handle == faultedHandle {
					releasedFaulted = true
				}
				if call.Method == "ReleaseBindGroup" {
					t.Fatalf("faulted resize unexpectedly released bind group %d", call.Handle)
				}
				if call.Method == "ReleaseTexture" && call.Handle == uint64(oldTex) {
					t.Fatalf("faulted resize unexpectedly released old maskTex %d", oldTex)
				}
				if call.Method == "ReleaseTextureView" && call.Handle == uint64(oldView) {
					t.Fatalf("faulted resize unexpectedly released old maskTexView %d", oldView)
				}
			}
			if faultedHandle == 0 || !releasedFaulted {
				t.Fatalf("expected non-zero %s handle (%d) to be immediately released via %s (calls=%+v)",
					tc.wantCreate, faultedHandle, tc.wantRelease, d.Calls)
			}
		})
	}
}

func TestDeviceSharedLayoutsAndRenderPassStateDeduplication(t *testing.T) {
	runUnbatched := func(t *testing.T) {
		disableBatching = true
		t.Cleanup(func() { disableBatching = false })
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 320, 240)
		raster := newFakeRaster()
		raster.solid('A', 8, 12, 255)
		pixels := image.NewRGBA(image.Rect(0, 0, 8, 8))
		coverage := image.NewAlpha(image.Rect(0, 0, 8, 8))

		// First pass: pure clear (empty scene) must emit zero SetBindGroup(0).
		var empty scene.Scene
		empty.Reset(320, 240, black)
		if err := s.Render(&empty, raster); err != nil {
			t.Fatal(err)
		}
		for _, call := range d.Calls {
			if call.Method == "SetBindGroup" {
				t.Fatalf("empty clear-only pass unexpectedly emitted SetBindGroup: %+v", call)
			}
		}

		// Second pass: interleaved kinds, repeated identical scissor, empty clip,
		// consecutive glyph ranges, Glyph -> Mask pipeline reuse, and incompatible @group(1) transitions.
		d.Calls = nil
		var frame scene.Scene
		frame.Reset(320, 240, black)
		clipA := scene.Rect{X: 10, Y: 10, W: 200, H: 180}
		frame.PushClip(clipA)
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 20, H: 20}, Fill: white})
		// Nested identical clip and its PopClip both yield clipA, which must be deduplicated
		// while keeping two separate CmdGlyphs ranges that reuse pipeline, vbuf, and glyphTex.
		frame.PushClip(clipA)
		frame.AddGlyph(scene.Glyph{Key: key('A'), X: 20, Y: 30, Color: white})
		frame.PopClip()
		frame.AddGlyph(scene.Glyph{Key: key('A'), X: 40, Y: 30, Color: white})
		// Empty clip with AddGlyph (not culled by scene) enters renderPass and stops draws
		// without emitting SetScissorRect, then restores clipA (same as current scissor).
		frame.PushClip(scene.Rect{X: 300, Y: 200, W: 0, H: 0})
		frame.AddGlyph(scene.Glyph{Key: key('A'), X: 300, Y: 210, Color: white})
		frame.PopClip()
		// Force layout01Tex -> layout0 -> layout01Tex (rebinding glyphTex) -> Mask -> Image -> Shadow.
		frame.AddQuad(scene.Quad{Bounds: scene.Rect{X: 60, Y: 20, W: 20, H: 20}, Fill: white})
		frame.AddGlyph(scene.Glyph{Key: key('A'), X: 80, Y: 30, Color: white})
		frame.AddMask(scene.Mask{Key: 1, Src: coverage, X: 40, Y: 20, Color: white})
		frame.AddImage(scene.Image{Key: 2, Src: pixels, Bounds: scene.Rect{X: 100, Y: 20, W: 16, H: 16}, Opacity: 1})
		frame.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 120, Y: 20, W: 20, H: 20}, Blur: 4, Color: white})
		frame.PopClip()

		if err := s.Render(&frame, raster); err != nil {
			t.Fatal(err)
		}
		if len(d.Violations) > 0 {
			t.Fatalf("unexpected strict violations: %v", d.Violations)
		}

		var group0Bindings, setPipelines, glyphMaskPipelines, draws int
		var lastVBuf uint64
		var group1Handles, vertexBuffers, glyphDrawStarts []uint64
		var scissors [][4]uint64
		p := c.sets[s.format]
		for _, call := range d.Calls {
			switch call.Method {
			case "SetBindGroup":
				switch call.Arguments[0] {
				case 0:
					group0Bindings++
				case 1:
					group1Handles = append(group1Handles, call.Arguments[1])
				}
			case "SetScissorRect":
				scissors = append(scissors, [4]uint64{call.Arguments[0], call.Arguments[1], call.Arguments[2], call.Arguments[3]})
			case "SetPipeline":
				setPipelines++
				if call.Arguments[0] == uint64(p.glyph) {
					glyphMaskPipelines++
				}
			case "SetVertexBuffer":
				lastVBuf = call.Arguments[1]
				vertexBuffers = append(vertexBuffers, lastVBuf)
			case "Draw":
				draws++
				if lastVBuf == uint64(c.activeSlot().glyphs.buffer) {
					glyphDrawStarts = append(glyphDrawStarts, call.Arguments[3])
				}
			}
		}
		if group0Bindings != 1 {
			t.Fatalf("SetBindGroup(0) count = %d, want 1", group0Bindings)
		}
		wantGroup1 := []uint64{
			uint64(c.glyphTex),
			uint64(c.glyphTex),
			uint64(c.maskCache.pages[0].group),
			uint64(c.cache.entries[2].group),
		}
		if !slices.Equal(group1Handles, wantGroup1) {
			t.Fatalf("SetBindGroup(1) handles = %v, want %v", group1Handles, wantGroup1)
		}
		wantScissors := [][4]uint64{{10, 10, 200, 180}, {0, 0, 320, 240}}
		if !slices.Equal(scissors, wantScissors) {
			t.Fatalf("SetScissorRect = %v, want %v (identical repeated scissor must be skipped)", scissors, wantScissors)
		}
		// Quad -> (Glyph, Glyph) -> Quad -> (Glyph == Mask) -> Image -> Shadow = 6 pipeline switches.
		if setPipelines != 6 || glyphMaskPipelines != 2 {
			t.Fatalf("SetPipeline count = %d (glyph=%d), want 6 (glyph=2)", setPipelines, glyphMaskPipelines)
		}
		slot := c.activeSlot()
		wantVBufs := []uint64{
			uint64(slot.quads.buffer),
			uint64(slot.glyphs.buffer),
			uint64(slot.quads.buffer),
			uint64(slot.glyphs.buffer),
			uint64(slot.masks.buffer),
			uint64(slot.images.buffer),
			uint64(slot.shadows.buffer),
		}
		if !slices.Equal(vertexBuffers, wantVBufs) {
			t.Fatalf("SetVertexBuffer = %v, want %v", vertexBuffers, wantVBufs)
		}
		// Empty-clip glyph (instance 2) was skipped; remaining 8 primitive ranges emit 8 Draws.
		if draws != 8 {
			t.Fatalf("Draw count = %d, want 8", draws)
		}
		wantGlyphStarts := []uint64{0, 1, 3}
		if !slices.Equal(glyphDrawStarts, wantGlyphStarts) {
			t.Fatalf("glyph Draw firstInstances = %v, want %v", glyphDrawStarts, wantGlyphStarts)
		}
	}

	runBatched := func(t *testing.T) {
		c, d := recordingContext(t)
		s := recordingSurface(t, c, 320, 240)
		raster := newFakeRaster()
		raster.solid('A', 8, 12, 255)
		pixels := image.NewRGBA(image.Rect(0, 0, 8, 8))
		coverage := image.NewAlpha(image.Rect(0, 0, 8, 8))

		// Empty clear-only pass must still emit zero SetBindGroup(0).
		var empty scene.Scene
		empty.Reset(320, 240, black)
		if err := s.Render(&empty, raster); err != nil {
			t.Fatal(err)
		}
		for _, call := range d.Calls {
			if call.Method == "SetBindGroup" {
				t.Fatalf("empty clear-only pass unexpectedly emitted SetBindGroup: %+v", call)
			}
		}

		// 1. Disjoint primitives strictly inside clipA normalize scissor to [0,0,320,240]
		// (zero SetScissorRect) and coalesce across interleaved kinds.
		d.Calls = nil
		var disjoint scene.Scene
		disjoint.Reset(320, 240, black)
		clipA := scene.Rect{X: 10, Y: 10, W: 200, H: 180}
		disjoint.PushClip(clipA)
		disjoint.AddQuad(scene.Quad{Bounds: scene.Rect{X: 20, Y: 20, W: 10, H: 10}, Fill: white})
		disjoint.PushClip(clipA)
		disjoint.AddGlyph(scene.Glyph{Key: key('A'), X: 35, Y: 32, Color: white})
		disjoint.PopClip()
		disjoint.AddGlyph(scene.Glyph{Key: key('A'), X: 50, Y: 32, Color: white})
		disjoint.PushClip(scene.Rect{X: 300, Y: 200, W: 0, H: 0})
		disjoint.AddGlyph(scene.Glyph{Key: key('A'), X: 300, Y: 210, Color: white})
		disjoint.PopClip()
		disjoint.AddQuad(scene.Quad{Bounds: scene.Rect{X: 70, Y: 20, W: 10, H: 10}, Fill: white})
		disjoint.AddGlyph(scene.Glyph{Key: key('A'), X: 90, Y: 32, Color: white})
		disjoint.AddMask(scene.Mask{Key: 1, Src: coverage, X: 110, Y: 20, Color: white})
		disjoint.AddImage(scene.Image{Key: 2, Src: pixels, Bounds: scene.Rect{X: 130, Y: 20, W: 16, H: 16}, Opacity: 1})
		disjoint.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 160, Y: 20, W: 10, H: 10}, Blur: 4, Color: white})
		disjoint.PopClip()

		if err := s.Render(&disjoint, raster); err != nil {
			t.Fatal(err)
		}
		if len(d.Violations) > 0 {
			t.Fatalf("batched disjoint strict violations: %v", d.Violations)
		}
		var group0Bindings, setPipelines, draws, scissorCalls int
		for _, call := range d.Calls {
			switch call.Method {
			case "SetBindGroup":
				if call.Arguments[0] == 0 {
					group0Bindings++
				}
			case "SetScissorRect":
				scissorCalls++
			case "SetPipeline":
				setPipelines++
			case "Draw":
				draws++
			}
		}
		if group0Bindings != 1 || scissorCalls != 0 || setPipelines != 4 || draws != 5 {
			t.Fatalf("batched disjoint: group0=%d scissors=%d pipelines=%d draws=%d, want 1/0/4/5",
				group0Bindings, scissorCalls, setPipelines, draws)
		}

		// 2. Overlapping primitives all crossing clipA left edge (x=10) keep clipA's
		// scissor, skip identical repeated SetScissorRect, and rebind @group(1)
		// across layout01Tex -> layout0 -> layout01Tex.
		d.Calls = nil
		var overlap scene.Scene
		overlap.Reset(320, 240, black)
		overlap.PushClip(clipA)
		overlap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 20, W: 24, H: 24}, Fill: white})
		overlap.AddGlyph(scene.Glyph{Key: key('A'), X: 8, Y: 34, Color: white})
		overlap.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 22, W: 24, H: 24}, Fill: white})
		overlap.AddGlyph(scene.Glyph{Key: key('A'), X: 9, Y: 34, Color: white})
		overlap.AddMask(scene.Mask{Key: 1, Src: coverage, X: 8, Y: 20, Color: white})
		overlap.AddImage(scene.Image{Key: 2, Src: pixels, Bounds: scene.Rect{X: 8, Y: 20, W: 16, H: 16}, Opacity: 1})
		overlap.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 14, Y: 20, W: 16, H: 16}, Blur: 4, Color: white})
		overlap.PopClip()

		if err := s.Render(&overlap, raster); err != nil {
			t.Fatal(err)
		}
		if len(d.Violations) > 0 {
			t.Fatalf("batched overlap strict violations: %v", d.Violations)
		}
		group0Bindings = 0
		var group1Handles []uint64
		var scissors [][4]uint64
		for _, call := range d.Calls {
			switch call.Method {
			case "SetBindGroup":
				switch call.Arguments[0] {
				case 0:
					group0Bindings++
				case 1:
					group1Handles = append(group1Handles, call.Arguments[1])
				}
			case "SetScissorRect":
				scissors = append(scissors, [4]uint64{call.Arguments[0], call.Arguments[1], call.Arguments[2], call.Arguments[3]})
			}
		}
		if group0Bindings != 1 {
			t.Fatalf("batched overlap SetBindGroup(0) = %d, want 1", group0Bindings)
		}
		wantGroup1 := []uint64{
			uint64(c.glyphTex),
			uint64(c.glyphTex),
			uint64(c.maskCache.pages[0].group),
			uint64(c.cache.entries[2].group),
		}
		if !slices.Equal(group1Handles, wantGroup1) {
			t.Fatalf("batched overlap SetBindGroup(1) = %v, want %v", group1Handles, wantGroup1)
		}
		wantScissors := [][4]uint64{{10, 10, 200, 180}}
		if !slices.Equal(scissors, wantScissors) {
			t.Fatalf("batched overlap SetScissorRect = %v, want %v", scissors, wantScissors)
		}
	}

	t.Run("unbatched", runUnbatched)
	t.Run("batched", runBatched)
}

func TestDevicePooledLargerLayerTextureEmitsInitialScissor(t *testing.T) {
	c, d := recordingContext(t)
	s := recordingSurface(t, c, 400, 400)

	// Frame 1: allocate a 512x512 pooled layer texture (2 quads avoid layer elision).
	var big scene.Scene
	big.Reset(400, 400, black)
	big.PushLayer(plainLayer(scene.Rect{W: 300, H: 300}, 0.8))
	big.AddQuad(scene.Quad{Bounds: scene.Rect{W: 300, H: 300}, Fill: white})
	big.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 40, H: 40}, Fill: white})
	big.PopLayer()
	if err := s.Render(&big, nil); err != nil {
		t.Fatal(err)
	}
	if len(c.layerPool) != 1 || c.layerPool[0].width != 512 || c.layerPool[0].height != 512 {
		t.Fatalf("unexpected layer pool after frame 1: %+v", c.layerPool)
	}

	// Frame 2: reuse the 512x512 pooled texture for a 256x256 planned page (0,0,256,256).
	// Because WebGPU initializes scissor to the attachment size [0,0,512,512], the offscreen
	// pass MUST NOT skip SetScissorRect(0,0,256,256).
	d.Calls = nil
	var small scene.Scene
	small.Reset(400, 400, black)
	small.PushLayer(plainLayer(scene.Rect{W: 256, H: 256}, 0.8))
	small.AddQuad(scene.Quad{Bounds: scene.Rect{W: 256, H: 256}, Fill: white})
	small.AddQuad(scene.Quad{Bounds: scene.Rect{X: 10, Y: 10, W: 40, H: 40}, Fill: white})
	small.PopLayer()
	if err := s.Render(&small, nil); err != nil {
		t.Fatal(err)
	}
	if len(c.layerPool) != 1 {
		t.Fatalf("expected pooled texture reuse, pool len = %d", len(c.layerPool))
	}

	var firstPass uint64
	var pageScissors [][4]uint64
	for _, call := range d.Calls {
		switch call.Method {
		case "BeginRenderPass":
			if firstPass == 0 {
				firstPass = call.Handle
			}
		case "SetScissorRect":
			if call.Handle == firstPass {
				pageScissors = append(pageScissors, [4]uint64{call.Arguments[0], call.Arguments[1], call.Arguments[2], call.Arguments[3]})
			}
		}
	}
	want := [4]uint64{0, 0, 256, 256}
	if len(pageScissors) != 1 || pageScissors[0] != want {
		t.Fatalf("offscreen pass scissors = %v, want [%v]", pageScissors, want)
	}
}

type failLayoutZeroDevice struct {
	*webgputest.Device
	calls  int
	failAt int
}

func (f *failLayoutZeroDevice) failNext(method string) bool {
	f.calls++
	if f.calls == f.failAt {
		f.InjectFault(errors.New("injected zero layout failure: " + method))
		return true
	}
	return false
}

func (f *failLayoutZeroDevice) CreateBindGroupLayout(desc webgpu.BindGroupLayoutDescriptor) webgpu.BindGroupLayout {
	if f.failNext("CreateBindGroupLayout") {
		return 0
	}
	return f.Device.CreateBindGroupLayout(desc)
}

func (f *failLayoutZeroDevice) CreatePipelineLayout(desc webgpu.PipelineLayoutDescriptor) webgpu.PipelineLayout {
	if f.failNext("CreatePipelineLayout") {
		return 0
	}
	return f.Device.CreatePipelineLayout(desc)
}

func TestDeviceEnsureLayoutsPartialFailureRollback(t *testing.T) {
	for _, zeroReturn := range []bool{false, true} {
		for failStep := 1; failStep <= 8; failStep++ {
			base := webgputest.New()
			base.Strict = true
			var dev webgpu.Device = base
			fd := &failLayoutZeroDevice{Device: base, failAt: failStep}
			if zeroReturn {
				dev = fd
			}
			c, err := NewContext(dev)
			if err != nil {
				t.Fatal(err)
			}
			if !zeroReturn {
				base.FailCreation = base.Creations + failStep
			}
			if err := c.ensureLayouts(); err == nil {
				t.Fatalf("zeroReturn=%v failStep=%d: expected ensureLayouts error", zeroReturn, failStep)
			}
			if c.group0Layout != 0 || c.group0ViewportLayout != 0 || c.group1TexLayout != 0 || c.group1TexSamplerLayout != 0 ||
				c.layout0 != 0 || c.layout01Tex != 0 || c.layout01TexSamp != 0 || c.layoutAtlasCopy != 0 {
				t.Fatalf("zeroReturn=%v failStep=%d: partial layout handles published on Context", zeroReturn, failStep)
			}
			c.Close()
			if len(base.Violations) > 0 {
				t.Fatalf("zeroReturn=%v failStep=%d: violations/leaks: %v", zeroReturn, failStep, base.Violations)
			}
		}
	}

	// Pre-existing device fault short-circuits before issuing any layout creation.
	base := webgputest.New()
	base.Strict = true
	c, err := NewContext(base)
	if err != nil {
		t.Fatal(err)
	}
	creationsBefore := base.Creations
	base.InjectFault(errors.New("pre-existing fault"))
	if err := c.ensureLayouts(); err == nil {
		t.Fatal("expected ensureLayouts error on faulted Context")
	}
	if base.Creations != creationsBefore {
		t.Fatalf("ensureLayouts issued %d creations after pre-existing fault", base.Creations-creationsBefore)
	}
	c.Close()
	if len(base.Violations) > 0 {
		t.Fatalf("faulted ensureLayouts violations: %v", base.Violations)
	}
}

func layerPoolScene(side, depth int) *scene.Scene {
	var sc scene.Scene
	sc.Reset(side, side, black)
	r := scene.Rect{W: float32(side), H: float32(side)}
	for range depth {
		sc.PushLayer(plainLayer(r, 1))
	}
	sc.AddQuad(scene.Quad{Bounds: r, Fill: white})
	for range depth {
		sc.PopLayer()
	}
	return &sc
}

func TestLayerPoolAlignmentAndIdle(t *testing.T) {
	c, _ := recordingContext(t)
	for _, size := range []struct{ side, page int }{{256, 256}, {257, 512}, {256, 256}} {
		prepareFrame(t, c, layerPoolScene(size.side, 1), nil)
		if tex := c.pages[0].tex; tex.width != size.page || tex.height != size.page {
			t.Fatalf("side %d: best fit %dx%d, want %d", size.side, tex.width, tex.height, size.page)
		}
	}
	empty := layerPoolScene(32, 0)
	for range 60 {
		prepareFrame(t, c, empty, nil)
	}
	if stats := c.Stats(); stats.LayerTextures != 1 || stats.LayerTextureBytes != 256*256*4 {
		t.Fatalf("60 idle frames: %+v", stats)
	}
	prepareFrame(t, c, empty, nil)
	if len(c.layerPool) != 0 {
		t.Fatal("texture survived 61 idle frames")
	}
}

func TestLayerPoolGrowthAndDownsize(t *testing.T) {
	c, _ := recordingContext(t)
	for size := 256; size <= 4096; size += 256 {
		prepareFrame(t, c, layerPoolScene(size, 1), nil)
		if n := c.Stats().LayerTextureBytes; n > layerPoolBudget || n < uint64(size*size*4) {
			t.Fatalf("side %d: pool %d bytes", size, n)
		}
	}
	peak := c.pages[0].tex
	small := layerPoolScene(256, 1)
	for range layerSmallFrames {
		prepareFrame(t, c, small, nil)
		if c.pages[0].tex != peak {
			t.Fatal("downsized during short fluctuation")
		}
	}
	// A quarter-full page and a gap both reset the streak.
	prepareFrame(t, c, layerPoolScene(2048, 1), nil)
	if peak.smallFrames != 0 {
		t.Fatal("quarter-full page counted as underused")
	}
	prepareFrame(t, c, small, nil)
	prepareFrame(t, c, layerPoolScene(256, 0), nil)
	for range layerSmallFrames {
		prepareFrame(t, c, small, nil)
	}
	if c.pages[0].tex != peak || peak.smallFrames != layerSmallFrames {
		t.Fatal("nonconsecutive uses caused early downsizing")
	}
	prepareFrame(t, c, small, nil)
	if s := c.Stats(); s.LayerTextures != 1 || s.LayerTextureBytes != 256*256*4 || peak.group != 0 {
		t.Fatalf("oversized texture retained: %+v", s)
	}
}

func TestLayerPoolBudgetBoundaries(t *testing.T) {
	c, _ := recordingContext(t)
	const format = webgpu.TextureFormatRGBA8Unorm
	take := func(w, h int) *layerTexture {
		t.Helper()
		tex, err := c.layerTexture(format, w, h)
		if err != nil {
			t.Fatal(err)
		}
		return tex
	}
	c.cache.frame++
	large := take(4096, 4096)
	c.cache.frame++
	c.trimLayerBudget(layerPoolBudget)
	if c.Stats().LayerTextureBytes != layerPoolBudget {
		t.Fatal("evicted at the budget")
	}
	// One extra texel is the smallest possible increase in RGBA8 storage.
	if take(4096, 4096) != large {
		t.Fatal("lost the large texture")
	}
	tiny := take(1, 1)
	c.trimLayerBudget(layerPoolBudget)
	if c.Stats().LayerTextureBytes != layerPoolBudget+4 {
		t.Fatal("evicted a current-frame texture")
	}
	c.cache.frame++
	if take(1, 1) != tiny {
		t.Fatal("best fit did not reuse the small texture")
	}
	c.trimLayerBudget(layerPoolBudget)
	if c.Stats().LayerTextureBytes != 4 {
		t.Fatal("idle texture survived pressure")
	}
}

func TestLayerPoolSmallUseThresholds(t *testing.T) {
	for _, side := range []int{2048, 2049} {
		c, _ := recordingContext(t)
		prepareFrame(t, c, layerPoolScene(side, 1), nil)
		first := c.pages[0].tex
		for range layerSmallFrames + 1 {
			prepareFrame(t, c, layerPoolScene(256, 1), nil)
		}
		if (c.pages[0].tex == first) != (side == 2048) || len(c.layerPool) != 1 {
			t.Fatalf("side %d: wrong downsizing at large page threshold", side)
		}
	}
}

func TestLayerPoolPageLimit(t *testing.T) {
	c, d := recordingContext(t)
	sc := layerPoolScene(32, maxLayerPages)
	prepareFrame(t, c, sc, nil)
	if n := len(c.layerPool); n != 1024 {
		t.Fatalf("active pages = %d, want 1024", n)
	}
	first := c.pages[0].tex
	created := d.Creations
	over := layerPoolScene(32, maxLayerPages+1)
	if err := c.prepare(over, nil, 32, 32, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err == nil || d.Creations != created {
		t.Fatalf("1025 pages: err=%v creations=%d", err, d.Creations-created)
	}
	prepareFrame(t, c, sc, nil)
	if c.pages[0].tex != first || d.Creations != created {
		t.Fatal("over-budget working set churned across frames")
	}
	prepareFrame(t, c, layerPoolScene(32, 0), nil)
	if c.Stats().LayerTextureBytes != layerPoolBudget {
		t.Fatal("idle pages did not shrink to budget")
	}
}
