package text

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"testing"
	"unsafe"
)

func TestRunPaddingSignatureAndShapeCalls(t *testing.T) {
	fs := newGoFS(t)
	const s = "hello padded world"
	st := Style{Size: 16}

	baseRuns := []Run{
		{End: 5},
		{End: 12, Weight: WeightBold},
		{End: len(s)},
	}
	zeroRuns := []Run{
		{End: 5, PadStart: 0, PadEnd: -4},
		{End: 12, Weight: WeightBold, PadStart: float32(math.NaN()), PadEnd: float32(math.Inf(1))},
		{End: len(s)},
	}
	if !bytes.Equal(encodeRuns(nil, baseRuns), encodeRuns(nil, zeroRuns)) {
		t.Fatal("encodeRuns with zero/negative/non-finite padding must match unpadded encoding byte-for-byte")
	}

	p0 := fs.LayoutRuns(s, baseRuns, st, LayoutOptions{})
	callsAfterBase := fs.ShapeCalls()

	pZero := fs.LayoutRuns(s, zeroRuns, st, LayoutOptions{})
	if pZero != p0 {
		t.Fatal("zero padding runs should hit the exact same cached Paragraph as unpadded runs")
	}
	if got := fs.ShapeCalls(); got != callsAfterBase {
		t.Fatalf("ShapeCalls grew from %d to %d on zero-padding layout", callsAfterBase, got)
	}

	paddedRuns := []Run{
		{End: 5},
		{End: 12, Weight: WeightBold, PadStart: 6, PadEnd: 10},
		{End: len(s)},
	}
	if bytes.Equal(encodeRuns(nil, baseRuns), encodeRuns(nil, paddedRuns)) {
		t.Fatal("encodeRuns with non-zero PadStart/PadEnd must differ from unpadded encoding")
	}

	pPad := fs.LayoutRuns(s, paddedRuns, st, LayoutOptions{})
	if got := fs.ShapeCalls(); got != callsAfterBase+1 {
		t.Fatalf("ShapeCalls = %d, want %d after non-zero padding", got, callsAfterBase+1)
	}
	if !approx(pPad.Lines[0].Width, p0.Lines[0].Width+16, 0.25) {
		t.Fatalf("padded width = %v, want %v + 16", pPad.Lines[0].Width, p0.Lines[0].Width)
	}
	// Verify glyph X / Advance invariants hold with non-zero padding too.
	for li, l := range pPad.Lines {
		gl, gr := float32(math.Inf(1)), float32(math.Inf(-1))
		for _, g := range l.Glyphs {
			gl = min(gl, g.X)
			gr = max(gr, g.X, g.X+g.Advance)
		}
		if l.GlyphLeft != gl || l.GlyphRight != gr {
			t.Fatalf("line %d Glyph bounds = [%v, %v], want [%v, %v]", li, l.GlyphLeft, l.GlyphRight, gl, gr)
		}
	}
}

