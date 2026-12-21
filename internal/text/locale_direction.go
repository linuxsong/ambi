package text

import (
	"strings"
)

//go:generate python3 ../gen/locale_direction.py

// SystemLanguages supplies reduced tags, but headless locale injection can
// supply full BCP 47 tags. Keep suffixes out of the likely-subtags lookup.
// parseLocaleTag matches the lowercase ASCII form of:
//
//	^([a-z]{2,3}(?:-[a-z]{3}){0,3}|[a-z]{4,8})
//	(?:-([a-z]{4}))?(?:-([a-z]{2}|[0-9]{3}))?
//	(?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*
//	(?:-[a-wy-z0-9](?:-[a-z0-9]{2,8})+)*
//	(?:-x(?:-[a-z0-9]{1,8})+)?$
//
// Parsing is hand-written to keep regexp out of internal/text and core.
func parseLocaleTag(tag string) (lang, script, region string, ok bool) {
	first, pos := scanSubtag(tag, 0)
	if !isLowerAlpha(first) || len(first) < 2 || len(first) > 8 {
		return "", "", "", false
	}
	// Only 2-3 letter primary language subtags allow up to 3 extlangs.
	if len(first) <= 3 {
		for range 3 {
			sub, next, has := peekDashSubtag(tag, pos)
			if !has || len(sub) != 3 || !isLowerAlpha(sub) {
				break
			}
			pos = next
		}
	}
	lang = tag[:pos]

	if sub, next, has := peekDashSubtag(tag, pos); has && len(sub) == 4 && isLowerAlpha(sub) {
		script = sub
		pos = next
	}
	if sub, next, has := peekDashSubtag(tag, pos); has && isRegionSubtag(sub) {
		region = sub
		pos = next
	}
	for {
		sub, next, has := peekDashSubtag(tag, pos)
		if !has || !isVariantSubtag(sub) {
			break
		}
		pos = next
	}
	var valid bool
	pos, valid = consumeExtensions(tag, pos)
	if !valid {
		return "", "", "", false
	}
	pos, valid = consumePrivateUse(tag, pos)
	if !valid || pos != len(tag) {
		return "", "", "", false
	}
	return lang, script, region, true
}

func consumeExtensions(tag string, pos int) (int, bool) {
	for {
		sub, next, has := peekDashSubtag(tag, pos)
		if !has || len(sub) != 1 || !isExtensionSingleton(sub[0]) {
			return pos, true
		}
		pos = next
		count := 0
		for {
			extSub, extNext, extHas := peekDashSubtag(tag, pos)
			if !extHas || len(extSub) < 2 || len(extSub) > 8 || !isLowerAlnum(extSub) {
				break
			}
			pos = extNext
			count++
		}
		if count == 0 {
			return pos, false
		}
	}
}

func consumePrivateUse(tag string, pos int) (int, bool) {
	sub, next, has := peekDashSubtag(tag, pos)
	if !has || sub != "x" {
		return pos, true
	}
	pos = next
	count := 0
	for {
		privSub, privNext, privHas := peekDashSubtag(tag, pos)
		if !privHas || len(privSub) < 1 || len(privSub) > 8 || !isLowerAlnum(privSub) {
			break
		}
		pos = privNext
		count++
	}
	return pos, count > 0
}

func scanSubtag(s string, pos int) (sub string, next int) {
	end := pos
	for end < len(s) && s[end] != '-' {
		end++
	}
	return s[pos:end], end
}

func peekDashSubtag(s string, pos int) (sub string, next int, ok bool) {
	if pos >= len(s) || s[pos] != '-' {
		return "", pos, false
	}
	sub, next = scanSubtag(s, pos+1)
	return sub, next, true
}

func isLowerAlphaByte(c byte) bool {
	return c >= 'a' && c <= 'z'
}

func isDigitByte(c byte) bool {
	return c >= '0' && c <= '9'
}

func isLowerAlnumByte(c byte) bool {
	return isLowerAlphaByte(c) || isDigitByte(c)
}

func isExtensionSingleton(c byte) bool {
	return isLowerAlnumByte(c) && c != 'x'
}

func isLowerAlpha(s string) bool {
	for i := range len(s) {
		if !isLowerAlphaByte(s[i]) {
			return false
		}
	}
	return true
}

func isLowerAlnum(s string) bool {
	for i := range len(s) {
		if !isLowerAlnumByte(s[i]) {
			return false
		}
	}
	return true
}

func isRegionSubtag(sub string) bool {
	return (len(sub) == 2 && isLowerAlpha(sub)) || (len(sub) == 3 && digits(sub))
}

func isVariantSubtag(sub string) bool {
	if !isLowerAlnum(sub) {
		return false
	}
	return (len(sub) >= 5 && len(sub) <= 8) || (len(sub) == 4 && isDigitByte(sub[0]))
}

// PreferredRightToLeft reports the inline direction of the first language
// whose script has a known direction. The default is left to right.
func PreferredRightToLeft(languages []string) bool {
	for _, tag := range languages {
		folded := []byte(tag)
		lowerASCII(folded)
		tag = string(folded)
		if strings.Contains(tag, "-") {
			if d := directionInSets(tag, ltrLanguageAliases, rtlLanguageAliases); d != 0 {
				return d == 2
			}
		}
		lang, script, region, ok := parseLocaleTag(tag)
		if !ok {
			continue
		}
		if i := strings.LastIndexByte(lang, '-'); i >= 0 {
			lang = lang[i+1:] // the more specific extended language
		}
		var d int
		if script != "" && script != "zzzz" {
			d = directionInSets(strings.ToUpper(script[:1])+script[1:], ltrScripts, rtlScripts)
		} else {
			if region != "" {
				d = directionInSets(lang+"-"+strings.ToUpper(region), ltrLocaleRegions, rtlLocaleRegions)
			}
			if d == 0 && (len(lang) == 2 || len(lang) == 3) {
				index := 0
				for i := range len(lang) {
					index = index*26 + int(lang[i]-'a')
				}
				if len(lang) == 3 {
					index += 26 * 26
				}
				d = int(languageDirections[index/32] >> (2 * (index % 32)) & 3)
			}
		}
		if d != 0 {
			return d == 2
		}
	}
	return false
}

// The generated sets contain space-delimited ASCII tags. Matching delimiters
// on both sides keeps a region or script from matching part of another tag.
func directionInSets(tag, ltr, rtl string) int {
	token := " " + tag + " "
	switch {
	case strings.Contains(ltr, token):
		return 1
	case strings.Contains(rtl, token):
		return 2
	}
	return 0
}
