// Package swrender implements a pure-Go approximate CPU software rasterizer
// consuming scene.Scene display lists without CGO, purego, or GPU drivers.
package swrender

import (
	"errors"
	"fmt"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/scene"
)

// Renderer rasterizes scene.Scene display lists on the CPU into premultiplied
// image.RGBA targets. It has single-thread ownership matching gpu.Context.
type Renderer struct {
	frame  uint64
	useSeq uint64
	erfLUT [erfLUTSize]float32

	glyphs     map[scene.GlyphKey]cachedGlyph
	glyphBytes int
	glyphPeak  int
	masks      map[uint64]cachedMask
	maskBytes  int
	maskPeak   int
	images     map[imageCacheKey]cachedImage
	imageBytes int
	imagePeak  int

	layerPool   []*image.RGBA
	bandBuckets [][]bandRef

	maxGlyphEntries      int
	maxGlyphBytes        int
	maxMaskEntries       int
	maxMaskBytes         int
	maxImageEntries      int
	maxImageBytes        int
	maxPooledLayers      int
	maxPooledLayerPixels int
	maxBandBucketCap     int
	maxFrameBandItems    int
	maxFrameLayerPixels  int64
	maxLayerDepth        int
	maxFrameLoadBytes    int64
}

type itemKind uint8

const (
	itemQuad itemKind = iota
	itemGlyph
	itemMask
	itemGradMask
)

type bandRef struct {
	kind  itemKind
	index uint32
}

type framePlan struct {
	clips          []compiledClipMask
	quads          []compiledQuad
	coverages      []compiledCoverage
	gradMasks      []compiledGradMask
	frameLoadBytes int64
	bandItemCount  int
}

type bandScratch struct {
	xBuf         []float64
	shadowCoarse []float32
}

const erfLUTSize = 256

// New creates a Renderer with default cache and per-frame safety limits.
func New() *Renderer {
	r := &Renderer{
		glyphs:               make(map[scene.GlyphKey]cachedGlyph),
		masks:                make(map[uint64]cachedMask),
		images:               make(map[imageCacheKey]cachedImage),
		maxGlyphEntries:      defaultMaxGlyphEntries,
		maxGlyphBytes:        defaultMaxGlyphBytes,
		maxMaskEntries:       defaultMaxMaskEntries,
		maxMaskBytes:         defaultMaxMaskBytes,
		maxImageEntries:      defaultMaxImageEntries,
		maxImageBytes:        defaultMaxImageBytes,
		maxPooledLayers:      defaultMaxPooledLayers,
		maxPooledLayerPixels: defaultMaxPooledPixels,
		maxBandBucketCap:     defaultMaxBandBucketCap,
		maxFrameBandItems:    defaultMaxFrameBands,
		maxFrameLayerPixels:  defaultMaxFrameLayers,
		maxLayerDepth:        defaultMaxLayerDepth,
		maxFrameLoadBytes:    defaultMaxFrameLoad,
	}
	initErfLUT(&r.erfLUT)
	return r
}

func initErfLUT(lut *[erfLUTSize]float32) {
	const maxArg = 4.0
	for i := range erfLUTSize {
		x := maxArg * float64(i) / float64(erfLUTSize-1)
		lut[i] = float32(math.Erf(x))
	}
}

// Reset drops all cached glyphs, masks, images, pooled layers, and band scratch
// while keeping the immutable erf lookup table and limit configuration.
func (r *Renderer) Reset() {
	if r == nil {
		return
	}
	r.glyphs = make(map[scene.GlyphKey]cachedGlyph)
	r.glyphBytes, r.glyphPeak = 0, 0
	r.masks = make(map[uint64]cachedMask)
	r.maskBytes, r.maskPeak = 0, 0
	r.images = make(map[imageCacheKey]cachedImage)
	r.imageBytes, r.imagePeak = 0, 0
	r.layerPool = nil
	r.bandBuckets = nil
}

