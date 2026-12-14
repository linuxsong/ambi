package ui

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSearchFieldMethodSet(t *testing.T) {
	search, field := reflect.TypeFor[*SearchFieldElement](), reflect.TypeFor[*TextFieldElement]()
	for i := range search.Elem().NumField() {
		f := search.Elem().Field(i)
		if f.Anonymous && (f.Type == field || f.Type == field.Elem()) {
			t.Fatal("SearchFieldElement embeds TextFieldElement")
		}
	}
	if _, ok := search.MethodByName("Secure"); ok {
		t.Fatal("SearchFieldElement exposes Secure")
	}
	for i := range field.NumMethod() {
		m := field.Method(i)
		if m.Name == "Secure" {
			continue
		}
		s, ok := search.MethodByName(m.Name)
		if !ok || s.Type.NumIn() != m.Type.NumIn() || s.Type.NumOut() != 1 || s.Type.Out(0) != search {
			t.Fatalf("%s has incompatible search-field signature: %v", m.Name, s.Type)
		}
		for j := 1; j < m.Type.NumIn(); j++ {
			if s.Type.In(j) != m.Type.In(j) {
				t.Errorf("%s parameter %d: %v, want %v", m.Name, j, s.Type.In(j), m.Type.In(j))
			}
		}
	}
	if want := field.NumMethod() + 1; search.NumMethod() != want {
		t.Errorf("search field has %d methods, want %d (Suggestions and SuggestionContent replace Secure)", search.NumMethod(), want)
	}
}

func TestSearchFieldEscape(t *testing.T) { inModes(t, testSearchFieldEscape) }

func testSearchFieldEscape(t *testing.T, headless func(*testing.T, View) *Headless) {
	const id = "dlg/body/search"
	value, open := "original", true
	var events []string
	v := newView(func(*Cx) Element {
		root := Div().Column()
		if open {
			root.Child(Dialog("dlg").Title("Find records").
				Content(SearchField("search", value).Suggestions([]string{"a", "b"}).
					OnChange(func(_ *Cx, s string) { value = s; events = append(events, "change "+s) }).
					OnSubmit(func(*Cx) { events = append(events, "submit "+value) })).
				Confirm("OK", func(*Cx) { events = append(events, "confirm") }).
				OnDismiss(func(*Cx) { open = false }))
		}
		return root
	})
	h := headless(t, v)
	h.Focus(id)
	press := func(key string) { t.Helper(); must(t, h.Press(key)) }
	list := func() bool { return h.Find(id+"/suggestions") != nil }
	press("down")
	h.do(func() { h.w.preeditInput("ni", 2) })
	must(t, h.Click(id+"/clear"))
	if !h.w.composing || h.w.preedit != "ni" || h.Focused() != id || value != "original" || len(events) != 0 {
		t.Fatalf("clear during composition: preedit %q, focus %q, value %q, events %v", h.w.preedit, h.Focused(), value, events)
	}
	press("enter")
	press("escape")
	if list() || *h.Find(id).Expanded || value != "original" || len(events) != 0 || !open {
		t.Fatalf("composing: list %v, value %q, events %v, dialog %v", list(), value, events, open)
	}
	h.do(func() { h.w.preeditInput("", 0) })
	if !list() || !h.Find(id+"/suggestions/0").Selected {
		t.Fatal("composition lost the open list or its highlight")
	}
	press("escape")
	if list() || value != "original" || !open || h.Focused() != id {
		t.Fatal("first Escape did not dismiss only the suggestions")
	}
	press("shift-left")
	press("escape")
	if text, caret, anchor := h.FieldText(id); text != "" || caret != 0 || anchor != 0 || !slices.Equal(events, []string{"change "}) || !open || h.Focused() != id {
		t.Fatalf("clear: %q caret %d anchor %d, events %v, focus %q", text, caret, anchor, events, h.Focused())
	}
	press("mod-z")
	if text, caret, anchor := h.FieldText(id); text != "original" || caret != len(text)-1 || anchor != len(text) {
		t.Fatalf("Undo: %q caret %d anchor %d", text, caret, anchor)
	}
	must(t, h.Click(id+"/clear"))
	if list() || h.Focused() != id || value != "" || h.Find(id+"/clear") != nil {
		t.Fatal("clicking clear did not empty and refocus the field")
	}
	press("mod-z")
	if value != "original" {
		t.Fatalf("undo after clear click: %q", value)
	}
	must(t, h.Click(id+"/clear"))
	events = nil
	press("enter")
	if !slices.Equal(events, []string{"submit "}) || !open || h.Focused() != id {
		t.Fatalf("empty submit: %v, dialog %v", events, open)
	}
	press("escape")
	if open {
		t.Fatal("the empty field did not pass Escape to its dialog")
	}
	noErrors(t, h)
}

