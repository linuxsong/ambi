package gpu

import (
	"container/list"
	"errors"
	"fmt"
	"image"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	maskPageSize      = 2048 // edge of a mask page in texels
	maskPageRow       = maskPageSize / scene.MaskSize
	maskPageSlots     = maskPageRow * maskPageRow
	maskPageBytes     = maskPageSize * maskPageSize
	maskPageBudget    = 16  // pages kept across frames: 64 MiB, 16384 masks
	maskMaxPages      = 64  // pages one frame may need: 256 MiB
	maskMaxIdleFrames = 600 // prepared scenes an undrawn mask survives
)

var errMaskPagesFull = errors.New("gpu: masks of one frame exceed the mask pages")

// maskPage is an R8Unorm texture of MaskSize×MaskSize slots.
type maskPage struct {
	texture webgpu.Texture
	view    webgpu.TextureView
	free    []uint16         // free slots; the last is taken first
	group   webgpu.BindGroup // shared @group(1) bind group
}

// maskEntry is one cached mask.
type maskEntry struct {
	key  uint64
	page *maskPage
	slot uint16
	w, h uint8
	used uint64 // imageCache.frame of the last scene that drew it
	elem *list.Element
}

// maskCache holds scene masks by key in slots of pages shared by every
// target of a Context. Masks are drawn texel for pixel by the glyph
// pipeline. A miss takes a free slot, lowest page first, else a new page,
// up to max. Nothing is evicted while a scene resolves its masks, so a miss
// never evicts a mask the same scene draws later. After each scene the
// cache drops masks idle for more than maxIdle scenes, then least recently
// used masks the scene did not draw until at most budget pages' worth
// remain, which frees slots for the next scene's misses, and then releases
// pages beyond budget once the masks the scene did not draw leave them.
type maskCache struct {
	budget, max int // pages; tests shrink them
	maxIdle     uint64
	pages       []*maskPage
	entries     map[uint64]*maskEntry
	lru         list.List // of *maskEntry; front is the most recently used
}

// mask returns the slot of m, uploading its pixels on a miss, and marks it
// used by the current frame. It returns nil for empty masks.
func (c *Context) mask(m *scene.Mask) (*maskEntry, error) {
	return c.resolveMask(m.Key, m.Src)
}

// resolveMask looks up or uploads a coverage mask into the shared R8 mask
// cache, returning nil for empty masks.
func (c *Context) resolveMask(key uint64, src *image.Alpha) (*maskEntry, error) {
	mc := &c.maskCache
	frame := c.cache.frame
	if e := mc.entries[key]; e != nil {
		if e.used != frame {
			e.used = frame
			mc.lru.MoveToFront(e.elem)
		}
		return e, nil
	}
	if src == nil {
		return nil, sceneContentErr(fmt.Errorf("gpu: mask key %#x is not cached and has no pixels", key))
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 {
		return nil, nil
	}
	if w > scene.MaskSize || h > scene.MaskSize {
		return nil, sceneContentErr(fmt.Errorf("gpu: mask key %#x is %dx%d, larger than %d pixels per side", key, w, h, scene.MaskSize))
	}
	start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y)
	size := (h-1)*src.Stride + w
	if start < 0 || src.Stride < w || start+size > len(src.Pix) {
		return nil, sceneContentErr(fmt.Errorf("gpu: mask key %#x: malformed image.Alpha", key))
	}
	page, slot, err := c.maskSlot()
	if err != nil {
		return nil, err
	}
	// Earlier commands that read a reused slot were submitted to this queue
	// before this write; a slot drawn by the current scene is never reused.
	x, y := maskSlotOrigin(slot)
	dst := webgpu.TextureCopy{Texture: page.texture, Origin: webgpu.Origin3D{X: x, Y: y}}
	layout := webgpu.TextureDataLayout{BytesPerRow: uint32(src.Stride), RowsPerImage: uint32(h)}
	c.draw.WriteTexture(dst, src.Pix[start:start+size], layout, webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1})
	e := &maskEntry{key: key, page: page, slot: slot, w: uint8(w), h: uint8(h), used: frame}
	e.elem = mc.lru.PushFront(e)
	mc.entries[key] = e
	c.stats.MaskUploads++
	c.stats.MaskBytes += uint64(w * h)
	return e, nil
}

