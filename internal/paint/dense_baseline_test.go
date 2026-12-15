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
		binary.LittleEndian.PutUint64(pb[0:8], math.Float64bits(pt.X))
		binary.LittleEndian.PutUint64(pb[8:16], math.Float64bits(pt.Y))
		h.Write(pb[:])
	}
	for _, poly := range clips {
		var pb [4]byte
		binary.LittleEndian.PutUint32(pb[:], uint32(len(poly)))
		h.Write(pb[:])
		for _, pt := range poly {
			var xy [16]byte
			binary.LittleEndian.PutUint64(xy[0:8], math.Float64bits(pt.X))
			binary.LittleEndian.PutUint64(xy[8:16], math.Float64bits(pt.Y))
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
		wantThinBars17SHA256   = "ed9bb8b996093ec001bc952512d0ceb1577a11b348e9d6abcfa3f18e7ec297eb"
		wantPeriodic17SHA256   = "bc41adbecbaec6bb61273fe53e906a6830d84355ab5737ae48dd92fa6c5e0fd9"
		wantPeriodic64SHA256   = "0dd3b854ab83b736447c55d7926865636d10d3ac10450a53f7cbf0a2030152e5"
		wantPeriodic64XSHA256  = "9da1b1269a7183db126a57c9e7222291041e360df8b98ecb15957759225d1ea7"
		wantPeriodicZeroSHA256 = "f5a5fd42d16a20302798ef6ed309979b43003d2320d9f0e8ea9831a92759fb4b"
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
}

func TestDenseRowAndTwoLayerBaselineSHA256(t *testing.T) {
	const (
		wantPolyCovSHA256    = "128453c85335638c280c26b2925cea00af7bae0a38fd261903f04860d690d416"
		wantPolyTilesSHA256  = "7d106f77aa41620dc43f8c1714d5424105d7105f16a23d61e8d9628d9d759b43"
		wantCubicCovSHA256   = "ce65393aff637e6a9db0f855f3e82a7fc9e7aae2a87b2c2dd83004933509d273"
		wantCubicTilesSHA256 = "179958e3cc225f695c45cf96d94281724916e6b7b453a3b2eac46e483026dece"
		wantTransSHA256      = "0e963728928a7380ec36f541294c7898443182e7c12b24216eb729ca9abc403c"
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
}

func TestDenseCorpus6049MasksBaselineSHA256(t *testing.T) {
	// Deterministic 6,049 Alpha8 masks (>= 4,470,000 pixels) corpus verified against
	// the frozen v0.1.0-alpha.3 (1c15c5f) baseline without binary fixture bloat.
	const (
		wantCorpusMasks     = 6049
		minCorpusPixels     = 4_470_000
		wantCorpusPixels    = 7742464
		wantCorpusInputSHA  = "715fcf01f0330bac1f1106133b2054061bf7154ddf8bd39a53af1e607fbf3198"
		wantCorpusOutputSHA = "195df5b0e90ce3089e90bc85f1c2f26bc138b134fdb07b32c9b84b0045ff25a4"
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

	// Group C: fill remaining masks to hit exact wantCorpusMasks (6,049) cleanly without
	// breaking complete Tiles.Draw settlements.
	if maskCount > wantCorpusMasks {
		t.Fatalf("pre-tail corpus already produced %d masks > %d", maskCount, wantCorpusMasks)
	}
	for remIdx := 0; maskCount < wantCorpusMasks; remIdx++ {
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
