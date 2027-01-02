package gpu

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// growBuffer grows geometrically and shrinks after sustained low use.
// Releasing the old buffer is safe while submitted work still uses it;
// wgpu keeps it alive until that work completes.
type growBuffer struct {
	label  string
	usage  webgpu.BufferUsage
	buffer webgpu.Buffer
	size   uint64
	lowUse lowUseFrames
}

const (
	minInstanceBuffer    = 16 << 10
	instanceShrinkFrames = 60
)

type lowUseFrames int

// Halve capacity only after a full window at or below one quarter, leaving
// room for twice the recent peak without having to grow again.
func (f *lowUseFrames) shrink(used, capacity, floor uint64) bool {
	if capacity <= floor || used > capacity/4 {
		*f = 0
		return false
	}
	*f++
	if *f < instanceShrinkFrames {
		return false
	}
	*f = 0
	return true
}

// maxBufferSize is the WebGPU default maxBufferSize (256 MiB), the limit the
// device is created with. Creating a larger buffer is a validation error,
// which would leave the Context unusable.
const maxBufferSize = 256 << 20

// maxInstanceBufferSize is the limit instance buffers are checked against;
// tests lower it to reach the check without allocating 256 MiB.
var maxInstanceBufferSize uint64 = maxBufferSize

func (b *growBuffer) checkSize(need uint64) error {
	if need > maxInstanceBufferSize {
		return sceneContentErr(fmt.Errorf("gpu: %s need %d bytes, more than the %d-byte buffer limit", b.label, need, maxInstanceBufferSize))
	}
	return nil
}

// Account for an instance buffer once per prepared frame, including frames
// that upload nothing. Atlas redraws can also use the glyph buffer mid-frame.
func (b *growBuffer) prepareInstances(c *Context, need uint64) error {
	if b.lowUse.shrink(need, b.size, minInstanceBuffer) {
		return b.resize(c, max(b.size/2, minInstanceBuffer))
	}
	return b.ensure(c, need)
}

func (b *growBuffer) ensure(c *Context, need uint64) error {
	if need > b.size/4 {
		b.lowUse = 0
	}
	if need <= b.size {
		return nil
	}
	if err := b.checkSize(need); err != nil {
		return err
	}
	size := max(b.size, minInstanceBuffer)
	for size < need {
		size *= 2
	}
	return b.resize(c, size)
}

func (b *growBuffer) resize(c *Context, size uint64) error {
	buf := c.draw.CreateBuffer(webgpu.BufferDescriptor{Label: b.label, Usage: b.usage, Size: size})
	if buf == 0 {
		return c.faultOr("gpu: instance buffer creation failed")
	}
	// A handle returned while the device faulted is released, keeping the
	// old buffer.
	if err := c.fault(); err != nil {
		c.draw.ReleaseBuffer(buf)
		return err
	}
	if b.buffer != 0 {
		c.draw.ReleaseBuffer(b.buffer)
	}
	b.buffer, b.size = buf, size
	return nil
}

func (b *growBuffer) release(c *Context) {
	if b.buffer != 0 {
		c.draw.ReleaseBuffer(b.buffer)
	}
	b.buffer, b.size = 0, 0
}

// cmdRange is one prepared scene command: an instance range for draws, the
// clip index for CmdClip, or an internal kind (cmdScissor, cmdComposite).
// pass is the render pass it belongs to: 0 for the main target, 1 + page
// index for a layer page.
type cmdRange struct {
	kind       scene.CmdKind
	pass       uint16
	start, end uint32
}

// maxLayerPages bounds the page passes of one frame, far above what
// windows need.
const maxLayerPages = 1024

func validateScene(sc *scene.Scene) error {
	if err := validateSceneContent(sc); err != nil {
		return sceneContentErr(err)
	}
	return nil
}

