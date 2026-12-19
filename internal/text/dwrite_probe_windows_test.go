//go:build windows && dwrite_probe

package text

import (
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/harfbuzz"
	"github.com/go-text/typesetting/language"
	"golang.org/x/sys/windows"
)

const (
	dwSOK = 0

	dwHRPointer     = 0x80004003
	dwHRNoInterface = 0x80004002

	dwFactoryTypeShared = 0

	dwRenderingModeNaturalSymmetric = 5
	dwMeasuringModeNatural          = 0
	dwGridFitModeEnabled            = 2

	dwAntialiasModeClearType = 0
	dwAntialiasModeGrayscale = 1

	dwTextureAliased1x1   = 0
	dwTextureClearType3x1 = 1

	dwFontWeightNormal  = 400
	dwFontStyleNormal   = 0
	dwFontStretchNormal = 5

	dwSlotQueryInterface = 0
	dwSlotAddRef         = 1
	dwSlotRelease        = 2

	dwSlotFactoryGetSystemFontCollection  = 3
	dwSlotFactoryCreateFontFileReference  = 7
	dwSlotFactoryCreateFontFace           = 9
	dwSlotFactory2GetSystemFontFallback   = 26
	dwSlotFactory2CreateGlyphRunAnalysis  = 30
	dwSlotFontFallbackMapCharacters       = 3
	dwSlotFontFileAnalyze                 = 5
	dwSlotFontGetFontFamily               = 3
	dwSlotFontCreateFontFace              = 13
	dwSlotFontFamilyGetFamilyNames        = 6
	dwSlotLocalizedStringsGetCount        = 3
	dwSlotLocalizedStringsFindLocaleName  = 4
	dwSlotLocalizedStringsGetStringLength = 7
	dwSlotLocalizedStringsGetString       = 8

	dwSlotFontFaceGetType               = 3
	dwSlotFontFaceGetIndex              = 5
	dwSlotFontFaceGetMetrics            = 8
	dwSlotFontFaceGetGlyphCount         = 9
	dwSlotFontFaceGetDesignGlyphMetrics = 10
	dwSlotFontFaceTryGetFontTable       = 12
	dwSlotFontFaceReleaseFontTable      = 13

	dwSlotAnalysisGetAlphaTextureBounds = 3
	dwSlotAnalysisCreateAlphaTexture    = 4
)

