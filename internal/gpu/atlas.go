package gpu

import (
	"cmp"
	"errors"
	"image"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	atlasInitialSize = 1024
	atlasMaxSize     = 4096 // within the WebGPU default maxTextureDimension2D (8192)
	atlasPadding     = 1    // empty texels between glyphs
	maxEmptyGlyphs   = 1024 // no texture space is charged for these entries
)

// shelfPacker allocates rectangles in rows ("shelves") of a square-ish
// area. Growing the area keeps existing allocations in place.
type shelfPacker struct {
	width, height int
	shelves       []shelf
	nextY         int // top of the unused area below the last shelf
}

type shelf struct {
	y, height, x int // x is the first free column
}

func newShelfPacker(width, height int) shelfPacker {
	return shelfPacker{width: width, height: height}
}

// alloc reserves a w×h rectangle and returns its top-left corner. It uses the
// tightest shelf that is tall enough and has room, but opens a new shelf
// instead when that shelf would be mostly wasted and space remains below.
func (p *shelfPacker) alloc(w, h int) (x, y int, ok bool) {
	if w <= 0 || h <= 0 || w > p.width || h > p.height {
		return 0, 0, false
	}
	best := -1
	for i := range p.shelves {
		s := &p.shelves[i]
		if s.height < h || s.x+w > p.width {
			continue
		}
		if best < 0 || s.height < p.shelves[best].height {
			best = i
		}
	}
	roomBelow := p.nextY+h <= p.height
	wasteful := best >= 0 && p.shelves[best].height > h*2 && p.shelves[best].height-h > 8
	if best < 0 || (wasteful && roomBelow) {
		if !roomBelow {
			return 0, 0, false
		}
		p.shelves = append(p.shelves, shelf{y: p.nextY, height: h})
		p.nextY += h
		best = len(p.shelves) - 1
	}
	s := &p.shelves[best]
	x, y = s.x, s.y
	s.x += w
	return x, y, true
}

// grow enlarges the packing area; existing allocations stay valid.
func (p *shelfPacker) grow(width, height int) {
	p.width, p.height = width, height
}

func (p *shelfPacker) reset() {
	p.shelves = p.shelves[:0]
	p.nextY = 0
}

// atlasEntry locates one rasterized glyph. ink is false for glyphs that
// produce no pixels (spaces); they are cached to avoid rasterizing again.
type atlasEntry struct {
	x, y, w, h       int32
	offsetX, offsetY int32
	used             uint64 // imageCache.frame of the last scene that drew it
	ink              bool
}

// glyphAtlas is the persistent R8Unorm coverage atlas shared by every target
// of a Context. Only newly rasterized glyphs are uploaded.
type glyphAtlas struct {
	initial, max int // edge lengths; tests shrink them
	size         int // current edge length; 0 before the texture exists
	texture      webgpu.Texture
	view         webgpu.TextureView
	gen          uint64 // bumped whenever texture/view are replaced
	packer       shelfPacker
	entries      map[scene.GlyphKey]atlasEntry
	emptyKeys    []scene.GlyphKey
	nextEmpty    int
	scratch      []byte
}

// Negative entries can grow even when there is no texture. Evict them in
// insertion order independently of the texture's LRU and packing budget.
func (a *glyphAtlas) cacheEmpty(key scene.GlyphKey, frame uint64) {
	if key.Size != key.Size {
		return // A NaN key could never be looked up or deleted.
	}
	if len(a.emptyKeys) < maxEmptyGlyphs {
		a.emptyKeys = append(a.emptyKeys, key)
	} else {
		delete(a.entries, a.emptyKeys[a.nextEmpty])
		a.emptyKeys[a.nextEmpty] = key
		a.nextEmpty = (a.nextEmpty + 1) % maxEmptyGlyphs
	}
	a.entries[key] = atlasEntry{used: frame}
}

// errAtlasFull is returned by place when the atlas is at its maximum size.
var errAtlasFull = errors.New("gpu: glyph atlas full")

// cellSize reserves padding between glyphs. A mask spanning a whole axis
// needs no trailing gap on that axis: textureLoad reads only its own texels.
func (a *glyphAtlas) cellSize(w, h int) (int, int) {
	return min(w+atlasPadding, a.max), min(h+atlasPadding, a.max)
}

