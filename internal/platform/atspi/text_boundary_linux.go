//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type textSpan struct {
	start int
	end   int
}

func (t *pubText) charAtOffset(offset int) int32 {
	if t == nil || offset < 0 || offset >= t.runeCount {
		return 0
	}
	if t.secure {
		return passwordBulletRune
	}
	r, _ := utf8.DecodeRuneInString(t.text[t.runeToByte(offset):])
	return r
}

func (t *pubText) runeAt(offset int) rune {
	r, _ := utf8.DecodeRuneInString(t.text[t.runeToByte(offset):])
	return r
}

func resolveWordStarts(pt *pubText, vlines []platform.TextLine, linesOK bool) []int {
	if pt == nil || pt.secure || pt.runeCount == 0 {
		return nil
	}
	if linesOK && len(vlines) > 0 {
		if ws, ok := extractWordStartsFromLines(pt, vlines); ok {
			return ws
		}
	}
	return fallbackWordStarts(pt.text)
}

func extractWordStartsFromLines(pt *pubText, vlines []platform.TextLine) ([]int, bool) {
	var out []int
	anyProvided := false
	for i := range vlines {
		l := &vlines[i]
		if len(l.WordStarts) == 0 {
			continue
		}
		anyProvided = true
		prev := -1
		clusterIdx, byteOff := 0, l.Start
		for _, wi := range l.WordStarts {
			if wi < 0 || wi >= len(l.Clusters) || wi <= prev {
				return nil, false
			}
			prev = wi
			for clusterIdx < wi {
				byteOff += l.Clusters[clusterIdx]
				clusterIdx++
			}
			out = append(out, pt.byteToRune(byteOff))
		}
	}
	if !anyProvided {
		return nil, false
	}
	return normalizeWordStarts(out, pt.runeCount), true
}

