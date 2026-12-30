// Package gpu renders scene.Scene display lists using a WebGPU device.
//
// # Objects
//
// A Context owns
// the device plus everything shared by all windows: pipelines, instance
// buffers, the persistent glyph atlas, the image texture cache and the mask
// pages. A Surface presents to one native window; Context.RenderImage renders
// offscreen and reads pixels back.
//
// Each Context, all Surfaces created from it, its shared caches, and the
// underlying wgpu-native device objects are exclusively owned by a single
// serial thread for their entire lifetime: the UI thread in inline mode, or the
// dedicated OS-locked render thread in threaded mode. Never share or borrow a
// Context or Surface across threads.
//
// # Color convention
//
// Targets use non-sRGB 8-bit formats (BGRA8Unorm or RGBA8Unorm). When the
// target working space is SurfaceColorSpaceSRGB (the default for Surface,
// offscreen RenderImage, and ReadbackQueue), scene colors and sRGB images pass
// through without linearization or matrix conversion, matching browser blending;
// Display P3 images are converted into sRGB in fs_image. When a Surface is
// configured for SurfaceColorSpaceDisplayP3, sRGB images are converted in
// fs_image and CPU vector colors (clear, quads, shadows, masks, glyphs after
// sRGB glyphTone bucketing, and premultiplied gradient masks) are converted
// via colorForWorkingSpace / premulColorForWorkingSpace using the matching D65
// matrix and sRGB transfer curve, with Display P3 images passing through.
// Colors are straight (non-premultiplied) alpha except where documented as
// premultiplied; blending is the standard "over" operator (color
// SrcAlpha/OneMinusSrcAlpha, alpha One/OneMinusSrcAlpha). The clear color is
// premultiplied before use, so target pixels hold premultiplied color; with an
// opaque clear color this equals straight alpha, and RenderImage results are
// valid image.RGBA values.
//
// # Rendering
//
// Scene commands are executed in order with one draw call per CmdQuads,
// CmdGlyphs or CmdShadows command and one per run of consecutive images
// sharing a texture in a CmdImages command, or sharing a page in a CmdMasks
// command. CmdClip sets the scissor to the
// pixels whose centers lie inside the clip rectangle; every following
// instance records the chain of nested rounded and inset clips (at most
// scene.MaxClipMaskDepth, deeper ones continue in segment layers), minus the
// masks that cover it fully, and the fragment shaders intersect them with
// anti-aliasing (see clip.go).
//
// Quads are anti-aliased rounded rectangles evaluated with a signed distance
// field, with an optional uniform border inside the bounds. Shadows use a
// closed-form Gaussian-blurred rounded rectangle (exact along x, four samples
// along y) with standard deviation Blur/2. Glyph baselines are snapped to
// whole pixels; horizontal origins are quantized to quarter pixels
// (scene.SnapGlyphX), the quarter is rasterized into the mask as
// GlyphKey.SubX, and the quad sits on the whole pixel. Coverage masks live in
// an R8Unorm atlas, one entry per key and phase: misses are rasterized
// through scene.GlyphRasterizer and uploaded as sub-rectangles; the atlas
// doubles in size when full. At its maximum size it evicts least recently
// used glyphs: the glyphs of the current frame and the most recently used
// others, up to half of the atlas, are copied on the GPU into a freshly
// packed texture and the rest are dropped. Only when a frame does not fit
// next to those is the atlas cleared and rebuilt from that frame's glyphs.
//
// Images are cached as one RGBA8Unorm texture per scene.Image Key, uploaded
// once from the already premultiplied image.RGBA pixels, sampled with linear
// filtering and blended as premultiplied color. The cache releases textures
// least recently used first beyond a 256 MiB budget, and textures not drawn
// for 600 prepared scenes; textures drawn by the current scene are kept.
//
// Masks (canvas path tiles of up to scene.MaskSize pixels a side) are cached
// by Key in slots of R8Unorm pages of 2048x2048 texels, uploaded once and
// drawn texel for pixel by the glyph pipeline at the whole pixel nearest to
// their position. A miss takes a free slot or a new page; nothing is evicted
// while a scene resolves its masks. After each scene the cache drops masks
// not drawn for 600 prepared scenes, then least recently used masks not
// drawn by that scene until 16 pages' worth remain, and releases pages
// beyond 16 once no mask remains in them. A scene may draw at most 64 pages
// of masks.
package gpu
