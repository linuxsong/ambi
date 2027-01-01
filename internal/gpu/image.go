package gpu

import (
	"container/list"
	"fmt"
	"image"
	"math"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	imageCacheBudget   = 256 << 20 // bytes of cached image textures
	imageMaxIdleFrames = 600       // prepared scenes an undrawn texture survives
	maxSourceImageDim  = 32767     // max source image edge (16-bit signed limit)
	maxImageTileCap    = 2048      // max tile edge when splitting oversized images
	minTileDimension   = 4         // smallest tile edge accommodating 1 px gutters
)

// imageEntry is one cached GPU texture: either a whole image (owner == nil) or
// one tile belonging to a tiledImage (owner != nil). Every entry sits directly
// in imageCache.lru so individual tiles are evicted independently.
type imageEntry struct {
	key                uint64
	version            uint64
	tileIndex          int32       // -1 for whole-image entries; cy*cols+cx for tiles
	owner              *tiledImage // non-nil only for tile entries
	extent             webgpu.Extent3D
	texture            webgpu.Texture
	view               webgpu.TextureView
	bytes              uint64
	lastUsed           uint64           // imageCache.frame of the last scene that drew it
	group              webgpu.BindGroup // shared @group(1) linear bind group
	nearestGroup       webgpu.BindGroup // shared @group(1) nearest bind group
	elem               *list.Element
	next               *imageEntry // another version of the same key, when drawn together
	externalUploadable bool
}

type imageRef struct {
	entry  *imageEntry
	filter scene.ImageFilter
}

// imageCache holds RGBA8Unorm textures by stable scene.Image key, shared by
// every target of a Context. Normally one texture serves all versions of a
// key; a frame drawing several versions needs separate textures. Images whose
// edge exceeds maxTexDim are indexed lazily under tiled, with each resident
// tile participating individually in lru and bytes. Textures are released least
// recently used first when the cache exceeds its budget or they were idle for
// more than maxIdle prepared scenes. Textures drawn by the current scene are
// not trimmed, so one scene may exceed the budget.
type imageCache struct {
	budget         uint64 // tests shrink it
	maxIdle        uint64
	maxTexDim      int    // device MaxTextureDimension2D (0 falls back to maxImageSize)
	frame          uint64 // incremented for every prepared scene
	bytes          uint64
	entries        map[uint64]*imageEntry
	tiled          map[uint64]*tiledImage // lazily initialized on first tiled image
	lru            list.List              // of *imageEntry; front is the most recently used
	sampler        webgpu.Sampler         // shared linear, clamp-to-edge sampler
	nearestSampler webgpu.Sampler         // shared nearest, clamp-to-edge sampler
}

type validatedSourceImage struct {
	w, h int
}

// imageMaxTexDim returns the effective per-texture edge limit for source images.
func (c *Context) imageMaxTexDim() int {
	if c.cache.maxTexDim > 0 {
		return c.cache.maxTexDim
	}
	return maxImageSize
}

// validateSourceImage enforces maxSourceImageDim, maxBytes, and overflow-safe
// RGBA8 backing-slice bounds using unsigned rect spans, int64 byte checks,
// uint32 stride cap, and division checks so 32-bit targets (js/wasm), extreme
// rects, and hostile strides cannot wrap around or truncate.
func validateSourceImage(key uint64, src *image.RGBA, maxBytes int64) (validatedSourceImage, error) {
	if src.Rect.Max.X <= src.Rect.Min.X || src.Rect.Max.Y <= src.Rect.Min.Y {
		return validatedSourceImage{}, nil
	}
	wU := uint64(src.Rect.Max.X) - uint64(src.Rect.Min.X)
	hU := uint64(src.Rect.Max.Y) - uint64(src.Rect.Min.Y)
	if wU > maxSourceImageDim || hU > maxSourceImageDim {
		return validatedSourceImage{}, sceneContentErr(fmt.Errorf("gpu: image key %#x is %dx%d, larger than %d pixels per side", key, wU, hU, maxSourceImageDim))
	}
	w64, h64 := int64(wU), int64(hU)
	totalBytes := w64 * h64 * 4
	if totalBytes > maxBytes {
		return validatedSourceImage{}, sceneContentErr(fmt.Errorf("gpu: image key %#x needs %d bytes (%dx%d), larger than %d-byte limit", key, totalBytes, w64, h64, maxBytes))
	}
	rowBytes := w64 * 4
	stride := int64(src.Stride)
	if stride < rowBytes || stride > math.MaxUint32 {
		return validatedSourceImage{}, sceneContentErr(fmt.Errorf("gpu: image key %#x: malformed image.RGBA", key))
	}
	start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y)
	avail := int64(len(src.Pix)) - int64(start)
	if start < 0 || avail < rowBytes {
		return validatedSourceImage{}, sceneContentErr(fmt.Errorf("gpu: image key %#x: malformed image.RGBA", key))
	}
	if h64 > 1 && stride > (avail-rowBytes)/(h64-1) {
		return validatedSourceImage{}, sceneContentErr(fmt.Errorf("gpu: image key %#x: malformed image.RGBA", key))
	}
	return validatedSourceImage{w: int(w64), h: int(h64)}, nil
}

