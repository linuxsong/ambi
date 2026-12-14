package ui

import (
	"testing"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/text"
)

// Editing bidirectional text (ADR-018 phase 2). The bundled Go fonts have
// no Hebrew: its letters lay out as .notdef boxes, which is enough to check
// order, alignment and caret movement.

type caretState struct {
	caret, anchor int
	x, y          float32 // the caret drawn by the last frame (logical px)
}

func caretOf(h *Headless, id string) (c caretState) {
	h.do(func() {
		n := h.w.presented.byID.get(id)
		ed := h.w.fieldEdit(n)
		c = caretState{ed.caret, ed.anchor, n.caret.X, n.caret.Y}
	})
	return c
}

func contentOf(h *Headless, id string) (r Rect) {
	h.do(func() { r = h.w.presented.byID.get(id).contentBox() })
	return r
}

// walkCaret presses key once for each offset in want, checking the caret
// lands there and, on the same line, moves on screen the key's way.
func walkCaret(t *testing.T, h *Headless, id, key string, want []int) {
	t.Helper()
	from := caretOf(h, id)
	for _, w := range want {
		h.Press(key)
		c := caretOf(h, id)
		if c.caret != w || c.y == from.y && (c.x > from.x) != (key == "right") {
			t.Fatalf("%s: caret %+v (from %+v), want %d", key, c, from, w)
		}
		from = c
	}
}

// caretStays checks that key leaves the caret where it is.
func caretStays(t *testing.T, h *Headless, id, key string) {
	t.Helper()
	from := caretOf(h, id)
	h.Press(key)
	if c := caretOf(h, id); c != from {
		t.Fatalf("%s moved the caret from %+v to %+v", key, from, c)
	}
}

// Arrow keys move the caret one character on screen across runs of both
// directions; Shift extends the selection the same way, and without it a
// selection collapses to its end on the arrow's side.
func TestBidiFieldArrows(t *testing.T) {
	value := "abc אבג def"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200))
	}))
	h.Click("f")
	h.Press("home")
	caretStays(t, h, "f", "left")
	walkCaret(t, h, "f", "right", []int{1, 2, 3, 4, 8, 6, 4, 11, 12, 13, 14})
	caretStays(t, h, "f", "right")
	walkCaret(t, h, "f", "left", []int{13, 12, 11, 10, 6, 8, 10, 3, 2, 1, 0})

	for range 5 {
		h.Press("shift-right")
	}
	if c := caretOf(h, "f"); c.caret != 8 || c.anchor != 0 {
		t.Fatalf("shift-right: %+v", c)
	}
	h.Press("left")
	if c := caretOf(h, "f"); c.caret != 0 || c.anchor != 0 {
		t.Fatalf("left collapses to the start: %+v", c)
	}
	h.Press("mod-a")
	h.Press("right")
	if c := caretOf(h, "f"); c.caret != len(value) || c.anchor != len(value) {
		t.Fatalf("right collapses to the end: %+v", c)
	}
}

// The caret follows typed text; End puts it at the line's end edge, which
// in "aש1" no offset reaches on its own (the digit sits between a and ש).
func TestBidiFieldTypingAndEnd(t *testing.T) {
	value := ""
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200))
	}))
	h.Click("f")
	h.Type("aש1")
	typed := caretOf(h, "f")
	var width float32
	h.do(func() { width = h.w.presented.byID.get("f").para.Lines[0].Width / h.w.scale })
	h.Press("end")
	end := caretOf(h, "f")
	cb := contentOf(h, "f")
	if typed.caret != len(value) || end.caret != len(value) || !(typed.x < end.x) || !within(end.x, cb.X+width, 1.5) {
		t.Fatalf("typed %+v, end %+v; want the end at %v", typed, end, cb.X+width)
	}
}

