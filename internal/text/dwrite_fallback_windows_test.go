//go:build windows && (amd64 || arm64)

package text

import (
	"sync"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/linuxsong/ambi/internal/scene"
)

// Independently encoded RFC 4122 / Windows SDK interface GUIDs so tests verify
// production IID constants rather than comparing them only against themselves.
var (
	testIIDIUnknown = windows.GUID{
		Data1: 0x00000000,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	testIIDIDWriteTextAnalysisSource = windows.GUID{
		Data1: 0x688e1a58,
		Data2: 0x5094,
		Data3: 0x47c8,
		Data4: [8]byte{0xad, 0xc8, 0xfb, 0xce, 0xa6, 0x0a, 0xe9, 0x2b},
	}
	testIIDIDWriteFontFallback = windows.GUID{
		Data1: 0xefa008f9,
		Data2: 0xf7a1,
		Data3: 0x48bf,
		Data4: [8]byte{0xb0, 0x5c, 0xf2, 0x24, 0x71, 0x3c, 0xc0, 0xff},
	}
	testIIDUnknownOther = windows.GUID{
		Data1: 0x12345678,
		Data2: 0x9abc,
		Data3: 0xdef0,
		Data4: [8]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88},
	}
)

func TestDWriteTextAnalysisSourceCOM(t *testing.T) {
	baseSources := dwActiveTextSources.Load()

	textU16 := utf16.Encode([]rune{0x13000, 'A'}) // 3 UTF-16 code units
	locU16, err := windows.UTF16FromString("zh-Hans")
	if err != nil {
		t.Fatal(err)
	}
	src, err := newDWTextSourceNative(textU16, locU16, dwReadingDirectionLeftToRight)
	if err != nil || src == 0 {
		t.Fatalf("newDWTextSourceNative failed: %v", err)
	}
	if got := dwActiveTextSources.Load(); got != baseSources+1 {
		comRelease(src)
		t.Fatalf("active text sources = %d, want %d", got, baseSources+1)
	}

	// Cross-check production IIDs against independently encoded test GUIDs and
	// pass the test GUIDs to QueryInterface to avoid self-verifying constants.
	if iidIUnknown != testIIDIUnknown {
		comRelease(src)
		t.Fatalf("iidIUnknown = %v, want %v", iidIUnknown, testIIDIUnknown)
	}
	if iidIDWriteTextAnalysisSource != testIIDIDWriteTextAnalysisSource {
		comRelease(src)
		t.Fatalf("iidIDWriteTextAnalysisSource = %v, want %v", iidIDWriteTextAnalysisSource, testIIDIDWriteTextAnalysisSource)
	}
	for _, iid := range []windows.GUID{testIIDIUnknown, testIIDIDWriteTextAnalysisSource} {
		var out uintptr
		hr := comCall(src, 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out)))
		if hr != dwHROK || out != src {
			comRelease(src)
			t.Fatalf("QueryInterface(%v): hr=0x%x out=0x%x want src=0x%x", iid, hr, out, src)
		}
		if rem := comCall(src, 2); rem != 1 {
			comRelease(src)
			t.Fatalf("Release after QueryInterface = %d, want 1", rem)
		}
	}

	// Unknown IID returns E_NOINTERFACE and zeroes out; nil args return E_POINTER.
	out := uintptr(0xdeadbeef)
	if hr := comCall(src, 0, uintptr(unsafe.Pointer(&testIIDUnknownOther)), uintptr(unsafe.Pointer(&out))); hr != dwHRNoInterface || out != 0 {
		comRelease(src)
		t.Fatalf("QueryInterface(unknown): hr=0x%x out=0x%x", hr, out)
	}
	if hr := comCall(src, 0, uintptr(unsafe.Pointer(&iidIUnknown)), 0); hr != dwHRPointer {
		comRelease(src)
		t.Fatalf("QueryInterface(nil out): hr=0x%x", hr)
	}
	out = 0xdeadbeef
	if hr := comCall(src, 0, 0, uintptr(unsafe.Pointer(&out))); hr != dwHRPointer || out != 0 {
		comRelease(src)
		t.Fatalf("QueryInterface(nil iid): hr=0x%x out=0x%x", hr, out)
	}

	// GetTextAtPosition: verify valid positions, high-32-bit truncation, and EOF.
	var textPtr uintptr
	var textLen uint32
	dirtyPos1 := uintptr(1) | (uintptr(0x12345678) << 32)
	if hr := comCall(src, 3, dirtyPos1, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); hr != dwHROK || textPtr == 0 || textLen != 2 {
		comRelease(src)
		t.Fatalf("GetTextAtPosition(1): hr=0x%x ptr=0x%x len=%d", hr, textPtr, textLen)
	}
	gotSlice := unsafe.Slice((*uint16)(nativePtr(textPtr)), textLen)
	if gotSlice[0] != 0xDC00 || gotSlice[1] != 'A' {
		comRelease(src)
		t.Fatalf("GetTextAtPosition(1) data = %x, want [dc00 0041]", gotSlice)
	}
	if hr := comCall(src, 3, 3, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); hr != dwHROK || textPtr != 0 || textLen != 0 {
		comRelease(src)
		t.Fatalf("GetTextAtPosition(EOF): hr=0x%x ptr=0x%x len=%d", hr, textPtr, textLen)
	}

	// GetTextBeforePosition: pos=0 -> NULL, pos=2 -> first 2 units, pos=4 -> NULL.
	if hr := comCall(src, 4, 0, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); hr != dwHROK || textPtr != 0 || textLen != 0 {
		comRelease(src)
		t.Fatalf("GetTextBeforePosition(0): hr=0x%x ptr=0x%x len=%d", hr, textPtr, textLen)
	}
	if hr := comCall(src, 4, 2, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); hr != dwHROK || textPtr == 0 || textLen != 2 {
		comRelease(src)
		t.Fatalf("GetTextBeforePosition(2): hr=0x%x ptr=0x%x len=%d", hr, textPtr, textLen)
	}
	beforeSlice := unsafe.Slice((*uint16)(nativePtr(textPtr)), textLen)
	if beforeSlice[0] != 0xD80C || beforeSlice[1] != 0xDC00 {
		comRelease(src)
		t.Fatalf("GetTextBeforePosition(2) data = %x, want [d80c dc00]", beforeSlice)
	}
	if hr := comCall(src, 4, 4, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); hr != dwHROK || textPtr != 0 || textLen != 0 {
		comRelease(src)
		t.Fatalf("GetTextBeforePosition(4): hr=0x%x ptr=0x%x len=%d", hr, textPtr, textLen)
	}

	// GetParagraphReadingDirection (slot 5).
	if dir := uint32(comCall(src, 5)); dir != dwReadingDirectionLeftToRight {
		comRelease(src)
		t.Fatalf("GetParagraphReadingDirection = %d, want 0", dir)
	}

	// GetLocaleName (slot 6): textLength comes before localeName.
	var locLen uint32
	var locPtr uintptr
	if hr := comCall(src, 6, 1, uintptr(unsafe.Pointer(&locLen)), uintptr(unsafe.Pointer(&locPtr))); hr != dwHROK || locLen != 2 || locPtr == 0 {
		comRelease(src)
		t.Fatalf("GetLocaleName(1): hr=0x%x len=%d ptr=0x%x", hr, locLen, locPtr)
	}
	if gotLoc := windows.UTF16PtrToString((*uint16)(nativePtr(locPtr))); gotLoc != "zh-Hans" {
		comRelease(src)
		t.Fatalf("GetLocaleName(1) = %q, want zh-Hans", gotLoc)
	}

	// GetNumberSubstitution (slot 7): textLength comes before numberSubstitution.
	var subLen uint32
	subPtr := uintptr(0xdeadbeef)
	if hr := comCall(src, 7, 0, uintptr(unsafe.Pointer(&subLen)), uintptr(unsafe.Pointer(&subPtr))); hr != dwHROK || subLen != 3 || subPtr != 0 {
		comRelease(src)
		t.Fatalf("GetNumberSubstitution(0): hr=0x%x len=%d ptr=0x%x", hr, subLen, subPtr)
	}

	// Null output pointers on slots 3, 4, 6, and 7 must return E_POINTER.
	for _, tc := range []struct {
		name string
		slot int
		a, b uintptr
	}{
		{"GetTextAtPosition_nil_text", 3, 0, uintptr(unsafe.Pointer(&textLen))},
		{"GetTextAtPosition_nil_len", 3, uintptr(unsafe.Pointer(&textPtr)), 0},
		{"GetTextBeforePosition_nil_text", 4, 0, uintptr(unsafe.Pointer(&textLen))},
		{"GetTextBeforePosition_nil_len", 4, uintptr(unsafe.Pointer(&textPtr)), 0},
		{"GetLocaleName_nil_len", 6, 0, uintptr(unsafe.Pointer(&locPtr))},
		{"GetLocaleName_nil_name", 6, uintptr(unsafe.Pointer(&locLen)), 0},
		{"GetNumberSubstitution_nil_len", 7, 0, uintptr(unsafe.Pointer(&subPtr))},
		{"GetNumberSubstitution_nil_sub", 7, uintptr(unsafe.Pointer(&subLen)), 0},
	} {
		if hr := comCall(src, tc.slot, 0, tc.a, tc.b); hr != dwHRPointer {
			comRelease(src)
			t.Fatalf("%s: hr=0x%x, want E_POINTER (0x%x)", tc.name, hr, dwHRPointer)
		}
	}

	// Concurrent AddRef / Release stress followed by deterministic final release.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				comCall(src, 1) // AddRef
				comCall(src, 2) // Release
			}
		})
	}
	wg.Wait()

	if rem := comCall(src, 2); rem != 0 {
		t.Fatalf("final Release = %d, want 0", rem)
	}
	if got := dwActiveTextSources.Load(); got != baseSources {
		t.Fatalf("leaked text sources after final Release: got %d, want %d", got, baseSources)
	}
}

