package win32

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// uiaTextRangeState holds the immutable endpoints and document revision backing
// one ITextRangeProvider instance.
type uiaTextRangeState struct {
	fieldRID int32
	startU16 int
	endU16   int
	rev      uint64
}

// uiaTextSelectPlan carries a validated selection target from PlanSelect to
// the UI thread dispatcher. For Secure fields, DocText is always empty and
// TOCTOU verification uses OrigByteLen and keyed DocHash.
type uiaTextSelectPlan struct {
	StartByte   int
	EndByte     int
	Secure      bool
	DocText     string
	OrigByteLen int
	DocHash     [32]byte
}

func uiaMatchesTextDocument(st platform.TextState, plan uiaTextSelectPlan) bool {
	if plan.Secure {
		return len(st.Text) == plan.OrigByteLen && uiaKeyedDocHash(st.Text) == plan.DocHash
	}
	return st.Text == plan.DocText
}

type uiaTextSpan struct {
	start int
	end   int
}

func uiaValidTextUnit(unit int32) bool {
	return unit >= uiaTextUnitCharacter && unit <= uiaTextUnitDocument
}

func uiaValidTextEndpoint(ep int32) bool {
	return ep == uiaTextEndpointStart || ep == uiaTextEndpointEnd
}

func (s *uiaTextStore) resolveRange(r uiaTextRangeState) (*uiaTextFieldState, uiaTextRangeState, uint32) {
	st, ok := s.Field(r.fieldRID)
	if !ok {
		return nil, uiaTextRangeState{}, hrUIAElementNotAvailable
	}
	remapped := st.remapRange(r)
	return st, remapped, hrUIASOK
}

// --- ITextProvider / ITextProvider2 (5 pure Go methods) ---

func (s *uiaTextStore) DocumentRange(fieldRID int32) (uiaTextRangeState, uint32) {
	st, ok := s.Field(fieldRID)
	if !ok {
		return uiaTextRangeState{}, hrUIAElementNotAvailable
	}
	return uiaTextRangeState{fieldRID: fieldRID, startU16: 0, endU16: st.snap.u16Len, rev: st.rev}, hrUIASOK
}

func (s *uiaTextStore) CaretRange(fieldRID int32) (uiaTextRangeState, bool, uint32) {
	st, ok := s.Field(fieldRID)
	if !ok {
		return uiaTextRangeState{}, false, hrUIAElementNotAvailable
	}
	if !st.snap.interactive || !st.snap.hasSelection {
		return uiaTextRangeState{fieldRID: fieldRID, startU16: 0, endU16: 0, rev: st.rev}, false, hrUIASOK
	}
	caret := st.snap.alignDownU16(st.snap.caretU16)
	return uiaTextRangeState{fieldRID: fieldRID, startU16: caret, endU16: caret, rev: st.rev}, true, hrUIASOK
}

func (s *uiaTextStore) SelectionRanges(fieldRID int32) ([]uiaTextRangeState, uint32) {
	st, ok := s.Field(fieldRID)
	if !ok {
		return nil, hrUIAElementNotAvailable
	}
	if !st.snap.interactive || !st.snap.hasSelection {
		return nil, hrUIASOK
	}
	lo := min(st.snap.anchorU16, st.snap.caretU16)
	hi := max(st.snap.anchorU16, st.snap.caretU16)
	return []uiaTextRangeState{st.normalizeRange(fieldRID, lo, hi, lo == hi)}, hrUIASOK
}

func uiaHasAnyLineRect(lines []uiaTextLine) bool {
	for i := range lines {
		if lines[i].hasRect {
			return true
		}
	}
	return false
}

func (s *uiaTextStore) VisibleRanges(fieldRID int32) ([]uiaTextRangeState, uint32) {
	st, ok := s.Field(fieldRID)
	if !ok {
		return nil, hrUIAElementNotAvailable
	}
	fieldVis, hasFieldVis := uiaFieldVisibleRect(st.geom)
	if !hasFieldVis {
		return nil, hrUIASOK
	}
	if !uiaHasAnyLineRect(st.snap.lines) {
		return []uiaTextRangeState{{fieldRID: fieldRID, startU16: 0, endU16: st.snap.u16Len, rev: st.rev}}, hrUIASOK
	}
	var spans []uiaTextSpan
	for i := range st.snap.lines {
		l := &st.snap.lines[i]
		_, lineVis, vis := uiaTextLineClientRect(l, fieldVis, st.geom.dx, st.geom.dy)
		if !vis {
			continue
		}
		spans = uiaAppendVisibleLineSpans(spans, l, lineVis, st.geom.dx, st.geom.dy)
	}
	if len(spans) == 0 {
		return nil, hrUIASOK
	}
	out := make([]uiaTextRangeState, len(spans))
	for i, sp := range spans {
		out[i] = st.normalizeRange(fieldRID, sp.start, sp.end, sp.start == sp.end)
	}
	return out, hrUIASOK
}