func TestRunPaddingSliceWrapAndMinContent(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 16}

	// Single multi-line wrapped decorated span (first/middle/last lines).
	const multi = "alpha bravo charlie"
	runs := []Run{{End: len(multi), PadStart: 8, PadEnd: 12}}
	plainRuns := []Run{{End: len(multi)}}

	p0 := fs.LayoutRuns(multi, plainRuns, st, LayoutOptions{})
	wordW := p0.Lines[0].RangeExtents(0, len("alpha")) // baseline unpadded widths
	if len(wordW) == 0 {
		t.Fatal("missing baseline range extent")
	}
	alphaW := p0.Lines[0].CaretX(len("alpha"))
	bravoW := p0.Lines[0].CaretX(len("alpha bravo")) - p0.Lines[0].CaretX(len("alpha "))
	charlieW := p0.Lines[0].CaretX(len(multi)) - p0.Lines[0].CaretX(len("alpha bravo "))

	maxW := max(alphaW+8, max(bravoW, charlieW+12)) + 1
	p := fs.LayoutRuns(multi, runs, st, LayoutOptions{MaxWidth: maxW, Wrap: true})
	if len(p.Lines) != 3 {
		t.Fatalf("wrapped lines = %d, want 3; texts=%v", len(p.Lines), lineTexts(p, multi))
	}

	wantOpen := [][2]bool{
		{false, true}, // line 0: logical start only
		{true, true},  // line 1: middle slice
		{true, false}, // line 2: logical end only
	}
	wantExtra := []float32{8, 0, 12}
	baseLineW := []float32{alphaW, bravoW, charlieW}
	for li := range p.Lines {
		segs := p.AppendRunSegments(nil, li)
		if len(segs) != 1 {
			t.Fatalf("line %d segments = %d, want 1 (%+v)", li, len(segs), segs)
		}
		s := segs[0]
		if s.OpenLeft != wantOpen[li][0] || s.OpenRight != wantOpen[li][1] {
			t.Errorf("line %d open = (%v, %v), want (%v, %v)", li, s.OpenLeft, s.OpenRight, wantOpen[li][0], wantOpen[li][1])
		}
		if !approx(s.Right-s.Left, baseLineW[li]+wantExtra[li], 0.1) {
			t.Errorf("line %d seg width = %v, want %v+%v", li, s.Right-s.Left, baseLineW[li], wantExtra[li])
		}
		if !approx(p.Lines[li].Width, baseLineW[li]+wantExtra[li], 0.1) {
			t.Errorf("line %d width = %v, want %v+%v", li, p.Lines[li].Width, baseLineW[li], wantExtra[li])
		}
		if !Fits(&p.Lines[li], maxW) {
			t.Errorf("line %d width %v exceeds maxW %v", li, p.Lines[li].Width, maxW)
		}
	}

	// Caret & selection match segment outer edges.
	if got := p.Lines[0].CaretX(0); got != 0 {
		t.Errorf("line 0 CaretX(0) = %v, want 0", got)
	}
	if got := p.Lines[0].CaretX(1); !approx(got, 8+(p0.Lines[0].CaretX(1)), 0.1) {
		t.Errorf("line 0 CaretX(1) = %v, want 8+%v", got, p0.Lines[0].CaretX(1))
	}
	if ext := p.Lines[2].RangeExtents(p.Lines[2].Start, p.Lines[2].End); len(ext) != 1 || ext[0].Left != 0 || !approx(ext[0].Right, charlieW+12, 0.1) {
		t.Errorf("line 2 RangeExtents = %+v, want [0, %v]", ext, charlieW+12)
	}

	// CSS min-content width includes PadStart/PadEnd on outer atoms.
	minP := fs.LayoutRuns(multi, runs, st, LayoutOptions{MaxWidth: 1, Wrap: true, BreakWords: false})
	wantMin := max(alphaW+8, max(bravoW, charlieW+12))
	if !approx(minP.Width, wantMin, 0.25) {
		t.Errorf("min-content width = %v, want %v", minP.Width, wantMin)
	}

	// Hard newline inside padded run leaves break ends open; empty & break-only lines/spans produce no segment.
	const hardText = "foo\n\nbar"
	hardRuns := []Run{
		{End: 0, PadStart: 6, PadEnd: 6},             // empty
		{End: len(hardText), PadStart: 5, PadEnd: 7}, // spans "foo", empty middle line, "bar"
	}
	hp := fs.LayoutRuns(hardText, hardRuns, st, LayoutOptions{})
	if len(hp.Lines) != 3 {
		t.Fatalf("hard break lines = %d, want 3", len(hp.Lines))
	}
	s0 := hp.AppendRunSegments(nil, 0)
	s1 := hp.AppendRunSegments(nil, 1)
	s2 := hp.AppendRunSegments(nil, 2)
	if len(s0) != 1 || s0[0].Run != 1 || s0[0].OpenLeft || !s0[0].OpenRight {
		t.Errorf("hard line 0 segments = %+v, want Run=1 open=(false, true)", s0)
	}
	if len(s1) != 0 {
		t.Errorf("blank middle line 1 segments = %+v, want empty", s1)
	}
	if len(s2) != 1 || s2[0].Run != 1 || !s2[0].OpenLeft || s2[0].OpenRight {
		t.Errorf("hard line 2 segments = %+v, want Run=1 open=(true, false)", s2)
	}
	// Dedicated linebreak-only leading span produces no segment and does not affect the following span.
	const lbOnlyText = "\nfoo"
	lbOnly := fs.LayoutRuns(lbOnlyText, []Run{{End: 1, PadStart: 9, PadEnd: 9}, {End: len(lbOnlyText), PadStart: 4, PadEnd: 4}}, st, LayoutOptions{})
	if segs := lbOnly.AppendRunSegments(nil, 0); len(segs) != 0 {
		t.Errorf("linebreak-only span line 0 segments = %+v, want empty", segs)
	}
	if segs := lbOnly.AppendRunSegments(nil, 1); len(segs) != 1 || segs[0].Run != 1 || segs[0].OpenLeft || segs[0].OpenRight {
		t.Errorf("post-linebreak span line 1 segments = %+v, want Run=1 closed", segs)
	}

	// Combining mark grapheme keeps PadStart outside the atomic grapheme cluster.
	const comb = "e\u0301z"
	cp0 := fs.LayoutRuns(comb, []Run{{End: len(comb)}}, st, LayoutOptions{})
	cp1 := fs.LayoutRuns(comb, []Run{{End: len(comb), PadStart: 8, PadEnd: 6}}, st, LayoutOptions{})
	baseClusterEnd := len("e\u0301")
	if !approx(cp1.Lines[0].CaretX(baseClusterEnd), cp0.Lines[0].CaretX(baseClusterEnd)+8, 0.1) {
		t.Errorf("padded combining cluster CaretX(%d) = %v, want %v+8", baseClusterEnd, cp1.Lines[0].CaretX(baseClusterEnd), cp0.Lines[0].CaretX(baseClusterEnd))
	}
	if ext := cp1.Lines[0].RangeExtents(0, len(comb)); len(ext) != 1 || !approx(ext[0].Right, cp0.Lines[0].Width+14, 0.1) {
		t.Errorf("combining padded RangeExtents = %+v, want right=%v+14", ext, cp0.Lines[0].Width)
	}

	// BreakWords splitting a padded word produces slice open boundaries and preserves Fits.
	const longWord = "abcdefghij"
	longP0 := fs.LayoutRuns(longWord, []Run{{End: len(longWord)}}, st, LayoutOptions{})
	halfW := longP0.Lines[0].CaretX(4) + 8
	bw := fs.LayoutRuns(longWord, []Run{{End: len(longWord), PadStart: 6, PadEnd: 6}}, st, LayoutOptions{MaxWidth: halfW, Wrap: true, BreakWords: true})
	if len(bw.Lines) < 2 {
		t.Fatalf("BreakWords lines = %d, want >= 2", len(bw.Lines))
	}
	for li := range bw.Lines {
		if !Fits(&bw.Lines[li], halfW) {
			t.Errorf("BreakWords line %d width %v exceeds %v", li, bw.Lines[li].Width, halfW)
		}
		segs := bw.AppendRunSegments(nil, li)
		if len(segs) != 1 {
			t.Fatalf("BreakWords line %d segs = %d, want 1", li, len(segs))
		}
		wantL := li > 0
		wantR := li < len(bw.Lines)-1
		if segs[0].OpenLeft != wantL || segs[0].OpenRight != wantR {
			t.Errorf("BreakWords line %d open = (%v, %v), want (%v, %v)", li, segs[0].OpenLeft, segs[0].OpenRight, wantL, wantR)
		}
	}
}

