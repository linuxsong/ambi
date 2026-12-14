package ui

import (
	"strings"
	"testing"
)

func TestCompareRepaintCursorOverride(t *testing.T) {
	fixture := func() *frame {
		n := &node{nodeBuild: &nodeBuild{id: "target"}}
		n.style.Cursor(CursorPointer)
		return &frame{root: n, byID: nodeIndex{base: map[string]*node{"target": n}}}
	}
	got, want := fixture(), fixture()
	want.root.style.Cursor(CursorText)
	style := got.root.style
	style.Cursor(CursorText)
	got.paintOverrides = map[*node]Style{got.root: style}
	if err := compareFrames(got, want); err != nil {
		t.Fatalf("effective cursor matches full rebuild: %v", err)
	}
	for _, tc := range []struct {
		name, field string
		change      func(Style) Style
	}{
		{"wrong cursor", ".cursor:", func(s Style) Style { s.Cursor(CursorPointer); return s }},
		{"missing cursor set bit", ".cursorSet:", func(s Style) Style { s.set[0] &^= sCursor; return s }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got.paintOverrides[got.root] = tc.change(style)
			if err := compareFrames(got, want); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("got %v, want cursor-only mismatch at %s", err, tc.field)
			}
		})
	}
}
