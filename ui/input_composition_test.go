package ui

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestComposingDialogKeys(t *testing.T) {
	v := &dialogView{field: true, dismiss: true}
	h := openDialog(t, v)
	h.do(func() { h.w.preeditInput("ni", 2) })
	for _, key := range []string{"enter", "escape"} {
		must(t, h.Press(key))
		if !v.open || len(v.log) != 0 || v.name != "" || h.Focused() != "root/dlg/body/name" {
			t.Fatalf("%s during composition: open %v, log %v, value %q, focus %q", key, v.open, v.log, v.name, h.Focused())
		}
	}
	h.do(func() { h.w.preeditInput("", 0) })
	must(t, h.Press("enter"))
	if v.open || !slices.Equal(v.log, []string{"confirm", "dismiss"}) {
		t.Fatalf("Enter after composition: open %v, log %v", v.open, v.log)
	}
}

func TestComposingMenuAndLayerKeys(t *testing.T) {
	for _, surface := range []string{"menu", "layer"} {
		t.Run(surface, func(t *testing.T) {
			var value string
			var submitted, bubbled, bound, dismissed int
			v := newView(func(*Cx) Element {
				root := Div().Column().OnKeyDown(func(*Cx, KeyEvent) bool { bubbled++; return false }).
					On(menuBarTestBind.Handle(func(*Cx) error { bound++; return nil })).
					Child(TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).OnSubmit(func(*Cx) { submitted++ }))
				if surface == "menu" {
					root.Child(MenuBar())
				} else {
					root.Child(Anchored(Text("Popup").ID("popup")).OnDismiss(func(*Cx) { dismissed++ }))
				}
				return root
			})
			h := headless(t, v)
			id := "popup"
			if surface == "menu" {
				setMenuBarTestMenus(t, h, Menu{Title: "File", Items: []MenuItem{{Title: "Entry"}}})
				id = menuBarTestFirst + "/menu"
			}
			var err error
			h.Run(func(a *App) { err = a.BindKeys(Key("escape", menuBarTestBind), Key("enter", menuBarTestBind)) })
			must(t, err)
			h.Focus("field")
			h.do(func() {
				h.w.preeditInput("ni", 2)
				if surface == "menu" {
					// Model an already open menu while composition holds the field's focus.
					h.w.openMenu(menuBarTestFirst, h.w.states[menuBarTestFirst].menu, nil, true)
				}
			})
			for _, key := range []string{"enter", "escape"} {
				must(t, h.Press(key))
				if h.Focused() != "field" || h.Find(id) == nil || submitted != 0 || bubbled != 0 || bound != 0 || dismissed != 0 {
					t.Fatalf("%s: focus %q, popup %v, submitted %d bubbled %d bound %d dismissed %d",
						key, h.Focused(), h.Find(id) != nil, submitted, bubbled, bound, dismissed)
				}
			}
			h.do(func() { h.w.preeditInput("", 0) })
			want := "field"
			if surface == "menu" {
				want = id
			}
			if h.Focused() != want || h.Find(id) == nil {
				t.Fatalf("after composition: focus %q, want %q with popup open", h.Focused(), want)
			}
		})
	}
}

func TestComposingEditKeys(t *testing.T) {
	for _, kind := range []string{"TextField", "TextArea", "Editor"} {
		t.Run(kind, func(t *testing.T) {
			var value string
			change := func(_ *Cx, s string) { value = s }
			h := headless(t, newView(func(*Cx) Element {
				switch kind {
				case "TextField":
					return TextField("f", value).OnChange(change)
				case "TextArea":
					return TextArea("f", value).OnChange(change)
				default:
					return Editor("f", value).OnChange(change)
				}
			}))
			must(t, h.SetClipboardData(DataPackage{Text: "paste"}))
			h.Focus("f")
			h.Type("ab")
			must(t, h.Press("left"))
			h.do(func() { h.w.preeditInput("ni", 2) })
			for _, key := range []string{"backspace", "delete", "mod-z", "mod-v", "left", "shift-right", "mod-a"} {
				must(t, h.Press(key))
				s, caret, anchor := h.FieldText("f")
				if value != "ab" || s != "ab" || caret != 1 || anchor != 1 {
					t.Fatalf("%s: value %q, text %q, caret %d, anchor %d", key, value, s, caret, anchor)
				}
			}
			h.do(func() { h.w.preeditInput("", 0) })
			must(t, h.Press("mod-z"))
			if value != "" {
				t.Fatalf("undo after composition: %q", value)
			}
			noErrors(t, h)
		})
	}
}