var testSearchAction = NewAction("test.search.submit", Mutate)

func TestSearchFieldSuggestions(t *testing.T) { inModes(t, testSearchFieldSuggestions) }

func testSearchFieldSuggestions(t *testing.T, headless func(*testing.T, View) *Headless) {
	var value string
	var ref Ref
	var events []string
	v := newView(func(*Cx) Element {
		return Div().Column().On(testSearchAction.Handle(func(*Cx) error { events = append(events, "action "+value); return nil })).
			Child(Field("Find", SearchField("q", value).Width(200).Height(32).Ref(&ref).
				Suggestions([]string{"alpha", "beta", "gamma"}).
				OnChange(func(_ *Cx, s string) { value = s; events = append(events, "change "+s) }).
				OnSubmit(func(*Cx) { events = append(events, "submit "+value) }).Action(testSearchAction)),
				Button("after", "Next"))
	})
	h := headless(t, v)
	if ref.ID() != "q" || h.Find("q").Label != "Find" {
		t.Fatal("Field or Ref did not name the editing control")
	}
	h.Focus("q")
	h.Type("a")
	h.do(func() {
		n := h.w.presented.byID.get("q")
		icon, edit, clear := n.children[0], n.fieldBox(), h.w.presented.byID.get("q/clear")
		if icon.builtInIcon() != IconSearch || icon.bounds.X+icon.bounds.Width > edit.X || edit.X+edit.Width > clear.bounds.X || edit.Height <= 0 {
			t.Errorf("accessory layout: icon %v, text %v, clear %v", icon.bounds, edit, clear.bounds)
		}
		x, y, _, _, ok := h.w.imeRect(0, 0)
		if !ok || x < edit.X || x > edit.X+edit.Width || y < edit.Y || y >= edit.Y+edit.Height {
			t.Errorf("input method origin (%v,%v) outside editing area %v", x, y, edit)
		}
	})
	if h.Find("q/suggestions") == nil || len(events) != 1 || events[0] != "change a" {
		t.Fatalf("typed: value %q, events %v", value, events)
	}
	must(t, h.Press("down"))
	must(t, h.Press("pagedown"))
	if row := h.Find("q/suggestions/2"); row == nil || !row.Selected {
		t.Fatal("Page Down did not highlight the last result")
	}
	check := func(want string) {
		t.Helper()
		if !slices.Equal(events, []string{"change " + want, "submit " + want, "action " + want}) || value != want ||
			h.Focused() != "q" || h.Find("q/suggestions") != nil {
			t.Fatalf("accept: value %q, events %v, focus %q", value, events, h.Focused())
		}
	}
	events = nil
	must(t, h.Press("enter"))
	check("gamma")
	must(t, h.Press("down"))
	events = nil
	must(t, h.Click("q/suggestions/1"))
	check("beta")
	must(t, h.Press("down"))
	must(t, h.Press("tab"))
	if h.Focused() != "after" || h.Find("q/suggestions") != nil {
		t.Fatalf("Tab: focus %q", h.Focused())
	}
	h.Focus("q")
	must(t, h.Press("down"))
	if !h.Find("q/suggestions/0").Selected {
		t.Fatal("the previous highlight survived focus loss")
	}
	noErrors(t, h)
}

