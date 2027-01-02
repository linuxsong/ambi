package text

import (
	"strings"
	"unicode/utf8"
)

// WordState is an opaque UAX #29 parser state at a byte boundary within a text,
// used to continue word segmentation consistently across soft line wraps.
// The zero value represents the start of text (sot) or right after a line break.
type WordState uint32

type wordParserState struct {
	started     bool
	riOdd       bool
	segWord     bool
	prevEff     wordClass
	prevPrevEff wordClass
	prevRaw     wordClass
}

func (st wordParserState) pack() WordState {
	prevPrevEff := wbOther
	switch st.prevEff {
	case wbMidLetter, wbMidNumLet, wbSingleQuote, wbMidNum, wbDoubleQuote:
		if isAHLetter(st.prevPrevEff) || st.prevPrevEff == wbNumeric {
			prevPrevEff = st.prevPrevEff
		}
	}
	var v uint32
	v |= uint32(st.prevEff) & 0x1F
	v |= (uint32(prevPrevEff) & 0x1F) << 5
	v |= (uint32(st.prevRaw) & 0x1F) << 10
	if st.started {
		v |= 1 << 15
	}
	if st.riOdd {
		v |= 1 << 16
	}
	if st.segWord {
		v |= 1 << 17
	}
	return WordState(v)
}

func unpackWordState(s WordState) wordParserState {
	v := uint32(s)
	return wordParserState{
		prevEff:     wordClass(v & 0x1F),
		prevPrevEff: wordClass((v >> 5) & 0x1F),
		prevRaw:     wordClass((v >> 10) & 0x1F),
		started:     v&(1<<15) != 0,
		riOdd:       v&(1<<16) != 0,
		segWord:     v&(1<<17) != 0,
	}
}

const wordWindowBytes = 1024

func isWordWindowSafeCut(cPrev, cCurr wordClass) bool {
	if isWordExtend(cCurr) {
		return false
	}
	switch cPrev {
	case wbWSegSpace:
		return cCurr != wbWSegSpace
	case wbCJKWord, wbOther:
		return true
	default:
		return false
	}
}

// wordWindowStart finds a safe starting byte offset in [minPos, target] whose
// parser state is exact without scanning past minPos.
func wordWindowStart(s string, target, minPos int) (int, wordParserState) {
	pos, st, _ := wordWindowStartMeasured(s, target, minPos)
	return pos, st
}

// wordWindowStartMeasured implements wordWindowStart and also reports the
// number of bytes scanned backwards for deterministic complexity tests.
func wordWindowStartMeasured(s string, target, minPos int) (int, wordParserState, int) {
	if target <= 0 {
		return 0, wordParserState{}, 0
	}
	if target > len(s) {
		target = len(s)
	}
	if minPos < 0 {
		minPos = 0
	}
	if minPos >= target {
		return minPos, wordParserState{}, 0
	}
	winBase := max(minPos, target-wordWindowBytes)
	if nl := strings.LastIndexByte(s[winBase:target], '\n'); nl >= 0 {
		return winBase + nl + 1, wordParserState{}, 0
	}
	if winBase <= minPos {
		return minPos, wordParserState{}, 0
	}
	pos := winBase
	for pos > minPos && !utf8.RuneStart(s[pos]) {
		pos--
	}
	scanned := winBase - pos
	if pos <= minPos {
		return minPos, wordParserState{}, scanned
	}
	currValid := false
	var cCurr wordClass
	if rCurr, szCurr := utf8.DecodeRuneInString(s[pos:]); szCurr > 0 && !(rCurr == utf8.RuneError && szCurr == 1) {
		currValid = true
		cCurr, _ = classifyWordRune(rCurr)
	}
	for pos > minPos {
		rPrev, szPrev := utf8.DecodeLastRuneInString(s[minPos:pos])
		if szPrev == 0 {
			break
		}
		scanned += szPrev
		if rPrev == '\n' {
			return pos, wordParserState{}, scanned
		}
		prevValid := !(rPrev == utf8.RuneError && szPrev == 1)
		var cPrev wordClass
		var extPrev bool
		if prevValid {
			cPrev, extPrev = classifyWordRune(rPrev)
			if currValid && isWordWindowSafeCut(cPrev, cCurr) && wordWindowGraphemeCut(s, pos, szPrev) {
				return pos, wordParserState{
					started: true,
					segWord: cPrev == wbCJKWord || extPrev,
					prevEff: cPrev,
					prevRaw: cPrev,
				}, scanned
			}
		}
		pos -= szPrev
		currValid, cCurr = prevValid, cPrev
	}
	return minPos, wordParserState{}, scanned
}