func validateSceneContent(sc *scene.Scene) error {
	if sc == nil {
		return errors.New("gpu: nil scene")
	}
	if len(sc.ClipMasks) > 0 {
		var depthBuf [64]int
		var depths []int
		if len(sc.ClipMasks) <= len(depthBuf) {
			depths = depthBuf[:len(sc.ClipMasks)]
		} else {
			depths = make([]int, len(sc.ClipMasks))
		}
		for i, m := range sc.ClipMasks {
			if m.Parent < -1 || m.Parent >= int32(i) {
				return fmt.Errorf("gpu: scene clip mask %d: invalid parent %d", i, m.Parent)
			}
			d := 1
			if m.Parent >= 0 {
				d = depths[m.Parent] + 1
			}
			if d > scene.MaxClipMaskDepth {
				return fmt.Errorf("gpu: scene clip mask %d: chain depth %d exceeds %d", i, d, scene.MaxClipMaskDepth)
			}
			depths[i] = d
		}
	}
	var buf [16]int
	open := buf[:0] // layers begun and not ended, innermost last
	lastLayer := -1 // layer of the previous CmdLayer
	for i, cmd := range sc.Cmds {
		var n int
		switch cmd.Kind {
		case scene.CmdQuads:
			n = len(sc.Quads)
		case scene.CmdGlyphs:
			n = len(sc.Glyphs)
		case scene.CmdShadows:
			n = len(sc.Shadows)
		case scene.CmdImages:
			n = len(sc.Images)
		case scene.CmdMasks:
			n = len(sc.Masks)
		case scene.CmdGradMasks:
			n = len(sc.GradMasks)
		case scene.CmdClip:
			if cmd.Start < 0 || cmd.Start >= len(sc.Clips) {
				return fmt.Errorf("gpu: scene cmd %d: clip index %d out of range", i, cmd.Start)
			}
			if mi := sc.Clips[cmd.Start].MaskIndex; mi < -1 || int(mi) >= len(sc.ClipMasks) {
				return fmt.Errorf("gpu: scene cmd %d: clip mask index %d out of range", i, mi)
			}
			continue
		case scene.CmdLayer:
			// Scene appends layers as they begin, so each layer is begun
			// once and in index order.
			if cmd.Start <= lastLayer || cmd.Start >= len(sc.Layers) {
				return fmt.Errorf("gpu: scene cmd %d: layer index %d out of order or range", i, cmd.Start)
			}
			if k := sc.Layers[cmd.Start].TransformPlusOne; uint64(k) > uint64(len(sc.LayerTransforms)) {
				return fmt.Errorf("gpu: scene layer %d: transform index %d out of range", cmd.Start, int64(k)-1)
			}
			lastLayer = cmd.Start
			open = append(open, cmd.Start)
			continue
		case scene.CmdLayerEnd:
			if len(open) == 0 || open[len(open)-1] != cmd.Start {
				return fmt.Errorf("gpu: scene cmd %d: end of layer %d, which is not the innermost open one", i, cmd.Start)
			}
			open = open[:len(open)-1]
			continue
		default:
			return fmt.Errorf("gpu: scene cmd %d: unknown kind %d", i, cmd.Kind)
		}
		if cmd.Start < 0 || cmd.End < cmd.Start || cmd.End > n {
			return fmt.Errorf("gpu: scene cmd %d: range [%d,%d) out of bounds (%d)", i, cmd.Start, cmd.End, n)
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("gpu: scene has %d unended layers", len(open))
	}
	return nil
}

// prepare validates sc, resolves glyphs through the atlas (rasterizing and
// uploading misses), images through the texture cache and masks through the
// mask pages, and uploads all instance data. It touches no target, so it runs before a surface texture
// is acquired.
type instanceUpload struct {
	buf  *growBuffer
	data []byte
}

func (c *Context) frameUploads(s *frameUploadSlot) [7]instanceUpload {
	if c.batch.active {
		return [7]instanceUpload{
			{&s.quads, c.batch.uploadBytes(c, batchQuad)},
			{&s.glyphs, c.batch.uploadBytes(c, batchGlyph)},
			{&s.shadows, c.batch.uploadBytes(c, batchShadow)},
			{&s.images, c.batch.uploadBytes(c, batchImage)},
			{&s.masks, c.batch.uploadBytes(c, batchMask)},
			{&s.gradMasks, c.batch.uploadBytes(c, batchGradMask)},
			{&s.layers, c.batch.uploadBytes(c, batchLayer)},
		}
	}
	return [7]instanceUpload{
		{&s.quads, bytesOf(c.quadData)},
		{&s.glyphs, bytesOf(c.glyphData)},
		{&s.shadows, bytesOf(c.shadowData)},
		{&s.images, bytesOf(c.imageData)},
		{&s.masks, bytesOf(c.maskData)},
		{&s.gradMasks, bytesOf(c.gradMaskData)},
		{&s.layers, bytesOf(c.layerData)},
	}
}

func (c *Context) prepare(sc *scene.Scene, raster scene.GlyphRasterizer, width, height int, format webgpu.TextureFormat, workingSpace webgpu.SurfaceColorSpace) (err error) {
	if c.closed {
		return ErrClosed
	}
	if err := validateTargetColorSpace(format, workingSpace); err != nil {
		return err
	}
	c.batch.active = false
	writesBefore := c.stats.GlyphUploads + c.stats.ImageUploads + c.stats.MaskUploads
	defer func() {
		// Texture writes buildCommands queued before a later failure on a
		// healthy device are flushed, so staging does not grow across
		// retries (D313).
		if err != nil && c.fault() == nil && !c.closed &&
			c.stats.GlyphUploads+c.stats.ImageUploads+c.stats.MaskUploads > writesBefore {
			c.flushWrites()
		}
	}()
	if err := validateScene(sc); err != nil {
		return err
	}
	c.cache.frame++
	c.planLayers(sc)
	if len(c.pages) > maxLayerPages {
		return sceneContentErr(fmt.Errorf("gpu: scene layers need %d pages, more than %d", len(c.pages), maxLayerPages))
	}
	bucketizer, _ := raster.(scene.GlyphToneBucketizer)
	phaser, _ := raster.(scene.GlyphSubpixelPhaser)
	buildFrame := func() (bool, error) {
		f, bErr := c.buildCommands(sc, raster, bucketizer, phaser, width, height, workingSpace)
		if errors.Is(bErr, errMaskPagesFull) && c.trimMaskCache(true) {
			f, bErr = c.buildCommands(sc, raster, bucketizer, phaser, width, height, workingSpace)
		}
		return f, bErr
	}
	full, err := buildFrame()
	if err == nil && full {
		// The atlas is full at its maximum size: evict the least recently
		// used glyphs this frame does not draw and build again.
		if err = c.evictGlyphsMode(sc, bucketizer, phaser, workingSpace); err == nil {
			full, err = buildFrame()
		}
		if err == nil && full {
			// This frame's glyphs do not fit next to the recently used ones:
			// drop every cached glyph and rebuild from this frame's only.
			c.resetAtlas()
			if full, err = buildFrame(); err == nil && full {
				err = sceneContentErr(errors.New("gpu: glyphs of one frame exceed the maximum atlas size"))
			}
		}
	}
	if err == nil || c.fault() == nil {
		c.trimImages()
		c.trimMasks()
		c.trimLayers(format)
	}
	if err != nil {
		return err
	}
	if !disableBatching {
		c.batch.finalize(c, width, height)
	}
	// Resolve active slot after evictGlyphs/redrawAtlas so a mid-frame atlas
	// redraw submission has already rotated uploads onto the next slot.
	s := c.activeSlot()
	uploads := c.frameUploads(s)
	// Check every limit, then create every resource, then queue the writes,
	// so a failure leaves no partial frame in the queue.
	if err := c.checkMaskTexture(); err != nil {
		return err
	}
	if len(c.pages) > 0 {
		if err := s.layerViews.checkSize(uint64(len(c.pages)) * layerSlotSize); err != nil {
			return err
		}
	}
	for _, u := range uploads {
		if err := u.buf.checkSize(uint64(len(u.data))); err != nil {
			return err
		}
	}
	if err := c.prepareMaskTexture(len(c.clipMasks)); err != nil {
		return err
	}
	if _, err := c.pipelines(format); err != nil {
		return err
	}
	if _, err := c.mainGroup0(); err != nil {
		return err
	}
	hasGlyphs := len(c.glyphData) > 0
	if c.batch.active {
		hasGlyphs = c.batch.uploaded[batchGlyph] > 0
	}
	if hasGlyphs {
		if _, err := c.glyphBindGroup(); err != nil {
			return err
		}
	}
	for _, u := range uploads {
		if err := u.buf.prepareInstances(c, uint64(len(u.data))); err != nil {
			return err
		}
	}
	if len(c.pages) > 0 {
		if err := c.prepareLayers(format); err != nil {
			return err
		}
	}
	if c.batch.active {
		if err := c.resolveBatchGroups(); err != nil {
			return err
		}
	} else if err := c.instanceGroups(); err != nil {
		return err
	}
	c.uploadMaskTexture()
	for _, u := range uploads {
		if len(u.data) > 0 {
			c.draw.WriteBuffer(u.buf.buffer, 0, u.data)
			c.stats.InstanceBytes += uint64(len(u.data))
		}
	}
	c.writeViewport(width, height)
	if len(c.pages) > 0 {
		c.uploadLayerViews()
	}
	if err := c.fault(); err != nil {
		return c.stageDeviceErr(err)
	}
	c.mainClear = colorForWorkingSpace(sc.Clear, workingSpace)
	return nil
}

func validateTargetColorSpace(format webgpu.TextureFormat, workingSpace webgpu.SurfaceColorSpace) error {
	if webgpu.IsValidSurfaceColorPair(format, workingSpace) {
		return nil
	}
	return fmt.Errorf("gpu: invalid render target format/working space pair: format %d with working space %d", format, workingSpace)
}

// minShadowSigma keeps unblurred shadows well defined: a Gaussian this narrow
// only anti-aliases the edge.
const minShadowSigma = 0.2

func clampUnit(v float32) float64 {
	if !(v > 0) { // also handles NaN and -Inf
		return 0
	}
	if v > 1 {
		return 1
	}
	return float64(v)
}

func glyphTone(c scene.Color) uint8 {
	// Rec. 709 sRGB luma quantized into four buckets (0..3).
	lum := 0.2126*clampUnit(c.R) + 0.7152*clampUnit(c.G) + 0.0722*clampUnit(c.B)
	switch {
	case lum < 0.25:
		return 0
	case lum < 0.50:
		return 1
	case lum < 0.75:
		return 2
	default:
		return 3
	}
}

// glyphKey returns the atlas key of g with Size quantized by SnapGlyphSize,
// the subpixel phase of g.X in SubX (or 0 with SnapGlyphWholeX when phaser
// reports false for g.Key.Face; any SubX set by the scene producer is
// replaced), Tone set only for non-linear working spaces when bucketizer
// reports true for g.Key.Face (otherwise forced to 0), and the whole-pixel x
// that the mask offset is relative to.
func glyphKey(g *scene.Glyph, bucketizer scene.GlyphToneBucketizer, phaser scene.GlyphSubpixelPhaser, workingSpace webgpu.SurfaceColorSpace) (scene.GlyphKey, float32) {
	k := g.Key
	k.Size = scene.SnapGlyphSize(g.Key.Size)
	var x float32
	if phaser != nil && !phaser.GlyphSubpixelPhases(k.Face) {
		x = scene.SnapGlyphWholeX(g.X)
		k.SubX = 0
	} else {
		x, k.SubX = scene.SnapGlyphX(g.X)
	}
	if workingSpace != webgpu.SurfaceColorSpaceExtendedLinearSRGB && bucketizer != nil && bucketizer.GlyphToneBuckets(k.Face) {
		k.Tone = glyphTone(g.Color)
	} else {
		k.Tone = 0
	}
	return k, x
}

func isFinite32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// glyphLinearContrast returns the per-instance DirectWrite rational contrast
// factor k in [0, 1] for text blended into a linear-light target. linearCol is
// the straight (non-premultiplied) linear RGB foreground color and sizePx is
// the snapped physical glyph size in pixels.
func glyphLinearContrast(linearCol scene.Color, sizePx float32) float32 {
	if !isFinite32(linearCol.R) || !isFinite32(linearCol.G) || !isFinite32(linearCol.B) ||
		!(sizePx > 0) || math.IsInf(float64(sizePx), 0) {
		return 0
	}
	lum := max(0.0, 0.2126*float64(linearCol.R)+0.7152*float64(linearCol.G)+0.0722*float64(linearCol.B))
	wLum := min(max(1.0-lum/0.5, 0.0), 1.0)
	wSize := min(max((32.0-float64(sizePx))/16.0, 0.0), 1.0)
	return float32(wLum * wSize)
}

// buildCommands translates sc.Cmds into prepared ranges and instances. Each
// instance records the clip mask chain head active for its command. Commands in
// a layer go to its page pass, moved into the page; the layer is
// composited where it ends (see layer.go). It reports full when the glyph
// atlas ran out of space at its maximum size.
func (c *Context) buildCommands(sc *scene.Scene, raster scene.GlyphRasterizer, bucketizer scene.GlyphToneBucketizer, phaser scene.GlyphSubpixelPhaser, width, height int, workingSpace webgpu.SurfaceColorSpace) (full bool, err error) {
	c.quadData = c.quadData[:0]
	c.glyphData = c.glyphData[:0]
	c.shadowData = c.shadowData[:0]
	c.imageData = c.imageData[:0]
	clear(c.imageRefs)
	c.imageRefs = c.imageRefs[:0]
	c.maskData = c.maskData[:0]
	clear(c.maskRefs)
	c.maskRefs = c.maskRefs[:0]
	c.gradMaskData = c.gradMaskData[:0]
	clear(c.gradMaskRefs)
	c.gradMaskRefs = c.gradMaskRefs[:0]
	c.resetClips()
	c.ranges = c.ranges[:0]
	c.scissors = c.scissors[:0]
	c.layerData = c.layerData[:0]
	c.layerRefs = c.layerRefs[:0]
	c.targets = c.targets[:0]
	if !disableBatching {
		c.batch.resetRaw(1 + len(c.pages))
	}
	t := drawTarget{
		layer:       -1,
		physScissor: [4]uint32{0, 0, uint32(max(width, 0)), uint32(max(height, 0))},
		clip:        clipState{head: -1, scissor: clipBoxAll, lastIndex: -1},
	}
	hidden := 0 // open layers in one that is not drawn
	for _, cmd := range sc.Cmds {
		if hidden > 0 {
			switch cmd.Kind {
			case scene.CmdLayer:
				hidden++
			case scene.CmdLayerEnd:
				hidden--
			}
			continue
		}
		switch cmd.Kind {
		case scene.CmdLayer:
			if !c.enterLayer(&t, cmd.Start) {
				hidden = 1
			}
		case scene.CmdLayerEnd:
			c.leaveLayer(sc, &t, width, height)
		case scene.CmdClip:
			cl := sc.Clips[cmd.Start]
			var scissor clipBox
			if t.pass == 0 {
				sx, sy, sw, sh := scissorRect(cl.Rect, width, height)
				t.physScissor = [4]uint32{sx, sy, sw, sh}
				if disableBatching {
					c.ranges = append(c.ranges, cmdRange{kind: scene.CmdClip, start: uint32(cmd.Start), end: uint32(cmd.Start + 1)})
					scissor = scissorBox(scissorRect(cl.Rect, maxImageSize, maxImageSize))
				} else {
					scissor = scissorBox(sx, sy, sw, sh)
				}
			} else {
				scissor = c.pageScissor(&t, cl.Rect)
			}
			c.selectClip(sc, &t, cl.MaskIndex, scissor)
		case scene.CmdQuads:
			start := len(c.quadData)
			for i, q := range sc.Quads[cmd.Start:cmd.End] {
				if q.Bounds.Empty() {
					continue
				}
				edges, ok := sc.BorderWidths(cmd.Start + i)
				var hasBorder float32
				uniformBorder := true
				if ok {
					uniformBorder = edges[0] == edges[1] && edges[1] == edges[2] && edges[2] == edges[3]
					if edges[0] > 0 || edges[1] > 0 || edges[2] > 0 || edges[3] > 0 {
						hasBorder = 1
					}
				} else if q.BorderWidth > 0 {
					edges = [4]float32{q.BorderWidth, q.BorderWidth, q.BorderWidth, q.BorderWidth}
					hasBorder = 1
				}
				rect := [4]float32{q.Bounds.X + t.dx, q.Bounds.Y + t.dy, q.Bounds.W, q.Bounds.H}
				if !disableBatching && rectHasNaN(rect) {
					continue
				}
				x0, y0, x1, y1, barrier := rectBoundsAndBarrier(rect)
				// vs_quad grows the quad by a pixel for anti-aliasing.
				clipIndex, shown := c.clipForBatch(&t, rectBox(rect[0], rect[1], rect[2], rect[3], 1), 0, barrier, width, height)
				if !shown {
					continue
				}
				radii := scene.NormalizeRadii(q.Bounds, q.Radii)
				params := [4]float32{hasBorder, clipIndex, 0, 0}
				if uniformBorder && q.Bounds.W == q.Bounds.H && !rectHasNaN(rect) &&
					!math.IsInf(float64(rect[0]), 0) && !math.IsInf(float64(rect[1]), 0) &&
					!math.IsInf(float64(rect[2]), 0) && !math.IsNaN(float64(edges[0])) && !math.IsInf(float64(edges[0]), 0) {
					if r := q.Bounds.W * 0.5; r > 0 && radii == [4]float32{r, r, r, r} {
						params[0] = 2 + hasBorder
						params[2] = float32(float64(q.Bounds.X) + float64(t.dx) + float64(q.Bounds.W)*0.5)
						params[3] = float32(float64(q.Bounds.Y) + float64(t.dy) + float64(q.Bounds.H)*0.5)
					}
				}
				fill := colorForWorkingSpace(q.Fill, workingSpace)
				border := colorForWorkingSpace(q.BorderColor, workingSpace)
				idx := uint32(len(c.quadData))
				c.quadData = append(c.quadData, quadInstance{
					rect:   rect,
					fill:   [4]float32{fill.R, fill.G, fill.B, fill.A},
					border: [4]float32{border.R, border.G, border.B, border.A},
					radii:  radii,
					params: params,
					edges:  edges,
				})
				if !disableBatching {
					// vs_quad expands vertices by 1px for anti-aliasing, but fs_quad
					// only covers pixels within 0.5px of the rectangle edge; pixel center
					// k+0.5 inside [x-0.5-slack, x+w+0.5+slack] matches [floor(x-slack), ceil(x+w+slack)).
					c.batch.addItem(t.pass, batchQuad, 0, t.physScissor, 0, idx, idx+1, [4]float64{x0, y0, x1, y1}, 0, barrier)
				}
			}
			if disableBatching {
				c.ranges = append(c.ranges, cmdRange{kind: scene.CmdQuads, pass: t.pass, start: uint32(start), end: uint32(len(c.quadData))})
			}
		case scene.CmdShadows:
			start := len(c.shadowData)
			for _, sh := range sc.Shadows[cmd.Start:cmd.End] {
				r := sh.Bounds.Inset(-sh.Spread)
				if r.Empty() {
					continue
				}
				baseR := scene.NormalizeRadii(sh.Bounds, sh.Radii)
				var sr [4]float32
				for i, v := range baseR {
					sr[i] = spreadRadius(v, sh.Spread)
				}
				sr = scene.NormalizeRadii(r, sr)
				sigma := max(sh.Blur*0.5, minShadowSigma)
				rect := [4]float32{r.X + t.dx, r.Y + t.dy, r.W, r.H}
				var x0, y0, x1, y1 float64
				var barrier bool
				if !disableBatching {
					if rectHasNaN(rect) || math.IsNaN(float64(sigma)) {
						continue
					}
					margin := 3*float64(sigma) + 1
					x0, y0 = float64(rect[0])-margin, float64(rect[1])-margin
					x1, y1 = float64(rect[0])+float64(rect[2])+margin, float64(rect[1])+float64(rect[3])+margin
					barrier = math.IsInf(margin, 0) || margin > maxSafeBatchCoord || !boxCoordsSafe(x0, y0, x1, y1)
				}
				// vs_shadow grows the quad by three sigmas and a pixel.
				clipIndex, shown := c.clipForBatch(&t, rectBox(rect[0], rect[1], rect[2], rect[3], 3*sigma+1), 0, barrier, width, height)
				if !shown {
					continue
				}
				shCol := colorForWorkingSpace(sh.Color, workingSpace)
				idx := uint32(len(c.shadowData))
				c.shadowData = append(c.shadowData, shadowInstance{
					rect:   rect,
					color:  [4]float32{shCol.R, shCol.G, shCol.B, shCol.A},
					radii:  sr,
					params: [4]float32{sigma, clipIndex, 0, 0},
				})
				if !disableBatching {
					c.batch.addItem(t.pass, batchShadow, 0, t.physScissor, 0, idx, idx+1, [4]float64{x0, y0, x1, y1}, 0, barrier)
				}
			}
			if disableBatching {
				c.ranges = append(c.ranges, cmdRange{kind: scene.CmdShadows, pass: t.pass, start: uint32(start), end: uint32(len(c.shadowData))})
			}
		case scene.CmdImages:
			for i := cmd.Start; i < cmd.End; i++ {
				img := &sc.Images[i]
				if img.Filter > scene.FilterNearest {
					return false, sceneContentErr(fmt.Errorf("gpu: scene image %d: invalid filter %d", i, img.Filter))
				}
				if img.Extent().Empty() || !(img.Opacity > 0) {
					continue
				}
				if err := c.buildImageCmd(&t, img, width, height, workingSpace); err != nil {
					return false, err
				}
			}
		case scene.CmdMasks:
			start := len(c.maskData)
			for i := cmd.Start; i < cmd.End; i++ {
				m := &sc.Masks[i]
				if !(m.Color.A > 0) {
					continue
				}
				e, err := c.mask(m)
				if err != nil {
					return false, err
				}
				if e == nil {
					continue
				}
				// Whole pixels, so mask texels map 1:1 like glyphs.
				x, y := math.Floor(float64(m.X)+0.5), math.Floor(float64(m.Y)+0.5)
				sx, sy := maskSlotOrigin(e.slot)
				rect := [4]float32{float32(x) + t.dx, float32(y) + t.dy, float32(e.w), float32(e.h)}
				if !disableBatching && rectHasNaN(rect) {
					continue
				}
				x0, y0, x1, y1, barrier := rectBoundsAndBarrier(rect)
				clipIndex, shown := c.clipForBatch(&t, rectBox(rect[0], rect[1], rect[2], rect[3], 0), 0, barrier, width, height)
				if !shown {
					continue
				}
				mCol := colorForWorkingSpace(m.Color, workingSpace)
				idx := uint32(len(c.maskData))
				c.maskData = append(c.maskData, glyphInstance{
					rect:  rect,
					uv:    [4]float32{float32(sx), float32(sy), clipIndex, 0},
					color: [4]float32{mCol.R, mCol.G, mCol.B, mCol.A},
				})
				c.maskRefs = append(c.maskRefs, e.page)
				if !disableBatching {
					c.batch.addItem(t.pass, batchMask, 0, t.physScissor, uint64(e.page.texture), idx, idx+1, [4]float64{x0, y0, x1, y1}, 0, barrier)
				}
			}
			if disableBatching {
				c.ranges = append(c.ranges, cmdRange{kind: scene.CmdMasks, pass: t.pass, start: uint32(start), end: uint32(len(c.maskData))})
			}
		case scene.CmdGradMasks:
			if err := c.buildGradMaskCmd(sc, &t, cmd, width, height, workingSpace); err != nil {
				return false, err
			}
		case scene.CmdGlyphs:
			if cmd.End > cmd.Start && raster == nil {
				return false, sceneContentErr(errors.New("gpu: scene has glyphs but no GlyphRasterizer"))
			}
			start := len(c.glyphData)
			var segBox [4]float64
			hasSeg := false
			segBarrier := false
			for i := cmd.Start; i < cmd.End; i++ {
				g := &sc.Glyphs[i]
				k, x := glyphKey(g, bucketizer, phaser, workingSpace)
				e, err := c.glyph(k, raster)
				if errors.Is(err, errAtlasFull) {
					return true, nil
				}
				if err != nil {
					return false, err
				}
				if !e.ink {
					continue
				}
				// The horizontal phase is part of the mask and the baseline is
				// snapped, so the quad sits on whole pixels and atlas texels
				// map 1:1.
				x += float32(e.offsetX)
				y := float32(math.Floor(float64(g.Y)+0.5)) + float32(e.offsetY)
				rect := [4]float32{x + t.dx, y + t.dy, float32(e.w), float32(e.h)}
				if !disableBatching && rectHasNaN(rect) {
					continue
				}
				x0, y0, x1, y1, gBarrier := rectBoundsAndBarrier(rect)
				if !disableBatching && !disableClipSkip && !gBarrier {
					tw, th := c.targetSize(&t, width, height)
					if _, _, ok := clampBoxToPixels([4]float64{x0, y0, x1, y1}, 0, t.physScissor, tw, th); !ok {
						continue
					}
				}
				clipIndex, shown := c.clipForBatch(&t, rectBox(rect[0], rect[1], rect[2], rect[3], 0), 0, gBarrier, width, height)
				if !shown {
					continue
				}
				// In encoded working spaces glyphKey consumed the original sRGB
				// g.Color for luminance tone bucketing; in ExtendedLinearSRGB
				// tone bucketing is disabled and fs_glyph applies per-instance
				// contrast via uv[3].
				gCol := colorForWorkingSpace(g.Color, workingSpace)
				var contrast float32
				if workingSpace == webgpu.SurfaceColorSpaceExtendedLinearSRGB {
					contrast = glyphLinearContrast(gCol, k.Size)
				}
				c.glyphData = append(c.glyphData, glyphInstance{
					rect:  rect,
					uv:    [4]float32{float32(e.x), float32(e.y), clipIndex, contrast},
					color: [4]float32{gCol.R, gCol.G, gCol.B, gCol.A},
				})
				if !disableBatching {
					if gBarrier {
						segBarrier = true
					}
					if !hasSeg {
						segBox = [4]float64{x0, y0, x1, y1}
						hasSeg = true
					} else {
						segBox[0] = min(segBox[0], x0)
						segBox[1] = min(segBox[1], y0)
						segBox[2] = max(segBox[2], x1)
						segBox[3] = max(segBox[3], y1)
					}
				}
			}
			if disableBatching {
				c.ranges = append(c.ranges, cmdRange{kind: scene.CmdGlyphs, pass: t.pass, start: uint32(start), end: uint32(len(c.glyphData))})
			} else if len(c.glyphData) > start {
				c.batch.addItem(t.pass, batchGlyph, 0, t.physScissor, 0, uint32(start), uint32(len(c.glyphData)), segBox, 0, segBarrier)
			}
		}
	}
	return false, nil
}

func gradMaskFinite(m *scene.GradMask) bool {
	return !math.IsNaN(float64(m.T0)) && !math.IsInf(float64(m.T0), 0) &&
		!math.IsNaN(float64(m.GX)) && !math.IsInf(float64(m.GX), 0) &&
		!math.IsNaN(float64(m.GY)) && !math.IsInf(float64(m.GY), 0) &&
		!math.IsNaN(float64(m.Opacity)) && !math.IsInf(float64(m.Opacity), 0) &&
		!math.IsNaN(float64(m.C0.R)) && !math.IsInf(float64(m.C0.R), 0) &&
		!math.IsNaN(float64(m.C0.G)) && !math.IsInf(float64(m.C0.G), 0) &&
		!math.IsNaN(float64(m.C0.B)) && !math.IsInf(float64(m.C0.B), 0) &&
		!math.IsNaN(float64(m.C0.A)) && !math.IsInf(float64(m.C0.A), 0) &&
		!math.IsNaN(float64(m.C1.R)) && !math.IsInf(float64(m.C1.R), 0) &&
		!math.IsNaN(float64(m.C1.G)) && !math.IsInf(float64(m.C1.G), 0) &&
		!math.IsNaN(float64(m.C1.B)) && !math.IsInf(float64(m.C1.B), 0) &&
		!math.IsNaN(float64(m.C1.A)) && !math.IsInf(float64(m.C1.A), 0)
}

func (c *Context) buildGradMaskCmd(sc *scene.Scene, t *drawTarget, cmd scene.Cmd, width, height int, workingSpace webgpu.SurfaceColorSpace) error {
	start := len(c.gradMaskData)
	for i := cmd.Start; i < cmd.End; i++ {
		m := &sc.GradMasks[i]
		if !(m.Opacity > 0) || !(m.C0.A > 0 || m.C1.A > 0) || !gradMaskFinite(m) {
			continue
		}
		e, err := c.resolveMask(m.Key, m.Src)
		if err != nil {
			return err
		}
		if e == nil {
			continue
		}
		// Whole pixels, so mask texels map 1:1 like solid masks and glyphs.
		x, y := math.Floor(float64(m.X)+0.5), math.Floor(float64(m.Y)+0.5)
		sx, sy := maskSlotOrigin(e.slot)
		rect := [4]float32{float32(x) + t.dx, float32(y) + t.dy, float32(e.w), float32(e.h)}
		if !disableBatching && rectHasNaN(rect) {
			continue
		}
		x0, y0, x1, y1, barrier := rectBoundsAndBarrier(rect)
		clipIndex, shown := c.clipForBatch(t, rectBox(rect[0], rect[1], rect[2], rect[3], 0), 0, barrier, width, height)
		if !shown {
			continue
		}
		c0 := premulColorForWorkingSpace(m.C0, workingSpace)
		c1 := premulColorForWorkingSpace(m.C1, workingSpace)
		idx := uint32(len(c.gradMaskData))
		c.gradMaskData = append(c.gradMaskData, gradMaskInstance{
			rect: rect,
			uv:   [4]float32{float32(sx), float32(sy), clipIndex, 0},
			grad: [4]float32{m.T0, m.GX, m.GY, min(m.Opacity, 1)},
			c0:   [4]float32{c0.R, c0.G, c0.B, c0.A},
			c1:   [4]float32{c1.R, c1.G, c1.B, c1.A},
		})
		c.gradMaskRefs = append(c.gradMaskRefs, e.page)
		if !disableBatching {
			c.batch.addItem(t.pass, batchGradMask, 0, t.physScissor, uint64(e.page.texture), idx, idx+1, [4]float64{x0, y0, x1, y1}, 0, barrier)
		}
	}
	if disableBatching {
		c.ranges = append(c.ranges, cmdRange{kind: scene.CmdGradMasks, pass: t.pass, start: uint32(start), end: uint32(len(c.gradMaskData))})
	}
	return nil
}

func encodeImageInstance(img *scene.Image, dx, dy float32, e *imageEntry, disableBatching bool, workingSpace webgpu.SurfaceColorSpace, targetW, targetH int) (inst imageInstance, batchBox, clipBoxMask clipBox, extraSlack float64, barrier, ok bool) {
	texW, texH := float64(e.extent.Width), float64(e.extent.Height)
	sx0, sy0, sx1, sy1 := 0.0, 0.0, texW, texH
	if img.SrcRect != (scene.Rect{}) {
		rx, ry, rw, rh := float64(img.SrcRect.X), float64(img.SrcRect.Y), float64(img.SrcRect.W), float64(img.SrcRect.H)
		if math.IsNaN(rx) || math.IsNaN(ry) || math.IsNaN(rw) || math.IsNaN(rh) ||
			math.IsInf(rx, 0) || math.IsInf(ry, 0) || math.IsInf(rw, 0) || math.IsInf(rh, 0) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		sx0, sy0 = max(0.0, rx), max(0.0, ry)
		sx1, sy1 = min(texW, rx+rw), min(texH, ry+rh)
		if !(sx1 > sx0 && sy1 > sy0) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
	}
	nearest := img.Filter == scene.FilterNearest
	colorXform := resolveImageColorXform(img.ColorSpace, workingSpace)
	cMinU, cMaxU := clampAxisUV(sx0, sx1, texW, nearest)
	cMinV, cMaxV := clampAxisUV(sy0, sy1, texH, nearest)
	srcUV := [4]float32{float32(sx0 / texW), float32(sy0 / texH), float32(sx1 / texW), float32(sy1 / texH)}
	clampUV := [4]float32{cMinU, cMinV, cMaxU, cMaxV}

	b := img.Bounds
	rect := [4]float32{b.X + dx, b.Y + dy, b.W, b.H}

	if !img.HasAffine {
		if !scene.ImageRectSafe(scene.Rect{X: rect[0], Y: rect[1], W: rect[2], H: rect[3]}) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		if !disableBatching && rectHasNaN(rect) {
			return inst, batchBox, clipBoxMask, 0, false, false
		}
		x0, y0, x1, y1, rBarrier := rectBoundsAndBarrier(rect)
		inst = imageInstance{
			rectOrBox: rect,
			edge0:     scene.NormalizeRadii(b, img.Radii),
			params:    [4]float32{min(img.Opacity, 1), -1, encodeImageFlags(0, nearest, false, colorXform), 0},
			uvAnchor:  srcUV,
			clampUV:   clampUV,
		}
		// Same 0.5px SDF boundary as quads: pass exact rect bounds before slack.
		return inst, clipBox{x0, y0, x1, y1}, rectBox(rect[0], rect[1], rect[2], rect[3], 1), 0, rBarrier, true
	}

	aff, valid := newAffineWholeGeom(rect, img.Affine, targetW, targetH)
	if !valid {
		return inst, batchBox, clipBoxMask, 0, false, false
	}
	localBounds := [4]float32{0, 0, rect[2], rect[3]}
	inst, box, extraSlack, aBarrier, valid := aff.encodeTile(localBounds, 0, srcUV, clampUV, img.Opacity, nearest, colorXform)
	if !valid {
		return inst, batchBox, clipBoxMask, 0, false, false
	}
	return inst, box, box, extraSlack, aBarrier, true
}

func clampAxisUV(s0, s1, dim float64, nearest bool) (float32, float32) {
	if !nearest {
		if s1-s0 <= 1 {
			mid := float32((s0 + s1) * 0.5 / dim)
			return mid, mid
		}
		minU := (s0 + 0.5) / dim
		maxU := (s1 - 0.5) / dim
		if maxU < minU {
			mid := float32((minU + maxU) * 0.5)
			return mid, mid
		}
		return float32(minU), float32(maxU)
	}
	floorS0 := math.Floor(s0)
	fMin := float32(s0 / dim)
	dimF := float32(dim)
	for range 4 {
		if float64(fMin*dimF) >= floorS0 || fMin >= 1 {
			break
		}
		fMin = math.Nextafter32(fMin, 1)
	}
	ceilLimit := math.Floor(s1) + 1
	limitPx := s1
	if s1 > s0 && s1 == math.Trunc(s1) {
		ceilLimit = s1
		limitPx = max(s0, s1-min(1e-3, (s1-s0)*0.25))
	}
	fMax := float32(limitPx / dim)
	if s1 > s0 {
		for range 4 {
			if float64(fMax*dimF) < ceilLimit || fMax <= fMin {
				break
			}
			next := math.Nextafter32(fMax, 0)
			if next < fMin {
				fMax = fMin
				break
			}
			fMax = next
		}
	}
	if fMax < fMin {
		fMax = fMin
	}
	return fMin, fMax
}

// spreadRadius is the corner radius of a shadow shape grown by spread, as in
// CSS: radii grow with the spread, except that corners sharper than the
// spread grow less (square corners stay square); negative spread shrinks them.
func spreadRadius(r, spread float32) float32 {
	if spread <= 0 || r >= spread {
		return max(r+spread, 0)
	}
	q := r/spread - 1
	return r + spread*(1+q*q*q)
}

// bytesOf borrows the bytes of the renderer's numeric staging slices.
func bytesOf[T any](values []T) []byte {
	var element T
	return unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(values))), uintptr(len(values))*unsafe.Sizeof(element))
}

