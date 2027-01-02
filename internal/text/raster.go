package text

import (
	"image"
	"math"
	"runtime"
	"sync/atomic"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/vector"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

// maxMask bounds the mask size of one glyph.
const maxMask = 4096

var (
	_ scene.GlyphRasterizer     = (*FontSystem)(nil)
	_ scene.GlyphRasterizer     = (*GlyphRasterizer)(nil)
	_ scene.GlyphSubpixelPhaser = (*FontSystem)(nil)
	_ scene.GlyphSubpixelPhaser = (*GlyphRasterizer)(nil)
	_ scene.GlyphToneBucketizer = (*FontSystem)(nil)
	_ scene.GlyphToneBucketizer = (*GlyphRasterizer)(nil)
)

// obliqueSkew is the horizontal slant of synthetic obliques: x moves right
// by this fraction of the height above the baseline (about 12 degrees, as
// FreeType's FT_GlyphSlot_Oblique).
const obliqueSkew = 0.2126

const (
	rasterPageShift = 6
	rasterPageSize  = 1 << rasterPageShift

	// rasterDenseStateLimit bounds the dense slice backing GlyphRasterizer.states
	// so late-registered SFNT faces after many monotonic web-epoch face IDs never
	// force O(maxFaceID) dense allocation; face IDs above this limit spill into
	// the sparse highStates map.
	rasterDenseStateLimit = 256
)

// rasterFaceSpec is the immutable descriptor published once when FontSystem.load
// succeeds so lock-free GlyphRasterizer instances can rasterize without touching
// FontSystem.mu or font files.
type rasterFaceSpec struct {
	ft            *font.Font
	ct            *ctFace
	dw            *dwFace
	ftSpec        *ftFaceSpec
	web           *webGlyphEpoch
	colr          *colrTable
	upem          float64
	wght          float32
	opsz          float32
	variable      bool
	hasFvar       bool
	oblique       bool
	syntheticBold bool
	webEvicted    bool
	color         ColorFormat
}

// evictedWebSpec is the immutable sentinel stored in rasterSpecTable when a
// cold web glyph epoch is evicted so the epoch and its original spec become
// GC-eligible while lock-free readers still recognize the retired face in O(1).
var evictedWebSpec = rasterFaceSpec{webEvicted: true}

func (s *rasterFaceSpec) newFace() *font.Face {
	face := font.NewFace(s.ft)
	if s.variable {
		vars := make([]font.Variation, 0, 2)
		if s.wght > 0 {
			vars = append(vars, font.Variation{Tag: tagWght, Value: s.wght})
		}
		vars = append(vars, font.Variation{Tag: tagOpsz, Value: s.opsz})
		face.SetVariations(vars)
	}
	return face
}

type rasterSpecPage struct {
	specs [rasterPageSize]atomic.Pointer[rasterFaceSpec]
}

// rasterSpecTable is an append-only, lock-free table indexed by Face ID - 1.
// Writes occur only under FontSystem.mu; lock-free readers read pages atomically.
type rasterSpecTable struct {
	pages  atomic.Pointer[[]*rasterSpecPage]
	hasWeb atomic.Bool
}

func (t *rasterSpecTable) publish(id uint32, spec *rasterFaceSpec) {
	if id == 0 || spec == nil || uint64(id) > uint64(math.MaxInt) {
		return
	}
	idx := uint64(id - 1)
	pageIdx := idx >> rasterPageShift
	slot := idx & (rasterPageSize - 1)
	if pageIdx >= uint64(math.MaxInt-1) {
		return
	}

	psPtr := t.pages.Load()
	if psPtr == nil || pageIdx >= uint64(len(*psPtr)) {
		var old []*rasterSpecPage
		if psPtr != nil {
			old = *psPtr
		}
		next := make([]*rasterSpecPage, int(pageIdx)+1)
		copy(next, old)
		for i := len(old); i < len(next); i++ {
			next[i] = new(rasterSpecPage)
		}
		t.pages.Store(&next)
		psPtr = &next
	}
	if spec.web != nil {
		t.hasWeb.Store(true)
	}
	(*psPtr)[pageIdx].specs[slot].Store(spec)
}

func (t *rasterSpecTable) retireWeb(id uint32) {
	if id == 0 {
		return
	}
	psPtr := t.pages.Load()
	if psPtr == nil {
		return
	}
	idx := uint64(id - 1)
	pageIdx := idx >> rasterPageShift
	if pageIdx >= uint64(len(*psPtr)) {
		return
	}
	(*psPtr)[pageIdx].specs[idx&(rasterPageSize-1)].Store(&evictedWebSpec)
}

func (t *rasterSpecTable) get(id uint32) *rasterFaceSpec {
	if id == 0 {
		return nil
	}
	psPtr := t.pages.Load()
	if psPtr == nil {
		return nil
	}
	idx := uint64(id - 1)
	pageIdx := idx >> rasterPageShift
	if pageIdx >= uint64(len(*psPtr)) {
		return nil
	}
	return (*psPtr)[pageIdx].specs[idx&(rasterPageSize-1)].Load()
}

type rasterFaceState struct {
	face          *font.Face
	ct            *ctReleaseRefs
	dw            *dwReleaseRefs
	ftSpec        *ftFaceSpec
	oblique       bool
	syntheticBold bool
	ink           inkCache
}

// GlyphRasterizer renders 8-bit glyph coverage masks without acquiring
// FontSystem.mu or opening font files. It is meant to be owned by a single
// goroutine (such as a dedicated render thread) and keeps private per-face
// font.Face and ink-extents caches backed by FontSystem's immutable face
// descriptors.
type GlyphRasterizer struct {
	specs       *rasterSpecTable
	states      []rasterFaceState           // dense cache for Face ID in [1, rasterDenseStateLimit]
	highStates  map[uint32]*rasterFaceState // sparse cache for Face ID > rasterDenseStateLimit
	ctRefs      *ctRasterRefs
	ctCleanup   runtime.Cleanup
	dwRefs      *dwRasterRefs
	dwCleanup   runtime.Cleanup
	ftRaster    *ftRasterizer
	ftCleanup   runtime.Cleanup
	scratch     []byte
	toneBuckets bool
}

func (r *GlyphRasterizer) stateFor(face uint32) *rasterFaceState {
	if face <= rasterDenseStateLimit {
		idx := int(face) - 1
		if idx >= 0 && idx < len(r.states) {
			return &r.states[idx]
		}
		return nil
	}
	return r.highStates[face]
}

func (r *GlyphRasterizer) ensureState(face uint32) *rasterFaceState {
	if face <= rasterDenseStateLimit {
		idx := int(face - 1)
		if idx >= len(r.states) {
			r.states = append(r.states, make([]rasterFaceState, idx+1-len(r.states))...)
		}
		return &r.states[idx]
	}
	if r.highStates == nil {
		r.highStates = make(map[uint32]*rasterFaceState)
	}
	st := r.highStates[face]
	if st == nil {
		st = new(rasterFaceState)
		r.highStates[face] = st
	}
	return st
}

// NewGlyphRasterizer returns an independent, lock-free GlyphRasterizer backed
// by fs's published read-only face descriptors.
func (fs *FontSystem) NewGlyphRasterizer() *GlyphRasterizer {
	return &GlyphRasterizer{specs: &fs.rasterSpecs, toneBuckets: fs.directWrite || fs.freeType}
}

// GlyphSubpixelPhases implements scene.GlyphSubpixelPhaser. Built-in fixed-
// bitmap caption icons and web glyph epochs (live or evicted) ignore SubX and
// snap to whole pixels; SFNT faces and vector icons use subpixel phases.
func (fs *FontSystem) GlyphSubpixelPhases(face uint32) bool {
	if face == CaptionIconFace || face == gnomeCaptionIconFace {
		return false
	}
	if fs == nil || !fs.rasterSpecs.hasWeb.Load() {
		return true
	}
	spec := fs.rasterSpecs.get(face)
	return spec == nil || (spec.web == nil && !spec.webEvicted)
}

// GlyphSubpixelPhases implements scene.GlyphSubpixelPhaser without acquiring
// FontSystem.mu.
func (r *GlyphRasterizer) GlyphSubpixelPhases(face uint32) bool {
	if face == CaptionIconFace || face == gnomeCaptionIconFace {
		return false
	}
	if r == nil || r.specs == nil || !r.specs.hasWeb.Load() {
		return true
	}
	spec := r.specs.get(face)
	return spec == nil || (spec.web == nil && !spec.webEvicted)
}

// GlyphToneBuckets implements scene.GlyphToneBucketizer. It returns true only
// for faces backed by DirectWrite on Windows or FreeType on Linux.
func (fs *FontSystem) GlyphToneBuckets(face uint32) bool {
	if fs == nil || (!fs.directWrite && !fs.freeType) {
		return false
	}
	spec := fs.rasterSpecs.get(face)
	return spec != nil && (spec.dw != nil || spec.ftSpec != nil)
}

// GlyphToneBuckets implements scene.GlyphToneBucketizer. It returns true only
// for faces backed by DirectWrite on Windows or FreeType on Linux, staying
// consistent with retained native faces after FontSystem.Close.
func (r *GlyphRasterizer) GlyphToneBuckets(face uint32) bool {
	if r == nil || !r.toneBuckets || face == 0 || uint64(face) > uint64(math.MaxInt) {
		return false
	}
	if r.specs != nil {
		if spec := r.specs.get(face); spec != nil {
			return spec.dw != nil || spec.ftSpec != nil
		}
	}
	st := r.stateFor(face)
	return st != nil && (st.dw != nil || st.ftSpec != nil)
}

// Close releases any native rasterizer resources retained by r and clears its
// caches. Calling Close more than once is safe; after Close, RasterizeGlyph
// returns ok=false for font faces. Callers must not invoke Close concurrently
// with RasterizeGlyph.
func (r *GlyphRasterizer) Close() {
	if r == nil {
		return
	}
	if r.ctRefs != nil {
		r.ctCleanup.Stop()
		r.ctRefs.releaseAll()
		r.ctRefs = nil
	}
	if r.dwRefs != nil {
		r.dwCleanup.Stop()
		r.dwRefs.releaseAll()
		r.dwRefs = nil
	}
	if r.ftRaster != nil {
		r.ftCleanup.Stop()
		r.ftRaster.close()
		r.ftRaster = nil
	}
	r.scratch = nil
	r.specs = nil
	r.states = nil
	r.highStates = nil
	r.toneBuckets = false
}

// RasterizeGlyph implements scene.GlyphRasterizer without locking FontSystem.mu.
// Unknown or not-yet-loaded face IDs return ok=false rather than loading files.
func (r *GlyphRasterizer) RasterizeGlyph(key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	if mask, offsetX, offsetY, ok, handled := rasterizeBuiltinIcon(key); handled {
		return mask, offsetX, offsetY, ok
	}
	if r == nil || r.specs == nil || key.Face == 0 || uint64(key.Face) > uint64(math.MaxInt) {
		return nil, 0, 0, false
	}
	spec := r.specs.get(key.Face)
	if spec == nil {
		// Retain already-acquired native descriptors across FontSystem.Close so
		// an in-flight GlyphRasterizer stays usable until its own Close call.
		if st := r.stateFor(key.Face); st != nil {
			if st.dw != nil {
				return r.rasterizeDWState(st, key)
			}
			if st.ct != nil {
				return r.rasterizeCTState(st, key)
			}
			if st.ftSpec != nil {
				return r.rasterizeFTState(st, key)
			}
		}
		return nil, 0, 0, false
	}
	if spec.web != nil {
		return spec.web.rasterizeMono(key)
	}
	if spec.webEvicted {
		return nil, 0, 0, false
	}
	st := r.ensureState(key.Face)
	if spec.dw != nil {
		if st.dw == nil {
			if !r.retainDW(st, spec) {
				return nil, 0, 0, false
			}
		}
		return r.rasterizeDWState(st, key)
	}
	if spec.ct != nil {
		if st.ct == nil {
			if !r.retainCT(st, spec) {
				return nil, 0, 0, false
			}
		}
		return r.rasterizeCTState(st, key)
	}
	if spec.ftSpec != nil {
		if st.ftSpec == nil {
			st.ftSpec = spec.ftSpec
			st.oblique = spec.oblique
			st.syntheticBold = spec.syntheticBold
		}
		return r.rasterizeFTState(st, key)
	}
	if st.face == nil {
		if spec.ft == nil {
			return nil, 0, 0, false
		}
		st.face = spec.newFace()
	}
	return rasterizeSpec(spec, st.face, key)
}

func (r *GlyphRasterizer) rasterizeCTState(st *rasterFaceState, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	// Keep r alive across CoreText calls so AddCleanup cannot release st.ct mid-call.
	defer runtime.KeepAlive(r)
	return rasterizeCTRef(st.ct, st.oblique, st.syntheticBold, &st.ink, key)
}

func (r *GlyphRasterizer) rasterizeDWState(st *rasterFaceState, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	// Keep r alive across DirectWrite calls so AddCleanup cannot release st.dw mid-call.
	defer runtime.KeepAlive(r)
	return rasterizeDWKey(st.dw, st.oblique, st.syntheticBold, &r.scratch, key)
}

func (r *GlyphRasterizer) retainCT(st *rasterFaceState, spec *rasterFaceSpec) bool {
	ref := spec.ct.tryRetain()
	if ref == nil {
		return false
	}
	st.ct = ref
	st.oblique = spec.oblique
	st.syntheticBold = spec.syntheticBold
	if r.ctRefs == nil {
		r.ctRefs = &ctRasterRefs{}
	}
	if r.ctRefs.add(ref) {
		r.ctCleanup = runtime.AddCleanup(r, (*ctRasterRefs).releaseAll, r.ctRefs)
	}
	return true
}

func (r *GlyphRasterizer) rasterizeFTState(st *rasterFaceState, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	// Keep r alive across bitmap reading so AddCleanup cannot finalize ftRaster mid-copy.
	defer runtime.KeepAlive(r)
	if r.ftRaster == nil {
		fr, err := newFTRasterizer()
		if err != nil {
			return nil, 0, 0, false
		}
		r.ftRaster = fr
		r.ftCleanup = runtime.AddCleanup(r, (*ftRasterizer).close, fr)
	}
	args := normalizeGlyphKeyArgs(key)
	return r.ftRaster.rasterize(st.ftSpec, args.gid, args.emSize, args.shift, st.oblique, st.syntheticBold, args.tone, &r.scratch)
}

func (r *GlyphRasterizer) retainDW(st *rasterFaceState, spec *rasterFaceSpec) bool {
	ref := spec.dw.tryRetain()
	if ref == nil {
		return false
	}
	st.dw = ref
	st.oblique = spec.oblique
	st.syntheticBold = spec.syntheticBold
	if r.dwRefs == nil {
		r.dwRefs = &dwRasterRefs{}
	}
	if r.dwRefs.add(ref) {
		r.dwCleanup = runtime.AddCleanup(r, (*dwRasterRefs).releaseAll, r.dwRefs)
	}
	return true
}

// box is the integer pixel rectangle of a glyph mask relative to the pen
// position on the baseline (y down).
type box struct{ x0, y0, x1, y1 int }

func glyphBoxFromExtents(ext font.GlyphExtents, upem float64, oblique, bold bool, size, shift float64) (box, bool) {
	if ext.Width == 0 || ext.Height == 0 || size <= 0 || upem <= 0 {
		return box{}, false
	}
	s := size / upem
	xa, xb := float64(ext.XBearing)*s+shift, float64(ext.XBearing+ext.Width)*s+shift
	ya, yb := -float64(ext.YBearing)*s, -float64(ext.YBearing+ext.Height)*s
	lo, hi := min(xa, xb), max(xa, xb)
	if oblique {
		// The slant moves x by obliqueSkew * height above the baseline
		// (-y here): the extremes come from the bottom and top edges.
		lo -= obliqueSkew * max(ya, yb)
		hi -= obliqueSkew * min(ya, yb)
	}
	yLo, yHi := min(ya, yb), max(ya, yb)
	if bold {
		// Synthetic bold expands glyphs equally around the outline by size/24.
		pad := size / 24
		lo -= pad
		hi += pad
		yLo -= pad
		yHi += pad
	}
	b := box{
		x0: int(math.Floor(lo)), x1: int(math.Ceil(hi)),
		y0: int(math.Floor(yLo)), y1: int(math.Ceil(yHi)),
	}
	return b, b.x1 > b.x0 && b.y1 > b.y0
}

// glyphBox computes the mask rectangle shared by measurement (ink extents)
// and rasterization, with the outline moved right by shift pixels (the
// subpixel phase; measurement uses 0). ok is false for glyphs without ink.
func glyphBox(r *faceRec, gid font.GID, size, shift float64) (box, bool) {
	ext, ok := r.extents(gid)
	if !ok {
		return box{}, false
	}
	return glyphBoxFromExtents(ext, r.upem, r.oblique, r.syntheticBold, size, shift)
}

// glyphInkBox measures a color glyph by its layers. A base glyph can have
// no outline at all, or a monochrome outline with different extents.
func glyphInkBox(r *faceRec, gid font.GID, size float64) (box, bool) {
	if r.colr != nil {
		if layers := r.colr.glyphLayers(uint32(gid)); len(layers) != 0 {
			var ink box
			found := false
			for _, layer := range layers {
				if b, ok := glyphBox(r, font.GID(layer.Glyph), size, 0); ok {
					if found {
						ink = box{min(ink.x0, b.x0), min(ink.y0, b.y0), max(ink.x1, b.x1), max(ink.y1, b.y1)}
					} else {
						ink, found = b, true
					}
				}
			}
			return ink, found
		}
	}
	return glyphBox(r, gid, size, 0)
}

// extents returns the ink extents of an upright glyph in font units: from
// CoreText for CoreText faces, else from the outline. go-text caches the
// outline extents; CoreText measures on every call (about 0.3 µs, once per
// shaped glyph), so its results are cached here.
func (r *faceRec) extents(gid font.GID) (font.GlyphExtents, bool) {
	if r.ct == nil && r.dw == nil && r.ft == nil {
		return r.face.GlyphExtents(gid)
	}
	if e := r.ink.get(gid); e != nil {
		return e.ext, e.ok
	}
	var (
		ext font.GlyphExtents
		ok  bool
	)
	switch {
	case r.ct != nil:
		ext, ok = r.ct.extents(gid)
	case r.dw != nil:
		ext, ok = r.dw.extents(gid)
	default:
		ext, ok = r.ft.extents(gid)
	}
	r.ink.set(gid, ext, ok)
	return ext, ok
}

// inkCache holds glyph extents in pages of 256 glyphs, allocated as glyphs
// are first measured: a face is used for few glyphs, and CJK faces have
// tens of thousands.
type inkCache struct{ pages []*[256]inkEntry }

type inkEntry struct {
	ext        font.GlyphExtents
	ok, cached bool
}

// get returns the cached entry of gid, or nil.
func (c *inkCache) get(gid font.GID) *inkEntry {
	if p := gid >> 8; p < font.GID(len(c.pages)) && c.pages[p] != nil {
		if e := &c.pages[p][gid&0xff]; e.cached {
			return e
		}
	}
	return nil
}

// set caches the extents of gid. Glyph IDs are 16 bits; larger ones are
// not cached.
func (c *inkCache) set(gid font.GID, ext font.GlyphExtents, ok bool) {
	if gid > 0xffff {
		return
	}
	p := int(gid >> 8)
	if p >= len(c.pages) {
		c.pages = append(c.pages, make([]*[256]inkEntry, p+1-len(c.pages))...)
	}
	if c.pages[p] == nil {
		c.pages[p] = new([256]inkEntry)
	}
	c.pages[p][gid&0xff] = inkEntry{ext, ok, true}
}

func rasterizeBuiltinIcon(key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok, handled bool) {
	switch key.Face {
	case IconFace:
		m, ox, oy, ok := rasterizeIcon(key)
		return m, ox, oy, ok, true
	case CaptionIconFace:
		m, ox, oy, ok := rasterizeCaptionIcon(key)
		return m, ox, oy, ok, true
	case gnomeCaptionIconFace:
		m, ox, oy, ok := rasterizeGNOMECaptionIcon(key)
		return m, ox, oy, ok, true
	default:
		return nil, 0, 0, false, false
	}
}

func builtinIconBounds(key scene.GlyphKey) (size int, ok, handled bool) {
	switch key.Face {
	case IconFace:
		icon := key.Glyph &^ mirroredIcon
		if icon == 0 || icon >= uint32(iconCount) || !(key.Size > 0) || key.Size > maxMask {
			return 0, false, true
		}
		maxSub := float64(scene.SubpixelPhases-1) / scene.SubpixelPhases
		return int(math.Ceil(float64(key.Size)+maxSub)) + 1, true, true
	case CaptionIconFace:
		if !(key.Size >= 1 && key.Size <= maxMask) {
			return 0, false, true
		}
		return int(key.Size), true, true
	case gnomeCaptionIconFace:
		if !(key.Size >= 1 && key.Size <= maxMask) || key.Glyph > uint32(IconGNOMEClose-IconGNOMEMinimize) {
			return 0, false, true
		}
		return int(key.Size), true, true
	default:
		return 0, false, false
	}
}

func (fs *FontSystem) validFaceLocked(face uint32) bool {
	return !fs.closed && face != 0 && uint64(face) <= uint64(len(fs.faces))
}

func expandGlyphInkBoxForRasterizer(b box, size float64, nativeGridFit, syntheticBold bool) (x0, y0, x1, y1 int) {
	pad := 0
	if nativeGridFit {
		// Align with shape.go: grid-fitted DirectWrite/FreeType rasterizers can
		// expand masks up to 1 px past unhinted design bounds on every side.
		pad = 1
	}
	if syntheticBold && size < 24 {
		// Small-size synthetic bold under native rasterizers guarantees at least
		// 1 px integer dilation (ceil(size/48) >= 1) beyond fractional size/24.
		pad++
	}
	return b.x0 - pad, b.y0 - pad, b.x1 + 1 + pad, b.y1 + pad
}

// GlyphInkBounds returns the conservative integer pixel bounding box
// [x0, x1) x [y0, y1) relative to the glyph pen origin on the baseline across
// all subpixel phases, sharing the same glyphInkBox / rasterSpecs / built-in
// icon authority as RasterizeGlyph (including COLR layers, synthetic oblique
// skew, synthetic bold size/24 expansion, and native grid-fit padding) without
// allocating a mask.
func (fs *FontSystem) GlyphInkBounds(key scene.GlyphKey) (x0, y0, x1, y1 int, ok bool) {
	if n, ok, handled := builtinIconBounds(key); handled {
		return 0, 0, n, n, ok
	}
	if fs == nil {
		return 0, 0, 0, 0, false
	}
	if spec := fs.rasterSpecs.get(key.Face); spec != nil {
		if spec.web != nil {
			return spec.web.inkBounds(key)
		}
		if spec.webEvicted {
			return 0, 0, 0, 0, false
		}
	}
	x0, y0, x1, y1, ok, webEp := fs.glyphInkBoundsLocked(key)
	if webEp != nil {
		return webEp.inkBounds(key)
	}
	return x0, y0, x1, y1, ok
}

func (fs *FontSystem) glyphInkBoundsLocked(key scene.GlyphKey) (x0, y0, x1, y1 int, ok bool, webEp *webGlyphEpoch) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if !fs.validFaceLocked(key.Face) {
		return 0, 0, 0, 0, false, nil
	}
	size := float64(Style{Size: key.Size}.normalize().Size)
	gid := font.GID(key.Glyph)
	r := fs.faces[key.Face-1]
	if r == nil {
		spec := fs.rasterSpecs.get(key.Face)
		if spec == nil {
			return 0, 0, 0, 0, false, nil
		}
		if spec.web != nil {
			return 0, 0, 0, 0, false, spec.web
		}
		if spec.ft == nil {
			return 0, 0, 0, 0, false, nil
		}
		tmp := faceRec{
			face:          spec.newFace(),
			colr:          spec.colr,
			upem:          spec.upem,
			oblique:       spec.oblique,
			syntheticBold: spec.syntheticBold,
		}
		b, ok := glyphInkBox(&tmp, gid, size)
		if !ok {
			return 0, 0, 0, 0, false, nil
		}
		x0, y0, x1, y1 = expandGlyphInkBoxForRasterizer(b, size, spec.dw != nil || spec.ftSpec != nil, spec.syntheticBold)
		return x0, y0, x1, y1, true, nil
	}
	if face := fs.load(r); face == nil || fs.closed {
		return 0, 0, 0, 0, false, nil
	}
	b, ok := glyphInkBox(r, gid, size)
	if !ok {
		return 0, 0, 0, 0, false, nil
	}
	x0, y0, x1, y1 = expandGlyphInkBoxForRasterizer(b, size, r.dw != nil || r.ft != nil, r.syntheticBold)
	return x0, y0, x1, y1, true, nil
}