func normalizeWordStarts(starts []int, runeCount int) []int {
	slices.Sort(starts)
	out := make([]int, 0, len(starts)+1)
	if len(starts) == 0 || starts[0] != 0 {
		out = append(out, 0)
	}
	for _, s := range starts {
		if s < 0 || s >= runeCount {
			continue
		}
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func fallbackWordStarts(text string) []int {
	if text == "" {
		return nil
	}
	var out []int
	runeIdx := 0
	prevKind := 0 // 0=start/space, 1=word, 2=punct
	for _, r := range text {
		kind := 2
		if unicode.IsMark(r) && prevKind != 0 {
			kind = prevKind
		} else if unicode.IsSpace(r) {
			kind = 0
		} else if isWordRune(r) {
			kind = 1
		}
		if kind != 0 && kind != prevKind {
			out = append(out, runeIdx)
		}
		prevKind = kind
		runeIdx++
	}
	if len(out) == 0 || out[0] != 0 {
		return append([]int{0}, out...)
	}
	return out
}

func buildCharSpans(runeCount int) []textSpan {
	if runeCount <= 0 {
		return nil
	}
	spans := make([]textSpan, runeCount)
	for i := range runeCount {
		spans[i] = textSpan{start: i, end: i + 1}
	}
	return spans
}

func (t *pubText) buildWordStartSpans() []textSpan {
	if t.runeCount == 0 {
		return nil
	}
	starts := t.wordStarts
	if len(starts) == 0 {
		return []textSpan{{start: 0, end: t.runeCount}}
	}
	spans := make([]textSpan, 0, len(starts))
	for i, s := range starts {
		end := t.runeCount
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		if end > s {
			spans = append(spans, textSpan{start: s, end: end})
		}
	}
	return spans
}

func (t *pubText) buildWordEndSpans() []textSpan {
	if t.runeCount == 0 {
		return nil
	}
	starts := t.wordStarts
	if len(starts) == 0 {
		return []textSpan{{start: 0, end: t.runeCount}}
	}
	return t.trimTrailingSpaceSpans(starts)
}

func (t *pubText) trimTrailingSpaceSpans(starts []int) []textSpan {
	var spans []textSpan
	prevEnd := 0
	for i, s := range starts {
		limit := t.runeCount
		if i+1 < len(starts) {
			limit = starts[i+1]
		}
		end := limit
		for end > s && unicode.IsSpace(t.runeAt(end-1)) {
			end--
		}
		if end > prevEnd {
			spans = append(spans, textSpan{start: prevEnd, end: end})
			prevEnd = end
		}
	}
	if prevEnd < t.runeCount {
		spans = append(spans, textSpan{start: prevEnd, end: t.runeCount})
	}
	return spans
}

func isSentenceEndRune(r rune) bool {
	switch r {
	case '.', '!', '?', '。', '！', '？', '…':
		return true
	default:
		return false
	}
}

func isSentenceClosingRune(r rune) bool {
	switch r {
	case '"', '\'', ')', ']', '}', '”', '’', '」', '』', '）', '】':
		return true
	default:
		return false
	}
}

func isCJKSentenceEndRune(r rune) bool {
	return r == '。' || r == '！' || r == '？' || r == '…'
}

func (t *pubText) advanceSentenceEnd(i int, allowNoSpace bool) (next int, split bool) {
	j := i + 1
	for j < t.runeCount && isSentenceEndRune(t.runeAt(j)) {
		if isCJKSentenceEndRune(t.runeAt(j)) {
			allowNoSpace = true
		}
		j++
	}
	for j < t.runeCount && isSentenceClosingRune(t.runeAt(j)) {
		j++
	}
	if j >= t.runeCount {
		return j, false
	}
	if !unicode.IsSpace(t.runeAt(j)) {
		return j, allowNoSpace
	}
	for j < t.runeCount && unicode.IsSpace(t.runeAt(j)) && t.runeAt(j) != '\n' {
		j++
	}
	if j < t.runeCount && t.runeAt(j) == '\n' {
		j++
	}
	return j, j < t.runeCount
}

func (t *pubText) sentenceStartOffsets() []int {
	if t.runeCount == 0 {
		return nil
	}
	starts := []int{0}
	i := 0
	for i < t.runeCount {
		r := t.runeAt(i)
		if r == '\n' {
			i++
			if i < t.runeCount {
				starts = append(starts, i)
			}
			continue
		}
		if !isSentenceEndRune(r) {
			i++
			continue
		}
		j, split := t.advanceSentenceEnd(i, isCJKSentenceEndRune(r))
		if split {
			starts = append(starts, j)
		}
		i = j
	}
	return starts
}

func (t *pubText) buildSentenceStartSpans() []textSpan {
	starts := t.sentenceStartOffsets()
	if len(starts) == 0 {
		return nil
	}
	spans := make([]textSpan, len(starts))
	for i, s := range starts {
		end := t.runeCount
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		spans[i] = textSpan{start: s, end: end}
	}
	return spans
}

func (t *pubText) buildSentenceEndSpans() []textSpan {
	starts := t.sentenceStartOffsets()
	if len(starts) == 0 {
		return nil
	}
	return t.trimTrailingSpaceSpans(starts)
}

func (t *pubText) buildParagraphSpans() []textSpan {
	if t.runeCount == 0 {
		return nil
	}
	var spans []textSpan
	start := 0
	for i := range t.runeCount {
		if t.runeAt(i) == '\n' {
			spans = append(spans, textSpan{start: start, end: i + 1})
			start = i + 1
		}
	}
	if start < t.runeCount {
		spans = append(spans, textSpan{start: start, end: t.runeCount})
	} else {
		spans = append(spans, textSpan{start: t.runeCount, end: t.runeCount})
	}
	return spans
}

func (t *pubText) buildLineSpans() []textSpan {
	if len(t.lines) == 0 {
		return t.buildParagraphSpans()
	}
	spans := make([]textSpan, len(t.lines), len(t.lines)+1)
	for i, l := range t.lines {
		spans[i] = textSpan{start: int(l.startRune), end: int(l.endRune)}
	}
	last := spans[len(spans)-1]
	if last.end > last.start && last.end == t.runeCount && t.runeAt(last.end-1) == '\n' {
		spans = append(spans, textSpan{start: t.runeCount, end: t.runeCount})
	}
	return spans
}

func (t *pubText) buildLineEndSpans() []textSpan {
	raw := t.buildLineSpans()
	if len(raw) == 0 {
		return nil
	}
	var spans []textSpan
	prevEnd := 0
	for _, s := range raw {
		end := s.end
		if end > s.start && t.runeAt(end-1) == '\n' {
			end--
		}
		if end > prevEnd {
			spans = append(spans, textSpan{start: prevEnd, end: end})
			prevEnd = end
		}
	}
	if prevEnd < t.runeCount {
		spans = append(spans, textSpan{start: prevEnd, end: t.runeCount})
	}
	return spans
}

func (t *pubText) spansForGranularity(gran TextGranularity) []textSpan {
	if t == nil || t.runeCount == 0 {
		return nil
	}
	if t.secure {
		if gran == TextGranularityChar {
			return buildCharSpans(t.runeCount)
		}
		return []textSpan{{start: 0, end: t.runeCount}}
	}
	switch gran {
	case TextGranularityChar:
		return buildCharSpans(t.runeCount)
	case TextGranularityWord:
		return t.buildWordStartSpans()
	case TextGranularitySentence:
		return t.buildSentenceStartSpans()
	case TextGranularityLine:
		return t.buildLineSpans()
	case TextGranularityParagraph:
		return t.buildParagraphSpans()
	default:
		return nil
	}
}

func (t *pubText) spansForBoundary(boundary TextBoundary) []textSpan {
	if t == nil || t.runeCount == 0 {
		return nil
	}
	if t.secure {
		if boundary == TextBoundaryChar {
			return buildCharSpans(t.runeCount)
		}
		return []textSpan{{start: 0, end: t.runeCount}}
	}
	switch boundary {
	case TextBoundaryChar:
		return buildCharSpans(t.runeCount)
	case TextBoundaryWordStart:
		return t.buildWordStartSpans()
	case TextBoundaryWordEnd:
		return t.buildWordEndSpans()
	case TextBoundarySentenceStart:
		return t.buildSentenceStartSpans()
	case TextBoundarySentenceEnd:
		return t.buildSentenceEndSpans()
	case TextBoundaryLineStart:
		return t.buildLineSpans()
	case TextBoundaryLineEnd:
		return t.buildLineEndSpans()
	default:
		return nil
	}
}

func findSpanIndex(spans []textSpan, offset int) int {
	for i, s := range spans {
		if s.start == s.end && offset == s.start {
			return i
		}
		if offset >= s.start && offset < s.end {
			return i
		}
	}
	return len(spans)
}

func (t *pubText) hasQueryOffset(offset int) bool {
	return t != nil && t.runeCount > 0 && offset >= 0 && offset <= t.runeCount
}

func (t *pubText) stringAtOffset(offset int, gran TextGranularity) (string, int32, int32) {
	if !t.hasQueryOffset(offset) {
		return "", 0, 0
	}
	if gran == TextGranularityChar && offset == t.runeCount {
		return "", int32(t.runeCount), int32(t.runeCount)
	}
	spans := t.spansForGranularity(gran)
	if len(spans) == 0 {
		return "", 0, 0
	}
	idx := findSpanIndex(spans, offset)
	if idx >= len(spans) {
		idx = len(spans) - 1
	}
	s := spans[idx]
	return t.textSlice(s.start, s.end), int32(s.start), int32(s.end)
}

func (t *pubText) textAtBoundary(offset int, boundary TextBoundary, rel int) (string, int32, int32) {
	if !t.hasQueryOffset(offset) {
		return "", 0, 0
	}
	if boundary == TextBoundaryChar && rel == 0 && offset == t.runeCount {
		return "", int32(t.runeCount), int32(t.runeCount)
	}
	spans := t.spansForBoundary(boundary)
	if len(spans) == 0 {
		return "", 0, 0
	}
	idx := findSpanIndex(spans, offset)
	switch {
	case rel < 0:
		if idx <= 0 {
			return "", 0, 0
		}
		target := idx - 1
		if boundary != TextBoundaryChar && offset == t.runeCount && idx == len(spans) {
			target = idx - 2
		}
		if target < 0 {
			return "", 0, 0
		}
		s := spans[target]
		return t.textSlice(s.start, s.end), int32(s.start), int32(s.end)
	case rel == 0:
		if idx >= len(spans) {
			idx = len(spans) - 1
		}
		s := spans[idx]
		return t.textSlice(s.start, s.end), int32(s.start), int32(s.end)
	default:
		if idx+1 >= len(spans) {
			return "", int32(t.runeCount), int32(t.runeCount)
		}
		s := spans[idx+1]
		return t.textSlice(s.start, s.end), int32(s.start), int32(s.end)
	}
}

func (t *pubText) shiftRectForCoord(r rectI32, coord CoordType) rectI32 {
	if r.h <= 0 || r.w < 0 {
		return rectI32{}
	}
	switch coord {
	case CoordScreen:
		return rectI32{
			x: clampInt32(int64(r.x) + t.screenOriginX),
			y: clampInt32(int64(r.y) + t.screenOriginY),
			w: r.w,
			h: r.h,
		}
	case CoordParent:
		return rectI32{
			x: clampInt32(int64(r.x) - t.parentOriginX),
			y: clampInt32(int64(r.y) - t.parentOriginY),
			w: r.w,
			h: r.h,
		}
	default:
		return r
	}
}

func (t *pubText) pointToWindow(x, y int32, coord CoordType) (int64, int64) {
	wx, wy := int64(x), int64(y)
	switch coord {
	case CoordScreen:
		return wx - t.screenOriginX, wy - t.screenOriginY
	case CoordParent:
		return wx + t.parentOriginX, wy + t.parentOriginY
	default:
		return wx, wy
	}
}

func (t *pubText) charExtents(offset int, coord CoordType) rectI32 {
	if t == nil || !t.hasGeometry || offset < 0 || offset >= t.runeCount {
		return rectI32{}
	}
	for _, l := range t.lines {
		if offset < int(l.startRune) || offset >= int(l.endRune) {
			continue
		}
		for _, c := range l.clusters {
			if offset >= int(c.startRune) && offset < int(c.endRune) {
				return t.shiftRectForCoord(c.winRect, coord)
			}
		}
	}
	return rectI32{}
}

func (t *pubText) rangeExtents(start, end int, coord CoordType) rectI32 {
	if t == nil || !t.hasGeometry || start < 0 || end <= start || start >= t.runeCount {
		return rectI32{}
	}
	if end > t.runeCount {
		end = t.runeCount
	}
	hasBox := false
	var minX, minY, maxX, maxY int64
	for _, l := range t.lines {
		if int(l.endRune) <= start || int(l.startRune) >= end {
			continue
		}
		for _, c := range l.clusters {
			if int(c.endRune) <= start || int(c.startRune) >= end || c.winRect.h <= 0 {
				continue
			}
			cx1, cy1 := int64(c.winRect.x), int64(c.winRect.y)
			cx2, cy2 := cx1+int64(c.winRect.w), cy1+int64(c.winRect.h)
			if !hasBox {
				minX, minY, maxX, maxY = cx1, cy1, cx2, cy2
				hasBox = true
				continue
			}
			minX, minY = min(minX, cx1), min(minY, cy1)
			maxX, maxY = max(maxX, cx2), max(maxY, cy2)
		}
	}
	if !hasBox {
		return rectI32{}
	}
	return t.shiftRectForCoord(rectI32{
		x: clampInt32(minX),
		y: clampInt32(minY),
		w: clampInt32(maxX - minX),
		h: clampInt32(maxY - minY),
	}, coord)
}

func (t *pubText) offsetAtPoint(x, y int32, coord CoordType) int32 {
	if t == nil || !t.hasGeometry {
		return -1
	}
	wx, wy := t.pointToWindow(x, y, coord)
	if !t.fieldWinRect.containsInt64(wx, wy) {
		return -1
	}
	for _, l := range t.lines {
		if len(l.clusters) == 0 || l.winRect.h <= 0 {
			continue
		}
		ly0 := int64(l.winRect.y)
		if wy < ly0 || wy >= ly0+int64(l.winRect.h) {
			continue
		}
		return offsetInLine(l, wx)
	}
	return -1
}

func offsetInLine(l pubTextLine, wx int64) int32 {
	minX := int64(l.clusters[0].winRect.x)
	maxX := minX + int64(l.clusters[0].winRect.w)
	bestOff := l.clusters[0].startRune
	bestDist := int64(-1)
	anyPositive := false
	for _, c := range l.clusters {
		cx0 := int64(c.winRect.x)
		cx1 := cx0 + int64(c.winRect.w)
		minX = min(minX, cx0)
		maxX = max(maxX, cx1)
		if c.winRect.w > 0 {
			anyPositive = true
			if wx >= cx0 && wx < cx1 {
				return c.startRune
			}
		}
		dist := absInt64(wx - cx0)
		if bestDist < 0 || dist < bestDist {
			bestDist = dist
			bestOff = c.startRune
		}
	}
	if !anyPositive {
		return l.startRune
	}
	if wx < minX {
		if l.rightToLeft {
			return l.endRune
		}
		return l.startRune
	}
	if wx >= maxX {
		if l.rightToLeft {
			return l.startRune
		}
		return l.endRune
	}
	return bestOff
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func intervalMatchesClip(c0, c1, r0, r1 int64, clip uint32) bool {
	if c1 > c0 {
		if c1 <= r0 || c0 >= r1 {
			return false
		}
	} else if c0 < r0 || c0 > r1 {
		return false
	}
	switch clip {
	case 1:
		return c0 >= r0
	case 2:
		return c1 <= r1
	case 3:
		return c0 >= r0 && c1 <= r1
	default:
		return true
	}
}

func (t *pubText) boundedRanges(x, y, w, h int32, coord CoordType, xClip, yClip uint32) []boundedRangeWire {
	if t == nil || !t.hasGeometry || w <= 0 || h <= 0 {
		return []boundedRangeWire{}
	}
	rx0, ry0 := t.pointToWindow(x, y, coord)
	rx1, ry1 := rx0+int64(w), ry0+int64(h)
	var spans []textSpan
	for _, l := range t.lines {
		for _, c := range l.clusters {
			cx0, cy0 := int64(c.winRect.x), int64(c.winRect.y)
			cx1, cy1 := cx0+int64(c.winRect.w), cy0+int64(c.winRect.h)
			if !intervalMatchesClip(cx0, cx1, rx0, rx1, xClip) ||
				!intervalMatchesClip(cy0, cy1, ry0, ry1, yClip) {
				continue
			}
			s, e := int(c.startRune), int(c.endRune)
			if len(spans) > 0 && spans[len(spans)-1].end == s {
				spans[len(spans)-1].end = e
			} else {
				spans = append(spans, textSpan{start: s, end: e})
			}
		}
	}
	if len(spans) == 0 {
		return []boundedRangeWire{}
	}
	out := make([]boundedRangeWire, len(spans))
	for i, s := range spans {
		out[i] = boundedRangeWire{
			Start:   int32(s.start),
			End:     int32(s.end),
			Content: t.textSlice(s.start, s.end),
			Data:    dbus.MakeVariant(""),
		}
	}
	return out
}

// truncateInsertText applies at-spi2-core's UTF-8 byte-length contract:
// length == -1 or length >= len(text) inserts the whole string, while
// 0 <= length < len(text) must fall on a valid UTF-8 rune start boundary.
func truncateInsertText(text string, length int32) (string, bool) {
	if length < -1 {
		return "", false
	}
	if length == -1 || int(length) >= len(text) {
		return sanitizeText(text), true
	}
	n := int(length)
	if n > 0 && !utf8.RuneStart(text[n]) {
		return "", false
	}
	return sanitizeText(text[:n]), true
}

func matchesTextDocument(st platform.TextState, req writeRequest) bool {
	if req.secure {
		return len(st.Text) == req.origByteLen && keyedDocHash(st.Text) == req.docHash
	}
	return st.Text == req.docText
}

func validByteBoundary(text string, off int) bool {
	return off >= 0 && off <= len(text) && (off == len(text) || utf8.RuneStart(text[off]))
}
