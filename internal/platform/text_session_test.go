package platform

import "testing"

type testSessionReader struct {
	Handler
	activeSession uint64
	state         TextState
	rect          Rect
	indexAt       int
}

func (r *testSessionReader) TextStateFor(session uint64) (TextState, bool) {
	if session == 0 || session != r.activeSession {
		return TextState{}, false
	}
	return r.state, true
}

func (r *testSessionReader) TextRectFor(session uint64, _, _ int) (float32, float32, float32, float32, bool) {
	if session == 0 || session != r.activeSession {
		return 0, 0, 0, 0, false
	}
	return r.rect.X, r.rect.Y, r.rect.W, r.rect.H, true
}

func (r *testSessionReader) TextIndexAtFor(session uint64, _, _ float32) int {
	if session == 0 || session != r.activeSession {
		return -1
	}
	return r.indexAt
}

type testSessionRangeReader struct {
	testSessionReader
	first, last int
}

func (r *testSessionRangeReader) TextRectRangeFor(session uint64, _, _ int) (Rect, int, int, bool) {
	if session == 0 || session != r.activeSession {
		return Rect{}, 0, 0, false
	}
	return r.rect, r.first, r.last, true
}

// testLegacyOnlyHandler implements only sessionless Handler + TextRectRangeHandler
// to prove QueryText* fail closed and never fall back to sessionless methods.
type testLegacyOnlyHandler struct {
	Handler
}

func (*testLegacyOnlyHandler) TextState() (TextState, bool) {
	return TextState{Text: "legacy"}, true
}

func (*testLegacyOnlyHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 1, 2, 3, 4, true
}

func (*testLegacyOnlyHandler) TextIndexAt(float32, float32) int { return 5 }

func (*testLegacyOnlyHandler) TextRectRange(int, int) (Rect, int, int, bool) {
	return Rect{X: 1, Y: 2, W: 3, H: 4}, 0, 1, true
}

func TestTextInputComparableAndActiveIMESession(t *testing.T) {
	a := TextInput{Session: 1, ID: "a", TextRev: 2, ChangeCause: TextChangeIME}
	b := TextInput{Session: 1, ID: "a", TextRev: 2, ChangeCause: TextChangeIME}
	if a != b {
		t.Fatal("identical TextInput values compared unequal")
	}

	if got := ActiveIMESession(nil); got != 0 {
		t.Fatalf("ActiveIMESession(nil) = %d, want 0", got)
	}
	// Session == 0 must never fall back to non-empty accessibility ID (D4676).
	if got := ActiveIMESession(&TextInput{ID: "named-only", Session: 0}); got != 0 {
		t.Fatalf("ActiveIMESession(Session=0, ID=named) = %d, want 0", got)
	}
	if got := ActiveIMESession(&TextInput{Session: 7, Secure: true}); got != 0 {
		t.Fatalf("ActiveIMESession(Secure=true) = %d, want 0", got)
	}
	if got := ActiveIMESession(&TextInput{Session: 7, ID: ""}); got != 7 {
		t.Fatalf("ActiveIMESession(Session=7) = %d, want 7", got)
	}
}

func TestQueryTextSessionFailClosed(t *testing.T) {
	// 1. nil handler, session == 0, and legacy-only handler all fail closed.
	legacy := &testLegacyOnlyHandler{}
	zeroSessReader := &testSessionRangeReader{}
	zeroSessReader.activeSession = 1
	for _, tc := range []struct {
		name    string
		h       Handler
		session uint64
	}{
		{"nil_handler", nil, 1},
		{"zero_session", zeroSessReader, 0},
		{"legacy_only_no_fallback", legacy, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := QueryTextState(tc.h, tc.session); ok {
				t.Fatal("QueryTextState unexpectedly succeeded")
			}
			if _, _, _, _, ok := QueryTextRect(tc.h, tc.session, 0, 1); ok {
				t.Fatal("QueryTextRect unexpectedly succeeded")
			}
			if got := QueryTextIndexAt(tc.h, tc.session, 1, 1); got != -1 {
				t.Fatalf("QueryTextIndexAt = %d, want -1", got)
			}
			if _, _, _, ok := QueryTextRectRange(tc.h, tc.session, 0, 1); ok {
				t.Fatal("QueryTextRectRange unexpectedly succeeded")
			}
		})
	}

	// 2. Layered interface: implementing TextInputSessionReader without
	//    TextInputSessionRangeReader serves State/Rect/IndexAt while
	//    QueryTextRectRange fails closed.
	readerOnly := &testSessionReader{
		activeSession: 42,
		state:         TextState{Text: "hi", SelStart: 1, SelEnd: 2, SelectionReversed: true},
		rect:          Rect{X: 10, Y: 20, W: 30, H: 16},
		indexAt:       2,
	}
	if st, ok := QueryTextState(readerOnly, 42); !ok || st.Text != "hi" || !st.SelectionReversed {
		t.Fatalf("QueryTextState(42) = (%+v, %v)", st, ok)
	}
	if _, ok := QueryTextState(readerOnly, 99); ok {
		t.Fatal("QueryTextState with mismatched session succeeded")
	}
	if x, y, w, h, ok := QueryTextRect(readerOnly, 42, 0, 2); !ok || x != 10 || y != 20 || w != 30 || h != 16 {
		t.Fatalf("QueryTextRect(42) = (%v,%v,%v,%v,%v)", x, y, w, h, ok)
	}
	if idx := QueryTextIndexAt(readerOnly, 42, 10, 20); idx != 2 {
		t.Fatalf("QueryTextIndexAt(42) = %d, want 2", idx)
	}
	if _, _, _, ok := QueryTextRectRange(readerOnly, 42, 0, 2); ok {
		t.Fatal("QueryTextRectRange succeeded without TextInputSessionRangeReader")
	}

	// 3. Handler implementing both interfaces serves QueryTextRectRange too.
	full := &testSessionRangeReader{
		testSessionReader: *readerOnly,
		first:             0,
		last:              2,
	}
	if box, first, last, ok := QueryTextRectRange(full, 42, 0, 2); !ok || box != readerOnly.rect || first != 0 || last != 2 {
		t.Fatalf("QueryTextRectRange(42) = (%+v, %d, %d, %v)", box, first, last, ok)
	}
	if _, _, _, ok := QueryTextRectRange(full, 99, 0, 2); ok {
		t.Fatal("QueryTextRectRange with mismatched session succeeded")
	}
}