// RenderImage validates and rasterizes sc into a newly allocated premultiplied
// sc.Width x sc.Height image.RGBA.
func (r *Renderer) RenderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error) {
	if r == nil {
		return nil, errors.New("swrender: nil Renderer")
	}
	if err := validateScene(sc, raster); err != nil {
		return nil, err
	}
	r.frame++
	fp := &framePlan{}
	defer r.trimCaches()

	w, h := sc.Width, sc.Height
	bandCount := (h + bandHeight - 1) / bandHeight
	r.resetBandBuckets(bandCount)
	if err := r.prepareMainPass(fp, sc, raster, w, h, bandCount); err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	r.renderBands(dst, sc.Clear, fp, r.bandBuckets[:bandCount])
	return dst, nil
}

func validateScene(sc *scene.Scene, raster scene.GlyphRasterizer) error {
	if sc == nil {
		return errors.New("swrender: nil scene")
	}
	w, h := sc.Width, sc.Height
	if w <= 0 || h <= 0 || w > maxRenderDim || h > maxRenderDim || int64(w)*int64(h) > maxRenderPixels {
		return fmt.Errorf("swrender: invalid render dimensions %dx%d", w, h)
	}
	if err := validateClipMasks(sc.ClipMasks); err != nil {
		return err
	}
	return validateCommands(sc, raster)
}

func validateClipMasks(masks []scene.ClipMask) error {
	if len(masks) == 0 {
		return nil
	}
	var depthBuf [64]int
	var depths []int
	if len(masks) <= len(depthBuf) {
		depths = depthBuf[:len(masks)]
	} else {
		depths = make([]int, len(masks))
	}
	for i, m := range masks {
		if m.Parent < -1 || m.Parent >= int32(i) {
			return fmt.Errorf("swrender: clip mask %d has invalid parent %d", i, m.Parent)
		}
		d := 1
		if m.Parent >= 0 {
			d = depths[m.Parent] + 1
		}
		if d > scene.MaxClipMaskDepth {
			return fmt.Errorf("swrender: clip mask %d depth %d exceeds %d", i, d, scene.MaxClipMaskDepth)
		}
		depths[i] = d
	}
	return nil
}

func validateCommands(sc *scene.Scene, raster scene.GlyphRasterizer) error {
	var openBuf [16]int
	open := openBuf[:0]
	lastLayer := -1
	for i, cmd := range sc.Cmds {
		if err := validateOneCmd(sc, raster, i, cmd, &open, &lastLayer); err != nil {
			return err
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("swrender: scene has %d unended layers", len(open))
	}
	return nil
}

func validateOneCmd(sc *scene.Scene, raster scene.GlyphRasterizer, idx int, cmd scene.Cmd, open *[]int, lastLayer *int) error {
	switch cmd.Kind {
	case scene.CmdClip:
		if cmd.Start < 0 || cmd.Start >= len(sc.Clips) {
			return fmt.Errorf("swrender: cmd %d clip index %d out of range", idx, cmd.Start)
		}
		if mi := sc.Clips[cmd.Start].MaskIndex; mi < -1 || int(mi) >= len(sc.ClipMasks) {
			return fmt.Errorf("swrender: cmd %d clip mask index %d out of range", idx, mi)
		}
		return nil
	case scene.CmdLayer:
		if cmd.Start <= *lastLayer || cmd.Start >= len(sc.Layers) {
			return fmt.Errorf("swrender: cmd %d layer index %d out of order or range", idx, cmd.Start)
		}
		if k := sc.Layers[cmd.Start].TransformPlusOne; uint64(k) > uint64(len(sc.LayerTransforms)) {
			return fmt.Errorf("swrender: layer %d transform index %d out of range", cmd.Start, int64(k)-1)
		}
		*lastLayer = cmd.Start
		*open = append(*open, cmd.Start)
		return nil
	case scene.CmdLayerEnd:
		if len(*open) == 0 || (*open)[len(*open)-1] != cmd.Start {
			return fmt.Errorf("swrender: cmd %d end of layer %d does not match open stack", idx, cmd.Start)
		}
		*open = (*open)[:len(*open)-1]
		return nil
	default:
		return validateDrawRange(sc, raster, idx, cmd)
	}
}

func validateDrawRange(sc *scene.Scene, raster scene.GlyphRasterizer, idx int, cmd scene.Cmd) error {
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
	default:
		return fmt.Errorf("swrender: cmd %d unknown kind %d", idx, cmd.Kind)
	}
	if cmd.Start < 0 || cmd.End < cmd.Start || cmd.End > n {
		return fmt.Errorf("swrender: cmd %d range [%d,%d) out of bounds (%d)", idx, cmd.Start, cmd.End, n)
	}
	if cmd.Kind == scene.CmdGlyphs && cmd.End > cmd.Start && raster == nil {
		return errors.New("swrender: scene has glyphs but nil GlyphRasterizer")
	}
	if cmd.Kind == scene.CmdImages {
		for i := cmd.Start; i < cmd.End; i++ {
			if sc.Images[i].Filter > scene.FilterNearest {
				return fmt.Errorf("swrender: image %d has invalid filter %d", i, sc.Images[i].Filter)
			}
		}
	}
	return nil
}

