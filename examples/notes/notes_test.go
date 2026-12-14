package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/ui"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, path string) (*Notes, *ui.Headless) {
	t.Helper()
	n, err := NewNotes(path)
	must(t, err)
	clock := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	n.now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	w := ui.NewHeadless(n, ui.HeadlessOptions{Width: 900, Height: 620})
	t.Cleanup(w.Close)
	return n, w
}

func listTitles(w *ui.Headless) []string {
	var out []string
	if l := w.Find("notes/sidebar/list"); l != nil {
		for _, row := range l.Children {
			for _, c := range row.Children {
				if c.Role == "button" {
					out = append(out, c.Label)
				}
			}
		}
	}
	return out
}

func TestNotesWorkflow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	n, w := open(t, path)
	if w.Find("notes/sidebar/empty") == nil {
		t.Fatal("empty state missing")
	}
	// Create two notes.
	must(t, w.Click("notes/sidebar/new"))
	if w.Focused() != n.titleField.ID() {
		t.Fatalf("focus %q", w.Focused())
	}
	must(t, w.Press("mod-a"))
	w.Type("Groceries")
	must(t, w.Click(n.bodyField.ID()))
	w.Type("milk")
	must(t, w.Press("enter"))
	w.Type("eggs")
	must(t, w.Click("notes/sidebar/new"))
	must(t, w.Press("mod-a"))
	w.Type("Ideas")
	if got := strings.Join(listTitles(w), "|"); got != "Ideas|Groceries" {
		t.Fatalf("list = %q", got)
	}
	// Search filters by body text.
	must(t, w.Click("notes/sidebar/search"))
	w.Type("eggs")
	if got := strings.Join(listTitles(w), "|"); got != "Groceries" {
		t.Fatalf("search = %q", got)
	}
	must(t, w.Click("notes/sidebar/list/1/item"))
	if v := w.Find(n.bodyField.ID()).Value; v != "milk\neggs" {
		t.Fatalf("body = %q", v)
	}
	must(t, w.Click("notes/sidebar/search"))
	must(t, w.Press("mod-a"))
	must(t, w.Press("backspace"))
	// Delete via the dialog.
	must(t, w.Click("notes/editor/delete"))
	if w.Focused() != "notes/confirm/cancel" {
		t.Fatalf("dialog focus %q", w.Focused())
	}
	must(t, w.Click("notes/confirm/confirm"))
	if got := strings.Join(listTitles(w), "|"); got != "Ideas" {
		t.Fatalf("after delete = %q", got)
	}
	// Persistence.
	again, err := NewNotes(path)
	must(t, err)
	if len(again.notes) != 1 || again.notes[0].Title != "Ideas" {
		t.Fatalf("reloaded %+v", again.notes)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestNewNoteDoesNotInheritUndoForEqualText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.json")
	n, w := open(t, path)
	must(t, w.Click("notes/sidebar/new"))
	fields := []*ui.Ref{&n.titleField, &n.bodyField}
	for _, field := range fields {
		w.Focus(field.ID())
		must(t, w.Press("end"))
		w.Type("x")
		must(t, w.Press("backspace"))
		// Verify the deletion can be undone in its own note, then repeat it.
		must(t, w.Press("mod-z"))
		if !strings.HasSuffix(w.Find(field.ID()).Value, "x") {
			t.Fatalf("missing undo history for %q", field.ID())
		}
		must(t, w.Press("backspace"))
	}
	must(t, w.Click("notes/sidebar/new"))
	if n.notes[0].Title != n.notes[1].Title || n.notes[0].Body != n.notes[1].Body {
		t.Fatal("notes must have identical text before undo")
	}
	want := slices.Clone(n.notes)
	for _, field := range fields {
		w.Focus(field.ID())
		must(t, w.Press("mod-z"))
	}
	if !slices.Equal(n.notes, want) {
		t.Errorf("undo changed notes: %+v", n.notes)
	}
	again, err := NewNotes(path)
	must(t, err)
	if !slices.Equal(again.notes, want) {
		t.Errorf("undo overwrote saved notes: %+v", again.notes)
	}
}

