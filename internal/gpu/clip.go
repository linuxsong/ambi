package gpu

import (
	"fmt"
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"

	"github.com/linuxsong/ambi/internal/scene"
)

// Rounded clips (ADR-057 §4.2).
//
// Every instance carries the index of a clip mask chain in the frame's
// RGBA32Float mask table, or -1. A chain lists at most
// scene.MaxClipMaskDepth masks, innermost first; the shader walks it with a
// bounded loop. The scene splits deeper nesting into segment layers.
//
// Per draw, buildCommands drops from the chain the masks that cover every
// pixel the draw can touch, and drops the draw when a mask covers none of
// them (as Skia's ClipStack and WebRender's clip chains do). The test is
// conservative: it works in target pixels, keeps the anti-aliased band
// around each contour, and uses a convex region inside each mask, so the
// shader would have computed full or zero coverage anyway and the pixels do
// not change. The reduced chains are interned per target, sharing their
// outer masks.

const (
	clipMaskTexWidth  = 256
	clipMasksPerRow   = clipMaskTexWidth / 4 // 64 masks per row, 4 vec4<f32> texels each
	clipMaskRowFloats = clipMaskTexWidth * 4 // 1024 float32s (4096 bytes) per row, 256-byte aligned
	clipMaskItemFloat = 16

	// clipFullMargin is how far inside a contour, in pixels, a pixel center
	// must lie for clip_mask_sample to return full coverage: 0.55 for the
	// analytic fast path of rounded masks, and enough for the four RGSS taps
	// of inset masks to reach their saturated ramp.
	clipFullMargin = 0.55

	// clipSafeCoordLimit is the coordinate/extent threshold above which a clip
	// mask uses float64 scissor-relative classification and lossless far-edge
	// safe-box clamping so float32 GPU math keeps full precision without
	// overflow.
	clipSafeCoordLimit = maxSafeBatchCoord

	// clipClampPad places clamped far edges well past the 0.55 px AA ramp so
	// they cannot affect any pixel center or RGSS tap inside the scissor.
	clipClampPad = 64.0

	// clipArcGuardMargin is the conservative margin around the scissor used to
	// decide whether a corner arc quadrant can reach any RGSS tap.
	clipArcGuardMargin = clipFullMargin + 1.0
)

// A chain's masks are tracked in one uint64 bit set.
var _ [64 - scene.MaxClipMaskDepth]struct{}

// disableClipSkip turns the per-draw chain reduction off, so tests can
// compare pixels with and without it.
var disableClipSkip = false

type clipMaskGPU struct {
	rect   [4]float32
	radii  [4]float32
	insets [4]float32
	meta   [4]float32 // parent index as float32 (-1 for chain end), 0, 0, 0
}

// clipBox is a closed range of pixel center positions in target pixels.
type clipBox struct{ x0, y0, x1, y1 float64 }

var (
	clipBoxAll  = clipBox{math.Inf(-1), math.Inf(-1), math.Inf(1), math.Inf(1)}
	clipBoxNone = clipBox{0, 0, -1, -1}
)

func (b clipBox) intersect(o clipBox) clipBox {
	return clipBox{max(b.x0, o.x0), max(b.y0, o.y0), min(b.x1, o.x1), min(b.y1, o.y1)}
}

func (b clipBox) empty() bool { return !(b.x0 <= b.x1 && b.y0 <= b.y1) }

func (b clipBox) inside(o clipBox) bool {
	return b.x0 >= o.x0 && b.y0 >= o.y0 && b.x1 <= o.x1 && b.y1 <= o.y1
}

// rectBox returns the pixel centers a draw of rectangle (x, y, w, h) grown by
// grow pixels can shade.
func rectBox(x, y, w, h, grow float32) clipBox {
	g := float64(grow)
	return clipBox{float64(x) - g, float64(y) - g, float64(x) + float64(w) + g, float64(y) + float64(h) + g}
}

// scissorBox returns the pixel centers kept by a scissor.
func scissorBox(x, y, w, h uint32) clipBox {
	if w == 0 || h == 0 {
		return clipBoxNone
	}
	return clipBox{float64(x) + 0.5, float64(y) + 0.5, float64(x+w) - 0.5, float64(y+h) - 0.5}
}

// clipElement is one mask of the chain selected in a target, in target
// pixels, with the regions the per-draw test uses.
type clipElement struct {
	src     int32 // scene ClipMasks index
	mask    clipMaskGPU
	clamped bool // true when mask was rewritten against the active scissor
	// outer holds every pixel center the mask covers at all.
	outer clipBox
	// Pixel centers in hband or vband, or in inner and within each rounded
	// corner's circle shrunk by the margin, are covered fully.
	inner, hband, vband clipBox
	center              [4][2]float64 // corner circle centers (TL, TR, BR, BL)
	radius              [4]float64    // corner radii shrunk by the margin
	arcs                uint8         // corners whose circle test applies
}

