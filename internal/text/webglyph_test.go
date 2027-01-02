package text

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/go-text/typesetting/font"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/webglyph"
)

type fakeWebGlyphProvider struct {
	fn    func(webglyph.Request) webglyph.Result
	calls atomic.Int64
}

func (p *fakeWebGlyphProvider) Rasterize(req webglyph.Request) webglyph.Result {
	p.calls.Add(1)
	return p.fn(req)
}

type uncomparableWebProvider struct {
	tag  []byte
	fill byte
}

func (p uncomparableWebProvider) Rasterize(req webglyph.Request) webglyph.Result {
	return makeMonoResult(2, 2, p.fill, 1, 2, 4, len(req.ClusterStarts))
}

type mapWebProvider map[string]byte

func (p mapWebProvider) Rasterize(req webglyph.Request) webglyph.Result {
	return makeMonoResult(2, 2, p["fill"], 1, 2, 4, len(req.ClusterStarts))
}

func setWebGlyphBudgetForTest(fs *FontSystem, budget, maxEntries int) {
	s := fs.webGlyph
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bitmapBudget = budget
	if budget <= 0 {
		s.bitmaps.clear()
		return
	}
	s.bitmaps = newByteLRU[webBitmapKey, webBitmapVal](maxEntries, maxEntries, 0, budget, budget, budget)
}

func makeWebRequest(text string, size float32) webglyph.Request {
	starts := make([]uint32, 0, len(text))
	for i := range text {
		starts = append(starts, uint32(i))
	}
	return webglyph.Request{
		Style: webglyph.Style{
			FontStack: []string{"system-ui"},
			SizePx:    size,
			Weight:    400,
			Lang:      "zh-CN",
			DPR:       2,
		},
		Text:          text,
		ClusterStarts: starts,
	}
}

func makeColorWebRequest(text string, size float32) webglyph.Request {
	req := makeWebRequest(text, size)
	req.ColorMode = webglyph.ColorModeColor
	return req
}

func makeMonoResult(w, h int, fill byte, bx, by, adv float32, clusters int) webglyph.Result {
	pix := bytes.Repeat([]byte{fill}, w*h)
	prefixes := make([]float32, clusters+1)
	for i := 1; i <= clusters; i++ {
		prefixes[i] = adv * float32(i) / float32(clusters)
	}
	prefixes[clusters] = adv
	return webglyph.Result{
		Pixels:          pix,
		Width:           w,
		Height:          h,
		BearingX:        bx,
		BearingY:        by,
		Ascent:          by,
		Descent:         4,
		Advance:         adv,
		ClusterPrefixes: prefixes,
		Color:           false,
		Status:          webglyph.StatusReady,
	}
}

func makeColorResult(w, h int, fill [4]byte, bx, by, adv float32, clusters int) webglyph.Result {
	pix := make([]byte, w*h*4)
	for i := 0; i < len(pix); i += 4 {
		copy(pix[i:i+4], fill[:])
	}
	prefixes := make([]float32, clusters+1)
	for i := 1; i <= clusters; i++ {
		prefixes[i] = adv * float32(i) / float32(clusters)
	}
	prefixes[clusters] = adv
	return webglyph.Result{
		Pixels:          pix,
		Width:           w,
		Height:          h,
		BearingX:        bx,
		BearingY:        by,
		Ascent:          by,
		Descent:         4,
		Advance:         adv,
		ClusterPrefixes: prefixes,
		Color:           true,
		Status:          webglyph.StatusReady,
	}
}

func TestWebGlyphDualChannelsAndIsolation(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	if fs.WebGlyphProvider() != nil {
		t.Fatal("expected nil default provider")
	}

	var returnedPix []byte
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if req.Text == "😀" {
				r := makeColorResult(3, 4, [4]byte{10, 20, 30, 255}, 1, 3, 12, len(req.ClusterStarts))
				returnedPix = r.Pixels
				return r
			}
			r := makeMonoResult(4, 5, 0x7a, 2, 4, 9, len(req.ClusterStarts))
			returnedPix = r.Pixels
			return r
		},
	}

	gen0 := fs.Generation()
	sfntBefore := fs.sfntFaceCount
	fs.SetWebGlyphProvider(prov)
	if fs.WebGlyphProvider() != prov {
		t.Fatal("WebGlyphProvider did not return installed provider")
	}
	if fs.Generation() != gen0+1 {
		t.Fatalf("Generation = %d, want %d after setting provider", fs.Generation(), gen0+1)
	}

	monoReq := makeWebRequest("A", 16)
	colorReq := webglyph.Request{
		Style:         monoReq.Style,
		Text:          "😀",
		ClusterStarts: []uint32{0},
		ColorMode:     webglyph.ColorModeColor,
	}

	genAfterSet := fs.Generation()
	monoEntry, monoRes := fs.ResolveWebGlyph(monoReq)
	if monoRes.Status != webglyph.StatusReady || monoEntry.Face == 0 || monoEntry.Glyph != 1 || monoEntry.Color {
		t.Fatalf("mono ResolveWebGlyph = (%+v, %+v)", monoEntry, monoRes)
	}
	// Allocating a web glyph epoch must not trigger whole-repo layout cache invalidation.
	if fs.Generation() != genAfterSet {
		t.Fatalf("epoch allocation unexpectedly changed Generation: got %d want %d", fs.Generation(), genAfterSet)
	}
	if fs.sfntFaceCount != sfntBefore {
		t.Fatalf("web glyph epoch mutated sfntFaceCount: got %d want %d", fs.sfntFaceCount, sfntBefore)
	}
	// Mutating caller/provider buffers must not corrupt archived descriptor or cached bitmap.
	returnedPix[0] = 0xff
	monoReq.Style.FontStack[0] = "mutated"
	monoReq.ClusterStarts[0] = 99
	monoRes.ClusterPrefixes[1] = 999

	colorEntry, colorRes := fs.ResolveWebGlyph(colorReq)
	if colorRes.Status != webglyph.StatusReady || colorEntry.Face == 0 || colorEntry.Face == monoEntry.Face || colorEntry.Glyph != 1 || !colorEntry.Color {
		t.Fatalf("color ResolveWebGlyph = (%+v, %+v), monoEntry=%+v", colorEntry, colorRes, monoEntry)
	}
	if fs.Generation() != genAfterSet {
		t.Fatalf("color epoch allocation unexpectedly changed Generation: got %d want %d", fs.Generation(), genAfterSet)
	}
	if fs.ColorFormat(monoEntry.Face) != NoColor || fs.IsColorFace(monoEntry.Face) {
		t.Fatalf("mono face color format mismatch: %v", fs.ColorFormat(monoEntry.Face))
	}
	if fs.ColorFormat(colorEntry.Face) != ColorBitmap || !fs.IsColorFace(colorEntry.Face) {
		t.Fatalf("color face color format mismatch: %v", fs.ColorFormat(colorEntry.Face))
	}
	if fs.GlyphToneBuckets(monoEntry.Face) || fs.GlyphToneBuckets(colorEntry.Face) {
		t.Fatal("web glyph faces must not enable tone buckets")
	}

	// Channel isolation.
	if _, ok := fs.ColorGlyph(monoEntry.Face, monoEntry.Glyph, 16); ok {
		t.Fatal("mono face must not resolve via ColorGlyph")
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: colorEntry.Face, Glyph: colorEntry.Glyph, Size: 16}); ok {
		t.Fatal("color face must not resolve via RasterizeGlyph")
	}

	// Cached hit returns identical ID and skips provider.
	callsBefore := prov.calls.Load()
	againEntry, againRes := fs.ResolveWebGlyph(makeWebRequest("A", 16))
	if againEntry != monoEntry || againRes.Status != webglyph.StatusReady || againRes.ClusterPrefixes[1] != 9 {
		t.Fatalf("cached mono resolve mismatch: (%+v, %+v)", againEntry, againRes)
	}
	if prov.calls.Load() != callsBefore {
		t.Fatal("cached ResolveWebGlyph unexpectedly invoked provider")
	}

	// Ink bounds match rasterized masks and color bitmaps exactly.
	x0, y0, x1, y1, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: monoEntry.Face, Glyph: monoEntry.Glyph, Size: 16})
	if !ok || x0 != 2 || y0 != -4 || x1 != 6 || y1 != 1 {
		t.Fatalf("mono GlyphInkBounds = (%d,%d,%d,%d,%v), want (2,-4,6,1,true)", x0, y0, x1, y1, ok)
	}
	mask, ox, oy, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: monoEntry.Face, Glyph: monoEntry.Glyph, Size: 16})
	if !ok || ox != 2 || oy != -4 || mask.Bounds().Dx() != 4 || mask.Bounds().Dy() != 5 || mask.Pix[0] != 0x7a {
		t.Fatalf("mono RasterizeGlyph mismatch: ok=%v ox=%d oy=%d pix0=%x", ok, ox, oy, mask.Pix[0])
	}

	cg, ok := fs.ColorGlyph(colorEntry.Face, colorEntry.Glyph, 16)
	if !ok || cg.X != 1 || cg.Y != -3 || cg.W != 3 || cg.H != 4 || cg.Key>>63 != 1 {
		t.Fatalf("ColorGlyph mismatch: ok=%v cg=%+v", ok, cg)
	}
	if !bytes.Equal(cg.Image.Pix[:4], []byte{10, 20, 30, 255}) {
		t.Fatalf("ColorGlyph pixel mismatch: %v", cg.Image.Pix[:4])
	}
	cx0, cy0, cx1, cy1, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: colorEntry.Face, Glyph: colorEntry.Glyph, Size: 16})
	if !ok || cx0 != 1 || cy0 != -3 || cx1 != 4 || cy1 != 1 {
		t.Fatalf("color GlyphInkBounds = (%d,%d,%d,%d,%v), want (1,-3,4,1,true)", cx0, cy0, cx1, cy1, ok)
	}

	// Exercise Italic, RightToLeft, and DPR=-0.0/+0.0 canonicalization.
	styledReq := makeWebRequest("A", 16)
	styledReq.Style.Italic = true
	styledReq.Style.DPR = float32(math.Copysign(0, -1))
	styledReq.RightToLeft = true
	styledEntry, styledRes := fs.ResolveWebGlyph(styledReq)
	if styledRes.Status != webglyph.StatusReady || styledEntry == monoEntry {
		t.Fatalf("styled mono resolve = (%+v, %+v), want distinct entry from %+v", styledEntry, styledRes, monoEntry)
	}
	callsBefore = prov.calls.Load()
	posZeroReq := styledReq
	posZeroReq.Style.DPR = 0
	posZeroEntry, posZeroRes := fs.ResolveWebGlyph(posZeroReq)
	if posZeroEntry != styledEntry || posZeroRes.Status != webglyph.StatusReady || prov.calls.Load() != callsBefore {
		t.Fatalf("DPR -0.0 and +0.0 did not coalesce: (%+v, %+v) vs %+v", posZeroEntry, posZeroRes, styledEntry)
	}

	// Invalid lookups fail cleanly.
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: monoEntry.Face, Glyph: 0, Size: 16}); ok {
		t.Fatal("gid 0 must fail GlyphInkBounds")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: monoEntry.Face, Glyph: styledEntry.Glyph + 1, Size: 16}); ok {
		t.Fatal("unallocated gid must fail GlyphInkBounds")
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: monoEntry.Face, Glyph: webGlyphMaxGID + 1, Size: 16}); ok {
		t.Fatal("gid above 0xFFFE must fail RasterizeGlyph")
	}
}

func TestWebGlyphColorModeKeyIsolation(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	prov := &fakeWebGlyphProvider{fn: func(req webglyph.Request) webglyph.Result {
		if req.ColorMode == webglyph.ColorModeColor {
			return makeColorResult(2, 3, [4]byte{1, 2, 3, 255}, 0, 2, 5, len(req.ClusterStarts))
		}
		return makeMonoResult(2, 3, 0x44, 0, 2, 5, len(req.ClusterStarts))
	}}
	fs.SetWebGlyphProvider(prov)

	monoEntry, monoRes := fs.ResolveWebGlyph(makeWebRequest("same", 16))
	colorEntry, colorRes := fs.ResolveWebGlyph(makeColorWebRequest("same", 16))
	if monoRes.Status != webglyph.StatusReady || colorRes.Status != webglyph.StatusReady {
		t.Fatalf("mode resolve failed: mono=%+v color=%+v", monoRes, colorRes)
	}
	if monoEntry.Face == colorEntry.Face || monoEntry.Color || !colorEntry.Color {
		t.Fatalf("ColorMode requests shared an epoch: mono=%+v color=%+v", monoEntry, colorEntry)
	}
	if prov.calls.Load() != 2 {
		t.Fatalf("provider calls = %d, want 2 for isolated mode keys", prov.calls.Load())
	}
}

