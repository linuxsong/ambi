//go:build linux && !android

package text

import (
	"errors"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const fcResultMatch = 0

var (
	fcOnce sync.Once
	fcErr  error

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

	fcAttrFamily = []byte("family\x00")
	fcAttrFile   = []byte("file\x00")
	fcAttrIndex  = []byte("index\x00")
)

type fcFontSet struct {
	nfont int32
	sfont int32
	fonts uintptr
}

func fontconfigAvailable() bool {
	fcOnce.Do(func() { fcErr = loadFontconfig() })
	return fcErr == nil
}

func loadFontconfig() error {
	var lib uintptr
	var err error
	for _, name := range []string{"libfontconfig.so.1", "libfontconfig.so"} {
		lib, err = purego.Dlopen(name, purego.RTLD_LAZY|purego.RTLD_LOCAL)
		if err == nil {
			break
		}
	}
	if lib == 0 {
		if err != nil {
			return err
		}
		return errors.New("text: fontconfig library not found")
	}
	for _, s := range []struct {
		dst  any
		name string
	}{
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
	} {
		if _, err := purego.Dlsym(lib, s.name); err != nil {
			return err
		}
		purego.RegisterLibFunc(s.dst, lib, s.name)
	}
	if fcInit() == 0 {
		return errors.New("text: FcInit failed")
	}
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
	pat := fcPatternCreate()
	if pat == 0 {
		return nil, false
	}
	defer fcPatternDestroy(pat)

	famC := append([]byte(family), 0)
	if fcPatternAddString(pat, &fcAttrFamily[0], &famC[0]) == 0 {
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
		// Fontconfig encodes named variable instances in the upper 16 bits of index.
		faceIdx := int(uint32(idx) & 0xffff)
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
