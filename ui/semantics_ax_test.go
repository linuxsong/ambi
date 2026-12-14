package ui

import (
	"reflect"
	"testing"
)

func TestAXHashCoversPlatformFlags(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after nodeBuild
	}{
		{"Multiline",
			nodeBuild{role: RoleTextField, kind: kindTextField, tf: &textFieldSpec{}},
			nodeBuild{role: RoleTextField, kind: kindTextField, tf: &textFieldSpec{multiline: true}}},
		{"Editable",
			nodeBuild{role: RoleComboBox},
			nodeBuild{role: RoleComboBox, kind: kindTextField, tf: &textFieldSpec{}}},
		{"GridView",
			nodeBuild{role: RoleGrid, attrs: &semAttrs{hasSetCount: true, setCount: 4, grid: &gridSemantics{rowCount: new(2), columnCount: new(2)}}},
			nodeBuild{role: RoleGrid, list: &listSpec{n: 4, grid: &gridSpec{rowCount: 2, columns: 2}}}},
		{"HighlightableSuggestion",
			nodeBuild{role: RoleRow},
			nodeBuild{role: RoleRow, attrs: &semAttrs{suggestionFor: "field"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build := func(b *nodeBuild) semEntry {
				b.checked = -1
				f := &frame{root: &node{children: []*node{{nodeBuild: b}}}}
				e := (&semBuilder{ax: true}).build(f, "")
				if got := (&semBuilder{f: f}).hashTree(e.n, e.p); got.ax != e.ax || got.sem != e.sem {
					t.Error("rehashing the published subtree changed its hashes")
				}
				if got := (&semBuilder{uncached: true}).build(f, ""); got.ax != e.ax {
					t.Error("AX hash depends on bridge activation")
				}
				return e
			}
			before, after := build(&tc.before), build(&tc.after)
			if !reflect.DeepEqual(before.n, after.n) || before.sem != after.sem || before.ax == after.ax {
				t.Errorf("expected only AX hash to change: sem %x -> %x, ax %x -> %x", before.sem, after.sem, before.ax, after.ax)
			}
			p := *after.p.Children[0]
			reflect.ValueOf(&p).Elem().FieldByName(tc.name).SetBool(false)
			if !reflect.DeepEqual(&p, before.p.Children[0]) || reflect.DeepEqual(before.p, after.p) {
				t.Error("expected just the named AX flag to change")
			}
		})
	}
}

func TestAccessibilityRepublishesMultilineChange(t *testing.T) {
	multiline := false
	v := newView(func(*Cx) Element {
		if multiline {
			return TextArea("edit", "same").Width(180).Height(80)
		}
		return TextField("edit", "same").Width(180).Height(80)
	})
	h := headless(t, v)
	h.do(func() {
		w, p := h.w, &axWindow{}
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		for i, want := range []bool{false, true, true, false} {
			multiline = want
			w.invalidate(v)
			w.produceFrame(true)
			if got := len(p.trees); got != []int{1, 2, 2, 3}[i] {
				t.Fatalf("step %d: got %d publications", i, got)
			}
			if field := findAX(p.trees[len(p.trees)-1], "edit"); field == nil || field.Multiline != want {
				t.Errorf("step %d: published field %+v, want Multiline=%v", i, field, want)
			}
		}
	})
	noErrors(t, h)
}