func TestSearchFieldRemoveSuggestions(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		enabled := true
		v := newView(func(*Cx) Element {
			q := SearchField("q", "query")
			if enabled {
				q.Suggestions([]string{"one", "two"})
			}
			return Div().ID("form").Child(q)
		})
		h := headless(t, v)
		h.Focus("form/q")
		for _, composing := range []bool{false, true} {
			must(t, h.Press("up"))
			if row := h.Find("form/q/suggestions/1"); row == nil || !row.Selected {
				t.Fatal("last suggestion was not highlighted")
			}
			if composing {
				h.do(func() { h.w.preeditInput("ni", 2) })
			}
			update(h, v, func() { enabled = false })
			update(h, v, func() { enabled = true })
			if composing {
				h.do(func() { h.w.preeditInput("", 0) })
			}
			if h.Find("form/q/suggestions") != nil || *h.Find("form/q").Expanded {
				t.Fatal("restoring Suggestions reopened a discarded list")
			}
			must(t, h.Press("down"))
			if row := h.Find("form/q/suggestions/0"); row == nil || !row.Selected {
				t.Fatal("Down did not start a fresh suggestion list")
			}
			must(t, h.Press("escape"))
		}
		noErrors(t, h)
	})
}

func TestSearchFieldPlainAndReadOnly(t *testing.T) { inModes(t, testSearchFieldPlainAndReadOnly) }

func testSearchFieldPlainAndReadOnly(t *testing.T, headless func(*testing.T, View) *Headless) {
	value := "query"
	submits, escapes, pastes := 0, 0, 0
	v := newView(func(*Cx) Element {
		return Div().Column().OnKeyDown(func(_ *Cx, e KeyEvent) bool {
			if e.Key == KeyEscape {
				escapes++
				return true
			}
			return false
		}).Child(
			SearchField("plain", value).OnChange(func(_ *Cx, s string) { value = s }).OnPaste(func(*Cx, DataFormat) bool { pastes++; return true }),
			SearchField("ro", value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions([]string{"result"}).ReadOnly(true).OnSubmit(func(*Cx) { submits++ }),
			Div().Disabled(true).Child(SearchField("off", value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions([]string{"result"}).OnSubmit(func(*Cx) { submits++ })),
		)
	})
	h := headless(t, v)
	h.Focus("plain")
	must(t, h.Press("up"))
	if _, caret, _ := h.FieldText("plain"); caret != 0 {
		t.Fatal("plain search did not move its caret as a single-line editor")
	}
	must(t, h.Press("mod-v"))
	if pastes != 1 || value != "query" || h.Find("plain").Expanded != nil {
		t.Fatal("plain search did not preserve its paste handler or ordinary semantics")
	}
	h.Focus("ro")
	must(t, h.Press("mod-a"))
	must(t, h.Press("mod-c"))
	must(t, h.Press("escape"))
	h.Type("x")
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if h.Clipboard() != "query" || value != "query" || submits != 1 || escapes != 1 ||
		h.Find("ro/clear") != nil || h.Find("ro/suggestions") != nil {
		t.Fatalf("read-only: clipboard %q, value %q, submits %d, escapes %d", h.Clipboard(), value, submits, escapes)
	}
	must(t, h.Click("off"))
	h.Type("x")
	must(t, h.Press("enter"))
	if value != "query" || submits != 1 || h.Find("off/clear") != nil || h.Find("off/suggestions") != nil {
		t.Fatalf("disabled field: %q, submits %d", value, submits)
	}
	noErrors(t, h)
}

func TestSearchFieldInheritedDisabled(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		disabled, value := false, "alpha"
		v := newView(func(*Cx) Element {
			return Div().Column().Disabled(disabled).Child(SearchField("q", value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions([]string{"alpha", "beta"}))
		})
		h := headless(t, v)
		h.Focus("q")
		must(t, h.Press("down"))
		must(t, h.Press("down"))
		h.do(func() { disabled = true; h.w.invalidate(v) })
		if !h.Find("q").Disabled || *h.Find("q").Expanded || h.Find("q/clear") != nil {
			t.Fatal("a disabled ancestor left the search controls active")
		}
		h.do(func() { disabled = false; h.w.invalidate(v) })
		h.Focus("q")
		if *h.Find("q").Expanded || h.Find("q/clear") == nil {
			t.Fatal("re-enabling the field restored an abandoned list")
		}
		must(t, h.Press("down"))
		if !h.Find("q/suggestions/0").Selected {
			t.Fatal("re-enabling the field restored an abandoned highlight")
		}
		noErrors(t, h)
	})
}

func TestSearchFieldInvalidID(t *testing.T) {
	for _, id := range []string{"", "taken"} {
		t.Run("id="+id, func(t *testing.T) {
			value, invalid := "query", false
			v := newView(func(*Cx) Element {
				d := Div().Child(Button("taken", "Original"))
				if invalid {
					d.Child(SearchField(id, value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions([]string{"one"}))
				}
				return d
			})
			h := headless(t, v)
			h.do(func() { invalid = true; h.w.invalidate(v) })
			want := "needs an ID"
			if id != "" {
				want = "duplicate element ID"
			}
			if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), want) || h.Find("taken").Role != "button" {
				t.Fatalf("failed frame: errors %v, button %+v", errs, h.Find("taken"))
			}
		})
	}
}