var (
	probeOle32DLL           = windows.NewLazySystemDLL("ole32.dll")
	procProbeCoTaskMemAlloc = probeOle32DLL.NewProc("CoTaskMemAlloc")
	procProbeCoTaskMemFree  = probeOle32DLL.NewProc("CoTaskMemFree")

	iidProbeIUnknown = windows.GUID{
		Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidProbeIDWriteFactory2 = windows.GUID{
		Data1: 0x0439fc60, Data2: 0xca44, Data3: 0x4994,
		Data4: [8]byte{0x8d, 0xee, 0x3a, 0x9a, 0xf7, 0xb7, 0x32, 0xec},
	}
	iidProbeIDWriteTextAnalysisSource = windows.GUID{
		Data1: 0x688e1a58, Data2: 0x5094, Data3: 0x47c8,
		Data4: [8]byte{0xad, 0xc8, 0xfb, 0xce, 0xa6, 0x0a, 0xe9, 0x2b},
	}
)

type dwGlyphOffset struct {
	advanceOffset  float32
	ascenderOffset float32
}

type dwGlyphRun struct {
	fontFace      uintptr
	fontEmSize    float32
	glyphCount    uint32
	glyphIndices  uintptr
	glyphAdvances uintptr
	glyphOffsets  uintptr
	isSideways    int32
	bidiLevel     uint32
}

type dwMatrix struct {
	m11, m12, m21, m22, dx, dy float32
}

type dwRect struct {
	left, top, right, bottom int32
}

type dwFontMetrics struct {
	designUnitsPerEm       uint16
	ascent                 uint16
	descent                uint16
	lineGap                int16
	capHeight              uint16
	xHeight                uint16
	underlinePosition      int16
	underlineThickness     uint16
	strikethroughPosition  int16
	strikethroughThickness uint16
}

type dwGlyphMetrics struct {
	leftSideBearing   int32
	advanceWidth      uint32
	rightSideBearing  int32
	topSideBearing    int32
	advanceHeight     uint32
	bottomSideBearing int32
	verticalOriginY   int32
}

//go:uintptrescapes
func probeComCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtable := *(*uintptr)(nativePtr(obj))
	fn := *(*uintptr)(nativePtr(vtable + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	var callArgs [16]uintptr
	callArgs[0] = obj
	if len(args) > len(callArgs)-1 {
		panic(fmt.Sprintf("probeComCall: too many arguments (%d)", len(args)))
	}
	n := 1 + copy(callArgs[1:], args)
	r0, _, _ := syscall.SyscallN(fn, callArgs[:n]...)
	return r0
}

func probeComRelease(obj uintptr) {
	if obj != 0 {
		probeComCall(obj, dwSlotRelease)
	}
}

func probeCoTaskMemAlloc(size uintptr) uintptr {
	ptr, _, _ := procProbeCoTaskMemAlloc.Call(size)
	return ptr
}

func probeCoTaskMemFree(ptr uintptr) {
	if ptr != 0 {
		procProbeCoTaskMemFree.Call(ptr)
	}
}

func newProbeFactory() (factory, factory2 uintptr, err error) {
	if err := procDWriteCreateFactory.Find(); err != nil {
		return 0, 0, err
	}
	hr, _, _ := procDWriteCreateFactory.Call(
		dwFactoryTypeShared,
		uintptr(unsafe.Pointer(&iidIDWriteFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == 0 {
		return 0, 0, fmt.Errorf("DWriteCreateFactory: HRESULT 0x%08x", uint32(hr))
	}
	hr2 := probeComCall(factory, dwSlotQueryInterface,
		uintptr(unsafe.Pointer(&iidProbeIDWriteFactory2)),
		uintptr(unsafe.Pointer(&factory2)),
	)
	if int32(hr2) < 0 || factory2 == 0 {
		probeComRelease(factory)
		return 0, 0, fmt.Errorf("QueryInterface(IDWriteFactory2): HRESULT 0x%08x", uint32(hr2))
	}
	return factory, factory2, nil
}

func probeOpenFontFile(factory uintptr, path string, faceIndex int) (uintptr, error) {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var fontFile uintptr
	hr := int32(probeComCall(factory, dwSlotFactoryCreateFontFileReference,
		uintptr(unsafe.Pointer(u16)), 0, uintptr(unsafe.Pointer(&fontFile))))
	runtime.KeepAlive(u16)
	if hr < 0 || fontFile == 0 {
		return 0, fmt.Errorf("CreateFontFileReference(%s): HRESULT 0x%08x", path, uint32(hr))
	}
	defer probeComRelease(fontFile)

	var supported int32
	var fileType, faceType, numFaces uint32
	hr = int32(probeComCall(fontFile, dwSlotFontFileAnalyze,
		uintptr(unsafe.Pointer(&supported)),
		uintptr(unsafe.Pointer(&fileType)),
		uintptr(unsafe.Pointer(&faceType)),
		uintptr(unsafe.Pointer(&numFaces)),
	))
	if hr < 0 || supported == 0 {
		return 0, fmt.Errorf("IDWriteFontFile::Analyze(%s): HRESULT 0x%08x supported=%d", path, uint32(hr), supported)
	}
	if uint32(faceIndex) >= numFaces {
		return 0, fmt.Errorf("face index %d out of range (%d faces) for %s", faceIndex, numFaces, path)
	}

	files := [1]uintptr{fontFile}
	var fontFace uintptr
	hr = int32(probeComCall(factory, dwSlotFactoryCreateFontFace,
		uintptr(faceType), 1, uintptr(unsafe.Pointer(&files[0])),
		uintptr(faceIndex), 0, uintptr(unsafe.Pointer(&fontFace)),
	))
	runtime.KeepAlive(&files)
	if hr < 0 || fontFace == 0 {
		return 0, fmt.Errorf("CreateFontFace(%s[%d], type=%d): HRESULT 0x%08x", path, faceIndex, faceType, uint32(hr))
	}
	return fontFace, nil
}

func probeFontMetrics(face uintptr) dwFontMetrics {
	var fm dwFontMetrics
	probeComCall(face, dwSlotFontFaceGetMetrics, uintptr(unsafe.Pointer(&fm)))
	return fm
}

func probeDesignExtents(face uintptr, gid font.GID) (font.GlyphExtents, bool) {
	if gid > math.MaxUint16 {
		return font.GlyphExtents{}, false
	}
	g := uint16(gid)
	var gm dwGlyphMetrics
	hr := int32(probeComCall(face, dwSlotFontFaceGetDesignGlyphMetrics,
		uintptr(unsafe.Pointer(&g)), 1, uintptr(unsafe.Pointer(&gm)), 0))
	if hr < 0 {
		return font.GlyphExtents{}, false
	}
	w := int64(gm.advanceWidth) - int64(gm.leftSideBearing) - int64(gm.rightSideBearing)
	h := int64(gm.advanceHeight) - int64(gm.topSideBearing) - int64(gm.bottomSideBearing)
	if w <= 0 || h <= 0 {
		return font.GlyphExtents{}, false
	}
	top := int64(gm.verticalOriginY) - int64(gm.topSideBearing)
	return font.GlyphExtents{
		XBearing: float32(gm.leftSideBearing),
		YBearing: float32(top),
		Width:    float32(w),
		Height:   float32(-h),
	}, true
}

type probeTableStats struct {
	calls       int
	exists      int
	ctxNonNull  int
	ctxReleased int
	bytesCopied int64
	tables      []string
}

func probeHasFontTable(face uintptr, tag ot.Tag, stats *probeTableStats) bool {
	dwTag := bits.ReverseBytes32(uint32(tag))
	var data, ctx uintptr
	var size uint32
	var exists int32
	if stats != nil {
		stats.calls++
	}
	hr := int32(probeComCall(face, dwSlotFontFaceTryGetFontTable,
		uintptr(dwTag),
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&ctx)),
		uintptr(unsafe.Pointer(&exists)),
	))
	if hr < 0 || exists == 0 {
		if ctx != 0 {
			probeComCall(face, dwSlotFontFaceReleaseFontTable, ctx)
		}
		return false
	}
	if stats != nil {
		stats.exists++
	}
	if ctx != 0 {
		if stats != nil {
			stats.ctxNonNull++
		}
		probeComCall(face, dwSlotFontFaceReleaseFontTable, ctx)
		if stats != nil {
			stats.ctxReleased++
		}
	}
	return true
}

func probeTryGetFontTable(face uintptr, tag ot.Tag, stats *probeTableStats) []byte {
	dwTag := bits.ReverseBytes32(uint32(tag))
	var data, ctx uintptr
	var size uint32
	var exists int32
	if stats != nil {
		stats.calls++
	}
	hr := int32(probeComCall(face, dwSlotFontFaceTryGetFontTable,
		uintptr(dwTag),
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&ctx)),
		uintptr(unsafe.Pointer(&exists)),
	))
	if hr < 0 || exists == 0 {
		if ctx != 0 {
			probeComCall(face, dwSlotFontFaceReleaseFontTable, ctx)
		}
		return nil
	}
	if stats != nil {
		stats.exists++
		if ctx != 0 {
			stats.ctxNonNull++
		}
	}
	defer func() {
		if ctx != 0 {
			probeComCall(face, dwSlotFontFaceReleaseFontTable, ctx)
			if stats != nil {
				stats.ctxReleased++
			}
		}
	}()
	if data == 0 || size == 0 {
		return nil
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice((*byte)(nativePtr(data)), size))
	if stats != nil {
		stats.bytesCopied += int64(size)
		stats.tables = append(stats.tables, tag.String())
	}
	return out
}

func probeRasterizeGlyph(
	factory2, face uintptr,
	gid font.GID,
	emSize float32,
	antialiasMode, texType uint32,
	originX, originY float32,
) (mask []byte, bounds dwRect, raw []byte, hrCreate int32, err error) {
	if gid > math.MaxUint16 {
		return nil, dwRect{}, nil, 0, fmt.Errorf("glyph %d exceeds uint16", gid)
	}
	indices := [1]uint16{uint16(gid)}
	advances := [1]float32{0}
	offsets := [1]dwGlyphOffset{{0, 0}}
	run := dwGlyphRun{
		fontFace:      face,
		fontEmSize:    emSize,
		glyphCount:    1,
		glyphIndices:  uintptr(unsafe.Pointer(&indices[0])),
		glyphAdvances: uintptr(unsafe.Pointer(&advances[0])),
		glyphOffsets:  uintptr(unsafe.Pointer(&offsets[0])),
	}
	analysis, hr := probeCreateGlyphRunAnalysis(
		factory2, &run, nil,
		dwRenderingModeNaturalSymmetric, dwMeasuringModeNatural,
		dwGridFitModeEnabled, antialiasMode,
		originX, originY,
	)
	runtime.KeepAlive(&indices)
	runtime.KeepAlive(&advances)
	runtime.KeepAlive(&offsets)
	if hr < 0 || analysis == 0 {
		return nil, dwRect{}, nil, hr, fmt.Errorf("CreateGlyphRunAnalysis: HRESULT 0x%08x", uint32(hr))
	}
	defer probeComRelease(analysis)

	hrBounds := int32(probeComCall(analysis, dwSlotAnalysisGetAlphaTextureBounds,
		uintptr(texType), uintptr(unsafe.Pointer(&bounds))))
	if hrBounds < 0 {
		return nil, dwRect{}, nil, hr, fmt.Errorf("GetAlphaTextureBounds: HRESULT 0x%08x", uint32(hrBounds))
	}
	w := int(bounds.right - bounds.left)
	h := int(bounds.bottom - bounds.top)
	if w <= 0 || h <= 0 {
		return nil, bounds, nil, hr, nil
	}
	bpp := 1
	if texType == dwTextureClearType3x1 {
		bpp = 3
	}
	raw = make([]byte, w*h*bpp)
	hrTex := int32(probeComCall(analysis, dwSlotAnalysisCreateAlphaTexture,
		uintptr(texType), uintptr(unsafe.Pointer(&bounds)),
		uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw))))
	runtime.KeepAlive(raw)
	if hrTex < 0 {
		return nil, bounds, nil, hr, fmt.Errorf("CreateAlphaTexture: HRESULT 0x%08x", uint32(hrTex))
	}
	if texType == dwTextureAliased1x1 {
		return raw, bounds, raw, hr, nil
	}
	mask = make([]byte, w*h)
	for i := range mask {
		r := int(raw[i*3])
		g := int(raw[i*3+1])
		b := int(raw[i*3+2])
		mask[i] = byte((r + g + b + 1) / 3)
	}
	return mask, bounds, raw, hr, nil
}

