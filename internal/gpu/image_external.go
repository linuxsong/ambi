package gpu

import (
	"errors"
	"fmt"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

// ErrExternalImageNeedsFallback requests CPU decoding and upload when the
// backend lacks external bitmap support or the tiled allocation cannot fit.
var ErrExternalImageNeedsFallback = errors.New("gpu: external image needs CPU fallback")

// HasCachedImage reports whether key and version have a complete cached whole
// image or tiled image. It does not change LRU recency or frame usage.
func (c *Context) HasCachedImage(key, version uint64) bool {
	if c == nil || c.closed {
		return false
	}
	for e := c.cache.entries[key]; e != nil; e = e.next {
		if e.version == version {
			return true
		}
	}
	for ti := c.cache.tiled[key]; ti != nil; ti = ti.next {
		if ti.version == version && len(ti.tiles) == ti.cols*ti.rows {
			return true
		}
	}
	return false
}

// PreuploadExternalImage consumes info.Bitmap, uploads it directly into the
// image cache, and releases the backend bitmap before returning.
func (c *Context) PreuploadExternalImage(key, version uint64, info webgpu.ExternalBitmapInfo, cs scene.ColorSpace) error {
	if c == nil {
		return ErrClosed
	}
	uploader, ok := c.draw.(webgpu.ExternalBitmapUploader)
	if ok && info.Bitmap != 0 {
		defer uploader.ReleaseExternalBitmap(info.Bitmap)
	}
	if c.closed {
		return ErrClosed
	}
	if !ok {
		return fmt.Errorf("%w: backend has no external bitmap uploader", ErrExternalImageNeedsFallback)
	}
	w, h := int(info.Width), int(info.Height)
	if info.Bitmap == 0 || w <= 0 || h <= 0 {
		return fmt.Errorf("gpu: invalid external image bitmap or dimensions %dx%d", w, h)
	}
	if w > maxSourceImageDim || h > maxSourceImageDim {
		return fmt.Errorf("gpu: external image is %dx%d, larger than %d pixels per side", w, h, maxSourceImageDim)
	}
	if int64(w)*int64(h)*4 > maxSourceImageBytes {
		return fmt.Errorf("gpu: external image %dx%d exceeds %d-byte limit", w, h, maxSourceImageBytes)
	}
	colorSpace := webgpu.SurfaceColorSpaceSRGB
	if cs == scene.ColorSpaceDisplayP3 {
		colorSpace = webgpu.SurfaceColorSpaceDisplayP3
	}
	devMax := c.imageMaxTexDim()
	if w <= devMax && h <= devMax {
		return c.preuploadExternalWhole(key, version, info, colorSpace, uploader)
	}
	return c.preuploadExternalTiled(key, version, info, colorSpace, uploader, devMax)
}

func (c *Context) preuploadExternalWhole(key, version uint64, info webgpu.ExternalBitmapInfo, colorSpace webgpu.SurfaceColorSpace, uploader webgpu.ExternalBitmapUploader) error {
	ic := &c.cache
	extent := webgpu.Extent3D{Width: info.Width, Height: info.Height, DepthOrArrayLayers: 1}
	// Preuploads run between frames, before prepare advances the frame counter,
	// so no lastUsed == frame guard applies: every entry of key is superseded.
	e := c.exactExternalWhole(key, version, extent)
	if e == nil {
		e = c.reusableExternalWhole(key, extent)
	}
	if e == nil {
		var err error
		e, err = c.makeImage(key, extent, -1, nil, true)
		if err != nil {
			return err
		}
	}
	c.evictOtherWholeEntries(key, e)
	c.releaseTiledKey(key)
	src := webgpu.ExternalBitmapCopy{Bitmap: info.Bitmap, ColorSpace: colorSpace, Premultiply: true}
	if err := uploader.UploadExternalBitmap(src, e.texture, webgpu.Origin3D{}, extent); err != nil {
		c.evictImage(e)
		return fmt.Errorf("gpu: external image upload: %w", err)
	}
	e.version, e.lastUsed = version, ic.frame
	ic.lru.MoveToFront(e.elem)
	c.stats.ImageUploads++
	c.stats.ImageBytes += e.bytes
	return nil
}

// exactExternalWhole returns the whole entry holding version when it can take
// an external copy as is. An exact-version entry that cannot (CPU texture or
// a different extent) is evicted so recreation never leaves a duplicate
// (key, version) behind.
func (c *Context) exactExternalWhole(key, version uint64, extent webgpu.Extent3D) *imageEntry {
	for e := c.cache.entries[key]; e != nil; e = e.next {
		if e.version != version {
			continue
		}
		if e.externalUploadable && e.extent == extent {
			return e
		}
		c.evictImage(e)
		return nil
	}
	return nil
}

// reusableExternalWhole returns an entry of another version whose texture can
// be overwritten in place.
func (c *Context) reusableExternalWhole(key uint64, extent webgpu.Extent3D) *imageEntry {
	for e := c.cache.entries[key]; e != nil; e = e.next {
		if e.externalUploadable && e.extent == extent {
			return e
		}
	}
	return nil
}

// evictWholeKey releases every whole-image entry of key.
func (c *Context) evictWholeKey(key uint64) {
	for e := c.cache.entries[key]; e != nil; e = c.cache.entries[key] {
		c.evictImage(e)
	}
}

// evictOtherWholeEntries releases every whole-image entry of key except keep,
// which holds the version being preuploaded.
func (c *Context) evictOtherWholeEntries(key uint64, keep *imageEntry) {
	for e := c.cache.entries[key]; e != nil; {
		next := e.next
		if e != keep {
			c.evictImage(e)
		}
		e = next
	}
}

// takeSupersededTiled returns one tiled set of key other than skip to donate
// its tiles and evicts every other one.
func (c *Context) takeSupersededTiled(key uint64, skip *tiledImage) *tiledImage {
	var donor *tiledImage
	for t := c.cache.tiled[key]; t != nil; {
		next := t.next
		switch {
		case t == skip:
		case donor == nil:
			donor = t
		default:
			c.evictTiled(t)
		}
		t = next
	}
	return donor
}

type externalTilePlan struct {
	index          int
	x0, y0, x1, y1 int
}

func externalTileAxis(dim, step, index int) (int, int) {
	content0 := index * step
	content1 := min(content0+step, dim)
	return max(0, content0-1), min(dim, content1+1)
}

func planExternalTiles(w, h, tileCap int) ([]externalTilePlan, int, int, uint64, error) {
	if tileCap < minTileDimension {
		return nil, 0, 0, 0, fmt.Errorf("gpu: device maxTextureDimension2D is too small to tile %dx%d image", w, h)
	}
	step := tileCap - 2
	cols, rows := (w+step-1)/step, (h+step-1)/step
	plans := make([]externalTilePlan, 0, cols*rows)
	var totalBytes uint64
	for cy := range rows {
		for cx := range cols {
			x0, x1 := externalTileAxis(w, step, cx)
			y0, y1 := externalTileAxis(h, step, cy)
			bytes := uint64(x1-x0) * uint64(y1-y0) * 4
			totalBytes += bytes
			plans = append(plans, externalTilePlan{index: cy*cols + cx, x0: x0, y0: y0, x1: x1, y1: y1})
		}
	}
	return plans, step, cols, totalBytes, nil
}

func (c *Context) preuploadExternalTiled(key, version uint64, info webgpu.ExternalBitmapInfo, colorSpace webgpu.SurfaceColorSpace, uploader webgpu.ExternalBitmapUploader, devMax int) error {
	w, h := int(info.Width), int(info.Height)
	plans, step, cols, totalBytes, err := planExternalTiles(w, h, min(devMax, maxImageTileCap))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrExternalImageNeedsFallback, err)
	}
	if totalBytes > c.cache.budget {
		return fmt.Errorf("%w: tiled external image needs %d bytes, budget is %d", ErrExternalImageNeedsFallback, totalBytes, c.cache.budget)
	}
	rows := (h + step - 1) / step
	active := &tiledImage{
		key: key, version: version, srcW: w, srcH: h, step: step,
		cols: cols, rows: rows, tiles: make(map[int]*imageEntry, len(plans)),
	}
	c.linkTiled(active)
	c.evictWholeKey(key)
	reusable := c.takeSupersededTiled(key, active)
	ok := false
	defer func() {
		if !ok {
			c.evictTiled(active)
			if reusable != nil {
				c.evictTiled(reusable)
			}
		}
	}()
	for _, plan := range plans {
		extent := webgpu.Extent3D{Width: uint32(plan.x1 - plan.x0), Height: uint32(plan.y1 - plan.y0), DepthOrArrayLayers: 1}
		e := c.takeExternalTile(reusable, active, plan.index, extent)
		if e == nil {
			e, err = c.makeImage(key, extent, int32(plan.index), active, true)
			if err != nil {
				return err
			}
			active.tiles[plan.index] = e
		}
		src := webgpu.ExternalBitmapCopy{
			Bitmap: info.Bitmap, Origin: webgpu.Origin3D{X: uint32(plan.x0), Y: uint32(plan.y0)},
			ColorSpace: colorSpace, Premultiply: true,
		}
		if err = uploader.UploadExternalBitmap(src, e.texture, webgpu.Origin3D{}, extent); err != nil {
			return fmt.Errorf("gpu: external image tile %d upload: %w", plan.index, err)
		}
		e.version, e.lastUsed = version, c.cache.frame
		c.cache.lru.MoveToFront(e.elem)
		c.stats.ImageUploads++
		c.stats.ImageBytes += e.bytes
	}
	ok = true
	if reusable != nil {
		c.evictTiled(reusable)
	}
	return nil
}

func (c *Context) takeExternalTile(reusable, active *tiledImage, index int, extent webgpu.Extent3D) *imageEntry {
	if reusable == nil {
		return nil
	}
	e := reusable.tiles[index]
	if e == nil || e.extent != extent || !e.externalUploadable {
		return nil
	}
	c.detachTileEntry(e)
	e.owner = active
	active.tiles[index] = e
	return e
}