func TestWebGlyphSizeContract(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if req.Text == "😀" {
				return makeColorResult(4, 5, [4]byte{1, 2, 3, 255}, 1, 3, 10, len(req.ClusterStarts))
			}
			return makeMonoResult(4, 5, 0x66, 2, 4, 9, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)

	const baseMono float32 = 19.25
	mEntry, mRes := fs.ResolveWebGlyph(makeWebRequest("A", baseMono))
	if mRes.Status != webglyph.StatusReady {
		t.Fatalf("mono resolve failed: %+v", mRes)
	}
	// DPR round-trip 1-2 ULP drift on the 1/64 px grid must still hit monochrome paths.
	gr := fs.NewGlyphRasterizer()
	defer gr.Close()
	sizes := []float32{
		baseMono,
		math.Nextafter32(baseMono, 20),
		math.Nextafter32(baseMono, 19),
	}
	for _, dpr := range []float32{1.25, 1.5, 1.75, 3} {
		sizes = append(sizes, (baseMono/dpr)*dpr)
	}
	for _, sz := range sizes {
		key := scene.GlyphKey{Face: mEntry.Face, Glyph: mEntry.Glyph, Size: sz}
		if _, _, _, _, ok := fs.GlyphInkBounds(key); !ok {
			t.Fatalf("mono GlyphInkBounds rejected ULP-equivalent size %.9g (base %.9g)", sz, baseMono)
		}
		if _, _, _, ok := fs.RasterizeGlyph(key); !ok {
			t.Fatalf("mono RasterizeGlyph rejected ULP-equivalent size %.9g (base %.9g)", sz, baseMono)
		}
		if _, _, _, ok := gr.RasterizeGlyph(key); !ok {
			t.Fatalf("GlyphRasterizer rejected ULP-equivalent size %.9g (base %.9g)", sz, baseMono)
		}
	}
	// Truly different size must fail closed for monochrome web faces.
	mismatchKey := scene.GlyphKey{Face: mEntry.Face, Glyph: mEntry.Glyph, Size: 24}
	if _, _, _, _, ok := fs.GlyphInkBounds(mismatchKey); ok {
		t.Fatal("mono GlyphInkBounds must reject mismatched size 24")
	}
	if _, _, _, ok := fs.RasterizeGlyph(mismatchKey); ok {
		t.Fatal("mono RasterizeGlyph must reject mismatched size 24")
	}
	if _, _, _, ok := gr.RasterizeGlyph(mismatchKey); ok {
		t.Fatal("GlyphRasterizer must reject mismatched size 24")
	}

	// Color web faces scale proportionally and inkBounds must conservatively cover ColorGlyph.
	cEntry, cRes := fs.ResolveWebGlyph(webglyph.Request{
		Style:         webglyph.Style{SizePx: 16},
		Text:          "😀",
		ClusterStarts: []uint32{0},
		ColorMode:     webglyph.ColorModeColor,
	})
	if cRes.Status != webglyph.StatusReady {
		t.Fatalf("color resolve failed: %+v", cRes)
	}
	for _, sz := range []float32{10, 16, 24, 25.5} {
		cg, ok := fs.ColorGlyph(cEntry.Face, cEntry.Glyph, sz)
		if !ok {
			t.Fatalf("ColorGlyph failed at size %v", sz)
		}
		x0, y0, x1, y1, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: cEntry.Face, Glyph: cEntry.Glyph, Size: sz})
		if !ok {
			t.Fatalf("color GlyphInkBounds failed at size %v", sz)
		}
		if float32(x0) > cg.X || float32(y0) > cg.Y || float32(x1) < cg.X+cg.W || float32(y1) < cg.Y+cg.H {
			t.Fatalf("size %v inkBounds (%d,%d,%d,%d) does not cover ColorGlyph (%.4f,%.4f,%.4f,%.4f)",
				sz, x0, y0, x1, y1, cg.X, cg.Y, cg.X+cg.W, cg.Y+cg.H)
		}
	}

	// Extreme color scaling overflow guards and domain parity must fail closed cleanly.
	hugeExt := font.GlyphExtents{XBearing: 1e6, YBearing: 1e6, Width: 1024, Height: -1024}
	if _, _, _, _, _, _, _, _, ok := scaledColorRect(hugeExt, 1e-35, 4096); ok {
		t.Fatal("expected scaledColorRect float32 overflow guard to reject extreme scale")
	}
	if _, _, _, _, _, _, _, _, ok := scaledColorRect(font.GlyphExtents{XBearing: 1, Width: 1, Height: -1}, math.SmallestNonzeroFloat32, 4096); ok {
		t.Fatal("expected scaledColorRect scale guard to reject subnormal baseSize")
	}
	if _, _, _, _, _, _, _, _, ok := scaledColorRect(hugeExt, 0, 16); ok {
		t.Fatal("expected scaledColorRect to reject zero baseSize")
	}
	// Underflow to w==0 must be rejected consistently across rect, ColorGlyph, and inkBounds.
	tinyExt := font.GlyphExtents{Width: 1, Height: -1}
	if _, _, _, _, _, _, _, _, ok := scaledColorRect(tinyExt, 4096, math.SmallestNonzeroFloat32); ok {
		t.Fatal("expected scaledColorRect to reject underflowed zero width/height")
	}
	if _, _, _, _, ok := scaledColorInkBounds(hugeExt, 1, 4096); ok {
		t.Fatal("expected scaledColorInkBounds to reject coordinate exceeding MaxInt32")
	}
	if _, ok := buildWebColorGlyph(cEntry.Face, cEntry.Glyph, 4096, &webGlyphDesc{
		style: &webGlyphStyle{sizePx: 1}, width: 1024, height: 1024, bearingX: 1e6, bearingY: 1e6,
	}, nil); ok {
		t.Fatal("expected buildWebColorGlyph to share isSafeIntCoord domain with scaledColorInkBounds")
	}
	if _, _, _, _, ok := scaledColorInkBounds(hugeExt, 0, 16); ok {
		t.Fatal("expected scaledColorInkBounds to reject zero baseSize")
	}
	// Large coordinate 1 ULP endpoint rounding must be conservatively wrapped.
	ulpExt := font.GlyphExtents{XBearing: 1_000_000, YBearing: -1_000_000, Width: 2, Height: -2}
	ux0, uy0, ux1, uy1, ok := scaledColorInkBounds(ulpExt, 1, 25.5)
	if !ok || ux0 != 25_500_000 || uy0 != 25_500_000 || ux1 != 25_500_052 || uy1 != 25_500_052 {
		t.Fatalf("large color 1 ULP inkBounds = (%d,%d,%d,%d,%v), want (25500000,25500000,25500052,25500052,true)", ux0, uy0, ux1, uy1, ok)
	}
	// Sub-1/128 px SizePx aliases to normSize==0 and must be rejected by ResolveWebGlyph.
	if e, r := fs.ResolveWebGlyph(makeWebRequest("A", 1.0/256.0)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("normSize==0 request = (%+v, %+v), want StatusRejected", e, r)
	}
}

func TestWebGlyphEpochRolloverAndInkCache(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(1, 1, byte(len(req.Text)&0xff), 0, 1, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)
	// Raise per-epoch cap to the 16-bit hard limit to exercise 0xFFFE inkCache pages.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxGIDPerEpoch = webGlyphMaxGID
	fs.webGlyph.mu.Unlock()
	setWebGlyphBudgetForTest(fs, webGlyphBitmapEntryOverhead+8, 16)

	var firstEntry, lastInEpoch, rolledEntry WebGlyphEntry
	for i := 1; i <= webGlyphMaxGID+1; i++ {
		req := makeWebRequest(fmt.Sprintf("g%d", i), 12)
		entry, res := fs.ResolveWebGlyph(req)
		if res.Status != webglyph.StatusReady {
			t.Fatalf("i=%d ResolveWebGlyph status=%d", i, res.Status)
		}
		if i == 1 {
			firstEntry = entry
		}
		if i == webGlyphMaxGID {
			lastInEpoch = entry
		}
		if i == webGlyphMaxGID+1 {
			rolledEntry = entry
		}
	}

	if firstEntry.Glyph != 1 || lastInEpoch.Glyph != webGlyphMaxGID || firstEntry.Face != lastInEpoch.Face {
		t.Fatalf("epoch packing mismatch: first=%+v last=%+v", firstEntry, lastInEpoch)
	}
	if rolledEntry.Face <= firstEntry.Face || rolledEntry.Glyph != 1 {
		t.Fatalf("rollover mismatch: first=%+v rolled=%+v", firstEntry, rolledEntry)
	}

	// Verify inkCache holds gid 1 and 0xFFFE in epoch.ink, and GlyphRasterizer
	// takes the web fast path without growing r.states.
	ep := fs.rasterSpecs.get(firstEntry.Face).web
	fs.webGlyph.mu.Lock()
	e1 := ep.ink.get(font.GID(1))
	eMax := ep.ink.get(font.GID(webGlyphMaxGID))
	fs.webGlyph.mu.Unlock()
	if e1 == nil || !e1.cached || !e1.ok || eMax == nil || !eMax.cached || !eMax.ok {
		t.Fatalf("epoch inkCache miss: e1=%+v eMax=%+v", e1, eMax)
	}

	gr := fs.NewGlyphRasterizer()
	defer gr.Close()
	for _, gid := range []uint32{1, webGlyphMaxGID} {
		mask, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: firstEntry.Face, Glyph: gid, Size: 12})
		if !ok || mask == nil || mask.Bounds().Dx() != 1 {
			t.Fatalf("GlyphRasterizer failed for archived face=%d gid=%d", firstEntry.Face, gid)
		}
	}
	if len(gr.states) != 0 {
		t.Fatalf("GlyphRasterizer grew states to %d for web faces, want 0", len(gr.states))
	}

	// Verify color epoch seals at 0xFFFE and opens a new faceID.
	colorProv := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeColorResult(1, 1, [4]byte{1, 2, 3, 255}, 0, 1, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(colorProv)
	c1, _ := fs.ResolveWebGlyph(makeColorWebRequest("c1", 12))
	fs.webGlyph.mu.Lock()
	fs.webGlyph.active[webEpochBucket{channel: 1, sizeBand: 12}].nextGID = webGlyphMaxGID + 1
	fs.webGlyph.mu.Unlock()
	c2, c2Res := fs.ResolveWebGlyph(makeColorWebRequest("c2", 12))
	if c2Res.Status != webglyph.StatusReady || c2.Face <= c1.Face || c2.Glyph != 1 || !c2.Color {
		t.Fatalf("color rollover mismatch: c1=%+v c2=%+v res=%+v", c1, c2, c2Res)
	}
}