func uiaAppendVisibleSpan(spans []uiaTextSpan, start, end int) []uiaTextSpan {
	if len(spans) > 0 && spans[len(spans)-1].end == start {
		spans[len(spans)-1].end = end
		return spans
	}
	return append(spans, uiaTextSpan{start: start, end: end})
}

func uiaAppendVisibleLineSpans(spans []uiaTextSpan, l *uiaTextLine, lineVis axplan.Rect, dx, dy float32) []uiaTextSpan {
	if !l.hasClusters {
		return uiaAppendVisibleSpan(spans, l.startU16, l.endU16)
	}
	for _, c := range l.clusters {
		if _, ok := uiaTextClusterClientRect(c, lineVis, dx, dy); !ok {
			continue
		}
		spans = uiaAppendVisibleSpan(spans, c.startU16, c.endU16)
	}
	return spans
}

func (s *uiaTextStore) RangeFromClientPoint(fieldRID int32, cx, cy float64) (uiaTextRangeState, bool, uint32) {
	st, ok := s.Field(fieldRID)
	if !ok {
		return uiaTextRangeState{}, false, hrUIAElementNotAvailable
	}
	if !uiaFiniteFloat64(cx) || !uiaFiniteFloat64(cy) {
		return uiaTextRangeState{}, false, uiaEInvalidArg
	}
	fieldVis, hasFieldVis := uiaFieldVisibleRect(st.geom)
	if !st.geom.clientBounds.contains(cx, cy) || !hasFieldVis {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	if st.snap.u16Len == 0 || !uiaHasAnyLineRect(st.snap.lines) {
		return st.normalizeRange(fieldRID, 0, 0, true), true, hrUIASOK
	}
	bestLine, bestVis, found := uiaPickNearestLine(st.snap.lines, fieldVis, st.geom.dx, st.geom.dy, cy)
	if !found {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	pos := uiaOffsetInLineClient(st.snap, bestLine, bestVis, st.geom.dx, st.geom.dy, cx)
	return st.normalizeRange(fieldRID, pos, pos, true), true, hrUIASOK
}

func uiaPickNearestLine(lines []uiaTextLine, fieldVis axplan.Rect, dx, dy float32, cy float64) (*uiaTextLine, axplan.Rect, bool) {
	var best *uiaTextLine
	var bestVis axplan.Rect
	bestDist := math.Inf(1)
	for i := range lines {
		l := &lines[i]
		rect, lineVis, vis := uiaTextLineClientRect(l, fieldVis, dx, dy)
		if !vis {
			continue
		}
		if cy >= rect.y && cy < rect.y+rect.h {
			return l, lineVis, true
		}
		dist := min(math.Abs(cy-rect.y), math.Abs(cy-(rect.y+rect.h)))
		if dist < bestDist {
			bestDist = dist
			best = l
			bestVis = lineVis
		}
	}
	return best, bestVis, best != nil
}

func uiaLineHitEndPos(snap *uiaTextSnapshot, l *uiaTextLine) int {
	if !snap.secure && l.endU16 > l.startU16 && snap.endsWithNewline(l.endU16) {
		return snap.alignDownU16(l.endU16 - 1)
	}
	return l.endU16
}

func uiaOffsetInLineClient(snap *uiaTextSnapshot, l *uiaTextLine, lineVis axplan.Rect, dx, dy float32, cx float64) int {
	lineEndPos := uiaLineHitEndPos(snap, l)
	if !l.hasClusters {
		return l.startU16
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	bestPos := l.startU16
	bestDist := math.Inf(1)
	anyVisible := false
	for _, c := range l.clusters {
		if !snap.secure && lineEndPos < l.endU16 && c.startU16 >= lineEndPos {
			continue
		}
		rect, ok := uiaTextClusterClientRect(c, lineVis, dx, dy)
		if !ok {
			continue
		}
		anyVisible = true
		x0, x1 := rect.x, rect.x+rect.w
		minX = min(minX, x0)
		maxX = max(maxX, x1)
		if rect.w > 0 && cx >= x0 && cx < x1 {
			return min(c.startU16, lineEndPos)
		}
		leftPos, rightPos := c.startU16, min(c.endU16, lineEndPos)
		if l.rightToLeft {
			leftPos, rightPos = rightPos, leftPos
		}
		if d := math.Abs(cx - x0); d < bestDist {
			bestDist = d
			bestPos = leftPos
		}
		if d := math.Abs(cx - x1); d < bestDist {
			bestDist = d
			bestPos = rightPos
		}
	}
	if !anyVisible {
		return l.startU16
	}
	if cx < minX {
		if l.rightToLeft {
			return lineEndPos
		}
		return l.startU16
	}
	if cx >= maxX {
		if l.rightToLeft {
			return l.startU16
		}
		return lineEndPos
	}
	return min(max(bestPos, l.startU16), lineEndPos)
}

// --- ITextRangeProvider (18 pure Go methods) ---

func (s *uiaTextStore) Clone(r uiaTextRangeState) (uiaTextRangeState, uint32) {
	_, nr, hr := s.resolveRange(r)
	return nr, hr
}

func (s *uiaTextStore) Compare(a, b uiaTextRangeState) (bool, uint32) {
	_, na, hr := s.resolveRange(a)
	if hr != hrUIASOK {
		return false, hr
	}
	_, nb, hr := s.resolveRange(b)
	if hr != hrUIASOK {
		return false, hr
	}
	if a.fieldRID != b.fieldRID {
		return false, hrUIASOK
	}
	return na.startU16 == nb.startU16 && na.endU16 == nb.endU16, hrUIASOK
}

func (s *uiaTextStore) CompareEndpoints(a uiaTextRangeState, epA int32, b uiaTextRangeState, epB int32) (int32, uint32) {
	_, na, hr := s.resolveRange(a)
	if hr != hrUIASOK {
		return 0, hr
	}
	_, nb, hr := s.resolveRange(b)
	if hr != hrUIASOK {
		return 0, hr
	}
	if !uiaValidTextEndpoint(epA) || !uiaValidTextEndpoint(epB) {
		return 0, uiaEInvalidArg
	}
	if a.fieldRID != b.fieldRID {
		return 0, uiaEInvalidArg
	}
	pa := uiaRangeEndpoint(na, epA)
	pb := uiaRangeEndpoint(nb, epB)
	if pa < pb {
		return -1, hrUIASOK
	}
	if pa > pb {
		return 1, hrUIASOK
	}
	return 0, hrUIASOK
}

func uiaRangeEndpoint(r uiaTextRangeState, ep int32) int {
	if ep == uiaTextEndpointEnd {
		return r.endU16
	}
	return r.startU16
}

func (s *uiaTextStore) ExpandToEnclosingUnit(r uiaTextRangeState, unit int32) (uiaTextRangeState, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, hr
	}
	if !uiaValidTextUnit(unit) {
		return uiaTextRangeState{}, uiaEInvalidArg
	}
	snap := st.snap
	if snap.u16Len == 0 {
		return uiaTextRangeState{fieldRID: r.fieldRID, startU16: 0, endU16: 0, rev: st.rev}, hrUIASOK
	}
	if uiaIsWholeDocumentUnit(snap, unit) {
		return uiaTextRangeState{fieldRID: r.fieldRID, startU16: 0, endU16: snap.u16Len, rev: st.rev}, hrUIASOK
	}
	if unit == uiaTextUnitCharacter && nr.startU16 == snap.u16Len && nr.endU16 == snap.u16Len {
		return nr, hrUIASOK
	}
	if nr.startU16 == snap.u16Len && nr.endU16 == snap.u16Len && snap.hasTrailingEmptyLine {
		return nr, hrUIASOK
	}
	spans := snap.unitSpans(unit)
	if len(spans) == 0 {
		return uiaTextRangeState{fieldRID: r.fieldRID, startU16: 0, endU16: 0, rev: st.rev}, hrUIASOK
	}
	idx := uiaFindSpanIndex(spans, nr.startU16)
	if idx >= len(spans) {
		idx = len(spans) - 1
	}
	sp := spans[idx]
	return st.normalizeRange(r.fieldRID, sp.start, sp.end, sp.start == sp.end), hrUIASOK
}

func (s *uiaTextStore) FindAttribute(r uiaTextRangeState, attrID int32, val uiaPropValue, backward bool) (uiaTextRangeState, bool, uint32) {
	_ = backward
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, false, hr
	}
	if nr.startU16 == nr.endU16 {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	switch attrID {
	case uiaTextAttrIsReadOnly:
		if val.kind == uiaPropBool && val.b == st.snap.readOnly {
			return nr, true, hrUIASOK
		}
	case uiaTextAttrIsHidden:
		if val.kind == uiaPropBool && !val.b {
			return nr, true, hrUIASOK
		}
	}
	return uiaTextRangeState{}, false, hrUIASOK
}

func (s *uiaTextStore) FindText(r uiaTextRangeState, needle string, backward, ignoreCase bool) (uiaTextRangeState, bool, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, false, hr
	}
	if needle == "" {
		return uiaTextRangeState{}, false, uiaEInvalidArg
	}
	if nr.startU16 == nr.endU16 || !utf8.ValidString(needle) {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	if st.snap.secure {
		return uiaFindTextSecure(st, nr, needle, backward)
	}
	return uiaFindTextPlain(st, nr, needle, backward, ignoreCase)
}

func uiaFindTextSecure(st *uiaTextFieldState, nr uiaTextRangeState, needle string, backward bool) (uiaTextRangeState, bool, uint32) {
	count := 0
	for _, r := range needle {
		if r != uiaPasswordBulletRune {
			return uiaTextRangeState{}, false, hrUIASOK
		}
		count++
	}
	if nr.endU16-nr.startU16 < count {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	if backward {
		return uiaTextRangeState{fieldRID: nr.fieldRID, startU16: nr.endU16 - count, endU16: nr.endU16, rev: st.rev}, true, hrUIASOK
	}
	return uiaTextRangeState{fieldRID: nr.fieldRID, startU16: nr.startU16, endU16: nr.startU16 + count, rev: st.rev}, true, hrUIASOK
}

func uiaFindTextPlain(st *uiaTextFieldState, nr uiaTextRangeState, needle string, backward, ignoreCase bool) (uiaTextRangeState, bool, uint32) {
	snap := st.snap
	needleRunes := []rune(needle)
	if len(needleRunes) == 0 {
		return uiaTextRangeState{}, false, uiaEInvalidArg
	}
	startByte := snap.u16ToByte(nr.startU16)
	endByte := snap.u16ToByte(nr.endU16)
	hay := snap.text[startByte:endByte]

	found := false
	bestStart, bestEnd := 0, 0
	curU16 := nr.startU16
	for byteOff := 0; byteOff < len(hay); {
		r, sz := utf8.DecodeRuneInString(hay[byteOff:])
		nextByte := byteOff + sz
		nextU16 := curU16 + uiaRuneUTF16Len(r)
		if !snap.isClusterBoundary(curU16) {
			byteOff, curU16 = nextByte, nextU16
			continue
		}
		endU16, ok := uiaMatchRunesAt(hay[byteOff:], curU16, needleRunes, ignoreCase)
		if !ok || !snap.isClusterBoundary(endU16) {
			byteOff, curU16 = nextByte, nextU16
			continue
		}
		if !backward {
			return uiaTextRangeState{fieldRID: nr.fieldRID, startU16: curU16, endU16: endU16, rev: st.rev}, true, hrUIASOK
		}
		found = true
		bestStart, bestEnd = curU16, endU16
		byteOff, curU16 = nextByte, nextU16
	}
	if !found {
		return uiaTextRangeState{}, false, hrUIASOK
	}
	return uiaTextRangeState{fieldRID: nr.fieldRID, startU16: bestStart, endU16: bestEnd, rev: st.rev}, true, hrUIASOK
}

func uiaMatchRunesAt(hay string, startU16 int, needle []rune, ignoreCase bool) (int, bool) {
	byteOff := 0
	curU16 := startU16
	for _, nr := range needle {
		if byteOff >= len(hay) {
			return 0, false
		}
		hr, sz := utf8.DecodeRuneInString(hay[byteOff:])
		if !uiaRunesMatch(hr, nr, ignoreCase) {
			return 0, false
		}
		byteOff += sz
		curU16 += uiaRuneUTF16Len(hr)
	}
	return curU16, true
}

func uiaRunesMatch(a, b rune, ignoreCase bool) bool {
	if a == b {
		return true
	}
	if !ignoreCase || a < 0 || b < 0 {
		return false
	}
	if a < 0x80 && b < 0x80 {
		return uiaASCIILower(a) == uiaASCIILower(b)
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

func uiaASCIILower(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return r
}

func (s *uiaTextStore) GetAttributeValue(r uiaTextRangeState, attrID int32) (val uiaPropValue, supported bool, hr uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaEmptyProp(), false, hr
	}
	switch attrID {
	case uiaTextAttrIsReadOnly:
		return uiaBoolProp(st.snap.readOnly), true, hrUIASOK
	case uiaTextAttrIsHidden:
		return uiaBoolProp(false), true, hrUIASOK
	case uiaTextAttrCaretPosition:
		if nr.startU16 != nr.endU16 {
			return uiaEmptyProp(), false, hrUIASOK
		}
		return uiaI4Prop(st.snap.caretPosition(nr.startU16)), true, hrUIASOK
	default:
		return uiaEmptyProp(), false, hrUIASOK
	}
}

func (t *uiaTextSnapshot) caretPosition(pos int) int32 {
	if t.u16Len == 0 || pos == 0 {
		return uiaCaretPositionBeginningOfLine
	}
	if t.secure {
		if pos == t.u16Len {
			return uiaCaretPositionEndOfLine
		}
		return uiaCaretPositionUnknown
	}
	if pos == t.u16Len {
		if t.hasTrailingEmptyLine {
			return uiaCaretPositionBeginningOfLine
		}
		return uiaCaretPositionEndOfLine
	}
	spans := t.buildLineSpans()
	idx := uiaFindSpanIndex(spans, pos)
	if idx >= len(spans) {
		return uiaCaretPositionUnknown
	}
	sp := spans[idx]
	if pos == sp.start {
		return uiaCaretPositionBeginningOfLine
	}
	if sp.end > sp.start && t.endsWithNewline(sp.end) && pos == sp.end-1 {
		return uiaCaretPositionEndOfLine
	}
	return uiaCaretPositionUnknown
}

func (s *uiaTextStore) GetBoundingClientRects(r uiaTextRangeState) ([]uiaRectF, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return nil, hr
	}
	if nr.startU16 >= nr.endU16 || len(st.snap.lines) == 0 {
		return nil, hrUIASOK
	}
	fieldVis, hasFieldVis := uiaFieldVisibleRect(st.geom)
	if !hasFieldVis {
		return nil, hrUIASOK
	}
	var out []uiaRectF
	for i := range st.snap.lines {
		l := &st.snap.lines[i]
		if l.endU16 <= nr.startU16 || l.startU16 >= nr.endU16 {
			continue
		}
		lineRect, lineVis, vis := uiaTextLineClientRect(l, fieldVis, st.geom.dx, st.geom.dy)
		if !vis {
			continue
		}
		if merged, ok := uiaLineRangeClientRect(l, lineRect, lineVis, st.geom.dx, st.geom.dy, nr.startU16, nr.endU16); ok {
			out = append(out, merged)
		}
	}
	return out, hrUIASOK
}

func uiaLineRangeClientRect(l *uiaTextLine, lineRect uiaRectF, lineVis axplan.Rect, dx, dy float32, startU16, endU16 int) (uiaRectF, bool) {
	if !l.hasClusters {
		return lineRect, !lineRect.empty()
	}
	hasBox := false
	var minX, minY, maxX, maxY float64
	for _, c := range l.clusters {
		if c.endU16 <= startU16 || c.startU16 >= endU16 {
			continue
		}
		rect, ok := uiaTextClusterClientRect(c, lineVis, dx, dy)
		if !ok || rect.empty() {
			continue
		}
		if !hasBox {
			minX, minY = rect.x, rect.y
			maxX, maxY = rect.x+rect.w, rect.y+rect.h
			hasBox = true
			continue
		}
		minX = min(minX, rect.x)
		minY = min(minY, rect.y)
		maxX = max(maxX, rect.x+rect.w)
		maxY = max(maxY, rect.y+rect.h)
	}
	if !hasBox || maxX <= minX || maxY <= minY {
		return uiaRectF{}, false
	}
	return uiaRectF{x: minX, y: minY, w: maxX - minX, h: maxY - minY}, true
}

func (s *uiaTextStore) GetEnclosingElement(r uiaTextRangeState) (int32, uint32) {
	if _, ok := s.Field(r.fieldRID); !ok {
		return 0, hrUIAElementNotAvailable
	}
	return r.fieldRID, hrUIASOK
}

func (s *uiaTextStore) GetText(r uiaTextRangeState, maxLength int32) (string, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return "", hr
	}
	if maxLength < -1 {
		return "", uiaEInvalidArg
	}
	if maxLength == 0 || nr.startU16 >= nr.endU16 {
		return "", hrUIASOK
	}
	if st.snap.secure {
		count := nr.endU16 - nr.startU16
		if maxLength >= 0 && int(maxLength) < count {
			count = int(maxLength)
		}
		return strings.Repeat(uiaPasswordBullet, count), hrUIASOK
	}
	startByte := st.snap.u16ToByte(nr.startU16)
	endByte := st.snap.u16ToByte(nr.endU16)
	sub := st.snap.text[startByte:endByte]
	if maxLength == -1 || nr.endU16-nr.startU16 <= int(maxLength) {
		return sub, hrUIASOK
	}
	return uiaTruncateUTF16(sub, int(maxLength)), hrUIASOK
}

func uiaTruncateUTF16(s string, maxUnits int) string {
	used := 0
	byteOff := 0
	for byteOff < len(s) {
		r, sz := utf8.DecodeRuneInString(s[byteOff:])
		w := uiaRuneUTF16Len(r)
		if used+w > maxUnits {
			break
		}
		used += w
		byteOff += sz
	}
	return s[:byteOff]
}

func (s *uiaTextStore) Move(r uiaTextRangeState, unit, count int32) (uiaTextRangeState, int32, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, 0, hr
	}
	if !uiaValidTextUnit(unit) {
		return uiaTextRangeState{}, 0, uiaEInvalidArg
	}
	if count == 0 || st.snap.u16Len == 0 || uiaIsWholeDocumentUnit(st.snap, unit) {
		return nr, 0, hrUIASOK
	}
	if nr.startU16 == nr.endU16 {
		return uiaMoveDegenerate(st, nr, unit, count)
	}
	return uiaMoveNonDegenerate(st, nr, unit, count)
}

func uiaMoveDegenerate(st *uiaTextFieldState, nr uiaTextRangeState, unit, count int32) (uiaTextRangeState, int32, uint32) {
	bounds := st.snap.endpointBounds(unit)
	if len(bounds) <= 1 {
		return nr, 0, hrUIASOK
	}
	pos, moved := uiaStepEndpoint(bounds, nr.startU16, count)
	if moved == 0 {
		return nr, 0, hrUIASOK
	}
	return st.normalizeRange(nr.fieldRID, pos, pos, true), moved, hrUIASOK
}

func uiaMoveNonDegenerate(st *uiaTextFieldState, nr uiaTextRangeState, unit, count int32) (uiaTextRangeState, int32, uint32) {
	spans := st.snap.unitSpans(unit)
	lastNonEmpty := len(spans) - 1
	for lastNonEmpty >= 0 && spans[lastNonEmpty].start == spans[lastNonEmpty].end {
		lastNonEmpty--
	}
	if lastNonEmpty < 0 {
		return nr, 0, hrUIASOK
	}
	idx := uiaFindSpanIndex(spans[:lastNonEmpty+1], nr.startU16)
	idx = min(idx, lastNonEmpty)
	target := uiaClampIndex(idx, count, lastNonEmpty)
	if target == idx {
		// Roll back atomically so a non-degenerate range never collapses to [u16Len, u16Len].
		return nr, 0, hrUIASOK
	}
	sp := spans[target]
	if sp.start >= sp.end {
		return nr, 0, hrUIASOK
	}
	return st.normalizeRange(nr.fieldRID, sp.start, sp.end, false), int32(target - idx), hrUIASOK
}

func (s *uiaTextStore) MoveEndpointByUnit(r uiaTextRangeState, endpoint, unit, count int32) (uiaTextRangeState, int32, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, 0, hr
	}
	if !uiaValidTextEndpoint(endpoint) || !uiaValidTextUnit(unit) {
		return uiaTextRangeState{}, 0, uiaEInvalidArg
	}
	if count == 0 || st.snap.u16Len == 0 {
		return nr, 0, hrUIASOK
	}
	bounds := st.snap.endpointBounds(unit)
	if len(bounds) <= 1 {
		return nr, 0, hrUIASOK
	}
	pos := uiaRangeEndpoint(nr, endpoint)
	newPos, moved := uiaStepEndpoint(bounds, pos, count)
	if moved == 0 {
		return nr, 0, hrUIASOK
	}
	if endpoint == uiaTextEndpointStart {
		nr.startU16 = newPos
		if nr.startU16 > nr.endU16 {
			nr.endU16 = nr.startU16
		}
	} else {
		nr.endU16 = newPos
		if nr.endU16 < nr.startU16 {
			nr.startU16 = nr.endU16
		}
	}
	return st.normalizeRange(nr.fieldRID, nr.startU16, nr.endU16, nr.startU16 == nr.endU16), moved, hrUIASOK
}