// full reports whether the mask covers every pixel center in b.
func (e *clipElement) full(b clipBox) bool {
	if b.inside(e.hband) || b.inside(e.vband) {
		return true
	}
	if e.arcs == 0 || !b.inside(e.inner) {
		return false
	}
	// The region is convex, so the corner of b nearest each mask corner
	// decides; it lies in the corner's quadrant only if part of b does.
	for i := range 4 {
		if e.arcs&(1<<i) == 0 {
			continue
		}
		vx, vy := b.x0, b.y0
		if i == 1 || i == 2 {
			vx = b.x1
		}
		if i >= 2 {
			vy = b.y1
		}
		c := e.center[i]
		inX := (i == 0 || i == 3) && vx <= c[0] || (i == 1 || i == 2) && vx >= c[0]
		inY := i <= 1 && vy <= c[1] || i >= 2 && vy >= c[1]
		if inX && inY && !(e.radius[i] > 0 && math.Hypot(c[0]-vx, c[1]-vy) <= e.radius[i]) {
			return false
		}
	}
	return true
}

// ulp32 is the spacing of float32 values near v.
func ulp32(v float64) float64 {
	f := float32(math.Abs(v))
	return float64(math.Nextafter32(f, float32(math.Inf(1))) - f)
}

// ulp64 is the spacing of float64 values near v.
func ulp64(v float64) float64 {
	a := math.Abs(v)
	if a == 0 {
		return 0
	}
	return math.Nextafter(a, math.Inf(1)) - a
}

func hasPositive4(v [4]float32) bool {
	return v[0] > 0 || v[1] > 0 || v[2] > 0 || v[3] > 0
}

func scissorFinite(s clipBox) bool {
	return !s.empty() &&
		!math.IsInf(s.x0, 0) && !math.IsInf(s.y0, 0) &&
		!math.IsInf(s.x1, 0) && !math.IsInf(s.y1, 0)
}

func edgeMargin64(a, b, c float64) float64 {
	return clipFullMargin + 1.0/64 + 2*ulp64(max(math.Abs(a), math.Abs(b), math.Abs(c)))
}

// subEdge64 computes origin + extent - inset + delta in float64 with the
// cancellation-safe grouping that minimizes rounding when huge coordinates
// cancel near the viewport.
func subEdge64(origin, extent, inset, delta float64) (val, margin float64) {
	sum := origin + extent
	rem := extent - inset
	var raw, mid float64
	if math.Abs(rem) < math.Abs(sum) {
		raw = origin + rem
		mid = rem
	} else {
		raw = sum - inset
		mid = sum
	}
	val = raw + delta
	return val, edgeMargin64(mid, raw, val)
}

type clipCorner64 struct {
	cx, cy float64
	ax, ay float64
	margin float64
	active bool
}

type clipGeom64 struct {
	x0, y0, x1, y1     float64
	bx0, by0, bx1, by1 float64
	mx0, my0, mx1, my1 float64
	rr                 [4]float64
	ins                [4]float64
	hasInsets          bool
	corners            [4]clipCorner64
}

func buildClipGeom64(m scene.ClipMask, dx, dy float32, radii, ins [4]float32) (clipGeom64, bool) {
	rx, ry := float64(m.Rect.X), float64(m.Rect.Y)
	w, h := float64(m.Rect.W), float64(m.Rect.H)
	dx64, dy64 := float64(dx), float64(dy)
	x0, y0 := rx+dx64, ry+dy64
	x1Raw, y1Raw := rx+w, ry+h
	x1, y1 := x1Raw+dx64, y1Raw+dy64

	g := clipGeom64{
		x0: x0, y0: y0, x1: x1, y1: y1,
		bx0: x0, by0: y0, bx1: x1, by1: y1,
		mx0: edgeMargin64(rx, dx64, x0),
		my0: edgeMargin64(ry, dy64, y0),
		mx1: edgeMargin64(x1Raw, dx64, x1),
		my1: edgeMargin64(y1Raw, dy64, y1),
	}
	maxR := max(min(w, h), 0)
	for i, v := range radii {
		g.rr[i] = min(max(float64(v), 0), maxR)
	}
	if hasPositive4(ins) {
		g.hasInsets = true
		for i, v := range ins {
			g.ins[i] = float64(v)
		}
		top, right, bottom, left := g.ins[0], g.ins[1], g.ins[2], g.ins[3]
		if !(w-right > left && h-bottom > top) {
			return g, false
		}
		bx0Raw, by0Raw := rx+left, ry+top
		g.bx0, g.by0 = bx0Raw+dx64, by0Raw+dy64
		g.mx0 = edgeMargin64(bx0Raw, dx64, g.bx0)
		g.my0 = edgeMargin64(by0Raw, dy64, g.by0)
		g.bx1, g.mx1 = subEdge64(rx, w, right, dx64)
		g.by1, g.my1 = subEdge64(ry, h, bottom, dy64)
		if !(g.bx1 > g.bx0 && g.by1 > g.by0) {
			return g, false
		}
	}
	initClipCorners64(&g)
	return g, true
}