// A right-to-left field starts at its right edge and scrolls the other
// way; the arrows still move on screen, word moves go in reading order.
func TestBidiFieldRightToLeft(t *testing.T) {
	value := "אבג דהו"
	v := newView(func(cx *Cx) Element {
		return Div().Child(TextField("f", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200))
	})
	h := headless(t, v)
	h.Focus("f")
	h.Press("home")
	cb := contentOf(h, "f")
	right := cb.X + cb.Width
	if c := caretOf(h, "f"); c.caret != 0 || !within(c.x, right, 1.5) {
		t.Fatalf("home: %+v, want x %v", c, right)
	}
	caretStays(t, h, "f", "right")
	walkCaret(t, h, "f", "left", []int{2, 4, 6, 7, 9, 11, 13})
	caretStays(t, h, "f", "left")
	walkCaret(t, h, "f", "right", []int{11, 9, 7, 6, 4, 2, 0})

	word := "ctrl"
	if wordMod() == ModAlt {
		word = "alt"
	}
	h.Press(word + "-left")
	if c := caretOf(h, "f"); c.caret != len("אבג") {
		t.Fatalf("word left: %+v", c)
	}
	h.Press(word + "-right")
	if c := caretOf(h, "f"); c.caret != 0 {
		t.Fatalf("word right: %+v", c)
	}
	h.Press("mod-a")
	h.Press("left")
	if c := caretOf(h, "f"); c.caret != len(value) || c.anchor != len(value) {
		t.Fatalf("left collapses to the end: %+v", c)
	}

	mid := cb.Y + cb.Height/2
	h.ClickAt(right-1, mid)
	if c := caretOf(h, "f"); c.caret != 0 {
		t.Fatalf("click at the right: %+v", c)
	}
	h.ClickAt(cb.X+1, mid)
	if c := caretOf(h, "f"); c.caret != len(value) {
		t.Fatalf("click left of the text: %+v", c)
	}

	// Text wider than the field scrolls left to show its end.
	value = "אבג דהו זחט יכל מנס עפצ קרש תאב גדה וזח"
	h.do(func() { h.w.invalidate(v) })
	h.Focus("f")
	h.Press("end")
	if c := caretOf(h, "f"); c.caret != len(value) || c.x < cb.X || c.x > right {
		t.Fatalf("end of overflowing text: %+v in %v", c, cb)
	}
	h.Press("home")
	if c := caretOf(h, "f"); c.caret != 0 || !within(c.x, right, 1.5) {
		t.Fatalf("home of overflowing text: %+v, want x %v", c, right)
	}
}

// In a multi-line field each line aligns to its own start edge, the
// arrows go on to the next line past its end edge, and Up and Down keep
// the caret's x on screen.
func TestBidiTextArea(t *testing.T) {
	value := "אבג\nabc"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Child(TextArea("a", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Height(100))
	}))
	cb := contentOf(h, "a")
	h.ClickAt(cb.X+cb.Width-1, cb.Y+4)
	if c := caretOf(h, "a"); c.caret != 0 || !within(c.x, cb.X+cb.Width, 1.5) {
		t.Fatalf("click at the right of the first line: %+v", c)
	}
	caretStays(t, h, "a", "right")
	walkCaret(t, h, "a", "left", []int{2, 4, 6, 7})
	walkCaret(t, h, "a", "right", []int{8, 9, 10})
	caretStays(t, h, "a", "right")
	walkCaret(t, h, "a", "left", []int{9, 8, 7, 6})
	start := caretOf(h, "a") // the left end of the first line
	if start.x < cb.X+cb.Width/2 {
		t.Fatalf("the right-to-left line is not right-aligned: %+v", start)
	}
	h.Press("down")
	if c := caretOf(h, "a"); c.caret != len(value) {
		t.Fatalf("down from the first line's left end: %+v", c)
	}
	h.Press("up")
	if c := caretOf(h, "a"); c.caret != 6 || c.x != start.x {
		t.Fatalf("up from the end: %+v, want %+v", c, start)
	}
}

// The input method gets the part of a range of mixed directions where it
// starts, and the lines where they are drawn.
func TestBidiIMERect(t *testing.T) {
	value := "ab אבג\nאבג"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Child(TextArea("a", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Height(100))
	}))
	h.Focus("a")
	cb := contentOf(h, "a")
	var x, w float32
	var b0, b1 float32 // "b " of the range "b א", drawn apart from א
	h.do(func() {
		x, _, w, _, _ = h.w.imeRect(1, len("ab א"))
		p, _, _ := h.w.states["a"].area.blocks.Paragraph(0)
		gs := p.Lines[0].Glyphs
		s := h.w.scale
		b0, b1 = cb.X+gs[1].X/s, cb.X+(gs[2].X+gs[2].Advance)/s
	})
	if !within(x, b0, 1.5) || !within(x+w, b1, 1.5) {
		t.Fatalf("rect of \"b א\" at %v..%v, want %v..%v", x, x+w, b0, b1)
	}
	h.do(func() { x, _, _, _, _ = h.w.imeRect(len("ab אבג\n"), len("ab אבג\n")) })
	if !within(x, cb.X+cb.Width, 1.5) {
		t.Fatalf("start of the right-to-left line at %v, want %v", x, cb.X+cb.Width)
	}
}

