package text

import (
	"math"
	"runtime"
	"sync"
	"testing"
	"time"
)

// TestIconsStrokeAccuracy compares every built-in icon with the area SVG
// strokes: the points within half the stroke width of the snapped
// centerline, sampled 16×16 per pixel (ADR-093 §10.1). The reference
// centerline is built independently of rasterizeIcon with math.Sin and
// math.Cos, curves and arcs flattened to 0.001 px and circles exact. Matching
// empty (0/0) or full (255/255) pixels are skipped so interior regions do not
// dilute edge averages, while full-pixel flips (0 vs 255) are still counted.
func TestIconsStrokeAccuracy(t *testing.T) {
	const maxMean, maxWorst = 3.0, 40.0
	sizes := []float32{16, 24, 32, 48}
	if testing.Short() {
		sizes = sizes[:2]
	}
	type job struct {
		icon     Icon
		size     float32
		subX     uint8
		mirrored bool
	}
	type stats struct {
		sum, worst float64
		n          int
		worstAt    job
	}
	jobs := make(chan job)
	results := make([]stats, len(sizes))
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for j := range jobs {
				key := IconGlyphKey(j.icon, j.size, j.mirrored)
				key.SubX = j.subX
				got, _, _, ok := rasterizeIcon(key)
				if !ok {
					t.Errorf("icon %d size %v: not rasterized", j.icon, j.size)
					continue
				}
				ref := iconReference(icons[j.icon], j.size, j.subX, j.mirrored, got.Rect.Dx())
				var st stats
				for i, want := range ref {
					a := got.Pix[i]
					if (want == 0 && a == 0) || (want == 255 && a == 255) {
						continue
					}
					e := math.Abs(float64(a) - want)
					st.sum += e
					st.n++
					if e > st.worst {
						st.worst, st.worstAt = e, j
					}
				}
				mu.Lock()
				for k, size := range sizes {
					if size == j.size {
						r := &results[k]
						r.sum += st.sum
						r.n += st.n
						if st.worst > r.worst {
							r.worst, r.worstAt = st.worst, st.worstAt
						}
					}
				}
				mu.Unlock()
			}
		})
	}
	for _, size := range sizes {
		for ic := IconCheck; ic < iconCount; ic++ {
			for _, subX := range []uint8{0, 2} {
				for _, mirrored := range []bool{false, true} {
					jobs <- job{ic, size, subX, mirrored}
				}
			}
		}
	}
	close(jobs)
	wg.Wait()
	for k, size := range sizes {
		r := results[k]
		mean := r.sum / float64(max(1, r.n))
		t.Logf("%v px: %d edge pixels, mean %.2f/255, max %.1f/255 (icon %d, phase %d, mirrored %v)",
			size, r.n, mean, r.worst, r.worstAt.icon, r.worstAt.subX, r.worstAt.mirrored)
		if r.n == 0 || mean > maxMean || r.worst > maxWorst {
			t.Errorf("%v px: mean %.2f/255 (want <= %v), max %.1f/255 (want <= %v)", size, mean, maxMean, r.worst, maxWorst)
		}
	}
	t.Logf("%d sizes in %v", len(sizes), time.Since(start).Round(time.Millisecond))
}

// refPart is a part of a reference centerline in pixels: a segment from a
// to b, or the circle around a with radius r.
type refPart struct {
	ax, ay, bx, by float64
	r              float64
	circle         bool
}

// iconReference returns the coverage, 0 to 255, of the n×n mask of shape
// stroked as SVG strokes it, sampled 16×16 per pixel.
func iconReference(shape iconShape, size float32, subX uint8, mirrored bool, n int) []float64 {
	parts, hw := iconReferenceCenterline(shape, size, subX, mirrored)
	const grid = 16
	out := make([]float64, n*n)
	near := make([]refPart, 0, len(parts))
	reach := hw + 1
	for y := range n {
		for x := range n {
			px, py := float64(x)+0.5, float64(y)+0.5
			near = near[:0]
			d0 := math.Inf(1)
			for _, p := range parts {
				var lo, hi [2]float64
				if p.circle {
					lo = [2]float64{p.ax - p.r, p.ay - p.r}
					hi = [2]float64{p.ax + p.r, p.ay + p.r}
				} else {
					lo = [2]float64{min(p.ax, p.bx), min(p.ay, p.by)}
					hi = [2]float64{max(p.ax, p.bx), max(p.ay, p.by)}
				}
				if px < lo[0]-reach || px > hi[0]+reach || py < lo[1]-reach || py > hi[1]+reach {
					continue
				}
				near = append(near, p)
				d0 = min(d0, p.dist(px, py))
			}
			// Distance changes at most as fast as the sample moves.
			switch {
			case d0 > hw+0.7072:
				continue
			case d0 < hw-0.7072:
				out[y*n+x] = 255
				continue
			}
			in := 0
			for j := range grid {
				sy := float64(y) + (float64(j)+0.5)/grid
				for i := range grid {
					sx := float64(x) + (float64(i)+0.5)/grid
					for _, p := range near {
						if p.dist(sx, sy) <= hw {
							in++
							break
						}
					}
				}
			}
			out[y*n+x] = float64(in) * 255 / (grid * grid)
		}
	}
	return out
}

func (p refPart) dist(x, y float64) float64 {
	if p.circle {
		return math.Abs(math.Hypot(x-p.ax, y-p.ay) - p.r)
	}
	dx, dy := p.bx-p.ax, p.by-p.ay
	t := 0.0
	if l2 := dx*dx + dy*dy; l2 > 0 {
		t = min(1, max(0, ((x-p.ax)*dx+(y-p.ay)*dy)/l2))
	}
	return math.Hypot(x-(p.ax+t*dx), y-(p.ay+t*dy))
}

