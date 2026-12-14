package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestSuggestingFieldActiveDescendant(t *testing.T) {
	for _, kind := range []string{"combobox", "searchbox"} {
		t.Run(kind, func(t *testing.T) {
			inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
				testSuggestingFieldActiveDescendant(t, headless, kind)
			})
		})
	}
}

func testSuggestingFieldActiveDescendant(t *testing.T, headless func(*testing.T, View) *Headless, kind string) {
	const fieldID = "query"
	const suggestions = fieldID + "/suggestions"
	options := []string{"Alpha", "Alabama"}
	var value string
	h := headless(t, newView(func(*Cx) Element {
		if kind == "searchbox" {
			return SearchField(fieldID, value).OnChange(func(_ *Cx, s string) { value = s }).Suggestions(options)
		}
		return Combobox(fieldID, value, options).OnChange(func(_ *Cx, s string) { value = s })
	}))

	active := func(want string, open bool) *platform.AXNode {
		t.Helper()
		root := presentAX(t, h)
		field := findAX(root, fieldID)
		if field == nil || !field.Focused || field.ActiveDescendantID != want || (findAX(root, suggestions) != nil) != open {
			t.Fatalf("focused field with active descendant %q (popup %v): %+v", want, open, field)
		}
		if want != "" {
			if option := findAX(root, want); option == nil || !option.Selected || option.Focused {
				t.Fatalf("highlighted option %q: %+v", want, option)
			}
		}
		return field
	}
	h.Focus(fieldID)
	active("", false)
	h.Type("a")
	active("", true)
	must(t, h.Press("down"))
	first := active(suggestions+"/0", true)
	must(t, h.Press("down"))
	active(suggestions+"/1", true)
	if first.ActiveDescendantID != suggestions+"/0" {
		t.Fatal("the next highlight changed the previous frame")
	}
	h.do(func() { (*platformHandler)(h.w).AXAction(suggestions+"/0", "highlight_suggestion") })
	active(suggestions+"/0", true)
	if value != "a" {
		t.Fatalf("native highlight committed %q", value)
	}
	must(t, h.Press("down"))
	active(suggestions+"/1", true)
	h.do(func() { h.w.preeditInput("ni", 2) })
	active("", false)
	h.do(func() { h.w.preeditInput("", 0) })
	active(suggestions+"/1", true)
	must(t, h.Press("up"))
	active(suggestions+"/0", true)
	h.Type("l")
	active("", true)
	if value != "al" {
		t.Fatalf("typing after highlight changed the value to %q", value)
	}
	must(t, h.Press("down"))
	must(t, h.Press("escape"))
	active("", false)
	if value != "al" {
		t.Fatalf("closing suggestions changed the value to %q", value)
	}
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	active("", false)
	if value != options[0] {
		t.Fatalf("accepting a suggestion produced %q", value)
	}
	noErrors(t, h)
}

func TestAXHashIncludesActiveDescendant(t *testing.T) {
	var s semBuilder
	field := &SemNode{ID: "query", Role: string(RoleSearchBox)}
	closed := s.hash(field, nil, "", 0, nil)
	open := s.hash(field, nil, "query/suggestions/0", 0, nil)
	next := s.hash(field, nil, "query/suggestions/1", 0, nil)
	if closed.sem != open.sem || open.sem != next.sem || closed.ax == open.ax || open.ax == next.ax || closed.ax == next.ax {
		t.Fatal("the accessibility-only relationship did not change just the AX hash")
	}
}