// The field box drives hit testing and IME as well as painting. Flipping a
// focused field moves its accessories while the Latin query remains LTR.
func TestSearchFieldLayoutDirection(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	value := "query"
	var override, changed LayoutDirection
	v := newView(func(*Cx) Element {
		return Div().Column().Child(SearchField("q", value).LayoutDirection(override).
			Width(240).Height(32).Suggestions([]string{"one"}).
			OnChange(func(cx *Cx, s string) { value = s; changed = cx.LayoutDirection() }))
	})
	h := headless(t, v)
	h.Focus("q")
	for _, step := range []struct{ window, field, want LayoutDirection }{
		{ltr, LayoutDirectionAutomatic, ltr}, {rtl, LayoutDirectionAutomatic, rtl},
		{rtl, ltr, ltr}, {ltr, rtl, rtl},
	} {
		update(h, v, func() { h.Window().SetLayoutDirection(step.window); override = step.field })
		var edit, clear Rect
		h.do(func() {
			n := h.w.presented.byID.get("q")
			icon := n.children[0].bounds
			edit, clear = n.fieldBox(), n.children[2].bounds
			left, right := icon, clear
			if step.want == rtl {
				left, right = clear, icon
			}
			if left.X+left.Width > edit.X || edit.X+edit.Width > right.X {
				t.Errorf("direction %v: icon %+v, edit %+v, clear %+v", step.want, icon, edit, clear)
			}
			x, _, _, _, ok := h.w.imeRect(0, 0)
			if !ok || !within(x, edit.X, 1) {
				t.Errorf("direction %v: Latin IME starts at %v, want %v", step.want, x, edit.X)
			}
		})
		h.ClickAt(edit.X+1, edit.Y+edit.Height/2)
		if got, caret, _ := h.FieldText("q"); got != "query" || caret != 0 {
			t.Fatalf("hit edit %v: value %q, caret %d", edit, got, caret)
		}
		must(t, h.Press("down"))
		h.do(func() {
			popup := h.w.presented.byID.get("q/suggestions")
			if popup == nil || popup.ts.layoutDirection != step.want {
				t.Errorf("suggestions did not inherit field direction %v", step.want)
			}
		})
		must(t, h.Press("escape"))
		h.ClickAt(clear.X+clear.Width/2, clear.Y+clear.Height/2)
		if value != "" || changed != step.want || h.Focused() != "q" || h.Find("q/clear") != nil {
			t.Fatalf("hit clear %v: value %q, callback direction %v, focus %q", clear, value, changed, h.Focused())
		}
		must(t, h.Press("mod-z"))
	}
	noErrors(t, h)
}
