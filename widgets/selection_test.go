package widgets_test

import (
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/widgets"
)

func TestSelectionRepresentation(t *testing.T) {
	t.Parallel()
	if size := unsafe.Sizeof(widgets.Selection{}); unsafe.Sizeof(uintptr(0)) == 8 && size != 32 {
		t.Fatalf("Selection size = %d bytes, want 32", size)
	}
	none, all := widgets.SelectionNone(), widgets.SelectionAll()
	state := core.NewState(none)
	if state.Peek() != (widgets.Selection{}) || none != widgets.SelectionOf() || none != widgets.SelectionSingle("") {
		t.Fatal("empty selections must use the zero value")
	}
	if all != widgets.SelectionAllExcept() || all.Without("a").With("a") != all {
		t.Fatal("removing the last exclusion must restore the canonical all value")
	}
	for _, key := range []string{"", "a"} {
		one, except := widgets.SelectionOf(key), widgets.SelectionAllExcept(key)
		if one != widgets.SelectionOf(key, key) || one != none.With(key) || one.Without(key) != none {
			t.Fatalf("noncanonical inclusion of %q", key)
		}
		if except != widgets.SelectionAllExcept(key, key) || except != all.Without(key) || except.With(key) != all {
			t.Fatalf("noncanonical exclusion of %q", key)
		}
		if got, ok := one.Single(); !ok || got != key {
			t.Fatalf("Single() = (%q, %v), want (%q, true)", got, ok, key)
		}
	}
	if widgets.SelectionSingle("a") != widgets.SelectionOf("a") {
		t.Fatal("SelectionSingle lost a nonempty key")
	}
}

func TestSelectionQueries(t *testing.T) {
	t.Parallel()
	for _, keys := range [][]string{nil, {""}, {"a"}, {"", "a", "z"}} {
		include := widgets.SelectionOf(keys...)
		exclude := widgets.SelectionAllExcept(keys...)
		if include.IsInverted() || !exclude.IsInverted() || include.Equal(exclude) {
			t.Fatalf("wrong mode for %q", keys)
		}
		if include.IsEmpty() != (len(keys) == 0) || include.IsAll() {
			t.Fatalf("wrong empty/all flags for inclusion of %q", keys)
		}
		if exclude.IsAll() != (len(keys) == 0) || exclude.IsEmpty() {
			t.Fatalf("wrong empty/all flags for exclusion of %q", keys)
		}
		if n, ok := include.ExactLen(); !ok || n != len(keys) || include.ExcludedLen() != 0 {
			t.Fatalf("unexpected inclusion lengths for %q", keys)
		}
		if n, ok := exclude.ExactLen(); ok || n != 0 || exclude.ExcludedLen() != len(keys) {
			t.Fatalf("unexpected exclusion lengths for %q", keys)
		}
		if k, ok := exclude.Single(); ok || k != "" {
			t.Fatalf("Single on inverted selection = (%q, %v)", k, ok)
		}
		if k, ok := include.Single(); len(keys) != 1 && (ok || k != "") {
			t.Fatalf("Single on %q = (%q, %v)", keys, k, ok)
		}
		for _, total := range []int{-1, 0, 1, 10} {
			want := len(keys)
			if total <= 0 {
				want = 0
			}
			if include.Count(total) != want || exclude.Count(total) != max(0, total-len(keys)) {
				t.Fatalf("unexpected Count(%d) for %q", total, keys)
			}
		}
		for _, key := range []string{"", "a", "z", "missing"} {
			want := slices.Contains(keys, key)
			if include.Contains(key) != want || exclude.Contains(key) == want {
				t.Fatalf("wrong membership for %q in %q", key, keys)
			}
		}
		if !slices.Equal(slices.Collect(include.Keys()), keys) || !slices.Equal(slices.Collect(exclude.ExcludedKeys()), keys) {
			t.Fatalf("unexpected iteration order for %q", keys)
		}
		if len(slices.Collect(exclude.Keys())) != 0 || len(slices.Collect(include.ExcludedKeys())) != 0 {
			t.Fatalf("unexpected keys from opposite mode for %q", keys)
		}
	}
}

