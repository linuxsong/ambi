package win32

import (
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

func testFieldMeta(secure bool) uiaTextFieldMeta {
	return uiaTextFieldMeta{
		Secure:        secure,
		CanSelectText: true,
		Geom: uiaTextGeomCtx{
			fieldRaw:     axplan.Rect{X: 10, Y: 20, W: 200, H: 100},
			hasFieldRaw:  true,
			clientBounds: uiaRectF{x: 10, y: 20, w: 200, h: 100},
		},
	}
}

func makeRuneClusters(s string) []int {
	var out []int
	for _, r := range s {
		out = append(out, utf8.RuneLen(r))
	}
	return out
}

func TestUIATextUTF16CheckpointsAndBoundaries(t *testing.T) {
	// Include ASCII, CJK (3B UTF-8 / 1 UTF-16), and BMP-outside emoji (4B UTF-8 / 2 UTF-16)
	// spanning multiple checkpointStride (64 rune) blocks.
	var b strings.Builder
	for i := range 90 {
		switch i % 3 {
		case 0:
			b.WriteByte('a')
		case 1:
			b.WriteString("中")
		default:
			b.WriteString("😀")
		}
	}
	text := b.String()
	store := newUIATextStore()
	store.SyncStatic(1, text, testFieldMeta(false))
	st, ok := store.Field(1)
	if !ok {
		t.Fatal("missing field")
	}
	snap := st.snap
	// 30 * (1 + 1 + 2) = 120 UTF-16 code units.
	if snap.u16Len != 120 {
		t.Fatalf("u16Len = %d, want 120", snap.u16Len)
	}
	if len(snap.checkpoints) < 2 {
		t.Fatalf("checkpoints = %d, want >= 2", len(snap.checkpoints))
	}
	// Verify every rune boundary round-trips cleanly.
	curU16 := 0
	for byteOff, r := range text {
		if got := snap.byteToU16(byteOff); got != curU16 {
			t.Fatalf("byteToU16(%d) = %d, want %d", byteOff, got, curU16)
		}
		if got := snap.u16ToByte(curU16); got != byteOff {
			t.Fatalf("u16ToByte(%d) = %d, want %d", curU16, got, byteOff)
		}
		if r > 0xFFFF {
			// Mid-surrogate offset must not split the surrogate pair.
			mid := curU16 + 1
			if got := snap.u16ToByte(mid); got != byteOff {
				t.Fatalf("u16ToByte(mid-surrogate %d) = %d, want %d", mid, got, byteOff)
			}
			if got := snap.alignDownU16(mid); got != curU16 {
				t.Fatalf("alignDownU16(%d) = %d, want %d", mid, got, curU16)
			}
			if got := snap.alignUpU16(mid); got != curU16+2 {
				t.Fatalf("alignUpU16(%d) = %d, want %d", mid, got, curU16+2)
			}
			if snap.isClusterBoundary(mid) {
				t.Fatalf("mid-surrogate %d reported as cluster boundary", mid)
			}
		}
		curU16 += uiaRuneUTF16Len(r)
	}
	if got := snap.byteToU16(len(text)); got != snap.u16Len {
		t.Fatalf("byteToU16(len) = %d, want %d", got, snap.u16Len)
	}
	if got := snap.u16ToByte(snap.u16Len); got != len(text) {
		t.Fatalf("u16ToByte(u16Len) = %d, want %d", got, len(text))
	}
	// Mid-UTF-8 byte offset aligns back to the rune start.
	if got := snap.byteToU16(2); got != 1 {
		t.Fatalf("byteToU16(mid UTF-8 2) = %d, want 1", got)
	}
}

func TestUIATextDeepCopyZeroLiveSourceAndInvalidFallback(t *testing.T) {
	zwj := "👨\u200d👩\u200d👧\u200d👦"
	text := zwj + "x"
	clusters := []int{len(zwj), 1}
	words := []int{0, 1}
	cx := []float32{10, 30}
	cw := []float32{20, 8}
	calls := 0
	src := &platform.TextLineSource{
		Count: 1,
		At: func(i int) platform.TextLine {
			calls++
			return platform.TextLine{
				Start: 0, End: len(text),
				X: 10, Y: 20, Width: 80, Height: 20,
				Clusters: clusters, WordStarts: words,
				ClusterX: cx, ClusterWidth: cw,
			}
		},
	}
	store := newUIATextStore()
	store.SyncFocused(1, platform.AccessibleText{
		ID: "f1", Text: text, Anchor: 0, Caret: len(zwj), Source: src,
	}, testFieldMeta(false))
	if calls != 1 {
		t.Fatalf("Source.At calls after sync = %d, want 1", calls)
	}
	// Mutate caller slices after sync; immutable snapshot must remain intact.
	clusters[0] = 1
	words[1] = 0
	cx[0] = 999
	cw[0] = 999

	st, _ := store.Field(1)
	if !st.snap.hasCustomClusters || st.snap.u16Len != 12 {
		t.Fatalf("unexpected snapshot: hasCustom=%v u16Len=%d", st.snap.hasCustomClusters, st.snap.u16Len)
	}
	if st.snap.isClusterBoundary(5) || !st.snap.isClusterBoundary(11) {
		t.Fatal("ZWJ cluster boundaries were corrupted")
	}
	doc, _ := store.DocumentRange(1)
	rects, _ := store.GetBoundingClientRects(doc)
	if len(rects) != 1 || rects[0].x != 10 || rects[0].w != 28 {
		t.Fatalf("rects mutated by caller slice: %+v", rects)
	}
	if calls != 1 {
		t.Fatalf("Source.At called during read: %d", calls)
	}

	// Unfocused sync also deep-copies and forwards UnfocusedPrev without retaining Source on snap.
	ufCalls := 0
	ufSrc := &platform.TextLineSource{
		Count: 1,
		At: func(int) platform.TextLine {
			ufCalls++
			return platform.TextLine{
				Start: 0, End: 2, X: 10, Y: 20, Width: 20, Height: 18,
				Clusters: []int{1, 1},
			}
		},
	}
	ufRead := platform.UnfocusedText{Text: "hi", Source: ufSrc, Layout: "layout-1"}
	store.SyncUnfocused(2, ufRead, testFieldMeta(false))
	if ufCalls != 1 {
		t.Fatalf("unfocused Source.At calls = %d, want 1", ufCalls)
	}
	if got := store.UnfocusedPrev(2); got.Layout != "layout-1" {
		t.Fatalf("UnfocusedPrev.Layout = %v, want layout-1", got.Layout)
	}
	doc2, _ := store.DocumentRange(2)
	if s, hr := store.GetText(doc2, -1); hr != hrUIASOK || s != "hi" {
		t.Fatalf("unfocused GetText = (%q, %#x)", s, hr)
	}
	if ufCalls != 1 {
		t.Fatalf("unfocused Source.At called on read: %d", ufCalls)
	}

	// Invalid line metadata must fall back to static view safely.
	invalidCases := []struct {
		name string
		at   platform.AccessibleText
	}{
		{"nil_source_at", platform.AccessibleText{Text: "ab", Source: &platform.TextLineSource{Count: 1}}},
		{"neg_source_count", platform.AccessibleText{Text: "ab", Source: &platform.TextLineSource{Count: -1}}},
		{"too_many_lines", platform.AccessibleText{Text: "a", Lines: make([]platform.TextLine, 3)}},
		{"zero_lines_nonempty", platform.AccessibleText{Text: "ab"}},
		{"non_contiguous_start", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 1, End: 2, Clusters: []int{1}}}}},
		{"non_empty_middle_empty", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 0, End: 0}, {Start: 0, End: 2, Clusters: []int{1, 1}}}}},
		{"bad_utf8_line_end", platform.AccessibleText{Text: "中", Lines: []platform.TextLine{{Start: 0, End: 1, Clusters: []int{1}}}}},
		{"bad_cluster_sum", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1}}}}},
		{"bad_cluster_utf8", platform.AccessibleText{Text: "中", Lines: []platform.TextLine{{Start: 0, End: 3, Clusters: []int{1, 2}}}}},
		{"unsorted_wordstarts", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1, 1}, WordStarts: []int{1, 0}}}}},
		{"oob_wordstarts", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1, 1}, WordStarts: []int{2}}}}},
		{"short_total_end", platform.AccessibleText{Text: "ab", Lines: []platform.TextLine{{Start: 0, End: 1, Clusters: []int{1}}}}},
		{"invalid_utf8_text", platform.AccessibleText{Text: "\xff\xfe", Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1, 1}}}}},
	}
	for i, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			rid := int32(100 + i)
			store.SyncFocused(rid, tc.at, testFieldMeta(false))
			fst, ok := store.Field(rid)
			if !ok {
				t.Fatal("missing fallback field")
			}
			if fst.snap.lines != nil || fst.snap.hasCustomClusters {
				t.Fatalf("expected static fallback, got lines=%d custom=%v", len(fst.snap.lines), fst.snap.hasCustomClusters)
			}
		})
	}
}

