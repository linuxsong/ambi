package core

import (
	"errors"
	"math"
	"slices"
	"testing"
)

type stubCustomListSource[T any] struct {
	items       []T
	version     uint64
	splices     []ListSplice
	splicesOK   bool
	lenCalls    int
	peekLenCnt  int
	atCalls     int
	peekAtCnt   int
	verCalls    int
	verNilCalls int
}

func (s *stubCustomListSource[T]) Len(rc ReadContext) int {
	if s == nil {
		return 0
	}
	if rc != nil {
		s.lenCalls++
	}
	return len(s.items)
}

func (s *stubCustomListSource[T]) At(rc ReadContext, index int) T {
	if rc != nil {
		s.atCalls++
	}
	return s.items[index]
}

func (s *stubCustomListSource[T]) Version(rc ReadContext) uint64 {
	if rc != nil {
		s.verCalls++
	} else {
		s.verNilCalls++
	}
	return s.version
}

func (s *stubCustomListSource[T]) SplicesSince(sinceVersion uint64) ([]ListSplice, uint64, bool) {
	if s == nil {
		return nil, 0, true
	}
	if !s.splicesOK || sinceVersion > s.version {
		return nil, s.version, false
	}
	return s.splices, s.version, true
}

func (s *stubCustomListSource[T]) PeekLen() int {
	if s == nil {
		return 0
	}
	s.peekLenCnt++
	return len(s.items)
}

func (s *stubCustomListSource[T]) PeekAt(index int) T {
	s.peekAtCnt++
	return s.items[index]
}

func (s *stubCustomListSource[T]) PeekSlice() []T {
	return slices.Clone(s.items)
}

type valueListSource struct {
	items []string
}

func (v valueListSource) Len(ReadContext) int                              { return len(v.items) }
func (v valueListSource) At(_ ReadContext, i int) string                   { return v.items[i] }
func (v valueListSource) Version(ReadContext) uint64                       { return 1 }
func (v valueListSource) SplicesSince(uint64) ([]ListSplice, uint64, bool) { return nil, 1, true }
func (v valueListSource) PeekLen() int                                     { return len(v.items) }
func (v valueListSource) PeekAt(i int) string                              { return v.items[i] }
func (v valueListSource) PeekSlice() []string                              { return slices.Clone(v.items) }

func wrapBranchDepth(el Element, depth int) Element {
	cur := el
	for i := range depth {
		cur = &branchSlot{branch: i + 1, child: cur}
	}
	return cur
}

func wrapMixedDepth(el Element, depth int) Element {
	cur := el
	for i := range depth {
		switch i % 3 {
		case 0:
			cur = &branchSlot{branch: i + 1, child: cur}
		case 1:
			cur = WithID("w", cur)
		default:
			cur = Keyed("k/v", cur)
		}
	}
	return cur
}

func wrapFragmentDepth(el Element, depth int) Element {
	cur := el
	for range depth {
		cur = Fragment(emptySlotSingleton, cur)
	}
	return cur
}

func TestWhenAndWhenFunc(t *testing.T) {
	t.Parallel()
	leaf := &stubElem{tag: "leaf"}
	var typedNil *stubNilElem

	empties := []struct {
		name string
		got  Element
	}{
		{"When false", When(false, leaf)},
		{"When true nil", When(true, nil)},
		{"When true typed-nil", When(true, typedNil)},
		{"When true emptySlot", When(true, emptySlotSingleton)},
		{"WhenFunc false nil", WhenFunc(false, nil)},
		{"WhenFunc true nil", WhenFunc(true, nil)},
		{"WhenFunc true returns nil", WhenFunc(true, func() Element { return nil })},
		{"WhenFunc true returns typed-nil", WhenFunc(true, func() Element { return typedNil })},
		{"WhenFunc true returns emptySlot", WhenFunc(true, func() Element { return emptySlotSingleton })},
	}
	for _, tc := range empties {
		if tc.got != emptySlotSingleton {
			t.Fatalf("%s: got %#v, want emptySlotSingleton", tc.name, tc.got)
		}
		if isNilElement(tc.got) {
			t.Fatalf("%s: emptySlotSingleton must not satisfy isNilElement", tc.name)
		}
	}

	var ptr *struct{ name string }
	got := WhenFunc(ptr != nil, func() Element {
		return &stubElem{tag: ptr.name}
	})
	if got != emptySlotSingleton {
		t.Fatalf("WhenFunc(false) should not invoke closure and should return emptySlotSingleton")
	}

	if got := When(true, leaf); got != leaf {
		t.Fatalf("When(true, leaf) wrapped result: got %#v, want exact leaf", got)
	}
	called := false
	got = WhenFunc(true, func() Element {
		called = true
		return leaf
	})
	if !called || got != leaf {
		t.Fatalf("WhenFunc(true) = (%v, %#v), want (true, leaf)", called, got)
	}
}

