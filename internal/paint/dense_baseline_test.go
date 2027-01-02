package paint

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"image"
	"math"
	"math/rand/v2"
	"testing"
)

func baselineHashFeedAlpha(h hash.Hash, tag string, idx int, at image.Point, m *image.Alpha) int {
	var hdr [20]byte
	h.Write([]byte(tag))
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(idx))
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(int32(at.X)))
	binary.LittleEndian.PutUint32(hdr[8:12], uint32(int32(at.Y)))
	w, ht := m.Rect.Dx(), m.Rect.Dy()
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(int32(w)))
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(int32(ht)))
	h.Write(hdr[:])
	for y := range ht {
		off := y * m.Stride
		h.Write(m.Pix[off : off+w])
	}
	return w * ht
}

func baselineHashQuantizeCoord(v float64) uint64 {
	// Quantize to 1e-8 px so cross-architecture FMA rounding differences
	// (~1 ULP in stroke flattening between arm64 FMADD and amd64/wasm) do not
	// perturb the input digest while preserving 1e-6 px near-coincident offsets
	// and catching any real geometry or corpus parameter change.
	return uint64(int64(math.Round(v * 1e8)))
}

func baselineHashFeedShape(h hash.Hash, tag string, r image.Rectangle, clips [][]Pt, s *Shape) {
	h.Write([]byte(tag))
	var b [24]byte
	binary.LittleEndian.PutUint32(b[0:4], uint32(int32(r.Min.X)))
	binary.LittleEndian.PutUint32(b[4:8], uint32(int32(r.Min.Y)))
	binary.LittleEndian.PutUint32(b[8:12], uint32(int32(r.Max.X)))
	binary.LittleEndian.PutUint32(b[12:16], uint32(int32(r.Max.Y)))
	binary.LittleEndian.PutUint32(b[16:20], uint32(len(s.Pts)))
	binary.LittleEndian.PutUint32(b[20:24], uint32(len(clips)))
	h.Write(b[:])
	var eb [8]byte
	binary.LittleEndian.PutUint32(eb[0:4], uint32(len(s.Ends)))
	binary.LittleEndian.PutUint32(eb[4:8], uint32(s.FillRule))
	h.Write(eb[:])
	for _, end := range s.Ends {
		var eb4 [4]byte
		binary.LittleEndian.PutUint32(eb4[:], uint32(end))
		h.Write(eb4[:])
	}
	for _, pt := range s.Pts {
		var pb [16]byte
		binary.LittleEndian.PutUint64(pb[0:8], baselineHashQuantizeCoord(pt.X))
		binary.LittleEndian.PutUint64(pb[8:16], baselineHashQuantizeCoord(pt.Y))
		h.Write(pb[:])
	}
	for _, poly := range clips {
		var pb [4]byte
		binary.LittleEndian.PutUint32(pb[:], uint32(len(poly)))
		h.Write(pb[:])
		for _, pt := range poly {
			var xy [16]byte
			binary.LittleEndian.PutUint64(xy[0:8], baselineHashQuantizeCoord(pt.X))
			binary.LittleEndian.PutUint64(xy[8:16], baselineHashQuantizeCoord(pt.Y))
			h.Write(xy[:])
		}
	}
}

func baselineDenseRowShape(cubic bool) *Shape {
	p := new(Path)
	var u, v float32
	for i := range 2016 {
		x, y := 8+654*float32(i)/2015, float32(300)
		if i%5 == 0 {
			y -= float32((43*i+7*(i/11))%13) / 2
		}
		if i%173 == 0 {
			y = 300 - 2*float32(100+i%29)
		}
		if i == 0 {
			p.MoveTo(x, y)
		} else if cubic {
			d := (x - u) / 3
			p.CubicTo(u+d, v, x-d, y, x, y)
		} else {
			p.LineTo(x, y)
		}
		u, v = x, y
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 4, Join: JoinRound, Cap: CapRound},
	}
	s, ok := op.Shape()
	if !ok {
		panic("baselineDenseRowShape failed")
	}
	return s
}

func baselineHex(h hash.Hash) string {
	return hex.EncodeToString(h.Sum(nil))
}

