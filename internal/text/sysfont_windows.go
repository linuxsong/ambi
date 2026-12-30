//go:build windows

package text

import (
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	dwFactoryTypeShared  = 0
	dwSlotQueryInterface = 0
	dwSlotRelease        = 2
)

var (
	dwriteDLL               = windows.NewLazySystemDLL("dwrite.dll")
	procDWriteCreateFactory = dwriteDLL.NewProc("DWriteCreateFactory")

	dwFactoryOnce sync.Once
	dwFactory     uintptr
	dwFactory2    uintptr
	dwFactoryErr  error
)

var (
	iidIDWriteFactory = windows.GUID{
		Data1: 0xb859ee5a,
		Data2: 0xd838,
		Data3: 0x4b5b,
		Data4: [8]byte{0xa2, 0xe8, 0x1a, 0xdc, 0x7d, 0x93, 0xdb, 0x48},
	}
	iidIDWriteFactory2 = windows.GUID{
		Data1: 0x0439fc60,
		Data2: 0xca44,
		Data3: 0x4994,
		Data4: [8]byte{0x8d, 0xee, 0x3a, 0x9a, 0xf7, 0xb7, 0x32, 0xec},
	}
	iidIDWriteLocalFontFileLoader = windows.GUID{
		Data1: 0xb2d9f3ec,
		Data2: 0xc9fe,
		Data3: 0x4a11,
		Data4: [8]byte{0xa2, 0xec, 0xd8, 0x62, 0x08, 0xf7, 0xc0, 0xa2},
	}
)

// getDWriteFactory lazily initializes and returns the process-wide shared
// read-only IDWriteFactory and optional IDWriteFactory2. Callers must not
// release the returned pointers.
func getDWriteFactory() (factory, factory2 uintptr, err error) {
	dwFactoryOnce.Do(func() {
		if err := procDWriteCreateFactory.Find(); err != nil {
			dwFactoryErr = err
			return
		}
		var f uintptr
		hr, _, _ := procDWriteCreateFactory.Call(
			dwFactoryTypeShared,
			uintptr(unsafe.Pointer(&iidIDWriteFactory)),
			uintptr(unsafe.Pointer(&f)),
		)
		if int32(hr) < 0 || f == 0 {
			dwFactoryErr = fmt.Errorf("text: DWriteCreateFactory: HRESULT 0x%08x", uint32(hr))
			return
		}
		var f2 uintptr
		if int32(comCall(f, dwSlotQueryInterface, uintptr(unsafe.Pointer(&iidIDWriteFactory2)), uintptr(unsafe.Pointer(&f2)))) >= 0 {
			dwFactory2 = f2
		}
		dwFactory = f
	})
	return dwFactory, dwFactory2, dwFactoryErr
}

//go:uintptrescapes
func comCall(obj uintptr, slot int, args ...uintptr) uintptr {
	vtable := *(*uintptr)(nativePtr(obj))
	fn := *(*uintptr)(nativePtr(vtable + uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	var callArgs [16]uintptr
	callArgs[0] = obj
	if len(args) > len(callArgs)-1 {
		panic(fmt.Sprintf("text: comCall: too many arguments (%d)", len(args)))
	}
	n := 1 + copy(callArgs[1:], args)
	r0, _, _ := syscall.SyscallN(fn, callArgs[:n]...)
	return r0
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, dwSlotRelease)
	}
}