// encode records the render passes drawing the prepared scene into view, a
// width×height texture of the given format, using sc's clips and the
// working-space-converted mainClear saved by prepare: one pass per layer page
// (cleared transparent), deepest first, then the main pass.
func (c *Context) encode(enc webgpu.CommandEncoder, view webgpu.TextureView, format webgpu.TextureFormat, width, height int, sc *scene.Scene) error {
	p, err := c.pipelines(format)
	if err != nil {
		return err
	}
	main := c.activeSlot().mainGroup
	if main == 0 {
		return c.faultOr("gpu: viewport bind group not prepared")
	}

	for i := len(c.pages) - 1; i >= 0; i-- {
		pg := &c.pages[i]
		// Pass the real pooled attachment dimensions so initial curScissor
		// matches the WebGPU render pass default scissor [0,0,texW,texH].
		if err := c.renderPass(enc, pg.tex.view, scene.Color{}, uint16(i)+1, c.pageGroups[i], p, pg.tex.width, pg.tex.height, sc); err != nil {
			return err
		}
		c.stats.LayerPasses++
	}
	return c.renderPass(enc, view, c.mainClear, 0, main, p, width, height, sc)
}

// writeViewport writes the shared 16-byte uniform from persistent storage.
func (c *Context) writeViewport(width, height int) {
	s := c.activeSlot()
	c.viewportData[0], c.viewportData[1] = float32(width), float32(height)
	c.draw.WriteBuffer(s.viewport, 0, bytesOf(c.viewportData[:]))
}

