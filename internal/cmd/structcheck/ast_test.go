package main

import (
	"slices"
	"testing"
)

func mustAnalyze(t *testing.T, src string) *fileAnalysis {
	t.Helper()
	fa, err := parseAndAnalyzeFile("sample.go", []byte(src))
	if err != nil {
		t.Fatalf("parseAndAnalyzeFile failed: %v", err)
	}
	return fa
}

func findFuncStat(t *testing.T, fa *fileAnalysis, key string) funcStat {
	t.Helper()
	idx, ok := fa.funcByKey[key]
	if !ok {
		t.Fatalf("missing function %q; got keys %v", key, funcKeys(fa))
	}
	return fa.funcs[idx]
}

func funcKeys(fa *fileAnalysis) []string {
	keys := make([]string, len(fa.funcs))
	for i, fn := range fa.funcs {
		keys[i] = fn.key
	}
	return keys
}

func TestNestingCountingRules(t *testing.T) {
	tests := []struct {
		name         string
		src          string
		funcKey      string
		wantDepth    int
		wantBranches int
		wantClosures []int
	}{
		{
			name: "top level flat statements have depth zero",
			src: `package p
func flat(a int) int {
	b := a + 1
	{
		c := b * 2
		_ = c
	}
	return b
}`,
			funcKey:      "flat",
			wantDepth:    0,
			wantBranches: 0,
		},
		{
			name: "if else-if chain stays at depth one",
			src: `package p
func chain(x int) int {
	if x == 1 {
		return 1
	} else if x == 2 {
		return 2
	} else if x == 3 {
		return 3
	} else if x == 4 {
		return 4
	} else if x == 5 {
		return 5
	} else {
		return 0
	}
}`,
			funcKey:      "chain",
			wantDepth:    1,
			wantBranches: 5,
		},
		{
			name: "else block adds depth for inner control flow",
			src: `package p
func elseInner(a, b bool) {
	if a {
		_ = a
	} else {
		if b {
			_ = b
		}
	}
}`,
			funcKey:      "elseInner",
			wantDepth:    2,
			wantBranches: 2,
		},
		{
			name: "switch type switch and select merge case level",
			src: `package p
func combined(x any, ch chan int, items []int) {
	switch x := x.(type) {
	case int:
		switch x {
		case 1:
			for _, item := range items {
				select {
				case ch <- item:
				default:
				}
			}
		}
	}
}`,
			funcKey:      "combined",
			wantDepth:    4,
			wantBranches: 5,
		},
		{
			name: "for loop and labeled statement",
			src: `package p
func loopLabel(n int) {
outer:
	for i := 0; i < n; i++ {
		if i > 2 {
			continue outer
		}
	}
}`,
			funcKey:      "loopLabel",
			wantDepth:    2,
			wantBranches: 2,
		},
		{
			name: "composite literals do not add nesting depth",
			src: `package p
type node struct{ children []node }
func buildLiteral() node {
	return node{
		children: []node{
			{
				children: []node{
					{
						children: []node{
							{children: nil},
						},
					},
				},
			},
		},
	}
}`,
			funcKey:      "buildLiteral",
			wantDepth:    0,
			wantBranches: 0,
		},
		{
			name: "func literals reset nesting depth to zero independently",
			src: `package p
func withClosures(a, b, c bool) {
	if a {
		if b {
			fn := func() {
				if a {
					if b {
						_ = c
					}
				}
			}
			_ = fn
		}
	}
	defer func() {
		if a {
			for i := 0; i < 3; i++ {
				if c {
					_ = i
				}
			}
		}
	}()
}`,
			funcKey:      "withClosures",
			wantDepth:    2,
			wantBranches: 2,
			wantClosures: []int{2, 3},
		},
		{
			name: "nested func literals reset depth independently",
			src: `package p
func nestedClosures(a bool) {
	outer := func() {
		if a {
			inner := func() {
				if a {
					if a {
						_ = a
					}
				}
			}
			_ = inner
		}
	}
	_ = outer
}`,
			funcKey:      "nestedClosures",
			wantDepth:    0,
			wantBranches: 0,
			wantClosures: []int{1, 2},
		},
		{
			name: "generic pointer receiver method key",
			src: `package p
type box[T any] struct{ v T }
func (b *box[T]) apply(ok bool) {
	if ok {
		_ = b.v
	}
}`,
			funcKey:      "(*box[T]).apply",
			wantDepth:    1,
			wantBranches: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fa := mustAnalyze(t, tc.src)
			if fa.generated {
				t.Fatal("unexpected generated=true")
			}
			fn := findFuncStat(t, fa, tc.funcKey)
			if fn.maxDepth != tc.wantDepth {
				t.Errorf("maxDepth = %d, want %d", fn.maxDepth, tc.wantDepth)
			}
			if fn.branches != tc.wantBranches {
				t.Errorf("branches = %d, want %d", fn.branches, tc.wantBranches)
			}
			gotClosures := make([]int, len(fn.closures))
			for i, cl := range fn.closures {
				gotClosures[i] = cl.maxDepth
			}
			if !slices.Equal(gotClosures, tc.wantClosures) {
				t.Errorf("closure depths = %v, want %v", gotClosures, tc.wantClosures)
			}
		})
	}
}

