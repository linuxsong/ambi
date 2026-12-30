//go:build windows && (amd64 || arm64)

package text

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dwSlotFactory2GetSystemFontFallback = 26
	dwSlotFontFallbackMapCharacters     = 3
	dwSlotFontCreateFontFace            = 13
	dwSlotFontFaceGetIndex              = 5

	dwFontStyleNormal   = 0
	dwFontStyleItalic   = 2
	dwFontStretchNormal = 5

	dwHeapZeroMemory = 0x00000008

	// Upper bounds on native COM analysis-source buffer lengths (UTF-16 code units).
	maxDWFallbackTextUTF16   = 4096
	maxDWFallbackLocaleUTF16 = 256

	dwHROK          uintptr = 0
	dwHRNoInterface uintptr = 0x80004002
	dwHRPointer     uintptr = 0x80004003
	dwHRFail        uintptr = 0x80004005
)

var (
	iidIUnknown = windows.GUID{
		Data1: 0x00000000,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIDWriteTextAnalysisSource = windows.GUID{
		Data1: 0x688e1a58,
		Data2: 0x5094,
		Data3: 0x47c8,
		Data4: [8]byte{0xad, 0xc8, 0xfb, 0xce, 0xa6, 0x0a, 0xe9, 0x2b},
	}

	dwKernel32DLL      = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessHeap = dwKernel32DLL.NewProc("GetProcessHeap")
	procHeapAlloc      = dwKernel32DLL.NewProc("HeapAlloc")
	procHeapFree       = dwKernel32DLL.NewProc("HeapFree")

	dwProcessHeap = sync.OnceValue(func() uintptr {
		if procGetProcessHeap.Find() != nil || procHeapAlloc.Find() != nil || procHeapFree.Find() != nil {
			return 0
		}
		h, _, _ := procGetProcessHeap.Call()
		return h
	})

	// Leak-tracking counters observed by Windows tests to verify zero COM leaks.
	dwActiveTextSources   atomic.Int64
	dwActiveFontFallbacks atomic.Int64

	errDWTextSourceAlloc = errors.New("text: DirectWrite: failed to allocate native text analysis source")
)

func dwAllocNative(size uintptr) uintptr {
	heap := dwProcessHeap()
	if heap == 0 || size == 0 {
		return 0
	}
	ptr, _, _ := procHeapAlloc.Call(heap, dwHeapZeroMemory, size)
	return ptr
}

func dwFreeNative(ptr uintptr) {
	if ptr == 0 {
		return
	}
	if heap := dwProcessHeap(); heap != 0 {
		_, _, _ = procHeapFree.Call(heap, 0, ptr)
	}
}

// dwTextSourceNative is the native-heap COM object implementing
// IDWriteTextAnalysisSource. Both the object header and its UTF-16 text and
// NUL-terminated locale buffers reside in a single Win32 process-heap block so
// no Go pointers cross into COM and buffers remain valid until Release drops
// refs to zero.
type dwTextSourceNative struct {
	vtable     uintptr      // offset 0
	refs       atomic.Int32 // offset 8
	readingDir uint32       // offset 12
	textLen    uint32       // offset 16 (UTF-16 code units)
	localeLen  uint32       // offset 20 (UTF-16 code units, includes NUL)
	textOff    uint32       // offset 24 (byte offset from object base)
	localeOff  uint32       // offset 28 (byte offset from object base)
}

var (
	_ = [1]struct{}{}[unsafe.Offsetof(dwTextSourceNative{}.vtable)-0]
	_ = [1]struct{}{}[unsafe.Offsetof(dwTextSourceNative{}.refs)-8]
	_ = [1]struct{}{}[unsafe.Sizeof(dwTextSourceNative{})-32]
)

// dwTextSourceVtable allocates the 8-slot IDWriteTextAnalysisSource vtable once
// per process on the native process heap; windows.NewCallback trampolines are
// immortal and must never be allocated per call.
var dwTextSourceVtable = sync.OnceValue(func() uintptr {
	methods := [8]uintptr{
		windows.NewCallback(dwTextSourceQueryInterface),
		windows.NewCallback(dwTextSourceAddRef),
		windows.NewCallback(dwTextSourceRelease),
		windows.NewCallback(dwTextSourceGetTextAtPosition),
		windows.NewCallback(dwTextSourceGetTextBeforePosition),
		windows.NewCallback(dwTextSourceGetParagraphReadingDirection),
		windows.NewCallback(dwTextSourceGetLocaleName),
		windows.NewCallback(dwTextSourceGetNumberSubstitution),
	}
	ptr := dwAllocNative(unsafe.Sizeof(methods))
	if ptr != 0 {
		*(*[8]uintptr)(nativePtr(ptr)) = methods
	}
	return ptr
})

func newDWTextSourceNative(textUTF16, localeUTF16 []uint16, readingDir uint32) (uintptr, error) {
	if len(textUTF16) == 0 || len(textUTF16) > maxDWFallbackTextUTF16 ||
		len(localeUTF16) == 0 || len(localeUTF16) > maxDWFallbackLocaleUTF16 ||
		localeUTF16[len(localeUTF16)-1] != 0 {
		return 0, errDWTextSourceAlloc
	}
	vtable := dwTextSourceVtable()
	if vtable == 0 {
		return 0, errDWTextSourceAlloc
	}
	const headerSize = uint32(unsafe.Sizeof(dwTextSourceNative{}))
	textBytes := uint32(len(textUTF16)) * 2
	textOff := headerSize
	localeOff := (textOff + textBytes + 3) &^ 3
	localeBytes := uint32(len(localeUTF16)) * 2
	totalBytes := uintptr(localeOff + localeBytes)

	mem := dwAllocNative(totalBytes)
	if mem == 0 {
		return 0, errDWTextSourceAlloc
	}
	obj := (*dwTextSourceNative)(nativePtr(mem))
	obj.vtable = vtable
	obj.refs.Store(1)
	obj.readingDir = readingDir
	obj.textLen = uint32(len(textUTF16))
	obj.localeLen = uint32(len(localeUTF16))
	obj.textOff = textOff
	obj.localeOff = localeOff

	copy(unsafe.Slice((*uint16)(nativePtr(mem+uintptr(textOff))), len(textUTF16)), textUTF16)
	copy(unsafe.Slice((*uint16)(nativePtr(mem+uintptr(localeOff))), len(localeUTF16)), localeUTF16)
	dwActiveTextSources.Add(1)
	return mem, nil
}

var dwTestCallbackHook func(slot int)

func dwTextSourceQueryInterface(this, riid, out uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dwHRFail
			reportDWriteFFIPanic(r)
		}
	}()
	if out == 0 {
		return dwHRPointer
	}
	result := (*uintptr)(nativePtr(out))
	*result = 0
	if dwriteFFITripped() {
		return dwHRFail
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(0)
	}
	if this == 0 || riid == 0 {
		return dwHRPointer
	}
	iid := *(*windows.GUID)(nativePtr(riid))
	if iid != iidIUnknown && iid != iidIDWriteTextAnalysisSource {
		return dwHRNoInterface
	}
	obj := (*dwTextSourceNative)(nativePtr(this))
	if dwAtomicAddRef(&obj.refs) == 0 {
		return dwHRNoInterface
	}
	*result = this
	return dwHROK
}

