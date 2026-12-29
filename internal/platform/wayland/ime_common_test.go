package wayland

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWaylandPreeditEventCursorAndHiddenCaret(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		begin, end int32
		want       platform.PreeditEvent
	}{
		{
			name:  "empty_clears",
			text:  "",
			begin: 0, end: 0,
			want: platform.PreeditEvent{},
		},
		{
			name:  "negative_hides_caret",
			text:  "拼词",
			begin: -1, end: -1,
			want: platform.PreeditEvent{Text: "拼词", HasSelection: false},
		},
		{
			name:  "negative_end_hides_caret",
			text:  "拼词",
			begin: 0, end: -1,
			want: platform.PreeditEvent{Text: "拼词", HasSelection: false},
		},
		{
			name:  "collapsed_caret_multibyte",
			text:  "你好",
			begin: 3, end: 3,
			want: platform.PreeditEvent{Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true},
		},
		{
			name:  "selection_range_preserved",
			text:  "a你好b",
			begin: 1, end: 7,
			want: platform.PreeditEvent{Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
		{
			name:  "reversed_range_normalized_and_utf8_aligned",
			text:  "a你好b",
			begin: 5, end: 2,
			want: platform.PreeditEvent{Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := waylandPreeditEvent(tc.text, tc.begin, tc.end); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("waylandPreeditEvent(%q, %d, %d) = %+v, want %+v", tc.text, tc.begin, tc.end, got, tc.want)
			}
		})
	}
}

func TestWaylandIMECommitEventAtomicPacking(t *testing.T) {
	// 1. Delete + commit + follow-up preedit (with hidden caret -1,-1) merges into one IMECommitEvent.
	ev, ok := waylandIMECommitEvent(textInputBatch{
		before: 2, after: 1, commit: "X", preedit: "拼", cursorBegin: -1, cursorEnd: -1,
	}, true)
	if !ok || ev.DeleteBefore != 2 || ev.DeleteAfter != 1 || ev.Text != "X" ||
		!ev.HasNextPreedit || !reflect.DeepEqual(ev.NextPreedit, platform.PreeditEvent{Text: "拼", HasSelection: false}) {
		t.Fatalf("packed atomic commit = %+v (ok=%v)", ev, ok)
	}

	// 2. Delete without valid surrounding is ignored; pure preedit does not produce IMECommit.
	if _, ok := waylandIMECommitEvent(textInputBatch{before: 2, preedit: "ni", cursorBegin: 2, cursorEnd: 2}, false); ok {
		t.Fatal("delete without valid surrounding should not emit IMECommit")
	}
	if _, ok := waylandIMECommitEvent(textInputBatch{preedit: "ni", cursorBegin: 0, cursorEnd: 2}, true); ok {
		t.Fatal("pure preedit should not emit IMECommit")
	}
}

func TestWaylandChangeCauseAndSyncAction(t *testing.T) {
	if got := waylandChangeCause(&platform.TextInput{ChangeCause: platform.TextChangeIME}, imeChangeOther); got != imeChangeInputMethod {
		t.Fatalf("TextChangeIME mapped to %d, want %d", got, imeChangeInputMethod)
	}
	if got := waylandChangeCause(&platform.TextInput{ChangeCause: platform.TextChangeExternal}, imeChangeInputMethod); got != imeChangeOther {
		t.Fatalf("TextChangeExternal mapped to %d, want %d", got, imeChangeOther)
	}
	if got := waylandChangeCause(&platform.TextInput{ChangeCause: platform.TextChangeNone}, imeChangeInputMethod); got != imeChangeInputMethod {
		t.Fatalf("TextChangeNone mapped to %d, want fallback %d", got, imeChangeInputMethod)
	}
	if got := waylandChangeCause(nil, imeChangeOther); got != imeChangeOther {
		t.Fatalf("nil TextInput mapped to %d, want fallback %d", got, imeChangeOther)
	}

	// Anonymous field (FieldKey > 0, ID == "") must enable (never disableOnly).
	anon1 := &platform.TextInput{FieldKey: 7, ID: "", CompositionResetSeq: 0}
	anon1Same := &platform.TextInput{FieldKey: 7, ID: "", SelStart: 1, SelEnd: 2, CompositionResetSeq: 0}
	anon1Reset := &platform.TextInput{FieldKey: 7, ID: "", CompositionResetSeq: 1}
	anon2 := &platform.TextInput{FieldKey: 8, ID: "", CompositionResetSeq: 0}
	s1 := platform.TextInputSessionOf(anon1)

	if got := waylandSyncAction(platform.TextInputSession{}, 0, anon1); got != waylandSyncUpdate {
		t.Fatalf("initial anonymous field sync action = %v, want waylandSyncUpdate", got)
	}
	if got := waylandSyncAction(s1, 0, anon1Same); got != waylandSyncUpdate {
		t.Fatalf("same anonymous field update = %v, want waylandSyncUpdate", got)
	}
	if got := waylandSyncAction(s1, 0, anon1Reset); got != waylandSyncResetSameSession {
		t.Fatalf("CompositionResetSeq bump = %v, want waylandSyncResetSameSession", got)
	}
	if got := waylandSyncAction(s1, 1, anon1Reset); got != waylandSyncUpdate {
		t.Fatalf("matching non-zero CompositionResetSeq = %v, want waylandSyncUpdate", got)
	}
	if got := waylandSyncAction(s1, 0, anon2); got != waylandSyncSwitchSession {
		t.Fatalf("anonymous FieldKey switch = %v, want waylandSyncSwitchSession", got)
	}
	if got := waylandSyncAction(s1, 0, &platform.TextInput{FieldKey: 7, Secure: true}); got != waylandSyncDisable {
		t.Fatalf("Secure field = %v, want waylandSyncDisable", got)
	}
	if got := waylandSyncAction(s1, 0, &platform.TextInput{}); got != waylandSyncDisable {
		t.Fatalf("FieldKey==0 && ID==\"\" = %v, want waylandSyncDisable", got)
	}
}

