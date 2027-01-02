package text

import (
	"bytes"
	"encoding/binary"
	"image"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
)

type ttGlyphPoint struct {
	x, y    int16
	onCurve bool
}

func encodeSimpleGlyf(contours [][]ttGlyphPoint) []byte {
	if len(contours) == 0 {
		return nil
	}
	var pts []ttGlyphPoint
	endPts := make([]uint16, 0, len(contours))
	xMin, yMin := int16(math.MaxInt16), int16(math.MaxInt16)
	xMax, yMax := int16(math.MinInt16), int16(math.MinInt16)
	for _, c := range contours {
		for _, p := range c {
			xMin, yMin = min(xMin, p.x), min(yMin, p.y)
			xMax, yMax = max(xMax, p.x), max(yMax, p.y)
			pts = append(pts, p)
		}
		endPts = append(endPts, uint16(len(pts)-1))
	}
	n := len(pts)
	rawLen := 10 + 2*len(endPts) + 2 + n + 2*n + 2*n
	paddedLen := (rawLen + 3) &^ 3
	out := make([]byte, paddedLen)
	be := binary.BigEndian
	be.PutUint16(out[0:], uint16(int16(len(contours))))
	be.PutUint16(out[2:], uint16(xMin))
	be.PutUint16(out[4:], uint16(yMin))
	be.PutUint16(out[6:], uint16(xMax))
	be.PutUint16(out[8:], uint16(yMax))
	off := 10
	for _, ep := range endPts {
		be.PutUint16(out[off:], ep)
		off += 2
	}
	// instructionLength = 0
	off += 2
	// Flags: bit 0 is on-curve; all delta compression flags stay 0 (16-bit signed deltas).
	for _, p := range pts {
		if p.onCurve {
			out[off] = 0x01
		}
		off++
	}
	var prevX int16
	for _, p := range pts {
		be.PutUint16(out[off:], uint16(p.x-prevX))
		prevX = p.x
		off += 2
	}
	var prevY int16
	for _, p := range pts {
		be.PutUint16(out[off:], uint16(p.y-prevY))
		prevY = p.y
		off += 2
	}
	return out
}

func buildSingleAxisFvarTable(tag string, minV, defV, maxV float32) []byte {
	const hdrSize = 16
	const axisSize = 20
	out := make([]byte, hdrSize+axisSize)
	be := binary.BigEndian
	be.PutUint16(out[0:], 1) // majorVersion
	be.PutUint16(out[2:], 0) // minorVersion
	be.PutUint16(out[4:], hdrSize)
	be.PutUint16(out[6:], 2) // reserved
	be.PutUint16(out[8:], 1) // axisCount
	be.PutUint16(out[10:], axisSize)
	be.PutUint16(out[12:], 0) // instanceCount
	be.PutUint16(out[14:], 8) // instanceSize = 4 + axisCount*4
	b := out[hdrSize:]
	copy(b[0:4], tag)
	be.PutUint32(b[4:], fixed1616(minV))
	be.PutUint32(b[8:], fixed1616(defV))
	be.PutUint32(b[12:], fixed1616(maxV))
	be.PutUint16(b[16:], 0)
	be.PutUint16(b[18:], 256)
	return out
}