func TestWebGlyphBitmapLRUEvictionAndProviderSwitch(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	var mu sync.Mutex
	counts := map[string]int{}
	provA := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			mu.Lock()
			counts[req.Text]++
			mu.Unlock()
			switch req.Text {
			case "big":
				return makeMonoResult(10, 10, 0x55, 0, 10, 10, len(req.ClusterStarts)) // 100 B > 64 B pix cap
			case "c1", "c2":
				fill := [4]byte{1, 2, 3, 255}
				if req.Text == "c2" {
					fill = [4]byte{4, 5, 6, 255}
				}
				return makeColorResult(4, 4, fill, 0, 4, 8, len(req.ClusterStarts)) // 64 B
			default:
				return makeMonoResult(6, 6, req.Text[0], 0, 6, 6, len(req.ClusterStarts)) // 36 B
			}
		},
	}
	fs.SetWebGlyphProvider(provA)
	budget := 64 + webGlyphBitmapEntryOverhead
	setWebGlyphBudgetForTest(fs, budget, 8)

	aReq := makeWebRequest("A", 16)
	bReq := makeWebRequest("B", 16)
	aEntry, _ := fs.ResolveWebGlyph(aReq) // 36+192
	bEntry, _ := fs.ResolveWebGlyph(bReq) // evicts A

	maskA, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: aEntry.Face, Glyph: aEntry.Glyph, Size: 16})
	if !ok || maskA.Pix[0] != 'A' {
		t.Fatalf("rerasterize A failed: ok=%v", ok)
	}

	// Switch provider and clear it; archived face B must still re-rasterize using provA.
	provB := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(2, 2, 0xee, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(provB)
	newBEntry, _ := fs.ResolveWebGlyph(bReq)
	if newBEntry.Face == bEntry.Face {
		t.Fatalf("expected new faceID after provider switch, got %d", newBEntry.Face)
	}
	fs.SetWebGlyphProvider(nil)

	gr := fs.NewGlyphRasterizer()
	defer gr.Close()
	maskB, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: bEntry.Face, Glyph: bEntry.Glyph, Size: 16})
	if !ok || maskB.Pix[0] != 'B' || maskB.Bounds().Dx() != 6 {
		t.Fatalf("old face B did not re-rasterize via original provider: ok=%v", ok)
	}

	// Oversized single bitmap skips LRU without evicting resident entries.
	fs.SetWebGlyphProvider(provA)
	bigEntry, bigRes := fs.ResolveWebGlyph(makeWebRequest("big", 16))
	if bigRes.Status != webglyph.StatusReady {
		t.Fatalf("big status = %d", bigRes.Status)
	}
	maskBig, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: bigEntry.Face, Glyph: bigEntry.Glyph, Size: 16})
	if !ok || maskBig.Bounds().Dx() != 10 || maskBig.Pix[0] != 0x55 {
		t.Fatalf("oversized bitmap rerasterize failed: ok=%v", ok)
	}

	// Finite entry cap bounds many 1x1 bitmaps even when byte budget is generous.
	setWebGlyphBudgetForTest(fs, defaultWebGlyphBitmapBytes, 2)
	t1, _ := fs.ResolveWebGlyph(makeWebRequest("1", 16))
	_, _ = fs.ResolveWebGlyph(makeWebRequest("2", 16))
	_, _ = fs.ResolveWebGlyph(makeWebRequest("3", 16))
	fs.webGlyph.mu.Lock()
	gotLen := fs.webGlyph.bitmaps.len()
	_, t1Cached := fs.webGlyph.bitmaps.get(webBitmapKey{face: t1.Face, gid: uint16(t1.Glyph)})
	fs.webGlyph.mu.Unlock()
	if gotLen != 2 || t1Cached {
		t.Fatalf("entry cap did not evict oldest tiny bitmap: len=%d t1Cached=%v", gotLen, t1Cached)
	}

	// Color bitmap LRU eviction and re-rasterization.
	setWebGlyphBudgetForTest(fs, budget, 8)
	c1Entry, _ := fs.ResolveWebGlyph(makeColorWebRequest("c1", 16))
	_, _ = fs.ResolveWebGlyph(makeColorWebRequest("c2", 16))
	cg1, ok := fs.ColorGlyph(c1Entry.Face, c1Entry.Glyph, 16)
	if !ok || !bytes.Equal(cg1.Image.Pix[:4], []byte{1, 2, 3, 255}) {
		t.Fatalf("evicted color glyph rerasterize failed: ok=%v", ok)
	}

	mu.Lock()
	if counts["A"] < 2 || counts["B"] < 2 || counts["c1"] < 2 || counts["big"] < 2 {
		t.Fatalf("expected re-rasterization calls on eviction/oversize, got %+v", counts)
	}
	mu.Unlock()

	// Zero bitmapBudget disables caching cleanly.
	setWebGlyphBudgetForTest(fs, 0, 0)
	maskZero, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: bigEntry.Face, Glyph: bigEntry.Glyph, Size: 16})
	if !ok || maskZero.Pix[0] != 0x55 {
		t.Fatalf("zero-budget rerasterize failed: ok=%v", ok)
	}
}

func TestWebGlyphPendingAndNegativeCache(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	var ready atomic.Bool
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			switch req.Text {
			case "p":
				if !ready.Load() {
					return webglyph.Result{Status: webglyph.StatusPending}
				}
				return makeMonoResult(2, 2, 0x99, 0, 2, 4, len(req.ClusterStarts))
			case "s":
				// Empty prefixes must be rejected for StatusNoInk.
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4}
			case "sp":
				return webglyph.Result{Status: webglyph.StatusNoInk, Ascent: 12, Descent: 4, Advance: 5.5, ClusterPrefixes: []float32{0, 2.5, 5.5}}
			case "blank":
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4, ClusterPrefixes: append(make([]float32, len(req.ClusterStarts)), 4)}
			case "badnoink_ascent":
				return webglyph.Result{Status: webglyph.StatusNoInk, Ascent: -1, Advance: 4, ClusterPrefixes: []float32{0, 4}}
			case "badnoink_descent":
				return webglyph.Result{Status: webglyph.StatusNoInk, Descent: float32(math.NaN()), Advance: 4, ClusterPrefixes: []float32{0, 4}}
			case "badnoink_ascent_inf":
				return webglyph.Result{Status: webglyph.StatusNoInk, Ascent: float32(math.Inf(1)), Advance: 4, ClusterPrefixes: []float32{0, 4}}
			case "badnoink_descent_negative":
				return webglyph.Result{Status: webglyph.StatusNoInk, Descent: -1, Advance: 4, ClusterPrefixes: []float32{0, 4}}
			case "badnoink_pix":
				return webglyph.Result{Status: webglyph.StatusNoInk, Pixels: []byte{1}, Advance: 4, ClusterPrefixes: make([]float32, len(req.ClusterStarts)+1)}
			case "badnoink_pref":
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4, ClusterPrefixes: []float32{0, 3}}
			case "badnoink_mono":
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4, ClusterPrefixes: []float32{0, 5, 4}}
			case "badnoink_coord":
				return webglyph.Result{Status: webglyph.StatusNoInk, BearingX: webglyph.MaxCoordPx + 1, Advance: 4, ClusterPrefixes: []float32{0, 4}}
			case "large":
				return webglyph.Result{Status: webglyph.StatusTooLarge}
			case "rej":
				return webglyph.Result{Status: webglyph.StatusRejected}
			case "badready":
				return webglyph.Result{Status: webglyph.StatusReady, Width: 2, Height: 2, Pixels: []byte{1}}
			case "unknown":
				return webglyph.Result{Status: webglyph.Status(42)}
			default:
				return makeMonoResult(2, 2, 0x11, 0, 2, 4, len(req.ClusterStarts))
			}
		},
	}

	// Nil/invalid/oversized requests before setting provider.
	if e, r := fs.ResolveWebGlyph(webglyph.Request{}); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("invalid req = (%+v, %+v)", e, r)
	}
	hugeReq := makeWebRequest(strings.Repeat("a", maxWebGlyphRequestBytes+1), 16)
	if e, r := fs.ResolveWebGlyph(hugeReq); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("oversized req = (%+v, %+v)", e, r)
	}
	if e, r := fs.ResolveWebGlyph(makeWebRequest("A", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("unset provider req = (%+v, %+v)", e, r)
	}

	fs.SetWebGlyphProvider(prov)
	genAfterSet := fs.Generation()

	// Pending must never be negatively cached or yield a Face/Glyph ID.
	pReq := makeWebRequest("p", 16)
	if e, r := fs.ResolveWebGlyph(pReq); r.Status != webglyph.StatusPending || e.Face != 0 || e.Glyph != 0 {
		t.Fatalf("pending 1 = (%+v, %+v)", e, r)
	}
	if fs.Generation() != genAfterSet {
		t.Fatal("StatusPending must not change Generation")
	}
	ready.Store(true)
	if e, r := fs.ResolveWebGlyph(pReq); r.Status != webglyph.StatusReady || e.Face == 0 || e.Glyph == 0 {
		t.Fatalf("pending->ready failed = (%+v, %+v)", e, r)
	}

	// Valid StatusNoInk preserves Advance and ClusterPrefixes across negative cache hits.
	spReq := makeWebRequest("sp", 16)
	spEntry, spRes := fs.ResolveWebGlyph(spReq)
	if spEntry.Face != 0 || spRes.Status != webglyph.StatusNoInk || spRes.Ascent != 12 || spRes.Descent != 4 || spRes.Advance != 5.5 || len(spRes.ClusterPrefixes) != 3 || spRes.ClusterPrefixes[1] != 2.5 || spRes.ClusterPrefixes[2] != 5.5 {
		t.Fatalf("StatusNoInk initial = (%+v, %+v)", spEntry, spRes)
	}
	spRes.ClusterPrefixes[1] = 999
	calls := prov.calls.Load()
	_, spCached := fs.ResolveWebGlyph(spReq)
	if prov.calls.Load() != calls || spCached.Status != webglyph.StatusNoInk || spCached.Ascent != 12 || spCached.Descent != 4 || spCached.Advance != 5.5 || spCached.ClusterPrefixes[1] != 2.5 || spCached.ClusterPrefixes[2] != 5.5 {
		t.Fatalf("StatusNoInk cached replay mismatch: %+v (calls %d->%d)", spCached, calls, prov.calls.Load())
	}

	wantStatuses := []struct {
		text string
		want webglyph.Status
	}{
		{"s", webglyph.StatusRejected},
		{"badnoink_pix", webglyph.StatusRejected},
		{"badnoink_pref", webglyph.StatusRejected},
		{"badnoink_mono", webglyph.StatusRejected},
		{"badnoink_coord", webglyph.StatusRejected},
		{"badnoink_ascent", webglyph.StatusRejected},
		{"badnoink_descent", webglyph.StatusRejected},
		{"badnoink_ascent_inf", webglyph.StatusRejected},
		{"badnoink_descent_negative", webglyph.StatusRejected},
		{"blank", webglyph.StatusNoInk},
		{"large", webglyph.StatusTooLarge},
		{"rej", webglyph.StatusRejected},
		{"badready", webglyph.StatusRejected},
		{"unknown", webglyph.StatusRejected},
	}
	for _, tc := range wantStatuses {
		req := makeWebRequest(tc.text, 16)
		e, r := fs.ResolveWebGlyph(req)
		if r.Status != tc.want || e.Face != 0 || e.Glyph != 0 {
			t.Fatalf("text=%q got (%+v, %+v), want status %d", tc.text, e, r, tc.want)
		}
		calls := prov.calls.Load()
		_, r2 := fs.ResolveWebGlyph(req)
		if r2.Status != tc.want || prov.calls.Load() != calls {
			t.Fatalf("text=%q negative cache miss: status=%d calls %d->%d", tc.text, r2.Status, calls, prov.calls.Load())
		}
	}

	// Negative cache byte and entry overflow resets cleanly without panic.
	fs.webGlyph.mu.Lock()
	pGen := fs.webGlyph.providerGen
	fs.webGlyph.mu.Unlock()
	for i := range maxWebGlyphNegEntries + 4 {
		fs.webGlyph.recordNegative(pGen, fmt.Sprintf("neg-%d", i), webGlyphNegEntry{status: webglyph.StatusTooLarge})
	}
	fs.webGlyph.recordNegative(pGen, "dup", webGlyphNegEntry{status: webglyph.StatusTooLarge})
	fs.webGlyph.recordNegative(pGen, "dup", webGlyphNegEntry{status: webglyph.StatusRejected})
	fs.webGlyph.recordNegative(pGen, strings.Repeat("x", maxWebGlyphNegBytes+1), webGlyphNegEntry{status: webglyph.StatusRejected})

	// Oversized request with FontStack entries also rejected without calling provider.
	calls = prov.calls.Load()
	bigStackReq := makeWebRequest("a", 16)
	bigStackReq.Style.FontStack = []string{strings.Repeat("f", maxWebGlyphRequestBytes)}
	if _, r := fs.ResolveWebGlyph(bigStackReq); r.Status != webglyph.StatusRejected || prov.calls.Load() != calls {
		t.Fatalf("oversized FontStack request not rejected before provider: %+v", r)
	}

	// Switching provider clears negative cache so previously rejected key retries.
	fs.SetWebGlyphProvider(&fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(2, 2, 0x22, 0, 2, 4, len(req.ClusterStarts))
		},
	})
	if e, r := fs.ResolveWebGlyph(makeWebRequest("rej", 16)); r.Status != webglyph.StatusReady || e.Face == 0 {
		t.Fatalf("provider switch did not clear negative cache: (%+v, %+v)", e, r)
	}
}

