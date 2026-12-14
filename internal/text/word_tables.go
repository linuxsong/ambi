package text

import (
	"slices"
	"unicode"
)

type wordClass uint8

const (
	wbOther wordClass = iota
	wbCR
	wbLF
	wbNewline
	wbExtend
	wbZWJ
	wbFormat
	wbRegionalIndicator
	wbWSegSpace
	wbKatakana
	wbHebrewLetter
	wbALetter
	wbSingleQuote
	wbDoubleQuote
	wbMidNumLet
	wbMidLetter
	wbMidNum
	wbNumeric
	wbExtendNumLet
	wbCJKWord
)

type runeRange struct {
	lo, hi rune
}

func inRuneRanges(ranges []runeRange, r rune) bool {
	_, found := slices.BinarySearchFunc(ranges, r, func(rg runeRange, target rune) int {
		if rg.hi < target {
			return -1
		}
		if rg.lo > target {
			return 1
		}
		return 0
	})
	return found
}

// isExtendedPictographic reports whether r has the Unicode
// Extended_Pictographic property (used for UAX #29 WB3c and Emoji word units).
func isExtendedPictographic(r rune) bool {
	if r < 0x00A9 {
		return false
	}
	return inRuneRanges(extPicRanges, r)
}

// extPicRanges contains the sorted inclusive ranges of Unicode
// Extended_Pictographic code points.
var extPicRanges = []runeRange{
	{0x00A9, 0x00A9}, {0x00AE, 0x00AE}, {0x203C, 0x203C}, {0x2049, 0x2049},
	{0x2122, 0x2122}, {0x2139, 0x2139}, {0x2194, 0x2199}, {0x21A9, 0x21AA},
	{0x231A, 0x231B}, {0x2328, 0x2328}, {0x23CF, 0x23CF}, {0x23E9, 0x23F3},
	{0x23F8, 0x23FA}, {0x24C2, 0x24C2}, {0x25AA, 0x25AB}, {0x25B6, 0x25B6},
	{0x25C0, 0x25C0}, {0x25FB, 0x25FE}, {0x2600, 0x2604}, {0x260E, 0x260E},
	{0x2611, 0x2611}, {0x2614, 0x2615}, {0x2618, 0x2618}, {0x261D, 0x261D},
	{0x2620, 0x2620}, {0x2622, 0x2623}, {0x2626, 0x2626}, {0x262A, 0x262A},
	{0x262E, 0x262F}, {0x2638, 0x263A}, {0x2640, 0x2640}, {0x2642, 0x2642},
	{0x2648, 0x2653}, {0x265F, 0x2660}, {0x2663, 0x2663}, {0x2665, 0x2666},
	{0x2668, 0x2668}, {0x267B, 0x267B}, {0x267E, 0x267F}, {0x2692, 0x2697},
	{0x2699, 0x2699}, {0x269B, 0x269C}, {0x26A0, 0x26A1}, {0x26A7, 0x26A7},
	{0x26AA, 0x26AB}, {0x26B0, 0x26B1}, {0x26BD, 0x26BE}, {0x26C4, 0x26C5},
	{0x26C8, 0x26C8}, {0x26CE, 0x26CF}, {0x26D1, 0x26D1}, {0x26D3, 0x26D4},
	{0x26E9, 0x26EA}, {0x26F0, 0x26F5}, {0x26F7, 0x26FA}, {0x26FD, 0x26FD},
	{0x2702, 0x2702}, {0x2705, 0x2705}, {0x2708, 0x270D}, {0x270F, 0x270F},
	{0x2712, 0x2712}, {0x2714, 0x2714}, {0x2716, 0x2716}, {0x271D, 0x271D},
	{0x2721, 0x2721}, {0x2728, 0x2728}, {0x2733, 0x2734}, {0x2744, 0x2744},
	{0x2747, 0x2747}, {0x274C, 0x274C}, {0x274E, 0x274E}, {0x2753, 0x2755},
	{0x2757, 0x2757}, {0x2763, 0x2764}, {0x2795, 0x2797}, {0x27A1, 0x27A1},
	{0x27B0, 0x27B0}, {0x27BF, 0x27BF}, {0x2934, 0x2935}, {0x2B05, 0x2B07},
	{0x2B1B, 0x2B1C}, {0x2B50, 0x2B50}, {0x2B55, 0x2B55}, {0x3030, 0x3030},
	{0x303D, 0x303D}, {0x3297, 0x3297}, {0x3299, 0x3299}, {0x1F004, 0x1F004},
	{0x1F02C, 0x1F02F}, {0x1F094, 0x1F09F}, {0x1F0AF, 0x1F0B0}, {0x1F0C0, 0x1F0C0},
	{0x1F0CF, 0x1F0D0}, {0x1F0F6, 0x1F0FF}, {0x1F170, 0x1F171}, {0x1F17E, 0x1F17F},
	{0x1F18E, 0x1F18E}, {0x1F191, 0x1F19A}, {0x1F1AF, 0x1F1E5}, {0x1F201, 0x1F20F},
	{0x1F21A, 0x1F21A}, {0x1F22F, 0x1F22F}, {0x1F232, 0x1F23A}, {0x1F23C, 0x1F23F},
	{0x1F249, 0x1F25F}, {0x1F266, 0x1F321}, {0x1F324, 0x1F393}, {0x1F396, 0x1F397},
	{0x1F399, 0x1F39B}, {0x1F39E, 0x1F3F0}, {0x1F3F3, 0x1F3F5}, {0x1F3F7, 0x1F3FA},
	{0x1F400, 0x1F4FD}, {0x1F4FF, 0x1F53D}, {0x1F549, 0x1F54E}, {0x1F550, 0x1F567},
	{0x1F56F, 0x1F570}, {0x1F573, 0x1F57A}, {0x1F587, 0x1F587}, {0x1F58A, 0x1F58D},
	{0x1F590, 0x1F590}, {0x1F595, 0x1F596}, {0x1F5A4, 0x1F5A5}, {0x1F5A8, 0x1F5A8},
	{0x1F5B1, 0x1F5B2}, {0x1F5BC, 0x1F5BC}, {0x1F5C2, 0x1F5C4}, {0x1F5D1, 0x1F5D3},
	{0x1F5DC, 0x1F5DE}, {0x1F5E1, 0x1F5E1}, {0x1F5E3, 0x1F5E3}, {0x1F5E8, 0x1F5E8},
	{0x1F5EF, 0x1F5EF}, {0x1F5F3, 0x1F5F3}, {0x1F5FA, 0x1F64F}, {0x1F680, 0x1F6C5},
	{0x1F6CB, 0x1F6D2}, {0x1F6D5, 0x1F6E5}, {0x1F6E9, 0x1F6E9}, {0x1F6EB, 0x1F6F0},
	{0x1F6F3, 0x1F6FF}, {0x1F7DC, 0x1F7F0}, {0x1F80C, 0x1F80F}, {0x1F848, 0x1F84F},
	{0x1F85A, 0x1F85F}, {0x1F888, 0x1F88F}, {0x1F8AE, 0x1F8AF}, {0x1F8BC, 0x1F8BF},
	{0x1F8C2, 0x1F8CF}, {0x1F8D9, 0x1F8FF}, {0x1F90C, 0x1F93A}, {0x1F93C, 0x1F945},
	{0x1F947, 0x1F9FF}, {0x1FA58, 0x1FA5F}, {0x1FA6E, 0x1FAFF}, {0x1FC00, 0x1FFFD},
}

