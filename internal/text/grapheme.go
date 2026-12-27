//go:generate python3 ../gen/uax29_tables.py

package text

import (
	"strings"
	"unicode/utf8"
)

const (
	graphemeFlagStarted uint8 = 1 << iota
	graphemeFlagRIOdd
	graphemeFlagInCB
	graphemePictoShift = 3
	graphemePictoMask  = 3 << graphemePictoShift

	graphemePictoNone   uint8 = 0
	graphemePictoExtend uint8 = 1
	graphemePictoZWJ    uint8 = 2
)

// graphemeState holds the compact UAX #29 grapheme break parser state (2 bytes).
// Zero value represents start-of-text before consuming any rune.
type graphemeState struct {
	prev  graphemeProp
	flags uint8
}

func (st *graphemeState) picto() uint8 {
	return (st.flags & graphemePictoMask) >> graphemePictoShift
}

func (st *graphemeState) setPicto(v uint8) {
	st.flags = (st.flags &^ graphemePictoMask) | (v << graphemePictoShift)
}

func isGraphemeExtend(p graphemeProp) bool {
	return p == gpExtend || p == gpExtendNoICB || p == gpExtendLinker
}

func isGraphemeControl(p graphemeProp) bool {
	return p == gpCR || p == gpLF || p == gpControl
}

func isGraphemeICBKeep(p graphemeProp) bool {
	return p == gpExtend || p == gpExtendLinker || p == gpOtherLinker || p == gpZWJ
}

// step advances the parser state by one rune property p and reports whether a
// grapheme cluster boundary lies immediately before p. Persistent sub-states
// (GB9c, GB11, GB12/13) are always updated before checking the break rules and
// are never cleared solely because a boundary was emitted.
func (st *graphemeState) step(p graphemeProp) bool {
	// Step 1: GB9c Indic Conjunct Break (Unicode 18.0.0: Linker (Extend|Linker)* Consonant).
	trigGB9c := false
	if st.flags&graphemeFlagInCB == 0 {
		if p == gpExtendLinker || p == gpOtherLinker {
			st.flags |= graphemeFlagInCB
		}
	} else {
		switch {
		case isGraphemeICBKeep(p):
			// Stay in conjunct sequence.
		case p == gpConsonant:
			st.flags &^= graphemeFlagInCB
			trigGB9c = true
		default:
			st.flags &^= graphemeFlagInCB
		}
	}

	// Step 2: GB11 Extended_Pictographic Extend* ZWJ Extended_Pictographic.
	trigGB11 := false
	switch st.picto() {
	case graphemePictoNone:
		if p == gpExtPic {
			st.setPicto(graphemePictoExtend)
		}
	case graphemePictoExtend:
		switch {
		case isGraphemeExtend(p):
			// Continue pictographic extend run.
		case p == gpZWJ:
			st.setPicto(graphemePictoZWJ)
		case p != gpExtPic:
			st.setPicto(graphemePictoNone)
		}
	default: // graphemePictoZWJ
		if p == gpExtPic {
			st.setPicto(graphemePictoExtend)
			trigGB11 = true
		} else {
			st.setPicto(graphemePictoNone)
		}
	}

	// Step 3: GB12 / GB13 Regional Indicator parity.
	trigRI := false
	if p == gpRI {
		trigRI = st.flags&graphemeFlagRIOdd != 0
		st.flags ^= graphemeFlagRIOdd
	} else {
		st.flags &^= graphemeFlagRIOdd
	}

	// Step 4: Emit boundary decision without clearing updated sub-states.
	if st.flags&graphemeFlagStarted == 0 {
		st.flags |= graphemeFlagStarted
		st.prev = p
		return true // GB1
	}

	prev := st.prev
	st.prev = p
	switch {
	case prev == gpCR && p == gpLF:
		return false // GB3
	case isGraphemeControl(prev) || isGraphemeControl(p):
		return true // GB4, GB5
	case prev == gpL && (p == gpL || p == gpV || p == gpLV || p == gpLVT):
		return false // GB6
	case (prev == gpLV || prev == gpV) && (p == gpV || p == gpT):
		return false // GB7
	case (prev == gpLVT || prev == gpT) && p == gpT:
		return false // GB8
	case isGraphemeExtend(p) || p == gpZWJ:
		return false // GB9
	case p == gpSpacingMark:
		return false // GB9a
	case prev == gpPrepend:
		return false // GB9b
	case trigGB9c:
		return false // GB9c
	case trigGB11:
		return false // GB11
	case trigRI:
		return false // GB12, GB13
	default:
		return true // GB999
	}
}

