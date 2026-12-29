package win32

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PreeditEvent(t *testing.T) {
	if got := win32PreeditEvent("", 0); !reflect.DeepEqual(got, platform.PreeditEvent{}) {
		t.Fatalf("empty preedit = %+v, want zero", got)
	}
	want := platform.PreeditEvent{Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got := win32PreeditEvent("你好", 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-empty preedit = %+v, want %+v", got, want)
	}
}

func TestWin32PlanComposition(t *testing.T) {
	// 1. Simultaneous GCS_RESULTSTR | GCS_COMPSTR merges into one atomic IMECommitEvent.
	got := win32PlanComposition(true, "今日", true, "は", len("は"), true)
	wantNext := platform.PreeditEvent{Text: "は", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got.action != win32IMECommit ||
		got.commit.Text != "今日" ||
		!got.commit.HasNextPreedit ||
		!reflect.DeepEqual(got.commit.NextPreedit, wantNext) ||
		got.nextPreedit != "は" || got.nextCaret != 3 {
		t.Fatalf("result+comp plan = %+v", got)
	}

	// 2. Plain GCS_RESULTSTR emits atomic IMECommit without HasNextPreedit.
	got = win32PlanComposition(true, "你好", false, "", 0, true)
	if got.action != win32IMECommit || got.commit.Text != "你好" || got.commit.HasNextPreedit || got.nextPreedit != "" {
		t.Fatalf("result-only plan = %+v", got)
	}

	// 3. Empty sanitized result with follow-up comp emits Preedit.
	got = win32PlanComposition(true, "", true, "ni", 2, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{Text: "ni", SelStart: 2, SelEnd: 2, HasSelection: true}) {
		t.Fatalf("empty-result+comp plan = %+v", got)
	}

	// 4. Empty sanitized result without comp clears prior preedit, or is no-op if idle.
	got = win32PlanComposition(true, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{}) {
		t.Fatalf("empty-result with prior preedit plan = %+v", got)
	}
	got = win32PlanComposition(true, "", false, "", 0, false)
	if got.action != win32IMENoop {
		t.Fatalf("empty-result without prior preedit plan = %+v, want noop", got)
	}

	// 5. Comp-only and cancel-only (neither flag).
	got = win32PlanComposition(false, "", true, "拼", 3, false)
	if got.action != win32IMEPreedit || got.preedit.Text != "拼" || !got.preedit.HasSelection {
		t.Fatalf("comp-only plan = %+v", got)
	}
	got = win32PlanComposition(false, "", false, "", 0, true)
	if got.action != win32IMEPreedit || !reflect.DeepEqual(got.preedit, platform.PreeditEvent{}) {
		t.Fatalf("cancel plan = %+v", got)
	}
}

func TestWin32SessionShouldReset(t *testing.T) {
	anon1 := &platform.TextInput{FieldKey: 100, ID: "", SelStart: 0, SelEnd: 0, CompositionResetSeq: 0}
	anon1Sel := &platform.TextInput{FieldKey: 100, ID: "", SelStart: 1, SelEnd: 3, TextRev: 1, CompositionResetSeq: 0}
	anon1AX := &platform.TextInput{FieldKey: 100, ID: "ax-100", CompositionResetSeq: 0}
	anon1Reset := &platform.TextInput{FieldKey: 100, ID: "", CompositionResetSeq: 1}
	anon2 := &platform.TextInput{FieldKey: 101, ID: "", CompositionResetSeq: 0}
	anon1Secure := &platform.TextInput{FieldKey: 100, ID: "", Secure: true}

	s1 := platform.TextInputSessionOf(anon1)
	if !win32SessionShouldReset(false, platform.TextInputSession{}, false, 0, anon1) {
		t.Fatal("entering first field must reset IME")
	}
	if win32SessionShouldReset(true, s1, false, 0, anon1Sel) {
		t.Fatal("selection/text update within same FieldKey must not reset IME")
	}
	if win32SessionShouldReset(true, s1, false, 0, anon1AX) {
		t.Fatal("attaching AX ID to same FieldKey must not reset IME")
	}
	if !win32SessionShouldReset(true, s1, false, 0, anon1Reset) {
		t.Fatal("CompositionResetSeq bump must reset IME")
	}
	if win32SessionShouldReset(true, s1, false, 1, anon1Reset) {
		t.Fatal("matching non-zero CompositionResetSeq must not reset IME")
	}
	if !win32SessionShouldReset(true, s1, false, 0, anon2) {
		t.Fatal("anonymous FieldKey switch must reset IME")
	}
	if !win32SessionShouldReset(true, s1, false, 0, anon1Secure) {
		t.Fatal("Secure toggle on must reset IME")
	}
	if !win32SessionShouldReset(true, s1, true, 0, anon1) {
		t.Fatal("Secure toggle off must reset IME")
	}
	if !win32SessionShouldReset(true, s1, false, 0, nil) {
		t.Fatal("clearing TextInput to nil must reset IME")
	}
}
