package text

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype/tables"
)

const (
	// ftFaceCacheCap bounds the number of private FT_Face handles retained per
	// GlyphRasterizer instance.
	ftFaceCacheCap = 64

	// ftMaxVarAxes guards against malformed fvar tables declaring excessive axes.
	ftMaxVarAxes = 64

	// ftMinCharSize26_6 is 1.0 px (1 pt at 72 DPI). FreeType clamps smaller
	// char sizes passed to FT_Set_Char_Size up to 1 pt, so sub-pixel sizes use
	// 1 px plus a scaling matrix instead.
	ftMinCharSize26_6 = 64
)

// ftMatrix mirrors FreeType's FT_Matrix on Linux LP64 (16.16 fixed-point).
type ftMatrix struct {
	xx, xy, yx, yy int64
}

type sceneGlyphArgs struct {
	gid    font.GID
	emSize float32
	shift  float32
	tone   uint8
}

// ftFaceSpec is the immutable, pointer-free descriptor published to
// rasterFaceSpec so a lock-free GlyphRasterizer can open and cache private
// FT_Face handles in its own FT_Library without referencing FontSystem state.
type ftFaceSpec struct {
	path      string
	index     int
	varCoords []int64
	key       ftFaceCacheKey
}

func newFTFaceSpec(path string, index int, varCoords []int64) *ftFaceSpec {
	var coords []int64
	if len(varCoords) > 0 {
		coords = slices.Clone(varCoords)
	}
	spec := &ftFaceSpec{
		path:      path,
		index:     index,
		varCoords: coords,
	}
	spec.key = computeFTFaceCacheKey(path, index, coords)
	return spec
}

type ftFaceCacheKey struct {
	path   string
	index  int
	coords string
}

func computeFTFaceCacheKey(path string, index int, varCoords []int64) ftFaceCacheKey {
	var coords string
	if len(varCoords) > 0 {
		buf := make([]byte, 0, len(varCoords)*8)
		for _, c := range varCoords {
			buf = binary.LittleEndian.AppendUint64(buf, uint64(c))
		}
		coords = string(buf)
	}
	return ftFaceCacheKey{
		path:   path,
		index:  index,
		coords: coords,
	}
}

func (s *ftFaceSpec) cacheKey() ftFaceCacheKey {
	if s == nil {
		return ftFaceCacheKey{}
	}
	return s.key
}

// ftFaceCache wraps fixedLRU with a fixed capacity of ftFaceCacheCap and invokes
// closeFn whenever an entry is replaced, evicted, or closed.
type ftFaceCache[V comparable] struct {
	lru     fixedLRU[ftFaceCacheKey, V]
	closeFn func(V)
}

func (c *ftFaceCache[V]) init(closeFn func(V)) {
	c.lru.cap = ftFaceCacheCap
	c.closeFn = closeFn
}

func (c *ftFaceCache[V]) len() int {
	return c.lru.len()
}

func (c *ftFaceCache[V]) get(spec *ftFaceSpec) (V, bool) {
	return c.lru.get(spec.cacheKey())
}

func (c *ftFaceCache[V]) put(spec *ftFaceSpec, v V) {
	if c.lru.cap <= 0 {
		c.lru.cap = ftFaceCacheCap
	}
	key := spec.cacheKey()
	if old, exists := c.lru.get(key); exists {
		_, _, _ = c.lru.put(key, v)
		if old != v && c.closeFn != nil {
			c.closeFn(old)
		}
		return
	}
	_, evicted, ok := c.lru.put(key, v)
	if ok && c.closeFn != nil {
		c.closeFn(evicted)
	}
}

func (c *ftFaceCache[V]) closeAll() {
	for i := range c.lru.slots {
		if c.closeFn != nil {
			c.closeFn(c.lru.slots[i].v)
		}
		var zero V
		c.lru.slots[i].v = zero
	}
	c.lru.slots = nil
}

// ftVersionSupported requires FreeType >= 2.10 so automatic overlap contour
// detection is available without unconditionally forcing FT_OUTLINE_OVERLAP.
func ftVersionSupported(major, minor int32) bool {
	return major == 2 && minor >= 10
}

// validFTFaceIndex limits face indices to the lower 16 bits used for TTC faces.
func validFTFaceIndex(index int) bool {
	return index >= 0 && index <= 0xffff
}

