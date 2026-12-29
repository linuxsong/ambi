package win32

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func syncSimpleLines(store *uiaTextStore, rid int32, text string, meta uiaTextFieldMeta, anchor, caret int, lines []platform.TextLine) {
	store.SyncFocused(rid, platform.AccessibleText{
		ID: "f", Text: text, Anchor: anchor, Caret: caret, Lines: lines,
	}, meta)
}

func TestUIATextProvider5NodeMethods(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(false)
	meta.Geom = uiaTextGeomCtx{
		fieldRaw:     axplan.Rect{X: 10, Y: 20, W: 100, H: 40},
		hasFieldRaw:  true,
		clientBounds: uiaRectF{x: 110, y: 220, w: 100, h: 40},
		dx:           100,
		dy:           200,
	}
	text := "ab"
	syncSimpleLines(&store, 1, text, meta, 2, 0, []platform.TextLine{{
		Start: 0, End: 2, X: 10, Y: 20, Width: 40, Height: 20,
		Clusters: []int{1, 1}, ClusterX: []float32{10, 30}, ClusterWidth: []float32{20, 20},
	}})

	doc, hr := store.DocumentRange(1)
	if hr != hrUIASOK || doc.startU16 != 0 || doc.endU16 != 2 {
		t.Fatalf("DocumentRange = (%+v, %#x)", doc, hr)
	}
	caret, active, hr := store.CaretRange(1)
	if hr != hrUIASOK || !active || caret.startU16 != 0 || caret.endU16 != 0 {
		t.Fatalf("CaretRange = (%+v, %v, %#x)", caret, active, hr)
	}
	sels, hr := store.SelectionRanges(1)
	if hr != hrUIASOK || len(sels) != 1 || sels[0].startU16 != 0 || sels[0].endU16 != 2 {
		t.Fatalf("SelectionRanges = (%+v, %#x)", sels, hr)
	}
	vis, hr := store.VisibleRanges(1)
	if hr != hrUIASOK || len(vis) != 1 || vis[0].startU16 != 0 || vis[0].endU16 != 2 {
		t.Fatalf("VisibleRanges = (%+v, %#x)", vis, hr)
	}
	// Hit inside cluster 1 (client x = 30+100 = 130, y = 20+200 = 220).
	ptRange, found, hr := store.RangeFromClientPoint(1, 135, 225)
	if hr != hrUIASOK || !found || ptRange.startU16 != 1 || ptRange.endU16 != 1 {
		t.Fatalf("RangeFromClientPoint(hit) = (%+v, %v, %#x)", ptRange, found, hr)
	}
	// Gap below line within clientBounds picks nearest line; left/right edges map to ends.
	if rLeft, ok, _ := store.RangeFromClientPoint(1, 110, 255); !ok || rLeft.startU16 != 0 {
		t.Fatalf("RangeFromClientPoint(gap-left) = (%+v, %v)", rLeft, ok)
	}
	if rRight, ok, _ := store.RangeFromClientPoint(1, 200, 225); !ok || rRight.startU16 != 2 {
		t.Fatalf("RangeFromClientPoint(right) = (%+v, %v)", rRight, ok)
	}
	if _, ok, hr := store.RangeFromClientPoint(1, 5, 5); hr != hrUIASOK || ok {
		t.Fatalf("RangeFromClientPoint(outside) = (%v, %#x), want (false, S_OK)", ok, hr)
	}
	if _, _, hr := store.RangeFromClientPoint(1, math.NaN(), 225); hr != uiaEInvalidArg {
		t.Fatalf("RangeFromClientPoint(NaN) hr = %#x, want E_INVALIDARG", hr)
	}

	// RTL line left/right edges invert and gap click uses symmetric two-sided distance.
	syncSimpleLines(&store, 2, "ab", meta, -1, -1, []platform.TextLine{{
		Start: 0, End: 2, X: 10, Y: 20, Width: 40, Height: 20, RightToLeft: true,
		Clusters: []int{1, 1}, ClusterX: []float32{30, 10}, ClusterWidth: []float32{10, 10},
	}})
	if r, ok, _ := store.RangeFromClientPoint(2, 110, 225); !ok || r.startU16 != 1 {
		t.Fatalf("RTL left cluster hit = (%+v, %v)", r, ok)
	}
	if r, ok, _ := store.RangeFromClientPoint(2, 125, 225); !ok || r.startU16 != 1 {
		t.Fatalf("RTL gap click cx=125 = (%+v, %v), want 1", r, ok)
	}
	if r, ok, _ := store.RangeFromClientPoint(2, 200, 225); !ok || r.startU16 != 0 {
		t.Fatalf("RTL right edge = (%+v, %v), want 0", r, ok)
	}

	// Hard newline right-edge click stays before '\n' instead of jumping to line 2.
	syncSimpleLines(&store, 5, "abc\ndef", meta, -1, -1, []platform.TextLine{
		{Start: 0, End: 4, X: 10, Y: 20, Width: 80, Height: 20, Clusters: []int{1, 1, 1, 1}, ClusterX: []float32{10, 20, 30, 40}, ClusterWidth: []float32{10, 10, 10, 0}},
		{Start: 4, End: 7, X: 10, Y: 40, Width: 80, Height: 20, Clusters: []int{1, 1, 1}, ClusterX: []float32{10, 20, 30}, ClusterWidth: []float32{10, 10, 10}},
	})
	if r, ok, _ := store.RangeFromClientPoint(5, 200, 225); !ok || r.startU16 != 3 {
		t.Fatalf("hard newline right click = (%+v, %v), want 3", r, ok)
	}

	// Visible empty doc and visible rectless lexical lines return [0,0] on hit and full doc on VisibleRanges.
	store.SyncStatic(6, "", meta)
	if r, ok, hr := store.RangeFromClientPoint(6, 120, 225); hr != hrUIASOK || !ok || r.startU16 != 0 || r.endU16 != 0 {
		t.Fatalf("empty visible RangeFromClientPoint = (%+v, %v, %#x)", r, ok, hr)
	}
	syncSimpleLines(&store, 7, "ab", meta, -1, -1, []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1, 1}}})
	if vr, hr := store.VisibleRanges(7); hr != hrUIASOK || len(vr) != 1 || vr[0].startU16 != 0 || vr[0].endU16 != 2 {
		t.Fatalf("rectless lexical VisibleRanges = (%+v, %#x), want [0,2]", vr, hr)
	}
	if r, ok, hr := store.RangeFromClientPoint(7, 120, 225); hr != hrUIASOK || !ok || r.startU16 != 0 || r.endU16 != 0 {
		t.Fatalf("rectless lexical RangeFromClientPoint = (%+v, %v, %#x)", r, ok, hr)
	}

	// Missing fieldRaw fails closed on VisibleRanges even when lines are empty.
	noGeomMeta := meta
	noGeomMeta.Geom = uiaTextGeomCtx{}
	store.SyncStatic(8, "no-geom", noGeomMeta)
	if vr, hr := store.VisibleRanges(8); hr != hrUIASOK || len(vr) != 0 {
		t.Fatalf("no-hasFieldRaw VisibleRanges = (%+v, %#x), want nil", vr, hr)
	}

	// Unfocused field reports inactive caret and empty selection ranges.
	store.SyncUnfocused(3, platform.UnfocusedText{Text: "hi"}, meta)
	if _, act, hr := store.CaretRange(3); hr != hrUIASOK || act {
		t.Fatalf("unfocused CaretRange active=%v hr=%#x", act, hr)
	}
	if s, hr := store.SelectionRanges(3); hr != hrUIASOK || len(s) != 0 {
		t.Fatalf("unfocused SelectionRanges = (%+v, %#x)", s, hr)
	}

	// Clipped-out field returns empty VisibleRanges.
	invisMeta := meta
	invisMeta.Geom.clip = uiaClip{active: true}
	store.SyncStatic(4, "hidden", invisMeta)
	if vr, hr := store.VisibleRanges(4); hr != hrUIASOK || len(vr) != 0 {
		t.Fatalf("clipped VisibleRanges = (%+v, %#x)", vr, hr)
	}

	// Removed field returns ELEMENTNOTAVAILABLE across all 5 methods.
	store.Remove(1)
	if _, hr := store.DocumentRange(1); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed DocumentRange hr = %#x", hr)
	}
	if _, _, hr := store.CaretRange(1); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed CaretRange hr = %#x", hr)
	}
	if _, hr := store.SelectionRanges(1); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed SelectionRanges hr = %#x", hr)
	}
	if _, hr := store.VisibleRanges(1); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed VisibleRanges hr = %#x", hr)
	}
	if _, _, hr := store.RangeFromClientPoint(1, 120, 225); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed RangeFromClientPoint hr = %#x", hr)
	}
}

