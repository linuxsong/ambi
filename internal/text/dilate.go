package text

import "math"

const (
	inlineDilateMaxPad = 2 // side=5 => 25 taps on stack (emSize <= 96 px)
	edtInf             = 1e20
)

type dilateTap struct {
	dx, dy int
	weight uint32 // fixed-point 0..256
}

// dilateMask expands src (srcW x srcH) into dst ((srcW+2*pad) x (srcH+2*pad))
// using a circular disk kernel of radius (emSize/48), producing the
// morphological union of fill and rounded stroke without outline tables or
// altering shaping advances. Small radii use a stack-allocated exact kernel;
// larger radii use an O(outW*outH) Felzenszwalb-Huttenlocher 2D subpixel EDT.
func dilateMask(dst, src []byte, srcW, srcH, dstW int, radius float32, pad int) {
	if pad <= inlineDilateMaxPad {
		dilateMaskTaps(dst, src, srcW, srcH, dstW, radius, pad)
		return
	}
	dilateMaskEDT(dst, src, srcW, srcH, dstW, radius, pad)
}

func dilateMaskTaps(dst, src []byte, srcW, srcH, dstW int, radius float32, pad int) {
	var inlineTaps [25]dilateTap
	taps := inlineTaps[:0]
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

// edt1D computes the 1D lower envelope of parabolas q -> (x-q)^2 + f[q] using
// float64 arithmetic to avoid precision loss at large glyph dimensions. It
// returns false when every entry of f is >= edtInf.
func edt1D(f, d []float64, v []int, z []float64, n int) bool {
	k := -1
	for q := range n {
		fq := f[q]
		if fq >= edtInf {
			continue
		}
		var s float64
		for k >= 0 {
			vk := v[k]
			s = ((fq + float64(q*q)) - (f[vk] + float64(vk*vk))) / float64(2*(q-vk))
			if s > z[k] {
				break
			}
			k--
		}
		if k < 0 {
			k = 0
			z[0] = -edtInf
		} else {
			k++
			z[k] = s
		}
		v[k] = q
		z[k+1] = edtInf
	}
	if k < 0 {
		for q := range n {
			d[q] = edtInf
		}
		return false
	}
	j := 0
	for q := range n {
		for z[j+1] < float64(q) {
			j++
		}
		dx := float64(q - v[j])
		d[q] = dx*dx + f[v[j]]
	}
	return true
}

// dilateMaskEDT expands src into dst using a separable 2D subpixel Euclidean
// distance transform with source penalty f(q) = 2*R*d0 + d0^2 for d0 = (255-v)/255.
// At distance d = R, sqrt(R^2 + f(q)) = R + d0, preserving exact edge coverage.
func dilateMaskEDT(dst, src []byte, srcW, srcH, dstW int, radius float32, pad int) {
	outW := srcW + 2*pad
	outH := srcH + 2*pad
	if dstW < outW || outW <= 0 || outH <= 0 || srcW <= 0 || srcH <= 0 {
		return
	}
	r := float64(radius)
	maxDistSq := (r + 1) * (r + 1)
	maxDim := max(outW, outH)
	fBuf := make([]float64, maxDim)
	dBuf := make([]float64, maxDim)
	vBuf := make([]int, maxDim)
	zBuf := make([]float64, maxDim+1)
	grid := make([]float32, srcH*outW)

	// Pass 1: horizontal 1D EDT over active source rows only.
	for sy := range srcH {
		fillEDTInputRow(fBuf[:outW], src[sy*srcW:(sy+1)*srcW], pad, r)
		gridRow := grid[sy*outW : (sy+1)*outW]
		if !edt1D(fBuf[:outW], dBuf[:outW], vBuf, zBuf, outW) {
			for x := range outW {
				gridRow[x] = float32(edtInf)
			}
			continue
		}
		for x := range outW {
			gridRow[x] = float32(dBuf[x])
		}
	}

	// Pass 2: vertical 1D EDT and alpha reconstruction.
	for x := range outW {
		for y := range pad {
			fBuf[y] = edtInf
		}
		for sy := range srcH {
			fBuf[pad+sy] = float64(grid[sy*outW+x])
		}
		for y := pad + srcH; y < outH; y++ {
			fBuf[y] = edtInf
		}
		if !edt1D(fBuf[:outH], dBuf[:outH], vBuf, zBuf, outH) {
			continue
		}
		writeEDTColumn(dst, dstW, x, outH, dBuf[:outH], r, maxDistSq)
	}
}

func fillEDTInputRow(f []float64, srcRow []byte, pad int, r float64) {
	for i := range pad {
		f[i] = edtInf
	}
	for sx, v := range srcRow {
		if v == 0 {
			f[pad+sx] = edtInf
			continue
		}
		d0 := float64(255-v) / 255.0
		f[pad+sx] = 2*r*d0 + d0*d0
	}
	for i := pad + len(srcRow); i < len(f); i++ {
		f[i] = edtInf
	}
}

func writeEDTColumn(dst []byte, dstW, x, outH int, d []float64, r, maxDistSq float64) {
	for y := range outH {
		dist := d[y]
		if dist >= maxDistSq {
			continue
		}
		a := r + 1 - math.Sqrt(dist)
		if a >= 1 {
			dst[y*dstW+x] = 255
		} else if a > 0 {
			dst[y*dstW+x] = uint8(math.Round(a * 255))
		}
	}
}
