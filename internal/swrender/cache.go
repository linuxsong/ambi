package swrender

import (
	"cmp"
	"errors"
	"fmt"
	"image"
	"maps"
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
)

const (
	cacheEntryOverhead = 64

	maxRenderDim    = 16384
	maxRenderPixels = 64_000_000
	maxGlyphDim     = 4096
	maxImageDim     = 8192
	maxLayerTexture = 8192
	layerPadding    = 1
	maxLayerCoord   = 1 << 24

	defaultMaxGlyphEntries  = 2048
	defaultMaxGlyphBytes    = 8 << 20
	defaultMaxMaskEntries   = 1024
	defaultMaxMaskBytes     = 2 << 20
	defaultMaxImageEntries  = 256
	defaultMaxImageBytes    = 32 << 20
	defaultMaxPooledLayers  = 8
	defaultMaxPooledPixels  = 4_194_304
	defaultMaxBandBucketCap = 2048
	defaultMaxFrameBands    = 4_000_000
	defaultMaxFrameLayers   = 64_000_000
	defaultMaxLayerDepth    = 64
	defaultMaxFrameLoad     = 64 << 20
	defaultMaxFrameClips    = 1 << 20

	bandHeight        = 64
	parallelMinPixels = 262_144
)

type cacheMeta struct {
	lastFrame  uint64
	lastUseSeq uint64
	bytes      int
}

type cachedGlyph struct {
	meta    cacheMeta
	empty   bool
	w, h    int
	offsetX int
	offsetY int
	pix     []byte
}

type cachedMask struct {
	meta cacheMeta
	w, h int
	pix  []byte
}

type imageCacheKey struct {
	key     uint64
	version uint64
}

type cachedImage struct {
	meta cacheMeta
	w, h int
	pix  []byte
}

type lruCandidate[K comparable] struct {
	key        K
	lastFrame  uint64
	lastUseSeq uint64
	bytes      int
}

func (r *Renderer) nextUseSeq() uint64 {
	r.useSeq++
	return r.useSeq
}

func (r *Renderer) chargeFrameLoad(fp *framePlan, cost int64) error {
	if cost < 0 || fp.frameLoadBytes > r.maxFrameLoadBytes-cost {
		return fmt.Errorf("swrender: frame load bytes exceed limit %d", r.maxFrameLoadBytes)
	}
	fp.frameLoadBytes += cost
	return nil
}

func (r *Renderer) resolveGlyph(fp *framePlan, key scene.GlyphKey, raster scene.GlyphRasterizer) (cachedGlyph, error) {
	if key.Size != key.Size {
		// NaN keys can never be looked up or deleted in Go maps.
		return cachedGlyph{empty: true}, nil
	}
	if e, ok := r.glyphs[key]; ok {
		e.meta.lastFrame = r.frame
		e.meta.lastUseSeq = r.nextUseSeq()
		r.glyphs[key] = e
		return e, nil
	}
	if raster == nil {
		return cachedGlyph{}, errors.New("swrender: nil GlyphRasterizer for non-empty glyphs")
	}
	mask, ox, oy, ok := raster.RasterizeGlyph(key)
	if !ok || mask == nil || mask.Rect.Dx() <= 0 || mask.Rect.Dy() <= 0 ||
		mask.Rect.Dx() > maxGlyphDim || mask.Rect.Dy() > maxGlyphDim {
		return r.storeEmptyGlyph(fp, key)
	}
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	cost := int64(cacheEntryOverhead) + int64(w)*int64(h)
	if fp.frameLoadBytes > r.maxFrameLoadBytes-cost {
		return cachedGlyph{}, fmt.Errorf("swrender: frame load bytes exceed limit %d", r.maxFrameLoadBytes)
	}
	pix, err := copyAlphaCompact(mask, w, h)
	if err != nil {
		return cachedGlyph{}, err
	}
	fp.frameLoadBytes += cost
	e := cachedGlyph{
		meta: cacheMeta{
			lastFrame:  r.frame,
			lastUseSeq: r.nextUseSeq(),
			bytes:      int(cost),
		},
		w:       w,
		h:       h,
		offsetX: ox,
		offsetY: oy,
		pix:     pix,
	}
	r.glyphs[key] = e
	r.glyphBytes += int(cost)
	if len(r.glyphs) > r.glyphPeak {
		r.glyphPeak = len(r.glyphs)
	}
	return e, nil
}