// resolveBatchGroups resolves the shared @group(1) material bind group of
// each drawBatch in c.batch.drawBatches.
func (c *Context) resolveBatchGroups() error {
	b := &c.batch
	b.batchGroups = slices.Grow(b.batchGroups[:0], len(b.drawBatches))[:len(b.drawBatches)]
	for i := range b.drawBatches {
		db := &b.drawBatches[i]
		var g webgpu.BindGroup
		var err error
		switch db.kind {
		case batchImage:
			ref := c.imageRefs[db.refIndex]
			g, err = c.imageBindGroup(ref.entry, ref.filter)
		case batchMask:
			g, err = c.maskBindGroup(c.maskRefs[db.refIndex])
		case batchGradMask:
			g, err = c.maskBindGroup(c.gradMaskRefs[db.refIndex])
		case batchLayer:
			g, err = c.compositeGroup(c.pages[c.layerRefs[db.refIndex]].tex)
		default:
			continue
		}
		if err != nil {
			return err
		}
		b.batchGroups[i] = g
	}
	return nil
}

// instanceGroups resolves the shared @group(1) material bind groups of image,
// mask and composite instances, which are shared across passes and target formats.
func (c *Context) instanceGroups() error {
	c.imageGroups = slices.Grow(c.imageGroups[:0], len(c.imageRefs))[:len(c.imageRefs)]
	c.maskGroups = slices.Grow(c.maskGroups[:0], len(c.maskRefs))[:len(c.maskRefs)]
	c.gradMaskGroups = slices.Grow(c.gradMaskGroups[:0], len(c.gradMaskRefs))[:len(c.gradMaskRefs)]
	c.layerGroups = slices.Grow(c.layerGroups[:0], len(c.layerRefs))[:len(c.layerRefs)]
	for _, r := range c.ranges {
		switch r.kind {
		case scene.CmdImages, scene.CmdMasks, scene.CmdGradMasks, cmdComposite:
		default:
			continue
		}
		for i := r.start; i < r.end; i++ {
			var g webgpu.BindGroup
			var err error
			switch r.kind {
			case scene.CmdImages:
				ref := c.imageRefs[i]
				g, err = c.imageBindGroup(ref.entry, ref.filter)
			case scene.CmdMasks:
				g, err = c.maskBindGroup(c.maskRefs[i])
			case scene.CmdGradMasks:
				g, err = c.maskBindGroup(c.gradMaskRefs[i])
			default:
				g, err = c.compositeGroup(c.pages[c.layerRefs[i]].tex)
			}
			if err != nil {
				return err
			}
			switch r.kind {
			case scene.CmdImages:
				c.imageGroups[i] = g
			case scene.CmdMasks:
				c.maskGroups[i] = g
			case scene.CmdGradMasks:
				c.gradMaskGroups[i] = g
			default:
				c.layerGroups[i] = g
			}
		}
	}
	return nil
}