func TestPackageVarClosureAnalysis(t *testing.T) {
	src := `package p
var handler = func(a, b, c, d, e bool) {
	if a {
		if b {
			if c {
				if d {
					if e {
						_ = e
					}
				}
			}
		}
	}
}`
	fa := mustAnalyze(t, src)
	fn := findFuncStat(t, fa, "var:handler")
	if len(fn.closures) != 1 || fn.closures[0].maxDepth != 5 {
		t.Fatalf("got closures = %+v, want 1 closure with maxDepth=5", fn.closures)
	}
}

func TestMultipleInitAndBlankFuncsUniqueKeys(t *testing.T) {
	src := `package p
func init() {
	if true {
		_ = 1
	}
}
func init() {
	if true {
		if true {
			_ = 2
		}
	}
}`
	fa := mustAnalyze(t, src)
	first := findFuncStat(t, fa, "init")
	second := findFuncStat(t, fa, "init#2")
	if first.maxDepth != 1 || second.maxDepth != 2 {
		t.Fatalf("got depths (%d, %d), want (1, 2)", first.maxDepth, second.maxDepth)
	}
}

func TestGeneratedFileSkipped(t *testing.T) {
	src := `// Code generated by tool. DO NOT EDIT.
package p
func generatedDeep(a bool) {
	if a {
		if a {
			if a {
				if a {
					if a {
						_ = a
					}
				}
			}
		}
	}
}`
	fa := mustAnalyze(t, src)
	if !fa.generated {
		t.Fatal("expected generated=true")
	}
}

func TestCommentAndWhitespaceOnlyChangesKeepCanonicalFunc(t *testing.T) {
	beforeSrc := `package p
// old comment
func demo(a, b bool) bool {
	if a && b {
		return true
	}
	return false
}`
	afterSrc := `package p
// updated comment
func demo(a, b bool) bool {
	// inline comment

	if a &&
		b {
		return true
	}

	return false
}`
	before := mustAnalyze(t, beforeSrc)
	after := mustAnalyze(t, afterSrc)
	bFn := findFuncStat(t, before, "demo")
	aFn := findFuncStat(t, after, "demo")
	if bFn.canonical != aFn.canonical {
		t.Fatalf("canonical mismatch:\nbefore:\n%s\nafter:\n%s", bFn.canonical, aFn.canonical)
	}
}

