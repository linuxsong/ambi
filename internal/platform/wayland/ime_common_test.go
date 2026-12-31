package wayland

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWaylandPreeditEventCursorAndHiddenCaret(t *testing.T) {
	const sess = uint64(7)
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
			want: platform.PreeditEvent{Session: sess},
		},
		{
			name:  "negative_hides_caret",
			text:  "拼词",
			begin: -1, end: -1,
			want: platform.PreeditEvent{Session: sess, Text: "拼词", HasSelection: false},
		},
		{
			name:  "negative_end_hides_caret",
			text:  "拼词",
			begin: 0, end: -1,
			want: platform.PreeditEvent{Session: sess, Text: "拼词", HasSelection: false},
		},
		{
			name:  "collapsed_caret_multibyte",
			text:  "你好",
			begin: 3, end: 3,
			want: platform.PreeditEvent{Session: sess, Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true},
		},
		{
			name:  "selection_range_preserved",
			text:  "a你好b",
			begin: 1, end: 7,
			want: platform.PreeditEvent{Session: sess, Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
		{
			name:  "reversed_range_normalized_and_utf8_aligned",
			text:  "a你好b",
			begin: 5, end: 2,
			want: platform.PreeditEvent{Session: sess, Text: "a你好b", SelStart: 1, SelEnd: 7, HasSelection: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := waylandPreeditEvent(sess, tc.text, tc.begin, tc.end); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("waylandPreeditEvent(%d, %q, %d, %d) = %+v, want %+v", sess, tc.text, tc.begin, tc.end, got, tc.want)
			}
		})
	}
}

