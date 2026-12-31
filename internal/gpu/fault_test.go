//go:build !wasm && !android && !ios

package gpu

import (
	"image/color"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/linuxsong/ambi/internal/scene"
)

// TestNativeDeviceLossProbe verifies that a failed queue write and the
// native encoder probe classify an actual destroyed device as lost.
func TestNativeDeviceLossProbe(t *testing.T) {
	requireWGPUBackend(t)
	c := openTestContext(t)
	if err := c.draw.(*wgpunative.Device).DestroyForTest(); err != nil {
		t.Fatal(err)
	}
	c.writeViewport(1, 1)
	if c.DeviceError() == nil || !c.draw.DeviceLost() {
		t.Fatalf("native device loss not detected: %v", c.DeviceError())
	}
}

// offscreenTarget creates a w×h render target of format and returns its view.
func offscreenTarget(t *testing.T, c *Context, format webgpu.TextureFormat, w, h int) webgpu.TextureView {
	t.Helper()
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Usage:  webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1},
		Format: format,
	})
	if tex == 0 {
		t.Fatal("texture creation failed")
	}
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		t.Fatal("view creation failed")
	}
	t.Cleanup(func() {
		c.draw.ReleaseTextureView(view)
		c.draw.ReleaseTexture(tex)
	})
	return view
}

// TestNativeEncodingValidation verifies the fault that guards submission
// is already observable when native Finish returns.
func TestNativeEncodingValidation(t *testing.T) {
	c := openTestContext(t)
	var sc scene.Scene
	sc.Reset(8, 8, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 4, H: 4}, Fill: red})
	if err := c.prepare(&sc, nil, 8, 8, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
		t.Fatal(err)
	}
	// Drawing with the BGRA pipelines into an RGBA target fails validation.
	view := offscreenTarget(t, c, webgpu.TextureFormatRGBA8Unorm, 8, 8)
	enc := c.draw.CreateCommandEncoder()
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, webgpu.TextureFormatBGRA8Unorm, 8, 8, &sc); err != nil {
		t.Fatal(err)
	}
	command := c.draw.Finish(enc)
	if command != 0 {
		c.draw.ReleaseCommandBuffer(command)
	}
	if c.DeviceError() == nil {
		t.Fatal("no validation fault after Finish")
	}
}

// An instance buffer above the device's maxBufferSize is a validation error
// that would poison the Context (and, once submitted, abort the process); the
// frame must fail cleanly instead.
func TestInstanceBufferLimit(t *testing.T) {
	c := newTestContext(t)
	s := c.activeSlot()
	if err := s.quads.ensure(c, maxBufferSize+1); err == nil {
		t.Fatal("no error for an instance buffer above maxBufferSize")
	}
	if s.quads.buffer != 0 {
		t.Fatal("a buffer was created")
	}
	// The largest allowed buffer is fine and the Context keeps working.
	if err := s.glyphs.ensure(c, maxBufferSize); err != nil {
		t.Fatal(err)
	}
	var sc scene.Scene
	sc.Reset(4, 4, black)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{W: 4, H: 4}, Fill: red})
	expect(t, render(t, c, &sc, nil), 0, map[[2]int]color.RGBA{{1, 1}: rgba(red)})
}