func TestDWriteFallbackMapCharacters(t *testing.T) {
	baseFallbacks := dwActiveFontFallbacks.Load()
	baseSources := dwActiveTextSources.Load()

	// 1. Verify GetSystemFontFallback slot returns a genuine IDWriteFontFallback.
	fb := newDWFontFallback()
	if fb == nil {
		t.Fatal("newDWFontFallback returned nil on Windows")
	}
	var qiOut uintptr
	hr := comCall(fb.ref.ptr.Load(), dwSlotQueryInterface, uintptr(unsafe.Pointer(&testIIDIDWriteFontFallback)), uintptr(unsafe.Pointer(&qiOut)))
	if hr != dwHROK || qiOut == 0 {
		fb.close()
		t.Fatalf("QueryInterface(IID_IDWriteFontFallback) failed: hr=0x%x out=0x%x", hr, qiOut)
	}
	comRelease(qiOut)
	fb.close()
	fb.close()
	if dwActiveFontFallbacks.Load() != baseFallbacks {
		t.Fatalf("IDWriteFontFallback leaked after close: got %d, want %d", dwActiveFontFallbacks.Load(), baseFallbacks)
	}

	// 2. Verify AMBI_TEXT_ENGINE=gotext isolates DirectWrite fallback completely.
	t.Setenv(dwTextEngineEnv, "gotext")
	fsGo, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	defer fsGo.Close()
	if fsGo.directWrite {
		t.Fatal("AMBI_TEXT_ENGINE=gotext must disable directWrite")
	}
	// Candidate scripts typically installed on Windows 10/11 (SegUIHis.ttf,
	// SimSunB.ttf, Sylfaen.ttf) but absent from the static windowsFonts table.
	rareCandidates := []struct {
		name  string
		first rune
		peer  rune
	}{
		{"EgyptianHieroglyph", 0x13000, 0x13001}, // SegUIHis.ttf (surrogate pair)
		{"Gothic", 0x10330, 0x10331},             // SegUIHis.ttf (surrogate pair)
		{"Syriac", 0x0710, 0x0712},               // SegUIHis.ttf (BMP)
		{"CJKExtB", 0x20000, 0x20001},            // SimSunB.ttf (surrogate pair)
		{"Georgian", 0x10D0, 0x10D1},             // Sylfaen.ttf (BMP)
	}
	goMissing := make(map[string]bool, len(rareCandidates))
	for _, c := range rareCandidates {
		p := fsGo.Layout(string(c.first), Style{Size: 16}, LayoutOptions{})
		if len(p.Lines) == 1 && len(p.Lines[0].Glyphs) == 1 && p.Lines[0].Glyphs[0].ID == 0 {
			goMissing[c.name] = true
		}
	}
	fsGo.mu.Lock()
	hasGoFallback := fsGo.dwFallback != nil
	fsGo.mu.Unlock()
	if hasGoFallback {
		t.Fatal("AMBI_TEXT_ENGINE=gotext must not allocate dwFallback state")
	}
	if dwActiveFontFallbacks.Load() != baseFallbacks || dwActiveTextSources.Load() != baseSources {
		t.Fatalf("AMBI_TEXT_ENGINE=gotext leaked COM state: fallbacks=%d sources=%d",
			dwActiveFontFallbacks.Load()-baseFallbacks, dwActiveTextSources.Load()-baseSources)
	}

	// 3. With DirectWrite enabled, rare scripts outside the static chain resolve
	// dynamically via MapCharacters, rasterize via dwFace, and hit 0 COM calls on
	// repeated queries.
	t.Setenv(dwTextEngineEnv, "")
	fs, err := NewFontSystem(Options{System: true})
	if err != nil {
		t.Fatal(err)
	}
	if !fs.directWrite {
		fs.Close()
		t.Fatal("expected DirectWrite enabled on Windows")
	}
	rast := fs.NewGlyphRasterizer()

	matched := 0
	var matchedRune rune
	var retainedFace uint32
	var retainedGlyph uint32
	var retainedRef *dwReleaseRefs
	for _, c := range rareCandidates {
		if !goMissing[c.name] {
			continue
		}
		p1 := fs.Layout(string(c.first), Style{Size: 20}, LayoutOptions{})
		if len(p1.Lines) != 1 || len(p1.Lines[0].Glyphs) != 1 {
			t.Fatalf("%s: unexpected layout %+v", c.name, p1.Lines)
		}
		g1 := p1.Lines[0].Glyphs[0]
		if g1.ID == 0 {
			t.Logf("%s (U+%04X): no installed system fallback font on this host", c.name, c.first)
			continue
		}
		matched++

		fs.mu.Lock()
		rec := fs.faces[g1.Face-1]
		hasDW := rec != nil && rec.dw != nil
		var ref *dwReleaseRefs
		if rec != nil && rec.dw != nil {
			ref = rec.dw.releaseRefs()
		}
		comBefore := uint64(0)
		loadsBefore := uint64(0)
		if fs.dwFallback != nil {
			comBefore = fs.dwFallback.cache.comCalls
			loadsBefore = fs.dwFallback.cache.fileLoads
		}
		fs.mu.Unlock()
		if !hasDW {
			t.Fatalf("%s: dynamically resolved face %d did not assemble dwFace", c.name, g1.Face)
		}
		if retainedRef == nil {
			matchedRune = c.first
			retainedFace = g1.Face
			retainedGlyph = g1.ID
			retainedRef = ref
		}

		// Verify rasterization through the lock-free GlyphRasterizer.
		key := scene.GlyphKey{Face: g1.Face, Glyph: g1.ID, Size: g1.Size}
		if mask, _, _, ok := rast.RasterizeGlyph(key); !ok || mask == nil {
			t.Fatalf("%s: GlyphRasterizer failed on dynamic fallback glyph", c.name)
		}

		// Second query for the same rune and a peer rune in the same script/font
		// plus a cross-family query must perform 0 additional COM calls and 0 file loads.
		_ = fs.Layout(string([]rune{c.first, c.peer}), Style{Size: 24}, LayoutOptions{})
		_ = fs.Layout(string(c.first), Style{Size: 20, Family: FontMonospace}, LayoutOptions{})

		fs.mu.Lock()
		comAfter := fs.dwFallback.cache.comCalls
		loadsAfter := fs.dwFallback.cache.fileLoads
		fs.mu.Unlock()
		if comAfter != comBefore || loadsAfter != loadsBefore {
			t.Fatalf("%s: repeat queries invoked extra work: comCalls %d->%d, fileLoads %d->%d",
				c.name, comBefore, comAfter, loadsBefore, loadsAfter)
		}
		t.Logf("%s: dynamically resolved face=%d (%s[%d]) gid=%d with 0 repeat COM calls",
			c.name, g1.Face, rec.path, rec.index, g1.ID)
	}
	if matched == 0 {
		rast.Close()
		fs.Close()
		t.Fatal("expected at least one rare script outside static windowsFonts to resolve via DirectWrite MapCharacters")
	}

	// 4. Uncovered private/noncharacter code point enters negative cache (0 COM on repeat).
	_ = fs.Layout("\U0010FFFD", Style{Size: 16}, LayoutOptions{})
	fs.mu.Lock()
	missComBefore := fs.dwFallback.cache.comCalls
	fs.mu.Unlock()
	_ = fs.Layout("\U0010FFFD", Style{Size: 22}, LayoutOptions{})
	fs.mu.Lock()
	missComAfter := fs.dwFallback.cache.comCalls
	fs.mu.Unlock()
	if missComAfter != missComBefore {
		t.Fatalf("repeat uncovered rune bypassed negative cache: comCalls %d->%d", missComBefore, missComAfter)
	}

	// 5. Concurrent rasterization + FontSystem.Close + GlyphRasterizer.Close leaves
	// zero COM leaks (IDWriteFontFallback, IDWriteTextAnalysisSource, IDWriteFontFace).
	key := scene.GlyphKey{Face: retainedFace, Glyph: retainedGlyph, Size: 20}
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		fs.Close()
		fs.Close()
	})
	wg.Go(func() {
		<-start
		for range 16 {
			_, _, _, _ = rast.RasterizeGlyph(key)
		}
	})
	close(start)
	wg.Wait()

	if dwActiveFontFallbacks.Load() != baseFallbacks {
		t.Fatalf("IDWriteFontFallback leaked after FontSystem.Close: got %d, want %d",
			dwActiveFontFallbacks.Load(), baseFallbacks)
	}
	if dwActiveTextSources.Load() != baseSources {
		t.Fatalf("IDWriteTextAnalysisSource leaked after MapCharacters: got %d, want %d",
			dwActiveTextSources.Load(), baseSources)
	}
	rast.Close()
	rast.Close()
	if retainedRef != nil && !retainedRef.released() {
		t.Fatal("dynamic fallback dwFace COM reference was not released after FontSystem.Close and GlyphRasterizer.Close")
	}

	// 6. Race first-time tryRetain on a fresh unretained dynamic fallback face
	// directly against FontSystem.Close across multiple iterations and verify
	// exact COM object counts return to baseline after every cycle.
	for iter := range 20 {
		fsRace, err := NewFontSystem(Options{System: true})
		if err != nil {
			t.Fatal(err)
		}
		pRace := fsRace.Layout(string(matchedRune), Style{Size: 20}, LayoutOptions{})
		if len(pRace.Lines) != 1 || len(pRace.Lines[0].Glyphs) != 1 || pRace.Lines[0].Glyphs[0].ID == 0 {
			fsRace.Close()
			t.Fatalf("iter %d: dynamic fallback layout failed: %+v", iter, pRace.Lines)
		}
		gRace := pRace.Lines[0].Glyphs[0]
		fsRace.mu.Lock()
		var raceRef *dwReleaseRefs
		if rec := fsRace.faces[gRace.Face-1]; rec != nil && rec.dw != nil {
			raceRef = rec.dw.releaseRefs()
		}
		fsRace.mu.Unlock()
		if raceRef == nil {
			fsRace.Close()
			t.Fatalf("iter %d: expected dwFace on dynamic fallback face %d", iter, gRace.Face)
		}
		// Intentionally skip pre-rasterizing so rastRace performs its first tryRetain concurrently with Close.
		rastRace := fsRace.NewGlyphRasterizer()
		raceKey := scene.GlyphKey{Face: gRace.Face, Glyph: gRace.ID, Size: gRace.Size}

		raceStart := make(chan struct{})
		var raceWG sync.WaitGroup
		raceWG.Go(func() {
			<-raceStart
			fsRace.Close()
		})
		raceWG.Go(func() {
			<-raceStart
			for range 16 {
				_, _, _, _ = rastRace.RasterizeGlyph(raceKey)
				_ = rastRace.GlyphToneBuckets(raceKey.Face)
			}
		})
		close(raceStart)
		raceWG.Wait()

		rastRace.Close()
		if !raceRef.released() {
			t.Fatalf("iter %d: unretained-race dynamic fallback dwFace COM ref leaked", iter)
		}
		if got := dwActiveFontFallbacks.Load(); got != baseFallbacks {
			t.Fatalf("iter %d: IDWriteFontFallback leaked: got %d, want %d", iter, got, baseFallbacks)
		}
		if got := dwActiveTextSources.Load(); got != baseSources {
			t.Fatalf("iter %d: IDWriteTextAnalysisSource leaked: got %d, want %d", iter, got, baseSources)
		}
	}
}

