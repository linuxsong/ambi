package corebridge

import "image"

// OffscreenRasterizer renders a committed *scene.Scene with an optional
// scene.GlyphRasterizer into a premultiplied RGBA image on the UI thread.
type OffscreenRasterizer interface {
	RenderImage(sceneVal any, glyphRasterizer any) (*image.RGBA, error)
	ReleaseImages(keys []uint64)
	Close()
}

// OffscreenRasterizerFactory constructs an independent per-window OffscreenRasterizer.
type OffscreenRasterizerFactory func() OffscreenRasterizer

// OffscreenScreenshotConfig is an optional AppHandle interface implemented by
// ambi/core so ambi/dev can lazily install a pure-Go software rasterizer
// factory without ambi/core importing internal/swrender or internal/swscreenshot.
type OffscreenScreenshotConfig interface {
	HasOffscreenRasterizerFactory() bool
	SetOffscreenRasterizerFactory(factory OffscreenRasterizerFactory)
}

// HeadlessScreenshotter is an optional HeadlessHandle interface implemented by
// core's headlessCore to render committed scenes offscreen without exposing
// internal/scene to ambi/dev.
type HeadlessScreenshotter interface {
	Screenshot(redactPrivate bool) (*image.RGBA, error)
}