func initClipCorners64(g *clipGeom64) {
	top, right, bottom, left := g.ins[0], g.ins[1], g.ins[2], g.ins[3]
	adjX := [4]float64{left, right, right, left}
	adjY := [4]float64{top, top, bottom, bottom}
	edgeX := [4]float64{g.bx0, g.bx1, g.bx1, g.bx0}
	edgeY := [4]float64{g.by0, g.by0, g.by1, g.by1}
	dirX := [4]float64{1, -1, -1, 1}
	dirY := [4]float64{1, 1, -1, -1}
	mEdgeX := [4]float64{g.mx0, g.mx1, g.mx1, g.mx0}
	mEdgeY := [4]float64{g.my0, g.my0, g.my1, g.my1}
	for i := range 4 {
		ax := g.rr[i]
		ay := g.rr[i]
		active := ax > 0
		if g.hasInsets {
			ax -= adjX[i]
			ay -= adjY[i]
			active = ax > 1e-5 && ay > 1e-5
		}
		if !active {
			continue
		}
		cx := edgeX[i] + dirX[i]*ax
		cy := edgeY[i] + dirY[i]*ay
		mc := clipFullMargin + 1.0/64 + 4*ulp64(max(math.Abs(cx), math.Abs(cy), ax, ay))
		g.corners[i] = clipCorner64{
			cx: cx, cy: cy, ax: ax, ay: ay,
			margin: max(mc, mEdgeX[i], mEdgeY[i]),
			active: true,
		}
	}
}

// boxCorner returns the corner of b either nearest to (nearestCenter=true) or
// farthest from (nearestCenter=false, i.e. nearest the mask corner) mask corner
// i (TL, TR, BR, BL).
func boxCorner(b clipBox, corner int, nearestCenter bool) (float64, float64) {
	pickMaxX := corner == 1 || corner == 2
	pickMaxY := corner >= 2
	if nearestCenter {
		pickMaxX = !pickMaxX
		pickMaxY = !pickMaxY
	}
	vx, vy := b.x0, b.y0
	if pickMaxX {
		vx = b.x1
	}
	if pickMaxY {
		vy = b.y1
	}
	return vx, vy
}

func inCornerQuadrant(px, py, cx, cy float64, corner int, slack float64) bool {
	inX := (corner == 0 || corner == 3) && px <= cx+slack || (corner == 1 || corner == 2) && px >= cx-slack
	inY := corner <= 1 && py <= cy+slack || corner >= 2 && py >= cy-slack
	return inX && inY
}

func (g *clipGeom64) outsideScissor(s clipBox) bool {
	if s.x1 < g.bx0-g.mx0 || s.x0 > g.bx1+g.mx1 || s.y1 < g.by0-g.my0 || s.y0 > g.by1+g.my1 {
		return true
	}
	for i, c := range g.corners {
		if !c.active {
			continue
		}
		vx, vy := boxCorner(s, i, true)
		if !inCornerQuadrant(vx, vy, c.cx, c.cy, i, 0) {
			continue
		}
		ux, uy := math.Abs(vx-c.cx), math.Abs(vy-c.cy)
		if !g.hasInsets {
			if math.Hypot(ux, uy) >= c.ax+c.margin {
				return true
			}
			continue
		}
		// First-order ellipse SDF (ellipse_corner_dist) can underestimate true
		// Euclidean distance by up to 2x near high-eccentricity tips: to guarantee
		// every RGSS tap (|o_x|, |o_y| <= 0.375) stays past the +0.125 ramp cutoff,
		// require outer exclusion margin M >= 0.375 + 2*0.125 = 0.625 (+ slack/ULP).
		mOut := c.margin + (0.625 - clipFullMargin)
		uxm, uym := max(ux-mOut, 0), max(uy-mOut, 0)
		if math.Hypot(uxm/c.ax, uym/c.ay) >= 1.0 {
			return true
		}
	}
	return false
}