// A right-to-left single-line field starts at its right edge for the
// input method, also while only its placeholder shows (ADR-022).
func TestBidiFieldIMERect(t *testing.T) {
	name, empty := "אבג", ""
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).
			Child(TextField("name", name).OnChange(func(_ *Cx, s string) { name = s }).Width(200)).
			Child(TextField("empty", empty).OnChange(func(_ *Cx, s string) { empty = s }).Placeholder("שם").Width(200))
	}))
	for _, id := range []string{"name", "empty"} {
		h.Focus(id)
		cb := contentOf(h, id)
		var x0, x1 float32
		var i int
		h.do(func() {
			x0, _, _, _, _ = h.w.imeRect(0, 0)
			x1, _, _, _, _ = h.w.imeRect(len(name), len(name))
			i = h.w.imeIndexAt(cb.X+cb.Width-1, cb.Y+cb.Height/2)
		})
		if !within(x0, cb.X+cb.Width, 1.5) || i != 0 {
			t.Fatalf("%s: start at %v (index %d at the right edge), want %v", id, x0, i, cb.X+cb.Width)
		}
		if id == "name" && x1 >= x0 {
			t.Fatalf("end at %v, not left of the start %v", x1, x0)
		}
	}
}

// A line broken inside a word of the other direction ends in its middle on
// screen; the arrows still walk every character of both lines.
func TestBidiTextAreaWrap(t *testing.T) {
	value := "abאבגדהוזחטי"
	h := headless(t, newView(func(cx *Cx) Element {
		return Div().Child(TextArea("a", value).OnChange(func(_ *Cx, s string) { value = s }).Width(88).Height(100))
	}))
	h.Focus("a")
	var lines []text.Line
	h.do(func() {
		p, _, _ := h.w.states["a"].area.blocks.Paragraph(0)
		lines = p.Lines
	})
	if len(lines) != 2 || lines[0].End != lines[1].Start || lines[0].End <= len("abא") {
		t.Fatalf("want the Hebrew word broken over two lines: %+v", lines)
	}
	// walk presses key until the caret is somewhere it has been (it
	// stopped, or goes round in a loop) and returns the number of moves.
	walk := func(key string) int {
		seen := map[caretState]bool{caretOf(h, "a"): true}
		for moves := 0; ; moves++ {
			h.Press(key)
			c := caretOf(h, "a")
			if seen[c] {
				return moves
			}
			seen[c] = true
		}
	}
	n := utf8.RuneCountInString(value)
	if moves := walk("left"); moves != n || caretOf(h, "a").caret != 0 {
		t.Fatalf("left: %d moves to %+v, want %d to the start", moves, caretOf(h, "a"), n)
	}
	// Right stops at the first line's end and the second line's start.
	if moves := walk("right"); moves != n+1 {
		t.Fatalf("right: %d moves to %+v, want %d", moves, caretOf(h, "a"), n+1)
	}
}

// The same empty paragraph resolves the painted caret and the IME rectangle,
// including the virtual line following a trailing newline.
func TestLayoutDirectionEmptyCaret(t *testing.T) {
	for _, tc := range []struct {
		value string
		// For a line break that keeps its bidi paragraph, the strong letter
		// still controls the empty line. Paragraph breaks use the UI fallback.
		inherits, rtl bool
	}{
		{"abc\n", true, false}, {"abc\u2029", true, false}, {"abc\u2028", false, false},
		{"א\u2028", false, true}, {"", true, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			value := tc.value
			h := headless(t, newView(func(cx *Cx) Element {
				return Div().Child(TextArea("field", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200).Height(100))
			}))
			h.Focus("field")
			h.do(func() {
				ed := h.w.fieldEdit(h.w.presented.byID.get("field"))
				ed.move(len(value), false)
				h.w.markDirty()
			})
			for _, d := range []LayoutDirection{LayoutDirectionRightToLeft, LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
				h.do(func() { h.w.handle.SetLayoutDirection(d) })
				h.Settle()
				cb := contentOf(h, "field")
				want := cb.X
				if tc.inherits && d == LayoutDirectionRightToLeft || !tc.inherits && tc.rtl {
					want += cb.Width
				}
				c := caretOf(h, "field")
				var x, y float32
				var ok bool
				h.do(func() { x, y, _, _, ok = h.w.imeRect(len(value), len(value)) })
				if !ok || !within(x, want, 1) || !within(c.x, x, 1) || !within(c.y, y, 1) {
					t.Fatalf("direction %v: caret %+v, IME (%g,%g,%v), want x %g", d, c, x, y, ok, want)
				}
			}
		})
	}
}