func TestIfElseAndIfElseFunc(t *testing.T) {
	t.Parallel()
	thenLeaf := &stubElem{tag: "then"}
	elseLeaf := &stubElem{tag: "else"}
	var typedNil *stubNilElem

	thenRes := IfElse(true, thenLeaf, elseLeaf)
	bsThen, ok := thenRes.(*branchSlot)
	if !ok || bsThen.branch != 1 || bsThen.child != thenLeaf {
		t.Fatalf("IfElse(true) = %#v, want branchSlot{1, thenLeaf}", thenRes)
	}
	elseRes := IfElse(false, thenLeaf, elseLeaf)
	bsElse, ok := elseRes.(*branchSlot)
	if !ok || bsElse.branch != 0 || bsElse.child != elseLeaf {
		t.Fatalf("IfElse(false) = %#v, want branchSlot{0, elseLeaf}", elseRes)
	}

	if got := IfElse(true, nil, elseLeaf); got != emptySlotSingleton {
		t.Fatalf("IfElse empty then = %#v, want emptySlotSingleton", got)
	}
	if got := IfElse(false, thenLeaf, typedNil); got != emptySlotSingleton {
		t.Fatalf("IfElse typed-nil else = %#v, want emptySlotSingleton", got)
	}

	thenCalls, elseCalls := 0, 0
	fnThen := IfElseFunc(true,
		func() Element { thenCalls++; return thenLeaf },
		func() Element { elseCalls++; return elseLeaf },
	)
	bsFnThen, ok := fnThen.(*branchSlot)
	if !ok || bsFnThen.branch != 1 || bsFnThen.child != thenLeaf || thenCalls != 1 || elseCalls != 0 {
		t.Fatalf("IfElseFunc(true) mismatch: res=%#v calls=(%d,%d)", fnThen, thenCalls, elseCalls)
	}

	thenCalls, elseCalls = 0, 0
	fnElse := IfElseFunc(false,
		func() Element { thenCalls++; return thenLeaf },
		func() Element { elseCalls++; return elseLeaf },
	)
	bsFnElse, ok := fnElse.(*branchSlot)
	if !ok || bsFnElse.branch != 0 || bsFnElse.child != elseLeaf || thenCalls != 0 || elseCalls != 1 {
		t.Fatalf("IfElseFunc(false) mismatch: res=%#v calls=(%d,%d)", fnElse, thenCalls, elseCalls)
	}

	if got := IfElseFunc(true, nil, func() Element { t.Fatal("else called"); return elseLeaf }); got != emptySlotSingleton {
		t.Fatalf("IfElseFunc(true, nil, ...) = %#v, want emptySlotSingleton", got)
	}
	if got := IfElseFunc(false, func() Element { t.Fatal("then called"); return thenLeaf }, nil); got != emptySlotSingleton {
		t.Fatalf("IfElseFunc(false, ..., nil) = %#v, want emptySlotSingleton", got)
	}
	if got := IfElseFunc(true, func() Element { return emptySlotSingleton }, nil); got != emptySlotSingleton {
		t.Fatalf("IfElseFunc empty result = %#v, want emptySlotSingleton", got)
	}
}

