package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func refErrors(h *Headless) string { return fmt.Sprint(h.Errors()) }

// Focus and ScrollIntoView through a Ref reach the element without its
// full ID; ID reports the full ID.
func TestRefFocusAndScrollIntoView(t *testing.T) {
	var field, row Ref
	var text string
	v := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column().Height(100).OverflowYScroll()
		for i := 0; i < 20; i++ {
			r := Div().ID(fmt.Sprint("r", i)).Height(40).Shrink(0)
			if i == 15 {
				r.Ref(&row)
			}
			col.Child(r)
		}
		return Div().ID("app").Column().
			Child(TextField("q", text).OnChange(func(_ *Cx, s string) { text = s }).Ref(&field)).
			Child(Button("go", "Go").OnClick(func(cx *Cx) { field.Focus(cx); row.ScrollIntoView(cx, ScrollOptions{}) })).
			Child(col)
	})
	h := headless(t, v)
	if field.ID() != "app/q" || row.ID() != "app/col/r15" {
		t.Fatalf("IDs %q %q", field.ID(), row.ID())
	}
	if err := h.Click("app/go"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/q" {
		t.Fatalf("focus %q", f)
	}
	b := h.Find(row.ID()).Bounds
	c := h.Find("app/col").Bounds
	if b[1] < c[1] || b[1]+b[3] > c[1]+c[3]+0.5 {
		t.Fatalf("row %v not inside %v", b, c)
	}
	noErrors(t, h)
}

// The element may be added by the handler that asks for it: a dialog and
// an anchored popover.
func TestRefElementAddedBySameHandler(t *testing.T) {
	var dlgField, popField Ref
	var a, b string
	dialog, popover := false, false
	v := newView(func(cx *Cx) Element {
		trigger := Div().ID("trigger").Child(Button("pop", "Pop").OnClick(func(cx *Cx) {
			popover = true
			popField.Focus(cx)
		}))
		if popover {
			trigger.Child(Anchored(Div().ID("menu").Child(TextField("f", b).OnChange(func(_ *Cx, s string) { b = s }).Ref(&popField))).
				OnDismiss(func(cx *Cx) { popover = false }))
		}
		root := Div().ID("app").Column().
			Child(Button("open", "Open").OnClick(func(cx *Cx) {
				dialog = true
				dlgField.Focus(cx)
			})).
			Child(trigger)
		if dialog {
			root.Child(Overlay("dlg").Child(Div().ID("card").
				Child(Button("first", "First")).
				Child(TextField("name", a).OnChange(func(_ *Cx, s string) { a = s }).Ref(&dlgField)).
				Child(Button("close", "Close").OnClick(func(cx *Cx) { dialog = false }))))
		}
		return root
	})
	h := headless(t, v)
	if dlgField.ID() != "" {
		t.Fatalf("ID before the dialog: %q", dlgField.ID())
	}
	if err := h.Click("app/trigger/pop"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/trigger/menu/f" || popField.ID() != f {
		t.Fatalf("popover focus %q, ref %q", f, popField.ID())
	}
	if err := h.Click("app/open"); err != nil {
		t.Fatal(err)
	}
	// Not the dialog's first focusable element: the Ref wins.
	if f := h.Focused(); f != "app/dlg/card/name" || dlgField.ID() != f {
		t.Fatalf("dialog focus %q, ref %q", f, dlgField.ID())
	}
	h.Type("Ada")
	if a != "Ada" {
		t.Fatalf("typed %q", a)
	}
	if err := h.Click("app/dlg/card/close"); err != nil {
		t.Fatal(err)
	}
	if dlgField.ID() != "" {
		t.Fatalf("ID after closing: %q", dlgField.ID())
	}
	noErrors(t, h)
}

// Wrapping the content in a new parent with an ID changes every full ID;
// a Ref keeps working, also when the handler that focuses changes the
// nesting.
func TestRefSurvivesNestingChange(t *testing.T) {
	var field Ref
	var text string
	wrapped := false
	v := newView(func(cx *Cx) Element {
		work := Div().ID("work").Child(TextField("query", text).OnChange(func(_ *Cx, s string) { text = s }).Ref(&field))
		var content Element = work
		if wrapped {
			content = Div().ID("main").Child(work)
		}
		return Div().ID("app").Column().
			Child(Button("focus", "Focus").OnClick(func(cx *Cx) { field.Focus(cx) })).
			Child(Button("wrap", "Wrap").OnClick(func(cx *Cx) { wrapped = !wrapped; field.Focus(cx) })).
			Child(content)
	})
	h := headless(t, v)
	if err := h.Click("app/focus"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/work/query" {
		t.Fatalf("focus %q", f)
	}
	if err := h.Click("app/wrap"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/main/work/query" || field.ID() != f {
		t.Fatalf("after wrapping: focus %q, ref %q", f, field.ID())
	}
	if err := h.Click("app/focus"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/main/work/query" {
		t.Fatalf("focus %q", f)
	}
	noErrors(t, h)
}