// lookupSystemFamily queries DirectWrite's system font collection by family
// name without scanning directories.
func lookupSystemFamily(family string) ([]sysFontCandidate, bool) {
	family = strings.TrimSpace(family)
	factory, _, err := getDWriteFactory()
	if err != nil || factory == 0 {
		return nil, false
	}

	var collection uintptr
	// IDWriteFactory::GetSystemFontCollection (slot 3)
	if int32(comCall(factory, 3, uintptr(unsafe.Pointer(&collection)), 0)) < 0 || collection == 0 {
		return nil, false
	}
	defer comRelease(collection)

	if family == "" {
		return nil, true
	}
	u16, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return nil, true
	}
	var famIndex uint32
	var exists int32
	// IDWriteFontCollection::FindFamilyName (slot 5)
	if int32(comCall(collection, 5, uintptr(unsafe.Pointer(u16)), uintptr(unsafe.Pointer(&famIndex)), uintptr(unsafe.Pointer(&exists)))) < 0 {
		return nil, false
	}
	if exists == 0 {
		return nil, true
	}

	var dwFamily uintptr
	// IDWriteFontCollection::GetFontFamily (slot 4)
	if int32(comCall(collection, 4, uintptr(famIndex), uintptr(unsafe.Pointer(&dwFamily)))) < 0 || dwFamily == 0 {
		return nil, true
	}
	defer comRelease(dwFamily)

	// IDWriteFontList::GetFontCount (slot 4)
	count := uint32(comCall(dwFamily, 4))
	out := make([]sysFontCandidate, 0, count)
	seen := make(map[fontKey]bool, count)
	for i := range count {
		var dwFont uintptr
		// IDWriteFontList::GetFont (slot 5)
		if int32(comCall(dwFamily, 5, uintptr(i), uintptr(unsafe.Pointer(&dwFont)))) < 0 || dwFont == 0 {
			continue
		}
		// IDWriteFont::GetSimulations (slot 10): skip DirectWrite simulated faces.
		sim := uint32(comCall(dwFont, 10))
		if sim != 0 {
			comRelease(dwFont)
			continue
		}
		var fontFace uintptr
		// IDWriteFont::CreateFontFace (slot 13)
		hrFace := int32(comCall(dwFont, 13, uintptr(unsafe.Pointer(&fontFace))))
		comRelease(dwFont)
		if hrFace < 0 || fontFace == 0 {
			continue
		}
		// IDWriteFontFace::GetIndex (slot 5)
		faceIndex := int(uint32(comCall(fontFace, 5)))
		path := dwriteFontFacePath(fontFace)
		comRelease(fontFace)
		if path == "" {
			continue
		}
		fk := fontKey{path: path, index: faceIndex}
		if seen[fk] {
			continue
		}
		seen[fk] = true
		out = append(out, sysFontCandidate{path: path, index: faceIndex, family: family})
	}
	return out, true
}

func dwriteFontFacePath(fontFace uintptr) string {
	if dwriteFFITripped() {
		return ""
	}
	var nFiles uint32
	// IDWriteFontFace::GetFiles (slot 4)
	if int32(comCall(fontFace, 4, uintptr(unsafe.Pointer(&nFiles)), 0)) < 0 || dwriteFFITripped() || nFiles == 0 {
		return ""
	}
	files := make([]uintptr, nFiles)
	if int32(comCall(fontFace, 4, uintptr(unsafe.Pointer(&nFiles)), uintptr(unsafe.Pointer(&files[0])))) < 0 || dwriteFFITripped() {
		return ""
	}
	defer func() {
		for _, f := range files {
			comReleaseSafe(f)
		}
	}()
	if files[0] == 0 {
		return ""
	}

	var refKey uintptr
	var refKeySize uint32
	// IDWriteFontFile::GetReferenceKey (slot 3)
	if int32(comCall(files[0], 3, uintptr(unsafe.Pointer(&refKey)), uintptr(unsafe.Pointer(&refKeySize)))) < 0 || dwriteFFITripped() || refKey == 0 {
		return ""
	}
	var loader uintptr
	// IDWriteFontFile::GetLoader (slot 4)
	if int32(comCall(files[0], 4, uintptr(unsafe.Pointer(&loader)))) < 0 || dwriteFFITripped() || loader == 0 {
		return ""
	}
	defer comReleaseSafe(loader)

	var localLoader uintptr
	// IUnknown::QueryInterface (slot 0)
	if int32(comCall(loader, 0, uintptr(unsafe.Pointer(&iidIDWriteLocalFontFileLoader)), uintptr(unsafe.Pointer(&localLoader)))) < 0 || dwriteFFITripped() || localLoader == 0 {
		return ""
	}
	defer comReleaseSafe(localLoader)

	var pathLen uint32
	// IDWriteLocalFontFileLoader::GetFilePathLengthFromKey (slot 4)
	if int32(comCall(localLoader, 4, refKey, uintptr(refKeySize), uintptr(unsafe.Pointer(&pathLen)))) < 0 || dwriteFFITripped() || pathLen == 0 || pathLen > 32768 {
		return ""
	}
	buf := make([]uint16, pathLen+1)
	// IDWriteLocalFontFileLoader::GetFilePathFromKey (slot 5)
	if int32(comCall(localLoader, 5, refKey, uintptr(refKeySize), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))) < 0 || dwriteFFITripped() {
		return ""
	}
	return windows.UTF16ToString(buf)
}