func TestSelectionImmutableUpdates(t *testing.T) {
	t.Parallel()
	for _, makeSelection := range []func(...string) widgets.Selection{widgets.SelectionOf, widgets.SelectionAllExcept} {
		original := makeSelection("z", "a", "z", "b")
		copyOfOriginal := original
		if !original.Equal(copyOfOriginal) || !original.Equal(makeSelection("b", "z", "a")) {
			t.Fatal("equality must ignore order and duplicates")
		}
		for _, other := range []widgets.Selection{makeSelection(), makeSelection("a"), makeSelection("a", "b"), makeSelection("a", "b", "c")} {
			if original.Equal(other) || other.Equal(original) {
				t.Fatalf("unequal selections compare equal to %v", other)
			}
		}
		add, remove := widgets.Selection.With, widgets.Selection.Without
		keys := original.Keys()
		if original.IsInverted() {
			add, remove = remove, add
			keys = original.ExcludedKeys()
		}
		if add(original, "a", "b") != original || remove(original, "x", "y") != original {
			t.Fatal("no-op update must preserve handle identity")
		}
		expanded := add(original, "z", "", "c", "c")
		if !expanded.Equal(makeSelection("a", "b", "c", "", "z")) {
			t.Fatal("batch insertion lost keys")
		}
		if reduced := remove(expanded, "a", "c", "c", "x"); !reduced.Equal(makeSelection("", "b", "z")) {
			t.Fatal("batch removal lost keys")
		}
		if remove(original, "z", "a") != makeSelection("b") || remove(original, "a", "b", "z") != makeSelection() {
			t.Fatal("batch removal must restore canonical inline values")
		}
		if !original.Toggle("b").Equal(makeSelection("a", "z")) || !original.Toggle("c").Toggle("c").Equal(original) {
			t.Fatal("toggle must invert membership")
		}
		for k := range keys {
			if k != "a" {
				t.Fatalf("first key = %q, want a", k)
			}
			break
		}
		if !slices.Equal(slices.Collect(keys), []string{"a", "b", "z"}) {
			t.Fatal("updates mutated original keys or iterator failed to restart")
		}
	}
}

func TestSelectionZeroAllocations(t *testing.T) {
	// AllocsPerRun measures the entire process, so this test runs serially.
	const key = "a"
	for name, build := range map[string]func() widgets.Selection{
		"none":         widgets.SelectionNone,
		"all":          widgets.SelectionAll,
		"single":       func() widgets.Selection { return widgets.SelectionSingle(key) },
		"of empty":     func() widgets.Selection { return widgets.SelectionOf() },
		"of key":       func() widgets.Selection { return widgets.SelectionOf(key) },
		"except empty": func() widgets.Selection { return widgets.SelectionAllExcept() },
		"except key":   func() widgets.Selection { return widgets.SelectionAllExcept(key) },
		"insert":       func() widgets.Selection { return widgets.SelectionNone().With(key) },
		"exclude":      func() widgets.Selection { return widgets.SelectionAll().Without(key) },
		"remove":       func() widgets.Selection { return widgets.SelectionOf(key).Without(key) },
		"restore":      func() widgets.Selection { return widgets.SelectionAll().Without(key).With(key) },
	} {
		if n := testing.AllocsPerRun(100, func() { _ = build() }); n != 0 {
			t.Errorf("%s = %v allocs/op, want 0", name, n)
		}
	}
	for _, keys := range [][]string{nil, {key}, {key, "b", "c"}} {
		for _, makeSelection := range []func(...string) widgets.Selection{widgets.SelectionOf, widgets.SelectionAllExcept} {
			s, other := makeSelection(keys...), makeSelection(keys...)
			if n := testing.AllocsPerRun(100, func() {
				_ = s.Contains(key)
				_, _ = s.Single()
				_ = s.IsEmpty()
				_ = s.IsAll()
				_ = s.IsInverted()
				_ = s.Count(10)
				_, _ = s.ExactLen()
				_ = s.ExcludedLen()
				if !s.Equal(other) {
					t.Fatal("equivalent selections differ")
				}
			}); n != 0 {
				t.Errorf("queries on %v = %v allocs/op, want 0", s, n)
			}
		}
	}
	for _, s := range []widgets.Selection{widgets.SelectionNone(), widgets.SelectionAll(), widgets.SelectionOf(key), widgets.SelectionAllExcept(key)} {
		if n := testing.AllocsPerRun(100, func() {
			for k := range s.Keys() {
				if k != key {
					t.Fatalf("unexpected included key %q", k)
				}
			}
			for k := range s.ExcludedKeys() {
				if k != key {
					t.Fatalf("unexpected excluded key %q", k)
				}
			}
		}); n != 0 {
			t.Errorf("inline iteration on %v = %v allocs/op, want 0", s, n)
		}
	}
}
