//go:build windows

package text

import (
	"errors"
	"fmt"
	"image"
	"math"
	"math/bits"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"unsafe"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/sys/windows"
)

// DirectWrite engine on Windows: system disk font faces use immutable
// IDWriteFontFace instances for on-demand shaping table extraction
// (TryGetFontTable -> shapingFont), unhinted design glyph extents
// (GetDesignGlyphMetrics), and NATURAL_SYMMETRIC grayscale rasterization
// (CreateGlyphRunAnalysis + DWRITE_TEXTURE_ALIASED_1x1, a 17-level 4-bit
// coverage mask stored in 8-bit R8Unorm pixels). Shaping stays in go-text
// HarfBuzz. Set AMBI_TEXT_ENGINE=gotext to fall back to the pure-Go path.

const (
	dwTextEngineEnv = "AMBI_TEXT_ENGINE"

	dwRenderingModeNaturalSymmetric = 5
	dwMeasuringModeNatural          = 0
	dwGridFitModeEnabled            = 2
	dwAntialiasModeGrayscale        = 1
	dwTextureAliased1x1             = 0

	dwSlotFactoryCreateFontFileReference = 7
	dwSlotFactoryCreateFontFace          = 9
	dwSlotFactory2CreateGlyphRunAnalysis = 30

	dwSlotFontFileAnalyze = 5

	dwSlotFontFaceGetDesignGlyphMetrics = 10
	dwSlotFontFaceTryGetFontTable       = 12
	dwSlotFontFaceReleaseFontTable      = 13

	dwSlotFontFace5HasVariations   = 55
	dwSlotFontFace5GetFontResource = 56

	dwSlotFontResourceGetFontAxisCount = 5
	dwSlotFontResourceGetFontAxisRange = 7
	dwSlotFontResourceHasVariations    = 12
	dwSlotFontResourceCreateFontFace   = 13

	dwSlotAnalysisGetAlphaTextureBounds = 3
	dwSlotAnalysisCreateAlphaTexture    = 4
)

var (
	iidIDWriteFontFace5 = windows.GUID{
		Data1: 0x98eff3a5,
		Data2: 0xb667,
		Data3: 0x479a,
		Data4: [8]byte{0xb1, 0x45, 0xe2, 0xfa, 0x5b, 0x9f, 0xdc, 0x29},
	}

	errNoDirectWrite = errors.New("text: DirectWrite is not available")
)

type dwGlyphOffset struct {
	advanceOffset  float32
	ascenderOffset float32
}

type dwGlyphRun struct {
	fontFace      uintptr
	fontEmSize    float32
	glyphCount    uint32
	glyphIndices  uintptr
	glyphAdvances uintptr
	glyphOffsets  uintptr
	isSideways    int32
	bidiLevel     uint32
}

type dwMatrix struct {
	m11, m12, m21, m22, dx, dy float32
}

type dwRect struct {
	left, top, right, bottom int32
}

type dwGlyphMetrics struct {
	leftSideBearing   int32
	advanceWidth      uint32
	rightSideBearing  int32
	topSideBearing    int32
	advanceHeight     uint32
	bottomSideBearing int32
	verticalOriginY   int32
}

type dwFontAxisRange struct {
	axisTag  uint32
	minValue float32
	maxValue float32
}

type dwFontAxisValue struct {
	axisTag uint32
	value   float32
}

func dwriteDisabledByEnv() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(dwTextEngineEnv)), "gotext")
}

func dwriteAvailable() bool {
	if dwriteDisabledByEnv() {
		return false
	}
	f, f2, err := getDWriteFactory()
	return err == nil && f != 0 && f2 != 0
}

// dwReleaseRefs owns the COM reference count for one immutable IDWriteFontFace
// shared by FontSystem and any lock-free GlyphRasterizer instances that have
// retained it. It must not point back to dwFace or GlyphRasterizer.
type dwReleaseRefs struct {
	refCount atomic.Int64
	face     atomic.Uintptr
	done     atomic.Bool
}

func newDWReleaseRefs(face uintptr) *dwReleaseRefs {
	refs := &dwReleaseRefs{}
	refs.refCount.Store(1)
	refs.face.Store(face)
	return refs
}