// refPane is a reusable view whose field is focused by its parent.
type refPane struct {
	draft string
	field Ref
}

func (p *refPane) Render(cx *Cx) Element {
	return Div().ID("conv").Child(TextField("composer", p.draft).OnChange(func(_ *Cx, s string) { p.draft = s }).Ref(&p.field)).
		Child(Button("self", "Self").OnClick(func(cx *Cx) { p.field.Focus(cx) }))
}

func TestRefInEmbeddedView(t *testing.T) {
	pane := &refPane{}
	v := newView(func(cx *Cx) Element {
		return Div().ID("chat").Column().
			Child(Button("reply", "Reply").OnClick(func(cx *Cx) { pane.field.Focus(cx) })).
			Child(Div().ID("panel").Child(Embed(pane)))
	})
	h := headless(t, v)
	if err := h.Click("chat/reply"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "chat/panel/conv/composer" || pane.field.ID() != f {
		t.Fatalf("focus %q, ref %q", f, pane.field.ID())
	}
	h.Focus("")
	if err := h.Click("chat/panel/conv/self"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "chat/panel/conv/composer" {
		t.Fatalf("focus %q", f)
	}
	noErrors(t, h)
}

// A removed element: ID is "" and requests report errors.
func TestRefRemovedElement(t *testing.T) {
	var field, list Ref
	var text string
	shown := true
	v := newView(func(cx *Cx) Element {
		root := Div().ID("app").Column().
			Child(Button("hide", "Hide").OnClick(func(cx *Cx) { shown = false; field.Focus(cx) })).
			Child(Button("again", "Again").OnClick(func(cx *Cx) {
				field.Focus(cx)
				field.ScrollIntoView(cx, ScrollOptions{})
				list.ScrollToIndex(cx, 3, ScrollOptions{})
				list.ScrollTo(cx, 10, ScrollOptions{})
			}))
		if shown {
			root.Child(TextField("f", text).OnChange(func(_ *Cx, s string) { text = s }).Ref(&field))
		}
		return root
	})
	h := headless(t, v)
	if err := h.Click("app/hide"); err != nil {
		t.Fatal(err)
	}
	if field.ID() != "" {
		t.Fatalf("ID of a removed element: %q", field.ID())
	}
	if f := h.Focused(); f != "" {
		t.Fatalf("focus %q", f)
	}
	errs := refErrors(h)
	if !strings.Contains(errs, `Focus: Ref is not attached to any element (last attached to "app/f")`) {
		t.Fatalf("errors = %s", errs)
	}
	if err := h.Click("app/again"); err != nil {
		t.Fatal(err)
	}
	errs = refErrors(h)
	for _, want := range []string{"Focus: Ref is not attached to any element (not rendered", "ScrollIntoView: Ref", "ScrollToIndex: Ref", "ScrollTo: Ref"} {
		if !strings.Contains(errs, want) {
			t.Fatalf("missing %q in %s", want, errs)
		}
	}
}

// A Ref names one element: attaching it twice in a frame fails the build
// like a duplicate ID; inside List rows it may go on one row.
func TestRefDuplicateAndListRows(t *testing.T) {
	items := []rowItem{{id: 0}, {id: 1}, {id: 2}, {id: 3}}
	var edit Ref
	editing, everyRow := 2, false
	v := newView(func(cx *Cx) Element {
		return Div().ID("app").Column().
			Child(List("rows", Slice(items, func(r rowItem) string { return fmt.Sprint(r.id) }),
				func(cx *Cx, r rowItem, i int) Element {
					b := Button("edit", "Edit")
					if everyRow || r.id == editing {
						b.Ref(&edit)
					}
					return b
				}).RowHeight(30).Grow(1)).
			Child(Button("all", "All").OnClick(func(cx *Cx) { everyRow = true }))
	})
	h := headless(t, v)
	if edit.ID() != "app/rows/2/edit" {
		t.Fatalf("ID %q", edit.ID())
	}
	noErrors(t, h)
	if err := h.Click("app/all"); err != nil {
		t.Fatal(err)
	}
	errs := refErrors(h)
	if !strings.Contains(errs, `Ref attached to two elements, "app/rows/0/edit" and "app/rows/1/edit"`) {
		t.Fatalf("errors = %s", errs)
	}
	// The failed frame was not presented: the old one stays.
	if edit.ID() != "app/rows/2/edit" {
		t.Fatalf("ID %q", edit.ID())
	}
}

func TestRefNeedsID(t *testing.T) {
	var r Ref
	v := newView(func(cx *Cx) Element { return Div().ID("app").Child(Text("x").Ref(&r)) })
	h := headless(t, v)
	if errs := refErrors(h); !strings.Contains(errs, `element with a Ref under "app" needs an ID`) {
		t.Fatalf("errors = %s", errs)
	}
}

// List and Table Refs: ScrollToIndex (also for a list added by the same
// handler) and focus; a Table Ref names its rows list.
func TestRefListAndTable(t *testing.T) {
	items := make([]rowItem, 1000)
	for i := range items {
		items[i].id = i
	}
	key := func(r rowItem) string { return fmt.Sprint(r.id) }
	var list, table, log Ref
	shown := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("app").Column().
			Child(Button("show", "Show").OnClick(func(cx *Cx) {
				shown = true
				list.ScrollToIndex(cx, 999, ScrollOptions{})
				table.ScrollToIndex(cx, 500, ScrollOptions{})
				table.Focus(cx)
			})).
			Child(Button("bottom", "Bottom").OnClick(func(cx *Cx) { log.ScrollTo(cx, float32(math.Inf(1)), ScrollOptions{}) }))
		logBox := Div().ID("log").Column().Height(60).OverflowYScroll().Ref(&log)
		for i := 0; i < 10; i++ {
			logBox.Child(Div().ID(fmt.Sprint("l", i)).Height(20).Shrink(0))
		}
		root.Child(logBox)
		if shown {
			root.Child(Div().ID("panes").Row().Grow(1).
				Child(List("list", Slice(items, key), func(cx *Cx, r rowItem, i int) Element {
					return Text(fmt.Sprint("row ", r.id)).ID("t")
				}).RowHeight(20).Grow(1).Ref(&list)).
				Child(Table("tbl", Slice(items, key),
					TextCol("n", "N", func(r rowItem) string { return fmt.Sprint(r.id) })).Grow(1).
					OnSelect(func(cx *Cx, i int) {}).Ref(&table)))
		}
		return root
	})
	h := headless(t, v)
	if err := h.Click("app/show"); err != nil {
		t.Fatal(err)
	}
	if list.ID() != "app/panes/list" || table.ID() != "app/panes/tbl/rows" {
		t.Fatalf("IDs %q %q", list.ID(), table.ID())
	}
	if h.Find("app/panes/list/999/t") == nil {
		t.Fatal("list row 999 not built")
	}
	if h.Find("app/panes/tbl/rows/500") == nil {
		t.Fatal("table row 500 not built")
	}
	if f := h.Focused(); f != "app/panes/tbl/rows" {
		t.Fatalf("focus %q", f)
	}
	if err := h.Click("app/bottom"); err != nil {
		t.Fatal(err)
	}
	if b := h.Find("app/log/l9").Bounds; b[1]+b[3] > h.Find("app/log").Bounds[1]+60.5 {
		t.Fatalf("log not at the bottom: l9 %v", b)
	}
	noErrors(t, h)
}

