package gpu

import (
	"errors"
	"fmt"
	"image"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// maxImageSize bounds offscreen targets; it is within the WebGPU default
// maxTextureDimension2D.
const maxImageSize = 8192

// RenderImage renders sc into a new sc.Width×sc.Height RGBA8Unorm texture and
// reads it back. It blocks until the GPU finishes. Pixels are premultiplied,
// matching image.RGBA. Intended for tests and screenshots.
func (c *Context) RenderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error) {
	return c.renderImage(sc, raster, webgpu.TextureFormatRGBA8Unorm)
}

// renderImage renders into a texture of format, RGBA8Unorm or BGRA8Unorm
// (the usual surface format); BGRA pixels are swizzled back to RGBA.
func (c *Context) renderImage(sc *scene.Scene, raster scene.GlyphRasterizer, format webgpu.TextureFormat) (*image.RGBA, error) {
	if c.closed {
		return nil, ErrClosed
	}
	if err := c.fault(); err != nil {
		return nil, c.stageDeviceErr(err)
	} else if c.device != nil && c.device.DeviceLost() {
		return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost"))
	}
	if sc == nil {
		return nil, sceneContentErr(errors.New("gpu: nil scene"))
	}
	w, h := sc.Width, sc.Height
	if w <= 0 || h <= 0 || w > maxImageSize || h > maxImageSize {
		return nil, sceneContentErr(fmt.Errorf("gpu: invalid image size %dx%d", w, h))
	}
	if err := c.prepare(sc, raster, w, h, format); err != nil {
		if c.device != nil && (c.device.DeviceLost() || c.device.Fault() != nil) {
			return nil, c.stageDeviceErr(err)
		}
		return nil, err
	}
	submitted := false
	defer func() {
		if !submitted {
			c.flushWrites()
		}
	}()
	size := webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}
	tex := c.device.CreateTexture(webgpu.TextureDescriptor{
		Label:  "offscreen",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: format,
	})
	if tex == 0 {
		return nil, c.faultOr("gpu: offscreen texture creation failed")
	}
	defer c.device.ReleaseTexture(tex)
	view := c.device.CreateTextureView(tex)
	if view == 0 {
		return nil, c.faultOr("gpu: offscreen view creation failed")
	}
	defer c.device.ReleaseTextureView(view)

	// Buffer copies need 256-byte aligned rows.
	stride := (w*4 + 255) &^ 255
	bufSize := uint64(stride * h)
	buf := c.device.CreateBuffer(webgpu.BufferDescriptor{
		Label: "readback", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: bufSize,
	})
	if buf == 0 {
		return nil, c.faultOr("gpu: readback buffer creation failed")
	}
	defer c.device.ReleaseBuffer(buf)

	enc := c.device.CreateCommandEncoder()
	if enc == 0 {
		return nil, c.faultOr("gpu: command encoder creation failed")
	}
	defer c.device.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, format, w, h, sc); err != nil {
		return nil, err
	}
	c.device.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(h)}, Buffer: buf},
		size)
	if err := c.submit(enc); err != nil {
		return nil, err
	}
	submitted = true
	if err := c.fault(); err != nil {
		return nil, err
	}

	var img *image.RGBA
	var mapError error
	c.device.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		mapError = err
		if err != nil {
			return
		}
		img = image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			copy(img.Pix[y*img.Stride:y*img.Stride+w*4], data[y*stride:])
		}
	})
	if mapError != nil {
		return nil, c.stageDeviceErr(mapError)
	}
	if img == nil {
		return nil, errors.New("gpu: synchronous readback unavailable")
	}
	if format == webgpu.TextureFormatBGRA8Unorm {
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		}
	}
	return img, c.fault()
}
