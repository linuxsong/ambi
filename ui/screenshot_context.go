//go:build (darwin && !ios && arm64) || (linux && !android && (amd64 || arm64)) || (windows && amd64)

package ui

import (
	"fmt"
	"image"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/scene"
)

func renderOffscreen(a *App, f *frame) (*image.RGBA, error) {
	return renderOffscreenScene(a, f.scene)
}

func activeSharedContext(b gpuBackend) *gpu.Context {
	sb, ok := b.(sharedContextBackend)
	if !ok {
		return nil
	}
	return sb.activeContext()
}

func renderOffscreenScene(a *App, sc *scene.Scene) (*image.RGBA, error) {
	// Reuse the windows' device (and its glyph and image caches) when there is one.
	if ctx := activeSharedContext(a.gpu); ctx != nil {
		img, err := ctx.RenderImage(sc, a.fonts)
		return img, wrapOffscreenRenderError(ctx.DeviceError() != nil, err)
	}
	if c, ok := a.offscreen.(*gpu.Context); ok && c != nil && c.DeviceError() != nil {
		a.releaseOffscreen()
	}
	if a.offscreen == nil {
		ctx, err := openGPUContext(nil)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoRenderer, wrapGPUError(GPUStageDevice, err))
		}
		a.offscreen = ctx
	}
	off := a.offscreen.(*gpu.Context)
	img, err := off.RenderImage(sc, a.fonts)
	if err != nil {
		devErr := off.DeviceError() != nil
		wrapped := wrapOffscreenRenderError(devErr, err)
		if devErr {
			a.releaseOffscreen()
		}
		return nil, wrapped
	}
	return img, nil
}

// releaseOffscreen closes the device created by renderOffscreen. Each one
// holds its own device memory, which the driver may not reclaim until the
// process exits.
func (a *App) releaseOffscreen() {
	if c, ok := a.offscreen.(*gpu.Context); ok {
		c.Close()
	}
	a.offscreen = nil
}

// A completed asynchronous shot may upload fresh captures or replay snapshots
// that the window has since stopped drawing. Neither should repopulate the
// shared cache after the shot; keep textures still used by the surface.
func (w *windowRuntime) releaseShotTextures(sc *scene.Scene) {
	c, _ := w.app.offscreen.(*gpu.Context)
	if shared := activeSharedContext(w.app.gpu); shared != nil {
		c = shared
	}
	if c == nil {
		return
	}
	for _, im := range sc.Images {
		if im.Host && im.Src != nil && !slices.Contains(w.hostImages, im.Key) {
			c.ReleaseImages([]uint64{im.Key})
		}
	}
}