func (r *dwReleaseRefs) tryRetain() bool {
	if r == nil {
		return false
	}
	for {
		n := r.refCount.Load()
		if n <= 0 {
			return false
		}
		if r.refCount.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (r *dwReleaseRefs) release() {
	if r == nil {
		return
	}
	if r.refCount.Add(-1) == 0 {
		if f := r.face.Swap(0); f != 0 {
			comRelease(f)
		}
		r.done.Store(true)
	}
}

func (r *dwReleaseRefs) released() bool {
	return r == nil || r.done.Load()
}

// dwRasterRefs collects references retained by one GlyphRasterizer without
// pointing back to the rasterizer so runtime.AddCleanup can reclaim them if
// Close is omitted.
type dwRasterRefs struct {
	refs []*dwReleaseRefs
}

func (c *dwRasterRefs) add(r *dwReleaseRefs) bool {
	if c == nil || r == nil {
		return false
	}
	first := len(c.refs) == 0
	c.refs = append(c.refs, r)
	return first
}

func (c *dwRasterRefs) releaseAll() {
	if c == nil {
		return
	}
	for i, r := range c.refs {
		r.release()
		c.refs[i] = nil
	}
	c.refs = nil
}

// dwFace wraps an immutable DirectWrite IDWriteFontFace with deterministic
// close semantics and a runtime.AddCleanup safety net.
type dwFace struct {
	refs    *dwReleaseRefs
	face    uintptr
	closed  atomic.Bool
	cleanup runtime.Cleanup
}

func (d *dwFace) close() {
	if d == nil || d.refs == nil {
		return
	}
	if d.closed.CompareAndSwap(false, true) {
		d.cleanup.Stop()
		d.refs.release()
	}
}

func (d *dwFace) tryRetain() *dwReleaseRefs {
	if d == nil || d.refs == nil || d.closed.Load() {
		return nil
	}
	if !d.refs.tryRetain() {
		return nil
	}
	return d.refs
}

func (d *dwFace) releaseRefs() *dwReleaseRefs {
	if d == nil {
		return nil
	}
	return d.refs
}

func newDWFace(path string, index int, variable bool, wght, opsz float32) (*dwFace, error) {
	if path == "" || index < 0 {
		return nil, errors.New("text: DirectWrite: invalid font path or index")
	}
	factory, factory2, err := getDWriteFactory()
	if err != nil || factory == 0 || factory2 == 0 {
		return nil, errNoDirectWrite
	}
	fontFace, err := openDWFontFace(factory, path, index)
	if err != nil {
		return nil, err
	}
	if variable && (wght > 0 || opsz > 0) {
		inst, instErr := instantiateDWVariableFace(fontFace, wght, opsz)
		if instErr != nil {
			comRelease(fontFace)
			return nil, instErr
		}
		if inst != fontFace {
			comRelease(fontFace)
			fontFace = inst
		}
	}
	refs := newDWReleaseRefs(fontFace)
	dw := &dwFace{
		refs: refs,
		face: fontFace,
	}
	dw.cleanup = runtime.AddCleanup(dw, (*dwReleaseRefs).release, refs)
	return dw, nil
}

func openDWFontFace(factory uintptr, path string, faceIndex int) (uintptr, error) {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var fontFile uintptr
	hr := int32(comCall(factory, dwSlotFactoryCreateFontFileReference,
		uintptr(unsafe.Pointer(u16)), 0, uintptr(unsafe.Pointer(&fontFile))))
	runtime.KeepAlive(u16)
	if hr < 0 || fontFile == 0 {
		return 0, fmt.Errorf("text: DirectWrite CreateFontFileReference(%s): 0x%08x", path, uint32(hr))
	}
	defer comRelease(fontFile)

	var supported int32
	var fileType, faceType, numFaces uint32
	hr = int32(comCall(fontFile, dwSlotFontFileAnalyze,
		uintptr(unsafe.Pointer(&supported)),
		uintptr(unsafe.Pointer(&fileType)),
		uintptr(unsafe.Pointer(&faceType)),
		uintptr(unsafe.Pointer(&numFaces)),
	))
	if hr < 0 || supported == 0 {
		return 0, fmt.Errorf("text: DirectWrite Analyze(%s): 0x%08x supported=%d", path, uint32(hr), supported)
	}
	if uint32(faceIndex) >= numFaces {
		return 0, fmt.Errorf("text: DirectWrite face index %d out of range (%d) for %s", faceIndex, numFaces, path)
	}

	files := [1]uintptr{fontFile}
	var fontFace uintptr
	// Keep simulations at 0 (NONE): synthetic italic uses DWRITE_MATRIX and
	// synthetic bold keeps shaping advances unchanged.
	hr = int32(comCall(factory, dwSlotFactoryCreateFontFace,
		uintptr(faceType), 1, uintptr(unsafe.Pointer(&files[0])),
		uintptr(faceIndex), 0, uintptr(unsafe.Pointer(&fontFace)),
	))
	runtime.KeepAlive(&files)
	if hr < 0 || fontFace == 0 {
		return 0, fmt.Errorf("text: DirectWrite CreateFontFace(%s[%d]): 0x%08x", path, faceIndex, uint32(hr))
	}
	return fontFace, nil
}

// instantiateDWVariableFace queries IDWriteFontFace5/IDWriteFontResource and
// creates a face with only the requested variation axes declared by the font.
func instantiateDWVariableFace(fontFace uintptr, wght, opsz float32) (uintptr, error) {
	var ff5 uintptr
	hr := int32(comCall(fontFace, dwSlotQueryInterface,
		uintptr(unsafe.Pointer(&iidIDWriteFontFace5)),
		uintptr(unsafe.Pointer(&ff5)),
	))
	if hr < 0 || ff5 == 0 {
		return 0, fmt.Errorf("text: DirectWrite IDWriteFontFace5 unavailable: 0x%08x", uint32(hr))
	}
	defer comRelease(ff5)

	if uint32(comCall(ff5, dwSlotFontFace5HasVariations)) == 0 {
		return fontFace, nil
	}
	var resource uintptr
	hr = int32(comCall(ff5, dwSlotFontFace5GetFontResource, uintptr(unsafe.Pointer(&resource))))
	if hr < 0 || resource == 0 {
		return 0, fmt.Errorf("text: DirectWrite GetFontResource: 0x%08x", uint32(hr))
	}
	defer comRelease(resource)

	if uint32(comCall(resource, dwSlotFontResourceHasVariations)) == 0 {
		return fontFace, nil
	}
	axisCount := uint32(comCall(resource, dwSlotFontResourceGetFontAxisCount))
	if axisCount == 0 || axisCount > 64 {
		return 0, fmt.Errorf("text: DirectWrite unexpected font axis count %d", axisCount)
	}
	ranges := make([]dwFontAxisRange, axisCount)
	hr = int32(comCall(resource, dwSlotFontResourceGetFontAxisRange,
		uintptr(unsafe.Pointer(&ranges[0])), uintptr(axisCount)))
	runtime.KeepAlive(ranges)
	if hr < 0 {
		return 0, fmt.Errorf("text: DirectWrite GetFontAxisRanges: 0x%08x", uint32(hr))
	}

	dwTagWght := bits.ReverseBytes32(uint32(tagWght))
	dwTagOpsz := bits.ReverseBytes32(uint32(tagOpsz))
	var (
		axisValues [2]dwFontAxisValue
		nAxes      uint32
		seenWght   bool
		seenOpsz   bool
	)
	for _, rng := range ranges {
		switch rng.axisTag {
		case dwTagWght:
			if wght > 0 && !seenWght {
				axisValues[nAxes] = dwFontAxisValue{
					axisTag: rng.axisTag,
					value:   min(max(wght, rng.minValue), rng.maxValue),
				}
				nAxes++
				seenWght = true
			}
		case dwTagOpsz:
			if opsz > 0 && !seenOpsz {
				axisValues[nAxes] = dwFontAxisValue{
					axisTag: rng.axisTag,
					value:   min(max(opsz, rng.minValue), rng.maxValue),
				}
				nAxes++
				seenOpsz = true
			}
		}
	}
	if nAxes == 0 {
		return fontFace, nil
	}
	var inst uintptr
	hr = int32(comCall(resource, dwSlotFontResourceCreateFontFace,
		0, uintptr(unsafe.Pointer(&axisValues[0])), uintptr(nAxes),
		uintptr(unsafe.Pointer(&inst)),
	))
	runtime.KeepAlive(&axisValues)
	if hr < 0 || inst == 0 {
		return 0, fmt.Errorf("text: DirectWrite CreateFontFace(axes=%d): 0x%08x", nAxes, uint32(hr))
	}
	return inst, nil
}

// hasTable probes whether the font face contains tag without copying its payload.
// Memory-mapped system fonts may return tableContext == 0, so ReleaseFontTable
// is only called when ctx is non-zero.
func (d *dwFace) hasTable(tag ot.Tag) bool {
	defer runtime.KeepAlive(d)
	dwTag := bits.ReverseBytes32(uint32(tag))
	var data, ctx uintptr
	var size uint32
	var exists int32
	hr := int32(comCall(d.face, dwSlotFontFaceTryGetFontTable,
		uintptr(dwTag),
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&ctx)),
		uintptr(unsafe.Pointer(&exists)),
	))
	if ctx != 0 {
		comCall(d.face, dwSlotFontFaceReleaseFontTable, ctx)
	}
	return hr >= 0 && exists != 0
}