// RasterizeGlyph renders an 8-bit coverage mask for key. The mask origin
// (offsetX, offsetY) is relative to the glyph's pen position on the
// baseline, with the pen key.SubX/scene.SubpixelPhases px right of a whole
// pixel: the outline is shifted by that phase before rasterization, so the
// coverage moves by a quarter pixel per phase while the offsets stay whole
// pixels. Phase 0 is the unshifted glyph. ok is false for glyphs without an
// outline or ink (spaces); color bitmaps are rendered separately.
func (fs *FontSystem) RasterizeGlyph(key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	if mask, offsetX, offsetY, ok, handled := rasterizeBuiltinIcon(key); handled {
		return mask, offsetX, offsetY, ok
	}
	if fs == nil {
		return nil, 0, 0, false
	}
	if spec := fs.rasterSpecs.get(key.Face); spec != nil {
		if spec.web != nil {
			return spec.web.rasterizeMono(key)
		}
		if spec.webEvicted {
			return nil, 0, 0, false
		}
	}
	mask, offsetX, offsetY, ok, webEp := fs.rasterizeGlyphLocked(key)
	if webEp != nil {
		return webEp.rasterizeMono(key)
	}
	return mask, offsetX, offsetY, ok
}

func (fs *FontSystem) rasterizeGlyphLocked(key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool, webEp *webGlyphEpoch) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if !fs.validFaceLocked(key.Face) {
		return nil, 0, 0, false, nil
	}
	r := fs.faces[key.Face-1]
	if r == nil {
		// Face was evicted from the 32-slot LRU after its spec was published;
		// rasterize directly from the immutable spec so in-flight frames never miss.
		spec := fs.rasterSpecs.get(key.Face)
		if spec == nil {
			return nil, 0, 0, false, nil
		}
		if spec.web != nil {
			return nil, 0, 0, false, spec.web
		}
		if spec.dw != nil {
			m, ox, oy, ok := rasterizeSpecDW(spec, key)
			return m, ox, oy, ok, nil
		}
		if spec.ct != nil {
			var ink inkCache
			m, ox, oy, ok := rasterizeSpecCT(spec, &ink, key)
			return m, ox, oy, ok, nil
		}
		if spec.ftSpec != nil {
			m, ox, oy, ok := fs.ftLib.rasterizeSpecTemp(spec.ftSpec, spec.oblique, spec.syntheticBold, normalizeGlyphKeyArgs(key))
			return m, ox, oy, ok, nil
		}
		if spec.ft == nil {
			return nil, 0, 0, false, nil
		}
		face := spec.newFace()
		m, ox, oy, ok := rasterizeSpec(spec, face, key)
		return m, ox, oy, ok, nil
	}
	face := fs.load(r)
	if face == nil || fs.closed || r.spec == nil {
		return nil, 0, 0, false, nil
	}
	if r.spec.dw != nil {
		m, ox, oy, ok := rasterizeSpecDW(r.spec, key)
		return m, ox, oy, ok, nil
	}
	if r.spec.ct != nil {
		m, ox, oy, ok := rasterizeSpecCT(r.spec, &r.ink, key)
		return m, ox, oy, ok, nil
	}
	if r.ft != nil {
		args := normalizeGlyphKeyArgs(key)
		var scratch *[]byte
		if fs.ftLib != nil {
			scratch = &fs.ftLib.scratch
		}
		m, ox, oy, ok := rasterizeFTFace(r.ft, args.gid, args.emSize, args.shift, r.oblique, r.syntheticBold, args.tone, scratch)
		return m, ox, oy, ok, nil
	}
	m, ox, oy, ok := rasterizeSpec(r.spec, face, key)
	return m, ox, oy, ok, nil
}

