package text

import (
	"math"
	"testing"
	"time"
)

func bruteForceDiskDilate(src []byte, srcW, srcH, dstW int, radius float32, pad int) []byte {
	outH := srcH + 2*pad
	dst := make([]byte, outH*dstW)
	r := float64(radius)
	for sy := range srcH {
		for sx := range srcW {
			v := src[sy*srcW+sx]
			if v == 0 {
				continue
			}
			d0 := float64(255-v) / 255.0
			pen := 2*r*d0 + d0*d0
			for dy := -pad; dy <= pad; dy++ {
				for dx := -pad; dx <= pad; dx++ {
					dist := math.Sqrt(float64(dx*dx+dy*dy) + pen)
					a := r + 1 - dist
					if a <= 0 {
						continue
					}
					if a > 1 {
						a = 1
					}
					q := uint8(math.Round(a * 255))
					di := (sy+pad+dy)*dstW + (sx + pad + dx)
					if q > dst[di] {
						dst[di] = q
					}
				}
			}
		}
	}
	return dst
}

func TestDilateMaskEDTAccuracyAndBranches(t *testing.T) {
	// 1. Continuity between inline tap kernel (pad=2) and EDT (pad=3) on solid input.
	srcW, srcH := 16, 16
	solid := make([]byte, srcW*srcH)
	for y := 4; y < 12; y++ {
		for x := 4; x < 12; x++ {
			solid[y*srcW+x] = 255
		}
	}
	for _, tc := range []struct {
		name   string
		radius float32
		pad    int
	}{
		{name: "pad2_continuity", radius: 2.0, pad: 2},
		{name: "pad3_exact", radius: 2.5, pad: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outW, outH := srcW+2*tc.pad, srcH+2*tc.pad
			got := make([]byte, outW*outH)
			dilateMaskEDT(got, solid, srcW, srcH, outW, tc.radius, tc.pad)
			want := bruteForceDiskDilate(solid, srcW, srcH, outW, tc.radius, tc.pad)
			for i := range want {
				diff := int(got[i]) - int(want[i])
				if diff < 0 {
					diff = -diff
				}
				if diff > 1 {
					t.Fatalf("pixel %d: got %d want %d (diff %d)", i, got[i], want[i], diff)
				}
			}
			if tc.pad == 2 {
				taps := make([]byte, outW*outH)
				dilateMaskTaps(taps, solid, srcW, srcH, outW, tc.radius, tc.pad)
				for i := range taps {
					diff := int(got[i]) - int(taps[i])
					if diff < 0 {
						diff = -diff
					}
					if diff > 1 {
						t.Fatalf("pad2 EDT vs taps pixel %d: edt=%d taps=%d", i, got[i], taps[i])
					}
				}
			}
		})
	}

	// 2. 17-level antialiased diagonal edge with empty rows and columns sandwiched in.
	diagW, diagH := 20, 20
	diag := make([]byte, diagW*diagH)
	for i := range 10 {
		level := uint8(math.Round(float64((i%16)+1) * 255.0 / 16.0))
		diag[(2+i)*diagW+(2+i)] = level
	}
	// Rows 0..1, 12..19 and cols 0..1, 12..19 stay zero to exercise empty EDT paths.
	pad := 3
	outW, outH := diagW+2*pad, diagH+2*pad
	gotDiag := make([]byte, outW*outH)
	dilateMask(gotDiag, diag, diagW, diagH, outW, 2.5, pad)
	wantDiag := bruteForceDiskDilate(diag, diagW, diagH, outW, 2.5, pad)
	for i := range wantDiag {
		diff := int(gotDiag[i]) - int(wantDiag[i])
		if diff < 0 {
			diff = -diff
		}
		if diff > 1 {
			t.Fatalf("diag pixel %d: got %d want %d", i, gotDiag[i], wantDiag[i])
		}
	}

	// 3. Pure empty mask covers both Pass 1 and Pass 2 all-edtInf early exits.
	emptyOut := make([]byte, outW*outH)
	dilateMaskEDT(emptyOut, make([]byte, diagW*diagH), diagW, diagH, outW, 3.0, pad)
	for i, v := range emptyOut {
		if v != 0 {
			t.Fatalf("empty mask produced non-zero pixel %d = %d", i, v)
		}
	}

	// 4. Invalid dimensions return without panicking.
	dilateMaskEDT(nil, nil, 0, 0, 0, 3.0, 3)

	// 5. Large radius (emSize = 4096 -> pad = 86) stays O(outW*outH) and fast.
	bigPad := 86
	bigSrcW, bigSrcH := 340, 340
	bigSrc := make([]byte, bigSrcW*bigSrcH)
	for y := 100; y < 240; y++ {
		for x := 100; x < 240; x++ {
			bigSrc[y*bigSrcW+x] = 255
		}
	}
	bigOutW, bigOutH := bigSrcW+2*bigPad, bigSrcH+2*bigPad
	bigDst := make([]byte, bigOutW*bigOutH)
	start := time.Now()
	dilateMask(bigDst, bigSrc, bigSrcW, bigSrcH, bigOutW, float32(4096.0/48.0), bigPad)
	elapsed := time.Since(start)
	if bigDst[(bigOutH/2)*bigOutW+bigOutW/2] != 255 {
		t.Fatal("large radius EDT center is not solid 255")
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("large radius EDT took %v, want <= 200ms", elapsed)
	}
}