func TestCompoundGuardCanonicalizationAndBoundaries(t *testing.T) {
	src := `package p
type node struct{ ready bool; count int }
func guards(a, b, c, d bool, p *node, items []int) {
	if a && b && c {
		_ = 1
	}
	if (a && b) && (c) {
		_ = 2
	}
	if a &&
		// keep chain identical despite comment and spacing
		(b && ((c))) {
		_ = 3
	}
	// < 3 atoms must not trigger
	if a && b {
		_ = 4
	}
	if !a && b {
		_ = 5
	}
	// Pointer dereference precedence must remain distinguishable from *p.ready,
	// while double parens around (*p) unwrap cleanly to (*p).
	if (*p).ready && p.count > 0 && len(items) > 0 {
		_ = 6
	}
	if ((*p)).ready && (p.count > 0) && (len(items) > 0) {
		_ = 7
	}
	// Negated 3-atom guard in for loop and tagless switch.
	for !(a && b && c) {
		break
	}
	switch {
	case (a || b) && c:
		_ = 8
	case a || (b && c):
		_ = 9
	}
}`
	fa := mustAnalyze(t, src)

	abc, ok := fa.guards["a && b && c"]
	if !ok {
		t.Fatalf("missing canonical guard 'a && b && c' in %v", fa.guards)
	}
	if len(abc.sites) != 3 {
		t.Fatalf("a && b && c sites = %d, want 3", len(abc.sites))
	}

	ptrGuard, ok := fa.guards["(*p).ready && p.count > 0 && len(items) > 0"]
	if !ok {
		t.Fatalf("missing pointer-deref canonical guard in %v", fa.guards)
	}
	if len(ptrGuard.sites) != 2 {
		t.Fatalf("ptr guard sites = %d, want 2", len(ptrGuard.sites))
	}

	if _, ok := fa.guards["!(a && b && c)"]; !ok {
		t.Fatalf("missing negated compound guard in %v", fa.guards)
	}
	if _, ok := fa.guards["(a || b) && c"]; !ok {
		t.Fatalf("missing '(a || b) && c' in %v", fa.guards)
	}
	if _, ok := fa.guards["a || (b && c)"]; !ok {
		t.Fatalf("missing 'a || (b && c)' in %v", fa.guards)
	}
	for k := range fa.guards {
		if k == "a && b" || k == "!a && b" {
			t.Fatalf("unexpected < 3 atom guard recorded: %q", k)
		}
	}
}

func TestCompoundGuardSubtlePrecedenceEquivalences(t *testing.T) {
	src := `package p
func check(a, b, c bool, x, y, z int) {
	if a || b && c {
		_ = 1
	}
	if a || (b && c) {
		_ = 2
	}
	if (a || b) || c {
		_ = 3
	}
	if a || (b || c) {
		_ = 4
	}
	if (x - y) + z > 0 && a && b {
		_ = 5
	}
	if x - y + z > 0 && a && b {
		_ = 55
	}
	if x - (y + z) > 0 && a && b {
		_ = 6
	}
}`
	fa := mustAnalyze(t, src)
	if g := fa.guards["a || (b && c)"]; len(g.sites) != 2 {
		t.Fatalf("a || (b && c) sites = %d, want 2", len(g.sites))
	}
	if g := fa.guards["a || b || c"]; len(g.sites) != 2 {
		t.Fatalf("a || b || c sites = %d, want 2", len(g.sites))
	}
	// Go binary operators are left-associative: (x - y) + z merges with x - y + z,
	// while x - (y + z) stays distinct.
	if g := fa.guards["x-y+z > 0 && a && b"]; len(g.sites) != 2 {
		t.Fatalf("x-y+z sites = %d, want 2 (guards: %v)", len(g.sites), fa.guards)
	}
	if g := fa.guards["x-(y+z) > 0 && a && b"]; len(g.sites) != 1 {
		t.Fatalf("x-(y+z) sites = %d, want 1 (guards: %v)", len(g.sites), fa.guards)
	}
}

func TestVarGroupSpecsSplitIndependently(t *testing.T) {
	src := `package p
var (
	other = 1
	first = func(a bool) {
		if a {
			_ = a
		}
	}
	second, third = func(a bool) {
		if a {
			if a {
				_ = a
			}
		}
	}, func() {}
)`
	fa := mustAnalyze(t, src)
	f1 := findFuncStat(t, fa, "var:first")
	f2 := findFuncStat(t, fa, "var:second")
	f3 := findFuncStat(t, fa, "var:third")
	if len(f1.closures) != 1 || f1.closures[0].maxDepth != 1 {
		t.Fatalf("var:first closures = %+v, want depth 1", f1.closures)
	}
	if len(f2.closures) != 1 || f2.closures[0].maxDepth != 2 {
		t.Fatalf("var:second closures = %+v, want depth 2", f2.closures)
	}
	if len(f3.closures) != 1 || f3.closures[0].maxDepth != 0 {
		t.Fatalf("var:third closures = %+v, want depth 0", f3.closures)
	}
}