// renderPass records the render pass that draws the ranges of pass into
// view, a width×height texture attachment cleared to clear.
func (c *Context) renderPass(enc webgpu.CommandEncoder, view webgpu.TextureView, clear scene.Color, pass uint16, group0 webgpu.BindGroup, p *pipelineSet, width, height int, sc *scene.Scene) error {
	// Targets hold premultiplied color; see the package documentation.
	rp := c.draw.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{
		View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore,
		ClearValue: webgpu.Color{Red: float64(clear.R * clear.A), Green: float64(clear.G * clear.A), Blue: float64(clear.B * clear.A), Alpha: float64(clear.A)},
	}})
	if rp == 0 {
		return c.faultOr("gpu: begin render pass failed")
	}
	if c.batch.active {
		c.renderPassBatches(rp, pass, group0, p, width, height)
		c.draw.EndRenderPass(rp)
		return nil
	}
	slot := c.activeSlot()
	const (
		layoutGroup0 uint8 = iota
		layoutGroup01Tex
		layoutGroup01TexSampler
	)
	var (
		curPipeline webgpu.RenderPipeline
		curGroup1   webgpu.BindGroup
		curVBuf     webgpu.Buffer
		curLayout1  uint8
		group0Bound bool
		curScissor  = [4]uint32{0, 0, uint32(width), uint32(height)}
		clipped     bool // current scissor has no area
	)
	for _, r := range c.ranges {
		if r.pass != pass {
			continue
		}
		switch r.kind {
		case scene.CmdClip:
			x, y, w, h := scissorRect(sc.Clips[r.start].Rect, width, height)
			clipped = w == 0 || h == 0
			if !clipped {
				next := [4]uint32{x, y, w, h}
				if next != curScissor {
					c.draw.SetScissorRect(rp, x, y, w, h)
					curScissor = next
				}
			}
			continue
		case cmdScissor:
			s := c.scissors[r.start]
			clipped = s[2] == 0 || s[3] == 0
			if !clipped && s != curScissor {
				c.draw.SetScissorRect(rp, s[0], s[1], s[2], s[3])
				curScissor = s
			}
			continue
		}
		if r.end <= r.start || clipped {
			continue
		}
		if !group0Bound {
			c.draw.SetBindGroup(rp, 0, group0)
			group0Bound = true
		}
		var (
			targetPipeline webgpu.RenderPipeline
			targetVBuf     webgpu.Buffer
			targetLayout1  uint8
		)
		switch r.kind {
		case scene.CmdQuads:
			targetPipeline, targetVBuf, targetLayout1 = p.quad, slot.quads.buffer, layoutGroup0
		case scene.CmdGlyphs:
			targetPipeline, targetVBuf, targetLayout1 = p.glyph, slot.glyphs.buffer, layoutGroup01Tex
		case scene.CmdShadows:
			targetPipeline, targetVBuf, targetLayout1 = p.shadow, slot.shadows.buffer, layoutGroup0
		case scene.CmdImages:
			targetPipeline, targetVBuf, targetLayout1 = p.image, slot.images.buffer, layoutGroup01TexSampler
		case scene.CmdMasks:
			targetPipeline, targetVBuf, targetLayout1 = p.glyph, slot.masks.buffer, layoutGroup01Tex
		case scene.CmdGradMasks:
			targetPipeline, targetVBuf, targetLayout1 = p.gradMask, slot.gradMasks.buffer, layoutGroup01Tex
		case cmdComposite:
			targetPipeline, targetVBuf, targetLayout1 = p.layer, slot.layers.buffer, layoutGroup01TexSampler
		}
		if targetPipeline != curPipeline {
			c.draw.SetPipeline(rp, targetPipeline)
			curPipeline = targetPipeline
			if targetLayout1 != curLayout1 {
				curGroup1 = 0
				curLayout1 = targetLayout1
			}
		}
		if targetVBuf != curVBuf {
			c.draw.SetVertexBuffer(rp, 0, targetVBuf, 0, webgpu.WholeSize)
			curVBuf = targetVBuf
		}
		var groups []webgpu.BindGroup
		switch r.kind {
		case scene.CmdGlyphs:
			if c.glyphTex != curGroup1 {
				c.draw.SetBindGroup(rp, 1, c.glyphTex)
				curGroup1 = c.glyphTex
			}
			c.draw.Draw(rp, 6, r.end-r.start, 0, r.start)
			c.stats.Draws++
			continue
		case scene.CmdImages:
			groups = c.imageGroups
		case scene.CmdMasks:
			groups = c.maskGroups
		case scene.CmdGradMasks:
			groups = c.gradMaskGroups
		case cmdComposite:
			groups = c.layerGroups
			c.stats.Layers += uint64(r.end - r.start)
		default:
			c.draw.Draw(rp, 6, r.end-r.start, 0, r.start)
			c.stats.Draws++
			continue
		}
		// One draw per run of consecutive instances sharing a texture.
		for i := r.start; i < r.end; {
			g := groups[i]
			j := i + 1
			for j < r.end && groups[j] == g {
				j++
			}
			if g != curGroup1 {
				c.draw.SetBindGroup(rp, 1, g)
				curGroup1 = g
			}
			c.draw.Draw(rp, 6, j-i, 0, i)
			c.stats.Draws++
			i = j
		}
	}
	c.draw.EndRenderPass(rp)
	return nil
}