func (g *clipGeom64) coversScissor(s clipBox) bool {
	if s.x0 < g.bx0+g.mx0 || s.x1 > g.bx1-g.mx1 || s.y0 < g.by0+g.my0 || s.y1 > g.by1-g.my1 {
		return false
	}
	for i, c := range g.corners {
		if !c.active {
			continue
		}
		vx, vy := boxCorner(s, i, false)
		if !inCornerQuadrant(vx, vy, c.cx, c.cy, i, c.margin) {
			continue
		}
		if !g.hasInsets {
			if !(c.ax > c.margin && math.Hypot(c.cx-vx, c.cy-vy) <= c.ax-c.margin) {
				return false
			}
			continue
		}
		tx, ty := c.cx-vx, c.cy-vy
		if i == 1 || i == 2 {
			tx = -tx
		}
		if i >= 2 {
			ty = -ty
		}
		uxp, uyp := max(tx, 0)+c.margin, max(ty, 0)+c.margin
		if !(c.ax > c.margin && c.ay > c.margin && math.Hypot(uxp/c.ax, uyp/c.ay) <= 1.0) {
			return false
		}
	}
	return true
}

func clampAxisRange(
	x0, x1, bx0, bx1, ins0, ins1, safe0, safe1, minSpan float64,
	clamp0, clamp1, change0, change1 bool,
) (nx0, nx1, nIns0, nIns1 float64) {
	nbx0, nbx1 := bx0, bx1
	if clamp0 {
		nbx0 = safe0
	}
	if clamp1 {
		nbx1 = safe1
	}
	nx0, nx1, nIns0, nIns1 = x0, x1, ins0, ins1
	switch {
	case change0 && change1:
		nx0, nx1, nIns0, nIns1 = nbx0, nbx1, 0, 0
	case change0:
		nx0 = max(x0, min(nbx0, nx1-minSpan))
		if clamp0 {
			nIns0 = 0
		} else {
			nIns0 = max(0, nbx0-nx0)
		}
	case change1:
		nx1 = min(x1, max(nbx1, nx0+minSpan))
		if clamp1 {
			nIns1 = 0
		} else {
			nIns1 = max(0, nx1-nbx1)
		}
	}
	return nx0, nx1, nIns0, nIns1
}

// clampedAxisSpan32 converts [x0, x1] to float32 (origin, span) without
// letting origin rounding shrink span below minSpan on a clamped far edge.
func clampedAxisSpan32(x0, x1 float64, clamp0, clamp1 bool, minSpan float32) (origin, span float32) {
	origin = float32(x0)
	span = float32(x1 - float64(origin))
	if !(span < minSpan) {
		return origin, span
	}
	if clamp0 && !clamp1 {
		origin = math.Nextafter32(origin, float32(math.Inf(-1)))
		span = float32(x1 - float64(origin))
	} else if clamp1 && !clamp0 {
		span = minSpan
	}
	return origin, span
}

