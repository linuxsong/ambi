//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"crypto/rand"
	"crypto/sha256"
	"image"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

const (
	passwordBullet     = "\u2022"
	passwordBulletRune = '\u2022'
	checkpointStride   = 64
)

var (
	processDocHashKeyOnce sync.Once
	processDocHashKey     [32]byte
)

func keyedDocHash(text string) [32]byte {
	processDocHashKeyOnce.Do(func() {
		_, _ = rand.Read(processDocHashKey[:])
	})
	h := sha256.New()
	_, _ = h.Write(processDocHashKey[:])
	_, _ = h.Write([]byte(text))
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

type pubClusterBox struct {
	startRune int32
	endRune   int32
	winRect   rectI32
}

type pubTextLine struct {
	startRune   int32
	endRune     int32
	winRect     rectI32
	rightToLeft bool
	clusters    []pubClusterBox
}

// pubText is an immutable snapshot of a node's AT-SPI2 Text and EditableText
// state. For Secure fields, text is always empty and docHash binds the raw
// document for TOCTOU checks without retaining plaintext.
type pubText struct {
	secure        bool
	text          string
	runeCount     int
	checkpoints   []int
	clusterBytes  []int
	origByteLen   int
	docHash       [32]byte
	hasDocHash    bool
	hasSelection  bool
	anchorRune    int
	caretRune     int
	lines         []pubTextLine
	wordStarts    []int
	hasGeometry   bool
	screenOriginX int64
	screenOriginY int64
	parentOriginX int64
	parentOriginY int64
	fieldWinRect  rectI32
	canWholeWrite bool
	canLocalEdit  bool
	canSelectText bool
}

type textBuildInput struct {
	pubNodeID     uint64
	rawID         string
	secure        bool
	fallbackValue string
	hasClip       bool
	clipRect      axplan.Rect
	fieldRect     axplan.Rect
	gfDX          float32
	gfDY          float32
	scale         float64
	fieldWinRect  rectI32
	screenOriginX int64
	screenOriginY int64
	parentOriginX int64
	parentOriginY int64
	canWholeWrite bool
	canLocalEdit  bool
	canSelectText bool
}

type fieldTextState struct {
	input          textBuildInput
	unfocused      platform.UnfocusedText
	pub            *pubText
	secure         bool
	interactive    bool
	rawText        string
	rawSource      *platform.TextLineSource
	lastAnchorByte int
	lastCaretByte  int
	hasLastSel     bool
}

func exposesTextInterface(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	if axplan.IsTextFieldLike(n) {
		return true
	}
	switch n.Role {
	case "statictext", "text", "datefield", "timefield":
		return true
	default:
		return false
	}
}

func exposesEditableTextInterface(n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	if axplan.IsTextFieldLike(n) {
		return true
	}
	return n.Role == "datefield" || n.Role == "timefield"
}

func buildCheckpoints(text string) (checkpoints []int, runeCount int) {
	if text == "" {
		return []int{0}, 0
	}
	checkpoints = make([]int, 1, 1+len(text)/checkpointStride)
	checkpoints[0] = 0
	for i := range text {
		if runeCount > 0 && runeCount%checkpointStride == 0 {
			checkpoints = append(checkpoints, i)
		}
		runeCount++
	}
	return checkpoints, runeCount
}

func (t *pubText) runeToByte(r int) int {
	if t == nil || t.secure || r <= 0 {
		return 0
	}
	if r >= t.runeCount {
		return len(t.text)
	}
	cpIdx := r / checkpointStride
	byteOff := t.checkpoints[cpIdx]
	cur := cpIdx * checkpointStride
	for cur < r && byteOff < len(t.text) {
		_, size := utf8.DecodeRuneInString(t.text[byteOff:])
		byteOff += size
		cur++
	}
	return byteOff
}

func (t *pubText) byteToRune(b int) int {
	if t == nil || t.secure || b <= 0 {
		return 0
	}
	if b >= len(t.text) {
		return t.runeCount
	}
	cpIdx := max(sort.Search(len(t.checkpoints), func(i int) bool {
		return t.checkpoints[i] > b
	})-1, 0)
	byteOff := t.checkpoints[cpIdx]
	runeOff := cpIdx * checkpointStride
	for byteOff < b && byteOff < len(t.text) {
		_, size := utf8.DecodeRuneInString(t.text[byteOff:])
		if byteOff+size > b {
			break
		}
		byteOff += size
		runeOff++
	}
	return runeOff
}

func clusterToOrigByte(clusterBytes []int, off int) (int, bool) {
	if off < 0 || off > len(clusterBytes) {
		return 0, false
	}
	sum := 0
	for i := range off {
		sum += clusterBytes[i]
	}
	return sum, true
}

func origByteToCluster(clusterBytes []int, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	pos := 0
	for i, sz := range clusterBytes {
		if pos+sz > byteOff {
			return i
		}
		pos += sz
	}
	return len(clusterBytes)
}

func (t *pubText) offsetToOrigByte(off int) (int, bool) {
	if t == nil || off < 0 || off > t.runeCount {
		return 0, false
	}
	if t.secure {
		if !t.hasDocHash {
			return 0, false
		}
		return clusterToOrigByte(t.clusterBytes, off)
	}
	return t.runeToByte(off), true
}

func (t *pubText) textSlice(start, end int) string {
	if t == nil {
		return ""
	}
	start = min(max(start, 0), t.runeCount)
	end = min(max(end, 0), t.runeCount)
	if start >= end {
		return ""
	}
	if t.secure {
		return strings.Repeat(passwordBullet, end-start)
	}
	return t.text[t.runeToByte(start):t.runeToByte(end)]
}

func buildStaticPubText(raw string, input textBuildInput) *pubText {
	cleanDoc := isCleanPlainText(raw)
	clean := sanitizeText(raw)
	cps, rc := buildCheckpoints(clean)
	return &pubText{
		text:          clean,
		runeCount:     rc,
		checkpoints:   cps,
		wordStarts:    fallbackWordStarts(clean),
		screenOriginX: input.screenOriginX,
		screenOriginY: input.screenOriginY,
		parentOriginX: input.parentOriginX,
		parentOriginY: input.parentOriginY,
		fieldWinRect:  input.fieldWinRect,
		canWholeWrite: input.canWholeWrite,
		canLocalEdit:  input.canLocalEdit && cleanDoc,
		canSelectText: input.canSelectText && cleanDoc,
	}
}

func buildSimpleTextPub(n *platform.AXNode, input textBuildInput) *pubText {
	if n.Secure {
		pt, _ := buildUnfocusedSecurePubText(input, 0, nil)
		return pt
	}
	if n.Role == "statictext" || n.Role == "text" {
		return buildStaticPubText(n.Label, input)
	}
	if n.ValueText != "" {
		return buildStaticPubText(n.ValueText, input)
	}
	return buildStaticPubText(n.Value, input)
}

func isFinite32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func roundClusterRectI32(r rectF) rectI32 {
	if !(r.y2 > r.y1 && r.x2 >= r.x1) {
		return rectI32{}
	}
	x1 := roundCoordInt64(r.x1)
	y1 := roundCoordInt64(r.y1)
	x2 := roundCoordInt64(r.x2)
	y2 := roundCoordInt64(r.y2)
	if y2 <= y1 || x2 < x1 {
		return rectI32{}
	}
	return rectI32{
		x: clampInt32(x1),
		y: clampInt32(y1),
		w: clampInt32(x2 - x1),
		h: clampInt32(y2 - y1),
	}
}

func isCleanPlainText(s string) bool {
	return strings.IndexByte(s, 0) < 0 && utf8.ValidString(s)
}

func validateTextLines(at platform.AccessibleText) ([]platform.TextLine, bool) {
	if !utf8.ValidString(at.Text) {
		return nil, false
	}
	if at.Source != nil && (at.Source.Count < 0 || (at.Source.Count > 0 && at.Source.At == nil)) {
		return nil, false
	}
	count := at.LineCount()
	if count < 0 || count > len(at.Text)+1 {
		return nil, false
	}
	if count == 0 {
		if at.Text != "" {
			return nil, false
		}
		return nil, true
	}
	lines := make([]platform.TextLine, 0, count)
	offset := 0
	for i := range count {
		l := at.Line(i)
		if !validateSingleLine(l, at.Text, offset, i == count-1) {
			return nil, false
		}
		lines = append(lines, l)
		offset = l.End
	}
	if offset != len(at.Text) {
		return nil, false
	}
	return lines, true
}

func validateSingleLine(l platform.TextLine, text string, expectedStart int, isLast bool) bool {
	if l.Start != expectedStart || l.End < l.Start || l.End > len(text) {
		return false
	}
	if l.Start == l.End && text != "" && (!isLast || l.Start != len(text) || text[len(text)-1] != '\n') {
		return false
	}
	if l.End < len(text) && !utf8.RuneStart(text[l.End]) {
		return false
	}
	seg := text[l.Start:l.End]
	pos := 0
	for _, sz := range l.Clusters {
		if sz <= 0 || sz > len(seg)-pos {
			return false
		}
		pos += sz
		if pos < len(seg) && !utf8.RuneStart(seg[pos]) {
			return false
		}
	}
	return pos == len(seg)
}

func fieldVisibleRect(in textBuildInput) (axplan.Rect, bool) {
	if in.hasClip {
		return axplan.ClipRect(in.fieldRect, in.clipRect)
	}
	return axplan.CleanRect(in.fieldRect.X, in.fieldRect.Y, in.fieldRect.W, in.fieldRect.H)
}

func buildLineWinRect(l platform.TextLine, fieldVis axplan.Rect, hasVis bool, dx, dy float32, scale float64) (rectI32, axplan.Rect, bool) {
	if !hasVis {
		return rectI32{}, axplan.Rect{}, false
	}
	lineRect := axplan.Rect{X: l.X, Y: l.Y, W: l.Width, H: l.Height}
	vis, ok := axplan.ClipRect(lineRect, fieldVis)
	if !ok {
		return rectI32{}, axplan.Rect{}, false
	}
	winRect := roundRectI32(rectF{
		x1: (float64(vis.X) + float64(dx)) * scale,
		y1: (float64(vis.Y) + float64(dy)) * scale,
		x2: (float64(vis.X) + float64(vis.W) + float64(dx)) * scale,
		y2: (float64(vis.Y) + float64(vis.H) + float64(dy)) * scale,
	})
	return winRect, vis, winRect.w > 0 && winRect.h > 0
}

func buildClusterWinRect(cx, cw float32, lineVis axplan.Rect, dx, dy float32, scale float64) (rectI32, bool) {
	if !isFinite32(cx) || !isFinite32(cw) {
		return rectI32{}, false
	}
	if cw > 0 {
		raw := axplan.Rect{X: cx, Y: lineVis.Y, W: cw, H: lineVis.H}
		clipped, ok := axplan.ClipRect(raw, lineVis)
		if !ok {
			return rectI32{}, false
		}
		wr := roundRectI32(rectF{
			x1: (float64(clipped.X) + float64(dx)) * scale,
			y1: (float64(clipped.Y) + float64(dy)) * scale,
			x2: (float64(clipped.X) + float64(clipped.W) + float64(dx)) * scale,
			y2: (float64(clipped.Y) + float64(clipped.H) + float64(dy)) * scale,
		})
		return wr, wr.h > 0
	}
	if cw != 0 || !(cx >= lineVis.X && cx <= lineVis.X+lineVis.W) {
		return rectI32{}, false
	}
	sx := (float64(cx) + float64(dx)) * scale
	wr := roundClusterRectI32(rectF{
		x1: sx,
		y1: (float64(lineVis.Y) + float64(dy)) * scale,
		x2: sx,
		y2: (float64(lineVis.Y) + float64(lineVis.H) + float64(dy)) * scale,
	})
	return wr, wr.h > 0
}

func buildPlainClusterBoxes(l platform.TextLine, lineVis axplan.Rect, lineStartByte int, pt *pubText, dx, dy float32, scale float64) []pubClusterBox {
	if len(l.ClusterX) != len(l.Clusters) || len(l.ClusterWidth) != len(l.Clusters) {
		return nil
	}
	boxes := make([]pubClusterBox, 0, len(l.Clusters))
	bytePos := lineStartByte
	for i, sz := range l.Clusters {
		startRune := pt.byteToRune(bytePos)
		bytePos += sz
		endRune := pt.byteToRune(bytePos)
		wr, ok := buildClusterWinRect(l.ClusterX[i], l.ClusterWidth[i], lineVis, dx, dy, scale)
		if !ok {
			continue
		}
		boxes = append(boxes, pubClusterBox{
			startRune: int32(startRune),
			endRune:   int32(endRune),
			winRect:   wr,
		})
	}
	if len(boxes) == 0 {
		return nil
	}
	return boxes
}

func buildSecureClusterBoxes(l platform.TextLine, lineVis axplan.Rect, startCluster int, dx, dy float32, scale float64) []pubClusterBox {
	if len(l.ClusterX) != len(l.Clusters) || len(l.ClusterWidth) != len(l.Clusters) {
		return nil
	}
	boxes := make([]pubClusterBox, 0, len(l.Clusters))
	for i := range l.Clusters {
		wr, ok := buildClusterWinRect(l.ClusterX[i], l.ClusterWidth[i], lineVis, dx, dy, scale)
		if !ok {
			continue
		}
		idx := int32(startCluster + i)
		boxes = append(boxes, pubClusterBox{
			startRune: idx,
			endRune:   idx + 1,
			winRect:   wr,
		})
	}
	if len(boxes) == 0 {
		return nil
	}
	return boxes
}

func resolveSelectionBytes(at platform.AccessibleText, prev *fieldTextState) (anchorByte, caretByte int, hasSel bool) {
	if at.Anchor == -1 && at.Caret == -1 {
		return -1, -1, false
	}
	maxLen := len(at.Text)
	if at.Selecting {
		if prev == nil || !prev.hasLastSel {
			return -1, -1, false
		}
		return min(max(prev.lastAnchorByte, 0), maxLen), min(max(prev.lastCaretByte, 0), maxLen), true
	}
	return min(max(at.Anchor, 0), maxLen), min(max(at.Caret, 0), maxLen), true
}

func buildPubText(in textBuildInput, at platform.AccessibleText, interactive bool, prev *fieldTextState) (*pubText, *fieldTextState) {
	if in.secure {
		return buildSecurePubText(in, at, interactive, prev)
	}
	cleanDoc := isCleanPlainText(at.Text)
	display := sanitizeText(at.Text)
	cps, rc := buildCheckpoints(display)
	pt := &pubText{
		text:          display,
		runeCount:     rc,
		checkpoints:   cps,
		screenOriginX: in.screenOriginX,
		screenOriginY: in.screenOriginY,
		parentOriginX: in.parentOriginX,
		parentOriginY: in.parentOriginY,
		fieldWinRect:  in.fieldWinRect,
		canWholeWrite: in.canWholeWrite,
		canLocalEdit:  in.canLocalEdit && cleanDoc,
		canSelectText: in.canSelectText && cleanDoc,
	}
	anchorByte, caretByte, hasSel := resolveSelectionBytes(at, prev)
	if interactive && hasSel {
		pt.hasSelection = true
		if cleanDoc {
			pt.anchorRune = pt.byteToRune(anchorByte)
			pt.caretRune = pt.byteToRune(caretByte)
		}
	}
	vlines, ok := validateTextLines(at)
	if ok && cleanDoc && len(vlines) > 0 {
		attachPlainLines(pt, vlines, in, interactive)
	}
	pt.wordStarts = resolveWordStarts(pt, vlines, ok && cleanDoc)
	state := &fieldTextState{
		input:       in,
		pub:         pt,
		interactive: interactive,
		rawText:     at.Text,
		rawSource:   at.Source,
	}
	applySelectionCache(state, at, prev, anchorByte, caretByte, hasSel)
	if canReusePubText(prev, state, pt) {
		state.pub = prev.pub
	}
	return state.pub, state
}

func applySelectionCache(state *fieldTextState, at platform.AccessibleText, prev *fieldTextState, anchorByte, caretByte int, hasSel bool) {
	if at.Selecting && prev != nil {
		state.lastAnchorByte = prev.lastAnchorByte
		state.lastCaretByte = prev.lastCaretByte
		state.hasLastSel = prev.hasLastSel
		return
	}
	state.lastAnchorByte = anchorByte
	state.lastCaretByte = caretByte
	state.hasLastSel = hasSel
}

func attachPlainLines(pt *pubText, vlines []platform.TextLine, in textBuildInput, interactive bool) {
	fieldVis, hasVis := fieldVisibleRect(in)
	lines := make([]pubTextLine, len(vlines))
	for i := range vlines {
		l := vlines[i]
		pl := pubTextLine{
			startRune:   int32(pt.byteToRune(l.Start)),
			endRune:     int32(pt.byteToRune(l.End)),
			rightToLeft: l.RightToLeft,
		}
		if interactive {
			wr, lineVis, vis := buildLineWinRect(l, fieldVis, hasVis, in.gfDX, in.gfDY, in.scale)
			if vis {
				pl.winRect = wr
				pl.clusters = buildPlainClusterBoxes(l, lineVis, l.Start, pt, in.gfDX, in.gfDY, in.scale)
				if len(pl.clusters) > 0 {
					pt.hasGeometry = true
				}
			}
		}
		lines[i] = pl
	}
	pt.lines = lines
}

func buildSecurePubText(in textBuildInput, at platform.AccessibleText, interactive bool, prev *fieldTextState) (*pubText, *fieldTextState) {
	pt := &pubText{
		secure:        true,
		screenOriginX: in.screenOriginX,
		screenOriginY: in.screenOriginY,
		parentOriginX: in.parentOriginX,
		parentOriginY: in.parentOriginY,
		fieldWinRect:  in.fieldWinRect,
		canSelectText: in.canSelectText,
	}
	anchorByte, caretByte, hasSel := resolveSelectionBytes(at, prev)
	vlines, ok := validateTextLines(at)
	if ok && len(vlines) > 0 {
		attachSecureLines(pt, vlines, at.Text, in, interactive)
		if interactive && hasSel {
			pt.hasSelection = true
			pt.anchorRune = origByteToCluster(pt.clusterBytes, anchorByte)
			pt.caretRune = origByteToCluster(pt.clusterBytes, caretByte)
		}
	} else if ok && at.Text == "" {
		pt.hasDocHash = true
		pt.docHash = keyedDocHash("")
		if interactive && hasSel {
			pt.hasSelection = true
		}
	}
	if !pt.hasDocHash {
		pt.canSelectText = false
	}
	state := &fieldTextState{
		input:       in,
		pub:         pt,
		secure:      true,
		interactive: interactive,
		rawSource:   at.Source,
	}
	applySelectionCache(state, at, prev, anchorByte, caretByte, hasSel)
	if canReuseSecurePubText(prev, state, pt) {
		state.pub = prev.pub
	}
	return state.pub, state
}

func attachSecureLines(pt *pubText, vlines []platform.TextLine, rawText string, in textBuildInput, interactive bool) {
	totalClusters := 0
	for i := range vlines {
		totalClusters += len(vlines[i].Clusters)
	}
	clusterBytes := make([]int, 0, totalClusters)
	fieldVis, hasVis := fieldVisibleRect(in)
	var lines []pubTextLine
	if interactive {
		lines = make([]pubTextLine, len(vlines))
	}
	for i := range vlines {
		l := vlines[i]
		startCluster := len(clusterBytes)
		clusterBytes = append(clusterBytes, l.Clusters...)
		if !interactive {
			continue
		}
		pl := pubTextLine{
			startRune:   int32(startCluster),
			endRune:     int32(len(clusterBytes)),
			rightToLeft: l.RightToLeft,
		}
		wr, lineVis, vis := buildLineWinRect(l, fieldVis, hasVis, in.gfDX, in.gfDY, in.scale)
		if vis {
			pl.winRect = wr
			pl.clusters = buildSecureClusterBoxes(l, lineVis, startCluster, in.gfDX, in.gfDY, in.scale)
			if len(pl.clusters) > 0 {
				pt.hasGeometry = true
			}
		}
		lines[i] = pl
	}
	pt.runeCount = len(clusterBytes)
	if interactive {
		pt.clusterBytes = clusterBytes
		pt.origByteLen = len(rawText)
		pt.docHash = keyedDocHash(rawText)
		pt.hasDocHash = true
		pt.lines = lines
	}
}

func buildUnfocusedSecurePubText(in textBuildInput, maskedLen int, prev *fieldTextState) (*pubText, *fieldTextState) {
	count := max(0, maskedLen)
	pt := &pubText{
		secure:        true,
		runeCount:     count,
		screenOriginX: in.screenOriginX,
		screenOriginY: in.screenOriginY,
		parentOriginX: in.parentOriginX,
		parentOriginY: in.parentOriginY,
		fieldWinRect:  in.fieldWinRect,
	}
	state := &fieldTextState{
		input:     in,
		unfocused: platform.UnfocusedText{MaskedLength: count},
		pub:       pt,
		secure:    true,
	}
	if prev != nil && prev.pub != nil && prev.secure && !prev.interactive &&
		samePubTextMeta(prev.pub, pt) && prev.pub.runeCount == pt.runeCount {
		state.pub = prev.pub
	}
	return state.pub, state
}

func samePubTextMeta(a, b *pubText) bool {
	return a.screenOriginX == b.screenOriginX &&
		a.screenOriginY == b.screenOriginY &&
		a.parentOriginX == b.parentOriginX &&
		a.parentOriginY == b.parentOriginY &&
		a.fieldWinRect == b.fieldWinRect &&
		a.canWholeWrite == b.canWholeWrite &&
		a.canLocalEdit == b.canLocalEdit &&
		a.canSelectText == b.canSelectText &&
		a.hasSelection == b.hasSelection &&
		a.anchorRune == b.anchorRune &&
		a.caretRune == b.caretRune &&
		a.hasGeometry == b.hasGeometry
}

func sameTextInputGeo(a, b textBuildInput) bool {
	return a.hasClip == b.hasClip &&
		a.clipRect == b.clipRect &&
		a.fieldRect == b.fieldRect &&
		a.gfDX == b.gfDX &&
		a.gfDY == b.gfDY &&
		a.scale == b.scale
}

func canReusePubText(prev, next *fieldTextState, pt *pubText) bool {
	if prev == nil || prev.pub == nil || prev.secure || prev.interactive != next.interactive {
		return false
	}
	if prev.rawText != next.rawText || prev.rawSource == nil || prev.rawSource != next.rawSource {
		return false
	}
	return samePubTextMeta(prev.pub, pt) && sameTextInputGeo(prev.input, next.input)
}

func canReuseSecurePubText(prev, next *fieldTextState, pt *pubText) bool {
	if prev == nil || prev.pub == nil || !prev.secure || prev.interactive != next.interactive {
		return false
	}
	if prev.rawSource == nil || prev.rawSource != next.rawSource || prev.pub.runeCount != pt.runeCount {
		return false
	}
	if prev.pub.hasDocHash != pt.hasDocHash || prev.pub.docHash != pt.docHash || prev.pub.origByteLen != pt.origByteLen {
		return false
	}
	return samePubTextMeta(prev.pub, pt) && sameTextInputGeo(prev.input, next.input)
}

func sampleUnfocusedFieldText(
	in textBuildInput,
	prev *fieldTextState,
	handler platform.Handler,
	abort func() bool,
) (pt *pubText, st *fieldTextState, ok, aborted bool) {
	uh, ok := handler.(platform.UnfocusedTextLinesHandler)
	if !ok {
		return nil, nil, false, false
	}
	var prevUF platform.UnfocusedText
	if prev != nil {
		prevUF = prev.unfocused
	}
	read, ok := uh.UnfocusedTextLines(in.rawID, prevUF)
	if abort != nil && abort() {
		return nil, nil, false, true
	}
	if !ok {
		return nil, nil, false, false
	}
	if in.secure {
		pt, st = buildUnfocusedSecurePubText(in, read.MaskedLength, prev)
		return pt, st, true, false
	}
	snap := platform.AccessibleText{ID: in.rawID, Text: read.Text, Source: read.Source, Anchor: -1, Caret: -1}
	pt, st = buildPubText(in, snap, false, prev)
	st.unfocused = read
	return pt, st, true, false
}

func sampleFieldText(
	in textBuildInput,
	focused bool,
	prev *fieldTextState,
	handler platform.Handler,
	abort func() bool,
) (*pubText, *fieldTextState, bool) {
	if in.rawID != "" && focused {
		if th, ok := handler.(platform.TextLinesHandler); ok {
			snap, ok := th.TextLines(in.rawID)
			if abort != nil && abort() {
				return nil, nil, true
			}
			if ok && snap.ID == in.rawID {
				pt, st := buildPubText(in, snap, true, prev)
				return pt, st, false
			}
		}
	}
	if in.rawID != "" {
		pt, st, ok, aborted := sampleUnfocusedFieldText(in, prev, handler, abort)
		if aborted {
			return nil, nil, true
		}
		if ok {
			return pt, st, false
		}
	}
	if in.secure {
		pt, st := buildUnfocusedSecurePubText(in, 0, prev)
		return pt, st, false
	}
	pt := buildStaticPubText(in.fallbackValue, in)
	st := &fieldTextState{input: in, pub: pt}
	if prev != nil && prev.pub != nil && !prev.secure && !prev.interactive &&
		prev.rawSource == nil && prev.pub.text == pt.text && samePubTextMeta(prev.pub, pt) {
		st.pub = prev.pub
	}
	return st.pub, st, false
}

type textTarget struct {
	pubNode *pubNode
	input   textBuildInput
	focused bool
}

func buildWindowSnapshotWithText(
	winID, winEpoch, pubEpoch, order uint64,
	root *platform.AXNode,
	winFocused bool,
	scale float64,
	hasBounds bool,
	inner image.Rectangle,
	prevKeys map[nodeKey]nodeEntry,
	nextID, nextIncarnate *atomic.Uint64,
	handler platform.Handler,
	prevCache map[uint64]*fieldTextState,
	abort func() bool,
) (*winSnapshot, map[nodeKey]nodeEntry, string, map[uint64]*fieldTextState, bool) {
	if root == nil || root.Role == "webview" {
		return &winSnapshot{
			winID:    winID,
			winEpoch: winEpoch,
			pubEpoch: pubEpoch,
			order:    order,
		}, make(map[nodeKey]nodeEntry), "", nil, false
	}
	bc := &buildContext{
		winEpoch:         winEpoch,
		winFocused:       winFocused,
		scale:            normalizeScale(scale),
		hasBounds:        hasBounds,
		inner:            inner,
		prevKeys:         prevKeys,
		nextKeys:         make(map[nodeKey]nodeEntry),
		idCounts:         scanUniqueIDs(root),
		uniquePubByRawID: make(map[string]uint64),
		seenAnon:         make(map[anonKey]int),
		nodes:            make(map[uint64]*pubNode),
		visiting:         make(map[*platform.AXNode]struct{}),
		nextID:           nextID,
		nextIncarnate:    nextIncarnate,
	}
	rootNode := bc.buildNode(root, 0, 0, geoFrame{}, treeParentCtx{}, nil, 0)
	bc.projectActiveDescendants()
	sortedIDs := make([]uint64, 0, len(bc.nodes))
	for id := range bc.nodes {
		sortedIDs = append(sortedIDs, id)
	}
	slices.Sort(sortedIDs)
	nextCache, aborted := populateTextSnapshots(bc.textTargets, handler, prevCache, abort)
	if aborted {
		return nil, nil, "", nil, true
	}
	return &winSnapshot{
		winID:        winID,
		winEpoch:     winEpoch,
		pubEpoch:     pubEpoch,
		order:        order,
		rootID:       rootNode.id,
		windowActive: winFocused,
		nodes:        bc.nodes,
		sortedIDs:    sortedIDs,
	}, bc.nextKeys, bc.focusedFieldID, nextCache, false
}

func populateTextSnapshots(
	targets []textTarget,
	handler platform.Handler,
	prevCache map[uint64]*fieldTextState,
	abort func() bool,
) (map[uint64]*fieldTextState, bool) {
	if len(targets) == 0 {
		return nil, false
	}
	_, hasFocused := handler.(platform.TextLinesHandler)
	_, hasUnfocused := handler.(platform.UnfocusedTextLinesHandler)
	if !hasFocused && !hasUnfocused {
		for i := range targets {
			tgt := &targets[i]
			if tgt.input.secure {
				tgt.pubNode.text, _ = buildUnfocusedSecurePubText(tgt.input, 0, nil)
				continue
			}
			tgt.pubNode.text = buildStaticPubText(tgt.input.fallbackValue, tgt.input)
		}
		return nil, false
	}
	nextCache := make(map[uint64]*fieldTextState, len(targets))
	for i := range targets {
		if abort != nil && abort() {
			return nil, true
		}
		tgt := &targets[i]
		pt, st, aborted := sampleFieldText(tgt.input, tgt.focused, prevCache[tgt.input.pubNodeID], handler, abort)
		if aborted || (abort != nil && abort()) {
			return nil, true
		}
		tgt.pubNode.text = pt
		if tgt.input.rawID != "" {
			nextCache[tgt.input.pubNodeID] = st
		}
	}
	if len(nextCache) == 0 {
		return nil, false
	}
	return nextCache, false
}

func makeTextBuildInput(
	bc *buildContext,
	n *platform.AXNode,
	pubNodeID uint64,
	actionNodeID string,
	gf geoFrame,
	window rectI32,
	parentOriginX, parentOriginY int64,
) textBuildInput {
	var ox, oy int64
	if bc.hasBounds {
		ox = int64(bc.inner.Min.X)
		oy = int64(bc.inner.Min.Y)
	}
	uniqueID := actionNodeID != ""
	canWhole := uniqueID && axplan.CanAXSetValue(n)
	isTF := axplan.IsTextFieldLike(n)
	fallback := ""
	if !n.Secure {
		fallback = n.Value
	}
	return textBuildInput{
		pubNodeID:     pubNodeID,
		rawID:         actionNodeID,
		secure:        n.Secure,
		fallbackValue: fallback,
		hasClip:       gf.hasClip,
		clipRect:      gf.clipRect,
		fieldRect:     axplan.Rect{X: n.X, Y: n.Y, W: n.W, H: n.H},
		gfDX:          gf.dx,
		gfDY:          gf.dy,
		scale:         bc.scale,
		fieldWinRect:  window,
		screenOriginX: ox,
		screenOriginY: oy,
		parentOriginX: parentOriginX,
		parentOriginY: parentOriginY,
		canWholeWrite: canWhole,
		canLocalEdit:  isTF && canWhole,
		canSelectText: isTF && uniqueID && !n.Disabled && !n.Busy && !axplan.IsDerivedReadOnly(n),
	}
}