func TestWaylandIMECommitEventAtomicPacking(t *testing.T) {
	// 1. Delete + commit + follow-up preedit (with hidden caret -1,-1) merges into one IMECommitEvent.
	ev, ok := waylandIMECommitEvent(9, textInputBatch{
		before: 2, after: 1, commit: "X", preedit: "拼", cursorBegin: -1, cursorEnd: -1,
	}, true)
	if !ok || ev.Session != 9 || !ev.FromComposition || ev.DeleteBefore != 2 || ev.DeleteAfter != 1 || ev.Text != "X" ||
		!ev.HasNextPreedit || !reflect.DeepEqual(ev.NextPreedit, platform.PreeditEvent{Session: 9, Text: "拼", HasSelection: false}) {
		t.Fatalf("packed atomic commit = %+v (ok=%v)", ev, ok)
	}

	// 2. Zero session, delete without valid surrounding, and pure preedit all return false.
	if _, ok := waylandIMECommitEvent(0, textInputBatch{commit: "X"}, true); ok {
		t.Fatal("zero session must not emit IMECommit")
	}
	if _, ok := waylandIMECommitEvent(9, textInputBatch{before: 2, preedit: "ni", cursorBegin: 2, cursorEnd: 2}, false); ok {
		t.Fatal("delete without valid surrounding should not emit IMECommit")
	}
	if _, ok := waylandIMECommitEvent(9, textInputBatch{preedit: "ni", cursorBegin: 0, cursorEnd: 2}, true); ok {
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

	s1 := &platform.TextInput{Session: 7, ID: ""}
	s1Same := &platform.TextInput{Session: 7, ID: "ax-7", SelStart: 1, SelEnd: 2}
	s2 := &platform.TextInput{Session: 8, ID: ""}

	if got := waylandSyncAction(0, s1); got != waylandSyncUpdate {
		t.Fatalf("initial Session sync action = %v, want waylandSyncUpdate", got)
	}
	if got := waylandSyncAction(7, s1Same); got != waylandSyncUpdate {
		t.Fatalf("same Session update = %v, want waylandSyncUpdate", got)
	}
	if got := waylandSyncAction(7, s2); got != waylandSyncSwitchSession {
		t.Fatalf("Session switch = %v, want waylandSyncSwitchSession", got)
	}
	if got := waylandSyncAction(7, &platform.TextInput{Session: 7, Secure: true}); got != waylandSyncDisable {
		t.Fatalf("Secure field = %v, want waylandSyncDisable", got)
	}
	if got := waylandSyncAction(7, &platform.TextInput{ID: "named-zero"}); got != waylandSyncDisable {
		t.Fatalf("Session==0 with non-empty ID = %v, want waylandSyncDisable", got)
	}

	a := platform.TextInput{Session: 7, ID: "ax-1", CaretX: 10, CaretH: 16}
	b := platform.TextInput{Session: 7, ID: "ax-2", CaretX: 10, CaretH: 16}
	c := platform.TextInput{Session: 7, ID: "ax-1", CaretX: 20, CaretH: 16}
	if !waylandTextInputSemanticEqual(a, b) {
		t.Fatal("ID-only difference must be semantically equal")
	}
	if waylandTextInputSemanticEqual(a, c) {
		t.Fatal("CaretX difference must not be semantically equal")
	}
}

func TestWaylandCommittedSurrounding(t *testing.T) {
	// 1. After atomic IMECommit with follow-up preedit, strip marked range from doc.Text.
	doc := platform.TextState{Text: "aéX拼", SelStart: 4, SelEnd: 7, MarkStart: 4, MarkEnd: 7}
	got := waylandCommittedSurrounding(doc, &platform.TextInput{Session: 1}, surroundingText{}, true)
	if !got.valid || got.text != "aéX" || got.cursor != 4 || got.anchor != 4 {
		t.Fatalf("afterCommit surrounding = %+v, want {aéX 4 4 true}", got)
	}

	// 2. Non-composing doc uses SelectionReversed directly (D4676, no TextLines(id)).
	plainFwd := platform.TextState{Text: "hello", SelStart: 1, SelEnd: 4, MarkStart: -1, MarkEnd: -1, SelectionReversed: false}
	got = waylandCommittedSurrounding(plainFwd, &platform.TextInput{Session: 1}, surroundingText{}, false)
	if !got.valid || got.text != "hello" || got.cursor != 4 || got.anchor != 1 {
		t.Fatalf("plain forward surrounding = %+v", got)
	}
	plainRev := platform.TextState{Text: "hello", SelStart: 1, SelEnd: 4, MarkStart: -1, MarkEnd: -1, SelectionReversed: true}
	got = waylandCommittedSurrounding(plainRev, &platform.TextInput{Session: 1}, surroundingText{}, false)
	if !got.valid || got.text != "hello" || got.cursor != 1 || got.anchor != 4 {
		t.Fatalf("plain reversed surrounding = %+v", got)
	}

	// 3. Pure preedit with valid fallback preserves fallback even when stale value.Text is non-empty.
	fb := surroundingText{text: "aéX", cursor: 4, anchor: 4, valid: true}
	staleVal := &platform.TextInput{Session: 1, Text: "stale-old-frame", SelStart: 0, SelEnd: 5}
	got = waylandCommittedSurrounding(doc, staleVal, fb, false)
	if got != fb {
		t.Fatalf("fallback surrounding rolled back to stale value.Text: got %+v, want %+v", got, fb)
	}

	// 4. Marked text during syncTextInput (fallback invalid) uses value.Text and respects SelectionReversed.
	val := &platform.TextInput{Session: 1, Text: "a中z", SelStart: 1, SelEnd: 4}
	docRev := platform.TextState{Text: "axz", MarkStart: 1, MarkEnd: 2, SelectionReversed: true}
	got = waylandCommittedSurrounding(docRev, val, surroundingText{}, false)
	if !got.valid || got.text != "a中z" || got.cursor != 1 || got.anchor != 4 {
		t.Fatalf("reversed marked surrounding = %+v", got)
	}

	// 5. Marked text with neither valid fallback nor TextInput returns invalid zero surrounding.
	if got := waylandCommittedSurrounding(docRev, nil, surroundingText{}, false); got.valid {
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
	extTI := &platform.TextInput{Session: 7, ChangeCause: platform.TextChangeExternal}
	imeTI := &platform.TextInput{Session: 7, ChangeCause: platform.TextChangeIME}
	noneTI := &platform.TextInput{Session: 7, ChangeCause: platform.TextChangeNone}

	if got := waylandDoneChangeCause(true, 1, 1, extTI, imeChangeInputMethod); got != imeChangeInputMethod {
		t.Fatalf("commit batch cause = %d, want %d", got, imeChangeInputMethod)
	}
	if got := waylandDoneChangeCause(false, 2, 2, extTI, imeChangeInputMethod); got != imeChangeInputMethod {
		t.Fatalf("same-seq pure preedit cause = %d, want %d", got, imeChangeInputMethod)
	}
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

func TestWaylandTrimSurroundingBoundaries(t *testing.T) {
	text := strings.Repeat("a🙂中", 1400)
	for _, offsets := range [][2]int{{0, 0}, {1, 1}, {5606, 5594}, {len(text), len(text)}, {5594, 5606}} {
		cursor, anchor := textRuneFloor(text, offsets[0]), textRuneFloor(text, offsets[1])
		got := trimSurrounding(text, offsets[0], offsets[1])
		if !got.valid || len(got.text) > maxSurroundingBytes || !utf8.ValidString(got.text) {
			t.Fatalf("invalid cropped surrounding (%d, %d), length %d", cursor, anchor, len(got.text))
		}
		start := cursor - got.cursor
		if start < 0 || start+len(got.text) > len(text) || got.text != text[start:start+len(got.text)] ||
			got.anchor != anchor-start {
			t.Fatalf("invalid offsets (%d, %d) in cropped document", got.cursor, got.anchor)
		}
	}
	if trimSurrounding(text, 0, len(text)).valid {
		t.Fatal("selection exceeding maxSurroundingBytes must not be advertised")
	}
}