// --- Minimal zero-Go-pointer CoTaskMemAlloc IDWriteTextAnalysisSource ---

type probeTextSourceObj struct {
	vtbl      uintptr
	refs      int32
	textLen   uint32
	textPtr   uintptr
	localePtr uintptr
	localeLen uint32
}

var (
	probeActiveTextSources atomic.Int64

	probeTextSourceMethods = [...]uintptr{
		syscall.NewCallback(probeTSQueryInterface),
		syscall.NewCallback(probeTSAddRef),
		syscall.NewCallback(probeTSRelease),
		syscall.NewCallback(probeTSGetTextAtPosition),
		syscall.NewCallback(probeTSGetTextBeforePosition),
		syscall.NewCallback(probeTSGetParagraphReadingDirection),
		syscall.NewCallback(probeTSGetLocaleName),
		syscall.NewCallback(probeTSGetNumberSubstitution),
	}

	probeTextSourceVtable = sync.OnceValue(func() uintptr {
		ptr := probeCoTaskMemAlloc(unsafe.Sizeof(probeTextSourceMethods))
		if ptr != 0 {
			*(*[len(probeTextSourceMethods)]uintptr)(nativePtr(ptr)) = probeTextSourceMethods
		}
		return ptr
	})
)

func newProbeTextSource(text, locale string) (uintptr, int, error) {
	vtbl := probeTextSourceVtable()
	if vtbl == 0 {
		return 0, 0, fmt.Errorf("CoTaskMemAlloc vtable failed")
	}
	uText := utf16.Encode([]rune(text))
	uLoc, err := windows.UTF16FromString(locale)
	if err != nil {
		return 0, 0, err
	}
	textAlloc := uintptr(max(len(uText), 1) * 2)
	textPtr := probeCoTaskMemAlloc(textAlloc)
	if textPtr == 0 {
		return 0, 0, fmt.Errorf("CoTaskMemAlloc text failed")
	}
	if len(uText) > 0 {
		copy(unsafe.Slice((*uint16)(nativePtr(textPtr)), len(uText)), uText)
	}
	locPtr := probeCoTaskMemAlloc(uintptr(len(uLoc) * 2))
	if locPtr == 0 {
		probeCoTaskMemFree(textPtr)
		return 0, 0, fmt.Errorf("CoTaskMemAlloc locale failed")
	}
	copy(unsafe.Slice((*uint16)(nativePtr(locPtr)), len(uLoc)), uLoc)

	this := probeCoTaskMemAlloc(unsafe.Sizeof(probeTextSourceObj{}))
	if this == 0 {
		probeCoTaskMemFree(textPtr)
		probeCoTaskMemFree(locPtr)
		return 0, 0, fmt.Errorf("CoTaskMemAlloc object failed")
	}
	*(*probeTextSourceObj)(nativePtr(this)) = probeTextSourceObj{
		vtbl:      vtbl,
		refs:      1,
		textLen:   uint32(len(uText)),
		textPtr:   textPtr,
		localePtr: locPtr,
		localeLen: uint32(len(uLoc) - 1),
	}
	probeActiveTextSources.Add(1)
	return this, len(uText), nil
}

func probeTSQueryInterface(this, riid, out uintptr) uintptr {
	if out == 0 {
		return dwHRPointer
	}
	res := (*uintptr)(nativePtr(out))
	*res = 0
	if riid == 0 {
		return dwHRPointer
	}
	guid := *(*windows.GUID)(nativePtr(riid))
	if guid == iidProbeIUnknown || guid == iidProbeIDWriteTextAnalysisSource {
		obj := (*probeTextSourceObj)(nativePtr(this))
		atomic.AddInt32(&obj.refs, 1)
		*res = this
		return dwSOK
	}
	return dwHRNoInterface
}

func probeTSAddRef(this uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	return uintptr(atomic.AddInt32(&obj.refs, 1))
}

func probeTSRelease(this uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	n := atomic.AddInt32(&obj.refs, -1)
	if n == 0 {
		probeCoTaskMemFree(obj.textPtr)
		probeCoTaskMemFree(obj.localePtr)
		probeCoTaskMemFree(this)
		probeActiveTextSources.Add(-1)
	}
	return uintptr(n)
}