func buildSyntheticOverlapTables(family string, fvar []byte, extraTabs map[string][]byte) map[string][]byte {
	// UPEM = 1024 gives exact dyadic pixel scales (size=16 -> 1/64 px/fu,
	// size=304 -> 19/64 px/fu), placing x=32 at an exact half-pixel edge (50%).
	const upem = 1024
	const numGlyphs = 8

	// GID 0: .notdef (simple box)
	gNotdef := encodeSimpleGlyf([][]ttGlyphPoint{{
		{64, 0, true}, {64, 512, true}, {448, 512, true}, {448, 0, true},
	}})
	// GID 1: ' ' (empty outline)
	var gSpace []byte
	// GID 2: 'A' — two clockwise overlapping rectangles sharing the x=32 (50%) left edge.
	rectOuter := []ttGlyphPoint{
		{32, 0, true}, {32, 512, true}, {512, 512, true}, {512, 0, true},
	}
	rectInnerOverlap := []ttGlyphPoint{
		{32, 128, true}, {32, 384, true}, {384, 384, true}, {384, 128, true},
	}
	gOverlapRect := encodeSimpleGlyf([][]ttGlyphPoint{rectOuter, rectInnerOverlap})
	// GID 3: 'B' — two clockwise overlapping quadratic-curve contours sharing both
	// the x=32 edge and the upper quadratic Bezier arc.
	curveOuter := []ttGlyphPoint{
		{32, 0, true}, {32, 512, true}, {512, 512, false}, {512, 256, true}, {512, 0, true},
	}
	curveOverlap := []ttGlyphPoint{
		{32, 128, true}, {32, 512, true}, {512, 512, false}, {512, 256, true}, {384, 128, true},
	}
	gOverlapCurve := encodeSimpleGlyf([][]ttGlyphPoint{curveOuter, curveOverlap})
	// GID 4: 'C' — single rectangle matching the exact geometric union of GID 2.
	gSingleRect := encodeSimpleGlyf([][]ttGlyphPoint{rectOuter})
	// GID 5: 'D' — degenerate 2-point contour (zero interior area, non-empty bounds).
	gDegenerate := encodeSimpleGlyf([][]ttGlyphPoint{{
		{32, 0, true}, {512, 512, true},
	}})
	// GID 6: 'E' — single quadratic-curve contour matching the exact union of GID 3.
	gSingleCurve := encodeSimpleGlyf([][]ttGlyphPoint{curveOuter})
	// GID 7: 'F' — tall 2-em contour so size=4096 exceeds maxMask (4096 px).
	gTall := encodeSimpleGlyf([][]ttGlyphPoint{{
		{32, 0, true}, {32, 2048, true}, {512, 2048, true}, {512, 0, true},
	}})

	glyphs := [][]byte{gNotdef, gSpace, gOverlapRect, gOverlapCurve, gSingleRect, gDegenerate, gSingleCurve, gTall}

	be := binary.BigEndian
	loca := make([]byte, 4*(numGlyphs+1))
	var glyf bytes.Buffer
	for i, g := range glyphs {
		be.PutUint32(loca[4*i:], uint32(glyf.Len()))
		glyf.Write(g)
	}
	be.PutUint32(loca[4*numGlyphs:], uint32(glyf.Len()))

	head := make([]byte, 54)
	be.PutUint32(head[0:], 0x00010000)
	be.PutUint32(head[12:], 0x5F0F3CF5) // magicNumber
	be.PutUint16(head[18:], upem)
	be.PutUint16(head[36:], 32)  // xMin
	be.PutUint16(head[38:], 0)   // yMin
	be.PutUint16(head[40:], 512) // xMax
	be.PutUint16(head[42:], 512) // yMax
	be.PutUint16(head[50:], 1)   // indexToLocFormat = 1 (32-bit loca)

	putI16 := func(b []byte, v int16) { be.PutUint16(b, uint16(v)) }
	hhea := make([]byte, 36)
	be.PutUint32(hhea[0:], 0x00010000)
	be.PutUint16(hhea[4:], 800)                // ascender
	putI16(hhea[6:], -224)                     // descender
	be.PutUint16(hhea[10:], 640)               // advanceWidthMax
	be.PutUint16(hhea[34:], uint16(numGlyphs)) // numberOfHMetrics

	maxp := make([]byte, 32)
	be.PutUint32(maxp[0:], 0x00010000)
	be.PutUint16(maxp[4:], uint16(numGlyphs))
	be.PutUint16(maxp[6:], 16) // maxPoints
	be.PutUint16(maxp[8:], 4)  // maxContours

	hmtx := make([]byte, 4*numGlyphs)
	for i := range numGlyphs {
		be.PutUint16(hmtx[4*i:], 640)
		if i != 1 {
			be.PutUint16(hmtx[4*i+2:], 32)
		}
	}

	os2 := make([]byte, 78)
	be.PutUint16(os2[0:], 1)       // version
	be.PutUint16(os2[4:], 400)     // usWeightClass
	be.PutUint16(os2[6:], 5)       // usWidthClass
	be.PutUint16(os2[62:], 0x0040) // fsSelection = REGULAR
	be.PutUint16(os2[64:], 0x0020) // usFirstCharIndex
	be.PutUint16(os2[66:], 0x0046) // usLastCharIndex
	be.PutUint16(os2[68:], 800)    // sTypoAscender
	putI16(os2[70:], -224)         // sTypoDescender
	be.PutUint16(os2[74:], 800)    // usWinAscent
	be.PutUint16(os2[76:], 224)    // usWinDescent

	// Format 4 cmap: ' '(0x20)->1, 'A'..'F'(0x41..0x46)->2..7, 0xFFFF->0.
	const segCount = 3
	const subLen = 14 + 2 + 4*2*segCount
	cmap := make([]byte, 12+subLen)
	be.PutUint16(cmap[0:], 0)
	be.PutUint16(cmap[2:], 1)
	be.PutUint16(cmap[4:], 3) // Microsoft
	be.PutUint16(cmap[6:], 1) // Unicode BMP
	be.PutUint32(cmap[8:], 12)
	sub := cmap[12:]
	be.PutUint16(sub[0:], 4)
	be.PutUint16(sub[2:], uint16(subLen))
	be.PutUint16(sub[6:], segCount*2)
	be.PutUint16(sub[8:], 4)  // searchRange
	be.PutUint16(sub[10:], 1) // entrySelector
	be.PutUint16(sub[12:], 2) // rangeShift
	off := 14
	// endCode
	be.PutUint16(sub[off:], 0x0020)
	be.PutUint16(sub[off+2:], 0x0046)
	be.PutUint16(sub[off+4:], 0xffff)
	off += 8 // + reservedPad
	// startCode
	be.PutUint16(sub[off:], 0x0020)
	be.PutUint16(sub[off+2:], 0x0041)
	be.PutUint16(sub[off+4:], 0xffff)
	off += 6
	// idDelta
	putI16(sub[off:], 1-0x0020)
	putI16(sub[off+2:], 2-0x0041)
	be.PutUint16(sub[off+4:], 1)

	post := make([]byte, 32)
	be.PutUint32(post[0:], 0x00030000)

	tabs := map[string][]byte{
		"head": head,
		"hhea": hhea,
		"maxp": maxp,
		"hmtx": hmtx,
		"OS/2": os2,
		"cmap": cmap,
		"loca": loca,
		"glyf": glyf.Bytes(),
		"name": buildNameTable(family, family, "Regular"),
		"post": post,
	}
	if fvar != nil {
		tabs["fvar"] = fvar
	}
	maps.Copy(tabs, extraTabs)
	return tabs
}