// tryClampLargeClip pulls distant edges that cannot affect scissor into a
// lossless safe box and zeroes the discarded corner radii. Returns false when
// clamping cannot produce a finite valid box that improves coordinate health.
func tryClampLargeClip(e *clipElement, g *clipGeom64, s clipBox) bool {
	var arcActive [4]bool
	var nr [4]float64
	maxKeptR := 0.0
	for i, c := range g.corners {
		if !c.active {
			continue
		}
		vx, vy := boxCorner(s, i, false)
		if inCornerQuadrant(vx, vy, c.cx, c.cy, i, clipArcGuardMargin+c.margin) {
			arcActive[i] = true
			nr[i] = g.rr[i]
			maxKeptR = max(maxKeptR, nr[i])
		}
	}

	safeL, safeT := math.Floor(s.x0)-clipClampPad, math.Floor(s.y0)-clipClampPad
	safeR, safeB := math.Ceil(s.x1)+clipClampPad, math.Ceil(s.y1)+clipClampPad
	clampL := !arcActive[0] && !arcActive[3] && g.bx0 < safeL
	clampR := !arcActive[1] && !arcActive[2] && g.bx1 > safeR
	clampT := !arcActive[0] && !arcActive[1] && g.by0 < safeT
	clampB := !arcActive[2] && !arcActive[3] && g.by1 > safeB
	changeL := clampL || (!arcActive[0] && !arcActive[3] && g.ins[3] > clipSafeCoordLimit)
	changeR := clampR || (!arcActive[1] && !arcActive[2] && g.ins[1] > clipSafeCoordLimit)
	changeT := clampT || (!arcActive[0] && !arcActive[1] && g.ins[0] > clipSafeCoordLimit)
	changeB := clampB || (!arcActive[2] && !arcActive[3] && g.ins[2] > clipSafeCoordLimit)
	if !changeL && !changeR && !changeT && !changeB {
		return false
	}

	nx0, nx1, nLeft, nRight := clampAxisRange(
		g.x0, g.x1, g.bx0, g.bx1, g.ins[3], g.ins[1], safeL, safeR, maxKeptR,
		clampL, clampR, changeL, changeR,
	)
	ny0, ny1, nTop, nBottom := clampAxisRange(
		g.y0, g.y1, g.by0, g.by1, g.ins[0], g.ins[2], safeT, safeB, maxKeptR,
		clampT, clampB, changeT, changeB,
	)

	// clip_mask_sample skips masks whose four radii are all <= 0. When clamping
	// drops every corner radius while straight edges still clip scissor, place
	// a sentinel radius on a clamped far edge (or a matched square inset corner)
	// so straight-edge clipping stays active without altering any pixel in scissor.
	if maxKeptR == 0 {
		switch {
		case clampL || clampT:
			nr[0] = min(1.0, min(nx1-nx0, ny1-ny0)*0.5)
		case clampR:
			nr[1] = min(1.0, min(nx1-nx0, ny1-ny0)*0.5)
		case clampB:
			nr[2] = min(1.0, min(nx1-nx0, ny1-ny0)*0.5)
		case changeL:
			nx0 -= 1.0
			nLeft += 1.0
			nr[0] = 1.0
		case changeR:
			nx1 += 1.0
			nRight += 1.0
			nr[1] = 1.0
		case changeT:
			ny0 -= 1.0
			nTop += 1.0
			nr[0] = 1.0
		case changeB:
			ny1 += 1.0
			nBottom += 1.0
			nr[2] = 1.0
		}
	}

	maxKeptR32 := float32(maxKeptR)
	nx0f, nw := clampedAxisSpan32(nx0, nx1, clampL, clampR, maxKeptR32)
	ny0f, nh := clampedAxisSpan32(ny0, ny1, clampT, clampB, maxKeptR32)
	if !(nw > 0 && nh > 0) || math.IsInf(float64(nw), 0) || math.IsInf(float64(nh), 0) || min(nw, nh) < maxKeptR32 {
		return false
	}
	oldBig := max(math.Abs(g.x0), math.Abs(g.y0), math.Abs(g.x1), math.Abs(g.y1), g.x1-g.x0, g.y1-g.y0, g.ins[0], g.ins[1], g.ins[2], g.ins[3])
	newBig := max(math.Abs(float64(nx0f)), math.Abs(float64(ny0f)), math.Abs(float64(nx0f)+float64(nw)), math.Abs(float64(ny0f)+float64(nh)), float64(nw), float64(nh), nTop, nRight, nBottom, nLeft)
	if newBig > clipSafeCoordLimit && !(newBig < oldBig) {
		return false
	}
	e.mask = clipMaskGPU{
		rect:   [4]float32{nx0f, ny0f, nw, nh},
		radii:  [4]float32{float32(nr[0]), float32(nr[1]), float32(nr[2]), float32(nr[3])},
		insets: [4]float32{float32(nTop), float32(nRight), float32(nBottom), float32(nLeft)},
	}
	e.clamped = true
	return true
}

func populateClipRegions(e *clipElement, x0, y0, w, h, x1, y1, big float64) {
	r := e.mask.rect
	mg := clipFullMargin + 1.0/64 + 8*ulp32(big)
	var rr [4]float64
	for i, v := range e.mask.radii {
		rr[i] = min(max(float64(v), 0), max(min(w, h), 0))
	}
	ins := e.mask.insets
	if hasPositive4(ins) {
		// Inner border contour: elliptical corners whose radii shrink by the
		// adjacent insets. Only the straight bands are used.
		if !(r[2]-ins[1] > ins[3] && r[3]-ins[2] > ins[0]) {
			e.outer = clipBoxNone // the shader covers nothing (same float32 test)
			return
		}
		top, right, bottom, left := float64(ins[0]), float64(ins[1]), float64(ins[2]), float64(ins[3])
		sx, sy, ex, ey := x0+left, y0+top, x1-right, y1-bottom
		e.outer = clipBox{sx - mg, sy - mg, ex + mg, ey + mg}
		e.inner = clipBox{sx + mg, sy + mg, ex - mg, ey - mg}
		topR := max(rr[0]-top, rr[1]-top, 0)
		bottomR := max(rr[3]-bottom, rr[2]-bottom, 0)
		leftR := max(rr[0]-left, rr[3]-left, 0)
		rightR := max(rr[1]-right, rr[2]-right, 0)
		e.hband = clipBox{sx + mg, sy + topR + mg, ex - mg, ey - bottomR - mg}
		e.vband = clipBox{sx + leftR + mg, sy + mg, ex - rightR - mg, ey - mg}
		return
	}
	e.outer = clipBox{x0 - mg, y0 - mg, x1 + mg, y1 + mg}
	e.inner = clipBox{x0 + mg, y0 + mg, x1 - mg, y1 - mg}
	e.hband = clipBox{x0 + mg, y0 + max(rr[0], rr[1], mg), x1 - mg, y1 - max(rr[3], rr[2], mg)}
	e.vband = clipBox{x0 + max(rr[0], rr[3], mg), y0 + mg, x1 - max(rr[1], rr[2], mg), y1 - mg}
	e.center = [4][2]float64{{x0 + rr[0], y0 + rr[0]}, {x1 - rr[1], y0 + rr[1]}, {x1 - rr[2], y1 - rr[2]}, {x0 + rr[3], y1 - rr[3]}}
	for i, v := range rr {
		if v > 0 {
			e.arcs |= 1 << i
			e.radius[i] = v - mg
		}
	}
}

