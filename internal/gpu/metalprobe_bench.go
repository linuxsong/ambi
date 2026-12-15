//go:build ambimetalbench && (darwin || linux) && !ios && !android

package gpu

import (
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// PrepareProbePipelines isolates the same five pipelines on both devices.
func (c *Context) PrepareProbePipelines() error {
	_, err := c.pipelines(webgpu.TextureFormatRGBA8Unorm)
	return err
}

// SubmitProbeFrame is a benchmark-only entry to the production encoder.
// The caller owns the persistent target and optional staging buffer, and
// must wait for completion before reusing either.
func (c *Context) SubmitProbeFrame(sc *scene.Scene, raster scene.GlyphRasterizer, target webgpu.Texture, view webgpu.TextureView, staging webgpu.Buffer, stride uint32) error {
	const format = webgpu.TextureFormatRGBA8Unorm
	w, h := sc.Width, sc.Height
	if err := c.prepare(sc, raster, w, h, format); err != nil {
		return err
	}
	enc := c.device.CreateCommandEncoder()
	if enc == 0 {
		return fmt.Errorf("probe: create command encoder: %v", c.fault())
	}
	defer c.device.ReleaseCommandEncoder(enc)
	if err := c.encode(enc, view, format, w, h, sc); err != nil {
		return err
	}
	if staging != 0 {
		c.device.CopyTextureToBuffer(enc, webgpu.TextureCopy{Texture: target},
			webgpu.BufferCopy{Layout: webgpu.TextureDataLayout{BytesPerRow: stride, RowsPerImage: uint32(h)}, Buffer: staging},
			webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1})
	}
	return c.submit(enc)
}
