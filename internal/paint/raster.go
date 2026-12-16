package paint

import (
	"encoding/binary"
	"image"
	"math"
	"sort"
	"sync"
	"unsafe"

	"github.com/linuxsong/ambi/internal/scene"
)

// MaxSize is the largest side of a rasterized image in pixels; larger
// regions are not rasterized.
const MaxSize = 8192

// inlineGradientStops is the stack capacity for gradient stops before falling
// back to a heap slice.
const inlineGradientStops = 8

// Stop is a gradient color stop: Color at Offset in [0, 1] along the
// gradient line or radius.
type Stop struct {
	Offset float64
	Color  scene.Color
}

// Gradient is a linear or radial gradient in physical pixels.
// When Radial is false, it is a linear gradient from (X0, Y0) to (X1, Y1);
// if HasMatrix is true, [A B; C D] is the linear matrix mapping user
// coordinates to physical pixels, so gradient isolines follow user-space
// orthogonal projection (normal transformed by (M^-1)^T).
// When Radial is true, it is a radial gradient centered at (X0, Y0) with
// un-transformed radius Radius; if HasMatrix is true, the linear matrix
// [A B; C D] maps the gradient space to physical pixels (producing an
// elliptical gradient under non-uniform scaling or skew).
// Colors are interpolated alpha-premultiplied; before the first and after the
// last stop the end colors extend.
type Gradient struct {
	X0, Y0, X1, Y1 float64
	UX, UY         float64
	Radius         float64
	Radial         bool
	HasMatrix      bool
	HasUserDir     bool
	A, B, C, D     float64
	Stops          []Stop
}

// Paint colors a shape: Gradient when it is set, else Color. Colors are
// straight-alpha sRGB, as scene.Color.
type Paint struct {
	Color    scene.Color
	Gradient *Gradient
}

// Bounds returns the bounding box of s; ok is false when s is empty.
func (s *Shape) Bounds() (lo, hi Pt, ok bool) {
	if len(s.Pts) == 0 {
		return Pt{}, Pt{}, false
	}
	lo, hi = s.Pts[0], s.Pts[0]
	for _, p := range s.Pts[1:] {
		lo.X, lo.Y = min(lo.X, p.X), min(lo.Y, p.Y)
		hi.X, hi.Y = max(hi.X, p.X), max(hi.Y, p.Y)
	}
	return lo, hi, true
}

// Region returns the whole-pixel rectangle that covers s within clip
// (physical pixels): the area to rasterize. It is empty when they do not
// overlap.
func Region(s *Shape, clip scene.Rect) image.Rectangle {
	lo, hi, ok := s.Bounds()
	if !ok {
		return image.Rectangle{}
	}
	return BoxRegion(lo, hi, clip)
}

// BoxRegion returns the whole-pixel rectangle that covers the box lo-hi
// within clip. It is empty when they do not overlap.
func BoxRegion(lo, hi Pt, clip scene.Rect) image.Rectangle {
	x0 := max(lo.X, float64(clip.X))
	y0 := max(lo.Y, float64(clip.Y))
	x1 := min(hi.X, float64(clip.X+clip.W))
	y1 := min(hi.Y, float64(clip.Y+clip.H))
	if !(x1 > x0 && y1 > y0) {
		return image.Rectangle{}
	}
	r := image.Rect(int(math.Floor(x0)), int(math.Floor(y0)), int(math.Ceil(x1)), int(math.Ceil(y1)))
	if r.Empty() {
		return image.Rectangle{}
	}
	return r
}

// hasher is a 64-bit multiply-xorshift hash over words.
type hasher uint64

func (h *hasher) word(v uint64) {
	x := (uint64(*h) ^ v) * 0x9e3779b97f4a7c15
	*h = hasher(x ^ x>>29)
}

func (h *hasher) f32(v float32) { h.word(uint64(math.Float32bits(v))) }

// q quantizes a coordinate relative to an origin to 1/64 pixel, so the same
// shape moved by whole pixels hashes the same despite rounding.
func (h *hasher) q(v, origin float64) {
	d := max(-1e12, min(1e12, v-origin))
	h.word(uint64(int64(math.Round(d * 64))))
}

