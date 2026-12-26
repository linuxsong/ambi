package core

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/text"
)

func TestTextFieldStateRangeAndSelection(t *testing.T) {
	r := TextRange{Start: 2, End: 5}
	if r.Empty() || r.Len() != 3 {
		t.Fatalf("unexpected range: %+v", r)
	}
	empty := TextRange{Start: 5, End: 2}
	if !empty.Empty() || empty.Len() != 0 {
		t.Fatalf("unexpected empty range: %+v", empty)
	}
	sel := TextSelection{Anchor: 6, Focus: 2}
	if sel.Collapsed() || sel.Range() != (TextRange{Start: 2, End: 6}) {
		t.Fatalf("unexpected reversed selection: %+v", sel)
	}
	cs := CollapsedSelection(4)
	if !cs.Collapsed() || !cs.Range().Empty() {
		t.Fatalf("unexpected collapsed selection: %+v", cs)
	}
}

func TestTextFieldStateEditBytesAndUndoBudget(t *testing.T) {
	// Verify inline 16 B boundary and heap clone at 17 B.
	eb16 := makeEditBytes("0123456789abcdef")
	if eb16.heap != "" || eb16.Len() != 16 || eb16.String() != "0123456789abcdef" {
		t.Fatalf("16 B payload must stay inline: %+v", eb16)
	}
	big := strings.Repeat("A", 1<<17)
	eb17 := makeEditBytes(big[:17])
	if eb17.heap == "" || eb17.Len() != 17 || eb17.String() != strings.Repeat("A", 17) {
		t.Fatalf("17 B payload must clone to heap: %+v", eb17)
	}

	// Verify 200-step eviction cap.
	s := NewTextFieldState("")
	for i := range undoMaxSteps + 5 {
		s.SetText(strings.Repeat("x", i+1))
	}
	if len(s.undo) != undoMaxSteps {
		t.Fatalf("undo len = %d, want %d", len(s.undo), undoMaxSteps)
	}

	// Verify 64 KiB shared byte budget eviction.
	s2 := NewTextFieldState("")
	chunk := strings.Repeat("a", 8<<10)
	for i := range 10 {
		if i%2 == 0 {
			s2.SetText(chunk)
		} else {
			s2.SetText("")
		}
	}
	if s2.undoBytes+s2.redoBytes > undoMaxBytes {
		t.Fatalf("undo+redo bytes %d exceeded %d", s2.undoBytes+s2.redoBytes, undoMaxBytes)
	}
	if len(s2.undo) == 0 || len(s2.undo) >= 10 {
		t.Fatalf("expected partial eviction under byte budget, got len=%d", len(s2.undo))
	}

	// Oversized single step (> 64 KiB) clears both undo and redo as a barrier.
	s3 := NewTextFieldState("seed")
	s3.SetText("seed2")
	s3.Undo()
	if !s3.PeekCanRedo() {
		t.Fatal("expected redo entry before barrier")
	}
	s3.SetText(strings.Repeat("z", undoMaxBytes+1))
	if s3.PeekCanUndo() || s3.PeekCanRedo() || s3.undoBytes != 0 || s3.redoBytes != 0 {
		t.Fatalf("oversized single step did not clear history: undo=%d redo=%d", len(s3.undo), len(s3.redo))
	}

	// Coalesced insert exceeding 64 KiB triggers the same barrier.
	s4 := NewTextFieldState("")
	_, _, _, err := s4.applyFilteredEdit(TextRange{}, strings.Repeat("b", undoMaxBytes-4), nil, false, false, editMergeInsert)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = s4.applyFilteredEdit(TextRange{Start: undoMaxBytes - 4, End: undoMaxBytes - 4}, "12345", nil, false, false, editMergeInsert)
	if err != nil {
		t.Fatal(err)
	}
	if s4.PeekCanUndo() || s4.undoBytes != 0 {
		t.Fatalf("coalesced step exceeding 64 KiB did not clear history: undo=%d bytes=%d", len(s4.undo), s4.undoBytes)
	}

	// Normal coalescing for insert, backspace, and forward delete stays in 1 undo entry per group.
	sc := NewTextFieldState("xy")
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 2, End: 2}, "a", nil, false, false, editMergeInsert)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 3, End: 3}, "b", nil, false, false, editMergeInsert)
	if len(sc.undo) != 1 || sc.PeekText() != "xyab" {
		t.Fatalf("insert coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	sc.breakUndoCoalescing()
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 3, End: 4}, "", nil, false, false, editMergeBackspace)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 2, End: 3}, "", nil, false, false, editMergeBackspace)
	if len(sc.undo) != 2 || sc.PeekText() != "xy" {
		t.Fatalf("backspace coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	sc.SetSelection(CollapsedSelection(0))
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", nil, false, false, editMergeDelete)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", nil, false, false, editMergeDelete)
	if len(sc.undo) != 3 || sc.PeekText() != "" {
		t.Fatalf("delete coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	// Verify popped undo slot is zeroed (no GC retention).
	sc.Undo()
	if sc.PeekText() != "xy" {
		t.Fatalf("undo after delete coalesce = %q, want \"xy\"", sc.PeekText())
	}
	if popped := sc.undo[:cap(sc.undo)][len(sc.undo)]; popped.oldBytes.heap != "" || popped.oldBytes.n != 0 || popped.newBytes.n != 0 {
		t.Fatalf("popped undo slot was not zeroed: %+v", popped)
	}
	sc.Redo()
	if poppedR := sc.redo[:cap(sc.redo)][len(sc.redo)]; poppedR.oldBytes.heap != "" || poppedR.oldBytes.n != 0 || poppedR.newBytes.n != 0 {
		t.Fatalf("popped redo slot was not zeroed: %+v", poppedR)
	}

	// R0-P0-1: editMergeDelete must NOT coalesce when top.newBytes is non-empty (e.g. InputFilter rewrote deletion).
	sd := NewTextFieldState("abcd")
	rewriteOnce := false
	rewriteFilter := func(ch TextEditChange) (string, TextSelection, bool) {
		if !rewriteOnce {
			rewriteOnce = true
			return "Xbcd", CollapsedSelection(0), true
		}
		return ch.NewText, CollapsedSelection(0), true
	}
	_, _, _, err = sd.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", rewriteFilter, false, false, editMergeDelete)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = sd.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", rewriteFilter, false, false, editMergeDelete)
	if err != nil {
		t.Fatal(err)
	}
	if len(sd.undo) != 2 {
		t.Fatalf("R0-P0-1: delete coalesced across non-empty newBytes, undo len=%d", len(sd.undo))
	}
	ok1 := sd.Undo()
	ok2 := sd.Undo()
	if !ok1 || !ok2 || sd.PeekText() != "abcd" {
		t.Fatalf("R0-P0-1: undo sequence corrupted text: ok1=%v ok2=%v text=%q", ok1, ok2, sd.PeekText())
	}

	// Verify ClearHistory and historyDep flip-only notifications.
	app := NewApp()
	s5 := NewTextFieldState("a")
	s5.bindApp(app, "test")
	flips := 0
	histComp := NewComputed(func(rc ReadContext) bool {
		flips++
		return s5.CanUndo(rc)
	})
	_ = histComp.Get(nil)
	flips = 0
	s5.SetText("ab") // false -> true
	_ = histComp.Get(nil)
	if flips != 1 {
		t.Fatalf("expected 1 recompute on false->true flip, got %d", flips)
	}
	s5.SetText("abc") // true -> true (no flip)
	_ = histComp.Get(nil)
	if flips != 1 {
		t.Fatalf("expected no recompute when CanUndo stayed true, got %d", flips)
	}
	s5.ClearHistory() // true -> false
	_ = histComp.Get(nil)
	if flips != 2 {
		t.Fatalf("expected recompute on ClearHistory true->false flip, got %d", flips)
	}
}

func TestTextFieldStateLargeDocHeapDelta(t *testing.T) {
	if os.Getenv("AMBI_TEST_LARGE_DOC_HELPER") == "1" {
		doc := strings.Repeat("line0123456789\n", 70000) // ~1.05 MiB
		s := NewTextFieldState(doc)
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		for i := range 200 {
			pos := (i * 100) % len(doc)
			if doc[pos] == '\n' {
				pos++
			}
			ch := "X"
			if i%2 == 1 {
				ch = "Y"
			}
			s.Replace(TextRange{Start: pos, End: pos + 1}, ch)
		}
		runtime.GC()
		runtime.ReadMemStats(&m1)
		delta := int64(m1.HeapAlloc) - int64(m0.HeapAlloc)
		if delta > 64<<10 {
			t.Fatalf("1 MiB doc 200x 1-byte edits heap delta = %d B, want <= %d B", delta, 64<<10)
		}
		if s.undoBytes > 2*200 {
			t.Fatalf("undoBytes = %d, expected tiny inline deltas", s.undoBytes)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestTextFieldStateLargeDocHeapDelta$")
	cmd.Env = append(os.Environ(), "AMBI_TEST_LARGE_DOC_HELPER=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, out)
	}
}

func TestTextFieldStateValidationAndErrorCallback(t *testing.T) {
	app := NewApp()
	s := NewTextFieldState("e\u0301x")
	s.bindApp(app, "test")

	var gotErrs []error
	reentered := false
	app.OnError(func(err error) {
		gotErrs = append(gotErrs, err)
		if errors.Is(err, ErrInvalidInput) {
			t.Errorf("text offset error must NOT wrap ErrInvalidInput: %v", err)
		}
		// Must be able to call SetText inside OnError because inMutation was already released.
		if !reentered {
			reentered = true
			s.SetText("recovered")
		}
	})

	// Invalid offset in Edit releases lock before dispatching OnError and rolls back staged edits.
	s.Edit(func(b *TextEditBuffer) {
		b.Replace(TextRange{Start: 0, End: 1}, "Z")
		b.Select(CollapsedSelection(999))           // invalid offset
		b.Replace(TextRange{Start: 0, End: 1}, "W") // short-circuited
	})
	if len(gotErrs) != 1 || !errors.Is(gotErrs[0], errInvalidTextOffset) {
		t.Fatalf("gotErrs = %v, want [errInvalidTextOffset]", gotErrs)
	}
	if s.PeekText() != "recovered" {
		t.Fatalf("OnError SetText did not take effect: got %q", s.PeekText())
	}

	// Reentrant SetText inside Edit panics lifecyclePhaseError.
	var escaped *TextEditBuffer
	func() {
		defer func() {
			r := recover()
			lpe, ok := r.(lifecyclePhaseError)
			if !ok || lpe.phase != "reentrant text mutation" {
				t.Fatalf("expected lifecyclePhaseError(reentrant text mutation), got %#v", r)
			}
		}()
		s.Edit(func(b *TextEditBuffer) {
			escaped = b
			s.SetText("boom")
		})
	}()
	// Reentrant applyFilteredEdit inside InputFilter panics lifecyclePhaseError (R0-P1-1).
	func() {
		defer func() {
			r := recover()
			lpe, ok := r.(lifecyclePhaseError)
			if !ok || lpe.phase != "reentrant text mutation" {
				t.Fatalf("expected lifecyclePhaseError on reentrant applyFilteredEdit, got %#v", r)
			}
		}()
		_, _, _, _ = s.applyFilteredEdit(TextRange{}, "a", func(ch TextEditChange) (string, TextSelection, bool) {
			_, _, _, _ = s.applyFilteredEdit(TextRange{}, "b", nil, false, false, editMergeNone)
			return ch.NewText, ch.NewSelection, true
		}, false, false, editMergeNone)
	}()
	// Escaped closed buffer panics lifecyclePhaseError.
	func() {
		defer func() {
			r := recover()
			lpe, ok := r.(lifecyclePhaseError)
			if !ok || lpe.phase != "closed edit buffer" {
				t.Fatalf("expected lifecyclePhaseError(closed edit buffer), got %#v", r)
			}
		}()
		escaped.Replace(TextRange{}, "nope")
	}()

	// P2-7: SetText and Edit reset affinity to AffinityStrong.
	sa := NewTextFieldState("abc")
	sa.affinity = text.AffinityBefore
	sa.SetText("abcd")
	if sa.affinity != text.AffinityStrong {
		t.Fatalf("SetText kept affinity %v", sa.affinity)
	}
	sa.affinity = text.AffinityBefore
	sa.Edit(func(b *TextEditBuffer) {
		b.Replace(TextRange{Start: 0, End: 1}, "Z")
	})
	if sa.affinity != text.AffinityStrong {
		t.Fatalf("Edit kept affinity %v", sa.affinity)
	}

	// Mid-grapheme valid UTF-8 offset snaps to nearest grapheme boundary.
	s2 := NewTextFieldState("e\u0301x")
	s2.SetSelection(CollapsedSelection(1)) // between 'e' (0) and '\u0301' (1..3)
	if sel := s2.PeekSelection(); sel.Focus != 0 && sel.Focus != 3 {
		t.Fatalf("mid-grapheme offset did not snap: %+v", sel)
	}
}

func TestTextFieldStateInputFilterAndSanitize(t *testing.T) {
	// Preserve existing "\n" from programmatic SetText while sanitizing inserted segment.
	s := NewTextFieldState("hello\nworld")
	_, _, ok, err := s.applyFilteredEdit(
		TextRange{Start: 11, End: 11},
		"!\n?",
		func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText, ch.NewSelection, true
		},
		false,
		false,
		editMergeNone,
	)
	if err != nil || !ok {
		t.Fatalf("unexpected filter error: ok=%v err=%v", ok, err)
	}
	if s.PeekText() != "hello\nworld!?" {
		t.Fatalf("single-line sanitize corrupted existing newline or missed inserted newline: %q", s.PeekText())
	}

	// R0-DE-1: select-all replace "x\n" -> "y\n" (single-line) strips "\n".
	sDE1 := NewTextFieldState("x\n")
	_, _, _, err = sDE1.applyFilteredEdit(
		TextRange{Start: 0, End: 2},
		"y\n",
		func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText, ch.NewSelection, true
		},
		false,
		false,
		editMergeNone,
	)
	if err != nil || sDE1.PeekText() != "y" {
		t.Fatalf("R0-DE-1 single-line select-all replace got (%q, err=%v), want \"y\"", sDE1.PeekText(), err)
	}
	// R0-DE-1: select-all replace "x\n" -> "y\r\n" (multi-line) normalizes to "y\n" (never "y\n\n").
	sDE2 := NewTextFieldState("x\n")
	_, _, _, err = sDE2.applyFilteredEdit(
		TextRange{Start: 0, End: 2},
		"y\r\n",
		func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText, ch.NewSelection, true
		},
		true,
		true,
		editMergeNone,
	)
	if err != nil || sDE2.PeekText() != "y\n" {
		t.Fatalf("R0-DE-1 multi-line select-all replace got (%q, err=%v), want \"y\\n\"", sDE2.PeekText(), err)
	}
	// R2 P1-1: no oldText == filtered early-exit; select-all identity replacement still sanitizes.
	sSame1 := NewTextFieldState("a\nb")
	_, _, _, err = sSame1.applyFilteredEdit(
		TextRange{Start: 0, End: 3},
		"a\nb",
		func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText, ch.NewSelection, true
		},
		false,
		false,
		editMergeNone,
	)
	if err != nil || sSame1.PeekText() != "ab" {
		t.Fatalf("R2 P1-1 single-line identity replace got (%q, err=%v), want \"ab\"", sSame1.PeekText(), err)
	}
	sSame2 := NewTextFieldState("a\r\nb")
	_, _, _, err = sSame2.applyFilteredEdit(
		TextRange{Start: 0, End: 4},
		"a\r\nb",
		func(ch TextEditChange) (string, TextSelection, bool) {
			return ch.NewText, ch.NewSelection, true
		},
		true,
		true,
		editMergeNone,
	)
	if err != nil || sSame2.PeekText() != "a\nb" {
		t.Fatalf("R2 P1-1 multi-line identity replace got (%q, err=%v), want \"a\\nb\"", sSame2.PeekText(), err)
	}
	// R0-P1-8: single-line allowTab preserves '\t', disallow strips '\t'.
	outTab, _ := sanitizeFilteredSegment("ab", TextRange{Start: 1, End: 1}, "\t", "a\tb", CollapsedSelection(2), false, true, false)
	if outTab != "a\tb" {
		t.Fatalf("allowTab=true stripped tab: %q", outTab)
	}
	outNoTab, _ := sanitizeFilteredSegment("ab", TextRange{Start: 1, End: 1}, "\t", "a\tb", CollapsedSelection(2), false, false, false)
	if outNoTab != "ab" {
		t.Fatalf("allowTab=false kept tab: %q", outNoTab)
	}
	// R2 P2: mid-rune prefix and suffix collisions exercise prefix-- and suffix-- rune-start rollback.
	ps, pe := filteredSanitizeBounds("éX", TextRange{Start: 2, End: 3}, "Y", "èY", false, true)
	if ps != 0 || pe != len("èY") {
		t.Fatalf("mid-rune prefix rollback got (%d,%d), want (0,%d)", ps, pe, len("èY"))
	}
	ss, se := filteredSanitizeBounds("X\xe2\x82\xac", TextRange{Start: 0, End: 1}, "Y", "Y\xe2\x84\xac", false, true)
	if ss != 0 || se != len("Y\xe2\x84\xac") {
		t.Fatalf("mid-rune suffix rollback got (%d,%d), want (0,%d)", ss, se, len("Y\xe2\x84\xac"))
	}
	// R2 P2: applyFilteredEdit rejects invalid UTF-8 inserted text immediately.
	if _, _, _, err = s.applyFilteredEdit(TextRange{}, string([]byte{0xff}), nil, false, false, editMergeNone); !errors.Is(err, errInvalidUTF8Text) {
		t.Fatalf("expected errInvalidUTF8Text for invalid inserted, got %v", err)
	}
	// R2 P2: SetSelection and commitChange reset non-strong affinity and notify selDep without faking selChanged.
	sa := NewTextFieldState("ab")
	sa.affinity = text.AffinityBefore
	vAff0 := sa.selDep.src.version
	sa.SetSelection(sa.PeekSelection())
	if sa.affinity != text.AffinityStrong || sa.selDep.src.version != vAff0+1 {
		t.Fatalf("SetSelection affinity reset got (aff=%v ver=%d->%d)", sa.affinity, vAff0, sa.selDep.src.version)
	}
	sa.affinity = text.AffinityBefore
	vAff1 := sa.selDep.src.version
	tc, sc := sa.commitChange("ab", sa.PeekSelection(), editMergeNone)
	if tc || sc || sa.affinity != text.AffinityStrong || sa.selDep.src.version != vAff1+1 {
		t.Fatalf("commitChange affinity reset got (tc=%v sc=%v aff=%v ver=%d->%d)", tc, sc, sa.affinity, vAff1, sa.selDep.src.version)
	}

	// Invalid UTF-8 returned by InputFilter is rejected without mutating text.
	_, _, _, err = s.applyFilteredEdit(
		TextRange{Start: 0, End: 0},
		"x",
		func(TextEditChange) (string, TextSelection, bool) {
			return string([]byte{0xff}), CollapsedSelection(0), true
		},
		false,
		false,
		editMergeNone,
	)
	if !errors.Is(err, errInvalidUTF8Text) {
		t.Fatalf("expected errInvalidUTF8Text, got %v", err)
	}

	// Inserted segment length change remaps filteredSel accurately.
	out, sel := sanitizeFilteredSegment("ab", TextRange{Start: 1, End: 1}, "\r\n", "a\r\nb", TextSelection{Anchor: 1, Focus: 4}, false, false, true)
	if out != "ab" || sel != (TextSelection{Anchor: 1, Focus: 2}) {
		t.Fatalf("single-line remap got (%q, %+v), want (\"ab\", {1,2})", out, sel)
	}
	out, sel = sanitizeFilteredSegment("ab", TextRange{Start: 1, End: 1}, "\r\n", "a\r\nb", TextSelection{Anchor: 2, Focus: 4}, true, true, true)
	if out != "a\nb" || sel != (TextSelection{Anchor: 1, Focus: 3}) || !utf8.ValidString(out) {
		t.Fatalf("multi-line CRLF remap got (%q, %+v), want (\"a\\nb\", {1,3})", out, sel)
	}

	// P2-3: when textDep takes the fast nodeSubscriber path and selDep falls back to notifyPass,
	// textDep's nodeSubscriber must be notified exactly once (no double notify).
	app := NewApp()
	sn := NewTextFieldState("a")
	sn.bindApp(app, "test")
	tree := newTreeStore(app)
	rootNode := tree.arena.alloc()
	tree.root = rootNode.id
	sn.textDep.src.subs.add(&nodeSubscriber{tree: tree, nodeID: rootNode.id, kind: subEditableText, state: computedClean})
	selSubHits := 0
	sn.selDep.src.subs.add(testSubscriberFunc(func(*notifyPass, bool) {
		selSubHits++
	}))
	seqBefore := tree.fullDirtySeq
	sn.Replace(TextRange{Start: 1, End: 1}, "b")
	if tree.fullDirtySeq != seqBefore+1 {
		t.Fatalf("textDep notified %d times across mixed fast/slow path, want 1", tree.fullDirtySeq-seqBefore)
	}
	if selSubHits != 1 {
		t.Fatalf("selDep notified %d times, want 1", selSubHits)
	}
}

