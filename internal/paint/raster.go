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

const (
	hasherQuantLimit  = 1e12
	hasherQuantEscape = uint64(1) << 63 // MinInt64; unreachable by int64(Round(d*64)) for |d| <= 1e12
	canonicalNaNBits  = 0x7ff8000000000001
)

func canonicalFloat64Bits(v float64) uint64 {
	if math.IsNaN(v) {
		return canonicalNaNBits
	}
	return math.Float64bits(normZero(v))
}

// q quantizes a coordinate relative to an origin to 1/64 pixel, so the same
// shape moved by whole pixels hashes the same despite rounding. Relative
// coordinates outside [-1e12, 1e12] or non-finite values emit an unreachable
// escape sentinel followed by canonical float64 bits to prevent saturation
// collisions.
func (h *hasher) q(v, origin float64) {
	d := v - origin
	if math.Abs(d) <= hasherQuantLimit {
		h.word(uint64(int64(math.Round(d * 64))))
		return
	}
	h.word(hasherQuantEscape)
	h.word(canonicalFloat64Bits(d))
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

// dash hashes a stroke dash array in canonical form: invalid patterns hash
// identically to nil/empty, and valid odd-length patterns hash identically to
// their doubled even-length equivalent without allocating.
func (h *hasher) dash(d []float64) {
	if !hasValidDash(d) {
		h.word(0)
		return
	}
	reps := 1
	if len(d)%2 == 1 {
		reps = 2
	}
	h.word(uint64(len(d) * reps))
	for range reps {
		for _, v := range d {
			h.word(math.Float64bits(normZero(v)))
		}
	}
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

var (
	scratches    = sync.Pool{New: func() any { return new(scratch) }}
	parScratches = sync.Pool{New: func() any { return new(scratch) }}
)

type parScratchStage uint8

const (
	parStageAfterGet parScratchStage = iota
	parStageAfterPrepare
	parStageBeforeTile
	parStageAfterTile
	parStageBeforePut
	parStageAfterTrim
)

// testParScratchHook observes parallel worker scratch lifecycle checkpoints in white-box tests; nil in production.
var testParScratchHook func(stage parScratchStage, sc *scratch, isClip bool, tileIdx int32)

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

// rowsWorkspacePlan defines exact per-slice capacities and the total byte budget
// for a single parallel tile worker or valid nested clip worker without runtime growth.
type rowsWorkspacePlan struct {
	maskCap        int
	rowDiffCap     int
	bucketCap      int
	edgeCap        int
	evCap          int
	activeCap      int
	crossingCap    int
	ysCap          int
	winSlabsCap    int
	winDeltaCap    int
	winHeadCap     int
	winEdgeCap     int
	winSnapDiffCap int
	winBucketCap   int
	bytes          int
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
	add := func(maxLen, elemSize int) int {
		if maxLen <= 0 || p.bytes > maxParWorkspaceBytes {
			return 0
		}
		if maxLen > (maxParWorkspaceBytes-p.bytes)/elemSize {
			p.bytes = maxParWorkspaceBytes + 1
			return 0
		}
		p.bytes += maxLen * elemSize
		return maxLen
	}

	p.maskCap = add(TileSize*TileSize, 1)
	p.rowDiffCap = add(TileSize+2, int(unsafe.Sizeof(int64(0))))
	if isClip {
		p.bucketCap = add(TileSize, 4)
		_ = add(TileSize, 4) // uBuckets + uLeftBuckets
	}
	if maxEdges > 0 {
		p.edgeCap = add(maxEdges, int(unsafe.Sizeof(unionHybridEdge{})))
		_ = add(maxEdges, 4) // uLocalNext or uNext
		p.activeCap = add(maxEdges, int(unsafe.Sizeof(unionActive{})))
		_ = add(maxEdges, int(unsafe.Sizeof(unionSlabEdge{}))) // uSlab
		_ = add(maxEdges, int(unsafe.Sizeof(float64(0))))      // uMinBot
		if maxEdges >= 2 {
			p.crossingCap = add(maxEdges-1, int(unsafe.Sizeof(unionCrossing{})))
		}
	}
	if maxEvs > 0 {
		p.evCap = add(maxEvs, int(unsafe.Sizeof(unionLeftEvent{})))
		_ = add(maxEvs, 4)                                    // uLocalEvNext or uLeftNext
		_ = add(maxEvs, int(unsafe.Sizeof(unionLeftEvent{}))) // uRowEvents
	}
	if maxEdges > 0 || maxEvs > 0 {
		p.ysCap = add(2*maxEdges+maxEvs+2, int(unsafe.Sizeof(float64(0))))
	}
	if maxEdges >= minWinEdges {
		nWin := min(maxEdges, maxWinEdges)
		slabsWin := min(maxWinSlabs, 2*maxEdges+maxEvs+1)
		numWin := (slabsWin + winStrideY - 1) / winStrideY
		intSz := int(unsafe.Sizeof(int(0)))
		p.winSlabsCap = add(slabsWin, intSz)
		p.winDeltaCap = add(slabsWin+1, intSz)
		_ = add(slabsWin+1, intSz) // wLeftDelta + wEdgeDelta
		p.winHeadCap = add(numWin, 4)
		p.winEdgeCap = add(nWin, 4)
		for range 6 { // 7 int32 arrays total: K0, K1, Next, B0, CompEdges, WinActive, CandEdges
			_ = add(nWin, 4)
		}
		_ = add(nWin, 8) // wEdgeLo
		_ = add(nWin, 8) // wEdgeHi
		p.winSnapDiffCap = add(TileSize+2, int(unsafe.Sizeof(int64(0))))
		winBuckets := TileSize*winSubX + 2
		p.winBucketCap = add(winBuckets, 4)
		_ = add(winBuckets, 4) // wBucketComp
		_ = add(winBuckets, 4) // wCompRemap
		_ = add(winBuckets, int(unsafe.Sizeof(winComp{})))
	}
	if p.bytes > maxParWorkspaceBytes {
		return rowsWorkspacePlan{bytes: maxParWorkspaceBytes + 1}
	}
	return p
}

// planMonotoneRowsWorkspace computes the exact parallel worker scratch plan for
// single-pass monotone tile rasterization without allocating slab, crossing, or
// windowed-band buffers.
func planMonotoneRowsWorkspace(maxEdges int) rowsWorkspacePlan {
	const maxPlanElems = maxParWorkspaceBytes / 8
	if maxEdges < 0 || maxEdges > maxPlanElems {
		return rowsWorkspacePlan{bytes: maxParWorkspaceBytes + 1}
	}
	var p rowsWorkspacePlan
	add := func(maxLen, elemSize int) int {
		if maxLen <= 0 || p.bytes > maxParWorkspaceBytes {
			return 0
		}
		if maxLen > (maxParWorkspaceBytes-p.bytes)/elemSize {
			p.bytes = maxParWorkspaceBytes + 1
			return 0
		}
		p.bytes += maxLen * elemSize
		return maxLen
	}
	p.maskCap = add(TileSize*TileSize, 1)
	p.rowDiffCap = add(TileSize+2, int(unsafe.Sizeof(int64(0))))
	if maxEdges > 0 {
		p.edgeCap = add(maxEdges, int(unsafe.Sizeof(unionHybridEdge{})))
		_ = add(maxEdges, 4) // uLocalNext
		p.activeCap = add(maxEdges, int(unsafe.Sizeof(unionActive{})))
		_ = add(maxEdges, int(unsafe.Sizeof(unionSlabEdge{}))) // uSlab (sized with activeCap by prepareParScratch)
		_ = add(maxEdges, int(unsafe.Sizeof(float64(0))))      // uMinBot (sized with activeCap by prepareParScratch)
	}
	if p.bytes > maxParWorkspaceBytes {
		return rowsWorkspacePlan{bytes: maxParWorkspaceBytes + 1}
	}
	return p
}

func resetParSlice[T any](cur []T, need int) []T {
	if need <= 0 || cap(cur) != need {
		return nil
	}
	return cur[:0]
}

func allocParSlice[T any](cur []T, need int) []T {
	if need <= 0 || cap(cur) == need {
		return cur
	}
	return make([]T, 0, need)
}

// prepareParScratch establishes the exact capacity plan p on sc in two phases:
// first dropping all non-matching or unused slice references, then allocating
// exact-capacity backing arrays for any missing fields so old and new backing
// stores never coexist and subsequent tile sweeps never trigger slice growth.
func prepareParScratch(sc *scratch, p rowsWorkspacePlan, isClip bool) {
	if sc == nil {
		return
	}
	if p.bytes <= 0 || p.bytes > maxParWorkspaceBytes {
		*sc = scratch{}
		return
	}
	var next scratch
	if p.maskCap > 0 && cap(sc.mask.Pix) == p.maskCap {
		next.mask = image.Alpha{Pix: sc.mask.Pix[:0]}
	}
	next.uRowDiff = resetParSlice(sc.uRowDiff, p.rowDiffCap)
	if isClip {
		next.uBuckets = resetParSlice(sc.uBuckets, p.bucketCap)
		next.uLeftBuckets = resetParSlice(sc.uLeftBuckets, p.bucketCap)
		next.uEdges = resetParSlice(sc.uEdges, p.edgeCap)
		next.uNext = resetParSlice(sc.uNext, p.edgeCap)
		next.uLeftEvents = resetParSlice(sc.uLeftEvents, p.evCap)
		next.uLeftNext = resetParSlice(sc.uLeftNext, p.evCap)
	} else {
		next.uLocalEdges = resetParSlice(sc.uLocalEdges, p.edgeCap)
		next.uLocalNext = resetParSlice(sc.uLocalNext, p.edgeCap)
		next.uLocalEvs = resetParSlice(sc.uLocalEvs, p.evCap)
		next.uLocalEvNext = resetParSlice(sc.uLocalEvNext, p.evCap)
	}
	next.uActive = resetParSlice(sc.uActive, p.activeCap)
	next.uRowEvents = resetParSlice(sc.uRowEvents, p.evCap)
	next.uSlab = resetParSlice(sc.uSlab, p.activeCap)
	next.uMinBot = resetParSlice(sc.uMinBot, p.activeCap)
	next.uCrossings = resetParSlice(sc.uCrossings, p.crossingCap)
	next.uYs = resetParSlice(sc.uYs, p.ysCap)

	next.wSlabIn = resetParSlice(sc.wSlabIn, p.winSlabsCap)
	next.wLeftDelta = resetParSlice(sc.wLeftDelta, p.winDeltaCap)
	next.wEdgeDelta = resetParSlice(sc.wEdgeDelta, p.winDeltaCap)
	next.wWinHead = resetParSlice(sc.wWinHead, p.winHeadCap)
	next.wEdgeK0 = resetParSlice(sc.wEdgeK0, p.winEdgeCap)
	next.wEdgeK1 = resetParSlice(sc.wEdgeK1, p.winEdgeCap)
	next.wEdgeNext = resetParSlice(sc.wEdgeNext, p.winEdgeCap)
	next.wEdgeB0 = resetParSlice(sc.wEdgeB0, p.winEdgeCap)
	next.wCompEdges = resetParSlice(sc.wCompEdges, p.winEdgeCap)
	next.wWinActive = resetParSlice(sc.wWinActive, p.winEdgeCap)
	next.wCandEdges = resetParSlice(sc.wCandEdges, p.winEdgeCap)
	next.wEdgeLo = resetParSlice(sc.wEdgeLo, p.winEdgeCap)
	next.wEdgeHi = resetParSlice(sc.wEdgeHi, p.winEdgeCap)
	next.wSnapDiff = resetParSlice(sc.wSnapDiff, p.winSnapDiffCap)
	next.wMaxRight = resetParSlice(sc.wMaxRight, p.winBucketCap)
	next.wBucketComp = resetParSlice(sc.wBucketComp, p.winBucketCap)
	next.wCompRemap = resetParSlice(sc.wCompRemap, p.winBucketCap)
	next.wComps = resetParSlice(sc.wComps, p.winBucketCap)

	*sc = next

	if p.maskCap > 0 && cap(sc.mask.Pix) != p.maskCap {
		sc.mask.Pix = make([]byte, 0, p.maskCap)
	}
	sc.uRowDiff = allocParSlice(sc.uRowDiff, p.rowDiffCap)
	if isClip {
		sc.uBuckets = allocParSlice(sc.uBuckets, p.bucketCap)
		sc.uLeftBuckets = allocParSlice(sc.uLeftBuckets, p.bucketCap)
		sc.uEdges = allocParSlice(sc.uEdges, p.edgeCap)
		sc.uNext = allocParSlice(sc.uNext, p.edgeCap)
		sc.uLeftEvents = allocParSlice(sc.uLeftEvents, p.evCap)
		sc.uLeftNext = allocParSlice(sc.uLeftNext, p.evCap)
	} else {
		sc.uLocalEdges = allocParSlice(sc.uLocalEdges, p.edgeCap)
		sc.uLocalNext = allocParSlice(sc.uLocalNext, p.edgeCap)
		sc.uLocalEvs = allocParSlice(sc.uLocalEvs, p.evCap)
		sc.uLocalEvNext = allocParSlice(sc.uLocalEvNext, p.evCap)
	}
	sc.uActive = allocParSlice(sc.uActive, p.activeCap)
	sc.uRowEvents = allocParSlice(sc.uRowEvents, p.evCap)
	sc.uSlab = allocParSlice(sc.uSlab, p.activeCap)
	sc.uMinBot = allocParSlice(sc.uMinBot, p.activeCap)
	sc.uCrossings = allocParSlice(sc.uCrossings, p.crossingCap)
	sc.uYs = allocParSlice(sc.uYs, p.ysCap)

	sc.wSlabIn = allocParSlice(sc.wSlabIn, p.winSlabsCap)
	sc.wLeftDelta = allocParSlice(sc.wLeftDelta, p.winDeltaCap)
	sc.wEdgeDelta = allocParSlice(sc.wEdgeDelta, p.winDeltaCap)
	sc.wWinHead = allocParSlice(sc.wWinHead, p.winHeadCap)
	sc.wEdgeK0 = allocParSlice(sc.wEdgeK0, p.winEdgeCap)
	sc.wEdgeK1 = allocParSlice(sc.wEdgeK1, p.winEdgeCap)
	sc.wEdgeNext = allocParSlice(sc.wEdgeNext, p.winEdgeCap)
	sc.wEdgeB0 = allocParSlice(sc.wEdgeB0, p.winEdgeCap)
	sc.wCompEdges = allocParSlice(sc.wCompEdges, p.winEdgeCap)
	sc.wWinActive = allocParSlice(sc.wWinActive, p.winEdgeCap)
	sc.wCandEdges = allocParSlice(sc.wCandEdges, p.winEdgeCap)
	sc.wEdgeLo = allocParSlice(sc.wEdgeLo, p.winEdgeCap)
	sc.wEdgeHi = allocParSlice(sc.wEdgeHi, p.winEdgeCap)
	sc.wSnapDiff = allocParSlice(sc.wSnapDiff, p.winSnapDiffCap)
	sc.wMaxRight = allocParSlice(sc.wMaxRight, p.winBucketCap)
	sc.wBucketComp = allocParSlice(sc.wBucketComp, p.winBucketCap)
	sc.wCompRemap = allocParSlice(sc.wCompRemap, p.winBucketCap)
	sc.wComps = allocParSlice(sc.wComps, p.winBucketCap)
}

// trimParScratchForPool retains only the two fixed-size base slices (4,624 B total)
// on sc and clears every other field to nil/zero so pooled parallel workers
// immediately satisfy any valid batch plan upon Get().
func trimParScratchForPool(sc *scratch) {
	if sc == nil {
		return
	}
	var pix []byte
	if cap(sc.mask.Pix) == TileSize*TileSize {
		pix = sc.mask.Pix[:0]
	}
	var rowDiff []int64
	if cap(sc.uRowDiff) == TileSize+2 {
		rowDiff = sc.uRowDiff[:0]
	}
	*sc = scratch{
		mask:     image.Alpha{Pix: pix},
		uRowDiff: rowDiff,
	}
}

func putParScratch(sc *scratch) {
	if sc == nil {
		return
	}
	if testParScratchHook != nil {
		testParScratchHook(parStageBeforePut, sc, false, -1)
	}
	trimParScratchForPool(sc)
	if testParScratchHook != nil {
		testParScratchHook(parStageAfterTrim, sc, false, -1)
	}
	parScratches.Put(sc)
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

type clipKind uint8

const (
	clipNone clipKind = iota
	clipInvalid
	clipValid
)

// classifyClipPolys distinguishes empty clipPolys (no-op), invalid clipPolys containing
// any degenerate polygon with < 3 vertices (clears mask without borrowing sc2), and
// valid clipPolys (returns max vertex count across individual polygons).
func classifyClipPolys(clipPolys [][]Pt) (kind clipKind, maxVerts int) {
	if len(clipPolys) == 0 {
		return clipNone, 0
	}
	for _, poly := range clipPolys {
		if len(poly) < 3 {
			return clipInvalid, 0
		}
		maxVerts = max(maxVerts, len(poly))
	}
	return clipValid, maxVerts
}

// applyClipPolys multiplies mask coverage in place by each polygon's anti-aliased coverage.
func applyClipPolys(mask *image.Alpha, clipPolys [][]Pt, iox, ioy, w, h int) {
	kind, _ := classifyClipPolys(clipPolys)
	switch kind {
	case clipNone:
		return
	case clipInvalid:
		clear(mask.Pix)
		return
	}
	sc2 := scratches.Get().(*scratch)
	defer putScratch(sc2)
	applyClipPolysWithScratch(sc2, mask, clipPolys, iox, ioy, w, h)
}

func applyClipPolysWithScratch(sc2 *scratch, mask *image.Alpha, clipPolys [][]Pt, iox, ioy, w, h int) {
	kind, _ := classifyClipPolys(clipPolys)
	switch kind {
	case clipNone:
		return
	case clipInvalid:
		clear(mask.Pix)
		return
	}
	var ends [1]int
	cs := Shape{Ends: ends[:]}
	for _, poly := range clipPolys {
		cs.Pts = poly
		ends[0] = len(poly)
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
			if b := boxes[i]; !(b.x1 >= near.x0 && b.x0 <= near.x1 && b.y1 >= near.y0 && b.y0 <= near.y1) {
				continue
			}
		}
		poly := s.Polygon(i)
		if len(poly) < 3 || !polyFinite(poly) {
			continue
		}
		buf = buf[:0]
		okPoly := true
		for _, pt := range poly {
			qx, qy := pt.X-ox, pt.Y-oy
			if !finite(qx) || !finite(qy) {
				okPoly = false
				break
			}
			buf = append(buf, Pt{qx, qy})
		}
		if !okPoly {
			continue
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
				a.X = interpClamped(a.Y, a.X, b.Y, b.X, 0)
				a.Y = 0
			}
			if b.Y > fh {
				b.X = interpClamped(a.Y, a.X, b.Y, b.X, fh)
				b.Y = fh
			}
			if b.Y <= a.Y || !finite(a.X) || !finite(b.X) || !finite(a.Y) || !finite(b.Y) {
				continue
			}
			dxdy := (b.X - a.X) / (b.Y - a.Y)
			idx := len(edges)
			edges = append(edges, eoEdge{y0: a.Y, y1: b.Y, x0: a.X, x1: b.X, dxdy: dxdy})
			row0 := clampInt(math.Floor(a.Y), 0, h-1)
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
			if !(cov > 0) {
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
		return interpClamped(e.y0, e.x0, e.y1, e.x1, y)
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
	if w <= 0 || len(rowDiff) < w+2 || !finite(dy) || !finite(x0) || !finite(x1) || !finite(dir) {
		return
	}
	signedDy := dir * dy
	if !finite(signedDy) {
		return
	}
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
	span := xHi - xLo
	if span <= 1e-12 {
		xm := 0.5*xLo + 0.5*xHi
		if xm <= 0 {
			rowDiff[0] += signedDy
		} else if xm < fw {
			ix := clampInt(math.Floor(xm), 0, w-1)
			area := signedDy * (float64(ix+1) - xm)
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
		}
		return
	}
	if xLo >= 0 && xHi <= fw {
		if ix := clampInt(math.Floor(xLo), 0, w-1); xHi <= float64(ix+1) {
			area := signedDy * (float64(ix+1) - (0.5*xLo + 0.5*xHi))
			rowDiff[ix] += area
			rowDiff[ix+1] += signedDy - area
			return
		}
	}
	scale := 1.0
	sSpan := span
	if !finite(span) {
		// Halve numerator and denominator to avoid signedDy/+Inf == 0 on extreme spans.
		sSpan = 0.5*xHi - 0.5*xLo
		scale = 0.5
	}
	// Multiply by the normalized ratio (scale*d)/sSpan instead of pre-dividing
	// signedDy/sSpan so extreme dy with tiny span never overflows to +Inf/NaN.
	subSpanDy := func(d float64) float64 {
		if !(d > 0) {
			return 0
		}
		return signedDy * ((scale * d) / sSpan)
	}
	cx0 := xLo
	if cx0 < 0 {
		rowDiff[0] += subSpanDy(-cx0)
		cx0 = 0
	}
	cx1 := min(xHi, fw)
	for ix := max(0, int(math.Floor(cx0))); float64(ix) < cx1 && ix < w; ix++ {
		px0 := max(cx0, float64(ix))
		px1 := min(cx1, float64(ix+1))
		if px1 <= px0 {
			continue
		}
		subDy := subSpanDy(px1 - px0)
		area := subDy * (float64(ix+1) - (0.5*px0 + 0.5*px1))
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

// LinearGradientTileKind classifies how a gradient maps onto tiled coverage masks.
type LinearGradientTileKind uint8

const (
	// LinearGradientTileFallback routes the gradient to CPU RGBA rasterization
	// (radial, >= 3 stops, zero-span hard step, or excessively steep slope).
	LinearGradientTileFallback LinearGradientTileKind = iota
	// LinearGradientTileSkip indicates the gradient produces no visible pixels.
	LinearGradientTileSkip
	// LinearGradientTileSolid collapses the gradient to a single straight-alpha color.
	LinearGradientTileSolid
	// LinearGradientTileLinear enables 2-stop premultiplied linear shading per tile.
	LinearGradientTileLinear
)

// MaxLinearGradientTileSlope caps |gx|+|gy| (normalized t step per pixel) for
// GPU f32 tile shading; steeper gradients fall back to CPU f64 rasterization.
const MaxLinearGradientTileSlope = 64

// LinearGradientPlan holds normalized parameters for orthogonal tiled rendering.
type LinearGradientPlan struct {
	Kind       LinearGradientTileKind
	Solid      scene.Color // straight-alpha color when Kind == LinearGradientTileSolid
	C0, C1     scene.Color // premultiplied RGBA endpoints when Kind == LinearGradientTileLinear
	X0, Y0     float64     // origin in physical pixels
	GX, GY     float64     // normalized t step per physical pixel
	BaseOffset float64     // st[0].Offset
	Span       float64     // st[1].Offset - st[0].Offset
}

// LinearGradientTilePlan classifies g for orthogonal tiled rendering, reusing
// prepareStops, premulOf, and linearGradientStep so callers never duplicate
// stop sorting or affine gradient projection.
func LinearGradientTilePlan(g *Gradient) LinearGradientPlan {
	if g == nil || g.Radial {
		return LinearGradientPlan{Kind: LinearGradientTileFallback}
	}
	var inline [inlineGradientStops]Stop
	st := prepareStops(g, &inline)
	if len(st) == 0 {
		return LinearGradientPlan{Kind: LinearGradientTileSkip}
	}
	solidOf := func(c scene.Color) LinearGradientPlan {
		c.A = max(0, min(1, c.A))
		if !(c.A > 0) {
			return LinearGradientPlan{Kind: LinearGradientTileSkip}
		}
		return LinearGradientPlan{Kind: LinearGradientTileSolid, Solid: c}
	}
	if len(st) == 1 {
		return solidOf(st[0].Color)
	}
	gx, gy, ok := linearGradientStep(g)
	if !ok {
		// Degenerate linear gradients extend the final sorted stop.
		return solidOf(st[len(st)-1].Color)
	}
	if len(st) != 2 {
		return LinearGradientPlan{Kind: LinearGradientTileFallback}
	}
	if st[0].Color == st[1].Color {
		return solidOf(st[0].Color)
	}
	span := st[1].Offset - st[0].Offset
	if !(span > 0) || !finite(span) {
		return LinearGradientPlan{Kind: LinearGradientTileFallback}
	}
	ngx, ngy := gx/span, gy/span
	if !finite(ngx) || !finite(ngy) || math.Abs(ngx)+math.Abs(ngy) > MaxLinearGradientTileSlope {
		return LinearGradientPlan{Kind: LinearGradientTileFallback}
	}
	c0, c1 := premulOf(st[0].Color), premulOf(st[1].Color)
	if !(c0[3] > 0 || c1[3] > 0) {
		return LinearGradientPlan{Kind: LinearGradientTileSkip}
	}
	return LinearGradientPlan{
		Kind:       LinearGradientTileLinear,
		C0:         scene.Color{R: c0[0], G: c0[1], B: c0[2], A: c0[3]},
		C1:         scene.Color{R: c1[0], G: c1[1], B: c1[2], A: c1[3]},
		X0:         g.X0,
		Y0:         g.Y0,
		GX:         ngx,
		GY:         ngy,
		BaseOffset: st[0].Offset,
		Span:       span,
	}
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

// scaledFloat splits a finite non-zero float64 into mantissa*2^exp in an
// overflow-free integer exponent domain.
type scaledFloat struct {
	m       float64
	exp     int
	nonZero bool
}

func toScaledFloat(v float64) scaledFloat {
	if v == 0 {
		return scaledFloat{}
	}
	m, e := math.Frexp(v)
	return scaledFloat{m: m, exp: e, nonZero: true}
}

func divScaledFloat(num, den float64) scaledFloat {
	if num == 0 {
		return scaledFloat{}
	}
	mn, en := math.Frexp(num)
	md, ed := math.Frexp(den)
	m, dm := math.Frexp(mn / md)
	return scaledFloat{m: m, exp: en - ed + dm, nonZero: true}
}

func linearGradientScaledDir(g *Gradient, dx, dy, ux, uy, vx, vy, s1, s2, detUV float64) (wx, wy scaledFloat, ok bool) {
	if g.HasUserDir {
		if !finite(g.UX) || !finite(g.UY) {
			return scaledFloat{}, scaledFloat{}, false
		}
		return toScaledFloat(g.UX), toScaledFloat(g.UY), true
	}
	px := (vy*dx - vx*dy) / detUV
	py := (-uy*dx + ux*dy) / detUV
	if !finite(px) || !finite(py) {
		return scaledFloat{}, scaledFloat{}, false
	}
	return divScaledFloat(px, s1), divScaledFloat(py, s2), true
}

func linearGradientStep(g *Gradient) (gx, gy float64, ok bool) {
	if !finite(g.X0) || !finite(g.Y0) || !finite(g.X1) || !finite(g.Y1) {
		return 0, 0, false
	}
	dx, dy := g.X1-g.X0, g.Y1-g.Y0
	if !g.HasMatrix {
		l := math.Hypot(dx, dy)
		if !(l > 1e-6) || !finite(l) {
			return 0, 0, false
		}
		gx, gy = (dx/l)/l, (dy/l)/l
		if !finite(gx) || !finite(gy) {
			return 0, 0, false
		}
		return gx, gy, true
	}
	ux, uy, vx, vy, s1, s2, detUV, ok := normalizeMatrix2x2(g.A, g.B, g.C, g.D)
	if !ok {
		return 0, 0, false
	}
	wx, wy, ok := linearGradientScaledDir(g, dx, dy, ux, uy, vx, vy, s1, s2, detUV)
	if !ok || (!wx.nonZero && !wy.nonZero) {
		return 0, 0, false
	}
	eMax := wx.exp
	if !wx.nonZero || (wy.nonZero && wy.exp > eMax) {
		eMax = wy.exp
	}
	var sx, sy float64
	if wx.nonZero {
		sx = math.Ldexp(wx.m, wx.exp-eMax)
	}
	if wy.nonZero {
		sy = math.Ldexp(wy.m, wy.exp-eMax)
	}
	lwScaled := math.Hypot(sx, sy)
	if !(lwScaled > 0) || !finite(lwScaled) {
		return 0, 0, false
	}
	ex, ey := sx/lwScaled, sy/lwScaled
	mlw, dlw := math.Frexp(lwScaled)
	elw := eMax + dlw

	var span1, span2, q1, q2 float64
	if ex != 0 {
		ms1, es1 := math.Frexp(s1)
		d1 := math.Ldexp(ms1*mlw, es1+elw)
		if !(d1 > 0) || !finite(d1) {
			return 0, 0, false
		}
		span1 = ex * d1
		q1 = ex / d1
	}
	if ey != 0 {
		ms2, es2 := math.Frexp(s2)
		d2 := math.Ldexp(ms2*mlw, es2+elw)
		if !(d2 > 0) || !finite(d2) {
			return 0, 0, false
		}
		span2 = ey * d2
		q2 = ey / d2
	}
	physSpan := math.Hypot(ux*span1+vx*span2, uy*span1+vy*span2)
	if !(physSpan > 1e-6) || !finite(physSpan) {
		return 0, 0, false
	}
	gx = (vy*q1 - uy*q2) / detUV
	gy = (-vx*q1 + ux*q2) / detUV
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
	pr1, pr2 := r*s1, r*s2
	degenerate := !(r > 0) || !finite(r) || !matOK || !finite(g.X0) || !finite(g.Y0) ||
		!(pr1 > 0) || !(pr2 > 0) || !finite(pr1) || !finite(pr2)
	var qxx, qxy, qyx, qyy float64
	if !degenerate {
		inv1 := 1.0 / (pr1 * detUV)
		inv2 := 1.0 / (pr2 * detUV)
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
	if !finite(b.x0) || !finite(b.y0) || !finite(b.x1) || !finite(b.y1) || b.x1 < b.x0 || b.y1 < b.y0 {
		return in[:0], tmp
	}
	inside := true
	for _, p := range in {
		if !finite(p.X) || !finite(p.Y) {
			return in[:0], tmp
		}
		if !(p.X >= b.x0 && p.X <= b.x1 && p.Y >= b.y0 && p.Y <= b.y1) {
			inside = false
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
		return Pt{x, interpClamped(p.X, p.Y, q.X, q.Y, x)}
	}
	y := b.y0
	if edge == 3 {
		y = b.y1
	}
	return Pt{interpClamped(p.Y, p.X, q.Y, q.X, y), y}
}