// graphemeIter iterates UAX #29 grapheme clusters in s[pos:end] with zero heap
// allocations. Invalid UTF-8 bytes follow utf8.DecodeRuneInString semantics
// (each invalid byte decodes as (utf8.RuneError, 1) with property gpOther).
type graphemeIter struct {
	s       string
	end     int
	pos     int
	nextPos int
	st      graphemeState
	hasNext bool
}

func decodeRuneFast(s string, pos, end int) (rune, int) {
	if b := s[pos]; b < utf8.RuneSelf {
		return rune(b), 1
	}
	return utf8.DecodeRuneInString(s[pos:end])
}

// next returns the byte bounds [start, end) of the next grapheme cluster.
func (it *graphemeIter) next() (start, end int, ok bool) {
	var pos int
	if it.hasNext {
		start = it.pos
		pos = it.nextPos
		it.hasNext = false
	} else {
		if it.pos >= it.end {
			return 0, 0, false
		}
		start = it.pos
		r, sz := decodeRuneFast(it.s, start, it.end)
		it.st.step(lookupGraphemeProp(r))
		pos = start + sz
	}

	for pos < it.end {
		r, sz := decodeRuneFast(it.s, pos, it.end)
		if it.st.step(lookupGraphemeProp(r)) {
			it.pos = pos
			it.nextPos = pos + sz
			it.hasNext = true
			return start, pos, true
		}
		pos += sz
	}
	it.pos = it.end
	return start, it.end, true
}

// GraphemeBoundaries returns the byte offsets of all UAX #29 grapheme cluster
// boundaries of s, including 0 and len(s). Invalid UTF-8 bytes follow
// utf8.DecodeRuneInString semantics, decoding one byte at a time as U+FFFD.
func GraphemeBoundaries(s string) []int {
	if s == "" {
		return []int{0}
	}
	capHint := len(s) + 1
	if capHint > 65 {
		capHint = utf8.RuneCountInString(s) + 1
	}
	out := make([]int, 0, capHint)
	ForEachGrapheme(s, func(start, _ int) bool {
		out = append(out, start)
		return true
	})
	return append(out, len(s))
}

// ForEachGrapheme invokes fn with byte bounds [start, end) for each UAX #29
// grapheme cluster in s in linear time with zero heap allocations, stopping
// early when fn returns false. Invalid UTF-8 bytes follow
// utf8.DecodeRuneInString semantics.
func ForEachGrapheme(s string, fn func(start, end int) bool) {
	if s == "" {
		return
	}
	ascii := true
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		for i := 0; i < len(s); {
			next := i + 1
			if s[i] == '\r' && next < len(s) && s[next] == '\n' {
				next++
			}
			if !fn(i, next) {
				return
			}
			i = next
		}
		return
	}
	it := graphemeIter{s: s, end: len(s)}
	for {
		start, end, ok := it.next()
		if !ok || !fn(start, end) {
			return
		}
	}
}

const (
	graphemeParaMaxBytes = 512 // paragraphs within this limit skip cut-point search
	graphemeWindowRadius = 128 // bytes kept on each side of i when cutting long lines
)

// isGraphemeSafeIsolator reports whether a rune is outside every stateful
// UAX #29 rule (not Control/CR/LF, Prepend, Extend, ZWJ, SpacingMark, RI,
// Hangul, Extended_Pictographic, or Indic consonant/linker), so two adjacent
// isolators always have a cluster boundary between them and reset parser state.
func isGraphemeSafeIsolator(r rune) bool {
	return (r >= 0x20 && r <= 0x7E) || (r >= 0x4E00 && r <= 0x9FFF)
}