func TestWebGlyphNoInkColorChannelAndCache(t *testing.T) {
	tests := []struct {
		name          string
		mode          webglyph.ColorMode
		providerColor bool
		wantStatus    webglyph.Status
		wantColor     bool
	}{
		{name: "mono_rejects_color", mode: webglyph.ColorModeMono, providerColor: true, wantStatus: webglyph.StatusRejected},
		{name: "color_rejects_mono", mode: webglyph.ColorModeColor, providerColor: false, wantStatus: webglyph.StatusRejected},
		{name: "color_replays_color", mode: webglyph.ColorModeColor, providerColor: true, wantStatus: webglyph.StatusNoInk, wantColor: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs, err := NewFontSystem(Options{})
			if err != nil {
				t.Fatalf("NewFontSystem: %v", err)
			}
			defer fs.Close()
			prov := &fakeWebGlyphProvider{fn: func(req webglyph.Request) webglyph.Result {
				return webglyph.Result{
					Status:          webglyph.StatusNoInk,
					Advance:         4,
					ClusterPrefixes: []float32{0, 4},
					Color:           tc.providerColor,
				}
			}}
			fs.SetWebGlyphProvider(prov)
			req := makeWebRequest("A", 16)
			req.ColorMode = tc.mode
			_, first := fs.ResolveWebGlyph(req)
			if first.Status != tc.wantStatus || first.Color != tc.wantColor {
				t.Fatalf("first ResolveWebGlyph() = %+v", first)
			}
			_, cached := fs.ResolveWebGlyph(req)
			if cached.Status != tc.wantStatus || cached.Color != tc.wantColor || prov.calls.Load() != 1 {
				t.Fatalf("cached ResolveWebGlyph() = %+v, calls=%d", cached, prov.calls.Load())
			}
		})
	}
}

func TestWebGlyphProviderSwitchingLimitsAndReentrancy(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	// SetWebGlyphProvider(nil) before any provider is a no-op.
	gen0 := fs.Generation()
	fs.SetWebGlyphProvider(nil)
	if fs.Generation() != gen0 {
		t.Fatal("nil->nil SetWebGlyphProvider must not increment Generation")
	}

	// Comparable provider set twice is idempotent.
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(2, 2, 0x44, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)
	gen1 := fs.Generation()
	fs.SetWebGlyphProvider(prov)
	if fs.Generation() != gen1 {
		t.Fatal("setting identical provider must be idempotent")
	}

	// Map-backed providers coalesce only when pointing to the same map.
	m1 := mapWebProvider{"fill": 0x31}
	m2 := mapWebProvider{"fill": 0x32}
	fs.SetWebGlyphProvider(m1)
	genMap := fs.Generation()
	fs.SetWebGlyphProvider(m1)
	if fs.Generation() != genMap {
		t.Fatal("same map provider must be idempotent")
	}
	fs.SetWebGlyphProvider(m2)
	if fs.Generation() != genMap+1 {
		t.Fatal("distinct map provider must switch and bump Generation")
	}

	// Uncomparable struct providers must not panic.
	fs.SetWebGlyphProvider(uncomparableWebProvider{tag: []byte("a"), fill: 0x10})
	u1, u1Res := fs.ResolveWebGlyph(makeWebRequest("u", 16))
	if u1Res.Status != webglyph.StatusReady {
		t.Fatalf("uncomparable provider 1 failed: %+v", u1Res)
	}
	fs.SetWebGlyphProvider(uncomparableWebProvider{tag: []byte("b"), fill: 0x20})
	u2, u2Res := fs.ResolveWebGlyph(makeWebRequest("u", 16))
	if u2Res.Status != webglyph.StatusReady || u2.Face == u1.Face {
		t.Fatalf("uncomparable provider switch failed: u1=%+v u2=%+v", u1, u2)
	}

	// Epoch quota exhaustion fails closed when every live epoch is pinned (no
	// reclaimable cold epoch), preserving archived faces.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = fs.webGlyph.liveEpochs
	var pinnedAll []*webGlyphEpoch
	for ep := fs.webGlyph.lruHead; ep != nil; ep = ep.lruNext {
		ep.pin++
		pinnedAll = append(pinnedAll, ep)
	}
	clear(fs.webGlyph.active)
	fs.webGlyph.mu.Unlock()
	if e, r := fs.ResolveWebGlyph(makeWebRequest("over", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("epoch quota exhaustion with all epochs pinned did not fail closed: (%+v, %+v)", e, r)
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: u1.Face, Glyph: u1.Glyph, Size: 16}); !ok {
		t.Fatal("epoch quota exhaustion corrupted previously archived face")
	}

	// Archive byte quota exhaustion fails closed without allocating new GID/epoch
	// when all live epochs are pinned, and persists across provider switches.
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxEpochs = defaultMaxWebGlyphEpochs
	origArchiveCap := fs.webGlyph.maxArchiveBytes
	usedArchive := fs.webGlyph.archiveBytes
	fs.webGlyph.maxArchiveBytes = usedArchive + 1
	fs.webGlyph.mu.Unlock()
	if e, r := fs.ResolveWebGlyph(makeWebRequest("overbytes", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("archiveBytes exhaustion with pinned epochs did not fail closed: (%+v, %+v)", e, r)
	}
	fs.SetWebGlyphProvider(uncomparableWebProvider{tag: []byte("c"), fill: 0x30})
	if e, r := fs.ResolveWebGlyph(makeWebRequest("overbytes2", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("archiveBytes with pinned epochs must persist across provider switch: (%+v, %+v)", e, r)
	}
	fs.webGlyph.mu.Lock()
	for _, ep := range pinnedAll {
		ep.pin--
	}
	fs.webGlyph.maxArchiveBytes = origArchiveCap
	fs.webGlyph.mu.Unlock()
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: u1.Face, Glyph: u1.Glyph, Size: 16}); !ok {
		t.Fatal("archiveBytes exhaustion corrupted previously archived face")
	}

	// Verify cloneWebRequest detaches Text, Lang, and FontStack substrings from caller backing storage.
	doc := strings.Repeat("d", 1024) + "ab" + "en" + "system-ui"
	subReq := webglyph.Request{
		Style: webglyph.Style{
			FontStack: []string{doc[1028:]},
			SizePx:    16,
			Lang:      doc[1026:1028],
		},
		Text:          doc[1024:1026],
		ClusterStarts: []uint32{0, 1},
	}
	cloned := cloneWebRequest(subReq)
	if unsafe.StringData(cloned.Text) == unsafe.StringData(subReq.Text) ||
		unsafe.StringData(cloned.Style.Lang) == unsafe.StringData(subReq.Style.Lang) ||
		unsafe.StringData(cloned.Style.FontStack[0]) == unsafe.StringData(subReq.Style.FontStack[0]) {
		t.Fatal("cloneWebRequest did not clone string backing storage")
	}

	// Reentrant provider switching mid-callback must return StatusPending without deadlocking.
	var reentrant *fakeWebGlyphProvider
	replacement := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(2, 2, 0x77, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	reentrant = &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			_ = fs.Generation()
			_ = fs.WebGlyphProvider()
			fs.SetWebGlyphProvider(replacement)
			return makeMonoResult(2, 2, 0x88, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(reentrant)
	if e, r := fs.ResolveWebGlyph(makeWebRequest("reenter", 16)); r.Status != webglyph.StatusPending || e.Face != 0 {
		t.Fatalf("reentrant provider switch = (%+v, %+v), want StatusPending", e, r)
	}
	if fs.WebGlyphProvider() != replacement {
		t.Fatal("reentrant SetWebGlyphProvider did not take effect")
	}

	// Reentrant SetWebGlyphProvider(nil) mid-callback must return StatusRejected.
	clearing := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			fs.SetWebGlyphProvider(nil)
			return makeMonoResult(2, 2, 0x66, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(clearing)
	if e, r := fs.ResolveWebGlyph(makeWebRequest("clear", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("reentrant clear provider = (%+v, %+v), want StatusRejected", e, r)
	}
}

func TestWebGlyphFaceIDExhaustionAllPaths(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	var appFontData []byte
	if len(fs.goSans) > 0 {
		appFontData = fs.goSans[0].data
	}
	// Seed a valid base face before exhausting the global face ID space.
	base := &faceRec{family: "Base", path: "mem:base", weight: WeightRegular, width: 5, variable: true, omin: 10, omax: 40, opsz: 17}
	fs.mu.Lock()
	base = fs.register(base)
	if base.id == 0 {
		fs.mu.Unlock()
		t.Fatal("failed to register base face")
	}
	savedNext := fs.nextFaceID
	savedFaces := fs.faces
	savedSFNT := fs.sfntFaceCount
	fs.nextFaceID = maxGlobalFaceID

	rec := &faceRec{family: "LimitTest", path: "mem:limit", weight: WeightRegular}
	gotRec := fs.register(rec)
	if gotRec.id != 0 || !gotRec.loaded || !errors.Is(gotRec.err, errFaceIDExhausted) {
		fs.mu.Unlock()
		t.Fatalf("register exhaustion state mismatch: id=%d loaded=%v err=%v", gotRec.id, gotRec.loaded, gotRec.err)
	}
	if _, exists := fs.recs[recKey{path: "mem:limit"}]; exists {
		fs.mu.Unlock()
		t.Fatal("failed register polluted fs.recs")
	}
	if fs.sfntFaceCount != savedSFNT {
		fs.mu.Unlock()
		t.Fatalf("failed register incremented sfntFaceCount: %d -> %d", savedSFNT, fs.sfntFaceCount)
	}

	var goFam family
	if err := fs.addGoFont(&goFam, "ExhaustGo", appFontData, WeightRegular); !errors.Is(err, errFaceIDExhausted) || len(goFam) != 0 {
		fs.mu.Unlock()
		t.Fatalf("addGoFont exhaustion = (%v, len=%d)", err, len(goFam))
	}
	if got := fs.instance(base, 24); got != base || base.inst.len() != 0 {
		fs.mu.Unlock()
		t.Fatalf("instance exhaustion returned %+v (inst len=%d)", got, base.inst.len())
	}
	if got := fs.obliqueTwin(base); got != base || base.obliqueTwin != nil {
		fs.mu.Unlock()
		t.Fatalf("obliqueTwin exhaustion mutated base: got=%+v twin=%+v", got, base.obliqueTwin)
	}
	if got := fs.boldTwin(base); got != base || base.boldTwin != nil {
		fs.mu.Unlock()
		t.Fatalf("boldTwin exhaustion mutated base: got=%+v twin=%+v", got, base.boldTwin)
	}
	fs.mu.Unlock()

	if len(appFontData) > 0 {
		if fams, err := fs.RegisterFont(appFontData); !errors.Is(err, errFaceIDExhausted) || len(fams) != 0 {
			t.Fatalf("RegisterFont exhaustion = (%v, %v), want (nil, errFaceIDExhausted)", fams, err)
		}
	}

	fs.SetWebGlyphProvider(&fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(2, 2, 0x11, 0, 2, 4, len(req.ClusterStarts))
		},
	})
	if e, r := fs.ResolveWebGlyph(makeWebRequest("maxid", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("web glyph epoch succeeded at maxGlobalFaceID: (%+v, %+v)", e, r)
	}
	if key := colorGlyphKey(maxGlobalFaceID, 1, 16); key>>63 != 1 || (key>>40)&0x7fffff != uint64(maxGlobalFaceID) {
		t.Fatalf("colorGlyphKey overflowed at maxGlobalFaceID: %#x", key)
	}

	fs.mu.Lock()
	fs.nextFaceID = savedNext
	fs.faces = savedFaces
	fs.mu.Unlock()
}

func TestWebGlyphConcurrentCommitAndPublish(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var seq atomic.Int32
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			n := seq.Add(1)
			entered <- struct{}{}
			<-release
			if n == 1 {
				return makeMonoResult(2, 2, 0x11, 0, 2, 4, len(req.ClusterStarts))
			}
			return makeMonoResult(2, 2, 0x99, 0, 2, 6, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)

	req := makeWebRequest("race", 16)
	var wg sync.WaitGroup
	entries := make([]WebGlyphEntry, 2)
	results := make([]webglyph.Result, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			entries[idx], results[idx] = fs.ResolveWebGlyph(req)
		}(i)
	}
	<-entered
	<-entered
	close(release)
	wg.Wait()

	if results[0].Status != webglyph.StatusReady || results[1].Status != webglyph.StatusReady || entries[0] != entries[1] {
		t.Fatalf("concurrent same-key commit mismatch: entries=%+v results=%+v", entries, results)
	}
	if results[0].Advance != results[1].Advance {
		t.Fatalf("concurrent same-key Advance drifted: %v vs %v", results[0].Advance, results[1].Advance)
	}
	// Verify losing goroutine did not overwrite winner's bitmap in LRU.
	wantPix := byte(0x11)
	if results[0].Advance == 6 {
		wantPix = 0x99
	} else if results[0].Advance != 4 {
		t.Fatalf("unexpected winning Advance: %v", results[0].Advance)
	}
	mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: entries[0].Face, Glyph: entries[0].Glyph, Size: 16})
	if !ok || mask == nil || len(mask.Pix) == 0 {
		t.Fatalf("unexpected winning bitmap: ok=%v mask=%v (adv=%v)", ok, mask, results[0].Advance)
	}
	if mask.Pix[0] != wantPix {
		t.Fatalf("unexpected winning bitmap pixel: pix0=%x want=%x (adv=%v)", mask.Pix[0], wantPix, results[0].Advance)
	}
	// Confirm LRU holds the exact winner pixel and was not overwritten by loser.
	fs.webGlyph.mu.Lock()
	cached, hit := fs.webGlyph.bitmaps.get(webBitmapKey{face: entries[0].Face, gid: uint16(entries[0].Glyph)})
	fs.webGlyph.mu.Unlock()
	if !hit || cached.alpha == nil || cached.alpha.Pix[0] != wantPix {
		t.Fatalf("LRU bitmap drifted after concurrent commit: hit=%v want=%x", hit, wantPix)
	}

	// White-box coverage of the lock-outside-miss -> locked recheck web epoch branch and spec.ft==nil guard.
	key := scene.GlyphKey{Face: entries[0].Face, Glyph: entries[0].Glyph, Size: 16}
	if _, _, _, ok, webEp := fs.rasterizeGlyphLocked(key); ok || webEp == nil {
		t.Fatalf("rasterizeGlyphLocked missed web epoch dispatch: ok=%v webEp=%v", ok, webEp)
	}
	if _, _, _, _, ok, webEp := fs.glyphInkBoundsLocked(key); ok || webEp == nil {
		t.Fatalf("glyphInkBoundsLocked missed web epoch dispatch: ok=%v webEp=%v", ok, webEp)
	}

	colorProv := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeColorResult(2, 2, [4]byte{7, 8, 9, 255}, 0, 2, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(colorProv)
	cEntry, cRes := fs.ResolveWebGlyph(makeColorWebRequest("crace", 16))
	if cRes.Status != webglyph.StatusReady {
		t.Fatalf("color resolve failed: %+v", cRes)
	}
	if _, ok, webEp := fs.colorGlyphLocked(cEntry.Face, cEntry.Glyph, 16); ok || webEp == nil {
		t.Fatalf("colorGlyphLocked missed web epoch dispatch: ok=%v webEp=%v", ok, webEp)
	}

	// Guard against nil spec.ft on evicted non-web slots.
	fs.mu.Lock()
	badID, ok := fs.allocFaceIDLocked()
	if !ok {
		fs.mu.Unlock()
		t.Fatal("allocFaceIDLocked failed")
	}
	fs.faces = append(fs.faces, nil)
	fs.rasterSpecs.publish(badID, &rasterFaceSpec{})
	fs.mu.Unlock()
	badKey := scene.GlyphKey{Face: badID, Glyph: 1, Size: 16}
	if _, _, _, ok := fs.RasterizeGlyph(badKey); ok {
		t.Fatal("RasterizeGlyph must return false when spec.ft is nil")
	}
	gr := fs.NewGlyphRasterizer()
	defer gr.Close()
	if _, _, _, ok := gr.RasterizeGlyph(badKey); ok {
		t.Fatal("GlyphRasterizer.RasterizeGlyph must return false when spec.ft is nil")
	}
}

func TestWebGlyphRerasterizeRejectionAndClose(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}

	var mode atomic.Int32
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			switch mode.Load() {
			case 1:
				return webglyph.Result{Status: webglyph.StatusPending}
			case 2:
				return makeColorResult(2, 2, [4]byte{1, 2, 3, 255}, 0, 2, 4, len(req.ClusterStarts))
			case 3:
				return makeMonoResult(3, 3, 0x55, 0, 3, 4, len(req.ClusterStarts))
			case 4:
				return makeMonoResult(2, 2, 0x55, 1, 2, 4, len(req.ClusterStarts)) // BearingX drift
			case 5:
				return makeMonoResult(2, 2, 0x55, 0, 3, 4, len(req.ClusterStarts)) // BearingY drift
			case 6:
				return makeMonoResult(2, 2, 0x55, 0, 2, 5, len(req.ClusterStarts)) // Advance drift
			case 7:
				r := makeMonoResult(2, 2, 0x55, 0, 2, 4, len(req.ClusterStarts))
				r.ClusterPrefixes = []float32{0, 1, 4}
				return r // ClusterPrefixes drift
			case 8:
				r := makeMonoResult(2, 2, 0x55, 0, 2, 4, len(req.ClusterStarts))
				r.Ascent++
				return r // Ascent drift
			case 9:
				r := makeMonoResult(2, 2, 0x55, 0, 2, 4, len(req.ClusterStarts))
				r.Descent++
				return r // Descent drift
			default:
				return makeMonoResult(2, 2, 0x55, 0, 2, 4, len(req.ClusterStarts))
			}
		},
	}
	fs.SetWebGlyphProvider(prov)
	setWebGlyphBudgetForTest(fs, 0, 0) // force rerasterization on every lookup

	entry, res := fs.ResolveWebGlyph(makeWebRequest("xy", 16))
	if res.Status != webglyph.StatusReady {
		t.Fatalf("initial resolve failed: %+v", res)
	}
	for _, m := range []int32{1, 2, 3, 4, 5, 6, 7, 8, 9} {
		mode.Store(m)
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 16}); ok {
			t.Fatalf("mode=%d rerasterize unexpectedly accepted mismatched payload", m)
		}
	}

	mode.Store(2)
	cEntry, cRes := fs.ResolveWebGlyph(makeColorWebRequest("c", 16))
	if cRes.Status != webglyph.StatusReady || !cEntry.Color {
		t.Fatalf("initial color resolve failed: (%+v, %+v)", cEntry, cRes)
	}
	for _, m := range []int32{0, 1} {
		mode.Store(m)
		if _, ok := fs.ColorGlyph(cEntry.Face, cEntry.Glyph, 16); ok {
			t.Fatalf("mode=%d color rerasterize unexpectedly accepted mismatched payload", m)
		}
	}

	gr := fs.NewGlyphRasterizer()
	defer gr.Close()
	fs.Close()
	fs.Close() // idempotent

	fs.SetWebGlyphProvider(prov)
	if fs.WebGlyphProvider() != nil {
		t.Fatal("WebGlyphProvider must return nil after Close")
	}
	if _, r := fs.ResolveWebGlyph(makeWebRequest("y", 16)); r.Status != webglyph.StatusRejected {
		t.Fatalf("ResolveWebGlyph after Close = %d", r.Status)
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 16}); ok {
		t.Fatal("RasterizeGlyph after Close must return false")
	}
	if _, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 16}); ok {
		t.Fatal("GlyphRasterizer.RasterizeGlyph after Close must return false")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 16}); ok {
		t.Fatal("GlyphInkBounds after Close must return false")
	}
	if _, ok := fs.ColorGlyph(cEntry.Face, cEntry.Glyph, 16); ok {
		t.Fatal("ColorGlyph after Close must return false")
	}
}