func TestUIATextSecureZeroPlaintextAndNoWordOracle(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(true)
	secret := "Top Secret Pass"

	// First sync unfocused secure: must ignore Text/Source/Layout and only use MaskedLength.
	called := 0
	store.SyncUnfocused(10, platform.UnfocusedText{
		Text:         secret,
		MaskedLength: 5,
		Layout:       "must-drop",
		Source: &platform.TextLineSource{
			Count: 1,
			At:    func(int) platform.TextLine { called++; return platform.TextLine{} },
		},
	}, meta)
	if called != 0 {
		t.Fatalf("unfocused secure called Source.At %d times", called)
	}
	st, _ := store.Field(10)
	if st.snap.text != "" || st.snap.u16Len != 5 || st.snap.wordStartsU16 != nil || st.snap.hasDocHash {
		t.Fatalf("unfocused secure leak/mismatch: text=%q len=%d ws=%v hash=%v", st.snap.text, st.snap.u16Len, st.snap.wordStartsU16, st.snap.hasDocHash)
	}
	if prev := store.UnfocusedPrev(10); prev.Text != "" || prev.Source != nil || prev.Layout != nil || prev.MaskedLength != 5 {
		t.Fatalf("unfocused secure retained unsafe prev: %+v", prev)
	}

	// Transition unfocused(5) -> focused(5): same maskedLen without previous docHash must not report TextChanged.
	s5 := "abcde"
	d := store.SyncFocused(10, platform.AccessibleText{
		ID: "pw", Text: s5, Anchor: 1, Caret: 3,
		Lines: []platform.TextLine{{
			Start: 0, End: len(s5), X: 10, Y: 20, Width: 50, Height: 20,
			Clusters:   makeRuneClusters(s5),
			WordStarts: []int{99, -1}, // deliberately invalid; secure must ignore completely
		}},
	}, meta)
	if d.TextChanged || !d.SelectionChanged {
		t.Fatalf("unfocused(5)->focused(5) delta = %+v, want TextChanged=false SelectionChanged=true", d)
	}
	st, _ = store.Field(10)
	if st.snap.text != "" || st.snap.wordStartsU16 != nil || st.snap.hasTrailingEmptyLine || !st.snap.hasDocHash {
		t.Fatalf("focused secure snapshot violated invariants: text=%q ws=%v trail=%v hash=%v",
			st.snap.text, st.snap.wordStartsU16, st.snap.hasTrailingEmptyLine, st.snap.hasDocHash)
	}
	rev1 := st.rev

	// Identical maskedLen and identical content: no rev bump, no TextChanged.
	d = store.SyncFocused(10, platform.AccessibleText{
		ID: "pw", Text: s5, Anchor: 1, Caret: 3,
		Lines: []platform.TextLine{{Start: 0, End: 5, Clusters: []int{1, 1, 1, 1, 1}}},
	}, meta)
	if d.TextChanged || d.SelectionChanged || st.rev != rev1 {
		t.Fatalf("unchanged secure bumped state: delta=%+v rev=%d want %d", d, st.rev, rev1)
	}

	// Same maskedLen (5), different plaintext: docHash changes -> rev++ and clampOnly edit.
	s5b := "vwxyz"
	d = store.SyncFocused(10, platform.AccessibleText{
		ID: "pw", Text: s5b, Anchor: 1, Caret: 3,
		Lines: []platform.TextLine{{Start: 0, End: 5, Clusters: []int{1, 1, 1, 1, 1}}},
	}, meta)
	if !d.TextChanged || st.rev != rev1+1 || st.snap.text != "" {
		t.Fatalf("same-len secure edit failed: delta=%+v rev=%d text=%q", d, st.rev, st.snap.text)
	}

	// MaskedLen changes (5 -> 3): old range [2, 5] conservatively clamps to [2, 3].
	oldRange := uiaTextRangeState{fieldRID: 10, startU16: 2, endU16: 5, rev: st.rev}
	s3 := "12\n"
	d = store.SyncFocused(10, platform.AccessibleText{
		ID: "pw", Text: s3, Anchor: 0, Caret: 3,
		Lines: []platform.TextLine{{Start: 0, End: 3, Clusters: []int{1, 1, 1}, WordStarts: []int{0, 2}}},
	}, meta)
	if !d.TextChanged || st.snap.hasTrailingEmptyLine || st.snap.wordStartsU16 != nil {
		t.Fatalf("secure newline leaked boundary: delta=%+v trail=%v ws=%v", d, st.snap.hasTrailingEmptyLine, st.snap.wordStartsU16)
	}
	clamped, hr := store.Clone(oldRange)
	if hr != hrUIASOK || clamped.startU16 != 2 || clamped.endU16 != 3 {
		t.Fatalf("secure clamped range = (%+v, %#x), want [2,3]", clamped, hr)
	}

	// Secure static fallback ignores raw plaintext.
	store.SyncStatic(11, secret, meta)
	st11, _ := store.Field(11)
	if st11.snap.text != "" || st11.snap.u16Len != 0 {
		t.Fatalf("secure static retained text=%q len=%d", st11.snap.text, st11.snap.u16Len)
	}

	// Secure focused with invalid lines clears docHash, disables Select, and clears lastSel
	// so a subsequent Selecting=true frame cannot resurrect a ghost selection.
	store.SyncFocused(12, platform.AccessibleText{
		ID: "pw", Text: "abcd", Anchor: 1, Caret: 3,
		Lines: []platform.TextLine{{Start: 0, End: 4, Clusters: []int{1, 1, 1, 1}}},
	}, meta)
	store.SyncFocused(12, platform.AccessibleText{
		ID: "pw", Text: "abc", Anchor: 0, Caret: 2,
		Lines: []platform.TextLine{{Start: 0, End: 2, Clusters: []int{1, 1}}},
	}, meta)
	st12, _ := store.Field(12)
	if st12.snap.hasDocHash || st12.snap.canSelectText || st12.snap.text != "" || st12.hasLastSel || st12.snap.hasSelection {
		t.Fatalf("invalid secure fallback unsafe: snap=%+v hasLastSel=%v", st12.snap, st12.hasLastSel)
	}
	store.SyncFocused(12, platform.AccessibleText{
		ID: "pw", Text: "abc", Anchor: 0, Caret: 3, Selecting: true,
		Lines: []platform.TextLine{{Start: 0, End: 3, Clusters: []int{1, 1, 1}}},
	}, meta)
	st12, _ = store.Field(12)
	if st12.snap.hasSelection || st12.hasLastSel {
		t.Fatalf("ghost selection resurrected after invalid secure frame: hasSel=%v hasLastSel=%v", st12.snap.hasSelection, st12.hasLastSel)
	}

	// Non-clean plaintext (embedded NUL) must fail closed on selection and caret.
	store.SyncFocused(13, platform.AccessibleText{
		ID: "nul", Text: "ab\x00cd", Anchor: 0, Caret: 2,
	}, testFieldMeta(false))
	st13, _ := store.Field(13)
	if st13.snap.cleanDoc || st13.snap.hasSelection || st13.hasLastSel {
		t.Fatalf("non-clean text exposed selection: clean=%v hasSel=%v hasLastSel=%v", st13.snap.cleanDoc, st13.snap.hasSelection, st13.hasLastSel)
	}
	if _, active, hr := store.CaretRange(13); hr != hrUIASOK || active {
		t.Fatalf("non-clean CaretRange active=%v hr=%#x, want false", active, hr)
	}
	if sels, hr := store.SelectionRanges(13); hr != hrUIASOK || len(sels) != 0 {
		t.Fatalf("non-clean SelectionRanges = (%+v, %#x), want empty", sels, hr)
	}
}

