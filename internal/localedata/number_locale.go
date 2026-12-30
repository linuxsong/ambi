package localedata

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"
)

//go:generate python3 -B ../gen/number_locale.py

// NumberFormat holds the CLDR latn decimal formatting symbols and grouping
// pattern for a locale.
type NumberFormat struct {
	Decimal               string
	Grouping              string
	PrimaryGroup          uint8
	SecondaryGroup        uint8
	MinimumGroupingDigits uint8
}

type numberLocaleProfile struct {
	tag     string
	profile uint8
}

func compareStringToBytes(a string, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

func normalizeASCIITagInto(regionalFormat string, buf *[64]byte) (normBytes []byte, normStr string) {
	tag := strings.TrimSpace(regionalFormat)
	if i := strings.IndexAny(tag, "@."); i >= 0 {
		tag = strings.TrimSpace(tag[:i])
	}
	needsTransform := false
	for i := range len(tag) {
		c := tag[i]
		if c >= utf8.RuneSelf {
			return nil, strings.ToLower(strings.ReplaceAll(tag, "_", "-"))
		}
		if c == '_' || (c >= 'A' && c <= 'Z') {
			needsTransform = true
		}
	}
	if !needsTransform {
		return nil, tag
	}
	if len(tag) > len(buf) {
		return nil, strings.ToLower(strings.ReplaceAll(tag, "_", "-"))
	}
	for i := range len(tag) {
		c := tag[i]
		if c == '_' {
			c = '-'
		} else if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	return buf[:len(tag)], ""
}

func searchNumberLocaleBytes(key []byte) (int, bool) {
	lo, hi := 0, len(numberLocales)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		cmp := compareStringToBytes(numberLocales[mid].tag, key)
		if cmp < 0 {
			lo = mid + 1
		} else if cmp > 0 {
			hi = mid
		} else {
			return mid, true
		}
	}
	return 0, false
}

// NumberSymbols returns the CLDR latn decimal symbols and grouping parameters
// for regionalFormat. Missing tags fall back through parent tags, then to "en".
func NumberSymbols(regionalFormat string) NumberFormat {
	var buf [64]byte
	tagBytes, tagStr := normalizeASCIITagInto(regionalFormat, &buf)
	if len(tagBytes) > 0 {
		for len(tagBytes) > 0 {
			if index, ok := searchNumberLocaleBytes(tagBytes); ok {
				return numberProfiles[numberLocales[index].profile]
			}
			end := bytes.LastIndexByte(tagBytes, '-')
			if end < 0 {
				break
			}
			tagBytes = tagBytes[:end]
		}
		return numberProfiles[defaultNumberProfile]
	}
	for tagStr != "" {
		index, ok := slices.BinarySearchFunc(numberLocales[:], tagStr, func(entry numberLocaleProfile, key string) int {
			return strings.Compare(entry.tag, key)
		})
		if ok {
			return numberProfiles[numberLocales[index].profile]
		}
		end := strings.LastIndexByte(tagStr, '-')
		if end < 0 {
			break
		}
		tagStr = tagStr[:end]
	}
	return numberProfiles[defaultNumberProfile]
}