func TestComposingFieldMenuTakesFocusAfterIME(t *testing.T) {
	const field = "dlg/body/name"
	const menu = field + "/menu"
	for _, tc := range []struct {
		name, commit, key  string
		submit, clearFirst bool
	}{
		{"cancel-submit", "", "enter", true, true},
		{"cancel-confirm", "", "enter", false, true},
		{"commit-escape", "你", "escape", true, true},
		{"commit-navigate", "你", "down", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := "abc"
			var submits, confirms, dismissals int
			h := headless(t, newView(func(*Cx) Element {
				name := TextField("name", value).OnChange(func(_ *Cx, s string) { value = s })
				if tc.submit {
					name.OnSubmit(func(*Cx) { submits++ })
				}
				return Div().Child(Dialog("dlg").Content(name).
					Confirm("Save", func(*Cx) { confirms++ }).OnDismiss(func(*Cx) { dismissals++ }))
			}))
			h.Focus(field)
			h.do(func() { h.w.preeditInput("ni", 2) })
			must(t, h.RightClick(field))
			for _, key := range []string{"enter", "escape", "down", "up", "pagedown", "pageup"} {
				must(t, h.Press(key))
				if h.Focused() != field || highlighted(h, menu) != "" {
					t.Fatalf("IME lost ownership on %s: focus %q highlight %q", key, h.Focused(), highlighted(h, menu))
				}
			}
			h.do(func() {
				if tc.clearFirst {
					h.w.preeditInput("", 0)
				}
				if tc.commit != "" {
					h.w.textInput(tc.commit)
				}
				// The first key can arrive before the next platform frame.
				h.w.key(platform.KeyEvent{Down: true, Key: tc.key})
			})
			if value != "abc"+tc.commit || submits != 0 || confirms != 0 || dismissals != 0 {
				t.Fatalf("value %q submits %d confirms %d dismissals %d", value, submits, confirms, dismissals)
			}
			if tc.key != "escape" {
				if h.Focused() != menu || h.Find(menu) == nil {
					t.Fatalf("after %s: focus %q, want open menu", tc.key, h.Focused())
				}
				if tc.key == "down" && highlighted(h, menu) != menu+"/paste" {
					t.Fatalf("Down highlighted %q", highlighted(h, menu))
				}
				must(t, h.Press("escape"))
			}
			if h.Find(menu) != nil || h.Focused() != field || dismissals != 0 {
				t.Fatalf("Escape: focus %q dismissals %d", h.Focused(), dismissals)
			}
			noErrors(t, h)
		})
	}
}

func TestComposingDismissedMenuDoesNotTakeFocus(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return TextField("field", "abc").OnChange(func(*Cx, string) {})
	}))
	h.Focus("field")
	h.do(func() { h.w.preeditInput("ni", 2) })
	must(t, h.Press("shift-f10"))
	if h.Find("field/menu") == nil {
		t.Fatal("context menu did not open")
	}
	h.do(func() {
		h.w.dismissTopLayer()
		h.w.preeditInput("", 0)
	})
	if h.Focused() != "field" || h.Find("field/menu") != nil {
		t.Fatalf("dismissed menu took focus: %q", h.Focused())
	}
	noErrors(t, h)
}
func TestComposingMultilineKeys(t *testing.T) {
	var area, document string
	var bubbled, bound int
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().OnKeyDown(func(*Cx, KeyEvent) bool { bubbled++; return false }).
			On(menuBarTestBind.Handle(func(*Cx) error { bound++; return nil })).
			Child(TextArea("area", area).OnChange(func(_ *Cx, s string) { area = s }), Editor("document", document).OnChange(func(_ *Cx, s string) { document = s }))
	}))
	var err error
	h.Run(func(a *App) {
		err = a.BindKeys(Key("enter", menuBarTestBind), Key("escape", menuBarTestBind), Key("shift-escape", menuBarTestBind))
	})
	must(t, err)
	for _, id := range []string{"area", "document"} {
		h.Focus(id)
		h.do(func() { h.w.preeditInput("ni", 2) })
		bubbled, bound = 0, 0
		must(t, h.Press("enter"))
		must(t, h.Press("escape"))
		if area != "" || document != "" || bubbled != 0 || bound != 0 || h.Focused() != id {
			t.Fatalf("%s: area %q, document %q, bubbled %d bound %d, focus %q", id, area, document, bubbled, bound, h.Focused())
		}
		must(t, h.Press("shift-escape"))
		if bubbled != 1 || bound != 1 {
			t.Fatalf("%s swallowed modified Escape: bubbled %d bound %d", id, bubbled, bound)
		}
		h.do(func() { h.w.preeditInput("", 0) })
	}
}

