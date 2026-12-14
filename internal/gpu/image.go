package gpu

import (
	"container/list"
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	imageCacheBudget   = 256 << 20 // bytes of cached image textures
	imageMaxIdleFrames = 600       // prepared scenes an undrawn texture survives
)

// imageEntry is one cached image texture.
type imageEntry struct {
	key          uint64
	version      uint64
	extent       webgpu.Extent3D
	texture      webgpu.Texture
	view         webgpu.TextureView
	bytes        uint64
	lastUsed     uint64           // imageCache.frame of the last scene that drew it
	group        webgpu.BindGroup // shared @group(1) linear bind group
	nearestGroup webgpu.BindGroup // shared @group(1) nearest bind group
	elem         *list.Element
	next         *imageEntry // another version of the same key, when drawn together
}

type imageRef struct {
	entry  *imageEntry
	filter scene.ImageFilter
}

// imageCache holds RGBA8Unorm textures by stable scene.Image key, shared by
// every target of a Context. Normally one texture serves all versions of a
// key; a frame drawing several versions needs separate textures. Textures
// are released least recently used first when the cache exceeds its budget
// or they were idle for more than maxIdle prepared scenes. Textures drawn
// by the current scene are not trimmed, so one scene may exceed the budget.
type imageCache struct {
	budget         uint64 // tests shrink it
	maxIdle        uint64
	frame          uint64 // incremented for every prepared scene
	bytes          uint64
	entries        map[uint64]*imageEntry
	lru            list.List      // of *imageEntry; front is the most recently used
	sampler        webgpu.Sampler // shared linear, clamp-to-edge sampler
	nearestSampler webgpu.Sampler // shared nearest, clamp-to-edge sampler
}

// image returns the texture for img, uploading pixels if needed, and marks
// it used by the current frame. It returns nil for empty images.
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
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 {
		if reusable != nil {
			c.evictImage(reusable)
		}
		return nil, nil
	}
	if w > maxImageSize || h > maxImageSize {
		return nil, sceneContentErr(fmt.Errorf("gpu: image key %#x is %dx%d, larger than %d pixels per side", img.Key, w, h, maxImageSize))
	}
	start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y)
	size := (h-1)*src.Stride + w*4
	if start < 0 || src.Stride < w*4 || start+size > len(src.Pix) {
		return nil, sceneContentErr(fmt.Errorf("gpu: image key %#x: malformed image.RGBA", img.Key))
	}
	extent := webgpu.Extent3D{Width: uint32(w), Height: uint32(h), DepthOrArrayLayers: 1}
	e := reusable
	if e != nil && e.extent != extent {
		c.evictImage(e)
		e = nil
	}
	if e == nil {
		var err error
		e, err = c.makeImage(img.Key, extent)
		if err != nil {
			return nil, err
		}
	}
	// Rendering calls on a Context are serial. Earlier commands that read
	// this texture were submitted to this queue before this write, and a
	// texture referenced by the current scene is never overwritten.
	//
	// image.RGBA is premultiplied. Use its stride as row pitch (queue writes
	// need no 256-byte alignment); wgpu copies pixels before returning.
	dst := webgpu.TextureCopy{Texture: e.texture}
	layout := webgpu.TextureDataLayout{BytesPerRow: uint32(src.Stride), RowsPerImage: uint32(h)}
	c.device.WriteTexture(dst, src.Pix[start:start+size], layout, extent)

	e.version, e.lastUsed = img.Version, ic.frame
	ic.lru.MoveToFront(e.elem)
	c.stats.ImageUploads++
	c.stats.ImageBytes += e.bytes
	return e, nil
}

func (c *Context) makeImage(key uint64, extent webgpu.Extent3D) (*imageEntry, error) {
	ic := &c.cache
	if _, err := c.sampler(); err != nil {
		return nil, err
	}
	tex := c.device.CreateTexture(webgpu.TextureDescriptor{
		Label:  "image",
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   extent,
		Format: webgpu.TextureFormatRGBA8Unorm,
	})
	if tex == 0 {
		return nil, c.faultOr("gpu: image texture creation failed")
	}
	view := c.device.CreateTextureView(tex)
	if view == 0 {
		c.device.ReleaseTexture(tex)
		return nil, c.faultOr("gpu: image view creation failed")
	}
	e := &imageEntry{
		key: key, extent: extent, texture: tex, view: view,
		bytes: uint64(extent.Width) * uint64(extent.Height) * 4, next: ic.entries[key],
	}
	e.elem = ic.lru.PushFront(e)
	ic.entries[key] = e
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
		c.device.ReleaseBindGroup(e.group)
		e.group = 0
	}
	if e.nearestGroup != 0 {
		c.device.ReleaseBindGroup(e.nearestGroup)
		e.nearestGroup = 0
	}
	c.device.ReleaseTextureView(e.view)
	c.device.ReleaseTexture(e.texture)
	ic.lru.Remove(e.elem)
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
		c.device.ReleaseSampler(ic.sampler)
		ic.sampler = 0
	}
	if ic.nearestSampler != 0 {
		c.device.ReleaseSampler(ic.nearestSampler)
		ic.nearestSampler = 0
	}
}