func probeTSGetTextAtPosition(this, textPos, textStringOut, textLenOut uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	pos := uint32(textPos)
	outStr := (*uintptr)(nativePtr(textStringOut))
	outLen := (*uint32)(nativePtr(textLenOut))
	if pos >= obj.textLen {
		*outStr = 0
		*outLen = 0
		return dwSOK
	}
	*outStr = obj.textPtr + uintptr(pos)*2
	*outLen = obj.textLen - pos
	return dwSOK
}

func probeTSGetTextBeforePosition(this, textPos, textStringOut, textLenOut uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	pos := uint32(textPos)
	outStr := (*uintptr)(nativePtr(textStringOut))
	outLen := (*uint32)(nativePtr(textLenOut))
	if pos == 0 || pos > obj.textLen {
		*outStr = 0
		*outLen = 0
		return dwSOK
	}
	*outStr = obj.textPtr
	*outLen = pos
	return dwSOK
}

func probeTSGetParagraphReadingDirection(_ uintptr) uintptr {
	return 0 // DWRITE_READING_DIRECTION_LEFT_TO_RIGHT
}

func probeTSGetLocaleName(this, textPos, textLenOut, localeNameOut uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	pos := uint32(textPos)
	outLen := (*uint32)(nativePtr(textLenOut))
	outLoc := (*uintptr)(nativePtr(localeNameOut))
	if pos >= obj.textLen {
		*outLen = 0
		*outLoc = 0
		return dwSOK
	}
	*outLen = obj.textLen - pos
	*outLoc = obj.localePtr
	return dwSOK
}

func probeTSGetNumberSubstitution(this, textPos, textLenOut, numSubOut uintptr) uintptr {
	obj := (*probeTextSourceObj)(nativePtr(this))
	pos := uint32(textPos)
	outLen := (*uint32)(nativePtr(textLenOut))
	outSub := (*uintptr)(nativePtr(numSubOut))
	*outSub = 0
	if pos >= obj.textLen {
		*outLen = 0
	} else {
		*outLen = obj.textLen - pos
	}
	return dwSOK
}

func probeFontFamilyName(dwFont uintptr) string {
	var dwFamily uintptr
	if int32(probeComCall(dwFont, dwSlotFontGetFontFamily, uintptr(unsafe.Pointer(&dwFamily)))) < 0 || dwFamily == 0 {
		return ""
	}
	defer probeComRelease(dwFamily)
	var names uintptr
	if int32(probeComCall(dwFamily, dwSlotFontFamilyGetFamilyNames, uintptr(unsafe.Pointer(&names)))) < 0 || names == 0 {
		return ""
	}
	defer probeComRelease(names)
	count := uint32(probeComCall(names, dwSlotLocalizedStringsGetCount))
	if count == 0 {
		return ""
	}
	idx := uint32(0)
	if en, err := windows.UTF16PtrFromString("en-US"); err == nil {
		var found uint32
		var exists int32
		if int32(probeComCall(names, dwSlotLocalizedStringsFindLocaleName,
			uintptr(unsafe.Pointer(en)), uintptr(unsafe.Pointer(&found)), uintptr(unsafe.Pointer(&exists)))) >= 0 && exists != 0 {
			idx = found
		}
		runtime.KeepAlive(en)
	}
	var length uint32
	if int32(probeComCall(names, dwSlotLocalizedStringsGetStringLength, uintptr(idx), uintptr(unsafe.Pointer(&length)))) < 0 {
		return ""
	}
	buf := make([]uint16, length+1)
	if int32(probeComCall(names, dwSlotLocalizedStringsGetString, uintptr(idx), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))) < 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

func probeMaskCentroid(mask []byte, b dwRect) (cx, cy float64, total int64, zero, mid, full int, levels []int) {
	w := int(b.right - b.left)
	h := int(b.bottom - b.top)
	var seen [256]bool
	var sx, sy float64
	for y := range h {
		for x := range w {
			a := mask[y*w+x]
			seen[a] = true
			switch a {
			case 0:
				zero++
			case 255:
				full++
			default:
				mid++
			}
			if a > 0 {
				af := float64(a)
				sx += af * (float64(int(b.left)+x) + 0.5)
				sy += af * (float64(int(b.top)+y) + 0.5)
				total += int64(a)
			}
		}
	}
	for v, s := range seen {
		if s {
			levels = append(levels, v)
		}
	}
	if total > 0 {
		cx = sx / float64(total)
		cy = sy / float64(total)
	}
	return
}

// --- Structured report types ---

type probePhaseRow struct {
	Glyph       string  `json:"glyph"`
	Size        float32 `json:"size"`
	OriginX     float32 `json:"origin_x"`
	OriginY     float32 `json:"origin_y"`
	HRESULT     int32   `json:"hresult"`
	Bounds      dwRect  `json:"bounds"`
	CX          float64 `json:"cx"`
	CY          float64 `json:"cy"`
	StepDX      float64 `json:"step_dx"`
	Zero        int     `json:"zero_px"`
	Mid         int     `json:"mid_px"`
	Full        int     `json:"full_px"`
	Distinct    int     `json:"distinct_levels"`
	AlphaLevels []int   `json:"alpha_levels"`
}

type probeFallbackRow struct {
	Label        string  `json:"label"`
	Text         string  `json:"text"`
	Locale       string  `json:"locale"`
	UTF16Len     int     `json:"utf16_len"`
	HRESULT      int32   `json:"hresult"`
	MappedLen    uint32  `json:"mapped_len"`
	Matched      bool    `json:"matched"`
	Family       string  `json:"family"`
	Path         string  `json:"path"`
	FaceIndex    int     `json:"face_index"`
	Scale        float32 `json:"scale"`
	ActiveSource int64   `json:"active_sources_after"`
}

type probeFontCostRow struct {
	Font             string  `json:"font"`
	Path             string  `json:"path"`
	FaceIndex        int     `json:"face_index"`
	ColorFormat      string  `json:"color_format"`
	COLRPresent      bool    `json:"colr_present"`
	CPALPresent      bool    `json:"cpal_present"`
	ShapingHasCOLR   bool    `json:"shaping_has_colr"`
	FullCOLRNonNil   bool    `json:"full_colr_non_nil"`
	TableCalls       int     `json:"table_calls"`
	TableExists      int     `json:"table_exists"`
	TableCtxNonNull  int     `json:"table_ctx_non_null"`
	TableCtxReleased int     `json:"table_ctx_released"`
	TableBytesCopied int64   `json:"table_bytes_copied"`
	FullHeapAlloc    int64   `json:"full_heap_alloc"`
	FullTotalAlloc   int64   `json:"full_total_alloc"`
	FullMallocs      uint64  `json:"full_mallocs"`
	FullParseMS      float64 `json:"full_parse_ms"`
	DWHeapAlloc      int64   `json:"dw_heap_alloc"`
	DWTotalAlloc     int64   `json:"dw_total_alloc"`
	DWMallocs        uint64  `json:"dw_mallocs"`
	DWParseMS        float64 `json:"dw_parse_ms"`
	HeapReductionPct float64 `json:"heap_reduction_pct"`
	ShapeSamples     int     `json:"shape_samples"`
	ShapeMismatches  int     `json:"shape_mismatches"`
}