// image returns the whole-image texture for img, uploading pixels if needed,
// and marks it used by the current frame. It returns nil for empty images.
func (c *Context) image(img *scene.Image) (*imageEntry, error) {
	ic := &c.cache
	var reusable *imageEntry
	for e := ic.entries[img.Key]; e != nil; e = e.next {
		if e.version == img.Version {
			e.lastUsed = ic.frame
			ic.lru.MoveToFront(e.elem)
			return e, nil
		}
		if reusable == nil && e.lastUsed != ic.frame {
			reusable = e
		}
	}
	src := img.Src
	if src == nil {
		return nil, sceneContentErr(fmt.Errorf("gpu: image key %#x version %d is not cached and has no pixels", img.Key, img.Version))
	}
	v, err := validateSourceImage(img.Key, src, maxSourceImageBytes)
	if err != nil {
		return nil, err
	}
	if v.w <= 0 || v.h <= 0 {
		if reusable != nil {
			c.evictImage(reusable)
		}
		c.evictUnusedTiledKey(img.Key)
		return nil, nil
	}
	if devMax := c.imageMaxTexDim(); v.w > devMax || v.h > devMax {
		return nil, sceneContentErr(fmt.Errorf("gpu: image key %#x is %dx%d, larger than %d pixels per side", img.Key, v.w, v.h, devMax))
	}
	c.evictUnusedTiledKey(img.Key)
	return c.uploadWholeImage(img, v, reusable)
}

func (c *Context) uploadWholeImage(img *scene.Image, v validatedSourceImage, reusable *imageEntry) (*imageEntry, error) {
	ic := &c.cache
	extent := webgpu.Extent3D{Width: uint32(v.w), Height: uint32(v.h), DepthOrArrayLayers: 1}
	e := reusable
	if e != nil && e.extent != extent {
		c.evictImage(e)
		e = nil
	}
	if e == nil {
		var err error
		e, err = c.makeImage(img.Key, extent, -1, nil, false)
		if err != nil {
			return nil, err
		}
	}
	c.writeImageRegion(e.texture, img.Src, 0, 0, v.w, v.h)
	e.version, e.lastUsed = img.Version, ic.frame
	ic.lru.MoveToFront(e.elem)
	c.stats.ImageUploads++
	c.stats.ImageBytes += e.bytes
	return e, nil
}

// writeImageRegion uploads [texX0, texX0+texW) x [texY0, texY0+texH) relative to
// src.Rect.Min with zero CPU repacking using src.Stride as BytesPerRow. Callers
// must have validated src with validateSourceImage.
func (c *Context) writeImageRegion(tex webgpu.Texture, src *image.RGBA, texX0, texY0, texW, texH int) {
	pixStart := src.PixOffset(src.Rect.Min.X+texX0, src.Rect.Min.Y+texY0)
	span := int64(texH-1)*int64(src.Stride) + int64(texW)*4
	extent := webgpu.Extent3D{Width: uint32(texW), Height: uint32(texH), DepthOrArrayLayers: 1}
	dst := webgpu.TextureCopy{Texture: tex}
	layout := webgpu.TextureDataLayout{BytesPerRow: uint32(src.Stride), RowsPerImage: uint32(texH)}
	// Rendering calls on a Context are serial. Earlier commands that read this
	// texture were submitted to this queue before this write, and a texture
	// referenced by the current scene is never overwritten.
	//
	// image.RGBA is premultiplied. Use its stride as row pitch (queue writes
	// need no 256-byte alignment); backends copy pixels before returning.
	c.draw.WriteTexture(dst, src.Pix[int64(pixStart):int64(pixStart)+span], layout, extent)
}

