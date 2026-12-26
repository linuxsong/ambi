package core

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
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
	_, _, _, err := s4.applyFilteredEdit(TextRange{}, strings.Repeat("b", undoMaxBytes-4), nil, false, editMergeInsert)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = s4.applyFilteredEdit(TextRange{Start: undoMaxBytes - 4, End: undoMaxBytes - 4}, "12345", nil, false, editMergeInsert)
	if err != nil {
		t.Fatal(err)
	}
	if s4.PeekCanUndo() || s4.undoBytes != 0 {
		t.Fatalf("coalesced step exceeding 64 KiB did not clear history: undo=%d bytes=%d", len(s4.undo), s4.undoBytes)
	}

	// Normal coalescing for insert, backspace, and forward delete stays in 1 undo entry per group.
	sc := NewTextFieldState("xy")
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 2, End: 2}, "a", nil, false, editMergeInsert)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 3, End: 3}, "b", nil, false, editMergeInsert)
	if len(sc.undo) != 1 || sc.PeekText() != "xyab" {
		t.Fatalf("insert coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	sc.breakUndoCoalescing()
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 3, End: 4}, "", nil, false, editMergeBackspace)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 2, End: 3}, "", nil, false, editMergeBackspace)
	if len(sc.undo) != 2 || sc.PeekText() != "xy" {
		t.Fatalf("backspace coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	sc.SetSelection(CollapsedSelection(0))
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", nil, false, editMergeDelete)
	_, _, _, _ = sc.applyFilteredEdit(TextRange{Start: 0, End: 1}, "", nil, false, editMergeDelete)
	if len(sc.undo) != 3 || sc.PeekText() != "" {
		t.Fatalf("delete coalesce failed: undo=%d text=%q", len(sc.undo), sc.PeekText())
	}
	sc.Undo()
	if sc.PeekText() != "xy" {
		t.Fatalf("undo after delete coalesce = %q, want \"xy\"", sc.PeekText())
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
			if r := recover(); r == nil {
				t.Fatal("expected panic on reentrant mutation inside Edit")
			}
		}()
		s.Edit(func(b *TextEditBuffer) {
			escaped = b
			s.SetText("boom")
		})
	}()
	// Escaped closed buffer panics.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic on closed TextEditBuffer")
			}
		}()
		escaped.Replace(TextRange{}, "nope")
	}()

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
		editMergeNone,
	)
	if err != nil || !ok {
		t.Fatalf("unexpected filter error: ok=%v err=%v", ok, err)
	}
	if s.PeekText() != "hello\nworld!?" {
		t.Fatalf("single-line sanitize corrupted existing newline or missed inserted newline: %q", s.PeekText())
	}

	// Invalid UTF-8 returned by InputFilter is rejected without mutating text.
	_, _, _, err = s.applyFilteredEdit(
		TextRange{Start: 0, End: 0},
		"x",
		func(TextEditChange) (string, TextSelection, bool) {
			return string([]byte{0xff}), CollapsedSelection(0), true
		},
		false,
		editMergeNone,
	)
	if !errors.Is(err, errInvalidUTF8Text) {
		t.Fatalf("expected errInvalidUTF8Text, got %v", err)
	}

	// Inserted segment length change remaps filteredSel accurately.
	out, sel := sanitizeFilteredSegment("ab", "a\r\nb", TextSelection{Anchor: 1, Focus: 4}, false)
	if out != "ab" || sel != (TextSelection{Anchor: 1, Focus: 2}) {
		t.Fatalf("single-line remap got (%q, %+v), want (\"ab\", {1,2})", out, sel)
	}
	out, sel = sanitizeFilteredSegment("ab", "a\r\nb", TextSelection{Anchor: 2, Focus: 4}, true)
	if out != "a\nb" || sel != (TextSelection{Anchor: 1, Focus: 3}) || !utf8.ValidString(out) {
		t.Fatalf("multi-line CRLF remap got (%q, %+v), want (\"a\\nb\", {1,3})", out, sel)
	}
}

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
