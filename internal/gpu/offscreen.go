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

func offscreenBufferStride(width int) int {
	return (width*4 + 255) &^ 255
}

func copyRGBAFromMappedBytes(data []byte, width, height, stride int, format webgpu.TextureFormat) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		copy(img.Pix[y*img.Stride:y*img.Stride+width*4], data[y*stride:])
	}
	if format == webgpu.TextureFormatBGRA8Unorm {
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		}
	}
	return img
}

func (c *Context) validateOffscreenScene(sc *scene.Scene) (int, int, error) {
	if c.closed {
		return 0, 0, ErrClosed
	}
	if err := c.fault(); err != nil {
		return 0, 0, c.stageDeviceErr(err)
	} else if c.draw != nil && c.draw.DeviceLost() {
		return 0, 0, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost"))
	}
	if sc == nil {
		return 0, 0, sceneContentErr(errors.New("gpu: nil scene"))
	}
	w, h := sc.Width, sc.Height
	if w <= 0 || h <= 0 || w > maxImageSize || h > maxImageSize {
		return 0, 0, sceneContentErr(fmt.Errorf("gpu: invalid image size %dx%d", w, h))
	}
	return w, h, nil
}

func (c *Context) prepareOffscreenScene(sc *scene.Scene, raster scene.GlyphRasterizer, w, h int, format webgpu.TextureFormat) error {
	if err := c.prepare(sc, raster, w, h, format); err != nil {
		if c.draw != nil && (c.draw.DeviceLost() || c.draw.Fault() != nil) {
			return c.stageDeviceErr(err)
		}
		return err
	}
	return nil
}

func (c *Context) encodeAndSubmitOffscreen(sc *scene.Scene, tex webgpu.Texture, view webgpu.TextureView, format webgpu.TextureFormat, buf webgpu.Buffer, stride int) error {
	w, h := sc.Width, sc.Height
	size := webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}
	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		return c.faultOr("gpu: command encoder creation failed")
	}
	defer c.draw.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, format, w, h, sc); err != nil {
		return err
	}
	c.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: tex},
		webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(stride), RowsPerImage: uint32(h)}, Buffer: buf},
		size)
	if err := c.submit(enc); err != nil {
		return err
	}
	return c.fault()
}

// renderImage renders into a texture of format, RGBA8Unorm or BGRA8Unorm
// (the usual surface format); BGRA pixels are swizzled back to RGBA.
func (c *Context) renderImage(sc *scene.Scene, raster scene.GlyphRasterizer, format webgpu.TextureFormat) (*image.RGBA, error) {
	w, h, err := c.validateOffscreenScene(sc)
	if err != nil {
		return nil, err
	}
	if err := c.prepareOffscreenScene(sc, raster, w, h, format); err != nil {
		return nil, err
	}
	submitted := false
	defer func() {
		if !submitted {
			c.flushWrites()
		}
	}()
	size := webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "offscreen",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: format,
	})
	if tex == 0 {
		return nil, c.faultOr("gpu: offscreen texture creation failed")
	}
	defer c.draw.ReleaseTexture(tex)
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		return nil, c.faultOr("gpu: offscreen view creation failed")
	}
	defer c.draw.ReleaseTextureView(view)

	// Buffer copies need 256-byte aligned rows.
	stride := offscreenBufferStride(w)
	bufSize := uint64(stride * h)
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "readback", Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination, Size: bufSize,
	})
	if buf == 0 {
		return nil, c.faultOr("gpu: readback buffer creation failed")
	}
	defer c.draw.ReleaseBuffer(buf)

	if err := c.encodeAndSubmitOffscreen(sc, tex, view, format, buf, stride); err != nil {
		return nil, err
	}
	submitted = true

	var img *image.RGBA
	var mapError error
	c.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		mapError = err
		if err != nil {
			return
		}
		img = copyRGBAFromMappedBytes(data, w, h, stride, format)
	})
	if mapError != nil {
		return nil, c.stageDeviceErr(mapError)
	}
	if img == nil {
		return nil, errors.New("gpu: synchronous readback unavailable")
	}
	return img, c.fault()
}