// The latest focus request wins, whether by ID or by Ref; a Ref on an
// element that cannot take focus is reported.
func TestRefFocusOrderAndUnfocusable(t *testing.T) {
	var field, label Ref
	var text string
	v := newView(func(cx *Cx) Element {
		return Div().ID("app").Column().
			Child(TextField("f", text).OnChange(func(_ *Cx, s string) { text = s }).Ref(&field)).
			Child(Text("hello").ID("label").Ref(&label)).
			Child(Button("a", "A").OnClick(func(cx *Cx) { field.Focus(cx); cx.Focus("app/b") })).
			Child(Button("b", "B").OnClick(func(cx *Cx) { cx.Focus("app/a"); field.Focus(cx) })).
			Child(Button("c", "C").OnClick(func(cx *Cx) { label.Focus(cx) }))
	})
	h := headless(t, v)
	if err := h.Click("app/a"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/b" {
		t.Fatalf("focus %q, want app/b", f)
	}
	if err := h.Click("app/b"); err != nil {
		t.Fatal(err)
	}
	if f := h.Focused(); f != "app/f" {
		t.Fatalf("focus %q, want app/f", f)
	}
	noErrors(t, h)
	if err := h.Click("app/c"); err != nil {
		t.Fatal(err)
	}
	if errs := refErrors(h); !strings.Contains(errs, `Focus: "app/label" (Ref) cannot take focus`) {
		t.Fatalf("errors = %s", errs)
	}
}

