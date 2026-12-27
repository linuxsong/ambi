package dev

import (
	"errors"
	"image"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/swscreenshot"
)

var errScreenshotUnsupported = errors.New("dev: headless backend does not support offscreen screenshots")

func ensureSoftwareScreenshotFactory(bridge corebridge.AppHandle) {
	if bridge == nil {
		return
	}
	cfg, ok := bridge.(corebridge.OffscreenScreenshotConfig)
	if !ok || cfg.HasOffscreenRasterizerFactory() {
		return
	}
	cfg.SetOffscreenRasterizerFactory(func() corebridge.OffscreenRasterizer {
		return swscreenshot.New()
	})
}

func (h *Headless) screenshot(redactPrivate bool) (*image.RGBA, error) {
	if h.isNil() {
		return nil, errNilHeadless
	}
	shooter, ok := h.handle.(corebridge.HeadlessScreenshotter)
	if !ok {
		return nil, errScreenshotUnsupported
	}
	return shooter.Screenshot(redactPrivate)
}

// Screenshot renders h's latest committed frame offscreen via the software
// rasterizer and returns a premultiplied RGBA image. Local Headless screenshots
// render full UI pixels while still redacting HostPrivate native host snapshots.
func (h *Headless) Screenshot() (*image.RGBA, error) {
	return h.screenshot(false)
}

// ScreenshotRedacted renders h's latest committed frame offscreen with full
// privacy redaction applied (matching low-privilege Agent screenshots): all
// Private subtrees and HostPrivate snapshots are physically omitted and replaced
// in place by opaque black masks respecting Clip.MaskIndex, enclosing layer
// transforms, opacity, and sibling Z-order, while legacy Quad.Redact
// placeholders are materialized in place as opaque fills.
func (h *Headless) ScreenshotRedacted() (*image.RGBA, error) {
	return h.screenshot(true)
}