func uiaStepEndpoint(bounds []int, pos int, count int32) (int, int32) {
	idx := sort.SearchInts(bounds, pos)
	last := len(bounds) - 1
	exact := idx <= last && bounds[idx] == pos
	if count > 0 {
		var target int64
		var moved int32
		if exact {
			target = min(int64(idx)+int64(count), int64(last))
			moved = int32(target - int64(idx))
		} else {
			target = min(int64(idx)+int64(count)-1, int64(last))
			moved = int32(target - int64(idx) + 1)
		}
		if moved <= 0 {
			return pos, 0
		}
		return bounds[target], moved
	}
	if idx == 0 {
		return pos, 0
	}
	baseIdx := idx - 1
	target := max(int64(baseIdx)+int64(count)+1, 0)
	moved := int32(target - int64(baseIdx) - 1)
	return bounds[target], moved
}

func (s *uiaTextStore) MoveEndpointByRange(dst uiaTextRangeState, dstEP int32, src uiaTextRangeState, srcEP int32) (uiaTextRangeState, uint32) {
	st, nd, hr := s.resolveRange(dst)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, hr
	}
	_, ns, hr := s.resolveRange(src)
	if hr != hrUIASOK {
		return uiaTextRangeState{}, hr
	}
	if !uiaValidTextEndpoint(dstEP) || !uiaValidTextEndpoint(srcEP) {
		return uiaTextRangeState{}, uiaEInvalidArg
	}
	if dst.fieldRID != src.fieldRID {
		return uiaTextRangeState{}, uiaEInvalidArg
	}
	targetPos := uiaRangeEndpoint(ns, srcEP)
	if dstEP == uiaTextEndpointStart {
		nd.startU16 = targetPos
		if nd.startU16 > nd.endU16 {
			nd.endU16 = nd.startU16
		}
	} else {
		nd.endU16 = targetPos
		if nd.endU16 < nd.startU16 {
			nd.startU16 = nd.endU16
		}
	}
	return st.normalizeRange(dst.fieldRID, nd.startU16, nd.endU16, nd.startU16 == nd.endU16), hrUIASOK
}

