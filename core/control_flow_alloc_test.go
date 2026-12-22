//go:build !ambi_dev && !race

package core

import "testing"

func TestControlFlowEmptyPathsZeroAllocs(t *testing.T) {
	leaf := &stubElem{tag: "leaf"}
	var typedNil *stubNilElem
	val := 42

	cases := []struct {
		name string
		fn   func()
	}{
		{"When false", func() { _ = When(false, leaf) }},
		{"When true leaf", func() { _ = When(true, leaf) }},
		{"When true nil", func() { _ = When(true, nil) }},
		{"When true typed-nil", func() { _ = When(true, typedNil) }},
		{"WhenFunc false", func() { _ = WhenFunc(false, func() Element { return leaf }) }},
		{"WhenFunc false nil", func() { _ = WhenFunc(false, nil) }},
		{"WhenFunc true leaf", func() { _ = WhenFunc(true, func() Element { return leaf }) }},
		{"WhenFunc true capturing", func() {
			_ = WhenFunc(val == 42, func() Element {
				if val != 42 {
					return nil
				}
				return leaf
			})
		}},
		{"IfElse empty then", func() { _ = IfElse(true, nil, leaf) }},
		{"IfElse empty else", func() { _ = IfElse(false, leaf, nil) }},
		{"IfElseFunc nil then", func() { _ = IfElseFunc(true, nil, func() Element { return leaf }) }},
		{"IfElseFunc empty then", func() { _ = IfElseFunc(true, func() Element { return nil }, nil) }},
		{"IfElseFunc empty else", func() { _ = IfElseFunc(false, nil, func() Element { return emptySlotSingleton }) }},
		{"Switch no cases", func() { _ = Switch(1) }},
		{"Switch unmatched", func() { _ = Switch(99, Case(1, func() Element { return leaf })) }},
		{"Switch matched nil build", func() { _ = Switch(1, Case[int](1, nil)) }},
		{"Switch matched empty result", func() { _ = Switch(1, Case(1, func() Element { return nil })) }},
		{"Switch nil default", func() { _ = Switch(99, Default[int](nil)) }},
		{"Switch empty default", func() { _ = Switch(99, Default[int](func() Element { return emptySlotSingleton })) }},
	}

	for _, tc := range cases {
		allocs := testing.AllocsPerRun(100, tc.fn)
		if allocs != 0 {
			t.Fatalf("%s allocated %v allocs/op, want 0", tc.name, allocs)
		}
	}
}