// glyph returns the atlas entry for key, rasterizing and uploading it on a
// miss, and marks it used by the current frame. It returns errAtlasFull when
// the glyph does not fit even at the maximum atlas size; the caller then
// evicts glyphs and retries the frame.
func (c *Context) glyph(key scene.GlyphKey, raster scene.GlyphRasterizer) (atlasEntry, error) {
	a := &c.atlas
	frame := c.cache.frame
	if e, ok := a.entries[key]; ok {
		if e.used != frame {
			e.used = frame
			a.entries[key] = e
		}
		return e, nil
	}
	mask, ox, oy, ok := raster.RasterizeGlyph(key)
	if !ok || mask == nil || mask.Rect.Dx() <= 0 || mask.Rect.Dy() <= 0 {
		a.cacheEmpty(key, frame)
		return atlasEntry{}, nil
	}
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	if w > a.max || h > a.max {
		// Larger than the whole atlas: draw nothing rather than fail the frame.
		a.cacheEmpty(key, frame)
		return atlasEntry{}, nil
	}
	x, y, err := c.place(a.cellSize(w, h))
	if err != nil {
		return atlasEntry{}, err
	}
	c.uploadMask(mask, x, y)
	e := atlasEntry{x: int32(x), y: int32(y), w: int32(w), h: int32(h), offsetX: int32(ox), offsetY: int32(oy), used: frame, ink: true}
	a.entries[key] = e
	return e, nil
}

// place allocates space, creating or growing the texture as needed.
func (c *Context) place(w, h int) (int, int, error) {
	a := &c.atlas
	if a.texture == 0 {
		if err := c.resizeAtlas(a.initial); err != nil {
			return 0, 0, err
		}
	}
	for {
		if x, y, ok := a.packer.alloc(w, h); ok {
			return x, y, nil
		}
		if a.size >= a.max {
			return 0, 0, errAtlasFull
		}
		if err := c.resizeAtlas(min(a.size*2, a.max)); err != nil {
			return 0, 0, err
		}
	}
}

