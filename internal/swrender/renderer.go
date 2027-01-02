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
	maxFrameClips        int
}

type itemKind uint8

const (
	itemQuad itemKind = iota
	itemGlyph
	itemMask
	itemGradMask
	itemShadow
	itemImage
	itemLayer
)

type bandRef struct {
	kind  itemKind
	index uint32
}

type layerContext struct {
	isMain   bool
	layerIdx int
	plan     layerPlan
	buf      *image.RGBA
	pixels   int64
	dx, dy   float32
	scissor  intRect
	maskHead int32
	refs     []bandRef
	hasDrawn bool
}

type clipCacheKey struct {
	maskIdx int32
	dx, dy  float32
}

type framePlan struct {
	clips             []compiledClipMask
	clipCache         map[clipCacheKey]int32
	quads             []compiledQuad
	coverages         []compiledCoverage
	gradMasks         []compiledGradMask
	shadows           []compiledShadow
	images            []compiledImage
	layers            []compiledLayer
	topLayers         []*image.RGBA
	openStack         []*layerContext
	activeLayerPixels int64
	frameLoadBytes    int64
	bandItemCount     int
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
		maxFrameClips:        defaultMaxFrameClips,
	}
	initErfLUT(&r.erfLUT)
	return r
}

func initErfLUT(lut *[erfLUTSize]float32) {
	const maxArg = erfLUTMaxArg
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
	defer r.cleanupFrame(fp)

	w, h := sc.Width, sc.Height
	bandCount := (h + bandHeight - 1) / bandHeight
	r.resetBandBuckets(bandCount)
	if err := r.prepareScene(fp, sc, raster, w, h, bandCount); err != nil {
		return nil, err
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	r.renderBands(dst, sc.Clear, true, fp, r.bandBuckets[:bandCount])
	return dst, nil
}

func (r *Renderer) cleanupFrame(fp *framePlan) {
	for _, lc := range fp.openStack {
		if lc != nil && lc.buf != nil {
			r.releaseLayer(lc.buf)
			fp.activeLayerPixels -= lc.pixels
			lc.buf = nil
		}
	}
	for _, buf := range fp.topLayers {
		r.releaseLayer(buf)
	}
	fp.openStack = nil
	fp.topLayers = nil
	r.trimCaches()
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

func (r *Renderer) compileClipChain(fp *framePlan, sc *scene.Scene, maskIdx int32, dx, dy float32) (int32, error) {
	if maskIdx < 0 {
		return -1, nil
	}
	if fp.clipCache == nil {
		fp.clipCache = make(map[clipCacheKey]int32)
	}
	parent := int32(-1)
	var raw [scene.MaxClipMaskDepth]int32
	n := 0
	for idx := maskIdx; idx >= 0 && n < len(raw); idx = sc.ClipMasks[idx].Parent {
		if cached, ok := fp.clipCache[clipCacheKey{maskIdx: idx, dx: dx, dy: dy}]; ok {
			parent = cached
			break
		}
		raw[n] = idx
		n++
	}
	for k := n - 1; k >= 0; k-- {
		if len(fp.clips) >= r.maxFrameClips {
			return -1, fmt.Errorf("swrender: frame clip masks exceed limit %d", r.maxFrameClips)
		}
		cm := newCompiledClipMask(sc.ClipMasks[raw[k]], dx, dy, parent)
		parent = int32(len(fp.clips))
		fp.clips = append(fp.clips, cm)
		fp.clipCache[clipCacheKey{maskIdx: raw[k], dx: dx, dy: dy}] = parent
	}
	return parent, nil
}

func (r *Renderer) resetBandBuckets(bandCount int) {
	if cap(r.bandBuckets) < bandCount {
		r.bandBuckets = make([][]bandRef, bandCount)
		return
	}
	if bandCount < len(r.bandBuckets) {
		clear(r.bandBuckets[bandCount:])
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
	b0 := max(rect.y0/bandHeight, 0)
	b1 := min((rect.y1-1)/bandHeight, len(buckets)-1)
	for b := b0; b <= b1; b++ {
		if fp.bandItemCount >= r.maxFrameBandItems {
			return fmt.Errorf("swrender: frame band items exceed limit %d", r.maxFrameBandItems)
		}
		buckets[b] = append(buckets[b], ref)
		fp.bandItemCount++
	}
	return nil
}

func (r *Renderer) emitTargetRef(fp *framePlan, target *layerContext, buckets [][]bandRef, ref bandRef, rect intRect) error {
	if rect.empty() {
		return nil
	}
	if target.isMain {
		return r.addBandItem(fp, buckets, ref, rect)
	}
	if fp.bandItemCount >= r.maxFrameBandItems {
		return fmt.Errorf("swrender: frame band items exceed limit %d", r.maxFrameBandItems)
	}
	target.refs = append(target.refs, ref)
	fp.bandItemCount++
	return nil
}

func (r *Renderer) prepareScene(fp *framePlan, sc *scene.Scene, raster scene.GlyphRasterizer, w, h, bandCount int) error {
	bucketizer, _ := raster.(scene.GlyphToneBucketizer)
	phaser, _ := raster.(scene.GlyphSubpixelPhaser)
	main := &layerContext{
		isMain:   true,
		layerIdx: -1,
		scissor:  intRect{x0: 0, y0: 0, x1: w, y1: h},
		maskHead: -1,
	}
	fp.openStack = []*layerContext{main}
	buckets := r.bandBuckets[:bandCount]
	hidden := 0
	for _, cmd := range sc.Cmds {
		if hidden > 0 {
			switch cmd.Kind {
			case scene.CmdLayer:
				hidden++
			case scene.CmdLayerEnd:
				hidden--
			default:
			}
			continue
		}
		if cmd.Kind == scene.CmdLayer {
			entered, err := r.enterLayer(fp, sc, cmd.Start)
			if err != nil {
				return err
			}
			if !entered {
				hidden = 1
			}
			continue
		}
		if cmd.Kind == scene.CmdLayerEnd {
			if err := r.leaveLayer(fp, sc, buckets); err != nil {
				return err
			}
			continue
		}
		top := fp.openStack[len(fp.openStack)-1]
		if err := r.prepareTargetCmd(fp, top, buckets, sc, cmd, raster, bucketizer, phaser); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) prepareTargetCmd(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, raster scene.GlyphRasterizer, bucketizer scene.GlyphToneBucketizer, phaser scene.GlyphSubpixelPhaser) error {
	switch cmd.Kind {
	case scene.CmdClip:
		cl := sc.Clips[cmd.Start]
		if top.isMain {
			top.scissor = computeScissor(cl.Rect, sc.Width, sc.Height)
		} else {
			shifted := scene.Rect{X: cl.Rect.X + top.dx, Y: cl.Rect.Y + top.dy, W: cl.Rect.W, H: cl.Rect.H}
			bounds := intRect{x0: top.plan.pad, y0: top.plan.pad, x1: top.plan.pad + top.plan.w, y1: top.plan.pad + top.plan.h}
			top.scissor = computeScissor(shifted, top.buf.Rect.Dx(), top.buf.Rect.Dy()).intersect(bounds)
		}
		maskHead, err := r.compileClipChain(fp, sc, cl.MaskIndex, top.dx, top.dy)
		if err != nil {
			return err
		}
		top.maskHead = maskHead
		return nil
	case scene.CmdQuads:
		return r.enqueueQuads(fp, top, buckets, sc, cmd)
	case scene.CmdGlyphs:
		return r.enqueueGlyphs(fp, top, buckets, sc, cmd, raster, bucketizer, phaser)
	case scene.CmdMasks:
		return r.enqueueMasks(fp, top, buckets, sc, cmd)
	case scene.CmdGradMasks:
		return r.enqueueGradMasks(fp, top, buckets, sc, cmd)
	case scene.CmdShadows:
		return r.enqueueShadows(fp, top, buckets, sc, cmd)
	case scene.CmdImages:
		return r.enqueueImages(fp, top, buckets, sc, cmd)
	case scene.CmdLayer, scene.CmdLayerEnd:
		// Handled by prepareScene before dispatching target commands.
		return nil
	}
	return nil
}

func sceneLayerTransform(sc *scene.Scene, idx int) *scene.LayerTransform {
	if k := sc.Layers[idx].TransformPlusOne; k != 0 {
		return &sc.LayerTransforms[k-1]
	}
	return nil
}

func (r *Renderer) enterLayer(fp *framePlan, sc *scene.Scene, layerIdx int) (bool, error) {
	pl, ok := layerRegion(&sc.Layers[layerIdx], sceneLayerTransform(sc, layerIdx))
	if !ok {
		return false, nil
	}
	// openStack includes the main target at index 0.
	if len(fp.openStack)-1 >= r.maxLayerDepth {
		return false, fmt.Errorf("swrender: layer nesting depth exceeds limit %d", r.maxLayerDepth)
	}
	bufW := pl.w + 2*pl.pad
	bufH := pl.h + 2*pl.pad
	pixels := int64(bufW) * int64(bufH)
	if fp.activeLayerPixels > r.maxFrameLayerPixels-pixels {
		return false, fmt.Errorf("swrender: active layer pixels exceed limit %d", r.maxFrameLayerPixels)
	}
	buf := r.acquireLayer(bufW, bufH)
	fp.activeLayerPixels += pixels
	lc := &layerContext{
		layerIdx: layerIdx,
		plan:     pl,
		buf:      buf,
		pixels:   pixels,
		dx:       float32(pl.pad - pl.x),
		dy:       float32(pl.pad - pl.y),
		scissor:  intRect{x0: pl.pad, y0: pl.pad, x1: pl.pad + pl.w, y1: pl.pad + pl.h},
		maskHead: -1,
	}
	fp.openStack = append(fp.openStack, lc)
	return true, nil
}

func (r *Renderer) leaveLayer(fp *framePlan, sc *scene.Scene, buckets [][]bandRef) error {
	child := fp.openStack[len(fp.openStack)-1]
	fp.openStack = fp.openStack[:len(fp.openStack)-1]
	parent := fp.openStack[len(fp.openStack)-1]

	// Rasterize child layer contents into child.buf before compositing.
	buf := child.buf
	child.buf = nil
	if err := r.flushLayerRefs(child, buf, fp, true); err != nil {
		r.releaseLayer(buf)
		fp.activeLayerPixels -= child.pixels
		return err
	}
	cl, rect, shown := compileLayerComposite(
		&sc.Layers[child.layerIdx],
		sceneLayerTransform(sc, child.layerIdx),
		child.plan,
		buf,
		parent.dx, parent.dy,
		parent.scissor, parent.maskHead,
		fp.clips,
	)
	if !shown || !child.hasDrawn {
		r.releaseLayer(buf)
		fp.activeLayerPixels -= child.pixels
		return nil
	}
	if !parent.isMain {
		// Depth >= 2: flush pending parent draws, composite child, return buffer immediately.
		if err := r.flushLayerRefs(parent, parent.buf, fp, false); err != nil {
			r.releaseLayer(buf)
			fp.activeLayerPixels -= child.pixels
			return err
		}
		rasterLayerComposite(parent.buf, &cl, fp.clips, 0, parent.buf.Rect.Dy())
		parent.hasDrawn = true
		r.releaseLayer(buf)
		fp.activeLayerPixels -= child.pixels
		return nil
	}
	// Depth == 1: retain buffer until main pass workers finish, then release via cleanupFrame.
	idx := uint32(len(fp.layers))
	fp.layers = append(fp.layers, cl)
	fp.topLayers = append(fp.topLayers, buf)
	return r.addBandItem(fp, buckets, bandRef{kind: itemLayer, index: idx}, rect)
}

func (r *Renderer) flushLayerRefs(lc *layerContext, dst *image.RGBA, fp *framePlan, allowParallel bool) error {
	if len(lc.refs) == 0 {
		return nil
	}
	lc.hasDrawn = true
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	bandCount := (h + bandHeight - 1) / bandHeight
	if err := r.chargeLayerBandExpansion(lc.refs, fp, bandCount); err != nil {
		return err
	}
	procs := runtime.GOMAXPROCS(0)
	if allowParallel && w*h >= parallelMinPixels && procs > 1 && runtime.GOOS != "js" && bandCount > 1 {
		localBuckets := buildLayerBuckets(lc.refs, fp, bandCount)
		lc.refs = lc.refs[:0]
		r.renderBands(dst, scene.Color{}, false, fp, localBuckets)
		return nil
	}
	var ws bandScratch
	for y0 := 0; y0 < h; y0 += bandHeight {
		y1 := min(y0+bandHeight, h)
		for _, ref := range lc.refs {
			rect := refRect(fp, ref)
			if rect.y1 <= y0 || rect.y0 >= y1 {
				continue
			}
			r.rasterRef(dst, fp, ref, y0, y1, &ws)
		}
	}
	lc.refs = lc.refs[:0]
	return nil
}

// chargeLayerBandExpansion charges extra band slots beyond the 1 slot already
// recorded by emitTargetRef so single-threaded and parallel layer flushes share
// the exact same maxFrameBandItems accounting.
func (r *Renderer) chargeLayerBandExpansion(refs []bandRef, fp *framePlan, bandCount int) error {
	if bandCount <= 1 {
		return nil
	}
	for _, ref := range refs {
		rect := refRect(fp, ref)
		if rect.empty() {
			continue
		}
		b0 := max(rect.y0/bandHeight, 0)
		b1 := min((rect.y1-1)/bandHeight, bandCount-1)
		extra := b1 - b0
		if extra <= 0 {
			continue
		}
		if extra > r.maxFrameBandItems-fp.bandItemCount {
			return fmt.Errorf("swrender: frame band items exceed limit %d", r.maxFrameBandItems)
		}
		fp.bandItemCount += extra
	}
	return nil
}

func buildLayerBuckets(refs []bandRef, fp *framePlan, bandCount int) [][]bandRef {
	localBuckets := make([][]bandRef, bandCount)
	for _, ref := range refs {
		rect := refRect(fp, ref)
		if rect.empty() {
			continue
		}
		b0 := max(rect.y0/bandHeight, 0)
		b1 := min((rect.y1-1)/bandHeight, bandCount-1)
		for b := b0; b <= b1; b++ {
			localBuckets[b] = append(localBuckets[b], ref)
		}
	}
	return localBuckets
}

func refRect(fp *framePlan, ref bandRef) intRect {
	switch ref.kind {
	case itemQuad:
		return fp.quads[ref.index].scissor
	case itemGlyph, itemMask:
		return fp.coverages[ref.index].scissor
	case itemGradMask:
		return fp.gradMasks[ref.index].scissor
	case itemShadow:
		return fp.shadows[ref.index].scissor
	case itemImage:
		return fp.images[ref.index].scissor
	case itemLayer:
		return fp.layers[ref.index].scissor
	default:
		return intRect{}
	}
}

func (r *Renderer) enqueueQuads(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cq, rect, ok := compileQuad(sc, i, top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if !ok {
			continue
		}
		idx := uint32(len(fp.quads))
		fp.quads = append(fp.quads, cq)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemQuad, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueGlyphs(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd, raster scene.GlyphRasterizer, bucketizer scene.GlyphToneBucketizer, phaser scene.GlyphSubpixelPhaser) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cg, rect, ok, err := compileGlyph(r, fp, &sc.Glyphs[i], raster, bucketizer, phaser, top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.coverages))
		fp.coverages = append(fp.coverages, cg)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemGlyph, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueMasks(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cm, rect, ok, err := compileMask(r, fp, &sc.Masks[i], top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.coverages))
		fp.coverages = append(fp.coverages, cm)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemMask, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueGradMasks(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd) error {
	for i := cmd.Start; i < cmd.End; i++ {
		gm, rect, ok, err := compileGradMask(r, fp, &sc.GradMasks[i], top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.gradMasks))
		fp.gradMasks = append(fp.gradMasks, gm)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemGradMask, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueShadows(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd) error {
	for i := cmd.Start; i < cmd.End; i++ {
		cs, rect, ok := compileShadow(&sc.Shadows[i], top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if !ok {
			continue
		}
		idx := uint32(len(fp.shadows))
		fp.shadows = append(fp.shadows, cs)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemShadow, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) enqueueImages(fp *framePlan, top *layerContext, buckets [][]bandRef, sc *scene.Scene, cmd scene.Cmd) error {
	for i := cmd.Start; i < cmd.End; i++ {
		ci, rect, ok, err := compileImage(r, fp, &sc.Images[i], top.dx, top.dy, top.scissor, top.maskHead, fp.clips)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		idx := uint32(len(fp.images))
		fp.images = append(fp.images, ci)
		if err := r.emitTargetRef(fp, top, buckets, bandRef{kind: itemImage, index: idx}, rect); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderBands(dst *image.RGBA, clearColor scene.Color, doClear bool, fp *framePlan, buckets [][]bandRef) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	cr, cg, cb, ca := straightToPM8(clearColor)
	bandCount := len(buckets)
	procs := runtime.GOMAXPROCS(0)
	if w*h < parallelMinPixels || procs <= 1 || runtime.GOOS == "js" || bandCount <= 1 {
		var ws bandScratch
		for b := range bandCount {
			r.rasterBand(dst, b, h, cr, cg, cb, ca, doClear, fp, buckets[b], &ws)
		}
		return
	}
	workers := min(procs, bandCount)
	var next atomic.Int32
	var panicOnce sync.Once
	var firstPanic any
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					panicOnce.Do(func() { firstPanic = rec })
				}
				wg.Done()
			}()
			var ws bandScratch
			for {
				b := int(next.Add(1) - 1)
				if b >= bandCount {
					return
				}
				r.rasterBand(dst, b, h, cr, cg, cb, ca, doClear, fp, buckets[b], &ws)
			}
		}()
	}
	wg.Wait()
	if firstPanic != nil {
		panic(firstPanic)
	}
}

func (r *Renderer) rasterBand(dst *image.RGBA, band, h int, cr, cg, cb, ca uint8, doClear bool, fp *framePlan, refs []bandRef, ws *bandScratch) {
	y0 := band * bandHeight
	y1 := min(y0+bandHeight, h)
	if doClear {
		fillBandClear(dst, y0, y1, cr, cg, cb, ca)
	}
	for _, ref := range refs {
		r.rasterRef(dst, fp, ref, y0, y1, ws)
	}
}

func (r *Renderer) rasterRef(dst *image.RGBA, fp *framePlan, ref bandRef, y0, y1 int, ws *bandScratch) {
	switch ref.kind {
	case itemQuad:
		rasterQuad(dst, &fp.quads[ref.index], fp.clips, y0, y1)
	case itemGlyph, itemMask:
		rasterCoverage(dst, &fp.coverages[ref.index], fp.clips, y0, y1)
	case itemGradMask:
		rasterGradMask(dst, &fp.gradMasks[ref.index], fp.clips, y0, y1)
	case itemShadow:
		rasterShadow(dst, &r.erfLUT, &fp.shadows[ref.index], fp.clips, y0, y1, ws)
	case itemImage:
		rasterImage(dst, &fp.images[ref.index], fp.clips, y0, y1)
	case itemLayer:
		rasterLayerComposite(dst, &fp.layers[ref.index], fp.clips, y0, y1)
	}
}