func (c *Context) renderPassBatches(rp webgpu.RenderPassEncoder, pass uint16, group0 webgpu.BindGroup, p *pipelineSet, width, height int) {
	b := &c.batch
	if int(pass) >= len(b.passBatches) {
		return
	}
	pr := b.passBatches[pass]
	if pr[1] <= pr[0] {
		return
	}
	slot := c.activeSlot()
	const (
		layoutGroup0 uint8 = iota
		layoutGroup01Tex
		layoutGroup01TexSampler
	)
	var (
		curPipeline webgpu.RenderPipeline
		curGroup1   webgpu.BindGroup
		curVBuf     webgpu.Buffer
		curLayout1  uint8
		group0Bound bool
		curScissor  = [4]uint32{0, 0, uint32(width), uint32(height)}
	)
	for batchIdx := pr[0]; batchIdx < pr[1]; batchIdx++ {
		db := &b.drawBatches[batchIdx]
		if db.end <= db.start || db.scissor[2] == 0 || db.scissor[3] == 0 {
			continue
		}
		if db.scissor != curScissor {
			c.draw.SetScissorRect(rp, db.scissor[0], db.scissor[1], db.scissor[2], db.scissor[3])
			curScissor = db.scissor
		}
		if !group0Bound {
			c.draw.SetBindGroup(rp, 0, group0)
			group0Bound = true
		}
		var (
			targetPipeline webgpu.RenderPipeline
			targetVBuf     webgpu.Buffer
			targetLayout1  uint8
			targetGroup1   webgpu.BindGroup
			hasGroup1      bool
		)
		switch db.kind {
		case batchQuad:
			targetPipeline, targetVBuf, targetLayout1 = p.quad, slot.quads.buffer, layoutGroup0
		case batchShadow:
			targetPipeline, targetVBuf, targetLayout1 = p.shadow, slot.shadows.buffer, layoutGroup0
		case batchGlyph:
			targetPipeline, targetVBuf, targetLayout1, targetGroup1, hasGroup1 = p.glyph, slot.glyphs.buffer, layoutGroup01Tex, c.glyphTex, true
		case batchMask:
			targetPipeline, targetVBuf, targetLayout1, targetGroup1, hasGroup1 = p.glyph, slot.masks.buffer, layoutGroup01Tex, b.batchGroups[batchIdx], true
		case batchGradMask:
			targetPipeline, targetVBuf, targetLayout1, targetGroup1, hasGroup1 = p.gradMask, slot.gradMasks.buffer, layoutGroup01Tex, b.batchGroups[batchIdx], true
		case batchImage:
			targetPipeline, targetVBuf, targetLayout1, targetGroup1, hasGroup1 = p.image, slot.images.buffer, layoutGroup01TexSampler, b.batchGroups[batchIdx], true
		case batchLayer:
			targetPipeline, targetVBuf, targetLayout1, targetGroup1, hasGroup1 = p.layer, slot.layers.buffer, layoutGroup01TexSampler, b.batchGroups[batchIdx], true
		}
		if targetPipeline != curPipeline {
			c.draw.SetPipeline(rp, targetPipeline)
			curPipeline = targetPipeline
			if targetLayout1 != curLayout1 {
				curGroup1 = 0
				curLayout1 = targetLayout1
			}
		}
		if targetVBuf != curVBuf {
			c.draw.SetVertexBuffer(rp, 0, targetVBuf, 0, webgpu.WholeSize)
			curVBuf = targetVBuf
		}
		if hasGroup1 && targetGroup1 != curGroup1 {
			c.draw.SetBindGroup(rp, 1, targetGroup1)
			curGroup1 = targetGroup1
		}
		c.draw.Draw(rp, 6, db.end-db.start, 0, db.start)
		c.stats.Draws++
		if db.kind == batchLayer {
			c.stats.Layers += uint64(db.end - db.start)
		}
	}
}