func TestDWriteTextSource8CallbacksFFIPanicABI(t *testing.T) {
	origHook := dwTestCallbackHook
	var caught []any
	SetFFIPanicGuard(func(v any) {
		caught = append(caught, v)
	})
	t.Cleanup(func() {
		dwTestCallbackHook = origHook
		SetFFIPanicGuard(nil)
		SetFFITrippedCheck(nil)
		resetDWriteFFITrippedForTest()
	})

	dwTestCallbackHook = func(slot int) {
		panic(slot + 100)
	}

	// Verify all 8 COM callbacks recover before crossing the FFI boundary,
	// return exact COM ABI failure values, zero out-pointers prior to panic,
	// and never dereference out-pointers inside defer.
	resetDWriteFFITrippedForTest()
	outPtr := uintptr(0xdeadbeef)
	if got := dwTextSourceQueryInterface(0, 0, uintptr(unsafe.Pointer(&outPtr))); got != dwHRFail || outPtr != 0 {
		t.Fatalf("QueryInterface panic: got=0x%x out=0x%x, want 0x%x/0", got, outPtr, dwHRFail)
	}
	resetDWriteFFITrippedForTest()
	if got := dwTextSourceAddRef(0); got != 1 {
		t.Fatalf("AddRef panic: got=%d, want 1", got)
	}
	resetDWriteFFITrippedForTest()
	if got := dwTextSourceRelease(0); got != 1 {
		t.Fatalf("Release panic: got=%d, want 1", got)
	}

	resetDWriteFFITrippedForTest()
	textPtr := uintptr(0xdeadbeef)
	textLen := uint32(0x12345678)
	if got := dwTextSourceGetTextAtPosition(0, 0, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); got != dwHRFail || textPtr != 0 || textLen != 0 {
		t.Fatalf("GetTextAtPosition panic: got=0x%x ptr=0x%x len=%d, want 0x%x/0/0", got, textPtr, textLen, dwHRFail)
	}

	resetDWriteFFITrippedForTest()
	textPtr = 0xdeadbeef
	textLen = 0x12345678
	if got := dwTextSourceGetTextBeforePosition(0, 0, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); got != dwHRFail || textPtr != 0 || textLen != 0 {
		t.Fatalf("GetTextBeforePosition panic: got=0x%x ptr=0x%x len=%d, want 0x%x/0/0", got, textPtr, textLen, dwHRFail)
	}

	resetDWriteFFITrippedForTest()
	if got := dwTextSourceGetParagraphReadingDirection(0); got != uintptr(dwReadingDirectionLeftToRight) {
		t.Fatalf("GetParagraphReadingDirection panic: got=%d, want %d", got, dwReadingDirectionLeftToRight)
	}

	resetDWriteFFITrippedForTest()
	localeLen := uint32(0x12345678)
	localePtr := uintptr(0xdeadbeef)
	if got := dwTextSourceGetLocaleName(0, 0, uintptr(unsafe.Pointer(&localeLen)), uintptr(unsafe.Pointer(&localePtr))); got != dwHRFail || localeLen != 0 || localePtr != 0 {
		t.Fatalf("GetLocaleName panic: got=0x%x len=%d ptr=0x%x, want 0x%x/0/0", got, localeLen, localePtr, dwHRFail)
	}

	resetDWriteFFITrippedForTest()
	subLen := uint32(0x12345678)
	subPtr := uintptr(0xdeadbeef)
	if got := dwTextSourceGetNumberSubstitution(0, 0, uintptr(unsafe.Pointer(&subLen)), uintptr(unsafe.Pointer(&subPtr))); got != dwHRFail || subLen != 0 || subPtr != 0 {
		t.Fatalf("GetNumberSubstitution panic: got=0x%x len=%d ptr=0x%x, want 0x%x/0/0", got, subLen, subPtr, dwHRFail)
	}

	if len(caught) != 8 {
		t.Fatalf("guard caught %d panics, want 8 (%v)", len(caught), caught)
	}
	for i := range 8 {
		if caught[i] != i+100 {
			t.Fatalf("caught[%d] = %v, want %d", i, caught[i], i+100)
		}
	}
}

