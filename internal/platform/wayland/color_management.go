package wayland

import (
	"math"

	"github.com/linuxsong/ambi/internal/platform"
)

// wp_color_manager_v1.primaries enum values from color-management-v1.xml.
const (
	wpPrimariesSRGB      uint32 = 1
	wpPrimariesBT2020    uint32 = 6
	wpPrimariesDCIP3     uint32 = 8
	wpPrimariesDisplayP3 uint32 = 9
)

const (
	// gamutCoverageThreshold is the minimum CIE 1931 xy triangle area fraction
	// required to classify an output as covering a reference gamut.
	gamutCoverageThreshold = 0.90

	// ciePrimariesScale converts wp_image_description_info_v1 integer
	// chromaticity coordinates (scaled by 1,000,000) to CIE 1931 xy.
	ciePrimariesScale = 1_000_000.0

	cieAreaEpsilon   = 1e-12
	cieVertexEpsilon = 1e-12
)

type cieXY struct {
	x, y float64
}

type cieTriangle [3]cieXY

var (
	ciePrimariesSRGB = cieTriangle{
		{0.64, 0.33},
		{0.30, 0.60},
		{0.15, 0.06},
	}
	ciePrimariesDisplayP3 = cieTriangle{
		{0.68, 0.32},
		{0.265, 0.69},
		{0.15, 0.06},
	}
	ciePrimariesRec2020 = cieTriangle{
		{0.708, 0.292},
		{0.170, 0.797},
		{0.131, 0.046},
	}
)

// wlColorPrimaries stores scaled CIE 1931 xy coordinates (value * 1,000,000)
// received from wp_image_description_info_v1 primaries/target_primaries events.
type wlColorPrimaries struct {
	rx, ry int32
	gx, gy int32
	bx, by int32
	valid  bool
}

// wlImageDescriptionInfo stages the immutable events emitted by one
// wp_image_description_info_v1 query before its done event commits them.
type wlImageDescriptionInfo struct {
	primaries        wlColorPrimaries
	targetPrimaries  wlColorPrimaries
	primariesNamed   uint32
	hasPrimariesName bool
	maxLum           uint32 // cd/m^2
	referenceLum     uint32 // cd/m^2
	hasLuminances    bool
	targetMaxLum     uint32 // cd/m^2
	hasTargetLum     bool
	hasICC           bool
}

// wlOutputColorState holds the orthogonal color-management domain committed on
// a wlOutputEntry.
type wlOutputColorState struct {
	gamut        platform.ColorGamut
	hdr          bool
	hdrHeadroom  float32
	sdrWhiteNits float32
}

func defaultWLOutputColorState() wlOutputColorState {
	return wlOutputColorState{
		gamut:        platform.ColorGamutSRGB,
		hdr:          false,
		hdrHeadroom:  1.0,
		sdrWhiteNits: 0,
	}
}

// deriveOutputColorState translates a completed wp_image_description_info_v1
// payload into platform display color and luminance metadata.
func deriveOutputColorState(info wlImageDescriptionInfo) wlOutputColorState {
	out := defaultWLOutputColorState()
	out.gamut = deriveColorGamut(info)

	if info.hasLuminances && info.referenceLum > 0 {
		out.sdrWhiteNits = float32(info.referenceLum)
		effectiveMax := info.maxLum
		if info.hasTargetLum && info.targetMaxLum > 0 {
			effectiveMax = info.targetMaxLum
		}
		if effectiveMax > info.referenceLum {
			headroom := float32(float64(effectiveMax) / float64(info.referenceLum))
			if headroom > 1.0 {
				out.hdr = true
				out.hdrHeadroom = headroom
			}
		}
	}
	return out
}

func deriveColorGamut(info wlImageDescriptionInfo) platform.ColorGamut {
	if gamut, ok := classifyPrimariesGamut(info.targetPrimaries); ok {
		return gamut
	}
	if gamut, ok := classifyPrimariesGamut(info.primaries); ok {
		return gamut
	}
	if info.hasPrimariesName {
		return classifyNamedPrimariesGamut(info.primariesNamed)
	}
	return platform.ColorGamutSRGB
}

