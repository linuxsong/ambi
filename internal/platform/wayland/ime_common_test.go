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

	if dis, rst := waylandSyncAction(platform.TextInputSession{}, 0, anon1); dis || rst {
		t.Fatalf("initial anonymous field sync action = (%v, %v), want (false, false)", dis, rst)
	}
	if dis, rst := waylandSyncAction(s1, 0, anon1Same); dis || rst {
		t.Fatalf("same anonymous field update = (%v, %v), want (false, false)", dis, rst)
	}
	if dis, rst := waylandSyncAction(s1, 0, anon1Reset); dis || !rst {
		t.Fatalf("CompositionResetSeq bump = (%v, %v), want (false, true)", dis, rst)
	}
	if dis, rst := waylandSyncAction(s1, 1, anon1Reset); dis || rst {
		t.Fatalf("matching non-zero CompositionResetSeq = (%v, %v), want (false, false)", dis, rst)
	}
	if dis, rst := waylandSyncAction(s1, 0, anon2); dis || !rst {
		t.Fatalf("anonymous FieldKey switch = (%v, %v), want (false, true)", dis, rst)
	}
	if dis, _ := waylandSyncAction(s1, 0, &platform.TextInput{FieldKey: 7, Secure: true}); !dis {
		t.Fatal("Secure field must disable")
	}
	if dis, _ := waylandSyncAction(s1, 0, &platform.TextInput{}); !dis {
		t.Fatal("FieldKey==0 && ID==\"\" must disable")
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

	// 3. Pure preedit with empty value.Text preserves valid fallback surrounding.
	fb := surroundingText{text: "abc", cursor: 3, anchor: 3, valid: true}
	got = waylandCommittedSurrounding(doc, &platform.TextInput{FieldKey: 1}, fb, false, nil)
	if got != fb {
		t.Fatalf("fallback surrounding = %+v, want %+v", got, fb)
	}

	// 4. Marked text during syncTextInput uses value.Text and respects SelectionReversed.
	val := &platform.TextInput{FieldKey: 1, Text: "a中z", SelStart: 1, SelEnd: 4}
	docRev := platform.TextState{Text: "axz", MarkStart: 1, MarkEnd: 2, SelectionReversed: true}
	got = waylandCommittedSurrounding(docRev, val, surroundingText{}, false, nil)
	if !got.valid || got.text != "a中z" || got.cursor != 1 || got.anchor != 4 {
		t.Fatalf("reversed marked surrounding = %+v", got)
	}
}
