//go:build darwin && !ios && arm64

package text

import (
	"strings"
)

// lookupSystemFamily queries CoreText by family name and returns all matching
// local font file faces without enumerating the entire system font library.
func lookupSystemFamily(family string) ([]sysFontCandidate, bool) {
	if !coreTextAvailable() {
		return nil, false
	}
	family = strings.TrimSpace(family)
	if family == "" {
		return nil, true
	}
	cfName := cfStringFrom(family)
	if cfName == 0 {
		return nil, true
	}
	defer cfRelease(cfName)

	attrs := cfDictionaryCreate(0, &ctFontFamilyNameAttribute, &cfName, 1, cfDictKeyCallBacks, cfDictValueCallBacks)
	if attrs == 0 {
		return nil, false
	}
	defer cfRelease(attrs)

	desc := ctFontDescriptorCreateWithAttributes(attrs)
	if desc == 0 {
		return nil, false
	}
	defer cfRelease(desc)

	matches := ctFontDescriptorCreateMatchingFontDescriptors(desc, ctFamilyNameMandatorySet)
	if matches == 0 {
		return nil, true
	}
	defer cfRelease(matches)

	n := cfArrayGetCount(matches)
	out := make([]sysFontCandidate, 0, n)
	seen := make(map[fontKey]bool, n)
	var buf [1024]byte
	for i := range n {
		d := cfArrayGetValueAtIndex(matches, i)
		if d == 0 {
			continue
		}
		fam := cfString(ctFontDescriptorCopyAttribute(d, ctFontFamilyNameAttribute))
		if fam != "" && familyKey(fam) != familyKey(family) {
			continue
		}
		url := ctFontDescriptorCopyAttribute(d, ctFontURLAttribute)
		if url == 0 {
			continue
		}
		ok := cfURLGetFileSystemRepresentation(url, true, &buf[0], len(buf))
		cfRelease(url)
		if !ok {
			continue
		}
		path := cString(buf[:])
		if path == "" {
			continue
		}
		ps := cfString(ctFontDescriptorCopyAttribute(d, ctFontNameAttribute))
		if ps == "" {
			continue
		}
		idx, ok := otFaceIndex(path, ps)
		if !ok {
			continue
		}
		fk := fontKey{path: path, index: idx}
		if seen[fk] {
			continue
		}
		seen[fk] = true
		out = append(out, sysFontCandidate{path: path, index: idx, family: fam, psName: otFacePS(path, idx)})
	}
	return out, true
}