func normalizeGlyphKeyArgs(key scene.GlyphKey) sceneGlyphArgs {
	return sceneGlyphArgs{
		gid:    font.GID(key.Glyph),
		emSize: Style{Size: key.Size}.normalize().Size,
		shift:  float32(key.SubX%scene.SubpixelPhases) / scene.SubpixelPhases,
		tone:   key.Tone,
	}
}

func rasterizeSpecDW(spec *rasterFaceSpec, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	ref := spec.dw.tryRetain()
	if ref == nil {
		return nil, 0, 0, false
	}
	defer ref.release()
	return rasterizeDWKey(ref, spec.oblique, spec.syntheticBold, nil, key)
}

func rasterizeDWKey(ref *dwReleaseRefs, oblique, syntheticBold bool, scratch *[]byte, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	size := Style{Size: key.Size}.normalize().Size
	sub := float32(key.SubX%scene.SubpixelPhases) / scene.SubpixelPhases
	return rasterizeDW(ref, font.GID(key.Glyph), size, sub, oblique, syntheticBold, key.Tone, scratch)
}

func rasterizeSpecCT(spec *rasterFaceSpec, ink *inkCache, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	ref := spec.ct.tryRetain()
	if ref == nil {
		return nil, 0, 0, false
	}
	defer ref.release()
	return rasterizeCTRef(ref, spec.oblique, spec.syntheticBold, ink, key)
}