func buildSyntheticOverlapTTF(family string, fvar []byte, extraTabs map[string][]byte) []byte {
	return buildTestSFNT(buildSyntheticOverlapTables(family, fvar, extraTabs))
}

func newPureCPUFS(tb testing.TB) (*FontSystem, *GlyphRasterizer) {
	tb.Helper()
	fs, err := NewFontSystem(Options{System: false})
	if err != nil {
		tb.Fatalf("NewFontSystem: %v", err)
	}
	tb.Cleanup(fs.Close)
	rast := fs.NewGlyphRasterizer()
	tb.Cleanup(rast.Close)
	return fs, rast
}

func layoutSingleGlyph(tb testing.TB, fs *FontSystem, ch string, st Style) Glyph {
	tb.Helper()
	p := fs.Layout(ch, st, LayoutOptions{})
	if len(p.Lines) != 1 || len(p.Lines[0].Glyphs) != 1 {
		tb.Fatalf("Layout(%q, %+v) = %+v, want 1 glyph", ch, st, p.Lines)
	}
	return p.Lines[0].Glyphs[0]
}

func assertFaceRasterizesIdentically(tb testing.TB, fs *FontSystem, rast *GlyphRasterizer, key scene.GlyphKey) (*image.Alpha, int, int) {
	tb.Helper()
	m1, ox1, oy1, ok1 := fs.RasterizeGlyph(key)
	m2, ox2, oy2, ok2 := rast.RasterizeGlyph(key)
	if !ok1 || !ok2 || m1 == nil || m2 == nil {
		tb.Fatalf("RasterizeGlyph(%+v): fs=(%v,%v) rast=(%v,%v)", key, m1 != nil, ok1, m2 != nil, ok2)
	}
	if ox1 != ox2 || oy1 != oy2 || m1.Rect != m2.Rect || !bytes.Equal(m1.Pix, m2.Pix) {
		tb.Fatalf("GlyphRasterizer diverged from FontSystem for %+v", key)
	}
	return m1, ox1, oy1
}