type testSubscriberFunc func(*notifyPass, bool)

func (f testSubscriberFunc) onInvalidate(pass *notifyPass, dirty bool) { f(pass, dirty) }

func TestTextFieldStateComputedAndDepOwner(t *testing.T) {
	app := NewApp()
	s := NewTextFieldState("hi")
	c := NewComputed(func(rc ReadContext) int {
		return len(s.Text(rc)) + s.Selection(rc).Focus + boolToInt(s.CanUndo(rc))
	})
	_ = c.Peek()
	c.core.depBind(app, "test")
	if s.ownerApp != app || s.textDep.src.ownerApp != app || s.selDep.src.ownerApp != app || s.historyDep.src.ownerApp != app {
		t.Fatalf("textFieldDepNode failed to atomically sync 4 ownerApp fields: %p %p %p %p",
			s.ownerApp, s.textDep.src.ownerApp, s.selDep.src.ownerApp, s.historyDep.src.ownerApp)
	}
	// Cross-app write must panic.
	other := NewApp()
	otherState := NewTextFieldState("x")
	otherState.bindApp(other, "other")
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic on cross-app read")
			}
		}()
		vrc := &verifyReadContext{app: other}
		other.withVerifyReadOnly(vrc, func() {
			_ = s.Text(vrc)
		})
	}()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestTextFieldStateSingleLineProjection(t *testing.T) {
	// Zero-allocation fast path when no line breaks exist.
	plain := "hello\x1fworld"
	proj, bm := projectSingleLine(plain)
	if proj != plain || len(bm) != 0 {
		t.Fatalf("plain string with literal 0x1f must not allocate breakMap: proj=%q bm=%v", proj, bm)
	}

	// Mixed literal 0x1f + CRLF + U+2028 + VT stays orthogonal.
	src := "a\x1f\r\nb\u2028c\vd"
	proj, bm = projectSingleLine(src)
	wantProj := "a\x1f\x1fb\x1fc\x1fd"
	if proj != wantProj || len(bm) != 3 {
		t.Fatalf("proj=%q (want %q), bm=%+v", proj, wantProj, bm)
	}
	// Offset 3 lies inside CRLF (bytes 2..4) and must fold to projOff 2.
	if got := origToProjOffset(3, bm); got != 2 {
		t.Fatalf("origToProjOffset inside CRLF = %d, want 2", got)
	}
	if got := origToProjOffset(4, bm); got != 3 {
		t.Fatalf("origToProjOffset after CRLF = %d, want 3", got)
	}
	if got := projToOrigOffset(2, bm); got != 2 {
		t.Fatalf("projToOrigOffset(2) = %d, want 2", got)
	}
	if got := projToOrigOffset(3, bm); got != 4 {
		t.Fatalf("projToOrigOffset(3) = %d, want 4", got)
	}
	if got := projToOrigOffset(len(proj), bm); got != len(src) {
		t.Fatalf("projToOrigOffset(end) = %d, want %d", got, len(src))
	}
}