func dwTextSourceAddRef(this uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 1
			reportDWriteFFIPanic(r)
		}
	}()
	if dwriteFFITripped() {
		return 1
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(1)
	}
	if this == 0 {
		return 0
	}
	obj := (*dwTextSourceNative)(nativePtr(this))
	return uintptr(dwAtomicAddRef(&obj.refs))
}

func dwTextSourceRelease(this uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 1
			reportDWriteFFIPanic(r)
		}
	}()
	if dwriteFFITripped() {
		return 1
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(2)
	}
	if this == 0 {
		return 0
	}
	obj := (*dwTextSourceNative)(nativePtr(this))
	rem, freed := dwAtomicRelease(&obj.refs)
	if freed {
		dwFreeNative(this)
		dwActiveTextSources.Add(-1)
	}
	return uintptr(rem)
}

func dwTextSourceObj(this, outA, outB uintptr) *dwTextSourceNative {
	if this == 0 || outA == 0 || outB == 0 {
		return nil
	}
	return (*dwTextSourceNative)(nativePtr(this))
}

func dwTextSourceGetTextAtPosition(this, textPosition, outTextString, outTextLength uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dwHRFail
			reportDWriteFFIPanic(r)
		}
	}()
	if outTextString != 0 {
		*(*uintptr)(nativePtr(outTextString)) = 0
	}
	if outTextLength != 0 {
		*(*uint32)(nativePtr(outTextLength)) = 0
	}
	if dwriteFFITripped() {
		return dwHRFail
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(3)
	}
	obj := dwTextSourceObj(this, outTextString, outTextLength)
	if obj == nil {
		return dwHRPointer
	}
	off, n, ok := dwTextRangeAt(obj.textLen, uint32(textPosition))
	if !ok {
		return dwHROK
	}
	*(*uintptr)(nativePtr(outTextString)) = this + uintptr(obj.textOff) + uintptr(off)*2
	*(*uint32)(nativePtr(outTextLength)) = n
	return dwHROK
}