func TestUIATextEditRingExact64AndOverflow65AndNoOpUpdates(t *testing.T) {
	store := newUIATextStore()
	meta := testFieldMeta(false)
	store.SyncFocused(1, platform.AccessibleText{
		ID: "f1", Text: "hello world", Anchor: 6, Caret: 11,
		Lines: []platform.TextLine{{Start: 0, End: 11, Clusters: makeRuneClusters("hello world")}},
	}, meta)
	st, _ := store.Field(1)
	rev0 := st.rev
	origWorld := uiaTextRangeState{fieldRID: 1, startU16: 6, endU16: 11, rev: rev0}

	// Pure selection change must not advance rev or push an edit entry.
	d := store.SyncFocused(1, platform.AccessibleText{
		ID: "f1", Text: "hello world", Anchor: 0, Caret: 5,
		Lines: []platform.TextLine{{Start: 0, End: 11, Clusters: makeRuneClusters("hello world")}},
	}, meta)
	if d.TextChanged || !d.SelectionChanged || st.rev != rev0 || st.edits.count != 0 {
		t.Fatalf("selection-only update mutated rev/ring: delta=%+v rev=%d count=%d", d, st.rev, st.edits.count)
	}

	// Pure geometry update must not advance rev or push an edit entry.
	geom2 := meta.Geom
	geom2.dx = 12
	store.SyncGeom(1, geom2)
	if st.rev != rev0 || st.edits.count != 0 || st.geom.dx != 12 {
		t.Fatalf("SyncGeom mutated rev/ring: rev=%d count=%d dx=%v", st.rev, st.edits.count, st.geom.dx)
	}

	// Selecting drag freezes previous selection until released.
	dDrag := store.SyncFocused(1, platform.AccessibleText{
		ID: "f1", Text: "hello world", Anchor: 2, Caret: 9, Selecting: true,
		Lines: []platform.TextLine{{Start: 0, End: 11, Clusters: makeRuneClusters("hello world")}},
	}, meta)
	if dDrag.SelectionChanged || st.snap.anchorU16 != 0 || st.snap.caretU16 != 5 {
		t.Fatalf("drag did not freeze selection: delta=%+v anchor=%d caret=%d", dDrag, st.snap.anchorU16, st.snap.caretU16)
	}

	// Exactly cap (64) prefix insertions of "x": origWorld shifts right by 64 via ring fast path.
	text := "hello world"
	for range uiaTextEditRingCap {
		text = "x" + text
		store.SyncStatic(1, text, meta)
	}
	if st.edits.count != uiaTextEditRingCap {
		t.Fatalf("edits.count = %d, want %d", st.edits.count, uiaTextEditRingCap)
	}
	got64, hr := store.Clone(origWorld)
	if hr != hrUIASOK || got64.startU16 != 6+uiaTextEditRingCap || got64.endU16 != 11+uiaTextEditRingCap {
		t.Fatalf("cap=64 fast path = (%+v, %#x), want [%d,%d]", got64, hr, 6+uiaTextEditRingCap, 11+uiaTextEditRingCap)
	}

	// Capture a range at rev=2 before edit #65 overwrites delta from rev=1.
	rev2Range := uiaTextRangeState{fieldRID: 1, startU16: 7, endU16: 12, rev: rev0 + 1}

	// Edit #65 (cap+1): rev=1 falls out of ring -> slow path clamps safely to current bounds;
	// rev=2 still uses the ring fast path.
	text = "x" + text
	store.SyncStatic(1, text, meta)
	got65, hr := store.Clone(origWorld)
	if hr != hrUIASOK || got65.startU16 != 6 || got65.endU16 != 11 || got65.rev != st.rev {
		t.Fatalf("cap+1=65 slow path = (%+v, %#x), want clamped [6,11]@rev%d", got65, hr, st.rev)
	}
	gotRev2, hr := store.Clone(rev2Range)
	if hr != hrUIASOK || gotRev2.startU16 != 7+uiaTextEditRingCap || gotRev2.endU16 != 12+uiaTextEditRingCap {
		t.Fatalf("rev2 after overflow = (%+v, %#x), want [%d,%d]", gotRev2, hr, 7+uiaTextEditRingCap, 12+uiaTextEditRingCap)
	}

	// Emoji surrogate-pair replacement preserves exact UTF-16 delta without splitting pairs.
	store.SyncStatic(2, "a😀b", meta)
	st2, _ := store.Field(2)
	rTail := uiaTextRangeState{fieldRID: 2, startU16: 3, endU16: 4, rev: st2.rev}
	rMid := uiaTextRangeState{fieldRID: 2, startU16: 1, endU16: 3, rev: st2.rev}
	store.SyncStatic(2, "a😁b", meta)
	gotTail, _ := store.Clone(rTail)
	gotMid, _ := store.Clone(rMid)
	if gotTail.startU16 != 3 || gotTail.endU16 != 4 || gotMid.startU16 != 1 || gotMid.endU16 != 3 {
		t.Fatalf("surrogate replace shifted wrongly: tail=%+v mid=%+v", gotTail, gotMid)
	}

	// Plain <-> Secure transition resets safely with clampOnly.
	store.SyncStatic(2, "", testFieldMeta(true))
	gotAfterSec, _ := store.Clone(gotTail)
	if gotAfterSec.startU16 != 0 || gotAfterSec.endU16 != 0 {
		t.Fatalf("plain->secure clamp = %+v, want [0,0]", gotAfterSec)
	}

	// Overflow edit #65 truncating into a multi-codepoint ZWJ cluster realigns safely without splitting it.
	zwj := "👨\u200d👩\u200d👧\u200d👦"
	zwjText := zwj + "x"
	store.SyncFocused(3, platform.AccessibleText{
		ID: "zwj", Text: strings.Repeat("a", 20), Anchor: 0, Caret: 0,
		Lines: []platform.TextLine{{Start: 0, End: 20, Clusters: makeRuneClusters(strings.Repeat("a", 20))}},
	}, meta)
	st3, _ := store.Field(3)
	oldDeg := uiaTextRangeState{fieldRID: 3, startU16: 5, endU16: 5, rev: st3.rev}
	oldSpan := uiaTextRangeState{fieldRID: 3, startU16: 4, endU16: 6, rev: st3.rev}
	cur := strings.Repeat("a", 20)
	for range uiaTextEditRingCap {
		cur = "z" + cur
		store.SyncStatic(3, cur, meta)
	}
	store.SyncFocused(3, platform.AccessibleText{
		ID: "zwj", Text: zwjText, Anchor: 0, Caret: 0,
		Lines: []platform.TextLine{{Start: 0, End: len(zwjText), Clusters: []int{len(zwj), 1}}},
	}, meta)
	gotDeg, hr := store.Clone(oldDeg)
	if hr != hrUIASOK || gotDeg.startU16 != 0 || gotDeg.endU16 != 0 || gotDeg.rev != st3.rev {
		t.Fatalf("overflow ZWJ deg align = (%+v, %#x), want [0,0]@rev%d", gotDeg, hr, st3.rev)
	}
	gotSpan, hr := store.Clone(oldSpan)
	if hr != hrUIASOK || gotSpan.startU16 != 0 || gotSpan.endU16 != 11 || gotSpan.rev != st3.rev {
		t.Fatalf("overflow ZWJ span align = (%+v, %#x), want [0,11]@rev%d", gotSpan, hr, st3.rev)
	}
}