// graphemeWindow returns byte bounds [start:end] around byte offset i that
// lie on true global UAX #29 grapheme boundaries and isolate local context.
func graphemeWindow(s string, i int, prev bool) (int, int) {
	base := min(i, len(s))
	leftEnd := base
	if prev && leftEnd > 0 && s[leftEnd-1] == '\n' {
		leftEnd--
	}
	paraStart := 0
	if nl := strings.LastIndexByte(s[:leftEnd], '\n'); nl >= 0 {
		paraStart = nl + 1
	}
	paraEnd := len(s)
	if nl := strings.IndexByte(s[base:], '\n'); nl >= 0 {
		paraEnd = base + nl + 1
	}
	if paraEnd-paraStart <= graphemeParaMaxBytes {
		return paraStart, paraEnd
	}
	winStart := paraStart
	if pos := base - graphemeWindowRadius; pos > paraStart {
		for pos > paraStart && !utf8.RuneStart(s[pos]) {
			pos--
		}
		if pos > paraStart {
			rRight, _ := utf8.DecodeRuneInString(s[pos:paraEnd])
			for pos > paraStart {
				rLeft, sz := utf8.DecodeLastRuneInString(s[paraStart:pos])
				if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
					winStart = pos
					break
				}
				pos -= sz
				rRight = rLeft
			}
		}
	}
	winEnd := paraEnd
	if pos := base + graphemeWindowRadius; pos < paraEnd {
		for pos < paraEnd && !utf8.RuneStart(s[pos]) {
			pos++
		}
		if pos < paraEnd && pos > winStart {
			rLeft, _ := utf8.DecodeLastRuneInString(s[winStart:pos])
			for pos < paraEnd {
				rRight, sz := utf8.DecodeRuneInString(s[pos:paraEnd])
				if isGraphemeSafeIsolator(rLeft) && isGraphemeSafeIsolator(rRight) {
					winEnd = pos
					break
				}
				pos += sz
				rLeft = rRight
			}
		}
	}
	return winStart, winEnd
}

func iterWindowGrapheme(s string, start, end, target int, prev bool) int {
	if start >= end {
		return start
	}
	it := graphemeIter{s: s, pos: start, end: end}
	if !prev {
		for {
			_, b, ok := it.next()
			if !ok {
				return end
			}
			if b > target {
				return b
			}
		}
	}
	for {
		a, b, ok := it.next()
		if !ok {
			return start
		}
		if b >= target {
			return a
		}
	}
}

// NextGrapheme returns the first grapheme boundary after byte index i, or
// len(s) when there is none. Invalid UTF-8 bytes follow
// utf8.DecodeRuneInString semantics.
func NextGrapheme(s string, i int) int {
	if i >= len(s) {
		return len(s)
	}
	if i < 0 {
		return 0
	}
	if s[i] < utf8.RuneSelf {
		if s[i] < 0x20 || s[i] == 0x7F {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				return i + 2
			}
			return i + 1
		}
		if i+1 == len(s) || s[i+1] < utf8.RuneSelf {
			return i + 1
		}
	}
	start, end := graphemeWindow(s, i, false)
	return iterWindowGrapheme(s, start, end, i, false)
}

// PrevGrapheme returns the last grapheme boundary before byte index i, or 0
// when there is none. Invalid UTF-8 bytes follow utf8.DecodeRuneInString
// semantics.
func PrevGrapheme(s string, i int) int {
	if i <= 0 {
		return 0
	}
	if i > len(s) {
		return len(s)
	}
	if s[i-1] < utf8.RuneSelf {
		if s[i-1] == '\n' && i >= 2 && s[i-2] == '\r' {
			return i - 2
		}
		if i == 1 || s[i-2] < utf8.RuneSelf || s[i-1] < 0x20 || s[i-1] == 0x7F {
			return i - 1
		}
	}
	start, end := graphemeWindow(s, i, true)
	return iterWindowGrapheme(s, start, end, i, true)
}
