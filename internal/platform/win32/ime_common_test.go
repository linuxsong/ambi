package win32

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PreeditEvent(t *testing.T) {
	if got := win32PreeditEvent(7, "", 0); !reflect.DeepEqual(got, platform.PreeditEvent{Session: 7}) {
		t.Fatalf("empty preedit = %+v, want Session=7", got)
	}
	want := platform.PreeditEvent{Session: 9, Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got := win32PreeditEvent(9, "你好", 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-empty preedit = %+v, want %+v", got, want)
	}
}

func TestWin32PlanComposition(t *testing.T) {
	const sess = uint64(11)
	const sess2 = uint64(22)
	// 1. Simultaneous GCS_RESULTSTR | GCS_COMPSTR merges into one atomic IMECommitEvent.
	got := win32PlanComposition(sess, true, "今日", true, "は", len("は"), true)
	wantNext := platform.PreeditEvent{Session: sess, Text: "は", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got.action != win32IMECommit ||
		got.commit.Session != sess ||
		!got.commit.FromComposition ||
		got.commit.Text != "今日" ||
		!got.commit.HasNextPreedit ||
		!reflect.DeepEqual(got.commit.NextPreedit, wantNext) ||
		got.nextPreedit != "は" || got.nextCaret != 3 {
		t.Fatalf("result+comp plan = %+v", got)
	}

	// 2. Plain GCS_RESULTSTR emits atomic IMECommit without HasNextPreedit.
	got = win32PlanComposition(sess2, true, "你好", false, "", 0, true)
	if got.action != win32IMECommit || got.commit.Session != sess2 || !got.commit.FromComposition ||
		got.commit.Text != "你好" || got.commit.HasNextPreedit || got.nextPreedit != "" {
		t.Fatalf("result-only plan = %+v", got)
	}

	// 3. Empty sanitized result with follow-up comp emits Preedit.
	got = win32PlanComposition(sess, true, "", true, "ni", 2, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess, Text: "ni", SelStart: 2, SelEnd: 2, HasSelection: true}) {
		t.Fatalf("empty-result+comp plan = %+v", got)
	}

	// 4. Empty sanitized result without comp clears prior preedit, or is no-op if idle.
	got = win32PlanComposition(sess, true, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess}) {
		t.Fatalf("empty-result with prior preedit plan = %+v", got)
	}
	got = win32PlanComposition(sess, true, "", false, "", 0, false)
	if got.action != win32IMENoop {
		t.Fatalf("empty-result without prior preedit plan = %+v, want noop", got)
	}

	// 5. Comp-only and cancel-only (neither flag).
	got = win32PlanComposition(sess, false, "", true, "拼", 3, false)
	if got.action != win32IMEPreedit || got.preedit.Session != sess || got.preedit.Text != "拼" || !got.preedit.HasSelection {
		t.Fatalf("comp-only plan = %+v", got)
	}
	got = win32PlanComposition(sess, false, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Session: sess}) {
		t.Fatalf("cancel plan = %+v", got)
	}
}

func TestWin32SessionShouldReset(t *testing.T) {
	s1 := &platform.TextInput{Session: 100, ID: ""}
	s1Sel := &platform.TextInput{Session: 100, ID: "", SelStart: 1, SelEnd: 3, TextRev: 1}
	s1AX := &platform.TextInput{Session: 100, ID: "ax-100"}
	s2 := &platform.TextInput{Session: 101, ID: ""}
	s1Secure := &platform.TextInput{Session: 100, ID: "", Secure: true}
	namedZero := &platform.TextInput{Session: 0, ID: "named-only"}

	if got := win32SessionResetKindFor(0, false, s1); got != win32SessionChanged {
		t.Fatalf("entering first session = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(0, false, namedZero); got != win32SessionKeep {
		t.Fatalf("Session==0 with non-empty ID must stay inactive: got %v", got)
	}
	if got := win32SessionResetKindFor(100, false, s1Sel); got != win32SessionKeep {
		t.Fatalf("selection/text update within same Session = %v, want win32SessionKeep", got)
	}
	if got := win32SessionResetKindFor(100, false, s1AX); got != win32SessionKeep {
		t.Fatalf("attaching AX ID to same Session = %v, want win32SessionKeep", got)
	}
	if got := win32SessionResetKindFor(100, false, s2); got != win32SessionChanged {
		t.Fatalf("Session switch = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(100, false, s1Secure); got != win32SessionChanged {
		t.Fatalf("Secure toggle on = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(0, true, s1); got != win32SessionChanged {
		t.Fatalf("Secure toggle off = %v, want win32SessionChanged", got)
	}
	if got := win32SessionResetKindFor(100, false, nil); got != win32SessionChanged {
		t.Fatalf("clearing TextInput to nil = %v, want win32SessionChanged", got)
	}
}