func (r *Renderer) compileClipChain(fp *framePlan, sc *scene.Scene, maskIdx int32, dx, dy float32) int32 {
	if maskIdx < 0 {
		return -1
	}
	var raw [scene.MaxClipMaskDepth]int32
	n := 0
	for idx := maskIdx; idx >= 0 && n < len(raw); idx = sc.ClipMasks[idx].Parent {
		raw[n] = idx
		n++
	}
	parent := int32(-1)
	for k := n - 1; k >= 0; k-- {
		cm := newCompiledClipMask(sc.ClipMasks[raw[k]], dx, dy, parent)
		parent = int32(len(fp.clips))
		fp.clips = append(fp.clips, cm)
	}
	return parent
}

func (r *Renderer) resetBandBuckets(bandCount int) {
	if cap(r.bandBuckets) < bandCount {
		r.bandBuckets = make([][]bandRef, bandCount)
		return
	}
	r.bandBuckets = r.bandBuckets[:bandCount]
	for i := range bandCount {
		if cap(r.bandBuckets[i]) > r.maxBandBucketCap {
			r.bandBuckets[i] = nil
		} else {
			r.bandBuckets[i] = r.bandBuckets[i][:0]
		}
	}
}

func (r *Renderer) addBandItem(fp *framePlan, buckets [][]bandRef, ref bandRef, rect intRect) error {
	if rect.empty() {
		return nil
	}
	b0 := rect.y0 / bandHeight
	b1 := (rect.y1 - 1) / bandHeight
	if b0 < 0 {
		b0 = 0
	}
	if b1 >= len(buckets) {
		b1 = len(buckets) - 1
	}
	for b := b0; b <= b1; b++ {
		if fp.bandItemCount >= r.maxFrameBandItems {
			return fmt.Errorf("swrender: frame band items exceed limit %d", r.maxFrameBandItems)
		}
		buckets[b] = append(buckets[b], ref)
		fp.bandItemCount++
	}
	return nil
}