// table copies one OpenType table out of DirectWrite into an owned Go byte slice
// and immediately pairs ReleaseFontTable whenever tableContext is non-zero.
func (d *dwFace) table(tag ot.Tag) []byte {
	defer runtime.KeepAlive(d)
	dwTag := bits.ReverseBytes32(uint32(tag))
	var data, ctx uintptr
	var size uint32
	var exists int32
	hr := int32(comCall(d.face, dwSlotFontFaceTryGetFontTable,
		uintptr(dwTag),
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&ctx)),
		uintptr(unsafe.Pointer(&exists)),
	))
	if ctx != 0 {
		defer comCall(d.face, dwSlotFontFaceReleaseFontTable, ctx)
	}
	if hr < 0 || exists == 0 || data == 0 || size == 0 {
		return nil
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice((*byte)(nativePtr(data)), size))
	return out
}

func (d *dwFace) shapingFont() (*font.Font, error) {
	return shapingFont(d.table, d.hasTable)
}

// extents returns unhinted design glyph extents in font units, matching
// go-text's coordinate convention (YBearing is top, Height is negative).
func (d *dwFace) extents(gid font.GID) (font.GlyphExtents, bool) {
	defer runtime.KeepAlive(d)
	if gid > math.MaxUint16 {
		return font.GlyphExtents{}, false
	}
	g := uint16(gid)
	var gm dwGlyphMetrics
	hr := int32(comCall(d.face, dwSlotFontFaceGetDesignGlyphMetrics,
		uintptr(unsafe.Pointer(&g)), 1, uintptr(unsafe.Pointer(&gm)), 0))
	if hr < 0 {
		return font.GlyphExtents{}, false
	}
	w := int64(gm.advanceWidth) - int64(gm.leftSideBearing) - int64(gm.rightSideBearing)
	h := int64(gm.advanceHeight) - int64(gm.topSideBearing) - int64(gm.bottomSideBearing)
	if w <= 0 || h <= 0 {
		return font.GlyphExtents{}, false
	}
	top := int64(gm.verticalOriginY) - int64(gm.topSideBearing)
	return font.GlyphExtents{
		XBearing: float32(gm.leftSideBearing),
		YBearing: float32(top),
		Width:    float32(w),
		Height:   float32(-h),
	}, true
}