func TestValidateIMECommitSelectAndBatchEvents(t *testing.T) {
	// Commit validation.
	if ValidateIMECommitEvent(IMECommitEvent{Session: 0, Text: "x"}) {
		t.Fatal("zero session commit accepted")
	}
	if !ValidateIMECommitEvent(IMECommitEvent{Session: 5, FromComposition: true, Text: "x"}) {
		t.Fatal("valid commit rejected")
	}
	if ValidateIMECommitEvent(IMECommitEvent{Session: 5, Text: "x", HasNextPreedit: true, NextPreedit: PreeditEvent{Session: 0, Text: "p"}}) {
		t.Fatal("commit with zero NextPreedit.Session accepted")
	}
	if ValidateIMECommitEvent(IMECommitEvent{Session: 5, Text: "x", HasNextPreedit: true, NextPreedit: PreeditEvent{Session: 6, Text: "p"}}) {
		t.Fatal("commit with mismatched NextPreedit.Session accepted")
	}
	if !ValidateIMECommitEvent(IMECommitEvent{Session: 5, Text: "x", HasNextPreedit: true, NextPreedit: PreeditEvent{Session: 5, Text: "p"}}) {
		t.Fatal("valid commit+nextPreedit rejected")
	}

	// Select validation.
	if ValidateIMESelectEvent(IMESelectEvent{Session: 0}, 0) {
		t.Fatal("zero session select accepted")
	}
	if ValidateIMESelectEvent(IMESelectEvent{Session: 4}, 5) {
		t.Fatal("mismatched session select accepted")
	}
	if !ValidateIMESelectEvent(IMESelectEvent{Session: 5, Start: 1, End: 2}, 5) {
		t.Fatal("valid select rejected")
	}

	// Batch validation: valid multi-op batch passes; any bad step or unknown kind rejects whole batch.
	validBatch := IMEBatchEditEvent{
		Session: 9,
		Ops: []IMEBatchOp{
			{Kind: IMEBatchOpSelect, Select: IMESelectEvent{Session: 9, Start: 0, End: 1}},
			{Kind: IMEBatchOpCommit, Commit: IMECommitEvent{Session: 9, Text: "ok", HasNextPreedit: true, NextPreedit: PreeditEvent{Session: 9, Text: "p"}}},
			{Kind: IMEBatchOpPreedit, Preedit: PreeditEvent{Session: 9, Text: "pp"}},
		},
	}
	if !ValidateIMEBatchEditEvent(validBatch, 9) {
		t.Fatal("valid batch rejected")
	}
	if ValidateIMEBatchEditEvent(validBatch, 0) || ValidateIMEBatchEditEvent(validBatch, 10) {
		t.Fatal("mismatched or zero activeSession accepted batch")
	}
	badBatches := []struct {
		name  string
		batch IMEBatchEditEvent
	}{
		{
			name:  "zero_batch_session",
			batch: IMEBatchEditEvent{Session: 0},
		},
		{
			name: "bad_preedit_step_session",
			batch: IMEBatchEditEvent{Session: 9, Ops: []IMEBatchOp{
				{Kind: IMEBatchOpPreedit, Preedit: PreeditEvent{Session: 8, Text: "p"}},
			}},
		},
		{
			name: "bad_commit_step_session",
			batch: IMEBatchEditEvent{Session: 9, Ops: []IMEBatchOp{
				{Kind: IMEBatchOpCommit, Commit: IMECommitEvent{Session: 8, Text: "x"}},
			}},
		},
		{
			name: "bad_commit_next_preedit_session",
			batch: IMEBatchEditEvent{Session: 9, Ops: []IMEBatchOp{
				{Kind: IMEBatchOpCommit, Commit: IMECommitEvent{Session: 9, Text: "x", HasNextPreedit: true, NextPreedit: PreeditEvent{Session: 8, Text: "p"}}},
			}},
		},
		{
			name: "bad_select_step_session",
			batch: IMEBatchEditEvent{Session: 9, Ops: []IMEBatchOp{
				{Kind: IMEBatchOpSelect, Select: IMESelectEvent{Session: 0, Start: 0, End: 1}},
			}},
		},
		{
			name: "unknown_op_kind_rejected_atomically",
			batch: IMEBatchEditEvent{Session: 9, Ops: []IMEBatchOp{
				{Kind: IMEBatchOpSelect, Select: IMESelectEvent{Session: 9, Start: 0, End: 1}},
				{Kind: IMEBatchOpKind(99)},
			}},
		},
	}
	for _, tc := range badBatches {
		t.Run(tc.name, func(t *testing.T) {
			if ValidateIMEBatchEditEvent(tc.batch, 9) {
				t.Fatalf("invalid batch %q was accepted", tc.name)
			}
		})
	}
}