func dwTextSourceGetTextBeforePosition(this, textPosition, outTextString, outTextLength uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dwHRFail
			reportDWriteFFIPanic(r)
		}
	}()
	if outTextString != 0 {
		*(*uintptr)(nativePtr(outTextString)) = 0
	}
	if outTextLength != 0 {
		*(*uint32)(nativePtr(outTextLength)) = 0
	}
	if dwriteFFITripped() {
		return dwHRFail
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(4)
	}
	obj := dwTextSourceObj(this, outTextString, outTextLength)
	if obj == nil {
		return dwHRPointer
	}
	n, ok := dwTextRangeBefore(obj.textLen, uint32(textPosition))
	if !ok {
		return dwHROK
	}
	*(*uintptr)(nativePtr(outTextString)) = this + uintptr(obj.textOff)
	*(*uint32)(nativePtr(outTextLength)) = n
	return dwHROK
}

func dwTextSourceGetParagraphReadingDirection(this uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(dwReadingDirectionLeftToRight)
			reportDWriteFFIPanic(r)
		}
	}()
	if dwriteFFITripped() {
		return uintptr(dwReadingDirectionLeftToRight)
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(5)
	}
	if this == 0 {
		return uintptr(dwReadingDirectionLeftToRight)
	}
	obj := (*dwTextSourceNative)(nativePtr(this))
	return uintptr(obj.readingDir)
}

func dwTextSourceGetLocaleName(this, textPosition, outTextLength, outLocaleName uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dwHRFail
			reportDWriteFFIPanic(r)
		}
	}()
	if outTextLength != 0 {
		*(*uint32)(nativePtr(outTextLength)) = 0
	}
	if outLocaleName != 0 {
		*(*uintptr)(nativePtr(outLocaleName)) = 0
	}
	if dwriteFFITripped() {
		return dwHRFail
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(6)
	}
	obj := dwTextSourceObj(this, outTextLength, outLocaleName)
	if obj == nil {
		return dwHRPointer
	}
	*(*uint32)(nativePtr(outTextLength)) = dwAttrLengthAt(obj.textLen, uint32(textPosition))
	*(*uintptr)(nativePtr(outLocaleName)) = this + uintptr(obj.localeOff)
	return dwHROK
}

func dwTextSourceGetNumberSubstitution(this, textPosition, outTextLength, outNumberSub uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dwHRFail
			reportDWriteFFIPanic(r)
		}
	}()
	if outTextLength != 0 {
		*(*uint32)(nativePtr(outTextLength)) = 0
	}
	if outNumberSub != 0 {
		*(*uintptr)(nativePtr(outNumberSub)) = 0
	}
	if dwriteFFITripped() {
		return dwHRFail
	}
	if dwTestCallbackHook != nil {
		dwTestCallbackHook(7)
	}
	obj := dwTextSourceObj(this, outTextLength, outNumberSub)
	if obj == nil {
		return dwHRPointer
	}
	*(*uint32)(nativePtr(outTextLength)) = dwAttrLengthAt(obj.textLen, uint32(textPosition))
	*(*uintptr)(nativePtr(outNumberSub)) = 0
	return dwHROK
}

// dwFallbackRef owns one IDWriteFontFallback COM pointer without referencing
// dwFontFallback so runtime.AddCleanup can release it safely if Close is skipped.
type dwFallbackRef struct {
	ptr atomic.Uintptr
}

func comReleaseSafe(ptr uintptr) {
	if ptr != 0 && !dwriteFFITripped() {
		comRelease(ptr)
	}
}

func (r *dwFallbackRef) release() {
	if r == nil || dwriteFFITripped() {
		return
	}
	if p := r.ptr.Swap(0); p != 0 && !dwriteFFITripped() {
		comRelease(p)
		dwActiveFontFallbacks.Add(-1)
	}
}

// dwFontFallback wraps IDWriteFontFallback obtained from
// IDWriteFactory2::GetSystemFontFallback with deterministic release semantics.
// Callers must serialize mapCharacters and close under FontSystem.mu; the
// lock-free GlyphRasterizer never accesses dwFontFallback.
type dwFontFallback struct {
	ref     *dwFallbackRef
	cleanup runtime.Cleanup
}