func rasterizeCTRef(ref *ctReleaseRefs, oblique, syntheticBold bool, ink *inkCache, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	size := float64(Style{Size: key.Size}.normalize().Size)
	gid := font.GID(key.Glyph)
	sub := float32(key.SubX%scene.SubpixelPhases) / scene.SubpixelPhases
	var ext font.GlyphExtents
	if e := ink.get(gid); e != nil {
		ext, ok = e.ext, e.ok
	} else {
		ext, ok = ref.extents(gid)
		ink.set(gid, ext, ok)
	}
	if !ok {
		return nil, 0, 0, false
	}
	b, ok := glyphBoxFromExtents(ext, ref.upem, oblique, syntheticBold, size, float64(sub))
	w, h := b.x1-b.x0, b.y1-b.y0
	if !ok || w <= 0 || h <= 0 || w > maxMask || h > maxMask {
		return nil, 0, 0, false
	}
	// CoreText draws upward from the mask's bottom edge, b.y1 below the baseline.
	mask = ref.rasterize(gid, size/ref.upem, float64(sub)-float64(b.x0), float64(b.y1), w, h, syntheticBold)
	return mask, b.x0, b.y0, mask != nil
}

const variableOutlineFlattenTol = 0.05

func rasterizeSpec(spec *rasterFaceSpec, face *font.Face, key scene.GlyphKey) (mask *image.Alpha, offsetX, offsetY int, ok bool) {
	size := float64(Style{Size: key.Size}.normalize().Size)
	gid := font.GID(key.Glyph)
	sub := float32(key.SubX%scene.SubpixelPhases) / scene.SubpixelPhases

	ext, ok := face.GlyphExtents(gid)
	if !ok {
		return nil, 0, 0, false
	}
	b, ok := glyphBoxFromExtents(ext, spec.upem, spec.oblique, spec.syntheticBold, size, float64(sub))
	w, h := b.x1-b.x0, b.y1-b.y0
	if !ok || w <= 0 || h <= 0 || w > maxMask || h > maxMask {
		return nil, 0, 0, false
	}
	// GlyphData prefers bitmaps and SVG even when a usable outline exists.
	outline, ok := face.GlyphDataOutline(gid)
	if !ok || len(outline.Segments) == 0 {
		return nil, 0, 0, false
	}
	s := float32(size / spec.upem)
	// sub and b.x0 are exact in float32, so ox is exactly -b.x0 at phase 0
	// and that phase renders bit-identically to an unshifted glyph.
	ox, dy := sub-float32(b.x0), float32(b.y0)
	var skew float32
	if spec.oblique {
		skew = obliqueSkew
	}
	pt := func(p ot.SegmentPoint) (float32, float32) { return (p.X+skew*p.Y)*s + ox, -p.Y*s - dy }
	if spec.hasFvar || spec.variable {
		p := buildOutlinePath(outline.Segments, pt)
		mask = rasterizeOutlineUnion(w, h, &p)
		if spec.syntheticBold {
			blendSyntheticBoldStrokePath(mask, &p, size)
		}
		return mask, b.x0, b.y0, true
	}
	mask = rasterizeOutlineVector(w, h, outline.Segments, pt)
	if spec.syntheticBold {
		blendSyntheticBoldStroke(mask, outline.Segments, pt, size)
	}
	return mask, b.x0, b.y0, true
}

