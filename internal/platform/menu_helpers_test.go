package platform

import (
	"reflect"
	"testing"
)

const wantMenuItemFields = 10

func TestMenuItemFieldCountGuard(t *testing.T) {
	if got := reflect.TypeFor[MenuItem]().NumField(); got != wantMenuItemFields {
		t.Fatalf("MenuItem has %d fields, want %d; update MenuItemsEqual, CloneMenuItems, and this test", got, wantMenuItemFields)
	}
}

func TestMenuItemsEqual(t *testing.T) {
	base := MenuItem{
		ID:       "item",
		Title:    "Item",
		Key:      "mod-i",
		KeyLabel: "Ctrl+I",
		Role:     MenuItemRoleCopy,
		Kind:     MenuItemCheckbox,
		Disabled: true,
		Checked:  true,
		Items: []MenuItem{
			{ID: "child", Title: "Child"},
		},
	}

	cases := []struct {
		name string
		a, b []MenuItem
		want bool
	}{
		{name: "both nil", a: nil, b: nil, want: true},
		{name: "top level nil vs empty", a: nil, b: []MenuItem{}, want: true},
		{name: "top level empty vs nil", a: []MenuItem{}, b: nil, want: true},
		{name: "both empty", a: []MenuItem{}, b: []MenuItem{}, want: true},
		{name: "different lengths", a: []MenuItem{base}, b: nil, want: false},
		{name: "deep equal", a: []MenuItem{base}, b: CloneMenuItems([]MenuItem{base}), want: true},
		{
			name: "nested action nil vs empty submenu",
			a:    []MenuItem{{ID: "x", Items: nil}},
			b:    []MenuItem{{ID: "x", Items: []MenuItem{}}},
			want: false,
		},
		{
			name: "nested empty submenu vs empty submenu",
			a:    []MenuItem{{ID: "x", Items: []MenuItem{}}},
			b:    []MenuItem{{ID: "x", Items: []MenuItem{}}},
			want: true,
		},
		{
			name: "deeply nested action nil vs empty submenu",
			a:    []MenuItem{{ID: "p", Items: []MenuItem{{ID: "c", Items: nil}}}},
			b:    []MenuItem{{ID: "p", Items: []MenuItem{{ID: "c", Items: []MenuItem{}}}}},
			want: false,
		},
	}

	fieldDiffs := []struct {
		name   string
		mutate func(*MenuItem)
	}{
		{name: "ID", mutate: func(m *MenuItem) { m.ID = "other" }},
		{name: "Title", mutate: func(m *MenuItem) { m.Title = "Other" }},
		{name: "Key", mutate: func(m *MenuItem) { m.Key = "mod-o" }},
		{name: "KeyLabel", mutate: func(m *MenuItem) { m.KeyLabel = "Ctrl+O" }},
		{name: "Role", mutate: func(m *MenuItem) { m.Role = MenuItemRolePaste }},
		{name: "Kind", mutate: func(m *MenuItem) { m.Kind = MenuItemRadio }},
		{name: "Separator", mutate: func(m *MenuItem) { m.Separator = true }},
		{name: "Disabled", mutate: func(m *MenuItem) { m.Disabled = false }},
		{name: "Checked", mutate: func(m *MenuItem) { m.Checked = false }},
		{name: "Items", mutate: func(m *MenuItem) { m.Items[0].Title = "Changed" }},
	}
	for _, fd := range fieldDiffs {
		other := CloneMenuItems([]MenuItem{base})
		fd.mutate(&other[0])
		cases = append(cases, struct {
			name string
			a, b []MenuItem
			want bool
		}{name: "diff " + fd.name, a: []MenuItem{base}, b: other, want: false})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MenuItemsEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("MenuItemsEqual() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCloneMenuItems(t *testing.T) {
	if got := CloneMenuItems(nil); got != nil {
		t.Fatalf("CloneMenuItems(nil) = %#v, want nil", got)
	}
	if got := CloneMenuItems([]MenuItem{}); got == nil || len(got) != 0 {
		t.Fatalf("CloneMenuItems([]MenuItem{}) = %#v, want non-nil empty slice", got)
	}

	orig := []MenuItem{
		{ID: "action", Title: "Action", Items: nil},
		{ID: "emptySub", Title: "Empty", Items: []MenuItem{}},
		{ID: "parent", Title: "Parent", Items: []MenuItem{
			{ID: "leaf", Title: "Leaf", Items: nil},
			{ID: "nestedEmpty", Title: "NestedEmpty", Items: []MenuItem{}},
		}},
	}
	cloned := CloneMenuItems(orig)
	if !MenuItemsEqual(orig, cloned) {
		t.Fatalf("cloned menu differs from original: %#v vs %#v", cloned, orig)
	}
	if cloned[0].Items != nil {
		t.Fatalf("action item Items became non-nil: %#v", cloned[0].Items)
	}
	if cloned[1].Items == nil || len(cloned[1].Items) != 0 {
		t.Fatalf("empty submenu Items = %#v, want non-nil empty slice", cloned[1].Items)
	}
	if cloned[2].Items[0].Items != nil {
		t.Fatalf("nested action item Items became non-nil: %#v", cloned[2].Items[0].Items)
	}
	if cloned[2].Items[1].Items == nil || len(cloned[2].Items[1].Items) != 0 {
		t.Fatalf("nested empty submenu Items = %#v, want non-nil empty slice", cloned[2].Items[1].Items)
	}

	orig[0].Title = "MutatedOrig"
	orig[2].Items[0].Title = "MutatedOrigLeaf"
	cloned[2].Title = "MutatedCloned"
	cloned[2].Items[0].ID = "mutated-id"

	if cloned[0].Title != "Action" || cloned[2].Items[0].Title != "Leaf" {
		t.Fatalf("mutating original leaked into clone: %#v", cloned)
	}
	if orig[2].Title != "Parent" || orig[2].Items[0].ID != "leaf" {
		t.Fatalf("mutating clone leaked into original: %#v", orig)
	}
}