func (r *Renderer) prepareMainPass(fp *framePlan, sc *scene.Scene, raster scene.GlyphRasterizer, w, h, bandCount int) error {
	bucketizer, _ := raster.(scene.GlyphToneBucketizer)
	scissor := intRect{x0: 0, y0: 0, x1: w, y1: h}
	clipHead := int32(-1)
	buckets := r.bandBuckets[:bandCount]
	for _, cmd := range sc.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			cl := sc.Clips[cmd.Start]
			scissor = computeScissor(cl.Rect, w, h)
			clipHead = r.compileClipChain(fp, sc, cl.MaskIndex, 0, 0)
		case scene.CmdQuads:
			if err := r.enqueueQuads(fp, buckets, sc, cmd, 0, 0, scissor, clipHead); err != nil {
				return err
			}
		case scene.CmdGlyphs:
			if err := r.enqueueGlyphs(fp, buckets, sc, cmd, raster, bucketizer, 0, 0, scissor, clipHead); err != nil {
				return err
			}
		case scene.CmdMasks:
			if err := r.enqueueMasks(fp, buckets, sc, cmd, 0, 0, scissor, clipHead); err != nil {
				return err
			}
		case scene.CmdGradMasks:
			if err := r.enqueueGradMasks(fp, buckets, sc, cmd, 0, 0, scissor, clipHead); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) enqueueQuads(fp *framePlan, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, dx, dy float32, scissor intRect, clipHead int32) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cq, rect, ok := compileQuad(sc, i, dx, dy, scissor, clipHead, fp.clips)
		if !ok {
			continue
		}
		idx := uint32(len(fp.quads))
		fp.quads = append(fp.quads, cq)
		if err := r.addBandItem(fp, buckets, bandRef{kind: itemQuad, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueGlyphs(fp *framePlan, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, raster scene.GlyphRasterizer, bucketizer scene.GlyphToneBucketizer, dx, dy float32, scissor intRect, clipHead int32) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cg, rect, ok, err := compileGlyph(r, fp, &sc.Glyphs[i], raster, bucketizer, dx, dy, scissor, clipHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.coverages))
		fp.coverages = append(fp.coverages, cg)
		if err := r.addBandItem(fp, buckets, bandRef{kind: itemGlyph, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueMasks(fp *framePlan, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, dx, dy float32, scissor intRect, clipHead int32) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cm, rect, ok, err := compileMask(r, fp, &sc.Masks[i], dx, dy, scissor, clipHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.coverages))
		fp.coverages = append(fp.coverages, cm)
		if err := r.addBandItem(fp, buckets, bandRef{kind: itemMask, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueGradMasks(fp *framePlan, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, dx, dy float32, scissor intRect, clipHead int32) error {
	for i := cmd.Start; i < cmd.End; i++ {
		gm, rect, ok, err := compileGradMask(r, fp, &sc.GradMasks[i], dx, dy, scissor, clipHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.gradMasks))
		fp.gradMasks = append(fp.gradMasks, gm)
		if err := r.addBandItem(fp, buckets, bandRef{kind: itemGradMask, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderBands(dst *image.RGBA, clearColor scene.Color, fp *framePlan, buckets [][]bandRef) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	cr, cg, cb, ca := straightToPM8(clearColor)
	bandCount := len(buckets)
	procs := runtime.GOMAXPROCS(0)
	if w*h < parallelMinPixels || procs <= 1 || runtime.GOOS == "js" || bandCount <= 1 {
		var ws bandScratch
		for b := range bandCount {
			r.rasterBand(dst, b, h, cr, cg, cb, ca, fp, buckets[b], &ws)
		}
		return
	}
	workers := min(procs, bandCount)
	var next atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			var ws bandScratch
			for {
				b := int(next.Add(1) - 1)
				if b >= bandCount {
					return
				}
				r.rasterBand(dst, b, h, cr, cg, cb, ca, fp, buckets[b], &ws)
			}
		}()
	}
	wg.Wait()
}

func (r *Renderer) rasterBand(dst *image.RGBA, band, h int, cr, cg, cb, ca uint8, fp *framePlan, refs []bandRef, _ *bandScratch) {
	y0 := band * bandHeight
	y1 := min(y0+bandHeight, h)
	fillBandClear(dst, y0, y1, cr, cg, cb, ca)
	for _, ref := range refs {
		switch ref.kind {
		case itemQuad:
			rasterQuad(dst, &fp.quads[ref.index], fp.clips, y0, y1)
		case itemGlyph, itemMask:
			rasterCoverage(dst, &fp.coverages[ref.index], fp.clips, y0, y1)
		case itemGradMask:
			rasterGradMask(dst, &fp.gradMasks[ref.index], fp.clips, y0, y1)
		}
	}
}
