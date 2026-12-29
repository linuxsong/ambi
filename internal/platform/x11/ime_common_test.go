package x11

import (
	"reflect"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11PreeditAndCommitEvents(t *testing.T) {
	if got := x11PreeditEvent("", 0); !reflect.DeepEqual(got, platform.PreeditEvent{}) {
		t.Fatalf("empty preedit = %+v, want zero", got)
	}
	want := platform.PreeditEvent{Text: "你好", SelStart: 3, SelEnd: 3, HasSelection: true}
	if got := x11PreeditEvent("你好", 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-empty preedit = %+v, want %+v", got, want)
	}
	if got := x11IMECommitEvent("世界"); !reflect.DeepEqual(got, platform.IMECommitEvent{Text: "世界"}) {
		t.Fatalf("commit event = %+v", got)
	}
}

func TestX11ShouldResetIM(t *testing.T) {
	anon1 := &platform.TextInput{FieldKey: 5, ID: "", SelStart: 0, SelEnd: 0, CompositionResetSeq: 0}
	anon1Sel := &platform.TextInput{FieldKey: 5, ID: "", SelStart: 2, SelEnd: 4, TextRev: 3, CompositionResetSeq: 0}
	anon1AX := &platform.TextInput{FieldKey: 5, ID: "ax-5", CompositionResetSeq: 0}
	anon1Reset := &platform.TextInput{FieldKey: 5, ID: "", CompositionResetSeq: 1}
	anon2 := &platform.TextInput{FieldKey: 6, ID: "", CompositionResetSeq: 0}
	anon1Secure := &platform.TextInput{FieldKey: 5, ID: "", Secure: true}

	s1 := platform.TextInputSessionOf(anon1)
	if got := x11IMResetKindFor(platform.TextInputSession{}, false, 0, anon1); got != x11IMResetSessionChanged {
		t.Fatalf("entering first field = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, anon1Sel); got != x11IMResetNone {
		t.Fatalf("selection/text update without CompositionResetSeq = %v, want x11IMResetNone", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, anon1AX); got != x11IMResetNone {
		t.Fatalf("attaching AX ID to same FieldKey = %v, want x11IMResetNone", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, anon1Reset); got != x11IMResetSameSession {
		t.Fatalf("CompositionResetSeq increment = %v, want x11IMResetSameSession", got)
	}
	if got := x11IMResetKindFor(s1, false, 1, anon1Reset); got != x11IMResetNone {
		t.Fatalf("matching non-zero CompositionResetSeq = %v, want x11IMResetNone", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, anon2); got != x11IMResetSessionChanged {
		t.Fatalf("anonymous FieldKey switch = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, anon1Secure); got != x11IMResetSessionChanged {
		t.Fatalf("Secure toggle on = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(s1, true, 0, anon1); got != x11IMResetSessionChanged {
		t.Fatalf("Secure toggle off = %v, want x11IMResetSessionChanged", got)
	}
	if got := x11IMResetKindFor(s1, false, 0, nil); got != x11IMResetSessionChanged {
		t.Fatalf("clearing TextInput to nil = %v, want x11IMResetSessionChanged", got)
	}
}