// varCoordsFromFvar parses an OpenType fvar table and returns 16.16 FT_Fixed
// design coordinates in declared axis order when wght or opsz applies.
func varCoordsFromFvar(fvarRaw []byte, wght, opsz float32) ([]int64, bool, error) {
	fv, _, err := tables.ParseFvar(fvarRaw)
	if err != nil {
		return nil, false, err
	}
	axes := fv.FvarRecords.Axis
	if len(axes) == 0 {
		return nil, false, nil
	}
	if len(axes) > ftMaxVarAxes {
		return nil, false, fmt.Errorf("text: FreeType: unexpected font axis count %d", len(axes))
	}
	coords := make([]int64, len(axes))
	var (
		applied  bool
		seenWght bool
		seenOpsz bool
	)
	for i, axis := range axes {
		lo := float64(min(axis.Minimum, axis.Maximum))
		hi := float64(max(axis.Minimum, axis.Maximum))
		val := float64(axis.Default)
		switch axis.Tag {
		case tagWght:
			if !seenWght && isPositiveFinite(wght) {
				val = float64(wght)
				seenWght = true
				applied = true
			}
		case tagOpsz:
			if !seenOpsz && isPositiveFinite(opsz) {
				val = float64(opsz)
				seenOpsz = true
				applied = true
			}
		}
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return nil, false, errors.New("text: FreeType: non-finite variation axis coordinate")
		}
		clamped := min(max(val, lo), hi)
		coords[i] = int64(math.Round(clamped * 65536.0))
	}
	if !applied {
		return nil, false, nil
	}
	return coords, true, nil
}

func isPositiveFinite(v float32) bool {
	f := float64(v)
	return f > 0 && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// ftSizeAndMatrix computes the 26.6 char size for FT_Set_Char_Size (at 72 DPI)
// and an optional FT_Matrix. Sub-pixel sizes (< 1.0 px) use a 1.0 px char size
// with matrix scaling to bypass FreeType's 1 pt minimum clamp.
func ftSizeAndMatrix(emSize float32, oblique bool) (charSize26_6 int64, mat ftMatrix, useMat, ok bool) {
	if !isPositiveFinite(emSize) || emSize > maxFontSize {
		return 0, ftMatrix{}, false, false
	}
	if emSize >= 1.0 {
		sz := max(int64(math.Round(float64(emSize)*64.0)), ftMinCharSize26_6)
		if !oblique {
			return sz, ftMatrix{}, false, true
		}
		return sz, ftMatrix{
			xx: 65536,
			xy: int64(math.Round(obliqueSkew * 65536.0)),
			yy: 65536,
		}, true, true
	}
	scale := int64(math.Round(float64(emSize) * 65536.0))
	if scale <= 0 {
		return 0, ftMatrix{}, false, false
	}
	var xy int64
	if oblique {
		xy = int64(math.Round(float64(emSize) * obliqueSkew * 65536.0))
	}
	return ftMinCharSize26_6, ftMatrix{
		xx: scale,
		xy: xy,
		yy: scale,
	}, true, true
}

func ftAbsPitch(pitch int32) int64 {
	p := int64(pitch)
	if p < 0 {
		return -p
	}
	return p
}

// ftCopyBitmapRows copies a width x rows 8-bit grayscale FreeType bitmap into a
// tightly packed top-down destination buffer. Negative pitch means FreeType
// stores the bottom scanline at src[0] and the top scanline at the highest row.
func ftCopyBitmapRows(dst, src []byte, width, rows int, pitch int32) bool {
	if width <= 0 || rows <= 0 || pitch == 0 {
		return false
	}
	stride64 := ftAbsPitch(pitch)
	if stride64 < int64(width) {
		return false
	}
	needDst := int64(width) * int64(rows)
	needSrc := int64(rows-1)*stride64 + int64(width)
	if int64(len(dst)) < needDst || int64(len(src)) < needSrc {
		return false
	}
	stride := int(stride64)
	if pitch > 0 && stride == width {
		copy(dst[:int(needDst)], src[:int(needDst)])
		return true
	}
	for y := range rows {
		srcY := y
		if pitch < 0 {
			srcY = rows - 1 - y
		}
		srcOff := srcY * stride
		dstOff := y * width
		copy(dst[dstOff:dstOff+width], src[srcOff:srcOff+width])
	}
	return true
}