// rasterizeDW renders gid with DirectWrite NATURAL_SYMMETRIC grayscale AA
// (DWRITE_TEXTURE_ALIASED_1x1, 17-level linear coverage in 8-bit pixels) using
// a retained reference whose face stays alive for the duration of the call,
// then applies the foreground luminance tone LUT in place when tone > 0.
// Returned offsets (offsetX, offsetY) are the hinted texture bounds relative
// to the baseline pen position (y down).
func rasterizeDW(ref *dwReleaseRefs, gid font.GID, emSize, shift float32, oblique, bold bool, tone uint8, scratch *[]byte) (*image.Alpha, int, int, bool) {
	if ref == nil || gid > math.MaxUint16 || !(emSize > 0) {
		return nil, 0, 0, false
	}
	face := ref.face.Load()
	_, factory2, err := getDWriteFactory()
	if face == 0 || err != nil || factory2 == 0 {
		return nil, 0, 0, false
	}
	indices := [1]uint16{uint16(gid)}
	advances := [1]float32{0}
	offsets := [1]dwGlyphOffset{{0, 0}}
	run := dwGlyphRun{
		fontFace:      face,
		fontEmSize:    emSize,
		glyphCount:    1,
		glyphIndices:  uintptr(unsafe.Pointer(&indices[0])),
		glyphAdvances: uintptr(unsafe.Pointer(&advances[0])),
		glyphOffsets:  uintptr(unsafe.Pointer(&offsets[0])),
	}
	var transform *dwMatrix
	if oblique {
		tx := dwMatrix{m11: 1, m21: -obliqueSkew, m22: 1}
		transform = &tx
	}
	analysis, hr := dwCreateGlyphRunAnalysis(
		factory2, &run, transform,
		dwRenderingModeNaturalSymmetric, dwMeasuringModeNatural,
		dwGridFitModeEnabled, dwAntialiasModeGrayscale,
		shift, 0,
	)
	runtime.KeepAlive(&indices)
	runtime.KeepAlive(&advances)
	runtime.KeepAlive(&offsets)
	runtime.KeepAlive(transform)
	runtime.KeepAlive(ref)
	if hr < 0 || analysis == 0 {
		return nil, 0, 0, false
	}
	defer comRelease(analysis)

	var bounds dwRect
	hrBounds := int32(comCall(analysis, dwSlotAnalysisGetAlphaTextureBounds,
		dwTextureAliased1x1, uintptr(unsafe.Pointer(&bounds))))
	if hrBounds < 0 {
		return nil, 0, 0, false
	}
	w := int(bounds.right - bounds.left)
	h := int(bounds.bottom - bounds.top)
	if w <= 0 || h <= 0 || w > maxMask || h > maxMask {
		return nil, 0, 0, false
	}
	if !bold {
		mask := image.NewAlpha(image.Rect(0, 0, w, h))
		hrTex := int32(comCall(analysis, dwSlotAnalysisCreateAlphaTexture,
			dwTextureAliased1x1, uintptr(unsafe.Pointer(&bounds)),
			uintptr(unsafe.Pointer(&mask.Pix[0])), uintptr(len(mask.Pix))))
		runtime.KeepAlive(mask.Pix)
		if hrTex < 0 {
			return nil, 0, 0, false
		}
		applyGlyphTone(mask.Pix, tone)
		return mask, int(bounds.left), int(bounds.top), true
	}

	var localScratch []byte
	if scratch == nil {
		scratch = &localScratch
	}
	need := w * h
	if cap(*scratch) < need {
		*scratch = make([]byte, need)
	}
	src := (*scratch)[:need]
	hrTex := int32(comCall(analysis, dwSlotAnalysisCreateAlphaTexture,
		dwTextureAliased1x1, uintptr(unsafe.Pointer(&bounds)),
		uintptr(unsafe.Pointer(&src[0])), uintptr(len(src))))
	runtime.KeepAlive(src)
	if hrTex < 0 {
		return nil, 0, 0, false
	}
	radius := emSize / 48
	pad := int(math.Ceil(float64(radius)))
	outW, outH := w+2*pad, h+2*pad
	if outW > maxMask || outH > maxMask {
		return nil, 0, 0, false
	}
	mask := image.NewAlpha(image.Rect(0, 0, outW, outH))
	dilateMask(mask.Pix, src, w, h, outW, radius, pad)
	applyGlyphTone(mask.Pix, tone)
	return mask, int(bounds.left) - pad, int(bounds.top) - pad, true
}