type probeCoreReport struct {
	Arch        string             `json:"arch"`
	WinBuild    uint32             `json:"win_build"`
	Timestamp   string             `json:"timestamp"`
	Phases      []probePhaseRow    `json:"phases"`
	VerticalDY  float64            `json:"vertical_dy_10_25"`
	VerticalCY0 float64            `json:"vertical_cy_0"`
	VerticalCY1 float64            `json:"vertical_cy_10_25"`
	Fallback    []probeFallbackRow `json:"fallback"`
	Fonts       []probeFontCostRow `json:"fonts"`
}

func probeWriteCoreArtifact(t *testing.T, kind string, report probeCoreReport) {
	t.Helper()
	dir := os.Getenv("AMBI_VM_ARTIFACTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Logf("mkdir artifacts: %v", err)
		return
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Logf("marshal core report: %v", err)
		return
	}
	p := filepath.Join(dir, fmt.Sprintf("dwrite_probe_%s_%s.json", kind, runtime.GOARCH))
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Logf("write %s: %v", p, err)
	}
}

func probeFindCoreFont(name, familyPrefix string) (path string, index int, ok bool) {
	find := dirFinder(windowsFontDirs())
	p, found := find(name)
	if !found {
		return "", 0, false
	}
	if familyPrefix == "" {
		return p, 0, true
	}
	f, err := os.Open(p)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()
	lds, err := ot.NewLoaders(f)
	if err != nil {
		return "", 0, false
	}
	var buf []byte
	for i, ld := range lds {
		var d faceDesc
		d, buf = describeLoader(ld, buf)
		if strings.HasPrefix(strings.ToLower(d.family), strings.ToLower(familyPrefix)) {
			return p, i, true
		}
	}
	return p, 0, true
}