func TestVariableOutlineUnionFill(t *testing.T) {
	t.Run("wght_overlap_matches_single_contour_union", func(t *testing.T) {
		fs, rast := newPureCPUFS(t)
		const fam = "OverlapWght"
		data := buildSyntheticOverlapTTF(fam, buildFvarTable(100, 400, 900, 0, 0, 0), nil)
		if _, err := fs.RegisterFont(data); err != nil {
			t.Fatalf("RegisterFont: %v", err)
		}

		for _, oblique := range []bool{false, true} {
			st := Style{Size: 16, Family: fam, Weight: WeightRegular, Italic: oblique}
			gOverlap := layoutSingleGlyph(t, fs, "A", st)
			gSingle := layoutSingleGlyph(t, fs, "C", st)
			gCurveOverlap := layoutSingleGlyph(t, fs, "B", st)
			gCurveSingle := layoutSingleGlyph(t, fs, "E", st)

			spec := fs.rasterSpecs.get(gOverlap.Face)
			if spec == nil || !spec.hasFvar || !spec.variable {
				t.Fatalf("oblique=%v spec=%+v, want hasFvar=true variable=true", oblique, spec)
			}

			for sub := range uint8(scene.SubpixelPhases) {
				kOverlap := scene.GlyphKey{Face: gOverlap.Face, Glyph: gOverlap.ID, Size: 16, SubX: sub}
				kSingle := scene.GlyphKey{Face: gSingle.Face, Glyph: gSingle.ID, Size: 16, SubX: sub}
				mOverlap, oxO, oyO := assertFaceRasterizesIdentically(t, fs, rast, kOverlap)
				mSingle, oxS, oyS := assertFaceRasterizesIdentically(t, fs, rast, kSingle)
				if oxO != oxS || oyO != oyS || mOverlap.Rect != mSingle.Rect || !bytes.Equal(mOverlap.Pix, mSingle.Pix) {
					t.Fatalf("oblique=%v sub=%d: overlapping rect mask diverged from single-contour union truth", oblique, sub)
				}
				if !oblique && sub == 0 {
					if mOverlap.Rect != image.Rect(0, 0, 8, 8) {
						t.Fatalf("rect bounds = %v, want 8x8", mOverlap.Rect)
					}
					for y := range 8 {
						if got := mOverlap.AlphaAt(0, y).A; got != 128 {
							t.Fatalf("left 50%% edge at (0,%d) = %d, want 128 (no double-darkening)", y, got)
						}
						for x := 1; x < 8; x++ {
							if got := mOverlap.AlphaAt(x, y).A; got != 255 {
								t.Fatalf("interior at (%d,%d) = %d, want 255", x, y, got)
							}
						}
					}
				}

				kCurveO := scene.GlyphKey{Face: gCurveOverlap.Face, Glyph: gCurveOverlap.ID, Size: 16, SubX: sub}
				kCurveS := scene.GlyphKey{Face: gCurveSingle.Face, Glyph: gCurveSingle.ID, Size: 16, SubX: sub}
				mCurveO, oxCO, oyCO := assertFaceRasterizesIdentically(t, fs, rast, kCurveO)
				mCurveS, oxCS, oyCS := assertFaceRasterizesIdentically(t, fs, rast, kCurveS)
				if oxCO != oxCS || oyCO != oyCS || mCurveO.Rect != mCurveS.Rect || !bytes.Equal(mCurveO.Pix, mCurveS.Pix) {
					t.Fatalf("oblique=%v sub=%d: overlapping quadratic curve mask diverged from single-contour union truth", oblique, sub)
				}
			}
		}
	})

	t.Run("non_wght_opsz_fvar_axes_use_union", func(t *testing.T) {
		axes := []struct {
			tag           string
			min, def, max float32
		}{
			{"wdth", 75, 100, 125},
			{"slnt", -12, 0, 0},
			{"ital", 0, 0, 1},
		}
		for _, ax := range axes {
			t.Run(ax.tag, func(t *testing.T) {
				fs, rast := newPureCPUFS(t)
				fam := "OverlapAxis_" + ax.tag
				data := buildSyntheticOverlapTTF(fam, buildSingleAxisFvarTable(ax.tag, ax.min, ax.def, ax.max), nil)
				if _, err := fs.RegisterFont(data); err != nil {
					t.Fatalf("RegisterFont(%s): %v", ax.tag, err)
				}
				st := Style{Size: 16, Family: fam, Weight: WeightRegular}
				gA := layoutSingleGlyph(t, fs, "A", st)
				gC := layoutSingleGlyph(t, fs, "C", st)

				fs.mu.Lock()
				rec := fs.faces[gA.Face-1]
				isVariable := rec.variable
				fs.mu.Unlock()
				if isVariable {
					t.Fatalf("axis %s unexpectedly set faceRec.variable=true; wght/opsz semantics must stay unchanged", ax.tag)
				}
				spec := fs.rasterSpecs.get(gA.Face)
				if spec == nil || !spec.hasFvar || spec.variable {
					t.Fatalf("axis %s spec=%+v, want hasFvar=true variable=false", ax.tag, spec)
				}

				mA, _, _ := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gA.Face, Glyph: gA.ID, Size: 16})
				mC, _, _ := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gC.Face, Glyph: gC.ID, Size: 16})
				if !bytes.Equal(mA.Pix, mC.Pix) {
					t.Fatalf("axis %s overlap mask did not match single-contour union truth", ax.tag)
				}
				for y := range 8 {
					if got := mA.AlphaAt(0, y).A; got != 128 {
						t.Fatalf("axis %s edge (0,%d) = %d, want 128", ax.tag, y, got)
					}
				}
			})
		}
	})

	t.Run("static_font_keeps_vector_path", func(t *testing.T) {
		fs, rast := newPureCPUFS(t)
		const fam = "StaticOverlap"
		data := buildSyntheticOverlapTTF(fam, nil, nil)
		if _, err := fs.RegisterFont(data); err != nil {
			t.Fatalf("RegisterFont: %v", err)
		}
		st := Style{Size: 16, Family: fam, Weight: WeightRegular}
		gA := layoutSingleGlyph(t, fs, "A", st)

		spec := fs.rasterSpecs.get(gA.Face)
		if spec == nil || spec.hasFvar || spec.variable {
			t.Fatalf("static spec=%+v, want hasFvar=false variable=false", spec)
		}
		m, _, _ := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gA.Face, Glyph: gA.ID, Size: 16})

		// Static font must stay on x/image/vector (whose signed-area accumulation
		// doubles the overlapping 50% left edge at rows y=2..5 to 255).
		face := spec.newFace()
		outline, ok := face.GlyphDataOutline(font.GID(gA.ID))
		if !ok {
			t.Fatal("missing static outline")
		}
		s := float32(16.0 / spec.upem)
		pt := func(p ot.SegmentPoint) (float32, float32) { return p.X * s, -p.Y*s + 8 }
		wantVec := rasterizeOutlineVector(8, 8, outline.Segments, pt)
		if !bytes.Equal(m.Pix, wantVec.Pix) {
			t.Fatal("static font did not match x/image/vector output byte-for-byte")
		}
		if got := m.AlphaAt(0, 3).A; got != 255 {
			t.Fatalf("static overlap fixture sanity check: vector edge (0,3) = %d, want 255", got)
		}

		// Explicitly registered Go Regular is also static (hasFvar=false).
		goFams, err := fs.RegisterFont(goregular.TTF)
		if err != nil || len(goFams) == 0 {
			t.Fatalf("RegisterFont(goregular): %v", err)
		}
		gGo := layoutSingleGlyph(t, fs, "A", Style{Size: 16, Family: FormatFamilies(goFams...)})
		goSpec := fs.rasterSpecs.get(gGo.Face)
		if goSpec == nil || goSpec.hasFvar || goSpec.variable {
			t.Fatalf("Go Regular spec=%+v, want static", goSpec)
		}
	})

	t.Run("all_parse_paths_preserve_fvar", func(t *testing.T) {
		wdthFvar := buildSingleAxisFvarTable("wdth", 75, 100, 125)

		// 1. RegisterFontFS (io.ReaderAt -> readSourceLocked -> parsedFont.hasFvar).
		fsMem, rastMem := newPureCPUFS(t)
		ttfFS := buildSyntheticOverlapTTF("OverlapFS", wdthFvar, nil)
		fsys := fstest.MapFS{"overlap.ttf": &fstest.MapFile{Data: ttfFS}}
		if _, err := fsMem.RegisterFontFS(fsys, "*.ttf"); err != nil {
			t.Fatalf("RegisterFontFS: %v", err)
		}
		gFS := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "OverlapFS"})
		if sp := fsMem.rasterSpecs.get(gFS.Face); sp == nil || !sp.hasFvar {
			t.Fatalf("RegisterFontFS spec=%+v, want hasFvar=true", sp)
		}
		mFS, _, _ := assertFaceRasterizesIdentically(t, fsMem, rastMem, scene.GlyphKey{Face: gFS.Face, Glyph: gFS.ID, Size: 16})
		if got := mFS.AlphaAt(0, 3).A; got != 128 {
			t.Fatalf("RegisterFontFS overlap edge = %d, want 128", got)
		}

		// 2. WOFF 1.0 container (parseNonSFNT -> loaderHasValidFvar): both variable and static.
		woffBytes := buildTestWOFF1(t, buildSyntheticOverlapTTF("OverlapWOFF", wdthFvar, nil))
		if _, err := fsMem.RegisterFont(woffBytes); err != nil {
			t.Fatalf("RegisterFont(WOFF): %v", err)
		}
		gWoff := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "OverlapWOFF"})
		if sp := fsMem.rasterSpecs.get(gWoff.Face); sp == nil || !sp.hasFvar {
			t.Fatalf("WOFF spec=%+v, want hasFvar=true", sp)
		}
		mWoff, _, _ := assertFaceRasterizesIdentically(t, fsMem, rastMem, scene.GlyphKey{Face: gWoff.Face, Glyph: gWoff.ID, Size: 16})
		if got := mWoff.AlphaAt(0, 3).A; got != 128 {
			t.Fatalf("WOFF overlap edge = %d, want 128", got)
		}
		staticWoffBytes := buildTestWOFF1(t, buildSyntheticOverlapTTF("StaticWOFF", nil, nil))
		if _, err := fsMem.RegisterFont(staticWoffBytes); err != nil {
			t.Fatalf("RegisterFont(static WOFF): %v", err)
		}
		gStaticWoff := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "StaticWOFF"})
		if sp := fsMem.rasterSpecs.get(gStaticWoff.Face); sp == nil || sp.hasFvar {
			t.Fatalf("static WOFF spec=%+v, want hasFvar=false", sp)
		}

		// 3. ShapingResource filtered SFNT path (STAT table triggers non-fast SFNT path
		// with tagFvar preloaded into shapingResource).
		statStub := make([]byte, 20)
		binary.BigEndian.PutUint16(statStub[0:], 1)
		ttfStat := buildSyntheticOverlapTTF("OverlapStat", wdthFvar, map[string][]byte{"STAT": statStub})
		if _, err := fsMem.RegisterFont(ttfStat); err != nil {
			t.Fatalf("RegisterFont(STAT): %v", err)
		}
		gStat := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "OverlapStat"})
		if sp := fsMem.rasterSpecs.get(gStat.Face); sp == nil || !sp.hasFvar {
			t.Fatalf("STAT-filtered SFNT spec=%+v, want hasFvar=true", sp)
		}
		mStat, _, _ := assertFaceRasterizesIdentically(t, fsMem, rastMem, scene.GlyphKey{Face: gStat.Face, Glyph: gStat.ID, Size: 16})
		if got := mStat.AlphaAt(0, 3).A; got != 128 {
			t.Fatalf("STAT-filtered overlap edge = %d, want 128", got)
		}

		// 4. Direct on-disk SFNT face (parseSFNTFile) and anonymous memory face (path == "").
		diskPath := filepath.Join(t.TempDir(), "overlap-disk.ttf")
		if err := os.WriteFile(diskPath, ttfFS, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		fsMem.mu.Lock()
		diskRec := fsMem.register(&faceRec{family: "DiskVar", weight: WeightRegular, path: diskPath})
		anonRec := fsMem.register(&faceRec{family: "AnonVar", weight: WeightRegular, data: ttfFS})
		fsMem.load(diskRec)
		fsMem.load(anonRec)
		fsMem.mu.Unlock()
		for _, pair := range []struct {
			name string
			rec  *faceRec
		}{{"disk", diskRec}, {"anonymous", anonRec}} {
			sp := fsMem.rasterSpecs.get(pair.rec.id)
			if sp == nil || !sp.hasFvar {
				t.Fatalf("%s face spec=%+v, want hasFvar=true", pair.name, sp)
			}
			m, _, _ := assertFaceRasterizesIdentically(t, fsMem, rastMem, scene.GlyphKey{Face: pair.rec.id, Glyph: 2, Size: 16})
			if got := m.AlphaAt(0, 3).A; got != 128 {
				t.Fatalf("%s face overlap edge = %d, want 128", pair.name, got)
			}
		}

		// 5. Malformed and zero-axis fvar tables do not enable hasFvar.
		zeroAxisFvar := make([]byte, 16)
		binary.BigEndian.PutUint16(zeroAxisFvar[0:], 1)
		binary.BigEndian.PutUint16(zeroAxisFvar[4:], 16)
		binary.BigEndian.PutUint16(zeroAxisFvar[6:], 2)
		binary.BigEndian.PutUint16(zeroAxisFvar[10:], 20)
		for _, bad := range []struct {
			name string
			fvar []byte
		}{
			{"truncated_fvar", []byte{0, 1, 0, 0}},
			{"zero_axis_fvar", zeroAxisFvar},
		} {
			ttfBad := buildSyntheticOverlapTTF("BadFvar_"+bad.name, bad.fvar, nil)
			if _, err := fsMem.RegisterFont(ttfBad); err != nil {
				t.Fatalf("RegisterFont(%s): %v", bad.name, err)
			}
			gBad := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "BadFvar_" + bad.name})
			if sp := fsMem.rasterSpecs.get(gBad.Face); sp == nil || sp.hasFvar {
				t.Fatalf("%s spec=%+v, want hasFvar=false", bad.name, sp)
			}
			// WOFF without valid fvar also yields hasFvar=false.
			woffBad := buildTestWOFF1(t, buildSyntheticOverlapTTF("BadWoff_"+bad.name, bad.fvar, nil))
			if _, err := fsMem.RegisterFont(woffBad); err != nil {
				t.Fatalf("RegisterFont(WOFF %s): %v", bad.name, err)
			}
			gWoffBad := layoutSingleGlyph(t, fsMem, "A", Style{Size: 16, Family: "BadWoff_" + bad.name})
			if sp := fsMem.rasterSpecs.get(gWoffBad.Face); sp == nil || sp.hasFvar {
				t.Fatalf("WOFF %s spec=%+v, want hasFvar=false", bad.name, sp)
			}
		}
		if hasValidFvarTable([]byte{0, 1}) {
			t.Fatal("hasValidFvarTable accepted short slice")
		}
	})

	t.Run("variable_synthetic_bold_and_large_grid", func(t *testing.T) {
		fs, rast := newPureCPUFS(t)
		const famWdth = "OverlapWdthBold"
		const famNarrowWght = "OverlapNarrowWghtBold"
		if _, err := fs.RegisterFont(buildSyntheticOverlapTTF(famWdth, buildSingleAxisFvarTable("wdth", 75, 100, 125), nil)); err != nil {
			t.Fatalf("RegisterFont(wdth): %v", err)
		}
		if _, err := fs.RegisterFont(buildSyntheticOverlapTTF(famNarrowWght, buildFvarTable(300, 400, 500, 0, 0, 0), nil)); err != nil {
			t.Fatalf("RegisterFont(narrow wght): %v", err)
		}

		// Both wdth-only and narrow-wght variable fonts synthesize bold at WeightBold
		// and must combine union fill + SrcOver stroke identically to the single-contour truth.
		for _, fam := range []string{famWdth, famNarrowWght} {
			for _, sz := range []float32{16, 32} {
				st := Style{Size: sz, Family: fam, Weight: WeightBold}
				gA := layoutSingleGlyph(t, fs, "A", st)
				gC := layoutSingleGlyph(t, fs, "C", st)
				spec := fs.rasterSpecs.get(gA.Face)
				if spec == nil || !spec.hasFvar || !spec.syntheticBold {
					t.Fatalf("%s size=%v spec=%+v, want hasFvar=true syntheticBold=true", fam, sz, spec)
				}
				mA, oxA, oyA := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gA.Face, Glyph: gA.ID, Size: sz})
				mC, oxC, oyC := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gC.Face, Glyph: gC.ID, Size: sz})

				// Verify against explicit union fill + SrcOver stroke reference.
				face := spec.newFace()
				gidA := font.GID(gA.ID)
				ext, ok := face.GlyphExtents(gidA)
				if !ok {
					t.Fatalf("%s missing extents", fam)
				}
				b, ok := glyphBoxFromExtents(ext, spec.upem, false, true, float64(sz), 0)
				if !ok || oxA != b.x0 || oyA != b.y0 {
					t.Fatalf("%s box mismatch: got (%d,%d) want (%d,%d)", fam, oxA, oyA, b.x0, b.y0)
				}
				outline, ok := face.GlyphDataOutline(gidA)
				if !ok {
					t.Fatalf("%s missing outline", fam)
				}
				s := float32(float64(sz) / spec.upem)
				pt := func(p ot.SegmentPoint) (float32, float32) { return p.X*s - float32(b.x0), -p.Y*s - float32(b.y0) }
				p := buildOutlinePath(outline.Segments, pt)
				refFill := rasterizeOutlineUnion(mA.Rect.Dx(), mA.Rect.Dy(), &p)
				refStroke := referenceSyntheticBoldStrokeMask(mA.Rect, outline.Segments, pt, float64(sz))
				for i, got := range mA.Pix {
					want := expectedSrcOverAlpha(refFill.Pix[i], refStroke.Pix[i])
					if got != want {
						t.Fatalf("%s size=%v pixel %d = %d, want %d (fill=%d stroke=%d)", fam, sz, i, got, want, refFill.Pix[i], refStroke.Pix[i])
					}
				}
				// Interior of overlap region must remain opaque and bounds must match C.
				if oxA != oxC || oyA != oyC || mA.Rect != mC.Rect {
					t.Fatalf("%s size=%v bold bounds mismatch: A=(%d,%d %v) C=(%d,%d %v)", fam, sz, oxA, oyA, mA.Rect, oxC, oyC, mC.Rect)
				}
			}
		}

		// Large-size glyph rasterization across paint's 128-pixel grid threshold:
		//   size=256 -> 120x128 (<= 128 direct path)
		//   size=272 -> 128x136 (h > 128 grid path)
		//   size=304 -> 143x152 (w > 128 && h > 128 grid path, exact 50% left edge)
		for _, tc := range []struct {
			size         float32
			wantW, wantH int
			halfEdge     bool
		}{
			{size: 256, wantW: 120, wantH: 128, halfEdge: false},
			{size: 272, wantW: 128, wantH: 136, halfEdge: true},
			{size: 304, wantW: 143, wantH: 152, halfEdge: true},
		} {
			st := Style{Size: tc.size, Family: famWdth, Weight: WeightRegular}
			gA := layoutSingleGlyph(t, fs, "A", st)
			gC := layoutSingleGlyph(t, fs, "C", st)
			mA, oxA, oyA := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gA.Face, Glyph: gA.ID, Size: tc.size})
			mC, oxC, oyC := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gC.Face, Glyph: gC.ID, Size: tc.size})
			if mA.Rect.Dx() != tc.wantW || mA.Rect.Dy() != tc.wantH {
				t.Fatalf("size=%v dims = %dx%d, want %dx%d", tc.size, mA.Rect.Dx(), mA.Rect.Dy(), tc.wantW, tc.wantH)
			}
			if oxA != oxC || oyA != oyC || mA.Rect != mC.Rect || !bytes.Equal(mA.Pix, mC.Pix) {
				t.Fatalf("size=%v large overlap mask diverged from single-contour union truth", tc.size)
			}
			if tc.halfEdge {
				for y := range tc.wantH {
					if got := mA.AlphaAt(0, y).A; got != 128 {
						t.Fatalf("size=%v large grid left 50%% edge at (0,%d) = %d, want 128", tc.size, y, got)
					}
				}
			}
		}
	})

	t.Run("empty_degenerate_and_oversized_outlines", func(t *testing.T) {
		fs, rast := newPureCPUFS(t)
		const fam = "OverlapEdgeCases"
		if _, err := fs.RegisterFont(buildSyntheticOverlapTTF(fam, buildSingleAxisFvarTable("wdth", 75, 100, 125), nil)); err != nil {
			t.Fatalf("RegisterFont: %v", err)
		}

		// Empty space glyph returns ok=false.
		gSpace := layoutSingleGlyph(t, fs, " ", Style{Size: 16, Family: fam})
		if m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: gSpace.Face, Glyph: gSpace.ID, Size: 16}); ok || m != nil {
			t.Fatalf("empty space glyph returned (%v, %v), want nil/false", m, ok)
		}

		// Degenerate 2-point contour ('D'): zero interior area produces an all-zero
		// mask without panicking, and synthetic bold still strokes the segment.
		gDeg := layoutSingleGlyph(t, fs, "D", Style{Size: 16, Family: fam})
		mDeg, _, _ := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gDeg.Face, Glyph: gDeg.ID, Size: 16})
		if slices.ContainsFunc(mDeg.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatal("degenerate 2-point contour unexpectedly produced non-zero fill alpha")
		}
		gDegBold := layoutSingleGlyph(t, fs, "D", Style{Size: 24, Family: fam, Weight: WeightBold})
		mDegBold, _, _ := assertFaceRasterizesIdentically(t, fs, rast, scene.GlyphKey{Face: gDegBold.Face, Glyph: gDegBold.ID, Size: 24})
		if !slices.ContainsFunc(mDegBold.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatal("degenerate 2-point contour with syntheticBold should still stroke visibly")
		}

		// Oversized glyph (> maxMask = 4096) returns ok=false cleanly.
		gTall := layoutSingleGlyph(t, fs, "F", Style{Size: 16, Family: fam})
		if m, _, _, ok := rast.RasterizeGlyph(scene.GlyphKey{Face: gTall.Face, Glyph: gTall.ID, Size: 4096}); ok || m != nil {
			var bounds image.Rectangle
			if m != nil {
				bounds = m.Rect
			}
			t.Fatalf("oversized glyph returned (bounds=%v, ok=%v), want nil/false", bounds, ok)
		}

		// Direct coverage of MoveTo-only, NaN coordinates, and cubic segments in buildOutlinePath / rasterizeOutlineUnion.
		idPt := func(p ot.SegmentPoint) (float32, float32) { return p.X, p.Y }
		moveOnly := buildOutlinePath([]ot.Segment{
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 1, Y: 1}}},
		}, idPt)
		if m := rasterizeOutlineUnion(4, 4, &moveOnly); m == nil || m.Rect != image.Rect(0, 0, 4, 4) || slices.ContainsFunc(m.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatalf("move-only path produced unexpected mask: %+v", m)
		}

		nanPath := buildOutlinePath([]ot.Segment{
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: float32(math.NaN()), Y: 0}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 0}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 4}}},
		}, idPt)
		if m := rasterizeOutlineUnion(4, 4, &nanPath); m == nil || slices.ContainsFunc(m.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatalf("NaN path produced unexpected mask: %+v", m)
		}

		// Two-point line path produces a 2-vertex contour skipped by paint.FillShape (Polygons() == 0).
		lineOnly := buildOutlinePath([]ot.Segment{
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 0, Y: 0}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 4}}},
		}, idPt)
		if m := rasterizeOutlineUnion(4, 4, &lineOnly); m == nil || m.Rect != image.Rect(0, 0, 4, 4) || slices.ContainsFunc(m.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatalf("two-point line path produced unexpected mask: %+v", m)
		}

		// Cubic closed shape overlapping itself must fill cleanly via union path.
		cubicSegs := []ot.Segment{
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 0.5, Y: 0}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 0.5, Y: 8}}},
			{Op: ot.SegmentOpCubeTo, Args: [3]ot.SegmentPoint{{X: 8, Y: 8}, {X: 8, Y: 0}, {X: 0.5, Y: 0}}},
			{Op: ot.SegmentOpMoveTo, Args: [3]ot.SegmentPoint{{X: 0.5, Y: 2}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 0.5, Y: 6}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 6}}},
			{Op: ot.SegmentOpLineTo, Args: [3]ot.SegmentPoint{{X: 4, Y: 2}}},
		}
		cubicPath := buildOutlinePath(cubicSegs, idPt)
		mCubic := rasterizeOutlineUnion(8, 8, &cubicPath)
		if mCubic == nil || mCubic.AlphaAt(0, 4).A != 128 {
			t.Fatalf("cubic overlap edge (0,4) = %v, want 128", mCubic.AlphaAt(0, 4).A)
		}

		// Verify outlinePathCaps matches actual command count for all segment ops.
		vCap, _ := outlinePathCaps(cubicSegs)
		if cubicPath.CommandCount() != vCap {
			t.Fatalf("cubicPath.CommandCount() = %d, want exact cap %d", cubicPath.CommandCount(), vCap)
		}
		var emptyPaint paint.Path
		if m := rasterizeOutlineUnion(4, 4, &emptyPaint); m == nil || slices.ContainsFunc(m.Pix, func(v byte) bool { return v != 0 }) {
			t.Fatalf("empty paint.Path produced unexpected mask: %+v", m)
		}
	})
}