// Safe word cuts already exclude RI, ZWJ and combining marks on the left.
// Reject stateful left properties defensively, then check the adjacent pair
// for any remaining grapheme joins such as GB9a SpacingMark.
func isStatefulGraphemeLeft(p graphemeProp) bool {
	switch p {
	case gpExtend, gpExtendNoICB, gpExtendLinker, gpOtherLinker, gpZWJ, gpPrepend, gpRI:
		return true
	default:
		return false
	}
}

func wordWindowGraphemeCut(s string, pos, size int) bool {
	if simpleWordCut(s, pos) {
		return true
	}
	rLeft, _ := utf8.DecodeRuneInString(s[pos-size : pos])
	leftProp := lookupGraphemeProp(rLeft)
	if isStatefulGraphemeLeft(leftProp) {
		return false
	}
	rRight, _ := utf8.DecodeRuneInString(s[pos:])
	var st graphemeState
	st.step(leftProp)
	return st.step(lookupGraphemeProp(rRight))
}

// Avoid segmentation for common ASCII (excluding CRLF) and Han pairs where a
// word break is always a grapheme break and leaves no persistent parser state.
func simpleWordCut(s string, pos int) bool {
	if s[pos-1] < utf8.RuneSelf && s[pos] < utf8.RuneSelf && !(s[pos-1] == '\r' && s[pos] == '\n') {
		return true
	}
	left, _ := utf8.DecodeLastRuneInString(s[:pos])
	right, _ := utf8.DecodeRuneInString(s[pos:])
	return isGraphemeSafeIsolator(left) && isGraphemeSafeIsolator(right)
}

// nextEffClass peeks past any WB4 Extend|Format|ZWJ characters starting at pos
// and returns the next effective wordClass (or wbOther at end of string).
func nextEffClass(s string, pos int) wordClass {
	for pos < len(s) {
		r, sz := utf8.DecodeRuneInString(s[pos:])
		c, _ := classifyWordRune(r)
		if !isWordExtend(c) {
			return c
		}
		pos += sz
	}
	return wbOther
}