func TestComboboxCompositionRestoresSuggestions(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		v := &comboView{}
		h := headless(t, v)
		const id = "root/fruit"
		h.Focus(id)
		must(t, h.Press("down"))
		must(t, h.Press("down"))
		check := func(visible bool) {
			t.Helper()
			n := h.Find(id)
			if n.Expanded == nil || *n.Expanded != visible || (h.Find(id+"/suggestions") != nil) != visible {
				t.Fatalf("expected suggestion visibility %v, got %+v", visible, n)
			}
			if visible {
				if active := h.Find(id + "/suggestions/1"); active == nil || !active.Selected {
					t.Fatalf("lost highlighted suggestion: %+v", active)
				}
			}
		}
		check(true)
		h.do(func() { h.w.preeditInput("ni", 2) })
		must(t, h.Press("enter"))
		must(t, h.Press("escape"))
		check(false)
		h.do(func() { h.w.preeditInput("", 0) })
		check(true)
		if v.value != "" || len(v.log) != 0 || v.submitted != 0 || h.Focused() != id {
			t.Fatalf("value %q, log %v, submits %d, focus %q", v.value, v.log, v.submitted, h.Focused())
		}
	})
}

func TestComposingSearchFieldInScrollableList(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := intKeys(32)
		selected := 8
		var query string
		v := newView(func(*Cx) Element {
			return Div().Column().Child(List("list", Slice(items, rowKey), func(_ *Cx, r rowItem, i int) Element {
				if i == 8 {
					return SearchField("query", query).OnChange(func(_ *Cx, s string) { query = s }).Suggestions([]string{"Alpha", "Beta"})
				}
				return Text(rowKey(r))
			}).Height(100).RowHeight(25).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }))
		})
		h := headless(t, v)
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("list", 8, ScrollOptions{}) })
		h.Focus("list/8/query")
		before := placedScroll(h, "list").Y
		if before <= 0 {
			t.Fatalf("expected a scrolled list, got %v", before)
		}
		h.do(func() { h.w.preeditInput("ni", 2) })
		for _, key := range []string{"up", "down", "pagedown", "pageup"} {
			must(t, h.Press(key))
			if y := placedScroll(h, "list").Y; y != before || selected != 8 || h.Focused() != "list/8/query" {
				t.Fatalf("%s during composition: scroll %v (was %v), selected %d, focus %q", key, y, before, selected, h.Focused())
			}
		}
		h.do(func() { h.w.preeditInput("", 0) })
		must(t, h.Press("pagedown"))
		if h.Find("list/8/query/suggestions") == nil || selected != 8 {
			t.Fatalf("PageDown after composition must go to the suggestions first, selected %d", selected)
		}
		h.Focus("list")
		before = placedScroll(h, "list").Y
		must(t, h.Press("pagedown"))
		if placedScroll(h, "list").Y <= before || selected <= 8 {
			t.Fatalf("PageDown on the list: offset %v (was %v), selected %d", placedScroll(h, "list"), before, selected)
		}
		noErrors(t, h)
	})
}

func TestComposingFieldBeforeKeyboardScroll(t *testing.T) {
	var query string
	handled := false
	v := newView(func(*Cx) Element {
		return Div().Column().Child(Div().ID("scroll").Focusable().Column().Height(100).Shrink(0).OverflowYScroll().
			OnKeyDown(func(_ *Cx, e KeyEvent) bool { return handled && e.Key == KeyPageDown }).
			Child(Div().Height(120).Shrink(0), SearchField("query", query).OnChange(func(_ *Cx, s string) { query = s }), Div().Height(500).Shrink(0)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 140, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	setTestMotionMode(h, platform.MotionFull)
	h.Focus("scroll/query")
	testScrollTo(h, v, "scroll", 100, ScrollOptions{})
	h.do(func() { h.w.preeditInput("ni", 2) })
	for _, key := range []string{"up", "down", "pageup", "pagedown"} {
		must(t, h.Press(key))
		h.Advance(time.Second)
		if y := placedScroll(h, "scroll").Y; y != 100 {
			t.Fatalf("composing field: %s scrolled the viewport to %v", key, y)
		}
	}
	h.do(func() { h.w.preeditInput("", 0) })
	h.Focus("scroll")
	testScrollTo(h, v, "scroll", 100, ScrollOptions{})
	handled = true
	must(t, h.Press("pagedown"))
	h.Advance(time.Second)
	if y := placedScroll(h, "scroll").Y; y != 100 {
		t.Fatalf("handled PageDown reached keyboard scrolling: %v", y)
	}
	handled = false
	must(t, h.Press("pagedown"))
	h.Advance(25 * time.Millisecond)
	if y := placedScroll(h, "scroll").Y; y <= 100 || y >= 190 {
		t.Fatalf("unhandled PageDown should be moving towards 190, got %v", y)
	}
	h.Advance(time.Second)
	if y := placedScroll(h, "scroll").Y; y != 190 {
		t.Fatalf("PageDown settled at %v, want 190", y)
	}
	noErrors(t, h)
}