func (s *uiaTextStore) PlanSelect(r uiaTextRangeState) (uiaTextSelectPlan, uint32) {
	st, nr, hr := s.resolveRange(r)
	if hr != hrUIASOK {
		return uiaTextSelectPlan{}, hr
	}
	snap := st.snap
	if snap.disabled {
		return uiaTextSelectPlan{}, hrUIAElementNotEnabled
	}
	if snap.busy || !snap.interactive || !snap.canSelectText {
		return uiaTextSelectPlan{}, uiaEInvalidOperation
	}
	if snap.secure {
		if !snap.hasDocHash {
			return uiaTextSelectPlan{}, uiaEInvalidOperation
		}
		sb, okS := uiaClusterToOrigByte(snap.origClusterBytes, nr.startU16)
		eb, okE := uiaClusterToOrigByte(snap.origClusterBytes, nr.endU16)
		if !okS || !okE {
			return uiaTextSelectPlan{}, uiaEInvalidOperation
		}
		return uiaTextSelectPlan{
			StartByte:   sb,
			EndByte:     eb,
			Secure:      true,
			OrigByteLen: snap.origByteLen,
			DocHash:     snap.docHash,
		}, hrUIASOK
	}
	if !snap.cleanDoc {
		return uiaTextSelectPlan{}, uiaEInvalidOperation
	}
	return uiaTextSelectPlan{
		StartByte: snap.u16ToByte(nr.startU16),
		EndByte:   snap.u16ToByte(nr.endU16),
		DocText:   snap.text,
	}, hrUIASOK
}