func (r *Renderer) storeEmptyGlyph(fp *framePlan, key scene.GlyphKey) (cachedGlyph, error) {
	if err := r.chargeFrameLoad(fp, cacheEntryOverhead); err != nil {
		return cachedGlyph{}, err
	}
	e := cachedGlyph{
		meta: cacheMeta{
			lastFrame:  r.frame,
			lastUseSeq: r.nextUseSeq(),
			bytes:      cacheEntryOverhead,
		},
		empty: true,
	}
	r.glyphs[key] = e
	r.glyphBytes += cacheEntryOverhead
	if len(r.glyphs) > r.glyphPeak {
		r.glyphPeak = len(r.glyphs)
	}
	return e, nil
}

func (r *Renderer) resolveMask(fp *framePlan, key uint64, src *image.Alpha) (cachedMask, bool, error) {
	if e, ok := r.masks[key]; ok {
		e.meta.lastFrame = r.frame
		e.meta.lastUseSeq = r.nextUseSeq()
		r.masks[key] = e
		return e, true, nil
	}
	if src == nil {
		return cachedMask{}, false, fmt.Errorf("swrender: mask key %#x is not cached and has no pixels", key)
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 {
		return cachedMask{}, false, nil
	}
	if w > scene.MaskSize || h > scene.MaskSize {
		return cachedMask{}, false, fmt.Errorf("swrender: mask key %#x is %dx%d, larger than %d", key, w, h, scene.MaskSize)
	}
	cost := int64(cacheEntryOverhead) + int64(w)*int64(h)
	if fp.frameLoadBytes > r.maxFrameLoadBytes-cost {
		return cachedMask{}, false, fmt.Errorf("swrender: frame load bytes exceed limit %d", r.maxFrameLoadBytes)
	}
	pix, err := copyAlphaCompact(src, w, h)
	if err != nil {
		return cachedMask{}, false, err
	}
	fp.frameLoadBytes += cost
	e := cachedMask{
		meta: cacheMeta{
			lastFrame:  r.frame,
			lastUseSeq: r.nextUseSeq(),
			bytes:      int(cost),
		},
		w:   w,
		h:   h,
		pix: pix,
	}
	r.masks[key] = e
	r.maskBytes += int(cost)
	if len(r.masks) > r.maskPeak {
		r.maskPeak = len(r.masks)
	}
	return e, true, nil
}

func (r *Renderer) resolveImage(fp *framePlan, img *scene.Image) (cachedImage, error) {
	ck := imageCacheKey{key: img.Key, version: img.Version}
	if e, ok := r.images[ck]; ok {
		e.meta.lastFrame = r.frame
		e.meta.lastUseSeq = r.nextUseSeq()
		r.images[ck] = e
		return e, nil
	}
	src := img.Src
	if src == nil {
		return cachedImage{}, fmt.Errorf("swrender: image key %#x version %d is not cached and has no pixels", img.Key, img.Version)
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 || w > maxImageDim || h > maxImageDim {
		return cachedImage{}, fmt.Errorf("swrender: image key %#x has invalid size %dx%d", img.Key, w, h)
	}
	cost := int64(cacheEntryOverhead) + int64(w)*int64(h)*4
	if fp.frameLoadBytes > r.maxFrameLoadBytes-cost {
		return cachedImage{}, fmt.Errorf("swrender: frame load bytes exceed limit %d", r.maxFrameLoadBytes)
	}
	pix, err := copyRGBACompact(src, w, h)
	if err != nil {
		return cachedImage{}, err
	}
	fp.frameLoadBytes += cost
	e := cachedImage{
		meta: cacheMeta{
			lastFrame:  r.frame,
			lastUseSeq: r.nextUseSeq(),
			bytes:      int(cost),
		},
		w:   w,
		h:   h,
		pix: pix,
	}
	r.images[ck] = e
	r.imageBytes += int(cost)
	if len(r.images) > r.imagePeak {
		r.imagePeak = len(r.images)
	}
	return e, nil
}

func validateCompactBuffer(pixLen, start, stride, rowBytes, h int) bool {
	if start < 0 || start > pixLen || stride < rowBytes || h <= 0 || rowBytes <= 0 {
		return false
	}
	avail := pixLen - start
	if avail < rowBytes {
		return false
	}
	return h == 1 || stride <= (avail-rowBytes)/(h-1)
}

func copyAlphaCompact(src *image.Alpha, w, h int) ([]byte, error) {
	start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y)
	if !validateCompactBuffer(len(src.Pix), start, src.Stride, w, h) {
		return nil, errors.New("swrender: malformed image.Alpha pixel buffer")
	}
	out := make([]byte, w*h)
	for row := range h {
		off := start + row*src.Stride
		copy(out[row*w:(row+1)*w], src.Pix[off:off+w])
	}
	return out, nil
}

func copyRGBACompact(src *image.RGBA, w, h int) ([]byte, error) {
	rowBytes := w * 4
	start := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y)
	if !validateCompactBuffer(len(src.Pix), start, src.Stride, rowBytes, h) {
		return nil, errors.New("swrender: malformed image.RGBA pixel buffer")
	}
	out := make([]byte, rowBytes*h)
	for row := range h {
		off := start + row*src.Stride
		copy(out[row*rowBytes:(row+1)*rowBytes], src.Pix[off:off+rowBytes])
	}
	return out, nil
}