type dilateTap struct {
	dx, dy int
	weight uint32 // fixed-point 0..256
}

// dilateMask expands src into dst using a circular disk kernel of radius
// (emSize/48), producing the morphological union of fill and rounded stroke
// without needing outline tables or altering shaping advances.
func dilateMask(dst, src []byte, srcW, srcH, dstW int, radius float32, pad int) {
	var inlineTaps [25]dilateTap
	side := 2*pad + 1
	taps := inlineTaps[:0]
	if side*side > len(inlineTaps) {
		taps = make([]dilateTap, 0, side*side)
	}
	for dy := -pad; dy <= pad; dy++ {
		for dx := -pad; dx <= pad; dx++ {
			d := math.Hypot(float64(dx), float64(dy))
			w := float64(radius) - d + 1
			if w <= 0 {
				continue
			}
			if w > 1 {
				w = 1
			}
			taps = append(taps, dilateTap{
				dx:     dx,
				dy:     dy,
				weight: uint32(math.Round(w * 256)),
			})
		}
	}
	for sy := range srcH {
		row := src[sy*srcW : (sy+1)*srcW]
		for sx, v := range row {
			if v == 0 {
				continue
			}
			baseX, baseY := sx+pad, sy+pad
			sv := uint32(v)
			for _, tap := range taps {
				di := (baseY+tap.dy)*dstW + (baseX + tap.dx)
				cand := uint8((sv*tap.weight + 128) >> 8)
				if cand > dst[di] {
					dst[di] = cand
				}
			}
		}
	}
}
