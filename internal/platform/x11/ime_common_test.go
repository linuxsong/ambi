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
	if !x11ShouldResetIM(platform.TextInputSession{}, false, 0, anon1) {
		t.Fatal("entering first field should schedule reset")
	}
	if x11ShouldResetIM(s1, false, 0, anon1Sel) {
		t.Fatal("selection/text update without CompositionResetSeq must not trigger blocking XmbResetIC")
	}
	if x11ShouldResetIM(s1, false, 0, anon1AX) {
		t.Fatal("attaching AX ID to same FieldKey must not trigger XmbResetIC")
	}
	if !x11ShouldResetIM(s1, false, 0, anon1Reset) {
		t.Fatal("CompositionResetSeq increment must trigger XmbResetIC")
	}
	if x11ShouldResetIM(s1, false, 1, anon1Reset) {
		t.Fatal("matching non-zero CompositionResetSeq must not trigger XmbResetIC")
	}
	if !x11ShouldResetIM(s1, false, 0, anon2) {
		t.Fatal("anonymous FieldKey switch must trigger XmbResetIC")
	}
	if !x11ShouldResetIM(s1, false, 0, anon1Secure) {
		t.Fatal("Secure toggle on must trigger XmbResetIC")
	}
	if !x11ShouldResetIM(s1, true, 0, anon1) {
		t.Fatal("Secure toggle off must trigger XmbResetIC")
	}
	if !x11ShouldResetIM(s1, false, 0, nil) {
		t.Fatal("clearing TextInput to nil must trigger XmbResetIC")
	}
}
