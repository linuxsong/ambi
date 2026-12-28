package core

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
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
		cur = &branchSlot{child: cur, thenBranch: i%2 == 0}
	}
	return cur
}

func wrapMixedDepth(el Element, depth int) Element {
	cur := el
	for i := range depth {
		switch i % 3 {
		case 0:
			cur = &branchSlot{child: cur, thenBranch: i%2 == 0}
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
	if !ok || !bsThen.thenBranch || bsThen.child != thenLeaf {
		t.Fatalf("IfElse(true) = %#v, want branchSlot{thenLeaf, true}", thenRes)
	}
	elseRes := IfElse(false, thenLeaf, elseLeaf)
	bsElse, ok := elseRes.(*branchSlot)
	if !ok || bsElse.thenBranch || bsElse.child != elseLeaf {
		t.Fatalf("IfElse(false) = %#v, want branchSlot{elseLeaf, false}", elseRes)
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
	if !ok || !bsFnThen.thenBranch || bsFnThen.child != thenLeaf || thenCalls != 1 || elseCalls != 0 {
		t.Fatalf("IfElseFunc(true) mismatch: res=%#v calls=(%d,%d)", fnThen, thenCalls, elseCalls)
	}

	thenCalls, elseCalls = 0, 0
	fnElse := IfElseFunc(false,
		func() Element { thenCalls++; return thenLeaf },
		func() Element { elseCalls++; return elseLeaf },
	)
	bsFnElse, ok := fnElse.(*branchSlot)
	if !ok || bsFnElse.thenBranch || bsFnElse.child != elseLeaf || thenCalls != 0 || elseCalls != 1 {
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
			Fragment(EachList(list, func(s string) string { return s }, func(*Cx, int, string) Element { return leaf })),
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
			EachList(list, func(s string) string { return s }, func(*Cx, int, string) Element { return leaf }),
		})
	})
	if gotErr != nil || !got {
		t.Fatalf("hasNonEmptyChild non-empty EachList in Build = (%v, %v), want (true, nil)", got, gotErr)
	}

	// Verify non-empty Each also reports true and empty Each reports false.
	if ok, err := hasNonEmptyChild(nil, []Element{Each([]int{}, func(int) string { return "" }, func(*Cx, int, int) Element { return leaf })}); err != nil || ok {
		t.Fatalf("hasNonEmptyChild(empty Each) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{Each([]int{1}, func(int) string { return "1" }, func(*Cx, int, int) Element { return leaf })}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(non-empty Each) = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestEachAndEachListContracts(t *testing.T) {
	t.Parallel()
	keyFn := func(s string) string { return s }
	gotIdx := -1
	rowFn := func(_ *Cx, index int, item string) Element {
		gotIdx = index
		return &stubElem{tag: item}
	}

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
	gotIdx = -1
	if built, ok := et.eachBuildAt(nil, 0).(*stubElem); !ok || built.tag != "dir/sub%1" || gotIdx != 0 {
		t.Fatalf("Each.eachBuildAt(0) = (%#v, idx=%d)", built, gotIdx)
	}
	gotIdx = -1
	if built, ok := et.eachBuildAt(nil, 1).(*stubElem); !ok || built.tag != "a/b/c" || gotIdx != 1 {
		t.Fatalf("Each.eachBuildAt(1) = (%#v, idx=%d)", built, gotIdx)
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
		if splices, ver, ok := tgt.eachSplicesSince(0); splices != nil || ver != 0 || ok {
			t.Fatalf("nil source %d eachSplicesSince(0) = (%v, %d, %v), want (nil, 0, false)", i, splices, ver, ok)
		}
		if splices, ver, ok := tgt.eachSplicesSince(5); splices != nil || ver != 0 || ok {
			t.Fatalf("nil source %d eachSplicesSince(5) = (%v, %d, %v), want (nil, 0, false)", i, splices, ver, ok)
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
		gotIdx = -1
		if built, ok := listTgt.eachBuildAt(buildCx, 1).(*stubElem); !ok || built.tag != "root/b/c" || gotIdx != 1 {
			t.Fatalf("eachBuildAt(buildCx, 1) = (%#v, idx=%d)", built, gotIdx)
		}
		v0, reactive = listTgt.eachVersion(buildCx)
	})
	if !reactive || v0 != 0 {
		t.Fatalf("EachList.eachVersion = (%d, %v), want (0, true)", v0, reactive)
	}
	var nilCx *Cx
	var nilCC *computedContext
	var nilVRC *verifyReadContext
	for _, ph := range []framePhase{phaseBuild, phaseComputed} {
		app.withPhase(ph, func() {
			assertLifecyclePanic(t, ph.String()+" eachLen(nil)", func() { _ = listTgt.eachLen(nil) })
			assertLifecyclePanic(t, ph.String()+" eachLen((*Cx)(nil))", func() { _ = listTgt.eachLen(nilCx) })
			assertLifecyclePanic(t, ph.String()+" eachKeyAt(nil, 0)", func() { _ = listTgt.eachKeyAt(nil, 0) })
			assertLifecyclePanic(t, ph.String()+" eachKeyAt((*Cx)(nil), 0)", func() { _ = listTgt.eachKeyAt(nilCx, 0) })
			assertLifecyclePanic(t, ph.String()+" eachBuildAt(nil, 0)", func() { _ = listTgt.eachBuildAt(nil, 0) })
			assertLifecyclePanic(t, ph.String()+" eachVersion(nil)", func() { _, _ = listTgt.eachVersion(nil) })
			assertLifecyclePanic(t, ph.String()+" eachVersion((*Cx)(nil))", func() { _, _ = listTgt.eachVersion(nilCx) })
			assertLifecyclePanic(t, ph.String()+" eachVersion((*computedContext)(nil))", func() { _, _ = listTgt.eachVersion(nilCC) })
			assertLifecyclePanic(t, ph.String()+" eachVersion((*verifyReadContext)(nil))", func() { _, _ = listTgt.eachVersion(nilVRC) })
		})
	}
	if listTgt.eachKeyAt(nil, 0) != "root/a%1" {
		t.Fatalf("EachList.eachKeyAt(nil, 0) mismatch")
	}
	gotIdx = -1
	if built, ok := listTgt.eachBuildAt(nil, 0).(*stubElem); !ok || built.tag != "root/a%1" || gotIdx != 0 {
		t.Fatalf("EachList.eachBuildAt(nil, 0) = (%#v, idx=%d)", built, gotIdx)
	}
	gotIdx = -1
	if built, ok := listTgt.eachBuildAt(nil, 1).(*stubElem); !ok || built.tag != "root/b/c" || gotIdx != 1 {
		t.Fatalf("EachList.eachBuildAt(nil, 1) = (%#v, idx=%d)", built, gotIdx)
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
	gotIdx = -1
	if built, ok := customTgt.eachBuildAt(nil, 0).(*stubElem); !ok || built.tag != "c/0" || gotIdx != 0 || custom.peekAtCnt != wantPeekAt {
		t.Fatalf("custom eachBuildAt(nil) mismatch: %#v idx=%d peekAt=%d want=%d", built, gotIdx, custom.peekAtCnt, wantPeekAt)
	}
	gotIdx = -1
	if built, ok := customTgt.eachBuildAt(buildCx, 1).(*stubElem); !ok || built.tag != "c/1" || gotIdx != 1 || custom.atCalls != 2 {
		t.Fatalf("custom eachBuildAt(cx) mismatch: %#v idx=%d at=%d", built, gotIdx, custom.atCalls)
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
		&branchSlot{child: nil, thenBranch: true},
		WithID("x", &branchSlot{child: emptySlotSingleton, thenBranch: true}),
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
		{"singleSlotGuard Each", &singleSlotGuard{child: Each([]int{1}, func(int) string { return "1" }, func(*Cx, int, int) Element { return leaf })}},
		{"singleSlotGuard EachList", &singleSlotGuard{child: EachList(NewList(1), func(int) string { return "1" }, func(*Cx, int, int) Element { return leaf })}},
		{"IfElse Each", IfElse(true, Each([]int{1}, func(int) string { return "1" }, func(*Cx, int, int) Element { return leaf }), nil)},
		{"IfElse EachList", IfElse(true, EachList(NewList(1), func(int) string { return "1" }, func(*Cx, int, int) Element { return leaf }), nil)},
		{"nested EachList", WithScopeID("s", EachList(nil, func(int) string { return "" }, func(*Cx, int, int) Element { return leaf }))},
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
	// singleSlotGuard is 0-depth transparent across unwrapSingleSlot, hasNonEmptyChild, and isMultiElementRoot.
	guardMax := &singleSlotGuard{child: wrapMixedDepth(leaf, maxFlowDepth)}
	if res, hasContent, err := unwrapSingleSlot(guardMax); err != nil || !hasContent || res != guardMax {
		t.Fatalf("unwrapSingleSlot(guard + %d wrappers) = (%#v, %v, %v), want success", maxFlowDepth, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{guardMax}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(guard + %d wrappers) = (%v, %v), want (true, nil)", maxFlowDepth, ok, err)
	}
	if isMultiElementRoot(guardMax) {
		t.Fatalf("isMultiElementRoot(guard + %d wrappers leaf) = true, want false", maxFlowDepth)
	}
	if !isMultiElementRoot(&singleSlotGuard{child: wrapMixedDepth(Fragment(leaf), maxFlowDepth)}) {
		t.Fatalf("isMultiElementRoot(guard + %d wrappers Fragment) = false, want true", maxFlowDepth)
	}
	innerGuardMax := wrapMixedDepth(&singleSlotGuard{child: leaf}, maxFlowDepth)
	if res, hasContent, err := unwrapSingleSlot(innerGuardMax); err != nil || !hasContent || res != innerGuardMax {
		t.Fatalf("unwrapSingleSlot(%d wrappers + inner guard) = (%#v, %v, %v), want success", maxFlowDepth, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{innerGuardMax}); err != nil || !ok {
		t.Fatalf("hasNonEmptyChild(%d wrappers + inner guard) = (%v, %v), want (true, nil)", maxFlowDepth, ok, err)
	}
	guardOver := &singleSlotGuard{child: wrapMixedDepth(leaf, maxFlowDepth+1)}
	if res, hasContent, err := unwrapSingleSlot(guardOver); !errors.Is(err, errMaxFlowDepthExceeded) || hasContent || res != nil {
		t.Fatalf("unwrapSingleSlot(guard + %d wrappers) = (%#v, %v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{guardOver}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(guard + %d wrappers) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
	}
	innerGuardOver := wrapMixedDepth(&singleSlotGuard{child: leaf}, maxFlowDepth+1)
	if res, hasContent, err := unwrapSingleSlot(innerGuardOver); !errors.Is(err, errMaxFlowDepthExceeded) || hasContent || res != nil {
		t.Fatalf("unwrapSingleSlot(%d wrappers + inner guard) = (%#v, %v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, res, hasContent, err)
	}
	if ok, err := hasNonEmptyChild(nil, []Element{innerGuardOver}); !errors.Is(err, errMaxFlowDepthExceeded) || ok {
		t.Fatalf("hasNonEmptyChild(%d wrappers + inner guard) = (%v, %v), want errMaxFlowDepthExceeded", maxFlowDepth+1, ok, err)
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
	if ver, reac := nilEachList.eachVersion(nil); ver != 0 || reac {
		t.Fatalf("nil eachListElement.eachVersion = (%d, %v)", ver, reac)
	}
	if splices, ver, ok := nilEachList.eachSplicesSince(0); splices != nil || ver != 0 || ok {
		t.Fatalf("nil eachListElement.eachSplicesSince(0) = (%v, %d, %v), want (nil, 0, false)", splices, ver, ok)
	}
	if splices, ver, ok := nilEachList.eachSplicesSince(5); splices != nil || ver != 0 || ok {
		t.Fatalf("nil eachListElement.eachSplicesSince(5) = (%v, %d, %v), want (nil, 0, false)", splices, ver, ok)
	}
	if child, ok := unwrapFlowStep(nilBranch); child != nil || ok {
		t.Fatalf("unwrapFlowStep(nilBranch) = (%#v, %v), want (nil, false)", child, ok)
	}
	if child, ok := unwrapFlowStep(nilGuard); child != nil || ok {
		t.Fatalf("unwrapFlowStep(nilGuard) = (%#v, %v), want (nil, false)", child, ok)
	}
}

func TestMixFlowBranchFragmentAndKey(t *testing.T) {
	t.Parallel()
	// Deterministic output.
	if a, b := mixFlowBranch(0, true), mixFlowBranch(0, true); a != b {
		t.Fatalf("mixFlowBranch is not deterministic: %d != %d", a, b)
	}
	if a, b := mixFlowBranch(0, false), mixFlowBranch(0, false); a != b {
		t.Fatalf("mixFlowBranch(false) is not deterministic: %d != %d", a, b)
	}
	if a, b := mixFlowFragment(0, 2), mixFlowFragment(0, 2); a != b {
		t.Fatalf("mixFlowFragment is not deterministic: %d != %d", a, b)
	}
	if a, b := mixFlowKey(0, "row/1%a"), mixFlowKey(0, "row/1%a"); a != b {
		t.Fatalf("mixFlowKey is not deterministic: %d != %d", a, b)
	}
	// Neither branch may short-circuit and return flowPath unchanged.
	for _, base := range []uint64{0, 42, mixFlowKey(0, "scope")} {
		if mixFlowBranch(base, false) == base || mixFlowBranch(base, true) == base {
			t.Fatalf("mixFlowBranch short-circuited on base %#x", base)
		}
	}

	// Zero collisions across branch, fragment, and key domains, and never equals 0.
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

	record(mixFlowBranch(0, false), "branch-root-false")
	record(mixFlowBranch(0, true), "branch-root-true")
	for _, i := range []int{0, 1, 2, 3, 10, 100} {
		record(mixFlowFragment(0, i), "frag-root")
	}
	for _, k := range []string{"", "\x00", "\x00\x00", "a", "b", "ab", "a/b", "a%2Fb", "\xff", "\xef\xbf\xbd"} {
		record(mixFlowKey(0, k), "key-root:"+k)
	}
	// Non-commutative nesting checks across branch, fragment, and key domains.
	record(mixFlowBranch(mixFlowFragment(0, 0), true), "frag0->branchTrue")
	record(mixFlowFragment(mixFlowBranch(0, true), 0), "branchTrue->frag0")
	record(mixFlowBranch(mixFlowBranch(0, true), false), "branchTrue->branchFalse")
	record(mixFlowBranch(mixFlowBranch(0, false), true), "branchFalse->branchTrue")
	record(mixFlowFragment(mixFlowFragment(0, 0), 1), "frag0->frag1")
	record(mixFlowFragment(mixFlowFragment(0, 1), 0), "frag1->frag0")
	record(mixFlowKey(mixFlowKey(0, "a"), "b"), "key-a->key-b")
	record(mixFlowKey(mixFlowKey(0, "b"), "a"), "key-b->key-a")
	record(mixFlowKey(mixFlowBranch(0, true), "a"), "branchTrue->key-a")
	record(mixFlowBranch(mixFlowKey(0, "a"), true), "key-a->branchTrue")
	record(mixFlowKey(mixFlowFragment(0, 1), "a"), "frag1->key-a")
	record(mixFlowFragment(mixFlowKey(0, "a"), 1), "key-a->frag1")
	// Cross-base anti-cancellation check against domain tag mixing.
	if mixFlowBranch(3, false) == mixFlowFragment(0, 0) {
		t.Fatalf("mixFlowBranch(3, false) collided with mixFlowFragment(0, 0)")
	}
	// Exact golden vectors locking domain-separated SplitMix64 mixing.
	goldens := []struct {
		name string
		got  uint64
		want uint64
	}{
		{"mixFlowBranch(0, false)", mixFlowBranch(0, false), 0x88e95cd813dc6174},
		{"mixFlowBranch(0, true)", mixFlowBranch(0, true), 0x6057d0d3bfd233ef},
		{"mixFlowBranch(3, false)", mixFlowBranch(3, false), 0x9e0274ebfb65d8fa},
		{"mixFlowFragment(0, 0)", mixFlowFragment(0, 0), 0x722ad0df58b64a88},
		{"mixFlowKey(0, empty)", mixFlowKey(0, ""), 0xa64ed74409d8db9a},
		{"mixFlowKey(0, a/b)", mixFlowKey(0, "a/b"), 0x2a568b6c055edf42},
	}
	for _, g := range goldens {
		if g.got != g.want {
			t.Fatalf("%s = %#x, want %#x", g.name, g.got, g.want)
		}
	}
	// Independent checks for raw-byte invalid UTF-8 and same-prefix unequal-length keys.
	if mixFlowKey(0, "\xff") == mixFlowKey(0, "\xef\xbf\xbd") {
		t.Fatalf("mixFlowKey folded invalid UTF-8 byte into replacement rune")
	}
	if mixFlowKey(0, "prefix") == mixFlowKey(0, "prefix\x00") {
		t.Fatalf("mixFlowKey collided on same-prefix unequal-length keys")
	}
}

func TestSingleSlotNormalizationAndGuard(t *testing.T) {
	t.Parallel()
	leaf := &stubElem{tag: "leaf"}
	var typedNil *stubNilElem

	// 1. Empty slots normalize to (emptySlotSingleton, false).
	for _, em := range []Element{
		nil,
		typedNil,
		emptySlotSingleton,
		When(false, leaf),
		IfElse(true, nil, leaf),
		WithID("e", emptySlotSingleton),
		&singleSlotGuard{child: nil},
	} {
		got, ok := SingleSlot(em)
		if ok || got != emptySlotSingleton {
			t.Fatalf("SingleSlot(%#v) = (%#v, %v), want (emptySlotSingleton, false)", em, got, ok)
		}
	}

	// 2. Valid single elements are returned unchanged with ok=true.
	for _, valid := range []Element{
		leaf,
		WithID("k", leaf),
		IfElse(true, leaf, nil),
		wrapMixedDepth(leaf, maxFlowDepth-1),
		wrapMixedDepth(leaf, maxFlowDepth),
	} {
		got, ok := SingleSlot(valid)
		if !ok || got != valid {
			t.Fatalf("SingleSlot(valid %T) = (%#v, %v), want original element", valid, got, ok)
		}
	}

	// 3. Multi-element control flow returns guarded element and never stacks redundant guards across WithID.
	frag := Fragment(leaf)
	g1, ok := SingleSlot(frag)
	if !ok {
		t.Fatal("SingleSlot(Fragment) must return ok=true with guard")
	}
	if _, isGuard := g1.(*singleSlotGuard); !isGuard {
		t.Fatalf("SingleSlot(Fragment) returned %T, want *singleSlotGuard", g1)
	}
	cur := WithID("x", g1)
	for range 10 {
		next, ok := SingleSlot(cur)
		if !ok || next != cur {
			t.Fatalf("SingleSlot stacked redundant guard over WithID(singleSlotGuard): got %T", next)
		}
		cur = next
	}

	// 4. Depth boundaries: maxFlowDepth+1 returns guarded element that reports errMaxFlowDepthExceeded.
	tooDeep := wrapMixedDepth(leaf, maxFlowDepth+1)
	gDeep, ok := SingleSlot(tooDeep)
	if !ok {
		t.Fatal("SingleSlot(maxFlowDepth+1) must return guarded element with ok=true")
	}
	if _, isGuard := gDeep.(*singleSlotGuard); !isGuard {
		t.Fatalf("SingleSlot(maxFlowDepth+1) returned %T, want *singleSlotGuard", gDeep)
	}

	// 5. Reconciling guarded multi-element and depth-overflow slots deterministically panics with sentinel errors.
	pipe1 := newFramePipeline(newTreeStore(NewApp()), nil)
	if pv := callRecover(func() { pipe1.runSyncFrame(Div(g1), 100, 100, 1) }); pv == nil {
		t.Fatal("reconciling SingleSlot(Fragment) did not report errMultiElementInSingleSlot")
	} else if err, ok := pv.(error); !ok || !errors.Is(err, errMultiElementInSingleSlot) {
		t.Fatalf("reconciling SingleSlot(Fragment) panic = %#v, want errMultiElementInSingleSlot", pv)
	}
	pipe2 := newFramePipeline(newTreeStore(NewApp()), nil)
	if pv := callRecover(func() { pipe2.runSyncFrame(Div(gDeep), 100, 100, 1) }); pv == nil {
		t.Fatal("reconciling SingleSlot(maxFlowDepth+1) did not report errMaxFlowDepthExceeded")
	} else if err, ok := pv.(error); !ok || !errors.Is(err, errMaxFlowDepthExceeded) {
		t.Fatalf("reconciling SingleSlot(maxFlowDepth+1) panic = %#v, want errMaxFlowDepthExceeded", pv)
	}

	// 6. Exercise unwrapNoopSingleSlot via WithControlSize(ControlSizeInherit, ...) across empty/single/multi
	// and unwrapSingleSlot across all 4 outcomes (empty, single, Fragment, maxFlowDepth+1).
	if got := WithControlSize(ControlSizeInherit, nil); got != emptySlotSingleton {
		t.Fatalf("WithControlSize(Inherit, nil) = %#v, want emptySlotSingleton", got)
	}
	if got := WithControlSize(ControlSizeInherit, leaf); got != leaf {
		t.Fatalf("WithControlSize(Inherit, leaf) = %#v, want leaf", got)
	}
	if got := WithControlSize(ControlSizeInherit, Fragment(leaf)); got == nil {
		t.Fatal("WithControlSize(Inherit, Fragment) returned nil")
	} else if _, ok := got.(*singleSlotGuard); !ok {
		t.Fatalf("WithControlSize(Inherit, Fragment) = %T, want *singleSlotGuard", got)
	}
	if r, has, err := unwrapSingleSlot(nil); err != nil || has || r != nil {
		t.Fatalf("unwrapSingleSlot(nil) = (%v,%v,%v)", r, has, err)
	}
	if r, has, err := unwrapSingleSlot(leaf); err != nil || !has || r != leaf {
		t.Fatalf("unwrapSingleSlot(leaf) = (%v,%v,%v)", r, has, err)
	}
	if _, _, err := unwrapSingleSlot(Fragment(leaf)); !errors.Is(err, errMultiElementInSingleSlot) {
		t.Fatalf("unwrapSingleSlot(Fragment) err = %v", err)
	}
	if _, _, err := unwrapSingleSlot(tooDeep); !errors.Is(err, errMaxFlowDepthExceeded) {
		t.Fatalf("unwrapSingleSlot(maxFlowDepth+1) err = %v", err)
	}
}

func TestSingleSlotGuardDoesNotConsumeFlowDepth(t *testing.T) {
	t.Parallel()
	leaf := Div().Style(NewStyle().Width(10).Height(10).Build())

	// 1. maxFlowDepth user wrappers around Fragment inside SingleSlot must report errMultiElementInSingleSlot,
	//    not errMaxFlowDepthExceeded from singleSlotGuard consuming a flowDepth level.
	guardedFrag, ok := SingleSlot(wrapMixedDepth(Fragment(leaf), maxFlowDepth))
	if !ok {
		t.Fatal("SingleSlot(maxFlowDepth wrapped Fragment) must return ok=true")
	}
	if _, isGuard := guardedFrag.(*singleSlotGuard); !isGuard {
		t.Fatalf("SingleSlot(maxFlowDepth wrapped Fragment) returned %T, want *singleSlotGuard", guardedFrag)
	}
	pipe1 := newFramePipeline(newTreeStore(NewApp()), nil)
	if pv := callRecover(func() { pipe1.runSyncFrame(Div(guardedFrag), 100, 100, 1) }); pv == nil {
		t.Fatal("reconciling guarded maxFlowDepth Fragment did not panic")
	} else if err, ok := pv.(error); !ok || !errors.Is(err, errMultiElementInSingleSlot) {
		t.Fatalf("reconciling guarded maxFlowDepth Fragment panic = %#v, want errMultiElementInSingleSlot", pv)
	}

	// 2. Internal singleSlotGuard wrapping a valid maxFlowDepth single-element chain reconciles cleanly.
	pipe2 := newFramePipeline(newTreeStore(NewApp()), nil)
	if pv := callRecover(func() {
		pipe2.runSyncFrame(Div(&singleSlotGuard{child: wrapMixedDepth(leaf, maxFlowDepth)}), 100, 100, 1)
	}); pv != nil {
		t.Fatalf("reconciling singleSlotGuard(maxFlowDepth leaf) panicked: %v", pv)
	}

	// 3. maxFlowDepth+1 user wrappers still report errMaxFlowDepthExceeded.
	guardedTooDeep, _ := SingleSlot(wrapMixedDepth(leaf, maxFlowDepth+1))
	pipe3 := newFramePipeline(newTreeStore(NewApp()), nil)
	if pv := callRecover(func() { pipe3.runSyncFrame(Div(guardedTooDeep), 100, 100, 1) }); pv == nil {
		t.Fatal("reconciling guarded maxFlowDepth+1 leaf did not panic")
	} else if err, ok := pv.(error); !ok || !errors.Is(err, errMaxFlowDepthExceeded) {
		t.Fatalf("reconciling guarded maxFlowDepth+1 leaf panic = %#v, want errMaxFlowDepthExceeded", pv)
	}

	// 4. Topology B fault-modal fallback returning SingleSlot(wrapMixedDepth(Fragment(leaf), maxFlowDepth))
	//    must bubble errMultiElementInSingleSlot (not errMaxFlowDepthExceeded) through unwrapSingleSlot.
	tripModal := NewState(false)
	var outerCaught error
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  240,
		Height: 160,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						return Overlay(OverlaySpec{
							Modal: true,
							Scrim: true,
							Content: func(cx *Cx) Element {
								if tripModal.Get(cx) {
									panic("topology-b-modal-boom")
								}
								return Div().Style(NewStyle().Width(60).Height(40).Build())
							},
						})
					},
					func(error, func()) Element {
						fb, _ := SingleSlot(wrapMixedDepth(Fragment(leaf), maxFlowDepth))
						return fb
					},
				)
			},
			func(err error, _ func()) Element {
				outerCaught = err
				return Div().Style(NewStyle().Width(60).Height(40).Build())
			},
		),
	})
	defer hc.Close()
	tripModal.Set(true)
	hc.Frame()
	if !errors.Is(outerCaught, errMultiElementInSingleSlot) || errors.Is(outerCaught, errMaxFlowDepthExceeded) {
		t.Fatalf("Topology B guarded maxFlowDepth Fragment fallback caught %v, want errMultiElementInSingleSlot", outerCaught)
	}
}