func TestRunPaddingHangingSpacesAndEllipsisSlice(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 16}

	// Hanging trailing space on wrapped span: box ends before space & keeps OpenRight=true,
	// while CaretX / RangeExtents can still select/reach the hanging space.
	const hangStr = "foo bar"
	hangRuns := []Run{
		{End: 4, PadStart: 6, PadEnd: 10}, // "foo " -> trailing space hangs off line 0
		{End: len(hangStr)},
	}
	p0 := fs.LayoutRuns(hangStr, []Run{{End: len(hangStr)}}, st, LayoutOptions{})
	fooW := p0.Lines[0].CaretX(3)
	hp := fs.LayoutRuns(hangStr, hangRuns, st, LayoutOptions{MaxWidth: fooW + 10, Wrap: true})
	if len(hp.Lines) != 2 || hp.Lines[0].End != 4 {
		t.Fatalf("hanging wrap lines=%d line0.End=%d, want 2 lines with line0.End=4 (texts=%v)", len(hp.Lines), hp.Lines[0].End, lineTexts(hp, hangStr))
	}
	segs0 := hp.AppendRunSegments(nil, 0)
	if len(segs0) != 1 {
		t.Fatalf("line 0 segs = %d, want 1", len(segs0))
	}
	if !approx(segs0[0].Right-segs0[0].Left, fooW+6, 0.1) {
		t.Errorf("hanging box width = %v, want %v+6 (without hanging space or PadEnd)", segs0[0].Right-segs0[0].Left, fooW)
	}
	if segs0[0].OpenLeft || !segs0[0].OpenRight {
		t.Errorf("hanging box open = (%v, %v), want (false, true)", segs0[0].OpenLeft, segs0[0].OpenRight)
	}
	if ext := hp.Lines[0].RangeExtents(0, 4); len(ext) != 1 || ext[0].Right <= segs0[0].Right {
		t.Errorf("hanging space selection extents = %+v, want Right > segment.Right (%v)", ext, segs0[0].Right)
	}

	// Unwrapped single-line trailing space is NOT hanging: counts in segment with PadEnd & OpenRight=false.
	np := fs.LayoutRuns(hangStr, hangRuns, st, LayoutOptions{})
	npSegs := np.AppendRunSegments(nil, 0)
	if len(npSegs) != 2 || npSegs[0].OpenRight || !approx(npSegs[0].Right, p0.Lines[0].CaretX(4)+16, 0.1) {
		t.Errorf("unwrapped trailing space segs = %+v, want closed segment width %v+16", npSegs, p0.Lines[0].CaretX(4))
	}

	// Single-span Ellipsis truncation keeps OpenRight=true and excludes ellipsis from RunSegment.
	const singleLong = "abcdefghijklmnop"
	singlePad := []Run{{End: len(singleLong), PadStart: 6, PadEnd: 8}}
	sp := fs.LayoutRuns(singleLong, singlePad, st, LayoutOptions{MaxWidth: 60, MaxLines: 1, Ellipsis: true})
	if !sp.Truncated || sp.Lines[0].End == len(singleLong) {
		t.Fatalf("expected truncated single-span layout, Truncated=%v End=%d", sp.Truncated, sp.Lines[0].End)
	}
	sSegs := sp.AppendRunSegments(nil, 0)
	if len(sSegs) != 1 || sSegs[0].OpenLeft || !sSegs[0].OpenRight {
		t.Errorf("truncated single-span segs = %+v, want OpenLeft=false, OpenRight=true", sSegs)
	}
	// Ellipsis stays excluded from RunSegment and from Caret RangeExtents end.
	endExt := sp.Lines[0].RangeExtents(0, sp.Lines[0].End)
	if len(endExt) != 1 || !approx(endExt[0].Left, sSegs[0].Left, 0.01) || !approx(endExt[0].Right, sSegs[0].Right, 0.01) {
		t.Errorf("truncated segment %+v != RangeExtents %+v", sSegs[0], endExt)
	}

	// Multi-line !Wrap + Ellipsis: line 0 overflows (truncated), line 1 fits cleanly.
	const twoLineOverflow = "very long overflowing first line\nok"
	tlRuns := []Run{
		{End: len("very long overflowing first line\n"), PadStart: 6, PadEnd: 8},
		{End: len(twoLineOverflow), PadStart: 4, PadEnd: 4},
	}
	tl := fs.LayoutRuns(twoLineOverflow, tlRuns, st, LayoutOptions{MaxWidth: 75, Ellipsis: true})
	if len(tl.Lines) != 2 || !tl.Truncated {
		t.Fatalf("two-line !Wrap ellipsis lines=%d truncated=%v", len(tl.Lines), tl.Truncated)
	}
	tl0 := tl.AppendRunSegments(nil, 0)
	tl1 := tl.AppendRunSegments(nil, 1)
	if len(tl0) != 1 || tl0[0].OpenLeft || !tl0[0].OpenRight {
		t.Errorf("overflow line 0 segs = %+v, want OpenRight=true", tl0)
	}
	if len(tl1) != 1 || tl1[0].OpenLeft || tl1[0].OpenRight {
		t.Errorf("fitting line 1 segs = %+v, want Open=(false, false)", tl1)
	}

	// Complete first span before truncated second span still closes cleanly.
	const twoSpans = "ok tailthatoverflows"
	tsRuns := []Run{
		{End: 2, PadStart: 5, PadEnd: 5},
		{End: len(twoSpans), PadStart: 6, PadEnd: 8},
	}
	tp := fs.LayoutRuns(twoSpans, tsRuns, st, LayoutOptions{MaxWidth: 70, MaxLines: 1, Ellipsis: true})
	tsSegs := tp.AppendRunSegments(nil, 0)
	if len(tsSegs) != 2 {
		t.Fatalf("expected 2 segments on truncated multi-span line, got %+v", tsSegs)
	}
	if tsSegs[0].OpenLeft || tsSegs[0].OpenRight {
		t.Errorf("complete span 0 before ellipsis = %+v, want closed", tsSegs[0])
	}
	if tsSegs[1].OpenLeft || !tsSegs[1].OpenRight {
		t.Errorf("truncated span 1 = %+v, want OpenLeft=false, OpenRight=true", tsSegs[1])
	}
}