func (h *hasher) sum() uint64 {
	// splitmix64 finalizer
	x := uint64(*h)
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

func normZero(v float64) float64 {
	if v == 0 {
		return 0
	}
	return v
}

func (h *hasher) matrix2x2(g *Gradient) {
	a, b, c, d := 1.0, 0.0, 0.0, 1.0
	if g.HasMatrix {
		a, b, c, d = normZero(g.A), normZero(g.B), normZero(g.C), normZero(g.D)
	}
	h.word(math.Float64bits(a))
	h.word(math.Float64bits(b))
	h.word(math.Float64bits(c))
	h.word(math.Float64bits(d))
}

// paint adds p with gradient coordinates relative to (ox, oy).
func (h *hasher) paint(p Paint, ox, oy float64) {
	if g := p.Gradient; g != nil {
		// A sub-grid change in either the origin or the projection vector
		// can reverse the color at a pixel center.
		h.word(math.Float64bits(normZero(g.X0 - ox)))
		h.word(math.Float64bits(normZero(g.Y0 - oy)))
		if g.Radial {
			h.word(3)
			h.word(math.Float64bits(g.Radius))
		} else {
			h.word(1)
			h.word(math.Float64bits(normZero(g.X1 - g.X0)))
			h.word(math.Float64bits(normZero(g.Y1 - g.Y0)))
			if g.HasMatrix {
				if g.HasUserDir {
					h.word(1)
					h.word(math.Float64bits(normZero(g.UX)))
					h.word(math.Float64bits(normZero(g.UY)))
				} else {
					h.word(0)
				}
			}
		}
		h.matrix2x2(g)
		var inline [inlineGradientStops]Stop
		stops := prepareStops(g, &inline)
		h.word(uint64(len(stops)))
		for _, st := range stops {
			h.word(math.Float64bits(st.Offset))
			h.f32(st.Color.R)
			h.f32(st.Color.G)
			h.f32(st.Color.B)
			h.f32(st.Color.A)
		}
		return
	}
	h.word(2)
	h.f32(p.Color.R)
	h.f32(p.Color.G)
	h.f32(p.Color.B)
	h.f32(p.Color.A)
}

type eoEdge struct {
	y0, y1, x0, x1, dxdy float64
}

// scratch is what coverage needs, kept across calls.
type scratch struct {
	buf, tmp  []Pt
	mask      image.Alpha
	rowDiff   []float64 // per-column signed coverage deltas for a single scanline
	eoEdges   []eoEdge
	eoBuckets []int
	eoNext    []int
	eoActive  []int
	eoYs      []float64

	uGrid        unionGrid
	uBuckets     []int32
	uLeftBuckets []int32
	uEdges       []unionHybridEdge
	uNext        []int32
	uLeftEvents  []unionLeftEvent
	uLeftNext    []int32
	uActive      []unionActive
	uRowEvents   []unionLeftEvent
	uYs          []float64
	uSlab        []unionSlabEdge
	uMinBot      []float64
	uCrossings   []unionCrossing
	uRowDiff     []int64
	uLocalEdges  []unionHybridEdge
	uLocalNext   []int32
	uLocalEvs    []unionLeftEvent
	uLocalEvNext []int32

	// Windowed nonzero band screening scratch buffers.
	wSlabIn     []int
	wLeftDelta  []int
	wEdgeDelta  []int
	wSnapDiff   []int64
	wEdgeK0     []int32
	wEdgeK1     []int32
	wEdgeNext   []int32
	wWinHead    []int32
	wWinActive  []int32
	wCandEdges  []int32
	wCompEdges  []int32
	wEdgeB0     []int32
	wEdgeLo     []float64
	wEdgeHi     []float64
	wMaxRight   []int32
	wBucketComp []int32
	wCompRemap  []int32
	wComps      []winComp
}

var scratches = sync.Pool{New: func() any { return new(scratch) }}

// Pool retention caps for scratch buffers (sized to keep typical tile/path
// workspaces hot while releasing unusually large allocations back to GC).
const (
	maxPooledMaskPix       = 256 * 1024
	maxPooledScratchPts    = 8192
	maxPooledScratchFloat  = 16384
	maxPooledScratchSmall  = 4096
	maxPooledScratchMedium = 8192
	maxPooledScratchLarge  = 16384
	maxPooledWinEdges      = 8192
	maxPooledWinSlabs      = 8192
	maxPooledWinWindows    = 1024
	maxPooledWinBuckets    = 1024
)

func sliceCapBytes[T any](s []T) int {
	var zero T
	return cap(s) * int(unsafe.Sizeof(zero))
}

func scratchCapBytes(sc *scratch) int {
	if sc == nil {
		return 0
	}
	return sliceCapBytes(sc.buf) + sliceCapBytes(sc.tmp) + cap(sc.mask.Pix) +
		sliceCapBytes(sc.rowDiff) + sliceCapBytes(sc.eoEdges) + sliceCapBytes(sc.eoBuckets) +
		sliceCapBytes(sc.eoNext) + sliceCapBytes(sc.eoActive) + sliceCapBytes(sc.eoYs) +
		sliceCapBytes(sc.uGrid.edges) + sliceCapBytes(sc.uGrid.gridHeads) +
		sliceCapBytes(sc.uGrid.colHeads) + sliceCapBytes(sc.uGrid.tileBase) +
		sliceCapBytes(sc.uGrid.gridNext) + sliceCapBytes(sc.uGrid.gridEdge) +
		sliceCapBytes(sc.uGrid.colEvs) + sliceCapBytes(sc.uGrid.colNext) +
		sliceCapBytes(sc.uBuckets) + sliceCapBytes(sc.uLeftBuckets) +
		sliceCapBytes(sc.uEdges) + sliceCapBytes(sc.uNext) +
		sliceCapBytes(sc.uLeftEvents) + sliceCapBytes(sc.uLeftNext) +
		sliceCapBytes(sc.uActive) + sliceCapBytes(sc.uRowEvents) + sliceCapBytes(sc.uYs) +
		sliceCapBytes(sc.uSlab) + sliceCapBytes(sc.uMinBot) + sliceCapBytes(sc.uCrossings) +
		sliceCapBytes(sc.uRowDiff) + sliceCapBytes(sc.uLocalEdges) + sliceCapBytes(sc.uLocalNext) +
		sliceCapBytes(sc.uLocalEvs) + sliceCapBytes(sc.uLocalEvNext) +
		sliceCapBytes(sc.wSlabIn) + sliceCapBytes(sc.wLeftDelta) + sliceCapBytes(sc.wEdgeDelta) +
		sliceCapBytes(sc.wSnapDiff) + sliceCapBytes(sc.wEdgeK0) + sliceCapBytes(sc.wEdgeK1) +
		sliceCapBytes(sc.wEdgeNext) + sliceCapBytes(sc.wWinHead) + sliceCapBytes(sc.wWinActive) +
		sliceCapBytes(sc.wCandEdges) + sliceCapBytes(sc.wCompEdges) + sliceCapBytes(sc.wEdgeB0) +
		sliceCapBytes(sc.wEdgeLo) + sliceCapBytes(sc.wEdgeHi) + sliceCapBytes(sc.wMaxRight) +
		sliceCapBytes(sc.wBucketComp) + sliceCapBytes(sc.wCompRemap) + sliceCapBytes(sc.wComps)
}

// rowsWorkspacePlan defines exact per-slice capacity caps and the resulting worst-case
// total byte budget for a single parallel tile worker or nested clip worker.
type rowsWorkspacePlan struct {
	maskCap        int
	rowDiffCap     int
	bucketCap      int
	edgeAppCap     int
	edgeNextCap    int
	evAppCap       int
	evNextCap      int
	activeCap      int
	slabCap        int
	crossingCap    int
	minBotCap      int
	ysCap          int
	winSlabsCap    int
	winDeltaCap    int
	winHeadCap     int
	winEdgeMakeCap int
	winEdgeLoHiCap int
	winEdgeAppCap  int
	winSnapDiffCap int
	winBucket4Cap  int
	winCompsCap    int
	bytes          int
}

func roundUpSliceBytes(raw int) int {
	if raw <= 0 {
		return 0
	}
	if raw > 32768 {
		return (raw + 8191) &^ 8191
	}
	// Conservative upper bound covering all Go small size classes (max step <= 25% + 32 B).
	return min(32768, raw+raw/4+32)
}

func planSliceBudget(maxLen, elemSize int, isAppend bool) (maxCap, maxBytes int) {
	if maxLen <= 0 || elemSize <= 0 {
		return 0, 0
	}
	nextCap := maxLen
	if isAppend {
		switch {
		case maxLen == 1:
			nextCap = 1
		case maxLen-1 < 256:
			nextCap = 2 * (maxLen - 1)
		default:
			nextCap = (maxLen - 1) + ((maxLen-1)+3*256)>>2
		}
	}
	if nextCap > maxParWorkspaceBytes/elemSize {
		return 0, maxParWorkspaceBytes + 1
	}
	maxBytes = roundUpSliceBytes(nextCap * elemSize)
	return maxBytes / elemSize, maxBytes
}

func planRowsWorkspace(maxEdges, maxEvs int, isClip bool) rowsWorkspacePlan {
	if isClip && maxEdges <= 0 {
		return rowsWorkspacePlan{}
	}
	const maxPlanElems = maxParWorkspaceBytes / 8
	if maxEdges < 0 || maxEvs < 0 || maxEdges > maxPlanElems || maxEvs > maxPlanElems {
		return rowsWorkspacePlan{bytes: maxParWorkspaceBytes + 1}
	}
	var p rowsWorkspacePlan
	add := func(maxLen, elemSize int, isAppend bool) int {
		if p.bytes > maxParWorkspaceBytes || maxLen <= 0 {
			return 0
		}
		mc, mb := planSliceBudget(maxLen, elemSize, isAppend)
		if mb > maxParWorkspaceBytes-p.bytes {
			p.bytes = maxParWorkspaceBytes + 1
			return 0
		}
		p.bytes += mb
		return mc
	}

	p.maskCap = TileSize * TileSize
	p.bytes += TileSize * TileSize
	p.rowDiffCap = add(TileSize+2, 8, false)
	if isClip {
		p.bucketCap = add(TileSize, 4, false)
		add(TileSize, 4, false) // uBuckets + uLeftBuckets
	}
	if maxEdges > 0 {
		p.edgeAppCap = add(maxEdges, int(unsafe.Sizeof(unionHybridEdge{})), true)
		p.edgeNextCap = add(maxEdges, 4, true)
		p.activeCap = add(maxEdges, int(unsafe.Sizeof(unionActive{})), true)
		p.slabCap = add(maxEdges, int(unsafe.Sizeof(unionSlabEdge{})), true)
		p.minBotCap = add(maxEdges, 8, false)
		if maxEdges >= 2 {
			p.crossingCap = add(maxEdges, int(unsafe.Sizeof(unionCrossing{})), true)
		}
	}
	if maxEvs > 0 {
		p.evAppCap = add(maxEvs, int(unsafe.Sizeof(unionLeftEvent{})), true)
		p.evNextCap = add(maxEvs, 4, true)
		add(maxEvs, int(unsafe.Sizeof(unionLeftEvent{})), true) // uRowEvents
	}
	if maxEdges > 0 || maxEvs > 0 {
		p.ysCap = add(2*maxEdges+maxEvs+2, 8, true)
	}
	if maxEdges >= minWinEdges {
		nWin := min(maxEdges, maxWinEdges)
		slabsWin := min(maxWinSlabs, 2*maxEdges+maxEvs+1)
		numWin := (slabsWin + winStrideY - 1) / winStrideY
		intSz := int(unsafe.Sizeof(int(0)))
		p.winSlabsCap = add(slabsWin, intSz, false)
		p.winDeltaCap = add(slabsWin+1, intSz, false)
		add(slabsWin+1, intSz, false) // wLeftDelta + wEdgeDelta
		p.winHeadCap = add(numWin, 4, false)
		p.winEdgeMakeCap = add(nWin, 4, false)
		for range 4 {
			add(nWin, 4, false) // wEdgeK1, wEdgeNext, wEdgeB0, wCompEdges
		}
		p.winEdgeLoHiCap = add(nWin, 8, false)
		add(nWin, 8, false) // wEdgeHi
		p.winEdgeAppCap = add(nWin, 4, true)
		add(nWin, 4, true) // wCandEdges
		p.winSnapDiffCap = add(TileSize+2, 8, false)
		winBuckets := TileSize*winSubX + 2
		p.winBucket4Cap = add(winBuckets, 4, false)
		add(winBuckets, 4, false)
		add(winBuckets, 4, false) // wBucketComp, wCompRemap
		p.winCompsCap = add(winBuckets, int(unsafe.Sizeof(winComp{})), false)
	}
	return p
}

// trimScratchForParallel enforces the unified batch workspace plan on sc: slices
// unused by the worker mode are released, and retained buffers are capped to the
// exact limits covered by p so retained and newly grown capacities never stack.
func trimScratchForParallel(sc *scratch, p rowsWorkspacePlan, isClip bool) {
	if sc == nil {
		return
	}
	sc.buf, sc.tmp, sc.rowDiff = nil, nil, nil
	sc.eoEdges, sc.eoBuckets, sc.eoNext, sc.eoActive, sc.eoYs = nil, nil, nil, nil, nil
	sc.uGrid = unionGrid{}
	if p.maskCap <= 0 || cap(sc.mask.Pix) > p.maskCap {
		sc.mask = image.Alpha{}
	}
	sc.uRowDiff = capScratchSlice(sc.uRowDiff, p.rowDiffCap)
	if isClip {
		sc.uLocalEdges, sc.uLocalNext = nil, nil
		sc.uLocalEvs, sc.uLocalEvNext = nil, nil
		sc.uBuckets = capScratchSlice(sc.uBuckets, p.bucketCap)
		sc.uLeftBuckets = capScratchSlice(sc.uLeftBuckets, p.bucketCap)
		sc.uEdges = capScratchSlice(sc.uEdges, p.edgeAppCap)
		sc.uNext = capScratchSlice(sc.uNext, p.edgeNextCap)
		sc.uLeftEvents = capScratchSlice(sc.uLeftEvents, p.evAppCap)
		sc.uLeftNext = capScratchSlice(sc.uLeftNext, p.evNextCap)
	} else {
		sc.uBuckets, sc.uLeftBuckets = nil, nil
		sc.uEdges, sc.uNext = nil, nil
		sc.uLeftEvents, sc.uLeftNext = nil, nil
		sc.uLocalEdges = capScratchSlice(sc.uLocalEdges, p.edgeAppCap)
		sc.uLocalNext = capScratchSlice(sc.uLocalNext, p.edgeNextCap)
		sc.uLocalEvs = capScratchSlice(sc.uLocalEvs, p.evAppCap)
		sc.uLocalEvNext = capScratchSlice(sc.uLocalEvNext, p.evNextCap)
	}
	sc.uRowEvents = capScratchSlice(sc.uRowEvents, p.evAppCap)
	sc.uActive = capScratchSlice(sc.uActive, p.activeCap)
	sc.uSlab = capScratchSlice(sc.uSlab, p.slabCap)
	sc.uMinBot = capScratchSlice(sc.uMinBot, p.minBotCap)
	sc.uCrossings = capScratchSlice(sc.uCrossings, p.crossingCap)
	sc.uYs = capScratchSlice(sc.uYs, p.ysCap)

	sc.wSlabIn = capScratchSlice(sc.wSlabIn, p.winSlabsCap)
	sc.wLeftDelta = capScratchSlice(sc.wLeftDelta, p.winDeltaCap)
	sc.wEdgeDelta = capScratchSlice(sc.wEdgeDelta, p.winDeltaCap)
	sc.wWinHead = capScratchSlice(sc.wWinHead, p.winHeadCap)
	sc.wEdgeK0 = capScratchSlice(sc.wEdgeK0, p.winEdgeMakeCap)
	sc.wEdgeK1 = capScratchSlice(sc.wEdgeK1, p.winEdgeMakeCap)
	sc.wEdgeNext = capScratchSlice(sc.wEdgeNext, p.winEdgeMakeCap)
	sc.wEdgeB0 = capScratchSlice(sc.wEdgeB0, p.winEdgeMakeCap)
	sc.wCompEdges = capScratchSlice(sc.wCompEdges, p.winEdgeMakeCap)
	sc.wEdgeLo = capScratchSlice(sc.wEdgeLo, p.winEdgeLoHiCap)
	sc.wEdgeHi = capScratchSlice(sc.wEdgeHi, p.winEdgeLoHiCap)
	sc.wWinActive = capScratchSlice(sc.wWinActive, p.winEdgeAppCap)
	sc.wCandEdges = capScratchSlice(sc.wCandEdges, p.winEdgeAppCap)
	sc.wSnapDiff = capScratchSlice(sc.wSnapDiff, p.winSnapDiffCap)
	sc.wMaxRight = capScratchSlice(sc.wMaxRight, p.winBucket4Cap)
	sc.wBucketComp = capScratchSlice(sc.wBucketComp, p.winBucket4Cap)
	sc.wCompRemap = capScratchSlice(sc.wCompRemap, p.winBucket4Cap)
	sc.wComps = capScratchSlice(sc.wComps, p.winCompsCap)
}

func capScratchSlice[T any](s []T, maxCap int) []T {
	if maxCap <= 0 || cap(s) > maxCap {
		return nil
	}
	return s
}

func trimScratchForPool(sc *scratch) {
	if sc == nil {
		return
	}
	sc.buf = capScratchSlice(sc.buf, maxPooledScratchPts)
	sc.tmp = capScratchSlice(sc.tmp, maxPooledScratchPts)
	if cap(sc.mask.Pix) > maxPooledMaskPix {
		sc.mask = image.Alpha{}
	}
	sc.rowDiff = capScratchSlice(sc.rowDiff, maxPooledScratchSmall)
	sc.eoEdges = capScratchSlice(sc.eoEdges, maxPooledScratchLarge)
	sc.eoBuckets = capScratchSlice(sc.eoBuckets, maxPooledScratchSmall)
	sc.eoNext = capScratchSlice(sc.eoNext, maxPooledScratchLarge)
	sc.eoActive = capScratchSlice(sc.eoActive, maxPooledScratchLarge)
	sc.eoYs = capScratchSlice(sc.eoYs, maxPooledScratchFloat)

	sc.uGrid.edges = capScratchSlice(sc.uGrid.edges, maxPooledGridEdges)
	sc.uGrid.gridHeads = capScratchSlice(sc.uGrid.gridHeads, unionMaxGridTiles)
	sc.uGrid.colHeads = capScratchSlice(sc.uGrid.colHeads, unionMaxGridTiles)
	sc.uGrid.tileBase = capScratchSlice(sc.uGrid.tileBase, unionMaxGridTiles)
	sc.uGrid.gridNext = capScratchSlice(sc.uGrid.gridNext, maxPooledGridLinks)
	sc.uGrid.gridEdge = capScratchSlice(sc.uGrid.gridEdge, maxPooledGridLinks)
	sc.uGrid.colEvs = capScratchSlice(sc.uGrid.colEvs, maxPooledGridLinks)
	sc.uGrid.colNext = capScratchSlice(sc.uGrid.colNext, maxPooledGridLinks)

	sc.uBuckets = capScratchSlice(sc.uBuckets, maxPooledScratchSmall)
	sc.uLeftBuckets = capScratchSlice(sc.uLeftBuckets, maxPooledScratchSmall)
	sc.uEdges = capScratchSlice(sc.uEdges, maxPooledScratchLarge)
	sc.uNext = capScratchSlice(sc.uNext, maxPooledScratchLarge)
	sc.uLeftEvents = capScratchSlice(sc.uLeftEvents, maxPooledScratchMedium)
	sc.uLeftNext = capScratchSlice(sc.uLeftNext, maxPooledScratchMedium)
	sc.uActive = capScratchSlice(sc.uActive, maxPooledScratchMedium)
	sc.uRowEvents = capScratchSlice(sc.uRowEvents, maxPooledScratchMedium)
	sc.uYs = capScratchSlice(sc.uYs, maxPooledScratchFloat)
	sc.uSlab = capScratchSlice(sc.uSlab, maxPooledScratchLarge)
	sc.uMinBot = capScratchSlice(sc.uMinBot, maxPooledScratchFloat)
	sc.uCrossings = capScratchSlice(sc.uCrossings, maxPooledScratchLarge)
	sc.uRowDiff = capScratchSlice(sc.uRowDiff, maxPooledScratchSmall)
	sc.uLocalEdges = capScratchSlice(sc.uLocalEdges, maxPooledScratchLarge)
	sc.uLocalNext = capScratchSlice(sc.uLocalNext, maxPooledScratchLarge)
	sc.uLocalEvs = capScratchSlice(sc.uLocalEvs, maxPooledScratchMedium)
	sc.uLocalEvNext = capScratchSlice(sc.uLocalEvNext, maxPooledScratchMedium)

	sc.wSlabIn = capScratchSlice(sc.wSlabIn, maxPooledWinSlabs)
	sc.wLeftDelta = capScratchSlice(sc.wLeftDelta, maxPooledWinSlabs)
	sc.wEdgeDelta = capScratchSlice(sc.wEdgeDelta, maxPooledWinSlabs)
	sc.wSnapDiff = capScratchSlice(sc.wSnapDiff, maxPooledScratchSmall)
	sc.wEdgeK0 = capScratchSlice(sc.wEdgeK0, maxPooledWinEdges)
	sc.wEdgeK1 = capScratchSlice(sc.wEdgeK1, maxPooledWinEdges)
	sc.wEdgeNext = capScratchSlice(sc.wEdgeNext, maxPooledWinEdges)
	sc.wWinHead = capScratchSlice(sc.wWinHead, maxPooledWinWindows)
	sc.wWinActive = capScratchSlice(sc.wWinActive, maxPooledWinEdges)
	sc.wCandEdges = capScratchSlice(sc.wCandEdges, maxPooledWinEdges)
	sc.wCompEdges = capScratchSlice(sc.wCompEdges, maxPooledWinEdges)
	sc.wEdgeB0 = capScratchSlice(sc.wEdgeB0, maxPooledWinEdges)
	sc.wEdgeLo = capScratchSlice(sc.wEdgeLo, maxPooledWinEdges)
	sc.wEdgeHi = capScratchSlice(sc.wEdgeHi, maxPooledWinEdges)
	sc.wMaxRight = capScratchSlice(sc.wMaxRight, maxPooledWinBuckets)
	sc.wBucketComp = capScratchSlice(sc.wBucketComp, maxPooledWinBuckets)
	sc.wCompRemap = capScratchSlice(sc.wCompRemap, maxPooledWinBuckets)
	sc.wComps = capScratchSlice(sc.wComps, maxPooledWinBuckets)
}

func putScratch(sc *scratch) {
	if sc == nil {
		return
	}
	trimScratchForPool(sc)
	scratches.Put(sc)
}

// Rasterize fills s according to s.FillRule (nonzero by default) within region
// r (physical pixels) and colors the coverage with p. The result is
// alpha-premultiplied with bounds (0, 0)-(r.Dx(), r.Dy()); pixel (0, 0) is
// r.Min. It returns nil when r is empty or larger than MaxSize on a side.
func Rasterize(s *Shape, r image.Rectangle, p Paint) *image.RGBA {
	return RasterizeClipped(s, r, p, nil)
}

// RasterizeClipped is like Rasterize, further intersecting coverage with each
// polygon in clipPolys (in physical pixels).
func RasterizeClipped(s *Shape, r image.Rectangle, p Paint, clipPolys [][]Pt) *image.RGBA {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 || w > MaxSize || h > MaxSize {
		return nil
	}
	sc := scratches.Get().(*scratch)
	defer putScratch(sc)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if (s == nil || s.FillRule != FillEvenOdd) && len(clipPolys) == 0 && p.Gradient == nil {
		if sc.rasterizeSolidUnion(s, r, dst, p.Color) {
			return dst
		}
	}
	ox, oy := float64(r.Min.X), float64(r.Min.Y)
	mask := sc.coverage(s, nil, r.Min.X, r.Min.Y, w, h)
	if len(clipPolys) > 0 {
		applyClipPolys(mask, clipPolys, r.Min.X, r.Min.Y, w, h)
	}
	if p.Gradient != nil {
		shadeGradient(dst, mask, p.Gradient, ox, oy)
	} else {
		shadeSolid(dst, mask, p.Color)
	}
	return dst
}

// applyClipPolys multiplies mask coverage in place by each polygon's anti-aliased coverage.
func applyClipPolys(mask *image.Alpha, clipPolys [][]Pt, iox, ioy, w, h int) {
	applyClipPolysWithPlan(mask, clipPolys, iox, ioy, w, h, rowsWorkspacePlan{})
}

func applyClipPolysWithPlan(mask *image.Alpha, clipPolys [][]Pt, iox, ioy, w, h int, clipPlan rowsWorkspacePlan) {
	sc2 := scratches.Get().(*scratch)
	defer func() {
		if clipPlan.bytes > 0 && testTilesScratchHook != nil {
			testTilesScratchHook(-1, sc2, true)
		}
		putScratch(sc2)
	}()
	if clipPlan.bytes > 0 {
		trimScratchForParallel(sc2, clipPlan, true)
	}
	var cs Shape
	for _, poly := range clipPolys {
		if len(poly) < 3 {
			clear(mask.Pix)
			return
		}
		cs.Pts = poly
		cs.Ends = cs.Ends[:0]
		cs.Ends = append(cs.Ends, len(poly))
		cm := sc2.coverage(&cs, nil, iox, ioy, w, h)
		mp, cp := mask.Pix, cm.Pix
		for i := range mp {
			if mp[i] == 0 {
				continue
			}
			c := uint32(cp[i])
			switch c {
			case 0:
				mp[i] = 0
			case 255:
			default:
				mp[i] = uint8((uint32(mp[i])*c + 127) / 255)
			}
		}
	}
}

// Coverage rasterizes s according to s.FillRule within region r (physical
// pixels) into an alpha coverage mask with bounds (0, 0)-(r.Dx(), r.Dy()).
// Pixel (0, 0) corresponds to r.Min. It returns nil when r is empty or larger
// than MaxSize on a side. Precision matches finite IEEE-754 float64 world
// coordinates: integer region origins do not round through float64 before grid
// dispatch, while shapes whose world coordinates exceed 2^53 or near ±1e308
// cannot preserve sub-ULP pixel/width offsets without prior viewport clipping.
func Coverage(s *Shape, r image.Rectangle) *image.Alpha {
	w, h := r.Dx(), r.Dy()
	if s == nil || w <= 0 || h <= 0 || w > MaxSize || h > MaxSize {
		return nil
	}
	sc := scratches.Get().(*scratch)
	defer putScratch(sc)
	mask := sc.coverage(s, nil, r.Min.X, r.Min.Y, w, h)
	out := image.NewAlpha(image.Rect(0, 0, w, h))
	copy(out.Pix, mask.Pix)
	return out
}

// BlendCoverage rasterizes s according to s.FillRule within region r and
// composites the resulting coverage scaled by opacity over dst using
// source-over alpha blending. dst must cover (0, 0)-(r.Dx(), r.Dy()).
func BlendCoverage(dst *image.Alpha, s *Shape, r image.Rectangle, opacity float64) {
	if dst == nil || s == nil || !(opacity > 0) {
		return
	}
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 || w > MaxSize || h > MaxSize || dst.Rect.Dx() != w || dst.Rect.Dy() != h {
		return
	}
	op255 := uint32(max(0, min(255, opacity*255+0.5)))
	if op255 == 0 {
		return
	}
	sc := scratches.Get().(*scratch)
	defer putScratch(sc)
	mask := sc.coverage(s, nil, r.Min.X, r.Min.Y, w, h)
	blendAlphaOver(dst, mask.Pix, w, h, op255)
}

func blendAlphaOver(dst *image.Alpha, src []byte, w, h int, op255 uint32) {
	for y := range h {
		drow := dst.Pix[dst.PixOffset(dst.Rect.Min.X, dst.Rect.Min.Y+y):][:w]
		srow := src[y*w : y*w+w]
		for x := 0; x < w; x++ {
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(srow[x:]) == 0 {
				x += 7
				continue
			}
			m := uint32(srow[x])
			if m == 0 {
				continue
			}
			if op255 < 255 {
				m = (m*op255 + 127) / 255
				if m == 0 {
					continue
				}
			}
			if m == 255 || drow[x] == 0 {
				drow[x] = uint8(m)
				continue
			}
			d := uint32(drow[x])
			drow[x] = uint8(m + (d*(255-m)+127)/255)
		}
	}
}

// coverage fills s according to s.FillRule into a w×h mask, valid until the
// next call, whose pixel (0, 0) is (iox, ioy). When boxes is set, it holds
// each polygon's bounding box and polygons whose box misses the mask are
// skipped.
func (sc *scratch) coverage(s *Shape, boxes []box, iox, ioy, w, h int) *image.Alpha {
	if s != nil && s.FillRule == FillEvenOdd {
		return sc.coverageEvenOdd(s, boxes, iox, ioy, w, h)
	}
	return sc.coverageNonZero(s, boxes, iox, ioy, w, h)
}

// coverageEvenOdd rasterizes s using the SVG even-odd rule: each pixel row is
// partitioned into y-slabs with no interior edge endpoints, edges are paired by
// parity (2k..2k+1) to determine interior intervals before computing analytic
// trapezoidal pixel coverage, splitting edges at their actual
// intersections when parity changes within a slab.
func (sc *scratch) coverageEvenOdd(s *Shape, boxes []box, iox, ioy, w, h int) *image.Alpha {
	ox, oy := float64(iox), float64(ioy)
	n := w * h
	mask := &sc.mask
	if cap(mask.Pix) < n {
		mask.Pix = make([]byte, n)
	}
	mask.Pix, mask.Stride, mask.Rect = mask.Pix[:n], w, image.Rect(0, 0, w, h)

	if cap(sc.rowDiff) < w+2 {
		sc.rowDiff = make([]float64, w+2)
	}
	rowDiff := sc.rowDiff[:w+2]

	if cap(sc.eoBuckets) < h {
		sc.eoBuckets = make([]int, h)
	}
	buckets := sc.eoBuckets[:h]
	for i := range buckets {
		buckets[i] = -1
	}

	edges := sc.eoEdges[:0]
	next := sc.eoNext[:0]
	fh := float64(h)

	// Clipping a closed polygon against [-1, w+1]×[-1, h+1] only adds loops
	// strictly outside [0, w]×[0, h], preserving exact parity for every pixel
	// in the mask while keeping edge counts bounded.
	lim := box{-1, -1, float64(w) + 1, fh + 1}
	near := box{ox - 1, oy - 1, ox + float64(w) + 1, oy + fh + 1}
	buf, tmp := sc.buf, sc.tmp
	for i := range s.Polygons() {
		if boxes != nil {
			if b := boxes[i]; b.x1 < near.x0 || b.x0 > near.x1 || b.y1 < near.y0 || b.y0 > near.y1 {
				continue
			}
		}
		poly := s.Polygon(i)
		buf = buf[:0]
		for _, pt := range poly {
			buf = append(buf, Pt{pt.X - ox, pt.Y - oy})
		}
		buf, tmp = lim.clip(buf, tmp)
		if len(buf) < 3 {
			continue
		}
		prev := buf[len(buf)-1]
		for _, cur := range buf {
			a, b := prev, cur
			prev = cur
			if a.Y > b.Y {
				a, b = b, a
			}
			if b.Y <= 0 || a.Y >= fh || b.Y == a.Y {
				continue
			}
			if a.Y < 0 {
				t := -a.Y / (b.Y - a.Y)
				a.X += t * (b.X - a.X)
				a.Y = 0
			}
			if b.Y > fh {
				t := (fh - a.Y) / (b.Y - a.Y)
				b.X = a.X + t*(b.X-a.X)
				b.Y = fh
			}
			if b.Y <= a.Y {
				continue
			}
			dxdy := (b.X - a.X) / (b.Y - a.Y)
			idx := len(edges)
			edges = append(edges, eoEdge{y0: a.Y, y1: b.Y, x0: a.X, x1: b.X, dxdy: dxdy})
			row0 := max(0, min(h-1, int(math.Floor(a.Y))))
			next = append(next, buckets[row0])
			buckets[row0] = idx
		}
	}
	sc.buf, sc.tmp = buf, tmp
	sc.eoEdges, sc.eoNext = edges, next

	pix := mask.Pix
	if len(edges) == 0 {
		clear(pix)
		return mask
	}

	active := sc.eoActive[:0]
	ys := sc.eoYs[:0]
	slab := sc.uSlab[:0]

	for y := range h {
		fy := float64(y)
		fy1 := float64(y + 1)

		// Retire edges ending at or before fy, then append edges starting in row y.
		keep := 0
		for _, idx := range active {
			if edges[idx].y1 > fy {
				active[keep] = idx
				keep++
			}
		}
		active = active[:keep]
		for idx := buckets[y]; idx != -1; idx = next[idx] {
			if edges[idx].y1 > fy {
				active = append(active, idx)
			}
		}

		dst := pix[y*w : y*w+w]
		if len(active) < 2 {
			clear(dst)
			continue
		}

		clear(rowDiff)
		ys = append(ys[:0], fy, fy1)
		for _, idx := range active {
			e := edges[idx]
			if e.y0 > fy && e.y0 < fy1 {
				ys = append(ys, e.y0)
			}
			if e.y1 > fy && e.y1 < fy1 {
				ys = append(ys, e.y1)
			}
		}
		sortFloat64s(ys)
		m := 0
		for _, v := range ys {
			if m == 0 || v != ys[m-1] {
				ys[m] = v
				m++
			}
		}
		ys = ys[:m]

		for k := 0; k+1 < len(ys); k++ {
			sa, sb := ys[k], ys[k+1]
			hs := sb - sa
			if hs <= 0 {
				continue
			}
			slab = slab[:0]
			for _, idx := range active {
				e := edges[idx]
				if e.y0 <= sa && e.y1 >= sb {
					slab = append(slab, unionSlabEdge{
						dir:  1,
						xTop: eoXAtY(e, sa),
						xBot: eoXAtY(e, sb),
					})
				}
			}
			if len(slab) < 2 {
				continue
			}
			sc.integrateSlab(slab, 0, FillEvenOdd, func(x0, x1, weight float64) {
				addAnalyticSpanEdge(rowDiff, w, hs, x0, x1, weight)
			})
		}

		var cov float64
		for x := range w {
			cov += rowDiff[x]
			if cov <= 0 {
				dst[x] = 0
			} else if cov >= 1 {
				dst[x] = 255
			} else {
				dst[x] = uint8(cov*255 + 0.5)
			}
		}
	}

	sc.eoActive = active
	sc.eoYs = ys
	sc.uSlab = slab
	return mask
}

func eoXAtY(e eoEdge, y float64) float64 {
	if y <= e.y0 {
		return e.x0
	}
	if y >= e.y1 {
		return e.x1
	}
	if math.IsInf(e.dxdy, 0) || math.IsNaN(e.dxdy) {
		t := (y - e.y0) / (e.y1 - e.y0)
		return e.x0 + t*(e.x1-e.x0)
	}
	return e.x0 + (y-e.y0)*e.dxdy
}

func sortFloat64s(a []float64) {
	if len(a) <= 16 {
		for i := 1; i < len(a); i++ {
			v := a[i]
			j := i - 1
			for j >= 0 && a[j] > v {
				a[j+1] = a[j]
				j--
			}
			a[j+1] = v
		}
		return
	}
	sort.Float64s(a)
}

// addAnalyticSpanEdge accumulates the signed analytic area derivative of a
// single y-slab edge segment (from x0 to x1 over height dy) into rowDiff.
func addAnalyticSpanEdge(rowDiff []float64, w int, dy, x0, x1, dir float64) {
	signedDy := dir * dy
	xLo, xHi := x0, x1
	if xLo > xHi {
		xLo, xHi = xHi, xLo
	}
	fw := float64(w)
	if xHi <= 0 {
		rowDiff[0] += signedDy
		return
	}
	if xLo >= fw {
		return
	}
	if xHi-xLo <= 1e-12 {
		xm := 0.5 * (xLo + xHi)
		if xm <= 0 {
			rowDiff[0] += signedDy
		} else if xm < fw {
			ix := int(math.Floor(xm))
			area := signedDy * (float64(ix+1) - xm)
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
		}
		return
	}
	if xLo >= 0 && xHi <= fw {
		if ix := int(math.Floor(xLo)); xHi <= float64(ix+1) {
			area := signedDy * (float64(ix+1) - 0.5*(xLo+xHi))
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
			return
		}
	}
	signedDydx := signedDy / (xHi - xLo)
	cx0 := xLo
	if cx0 < 0 {
		rowDiff[0] += signedDydx * (0 - cx0)
		cx0 = 0
	}
	cx1 := min(xHi, fw)
	for ix := int(math.Floor(cx0)); float64(ix) < cx1 && ix < w; ix++ {
		px0 := max(cx0, float64(ix))
		px1 := min(cx1, float64(ix+1))
		subDy := signedDydx * (px1 - px0)
		area := subDy * (float64(ix+1) - 0.5*(px0+px1))
		rowDiff[ix] += area
		rowDiff[ix+1] += subDy - area
	}
}

func to8(v float32) uint32 { return uint32(max(0, min(255, v*255+0.5))) }

func shadeSolid(dst *image.RGBA, mask *image.Alpha, c scene.Color) {
	shadeSolidRect(dst, mask, mask.Rect, c)
}

func shadeSolidRect(dst *image.RGBA, mask *image.Alpha, sub image.Rectangle, c scene.Color) {
	a := max(0, min(1, c.A))
	pr, pg, pb, pa := to8(c.R*a), to8(c.G*a), to8(c.B*a), to8(a)
	if pa == 0 {
		return
	}
	w, h := sub.Dx(), sub.Dy()
	dp := dst.Pix
	for y := range h {
		mp := mask.Pix[mask.PixOffset(sub.Min.X, sub.Min.Y+y):][:w]
		rowOff := y * dst.Stride
		for x := 0; x < w; x++ {
			// Most of a stroke's bounding box is empty: skip zero bytes eight
			// at a time.
			if x&7 == 0 && x+8 <= w && binary.LittleEndian.Uint64(mp[x:]) == 0 {
				x += 7
				continue
			}
			switch m := mp[x]; m {
			case 0:
			case 255:
				j := rowOff + x*4
				dp[j], dp[j+1], dp[j+2], dp[j+3] = uint8(pr), uint8(pg), uint8(pb), uint8(pa)
			default:
				j, mv := rowOff+x*4, uint32(m)
				dp[j] = uint8((pr*mv + 127) / 255)
				dp[j+1] = uint8((pg*mv + 127) / 255)
				dp[j+2] = uint8((pb*mv + 127) / 255)
				dp[j+3] = uint8((pa*mv + 127) / 255)
			}
		}
	}
}

// prepareStops returns g's stops with offsets clamped to [0, 1] and stably
// sorted, using inline storage for up to inlineGradientStops entries and
// falling back to a heap slice beyond that.
func prepareStops(g *Gradient, inline *[inlineGradientStops]Stop) []Stop {
	n := len(g.Stops)
	if n == 0 {
		return nil
	}
	var st []Stop
	if n <= len(inline) {
		st = inline[:n]
		copy(st, g.Stops)
	} else {
		st = make([]Stop, n)
		copy(st, g.Stops)
	}
	for i := range st {
		if math.IsNaN(st[i].Offset) {
			st[i].Offset = 0
		} else {
			st[i].Offset = max(0, min(1, st[i].Offset))
		}
	}
	if n <= len(inline) {
		for i := 1; i < n; i++ {
			v := st[i]
			j := i - 1
			for j >= 0 && st[j].Offset > v.Offset {
				st[j+1] = st[j]
				j--
			}
			st[j+1] = v
		}
	} else {
		sort.SliceStable(st, func(i, j int) bool { return st[i].Offset < st[j].Offset })
	}
	return st
}

type premul [4]float32

func premulOf(c scene.Color) premul {
	a := max(0, min(1, c.A))
	return premul{c.R * a, c.G * a, c.B * a, a}
}

func evalStops(st []Stop, cols []premul, t float64) premul {
	if t <= st[0].Offset {
		return cols[0]
	}
	for i := 1; i < len(st); i++ {
		if t <= st[i].Offset {
			span := st[i].Offset - st[i-1].Offset
			if span <= 0 {
				return cols[i]
			}
			f := float32((t - st[i-1].Offset) / span)
			a, b := cols[i-1], cols[i]
			return premul{a[0] + (b[0]-a[0])*f, a[1] + (b[1]-a[1])*f, a[2] + (b[2]-a[2])*f, a[3] + (b[3]-a[3])*f}
		}
	}
	return cols[len(cols)-1]
}

func shadeGradient(dst *image.RGBA, mask *image.Alpha, g *Gradient, ox, oy float64) {
	var inlineStops [inlineGradientStops]Stop
	st := prepareStops(g, &inlineStops)
	if len(st) == 0 {
		return
	}
	var inlineCols [inlineGradientStops]premul
	var cols []premul
	if len(st) <= len(inlineCols) {
		cols = inlineCols[:len(st)]
	} else {
		cols = make([]premul, len(st))
	}
	for i, s := range st {
		cols[i] = premulOf(s.Color)
	}
	if g.Radial {
		shadeRadialGradient(dst, mask, g, st, cols, ox, oy)
		return
	}
	shadeLinearGradient(dst, mask, g, st, cols, ox, oy)
}

func normalizeMatrix2x2(a, b, c, d float64) (ux, uy, vx, vy, s1, s2, detUV float64, ok bool) {
	if !finite(a) || !finite(b) || !finite(c) || !finite(d) {
		return 0, 0, 0, 0, 0, 0, 0, false
	}
	s1, s2 = math.Hypot(a, c), math.Hypot(b, d)
	if !finite(s1) || !finite(s2) || !(s1 > 0) || !(s2 > 0) {
		return 0, 0, 0, 0, 0, 0, 0, false
	}
	ux, uy = a/s1, c/s1
	vx, vy = b/s2, d/s2
	detUV = ux*vy - uy*vx
	if !finite(detUV) || math.Abs(detUV) <= 1e-12 {
		return 0, 0, 0, 0, 0, 0, 0, false
	}
	return ux, uy, vx, vy, s1, s2, detUV, true
}

func linearGradientStep(g *Gradient) (gx, gy float64, ok bool) {
	if !finite(g.X0) || !finite(g.Y0) || !finite(g.X1) || !finite(g.Y1) {
		return 0, 0, false
	}
	dx, dy := g.X1-g.X0, g.Y1-g.Y0
	if !g.HasMatrix {
		l2 := dx*dx + dy*dy
		if !(l2 > 1e-12) || math.IsInf(l2, 0) {
			return 0, 0, false
		}
		return dx / l2, dy / l2, true
	}
	ux, uy, vx, vy, s1, s2, detUV, ok := normalizeMatrix2x2(g.A, g.B, g.C, g.D)
	if !ok {
		return 0, 0, false
	}
	wx, wy := g.UX, g.UY
	if g.HasUserDir {
		if !finite(wx) || !finite(wy) {
			return 0, 0, false
		}
	} else {
		// Column-wise normalization preserves invertibility across extreme aspect
		// ratios and pairs s1, s2 with lw before multiplying to avoid overflow.
		px := (vy*dx - vx*dy) / detUV
		py := (-uy*dx + ux*dy) / detUV
		wx, wy = px/s1, py/s2
	}
	lw := math.Hypot(wx, wy)
	if !(lw > 1e-6) || !finite(lw) {
		return 0, 0, false
	}
	ex, ey := wx/lw, wy/lw
	d1, d2 := s1*lw, s2*lw
	gx = (vy*ex/d1 - uy*ey/d2) / detUV
	gy = (-vx*ex/d1 + ux*ey/d2) / detUV
	if !finite(gx) || !finite(gy) {
		return 0, 0, false
	}
	return gx, gy, true
}

func shadeLinearGradient(dst *image.RGBA, mask *image.Alpha, g *Gradient, st []Stop, cols []premul, ox, oy float64) {
	gx, gy, ok := linearGradientStep(g)
	degenerate := !ok
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	px := dst.Pix
	for y := range h {
		// t at pixel centers, stepping by gx along the row.
		py := oy + float64(y) + 0.5
		t0 := (ox+0.5-g.X0)*gx + (py-g.Y0)*gy
		row := mask.Pix[y*w : y*w+w]
		for x, m := range row {
			if m == 0 {
				continue
			}
			var c premul
			if degenerate {
				c = cols[len(cols)-1]
			} else {
				c = evalStops(st, cols, t0+float64(x)*gx)
			}
			f := float32(m) / 255
			j := (y*w + x) * 4
			px[j] = uint8(to8(c[0] * f))
			px[j+1] = uint8(to8(c[1] * f))
			px[j+2] = uint8(to8(c[2] * f))
			px[j+3] = uint8(to8(c[3] * f))
		}
	}
}

func shadeRadialGradient(dst *image.RGBA, mask *image.Alpha, g *Gradient, st []Stop, cols []premul, ox, oy float64) {
	a, b, c, d := 1.0, 0.0, 0.0, 1.0
	if g.HasMatrix {
		a, b, c, d = g.A, g.B, g.C, g.D
	}
	ux, uy, vx, vy, s1, s2, detUV, matOK := normalizeMatrix2x2(a, b, c, d)
	r := g.Radius
	degenerate := !(r > 1e-12) || math.IsInf(r, 0) || !matOK || !finite(g.X0) || !finite(g.Y0)
	var qxx, qxy, qyx, qyy float64
	if !degenerate {
		inv1 := 1.0 / (r * s1 * detUV)
		inv2 := 1.0 / (r * s2 * detUV)
		qxx, qxy = vy*inv1, -vx*inv1
		qyx, qyy = -uy*inv2, ux*inv2
		if !finite(qxx) || !finite(qxy) || !finite(qyx) || !finite(qyy) {
			degenerate = true
		}
	}
	w, h := mask.Rect.Dx(), mask.Rect.Dy()
	px := dst.Pix
	dx0 := ox + 0.5 - g.X0
	for y := range h {
		py := oy + float64(y) + 0.5
		dy := py - g.Y0
		u0 := qxx*dx0 + qxy*dy
		v0 := qyx*dx0 + qyy*dy
		row := mask.Pix[y*w : y*w+w]
		for x, m := range row {
			if m == 0 {
				continue
			}
			var col premul
			if degenerate {
				col = cols[len(cols)-1]
			} else {
				fx := float64(x)
				u := u0 + fx*qxx
				v := v0 + fx*qyx
				col = evalStops(st, cols, math.Sqrt(u*u+v*v))
			}
			f := float32(m) / 255
			j := (y*w + x) * 4
			px[j] = uint8(to8(col[0] * f))
			px[j+1] = uint8(to8(col[1] * f))
			px[j+2] = uint8(to8(col[2] * f))
			px[j+3] = uint8(to8(col[3] * f))
		}
	}
}

// box is an axis-aligned clip rectangle.
type box struct{ x0, y0, x1, y1 float64 }

// clip clips polygon in to b (Sutherland-Hodgman), using tmp as scratch.
// Concave polygons may gain edges along b's border; they lie outside the
// rasterized region and cancel out under the nonzero rule. It returns the
// result and the other buffer.
func (b box) clip(in, tmp []Pt) (out, spare []Pt) {
	inside := true
	for _, p := range in {
		if p.X < b.x0 || p.X > b.x1 || p.Y < b.y0 || p.Y > b.y1 {
			inside = false
			break
		}
	}
	if inside {
		return in, tmp
	}
	for edge := range 4 {
		tmp = tmp[:0]
		n := len(in)
		for i := range n {
			cur, prev := in[i], in[(i+n-1)%n]
			cin, pin := b.in(edge, cur), b.in(edge, prev)
			if cin != pin {
				tmp = append(tmp, b.cross(edge, prev, cur))
			}
			if cin {
				tmp = append(tmp, cur)
			}
		}
		in, tmp = tmp, in
		if len(in) == 0 {
			break
		}
	}
	return in, tmp
}

func (b box) in(edge int, p Pt) bool {
	switch edge {
	case 0:
		return p.X >= b.x0
	case 1:
		return p.X <= b.x1
	case 2:
		return p.Y >= b.y0
	}
	return p.Y <= b.y1
}

// cross returns where segment p-q crosses the edge line (p and q on
// different sides).
func (b box) cross(edge int, p, q Pt) Pt {
	switch edge {
	case 0, 1:
		x := b.x0
		if edge == 1 {
			x = b.x1
		}
		t := (x - p.X) / (q.X - p.X)
		return Pt{x, p.Y + (q.Y-p.Y)*t}
	}
	y := b.y0
	if edge == 3 {
		y = b.y1
	}
	t := (y - p.Y) / (q.Y - p.Y)
	return Pt{p.X + (q.X-p.X)*t, y}
}