// TestDWriteTextSourceAddRefPanicShortCircuitsReleaseNoUAF verifies G-P0-2:
// once AddRef panics and latches the FFI trip, subsequent Release and all other
// COM callbacks short-circuit without decrementing refs or calling dwFreeNative,
// and mapCharacters short-circuits without invoking COM.
func TestDWriteTextSourceAddRefPanicShortCircuitsReleaseNoUAF(t *testing.T) {
	origHook := dwTestCallbackHook
	var caught []any
	SetFFIPanicGuard(func(v any) { caught = append(caught, v) })
	resetDWriteFFITrippedForTest()

	baseSources := dwActiveTextSources.Load()
	textU16 := utf16.Encode([]rune{'A'})
	locU16, err := windows.UTF16FromString("en-US")
	if err != nil {
		t.Fatal(err)
	}
	src, err := newDWTextSourceNative(textU16, locU16, dwReadingDirectionLeftToRight)
	if err != nil || src == 0 {
		t.Fatalf("newDWTextSourceNative: %v", err)
	}
	// Single deterministic cleanup: restore hook FIRST before resetting tripped and
	// releasing native src, avoiding LIFO t.Cleanup inversion (G-R3 P0-2).
	t.Cleanup(func() {
		dwTestCallbackHook = origHook
		resetDWriteFFITrippedForTest()
		comRelease(src)
		SetFFIPanicGuard(nil)
		SetFFITrippedCheck(nil)
		resetDWriteFFITrippedForTest()
	})

	// Panic inside AddRef: latches tripped without incrementing refs.
	dwTestCallbackHook = func(slot int) {
		if slot == 1 {
			panic("dwrite-addref-boom")
		}
		t.Errorf("unexpected COM callback slot %d invoked after AddRef panic", slot)
	}
	if got := dwTextSourceAddRef(src); got != 1 {
		t.Fatalf("AddRef panic ret = %d, want 1", got)
	}
	if !dwriteFFITripped() || len(caught) != 1 || caught[0] != "dwrite-addref-boom" {
		t.Fatalf("AddRef trip state mismatch: tripped=%v caught=%v", dwriteFFITripped(), caught)
	}

	// Release MUST short-circuit: return 1, keep refs == 1, do NOT dwFreeNative (no UAF).
	if got := dwTextSourceRelease(src); got != 1 {
		t.Fatalf("post-trip Release ret = %d, want 1", got)
	}
	obj := (*dwTextSourceNative)(nativePtr(src))
	if refs := obj.refs.Load(); refs != 1 {
		t.Fatalf("post-trip Release modified refs = %d, want 1", refs)
	}
	if got := dwActiveTextSources.Load(); got != baseSources+1 {
		t.Fatalf("post-trip Release freed text source: active=%d, want %d", got, baseSources+1)
	}

	// comReleaseSafe MUST short-circuit without calling Release or decrementing refs.
	comReleaseSafe(src)
	if refs := obj.refs.Load(); refs != 1 || dwActiveTextSources.Load() != baseSources+1 {
		t.Fatalf("comReleaseSafe mutated refs/active after trip: refs=%d active=%d", obj.refs.Load(), dwActiveTextSources.Load())
	}

	// All remaining COM callbacks (slots 0, 3, 4, 5, 6, 7) short-circuit cleanly with zeroed out-pointers.
	outPtr := uintptr(0xdeadbeef)
	if got := dwTextSourceQueryInterface(src, 0, uintptr(unsafe.Pointer(&outPtr))); got != dwHRFail || outPtr != 0 {
		t.Fatalf("post-trip QueryInterface = (0x%x, 0x%x), want (0x%x, 0)", got, outPtr, dwHRFail)
	}
	textPtr := uintptr(0xdeadbeef)
	textLen := uint32(0x12345678)
	if got := dwTextSourceGetTextAtPosition(src, 0, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); got != dwHRFail || textPtr != 0 || textLen != 0 {
		t.Fatalf("post-trip GetTextAtPosition = (0x%x, 0x%x, %d), want (0x%x, 0, 0)", got, textPtr, textLen, dwHRFail)
	}
	textPtr, textLen = 0xdeadbeef, 0x12345678
	if got := dwTextSourceGetTextBeforePosition(src, 0, uintptr(unsafe.Pointer(&textPtr)), uintptr(unsafe.Pointer(&textLen))); got != dwHRFail || textPtr != 0 || textLen != 0 {
		t.Fatalf("post-trip GetTextBeforePosition = (0x%x, 0x%x, %d), want (0x%x, 0, 0)", got, textPtr, textLen, dwHRFail)
	}
	if got := dwTextSourceGetParagraphReadingDirection(src); got != uintptr(dwReadingDirectionLeftToRight) {
		t.Fatalf("post-trip GetParagraphReadingDirection = %d, want %d", got, dwReadingDirectionLeftToRight)
	}
	locLen := uint32(0x12345678)
	locPtr := uintptr(0xdeadbeef)
	if got := dwTextSourceGetLocaleName(src, 0, uintptr(unsafe.Pointer(&locLen)), uintptr(unsafe.Pointer(&locPtr))); got != dwHRFail || locLen != 0 || locPtr != 0 {
		t.Fatalf("post-trip GetLocaleName = (0x%x, %d, 0x%x), want (0x%x, 0, 0)", got, locLen, locPtr, dwHRFail)
	}
	subLen := uint32(0x12345678)
	subPtr := uintptr(0xdeadbeef)
	if got := dwTextSourceGetNumberSubstitution(src, 0, uintptr(unsafe.Pointer(&subLen)), uintptr(unsafe.Pointer(&subPtr))); got != dwHRFail || subLen != 0 || subPtr != 0 {
		t.Fatalf("post-trip GetNumberSubstitution = (0x%x, %d, 0x%x), want (0x%x, 0, 0)", got, subLen, subPtr, dwHRFail)
	}

	// dwFallbackRef.release, newDWFontFallback, dwriteFontFacePath, and mapCharacters all short-circuit post-trip.
	baseFallbacks := dwActiveFontFallbacks.Load()
	var fb dwFontFallback
	fb.ref = &dwFallbackRef{}
	fb.ref.ptr.Store(0x1234) // bogus COM pointer: must never be dereferenced once tripped.
	if _, ok := fb.mapCharacters(dwFallbackQuery{utf16: textU16, locale: "en-US"}); ok {
		t.Fatal("mapCharacters succeeded despite tripped FFI guard")
	}
	fb.ref.release()
	if fb.ref.ptr.Load() != 0x1234 || dwActiveFontFallbacks.Load() != baseFallbacks {
		t.Fatalf("dwFallbackRef.release mutated ptr/count after trip: ptr=0x%x fallbacks=%d",
			fb.ref.ptr.Load(), dwActiveFontFallbacks.Load())
	}
	if got := newDWFontFallback(); got != nil {
		t.Fatalf("newDWFontFallback returned %v after trip, want nil", got)
	}
	if got := dwriteFontFacePath(0x1234); got != "" {
		t.Fatalf("dwriteFontFacePath returned %q after trip, want empty", got)
	}
}