func TestDWriteProbeABIAndFallback(t *testing.T) {
	var rep probeCoreReport
	rep.Arch = runtime.GOARCH
	rep.WinBuild = windows.RtlGetVersion().BuildNumber
	rep.Timestamp = time.Now().Format(time.RFC3339)

	factory, factory2, err := newProbeFactory()
	if err != nil {
		t.Fatalf("DirectWrite factory init failed: %v", err)
	}
	defer probeComRelease(factory)
	defer probeComRelease(factory2)

	fontPath, faceIdx, ok := probeFindCoreFont("segoeui.ttf", "")
	if !ok {
		t.Fatal("segoeui.ttf not found")
	}
	dwFace, err := probeOpenFontFile(factory, fontPath, faceIdx)
	if err != nil {
		t.Fatal(err)
	}
	defer probeComRelease(dwFace)

	f, ld, err := openFace(fontPath, faceIdx)
	if err != nil {
		t.Fatal(err)
	}
	ft, err := font.NewFont(ld)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Verify IDWriteFactory2::CreateGlyphRunAnalysis across 4 horizontal phases
	// and a non-zero baselineOriginY so both float32 arguments are proven live.
	const originYRef = float32(0.0)
	const originYTest = float32(10.25)
	for _, sample := range []struct {
		ch   rune
		size float32
	}{
		{'H', 20},
		{'e', 24},
		{'O', 32},
		{'W', 20},
	} {
		gid, found := ft.Cmap.Lookup(sample.ch)
		if !found {
			t.Fatalf("glyph %q missing from segoeui.ttf", sample.ch)
		}
		var cx0 float64
		for i, ox := range []float32{0.0, 0.25, 0.50, 0.75} {
			mask, bounds, _, hr, err := probeRasterizeGlyph(
				factory2, dwFace, gid, sample.size,
				dwAntialiasModeGrayscale, dwTextureAliased1x1,
				ox, originYTest,
			)
			if err != nil {
				t.Fatalf("glyph %q size %v ox=%v oy=%v: %v", sample.ch, sample.size, ox, originYTest, err)
			}
			if hr != dwSOK {
				t.Fatalf("glyph %q size %v ox=%v oy=%v: HRESULT 0x%08x", sample.ch, sample.size, ox, originYTest, uint32(hr))
			}
			if len(mask) == 0 {
				t.Fatalf("glyph %q size %v ox=%v: empty mask", sample.ch, sample.size, ox)
			}
			cx, cy, _, zero, mid, full, levels := probeMaskCentroid(mask, bounds)
			distinct := len(levels)
			step := 0.0
			if i == 0 {
				cx0 = cx
			} else {
				step = cx - cx0
			}
			row := probePhaseRow{
				Glyph: string(sample.ch), Size: sample.size,
				OriginX: ox, OriginY: originYTest, HRESULT: hr,
				Bounds: bounds, CX: cx, CY: cy, StepDX: step,
				Zero: zero, Mid: mid, Full: full, Distinct: distinct,
				AlphaLevels: levels,
			}
			rep.Phases = append(rep.Phases, row)
			t.Logf("ABI %s %gpx ox=%.2f oy=%.2f hr=%d bounds=%+v cx=%.4f cy=%.4f dx=%.4f hist(z=%d mid=%d full=%d levels=%d %v)",
				row.Glyph, row.Size, ox, originYTest, hr, bounds, cx, cy, step, zero, mid, full, distinct, levels)

			if mid == 0 || distinct < 6 {
				t.Errorf("glyph %q size %v ox=%.2f: expected multi-level grayscale, got mid=%d distinct=%d",
					sample.ch, sample.size, ox, mid, distinct)
			}
			if i > 0 {
				prevCX := rep.Phases[len(rep.Phases)-2].CX
				if cx <= prevCX {
					t.Errorf("glyph %q size %v: centroid not strictly increasing: %.4f -> %.4f", sample.ch, sample.size, prevCX, cx)
				}
				if math.Abs(step-float64(ox)) > 0.12 {
					t.Errorf("glyph %q size %v ox=%.2f: cumulative dx=%.4f px (want %.2f ±0.12)",
						sample.ch, sample.size, ox, step, ox)
				}
			}
		}
		if sample.ch == 'O' {
			mCT, bCT, _, _, errCT := probeRasterizeGlyph(factory2, dwFace, gid, sample.size,
				dwAntialiasModeClearType, dwTextureClearType3x1, 0, originYTest)
			if errCT == nil && len(mCT) > 0 {
				_, _, _, zCT, midCT, fullCT, lvCT := probeMaskCentroid(mCT, bCT)
				t.Logf("ABI CT3x1->A8 O 32px hist(z=%d mid=%d full=%d levels=%d %v)", zCT, midCT, fullCT, len(lvCT), lvCT)
			}
		}
		if sample.ch == 'H' {
			m0, b0, _, _, err0 := probeRasterizeGlyph(factory2, dwFace, gid, sample.size,
				dwAntialiasModeGrayscale, dwTextureAliased1x1, 0, originYRef)
			m1, b1, _, _, err1 := probeRasterizeGlyph(factory2, dwFace, gid, sample.size,
				dwAntialiasModeGrayscale, dwTextureAliased1x1, 0, originYTest)
			if err0 != nil || err1 != nil {
				t.Fatalf("vertical origin test failed: %v / %v", err0, err1)
			}
			_, cy0, _, _, _, _, _ := probeMaskCentroid(m0, b0)
			_, cy1, _, _, _, _, _ := probeMaskCentroid(m1, b1)
			dy := cy1 - cy0
			rep.VerticalCY0 = cy0
			rep.VerticalCY1 = cy1
			rep.VerticalDY = dy
			t.Logf("ABI vertical originY check ('H' %gpx): cy(0)=%.4f cy(%.2f)=%.4f dy=%.4f", sample.size, cy0, originYTest, cy1, dy)
			if math.Abs(dy-float64(originYTest)) > 0.6 {
				t.Errorf("baselineOriginY=%.2f shifted cy by %.4f px (expected ~%.2f ±0.6)", originYTest, dy, originYTest)
			}
		}
	}

	// Verify IDWriteFontFallback::MapCharacters (12 slots) with CoTaskMemAlloc COM server.
	var fallback uintptr
	hrFB := int32(probeComCall(factory2, dwSlotFactory2GetSystemFontFallback, uintptr(unsafe.Pointer(&fallback))))
	if hrFB < 0 || fallback == 0 {
		t.Fatalf("GetSystemFontFallback: HRESULT 0x%08x", uint32(hrFB))
	}
	defer probeComRelease(fallback)

	var sysColl uintptr
	hrSC := int32(probeComCall(factory, dwSlotFactoryGetSystemFontCollection, uintptr(unsafe.Pointer(&sysColl)), 0))
	if hrSC < 0 || sysColl == 0 {
		t.Fatalf("GetSystemFontCollection: HRESULT 0x%08x", uint32(hrSC))
	}
	defer probeComRelease(sysColl)

	baseFamily, err := windows.UTF16PtrFromString("Segoe UI")
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.KeepAlive(baseFamily)

	fbCases := []struct {
		label       string
		text        string
		locale      string
		wantMatched bool
	}{
		{"latin", "Hello World", "en-US", true},
		{"cjk_sc", "中文测试文本", "zh-CN", true},
		{"japanese", "日本語テスト", "ja-JP", true},
		{"korean", "한국어 테스트", "ko-KR", true},
		{"arabic", "مرحبا بالعالم", "ar-SA", true},
		{"devanagari", "नमस्ते दुनिया", "hi-IN", true},
		{"tibetan", "བོད་ཡིག་", "bo-CN", true},
		{"yi", "ꆈꌠꁱꂷ", "ii-CN", true},
		{"emoji", "😀👍🏽", "en-US", true},
		{"gothic_rare", "\U00010330\U00010331", "en-US", false},
		{"unassigned", "\U0010FFFD", "en-US", false},
	}

	for _, tc := range fbCases {
		src, u16Len, err := newProbeTextSource(tc.text, tc.locale)
		if err != nil {
			t.Fatalf("newProbeTextSource(%s): %v", tc.label, err)
		}
		var mappedLen uint32
		var mappedFont uintptr
		var scale float32 = -1
		hr := int32(probeComCall(
			fallback, dwSlotFontFallbackMapCharacters,
			src,
			0,
			uintptr(u16Len),
			sysColl,
			uintptr(unsafe.Pointer(baseFamily)),
			dwFontWeightNormal,
			dwFontStyleNormal,
			dwFontStretchNormal,
			uintptr(unsafe.Pointer(&mappedLen)),
			uintptr(unsafe.Pointer(&mappedFont)),
			uintptr(unsafe.Pointer(&scale)),
		))
		probeComRelease(src)

		row := probeFallbackRow{
			Label: tc.label, Text: tc.text, Locale: tc.locale,
			UTF16Len: u16Len, HRESULT: hr, MappedLen: mappedLen,
			Matched: mappedFont != 0, Scale: scale,
			ActiveSource: probeActiveTextSources.Load(),
		}
		if mappedFont != 0 {
			row.Family = probeFontFamilyName(mappedFont)
			var ff uintptr
			if int32(probeComCall(mappedFont, dwSlotFontCreateFontFace, uintptr(unsafe.Pointer(&ff)))) >= 0 && ff != 0 {
				row.FaceIndex = int(uint32(probeComCall(ff, dwSlotFontFaceGetIndex)))
				row.Path = dwriteFontFacePath(ff)
				probeComRelease(ff)
			}
			probeComRelease(mappedFont)
		}
		rep.Fallback = append(rep.Fallback, row)
		t.Logf("MapCharacters %-12s u16=%d hr=%d mapped=%d matched=%v family=%q idx=%d path=%q scale=%.4f activeSrc=%d",
			tc.label, u16Len, hr, mappedLen, row.Matched, row.Family, row.FaceIndex, row.Path, scale, row.ActiveSource)

		if hr != dwSOK {
			t.Errorf("MapCharacters(%s): HRESULT 0x%08x", tc.label, uint32(hr))
		}
		if mappedLen == 0 {
			t.Errorf("MapCharacters(%s): mappedLength == 0", tc.label)
		}
		if tc.wantMatched && (!row.Matched || scale <= 0) {
			t.Errorf("MapCharacters(%s): expected match with scale>0, got matched=%v scale=%v", tc.label, row.Matched, scale)
		}
		if row.ActiveSource != 0 {
			t.Errorf("MapCharacters(%s): COM source leak, active=%d", tc.label, row.ActiveSource)
		}
	}

	probeWriteCoreArtifact(t, "abi", rep)
}

