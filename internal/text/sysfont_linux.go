//go:build linux && !android

package text

import (
	"errors"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	fcResultMatch       = 0
	fcResultNoMatch     = 1
	fcResultOutOfMemory = 4
	fcMatchPattern      = 0
)

var (
	// fcMu serializes all Fontconfig C calls across FontSystem instances so
	// older Fontconfig global default-config state cannot race. Lock ordering:
	// FontSystem.mu may be held before fcMu (lookupSystemFamily), never vice
	// versa; dynamic fallback queries drop FontSystem.mu before acquiring fcMu.
	fcMu      sync.Mutex
	fcOnce    sync.Once
	fcErr     error
	fcSortErr error

	fcDefaultLibNames = []string{"libfontconfig.so.1", "libfontconfig.so"}

	fcInit              func() int32
	fcPatternCreate     func() uintptr
	fcPatternDestroy    func(p uintptr)
	fcPatternAddString  func(p uintptr, object, s *byte) int32
	fcPatternGetString  func(p uintptr, object *byte, n int32, s *uintptr) int32
	fcPatternGetInteger func(p uintptr, object *byte, n int32, i *int32) int32
	fcObjectSetCreate   func() uintptr
	fcObjectSetDestroy  func(os uintptr)
	fcObjectSetAdd      func(os uintptr, object *byte) int32
	fcFontList          func(config, p, os uintptr) uintptr
	fcFontSetDestroy    func(s uintptr)

	fcConfigSubstitute  func(config, p uintptr, kind int32) int32
	fcDefaultSubstitute func(p uintptr)
	fcFontSort          func(config, p uintptr, trim int32, csp uintptr, result *int32) uintptr
	fcCharSetCreate     func() uintptr
	fcCharSetDestroy    func(fcs uintptr)
	fcCharSetAddChar    func(fcs uintptr, ucs4 uint32) int32
	fcCharSetHasChar    func(fcs uintptr, ucs4 uint32) int32
	fcPatternAddCharSet func(p uintptr, object *byte, c uintptr) int32
	fcPatternAddBool    func(p uintptr, object *byte, b int32) int32
	fcPatternAddInteger func(p uintptr, object *byte, i int32) int32
	fcPatternAddLangSet func(p uintptr, object *byte, ls uintptr) int32
	fcPatternGetBool    func(p uintptr, object *byte, n int32, b *int32) int32
	fcPatternGetCharSet func(p uintptr, object *byte, n int32, c *uintptr) int32
	fcLangSetCreate     func() uintptr
	fcLangSetDestroy    func(ls uintptr)
	fcLangSetAdd        func(ls uintptr, lang *byte) int32

	fcAttrFamily   = []byte("family\x00")
	fcAttrFile     = []byte("file\x00")
	fcAttrIndex    = []byte("index\x00")
	fcAttrCharset  = []byte("charset\x00")
	fcAttrScalable = []byte("scalable\x00")
	fcAttrOutline  = []byte("outline\x00")
	fcAttrColor    = []byte("color\x00")
	fcAttrWeight   = []byte("weight\x00")
	fcAttrSlant    = []byte("slant\x00")
	fcAttrLang     = []byte("lang\x00")
)

type fcFontSet struct {
	nfont int32
	sfont int32
	fonts uintptr
}

type fcSymbol struct {
	dst  any
	name string
}

func fcBaseSymbols() []fcSymbol {
	return []fcSymbol{
		{&fcInit, "FcInit"},
		{&fcPatternCreate, "FcPatternCreate"},
		{&fcPatternDestroy, "FcPatternDestroy"},
		{&fcPatternAddString, "FcPatternAddString"},
		{&fcPatternGetString, "FcPatternGetString"},
		{&fcPatternGetInteger, "FcPatternGetInteger"},
		{&fcObjectSetCreate, "FcObjectSetCreate"},
		{&fcObjectSetDestroy, "FcObjectSetDestroy"},
		{&fcObjectSetAdd, "FcObjectSetAdd"},
		{&fcFontList, "FcFontList"},
		{&fcFontSetDestroy, "FcFontSetDestroy"},
	}
}

func fcSortSymbols() []fcSymbol {
	return []fcSymbol{
		{&fcConfigSubstitute, "FcConfigSubstitute"},
		{&fcDefaultSubstitute, "FcDefaultSubstitute"},
		{&fcFontSort, "FcFontSort"},
		{&fcCharSetCreate, "FcCharSetCreate"},
		{&fcCharSetDestroy, "FcCharSetDestroy"},
		{&fcCharSetAddChar, "FcCharSetAddChar"},
		{&fcCharSetHasChar, "FcCharSetHasChar"},
		{&fcPatternAddCharSet, "FcPatternAddCharSet"},
		{&fcPatternAddBool, "FcPatternAddBool"},
		{&fcPatternAddInteger, "FcPatternAddInteger"},
		{&fcPatternAddLangSet, "FcPatternAddLangSet"},
		{&fcPatternGetBool, "FcPatternGetBool"},
		{&fcPatternGetCharSet, "FcPatternGetCharSet"},
		{&fcLangSetCreate, "FcLangSetCreate"},
		{&fcLangSetDestroy, "FcLangSetDestroy"},
		{&fcLangSetAdd, "FcLangSetAdd"},
	}
}

func fontconfigAvailable() bool {
	fcOnce.Do(func() { fcErr = loadFontconfig() })
	return fcErr == nil
}