func TestWebGlyphArchiveQuotaInkPages(t *testing.T) {
	// Sparse epochs: every new epoch must charge one full inkCache page.
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	makeProv := func(fill byte) *fakeWebGlyphProvider {
		return &fakeWebGlyphProvider{
			fn: func(req webglyph.Request) webglyph.Result {
				return makeMonoResult(1, 1, fill, 0, 1, 4, len(req.ClusterStarts))
			},
		}
	}
	req := makeWebRequest("s", 16)
	var sparseEntries []WebGlyphEntry

	fs.SetWebGlyphProvider(makeProv(0x11))
	e1, r1 := fs.ResolveWebGlyph(req)
	if r1.Status != webglyph.StatusReady || e1.Glyph != 1 {
		t.Fatalf("sparse epoch 1 = (%+v, %+v)", e1, r1)
	}
	sparseEntries = append(sparseEntries, e1)

	fs.webGlyph.mu.Lock()
	perEpoch := fs.webGlyph.archiveBytes
	fs.webGlyph.maxArchiveBytes = perEpoch * 3
	fs.webGlyph.mu.Unlock()
	minEpochCharge := webGlyphEpochOverhead + webGlyphInkPageBytes + webGlyphPtrBytes*2
	if perEpoch < minEpochCharge {
		t.Fatalf("sparse epoch archiveBytes = %d, want >= %d", perEpoch, minEpochCharge)
	}

	for i := 2; i <= 3; i++ {
		fs.SetWebGlyphProvider(makeProv(byte(0x10 + i)))
		ei, ri := fs.ResolveWebGlyph(req)
		if ri.Status != webglyph.StatusReady || ei.Glyph != 1 {
			t.Fatalf("sparse epoch %d = (%+v, %+v)", i, ei, ri)
		}
		sparseEntries = append(sparseEntries, ei)
	}
	fs.webGlyph.mu.Lock()
	used := fs.webGlyph.archiveBytes
	epochs := fs.webGlyph.liveEpochs
	var pinnedSparse []*webGlyphEpoch
	for ep := fs.webGlyph.lruHead; ep != nil; ep = ep.lruNext {
		ep.pin++
		pinnedSparse = append(pinnedSparse, ep)
	}
	fs.webGlyph.mu.Unlock()
	if used != perEpoch*3 || epochs != 3 {
		t.Fatalf("after 3 sparse epochs: archiveBytes=%d (want %d) liveEpochs=%d (want 3)", used, perEpoch*3, epochs)
	}

	// 4th sparse epoch fails closed when all 3 live epochs are pinned.
	fs.SetWebGlyphProvider(makeProv(0x44))
	if e4, r4 := fs.ResolveWebGlyph(req); r4.Status != webglyph.StatusRejected || e4.Face != 0 {
		t.Fatalf("4th sparse epoch with pinned epochs did not fail closed: (%+v, %+v)", e4, r4)
	}
	fs.webGlyph.mu.Lock()
	if fs.webGlyph.archiveBytes != perEpoch*3 || fs.webGlyph.liveEpochs != 3 {
		t.Fatalf("rejected epoch mutated quota state: bytes=%d epochs=%d", fs.webGlyph.archiveBytes, fs.webGlyph.liveEpochs)
	}
	fs.webGlyph.mu.Unlock()
	for i, ent := range sparseEntries {
		mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: ent.Face, Glyph: ent.Glyph, Size: 16})
		if !ok || mask == nil || len(mask.Pix) == 0 {
			t.Fatalf("archived sparse epoch %d unreadable after quota rejection", i+1)
		}
	}

	// Unpinning allows cold-epoch LRU reclamation to admit the 4th sparse epoch
	// down to the 75% low watermark without reusing evicted face IDs.
	fs.webGlyph.mu.Lock()
	for _, ep := range pinnedSparse {
		ep.pin--
	}
	fs.webGlyph.mu.Unlock()
	genBeforeEvict := fs.Generation()
	e4, r4 := fs.ResolveWebGlyph(req)
	if r4.Status != webglyph.StatusReady || e4.Face <= sparseEntries[2].Face || e4.Glyph != 1 {
		t.Fatalf("4th sparse epoch after unpin = (%+v, %+v)", e4, r4)
	}
	if fs.Generation() <= genBeforeEvict {
		t.Fatalf("cold-epoch eviction did not advance Generation: %d -> %d", genBeforeEvict, fs.Generation())
	}
	// Oldest sparse epoch was evicted and must fail closed on rasterization.
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: sparseEntries[0].Face, Glyph: sparseEntries[0].Glyph, Size: 16}); ok {
		t.Fatal("evicted oldest sparse epoch remained rasterizable")
	}

	// Single epoch crossing the 256-GID inkCache page boundary must charge a new page.
	fs2, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs2.Close()

	fs2.SetWebGlyphProvider(makeProv(0x55))
	setWebGlyphBudgetForTest(fs2, 0, 0)
	var firstEntry WebGlyphEntry
	for i := 1; i <= 255; i++ {
		e, r := fs2.ResolveWebGlyph(makeWebRequest(fmt.Sprintf("p%d", i), 16))
		if r.Status != webglyph.StatusReady || int(e.Glyph) != i {
			t.Fatalf("gid %d resolve = (%+v, %+v)", i, e, r)
		}
		if i == 1 {
			firstEntry = e
		}
	}

	req256 := makeWebRequest("p256", 16)
	res256 := makeMonoResult(1, 1, 0x55, 0, 1, 4, len(req256.ClusterStarts))
	key256 := encodeWebGlyphKey(req256)
	desc256 := newWebGlyphDesc(key256, nil, req256, res256)

	fs2.webGlyph.mu.Lock()
	ep := fs2.webGlyph.active[webEpochBucket{channel: 0, sizeBand: 16}]
	before256 := fs2.webGlyph.archiveBytes
	pagesBefore := len(ep.ink.pages)
	nextBefore := ep.nextGID
	expectedDelta := webGlyphDescBytes(key256, desc256) + webGlyphPtrBytes + webGlyphInkPageBytes
	if len(ep.descs) == cap(ep.descs) {
		expectedDelta += max(1, cap(ep.descs)) * webGlyphPtrBytes
	}
	fs2.webGlyph.maxArchiveBytes = before256 + expectedDelta - 1
	fs2.webGlyph.mu.Unlock()
	if pagesBefore != 1 || nextBefore != 256 {
		t.Fatalf("unexpected pre-boundary state: pages=%d nextGID=%d", pagesBefore, nextBefore)
	}

	// One byte short of the new inkCache page must fail closed without allocating GID 256 or growing ink.pages.
	if e, r := fs2.ResolveWebGlyph(req256); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("gid 256 should fail closed 1 byte short: (%+v, %+v)", e, r)
	}
	fs2.webGlyph.mu.Lock()
	if fs2.webGlyph.archiveBytes != before256 || len(ep.ink.pages) != 1 || ep.nextGID != 256 {
		t.Fatalf("rejected gid 256 mutated state: bytes=%d->%d pages=%d nextGID=%d",
			before256, fs2.webGlyph.archiveBytes, len(ep.ink.pages), ep.nextGID)
	}
	// Grant the exact required delta and verify gid 256 succeeds and charges the new inkCache page.
	fs2.webGlyph.maxArchiveBytes = before256 + expectedDelta
	fs2.webGlyph.mu.Unlock()

	e256, r256 := fs2.ResolveWebGlyph(req256)
	if r256.Status != webglyph.StatusReady || e256.Face != firstEntry.Face || e256.Glyph != 256 {
		t.Fatalf("gid 256 with exact quota = (%+v, %+v), want face=%d gid=256", e256, r256, firstEntry.Face)
	}
	fs2.webGlyph.mu.Lock()
	gotDelta := fs2.webGlyph.archiveBytes - before256
	pagesAfter := len(ep.ink.pages)
	ink256 := ep.ink.get(font.GID(256))
	fs2.webGlyph.mu.Unlock()
	if gotDelta != expectedDelta || pagesAfter != 2 || ink256 == nil || !ink256.cached || !ink256.ok {
		t.Fatalf("gid 256 accounting mismatch: delta=%d want=%d pages=%d ink256=%+v", gotDelta, expectedDelta, pagesAfter, ink256)
	}
	for _, gid := range []uint32{1, 256} {
		if mask, _, _, ok := fs2.RasterizeGlyph(scene.GlyphKey{Face: firstEntry.Face, Glyph: gid, Size: 16}); !ok || mask == nil {
			t.Fatalf("failed to rasterize gid=%d after page boundary commit", gid)
		}
	}
}