func rasterizeOutlineVector(w, h int, segs []ot.Segment, pt func(ot.SegmentPoint) (float32, float32)) *image.Alpha {
	z := vector.NewRasterizer(w, h)
	open := false
	for _, seg := range segs {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				z.ClosePath()
			}
			z.MoveTo(pt(seg.Args[0]))
			open = true
		case ot.SegmentOpLineTo:
			z.LineTo(pt(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			z.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			z.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if open {
		z.ClosePath()
	}
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	z.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return mask
}

func outlinePathCaps(segs []ot.Segment) (verbsCap, argsCap int) {
	open := false
	for _, seg := range segs {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				verbsCap++
			}
			verbsCap++
			argsCap += 2
			open = true
		case ot.SegmentOpLineTo:
			verbsCap++
			argsCap += 2
		case ot.SegmentOpQuadTo:
			verbsCap++
			argsCap += 4
		case ot.SegmentOpCubeTo:
			verbsCap++
			argsCap += 6
		}
	}
	if open {
		verbsCap++
	}
	return verbsCap, argsCap
}

func buildOutlinePath(segs []ot.Segment, pt func(ot.SegmentPoint) (float32, float32)) paint.Path {
	verbsCap, argsCap := outlinePathCaps(segs)
	p := paint.NewPathCap(verbsCap, argsCap)
	open := false
	for _, seg := range segs {
		switch seg.Op {
		case ot.SegmentOpMoveTo:
			if open {
				p.Close()
			}
			p.MoveTo(pt(seg.Args[0]))
			open = true
		case ot.SegmentOpLineTo:
			p.LineTo(pt(seg.Args[0]))
		case ot.SegmentOpQuadTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			p.QuadTo(x1, y1, x2, y2)
		case ot.SegmentOpCubeTo:
			x1, y1 := pt(seg.Args[0])
			x2, y2 := pt(seg.Args[1])
			x3, y3 := pt(seg.Args[2])
			p.CubicTo(x1, y1, x2, y2, x3, y3)
		}
	}
	if open {
		p.Close()
	}
	return p
}

