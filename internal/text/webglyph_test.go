package text

import (
	"bytes"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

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
	}

	genBefore := fs.Generation()
	monoEntry, monoRes := fs.ResolveWebGlyph(monoReq)
	if monoRes.Status != webglyph.StatusReady || monoEntry.Face == 0 || monoEntry.Glyph != 1 || monoEntry.Color {
		t.Fatalf("mono ResolveWebGlyph = (%+v, %+v)", monoEntry, monoRes)
	}
	if fs.Generation() != genBefore+1 {
		t.Fatalf("first mono epoch did not increment Generation: got %d want %d", fs.Generation(), genBefore+1)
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

	// Exercise Italic, RightToLeft, and DPR=0 key canonicalization and confirm distinct allocations.
	styledReq := makeWebRequest("A", 16)
	styledReq.Style.Italic = true
	styledReq.Style.DPR = 0
	styledReq.RightToLeft = true
	styledEntry, styledRes := fs.ResolveWebGlyph(styledReq)
	if styledRes.Status != webglyph.StatusReady || styledEntry == monoEntry {
		t.Fatalf("styled mono resolve = (%+v, %+v), want distinct entry from %+v", styledEntry, styledRes, monoEntry)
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
	fs.webGlyph.bitmapBudget = 16 // keep full rollover run memory tiny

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

	// Verify inkCache actually holds gid 1 and 0xFFFE in both epoch.ink and GlyphRasterizer.states.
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
		if ent := gr.states[firstEntry.Face-1].ink.get(font.GID(gid)); ent == nil || !ent.cached || !ent.ok {
			t.Fatalf("GlyphRasterizer inkCache miss for gid=%d", gid)
		}
	}

	// Also verify color epoch seals at 0xFFFE and opens a new faceID.
	colorProv := &fakeWebGlyphProvider{
		fn: func(req webglyph.Request) webglyph.Result {
			return makeColorResult(1, 1, [4]byte{1, 2, 3, 255}, 0, 1, 4, len(req.ClusterStarts))
		},
	}
	fs.SetWebGlyphProvider(colorProv)
	c1, _ := fs.ResolveWebGlyph(makeWebRequest("c1", 12))
	fs.webGlyph.mu.Lock()
	fs.webGlyph.active[1].nextGID = webGlyphMaxGID + 1
	fs.webGlyph.mu.Unlock()
	c2, c2Res := fs.ResolveWebGlyph(makeWebRequest("c2", 12))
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
				return makeMonoResult(10, 10, 0x55, 0, 10, 10, len(req.ClusterStarts)) // 100 B > budget 64
			case "c1", "c2":
				fill := [4]byte{1, 2, 3, 255}
				if req.Text == "c2" {
					fill = [4]byte{4, 5, 6, 255}
				}
				return makeColorResult(4, 4, fill, 0, 4, 8, len(req.ClusterStarts)) // 64 B == budget
			default:
				return makeMonoResult(6, 6, req.Text[0], 0, 6, 6, len(req.ClusterStarts)) // 36 B
			}
		},
	}
	fs.SetWebGlyphProvider(provA)
	fs.webGlyph.bitmapBudget = 64

	aReq := makeWebRequest("A", 16)
	bReq := makeWebRequest("B", 16)
	aEntry, _ := fs.ResolveWebGlyph(aReq) // 36 B
	bEntry, _ := fs.ResolveWebGlyph(bReq) // 72 B -> evicts A

	// Re-rasterizing evicted A via FontSystem invokes provA again and returns exact pixels.
	maskA, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: aEntry.Face, Glyph: aEntry.Glyph, Size: 16})
	if !ok || maskA.Pix[0] != 'A' {
		t.Fatalf("rerasterize A failed: ok=%v", ok)
	}
	// Now B was evicted by re-inserted A; switch provider and even clear it.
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

	// Old archived face B must still re-rasterize using provA (not provB).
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

	// Color bitmap LRU eviction and re-rasterization.
	c1Entry, _ := fs.ResolveWebGlyph(makeWebRequest("c1", 16))
	_, _ = fs.ResolveWebGlyph(makeWebRequest("c2", 16)) // evicts c1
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
	fs.webGlyph.bitmapBudget = 0
	fs.webGlyph.mu.Lock()
	fs.webGlyph.bitmaps.clear()
	fs.webGlyph.mu.Unlock()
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
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4}
			case "sp":
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4, ClusterPrefixes: []float32{0, 2, 4}}
			case "badnoink_pix":
				return webglyph.Result{Status: webglyph.StatusNoInk, Pixels: []byte{1}, Advance: 4}
			case "badnoink_pref":
				return webglyph.Result{Status: webglyph.StatusNoInk, Advance: 4, ClusterPrefixes: []float32{0, 3}}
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

	// Nil/invalid requests before setting provider.
	if e, r := fs.ResolveWebGlyph(webglyph.Request{}); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("invalid req = (%+v, %+v)", e, r)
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

	wantStatuses := []struct {
		text string
		want webglyph.Status
	}{
		{"s", webglyph.StatusNoInk},
		{"sp", webglyph.StatusNoInk},
		{"badnoink_pix", webglyph.StatusRejected},
		{"badnoink_pref", webglyph.StatusRejected},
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

	// Negative cache overflow clears safely without panic.
	for i := range maxWebGlyphNegEntries + 4 {
		fs.webGlyph.recordNegative(fs.webGlyph.providerGen, fmt.Sprintf("neg-%d", i), webglyph.StatusNoInk)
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

	// Epoch quota exhaustion fails closed without overwriting old epochs.
	fs.webGlyph.maxEpochs = fs.webGlyph.epochCount
	fs.webGlyph.mu.Lock()
	fs.webGlyph.active = [2]*webGlyphEpoch{}
	fs.webGlyph.mu.Unlock()
	if e, r := fs.ResolveWebGlyph(makeWebRequest("over", 16)); r.Status != webglyph.StatusRejected || e.Face != 0 {
		t.Fatalf("epoch quota exhaustion did not fail closed: (%+v, %+v)", e, r)
	}
	if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: u1.Face, Glyph: u1.Glyph, Size: 16}); !ok {
		t.Fatal("epoch quota exhaustion corrupted previously archived face")
	}

	// Global faceID exhaustion fails closed for both web glyph and normal register.
	fs.webGlyph.maxEpochs++
	fs.mu.Lock()
	savedNext := fs.nextFaceID
	savedFaces := fs.faces
	fs.nextFaceID = maxGlobalFaceID
	rec := &faceRec{family: "LimitTest", path: "mem:limit", weight: WeightRegular}
	gotRec := fs.register(rec)
	if gotRec.id != 0 {
		fs.mu.Unlock()
		t.Fatalf("register wrapped or succeeded at maxGlobalFaceID: id=%d", gotRec.id)
	}
	if _, exists := fs.recs[recKey{path: "mem:limit"}]; exists {
		fs.mu.Unlock()
		t.Fatal("failed register polluted fs.recs")
	}
	fs.mu.Unlock()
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
			default:
				return makeMonoResult(2, 2, 0x55, 0, 2, 4, len(req.ClusterStarts))
			}
		},
	}
	fs.SetWebGlyphProvider(prov)
	fs.webGlyph.bitmapBudget = 0 // force rerasterization on every lookup

	entry, res := fs.ResolveWebGlyph(makeWebRequest("x", 16))
	if res.Status != webglyph.StatusReady {
		t.Fatalf("initial resolve failed: %+v", res)
	}
	for _, m := range []int32{1, 2, 3} {
		mode.Store(m)
		if _, _, _, ok := fs.RasterizeGlyph(scene.GlyphKey{Face: entry.Face, Glyph: entry.Glyph, Size: 16}); ok {
			t.Fatalf("mode=%d rerasterize unexpectedly accepted mismatched payload", m)
		}
	}

	// Also verify color rerasterization rejects mismatched status/channel/size.
	mode.Store(2)
	cEntry, cRes := fs.ResolveWebGlyph(makeWebRequest("c", 16))
	if cRes.Status != webglyph.StatusReady || !cEntry.Color {
		t.Fatalf("initial color resolve failed: (%+v, %+v)", cEntry, cRes)
	}
	for _, m := range []int32{0, 1} {
		mode.Store(m)
		if _, ok := fs.ColorGlyph(cEntry.Face, cEntry.Glyph, 16); ok {
			t.Fatalf("mode=%d color rerasterize unexpectedly accepted mismatched payload", m)
		}
	}

	// Close invalidates all web glyph entry points safely.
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
	if _, ok := fs.ColorGlyph(entry.Face, entry.Glyph, 16); ok {
		t.Fatal("ColorGlyph after Close must return false")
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
	fs.webGlyph.bitmapBudget = 64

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
				entry, res := fs.ResolveWebGlyph(makeWebRequest(txt, 14))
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