// nonSpaceDictionaryScripts lists scripts whose words are not separated by
// spaces and lack ALetter concatenation in standard UAX #29 (Han, Hiragana,
// and Southeast Asian SA scripts). Characters in these scripts break between
// adjacent clusters yet count as word units for navigation and selection.
var nonSpaceDictionaryScripts = []*unicode.RangeTable{
	unicode.Han,
	unicode.Hiragana,
	unicode.Thai,
	unicode.Lao,
	unicode.Myanmar,
	unicode.Khmer,
	unicode.Tai_Le,
	unicode.New_Tai_Lue,
	unicode.Tai_Tham,
	unicode.Tai_Viet,
	unicode.Kayah_Li,
}

var aLetterExtraRanges = []runeRange{
	{0x02C2, 0x02C5}, {0x02D2, 0x02D7}, {0x02DE, 0x02DF}, {0x02ED, 0x02ED},
	{0x02EF, 0x02FF}, {0x055A, 0x055C}, {0x055E, 0x055E}, {0x05F3, 0x05F3},
	{0x24B6, 0x24E9}, {0xA720, 0xA721},
}

func classifyWordRune(r rune) (wordClass, bool) {
	if r < 0x80 {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z':
			return wbALetter, false
		case r >= '0' && r <= '9':
			return wbNumeric, false
		case r == ' ':
			return wbWSegSpace, false
		case r == '\r':
			return wbCR, false
		case r == '\n':
			return wbLF, false
		case r == '\v', r == '\f':
			return wbNewline, false
		case r == '_':
			return wbExtendNumLet, false
		case r == '\'':
			return wbSingleQuote, false
		case r == '"':
			return wbDoubleQuote, false
		case r == '.':
			return wbMidNumLet, false
		case r == ':':
			return wbMidLetter, false
		case r == ',', r == ';':
			return wbMidNum, false
		default:
			return wbOther, false
		}
	}

	extPic := isExtendedPictographic(r)

	switch {
	case r == 0x200D:
		return wbZWJ, extPic
	case r == 0x0085, r == 0x2028, r == 0x2029:
		return wbNewline, extPic
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		return wbRegionalIndicator, extPic
	case r == 0x2018, r == 0x2019, r == 0x2024, r == 0xFE52, r == 0xFF07, r == 0xFF0E:
		return wbMidNumLet, extPic
	case r == 0x00B7, r == 0x0387, r == 0x055F, r == 0x05F4, r == 0x2027, r == 0xFE13, r == 0xFE55, r == 0xFF1A:
		return wbMidLetter, extPic
	case r == 0x037E, r == 0x0589, r == 0x060C, r == 0x060D, r == 0x066B, r == 0x066C,
		r == 0x07F8, r == 0x2044, r == 0xFE10, r == 0xFE14, r == 0xFE50, r == 0xFE54,
		r == 0xFF0C, r == 0xFF1B:
		return wbMidNum, extPic
	case r == 0x202F, r == 0x203F, r == 0x2040, r == 0x2054, r == 0xFE33, r == 0xFE34,
		r >= 0xFE4D && r <= 0xFE4F, r == 0xFF3F:
		return wbExtendNumLet, extPic
	case r == 0x1680, r >= 0x2000 && r <= 0x2006, r >= 0x2008 && r <= 0x200A, r == 0x205F, r == 0x3000:
		return wbWSegSpace, extPic
	case r >= 0x3031 && r <= 0x3035, r == 0x309B, r == 0x309C, r == 0x30A0, r == 0x30FC, r == 0xFF70:
		return wbKatakana, extPic
	// Thai and Lao AM are grapheme SpacingMarks despite being letters (Lo).
	case r == 0x0E33, r == 0x0EB3, r == 0x200C, r >= 0x1F3FB && r <= 0x1F3FF, r >= 0xE0020 && r <= 0xE007F:
		return wbExtend, extPic
	case r == 0x3006: // CJK ideographic closing mark (word-like single char)
		return wbCJKWord, extPic
	}

	// Marks (Mn, Mc, Me) and grapheme/variation extenders form Extend (WB4).
	// Including unicode.Mc ensures Indic spacing combining marks never split words.
	if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me, unicode.Variation_Selector, unicode.Other_Grapheme_Extend) {
		return wbExtend, extPic
	}
	// UAX #29 Table 3 defines Word_Break=Format as Cf excluding ZWJ (U+200D),
	// ZWNJ (U+200C), ZWSP (U+200B), Tag characters (U+E0020..U+E007F), and
	// Prepended_Concatenation_Mark. Within Prepended_Concatenation_Mark,
	// U+070F (Syriac Abbreviation Mark) has Word_Break=ALetter while the
	// remaining 12 code points have Word_Break=Numeric.
	if r == 0x070F {
		return wbALetter, extPic
	}
	if unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
		return wbNumeric, extPic
	}
	if unicode.Is(unicode.Cf, r) && r != 0x200B {
		return wbFormat, extPic
	}
	if unicode.Is(unicode.Nd, r) {
		return wbNumeric, extPic
	}
	if unicode.Is(unicode.Katakana, r) {
		return wbKatakana, extPic
	}
	if unicode.Is(unicode.Hebrew, r) && (unicode.IsLetter(r) || unicode.Is(unicode.Other_Alphabetic, r)) {
		return wbHebrewLetter, extPic
	}
	if unicode.IsOneOf(nonSpaceDictionaryScripts, r) {
		// Only letters/ideographic numbers in these scripts count as word units;
		// script-specific punctuation stays non-word.
		if unicode.IsLetter(r) || unicode.Is(unicode.Other_Alphabetic, r) || unicode.IsNumber(r) {
			return wbCJKWord, extPic
		}
		return wbOther, extPic
	}
	if unicode.IsLetter(r) || unicode.Is(unicode.Other_Alphabetic, r) || inRuneRanges(aLetterExtraRanges, r) {
		return wbALetter, extPic
	}
	return wbOther, extPic
}

func isWordExtend(c wordClass) bool {
	return c == wbExtend || c == wbFormat || c == wbZWJ
}

func isAHLetter(c wordClass) bool {
	return c == wbALetter || c == wbHebrewLetter
}

func isMidNumLetQ(c wordClass) bool {
	return c == wbMidNumLet || c == wbSingleQuote
}

func isWordCoreClass(c wordClass, extPic bool) bool {
	if extPic {
		return true
	}
	switch c {
	case wbALetter, wbHebrewLetter, wbNumeric, wbKatakana, wbExtendNumLet, wbCJKWord, wbRegionalIndicator:
		return true
	default:
		return false
	}
}