func (st *wordParserState) step(s string, pos, nextPos int, curr wordClass, extPic bool) (isBreak bool) {
	core := isWordCoreClass(curr, extPic)
	if !st.started {
		st.started = true
		st.segWord = core
		st.prevEff = curr
		st.prevPrevEff = wbOther
		st.prevRaw = curr
		st.riOdd = curr == wbRegionalIndicator
		return true
	}

	prevRawNewline := st.prevRaw == wbCR || st.prevRaw == wbLF || st.prevRaw == wbNewline
	switch {
	case st.prevRaw == wbCR && curr == wbLF:
		isBreak = false // WB3
	case prevRawNewline:
		isBreak = true // WB3a
	case curr == wbCR || curr == wbLF || curr == wbNewline:
		isBreak = true // WB3b
	case st.prevRaw == wbZWJ && extPic:
		isBreak = false // WB3c
	case st.prevRaw == wbWSegSpace && curr == wbWSegSpace:
		isBreak = false // WB3d
	case isWordExtend(curr):
		isBreak = false // WB4
	case (isAHLetter(st.prevEff) || st.prevEff == wbNumeric) && (isAHLetter(curr) || curr == wbNumeric):
		isBreak = false // WB5, WB8, WB9, WB10
	case isAHLetter(st.prevEff) && (curr == wbMidLetter || isMidNumLetQ(curr)) && isAHLetter(nextEffClass(s, nextPos)):
		isBreak = false // WB6
	case isAHLetter(st.prevPrevEff) && (st.prevEff == wbMidLetter || isMidNumLetQ(st.prevEff)) && isAHLetter(curr):
		isBreak = false // WB7
	case st.prevEff == wbHebrewLetter && curr == wbSingleQuote:
		isBreak = false // WB7a
	case st.prevEff == wbHebrewLetter && curr == wbDoubleQuote && nextEffClass(s, nextPos) == wbHebrewLetter:
		isBreak = false // WB7b
	case st.prevPrevEff == wbHebrewLetter && st.prevEff == wbDoubleQuote && curr == wbHebrewLetter:
		isBreak = false // WB7c
	case st.prevPrevEff == wbNumeric && (st.prevEff == wbMidNum || isMidNumLetQ(st.prevEff)) && curr == wbNumeric:
		isBreak = false // WB11
	case st.prevEff == wbNumeric && (curr == wbMidNum || isMidNumLetQ(curr)) && nextEffClass(s, nextPos) == wbNumeric:
		isBreak = false // WB12
	case st.prevEff == wbKatakana && curr == wbKatakana:
		isBreak = false // WB13
	case (isAHLetter(st.prevEff) || st.prevEff == wbNumeric || st.prevEff == wbKatakana || st.prevEff == wbExtendNumLet) && curr == wbExtendNumLet:
		isBreak = false // WB13a
	case st.prevEff == wbExtendNumLet && (isAHLetter(curr) || curr == wbNumeric || curr == wbKatakana):
		isBreak = false // WB13b
	case curr == wbRegionalIndicator && st.riOdd:
		isBreak = false // WB15, WB16
	default:
		isBreak = true // WB999
	}

	if isBreak {
		st.segWord = core
	} else if core {
		st.segWord = true
	}
	if isWordExtend(curr) && !prevRawNewline {
		st.prevRaw = curr
	} else {
		st.prevPrevEff = st.prevEff
		st.prevEff = curr
		st.prevRaw = curr
		if curr == wbRegionalIndicator {
			st.riOdd = !st.riOdd
		} else {
			st.riOdd = false
		}
	}
	return isBreak
}

// WordPrefixState returns the UAX #29 parser state entering byte offset start
// of s, allowing line-by-line lexical caches to continue seamlessly across
// soft wraps inside words.
func WordPrefixState(s string, start int) WordState {
	if start > len(s) {
		start = len(s)
	}
	if start <= 0 {
		return 0
	}
	if s[start-1] == '\n' {
		return 0
	}
	if s[start-1] == '\r' && (start == len(s) || s[start] != '\n') {
		return 0
	}
	pos, st := wordWindowStart(s, start, 0)
	for pos < start {
		r, sz := utf8.DecodeRuneInString(s[pos:])
		c, extPic := classifyWordRune(r)
		st.step(s, pos, pos+sz, c, extPic)
		pos += sz
	}
	return st.pack()
}

// WordCursor advances monotonically across byte offsets in a string to compute
// UAX #29 prefix states in a single O(N) pass across wrapped lines.
type WordCursor struct {
	s   string
	pos int
	st  wordParserState
}

// NewWordCursor returns a WordCursor positioned at byte offset 0 of s.
func NewWordCursor(s string) WordCursor {
	return WordCursor{s: s}
}

// StateAt returns the UAX #29 parser state entering byte offset start of the
// cursor's string, matching WordPrefixState(s, start). Monotonically
// non-decreasing start offsets run in O(len(s)) total time.
func (c *WordCursor) StateAt(start int) WordState {
	st, _, _ := c.stateAtMeasured(start)
	return st
}