func classifyAndClampLargeClip(e *clipElement, m scene.ClipMask, dx, dy float32, scissor clipBox) {
	if scissor.empty() {
		e.outer = clipBoxNone
		return
	}
	if !scissorFinite(scissor) {
		return
	}
	g, ok := buildClipGeom64(m, dx, dy, e.mask.radii, e.mask.insets)
	if !ok || g.outsideScissor(scissor) {
		e.outer = clipBoxNone
		return
	}
	isFull := g.coversScissor(scissor)
	clamped := tryClampLargeClip(e, &g, scissor)
	if isFull {
		e.hband, e.vband = clipBoxAll, clipBoxAll
		return
	}
	if clamped && !e.outer.empty() {
		r := e.mask.rect
		cx0, cy0 := float64(r[0]), float64(r[1])
		cw, ch := float64(r[2]), float64(r[3])
		cx1, cy1 := cx0+cw, cy0+ch
		cbig := max(math.Abs(cx0), math.Abs(cy0), math.Abs(cx1), math.Abs(cy1), cw, ch, 1<<14)
		if cbig < 1<<60 {
			populateClipRegions(e, cx0, cy0, cw, ch, cx1, cy1, cbig)
		}
	}
}

// newClipElement translates scene mask m by (dx, dy) and derives its regions
// relative to the active scissor.
func newClipElement(src int32, m scene.ClipMask, dx, dy float32, scissor clipBox) clipElement {
	var radii [4]float32
	if rectFinite(m.Rect) {
		radii = scene.NormalizeRadii(m.Rect, m.Radii)
	}
	e := clipElement{src: src, mask: clipMaskGPU{
		rect:   [4]float32{m.Rect.X + dx, m.Rect.Y + dy, m.Rect.W, m.Rect.H},
		radii:  radii,
		insets: sanitizeNonNegFinite4(m.Insets),
	}, outer: clipBoxAll, inner: clipBoxNone, hband: clipBoxNone, vband: clipBoxNone}
	if !hasPositive4(radii) {
		// The shader skips masks without radii.
		e.hband, e.vband = clipBoxAll, clipBoxAll
		return e
	}
	x0, y0 := float64(m.Rect.X)+float64(dx), float64(m.Rect.Y)+float64(dy)
	w, h := float64(m.Rect.W), float64(m.Rect.H)
	x1, y1 := (float64(m.Rect.X)+w)+float64(dx), (float64(m.Rect.Y)+h)+float64(dy)
	big := max(math.Abs(x0), math.Abs(y0), math.Abs(x1), math.Abs(y1), w, h, 1<<14)
	if big > clipSafeCoordLimit {
		classifyAndClampLargeClip(&e, m, dx, dy, scissor)
		return e
	}
	r := e.mask.rect
	rx0, ry0 := float64(r[0]), float64(r[1])
	populateClipRegions(&e, rx0, ry0, w, h, rx0+w, ry0+h, big)
	return e
}

// clipState is the clip selected in a draw target.
type clipState struct {
	head      int32   // scene mask of the selected clip; -1 when unmasked
	base      int32   // start of the target's chains in Context.clipElems
	n         int32   // masks in the chain, at clipElems[base:base+n], outermost first
	scissor   clipBox // pixel centers the scissor keeps
	core      clipBox // pixel centers every mask of the chain covers fully
	clamped   uint64  // bit mask of elements rewritten against scissor
	lastKeep  uint64  // the most recent reduced chain
	lastIndex float32
}

type clipNodeKey struct{ layer, src, parent int32 }

type clampedClipNodeKey struct {
	layer, src, parent int32
	rect               [4]float32
	radii              [4]float32
	insets             [4]float32
}

type clipChainKey struct {
	layer, head int32
	keep        uint64
}

