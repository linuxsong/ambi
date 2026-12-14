package e2e

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/inputinject"
)

// TestInjectMultiLineScroll checks multi-line text scrolling (ADR-047 §7,
// D2003) with system input in a real window: wheel notches over an
// unfocused TextArea scroll it and reach the handlers further out only at
// its end, and the paging keys move the caret about a page, Shift
// extending the selection. macOS pages the caret with Option, as plain
// PageUp and PageDown only scroll there.
func TestInjectMultiLineScroll(t *testing.T) {
	const lines = 24 // inputprobe's notesLines
	a := start(t, "internal/cmd/inputprobe", "-multiline")
	a.hello(t)
	d := a.injector(t)
	mustInject(t, d.Activate())
	settle := func() { time.Sleep(250 * time.Millisecond) }
	find := func(t *testing.T, id string) *agent.Node {
		t.Helper()
		n := a.observe(t).Tree.Find(id)
		if n == nil {
			t.Fatalf("no element %s", id)
		}
		return n
	}
	focus := func(t *testing.T, what, want string) {
		t.Helper()
		if got := a.observe(t).Focus; got != want {
			t.Fatalf("%s: focus %q, want %q", what, got, want)
		}
	}
	// caretLine types a mark at the caret, reads the zero-based line it
	// landed on and deletes it again.
	caretLine := func(t *testing.T, what string) int {
		t.Helper()
		mustInject(t, d.Text("#"))
		settle()
		v := find(t, "probe/notes").Value
		i := strings.Index(v, "#")
		if i < 0 {
			t.Fatalf("%s: the typed mark is not in the notes:\n%s", what, v)
		}
		mustInject(t, d.Key(inputinject.KeyBackspace, 0))
		settle()
		return strings.Count(v[:i], "\n")
	}

	clickNode(t, d, find(t, "probe/field"))
	settle()
	focus(t, "click on the field", "probe/field")
	notes := find(t, "probe/notes")
	x, y := center(notes)
	before := wheels(t, find(t, "probe/wheels").Label)
	mustInject(t, d.Wheel(x, y, 0, 1))
	settle()
	if n := wheels(t, find(t, "probe/wheels").Label); n != before {
		t.Fatalf("a notch down over the notes at their top reached the probe's handler (%d wheels, want %d)", n, before)
	}
	// The notes pass the notches on once they reach their end.
	for i := 0; wheels(t, find(t, "probe/wheels").Label) == before; i++ {
		if i == 200 {
			t.Fatal("200 notches down over the notes did not reach the probe's handler")
		}
		mustInject(t, d.Wheel(x, y, 0, 1))
		time.Sleep(30 * time.Millisecond)
	}
	settle()
	focus(t, "the wheel over the unfocused notes", "probe/field")

	// A click at the top of the notes lands on a line the wheel scrolled in.
	mustInject(t, d.Click(x, notes.Bounds[1]+12, inputinject.ButtonLeft))
	settle()
	focus(t, "click at the top of the notes", "probe/notes")
	top := caretLine(t, "after the wheel")
	if top < lines/3 {
		t.Fatalf("a click at the top of the notes put the caret on line %d: the wheel did not scroll them to their end", top)
	}

	var page inputinject.Mods
	if runtime.GOOS == "darwin" {
		page = inputinject.ModAlt
	}
	mustInject(t, d.Key(inputinject.KeyPageUp, page))
	settle()
	if up := caretLine(t, "after PageUp"); top-up < 3 {
		t.Fatalf("PageUp moved the caret from line %d to %d, want about a page up", top, up)
	}
	count := strings.Count(find(t, "probe/notes").Value, "\n")
	mustInject(t, d.Key(inputinject.KeyPageDown, page|inputinject.ModShift))
	mustInject(t, d.Key(inputinject.KeyBackspace, 0))
	settle()
	if left := strings.Count(find(t, "probe/notes").Value, "\n"); count-left < 3 {
		t.Fatalf("Shift-PageDown then Backspace deleted %d line breaks, want about a page", count-left)
	}
}
