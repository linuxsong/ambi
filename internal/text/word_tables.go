package text

// isExtendedPictographic reports whether r has the Unicode 18.0.0
// Extended_Pictographic property (used for UAX #29 WB3c and Emoji word units).
func isExtendedPictographic(r rune) bool {
	return uint32(r) >= 0x00A9 && uint32(r) < 0x20000 && lookupGraphemeProp(r) == gpExtPic
}

// classifyWordRune returns the Unicode 18.0.0 wordClass and
// Extended_Pictographic flag for r using generated O(1) tables.
func classifyWordRune(r rune) (wordClass, bool) {
	if uint32(r) < 0x80 {
		return asciiWordClass[r], false
	}
	return lookupWordClassNonASCII(r), isExtendedPictographic(r)
}

func isWordExtend(c wordClass) bool {
	return c == wbExtendFormat || c == wbZWJ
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