// selectClip makes the clip with mask chain head and pixel centers scissor
// current in t.
func (c *Context) selectClip(sc *scene.Scene, t *drawTarget, head int32, scissor clipBox) {
	cs := &t.clip
	c.clipElems = c.clipElems[:cs.base]
	cs.head, cs.n, cs.scissor, cs.core = head, 0, scissor, clipBoxAll
	cs.clamped, cs.lastKeep, cs.lastIndex = 0, 0, -1
	var chain [scene.MaxClipMaskDepth]int32
	n := 0
	for i := head; i >= 0 && n < len(chain); i = sc.ClipMasks[i].Parent {
		chain[n] = i
		n++
	}
	for k := n - 1; k >= 0; k-- {
		e := newClipElement(chain[k], sc.ClipMasks[chain[k]], t.dx, t.dy, scissor)
		cs.core = cs.core.intersect(e.hband).intersect(e.vband)
		if e.clamped {
			cs.clamped |= 1 << (n - 1 - k)
		}
		c.clipElems = append(c.clipElems, e)
	}
	cs.n = int32(n)
	if n == 0 {
		cs.head = -1
	}
}

// hasEmptyClip reports whether any mask in cs is proven empty over cs.scissor.
func (c *Context) hasEmptyClip(cs *clipState) bool {
	elems := c.clipElems[cs.base : cs.base+cs.n]
	for i := range elems {
		if elems[i].outer.empty() {
			return true
		}
	}
	return false
}

// clipFor returns the chain index for a draw shading at most the pixel
// centers in b, and false when the draw shows nothing.
func (c *Context) clipFor(t *drawTarget, b clipBox) (float32, bool) {
	cs := &t.clip
	if cs.n == 0 {
		return -1, true
	}
	all := uint64(1)<<cs.n - 1
	keep := all
	if !disableClipSkip {
		// Slack for the float32 vertex math placing the quad.
		const slack = 1.0 / 64
		b = clipBox{b.x0 - slack, b.y0 - slack, b.x1 + slack, b.y1 + slack}.intersect(cs.scissor)
		if b.empty() {
			return 0, false
		}
		if b.inside(cs.core) {
			return -1, true
		}
		keep = 0
		for k, e := range c.clipElems[cs.base : cs.base+cs.n] {
			if b.intersect(e.outer).empty() {
				return 0, false
			}
			if !e.full(b) {
				keep |= 1 << k
			}
		}
		if keep == 0 {
			return -1, true
		}
	}
	if keep == cs.lastKeep {
		return cs.lastIndex, true
	}
	idx := c.clipChain(t, keep)
	cs.lastKeep, cs.lastIndex = keep, idx
	return idx, true
}

// internClipNode returns the mask table index of e under parent, keeping the
// hot unclamped path on the compact 12-byte clipNodeKey while keying clamped
// scissor-dependent masks by their rewritten geometry.
func (c *Context) internClipNode(layer int32, e *clipElement, parent int32) int32 {
	if !e.clamped {
		nk := clipNodeKey{layer, e.src, parent}
		if idx, ok := c.clipNodes[nk]; ok {
			return idx
		}
		idx := int32(len(c.clipMasks))
		m := e.mask
		m.meta[0] = float32(parent)
		c.clipMasks = append(c.clipMasks, m)
		c.clipNodes[nk] = idx
		return idx
	}
	if c.clampedClipNodes == nil {
		c.clampedClipNodes = map[clampedClipNodeKey]int32{}
	}
	ck := clampedClipNodeKey{
		layer: layer, src: e.src, parent: parent,
		rect: e.mask.rect, radii: e.mask.radii, insets: e.mask.insets,
	}
	if idx, ok := c.clampedClipNodes[ck]; ok {
		return idx
	}
	idx := int32(len(c.clipMasks))
	m := e.mask
	m.meta[0] = float32(parent)
	c.clipMasks = append(c.clipMasks, m)
	c.clampedClipNodes[ck] = idx
	return idx
}

// clipChain returns the index of the chain of t's current masks in keep.
func (c *Context) clipChain(t *drawTarget, keep uint64) float32 {
	cs := &t.clip
	useChainCache := keep&cs.clamped == 0
	key := clipChainKey{t.layer, cs.head, keep}
	if useChainCache {
		if idx, ok := c.clipChains[key]; ok {
			return idx
		}
	}
	parent := int32(-1)
	elems := c.clipElems[cs.base : cs.base+cs.n]
	for k := range elems {
		if keep&(1<<k) == 0 {
			continue
		}
		parent = c.internClipNode(t.layer, &elems[k], parent)
	}
	if useChainCache {
		c.clipChains[key] = float32(parent)
	}
	return float32(parent)
}

// resetClips clears the clip scratch for a frame.
func (c *Context) resetClips() {
	c.clipMasks = c.clipMasks[:0]
	c.clipElems = c.clipElems[:0]
	if c.clipNodes == nil {
		c.clipNodes = map[clipNodeKey]int32{}
		c.clipChains = map[clipChainKey]float32{}
	}
	clear(c.clipNodes)
	clear(c.clampedClipNodes)
	clear(c.clipChains)
}

func sanitizeNonNegFinite4(v [4]float32) [4]float32 {
	for i, x := range v {
		if !(x > 0) || math.IsInf(float64(x), 0) {
			v[i] = 0
		}
	}
	return v
}