func TestPeriodicAndThinLayerExactReference(t *testing.T) {
	// Independent analytic reference + v0.1.0-alpha.3 (1c15c5f) frozen byte digests.
	const (
		wantThinBars17SHA256     = "ed9bb8b996093ec001bc952512d0ceb1577a11b348e9d6abcfa3f18e7ec297eb"
		wantPeriodic17SHA256     = "bc41adbecbaec6bb61273fe53e906a6830d84355ab5737ae48dd92fa6c5e0fd9"
		wantPeriodic64SHA256     = "0dd3b854ab83b736447c55d7926865636d10d3ac10450a53f7cbf0a2030152e5"
		wantPeriodic64XSHA256    = "9da1b1269a7183db126a57c9e7222291041e360df8b98ecb15957759225d1ea7"
		wantPeriodicZeroSHA256   = "f5a5fd42d16a20302798ef6ed309979b43003d2320d9f0e8ea9831a92759fb4b"
		wantPer17Slanted64SHA256 = "5b7806672bf5ded12172f0a5955730e78a615fb65a1ea1bbba31483a521d107f"
		wantThinCenters0SHA256   = "f5a5fd42d16a20302798ef6ed309979b43003d2320d9f0e8ea9831a92759fb4b"
	)

	r := image.Rect(0, 0, 64, 1)

	// 1. 17 horizontal thin bars (0.004px tall each -> total height 0.068, center pixel exact 17).
	sThinBars := &Shape{}
	for k := range 17 {
		yc := (float64(k) + 0.5) / 17.0
		sThinBars.add(Pt{4, yc - 0.002}, Pt{58, yc - 0.002}, Pt{58, yc + 0.002}, Pt{4, yc + 0.002})
	}
	covThin := Coverage(sThinBars, r)
	refThin := exactNonzeroYSlab(sThinBars, r)
	if got := covThin.AlphaAt(30, 0).A; got != 17 {
		t.Fatalf("17 thin bars center pixel (30,0) = %d, want exact 17 (analytic=%.6f)", got, refThin(30, 0))
	}
	for x := range 64 {
		want := uint8(math.Round(refThin(x, 0)))
		if got := covThin.AlphaAt(x, 0).A; got != want {
			t.Fatalf("17 thin bars (%d,0) = %d, want exact %d (analytic=%.6f)", x, got, want, refThin(x, 0))
		}
	}
	hThin := sha256.Sum256(covThin.Pix)
	if gotHex := hex.EncodeToString(hThin[:]); gotHex != wantThinBars17SHA256 {
		t.Errorf("thin_bars_17 SHA-256 = %s, want %s", gotHex, wantThinBars17SHA256)
	}

	// 2. Periodic 1/17 strips (51 strips + diagonal crossing).
	sPer17 := &Shape{}
	for i := range 51 {
		x := 2.0 + float64(i)*1.1
		y0 := float64(i%17) / 17.0
		y1 := y0 + 0.015
		sPer17.add(Pt{x, y0}, Pt{x + 0.4, y0}, Pt{x + 0.4, y1}, Pt{x, y1})
	}
	sPer17.add(Pt{10, 0}, Pt{40, 1}, Pt{40, 0}, Pt{10, 1})
	covPer17 := Coverage(sPer17, r)
	refPer17 := exactNonzeroYSlab(sPer17, r)
	for x := range 64 {
		if d := math.Abs(float64(covPer17.AlphaAt(x, 0).A) - refPer17(x, 0)); d > 1.5 {
			t.Fatalf("periodic_17 (%d,0) = %d, analytic=%.4f (diff=%.4f > 1.5)", x, covPer17.AlphaAt(x, 0).A, refPer17(x, 0), d)
		}
	}
	hPer17 := sha256.Sum256(covPer17.Pix)
	if gotHex := hex.EncodeToString(hPer17[:]); gotHex != wantPeriodic17SHA256 {
		t.Errorf("periodic_17 SHA-256 = %s, want %s", gotHex, wantPeriodic17SHA256)
	}

	// 3. Periodic 64 thin bars (yc = (k+0.5)/64, h=0.004 -> exact 64*0.004*255 = 65.28 -> 65),
	// crossing winBand threshold with 128 edges and 128 sub-slabs.
	sPer64 := &Shape{}
	for k := range 64 {
		yc := (float64(k) + 0.5) / 64.0
		sPer64.add(Pt{2, yc - 0.002}, Pt{62, yc - 0.002}, Pt{62, yc + 0.002}, Pt{2, yc + 0.002})
	}
	covPer64 := Coverage(sPer64, r)
	refPer64 := exactNonzeroYSlab(sPer64, r)
	if got := covPer64.AlphaAt(30, 0).A; got != 65 {
		t.Fatalf("periodic_64 center pixel (30,0) = %d, want exact 65 (analytic=%.6f)", got, refPer64(30, 0))
	}
	for x := range 64 {
		want := uint8(math.Round(refPer64(x, 0)))
		if got := covPer64.AlphaAt(x, 0).A; got != want {
			t.Fatalf("periodic_64 (%d,0) = %d, want exact %d (analytic=%.6f)", x, got, want, refPer64(x, 0))
		}
	}
	hPer64 := sha256.Sum256(covPer64.Pix)
	if gotHex := hex.EncodeToString(hPer64[:]); gotHex != wantPeriodic64SHA256 {
		t.Errorf("periodic_64 SHA-256 = %s, want %s", gotHex, wantPeriodic64SHA256)
	}

	// 3b. Periodic 64 strips + staggered diagonal bowtie overlap.
	sPer64X := &Shape{}
	for k := range 64 {
		x := 1.0 + float64(k)*0.95
		y0 := float64(k) / 64.0
		y1 := y0 + 0.012
		sPer64X.add(Pt{x, y0}, Pt{x + 0.5, y0}, Pt{x + 0.5, y1}, Pt{x, y1})
	}
	sPer64X.add(Pt{4, 0}, Pt{60, 1}, Pt{60, 0}, Pt{4, 1})
	covPer64X := Coverage(sPer64X, r)
	refPer64X := exactNonzeroYSlab(sPer64X, r)
	for x := range 64 {
		if d := math.Abs(float64(covPer64X.AlphaAt(x, 0).A) - refPer64X(x, 0)); d > 1.5 {
			t.Fatalf("periodic_64_cross (%d,0) = %d, analytic=%.4f", x, covPer64X.AlphaAt(x, 0).A, refPer64X(x, 0))
		}
	}
	hPer64X := sha256.Sum256(covPer64X.Pix)
	if gotHex := hex.EncodeToString(hPer64X[:]); gotHex != wantPeriodic64XSHA256 {
		t.Errorf("periodic_64_cross SHA-256 = %s, want %s", gotHex, wantPeriodic64XSHA256)
	}

	// 4. Net-zero cancellation periodic counterexample (64 forward + matching reversed strips):
	// analytic and rasterized alpha must be identically 0 across all pixels with zero leaks.
	sZero := &Shape{}
	for k := range 64 {
		yc := (float64(k) + 0.5) / 64.0
		sZero.add(Pt{2, yc - 0.003}, Pt{62, yc - 0.003}, Pt{62, yc + 0.003}, Pt{2, yc + 0.003})
		sZero.add(Pt{2, yc - 0.003}, Pt{2, yc + 0.003}, Pt{62, yc + 0.003}, Pt{62, yc - 0.003})
	}
	covZero := Coverage(sZero, r)
	refZero := exactNonzeroYSlab(sZero, r)
	for x := range 64 {
		if refZero(x, 0) != 0 {
			t.Fatalf("periodic_zero analytic (%d,0) = %g, want 0", x, refZero(x, 0))
		}
		if got := covZero.AlphaAt(x, 0).A; got != 0 {
			t.Fatalf("periodic_zero pixel (%d,0) = %d, want 0", x, got)
		}
	}
	hZero := sha256.Sum256(covZero.Pix)
	if gotHex := hex.EncodeToString(hZero[:]); gotHex != wantPeriodicZeroSHA256 {
		t.Errorf("periodic_zero SHA-256 = %s, want %s", gotHex, wantPeriodicZeroSHA256)
	}

	// 5. 51 slanted 1/17-periodic parallel strips (each 3k+1 band centered exactly on (k+0.5)/17)
	// plus independent diagonal bowtie crossings outside x=30: exact coverage at (30,0) is 64
	// (while fixed 17-subline sampling hits all 17 centers and spuriously produces 255).
	sSlant := &Shape{}
	hSlant := 0.251 / 51.0
	for i := range 51 {
		yc := (float64(i) + 0.5) / 51.0
		// Slight +0.001 total tilt across [2,62] preserves centeredness on all 17 sample lines inside [30,31].
		yL := yc - 0.0005 - 0.5*hSlant
		yR := yc + 0.0005 - 0.5*hSlant
		sSlant.add(Pt{2, yL}, Pt{62, yR}, Pt{62, yR + hSlant}, Pt{2, yL + hSlant})
	}
	// Independent crossings at left [4,18] and right [44,58], leaving (30,0) strictly isolated.
	sSlant.add(Pt{4, 0}, Pt{18, 1}, Pt{18, 0}, Pt{4, 1})
	sSlant.add(Pt{44, 0}, Pt{58, 1}, Pt{58, 0}, Pt{44, 1})
	covSlant := Coverage(sSlant, r)
	refSlant := exactNonzeroYSlab(sSlant, r)
	if got := covSlant.AlphaAt(30, 0).A; got != 64 {
		t.Fatalf("periodic_17_slanted_64 pixel (30,0) = %d, want exact 64 (analytic=%.6f)", got, refSlant(30, 0))
	}
	for x := range 64 {
		tol := 1.5
		if x >= 22 && x <= 40 {
			tol = 0.51
		}
		if d := math.Abs(float64(covSlant.AlphaAt(x, 0).A) - refSlant(x, 0)); d > tol {
			t.Fatalf("periodic_17_slanted_64 (%d,0) = %d, analytic=%.4f (diff=%.4f > %.2f)",
				x, covSlant.AlphaAt(x, 0).A, refSlant(x, 0), d, tol)
		}
	}
	hSlantSum := sha256.Sum256(covSlant.Pix)
	if gotHex := hex.EncodeToString(hSlantSum[:]); gotHex != wantPer17Slanted64SHA256 {
		t.Errorf("periodic_17_slanted_64 SHA-256 = %s, want %s", gotHex, wantPer17Slanted64SHA256)
	}

	// 6. 17 positive ultra-thin bars (height 1e-4 centered strictly on y=(k+0.5)/17):
	// total area = 17*1e-4 = 0.0017 -> exact analytic Alpha8 = 0 (without winding cancellation),
	// whereas fixed 17-subline sampling hits all 17 sample lines and outputs 255.
	sThinZero := &Shape{}
	for k := range 17 {
		yc := (float64(k) + 0.5) / 17.0
		sThinZero.add(Pt{4, yc - 5e-5}, Pt{58, yc - 5e-5}, Pt{58, yc + 5e-5}, Pt{4, yc + 5e-5})
	}
	covThinZero := Coverage(sThinZero, r)
	refThinZero := exactNonzeroYSlab(sThinZero, r)
	for x := range 64 {
		if want := uint8(math.Round(refThinZero(x, 0))); want != 0 || covThinZero.AlphaAt(x, 0).A != 0 {
			t.Fatalf("thin_centers_17_zero (%d,0) = %d, analytic=%.6f, want 0",
				x, covThinZero.AlphaAt(x, 0).A, refThinZero(x, 0))
		}
	}
	hThinZero := sha256.Sum256(covThinZero.Pix)
	if gotHex := hex.EncodeToString(hThinZero[:]); gotHex != wantThinCenters0SHA256 {
		t.Errorf("thin_centers_17_zero SHA-256 = %s, want %s", gotHex, wantThinCenters0SHA256)
	}
}