// rasterizeOutlineUnion flattens p and fills it with exact nonzero-union
// coverage (paint.Coverage) so overlapping variable-font sub-contours count
// once instead of accumulating darkening on anti-aliased edges. Callers ensure
// 0 < w <= maxMask and 0 < h <= maxMask.
func rasterizeOutlineUnion(w, h int, p *paint.Path) *image.Alpha {
	cs, ok := paint.Flatten(p, paint.Transform{Scale: 1}, variableOutlineFlattenTol)
	if !ok || len(cs) == 0 {
		return image.NewAlpha(image.Rect(0, 0, w, h))
	}
	shape := paint.FillShape(cs)
	if shape.Polygons() == 0 {
		return image.NewAlpha(image.Rect(0, 0, w, h))
	}
	return paint.Coverage(shape, image.Rect(0, 0, w, h))
}

// blendSyntheticBoldStroke strokes the glyph outline with SVG-semantics
// rounded caps and joins (paint.Stroke) and composites its nonzero-union
// coverage (paint.BlendCoverage) over the already-filled glyph mask using
// SrcOver. Union fill counts overlapping stroke regions once, preventing both
// winding-cancellation cutouts and overlap darkening at sharp or
// self-intersecting corners (such as A, W, M, 8, and @).
func blendSyntheticBoldStroke(mask *image.Alpha, segs []ot.Segment, pt func(ot.SegmentPoint) (float32, float32), size float64) {
	p := buildOutlinePath(segs, pt)
	blendSyntheticBoldStrokePath(mask, &p, size)
}

func blendSyntheticBoldStrokePath(mask *image.Alpha, p *paint.Path, size float64) {
	cs, ok := paint.Flatten(p, paint.Transform{Scale: 1}, 0.15)
	if !ok || len(cs) == 0 {
		return
	}
	st := paint.Stroke(cs, paint.StrokeStyle{
		Width: size / 24,
		Cap:   paint.CapRound,
		Join:  paint.JoinRound,
	}, 0.15)
	paint.BlendCoverage(mask, st, mask.Bounds(), 1)
}