func rectFinite(r scene.Rect) bool {
	return !math.IsNaN(float64(r.X)) && !math.IsNaN(float64(r.Y)) &&
		!math.IsNaN(float64(r.W)) && !math.IsNaN(float64(r.H)) &&
		!math.IsInf(float64(r.X), 0) && !math.IsInf(float64(r.Y), 0) &&
		!math.IsInf(float64(r.W), 0) && !math.IsInf(float64(r.H), 0)
}

// checkMaskTexture reports whether the frame's mask table fits the texture
// limit, before anything is created or written.
func (c *Context) checkMaskTexture() error {
	if rows := (len(c.clipMasks) + clipMasksPerRow - 1) / clipMasksPerRow; rows > maxImageSize {
		return sceneContentErr(fmt.Errorf("gpu: clip masks need %d rows, more than %d", rows, maxImageSize))
	}
	return nil
}

// prepareMaskTexture grows the mask table texture to hold needMasks masks.
// The old texture and the bind groups using it stay valid until the new one
// exists.
func (c *Context) prepareMaskTexture(needMasks int) error {
	s := c.activeSlot()
	needRows := max(1, (needMasks+clipMasksPerRow-1)/clipMasksPerRow)
	if s.maskTex != 0 && needRows <= s.maskTexHeight {
		return nil
	}
	h := max(1, s.maskTexHeight)
	for h < needRows {
		h = min(h*2, maxImageSize)
	}
	tex := c.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "clip masks",
		Usage:  webgpu.TextureUsageCopyDestination | webgpu.TextureUsageTextureBinding,
		Size:   webgpu.Extent3D{Width: clipMaskTexWidth, Height: uint32(h), DepthOrArrayLayers: 1},
		Format: webgpu.TextureFormatRGBA32Float,
	})
	if tex == 0 {
		return c.faultOr("gpu: clip mask texture creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTexture(tex)
		return err
	}
	view := c.draw.CreateTextureView(tex)
	if view == 0 {
		c.draw.ReleaseTexture(tex)
		return c.faultOr("gpu: clip mask view creation failed")
	}
	if err := c.fault(); err != nil {
		c.draw.ReleaseTextureView(view)
		c.draw.ReleaseTexture(tex)
		return err
	}
	s.releaseMaskTexture(c)
	s.maskTex, s.maskTexView, s.maskTexHeight = tex, view, h
	s.maskTexGen++
	c.invalidateMaskBindGroups(s)
	return nil
}

// uploadMaskTexture writes the frame's mask table.
func (c *Context) uploadMaskTexture() {
	n := len(c.clipMasks)
	if n == 0 {
		return
	}
	s := c.activeSlot()
	rows := (n + clipMasksPerRow - 1) / clipMasksPerRow
	floats := rows * clipMaskRowFloats
	c.clipMaskData = slices.Grow(c.clipMaskData[:0], floats)[:floats]
	for i, m := range c.clipMasks {
		base := i * clipMaskItemFloat
		copy(c.clipMaskData[base:base+4], m.rect[:])
		copy(c.clipMaskData[base+4:base+8], m.radii[:])
		copy(c.clipMaskData[base+8:base+12], m.insets[:])
		copy(c.clipMaskData[base+12:base+16], m.meta[:])
	}
	clear(c.clipMaskData[n*clipMaskItemFloat : floats])
	c.draw.WriteTexture(
		webgpu.TextureCopy{Texture: s.maskTex},
		bytesOf(c.clipMaskData),
		webgpu.TextureDataLayout{BytesPerRow: clipMaskRowFloats * 4, RowsPerImage: uint32(rows)},
		webgpu.Extent3D{Width: clipMaskTexWidth, Height: uint32(rows), DepthOrArrayLayers: 1},
	)
}

func (s *frameUploadSlot) releaseMaskTexture(c *Context) {
	if s.maskTexView != 0 {
		c.draw.ReleaseTextureView(s.maskTexView)
		s.maskTexView = 0
	}
	if s.maskTex != 0 {
		c.draw.ReleaseTexture(s.maskTex)
		s.maskTex = 0
	}
	s.maskTexHeight = 0
}

// invalidateMaskBindGroups releases only slot s's shared @group(0) bind groups
// holding the replaced mask table view (main target and page slots), leaving
// other potentially in-flight upload slots untouched.
func (c *Context) invalidateMaskBindGroups(s *frameUploadSlot) {
	c.pageGroups = c.pageGroups[:0]
	if s.mainGroup != 0 {
		c.draw.ReleaseBindGroup(s.mainGroup)
		s.mainGroup = 0
	}
	s.mainGen = 0
	s.releaseSlots(c)
}