func TestRunPaddingBidiVisualMergeAndCaret(t *testing.T) {
	fs := newBidiFS(t)
	st := Style{Size: 16}

	// Pure RTL paragraph: single line -> PadEnd on visual Left, PadStart on visual Right.
	const rtlSingle = "שלום"
	rRuns := []Run{{End: len(rtlSingle), PadStart: 6, PadEnd: 10}}
	r0 := fs.LayoutRuns(rtlSingle, []Run{{End: len(rtlSingle)}}, st, LayoutOptions{})
	rp := fs.LayoutRuns(rtlSingle, rRuns, st, LayoutOptions{})
	rSegs := rp.AppendRunSegments(nil, 0)
	if len(rSegs) != 1 || rSegs[0].OpenLeft || rSegs[0].OpenRight {
		t.Fatalf("RTL single segs = %+v, want single closed segment", rSegs)
	}
	if !approx(rSegs[0].Right-rSegs[0].Left, r0.Lines[0].Width+16, 0.1) {
		t.Fatalf("RTL segment width = %v, want %v+16", rSegs[0].Right-rSegs[0].Left, r0.Lines[0].Width)
	}
	// CaretX(0) in RTL is at logical start (visual Right edge including PadStart).
	if cx0 := rp.Lines[0].CaretX(0); !approx(cx0, rSegs[0].Right, 0.05) {
		t.Errorf("RTL CaretX(0) = %v, want Right=%v", cx0, rSegs[0].Right)
	}
	if cxEnd := rp.Lines[0].CaretX(len(rtlSingle)); !approx(cxEnd, rSegs[0].Left, 0.05) {
		t.Errorf("RTL CaretX(end) = %v, want Left=%v", cxEnd, rSegs[0].Left)
	}
	// Click inside left PadEnd lands near logical end; click inside right PadStart lands near 0.
	if idx, _ := rp.Lines[0].IndexAtX(rSegs[0].Left + 1); idx != len(rtlSingle) {
		t.Errorf("IndexAtX(left+1) = %d, want %d", idx, len(rtlSingle))
	}
	if idx, _ := rp.Lines[0].IndexAtX(rSegs[0].Right - 1); idx != 0 {
		t.Errorf("IndexAtX(right-1) = %d, want 0", idx)
	}

	// Wrapped RTL span: line 0 closes right (start), line 1 closes left (end).
	const rtlWrap = "שלום עולם"
	rw0 := fs.LayoutRuns(rtlWrap, []Run{{End: len(rtlWrap)}}, st, LayoutOptions{})
	firstWordW := rw0.Lines[0].CaretX(0) - rw0.Lines[0].CaretX(len("שלום"))
	rwp := fs.LayoutRuns(rtlWrap, []Run{{End: len(rtlWrap), PadStart: 6, PadEnd: 10}}, st, LayoutOptions{MaxWidth: firstWordW + 10, Wrap: true})
	if len(rwp.Lines) != 2 {
		t.Fatalf("RTL wrap lines = %d, want 2", len(rwp.Lines))
	}
	rwS0 := rwp.AppendRunSegments(nil, 0)
	rwS1 := rwp.AppendRunSegments(nil, 1)
	if len(rwS0) != 1 || !rwS0[0].OpenLeft || rwS0[0].OpenRight {
		t.Errorf("RTL wrap line 0 segs = %+v, want OpenLeft=true, OpenRight=false", rwS0)
	}
	if len(rwS1) != 1 || rwS1[0].OpenLeft || !rwS1[0].OpenRight {
		t.Errorf("RTL wrap line 1 segs = %+v, want OpenLeft=false, OpenRight=true", rwS1)
	}

	// Mixed Bidi within one decorated span ("aש") folded/adjacent visually:
	// MUST merge into one segment without an intra-box hole.
	const mixedOneSpan = "ab שלום"
	mp0 := fs.LayoutRuns(mixedOneSpan, []Run{{End: len(mixedOneSpan)}}, st, LayoutOptions{})
	mp := fs.LayoutRuns(mixedOneSpan, []Run{{End: len(mixedOneSpan), PadStart: 8, PadEnd: 12}}, st, LayoutOptions{})
	mSegs := mp.AppendRunSegments(nil, 0)
	if len(mSegs) != 1 || mSegs[0].OpenLeft || mSegs[0].OpenRight {
		t.Fatalf("mixed same-span segs = %+v, want 1 merged closed segment", mSegs)
	}
	if !approx(mSegs[0].Right-mSegs[0].Left, mp0.Lines[0].Width+20, 0.1) {
		t.Fatalf("mixed merged width = %v, want %v+20", mSegs[0].Right-mSegs[0].Left, mp0.Lines[0].Width)
	}
	// Check every grapheme pair advance sum equals mp0 width + padding once (no intra-box hole).
	extAll := mp.Lines[0].RangeExtents(0, len(mixedOneSpan))
	if len(extAll) != 1 || !approx(extAll[0].Left, mSegs[0].Left, 0.01) || !approx(extAll[0].Right, mSegs[0].Right, 0.01) {
		t.Fatalf("mixed RangeExtents(0, end) = %+v, want match segment %+v", extAll, mSegs[0])
	}

	// RTL mixed directional seam preserves dual affinity (Before != After).
	bidiBoundary := len("ab ")
	xBefore := mp.Lines[0].CaretXAffinity(bidiBoundary, AffinityBefore)
	xAfter := mp.Lines[0].CaretXAffinity(bidiBoundary, AffinityAfter)
	if xBefore == xAfter {
		t.Errorf("dual affinity collapsed at bidi boundary: Before=%v After=%v", xBefore, xAfter)
	}

	// Bidi split across non-adjacent runs: Run 0 split into two pieces around Run 1.
	// RTL para: Run 0 = "אב C", Run 1 = "DE", Run 2 = "ה" -> visual separates 'C' and "בא".
	const splitSrc = "אב CDEה"
	splitRuns := []Run{
		{End: len("אב C"), PadStart: 6, PadEnd: 8},
		{End: len("אב CDE")},
		{End: len(splitSrc)},
	}
	spSplit := fs.LayoutRuns(splitSrc, splitRuns, st, LayoutOptions{})
	splitSegs := spSplit.AppendRunSegments(nil, 0)
	run0Count := 0
	for _, sg := range splitSegs {
		if sg.Run == 0 {
			run0Count++
			if !sg.OpenLeft && !sg.OpenRight {
				t.Errorf("split Bidi piece of Run 0 unexpectedly closed both ends: %+v", sg)
			}
		}
	}
	if run0Count != 2 {
		t.Fatalf("expected Run 0 to split into 2 non-adjacent Bidi pieces, got %d (%+v)", run0Count, splitSegs)
	}
	// Selection over Run 0 covers the exact union of its two segments' intervals.
	run0Ext := spSplit.Lines[0].RangeExtents(0, splitRuns[0].End)
	if len(run0Ext) != 2 {
		t.Fatalf("Run 0 RangeExtents = %+v, want 2 extents", run0Ext)
	}
	j := 0
	for _, sg := range splitSegs {
		if sg.Run != 0 {
			continue
		}
		if !approx(sg.Left, run0Ext[j].Left, 0.01) || !approx(sg.Right, run0Ext[j].Right, 0.01) {
			t.Errorf("Run 0 seg[%d] = [%v, %v], RangeExtents = [%v, %v]", j, sg.Left, sg.Right, run0Ext[j].Left, run0Ext[j].Right)
		}
		j++
	}
}