func (c *Context) makeImage(key uint64, extent webgpu.Extent3D, tileIndex int32, owner *tiledImage, externalUploadable bool) (*imageEntry, error) {
	ic := &c.cache
	if _, err := c.sampler(); err != nil {
		return nil, err
	}
	usage := webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding
	if externalUploadable {
		usage |= webgpu.TextureUsageRenderAttachment
	}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "image",
		Usage:  usage,
		Size:   extent,
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		return nil, c.faultOr("gpu: image texture creation failed")
	}
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		c.draw.ReleaseTexture(tex)
		return nil, c.faultOr("gpu: image view creation failed")
	}
	e := &imageEntry{
		key:                key,
		tileIndex:          tileIndex,
		owner:              owner,
		extent:             extent,
		texture:            tex,
		view:               view,
		bytes:              uint64(extent.Width) * uint64(extent.Height) * 4,
		externalUploadable: externalUploadable,
	}
	if owner == nil {
		e.next = ic.entries[key]
		ic.entries[key] = e
	}
	e.elem = ic.lru.PushFront(e)
	ic.bytes += e.bytes
	return e, nil
}

// trimImages releases textures idle for more than maxIdle frames and, least
// recently used first, textures beyond the budget. Recency order means both
// kinds sit at the back of the list. It runs once per frame, after every
// image of the frame was resolved, so it never evicts a texture the frame
// still needs.
func (c *Context) trimImages() {
	ic := &c.cache
	for el := ic.lru.Back(); el != nil; {
		e := el.Value.(*imageEntry)
		if e.lastUsed == ic.frame || (ic.frame-e.lastUsed <= ic.maxIdle && ic.bytes <= ic.budget) {
			return
		}
		el = el.Prev()
		c.evictImage(e)
		c.stats.ImageEvictions++
	}
}

func (c *Context) evictImage(e *imageEntry) {
	ic := &c.cache
	if e.group != 0 {
		c.draw.ReleaseBindGroup(e.group)
		e.group = 0
	}
	if e.nearestGroup != 0 {
		c.draw.ReleaseBindGroup(e.nearestGroup)
		e.nearestGroup = 0
	}
	c.draw.ReleaseTextureView(e.view)
	c.draw.ReleaseTexture(e.texture)
	ic.lru.Remove(e.elem)
	if e.owner != nil {
		c.detachTileEntry(e)
	} else {
		head := ic.entries[e.key]
		if head == e {
			if e.next == nil {
				delete(ic.entries, e.key)
			} else {
				ic.entries[e.key] = e.next
			}
		} else {
			for p := head; p != nil; p = p.next {
				if p.next == e {
					p.next = e.next
					break
				}
			}
		}
	}
	ic.bytes -= e.bytes
}

// ReleaseImages drops textures for the given image keys between renders.
// It is safe to release a texture while previously submitted work reads it;
// the queue retains it until the work completes.
func (c *Context) ReleaseImages(keys []uint64) {
	for _, key := range keys {
		for e := c.cache.entries[key]; e != nil; e = c.cache.entries[key] {
			c.evictImage(e)
		}
		c.releaseTiledKey(key)
	}
}

// imageBindGroup returns e's shared @group(1) bind group for filter.
func (c *Context) imageBindGroup(e *imageEntry, filter scene.ImageFilter) (webgpu.BindGroup, error) {
	nearest := filter == scene.FilterNearest
	if nearest {
		if e.nearestGroup != 0 {
			return e.nearestGroup, nil
		}
	} else if e.group != 0 {
		return e.group, nil
	}
	if err := c.ensureLayouts(); err != nil {
		return 0, err
	}
	samp, err := c.samplerFor(nearest)
	if err != nil {
		return 0, err
	}
	g, err := c.sharedBindGroup1(c.group1TexSamplerLayout, e.view, samp, "gpu: image bind group creation failed")
	if err != nil {
		return 0, err
	}
	if nearest {
		e.nearestGroup = g
	} else {
		e.group = g
	}
	return g, nil
}

func (c *Context) releaseImages() {
	ic := &c.cache
	for el := ic.lru.Back(); el != nil; el = ic.lru.Back() {
		c.evictImage(el.Value.(*imageEntry))
	}
	if ic.sampler != 0 {
		c.draw.ReleaseSampler(ic.sampler)
		ic.sampler = 0
	}
	if ic.nearestSampler != 0 {
		c.draw.ReleaseSampler(ic.nearestSampler)
		ic.nearestSampler = 0
	}
}
