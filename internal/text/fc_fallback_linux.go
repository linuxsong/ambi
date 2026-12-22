//go:build linux && !android

package text

import (
	"runtime"
	"unsafe"
)

// maxFCFallbackCandidates caps the number of filtered SFNT candidates returned
// from a single FcFontSort call.
const maxFCFallbackCandidates = 64

func fcCStrPtr(p uintptr) (string, bool) {
	if p == 0 {
		return "", false
	}
	const maxLen = 4096
	b := unsafe.Slice((*byte)(nativePtr(p)), maxLen)
	for i, c := range b {
		if c == 0 {
			return string(b[:i]), i > 0
		}
	}
	return "", false
}

func fcCharsetCoversRunes(csPtr uintptr, runes []rune) bool {
	for _, r := range runes {
		if fcCharSetHasChar(csPtr, uint32(r)) == 0 {
			return false
		}
	}
	return true
}

func fcPatternReadCandidate(p uintptr, runes []rune, allowEmoji bool) (fcFallbackCandidate, bool) {
	if p == 0 {
		return fcFallbackCandidate{}, false
	}
	var isColor int32
	color := fcPatternGetBool(p, &fcAttrColor[0], 0, &isColor) == fcResultMatch && isColor != 0
	if color && !allowEmoji {
		return fcFallbackCandidate{}, false
	}
	var filePtr uintptr
	if fcPatternGetString(p, &fcAttrFile[0], 0, &filePtr) != fcResultMatch {
		return fcFallbackCandidate{}, false
	}
	path, ok := fcCStrPtr(filePtr)
	if !ok || !isSFNTFontPath(path) {
		return fcFallbackCandidate{}, false
	}
	var idx int32
	if fcPatternGetInteger(p, &fcAttrIndex[0], 0, &idx) != fcResultMatch {
		idx = 0
	}
	if idx < 0 {
		return fcFallbackCandidate{}, false
	}
	faceIdx := normalizeFCFaceIndex(idx)
	var csPtr uintptr
	hasCS := fcPatternGetCharSet(p, &fcAttrCharset[0], 0, &csPtr) == fcResultMatch && csPtr != 0
	if hasCS && !fcCharsetCoversRunes(csPtr, runes) {
		return fcFallbackCandidate{}, false
	}
	return fcFallbackCandidate{
		path:       path,
		index:      faceIdx,
		color:      color,
		hasCharset: hasCS,
		coversAll:  hasCS,
	}, true
}

// fcFontSortQuery runs Fontconfig FcFontSort for q and returns filtered SFNT
// candidates without holding FontSystem.mu. All Fontconfig objects are
// destroyed before returning so callers never touch C pointers or leak heap.
func fcFontSortQuery(q fcFallbackQuery) ([]fcFallbackCandidate, bool) {
	if len(q.runes) == 0 || !fontconfigFallbackAvailable() {
		return nil, false
	}
	fcMu.Lock()
	defer fcMu.Unlock()

	pat := fcPatternCreate()
	if pat == 0 {
		return nil, false
	}
	defer fcPatternDestroy(pat)

	cs := fcCharSetCreate()
	if cs == 0 {
		return nil, false
	}
	defer fcCharSetDestroy(cs)
	for _, r := range q.runes {
		if fcCharSetAddChar(cs, uint32(r)) == 0 {
			return nil, false
		}
	}
	if fcPatternAddCharSet(pat, &fcAttrCharset[0], cs) == 0 {
		return nil, false
	}
	if fcPatternAddBool(pat, &fcAttrScalable[0], 1) == 0 {
		return nil, false
	}
	if !q.allowEmoji {
		if fcPatternAddBool(pat, &fcAttrOutline[0], 1) == 0 ||
			fcPatternAddBool(pat, &fcAttrColor[0], 0) == 0 {
			return nil, false
		}
	}
	if fcPatternAddInteger(pat, &fcAttrWeight[0], fcFontWeight(q.weight)) == 0 ||
		fcPatternAddInteger(pat, &fcAttrSlant[0], fcFontSlant(q.italic)) == 0 {
		return nil, false
	}
	if lang := fcLangTag(q.locale); lang != "" {
		ls := fcLangSetCreate()
		if ls == 0 {
			return nil, false
		}
		defer fcLangSetDestroy(ls)
		langC := append([]byte(lang), 0)
		added := fcLangSetAdd(ls, &langC[0])
		runtime.KeepAlive(langC)
		if added != 0 {
			_ = fcPatternAddLangSet(pat, &fcAttrLang[0], ls)
		}
	}

	_ = fcConfigSubstitute(0, pat, fcMatchPattern)
	fcDefaultSubstitute(pat)

	res := int32(fcResultMatch)
	setPtr := fcFontSort(0, pat, 1, 0, &res)
	if setPtr == 0 {
		return nil, res == fcResultNoMatch
	}
	defer fcFontSetDestroy(setPtr)
	if res == fcResultOutOfMemory {
		return nil, false
	}

	set := (*fcFontSet)(nativePtr(setPtr))
	if set.nfont <= 0 || set.fonts == 0 {
		return nil, true
	}
	pats := unsafe.Slice((*uintptr)(nativePtr(set.fonts)), int(set.nfont))
	out := make([]fcFallbackCandidate, 0, min(len(pats), maxFCFallbackCandidates))
	seen := make(map[fontKey]struct{}, min(len(pats), maxFCFallbackCandidates))
	for _, p := range pats {
		cand, ok := fcPatternReadCandidate(p, q.runes, q.allowEmoji)
		if !ok {
			continue
		}
		fk := fontKey{path: cand.path, index: cand.index}
		if _, dup := seen[fk]; dup {
			continue
		}
		seen[fk] = struct{}{}
		out = append(out, cand)
		if len(out) >= maxFCFallbackCandidates {
			break
		}
	}
	return out, true
}