func TestRunPaddingSlowPathBoundaries(t *testing.T) {
	fs := newGoFS(t)
	st := Style{Size: 14}

	// Boundary 1: 64 runs (inline truncMask bit 63) vs 65 runs (truncTail slice fallback).
	for _, n := range []int{64, 65} {
		var sb bytes.Buffer
		runs := make([]Run, n)
		for i := 0; i < n-1; i++ {
			sb.WriteString("a")
			runs[i] = Run{End: sb.Len(), PadStart: 1, PadEnd: 1}
		}
		// Last run contains several characters that get ellipsized.
		sb.WriteString("bbbbbbbbbbbb")
		runs[n-1] = Run{End: sb.Len(), PadStart: 2, PadEnd: 4}

		text := sb.String()
		full := fs.LayoutRuns(text, runs, st, LayoutOptions{})
		if len(full.Lines) != 1 || full.Lines[0].Width <= 20 {
			t.Fatalf("n=%d unexpected full width %v", n, full.Lines[0].Width)
		}
		// Truncate strictly inside the last run (runs[n-1]).
		cutW := full.Lines[0].Width - 20
		tp := fs.LayoutRuns(text, runs, st, LayoutOptions{MaxWidth: cutW, MaxLines: 1, Ellipsis: true})
		if !tp.Truncated {
			t.Fatalf("n=%d expected Truncated=true", n)
		}
		if !tp.isRunTruncated(n - 1) {
			t.Fatalf("n=%d isRunTruncated(%d) = false, want true", n, n-1)
		}
		segs := tp.AppendRunSegments(nil, 0)
		lastSeg := segs[len(segs)-1]
		if lastSeg.Run != n-1 || !lastSeg.OpenRight {
			t.Errorf("n=%d last segment = %+v, want Run=%d OpenRight=true", n, lastSeg, n-1)
		}
		// Earlier run must remain closed.
		if segs[0].OpenLeft || segs[0].OpenRight {
			t.Errorf("n=%d first segment = %+v, want closed", n, segs[0])
		}
	}

	// Boundary 2: 16 distinct runs on one line (inline stack cap) vs 17 distinct runs (metaMap slow path).
	for _, n := range []int{16, 17} {
		var sb bytes.Buffer
		runs := make([]Run, n)
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "x")
			runs[i] = Run{End: sb.Len(), PadStart: 2, PadEnd: 2}
		}
		p := fs.LayoutRuns(sb.String(), runs, st, LayoutOptions{})
		segs := p.AppendRunSegments(nil, 0)
		if len(segs) != n {
			t.Fatalf("n=%d segs=%d, want %d", n, len(segs), n)
		}
		for i, sg := range segs {
			if sg.Run != i || sg.OpenLeft || sg.OpenRight {
				t.Errorf("n=%d seg[%d]=%+v, want Run=%d closed", n, i, sg, i)
			}
		}
	}

	// Boundary 3: Blocks padding clip across paragraph boundaries vs LayoutRuns.
	const blkSrc = "alpha\nbeta\ngamma"
	blkRuns := []Run{
		{End: len("alpha\nbeta"), PadStart: 5, PadEnd: 9}, // crosses first newline; ends at end of paragraph 1
		{End: len(blkSrc), PadStart: 4, PadEnd: 6},        // starts with '\n', visible starts on paragraph 2
	}
	whole := fs.LayoutRuns(blkSrc, blkRuns, st, LayoutOptions{Wrap: true})
	blks := fs.NewBlocks(blkSrc, blkRuns, st, LayoutOptions{Wrap: true})
	if blks.Paragraphs() != len(whole.Lines) {
		t.Fatalf("Blocks paragraphs=%d, whole lines=%d", blks.Paragraphs(), len(whole.Lines))
	}
	for k := 0; k < blks.Paragraphs(); k++ {
		p, _, _ := blks.Paragraph(k)
		ws := whole.AppendRunSegments(nil, k)
		bs := p.AppendRunSegments(nil, 0)
		if len(ws) != len(bs) {
			t.Fatalf("para %d seg count=%d, whole=%d", k, len(bs), len(ws))
		}
		for i := range ws {
			w, b := ws[i], bs[i]
			// Blocks.Paragraph(k) preserves single-paragraph D3483 isomorphism while
			// clipRunSlice keeps per-paragraph padded extents identical to whole LayoutRuns.
			if w.Run != b.Run || !approx(w.Left, b.Left, 0.01) || !approx(w.Right, b.Right, 0.01) ||
				b.OpenLeft || b.OpenRight {
				t.Errorf("para %d seg[%d] Blocks=%+v, whole=%+v", k, i, b, w)
			}
		}
	}
}