func TestWebGlyphConcurrentAccess(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if len(req.Text)%2 == 0 {
				return makeColorResult(3, 3, [4]byte{2, 4, 6, 255}, 0, 3, 6, len(req.ClusterStarts))
			}
			return makeMonoResult(3, 3, 0x33, 0, 3, 6, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)
	setWebGlyphBudgetForTest(fs, 64+webGlyphBitmapEntryOverhead, 8)

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			gr := fs.NewGlyphRasterizer()
			defer gr.Close()
			for i := range 40 {
				txt := fmt.Sprintf("w%d", (id+i)%8)
				if i%2 == 0 {
					txt += "x"
				}
				req := makeWebRequest(txt, 14)
				if len(txt)%2 == 0 {
					req.ColorMode = webglyph.ColorModeColor
				}
				entry, res := fs.ResolveWebGlyph(req)
				if res.Status != webglyph.StatusReady {
					continue
				}
				key := scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 14}
				_, _, _, _, _ = fs.GlyphInkBounds(key)
				if entry.Color {
					_, _ = fs.ColorGlyph(entry.Face, entry.Glyph, 14)
				} else {
					_, _, _, _ = fs.RasterizeGlyph(key)
					_, _, _, _ = gr.RasterizeGlyph(key)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestWebGlyphSizeAndDPRQuantization(t *testing.T) {
	// Piecewise physical size quantization grid and boundary values.
	sizeCases := []struct {
		in   float32
		want float32
	}{
		{0, 0},
		{-1, 0},
		{float32(math.NaN()), 0},
		{float32(math.Inf(1)), 0},
		{float32(math.Inf(-1)), 0},
		{0.1, 0},
		{0.125, 0.25},
		{15.1, 15.0},
		{15.13, 15.25},
		{15.3, 15.25},
		{31.9, 32.0},
		{32.0, 32.0},
		{32.2, 32.0},
		{32.26, 32.5},
		{63.8, 64.0},
		{64.0, 64.0},
		{64.4, 64.0},
		{64.5, 65.0},
		{127.6, 128.0},
		{128.0, 128.0},
		{128.9, 128.0},
		{129.0, 130.0},
		{200.4, 200.0},
		{201.1, 202.0},
		{maxFontSize, maxFontSize},
		{maxFontSize + 100, maxFontSize},
	}
	for _, tc := range sizeCases {
		got := quantizeWebGlyphSize(tc.in)
		if math.Float32bits(got) != math.Float32bits(tc.want) {
			t.Errorf("quantizeWebGlyphSize(%v) = %v, want %v", tc.in, got, tc.want)
		}
		if got > 0 {
			if again := quantizeWebGlyphSize(got); math.Float32bits(again) != math.Float32bits(got) {
				t.Errorf("quantizeWebGlyphSize not idempotent at %v: %v -> %v", tc.in, got, again)
			}
		}
	}

	// DPR quantization onto 1/64 grid and -0.0/+0.0/large/non-finite handling.
	negZero := float32(math.Copysign(0, -1))
	dprCases := []struct {
		in   float32
		want float32
	}{
		{0, 0},
		{negZero, 0},
		{-2, 0},
		{float32(math.NaN()), 0},
		{float32(math.Inf(1)), 0},
		{1.0 / 256.0, 0},
		{1.0, 1.0},
		{1.25, 1.25},
		{2.001, 2.0},
		{1.999, 2.0},
		{1 << 24, 1 << 24},
	}
	for _, tc := range dprCases {
		got := quantizeWebGlyphDPR(tc.in)
		if math.Float32bits(got) != math.Float32bits(tc.want) {
			t.Errorf("quantizeWebGlyphDPR(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}

	// webSizeBand clamping for 0, fractional, and large values.
	if got := webSizeBand(0); got != 0 {
		t.Fatalf("webSizeBand(0) = %d, want 0", got)
	}
	if got := webSizeBand(15.75); got != 15 {
		t.Fatalf("webSizeBand(15.75) = %d, want 15", got)
	}
	if got := webSizeBand(100000); got != 65535 {
		t.Fatalf("webSizeBand(100000) = %d, want 65535", got)
	}

	// End-to-end coalescing of nearby sizes and DPR across mono & color web glyphs.
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	var seenSizes []float32
	var seenDPRs []float32
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			seenSizes = append(seenSizes, req.Style.SizePx)
			seenDPRs = append(seenDPRs, req.Style.DPR)
			if req.ColorMode == webglyph.ColorModeColor {
				return makeColorResult(4, 4, [4]byte{1, 2, 3, 255}, 0, 4, 8, len(req.ClusterStarts))
			}
			return makeMonoResult(4, 4, 0x55, 0, 4, 8, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)

	req1 := makeWebRequest("汉", 16.05)
	req1.Style.DPR = 2.002
	req2 := makeWebRequest("汉", 15.95)
	req2.Style.DPR = 1.998
	e1, r1 := fs.ResolveWebGlyph(req1)
	e2, r2 := fs.ResolveWebGlyph(req2)
	if r1.Status != webglyph.StatusReady || r2.Status != webglyph.StatusReady || e1 != e2 {
		t.Fatalf("quantized mono requests did not coalesce: (%+v,%+v) vs (%+v,%+v)", e1, r1, e2, r2)
	}
	if prov.calls.Load() != 1 || seenSizes[0] != 16 || seenDPRs[0] != 2 {
		t.Fatalf("provider calls=%d sizes=%v dprs=%v, want 1 call at (16, 2)", prov.calls.Load(), seenSizes, seenDPRs)
	}
	// RasterizeGlyph and GlyphInkBounds accept unquantized nearby sizes via quantizeWebGlyphSize.
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: e1.Face, Glyph: e1.Glyph, Size: 16.09}); !ok {
		t.Fatal("RasterizeGlyph rejected quantized-equivalent size 16.09")
	}
	if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: e1.Face, Glyph: e1.Glyph, Size: 15.91}); !ok {
		t.Fatal("GlyphInkBounds rejected quantized-equivalent size 15.91")
	}

	// Color web emoji follows the same piecewise size quantization and coalescing.
	cReq1 := makeColorWebRequest("😀", 48.1)
	cReq2 := makeColorWebRequest("😀", 47.9)
	ce1, cr1 := fs.ResolveWebGlyph(cReq1)
	ce2, cr2 := fs.ResolveWebGlyph(cReq2)
	if cr1.Status != webglyph.StatusReady || cr2.Status != webglyph.StatusReady || ce1 != ce2 {
		t.Fatalf("quantized color requests did not coalesce: (%+v,%+v) vs (%+v,%+v)", ce1, cr1, ce2, cr2)
	}
	if prov.calls.Load() != 2 || seenSizes[1] != 48 {
		t.Fatalf("color quantization mismatch: calls=%d sizes=%v", prov.calls.Load(), seenSizes)
	}
}

func TestWebGlyphSharedStyleAndSoftEpochCap(t *testing.T) {
	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	// Provider intentionally mutates incoming FontStack and ClusterStarts to prove
	// shared epoch style and singleClusterStart singleton cannot be corrupted.
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			res := makeMonoResult(2, 2, 0x3a, 0, 2, 6, len(req.ClusterStarts))
			if len(req.Style.FontStack) > 0 {
				req.Style.FontStack[0] = "corrupted-by-provider"
			}
			if len(req.ClusterStarts) > 0 {
				req.ClusterStarts[0] = 777
			}
			return res
		},
	}
	fs.SetWebGlyphProvider(prov)
	setWebGlyphBudgetForTest(fs, 0, 0) // force rerasterize path

	eA, _ := fs.ResolveWebGlyph(makeWebRequest("A", 16))
	eB, _ := fs.ResolveWebGlyph(makeWebRequest("B", 16))
	eMulti, _ := fs.ResolveWebGlyph(makeWebRequest("AB", 16))
	if eA.Face != eB.Face || eA.Face != eMulti.Face {
		t.Fatalf("same sizeBand glyphs split epochs: %+v %+v %+v", eA, eB, eMulti)
	}
	fs.webGlyph.mu.Lock()
	ep := fs.webGlyph.active[webEpochBucket{channel: 0, sizeBand: 16}]
	if len(ep.styles) != 1 {
		fs.webGlyph.mu.Unlock()
		t.Fatalf("epoch styles count = %d, want 1 shared style", len(ep.styles))
	}
	dA, dB, dMulti := ep.descs[0], ep.descs[1], ep.descs[2]
	if dA.style != dB.style || dA.style != dMulti.style {
		fs.webGlyph.mu.Unlock()
		t.Fatal("descriptors in same epoch did not share immutable *webGlyphStyle pointer")
	}
	if &dA.clusterStarts[0] != &singleClusterStart[0] || &dB.clusterStarts[0] != &singleClusterStart[0] {
		fs.webGlyph.mu.Unlock()
		t.Fatal("single-cluster descriptors did not share singleClusterStart singleton")
	}
	if dA.clusterPrefixes != nil || dMulti.clusterPrefixes == nil {
		fs.webGlyph.mu.Unlock()
		t.Fatalf("clusterPrefixes compaction mismatch: single=%v multi=%v", dA.clusterPrefixes, dMulti.clusterPrefixes)
	}
	fs.webGlyph.mu.Unlock()

	// Rerasterize both single-cluster and multi-cluster descriptors repeatedly and
	// verify singleClusterStart and shared style remain intact.
	for _, ent := range []WebGlyphEntry{eA, eMulti} {
		mask, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: ent.Face, Glyph: ent.Glyph, Size: 16})
		if !ok || mask == nil || mask.Pix[0] != 0x3a {
			t.Fatalf("rerasterize failed for %+v", ent)
		}
	}
	if singleClusterStart[0] != 0 {
		t.Fatalf("singleClusterStart corrupted: %v", singleClusterStart)
	}
	if dA.style.fontStack[0] != "system-ui" {
		t.Fatalf("shared style fontStack corrupted: %v", dA.style.fontStack)
	}

	// Verify default soft per-epoch GID cap (4096) rolls over to a fresh faceID.
	fs2, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs2.Close()
	fs2.SetWebGlyphProvider(&fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeMonoResult(1, 1, 0x22, 0, 1, 4, len(req.ClusterStarts))
		},
	})
	setWebGlyphBudgetForTest(fs2, 0, 0)
	first, _ := fs2.ResolveWebGlyph(makeWebRequest("k0", 16))
	fs2.webGlyph.mu.Lock()
	ep2 := fs2.webGlyph.active[webEpochBucket{channel: 0, sizeBand: 16}]
	ep2.nextGID = defaultMaxGIDPerEpoch
	fs2.webGlyph.mu.Unlock()
	atCap, rCap := fs2.ResolveWebGlyph(makeWebRequest("kcap", 16))
	overCap, rOver := fs2.ResolveWebGlyph(makeWebRequest("kover", 16))
	if rCap.Status != webglyph.StatusReady || atCap.Face != first.Face || atCap.Glyph != defaultMaxGIDPerEpoch {
		t.Fatalf("at soft cap = (%+v, %+v), want face=%d gid=%d", atCap, rCap, first.Face, defaultMaxGIDPerEpoch)
	}
	if rOver.Status != webglyph.StatusReady || overCap.Face <= first.Face || overCap.Glyph != 1 {
		t.Fatalf("past soft cap = (%+v, %+v), want new face > %d gid=1", overCap, rOver, first.Face)
	}
	// Verify effectiveMaxGIDLocked clamps 0 and oversized values to webGlyphMaxGID.
	fs2.webGlyph.mu.Lock()
	fs2.webGlyph.maxGIDPerEpoch = 0
	if got := fs2.webGlyph.effectiveMaxGIDLocked(); got != webGlyphMaxGID {
		fs2.webGlyph.mu.Unlock()
		t.Fatalf("effectiveMaxGIDLocked(0) = %d, want %d", got, webGlyphMaxGID)
	}
	fs2.webGlyph.maxGIDPerEpoch = webGlyphMaxGID + 10
	if got := fs2.webGlyph.effectiveMaxGIDLocked(); got != webGlyphMaxGID {
		fs2.webGlyph.mu.Unlock()
		t.Fatalf("effectiveMaxGIDLocked(over) = %d, want %d", got, webGlyphMaxGID)
	}
	fs2.webGlyph.maxGIDPerEpoch = defaultMaxGIDPerEpoch
	fs2.webGlyph.mu.Unlock()
}