func (s *uiaTextStore) AddToSelection(r uiaTextRangeState) uint32 {
	if _, ok := s.Field(r.fieldRID); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (s *uiaTextStore) RemoveFromSelection(r uiaTextRangeState) uint32 {
	if _, ok := s.Field(r.fieldRID); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (s *uiaTextStore) ScrollIntoView(r uiaTextRangeState, alignToTop bool) uint32 {
	_ = alignToTop
	if _, ok := s.Field(r.fieldRID); !ok {
		return hrUIAElementNotAvailable
	}
	return uiaEInvalidOperation
}

func (s *uiaTextStore) GetChildren(r uiaTextRangeState) ([]int32, uint32) {
	if _, ok := s.Field(r.fieldRID); !ok {
		return nil, hrUIAElementNotAvailable
	}
	return nil, hrUIASOK
}

// --- Unit boundary helpers ---

func uiaIsWholeDocumentUnit(snap *uiaTextSnapshot, unit int32) bool {
	if snap.secure {
		return unit != uiaTextUnitCharacter
	}
	return unit == uiaTextUnitFormat || unit == uiaTextUnitPage || unit == uiaTextUnitDocument
}

func (t *uiaTextSnapshot) unitSpans(unit int32) []uiaTextSpan {
	if t == nil || t.u16Len == 0 {
		return nil
	}
	if uiaIsWholeDocumentUnit(t, unit) {
		return []uiaTextSpan{{start: 0, end: t.u16Len}}
	}
	switch unit {
	case uiaTextUnitCharacter:
		return t.buildCharSpans()
	case uiaTextUnitWord:
		return t.buildWordSpans()
	case uiaTextUnitLine:
		return t.buildLineSpans()
	case uiaTextUnitParagraph:
		return t.buildParagraphSpans()
	default:
		return nil
	}
}

func (t *uiaTextSnapshot) endpointBounds(unit int32) []int {
	if t == nil || t.u16Len == 0 {
		return []int{0}
	}
	if uiaIsWholeDocumentUnit(t, unit) {
		return []int{0, t.u16Len}
	}
	if unit == uiaTextUnitCharacter {
		return t.charBounds()
	}
	spans := t.unitSpans(unit)
	bounds := make([]int, 0, len(spans)+1)
	for _, sp := range spans {
		if len(bounds) == 0 || bounds[len(bounds)-1] != sp.start {
			bounds = append(bounds, sp.start)
		}
	}
	if len(bounds) == 0 || bounds[len(bounds)-1] != t.u16Len {
		bounds = append(bounds, t.u16Len)
	}
	return bounds
}

func (t *uiaTextSnapshot) charBounds() []int {
	if t.secure {
		out := make([]int, t.u16Len+1)
		for i := range out {
			out[i] = i
		}
		return out
	}
	if t.hasCustomClusters {
		return t.clusterStartsU16
	}
	out := make([]int, 0, len(t.text)+1)
	u16Off := 0
	for _, r := range t.text {
		out = append(out, u16Off)
		u16Off += uiaRuneUTF16Len(r)
	}
	return append(out, t.u16Len)
}

func (t *uiaTextSnapshot) buildCharSpans() []uiaTextSpan {
	bounds := t.charBounds()
	if len(bounds) <= 1 {
		return nil
	}
	spans := make([]uiaTextSpan, len(bounds)-1)
	for i := range spans {
		spans[i] = uiaTextSpan{start: bounds[i], end: bounds[i+1]}
	}
	return spans
}

func (t *uiaTextSnapshot) buildParagraphSpans() []uiaTextSpan {
	if t.u16Len == 0 {
		return nil
	}
	var spans []uiaTextSpan
	start := 0
	u16Off := 0
	for _, r := range t.text {
		w := uiaRuneUTF16Len(r)
		u16Off += w
		if r == '\n' {
			end := t.alignUpU16(u16Off)
			if end > start {
				spans = append(spans, uiaTextSpan{start: start, end: end})
				start = end
			}
		}
	}
	if start < t.u16Len {
		spans = append(spans, uiaTextSpan{start: start, end: t.u16Len})
	} else if t.hasTrailingEmptyLine {
		spans = append(spans, uiaTextSpan{start: t.u16Len, end: t.u16Len})
	}
	return spans
}

func (t *uiaTextSnapshot) buildLineSpans() []uiaTextSpan {
	if len(t.lines) == 0 {
		return t.buildParagraphSpans()
	}
	spans := make([]uiaTextSpan, 0, len(t.lines)+1)
	for i := range t.lines {
		l := &t.lines[i]
		spans = append(spans, uiaTextSpan{start: l.startU16, end: l.endU16})
	}
	last := spans[len(spans)-1]
	if last.end > last.start && last.end == t.u16Len && t.hasTrailingEmptyLine {
		spans = append(spans, uiaTextSpan{start: t.u16Len, end: t.u16Len})
	}
	return spans
}

func (t *uiaTextSnapshot) buildWordSpans() []uiaTextSpan {
	if t.u16Len == 0 {
		return nil
	}
	paraSpans := t.buildParagraphSpans()
	starts := make([]int, 0, len(t.wordStartsU16)+len(paraSpans))
	starts = append(starts, t.wordStartsU16...)
	for _, sp := range paraSpans {
		if sp.start < t.u16Len {
			starts = append(starts, sp.start)
		}
	}
	starts = uiaNormalizeStartsU16(starts, t.u16Len)
	spans := make([]uiaTextSpan, 0, len(starts)+1)
	for i, s := range starts {
		end := t.u16Len
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		if end > s {
			spans = append(spans, uiaTextSpan{start: s, end: end})
		}
	}
	if t.hasTrailingEmptyLine {
		spans = append(spans, uiaTextSpan{start: t.u16Len, end: t.u16Len})
	}
	return spans
}

func (t *uiaTextSnapshot) endsWithNewline(endU16 int) bool {
	if endU16 <= 0 || endU16 > t.u16Len {
		return false
	}
	b := t.u16ToByte(endU16)
	if b <= 0 || b > len(t.text) {
		return false
	}
	return t.text[b-1] == '\n'
}

func uiaFindSpanIndex(spans []uiaTextSpan, offset int) int {
	for i, sp := range spans {
		if sp.start == sp.end && offset == sp.start {
			return i
		}
		if offset >= sp.start && offset < sp.end {
			return i
		}
	}
	return len(spans)
}

func uiaClampIndex(idx int, count int32, maxIdx int) int {
	target := int64(idx) + int64(count)
	if target < 0 {
		return 0
	}
	if target > int64(maxIdx) {
		return maxIdx
	}
	return int(target)
}