// newAtlasTexture creates a size×size R8Unorm atlas texture and its view.
func (c *Context) newAtlasTexture(size int) (tex webgpu.Texture, view webgpu.TextureView, err error) {
	desc := webgpu.TextureDescriptor{
		Label:  "glyph atlas",
		Usage:  webgpu.TextureUsageCopySource | webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding | webgpu.TextureUsageRenderAttachment,
		Size:   webgpu.Extent3D{Width: uint32(size), Height: uint32(size), DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	}
	tex = c.draw.CreateTexture(desc)
	if tex == 0 {
		return 0, 0, c.faultOr("gpu: atlas texture creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTexture(tex)
		return 0, 0, err
	}
	view = c.draw.CreateTextureView(tex)
	if view == 0 {
		c.draw.ReleaseTexture(tex)
		return 0, 0, c.faultOr("gpu: atlas view creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTextureView(view)
		c.draw.ReleaseTexture(tex)
		return 0, 0, err
	}
	return tex, view, nil
}

// resizeAtlas creates a size×size texture and copies the old contents on the
// GPU. The copy is submitted immediately, so mask writes queued before the
// resize land in the old texture first and later writes cannot be clobbered.
func (c *Context) resizeAtlas(size int) error {
	a := &c.atlas
	tex, view, err := c.newAtlasTexture(size)
	if err != nil {
		return err
	}
	if a.texture != 0 {
		enc := c.draw.CreateCommandEncoder()
		if enc == 0 {
			c.draw.ReleaseTextureView(view)
			c.draw.ReleaseTexture(tex)
			return c.faultOr("gpu: command encoder creation failed")
		}
		src := webgpu.TextureCopy{Texture: a.texture}
		dst := webgpu.TextureCopy{Texture: tex}
		c.draw.CopyTextureToTexture(enc, src, dst, webgpu.Extent3D{Width: uint32(a.size), Height: uint32(a.size), DepthOrArrayLayers: 1})
		cmd := c.draw.Finish(enc)
		c.draw.ReleaseCommandEncoder(enc)
		if cmd == 0 {
			c.draw.ReleaseTextureView(view)
			c.draw.ReleaseTexture(tex)
			return c.faultOr("gpu: atlas copy encoding failed")
		}
		if err := c.submitCommands(cmd); err != nil {
			c.draw.ReleaseTextureView(view)
			c.draw.ReleaseTexture(tex)
			return err
		}
		c.releaseGlyphBindGroup()
		c.draw.ReleaseTextureView(a.view)
		c.draw.ReleaseTexture(a.texture)
		c.stats.AtlasGrowths++
		a.packer.grow(size, size)
	} else {
		a.packer = newShelfPacker(size, size)
	}
	a.texture, a.view, a.size = tex, view, size
	a.gen++
	return c.fault()
}

// keptGlyph is an eviction candidate; placed reports that it was copied to
// its new position in e.
type keptGlyph struct {
	key    scene.GlyphKey
	e      atlasEntry
	placed bool
}

// evictGlyphs makes room in the atlas when it is full at its maximum size.
// It keeps every cached glyph that sc draws and then the most recently used
// other glyphs while the kept glyphs cover at most half of the atlas, draws
// them on the GPU into a new texture packed from scratch, and forgets the
// rest. Kept glyphs are neither rasterized nor uploaded again, and the free
// half spreads the cost of the copy over many new glyphs.
func (c *Context) evictGlyphs(sc *scene.Scene, workingSpace webgpu.SurfaceColorSpace) error {
	return c.evictGlyphsMode(sc, nil, nil, workingSpace)
}

func (c *Context) evictGlyphsMode(sc *scene.Scene, bucketizer scene.GlyphToneBucketizer, phaser scene.GlyphSubpixelPhaser, workingSpace webgpu.SurfaceColorSpace) error {
	a := &c.atlas
	frame := c.cache.frame
	// buildCommands stopped at the first glyph that did not fit; mark the
	// cached glyphs drawn after it as used too.
	for _, cmd := range sc.Cmds {
		if cmd.Kind != scene.CmdGlyphs {
			continue
		}
		for i := cmd.Start; i < cmd.End; i++ {
			k, _ := glyphKey(&sc.Glyphs[i], bucketizer, phaser, workingSpace)
			if e, ok := a.entries[k]; ok && e.used != frame {
				e.used = frame
				a.entries[k] = e
			}
		}
	}
	list := make([]keptGlyph, 0, len(a.entries))
	for k, e := range a.entries {
		if e.ink {
			list = append(list, keptGlyph{key: k, e: e})
		}
	}
	// Most recently used first; atlas positions are unique and make the
	// order deterministic.
	slices.SortFunc(list, func(p, q keptGlyph) int {
		return cmp.Or(cmp.Compare(q.e.used, p.e.used), cmp.Compare(p.e.y, q.e.y), cmp.Compare(p.e.x, q.e.x))
	})
	budget, area, n := a.size*a.size/2, 0, 0
	for ; n < len(list); n++ {
		e := &list[n].e
		w, h := a.cellSize(int(e.w), int(e.h))
		cell := w * h
		if e.used != frame && area+cell > budget {
			break
		}
		area += cell
	}
	keep := list[:n]
	// Pack this frame's glyphs first, so that they win if space runs out,
	// and each group tallest first, which keeps shelves tight.
	old := func(g keptGlyph) int {
		if g.e.used == frame {
			return 0
		}
		return 1
	}
	slices.SortFunc(keep, func(p, q keptGlyph) int {
		return cmp.Or(cmp.Compare(old(p), old(q)), cmp.Compare(q.e.h, p.e.h), cmp.Compare(p.e.y, q.e.y), cmp.Compare(p.e.x, q.e.x))
	})

	packer := newShelfPacker(a.size, a.size)
	if len(keep) > 0 {
		// c.glyphData is scratch here: buildCommands refills it afterwards.
		c.glyphData = c.glyphData[:0]
		for i := range keep {
			g := &keep[i]
			x, y, ok := packer.alloc(a.cellSize(int(g.e.w), int(g.e.h)))
			if !ok {
				continue
			}
			c.glyphData = append(c.glyphData, glyphInstance{
				rect: [4]float32{float32(x), float32(y), float32(g.e.w), float32(g.e.h)},
				uv:   [4]float32{float32(g.e.x), float32(g.e.y), 0, 0},
			})
			g.e.x, g.e.y, g.placed = int32(x), int32(y), true
		}
		if len(c.glyphData) > 0 {
			if err := c.redrawAtlas(); err != nil {
				return err
			}
		}
	}
	a.packer = packer

	dropped := uint64(len(list) - n)
	for _, g := range list[n:] {
		delete(a.entries, g.key)
	}
	for _, g := range keep {
		if g.placed {
			a.entries[g.key] = g.e
		} else {
			delete(a.entries, g.key)
			dropped++
		}
	}
	c.stats.AtlasEvictions++
	c.stats.GlyphEvictions += dropped
	return c.fault()
}

// redrawAtlas makes a new atlas texture of the same size holding the
// c.glyphData instances: each copies the w×h texels at uv in the current
// atlas to rect. One instanced draw of the glyph vertex shader does the
// copy; per-glyph texture copies cost microseconds each on the GPU. Mask
// writes queued earlier this frame reach the old texture before the draw.
func (c *Context) redrawAtlas() error {
	a := &c.atlas
	s := c.activeSlot()
	pipe, err := c.atlasPipeline()
	if err != nil {
		return err
	}
	tex, view, err := c.newAtlasTexture(a.size)
	if err != nil {
		return err
	}
	releaseTarget := func() {
		c.draw.ReleaseTextureView(view)
		c.draw.ReleaseTexture(tex)
	}
	fail := func(msg string) error {
		releaseTarget()
		return c.faultOr(msg)
	}
	group0, err := c.sharedViewportBindGroup0(s)
	if err != nil {
		releaseTarget()
		return err
	}
	defer c.draw.ReleaseBindGroup(group0)
	group1, err := c.sharedBindGroup1(c.group1TexLayout, a.view, 0, "gpu: atlas bind group creation failed")
	if err != nil {
		releaseTarget()
		return err
	}
	defer c.draw.ReleaseBindGroup(group1)
	// Rotate upload slots once this pass is submitted so the following main
	// draw of the same frame writes into an independent glyph buffer and viewport.
	n := uint64(len(c.glyphData))
	if err := s.glyphs.ensure(c, n*glyphStride); err != nil {
		releaseTarget()
		return err
	}
	wroteQueue := false
	defer func() {
		if wroteQueue {
			c.flushWrites()
		}
	}()
	c.draw.WriteBuffer(s.glyphs.buffer, 0, bytesOf(c.glyphData))
	c.writeViewport(a.size, a.size)
	wroteQueue = true

	enc := c.draw.CreateCommandEncoder()
	if enc == 0 {
		return fail("gpu: command encoder creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseCommandEncoder(enc)
		releaseTarget()
		return err
	}
	pass := c.draw.BeginRenderPass(enc, webgpu.RenderPassDescriptor{ColorAttachment: webgpu.RenderPassColorAttachment{View: view, LoadOperation: webgpu.LoadOperationClear, StoreOperation: webgpu.StoreOperationStore}})
	if pass == 0 {
		c.draw.ReleaseCommandEncoder(enc)
		return fail("gpu: begin render pass failed")
	}
	if err := c.fault(); err != nil {
		c.draw.EndRenderPass(pass)
		c.draw.ReleaseCommandEncoder(enc)
		releaseTarget()
		return err
	}
	c.draw.SetPipeline(pass, pipe)
	c.draw.SetBindGroup(pass, 0, group0)
	c.draw.SetBindGroup(pass, 1, group1)
	c.draw.SetVertexBuffer(pass, 0, s.glyphs.buffer, 0, webgpu.WholeSize)
	c.draw.Draw(pass, 6, uint32(n), 0, 0)
	c.draw.EndRenderPass(pass)
	cmd := c.draw.Finish(enc)
	c.draw.ReleaseCommandEncoder(enc)
	if cmd == 0 {
		return fail("gpu: atlas copy encoding failed")
	}
	wroteQueue = false
	if err := c.submitCommands(cmd); err != nil {
		releaseTarget()
		return err
	}
	c.advanceUploadSlot()
	c.releaseGlyphBindGroup()
	c.draw.ReleaseTextureView(a.view)
	c.draw.ReleaseTexture(a.texture)
	a.texture, a.view = tex, view
	a.gen++
	return c.fault()
}

// resetAtlas forgets every glyph but keeps the texture. Stale texels are
// never sampled because every new entry is uploaded before use.
func (c *Context) resetAtlas() {
	a := &c.atlas
	for _, e := range a.entries {
		if e.ink {
			c.stats.GlyphEvictions++
		}
	}
	clear(a.entries)
	a.emptyKeys = a.emptyKeys[:0]
	a.nextEmpty = 0
	a.packer.reset()
	c.stats.AtlasResets++
}

// uploadMask writes one coverage mask into the atlas at (x, y).
func (c *Context) uploadMask(mask *image.Alpha, x, y int) {
	a := &c.atlas
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	start := mask.PixOffset(mask.Rect.Min.X, mask.Rect.Min.Y)
	var data []byte
	if mask.Stride == w {
		data = mask.Pix[start : start+w*h]
	} else {
		a.scratch = a.scratch[:0]
		for row := 0; row < h; row++ {
			o := start + row*mask.Stride
			a.scratch = append(a.scratch, mask.Pix[o:o+w]...)
		}
		data = a.scratch
	}
	dst := webgpu.TextureCopy{Texture: a.texture, Origin: webgpu.Origin3D{X: uint32(x), Y: uint32(y)}}
	layout := webgpu.TextureDataLayout{BytesPerRow: uint32(w), RowsPerImage: uint32(h)}
	// wgpu copies the data into staging memory before returning.
	c.draw.WriteTexture(dst, data, layout, webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1})
	c.stats.GlyphUploads++
	c.stats.GlyphBytes += uint64(len(data))
}

func (c *Context) releaseAtlas() {
	a := &c.atlas
	if a.view != 0 {
		c.draw.ReleaseTextureView(a.view)
	}
	if a.texture != 0 {
		c.draw.ReleaseTexture(a.texture)
	}
	a.texture, a.view, a.size = 0, 0, 0
}