// iconReferenceCenterline returns the snapped centerline of shape in
// pixels and the stroke's half width. Points snap with iconSnap as in
// rasterizeIcon; curve control points move with their endpoints, and arcs
// blend their endpoints' offsets linearly along the sweep.
func iconReferenceCenterline(shape iconShape, size float32, subX uint8, mirrored bool) ([]refPart, float64) {
	const tol = 0.001
	hw32 := iconStroke(size) / 2
	sub32 := float32(subX%4) / 4
	s32 := size / 24
	s := float64(s32)
	mx := func(x float64) float64 {
		if mirrored {
			return 24 - x
		}
		return x
	}
	type p2 = refPt
	at := func(x, y float32) p2 {
		gx := float32(mx(float64(x)))
		return p2{float64(iconSnap(gx*s32, hw32) + sub32), float64(iconSnap(y*s32, hw32))}
	}
	raw := func(x, y float64) p2 { return p2{mx(x)*s + float64(sub32), y * s} }
	var parts []refPart
	var poly []p2
	var closed bool
	flush := func() {
		if closed && len(poly) > 0 {
			poly = append(poly, poly[0])
		}
		if len(poly) == 1 {
			poly = append(poly, poly[0])
		}
		for i := 1; i < len(poly); i++ {
			parts = append(parts, refPart{ax: poly[i-1].x, ay: poly[i-1].y, bx: poly[i].x, by: poly[i].y})
		}
		poly, closed = poly[:0], false
	}
	args := shape.args
	var cx, cy float32 // current point
	for i := 0; i < len(shape.ops); i++ {
		switch shape.ops[i] {
		case 'M':
			flush()
			cx, cy = args[0], args[1]
			poly = append(poly, at(cx, cy))
			args = args[2:]
		case 'L':
			cx, cy = args[0], args[1]
			poly = append(poly, at(cx, cy))
			args = args[2:]
		case 'A':
			ccx, ccy, r := float64(args[0]), float64(args[1]), float64(args[2])
			sweep := float64(args[3]) * math.Pi / 180
			if mirrored {
				sweep = -sweep
			}
			a0 := math.Atan2(float64(cy)-ccy, mx(float64(cx))-mx(ccx))
			rad := r * s
			if !(rad > 0) || sweep == 0 {
				poly = append(poly, at(args[4], args[5]))
				cx, cy = args[4], args[5]
				args = args[6:]
				continue
			}
			c := raw(ccx, ccy)
			on := func(a float64) p2 { return p2{c.x + rad*math.Cos(a), c.y + rad*math.Sin(a)} }
			p0, p1 := at(cx, cy), at(args[4], args[5])
			q0, q1 := on(a0), on(a0+sweep)
			n := int(math.Ceil(math.Abs(sweep) / (2 * math.Sqrt(2*tol/rad))))
			for k := 1; k < n; k++ {
				t := float64(k) / float64(n)
				q := on(a0 + sweep*t)
				poly = append(poly, p2{
					q.x + (1-t)*(p0.x-q0.x) + t*(p1.x-q1.x),
					q.y + (1-t)*(p0.y-q0.y) + t*(p1.y-q1.y),
				})
			}
			poly = append(poly, p1)
			cx, cy = args[4], args[5]
			args = args[6:]
		case 'Q', 'C':
			deg := 2
			if shape.ops[i] == 'C' {
				deg = 3
			}
			p0, p1 := at(cx, cy), at(args[2*deg-2], args[2*deg-1])
			r0, r1 := raw(float64(cx), float64(cy)), raw(float64(args[2*deg-2]), float64(args[2*deg-1]))
			d0 := p2{p0.x - r0.x, p0.y - r0.y}
			d1 := p2{p1.x - r1.x, p1.y - r1.y}
			ctrl := []p2{p0}
			for k := range deg - 1 {
				c := raw(float64(args[2*k]), float64(args[2*k+1]))
				switch {
				case deg == 2:
					c = p2{c.x + (d0.x+d1.x)/2, c.y + (d0.y+d1.y)/2}
				case k == 0:
					c = p2{c.x + d0.x, c.y + d0.y}
				default:
					c = p2{c.x + d1.x, c.y + d1.y}
				}
				ctrl = append(ctrl, c)
			}
			ctrl = append(ctrl, p1)
			// Flatten finely enough for any Lucide curve at 48 px.
			const steps = 2048
			for k := 1; k <= steps; k++ {
				poly = append(poly, bezier(ctrl, float64(k)/steps))
			}
			cx, cy = args[2*deg-2], args[2*deg-1]
			args = args[2*deg:]
		case 'Z':
			closed = true
		case 'O':
			flush()
			c := at(args[0], args[1])
			parts = append(parts, refPart{ax: c.x, ay: c.y, r: float64(args[2]) * s, circle: true})
			args = args[3:]
		}
	}
	flush()
	return parts, float64(hw32)
}

type refPt struct{ x, y float64 }

// bezier evaluates the Bézier curve with control points ctrl at t by de
// Casteljau's algorithm.
func bezier(ctrl []refPt, t float64) refPt {
	var buf [4]refPt
	q := buf[:copy(buf[:], ctrl)]
	for len(q) > 1 {
		for i := range len(q) - 1 {
			q[i] = refPt{q[i].x + t*(q[i+1].x-q[i].x), q[i].y + t*(q[i+1].y-q[i].y)}
		}
		q = q[:len(q)-1]
	}
	return q[0]
}