type probeShapeCase struct {
	label  string
	text   string
	script language.Script
	rtl    bool
	wght   float32
	opsz   float32
}

func probeShapeWithFont(ft *font.Font, tc probeShapeCase) ([]harfbuzz.GlyphInfo, []harfbuzz.GlyphPosition) {
	face := font.NewFace(ft)
	if tc.wght > 0 || tc.opsz > 0 {
		var vars []font.Variation
		if tc.wght > 0 {
			vars = append(vars, font.Variation{Tag: tagWght, Value: tc.wght})
		}
		if tc.opsz > 0 {
			vars = append(vars, font.Variation{Tag: tagOpsz, Value: tc.opsz})
		}
		face.SetVariations(vars)
	}
	hb := harfbuzz.NewFont(face)
	upem := int32(ft.Upem())
	if upem <= 0 {
		upem = 1000
	}
	hb.XScale = upem << 6
	hb.YScale = hb.XScale
	buf := harfbuzz.NewBuffer()
	runes := []rune(tc.text)
	buf.AddRunes(runes, 0, len(runes))
	if tc.rtl {
		buf.Props.Direction = harfbuzz.RightToLeft
	} else {
		buf.Props.Direction = harfbuzz.LeftToRight
	}
	buf.Props.Script = tc.script
	buf.Shape(hb, nil)
	return buf.Info, buf.Pos
}