// scissorRect converts a clip to a scissor that includes exactly the pixels
// whose centers lie inside r, clamped to the target.
func scissorRect(r scene.Rect, width, height int) (x, y, w, h uint32) {
	bound := func(v float32, limit int) uint32 {
		f := math.Ceil(float64(v) - 0.5)
		switch {
		case math.IsNaN(f) || f <= 0:
			return 0
		case f >= float64(limit):
			return uint32(limit)
		}
		return uint32(f)
	}
	x0, y0 := bound(r.X, width), bound(r.Y, height)
	x1, y1 := bound(r.X+r.W, width), bound(r.Y+r.H, height)
	if x1 < x0 || y1 < y0 {
		return x0, y0, 0, 0
	}
	return x0, y0, x1 - x0, y1 - y0
}

// submit finishes enc and submits it.
func (c *Context) submit(enc webgpu.CommandEncoder) error {
	cmd := c.draw.Finish(enc)
	if cmd == 0 {
		return c.faultOr("gpu: command encoding failed")
	}
	if err := c.submitCommands(cmd); err != nil {
		return err
	}
	c.advanceUploadSlot()
	c.stats.Frames++
	return nil
}

// submitCommands submits and releases cmd. Once a device error has been
// recorded it releases cmd without submitting: wgpu-native aborts the
// process when a command buffer whose encoding failed validation, or one for
// a lost device, is submitted. Encoding errors are reported (through the
// uncaptured error callback) by wgpuCommandEncoderFinish, before this check.
func (c *Context) submitCommands(cmd webgpu.CommandBuffer) error {
	defer c.draw.ReleaseCommandBuffer(cmd)
	if err := c.fault(); err != nil {
		return err
	}
	c.queueSubmit(cmd)
	return nil
}

// queueSubmit also covers atlas copies, readbacks and empty write flushes.
// Surface presentation already watches Finish and Submit as one call.
func (c *Context) queueSubmit(cmd webgpu.CommandBuffer) {
	if w := c.watch; w != nil && CallStage(w.stage.Load()) == CallIdle {
		w.Enter(CallSubmit)
		defer w.Leave()
	}
	c.draw.Submit(cmd)
}

// flushWrites submits no commands, which makes wgpu run the buffer and
// texture writes of a frame that was prepared but not presented and free
// their staging memory once done. wgpu holds every queue write until the next
// submission, so a window retrying frames while it stays occluded would
// otherwise grow without bound (D313). Like submitCommands, it does not
// submit after a device error.
func (c *Context) flushWrites() {
	if c.fault() != nil || c.AbandonedExhausted() {
		return
	}
	c.queueSubmit(0)
	c.stats.WriteFlushes++
}
