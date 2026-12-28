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
		{"IfElseFunc empty capturing", func() {
			_ = IfElseFunc(val == 42, func() Element {
				if val == 42 {
					return nil
				}
				return leaf
			}, nil)
		}},
		{"mixFlowKey empty", func() { _ = mixFlowKey(0, "") }},
		{"mixFlowKey plain", func() { _ = mixFlowKey(12345, "plain-key") }},
		{"mixFlowKey slash", func() { _ = mixFlowKey(12345, "dir/sub%1/item") }},
	}

	for _, tc := range cases {
		allocs := testing.AllocsPerRun(100, tc.fn)
		if allocs != 0 {
			t.Fatalf("%s allocated %v allocs/op, want 0", tc.name, allocs)
		}
	}
}

func TestSingleSlotZeroAllocs(t *testing.T) {
	leaf := &stubElem{tag: "leaf"}
	var typedNil *stubNilElem
	wrappedEmpty := &identityElement{kind: identityExplicitID, text: "e", child: emptySlotSingleton}
	wrappedLeaf := WithID("k", leaf)

	cases := []struct {
		name string
		el   Element
	}{
		{"nil", nil},
		{"typed-nil", typedNil},
		{"emptySlotSingleton", emptySlotSingleton},
		{"wrapped empty", wrappedEmpty},
		{"valid leaf", leaf},
		{"wrapped leaf", wrappedLeaf},
	}
	for _, tc := range cases {
		allocs := testing.AllocsPerRun(100, func() {
			_, _ = SingleSlot(tc.el)
		})
		if allocs != 0 {
			t.Fatalf("SingleSlot(%s) allocated %v allocs/op, want 0", tc.name, allocs)
		}
	}
}