// stateAtMeasured implements StateAt and reports the backscan and forward-step
// bytes processed so tests can assert O(len(s)) total work deterministically.
func (c *WordCursor) stateAtMeasured(start int) (state WordState, backscanBytes, forwardBytes int) {
	if start > len(c.s) {
		start = len(c.s)
	}
	if start <= 0 {
		c.pos = 0
		c.st = wordParserState{}
		return 0, 0, 0
	}
	if c.s[start-1] == '\n' || (c.s[start-1] == '\r' && (start == len(c.s) || c.s[start] != '\n')) {
		c.pos = start
		c.st = wordParserState{}
		return 0, 0, 0
	}
	if start < c.pos {
		return WordPrefixState(c.s, start), 0, 0
	}
	if start-c.pos > wordWindowBytes {
		pos, st, scanned := wordWindowStartMeasured(c.s, start, c.pos)
		backscanBytes = scanned
		if pos > c.pos {
			c.pos = pos
			c.st = st
		}
	}
	for c.pos < start {
		r, sz := utf8.DecodeRuneInString(c.s[c.pos:])
		forwardBytes += sz
		if r == '\n' || (r == '\r' && (c.pos+sz == len(c.s) || c.s[c.pos+sz] != '\n')) {
			c.st = wordParserState{}
			c.pos += sz
			continue
		}
		cls, extPic := classifyWordRune(r)
		c.st.step(c.s, c.pos, c.pos+sz, cls, extPic)
		c.pos += sz
	}
	return c.st.pack(), backscanBytes, forwardBytes
}

// AppendWordStarts appends the cluster indices (0..len(bounds)-2) in line
// where a word-like UAX #29 segment begins, given the parser state entering
// line and the line's grapheme boundary offsets bounds (including 0 and len(line)).
func AppendWordStarts(line string, entry WordState, bounds []int, out []int) []int {
	if len(bounds) <= 1 || line == "" {
		return out
	}
	st := unpackWordState(entry)
	for i := range len(bounds) - 1 {
		a, b := bounds[i], bounds[i+1]
		startedHere := false
		wasWord := st.segWord
		for pos := a; pos < b; {
			r, sz := utf8.DecodeRuneInString(line[pos:b])
			c, extPic := classifyWordRune(r)
			isBreak := st.step(line, pos, pos+sz, c, extPic)
			if pos == a && isBreak {
				wasWord = false
			}
			if st.segWord && !wasWord {
				startedHere = true
			}
			pos += sz
		}
		if startedHere {
			out = append(out, i)
		}
	}
	return out
}

// scanSegmentsForward emits the raw word-break segments in source order.
func scanSegmentsForward(s string, start int, st wordParserState, stopAfter func(segStart, segEnd int, isWord bool) bool) {
	segStart := start
	segWord := false
	hasSeg := false
	for pos := start; pos < len(s); {
		r, sz := utf8.DecodeRuneInString(s[pos:])
		c, extPic := classifyWordRune(r)
		isBreak := st.step(s, pos, pos+sz, c, extPic)
		core := isWordCoreClass(c, extPic)
		if isBreak {
			if hasSeg {
				if stopAfter(segStart, pos, segWord) {
					return
				}
			}
			segStart = pos
			segWord = core
			hasSeg = true
		} else if core {
			segWord = true
		}
		pos += sz
	}
	if hasSeg {
		stopAfter(segStart, len(s), segWord)
	}
}

// scanWordUnits joins adjacent word-break segments inside a grapheme,
// including Indic conjuncts, without heap allocations. The grapheme state
// advances monotonically from start and resets only as a pair (gPos, gState)
// across simpleWordCut boundaries; normal emitted boundaries preserve gState
// so cross-boundary GB9c/GB11/RI state survives.
func scanWordUnits(s string, start int, st wordParserState, stopAfter func(int, int, bool) bool) {
	gPos := start
	var gState graphemeState
	word := false
	scanSegmentsForward(s, start, st, func(_, end int, core bool) bool {
		word = word || core
		if end < len(s) {
			if simpleWordCut(s, end) {
				gPos = end
				gState = graphemeState{}
			} else {
				for gPos < end {
					r, sz := decodeRuneFast(s, gPos, end)
					gState.step(lookupGraphemeProp(r))
					gPos += sz
				}
				probe := gState
				rNext, _ := decodeRuneFast(s, end, len(s))
				if !probe.step(lookupGraphemeProp(rNext)) {
					return false
				}
			}
		}
		stop := stopAfter(start, end, word)
		start, word = end, false
		return stop
	})
}

// WordAt returns the UAX #29 segment [start, end) containing byte offset i of s,
// and reports whether that segment is a word unit (rather than whitespace or
// punctuation). For i >= len(s) or empty s it returns (len(s), len(s), false).
func WordAt(s string, i int) (start, end int, isWord bool) {
	start, end, isWord, _, _ = wordAtMeasured(s, i)
	return start, end, isWord
}