func TestDenseRowAndTwoLayerBaselineSHA256(t *testing.T) {
	const (
		wantPolyCovSHA256       = "128453c85335638c280c26b2925cea00af7bae0a38fd261903f04860d690d416"
		wantPolyTilesSHA256     = "7d106f77aa41620dc43f8c1714d5424105d7105f16a23d61e8d9628d9d759b43"
		wantCubicCovSHA256      = "ce65393aff637e6a9db0f855f3e82a7fc9e7aae2a87b2c2dd83004933509d273"
		wantCubicTilesSHA256    = "179958e3cc225f695c45cf96d94281724916e6b7b453a3b2eac46e483026dece"
		wantTransSHA256         = "0e963728928a7380ec36f541294c7898443182e7c12b24216eb729ca9abc403c"
		wantTransExtendedSHA256 = "a3d00f0eff5355ef95301f8c52e2b475efa42e8175f5984585956815a72395be"
	)

	r := image.Rect(0, 0, 672, 320)
	top := image.Rect(0, 0, 672, 256)
	bottom := image.Rect(0, 256, 672, 320)

	runDense := func(cubic bool, wantCov, wantTiles string) {
		s := baselineDenseRowShape(cubic)
		whole := Coverage(s, r)
		hCov := sha256.Sum256(whole.Pix)
		if got := hex.EncodeToString(hCov[:]); got != wantCov {
			t.Errorf("dense_row cubic=%v Coverage SHA-256 = %s, want %s", cubic, got, wantCov)
		}

		tl := NewTiles(s, r)
		hTiles := sha256.New()
		tiled := image.NewAlpha(r)
		nTop := tl.Draw(top, func(idx int, at image.Point, m *image.Alpha) {
			baselineHashFeedAlpha(hTiles, "top", idx, at, m)
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		nBot := tl.Draw(bottom, func(idx int, at image.Point, m *image.Alpha) {
			baselineHashFeedAlpha(hTiles, "bot", idx, at, m)
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		if nTop+nBot == 0 || !bytes.Equal(whole.Pix, tiled.Pix) {
			t.Fatalf("dense_row cubic=%v tiles (%d+%d) differ from Coverage", cubic, nTop, nBot)
		}
		tl.Discard()
		if got := baselineHex(hTiles); got != wantTiles {
			t.Errorf("dense_row cubic=%v NewTiles SHA-256 = %s, want %s", cubic, got, wantTiles)
		}
	}

	runDense(false, wantPolyCovSHA256, wantPolyTilesSHA256)
	runDense(true, wantCubicCovSHA256, wantCubicTilesSHA256)

	// Two-layer integer translation equivalence and baseline SHA-256.
	p := new(Path)
	for i := range 120 {
		x := float32(10 + i*2)
		y := float32(30 + 18*math.Sin(float64(i)*0.6))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	opA := Operation{
		Path:      p,
		Transform: Transform{Scale: 1, DX: 11, DY: 7},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 3.5, Join: JoinRound, Cap: CapRound},
		Paint:     black,
	}
	opB := opA
	opB.Transform.DX += 256
	opB.Transform.DY -= 128

	sA, okA := opA.Shape()
	sB, okB := opB.Shape()
	if !okA || !okB {
		t.Fatal("translation shape failed")
	}
	rA := image.Rect(0, 0, 320, 128)
	rB := rA.Add(image.Pt(256, -128))
	covA := Coverage(sA, rA)
	covB := Coverage(sB, rB)
	if !bytes.Equal(covA.Pix, covB.Pix) {
		t.Fatal("translated Coverage mismatch")
	}
	hTrans := sha256.New()
	hTrans.Write(covA.Pix)
	hTrans.Write(covB.Pix)
	tlA := NewTiles(sA, rA)
	tlA.Draw(rA, func(idx int, at image.Point, m *image.Alpha) {
		baselineHashFeedAlpha(hTrans, "tr", idx, at, m)
	})
	tlA.Discard()
	if got := baselineHex(hTrans); got != wantTransSHA256 {
		t.Errorf("two_layer_translation SHA-256 = %s, want %s", got, wantTransSHA256)
	}

	// Verify B-side Tiles.Draw cold render and baseline 1px rounding counterexample H = 0.5 - 2^-31 - 2^-54.
	hTransExt := sha256.New()
	tlB := NewTiles(sB, rB)
	tiledB := image.NewAlpha(rB)
	tlB.Draw(rB, func(idx int, at image.Point, m *image.Alpha) {
		baselineHashFeedAlpha(hTransExt, "trB", idx, at, m)
		for y := range m.Rect.Dy() {
			copy(tiledB.Pix[(at.Y-rB.Min.Y+y)*tiledB.Stride+(at.X-rB.Min.X):], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
		}
	})
	tlB.Discard()
	if !bytes.Equal(covB.Pix, tiledB.Pix) {
		t.Fatal("translated tiled B mismatch vs Coverage")
	}
	hEdge := 0.5 - math.Exp2(-31) - math.Exp2(-54)
	mkH := func(dy float64) *Shape {
		sh := &Shape{}
		sh.add(Pt{2, dy}, Pt{62, dy}, Pt{62, dy + hEdge}, Pt{2, dy + hEdge})
		for k := range 16 {
			y0 := dy + 0.02*float64(k+1)
			y1 := y0 + 0.01
			sh.add(Pt{64.2 + float64(k)*0.02, y0}, Pt{64.2 + float64(k)*0.02 + 0.01, y0},
				Pt{64.2 + float64(k)*0.02 + 0.01, y1}, Pt{64.2 + float64(k)*0.02, y1})
		}
		return sh
	}
	rH0, rH1 := image.Rect(0, 0, 64, 1), image.Rect(0, 1, 64, 2)
	covH0, covH1 := Coverage(mkH(0), rH0), Coverage(mkH(1), rH1)
	if covH0.AlphaAt(30, 0).A != 127 || covH1.AlphaAt(30, 0).A != 128 {
		t.Fatalf("1px boundary H counterexample unexpected alpha: H0=%d H1=%d", covH0.AlphaAt(30, 0).A, covH1.AlphaAt(30, 0).A)
	}
	hTransExt.Write(covH0.Pix)
	hTransExt.Write(covH1.Pix)
	if got := baselineHex(hTransExt); got != wantTransExtendedSHA256 {
		t.Errorf("two_layer_translation_extended SHA-256 = %s, want %s", got, wantTransExtendedSHA256)
	}

	// In-viewport H counterexample (>= 32 edges, >= 8 slabs inside [0, 64]) keeping
	// auxiliary breakpoints strictly below dy+hEdge so winBand executes directly and preserves 127 -> 128.
	const wantHWinSHA256 = "53a84c6bb85df20cd79233377166feb3d446357295721b98ec6e7b5cc00ccfa6"
	mkHWin := func(dy float64) *Shape {
		sh := &Shape{}
		sh.add(Pt{2, dy}, Pt{62, dy}, Pt{62, dy + hEdge}, Pt{2, dy + hEdge})
		for k := range 16 {
			y0 := dy + 0.55 + 0.02*float64(k)
			y1 := y0 + 0.01
			x0 := 34.0 + float64(k)*1.5
			sh.add(Pt{x0, y0}, Pt{x0 + 0.8, y0}, Pt{x0 + 0.8, y1}, Pt{x0, y1})
		}
		return sh
	}
	cHW0, cHW1 := Coverage(mkHWin(0), rH0), Coverage(mkHWin(1), rH1)
	if cHW0.AlphaAt(10, 0).A != 127 || cHW1.AlphaAt(10, 0).A != 128 {
		t.Fatalf("in-viewport H-winBand counterexample unexpected alpha: H0=%d H1=%d",
			cHW0.AlphaAt(10, 0).A, cHW1.AlphaAt(10, 0).A)
	}
	hWinSum := sha256.New()
	hWinSum.Write(cHW0.Pix)
	hWinSum.Write(cHW1.Pix)
	if got := baselineHex(hWinSum); got != wantHWinSHA256 {
		t.Errorf("in-viewport H-winBand SHA-256 = %s, want %s", got, wantHWinSHA256)
	}
}

func TestDenseCorpus6049MasksBaselineSHA256(t *testing.T) {
	// Deterministic 6,049 Alpha8 masks (>= 4,470,000 pixels) corpus verified against
	// the frozen baseline without binary fixture bloat. Group A case 1 (gi=1,5:
	// CubicTo + JoinMiter) uses smooth round joins at flattened curve interior
	// samples; all remaining 5,938 masks are byte-identical to v0.1.0-alpha.3 (1c15c5f).
	const (
		wantCorpusMasks     = 6049
		minCorpusPixels     = 4_470_000
		wantCorpusPixels    = 7742464
		wantCorpusInputSHA  = "8daf7b8c3d75b7613b8e88eb609103ddfc4d365f41483932f2b64f0b094292c1"
		wantCorpusOutputSHA = "e68a4b3772d27543ac9ef4cb6adbb61ffa98279c6a10da6cd36ec34c315359fc"
	)

	inHash := sha256.New()
	outHash := sha256.New()
	maskCount := 0
	totalPixels := 0

	emitShape := func(tag string, s *Shape, r, drawR image.Rectangle, clips [][]Pt) {
		baselineHashFeedShape(inHash, tag, drawR, clips, s)
		var tl *Tiles
		if len(clips) > 0 {
			tl = NewTilesClipped(s, r, clips)
		} else {
			tl = NewTiles(s, r)
		}
		tl.Draw(drawR, func(idx int, at image.Point, m *image.Alpha) {
			totalPixels += baselineHashFeedAlpha(outHash, tag, idx, at, m)
			maskCount++
		})
		tl.Discard()
	}

	rng := rand.New(rand.NewPCG(20261215, 116))

	// Group A: 8 dense 512x512 tiled canvases covering polylines, cubics, unionScene fills,
	// concentric holes, coincident layers, and NewTilesClipped rotated polygons.
	for gi := range 8 {
		r := image.Rect(0, 0, 512, 512)
		var s *Shape
		var clips [][]Pt
		switch gi % 4 {
		case 0:
			// Sweeping zigzag polyline covering all 64 tiles with dense crossing segments.
			p := new(Path)
			for step := range 1600 {
				tFrac := float64(step) / 1599.0
				x := float32(6 + tFrac*500)
				y := float32(256 + 244*math.Sin(float64(step)*0.23+float64(gi)*0.7))
				if step == 0 {
					p.MoveTo(x, y)
				} else {
					p.LineTo(x, y)
				}
			}
			op := Operation{
				Path: p, Transform: Transform{Scale: 1}, Tolerance: 0.25,
				Stroke: &StrokeStyle{Width: 4.5, Join: JoinRound, Cap: CapRound},
			}
			s, _ = op.Shape()
		case 1:
			// Cubic dense wave spanning entire 512x512 height.
			p := new(Path)
			var px, py float32
			for step := range 640 {
				x := float32(8 + float64(step)*496.0/639.0)
				y := float32(256 + 242*math.Cos(float64(step)*0.31+float64(gi)))
				if step == 0 {
					p.MoveTo(x, y)
				} else {
					dx := (x - px) / 3
					p.CubicTo(px+dx, py, x-dx, y, x, y)
				}
				px, py = x, y
			}
			op := Operation{
				Path: p, Transform: Transform{Scale: 1}, Tolerance: 0.25,
				Stroke: &StrokeStyle{Width: 3.5, Join: JoinMiter, Cap: CapSquare},
			}
			s, _ = op.Shape()
		case 2:
			// Stacked scaled unionScene fills + concentric winding bars across full canvas.
			s = &Shape{}
			for row := range 8 {
				for col := range 8 {
					sub := unionScene(rng)
					ox, oy := float64(col*64)+12, float64(row*64)+12
					for pi := range sub.Polygons() {
						poly := sub.Polygon(pi)
						shifted := make([]Pt, len(poly))
						for vi, pt := range poly {
							shifted[vi] = Pt{pt.X + ox, pt.Y + oy}
						}
						s.add(shifted...)
					}
					s.add(Pt{float64(col*64) + 2, float64(row*64) + 2},
						Pt{float64(col*64) + 62, float64(row*64) + 2},
						Pt{float64(col*64) + 62, float64(row*64) + 62},
						Pt{float64(col*64) + 2, float64(row*64) + 62})
				}
			}
			// Add a coincident cancelling pair inside tile (2,2).
			s.add(Pt{132, 132}, Pt{186, 186}, Pt{132, 186})
			s.add(Pt{132, 132}, Pt{132, 186}, Pt{186, 186})
		case 3:
			// Full diagonal grid + convex octagon clip for NewTilesClipped.
			p := new(Path)
			for i := range 900 {
				x := float32(4 + float64(i)*504.0/899.0)
				y := float32(256 + 245*math.Sin(float64(i)*0.41))
				if i == 0 {
					p.MoveTo(x, y)
				} else {
					p.LineTo(x, y)
				}
			}
			op := Operation{
				Path: p, Transform: Transform{Scale: 1}, Tolerance: 0.25,
				Stroke: &StrokeStyle{Width: 5, Join: JoinRound, Cap: CapRound},
			}
			s, _ = op.Shape()
			clips = [][]Pt{{
				{256, 8}, {430, 80}, {504, 256}, {430, 430},
				{256, 504}, {80, 430}, {8, 256}, {80, 80},
			}}
		}
		emitShape("A", s, r, r, clips)
	}

	// Group B: 130 dense 2560x16 strip canvases (40 tiles/canvas) covering dense waveforms,
	// periodic strips, cubics, and clipped bands.
	for bi := range 130 {
		const wStrip = 2560
		r := image.Rect(0, 0, wStrip, 16)
		p := new(Path)
		nPts := 320 + (bi%5)*40
		cubic := bi%3 == 0
		var px, py float32
		phase := float64(bi) * 0.37
		for k := range nPts {
			x := float32(4 + float64(k)*(wStrip-8)/float64(nPts-1))
			y := float32(8 + 6.5*math.Sin(float64(k)*0.45+phase))
			if k == 0 {
				p.MoveTo(x, y)
			} else if cubic {
				dx := (x - px) / 3
				p.CubicTo(px+dx, py, x-dx, y, x, y)
			} else {
				p.LineTo(x, y)
			}
			px, py = x, y
		}
		opB := Operation{
			Path:      p,
			Transform: Transform{Scale: 1},
			Tolerance: 0.25,
			Stroke:    &StrokeStyle{Width: 2.5 + float64(bi%3)*0.75, Join: JoinRound, Cap: CapRound},
		}
		s, ok := opB.Shape()
		if !ok {
			t.Fatalf("strip %d shape failed", bi)
		}
		var clips [][]Pt
		if bi%10 == 5 {
			clips = [][]Pt{{{40, -10}, {wStrip - 40, 2}, {wStrip - 40, 26}, {40, 14}}}
		}
		emitShape("B", s, r, r, clips)
	}

	// Group C: fill remaining masks with a fixed iteration bound so an empty-tile
	// regression fails fast rather than spinning indefinitely.
	if maskCount > wantCorpusMasks {
		t.Fatalf("pre-tail corpus already produced %d masks > %d", maskCount, wantCorpusMasks)
	}
	const maxTailIters = 16
	for remIdx := range maxTailIters {
		if maskCount >= wantCorpusMasks {
			break
		}
		need := wantCorpusMasks - maskCount
		cols := min(need, 64)
		wTail := cols * TileSize
		r := image.Rect(0, 0, wTail, 16)
		p := new(Path)
		nPts := cols*6 + 4
		for k := range nPts {
			x := float32(2 + float64(k)*(float64(wTail)-4)/float64(nPts-1))
			y := float32(8 + 5.5*math.Cos(float64(k)*0.9+float64(remIdx)))
			if k == 0 {
				p.MoveTo(x, y)
			} else {
				p.LineTo(x, y)
			}
		}
		opC := Operation{
			Path:      p,
			Transform: Transform{Scale: 1},
			Tolerance: 0.25,
			Stroke:    &StrokeStyle{Width: 4, Join: JoinRound, Cap: CapRound},
		}
		s, ok := opC.Shape()
		if !ok {
			t.Fatalf("tail strip %d shape failed", remIdx)
		}
		emitShape("C", s, r, r, nil)
	}

	gotIn := baselineHex(inHash)
	gotOut := baselineHex(outHash)
	if maskCount != wantCorpusMasks {
		t.Fatalf("corpus maskCount = %d, want %d", maskCount, wantCorpusMasks)
	}
	if totalPixels < minCorpusPixels {
		t.Fatalf("corpus totalPixels = %d < minimum %d", totalPixels, minCorpusPixels)
	}
	if totalPixels != wantCorpusPixels {
		t.Errorf("corpus totalPixels = %d, want %d", totalPixels, wantCorpusPixels)
	}
	if gotIn != wantCorpusInputSHA {
		t.Errorf("corpus input SHA-256 = %s, want %s", gotIn, wantCorpusInputSHA)
	}
	if gotOut != wantCorpusOutputSHA {
		t.Errorf("corpus output SHA-256 = %s, want %s", gotOut, wantCorpusOutputSHA)
	}
}

func baselineStressRowShape(mode int) *Shape {
	p := new(Path)
	var u, v float32
	for i := range 2016 {
		x, y := 8+654*float32(i)/2015, float32(300)
		switch mode {
		case 0, 1:
			if i%5 == 0 {
				y -= float32((43*i+7*(i/11))%13) / 2
			}
		case 2:
			y -= float32((43*i+7*(i/11))%13) / 2
		case 3:
			// spikes only
		}
		if i%173 == 0 {
			y = 300 - 2*float32(100+i%29)
		}
		if i == 0 {
			p.MoveTo(x, y)
		} else if mode == 0 {
			p.LineTo(x, y)
		} else {
			d := (x - u) / 3
			p.CubicTo(u+d, v, x-d, y, x, y)
		}
		u, v = x, y
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 4, Join: JoinRound, Cap: CapRound},
	}
	s, ok := op.Shape()
	if !ok {
		panic("baselineStressRowShape failed")
	}
	return s
}

func TestDenseManifest6049FixedBaselineSHA256(t *testing.T) {
	// Fixed 6,049-mask / 4,471,376-pixel deterministic manifest matching exact seed and
	// shape-family counts without callback-driven loops:
	//   Part 1: PCG(93,1217) (18 analytic + 2,304 union contours + 2,430 scaled strokes)
	//           + 8 single-row stress full masks = 4,760 masks (4,037,200 pixels).
	//   Part 2: PCG(1217,20261215) (1,288 near-coincident/partial/large-coord masks)
	//           + 1 same-slope parallel strips mask = 1,289 masks (434,176 pixels).
	//   Total : 6,049 complete Alpha8 masks (4,471,376 pixels).
	const (
		wantPart1Masks    = 4760
		wantPart1Pixels   = 4_037_200
		wantPart2Masks    = 1289
		wantPart2Pixels   = 434_176
		wantTotalMasks    = 6049
		wantTotalPixels   = 4_471_376
		wantManifestInSHA = "032e49133368be7a30a3af6fbd5cfa3d257c72f4b5cc7626266a1f31977f16f3"
		wantPart1OutSHA   = "b4b5ad8c3ef886f5b108bc1c7f2ca37a4cf4d9b1349956d2d0adc0567b9fac04"
		wantPart2OutSHA   = "1e256f807894f5ce2efcc9cc6bcc56e2149d6e5e68e628fa730d2828e8e64d9f"
		wantTotalOutSHA   = "62ca87d54403e1b4b9bdad167a32beb7ee4439d3eea6dbd9db594445f9c1a0ac"
	)

	inHash := sha256.New()
	p1Hash := sha256.New()
	p2Hash := sha256.New()
	totHash := sha256.New()

	p1Masks, p1Pixels := 0, 0
	p2Masks, p2Pixels := 0, 0

	emitCov := func(part int, tag string, s *Shape, r image.Rectangle, useTiles bool) {
		baselineHashFeedShape(inHash, tag, r, nil, s)
		entry := byte(0)
		if useTiles {
			entry = 1
		}
		inHash.Write([]byte{entry})
		var out *image.Alpha
		if useTiles {
			tl := NewTiles(s, r)
			out = image.NewAlpha(r)
			tl.Draw(r, func(_ int, at image.Point, m *image.Alpha) {
				for y := range m.Rect.Dy() {
					copy(out.Pix[(at.Y-r.Min.Y+y)*out.Stride+(at.X-r.Min.X):], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
				}
			})
			tl.Discard()
		} else {
			out = Coverage(s, r)
		}
		if out == nil || out.Rect.Dx() != r.Dx() || out.Rect.Dy() != r.Dy() {
			t.Fatalf("%s failed to produce complete %v mask", tag, r)
		}
		if part == 1 {
			px := baselineHashFeedAlpha(p1Hash, tag, p1Masks, r.Min, out)
			baselineHashFeedAlpha(totHash, tag, p1Masks, r.Min, out)
			p1Masks++
			p1Pixels += px
		} else {
			px := baselineHashFeedAlpha(p2Hash, tag, p2Masks, r.Min, out)
			baselineHashFeedAlpha(totHash, tag, wantPart1Masks+p2Masks, r.Min, out)
			p2Masks++
			p2Pixels += px
		}
	}

	// Part 1a: 2 analytic counterexample families x 9 fixed viewports = 18 masks, 5,280 pixels
	// (distinct viewports + FillEvenOdd parity controls at indices 3 and 12).
	analyticRects := []image.Rectangle{
		image.Rect(0, 0, 64, 8), image.Rect(-4, 0, 60, 8), image.Rect(8, -2, 72, 6),
		image.Rect(-2, 0, 62, 8), image.Rect(-8, 0, 56, 8), image.Rect(4, 0, 68, 8),
		image.Rect(0, 0, 32, 6), image.Rect(16, 0, 48, 6), image.Rect(32, 0, 64, 6),
		image.Rect(0, 0, 32, 6), image.Rect(-6, 0, 26, 6), image.Rect(30, 0, 62, 6),
		image.Rect(-3, 0, 29, 6), image.Rect(12, 0, 44, 6), image.Rect(24, 0, 56, 6),
		image.Rect(4, 0, 36, 6), image.Rect(0, 0, 16, 9), image.Rect(16, 0, 32, 9),
	}
	sAna0 := &Shape{}
	for k := range 51 {
		yc := (float64(k) + 0.5) / 51.0
		sAna0.add(Pt{2, yc - 0.002}, Pt{62, yc - 0.001}, Pt{62, yc + 0.004}, Pt{2, yc + 0.003})
	}
	sAna0.add(Pt{10, 0}, Pt{40, 8}, Pt{40, 0}, Pt{10, 8})
	sAna0EO := &Shape{Pts: sAna0.Pts, Ends: sAna0.Ends, FillRule: FillEvenOdd}
	sAna1 := &Shape{}
	for k := range 32 {
		y0 := 0.25 * float64(k)
		sAna1.add(Pt{4, y0}, Pt{60, y0}, Pt{60, y0 + 0.1}, Pt{4, y0 + 0.1})
		sAna1.add(Pt{-2, y0 + 0.05}, Pt{66, y0 + 0.2}, Pt{-2, y0 + 0.2})
	}
	sAna1EO := &Shape{Pts: sAna1.Pts, Ends: sAna1.Ends, FillRule: FillEvenOdd}
	for i, rr := range analyticRects {
		sh := sAna0
		if i == 3 {
			sh = sAna0EO
		} else if i == 12 {
			sh = sAna1EO
		} else if i >= 9 {
			sh = sAna1
		}
		emitCov(1, "P1A", sh, rr, i%3 == 1 || i == 12)
	}

	// Part 1b: 256 dense contours from PCG(93, 1217) x 9 fixed viewports = 2,304 masks, 1,177,600 pixels.
	rng1 := rand.New(rand.NewPCG(93, 1217))
	contourRects := []image.Rectangle{
		image.Rect(0, 0, 20, 20),
		image.Rect(-4, -4, 20, 20),
		image.Rect(8, 4, 40, 20),
		image.Rect(12, -2, 28, 30),
		image.Rect(-6, 8, 34, 20),
		image.Rect(4, 6, 32, 26),
		image.Rect(0, 12, 44, 22),
		image.Rect(-2, 0, 34, 20),
		image.Rect(16, 16, 36, 36),
	}
	for gi := range 256 {
		s := unionScene(rng1)
		// Mix simultaneous crossings, reversed twins, and boundary-spanning chords.
		s.add(Pt{-8, 2}, Pt{48, 18}, Pt{-8, 18})
		if gi%4 == 0 {
			s.add(Pt{10, 4}, Pt{26, 20}, Pt{10, 20})
			s.add(Pt{10, 4}, Pt{10, 20}, Pt{26, 20})
		}
		for ri, rr := range contourRects {
			emitCov(1, "P1C", s, rr, ri == 8)
		}
	}

	// Part 1c: 162 strokes (3 scales x 3 widths x 3 fractional phases x 6 shapes) x 15 fixed viewports
	// = 2,430 masks, 1,134,000 pixels.
	scales := []float64{1, 1.25, 2}
	widths := []float64{0.25, 1, 4}
	phases := []float64{0, 0.25, 0.625}
	strokeRects := []image.Rectangle{
		image.Rect(0, 0, 20, 20), image.Rect(10, 0, 30, 20), image.Rect(20, 10, 40, 30),
		image.Rect(-4, 4, 16, 24), image.Rect(4, -4, 24, 16), image.Rect(12, 12, 32, 32),
		image.Rect(0, 0, 30, 20), image.Rect(-5, 5, 25, 25), image.Rect(15, 0, 45, 20), image.Rect(0, 15, 30, 35),
		image.Rect(0, 0, 25, 20), image.Rect(10, 5, 35, 25), image.Rect(-3, 8, 22, 28),
		image.Rect(0, 0, 35, 10), image.Rect(8, 14, 43, 24),
	}
	for _, scVal := range scales {
		for _, wVal := range widths {
			for _, ph := range phases {
				for shapeIdx := range 6 {
					p := new(Path)
					nVerts := 10 + shapeIdx*4
					for vi := range nVerts {
						x := float32(ph + 2 + float64(vi)*(42.0/float64(nVerts-1)) + (rng1.Float64()-0.5)*3.0)
						y := float32(ph + 12 + 10*math.Sin(float64(vi)*0.8+float64(shapeIdx)))
						if vi == 0 {
							p.MoveTo(x, y)
						} else if vi%3 == 0 {
							p.CubicTo(x-2, y-3, x+2, y+3, x, y)
						} else {
							p.LineTo(x, y)
						}
					}
					op := Operation{
						Path:      p,
						Transform: Transform{Scale: scVal, DX: ph, DY: ph},
						Tolerance: 0.25,
						Stroke:    &StrokeStyle{Width: wVal, Join: JoinRound, Cap: CapRound},
					}
					s, ok := op.Shape()
					if !ok {
						t.Fatal("P1S shape failed")
					}
					for ri, rr := range strokeRects {
						emitCov(1, "P1S", s, rr, ri%5 == 0)
					}
				}
			}
		}
	}

	// Part 1d: 4 dense single-row stress inputs x (Coverage + two-stage Tiles.Draw)
	// = 8 full 672x320 masks, 1,720,320 pixels.
	rowRect := image.Rect(0, 0, 672, 320)
	rowTop := image.Rect(0, 0, 672, 256)
	rowBot := image.Rect(0, 256, 672, 320)
	for mode := range 4 {
		s := baselineStressRowShape(mode)
		emitCov(1, "P1R", s, rowRect, false)
		baselineHashFeedShape(inHash, "P1RT", rowRect, nil, s)
		inHash.Write([]byte{2})
		tl := NewTiles(s, rowRect)
		tiled := image.NewAlpha(rowRect)
		copyFn := func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				copy(tiled.Pix[(at.Y+y)*tiled.Stride+at.X:], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		}
		tl.Draw(rowTop, copyFn)
		tl.Draw(rowBot, copyFn)
		tl.Discard()
		px := baselineHashFeedAlpha(p1Hash, "P1RT", p1Masks, rowRect.Min, tiled)
		baselineHashFeedAlpha(totHash, "P1RT", p1Masks, rowRect.Min, tiled)
		p1Masks++
		p1Pixels += px
	}

	// Part 2a: 184 near-coincident/partial/large-coord shapes from PCG(1217, 20261215) x 7 rects = 1,288 masks.
	rng2 := rand.New(rand.NewPCG(1217, 20261215))
	p2RectsMain := []image.Rectangle{
		image.Rect(0, 0, 32, 16), image.Rect(-4, -4, 20, 20), image.Rect(4, 2, 24, 22),
		image.Rect(8, 8, 24, 24), image.Rect(0, 12, 20, 24), image.Rect(6, 4, 24, 16),
		image.Rect(10, 6, 26, 16),
	}
	p2RectsLast := []image.Rectangle{
		image.Rect(0, 0, 32, 16), image.Rect(-4, -4, 20, 20), image.Rect(4, 2, 24, 22),
		image.Rect(8, 8, 24, 24), image.Rect(0, 12, 20, 24), image.Rect(6, 4, 22, 12),
		image.Rect(10, 6, 25, 14),
	}
	for gi := range 184 {
		s := unionScene(rng2)
		baseX := 4.0 + rng2.Float64()*20.0
		// Near-coincident twin (1e-6 offset) and wide-coordinate sentinel segment.
		s.add(Pt{baseX, 0.25}, Pt{baseX + 6.0, 18.0}, Pt{baseX + 1.0, 18.0})
		s.add(Pt{baseX + 1e-6, 0.25}, Pt{baseX + 1.0, 18.0}, Pt{baseX + 6.0 + 1e-6, 18.0})
		if gi%8 == 0 {
			s.add(Pt{-50000, 1}, Pt{50000, 1}, Pt{50000, 9}, Pt{-50000, 9})
		}
		rects := p2RectsMain
		if gi == 183 {
			rects = p2RectsLast
		}
		for ri, rr := range rects {
			emitCov(2, "P2N", s, rr, ri%3 == 0)
		}
	}

	// Part 2b: 1 parallel same-slope dense strips mask (512 strips, 9 staggered start heights, 64x1 = 64 pixels).
	sPar512 := &Shape{}
	for i := range 512 {
		yStart := float64(i%9) / 16.0
		yEnd := min(1.0, yStart+0.35)
		x0 := 1.0 + float64(i%37)*1.5
		sPar512.add(Pt{x0, yStart}, Pt{x0 + 12.0, yStart}, Pt{x0 + 14.0, yEnd}, Pt{x0 + 2.0, yEnd})
	}
	emitCov(2, "P2P", sPar512, image.Rect(0, 0, 64, 1), false)

	gotIn := baselineHex(inHash)
	gotP1 := baselineHex(p1Hash)
	gotP2 := baselineHex(p2Hash)
	gotTot := baselineHex(totHash)
	if p1Masks != wantPart1Masks || p1Pixels != wantPart1Pixels {
		t.Fatalf("Part 1 counts = (%d masks, %d px), want (%d, %d)", p1Masks, p1Pixels, wantPart1Masks, wantPart1Pixels)
	}
	if p2Masks != wantPart2Masks || p2Pixels != wantPart2Pixels {
		t.Fatalf("Part 2 counts = (%d masks, %d px), want (%d, %d)", p2Masks, p2Pixels, wantPart2Masks, wantPart2Pixels)
	}
	if p1Masks+p2Masks != wantTotalMasks || p1Pixels+p2Pixels != wantTotalPixels {
		t.Fatalf("Total counts = (%d masks, %d px), want (%d, %d)",
			p1Masks+p2Masks, p1Pixels+p2Pixels, wantTotalMasks, wantTotalPixels)
	}
	if gotIn != wantManifestInSHA {
		t.Errorf("manifest input SHA-256 = %s, want %s", gotIn, wantManifestInSHA)
	}
	if gotP1 != wantPart1OutSHA {
		t.Errorf("manifest part1 (4760) SHA-256 = %s, want %s", gotP1, wantPart1OutSHA)
	}
	if gotP2 != wantPart2OutSHA {
		t.Errorf("manifest part2 (1289) SHA-256 = %s, want %s", gotP2, wantPart2OutSHA)
	}
	if gotTot != wantTotalOutSHA {
		t.Errorf("manifest total (6049) SHA-256 = %s, want %s", gotTot, wantTotalOutSHA)
	}
}