func TestRichBoxR1Regressions(t *testing.T) {
	st := Style{Size: 16}

	t.Run("BlocksCrossParagraphGraphemeAndUpdate", func(t *testing.T) {
		fs := newGoFS(t)
		// Run 1 starts with combining acute on paragraph 0's base 'a', so its
		// first own grapheme starts on paragraph 1 ("b").
		const src = "a\u0301\nb"
		runs := []Run{
			{End: 1},
			{End: len(src), PadStart: 8, PadEnd: 6},
		}
		whole := fs.LayoutRuns(src, runs, st, LayoutOptions{})
		blks := fs.NewBlocks(src, runs, st, LayoutOptions{})
		if blks.Paragraphs() != 2 || len(whole.Lines) != 2 {
			t.Fatalf("unexpected paragraphs/lines: blocks=%d whole=%d", blks.Paragraphs(), len(whole.Lines))
		}
		for pi := 0; pi < 2; pi++ {
			p, _, _ := blks.Paragraph(pi)
			ws := whole.AppendRunSegments(nil, pi)
			bs := p.AppendRunSegments(nil, 0)
			if len(ws) != len(bs) {
				t.Fatalf("para %d segs=%d, whole=%d", pi, len(bs), len(ws))
			}
			for i := range ws {
				if ws[i].Run != bs[i].Run || !approx(ws[i].Left, bs[i].Left, 0.01) || !approx(ws[i].Right, bs[i].Right, 0.01) {
					t.Errorf("para %d seg[%d] Blocks=%+v, whole=%+v", pi, i, bs[i], ws[i])
				}
			}
		}

		// Inserting text before "\nbar" must invalidate paragraph 1 ("bar") so it drops PadStart,
		// and deleting it back must restore PadStart cleanly.
		s1 := "\nbar"
		r1 := []Run{{End: len(s1), PadStart: 9, PadEnd: 5}}
		blksU := fs.NewBlocks(s1, r1, st, LayoutOptions{})
		s2 := "x\nbar"
		r2 := []Run{{End: len(s2), PadStart: 9, PadEnd: 5}}
		blksU.Update(s2, r2, 0, 0, 1)
		w2 := fs.LayoutRuns(s2, r2, st, LayoutOptions{})
		if blksU.Paragraphs() != 2 || len(w2.Lines) != 2 {
			t.Fatalf("after insert: blocks=%d whole=%d", blksU.Paragraphs(), len(w2.Lines))
		}
		pBar2, _, _ := blksU.Paragraph(1)
		bs2 := pBar2.AppendRunSegments(nil, 0)
		ws2 := w2.AppendRunSegments(nil, 1)
		if len(bs2) != 1 || len(ws2) != 1 || !approx(bs2[0].Right-bs2[0].Left, ws2[0].Right-ws2[0].Left, 0.01) {
			t.Fatalf("after insert para 1 mismatch: Blocks=%+v whole=%+v", bs2, ws2)
		}
		pPlain := fs.LayoutRuns("bar", []Run{{End: 3, PadStart: 0, PadEnd: 5}}, st, LayoutOptions{})
		if !approx(pBar2.Lines[0].Width, pPlain.Lines[0].Width, 0.01) {
			t.Errorf("para 1 retained PadStart after edit: width=%v, want unpadded-start %v", pBar2.Lines[0].Width, pPlain.Lines[0].Width)
		}

		blksU.Update(s1, r1, 0, 1, 0)
		w1 := fs.LayoutRuns(s1, r1, st, LayoutOptions{})
		pBar1, _, _ := blksU.Paragraph(1)
		bs1 := pBar1.AppendRunSegments(nil, 0)
		ws1 := w1.AppendRunSegments(nil, 1)
		if len(bs1) != 1 || len(ws1) != 1 || !approx(bs1[0].Right-bs1[0].Left, ws1[0].Right-ws1[0].Left, 0.01) {
			t.Fatalf("after delete para 1 mismatch: Blocks=%+v whole=%+v", bs1, ws1)
		}
	})

	t.Run("SingleRunTruncatedLineKeepsLaterLineClosed", func(t *testing.T) {
		fs := newGoFS(t)
		const s = "very long overflowing first line\nok"
		runs := []Run{{End: len(s), PadStart: 6, PadEnd: 8}}
		p := fs.LayoutRuns(s, runs, st, LayoutOptions{MaxWidth: 95, Wrap: false, Ellipsis: true, MaxLines: 0})
		if len(p.Lines) != 2 || !p.Truncated {
			t.Fatalf("expected 2 lines with line-0 truncation, got lines=%d truncated=%v", len(p.Lines), p.Truncated)
		}
		s0 := p.AppendRunSegments(nil, 0)
		s1 := p.AppendRunSegments(nil, 1)
		if len(s0) != 1 || s0[0].OpenLeft || !s0[0].OpenRight {
			t.Errorf("truncated line 0 segments = %+v, want open=(false, true)", s0)
		}
		if len(s1) != 1 || !s1[0].OpenLeft || s1[0].OpenRight {
			t.Errorf("complete line 1 segments = %+v, want open=(true, false) closed right", s1)
		}
	})

	t.Run("EllipsisOnlyFirstLineKeepsNextLineStartOpenAnd64_65HeadSlowPath", func(t *testing.T) {
		fs := newGoFS(t)
		// Single run where PadStart leaves zero room for 'W' on line 0 (pure ellipsis / empty line 0),
		// so complete line 1 ("ok") must still stay OpenLeft=true, OpenRight=false.
		const s = "W\nok"
		runs := []Run{{End: len(s), PadStart: 60, PadEnd: 8}}
		p := fs.LayoutRuns(s, runs, st, LayoutOptions{MaxWidth: 40, Wrap: false, Ellipsis: true})
		if len(p.Lines) != 2 || !p.Truncated || p.Lines[0].End != 0 {
			t.Fatalf("expected line-0 ellipsis-only cut with 2 lines, got truncated=%v lines=%+v", p.Truncated, p.Lines)
		}
		if !p.isRunHeadTruncated(0) || p.isRunTruncated(0) {
			t.Fatalf("run 0 truncation flags = (head=%v, tail=%v), want (true, false)", p.isRunHeadTruncated(0), p.isRunTruncated(0))
		}
		s1 := p.AppendRunSegments(nil, 1)
		if len(s1) != 1 || !s1[0].OpenLeft || s1[0].OpenRight {
			t.Errorf("line 1 after head-dropped ellipsis = %+v, want open=(true, false)", s1)
		}

		// Boundary 64 (truncHeadMask bit 63) vs 65 (truncSlow slice fallback).
		for _, n := range []int{64, 65} {
			var sb bytes.Buffer
			many := make([]Run, n)
			for i := 0; i < n-1; i++ {
				sb.WriteString("a")
				many[i] = Run{End: sb.Len()}
			}
			prefix := sb.String()
			prefixW := fs.LayoutRuns(prefix, many[:n-1], st, LayoutOptions{}).Lines[0].Width
			ellW := fs.Layout(ellipsisText, st, LayoutOptions{}).Lines[0].Width

			sb.WriteString("WWWW\nok")
			many[n-1] = Run{End: sb.Len(), PadStart: 40, PadEnd: 6}

			cutW := prefixW + ellW + 2 // fits prefix + "..." cleanly, leaving no room for run n-1's PadStart+'W'
			tp := fs.LayoutRuns(sb.String(), many, st, LayoutOptions{MaxWidth: cutW, Wrap: false, Ellipsis: true})
			if len(tp.Lines) != 2 || !tp.Truncated {
				t.Fatalf("n=%d unexpected layout: truncated=%v lines=%d", n, tp.Truncated, len(tp.Lines))
			}
			if !tp.isRunHeadTruncated(n-1) || tp.isRunTruncated(n-1) {
				t.Fatalf("n=%d run %d flags = (head=%v, tail=%v), want (true, false)",
					n, n-1, tp.isRunHeadTruncated(n-1), tp.isRunTruncated(n-1))
			}
			segs1 := tp.AppendRunSegments(nil, 1)
			if len(segs1) != 1 || segs1[0].Run != n-1 || !segs1[0].OpenLeft || segs1[0].OpenRight {
				t.Errorf("n=%d line 1 segs = %+v, want Run=%d open=(true, false)", n, segs1, n-1)
			}
			cp := cloneParagraph(tp, false, 0, n, 0, n)
			if !cp.isRunHeadTruncated(n-1) || cp.approxBytes() < tp.approxBytes() {
				t.Errorf("n=%d cloneParagraph lost truncation flags or shrunk approxBytes (%d vs %d)", n, cp.approxBytes(), tp.approxBytes())
			}
		}
	})

	t.Run("LigatureIntraClusterInterpolationExcludesOuterPad", func(t *testing.T) {
		// LTR 2-grapheme ligature "fi" (advance 10) with asymmetric outer pads (padL=8, padR=4).
		lLTR := &Line{
			Glyphs: []Glyph{{X: 8, Advance: 10, Cluster: 0}},
			End:    2,
			src:    "fi",
			extra: &lineExtra{glyphAdv: []lineGlyphAdv{
				{left: 0, right: 22, rawLeft: 8, rawRight: 18},
			}},
		}
		if got := lLTR.CaretX(0); !approx(got, 0, 1e-6) {
			t.Errorf("LTR lig CaretX(0) = %v, want 0", got)
		}
		if got := lLTR.CaretX(1); !approx(got, 13, 1e-6) {
			t.Errorf("LTR lig CaretX(1) = %v, want 8 + 10/2 = 13 (not (22)/2=11)", got)
		}
		if got := lLTR.CaretX(2); !approx(got, 22, 1e-6) {
			t.Errorf("LTR lig CaretX(2) = %v, want 22", got)
		}
		if got, want := lLTR.RangeExtents(0, 1), []Extent{{0, 13}}; len(got) != 1 || got[0] != want[0] {
			t.Errorf("LTR lig RangeExtents(0, 1) = %v, want %v", got, want)
		}
		if got, want := lLTR.RangeExtents(1, 2), []Extent{{13, 22}}; len(got) != 1 || got[0] != want[0] {
			t.Errorf("LTR lig RangeExtents(1, 2) = %v, want %v", got, want)
		}
		if idx, _ := lLTR.IndexAtX(2); idx != 0 {
			t.Errorf("LTR lig IndexAtX(2) in left pad = %d, want 0", idx)
		}
		if idx, _ := lLTR.IndexAtX(13.2); idx != 1 {
			t.Errorf("LTR lig IndexAtX(13.2) = %d, want 1", idx)
		}
		if idx, _ := lLTR.IndexAtX(20); idx != 2 {
			t.Errorf("LTR lig IndexAtX(20) in right pad = %d, want 2", idx)
		}

		// RTL 2-grapheme ligature (advance 12, padStart on right = 9, padEnd on left = 3 -> raw [3, 15], full [0, 24]).
		const rtlSrc = "لا"
		lRTL := &Line{
			Glyphs:      []Glyph{{X: 3, Advance: 12, rtl: true, Cluster: 0}},
			End:         len(rtlSrc),
			src:         rtlSrc,
			RightToLeft: true,
			extra: &lineExtra{glyphAdv: []lineGlyphAdv{
				{left: 0, right: 24, rawLeft: 3, rawRight: 15},
			}},
		}
		if got := lRTL.CaretX(0); !approx(got, 24, 1e-6) {
			t.Errorf("RTL lig CaretX(0) = %v, want 24", got)
		}
		if got := lRTL.CaretX(2); !approx(got, 9, 1e-6) {
			t.Errorf("RTL lig CaretX(2) = %v, want 15 - 12/2 = 9 (body midpoint)", got)
		}
		if got := lRTL.CaretX(len(rtlSrc)); !approx(got, 0, 1e-6) {
			t.Errorf("RTL lig CaretX(end) = %v, want 0", got)
		}
		if got, want := lRTL.RangeExtents(0, 2), []Extent{{9, 24}}; len(got) != 1 || got[0] != want[0] {
			t.Errorf("RTL lig RangeExtents(0, 2) = %v, want %v", got, want)
		}
		if got, want := lRTL.RangeExtents(2, len(rtlSrc)), []Extent{{0, 9}}; len(got) != 1 || got[0] != want[0] {
			t.Errorf("RTL lig RangeExtents(2, end) = %v, want %v", got, want)
		}

		// End-to-end layoutShaped -> layoutPaddedLine -> caretLine check for a 2-grapheme ligature.
		fs := newGoFS(t)
		ligRuns := []Run{{End: 2, PadStart: 8, PadEnd: 4}}
		baseSh := fs.shape("fi", nil, st)
		ligGlyph := baseSh.glyphs[0]
		ligGlyph.cluster = 0
		ligGlyph.pen = 0
		ligGlyph.adv = 10 * 64
		ligGlyph.run = 0
		sh := &shaped{
			src:     "fi",
			runes:   []rune{'f', 'i'},
			byteOff: []int{0, 1, 2},
			glyphs:  []sglyph{ligGlyph},
			gstart:  []int32{0, 1, 1},
			pos:     []int64{0, 0, 10 * 64},
			bound:   []bool{true, false, true},
			segs:    []lineSeg{{end: 2, contentEnd: 2}},
			primary: baseSh.primary,
			size:    baseSh.size,
			styles:  baseSh.styles,
		}
		sh.applyRunPads(ligRuns, []uint32{0, 0})
		lp := fs.layoutShaped(sh, st, LayoutOptions{})
		if len(lp.Lines) != 1 || len(lp.Lines[0].Glyphs) != 1 {
			t.Fatalf("unexpected ligature layout: %+v", lp.Lines)
		}
		ll := &lp.Lines[0]
		if got := ll.CaretX(1); !approx(got, 13, 1e-4) {
			t.Errorf("layoutPaddedLine lig CaretX(1) = %v, want 13 (padStart=8 + adv=10/2)", got)
		}
		if got, want := ll.RangeExtents(0, 1), []Extent{{0, 13}}; len(got) != 1 || !approx(got[0].Left, want[0].Left, 1e-4) || !approx(got[0].Right, want[0].Right, 1e-4) {
			t.Errorf("layoutPaddedLine lig RangeExtents(0, 1) = %v, want %v", got, want)
		}
		if idx, _ := ll.IndexAtX(2); idx != 0 {
			t.Errorf("layoutPaddedLine lig IndexAtX(2) = %d, want 0", idx)
		}
		if idx, _ := ll.IndexAtX(20); idx != 2 {
			t.Errorf("layoutPaddedLine lig IndexAtX(20) = %d, want 2", idx)
		}
	})

	t.Run("AppendRunSegmentsLinearAcrossManyLines", func(t *testing.T) {
		fs := newGoFS(t)
		const lineCount = 2000
		src := strings.Repeat("word\n", lineCount-1) + "end"
		runs := []Run{{End: len(src), PadStart: 4, PadEnd: 6}}
		p := fs.LayoutRuns(src, runs, st, LayoutOptions{})
		if len(p.Lines) != lineCount {
			t.Fatalf("lines = %d, want %d", len(p.Lines), lineCount)
		}
		var segs []RunSegment
		for i := range p.Lines {
			segs = p.AppendRunSegments(segs[:0], i)
			if len(segs) != 1 {
				t.Fatalf("line %d segs=%d, want 1", i, len(segs))
			}
			wantOpenL := i > 0
			wantOpenR := i < lineCount-1
			if segs[0].OpenLeft != wantOpenL || segs[0].OpenRight != wantOpenR {
				t.Fatalf("line %d open=(%v,%v), want (%v,%v)", i, segs[0].OpenLeft, segs[0].OpenRight, wantOpenL, wantOpenR)
			}
		}
	})

	t.Run("HangingSpaceDoesNotAllocateLineExtra", func(t *testing.T) {
		if got := unsafe.Sizeof(Line{}); got != 120 {
			t.Fatalf("sizeof(Line) = %d, want 120", got)
		}
		fs := newGoFS(t)
		const s = "alpha bravo   \ncharlie\t  "
		p := fs.Layout(s, st, LayoutOptions{MaxWidth: 80, Wrap: true})
		if len(p.Lines) < 2 {
			t.Fatalf("expected >= 2 wrapped lines, got %d", len(p.Lines))
		}
		foundHanging := false
		for i := range p.Lines {
			l := &p.Lines[i]
			if l.extra != nil {
				t.Errorf("line %d unexpectedly allocated lineExtra for unpadded wrapped text", i)
			}
			if l.hangingSpace {
				foundHanging = true
				if l.contentEnd() >= l.End {
					t.Errorf("line %d hangingSpace=true but contentEnd()=%d >= End=%d", i, l.contentEnd(), l.End)
				}
			}
		}
		if !foundHanging {
			t.Fatal("expected at least one wrapped line with hangingSpace")
		}
	})

	t.Run("ExtremePaddingClampPreservesMonotonicPositions", func(t *testing.T) {
		fs := newGoFS(t)
		const s = "abc def"
		huge := []Run{
			{End: 3, PadStart: float32(1 << 56), PadEnd: float32(1 << 56)},
			{End: len(s), PadStart: math.MaxFloat32, PadEnd: math.MaxFloat32},
		}
		clamped := []Run{
			{End: 3, PadStart: maxRunPadPx, PadEnd: maxRunPadPx},
			{End: len(s), PadStart: maxRunPadPx, PadEnd: maxRunPadPx},
		}
		if !bytes.Equal(encodeRuns(nil, huge), encodeRuns(nil, clamped)) {
			t.Fatal("encodeRuns did not clamp extreme padding consistently with maxRunPadPx")
		}
		p := fs.LayoutRuns(s, huge, st, LayoutOptions{})
		if len(p.Lines) != 1 || p.Lines[0].Width <= 0 || math.IsNaN(float64(p.Lines[0].Width)) || math.IsInf(float64(p.Lines[0].Width), 0) {
			t.Fatalf("unexpected layout for extreme padding: %+v", p.Lines)
		}
		prevPen := float32(-1)
		for i, g := range p.Lines[0].Glyphs {
			if g.X < prevPen || g.Advance < 0 {
				t.Fatalf("glyph %d non-monotonic/negative: X=%v prev=%v adv=%v", i, g.X, prevPen, g.Advance)
			}
			prevPen = g.X
		}
	})
}