func TestSwitchCaseAndDefault(t *testing.T) {
	t.Parallel()
	leafA := &stubElem{tag: "a"}
	leafB := &stubElem{tag: "b"}
	leafDef := &stubElem{tag: "default"}

	// First matching Case wins even when Default appears earlier and another Case duplicates the match.
	res := Switch("b",
		Default[string](func() Element { t.Fatal("default should not run"); return leafDef }),
		Case("a", func() Element { t.Fatal("case a should not run"); return leafA }),
		Case("b", func() Element { return leafB }),
		Case("b", func() Element { t.Fatal("duplicate case b should not run"); return leafA }),
	)
	bs, ok := res.(*branchSlot)
	if !ok || bs.branch != 3 || bs.child != leafB {
		t.Fatalf("Switch matched case = %#v, want branchSlot{3, leafB}", res)
	}

	// Matching Case with nil build returns emptySlotSingleton instead of falling back to Default.
	if got := Switch("x",
		Default[string](func() Element { t.Fatal("default should not run"); return leafDef }),
		Case[string]("x", nil),
	); got != emptySlotSingleton {
		t.Fatalf("Switch matched nil build = %#v, want emptySlotSingleton", got)
	}

	// Matching Case returning empty returns emptySlotSingleton.
	if got := Switch("x", Case("x", func() Element { return nil })); got != emptySlotSingleton {
		t.Fatalf("Switch matched empty result = %#v, want emptySlotSingleton", got)
	}

	// No match falls back to the first Default with branch -1.
	defRes := Switch("z",
		Case("a", func() Element { return leafA }),
		Default[string](func() Element { return leafDef }),
		Default[string](func() Element { t.Fatal("second default should not run"); return leafA }),
	)
	bsDef, ok := defRes.(*branchSlot)
	if !ok || bsDef.branch != -1 || bsDef.child != leafDef {
		t.Fatalf("Switch default = %#v, want branchSlot{-1, leafDef}", defRes)
	}

	// Default with nil build or empty result returns emptySlotSingleton.
	if got := Switch("z", Default[string](nil)); got != emptySlotSingleton {
		t.Fatalf("Switch nil default = %#v, want emptySlotSingleton", got)
	}
	if got := Switch("z", Default[string](func() Element { return emptySlotSingleton })); got != emptySlotSingleton {
		t.Fatalf("Switch empty default = %#v, want emptySlotSingleton", got)
	}

	// No match and no Default returns emptySlotSingleton.
	if got := Switch(42, Case(1, func() Element { return leafA })); got != emptySlotSingleton {
		t.Fatalf("Switch unmatched = %#v, want emptySlotSingleton", got)
	}
	if got := Switch(42); got != emptySlotSingleton {
		t.Fatalf("Switch no cases = %#v, want emptySlotSingleton", got)
	}

	// NaN obeys Go == semantics (NaN != NaN) and falls into Default or emptySlotSingleton.
	nan := math.NaN()
	nanWithDef := Switch(nan,
		Case(nan, func() Element { t.Fatal("NaN case must not match"); return leafA }),
		Default[float64](func() Element { return leafDef }),
	)
	bsNaN, ok := nanWithDef.(*branchSlot)
	if !ok || bsNaN.branch != -1 || bsNaN.child != leafDef {
		t.Fatalf("Switch NaN with default = %#v, want branchSlot{-1, leafDef}", nanWithDef)
	}
	if got := Switch(nan, Case(nan, func() Element { return leafA })); got != emptySlotSingleton {
		t.Fatalf("Switch NaN without default = %#v, want emptySlotSingleton", got)
	}

	// Uncomparable dynamic values in Switch[any] panic per Go == semantics.
	assertPanics(t, "Switch uncomparable any", func() {
		_ = Switch[any]([]int{1}, Case[any]([]int{1}, func() Element { return leafA }))
	})
}