// wordAtMeasured implements WordAt and reports the backscan and forward-scan
// bytes processed so tests can assert O(1) window work deterministically.
func wordAtMeasured(s string, i int) (start, end int, isWord bool, backscanBytes, forwardBytes int) {
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		return len(s), len(s), false, 0, 0
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	winStart, st, backscan := wordWindowStartMeasured(s, i, 0)
	// Fast check: we cannot blindly stop at the first segment ending >= i if a
	// cross-window WB6/WB12 lookahead already depends on s after winStart; st.step
	// uses full s so lookahead is always exact.
	var found bool
	scannedEnd := winStart
	scanWordUnits(s, winStart, st, func(a, b int, w bool) bool {
		scannedEnd = b
		if b > i {
			start, end, isWord = a, b, w
			found = true
			return true
		}
		return false
	})
	forward := scannedEnd - winStart
	if !found {
		return len(s), len(s), false, backscan, forward
	}
	return start, end, isWord, backscan, forward
}

// WordAround returns the word [start, end) around byte offset i of s for
// double-click word selection: if i is inside a word unit it returns that word;
// otherwise if i immediately follows a word unit (for example at the end of a
// word before a space or at end of text), it returns that preceding word.
// When neither side is a word unit it returns (i, i, false).
func WordAround(s string, i int) (start, end int, isWord bool) {
	if i < 0 {
		i = 0
	}
	if i > len(s) {
		i = len(s)
	}
	if i < len(s) {
		a, b, w := WordAt(s, i)
		if w {
			return a, b, true
		}
	}
	if i > 0 {
		prev := i - 1
		for prev > 0 && !utf8.RuneStart(s[prev]) {
			prev--
		}
		a, b, w := WordAt(s, prev)
		if w && b == i {
			return a, b, true
		}
	}
	return i, i, false
}

// NextWordEnd returns the end of the word after byte offset i of s, skipping
// any non-word segments (whitespace and punctuation) in between.
func NextWordEnd(s string, i int) int {
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	winStart, st := wordWindowStart(s, i, 0)
	ans := len(s)
	scanWordUnits(s, winStart, st, func(_, b int, w bool) bool {
		if b > i && w {
			ans = b
			return true
		}
		return false
	})
	return ans
}

// PrevWordStart returns the start of the word before byte offset i of s,
// skipping any non-word segments (whitespace and punctuation) in between.
func PrevWordStart(s string, i int) int {
	pos, _, _ := prevWordStartMeasured(s, i)
	return pos
}

// prevWordStartMeasured implements PrevWordStart and reports total backscan and
// forward-scan bytes processed so tests can assert O(len(s)) work deterministically.
func prevWordStartMeasured(s string, i int) (pos, backscanBytes, forwardBytes int) {
	if i <= 0 {
		return 0, 0, 0
	}
	if i > len(s) {
		i = len(s)
	}
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	target := i
	stopAt := i
	// Search backwards by window chunks, stopping each chunk scan at stopAt
	// (the exact boundary already scanned in the previous round) so every
	// byte is scanned at most a constant number of times.
	for {
		winStart, st, backscan := wordWindowStartMeasured(s, target, 0)
		backscanBytes += backscan
		lastWordStart := -1
		scannedEnd := winStart
		scanWordUnits(s, winStart, st, func(a, b int, w bool) bool {
			scannedEnd = b
			if a >= i {
				return true
			}
			if w {
				lastWordStart = a
			}
			return b >= stopAt
		})
		forwardBytes += scannedEnd - winStart
		if lastWordStart >= 0 {
			return lastWordStart, backscanBytes, forwardBytes
		}
		if winStart == 0 {
			return 0, backscanBytes, forwardBytes
		}
		stopAt = winStart
		// All characters in [winStart, target) were non-word; step back past
		// any trailing newlines/spaces before winStart.
		if winStart >= target {
			target--
		} else {
			target = winStart
		}
		for target > 0 && (s[target-1] == '\n' || s[target-1] == '\r' || s[target-1] == ' ') {
			target--
		}
		if target == 0 {
			return 0, backscanBytes, forwardBytes
		}
	}
}
