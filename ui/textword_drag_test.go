package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTextUnitDragAfterDocumentChange(t *testing.T) {
	// Both the word and paragraph end beyond short and inside a rune
	// of equal. All three documents can scroll past the viewport.
	const line = "abcdefghijklmnopq\n"
	short := strings.Repeat("a\n", 8)
	long := line + short
	equal := strings.Repeat("😀", 5) + short[2:]
	for _, clicks := range []int{2, 3} {
		for _, change := range []string{"shorter", "equal", "undo"} {
			for _, edge := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/%s/edge=%t", clicks, change, edge), func(t *testing.T) {
					value := long
					if change == "undo" {
						value = short
					}
					root := newView(func(*Cx) Element {
						return TextArea("f", value).Width(260).Height(76).OnChange(func(_ *Cx, s string) { value = s })
					})
					h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 140, ManualClock: true})
					defer h.Close()
					check := func(want string, c, a int) {
						t.Helper()
						if s, caret, anchor := h.FieldText("f"); s != want || caret != c || anchor != a {
							t.Fatalf("got %q (%d, %d), want %q (%d, %d)", s, caret, anchor, want, c, a)
						}
					}
					h.Focus("f")
					if change == "undo" {
						h.do(func() { h.w.selectText(0, 0) })
						h.Type(line)
					}
					box := contentOf(h, "f")
					x, y := box.X+8, box.Y+4
					h.do(func() {
						h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: x, Y: y, Clicks: clicks})
					})
					check(long, len(line)-3+clicks, 0)
					if edge {
						y += box.Height + 48
						h.MoveAt(x, y)
						var active bool
						h.do(func() { active = h.w.autoScrolling() })
						if !active {
							t.Fatal("edge drag did not arm auto-scroll")
						}
					}
					want, at := short, len(short)
					switch change {
					case "undo":
						must(t, h.Press("mod-z"))
						at = 0
					case "equal":
						want, at = equal, len(equal)
						update(h, root, func() { value = equal })
					case "shorter":
						update(h, root, func() { value = short })
					}
					check(want, at, at)
					scroll := placedScroll(h, "f")
					if edge {
						h.Advance(40 * time.Millisecond)
						check(want, at, at)
					}
					h.MoveAt(x+1, y)
					h.MoveAt(x+2, y)
					h.Advance(40 * time.Millisecond)
					check(want, at, at)
					if got := placedScroll(h, "f"); got != scroll {
						t.Fatalf("stale drag scrolled from %v to %v", scroll, got)
					}
					h.ReleaseAt(x+2, y)
					h.Type("z")
					typed := want[:at] + "z" + want[at:]
					check(typed, at+1, at+1)
					must(t, h.Press("shift-left"))
					must(t, h.Press("mod-c"))
					if got := h.Clipboard(); got != "z" {
						t.Fatalf("copied %q, want z", got)
					}
					must(t, h.Press("mod-x"))
					check(want, at, at)
					must(t, h.Press("mod-z"))
					check(typed, at, at+1)
					must(t, h.Press("mod-z"))
					check(want, at, at)
					noErrors(t, h)
				})
			}
		}
	}
}

func TestTextSelectionUnitEpochAndRollback(t *testing.T) {
	ed := &editState{text: "before", epoch: 1}
	press := ed.selectClicks(2, false, false)
	other := &editState{text: "后", epoch: 2}
	other.extendUnit(press, 0)
	if other.caret != 0 || other.anchor != 0 {
		t.Fatal("press survived editor replacement")
	}
	ed.record(editTyping)
	ed.insert("provisional")
	ed.finishEdit()
	press = ed.selectClicks(3, false, false)
	if !ed.rollbackPending("before") {
		t.Fatal("expected to restore the accepted text")
	}
	ed.extendUnit(press, 0)
	if ed.anchor != 0 || ed.caret != len("before") {
		t.Fatal("press survived rejection")
	}
}

func TestTextTripleClickParagraphAndDrag(t *testing.T) {
	const first = "one\u2028line\vbreak\fend\u2029"
	for _, sep := range []string{"\u2029", "\u0085", "\n", "\r", "\r\n", "\x1c", "\x1d", "\x1e"} {
		middle := "二" + sep
		last := "three\n"
		s := first + middle + sep + last
		ed := &editState{text: s, caret: len(first)}
		press := ed.selectClicks(3, true, false)
		check := func(want string, reverse bool) {
			t.Helper()
			if got := ed.selected(); got != want || (ed.caret < ed.anchor) != reverse {
				t.Fatalf("separator %q: selected %q (%d -> %d), want %q reverse=%v", sep, got, ed.anchor, ed.caret, want, reverse)
			}
		}
		check(middle, false)
		ed.extendUnit(press, len(first+middle+sep))
		check(middle+sep, false)
		ed.extendUnit(press, len("one"))
		check(first+middle, true)
		ed.move(len(first+middle), false)
		press = ed.selectClicks(3, true, false)
		check(sep, false)
		ed.extendUnit(press, len(first))
		check(middle+sep, true)
		ed.move(len(s), false)
		ed.selectClicks(3, true, false)
		check("", false)
	}
}