func TestWaylandCommittedSurrounding(t *testing.T) {
	// 1. After atomic IMECommit with follow-up preedit, strip marked range from doc.Text.
	doc := platform.TextState{Text: "aéX拼", SelStart: 4, SelEnd: 7, MarkStart: 4, MarkEnd: 7}
	got := waylandCommittedSurrounding(doc, &platform.TextInput{FieldKey: 1}, surroundingText{}, true, nil)
	if !got.valid || got.text != "aéX" || got.cursor != 4 || got.anchor != 4 {
		t.Fatalf("afterCommit surrounding = %+v, want {aéX 4 4 true}", got)
	}

	// 2. Non-composing doc uses selectionFn.
	plain := platform.TextState{Text: "hello", SelStart: 1, SelEnd: 4, MarkStart: -1, MarkEnd: -1}
	got = waylandCommittedSurrounding(plain, &platform.TextInput{FieldKey: 1}, surroundingText{}, false, func() (int, int) {
		return 1, 4
	})
	if !got.valid || got.text != "hello" || got.cursor != 1 || got.anchor != 4 {
		t.Fatalf("plain surrounding = %+v", got)
	}

	// 3. Pure preedit with valid fallback preserves fallback even when stale value.Text is non-empty (P1-1).
	fb := surroundingText{text: "aéX", cursor: 4, anchor: 4, valid: true}
	staleVal := &platform.TextInput{FieldKey: 1, Text: "stale-old-frame", SelStart: 0, SelEnd: 5}
	got = waylandCommittedSurrounding(doc, staleVal, fb, false, nil)
	if got != fb {
		t.Fatalf("fallback surrounding rolled back to stale value.Text: got %+v, want %+v", got, fb)
	}

	// 4. Marked text during syncTextInput (fallback invalid) uses value.Text and respects SelectionReversed.
	val := &platform.TextInput{FieldKey: 1, Text: "a中z", SelStart: 1, SelEnd: 4}
	docRev := platform.TextState{Text: "axz", MarkStart: 1, MarkEnd: 2, SelectionReversed: true}
	got = waylandCommittedSurrounding(docRev, val, surroundingText{}, false, nil)
	if !got.valid || got.text != "a中z" || got.cursor != 1 || got.anchor != 4 {
		t.Fatalf("reversed marked surrounding = %+v", got)
	}

	// 5. Marked text with neither valid fallback nor TextInput returns invalid zero surrounding.
	if got := waylandCommittedSurrounding(docRev, nil, surroundingText{}, false, nil); got.valid {
		t.Fatalf("nil value with invalid fallback = %+v, want invalid", got)
	}
}

func TestWaylandPreeditFallback(t *testing.T) {
	pending := surroundingText{text: "oldX", cursor: 4, anchor: 4, valid: true}
	sent := surroundingText{text: "old", cursor: 3, anchor: 3, valid: true}

	if got := waylandPreeditFallback(1, 1, pending, sent); got != pending {
		t.Fatalf("same seq with valid pending: got %+v, want %+v", got, pending)
	}
	if got := waylandPreeditFallback(1, 1, surroundingText{}, sent); got != sent {
		t.Fatalf("same seq without pending: got %+v, want %+v", got, sent)
	}
	if got := waylandPreeditFallback(2, 1, pending, sent); got.valid {
		t.Fatalf("newer seq must invalidate stale fallback: got %+v", got)
	}
}

func TestWaylandDoneChangeCause(t *testing.T) {
	extTI := &platform.TextInput{FieldKey: 7, ChangeCause: platform.TextChangeExternal}
	imeTI := &platform.TextInput{FieldKey: 7, ChangeCause: platform.TextChangeIME}
	noneTI := &platform.TextInput{FieldKey: 7, ChangeCause: platform.TextChangeNone}

	// 1. Commit batch always keeps pendingCause regardless of stale TextInput.ChangeCause.
	if got := waylandDoneChangeCause(true, 1, 1, extTI, imeChangeInputMethod); got != imeChangeInputMethod {
		t.Fatalf("commit batch cause = %d, want %d", got, imeChangeInputMethod)
	}
	// 2. Pure preedit on same TextInput revision preserves deferred imeChangeInputMethod
	//    even if earlier TextInput carried TextChangeExternal (P1-1).
	if got := waylandDoneChangeCause(false, 2, 2, extTI, imeChangeInputMethod); got != imeChangeInputMethod {
		t.Fatalf("same-seq pure preedit cause = %d, want %d", got, imeChangeInputMethod)
	}
	// 3. Newer TextInput revision evaluates value.ChangeCause and defaults to imeChangeOther.
	if got := waylandDoneChangeCause(false, 3, 2, noneTI, imeChangeInputMethod); got != imeChangeOther {
		t.Fatalf("newer-seq TextChangeNone cause = %d, want %d", got, imeChangeOther)
	}
	if got := waylandDoneChangeCause(false, 3, 2, imeTI, imeChangeOther); got != imeChangeInputMethod {
		t.Fatalf("newer-seq TextChangeIME cause = %d, want %d", got, imeChangeInputMethod)
	}
	if got := waylandDoneChangeCause(false, 3, 2, extTI, imeChangeInputMethod); got != imeChangeOther {
		t.Fatalf("newer-seq TextChangeExternal cause = %d, want %d", got, imeChangeOther)
	}
}