func BenchmarkRasterizeGlyph(b *testing.B) {
	fs, rast := newPureCPUFS(b)

	// Pair 1: synthetic overlapping glyph (static vs variable fvar).
	staticSynth := buildSyntheticOverlapTTF("BenchStaticSynth", nil, nil)
	varSynth := buildSyntheticOverlapTTF("BenchVarSynth", buildSingleAxisFvarTable("wdth", 75, 100, 125), nil)
	if _, err := fs.RegisterFont(staticSynth); err != nil {
		b.Fatal(err)
	}
	if _, err := fs.RegisterFont(varSynth); err != nil {
		b.Fatal(err)
	}

	// Pair 2: real-world complex outline (Go Regular vs same outlines with fvar added).
	goStatic := cloneSFNTWithOverrides(b, goregular.TTF, fontOverride{name16: "BenchGoStatic"})
	goVar := cloneSFNTWithOverrides(b, goregular.TTF, fontOverride{
		name16:    "BenchGoVar",
		extraTabs: map[string][]byte{"fvar": buildSingleAxisFvarTable("wdth", 75, 100, 125)},
	})
	if _, err := fs.RegisterFont(goStatic); err != nil {
		b.Fatal(err)
	}
	if _, err := fs.RegisterFont(goVar); err != nil {
		b.Fatal(err)
	}

	cases := []struct {
		name   string
		family string
		ch     string
		size   float32
	}{
		{"StaticVector_OverlapRect_16px", "BenchStaticSynth", "A", 16},
		{"VariableUnion_OverlapRect_16px", "BenchVarSynth", "A", 16},
		{"StaticVector_OverlapRect_304px", "BenchStaticSynth", "A", 304},
		{"VariableUnion_OverlapRect_304px", "BenchVarSynth", "A", 304},
		{"StaticVector_GoRegular_A_16px", "BenchGoStatic", "A", 16},
		{"VariableUnion_GoRegular_A_16px", "BenchGoVar", "A", 16},
		{"StaticVector_GoRegular_At_32px", "BenchGoStatic", "@", 32},
		{"VariableUnion_GoRegular_At_32px", "BenchGoVar", "@", 32},
	}

	for _, tc := range cases {
		g := layoutSingleGlyph(b, fs, tc.ch, Style{Size: tc.size, Family: tc.family})
		key := scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: tc.size}
		if _, _, _, ok := rast.RasterizeGlyph(key); !ok {
			b.Fatalf("%s warmup rasterization failed", tc.name)
		}
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				m, _, _, ok := rast.RasterizeGlyph(key)
				if !ok || m == nil {
					b.Fatal("rasterization failed")
				}
			}
		})
	}
}