func assertWebArchiveAccountingLocked(t *testing.T, s *webGlyphStore) {
	t.Helper()
	sumBytes := 0
	count := 0
	var prev *webGlyphEpoch
	for ep := s.lruHead; ep != nil; ep = ep.lruNext {
		if ep.lruPrev != prev {
			t.Fatalf("LRU prev pointer broken at face=%d", ep.faceID)
		}
		if ep.evicted || !ep.inLRU {
			t.Fatalf("invalid LRU node face=%d evicted=%v inLRU=%v", ep.faceID, ep.evicted, ep.inLRU)
		}
		sumBytes += ep.archiveBytes
		count++
		prev = ep
	}
	if prev != s.lruTail {
		t.Fatalf("lruTail mismatch: walk ended at %v, lruTail=%v", prev, s.lruTail)
	}
	if count != s.liveEpochs {
		t.Fatalf("liveEpochs=%d != LRU walk count=%d", s.liveEpochs, count)
	}
	if sumBytes != s.archiveBytes {
		t.Fatalf("archiveBytes=%d != sum(ep.archiveBytes)=%d", s.archiveBytes, sumBytes)
	}
}

// TestWebGlyphContinuousZoomColdEviction stresses 500 CJK glyphs across
// 12..64 px over 180+ frames to verify bounded sawtooth archive steady state,
// zero StatusRejected, zero eviction of a continuously hot size, color emoji
// size-banded reclamation, and monotonic non-reuse of retired face IDs.
func TestWebGlyphContinuousZoomColdEviction(t *testing.T) {
	const glyphCount = 500
	glyphs := make([]string, glyphCount)
	for i := range glyphCount {
		glyphs[i] = string(rune(0x4E00 + i))
	}

	fs, err := NewFontSystem(Options{})
	if err != nil {
		t.Fatalf("NewFontSystem: %v", err)
	}
	defer fs.Close()

	var hotProviderCalls atomic.Int64
	prov := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			if req.Style.SizePx == 16 && req.Text == glyphs[0] && req.ColorMode == webglyph.ColorModeMono {
				hotProviderCalls.Add(1)
			}
			if req.ColorMode == webglyph.ColorModeColor {
				return makeColorResult(2, 2, [4]byte{1, 2, 3, 255}, 0, 2, 16, len(req.ClusterStarts))
			}
			return makeMonoResult(2, 2, 0x77, 0, 2, 16, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(prov)
	setWebGlyphBudgetForTest(fs, 64<<10, 256)

	// Constrain archive quota to 2 MiB so 500 glyphs across 12..64 px over 192
	// frames repeatedly hits the ceiling and exercises 75% sawtooth reclamation.
	const testArchiveCap = 2 << 20
	fs.webGlyph.mu.Lock()
	fs.webGlyph.maxArchiveBytes = testArchiveCap
	fs.webGlyph.mu.Unlock()

	// Seed a continuously hot 16 px epoch (both mono and color).
	hotMono, hotRes := fs.ResolveWebGlyph(makeWebRequest(glyphs[0], 16))
	hotColor, hotColorRes := fs.ResolveWebGlyph(makeColorWebRequest("😀", 16))
	if hotRes.Status != webglyph.StatusReady || hotColorRes.Status != webglyph.StatusReady {
		t.Fatalf("hot seed failed: mono=%+v color=%+v", hotRes, hotColorRes)
	}
	hotFace := hotMono.Face
	hotColorFace := hotColor.Face

	seenFaces := map[uint32]bool{hotFace: true, hotColorFace: true}
	evictedFaces := map[uint32]bool{}
	maxFaceSeen := max(hotFace, hotColorFace)
	prevBytes := 0
	sawtoothDrops := 0
	genStart := fs.Generation()

	gr := fs.NewGlyphRasterizer()
	defer gr.Close()

	const frames = 192
	for frame := range frames {
		// Keep the hot 16 px epochs warm every frame.
		hm, hmRes := fs.ResolveWebGlyph(makeWebRequest(glyphs[0], 16))
		if hmRes.Status != webglyph.StatusReady || hm.Face != hotFace {
			t.Fatalf("frame %d: hot mono epoch evicted/changed: got %+v want face %d", frame, hm, hotFace)
		}
		hc, hcRes := fs.ResolveWebGlyph(makeColorWebRequest("😀", 16))
		if hcRes.Status != webglyph.StatusReady || hc.Face != hotColorFace {
			t.Fatalf("frame %d: hot color epoch evicted/changed: got %+v want face %d", frame, hc, hotColorFace)
		}

		// Sweep continuously across 12..64 px (with fractional sub-steps).
		sz := float32(12) + float32(frame%105)*0.5
		if sz == 16 {
			sz = 16.75 // keep distinct sweep traffic without masking hot check
		}
		// Resolve all 500 CJK glyphs plus a color emoji at sz so the full
		// 500-glyph corpus cycles across 12..64 px over 192 frames.
		var sampleEnt WebGlyphEntry
		for k := range glyphCount {
			gText := glyphs[k]
			ent, res := fs.ResolveWebGlyph(makeWebRequest(gText, sz))
			if res.Status != webglyph.StatusReady {
				t.Fatalf("frame %d sz=%v glyph=%d status=%d, want StatusReady (0 StatusRejected)", frame, sz, k, res.Status)
			}
			if k == 0 {
				sampleEnt = ent
			}
			if evictedFaces[ent.Face] {
				t.Fatalf("frame %d: retired faceID %d was reused", frame, ent.Face)
			}
			if !seenFaces[ent.Face] {
				if ent.Face <= maxFaceSeen {
					t.Fatalf("frame %d: non-monotonic faceID %d <= %d", frame, ent.Face, maxFaceSeen)
				}
				maxFaceSeen = ent.Face
				seenFaces[ent.Face] = true
			}
		}
		// Exercise GlyphRasterizer on every newly allocated monotonic web faceID
		// and ensure r.states never grows with web face IDs.
		if _, _, _, ok := gr.RasterizeGlyph(scene.GlyphKey{Face: sampleEnt.Face, Glyph: sampleEnt.Glyph, Size: sz}); !ok {
			t.Fatalf("frame %d: GlyphRasterizer failed for live web face %d", frame, sampleEnt.Face)
		}
		cEnt, cRes := fs.ResolveWebGlyph(makeColorWebRequest(fmt.Sprintf("😀%d", frame%8), sz))
		if cRes.Status != webglyph.StatusReady {
			t.Fatalf("frame %d color sz=%v status=%d, want StatusReady", frame, sz, cRes.Status)
		}
		if evictedFaces[cEnt.Face] {
			t.Fatalf("frame %d: retired color faceID %d was reused", frame, cEnt.Face)
		}
		if !seenFaces[cEnt.Face] {
			if cEnt.Face <= maxFaceSeen {
				t.Fatalf("frame %d: non-monotonic color faceID %d <= %d", frame, cEnt.Face, maxFaceSeen)
			}
			maxFaceSeen = cEnt.Face
			seenFaces[cEnt.Face] = true
		}

		fs.webGlyph.mu.Lock()
		curBytes := fs.webGlyph.archiveBytes
		if curBytes > testArchiveCap {
			fs.webGlyph.mu.Unlock()
			t.Fatalf("frame %d: archiveBytes %d exceeded cap %d", frame, curBytes, testArchiveCap)
		}
		if curBytes < prevBytes {
			sawtoothDrops++
			if curBytes > (testArchiveCap/4)*3+64<<10 {
				fs.webGlyph.mu.Unlock()
				t.Fatalf("frame %d: sawtooth drop left archiveBytes=%d too far above 75%% watermark (%d)", frame, curBytes, (testArchiveCap/4)*3)
			}
		}
		prevBytes = curBytes
		for f := range seenFaces {
			if spec := fs.rasterSpecs.get(f); spec != nil && spec.web == nil && spec.webEvicted {
				evictedFaces[f] = true
			}
		}
		if frame%32 == 0 {
			assertWebArchiveAccountingLocked(t, fs.webGlyph)
		}
		fs.webGlyph.mu.Unlock()
	}

	fs.webGlyph.mu.Lock()
	assertWebArchiveAccountingLocked(t, fs.webGlyph)
	fs.webGlyph.mu.Unlock()

	if sawtoothDrops < 2 {
		t.Fatalf("expected repeated sawtooth cold-epoch evictions, got %d drops", sawtoothDrops)
	}
	if fs.Generation() <= genStart {
		t.Fatalf("Generation did not advance after cold-epoch evictions: %d -> %d", genStart, fs.Generation())
	}
	if hotProviderCalls.Load() != 1 {
		t.Fatalf("hot 16 px glyph was re-fetched %d times, want 1 (zero eviction)", hotProviderCalls.Load())
	}
	if len(evictedFaces) == 0 {
		t.Fatal("expected cold epochs to be retired")
	}
	// Verify retired face IDs detach their epoch spec for GC, keep
	// GlyphSubpixelPhases == false, fail closed on every lookup path, and never
	// grow GlyphRasterizer.states.
	for f := range evictedFaces {
		spec := fs.rasterSpecs.get(f)
		if spec == nil || spec.web != nil || !spec.webEvicted {
			t.Fatalf("retired face %d spec = %+v, want evicted sentinel with web==nil and webEvicted==true", f, spec)
		}
		if fs.GlyphSubpixelPhases(f) || gr.GlyphSubpixelPhases(f) {
			t.Fatalf("retired web face %d reported GlyphSubpixelPhases == true, want false", f)
		}
		k := scene.GlyphKey{Face: f, Glyph: 1, Size: 20}
		if _, _, _, ok := fs.RasterizeGlyph(k); ok {
			t.Fatalf("retired face %d still succeeded RasterizeGlyph", f)
		}
		if _, _, _, ok := gr.RasterizeGlyph(k); ok {
			t.Fatalf("retired face %d still succeeded GlyphRasterizer.RasterizeGlyph", f)
		}
		if _, _, _, _, ok := fs.GlyphInkBounds(k); ok {
			t.Fatalf("retired face %d still succeeded GlyphInkBounds", f)
		}
		if _, ok := fs.ColorGlyph(f, 1, 20); ok {
			t.Fatalf("retired face %d still succeeded ColorGlyph", f)
		}
	}
	if len(gr.states) != 0 {
		t.Fatalf("GlyphRasterizer.states grew to %d across continuous web evictions, want 0", len(gr.states))
	}
	// Hot faces remain fully drawable.
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: hotFace, Glyph: hotMono.Glyph, Size: 16}); !ok {
		t.Fatal("hot mono face became undrawable")
	}
	if _, ok := fs.ColorGlyph(hotColorFace, hotColor.Glyph, 16); !ok {
		t.Fatal("hot color face became undrawable")
	}
}