func TestRichBoxR3Regressions(t *testing.T) {
	t.Run("RemapRunsRemapsTruncationMasksAndSlowSlice", func(t *testing.T) {
		p := &Paragraph{
			Lines: []Line{
				{
					Glyphs: []Glyph{
						{Run: 0, Cluster: 0, Advance: 8},
						{Run: 2, Cluster: 1, Advance: 8},
						{Run: 4, Cluster: 2, Advance: 8},
					},
					End: 3,
					src: "abc",
				},
			},
		}
		// Mark local run 2 head+tail truncated and base style 4 tail truncated.
		p.markRunTrunc(2, truncBitHead|truncBitTail, 5)
		p.markRunTrunc(4, truncBitTail, 5)
		// Shift runs by +62 (<64 -> >=64 crossing) and base 4 -> 70.
		remapRuns(p, 0, 4, 62, 70)
		if p.truncHeadMask != 0 || p.truncMask != 0 {
			t.Fatalf("expected inline masks cleared after shift >= 64, got head=%#x tail=%#x", p.truncHeadMask, p.truncMask)
		}
		if !p.isRunHeadTruncated(64) || !p.isRunTruncated(64) || p.Lines[0].Glyphs[1].Run != 64 {
			t.Fatalf("remapped run 64 wrong: head=%v tail=%v glyphRun=%d",
				p.isRunHeadTruncated(64), p.isRunTruncated(64), p.Lines[0].Glyphs[1].Run)
		}
		if !p.isRunTruncated(70) || p.Lines[0].Glyphs[2].Run != 70 {
			t.Fatalf("remapped base run 70 wrong: tail=%v glyphRun=%d", p.isRunTruncated(70), p.Lines[0].Glyphs[2].Run)
		}
		segs := p.AppendRunSegments(nil, 0)
		if len(segs) != 3 || !segs[1].OpenLeft || !segs[1].OpenRight || !segs[2].OpenRight {
			t.Fatalf("AppendRunSegments after remap >=64 = %+v", segs)
		}

		// Reverse shift (>=64 -> <64 crossing) and ensure truncSlow becomes nil cleanly.
		remapRuns(p, 62, 70, 0, 4)
		if p.truncSlow != nil {
			t.Fatalf("expected truncSlow nil after shifting all runs < 64, got %v", p.truncSlow)
		}
		if !p.isRunHeadTruncated(2) || !p.isRunTruncated(2) || !p.isRunTruncated(4) {
			t.Fatalf("reverse-remapped flags wrong: run2=(%v,%v) run4=%v",
				p.isRunHeadTruncated(2), p.isRunTruncated(2), p.isRunTruncated(4))
		}
		if p.isRunHeadTruncated(64) || p.isRunTruncated(64) {
			t.Fatal("stale bit remained at index 64 after reverse remap")
		}
	})

	t.Run("AppendLineRunSegmentsZeroAllocAndHangingSpaces", func(t *testing.T) {
		fs := newGoFS(t)
		st := Style{Size: 16}

		const src = "go click   \nnext"
		runs := []Run{
			{End: len("go ")},
			{End: len("go click   \n"), PadStart: 6, PadEnd: 8},
			{End: len(src)},
		}
		w := fs.Layout("go click", st, LayoutOptions{}).Lines[0].Width + 14
		p := fs.LayoutRuns(src, runs, st, LayoutOptions{MaxWidth: w, Wrap: true})
		if len(p.Lines) < 2 || !p.Lines[0].hangingSpace {
			t.Fatalf("expected hangingSpace on line 0, lines=%+v", p.Lines)
		}
		boxSegs := p.AppendRunSegments(nil, 0)
		hitSegs := p.AppendLineRunSegments(nil, 0, true)
		if len(boxSegs) != 2 || len(hitSegs) != 2 {
			t.Fatalf("unexpected segments: box=%+v hit=%+v", boxSegs, hitSegs)
		}
		if !(hitSegs[1].Right > boxSegs[1].Right) || hitSegs[1].Left != boxSegs[1].Left {
			t.Errorf("includeHanging=true should extend link segment past hanging spaces: hit=%+v box=%+v", hitSegs[1], boxSegs[1])
		}

		// 20 distinct runs (>16 inline meta cap) on a single line must allocate 0 with AppendLineRunSegments.
		var sb bytes.Buffer
		manyRuns := make([]Run, 20)
		for i := range manyRuns {
			sb.WriteByte('a')
			manyRuns[i] = Run{End: sb.Len(), PadStart: 2, PadEnd: 2}
		}
		mp := fs.LayoutRuns(sb.String(), manyRuns, st, LayoutOptions{})
		dst := make([]RunSegment, 0, 20)
		allocs := testing.AllocsPerRun(50, func() {
			dst = mp.AppendLineRunSegments(dst[:0], 0, true)
			if len(dst) != 20 {
				t.Fatalf("len=%d, want 20", len(dst))
			}
		})
		if allocs != 0 {
			t.Errorf("AppendLineRunSegments(>16 runs) allocs = %v, want 0", allocs)
		}
	})
}
