package swrender

import (
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

const clipFullMargin = 0.55

var rgssOffsets = [4][2]float32{
	{-0.375, -0.125},
	{0.125, -0.375},
	{0.375, 0.125},
	{-0.125, 0.375},
}

type clipBox struct {
	x0, y0, x1, y1 float64
}

var (
	clipBoxAll  = clipBox{math.Inf(-1), math.Inf(-1), math.Inf(1), math.Inf(1)}
	clipBoxNone = clipBox{0, 0, -1, -1}
)

func (b clipBox) intersect(o clipBox) clipBox {
	return clipBox{max(b.x0, o.x0), max(b.y0, o.y0), min(b.x1, o.x1), min(b.y1, o.y1)}
}

func (b clipBox) empty() bool {
	return !(b.x0 <= b.x1 && b.y0 <= b.y1)
}

func (b clipBox) inside(o clipBox) bool {
	return b.x0 >= o.x0 && b.y0 >= o.y0 && b.x1 <= o.x1 && b.y1 <= o.y1
}

type compiledClipMask struct {
	rect       [4]float32
	radii      [4]float32
	insets     [4]float32
	parent     int32
	hasRadii   bool
	hasInsets  bool
	emptyInner bool
	outer      clipBox
	inner      clipBox
	hband      clipBox
	vband      clipBox
	center     [4][2]float64
	radius     [4]float64
	arcs       uint8
}

func ulp32(v float64) float64 {
	f := float32(math.Abs(v))
	return float64(math.Nextafter32(f, float32(math.Inf(1))) - f)
}

func newCompiledClipMask(m scene.ClipMask, dx, dy float32, parent int32) compiledClipMask {
	var radii [4]float32
	if rectAllFinite(m.Rect) {
		radii = scene.NormalizeRadii(m.Rect, m.Radii)
	}
	ins := sanitizeNonNegFinite4(m.Insets)
	cm := compiledClipMask{
		rect:      [4]float32{m.Rect.X + dx, m.Rect.Y + dy, m.Rect.W, m.Rect.H},
		radii:     radii,
		insets:    ins,
		parent:    parent,
		hasRadii:  radii[0] > 0 || radii[1] > 0 || radii[2] > 0 || radii[3] > 0,
		hasInsets: ins[0] > 0 || ins[1] > 0 || ins[2] > 0 || ins[3] > 0,
		outer:     clipBoxAll,
		inner:     clipBoxNone,
		hband:     clipBoxNone,
		vband:     clipBoxNone,
	}
	if !cm.hasRadii {
		cm.hband, cm.vband = clipBoxAll, clipBoxAll
		return cm
	}
	x0, y0 := float64(cm.rect[0]), float64(cm.rect[1])
	w, h := float64(cm.rect[2]), float64(cm.rect[3])
	x1, y1 := x0+w, y0+h
	big := max(math.Abs(x0), math.Abs(y0), math.Abs(x1), math.Abs(y1), w, h, 1<<14)
	if !(big < 1<<60) {
		return cm
	}
	mg := clipFullMargin + 1.0/64 + 8*ulp32(big)
	rr := clampRadii64(w, h, radii)
	if cm.hasInsets {
		if !(cm.rect[2]-ins[1] > ins[3] && cm.rect[3]-ins[2] > ins[0]) {
			cm.emptyInner = true
			cm.outer = clipBoxNone
			return cm
		}
		initInsetClipBoxes(&cm, x0, y0, x1, y1, mg, rr, ins)
		return cm
	}
	initRoundedClipBoxes(&cm, x0, y0, x1, y1, mg, rr)
	return cm
}

func initInsetClipBoxes(cm *compiledClipMask, x0, y0, x1, y1, mg float64, rr [4]float64, ins [4]float32) {
	top, right, bottom, left := float64(ins[0]), float64(ins[1]), float64(ins[2]), float64(ins[3])
	sx, sy, ex, ey := x0+left, y0+top, x1-right, y1-bottom
	cm.outer = clipBox{sx - mg, sy - mg, ex + mg, ey + mg}
	cm.inner = clipBox{sx + mg, sy + mg, ex - mg, ey - mg}
	topR := max(rr[0]-top, rr[1]-top, 0)
	botR := max(rr[3]-bottom, rr[2]-bottom, 0)
	leftR := max(rr[0]-left, rr[3]-left, 0)
	rightR := max(rr[1]-right, rr[2]-right, 0)
	cm.hband = clipBox{sx + mg, sy + topR + mg, ex - mg, ey - botR - mg}
	cm.vband = clipBox{sx + leftR + mg, sy + mg, ex - rightR - mg, ey - mg}
}

func initRoundedClipBoxes(cm *compiledClipMask, x0, y0, x1, y1, mg float64, rr [4]float64) {
	cm.outer = clipBox{x0 - mg, y0 - mg, x1 + mg, y1 + mg}
	cm.inner = clipBox{x0 + mg, y0 + mg, x1 - mg, y1 - mg}
	cm.hband = clipBox{x0 + mg, y0 + max(rr[0], rr[1], mg), x1 - mg, y1 - max(rr[3], rr[2], mg)}
	cm.vband = clipBox{x0 + max(rr[0], rr[3], mg), y0 + mg, x1 - max(rr[1], rr[2], mg), y1 - mg}
	cm.center = [4][2]float64{
		{x0 + rr[0], y0 + rr[0]},
		{x1 - rr[1], y0 + rr[1]},
		{x1 - rr[2], y1 - rr[2]},
		{x0 + rr[3], y1 - rr[3]},
	}
	for i, v := range rr {
		if v > 0 {
			cm.arcs |= 1 << i
			cm.radius[i] = v - mg
		}
	}
}

func (m *compiledClipMask) coversFull(b clipBox) bool {
	if b.inside(m.hband) || b.inside(m.vband) {
		return true
	}
	if m.arcs == 0 || !b.inside(m.inner) {
		return false
	}
	for i := range 4 {
		if m.arcs&(1<<i) == 0 {
			continue
		}
		if !cornerInsideArc(b, i, m.center[i], m.radius[i]) {
			return false
		}
	}
	return true
}

func cornerInsideArc(b clipBox, corner int, c [2]float64, radius float64) bool {
	vx, vy := b.x0, b.y0
	if corner == 1 || corner == 2 {
		vx = b.x1
	}
	if corner >= 2 {
		vy = b.y1
	}
	inX := (corner == 0 || corner == 3) && vx <= c[0] || (corner == 1 || corner == 2) && vx >= c[0]
	inY := corner <= 1 && vy <= c[1] || corner >= 2 && vy >= c[1]
	if !inX || !inY {
		return true
	}
	return radius > 0 && math.Hypot(c[0]-vx, c[1]-vy) <= radius
}

func clampRadii64(w, h float64, radii [4]float32) [4]float64 {
	lim := max(min(w, h), 0)
	var r [4]float64
	for i, v := range radii {
		r[i] = min(max(float64(v), 0), lim)
	}
	return r
}

func sdRoundRect4(px, py, sx, sy float64, radii [4]float32) float64 {
	r := clampRadii64(sx, sy, radii)
	ax, ay := max(-px, px-sx), max(-py, py-sy)
	d := math.Hypot(max(ax, 0), max(ay, 0)) + min(max(ax, ay), 0)
	d = cornerCircleMax(d, r[0]-px, r[0]-py, r[0])
	d = cornerCircleMax(d, px-(sx-r[1]), r[1]-py, r[1])
	d = cornerCircleMax(d, px-(sx-r[2]), py-(sy-r[2]), r[2])
	d = cornerCircleMax(d, r[3]-px, py-(sy-r[3]), r[3])
	return d
}

func cornerCircleMax(dist, qx, qy, r float64) float64 {
	if r > 0 && qx > 0 && qy > 0 {
		return max(dist, math.Hypot(qx, qy)-r)
	}
	return dist
}

func ellipseCornerDist(tx, ty, ex, ey, dist float64) float64 {
	if ex <= 1e-5 || ey <= 1e-5 || tx <= 0 || ty <= 0 {
		return dist
	}
	qx, qy := tx/ex, ty/ey
	d := math.Hypot(qx, qy)
	grad := math.Hypot(qx/ex, qy/ey)
	if grad > 0 {
		return max(dist, (d-1)*d/grad)
	}
	return dist
}

func innerSDFLocal(px, py, sx, sy float64, radii, edges [4]float32) float64 {
	top, right, bottom, left := float64(edges[0]), float64(edges[1]), float64(edges[2]), float64(edges[3])
	ex, ey := sx-right, sy-bottom
	if ex <= left || ey <= top {
		return 1e9
	}
	r := clampRadii64(sx, sy, radii)
	dist := max(max(left-px, px-ex), max(top-py, py-ey))
	tlx, tly := r[0]-left, r[0]-top
	dist = ellipseCornerDist(left-px+tlx, top-py+tly, tlx, tly, dist)
	trx, try := r[1]-right, r[1]-top
	dist = ellipseCornerDist(px-ex+trx, top-py+try, trx, try, dist)
	brx, bry := r[2]-right, r[2]-bottom
	dist = ellipseCornerDist(px-ex+brx, py-ey+bry, brx, bry, dist)
	blx, bly := r[3]-left, r[3]-bottom
	dist = ellipseCornerDist(left-px+blx, py-ey+bly, blx, bly, dist)
	return dist
}

// evalClipMask4 evaluates one clip mask at the 4 RGSS taps around pixel center
// (px, py). Zero-radius masks short-circuit to full coverage before checking
// insets, matching GPU clip_mask_sample.
func evalClipMask4(m *compiledClipMask, px, py float32) [4]float32 {
	if !m.hasRadii {
		return [4]float32{1, 1, 1, 1}
	}
	ptx := float64(px) - float64(m.rect[0])
	pty := float64(py) - float64(m.rect[1])
	sx, sy := float64(m.rect[2]), float64(m.rect[3])
	if m.hasInsets {
		return evalInsetClipMask4(m, ptx, pty, sx, sy)
	}
	d := sdRoundRect4(ptx, pty, sx, sy, m.radii)
	if d <= -clipFullMargin {
		return [4]float32{1, 1, 1, 1}
	}
	if d >= clipFullMargin {
		return [4]float32{0, 0, 0, 0}
	}
	var out [4]float32
	for k, o := range rgssOffsets {
		sd := sdRoundRect4(ptx+float64(o[0]), pty+float64(o[1]), sx, sy, m.radii)
		out[k] = clamp01(float32(0.5 - 4.0*sd))
	}
	return out
}

func evalInsetClipMask4(m *compiledClipMask, ptx, pty, sx, sy float64) [4]float32 {
	if m.emptyInner {
		return [4]float32{0, 0, 0, 0}
	}
	top, right, bottom, left := float64(m.insets[0]), float64(m.insets[1]), float64(m.insets[2]), float64(m.insets[3])
	straight := max(max(left-ptx, ptx-(sx-right)), max(top-pty, pty-(sy-bottom)))
	if straight >= clipFullMargin {
		return [4]float32{0, 0, 0, 0}
	}
	var out [4]float32
	for k, o := range rgssOffsets {
		sd := innerSDFLocal(ptx+float64(o[0]), pty+float64(o[1]), sx, sy, m.radii, m.insets)
		out[k] = clamp01(float32(0.5 - 4.0*sd))
	}
	return out
}

// evalClipChain intersects all masks in the chain ending at head per RGSS tap
// before averaging the four taps, matching GPU clip_mask_chain.
func evalClipChain(masks []compiledClipMask, head int32, px, py float32) float32 {
	if head < 0 {
		return 1
	}
	acc := [4]float32{1, 1, 1, 1}
	idx := head
	for step := 0; step < scene.MaxClipMaskDepth && idx >= 0; step++ {
		m := &masks[idx]
		cov := evalClipMask4(m, px, py)
		acc[0] = min(acc[0], cov[0])
		acc[1] = min(acc[1], cov[1])
		acc[2] = min(acc[2], cov[2])
		acc[3] = min(acc[3], cov[3])
		if acc[0] <= 0 && acc[1] <= 0 && acc[2] <= 0 && acc[3] <= 0 {
			return 0
		}
		idx = m.parent
	}
	return (acc[0] + acc[1] + acc[2] + acc[3]) * 0.25
}

func reduceClipForBox(masks []compiledClipMask, head int32, box clipBox) (int32, bool) {
	if head < 0 {
		return -1, true
	}
	const slack = 1.0 / 64
	b := clipBox{box.x0 - slack, box.y0 - slack, box.x1 + slack, box.y1 + slack}
	idx := head
	for step := 0; step < scene.MaxClipMaskDepth && idx >= 0; step++ {
		m := &masks[idx]
		if b.intersect(m.outer).empty() {
			return -1, false
		}
		idx = m.parent
	}
	// Trim outer prefix masks that fully cover b (fast check from head inward).
	allFull := true
	idx = head
	for step := 0; step < scene.MaxClipMaskDepth && idx >= 0; step++ {
		m := &masks[idx]
		if !m.coversFull(b) {
			allFull = false
			break
		}
		idx = m.parent
	}
	if allFull {
		return -1, true
	}
	return head, true
}