func TestNoteSwitchResetsBodyScroll(t *testing.T) {
	n, err := NewNotes("")
	must(t, err)
	first := strings.Repeat("First note line\n", 90)
	second := strings.Repeat("Second note line\n", 90)
	n.notes = []Note{{ID: 1, Title: "First", Body: first}, {ID: 2, Title: "Second", Body: second}}
	n.selected, n.nextID = 1, 3
	w := ui.NewHeadless(n, ui.HeadlessOptions{Width: 900, Height: 620})
	t.Cleanup(w.Close)

	checkTop := func(value string, wantTop bool) {
		t.Helper()
		body := n.bodyField.ID()
		node := w.Find(body)
		if node == nil || node.Value != value {
			t.Fatal("wrong note in the editor")
		}
		// Hit the first visible row, away from the overlaid scrollbar.
		w.ClickAt(node.Bounds[0]+16, node.Bounds[1]+16)
		_, caret, _ := w.FieldText(body)
		if atTop := caret <= strings.IndexByte(value, '\n'); atTop != wantTop {
			t.Fatalf("caret %d from click at the top of the editor, want first line = %t", caret, wantTop)
		}
	}
	checkTop(first, true)
	must(t, w.Press("shift-right"))
	_, caret, anchor := w.FieldText(n.bodyField.ID())
	if caret == anchor {
		t.Fatal("expected a selection before scrolling")
	}
	must(t, w.Scroll(n.bodyField.ID(), 320))
	must(t, w.Dispatch(SelectNote.With(1)))
	if _, gotCaret, gotAnchor := w.FieldText(n.bodyField.ID()); gotCaret != caret || gotAnchor != anchor {
		t.Fatalf("reopening the same note changed the selection: %d:%d to %d:%d", anchor, caret, gotAnchor, gotCaret)
	}
	checkTop(first, false)

	const secondRow = "notes/sidebar/list/2/item"
	must(t, w.RightClick(secondRow))
	must(t, w.Click(secondRow+"/menu/open"))
	checkTop(second, true)
	must(t, w.Scroll(n.bodyField.ID(), 320))
	checkTop(second, false)
	must(t, w.Click("notes/editor/delete"))
	must(t, w.Click("notes/confirm/confirm"))
	checkTop(first, true)

	must(t, w.Scroll(n.bodyField.ID(), 320))
	must(t, w.Click("notes/sidebar/new"))
	if node := w.Find(n.bodyField.ID()); node == nil || node.Value != "" || w.Focused() != n.titleField.ID() {
		t.Fatal("creating a note did not show the empty body and focus its title")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestNotesSplitterAndTheme(t *testing.T) {
	n, w := open(t, "")
	w.Run(func(app *ui.App) {})
	must(t, w.Click("notes/sidebar/new"))
	before := w.Find("notes/sidebar").Bounds[2]
	// Drag the splitter 100px to the right (headless pointer events).
	sp := w.Find("notes/splitter").Bounds
	x, y := sp[0]+sp[2]/2, sp[1]+sp[3]/2
	w.Drag(x, y, x+100, y)
	if got := w.Find("notes/sidebar").Bounds[2]; got != before+100 {
		t.Fatalf("sidebar %v -> %v", before, got)
	}
	must(t, w.Click("notes/editor/theme"))
	must(t, w.Click("notes/editor/theme/options/opt1"))
	if n.theme != 1 || w.Find("notes/editor/theme").Value != "Dark" {
		t.Fatal("theme not switched")
	}
}

func TestNoteContextMenu(t *testing.T) {
	n, w := open(t, "")
	must(t, w.Click("notes/sidebar/new"))
	must(t, w.Press("mod-a"))
	w.Type("First")
	must(t, w.Click("notes/sidebar/new"))
	must(t, w.Press("mod-a"))
	w.Type("Second")
	// Right click the first note: Open selects it.
	must(t, w.RightClick("notes/sidebar/list/1/item"))
	if n := w.Find("notes/sidebar/list/1/item/menu/open"); n == nil || n.Role != "menuitem" {
		t.Fatal("context menu not shown")
	}
	must(t, w.Click("notes/sidebar/list/1/item/menu/open"))
	if w.Find(n.titleField.ID()).Value != "First" || w.Find("notes/sidebar/list/1/item/menu") != nil {
		t.Fatal("open did not select the note or close the menu")
	}
	// An Agent opens the menu; End and Enter choose Delete…, which asks
	// for confirmation.
	c := w.Agent()
	_, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapInteract}})
	must(t, err)
	obs, err := c.Observe(agent.ObserveParams{})
	must(t, err)
	_, err = c.Act(agent.ActParams{Rev: obs.Rev, Target: "notes/sidebar/list/1/item", Op: agent.OpContextMenu})
	must(t, err)
	must(t, w.Press("end"))
	must(t, w.Press("enter"))
	if w.Focused() != "notes/confirm/cancel" {
		t.Fatalf("dialog focus %q", w.Focused())
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestNotesSplitterTouchAndCancel(t *testing.T) {
	n, w := open(t, "")
	w.Run(func(app *ui.App) {})
	must(t, w.Click("notes/sidebar/new"))
	before := w.Find("notes/sidebar").Bounds[2]

	sp := w.Find("notes/splitter").Bounds
	x, y := sp[0]+sp[2]/2, sp[1]+sp[3]/2
	w.TouchDown(1, x, y)
	w.TouchMove(1, x+80, y)
	mid := w.Find("notes/sidebar").Bounds[2]
	if mid != before+80 {
		t.Fatalf("touch drag sidebar width = %v, want %v", mid, before+80)
	}
	w.TouchCancel(1)
	if got := w.Find("notes/sidebar").Bounds[2]; got != mid || n.sidebar != mid {
		t.Fatalf("touch cancel altered sidebar width: bounds=%v state=%v want=%v", got, n.sidebar, mid)
	}
	// Normal drag afterward still works cleanly.
	sp = w.Find("notes/splitter").Bounds
	x, y = sp[0]+sp[2]/2, sp[1]+sp[3]/2
	w.Drag(x, y, x-40, y)
	if got := w.Find("notes/sidebar").Bounds[2]; got != mid-40 {
		t.Fatalf("mouse drag after cancel = %v, want %v", got, mid-40)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