func classifyNamedPrimariesGamut(named uint32) platform.ColorGamut {
	switch named {
	case wpPrimariesBT2020:
		return platform.ColorGamutRec2020
	case wpPrimariesDCIP3, wpPrimariesDisplayP3:
		return platform.ColorGamutDisplayP3
	default:
		return platform.ColorGamutSRGB
	}
}

func classifyPrimariesGamut(p wlColorPrimaries) (platform.ColorGamut, bool) {
	if !p.valid {
		return platform.ColorGamutSRGB, false
	}
	tri := cieTriangle{
		{float64(p.rx) / ciePrimariesScale, float64(p.ry) / ciePrimariesScale},
		{float64(p.gx) / ciePrimariesScale, float64(p.gy) / ciePrimariesScale},
		{float64(p.bx) / ciePrimariesScale, float64(p.by) / ciePrimariesScale},
	}
	area2 := cieTriangleSignedArea2(tri)
	if math.Abs(area2) <= cieAreaEpsilon {
		return platform.ColorGamutSRGB, false
	}
	if area2 < 0 {
		tri[1], tri[2] = tri[2], tri[1]
	}
	if cieGamutCoverage(ciePrimariesRec2020, tri) >= gamutCoverageThreshold {
		return platform.ColorGamutRec2020, true
	}
	if cieGamutCoverage(ciePrimariesDisplayP3, tri) >= gamutCoverageThreshold {
		return platform.ColorGamutDisplayP3, true
	}
	return platform.ColorGamutSRGB, true
}

func cieTriangleSignedArea2(t cieTriangle) float64 {
	return cieCross(t[0], t[1], t[2])
}

func cieCross(a, b, c cieXY) float64 {
	return (b.x-a.x)*(c.y-a.y) - (b.y-a.y)*(c.x-a.x)
}

func cieNearEqual(a, b cieXY) bool {
	return math.Abs(a.x-b.x) <= cieVertexEpsilon && math.Abs(a.y-b.y) <= cieVertexEpsilon
}

func cieIntersect(s, e cieXY, dS, dE float64) cieXY {
	t := dS / (dS - dE)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return cieXY{
		x: s.x + t*(e.x-s.x),
		y: s.y + t*(e.y-s.y),
	}
}

// cieGamutCoverage returns the fraction of ref's CIE 1931 xy triangle area
// covered by clipper using zero-allocation Sutherland-Hodgman polygon clipping
// into fixed 6-vertex stack buffers. Both triangles must be counter-clockwise.
func cieGamutCoverage(ref, clipper cieTriangle) float64 {
	refArea2 := cieTriangleSignedArea2(ref)
	var bufA, bufB [6]cieXY
	bufA[0], bufA[1], bufA[2] = ref[0], ref[1], ref[2]
	n := 3
	src, dst := bufA[:], bufB[:]
	for i := range 3 {
		edgeA := clipper[i]
		edgeB := clipper[(i+1)%3]
		n = clipPolygonByHalfPlane(src[:n], edgeA, edgeB, dst)
		if n < 3 {
			return 0
		}
		src, dst = dst, src
	}
	interArea2 := ciePolygonArea2(src[:n])
	return interArea2 / refArea2
}

func clipPolygonByHalfPlane(src []cieXY, edgeA, edgeB cieXY, dst []cieXY) int {
	dstN := 0
	appendUnique := func(pt cieXY) {
		if dstN >= len(dst) {
			return
		}
		if dstN > 0 && (cieNearEqual(dst[dstN-1], pt) || cieNearEqual(dst[0], pt)) {
			return
		}
		dst[dstN] = pt
		dstN++
	}

	s := src[len(src)-1]
	dS := cieCross(edgeA, edgeB, s)
	sIn := dS >= 0
	for _, e := range src {
		dE := cieCross(edgeA, edgeB, e)
		eIn := dE >= 0
		switch {
		case sIn && eIn:
			appendUnique(e)
		case sIn && !eIn:
			appendUnique(cieIntersect(s, e, dS, dE))
		case !sIn && eIn:
			appendUnique(cieIntersect(s, e, dS, dE))
			appendUnique(e)
		}
		s, dS, sIn = e, dE, eIn
	}
	return dstN
}

func ciePolygonArea2(poly []cieXY) float64 {
	var sum float64
	n := len(poly)
	for i := range n {
		a := poly[i]
		b := poly[(i+1)%n]
		sum += a.x*b.y - b.x*a.y
	}
	return math.Abs(sum)
}