func TestWebGlyphEvictionFailClosedAndInFlightRerasterize(t *testing.T) {
	t.Run("zero_quota_and_single_epoch_overflow_fail_closed", func(t *testing.T) {
		fs, err := NewFontSystem(Options{})
		if err != nil {
			t.Fatalf("NewFontSystem: %v", err)
		}
		defer fs.Close()
		fs.SetWebGlyphProvider(&fakeWebGlyphProvider{
			fn: func(req webglyph.Request) webglyph.Result {
				return makeMonoResult(2, 2, 0x44, 0, 2, 6, len(req.ClusterStarts))
			},
		})
		// maxEpochs == 0 fails closed with zero side effects.
		fs.webGlyph.mu.Lock()
		fs.webGlyph.maxEpochs = 0
		fs.webGlyph.mu.Unlock()
		if e, r := fs.ResolveWebGlyph(makeWebRequest("z", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
			t.Fatalf("maxEpochs=0 got (%+v, %+v), want StatusRejected", e, r)
		}
		fs.webGlyph.mu.Lock()
		fs.webGlyph.maxEpochs = defaultMaxWebGlyphEpochs
		fs.webGlyph.maxArchiveBytes = 64 // smaller than single epoch charge
		fs.webGlyph.mu.Unlock()
		if e, r := fs.ResolveWebGlyph(makeWebRequest("z", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
			t.Fatalf("tiny maxArchiveBytes got (%+v, %+v), want StatusRejected", e, r)
		}

		// MaxEpochs eviction without byte overflow evicts exactly the coldest epoch.
		fs.webGlyph.mu.Lock()
		fs.webGlyph.maxArchiveBytes = maxWebGlyphArchiveBytes
		fs.webGlyph.maxEpochs = 2
		fs.webGlyph.mu.Unlock()
		e12, r12 := fs.ResolveWebGlyph(makeWebRequest("a", 12))
		e14, r14 := fs.ResolveWebGlyph(makeWebRequest("a", 14))
		if r12.Status != webglyph.StatusReady || r14.Status != webglyph.StatusReady {
			t.Fatalf("seed 2 epochs failed: %+v %+v", r12, r14)
		}
		// Touch e12 via inkBounds so e14 becomes the LRU tail.
		if _, _, _, _, ok := fs.GlyphInkBounds(scene.GlyphKey{Face: e12.Face, Glyph: e12.Glyph, Size: 12}); !ok {
			t.Fatal("GlyphInkBounds on e12 failed")
		}
		e18, r18 := fs.ResolveWebGlyph(makeWebRequest("a", 18))
		if r18.Status != webglyph.StatusReady || e18.Face <= e14.Face {
			t.Fatalf("3rd epoch under maxEpochs=2 failed: (%+v, %+v)", e18, r18)
		}
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: e14.Face, Glyph: e14.Glyph, Size: 14}); ok {
			t.Fatal("coldest epoch e14 was not evicted")
		}
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: e12.Face, Glyph: e12.Glyph, Size: 12}); !ok {
			t.Fatal("touched epoch e12 was wrongly evicted")
		}
	})

	t.Run("inflight_rerasterize_skips_bitmap_writeback_after_eviction", func(t *testing.T) {
		for _, colorMode := range []bool{false, true} {
			name := "mono"
			if colorMode {
				name = "color"
			}
			t.Run(name, func(t *testing.T) {
				fs, err := NewFontSystem(Options{})
				if err != nil {
					t.Fatalf("NewFontSystem: %v", err)
				}
				defer fs.Close()

				rerasterEntered := make(chan struct{})
				rerasterRelease := make(chan struct{})
				var blockOnReraster atomic.Bool
				prov := &fakeWebGlyphProvider{
					fn: func(req webglyph.Request) webglyph.Result {
						if blockOnReraster.Load() && req.Style.SizePx == 12 {
							close(rerasterEntered)
							<-rerasterRelease
						}
						if req.ColorMode == webglyph.ColorModeColor {
							return makeColorResult(2, 2, [4]byte{3, 4, 5, 255}, 0, 2, 6, len(req.ClusterStarts))
						}
						return makeMonoResult(2, 2, 0x66, 0, 2, 6, len(req.ClusterStarts))
					},
				}
				fs.SetWebGlyphProvider(prov)
				setWebGlyphBudgetForTest(fs, defaultWebGlyphBitmapBytes, 64)
				fs.webGlyph.mu.Lock()
				fs.webGlyph.maxEpochs = 1
				fs.webGlyph.mu.Unlock()

				req12 := makeWebRequest("x", 12)
				if colorMode {
					req12 = makeColorWebRequest("x", 12)
				}
				e12, r12 := fs.ResolveWebGlyph(req12)
				if r12.Status != webglyph.StatusReady {
					t.Fatalf("seed 12px failed: %+v", r12)
				}
				// Drop bitmap from LRU so next lookup triggers unlocked rerasterize.
				fs.webGlyph.mu.Lock()
				fs.webGlyph.bitmaps.clear()
				fs.webGlyph.mu.Unlock()

				blockOnReraster.Store(true)
				done := make(chan bool, 1)
				go func() {
					if colorMode {
						_, ok := fs.ColorGlyph(e12.Face, e12.Glyph, 12)
						done <- ok
					} else {
						_, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: e12.Face, Glyph: e12.Glyph, Size: 12})
						done <- ok
					}
				}()

				<-rerasterEntered
				// While rerasterize is in-flight without locks, evict the 12 px epoch
				// by admitting a 20 px epoch under maxEpochs=1.
				e20, r20 := fs.ResolveWebGlyph(makeWebRequest("y", 20))
				if r20.Status != webglyph.StatusReady || e20.Face <= e12.Face {
					close(rerasterRelease)
					t.Fatalf("evicting resolve failed: (%+v, %+v)", e20, r20)
				}
				close(rerasterRelease)
				if ok := <-done; !ok {
					t.Fatal("in-flight rerasterize failed unexpectedly")
				}

				// The evicted epoch's bitmap must NOT have been written back into s.bitmaps.
				fs.webGlyph.mu.Lock()
				_, leaked := fs.webGlyph.bitmaps.get(webBitmapKey{face: e12.Face, gid: uint16(e12.Glyph)})
				fs.webGlyph.mu.Unlock()
				if leaked {
					t.Fatal("in-flight rerasterize wrote bitmap of evicted epoch back into bitmaps LRU")
				}
				// Subsequent lookup sees ep.evicted and fails closed.
				if colorMode {
					if _, ok := fs.ColorGlyph(e12.Face, e12.Glyph, 12); ok {
						t.Fatal("evicted color epoch remained readable")
					}
				} else {
					if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: e12.Face, Glyph: e12.Glyph, Size: 12}); ok {
						t.Fatal("evicted mono epoch remained readable")
					}
				}
			})
		}
	})

	t.Run("selection_negcache_mutual_exclusion_across_eviction", func(t *testing.T) {
		for _, readyFirst := range []bool{false, true} {
			name := "neg_then_ready"
			if readyFirst {
				name = "ready_then_neg"
			}
			t.Run(name, func(t *testing.T) {
				fs, err := NewFontSystem(Options{})
				if err != nil {
					t.Fatalf("NewFontSystem: %v", err)
				}
				defer fs.Close()

				bothInProvider := make(chan struct{})
				firstEntered := make(chan struct{})
				releaseSecond := make(chan struct{})
				var seq atomic.Int32
				prov := &fakeWebGlyphProvider{
					fn: func(req webglyph.Request) webglyph.Result {
						if req.Text != "racekey" {
							return makeMonoResult(2, 2, 0x33, 0, 2, 6, len(req.ClusterStarts))
						}
						n := seq.Add(1)
						switch n {
						case 1:
							close(firstEntered)
							<-bothInProvider
							if readyFirst {
								return makeMonoResult(2, 2, 0x44, 0, 2, 6, len(req.ClusterStarts))
							}
							return webglyph.Result{
								Status:          webglyph.StatusNoInk,
								Ascent:          4,
								Descent:         2,
								Advance:         6,
								ClusterPrefixes: []float32{0, 6},
							}
						case 2:
							<-firstEntered
							close(bothInProvider)
							<-releaseSecond
							if readyFirst {
								return webglyph.Result{
									Status:          webglyph.StatusNoInk,
									Ascent:          4,
									Descent:         2,
									Advance:         6,
									ClusterPrefixes: []float32{0, 6},
								}
							}
							return makeMonoResult(2, 2, 0x55, 0, 2, 6, len(req.ClusterStarts))
						default:
							return makeMonoResult(2, 2, 0x66, 0, 2, 6, len(req.ClusterStarts))
						}
					},
				}
				fs.SetWebGlyphProvider(prov)
				fs.webGlyph.mu.Lock()
				fs.webGlyph.maxEpochs = 1
				fs.webGlyph.mu.Unlock()

				req := makeWebRequest("racekey", 16)
				req.ClusterStarts = []uint32{0}
				done := make(chan webglyph.Result, 2)
				for range 2 {
					go func() {
						_, r := fs.ResolveWebGlyph(req)
						done <- r
					}()
				}

				// Wait until whichever goroutine won seq==1 commits (negCache or selection),
				// then release seq==2 to commit concurrently against that state.
				<-done
				close(releaseSecond)
				<-done

				// Verify selection holds the ready entry and negCache has no stale entry for the same key.
				key := encodeWebGlyphKey(req)
				fs.webGlyph.mu.Lock()
				_, inSel := fs.webGlyph.selection[key]
				_, inNeg := fs.webGlyph.negCache[key]
				negBytes := fs.webGlyph.negBytes
				fs.webGlyph.mu.Unlock()
				if !inSel || inNeg || negBytes != 0 {
					t.Fatalf("after concurrent race: inSel=%v inNeg=%v negBytes=%d, want true/false/0", inSel, inNeg, negBytes)
				}

				// Evict the 16 px epoch under maxEpochs=1 via a 24 px glyph, then
				// re-resolve req and verify it does NOT surface a stale StatusNoInk.
				if _, r := fs.ResolveWebGlyph(makeWebRequest("evict", 24)); r.Status != webglyph.StatusReady {
					t.Fatalf("evicting resolve failed: %+v", r)
				}
				ent, res := fs.ResolveWebGlyph(req)
				if res.Status != webglyph.StatusReady || ent.Face == 0 {
					t.Fatalf("after cold eviction re-resolve = (%+v, %+v), want StatusReady (not stale StatusNoInk)", ent, res)
				}
			})
		}
	})
}
