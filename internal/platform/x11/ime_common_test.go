package x11

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11PreeditAndCommitEvents(t *testing.T) {
	if got := x11PreeditEvent(5, "", 0); !reflect.DeepEqual(got, platform.PreeditEvent{Session: 5}) {
		t.Fatalf("empty preedit = %+v, want Session=5", got)
	}
	want := platform.PreeditEvent{Session: 5, Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got := x11PreeditEvent(5, "你好", 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-empty preedit = %+v, want %+v", got, want)
	}
	wantCommit := platform.IMECommitEvent{Session: 5, FromComposition: true, Text: "世界"}
	if got := x11IMECommitEvent(5, "世界"); !reflect.DeepEqual(got, wantCommit) {
		t.Fatalf("commit event = %+v, want %+v", got, wantCommit)
	}
}

func TestX11ShouldResetIM(t *testing.T) {
	s1 := &platform.TextInput{Session: 5, ID: ""}
	s1Sel := &platform.TextInput{Session: 5, ID: "", SelStart: 2, SelEnd: 4, TextRev: 3}
	s1AX := &platform.TextInput{Session: 5, ID: "ax-5"}
	s2 := &platform.TextInput{Session: 6, ID: ""}
	s1Secure := &platform.TextInput{Session: 5, ID: "", Secure: true}
	namedZero := &platform.TextInput{Session: 0, ID: "named-only"}

	if got := x11IMResetKindFor(0, false, s1); got != x11IMResetSessionChanged {
		t.Fatalf("entering first session = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(0, false, namedZero); got != x11IMResetNone {
		t.Fatalf("Session==0 with non-empty ID must stay inactive: got %v", got)
	}
	if got := x11IMResetKindFor(5, false, s1Sel); got != x11IMResetNone {
		t.Fatalf("selection/text update within same Session = %v, want x11IMResetNone", got)
	}
	if got := x11IMResetKindFor(5, false, s1AX); got != x11IMResetNone {
		t.Fatalf("attaching AX ID to same Session = %v, want x11IMResetNone", got)
	}
	if got := x11IMResetKindFor(5, false, s2); got != x11IMResetSessionChanged {
		t.Fatalf("Session switch = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(5, false, s1Secure); got != x11IMResetSessionChanged {
		t.Fatalf("Secure toggle on = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(0, true, s1); got != x11IMResetSessionChanged {
		t.Fatalf("Secure toggle off = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(5, false, nil); got != x11IMResetSessionChanged {
		t.Fatalf("clearing TextInput to nil = %v, want x11IMResetSessionChanged", got)
	}
}