func trimLRUCache[K comparable, V any](
	m map[K]V,
	curFrame uint64,
	totalBytes, maxEntries, maxBytes, peak int,
	metaOf func(V) cacheMeta,
) (map[K]V, int, int) {
	overCap := len(m) > maxEntries || totalBytes > maxBytes
	needsRebuild := peak > 2*maxEntries
	if !overCap && !needsRebuild {
		return m, totalBytes, peak
	}
	if overCap {
		cands := make([]lruCandidate[K], 0, len(m))
		for k, v := range m {
			meta := metaOf(v)
			cands = append(cands, lruCandidate[K]{
				key:        k,
				lastFrame:  meta.lastFrame,
				lastUseSeq: meta.lastUseSeq,
				bytes:      meta.bytes,
			})
		}
		// Evict entries from earlier frames first, then earliest within the
		// current frame, each in strictly ascending lastUseSeq order.
		slices.SortFunc(cands, func(a, b lruCandidate[K]) int {
			aCur := 0
			if a.lastFrame == curFrame {
				aCur = 1
			}
			bCur := 0
			if b.lastFrame == curFrame {
				bCur = 1
			}
			return cmp.Or(cmp.Compare(aCur, bCur), cmp.Compare(a.lastUseSeq, b.lastUseSeq))
		})
		for _, c := range cands {
			if len(m) <= maxEntries && totalBytes <= maxBytes {
				break
			}
			delete(m, c.key)
			totalBytes -= c.bytes
		}
	}
	if needsRebuild {
		rebuilt := make(map[K]V, len(m))
		maps.Copy(rebuilt, m)
		m = rebuilt
	}
	return m, totalBytes, len(m)
}

func (r *Renderer) trimCaches() {
	r.glyphs, r.glyphBytes, r.glyphPeak = trimLRUCache(
		r.glyphs, r.frame, r.glyphBytes, r.maxGlyphEntries, r.maxGlyphBytes, r.glyphPeak,
		func(v cachedGlyph) cacheMeta { return v.meta },
	)
	r.masks, r.maskBytes, r.maskPeak = trimLRUCache(
		r.masks, r.frame, r.maskBytes, r.maxMaskEntries, r.maxMaskBytes, r.maskPeak,
		func(v cachedMask) cacheMeta { return v.meta },
	)
	r.images, r.imageBytes, r.imagePeak = trimLRUCache(
		r.images, r.frame, r.imageBytes, r.maxImageEntries, r.maxImageBytes, r.imagePeak,
		func(v cachedImage) cacheMeta { return v.meta },
	)
}

// ReleaseImages drops all cached versions matching any key in keys.
func (r *Renderer) ReleaseImages(keys []uint64) {
	if r == nil || len(keys) == 0 || len(r.images) == 0 {
		return
	}
	if len(keys) == 1 {
		target := keys[0]
		for k, v := range r.images {
			if k.key == target {
				r.imageBytes -= v.meta.bytes
				delete(r.images, k)
			}
		}
		return
	}
	drop := make(map[uint64]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}
	for k, v := range r.images {
		if _, ok := drop[k.key]; ok {
			r.imageBytes -= v.meta.bytes
			delete(r.images, k)
		}
	}
}

func (r *Renderer) acquireLayer(w, h int) *image.RGBA {
	need := w * h * 4
	bestIdx := -1
	bestCap := 0
	for i, buf := range r.layerPool {
		c := cap(buf.Pix)
		if c < need {
			continue
		}
		if bestIdx < 0 || c < bestCap {
			bestIdx = i
			bestCap = c
		}
	}
	if bestIdx >= 0 {
		last := len(r.layerPool) - 1
		buf := r.layerPool[bestIdx]
		r.layerPool[bestIdx] = r.layerPool[last]
		r.layerPool[last] = nil
		r.layerPool = r.layerPool[:last]
		pix := buf.Pix[:need]
		clear(pix)
		buf.Pix = pix
		buf.Stride = w * 4
		buf.Rect = image.Rect(0, 0, w, h)
		return buf
	}
	return image.NewRGBA(image.Rect(0, 0, w, h))
}

func (r *Renderer) releaseLayer(buf *image.RGBA) {
	if buf == nil {
		return
	}
	if cap(buf.Pix)/4 > r.maxPooledLayerPixels || len(r.layerPool) >= r.maxPooledLayers {
		return
	}
	r.layerPool = append(r.layerPool, buf)
}