func TestDWriteProbeTablesAndShaping(t *testing.T) {
	var rep probeCoreReport
	rep.Arch = runtime.GOARCH
	rep.WinBuild = windows.RtlGetVersion().BuildNumber
	rep.Timestamp = time.Now().Format(time.RFC3339)

	factory, _, err := newProbeFactory()
	if err != nil {
		t.Fatalf("DirectWrite factory init failed: %v", err)
	}
	defer probeComRelease(factory)

	targets := []struct {
		file   string
		family string
		colr   bool
		cases  []probeShapeCase
	}{
		{
			file: "SegUIVar.ttf",
			cases: []probeShapeCase{
				{label: "en_default", text: "Hello World typography 0123456789", script: language.Latin},
				{label: "en_ligatures", text: "fi fl ffi ffl office difficult", script: language.Latin},
				{label: "combining", text: "e\u0301 a\u0300\u0302 q\u0301 n\u0303", script: language.Latin},
				{label: "arabic", text: "مرحبا بالعالم", script: language.Arabic, rtl: true},
				{label: "var_bold_12", text: "Hello World fi office 012345", script: language.Latin, wght: 700, opsz: 12},
				{label: "var_light_28", text: "Hello World fi office 012345", script: language.Latin, wght: 300, opsz: 28},
			},
		},
		{
			file:   "msyh.ttc",
			family: "Microsoft YaHei UI",
			cases: []probeShapeCase{
				{label: "zh", text: "中文排版测试与微调，微软雅黑清晰锐度！", script: language.Han},
				{label: "en_mix", text: "Hello World 012345 fi fl", script: language.Latin},
				{label: "ja_kana", text: "日本語テストひらがなカタカナ", script: language.Hiragana},
			},
		},
		{
			file: "CascadiaMono.ttf",
			cases: []probeShapeCase{
				{label: "code_en", text: "func render(x, y float32) bool { return x >= 0 && y != 1.0 }", script: language.Latin},
				{label: "ligatures", text: "-> => != == >= <= fi fl", script: language.Latin},
				{label: "combining", text: "e\u0301 a\u0300", script: language.Latin},
			},
		},
		{
			file: "consola.ttf",
			cases: []probeShapeCase{
				{label: "code_en", text: "func render(x, y float32) bool { return x >= 0 && y != 1.0 }", script: language.Latin},
				{label: "ligatures", text: "fi fl office 0O1lI", script: language.Latin},
				{label: "combining", text: "e\u0301 a\u0300", script: language.Latin},
			},
		},
		{
			file: "segoeui.ttf",
			cases: []probeShapeCase{
				{label: "en", text: "Hello World typography", script: language.Latin},
				{label: "ligatures", text: "fi fl ffi ffl office", script: language.Latin},
				{label: "combining", text: "e\u0301 a\u0300\u0302 q\u0301", script: language.Latin},
				{label: "arabic", text: "مرحبا بالعالم", script: language.Arabic, rtl: true},
			},
		},
		{
			file: "malgun.ttf",
			cases: []probeShapeCase{
				{label: "ko", text: "한국어 테스트 문자 012345", script: language.Hangul},
			},
		},
		{
			file: "seguiemj.ttf",
			colr: true,
			cases: []probeShapeCase{
				{label: "emoji", text: "😀👍🏽❤\ufe0f", script: language.Common},
			},
		},
	}

	tagCOLR := ot.MustNewTag("COLR")
	tagCPAL := ot.MustNewTag("CPAL")

	for _, tgt := range targets {
		path, faceIdx, ok := probeFindCoreFont(tgt.file, tgt.family)
		if !ok {
			t.Logf("font %s absent, skipping", tgt.file)
			continue
		}
		dwFace, err := probeOpenFontFile(factory, path, faceIdx)
		if err != nil {
			t.Errorf("open %s[%d]: %v", tgt.file, faceIdx, err)
			continue
		}

		// Measure full parseSFNTFile cost.
		var base, after, live runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&base)
		startFull := time.Now()
		f, err := os.Open(path)
		if err != nil {
			probeComRelease(dwFace)
			t.Fatal(err)
		}
		ftFull, colrFull, errFull := parseSFNTFile(f, path, faceIdx, tgt.colr)
		f.Close()
		fullDur := time.Since(startFull)
		runtime.ReadMemStats(&after)
		runtime.GC()
		runtime.ReadMemStats(&live)
		if errFull != nil {
			probeComRelease(dwFace)
			t.Fatalf("parseSFNTFile(%s[%d]): %v", tgt.file, faceIdx, errFull)
		}
		fullLive := int64(live.HeapAlloc) - int64(base.HeapAlloc)
		fullTotal := int64(after.TotalAlloc - base.TotalAlloc)
		fullMallocs := after.Mallocs - base.Mallocs

		// Measure TryGetFontTable + shapingFont cost.
		var stats probeTableStats
		hasCOLR := probeHasFontTable(dwFace, tagCOLR, &stats)
		hasCPAL := probeHasFontTable(dwFace, tagCPAL, &stats)
		runtime.GC()
		runtime.ReadMemStats(&base)
		startDW := time.Now()
		ftDW, errDW := shapingFont(
			func(tag ot.Tag) []byte { return probeTryGetFontTable(dwFace, tag, &stats) },
			func(tag ot.Tag) bool { return probeHasFontTable(dwFace, tag, &stats) },
		)
		dwDur := time.Since(startDW)
		runtime.ReadMemStats(&after)
		runtime.GC()
		runtime.ReadMemStats(&live)
		if errDW != nil {
			probeComRelease(dwFace)
			t.Fatalf("shapingFont(%s[%d]): %v", tgt.file, faceIdx, errDW)
		}
		dwLive := int64(live.HeapAlloc) - int64(base.HeapAlloc)
		dwTotal := int64(after.TotalAlloc - base.TotalAlloc)
		dwMallocs := after.Mallocs - base.Mallocs

		if stats.ctxNonNull != stats.ctxReleased {
			t.Errorf("%s: unpaired TryGetFontTable contexts nonNull=%d released=%d", tgt.file, stats.ctxNonNull, stats.ctxReleased)
		}

		// Verify COLRv0 / ColorLayers behavior for seguiemj.ttf.
		colorFmt := NoColor
		if fChk, ldChk, errChk := openFace(path, faceIdx); errChk == nil {
			colorFmt = detectColorFormat(ldChk)
			fChk.Close()
		}
		shapingHasCOLR := false
		for _, tn := range stats.tables {
			if tn == "COLR" {
				shapingHasCOLR = true
			}
		}
		if tgt.colr {
			if colorFmt != ColorLayers {
				t.Errorf("%s: expected ColorLayers, got %v", tgt.file, colorFmt)
			}
			if !hasCOLR || !hasCPAL {
				t.Errorf("%s: TryGetFontTable missing COLR(%v)/CPAL(%v)", tgt.file, hasCOLR, hasCPAL)
			}
			if shapingHasCOLR {
				t.Errorf("%s: shapingFont unexpectedly fetched COLR", tgt.file)
			}
			if colrFull == nil {
				t.Errorf("%s: parseSFNTFile(colrLayers=true) returned nil colr", tgt.file)
			}
		}

		// Verify 100% glyph-by-glyph shaping parity.
		mismatches := 0
		for _, sc := range tgt.cases {
			infoA, posA := probeShapeWithFont(ftFull, sc)
			infoB, posB := probeShapeWithFont(ftDW, sc)
			if len(infoA) != len(infoB) {
				mismatches++
				t.Errorf("%s/%s: glyph count mismatch full=%d dw=%d", tgt.file, sc.label, len(infoA), len(infoB))
				continue
			}
			for i := range infoA {
				if infoA[i].Glyph != infoB[i].Glyph ||
					infoA[i].Cluster != infoB[i].Cluster ||
					posA[i].XAdvance != posB[i].XAdvance ||
					posA[i].YAdvance != posB[i].YAdvance ||
					posA[i].XOffset != posB[i].XOffset ||
					posA[i].YOffset != posB[i].YOffset {
					mismatches++
					t.Errorf("%s/%s[%d]: full=(gid=%d cl=%d adv=%d,%d off=%d,%d) dw=(gid=%d cl=%d adv=%d,%d off=%d,%d)",
						tgt.file, sc.label, i,
						infoA[i].Glyph, infoA[i].Cluster, posA[i].XAdvance, posA[i].YAdvance, posA[i].XOffset, posA[i].YOffset,
						infoB[i].Glyph, infoB[i].Cluster, posB[i].XAdvance, posB[i].YAdvance, posB[i].XOffset, posB[i].YOffset)
				}
			}
		}

		runtime.KeepAlive(ftFull)
		runtime.KeepAlive(colrFull)
		runtime.KeepAlive(ftDW)
		probeComRelease(dwFace)

		redPct := 0.0
		if fullLive > 0 {
			redPct = (1 - float64(dwLive)/float64(fullLive)) * 100
		}
		cfName := "NoColor"
		switch colorFmt {
		case ColorBitmap:
			cfName = "ColorBitmap"
		case ColorLayers:
			cfName = "ColorLayers"
		}
		row := probeFontCostRow{
			Font: tgt.file, Path: path, FaceIndex: faceIdx,
			ColorFormat: cfName, COLRPresent: hasCOLR, CPALPresent: hasCPAL,
			ShapingHasCOLR: shapingHasCOLR, FullCOLRNonNil: colrFull != nil,
			TableCalls: stats.calls, TableExists: stats.exists,
			TableCtxNonNull: stats.ctxNonNull, TableCtxReleased: stats.ctxReleased,
			TableBytesCopied: stats.bytesCopied,
			FullHeapAlloc:    fullLive, FullTotalAlloc: fullTotal, FullMallocs: fullMallocs,
			FullParseMS: float64(fullDur.Microseconds()) / 1000.0,
			DWHeapAlloc: dwLive, DWTotalAlloc: dwTotal, DWMallocs: dwMallocs,
			DWParseMS:        float64(dwDur.Microseconds()) / 1000.0,
			HeapReductionPct: redPct,
			ShapeSamples:     len(tgt.cases), ShapeMismatches: mismatches,
		}
		rep.Fonts = append(rep.Fonts, row)
		t.Logf("FONT %-16s idx=%d color=%s colr=%v/%v(full=%v,shp=%v) tbl(call=%d,ex=%d,ctx=%d/%d,%dB) full=(live=%d total=%d malloc=%d %.2fms) dw=(live=%d total=%d malloc=%d %.2fms) heapRed=%.1f%% shapeMismatch=%d/%d",
			row.Font, row.FaceIndex, row.ColorFormat, row.COLRPresent, row.CPALPresent,
			row.FullCOLRNonNil, row.ShapingHasCOLR,
			row.TableCalls, row.TableExists, row.TableCtxNonNull, row.TableCtxReleased, row.TableBytesCopied,
			row.FullHeapAlloc, row.FullTotalAlloc, row.FullMallocs, row.FullParseMS,
			row.DWHeapAlloc, row.DWTotalAlloc, row.DWMallocs, row.DWParseMS,
			row.HeapReductionPct, row.ShapeMismatches, row.ShapeSamples)
	}

	probeWriteCoreArtifact(t, "tables", rep)
}