func TestUIATextGeomClipAndInvisibleScroller(t *testing.T) {
	g := uiaTextGeomCtx{
		fieldRaw:     axplan.Rect{X: 10, Y: 20, W: 100, H: 40},
		hasFieldRaw:  true,
		clip:         uiaClip{active: true, rect: axplan.Rect{X: 20, Y: 25, W: 50, H: 30}},
		dx:           100,
		dy:           200,
		clientBounds: uiaRectF{x: 120, y: 225, w: 50, h: 30},
	}
	line := uiaTextLine{
		startU16: 0, endU16: 2,
		rawRect: axplan.Rect{X: 10, Y: 20, W: 100, H: 20}, hasRect: true,
		hasClusters: true,
		clusters: []uiaTextClusterRaw{
			{startU16: 0, endU16: 1, x: 15, width: 10}, // clipped to [20, 25]
			{startU16: 1, endU16: 2, x: 30, width: 0},  // zero-width inside clip
		},
	}
	fieldVis, ok := uiaFieldVisibleRect(g)
	if !ok {
		t.Fatal("expected visible field")
	}
	lr, lineVis, vis := uiaTextLineClientRect(&line, fieldVis, g.dx, g.dy)
	if !vis || lr != (uiaRectF{x: 120, y: 225, w: 50, h: 15}) {
		t.Fatalf("line client rect = (%+v, %v)", lr, vis)
	}
	cr0, ok0 := uiaTextClusterClientRect(line.clusters[0], lineVis, g.dx, g.dy)
	if !ok0 || cr0 != (uiaRectF{x: 120, y: 225, w: 5, h: 15}) {
		t.Fatalf("cluster0 rect = (%+v, %v)", cr0, ok0)
	}
	cr1, ok1 := uiaTextClusterClientRect(line.clusters[1], lineVis, g.dx, g.dy)
	if !ok1 || cr1.w != 0 || cr1.x != 130 {
		t.Fatalf("zero-width cluster rect = (%+v, %v)", cr1, ok1)
	}
	// Non-finite cluster coordinates fail closed.
	if _, okBad := uiaTextClusterClientRect(uiaTextClusterRaw{x: float32(math.NaN()), width: 5}, lineVis, g.dx, g.dy); okBad {
		t.Fatal("NaN cluster accepted")
	}
	// Invisible ancestor scroller keeps active=true empty clip and blocks visibility.
	gInvis := g
	gInvis.clip = uiaClip{active: true}
	if _, okVis := uiaFieldVisibleRect(gInvis); okVis {
		t.Fatal("invisible scroller resurrected field visibility")
	}
}