func newDWFontFallback() *dwFontFallback {
	if dwriteFFITripped() {
		return nil
	}
	_, factory2, err := getDWriteFactory()
	if err != nil || factory2 == 0 || dwriteFFITripped() {
		return nil
	}
	var fb uintptr
	hr := int32(comCall(factory2, dwSlotFactory2GetSystemFontFallback, uintptr(unsafe.Pointer(&fb))))
	runtime.KeepAlive(&fb)
	if hr < 0 || fb == 0 || dwriteFFITripped() {
		return nil
	}
	dwActiveFontFallbacks.Add(1)
	ref := &dwFallbackRef{}
	ref.ptr.Store(fb)
	out := &dwFontFallback{ref: ref}
	out.cleanup = runtime.AddCleanup(out, (*dwFallbackRef).release, ref)
	return out
}

func (f *dwFontFallback) close() {
	if f == nil || f.ref == nil {
		return
	}
	f.cleanup.Stop()
	f.ref.release()
}

func dwFontWeight(w Weight) uint32 {
	if w == 0 {
		return uint32(WeightRegular)
	}
	return uint32(min(max(int(w), 1), 999))
}

func dwFontStyle(italic bool) uint32 {
	if italic {
		return dwFontStyleItalic
	}
	return dwFontStyleNormal
}

// mapCharacters invokes IDWriteFontFallback::MapCharacters (12 COM arguments,
// all integer/pointer/enum slots across both windows/amd64 and windows/arm64;
// scale is a FLOAT* out-pointer rather than a by-value float) and resolves the
// matched IDWriteFont to its canonical local disk file path and face index.
func (f *dwFontFallback) mapCharacters(q dwFallbackQuery) (dwFallbackResult, bool) {
	if f == nil || f.ref == nil || len(q.utf16) == 0 || dwriteFFITripped() {
		return dwFallbackResult{}, false
	}
	fb := f.ref.ptr.Load()
	if fb == 0 {
		return dwFallbackResult{}, false
	}
	var locInline [dwFallbackInlineLocaleCap]uint16
	locUTF16, _ := encodeLocaleUTF16NUL(locInline[:], q.locale)
	src, err := newDWTextSourceNative(q.utf16, locUTF16, dwReadingDirectionLeftToRight)
	if err != nil || src == 0 {
		return dwFallbackResult{}, false
	}
	defer comReleaseSafe(src)

	var (
		mappedLen  uint32
		mappedFont uintptr
		scale      float32
	)
	hr := int32(comCall(
		fb,
		dwSlotFontFallbackMapCharacters,
		src,
		0,
		uintptr(len(q.utf16)),
		0,
		0,
		uintptr(dwFontWeight(q.weight)),
		uintptr(dwFontStyle(q.italic)),
		dwFontStretchNormal,
		uintptr(unsafe.Pointer(&mappedLen)),
		uintptr(unsafe.Pointer(&mappedFont)),
		uintptr(unsafe.Pointer(&scale)),
	))
	runtime.KeepAlive(&mappedLen)
	runtime.KeepAlive(&mappedFont)
	runtime.KeepAlive(&scale)
	runtime.KeepAlive(f)
	if dwriteFFITripped() {
		return dwFallbackResult{}, false
	}
	if mappedFont != 0 {
		defer comReleaseSafe(mappedFont)
	}
	if hr < 0 || mappedFont == 0 || !dwMappedCoversQuery(q.utf16, mappedLen) {
		return dwFallbackResult{}, false
	}
	// Reject invalid scale outputs. Valid scales are not applied to em size:
	// fallback faces keep the requested size to preserve the shared cross-platform
	// shaping model (matching CoreText and Skia) without per-query scaling.
	if !dwFallbackScaleValid(scale) {
		return dwFallbackResult{}, false
	}

	var fontFace uintptr
	hrFace := int32(comCall(mappedFont, dwSlotFontCreateFontFace, uintptr(unsafe.Pointer(&fontFace))))
	runtime.KeepAlive(&fontFace)
	if dwriteFFITripped() {
		return dwFallbackResult{}, false
	}
	if fontFace != 0 {
		defer comReleaseSafe(fontFace)
	}
	if hrFace < 0 || fontFace == 0 {
		return dwFallbackResult{}, false
	}
	faceIndex := int(uint32(comCall(fontFace, dwSlotFontFaceGetIndex)))
	if dwriteFFITripped() {
		return dwFallbackResult{}, false
	}
	path := dwriteFontFacePath(fontFace)
	if dwriteFFITripped() || path == "" || faceIndex < 0 {
		return dwFallbackResult{}, false
	}
	return dwFallbackResult{path: path, index: faceIndex}, true
}