func fontconfigFallbackAvailable() bool {
	return fontconfigAvailable() && fcSortErr == nil
}

func openFontconfigFrom(names ...string) (uintptr, error) {
	var lib uintptr
	var err error
	for _, name := range names {
		lib, err = purego.Dlopen(name, purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err == nil && lib != 0 {
			return lib, nil
		}
	}
	if err != nil {
		return 0, err
	}
	return 0, errors.New("text: fontconfig library not found")
}

// bindFCSymbols verifies every symbol via Dlsym before registering any function
// pointers so partial symbol sets never leave half-bound globals.
func bindFCSymbols(lib uintptr, syms []fcSymbol) error {
	for _, s := range syms {
		if _, err := purego.Dlsym(lib, s.name); err != nil {
			return err
		}
	}
	for _, s := range syms {
		purego.RegisterLibFunc(s.dst, lib, s.name)
	}
	return nil
}

// probeFontconfigFrom opens path, verifies all required base and dynamic
// fallback symbols exist without mutating global bindings, and closes it.
func probeFontconfigFrom(path string) error {
	lib, err := openFontconfigFrom(path)
	if err != nil {
		return err
	}
	defer func() { _ = purego.Dlclose(lib) }()
	for _, s := range fcBaseSymbols() {
		if _, err := purego.Dlsym(lib, s.name); err != nil {
			return err
		}
	}
	for _, s := range fcSortSymbols() {
		if _, err := purego.Dlsym(lib, s.name); err != nil {
			return err
		}
	}
	return nil
}

func loadFontconfig() error {
	lib, err := openFontconfigFrom(fcDefaultLibNames...)
	if err != nil {
		return err
	}
	if err := bindFCSymbols(lib, fcBaseSymbols()); err != nil {
		_ = purego.Dlclose(lib)
		return err
	}
	if fcInit() == 0 {
		_ = purego.Dlclose(lib)
		return errors.New("text: FcInit failed")
	}
	// Missing extended symbols disable only dynamic FcFontSort fallback; family
	// lookup via FcFontList remains operational.
	fcSortErr = bindFCSymbols(lib, fcSortSymbols())
	return nil
}

// lookupSystemFamily queries fontconfig for installed faces matching family.
func lookupSystemFamily(family string) ([]sysFontCandidate, bool) {
	if !fontconfigAvailable() {
		return nil, false
	}
	family = strings.TrimSpace(family)
	if family == "" {
		return nil, true
	}
	fcMu.Lock()
	defer fcMu.Unlock()

	pat := fcPatternCreate()
	if pat == 0 {
		return nil, false
	}
	defer fcPatternDestroy(pat)

	famC := append([]byte(family), 0)
	addOK := fcPatternAddString(pat, &fcAttrFamily[0], &famC[0])
	runtime.KeepAlive(famC)
	if addOK == 0 {
		return nil, false
	}
	oset := fcObjectSetCreate()
	if oset == 0 {
		return nil, false
	}
	defer fcObjectSetDestroy(oset)
	if fcObjectSetAdd(oset, &fcAttrFile[0]) == 0 ||
		fcObjectSetAdd(oset, &fcAttrIndex[0]) == 0 ||
		fcObjectSetAdd(oset, &fcAttrFamily[0]) == 0 {
		return nil, false
	}

	setPtr := fcFontList(0, pat, oset)
	if setPtr == 0 {
		return nil, true
	}
	defer fcFontSetDestroy(setPtr)

	set := (*fcFontSet)(nativePtr(setPtr))
	if set.nfont <= 0 || set.fonts == 0 {
		return nil, true
	}
	pats := unsafe.Slice((*uintptr)(nativePtr(set.fonts)), int(set.nfont))
	out := make([]sysFontCandidate, 0, len(pats))
	seen := make(map[fontKey]bool, len(pats))
	for _, p := range pats {
		if p == 0 {
			continue
		}
		var filePtr uintptr
		if fcPatternGetString(p, &fcAttrFile[0], 0, &filePtr) != fcResultMatch || filePtr == 0 {
			continue
		}
		path := cStrPtr(filePtr)
		if path == "" {
			continue
		}
		var idx int32
		if fcPatternGetInteger(p, &fcAttrIndex[0], 0, &idx) != fcResultMatch {
			idx = 0
		}
		if idx < 0 {
			continue
		}
		faceIdx := normalizeFCFaceIndex(idx)
		matchedFam := ""
		for n := int32(0); ; n++ {
			var famPtr uintptr
			if fcPatternGetString(p, &fcAttrFamily[0], n, &famPtr) != fcResultMatch || famPtr == 0 {
				break
			}
			s := cStrPtr(famPtr)
			if familyKey(s) == familyKey(family) {
				matchedFam = s
				break
			}
			if matchedFam == "" {
				matchedFam = s
			}
		}
		if matchedFam != "" && familyKey(matchedFam) != familyKey(family) {
			continue
		}
		fk := fontKey{path: path, index: faceIdx}
		if seen[fk] {
			continue
		}
		seen[fk] = true
		out = append(out, sysFontCandidate{path: path, index: faceIdx, family: matchedFam})
	}
	return out, true
}

func cStrPtr(p uintptr) string {
	if p == 0 {
		return ""
	}
	const maxLen = 4096
	b := unsafe.Slice((*byte)(nativePtr(p)), maxLen)
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
