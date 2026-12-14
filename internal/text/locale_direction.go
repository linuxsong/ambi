package text

import (
	"regexp"
	"strings"
)

//go:generate python3 ../gen/locale_direction.py

// SystemLanguages supplies reduced tags, but headless locale injection can
// supply full BCP 47 tags. Keep suffixes out of the likely-subtags lookup.
var localeTag = regexp.MustCompile(
	`^([a-z]{2,3}(?:-[a-z]{3}){0,3}|[a-z]{4,8})` + // language and extlangs
		`(?:-([a-z]{4}))?(?:-([a-z]{2}|[0-9]{3}))?` + // script and region
		`(?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*` + // variants
		`(?:-[a-wy-z0-9](?:-[a-z0-9]{2,8})+)*` + // extensions
		`(?:-x(?:-[a-z0-9]{1,8})+)?$`, // private use
)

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
		parts := localeTag.FindStringSubmatch(tag)
		if parts == nil {
			continue
		}
		lang := parts[1]
		if i := strings.LastIndexByte(lang, '-'); i >= 0 {
			lang = lang[i+1:] // the more specific extended language
		}
		var d int
		if script := parts[2]; script != "" && script != "zzzz" {
			d = directionInSets(strings.ToUpper(script[:1])+script[1:], ltrScripts, rtlScripts)
		} else {
			if region := parts[3]; region != "" {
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
