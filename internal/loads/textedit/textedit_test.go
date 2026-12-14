package textedit

import (
	"runtime"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/ui"
)

// latinText and cjkText are what the benchmarks type, a character a frame.
// Every keystroke makes a value the area has not laid out before, as typing
// does.
const (
	latinText = "The caret moves after every edit and the paragraph wraps again. "
	cjkText   = "每次编辑之后重新计算换行，长文档的编辑延迟不应超过一帧。"
)

// BenchmarkTextEdit measures a keystroke in the 5000-line document, with
// the caret about halfway down:
//
//   - type/latin, type/cjk: one character inserted at the caret;
//   - select: Shift+Down or Shift+Up extends or shrinks the selection by a
//     line, ten lines down and back;
//   - delete: Backspace removes the character before the caret.
func BenchmarkTextEdit(b *testing.B) {
	typing := func(s string) func(*ui.Headless) func() {
		return func(h *ui.Headless) func() {
			i := 0
			return func() {
				r, n := utf8.DecodeRuneInString(s[i:])
				h.Type(string(r))
				if i += n; i == len(s) {
					i = 0
				}
			}
		}
	}
	for _, c := range []struct {
		name string
		step func(*ui.Headless) func()
	}{
		{"type/latin", typing(latinText)},
		{"type/cjk", typing(cjkText)},
		{"select", func(h *ui.Headless) func() {
			i := 0
			return func() {
				key := "shift-down"
				if i%20 >= 10 {
					key = "shift-up"
				}
				i++
				press(b, h, key)
			}
		}},
		{"delete", func(h *ui.Headless) func() { return func() { press(b, h, "backspace") } }},
	} {
		b.Run(c.name, func(b *testing.B) {
			h := middle(b, NewDoc(1, Lines))
			defer h.Close()
			bench(b, h, c.step(h))
		})
	}
}

// middle opens d headless and clicks into the area, then moves the caret
// down d.lines*3/4 visual lines, about halfway through the document, and to
// the start of its line; the area scrolls to keep the caret in view. (A
// wheel scroll leaves the caret where it was, and the keys that jump,
// Control-Home and Control-End or Command-Up and Command-Down on macOS,
// reach only the text's ends.)
func middle(tb testing.TB, d *Doc) *ui.Headless {
	h := ui.NewHeadless(d, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	h.ClickAt(Width/2, 40)
	if h.Focused() != "doc" {
		tb.Fatalf("focus is on %q, want doc", h.Focused())
	}
	for range d.lines * 3 / 4 {
		press(tb, h, "down")
	}
	press(tb, h, lineStart)
	return h
}

// lineStart is the key that moves the caret to the start of its visual
// line.
var lineStart = map[bool]string{true: "mod-left", false: "home"}[runtime.GOOS == "darwin"]

// caret returns the byte offset of the caret in d, found by typing a mark
// there and deleting it.
func caret(tb testing.TB, h *ui.Headless, d *Doc) int {
	before := d.Text()
	h.Type("☃") // the generator never writes it
	i := strings.Index(d.Text(), "☃")
	press(tb, h, "backspace")
	if i < 0 || d.Text() != before {
		tb.Fatal("could not find the caret")
	}
	return i
}

func press(tb testing.TB, h *ui.Headless, keys string) {
	if err := h.Press(keys); err != nil {
		tb.Fatal(err)
	}
}

func bench(b *testing.B, h *ui.Headless, step func()) {
	for range 20 {
		step()
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		step()
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) > 0 {
		b.Fatal(errs)
	}
}

func TestDocument(t *testing.T) {
	doc := newDocument(1, Lines)
	if n := strings.Count(doc, "\n") + 1; n != Lines {
		t.Fatalf("%d lines, want %d", n, Lines)
	}
	if doc != newDocument(1, Lines) {
		t.Fatal("the same seed made different documents")
	}
	if doc == newDocument(2, Lines) {
		t.Fatal("different seeds made the same document")
	}
	var blank, han, latin, mixed, long int
	for line := range strings.Lines(doc) {
		line = strings.TrimSuffix(line, "\n")
		h := strings.IndexFunc(line, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
		l := strings.IndexFunc(line, func(r rune) bool { return r < utf8.RuneSelf && unicode.IsLetter(r) }) >= 0
		switch {
		case line == "":
			blank++
		case h && l:
			mixed++
		case h:
			han++
		case l:
			latin++
		}
		// Wider than the area: about 55 Chinese or 120 Latin characters.
		if utf8.RuneCountInString(line) > 120 || h && utf8.RuneCountInString(line) > 60 {
			long++
		}
	}
	t.Logf("%d bytes: %d blank, %d Chinese, %d Latin, %d mixed, %d wrapping lines", len(doc), blank, han, latin, mixed, long)
	for what, n := range map[string]int{"blank": blank, "Chinese": han, "Latin": latin, "mixed": mixed} {
		if n < Lines/20 {
			t.Errorf("%d %s lines, want at least %d", n, what, Lines/20)
		}
	}
	if long < Lines/5 {
		t.Errorf("%d lines wider than the area, want at least %d", long, Lines/5)
	}
}

// TestTextEdit edits a short document the way the e2e sequence does: it
// types at the caret, deletes a selection, deletes two lines and undoes.
func TestTextEdit(t *testing.T) {
	d := NewDoc(3, 200)
	h := ui.NewHeadless(d, ui.HeadlessOptions{Width: Width, Height: Height, ManualClock: true})
	defer h.Close()
	area := h.Find("doc")
	if area == nil {
		t.Fatal("no text area doc")
	}
	if b := area.Bounds; b[2] < Width-40 || b[3] < Height-40 {
		t.Fatalf("doc is %v×%v, want it to fill the %v×%v window", b[2], b[3], Width, Height)
	}
	orig := d.Text()
	h.ClickAt(Width/2, 40)
	if h.Focused() != "doc" {
		t.Fatalf("clicking focused %q, want doc", h.Focused())
	}
	top := caret(t, h, d)
	for range 20 {
		press(t, h, "down")
	}
	at := caret(t, h, d)
	if at <= top || strings.Count(orig[top:at], "\n") < 5 {
		t.Fatalf("20 × Down moved the caret from byte %d to %d", top, at)
	}
	h.Type("Typed here.")
	if d.Text() != orig[:at]+"Typed here."+orig[at:] {
		t.Fatalf("typing did not insert at the caret (byte %d)", at)
	}
	for range 5 {
		press(t, h, "shift-left")
	}
	press(t, h, "backspace")
	if !strings.Contains(d.Text(), "Typed ") || strings.Contains(d.Text(), "Typed here.") {
		t.Fatal("Backspace did not delete the selected characters")
	}
	// Shift+Down moves by visual line, so two of them select at least two
	// lines' worth of text.
	before := len(d.Text())
	press(t, h, lineStart)
	press(t, h, "shift-down")
	press(t, h, "shift-down")
	press(t, h, "backspace")
	if n := before - len(d.Text()); n < 60 {
		t.Fatalf("deleting two selected lines removed %d bytes, want at least 60", n)
	}
	for range 10 {
		press(t, h, "mod-z")
	}
	if d.Text() != orig {
		t.Fatal("undo did not restore the document")
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	if s := d.Summary(); !strings.HasPrefix(s, "textedit: 200 lines, ") || strings.HasSuffix(s, " 0 edits") {
		t.Fatalf("summary %q", s)
	}
}