func TestUIATextRangeCompareEndpointsAndCrossField(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(false)
	store.SyncStatic(1, "hello", meta)
	store.SyncStatic(2, "hello", meta)
	a := uiaTextRangeState{fieldRID: 1, startU16: 1, endU16: 4, rev: 1}
	b := uiaTextRangeState{fieldRID: 1, startU16: 1, endU16: 4, rev: 1}
	c := uiaTextRangeState{fieldRID: 2, startU16: 1, endU16: 4, rev: 1}

	if eq, hr := store.Compare(a, b); hr != hrUIASOK || !eq {
		t.Fatalf("Compare equal = (%v, %#x)", eq, hr)
	}
	if eq, hr := store.Compare(a, c); hr != hrUIASOK || eq {
		t.Fatalf("Compare cross-field = (%v, %#x), want (false, S_OK)", eq, hr)
	}
	if _, hr := store.CompareEndpoints(a, uiaTextEndpointStart, c, uiaTextEndpointStart); hr != uiaEInvalidArg {
		t.Fatalf("CompareEndpoints cross-field hr = %#x, want E_INVALIDARG", hr)
	}
	if _, hr := store.CompareEndpoints(a, 99, b, uiaTextEndpointStart); hr != uiaEInvalidArg {
		t.Fatalf("CompareEndpoints invalid enum hr = %#x, want E_INVALIDARG", hr)
	}
	if cmp, hr := store.CompareEndpoints(a, uiaTextEndpointStart, b, uiaTextEndpointEnd); hr != hrUIASOK || cmp != -1 {
		t.Fatalf("CompareEndpoints Start vs End = (%d, %#x)", cmp, hr)
	}
	// MoveEndpointByRange crossing endpoints flattens to preserve start <= end.
	rSrc := uiaTextRangeState{fieldRID: 1, startU16: 0, endU16: 0, rev: 1}
	nd, hr := store.MoveEndpointByRange(a, uiaTextEndpointEnd, rSrc, uiaTextEndpointStart)
	if hr != hrUIASOK || nd.startU16 != 0 || nd.endU16 != 0 {
		t.Fatalf("MoveEndpointByRange cross-flatten = (%+v, %#x)", nd, hr)
	}
	if _, hr := store.MoveEndpointByRange(a, uiaTextEndpointStart, c, uiaTextEndpointStart); hr != uiaEInvalidArg {
		t.Fatalf("MoveEndpointByRange cross-field hr = %#x, want E_INVALIDARG", hr)
	}
	if _, hr := store.MoveEndpointByRange(a, 5, b, uiaTextEndpointStart); hr != uiaEInvalidArg {
		t.Fatalf("MoveEndpointByRange bad enum hr = %#x, want E_INVALIDARG", hr)
	}

	// Cross-revision Compare / CompareEndpoints / MoveEndpointByRange auto-remap stale ranges.
	store.SyncStatic(1, "xxhello", meta)
	st1, _ := store.Field(1)
	bFresh := uiaTextRangeState{fieldRID: 1, startU16: 3, endU16: 6, rev: st1.rev}
	if eq, hr := store.Compare(a, bFresh); hr != hrUIASOK || !eq {
		t.Fatalf("cross-rev Compare = (%v, %#x), want (true, S_OK)", eq, hr)
	}
	if cmp, hr := store.CompareEndpoints(a, uiaTextEndpointStart, bFresh, uiaTextEndpointStart); hr != hrUIASOK || cmp != 0 {
		t.Fatalf("cross-rev CompareEndpoints = (%d, %#x), want 0", cmp, hr)
	}
	srcFresh := uiaTextRangeState{fieldRID: 1, startU16: 2, endU16: 7, rev: st1.rev}
	if merged, hr := store.MoveEndpointByRange(a, uiaTextEndpointEnd, srcFresh, uiaTextEndpointEnd); hr != hrUIASOK || merged.startU16 != 3 || merged.endU16 != 7 || merged.rev != st1.rev {
		t.Fatalf("cross-rev MoveEndpointByRange = (%+v, %#x), want [3,7]@rev%d", merged, hr, st1.rev)
	}

	// L1 (ELEMENTNOTAVAILABLE) precedes L2 (invalid enum / cross-field).
	store.Remove(2)
	if _, hr := store.CompareEndpoints(a, 99, c, uiaTextEndpointStart); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed CompareEndpoints bad enum hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if _, hr := store.CompareEndpoints(a, uiaTextEndpointStart, c, uiaTextEndpointStart); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed CompareEndpoints cross-field hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if _, hr := store.MoveEndpointByRange(a, 99, c, uiaTextEndpointStart); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed MoveEndpointByRange bad enum hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
	if _, hr := store.MoveEndpointByRange(a, uiaTextEndpointStart, c, uiaTextEndpointStart); hr != hrUIAElementNotAvailable {
		t.Fatalf("removed MoveEndpointByRange cross-field hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
}

func TestUIATextRangeExpandAndMoveBoundaries(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(false)

	// 1. Trailing newline "a\n" (u16Len=2): Expand(Char/Word/Line/Para) at [2,2] stays [2,2].
	syncSimpleLines(&store, 1, "a\n", meta, -1, -1, []platform.TextLine{
		{Start: 0, End: 2, Clusters: []int{1, 1}},
		{Start: 2, End: 2},
	})
	endTrail := uiaTextRangeState{fieldRID: 1, startU16: 2, endU16: 2, rev: 1}
	for _, unit := range []int32{uiaTextUnitCharacter, uiaTextUnitWord, uiaTextUnitLine, uiaTextUnitParagraph} {
		got, hr := store.ExpandToEnclosingUnit(endTrail, unit)
		if hr != hrUIASOK || got.startU16 != 2 || got.endU16 != 2 {
			t.Fatalf("a\\n Expand(unit=%d) at [2,2] = (%+v, %#x), want [2,2]", unit, got, hr)
		}
	}
	// Degenerate Move(Line/Paragraph, +1/-1) round-trips trailing empty line.
	for _, unit := range []int32{uiaTextUnitLine, uiaTextUnitParagraph} {
		start0 := uiaTextRangeState{fieldRID: 1, startU16: 0, endU16: 0, rev: 1}
		atEnd, mv, hr := store.Move(start0, unit, 1)
		if hr != hrUIASOK || mv != 1 || atEnd.startU16 != 2 || atEnd.endU16 != 2 {
			t.Fatalf("a\\n Move(unit=%d,+1) = (%+v, mv=%d, %#x)", unit, atEnd, mv, hr)
		}
		back, mv, hr := store.Move(atEnd, unit, -1)
		if hr != hrUIASOK || mv != -1 || back.startU16 != 0 || back.endU16 != 0 {
			t.Fatalf("a\\n Move(unit=%d,-1) = (%+v, mv=%d, %#x)", unit, back, mv, hr)
		}
		if same, mv, hr := store.Move(atEnd, unit, 1); hr != hrUIASOK || mv != 0 || same != atEnd {
			t.Fatalf("a\\n Move(unit=%d,+1) at end = (%+v, mv=%d, %#x)", unit, same, mv, hr)
		}
	}
	// Non-degenerate [0,2] Move(Line, +1) must NOT collapse to [2,2]; rolls back with 0.
	nonDeg := uiaTextRangeState{fieldRID: 1, startU16: 0, endU16: 2, rev: 1}
	rb, mv, hr := store.Move(nonDeg, uiaTextUnitLine, 1)
	if hr != hrUIASOK || mv != 0 || rb.startU16 != 0 || rb.endU16 != 2 {
		t.Fatalf("non-deg a\\n Move(Line,+1) = (%+v, mv=%d, %#x), want rollback [0,2],0", rb, mv, hr)
	}

	// Non-empty end "abc" (u16Len=3): Char stays [3,3], Word/Line/Para back up to [0,3];
	// degenerate Move(Line) steps between line start and end cleanly.
	store.SyncStatic(2, "abc", meta)
	endNonEmpty := uiaTextRangeState{fieldRID: 2, startU16: 3, endU16: 3, rev: 1}
	startLine0 := uiaTextRangeState{fieldRID: 2, startU16: 0, endU16: 0, rev: 1}
	if g, mv, hr := store.Move(endNonEmpty, uiaTextUnitLine, -1); hr != hrUIASOK || mv != -1 || g.startU16 != 0 || g.endU16 != 0 {
		t.Fatalf("abc [3,3] Move(Line,-1) = (%+v, mv=%d, %#x), want [0,0],-1", g, mv, hr)
	}
	if g, mv, hr := store.Move(startLine0, uiaTextUnitLine, 1); hr != hrUIASOK || mv != 1 || g.startU16 != 3 || g.endU16 != 3 {
		t.Fatalf("abc [0,0] Move(Line,+1) = (%+v, mv=%d, %#x), want [3,3],+1", g, mv, hr)
	}
	if g, _ := store.ExpandToEnclosingUnit(endNonEmpty, uiaTextUnitCharacter); g.startU16 != 3 || g.endU16 != 3 {
		t.Fatalf("abc Expand(Char) at end = %+v, want [3,3]", g)
	}
	for _, unit := range []int32{uiaTextUnitWord, uiaTextUnitLine, uiaTextUnitParagraph} {
		if g, _ := store.ExpandToEnclosingUnit(endNonEmpty, unit); g.startU16 != 0 || g.endU16 != 3 {
			t.Fatalf("abc Expand(unit=%d) at end = %+v, want [0,3]", unit, g)
		}
	}
	// Move count==0 is a zero-side-effect no-op; Format/Page/Document return 0.
	rMid := uiaTextRangeState{fieldRID: 2, startU16: 1, endU16: 2, rev: 1}
	if g, mv, _ := store.Move(rMid, uiaTextUnitCharacter, 0); mv != 0 || g != rMid {
		t.Fatalf("Move(0) = (%+v, %d)", g, mv)
	}
	for _, unit := range []int32{uiaTextUnitFormat, uiaTextUnitPage, uiaTextUnitDocument} {
		if g, mv, _ := store.Move(rMid, unit, 1); mv != 0 || g != rMid {
			t.Fatalf("Move(unit=%d) = (%+v, %d), want 0", unit, g, mv)
		}
		if g, _ := store.ExpandToEnclosingUnit(rMid, unit); g.startU16 != 0 || g.endU16 != 3 {
			t.Fatalf("Expand(unit=%d) = %+v, want [0,3]", unit, g)
		}
	}
	// Non-degenerate [2,3] Move(Char, +1) rolls back atomically; Move(Char, -10) clamps safely.
	rLast := uiaTextRangeState{fieldRID: 2, startU16: 2, endU16: 3, rev: 1}
	if g, mv, _ := store.Move(rLast, uiaTextUnitCharacter, 1); mv != 0 || g != rLast {
		t.Fatalf("Move(Char,+1) at last char = (%+v, %d), want rollback [2,3],0", g, mv)
	}
	if g, mv, _ := store.Move(rLast, uiaTextUnitCharacter, math.MinInt32); mv != -2 || g.startU16 != 0 || g.endU16 != 1 {
		t.Fatalf("Move(Char,MinInt32) = (%+v, %d)", g, mv)
	}

	// 3. Middle blank line "a\n\nb" (u16Len=4): "\n" at [2,3] stands alone for Word/Line/Para.
	store.SyncStatic(3, "a\n\nb", meta)
	blankPos := uiaTextRangeState{fieldRID: 3, startU16: 2, endU16: 2, rev: 1}
	for _, unit := range []int32{uiaTextUnitWord, uiaTextUnitLine, uiaTextUnitParagraph} {
		if g, _ := store.ExpandToEnclosingUnit(blankPos, unit); g.startU16 != 2 || g.endU16 != 3 {
			t.Fatalf("blank Expand(unit=%d) = %+v, want [2,3]", unit, g)
		}
	}
	// MoveEndpointByUnit exact and partial unit steps + cross-flattening + overflow safety.
	store.SyncStatic(4, "hello world", meta)
	degMoveCases := []struct {
		pos   int
		count int32
		want  int
		mv    int32
	}{
		{4, -1, 0, -1},
		{8, -1, 6, -1},
		{6, 1, 11, 1},
		{11, 1, 11, 0},
		{11, -1, 6, -1},
	}
	for _, tc := range degMoveCases {
		r := uiaTextRangeState{fieldRID: 4, startU16: tc.pos, endU16: tc.pos, rev: 1}
		if g, mv, hr := store.Move(r, uiaTextUnitWord, tc.count); hr != hrUIASOK || mv != tc.mv || g.startU16 != tc.want || g.endU16 != tc.want {
			t.Fatalf("deg Move(Word,%d) at %d = (%+v, mv=%d, %#x), want %d,%d", tc.count, tc.pos, g, mv, hr, tc.want, tc.mv)
		}
	}
	// Soft-wrapped single hard paragraph splits Line but keeps Paragraph whole.
	syncSimpleLines(&store, 6, "hello world", meta, -1, -1, []platform.TextLine{
		{Start: 0, End: 6, Clusters: makeRuneClusters("hello ")},
		{Start: 6, End: 11, Clusters: makeRuneClusters("world")},
	})
	sw0 := uiaTextRangeState{fieldRID: 6, startU16: 2, endU16: 2, rev: 1}
	if g, _ := store.ExpandToEnclosingUnit(sw0, uiaTextUnitLine); g.startU16 != 0 || g.endU16 != 6 {
		t.Fatalf("soft-wrap Expand(Line) = %+v, want [0,6]", g)
	}
	if g, _ := store.ExpandToEnclosingUnit(sw0, uiaTextUnitParagraph); g.startU16 != 0 || g.endU16 != 11 {
		t.Fatalf("soft-wrap Expand(Paragraph) = %+v, want [0,11]", g)
	}
	if g, mv, _ := store.Move(uiaTextRangeState{fieldRID: 6, startU16: 0, endU16: 6, rev: 1}, uiaTextUnitLine, 1); mv != 1 || g.startU16 != 6 || g.endU16 != 11 {
		t.Fatalf("soft-wrap non-deg Move(Line,+1) = (%+v, %d), want [6,11],1", g, mv)
	}
	rWord := uiaTextRangeState{fieldRID: 4, startU16: 0, endU16: 2, rev: 1}
	if g, mv, hr := store.MoveEndpointByUnit(rWord, uiaTextEndpointEnd, uiaTextUnitWord, 1); hr != hrUIASOK || mv != 1 || g.endU16 != 6 {
		t.Fatalf("partial MoveEndpointByUnit(End,Word,+1) = (%+v, mv=%d, %#x)", g, mv, hr)
	}
	if g, mv, hr := store.MoveEndpointByUnit(rWord, uiaTextEndpointStart, uiaTextUnitWord, 1); hr != hrUIASOK || mv != 1 || g.startU16 != 6 || g.endU16 != 6 {
		t.Fatalf("cross-flatten MoveEndpointByUnit(Start,Word,+1) = (%+v, mv=%d, %#x)", g, mv, hr)
	}
	rEnd11 := uiaTextRangeState{fieldRID: 4, startU16: 11, endU16: 11, rev: 1}
	if g, mv, _ := store.MoveEndpointByUnit(rEnd11, uiaTextEndpointStart, uiaTextUnitWord, math.MinInt32); mv != -2 || g.startU16 != 0 {
		t.Fatalf("MoveEndpointByUnit(MinInt32) = (%+v, mv=%d)", g, mv)
	}
	if _, hr := store.ExpandToEnclosingUnit(rWord, 99); hr != uiaEInvalidArg {
		t.Fatalf("bad Expand unit hr = %#x", hr)
	}
	if _, _, hr := store.Move(rWord, 99, 1); hr != uiaEInvalidArg {
		t.Fatalf("bad Move unit hr = %#x", hr)
	}
	if _, _, hr := store.MoveEndpointByUnit(rWord, 9, uiaTextUnitWord, 1); hr != uiaEInvalidArg {
		t.Fatalf("bad MoveEndpointByUnit endpoint hr = %#x", hr)
	}

	// 4. Secure field collapses Word/Line/Paragraph/Format/Page/Document to [0, maskedLen].
	pwMeta := testFieldMeta(true)
	syncSimpleLines(&store, 5, "alpha beta", pwMeta, 0, 0, []platform.TextLine{{
		Start: 0, End: 10, Clusters: makeRuneClusters("alpha beta"), WordStarts: []int{0, 6},
	}})
	pwPos := uiaTextRangeState{fieldRID: 5, startU16: 2, endU16: 2, rev: 1}
	if g, _ := store.ExpandToEnclosingUnit(pwPos, uiaTextUnitCharacter); g.startU16 != 2 || g.endU16 != 3 {
		t.Fatalf("secure Expand(Char) = %+v, want [2,3]", g)
	}
	for _, unit := range []int32{uiaTextUnitWord, uiaTextUnitLine, uiaTextUnitParagraph, uiaTextUnitDocument} {
		if g, _ := store.ExpandToEnclosingUnit(pwPos, unit); g.startU16 != 0 || g.endU16 != 10 {
			t.Fatalf("secure Expand(unit=%d) = %+v, want [0,10]", unit, g)
		}
		if g, mv, _ := store.Move(pwPos, unit, 1); mv != 0 || g != pwPos {
			t.Fatalf("secure Move(unit=%d) = (%+v, %d), want 0", unit, g, mv)
		}
	}
}

func TestUIATextFindTextUnicodeIgnoreCaseAndSecure(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(false)
	// Turkish dotted capital I (U+0130) expands under strings.ToLower to 2 code units;
	// rune-level SimpleFold must preserve exact original UTF-16 offsets before the emoji pair.
	text := "\u0130a\U0001F600bA\U0001F600"
	store.SyncStatic(1, text, meta)
	doc, _ := store.DocumentRange(1)

	if _, _, hr := store.FindText(doc, "", false, true); hr != uiaEInvalidArg {
		t.Fatalf("FindText empty hr = %#x, want E_INVALIDARG", hr)
	}
	deg := uiaTextRangeState{fieldRID: 1, startU16: 1, endU16: 1, rev: 1}
	if _, found, hr := store.FindText(deg, "a", false, true); hr != hrUIASOK || found {
		t.Fatalf("FindText degenerate = (%v, %#x)", found, hr)
	}
	fwd, found, hr := store.FindText(doc, "A\U0001F600", false, true)
	if hr != hrUIASOK || !found || fwd.startU16 != 1 || fwd.endU16 != 4 {
		t.Fatalf("FindText(fwd ignoreCase) = (%+v, %v, %#x), want [1,4]", fwd, found, hr)
	}
	bwd, found, hr := store.FindText(doc, "a\U0001F600", true, true)
	if hr != hrUIASOK || !found || bwd.startU16 != 5 || bwd.endU16 != 8 {
		t.Fatalf("FindText(bwd ignoreCase) = (%+v, %v, %#x), want [5,8]", bwd, found, hr)
	}
	// Non-ASCII SimpleFold (Greek sigma variants).
	store.SyncStatic(2, "αβς", meta)
	doc2, _ := store.DocumentRange(2)
	if m, ok, _ := store.FindText(doc2, "Σ", false, true); !ok || m.startU16 != 2 || m.endU16 != 3 {
		t.Fatalf("SimpleFold Greek sigma = (%+v, %v)", m, ok)
	}
	// Overlapping backward match.
	store.SyncStatic(3, "aaa", meta)
	doc3, _ := store.DocumentRange(3)
	if m, ok, _ := store.FindText(doc3, "aa", true, false); !ok || m.startU16 != 1 || m.endU16 != 3 {
		t.Fatalf("overlapping backward match = (%+v, %v), want [1,3]", m, ok)
	}
	// Secure field only matches bullet runs and exposes zero plaintext oracle.
	pwMeta := testFieldMeta(true)
	syncSimpleLines(&store, 4, "secret", pwMeta, 0, 6, []platform.TextLine{{
		Start: 0, End: 6, Clusters: makeRuneClusters("secret"),
	}})
	pwDoc, _ := store.DocumentRange(4)
	if _, ok, hr := store.FindText(pwDoc, "sec", false, true); hr != hrUIASOK || ok {
		t.Fatalf("secure FindText plaintext leaked: (%v, %#x)", ok, hr)
	}
	if _, ok, hr := store.FindText(pwDoc, "••s", false, false); hr != hrUIASOK || ok {
		t.Fatalf("secure FindText mixed leaked: (%v, %#x)", ok, hr)
	}
	if m, ok, _ := store.FindText(pwDoc, "••", false, false); !ok || m.startU16 != 0 || m.endU16 != 2 {
		t.Fatalf("secure FindText bullets fwd = (%+v, %v)", m, ok)
	}
	if m, ok, _ := store.FindText(pwDoc, "••", true, false); !ok || m.startU16 != 4 || m.endU16 != 6 {
		t.Fatalf("secure FindText bullets bwd = (%+v, %v)", m, ok)
	}

	// Multi-codepoint ZWJ cluster rejects sub-codepoint matches and matches the whole cluster.
	zwj := "👨\u200d👩\u200d👧\u200d👦"
	zwjText := zwj + "x"
	syncSimpleLines(&store, 5, zwjText, meta, -1, -1, []platform.TextLine{{
		Start: 0, End: len(zwjText), Clusters: []int{len(zwj), 1},
	}})
	zwjDoc, _ := store.DocumentRange(5)
	if _, ok, hr := store.FindText(zwjDoc, "👨", false, false); hr != hrUIASOK || ok {
		t.Fatalf("FindText split ZWJ cluster: (%v, %#x)", ok, hr)
	}
	if m, ok, hr := store.FindText(zwjDoc, zwj, false, false); hr != hrUIASOK || !ok || m.startU16 != 0 || m.endU16 != 11 {
		t.Fatalf("FindText whole ZWJ cluster = (%+v, %v, %#x), want [0,11]", m, ok, hr)
	}
}

func TestUIATextAttributesGetTextRectsPlanSelectAndStubs(t *testing.T) {
	store := newUIATextStore()
	// Secure=true with ReadOnly=false MUST report IsReadOnly == FALSE.
	pwMeta := testFieldMeta(true)
	pwMeta.ReadOnly = false
	syncSimpleLines(&store, 1, "pw", pwMeta, 0, 2, []platform.TextLine{{
		Start: 0, End: 2, X: 10, Y: 20, Width: 20, Height: 20,
		Clusters: []int{1, 1}, ClusterX: []float32{10, 20}, ClusterWidth: []float32{10, 10},
	}})
	pwDoc, _ := store.DocumentRange(1)
	if val, sup, hr := store.GetAttributeValue(pwDoc, uiaTextAttrIsReadOnly); hr != hrUIASOK || !sup || val.kind != uiaPropBool || val.b {
		t.Fatalf("secure IsReadOnly = (%+v, sup=%v, %#x), want false", val, sup, hr)
	}
	if val, sup, _ := store.GetAttributeValue(pwDoc, uiaTextAttrIsHidden); !sup || val.kind != uiaPropBool || val.b {
		t.Fatalf("IsHidden = (%+v, sup=%v), want false", val, sup)
	}
	if _, sup, _ := store.GetAttributeValue(pwDoc, uiaTextAttrCaretPosition); sup {
		t.Fatal("non-degenerate CaretPosition should be unsupported")
	}
	if _, sup, _ := store.GetAttributeValue(pwDoc, 49999); sup {
		t.Fatal("unknown attribute should be unsupported")
	}
	// GetText on secure returns bullets and respects maxLength.
	if s, hr := store.GetText(pwDoc, 1); hr != hrUIASOK || s != uiaPasswordBullet {
		t.Fatalf("secure GetText(1) = (%q, %#x)", s, hr)
	}
	if _, hr := store.GetText(pwDoc, -2); hr != uiaEInvalidArg {
		t.Fatalf("GetText(-2) hr = %#x, want E_INVALIDARG", hr)
	}
	// PlanSelect on secure emits DocHash/OrigByteLen with zero plaintext.
	plan, hr := store.PlanSelect(uiaTextRangeState{fieldRID: 1, startU16: 0, endU16: 1, rev: 1})
	if hr != hrUIASOK || !plan.Secure || plan.DocText != "" || plan.StartByte != 0 || plan.EndByte != 1 {
		t.Fatalf("secure PlanSelect = (%+v, %#x)", plan, hr)
	}
	if !uiaMatchesTextDocument(platform.TextState{Text: "pw"}, plan) || uiaMatchesTextDocument(platform.TextState{Text: "px"}, plan) {
		t.Fatal("secure TOCTOU hash check failed")
	}

	// CaretPosition + FindAttribute + GetText surrogate truncation on plain multiline text.
	meta := testFieldMeta(false)
	meta.ReadOnly = true
	syncSimpleLines(&store, 2, "ab\n\nc😀", meta, 0, 0, []platform.TextLine{
		{Start: 0, End: 3, X: 10, Y: 20, Width: 30, Height: 20, Clusters: []int{1, 1, 1}, ClusterX: []float32{10, 20, 30}, ClusterWidth: []float32{10, 10, 0}},
		{Start: 3, End: 4, X: 10, Y: 40, Width: 10, Height: 20, Clusters: []int{1}},
		{Start: 4, End: 9, X: 10, Y: 60, Width: 30, Height: 20, Clusters: []int{1, 4}, ClusterX: []float32{10, 20}, ClusterWidth: []float32{10, 20}},
	})
	cpCases := []struct {
		pos  int
		want int32
	}{
		{0, uiaCaretPositionBeginningOfLine},
		{1, uiaCaretPositionUnknown},
		{2, uiaCaretPositionEndOfLine},
		{3, uiaCaretPositionBeginningOfLine},
		{4, uiaCaretPositionBeginningOfLine},
		{7, uiaCaretPositionEndOfLine},
	}
	for _, tc := range cpCases {
		val, sup, hr := store.GetAttributeValue(uiaTextRangeState{fieldRID: 2, startU16: tc.pos, endU16: tc.pos, rev: 1}, uiaTextAttrCaretPosition)
		if hr != hrUIASOK || !sup || val.i4 != tc.want {
			t.Fatalf("CaretPosition(%d) = (%+v, sup=%v, %#x), want %d", tc.pos, val, sup, hr, tc.want)
		}
	}
	doc2, _ := store.DocumentRange(2)
	if m, ok, _ := store.FindAttribute(doc2, uiaTextAttrIsReadOnly, uiaBoolProp(true), false); !ok || m != doc2 {
		t.Fatalf("FindAttribute(IsReadOnly=true) = (%+v, %v)", m, ok)
	}
	if _, ok, _ := store.FindAttribute(doc2, uiaTextAttrIsHidden, uiaBoolProp(false), false); !ok {
		t.Fatal("FindAttribute(IsHidden=false) missed")
	}
	// Truncating "c😀" (3 UTF-16 units) to maxLength=2 stops before the surrogate pair.
	emojiRange := uiaTextRangeState{fieldRID: 2, startU16: 4, endU16: 7, rev: 1}
	if s, hr := store.GetText(emojiRange, 2); hr != hrUIASOK || s != "c" {
		t.Fatalf("GetText surrogate truncate = (%q, %#x), want \"c\"", s, hr)
	}
	// Multi-line GetBoundingClientRects merges clusters per visible line.
	rects, hr := store.GetBoundingClientRects(doc2)
	if hr != hrUIASOK || len(rects) != 3 {
		t.Fatalf("GetBoundingClientRects = (%+v, %#x), want 3 rects", rects, hr)
	}
	// Degenerate range returns empty rects.
	if r, hr := store.GetBoundingClientRects(uiaTextRangeState{fieldRID: 2, startU16: 1, endU16: 1, rev: 1}); hr != hrUIASOK || len(r) != 0 {
		t.Fatalf("degenerate rects = (%+v, %#x)", r, hr)
	}

	// EnclosingElement + Add/Remove/ScrollIntoView/GetChildren + PlanSelect L1/L3/L4.
	if rid, hr := store.GetEnclosingElement(doc2); hr != hrUIASOK || rid != 2 {
		t.Fatalf("GetEnclosingElement = (%d, %#x)", rid, hr)
	}
	if hr := store.AddToSelection(doc2); hr != uiaEInvalidOperation {
		t.Fatalf("AddToSelection hr = %#x", hr)
	}
	if hr := store.RemoveFromSelection(doc2); hr != uiaEInvalidOperation {
		t.Fatalf("RemoveFromSelection hr = %#x", hr)
	}
	if hr := store.ScrollIntoView(doc2, true); hr != uiaEInvalidOperation {
		t.Fatalf("ScrollIntoView hr = %#x", hr)
	}
	if kids, hr := store.GetChildren(doc2); hr != hrUIASOK || len(kids) != 0 {
		t.Fatalf("GetChildren = (%+v, %#x)", kids, hr)
	}

	disMeta := testFieldMeta(false)
	disMeta.Disabled = true
	store.SyncFocused(3, platform.AccessibleText{ID: "d", Text: "x", Anchor: 0, Caret: 1, Lines: []platform.TextLine{{Start: 0, End: 1, Clusters: []int{1}}}}, disMeta)
	if _, hr := store.PlanSelect(uiaTextRangeState{fieldRID: 3, startU16: 0, endU16: 1, rev: 1}); hr != hrUIAElementNotEnabled {
		t.Fatalf("disabled PlanSelect hr = %#x, want ELEMENTNOTENABLED", hr)
	}
	busyMeta := testFieldMeta(false)
	busyMeta.Busy = true
	store.SyncFocused(4, platform.AccessibleText{ID: "b", Text: "x", Anchor: 0, Caret: 1, Lines: []platform.TextLine{{Start: 0, End: 1, Clusters: []int{1}}}}, busyMeta)
	if _, hr := store.PlanSelect(uiaTextRangeState{fieldRID: 4, startU16: 0, endU16: 1, rev: 1}); hr != uiaEInvalidOperation {
		t.Fatalf("busy PlanSelect hr = %#x, want INVALIDOPERATION", hr)
	}
	plainPlan, hr := store.PlanSelect(uiaTextRangeState{fieldRID: 2, startU16: 4, endU16: 7, rev: 1})
	if hr != hrUIASOK || plainPlan.StartByte != 4 || plainPlan.EndByte != 9 || !uiaMatchesTextDocument(platform.TextState{Text: "ab\n\nc😀"}, plainPlan) {
		t.Fatalf("plain PlanSelect = (%+v, %#x)", plainPlan, hr)
	}
	store.Clear()
	if _, hr := store.PlanSelect(doc2); hr != hrUIAElementNotAvailable {
		t.Fatalf("cleared PlanSelect hr = %#x, want ELEMENTNOTAVAILABLE", hr)
	}
}