func TestFragmentPreservesSlotsAndHasNonEmptyChild(t *testing.T) {
	t.Parallel()
	leaf := &stubElem{tag: "leaf"}
	envKey := NewEnvironmentKey("default")

	fragEl := Fragment(nil, emptySlotSingleton, leaf, nil)
	frag, ok := fragEl.(*fragmentElement)
	if !ok {
		t.Fatalf("Fragment returned %T, want *fragmentElement", fragEl)
	}
	if len(frag.children) != 4 || frag.children[0] != nil || frag.children[1] != emptySlotSingleton || frag.children[2] != leaf || frag.children[3] != nil {
		t.Fatalf("Fragment did not preserve logical slots: %#v", frag.children)
	}

	allEmpty := []Element{
		nil,
		emptySlotSingleton,
		Fragment(),
		Fragment(When(false, leaf), WithID("x", When(false, leaf))),
		IfElse(true, Fragment(emptySlotSingleton, WithEnvironment(envKey, "v", When(false, leaf))), leaf),
		Keyed("a/b", Fragment(nil, &singleSlotGuard{child: When(false, leaf)})),
	}
	nonEmpty, err := hasNonEmptyChild(nil, allEmpty)
	if err != nil || nonEmpty {
		t.Fatalf("hasNonEmptyChild(allEmpty) = (%v, %v), want (false, nil)", nonEmpty, err)
	}

	withNestedLeaf := []Element{
		Fragment(When(false, leaf)),
		WithID("wrap", IfElse(false, nil, Fragment(emptySlotSingleton, WithEnvironment(envKey, "v", leaf)))),
	}
	nonEmpty, err = hasNonEmptyChild(nil, withNestedLeaf)
	if err != nil || !nonEmpty {
		t.Fatalf("hasNonEmptyChild(withNestedLeaf) = (%v, %v), want (true, nil)", nonEmpty, err)
	}

	// Verify hasNonEmptyChild subscribes via List.Len(cx) during Build without triggering Peek panic.
	app := newApp()
	var rec readRecorder
	buildCx := &Cx{app: app, readTarget: &rec}
	list := NewList[string]()
	var got bool
	var gotErr error
	app.withPhase(phaseBuild, func() {
		got, gotErr = hasNonEmptyChild(buildCx, []Element{
			Fragment(EachList(list, func(s string) string { return s }, func(*Cx, string) Element { return leaf })),
		})
	})
	if gotErr != nil || got {
		t.Fatalf("hasNonEmptyChild empty EachList in Build = (%v, %v), want (false, nil)", got, gotErr)
	}
	if len(rec.reads) != 1 {
		t.Fatalf("expected 1 length subscription recorded in Build, got %d", len(rec.reads))
	}
	// Verify it subscribed to lenDep rather than contentDep (Splice advances it; equal-length Set does not).
	list.Splice(0, 0, "first/item")
	vAfterSplice := rec.reads[0].dep.depVersion()
	if vAfterSplice == rec.reads[0].version {
		t.Fatalf("expected length subscription version to advance after Splice")
	}
	contentVerBeforeSet := list.Version(nil)
	list.Set(0, "updated/item")
	if rec.reads[0].dep.depVersion() != vAfterSplice {
		t.Fatalf("equal-length Set must not advance lenDep version: got %d, want %d", rec.reads[0].dep.depVersion(), vAfterSplice)
	}
	if list.Version(nil) <= contentVerBeforeSet {
		t.Fatalf("equal-length Set must advance list content version")
	}
	app.withPhase(phaseBuild, func() {
		got, gotErr = hasNonEmptyChild(buildCx, []Element{
			EachList(list, func(s string) string { return s }, func(*Cx, string) Element { return leaf }),
		})
	})
	if gotErr != nil || !got {
		t.Fatalf("hasNonEmptyChild non-empty EachList in Build = (%v, %v), want (true, nil)", got, gotErr)
	}

	// Verify non-empty Each also reports true and empty Each reports false.
	if ok, err := hasNonEmptyChild(nil, []Element{Each([]int{}, func(int) string { return "" }, func(*Cx, int) Element { return leaf })}); err != nil || ok {
		t.Fatalf("hasNonEmptyChild(empty Each) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{Each([]int{1}, func(int) string { return "1" }, func(*Cx, int) Element { return leaf })}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(non-empty Each) = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestEachAndEachListContracts(t *testing.T) {
	t.Parallel()
	keyFn := func(s string) string { return s }
	rowFn := func(_ *Cx, item string) Element { return &stubElem{tag: item} }

	assertPanics(t, "Each nil key", func() { _ = Each([]string{"a"}, nil, rowFn) })
	assertPanics(t, "Each nil row", func() { _ = Each([]string{"a"}, keyFn, nil) })
	assertPanics(t, "EachList nil key", func() { _ = EachList(NewList("a"), nil, rowFn) })
	assertPanics(t, "EachList nil row", func() { _ = EachList(NewList("a"), keyFn, nil) })

	// Slice Each with keys containing '/' and '%'.
	items := []string{"dir/sub%1", "a/b/c"}
	eachEl := Each(items, keyFn, rowFn)
	et, ok := eachEl.(eachReconcileTarget)
	if !ok {
		t.Fatalf("Each does not implement eachReconcileTarget")
	}
	if et.eachLen(nil) != 2 {
		t.Fatalf("Each.eachLen = %d, want 2", et.eachLen(nil))
	}
	if got := et.eachKeyAt(nil, 0); got != "dir/sub%1" {
		t.Fatalf("Each.eachKeyAt(0) = %q", got)
	}
	if built, ok := et.eachBuildAt(nil, 1).(*stubElem); !ok || built.tag != "a/b/c" {
		t.Fatalf("Each.eachBuildAt(1) = %#v", built)
	}
	if ver, reactive := et.eachVersion(nil); ver != 0 || reactive {
		t.Fatalf("Each.eachVersion = (%d, %v), want (0, false)", ver, reactive)
	}
	if splices, ver, ok := et.eachSplicesSince(0); splices != nil || ver != 0 || ok {
		t.Fatalf("Each.eachSplicesSince = (%v, %d, %v), want (nil, 0, false)", splices, ver, ok)
	}

	// Nil ListSource variants (untyped nil, typed-nil *List[T], typed-nil custom pointer).
	var nilList *List[string]
	var nilCustom *stubCustomListSource[string]
	for i, src := range []ListSource[string]{nil, nilList, nilCustom} {
		tgt := EachList(src, keyFn, rowFn).(eachReconcileTarget)
		if tgt.eachLen(nil) != 0 {
			t.Fatalf("nil source %d eachLen != 0", i)
		}
		if ver, reactive := tgt.eachVersion(nil); ver != 0 || reactive {
			t.Fatalf("nil source %d eachVersion = (%d, %v), want (0, false)", i, ver, reactive)
		}
		if splices, ver, ok := tgt.eachSplicesSince(0); splices != nil || ver != 0 || !ok {
			t.Fatalf("nil source %d eachSplicesSince = (%v, %d, %v), want (nil, 0, true)", i, splices, ver, ok)
		}
		assertPanics(t, "empty EachList eachKeyAt", func() { _ = tgt.eachKeyAt(nil, 0) })
		assertPanics(t, "empty EachList eachBuildAt", func() { _ = tgt.eachBuildAt(nil, 0) })
	}

	// Non-pointer value ListSource implementation must not be treated as nil.
	valSrc := valueListSource{items: []string{"v/1"}}
	valTgt := EachList(valSrc, keyFn, rowFn).(eachReconcileTarget)
	if valTgt.eachLen(nil) != 1 || valTgt.eachKeyAt(nil, 0) != "v/1" {
		t.Fatalf("valueListSource failed: len=%d key=%q", valTgt.eachLen(nil), valTgt.eachKeyAt(nil, 0))
	}

	// Concrete *List[T] covering Build-phase subscription (rc != nil) and unified Peek phase checks.
	app := newApp()
	var rec readRecorder
	buildCx := &Cx{app: app, readTarget: &rec}
	list := NewList("root/a%1", "root/b/c")
	listTgt := EachList(list, keyFn, rowFn).(eachReconcileTarget)
	var v0 uint64
	var reactive bool
	app.withPhase(phaseBuild, func() {
		if n := listTgt.eachLen(buildCx); n != 2 {
			t.Fatalf("eachLen(buildCx) in Build = %d, want 2", n)
		}
		if k := listTgt.eachKeyAt(buildCx, 0); k != "root/a%1" {
			t.Fatalf("eachKeyAt(buildCx, 0) = %q", k)
		}
		if built, ok := listTgt.eachBuildAt(buildCx, 1).(*stubElem); !ok || built.tag != "root/b/c" {
			t.Fatalf("eachBuildAt(buildCx, 1) = %#v", built)
		}
		v0, reactive = listTgt.eachVersion(buildCx)
	})
	if !reactive || v0 != 0 {
		t.Fatalf("EachList.eachVersion = (%d, %v), want (0, true)", v0, reactive)
	}
	var nilCx *Cx
	for _, ph := range []framePhase{phaseBuild, phaseComputed} {
		app.withPhase(ph, func() {
			assertLifecyclePanic(t, ph.String()+" eachLen(nil)", func() { _ = listTgt.eachLen(nil) })
			assertLifecyclePanic(t, ph.String()+" eachLen((*Cx)(nil))", func() { _ = listTgt.eachLen(nilCx) })
			assertLifecyclePanic(t, ph.String()+" eachKeyAt(nil, 0)", func() { _ = listTgt.eachKeyAt(nil, 0) })
			assertLifecyclePanic(t, ph.String()+" eachKeyAt((*Cx)(nil), 0)", func() { _ = listTgt.eachKeyAt(nilCx, 0) })
			assertLifecyclePanic(t, ph.String()+" eachBuildAt(nil, 0)", func() { _ = listTgt.eachBuildAt(nil, 0) })
			assertLifecyclePanic(t, ph.String()+" eachVersion(nil)", func() { _, _ = listTgt.eachVersion(nil) })
		})
	}
	if listTgt.eachKeyAt(nil, 0) != "root/a%1" {
		t.Fatalf("EachList.eachKeyAt(nil, 0) mismatch")
	}
	if built, ok := listTgt.eachBuildAt(nil, 1).(*stubElem); !ok || built.tag != "root/b/c" {
		t.Fatalf("EachList.eachBuildAt(nil, 1) = %#v", built)
	}
	list.Splice(1, 0, "root/mid")
	splices, v1, ok := listTgt.eachSplicesSince(v0)
	if !ok || v1 != 1 || len(splices) != 1 || splices[0].Kind != ListSpliceEdit || splices[0].Index != 1 || splices[0].InsertCount != 1 {
		t.Fatalf("EachList.eachSplicesSince = (%+v, %d, %v)", splices, v1, ok)
	}

	// Custom ListSource verifying all 5 eachReconcileTarget methods and typed-nil ReadContext routing.
	custom := &stubCustomListSource[string]{
		items:     []string{"c/0", "c/1"},
		version:   3,
		splices:   []ListSplice{{Kind: ListSpliceSet, Index: 0, DeleteCount: 1, InsertCount: 1}},
		splicesOK: true,
	}
	customTgt := EachList(custom, keyFn, rowFn).(eachReconcileTarget)
	nilContexts := []struct {
		name string
		rc   ReadContext
	}{
		{"untyped nil", nil},
		{"typed-nil *Cx", (*Cx)(nil)},
		{"typed-nil *computedContext", (*computedContext)(nil)},
		{"typed-nil *verifyReadContext", (*verifyReadContext)(nil)},
	}
	for i, tc := range nilContexts {
		if customTgt.eachLen(tc.rc) != 2 || custom.peekLenCnt != i+1 || custom.lenCalls != 0 {
			t.Fatalf("%s: custom eachLen routed wrong: peekLen=%d len=%d", tc.name, custom.peekLenCnt, custom.lenCalls)
		}
		if customTgt.eachKeyAt(tc.rc, 0) != "c/0" || custom.peekAtCnt != i+1 || custom.atCalls != 0 {
			t.Fatalf("%s: custom eachKeyAt routed wrong: peekAt=%d at=%d", tc.name, custom.peekAtCnt, custom.atCalls)
		}
		if ver, isReac := customTgt.eachVersion(tc.rc); ver != 3 || !isReac || custom.verNilCalls != i+1 || custom.verCalls != 0 {
			t.Fatalf("%s: custom eachVersion routed wrong: ver=%d reac=%v verNil=%d verCalls=%d", tc.name, ver, isReac, custom.verNilCalls, custom.verCalls)
		}
	}
	if customTgt.eachLen(buildCx) != 2 || custom.lenCalls != 1 {
		t.Fatalf("custom eachLen(rc) did not call Len(rc)")
	}
	if customTgt.eachKeyAt(buildCx, 1) != "c/1" || custom.atCalls != 1 {
		t.Fatalf("custom eachKeyAt(rc) did not call At(rc)")
	}
	wantPeekAt := len(nilContexts) + 1
	if built, ok := customTgt.eachBuildAt(nil, 0).(*stubElem); !ok || built.tag != "c/0" || custom.peekAtCnt != wantPeekAt {
		t.Fatalf("custom eachBuildAt(nil) mismatch: %#v peekAt=%d want=%d", built, custom.peekAtCnt, wantPeekAt)
	}
	if built, ok := customTgt.eachBuildAt(buildCx, 1).(*stubElem); !ok || built.tag != "c/1" || custom.atCalls != 2 {
		t.Fatalf("custom eachBuildAt(cx) mismatch: %#v at=%d", built, custom.atCalls)
	}
	if ver, isReac := customTgt.eachVersion(buildCx); ver != 3 || !isReac || custom.verCalls != 1 {
		t.Fatalf("custom eachVersion = (%d, %v) verCalls=%d", ver, isReac, custom.verCalls)
	}
	gotSplices, curVer, spOK := customTgt.eachSplicesSince(2)
	if !spOK || curVer != 3 || len(gotSplices) != 1 || gotSplices[0].Kind != ListSpliceSet {
		t.Fatalf("custom eachSplicesSince = (%+v, %d, %v)", gotSplices, curVer, spOK)
	}
}

func TestUnwrapSingleSlotAndGuards(t *testing.T) {
	t.Parallel()
	leaf := &stubElem{tag: "leaf"}
	var typedNil *stubNilElem

	// Empty inputs collapse cleanly to (nil, false, nil).
	for _, em := range []Element{
		nil,
		emptySlotSingleton,
		typedNil,
		When(false, leaf),
		IfElse(true, nil, leaf),
		&branchSlot{branch: 1, child: nil},
		WithID("x", &branchSlot{branch: 1, child: emptySlotSingleton}),
		&singleSlotGuard{child: nil},
		&singleSlotGuard{child: emptySlotSingleton},
		&singleSlotGuard{child: When(false, leaf)},
		WithID("x", &singleSlotGuard{child: emptySlotSingleton}),
	} {
		res, hasContent, err := unwrapSingleSlot(em)
		if err != nil || hasContent || res != nil {
			t.Fatalf("unwrapSingleSlot(%#v) = (%#v, %v, %v), want (nil, false, nil)", em, res, hasContent, err)
		}
	}

	// Single non-empty wrapped control flow preserves the complete outer shell.
	wrapped := IfElse(true, WithID("a", Keyed("k/1", leaf)), nil)
	res, hasContent, err := unwrapSingleSlot(wrapped)
	if err != nil || !hasContent || res != wrapped {
		t.Fatalf("unwrapSingleSlot(wrapped) = (%#v, %v, %v), want exact outer shell", res, hasContent, err)
	}
	if _, ok := res.(*branchSlot); !ok {
		t.Fatalf("unwrapSingleSlot stripped outer *branchSlot: got %T", res)
	}

	// unwrapSingleSlot validates through singleSlotGuard while returning the original outer guard shell.
	guarded := &singleSlotGuard{child: leaf}
	if res, hasContent, err := unwrapSingleSlot(guarded); err != nil || !hasContent || res != guarded {
		t.Fatalf("unwrapSingleSlot(singleSlotGuard) = (%#v, %v, %v), want exact guard", res, hasContent, err)
	}

	// Multi-element control flow inside wrappers is deterministically rejected.
	multiCases := []struct {
		name string
		el   Element
	}{
		{"Fragment", Fragment(leaf)},
		{"empty Fragment", Fragment()},
		{"WithID Fragment", WithID("x", Fragment(leaf))},
		{"singleSlotGuard Fragment", &singleSlotGuard{child: Fragment(leaf)}},
		{"WithID singleSlotGuard Fragment", WithID("x", &singleSlotGuard{child: Fragment(leaf)})},
		{"singleSlotGuard Each", &singleSlotGuard{child: Each([]int{1}, func(int) string { return "1" }, func(*Cx, int) Element { return leaf })}},
		{"singleSlotGuard EachList", &singleSlotGuard{child: EachList(NewList(1), func(int) string { return "1" }, func(*Cx, int) Element { return leaf })}},
		{"IfElse Each", IfElse(true, Each([]int{1}, func(int) string { return "1" }, func(*Cx, int) Element { return leaf }), nil)},
		{"IfElse EachList", IfElse(true, EachList(NewList(1), func(int) string { return "1" }, func(*Cx, int) Element { return leaf }), nil)},
		{"nested EachList", WithScopeID("s", EachList(nil, func(int) string { return "" }, func(*Cx, int) Element { return leaf }))},
	}
	for _, tc := range multiCases {
		res, hasContent, err := unwrapSingleSlot(tc.el)
		if !errors.Is(err, errMultiElementInSingleSlot) || hasContent || res != nil {
			t.Fatalf("%s: unwrapSingleSlot = (%#v, %v, %v), want errMultiElementInSingleSlot", tc.name, res, hasContent, err)
		}
	}
}

func TestMaxFlowDepthBoundaries(t *testing.T) {
	t.Parallel()
	leaf := &stubElem{tag: "leaf"}

	// unwrapSingleSlot: depth 32 succeeds, depth 33 hits errMaxFlowDepthExceeded.
	okChain := wrapMixedDepth(leaf, maxFlowDepth)
	if res, hasContent, err := unwrapSingleSlot(okChain); err != nil || !hasContent || res != okChain {
		t.Fatalf("unwrapSingleSlot(depth=%d) = (%#v, %v, %v), want success", maxFlowDepth, res, hasContent, err)
	}
	tooDeepChain := wrapMixedDepth(leaf, maxFlowDepth+1)
	if res, hasContent, err := unwrapSingleSlot(tooDeepChain); !errors.Is(err, errMaxFlowDepthExceeded) || hasContent || res != nil {
		t.Fatalf("unwrapSingleSlot(depth=%d) = (%#v, %v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, res, hasContent, err)
	}
	// Pure branchSlot overflow path as well.
	if _, _, err := unwrapSingleSlot(wrapBranchDepth(leaf, maxFlowDepth+1)); !errors.Is(err, errMaxFlowDepthExceeded) {
		t.Fatalf("unwrapSingleSlot(branch depth=%d) = %v, want errMaxFlowDepthExceeded", maxFlowDepth+1, err)
	}

	// hasNonEmptyChild: depth 32 succeeds, depth 33 hits errMaxFlowDepthExceeded across wrapper kinds.
	if ok, err := hasNonEmptyChild(nil, []Element{wrapFragmentDepth(leaf, maxFlowDepth)}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(fragment depth=%d) = (%v, %v), want (true, nil)", maxFlowDepth, ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{wrapFragmentDepth(emptySlotSingleton, maxFlowDepth)}); err != nil || ok {
		t.Fatalf("hasNonEmptyChild(empty fragment depth=%d) = (%v, %v), want (false, nil)", maxFlowDepth, ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{wrapFragmentDepth(emptySlotSingleton, maxFlowDepth+1)}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(fragment depth=%d) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{wrapMixedDepth(emptySlotSingleton, maxFlowDepth)}); err != nil || ok {
		t.Fatalf("hasNonEmptyChild(mixed depth=%d) = (%v, %v), want (false, nil)", maxFlowDepth, ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{wrapMixedDepth(leaf, maxFlowDepth+1)}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(mixed depth=%d) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
	}
	// singleSlotGuard depth boundary (both unwrapSingleSlot and hasNonEmptyChild).
	guard32 := &singleSlotGuard{child: wrapMixedDepth(leaf, maxFlowDepth-1)}
	if res, hasContent, err := unwrapSingleSlot(guard32); err != nil || !hasContent || res != guard32 {
		t.Fatalf("unwrapSingleSlot(guard depth=%d) = (%#v, %v, %v), want success", maxFlowDepth, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{guard32}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(guard depth=%d) = (%v, %v), want (true, nil)", maxFlowDepth, ok, err)
	}
	guard33 := &singleSlotGuard{child: wrapMixedDepth(leaf, maxFlowDepth)}
	if res, hasContent, err := unwrapSingleSlot(guard33); !errors.Is(err, errMaxFlowDepthExceeded) || hasContent || res != nil {
		t.Fatalf("unwrapSingleSlot(guard depth=%d) = (%#v, %v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{guard33}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(guard depth=%d) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
	}
	innerGuard33 := wrapMixedDepth(&singleSlotGuard{child: leaf}, maxFlowDepth)
	if res, hasContent, err := unwrapSingleSlot(innerGuard33); !errors.Is(err, errMaxFlowDepthExceeded) || hasContent || res != nil {
		t.Fatalf("unwrapSingleSlot(inner guard depth=%d) = (%#v, %v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{innerGuard33}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(inner guard depth=%d) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
	}
}

func TestControlFlowNilCheckableZeroReflection(t *testing.T) {
	t.Parallel()
	var nilBranch *branchSlot
	var nilFrag *fragmentElement
	var nilGuard *singleSlotGuard
	var nilEach *eachElement[int]
	var nilEachList *eachListElement[int]

	for i, el := range []Element{nilBranch, nilFrag, nilGuard, nilEach, nilEachList} {
		nc, ok := el.(nilCheckable)
		if !ok || !nc.isNilElem() {
			t.Fatalf("typed-nil control-flow elem %d must implement nilCheckable returning true", i)
		}
		if !isNilElement(el) {
			t.Fatalf("typed-nil control-flow elem %d must satisfy isNilElement", i)
		}
	}
	if nilEach.eachLen(nil) != 0 {
		t.Fatalf("nil eachElement.eachLen must return 0")
	}
	if nilEachList.eachLen(nil) != 0 {
		t.Fatalf("nil eachListElement.eachLen must return 0")
	}
	if ver, reac := nilEach.eachVersion(nil); ver != 0 || reac {
		t.Fatalf("nil eachElement.eachVersion = (%d, %v)", ver, reac)
	}
	if splices, ver, ok := nilEach.eachSplicesSince(0); splices != nil || ver != 0 || ok {
		t.Fatalf("nil eachElement.eachSplicesSince = (%v, %d, %v)", splices, ver, ok)
	}
}

func TestMixFlowBranchAndFragment(t *testing.T) {
	t.Parallel()
	// Deterministic output.
	if a, b := mixFlowBranch(0, 1), mixFlowBranch(0, 1); a != b {
		t.Fatalf("mixFlowBranch is not deterministic: %d != %d", a, b)
	}
	if a, b := mixFlowFragment(0, 2), mixFlowFragment(0, 2); a != b {
		t.Fatalf("mixFlowFragment is not deterministic: %d != %d", a, b)
	}

	// Zero collisions across distinct root/nested branch & fragment tags, and never equals 0.
	seen := make(map[uint64]string, 256)
	record := func(h uint64, label string) {
		if h == 0 {
			t.Fatalf("%s produced reserved zero flowPath", label)
		}
		if prev, exists := seen[h]; exists {
			t.Fatalf("collision between %s and %s: %#x", prev, label, h)
		}
		seen[h] = label
	}

	for _, b := range []int{-1, 0, 1, 2, 3, 10, 100} {
		record(mixFlowBranch(0, b), "branch-root")
	}
	for _, i := range []int{0, 1, 2, 3, 10, 100} {
		record(mixFlowFragment(0, i), "frag-root")
	}
	// Non-commutative nesting check.
	record(mixFlowBranch(mixFlowFragment(0, 0), 1), "frag0->branch1")
	record(mixFlowFragment(mixFlowBranch(0, 1), 0), "branch1->frag0")
	record(mixFlowBranch(mixFlowBranch(0, 1), 0), "branch1->branch0")
	record(mixFlowBranch(mixFlowBranch(0, 0), 1), "branch0->branch1")
	record(mixFlowFragment(mixFlowFragment(0, 0), 1), "frag0->frag1")
	record(mixFlowFragment(mixFlowFragment(0, 1), 0), "frag1->frag0")
}