// A focus request made while a press or Tab closes a layer (its OnDismiss
// gives the focus back) does not undo the focus the press or Tab gave.
func TestRefFocusNotReplayedAfterPress(t *testing.T) {
	for _, tc := range []struct {
		name string
		move func(h *Headless) error
		want string
	}{
		{"press", func(h *Headless) error { return h.Click("app/b") }, "app/b"},
		{"tab", func(h *Headless) error { h.Focus("app/host/menu/x"); return h.Press("shift-tab") }, "app/b"},
		{"partial-forward", func(h *Headless) error {
			h.SetSystemPreferences(SystemPreferences{FullKeyboardAccess: false})
			h.Focus("app/host/menu/x")
			return h.Press("tab")
		}, "app/a"},
		{"partial-reverse", func(h *Headless) error {
			h.Run(func(a *App) { a.SetFullKeyboardAccessOverride(false) })
			h.Focus("app/host/menu/x")
			return h.Press("shift-tab")
		}, "app/b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a, b Ref
			var ta, tb string
			open := true
			h := headless(t, newView(func(cx *Cx) Element {
				d := Div().ID("app").Column().
					Child(TextField("a", ta).OnChange(func(_ *Cx, s string) { ta = s }).Ref(&a)).
					Child(TextField("b", tb).OnChange(func(_ *Cx, s string) { tb = s }).Ref(&b))
				host := Div().ID("host")
				if open {
					host.Child(Anchored(Div().ID("menu").Child(Button("x", "X"))).Position(200, 0).OnDismiss(func(cx *Cx) {
						open = false
						if tc.want == "app/a" {
							b.Focus(cx)
						} else {
							a.Focus(cx)
						}
					}))
				}
				return d.Child(host)
			}))
			must(t, tc.move(h))
			if open {
				t.Fatal("layer not dismissed")
			}
			if f := h.Focused(); f != tc.want {
				t.Fatalf("focus %q, want %s", f, tc.want)
			}
			noErrors(t, h)
		})
	}
}

// A request for an element of the next frame gives way to a click made
// before that frame.
func TestRefFocusYieldsToEarlierClick(t *testing.T) {
	var field Ref
	var text, other string
	shown := false
	h := headless(t, newView(func(cx *Cx) Element {
		d := Div().ID("app").Column().
			Child(Button("open", "Open").OnClick(func(cx *Cx) { shown = true; field.Focus(cx) })).
			Child(TextField("other", other).OnChange(func(_ *Cx, s string) { other = s }))
		if shown {
			d.Child(TextField("field", text).OnChange(func(_ *Cx, s string) { text = s }).Ref(&field))
		}
		return d
	}))
	open, err := h.center("app/open")
	must(t, err)
	at, err := h.center("app/other")
	must(t, err)
	h.do(func() {
		for _, p := range []Point{open, at} {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
		}
	})
	h.Settle()
	if !shown {
		t.Fatal("button not clicked")
	}
	if f := h.Focused(); f != "app/other" {
		t.Fatalf("focus %q, want app/other", f)
	}
	noErrors(t, h)
}

func TestRefFocusDepthRejectionDoesNotReplay(t *testing.T) {
	var fields [maxPostCommitFocusDepth + 3]Ref
	h := headless(t, newView(func(*Cx) Element {
		root := Div().Column()
		for i := range fields {
			tf := TextField(fmt.Sprintf("f%d", i), "").Ref(&fields[i])
			root.Child(withTextBlur(tf, func(cx *Cx) bool {
				if next := i + 2; next < len(fields) {
					fields[next].Focus(cx)
				}
				return false
			}))
		}
		return root
	}))
	h.Focus("f0")
	h.Focus("f1")
	h.nextFrame()
	want := fields[maxPostCommitFocusDepth+1].ID()
	if got := h.Focused(); got != want || want == "" {
		t.Fatalf("focus after next frame = %q, want %q", got, want)
	}
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "depth exceeded 16") {
		t.Fatalf("expected one depth rejection, got %v", errs)
	}
}