func maskSlotOrigin(slot uint16) (x, y uint32) {
	return uint32(slot%maskPageRow) * scene.MaskSize, uint32(slot/maskPageRow) * scene.MaskSize
}

// maskSlot finds a slot for a new mask (see maskCache).
func (c *Context) maskSlot() (*maskPage, uint16, error) {
	mc := &c.maskCache
	take := func(p *maskPage) (*maskPage, uint16, error) {
		n := len(p.free) - 1
		s := p.free[n]
		p.free = p.free[:n]
		return p, s, nil
	}
	for _, p := range mc.pages {
		if len(p.free) > 0 {
			return take(p)
		}
	}
	if len(mc.pages) >= mc.max {
		return nil, 0, sceneContentErr(errMaskPagesFull)
	}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "masks",
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: maskPageSize, Height: maskPageSize, DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatR8Unorm,
	})
	if tex == 0 {
		return nil, 0, c.faultOr("gpu: mask page creation failed")
	}
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		c.draw.ReleaseTexture(tex)
		return nil, 0, c.faultOr("gpu: mask page view creation failed")
	}
	p := &maskPage{texture: tex, view: view, free: make([]uint16, maskPageSlots)}
	for i := range p.free {
		p.free[i] = uint16(maskPageSlots - 1 - i)
	}
	mc.pages = append(mc.pages, p)
	return take(p)
}

func (c *Context) evictMask(e *maskEntry) {
	mc := &c.maskCache
	mc.lru.Remove(e.elem)
	delete(mc.entries, e.key)
	e.page.free = append(e.page.free, e.slot)
	c.stats.MaskEvictions++
}

// trimMasks applies the budget and idle policy of maskCache. It runs once
// per frame, after every mask of the frame was resolved.
func (c *Context) trimMasks() { c.trimMaskCache(false) }

// trimMaskCache evicts cached masks not drawn by the current frame (all of
// them when allUnused is true) and releases empty pages above budget.
func (c *Context) trimMaskCache(allUnused bool) bool {
	mc := &c.maskCache
	frame, before := c.cache.frame, mc.lru.Len()
	for el := mc.lru.Back(); el != nil; {
		e := el.Value.(*maskEntry)
		if e.used == frame || (!allUnused && frame-e.used <= mc.maxIdle && mc.lru.Len() <= mc.budget*maskPageSlots) {
			break
		}
		el = el.Prev()
		c.evictMask(e)
	}
	for len(mc.pages) > mc.budget {
		p := mc.pages[len(mc.pages)-1]
		if len(p.free) < maskPageSlots {
			for el := mc.lru.Back(); el != nil; {
				e := el.Value.(*maskEntry)
				el = el.Prev()
				if e.page == p && e.used != frame {
					c.evictMask(e)
				}
			}
			if len(p.free) < maskPageSlots {
				return mc.lru.Len() < before
			}
		}
		c.releaseMaskPage(p)
		mc.pages = mc.pages[:len(mc.pages)-1]
	}
	return mc.lru.Len() < before
}

func (c *Context) releaseMaskPage(p *maskPage) {
	if p.group != 0 {
		c.draw.ReleaseBindGroup(p.group)
		p.group = 0
	}
	c.draw.ReleaseTextureView(p.view)
	c.draw.ReleaseTexture(p.texture)
}

// maskBindGroup returns page's shared @group(1) bind group for the glyph pipeline.
func (c *Context) maskBindGroup(page *maskPage) (webgpu.BindGroup, error) {
	if page.group != 0 {
		return page.group, nil
	}
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	g, err := c.sharedBindGroup1(c.group1TexLayout, page.view, 0, "gpu: mask bind group creation failed")
	if err != nil {
		return 0, err
	}
	page.group = g
	return g, nil
}

func (c *Context) releaseMasks() {
	mc := &c.maskCache
	for _, p := range mc.pages {
		c.releaseMaskPage(p)
	}
	mc.pages = nil
	clear(mc.entries)
	mc.lru.Init()
}
